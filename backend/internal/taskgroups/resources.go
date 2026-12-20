package taskgroups

import (
	"context"
	"sync"
	"time"
)

type resourceKey struct{}

// Durations are cumulative within one callback, not mutually exclusive wall
// time. DBCall excludes later cursor iteration; DBPhase measures instrumented
// SQL-only helpers through Scan/decoding. Neither includes game-server time.
type Resources struct {
	DBCalls             int64
	DBCall              time.Duration
	DBPhase             time.Duration
	StateGateWait       time.Duration
	SharedReadWait      time.Duration
	ClassAdmission      time.Duration
	PhysicalSlotWait    time.Duration
	PrepareAndWriteLock time.Duration
	Write               time.Duration
	ReplyWait           time.Duration
}

type resourceTrace struct {
	mu    sync.Mutex
	value Resources
}

func RecordResource(ctx context.Context, stage string, elapsed time.Duration) {
	trace, _ := ctx.Value(resourceKey{}).(*resourceTrace)
	if trace == nil {
		return
	}
	trace.mu.Lock()
	defer trace.mu.Unlock()
	elapsed = max(elapsed, 0)
	switch stage {
	case "db_call":
		trace.value.DBCalls++
		trace.value.DBCall += elapsed
	case "db_phase":
		trace.value.DBPhase += elapsed
	case "state_gate_wait":
		trace.value.StateGateWait += elapsed
	case "shared_read_wait":
		trace.value.SharedReadWait += elapsed
	case "class_admission":
		trace.value.ClassAdmission += elapsed
	case "physical_slot_wait":
		trace.value.PhysicalSlotWait += elapsed
	case "prepare_write_lock":
		trace.value.PrepareAndWriteLock += elapsed
	case "write":
		trace.value.Write += elapsed
	case "reply_wait":
		trace.value.ReplyWait += elapsed
	}
}

func MeasureResource(ctx context.Context, stage string) func() {
	start := time.Now()
	return func() { RecordResource(ctx, stage, time.Since(start)) }
}

func ResourcesOf(ctx context.Context) Resources {
	trace, _ := ctx.Value(resourceKey{}).(*resourceTrace)
	if trace == nil {
		return Resources{}
	}
	trace.mu.Lock()
	defer trace.mu.Unlock()
	return trace.value
}
