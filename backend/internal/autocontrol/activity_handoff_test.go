package autocontrol

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"qq-pet/backend/internal/taskgroups"
	"qq-pet/backend/internal/timeutil"
)

const handoffTestStory = "6100-old-school"

func newHandoffFixture(t *testing.T, mode string) (*Scheduler, *bindingWorker, *atomic.Int64, *atomic.Int64) {
	t.Helper()
	var phase, starts, quickReads atomic.Int64
	idle := func() any { return map[string]any{"state_code": 0, "remaining_seconds": 0} }
	busy := func(story string) any {
		return map[string]any{"state_code": 2, "story_id": story, "remaining_seconds": 60}
	}
	s := newFriendCareFixture(t, 0, func(action string, _ map[string]any) (any, error) {
		switch action {
		case "get_bot_list":
			return []any{map[string]any{"self_id": 10001, "status": 1, "protocol": map[string]any{"id": 1}}}, nil
		case "qqpet_get_pet_story_status":
			switch phase.Load() {
			case 1:
				n := quickReads.Add(1)
				switch mode {
				case "stale", "persistent":
					return busy(handoffTestStory), nil
				case "stale_at_idle_guard":
					if n == 2 {
						return busy(handoffTestStory), nil
					}
				case "other_story":
					return busy("6100-different-school"), nil
				}
			case 2:
				if mode == "persistent" {
					return busy(handoffTestStory), nil
				}
			}
			return idle(), nil
		case "qqpet_get_pet_status":
			if mode == "unconfirmed_settle" {
				return nil, errors.New("simulated settlement status read failed")
			}
			return map[string]any{"self_id": 10001, "pet_id": "pet1", "activity": "idle", "story_id": "", "left_seconds": 0}, nil
		case "activity.start":
			starts.Add(1)
			if mode == "unknown_start" {
				return nil, context.DeadlineExceeded
			}
			return map[string]any{"submitted": true, "story_id": "6100-next-school", "duration_seconds": 600}, nil
		case "activity.encourage":
			return map[string]any{"submitted": true}, nil
		}
		t.Errorf("unexpected mock framework action: %s", action)
		return nil, errors.New("unexpected mock framework action")
	})
	const plan = `[{"id":"p1","activity":"school","control_mode":"count","count":3,"learning_target":"随机","school_option":"course","school_sub_event_type":123}]`
	if _, err := s.db.Exec(`UPDATE pet_auto_control_configs SET enabled=1, school_count=3, school_remaining=3,
		last_reset_date=?, plan_json=? WHERE qq_binding_id=1`,
		timeutil.Current().Format("2006-01-02"), plan); err != nil {
		t.Fatal(err)
	}
	s.petIDCache.Store(int64(10001), "pet1")
	warmGroupedBotCache(t, s)
	// Drive rounds directly, without real timers or any other scheduled jobs.
	s.UseTaskGroups(&taskgroups.Engine{})
	worker := &bindingWorker{}
	s.workers[1] = worker
	if err := s.startPlanActivity(context.Background(), 1, "p1", handoffTestStory, "school", "course", 600); err != nil {
		t.Fatal(err)
	}
	s.runBinding(context.Background(), 1, "10001")
	phase.Store(1)
	return s, worker, &phase, &starts
}

func expireTestActivityCooldown(t *testing.T, s *Scheduler) {
	t.Helper()
	if _, err := s.db.Exec(`UPDATE pet_auto_control_states SET next_activity_start_ns=? WHERE qq_binding_id=1`, time.Now().Add(-time.Second).UnixNano()); err != nil {
		t.Fatal(err)
	}
}

func TestNormalCooldownPersists(t *testing.T) {
	for _, mode := range []struct {
		name     string
		min, max time.Duration
	}{
		{"normal", 5 * time.Second, 20 * time.Second},
	} {
		t.Run(mode.name, func(t *testing.T) {
			for range 100 {
				delay := randomActivityCooldown()
				if delay < mode.min || delay > mode.max || delay%time.Second != 0 {
					t.Fatalf("out-of-range cooldown: %s", delay)
				}
			}
			before := time.Now()
			s, _, _, starts := newHandoffFixture(t, "idle")
			after := time.Now()
			ctx := context.Background()
			state, err := LoadState(ctx, s.db, 1)
			deadline := time.Unix(0, state.nextActivityStartNS)
			if err != nil || state.CurrentStoryID != "" || deadline.Before(before.Add(mode.min)) || deadline.After(after.Add(mode.max)) {
				t.Fatalf("settlement did not save the expected deadline: %v (%v)", deadline, err)
			}
			// A new worker has no in-memory timer. Give it a not-yet-due
			// deadline to check independently of test execution speed.
			if _, err := s.db.Exec(`UPDATE pet_auto_control_states SET next_activity_start_ns=? WHERE qq_binding_id=1`, time.Now().Add(time.Minute).UnixNano()); err != nil {
				t.Fatal(err)
			}
			s.workers[1] = &bindingWorker{}
			s.runBinding(ctx, 1, "10001")
			if starts.Load() != 0 {
				t.Fatal("a new worker bypassed the persisted deadline")
			}
			expireTestActivityCooldown(t, s)
			s.runBinding(ctx, 1, "10001")
			state, err = LoadState(ctx, s.db, 1)
			if starts.Load() != 1 || err != nil || state.CurrentStoryID != "6100-next-school" || state.nextActivityStartNS != 0 {
				t.Fatalf("could not start after elapsed cooldown: %d (%v)", starts.Load(), err)
			}
		})
	}
}
