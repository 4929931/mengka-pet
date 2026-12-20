package autopk

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/timeutil"
	"strconv"
	"strings"
	"time"
)

// ExecuteHirePK starts the paid flow under the same lock as the automatic worker.
func (s *Scheduler) ExecuteHirePK(ctx context.Context, id int64, qq string) (*HirePKProgress, error) {
	s.mu.Lock()
	w := s.workers[id]
	s.mu.Unlock()
	if w == nil {
		return nil, errors.New("请先开启自动 PK 和雇佣 PK")
	}
	if !w.runMu.TryLock() {
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		deadline := time.NewTimer(20 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-deadline.C:
				return nil, errors.New("后台 PK 检查仍未结束，等待 20 秒超时，请稍后重试")
			case <-ticker.C:
			}
			if w.runMu.TryLock() {
				break
			}
		}
	}
	defer w.runMu.Unlock()
	cfg, err := LoadConfig(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	if !cfg.Enabled || !cfg.HirePKEnabled {
		return nil, errors.New("请先开启自动 PK 和雇佣 PK")
	}
	if w.manualBypass || w.inflight != nil {
		return nil, errors.New("普通 PK 对局正在进行，请等待结算后执行")
	}
	if !s.botOnline(ctx, qq) {
		return nil, errors.New("账号未在线，请检查萌卡节点")
	}
	self, err := strconv.ParseInt(qq, 10, 64)
	if err != nil {
		return nil, errors.New("账号无效")
	}
	var own string
	if err = s.db.QueryRowContext(ctx, "SELECT pet_id FROM pet_profiles WHERE qq_binding_id=?", id).Scan(&own); err != nil || own == "" {
		return nil, errors.New("自身宠物资料不完整，请刷新宠物资料")
	}
	p, err := selectHirePKProgress(ctx, s.db, id, cfg.HirePKFriendQQ, true)
	if err != nil {
		return nil, err
	}
	if p != nil && p.Day == timeutil.Current().Format("2006-01-02") && p.Completed >= 5 {
		return p, errors.New("所选好友今日雇佣 PK 已达到 5 轮上限")
	}
	policy, err := s.loadHirePKTargets(ctx, id, p.Day)
	if err != nil {
		return nil, err
	}
	policy.Failures = 0
	if err := s.saveHirePKTargets(ctx, id, p.Day, policy); err != nil {
		return nil, err
	}
	s.recordWithPower(id, "hire_pk_manual", "", "", 0, true, "已提交手动雇佣 PK", "")
	if p != nil {
		if p.Phase != "idle" {
			s.recordWithPower(id, "hire_pk_manual_retry", p.OpponentQQ, p.OpponentPet, 0, true,
				"用户手动重试雇佣 PK，跳过上次扣费及对局结果核对", fmt.Sprintf("phase=%s story_id=%s message=%s", p.Phase, p.StoryID, p.Message))
			p.Phase = "idle"
			p.OwnPet, p.GuardPet, p.OpponentQQ, p.OpponentPet, p.StoryID = "", "", "", "", ""
		}
		p.Message = "正在重新查询雇佣好友及挑战资格"
		if err := s.saveHirePK(ctx, id, p); err != nil {
			return nil, err
		}
	}
	s.runHirePK(ctx, id, self, own, cfg)
	p, err = loadHirePKProgress(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, errors.New("雇佣 PK 未能启动，请查看日志")
	}
	if p.Phase != "fighting" {
		return p, errors.New(p.Message)
	}
	w.manualHire = true
	return p, nil
}

type hirePKClient interface {
	GetHirePKFriends(context.Context, int64) ([]mokant.HirePKPet, error)
	GetHirePKOpponents(context.Context, int64) ([]mokant.HirePKPet, error)
	PreviewHirePK(context.Context, int64, string, mokant.HirePKPet, mokant.HirePKPet) (int64, error)
	StartHirePK(context.Context, int64, string, mokant.HirePKPet, mokant.HirePKPet) (string, error)
	HirePKReady(context.Context, int64, string, string) (bool, error)
	SettleHirePK(context.Context, int64, string, string) (string, error)
	CloseHirePK(context.Context, int64, string, string) error
	ReleaseHirePK(context.Context, int64, string, string) error
}

type HirePKProgress struct {
	Day         string `json:"day"`
	Completed   int    `json:"completed"`
	Attempts    int    `json:"attempts"`
	Phase       string `json:"phase"`
	FriendQQ    string `json:"friend_qq"`
	OwnPet      string `json:"-"`
	GuardPet    string `json:"-"`
	OpponentQQ  string `json:"-"`
	OpponentPet string `json:"-"`
	StoryID     string `json:"-"`
	Message     string `json:"message"`
}

