package autopk

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/taskgroups"
	"qq-pet/backend/internal/timeutil"
)

const dailyOpponentLimit = 3

const pkSafePowerMargin = 110

const pkFatigueActivitySeconds int64 = 8 * 3600

const pkStartInterval = 10 * time.Minute

const (
	hireRecallMinSeconds int64 = 2
	hireRecallMaxSeconds int64 = 20
	hireRecallDefaultSec       = hireRecallMinSeconds
)

func ClampHireRecallSeconds(sec int64) int64 {
	if sec <= 0 {
		return hireRecallDefaultSec
	}
	if sec < hireRecallMinSeconds {
		return hireRecallMinSeconds
	}
	if sec > hireRecallMaxSeconds {
		return hireRecallMaxSeconds
	}
	return sec
}

func hireRecallDuration(config Config) time.Duration {
	return time.Duration(ClampHireRecallSeconds(config.HireRecallInterval)) * time.Second
}

func hireRecallWanted(config Config) bool {
	return config.RecallOnHire || config.RecallOnHire75
}

var pkHireGuardCodes = map[string]bool{
	"135066": true,
	"135067": true,
	"135068": true,
	"135071": true,
	"135076": true,
	"135078": true,
}

var pkTransientCodes = map[string]bool{
	"135064": true,
}

var pkSelfStateCodes = map[string]bool{
	"135051": true,
	"135065": true,
}

type Client interface {
	GetPetPKPower(context.Context, int64, string) (json.RawMessage, error)
	StartPetPK(context.Context, int64, string, string, string) (json.RawMessage, error)
	GetPetPKStatus(context.Context, int64, string, string) (json.RawMessage, error)
	SettlePetPK(context.Context, int64, string, string) (json.RawMessage, error)

	GetPetStatus(context.Context, int64, string) (json.RawMessage, error)
	RecallPet(context.Context, int64, string, string) (json.RawMessage, error)
	FetchHiredNotices(context.Context, int64) ([]mokant.HiredNotice, error)
	GetPetProfile(context.Context, int64) (json.RawMessage, error)
	GetPetFoodCatalog(context.Context, int64) (json.RawMessage, error)
	GetPetBathInventory(context.Context, int64) (json.RawMessage, error)
	GetPetBathCatalog(context.Context, int64) (json.RawMessage, error)
	FeedPet(context.Context, int64, string, string) (json.RawMessage, error)
	BuyPetFood(context.Context, int64, int64) (json.RawMessage, error)
	BathePet(context.Context, int64, string, string, int64) (json.RawMessage, error)
	BuyPetBathItem(context.Context, int64, string, string, int64) (json.RawMessage, error)
	GetPetVitals(context.Context, int64, string) (json.RawMessage, error)
	ListBots(context.Context) (json.RawMessage, error)

	CachedBotStatus(selfID int64) (status int, at time.Time, ok bool)

	GetFeedTimesInfo(context.Context, int64, string) (json.RawMessage, error)
	GetFoodShop(context.Context, int64, string) (json.RawMessage, error)
	BuyFood(context.Context, int64, string, string, int64) (json.RawMessage, error)

	GetPetNumericMetrics(context.Context, int64, string, []int) (json.RawMessage, error)
}

type Config struct {
	HirePKEnabled  bool   `json:"hire_pk_enabled"`
	HirePKFriendQQ string `json:"hire_pk_friend_qq"`
	Enabled        bool   `json:"enabled"`
	TargetStarts   int64  `json:"target_starts"`
	StartTime      string `json:"start_time"`

	RecallOnHire bool `json:"recall_on_hire"`

	RecallOnHire75 bool `json:"recall_on_hire_75"`

	HireRecallInterval int64 `json:"hire_recall_interval"`

	OpponentMode string `json:"opponent_mode"`

	OpponentWhitelist []string `json:"opponent_whitelist"`
}

const (
	PKOpponentSafe      = "safe"
	PKOpponentLower     = "lower"
	PKOpponentSpecified = "specified"
	PKOpponentRandom    = "random"
)

func NormalizeOpponentMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case PKOpponentSafe, "":
		return PKOpponentSafe
	case PKOpponentLower:
		return PKOpponentLower
	case PKOpponentSpecified:
		return PKOpponentSpecified
	case PKOpponentRandom:
		return PKOpponentRandom
	default:
		return PKOpponentSafe
	}
}

func NormalizeOpponentWhitelist(list []string) []string {
	seen := make(map[string]bool, len(list))
	out := make([]string, 0, len(list))
	for _, item := range list {
		qq := strings.TrimSpace(item)
		if qq == "" || seen[qq] {
			continue
		}
		if _, err := strconv.ParseUint(qq, 10, 64); err != nil || len(qq) < 5 {
			continue
		}
		seen[qq] = true
		out = append(out, qq)
		if len(out) >= 200 {
			break
		}
	}
	return out
}

type State struct {
	HirePK             *HirePKProgress `json:"hire_pk,omitempty"`
	Running            bool            `json:"running"`
	SuccessfulStarts   int64           `json:"successful_starts"`
	TodayStarts        int64           `json:"today_starts"`
	TargetStarts       int64           `json:"target_starts"`
	StartTime          string          `json:"start_time"`
	LastOpponentUserID string          `json:"last_opponent_user_id,omitempty"`
	Message            string          `json:"message"`
	LastError          string          `json:"last_error,omitempty"`
	LastRunAt          string          `json:"last_run_at,omitempty"`
	TodayRewards       []RewardTotal   `json:"today_rewards"`

	ManualRetry *ManualRetryStatus `json:"manual_retry,omitempty"`
}

type ManualRetryStatus struct {
	Running    bool   `json:"running"`
	Message    string `json:"message,omitempty"`
	LastError  string `json:"last_error,omitempty"`
	StartedAt  string `json:"started_at,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"`
}

var ErrManualRetryBusy = errors.New("自动 PK 手动重试正在进行中")

type RewardTotal struct {
	Name   string `json:"name"`
	Amount int64  `json:"amount"`
}

type Log struct {
	ID             int64  `json:"id"`
	Action         string `json:"action"`
	OpponentUserID string `json:"opponent_user_id,omitempty"`
	OpponentPetID  string `json:"opponent_pet_id,omitempty"`
	OpponentPower  int64  `json:"opponent_power"`
	Success        bool   `json:"success"`
	Message        string `json:"message"`
	Details        string `json:"details,omitempty"`
	CreatedAt      string `json:"created_at"`
}

type Scheduler struct {
	groups   *taskgroups.Engine
	db       database.Store
	client   Client
	log      *slog.Logger
	mu       sync.Mutex
	ctx      context.Context
	cancel   context.CancelFunc
	workers  map[int64]*worker
	wg       sync.WaitGroup
	interval time.Duration
	wait     func(context.Context, time.Duration) error

	retryMu       sync.Mutex
	manualRetries map[int64]*ManualRetryStatus
}

type worker struct {
	cancel         context.CancelFunc
	done           chan struct{}
	runMu          sync.Mutex
	manualBypass   bool
	manualHire     bool
	inflight       *inflight
	rounds         int
	date           string
	dailyFinished  bool // 普通 PK 已停止，包括异常保护。
	dailyCompleted bool // 仅达到目标或已无合适对手时允许转入雇佣 PK。
	needsInternal  bool
	internalPetID  int64
	fatigueAt      time.Time
	lastStartAt    time.Time
	hireLogged     bool

	hireState *HireRecallState
}

type inflight struct {
	opponentUserID     string
	opponentPetID      string
	opponentPower      int64
	selfFinalPower     int64
	opponentFinalPower int64
	storyID            string
	selfPetID          string
	internal           bool
	quiet              bool
}

type candidate struct {
	ID           int64
	UserID       string
	PetID        string
	Power        int64
	DominantType int64
	Count        int64
}

func NewScheduler(db database.Store, client Client, logger *slog.Logger) *Scheduler {
	return &Scheduler{
		db: db, client: client, log: logger, workers: make(map[int64]*worker), interval: 15 * time.Second,
		wait: func(ctx context.Context, duration time.Duration) error {
			timer := time.NewTimer(duration)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				return nil
			}
		},
	}
}

func (s *Scheduler) Start(ctx context.Context) {
	s.mu.Lock()
	if s.cancel != nil {
		s.mu.Unlock()
		return
	}
	s.ctx, s.cancel = context.WithCancel(ctx)
	root := s.ctx
	s.mu.Unlock()

	rows, err := s.db.QueryContext(root, `SELECT q.id, q.qq_number FROM qq_bindings q JOIN pet_auto_pk_configs c ON c.qq_binding_id = q.id WHERE c.enabled = 1 OR c.recall_on_hire = 1 OR c.recall_on_hire_75 = 1 ORDER BY q.id`)
	if err != nil {
		s.log.Error("自动 PK 启动恢复失败", "error", err)
		return
	}
	type restoreItem struct {
		id int64
		qq string
	}
	var items []restoreItem
	for rows.Next() {
		var bindingID int64
		var qq string
		if rows.Scan(&bindingID, &qq) == nil {
			items = append(items, restoreItem{bindingID, qq})
		}
	}
	readErr := rows.Err()
	rows.Close()
	if readErr != nil {
		s.log.Error("自动PK恢复列表读取中断", "error", readErr)
		return
	}
	for _, item := range items {
		s.StartBinding(item.id, item.qq)
	}
}

