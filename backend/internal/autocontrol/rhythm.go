package autocontrol

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/taskgroups"
	"qq-pet/backend/internal/timeutil"
)

type Rhythm struct {
	QuietEnabled             bool   `json:"quiet_enabled"`
	QuietStart               string `json:"quiet_start"`
	QuietEnd                 string `json:"quiet_end"`
	TaskIntervalSeconds      int    `json:"task_interval_seconds"`
	AdventureIntervalSeconds int    `json:"adventure_interval_seconds"`
	SettlementWaitSeconds    int    `json:"settlement_wait_seconds"`
	DetectionIntervalSeconds int    `json:"detection_interval_seconds"`
}

func (r Rhythm) Validate() error {
	if r.AdventureIntervalSeconds != 0 && (r.AdventureIntervalSeconds < 5 || r.AdventureIntervalSeconds > 30) {
		return errors.New("冒险间隔须为 5–30 秒")
	}
	for _, clock := range []string{r.QuietStart, r.QuietEnd} {
		parsed, err := time.Parse("15:04", clock)
		if err != nil || parsed.Format("15:04") != clock {
			return errors.New("暂停时间须填写为 HH:MM")
		}
	}
	if r.QuietEnabled && r.QuietStart == r.QuietEnd {
		return errors.New("暂停开始和结束时间须不同")
	}
	if r.TaskIntervalSeconds < 0 || r.TaskIntervalSeconds > 600 || r.SettlementWaitSeconds < 0 || r.SettlementWaitSeconds > 300 ||
		r.DetectionIntervalSeconds < 5 || r.DetectionIntervalSeconds > 300 {
		return errors.New("任务间隔须为 0–600 秒，结算等待须为 0–300 秒，检测间隔须为 5–300 秒")
	}
	return nil
}

func (r Rhythm) QuietAt(now time.Time) bool {
	if !r.QuietEnabled {
		return false
	}
	clock := now.In(timeutil.Beijing).Format("15:04")
	if r.QuietStart > r.QuietEnd {
		return clock >= r.QuietStart || clock < r.QuietEnd
	}
	return clock >= r.QuietStart && clock < r.QuietEnd
}

func LoadRhythm(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id int64) (Rhythm, error) {
	r := Rhythm{QuietStart: "23:00", QuietEnd: "07:00", AdventureIntervalSeconds: 15, DetectionIntervalSeconds: int(bindingTickInterval / time.Second)}
	err := db.QueryRowContext(ctx, `SELECT quiet_enabled, quiet_start, quiet_end, task_interval_seconds,
		settlement_wait_seconds, detection_interval_seconds, adventure_interval_seconds FROM pet_auto_control_rhythm WHERE qq_binding_id=?`, id).
		Scan(&r.QuietEnabled, &r.QuietStart, &r.QuietEnd, &r.TaskIntervalSeconds, &r.SettlementWaitSeconds, &r.DetectionIntervalSeconds, &r.AdventureIntervalSeconds)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return r, err
}

func SaveRhythm(ctx context.Context, db database.Store, id int64, r Rhythm) error {
	if err := r.Validate(); err != nil {
		return err
	}
	if r.AdventureIntervalSeconds == 0 {
		r.AdventureIntervalSeconds = 15
	}
	_, err := db.ExecContext(ctx, `INSERT INTO pet_auto_control_rhythm
		(qq_binding_id, quiet_enabled, quiet_start, quiet_end, task_interval_seconds, settlement_wait_seconds, detection_interval_seconds, adventure_interval_seconds)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(qq_binding_id) DO UPDATE SET quiet_enabled=excluded.quiet_enabled, quiet_start=excluded.quiet_start,
			quiet_end=excluded.quiet_end, task_interval_seconds=excluded.task_interval_seconds,
			settlement_wait_seconds=excluded.settlement_wait_seconds, detection_interval_seconds=excluded.detection_interval_seconds,
			adventure_interval_seconds=excluded.adventure_interval_seconds`,
		id, r.QuietEnabled, r.QuietStart, r.QuietEnd, r.TaskIntervalSeconds, r.SettlementWaitSeconds, r.DetectionIntervalSeconds, r.AdventureIntervalSeconds)
	return err
}

func (s *Scheduler) NotifyRhythmChanged(id int64) {
	if s.groups != nil {
		s.groups.Notify(taskgroups.Key{BindingID: id, Kind: "auto/activity"})
	}
}

func (s *Scheduler) quietNow(ctx context.Context, id int64) bool {
	rhythm, err := LoadRhythm(ctx, s.db, id)
	return err != nil || rhythm.QuietAt(timeutil.Current())
}

func (s *Scheduler) settlementWait(ctx context.Context, id int64, story string, now time.Time, seconds int) (time.Duration, error) {
	if seconds == 0 {
		return 0, nil
	}
	var observed int64
	err := s.db.QueryRowContext(ctx, `SELECT settlement_ready_ns FROM pet_auto_control_states
		WHERE qq_binding_id=? AND current_story_id=? AND settlement_ready_story_id=?`, id, story, story).Scan(&observed)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = s.db.ExecContext(ctx, `UPDATE pet_auto_control_states SET settlement_ready_story_id=?, settlement_ready_ns=?
			WHERE qq_binding_id=? AND current_story_id=? AND settlement_ready_story_id<>?`, story, now.UnixNano(), id, story, story)
		if err != nil {
			return 0, err
		}
		err = s.db.QueryRowContext(ctx, `SELECT settlement_ready_ns FROM pet_auto_control_states
			WHERE qq_binding_id=? AND current_story_id=? AND settlement_ready_story_id=?`, id, story, story).Scan(&observed)
	}
	if err != nil {
		return 0, err
	}
	return max(0, time.Unix(0, observed).Add(time.Duration(seconds)*time.Second).Sub(now)), nil
}
