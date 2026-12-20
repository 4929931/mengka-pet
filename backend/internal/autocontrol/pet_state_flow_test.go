package autocontrol

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestStartFlowFreshVerificationAndReleaseOnEveryFailure(t *testing.T) {
	for _, state := range []string{"idle", "busy", "unknown", "query_failed"} {
		t.Run(state, func(t *testing.T) {
			s := newFriendCareFixture(t, 0, func(action string, _ map[string]any) (any, error) {
				if action != "qqpet_get_pet_story_status" {
					t.Errorf("unexpected action %s", action)
				}
				switch state {
				case "idle":
					return map[string]any{"story_id": "", "state_code": 0, "remaining_seconds": 0}, nil
				case "busy":
					return map[string]any{"state_code": 51, "story_id": "6400-new", "remaining_seconds": 600}, nil
				case "unknown":
					return map[string]any{}, nil
				default:
					return nil, errors.New("query failed")
				}
			})
			_, release, err := s.acquireIdlePetFlow(context.Background(), 10001, "pet")
			if state == "idle" {
				if err != nil {
					t.Fatal(err)
				}
				release()
			} else if err == nil {
				release()
				t.Fatal("start was permitted without a confirmed idle status")
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_, nextRelease, err := s.client.AcquirePetStateFlow(ctx, 10001)
			if err != nil {
				t.Fatal("verification leaked the gate:", err)
			}
			nextRelease()
		})
	}
}

func TestModernStartFlowWithRetainedStory(t *testing.T) {
	for _, tc := range []struct {
		name      string
		state     int
		remaining int
		finished  bool
		idle      bool
	}{
		{"finished story on idle pet", 0, 0, true, true},
		{"actively working", 51, 120, false, false},
		{"finished but still occupied", 51, 0, true, false},
		{"unconfirmed end", 0, 0, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newFriendCareTestClient(t, func(action string, _ map[string]any) (any, error) {
				if action != "activity.status" {
					return nil, errors.New("unexpected action: " + action)
				}
				return map[string]any{
					"story_id": "6400_retained", "state_code": tc.state,
					"remaining_seconds": tc.remaining, "finished": tc.finished,
				}, nil
			}, "activity.status")
			s := &Scheduler{client: client}
			_, release, err := s.acquireIdlePetFlow(context.Background(), 10001, "pet")
			if release != nil {
				release()
			}
			if (err == nil) != tc.idle || (!tc.idle && !errors.Is(err, errActivityStillRunning)) {
				t.Fatalf("idle=%v, error=%v", tc.idle, err)
			}
		})
	}
}
