package autocontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/timeutil"
)

func newCompletionFixture(t *testing.T) *Scheduler {
	t.Helper()
	db := newPokeWaitTestDB(t)
	for _, statement := range []string{
		`INSERT INTO qq_bindings (id, qq_number) VALUES (1, '10001')`,
		`INSERT INTO pet_auto_control_configs (qq_binding_id, enabled, school_count, school_remaining, plan_json)
		 VALUES (1, 1, 5, 5, '[{"id":"p1","activity":"school","control_mode":"count","count":5}]')`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	s := NewScheduler(db, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := s.startPlanActivity(context.Background(), 1, "p1", "6100-story", "school", "course", 600); err != nil {
		t.Fatal(err)
	}
	started := timeutil.Current().Add(-10 * time.Minute).Format(time.RFC3339)
	if _, err := db.Exec(`UPDATE pet_auto_control_states SET activity_started_at = ?, last_run_at = ? WHERE qq_binding_id = 1`, started, started); err != nil {
		t.Fatal(err)
	}
	return s
}

func finishCompletionFixture(s *Scheduler) error {
	return s.completeActivity(context.Background(), 1, "6100-story", "p1", "school", "course", 600)
}

func assertCompletionFixture(t *testing.T, s *Scheduler, count int64, story string) {
	t.Helper()
	cfg, err := LoadConfig(context.Background(), s.db, 1)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SchoolExecuted != count || cfg.SchoolRemaining != 5-count ||
		len(cfg.Plan) != 1 || cfg.Plan[0].ExecutedCount != count {
		t.Fatalf("inconsistent completion progress: %+v", cfg)
	}
	if count > 0 && (cfg.SchoolDurationUsed < 600 || cfg.SchoolDurationUsed > 602 ||
		cfg.Plan[0].ExecutedSeconds != cfg.SchoolDurationUsed) {
		t.Fatalf("inconsistent duration: counters=%d plan=%d", cfg.SchoolDurationUsed, cfg.Plan[0].ExecutedSeconds)
	}
	state, err := LoadState(context.Background(), s.db, 1)
	if err != nil {
		t.Fatal(err)
	}
	if state.CurrentStoryID != story {
		t.Fatalf("story = %q, want %q", state.CurrentStoryID, story)
	}
	for _, table := range []string{"pet_auto_control_completions", "pet_auto_control_logs WHERE action = 'complete'"} {
		var got int64
		if err := s.db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != count {
			t.Fatalf("%s rows = %d, want %d", table, got, count)
		}
	}
}

func TestActivityCompletionIsAtomicAndRetryable(t *testing.T) {
	for _, table := range []string{"pet_auto_control_configs", "pet_auto_control_completions", "pet_auto_control_logs", "pet_auto_control_states"} {
		t.Run(table, func(t *testing.T) {
			s := newCompletionFixture(t)
			operation := "UPDATE"
			if table == "pet_auto_control_completions" || table == "pet_auto_control_logs" {
				operation = "INSERT"
			}
			if _, err := s.db.Exec(fmt.Sprintf(`CREATE TRIGGER fail_completion BEFORE %s ON %s
				BEGIN SELECT RAISE(ABORT, 'injected completion failure'); END`, operation, table)); err != nil {
				t.Fatal(err)
			}
			if err := finishCompletionFixture(s); err == nil {
				t.Fatal("expected injected database failure")
			}
			assertCompletionFixture(t, s, 0, "6100-story")
			if _, err := s.db.Exec("DROP TRIGGER fail_completion"); err != nil {
				t.Fatal(err)
			}
			if err := finishCompletionFixture(s); err != nil {
				t.Fatal(err)
			}
			assertCompletionFixture(t, s, 1, "")
		})
	}
}

func TestActivityCompletionDeduplicatesConcurrentRetries(t *testing.T) {
	s := newCompletionFixture(t)
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for range 20 {
		wg.Go(func() { errs <- finishCompletionFixture(s) })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	assertCompletionFixture(t, s, 1, "")
	// A late retry must not erase or complete a newer tracked activity.
	if err := s.startPlanActivity(context.Background(), 1, "p1", "new-story", "school", "course", 600); err != nil {
		t.Fatal(err)
	}
	if err := finishCompletionFixture(s); err != nil {
		t.Fatal(err)
	}
	assertCompletionFixture(t, s, 1, "new-story")
	if err := s.completeActivity(context.Background(), 1, "never-tracked", "p1", "school", "course", 600); !errors.Is(err, errStaleActivity) {
		t.Fatalf("stale completion error = %v", err)
	}
	assertCompletionFixture(t, s, 1, "new-story")
}

func TestActivityStartSurvivesEncourageErrorsAndDiagnostics(t *testing.T) {
	s := newCompletionFixture(t)
	before, err := LoadState(context.Background(), s.db, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range []struct {
		action  string
		success bool
	}{
		{"encourage", true}, {"encourage", false}, {"complete", false},
		{"status", false}, {"precheck", false}, {"start", false}, {"settle", false},
	} {
		s.record(1, event.action, "school", "course", event.success, "diagnostic", "")
		state, err := LoadState(context.Background(), s.db, 1)
		if err != nil {
			t.Fatal(err)
		}
		if state.ActivityStartedAt != before.ActivityStartedAt || state.CurrentStoryID != before.CurrentStoryID {
			t.Fatalf("event %+v erased activity tracking: %+v", event, state)
		}
	}
	// Simulate the next tick a few seconds after the diagnostic heartbeat.
	if _, err := s.db.Exec(`UPDATE pet_auto_control_states SET last_run_at = ? WHERE qq_binding_id = 1`,
		timeutil.Current().Add(-5*time.Second).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	if got := s.actualActivityDuration(context.Background(), 1, 600); got < 600 || got > 602 {
		t.Fatalf("duration = %d, want original ten-minute start, not latest diagnostic", got)
	}
}

func TestLoadConfigKeepsSchoolTargetAndUsedDurationSeparate(t *testing.T) {
	s := newCompletionFixture(t)
	if _, err := s.db.Exec(`UPDATE pet_auto_control_configs SET school_duration_seconds = 7200,
		school_duration_executed = 600 WHERE qq_binding_id = 1`); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(context.Background(), s.db, 1)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SchoolDuration != 7200 || cfg.SchoolDurationUsed != 600 {
		t.Fatalf("target=%d used=%d, want 7200 and 600", cfg.SchoolDuration, cfg.SchoolDurationUsed)
	}
}

type settlementFixtureClient struct {
	statuses    []json.RawMessage
	statusError error
	settleError error
	settleCalls int
}

func (c *settlementFixtureClient) GetPetStatus(context.Context, int64, string) (json.RawMessage, error) {
	if c.statusError != nil {
		return nil, c.statusError
	}
	if len(c.statuses) == 0 {
		return nil, errors.New("test did not supply a status")
	}
	result := c.statuses[0]
	c.statuses = c.statuses[1:]
	return result, nil
}

func (c *settlementFixtureClient) SettlePetActivity(_ context.Context, _ int64, _, story string) (json.RawMessage, error) {
	c.settleCalls++
	if story != "6100-story" {
		return nil, fmt.Errorf("unexpected settlement target %q", story)
	}
	return nil, c.settleError
}

func settlementFixtureStatus(activity, story string, remaining int64) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{"data": map[string]any{
		"self_id": 10001, "pet_id": "pet1", "activity": activity, "story_id": story,
		"left_seconds": remaining, "start_time": timeutil.Current().Add(-10 * time.Minute).Unix(),
	}})
	return raw
}

func settleCompletionFixture(t *testing.T, s *Scheduler, c *settlementFixtureClient) error {
	t.Helper()
	state, err := LoadState(context.Background(), s.db, 1)
	if err != nil {
		t.Fatal(err)
	}
	return s.settleTrackedActivity(context.Background(), c, 1, 10001, "pet1", state, 600)
}

func TestSettlementFailureRetainsStoryAndReconcilesBeforeRetry(t *testing.T) {
	for _, cause := range []error{context.DeadlineExceeded, errors.New("操作失败: 135004")} {
		t.Run(cause.Error(), func(t *testing.T) {
			s := newCompletionFixture(t)
			client := &settlementFixtureClient{
				statuses:    []json.RawMessage{settlementFixtureStatus("study", "6100-story", 0)},
				settleError: cause,
			}
			if err := settleCompletionFixture(t, s, client); !errors.Is(err, cause) {
				t.Fatalf("error = %v, want %v", err, cause)
			}
			assertCompletionFixture(t, s, 0, "6100-story")
			state, _ := LoadState(context.Background(), s.db, 1)
			if !state.SettlementPending {
				t.Fatal("missing persistent settlement pending flag")
			}
			// Simulate process restart and a lost successful reply: remote is idle.
			s = NewScheduler(s.db, nil, s.log)
			client.statuses = []json.RawMessage{settlementFixtureStatus("idle", "", 0)}
			if err := settleCompletionFixture(t, s, client); err != nil {
				t.Fatal(err)
			}
			if client.settleCalls != 1 {
				t.Fatal("possibly executed settlement was blindly replayed")
			}
			assertCompletionFixture(t, s, 1, "")
		})
	}
}

func TestSettlementRequiresConfirmedStateChange(t *testing.T) {
	for _, test := range []struct {
		name  string
		after json.RawMessage
		err   error
	}{
		{"still same story", settlementFixtureStatus("study", "6100-story", 0), errSettlementPending},
		{"idle", settlementFixtureStatus("idle", "", 0), nil},
		{"different story", settlementFixtureStatus("work", "6400-new", 500), nil},
		{"malformed", json.RawMessage(`{"data":{}}`), errors.New("invalid")},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := newCompletionFixture(t)
			client := &settlementFixtureClient{statuses: []json.RawMessage{
				settlementFixtureStatus("study", "6100-story", 0), test.after,
			}}
			err := settleCompletionFixture(t, s, client)
			if test.err != nil {
				if err == nil {
					t.Fatal("unconfirmed settlement counted as complete")
				}
				assertCompletionFixture(t, s, 0, "6100-story")
			} else {
				if err != nil {
					t.Fatal(err)
				}
				assertCompletionFixture(t, s, 1, "")
			}
		})
	}
}

func TestSettlementDoesNotRecallActiveOrUnverifiedPet(t *testing.T) {
	for _, status := range []json.RawMessage{
		settlementFixtureStatus("study", "6100-story", 100),
		json.RawMessage(`{}`), json.RawMessage(`{"data":{"activity":"idle"}}`),
		json.RawMessage(`{"data":{"self_id":10001,"pet_id":"pet1","activity":"study","story_id":"6100-story"}}`),
		json.RawMessage(`{"data":{"self_id":10001,"pet_id":"wrong","activity":"idle","story_id":"","left_seconds":0}}`),
	} {
		t.Run(string(status), func(t *testing.T) {
			s := newCompletionFixture(t)
			client := &settlementFixtureClient{statuses: []json.RawMessage{status}}
			if err := settleCompletionFixture(t, s, client); err == nil {
				t.Fatal("active or unverified status was accepted")
			}
			if client.settleCalls != 0 {
				t.Fatal("unsafe settlement request sent")
			}
			assertCompletionFixture(t, s, 0, "6100-story")
		})
	}
}

func TestCompletionMigrationIsRepeatableAndPreservesTracking(t *testing.T) {
	s := newCompletionFixture(t)
	if _, err := s.db.Exec(`UPDATE pet_auto_control_states SET settlement_pending = 1 WHERE qq_binding_id = 1`); err != nil {
		t.Fatal(err)
	}
	before, _ := LoadState(context.Background(), s.db, 1)
	if err := database.Migrate(s.db); err != nil {
		t.Fatal(err)
	}
	after, err := LoadState(context.Background(), s.db, 1)
	if err != nil {
		t.Fatal(err)
	}
	if before.CurrentStoryID != after.CurrentStoryID || before.ActivityStartedAt != after.ActivityStartedAt || !after.SettlementPending {
		t.Fatal("repeat migration modified activity tracking")
	}
}
