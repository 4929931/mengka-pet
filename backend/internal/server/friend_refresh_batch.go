package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"qq-pet/backend/internal/auth"
	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/response"
	"qq-pet/backend/internal/timeutil"
)

const friendBatchPath = "/api/admin/friends/refresh-batch"

const friendBatchEligibility = `FROM qq_bindings q JOIN users u ON q.user_id=u.id
	WHERE u.status='active' AND q.manual_offline=0 AND (
	EXISTS (SELECT 1 FROM pet_auto_control_configs ac WHERE ac.qq_binding_id=q.id AND (
		ac.enabled=1 OR ac.auto_poke_enabled=1 OR ac.auto_feed_enabled=1 OR ac.auto_bathe_enabled=1
		OR ac.auto_feed_friend_enabled=1 OR ac.auto_bathe_friend_enabled=1 OR ac.auto_coin_bag_self_enabled=1
		OR ac.auto_coin_bag_friend_enabled=1 OR ac.auto_daily_share_enabled=1
		OR ac.auto_touch_friend_enabled=1))
	OR EXISTS (SELECT 1 FROM pet_daily_welfare w WHERE w.qq_binding_id=q.id AND w.enabled=1)
	OR EXISTS (SELECT 1 FROM pet_auto_pk_configs pk WHERE pk.qq_binding_id=q.id AND pk.enabled=1))`

type friendBatchClient interface {
	mokant.API
	CachedBotStatus(int64) (int, time.Time, bool)
}

type friendBatchTarget struct {
	bindingID, ownerID, qq int64
}

type friendBatchPreview struct {
	Token   string `json:"token"`
	Total   int    `json:"total"`
	Missing int    `json:"missing_library"`
	Unknown int    `json:"not_confirmed_online"`
}

type friendBatchPlan struct {
	friendBatchPreview
	until   time.Time
	targets []friendBatchTarget
}

type friendBatchStatus struct {
	ID        string `json:"id"`
	State     string `json:"state"`
	Reason    string `json:"reason,omitempty"`
	Total     int    `json:"total"`
	Published int    `json:"published"`
	Failed    int    `json:"failed"`
	Skipped   int    `json:"skipped"`
	StartedAt string `json:"started_at"`
}

type friendRefreshBatch struct {
	db     database.Store
	client friendBatchClient
	gap    time.Duration
	mu     sync.Mutex
	plans  map[int64]friendBatchPlan
	status *friendBatchStatus
}

func newFriendRefreshBatch(db database.Store, client friendBatchClient) *friendRefreshBatch {
	return &friendRefreshBatch{db: db, client: client, gap: 5 * time.Second, plans: make(map[int64]friendBatchPlan)}
}

func friendBatchAuthorized(r *http.Request) (auth.User, bool) {
	user, ok := auth.UserFromContext(r.Context())
	return user, ok && user.Role == auth.RoleAdmin
}

func (s *friendRefreshBatch) online(qq int64) bool {
	status, _, known := s.client.CachedBotStatus(qq)
	return known && status == 1
}

func (s *friendRefreshBatch) plan(ctx context.Context) (friendBatchPlan, error) {
	var plan friendBatchPlan
	type binding struct {
		friendBatchTarget
		number     string
		hasLibrary bool
	}
	rows, err := s.db.QueryContext(ctx, `SELECT q.id,q.user_id,q.qq_number,
		EXISTS (SELECT 1 FROM pet_friend_library_states f WHERE f.qq_binding_id=q.id) AS has_library
		`+friendBatchEligibility+` ORDER BY has_library,q.id`)
	if err != nil {
		return plan, err
	}
	defer rows.Close()
	var bindings []binding
	for rows.Next() {
		var b binding
		if err := rows.Scan(&b.bindingID, &b.ownerID, &b.number, &b.hasLibrary); err != nil {
			return plan, err
		}
		bindings = append(bindings, b)
	}
	if err := rows.Err(); err != nil {
		return plan, err
	}
	// CachedBotStatus may use the binding store; don't hold a cursor here.
	rows.Close()
	for _, b := range bindings {
		if err := ctx.Err(); err != nil {
			return plan, err
		}
		b.qq, _ = strconv.ParseInt(b.number, 10, 64)
		if b.qq < 1 {
			continue
		}
		if !s.online(b.qq) {
			plan.Unknown++
			continue
		}
		plan.targets = append(plan.targets, b.friendBatchTarget)
		if !b.hasLibrary {
			plan.Missing++
		}
	}
	plan.Total = len(plan.targets)
	plan.Token = uuid.NewString()
	plan.until = time.Now().Add(5 * time.Minute)
	return plan, nil
}

func (s *friendRefreshBatch) preview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := friendBatchAuthorized(r)
	if !ok {
		response.JSON(w, http.StatusForbidden, 4001, "没有管理员权限", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	plan, err := s.plan(ctx)
	if err != nil {
		response.JSON(w, http.StatusServiceUnavailable, 9002, "暂时无法核对在线挂机账号", nil)
		return
	}
	s.mu.Lock()
	for id, old := range s.plans {
		if time.Now().After(old.until) {
			delete(s.plans, id)
		}
	}
	s.plans[user.ID] = plan
	s.mu.Unlock()
	response.JSON(w, http.StatusOK, 0, "ok", plan.friendBatchPreview)
}

func (s *friendRefreshBatch) snapshot() *friendBatchStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status == nil {
		return nil
	}
	current := *s.status
	return &current
}

func (s *friendRefreshBatch) get(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	response.JSON(w, http.StatusOK, 0, "ok", s.snapshot())
}

