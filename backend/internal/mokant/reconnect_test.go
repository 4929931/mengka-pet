package mokant

import (
	"context"
	"testing"
	"time"
)

func TestRetryDelayAfterRecovery(t *testing.T) {
	var delay time.Duration
	for _, seconds := range []int{2, 4, 8, 16, 30, 30} {
		delay = retryDelay(delay, false)
		if delay != time.Duration(seconds)*time.Second {
			t.Fatalf("delay = %v", delay)
		}
	}
	if retryDelay(delay, true) != 2*time.Second {
		t.Fatal("backoff did not reset")
	}
}

func TestNodeRecoversAndManualDisconnectCancelsRetry(t *testing.T) {
	c := connectedTestClient(t, func(map[string]any) string { return "{}" })
	wait := func(check func() bool) {
		t.Helper()
		end := time.Now().Add(6 * time.Second)
		for !check() {
			if time.Now().After(end) {
				t.Fatalf("node timeout: %+v", c.Status())
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	lane := c.heavyConns[0]
	wait(lane.isConnected)
	lane.connMu.RLock()
	oldLane := lane.conn
	lane.connMu.RUnlock()
	c.connMu.RLock()
	old := c.conn
	c.connMu.RUnlock()
	old.Close()
	oldLane.Close()
	wait(func() bool { return c.Status().RetryAt != "" })
	wait(func() bool {
		lane.connMu.RLock()
		defer lane.connMu.RUnlock()
		c.connMu.RLock()
		defer c.connMu.RUnlock()
		return c.Status().Connected && c.conn != nil && c.conn != old && lane.isConnected() && lane.conn != oldLane
	})
	if c.Status().RetryAt != "" || c.Status().LastError != "" {
		t.Fatal("old failure still visible after recovery")
	}
	c.connMu.RLock()
	current := c.conn
	c.connMu.RUnlock()
	current.Close()
	wait(func() bool { return c.Status().RetryAt != "" })
	c.Disconnect()
	time.Sleep(firstRetry + 100*time.Millisecond)
	if s := c.Status(); s.Connected || s.RetryAt != "" || s.State != "连接断开" {
		t.Fatalf("manual disconnect did not stop retry: %+v", s)
	}
	if err := c.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	wait(func() bool { return c.Status().Connected })
	c.botCacheMu.RLock()
	defer c.botCacheMu.RUnlock()
	if !c.botCacheStarted {
		t.Fatal("manual reconnect did not restore bot cache")
	}
}
