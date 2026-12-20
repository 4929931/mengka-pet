package mokant

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"qq-pet/backend/internal/taskgroups"
)

func TestPetReadPanicIsContainedWithoutLeakingItsValue(t *testing.T) {
	c := newActionWaitClient()
	_, err := c.sharedPetRead(context.Background(), "qqpet_get_pet_status", 1, c, nil,
		func(context.Context) (json.RawMessage, error) { panic("private-test-token") })
	if err == nil || strings.Contains(err.Error(), "private-test-token") {
		t.Fatal("panic not safely contained")
	}
	if petReadWaiters(c) != 0 {
		t.Fatal("panicked call left waiters")
	}
}

func petReadWaiters(c *Client) int {
	c.petReadMu.Lock()
	defer c.petReadMu.Unlock()
	n := 0
	for _, call := range c.petReadCalls {
		n += call.waiters
	}
	return n
}

func TestPetReadSharesOnlyInflightAndCopiesResults(t *testing.T) {
	c := newActionWaitClient()
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	var calls atomic.Int64
	run := func(ctx context.Context) (json.RawMessage, error) {
		calls.Add(1)
		started <- struct{}{}
		select {
		case <-release:
			return json.RawMessage(`{"ok":true}`), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	results := make(chan json.RawMessage, 2)
	read := func() {
		raw, err := c.sharedPetRead(context.Background(), "qqpet_get_pet_status", 1, c, nil, run)
		if err != nil {
			t.Error(err)
		}
		results <- raw
	}
	go read()
	<-started
	go read()
	waitForActionWaitCondition(t, func() bool { return petReadWaiters(c) == 2 })
	close(release)
	a, b := <-results, <-results
	if calls.Load() != 1 {
		t.Fatalf("physical reads = %d", calls.Load())
	}
	a[0] = 'X'
	if string(b) != `{"ok":true}` {
		t.Fatal("callers share mutable response bytes")
	}
	read()
	<-results
	if calls.Load() != 2 {
		t.Fatal("completed response was cached")
	}
}

func TestPetReadCancellationDoesNotCancelAnotherWaiter(t *testing.T) {
	c := newActionWaitClient()
	leader, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	release := make(chan struct{})
	run := func(ctx context.Context) (json.RawMessage, error) {
		close(started)
		select {
		case <-release:
			return json.RawMessage(`{}`), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	first := make(chan error, 1)
	second := make(chan error, 1)
	go func() { _, err := c.sharedPetRead(leader, "qqpet_get_pet_status", 1, c, nil, run); first <- err }()
	<-started
	go func() {
		_, err := c.sharedPetRead(context.Background(), "qqpet_get_pet_status", 1, c, nil, run)
		second <- err
	}()
	waitForActionWaitCondition(t, func() bool { return petReadWaiters(c) == 2 })
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	close(release)
	if err := <-second; err != nil {
		t.Fatal("leader cancellation leaked to follower:", err)
	}
}

func TestPetReadLastWaiterCancelsPhysicalRead(t *testing.T) {
	c := newActionWaitClient()
	ctx, cancel := context.WithCancel(context.Background())
	started, stopped := make(chan struct{}), make(chan struct{})
	result := make(chan error, 1)
	go func() {
		_, err := c.sharedPetRead(ctx, "qqpet_get_pet_status", 1, c, nil, func(ctx context.Context) (json.RawMessage, error) {
			close(started)
			<-ctx.Done()
			close(stopped)
			return nil, ctx.Err()
		})
		result <- err
	}()
	<-started
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("orphan read was not cancelled")
	}
	if petReadWaiters(c) != 0 {
		t.Fatal("cancelled read stayed joinable")
	}
}

func TestPetReadKeysSeparateAccountsRequestsRoutesProtocolsAndEpochs(t *testing.T) {
	for _, kind := range []string{"account", "request", "route", "protocol", "epoch"} {
		t.Run(kind, func(t *testing.T) {
			c := newActionWaitClient()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			started := make(chan struct{}, 2)
			run := func(ctx context.Context) (json.RawMessage, error) {
				started <- struct{}{}
				<-ctx.Done()
				return nil, ctx.Err()
			}
			ended := make(chan struct{}, 2)
			read := func(account int64, route *Client, params map[string]any) {
				_, _ = c.sharedPetRead(ctx, "qqpet_get_pet_status", account, route, params, run)
				ended <- struct{}{}
			}
			go read(1, c, map[string]any{"protocol_id": 1})
			<-started
			account, route, params := int64(1), c, map[string]any{"protocol_id": 1}
			switch kind {
			case "account":
				account = 2
			case "request":
				params["pet_id"] = "other"
			case "route":
				route = newActionWaitClient()
			case "protocol":
				params["protocol_id"] = 0
			case "epoch":
				c.invalidatePetReads(1)
			}
			go read(account, route, params)
			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("different read incorrectly joined the old request")
			}
			cancel()
			<-ended
			<-ended
		})
	}
}

func TestCorePetReadNeverJoinsBlockedBackgroundRead(t *testing.T) {
	c := newActionWaitClient()
	background, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan taskgroups.Group, 2)
	run := func(ctx context.Context) (json.RawMessage, error) {
		started <- taskgroups.GroupOf(ctx)
		if taskgroups.GroupOf(ctx) == taskgroups.Core {
			return json.RawMessage(`{}`), nil
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ended := make(chan struct{})
	go func() { _, _ = c.sharedPetRead(background, "qqpet_get_pet_status", 1, c, nil, run); close(ended) }()
	<-started
	engine := taskgroups.New(context.Background(), taskgroups.Options{})
	defer engine.Stop()
	result := make(chan error, 1)
	err := engine.Register(context.Background(), taskgroups.Job{Key: taskgroups.Key{BindingID: 1, Kind: "read"}, Group: taskgroups.Core,
		Interval: time.Hour, Timeout: time.Second, Run: func(ctx context.Context) taskgroups.Result {
			_, err := c.sharedPetRead(ctx, "qqpet_get_pet_status", 1, c, nil, run)
			result <- err
			return taskgroups.Result{Err: err}
		}})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("core was coupled to background")
	}
	if <-started != taskgroups.Core {
		t.Fatal("core context lost")
	}
	cancel()
	<-ended
}

func TestPetStateFlowExcludesSameAccountOnlyAndExpiresLease(t *testing.T) {
	c := newActionWaitClient()
	flow, release, err := c.AcquirePetStateFlow(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := c.WithPetStateFlow(flow, 1, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, _, err := c.AcquirePetStateFlow(ctx, 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("same account not protected:", err)
	}
	_, otherRelease, err := c.AcquirePetStateFlow(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	otherRelease()
	release()
	if c.inPetStateFlow(flow, 1) {
		t.Fatal("released context retained authority")
	}
	_, nextRelease, err := c.AcquirePetStateFlow(flow, 1)
	if err != nil {
		t.Fatal(err)
	}
	nextRelease()
	c.petFlowMu.Lock()
	defer c.petFlowMu.Unlock()
	if len(c.petFlowGates) != 0 {
		t.Fatal("state gates leaked")
	}
}

func TestPetActionWriteInvalidatesInflightReadAndFlowReadsAreFresh(t *testing.T) {
	c := newActionWaitClient()
	peer := newActionWaitPeer(t, c, func(conn *websocket.Conn, request actionWaitFrame) {
		if request.Action != "qqpet_get_pet_status" {
			_ = conn.WriteJSON(map[string]any{"type": "action_result", "id": request.ID, "ok": true, "data": map[string]any{"operation": request.Params["operation"], "response": map[string]any{"submitted": true}}})
		}
	})
	connectActionWaitClient(t, c, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ended := make(chan struct{}, 3)
	read := func(ctx context.Context) { _, _ = c.GetPetStatus(ctx, 1, "pet"); ended <- struct{}{} }
	go read(ctx)
	receiveActionWaitRequest(t, peer)
	if _, err := c.FeedPet(ctx, 1, "pet", "food"); err != nil {
		t.Fatal(err)
	}
	if got := receiveActionWaitRequest(t, peer); got.Action != "qqpet_operation" || got.Params["operation"] != "food.feed" {
		t.Fatal(got.Action)
	}
	go read(ctx)
	if got := receiveActionWaitRequest(t, peer); got.Action != "qqpet_get_pet_status" {
		t.Fatal(got.Action)
	}
	flow, release, err := c.AcquirePetStateFlow(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	go read(flow)
	receiveActionWaitRequest(t, peer)
	cancel()
	for range 3 {
		<-ended
	}
}

func TestPetActionMutationAllowlistNeverSharesWrites(t *testing.T) {
	for _, action := range []string{"qqpet_start_story", "qqpet_do_after_story_info", "qqpet_feeding", "qqpet_claim_daily_food", "qqpet_touch_friend_pet"} {
		if shareablePetRead(action) {
			t.Fatalf("mutation is shareable: %s", action)
		}
	}
	c := newActionWaitClient()
	peer := newActionWaitPeer(t, c, func(conn *websocket.Conn, request actionWaitFrame) {
		_ = conn.WriteJSON(map[string]any{"type": "action_result", "id": request.ID, "ok": true, "data": map[string]any{"operation": request.Params["operation"], "response": map[string]any{"submitted": true}}})
	})
	connectActionWaitClient(t, c, false)
	ended := make(chan error, 2)
	for range 2 {
		go func() { _, err := c.FeedPet(context.Background(), 1, "pet", "food"); ended <- err }()
	}
	for range 2 {
		if got := receiveActionWaitRequest(t, peer); got.Action != "qqpet_operation" || got.Params["operation"] != "food.feed" {
			t.Fatal(got.Action)
		}
		if err := <-ended; err != nil {
			t.Fatal(err)
		}
	}
}