func loadHirePKProgress(ctx context.Context, db database.Store, id int64) (*HirePKProgress, error) {
	p := &HirePKProgress{}
	err := db.QueryRowContext(ctx, `SELECT day,completed,attempts,phase,friend_qq,own_pet,guard_pet,opponent_qq,opponent_pet,story_id,message FROM pet_hire_pk_progress WHERE qq_binding_id=?`, id).Scan(&p.Day, &p.Completed, &p.Attempts, &p.Phase, &p.FriendQQ, &p.OwnPet, &p.GuardPet, &p.OpponentQQ, &p.OpponentPet, &p.StoryID, &p.Message)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return p, err
}

// Only completed cleanup or a confirmed guard limit permits changing friends.
// An ambiguous paid operation must stay attached to its original guard.
func selectedHirePKProgress(ctx context.Context, db database.Store, id int64, friend string) (*HirePKProgress, error) {
	return selectHirePKProgress(ctx, db, id, friend, false)
}

func selectHirePKProgress(ctx context.Context, db database.Store, id int64, friend string, manual bool) (*HirePKProgress, error) {
	p, err := loadHirePKProgress(ctx, db, id)
	if err != nil {
		return nil, err
	}
	today := timeutil.Current().Format("2006-01-02")
	if p != nil {
		limit := p.Phase == "blocked" && strings.Contains(p.Message, "被雇次数已达上限") && strings.Contains(p.Message, "135076")
		if p.Phase != "idle" && !limit && !manual {
			return p, nil
		}
		if p.Day == today && (p.FriendQQ == friend || p.FriendQQ == "") {
			p.FriendQQ = friend
			return p, nil
		}
	}
	p = &HirePKProgress{Day: today, FriendQQ: friend, Phase: "idle"}
	err = db.QueryRowContext(ctx, `SELECT completed,attempts,phase,own_pet,guard_pet,opponent_qq,opponent_pet,story_id,message FROM pet_hire_pk_friend_progress WHERE qq_binding_id=? AND day=? AND friend_qq=?`, id, today, friend).Scan(&p.Completed, &p.Attempts, &p.Phase, &p.OwnPet, &p.GuardPet, &p.OpponentQQ, &p.OpponentPet, &p.StoryID, &p.Message)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	return p, err
}

