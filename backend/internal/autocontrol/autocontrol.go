package autocontrol

import (
	"context"
	"database/sql"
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
	"qq-pet/backend/internal/friendlibrary"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/taskgroups"
	"qq-pet/backend/internal/timeutil"
)

var validActivities = map[string]bool{"school": true, "work": true, "adventure": true}

// 喂食好友日志消息文案：候选 SQL 依据这两个文案区分「成功喂食」（计入均匀遍历计数）
// 与「今日不可喂食」（当天不再选择），修改文案时须同步 SQL。
const (
	msgFeedFriendSuccess = "自动喂食好友成功"
	msgFeedFriendSkipped = "该好友今日暂不可喂食，已跳过"
)

// 给好友清洁日志消息文案：候选 SQL 依据这两个文案区分「成功清洁」（计入均匀遍历计数）
// 与「今日不可清洁」（当天不再选择），修改文案时须同步 SQL。
const (
	msgBatheFriendSuccess = "自动给好友清洁成功"
	msgBatheFriendSkipped = "该好友今日暂不可清洁，已跳过"
)

// 单轮照料候选遍历上限。阈值静默跳过不会更新任何排序状态，若仍 LIMIT 1 只选头部好友，
// 头部好友一旦长期不需要照料（如清洁度下降慢、长期保持干净）就会永久阻塞，后面真正需要照料的
// 好友永远轮不到。因此一轮内最多扫描这些候选、跳过不需要的，找到第一个需要照料的好友执行。
const careCandidateScanLimit = 15

var errBindingOffline = errors.New("当前不在线")
var errBindingServiceCheck = errors.New("账号服务期限查询失败")
var errBindingLoginSync = errors.New("登录状态正在同步")

const loginSyncGracePeriod = 45 * time.Second

type PlanItem struct {
	ID             string `json:"id"`
	Activity       string `json:"activity"`
	ControlMode    string `json:"control_mode"`
	Count          int64  `json:"count"`
	Hours          int64  `json:"hours"`
	LearningTarget string `json:"learning_target,omitempty"`
	// 学习：选择具体课程（含 30分钟/90分钟 固定档位），与属性共同决定上课项目。
	SchoolOption       string `json:"school_option,omitempty"`
	SchoolSubEventType *int64 `json:"school_sub_event_type,omitempty"`
	WorkCareerType     *int64 `json:"work_career_type,omitempty"`
	WorkOption         string `json:"work_option,omitempty"`
	WorkSubEventType   *int64 `json:"work_sub_event_type,omitempty"`
	WorkHireMode       string `json:"work_hire_mode,omitempty"`
	WorkHireFriendQQ   string `json:"work_hire_friend_qq,omitempty"`
	ExecutedCount      int64  `json:"executed_count"`
	ExecutedSeconds    int64  `json:"executed_seconds"`
	Completed          bool   `json:"completed"`
}

type Config struct {
	Enabled               bool       `json:"enabled"`
	Plan                  []PlanItem `json:"plan"`
	LearningTarget        string     `json:"learning_target,omitempty"`
	ActivityOrder         []string   `json:"activity_order"`
	SchoolCount           int64      `json:"school_count"`
	WorkCount             int64      `json:"work_count"`
	AdventureCount        int64      `json:"adventure_count"`
	SchoolRemaining       int64      `json:"school_remaining"`
	WorkRemaining         int64      `json:"work_remaining"`
	AdventureRemain       int64      `json:"adventure_remaining"`
	SchoolExecuted        int64      `json:"school_executed"`
	WorkExecuted          int64      `json:"work_executed"`
	AdventureExecuted     int64      `json:"adventure_executed"`
	SchoolControlMode     string     `json:"school_control_mode"`
	WorkControlMode       string     `json:"work_control_mode"`
	AdventureControlMode  string     `json:"adventure_control_mode"`
	SchoolDuration        int64      `json:"school_duration_seconds"`
	WorkDuration          int64      `json:"work_duration_seconds"`
	AdventureDuration     int64      `json:"adventure_duration_seconds"`
	SchoolDurationUsed    int64      `json:"school_duration_executed"`
	WorkDurationUsed      int64      `json:"work_duration_executed"`
	AdventureDurationUsed int64      `json:"adventure_duration_executed"`
	WorkOption            string     `json:"work_option"`
	AutoFeedEnabled       bool       `json:"auto_feed_enabled"`
	AutoFeedThreshold     int64      `json:"auto_feed_threshold"`
	CareCooldownSeconds   int64      `json:"care_cooldown_seconds"`
	AutoFeedFood          string     `json:"auto_feed_food"`
	AutoBatheEnabled      bool       `json:"auto_bathe_enabled"`
	AutoBatheThreshold    int64      `json:"auto_bathe_threshold"`
	AutoBatheItem         string     `json:"auto_bathe_item"`
	EncourageProbability  int64      `json:"encourage_probability"`
	AutoPokeEnabled       bool       `json:"auto_poke_enabled"`
	AutoPokeStartTime     string     `json:"auto_poke_start_time"`
	AutoPokeDailyLimit    int64      `json:"auto_poke_daily_limit"`
	AutoPokeDailyCount    int64      `json:"auto_poke_daily_count"`
	AutoPokeInterval      int64      `json:"auto_poke_interval_seconds"`
	AutoPokeLastRunAt     string     `json:"auto_poke_last_run_at,omitempty"`
	AutoPokeLastFriendQQ  string     `json:"auto_poke_last_friend_qq,omitempty"`
	// 历史遗留字段（早版“踩一踩时是否额外戳好友”的子开关，已废弃）。踩一踩仅在 QQ 宠物内互动、不打扰聊天，
	// 新版不再使用此开关，保留仅为兼容旧配置反序列化。
	AutoPokeFriendEnabled bool `json:"auto_poke_friend_enabled"`
	// 自动打工：开启后打工时自动雇佣一位空闲好友宠物，获得额外加成。
	AutoHireEnabled bool `json:"auto_hire_enabled"`
	// 指定雇佣好友名单（QQ 号数组）：为空时按加成优先雇佣空闲好友；非空时仅在名单内按加成挑选。
	AutoHireWhitelist []string `json:"auto_hire_whitelist"`
	// 自动喂食好友：为有宠物且已绑定 Pet ID 的好友喂食，同一好友当天可多次喂食，
	// 按「今日成功喂食次数」升序均匀遍历，直至达到每日总次数上限（0=不限）。
	AutoFeedFriendEnabled      bool   `json:"auto_feed_friend_enabled"`
	AutoFeedFriendDailyLimit   int64  `json:"auto_feed_friend_daily_limit"`
	AutoFeedFriendDailyCount   int64  `json:"auto_feed_friend_daily_count"`
	AutoFeedFriendInterval     int64  `json:"auto_feed_friend_interval_seconds"`
	AutoFeedFriendLastRunAt    string `json:"auto_feed_friend_last_run_at,omitempty"`
	AutoFeedFriendLastFriendQQ string `json:"auto_feed_friend_last_friend_qq,omitempty"`
	AutoFeedFriendFoodID       string `json:"auto_feed_friend_food_id"`
	AutoFeedFriendType         int64  `json:"auto_feed_friend_type"`
	// 喂食好友阈值：先实时读取好友宠物饥饿度，仅当 hunger <= 该阈值才喂食，高于阈值跳过，避免频繁操作触发风控。
	AutoFeedFriendThreshold int64 `json:"auto_feed_friend_threshold"`
	// 指定喂食好友名单（QQ 号数组）：为空时喂食全部有宠物好友；非空时只喂食名单内的好友。
	AutoFeedFriendWhitelist []string `json:"auto_feed_friend_whitelist"`
	// 自动给好友清洁：为有宠物且已绑定 Pet ID 的好友洗护，同一好友当天可多次清洁，
	// 按「今日成功清洁次数」升序均匀遍历，直至达到每日总次数上限（0=不限）。
	AutoBatheFriendEnabled      bool   `json:"auto_bathe_friend_enabled"`
	AutoBatheFriendDailyLimit   int64  `json:"auto_bathe_friend_daily_limit"`
	AutoBatheFriendDailyCount   int64  `json:"auto_bathe_friend_daily_count"`
	AutoBatheFriendInterval     int64  `json:"auto_bathe_friend_interval_seconds"`
	AutoBatheFriendLastRunAt    string `json:"auto_bathe_friend_last_run_at,omitempty"`
	AutoBatheFriendLastFriendQQ string `json:"auto_bathe_friend_last_friend_qq,omitempty"`
	AutoBatheFriendItem         string `json:"auto_bathe_friend_item"`
	// 洗护好友阈值：先实时读取好友宠物清洁度，仅当 cleanliness <= 该阈值才洗护，高于阈值跳过，避免频繁操作触发风控。
	AutoBatheFriendThreshold int64 `json:"auto_bathe_friend_threshold"`
	// 指定清洁好友名单（QQ 号数组）：为空时清洁全部有宠物好友；非空时只清洁名单内的好友。
	AutoBatheFriendWhitelist []string `json:"auto_bathe_friend_whitelist"`
	// 自动领取自己福袋：默认每 10 秒检测一次自己宠物主页地上的金币福袋。
	AutoCoinBagSelfEnabled bool `json:"auto_coin_bag_self_enabled"`
	// 自己福袋上次检测时间，独立于好友全量扫描的 10 秒高频节奏。
	AutoCoinBagSelfLastRunAt string `json:"auto_coin_bag_self_last_run_at,omitempty"`
	// 自动领取好友福袋：到检测间隔后一次性遍历全部有宠物好友，自动领取其金币福袋。
	AutoCoinBagFriendEnabled bool `json:"auto_coin_bag_friend_enabled"`
	// 好友福袋检测间隔（秒）：范围 3–30 分钟，默认 5 分钟。
	AutoCoinBagFriendInterval int64 `json:"auto_coin_bag_friend_interval_seconds"`
	// 上次全量检测时间（自己+好友），用于间隔判断。
	AutoCoinBagFriendLastRunAt string   `json:"auto_coin_bag_friend_last_run_at,omitempty"`
	AutoCoinBagFriendWhitelist []string `json:"auto_coin_bag_friend_whitelist"`
	// Deprecated: 旧的单好友滚动复查间隔，全量间隔模型下已废弃；保留字段仅为 DB 列兼容，不再参与逻辑。
	AutoCoinBagFriendRecheck int64 `json:"auto_coin_bag_friend_recheck_seconds"`
	// 每日分享时向本号发送 Ark 卡片，成功后上报并领取。实际金额以服务端回执为准。
	// LastRunAt 保留最近一次确认领取的时间，供旧版设置和升级后首次调度使用。
	AutoDailyShareEnabled   bool   `json:"auto_daily_share_enabled"`
	AutoDailyShareLastRunAt string `json:"auto_daily_share_last_run_at,omitempty"`
	welfareEnabled          bool   // 独立福利开关由 /welfare 管理，保存每日计划时不覆盖。
	// 摸一摸火花好友：开启后每日遍历有火花的好友，先取真实 pet_id 再摸，
	// 系统可能奖励摸的人金币（“摸金币–来自火花好友”）或被摸宠物心情 +2。同一好友每日仅首次有效。
	AutoTouchFriendEnabled   bool   `json:"auto_touch_friend_enabled"`
	AutoTouchFriendLastRunAt string `json:"auto_touch_friend_last_run_at,omitempty"`
	LastResetDate            string `json:"last_reset_date"`
	startGuard               activityStartGuard
}

type State struct {
	Running             bool   `json:"running"`
	CurrentActivity     string `json:"current_activity"`
	CurrentOption       string `json:"current_option"`
	CurrentStoryID      string `json:"-"`
	CurrentPlanID       string `json:"-"`
	CurrentDuration     int64  `json:"-"`
	EncourageCount      int64  `json:"-"` // 当前活动（story_id）已鼓励次数，活动开始时重置，满 10 次停止
	Message             string `json:"message"`
	LastAction          string `json:"last_action"`
	LastError           string `json:"last_error,omitempty"`
	LastRunAt           string `json:"last_run_at,omitempty"`
	ActivityStartedAt   string `json:"-"`
	SettlementPending   bool   `json:"-"`
	nextActivityStartNS int64
	// 今日金币福袋统计：成功领取的福袋个数（自己+好友）与收获金币总和，按北京时间当日 0 点起算。
	CoinBagTodayCount int64 `json:"coin_bag_today_count"`
	CoinBagTodayCoins int64 `json:"coin_bag_today_coins"`
	// 今日摸一摸火花好友统计：成功提交触摸的好友数与期间金币增量总和，按北京时间当日 0 点起算。
	TouchFriendNotice     string                   `json:"touch_friend_notice,omitempty"`
	TouchFriendTodayCount int64                    `json:"touch_friend_today_count"`
	TouchFriendTodayCoins int64                    `json:"touch_friend_today_coins"`
	StartProtection       *ActivityStartProtection `json:"start_protection,omitempty"`
}

type Log struct {
	ID         int64  `json:"id"`
	Action     string `json:"action"`
	Activity   string `json:"activity"`
	OptionName string `json:"option_name"`
	Success    bool   `json:"success"`
	Message    string `json:"message"`
	Details    string `json:"details"`
	CreatedAt  string `json:"created_at"`
}

type Scheduler struct {
	groups   *taskgroups.Engine
	db       database.Store
	client   *mokant.Client
	log      *slog.Logger
	mu       sync.Mutex
	cancel   context.CancelFunc
	done     chan struct{}
	workers  map[int64]*bindingWorker
	workerWG sync.WaitGroup

	offlineGraceMu sync.Mutex
	offlineFirstAt map[int64]time.Time

	lastCareAt map[int64]time.Time

	// coinBagSelfLimitDay / coinBagFriendLimitDay：bindingID → 收到 135098（达到领取上限）时的北京日期。
	// 自己与好友两条路径各自独立熔断：好友达每日上限不影响自己福袋（自己不计入该上限），反之亦然。
	// 当天本地跳过对应路径的检测与领取，跨天日期不匹配即自动恢复并惰性清理。
	coinBagLimitMu        sync.Mutex
	coinBagSelfLimitDay   map[int64]string
	coinBagFriendLimitDay map[int64]string

	// petIDCache：self_id → petID。宠物标识领养后固定，缓存后避免每个 runBinding 都发 get_user_pet。
	petIDCache sync.Map
	// Only used to fail closed after a confirmed rejection whose database write failed.
	pendingActivityRestrictions sync.Map
}

// hireIdleCacheEntry 缓存单个好友的雇佣可用性结论。
type hireIdleCacheEntry struct {
	decision  hireProbeDecision
	checkedAt time.Time
}

type bindingWorker struct {
	groupTouch     *groupTouchRound
	groupCoin      *groupCoinRound
	cancel         context.CancelFunc
	welfareTrigger chan struct{}
	coinBagTrigger chan struct{}
	nextInterval   time.Duration // 主活动循环下一拍的自适应间隔（常态 15s，临近结束 3s）
	feedFriendMu   sync.Mutex    // 防止放宽超时后的喂好友 tick 与下一轮重叠
	batheFriendMu  sync.Mutex    // 防止给好友清洁 tick 与下一轮重叠
	coinBagMu      sync.Mutex    // 防止好友福袋全量扫描（耗时1分钟以上）与下一轮 tick 重叠
	coinBagSelfMu  sync.Mutex    // 防止自己福袋高频检测（10秒）与上一轮重叠
	touchFriendMu  sync.Mutex    // 防止摸一摸火花好友全量遍历与下一轮 tick 重叠

	// 自动踩一踩：仅由该 binding 的 poke goroutine 访问，记录下一次允许踩的时间。
	// 每次成功后按随机 10~30 秒顺延，实现好友之间随机间隔（重启后零值，首次可立即踩）。
	pokeNextAt time.Time

	// 雇佣好友空闲状态缓存：key=好友 UIN，短 TTL 内复用，避免开工/重试时对同一好友重复探测。
	hireCacheMu   sync.Mutex
	hireIdleCache map[string]hireIdleCacheEntry
	hireCursor    string // 未指定名单时的轮换位置，受 hireCacheMu 保护

	// 好友福袋排队领取：检测只入队，独立 goroutine 按 coinBagClaimInterval 每 10 秒领一个。
	coinBagClaimQueue  []coinBagClaimItem
	coinBagClaimMu     sync.Mutex
	coinBagClaimSignal chan struct{}
}

// coinBagClaimItem 是一个待领取的好友福袋（检测阶段产生、领取阶段消费）。
type coinBagClaimItem struct {
	qq          string // 我方 QQ
	myPetID     string // 我方宠物 ID
	friendQQ    string // 好友 QQ
	friendPetID string // 好友宠物 ID
	coinbagID   string // 福袋 ID
}

// NotifyCoinBag 唤醒指定 binding 的福袋检查（配置保存后立即生效，无需等 60s 轮询）。
func (s *Scheduler) NotifyCoinBag(bindingID int64) {
	if s.groups != nil {
		s.groups.Notify(taskgroups.Key{BindingID: bindingID, Kind: "auto/coin_self"})
		s.groups.Notify(taskgroups.Key{BindingID: bindingID, Kind: "auto/coin_scan"})
		return
	}
	s.mu.Lock()
	worker, ok := s.workers[bindingID]
	s.mu.Unlock()
	if !ok || worker.coinBagTrigger == nil {
		return
	}
	select {
	case worker.coinBagTrigger <- struct{}{}:
	default:
	}
}
func (s *Scheduler) NotifyWelfare(bindingID int64) {
	if s.groups != nil {
		s.groups.Notify(taskgroups.Key{BindingID: bindingID, Kind: "auto/welfare"})

		return
	}
	s.mu.Lock()
	worker, ok := s.workers[bindingID]
	s.mu.Unlock()
	if !ok || worker.welfareTrigger == nil {
		return
	}
	select {
	case worker.welfareTrigger <- struct{}{}:
	default:
	}
}

const startupRestoreBatchSize = 10

const startupRestoreDelay = 5 * time.Second

const offlineGraceDuration = 5 * time.Minute

// petCareCooldown 喂自己/洗护的最小执行间隔：活动循环与独立 tick 共用，避免低于阈值时短时间连续喂/洗。
const petCareCooldown = 60 * time.Second

// 主活动循环的自适应节拍：常态 15s 轮询；当活动剩余秒数进入 near-end 窗口时切到 3s 快拍，
// 开工仍遵守确认结算后的随机等待。
const (
	bindingTickInterval = 15 * time.Second
)

// 好友福袋检测间隔：只检查已发布的宠物好友库中有福袋提示的候选。
const (
	coinBagScanMinIntervalSeconds     int64 = 180
	coinBagScanMaxIntervalSeconds     int64 = 1800
	coinBagScanDefaultIntervalSeconds int64 = 300
)

// 自己福袋检测间隔固定 10 秒（自己主页查询很轻量，可高频；好友全量扫描仍走配置间隔）。
const coinBagSelfScanIntervalSeconds int64 = 10

// coinBagScanTimeout 单轮全量扫描的整体超时：好友最多 700+，逐个查询+领取实测约 1 分钟，
// 预留框架排队余量，取 8 分钟；配合 TryLock 保证不会与下一轮叠加。
const coinBagScanTimeout = 8 * time.Minute

// coinBagClaimInterval 好友福袋排队领取的间隔：检测阶段只负责把可领取福袋入队，
// 领取 goroutine 串行处理，每领完一个至少等待 10 秒再领下一个，避免瞬间连续 snatch。
const coinBagClaimInterval = 10 * time.Second

// normalizeCoinBagIntervalSeconds 规范化全量检测间隔（秒）：
// 低于 3 分钟回退默认 5 分钟，高于 30 分钟夹取到上限。
func normalizeCoinBagIntervalSeconds(seconds int64) int64 {
	if seconds < coinBagScanMinIntervalSeconds {
		return coinBagScanDefaultIntervalSeconds
	}
	if seconds > coinBagScanMaxIntervalSeconds {
		return coinBagScanMaxIntervalSeconds
	}
	return seconds
}

// encouragePerActivity 打工/学习每个活动（story_id）固定鼓励次数；满后本次活动不再鼓励。
const encouragePerActivity int64 = 10

// externalSettleGrace 外部活动（手机/其他节点启动）按 start+tot 估算结束后，额外等待结算的容差秒。
const externalSettleGrace int64 = 60

func NewScheduler(db database.Store, client *mokant.Client, logger *slog.Logger) *Scheduler {
	scheduler := &Scheduler{db: db, client: client, log: logger, workers: make(map[int64]*bindingWorker), offlineFirstAt: make(map[int64]time.Time), lastCareAt: make(map[int64]time.Time), coinBagSelfLimitDay: make(map[int64]string), coinBagFriendLimitDay: make(map[int64]string)}
	return scheduler
}

func (s *Scheduler) Start(ctx context.Context) {
	s.mu.Lock()
	if s.cancel != nil {
		s.mu.Unlock()
		return
	}
	ctx, s.cancel = context.WithCancel(ctx)
	s.done = make(chan struct{})
	done := s.done
	s.mu.Unlock()
	go func() {
		defer close(done)
		timer := time.NewTimer(startupRestoreDelay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		s.restore(ctx)
	}()
	// 启动框架在线列表的后台缓存（mokant.Client 单线程刷新，autocontrol 与 autopk 共享），
	// 避免每个 ticker 各自调用 get_bot_list 形成请求风暴。
	s.client.StartBotCache(ctx)
	// 全局每日重置：离线/不跑 tick 的账号不会在 runBinding 里触发跨天重置，
	// 由本循环统一扫描补齐，避免时长/计数跨天累积（如 binding101/408）。
	go s.runDailyResetLoop(ctx)
}

// dailyResetScanInterval 全局每日重置扫描间隔。
const dailyResetScanInterval = 10 * time.Minute

// runDailyResetLoop 周期性把未完成今日重置、且当前没有进行中活动的配置重置到今天。
func (s *Scheduler) runDailyResetLoop(ctx context.Context) {
	s.resetStaleConfigs(ctx)
	ticker := time.NewTicker(dailyResetScanInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.resetStaleConfigs(ctx)
		}
	}
}

// resetStaleConfigs 扫描 last_reset_date 不是今天、且无进行中活动（running=0）的配置并执行重置；
// 有进行中活动的账号在线，其自身 runBinding 会做完整重置，这里跳过以免清掉进行中状态。
func (s *Scheduler) resetStaleConfigs(ctx context.Context) {
	today := timeutil.Current().Format("2006-01-02")
	rows, err := s.db.QueryContext(ctx, `SELECT c.qq_binding_id FROM pet_auto_control_configs c
WHERE COALESCE(c.last_reset_date, '') <> ?
  AND COALESCE((SELECT st.running FROM pet_auto_control_states st WHERE st.qq_binding_id = c.qq_binding_id), 0) = 0`, today)
	if err != nil {
		s.log.Error("全局每日重置扫描失败", "error", err)
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if err := resetDailyConfig(ctx, s.db, id, today); err != nil {
			s.log.Error("全局每日重置失败", "binding_id", id, "error", err)
			continue
		}
		s.log.Info("全局每日重置完成", "binding_id", id)
	}
}

func (s *Scheduler) Stop() {
	s.mu.Lock()
	cancel, done := s.cancel, s.done
	s.cancel, s.done = nil, nil
	workerCancels := make([]context.CancelFunc, 0, len(s.workers))
	for bindingID, workerCancel := range s.workers {
		workerCancels = append(workerCancels, workerCancel.cancel)
		delete(s.workers, bindingID)
	}
	s.mu.Unlock()
	for _, workerCancel := range workerCancels {
		workerCancel()
	}
	if cancel != nil {
		cancel()
		<-done
	}
	s.workerWG.Wait()
}

func (s *Scheduler) StartBinding(parent context.Context, bindingID int64, qq string) {
	if s.groups != nil {
		s.startGroupedBinding(parent, bindingID, qq)
		return
	}
	s.mu.Lock()
	if s.cancel == nil {
		s.mu.Unlock()
		return
	}
	if _, exists := s.workers[bindingID]; exists {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	worker := &bindingWorker{
		cancel:             cancel,
		welfareTrigger:     make(chan struct{}, 1),
		coinBagTrigger:     make(chan struct{}, 1),
		coinBagClaimSignal: make(chan struct{}, 1),
		nextInterval:       bindingTickInterval,
		hireIdleCache:      make(map[string]hireIdleCacheEntry),
	}
	s.workers[bindingID] = worker
	s.workerWG.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.workerWG.Done()
		// 错峰：91 个 binding 的 ticker 同时启动会在每个 15s 边界集中请求、瞬时排队。
		// 按 bindingID 散列出 0~15s 的初始相位，把各 binding 的周期查询摊平到整个窗口。
		jitter := time.Duration((uint64(bindingID)*2654435761)%15) * time.Second
		select {
		case <-ctx.Done():
			return
		case <-time.After(jitter):
		}
		// 主循环改用可重置的动态 timer：每轮 runBinding 后按 worker.nextInterval 决定下一拍
		// （常态 15s，活动临近结束自适应切到 3s），不再使用固定 ticker。
		defer func() {
			s.mu.Lock()
			if s.workers[bindingID] == worker {
				delete(s.workers, bindingID)
			}
			s.mu.Unlock()
		}()
		go func() {
			// 动态 timer：首次立即执行，之后按 worker.pokeNextAt（成功后随机 10~30 秒）精确等待，
			// 不再用固定 15s ticker，避免随机间隔被量化成 15 的倍数。
			s.runAutoPokeTick(ctx, bindingID, qq)
			timer := time.NewTimer(s.workerPokeWait(bindingID))
			defer timer.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-timer.C:
					s.runAutoPokeTick(ctx, bindingID, qq)
					timer.Reset(s.workerPokeWait(bindingID))
				}
			}
		}()
		go func() {
			feedFriendTicker := time.NewTicker(30 * time.Second)
			defer feedFriendTicker.Stop()
			s.runAutoFeedFriendTick(ctx, bindingID, qq)
			for {
				select {
				case <-ctx.Done():
					return
				case <-feedFriendTicker.C:
					s.runAutoFeedFriendTick(ctx, bindingID, qq)
				}
			}
		}()
		go func() {
			batheFriendTicker := time.NewTicker(30 * time.Second)
			defer batheFriendTicker.Stop()
			s.runAutoBatheFriendTick(ctx, bindingID, qq)
			for {
				select {
				case <-ctx.Done():
					return
				case <-batheFriendTicker.C:
					s.runAutoBatheFriendTick(ctx, bindingID, qq)
				}
			}
		}()
		go func() {
			friendSyncTicker := time.NewTicker(30 * time.Second)
			defer friendSyncTicker.Stop()
			s.runFriendPetSyncTick(ctx, bindingID, qq)
			for {
				select {
				case <-ctx.Done():
					return
				case <-friendSyncTicker.C:
					s.runFriendPetSyncTick(ctx, bindingID, qq)
				}
			}
		}()
		go func() {
			careTicker := time.NewTicker(5 * time.Second)
			defer careTicker.Stop()
			s.runPetCareTick(ctx, bindingID, qq)
			for {
				select {
				case <-ctx.Done():
					return
				case <-careTicker.C:
					s.runPetCareTick(ctx, bindingID, qq)
				}
			}
		}()
		go func() {
			// 10 秒 tick：自己福袋按 10 秒检测；好友路径内部仍按配置的 10–180 分钟间隔节流。
			coinBagTicker := time.NewTicker(time.Duration(coinBagSelfScanIntervalSeconds) * time.Second)
			defer coinBagTicker.Stop()
			s.runCoinBagTick(ctx, bindingID, qq)
			for {
				select {
				case <-ctx.Done():
					return
				case <-coinBagTicker.C:
					s.runCoinBagTick(ctx, bindingID, qq)
				case <-worker.coinBagTrigger:
					s.runCoinBagTick(ctx, bindingID, qq)
				}
			}
		}()
		// 好友福袋领取 goroutine：阻塞等待队列，每领一个等 10 秒再领下一个；随 binding ctx 退出。
		go func() {
			for {
				item := s.popCoinBagClaim(ctx, bindingID)
				if item == nil {
					return
				}
				s.claimOneFriendCoinBag(ctx, bindingID, *item)
				select {
				case <-ctx.Done():
					return
				case <-time.After(coinBagClaimInterval):
				}
			}
		}()
		// 每日福利独立于计划任务。
		go func() {
			timer := time.NewTimer(0)
			defer timer.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-worker.welfareTrigger:
				case <-timer.C:
				}
				timer.Reset(s.processWelfare(ctx, bindingID, qq, true))
			}
		}()
		// 摸一摸火花好友：60 秒 tick，内部按开关/当日是否已执行决定是否跑，每日实际只摸一轮。
		go func() {
			touchTicker := time.NewTicker(touchFriendTickInterval)
			defer touchTicker.Stop()
			s.runTouchFriendTick(ctx, bindingID, qq)
			for {
				select {
				case <-ctx.Done():
					return
				case <-touchTicker.C:
					s.runTouchFriendTick(ctx, bindingID, qq)
				}
			}
		}()
		s.runBinding(ctx, bindingID, qq)
		for {
			next := worker.nextInterval
			if next <= 0 {
				next = bindingTickInterval
			}
			timer := time.NewTimer(next)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
				timer.Stop()
				s.runBinding(ctx, bindingID, qq)
			}
		}
	}()
}

