package autocontrol

import (
	"context"
	"testing"
	"time"

	"qq-pet/backend/internal/timeutil"
)

func TestRhythmQuietHoursBeijingBoundaries(t *testing.T) {
	r := Rhythm{QuietEnabled: true, QuietStart: "23:00", QuietEnd: "07:00"}
	for _, tt := range []struct {
		hour, minute int
		want         bool
	}{{14, 59, false}, {15, 0, true}, {22, 59, true}, {23, 0, false}} {
		now := time.Date(2026, 12, 17, tt.hour, tt.minute, 0, 0, time.UTC)
		if r.QuietAt(now) != tt.want {
			t.Errorf("quiet at %s: want %v", now, tt.want)
		}
	}
	r.QuietStart, r.QuietEnd = "10:00", "12:00"
	if !r.QuietAt(time.Date(2026, 12, 17, 11, 0, 0, 0, timeutil.Beijing)) ||
		r.QuietAt(time.Date(2026, 12, 17, 12, 0, 0, 0, timeutil.Beijing)) {
		t.Fatal("same-day quiet hours must include the start and exclude the end")
	}
}

func TestAdventureCooldownUsesSavedIntervalAfterSettlement(t *testing.T) {
	s := newCompletionFixture(t)
	r, err := LoadRhythm(t.Context(), s.db, 1)
	if err != nil {
		t.Fatal(err)
	}
	r.TaskIntervalSeconds, r.AdventureIntervalSeconds = 80, 7
	if err := SaveRhythm(t.Context(), s.db, 1, r); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE pet_auto_control_states SET current_activity='adventure' WHERE qq_binding_id=1`); err != nil {
		t.Fatal(err)
	}
	before := timeutil.Current()
	if err := s.completeActivity(t.Context(), 1, "6100-story", "p1", "adventure", "trip", 600); err != nil {
		t.Fatal(err)
	}
	state, err := LoadState(t.Context(), s.db, 1)
	deadline := time.Unix(0, state.nextActivityStartNS)
	if err != nil || deadline.Before(before.Add(7*time.Second)) || deadline.After(timeutil.Current().Add(7*time.Second)) {
		t.Fatalf("adventure used wrong cooldown: %v (%v)", deadline, err)
	}
	r.AdventureIntervalSeconds = 31
	if err := SaveRhythm(t.Context(), s.db, 1, r); err == nil {
		t.Fatal("out of range interval accepted")
	}
	loaded, err := LoadRhythm(t.Context(), s.db, 1)
	if err != nil || loaded.AdventureIntervalSeconds != 7 {
		t.Fatalf("invalid save replaced settings: %+v %v", loaded, err)
	}
}

func TestRhythmSettlementWaitAndCooldownDuringQuietHours(t *testing.T) {
	ctx := context.Background()
	s, _, phase, starts := newHandoffFixture(t, "idle")
	rhythm, err := LoadRhythm(ctx, s.db, 1)
	if err != nil || rhythm.QuietEnabled || rhythm.DetectionIntervalSeconds != 15 {
		t.Fatalf("unexpected defaults: %+v (%v)", rhythm, err)
	}
	now := timeutil.Current()
	rhythm.QuietEnabled = true
	rhythm.QuietStart = now.Add(-time.Hour).Format("15:04")
	rhythm.QuietEnd = now.Add(time.Hour).Format("15:04")
	rhythm.TaskIntervalSeconds = 80
	rhythm.SettlementWaitSeconds = 40
	rhythm.DetectionIntervalSeconds = 25
	if err := SaveRhythm(ctx, s.db, 1, rhythm); err != nil {
		t.Fatal(err)
	}
	const story = "6100-rhythm-school"
	if err := s.startPlanActivity(ctx, 1, "p1", story, "school", "course", 600); err != nil {
		t.Fatal(err)
	}
	phase.Store(0)
	s.runBinding(ctx, 1, "10001")
	state, err := LoadState(ctx, s.db, 1)
	if err != nil || state.CurrentStoryID != story || state.SettlementPending || s.workers[1].nextInterval != 25*time.Second {
		t.Fatalf("early settlement or incorrect detection interval: %+v (%v)", state, err)
	}
	var ready int64
	if err := s.db.QueryRow("SELECT settlement_ready_ns FROM pet_auto_control_states WHERE qq_binding_id=1").Scan(&ready); err != nil || ready == 0 {
		t.Fatalf("settlement wait was not persisted: %v", err)
	}
	if _, err := s.db.Exec("UPDATE pet_auto_control_states SET settlement_ready_ns=? WHERE qq_binding_id=1", now.Add(-time.Minute).UnixNano()); err != nil {
		t.Fatal(err)
	}
	s.workers[1] = &bindingWorker{}
	before := time.Now()
	s.runBinding(ctx, 1, "10001")
	state, err = LoadState(ctx, s.db, 1)
	deadline := time.Unix(0, state.nextActivityStartNS)
	if err != nil || state.CurrentStoryID != "" || deadline.Before(before.Add(80*time.Second)) || deadline.After(time.Now().Add(80*time.Second)) {
		t.Fatalf("quiet hours prevented settlement or cooldown was incorrect: %+v (%v)", state, err)
	}
	expireTestActivityCooldown(t, s)
	s.runBinding(ctx, 1, "10001")
	if starts.Load() != 0 {
		t.Fatal("a new activity started during quiet hours")
	}
	rhythm.QuietEnabled = false
	if err := SaveRhythm(ctx, s.db, 1, rhythm); err != nil {
		t.Fatal(err)
	}
	s.runBinding(ctx, 1, "10001")
	if starts.Load() != 1 {
		t.Fatal("daily plan did not resume")
	}
}
