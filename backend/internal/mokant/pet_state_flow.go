package mokant

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"qq-pet/backend/internal/taskgroups"
)

type petFlowKey struct{}
type petFlowMarker struct {
	owner  *Client
	self   int64
	active atomic.Bool
}
type petFlowGate struct {
	token      chan struct{}
	references int
}

func (c *Client) inPetStateFlow(ctx context.Context, selfID int64) bool {
	lease, _ := ctx.Value(petFlowKey{}).(*petFlowMarker)
	return lease != nil && lease.owner == c && lease.self == selfID && lease.active.Load()
}

// Only synchronous state transitions belong inside this lease. Preparation,
// encouragement, care and item loops stay outside it.
func (c *Client) AcquirePetStateFlow(ctx context.Context, selfID int64) (context.Context, func(), error) {
	if err := ctx.Err(); err != nil {
		return ctx, nil, err
	}
	if c.manager != nil {
		if lease, _ := ctx.Value(petFlowKey{}).(*petFlowMarker); lease != nil && lease.self == selfID && lease.active.Load() {
			return lease.owner.AcquirePetStateFlow(ctx, selfID)
		}
		route, err := c.manager.ClientForQQ(ctx, selfID)
		if err != nil {
			return ctx, nil, ErrNotConnected
		}
		return route.AcquirePetStateFlow(ctx, selfID)
	}
	if c.inPetStateFlow(ctx, selfID) {
		return ctx, func() {}, nil
	}
	c.petFlowMu.Lock()
	if c.petFlowGates == nil {
		c.petFlowGates = make(map[int64]*petFlowGate)
	}
	gate := c.petFlowGates[selfID]
	if gate == nil {
		gate = &petFlowGate{token: make(chan struct{}, 1)}
		c.petFlowGates[selfID] = gate
	}
	gate.references++
	c.petFlowMu.Unlock()
	drop := func() {
		c.petFlowMu.Lock()
		gate.references--
		if gate.references == 0 && c.petFlowGates[selfID] == gate {
			delete(c.petFlowGates, selfID)
		}
		c.petFlowMu.Unlock()
	}
	started := time.Now()
	select {
	case <-ctx.Done():
		drop()
		return ctx, nil, ctx.Err()
	case gate.token <- struct{}{}:
	}
	taskgroups.RecordResource(ctx, "state_gate_wait", time.Since(started))
	if err := ctx.Err(); err != nil {
		<-gate.token
		drop()
		return ctx, nil, err
	}
	lease := &petFlowMarker{owner: c, self: selfID}
	lease.active.Store(true)
	var once sync.Once
	release := func() { once.Do(func() { lease.active.Store(false); <-gate.token; drop() }) }
	return context.WithValue(ctx, petFlowKey{}, lease), release, nil
}

func (c *Client) WithPetStateFlow(ctx context.Context, selfID int64, run func(context.Context) error) error {
	scoped, release, err := c.AcquirePetStateFlow(ctx, selfID)
	if err != nil {
		return err
	}
	defer release()
	return run(scoped)
}
