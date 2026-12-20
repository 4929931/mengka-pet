package autocontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"qq-pet/backend/internal/friendlibrary"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/timeutil"
)

var errCoinBagClaimPending = errors.New("该福袋已领取或结果待确认，不重复提交")

func (s *Scheduler) claimCoinBagOnce(ctx context.Context, bindingID, selfID int64, petID, bagID string) (json.RawMessage, error) {
	const task = "native_coinbag_claim"
	ok, err := s.reserveProtocol(ctx, bindingID, task, bagID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errCoinBagClaimPending
	}
	raw, err := s.client.SnatchCoinBag(ctx, selfID, petID, bagID)
	s.finishProtocol(ctx, bindingID, task, bagID, err)
	return raw, err
}

const (
	hireFeedKey         = "hire_feed"
	careNativeKey       = "native_care"
	friendCareNativeKey = "native_friend_care"
	coffeeNativeKey     = "work_coffee"
	bagSelfShareKey     = "coin_bag_self_share"
	bagFriendShareKey   = "coin_bag_friend_share"
)

func continuousNative(key string) bool {
	if key == hireFeedKey {
		return true
	}
	return key == friendCareNativeKey || key == "study_milk" || key == "study_yogurt" || key == "work_tea" || key == careNativeKey || key == coffeeNativeKey || key == bagSelfShareKey || key == bagFriendShareKey
}

