package taskgroups

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func receive(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(2 * time.Second):
		t.Fatal("task did not run in time")
	}
}

func register(t *testing.T, e *Engine, parent context.Context, id int64, kind string, group Group, run func(context.Context) Result) {
	t.Helper()
	if err := e.Register(parent, Job{Key: Key{id, kind}, Group: group, Interval: time.Hour,
		Timeout: time.Minute, Run: run}); err != nil {
		t.Fatal(err)
	}
}

func TestOnDemandBackgroundJobRunsOnlyWhenNotifiedAndCoalesces(t *testing.T) {
	e := New(context.Background(), Options{InteractionAccounts: 1})
	defer e.Stop()
	key := Key{BindingID: 1, Kind: "demand"}
	started := make(chan struct{}, 3)
	release := make(chan struct{})
	if err := e.Register(context.Background(), Job{Key: key, Group: Interaction, OnDemand: true,
		Timeout: time.Second, Run: func(ctx context.Context) Result {
			started <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
			}
			return Result{}
		}}); err != nil {
		t.Fatal(err)
	}
	quiet := func() {
		t.Helper()
		select {
		case <-started:
			t.Fatal("on-demand job ran without pending notification")
		case <-time.After(30 * time.Millisecond):
		}
	}
	quiet()
	if !e.Notify(key) {
		t.Fatal("could not activate idle job")
	}
	receive(t, started)
	for range 4 {
		if !e.Notify(key) {
			t.Fatal("active job could not mark a follow-up")
		}
	}
	close(release)
	receive(t, started)
	quiet()
}

func TestSaturatedBackgroundDoesNotBlockCoreOrMaintenance(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e := New(ctx, Options{InteractionAccounts: 2, DailyAccounts: 1})
	defer e.Stop()
	started := make(chan struct{}, 3)
	block := func(ctx context.Context) Result {
		started <- struct{}{}
		<-ctx.Done()
		return Result{}
	}
	register(t, e, ctx, 1, "scan", Interaction, block)
	register(t, e, ctx, 2, "scan", Interaction, block)
	register(t, e, ctx, 3, "pk", Daily, block)
	for range 3 {
		receive(t, started)
	}
	core, maintenance := make(chan struct{}, 1), make(chan struct{}, 1)
	register(t, e, ctx, 4, "activity", Core, func(ctx context.Context) Result {
		if GroupOf(ctx) != Core {
			t.Error("core context lost")
		}
		core <- struct{}{}
		return Result{}
	})
	register(t, e, ctx, 0, "expiry", Maintenance, func(context.Context) Result {
		maintenance <- struct{}{}
		return Result{}
	})
	receive(t, core)
	receive(t, maintenance)
}

func TestBlockedAccountDoesNotHideAnotherAccountsFutureDueTime(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e := New(ctx, Options{InteractionAccounts: 2})
	defer e.Stop()
	started, next := make(chan struct{}, 1), make(chan struct{}, 1)
	register(t, e, ctx, 1, "long", Interaction, func(ctx context.Context) Result {
		started <- struct{}{}
		<-ctx.Done()
		return Result{}
	})
	receive(t, started)
	register(t, e, ctx, 1, "same-account", Interaction, func(context.Context) Result {
		t.Error("same account overlapped")
		return Result{}
	})
	if err := e.Register(ctx, Job{Key: Key{2, "future"}, Group: Interaction,
		Initial: 20 * time.Millisecond, Interval: time.Hour, Timeout: time.Second,
		Run: func(context.Context) Result { next <- struct{}{}; return Result{} }}); err != nil {
		t.Fatal(err)
	}
	receive(t, next)
}

