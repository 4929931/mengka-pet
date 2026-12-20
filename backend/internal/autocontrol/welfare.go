package autocontrol

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"

	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/timeutil"
)

const (
	welfareTickInterval  = time.Minute
	welfareRunTimeout    = 120 * time.Second
	welfareRetryInterval = 15 * time.Minute
	shareKey             = "daily_share"
	dailyCookieKey       = "daily_cookie"
	freeMilkKey          = "free_milk"
	adMilkKey            = "ad_milk"
	workAdKey            = "work_ad_gold"
	workAdDelay          = 5 * time.Second
)

var ErrWelfareUnavailable = errors.New("当前版本暂不支持该福利")

type WelfareState struct {
	RunTime string        `json:"run_time"`
	Date    string        `json:"date"`
	Items   []WelfareItem `json:"items"`
	Receipt *WelfareItem  `json:"receipt,omitempty"`
}

type WelfareItem struct {
	Key       string `json:"key"`
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled"`
	Available bool   `json:"available"`
	CanCheck  bool   `json:"can_check,omitempty"`
	Status    string `json:"status"`
	Message   string `json:"message"`
	LastRunAt string `json:"last_run_at"`
	storyID   string
}

type welfareTask struct {
	key, name, hint string
}

// 只从服务端注册的任务中选择。禁止从浏览器指定框架动作、奖励 ID、会员身份或广告凭据。
var welfareTasks = []welfareTask{
	{hireFeedKey, "雇佣后喂食", "打工计划成功雇佣后喂好友至体力 80，最多 10 块饼干，缺货自动购买"},
	{"christmas", "圣诞活动", "自动签到、分享领取元气值并领取全部已达成阶段奖励"},
	{"study_milk", "学习自动高钙奶", "每次学习使用一杯已有高钙奶"},
	{"study_yogurt", "学习自动咕噜酸奶", "每次学习使用一杯已有咕噜酸奶"},
	{"work_tea", "打工自动波波奶茶", "每次打工使用一杯已有波波奶茶"},
	{shareKey, "每日分享金币", "将分享卡片发给本号自己，再领取金币"},
	{workAdKey, "打工广告金币", "完成打工后检查广告奖励，以服务端确认的资格为准"},
	{freeMilkKey, "免费高钙奶", "领取当天免费的高钙奶"},
	{adMilkKey, "广告高钙奶", "检查广告高钙奶，以服务端确认的资格为准"},
	{dailyCookieKey, "每日入口饼干", "领取每日入口奖励"},
	{"member_reward", "会员奖励", "仅领取当前账号有资格获得的会员奖励"},
	{careNativeKey, "自动一键照顾", "体力或清洁不高于 30 时使用现有道具护理"},
	{friendCareNativeKey, "一键照顾好友", "仅轮巡有宠物的好友，每位好友检查间隔 180 分钟；护理后核对体力与清洁"},
	{coffeeNativeKey, "打工自动元气美式", "每次打工使用一杯已有咖啡，不自动购买"},
	{bagSelfShareKey, "自己福袋分享金币", "将当前福袋卡片发给本号后领取分享金币"},
	{bagFriendShareKey, "好友福袋分享金币", "按好友福袋名单轮巡，将福袋卡片发给本号"},
}

func nativeWelfare(key string) bool {
	return key == "christmas" || key == "member_reward" || key == workAdKey || key == shareKey || key == dailyCookieKey || key == freeMilkKey || key == adMilkKey || continuousNative(key)
}

