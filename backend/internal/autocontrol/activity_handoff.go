package autocontrol

import (
	"context"
	"math/rand"
	"time"
)

const minActivityCooldown = 5 * time.Second
const maxActivityCooldown = 20 * time.Second

func randomActivityCooldown() time.Duration {
	return minActivityCooldown + time.Duration(rand.Intn(int((maxActivityCooldown-minActivityCooldown)/time.Second)+1))*time.Second
}
func (state State) activityCooldownRemaining(now time.Time) time.Duration {
	if state.nextActivityStartNS == 0 {
		return 0
	}
	return max(0, time.Unix(0, state.nextActivityStartNS).Sub(now))
}
func (s *Scheduler) beginActivityRound(bindingID int64, interval time.Duration) *bindingWorker {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.workers[bindingID]
	if w != nil {
		w.nextInterval = interval
	}
	return w
}
func (s *Scheduler) scheduleActivityCheck(bindingID int64, worker *bindingWorker, delay time.Duration) {
	if worker == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.workers[bindingID] == worker {
		worker.nextInterval = max(time.Millisecond, delay)
	}
}
func (s *Scheduler) scheduleActivityAfterSettlement(ctx context.Context, bindingID int64, worker *bindingWorker) {
	var nextStart int64
	if err := s.db.QueryRowContext(ctx, "SELECT next_activity_start_ns FROM pet_auto_control_states WHERE qq_binding_id = ?", bindingID).Scan(&nextStart); err != nil || nextStart == 0 {
		return
	}
	s.scheduleActivityCheck(bindingID, worker, time.Until(time.Unix(0, nextStart)))
}
