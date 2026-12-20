package autopk

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

type hirePKTarget struct {
	Attempts int  `json:"attempts"`
	Failed   bool `json:"failed"`
}

// Opponent limits belong to the account/day, regardless of the hired friend.
type hirePKTargets struct {
	Targets  map[string]hirePKTarget
	Failures int
}

func (s *Scheduler) loadHirePKTargets(ctx context.Context, id int64, day string) (*hirePKTargets, error) {
	p := &hirePKTargets{Targets: map[string]hirePKTarget{}}
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT targets_json,failures FROM pet_hire_pk_target_policy WHERE qq_binding_id=? AND day=?`, id, day).Scan(&raw, &p.Failures)
	if err == nil {
		if err = json.Unmarshal([]byte(raw), &p.Targets); err != nil {
			return nil, err
		}
		if p.Targets == nil {
			p.Targets = map[string]hirePKTarget{}
		}
		return p, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	// Preserve today's confirmed starts made before this policy was introduced.
	rows, err := s.db.QueryContext(ctx, `SELECT opponent_user_id,COUNT(*) FROM pet_auto_pk_logs WHERE qq_binding_id=? AND action='hire_pk' AND success=1 AND created_at LIKE ? AND message LIKE '%轮雇佣 PK 已开始%' AND opponent_user_id<>'' GROUP BY opponent_user_id`, id, day+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var qq string
		var n int
		if err := rows.Scan(&qq, &n); err != nil {
			return nil, err
		}
		p.Targets[qq] = hirePKTarget{Attempts: n}
	}
	return p, rows.Err()
}

func (s *Scheduler) saveHirePKTargets(ctx context.Context, id int64, day string, p *hirePKTargets) error {
	raw, err := json.Marshal(p.Targets)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO pet_hire_pk_target_policy(qq_binding_id,day,targets_json,failures) VALUES(?,?,?,?) ON CONFLICT(qq_binding_id,day) DO UPDATE SET targets_json=excluded.targets_json,failures=excluded.failures`, id, day, string(raw), p.Failures)
	return err
}

func (s *Scheduler) failHirePKTarget(ctx context.Context, id int64, p *HirePKProgress, policy *hirePKTargets, qq, pet string, reason error) bool {
	target := policy.Targets[qq]
	target.Failed = true
	policy.Targets[qq] = target
	policy.Failures++
	if err := s.saveHirePKTargets(ctx, id, p.Day, policy); err != nil {
		p.Phase = "blocked"
		s.hirePKMessage(ctx, id, p, "保存对手失败记录失败，已停止雇佣 PK："+err.Error(), false)
		return true
	}
	message := fmt.Sprintf("对手 %s 挑战失败，跳过当前对手，继续检查下一位：%v（连续失败 %d/3 次）", qq, reason, policy.Failures)
	if policy.Failures >= 3 {
		p.Phase = "blocked"
		message = fmt.Sprintf("雇佣 PK 连续失败 3 次，已停止自动挑战；最后对手 %s，原因：%v", qq, reason)
	}
	s.recordWithPower(id, "hire_pk", qq, pet, 0, false, message, "")
	s.hirePKMessage(ctx, id, p, message, false)
	return policy.Failures >= 3
}