func (s *Scheduler) Stop() {
	s.mu.Lock()
	cancel := s.cancel
	s.cancel, s.ctx = nil, nil
	workers := make([]context.CancelFunc, 0, len(s.workers))
	for id, item := range s.workers {
		workers = append(workers, item.cancel)
		delete(s.workers, id)
	}
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	for _, stop := range workers {
		stop()
	}
	s.wg.Wait()
}

func (s *Scheduler) StartBinding(bindingID int64, qq string) {
	if s.groups != nil {
		s.startGroupedBinding(bindingID, qq)
		return
	}
	s.mu.Lock()
	if s.ctx == nil {
		s.mu.Unlock()
		return
	}
	if _, exists := s.workers[bindingID]; exists {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	item := &worker{cancel: cancel, hireState: newHireRecallState()}
	s.workers[bindingID] = item
	s.wg.Add(2)
	s.mu.Unlock()

	go func() {
		defer s.wg.Done()
		defer cancel()
		defer func() {
			s.mu.Lock()
			if s.workers[bindingID] == item {
				delete(s.workers, bindingID)
			}
			s.mu.Unlock()
		}()
		for {
			item.runMu.Lock()
			keepRunning := s.runBindingWorker(ctx, bindingID, qq, item)
			item.runMu.Unlock()
			if !keepRunning {
				return
			}
			if s.wait(ctx, s.interval) != nil {
				return
			}
		}
	}()

	go func() {
		defer s.wg.Done()
		state := item.hireState
		for {
			duration := s.runHireRecallOnce(ctx, bindingID, qq, state)
			if s.wait(ctx, duration) != nil {
				return
			}
		}
	}()
}

func (s *Scheduler) StopBinding(bindingID int64) {
	s.mu.Lock()
	item := s.workers[bindingID]
	if item != nil {
		delete(s.workers, bindingID)
	}
	s.mu.Unlock()
	if item != nil {
		item.cancel()
	}
}

func (s *Scheduler) Reconcile(ctx context.Context, bindingID int64, qq string) {
	config, err := LoadConfig(ctx, s.db, bindingID)
	if err != nil {
		return
	}
	pkWanted := config.Enabled && config.TargetStarts > 0
	wanted := pkWanted || hireRecallWanted(config)
	s.mu.Lock()
	running := s.workers[bindingID] != nil
	hasRoot := s.ctx != nil
	s.mu.Unlock()
	if wanted && !running && hasRoot {
		s.StartBinding(bindingID, qq)
	} else if !wanted && running {
		s.StopBinding(bindingID)
	}
}

func (s *Scheduler) workerFor(bindingID int64) *worker {
	s.mu.Lock()
	w := s.workers[bindingID]
	s.mu.Unlock()
	return w
}

func (s *Scheduler) Enable(ctx context.Context, bindingID int64, qq string) error {
	defer mokant.LockAutomationSwitch(bindingID)()
	const targetStarts, startTime = 10, defaultPKStartTime
	now := timeutil.Now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err = tx.ExecContext(ctx, `INSERT INTO pet_auto_pk_configs (qq_binding_id, enabled, target_starts, start_time, updated_at) VALUES (?, 1, ?, ?, ?) ON CONFLICT(qq_binding_id) DO UPDATE SET enabled = 1, target_starts = excluded.target_starts, updated_at = excluded.updated_at`, bindingID, targetStarts, startTime, now); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO pet_auto_pk_states (qq_binding_id, running, successful_starts, last_opponent_user_id, message, last_error, last_run_at, updated_at) VALUES (?, 1, 0, '', '自动 PK 已启动', '', ?, ?) ON CONFLICT(qq_binding_id) DO UPDATE SET running = 1, message = '自动 PK 已启动', last_error = '', last_run_at = excluded.last_run_at, updated_at = excluded.updated_at`, bindingID, now, now); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.record(bindingID, "start_scheduler", "", "", true, "自动 PK 已启动", fmt.Sprintf("target_starts=%d start_time=%s", targetStarts, startTime))
	s.StartBinding(bindingID, qq)
	return nil
}

func (s *Scheduler) Disable(ctx context.Context, bindingID int64, message string) error {
	defer mokant.LockAutomationSwitch(bindingID)()
	now := timeutil.Now()
	if _, err := s.db.ExecContext(ctx, "UPDATE pet_auto_pk_configs SET enabled = 0, updated_at = ? WHERE qq_binding_id = ?", now, bindingID); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO pet_auto_pk_states (qq_binding_id, running, message, updated_at) VALUES (?, 0, ?, ?) ON CONFLICT(qq_binding_id) DO UPDATE SET running = 0, message = excluded.message, updated_at = excluded.updated_at`, bindingID, message, now); err != nil {
		return err
	}

	latest, err := LoadConfig(ctx, s.db, bindingID)
	if err == nil && !hireRecallWanted(latest) {
		s.StopBinding(bindingID)
	}
	s.record(bindingID, "stop_scheduler", "", "", true, message, "")
	return nil
}

func (s *Scheduler) runBinding(ctx context.Context, bindingID int64, qq string) bool {
	return s.runBindingWorker(ctx, bindingID, qq, &worker{})
}

