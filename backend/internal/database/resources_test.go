package database

import (
	"context"
	"errors"
	"testing"
	"time"

	"qq-pet/backend/internal/taskgroups"
)

func TestResourceTimingIncludesCancelledDatabasePoolWait(t *testing.T) {
	db := openSplitTestDB(t)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	samples := make(chan taskgroups.Sample, 1)
	engine := taskgroups.New(context.Background(), taskgroups.Options{Observe: func(s taskgroups.Sample) {
		select {
		case samples <- s:
		default:
		}
	}})
	defer engine.Stop()
	if err := engine.Register(context.Background(), taskgroups.Job{Key: taskgroups.Key{BindingID: 1, Kind: "db"}, Group: taskgroups.Core,
		Interval: time.Hour, Timeout: 30 * time.Millisecond, Run: func(ctx context.Context) taskgroups.Result {
			_, err := db.ExecContext(ctx, "UPDATE counters SET value=1")
			return taskgroups.Result{Err: err}
		}}); err != nil {
		t.Fatal(err)
	}
	select {
	case sample := <-samples:
		if !errors.Is(sample.Err, context.DeadlineExceeded) || sample.Resources.DBCalls != 1 || sample.Resources.DBCall < 10*time.Millisecond {
			t.Fatalf("DB wait not captured: %+v err=%v", sample.Resources, sample.Err)
		}
		if sample.Resources.ClassAdmission != 0 || sample.Resources.ReplyWait != 0 {
			t.Fatal("DB time attributed to WS")
		}
	case <-time.After(time.Second):
		t.Fatal("database wait did not stop")
	}
}