func (s *Scheduler) saveHirePK(ctx context.Context, id int64, p *HirePKProgress) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO pet_hire_pk_progress (qq_binding_id,day,completed,attempts,phase,friend_qq,own_pet,guard_pet,opponent_qq,opponent_pet,story_id,message,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(qq_binding_id) DO UPDATE SET day=excluded.day,completed=excluded.completed,attempts=excluded.attempts,phase=excluded.phase,friend_qq=excluded.friend_qq,own_pet=excluded.own_pet,guard_pet=excluded.guard_pet,opponent_qq=excluded.opponent_qq,opponent_pet=excluded.opponent_pet,story_id=excluded.story_id,message=excluded.message,updated_at=excluded.updated_at`, id, p.Day, p.Completed, p.Attempts, p.Phase, p.FriendQQ, p.OwnPet, p.GuardPet, p.OpponentQQ, p.OpponentPet, p.StoryID, p.Message, timeutil.Now())
	if err != nil {
		return err
	}
	if p.FriendQQ != "" {
		_, err = tx.ExecContext(ctx, `INSERT INTO pet_hire_pk_friend_progress SELECT * FROM pet_hire_pk_progress WHERE qq_binding_id=? ON CONFLICT(qq_binding_id,day,friend_qq) DO UPDATE SET completed=excluded.completed,attempts=excluded.attempts,phase=excluded.phase,own_pet=excluded.own_pet,guard_pet=excluded.guard_pet,opponent_qq=excluded.opponent_qq,opponent_pet=excluded.opponent_pet,story_id=excluded.story_id,message=excluded.message,updated_at=excluded.updated_at`, id)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (s *Scheduler) hirePKMessage(ctx context.Context, id int64, p *HirePKProgress, message string, success bool) {
	changed := p.Message != message
	p.Message = message
	if s.saveHirePK(ctx, id, p) != nil {
		return
	}
	if changed {
		s.recordWithPower(id, "hire_pk", p.OpponentQQ, p.OpponentPet, 0, success, message, "")
	}
}

// A pending mutation is never replayed after a process crash or an ambiguous response.
// The attempt is reserved on disk BEFORE the paid start request.
func (s *Scheduler) runHirePK(ctx context.Context, id, self int64, own string, cfg Config) {
	p, err := selectedHirePKProgress(ctx, s.db, id, cfg.HirePKFriendQQ)
	if err != nil {
		return
	}
	c, ok := s.client.(hirePKClient)
	if !ok {
		s.hirePKMessage(ctx, id, p, "当前节点不支持雇佣 PK", false)
		return
	}
	if p.Phase == "blocked" {
		return
	}
	if p.Phase == "starting" || p.Phase == "settling" || p.Phase == "closing" || p.Phase == "releasing" {
		p.Phase = "blocked"
		s.hirePKMessage(ctx, id, p, "雇佣 PK 上次操作结果未确认，已暂停；请先在游戏中核对任务和雇佣状态，避免重复扣费", false)
		return
	}
	if p.Phase == "idle" {
		if p.Completed >= 5 {
			s.hirePKMessage(ctx, id, p, fmt.Sprintf("今日雇佣 PK 已结束：完成 %d/5 次", p.Completed), true)
			return
		}
		if !mokant.ValidHirePKQQ(cfg.HirePKFriendQQ) {
			s.hirePKMessage(ctx, id, p, "未选择有效的雇佣好友", false)
			return
		}
		policy, e := s.loadHirePKTargets(ctx, id, p.Day)
		if e != nil {
			s.hirePKMessage(ctx, id, p, "读取对手挑战记录失败："+e.Error(), false)
			return
		}
		if policy.Failures >= 3 {
			p.Phase = "blocked"
			s.hirePKMessage(ctx, id, p, "雇佣 PK 连续失败 3 次，已停止自动挑战，可手动重试", false)
			return
		}
		friends, e := c.GetHirePKFriends(ctx, self)
		if e != nil {
			s.hirePKMessage(ctx, id, p, "雇佣好友查询失败："+e.Error(), false)
			return
		}
		guard := mokant.HirePKPet{}
		for _, f := range friends {
			if f.QQ == cfg.HirePKFriendQQ {
				guard = f
				break
			}
		}
		if guard.PetID == "" || guard.Price <= 0 {
			s.hirePKMessage(ctx, id, p, "所选好友不在可付费雇佣名单中，未发起挑战", false)
			return
		}
		opponents, e := c.GetHirePKOpponents(ctx, self)
		if e != nil {
			s.hirePKMessage(ctx, id, p, "挑战对手查询失败："+e.Error(), false)
			return
		}
		var opponent mokant.HirePKPet
		var lastErr error
		for _, v := range opponents {
			if v.QQ == "" || v.PetID == "" || v.PetID == own || v.PetID == guard.PetID || v.QQ == guard.QQ {
				continue
			}
			target := policy.Targets[v.QQ]
			if target.Failed || target.Attempts >= 3 {
				continue
			}
			if _, lastErr = c.PreviewHirePK(ctx, self, own, v, guard); lastErr == nil {
				opponent = v
				break
			}
			if s.failHirePKTarget(ctx, id, p, policy, v.QQ, v.PetID, lastErr) {
				return
			}
		}
		if opponent.PetID == "" {
			s.hirePKMessage(ctx, id, p, "没有可挑战的对手：已跳过挑战满 3 次或失败过的对手，等待新的对手", false)
			return
		}
		p.FriendQQ = guard.QQ
		p.GuardPet = guard.PetID
		p.OwnPet = own
		p.OpponentQQ = opponent.QQ
		p.OpponentPet = opponent.PetID
		p.StoryID = ""
		p.Attempts++
		p.Phase = "starting"
		p.Message = fmt.Sprintf("第 %d/5 轮：雇佣 %s，价格 %d 金币", p.Completed+1, guard.QQ, guard.Price)
		if s.saveHirePK(ctx, id, p) != nil {
			return
		}
		target := policy.Targets[opponent.QQ]
		target.Attempts++
		policy.Targets[opponent.QQ] = target
		if e := s.saveHirePKTargets(ctx, id, p.Day, policy); e != nil {
			p.Phase = "idle"
			p.Attempts--
			s.hirePKMessage(ctx, id, p, "保存对手挑战次数失败，未发送挑战："+e.Error(), false)
			return
		}
		story, e := c.StartHirePK(s.hirePKGuard(ctx, id, guard.QQ), self, own, opponent, guard)
		if errors.Is(e, mokant.ErrActionNotSent) {
			target.Attempts--
			policy.Targets[opponent.QQ] = target
			_ = s.saveHirePKTargets(ctx, id, p.Day, policy)
			p.Attempts--
			p.Phase = "idle"
			s.hirePKMessage(ctx, id, p, "开关或雇佣好友已变更，或无法确认配置，未发送雇佣挑战", false)
			return
		}
		if e != nil {
			p.Phase = "blocked"
			if errors.Is(e, mokant.ErrHirePKGuardLimit) {
				s.hirePKMessage(ctx, id, p, fmt.Sprintf("所选好友 %s 今日被雇次数已达上限，已停止今日雇佣 PK；成功完成 %d/5 次（错误码 135076）", guard.QQ, p.Completed), false)
				return
			}
			if errors.Is(e, mokant.ErrHirePKRejected) {
				p.Phase = "idle"
				s.failHirePKTarget(ctx, id, p, policy, opponent.QQ, opponent.PetID, e)
				return
			}
			s.hirePKMessage(ctx, id, p, "雇佣挑战失败，扣费及任务结果待核对，已停止重发："+e.Error(), false)
			return
		}
		p.StoryID = story
		p.Phase = "fighting"
		policy.Failures = 0
		if err := s.saveHirePKTargets(ctx, id, p.Day, policy); err != nil {
			s.hirePKMessage(ctx, id, p, "挑战已开始，但保存连续失败计数失败："+err.Error(), false)
			return
		}
		s.hirePKMessage(ctx, id, p, fmt.Sprintf("第 %d/5 轮雇佣 PK 已开始（好友 %s，%d 金币）", p.Completed+1, guard.QQ, guard.Price), true)
		return
	}
	var next, pending, message string
	var action func() error
	switch p.Phase {
	case "fighting":
		ready, e := c.HirePKReady(ctx, self, p.OwnPet, p.StoryID)
		if e != nil {
			s.hirePKMessage(ctx, id, p, "雇佣 PK 状态查询失败："+e.Error(), false)
			return
		}
		if !ready {
			return
		}
		pending = "settling"
		next = "settled"
		message = "雇佣 PK 已结算，等待解除雇佣"
		action = func() error {
			result, e := c.SettleHirePK(s.hirePKGuard(ctx, id, ""), self, p.OwnPet, p.StoryID)
			if result != "" {
				message += "；" + result
			}
			return e
		}
	case "settled":
		pending = "closing"
		next = "closed"
		message = "雇佣 PK 任务已关闭"
		action = func() error { return c.CloseHirePK(s.hirePKGuard(ctx, id, ""), self, p.OwnPet, p.StoryID) }
	case "closed":
		pending = "releasing"
		next = "idle"
		message = fmt.Sprintf("已解除雇佣，今日雇佣 PK 完成 %d/5 次", p.Completed+1)
		action = func() error { return c.ReleaseHirePK(s.hirePKGuard(ctx, id, ""), self, p.OwnPet, p.GuardPet) }
	default:
		return
	}
	previous := p.Phase
	p.Phase = pending
	if s.saveHirePK(ctx, id, p) != nil {
		return
	}
	if e := action(); e != nil {
		if errors.Is(e, mokant.ErrActionNotSent) {
			p.Phase = previous
			s.hirePKMessage(ctx, id, p, "开关已关闭，雇佣 PK 暂停在 "+previous, false)
			return
		}
		p.Phase = "blocked"
		s.hirePKMessage(ctx, id, p, "雇佣 PK "+pending+" 结果未确认，停止重复提交："+e.Error(), false)
		return
	}
	p.Phase = next
	if next == "idle" {
		p.Completed++
	}
	s.hirePKMessage(ctx, id, p, message, true)
}

// 付费开局必须仍是用户所选好友。已开局的结算和解雇跟随原对局。
func (s *Scheduler) hirePKGuard(ctx context.Context, id int64, expectedFriend string) context.Context {
	return mokant.WithActionGuard(ctx, id, func(ctx context.Context) bool {
		return s.hirePKAllowed(ctx, id, expectedFriend)
	})
}

func (s *Scheduler) hirePKAllowed(ctx context.Context, id int64, expectedFriend string) bool {
	var enabled bool
	var friend string
	err := s.db.QueryRowContext(ctx, `SELECT enabled=1 AND hire_pk_enabled=1, hire_pk_friend_qq
		FROM pet_auto_pk_configs WHERE qq_binding_id=?`, id).Scan(&enabled, &friend)
	return err == nil && enabled && (expectedFriend == "" || expectedFriend == friend)
}
