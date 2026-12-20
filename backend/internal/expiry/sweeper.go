// Package expiry 提供套餐到期自动下线：周期性扫描全部绑定，对已到期且框架当前在线的账号
// 主动发起 offline_account 使其在节点下线。该扫描独立于自动控制，自动控制是否启用不影响到期下线。
package expiry

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/taskgroups"
	"qq-pet/backend/internal/timeutil"
)

const (
	// sweepInterval 扫描间隔。到期下线允许分钟级延迟，避免高频扫描。
	sweepInterval = 60 * time.Second
	// actionTimeout 单次下线动作超时。
	actionTimeout = 15 * time.Second
	// retryCooldown 下线动作失败后的重试冷却，避免对同一在线账号持续刷动作。
	retryCooldown = 2 * time.Minute
	// startDelay 启动后首次扫描前的等待，让节点连接与在线缓存先就绪。
	startDelay = 5 * time.Second
	// Fill the candidate list before looking up online status or routing.
	sweepReadTimeout = 5 * time.Second
)

// Sweeper 周期扫描并下线已到期账号。
type Sweeper struct {
	groups *taskgroups.Engine
	db     database.Store
	client expiryClient
	log    *slog.Logger

	mu      sync.Mutex
	attempt map[int64]time.Time

	cancel context.CancelFunc
	done   chan struct{}
}

// NewSweeper 创建到期扫描器。
func NewSweeper(db database.Store, client expiryClient, log *slog.Logger) *Sweeper {
	return &Sweeper{db: db, client: client, log: log, attempt: make(map[int64]time.Time)}
}

type expiryClient interface {
	CachedBotStatus(int64) (int, time.Time, bool)
	CachedProtocolID(int64) (int64, time.Time, bool)
	OfflineAccount(context.Context, int64, int64) (json.RawMessage, error)
}

func (s *Sweeper) UseTaskGroups(engine *taskgroups.Engine) { s.groups = engine }

// Start 启动后台扫描（幂等由调用方保证只调用一次）。
func (s *Sweeper) Start(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	s.cancel = cancel
	s.done = make(chan struct{})
	if s.groups != nil {
		if err := s.groups.Register(ctx, taskgroups.Job{Key: taskgroups.Key{BindingID: 0, Kind: "expiry/sweep"},
			Group: taskgroups.Maintenance, Initial: startDelay, Interval: sweepInterval, Timeout: 55 * time.Second,
			Run: func(ctx context.Context) taskgroups.Result { s.sweep(ctx); return taskgroups.Result{} }}); err != nil {
			s.log.Error("到期巡检任务注册失败", "error", err)
			cancel()
		}
		go func() { defer close(s.done); <-ctx.Done() }()
		return
	}
	go func() {
		defer close(s.done)
		select {
		case <-ctx.Done():
			return
		case <-time.After(startDelay):
		}
		s.sweep(ctx)
		ticker := time.NewTicker(sweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.sweep(ctx)
			}
		}
	}()
}

// Stop 停止扫描并等待退出。
func (s *Sweeper) Stop() {
	if s.cancel != nil {
		s.cancel()
	}
	if s.done != nil {
		<-s.done
	}
}

type offlineTarget struct {
	selfID     int64
	protocolID int64
}

func (s *Sweeper) readExpiredIDs(parent context.Context, now time.Time) ([]int64, error) {
	ctx, cancel := context.WithTimeout(parent, sweepReadTimeout)
	defer cancel()
	rows, err := s.db.QueryContext(ctx,
		"SELECT qq_number, COALESCE(service_expires_at, '') FROM qq_bindings WHERE service_expires_at IS NOT NULL AND service_expires_at <> ''")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var qqNumber, expiresAt string
		if err := rows.Scan(&qqNumber, &expiresAt); err != nil {
			return nil, err
		}
		expires, err := time.Parse(time.RFC3339, expiresAt)
		if err != nil || expires.After(now) {
			continue // 未到期或时间格式异常，不处理
		}
		selfID, err := strconv.ParseInt(qqNumber, 10, 64)
		if err != nil {
			continue
		}
		ids = append(ids, selfID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

func (s *Sweeper) sweep(parent context.Context) {
	now := timeutil.Current()
	ids, err := s.readExpiredIDs(parent, now)
	if err != nil {
		s.log.Error("到期扫描查询失败", "error", err)
		return
	}
	// A cache miss can reach Manager.DefaultClient and query SQLite again.
	// No read cursor may survive into that lookup or into the network phase.
	var targets []offlineTarget
	for _, selfID := range ids {
		if parent.Err() != nil {
			return
		}
		// 仅对当前在线（status=1）的账号发起下线；已离线/登录中/缓存未就绪均跳过，避免重复动作。
		status, _, ok := s.client.CachedBotStatus(selfID)
		if !ok || status != 1 {
			continue
		}
		protocolID := int64(0)
		if id, _, found := s.client.CachedProtocolID(selfID); found {
			protocolID = id
		}
		targets = append(targets, offlineTarget{selfID: selfID, protocolID: protocolID})
	}
	// 游标已在 readExpiredIDs 中释放；下线请求仍使用原来的节奏和超时。
	for _, t := range targets {
		if parent.Err() != nil {
			return
		}
		if !s.allowAttempt(t.selfID, now) {
			continue
		}
		ctx, cancel := context.WithTimeout(parent, actionTimeout)
		_, err := s.client.OfflineAccount(ctx, t.selfID, t.protocolID)
		cancel()
		s.recordAttempt(t.selfID)
		if err != nil {
			s.log.Warn("到期自动下线失败", "qq", t.selfID, "error", err)
			continue
		}
		s.log.Info("套餐到期，已自动下线", "qq", t.selfID)
	}
}

func (s *Sweeper) allowAttempt(selfID int64, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	last, found := s.attempt[selfID]
	return !found || now.Sub(last) >= retryCooldown
}

func (s *Sweeper) recordAttempt(selfID int64) {
	s.mu.Lock()
	s.attempt[selfID] = timeutil.Current()
	s.mu.Unlock()
}
