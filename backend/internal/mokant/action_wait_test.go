package mokant

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"qq-pet/backend/internal/config"
)

type actionWaitFrame struct {
	Type   string         `json:"type"`
	ID     string         `json:"id"`
	Action string         `json:"action"`
	Params map[string]any `json:"params"`
}

type actionWaitPeer struct {
	requests chan actionWaitFrame
}

func newActionWaitPeer(t *testing.T, c *Client, handle func(*websocket.Conn, actionWaitFrame)) *actionWaitPeer {
	t.Helper()
	peer := &actionWaitPeer{requests: make(chan actionWaitFrame, 32)}
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var auth map[string]any
		if conn.ReadJSON(&auth) != nil {
			return
		}
		if conn.WriteJSON(map[string]string{"type": "auth_ok"}) != nil {
			return
		}
		for {
			var request actionWaitFrame
			if conn.ReadJSON(&request) != nil {
				return
			}
			peer.requests <- request
			if handle != nil {
				handle(conn, request)
			}
		}
	}))
	t.Cleanup(server.Close)
	host, portText, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	c.Configure(host, port, "test-token")
	return peer
}

func newActionWaitClient() *Client {
	return NewClient(config.Load(), slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func connectActionWaitClient(t *testing.T, c *Client, heavy bool) (*heavyConn, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	var lane *heavyConn
	ready := func() bool {
		c.connMu.RLock()
		connected := c.conn != nil
		c.connMu.RUnlock()
		return connected && c.Status().Connected
	}
	if heavy {
		lane = newHeavyConn(c, 0)
		go func() { ended <- lane.connect(ctx) }()
		ready = lane.isConnected
	} else {
		go func() { ended <- c.connect(ctx) }()
	}
	t.Cleanup(func() {
		cancel()
		select {
		case <-ended:
		case <-time.After(2 * time.Second):
			t.Error("test WebSocket connection did not stop")
		}
	})
	waitForActionWaitCondition(t, ready)
	return lane, ended
}

func waitForActionWaitCondition(t *testing.T, condition func() bool) {
	t.Helper()
	timeout := time.NewTimer(2 * time.Second)
	defer timeout.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for !condition() {
		select {
		case <-timeout.C:
			t.Fatal("timed out waiting for WebSocket test condition")
		case <-ticker.C:
		}
	}
}

func receiveActionWaitRequest(t *testing.T, peer *actionWaitPeer) actionWaitFrame {
	t.Helper()
	select {
	case request := <-peer.requests:
		return request
	case <-time.After(2 * time.Second):
		t.Fatal("test framework did not receive the action")
		return actionWaitFrame{}
	}
}

func TestPendingActionFailsWhenPhysicalConnectionCloses(t *testing.T) {
	for _, heavy := range []bool{false, true} {
		name := "primary"
		if heavy {
			name = "heavy"
		}
		t.Run(name, func(t *testing.T) {
			c := newActionWaitClient()
			peer := newActionWaitPeer(t, c, func(conn *websocket.Conn, _ actionWaitFrame) {
				_ = conn.Close()
			})
			lane, _ := connectActionWaitClient(t, c, heavy)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			result := make(chan error, 1)
			go func() {
				var err error
				if heavy {
					_, err = lane.action(ctx, "qqpet_like", map[string]any{})
				} else {
					_, err = c.primaryAction(ctx, "qqpet_like", map[string]any{})
				}
				result <- err
			}()
			receiveActionWaitRequest(t, peer)
			select {
			case err := <-result:
				if !errors.Is(err, ErrConnectionLost) {
					t.Fatalf("error = %v, want connection lost (result unknown)", err)
				}
			case <-time.After(time.Second):
				t.Fatal("action remained blocked after its physical connection closed")
			}
			if heavy {
				if lane.inflight() != 0 {
					t.Fatal("disconnected heavy action did not release its slot")
				}
				lane.pendingMu.Lock()
				pending := len(lane.pending)
				lane.pendingMu.Unlock()
				if pending != 0 {
					t.Fatalf("heavy pending = %d, want 0", pending)
				}
			} else {
				if len(c.actionSem) != 0 {
					t.Fatal("disconnected primary action did not release its slot")
				}
				c.pendingMu.Lock()
				pending := len(c.pending)
				c.pendingMu.Unlock()
				if pending != 0 {
					t.Fatalf("primary pending = %d, want 0", pending)
				}
			}
		})
	}
}

func TestActionDeadlineBoundsMissingResponse(t *testing.T) {
	for _, raw := range []bool{false, true} {
		for _, heavy := range []bool{false, true} {
			name := "action/primary"
			if raw {
				name = "raw action/primary"
			}
			if heavy {
				name = strings.Replace(name, "primary", "heavy", 1)
			}
			t.Run(name, func(t *testing.T) {
				c := newActionWaitClient()
				peer := newActionWaitPeer(t, c, nil)
				lane, _ := connectActionWaitClient(t, c, heavy)
				if heavy {
					c.heavyConns = []*heavyConn{lane}
				}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				ctx = WithActionTimeout(ctx, 50*time.Millisecond)
				result := make(chan error, 1)
				go func() {
					var err error
					if raw {
						_, err = c.RawAction(ctx, "qqpet_get_pet_status", map[string]any{})
					} else {
						_, err = c.Action(ctx, "qqpet_get_pet_status", map[string]any{})
					}
					result <- err
				}()
				receiveActionWaitRequest(t, peer)
				select {
				case err := <-result:
					if !errors.Is(err, context.DeadlineExceeded) {
						t.Fatalf("error = %v, want deadline exceeded", err)
					}
				case <-time.After(time.Second):
					t.Fatal("action ignored its per-action timeout")
				}
				if len(c.actionSem) != 0 || heavy && lane.inflight() != 0 {
					t.Fatal("timed out action did not release its slot")
				}
			})
		}
	}
}

func TestInterruptedHeavyActionDoesNotFallBackAndReplay(t *testing.T) {
	c := newActionWaitClient()
	peer := newActionWaitPeer(t, c, func(conn *websocket.Conn, _ actionWaitFrame) {
		_ = conn.Close()
	})
	connectActionWaitClient(t, c, false)
	lane, _ := connectActionWaitClient(t, c, true)
	c.heavyConns = []*heavyConn{lane}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := c.Action(ctx, "qqpet_like", map[string]any{}); !errors.Is(err, ErrConnectionLost) {
		t.Fatalf("error = %v, want unknown result without replay", err)
	}
	receiveActionWaitRequest(t, peer)
	select {
	case request := <-peer.requests:
		t.Fatalf("interrupted heavy action was replayed on primary: %s", request.Action)
	case <-time.After(20 * time.Millisecond):
	}
}

func TestQueuedActionDoesNotSendAfterCancellation(t *testing.T) {
	for _, heavy := range []bool{false, true} {
		name := "primary"
		if heavy {
			name = "heavy"
		}
		t.Run(name, func(t *testing.T) {
			c := newActionWaitClient()
			peer := newActionWaitPeer(t, c, nil)
			lane, _ := connectActionWaitClient(t, c, heavy)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			for i := 0; i < 20; i++ {
				var err error
				if heavy {
					_, err = lane.action(ctx, "qqpet_like", map[string]any{})
				} else {
					_, err = c.primaryAction(ctx, "qqpet_like", map[string]any{})
				}
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("error = %v, want context cancelled", err)
				}
			}
			select {
			case request := <-peer.requests:
				t.Fatalf("cancelled action was sent: %s", request.Action)
			case <-time.After(20 * time.Millisecond):
			}
		})
	}
}

func TestReconnectDoesNotResendInterruptedAction(t *testing.T) {
	c := newActionWaitClient()
	peer := newActionWaitPeer(t, c, func(conn *websocket.Conn, request actionWaitFrame) {
		if request.Action == "qqpet_like" {
			_ = conn.Close()
			return
		}
		_ = conn.WriteJSON(map[string]any{
			"type": "action_result", "id": request.ID, "ok": true, "data": map[string]bool{"fresh": true},
		})
	})
	connectActionWaitClient(t, c, false)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := c.Action(ctx, "qqpet_like", map[string]any{}); !errors.Is(err, ErrConnectionLost) {
		t.Fatalf("interrupted action error = %v, want connection lost", err)
	}
	receiveActionWaitRequest(t, peer)
	connectActionWaitClient(t, c, false)
	data, err := c.Action(ctx, "get_protocol_list", map[string]any{})
	if err != nil {
		t.Fatalf("new action on new connection: %v", err)
	}
	var result struct {
		Fresh bool `json:"fresh"`
	}
	if json.Unmarshal(data, &result) != nil || !result.Fresh {
		t.Fatalf("new connection returned unexpected result: %s", data)
	}
	if request := receiveActionWaitRequest(t, peer); request.Action != "get_protocol_list" {
		t.Fatalf("old action was replayed on new connection: %s", request.Action)
	}
}

func TestActionContextUsesFiniteDefaultAndExplicitOverride(t *testing.T) {
	ctx, cancel := actionContext(context.Background())
	defer cancel()
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > DefaultActionTimeout {
		t.Fatal("action without a caller deadline did not get the default timeout")
	}
	ctx, cancel = actionContext(WithActionTimeout(context.Background(), 90*time.Second))
	defer cancel()
	if deadline, ok = ctx.Deadline(); !ok || time.Until(deadline) <= DefaultActionTimeout {
		t.Fatal("explicit long-running action timeout was not preserved")
	}
	parent, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	parentDeadline, _ := parent.Deadline()
	ctx, cancel = actionContext(WithActionTimeout(parent, 90*time.Second))
	defer cancel()
	if deadline, _ = ctx.Deadline(); !deadline.Equal(parentDeadline) {
		t.Fatal("action extended the caller's earlier deadline")
	}
}
