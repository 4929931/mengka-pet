package mokant

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"qq-pet/backend/internal/config"
	"qq-pet/backend/internal/database"
)

func TestBotCacheCanRestartAndStopWithClient(t *testing.T) {
	c := newActionWaitClient()
	ctx, cancel := context.WithCancel(context.Background())
	c.StartBotCache(ctx)
	cancel()
	waitForActionWaitCondition(t, func() bool {
		c.botCacheMu.RLock()
		defer c.botCacheMu.RUnlock()
		return !c.botCacheStarted
	})
	c.StartBotCache(context.Background())
	c.Stop() // Also stops caches started before a physical connection exists.
	c.botCacheMu.RLock()
	defer c.botCacheMu.RUnlock()
	if c.botCacheStarted {
		t.Fatal("cache remained active after client Stop")
	}
}

func TestBotCacheAcceptsExplicitEmptyListAndKeepsOnlineInstance(t *testing.T) {
	for _, test := range []struct {
		name, raw  string
		wantStatus int
	}{
		{"empty", `[]`, 0},
		{"online then offline", `[{"self_id":10001,"status":1},{"self_id":10001,"status":0}]`, 1},
		{"offline then online", `[{"self_id":10001,"status":0},{"self_id":10001,"status":1}]`, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := newActionWaitClient()
			c.botListRaw = json.RawMessage(test.raw)
			c.botListAt = time.Now()
			c.refreshBotCache(context.Background())
			status, _, found := c.CachedBotStatus(10001)
			if !c.BotCacheReady() || status != test.wantStatus || test.wantStatus == 1 && !found {
				t.Fatalf("status=%d found=%v cache ready=%v", status, found, c.BotCacheReady())
			}
		})
	}
}

func TestReloadStartsNewNodeCacheAndStopsOldCache(t *testing.T) {
	db, err := database.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE mokant_nodes SET host='127.0.0.1',port=1,token='local-only' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	m := &Manager{db: db, cfg: config.Load(), logger: newActionWaitClient().log, clients: map[int64]*Client{}}
	defer m.Stop()
	if err := m.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	old, _ := m.Client(1)
	old.botCacheMu.RLock()
	started := old.botCacheStarted
	old.botCacheMu.RUnlock()
	if !started {
		t.Fatal("initial node cache not started")
	}
	if err := m.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if same, _ := m.Client(1); same != old {
		t.Fatal("unchanged node was unnecessarily restarted")
	}
	if _, err := db.Exec("UPDATE mokant_nodes SET port=2 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if err := m.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	fresh, _ := m.Client(1)
	old.botCacheMu.RLock()
	stopped := !old.botCacheStarted
	old.botCacheMu.RUnlock()
	fresh.botCacheMu.RLock()
	started = fresh.botCacheStarted
	fresh.botCacheMu.RUnlock()
	if old == fresh || !stopped || !started {
		t.Fatalf("cache lifecycle mismatch: old stopped=%v new started=%v", stopped, started)
	}
}

func TestCacheSyncOnlyUnambiguousOnlineBindings(t *testing.T) {
	db, err := database.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	_, err = db.ExecContext(ctx, "CREATE TABLE qq_bindings(id INTEGER PRIMARY KEY,qq_number TEXT,node_id INTEGER,protocol_id INTEGER); INSERT INTO qq_bindings VALUES (1,'101',1,1),(2,'102',1,1),(3,'103',2,1),(4,'104',1,1),(5,'105',1,1),(6,'106',1,1)")
	if err != nil {
		t.Fatal(err)
	}
	c := newActionWaitClient()
	m := Manager{db: db, logger: c.log}
	c.syncProtocols = func(ctx context.Context, online map[int64]int64) {
		if err := m.syncBindingProtocols(ctx, 1, online); err != nil {
			t.Fatal(err)
		}
	}
	c.botListAt = time.Now()
	c.botListRaw = json.RawMessage(`[{"self_id":101,"status":1,"protocol":{"id":6}},{"self_id":102,"status":0,"protocol":{"id":6}},{"self_id":103,"status":1,"protocol":{"id":6}},{"self_id":104,"status":1},{"self_id":105,"status":1,"protocol":{"id":0}},{"self_id":105,"status":1,"protocol":{"id":6}},{"self_id":106,"status":1,"protocol":{"id":0}}]`)
	c.refreshBotCache(ctx)
	for i, want := range []int{6, 1, 1, 1, 1, 0} {
		var got int
		if err := db.QueryRowContext(ctx, "SELECT protocol_id FROM qq_bindings WHERE id=?", i+1).Scan(&got); err != nil || got != want {
			t.Fatalf("binding %d: got %d want %d: %v", i+1, got, want, err)
		}
	}
}
