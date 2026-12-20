package autocontrol

import (
	"context"
	"fmt"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/timeutil"
	"time"
)

func friendCareVerified(before, after mokant.NativeCareState) bool {
	return after.Hunger >= before.Hunger && after.Cleanliness >= before.Cleanliness && after.Hunger >= 80 && after.Cleanliness >= 80 && (after.Hunger > before.Hunger || after.Cleanliness > before.Cleanliness)
}

// Rank-library pets need not appear in the full QQ roster.
func (s *Scheduler) beginNativeFriendCareCheck(ctx context.Context, id int64, qq string) error {
	now := timeutil.Current()
	_, err := s.db.ExecContext(ctx, `INSERT INTO pet_native_friend_care_checks(qq_binding_id,friend_qq,checked_at,retry_after)
 VALUES(?,?,?,?) ON CONFLICT(qq_binding_id,friend_qq) DO UPDATE SET checked_at=excluded.checked_at,retry_after=excluded.retry_after`, id, qq, now.UnixNano(), now.Add(30*time.Second).Unix())
	return err
}

func (s *Scheduler) finishNativeFriendCareCheck(ctx context.Context, id int64, qq string, failed bool, delay time.Duration) error {
	now := timeutil.Current()
	_, err := s.db.ExecContext(ctx, `UPDATE pet_native_friend_care_checks
 SET retry_after=CASE WHEN ? THEN ?+MIN(1800,60*(1<<MIN(failures,5))) ELSE ? END,
 failures=CASE WHEN ? THEN MIN(failures+1,6) ELSE 0 END WHERE qq_binding_id=? AND friend_qq=?`, failed, now.Unix(), now.Add(delay).Unix(), failed, id, qq)
	return err
}

// Read only the published pet directory. Persist checks even for healthy or
// failing targets so a large roster progresses without repeatedly querying QQ.
func (s *Scheduler) carePetFriends(ctx context.Context, bindingID, selfID int64, qq string) welfareResult {
	rows, err := s.db.QueryContext(ctx, `SELECT e.friend_qq,e.pet_id FROM pet_friend_library_entries e
 LEFT JOIN pet_native_friend_care_checks c ON c.qq_binding_id=e.qq_binding_id AND c.friend_qq=e.friend_qq
 WHERE e.qq_binding_id=? AND e.has_pet=1 AND e.pet_known=1 AND e.pet_id<>'' AND e.friend_qq<>?
 AND COALESCE(c.retry_after,0)<=? ORDER BY COALESCE(c.checked_at,0),e.friend_qq LIMIT 10`, bindingID, qq, timeutil.Current().Unix())
	if err != nil {
		return welfareReadFailure("好友护理名单", err)
	}
	type target struct{ qq, pet string }
	var targets []target
	for rows.Next() {
		var t target
		if err = rows.Scan(&t.qq, &t.pet); err != nil {
			break
		}
		targets = append(targets, t)
	}
	rowErr := rows.Err()
	rows.Close()
	if err != nil {
		return welfareReadFailure("好友护理名单", err)
	}
	if rowErr != nil {
		return welfareReadFailure("好友护理名单", rowErr)
	}
	if len(targets) == 0 {
		return welfareResult{"waiting", "暂无到期的宠物好友，每位好友间隔 180 分钟检查"}
	}
	flow, release, err := s.client.AcquirePetStateFlow(ctx, selfID)
	if err != nil {
		return welfareReadFailure("好友护理", err)
	}
	defer release()
	checked := 0
	for _, t := range targets {
		if err = s.beginNativeFriendCareCheck(flow, bindingID, t.qq); err != nil {
			return welfareReadFailure("好友护理进度", err)
		}
		checked++
		// A response lost after consumption must block another write to this pet.
		var pending int
		if err = s.db.QueryRowContext(flow, `SELECT COUNT(*) FROM pet_protocol_receipts WHERE qq_binding_id=? AND task=? AND resource_id LIKE ? AND status IN ('running','unknown')`, bindingID, friendCareNativeKey, t.pet+":%").Scan(&pending); err != nil {
			return welfareReadFailure("好友护理回执", err)
		}
		if pending > 0 {
			_ = s.finishNativeFriendCareCheck(flow, bindingID, t.qq, false, 180*time.Minute)
			continue
		}
		before, e := s.client.GetNativeCareState(flow, selfID, t.pet)
		if e != nil {
			_ = s.finishNativeFriendCareCheck(flow, bindingID, t.qq, true, 0)
			return welfareReadFailure("好友体力清洁", e)
		}
		if before.Hunger >= 80 && before.Cleanliness >= 80 {
			_ = s.finishNativeFriendCareCheck(flow, bindingID, t.qq, false, 180*time.Minute)
			continue
		}
		if _, e = s.client.GetFriendCarePreview(flow, selfID, t.pet); e != nil {
			_ = s.finishNativeFriendCareCheck(flow, bindingID, t.qq, true, 0)
			return welfareReadFailure("好友护理配置", e)
		}
		resource := fmt.Sprintf("%s:%d", t.pet, timeutil.Current().UnixNano())
		reserved, e := s.reserveProtocol(flow, bindingID, friendCareNativeKey, resource)
		if e != nil {
			return welfareReadFailure("好友护理回执", e)
		}
		if !reserved {
			continue
		}
		e = s.client.NativeOneClickCare(flow, selfID, t.pet)
		if e == nil {
			after, readErr := s.client.GetNativeCareState(flow, selfID, t.pet)
			e = readErr
			if e == nil && !friendCareVerified(before, after) {
				e = fmt.Errorf("护理后尚未确认体力和清洁达到 80")
			}
		}
		s.finishProtocol(flow, bindingID, friendCareNativeKey, resource, e)
		_ = s.finishNativeFriendCareCheck(flow, bindingID, t.qq, e != nil, 180*time.Minute)
		if e != nil {
			return welfareWriteFailure("好友一键照顾", e)
		}
		return welfareResult{"claimed", fmt.Sprintf("好友 %s 护理完成，已复查体力与清洁均达到 80；其余好友继续轮巡", t.qq)}
	}
	return welfareResult{"waiting", fmt.Sprintf("已检查 %d 位宠物好友，无需护理或存在待确认回执", checked)}
}