func (s *friendRefreshBatch) start(w http.ResponseWriter, r *http.Request) {
	user, allowed := friendBatchAuthorized(r)
	if !allowed {
		response.JSON(w, http.StatusForbidden, 4001, "没有管理员权限", nil)
		return
	}
	var input struct {
		Token string `json:"token"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&input) != nil || input.Token == "" {
		response.JSON(w, http.StatusBadRequest, 4003, "请先预览并确认本批账号", nil)
		return
	}
	s.mu.Lock()
	if s.status != nil && s.status.ID == input.Token {
		result := *s.status
		s.mu.Unlock()
		response.JSON(w, http.StatusAccepted, 0, "该批次已提交", result)
		return
	}
	if s.status != nil && (s.status.State == "running" || s.status.State == "stopping") {
		s.mu.Unlock()
		response.JSON(w, http.StatusConflict, 4090, "已有全站好友刷新批次执行中", nil)
		return
	}
	plan, ok := s.plans[user.ID]
	if !ok || plan.Token != input.Token || time.Now().After(plan.until) || plan.Total == 0 {
		s.mu.Unlock()
		response.JSON(w, http.StatusConflict, 4090, "预览无可用账号、已过期或已更新，请重新预览", nil)
		return
	}
	// Consume a preview once. If the request fails at an uncertain point, the
	// operator checks status; this endpoint never replays a batch automatically.
	delete(s.plans, user.ID)
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	now := timeutil.Now()
	details, _ := json.Marshal(struct {
		Total int `json:"total"`
	}{plan.Total})
	_, err := s.db.ExecContext(ctx, `INSERT INTO admin_audit_logs
		(admin_user_id,action,resource_type,resource_id,details,created_at)
		VALUES (?,'friends.refresh_batch.start','qq_batch',?,?,?)`, user.ID, plan.Token, string(details), now)
	if err != nil {
		s.mu.Unlock()
		response.JSON(w, http.StatusServiceUnavailable, 9002, "批次审计记录未确认，未开始刷新", nil)
		return
	}
	state := &friendBatchStatus{ID: plan.Token, State: "running", Total: plan.Total, StartedAt: now}
	s.status = state
	result := *state
	s.mu.Unlock()
	go s.run(state, plan.targets)
	response.JSON(w, http.StatusAccepted, 0, "全站好友刷新已排队", result)
}

func (s *friendRefreshBatch) stop(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ID string `json:"id"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&input) != nil || input.ID == "" {
		response.JSON(w, http.StatusBadRequest, 4003, "缺少批次编号", nil)
		return
	}
	s.mu.Lock()
	if s.status == nil || s.status.ID != input.ID {
		s.mu.Unlock()
		response.JSON(w, http.StatusConflict, 4090, "批次已变化，请先读取状态", nil)
		return
	}
	if s.status.State == "running" {
		s.status.State = "stopping"
	}
	result := *s.status
	s.mu.Unlock()
	response.JSON(w, http.StatusOK, 0, "ok", result)
}

func (s *friendRefreshBatch) run(batch *friendBatchStatus, targets []friendBatchTarget) {
	var pressure int
	for i, target := range targets {
		if i > 0 {
			time.Sleep(s.gap)
		}
		s.mu.Lock()
		if batch.State == "stopping" {
			batch.State = "stopped"
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		outcome, reason := s.refreshOne(target)
		s.mu.Lock()
		switch outcome {
		case "published":
			batch.Published++
			pressure = 0
		case "skipped":
			batch.Skipped++
		case "failed":
			batch.Failed++
			if reason == "pressure" {
				pressure++
			} else {
				pressure = 0
			}
		case "unknown":
			batch.State, batch.Reason = "paused", "单号执行结果或写入状态未确认，未重试也未继续派发"
			s.mu.Unlock()
			return
		}
		if pressure >= 3 {
			batch.State, batch.Reason = "paused", "连续收到游戏限制或超时，已停止派发，未重试"
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
	}
	s.mu.Lock()
	batch.State = "completed"
	s.mu.Unlock()
}

func (s *friendRefreshBatch) refreshOne(target friendBatchTarget) (outcome, reason string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var bindingID int64
	err := s.db.QueryRowContext(ctx, "SELECT q.id "+friendBatchEligibility+
		" AND q.id=? AND q.user_id=? AND q.qq_number=?", target.bindingID, target.ownerID, strconv.FormatInt(target.qq, 10)).Scan(&bindingID)
	if errors.Is(err, sql.ErrNoRows) {
		return "skipped", ""
	}
	if err != nil {
		return "unknown", ""
	}
	if !s.online(target.qq) {
		return "skipped", ""
	}
	job, err := claimFriendRefresh(ctx, s.db, target.bindingID, "管理员批次：正在刷新好友")
	if errors.Is(err, errFriendRefreshBusy) {
		return "skipped", ""
	}
	if err != nil {
		return "unknown", ""
	}
	cancel()
	defer job.close()
	if !s.online(target.qq) {
		finishFriendRefresh(job.ctx, s.db, target.bindingID, "failed", "未再确认在线，已跳过", "")
	} else {
		refreshFriends(job.ctx, s.db, s.client, target.bindingID, target.qq)
	}
	readCtx, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	var status, message, failure string
	err = s.db.QueryRowContext(readCtx, `SELECT status,message,error FROM qq_friend_refresh_states
		WHERE qq_binding_id=? AND job_token=?`, target.bindingID, job.token).Scan(&status, &message, &failure)
	if err != nil || (status != "completed" && status != "failed") {
		return "unknown", ""
	}
	if status == "completed" {
		return "published", ""
	}
	if message == "未再确认在线，已跳过" {
		return "skipped", ""
	}
	if strings.Contains(failure, "135080") || strings.Contains(strings.ToLower(failure), "deadline") || strings.Contains(message+failure, "超时") {
		return "failed", "pressure"
	}
	return "failed", ""
}