func (s *Scheduler) runBindingWorker(ctx context.Context, bindingID int64, qq string, item *worker) bool {
	config, err := LoadConfig(ctx, s.db, bindingID)
	if err != nil {
		return false
	}

	if !config.Enabled || config.TargetStarts == 0 {
		if item.manualBypass && config.TargetStarts > 0 {

		} else {
			if config.Enabled && config.TargetStarts == 0 {

				s.finish(bindingID, "自动 PK 已关闭（设置次数为 0）", "disabled")
			}
			return hireRecallWanted(config)
		}
	}

	if !s.botOnline(ctx, qq) {
		return true
	}
	currentTime := timeutil.Current()
	currentDate := currentTime.Format("2006-01-02")
	if item.date != currentDate {
		if item.date != "" {
			item.manualHire = false
		}
		item.rounds = 0
		item.dailyFinished = false
		item.dailyCompleted = false
		if item.date == "" && item.inflight == nil {
			if err := s.restoreOrdinaryPK(ctx, bindingID, currentDate, item); err != nil {
				s.fail(bindingID, "state", "自动 PK 进度读取失败", err)
				return true
			}
		}
		item.date = currentDate
		item.needsInternal = true
		item.internalPetID = 0

		item.fatigueAt = time.Time{}
		item.lastStartAt = time.Time{}
	}
	state, err := LoadState(ctx, s.db, bindingID)
	if err != nil {
		s.fail(bindingID, "state", "自动 PK 状态读取失败", err)
		return true
	}
	hireInProgress := state.HirePK != nil && state.HirePK.Phase != "idle"
	if !hireInProgress && !item.manualHire && item.dailyFinished && (!item.dailyCompleted || (!config.HirePKEnabled && !item.manualBypass)) {
		return true
	}
	if item.inflight == nil && !hireInProgress && !item.manualHire && !item.manualBypass && !startTimeReached(config.StartTime, currentTime) {
		now := timeutil.Now()
		_, _ = s.db.ExecContext(ctx, `INSERT INTO pet_auto_pk_states (qq_binding_id, running, message, last_run_at, updated_at) VALUES (?, 1, ?, ?, ?) ON CONFLICT(qq_binding_id) DO UPDATE SET running = 1, message = excluded.message, last_run_at = excluded.last_run_at, updated_at = excluded.updated_at`, bindingID, fmt.Sprintf("等待自动 PK 开始时间 %s", config.StartTime), now, now)
		return true
	}
	selfID, err := strconv.ParseInt(qq, 10, 64)
	if err != nil {
		s.finish(bindingID, "账号无效，自动 PK 已停止", "invalid_qq")
		return false
	}
	var selfPetID string
	if err := s.db.QueryRowContext(ctx, "SELECT pet_id FROM pet_profiles WHERE qq_binding_id = ?", bindingID).Scan(&selfPetID); err != nil || strings.TrimSpace(selfPetID) == "" {
		s.fail(bindingID, "profile", "自身宠物资料不完整", err)
		return true
	}
	if item.inflight != nil {
		fight := item.inflight
		status, statusErr := s.client.GetPetPKStatus(ctx, selfID, fight.selfPetID, fight.storyID)
		if statusErr != nil {
			if fight.internal || fight.quiet {
				return true
			}
			s.recordWithPower(bindingID, "status", fight.opponentUserID, fight.opponentPetID, fight.opponentPower, false, "PK 状态查询失败", statusErr.Error())
			return true
		}
		if !fight.internal && !fight.quiet {
			s.recordWithPower(bindingID, "status", fight.opponentUserID, fight.opponentPetID, fight.opponentPower, true, "PK 状态查询成功", string(status))
		}

		if !fight.internal && s.guardSpotted(bindingID, fight, status) {
			s.finishDaily(bindingID, "PK对战检测到雇佣保镖，已停止以防金币支出", "pk_guard_blocked")
			item.dailyFinished = true
			item.inflight = nil
			return true
		}

		if findObjectKey(decode(status), "pk_battle") != nil {

			return true
		}
		settled, settleErr := s.client.SettlePetPK(s.pkGuard(ctx, bindingID), selfID, fight.selfPetID, fight.storyID)
		if settleErr != nil {
			if errors.Is(settleErr, mokant.ErrActionNotSent) {
				return true
			}

			item.inflight = nil
			if !fight.internal && !fight.quiet {
				s.recordWithPower(bindingID, "status", fight.opponentUserID, fight.opponentPetID, fight.opponentPower, false,
					"对战已被服务端终止（无法结算），已停止今日PK", "story_terminated")
			}
			s.finishDaily(bindingID, "对战已被服务端终止，无法结算，已停止PK", "story_terminated")
			item.dailyFinished = true
			return true
		}
		if !fight.internal && !fight.quiet {
			s.recordWithPower(bindingID, "settle", fight.opponentUserID, fight.opponentPetID, fight.opponentPower, true, summarizeSettleResult(settled), string(settled))
		}

		if !fight.internal && s.guardSpotted(bindingID, fight, settled) {
			s.finishDaily(bindingID, "PK对战检测到雇佣保镖，已停止以防金币支出", "pk_guard_blocked")
			item.dailyFinished = true
			item.inflight = nil
			return true
		}
		item.inflight = nil
		if fight.internal {
			return true
		}
		item.needsInternal = true
		state, err = LoadState(ctx, s.db, bindingID)
		if err != nil {
			s.fail(bindingID, "state", "自动 PK 状态读取失败", err)
			return true
		}
		if state.TodayStarts > 0 && state.TodayStarts%2 == 0 {
			s.runPetCare(ctx, bindingID, selfID)
		}

		return true
	}
	// 已经付费的对局先收尾。普通 PK 手动重试不能触发雇佣或插入另一场对局。
	if item.manualBypass && item.dailyCompleted && !hireInProgress && !(config.Enabled && config.HirePKEnabled) {
		item.dailyFinished, item.dailyCompleted = false, false
	}
	if !hireInProgress && !item.dailyFinished && state.TodayStarts >= config.TargetStarts {
		s.completeOrdinaryPK(bindingID, item, "今日普通 PK 已达到目标", "complete")
	}
	if hireInProgress || item.dailyCompleted || item.manualHire {
		if config.HirePKEnabled && !item.manualBypass {
			s.runHirePK(ctx, bindingID, selfID, selfPetID, config)
			if p, e := loadHirePKProgress(ctx, s.db, bindingID); e == nil && p != nil && (p.Phase == "blocked" || (p.Phase == "idle" && p.Completed >= 5)) {
				item.manualHire = false
			}
		}
		return true
	}
	var selfPower sql.NullInt64
	if err := s.db.QueryRowContext(ctx, "SELECT pk_power FROM pet_profiles WHERE qq_binding_id = ?", bindingID).Scan(&selfPower); err != nil || !selfPower.Valid {
		s.fail(bindingID, "profile", "自身宠物资料或战力不完整", err)
		return true
	}

	activitySeconds, activityErr := s.dailyActivitySeconds(ctx, bindingID)
	if activityErr == nil && activitySeconds >= pkFatigueActivitySeconds {
		s.log.Warn("PK 疲劳预检：当天累计活动已满8小时，确认疲劳",
			"binding_id", bindingID, "seconds", activitySeconds)
		s.finishDaily(bindingID, fmt.Sprintf("宠物今日累计学习/打工/冒险已满8小时（%d分钟），已停止PK", activitySeconds/60), "fatigued")
		item.dailyFinished = true
		return true
	}

	item.fatigueAt = time.Time{}

	if item.lastStartAt.IsZero() {
		if last, ok := s.lastSuccessfulStartAt(ctx, bindingID, currentDate); ok {
			item.lastStartAt = last
		}
	}
	if !item.lastStartAt.IsZero() {
		if elapsed := currentTime.Sub(item.lastStartAt); elapsed < pkStartInterval {
			remainSeconds := int64((pkStartInterval - elapsed).Seconds()) + 1
			now := timeutil.Now()
			waitMessage := fmt.Sprintf("距上一场PK未满10分钟，%d秒后开始下一场", remainSeconds)
			_, _ = s.db.ExecContext(ctx, `INSERT INTO pet_auto_pk_states (qq_binding_id, running, message, last_run_at, updated_at) VALUES (?, 1, ?, ?, ?) ON CONFLICT(qq_binding_id) DO UPDATE SET running = 1, message = excluded.message, last_run_at = excluded.last_run_at, updated_at = excluded.updated_at`, bindingID, waitMessage, now, now)
			return true
		}
	}
	if item.needsInternal {
		var targetID int64
		var targetQQ, targetPetID string
		err := s.db.QueryRowContext(ctx, `SELECT id, user_id, pet_id FROM pet_auto_pk_internal_pets WHERE id > ? ORDER BY id LIMIT 1`, item.internalPetID).Scan(&targetID, &targetQQ, &targetPetID)
		if errors.Is(err, sql.ErrNoRows) && item.internalPetID != 0 {
			err = s.db.QueryRowContext(ctx, `SELECT id, user_id, pet_id FROM pet_auto_pk_internal_pets ORDER BY id LIMIT 1`).Scan(&targetID, &targetQQ, &targetPetID)
		}
		if err == nil {
			item.internalPetID = targetID
			result, startErr := s.client.StartPetPK(s.pkGuard(ctx, bindingID), selfID, selfPetID, targetQQ, targetPetID)
			if startErr == nil {
				storyID := findString(result, "story_id")
				if storyID != "" {
					item.inflight = &inflight{opponentUserID: targetQQ, opponentPetID: targetPetID, storyID: storyID, selfPetID: selfPetID, internal: true}
					item.needsInternal = false
					item.lastStartAt = currentTime
					return true
				}
			}
			return true
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return true
		}
		item.needsInternal = false
	}
	candidates, err := s.loadFriendCandidates(ctx, bindingID)
	if err != nil {
		item.rounds = 0
		s.fail(bindingID, "candidates", "PK 好友候选读取失败", err)
		return true
	}
	mode := NormalizeOpponentMode(config.OpponentMode)
	candidates = filterCandidatesByMode(candidates, config)

	slog.Debug("自动 PK 候选读取完成", "binding_id", bindingID, "candidate_count", len(candidates), "mode", mode)

	if mode == PKOpponentRandom {

		rand.Shuffle(len(candidates), func(i, j int) { candidates[i], candidates[j] = candidates[j], candidates[i] })
	} else {
		candidates = rotateCandidates(candidates, state.LastOpponentUserID)
	}

	var scanErr error
scan:
	for _, candidate := range candidates {
		if candidate.Count >= dailyOpponentLimit {
			continue
		}
		if _, parseErr := strconv.ParseInt(candidate.UserID, 10, 64); parseErr != nil || strings.TrimSpace(candidate.PetID) == "" {
			continue
		}
		powerData, powerErr := s.client.GetPetPKPower(ctx, selfID, candidate.PetID)
		if powerErr != nil {
			scanErr = powerErr
			if isPKTransientError(powerErr.Error()) {
				break scan
			}

			if !strings.Contains(powerErr.Error(), "不属于本节点") {
				s.log.Debug("get opponent power failed", "error", powerErr, "opponent", candidate.UserID)
			}
			continue
		}
		power, ok := findNumber(decode(powerData), "power", "pk_power", "pet_power")
		if !ok || power <= 0 {
			scanErr = errors.New("好友战力数据不完整")
			continue
		}
		if !pkPowerAllowed(mode, selfPower.Int64, power) {
			continue
		}

		coinBefore, coinKnown := s.queryCoin(ctx, selfID, selfPetID)
		result, startErr := s.client.StartPetPK(s.pkGuard(ctx, bindingID), selfID, selfPetID, candidate.UserID, candidate.PetID)
		if startErr != nil {
			if errors.Is(startErr, mokant.ErrActionNotSent) {
				return true
			}
			msg := startErr.Error()
			switch {
			case isPKTransientError(msg):
				scanErr = startErr
				break scan
			case isPKHireGuardError(msg):

				s.blockOpponentForToday(ctx, bindingID, candidate.UserID)
				s.recordWithPower(bindingID, "skip", candidate.UserID, candidate.PetID, power, false, "对手需雇佣/不可挑战，已跳过", pkErrorSnippet(msg))
				continue
			case isPKSelfStateError(msg):

				s.remedySelfState(ctx, bindingID, selfID, selfPetID, msg)
				return true
			default:
				scanErr = startErr
				if !strings.Contains(msg, "不属于本节点") {
					s.recordWithPower(bindingID, "start", candidate.UserID, candidate.PetID, power, false, "PK start 失败", pkErrorSnippet(msg))
				}
				continue
			}
		}
		storyID := findString(result, "story_id")
		if storyID == "" {
			s.recordWithPower(bindingID, "start", candidate.UserID, candidate.PetID, power, false, "PK start 结果缺少 story_id", string(result))
			s.finishDaily(bindingID, "普通 PK 开局结果未确认，已暂停，请先在游戏中确认对局", "start_unconfirmed")
			item.dailyFinished = true
			return true
		}

		if guardUIN := pkBattleMyGuardUin(result); guardUIN != "" {
			s.blockOpponentForToday(ctx, bindingID, candidate.UserID)
			s.recordWithPower(bindingID, "start", candidate.UserID, candidate.PetID, power, false, "PK检测到保镖，已紧急停止今日自动PK", "guard_uin="+guardUIN)
			s.log.Error("PK returned a guard, halting daily auto-PK to avoid coin cost",
				"binding_id", bindingID, "opponent", candidate.UserID, "guard_uin", guardUIN)
			s.finishDaily(bindingID, "PK检测到雇佣保镖，已停止以防金币支出", "pk_guard_blocked")
			item.dailyFinished = true
			return true
		}

		if coinKnown {
			if coinAfter, afterOK := s.queryCoin(ctx, selfID, selfPetID); afterOK && coinAfter < coinBefore {
				s.blockOpponentForToday(ctx, bindingID, candidate.UserID)
				s.recordWithPower(bindingID, "start", candidate.UserID, candidate.PetID, power, false,
					"PK开局后金币减少，疑似被服务端扣费，已紧急停止今日自动PK",
					fmt.Sprintf("coin_before=%d coin_after=%d", coinBefore, coinAfter))
				s.log.Error("PK decreased coins despite empty guard slot, halting daily auto-PK",
					"binding_id", bindingID, "opponent", candidate.UserID, "before", coinBefore, "after", coinAfter)
				s.finishDaily(bindingID, "PK开局检测到金币支出，已停止以防继续扣费", "pk_coin_blocked")
				item.dailyFinished = true
				return true
			}
		}
		if _, updateErr := s.recordSuccessfulStart(ctx, bindingID, candidate.UserID); updateErr != nil {
			s.fail(bindingID, "start_save", "PK start 已成功但状态保存失败", updateErr)
			return true
		}
		item.rounds = 0
		item.inflight = &inflight{
			opponentUserID: candidate.UserID, opponentPetID: candidate.PetID, opponentPower: power,
			selfFinalPower: selfPower.Int64, opponentFinalPower: power, storyID: storyID, selfPetID: selfPetID,
		}
		item.lastStartAt = currentTime
		details := fmt.Sprintf("story_id=%s self_final_power=%d opponent_final_power=%d response=%s", storyID, selfPower.Int64, power, string(result))
		s.recordWithPower(bindingID, "start", candidate.UserID, candidate.PetID, power, true, "PK start 成功", details)
		return true
	}
	// 查询或开局出错不能证明没有对手，避免把异常当成转入付费流程的依据。
	if scanErr != nil {
		item.rounds = 0
		const message = "普通 PK 检查未完成，稍后重试"
		if state.Message != message || state.LastError != scanErr.Error() {
			s.fail(bindingID, "candidates", message, scanErr)
		}
		return true
	}
	item.rounds++
	if item.rounds < 3 {
		return true
	}
	s.completeOrdinaryPK(bindingID, item, pkExhaustedMessage(mode), "exhausted")
	return true
}

