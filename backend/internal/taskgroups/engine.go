// Package taskgroups isolates account timers from bounded background work.
// It has no database or network admission limiter, and never resets progress.
package taskgroups

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"
	"time"
)

type Group uint8

const (
	Core Group = iota
	Interaction
	Daily
	Maintenance
)

type groupKey struct{}
type roundKey struct{}

type Round struct {
	Key
	DueAt     time.Time
	StartedAt time.Time
}

func RoundOf(ctx context.Context) (Round, bool) {
	round, ok := ctx.Value(roundKey{}).(Round)
	return round, ok
}

func GroupOf(ctx context.Context) Group {
	group, ok := ctx.Value(groupKey{}).(Group)
	if !ok {
		return Interaction
	}
	return group
}

type Key struct {
	BindingID int64
	Kind      string
}

type Result struct {
	After time.Duration
	Err   error
}

type Job struct {
	Key
	Group         Group
	Initial       time.Duration
	Interval      time.Duration
	Timeout       time.Duration
	AccountSerial bool // only related core state flows share this account gate
	OnDemand      bool // background job runs only when notified; no periodic timer
	Run           func(context.Context) Result
}

type Sample struct {
	Key
	Group      Group
	DueAt      time.Time
	StartedAt  time.Time
	FinishedAt time.Time
	Panicked   bool
	Stack      string
	Resources  Resources
	Err        error
}

type Options struct {
	InteractionAccounts int
	DailyAccounts       int
	MaintenanceAccounts int
	Observe             func(Sample)
}

type scheduled struct {
	job        Job
	ctx        context.Context
	cancel     context.CancelFunc
	stopParent func() bool
	due        time.Time
	notified   bool
	running    bool // background dispatch owns this flag under Engine.mu
}

type queue []*scheduled

func (q queue) Len() int           { return len(q) }
func (q queue) Less(i, j int) bool { return q[i].due.Before(q[j].due) }
func (q queue) Swap(i, j int)      { q[i], q[j] = q[j], q[i] }
func (q *queue) Push(value any)    { *q = append(*q, value.(*scheduled)) }
func (q *queue) Pop() any {
	old := *q
	last := old[len(old)-1]
	old[len(old)-1] = nil
	*q = old[:len(old)-1]
	return last
}

type lane struct {
	queue queue
	wake  chan struct{}
	limit int
	busy  map[int64]bool
}

type Stats struct {
	Registered [4]int
	Active     [4]int
	Stopped    bool
}

type Engine struct {
	mu          sync.Mutex
	ctx         context.Context
	cancel      context.CancelFunc
	wg          sync.WaitGroup
	stopped     bool
	jobs        map[Key]*scheduled
	lanes       [4]*lane
	active      [4]int
	kindGates   map[Key]chan struct{}
	accountGate map[int64]chan struct{}
	observe     func(Sample)
}

func New(parent context.Context, options Options) *Engine {
	ctx, cancel := context.WithCancel(parent)
	e := &Engine{ctx: ctx, cancel: cancel, jobs: make(map[Key]*scheduled),
		kindGates: make(map[Key]chan struct{}), accountGate: make(map[int64]chan struct{}),
		observe: options.Observe}
	limits := [4]int{0, options.InteractionAccounts, options.DailyAccounts, options.MaintenanceAccounts}
	defaults := [4]int{0, 50, 8, 1}
	for group := Interaction; group <= Maintenance; group++ {
		if limits[group] <= 0 {
			limits[group] = defaults[group]
		}
		e.lanes[group] = &lane{wake: make(chan struct{}, 1), limit: limits[group], busy: make(map[int64]bool)}
		e.wg.Add(1)
		go e.dispatch(group)
	}
	return e
}

