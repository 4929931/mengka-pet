package autocontrol

import (
	"context"
	"errors"

	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/timeutil"
)

var switchFields = map[string]func(*Config) *bool{
	"enabled":                      func(c *Config) *bool { return &c.Enabled },
	"auto_feed_enabled":            func(c *Config) *bool { return &c.AutoFeedEnabled },
	"auto_bathe_enabled":           func(c *Config) *bool { return &c.AutoBatheEnabled },
	"auto_poke_enabled":            func(c *Config) *bool { return &c.AutoPokeEnabled },
	"auto_feed_friend_enabled":     func(c *Config) *bool { return &c.AutoFeedFriendEnabled },
	"auto_bathe_friend_enabled":    func(c *Config) *bool { return &c.AutoBatheFriendEnabled },
	"auto_coin_bag_self_enabled":   func(c *Config) *bool { return &c.AutoCoinBagSelfEnabled },
	"auto_coin_bag_friend_enabled": func(c *Config) *bool { return &c.AutoCoinBagFriendEnabled },
	"auto_touch_friend_enabled":    func(c *Config) *bool { return &c.AutoTouchFriendEnabled },
	"auto_daily_share_enabled":     func(c *Config) *bool { return &c.AutoDailyShareEnabled },
	"auto_hire_enabled":            func(c *Config) *bool { return &c.AutoHireEnabled },
}

var ErrUnknownSwitch = errors.New("未知的自动控制开关")

// SaveSwitch changes only the requested setting. An invalid unsaved plan
// must never prevent stopping a task, and toggling must not reset progress.
func SaveSwitch(ctx context.Context, db database.Store, bindingID int64, name string, enabled bool) error {
	if switchFields[name] == nil {
		return ErrUnknownSwitch
	}
	defer mokant.LockAutomationSwitch(bindingID)()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := timeutil.Now()
	if _, err = tx.ExecContext(ctx, `INSERT INTO pet_auto_control_configs (qq_binding_id,enabled,created_at,updated_at)
		VALUES (?,0,?,?) ON CONFLICT(qq_binding_id) DO NOTHING`, bindingID, now, now); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE pet_auto_control_configs SET `+name+`=?,updated_at=?
		WHERE qq_binding_id=? AND `+name+`<>?`, enabled, now, bindingID, enabled)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed > 0 {
		message := "功能开关已关闭"
		if enabled {
			message = "功能开关已开启"
		}
		if name == "enabled" {
			message = "总开关已关闭"
			if enabled {
				message = "总开关已开启"
			}
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO pet_auto_control_logs
			(qq_binding_id,action,success,message,details,created_at) VALUES (?,'config',1,?,?,?)`,
			bindingID, message, name, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type feature string

const (
	mainActivity  feature = "enabled=1"
	workHire      feature = "enabled=1 AND auto_hire_enabled=1"
	petFeed       feature = "auto_feed_enabled=1"
	petBathe      feature = "auto_bathe_enabled=1"
	friendPoke    feature = "auto_poke_enabled=1"
	friendFeed    feature = "auto_feed_friend_enabled=1"
	friendBathe   feature = "auto_bathe_friend_enabled=1"
	selfCoinBag   feature = "auto_coin_bag_self_enabled=1"
	friendCoinBag feature = "auto_coin_bag_friend_enabled=1"
	friendTouch   feature = "auto_touch_friend_enabled=1"
	dailyShare    feature = "auto_daily_share_enabled=1"
)

// Only package-defined SQL predicates go here; no user-controlled SQL.
func (s *Scheduler) featureEnabled(ctx context.Context, id int64, flag feature) bool {
	var enabled bool
	err := s.db.QueryRowContext(ctx,
		"SELECT "+string(flag)+" FROM pet_auto_control_configs WHERE qq_binding_id=?", id).Scan(&enabled)
	return err == nil && enabled
}

func (s *Scheduler) guard(ctx context.Context, id int64, flag feature) context.Context {
	return mokant.WithActionGuard(ctx, id, func(checkCtx context.Context) bool {
		return !s.quietNow(checkCtx, id) && s.featureEnabled(checkCtx, id, flag)
	})
}
