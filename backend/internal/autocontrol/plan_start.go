package autocontrol

import (
	"context"
	"errors"
	"time"

	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/timeutil"
)

// 与前端 plan-start.js 共用 ~sNNNN 末尾标记，NNNN 为北京时间零点后的分钟数。
// 只解开最外层的完整标记，旧 ID（包括超范围或残缺的后缀）保持原样。
func decodePlanID(id string) (string, int) {
	start := len(id) - 6
	if start <= 0 || id[start:start+2] != "~s" {
		return id, 0
	}
	minute := 0
	for i := start + 2; i < len(id); i++ {
		if id[i] < '0' || id[i] > '9' {
			return id, 0
		}
		minute = minute*10 + int(id[i]-'0')
	}
	if minute >= 24*60 {
		return id, 0
	}
	return id[:start], minute
}

func planBaseID(id string) string {
	base, _ := decodePlanID(id)
	return base
}

func planWaitingUntil(id string, now time.Time) (int, bool) {
	_, minute := decodePlanID(id)
	local := now.In(timeutil.Beijing)
	return minute, local.Hour()*60+local.Minute() < minute
}

// 用户可能在探测好友或查询活动期间修改计划。发送前再检查排在首位的
// 条目和雇佣规则，发现变更时留给下一轮重新选择，避免按旧名单开工。
func (s *Scheduler) guardPlanStart(ctx context.Context, bindingID int64, item PlanItem, hired bool) context.Context {
	return mokant.WithActionGuard(ctx, bindingID, func(check context.Context) bool {
		cfg, err := LoadConfig(check, s.db, bindingID)
		if err != nil || !cfg.Enabled || s.quietNow(check, bindingID) {
			return false
		}
		next, ok := nextPlanItem(cfg)
		if !ok || next.ID != item.ID || !planItemDefinitionEqual(next, item) ||
			next.WorkHireMode != item.WorkHireMode || next.WorkHireFriendQQ != item.WorkHireFriendQQ {
			return false
		}
		_, waiting := planWaitingUntil(next.ID, timeutil.Current())
		return !waiting && (!hired || next.WorkHireMode != "" || cfg.AutoHireEnabled)
	})
}

// 启动和跳过都有可能在读配置后等待网络。只修改已提交的最新条目，
// 防止旧快照覆盖用户刚保存的时间、名单或其他条目的进度。
func editPlanItem(ctx context.Context, db database.Store, bindingID int64, itemID string, edit func(*PlanItem)) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	cfg, err := LoadConfig(ctx, tx, bindingID)
	if err != nil {
		return err
	}
	for i := range cfg.Plan {
		if planBaseID(cfg.Plan[i].ID) != planBaseID(itemID) {
			continue
		}
		edit(&cfg.Plan[i])
		if err := savePlanProgress(ctx, tx, bindingID, cfg.Plan); err != nil {
			return err
		}
		return tx.Commit()
	}
	return errors.New("每日计划条目不存在")
}

func ResetDailyPlan(ctx context.Context, db database.Store, bindingID int64) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := savePlanProgress(ctx, tx, bindingID, []PlanItem{}); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE pet_auto_control_states SET message='??????????????????', last_action='reset_plan', updated_at=? WHERE qq_binding_id=?`, timeutil.Now(), bindingID); err != nil {
		return err
	}
	return tx.Commit()
}
