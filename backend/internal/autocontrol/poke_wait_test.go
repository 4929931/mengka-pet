package autocontrol

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"qq-pet/backend/internal/config"
	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/mokant"
)

func TestWorkerPokeWaitFallsBackWhenNoFutureRunIsScheduled(t *testing.T) {
	tests := []struct {
		name   string
		worker *bindingWorker
	}{
		{name: "missing worker"},
		{name: "no scheduled run", worker: &bindingWorker{}},
		{name: "expired scheduled run", worker: &bindingWorker{pokeNextAt: time.Now().Add(-time.Minute)}},
		{name: "scheduled run is due", worker: &bindingWorker{pokeNextAt: time.Now()}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &Scheduler{workers: make(map[int64]*bindingWorker)}
			if tt.worker != nil {
				s.workers[1] = tt.worker
			}
			for attempt := 0; attempt < 5; attempt++ {
				if got := s.workerPokeWait(1); got != pokeIdleRetry {
					t.Fatalf("attempt %d: wait = %s, want idle retry %s", attempt, got, pokeIdleRetry)
				}
			}
		})
	}
}

func TestWorkerPokeWaitPreservesFutureSchedule(t *testing.T) {
	for _, gap := range []time.Duration{10 * time.Second, 30 * time.Second} {
		t.Run(gap.String(), func(t *testing.T) {
			deadline := time.Now().Add(gap)
			worker := &bindingWorker{pokeNextAt: deadline}
			s := &Scheduler{workers: map[int64]*bindingWorker{1: worker}}

			before := time.Now()
			got := s.workerPokeWait(1)
			after := time.Now()
			if got <= 0 || got < deadline.Sub(after) || got > deadline.Sub(before) {
				t.Fatalf("wait = %s, want remaining time until existing deadline", got)
			}
			if !worker.pokeNextAt.Equal(deadline) {
				t.Fatal("calculating the wait changed the successful action's schedule")
			}
		})
	}
}

func TestAutoPokeEarlyReturnDoesNotCauseImmediateRetry(t *testing.T) {
	tests := []struct {
		name          string
		disabled      bool
		expired       bool
		cancelContext bool
		closeDatabase bool
	}{
		{name: "feature disabled but other care stays enabled", disabled: true},
		{name: "online cache not ready"},
		{name: "subscription expired", expired: true},
		{name: "context cancelled", cancelContext: true},
		{name: "configuration read fails", closeDatabase: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := newPokeWaitTestDB(t)
			expiresAt := time.Now().Add(24 * time.Hour)
			if tt.expired {
				expiresAt = time.Now().Add(-time.Hour)
			}
			if _, err := db.Exec(`INSERT INTO qq_bindings (id, qq_number, node_id, service_expires_at) VALUES (1, '10001', 1, ?)`, expiresAt.Format(time.RFC3339)); err != nil {
				t.Fatal(err)
			}
			pokeEnabled := 1
			if tt.disabled {
				pokeEnabled = 0
			}
			if _, err := db.Exec(`INSERT INTO pet_auto_control_configs (qq_binding_id, enabled, auto_poke_enabled, auto_feed_enabled) VALUES (1, 1, ?, 1)`, pokeEnabled); err != nil {
				t.Fatal(err)
			}
			if tt.closeDatabase {
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
			}

			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			// Never start this client: a missing cache must return before any QQ action.
			client := mokant.NewClient(config.Load(), logger)
			s := NewScheduler(db, client, logger)
			s.workers[1] = &bindingWorker{pokeNextAt: time.Now().Add(-time.Minute)}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tt.cancelContext {
				cancel()
			}

			for attempt := 0; attempt < 5; attempt++ {
				s.runAutoPokeTick(ctx, 1, "10001")
				if got := s.workerPokeWait(1); got != pokeIdleRetry {
					t.Fatalf("attempt %d after early return: wait = %s, want %s", attempt, got, pokeIdleRetry)
				}
			}
		})
	}
}

func TestWorkerPokeWaitHundredsOfExpiredSchedulesBackOff(t *testing.T) {
	const bindings = 400
	s := &Scheduler{workers: make(map[int64]*bindingWorker, bindings)}
	expired := time.Now().Add(-time.Minute)
	for id := int64(1); id <= bindings; id++ {
		s.workers[id] = &bindingWorker{pokeNextAt: expired}
	}
	for attempt := 0; attempt < 5; attempt++ {
		for id := int64(1); id <= bindings; id++ {
			if got := s.workerPokeWait(id); got != pokeIdleRetry {
				t.Fatalf("binding %d, attempt %d: wait = %s, want %s", id, attempt, got, pokeIdleRetry)
			}
		}
	}
}

func newPokeWaitTestDB(t *testing.T) database.Store {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "autocontrol.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	return db
}
