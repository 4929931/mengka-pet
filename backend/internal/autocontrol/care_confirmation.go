package autocontrol

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/timeutil"
)

type pendingCare struct {
	Before float64 `json:"before"`
	Item   string  `json:"item"`
}

func careValue(state mokant.NativeCareState, action string) float64 {
	if action == "feed" {
		return state.Hunger
	}
	return state.Cleanliness
}

func (s *Scheduler) clearPendingCare(ctx context.Context, id int64, action, petID string) error {
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	_, err := s.db.ExecContext(persist, `DELETE FROM pet_protocol_receipts WHERE qq_binding_id=? AND task=? AND resource_id=?`, id, "care_pending_"+action, petID)
	return err
}

// Reconcile an unresolved submission before buying or consuming anything else.
// The baseline survives restarts; read failures never trigger another mutation.
func (s *Scheduler) reconcilePendingCare(ctx context.Context, id, selfID int64, petID, action string) bool {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT status FROM pet_protocol_receipts WHERE qq_binding_id=? AND task=? AND resource_id=?`, id, "care_pending_"+action, petID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	if err != nil {
		return true
	}
	var pending pendingCare
	if json.Unmarshal([]byte(raw), &pending) != nil {
		return true
	}
	s.confirmPendingCare(ctx, id, selfID, petID, action, pending)
	return true
}

func (s *Scheduler) confirmPendingCare(ctx context.Context, id, selfID int64, petID, action string, pending pendingCare) bool {
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(300 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return false
			case <-timer.C:
			}
		}
		state, err := s.client.GetNativeCareState(ctx, selfID, petID)
		if err != nil {
			continue
		}
		after := careValue(state, action)
		if after > pending.Before {
			if err = s.clearPendingCare(ctx, id, action, petID); err != nil {
				return false
			}
			label := "饱食度"
			if action == "bathe" {
				label = "清洁值"
			}
			s.record(id, action, "", pending.Item, true, fmt.Sprintf("养护效果已核实，%s %.1f → %.1f", label, pending.Before, after), "")
			return true
		}
	}
	return false
}

func (s *Scheduler) submitCare(ctx context.Context, id, selfID int64, petID, action, item, operation string, normalized bool, send func() (json.RawMessage, error)) bool {
	var pending pendingCare
	if normalized {
		state, err := s.client.GetNativeCareState(ctx, selfID, petID)
		if err != nil {
			s.record(id, action, "", item, false, "养护前状态读取失败，未消耗道具", err.Error())
			return true
		}
		pending = pendingCare{Before: careValue(state, action), Item: item}
		if pending.Before >= 100 {
			return false
		}
		raw, _ := json.Marshal(pending)
		result, err := s.db.ExecContext(ctx, `INSERT INTO pet_protocol_receipts(qq_binding_id,task,resource_id,status,created_at) VALUES(?,?,?,?,?) ON CONFLICT DO NOTHING`, id, "care_pending_"+action, petID, string(raw), timeutil.Now())
		if err != nil {
			return true
		}
		n, err := result.RowsAffected()
		if err != nil || n == 0 {
			return true
		}
	}
	response, err := send()
	if err != nil {
		_, rejected := businessErrorCode(err)
		if normalized && (errors.Is(err, mokant.ErrActionNotSent) || rejected) {
			_ = s.clearPendingCare(ctx, id, action, petID)
		}
		s.record(id, action, "", item, false, "养护操作失败："+err.Error(), "")
		return true
	}
	if (action == "feed" && feedAlreadyFull(response)) || (action == "bathe" && bathHadNoEffect(response)) {
		if normalized {
			_ = s.clearPendingCare(ctx, id, action, petID)
		}
		return false
	}
	if normalized {
		if !s.confirmPendingCare(ctx, id, selfID, petID, action, pending) {
			s.record(id, action, "", item, false, "养护已提交，效果待确认：暂未核实数值提升；暂停重复使用，后续仅查询确认", "")
		}
		return true
	}
	if !mokant.PetMutationVerified(response, operation) {
		s.record(id, action, "", item, false, "养护已提交，效果待确认", "")
		return true
	}
	s.record(id, action, "", item, true, "已自动养护，接口回执确认成功", "")
	return true
}