func TestCancelledGenerationCannotOverlapReplacement(t *testing.T) {
	e := New(context.Background(), Options{})
	defer e.Stop()
	oldParent, oldCancel := context.WithCancel(context.Background())
	defer oldCancel()
	started, release, replacement := make(chan struct{}, 1), make(chan struct{}), make(chan struct{}, 1)
	register(t, e, oldParent, 1, "activity", Core, func(context.Context) Result {
		started <- struct{}{}
		// Simulate an already-sent request that cannot be force-killed.
		<-release
		return Result{}
	})
	receive(t, started)
	e.CancelBinding(1)
	register(t, e, context.Background(), 1, "activity", Core, func(context.Context) Result {
		replacement <- struct{}{}
		return Result{}
	})
	select {
	case <-replacement:
		t.Fatal("new generation overlapped an unfinished old request")
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	receive(t, replacement)
}

func TestThousandIndependentCoreJobsHaveNoBackgroundRoundPool(t *testing.T) {
	e := New(context.Background(), Options{InteractionAccounts: 1})
	defer e.Stop()
	var count atomic.Int64
	done := make(chan struct{})
	for i := int64(1); i <= 1000; i++ {
		register(t, e, context.Background(), i, "activity", Core, func(context.Context) Result {
			if count.Add(1) == 1000 {
				close(done)
			}
			return Result{}
		})
	}
	receive(t, done)
}

func TestPanicIsRedactedAndBackgroundCapacityIsReleased(t *testing.T) {
	samples := make(chan Sample, 4)
	e := New(context.Background(), Options{InteractionAccounts: 1, Observe: func(sample Sample) { samples <- sample }})
	defer e.Stop()
	register(t, e, context.Background(), 1, "panic", Interaction, func(context.Context) Result {
		panic("secret token must not be exposed")
	})
	select {
	case sample := <-samples:
		if !sample.Panicked || sample.Err == nil || sample.Stack == "" ||
			strings.Contains(sample.Err.Error(), "secret") || strings.Contains(sample.Stack, "secret token") {
			t.Fatalf("unsafe panic diagnostic: %+v", sample)
		}
	case <-time.After(time.Second):
		t.Fatal("panic sample missing")
	}
	next := make(chan struct{}, 1)
	register(t, e, context.Background(), 2, "next", Interaction, func(context.Context) Result {
		next <- struct{}{}
		return Result{}
	})
	receive(t, next)
}

func TestStopRejectsNewJobsAndDoesNotResetExternalProgress(t *testing.T) {
	e := New(context.Background(), Options{})
	var count atomic.Int64
	count.Store(7)
	e.Stop()
	err := e.Register(context.Background(), Job{Key: Key{1, "after-stop"}, Group: Core,
		Interval: time.Second, Timeout: time.Second,
		Run: func(context.Context) Result { count.Store(0); return Result{} }})
	if err == nil || count.Load() != 7 || !e.Snapshot().Stopped {
		t.Fatal(fmt.Sprint("invalid shutdown: ", err))
	}
}

func TestRelatedCoreFlowsSerializeOnlyWithinTheirAccount(t *testing.T) {
	e := New(context.Background(), Options{})
	defer e.Stop()
	started, release, same, other := make(chan struct{}, 1), make(chan struct{}), make(chan struct{}, 1), make(chan struct{}, 1)
	for _, job := range []Job{
		{Key: Key{1, "activity"}, Group: Core, Interval: time.Hour, Timeout: time.Minute, AccountSerial: true,
			Run: func(ctx context.Context) Result {
				started <- struct{}{}
				select {
				case <-release:
				case <-ctx.Done():
				}
				return Result{}
			}},
	} {
		if err := e.Register(context.Background(), job); err != nil {
			t.Fatal(err)
		}
	}
	receive(t, started)
	for _, spec := range []struct {
		id     int64
		target chan struct{}
	}{{1, same}, {2, other}} {
		if err := e.Register(context.Background(), Job{Key: Key{spec.id, "recall"}, Group: Core, Interval: time.Hour, Timeout: time.Minute, AccountSerial: true,
			Run: func(context.Context) Result { spec.target <- struct{}{}; return Result{} }}); err != nil {
			t.Fatal(err)
		}
	}
	receive(t, other)
	select {
	case <-same:
		t.Fatal("same-account state flow overlapped")
	default:
	}
	close(release)
	receive(t, same)
}

func TestBackgroundNotifyCoalescesWhileCallbackIsRunning(t *testing.T) {
	e := New(context.Background(), Options{InteractionAccounts: 1})
	defer e.Stop()
	first, release, second := make(chan struct{}, 1), make(chan struct{}), make(chan struct{}, 1)
	var calls atomic.Int64
	key := Key{1, "coin"}
	register(t, e, context.Background(), key.BindingID, key.Kind, Interaction, func(ctx context.Context) Result {
		if calls.Add(1) == 1 {
			first <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
			}
		} else {
			second <- struct{}{}
		}
		return Result{}
	})
	receive(t, first)
	for range 20 {
		if !e.Notify(key) {
			t.Fatal("notify rejected active job")
		}
	}
	close(release)
	receive(t, second)
	if calls.Load() != 2 {
		t.Fatal("notify created overlapping or duplicate callbacks")
	}
}
