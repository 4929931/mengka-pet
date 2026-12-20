package autopk

import (
	"context"
	"testing"
	"time"

	"qq-pet/backend/internal/database"
)

func TestNormalizeStartTimeAndReached(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "01:00"},
		{"  ", "01:00"},
		{"bad", "01:00"},
		{"25:99", "01:00"},
		{"08:30", "08:30"},
		{" 1:05 ", "01:05"},
	}
	for _, tc := range cases {
		if got := NormalizeStartTime(tc.in); got != tc.want {
			t.Errorf("NormalizeStartTime(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	now := time.Date(2026, 12, 20, 0, 30, 0, 0, time.Local)
	if startTimeReached("01:00", now) {
		t.Error("00:30 should not have reached 01:00")
	}
	if !startTimeReached("00:30", now) {
		t.Error("00:30 should have reached 00:30")
	}
	if startTimeReached("bad", now) {
		t.Error("invalid time should fall back to 01:00 (not reached at 00:30)")
	}
}

func TestPKStartTimeDefaultAndPersistence(t *testing.T) {
	db, err := database.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO qq_bindings (id,qq_number) VALUES (1,'10001')`); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	cfg, err := LoadConfig(ctx, db, 1)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StartTime != "01:00" {
		t.Fatalf("default start time = %q, want 01:00", cfg.StartTime)
	}
	 
	cfg.StartTime = "23:15"
	cfg.TargetStarts = 10
	cfg.HireRecallInterval = 2
	cfg.OpponentMode = PKOpponentSafe
	if err := SaveConfig(ctx, db, 1, cfg); err != nil {
		t.Fatal(err)
	}
	saved, err := LoadConfig(ctx, db, 1)
	if err != nil || saved.StartTime != "23:15" {
		t.Fatalf("saved start time = %q err=%v", saved.StartTime, err)
	}
	s := NewScheduler(db, nil, nil)
	if err := s.Enable(ctx, 1, "10001"); err != nil {
		t.Fatal(err)
	}
	enabledCfg, err := LoadConfig(ctx, db, 1)
	if err != nil || enabledCfg.StartTime != "23:15" || !enabledCfg.Enabled {
		t.Fatalf("enable changed custom start time: %+v err=%v", enabledCfg, err)
	}
	 
	saved.StartTime = "25:00"
	if err := SaveConfig(ctx, db, 1, saved); err != nil {
		t.Fatal(err)
	}
	fallback, err := LoadConfig(ctx, db, 1)
	if err != nil || fallback.StartTime != "01:00" {
		t.Fatalf("invalid start time fallback = %q err=%v", fallback.StartTime, err)
	}
}