func (s *Scheduler) StopBinding(bindingID int64) {
	s.mu.Lock()
	worker := s.workers[bindingID]
	if worker != nil {
		delete(s.workers, bindingID)
	}
	s.mu.Unlock()
	if worker != nil {
		worker.cancel()
	}
}

func (s *Scheduler) restore(ctx context.Context) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, qq_number FROM qq_bindings WHERE
		EXISTS (SELECT 1 FROM pet_auto_control_configs c WHERE c.qq_binding_id = qq_bindings.id AND
			(c.enabled = 1 OR c.auto_poke_enabled = 1 OR c.auto_feed_enabled = 1 OR c.auto_bathe_enabled = 1
			OR c.auto_feed_friend_enabled = 1 OR c.auto_bathe_friend_enabled = 1 OR c.auto_coin_bag_self_enabled = 1
			OR c.auto_coin_bag_friend_enabled = 1 OR c.auto_daily_share_enabled = 1 OR c.auto_touch_friend_enabled = 1))
		OR EXISTS (SELECT 1 FROM pet_daily_welfare w WHERE w.qq_binding_id = qq_bindings.id AND w.enabled = 1)
		ORDER BY id`)
	if err != nil {
		s.log.Error("自动控制启动恢复扫描失败", "error", err)
		return
	}
	all := make([]struct {
		bindingID int64
		qq        string
	}, 0)
	for rows.Next() {
		var item struct {
			bindingID int64
			qq        string
		}
		if rows.Scan(&item.bindingID, &item.qq) != nil {
			continue
		}
		all = append(all, item)
	}
	readErr := rows.Err()
	rows.Close()
	if readErr != nil {
		s.log.Error("自动控制恢复列表读取中断", "error", readErr)
		return
	}
	for start := 0; start < len(all); start += startupRestoreBatchSize {
		end := min(start+startupRestoreBatchSize, len(all))
		if !s.runRestoreBatch(ctx, all[start:end]) {
			return
		}
	}
}

func (s *Scheduler) runRestoreBatch(ctx context.Context, batch []struct {
	bindingID int64
	qq        string
}) bool {
	for _, item := range batch {
		s.StartBinding(ctx, item.bindingID, item.qq)
	}
	if len(batch) < startupRestoreBatchSize {
		return true
	}
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (s *Scheduler) runBinding(parent context.Context, bindingID int64, qq string) {
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	rhythm, err := LoadRhythm(ctx, s.db, bindingID)
	if err != nil {
		s.beginActivityRound(bindingID, bindingTickInterval)
		return
	}
	detectionInterval := time.Duration(rhythm.DetectionIntervalSeconds) * time.Second
	worker := s.beginActivityRound(bindingID, detectionInterval)
	if pending, ok := s.pendingActivityRestrictions.Load(bindingID); ok {
		if err := s.persistActivityRestriction(ctx, bindingID, pending.(pendingActivityRestriction)); err == nil {
			s.pendingActivityRestrictions.Delete(bindingID)
		}
		return
	}
	config, err := LoadConfig(ctx, s.db, bindingID)
	if err != nil {
		return
	}
	if !config.Enabled {
		// 总开关关闭：不启动/鼓励主活动，但仍按框架实时真值对账，使显示与实际一致；
		// 独立子功能（喂食/洗护/福袋等）由各自 tick 继续运行，不受影响。
		s.reconcileDisabledBinding(ctx, bindingID, qq, config)
		return
	}
	now := timeutil.Current()
	today := now.Format("2006-01-02")
	waitingToStart := config.startGuard.blocked(now) || rhythm.QuietAt(now)
	var trackedWhileWaiting bool
	if waitingToStart {
		trackedWhileWaiting, err = hasTrackedActivity(ctx, s.db, bindingID)
		if err != nil || (!trackedWhileWaiting && config.LastResetDate == today) {
			return
		}
	}
	if reason, err := s.checkBindingReady(ctx, bindingID, qq); err != nil {
		if errors.Is(err, errBindingServiceCheck) || errors.Is(err, errBindingLoginSync) {
			// 服务检查/登录同步为临时可恢复状态（如 WS 抖动、节点重启、登录态同步中），静默等待下轮重试，不刷屏。
			// 节点重启期间的离线不是账号问题，重置离线宽限计时，避免节点连续崩溃后误关自动控制。
			s.clearOfflineGrace(bindingID)
			return
		}
		if errors.Is(err, errBindingOffline) {
			now := timeutil.Current()
			first := s.markOfflineGrace(bindingID, now)
			if now.Sub(first) < offlineGraceDuration {
				msg := fmt.Sprintf("检测到账号暂时离线，将自动重试；连续离线超过 %d 秒才停止", int(offlineGraceDuration.Seconds()))
				s.updateDiagnostic(bindingID, msg, "precheck", reason)
				return
			}
			// 离线只暂停执行，不覆盖用户开关或丢弃 story；恢复在线后自动继续。
			s.updateDiagnostic(bindingID, "账号离线，任务已暂停，上线后自动继续", "offline_wait", reason)
			return
		}
		s.disableBinding(bindingID, reason)
		return
	}
	s.clearOfflineGrace(bindingID)
	if config.EncourageProbability < 0 || config.EncourageProbability > 100 {
		config.EncourageProbability = 100
	}
	if config.LastResetDate != today {
		if err := resetDailyConfig(ctx, s.db, bindingID, today); err != nil {
			s.record(bindingID, "reset", "", "", false, "每日任务重置失败", err.Error())
			return
		}
		config, err = LoadConfig(ctx, s.db, bindingID)
		if err != nil || !config.Enabled {
			return
		}
		s.updateDiagnostic(bindingID, "每日00点已重置任务次数，保留跨日活动等待结算", "reset", "")
	}
	if waitingToStart && !trackedWhileWaiting {
		return
	}
	selfID := mustInt64(qq)
	petID := s.petID(ctx, selfID)
	if petID == "" {
		s.updateDiagnostic(bindingID, "暂未取得宠物信息，请确认已领养，稍后自动重试", "no_pet", "")
		return
	}
	statusData, err := s.client.GetPetActivityStatus(ctx, selfID, petID)
	if err != nil {
		s.record(bindingID, "status", "", "", false, err.Error(), "")
		return
	}
	status, ok := parseActivityStatus(statusData)
	if !ok {
		s.record(bindingID, "status", "", "", false, "活动状态格式无效", string(statusData))
		return
	}
	state, stateErr := LoadState(ctx, s.db, bindingID)
	if stateErr != nil {
		s.record(bindingID, "state", "", "", false, "自动控制状态读取失败", stateErr.Error())
		return
	}
	if state.CurrentStoryID == "" && !state.SettlementPending {
		if wait := state.activityCooldownRemaining(time.Now()); wait > 0 {
			s.scheduleActivityCheck(bindingID, worker, wait)
			return
		}
	}
	if state.ActivityStartedAt == "" && state.CurrentStoryID == status.StoryID && status.StartedAt > 0 {
		startedAt := time.Unix(status.StartedAt, 0).In(timeutil.Beijing).Format(time.RFC3339)
		if _, err := s.db.ExecContext(ctx, `UPDATE pet_auto_control_states SET activity_started_at = ?
			WHERE qq_binding_id = ? AND current_story_id = ? AND activity_started_at = ''`, startedAt, bindingID, state.CurrentStoryID); err != nil {
			return
		}
		state.ActivityStartedAt = startedAt
	}
	inProgress := activityInProgress(statusData, struct {
		StoryID          string `json:"story_id"`
		RemainingSeconds int64  `json:"remaining_seconds"`
	}{StoryID: strings.TrimSpace(status.StoryID), RemainingSeconds: status.RemainingSeconds})
	trackedEnded := trackedActivityEnded(state.CurrentStoryID, status.StoryID, inProgress) || state.SettlementPending
	if trackedEnded {
		if validActivities[state.CurrentActivity] && !state.SettlementPending {
			wait, err := s.settlementWait(ctx, bindingID, state.CurrentStoryID, timeutil.Current(), rhythm.SettlementWaitSeconds)
			if err != nil {
				s.record(bindingID, "settle", state.CurrentActivity, state.CurrentOption, false, "读取结算等待状态失败", err.Error())
				return
			}
			if wait > 0 {
				s.updateDiagnostic(bindingID, "活动已结束，等待设定的结算时间", "settle_wait", "")
				s.scheduleActivityCheck(bindingID, worker, min(wait, detectionInterval))
				return
			}
		}
		finishedStory := ""
		completedDuration := state.CurrentDuration
		if state.CurrentStoryID == status.StoryID {
			completedDuration = completedActivityDuration(state.CurrentDuration, status.DurationSeconds)
		}
		if !validActivities[state.CurrentActivity] {
			s.clearRunningActivity(bindingID, "已清理失效的活动状态，将继续执行计划", "recover")
		} else if err := s.settleTrackedActivity(ctx, s.client, bindingID, selfID, petID, state, completedDuration); err != nil {
			if errors.Is(err, errActivityStillRunning) {
				s.updateDiagnostic(bindingID, err.Error(), "settle_wait", "")
			} else {
				s.record(bindingID, "settle", state.CurrentActivity, state.CurrentOption, false, "结算未确认，保留原任务稍后重试", err.Error())
			}
			return
		} else {
			finishedStory = state.CurrentStoryID
		}
		// Only a confirmed completion arms the next round. The deadline is
		// persisted, so an early wake or process restart cannot skip it.
		if finishedStory != "" {
			s.scheduleActivityAfterSettlement(ctx, bindingID, worker)
		}
		return
	}
	if waitingToStart {
		// Preserve the existing tracked activity; do not start another one or
		// issue ancillary activity writes while this account is paused.
		return
	}
	if status.ExternalEnded && state.CurrentStoryID == "" {
		// 外部活动（手机/其他节点）已超过结算容差、f3 冻结：清除残留的 occupied 状态，
		// 重新走计划选择与 start（由真实返回决定能否开始），避免永久卡在"被雇佣或执行其他活动"。
		s.clearRunningActivity(bindingID, "外部活动已结束，将继续执行计划", "recover")
		state = State{}
	}
	if inProgress {
		_ = s.runPetCare(ctx, bindingID, qq, config)
		if state.CurrentStoryID == "" || status.StoryID != state.CurrentStoryID {
			// 节点断开重连后本地跟踪可能已被清空（CurrentStoryID=""），但框架实时活动仍在进行。
			// 若该活动是本节点活动（f1 能拿到状态码、非外部会话启动）且能匹配到未完成的计划项，
			// 直接重新认领并恢复跟踪，避免反复 occupied 导致当前活动完成次数丢失；其余情况维持等待。
			if state.CurrentStoryID == "" && !status.ExternalActivity && status.StateCode > 0 {
				if reclaimed, ok := s.tryReclaimActivity(ctx, bindingID, config, status); ok {
					state = reclaimed
				} else {
					s.clearRunningActivity(bindingID, "宠物正在被雇佣或执行其他活动，结束后将自动继续计划", "occupied")
					return
				}
			} else {
				s.clearRunningActivity(bindingID, "宠物正在被雇佣或执行其他活动，结束后将自动继续计划", "occupied")
				return
			}
		}
		currentActivity := activityFromStateCode(status.StateCode)
		if currentActivity == "" {
			currentActivity = state.CurrentActivity
		}
		// 冒险不鼓励；打工/学习每个活动固定鼓励 10 次，满 encouragePerActivity 后停止（不再用概率）。
		if currentActivity == "adventure" || state.EncourageCount >= encouragePerActivity {
			return
		}
		_, encourageErr := s.client.EncouragePet(s.guard(ctx, bindingID, mainActivity), selfID, petID, state.CurrentStoryID)
		// 135004（结算条件不满足，活动可能刚好结束）等常态业务码静默，仅记录真实异常；
		// 成功后把当前活动鼓励计数 +1 并持久化。
		if encourageErr != nil {
			if !isExpectedBusinessError(encourageErr, 135004) {
				s.record(bindingID, "encourage", currentActivity, state.CurrentOption, false, encourageErr.Error(), "")
			}
			return
		}
		state.EncourageCount = s.bumpEncourageCount(ctx, bindingID)
		s.record(bindingID, "encourage", currentActivity, state.CurrentOption, true, fmt.Sprintf("鼓励成功（第%d/%d次）", state.EncourageCount, encouragePerActivity), "")
		return
	}
	item, ok := nextPlanItem(config)
	if !ok {
		s.runPetCare(ctx, bindingID, qq, config)
		s.updateState(bindingID, false, "", "", "今日计划已完成", "complete", "")
		return
	}
	// 严格按顺序等待首个未完成条目，不能提前运行后面的计划。
	if minute, waiting := planWaitingUntil(item.ID, timeutil.Current()); waiting {
		s.runPetCare(ctx, bindingID, qq, config)
		s.updateDiagnostic(bindingID, fmt.Sprintf("等待北京时间 %02d:%02d 开始判断下一条计划", minute/60, minute%60), "wait_plan_start", "")
		return
	}
	activity := item.Activity
	option, subEventType, saved := savedWorkOption(item)
	if !saved {
		option, subEventType, saved = savedSchoolOption(item)
	}
	// 学习课程属性兜底：已保存课程若与所选学习属性不符（历史误选/数据错乱，如力量项存成魅力穿搭课），
	// 强制走动态重选，避免按错误属性上课。
	if saved && activity == "school" && !schoolOptionMatchesTarget(item.LearningTarget, subEventType) {
		option, subEventType, saved = "", 0, false
	}
	var optionsData []byte
	// 按雇佣榜实时状态筛选并按金币加成排序，旧计划仍遵守原全局开关。
	var hire mokant.HireTarget
	var hireCandidates []mokant.HireTarget
	var hireDecision *workHireDecision
	if item.Activity == "work" {
		switch item.WorkHireMode {
		case "":
			if config.AutoHireEnabled {
				hireCandidates, hireDecision = s.selectWorkHire(ctx, bindingID, selfID, qq, petID, config.AutoHireWhitelist)
			}
		case "none":
		default:
			hireCandidates, hireDecision = selectPolicyHire(ctx, s.db, s.client, bindingID, selfID, petID, item.WorkHireMode, item.WorkHireFriendQQ)
		}
	}
	if hireDecision != nil {
		defer s.logWorkHire(bindingID, hireDecision)
		if len(hireCandidates) > 0 {
			hire = hireCandidates[0]
		}
	}
	if !saved {
		var careerType, schoolStage int64
		// work 需要 current_career_type，school 需要 school_stage，都从 overview 动态获取。
		if activity == "work" || activity == "school" {
			overviewData, overviewErr := s.client.GetPetActivityOverview(ctx, selfID, petID, activity)
			if overviewErr != nil {
				s.record(bindingID, "overview", activity, "", false, overviewErr.Error(), "")
				return
			}
			decoded := decodeObject(overviewData)
			if number, ok := findNumber(decoded, "current_career_type"); ok {
				careerType = int64(number)
			}
			if number, ok := findNumber(decoded, "school_stage"); ok {
				schoolStage = int64(number)
			}
		}
		optionsData, err = s.client.GetPetActivityOptions(ctx, selfID, petID, activity, careerType, schoolStage)
		if err != nil {
			s.record(bindingID, "options", activity, "", false, err.Error(), "")
			return
		}
		selectedOption := item.WorkOption
		if activity == "school" {
			selectedOption = item.SchoolOption
		}
		var unavailableReason string
		option, subEventType, unavailableReason = pickOptionDetails(optionsData, activity, item.LearningTarget, selectedOption)
		if option == "" {
			s.runPetCare(ctx, bindingID, qq, config)
			message := "当前暂无符合计划的可用活动，等待下轮检查"
			if unavailableReason != "" {
				message = unavailableReason + "，等待下轮检查"
			}
			s.updateDiagnostic(bindingID, message, "wait_options", "")
			return
		}
	}
	prepareCtx := ctx
	flow, releaseFlow, flowErr := s.acquireIdlePetFlow(ctx, selfID, petID)
	if flowErr != nil {
		if errors.Is(flowErr, errActivityStillRunning) {
			s.updateDiagnostic(bindingID, "节点仍报告有活动占用，等待下轮检查", "occupied", "")
		} else {
			s.updateDiagnostic(bindingID, "发起前的活动状态核对失败，等待下轮检查", "start_precheck", flowErr.Error())
		}
		return
	}
	defer func() { releaseFlow() }()
	ctx = flow
	start := func(call context.Context, optionName string, subType int64, target mokant.HireTarget) (json.RawMessage, error, bool) {
		guarded := s.guardPlanStart(call, bindingID, item, target.Valid())
		result, startErr := s.client.StartPetActivity(guarded, selfID, petID, activity, optionName, subType, target)
		if hireDecision != nil {
			hireDecision.observeStart(startErr)
			hireDecision.bonus = hireDecision.bonuses[target.UIN]
			if target.Valid() && startErr != nil {
				hireDecision.errorMessage = fmt.Sprintf("好友 %s（金币加成 %d%%）：%s", target.UIN, hireDecision.bonus, startErr.Error())
				s.record(bindingID, "hire_check", "work", target.UIN, false,
					"雇佣开工失败："+hireDecision.errorMessage,
					fmt.Sprintf("friend_qq=%s bonus=%d error=%s", target.UIN, hireDecision.bonus, startErr.Error()))
			}
		}
		if errors.Is(startErr, mokant.ErrActionNotSent) {
			return nil, startErr, true
		}
		restricted := s.observeActivityStartError(call, bindingID, &config.startGuard, activity, optionName, startErr)
		return result, startErr, restricted
	}
	result, err, restricted := start(ctx, option, subEventType, hire)
	if restricted {
		return
	}
	// 候选按金币加成降序排列，游戏明确拒绝时才换下一位；结果不明时停止重试。
	for hire.Valid() && err != nil && isHireRejected(err) {
		if hireDecision != nil {
			hireDecision.gameRejected++
		}
		hireCandidates = hireCandidates[1:]
		if len(hireCandidates) > 0 {
			hire = hireCandidates[0]
		} else {
			hire = mokant.HireTarget{}
		}
		result, err, restricted = start(ctx, option, subEventType, hire)
		if restricted {
			return
		}
	}
	if err != nil {
		if isExpectedBusinessError(err, 135054) {
			// 宠物已出门（活动进行中，可能由手机/其他会话启动）：明确提示等待外部活动结束，
			// 不静默卡在旧状态（如历史 no_pet），不跳过计划项、不刷失败日志。
			s.clearRunningActivity(bindingID, "宠物正在被雇佣或执行其他活动，结束后将自动继续计划", "occupied")
			return
		}
		if isTransientStartFailure(err) {
			// 体力不足等临时常态条件：静默等待下轮重新查询状态，不跳过计划项、不刷失败。
			return
		}
		if isExpectedBusinessError(err, 135071) {
			// 宠物已升学：旧课程失效，重新查 overview/options 选当前阶段可做的课程并重试。
			// A confirmed rejection permits reselection, but option queries
			// must not hold the account's state-transition gate.
			releaseFlow()
			ctx = prepareCtx
			newOption, newSub, newOpts, ok := s.reselectSchoolOption(ctx, selfID, petID, item, option)
			if !ok {
				// 当前阶段暂无可做课程（常态空结果）：静默等待下轮，不刷失败。
				return
			}
			nextFlow, nextRelease, acquireErr := s.acquireIdlePetFlow(ctx, selfID, petID)
			if acquireErr != nil {
				return
			}
			ctx, releaseFlow = nextFlow, nextRelease
			result, err, restricted = start(ctx, newOption, newSub, mokant.HireTarget{})
			if restricted {
				return
			}
			option, subEventType, optionsData = newOption, newSub, newOpts
			if err != nil {
				if isTransientStartFailure(err) {
					return
				}
				if isPermanentStartFailure(err) {
					s.skipPlanItem(ctx, bindingID, item.ID)
					s.record(bindingID, "start", activity, option, false, "该课程只能上一次，已自动跳过该计划项", "")
					return
				}
				s.record(bindingID, "start", activity, option, false, err.Error(), "")
				return
			}
			// 重选启动成功，继续走下方 story_id 保存逻辑。
			// 把新阶段课程写回计划项，后续活动直接用新课程，避免每轮都先撞一次 135071 再重选。
			if saveErr := editPlanItem(ctx, s.db, bindingID, item.ID, func(latest *PlanItem) {
				if planItemStructureEqual(*latest, item) {
					latest.SchoolOption = newOption
					latest.SchoolSubEventType = &newSub
				}
			}); saveErr != nil {
				s.log.Error("升学后课程回写计划失败", "binding", bindingID, "error", saveErr)
			}
		} else {
			if isPermanentStartFailure(err) {
				s.skipPlanItem(ctx, bindingID, item.ID)
				s.record(bindingID, "start", activity, option, false, "该课程只能上一次，已自动跳过该计划项", "")
			} else {
				s.record(bindingID, "start", activity, option, false, err.Error(), "")
			}
			return
		}
	}
	storyID := findStartStoryID(result)
	if storyID == "" {
		s.record(bindingID, "start", activity, option, false, "活动启动结果缺少 story_id，未记录运行状态", string(result))
		return
	}
	s.clearActivityStartStreak(ctx, bindingID, &config.startGuard)
	duration := findActivityDuration(result, optionsData, option)
	if err := s.startPlanActivity(ctx, bindingID, item.ID, storyID, activity, option, duration); err != nil {
		s.record(bindingID, "start", activity, option, false, "活动已启动但运行状态保存失败", err.Error())
		return
	}
	if hireDecision != nil {
		if hire.Valid() {
			hireDecision.start = "started_with_friend"
		} else {
			hireDecision.start = "started_solo"
		}
	}
	// State transition and local tracking are committed. Do not hold the
	// account gate during logs, encouragement.
	releaseFlow()
	s.record(bindingID, "start", activity, option, true, "活动开始成功", string(result))
	// 雇佣成功：记录一条 hire 日志（option_name=好友QQ），并把本次打工时长计入该好友今日累计，
	// 满 4 小时后当天不再雇佣。
	if hire.Valid() {
		message := "已雇佣好友宠物一起打工"
		if hireDecision != nil {
			message = fmt.Sprintf("已雇佣好友宠物一起打工，金币加成 %d%%", hireDecision.bonus)
		}
		s.record(bindingID, "hire", activity, hire.UIN, true, message, string(result))
		accumulateHireSeconds(ctx, s.db, bindingID, hire.UIN, hire.PetID, timeutil.Current().Format("2006-01-02"), duration)
		s.feedHiredFriend(prepareCtx, bindingID, selfID, petID, storyID, hire)
	}
	// 活动刚启动立即鼓励一次（第 1 次）；后续活动进行中会继续鼓励到 encouragePerActivity 次。
	if activity != "adventure" {
		if _, encourageErr := s.client.EncouragePet(s.guard(ctx, bindingID, mainActivity), selfID, petID, storyID); encourageErr != nil {
			if !isExpectedBusinessError(encourageErr, 135004) {
				s.record(bindingID, "encourage", activity, option, false, encourageErr.Error(), "")
			}
		} else {
			cnt := s.bumpEncourageCount(ctx, bindingID)
			s.record(bindingID, "encourage", activity, option, true, fmt.Sprintf("鼓励成功（第%d/%d次）", cnt, encouragePerActivity), "")
		}
	}
}

func resetDailyConfig(ctx context.Context, db database.Store, bindingID int64, today string) error {
	// 全局定时重置和单账号轮询都可能先触发，日期和条目进度必须同一事务更新。
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	cfg, err := LoadConfig(ctx, tx, bindingID)
	if err != nil || cfg.LastResetDate == today {
		return err
	}
	for i := range cfg.Plan {
		item := &cfg.Plan[i]
		item.ExecutedCount, item.ExecutedSeconds = 0, 0
		item.Completed = false
	}
	if len(cfg.Plan) != 0 {
		if err := savePlanProgress(ctx, tx, bindingID, cfg.Plan); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE pet_auto_control_configs SET school_remaining = school_count, work_remaining = work_count, adventure_remaining = adventure_count, school_executed = 0, work_executed = 0, adventure_executed = 0, school_duration_executed = 0, work_duration_executed = 0, adventure_duration_executed = 0, auto_poke_daily_count = 0, auto_poke_last_run_at = NULL, auto_poke_last_friend_qq = '', auto_feed_friend_daily_count = 0, auto_feed_friend_last_run_at = NULL, auto_feed_friend_last_friend_qq = '', auto_bathe_friend_daily_count = 0, auto_bathe_friend_last_run_at = NULL, auto_bathe_friend_last_friend_qq = '', last_reset_date = ?, updated_at = ? WHERE qq_binding_id = ?`, today, timeutil.Now(), bindingID)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// pokeSkipMessage 标记「该好友本轮暂不可踩」，与真正成功的日志区分，供候选查询统计重试次数。
const pokeSkipMessage = "该好友暂不可踩，稍后重试"

// pokeMaxSkip 每个好友当天「暂不可踩」最多重试的次数，超过后当天不再选择，避免无限请求。
const pokeMaxSkip = 3

func autoPokeStarted(startTime string) bool {
	if startTime == "" {
		startTime = "00:00"
	}
	planned, err := time.ParseInLocation("15:04", startTime, timeutil.Beijing)
	if err != nil {
		return false
	}
	now := timeutil.Current()
	return !now.Before(time.Date(now.Year(), now.Month(), now.Day(), planned.Hour(), planned.Minute(), 0, 0, timeutil.Beijing))
}

func (s *Scheduler) runAutoPokeTick(parent context.Context, bindingID int64, qq string) {
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	config, err := LoadConfig(ctx, s.db, bindingID)
	if err != nil || !config.AutoPokeEnabled || !autoPokeStarted(config.AutoPokeStartTime) || s.quietNow(ctx, bindingID) {
		return
	}
	// 离线 / 登录同步中 / 服务检查中：静默跳过本轮，不调用接口、不记录。
	// 否则离线号每 15 秒 poke 必报“bot 不属于本节点”，产生大量无意义失败日志。
	if _, readyErr := s.checkBindingReady(ctx, bindingID, qq); readyErr != nil {
		return
	}
	s.runAutoPoke(ctx, bindingID, qq, config)
}