func (e *Engine) Register(parent context.Context, job Job) error {
	if job.BindingID < 0 || job.Kind == "" || job.Group > Maintenance ||
		(!job.OnDemand && job.Interval <= 0) || (job.OnDemand && job.Group == Core) ||
		job.Timeout <= 0 || job.Run == nil {
		return errors.New("invalid task-group job")
	}
	e.mu.Lock()
	if e.stopped || e.ctx.Err() != nil || parent.Err() != nil {
		e.mu.Unlock()
		return errors.New("task groups stopped or job cancelled")
	}
	if prior := e.jobs[job.Key]; prior != nil && prior.ctx.Err() == nil {
		e.mu.Unlock()
		return errors.New("account task already registered")
	}
	ctx, cancel := context.WithCancel(e.ctx)
	item := &scheduled{job: job, ctx: ctx, cancel: cancel,
		due: time.Now().Add(max(job.Initial, 0))}
	item.stopParent = context.AfterFunc(parent, cancel)
	e.jobs[job.Key] = item
	if e.kindGates[job.Key] == nil {
		e.kindGates[job.Key] = make(chan struct{}, 1)
	}
	if e.accountGate[job.BindingID] == nil {
		e.accountGate[job.BindingID] = make(chan struct{}, 1)
	}
	context.AfterFunc(ctx, func() { e.retire(item) })
	if job.Group == Core {
		e.wg.Add(1)
		go e.runCore(item)
	} else if !job.OnDemand {
		heap.Push(&e.lanes[job.Group].queue, item)
	}
	e.mu.Unlock()
	e.wake(job.Group)
	return nil
}

func (e *Engine) wake(group Group) {
	if group == Core {
		return
	}
	select {
	case e.lanes[group].wake <- struct{}{}:
	default:
	}
}

func (e *Engine) current(item *scheduled) bool {
	return !e.stopped && item.ctx.Err() == nil && e.jobs[item.job.Key] == item
}

func (e *Engine) retire(item *scheduled) {
	item.stopParent()
	e.mu.Lock()
	if e.jobs[item.job.Key] == item {
		delete(e.jobs, item.job.Key)
	}
	e.mu.Unlock()
	e.wake(item.job.Group)
}

func (e *Engine) CancelBinding(id int64) {
	e.mu.Lock()
	var cancel []context.CancelFunc
	for key, item := range e.jobs {
		if key.BindingID == id {
			delete(e.jobs, key)
			cancel = append(cancel, item.cancel)
		}
	}
	e.mu.Unlock()
	for _, stop := range cancel {
		stop()
	}
}

// Notify wakes a registered background job without creating a duplicate
// callback. An already running job gets one coalesced follow-up.
func (e *Engine) Notify(key Key) bool {
	e.mu.Lock()
	item := e.jobs[key]
	if item == nil || item.job.Group == Core || !e.current(item) {
		e.mu.Unlock()
		return false
	}
	lane := e.lanes[item.job.Group]
	queued := false
	for _, candidate := range lane.queue {
		if candidate == item {
			queued = true
			break
		}
	}
	if queued {
		item.due = time.Now()
		heap.Init(&lane.queue)
	} else if item.job.OnDemand && !item.running {
		item.due = time.Now()
		heap.Push(&lane.queue, item)
	} else {
		item.notified = true
	}
	e.mu.Unlock()
	e.wake(item.job.Group)
	return true
}

func (e *Engine) Stop() {
	e.mu.Lock()
	e.stopped = true
	e.cancel()
	e.mu.Unlock()
	e.wg.Wait()
}

func (e *Engine) Snapshot() Stats {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := Stats{Active: e.active, Stopped: e.stopped}
	for _, item := range e.jobs {
		if item.ctx.Err() == nil {
			out.Registered[item.job.Group]++
		}
	}
	return out
}

func acquire(ctx context.Context, gate chan struct{}) bool {
	select {
	case <-ctx.Done():
		return false
	case gate <- struct{}{}:
		if ctx.Err() != nil {
			<-gate
			return false
		}
		return true
	}
}

func nextDelay(result Result, job Job) time.Duration {
	after := result.After
	if after <= 0 {
		after = job.Interval
	}
	return max(after, time.Millisecond)
}

func waitUntil(ctx context.Context, due time.Time) bool {
	timer := time.NewTimer(max(time.Until(due), 0))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}

func (e *Engine) runCore(item *scheduled) {
	defer e.wg.Done()
	defer item.cancel()
	e.mu.Lock()
	kindGate, accountGate := e.kindGates[item.job.Key], e.accountGate[item.job.BindingID]
	e.mu.Unlock()
	for waitUntil(item.ctx, item.due) {
		if !acquire(item.ctx, kindGate) {
			return
		}
		if item.job.AccountSerial && !acquire(item.ctx, accountGate) {
			<-kindGate
			return
		}
		e.mu.Lock()
		current := e.current(item)
		if current {
			e.active[Core]++
		}
		e.mu.Unlock()
		var result Result
		if current {
			result = e.invoke(item)
			e.mu.Lock()
			e.active[Core]--
			e.mu.Unlock()
		}
		if item.job.AccountSerial {
			<-accountGate
		}
		<-kindGate
		if !current {
			return
		}
		item.due = time.Now().Add(nextDelay(result, item.job))
	}
}

