package autocontrol

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/timeutil"
)

// 与前端 hire-policy.js 共用协议。specified 既可传旧版单人 QQ，
// 也可以在同一个字符串字段中传入带好友池和黑名单的 v1 规则。
type hirePolicy struct {
	Version int      `json:"v"`
	Mode    string   `json:"mode"`
	Allow   []string `json:"allow"`
	Deny    []string `json:"deny"`
	Friend  string   `json:"friend"`
}

var errHirePolicy = errors.New("打工雇佣方式或好友名单无效，请重新设置")

func hireQQValid(qq string) bool {
	return qq != "" && strings.Trim(qq, "0123456789") == ""
}

func parseHirePolicy(mode, raw string) (hirePolicy, error) {
	p := hirePolicy{Mode: mode, Allow: []string{}, Deny: []string{}}
	raw = strings.TrimSpace(raw)
	switch mode {
	case "", "none":
		return p, nil
	case "random":
		if raw != "" {
			return hirePolicy{}, errHirePolicy
		}
		return p, nil
	case "specified":
		if hireQQValid(raw) {
			p.Friend = raw
		} else {
			p.Mode = ""
			if json.Unmarshal([]byte(raw), &p) != nil || p.Version != 1 ||
				p.Allow == nil || p.Deny == nil {
				return hirePolicy{}, errHirePolicy
			}
		}
	default:
		return hirePolicy{}, errHirePolicy
	}
	for _, list := range [][]string{p.Allow, p.Deny} {
		for i := range list {
			list[i] = strings.TrimSpace(list[i])
			if !hireQQValid(list[i]) {
				return hirePolicy{}, errHirePolicy
			}
		}
	}
	p.Friend = strings.TrimSpace(p.Friend)
	if p.Friend != "" && !hireQQValid(p.Friend) {
		return hirePolicy{}, errHirePolicy
	}
	switch p.Mode {
	case "specified":
		if p.Friend == "" {
			return hirePolicy{}, errHirePolicy
		}
		p.Allow = []string{p.Friend}
	case "pool", "random":
	default:
		return hirePolicy{}, errHirePolicy
	}
	return p, nil
}

// 一次抽取只查当前账号的好友表，先排除无效好友与黑名单，再随机取一位。
// JSON 数组作为绑定参数，既不限制在轮换窗口内，也不会触发 SQL 变量个数上限。
func (p hirePolicy) draw(ctx context.Context, db database.Store, bindingID, selfID int64, petID string) (mokant.HireTarget, error) {
	if p.Mode != "random" && len(p.Allow) == 0 {
		return mokant.HireTarget{}, nil
	}
	deny, _ := json.Marshal(p.Deny)
	query := `SELECT friend_qq, pet_id FROM qq_friends
		WHERE qq_binding_id = ? AND has_pet = 1 AND trim(pet_id) <> '' AND pet_id <> ?
		  AND friend_qq <> ? AND friend_qq <> '' AND friend_qq NOT GLOB '*[^0-9]*'
		  AND friend_qq NOT LIKE '2854%'
		  AND (hire_seconds_date <> ? OR hire_seconds_today < ?)
		  AND friend_qq NOT IN (SELECT value FROM json_each(?))`
	args := []any{bindingID, petID, strconv.FormatInt(selfID, 10), timeutil.Current().Format("2006-01-02"), hireDailySecondsLimit, string(deny)}
	if p.Mode != "random" {
		allow, _ := json.Marshal(p.Allow)
		query += " AND friend_qq IN (SELECT value FROM json_each(?))"
		args = append(args, string(allow))
	}
	var target mokant.HireTarget
	err := db.QueryRowContext(ctx, query+" ORDER BY random() LIMIT 1", args...).Scan(&target.UIN, &target.PetID)
	if errors.Is(err, sql.ErrNoRows) {
		return mokant.HireTarget{}, nil
	}
	return target, err
}

