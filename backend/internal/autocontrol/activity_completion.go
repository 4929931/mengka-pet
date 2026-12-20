package autocontrol

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/taskgroups"
	"qq-pet/backend/internal/timeutil"
)

type configStore interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

type activitySettlementClient interface {
	GetPetStatus(context.Context, int64, string) (json.RawMessage, error)
	SettlePetActivity(context.Context, int64, string, string) (json.RawMessage, error)
}

var (
	errActivityStillRunning = errors.New("活动尚未结束，等待下一轮检查")
	errSettlementPending    = errors.New("活动结算尚未确认，保留任务等待对账")
	errStaleActivity        = errors.New("当前跟踪活动已变更，跳过旧活动操作")
)

type settlementStatus struct {
	SelfID      int64  `json:"self_id"`
	PetID       string `json:"pet_id"`
	Activity    string `json:"activity"`
	StoryID     string `json:"story_id"`
	LeftSeconds *int64 `json:"left_seconds"`
	StartTime   int64  `json:"start_time"`
}

func readSettlementStatus(raw []byte, selfID int64, petID string) (settlementStatus, error) {
	var frame struct {
		Data *settlementStatus `json:"data"`
	}
	if err := json.Unmarshal(raw, &frame); err != nil {
		return settlementStatus{}, err
	}
	if frame.Data == nil || frame.Data.Activity == "" {
		return settlementStatus{}, errors.New("宠物状态缺少明确活动类型，不能确认结算")
	}
	status := *frame.Data
	if status.SelfID != selfID || status.PetID != petID {
		return settlementStatus{}, errors.New("宠物状态的账号或宠物标识不符，不能确认结算")
	}
	if status.LeftSeconds == nil || *status.LeftSeconds < 0 {
		return settlementStatus{}, errors.New("宠物状态缺少有效剩余时间，不能确认结算")
	}
	status.StoryID = strings.TrimSpace(status.StoryID)
	if status.Activity == "idle" {
		if status.StoryID != "" || *status.LeftSeconds != 0 {
			return settlementStatus{}, errors.New("空闲状态仍带任务标识，等待状态同步")
		}
	} else if status.StoryID == "" {
		return settlementStatus{}, errors.New("外出状态缺少任务标识，不能确认结算")
	}
	return status, nil
}

func currentSettlementStatus(ctx context.Context, client activitySettlementClient, selfID int64, petID string) (settlementStatus, error) {
	raw, err := client.GetPetStatus(ctx, selfID, petID)
	if err == nil {
		return readSettlementStatus(raw, selfID, petID)
	}
	reader, ok := client.(interface {
		GetPetActivityStatus(context.Context, int64, string) (json.RawMessage, error)
	})
	if !ok || !errors.Is(err, mokant.ErrPetActionRemoved) {
		return settlementStatus{}, err
	}
	raw, err = reader.GetPetActivityStatus(ctx, selfID, petID)
	if err != nil {
		return settlementStatus{}, err
	}
	var frame struct {
		Data struct {
			SelfID int64 `json:"self_id"`
		} `json:"data"`
	}
	var current struct {
		StoryID   *string `json:"story_id"`
		Remaining *int64  `json:"remaining_seconds"`
		Finished  *bool   `json:"finished"`
		StartedAt int64   `json:"started_at"`
	}
	if json.Unmarshal(raw, &frame) != nil || frame.Data.SelfID != selfID ||
		json.Unmarshal(mokant.PetOperationResponse(raw, "activity.status"), &current) != nil ||
		current.StoryID == nil || current.Remaining == nil || *current.Remaining < 0 {
		return settlementStatus{}, errors.New("活动状态缺少任务标识或剩余时间，无法确认结算")
	}
	status := settlementStatus{StoryID: strings.TrimSpace(*current.StoryID), LeftSeconds: current.Remaining, StartTime: current.StartedAt}
	if snapshot, valid := mokant.ReadPetActivitySnapshot(raw); valid && snapshot.Idle() {
		status.Activity, status.StoryID = "idle", ""
		return status, nil
	}
	switch {
	case status.StoryID == "" && *status.LeftSeconds == 0:
		status.Activity = "idle"
	case status.StoryID == "" || current.Finished == nil:
		return settlementStatus{}, errors.New("缺少明确的活动完成状态，无法确认结算")
	default:
		status.Activity = "active"
		if !*current.Finished && *status.LeftSeconds == 0 {
			*status.LeftSeconds = 1
		}
	}
	return status, nil
}