func (e *Engine) invoke(item *scheduled) (result Result) {
	sample := Sample{Key: item.job.Key, Group: item.job.Group, DueAt: item.due, StartedAt: time.Now()}
	parent := context.WithValue(item.ctx, groupKey{}, item.job.Group)
	parent = context.WithValue(parent, resourceKey{}, &resourceTrace{})
	parent = context.WithValue(parent, roundKey{}, Round{Key: item.job.Key, DueAt: item.due, StartedAt: sample.StartedAt})
	ctx, cancel := context.WithTimeout(parent, item.job.Timeout)
	defer cancel()
	defer func() {
		if value := recover(); value != nil {
			sample.Panicked = true
			sample.Stack = string(debug.Stack())
			// Panic values may contain credentials. Expose only their type.
			result.Err = fmt.Errorf("task callback panic (%T)", value)
		}
		if result.Err == nil {
			result.Err = ctx.Err()
		}
		sample.FinishedAt, sample.Err = time.Now(), result.Err
		sample.Resources = ResourcesOf(ctx)
		if e.observe != nil {
			// An external observer must not destroy the task executor.
			func() {
				defer func() { _ = recover() }()
				e.observe(sample)
			}()
		}
	}()
	if ctx.Err() != nil {
		return Result{Err: ctx.Err()}
	}
	return item.job.Run(ctx)
}

func (e *Engine) dispatch(group Group) {
	defer e.wg.Done()
	lane := e.lanes[group]
	for {
		e.mu.Lock()
		if e.stopped || e.ctx.Err() != nil {
			e.mu.Unlock()
			return
		}
		now := time.Now()
		var launch, deferred []*scheduled
		var wakeAt time.Time
		for lane.queue.Len() > 0 && len(lane.busy) < lane.limit {
			item := heap.Pop(&lane.queue).(*scheduled)
			if !e.current(item) {
				continue
			}
			if item.due.After(now) {
				wakeAt = item.due
				heap.Push(&lane.queue, item)
				break
			}
			if lane.busy[item.job.BindingID] {
				deferred = append(deferred, item)
				continue
			}
			lane.busy[item.job.BindingID] = true
			item.running = true
			e.active[group]++
			e.wg.Add(1)
			launch = append(launch, item)
		}
		for _, item := range deferred {
			heap.Push(&lane.queue, item)
		}
		// Due jobs blocked by this account/capacity wait for completion, not
		// a zero-duration timer that spins while another job still owns it.
		if len(lane.busy) >= lane.limit {
			wakeAt = time.Time{}
		} else if lane.queue.Len() > 0 && lane.queue[0].due.After(now) {
			wakeAt = lane.queue[0].due
		}
		e.mu.Unlock()
		for _, item := range launch {
			go e.runBackground(item)
		}
		var timer *time.Timer
		var due <-chan time.Time
		if !wakeAt.IsZero() {
			timer = time.NewTimer(max(time.Until(wakeAt), 0))
			due = timer.C
		}
		select {
		case <-e.ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return
		case <-lane.wake:
		case <-due:
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

func (e *Engine) runBackground(item *scheduled) {
	defer e.wg.Done()
	e.mu.Lock()
	gate := e.kindGates[item.job.Key]
	e.mu.Unlock()
	result := Result{Err: item.ctx.Err()}
	if acquire(item.ctx, gate) {
		result = e.invoke(item)
		<-gate
	}
	e.mu.Lock()
	lane := e.lanes[item.job.Group]
	delete(lane.busy, item.job.BindingID)
	item.running = false
	e.active[item.job.Group]--
	if e.current(item) && (!item.job.OnDemand || item.notified) {
		item.due = time.Now().Add(nextDelay(result, item.job))
		if item.notified {
			item.notified = false
			item.due = time.Now()
		}
		heap.Push(&lane.queue, item)
	}
	e.mu.Unlock()
	e.wake(item.job.Group)
}