func (s *Scheduler) completeOrdinaryPK(bindingID int64, item *worker, message, action string) {
	s.finishDaily(bindingID, message, action)
	item.dailyFinished, item.dailyCompleted = true, true
}

// 重启时恢复当天普通 PK 的最后结果。雇佣、召回和状态查询日志不改变这个结果。
func (s *Scheduler) restoreOrdinaryPK(ctx context.Context, bindingID int64, day string, item *worker) error {
	var action string
	err := s.db.QueryRowContext(ctx, `SELECT action FROM pet_auto_pk_logs
		WHERE qq_binding_id = ? AND substr(created_at, 1, 10) = ? AND success = 1
		AND action IN ('start','settle','complete','exhausted','pk_guard_blocked','pk_coin_blocked','fatigued','story_terminated','start_unconfirmed')
		ORDER BY id DESC LIMIT 1`, bindingID, day).Scan(&action)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	switch action {
	case "complete", "exhausted":
		item.dailyFinished, item.dailyCompleted = true, true
	case "settle":
		// 已结算，继续由普通调度器检查目标或下一位对手。
	case "start":
		s.finishDaily(bindingID, "上次普通 PK 未确认结算，已暂停，请先在游戏中确认对局", "start_unconfirmed")
		item.dailyFinished = true
	default:
		item.dailyFinished = true
	}
	return nil
}

func filterCandidatesByMode(items []candidate, config Config) []candidate {
	if NormalizeOpponentMode(config.OpponentMode) != PKOpponentSpecified {
		return items
	}
	allowed := make(map[string]bool, len(config.OpponentWhitelist))
	for _, qq := range NormalizeOpponentWhitelist(config.OpponentWhitelist) {
		allowed[qq] = true
	}
	out := make([]candidate, 0, len(items))
	for _, item := range items {
		if allowed[item.UserID] {
			out = append(out, item)
		}
	}
	return out
}

func pkPowerAllowed(mode string, selfPower, opponentPower int64) bool {
	switch NormalizeOpponentMode(mode) {
	case PKOpponentLower:
		return selfPower > opponentPower
	case PKOpponentSpecified, PKOpponentRandom:
		return true
	default:
		return selfPower*100 >= opponentPower*pkSafePowerMargin
	}
}

func pkExhaustedMessage(mode string) string {
	switch NormalizeOpponentMode(mode) {
	case PKOpponentSpecified:
		return "好友PK完成（指定好友里暂无可打对象，请检查名单或战力）"
	case PKOpponentLower:
		return "好友PK完成（没有战力比自己低的好友）"
	case PKOpponentRandom:
		return "好友PK完成（本轮没有可选好友）"
	default:
		return "好友PK完成（暂无可免费碾压的好友）"
	}
}

const hireRecallThreshold int64 = 75

func isHiredByOther(raw json.RawMessage, qq string) bool {
	activity := strings.ToLower(strings.TrimSpace(findString(raw, "activity")))
	if activity != "" && activity != "work" && activity != "打工" {
		return false
	}
	root := decode(raw)
	role, _ := findObjectKey(root, "hire_role").(string)
	role = strings.ToLower(strings.TrimSpace(role))
	hired, _ := findObjectKey(root, "hired").(bool)
	if role != "" {
		if role != "hired" {
			return false
		}
	} else if !hired {
		return false
	}
	if partner, ok := findObjectKey(root, "partner").(map[string]any); ok {
		if value, exists := partner["uin"]; exists {
			uin := strings.TrimSpace(fmt.Sprint(value))
			if uin != "" && uin != "0" && uin == qq {
				return false
			}
		}
	}
	return true
}

func (s *Scheduler) runHireRecallOnce(ctx context.Context, bindingID int64, qq string, state *HireRecallState) time.Duration {
	config, err := LoadConfig(ctx, s.db, bindingID)
	if err != nil {

		return hireRecallDuration(Config{})
	}
	duration := hireRecallDuration(config)

	if !hireRecallWanted(config) {
		return duration
	}

	if !s.botOnline(ctx, qq) {
		return duration
	}
	s.checkHireRecall(ctx, bindingID, qq, config, state)
	return duration
}

func (s *Scheduler) checkHireRecall(ctx context.Context, bindingID int64, qq string, config Config, state *HireRecallState) bool {
	if !config.RecallOnHire && !config.RecallOnHire75 {
		return false
	}
	selfID, err := strconv.ParseInt(qq, 10, 64)
	if err != nil {
		return false
	}
	var petID string
	if err := s.db.QueryRowContext(ctx, "SELECT pet_id FROM pet_profiles WHERE qq_binding_id = ?", bindingID).Scan(&petID); err != nil || strings.TrimSpace(petID) == "" {

		return true
	}
	raw, err := s.client.GetPetStatus(ctx, selfID, petID)
	if err != nil {

		return true
	}
	w := s.workerFor(bindingID)
	if state == nil && w != nil {
		state = w.hireState
	}
	if state == nil {
		state = newHireRecallState()
	}

	if _, working := parseHireActivity(raw); !working {
		if w != nil {
			w.hireLogged = false
		}
		return true
	}
	info, confirmed, notice, _ := s.handleHireActivity(ctx, bindingID, selfID, state, raw, qq)

	if w != nil && !confirmed && info.Activity != "work" && info.Activity != "打工" {
		w.hireLogged = false
	}
	if !confirmed || strings.TrimSpace(info.StoryID) == "" || state.recalled[info.StoryID] {
		return true
	}
	progress, hasProgress := hireProgress(info)

	if state.detectedStory != info.StoryID {
		s.recordHireDetectedNotice(bindingID, info.StoryID, notice, progress)
		state.detectedStory = info.StoryID
	}
	if w != nil {
		w.hireLogged = true
	}

	if config.RecallOnHire {
		if s.executeHireRecall(ctx, bindingID, selfID, petID, info.StoryID, "雇佣即召回（冲榜）") {
			state.recalled[info.StoryID] = true
		}
		return true
	}

	if hasProgress && progress >= hireRecallThreshold {
		if s.executeHireRecall(ctx, bindingID, selfID, petID, info.StoryID, fmt.Sprintf("达到75%%状态召回（当前进度%d%%）", progress)) {
			state.recalled[info.StoryID] = true
		}
	}
	return true
}

func (s *Scheduler) recordHireDetectedNotice(bindingID int64, storyID string, notice *mokant.HiredNotice, progress int64) {
	employer := ""
	if notice != nil {
		employer = notice.Employer
	}
	message := fmt.Sprintf("检测到被雇佣：雇主%s，当前进度%d%%", employer, progress)
	details := fmt.Sprintf("story_id=%s employer=%s notice_at=%d", storyID, employer, noticeAt(notice))
	s.record(bindingID, "hire_detected", "", "", true, message, details)
}