func (s *Scheduler) runAutoPoke(ctx context.Context, bindingID int64, qq string, config Config) bool {
	if !config.AutoPokeEnabled {
		return false
	}
	// 当前节点通过 qqpet_operation / friend.poke 提交宠物互动。
	// 随机节奏状态挂在 worker 上：先取 worker，后续每个分支都能据此设置下一次时间。
	s.mu.Lock()
	worker := s.workers[bindingID]
	s.mu.Unlock()
	if worker == nil {
		return false
	}
	if config.AutoPokeDailyLimit > 0 && config.AutoPokeDailyLimit <= config.AutoPokeDailyCount {
		// 已达每日上限：今天不再调用接口，按兜底节拍低频检查，避免动态 timer 忙等。
		worker.pokeNextAt = timeutil.Current().Add(pokeIdleRetry)
		return false
	}
	// worker.pokeNextAt 记录下一次允许踩的时间；未到点直接返回（动态 timer 本就在等该时刻）。
	now := timeutil.Current()
	if !worker.pokeNextAt.IsZero() && now.Before(worker.pokeNextAt) {
		return false
	}
	var friendQQ string
	today := timeutil.Current()
	todayStart := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, timeutil.Beijing).Format(time.RFC3339)
	err := s.db.QueryRowContext(ctx, `SELECT f.friend_qq FROM pet_friend_library_entries f
		WHERE f.qq_binding_id = ? AND f.has_pet = 1 AND f.pet_known=1 AND f.friend_qq != ?
		  AND NOT EXISTS (
		    SELECT 1 FROM pet_auto_control_logs l
		    WHERE l.qq_binding_id = f.qq_binding_id AND l.action = 'poke' AND (l.success = 1 OR l.message = '踩一踩已提交，效果待确认，今日不重复提交')
		      AND l.option_name = f.friend_qq AND l.created_at >= ?)
		  AND (
		    SELECT COUNT(*) FROM pet_auto_control_logs k
		    WHERE k.qq_binding_id = f.qq_binding_id AND k.action = 'poke' AND k.success = 0
		      AND k.option_name = f.friend_qq AND k.message = ? AND k.created_at >= ?
		  ) < ?
		ORDER BY (
		    SELECT COUNT(*) FROM pet_auto_control_logs k2
		    WHERE k2.qq_binding_id = f.qq_binding_id AND k2.action = 'poke' AND k2.success = 0
		      AND k2.option_name = f.friend_qq AND k2.message = ? AND k2.created_at >= ?
		  ) ASC, f.friend_qq ASC
		LIMIT 1`,
		bindingID, qq, todayStart,
		pokeSkipMessage, todayStart, pokeMaxSkip,
		pokeSkipMessage, todayStart).Scan(&friendQQ)
	if errors.Is(err, sql.ErrNoRows) {
		// 暂无可踩好友（今日可踩的都已踩完或都在跳过冷却）：按兜底节拍稍后再查，避免忙等。
		worker.pokeNextAt = timeutil.Current().Add(pokeIdleRetry)
		return false
	}
	if err != nil {
		s.record(bindingID, "poke", "", "", false, "自动踩一踩候选读取失败", err.Error())
		worker.pokeNextAt = timeutil.Current().Add(pokeIdleRetry)
		return true
	}
	// 发送前再次检查本账号发布的好友名单。
	if _, allowed, err := friendlibrary.Allowed(ctx, s.db, bindingID, friendQQ, friendlibrary.Poke); err != nil || !allowed {
		worker.pokeNextAt = timeutil.Current().Add(pokeIdleRetry)
		return false
	}
	result, err := s.client.LikePet(s.guard(ctx, bindingID, friendPoke), mustInt64(qq), map[string]any{"field_1": friendQQ})
	if err != nil {
		if errors.Is(err, mokant.ErrActionNotSent) {
			worker.pokeNextAt = timeutil.Current().Add(pokeIdleRetry)
			return false
		}
		if strings.Contains(err.Error(), "不属于本节点") {
			// bot 不在当前节点（离线/节点漂移，在线检查后仍可能偶发）：静默等待兜底节拍，不标记好友。
			worker.pokeNextAt = timeutil.Current().Add(pokeIdleRetry)
			return false
		}
		if strings.Contains(err.Error(), "API 已移除") {
			s.record(bindingID, "poke", "", friendQQ, false, "自动踩一踩不可用："+err.Error()+"；5 分钟后重试", err.Error())
			worker.pokeNextAt = timeutil.Current().Add(5 * time.Minute)
			return true
		}
		if _, ok := businessErrorCode(err); ok {
			// 好友侧常态业务码（无宠物/今日已点赞/已达上限/对方关闭等）：记为一次「暂不可踩」（success=false，
			// 不增加每日成功计数）。候选查询会先把没跳过的好友踩完，再重新选中该好友，当天最多重试 pokeMaxSkip 次，
			// 仍不可踩则当天放弃，避免对同一好友无限请求刷屏。
			s.record(bindingID, "poke", "", friendQQ, false, pokeSkipMessage, err.Error())
			// 该好友暂不可踩：同样按随机间隔顺延，下一拍再选其他好友，避免对接口高频重试。
			worker.pokeNextAt = timeutil.Current().Add(pokeRandomGap())
			return true
		}
		s.record(bindingID, "poke", "", friendQQ, false, "自动踩一踩失败："+err.Error(), err.Error())
		worker.pokeNextAt = timeutil.Current().Add(pokeRandomGap())
		return true
	}
	if !mokant.PetMutationVerified(result, "friend.poke") {
		s.record(bindingID, "poke", "", friendQQ, false, "踩一踩已提交，效果待确认，今日不重复提交", string(result))
		worker.pokeNextAt = timeutil.Current().Add(pokeRandomGap())
		return true
	}
	runAt := timeutil.Current()
	runAtStr := runAt.Format(time.RFC3339)
	_, err = s.db.ExecContext(ctx, "UPDATE pet_auto_control_configs SET auto_poke_daily_count = auto_poke_daily_count + 1, auto_poke_last_run_at = ?, auto_poke_last_friend_qq = ?, updated_at = ? WHERE qq_binding_id = ?", runAtStr, friendQQ, runAtStr, bindingID)
	s.record(bindingID, "poke", "", friendQQ, err == nil, "自动踩一踩成功", string(result))
	// 成功踩完一个好友：按随机 10~30 秒顺延下一次允许时间，保证好友之间随机拟人间隔。
	worker.pokeNextAt = runAt.Add(pokeRandomGap())
	return true
}

// friendPetSyncBatch 每轮最多探测的好友数量；配合 30s ticker，把请求速率压到极低水平。
const friendPetSyncBatch = 3

// —— 摸一摸火花好友（每日一轮）——
// 拉关系目录，仅对有火花的好友先取真实 pet_id 再摸；同一好友每日仅首次有效，touch 只提交一次不重试。
const (
	touchFriendTickInterval = 60 * time.Second // 驱动 ticker 节拍
	// touchFriendRunTimeout：单轮全量遍历的兜底上限。实际超时按火花好友数量动态计算，
	// 这里只在异常（数量异常多/卡死）时兜底，避免无限占用。
	touchFriendRunTimeout = 100 * time.Minute
	// 每个好友之间随机等待 10~30 秒，模拟真人节奏，避免固定高频被检测。
	touchFriendGapMin = 10 * time.Second
	touchFriendGapMax = 30 * time.Second
	// touchFriendPerFriendBudget：动态超时里，每个好友除等待外的网络/处理耗时余量。
	touchFriendPerFriendBudget = 6 * time.Second
)

// randomGapBetween 返回 [min, max] 之间（含两端、按整秒）的随机等待时长。
func randomGapBetween(min, max time.Duration) time.Duration {
	span := int(max-min) / int(time.Second)
	return min + time.Duration(rand.Intn(span+1))*time.Second
}

// touchFriendRandomGap 返回 [touchFriendGapMin, touchFriendGapMax] 之间的随机等待时长。
func touchFriendRandomGap() time.Duration {
	return randomGapBetween(touchFriendGapMin, touchFriendGapMax)
}

// pokeRandomGap 返回踩一踩好友之间的随机间隔（10~30 秒）。
func pokeRandomGap() time.Duration {
	return randomGapBetween(touchFriendGapMin, touchFriendGapMax)
}

// pokeIdleRetry 是没有可执行动作（达上限/无候选/节点漂移）时的兜底检查节拍，避免动态 timer 忙等。
const pokeIdleRetry = 15 * time.Second

// workerPokeWait 保留未来的执行时间；没有未来计划时使用兜底节拍。
// tick 可能因配置关闭、离线或查询失败提前返回，不能对已过期的 pokeNextAt 返回 0，
// 否则动态 timer 会立即反复触发，形成持续读库的忙循环。
func (s *Scheduler) workerPokeWait(bindingID int64) time.Duration {
	s.mu.Lock()
	worker := s.workers[bindingID]
	s.mu.Unlock()
	if worker == nil || worker.pokeNextAt.IsZero() {
		return pokeIdleRetry
	}
	if d := time.Until(worker.pokeNextAt); d > 0 {
		return d
	}
	return pokeIdleRetry
}

// runTouchFriendTick 独立 tick：预检查开关/在线/当日是否已执行，通过后加锁执行完整流程。
func (s *Scheduler) runTouchFriendTick(parent context.Context, bindingID int64, qq string) {
	preCtx, preCancel := context.WithTimeout(parent, 10*time.Second)
	cfg, err := LoadConfig(preCtx, s.db, bindingID)
	if err == nil && cfg.AutoTouchFriendEnabled && !s.quietNow(preCtx, bindingID) {
		if _, readyErr := s.checkBindingReady(preCtx, bindingID, qq); readyErr == nil {
			s.mu.Lock()
			worker := s.workers[bindingID]
			s.mu.Unlock()
			if worker != nil && worker.touchFriendMu.TryLock() {
				runCtx, cancel := context.WithTimeout(parent, touchFriendRunTimeout)
				preCancel()
				func() {
					defer worker.touchFriendMu.Unlock()
					defer cancel()
					if err := s.syncTouchFriendSparks(runCtx, bindingID, mustInt64(qq)); err != nil {
						s.record(bindingID, "touch_friend", "", "", false, "火花关系同步失败："+err.Error(), "")
						return
					}
					cfg, err := LoadConfig(runCtx, s.db, bindingID)
					if err != nil || touchFriendDoneToday(cfg) {
						return
					}
					s.runTouchFriend(runCtx, bindingID, qq)
				}()
				return
			}
		}
	}
	preCancel()
}

// touchFriendDoneToday 按北京日期判断今天是否已摸过一轮（LastRunAt 日期 == 今天）。
func touchFriendDoneToday(cfg Config) bool {
	if strings.TrimSpace(cfg.AutoTouchFriendLastRunAt) == "" {
		return false
	}
	last, err := time.Parse(time.RFC3339, cfg.AutoTouchFriendLastRunAt)
	if err != nil {
		return false
	}
	y1, m1, d1 := last.In(timeutil.Beijing).Date()
	y2, m2, d2 := timeutil.Current().Date()
	return y1 == y2 && m1 == m2 && d1 == d2
}

// runTouchFriend 只读已手动发布的固定库，对库内火花好友取真实 pet_id 并摸一摸（不重试）。
// touch 接口本身不返回奖励，且同账号的 poke/福袋/喂食等并发执行、金币读数会抖动，
// 无法把单次金币可靠归因到某一次触摸，因此这里只记录“成功摸了哪个好友”，不再臆断金币，
// 实际金币/心情奖励以系统到账（手机端流水）为准。
func (s *Scheduler) runTouchFriend(ctx context.Context, bindingID int64, qq string) {
	selfID := mustInt64(qq)
	library, err := friendlibrary.Load(ctx, s.db, bindingID)
	if err != nil {
		s.record(bindingID, "touch_friend", "", "", false, "固定好友库读取失败", err.Error())
		return
	}
	if !library.Initialized {
		s.record(bindingID, "touch_friend", "", "", false, "摸一摸未执行：尚未建立固定好友库，请先刷新好友列表", "")
		return
	}
	eligible := 0
	for _, item := range library.Friends {
		if item.HasSpark && item.FriendQQ != qq {
			eligible++
		}
	}
	if eligible == 0 {
		s.record(bindingID, "touch_friend", "", "", false, "摸一摸未执行：固定好友库没有已确认的火花好友，请刷新好友列表同步关系", "")
		s.markTouchFriendDone(ctx, bindingID)
		return
	}
	friends := make([]mokant.RelationFriend, 0, len(library.Friends))
	for _, item := range library.Friends {
		friends = append(friends, mokant.RelationFriend{FriendUIN: item.FriendQQ, Nickname: item.Nickname, HasSpark: item.HasSpark})
	}
	// 加载今日已成功摸过的好友：每个好友每天只结算一次，重启/重跑时跳过已摸的，从断点继续。
	doneSet := loadTouchFriendDoneSet(ctx, s.db, bindingID)
	// 按「剩余待摸」火花好友数量动态计算本轮超时：每个好友预留「最大等待 + 网络处理余量」，
	// 再加固定启动余量；随机 10~30 秒节奏下整轮可能持续数十分钟，不能用固定短超时。
	remaining := 0
	for _, f := range friends {
		if f.HasSpark && strings.TrimSpace(f.FriendUIN) != "" && !doneSet[f.FriendUIN] {
			remaining++
		}
	}
	dynamicTimeout := time.Duration(remaining)*(touchFriendGapMax+touchFriendPerFriendBudget) + 30*time.Second
	if dynamicTimeout > touchFriendRunTimeout {
		dynamicTimeout = touchFriendRunTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, dynamicTimeout)
	defer cancel()
	ctx = runCtx

	touched, skipped, failed := 0, 0, 0
	for _, f := range friends {
		if !f.HasSpark || strings.TrimSpace(f.FriendUIN) == "" {
			continue
		}
		if doneSet[f.FriendUIN] {
			// 今日已成功摸过该好友（金币/心情已结算），当天再摸无效，直接跳过且不消耗等待。
			continue
		}
		select {
		case <-ctx.Done():
			s.record(bindingID, "touch_friend", "", "", false,
				fmt.Sprintf("摸火花好友超时（已提交%d个），奖励以系统到账为准", touched), errorText(ctx.Err()))
			return
		case <-time.After(touchFriendRandomGap()):
		}
		didTouch, didSkip, err := s.touchLibraryFriendResult(ctx, bindingID, selfID, f.FriendUIN)
		if errors.Is(err, mokant.ErrActionNotSent) {
			return
		}
		if err != nil {
			failed++
		}
		if didTouch {
			touched++
		}
		if didSkip {
			skipped++
		}
	}
	if failed == 0 {
		s.markTouchFriendDone(ctx, bindingID)
	}
	// 本次没有新摸任何好友（全部今日已摸过）：只更新完成标记，不再写“提交0个”的汇总噪声。
	if touched == 0 {
		return
	}
	s.record(bindingID, "touch_friend", "", "", true,
		fmt.Sprintf("摸火花好友完成（提交%d个，跳过%d个），奖励以系统到账为准", touched, skipped), "")
}

// loadTouchFriendTodayStats 统计北京时间今日 0 点起摸火花好友的成功触摸条数。
// touch 接口不返回奖励、且同账号其他自动化并发，金币无法可靠归因，故只统计成功摸了多少个好友。
func loadTouchFriendTodayStats(ctx context.Context, db database.Store, bindingID int64) (int64, int64) {
	today := timeutil.Current()
	todayStart := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, timeutil.Beijing).Format(time.RFC3339)
	rows, err := db.QueryContext(ctx, `SELECT details FROM pet_auto_control_logs
		WHERE qq_binding_id = ? AND action = 'touch_friend' AND success = 1 AND created_at >= ?`, bindingID, todayStart)
	if err != nil {
		return 0, 0
	}
	defer rows.Close()
	var count int64
	for rows.Next() {
		var details string
		if err := rows.Scan(&details); err != nil {
			continue
		}
		if strings.TrimSpace(details) == "" {
			continue
		}
		var d struct {
			FriendUIN string `json:"friend_uin"`
		}
		if json.Unmarshal([]byte(details), &d) != nil || d.FriendUIN == "" {
			continue
		}
		count++
	}
	return count, 0
}

// loadTouchFriendDoneSet 返回北京时间今日已成功摸过的好友 QQ 集合。
// 每个好友每天仅首次触摸有效（金币/心情只结算一次），因此重启或重跑时用它跳过已摸好友，
// 从断点继续，避免重复触摸浪费随机等待并产生重复日志。失败记录（success=0）不计入，仍会重试。
func loadTouchFriendDoneSet(ctx context.Context, db database.Store, bindingID int64) map[string]bool {
	done := map[string]bool{}
	today := timeutil.Current()
	todayStart := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, timeutil.Beijing).Format(time.RFC3339)
	rows, err := db.QueryContext(ctx, `SELECT details FROM pet_auto_control_logs
		WHERE qq_binding_id = ? AND action = 'touch_friend' AND success = 1 AND created_at >= ?`, bindingID, todayStart)
	if err != nil {
		return done
	}
	defer rows.Close()
	for rows.Next() {
		var details string
		if err := rows.Scan(&details); err != nil || strings.TrimSpace(details) == "" {
			continue
		}
		var d struct {
			FriendUIN string `json:"friend_uin"`
		}
		if json.Unmarshal([]byte(details), &d) != nil || d.FriendUIN == "" {
			continue
		}
		done[d.FriendUIN] = true
	}
	return done
}

// markTouchFriendDone 回写本次执行时间，供展示与当日节流。
func (s *Scheduler) markTouchFriendDone(ctx context.Context, bindingID int64) {
	now := timeutil.Now()
	_, _ = s.db.ExecContext(ctx, "UPDATE pet_auto_control_configs SET auto_touch_friend_last_run_at = ?, updated_at = ? WHERE qq_binding_id = ?",
		now, now, bindingID)
}

func (s *Scheduler) resolveProtocolFor(selfID int64) int64 {
	if id, _, ok := s.client.CachedProtocolID(selfID); ok {
		return id
	}
	return mokant.DefaultProtocolID
}

// errorText 安全提取错误文本，nil 时返回空串。
func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// runFriendPetSyncTick 在线时渐进补全好友 Pet ID（静默、低频），供自动喂食好友/自动踩一踩直接使用。
// 每轮只补 friendPetSyncBatch 个、且只在该号在线时运行，避免请求风暴。
func (s *Scheduler) runFriendPetSyncTick(parent context.Context, bindingID int64, qq string) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	if _, readyErr := s.checkBindingReady(ctx, bindingID, qq); readyErr != nil {
		return
	}
	s.runFriendPetSync(ctx, bindingID, qq)
}

func (s *Scheduler) runFriendPetSync(ctx context.Context, bindingID int64, qq string) {
	now := timeutil.Now()
	today := timeutil.Current()
	dayStart := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, timeutil.Beijing)
	// 优先补“旧标记有宠物但缺 pet_id”的；无宠物的当天探测过一次即冷却，避免重复请求。
	// 冷却依据专用的 pet_checked_at，不用 updated_at（列表同步会把新好友 updated_at 写成当天，
	// 导致框架节点迁移/首次刷新后的新好友整页跳过、永远补不上 pet_id）。
	rows, err := s.db.QueryContext(ctx, `SELECT f.friend_qq FROM qq_friends f
		LEFT JOIN pet_friend_checks c ON c.qq_binding_id = f.qq_binding_id AND c.friend_qq = f.friend_qq AND c.kind = 'pet_sync'
		WHERE f.qq_binding_id=? AND COALESCE(f.pet_id,'')='' AND f.friend_qq NOT LIKE '2854%' AND f.friend_qq <> ?
		  AND COALESCE(c.retry_after, 0) <= ?
		  AND (f.has_pet=1 OR (COALESCE(f.has_pet,0)=0 AND (COALESCE(f.pet_checked_at,'')='' OR f.pet_checked_at < ?)))
		ORDER BY COALESCE(c.checked_at, 0) ASC, f.has_pet DESC, f.friend_qq ASC LIMIT ?`,
		bindingID, qq, today.Unix(), dayStart.Format(time.RFC3339), friendPetSyncBatch)
	if err != nil {
		return
	}
	friends := make([]string, 0, friendPetSyncBatch)
	for rows.Next() {
		var friendQQ string
		if rows.Scan(&friendQQ) != nil {
			rows.Close()
			return
		}
		friends = append(friends, friendQQ)
	}
	readErr := rows.Err()
	rows.Close()
	if readErr != nil {
		return
	}
	for _, friendQQ := range friends {
		if s.beginFriendCheck(ctx, bindingID, friendQQ, "pet_sync") != nil {
			return
		}
		foundPetID, hasPet, recognized, petData, inspectErr := s.client.InspectFriendPet(ctx, mustInt64(qq), friendQQ)
		if inspectErr != nil {
			s.recordTaskFailure(bindingID, "friend_sync", friendQQ, "好友宠物资料同步", inspectErr)
			_ = s.finishFriendCheck(ctx, bindingID, friendQQ, "pet_sync", true, 0)
			// 节点漂移/不在线：本轮停止，等待下一轮；其他错误跳过该好友。
			if strings.Contains(inspectErr.Error(), "不属于本节点") || s.pauseRestrictedFriendCare(ctx, bindingID, inspectErr) {
				return
			}
			continue
		}
		if !recognized {
			_ = s.finishFriendCheck(ctx, bindingID, friendQQ, "pet_sync", true, 0)
			continue
		}
		if s.finishFriendCheck(ctx, bindingID, friendQQ, "pet_sync", false, 10*time.Minute) != nil {
			return
		}
		if hasPet {
			if foundPetID != "" {
				_, _ = s.db.ExecContext(ctx, `UPDATE qq_friends SET has_pet=1,pet_id=?,pet_data=?,pet_checked_at=?,updated_at=? WHERE qq_binding_id=? AND friend_qq=? AND COALESCE(pet_id,'')=''`, foundPetID, string(petData), now, now, bindingID, friendQQ)
			} else {
				// 有宠物但暂未取到复合 ID：标记有宠物、刷新探测时间，下轮再补 pet_id。
				_, _ = s.db.ExecContext(ctx, `UPDATE qq_friends SET has_pet=1,pet_checked_at=?,updated_at=? WHERE qq_binding_id=? AND friend_qq=? AND COALESCE(pet_id,'')=''`, now, now, bindingID, friendQQ)
			}
		} else {
			_, _ = s.db.ExecContext(ctx, `UPDATE qq_friends SET has_pet=0,pet_id='',pet_data=NULL,pet_checked_at=?,updated_at=? WHERE qq_binding_id=? AND friend_qq=?`, now, now, bindingID, friendQQ)
		}
	}
}

func (s *Scheduler) runAutoFeedFriendTick(parent context.Context, bindingID int64, qq string) {
	// 重入保护：上一轮尚未结束（框架排队/补货重试）时跳过本轮，避免同一好友并发重复喂食。
	s.mu.Lock()
	worker := s.workers[bindingID]
	s.mu.Unlock()
	if worker == nil {
		return
	}
	if !worker.feedFriendMu.TryLock() {
		return
	}
	defer worker.feedFriendMu.Unlock()
	// 超时放宽到 25s：候选后需 petID + 补货检查 + 喂食，框架高并发时单次请求可能排队数秒，
	// 原 12s 会在框架已实际喂食后误判超时、不计数。
	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	defer cancel()
	config, err := LoadConfig(ctx, s.db, bindingID)
	if err != nil || !config.AutoFeedFriendEnabled || s.quietNow(ctx, bindingID) {
		return
	}
	// 离线 / 登录同步中 / 服务检查中：静默跳过，不调用接口、不记录。
	if _, readyErr := s.checkBindingReady(ctx, bindingID, qq); readyErr != nil {
		return
	}
	s.runAutoFeedFriend(ctx, bindingID, qq, config)
}

// careCandidate 好友照料（喂食/洗护）候选。
type careCandidate struct {
	friendQQ    string
	friendPetID string
	countToday  int64
}

// pickCareCandidate 在单轮内遍历候选好友：实时读取状态，跳过当前未达照料阈值（不需要照料）的好友，
// 返回第一个需要照料的候选，并持久化检查顺序，使后续轮次能覆盖整份名单。
// 背景：阈值静默跳过不更新任何排序状态，若仍用 LIMIT 1 只选头部好友，头部好友一旦长期不需要照料
// （如清洁度下降慢、长期保持干净），就会永久阻塞，后面真正需要照料的好友永远轮不到。
// useHunger=true 按饥饿度判断（喂食），false 按清洁度判断（洗护）；未知状态退避，不盲目消耗用品。
func (s *Scheduler) pickCareCandidate(
	ctx context.Context,
	bindingID int64,
	selfQQ string,
	action string,
	msgSuccess string,
	msgSkipped string,
	whitelist []string,
	threshold int64,
	useHunger bool,
) (careCandidate, bool, error) {
	today := timeutil.Current()
	todayStart := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, timeutil.Beijing).Format(time.RFC3339)
	query := `SELECT f.friend_qq, COALESCE(f.pet_id, ''),
  COALESCE((SELECT COUNT(*) FROM pet_auto_control_logs l WHERE l.qq_binding_id = f.qq_binding_id AND l.action = ? AND l.success = 1 AND l.message = ? AND l.option_name = f.friend_qq AND l.created_at >= ?), 0) AS done_today
FROM qq_friends f
LEFT JOIN pet_friend_checks c ON c.qq_binding_id = f.qq_binding_id AND c.friend_qq = f.friend_qq AND c.kind = ?
WHERE f.qq_binding_id = ? AND f.has_pet = 1 AND f.pet_id <> '' AND f.friend_qq != ?
  AND COALESCE(c.retry_after, 0) <= ?`
	queryArgs := []interface{}{action, msgSuccess, todayStart, action, bindingID, selfQQ, today.Unix()}
	if len(whitelist) > 0 {
		placeholders := strings.Repeat("?,", len(whitelist))
		placeholders = placeholders[:len(placeholders)-1]
		query += " AND f.friend_qq IN (" + placeholders + ")"
		for _, w := range whitelist {
			queryArgs = append(queryArgs, w)
		}
	}
	query += " ORDER BY COALESCE(c.checked_at, 0) ASC, done_today ASC, f.friend_qq ASC LIMIT ?"
	queryArgs = append(queryArgs, careCandidateScanLimit)

	// 先把候选完整读到内存并立即关闭 rows：连接池 MaxOpenConns=1，若持有外层 rows 游标期间
	// 在循环内做网络请求（friendCareState），网络往返会长期占用唯一连接，导致其他 goroutine 的
	// DB 操作全部超时（自死锁）。因此必须先释放连接，再在内存切片上做网络判断。
	rows, err := s.db.QueryContext(ctx, query, queryArgs...)
	if err != nil {
		return careCandidate{}, false, err
	}
	var pending []careCandidate
	for rows.Next() {
		var cand careCandidate
		if scanErr := rows.Scan(&cand.friendQQ, &cand.friendPetID, &cand.countToday); scanErr != nil {
			rows.Close()
			return careCandidate{}, false, scanErr
		}
		pending = append(pending, cand)
	}
	readErr := rows.Err()
	rows.Close()
	if readErr != nil {
		return careCandidate{}, false, readErr
	}

	selfID := mustInt64(selfQQ)
	for _, cand := range pending {
		if err := s.beginFriendCheck(ctx, bindingID, cand.friendQQ, action); err != nil {
			return careCandidate{}, false, err
		}
		profile, err := s.client.GetFriendPetProfile(ctx, selfID, cand.friendQQ, "")
		if err != nil {
			_ = s.finishFriendCheck(ctx, bindingID, cand.friendQQ, action, true, 0)
			if s.pauseRestrictedFriendCare(ctx, bindingID, err) || ctx.Err() != nil {
				return careCandidate{}, false, err
			}
			continue
		}
		petID, hunger, cleanliness, gotHunger, gotCleanliness := parseCareState(profile)
		if petID == "" || useHunger && !gotHunger || !useHunger && !gotCleanliness {
			if err := s.finishFriendCheck(ctx, bindingID, cand.friendQQ, action, true, 0); err != nil {
				return careCandidate{}, false, err
			}
			continue
		}
		if petID != cand.friendPetID {
			if _, err := s.db.ExecContext(ctx, `UPDATE qq_friends SET pet_id = ?, pet_data = ?, pet_checked_at = ?
				WHERE qq_binding_id = ? AND friend_qq = ?`, petID, string(profile), timeutil.Now(), bindingID, cand.friendQQ); err != nil {
				return careCandidate{}, false, err
			}
			cand.friendPetID = petID
		}
		if useHunger {
			// 不饿（饥饿度高于阈值）：跳过，继续检查下一个候选。
			if gotHunger && hunger > float64(threshold) {
				if err := s.finishFriendCheck(ctx, bindingID, cand.friendQQ, action, false, 2*time.Minute); err != nil {
					return careCandidate{}, false, err
				}
				continue
			}
		} else {
			// 不脏（清洁度高于阈值）：跳过，继续检查下一个候选。
			if gotCleanliness && cleanliness > float64(threshold) {
				if err := s.finishFriendCheck(ctx, bindingID, cand.friendQQ, action, false, 2*time.Minute); err != nil {
					return careCandidate{}, false, err
				}
				continue
			}
		}
		// 仅对已确认需要照料且 pet_id 匹配的好友执行动作。
		return cand, true, nil
	}
	// 扫描到的候选当前都不需要照料。
	return careCandidate{}, false, nil
}

