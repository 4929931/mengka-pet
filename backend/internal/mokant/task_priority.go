package mokant

import (
	"context"
	"time"

	"qq-pet/backend/internal/taskgroups"
)

// Keep two of the existing eight physical slots available for each class.
// This is a concurrent background cap, NOT a shared request-rate clock. It
// neither increases the tested per-connection cap nor queues core behind a
// 100ms interval. Already-sent background requests are never preempted.
const backgroundActionsPerConnection = maxInFlightActions - 2
const coreActionsPerConnection = maxInFlightActions - 2

func taskAdmission(ctx context.Context, done <-chan struct{}, background, core chan struct{}) (func(), error) {
	slots := background
	if taskgroups.GroupOf(ctx) == taskgroups.Core {
		slots = core
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-done:
		return nil, ErrNotConnected
	case slots <- struct{}{}:
		if err := actionReady(ctx, done); err != nil {
			<-slots
			return nil, err
		}
		return func() { <-slots }, nil
	}
}

func actionLaneLoad(ctx context.Context, physical, background, core chan struct{}) int {
	load := len(physical)
	class := background
	if taskgroups.GroupOf(ctx) == taskgroups.Core {
		class = core
	}
	if len(class) >= cap(class) {
		load += 1000
	}
	return load
}

func (c *Client) reportActionTiming(ctx context.Context, action string, pool int, queued, admitted, slot, writing, written time.Time, err error) {
	end := time.Now()
	admissionEnd := admitted
	if admissionEnd.IsZero() {
		admissionEnd = end
	}
	taskgroups.RecordResource(ctx, "class_admission", admissionEnd.Sub(queued))
	if !admitted.IsZero() {
		slotEnd := slot
		if slotEnd.IsZero() {
			slotEnd = end
		}
		taskgroups.RecordResource(ctx, "physical_slot_wait", slotEnd.Sub(admitted))
	}
	if !writing.IsZero() && !slot.IsZero() {
		taskgroups.RecordResource(ctx, "prepare_write_lock", writing.Sub(slot))
	}
	if !writing.IsZero() {
		writeEnd := written
		if writeEnd.IsZero() {
			writeEnd = end
		}
		taskgroups.RecordResource(ctx, "write", writeEnd.Sub(writing))
	}
	if !written.IsZero() {
		taskgroups.RecordResource(ctx, "reply_wait", end.Sub(written))
	}
	round, ok := taskgroups.RoundOf(ctx)
	if !ok || taskgroups.GroupOf(ctx) != taskgroups.Core {
		return
	}
	slotEnd := slot
	if slotEnd.IsZero() {
		slotEnd = end
	}
	if end.Sub(queued) < time.Second && round.StartedAt.Sub(round.DueAt) < time.Second {
		return
	}
	fields := []any{"binding_id", round.BindingID, "kind", round.Kind, "action", action, "pool_index", pool,
		"due_to_callback_ms", max(round.StartedAt.Sub(round.DueAt), 0).Milliseconds(),
		"class_and_slot_wait_ms", max(slotEnd.Sub(queued), 0).Milliseconds(), "slot_acquired", !slot.IsZero(),
		"action_total_ms", end.Sub(queued).Milliseconds(), "success", err == nil}
	fields = append(fields, "class_admission_ms", max(admissionEnd.Sub(queued), 0).Milliseconds())
	if !admitted.IsZero() {
		fields = append(fields, "physical_slot_wait_ms", max(slotEnd.Sub(admitted), 0).Milliseconds())
	}
	if !writing.IsZero() && !slot.IsZero() {
		fields = append(fields, "prepare_and_write_lock_ms", max(writing.Sub(slot), 0).Milliseconds())
	}
	if !written.IsZero() {
		fields = append(fields, "write_ms", max(written.Sub(writing), 0).Milliseconds(),
			"after_write_to_result_ms", max(end.Sub(written), 0).Milliseconds())
	}
	// Reply duration includes read-pump scheduling and network transit, not
	// independently measured game-server execution time.
	c.log.Warn("core request latency sample", fields...)
}
