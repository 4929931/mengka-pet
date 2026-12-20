package autocontrol

import (
	"context"
	"errors"
	"time"

	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/timeutil"
)

// Keep failures visible without filling the history on every background tick.
func (s *Scheduler) recordTaskFailure(bindingID int64, action, target, name string, err error) {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, mokant.ErrActionNotSent) {
		return
	}
	var count int
	if e := s.db.QueryRow(`SELECT COUNT(*) FROM pet_auto_control_logs WHERE qq_binding_id=? AND action=? AND option_name=? AND success=0 AND details=? AND created_at>=?`,
		bindingID, action, target, err.Error(), timeutil.Current().Add(-5*time.Minute).Format(time.RFC3339)).Scan(&count); e == nil && count > 0 {
		return
	}
	s.record(bindingID, action, "", target, false, welfareReadFailure(name, err).message, err.Error())
}