// runAutoFeedFriend 为有宠物且已绑定 Pet ID 的好友喂食：同一好友当天可多次喂食，
// 候选按「今日成功喂食次数」升序（均匀遍历，先让每位好友各喂一次，再循环），
// 临时失败按好友退避，不将任意业务错误归为当日永久跳过。
func (s *Scheduler) runAutoFeedFriend(ctx context.Context, bindingID int64, qq string, config Config) bool {
	if !config.AutoFeedFriendEnabled {
		return false
	}
	if config.AutoFeedFriendDailyLimit > 0 && config.AutoFeedFriendDailyLimit <= config.AutoFeedFriendDailyCount {
		return false
	}
	// 间隔取用户配置；驱动 ticker 为 30s，下限 30s。
	interval := time.Duration(config.AutoFeedFriendInterval) * time.Second
	if interval < 30*time.Second {
		interval = 30 * time.Second
	}
	if config.AutoFeedFriendLastRunAt != "" {
		last, err := time.Parse(time.RFC3339, config.AutoFeedFriendLastRunAt)
		if err == nil && timeutil.Current().Before(last.Add(interval)) {
			return false
		}
	}
	// 单轮内遍历候选：跳过当前不饿的好友，找到第一个需要喂食的好友，
	// 避免头部不饿好友因静默跳过且不更新排序而永久阻塞后面真正需要喂食的好友。
	whitelist := normalizeWhitelist(config.AutoFeedFriendWhitelist)
	cand, found, candErr := s.pickCareCandidate(ctx, bindingID, qq, "feed_friend",
		msgFeedFriendSuccess, msgFeedFriendSkipped, whitelist, config.AutoFeedFriendThreshold, true)
	if candErr != nil {
		s.record(bindingID, "feed_friend", "", "", false, "自动喂食好友候选读取失败", candErr.Error())
		return true
	}
	if !found {
		return false
	}
	friendQQ, friendPetID := cand.friendQQ, cand.friendPetID
	selfID := mustInt64(qq)
	ownPetID := s.petID(ctx, selfID)
	// 确定实际喂食的 food_id：用户显式选择则用选择；留空则解析默认饼干。
	effectiveFoodID := strings.TrimSpace(config.AutoFeedFriendFoodID)
	if effectiveFoodID == "" && ownPetID != "" {
		effectiveFoodID = s.resolveFoodIDByName(ctx, selfID, ownPetID, "饼干")
	}
	// 喂食好友消耗自己的食物，先检查所选食物库存。
	if ownPetID != "" && effectiveFoodID != "" {
		restocked, stockErr := s.ensureFoodItemStock(ctx, bindingID, selfID, ownPetID, effectiveFoodID)
		if stockErr != nil {
			if errors.Is(stockErr, mokant.ErrActionNotSent) {
				return false
			}
			s.recordTaskFailure(bindingID, "buy_food", effectiveFoodID, "喂食好友前补货", stockErr)
			inventory, readErr := s.client.GetFeedTimesInfo(ctx, selfID, ownPetID)
			remaining, known := findItemStockByID(inventory, effectiveFoodID, "food_id")
			if readErr != nil || !known || remaining <= 0 {
				return true
			}
		} else if restocked {
			s.record(bindingID, "buy_food", "", effectiveFoodID, true, "库存不足，已自动购买 10 个用于喂食好友", "")
		}
	}
	doFeed := func() (json.RawMessage, error) {
		return s.client.FeedFriendPet(s.guard(ctx, bindingID, friendFeed), selfID, friendQQ, friendPetID, effectiveFoodID, config.AutoFeedFriendType)
	}
	result, err := doFeed()
	if err != nil && isExpectedBusinessError(err, 1000210) && ownPetID != "" && effectiveFoodID != "" {
		// 1000210=自己食物不足：按所选食物补货后重试一次，不标记好友。
		restocked, buyErr := s.ensureFoodItemStock(ctx, bindingID, selfID, ownPetID, effectiveFoodID)
		if buyErr != nil {
			if errors.Is(buyErr, mokant.ErrActionNotSent) {
				return false
			}
			s.recordTaskFailure(bindingID, "buy_food", effectiveFoodID, "食物不足补货", buyErr)
		} else if restocked {
			s.record(bindingID, "buy_food", "", effectiveFoodID, true, "已自动购买 10 个所选食物", "")
		}
		result, err = doFeed()
	}
	if err != nil {
		if errors.Is(err, mokant.ErrActionNotSent) {
			return false
		}
		if strings.Contains(err.Error(), "不属于本节点") {
			// bot 不在当前节点：静默等待下轮，不标记好友。
			return false
		}
		if isExpectedBusinessError(err, 1000210) {
			// 补货后仍食物不足：本轮静默，不标记好友，下轮再试。
			return true
		}
		_ = s.finishFriendCheck(ctx, bindingID, friendQQ, "feed_friend", true, 0)
		s.pauseRestrictedFriendCare(ctx, bindingID, err)
		s.record(bindingID, "feed_friend", "", friendQQ, false, "自动喂食好友失败", err.Error())
		return true
	}
	effective, effectErr := friendCareEffect(result, true)
	if effectErr != nil || !effective {
		_ = s.finishFriendCheck(ctx, bindingID, friendQQ, "feed_friend", effectErr != nil, 5*time.Minute)
		if effectErr != nil {
			s.record(bindingID, "feed_friend", "", friendQQ, false, "喂食效果未确认，不计成功", string(result))
		}
		return false
	}
	_ = s.finishFriendCheck(ctx, bindingID, friendQQ, "feed_friend", false, interval)
	if err := s.saveFriendCareSuccess(ctx, bindingID, friendQQ, "feed_friend", result); err != nil {
		s.record(bindingID, "feed_friend", "", friendQQ, false, "喂食已返回成功，但本地记账失败，请核对状态", err.Error())
	}
	return true
}

// ensureBathItemStock 确保指定洗护用品库存充足：库存低于 5 时自动购买 10 个。
// 返回 restocked 表示本次是否发生补货；ownPetID 用于下单接口的 account 字段。
func (s *Scheduler) ensureBathItemStock(ctx context.Context, bindingID, selfID int64, ownPetID, itemID string) (bool, error) {
	inventory, err := s.client.GetPetBathInventory(ctx, selfID)
	if err != nil {
		return false, err
	}
	if mokant.PetOperationResponse(inventory, "bath.inventory") != nil {
		return s.restockNormalizedBath(s.guard(ctx, bindingID, friendBathe), bindingID, selfID, ownPetID, itemID, inventory)
	}
	stock, found := mokant.BathStock(inventory, itemID)
	if !found {
		stock, found = findItemStockByID(inventory, itemID, "item_id")
	}
	if !found {
		stock = 0
	}
	if stock >= 5 {
		return false, nil
	}
	if _, err := s.client.BuyPetBathItem(s.guard(ctx, bindingID, friendBathe), selfID, ownPetID, itemID, 10); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Scheduler) runAutoBatheFriendTick(parent context.Context, bindingID int64, qq string) {
	// 重入保护：上一轮尚未结束（框架排队/补货重试）时跳过本轮，避免同一好友并发重复清洁。
	s.mu.Lock()
	worker := s.workers[bindingID]
	s.mu.Unlock()
	if worker == nil {
		return
	}
	if !worker.batheFriendMu.TryLock() {
		return
	}
	defer worker.batheFriendMu.Unlock()
	// 与喂好友一致放宽到 25s：候选后需 petID + 补货检查 + 洗护，框架高并发时单次请求可能排队。
	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	defer cancel()
	config, err := LoadConfig(ctx, s.db, bindingID)
	if err != nil || !config.AutoBatheFriendEnabled || s.quietNow(ctx, bindingID) {
		return
	}
	// 离线 / 登录同步中 / 服务检查中：静默跳过，不调用接口、不记录。
	if _, readyErr := s.checkBindingReady(ctx, bindingID, qq); readyErr != nil {
		return
	}
	s.runAutoBatheFriend(ctx, bindingID, qq, config)
}

// runAutoBatheFriend 为有宠物且已绑定 Pet ID 的好友洗护：同一好友当天可多次清洁，
// 候选按「今日成功清洁次数」升序（均匀遍历，先让每位好友各洗一次，再循环），
// 临时失败按好友退避，不将任意业务错误归为当日永久跳过。
func (s *Scheduler) runAutoBatheFriend(ctx context.Context, bindingID int64, qq string, config Config) bool {
	if !config.AutoBatheFriendEnabled {
		return false
	}
	if config.AutoBatheFriendDailyLimit > 0 && config.AutoBatheFriendDailyLimit <= config.AutoBatheFriendDailyCount {
		return false
	}
	// 间隔取用户配置；驱动 ticker 为 30s，下限 30s。
	interval := time.Duration(config.AutoBatheFriendInterval) * time.Second
	if interval < 30*time.Second {
		interval = 30 * time.Second
	}
	if config.AutoBatheFriendLastRunAt != "" {
		last, err := time.Parse(time.RFC3339, config.AutoBatheFriendLastRunAt)
		if err == nil && timeutil.Current().Before(last.Add(interval)) {
			return false
		}
	}
	// 单轮内遍历候选：跳过当前不脏的好友，找到第一个需要洗护的好友，
	// 避免头部不脏好友因静默跳过且不更新排序而永久阻塞后面真正需要洗护的好友。
	whitelist := normalizeWhitelist(config.AutoBatheFriendWhitelist)
	cand, found, candErr := s.pickCareCandidate(ctx, bindingID, qq, "bathe_friend",
		msgBatheFriendSuccess, msgBatheFriendSkipped, whitelist, config.AutoBatheFriendThreshold, false)
	if candErr != nil {
		s.record(bindingID, "bathe_friend", "", "", false, "自动给好友清洁候选读取失败", candErr.Error())
		return true
	}
	if !found {
		return false
	}
	friendQQ, friendPetID := cand.friendQQ, cand.friendPetID
	selfID := mustInt64(qq)
	ownPetID := s.petID(ctx, selfID)
	// 洗护用品按名称从目录解析 item_id（与本人洗护一致，默认香皂片）。
	itemName := strings.TrimSpace(config.AutoBatheFriendItem)
	if itemName == "" {
		itemName = "香皂片"
	}
	catalog, err := s.client.GetPetBathCatalog(ctx, selfID)
	if err != nil {
		s.record(bindingID, "bath_catalog", "", itemName, false, "给好友清洁读取洗护目录失败: "+err.Error(), "")
		return true
	}
	itemID := findItemID(catalog, itemName, "item_id")
	if itemID == "" {
		s.record(bindingID, "bath_catalog", "", itemName, false, "洗护目录中未找到目标物品或 item_id", string(catalog))
		return true
	}
	// 洗护消耗自己的洗护用品：先确保库存充足（不足自动购买）。
	if ownPetID != "" {
		if restocked, stockErr := s.ensureBathItemStock(ctx, bindingID, selfID, ownPetID, itemID); stockErr != nil {
			if errors.Is(stockErr, mokant.ErrActionNotSent) {
				return false
			}
			s.record(bindingID, "buy_bath", "", itemName, false, "给好友清洁前补货失败: "+stockErr.Error(), "")
			inventory, readErr := s.client.GetPetBathInventory(ctx, selfID)
			remaining, known := findItemStockByID(inventory, itemID, "item_id")
			if readErr != nil || !known || remaining <= 0 {
				return true
			}
		} else if restocked {
			s.record(bindingID, "buy_bath", "", itemName, true, "库存不足，已自动购买 10 个用于给好友清洁", "")
		}
	}
	result, err := s.client.BatheFriendPet(s.guard(ctx, bindingID, friendBathe), selfID, friendQQ, friendPetID, itemID, 1)
	if err != nil {
		if errors.Is(err, mokant.ErrActionNotSent) {
			return false
		}
		if strings.Contains(err.Error(), "不属于本节点") {
			// bot 不在当前节点：静默等待下轮，不标记好友。
			return false
		}
		_ = s.finishFriendCheck(ctx, bindingID, friendQQ, "bathe_friend", true, 0)
		s.pauseRestrictedFriendCare(ctx, bindingID, err)
		s.record(bindingID, "bathe_friend", "", friendQQ, false, "自动给好友清洁失败", err.Error())
		return true
	}
	effective, effectErr := friendCareEffect(result, false)
	if effectErr != nil || !effective {
		_ = s.finishFriendCheck(ctx, bindingID, friendQQ, "bathe_friend", effectErr != nil, 5*time.Minute)
		if effectErr != nil {
			s.record(bindingID, "bathe_friend", "", friendQQ, false, "洗护效果未确认，不计成功", string(result))
		}
		return false
	}
	_ = s.finishFriendCheck(ctx, bindingID, friendQQ, "bathe_friend", false, interval)
	if err := s.saveFriendCareSuccess(ctx, bindingID, friendQQ, "bathe_friend", result); err != nil {
		s.record(bindingID, "bathe_friend", "", friendQQ, false, "洗护已返回成功，但本地记账失败，请核对状态", err.Error())
	}
	return true
}

// —— 金币福袋（自己 / 好友）——

// coinBagInfo 福袋基本信息（numeric_metrics msg_type=14 的 coin_bag）。
type coinBagInfo struct {
	CoinbagID  string `json:"coinbag_id"`
	EndTs      string `json:"end_ts"`
	NearEndTs  string `json:"near_end_ts"`
	Status     int64  `json:"status"`
	PetID      string `json:"pet_id"`
	TotalCoins string `json:"total_coins"`
	TotalTimes int64  `json:"total_times"`
	LeftTimes  int64  `json:"left_times"`
	OpenedByMe bool   `json:"opened_by_me"`
}

// coinBagSnatchEntry 福袋池中的一条领取记录（snatch_infos 元素）。
type coinBagSnatchEntry struct {
	UIN       string `json:"uin"`
	Coins     string `json:"coins"`
	Timestamp string `json:"timestamp"`
}

// checkedCoinBag 查询目标宠物当前的金币福袋（msg_types:[14]）；查询失败记录原因，无福袋不记失败。
// targetPetID 查自己福袋填自己宠物 ID，查好友福袋填好友宠物 ID。
func (s *Scheduler) checkedCoinBag(ctx context.Context, bindingID, selfID int64, targetPetID, action, targetQQ string) (coinBagInfo, bool) {
	bag, err := s.readCoinBag(ctx, selfID, targetPetID)
	if err != nil {
		s.recordTaskFailure(bindingID, action, targetQQ, "福袋", err)
	}
	return bag, err == nil && bag.CoinbagID != ""
}

func (s *Scheduler) readCoinBag(ctx context.Context, selfID int64, targetPetID string) (coinBagInfo, error) {
	raw, err := s.client.GetPetNumericMetrics(ctx, selfID, targetPetID, []int{14})
	if err != nil {
		return coinBagInfo{}, err
	}
	var parsed struct {
		Data struct {
			Response struct {
				Items []struct {
					MsgType int64       `json:"msg_type"`
					CoinBag coinBagInfo `json:"coin_bag"`
				} `json:"items"`
			} `json:"response"`
		} `json:"data"`
	}
	if err = json.Unmarshal(raw, &parsed); err != nil {
		return coinBagInfo{}, err
	}
	for _, it := range parsed.Data.Response.Items {
		if it.MsgType == 14 && strings.TrimSpace(it.CoinBag.CoinbagID) != "" {
			return it.CoinBag, nil
		}
	}
	return coinBagInfo{}, nil
}

// canClaimCoinBag 判断福袋当前是否可领取：未领取、状态正常（3=已收走、4=已过期）、未过期、仍有剩余次数。
func canClaimCoinBag(bag coinBagInfo) bool {
	if bag.OpenedByMe || bag.CoinbagID == "" {
		return false
	}
	if bag.Status == 3 || bag.Status == 4 {
		return false
	}
	if bag.LeftTimes <= 0 && bag.TotalTimes > 0 {
		return false
	}
	if endSecs, e := strconv.ParseInt(bag.EndTs, 10, 64); e == nil && endSecs > 0 {
		if timeutil.Current().Unix() >= endSecs {
			return false
		}
	}
	return true
}

// coinsFromSnatchResult 从领取结果中解析本次金币数。
// 文档路径为 response.snatch_info.coins；实测在线服务端返回 response.detail
// （含 page、snatch_infos），因此按 snatch_info → 自己的 snatch_infos → page.coins 依次兜底。
func coinsFromSnatchResult(raw []byte, myPetID string) string {
	var parsed struct {
		Data struct {
			Response struct {
				SnatchInfo struct {
					Coins string `json:"coins"`
				} `json:"snatch_info"`
				Detail struct {
					Page struct {
						Coins string `json:"coins"`
					} `json:"page"`
					SnatchInfos []struct {
						PetID string `json:"pet_id"`
						Coins string `json:"coins"`
					} `json:"snatch_infos"`
				} `json:"detail"`
			} `json:"response"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return ""
	}
	resp := parsed.Data.Response
	if strings.TrimSpace(resp.SnatchInfo.Coins) != "" {
		return resp.SnatchInfo.Coins
	}
	for _, info := range resp.Detail.SnatchInfos {
		if myPetID != "" && info.PetID == myPetID && strings.TrimSpace(info.Coins) != "" {
			return info.Coins
		}
	}
	return resp.Detail.Page.Coins
}

func (s *Scheduler) runCoinBagTick(parent context.Context, bindingID int64, qq string) {
	s.mu.Lock()
	worker := s.workers[bindingID]
	s.mu.Unlock()
	if worker == nil {
		return
	}
	// 自己福袋（10 秒高频）与好友福袋（配置 10–180 分钟）拆成两条独立路径，互不阻塞。
	s.runCoinBagSelfTick(parent, worker, bindingID, qq)
	s.runCoinBagFriendTick(parent, worker, bindingID, qq)
}

// runCoinBagSelfTick 自己福袋检测：固定 10 秒一次，独立锁与独立时间戳，
// 不被好友长扫描阻塞；离线/未到间隔则静默。
func (s *Scheduler) runCoinBagSelfTick(parent context.Context, worker *bindingWorker, bindingID int64, qq string) {
	if !worker.coinBagSelfMu.TryLock() {
		return
	}
	defer worker.coinBagSelfMu.Unlock()
	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	defer cancel()
	config, err := LoadConfig(ctx, s.db, bindingID)
	if err != nil || !config.AutoCoinBagSelfEnabled || s.quietNow(ctx, bindingID) {
		return
	}
	// 自己路径今日已达领取上限：本地直接跳过，不发任何请求，跨天自动恢复。
	// 注意只看自己的熔断，好友达上限不影响自己福袋。
	if s.isCoinBagSelfLimitReached(bindingID) {
		return
	}
	if config.AutoCoinBagSelfLastRunAt != "" {
		if last, perr := time.Parse(time.RFC3339, config.AutoCoinBagSelfLastRunAt); perr == nil &&
			timeutil.Current().Before(last.Add(time.Duration(coinBagSelfScanIntervalSeconds)*time.Second)) {
			return
		}
	}
	if _, readyErr := s.checkBindingReady(ctx, bindingID, qq); readyErr != nil {
		return
	}
	myPetID := s.petID(ctx, mustInt64(qq))
	if myPetID == "" {
		return
	}
	now := timeutil.Now()
	if _, err := s.db.ExecContext(ctx,
		"UPDATE pet_auto_control_configs SET auto_coin_bag_self_last_run_at=?, updated_at=? WHERE qq_binding_id=?",
		now, now, bindingID); err != nil {
		return
	}
	s.claimOwnCoinBag(ctx, bindingID, qq, myPetID)
}

// runCoinBagFriendTick 好友福袋全量检测：按配置间隔（默认 30 分钟）触发，独立锁，
// 扫描耗时较长但不影响自己福袋的 10 秒节奏。
func (s *Scheduler) runCoinBagFriendTick(parent context.Context, worker *bindingWorker, bindingID int64, qq string) {
	if !worker.coinBagMu.TryLock() {
		return
	}
	defer worker.coinBagMu.Unlock()
	ctx, cancel := context.WithTimeout(parent, coinBagScanTimeout)
	defer cancel()
	config, err := LoadConfig(ctx, s.db, bindingID)
	if err != nil || !config.AutoCoinBagFriendEnabled || s.quietNow(ctx, bindingID) {
		return
	}
	// 好友路径今日已达领取上限：跳过全量扫描与入队，不发请求，跨天自动恢复。
	if s.isCoinBagFriendLimitReached(bindingID) {
		return
	}
	if ready, err := friendlibrary.Ready(ctx, s.db, bindingID); err != nil || !ready {
		return
	}
	intervalSeconds := normalizeCoinBagIntervalSeconds(config.AutoCoinBagFriendInterval)
	if config.AutoCoinBagFriendLastRunAt != "" {
		if last, perr := time.Parse(time.RFC3339, config.AutoCoinBagFriendLastRunAt); perr == nil &&
			timeutil.Current().Before(last.Add(time.Duration(intervalSeconds)*time.Second)) {
			return
		}
	}
	if _, readyErr := s.checkBindingReady(ctx, bindingID, qq); readyErr != nil {
		return
	}
	myPetID := s.petID(ctx, mustInt64(qq))
	if myPetID == "" {
		return
	}
	now := timeutil.Now()
	if _, err := s.db.ExecContext(ctx,
		"UPDATE pet_auto_control_configs SET auto_coin_bag_friend_last_run_at=?, updated_at=? WHERE qq_binding_id=?",
		now, now, bindingID); err != nil {
		return
	}
	s.runCoinBagFriend(ctx, bindingID, qq, myPetID, config)
}

// markCoinBagLimitDay 记录该 binding 在指定路径今日已达福袋领取上限（135098），当天本地不再发起该路径请求。
func (s *Scheduler) markCoinBagLimitDay(limitDay map[int64]string, bindingID int64) {
	today := timeutil.Current().Format("2006-01-02")
	s.coinBagLimitMu.Lock()
	limitDay[bindingID] = today
	s.coinBagLimitMu.Unlock()
}

// isCoinBagLimitDay 判断该 binding 在指定路径今日是否已达上限；跨天日期不匹配则自动恢复并惰性清理。
func (s *Scheduler) isCoinBagLimitDay(limitDay map[int64]string, bindingID int64) bool {
	today := timeutil.Current().Format("2006-01-02")
	s.coinBagLimitMu.Lock()
	defer s.coinBagLimitMu.Unlock()
	day, ok := limitDay[bindingID]
	if !ok {
		return false
	}
	if day != today {
		delete(limitDay, bindingID)
		return false
	}
	return true
}

// 自己福袋路径的熔断：仅当自己福袋领取返回 135098 时触发，与好友每日上限互不影响。
func (s *Scheduler) markCoinBagSelfLimitReached(bindingID int64) {
	s.markCoinBagLimitDay(s.coinBagSelfLimitDay, bindingID)
}

func (s *Scheduler) isCoinBagSelfLimitReached(bindingID int64) bool {
	return s.isCoinBagLimitDay(s.coinBagSelfLimitDay, bindingID)
}

// 好友福袋路径的熔断：仅当好友福袋领取返回 135098 时触发，不影响自己福袋。
func (s *Scheduler) markCoinBagFriendLimitReached(bindingID int64) {
	s.markCoinBagLimitDay(s.coinBagFriendLimitDay, bindingID)
}

func (s *Scheduler) isCoinBagFriendLimitReached(bindingID int64) bool {
	return s.isCoinBagLimitDay(s.coinBagFriendLimitDay, bindingID)
}

// claimOwnCoinBag 自动领取自己宠物主页地上的金币福袋；无福袋/已领取时静默。
func (s *Scheduler) claimOwnCoinBag(ctx context.Context, bindingID int64, qq, myPetID string) {
	if s.isCoinBagSelfLimitReached(bindingID) {
		return
	}
	bag, ok := s.checkedCoinBag(ctx, bindingID, mustInt64(qq), myPetID, "coin_bag_self", qq)
	if !ok || !canClaimCoinBag(bag) {
		return
	}
	raw, err := s.claimCoinBagOnce(s.guard(ctx, bindingID, selfCoinBag), bindingID, mustInt64(qq), myPetID, bag.CoinbagID)
	if errors.Is(err, errCoinBagClaimPending) {
		return
	}
	if err != nil {
		// 自己路径达到每日领取上限：只记录自己的熔断，不影响好友路径（正常情况下自己福袋不受好友 200 上限约束）。
		if code, ok := businessErrorCode(err); ok && code == 135098 {
			s.markCoinBagSelfLimitReached(bindingID)
			return
		}
		// 已收走/已领取等常态结果：静默，不刷失败。
		if isExpectedBusinessError(err, 135091, 135092, 135096, 135098) {
			return
		}
		s.record(bindingID, "coin_bag_self", "", "", false, "自动领取自己福袋失败", err.Error())
		return
	}
	coins := coinsFromSnatchResult(raw, myPetID)
	s.record(bindingID, "coin_bag_self", "", "", true, "自动领取自己福袋成功，金币 "+fallbackText(coins, "?"), string(raw))
	s.shareBagAfterClaim(ctx, bindingID, qq, qq, myPetID, bag.CoinbagID, false)
}

// runCoinBagFriend 遍历本账号固定库中的有宠物好友，检测福袋并加入内存队列；不从运行缓存补入候选。
// 由 runCoinBagTick 按配置间隔统一触发；本函数只负责“检测入队”，不直接 snatch。
// 实际领取由独立 goroutine 按 coinBagClaimInterval（10 秒）串行处理；coin_bag_checked_at 仅记录检查时间。
func (s *Scheduler) runCoinBagFriend(ctx context.Context, bindingID int64, qq, myPetID string, config Config) {
	if ready, err := friendlibrary.Ready(ctx, s.db, bindingID); err != nil || !ready {
		return
	}
	// The level list carries bag hints. Never probe every cached QQ friend,
	// or fall back to a full scan when this list cannot be read completely.
	candidates, err := s.client.ListPetLevelFriends(ctx, mustInt64(qq))
	if err != nil {
		s.record(bindingID, "coin_bag_friend", "", "", false, "好友福袋候选读取失败", err.Error())
		return
	}

	checkedAt := timeutil.Now()
	markChecked := func(friendQQ string) {
		_, _ = s.db.ExecContext(ctx, `UPDATE qq_friends SET coin_bag_checked_at=? WHERE qq_binding_id=? AND friend_qq=?`,
			checkedAt, bindingID, friendQQ)
	}
	for _, cnd := range candidates {
		if cnd.QQ == qq || cnd.BagID == "" {
			continue
		}
		if list := normalizeWhitelist(config.AutoCoinBagFriendWhitelist); len(list) > 0 && !stringsInList(list, cnd.QQ) {
			continue
		}
		current, allowed, err := friendlibrary.Allowed(ctx, s.db, bindingID, cnd.QQ, friendlibrary.CoinBag)
		if err != nil || !allowed || current.PetID != cnd.PetID {
			continue
		}
		var submitted int
		err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pet_protocol_receipts WHERE qq_binding_id=? AND task='native_coinbag_claim' AND resource_id=?`, bindingID, cnd.BagID).Scan(&submitted)
		if err != nil || submitted > 0 {
			continue
		}
		bag, ok := s.checkedCoinBag(ctx, bindingID, mustInt64(qq), cnd.PetID, "coin_bag_friend", cnd.QQ)
		if !ok || bag.CoinbagID != cnd.BagID || !canClaimCoinBag(bag) {
			// 无福袋/已领过/已过期：更新检查时间，静默。
			markChecked(cnd.QQ)
			continue
		}
		// 检测阶段只入队，不在扫描循环里立即领取；由领取 goroutine 按 10 秒间隔串行处理。
		s.enqueueCoinBagClaim(bindingID, coinBagClaimItem{
			qq:          qq,
			myPetID:     myPetID,
			friendQQ:    cnd.QQ,
			friendPetID: cnd.PetID,
			coinbagID:   bag.CoinbagID,
		})
		markChecked(cnd.QQ)
	}
}

// enqueueCoinBagClaim 把一个可领取的好友福袋加入该 binding 的排队队列；同 coinbagID 去重。
func (s *Scheduler) enqueueCoinBagClaim(bindingID int64, item coinBagClaimItem) {
	s.mu.Lock()
	worker := s.workers[bindingID]
	s.mu.Unlock()
	if worker == nil {
		return
	}
	worker.coinBagClaimMu.Lock()
	duplicate := false
	for _, existing := range worker.coinBagClaimQueue {
		if existing.coinbagID == item.coinbagID {
			duplicate = true
			break
		}
	}
	if !duplicate {
		worker.coinBagClaimQueue = append(worker.coinBagClaimQueue, item)
	}
	signal := worker.coinBagClaimSignal
	worker.coinBagClaimMu.Unlock()
	if !duplicate {
		select {
		case signal <- struct{}{}:
		default:
		}
	}
}

// popCoinBagClaim 阻塞式取出该 binding 队列的下一个福袋；队列为空时等待唤醒，ctx 取消返回 nil。
func (s *Scheduler) popCoinBagClaim(ctx context.Context, bindingID int64) *coinBagClaimItem {
	for {
		s.mu.Lock()
		worker := s.workers[bindingID]
		s.mu.Unlock()
		if worker == nil {
			return nil
		}
		worker.coinBagClaimMu.Lock()
		if len(worker.coinBagClaimQueue) > 0 {
			item := worker.coinBagClaimQueue[0]
			worker.coinBagClaimQueue = worker.coinBagClaimQueue[1:]
			worker.coinBagClaimMu.Unlock()
			return &item
		}
		signal := worker.coinBagClaimSignal
		worker.coinBagClaimMu.Unlock()
		select {
		case <-ctx.Done():
			return nil
		case <-signal:
		}
	}
}

