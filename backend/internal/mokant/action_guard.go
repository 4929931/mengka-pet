package mokant

import (
	"context"
	"errors"
	"sync"
	"time"
)

// ErrActionNotSent means this request did not reach the socket. In particular
// it is not a timeout while awaiting the result of an already-sent mutation.
var ErrActionNotSent = errors.New("自动操作未发送：开关已关闭或无法确认")

type actionGuardKey struct{}

type actionGuard struct {
	bindingID int64
	check     func(context.Context) bool
}

var switchFences [4096]sync.RWMutex

func switchFence(id int64) *sync.RWMutex {
	return &switchFences[uint64(id)%uint64(len(switchFences))]
}

// LockAutomationSwitch linearizes user switch commits with sending. It is
// never held while waiting for a game response.
func LockAutomationSwitch(bindingID int64) func() {
	mu := switchFence(bindingID)
	mu.Lock()
	return mu.Unlock
}

// WithActionGuard opts a specific automated mutation into a final send check.
// Keep the callback local and bounded; no remote operations may run here.
func WithActionGuard(ctx context.Context, bindingID int64, check func(context.Context) bool) context.Context {
	return context.WithValue(ctx, actionGuardKey{}, actionGuard{bindingID, check})
}

func checkActionGuard(ctx context.Context) (release func(), err error) {
	guard, ok := ctx.Value(actionGuardKey{}).(actionGuard)
	if !ok {
		return nil, nil
	}
	mu := switchFence(guard.bindingID)
	if !mu.TryRLock() {
		return nil, ErrActionNotSent
	}
	checkCtx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	defer cancel()
	if !guard.check(checkCtx) || checkCtx.Err() != nil {
		mu.RUnlock()
		return nil, ErrActionNotSent
	}
	return mu.RUnlock, nil
}
