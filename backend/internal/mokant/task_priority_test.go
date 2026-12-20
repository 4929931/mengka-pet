package mokant

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"qq-pet/backend/internal/taskgroups"
)

func TestResourceTimingSeparatesClassAdmissionFromPhysicalSlotWait(t *testing.T) {
	for _, stage := range []string{"class", "physical"} {
		t.Run(stage, func(t *testing.T) {
			c := newActionWaitClient()
			peer := newActionWaitPeer(t, c, nil)
			connectActionWaitClient(t, c, false)
			sem := c.backgroundActionSem
			if stage == "physical" {
				sem = c.actionSem
			}
			for range cap(sem) {
				sem <- struct{}{}
			}
			samples := make(chan taskgroups.Sample, 1)
			engine := taskgroups.New(context.Background(), taskgroups.Options{Observe: func(s taskgroups.Sample) {
				select {
				case samples <- s:
				default:
				}
			}})
			defer engine.Stop()
			if err := engine.Register(context.Background(), taskgroups.Job{Key: taskgroups.Key{BindingID: 1, Kind: stage},
				Group: taskgroups.Interaction, Timeout: 30 * time.Millisecond, Interval: time.Hour,
				Run: func(ctx context.Context) taskgroups.Result {
					_, err := c.primaryAction(ctx, "qqpet_get_pet_status", map[string]any{})
					return taskgroups.Result{Err: err}
				}}); err != nil {
				t.Fatal(err)
			}
			select {
			case sample := <-samples:
				if !errors.Is(sample.Err, context.DeadlineExceeded) {
					t.Fatal(sample.Err)
				}
				if stage == "class" && (sample.Resources.ClassAdmission < 10*time.Millisecond || sample.Resources.PhysicalSlotWait != 0) {
					t.Fatalf("class wait conflated with slot: %+v", sample.Resources)
				}
				if stage == "physical" && sample.Resources.PhysicalSlotWait < 10*time.Millisecond {
					t.Fatalf("physical wait missing: %+v", sample.Resources)
				}
				if sample.Resources.Write != 0 || sample.Resources.ReplyWait != 0 {
					t.Fatal("unsent request reported network time")
				}
			case <-time.After(time.Second):
				t.Fatal("no timing sample")
			}
			select {
			case <-peer.requests:
				t.Fatal("queued timeout was sent")
			default:
			}
		})
	}
}

func TestSaturatedPhysicalBackgroundKeepsCoreSlotWithoutRateClock(t *testing.T) {
	for _, heavy := range []bool{false, true} {
		name := "primary"
		if heavy {
			name = "heavy"
		}
		t.Run(name, func(t *testing.T) {
			c := newActionWaitClient()
			peer := newActionWaitPeer(t, c, func(conn *websocket.Conn, request actionWaitFrame) {
				if request.Action == "qqpet_get_pet_status" {
					_ = conn.WriteJSON(map[string]any{"type": "action_result", "id": request.ID, "ok": true, "data": map[string]any{}})
				}
			})
			lane, _ := connectActionWaitClient(t, c, heavy)
			action := func(ctx context.Context, name string) error {
				if heavy {
					_, err := lane.action(ctx, name, map[string]any{})
					return err
				}
				_, err := c.primaryAction(ctx, name, map[string]any{})
				return err
			}
			background, cancel := context.WithCancel(context.Background())
			var wg sync.WaitGroup
			defer func() { cancel(); wg.Wait() }()
			for range backgroundActionsPerConnection {
				wg.Add(1)
				go func() { defer wg.Done(); _ = action(background, "qqpet_like") }()
			}
			for range backgroundActionsPerConnection {
				if request := receiveActionWaitRequest(t, peer); request.Action != "qqpet_like" {
					t.Fatal(request.Action)
				}
			}
			// The next background action waits outside the physical slots.
			wg.Add(1)
			go func() { defer wg.Done(); _ = action(background, "qqpet_like") }()
			engine := taskgroups.New(context.Background(), taskgroups.Options{})
			defer engine.Stop()
			result := make(chan error, 1)
			if err := engine.Register(context.Background(), taskgroups.Job{Key: taskgroups.Key{BindingID: 1, Kind: "test/core"},
				Group: taskgroups.Core, Interval: time.Hour, Timeout: time.Second,
				Run: func(ctx context.Context) taskgroups.Result {
					err := action(ctx, "qqpet_get_pet_status")
					result <- err
					return taskgroups.Result{Err: err}
				},
			}); err != nil {
				t.Fatal(err)
			}
			if request := receiveActionWaitRequest(t, peer); request.Action != "qqpet_get_pet_status" {
				t.Fatal("background consumed reserved core capacity")
			}
			select {
			case err := <-result:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("core waited for unfinished background requests")
			}
			select {
			case extra := <-peer.requests:
				t.Fatalf("background exceeded its physical cap: %s", extra.Action)
			case <-time.After(10 * time.Millisecond):
			}
		})
	}
}

func TestSaturatedCoreDoesNotStarveAllBackgroundPhysicalSlots(t *testing.T) {
	for _, heavy := range []bool{false, true} {
		name := "primary"
		if heavy {
			name = "heavy"
		}
		t.Run(name, func(t *testing.T) {
			c := newActionWaitClient()
			peer := newActionWaitPeer(t, c, func(conn *websocket.Conn, request actionWaitFrame) {
				if request.Action == "qqpet_like" {
					_ = conn.WriteJSON(map[string]any{"type": "action_result", "id": request.ID, "ok": true, "data": map[string]any{}})
				}
			})
			lane, _ := connectActionWaitClient(t, c, heavy)
			action := func(ctx context.Context, name string) error {
				if heavy {
					_, err := lane.action(ctx, name, map[string]any{})
					return err
				}
				_, err := c.primaryAction(ctx, name, map[string]any{})
				return err
			}
			engine := taskgroups.New(context.Background(), taskgroups.Options{})
			defer engine.Stop()
			for i := 1; i <= coreActionsPerConnection; i++ {
				if err := engine.Register(context.Background(), taskgroups.Job{Key: taskgroups.Key{BindingID: int64(i), Kind: "test/core"},
					Group: taskgroups.Core, Interval: time.Hour, Timeout: time.Minute,
					Run: func(ctx context.Context) taskgroups.Result {
						return taskgroups.Result{Err: action(ctx, "qqpet_get_pet_status")}
					},
				}); err != nil {
					t.Fatal(err)
				}
			}
			for range coreActionsPerConnection {
				receiveActionWaitRequest(t, peer)
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			result := make(chan error, 1)
			go func() { result <- action(ctx, "qqpet_like") }()
			if request := receiveActionWaitRequest(t, peer); request.Action != "qqpet_like" {
				t.Fatal("core consumed all physical slots")
			}
			select {
			case err := <-result:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("background starved behind core")
			}
		})
	}
}