// claimOneFriendCoinBag 领取队列里的一个好友福袋。领取前再次确认福袋仍可领取且 ID 未变，
// 因为排队期间福袋可能已被他人领走/过期；常态业务错误静默，其余错误记录但不影响后续队列。
func (s *Scheduler) claimOneFriendCoinBag(ctx context.Context, bindingID int64, item coinBagClaimItem) {
	if !s.featureEnabled(ctx, bindingID, friendCoinBag) {
		return
	}
	// 好友路径今日已达上限：队列残留项直接丢弃，不再发领取请求。
	if s.isCoinBagFriendLimitReached(bindingID) {
		return
	}
	current, allowed, err := friendlibrary.Allowed(ctx, s.db, bindingID, item.friendQQ, friendlibrary.CoinBag)
	if err != nil || !allowed || current.PetID != item.friendPetID {
		return
	}
	bag, ok := s.checkedCoinBag(ctx, bindingID, mustInt64(item.qq), item.friendPetID, "coin_bag_friend", item.friendQQ)
	if !ok || !canClaimCoinBag(bag) || bag.CoinbagID != item.coinbagID {
		return
	}
	current, allowed, err = friendlibrary.Allowed(ctx, s.db, bindingID, item.friendQQ, friendlibrary.CoinBag)
	if err != nil || !allowed || current.PetID != item.friendPetID {
		return
	}
	raw, err := s.claimCoinBagOnce(s.guard(ctx, bindingID, friendCoinBag), bindingID, mustInt64(item.qq), item.myPetID, item.coinbagID)
	if errors.Is(err, errCoinBagClaimPending) {
		return
	}
	if err != nil {
		if errors.Is(err, mokant.ErrActionNotSent) {
			return
		}
		// 好友路径达到每日领取上限：只记录好友熔断，不影响自己福袋领取。
		if code, ok := businessErrorCode(err); ok && code == 135098 {
			s.markCoinBagFriendLimitReached(bindingID)
			return
		}
		if isExpectedBusinessError(err, 135091, 135092, 135096, 135097, 135098) {
			return
		}
		s.record(bindingID, "coin_bag_friend", "", item.friendQQ, false, "自动领取好友福袋失败", err.Error())
		return
	}
	coins := coinsFromSnatchResult(raw, item.myPetID)
	s.record(bindingID, "coin_bag_friend", "", item.friendQQ, true, "自动领取好友福袋成功，金币 "+fallbackText(coins, "?"), string(raw))
	s.shareBagAfterClaim(ctx, bindingID, item.qq, item.friendQQ, item.friendPetID, item.coinbagID, true)
}

