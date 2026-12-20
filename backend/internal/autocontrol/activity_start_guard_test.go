package autocontrol

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/timeutil"
)

func activityGuardFixture(t *testing.T) database.Store {
	t.Helper()
	db := newPokeWaitTestDB(t)
	if _, err := db.Exec(`INSERT INTO qq_bindings(id,qq_number) VALUES (1,'10001'), (2,'10002')`); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{1, 2} {
		config := Config{Enabled: true, AutoPokeInterval: 10, AutoFeedFriendInterval: 60, AutoBatheFriendInterval: 60, Plan: []PlanItem{
			{ID: "original", Activity: "adventure", ControlMode: "count", Count: 4},
		}}
		if err := SaveConfig(context.Background(), db, id, config); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func guardConfig(t *testing.T, db database.Store, id int64) Config {
	t.Helper()
	config, err := LoadConfig(context.Background(), db, id)
	if err != nil {
		t.Fatal(err)
	}
	return config
}

func requireRejectedStart(t *testing.T, db database.Store, id int64, now time.Time) activityStartGuard {
	t.Helper()
	g := guardConfig(t, db, id).startGuard
	if applied, err := g.reject(context.Background(), db, id, now); !applied || err != nil {
		t.Fatalf("confirmed rejection not saved: applied=%v error=%v", applied, err)
	}
	return g
}

func TestActivityStartGuardWaitsTwoMinutesThenPausesAtThirdRejection(t *testing.T) {
	db := activityGuardFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 20, 10, 0, 0, 0, timeutil.Beijing)
	g := requireRejectedStart(t, db, 1, now)
	if g.failures != 1 || !g.blocked(now.Add(2*time.Minute-time.Nanosecond)) || g.blocked(now.Add(2*time.Minute)) {
		t.Fatalf("wrong retry window: %+v", g)
	}
	if applied, err := g.reject(ctx, db, 1, now.Add(time.Minute)); applied || err != nil {
		t.Fatalf("counted failure during a cooldown: %v %v", applied, err)
	}
	p, err := LoadActivityStartProtection(ctx, db, 1)
	if err != nil || p == nil || p.Paused || p.Failures != 1 || p.RetryAt != "2026-11-20T10:02:00+08:00" {
		t.Fatalf("wrong UI protection: %+v %v", p, err)
	}
	g = requireRejectedStart(t, db, 1, now.Add(2*time.Minute))
	if g.failures != 2 || !g.blocked(now.Add(4*time.Minute-time.Nanosecond)) {
		t.Fatalf("second rejection lost its cooldown: %+v", g)
	}
	g = requireRejectedStart(t, db, 1, now.Add(4*time.Minute))
	if err := resetDailyConfig(ctx, db, 1, "2026-11-21"); err != nil {
		t.Fatal(err)
	}
	reloaded := guardConfig(t, db, 1).startGuard
	if reloaded != g || !reloaded.blocked(now.Add(7*24*time.Hour)) || !reloaded.protection().Paused ||
		reloaded.protection().RetryAt != "" || guardConfig(t, db, 2).startGuard.failures != 0 {
		t.Fatalf("pause must be durable and binding-scoped: %+v", reloaded)
	}
}

func TestActivityStartGuardUnlocksOnlyWhenNewPlanPersists(t *testing.T) {
	db := activityGuardFixture(t)
	ctx := context.Background()
	now := time.Now()
	for i := 0; i < activityRestrictionLimit; i++ {
		requireRejectedStart(t, db, 1, now.Add(time.Duration(i)*restrictedStartRetry))
	}
	paused := guardConfig(t, db, 1).startGuard
	if paused.failures != 3 {
		t.Fatalf("guard not paused: %+v", paused)
	}
	previous := guardConfig(t, db, 1)
	previous.Plan[0].ExecutedCount = 2
	if err := savePlanProgress(ctx, db, 1, previous.Plan); err != nil {
		t.Fatal(err)
	}
	previous.Enabled = false
	previous.Plan[0].Count = 5
	if err := SaveConfig(ctx, db, 1, previous); err != nil {
		t.Fatal(err)
	}
	previous.Enabled = true
	if err := SaveConfig(ctx, db, 1, previous); err != nil {
		t.Fatal(err)
	}
	invalid := previous
	invalid.Plan = append(append([]PlanItem(nil), previous.Plan...), PlanItem{ID: "invalid", Activity: "adventure", ControlMode: "count"})
	if err := SaveConfig(ctx, db, 1, invalid); err == nil {
		t.Fatal("accepted an invalid new task")
	}
	if saved := guardConfig(t, db, 1); saved.startGuard != paused || saved.Plan[0].ExecutedCount != 2 {
		t.Fatalf("ordinary edits, toggling or an invalid task changed pause or progress: %+v", saved)
	}
	added := previous
	added.Plan = append(append([]PlanItem(nil), previous.Plan...), PlanItem{ID: "added", Activity: "school", ControlMode: "count", Count: 1})
	if _, err := db.Exec(`CREATE TRIGGER fail_start_unlock BEFORE UPDATE OF start_restricted_failures
		ON pet_auto_control_configs WHEN OLD.start_restricted_failures=3 AND NEW.start_restricted_failures=0
		BEGIN SELECT RAISE(ABORT, 'test unlock failure'); END;`); err != nil {
		t.Fatal(err)
	}
	if err := SaveConfig(ctx, db, 1, added); err == nil {
		t.Fatal("plan save passed despite failed unlock")
	}
	if saved := guardConfig(t, db, 1); saved.startGuard != paused || len(saved.Plan) != 1 {
		t.Fatal("plan and guard did not roll back together")
	}
	if _, err := db.Exec(`DROP TRIGGER fail_start_unlock`); err != nil {
		t.Fatal(err)
	}
	if err := SaveConfig(ctx, db, 1, added); err != nil {
		t.Fatal(err)
	}
	if saved := guardConfig(t, db, 1); saved.startGuard.failures != 0 || saved.startGuard.version <= paused.version ||
		len(saved.Plan) != 2 || saved.Plan[0].ExecutedCount != 2 {
		t.Fatalf("new task did not unlock safely: %+v", saved)
	}
}

func TestActivityStartGuardDoesNotTreatUnknownResultAsARejection(t *testing.T) {
	db := activityGuardFixture(t)
	s := NewScheduler(db, nil, slog.Default())
	ctx := context.Background()
	g := requireRejectedStart(t, db, 1, time.Now().Add(-restrictedStartRetry))
	for _, err := range []error{nil, context.DeadlineExceeded, errors.New("websocket closed"), errors.New("action failed: code=502")} {
		if isHireRejected(err) || s.observeActivityStartError(ctx, 1, &g, "work", "option", err) || g.failures != 1 {
			t.Fatalf("unknown result altered protection or permitted reissue: error=%v guard=%+v", err, g)
		}
	}
	if s.observeActivityStartError(ctx, 1, &g, "work", "option", errors.New("QQ宠物 OIDB 失败: code=135054")) || g.failures != 0 {
		t.Fatal("a distinct confirmed game result did not break the streak")
	}
	restriction := errors.New("action failed: code=0 OIDB errorCode=135080")
	if isHireRejected(restriction) || !s.observeActivityStartError(ctx, 1, &g, "work", "option", restriction) {
		t.Fatal("explicit restriction must stop work-hire fallback")
	}
	saved := guardConfig(t, db, 1).startGuard
	if saved.failures != 1 {
		t.Fatalf("expected a fresh streak: %+v", saved)
	}
	logs, err := LoadLogs(ctx, db, 1, 2)
	if err != nil || len(logs) == 0 || !strings.Contains(logs[0].Message, "2 分钟") || logs[0].Details != restriction.Error() {
		t.Fatalf("restriction did not preserve notice: %+v %v", logs, err)
	}
	// No framework is attached: an idle account on cooldown must return
	// before any remote activity readiness, prep, or new startup.
	s.runBinding(ctx, 1, "10001")
}

func TestActivityStartGuardOldVersionCannotRestoreARejection(t *testing.T) {
	db := activityGuardFixture(t)
	ctx := context.Background()
	t0 := time.Now()
	_ = requireRejectedStart(t, db, 1, t0)
	stale := requireRejectedStart(t, db, 1, t0.Add(restrictedStartRetry))
	_ = requireRejectedStart(t, db, 1, t0.Add(2*restrictedStartRetry))
	added := guardConfig(t, db, 1)
	added.Plan = append(added.Plan, PlanItem{ID: "next", Activity: "adventure", ControlMode: "count", Count: 1})
	if err := SaveConfig(ctx, db, 1, added); err != nil {
		t.Fatal(err)
	}
	if applied, err := stale.reject(ctx, db, 1, t0.Add(3*restrictedStartRetry)); applied || err != nil ||
		guardConfig(t, db, 1).startGuard.failures != 0 {
		t.Fatalf("old start response replaced an unlocked guard: applied=%v error=%v", applied, err)
	}
}
