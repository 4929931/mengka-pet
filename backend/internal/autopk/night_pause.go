package autopk

import (
	"context"
	"time"

	"qq-pet/backend/internal/pausegate"
)

 
 
func (s *Scheduler) nightPauseDelay(ctx context.Context, bindingID int64) (time.Duration, bool) {
	wait, paused := pausegate.BindingRemaining(ctx, s.db, bindingID)
	if !paused {
		return 0, false
	}
	if wait > 30*time.Second {
		wait = 30 * time.Second
	}
	if wait < time.Second {
		wait = time.Second
	}
	return wait, true
}
