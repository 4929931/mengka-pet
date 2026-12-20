package autopk

import (
	"context"
	"time"

	"qq-pet/backend/internal/timeutil"
)

 
func (s *Scheduler) ManualRetryStatus(bindingID int64) *ManualRetryStatus {
	s.retryMu.Lock()
	defer s.retryMu.Unlock()
	cur := s.manualRetries[bindingID]
	if cur == nil {
		return nil
	}
	copy := *cur
	return &copy
}

func (s *Scheduler) setManualRetryStatus(bindingID int64, mutate func(*ManualRetryStatus)) {
	s.retryMu.Lock()
	defer s.retryMu.Unlock()
	if s.manualRetries == nil {
		s.manualRetries = make(map[int64]*ManualRetryStatus)
	}
	st := s.manualRetries[bindingID]
	if st == nil {
		st = &ManualRetryStatus{}
		s.manualRetries[bindingID] = st
	}
	mutate(st)
}

 
 
 
func (s *Scheduler) Retry(bindingID int64, qq string) (ManualRetryStatus, error) {
	now := timeutil.Now()
	s.retryMu.Lock()
	if s.manualRetries == nil {
		s.manualRetries = make(map[int64]*ManualRetryStatus)
	}
	if cur := s.manualRetries[bindingID]; cur != nil && cur.Running {
		copy := *cur
		s.retryMu.Unlock()
		return copy, ErrManualRetryBusy
	}
	status := &ManualRetryStatus{Running: true, Message: "正在检查好友并重试 PK", StartedAt: now}
	s.manualRetries[bindingID] = status
	snapshot := *status
	s.retryMu.Unlock()

	go s.runManualRetry(bindingID, qq)
	return snapshot, nil
}

func (s *Scheduler) runManualRetry(bindingID int64, qq string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	s.mu.Lock()
	w := s.workers[bindingID]
	s.mu.Unlock()
	if w == nil {
		w = &worker{manualBypass: true}
	}

	w.runMu.Lock()
	w.manualBypass = true
	w.rounds = 0
	w.runMu.Unlock()

	started := false
	timedOut := false
	for {
		if ctx.Err() != nil {
			timedOut = true
			break
		}
		w.runMu.Lock()
		s.runBindingWorker(ctx, bindingID, qq, w)
		hasInflight := w.inflight != nil
		w.runMu.Unlock()
		if hasInflight {
			started = true
			if s.wait(ctx, 5*time.Second) != nil {
				timedOut = true
				break
			}
			continue
		}
		 
		break
	}

	w.runMu.Lock()
	w.manualBypass = false
	w.runMu.Unlock()

	state, stateErr := LoadState(context.Background(), s.db, bindingID)
	message := "本轮手动重试已结束"
	lastError := ""
	if stateErr == nil {
		if txt := state.Message; txt != "" {
			message = txt
		}
		lastError = state.LastError
	}
	if timedOut {
		message = "手动重试等待超时，对战可能仍在进行中"
		if ctx.Err() != nil {
			lastError = ctx.Err().Error()
		}
	} else if started {
		message = "手动重试已发起并完成一轮 PK"
	}
	s.setManualRetryStatus(bindingID, func(st *ManualRetryStatus) {
		st.Running = false
		st.Message = message
		st.LastError = lastError
		st.FinishedAt = timeutil.Now()
	})
}
