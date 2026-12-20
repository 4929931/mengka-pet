package mokant

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"qq-pet/backend/internal/config"
)

func capturedLiveClient(t *testing.T) (*Client, *sql.DB, context.Context, int64, string, string) {
	t.Helper()
	path, qqText := os.Getenv("CAPTURE_LIVE_DB"), os.Getenv("CAPTURE_LIVE_QQ")
	if path == "" || qqText == "" {
		t.Skip("requires selected live database and QQ")
	}
	qq, err := strconv.ParseInt(qqText, 10, 64)
	if err != nil {
		t.Fatal("invalid selected QQ")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(abs)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	var host, token, petID string
	var port int
	err = db.QueryRow(`SELECT n.host,n.port,n.token,p.pet_id FROM qq_bindings b JOIN mokant_nodes n ON n.id=b.node_id JOIN pet_profiles p ON p.qq_binding_id=b.id WHERE b.qq_number=?`, qqText).Scan(&host, &port, &token, &petID)
	if err != nil {
		t.Fatal("selected account configuration unavailable")
	}
	duration := 70 * time.Second
	if os.Getenv("COIN_BAG_LIVE_SCAN_ALL") == "1" {
		duration = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(t.Context(), duration)
	t.Cleanup(cancel)
	c := NewClient(config.Config{Version: "captured-readonly-test"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	c.Configure(host, port, token)
	c.Start(ctx)
	t.Cleanup(c.Stop)
	deadline := time.Now().Add(15 * time.Second)
	for !c.Status().Connected && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if !c.Status().Connected {
		t.Fatal("node not connected")
	}
	status, _, err := c.BotStatusForQQ(ctx, qq)
	if err != nil || status != 1 {
		t.Fatal("selected account not online")
	}
	c.StartBotCache(ctx)
	deadline = time.Now().Add(10 * time.Second)
	for !c.BotCacheReady() && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if !c.BotCacheReady() {
		t.Fatal("protocol cache unavailable")
	}
	return c, db, ctx, qq, qqText, petID
}

// Opt-in, read-only validation. Never sends cards or consumes inventory.
func TestCapturedAutomationLiveReadOnly(t *testing.T) {
	c, _, ctx, qq, qqText, petID := capturedLiveClient(t)
	t.Run("care", func(t *testing.T) {
		state, e := c.GetNativeCareState(ctx, qq, petID)
		if e != nil {
			t.Fatal(e)
		}
		t.Logf("hunger=%.2f cleanliness=%.2f", state.Hunger, state.Cleanliness)
		if _, e = c.GetPetCarePreview(ctx, qq, petID); e != nil {
			t.Fatal(e)
		}
	})
	t.Run("coffee", func(t *testing.T) {
		state, e := c.GetWorkCoffee(ctx, qq, petID)
		if e != nil {
			t.Fatal(e)
		}
		t.Logf("active=%t available=%t used=%t stock=%d", state.StoryID != "", state.Available, state.Used, state.Stock)
	})
	t.Run("bag", func(t *testing.T) {
		bag, e := c.GetNativeCoinBag(ctx, qq, petID)
		if e != nil {
			t.Fatal(e)
		}
		if bag.ID == "" {
			t.Log("no current bag")
			return
		}
		if e = c.CheckNativeCoinBag(ctx, qq, petID, petID, bag.ID); e != nil {
			t.Fatal(e)
		}
		if _, e = c.GetCoinBagArk(ctx, qq, petID, qqText, bag.ID); e != nil {
			t.Fatal(e)
		}
		t.Logf("bag detail and card validated; status=%d", bag.Status)
	})
}
