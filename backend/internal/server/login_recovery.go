package server

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"

	"qq-pet/backend/internal/autocontrol"
	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/timeutil"
)

var pendingQQReconnects sync.Map

type automaticLoginKey struct{}

type reconnectKey struct {
	db     database.Store
	selfID int64
}

func autoReconnectEligible(ctx context.Context, db database.Store, qq string) (int64, bool) {
	var userID int64
	var blocked, manual bool
	err := db.QueryRowContext(ctx, `SELECT user_id,auto_reconnect_blocked,manual_offline
		FROM qq_bindings WHERE qq_number=?`, qq).Scan(&userID, &blocked, &manual)
	return userID, err == nil && !blocked && !manual
}

// Online notifications restore only the existing switches. They must not turn
// deliberately disabled automation back on or override a manual offline.
func restoreQQOnline(ctx context.Context, db database.Store, scheduler *autocontrol.Scheduler, selfID int64) {
	qq := strconv.FormatInt(selfID, 10)
	var bindingID int64
	var manual bool
	if db.QueryRowContext(ctx, `SELECT id,manual_offline
		FROM qq_bindings WHERE qq_number=?`, qq).Scan(&bindingID, &manual) != nil || manual {
		return
	}
	if _, err := db.ExecContext(ctx, `UPDATE qq_bindings SET auto_reconnect_blocked=0,updated_at=?
		WHERE id=? AND manual_offline=0`, timeutil.Now(), bindingID); err != nil {
		return
	}
	config, err := autocontrol.LoadConfig(ctx, db, bindingID)
	if err == nil && scheduler != nil && (config.Enabled || autocontrol.HasAnyIndependentFeature(config)) {
		scheduler.StartBinding(context.Background(), bindingID, qq)
	}
}

func finishAccountLogin(ctx context.Context, db database.Store, scheduler *autocontrol.Scheduler, userID, selfID int64, qq string) {
	if automatic, _ := ctx.Value(automaticLoginKey{}).(bool); automatic {
		restoreQQOnline(ctx, db, scheduler, selfID)
		return
	}
	completeQQLogin(ctx, db, scheduler, userID, qq)
}

// QR confirmation acknowledges verification, not necessarily an online bot.
func decodeQRLoginResult(raw json.RawMessage) mokantLoginResult {
	result := decodeMokantLoginResult(raw)
	var body map[string]any
	if json.Unmarshal(raw, &body) == nil && result.Next != "done" {
		if result.Next == "" || result.Code == 5033 {
			return mokantLoginResult{Code: 140022010, Next: "security", Message: "等待扫码验证及框架继续登录"}
		}
	}
	return result
}

func decodeSMSLoginResult(raw json.RawMessage) mokantLoginResult {
	result := decodeMokantLoginResult(raw)
	var body struct {
		Next   string         `json:"next"`
		Result map[string]any `json:"result"`
	}
	if json.Unmarshal(raw, &body) == nil && body.Next == "" {
		if _, pending := body.Result["state"]; pending {
			return mokantLoginResult{Code: 5033, Next: "failed", Message: "短信验证尚未确认"}
		}
	}
	return result
}

func securitySessionRejected(err error) bool {
	var rejected *mokant.ActionError
	if !errors.As(err, &rejected) {
		return false
	}
	message := strings.ToLower(rejected.Message)
	return strings.Contains(message, "离线") || strings.Contains(message, "会话已过期") ||
		strings.Contains(message, "不是登录中") || strings.Contains(message, "session expired")
}