func noticeAt(n *mokant.HiredNotice) int64 {
	if n == nil {
		return 0
	}
	return n.AtMillis
}

func (s *Scheduler) executeHireRecall(ctx context.Context, bindingID, selfID int64, petID, storyID, reason string) bool {
	if scoped, ok := s.client.(interface {
		WithPetStateFlow(context.Context, int64, func(context.Context) error) error
	}); ok {
		sent := false
		_ = scoped.WithPetStateFlow(ctx, selfID, func(flow context.Context) error {

			raw, err := s.client.GetPetStatus(flow, selfID, petID)
			if err != nil {
				return err
			}
			info, working := parseHireActivity(raw)
			if !working || info.StoryID != storyID {
				return nil
			}
			cfg, err := LoadConfig(flow, s.db, bindingID)
			if err != nil {
				return err
			}
			progress, hasProgress := hireProgress(info)
			atThreshold := hasProgress && progress >= hireRecallThreshold
			if !cfg.RecallOnHire && (!cfg.RecallOnHire75 || !atThreshold) {
				return nil
			}
			send := mokant.WithActionGuard(flow, bindingID, func(ctx context.Context) bool {
				return s.recallAllowed(ctx, bindingID, atThreshold)
			})
			sent = s.executeHireRecallFlow(send, bindingID, selfID, petID, storyID, reason)
			return nil
		})
		return sent
	}
	return s.executeHireRecallFlow(ctx, bindingID, selfID, petID, storyID, reason)
}

func (s *Scheduler) executeHireRecallFlow(ctx context.Context, bindingID, selfID int64, petID, storyID, reason string) bool {
	raw, err := s.client.RecallPet(ctx, selfID, petID, storyID)
	if err != nil {
		if errors.Is(err, mokant.ErrActionNotSent) {
			return false
		}
		s.record(bindingID, "hire_recall", "", petID, false, "自动召回失败："+err.Error(), reason)
		return false
	}
	s.record(bindingID, "hire_recall", "", petID, true, "检测到被雇佣，已自动召回："+reason, string(raw))
	return true
}

