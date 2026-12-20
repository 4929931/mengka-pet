package autocontrol

import (
	"context"
	"testing"
	"time"
)

func TestPlanStartMinuteAndOrder(t *testing.T) {
	for _, tc := range []struct {
		id, base string
		minute   int
	}{
		{"old", "old", 0}, {"old~s0000", "old", 0}, {"p~s1439", "p", 1439},
		{"p~s1440", "p~s1440", 0}, {"~s0480", "~s0480", 0},
		{"p~s+480", "p~s+480", 0}, {"p~s0480~s0500", "p~s0480", 500},
	} {
		base, minute := decodePlanID(tc.id)
		if base != tc.base || minute != tc.minute {
			t.Fatalf("decodePlanID(%q) = %q, %d", tc.id, base, minute)
		}
	}
	cfg := Config{Plan: []PlanItem{
		{ID: "first~s0480", Activity: "work", ControlMode: "count", Count: 1},
		{ID: "second", Activity: "school", ControlMode: "count", Count: 1},
	}}
	first, ok := nextPlanItem(cfg)
	if !ok || first.ID != "first~s0480" {
		t.Fatal("next item must keep plan order even before its start time")
	}
	eight := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	if _, waiting := planWaitingUntil(first.ID, eight.Add(-time.Second)); !waiting {
		t.Fatal("07:59:59 Beijing must wait")
	}
	if _, waiting := planWaitingUntil(first.ID, eight); waiting {
		t.Fatal("08:00 Beijing should run")
	}
	cfg.Plan[0].Completed = true
	if next, ok := nextPlanItem(cfg); !ok || next.ID != "second" {
		t.Fatal("completed item blocked next plan")
	}
	if validatePlanIDs([]PlanItem{{ID: "a"}, {ID: "a~s0001"}}) == nil {
		t.Fatal("ambiguous base IDs were accepted")
	}
}

func TestPlanStartChangedDuringActivityKeepsSettlementAndLatestProgress(t *testing.T) {
	ctx := context.Background()
	s := newCompletionFixture(t)
	cfg := guardConfig(t, s.db, 1)
	cfg.Plan[0].ID = "p1~s0600"
	cfg.Plan[0].Count = 1
	cfg.AutoPokeInterval, cfg.AutoFeedFriendInterval, cfg.AutoBatheFriendInterval = 10, 60, 60
	if err := SaveConfig(ctx, s.db, 1, cfg); err != nil {
		t.Fatal(err)
	}
	if err := finishCompletionFixture(s); err != nil {
		t.Fatal(err)
	}
	saved := guardConfig(t, s.db, 1).Plan[0]
	if saved.ID != "p1~s0600" || !saved.Completed || saved.ExecutedCount != 1 || saved.ExecutedSeconds < 600 {
		t.Fatalf("old ID did not settle against changed schedule: %+v", saved)
	}
	// 此前打开的编辑器不含这次结算数据，应以服务端最新进度为准。
	cfg.Plan[0].ID = "p1~s1200"
	if err := SaveConfigSettings(ctx, s.db, 1, cfg); err != nil {
		t.Fatal(err)
	}
	updated := guardConfig(t, s.db, 1).Plan[0]
	if updated.ID != "p1~s1200" || !updated.Completed ||
		updated.ExecutedCount != 1 || updated.ExecutedSeconds != saved.ExecutedSeconds {
		t.Fatalf("time change discarded current progress: %+v", updated)
	}
	if err := resetDailyConfig(ctx, s.db, 1, "2027-02-01"); err != nil {
		t.Fatal(err)
	}
	reset := guardConfig(t, s.db, 1).Plan[0]
	if reset.ID != updated.ID || reset.Completed || reset.ExecutedCount != 0 || reset.ExecutedSeconds != 0 {
		t.Fatalf("daily reset lost time or retained progress: %+v", reset)
	}
}

func TestTimeEditDoesNotUnlockPausedPlan(t *testing.T) {
	db := activityGuardFixture(t)
	now := time.Now()
	for i := 0; i < activityRestrictionLimit; i++ {
		requireRejectedStart(t, db, 1, now.Add(time.Duration(i)*restrictedStartRetry))
	}
	cfg := guardConfig(t, db, 1)
	cfg.Plan[0].ID += "~s1000"
	if err := SaveConfig(context.Background(), db, 1, cfg); err != nil {
		t.Fatal(err)
	}
	if guardConfig(t, db, 1).startGuard != cfg.startGuard {
		t.Fatal("time-only edit incorrectly treated as a new plan")
	}
}

func TestTimeEditKeepsOlderSchoolProgressWithDefaultTarget(t *testing.T) {
	ctx := context.Background()
	s := newCompletionFixture(t)
	if err := finishCompletionFixture(s); err != nil {
		t.Fatal(err)
	}
	cfg := guardConfig(t, s.db, 1)
	cfg.Plan[0].ID = "p1~s0480"
	cfg.AutoPokeInterval, cfg.AutoFeedFriendInterval, cfg.AutoBatheFriendInterval = 10, 60, 60
	if err := SaveConfig(ctx, s.db, 1, cfg); err != nil {
		t.Fatal(err)
	}
	if item := guardConfig(t, s.db, 1).Plan[0]; item.ExecutedCount != 1 || item.ExecutedSeconds < 600 {
		t.Fatalf("default school target discarded progress: %+v", item)
	}
}