func fallbackText(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

// hireCandidateLimit 单次打工最多预取的候选好友数：先经状态接口预筛空闲好友，
// 再带 target 发起打工；候选越多，遇到空闲好友的概率越高。
const hireCandidateLimit = 30

// hireDailySecondsLimit 同一好友每天累计被雇佣的最长秒数：达到 4 小时（14400 秒）后，
// 当天不再雇佣该好友；次日 0 点按 hire_seconds_date 重新计数。
const hireDailySecondsLimit int64 = 4 * 60 * 60

// otherPetIdleCode 好友宠物“空闲可雇佣”的状态码（qqpet_get_other_pet_status_info
// 返回 data.response.field_1.field_1）；其余（如 20）表示出行中/被雇佣/疲劳/达上限。
const otherPetIdleCode = 10

// hireVitalsMinThreshold 被雇佣好友宠物的状态门槛：饥饿或清洁任一低于该值即不雇佣该好友。
// 该接口仅返回状态码、不含三维数值，故空闲候选需再调 qqpet_get_other_user_pet 取完整资料。
const hireVitalsMinThreshold = 30

// hireProbeConcurrency 好友状态并发探测的最大并发数（信号量限流）：把原来逐个串行的网络往返
// 压到同一批并发完成，同时避免一次 30 个请求瞬间打满框架写通道。
const hireProbeConcurrency = 8

// hireIdleCacheTTL 好友雇佣可用性结论的缓存时长：TTL 内复用，避免开工/重试对同一好友重复探测。
const hireIdleCacheTTL = 90 * time.Second

// hireProbeTimeout 单个好友探测（状态+资料，最多两次往返）的时间上限：正常 RTT 约 75ms，
// 2s 足以覆盖抖动；某个好友响应过慢时让其单独超时，不拖慢整批、不阻塞开工。
const hireProbeTimeout = 2 * time.Second

// pickHireTargets 为本次打工挑选若干可雇佣的好友宠物（按优先级排序）：
// 有宠物、已绑定 Pet ID、非自己、今日累计被雇佣未达 hireDailySecondsLimit（4 小时）；
// 无候选时返回空切片（不带雇佣、正常打工）。
// 已指定名单时保留名单顺序；否则沿稳定好友序号取一个有界的轮换窗口。
func (s *Scheduler) pickHireTargets(ctx context.Context, bindingID int64, selfQQ string, wl []string, after string) ([]mokant.HireTarget, error) {
	today := timeutil.Current()
	todayDate := today.Format("2006-01-02")
	if len(wl) > 0 {
		placeholders := strings.TrimRight(strings.Repeat("?,", len(wl)), ",")
		args := []any{bindingID, selfQQ}
		for _, q := range wl {
			args = append(args, q)
		}
		args = append(args, todayDate, hireDailySecondsLimit)
		rows, err := s.db.QueryContext(ctx, `SELECT f.friend_qq, f.pet_id FROM qq_friends f
			WHERE f.qq_binding_id = ? AND f.has_pet = 1 AND f.pet_id <> '' AND f.friend_qq <> ?
			  AND f.friend_qq IN (`+placeholders+`)
			  AND (f.hire_seconds_date <> ? OR f.hire_seconds_today < ?)`, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		found := map[string]mokant.HireTarget{}
		for rows.Next() {
			var friendQQ, friendPetID string
			if err := rows.Scan(&friendQQ, &friendPetID); err != nil {
				return nil, err
			}
			found[friendQQ] = mokant.HireTarget{PetID: friendPetID, UIN: friendQQ}
		}
		candidates := make([]mokant.HireTarget, 0, len(wl))
		for _, q := range wl {
			if target, ok := found[q]; ok {
				candidates = append(candidates, target)
			}
		}
		return candidates, rows.Err()
	}
	candidates := make([]mokant.HireTarget, 0, hireCandidateLimit)
	scan := func(comparison string) error {
		rows, err := s.db.QueryContext(ctx, `SELECT f.friend_qq, f.pet_id FROM qq_friends f
		WHERE f.qq_binding_id = ? AND f.has_pet = 1 AND f.pet_id <> '' AND f.friend_qq <> ?
		  AND (f.hire_seconds_date <> ? OR f.hire_seconds_today < ?)
		  AND f.friend_qq `+comparison+` ?
		ORDER BY f.friend_qq LIMIT ?`, bindingID, selfQQ, todayDate, hireDailySecondsLimit, after, hireCandidateLimit-len(candidates))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var target mokant.HireTarget
			if err := rows.Scan(&target.UIN, &target.PetID); err != nil {
				return err
			}
			candidates = append(candidates, target)
		}
		return rows.Err()
	}
	if err := scan(">"); err != nil {
		return nil, err
	}
	if after != "" && len(candidates) < hireCandidateLimit {
		if err := scan("<="); err != nil {
			return nil, err
		}
	}
	return candidates, nil
}

// accumulateHireSeconds 把本次雇佣的打工时长累加到该好友今日的雇佣秒数：
// 记录日期与今天一致则追加，跨天（或首次）则重置为本次时长并更新日期。
// 时长为 0（未能解析）时不写入，避免污染计数；单次会话不可拆分，故仅在每次开工前判断是否已满 4 小时。
func accumulateHireSeconds(ctx context.Context, db database.Store, bindingID int64, uin, friendPetID, todayDate string, seconds int64) {
	if seconds <= 0 {
		return
	}
	_, _ = db.ExecContext(ctx, `INSERT INTO qq_friends(qq_binding_id,friend_qq,has_pet,pet_id,hire_seconds_today,hire_seconds_date)
 VALUES(?,?,1,?,?,?) ON CONFLICT(qq_binding_id,friend_qq) DO UPDATE SET
 hire_seconds_today=CASE WHEN qq_friends.hire_seconds_date=excluded.hire_seconds_date THEN qq_friends.hire_seconds_today+excluded.hire_seconds_today ELSE excluded.hire_seconds_today END,
 hire_seconds_date=excluded.hire_seconds_date, has_pet=1, pet_id=excluded.pet_id`, bindingID, uin, friendPetID, seconds, todayDate)
}

// filterIdleHireTargets 用 qqpet_get_other_pet_status_info 探测候选好友宠物的当前状态，
// 只保留“空闲可雇佣”（field_1=10）的好友。候选按优先级分批（每批 hireProbeConcurrency 个）
// 受限并发探测，把原来逐个串行的网络往返压到同一批并发完成；每批确认到空闲好友即返回第一个，
// 不再等待用不到的剩余候选，避免满额 30 个探测的尾延迟；单次探测以 hireProbeTimeout 封顶。
// 好友可用性结论按 hireIdleCacheTTL 缓存，TTL 内复用、不重复探测。
//
// 全程无空闲且任一状态查询出错（网络抖动/帧解析失败）时返回原始候选，交由调用方的重试循环兜底。
//
// 空闲候选再调 qqpet_get_other_user_pet 取完整资料：饥饿或清洁任一低于 hireVitalsMinThreshold
// 即跳过该好友（该状态接口只回状态码、不含三维数值）。资料查询失败或三维缺失时保守保留，
// 不因接口抖动误杀好友，重试循环仍可兜底。
func (s *Scheduler) filterIdleHireTargets(ctx context.Context, worker *bindingWorker, selfID int64, petID string, candidates []mokant.HireTarget, result *workHireDecision) []mokant.HireTarget {
	// 调用方只取第一个空闲好友（pickHireTargets 已按优先级排序），因此按优先级分批并发探测，
	// 每批结束后一旦确认空闲即返回，不再探测用不到的剩余候选，把“等全部 30 个最慢探测”的
	// 尾延迟压到通常一批（8 个）的耗时；无空闲时才逐批探完，确认确实没有可雇佣好友。
	for start := 0; start < len(candidates); start += hireProbeConcurrency {
		end := start + hireProbeConcurrency
		if end > len(candidates) {
			end = len(candidates)
		}
		batch := candidates[start:end]
		decisions := make([]hireProbeDecision, len(batch))
		var wg sync.WaitGroup
		for i := range batch {
			target := batch[i]
			// 先查缓存：TTL 内命中直接复用，不发网络请求。
			if entry, ok := readHireCache(worker, target.UIN); ok {
				decisions[i] = entry.decision
				result.cacheHits++
				continue
			}
			wg.Add(1)
			go func(i int, target mokant.HireTarget) {
				defer wg.Done()
				// 单次探测封顶 hireProbeTimeout，个别好友慢响应不拖垮整批。
				probeCtx, cancel := context.WithTimeout(ctx, hireProbeTimeout)
				defer cancel()
				decision, err := probeHireTarget(probeCtx, s.client, selfID, petID, target)
				if err != nil {
					decisions[i] = hireProbeFailed
					return
				}
				decisions[i] = decision
				writeHireCache(worker, target.UIN, decision)
			}(i, target)
		}
		wg.Wait()
		// 本批按优先级取第一个确认空闲的好友直接返回，与旧逻辑取 idle[0] 的雇佣选择一致。
		result.checked += len(batch)
		first := -1
		for i, decision := range decisions {
			switch decision {
			case hireAvailable:
				if first < 0 {
					first = i
				}
			case hireLowVitals:
				result.lowVitals++
			case hireProbeFailed:
				result.failed++
			default:
				result.notIdle++
			}
		}
		if first >= 0 {
			result.selection = "selected"
			return []mokant.HireTarget{batch[first]}
		}
	}
	// 全程无空闲：若有探测失败，保守返回原始候选交由调用方重试兜底（保持 fail-open 语义）。
	if result.failed > 0 {
		result.selection = "probe_error_fallback"
		return candidates
	}
	result.selection = "no_available_candidate"
	return nil
}

// readHireCache 读取好友可用性缓存；worker 为 nil、条目缺失或超过 TTL 时返回未命中。
func readHireCache(worker *bindingWorker, uin string) (hireIdleCacheEntry, bool) {
	if worker == nil {
		return hireIdleCacheEntry{}, false
	}
	worker.hireCacheMu.Lock()
	defer worker.hireCacheMu.Unlock()
	entry, ok := worker.hireIdleCache[uin]
	if !ok || time.Since(entry.checkedAt) > hireIdleCacheTTL {
		return hireIdleCacheEntry{}, false
	}
	return entry, true
}

// writeHireCache 写入好友可用性结论；worker 为 nil 时忽略。
func writeHireCache(worker *bindingWorker, uin string, decision hireProbeDecision) {
	if worker == nil {
		return
	}
	worker.hireCacheMu.Lock()
	if worker.hireIdleCache == nil {
		worker.hireIdleCache = make(map[string]hireIdleCacheEntry)
	}
	worker.hireIdleCache[uin] = hireIdleCacheEntry{decision: decision, checkedAt: time.Now()}
	worker.hireCacheMu.Unlock()
}

// probeHireTarget 探测单个好友的雇佣可用性：先查状态码确认空闲，再核饥饿/清洁门槛。
// 网络或帧解析失败时返回 error，由调用方保持原有兜底。
func probeHireTarget(ctx context.Context, client *mokant.Client, selfID int64, petID string, target mokant.HireTarget) (hireProbeDecision, error) {
	raw, err := client.GetOtherPetStatus(ctx, selfID, target.UIN, target.PetID, petID)
	if err != nil {
		return hireProbeFailed, err
	}
	var frame struct {
		Data struct {
			Response struct {
				Field1 struct {
					Field1 int64 `json:"field_1"`
				} `json:"field_1"`
			} `json:"response"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &frame); err != nil {
		return hireProbeFailed, err
	}
	if frame.Data.Response.Field1.Field1 != otherPetIdleCode {
		return hireNotConfirmedIdle, nil
	}
	// 空闲者再核饥饿/清洁门槛：能明确解析且任一低于阈值才跳过，接口故障或缺字段则保守保留。
	profileRaw, profileErr := client.GetFriendPetProfile(ctx, selfID, target.UIN, target.PetID)
	if profileErr == nil {
		if hunger, cleanliness, gotCare := parseFriendPetCareVitals(profileRaw); gotCare {
			if hunger < hireVitalsMinThreshold || cleanliness < hireVitalsMinThreshold {
				return hireLowVitals, nil
			}
		}
	}
	return hireAvailable, nil
}

// parseFriendPetCareVitals 解析 qqpet_get_other_user_pet 完整帧，提取好友宠物的饥饿与清洁
// （data.response.pet.field_5.field_4：field_6=3 为饥饿、field_6=5 为清洁，field_3 为当前值）。
// 两项均成功解析时 gotCare=true，供雇佣门槛判定；任一缺失则返回 false，由调用方保守保留。
func parseFriendPetCareVitals(raw json.RawMessage) (hunger, cleanliness float64, gotCare bool) {
	_, hunger, cleanliness, gotHunger, gotClean := parseCareState(raw)
	return hunger, cleanliness, gotHunger && gotClean
}

func nextPlanItem(config Config) (PlanItem, bool) {
	if len(config.Plan) == 0 {
		activity, ok := nextActivity(config)
		if !ok {
			return PlanItem{}, false
		}
		return PlanItem{ID: activity, Activity: activity, ControlMode: "duration", Hours: 1, LearningTarget: config.LearningTarget, WorkOption: config.WorkOption, ExecutedSeconds: durationUsed(config, activity)}, true
	}
	for _, item := range config.Plan {
		if !validActivities[item.Activity] || item.Completed {
			continue
		}
		mode := item.ControlMode
		if mode == "" {
			mode = "duration"
		}
		if mode == "count" && item.Count > item.ExecutedCount {
			return item, true
		}
		if mode == "duration" && item.Hours > 0 && item.ExecutedSeconds < item.Hours*3600 {
			return item, true
		}
	}
	return PlanItem{}, false
}

func durationUsed(config Config, activity string) int64 {
	return map[string]int64{"school": config.SchoolDurationUsed, "work": config.WorkDurationUsed, "adventure": config.AdventureDurationUsed}[activity]
}

func (s *Scheduler) startPlanActivity(ctx context.Context, bindingID int64, itemID, storyID, activity, option string, duration int64) error {
	if !validActivities[activity] {
		return errors.New("活动类型无效")
	}
	if duration < 0 {
		duration = 0
	}
	now := timeutil.Now()
	_, err := s.db.ExecContext(ctx, `INSERT INTO pet_auto_control_states (qq_binding_id, running, current_activity, current_option, current_story_id, current_plan_item_id, current_duration_seconds, encourage_count, message, last_action, last_error, last_run_at, updated_at, activity_started_at, settlement_pending) VALUES (?, 1, ?, ?, ?, ?, ?, 0, '活动开始成功', 'start', '', ?, ?, ?, 0) ON CONFLICT(qq_binding_id) DO UPDATE SET running = 1, current_activity = excluded.current_activity, current_option = excluded.current_option, current_story_id = excluded.current_story_id, current_plan_item_id = excluded.current_plan_item_id, current_duration_seconds = excluded.current_duration_seconds, encourage_count = 0, message = excluded.message, last_action = excluded.last_action, last_error = '', last_run_at = excluded.last_run_at, updated_at = excluded.updated_at, activity_started_at = excluded.activity_started_at, settlement_pending = 0, next_activity_start_ns = 0`, bindingID, activity, option, storyID, itemID, duration, now, now, now)
	return err
}

func savePlanProgress(ctx context.Context, db configStore, bindingID int64, plan []PlanItem) error {
	encoded, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, "UPDATE pet_auto_control_configs SET plan_json = ?, updated_at = ? WHERE qq_binding_id = ?", string(encoded), timeutil.Now(), bindingID)
	return err
}

// skipPlanItem 将指定计划项强制标记为完成（跳过），用于活动因游戏限制（如"只能上一次""配置为空""未达标"）
// 永久无法执行时，避免自动控制卡在同一个计划项反复失败，推进到后续可执行的活动。

func (s *Scheduler) skipPlanItem(ctx context.Context, bindingID int64, itemID string) {
	if err := editPlanItem(ctx, s.db, bindingID, itemID, func(item *PlanItem) {
		// LoadConfig 会按执行量重新推导 Completed，跳过时必须一同标记。
		if item.ControlMode == "count" {
			item.ExecutedCount = item.Count
		} else {
			item.ExecutedSeconds = item.Hours * 3600
		}
		item.Completed = true
	}); err != nil {
		s.log.Warn("skipPlanItem save failed", "binding_id", bindingID, "item_id", itemID, "error", err.Error())
	}
}

var (
	oidbCodePattern  = regexp.MustCompile(`errorCode=(\d+)`)
	plainCodePattern = regexp.MustCompile(`(?i)code=(\d+)`)
)

// businessErrorCode 从框架错误信息中提取 QQ 宠物业务码。
// 兼容两种格式：“code=0 OIDB errorCode=135054”（取 errorCode）与“QQ宠物 OIDB 失败: code=135071”（取 code）。
func businessErrorCode(err error) (int64, bool) {
	if err == nil {
		return 0, false
	}
	msg := err.Error()
	if m := oidbCodePattern.FindStringSubmatch(msg); len(m) == 2 {
		if code, e := strconv.ParseInt(m[1], 10, 64); e == nil {
			return code, true
		}
	}
	all := plainCodePattern.FindAllStringSubmatch(msg, -1)
	for i := len(all) - 1; i >= 0; i-- {
		if code, e := strconv.ParseInt(all[i][1], 10, 64); e == nil {
			if code != 0 {
				return code, true
			}
		}
	}
	return 0, false
}

// isExpectedBusinessError 判断错误是否为给定可预期业务码之一（常态条件，按“空结果静默”处理，不刷失败）。
func isExpectedBusinessError(err error, codes ...int64) bool {
	code, ok := businessErrorCode(err)
	if !ok {
		return false
	}
	for _, expected := range codes {
		if code == expected {
			return true
		}
	}
	return false
}

// isPermanentStartFailure 判断活动启动失败是否为游戏层永久性失败（重试也无效），这类失败应跳过当前计划项。
func isPermanentStartFailure(err error) bool {
	if code, ok := businessErrorCode(err); ok {
		switch code {
		case 135074: // 学前辅导等课程只能上一次
			return true
		}
		return false
	}
	// 无业务码时，对明确的永久配置错误兜底。
	return strings.Contains(err.Error(), "配置为空")
}

// isTransientStartFailure 判断活动启动失败是否为临时常态条件（应静默等待下轮状态同步，不跳过计划项、不刷失败）。
func isTransientStartFailure(err error) bool {
	return isExpectedBusinessError(err,
		135054, // 宠物已出门（活动进行中）
		135051, // 体力不足（等待恢复）
	)
}

// isHireRejected 判断带雇佣目标的打工失败是否应由雇佣目标引起：
// 只有明确的游戏层拒绝才允许切换雇佣目标；账号限制、暂时不可开工和未知结果不重发。
func isHireRejected(err error) bool {
	return isConfirmedStartRejection(err) &&
		!isTransientStartFailure(err) && !isExpectedBusinessError(err, activityRestrictionCode)
}

func completePlanItem(plan []PlanItem, itemID string, duration int64) bool {
	for index := range plan {
		if planBaseID(plan[index].ID) != planBaseID(itemID) {
			continue
		}
		item := &plan[index]
		item.ExecutedCount++
		item.ExecutedSeconds += max(duration, 0)
		if item.ControlMode == "count" {
			item.Completed = item.ExecutedCount >= item.Count
		} else {
			item.Completed = item.ExecutedSeconds >= item.Hours*3600
		}
		return true
	}
	return false
}

func activityFromStateCode(code int64) string {
	switch code {
	case 2:
		return "school"
	case 51:
		return "work"
	case 101:
		return "adventure"
	default:
		return ""
	}
}

func (s *Scheduler) checkBindingReady(ctx context.Context, bindingID int64, qq string) (string, error) {
	var updatedAt string
	var manualOffline bool
	if err := s.db.QueryRowContext(ctx, "SELECT updated_at, manual_offline FROM qq_bindings WHERE id = ?", bindingID).Scan(&updatedAt, &manualOffline); err != nil {
		return "账号绑定检查失败", fmt.Errorf("%w: %v", errBindingServiceCheck, err)
	}
	if manualOffline {
		return "账号已主动离线，等待手动上线", errBindingOffline
	}
	selfID := mustInt64(qq)
	// 从 mokant.Client 共享缓存读取在线状态（后台每 10s 刷新），不再各自调用 get_bot_list 形成请求风暴。
	status, _, ready := s.client.CachedBotStatus(selfID)
	// 缓存尚未就绪（启动初期）或超过 BotCacheMaxStale 未成功刷新（框架持续故障）：状态不可信，
	// 本轮按临时故障跳过、下次自动重试，不据空/旧列表判定离线，也不持久化关闭自动控制。
	if !ready {
		return "框架在线列表暂未就绪，稍后自动重试", fmt.Errorf("%w: bot list not ready", errBindingServiceCheck)
	}
	// 常态在线巡检不打日志（每 15 秒一次，避免刷屏）；仅在状态翻转时由调用方记录。
	if status == 1 {
		return "", nil
	}
	if withinLoginSyncGrace(updatedAt, timeutil.Current()) {
		return "登录成功，等待在线状态同步", errBindingLoginSync
	}
	return "当前不在线，自动控制已关闭", errBindingOffline
}

// HasAnyIndependentFeature 判断是否有任一独立子功能开关开启；这些子功能可在总开关关闭时继续运行。
func HasAnyIndependentFeature(c Config) bool {
	return c.AutoPokeEnabled || c.AutoFeedEnabled || c.AutoBatheEnabled ||
		c.AutoFeedFriendEnabled || c.AutoBatheFriendEnabled ||
		c.AutoCoinBagSelfEnabled || c.AutoCoinBagFriendEnabled ||
		c.AutoDailyShareEnabled || c.AutoTouchFriendEnabled || c.welfareEnabled
}

// reconcileDisabledBinding 在总开关关闭时让 DB 状态与框架实时真值保持一致：
// 仅同步显示（running/current_activity/story/message），不启动新活动、不鼓励、不停止 worker。
func (s *Scheduler) reconcileDisabledBinding(ctx context.Context, bindingID int64, qq string, config Config) {
	selfID := mustInt64(qq)
	// 仅在共享缓存可信且确认在线时对账；缓存未就绪或离线时保留现状，避免误清。
	online, _, ready := s.client.CachedBotStatus(selfID)
	if !ready || online != 1 {
		return
	}
	petID := s.petID(ctx, selfID)
	if petID == "" {
		return
	}
	raw, err := s.client.GetPetActivityStatus(ctx, selfID, petID)
	if err != nil {
		return
	}
	status, ok := parseActivityStatus(raw)
	if !ok {
		return
	}
	// 外部活动（手机 QQ/其他节点发起）不纳入本节点主活动对账，避免把外部会话误显示为本节点自动任务。
	if status.ExternalActivity {
		return
	}
	now := timeutil.Now()
	message := "自动控制已关闭"
	if HasAnyIndependentFeature(config) {
		message = "自动控制已关闭，护理/福袋等仍运行"
	}
	tracked, err := LoadState(ctx, s.db, bindingID)
	if err != nil {
		return
	}
	if tracked.CurrentStoryID != "" {
		// Disabling automation does not cancel the game activity. Retain the
		// tracked story (including uncertain settlement) for re-enabling.
		s.updateDiagnostic(bindingID, message, "reconcile", "")
		return
	}
	if status.StateCode > 0 && strings.TrimSpace(status.StoryID) != "" {
		activity := activityFromStateCode(status.StateCode)
		if !validActivities[activity] {
			return
		}
		// 框架有本节点活动：同步显示。story 变化时重置鼓励计数，避免重新开启总开关后沿用旧计数。
		startedAt := ""
		if status.StartedAt > 0 {
			startedAt = time.Unix(status.StartedAt, 0).In(timeutil.Beijing).Format(time.RFC3339)
		}
		_, _ = s.db.ExecContext(ctx, `UPDATE pet_auto_control_states
			SET running = 1, current_activity = ?, current_option = '', current_story_id = ?,
				encourage_count = CASE WHEN current_story_id = ? THEN encourage_count ELSE 0 END,
				activity_started_at = CASE WHEN current_story_id = ? THEN activity_started_at ELSE ? END,
				settlement_pending = CASE WHEN current_story_id = ? THEN settlement_pending ELSE 0 END,
				message = ?, last_action = 'reconcile', last_error = '', updated_at = ?
			WHERE qq_binding_id = ?`,
			activity, status.StoryID, status.StoryID, status.StoryID, startedAt, status.StoryID, message, now, bindingID)
	} else {
		// 框架空闲：清除主活动跟踪，保持显示与实际一致。
		_, _ = s.db.ExecContext(ctx, `UPDATE pet_auto_control_states
			SET running = 0, current_activity = '', current_option = '', current_story_id = '',
				current_plan_item_id = '', current_duration_seconds = 0, encourage_count = 0,
				activity_started_at = '', settlement_pending = 0,
				message = ?, last_action = 'reconcile', last_error = '', updated_at = ?
			WHERE qq_binding_id = ? AND settlement_pending = 0`,
			message, now, bindingID)
	}
}

func withinLoginSyncGrace(updatedAt string, now time.Time) bool {
	updated, err := time.Parse(time.RFC3339, strings.TrimSpace(updatedAt))
	if err != nil {
		return false
	}
	elapsed := now.Sub(updated)
	return elapsed >= 0 && elapsed <= loginSyncGracePeriod
}

type activityStatus struct {
	StoryID          string
	StateCode        int64
	RemainingSeconds int64
	DurationSeconds  int64
	StartedAt        int64
	ExternalActivity bool
	// ExternalEnded 外部活动按 start+tot 估算已超过结算容差（f3 冻结），本节点应清除 occupied 并重新尝试。
	ExternalEnded bool
}

func parseActivityStatus(data []byte) (activityStatus, bool) {
	var value any
	if json.Unmarshal(data, &value) != nil {
		return activityStatus{}, false
	}
	status := activityStatus{StoryID: findString(value, "story_id")}
	if number, ok := findNumber(value, "state_code"); ok {
		status.StateCode = int64(number)
	}
	if number, ok := findNumber(value, "remaining_seconds"); ok {
		status.RemainingSeconds = int64(number)
	}
	if number, ok := findNumber(value, "duration_seconds"); ok {
		status.DurationSeconds = int64(number)
	}
	// 定制版 qqpet_get_pet_story_status 返回 data.response.field_N 结构（字段多为字符串数字）。
	// 经多账号对比确认的权威口径：
	//   field_2            = 任务 ID（"6100_/6400_/6700_/6900_"+uuid）
	//   field_1（本节点活动权威）：
	//     field_1 = 状态码（2 学习 / 51 工作 / 101 冒险；外部活动本节点拿不到 = 0）
	//     field_2 = 剩余秒数（本节点活动 = 真实剩余；外部活动 = 0）
	//     field_3 = 总时长秒；field_4 = 开始秒
	//   field_3（外部活动状态块）：
	//     field_1 = 是否有活动（注意：本节点活动时该字段反而是 false，f3 是旧快照，不可单独作为 active）
	//     field_2 = 活动归属：0/缺省=本节点活动；1=外部学习、2=外部打工、3=外部冒险
	//     field_4 = 外部活动结束毫秒时间戳（f3 在活动结束时生成一次后冻结）
	if root, ok := value.(map[string]any); ok {
		if data, ok := root["data"].(map[string]any); ok {
			if resp, ok := data["response"].(map[string]any); ok {
				if storyID, ok := resp["field_2"].(string); ok && strings.TrimSpace(storyID) != "" {
					status.StoryID = strings.TrimSpace(storyID)
				}
				// f1 是本节点活动的权威状态：code 非 0 即本节点活动进行中，直接采用真实剩余。
				if f1, ok := resp["field_1"].(map[string]any); ok {
					if n, ok := numberFrom(f1["field_4"]); ok && n > 0 {
						status.StartedAt = int64(n)
					}
					if n, ok := numberFrom(f1["field_1"]); ok && n > 0 {
						status.StateCode = int64(n)
					}
					if n, ok := numberFrom(f1["field_3"]); ok {
						status.DurationSeconds = int64(n)
					}
					if status.StateCode > 0 {
						if n, ok := numberFrom(f1["field_2"]); ok && n > 0 {
							status.RemainingSeconds = int64(n)
						}
					}
				}
				if status.StateCode == 0 {
					status.StateCode = stateCodeFromStoryPrefix(status.StoryID)
				}
				// f3.field_2 = 1/2/3 表示活动由其他会话（手机 QQ / 其他节点）启动，本节点 f1 拿不到状态。
				external := false
				if f3, ok := resp["field_3"].(map[string]any); ok {
					if origin, ok := numberFrom(f3["field_2"]); ok && origin >= 1 && origin <= 3 {
						external = true
					}
				}
				status.ExternalActivity = external
				// 外部活动：f1 拿不到剩余（为 0），但 f3 确认活动存在。f3 在活动结束后会冻结，
				// 因此用 f1.start + f1.tot 估算活动是否应已结束（含结算容差）：
				//   仍在进行 → 给 1 秒仅表示"进行中"，让 runBinding 等待并正确提示；
				//   应已结束 → 保持空闲，让 runBinding 走 start 由真实返回决定，避免永久卡 occupied。
				if external && status.RemainingSeconds == 0 {
					now := timeutil.Current().Unix()
					// f3.field_4 是活动结束时间（f3 在活动结束时生成一次后冻结）。
					// 若 f3 已生成结束时间且已到（结束快照），说明活动确实已结束：
					// 保持空闲，让 runBinding 的 trackedEnded 主动同步结算并立即进入下一轮，
					// 不再套用 300 秒容差——容差只用于真正的外部活动（手机/其他节点发起）。
					f3Ended := false
					if f3, ok := resp["field_3"].(map[string]any); ok {
						if endMs, ok := numberFrom(f3["field_4"]); ok && endMs > 0 && now >= int64(endMs/1000) {
							f3Ended = true
						}
					}
					if !f3Ended {
						// 真正的外部活动（f3 尚未生成结束时间）：用 f1.start + f1.tot 估算，
						// 结束后再等结算容差。
						shouldEnd := false
						if f1, ok := resp["field_1"].(map[string]any); ok {
							if start, ok := numberFrom(f1["field_4"]); ok && start > 0 {
								if tot, ok := numberFrom(f1["field_3"]); ok && tot > 0 {
									if now > int64(start)+int64(tot)+externalSettleGrace {
										shouldEnd = true
									}
								}
							}
						}
						if shouldEnd {
							// 外部活动已超过结算容差（f3 冻结），标记结束，runBinding 据此清除 occupied 并重试。
							status.ExternalEnded = true
						} else {
							status.RemainingSeconds = 1
						}
					}
				}
			}
		}
	}
	return status, true
}

// stateCodeFromStoryPrefix 由定制版任务 ID 前缀映射活动状态码（与 activityFromStateCode 对齐）。
func stateCodeFromStoryPrefix(storyID string) int64 {
	if len(storyID) < 4 {
		return 0
	}
	switch storyID[:4] {
	case "6100":
		return 2
	case "6400":
		return 51
	case "6700":
		return 101
	default:
		return 0
	}
}

func trackedActivityEnded(currentStoryID, reportedStoryID string, inProgress bool) bool {
	currentStoryID = strings.TrimSpace(currentStoryID)
	reportedStoryID = strings.TrimSpace(reportedStoryID)
	return currentStoryID != "" && (reportedStoryID != currentStoryID || !inProgress)
}

func completedActivityDuration(cachedDuration, statusDuration int64) int64 {
	if cachedDuration > 0 {
		return cachedDuration
	}
	return statusDuration
}

// 单节活动实际耗时的合理性保护。
const (
	// activityDurationToleranceSeconds：实际墙钟耗时相对标称时长允许的额外容差（检测/结算延迟）。
	activityDurationToleranceSeconds int64 = 120
	// activityAbsoluteMaxSeconds：标称缺失时单节活动耗时的绝对上限（8 小时）。
	activityAbsoluteMaxSeconds int64 = 8 * 3600
)

// actualActivityDuration 使用独立的 activity_started_at，不使用会被诊断记录覆盖的 last_run_at。
// 背景：完成时若整段累加框架返回的标称总时长，而框架侧活动实际节奏更短（如标称 13 分钟、实际约 10 分钟），
// 逐节累加的今日时长就会超过真实经过时间，出现“一天还没过完却显示 14+ 小时”。改用实际耗时后，
// 各节活动在时间轴上不重叠，今日总时长在物理上不可能超过当天已过时间。
// 标称时长仅作回退与合理性上限：开始时间缺失/解析失败，或实际耗时明显异常时使用。
func (s *Scheduler) actualActivityDuration(ctx context.Context, bindingID int64, nominal int64) int64 {
	var lastRun string
	if err := s.db.QueryRowContext(ctx,
		"SELECT activity_started_at FROM pet_auto_control_states WHERE qq_binding_id = ?",
		bindingID).Scan(&lastRun); err != nil || lastRun == "" {
		return nominal
	}
	return durationFromActivityStart(lastRun, nominal, timeutil.Current())
}

func activityInProgress(data []byte, status struct {
	StoryID          string `json:"story_id"`
	RemainingSeconds int64  `json:"remaining_seconds"`
}) bool {
	if current := mokant.PetOperationResponse(data, "activity.status"); current != nil {
		var state struct {
			StoryID  string `json:"story_id"`
			Finished *bool  `json:"finished"`
		}
		if json.Unmarshal(current, &state) == nil && strings.TrimSpace(state.StoryID) != "" {
			return state.Finished == nil || !*state.Finished
		}
		return false
	}
	if status.RemainingSeconds > 0 && status.StoryID != "" {
		return true
	}
	var value any
	if json.Unmarshal(data, &value) != nil {
		return false
	}
	return activityValueInProgress(value)
}

func activityValueInProgress(value any) bool {
	switch item := value.(type) {
	case map[string]any:
		storyID, hasStory := item["story_id"].(string)
		remaining, hasRemaining := numberFrom(item["remaining_seconds"])
		if !hasRemaining {
			remaining, hasRemaining = numberFrom(item["remainingSeconds"])
		}
		if hasRemaining {
			return remaining > 0 && strings.TrimSpace(storyID) != ""
		}
		if hasStory && strings.TrimSpace(storyID) != "" {
			if state, ok := numberFrom(item["state_code"]); ok && state > 0 {
				return true
			}
			if state, ok := numberFrom(item["stateCode"]); ok && state > 0 {
				return true
			}
			if active, ok := item["active"].(bool); ok && active {
				return true
			}
		}
		for _, key := range []string{"data", "activity", "status", "result"} {
			if activityValueInProgress(item[key]) {
				return true
			}
		}
	case []any:
		for _, child := range item {
			if activityValueInProgress(child) {
				return true
			}
		}
	}
	return false
}

func (s *Scheduler) runPetCare(ctx context.Context, bindingID int64, qq string, config Config) bool {
	if !config.AutoFeedEnabled && !config.AutoBatheEnabled {
		return false
	}
	// 原子占用本轮护理槽位：runBinding 与独立 tick 可能并发，必须先占位再执行，避免同轮重复喂/洗。
	if !s.tryAcquireCareSlotWithCooldown(bindingID, careCooldown(config)) {
		return false
	}
	selfID := mustInt64(qq)
	// 定制版宠物 ID、体力（饥饿）、清洁值都在 qqpet_get_user_pet 同一帧里（已被框架解析为 JSON），
	// 一次拉取即可，不再解析 qqpet_get_numeric_metrics 的 base64 protobuf。
	profile, err := s.client.GetPetProfile(ctx, selfID)
	if err != nil {
		s.record(bindingID, "vitals", "", "", false, err.Error(), "")
		return true
	}
	petID, hunger, cleanliness, gotHunger, gotCleanliness := parseCareState(profile)
	if petID != "" && mokant.PetOperationResponse(profile, "profile") != nil {
		vitals, err := s.client.GetPetVitals(ctx, selfID, petID)
		if err != nil {
			s.record(bindingID, "vitals", "", "", false, err.Error(), "")
			return true
		}
		var state struct {
			PetID       string   `json:"pet_id"`
			Hunger      *float64 `json:"hunger"`
			Cleanliness *float64 `json:"cleanliness"`
		}
		if json.Unmarshal(mokant.PetOperationResponse(vitals, "vitals"), &state) == nil && state.PetID == petID {
			if state.Hunger != nil && *state.Hunger >= 0 && *state.Hunger <= 100 {
				hunger, gotHunger = *state.Hunger, true
			}
			if state.Cleanliness != nil && *state.Cleanliness >= 0 && *state.Cleanliness <= 100 {
				cleanliness, gotCleanliness = *state.Cleanliness, true
			}
		}
	}
	if petID == "" {
		s.record(bindingID, "vitals", "", "", false, "宠物资料读取失败", string(profile))
		return true
	}
	acted := false
	if config.AutoFeedEnabled && !gotHunger {
		s.recordTaskFailure(bindingID, "vitals", "", "自动喂食", errors.New("宠物资料未返回有效体力值，已跳过喂食"))
	}
	if config.AutoBatheEnabled && !gotCleanliness {
		s.recordTaskFailure(bindingID, "vitals", "", "自动洗护", errors.New("宠物资料未返回有效清洁值，已跳过洗护"))
	}
	if config.AutoFeedEnabled && gotHunger && hunger <= float64(config.AutoFeedThreshold) {
		if s.feedIfNeeded(ctx, bindingID, qq, petID, config.AutoFeedFood, hunger) {
			acted = true
		}
	}
	if config.AutoBatheEnabled && gotCleanliness && cleanliness <= float64(config.AutoBatheThreshold) {
		if s.batheIfNeeded(ctx, bindingID, qq, petID, config.AutoBatheItem, cleanliness) {
			acted = true
		}
	}
	return acted
}

// tryAcquireCareSlot 原子地检查并占用本轮护理槽位：冷却期内返回 false，否则立即记录当前时间并返回 true。
// 把“检查+占位”做成原子操作，避免活动循环与独立 tick 并发时同轮重复喂食/洗护。
func (s *Scheduler) tryAcquireCareSlot(bindingID int64) bool {
	return s.tryAcquireCareSlotWithCooldown(bindingID, petCareCooldown)
}

func careCooldown(config Config) time.Duration {
	if config.CareCooldownSeconds < 5 {
		return petCareCooldown
	}
	return time.Duration(config.CareCooldownSeconds) * time.Second
}

func (s *Scheduler) tryAcquireCareSlotWithCooldown(bindingID int64, cooldown time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := timeutil.Current()
	if last, ok := s.lastCareAt[bindingID]; ok && now.Sub(last) < cooldown {
		return false
	}
	s.lastCareAt[bindingID] = now
	return true
}

// runPetCareTick 独立的喂自己/洗护调度：仅看 auto_feed_enabled / auto_bathe_enabled，
// 不受主 enabled 开关影响，使"只开自动喂食/洗护、未开主开关"的账号也能执行。
func (s *Scheduler) runPetCareTick(parent context.Context, bindingID int64, qq string) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	config, err := LoadConfig(ctx, s.db, bindingID)
	if err != nil || (!config.AutoFeedEnabled && !config.AutoBatheEnabled) || s.quietNow(ctx, bindingID) {
		return
	}
	s.mu.Lock()
	last := s.lastCareAt[bindingID]
	s.mu.Unlock()
	if !last.IsZero() && timeutil.Current().Sub(last) < careCooldown(config) {
		return
	}
	// 离线 / 登录同步中：静默跳过，不调用接口、不记录。
	if _, readyErr := s.checkBindingReady(ctx, bindingID, qq); readyErr != nil {
		return
	}
	s.runPetCare(ctx, bindingID, qq, config)
}

// parseCareState 从 qqpet_get_user_pet 返回帧解析本人宠物 ID、用于喂食/洗护判定的当前状态值。
//
// 权威“当前值”在 response.pet.field_5.field_4：它是一个按维度组织的 map，每项 field_6 标识维度，
// field_3 为当前值（0-100）、field_2 恒为满值 100、field_4 为游戏内置的照料阈值线（约 58~62）：
//   - field_6=3：体力/饱腹（喂食判定），喂食接口在它高于阈值线时返回“已经饱了”；
//   - field_6=5：清洁（洗护判定），洗护接口返回的 clean_value 与它一致；
//   - field_6=2：心情，field_6=0：平均。
//
// 注意：field_5.field_2 字符串（形如 "1=心情|2=..|3=.."）是官方 App 环形展示用的“综合状态进度”，
// 与“是否需要喂食/洗护”并不对应——实测已饱/已干净的宠物该串仍显示 55/56（如饱腹宠物体力 67、清洁 69
// 时该串为 1=10|2=56|3=59）。它只供前端环形图展示，不能用作自动照料阈值，否则会对已饱/已干净的宠物
// 反复喂食洗护（服务端虽返回“已经饱了”/is_clean=true 不实际消耗，但会空转刷屏）。
func parseCareState(raw []byte) (petID string, hunger, cleanliness float64, gotHunger, gotCleanliness bool) {
	if current := mokant.PetOperationResponse(raw, "friend.profile"); current != nil {
		var profile struct {
			PetID  string `json:"pet_id"`
			Vitals struct {
				Hunger      *float64 `json:"hunger"`
				Cleanliness *float64 `json:"cleanliness"`
			} `json:"vitals"`
		}
		if json.Unmarshal(current, &profile) != nil {
			return "", 0, 0, false, false
		}
		petID = strings.TrimSpace(profile.PetID)
		if profile.Vitals.Hunger != nil && *profile.Vitals.Hunger >= 0 && *profile.Vitals.Hunger <= 100 {
			hunger, gotHunger = *profile.Vitals.Hunger, true
		}
		if profile.Vitals.Cleanliness != nil && *profile.Vitals.Cleanliness >= 0 && *profile.Vitals.Cleanliness <= 100 {
			cleanliness, gotCleanliness = *profile.Vitals.Cleanliness, true
		}
		return petID, hunger, cleanliness, gotHunger, gotCleanliness
	}
	if current := mokant.PetOperationResponse(raw, "profile"); current != nil {
		var profile struct {
			PetID string `json:"pet_id"`
		}
		if json.Unmarshal(current, &profile) == nil {
			return strings.TrimSpace(profile.PetID), 0, 0, false, false
		}
	}
	var root struct {
		Data struct {
			Response struct {
				Pet struct {
					Field101 string `json:"field_101"`
					Field5   struct {
						Field4 map[string]struct {
							Field3 *float64 `json:"field_3"`
							Field6 *float64 `json:"field_6"`
						} `json:"field_4"`
					} `json:"field_5"`
				} `json:"pet"`
			} `json:"response"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &root) != nil {
		return "", 0, 0, false, false
	}
	pet := root.Data.Response.Pet
	petID = strings.TrimSpace(pet.Field101)
	for _, it := range pet.Field5.Field4 {
		if it.Field3 == nil || it.Field6 == nil || *it.Field3 < 0 || *it.Field3 > 100 {
			continue
		}
		switch *it.Field6 {
		case 3: // 体力/饱腹
			hunger, gotHunger = *it.Field3, true
		case 5: // 清洁
			cleanliness, gotCleanliness = *it.Field3, true
		}
	}
	return petID, hunger, cleanliness, gotHunger, gotCleanliness
}

// friendCareState 实时读取好友宠物当前的饥饿/清洁状态。
// 好友帧 qqpet_get_other_user_pet 的 data.response.pet 与自己帧同构，直接复用 parseCareState。
// 任一读取/解析失败时 got 标志均为 false，不能据此认定需要照料。
func (s *Scheduler) friendCareState(ctx context.Context, selfID int64, friendQQ string) (hunger, cleanliness float64, gotHunger, gotCleanliness bool) {
	raw, err := s.client.GetFriendPetProfile(ctx, selfID, friendQQ, "")
	if err != nil {
		return 0, 0, false, false
	}
	_, hunger, cleanliness, gotHunger, gotCleanliness = parseCareState(raw)
	return hunger, cleanliness, gotHunger, gotCleanliness
}

// feedAlreadyFull 解析 qqpet_feeding 的游戏侧响应：框架 ok 仅代表请求受理，
// 真正的喂食结果在 data.response.field_1（0=实际喂食成功；1=未喂食，field_3 通常为“已经饱了，一会再喂吧～”）。
// 返回 true 表示宠物当前无需喂食（已饱/消化中），本次未实际消耗食物。
func feedAlreadyFull(resp json.RawMessage) bool {
	if len(resp) == 0 {
		return false
	}
	var v struct {
		Data struct {
			Response struct {
				Field1 float64 `json:"field_1"`
				Field3 string  `json:"field_3"`
			} `json:"response"`
		} `json:"data"`
	}
	if json.Unmarshal(resp, &v) != nil {
		return false
	}
	return v.Data.Response.Field1 == 1
}

// bathHadNoEffect 解析 qqpet_use_bath_item 的游戏侧响应：data.response.field_2 为本次清洁值增量，
// 为 0 表示宠物本来就干净、未消耗洗护用品（此时 clean_value 通常已是 100、is_clean=true）。
func bathHadNoEffect(resp json.RawMessage) bool {
	if len(resp) == 0 {
		return false
	}
	var v struct {
		Data struct {
			Response struct {
				Field2  float64 `json:"field_2"`
				IsClean bool    `json:"is_clean"`
			} `json:"response"`
		} `json:"data"`
	}
	if json.Unmarshal(resp, &v) != nil {
		return false
	}
	r := v.Data.Response
	return r.Field2 == 0 && r.IsClean
}

// resolveFoodIDByName 按名称解析食物 food_id：先查库存，再查食物商店目录。
func (s *Scheduler) resolveFoodIDByName(ctx context.Context, selfID int64, petID, name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	if inventory, err := s.client.GetFeedTimesInfo(ctx, selfID, petID); err == nil {
		if id := findItemID(inventory, name, "food_id"); id != "" {
			return id
		}
	}
	if shop, err := s.client.GetFoodShop(ctx, selfID, petID); err == nil {
		if id := findItemID(shop, name, "food_id"); id != "" {
			return id
		}
	}
	return ""
}

// ensureFoodItemStock 检查指定食物库存，并在支持指定食物购买时补货。
func (s *Scheduler) ensureFoodItemStock(ctx context.Context, bindingID, selfID int64, petID, foodID string) (bool, error) {
	foodID = strings.TrimSpace(foodID)
	if foodID == "" {
		return false, errors.New("食物 food_id 为空")
	}
	inventory, err := s.client.GetFeedTimesInfo(ctx, selfID, petID)
	if err != nil {
		return false, err
	}
	stock, found := findItemStockByID(inventory, foodID, "food_id")
	if mokant.PetOperationResponse(inventory, "food.catalog") != nil {
		return s.restockNormalizedFood(s.guard(ctx, bindingID, friendFeed), bindingID, selfID, petID, foodID, inventory)
	}
	if !found {
		stock = 0
	}
	if stock >= 5 {
		return false, nil
	}
	if _, err := s.client.BuyFood(s.guard(ctx, bindingID, friendFeed), selfID, petID, foodID, 10); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Scheduler) feedIfNeeded(ctx context.Context, bindingID int64, qq, petID, food string, hunger float64) bool {
	selfID := mustInt64(qq)
	flow, release, flowErr := s.client.AcquirePetStateFlow(ctx, selfID)
	if flowErr != nil {
		s.recordTaskFailure(bindingID, "feed_inventory", food, "喂食准备", flowErr)
		return true
	}
	defer release()
	ctx = flow
	if s.reconcilePendingCare(ctx, bindingID, selfID, petID, "feed") {
		return true
	}
	// 定制版本人食物库存走 qqpet_get_feed_times_info 的 response.food_inventory（含 name/food_id/balance）；
	// qqpet_get_food_shop 仅为商店目录（gold 价格），不含库存数量，不能用它判断库存。
	inventory, err := s.client.GetFeedTimesInfo(ctx, selfID, petID)
	if err != nil {
		s.record(bindingID, "feed_inventory", "", food, false, err.Error(), "")
		return true
	}
	foodID := findItemID(inventory, food, "food_id")
	stock, found := findItemStock(inventory, food)
	normalized := mokant.PetOperationResponse(inventory, "food.catalog") != nil
	if (!found || foodID == "") && !normalized {
		// 库存里没有该食物（可能尚未拥有）：从食物商店目录解析 food_id，再走购买流程补足库存。
		if shop, shopErr := s.client.GetFoodShop(ctx, selfID, petID); shopErr == nil {
			if id := findItemID(shop, food, "food_id"); id != "" {
				foodID = id
				if !found {
					stock, found = 0, true
				}
			}
		}
	}
	if !found || foodID == "" {
		s.record(bindingID, "feed_inventory", "", food, false, "食物库存中未找到目标食物，已跳过", string(inventory))
		return true
	}
	if normalized {
		restocked, buyErr := s.restockNormalizedFood(s.guard(ctx, bindingID, petFeed), bindingID, selfID, petID, foodID, inventory)
		if buyErr != nil && stock == 0 {
			s.record(bindingID, "buy_food", "", food, false, buyErr.Error(), "")
			return true
		}
		if restocked {
			s.record(bindingID, "buy_food", "", food, true, "已自动购买 10 个饼干，库存已确认", "")
		}
	}
	if stock < 5 && !normalized {
		if _, err = s.client.BuyFood(s.guard(ctx, bindingID, petFeed), selfID, petID, foodID, 10); err != nil {
			// 补货失败（如金币不足）不阻断：身上还有存货就继续喂食，避免宠物因买不起而饿着。
			s.record(bindingID, "buy_food", "", food, false, err.Error()+"（补货失败，仍尝试用现有库存喂食）", "")
		} else {
			s.record(bindingID, "buy_food", "", food, true, "库存低于 5，已自动购买 10 个", "")
		}
	}
	return s.submitCare(ctx, bindingID, selfID, petID, "feed", food, "food.feed", normalized, func() (json.RawMessage, error) {
		return s.client.FeedPet(s.guard(ctx, bindingID, petFeed), selfID, petID, foodID)
	})
}

func (s *Scheduler) batheIfNeeded(ctx context.Context, bindingID int64, qq, petID, item string, cleanliness float64) bool {
	selfID := mustInt64(qq)
	flow, release, flowErr := s.client.AcquirePetStateFlow(ctx, selfID)
	if flowErr != nil {
		s.recordTaskFailure(bindingID, "bath_inventory", item, "洗护准备", flowErr)
		return true
	}
	defer release()
	ctx = flow
	if s.reconcilePendingCare(ctx, bindingID, selfID, petID, "bathe") {
		return true
	}
	inventory, err := s.client.GetPetBathInventory(ctx, selfID)
	if err != nil {
		s.record(bindingID, "bath_inventory", "", item, false, err.Error(), "")
		return true
	}
	catalog, err := s.client.GetPetBathCatalog(ctx, selfID)
	if err != nil {
		s.record(bindingID, "bath_catalog", "", item, false, err.Error(), "")
		return true
	}
	itemID := findItemID(catalog, item, "item_id")
	if itemID == "" {
		s.record(bindingID, "bath_catalog", "", item, false, "洗护目录中未找到目标物品或 item_id", string(catalog))
		return true
	}
	stock, found := findItemStockByID(inventory, itemID, "item_id")
	normalized := mokant.PetOperationResponse(inventory, "bath.inventory") != nil
	if normalized {
		stock, found = mokant.BathStock(inventory, itemID)
	}
	if !found {
		s.record(bindingID, "bath_inventory", "", item, false, "洗护库存中未找到目标 item_id 或数量", string(inventory))
		return true
	}
	if normalized {
		restocked, buyErr := s.restockNormalizedBath(s.guard(ctx, bindingID, petBathe), bindingID, selfID, petID, itemID, inventory)
		if buyErr != nil && stock == 0 {
			s.record(bindingID, "buy_bath", "", item, false, buyErr.Error(), "")
			return true
		}
		if restocked {
			stock = 10
			s.record(bindingID, "buy_bath", "", item, true, "已自动购买 10 个洗护用品，库存已确认", "")
		}
	} else if stock < 5 {
		purchase, err := s.client.BuyPetBathItem(s.guard(ctx, bindingID, petBathe), selfID, petID, itemID, 10)
		if err != nil {
			// 补货失败（如金币不足）不阻断：身上还有存货就继续洗护，避免宠物因买不起而脏着。
			s.record(bindingID, "buy_bath", "", item, false, err.Error()+"（补货失败，仍尝试用现有库存洗护）", "")
		} else if mokant.PetOperationResponse(purchase, "bath.buy") != nil {
			updated, _ := s.client.GetPetBathInventory(ctx, selfID)
			if after, known := mokant.BathStock(updated, itemID); known && after > stock {
				stock = after
				s.record(bindingID, "buy_bath", "", item, true, "洗护用品库存已更新", "")
			} else {
				s.record(bindingID, "buy_bath", "", item, false, "洗护订单已提交，库存待确认", "")
			}
		} else {
			s.record(bindingID, "buy_bath", "", item, true, "库存低于 5，已自动购买 10 个", "")
			stock += 10
		}
	}
	if stock == 0 {
		return true
	}
	return s.submitCare(ctx, bindingID, selfID, petID, "bathe", item, "bath.use", mokant.PetOperationResponse(catalog, "bath.catalog") != nil, func() (json.RawMessage, error) {
		return s.client.BathePet(s.guard(ctx, bindingID, petBathe), selfID, petID, itemID, 1)
	})
}

func (s *Scheduler) petID(ctx context.Context, selfID int64) string {
	// petID 是宠物固定标识，领养后不变；缓存后避免每个 runBinding（15s）都发 get_user_pet。
	if cached, ok := s.petIDCache.Load(selfID); ok {
		if text, _ := cached.(string); text != "" {
			return text
		}
	}
	data, err := s.client.GetPetProfile(ctx, selfID)
	if err != nil {
		var bindingID int64
		if e := s.db.QueryRowContext(ctx, `SELECT id FROM qq_bindings WHERE qq_number=?`, fmt.Sprint(selfID)).Scan(&bindingID); e == nil {
			s.recordTaskFailure(bindingID, "pet_profile", "", "本人宠物资料", err)
		}
		return ""
	}
	if petID, _, _, _, _ := parseCareState(data); petID != "" {
		s.petIDCache.Store(selfID, petID)
		return petID
	}
	value := decodeObject(data)
	if value["type"] == "action_result" {
		// The frame's id identifies the request, not the pet.
		value, _ = value["data"].(map[string]any)
	}
	for _, key := range []string{"pet_id", "id"} {
		if text, ok := value[key].(string); ok && text != "" {
			s.petIDCache.Store(selfID, text)
			return text
		}
	}
	return ""
}

func decodeObject(data []byte) map[string]any {
	var value any
	if json.Unmarshal(data, &value) != nil {
		return map[string]any{}
	}
	if object, ok := value.(map[string]any); ok {
		return object
	}
	return map[string]any{}
}

func findStartStoryID(result []byte) string {
	if id := findStoryID(result); id != "" {
		return id
	}
	var payload struct {
		Data struct {
			Response map[string]any `json:"response"`
		} `json:"data"`
	}
	if json.Unmarshal(result, &payload) != nil {
		return ""
	}
	if s, ok := payload.Data.Response["field_2"].(string); ok && strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s)
	}
	return ""
}

func findStoryID(data []byte) string {
	var value any
	if json.Unmarshal(data, &value) != nil {
		return ""
	}
	return findString(value, "story_id")
}