func selectPolicyHire(ctx context.Context, db database.Store, client *mokant.Client, bindingID, selfID int64, petID, mode, raw string) ([]mokant.HireTarget, *workHireDecision) {
	d := &workHireDecision{source: mode, start: "not_attempted"}
	policy, err := parseHirePolicy(mode, raw)
	if err != nil {
		d.selection = "invalid_policy"
		return nil, d
	}
	d.source = policy.Mode
	if policy.Mode == "" || policy.Mode == "none" || (policy.Mode != "random" && len(policy.Allow) == 0) {
		d.selection = "no_candidates"
		return nil, d
	}
	readCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ranked, err := client.ListPetHireFriends(readCtx, selfID)
	if err != nil {
		d.selection, d.failed, d.errorMessage = "ranking_query_failed", 1, err.Error()
		return nil, d
	}
	denied := map[string]bool{}
	for _, qq := range policy.Deny {
		denied[qq] = true
	}
	// Preserve the local daily duration limit, including friends missing from
	// the previous cached directory. Successful hires upsert their counters.
	rows, err := db.QueryContext(ctx, `SELECT friend_qq FROM qq_friends WHERE qq_binding_id=? AND hire_seconds_date=? AND hire_seconds_today>=?`, bindingID, timeutil.Current().Format("2006-01-02"), hireDailySecondsLimit)
	if err != nil {
		d.selection, d.errorMessage = "candidate_query_failed", err.Error()
		return nil, d
	}
	for rows.Next() {
		var qq string
		if err = rows.Scan(&qq); err != nil {
			break
		}
		denied[qq] = true
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		d.selection, d.errorMessage = "candidate_query_failed", err.Error()
		return nil, d
	}
	allowed := map[string]bool{}
	for _, qq := range policy.Allow {
		allowed[qq] = true
	}
	eligible := make([]mokant.PetHireFriend, 0, len(ranked))
	for _, item := range ranked {
		if item.QQ == strconv.FormatInt(selfID, 10) || item.PetID == petID || strings.HasPrefix(item.QQ, "2854") || denied[item.QQ] || (policy.Mode != "random" && !allowed[item.QQ]) {
			continue
		}
		d.candidates++
		d.checked++
		if !item.StateKnown || !item.BonusKnown {
			d.failed++
			continue
		}
		if item.State != otherPetIdleCode {
			d.notIdle++
			continue
		}
		eligible = append(eligible, item)
	}
	sort.SliceStable(eligible, func(i, j int) bool { return eligible[i].Bonus > eligible[j].Bonus })
	targets := make([]mokant.HireTarget, 0, len(eligible))
	d.bonuses = make(map[string]uint64, len(eligible))
	for _, item := range eligible {
		d.bonuses[item.QQ] = item.Bonus
		targets = append(targets, mokant.HireTarget{UIN: item.QQ, PetID: item.PetID})
	}
	d.selection = "no_available_candidate"
	if d.candidates == 0 {
		d.selection = "no_candidates"
	}
	if len(eligible) > 0 {
		d.selection, d.bonus = "selected", eligible[0].Bonus
	}
	return targets, d
}

// StartManualWork 和每日计划使用相同的名单、空闲状态和每日雇佣时长限制。
// 按加成顺序尝试候选，仅在游戏明确拒绝雇佣时换人。超时等结果不明确时不重复开工。
func StartManualWork(ctx context.Context, db database.Store, client *mokant.Client, bindingID, selfID int64, petID, option string, subType int64, mode, raw string) (json.RawMessage, error) {
	targets, _ := selectPolicyHire(ctx, db, client, bindingID, selfID, petID, mode, raw)
	var target mokant.HireTarget
	if len(targets) != 0 {
		target = targets[0]
	}
	result, err := client.StartPetActivity(ctx, selfID, petID, "work", option, subType, target)
	for target.Valid() && err != nil && isHireRejected(err) {
		targets = targets[1:]
		target = mokant.HireTarget{}
		if len(targets) > 0 {
			target = targets[0]
		}
		result, err = client.StartPetActivity(ctx, selfID, petID, "work", option, subType, target)
	}
	if target.Valid() && err == nil && findStartStoryID(result) != "" {
		accumulateHireSeconds(ctx, db, bindingID, target.UIN, target.PetID, timeutil.Current().Format("2006-01-02"), findActivityDuration(result, nil, option))
	}
	return result, err
}
