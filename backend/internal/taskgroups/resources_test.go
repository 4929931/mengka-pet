package taskgroups

import (
	"context"
	"testing"
	"time"
)

func TestResourceSamplesArePerCallbackAndNotLeakedBetweenRounds(t *testing.T) {
	samples := make(chan Sample, 4)
	engine := New(context.Background(), Options{Observe: func(sample Sample) {
		select {
		case samples <- sample:
		default:
		}
	}})
	defer engine.Stop()
	if err := engine.Register(context.Background(), Job{Key: Key{BindingID: 1, Kind: "resource"}, Group: Core,
		Interval: time.Millisecond, Timeout: time.Second, Run: func(ctx context.Context) Result {
			RecordResource(ctx, "db_call", 2*time.Millisecond)
			RecordResource(ctx, "db_phase", 3*time.Millisecond)
			RecordResource(ctx, "physical_slot_wait", 4*time.Millisecond)
			RecordResource(ctx, "reply_wait", 5*time.Millisecond)
			return Result{After: time.Millisecond}
		}}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case sample := <-samples:
			if sample.Resources.DBCalls != 1 || sample.Resources.DBCall != 2*time.Millisecond ||
				sample.Resources.DBPhase != 3*time.Millisecond || sample.Resources.PhysicalSlotWait != 4*time.Millisecond ||
				sample.Resources.ReplyWait != 5*time.Millisecond {
				t.Fatalf("%+v", sample.Resources)
			}
		case <-time.After(time.Second):
			t.Fatal("no resource sample")
		}
	}
}
