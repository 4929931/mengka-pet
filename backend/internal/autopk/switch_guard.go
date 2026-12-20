package autopk

import (
	"context"

	"qq-pet/backend/internal/mokant"
)

func (s *Scheduler) pkGuard(ctx context.Context, bindingID int64) context.Context {
	return mokant.WithActionGuard(ctx, bindingID, func(ctx context.Context) bool {
		var enabled bool
		err := s.db.QueryRowContext(ctx, `SELECT enabled=1 AND target_starts>0
			FROM pet_auto_pk_configs WHERE qq_binding_id=?`, bindingID).Scan(&enabled)
		return err == nil && enabled
	})
}

func (s *Scheduler) recallAllowed(ctx context.Context, bindingID int64, atThreshold bool) bool {
	var allowed bool
	err := s.db.QueryRowContext(ctx, `SELECT recall_on_hire=1 OR (recall_on_hire_75=1 AND ?)
		FROM pet_auto_pk_configs WHERE qq_binding_id=?`, atThreshold, bindingID).Scan(&allowed)
	return err == nil && allowed
}

func (s *Scheduler) careAllowed(ctx context.Context, bindingID int64, feed bool) bool {
	var enabled bool
	err := s.db.QueryRowContext(ctx, `SELECT p.enabled=1 AND p.target_starts>0 AND
		(CASE WHEN ? THEN c.auto_feed_enabled ELSE c.auto_bathe_enabled END)=1
		FROM pet_auto_pk_configs p JOIN pet_auto_control_configs c USING (qq_binding_id)
		WHERE qq_binding_id=?`, feed, bindingID).Scan(&enabled)
	return err == nil && enabled
}
