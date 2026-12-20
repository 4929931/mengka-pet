package database

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"time"
)

// WatchWAL reports physical growth without opening an extra SQLite reader,
// forcing a checkpoint, or resetting the application. SQLite still owns WAL
// recycling; a growing file can also be caused by a large write transaction.
func (db *DB) WatchWAL(ctx context.Context, log *slog.Logger) {
	if db.walPath == "" {
		return
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	var lastWarning time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			stat, err := os.Stat(db.walPath)
			switch {
			case errors.Is(err, os.ErrNotExist), err == nil && stat.Size() < 128*1024*1024:
				lastWarning = time.Time{}
			case now.Sub(lastWarning) < 2*time.Minute:
				continue
			case err != nil:
				log.Warn("SQLite WAL stat failed", "error", err)
				lastWarning = now
			default:
				stats := Stats(db)
				log.Warn("SQLite WAL is large; check for old readers or long transactions",
					"bytes", stat.Size(), "readers_in_use", stats.Reader.InUse,
					"read_wait_count", stats.Reader.WaitCount, "writer_in_use", stats.Writer.InUse)
				lastWarning = now
			}
		}
	}
}
