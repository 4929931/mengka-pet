package autocontrol

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strconv"
	"testing"
	"time"

	"qq-pet/backend/internal/config"
	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/friendlibrary"
	"qq-pet/backend/internal/mokant"
)

// Explicit opt-in: sync existing members and submit at most one eligible friend.
func TestSparkSyncLive(t *testing.T) {
	if os.Getenv("SPARK_SYNC_LIVE") != "1" {
		t.Skip("requires live opt-in")
	}
	db, err := database.Open(os.Getenv("CAPTURE_LIVE_DB"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	qq := os.Getenv("CAPTURE_LIVE_QQ")
	self, err := strconv.ParseInt(qq, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	var binding int64
	var host, token string
	var port int
	if err = db.QueryRow(`SELECT b.id,n.host,n.port,n.token FROM qq_bindings b JOIN mokant_nodes n ON n.id=b.node_id WHERE b.qq_number=?`, qq).Scan(&binding, &host, &port, &token); err != nil {
		t.Fatal("account configuration unavailable")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	c := mokant.NewClient(config.Config{Version: "spark-live-test"}, logger)
	c.Configure(host, port, token)
	c.Start(ctx)
	defer c.Stop()
	for deadline := time.Now().Add(10 * time.Second); !c.Status().Connected && time.Now().Before(deadline); {
		time.Sleep(100 * time.Millisecond)
	}
	if !c.Status().Connected {
		t.Fatal("node disconnected")
	}
	c.StartBotCache(ctx)
	for deadline := time.Now().Add(10 * time.Second); !c.BotCacheReady() && time.Now().Before(deadline); {
		time.Sleep(100 * time.Millisecond)
	}
	if !c.BotCacheReady() {
		t.Fatal("account cache unavailable")
	}
	s := NewScheduler(db, c, logger)
	if err = s.syncTouchFriendSparks(ctx, binding, self); err != nil {
		t.Fatal(err)
	}
	library, err := friendlibrary.Load(ctx, db, binding)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	target := ""
	done := loadTouchFriendDoneSet(ctx, db, binding)
	for _, f := range library.Friends {
		if f.HasSpark {
			count++
			if !done[f.FriendQQ] && target == "" {
				target = f.FriendQQ
			}
		}
	}
	t.Logf("existing members=%d confirmed sparks=%d", len(library.Friends), count)
	if os.Getenv("SPARK_TOUCH_LIVE") != "1" || target == "" {
		return
	}
	// The test uses the same membership checks and logs as the scheduled worker.
	result, touched, skipped, err := s.touchLibraryFriendMeasured(ctx, binding, self, target, func(ctx context.Context) context.Context { return ctx })
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("submitted=%t skipped=%t %s", touched, skipped, result.BalanceMessage())
	if !touched {
		t.Fatal("eligible friend was not submitted")
	}
}
