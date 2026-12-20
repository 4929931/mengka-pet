package autopk

import (
	"context"
	"time"

	"qq-pet/backend/internal/taskgroups"
)

func (s *Scheduler) UseTaskGroups(engine *taskgroups.Engine) { s.groups = engine }

func (s *Scheduler) startGroupedBinding(id int64, qq string) {
	s.mu.Lock()
	if s.ctx == nil || s.workers[id] != nil {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	item := &worker{cancel: cancel}
	s.workers[id] = item
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		<-ctx.Done()
		s.mu.Lock()
		if s.workers[id] == item {
			delete(s.workers, id)
		}
		s.mu.Unlock()
	}()
	for _, job := range []taskgroups.Job{
		{Key: taskgroups.Key{BindingID: id, Kind: "pk/battle"}, Group: taskgroups.Daily,
			Initial:  time.Duration((uint64(id)*2654435761)%60) * time.Second,
			Interval: s.interval, Timeout: 90 * time.Second,
			Run: func(ctx context.Context) taskgroups.Result {
				if wait, paused := s.nightPauseDelay(ctx, id); paused {
					return taskgroups.Result{After: wait}
				}
				item.runMu.Lock()
				keepRunning := s.runBindingWorker(ctx, id, qq, item)
				item.runMu.Unlock()
				if !keepRunning {
					cancel()
				}
				return taskgroups.Result{}
			}},
		{Key: taskgroups.Key{BindingID: id, Kind: "pk/hire_recall"}, Group: taskgroups.Core,
			Interval: time.Duration(hireRecallDefaultSec) * time.Second, Timeout: 30 * time.Second,
			AccountSerial: false,
			Run: func(ctx context.Context) taskgroups.Result {
				if wait, paused := s.nightPauseDelay(ctx, id); paused {
					return taskgroups.Result{After: wait}
				}
				state := item.hireState
				if state == nil {
					s.mu.Lock()
					if item.hireState == nil {
						item.hireState = newHireRecallState()
					}
					state = item.hireState
					s.mu.Unlock()
				}
				return taskgroups.Result{After: s.runHireRecallOnce(ctx, id, qq, state)}
			}},
	} {
		if err := s.groups.Register(ctx, job); err != nil {
			s.log.Error("PK分组任务注册失败", "binding_id", id, "kind", job.Kind, "error", err)
			cancel()
			return
		}
	}
}