// settleTrackedActivity always reconciles before retrying a possibly executed
// settlement. No database transaction is held during framework requests.
func (s *Scheduler) settleTrackedActivity(ctx context.Context, client activitySettlementClient, bindingID, selfID int64, petID string, state State, nominal int64) error {
	if scoped, ok := client.(interface {
		WithPetStateFlow(context.Context, int64, func(context.Context) error) error
	}); ok {
		return scoped.WithPetStateFlow(ctx, selfID, func(flow context.Context) error {
			return s.settleTrackedActivityFlow(flow, client, bindingID, selfID, petID, state, nominal)
		})
	}
	return s.settleTrackedActivityFlow(ctx, client, bindingID, selfID, petID, state, nominal)
}

func (s *Scheduler) settleTrackedActivityFlow(ctx context.Context, client activitySettlementClient, bindingID, selfID int64, petID string, state State, nominal int64) error {
	status, err := currentSettlementStatus(ctx, client, selfID, petID)
	if err != nil {
		return err
	}
	if status.Activity == "idle" || status.StoryID != state.CurrentStoryID {
		// The previous story has already ended, possibly after a lost response.
		return s.completeActivity(ctx, bindingID, state.CurrentStoryID, state.CurrentPlanID, state.CurrentActivity, state.CurrentOption, nominal)
	}
	if status.StartTime > 0 {
		_, err = s.db.ExecContext(ctx, `UPDATE pet_auto_control_states SET activity_started_at = ?
			WHERE qq_binding_id = ? AND current_story_id = ? AND activity_started_at = ''`,
			time.Unix(status.StartTime, 0).In(timeutil.Beijing).Format(time.RFC3339), bindingID, state.CurrentStoryID)
		if err != nil {
			return err
		}
	}
	if *status.LeftSeconds > 0 {
		return errActivityStillRunning
	}
	result, err := s.db.ExecContext(ctx, `UPDATE pet_auto_control_states
		SET settlement_pending = 1, last_action = 'settle', message = '活动已到期，正在确认结算', updated_at = ?
		WHERE qq_binding_id = ? AND current_story_id = ?`, timeutil.Now(), bindingID, state.CurrentStoryID)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return errStaleActivity
	}
	guarded := mokant.WithActionGuard(ctx, bindingID, func(check context.Context) bool {
		return s.featureEnabled(check, bindingID, mainActivity)
	})
	if _, err := client.SettlePetActivity(guarded, selfID, petID, state.CurrentStoryID); err != nil {
		return fmt.Errorf("活动结算失败，等待下一轮先对账: %w", err)
	}
	status, err = currentSettlementStatus(ctx, client, selfID, petID)
	if err != nil {
		return err
	}
	if status.StoryID == state.CurrentStoryID {
		return errSettlementPending
	}
	return s.completeActivity(ctx, bindingID, state.CurrentStoryID, state.CurrentPlanID, state.CurrentActivity, state.CurrentOption, nominal)
}

