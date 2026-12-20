package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"modernc.org/sqlite"
)

func openSplitTestDB(t *testing.T) *DB {
	t.Helper()
	// Exercise escaping of spaces, non-ASCII, #, % and & in a SQLite URI.
	db, err := Open(filepath.Join(t.TempDir(), "宠物 # % &", "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`CREATE TABLE counters (id INTEGER PRIMARY KEY, value INTEGER NOT NULL);
		INSERT INTO counters VALUES (1, 0)`); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestReaderProgressDuringWriteTransaction(t *testing.T) {
	db := openSplitTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "UPDATE counters SET value = 7 WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	var outside, inside int
	if err := db.QueryRowContext(ctx, "SELECT value FROM counters WHERE id = 1").Scan(&outside); err != nil {
		t.Fatalf("read blocked behind the held writer: %v", err)
	}
	if err := tx.QueryRowContext(ctx, "SELECT value FROM counters WHERE id = 1").Scan(&inside); err != nil {
		t.Fatal(err)
	}
	if outside != 0 || inside != 7 {
		t.Fatalf("uncommitted visibility outside=%d inside=%d", outside, inside)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "SELECT value FROM counters WHERE id = 1").Scan(&outside); err != nil || outside != 7 {
		t.Fatalf("committed value=%d, error=%v", outside, err)
	}
}

func TestHeldReadSnapshotDoesNotBlockWriter(t *testing.T) {
	db := openSplitTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rows, err := db.QueryContext(ctx, "SELECT value FROM counters")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if !rows.Next() {
		t.Fatal("missing initial snapshot")
	}
	if _, err := db.ExecContext(ctx, "UPDATE counters SET value = 8"); err != nil {
		t.Fatalf("writer blocked behind a WAL reader: %v", err)
	}
	var snapshot int
	if err := rows.Scan(&snapshot); err != nil || snapshot != 0 {
		t.Fatalf("snapshot=%d, error=%v", snapshot, err)
	}
	var current int
	if err := db.QueryRowContext(ctx, "SELECT value FROM counters").Scan(&current); err != nil || current != 8 {
		t.Fatalf("second reader=%d, error=%v", current, err)
	}
}

func TestReadDeadlineReleasesAbandonedRowsAndUnscannedRowForCheckpoint(t *testing.T) {
	for _, unscanned := range []bool{false, true} {
		t.Run(fmt.Sprintf("unscanned=%t", unscanned), func(t *testing.T) {
			db := openSplitTestDB(t)
			db.readTimeout = 700 * time.Millisecond
			q := "SELECT value FROM counters"
			var row *sql.Row
			var rows *sql.Rows
			if unscanned {
				row = db.QueryRow(q)
			} else {
				var err error
				rows, err = db.Query(q)
				if err != nil || !rows.Next() {
					t.Fatalf("could not pin reader: %v", err)
				}
				defer rows.Close()
			}
			if _, err := db.Exec("UPDATE counters SET value=9"); err != nil {
				t.Fatal(err)
			}
			var busy, frames, copied int
			if err := db.writer.QueryRow("PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &frames, &copied); err != nil ||
				frames <= copied || Stats(db).Reader.InUse != 1 {
				t.Fatalf("wanted pinned backlog, got %d/%d and err=%v", copied, frames, err)
			}
			waitUntil := time.Now().Add(4 * time.Second)
			for Stats(db).Reader.InUse != 0 && time.Now().Before(waitUntil) {
				time.Sleep(10 * time.Millisecond)
			}
			if Stats(db).Reader.InUse != 0 {
				t.Fatal("deadline did not return SQLite reader to the pool")
			}
			if err := db.writer.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &frames, &copied); err != nil ||
				busy != 0 || frames != 0 || copied != 0 {
				t.Fatalf("WAL not recyclable: %d %d %d err=%v", busy, frames, copied, err)
			}
			var current int
			if err := db.QueryRow(q).Scan(&current); err != nil || current != 9 {
				t.Fatalf("checkpoint failed to preserve write, value=%d err=%v", current, err)
			}
			if row != nil && !errors.Is(row.Scan(&current), context.DeadlineExceeded) {
				t.Fatal("unscanned row kept or hid an expired snapshot")
			}
		})
	}
}

var cancelFunctionID atomic.Uint64

func TestCanceledQueryDuringSQLiteStepDoesNotPinWAL(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	entered := make(chan struct{})
	name := fmt.Sprintf("test_cancel_step_%d", cancelFunctionID.Add(1))
	if err := sqlite.RegisterScalarFunction(name, 1, func(_ *sqlite.FunctionContext, values []driver.Value) (driver.Value, error) {
		close(entered)
		<-ctx.Done()
		// Leave time for the driver's interrupt watcher to run before the UDF returns a row.
		time.Sleep(15 * time.Millisecond)
		return values[0], nil
	}); err != nil {
		t.Fatal(err)
	}

	db := openSplitTestDB(t)
	if _, err := db.writer.Exec("PRAGMA busy_timeout=150"); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		rows, err := db.QueryContext(ctx, "SELECT "+name+"(value) FROM counters")
		if rows != nil {
			// Cancellation may reach database/sql just after QueryContext returns.
			err = errors.Join(rows.Err(), rows.Close(), err)
		}
		result <- err
	}()
	select {
	case <-entered:
	case err := <-result:
		t.Fatalf("query never reached SQLite step: %v", err)
	case <-ctx.Done():
		t.Fatal("query did not enter SQLite step before deadline")
	}
	var busy, frames, copied int
	if _, err := db.ExecContext(ctx, "UPDATE counters SET value=12"); err != nil {
		t.Fatal(err)
	}
	if err := db.writer.QueryRowContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &frames, &copied); err != nil || frames <= copied {
		t.Fatalf("wanted an active read snapshot, frames=%d copied=%d err=%v", frames, copied, err)
	}
	cancel()
	select {
	case err := <-result:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("query cancellation failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SQLite query did not finish after cancellation")
	}
	if err := db.writer.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &frames, &copied); err != nil || busy != 0 || frames != 0 || copied != 0 {
		t.Fatalf("canceled SQLite step pinned WAL: busy=%d frames=%d copied=%d err=%v", busy, frames, copied, err)
	}
	var got int
	if err := db.QueryRow("SELECT value FROM counters").Scan(&got); err != nil || got != 12 {
		t.Fatalf("value after checkpoint: %d, err=%v", got, err)
	}
}

func TestPoolsAreBoundedAndWaitsCancel(t *testing.T) {
	db := openSplitTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var held []*sql.Conn
	for i := 0; i < defaultReadConnections; i++ {
		conn, err := db.readers.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, conn)
		defer conn.Close()
	}
	short, stop := context.WithTimeout(ctx, 30*time.Millisecond)
	defer stop()
	var value int
	if err := db.QueryRowContext(short, "SELECT value FROM counters").Scan(&value); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("saturated reader pool did not cancel: %v", err)
	}
	// Saturating all readers must not consume the writer's connection.
	if _, err := db.ExecContext(ctx, "UPDATE counters SET value = value + 1"); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	shortWrite, stopWrite := context.WithTimeout(ctx, 30*time.Millisecond)
	defer stopWrite()
	if _, err := db.ExecContext(shortWrite, "UPDATE counters SET value = 99"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("saturated writer pool did not cancel: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	for _, conn := range held {
		_ = conn.Close()
	}
	if err := db.QueryRowContext(ctx, "SELECT value FROM counters").Scan(&value); err != nil || value != 1 {
		t.Fatalf("cancelled write ran later: value=%d error=%v", value, err)
	}
	stats := Stats(db)
	if stats.Writer.MaxOpenConnections != 1 || stats.Reader.MaxOpenConnections != 2 {
		t.Fatalf("unexpected pool limits: %+v", stats)
	}
	if stats.Writer.WaitCount == 0 || stats.Reader.WaitCount == 0 {
		t.Fatalf("missing wait counters: %+v", stats)
	}
}

func checkConnectionPragmas(t *testing.T, ctx context.Context, conn *sql.Conn, reader bool) {
	t.Helper()
	expected := map[string]int{"foreign_keys": 1, "busy_timeout": 10000, "temp_store": 2}
	if reader {
		expected["query_only"] = 1
		expected["cache_size"] = -16384
	} else {
		expected["query_only"] = 0
		expected["synchronous"] = 1
		expected["wal_autocheckpoint"] = 1000
		expected["cache_size"] = -65536
	}
	for name, want := range expected {
		var got int
		if err := conn.QueryRowContext(ctx, "PRAGMA "+name).Scan(&got); err != nil || got != want {
			t.Fatalf("%s=%d, want %d, error=%v", name, got, want, err)
		}
	}
	var mode string
	if err := conn.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal_mode=%q error=%v", mode, err)
	}
	if reader {
		if _, err := conn.ExecContext(ctx, "UPDATE counters SET value = 123"); err == nil {
			t.Fatal("a read-only physical connection accepted a write")
		}
	}
}

func TestEveryPhysicalConnectionConfiguredIncludingReplacement(t *testing.T) {
	db := openSplitTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for round := 0; round < 2; round++ {
		// Holding both forces the pool to open distinct physical connections.
		var readers []*sql.Conn
		for i := 0; i < defaultReadConnections; i++ {
			conn, err := db.readers.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			readers = append(readers, conn)
			checkConnectionPragmas(t, ctx, conn, true)
		}
		for _, conn := range readers {
			_ = conn.Close()
		}
		conn, err := db.writer.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		checkConnectionPragmas(t, ctx, conn, false)
		_ = conn.Close()
		if round == 0 {
			db.readers.SetMaxIdleConns(0)
			db.writer.SetMaxIdleConns(0)
			db.readers.SetMaxIdleConns(defaultReadConnections)
			db.writer.SetMaxIdleConns(1)
		}
	}
}

func TestForeignKeysRollbackAndReadOnlyQueries(t *testing.T) {
	db := openSplitTestDB(t)
	if _, err := db.Exec(`CREATE TABLE parents (id INTEGER PRIMARY KEY);
		CREATE TABLE children (id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES parents(id))`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO children VALUES (1, 999)"); err == nil {
		t.Fatal("writer did not enforce foreign keys")
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("INSERT INTO parents VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("INSERT INTO children VALUES (1, 1)"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM parents").Scan(&count); err != nil || count != 0 {
		t.Fatalf("rollback count=%d error=%v", count, err)
	}
	rows, err := db.Query("DELETE FROM counters RETURNING id")
	if err == nil {
		defer rows.Close()
		// SQLite may defer execution until the first step.
		for rows.Next() {
			t.Fatal("Query accepted a write")
		}
		err = rows.Err()
	}
	if err == nil {
		t.Fatal("Query must reject writes, not silently route them")
	}
}

func TestSplitMigrationAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	for round := 0; round < 2; round++ {
		db, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := Migrate(db); err != nil {
			db.Close()
			t.Fatal(err)
		}
		var check string
		err = db.QueryRow("PRAGMA quick_check").Scan(&check)
		_ = db.Close()
		if err != nil || check != "ok" {
			t.Fatalf("round=%d quick_check=%q error=%v", round, check, err)
		}
	}
}

func TestMemoryDatabaseRemainsSingleConnection(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM users").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if stats := Stats(db); stats.Mode != "single_memory" || stats.Writer.MaxOpenConnections != 1 {
		t.Fatalf("unexpected memory stats: %+v", stats)
	}
}

func TestConcurrent360ClientsPreserveWrites(t *testing.T) {
	db := openSplitTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	const clients, rounds = 360, 4
	start := make(chan struct{})
	failures := make(chan error, clients)
	var workers sync.WaitGroup
	for i := 0; i < clients; i++ {
		workers.Go(func() {
			<-start
			for j := 0; j < rounds; j++ {
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					failures <- err
					return
				}
				_, err = tx.ExecContext(ctx, "UPDATE counters SET value = value + 1 WHERE id = 1")
				if err != nil {
					_ = tx.Rollback()
					failures <- err
					return
				}
				if err := tx.Commit(); err != nil {
					failures <- err
					return
				}
				var value int
				if err := db.QueryRowContext(ctx, "SELECT value FROM counters WHERE id = 1").Scan(&value); err != nil {
					failures <- err
					return
				}
			}
		})
	}
	close(start)
	workers.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	var value int
	if err := db.QueryRowContext(ctx, "SELECT value FROM counters WHERE id = 1").Scan(&value); err != nil || value != clients*rounds {
		t.Fatalf("lost writes: value=%d want=%d error=%v", value, clients*rounds, err)
	}
	t.Logf("%d clients, %d committed increments, pools: %+v", clients, value, Stats(db))
}

func TestOpenOptionsRejectInvalidReaderLimits(t *testing.T) {
	for _, limit := range []int{-1, 5, 100} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			if db, err := OpenWithOptions(filepath.Join(t.TempDir(), "bad.db"), Options{ReadConnections: limit}); err == nil {
				db.Close()
				t.Fatal("accepted invalid reader count")
			}
		})
	}
}