// Reserve before a message or inventory mutation. A lost response is retained
// across restarts and never silently retried for the same resource.
func (s *Scheduler) reserveProtocol(ctx context.Context, bindingID int64, key, resource string) (bool, error) {
	r, e := s.db.ExecContext(ctx, `INSERT INTO pet_protocol_receipts(qq_binding_id,task,resource_id,created_at)
 VALUES(?,?,?,?) ON CONFLICT DO NOTHING`, bindingID, key, resource, timeutil.Now())
	if e != nil {
		return false, e
	}
	n, e := r.RowsAffected()
	return n == 1, e
}
func (s *Scheduler) finishProtocol(ctx context.Context, bindingID int64, key, resource string, err error) {
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if errors.Is(err, mokant.ErrActionNotSent) {
		_, _ = s.db.ExecContext(persist, `DELETE FROM pet_protocol_receipts WHERE qq_binding_id=? AND task=? AND resource_id=?`, bindingID, key, resource)
		return
	}
	status := "confirmed"
	if err != nil {
		status = "unknown"
	}
	_, _ = s.db.ExecContext(persist, `UPDATE pet_protocol_receipts SET status=? WHERE qq_binding_id=? AND task=? AND resource_id=?`, status, bindingID, key, resource)
}
func (s *Scheduler) runCapturedAutomation(ctx context.Context, bindingID int64, qq, key string) welfareResult {
	if key == hireFeedKey {
		return welfareResult{"waiting", "等待打工计划成功雇佣好友后使用库存饼干喂食"}
	}
	selfID := mustInt64(qq)
	petID := s.petID(ctx, selfID)
	if petID == "" {
		return welfareResult{"waiting", "未读取到当前账号宠物"}
	}
	if name := map[string]string{"study_milk": "高钙奶", "study_yogurt": "咕噜酸奶", "work_tea": "波波奶茶", "work_coffee": "元气美式"}[key]; name != "" {
		flow, release, e := s.client.AcquirePetStateFlow(ctx, selfID)
		if e != nil {
			return welfareReadFailure(name, e)
		}
		defer release()
		state, e := s.client.GetActivityItem(flow, selfID, petID, name)
		if e != nil {
			return welfareReadFailure(name, e)
		}
		if !state.Available {
			return welfareResult{"waiting", name + "暂无使用资格：活动不符、已使用或库存不足"}
		}
		// Preserve the existing work_coffee/story receipt to avoid consuming twice after upgrade.
		reserved, e := s.reserveProtocol(ctx, bindingID, key, state.StoryID)
		if e != nil {
			return welfareReadFailure("道具回执", e)
		}
		if !reserved {
			return welfareResult{"waiting", "本次活动道具已处理或待确认"}
		}
		e = s.client.UseActivityItem(flow, selfID, petID, state)
		s.finishProtocol(ctx, bindingID, key, state.StoryID, e)
		if e != nil {
			return welfareWriteFailure(name, e)
		}
		return welfareResult{"claimed", fmt.Sprintf("%s已使用一杯，库存 %d → %d", name, state.Stock, state.Stock-1)}
	}
	if key == careNativeKey {
		var pending int
		if e := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pet_protocol_receipts WHERE qq_binding_id=? AND task=? AND status IN ('running','unknown')`, bindingID, key).Scan(&pending); e != nil {
			return welfareReadFailure("护理回执", e)
		}
		if pending > 0 {
			return welfareResult{"waiting", "存在未确认的护理结果，暂停重复消耗，请先核实"}
		}
		if !s.tryAcquireCareSlot(bindingID) {
			return welfareResult{"waiting", "护理冷却中"}
		}
		before, e := s.client.GetNativeCareState(ctx, selfID, petID)
		if e != nil {
			return welfareReadFailure("一键照顾", e)
		}
		if before.Hunger > 30 && before.Cleanliness > 30 {
			return welfareResult{"waiting", "体力与清洁均高于 30，无需护理"}
		}
		// Verify supplies/dialog using this account before a write.
		if _, e = s.client.GetPetCarePreview(ctx, selfID, petID); e != nil {
			return welfareReadFailure("护理配置", e)
		}
		resource := fmt.Sprintf("%s:%.4f:%.4f", timeutil.Current().Format(time.DateOnly), before.Hunger, before.Cleanliness)
		reserved, e := s.reserveProtocol(ctx, bindingID, key, resource)
		if e != nil {
			return welfareReadFailure("护理回执", e)
		}
		if !reserved {
			return welfareResult{"waiting", "本轮护理已处理或待确认"}
		}
		e = s.client.NativeOneClickCare(ctx, selfID, petID)
		if e == nil {
			var after mokant.NativeCareState
			after, e = s.client.GetNativeCareState(ctx, selfID, petID)
			if e == nil && (after.Hunger < before.Hunger || after.Cleanliness < before.Cleanliness || (after.Hunger <= before.Hunger && after.Cleanliness <= before.Cleanliness)) {
				e = fmt.Errorf("护理效果未确认")
			}
		}
		s.finishProtocol(ctx, bindingID, key, resource, e)
		if e != nil {
			return welfareWriteFailure("一键照顾", e)
		}
		return welfareResult{"claimed", "一键照顾成功，已复查体力与清洁提升"}
	}
	if key == friendCareNativeKey {
		return s.carePetFriends(ctx, bindingID, selfID, qq)
	}
	if key == bagSelfShareKey {
		return s.shareCapturedBag(ctx, bindingID, selfID, key, qq, petID)
	}
	return s.shareFriendBag(ctx, bindingID, selfID, qq)
}

func (s *Scheduler) shareCapturedBag(ctx context.Context, bindingID, selfID int64, key, ownerQQ, ownerPetID string) welfareResult {
	bag, e := s.client.GetNativeCoinBag(ctx, selfID, ownerPetID)
	if e != nil {
		return welfareReadFailure("福袋", e)
	}
	if bag.ID == "" || bag.Status == 4 {
		return welfareResult{"waiting", "当前无可分享的福袋"}
	}
	if bag.Expires > 0 && bag.Expires <= uint64(timeutil.Current().Unix()) {
		return welfareResult{"waiting", "当前福袋已过期"}
	}
	return s.shareKnownBag(ctx, bindingID, selfID, key, ownerQQ, ownerPetID, bag.ID)
}

// A claimed bag may disappear from the owner's metrics. Keep the exact ID
// from the successful claim rather than looking up a different/current bag.
func (s *Scheduler) shareKnownBag(ctx context.Context, bindingID, selfID int64, key, ownerQQ, ownerPetID, bagID string) welfareResult {
	if e := s.client.CheckNativeCoinBag(ctx, selfID, s.petID(ctx, selfID), ownerPetID, bagID); e != nil {
		return welfareReadFailure("福袋详情", e)
	}
	card, e := s.client.GetCoinBagArk(ctx, selfID, ownerPetID, ownerQQ, bagID)
	if e != nil {
		return welfareReadFailure("福袋卡片", e)
	}
	resource := ownerPetID + ":" + bagID
	reserved, e := s.reserveProtocol(ctx, bindingID, key, resource)
	if e != nil {
		return welfareReadFailure("福袋分享回执", e)
	}
	if !reserved {
		return welfareResult{"waiting", "该福袋已分享或结果待确认，不重复发送"}
	}
	_, e = s.client.SendFriendArk(ctx, selfID, s.resolveProtocolFor(selfID), selfID, card)
	var coins uint64
	if e == nil {
		coins, e = s.client.ReportCoinBagShare(ctx, selfID, ownerPetID, bagID)
	}
	// After a confirmed send, even an unsent report must retain the reservation.
	if errors.Is(e, mokant.ErrActionNotSent) {
		e = fmt.Errorf("福袋分享中断，需核实发送状态")
	}
	s.finishProtocol(ctx, bindingID, key, resource, e)
	if e != nil {
		return welfareWriteFailure("福袋分享", e)
	}
	return welfareResult{"claimed", fmt.Sprintf("福袋卡片已发送给本号，分享回执确认 %d 金币", coins)}
}

func (s *Scheduler) shareBagAfterClaim(ctx context.Context, bindingID int64, qq, ownerQQ, ownerPetID, bagID string, friend bool) {
	key, flag := bagSelfShareKey, selfCoinBag
	if friend {
		key, flag = bagFriendShareKey, friendCoinBag
	}
	guard := func(check context.Context) bool {
		var on bool
		err := s.db.QueryRowContext(check, `SELECT w.enabled FROM pet_daily_welfare w JOIN qq_bindings b ON b.id=w.qq_binding_id WHERE w.qq_binding_id=? AND w.task=? AND b.qq_number=? AND b.manual_offline=0`, bindingID, key, qq).Scan(&on)
		if err != nil || !on || s.quietNow(check, bindingID) || !s.featureEnabled(check, bindingID, flag) {
			return false
		}
		if friend {
			current, allowed, err := friendlibrary.Allowed(check, s.db, bindingID, ownerQQ, friendlibrary.CoinBag)
			return err == nil && allowed && current.PetID == ownerPetID
		}
		return true
	}
	if !guard(ctx) {
		s.record(bindingID, key, "", ownerQQ, false, "领取后未自动分享：分享开关未开启或当前条件不允许", "")
		return
	}
	result := s.shareKnownBag(mokant.WithActionGuard(ctx, bindingID, guard), bindingID, mustInt64(qq), key, ownerQQ, ownerPetID, bagID)
	s.record(bindingID, key, "", ownerQQ, result.status == "claimed", "领取后分享 · "+result.message, "")
}

func (s *Scheduler) shareFriendBag(ctx context.Context, bindingID, selfID int64, qq string) welfareResult {
	cfg, e := LoadConfig(ctx, s.db, bindingID)
	if e != nil {
		return welfareReadFailure("好友名单", e)
	}
	// Persist a round-robin cursor; large libraries continue on the next tick.
	var cursor string
	_ = s.db.QueryRowContext(ctx, `SELECT resource_id FROM pet_protocol_receipts WHERE qq_binding_id=? AND task='friend_share_cursor'`, bindingID).Scan(&cursor)
	rows, e := s.db.QueryContext(ctx, `SELECT friend_qq,pet_id FROM pet_friend_library_entries
 WHERE qq_binding_id=? AND has_pet=1 AND pet_known=1 AND pet_id<>'' AND friend_qq<>?
 ORDER BY CASE WHEN friend_qq>? THEN 0 ELSE 1 END,friend_qq LIMIT 10`, bindingID, qq, cursor)
	if e != nil {
		return welfareReadFailure("好友名单", e)
	}
	type target struct{ qq, pet string }
	var targets []target
	for rows.Next() {
		var t target
		if e = rows.Scan(&t.qq, &t.pet); e != nil {
			break
		}
		targets = append(targets, t)
	}
	rowErr := rows.Err()
	rows.Close()
	if e != nil {
		return welfareReadFailure("好友名单", e)
	}
	if rowErr != nil {
		return welfareReadFailure("好友名单", rowErr)
	}
	for _, t := range targets {
		_, e = s.db.ExecContext(ctx, `DELETE FROM pet_protocol_receipts WHERE qq_binding_id=? AND task='friend_share_cursor'`, bindingID)
		if e != nil {
			return welfareReadFailure("好友游标", e)
		}
		_, e = s.db.ExecContext(ctx, `INSERT INTO pet_protocol_receipts(qq_binding_id,task,resource_id,created_at) VALUES(?,'friend_share_cursor',?,?)`, bindingID, t.qq, timeutil.Now())
		if e != nil {
			return welfareReadFailure("好友游标", e)
		}
		if list := normalizeWhitelist(cfg.AutoCoinBagFriendWhitelist); len(list) > 0 && !stringsInList(list, t.qq) {
			continue
		}
		current, allowed, e := friendlibrary.Allowed(ctx, s.db, bindingID, t.qq, friendlibrary.CoinBag)
		if e != nil {
			return welfareReadFailure("好友福袋名单校验", e)
		}
		if !allowed || current.PetID != t.pet {
			continue
		}
		result := s.shareCapturedBag(ctx, bindingID, selfID, bagFriendShareKey, t.qq, t.pet)
		if result.status != "waiting" {
			return result
		}
	}
	return welfareResult{"waiting", "本轮好友福袋检查完成，等待下轮继续轮巡"}
}
func stringsInList(list []string, value string) bool {
	for _, v := range list {
		if strings.TrimSpace(v) == value {
			return true
		}
	}
	return false
}
