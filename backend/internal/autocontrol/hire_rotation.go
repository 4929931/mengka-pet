package autocontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"qq-pet/backend/internal/mokant"
)

type hireProbeDecision uint8

const (
	hireNotConfirmedIdle hireProbeDecision = iota
	hireLowVitals
	hireAvailable
	hireProbeFailed
)

type workHireDecision struct {
	source                         string
	candidates, checked, cacheHits int
	notIdle, lowVitals, failed     int
	gameRejected                   int
	selection, start               string
	errorMessage                   string
	bonus                          uint64
	bonuses                        map[string]uint64
}

func (s *Scheduler) selectWorkHire(ctx context.Context, bindingID, selfID int64, qq, petID string, whitelist []string) ([]mokant.HireTarget, *workHireDecision) {
	mode, raw := "random", ""
	if len(whitelist) > 0 {
		encoded, _ := json.Marshal(hirePolicy{Version: 1, Mode: "pool", Allow: normalizeWhitelist(whitelist), Deny: []string{}})
		mode, raw = "specified", string(encoded)
	}
	return selectPolicyHire(ctx, s.db, s.client, bindingID, selfID, petID, mode, raw)
}

func (s *Scheduler) logWorkHire(bindingID int64, d *workHireDecision) {
	if d == nil {
		return
	}
	if d.start == "started_solo" {
		message := "雇佣列表中暂无符合条件的可用好友，本次普通打工"
		if d.failed > 0 {
			message = "雇佣列表查询失败或字段不完整，本次普通打工"
		}
		if d.gameRejected > 0 {
			message = "雇佣候选均被游戏明确拒绝，本次普通打工"
		}
		if d.errorMessage != "" {
			message += "：" + d.errorMessage
		}
		s.record(bindingID, "hire_check", "work", "", false, message, fmt.Sprintf("selection=%s candidates=%d checked=%d busy=%d unknown=%d error=%s", d.selection, d.candidates, d.checked, d.notIdle, d.failed, d.errorMessage))
	}
	if s.log == nil {
		return
	}
	s.log.Info("work hire decision", "binding_id", bindingID, "source", d.source,
		"candidates", d.candidates, "checked", d.checked, "cache_hits", d.cacheHits,
		"not_confirmed_idle", d.notIdle, "low_vitals", d.lowVitals, "probe_failed", d.failed,
		"selection", d.selection, "selected_bonus", d.bonus, "query_error", d.errorMessage, "confirmed_hire_rejections", d.gameRejected, "work_start", d.start)
}

func (d *workHireDecision) observeStart(err error) {
	switch {
	case err == nil:
		d.start = "reply_ok_not_committed"
	case errors.Is(err, mokant.ErrActionNotSent):
		d.start = "not_sent"
	case isExpectedBusinessError(err, activityRestrictionCode):
		d.start = "restricted"
	case isConfirmedStartRejection(err):
		d.start = "game_rejected"
	default:
		d.start = "result_unknown"
	}
}
