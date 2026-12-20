package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"qq-pet/backend/internal/taskgroups"

	_ "modernc.org/sqlite"
)

const defaultReadConnections = 2

// Store is the database API used by services. *sql.DB also implements it, so
// small isolated test databases do not need a separate adapter.
type Store interface {
	Exec(string, ...any) (sql.Result, error)
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	Query(string, ...any) (*sql.Rows, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
	QueryRowContext(context.Context, string, ...any) *sql.Row
	Begin() (*sql.Tx, error)
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
	Ping() error
	PingContext(context.Context) error
	Close() error
}

type Options struct {
	// Zero selects the conservative default of two readers. The upper bound
	// prevents accidentally creating hundreds of SQLite page caches.
	ReadConnections int
}

// DB has a single writable connection and a small read-only pool. Query methods
// are for reads only: they never parse SQL or fall back to a writable connection.
// A transaction always stays on the writer, including all of its SELECTs.
type DB struct {
	writer      *sql.DB
	readers     *sql.DB
	walPath     string
	readTimeout time.Duration
}

type PoolStats struct {
	Mode   string      `json:"mode"`
	Writer sql.DBStats `json:"writer"`
	Reader sql.DBStats `json:"reader"`
}

var _ Store = (*DB)(nil)
var _ Store = (*sql.DB)(nil)

func Open(path string) (*DB, error) {
	return OpenWithOptions(path, Options{})
}

func OpenWithOptions(path string, options Options) (*DB, error) {
	readerCount := options.ReadConnections
	if readerCount == 0 {
		readerCount = defaultReadConnections
	}
	if readerCount < 1 || readerCount > 4 {
		return nil, errors.New("SQLite read connections must be between 1 and 4")
	}
	if path == "" || strings.HasPrefix(path, "file:") {
		return nil, errors.New("SQLite Open requires a filename or :memory:, not a URI")
	}
	memory := path == ":memory:"
	if !memory {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		path = absolute
		if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
			return nil, err
		}
	}
	writer, err := sql.Open("sqlite", sqliteDSN(path, false, memory))
	if err != nil {
		return nil, err
	}
	writer.SetMaxOpenConns(1)
	writer.SetMaxIdleConns(1)
	db := &DB{writer: writer, readers: writer}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := writer.PingContext(ctx); err != nil {
		writer.Close()
		return nil, err
	}
	// Ordinary :memory: databases cannot use WAL or be shared across distinct
	// connections. Keep isolated unit-test databases on their single connection.
	if memory {
		return db, nil
	}
	var mode string
	if err := writer.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		writer.Close()
		return nil, err
	}
	if !strings.EqualFold(mode, "wal") {
		writer.Close()
		return nil, fmt.Errorf("SQLite read/write splitting requires WAL, got %q", mode)
	}
	readers, err := sql.Open("sqlite", sqliteDSN(path, true, false))
	if err != nil {
		writer.Close()
		return nil, err
	}
	readers.SetMaxOpenConns(readerCount)
	readers.SetMaxIdleConns(readerCount)
	db.readers = readers
	db.walPath = path + "-wal"
	db.readTimeout = 25 * time.Second
	if err := readers.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func sqliteDSN(path string, readOnly, memory bool) string {
	query := url.Values{}
	// modernc runs these on EVERY newly opened physical connection, including
	// replacement connections. A one-off db.Exec(PRAGMA ...) is insufficient.
	query.Add("_pragma", "busy_timeout(10000)")
	query.Add("_pragma", "foreign_keys(1)")
	query.Add("_pragma", "temp_store(MEMORY)")
	if readOnly {
		query.Set("mode", "ro")
		query.Add("_pragma", "query_only(1)")
		query.Add("_pragma", "cache_size(-16384)")
	} else {
		query.Add("_pragma", "synchronous(NORMAL)")
		query.Add("_pragma", "cache_size(-65536)")
		query.Add("_pragma", "wal_autocheckpoint(1000)")
		query.Set("_txlock", "immediate")
		if !memory {
			query.Add("_pragma", "journal_mode(WAL)")
			// This applies on WAL reset, not while a reader pins old frames.
			query.Add("_pragma", "journal_size_limit(33554432)")
		}
	}
	if memory {
		return ":memory:?" + query.Encode()
	}
	filename := filepath.ToSlash(path)
	if len(filename) >= 2 && filename[1] == ':' {
		filename = "/" + filename
	}
	uri := url.URL{Scheme: "file", Path: filename, RawQuery: query.Encode()}
	return uri.String()
}

// Writer is used for startup migrations and, if ever needed, explicit
// write-returning queries. Never pass it to ordinary read-only services.
func Writer(db Store) Store {
	if split, ok := db.(*DB); ok {
		return split.writer
	}
	return db
}

func Stats(db Store) PoolStats {
	if split, ok := db.(*DB); ok {
		result := PoolStats{Mode: "wal_read_write", Writer: split.writer.Stats()}
		if split.readers == split.writer {
			result.Mode = "single_memory"
		} else {
			result.Reader = split.readers.Stats()
		}
		return result
	}
	if single, ok := db.(*sql.DB); ok {
		return PoolStats{Mode: "single", Writer: single.Stats()}
	}
	return PoolStats{Mode: "unknown"}
}

func (db *DB) Exec(query string, args ...any) (sql.Result, error) {
	return db.writer.Exec(query, args...)
}

func (db *DB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	defer taskgroups.MeasureResource(ctx, "db_call")()
	return db.writer.ExecContext(ctx, query, args...)
}

func (db *DB) Query(query string, args ...any) (*sql.Rows, error) {
	return db.QueryContext(context.Background(), query, args...)
}

func (db *DB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	defer taskgroups.MeasureResource(ctx, "db_call")()
	readCtx, cancel := db.readContext(ctx)
	rows, err := db.readers.QueryContext(readCtx, query, args...)
	if err != nil {
		cancel()
	}
	return rows, err
}

func (db *DB) QueryRow(query string, args ...any) *sql.Row {
	return db.QueryRowContext(context.Background(), query, args...)
}

func (db *DB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	// *sql.Row.Scan happens after this method returns. Complete SQL-only
	// business helpers separately measure through Scan and decoding.
	defer taskgroups.MeasureResource(ctx, "db_call")()
	readCtx, _ := db.readContext(ctx)
	return db.readers.QueryRowContext(readCtx, query, args...)
}

// database/sql keeps the context until Rows closes and closes the cursor on
// deadline even if the caller never calls Next, Close, or Row.Scan. Do not
// cancel on return: that would close a live cursor. A successful call with
// a new deadline retains only its timer/context until expiry; shorter caller
// deadlines are reused without adding a timer.
func (db *DB) readContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if db.readTimeout <= 0 {
		return ctx, func() {}
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= db.readTimeout {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, db.readTimeout)
}

func (db *DB) Begin() (*sql.Tx, error) {
	return db.writer.Begin()
}

func (db *DB) BeginTx(ctx context.Context, options *sql.TxOptions) (*sql.Tx, error) {
	defer taskgroups.MeasureResource(ctx, "db_call")()
	return db.writer.BeginTx(ctx, options)
}

func (db *DB) Ping() error {
	return db.PingContext(context.Background())
}

func (db *DB) PingContext(ctx context.Context) error {
	if err := db.writer.PingContext(ctx); err != nil {
		return err
	}
	if db.readers != db.writer {
		return db.readers.PingContext(ctx)
	}
	return nil
}

func (db *DB) Close() error {
	var readErr error
	if db.readers != db.writer {
		readErr = db.readers.Close()
	}
	return errors.Join(readErr, db.writer.Close())
}
