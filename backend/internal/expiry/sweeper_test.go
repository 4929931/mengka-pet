package expiry

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"qq-pet/backend/internal/database"
)

type sweepTestClient struct {
	status  func(int64) (int, time.Time, bool)
	offline []int64
}

func (c *sweepTestClient) CachedBotStatus(id int64) (int, time.Time, bool) {
	return c.status(id)
}

func (*sweepTestClient) CachedProtocolID(int64) (int64, time.Time, bool) {
	return 0, time.Time{}, false
}

func (c *sweepTestClient) OfflineAccount(_ context.Context, id, _ int64) (json.RawMessage, error) {
	c.offline = append(c.offline, id)
	return nil, nil
}

func newSweepTestDB(t *testing.T) *database.DB {
	t.Helper()
	db, err := database.OpenWithOptions(filepath.Join(t.TempDir(), "expiry.db"), database.Options{ReadConnections: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE qq_bindings (qq_number TEXT,service_expires_at TEXT);
		INSERT INTO qq_bindings VALUES ('10001','2000-01-01T00:00:00+08:00'),
		('10002','2200-01-01T00:00:00+08:00')`); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestExpiryClosesCursorBeforeCacheFallbackReusesSingleReader(t *testing.T) {
	db := newSweepTestDB(t)
	client := &sweepTestClient{status: func(id int64) (int, time.Time, bool) {
		if database.Stats(db).Reader.InUse != 0 || id != 10001 {
			t.Error("routing still holds the outer SQLite cursor or considered a nonexpired account")
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		var count int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM qq_bindings").Scan(&count); err != nil || count != 2 {
			t.Errorf("fallback could not use the only reader: count=%d err=%v", count, err)
		}
		return 1, time.Now(), true
	}}
	NewSweeper(db, client, slog.New(slog.NewTextHandler(io.Discard, nil))).sweep(context.Background())
	if len(client.offline) != 1 || client.offline[0] != 10001 {
		t.Fatalf("unchanged expiry behavior expected, got %v", client.offline)
	}
}

func TestExpiryIncompleteSQLReadDoesNotActOnPartialCandidates(t *testing.T) {
	db := newSweepTestDB(t)
	if _, err := db.Exec(`INSERT INTO qq_bindings VALUES (NULL,'2000-01-01T00:00:00+08:00')`); err != nil {
		t.Fatal(err)
	}
	client := &sweepTestClient{status: func(int64) (int, time.Time, bool) {
		t.Error("invalid SQL snapshot should not reach the cache")
		return 1, time.Now(), true
	}}
	NewSweeper(db, client, slog.New(slog.NewTextHandler(io.Discard, nil))).sweep(context.Background())
	if len(client.offline) != 0 || database.Stats(db).Reader.InUse != 0 {
		t.Fatal("a partial candidate escaped or the read cursor was not closed")
	}
}
