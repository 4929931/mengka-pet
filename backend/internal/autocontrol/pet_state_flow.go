package autocontrol

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"qq-pet/backend/internal/mokant"
)

type occupiedPetState struct{ status activityStatus }

func (e *occupiedPetState) Error() string { return errActivityStillRunning.Error() }
func (e *occupiedPetState) Unwrap() error { return errActivityStillRunning }

// Options and hire candidates are prepared before this helper. It serializes
// only the final fresh verification, mutation and local tracking commit.
func (s *Scheduler) acquireIdlePetFlow(ctx context.Context, selfID int64, petID string) (context.Context, func(), error) {
	flow, release, err := s.client.AcquirePetStateFlow(ctx, selfID)
	if err != nil {
		return ctx, nil, err
	}
	data, err := s.client.GetPetActivityStatus(flow, selfID, petID)
	if err != nil {
		release()
		return ctx, nil, err
	}
	var envelope struct {
		Data *struct {
			Response  map[string]json.RawMessage `json:"response"`
			StateCode *int64                     `json:"state_code"`
			Remaining *int64                     `json:"remaining_seconds"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &envelope) != nil || envelope.Data == nil ||
		(envelope.Data.Response == nil && (envelope.Data.StateCode == nil || envelope.Data.Remaining == nil)) {
		release()
		return ctx, nil, errors.New("缺少明确活动状态，不能确认可以启动")
	}
	status, valid := parseActivityStatus(data)
	if !valid {
		release()
		return ctx, nil, errors.New("活动状态格式无效")
	}
	if current := mokant.PetOperationResponse(data, "activity.status"); current != nil {
		normalized, valid := mokant.ReadPetActivitySnapshot(data)
		if !valid {
			release()
			return ctx, nil, errors.New("活动状态缺少任务标识、状态码或剩余时间，不能确认可以启动")
		}
		if normalized.Idle() {
			return flow, release, nil
		}
		release()
		return ctx, nil, &occupiedPetState{status: status}
	}
	if activityInProgress(data, struct {
		StoryID          string `json:"story_id"`
		RemainingSeconds int64  `json:"remaining_seconds"`
	}{StoryID: strings.TrimSpace(status.StoryID), RemainingSeconds: status.RemainingSeconds}) && !status.ExternalEnded {
		release()
		return ctx, nil, &occupiedPetState{status: status}
	}
	return flow, release, nil
}