// completeActivity commits the ledger, progress, counters, log and tracking
// state together. A repeated completion for the same story is a no-op.
func (s *Scheduler) completeActivity(ctx context.Context, bindingID int64, storyID, itemID, activity, option string, nominal int64) error {
	defer taskgroups.MeasureResource(ctx, "db_phase")()
	if !validActivities[activity] || strings.TrimSpace(storyID) == "" {
		return errors.New("完成活动的类型或任务标识无效")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var completed int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pet_auto_control_completions WHERE qq_binding_id = ? AND story_id = ?`, bindingID, storyID).Scan(&completed); err != nil {
		return err
	}
	if completed != 0 {
		return nil
	}
	var currentStory, startedAt string
	if err := tx.QueryRowContext(ctx, `SELECT current_story_id, activity_started_at FROM pet_auto_control_states WHERE qq_binding_id = ?`, bindingID).Scan(&currentStory, &startedAt); err != nil {
		return err
	}
	if currentStory != storyID {
		return errStaleActivity
	}
	duration := durationFromActivityStart(startedAt, nominal, timeutil.Current())
	config, err := LoadConfig(ctx, tx, bindingID)
	if err != nil {
		return err
	}
	if completePlanItem(config.Plan, itemID, duration) {
		if err := savePlanProgress(ctx, tx, bindingID, config.Plan); err != nil {
			return err
		}
	}
	confirmedAt := timeutil.Current()
	now := confirmedAt.Format(time.RFC3339)
	rhythm, err := LoadRhythm(ctx, tx, bindingID)
	if err != nil {
		return err
	}
	cooldown := time.Duration(rhythm.TaskIntervalSeconds) * time.Second
	if rhythm.TaskIntervalSeconds == 0 {
		cooldown = randomActivityCooldown()
	}
	if activity == "adventure" {
		cooldown = time.Duration(rhythm.AdventureIntervalSeconds) * time.Second
	}
	nextActivityStart := confirmedAt.Add(cooldown)
	result, err := tx.ExecContext(ctx, "UPDATE pet_auto_control_configs SET "+activity+"_remaining = MAX("+activity+"_remaining - 1, 0), "+activity+"_executed = "+activity+"_executed + 1, "+activity+"_duration_executed = "+activity+"_duration_executed + ?, updated_at = ? WHERE qq_binding_id = ?", duration, now, bindingID)
	if err != nil {
		return err
	}
	if affected, err := result.RowsAffected(); err != nil {
		return err
	} else if affected != 1 {
		return errors.New("活动配置不存在，完成记账已取消")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO pet_auto_control_completions
		(qq_binding_id, story_id, activity, duration_seconds, completed_at) VALUES (?, ?, ?, ?, ?)`, bindingID, storyID, activity, duration, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO pet_auto_control_logs
		(qq_binding_id, action, activity, option_name, success, message, details, created_at)
		VALUES (?, 'complete', ?, ?, 1, '活动已完成', '', ?)`, bindingID, activity, option, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE pet_auto_control_states SET running = 0,
		current_activity = '', current_option = '', current_story_id = '', current_plan_item_id = '',
		current_duration_seconds = 0, activity_started_at = '', settlement_pending = 0,
		settlement_ready_story_id = '', settlement_ready_ns = 0,
		next_activity_start_ns = ?,
		message = '活动已完成', last_action = 'complete', last_error = '', last_run_at = ?, updated_at = ?
		WHERE qq_binding_id = ? AND current_story_id = ?`, nextActivityStart.UnixNano(), now, now, bindingID, storyID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if activity == "work" && config.welfareEnabled && s.groups != nil {
		// 在写入结算记录后唤醒福利任务，普通定时轮询负责重启恢复。
		time.AfterFunc(workAdDelay, func() {
			s.groups.Notify(taskgroups.Key{BindingID: bindingID, Kind: "auto/welfare"})
		})
	}
	return nil
}

func durationFromActivityStart(startedAt string, nominal int64, now time.Time) int64 {
	nominal = max(nominal, 0)
	start, err := time.Parse(time.RFC3339, startedAt)
	if err != nil {
		return nominal
	}
	elapsed := int64(now.Sub(start).Seconds())
	if elapsed <= 0 {
		return nominal
	}
	if nominal > 0 {
		if elapsed > nominal+activityDurationToleranceSeconds {
			return nominal
		}
		return elapsed
	}
	if elapsed <= activityAbsoluteMaxSeconds {
		return elapsed
	}
	return nominal
}
