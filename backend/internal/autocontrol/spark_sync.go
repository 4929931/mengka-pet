package autocontrol

import (
	"context"
	"fmt"

	"qq-pet/backend/internal/timeutil"
)

// Refresh relationship flags once daily without changing fixed-library membership.
// Only a completely fetched rank list may update flags; absent friends are retained.
func (s *Scheduler) syncTouchFriendSparks(ctx context.Context, bindingID, selfID int64) error {
	var initialized int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pet_friend_library_states WHERE qq_binding_id=?`, bindingID).Scan(&initialized); err != nil {
		return err
	}
	if initialized == 0 {
		return nil
	}
	day := timeutil.Current().Format("2006-01-02")
	var done int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pet_protocol_receipts WHERE qq_binding_id=? AND task='spark_sync' AND resource_id=? AND status='confirmed'`, bindingID, day).Scan(&done); err != nil {
		return err
	}
	if done != 0 {
		return nil
	}
	items, err := s.client.ListPetLevelFriends(ctx, selfID)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	count := 0
	for _, item := range items {
		r, err := tx.ExecContext(ctx, `UPDATE pet_friend_library_entries SET has_spark=? WHERE qq_binding_id=? AND friend_qq=? AND pet_id=?`, item.HasSpark, bindingID, item.QQ, item.PetID)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n > 0 && item.HasSpark {
			count++
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO pet_protocol_receipts(qq_binding_id,task,resource_id,status,created_at) VALUES(?,'spark_sync',?,'confirmed',?) ON CONFLICT(qq_binding_id,task,resource_id) DO UPDATE SET status='confirmed'`, bindingID, day, timeutil.Now()); err != nil {
		return err
	}
	// Clear the old empty-round marker. Per-friend receipts still prevent repeats.
	if _, err = tx.ExecContext(ctx, `UPDATE pet_auto_control_configs SET auto_touch_friend_last_run_at=NULL WHERE qq_binding_id=?`, bindingID); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.record(bindingID, "touch_friend", "", "", true, fmt.Sprintf("火花关系同步完成：固定好友库确认 %d 位火花好友", count), "")
	return nil
}
