package mokant

import (
	"context"
	"time"
)

// DefaultActionTimeout also bounds requests made with a worker's long-lived context.
const DefaultActionTimeout = 30 * time.Second

type actionTimeoutKey struct{}

// WithActionTimeout gives a known long-running action an explicit budget.
// It never extends an earlier deadline already imposed by the caller.
func WithActionTimeout(ctx context.Context, timeout time.Duration) context.Context {
	return context.WithValue(ctx, actionTimeoutKey{}, timeout)
}

func actionContext(ctx context.Context) (context.Context, context.CancelFunc) {
	timeout := DefaultActionTimeout
	if override, ok := ctx.Value(actionTimeoutKey{}).(time.Duration); ok && override > 0 {
		timeout = override
	}
	return context.WithTimeout(ctx, timeout)
}

func actionReady(ctx context.Context, connDone <-chan struct{}) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-connDone:
		return ErrNotConnected
	default:
		return nil
	}
}

func actionWriteDeadline(ctx context.Context) time.Time {
	deadline := time.Now().Add(5 * time.Second)
	if callerDeadline, ok := ctx.Deadline(); ok && callerDeadline.Before(deadline) {
		return callerDeadline
	}
	return deadline
}