func SaveWelfareSwitch(ctx context.Context, db database.Store, bindingID int64, key string, enabled bool) error {
	var task *welfareTask
	for index := range welfareTasks {
		if welfareTasks[index].key == key {
			task = &welfareTasks[index]
			break
		}
	}
	if task == nil {
		return ErrUnknownSwitch
	}
	if key == shareKey {
		// 旧版设置和新福利页共用同一个开关。
		return SaveSwitch(ctx, db, bindingID, "auto_daily_share_enabled", enabled)
	}
	if enabled && !nativeWelfare(key) {
		return ErrWelfareUnavailable
	}
	defer mokant.LockAutomationSwitch(bindingID)()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 仅开启福利的账号也需要一个配置行，供独立 worker 恢复和停止时判定。
	if _, err = tx.ExecContext(ctx, `INSERT INTO pet_auto_control_configs (qq_binding_id, enabled)
        VALUES (?,0) ON CONFLICT(qq_binding_id) DO NOTHING`, bindingID); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO pet_daily_welfare (qq_binding_id, task, enabled)
        VALUES (?,?,?) ON CONFLICT(qq_binding_id,task) DO UPDATE SET enabled=excluded.enabled
        WHERE enabled<>excluded.enabled`, bindingID, key, enabled)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed > 0 {
		message := task.name + "已关闭"
		if enabled {
			message = task.name + "已开启"
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO pet_auto_control_logs
            (qq_binding_id,action,success,message,details,created_at) VALUES (?,'config',1,?,?,?)`,
			bindingID, message, key, timeutil.Now()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func ValidWelfareTime(clock string) bool {
	_, err := time.Parse("15:04", clock)
	return len(clock) == 5 && err == nil
}
func SaveWelfareTime(ctx context.Context, db database.Store, id int64, clock string) error {
	if !ValidWelfareTime(clock) {
		return errors.New("时间格式应为 HH:MM")
	}
	_, err := db.ExecContext(ctx, `INSERT INTO pet_welfare_schedule(qq_binding_id,run_time) VALUES(?,?) ON CONFLICT(qq_binding_id) DO UPDATE SET run_time=excluded.run_time`, id, clock)
	return err
}
func welfareWindow(now time.Time, clock string) (bool, time.Duration) {
	now = now.In(timeutil.Beijing)
	target, err := time.ParseInLocation("2006-01-02 15:04", now.Format(time.DateOnly)+" "+clock, timeutil.Beijing)
	if err != nil {
		return false, welfareRetryInterval
	}
	if now.Before(target) {
		return false, target.Sub(now)
	}
	return true, target.AddDate(0, 0, 1).Sub(now)
}

func LoadWelfare(ctx context.Context, db database.Store, bindingID int64, cfg Config) (WelfareState, error) {
	return loadWelfareAt(ctx, db, bindingID, cfg, timeutil.Current())
}

func loadWelfareAt(ctx context.Context, db database.Store, bindingID int64, cfg Config, now time.Time) (WelfareState, error) {
	state := WelfareState{Date: now.In(timeutil.Beijing).Format(time.DateOnly)}
	if err := db.QueryRowContext(ctx, `SELECT COALESCE((SELECT run_time FROM pet_welfare_schedule WHERE qq_binding_id=?),'08:00')`, bindingID).Scan(&state.RunTime); err != nil {
		return state, err
	}
	rows, err := db.QueryContext(ctx, `SELECT task,enabled,run_date,last_run_at,status,message
        FROM pet_daily_welfare WHERE qq_binding_id=?`, bindingID)
	if err != nil {
		return state, err
	}
	defer rows.Close()
	saved := make(map[string]WelfareItem)
	for rows.Next() {
		var day string
		var item WelfareItem
		if err = rows.Scan(&item.Key, &item.Enabled, &day, &item.LastRunAt, &item.Status, &item.Message); err != nil {
			return state, err
		}
		if day != state.Date {
			item.Status, item.Message = "", ""
		}
		saved[item.Key] = item
	}
	if err = rows.Err(); err != nil {
		return state, err
	}

	for _, task := range welfareTasks {
		item := saved[task.key]
		item.Key, item.Name = task.key, task.name
		item.CanCheck = false
		item.Available = !item.CanCheck && nativeWelfare(task.key)
		if task.key == workAdKey && item.Available {
			if err := loadWorkAd(ctx, db, bindingID, now, &item); err != nil {
				return state, err
			}
		}
		if item.Status == "running" {
			start, _ := time.Parse(time.RFC3339, item.LastRunAt)
			if now.Sub(start) > 2*welfareRunTimeout {
				// 崩溃或超时后无法判断上次写请求是否送达，当天不重发。
				item.Status, item.Message = "unknown", "执行中断，结果待核实，请在游戏中查看"
			}
		}
		if task.key == shareKey {
			item.Enabled = cfg.AutoDailyShareEnabled
			if item.LastRunAt == "" {
				item.LastRunAt = cfg.AutoDailyShareLastRunAt
			}
			// 兼容升级前已经领取的账号，避免重复发送卡片。
			if last, err := time.Parse(time.RFC3339, cfg.AutoDailyShareLastRunAt); err == nil &&
				last.In(timeutil.Beijing).Format(time.DateOnly) == state.Date && item.Status == "" {
				item.Status, item.Message = "claimed", "今日已领取"
			}
		}
		switch {
		case item.CanCheck:
			item.Enabled = false
			item.Status, item.Message = "idle", "可查询领取状态。请在 QQ 宠物内观看广告并领取"
		case !item.Available:
			item.Status, item.Message = "unavailable", ErrWelfareUnavailable.Error()
		case !item.Enabled && item.Status == "":
			item.Status, item.Message = "idle", task.hint
		case item.Status == "":
			item.Status, item.Message = "pending", "等待账号在线后执行"
			if !continuousNative(item.Key) && item.Key != workAdKey {
				item.Message = "每日 " + state.RunTime + " 执行"
			}
		}
		state.Items = append(state.Items, item)
	}
	return state, nil
}

func (item WelfareItem) due(now time.Time) bool {
	if !item.Enabled || !item.Available || (item.Key == workAdKey && item.storyID == "") {
		return false
	}
	if continuousNative(item.Key) && item.Status != "running" {
		last, err := time.Parse(time.RFC3339, item.LastRunAt)
		return err != nil || now.Sub(last) >= time.Minute
	}
	switch item.Status {
	case "shared":
		return item.Key == shareKey
	case "pending":
		return true
	case "failed", "waiting":
		last, err := time.Parse(time.RFC3339, item.LastRunAt)
		return err == nil && now.Sub(last) >= welfareRetryInterval
	}
	return false
}

func (s *Scheduler) runWelfareTick(parent context.Context, bindingID int64, qq string) {
	s.processWelfare(parent, bindingID, qq, false)
}
func (s *Scheduler) processWelfare(parent context.Context, bindingID int64, qq string, scheduled bool) time.Duration {
	started := time.Now()
	ctx, cancel := context.WithTimeout(parent, welfareRunTimeout)
	defer cancel()
	cfg, err := LoadConfig(ctx, s.db, bindingID)
	if err == nil && !(cfg.AutoDailyShareEnabled || cfg.welfareEnabled) {
		return 24 * time.Hour
	}
	if err != nil {
		return welfareRetryInterval
	}
	state, err := LoadWelfare(ctx, s.db, bindingID, cfg)
	if err != nil {
		return welfareRetryInterval
	}
	due, next := welfareWindow(timeutil.Current(), state.RunTime)
	for _, item := range state.Items {
		if item.Enabled && (continuousNative(item.Key) || item.Key == workAdKey) {
			next = min(next, welfareTickInterval)
		}
	}
	if s.quietNow(ctx, bindingID) {
		return min(next, welfareRetryInterval)
	}
	// Continuous tasks must yield to tasks checked less recently.
	sort.SliceStable(state.Items, func(i, j int) bool { return state.Items[i].LastRunAt < state.Items[j].LastRunAt })
	for index, item := range state.Items {
		if item.Key == workAdKey && item.due(timeutil.Current()) {
			state.Items[0], state.Items[index] = item, state.Items[0]
		}
		if item.Status == "running" {
			return min(next, welfareRetryInterval)
		}
	}
	for _, item := range state.Items {
		if scheduled && !continuousNative(item.Key) && item.Key != workAdKey && (!due || (item.Status != "pending" && !(item.Key == shareKey && item.Status == "shared"))) {
			continue
		}
		if !item.due(timeutil.Current()) {
			continue
		}
		if ctx.Err() != nil || timeutil.Current().Format(time.DateOnly) != state.Date {
			return min(next, welfareRetryInterval)
		}
		if _, err := s.checkBindingReady(ctx, bindingID, qq); err != nil {
			return min(next, welfareRetryInterval)
		}
		if err := s.executeWelfare(ctx, bindingID, qq, state.Date, item, false); err != nil {
			s.log.Error("每日福利状态保存失败", "binding_id", bindingID, "task", item.Key, "error", err)
		}
	}
	return max(time.Second, next-time.Since(started))
}

type welfareResult struct{ status, message string }

var welfareNodeLevelRestriction = regexp.MustCompile(`当前\s*QQ\s*等级为\s*([0-9]+)\s*级[，,]\s*此\s*API\s*至少需要\s*([0-9]+)\s*级`)

func welfareReadFailure(name string, err error) welfareResult {
	if err != nil {
		var actionErr *mokant.ActionError
		if errors.As(err, &actionErr) {
			if levels := welfareNodeLevelRestriction.FindStringSubmatch(actionErr.Message); len(levels) == 3 {
				return welfareResult{"unavailable", name + "不可用：节点要求 QQ 等级至少 " + levels[2] + " 级，当前 " + levels[1] + " 级"}
			}
			return welfareResult{"failed", name + "查询失败：" + actionErr.Error()}
		}
		detail := strings.ToLower(err.Error())
		for _, snippet := range []string{"unknown action", "unsupported action", "not supported", "api_removed", "不支持", "已移除", "未知动作", "未授权"} {
			if strings.Contains(detail, snippet) {
				return welfareResult{"unavailable", name + "接口不可用，请检查节点版本和授权"}
			}
		}
		if errors.Is(err, context.DeadlineExceeded) || strings.Contains(detail, "timeout") || strings.Contains(detail, "timed out") {
			return welfareResult{"failed", name + "查询超时，请检查节点连接后重试"}
		}
		if strings.Contains(detail, "connection refused") || strings.Contains(detail, "connection reset") || strings.Contains(detail, "未连接") {
			return welfareResult{"failed", name + "查询失败：节点连接中断或不可用"}
		}
	}
	return welfareResult{"failed", name + "查询失败，稍后重试"}
}

func (s *Scheduler) executeWelfare(ctx context.Context, bindingID int64, qq, day string, item WelfareItem, manual bool) error {
	// 原子抢占同一账号同一天的任务。多个 worker 同时读到旧状态时只允许一个发送。
	started := timeutil.Now()
	var result sql.Result
	var err error
	if item.Key == workAdKey {
		if item.storyID == "" {
			return nil
		}
		result, err = s.db.ExecContext(ctx, `INSERT INTO pet_work_ad_claims
            (qq_binding_id,story_id,last_run_at,status,message) VALUES (?,?,?,'running','正在检查打工广告奖励')
            ON CONFLICT(qq_binding_id,story_id) DO UPDATE SET last_run_at=excluded.last_run_at,
            status=excluded.status,message=excluded.message WHERE last_run_at=? AND status IN ('','failed','waiting')`,
			bindingID, item.storyID, started, item.LastRunAt)
	} else {
		result, err = s.db.ExecContext(ctx, `INSERT INTO pet_daily_welfare
        (qq_binding_id,task,run_date,last_run_at,status,message) VALUES (?,?,?,?,'running','正在检查福利')
        ON CONFLICT(qq_binding_id,task) DO UPDATE SET run_date=excluded.run_date,last_run_at=excluded.last_run_at,
        status=excluded.status,message=excluded.message WHERE last_run_at=? AND
        (run_date<>excluded.run_date OR status IN ('','failed','waiting') OR (? AND status<>'running') OR (? AND status='shared'))`,
			bindingID, item.Key, day, started, item.LastRunAt, continuousNative(item.Key), item.Key == shareKey)
	}
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil || count == 0 {
		return err
	}
	// 框架发送前再次校验，关闭开关或跨日后，队列中的写请求不可继续提交。
	guard := func(checkCtx context.Context) bool {
		if checkCtx.Err() != nil || timeutil.Current().Format(time.DateOnly) != day {
			return false
		}
		if _, err := s.checkBindingReady(checkCtx, bindingID, qq); err != nil {
			return false
		}
		if manual {
			return true
		}
		if s.quietNow(checkCtx, bindingID) {
			return false
		}
		if item.Key == shareKey {
			return s.featureEnabled(checkCtx, bindingID, dailyShare)
		}
		var on bool
		err := s.db.QueryRowContext(checkCtx, `SELECT w.enabled FROM pet_daily_welfare w JOIN qq_bindings b ON b.id=w.qq_binding_id
			WHERE w.qq_binding_id=? AND w.task=? AND b.qq_number=? AND b.manual_offline=0`, bindingID, item.Key, qq).Scan(&on)
		return err == nil && on
	}
	var outcome welfareResult
	if item.Key == shareKey {
		shareCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		outcome = s.runDailyShare(mokant.WithActionGuard(shareCtx, bindingID, guard), mustInt64(qq))
		cancel()
	} else if guard(ctx) {
		switch item.Key {
		case hireFeedKey, "study_milk", "study_yogurt", "work_tea", careNativeKey, friendCareNativeKey, coffeeNativeKey, bagSelfShareKey, bagFriendShareKey:
			outcome = s.runCapturedAutomation(mokant.WithActionGuard(ctx, bindingID, guard), bindingID, qq, item.Key)
		case workAdKey:
			outcome = s.runNativeWorkAd(mokant.WithActionGuard(ctx, bindingID, guard), bindingID, mustInt64(qq), item.storyID)
		case "christmas":
			outcome = s.runChristmas(mokant.WithActionGuard(ctx, bindingID, guard), bindingID, mustInt64(qq))
		case "member_reward":
			_, submitErr := s.client.SubmitMemberReward(mokant.WithActionGuard(ctx, bindingID, guard), mustInt64(qq))
			if submitErr != nil {
				outcome = welfareWriteFailure("\u4f1a\u5458\u5956\u52b1", submitErr)
			} else {
				outcome = welfareResult{"unknown", "\u5df2\u53d1\u9001\u4f1a\u5458\u4e00\u952e\u9886\u53d6\u8bf7\u6c42\uff1b\u5956\u52b1\u5230\u8d26\u5c1a\u672a\u786e\u8ba4\uff0c\u4eca\u65e5\u4e0d\u91cd\u590d\u63d0\u4ea4"}
			}
		case dailyCookieKey:
			outcome = s.runDailyEntryCookie(ctx, bindingID, mustInt64(qq), guard)
		case adMilkKey:
			outcome = s.runAdMilk(ctx, bindingID, mustInt64(qq), guard)
		case freeMilkKey:
			outcome = s.runFreeMilk(ctx, bindingID, mustInt64(qq), guard)
		default:
			outcome = welfareResult{"unavailable", ErrWelfareUnavailable.Error()}
		}
	}
	// 上游超时或任务被取消也要持久化结果，避免重新启动时重复提交。
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(persist, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if item.Key == workAdKey {
		result, err = tx.ExecContext(persist, `UPDATE pet_work_ad_claims SET status=?,message=?
            WHERE qq_binding_id=? AND story_id=? AND last_run_at=? AND status='running'`,
			outcome.status, outcome.message, bindingID, item.storyID, started)
	} else {
		result, err = tx.ExecContext(persist, `UPDATE pet_daily_welfare SET status=?,message=?
        WHERE qq_binding_id=? AND task=? AND run_date=? AND last_run_at=? AND status='running'`,
			outcome.status, outcome.message, bindingID, item.Key, day, started)
	}
	if err != nil {
		return err
	}
	count, err = result.RowsAffected()
	if err != nil || count == 0 {
		return err
	}
	if item.Key == shareKey && outcome.status == "claimed" {
		if _, err = tx.ExecContext(persist, `UPDATE pet_auto_control_configs SET auto_daily_share_last_run_at=?,updated_at=?
            WHERE qq_binding_id=?`, started, started, bindingID); err != nil {
			return err
		}
	}
	if outcome.status != "" && outcome.status != "waiting" {
		message := outcome.message
		if item.Key != shareKey && !strings.Contains(message, item.Name) {
			message = item.Name + " · " + message
		}
		if _, err = tx.ExecContext(persist, `INSERT INTO pet_auto_control_logs
            (qq_binding_id,action,success,message,created_at) VALUES (?,?,?,?,?)`,
			bindingID, item.Key, outcome.status == "claimed" || outcome.status == "shared", message, started); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// 打工广告按已结算的活动去重。优先显示进行中的领取和未处理的活动，否则显示最近一次结果。
func loadWorkAd(ctx context.Context, db database.Store, bindingID int64, now time.Time, item *WelfareItem) error {
	now = now.In(timeutil.Beijing)
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, timeutil.Beijing)
	err := db.QueryRowContext(ctx, `SELECT c.story_id,COALESCE(a.last_run_at,''),COALESCE(a.status,''),COALESCE(a.message,'')
        FROM pet_auto_control_completions c LEFT JOIN pet_work_ad_claims a
        ON a.qq_binding_id=c.qq_binding_id AND a.story_id=c.story_id
        WHERE c.qq_binding_id=? AND c.activity='work' AND c.story_id<>'' AND c.completed_at>=? AND c.completed_at<=?
        ORDER BY CASE WHEN a.status='running' AND a.last_run_at>=? THEN 0
                      WHEN a.story_id IS NULL OR a.status='' THEN 1
                      WHEN a.status IN ('waiting','failed') AND a.last_run_at<=? THEN 2
                      ELSE 3 END, c.completed_at DESC, c.story_id DESC LIMIT 1`,
		bindingID, start.Format(time.RFC3339), now.Add(-workAdDelay).Format(time.RFC3339),
		now.Add(-2*welfareRunTimeout).Format(time.RFC3339), now.Add(-welfareRetryInterval).Format(time.RFC3339)).
		Scan(&item.storyID, &item.LastRunAt, &item.Status, &item.Message)
	if errors.Is(err, sql.ErrNoRows) {
		item.Status, item.Message = "waiting", "等待打工结算，结算后检查奖励"
		return nil
	}
	return err
}