func findActivityDuration(result, options []byte, optionName string) int64 {
	var value any
	if json.Unmarshal(result, &value) == nil {
		if duration, ok := findNumber(value, "duration_seconds"); ok && duration > 0 {
			return int64(duration)
		}
		// 启动结果的权威总时长在 data.response.status_info.field_3（field_2 为剩余秒，会逐秒减少），
		// 字段为字符串数字；saved 路径没有 options 时也能取到，避免时长记 0。
		if duration, ok := findStartStatusDuration(value); ok && duration > 0 {
			return duration
		}
	}
	var payload struct {
		Options []struct {
			Name     string `json:"name"`
			Duration int64  `json:"duration_seconds"`
		} `json:"options"`
	}
	if json.Unmarshal(options, &payload) == nil {
		for _, option := range payload.Options {
			if option.Name == optionName && option.Duration > 0 {
				return option.Duration
			}
		}
	}
	return 0
}

// findStartStatusDuration 从活动启动结果的 data.response.status_info 中取会话总时长 field_3。
func findStartStatusDuration(value any) (int64, bool) {
	root, ok := value.(map[string]any)
	if !ok {
		return 0, false
	}
	data, ok := root["data"].(map[string]any)
	if !ok {
		return 0, false
	}
	resp, ok := data["response"].(map[string]any)
	if !ok {
		return 0, false
	}
	status, ok := resp["status_info"].(map[string]any)
	if !ok {
		return 0, false
	}
	if n, ok := numberFrom(status["field_3"]); ok && n > 0 {
		return int64(n), true
	}
	return 0, false
}

func findString(value any, key string) string {
	switch item := value.(type) {
	case map[string]any:
		if text, ok := item[key].(string); ok && strings.TrimSpace(text) != "" {
			return strings.TrimSpace(text)
		}
		for _, child := range item {
			if text := findString(child, key); text != "" {
				return text
			}
		}
	case []any:
		for _, child := range item {
			if text := findString(child, key); text != "" {
				return text
			}
		}
	}
	return ""
}

func findNumber(value any, key string) (float64, bool) {
	if object, ok := value.(map[string]any); ok {
		if number, ok := numberFrom(object[key]); ok {
			return number, true
		}
		for _, child := range object {
			if number, ok := findNumber(child, key); ok {
				return number, true
			}
		}
	}
	return 0, false
}

func findItemStock(data []byte, name string) (int64, bool) {
	var value any
	if json.Unmarshal(data, &value) != nil {
		return 0, false
	}
	return findItemStockValue(value, strings.TrimSpace(name))
}

func findItemStockByID(data []byte, itemID, idKey string) (int64, bool) {
	if strings.TrimSpace(itemID) == "" {
		return 0, false
	}
	var value any
	if json.Unmarshal(data, &value) != nil {
		return 0, false
	}
	return findItemStockByIDValue(value, strings.TrimSpace(itemID), idKey)
}

