package autocontrol

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"qq-pet/backend/internal/mokant"

	"qq-pet/backend/internal/timeutil"
)

// Inspection order is independent of friend-list updated_at and successful
// actions. Checking a healthy or failing friend must still advance the queue.
func (s *Scheduler) beginFriendCheck(ctx context.Context, bindingID int64, friend, kind string) error {
	now := timeutil.Current()
	_, err := s.db.ExecContext(ctx, `INSERT INTO pet_friend_checks
		(qq_binding_id, friend_qq, kind, checked_at, retry_after) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(qq_binding_id, friend_qq, kind) DO UPDATE
		SET checked_at = excluded.checked_at, retry_after = excluded.retry_after`,
		bindingID, friend, kind, now.UnixNano(), now.Add(30*time.Second).Unix())
	return err
}

func (s *Scheduler) finishFriendCheck(ctx context.Context, bindingID int64, friend, kind string, failed bool, delay time.Duration) error {
	now := timeutil.Current()
	_, err := s.db.ExecContext(ctx, `UPDATE pet_friend_checks
		SET retry_after = CASE WHEN ? THEN ? + MIN(1800, 60 * (1 << MIN(failures, 5))) ELSE ? END,
		    failures = CASE WHEN ? THEN MIN(failures + 1, 6) ELSE 0 END
		WHERE qq_binding_id = ? AND friend_qq = ? AND kind = ?`,
		failed, now.Unix(), now.Add(delay).Unix(), failed, bindingID, friend, kind)
	return err
}

func friendCareEffect(raw json.RawMessage, feed bool) (effective bool, err error) {
	var frame struct {
		Data struct {
			Response map[string]any `json:"response"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &frame) != nil || frame.Data.Response == nil {
		return false, errors.New("照料结果缺少游戏响应，不能计为成功")
	}
	response := frame.Data.Response
	if verified, ok := response["effect_verified"].(bool); ok {
		return verified, nil
	}
	if feed {
		if code, ok := numberFrom(response["field_1"]); ok {
			switch code {
			case 0:
				return true, nil
			case 1:
				return false, nil
			}
		}
	} else if delta, ok := numberFrom(response["field_2"]); ok && delta >= 0 {
		return delta > 0, nil
	}
	return false, errors.New("照料效果未确认，稍后查询状态再试")
}

func (s *Scheduler) pauseRestrictedFriendCare(ctx context.Context, bindingID int64, err error) bool {
	if !errors.Is(err, mokant.ErrPetAccountRestricted) && !isExpectedBusinessError(err, 135080) {
		return false
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE pet_auto_control_configs
		SET auto_feed_friend_enabled = 0, auto_bathe_friend_enabled = 0, updated_at = ? WHERE qq_binding_id = ?`,
		timeutil.Now(), bindingID)
	s.record(bindingID, "care_restricted", "", "", false, "账号收到游戏限制，已暂停好友喂食和洗护，请人工核查后再启用", err.Error())
	return true
}

func (s *Scheduler) saveFriendCareSuccess(ctx context.Context, bindingID int64, friend, action string, result json.RawMessage) error {
	prefix, message := "auto_feed_friend", msgFeedFriendSuccess
	if action == "bathe_friend" {
		prefix, message = "auto_bathe_friend", msgBatheFriendSuccess
	} else if action != "feed_friend" {
		return errors.New("无效的好友照料动作")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := timeutil.Now()
	if _, err := tx.ExecContext(ctx, "UPDATE pet_auto_control_configs SET "+prefix+"_daily_count = "+prefix+"_daily_count + 1, "+prefix+"_last_run_at = ?, "+prefix+"_last_friend_qq = ?, updated_at = ? WHERE qq_binding_id = ?", now, friend, now, bindingID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO pet_auto_control_logs
		(qq_binding_id, action, activity, option_name, success, message, details, created_at)
		VALUES (?, ?, '', ?, 1, ?, ?, ?)`, bindingID, action, friend, message, string(result), now); err != nil {
		return err
	}
	return tx.Commit()
}
