package autocontrol

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"qq-pet/backend/internal/timeutil"
)

const (
	activityRestrictionCode  = 135080
	activityRestrictionLimit = 3
	restrictedStartRetry     = 2 * time.Minute
)

type activityStartGuard struct {
	failures  int
	retryAtNS int64
	version   int64
}

// ActivityStartProtection is display-only. The saved guard is not accepted in
// a configuration update, and only a genuinely new plan entry can unlock it.
type ActivityStartProtection struct {
	Code     int    `json:"code"`
	Failures int    `json:"failures"`
	Paused   bool   `json:"paused"`
	RetryAt  string `json:"retry_at,omitempty"`
}

func (g activityStartGuard) blocked(now time.Time) bool {
	return g.failures >= activityRestrictionLimit || g.retryAtNS > now.UnixNano()
}

func (g activityStartGuard) protection() *ActivityStartProtection {
	if g.failures == 0 {
		return nil
	}
	p := &ActivityStartProtection{
		Code: activityRestrictionCode, Failures: g.failures, Paused: g.failures >= activityRestrictionLimit,
	}
	if !p.Paused && g.retryAtNS > 0 {
		p.RetryAt = time.Unix(0, g.retryAtNS).In(timeutil.Beijing).Format(time.RFC3339)
	}
	return p
}

func LoadActivityStartProtection(ctx context.Context, db configStore, id int64) (*ActivityStartProtection, error) {
	var g activityStartGuard
	err := db.QueryRowContext(ctx, `SELECT start_restricted_failures, start_retry_at_ns
		FROM pet_auto_control_configs WHERE qq_binding_id=?`, id).Scan(&g.failures, &g.retryAtNS)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return g.protection(), err
}

func (g *activityStartGuard) update(ctx context.Context, db configStore, id int64, failures int, retryAtNS int64) (bool, error) {
	result, err := db.ExecContext(ctx, `UPDATE pet_auto_control_configs
		SET start_restricted_failures=?, start_retry_at_ns=?, start_guard_version=start_guard_version+1
		WHERE qq_binding_id=? AND start_guard_version=?`,
		failures, retryAtNS, id, g.version)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	g.failures, g.retryAtNS, g.version = failures, retryAtNS, g.version+1
	return true, nil
}

func (g *activityStartGuard) reject(ctx context.Context, db configStore, id int64, now time.Time) (bool, error) {
	if g.blocked(now) {
		return false, nil
	}
	failures := g.failures + 1
	var retryAtNS int64
	if failures < activityRestrictionLimit {
		retryAtNS = now.Add(restrictedStartRetry).UnixNano()
	}
	return g.update(ctx, db, id, failures, retryAtNS)
}

func (g *activityStartGuard) clear(ctx context.Context, db configStore, id int64) (bool, error) {
	if g.failures == 0 || g.failures >= activityRestrictionLimit {
		return false, nil
	}
	return g.update(ctx, db, id, 0, 0)
}

func unlockActivityStartGuard(ctx context.Context, db configStore, id int64) error {
	_, err := db.ExecContext(ctx, `UPDATE pet_auto_control_configs
		SET start_restricted_failures=0, start_retry_at_ns=0, start_guard_version=start_guard_version+1
		WHERE qq_binding_id=? AND start_restricted_failures>=?`, id, activityRestrictionLimit)
	return err
}

func (s *Scheduler) clearActivityStartStreak(ctx context.Context, id int64, guard *activityStartGuard) {
	if guard.failures == 0 {
		return
	}
	// The game result is already known; store the transition even if the
	// request context ended after receiving it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if _, err := guard.clear(ctx, s.db, id); err != nil {
		s.log.Error("活动启动保护状态清除失败", "binding_id", id, "error", err)
	}
}

type pendingActivityRestriction struct {
	guard            activityStartGuard
	observed         time.Time
	activity, option string
	reason           string
}

func (s *Scheduler) persistActivityRestriction(ctx context.Context, id int64, pending pendingActivityRestriction) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	applied, err := pending.guard.reject(ctx, s.db, id, pending.observed)
	if err != nil || !applied {
		return err
	}
	text := fmt.Sprintf("游戏端限制（135080），连续失败 %d/%d，暂停 2 分钟后再试", pending.guard.failures, activityRestrictionLimit)
	if pending.guard.failures == activityRestrictionLimit {
		text = "游戏端限制（135080），连续失败 3 次，主活动已暂停；重新添加任务后解除本站暂停"
	}
	s.record(id, "start", pending.activity, pending.option, false, text, pending.reason)
	return nil
}

// Explicitly rejected starts never enter immediate hire fallback/reselection.
// An unknown transport result neither adds nor clears a confirmed rejection.
func (s *Scheduler) observeActivityStartError(ctx context.Context, id int64, guard *activityStartGuard, activity, option string, err error) bool {
	if isExpectedBusinessError(err, activityRestrictionCode) {
		pending := pendingActivityRestriction{guard: *guard, observed: timeutil.Current(), activity: activity, option: option, reason: err.Error()}
		if storeErr := s.persistActivityRestriction(ctx, id, pending); storeErr != nil {
			// Keep this binding fail-closed until its already-received rejection
			// can be stored. Never repeat the game request to repair storage.
			s.pendingActivityRestrictions.Store(id, pending)
			s.log.Error("活动启动保护状态保存失败", "binding_id", id, "error", storeErr)
		}
		return true
	}
	if isConfirmedStartRejection(err) {
		s.clearActivityStartStreak(ctx, id, guard)
	}
	return false
}

func isConfirmedStartRejection(err error) bool {
	code, ok := businessErrorCode(err)
	// 1000100 和 135xxx / 136xxx 是服务端明确拒绝，不把框架或 HTTP
	// 错误（例如连接中断、超时、502）当作写请求一定未执行的依据。
	return ok && (code == 1000100 || (code >= 135000 && code < 137000))
}

// Allow an already-tracked activity to settle even while new starts are
// blocked. This query runs only for accounts in cooldown or paused.
func hasTrackedActivity(ctx context.Context, db configStore, id int64) (bool, error) {
	var tracked bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS(
	SELECT 1 FROM pet_auto_control_states WHERE qq_binding_id=? AND (current_story_id<>'' OR settlement_pending=1))`, id).Scan(&tracked)
	return tracked, err
}