func (s *Scheduler) loadFriendCandidates(ctx context.Context, bindingID int64) ([]candidate, error) {
	today := timeutil.Current().Format("2006-01-02")
	rows, err := s.db.QueryContext(ctx, `SELECT f.id, f.friend_qq, f.pet_id, COALESCE(d.start_count, 0)
		FROM qq_friends f
		LEFT JOIN pet_auto_pk_daily_opponents d ON d.qq_binding_id = ? AND d.opponent_user_id = f.friend_qq AND d.run_date = ?
		WHERE f.qq_binding_id = ? AND f.has_pet = 1 AND f.pet_id != ''
		ORDER BY f.id`, bindingID, today, bindingID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]candidate, 0)
	for rows.Next() {
		var item candidate
		if err := rows.Scan(&item.ID, &item.UserID, &item.PetID, &item.Count); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func rotateCandidates(items []candidate, last string) []candidate {
	if len(items) < 2 || last == "" {
		return items
	}
	index := len(items)
	for i := range items {
		if items[i].UserID == last {
			index = i
			break
		}
	}
	if index >= len(items) || items[index].UserID != last {
		return items
	}
	rotated := append([]candidate{}, items[index+1:]...)
	return append(rotated, items[:index+1]...)
}

func (s *Scheduler) botOnline(ctx context.Context, qq string) bool {
	var manualOffline bool
	if s.db.QueryRowContext(ctx, `SELECT manual_offline FROM qq_bindings WHERE qq_number=?`, qq).Scan(&manualOffline) != nil || manualOffline {
		return false
	}
	selfID, err := strconv.ParseInt(qq, 10, 64)
	if err != nil {
		return false
	}
	status, _, ok := s.client.CachedBotStatus(selfID)
	if !ok {
		return false
	}
	return status == 1
}

const defaultPKStartTime = "01:00"

func NormalizeStartTime(value string) string {
	if parsed, err := time.Parse("15:04", strings.TrimSpace(value)); err == nil {
		return parsed.Format("15:04")
	}
	return defaultPKStartTime
}

func startTimeReached(value string, now time.Time) bool {
	parsed, err := time.Parse("15:04", NormalizeStartTime(value))
	if err != nil {
		return false
	}
	minutes := now.Hour()*60 + now.Minute()
	return minutes >= parsed.Hour()*60+parsed.Minute()
}

func effectivePower(power, ownType, opponentType int64) int64 {
	if (ownType == 1 && opponentType == 2) || (ownType == 2 && opponentType == 3) || (ownType == 3 && opponentType == 1) {
		return power * 12 / 10
	}
	return power
}

func decode(data []byte) any {
	data = bytes.TrimPrefix(bytes.TrimSpace(data), []byte{0xef, 0xbb, 0xbf})
	var value any
	if json.Unmarshal(data, &value) != nil {
		return nil
	}
	for i := 0; i < 2; i++ {
		text, ok := value.(string)
		if !ok || json.Unmarshal([]byte(text), &value) != nil {
			break
		}
	}
	return value
}

func findNumber(value any, keys ...string) (int64, bool) {
	keySet := make(map[string]bool, len(keys))
	for _, key := range keys {
		keySet[key] = true
	}
	var walk func(any) (int64, bool)
	walk = func(item any) (int64, bool) {
		switch typed := item.(type) {
		case map[string]any:
			for key, child := range typed {
				if keySet[key] {
					switch number := child.(type) {
					case float64:
						return int64(number), true
					case json.Number:
						parsed, err := number.Int64()
						return parsed, err == nil
					}
				}
			}
			for _, child := range typed {
				if found, ok := walk(child); ok {
					return found, true
				}
			}
		case []any:
			for _, child := range typed {
				if found, ok := walk(child); ok {
					return found, true
				}
			}
		}
		return 0, false
	}
	return walk(value)
}

func (s *Scheduler) dailyActivitySeconds(ctx context.Context, bindingID int64) (int64, error) {
	var school, work, adventure sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT
		COALESCE(school_duration_executed, 0),
		COALESCE(work_duration_executed, 0),
		COALESCE(adventure_duration_executed, 0)
		FROM pet_auto_control_configs WHERE qq_binding_id = ?`, bindingID).Scan(&school, &work, &adventure)
	if err != nil {
		return 0, err
	}
	return school.Int64 + work.Int64 + adventure.Int64, nil
}

func findString(data []byte, key string) string {
	var walk func(any) string
	walk = func(item any) string {
		switch typed := item.(type) {
		case map[string]any:
			if text, ok := typed[key].(string); ok {
				return strings.TrimSpace(text)
			}
			for _, child := range typed {
				if found := walk(child); found != "" {
					return found
				}
			}
		case []any:
			for _, child := range typed {
				if found := walk(child); found != "" {
					return found
				}
			}
		}
		return ""
	}
	return walk(decode(data))
}

func findItemStock(data []byte, name string) (int64, bool) {
	return findItemStockValue(decode(data), strings.TrimSpace(name))
}

func findItemStockByID(data []byte, itemID, idKey string) (int64, bool) {
	if strings.TrimSpace(itemID) == "" {
		return 0, false
	}
	return findItemStockByIDValue(decode(data), strings.TrimSpace(itemID), idKey)
}

func findItemStockByIDValue(value any, itemID, idKey string) (int64, bool) {
	if object, ok := value.(map[string]any); ok {
		matched := false
		switch id := object[idKey].(type) {
		case string:
			matched = strings.TrimSpace(id) == itemID
		case float64:
			matched = strconv.FormatInt(int64(id), 10) == itemID
		}
		if matched {
			for _, key := range []string{"stock", "count", "quantity", "balance", "amount", "num"} {
				if number, ok := stockNumber(object[key]); ok {
					return int64(number), true
				}
			}
		}
		for _, child := range object {
			if stock, found := findItemStockByIDValue(child, itemID, idKey); found {
				return stock, true
			}
		}
	}
	if items, ok := value.([]any); ok {
		for _, child := range items {
			if stock, found := findItemStockByIDValue(child, itemID, idKey); found {
				return stock, true
			}
		}
	}
	return 0, false
}

func findItemID(data []byte, name, idKey string) string {
	var walk func(any) string
	walk = func(item any) string {
		switch typed := item.(type) {
		case map[string]any:
			if itemName, _ := typed["name"].(string); strings.TrimSpace(itemName) == strings.TrimSpace(name) {
				switch id := typed[idKey].(type) {
				case string:
					return strings.TrimSpace(id)
				case float64:
					return strconv.FormatInt(int64(id), 10)
				}
			}
			for _, child := range typed {
				if found := walk(child); found != "" {
					return found
				}
			}
		case []any:
			for _, child := range typed {
				if found := walk(child); found != "" {
					return found
				}
			}
		}
		return ""
	}
	return walk(decode(data))
}

func findItemStockValue(value any, name string) (int64, bool) {
	if object, ok := value.(map[string]any); ok {
		itemName := ""
		for _, key := range []string{"name", "food_name", "item_name", "title"} {
			if text, ok := object[key].(string); ok {
				itemName = strings.TrimSpace(text)
				break
			}
		}
		if itemName == name {
			for _, key := range []string{"stock", "count", "quantity", "balance", "amount", "num"} {
				if number, ok := stockNumber(object[key]); ok {
					return int64(number), true
				}
			}
		}
		for _, child := range object {
			if stock, found := findItemStockValue(child, name); found {
				return stock, true
			}
		}
	}
	if items, ok := value.([]any); ok {
		for _, child := range items {
			if stock, found := findItemStockValue(child, name); found {
				return stock, true
			}
		}
	}
	return 0, false
}

func stockNumber(value any) (float64, bool) {
	switch number := value.(type) {
	case float64:
		return number, true
	case json.Number:
		result, err := number.Float64()
		return result, err == nil
	case string:
		result, err := strconv.ParseFloat(number, 64)
		return result, err == nil
	default:
		return 0, false
	}
}

func (s *Scheduler) runPetCare(ctx context.Context, bindingID, selfID int64) {
	const food = "饼干"
	const bathItem = "香皂片"

	var petID string
	if err := s.db.QueryRowContext(ctx, "SELECT pet_id FROM pet_profiles WHERE qq_binding_id = ?", bindingID).Scan(&petID); err != nil || strings.TrimSpace(petID) == "" {
		details := "pet_id 为空"
		if err != nil {
			details = err.Error()
		}
		s.record(bindingID, "care_feed", "", food, false, "自动喂食失败：宠物资料中未找到 pet_id", details)
	} else {
		s.feedPet(ctx, bindingID, selfID, petID, food)
	}
	s.bathePet(ctx, bindingID, selfID, petID, bathItem)
}

func (s *Scheduler) feedPet(ctx context.Context, bindingID, selfID int64, petID, food string) {
	if !s.careAllowed(ctx, bindingID, true) {
		return
	}
	send := mokant.WithActionGuard(ctx, bindingID, func(ctx context.Context) bool {
		return s.careAllowed(ctx, bindingID, true)
	})

	inventory, err := s.client.GetFeedTimesInfo(ctx, selfID, petID)
	if err != nil {
		s.record(bindingID, "care_feed", "", food, false, "自动喂食失败：食物库存读取失败", err.Error())
		return
	}
	foodID := findItemID(inventory, food, "food_id")
	stock, found := findItemStock(inventory, food)
	if !found || foodID == "" {
		if shop, shopErr := s.client.GetFoodShop(ctx, selfID, petID); shopErr == nil {
			if id := findItemID(shop, food, "food_id"); id != "" {
				foodID = id
				if !found {
					stock, found = 0, true
				}
			}
		}
	}
	if foodID == "" {
		s.record(bindingID, "care_feed", "", food, false, "自动喂食失败：食物库存中未找到 food_id", string(inventory))
		return
	}
	if !found || stock < 1 {
		bought, buyErr := s.client.BuyFood(send, selfID, petID, foodID, 10)
		if buyErr != nil {
			s.record(bindingID, "care_buy_food", "", food, false, "自动购买食物失败，已跳过本次喂食", buyErr.Error())
			return
		}
		s.record(bindingID, "care_buy_food", "", food, true, "食物库存不足，已自动购买 10 个饼干", string(bought))
	}
	fed, err := s.client.FeedPet(send, selfID, petID, foodID)
	message := "已自动使用饼干喂食"
	if err != nil {
		message = "自动喂食失败：" + err.Error()
	}
	s.record(bindingID, "care_feed", "", food, err == nil, message, string(fed))
}

func (s *Scheduler) bathePet(ctx context.Context, bindingID, selfID int64, petID, item string) {
	if !s.careAllowed(ctx, bindingID, false) {
		return
	}
	send := mokant.WithActionGuard(ctx, bindingID, func(ctx context.Context) bool {
		return s.careAllowed(ctx, bindingID, false)
	})
	catalog, catalogErr := s.client.GetPetBathCatalog(ctx, selfID)
	if catalogErr != nil {
		s.record(bindingID, "care_bathe", "", item, false, "自动洗护失败：洗护目录读取失败", catalogErr.Error())
		return
	}
	itemID := findItemID(catalog, item, "item_id")
	if itemID == "" {
		s.record(bindingID, "care_bathe", "", item, false, "自动洗护失败：洗护目录中未找到 item_id", string(catalog))
		return
	}
	inventory, err := s.client.GetPetBathInventory(ctx, selfID)
	if err != nil {
		s.record(bindingID, "care_bathe", "", item, false, "自动洗护失败：洗护用品库存读取失败", err.Error())
		return
	}

	stock, found := findItemStockByID(inventory, itemID, "item_id")
	if !found {
		s.record(bindingID, "care_bathe", "", item, false, "自动洗护失败：洗护库存中未找到该 item_id", string(inventory))
		return
	}
	if stock < 1 {
		bought, buyErr := s.client.BuyPetBathItem(send, selfID, petID, itemID, 10)
		if buyErr != nil {
			s.record(bindingID, "care_buy_bath", "", item, false, "自动购买洗护用品失败，已跳过本次洗护", buyErr.Error())
			return
		}
		s.record(bindingID, "care_buy_bath", "", item, true, "洗护用品库存不足，已自动购买 10 个香皂片", string(bought))
	}
	bathed, err := s.client.BathePet(send, selfID, petID, itemID, 1)
	message := "已自动使用香皂片洗护"
	if err != nil {
		message = "自动洗护失败：" + err.Error()
	}
	s.record(bindingID, "care_bathe", "", item, err == nil, message, string(bathed))
}

func (s *Scheduler) remedySelfState(ctx context.Context, bindingID, selfID int64, petID, msg string) {
	if strings.TrimSpace(petID) == "" {
		return
	}
	switch pkCodeFromError(msg) {
	case "135065":
		s.bathePet(ctx, bindingID, selfID, petID, "香皂片")
	case "135051":
		s.feedPet(ctx, bindingID, selfID, petID, "饼干")
	}
}

func (s *Scheduler) lastSuccessfulStartAt(ctx context.Context, bindingID int64, today string) (time.Time, bool) {
	var createdAt string
	err := s.db.QueryRowContext(ctx, `SELECT created_at FROM pet_auto_pk_logs
		WHERE qq_binding_id = ? AND action = 'start' AND success = 1 AND substr(created_at, 1, 10) = ?
		ORDER BY id DESC LIMIT 1`, bindingID, today).Scan(&createdAt)
	if err != nil {
		return time.Time{}, false
	}
	parsed, parseErr := time.Parse(time.RFC3339, createdAt)
	if parseErr != nil {
		return time.Time{}, false
	}
	return parsed, true
}

func (s *Scheduler) recordSuccessfulStart(ctx context.Context, bindingID int64, opponentUserID string) (int64, error) {
	today, now := timeutil.Current().Format("2006-01-02"), timeutil.Now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO pet_auto_pk_daily_opponents (qq_binding_id, opponent_user_id, run_date, start_count, updated_at) VALUES (?, ?, ?, 1, ?) ON CONFLICT(qq_binding_id, opponent_user_id, run_date) DO UPDATE SET start_count = start_count + 1, updated_at = excluded.updated_at`, bindingID, opponentUserID, today, now); err != nil {
		return 0, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO pet_auto_pk_states (qq_binding_id, running, successful_starts, last_opponent_user_id, message, last_run_at, updated_at) VALUES (?, 1, 1, ?, 'PK start 成功', ?, ?) ON CONFLICT(qq_binding_id) DO UPDATE SET running = 1, successful_starts = successful_starts + 1, last_opponent_user_id = excluded.last_opponent_user_id, message = excluded.message, last_error = '', last_run_at = excluded.last_run_at, updated_at = excluded.updated_at`, bindingID, opponentUserID, now, now); err != nil {
		return 0, err
	}
	var starts int64
	if err = tx.QueryRowContext(ctx, "SELECT successful_starts FROM pet_auto_pk_states WHERE qq_binding_id = ?", bindingID).Scan(&starts); err != nil {
		return 0, err
	}
	return starts, tx.Commit()
}

func (s *Scheduler) blockOpponentForToday(ctx context.Context, bindingID int64, opponentUserID string) {
	today, now := timeutil.Current().Format("2006-01-02"), timeutil.Now()
	_, _ = s.db.ExecContext(ctx, `INSERT INTO pet_auto_pk_daily_opponents (qq_binding_id, opponent_user_id, run_date, start_count, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(qq_binding_id, opponent_user_id, run_date) DO UPDATE SET start_count = MAX(start_count, excluded.start_count), updated_at = excluded.updated_at`,
		bindingID, opponentUserID, today, dailyOpponentLimit, now)
}

var pkCodeRe = regexp.MustCompile(`(?:errorCode=|code=)(\d+)`)

func pkCodeFromError(msg string) string {
	matches := pkCodeRe.FindAllStringSubmatch(msg, -1)
	if len(matches) == 0 {
		return ""
	}
	return matches[len(matches)-1][1]
}

func isPKHireGuardError(msg string) bool {
	if pkHireGuardCodes[pkCodeFromError(msg)] {
		return true
	}

	return strings.Contains(msg, "雇佣") || strings.Contains(msg, "保镖") || strings.Contains(msg, "金币")
}

func isPKTransientError(msg string) bool {
	if pkTransientCodes[pkCodeFromError(msg)] {
		return true
	}
	if pkCodeFromError(msg) == "0" {
		return true
	}
	return strings.Contains(msg, "不属于本节点") ||
		strings.Contains(msg, "超时") || strings.Contains(strings.ToLower(msg), "timeout") ||
		strings.Contains(msg, "连接") || strings.Contains(strings.ToLower(msg), "connection")
}

func isPKSelfStateError(msg string) bool {
	return pkSelfStateCodes[pkCodeFromError(msg)]
}

func pkErrorSnippet(msg string) string {
	msg = strings.TrimSpace(msg)
	if len(msg) > 300 {
		return msg[:300]
	}
	return msg
}

func pkBattleMyGuardUin(data []byte) string {
	root := decode(data)
	battle, ok := findObjectKey(root, "pk_battle").(map[string]any)
	if !ok {
		return ""
	}
	slot, ok := battle["field_3"].(map[string]any)
	if !ok {
		return ""
	}
	inner, ok := slot["field_7"].(map[string]any)
	if !ok {
		return ""
	}
	uin, _ := inner["field_2"].(string)
	uin = strings.TrimSpace(uin)
	if uin == "0" {
		return ""
	}
	return uin
}

func parsePBVarintField(buf []byte, field int) (int64, bool) {
	i := 0
	for i < len(buf) {
		tag := buf[i]
		f := int(tag >> 3)
		wt := int(tag & 7)
		i++
		switch wt {
		case 0:
			var val int64
			for shift := 0; ; shift += 7 {
				if i >= len(buf) {
					return 0, false
				}
				v := buf[i]
				i++
				val |= int64(v&0x7f) << shift
				if v&0x80 == 0 {
					break
				}
			}
			if f == field {
				return val, true
			}
		case 1:
			i += 8
		case 2:
			ln := 0
			for shift := 0; ; shift += 7 {
				if i >= len(buf) {
					return 0, false
				}
				v := buf[i]
				i++
				ln |= int(v&0x7f) << shift
				if v&0x80 == 0 {
					break
				}
			}
			i += ln
		case 5:
			i += 4
		default:
			return 0, false
		}
	}
	return 0, false
}

func coinFromMetrics(data []byte) (int64, bool) {
	root := decode(data)
	resp, _ := findObjectKey(root, "response").(map[string]any)
	if resp == nil {
		return 0, false
	}
	items, _ := resp["items"].([]any)
	for _, it := range items {
		entry, _ := it.(map[string]any)
		switch mt := entry["msg_type"].(type) {
		case float64:
			if int(mt) != 5 {
				continue
			}
		case json.Number:
			if n, _ := mt.Int64(); n != 5 {
				continue
			}
		default:
			continue
		}
		payload, _ := entry["payload"].(string)
		raw, err := base64.StdEncoding.DecodeString(payload)
		if err != nil {
			continue
		}
		if v, ok := parsePBVarintField(raw, 1); ok {
			return v, true
		}
	}
	return 0, false
}

func (s *Scheduler) queryCoin(ctx context.Context, selfID int64, petID string) (int64, bool) {
	metrics, err := s.client.GetPetNumericMetrics(ctx, selfID, petID, []int{5})
	if err != nil {
		return 0, false
	}
	return coinFromMetrics(metrics)
}

func findObjectKey(value any, key string) any {
	switch typed := value.(type) {
	case map[string]any:
		if child, ok := typed[key]; ok {
			return child
		}
		for _, child := range typed {
			if found := findObjectKey(child, key); found != nil {
				return found
			}
		}
	case []any:
		for _, child := range typed {
			if found := findObjectKey(child, key); found != nil {
				return found
			}
		}
	}
	return nil
}

func (s *Scheduler) guardSpotted(bindingID int64, fight *inflight, data []byte) bool {
	guardUIN := pkBattleMyGuardUin(data)
	if guardUIN == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.blockOpponentForToday(ctx, bindingID, fight.opponentUserID)
	s.recordWithPower(bindingID, "guard", fight.opponentUserID, fight.opponentPetID, fight.opponentPower, false,
		"PK对战检测到雇佣保镖，已紧急停止今日自动PK", "guard_uin="+guardUIN)
	s.log.Error("PK battle used a guard, halting daily auto-PK to avoid coin cost",
		"binding_id", bindingID, "opponent", fight.opponentUserID, "guard_uin", guardUIN)
	return true
}

func (s *Scheduler) finish(bindingID int64, message, action string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	now := timeutil.Now()
	_, err := s.db.ExecContext(ctx, "UPDATE pet_auto_pk_configs SET enabled = 0, updated_at = ? WHERE qq_binding_id = ?", now, bindingID)
	if err == nil {
		_, err = s.db.ExecContext(ctx, `INSERT INTO pet_auto_pk_states (qq_binding_id, running, message, last_run_at, updated_at) VALUES (?, 0, ?, ?, ?) ON CONFLICT(qq_binding_id) DO UPDATE SET running = 0, message = excluded.message, last_error = '', last_run_at = excluded.last_run_at, updated_at = excluded.updated_at`, bindingID, message, now, now)
	}
	if err != nil {
		s.log.Error("自动 PK 停止状态保存失败", "binding_id", bindingID, "error", err)
	}
	s.record(bindingID, action, "", "", true, message, "")
}

func (s *Scheduler) finishDaily(bindingID int64, message, action string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	now := timeutil.Now()
	_, err := s.db.ExecContext(ctx, `INSERT INTO pet_auto_pk_states (qq_binding_id, running, message, last_run_at, updated_at) VALUES (?, 1, ?, ?, ?) ON CONFLICT(qq_binding_id) DO UPDATE SET running = 1, message = excluded.message, last_error = '', last_run_at = excluded.last_run_at, updated_at = excluded.updated_at`, bindingID, message, now, now)
	if err != nil {
		s.log.Error("自动 PK 今日完成状态保存失败", "binding_id", bindingID, "error", err)
	}
	s.record(bindingID, action, "", "", true, message, "")
}

func (s *Scheduler) fail(bindingID int64, action, message string, err error) {
	details := ""
	if err != nil {
		details = err.Error()
	}
	now := timeutil.Now()
	_, _ = s.db.Exec(`INSERT INTO pet_auto_pk_states (qq_binding_id, running, message, last_error, last_run_at, updated_at) VALUES (?, 1, ?, ?, ?, ?) ON CONFLICT(qq_binding_id) DO UPDATE SET running = 1, message = excluded.message, last_error = excluded.last_error, last_run_at = excluded.last_run_at, updated_at = excluded.updated_at`, bindingID, message, details, now, now)
	s.record(bindingID, action, "", "", false, message, details)
}

func (s *Scheduler) record(bindingID int64, action, opponentUserID, opponentPetID string, success bool, message, details string) {
	s.recordWithPower(bindingID, action, opponentUserID, opponentPetID, 0, success, message, details)
}

func (s *Scheduler) recordWithPower(bindingID int64, action, opponentUserID, opponentPetID string, opponentPower int64, success bool, message, details string) {
	if strings.TrimSpace(opponentUserID) == "" {
		opponentUserID = "0"
	}
	_, err := s.db.Exec("INSERT INTO pet_auto_pk_logs (qq_binding_id, action, opponent_user_id, opponent_pet_id, opponent_power, success, message, details, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)", bindingID, action, opponentUserID, opponentPetID, opponentPower, boolInt(success), message, details, timeutil.Now())
	if err != nil {
		s.log.Error("自动 PK 日志保存失败", "binding_id", bindingID, "error", err)
	}
}

type settleResultFrame struct {
	Data struct {
		Response struct {
			Field1 struct {
				Field1 struct {
					Field1 string `json:"field_1"`
				} `json:"field_1"`
				Field3 struct {
					Field1 []struct {
						Field2 string `json:"field_2"`
						Field3 int64  `json:"field_3"`
					} `json:"field_1"`
				} `json:"field_3"`
				Field4 struct {
					Field1 struct {
						Field1 string `json:"field_1"`
						Field2 string `json:"field_2"`
						Field3 string `json:"field_3"`
					} `json:"field_1"`
				} `json:"field_4"`
				Field12 string `json:"field_12"`
			} `json:"field_1"`
		} `json:"response"`
	} `json:"data"`
}

func summarizeSettleResult(data []byte) string {

	var flat struct {
		Submitted *bool `json:"submitted"`
	}
	if json.Unmarshal(data, &flat) == nil && flat.Submitted != nil {
		if *flat.Submitted {
			return "PK 已结算（服务端未返回胜负明细）"
		}
		return "PK 结算未被受理"
	}
	var frame settleResultFrame
	if err := json.Unmarshal(data, &frame); err != nil {
		return "PK 结算成功"
	}
	f := frame.Data.Response.Field1

	outcome := "不敌"
	if strings.Contains(f.Field1.Field1, "胜利") || strings.Contains(f.Field1.Field1, "赢") {
		outcome = "战胜"
	}

	opp := f.Field4.Field1
	oppName := strings.TrimSpace(opp.Field3)
	if oppName == "" {
		oppName = strings.TrimSpace(opp.Field1)
	}
	if oppName == "" {
		oppName = "对手"
	}
	head := outcome + " " + oppName
	if qq := strings.TrimSpace(opp.Field2); qq != "" {
		head += "（" + qq + "）"
	}

	var parts []string
	for _, r := range f.Field3.Field1 {
		if name := strings.TrimSpace(r.Field2); name != "" {
			parts = append(parts, fmt.Sprintf("%s%+d", name, r.Field3))
		}
	}
	var reward string
	switch {
	case len(parts) > 0:
		reward = "获得 " + strings.Join(parts, "、")
	case strings.TrimSpace(f.Field12) != "":
		reward = f.Field12
	default:
		reward = "本次未获得奖励"
	}
	return head + "｜" + reward
}

func LoadConfig(ctx context.Context, db database.Store, bindingID int64) (Config, error) {
	var config Config
	var enabled, recallOnHire, recallOnHire75 int
	var whitelistJSON string
	err := db.QueryRowContext(ctx, "SELECT enabled, target_starts, COALESCE(start_time, '00:00'), COALESCE(recall_on_hire, 0), COALESCE(recall_on_hire_75, 0), COALESCE(hire_recall_interval, ?), COALESCE(opponent_mode, 'safe'), COALESCE(opponent_whitelist, '[]'), hire_pk_enabled, hire_pk_friend_qq FROM pet_auto_pk_configs WHERE qq_binding_id = ?", hireRecallDefaultSec, bindingID).Scan(&enabled, &config.TargetStarts, &config.StartTime, &recallOnHire, &recallOnHire75, &config.HireRecallInterval, &config.OpponentMode, &whitelistJSON, &config.HirePKEnabled, &config.HirePKFriendQQ)
	if errors.Is(err, sql.ErrNoRows) {
		return Config{TargetStarts: 10, StartTime: defaultPKStartTime, HireRecallInterval: hireRecallDefaultSec, OpponentMode: PKOpponentSafe}, nil
	}
	config.StartTime = NormalizeStartTime(config.StartTime)
	config.Enabled = enabled == 1
	config.RecallOnHire = recallOnHire == 1
	config.RecallOnHire75 = recallOnHire75 == 1
	config.HireRecallInterval = ClampHireRecallSeconds(config.HireRecallInterval)
	config.OpponentMode = NormalizeOpponentMode(config.OpponentMode)
	if json.Unmarshal([]byte(whitelistJSON), &config.OpponentWhitelist) != nil {
		config.OpponentWhitelist = nil
	}
	config.OpponentWhitelist = NormalizeOpponentWhitelist(config.OpponentWhitelist)
	return config, err
}

func EnableRecallOnHire(ctx context.Context, db database.Store, bindingID int64) error {
	_, err := db.ExecContext(ctx, `INSERT INTO pet_auto_pk_configs (qq_binding_id, recall_on_hire, updated_at) VALUES (?, 1, ?) ON CONFLICT(qq_binding_id) DO UPDATE SET recall_on_hire = 1, updated_at = excluded.updated_at`, bindingID, timeutil.Now())
	return err
}

func SaveConfig(ctx context.Context, db database.Store, bindingID int64, config Config) error {
	defer mokant.LockAutomationSwitch(bindingID)()
	config.StartTime = NormalizeStartTime(config.StartTime)
	interval := ClampHireRecallSeconds(config.HireRecallInterval)
	mode := NormalizeOpponentMode(config.OpponentMode)
	whitelist, err := json.Marshal(NormalizeOpponentWhitelist(config.OpponentWhitelist))
	if err != nil {
		whitelist = []byte("[]")
	}
	_, err = db.ExecContext(ctx, `INSERT INTO pet_auto_pk_configs (qq_binding_id, enabled, target_starts, start_time, recall_on_hire, recall_on_hire_75, hire_recall_interval, opponent_mode, opponent_whitelist, hire_pk_enabled, hire_pk_friend_qq, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(qq_binding_id) DO UPDATE SET target_starts = excluded.target_starts, start_time = excluded.start_time, recall_on_hire = excluded.recall_on_hire, recall_on_hire_75 = excluded.recall_on_hire_75, hire_recall_interval = excluded.hire_recall_interval, opponent_mode = excluded.opponent_mode, opponent_whitelist = excluded.opponent_whitelist, hire_pk_enabled = excluded.hire_pk_enabled, hire_pk_friend_qq = excluded.hire_pk_friend_qq, updated_at = excluded.updated_at`, bindingID, boolInt(config.Enabled), config.TargetStarts, config.StartTime, boolInt(config.RecallOnHire), boolInt(config.RecallOnHire75), interval, mode, string(whitelist), boolInt(config.HirePKEnabled), config.HirePKFriendQQ, timeutil.Now())
	return err
}

func LoadState(ctx context.Context, db database.Store, bindingID int64) (State, error) {
	var state State
	config, configErr := LoadConfig(ctx, db, bindingID)
	if configErr != nil {
		return State{}, configErr
	}
	progress, progressErr := selectedHirePKProgress(ctx, db, bindingID, config.HirePKFriendQQ)
	if progressErr != nil {
		return State{}, progressErr
	}
	if progress != nil && (progress.Phase != "idle" || progress.Day == timeutil.Current().Format("2006-01-02")) {
		state.HirePK = progress
	}
	var running int
	err := db.QueryRowContext(ctx, `SELECT s.running, s.successful_starts, s.last_opponent_user_id, s.message, s.last_error, COALESCE(s.last_run_at, ''), COALESCE(c.target_starts, 0), COALESCE(c.start_time, '00:00') FROM pet_auto_pk_states s LEFT JOIN pet_auto_pk_configs c ON c.qq_binding_id = s.qq_binding_id WHERE s.qq_binding_id = ?`, bindingID).Scan(&running, &state.SuccessfulStarts, &state.LastOpponentUserID, &state.Message, &state.LastError, &state.LastRunAt, &state.TargetStarts, &state.StartTime)
	if errors.Is(err, sql.ErrNoRows) {
		config, configErr := LoadConfig(ctx, db, bindingID)
		return State{HirePK: state.HirePK, Message: "未启动自动 PK", TargetStarts: config.TargetStarts, StartTime: config.StartTime}, configErr
	}
	state.Running = running == 1
	if err == nil {
		today := timeutil.Current().Format("2006-01-02")

		err = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM pet_auto_pk_logs WHERE qq_binding_id = ? AND action = 'start' AND success = 1 AND substr(created_at, 1, 10) = ?", bindingID, today).Scan(&state.TodayStarts)
		if err == nil {
			state.TodayRewards = summarizeTodayRewards(ctx, db, bindingID, today)
		}
	}
	return state, err
}

func summarizeTodayRewards(ctx context.Context, db database.Store, bindingID int64, today string) []RewardTotal {

	rows, err := db.QueryContext(ctx, "SELECT details FROM pet_auto_pk_logs WHERE qq_binding_id = ? AND action = 'settle' AND substr(created_at, 1, 10) = ?", bindingID, today)
	if err != nil {
		return nil
	}
	defer rows.Close()
	totals := map[string]int64{}
	order := make([]string, 0)
	for rows.Next() {
		var details string
		if err := rows.Scan(&details); err != nil {
			continue
		}
		var frame settleResultFrame
		if err := json.Unmarshal([]byte(details), &frame); err != nil {
			continue
		}
		for _, reward := range frame.Data.Response.Field1.Field3.Field1 {
			name := strings.TrimSpace(reward.Field2)
			if name == "" {
				continue
			}
			if _, seen := totals[name]; !seen {
				order = append(order, name)
			}
			totals[name] += reward.Field3
		}
	}
	out := make([]RewardTotal, 0, len(order))
	for _, name := range order {
		out = append(out, RewardTotal{Name: name, Amount: totals[name]})
	}
	return out
}

func LoadLogs(ctx context.Context, db database.Store, bindingID int64, limit int) ([]Log, error) {
	return loadLogs(ctx, db, bindingID, limit, false, 0)
}

func LoadExecutionLogs(ctx context.Context, db database.Store, bindingID int64, limit int, before int64) ([]Log, error) {
	return loadLogs(ctx, db, bindingID, limit, true, before)
}

func loadLogs(ctx context.Context, db database.Store, bindingID int64, limit int, all bool, before int64) ([]Log, error) {
	if limit < 1 || limit > 100 {
		limit = 20
	}

	query := "SELECT id, action, opponent_user_id, opponent_pet_id, opponent_power, success, message, created_at FROM pet_auto_pk_logs WHERE qq_binding_id = ?"
	if !all {
		query += " AND ((action = 'start' AND success = 1) OR action IN ('settle','hire_detected','hire_recall'))"
	}
	args := []any{bindingID}
	if before > 0 {
		query += " AND id < ?"
		args = append(args, before)
	}
	rows, err := db.QueryContext(ctx, query+" ORDER BY id DESC LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]Log, 0)
	for rows.Next() {
		var item Log
		var success int
		if err := rows.Scan(&item.ID, &item.Action, &item.OpponentUserID, &item.OpponentPetID, &item.OpponentPower, &success, &item.Message, &item.CreatedAt); err != nil {
			return nil, err
		}
		item.Success = success == 1
		// start 记录此时还没有对手昵称，用对手 QQ 给出可读文案；settle 记录保留 summarizeSettleResult 生成的完整摘要。
		if item.Action == "start" && item.Success {
			opp := strings.TrimSpace(item.OpponentUserID)
			if opp == "" || opp == "0" {
				item.Message = "已发起一场PK"
			} else {
				item.Message = "已向账号 " + opp + " 发起挑战"
			}
		}
		// details 原始响应较长，不直接下发到列表，前端展示 message 即可。
		item.Details = ""
		items = append(items, item)
	}
	return items, rows.Err()
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func resultMessage(err error, success string) string {
	if err != nil {
		return err.Error()
	}
	return success
}