func findItemID(data []byte, name, idKey string) string {
	var value any
	if json.Unmarshal(data, &value) != nil {
		return ""
	}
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
	return walk(value)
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
				if number, ok := numberFrom(object[key]); ok {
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
				if number, ok := numberFrom(object[key]); ok {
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

func numberFrom(value any) (float64, bool) {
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

func (s *Scheduler) markOfflineGrace(bindingID int64, now time.Time) time.Time {
	s.offlineGraceMu.Lock()
	defer s.offlineGraceMu.Unlock()
	first, exists := s.offlineFirstAt[bindingID]
	if !exists {
		first = now
		s.offlineFirstAt[bindingID] = now
	}
	return first
}

func (s *Scheduler) clearOfflineGrace(bindingID int64) {
	s.offlineGraceMu.Lock()
	delete(s.offlineFirstAt, bindingID)
	s.offlineGraceMu.Unlock()
}

func (s *Scheduler) disableBinding(bindingID int64, message string) {
	now := timeutil.Now()
	if _, err := s.db.Exec("UPDATE pet_auto_control_configs SET enabled = 0, updated_at = ? WHERE qq_binding_id = ?", now, bindingID); err != nil {
		s.log.Error("自动控制关闭失败", "binding_id", bindingID, "error", err)
	}
	s.StopBinding(bindingID)
	s.record(bindingID, "precheck", "", "", false, message, "")
	s.updateDiagnostic(bindingID, message, "precheck", message)
	s.log.Warn("自动控制任务前置检查失败，已持久化关闭", "binding_id", bindingID, "message", message)
}

// insertLog 包级日志写入，供不持有 Scheduler 的函数（如 SaveConfig）记录可追溯事件，不联动状态。
func insertLog(ctx context.Context, db database.Store, bindingID int64, action, activity, option string, success bool, message, details string) {
	_, _ = db.ExecContext(ctx, "INSERT INTO pet_auto_control_logs (qq_binding_id, action, activity, option_name, success, message, details, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)", bindingID, action, activity, option, boolInt(success), message, details, timeutil.Now())
}

func (s *Scheduler) record(bindingID int64, action, activity, option string, success bool, message, details string) {
	now := timeutil.Now()
	_, _ = s.db.Exec("INSERT INTO pet_auto_control_logs (qq_binding_id, action, activity, option_name, success, message, details, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)", bindingID, action, activity, option, boolInt(success), message, details, now)
	switch action {
	case "start", "encourage":
		if success {
			s.updateState(bindingID, true, activity, option, message, action, details)
		} else {
			s.updateDiagnostic(bindingID, message, action, detailsOrMessage(details, message))
		}
	case "complete":
		if success {
			s.updateState(bindingID, false, "", "", message, action, details)
		} else {
			s.updateDiagnostic(bindingID, message, action, detailsOrMessage(details, message))
		}
	case "precheck":
		s.updateDiagnostic(bindingID, message, action, detailsOrMessage(details, message))
	default:
		if !success {
			_, _ = s.db.Exec("UPDATE pet_auto_control_states SET last_action = ?, last_error = ?, last_run_at = ?, updated_at = ? WHERE qq_binding_id = ?", action, detailsOrMessage(details, message), now, now, bindingID)
		}
	}
}

func detailsOrMessage(details, message string) string {
	if strings.TrimSpace(details) != "" {
		return details
	}
	return message
}

// Diagnostic updates must not erase the story needed for settlement recovery.
func (s *Scheduler) updateDiagnostic(bindingID int64, message, action, lastError string) {
	_, _ = s.db.Exec(`UPDATE pet_auto_control_states SET message = ?, last_action = ?,
		last_error = ?, last_run_at = ?, updated_at = ? WHERE qq_binding_id = ?`,
		message, action, lastError, timeutil.Now(), timeutil.Now(), bindingID)
}

// bumpEncourageCount 把当前活动鼓励计数 +1 并返回新值；活动开始时计数已重置为 0。
func (s *Scheduler) bumpEncourageCount(ctx context.Context, bindingID int64) int64 {
	now := timeutil.Now()
	_, _ = s.db.ExecContext(ctx, "UPDATE pet_auto_control_states SET encourage_count = encourage_count + 1, updated_at = ? WHERE qq_binding_id = ?", now, bindingID)
	var count int64
	_ = s.db.QueryRowContext(ctx, "SELECT COALESCE(encourage_count, 0) FROM pet_auto_control_states WHERE qq_binding_id = ?", bindingID).Scan(&count)
	return count
}

func (s *Scheduler) updateState(bindingID int64, running bool, activity, option, message, action, lastError string) {
	if !running {
		activity = ""
		option = ""
	}
	_, _ = s.db.Exec(`INSERT INTO pet_auto_control_states
		(qq_binding_id, running, current_activity, current_option, current_story_id, current_plan_item_id,
		 current_duration_seconds, message, last_action, last_error, last_run_at, updated_at)
		VALUES (?, ?, ?, ?, '', '', 0, ?, ?, ?, ?, ?)
		ON CONFLICT(qq_binding_id) DO UPDATE SET running = excluded.running,
		 current_activity = excluded.current_activity, current_option = excluded.current_option,
		 current_story_id = CASE WHEN excluded.running = 1 THEN pet_auto_control_states.current_story_id ELSE '' END,
		 current_plan_item_id = CASE WHEN excluded.running = 1 THEN pet_auto_control_states.current_plan_item_id ELSE '' END,
		 current_duration_seconds = CASE WHEN excluded.running = 1 THEN pet_auto_control_states.current_duration_seconds ELSE 0 END,
		 activity_started_at = CASE WHEN excluded.running = 1 THEN pet_auto_control_states.activity_started_at ELSE '' END,
		 settlement_pending = CASE WHEN excluded.running = 1 THEN pet_auto_control_states.settlement_pending ELSE 0 END,
		 message = excluded.message, last_action = excluded.last_action, last_error = excluded.last_error,
		 last_run_at = excluded.last_run_at, updated_at = excluded.updated_at`,
		bindingID, boolInt(running), activity, option, message, action, lastError, timeutil.Now(), timeutil.Now())
}

func (s *Scheduler) clearRunningActivity(bindingID int64, message, action string) {
	now := timeutil.Now()
	_, _ = s.db.Exec("UPDATE pet_auto_control_states SET running = 0, current_activity = '', current_option = '', current_story_id = '', current_plan_item_id = '', current_duration_seconds = 0, activity_started_at = '', settlement_pending = 0, message = ?, last_action = ?, last_error = '', last_run_at = ?, updated_at = ? WHERE qq_binding_id = ?", message, action, now, now, bindingID)
}

// tryReclaimActivity 在节点断开重连导致本地跟踪被清空、但框架实时活动仍在进行时，
// 重新认领本节点活动并恢复跟踪。仅当实时状态码能映射到有效活动、且能匹配到未完成计划项时才认领。
func (s *Scheduler) tryReclaimActivity(ctx context.Context, bindingID int64, config Config, status activityStatus) (State, bool) {
	activity := activityFromStateCode(status.StateCode)
	if !validActivities[activity] || strings.TrimSpace(status.StoryID) == "" {
		return State{}, false
	}
	var matched *PlanItem
	for index := range config.Plan {
		item := &config.Plan[index]
		if item.Activity != activity || item.Completed {
			continue
		}
		mode := item.ControlMode
		if mode == "" {
			mode = "duration"
		}
		if mode == "count" {
			if item.Count > item.ExecutedCount {
				matched = item
				break
			}
		} else if item.Hours > 0 && item.ExecutedSeconds < item.Hours*3600 {
			matched = item
			break
		}
	}
	if matched == nil {
		return State{}, false
	}
	option := matched.SchoolOption
	if activity == "work" {
		option = matched.WorkOption
	}
	now := timeutil.Now()
	startedAt := ""
	if status.StartedAt > 0 {
		startedAt = time.Unix(status.StartedAt, 0).In(timeutil.Beijing).Format(time.RFC3339)
	}
	// Never reclaim a stale framework report for a story already settled.
	result, err := s.db.ExecContext(ctx, `UPDATE pet_auto_control_states SET running = 1,
		activity_started_at = CASE WHEN current_story_id = ? THEN activity_started_at ELSE ? END,
		settlement_pending = CASE WHEN current_story_id = ? THEN settlement_pending ELSE 0 END,
		current_activity = ?, current_option = ?, current_story_id = ?, current_plan_item_id = ?,
		current_duration_seconds = ?, message = '已重新认领进行中的活动', last_action = 'reclaim', last_error = '', updated_at = ?
		WHERE qq_binding_id = ? AND NOT EXISTS (
			SELECT 1 FROM pet_auto_control_completions WHERE qq_binding_id = ? AND story_id = ?
		)`,
		status.StoryID, startedAt, status.StoryID, activity, option, status.StoryID, matched.ID, status.DurationSeconds, now, bindingID, bindingID, status.StoryID)
	if err != nil {
		return State{}, false
	}
	if affected, err := result.RowsAffected(); err != nil || affected != 1 {
		return State{}, false
	}
	reloaded, loadErr := LoadState(ctx, s.db, bindingID)
	if loadErr != nil {
		return State{}, false
	}
	return reloaded, true
}

func nextActivity(config Config) (string, bool) {
	modes := map[string]string{"school": config.SchoolControlMode, "work": config.WorkControlMode, "adventure": config.AdventureControlMode}
	remaining := map[string]int64{"school": config.SchoolRemaining, "work": config.WorkRemaining, "adventure": config.AdventureRemain}
	durations := map[string]int64{"school": config.SchoolDuration, "work": config.WorkDuration, "adventure": config.AdventureDuration}
	used := map[string]int64{"school": config.SchoolDurationUsed, "work": config.WorkDurationUsed, "adventure": config.AdventureDurationUsed}
	for _, activity := range config.ActivityOrder {
		if !validActivities[activity] {
			continue
		}
		if modes[activity] == "duration" {
			if durations[activity] > used[activity] {
				return activity, true
			}
		} else if remaining[activity] > 0 {
			return activity, true
		}
	}
	return "", false
}

func pickOption(data []byte, activity, target, workOption string) string {
	option, _, _ := pickOptionDetails(data, activity, target, workOption)
	return option
}

func savedWorkOption(item PlanItem) (string, int64, bool) {
	if item.Activity != "work" || strings.TrimSpace(item.WorkOption) == "" || item.WorkSubEventType == nil {
		return "", 0, false
	}
	return strings.TrimSpace(item.WorkOption), *item.WorkSubEventType, true
}

// savedSchoolOption 返回学习项已选定的课程（名称 + 子事件类型），用于跳过重复拉取选项。
func savedSchoolOption(item PlanItem) (string, int64, bool) {
	if item.Activity != "school" || strings.TrimSpace(item.SchoolOption) == "" || item.SchoolSubEventType == nil {
		return "", 0, false
	}
	return strings.TrimSpace(item.SchoolOption), *item.SchoolSubEventType, true
}

// knownSchoolCourseTarget 已确认课程 sub_event_type → 主加成属性（高级学园 school_stage=3）。
// 定制版按 school_stage 分档，课程号随阶段变化；本表仅收录已通过真实帧确认的高级学园课程。
// 未收录的课程号（初级/中级等其他阶段）无法据此判定错配，按“信任已存”处理，
// 改由动态 reward 选择与升学 135071 重选兜底。
var knownSchoolCourseTarget = map[int64]string{
	6131001: "魅力", // 魅力穿搭课 魅力+6
	6131003: "力量", // 武术身法课 力量+6
	6131005: "智力", // 爪爪算法课 智力+6
	6131002: "智力", // 梦境编剧课 智力+14
	6131004: "力量", // 力量觉醒课 力量+14
	6131006: "魅力", // 舞台导演课 魅力+14
	// 高级学园 school_stage=4（6163xxx，45 分钟短课 / 135 分钟长课，reward 实测确认）
	6163001: "力量", // 领航员特训 力量+12
	6163002: "力量", // 宗师格斗特训 力量+30
	6163003: "魅力", // 巨星自我修养 魅力+12
	6163004: "智力", // 灵犀演说特训 智力+12
	6163005: "魅力", // 歌剧院首席带演 魅力+30
	6163006: "智力", // 策略模拟推演 智力+30
	// 6131007 星辉夏令营 / 6163007 云顶夏令营 为随机属性，不固定，不纳入（任意属性都可）。
}

// schoolOptionMatchesTarget 校验已保存课程是否属于所选学习属性；“随机”/未知属性不限制。
// 仅当课程号已确认为“另一属性”的课程时才判定错配；未知阶段课程号一律信任，避免误判。
func schoolOptionMatchesTarget(target string, subType int64) bool {
	target = strings.TrimSpace(target)
	if target == "" || target == "随机" {
		return true
	}
	courseTarget, known := knownSchoolCourseTarget[subType]
	if !known {
		return true
	}
	return courseTarget == target
}

// pickOptionDetails 从活动选项中挑选要执行的项目：
//   - selectedOption：工作/学习已选定的具体项目名（打工项目或课程，含固定时长档位），非空时按名匹配；
//   - target：学习属性（力量/智力/魅力），“随机”时不限属性；
//   - 冒险：选择第一个可做项目（附近走走，45 秒/次）。
func pickOptionDetails(data []byte, activity, target, selectedOption string) (string, int64, string) {
	sel := strings.TrimSpace(selectedOption)
	// optionMatches 校验可做选项是否符合“选定项目名 + 学习属性”。
	matches := func(name, reward string) bool {
		if (activity == "work" || activity == "school") && sel != "" && name != sel {
			return false
		}
		if activity == "school" && target != "随机" && !strings.Contains(reward, target) {
			return false
		}
		return true
	}
	type activityOption struct {
		Name              string `json:"name"`
		EventName         string `json:"event_name"`
		OptionName        string `json:"option_name"`
		CanDo             bool   `json:"can_do"`
		Reward            string `json:"reward"`
		SubEventType      int64  `json:"sub_event_type"`
		UnavailableReason string `json:"unavailable_reason"`
		Cost              string `json:"cost"`
	}
	var payload struct {
		Data struct {
			Response struct {
				Items   []activityOption `json:"items"`
				Options []activityOption `json:"options"`
			} `json:"response"`
		} `json:"data"`
		Options []activityOption `json:"options"`
	}
	if json.Unmarshal(data, &payload) != nil {
		return "", 0, ""
	}
	items := payload.Data.Response.Options
	if len(items) == 0 {
		items = payload.Data.Response.Items
	}
	if len(items) == 0 {
		items = payload.Options
	}
	var unavailableReason string
	for _, option := range items {
		name := fallbackText(strings.TrimSpace(option.OptionName), fallbackText(strings.TrimSpace(option.Name), strings.TrimSpace(option.EventName)))
		if name == "" || !matches(name, option.Reward) {
			continue
		}
		if option.CanDo {
			return name, option.SubEventType, ""
		}
		if reason := strings.TrimSpace(option.UnavailableReason); unavailableReason == "" && reason != "" {
			unavailableReason = name + "暂不可用：" + reason
			if activity == "adventure" && strings.TrimSpace(option.Cost) != "" {
				unavailableReason += "（" + strings.TrimSpace(option.Cost) + "）"
			}
		}
	}
	return "", 0, unavailableReason
}

// reselectSchoolOption 升学后重新查询当前学习阶段的课程，选一个可做的（排除刚失败的旧课程）。
func (s *Scheduler) reselectSchoolOption(ctx context.Context, selfID int64, petID string, item PlanItem, failedOption string) (string, int64, []byte, bool) {
	overviewData, overviewErr := s.client.GetPetActivityOverview(ctx, selfID, petID, "school")
	if overviewErr != nil {
		return "", 0, nil, false
	}
	var schoolStage int64
	if number, ok := findNumber(decodeObject(overviewData), "school_stage"); ok {
		schoolStage = int64(number)
	}
	optionsData, err := s.client.GetPetActivityOptions(ctx, selfID, petID, "school", 0, schoolStage)
	if err != nil {
		return "", 0, nil, false
	}
	option, sub, _ := pickOptionDetails(optionsData, "school", item.LearningTarget, "")
	if option == "" || option == failedOption {
		// 按目标选不到或又选到刚失败的课程：放宽为任意可做课程。
		option, sub, _ = pickOptionDetails(optionsData, "school", "随机", "")
		if option == "" || option == failedOption {
			return "", 0, nil, false
		}
	}
	return option, sub, optionsData, true
}

// parseWhitelist 解析指定好友名单（JSON 数组），去空白、去重，保持原顺序。
func parseWhitelist(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var items []string
	if json.Unmarshal([]byte(raw), &items) != nil {
		return nil
	}
	return normalizeWhitelist(items)
}

func normalizeWhitelist(items []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(items))
	for _, item := range items {
		qq := strings.TrimSpace(item)
		if qq == "" || seen[qq] {
			continue
		}
		seen[qq] = true
		out = append(out, qq)
	}
	return out
}

func LoadConfig(ctx context.Context, db configStore, bindingID int64) (Config, error) {
	defer taskgroups.MeasureResource(ctx, "db_phase")()
	var config Config
	var enabled int
	var orderJSON string
	var planJSON string
	var autoPokeEnabled int
	var autoFeedFriendEnabled int
	var autoHireEnabled int
	var autoPokeFriendEnabled int
	var whitelistJSON string
	var autoCoinBagSelfEnabled int
	var autoCoinBagFriendEnabled int
	var coinBagFriendInterval int64
	var coinBagWhitelistJSON string
	var autoBatheFriendEnabled int
	var bathFriendWhitelistJSON string
	var autoDailyShareEnabled int
	var autoDailyShareLastRunAt string
	var autoTouchFriendEnabled int
	var autoTouchFriendLastRunAt string
	var hireWhitelistJSON string
	err := db.QueryRowContext(ctx, `SELECT enabled, learning_target, activity_order, plan_json, school_count, work_count, adventure_count, school_remaining, work_remaining, adventure_remaining, school_executed, work_executed, adventure_executed, school_control_mode, work_control_mode, adventure_control_mode, school_duration_seconds, work_duration_seconds, adventure_duration_seconds, school_duration_executed, work_duration_executed, adventure_duration_executed, work_option, auto_feed_enabled, auto_feed_threshold, auto_feed_food, auto_bathe_enabled, auto_bathe_threshold, auto_bathe_item, encourage_probability, auto_poke_enabled, auto_poke_start_time, auto_poke_daily_limit, auto_poke_daily_count, auto_poke_interval_seconds, COALESCE(auto_poke_last_run_at, ''), auto_poke_last_friend_qq, auto_feed_friend_enabled, auto_feed_friend_daily_limit, auto_feed_friend_daily_count, auto_feed_friend_interval_seconds, COALESCE(auto_feed_friend_last_run_at, ''), COALESCE(auto_feed_friend_last_friend_qq, ''), COALESCE(auto_feed_friend_food_id, ''), auto_feed_friend_type, auto_feed_friend_threshold, last_reset_date, auto_hire_enabled, auto_poke_friend_enabled, COALESCE(auto_feed_friend_whitelist, '[]'), auto_coin_bag_self_enabled, auto_coin_bag_friend_enabled, auto_coin_bag_friend_interval_seconds, COALESCE(auto_coin_bag_friend_last_run_at, ''), COALESCE(auto_coin_bag_friend_whitelist, '[]'), COALESCE(auto_coin_bag_friend_recheck_seconds, 10800), COALESCE(auto_coin_bag_self_last_run_at, ''), auto_bathe_friend_enabled, auto_bathe_friend_daily_limit, auto_bathe_friend_daily_count, auto_bathe_friend_interval_seconds, COALESCE(auto_bathe_friend_last_run_at, ''), COALESCE(auto_bathe_friend_last_friend_qq, ''), COALESCE(auto_bathe_friend_item, ''), COALESCE(auto_bathe_friend_whitelist, '[]'), auto_bathe_friend_threshold, auto_daily_share_enabled, COALESCE(auto_daily_share_last_run_at, ''), auto_touch_friend_enabled, COALESCE(auto_touch_friend_last_run_at, ''), COALESCE(auto_hire_whitelist, '[]'),
		EXISTS (SELECT 1 FROM pet_daily_welfare w WHERE w.qq_binding_id=pet_auto_control_configs.qq_binding_id AND w.enabled=1),
		start_restricted_failures, start_retry_at_ns, start_guard_version, care_cooldown_seconds
		FROM pet_auto_control_configs WHERE qq_binding_id = ?`, bindingID).Scan(
		&enabled, &config.LearningTarget, &orderJSON, &planJSON,
		&config.SchoolCount, &config.WorkCount, &config.AdventureCount,
		&config.SchoolRemaining, &config.WorkRemaining, &config.AdventureRemain,
		&config.SchoolExecuted, &config.WorkExecuted, &config.AdventureExecuted,
		&config.SchoolControlMode, &config.WorkControlMode, &config.AdventureControlMode,
		&config.SchoolDuration, &config.WorkDuration, &config.AdventureDuration,
		&config.SchoolDurationUsed, &config.WorkDurationUsed, &config.AdventureDurationUsed,
		&config.WorkOption, &config.AutoFeedEnabled, &config.AutoFeedThreshold, &config.AutoFeedFood,
		&config.AutoBatheEnabled, &config.AutoBatheThreshold, &config.AutoBatheItem, &config.EncourageProbability,
		&autoPokeEnabled, &config.AutoPokeStartTime, &config.AutoPokeDailyLimit, &config.AutoPokeDailyCount,
		&config.AutoPokeInterval, &config.AutoPokeLastRunAt, &config.AutoPokeLastFriendQQ,
		&autoFeedFriendEnabled, &config.AutoFeedFriendDailyLimit, &config.AutoFeedFriendDailyCount,
		&config.AutoFeedFriendInterval, &config.AutoFeedFriendLastRunAt, &config.AutoFeedFriendLastFriendQQ,
		&config.AutoFeedFriendFoodID, &config.AutoFeedFriendType, &config.AutoFeedFriendThreshold,
		&config.LastResetDate, &autoHireEnabled, &autoPokeFriendEnabled, &whitelistJSON,
		&autoCoinBagSelfEnabled, &autoCoinBagFriendEnabled, &coinBagFriendInterval, &config.AutoCoinBagFriendLastRunAt, &coinBagWhitelistJSON, &config.AutoCoinBagFriendRecheck, &config.AutoCoinBagSelfLastRunAt,
		&autoBatheFriendEnabled, &config.AutoBatheFriendDailyLimit, &config.AutoBatheFriendDailyCount, &config.AutoBatheFriendInterval, &config.AutoBatheFriendLastRunAt, &config.AutoBatheFriendLastFriendQQ, &config.AutoBatheFriendItem, &bathFriendWhitelistJSON, &config.AutoBatheFriendThreshold, &autoDailyShareEnabled, &autoDailyShareLastRunAt,
		&autoTouchFriendEnabled, &autoTouchFriendLastRunAt, &hireWhitelistJSON, &config.welfareEnabled,
		&config.startGuard.failures, &config.startGuard.retryAtNS, &config.startGuard.version, &config.CareCooldownSeconds)
	if errors.Is(err, sql.ErrNoRows) {
		return Config{LearningTarget: "力量", ActivityOrder: []string{"school", "work", "adventure"}}, nil
	}
	if err != nil {
		return Config{}, err
	}
	config.Enabled = enabled == 1
	config.AutoPokeEnabled = autoPokeEnabled == 1
	config.AutoFeedFriendEnabled = autoFeedFriendEnabled == 1
	config.AutoHireEnabled = autoHireEnabled == 1
	config.AutoDailyShareEnabled = autoDailyShareEnabled == 1
	config.AutoDailyShareLastRunAt = autoDailyShareLastRunAt
	config.AutoTouchFriendEnabled = autoTouchFriendEnabled == 1
	config.AutoTouchFriendLastRunAt = autoTouchFriendLastRunAt
	config.AutoPokeFriendEnabled = autoPokeFriendEnabled == 1
	config.AutoFeedFriendWhitelist = parseWhitelist(whitelistJSON)
	config.AutoHireWhitelist = parseWhitelist(hireWhitelistJSON)
	config.AutoBatheFriendEnabled = autoBatheFriendEnabled == 1
	config.AutoBatheFriendWhitelist = parseWhitelist(bathFriendWhitelistJSON)
	config.AutoCoinBagSelfEnabled = autoCoinBagSelfEnabled == 1
	config.AutoCoinBagFriendEnabled = autoCoinBagFriendEnabled == 1
	// 全量检测间隔规范化：夹取到 10–180 分钟，旧的 60 秒等低值回退默认 30 分钟。
	config.AutoCoinBagFriendInterval = normalizeCoinBagIntervalSeconds(coinBagFriendInterval)
	config.AutoCoinBagFriendWhitelist = parseWhitelist(coinBagWhitelistJSON)
	// Deprecated: recheck 字段已废弃，仅保留 DB 兼容；统一写回默认值，不再参与逻辑。
	config.AutoCoinBagFriendRecheck = 10800
	// 自动踩一踩统一在北京时间 00:00 开始，不使用历史配置中的自定义时间。
	config.AutoPokeStartTime = "00:00"
	if err := json.Unmarshal([]byte(orderJSON), &config.ActivityOrder); err != nil {
		config.ActivityOrder = []string{"school", "work", "adventure"}
	}
	if strings.TrimSpace(planJSON) != "" && json.Unmarshal([]byte(planJSON), &config.Plan) != nil {
		return Config{}, errors.New("每日计划格式无效")
	}
	if len(config.Plan) == 0 {
		config.Plan = legacyPlan(config)
	} else {
		for index := range config.Plan {
			item := &config.Plan[index]
			if item.ControlMode == "" {
				item.ControlMode = "duration"
			}
			if item.ControlMode == "count" {
				item.Completed = item.Count > 0 && item.ExecutedCount >= item.Count
			} else {
				item.Completed = item.Hours > 0 && item.ExecutedSeconds >= item.Hours*3600
			}
		}
	}
	return config, nil
}

func legacyPlan(config Config) []PlanItem {
	items := make([]PlanItem, 0)
	for _, activity := range config.ActivityOrder {
		mode := map[string]string{"school": config.SchoolControlMode, "work": config.WorkControlMode, "adventure": config.AdventureControlMode}[activity]
		hours := map[string]int64{"school": config.SchoolDuration, "work": config.WorkDuration, "adventure": config.AdventureDuration}[activity] / 3600
		count := map[string]int64{"school": config.SchoolCount, "work": config.WorkCount, "adventure": config.AdventureCount}[activity]
		if mode == "duration" && hours > 0 {
			items = append(items, PlanItem{ID: fmt.Sprintf("legacy-%d", len(items)), Activity: activity, ControlMode: "duration", Hours: hours, LearningTarget: config.LearningTarget, WorkOption: config.WorkOption, ExecutedSeconds: durationUsed(config, activity)})
		} else if count > 0 {
			executed := map[string]int64{"school": config.SchoolExecuted, "work": config.WorkExecuted, "adventure": config.AdventureExecuted}[activity]
			items = append(items, PlanItem{ID: fmt.Sprintf("legacy-%d", len(items)), Activity: activity, ControlMode: "count", Count: count, LearningTarget: config.LearningTarget, WorkOption: config.WorkOption, ExecutedCount: executed, Completed: executed >= count})
		}
	}
	return items
}

func planItemDefinitionEqual(left, right PlanItem) bool {
	return left.Activity == right.Activity &&
		left.ControlMode == right.ControlMode &&
		left.Count == right.Count &&
		left.Hours == right.Hours &&
		left.LearningTarget == right.LearningTarget &&
		int64PointersEqual(left.WorkCareerType, right.WorkCareerType) &&
		left.WorkOption == right.WorkOption &&
		int64PointersEqual(left.WorkSubEventType, right.WorkSubEventType) &&
		left.SchoolOption == right.SchoolOption &&
		int64PointersEqual(left.SchoolSubEventType, right.SchoolSubEventType)
}

// planItemStructureEqual 只比较计划项的“结构”（活动类型、控制方式、课程/打工项目、学习目标等），
// 不比较目标量 Count/Hours。用于区分“仅调整目标次数/小时”（应保留进度）与“结构性变更”（应清零）。
func planItemStructureEqual(left, right PlanItem) bool {
	return left.Activity == right.Activity &&
		left.ControlMode == right.ControlMode &&
		left.LearningTarget == right.LearningTarget &&
		int64PointersEqual(left.WorkCareerType, right.WorkCareerType) &&
		left.WorkOption == right.WorkOption &&
		int64PointersEqual(left.WorkSubEventType, right.WorkSubEventType) &&
		left.SchoolOption == right.SchoolOption &&
		int64PointersEqual(left.SchoolSubEventType, right.SchoolSubEventType)
}

// mergePlanItem 把旧计划项 previous 的进度合并到新提交的 item 上：
//   - 定义完全一致：原样保留全部进度；
//   - 仅调整目标（次数/小时）：保留已执行进度，按新目标重新判定 Completed，避免改次数就清零；
//   - 结构性变更（活动类型/控制方式/课程/打工项目/学习目标等）：旧进度无法对应，清零。
func mergePlanItem(previous PlanItem, item *PlanItem) {
	switch {
	case planItemDefinitionEqual(previous, *item):
		item.ExecutedCount = previous.ExecutedCount
		item.ExecutedSeconds = previous.ExecutedSeconds
		item.Completed = previous.Completed
	case planItemStructureEqual(previous, *item):
		item.ExecutedCount = previous.ExecutedCount
		item.ExecutedSeconds = previous.ExecutedSeconds
		if item.ControlMode == "count" {
			item.Completed = item.Count > 0 && item.ExecutedCount >= item.Count
		} else {
			item.Completed = item.Hours > 0 && item.ExecutedSeconds >= item.Hours*3600
		}
	default:
		item.ExecutedCount = 0
		item.ExecutedSeconds = 0
		item.Completed = false
	}
}

func int64PointersEqual(left, right *int64) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

func validatePlanIDs(plan []PlanItem) error {
	seen := map[string]bool{}
	for _, item := range plan {
		key := planBaseID(item.ID)
		if key == "" || seen[key] {
			return errors.New("每日计划条目标识重复或为空")
		}
		seen[key] = true
	}
	return nil
}

func SaveConfig(ctx context.Context, db database.Store, bindingID int64, config Config) error {
	return saveConfig(ctx, db, bindingID, config, false)
}

// SaveConfigSettings is for clients that save switches separately.
func SaveConfigSettings(ctx context.Context, db database.Store, bindingID int64, config Config) error {
	return saveConfig(ctx, db, bindingID, config, true)
}

func saveConfig(ctx context.Context, db database.Store, bindingID int64, config Config, preserveSwitches bool) error {
	defer mokant.LockAutomationSwitch(bindingID)()
	if config.LearningTarget == "" {
		config.LearningTarget = "力量"
	}
	if len(config.Plan) == 0 {
		// 允许仅配置独立模块（喂食好友/福袋/自动喂食洗护等），不强制每日计划；
		// 空 plan 时不跑打工/学习/冒险，喂食好友/福袋/喂食洗护等独立 tick 照常运行。
		config.Plan = nil
	}
	if len(config.ActivityOrder) == 0 {
		config.ActivityOrder = []string{"school", "work", "adventure"}
	}
	// Read and write the plan on the same writer transaction. A newly
	// persisted plan ID and the corresponding unlock are committed together.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	existing, err := LoadConfig(ctx, tx, bindingID)
	if err != nil {
		return err
	}
	config.welfareEnabled = existing.welfareEnabled
	if preserveSwitches {
		for _, field := range switchFields {
			*field(&config) = *field(&existing)
		}
		config.AutoPokeFriendEnabled = existing.AutoPokeFriendEnabled
	}
	addedPlanItem := false
	existingItems := make(map[string]PlanItem, len(existing.Plan))
	for _, item := range existing.Plan {
		// 旧学习条目可省略属性，保存时与同一默认属性比较，避免改时间清零。
		if item.Activity == "school" && strings.TrimSpace(item.LearningTarget) == "" {
			item.LearningTarget = existing.LearningTarget
			if item.LearningTarget == "" {
				item.LearningTarget = "力量"
			}
		}
		existingItems[planBaseID(item.ID)] = item
	}
	for index := range config.Plan {
		item := &config.Plan[index]
		if item.ID == "" {
			item.ID = fmt.Sprintf("plan-%d", index+1)
		}
		if !validActivities[item.Activity] {
			return errors.New("每日计划条目不合法")
		}
		if item.ControlMode == "" {
			item.ControlMode = "duration"
		}
		if item.ControlMode != "count" && item.ControlMode != "duration" {
			return errors.New("每日计划控制方式不合法")
		}
		if item.ControlMode == "count" {
			if item.Count < 1 {
				return errors.New("每日计划次数须大于 0")
			}
			item.Hours = 0
		} else {
			if item.Hours < 1 || item.Hours > 24 {
				return errors.New("每日计划小时数须为 1 到 24")
			}
			item.Count = 0
		}
		if item.Activity != "work" {
			item.WorkHireMode, item.WorkHireFriendQQ = "", ""
		}
		switch item.Activity {
		case "work":
			if _, err := parseHirePolicy(item.WorkHireMode, item.WorkHireFriendQQ); err != nil {
				return err
			}
			if strings.TrimSpace(item.WorkOption) == "" {
				return errors.New("请选择具体打工项目")
			}
			if item.WorkSubEventType == nil {
				return errors.New("打工项目缺少子事件类型")
			}
			// 工作项不保留学习课程字段。
			item.SchoolOption = ""
			item.SchoolSubEventType = nil
		case "school":
			// 学习项清空工作字段。
			item.WorkCareerType = nil
			item.WorkOption = ""
			item.WorkSubEventType = nil
			if strings.TrimSpace(item.LearningTarget) == "" {
				item.LearningTarget = config.LearningTarget
			}
			// 课程可选：选了具体课程就要带 SubEventType；未选则按属性自动匹配课程。
			if strings.TrimSpace(item.SchoolOption) != "" && item.SchoolSubEventType == nil {
				return errors.New("学习课程缺少子事件类型")
			}
		default:
			// 冒险等其他项清空工作与学习课程字段。
			item.WorkCareerType = nil
			item.WorkOption = ""
			item.WorkSubEventType = nil
			item.SchoolOption = ""
			item.SchoolSubEventType = nil
		}
		if previous, ok := existingItems[planBaseID(item.ID)]; ok {
			mergePlanItem(previous, item)
		} else {
			addedPlanItem = true
			item.ExecutedCount = 0
			item.ExecutedSeconds = 0
			item.Completed = false
		}
	}
	if err := validatePlanIDs(config.Plan); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, activity := range config.ActivityOrder {
		if !validActivities[activity] || seen[activity] {
			return errors.New("活动顺序不合法")
		}
		seen[activity] = true
	}
	if config.SchoolControlMode == "" {
		config.SchoolControlMode = "count"
	}
	if config.WorkControlMode == "" {
		config.WorkControlMode = "count"
	}
	if config.AdventureControlMode == "" {
		config.AdventureControlMode = "count"
	}
	for _, mode := range []string{config.SchoolControlMode, config.WorkControlMode, config.AdventureControlMode} {
		if mode != "count" && mode != "duration" {
			return errors.New("活动控制方式不合法")
		}
	}
	if config.SchoolCount < 0 || config.WorkCount < 0 || config.AdventureCount < 0 || config.SchoolDuration < 0 || config.WorkDuration < 0 || config.AdventureDuration < 0 {
		return errors.New("活动目标不合法")
	}
	if config.WorkCount > 0 || config.WorkDuration > 0 {
		if strings.TrimSpace(config.WorkOption) == "" {
			return errors.New("请选择具体打工项目")
		}
	}
	// 喂食/洗护用品保留用户显式选择；仅在留空时回退默认饼干/香皂片，不再强制覆盖。
	config.AutoFeedFood = strings.TrimSpace(config.AutoFeedFood)
	if config.AutoFeedFood == "" {
		config.AutoFeedFood = "饼干"
	}
	config.AutoBatheItem = strings.TrimSpace(config.AutoBatheItem)
	if config.AutoBatheItem == "" {
		config.AutoBatheItem = "香皂片"
	}
	// 给好友清洁默认用品与本人洗护一致；空值回退香皂片。
	if strings.TrimSpace(config.AutoBatheFriendItem) == "" {
		config.AutoBatheFriendItem = "香皂片"
	}
	if config.AutoBatheFriendInterval < 0 || config.AutoBatheFriendDailyLimit < 0 {
		return errors.New("给好友清洁参数不合法")
	}
	if config.AutoFeedThreshold < 0 || config.AutoBatheThreshold < 0 || config.EncourageProbability < 0 || config.EncourageProbability > 100 {
		return errors.New("配置参数不合法")
	}
	if config.CareCooldownSeconds == 0 {
		config.CareCooldownSeconds = existing.CareCooldownSeconds
		if config.CareCooldownSeconds == 0 {
			config.CareCooldownSeconds = 60
		}
	}
	if config.CareCooldownSeconds < 5 || config.CareCooldownSeconds > 3600 {
		return errors.New("自动养护冷却须在 5～3600 秒之间")
	}
	if config.AutoFeedFriendThreshold < 0 || config.AutoFeedFriendThreshold > 100 ||
		config.AutoBatheFriendThreshold < 0 || config.AutoBatheFriendThreshold > 100 {
		return errors.New("好友喂食/洗护阈值须在 0~100 之间")
	}
	config.AutoPokeStartTime = "00:00"
	if config.AutoPokeInterval < 1 {
		return errors.New("自动踩一踩间隔须大于 0 秒")
	}
	order, _ := json.Marshal(config.ActivityOrder)
	plan, _ := json.Marshal(config.Plan)
	whitelist, _ := json.Marshal(normalizeWhitelist(config.AutoFeedFriendWhitelist))
	coinBagWhitelist, _ := json.Marshal(normalizeWhitelist(config.AutoCoinBagFriendWhitelist))
	batheFriendWhitelist, _ := json.Marshal(normalizeWhitelist(config.AutoBatheFriendWhitelist))
	hireWhitelist, _ := json.Marshal(normalizeWhitelist(config.AutoHireWhitelist))
	// 全量检测间隔规范化：夹取到 10–180 分钟，低值回退默认 30 分钟。
	config.AutoCoinBagFriendInterval = normalizeCoinBagIntervalSeconds(config.AutoCoinBagFriendInterval)
	// Deprecated: recheck 已废弃，保存时写回固定默认值，保持列兼容。
	config.AutoCoinBagFriendRecheck = 10800
	if existing.LastResetDate != "" {
		config.LastResetDate = existing.LastResetDate
	} else if config.LastResetDate == "" {
		config.LastResetDate = timeutil.Current().Format("2006-01-02")
	}
	now := timeutil.Now()
	_, err = tx.ExecContext(ctx, `INSERT INTO pet_auto_control_configs (
		qq_binding_id, enabled, learning_target, activity_order, plan_json,
		school_count, work_count, adventure_count, school_remaining, work_remaining,
		adventure_remaining, school_executed, work_executed, adventure_executed,
		school_control_mode, work_control_mode, adventure_control_mode,
		school_duration_seconds, work_duration_seconds, adventure_duration_seconds,
		school_duration_executed, work_duration_executed, adventure_duration_executed,
		work_option, auto_feed_enabled, auto_feed_threshold, auto_feed_food,
		auto_bathe_enabled, auto_bathe_threshold, auto_bathe_item,
		encourage_probability, auto_poke_enabled, auto_poke_start_time, auto_poke_daily_limit,
		auto_poke_daily_count, auto_poke_interval_seconds, auto_poke_last_run_at,
		auto_poke_last_friend_qq,
		auto_feed_friend_enabled, auto_feed_friend_daily_limit, auto_feed_friend_daily_count,
		auto_feed_friend_interval_seconds, auto_feed_friend_last_run_at,
		auto_feed_friend_last_friend_qq, auto_feed_friend_food_id, auto_feed_friend_type,
		auto_feed_friend_threshold,
		last_reset_date, created_at, updated_at
	) VALUES (
		?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
		?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
		?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
		?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
		?, ?, ?, ?, ?, ?, ?, ?, ?, ?
	)
	ON CONFLICT(qq_binding_id) DO UPDATE SET
		enabled=excluded.enabled, learning_target=excluded.learning_target,
		activity_order=excluded.activity_order, plan_json=excluded.plan_json,
		school_count=excluded.school_count, work_count=excluded.work_count,
		adventure_count=excluded.adventure_count,
		school_remaining=MAX(excluded.school_count-pet_auto_control_configs.school_executed,0),
		work_remaining=MAX(excluded.work_count-pet_auto_control_configs.work_executed,0),
		adventure_remaining=MAX(excluded.adventure_count-pet_auto_control_configs.adventure_executed,0),
		school_control_mode=excluded.school_control_mode,
		work_control_mode=excluded.work_control_mode,
		adventure_control_mode=excluded.adventure_control_mode,
		school_duration_seconds=excluded.school_duration_seconds,
		work_duration_seconds=excluded.work_duration_seconds,
		adventure_duration_seconds=excluded.adventure_duration_seconds,
		work_option=excluded.work_option, auto_feed_enabled=excluded.auto_feed_enabled,
		auto_feed_threshold=excluded.auto_feed_threshold, auto_feed_food=excluded.auto_feed_food,
		auto_bathe_enabled=excluded.auto_bathe_enabled,
		auto_bathe_threshold=excluded.auto_bathe_threshold, auto_bathe_item=excluded.auto_bathe_item,
		encourage_probability=excluded.encourage_probability,
		auto_poke_enabled=excluded.auto_poke_enabled,
		auto_poke_start_time=excluded.auto_poke_start_time,
		auto_poke_daily_limit=excluded.auto_poke_daily_limit,
		auto_poke_interval_seconds=excluded.auto_poke_interval_seconds,
		auto_feed_friend_enabled=excluded.auto_feed_friend_enabled,
		auto_feed_friend_daily_limit=excluded.auto_feed_friend_daily_limit,
		auto_feed_friend_interval_seconds=excluded.auto_feed_friend_interval_seconds,
		auto_feed_friend_food_id=excluded.auto_feed_friend_food_id,
		auto_feed_friend_type=excluded.auto_feed_friend_type,
		auto_feed_friend_threshold=excluded.auto_feed_friend_threshold,
		last_reset_date=excluded.last_reset_date, updated_at=excluded.updated_at`,
		bindingID, boolInt(config.Enabled), config.LearningTarget, string(order), string(plan),
		config.SchoolCount, config.WorkCount, config.AdventureCount,
		config.SchoolCount, config.WorkCount, config.AdventureCount,
		config.SchoolExecuted, config.WorkExecuted, config.AdventureExecuted,
		config.SchoolControlMode, config.WorkControlMode, config.AdventureControlMode,
		config.SchoolDuration, config.WorkDuration, config.AdventureDuration,
		config.SchoolDurationUsed, config.WorkDurationUsed, config.AdventureDurationUsed,
		strings.TrimSpace(config.WorkOption), boolInt(config.AutoFeedEnabled), config.AutoFeedThreshold,
		config.AutoFeedFood, boolInt(config.AutoBatheEnabled), config.AutoBatheThreshold,
		config.AutoBatheItem, config.EncourageProbability, boolInt(config.AutoPokeEnabled), config.AutoPokeStartTime,
		config.AutoPokeDailyLimit, existing.AutoPokeDailyCount, config.AutoPokeInterval,
		existing.AutoPokeLastRunAt, existing.AutoPokeLastFriendQQ,
		boolInt(config.AutoFeedFriendEnabled), config.AutoFeedFriendDailyLimit, existing.AutoFeedFriendDailyCount,
		config.AutoFeedFriendInterval, existing.AutoFeedFriendLastRunAt,
		existing.AutoFeedFriendLastFriendQQ, config.AutoFeedFriendFoodID, config.AutoFeedFriendType,
		config.AutoFeedFriendThreshold,
		config.LastResetDate, now, now)
	if err == nil && addedPlanItem && existing.startGuard.failures >= activityRestrictionLimit {
		err = unlockActivityStartGuard(ctx, tx, bindingID)
	}
	if err == nil {
		_, err = tx.ExecContext(ctx, `UPDATE pet_auto_control_configs SET care_cooldown_seconds=? WHERE qq_binding_id=?`, config.CareCooldownSeconds, bindingID)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err == nil {
		// 状态提示与实际对齐：总开关关闭但独立子功能仍运行时给出准确提示，不再只写“已关闭”造成假关闭。
		stateMessage := "自动控制已关闭"
		if config.Enabled {
			stateMessage = "自动控制已开启"
		} else if HasAnyIndependentFeature(config) {
			stateMessage = "自动控制已关闭，护理/福袋等仍运行"
		}
		if !config.Enabled && !HasAnyIndependentFeature(config) {
			// 停止调度不会取消游戏内活动，保留 story 供重新启用后结算。
			_, _ = db.ExecContext(ctx, `UPDATE pet_auto_control_states
				SET message = ?, last_action = 'stop', last_error = '', updated_at = ?
				WHERE qq_binding_id = ?`, stateMessage, now, bindingID)
		} else {
			_, _ = db.ExecContext(ctx, "INSERT INTO pet_auto_control_states (qq_binding_id, message, updated_at) VALUES (?, ?, ?) ON CONFLICT(qq_binding_id) DO UPDATE SET message = excluded.message, updated_at = excluded.updated_at", bindingID, stateMessage, now)
		}
		// 总开关发生变化时记录可追溯日志（替代缺失的配置审计）。
		if existing.Enabled != config.Enabled {
			if config.Enabled {
				insertLog(ctx, db, bindingID, "config", "", "", true, "总开关已开启", "")
			} else {
				insertLog(ctx, db, bindingID, "config", "", "", true, "总开关已关闭", "")
			}
		}
		// 保存雇佣好友 / 喂食指定名单 / 金币福袋 等新增配置。
		_, _ = db.ExecContext(ctx, `UPDATE pet_auto_control_configs SET
			auto_hire_enabled=?, auto_hire_whitelist=?, auto_poke_friend_enabled=?, auto_feed_friend_whitelist=?,
			auto_coin_bag_self_enabled=?, auto_coin_bag_friend_enabled=?,
			auto_coin_bag_friend_interval_seconds=?, auto_coin_bag_friend_whitelist=?,
			auto_coin_bag_friend_recheck_seconds=?,
			auto_bathe_friend_enabled=?, auto_bathe_friend_daily_limit=?,
			auto_bathe_friend_interval_seconds=?, auto_bathe_friend_item=?,
			auto_bathe_friend_whitelist=?,
			auto_bathe_friend_threshold=?,
			auto_daily_share_enabled=?,
			auto_touch_friend_enabled=?,
			updated_at=? WHERE qq_binding_id=?`,
			boolInt(config.AutoHireEnabled), string(hireWhitelist), boolInt(config.AutoPokeFriendEnabled), string(whitelist),
			boolInt(config.AutoCoinBagSelfEnabled), boolInt(config.AutoCoinBagFriendEnabled),
			config.AutoCoinBagFriendInterval, string(coinBagWhitelist),
			config.AutoCoinBagFriendRecheck,
			boolInt(config.AutoBatheFriendEnabled), config.AutoBatheFriendDailyLimit,
			config.AutoBatheFriendInterval, config.AutoBatheFriendItem,
			string(batheFriendWhitelist),
			config.AutoBatheFriendThreshold,
			boolInt(config.AutoDailyShareEnabled),
			boolInt(config.AutoTouchFriendEnabled),
			now, bindingID)
	}
	return err
}

// loadCoinBagTodayStats 统计北京时间今日 0 点起成功领取的金币福袋个数与收获金币总和（自己+好友）。
func loadCoinBagTodayStats(ctx context.Context, db database.Store, bindingID int64) (int64, int64) {
	today := timeutil.Current()
	todayStart := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, timeutil.Beijing).Format(time.RFC3339)
	rows, err := db.QueryContext(ctx, `SELECT details FROM pet_auto_control_logs
		WHERE qq_binding_id = ? AND action IN ('coin_bag_self','coin_bag_friend')
		AND success = 1 AND created_at >= ?`, bindingID, todayStart)
	if err != nil {
		return 0, 0
	}
	defer rows.Close()
	var count, coins int64
	for rows.Next() {
		var details string
		if err := rows.Scan(&details); err != nil {
			continue
		}
		count += coinBagCountFromDetail(details)
		coins += coinBagCoinsFromDetail(details)
	}
	return count, coins
}

// coinBagMySnatchEntries 从领取结果中解析本次操作账号（self_id）真正领到的记录。
// 接口返回的 snatch_infos 是该福袋池的「全部历史领取记录」，包含其他好友此前抢的小袋；
// 只有 uin 等于本次 self_id 的元素才是本次实际领取的。匹配不到时回退时间戳最新的一条
// （即本次调用刚产生的记录）。第二个返回值表示 JSON 是否解析成功。
func coinBagMySnatchEntries(details string) ([]coinBagSnatchEntry, bool) {
	if strings.TrimSpace(details) == "" {
		return nil, false
	}
	var parsed struct {
		Data struct {
			SelfID   int64 `json:"self_id"`
			Response struct {
				Detail struct {
					SnatchInfos []coinBagSnatchEntry `json:"snatch_infos"`
				} `json:"detail"`
			} `json:"response"`
		} `json:"data"`
	}
	if json.Unmarshal([]byte(details), &parsed) != nil {
		return nil, false
	}
	infos := parsed.Data.Response.Detail.SnatchInfos
	selfID := strconv.FormatInt(parsed.Data.SelfID, 10)
	var mine []coinBagSnatchEntry
	for _, x := range infos {
		if strings.TrimSpace(x.UIN) == selfID {
			mine = append(mine, x)
		}
	}
	if len(mine) == 0 && len(infos) > 0 {
		latest := infos[0]
		for _, x := range infos[1:] {
			if x.Timestamp > latest.Timestamp {
				latest = x
			}
		}
		mine = append(mine, latest)
	}
	return mine, true
}

// coinBagCoinsFromDetail 解析本次操作实际获得的金币：只累加 self_id 对应记录的 coins。
// 不能把整个 snatch_infos 的 coins 全部累加，否则会把其他好友领取的金币算进自己的收益。
func coinBagCoinsFromDetail(details string) int64 {
	mine, ok := coinBagMySnatchEntries(details)
	if !ok {
		return 0
	}
	var total int64
	for _, x := range mine {
		if n, e := strconv.ParseInt(strings.TrimSpace(x.Coins), 10, 64); e == nil {
			total += n
		}
	}
	return total
}

// coinBagCountFromDetail 返回本次操作实际领取的福袋个数：等于 self_id 对应记录数（通常为 1）。
// 一次 snatch 调用只领一个福袋，不能用整个 snatch_infos 数组长度——那是福袋池累计的全部领取者数。
// JSON 解析失败时按 1 兜底（成功日志至少领到 1 个）。
func coinBagCountFromDetail(details string) int64 {
	mine, ok := coinBagMySnatchEntries(details)
	if !ok {
		return 1
	}
	if n := len(mine); n > 0 {
		return int64(n)
	}
	return 1
}

func LoadState(ctx context.Context, db database.Store, bindingID int64) (State, error) {
	defer taskgroups.MeasureResource(ctx, "db_phase")()
	var state State
	var running int
	err := db.QueryRowContext(ctx, `SELECT running, current_activity, current_option, current_story_id,
		current_plan_item_id, current_duration_seconds, COALESCE(encourage_count, 0), message, last_action,
		last_error, COALESCE(last_run_at, ''), activity_started_at, settlement_pending, next_activity_start_ns
		FROM pet_auto_control_states WHERE qq_binding_id = ?`, bindingID).Scan(&running, &state.CurrentActivity,
		&state.CurrentOption, &state.CurrentStoryID, &state.CurrentPlanID, &state.CurrentDuration, &state.EncourageCount,
		&state.Message, &state.LastAction, &state.LastError, &state.LastRunAt, &state.ActivityStartedAt,
		&state.SettlementPending, &state.nextActivityStartNS)
	if errors.Is(err, sql.ErrNoRows) {
		state = State{Message: "未启动自动控制"}
	} else if err != nil {
		return state, err
	} else {
		state.Running = running == 1
	}
	// 今日福袋统计独立于运行状态：即使当前未启动，也展示当日已领取的个数与金币。
	state.CoinBagTodayCount, state.CoinBagTodayCoins = loadCoinBagTodayStats(ctx, db, bindingID)
	// 今日摸火花好友统计：成功触摸条数与金币增量，同样独立于运行状态。
	state.TouchFriendTodayCount, state.TouchFriendTodayCoins = loadTouchFriendTodayStats(ctx, db, bindingID)
	var total, sparks int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(has_spark),0) FROM pet_friend_library_entries WHERE qq_binding_id=?`, bindingID).Scan(&total, &sparks); err != nil {
		state.TouchFriendNotice = "摸一摸好友库读取失败：" + err.Error()
	} else if total == 0 {
		state.TouchFriendNotice = "暂无固定好友，请先刷新好友列表；仅执行已确认的火花好友"
	} else if sparks == 0 {
		state.TouchFriendNotice = "未执行：好友库没有已确认的火花好友，将从等级榜同步关系"
	}
	return state, nil
}

func LoadLogs(ctx context.Context, db database.Store, bindingID int64, limit int) ([]Log, error) {
	return loadLogs(ctx, db, bindingID, limit, 0, false)
}

// LoadExecutionLogs omits raw response bodies. Only switch keys are used for grouping.
func LoadExecutionLogs(ctx context.Context, db database.Store, bindingID int64, limit int, before int64) ([]Log, error) {
	return loadLogs(ctx, db, bindingID, limit, before, true)
}

func loadLogs(ctx context.Context, db database.Store, bindingID int64, limit int, before int64, summary bool) ([]Log, error) {
	details := "details"
	if summary {
		details = "CASE WHEN action = 'config' THEN details ELSE '' END"
	}
	query := "SELECT id, action, activity, option_name, success, message, " + details + ", created_at FROM pet_auto_control_logs WHERE qq_binding_id = ?"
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
	logs := make([]Log, 0)
	for rows.Next() {
		var item Log
		var success int
		if err := rows.Scan(&item.ID, &item.Action, &item.Activity, &item.OptionName, &success, &item.Message, &item.Details, &item.CreatedAt); err != nil {
			return nil, err
		}
		item.Success = success == 1
		logs = append(logs, item)
	}
	return logs, rows.Err()
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}
func mustInt64(value string) int64 { var result int64; _, _ = fmt.Sscan(value, &result); return result }
func resultMessage(err error, success string) string {
	if err != nil {
		return err.Error()
	}
	return success
}
