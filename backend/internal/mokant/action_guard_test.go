package mokant

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestSwitchCommitBlocksQueuedFrameButKeepsDispatchedReply(t *testing.T) {
	for _, heavy := range []bool{false, true} {
		name := "primary"
		if heavy {
			name = "heavy"
		}
		t.Run(name, func(t *testing.T) {
			const id int64 = 42
			c := newActionWaitClient()
			reply := make(chan struct{})
			defer func() {
				select {
				case <-reply:
				default:
					close(reply)
				}
			}()
			peer := newActionWaitPeer(t, c, func(conn *websocket.Conn, frame actionWaitFrame) {
				select {
				case <-reply:
					_ = conn.WriteJSON(map[string]any{"type": "action_result", "id": frame.ID, "ok": true})
				case <-time.After(5 * time.Second):
				}
			})
			lane, _ := connectActionWaitClient(t, c, heavy)
			var enabled atomic.Bool
			enabled.Store(true)
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			ctx = WithActionGuard(ctx, id, func(context.Context) bool { return enabled.Load() })
			write := &c.writeMu
			slots := c.actionSem
			send := func() error {
				_, err := c.primaryAction(ctx, "qqpet_like", map[string]any{})
				return err
			}
			if heavy {
				write = &lane.writeMu
				slots = lane.sem
				send = func() error {
					_, err := lane.action(ctx, "qqpet_like", map[string]any{})
					return err
				}
			}
			dispatched := make(chan error, 1)
			go func() { dispatched <- send() }()
			receiveActionWaitRequest(t, peer)
			write.Lock()
			held := true
			defer func() {
				if held {
					write.Unlock()
				}
			}()
			waiting := make(chan error, 1)
			go func() { waiting <- send() }()
			waitForActionWaitCondition(t, func() bool { return len(slots) == 2 })
			commit := make(chan struct{})
			go func() {
				unlock := LockAutomationSwitch(id)
				enabled.Store(false)
				unlock()
				close(commit)
			}()
			select {
			case <-commit:
			case <-ctx.Done():
				t.Fatal("turning off waited for an already-sent request's reply")
			}
			write.Unlock()
			held = false
			select {
			case err := <-waiting:
				if !errors.Is(err, ErrActionNotSent) {
					t.Fatalf("queued mutation was not stopped: %v", err)
				}
			case <-ctx.Done():
				t.Fatal("queued mutation did not return")
			}
			close(reply)
			select {
			case err := <-dispatched:
				if err != nil {
					t.Fatalf("already-sent reply must still be processed: %v", err)
				}
			case <-ctx.Done():
				t.Fatal("already-sent reply did not arrive")
			}
			select {
			case frame := <-peer.requests:
				t.Fatalf("unexpected second request: %+v", frame)
			default:
			}
		})
	}
}
