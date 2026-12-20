package mokant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"qq-pet/backend/internal/config"

	"github.com/gorilla/websocket"
)

type Status struct {
	RetryAt     string `json:"retry_at,omitempty"`
	State       string `json:"state"`
	Connected   bool   `json:"connected"`
	LastChecked string `json:"last_checked"`
	LastError   string `json:"last_error,omitempty"`
}

var ErrNotConnected = errors.New("萌卡框架尚未连接")

// ErrConnectionLost means the request was sent but its result is unknown.
// Unlike ErrNotConnected, this must not trigger a replay on another connection.
var ErrConnectionLost = errors.New("萌卡框架连接中断，操作结果未知，请先核对状态")

// HireTarget 描述打工时雇佣的好友宠物（qqpet_start_story 的 target）。
// PetID 为好友宠物的 base64 复合 ID，UIN 为好友 QQ 号；零值表示不雇佣。
type HireTarget struct {
	PetID string `json:"pet_id"`
	UIN   string `json:"uin"`
}

// Valid 判断雇佣目标是否有效（宠物 ID 与 QQ 均非空）。
func (t HireTarget) Valid() bool {
	return strings.TrimSpace(t.PetID) != "" && strings.TrimSpace(t.UIN) != ""
}

// 协议 ID（get_protocol_list 实测，定制版 Pad 9.3.75）：
// 0=Android Phone，1=Android Pad（用户指定默认），2=PC Linux。
// 定制版契约：
//   - 请求帧 {type:"action", id, action, params}；带 self_id 必带 protocol_id（允许 0），不再有 platform 字段。
//   - 宠物业务统一走 qqpet_* 系列，业务参数包在 params.request 里。
//   - 账号/登录类 API 参数平铺（self_id、protocol_id 等）。
const (
	ProtocolAndroidPhone = 0
	ProtocolAndroidPad   = 1
	ProtocolPCLinux      = 2
	DefaultProtocolID    = ProtocolAndroidPad
)

type API interface {
	ListBots(context.Context) (json.RawMessage, error)
	// BotStatusForQQ 返回账号在当前节点的实时状态（0=离线、1=在线、2=登录中；查询失败为 -1），
	// 供好友刷新等链路在“确认离线/登录中”时给出明确提示，而不是直接抛框架原始错误。
	BotStatusForQQ(context.Context, int64) (int, int64, error)
	GetBotInfo(context.Context, int64) (json.RawMessage, error)
	GetFriendList(context.Context, int64) (json.RawMessage, error)
	GetFriendPetProfile(context.Context, int64, string, string) (json.RawMessage, error)
	InspectFriendPet(context.Context, int64, string) (string, bool, bool, json.RawMessage, error)
	PokeFriendPet(context.Context, int64, string) (json.RawMessage, error)
	PokeFriendPetType(context.Context, int64, string, int64) (json.RawMessage, error)
	LikePet(context.Context, int64, map[string]any) (json.RawMessage, error)
	FeedFriendPet(context.Context, int64, string, string, string, int64) (json.RawMessage, error)
	GetPetProfile(context.Context, int64) (json.RawMessage, error)
	GetPetVitals(context.Context, int64, string) (json.RawMessage, error)
	GetPetAttributes(context.Context, int64, string) (json.RawMessage, error)
	GetPetFoodCatalog(context.Context, int64) (json.RawMessage, error)
	GetPetBathInventory(context.Context, int64) (json.RawMessage, error)
	GetPetBathCatalog(context.Context, int64) (json.RawMessage, error)
	GetPetPKPower(context.Context, int64, string) (json.RawMessage, error)
	StartPetPK(context.Context, int64, string, string, string) (json.RawMessage, error)
	GetPetPKStatus(context.Context, int64, string, string) (json.RawMessage, error)
	SettlePetPK(context.Context, int64, string, string) (json.RawMessage, error)
	GetPetFatigueStatus(context.Context, int64, string) (json.RawMessage, error)
	GetPetMedalGallery(context.Context, int64, string) (json.RawMessage, error)
	GetPetInteractionMessages(context.Context, int64, int64) (json.RawMessage, error)
	GetPetActivityOverview(context.Context, int64, string, string) (json.RawMessage, error)
	GetPetActivityOptions(context.Context, int64, string, string, int64, int64) (json.RawMessage, error)
	StartPetActivity(context.Context, int64, string, string, string, int64, HireTarget) (json.RawMessage, error)
	GetPetActivityStatus(context.Context, int64, string) (json.RawMessage, error)
	EncouragePet(context.Context, int64, string, string) (json.RawMessage, error)
	SettlePetActivity(context.Context, int64, string, string) (json.RawMessage, error)
	FeedPet(context.Context, int64, string, string) (json.RawMessage, error)
	BuyPetFood(context.Context, int64, int64) (json.RawMessage, error)
	BathePet(context.Context, int64, string, string, int64) (json.RawMessage, error)
	BuyPetBathItem(context.Context, int64, string, string, int64) (json.RawMessage, error)
	ListLoginNodes(context.Context) (json.RawMessage, error)
	AddAccount(context.Context, int64, string, int64, int64) (json.RawMessage, error)
	UpdateAccount(context.Context, int64, int64, int64, string, int64) (json.RawMessage, error)
	NTLoginAccount(context.Context, int64, int64) (json.RawMessage, error)
	OfflineAccount(context.Context, int64, int64) (json.RawMessage, error)
	CheckCache(context.Context, int64, int64) (json.RawMessage, error)
	CacheLogin(context.Context, int64, int64) (json.RawMessage, error)
	NTGetSecurityVerifyMethods(context.Context, int64, int64) (json.RawMessage, error)
	NTGetSecurityVerifyQR(context.Context, int64, int64) (json.RawMessage, error)
	NTQuerySecurityVerifyQR(context.Context, int64, int64, string) (json.RawMessage, error)
	NTGetSMS(context.Context, int64, int64, int, string) (json.RawMessage, error)
	NTCheckSMS(context.Context, int64, int64, int, string, string) (json.RawMessage, error)
	NTSubmitSlider(context.Context, int64, int64, string, string) (json.RawMessage, error)
	// NTRetrySecurityVerify：NT 选择“其他方式”并在 security_url 完成验证、点击“我已完成”后，
	// 在当前登录会话中继续登录（无需 offline、无需重新 ntlogin_login_account）。
	NTRetrySecurityVerify(context.Context, int64, int64) (json.RawMessage, error)
	RegisterCaptcha(context.Context, int64, int64, string) (json.RawMessage, error)
	CaptchaHeartbeat(context.Context, int64, string) (json.RawMessage, error)
	ListProtocols(context.Context) (json.RawMessage, error)
	// 金币福袋：福袋 ID 复用 GetPetNumericMetrics（msg_types:[14]）获取。
	GetCoinBagDetail(context.Context, int64, string, string, string, int64) (json.RawMessage, error)
	SnatchCoinBag(context.Context, int64, string, string) (json.RawMessage, error)
	// 火花好友与摸一摸好友宠物。
	ListRelationFriends(context.Context, int64) ([]RelationFriend, error)
	TouchFriendPet(context.Context, int64, string, string) (TouchFriendResult, error)
}

type actionResponse struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Status    string          `json:"status"`
	Retcode   int             `json:"retcode"`
	Message   string          `json:"message"`
	OK        *bool           `json:"ok"`
	Error     string          `json:"error"`
	ErrorCode int             `json:"error_code"`
	Data      json.RawMessage `json:"data"`
	Raw       json.RawMessage `json:"-"`
}

type Client struct {
	cfg          config.Config
	cfgMu        sync.RWMutex
	host         string
	port         int
	token        string
	log          *slog.Logger
	mu           sync.RWMutex
	status       Status
	stop         chan struct{}
	done         chan struct{}
	connMu       sync.RWMutex
	conn         *websocket.Conn
	connDone     chan struct{}
	writeMu      sync.Mutex
	pendingMu    sync.Mutex
	pending      map[string]chan actionResponse
	nextID       uint64
	operationMu  sync.Mutex
	lifecycleMu  sync.Mutex
	cancel       context.CancelFunc
	running      bool
	manager      *Manager
	eventMu      sync.RWMutex
	eventHandler func([]byte)

	// 共享的框架在线列表缓存：autocontrol（91 binding）与 autopk（46 binding）的高频巡检
	// 若各自调用 get_bot_list，会形成请求风暴、单连接排队数秒。后台单线程定期刷新，所有巡检只读缓存。
	botCacheMu      sync.RWMutex
	botStatusMap    map[int64]int
	botProtocolMap  map[int64]int64
	syncProtocols   func(context.Context, map[int64]int64)
	botLoginTimeMap map[int64]int64
	botCacheAt      time.Time
	botCacheStarted bool
	botCacheCancel  context.CancelFunc
	botCacheDone    chan struct{}

	// get_bot_list 原始响应的短 TTL 缓存与单飞合并（见 BotListCacheTTL）。
	// botListCall 非 nil 表示有一个真实请求在途，其余调用方等待并复用其结果。
	botListMu    sync.Mutex
	botListRaw   json.RawMessage
	botListAt    time.Time
	botListCall  chan struct{}
	petReadMu    sync.Mutex
	petReadCalls map[petReadKey]*petReadCall
	petReadEpoch map[int64]uint64
	petFlowMu    sync.Mutex
	petFlowGates map[int64]*petFlowGate

	// 单节点在途 action 收口：受控压测显示框架并发超过约 8 后请求会挂起直至超时（见 maxInFlightActions）。
	actionSem           chan struct{}
	backgroundActionSem chan struct{}
	coreActionSem       chan struct{}

	// 轻量元数据 action 独立在途通道：get_bot_list/get_protocol_list 等无 self_id
	// 的元数据在框架侧并发 32 仍 ~30ms 成功，不触发重型 per-bot 动作约 8 的并发悬崖；独立通道可避免
	// 被卡住的重型动作占满 actionSem 后，前台选项/列表仍排队转圈。
	metadataSem chan struct{}

	// 重型动作连接池：同一节点额外建立的 WS 连接（见 pool.go），每条各 8 个重型槽位，
	// 重型 per-bot 动作按在途负载分流，把单节点重型并发从 8 提升到 (1+heavyPoolSize)×8。
	heavyConns []*heavyConn
}

// maxInFlightActions 单个框架节点允许同时在途的 action 数量。受控压测表明：并发 8 时
// 全部成功、p50 约 50ms、吞吐约 150 req/s；并发 16 开始出现请求挂起，32 时全部 12s 超时。
// 框架侧并发处理能力存在硬上限，超出后请求被挂起直到超时，故在客户端用信号量收口。
const maxInFlightActions = 8

// maxInFlightMetadata 轻量元数据 action 的单节点在途上限。受控压测显示这类无 self_id 的调用框架侧
// 并发 32 仍 ~30ms 全部成功，不触发重型动作的并发悬崖；该值仅防止单连接 read pump 上帧无界堆积。
const maxInFlightMetadata = 16

// isMetadataAction 判定无 self_id 的轻量框架元数据/控制类 action：它们不触发框架 per-bot 并发悬崖，
// 走独立在途通道，避免被重型动作的挂起请求占满 actionSem 而阻塞前台选项/列表。
func isMetadataAction(action string) bool {
	switch action {
	case "get_bot_list", "get_protocol_list":
		return true
	}
	return false
}

func NewManagerClient(cfg config.Config, logger *slog.Logger, manager *Manager) *Client {
	return &Client{cfg: cfg, log: logger, manager: manager, status: Status{State: "未配置"}, stop: make(chan struct{}), done: make(chan struct{}), pending: make(map[string]chan actionResponse)}
}

func NewClient(cfg config.Config, logger *slog.Logger) *Client {
	return &Client{cfg: cfg, log: logger, status: Status{State: "未配置"}, stop: make(chan struct{}), done: make(chan struct{}), pending: make(map[string]chan actionResponse), actionSem: make(chan struct{}, maxInFlightActions), backgroundActionSem: make(chan struct{}, backgroundActionsPerConnection), coreActionSem: make(chan struct{}, coreActionsPerConnection), metadataSem: make(chan struct{}, maxInFlightMetadata)}
}

func (c *Client) Start(ctx context.Context) {
	c.operationMu.Lock()
	defer c.operationMu.Unlock()
	c.start(ctx)
}

func (c *Client) start(ctx context.Context) {
	c.lifecycleMu.Lock()
	if c.running {
		c.lifecycleMu.Unlock()
		return
	}
	ctx, c.cancel = context.WithCancel(ctx)
	c.stop = make(chan struct{})
	c.done = make(chan struct{})
	c.running = true
	c.lifecycleMu.Unlock()
	// 重型连接池与主连接共享生命周期，独立拨号/重连，仅在主连接配置就绪后启动。
	c.startHeavyPool(ctx)
	go c.run(ctx)
}

func (c *Client) Configure(host string, port int, token string) {
	c.cfgMu.Lock()
	c.host, c.port, c.token = host, port, token
	c.cfgMu.Unlock()
}

func (c *Client) setEventHandler(handler func([]byte)) {
	c.eventMu.Lock()
	c.eventHandler = handler
	c.eventMu.Unlock()
}

func (c *Client) handleEvent(raw []byte) {
	c.eventMu.RLock()
	handler := c.eventHandler
	c.eventMu.RUnlock()
	if handler != nil {
		handler(raw)
	}
}

func (c *Client) Stop() {
	c.operationMu.Lock()
	defer c.operationMu.Unlock()
	c.stopBotCache()
	c.lifecycleMu.Lock()
	if !c.running {
		c.lifecycleMu.Unlock()
		return
	}
	stop := c.stop
	done := c.done
	cancel := c.cancel
	c.lifecycleMu.Unlock()
	select {
	case <-stop:
	default:
		close(stop)
	}
	if cancel != nil {
		cancel()
	}
	<-done
	// 主连接已退出，关闭重型连接池（其 ctx 已随 cancel 取消，shutdown 等待读泵收尾）。
	c.stopHeavyPool()
	c.setStatus("连接断开", false, "")
}

func (c *Client) Connect(ctx context.Context) error {
	c.operationMu.Lock()
	defer c.operationMu.Unlock()
	c.start(ctx)
	c.StartBotCache(ctx)
	return nil
}

func (c *Client) Disconnect() { c.Stop() }

func (c *Client) Status() Status {
	if c.manager != nil {
		if target, err := c.manager.DefaultClient(context.Background()); err == nil {
			return target.Status()
		}
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.status
}

func (c *Client) Node(nodeID int64) (*Client, error) {
	if c.manager == nil {
		return c, nil
	}
	return c.manager.Client(nodeID)
}

const firstRetry = 2 * time.Second

func retryDelay(previous time.Duration, authenticated bool) time.Duration {
	if authenticated || previous == 0 {
		return firstRetry
	}
	return min(2*previous, 30*time.Second)
}

func (c *Client) run(ctx context.Context) {
	defer func() {
		c.lifecycleMu.Lock()
		c.running = false
		c.cancel = nil
		close(c.done)
		c.lifecycleMu.Unlock()
	}()
	c.cfgMu.RLock()
	token := c.token
	c.cfgMu.RUnlock()
	if token == "" {
		c.setStatus("未配置", false, "")
		return
	}
	select {
	case <-ctx.Done():
		c.setStatus("已停止", false, "")
		return
	case <-c.stop:
		c.setStatus("已停止", false, "")
		return
	default:
	}
	var backoff time.Duration
	for {
		c.setStatus("连接中", false, "")
		err := c.connect(ctx)
		if err == nil || ctx.Err() != nil {
			c.setStatus("已停止", false, "")
			return
		}
		backoff = retryDelay(backoff, c.Status().Connected)
		now := time.Now()
		c.mu.Lock()
		c.status = Status{State: "自动重连中", LastError: err.Error(), LastChecked: now.Format(time.RFC3339), RetryAt: now.Add(backoff).Format(time.RFC3339)}
		c.mu.Unlock()
		c.log.Warn("mokant connection lost, reconnecting", "error", err, "backoff_seconds", backoff.Seconds())
		select {
		case <-ctx.Done():
			c.setStatus("已停止", false, "")
			return
		case <-c.stop:
			c.setStatus("已停止", false, "")
			return
		case <-time.After(backoff):
		}

	}
}

func (c *Client) connect(ctx context.Context) error {
	c.cfgMu.RLock()
	cfg := c.cfg
	host, port, token := c.host, c.port, c.token
	c.cfgMu.RUnlock()
	u := url.URL{Scheme: "ws", Host: fmt.Sprintf("%s:%d", host, port), Path: "/"}
	dialer := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
		// 启用 TCP keepalive，检测框架静默挂起（半开连接），避免读循环永久阻塞。
		NetDialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			d := net.Dialer{Timeout: 10 * time.Second, KeepAlive: 15 * time.Second}
			nc, err := d.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			if tc, ok := nc.(*net.TCPConn); ok {
				_ = tc.SetKeepAlive(true)
				_ = tc.SetKeepAlivePeriod(15 * time.Second)
			}
			return nc, nil
		},
	}
	conn, _, err := dialer.DialContext(ctx, u.String(), nil)
	if err != nil {
		return err
	}
	defer conn.Close()
	stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClose()
	// 读大小安全阀：正常最大帧为 get_bot_list 全量列表（约 179KB），32MB 留出约 180 倍余量，
	// 仅用于拦截病态/异常声明长度的帧，防止 ReadMessage 无界分配拖垮进程；触发后走正常重连。
	conn.SetReadLimit(32 << 20)
	auth := map[string]any{"type": "auth", "token": token, "name": "QQ宠物", "version": cfg.Version, "author": "小七", "permissions": nodeEventPermissions(true)}
	c.log.Info("sending auth", "host", u.Host, "version", cfg.Version)
	c.writeMu.Lock()
	if err := conn.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
		c.writeMu.Unlock()
		return err
	}
	err = conn.WriteJSON(auth)
	c.writeMu.Unlock()
	if err != nil {
		c.log.Error("auth write failed", "error", err)
		return err
	}
	authStarted := time.Now()
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	var authReply struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}
	if err := conn.ReadJSON(&authReply); err != nil {
		c.log.Error("auth read failed", "error", err, "elapsed_ms", time.Since(authStarted).Milliseconds())
		return err
	}
	c.log.Info("auth reply", "type", authReply.Type, "message", authReply.Message)
	if authReply.Type != "auth_ok" {
		return fmt.Errorf("认证失败: %s", authReply.Message)
	}
	if err := conn.SetReadDeadline(time.Time{}); err != nil {
		return err
	}
	// 协议层心跳：每 30s 主动发 WebSocket Ping 控制帧，框架回 Pong；PongHandler 续期读 deadline，
	// 若 45s 内未收到 Pong（框架静默挂起/半开连接），读循环超时返回错误并触发重连。
	const pingInterval = 30 * time.Second
	const pongWait = 45 * time.Second
	_ = conn.SetReadDeadline(time.Now().Add(pongWait))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(pongWait))
	})
	// Only publish an authenticated connection. Each physical connection has
	// its own completion channel so reconnecting cannot strand old waiters.
	connDone := make(chan struct{})
	c.connMu.Lock()
	c.conn = conn
	c.connDone = connDone
	c.connMu.Unlock()
	c.setStatus("已连接", true, "")
	defer func() {
		c.connMu.Lock()
		if c.conn == conn {
			c.conn = nil
			c.connDone = nil
		}
		close(connDone)
		c.connMu.Unlock()
	}()
	ticker := time.NewTicker(pingInterval)
	defer ticker.Stop()
	readErr := make(chan error, 1)
	go func() {
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				readErr <- err
				return
			}
			var frame actionResponse
			if err := json.Unmarshal(raw, &frame); err != nil {
				continue
			}
			frame.Raw = json.RawMessage(raw)
			if frame.Type == "event" {
				c.handleEvent(raw)
				continue
			}
			if frame.ID != "" {
				c.pendingMu.Lock()
				waiter := c.pending[frame.ID]
				delete(c.pending, frame.ID)
				c.pendingMu.Unlock()
				if waiter != nil {
					waiter <- frame
				}
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-c.stop:
			return nil
		case err := <-readErr:
			return err
		case <-ticker.C:
			c.writeMu.Lock()
			err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second))
			c.writeMu.Unlock()
			if err != nil {
				return err
			}
		}
	}
}

// ActionError 表示框架 action 返回的业务错误，保留原始 code 与消息，
// 便于上层区分“正在处理中”等具体场景并回显真实原因，而不是笼统提示。
type ActionError struct {
	Code    int
	Message string
}

func (e *ActionError) Error() string {
	return fmt.Sprintf("萌卡框架 action 失败: code=%d %s", e.Code, e.Message)
}

func (c *Client) Action(ctx context.Context, action string, params map[string]any) (json.RawMessage, error) {
	ctx, cancel := actionContext(ctx)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.manager != nil {
		if selfID, ok := params["self_id"].(int64); ok {
			target, err := c.manager.ClientForQQ(ctx, selfID)
			if err != nil {
				return nil, ErrNotConnected
			}
			raw, aerr := target.Action(ctx, action, params)
			if aerr != nil && strings.Contains(aerr.Error(), "不属于本节点") {
				// 账号实际归属与系统映射不一致（框架侧漂移或面板人工调整）：
				// 跨其余节点重试同一动作，成功后自愈映射与数据库。
				return c.manager.retryAcrossNodes(ctx, selfID, action, params)
			}
			return raw, aerr
		}
		if action == "get_bot_list" {
			return c.manager.MergedBotList(ctx)
		}
		if target, err := c.manager.DefaultClient(ctx); err == nil {
			return target.Action(ctx, action, params)
		}
		return nil, ErrNotConnected
	}
	reply, err := c.action(ctx, action, params)
	if err != nil {
		return nil, err
	}
	if reply.OK != nil && !*reply.OK || reply.Status != "" && reply.Status != "ok" || reply.Retcode != 0 || reply.ErrorCode != 0 {
		message := reply.Message
		if message == "" {
			message = reply.Error
		}
		return nil, &ActionError{Code: max(reply.Retcode, reply.ErrorCode), Message: message}
	}
	return reply.Data, nil
}

func (c *Client) RawAction(ctx context.Context, action string, params map[string]any) (json.RawMessage, error) {
	ctx, cancel := actionContext(ctx)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.manager != nil {
		if selfID, ok := params["self_id"].(int64); ok {
			target, err := c.manager.ClientForQQ(ctx, selfID)
			if err != nil {
				return nil, ErrNotConnected
			}
			return target.RawAction(ctx, action, params)
		}
		if action == "get_bot_list" {
			return c.manager.MergedBotList(ctx)
		}
		if target, err := c.manager.DefaultClient(ctx); err == nil {
			return target.RawAction(ctx, action, params)
		}
		return nil, ErrNotConnected
	}
	reply, err := c.action(ctx, action, params)
	if err != nil {
		return nil, err
	}
	return reply.Raw, nil
}

func (c *Client) action(ctx context.Context, action string, params map[string]any) (actionResponse, error) {
	// 轻量元数据固定走主连接（独立 metadataSem），不参与重型连接池分流。
	if isMetadataAction(action) {
		return c.primaryAction(ctx, action, params)
	}
	// 重型 per-bot 动作：在主连接与池连接之间按在途负载选路，单连接始终 ≤8 槽。
	c.connMu.RLock()
	primaryReady := c.conn != nil
	c.connMu.RUnlock()
	primaryLoad := actionLaneLoad(ctx, c.actionSem, c.backgroundActionSem, c.coreActionSem)
	lane := c.pickHeavyLaneForContext(ctx)
	if lane != nil && (!primaryReady || actionLaneLoad(ctx, lane.sem, lane.backgroundSem, lane.coreSem) <= primaryLoad) {
		reply, err := lane.action(ctx, action, params)
		if err != ErrNotConnected {
			return reply, err
		}
		// 池连接在选路后恰好断开：回退主连接/重新选路。
	}
	if primaryReady {
		return c.primaryAction(ctx, action, params)
	}
	if lane != nil {
		return lane.action(ctx, action, params)
	}
	return actionResponse{}, ErrNotConnected
}

// primaryAction 在主 WS 连接上执行动作：元数据走 metadataSem，重型动作走 actionSem（均收口到 8/16）。
func (c *Client) primaryAction(ctx context.Context, action string, params map[string]any) (reply actionResponse, err error) {
	queued := time.Now()
	var admitted, slot, writing, written time.Time
	defer func() { c.reportActionTiming(ctx, action, -1, queued, admitted, slot, writing, written, err) }()
	if err := ctx.Err(); err != nil {
		return actionResponse{}, err
	}
	c.connMu.RLock()
	conn := c.conn
	connDone := c.connDone
	c.connMu.RUnlock()
	if conn == nil || connDone == nil {
		return actionResponse{}, ErrNotConnected
	}
	if !isMetadataAction(action) {
		release, admissionErr := taskAdmission(ctx, connDone, c.backgroundActionSem, c.coreActionSem)
		if admissionErr != nil {
			return actionResponse{}, admissionErr
		}
		defer release()
	}
	admitted = time.Now()
	// 单节点在途收口：框架并发超过约 8 会挂起请求直至超时。等待槽位期间若 ctx 已到期则直接返回。
	// 轻量元数据走独立通道，避免被卡住的重型动作占满 actionSem 后前台选项/列表仍排队转圈。
	sem := c.actionSem
	if isMetadataAction(action) {
		sem = c.metadataSem
	}
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-ctx.Done():
		return actionResponse{}, ctx.Err()
	case <-connDone:
		return actionResponse{}, ErrNotConnected
	}
	slot = time.Now()
	if err := actionReady(ctx, connDone); err != nil {
		return actionResponse{}, err
	}
	id := strconv.FormatUint(atomic.AddUint64(&c.nextID, 1), 10)
	waiter := make(chan actionResponse, 1)
	c.pendingMu.Lock()
	c.pending[id] = waiter
	c.pendingMu.Unlock()
	defer func() {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
	}()
	// 定制版契约：凡带 self_id 的 action 必须同时传 protocol_id（允许 0），且不再有 platform 字段。
	// 发送前统一注入：登录/账号类若已显式传 protocol_id 则保持原值；其余按 self_id 解析在线实例的协议
	// （平板优先），解析不到回退默认平板协议（DefaultProtocolID）。不带 self_id 的 action
	// （get_bot_list / get_protocol_list 等）不注入。
	if rawSelf, hasSelfID := params["self_id"]; hasSelfID {
		if _, hasProtocol := params["protocol_id"]; !hasProtocol {
			params["protocol_id"] = c.resolveProtocolID(ctx, selfIDToInt64(rawSelf))
		}
	}
	request := map[string]any{"type": "action", "id": id, "action": action, "params": params}
	c.writeMu.Lock()
	writing = time.Now()
	err = actionReady(ctx, connDone)
	var releaseSwitch func()
	if err == nil {
		releaseSwitch, err = checkActionGuard(ctx)
	}
	if err == nil {
		err = actionReady(ctx, connDone)
	}
	if err == nil {
		err = conn.SetWriteDeadline(actionWriteDeadline(ctx))
	}
	if err == nil {
		err = conn.WriteJSON(request)
	}
	if releaseSwitch != nil {
		releaseSwitch()
	}
	if err == nil {
		err = conn.SetWriteDeadline(time.Time{})
	}
	c.writeMu.Unlock()
	if err == nil {
		written = time.Now()
	}
	if err != nil {
		if errors.Is(err, ErrActionNotSent) {
			return actionResponse{}, err
		}
		c.log.Error("ws action write error", "action", action, "error", err)
		return actionResponse{}, err
	}
	select {
	case <-ctx.Done():
		c.log.Error("ws action timeout", "action", action, "id", id, "err", ctx.Err())
		return actionResponse{}, ctx.Err()
	case reply := <-waiter:
		return reply, nil
	case <-connDone:
		return actionResponse{}, ErrConnectionLost
	}
}

// BotListCacheTTL 全量 bot 列表（get_bot_list）响应的最短复用窗口。
// 该响应包含框架内全部账号（本环境约 500 个、单帧约 179KB），后台缓存刷新、HTTP 接口、
// autocontrol/autopk 等调用方此前各自发 action，实测 60 秒内同一份大列表被请求并回传 33 次，
// 是拖垮单连接 read pump 的主因。短 TTL 缓存 + 单飞合并把并发/高频调用收敛为少量真实请求；
// TTL 远小于后台刷新间隔（10s），缓存来源仍以真实响应为准。
const BotListCacheTTL = 5 * time.Second

func (c *Client) ListBots(ctx context.Context) (json.RawMessage, error) {
	for {
		c.botListMu.Lock()
		if c.botListRaw != nil && time.Since(c.botListAt) < BotListCacheTTL {
			raw := c.botListRaw
			c.botListMu.Unlock()
			return raw, nil
		}
		if c.botListCall != nil {
			// 已有请求在途：等待其完成并复用结果，避免并发重复请求同一全量列表。
			wait := c.botListCall
			c.botListMu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-wait:
			}
			continue
		}
		ch := make(chan struct{})
		c.botListCall = ch
		c.botListMu.Unlock()
		data, err := c.Action(ctx, "get_bot_list", map[string]any{})
		c.botListMu.Lock()
		if err == nil {
			c.botListRaw = data
			c.botListAt = time.Now()
		}
		close(ch)
		c.botListCall = nil
		c.botListMu.Unlock()
		return data, err
	}
}

// BotCacheRefreshInterval 在线列表缓存的后台刷新间隔。
const BotCacheRefreshInterval = 10 * time.Second

// BotCacheMaxStale 缓存超过该时长未成功刷新时视为不可信（框架持续故障）。
const BotCacheMaxStale = 40 * time.Second

// StartBotCache 启动后台在线列表刷新（幂等）。autocontrol / autopk 启动时调用，共享同一份缓存。
func (c *Client) StartBotCache(parent context.Context) {
	// manager 包装客户端不持有真实连接与缓存：在每个节点客户端上启动，各节点缓存各自账号。
	if c.manager != nil {
		c.manager.StartAllBotCaches(parent)
		return
	}
	c.botCacheMu.Lock()
	if c.botCacheStarted {
		c.botCacheMu.Unlock()
		return
	}
	c.botCacheStarted = true
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	c.botCacheCancel = cancel
	c.botCacheDone = done
	c.botCacheMu.Unlock()
	go func() {
		defer func() {
			c.botCacheMu.Lock()
			c.botCacheStarted = false
			c.botCacheCancel = nil
			close(done)
			c.botCacheMu.Unlock()
		}()
		c.runBotCacheRefresh(ctx)
	}()
}

func (c *Client) stopBotCache() {
	c.botCacheMu.Lock()
	cancel, done := c.botCacheCancel, c.botCacheDone
	c.botCacheMu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

func (c *Client) runBotCacheRefresh(parent context.Context) {
	c.refreshBotCache(parent)
	ticker := time.NewTicker(BotCacheRefreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-parent.Done():
			return
		case <-ticker.C:
			c.refreshBotCache(parent)
		}
	}
}

func (c *Client) refreshBotCache(parent context.Context) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	data, err := c.ListBots(ctx)
	if err != nil {
		return
	}
	var raw any
	if json.Unmarshal(data, &raw) != nil {
		return
	}
	if object, ok := raw.(map[string]any); ok {
		if value, exists := object["data"]; exists {
			raw = value
		} else if value, exists := object["bots"]; exists {
			raw = value
		}
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return
	}
	var bots []struct {
		SelfID    int64 `json:"self_id"`
		Status    int   `json:"status"`
		LoginTime int64 `json:"login_time"`
		Proto     struct {
			ID       *int64 `json:"id"`
			Platform string `json:"platform"`
			Type     string `json:"type"`
		} `json:"protocol"`
	}
	if json.Unmarshal(encoded, &bots) != nil || bots == nil {
		return
	}
	statusMap := make(map[int64]int, len(bots))
	protocolMap := make(map[int64]int64, len(bots))
	loginTimeMap := make(map[int64]int64, len(bots))
	online := make(map[int64]int64)
	protoRank := make(map[int64]int)
	for _, bot := range bots {
		previous, seen := statusMap[bot.SelfID]
		if !seen || bot.Status == 1 || previous != 1 && bot.Status == 2 {
			statusMap[bot.SelfID] = bot.Status
		}
		// 同一账号可能多实例在线，按协议优先级取最优（平板优先），与 resolveProtocolID 口径一致。
		if bot.Status == 1 {
			if bot.Proto.ID == nil {
				online[bot.SelfID] = -1
				continue
			}
			id := *bot.Proto.ID
			if prev, found := online[bot.SelfID]; found && prev != id {
				online[bot.SelfID] = -1
			} else {
				online[bot.SelfID] = id
			}
			r := protocolRank(bot.Proto.Platform, bot.Proto.Type, id)
			if cur, ok := protoRank[bot.SelfID]; !ok || r > cur {
				protoRank[bot.SelfID] = r
				protocolMap[bot.SelfID] = id
			}
			// QQ 在线时长取该账号最早的登录时间戳（多实例时登录时间可能略有差异，取最小值=在线最久）。
			if existing, ok := loginTimeMap[bot.SelfID]; !ok || bot.LoginTime < existing {
				loginTimeMap[bot.SelfID] = bot.LoginTime
			}
		}
	}
	c.botCacheMu.Lock()
	c.botStatusMap = statusMap
	c.botProtocolMap = protocolMap
	c.botLoginTimeMap = loginTimeMap
	c.botCacheAt = time.Now()
	c.botCacheMu.Unlock()
	if c.syncProtocols != nil && len(online) > 0 {
		c.syncProtocols(ctx, online)
	}
}

// CachedBotStatus 返回指定账号缓存的在线状态（0=离线、1=在线、2=登录中）。
// ok=false 表示缓存尚未就绪（启动初期）或超过 BotCacheMaxStale 未成功刷新，调用方应按"未知/临时故障"跳过，
// 绝不能据此判定离线或持久化关闭。
func (c *Client) CachedBotStatus(selfID int64) (status int, at time.Time, ok bool) {
	if c.manager != nil {
		// 按账号所属节点路由到对应节点的缓存。
		target, err := c.manager.ClientForQQ(context.Background(), selfID)
		if err != nil {
			return 0, time.Time{}, false
		}
		return target.CachedBotStatus(selfID)
	}
	c.botCacheMu.RLock()
	defer c.botCacheMu.RUnlock()
	if c.botStatusMap == nil || c.botCacheAt.IsZero() || time.Since(c.botCacheAt) > BotCacheMaxStale {
		return 0, c.botCacheAt, false
	}
	status, found := c.botStatusMap[selfID]
	return status, c.botCacheAt, found
}

// CachedBotLoginTime 返回指定在线账号缓存的登录时间戳（Unix 秒），用于计算"QQ 在线多久"。
// 仅在缓存可信且该账号当前在线时返回；ok=false 时调用方应按未知处理，不展示在线时长。
func (c *Client) CachedBotLoginTime(selfID int64) (loginTime int64, ok bool) {
	if c.manager != nil {
		target, err := c.manager.ClientForQQ(context.Background(), selfID)
		if err != nil {
			return 0, false
		}
		return target.CachedBotLoginTime(selfID)
	}
	c.botCacheMu.RLock()
	defer c.botCacheMu.RUnlock()
	if c.botLoginTimeMap == nil || c.botCacheAt.IsZero() || time.Since(c.botCacheAt) > BotCacheMaxStale {
		return 0, false
	}
	loginTime, found := c.botLoginTimeMap[selfID]
	return loginTime, found
}

// BotCacheReady 返回在线列表缓存当前是否可信（已成功刷新且未超过 BotCacheMaxStale）。
// false 表示启动初期或框架持续故障，调用方不得把未出现在列表中的账号判定为离线。
func (c *Client) BotCacheReady() bool {
	if c.manager != nil {
		// 任一节点缓存可信即视为就绪。
		return c.manager.AnyCacheReady()
	}
	c.botCacheMu.RLock()
	defer c.botCacheMu.RUnlock()
	return c.botStatusMap != nil && !c.botCacheAt.IsZero() && time.Since(c.botCacheAt) <= BotCacheMaxStale
}

// RefreshBindingNodes 显式刷新 QQ→节点 分配映射（绑定新增/变更后调用，立即生效）。
func (c *Client) RefreshBindingNodes(ctx context.Context) {
	if c.manager != nil {
		c.manager.RefreshBindingNodes(ctx)
	}
}

// Manager 返回内部多节点管理器；单节点模式（未挂管理器）时为 nil。
// 供需要在多个节点间重试/定位账号的处理器使用。
func (c *Client) Manager() *Manager { return c.manager }

// CachedProtocolID 返回指定在线账号缓存的最优 protocol_id。
// ok=false 表示缓存未就绪或该账号当前无在线实例（如登录前），调用方应回退 DefaultProtocolID，
// 不得为此再发起 get_bot_list。
func (c *Client) CachedProtocolID(selfID int64) (protocolID int64, at time.Time, ok bool) {
	if c.manager != nil {
		target, err := c.manager.ClientForQQ(context.Background(), selfID)
		if err != nil {
			return 0, time.Time{}, false
		}
		return target.CachedProtocolID(selfID)
	}
	c.botCacheMu.RLock()
	defer c.botCacheMu.RUnlock()
	if c.botCacheAt.IsZero() || time.Since(c.botCacheAt) > BotCacheMaxStale {
		return 0, c.botCacheAt, false
	}
	id, found := c.botProtocolMap[selfID]
	return id, c.botCacheAt, found
}

// BotStatusForQQ 返回指定账号在当前节点的实时状态（0=离线、1=在线、2=登录中）与协议 ID。
// 账号不在列表中时按离线（status=0）处理；查询失败返回 status=-1，调用方应按"未知"处理而非直接判失败。
func (c *Client) BotStatusForQQ(ctx context.Context, selfID int64) (status int, protocolID int64, err error) {
	// manager 包装客户端：按账号路由到其真实所在节点查询，避免跨节点合并列表
	// 在某节点超时/失败时静默丢号，把在线账号误判为离线（status=0）。
	if c.manager != nil {
		if target, terr := c.manager.ClientForQQ(ctx, selfID); terr == nil && target != nil {
			return target.BotStatusForQQ(ctx, selfID)
		}
		// 路由不到账号节点时退到合并列表，保持原行为兜底。
	}
	data, err := c.ListBots(ctx)
	if err != nil {
		return -1, 0, err
	}
	var arr []struct {
		SelfID int64 `json:"self_id"`
		Status int   `json:"status"`
		Proto  struct {
			ID int64 `json:"id"`
		} `json:"protocol"`
	}
	if err := json.Unmarshal(data, &arr); err != nil {
		return -1, 0, err
	}
	status = 0
	for _, b := range arr {
		if b.SelfID == selfID && b.Status > status {
			status = b.Status
			protocolID = b.Proto.ID
		}
	}
	return status, protocolID, nil
}

func (c *Client) ListLoginNodes(ctx context.Context) (json.RawMessage, error) {
	// 定制版框架已无"登录节点"概念，节点由服务端配置，插件固定连一个节点。
	// 返回空数组，不再发 get_node_list（该 action 在定制版已废弃）。
	return json.RawMessage(`[]`), nil
}

func (c *Client) GetBotInfo(ctx context.Context, selfID int64) (json.RawMessage, error) {
	return c.Action(ctx, "get_bot_info", map[string]any{"self_id": selfID})
}

func (c *Client) GetFriendList(ctx context.Context, selfID int64) (json.RawMessage, error) {
	ctx = WithActionTimeout(ctx, 90*time.Second)
	return c.Action(ctx, "get_friend_list", map[string]any{"self_id": selfID})
}

// friendCodePattern 匹配 QQ 宠物业务错误码（errorCode=NNN / error_code=NNN / code=NNN）。
var friendCodePattern = regexp.MustCompile(`(?i)\b(?:error[_-]?code|code)\s*[=:]\s*["']?([0-9]+)`)

// ParseFriendPetFrame 解析 qqpet_get_other_user_pet 的完整返回帧，判定好友是否有宠物并提取宠物 ID。
// 定制版约定（实测）：
//   - 有宠物：ok=true 且 data.response.pet.field_101 为 base64 复合宠物 ID（pet.profile.field_8 同值）；
//   - 无宠物：ok=false 且 error 含 code=1000100（"用户没有宠物"）；
//   - code=1000120 为旧版"有宠物"码，保留兼容；
//   - 其余网络/协议错误返回 recognized=false，调用方应跳过、不得误判为无宠物。
func ParseFriendPetFrame(raw []byte) (petID string, hasPet, recognized bool) {
	if current := PetOperationResponse(raw, "friend.profile"); current != nil {
		var profile struct {
			PetID string `json:"pet_id"`
		}
		if json.Unmarshal(current, &profile) == nil && strings.TrimSpace(profile.PetID) != "" {
			return strings.TrimSpace(profile.PetID), true, true
		}
		return "", false, false
	}
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return "", false, false
	}
	switch friendErrorCode(value) {
	case "1000100":
		return "", false, true
	case "1000120":
		return "", true, true
	}
	if id := findFriendPetID(value); id != "" {
		return id, true, true
	}
	return "", false, false
}

// InspectFriendPet 查询单个好友的宠物状态并解析出 pet_id，供自动喂食/提醒好友关心宠物按需补全。
// 无宠物（ok=false, code=1000100）时返回 hasPet=false、recognized=true、err=nil；
// 网络/协议错误时 recognized=false 且 err 非空，调用方应保留原状、下轮重试。
func (c *Client) InspectFriendPet(ctx context.Context, selfID int64, friendUIN string) (petID string, hasPet, recognized bool, raw json.RawMessage, err error) {
	frame, petErr := c.GetFriendPetProfile(ctx, selfID, friendUIN, "")
	if petErr != nil {
		switch friendErrorCodeFromText(petErr.Error()) {
		case "1000100":
			return "", false, true, nil, nil
		case "1000120":
			return "", true, true, nil, nil
		default:
			return "", false, false, nil, petErr
		}
	}
	pid, has, rec := ParseFriendPetFrame(frame)
	return pid, has, rec, frame, nil
}

// findFriendPetID 递归查找好友宠物的 base64 复合 ID：优先 pet.field_101，回退 pet.profile.field_8。
func findFriendPetID(value any) string {
	asID := func(v any) (string, bool) {
		s, ok := v.(string)
		s = strings.TrimSpace(s)
		return s, ok && s != ""
	}
	switch v := value.(type) {
	case map[string]any:
		if pet, ok := v["pet"].(map[string]any); ok {
			if id, ok := asID(pet["field_101"]); ok {
				return id
			}
			if prof, ok := pet["profile"].(map[string]any); ok {
				if id, ok := asID(prof["field_8"]); ok {
					return id
				}
			}
		}
		if prof, ok := v["profile"].(map[string]any); ok {
			if id, ok := asID(prof["field_8"]); ok {
				return id
			}
		}
		for _, child := range v {
			if id := findFriendPetID(child); id != "" {
				return id
			}
		}
	case []any:
		for _, child := range v {
			if id := findFriendPetID(child); id != "" {
				return id
			}
		}
	}
	return ""
}

// friendErrorCode 递归在帧的 error/message 文本里查找 QQ 宠物业务错误码。
func friendErrorCode(value any) string {
	switch v := value.(type) {
	case map[string]any:
		errText := fmt.Sprint(v["error"]) + " " + fmt.Sprint(v["message"])
		if m := friendCodePattern.FindStringSubmatch(errText); len(m) == 2 {
			return m[1]
		}
		for _, child := range v {
			if code := friendErrorCode(child); code != "" {
				return code
			}
		}
	case []any:
		for _, child := range v {
			if code := friendErrorCode(child); code != "" {
				return code
			}
		}
	}
	return ""
}

// friendErrorCodeFromText 从错误文本中提取 QQ 宠物业务错误码。
func friendErrorCodeFromText(text string) string {
	if m := friendCodePattern.FindStringSubmatch(text); len(m) == 2 {
		return m[1]
	}
	return ""
}
func (c *Client) PokeFriendPet(ctx context.Context, selfID int64, friendUIN string) (json.RawMessage, error) {
	return c.writePetOperation(ctx, selfID, "friend.poke", map[string]any{"friend_id": friendUIN})
}

// PokeFriendPetType 按指定提醒类型提醒好友关心宠物（action qqpet_poke_friend_pet，官方正名为“提醒好友关心宠物”）。
// 实测（2026-10-24）：该动作仅在 QQ 宠物内推送一条“关心宠物”提醒，不会在聊天窗口触发戳一戳/拍一拍/抖动。
// patType 为提醒类型（文档示例 1）；要完全不提醒，不调用本接口即可。
func (c *Client) PokeFriendPetType(ctx context.Context, selfID int64, friendUIN string, patType int64) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_poke_friend_pet", selfID, map[string]any{"friend_uin": friendUIN, "pat_type": patType})
}

// —— 金币福袋 ——
// 福袋来源 source：1=自己主页，2=好友主页，3=消息入口。
// otherPetID 为福袋所属宠物 ID：查自己福袋时与 myPetID 相同，查好友福袋时填好友宠物 ID。
func (c *Client) GetCoinBagDetail(ctx context.Context, selfID int64, myPetID, otherPetID, coinbagID string, source int64) (json.RawMessage, error) {
	req := map[string]any{
		"pet_id":       myPetID,
		"other_pet_id": otherPetID,
		"coinbag_id":   coinbagID,
		"source":       source,
	}
	return c.PetAction(ctx, "qqpet_get_coin_bag_detail", selfID, req)
}

// SnatchCoinBag 领取福袋金币；自己福袋与好友福袋同一接口，myPetID 始终填当前账号自己的宠物 ID。
func (c *Client) SnatchCoinBag(ctx context.Context, selfID int64, myPetID, coinbagID string) (json.RawMessage, error) {
	return c.snatchCoinBagPacket(ctx, selfID, myPetID, coinbagID)
}

func (c *Client) FeedFriendPet(ctx context.Context, selfID int64, friendUIN, petID, foodID string, feedType int64) (json.RawMessage, error) {
	request := map[string]any{"friend_id": friendUIN, "pet_id": petID}
	if foodID = strings.TrimSpace(foodID); foodID != "" {
		request["food_id"] = foodID
	} else if feedType > 0 {
		request["feed_type"] = feedType
	}
	return c.writePetOperation(ctx, selfID, "friend.feed", request)
}
func (c *Client) GetPetProfile(ctx context.Context, selfID int64) (json.RawMessage, error) {
	return c.readPetOperation(ctx, selfID, "profile", map[string]any{})
}
func (c *Client) GetPetVitals(ctx context.Context, selfID int64, petID string) (json.RawMessage, error) {
	return c.readPetOperation(ctx, selfID, "vitals", map[string]any{"pet_id": petID})
}
func (c *Client) GetPetAttributes(ctx context.Context, selfID int64, petID string) (json.RawMessage, error) {
	return c.readPetOperation(ctx, selfID, "attributes", map[string]any{"pet_id": petID})
}
func (c *Client) GetPetFoodCatalog(ctx context.Context, selfID int64) (json.RawMessage, error) {
	return c.readPetOperation(ctx, selfID, "food.catalog", map[string]any{})
}
func (c *Client) GetPetBathInventory(ctx context.Context, selfID int64) (json.RawMessage, error) {
	return c.readPetOperation(ctx, selfID, "bath.inventory", map[string]any{})
}
func (c *Client) GetPetBathCatalog(ctx context.Context, selfID int64) (json.RawMessage, error) {
	return c.readPetOperation(ctx, selfID, "bath.catalog", map[string]any{})
}
func (c *Client) GetPetPKPower(ctx context.Context, selfID int64, petID string) (json.RawMessage, error) {
	return c.readPetOperation(ctx, selfID, "pk.power", map[string]any{"pet_id": petID})
}
func (c *Client) StartPetPK(ctx context.Context, selfID int64, petID, friendUIN, friendPetID string) (json.RawMessage, error) {
	return c.writePetOperation(ctx, selfID, "pk.start", map[string]any{"pet_id": petID, "friend_id": friendUIN, "friend_pet_id": friendPetID})
}
func (c *Client) GetPetPKStatus(ctx context.Context, selfID int64, petID, storyID string) (json.RawMessage, error) {
	return c.readPetOperation(ctx, selfID, "pk.status", map[string]any{"pet_id": petID, "story_id": storyID})
}
func (c *Client) SettlePetPK(ctx context.Context, selfID int64, petID, storyID string) (json.RawMessage, error) {
	return c.settleNativePK(ctx, selfID, petID, storyID)
}
func (c *Client) GetPetFatigueStatus(ctx context.Context, selfID int64, petID string) (json.RawMessage, error) {
	return c.readPetOperation(ctx, selfID, "fatigue", map[string]any{"pet_id": petID})
}
func (c *Client) GetPetMedalGallery(ctx context.Context, selfID int64, petID string) (json.RawMessage, error) {
	return c.readPetOperation(ctx, selfID, "medals", map[string]any{"pet_id": petID})
}
func (c *Client) GetPetInteractionMessages(ctx context.Context, selfID int64, limit int64) (json.RawMessage, error) {
	request := map[string]any{}
	if limit >= 0 {
		request["limit"] = limit
	}
	return c.readPetOperation(ctx, selfID, "interactions", request)
}
func (c *Client) GetPetActivityOverview(ctx context.Context, selfID int64, petID, activity string) (json.RawMessage, error) {
	if activity == "study" {
		activity = "school"
	}
	return c.readPetOperation(ctx, selfID, "activity.overview", map[string]any{"pet_id": petID, "activity": activity})
}
func (c *Client) GetPetActivityOptions(ctx context.Context, selfID int64, petID, activity string, careerType, schoolStage int64) (json.RawMessage, error) {
	if activity == "study" {
		activity = "school"
	}
	request := map[string]any{"pet_id": petID, "activity": activity}
	if activity == "school" && schoolStage > 0 && schoolStage <= 4 {
		request["stage"] = schoolStage
	}
	if activity == "work" && careerType > 0 {
		request["career_type"] = careerType
	}
	return c.readPetOperation(ctx, selfID, "activity.options", request)
}
func (c *Client) StartPetActivity(ctx context.Context, selfID int64, petID, activity, optionName string, subEventType int64, hire HireTarget) (json.RawMessage, error) {
	if activity == "study" {
		activity = "school"
	}
	if activity != "school" && activity != "work" && activity != "adventure" {
		return nil, fmt.Errorf("不支持的宠物活动：%s", activity)
	}
	if activity == "work" && hire.Valid() {
		return c.startHiredWork(ctx, selfID, petID, optionName, subEventType, hire)
	}
	request := map[string]any{"pet_id": petID, "activity": activity, "option_name": optionName, "sub_event_type": subEventType}
	if activity != "school" && hire.Valid() {
		request["friend_id"], request["friend_pet_id"] = hire.UIN, hire.PetID
	}
	return c.writePetOperation(ctx, selfID, "activity.start", request)
}
func (c *Client) GetPetActivityStatus(ctx context.Context, selfID int64, petID string) (json.RawMessage, error) {
	return c.readPetOperation(ctx, selfID, "activity.status", map[string]any{"pet_id": petID})
}

// EncouragePet 鼓励正在学习/打工的宠物（qqpet_encourage_pet）：传入发起本次活动时的
// pet_id 与本次活动返回的 story_id（原样传递），学习与打工参数相同，无需 type/event_type。
// 返回 response{credit, toast_words[], toast}。
func (c *Client) EncouragePet(ctx context.Context, selfID int64, petID, storyID string) (json.RawMessage, error) {
	return c.writePetOperation(ctx, selfID, "activity.encourage", map[string]any{"pet_id": petID, "story_id": storyID})
}

// SettlePetActivity 结算当前已完成的宠物活动。
func (c *Client) SettlePetActivity(ctx context.Context, selfID int64, petID, storyID string) (json.RawMessage, error) {
	request := map[string]any{"pet_id": petID, "story_id": storyID}
	return c.writePetOperation(ctx, selfID, "activity.settle", request)
}

// RecallPet 提前召回正在打工/学习/冒险的宠物（qqpet_do_after_story_info，field_4=3）：
// 与到期结算（field_4=0）区分，未归零前召回；被雇佣打工中召回只结束自己这一方，雇主宠物继续。
// 召回不可撤销，按已工作时长结算金币与雇佣加成。
func (c *Client) RecallPet(ctx context.Context, selfID int64, petID, storyID string) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_do_after_story_info", selfID, map[string]any{
		"story_id": storyID, "field_2": 6000, "field_4": 3, "pet_id": petID, "outdoor_version": 2,
	})
}
func (c *Client) FeedPet(ctx context.Context, selfID int64, petID, foodID string) (json.RawMessage, error) {
	request := map[string]any{"pet_id": petID}
	if foodID != "" {
		request["food_id"] = foodID
	}
	return c.writePetOperation(ctx, selfID, "food.feed", request)
}
func (c *Client) BuyPetFood(ctx context.Context, selfID, count int64) (json.RawMessage, error) {
	return c.writePetOperation(ctx, selfID, "food.buy", map[string]any{"count": count})
}
func (c *Client) BathePet(ctx context.Context, selfID int64, petID, itemID string, count int64) (json.RawMessage, error) {
	return c.writePetOperation(ctx, selfID, "bath.use", map[string]any{"pet_id": petID, "item_id": itemID, "count": count})
}

// BatheFriendPet 给好友宠物洗护：与本人洗护同为 qqpet_use_bath_item，按官方文档额外填写
// pet_uin（好友主人 QQ 号）与好友宠物 ID；仅支持 android 账号。
func (c *Client) BatheFriendPet(ctx context.Context, selfID int64, friendUIN, friendPetID, itemID string, useNum int64) (json.RawMessage, error) {
	if useNum <= 0 {
		useNum = 1
	}
	return c.writePetOperation(ctx, selfID, "friend.bathe", map[string]any{"pet_id": friendPetID, "item_id": itemID, "count": useNum, "friend_id": friendUIN})
}
func (c *Client) BuyPetBathItem(ctx context.Context, selfID int64, petID, itemID string, count int64) (json.RawMessage, error) {
	if count <= 0 {
		count = 1
	}
	return c.writePetOperation(ctx, selfID, "bath.buy", map[string]any{"pet_id": petID, "item_id": itemID, "count": count})
}

// AddAccount 向节点添加账号，由萌卡生成设备配置。ntMode 为 1（NT）或 0（Android WT）。
func (c *Client) AddAccount(ctx context.Context, selfID int64, password string, protocolID, ntMode int64) (json.RawMessage, error) {
	ctx = WithActionTimeout(ctx, 90*time.Second)
	return c.Action(ctx, "add_account", map[string]any{
		"self_id": selfID, "protocol_id": protocolID, "password": password,
		"nt": ntMode,
	})
}

// UpdateAccount 更新账号配置。ntMode：1=NT，0=WT；省略 nt 时框架保留原模式，这里按读取到的模式显式传入。
func (c *Client) UpdateAccount(ctx context.Context, selfID int64, oldProtocolID, newProtocolID int64, password string, ntMode int64) (json.RawMessage, error) {
	return c.Action(ctx, "update_account", map[string]any{
		"self_id": selfID, "protocol_id": oldProtocolID, "password": password,
		"new_protocol_id": newProtocolID, "nt": ntMode,
	})
}

// NTLoginAccount 对 NT 模式（nt=1）账号发起密码登录。
func (c *Client) NTLoginAccount(ctx context.Context, selfID int64, protocolID int64) (json.RawMessage, error) {
	return c.Action(ctx, "ntlogin_login_account", map[string]any{"self_id": selfID, "protocol_id": protocolID})
}

func (c *Client) OfflineAccount(ctx context.Context, selfID int64, protocolID int64) (json.RawMessage, error) {
	return c.Action(ctx, "offline_account", map[string]any{"self_id": selfID, "protocol_id": protocolID})
}

func (c *Client) DeleteAccount(ctx context.Context, selfID int64, protocolID int64) (json.RawMessage, error) {
	return c.Action(ctx, "delete_account", map[string]any{"self_id": selfID, "protocol_id": protocolID})
}

func (c *Client) CheckCache(ctx context.Context, selfID int64, protocolID int64) (json.RawMessage, error) {
	return c.Action(ctx, "check_cache", map[string]any{"self_id": selfID, "protocol_id": protocolID})
}

func (c *Client) CacheLogin(ctx context.Context, selfID int64, protocolID int64) (json.RawMessage, error) {
	return c.Action(ctx, "cache_login", map[string]any{"self_id": selfID, "protocol_id": protocolID})
}

// NTGetSecurityVerifyMethods 获取 NT 账号可用的安全验证方式（短信/扫码等）。
func (c *Client) NTGetSecurityVerifyMethods(ctx context.Context, selfID, protocolID int64) (json.RawMessage, error) {
	return c.Action(ctx, "ntlogin_get_security_verify_methods", map[string]any{"self_id": selfID, "protocol_id": protocolID})
}

// NTGetSecurityVerifyQR 获取 NT 安全验证的扫码二维码，返回 qr_url 与 guarantee_token。
func (c *Client) NTGetSecurityVerifyQR(ctx context.Context, selfID, protocolID int64) (json.RawMessage, error) {
	return c.Action(ctx, "ntlogin_get_security_verify_qr", map[string]any{"self_id": selfID, "protocol_id": protocolID})
}

// NTQuerySecurityVerifyQR 用 guarantee_token 轮询 NT 安全扫码结果。
func (c *Client) NTQuerySecurityVerifyQR(ctx context.Context, selfID, protocolID int64, guaranteeToken string) (json.RawMessage, error) {
	return c.Action(ctx, "ntlogin_query_security_verify_qr", map[string]any{"self_id": selfID, "protocol_id": protocolID, "guarantee_token": guaranteeToken})
}

// NTGetSMS 为 NT 账号下发安全验证短信。verifyType 仅允许 3 或 4，由 methods.verify_list 决定；
// sign 取自 NTGetSecurityVerifyMethods 返回的 methods.sms_phone.sign。
func (c *Client) NTGetSMS(ctx context.Context, selfID, protocolID int64, verifyType int, sign string) (json.RawMessage, error) {
	return c.Action(ctx, "ntlogin_get_sms", map[string]any{"self_id": selfID, "protocol_id": protocolID, "verify_type": verifyType, "sign": sign})
}

// NTCheckSMS 提交 NT 安全验证短信结果。verifyType=4 时提交 code，verifyType=3 不提交；
// 此处 sign 必须使用 NTGetSMS 新返回的 sign。
func (c *Client) NTCheckSMS(ctx context.Context, selfID, protocolID int64, verifyType int, sign, code string) (json.RawMessage, error) {
	params := map[string]any{"self_id": selfID, "protocol_id": protocolID, "verify_type": verifyType, "sign": sign}
	if verifyType == 4 {
		params["code"] = code
	}
	return c.Action(ctx, "ntlogin_check_sms", params)
}

// NTSubmitSlider 提交 NT 登录的滑块结果（ticket/randstr）。
func (c *Client) NTSubmitSlider(ctx context.Context, selfID, protocolID int64, ticket, randstr string) (json.RawMessage, error) {
	return c.Action(ctx, "ntlogin_submit_slider", map[string]any{"self_id": selfID, "protocol_id": protocolID, "ticket": ticket, "randstr": randstr})
}

// NTRetrySecurityVerify 在 NT 选择“其他方式”、用户于 security_url 完成验证并点击“我已完成”后调用，
// 保留当前登录会话继续登录，无需 offline、无需重新 ntlogin_login_account，也不传验证凭据。
// 返回 NT 登录结果，按 next 处理：done/security/slider/identity/failed。
func (c *Client) NTRetrySecurityVerify(ctx context.Context, selfID, protocolID int64) (json.RawMessage, error) {
	return c.Action(ctx, "ntlogin_retry_security_verify", map[string]any{"self_id": selfID, "protocol_id": protocolID})
}

// WTLoginAccount 发起 WT 密码登录（账号须 nt=0、Android 协议、已保存密码且离线）。
// 返回 LoginResult，按 next 处理：done/slider/security/identity/failed。
func (c *Client) WTLoginAccount(ctx context.Context, selfID, protocolID int64) (json.RawMessage, error) {
	return c.Action(ctx, "wtlogin_login_account", map[string]any{"self_id": selfID, "protocol_id": protocolID})
}

// WTSubmitSlider 提交 WT 登录的滑块结果，参数与 NTSubmitSlider 相同。
func (c *Client) WTSubmitSlider(ctx context.Context, selfID, protocolID int64, ticket, randstr string) (json.RawMessage, error) {
	return c.Action(ctx, "wtlogin_submit_slider", map[string]any{"self_id": selfID, "protocol_id": protocolID, "ticket": ticket, "randstr": randstr})
}

// WTGetSecurityVerifyMethods 获取 WT 账号等待短信时的安全验证方式。
// 仅在账号等待短信验证时可用（等待滑块/身份时调用返回 ok:false）；
// methods.verify_list 固定为 [4]，并含 mobile/country_code 提示。
func (c *Client) WTGetSecurityVerifyMethods(ctx context.Context, selfID, protocolID int64) (json.RawMessage, error) {
	return c.Action(ctx, "wtlogin_get_security_verify_methods", map[string]any{"self_id": selfID, "protocol_id": protocolID})
}

// WTGetSMS 为等待短信验证的 WT 账号下发短信，无需 verify_type 或 sign。
// 下发成功后 next 仍为 security，账号尚未上线。
func (c *Client) WTGetSMS(ctx context.Context, selfID, protocolID int64) (json.RawMessage, error) {
	return c.Action(ctx, "wtlogin_get_sms", map[string]any{"self_id": selfID, "protocol_id": protocolID})
}

// WTCheckSMS 提交 WT 登录短信验证码，通过后自动继续登录并上线。
func (c *Client) WTCheckSMS(ctx context.Context, selfID, protocolID int64, code string) (json.RawMessage, error) {
	return c.Action(ctx, "wtlogin_check_sms", map[string]any{"self_id": selfID, "protocol_id": protocolID, "code": code})
}

// RegisterCaptcha 为等待滑块验证的账号注册框架托管验证页面，返回 uuid 与 captcha_url。
// 框架服务端需配置 MENGKA_PUBLIC_URL，否则注册报错。
func (c *Client) RegisterCaptcha(ctx context.Context, selfID, protocolID int64, sliderURL string) (json.RawMessage, error) {
	return c.Action(ctx, "register_captcha", map[string]any{"self_id": selfID, "protocol_id": protocolID, "slider_url": sliderURL})
}

// CaptchaHeartbeat 查询已注册滑块的验证状态：pending/ready/expired，ready 时带 ticket、randstr。
// selfID 仅用于日志/路由语义对齐，action 参数仍只传 uuid（框架按 uuid 查会话）。
func (c *Client) CaptchaHeartbeat(ctx context.Context, selfID int64, uuid string) (json.RawMessage, error) {
	return c.Action(ctx, "captcha_heartbeat", map[string]any{"uuid": uuid, "self_id": selfID})
}

func (c *Client) SubmitAccountIdentityCaptcha(ctx context.Context, selfID, protocolID int64, ticket, randstr string) (json.RawMessage, error) {
	return c.Action(ctx, "submit_identity_captcha", map[string]any{
		"self_id": selfID, "protocol_id": protocolID, "ticket": ticket, "randstr": randstr,
	})
}

func (c *Client) SubmitAccountIdentityPhone(ctx context.Context, selfID, protocolID int64, mobile, areaCode string) (json.RawMessage, error) {
	if areaCode == "" {
		areaCode = "+86"
	} else if !strings.HasPrefix(areaCode, "+") {
		areaCode = "+" + areaCode
	}
	return c.Action(ctx, "submit_identity_phone", map[string]any{
		"self_id": selfID, "protocol_id": protocolID, "mobile": mobile, "area_code": areaCode,
	})
}

func (c *Client) ConfirmAccountIdentitySMS(ctx context.Context, selfID, protocolID int64, mobile, areaCode string) (json.RawMessage, error) {
	if areaCode == "" {
		areaCode = "+86"
	} else if !strings.HasPrefix(areaCode, "+") {
		areaCode = "+" + areaCode
	}
	return c.Action(ctx, "confirm_identity_sms", map[string]any{
		"self_id": selfID, "protocol_id": protocolID, "mobile": mobile, "area_code": areaCode,
	})
}

func (c *Client) ListProtocols(ctx context.Context) (json.RawMessage, error) {
	data, err := c.Action(ctx, "get_protocol_list", map[string]any{})
	if err != nil {
		return nil, err
	}
	// 安卓手机必须由框架显式返回且启用；原平板选项维持现有筛选。
	var all []json.RawMessage
	wrapped := false
	if err := json.Unmarshal(data, &all); err != nil {
		var envelope struct {
			Data  json.RawMessage `json:"data"`
			Items json.RawMessage `json:"items"`
		}
		if json.Unmarshal(data, &envelope) != nil {
			return nil, err
		}
		payload := envelope.Data
		if len(payload) == 0 {
			payload = envelope.Items
		}
		if err := json.Unmarshal(payload, &all); err != nil {
			return nil, err
		}
		wrapped = true
	}
	var filtered []map[string]any
	for _, item := range all {
		var p struct {
			ID       *int64 `json:"id"`
			Name     string `json:"name"`
			Platform string `json:"platform"`
			Type     string `json:"type"`
			Version  string `json:"version"`
			State    *bool  `json:"state"`
		}
		if json.Unmarshal(item, &p) != nil || p.ID == nil {
			continue
		}
		enabled := p.State != nil && *p.State
		var name string
		switch {
		case *p.ID == ProtocolAndroidPhone && enabled && strings.EqualFold(p.Platform, "Android") && strings.EqualFold(p.Type, "Phone"):
			name = p.Platform + " · 手机 " + p.Version
		case *p.ID != ProtocolAndroidPhone && p.Type == "Pad" && enabled:
			name = p.Platform + " · 平板 " + p.Version
		case *p.ID != ProtocolAndroidPhone && wrapped && p.Type == "" && p.State == nil:
			// 兼容旧的已格式化选项包装。
			name = p.Name
		default:
			continue
		}
		filtered = append(filtered, map[string]any{"id": *p.ID, "name": name, "platform": p.Platform, "type": p.Type, "version": p.Version})
	}
	return json.Marshal(filtered)
}

// 等级加速相关
func (c *Client) GetLevelTaskAccounts(ctx context.Context) (json.RawMessage, error) {
	return c.Action(ctx, "get_level_task_accounts", map[string]any{})
}

func (c *Client) GetLevelTaskAccount(ctx context.Context, selfID int64, clientType string) (json.RawMessage, error) {
	return c.Action(ctx, "get_level_task_account", map[string]any{"self_id": selfID})
}

func (c *Client) GetLevelTaskPanel(ctx context.Context, selfID int64, clientType string, refresh bool) (json.RawMessage, error) {
	return c.Action(ctx, "get_level_task_panel", map[string]any{"self_id": selfID, "refresh": refresh})
}

func (c *Client) GetLevelTasks(ctx context.Context, selfID int64, clientType string) (json.RawMessage, error) {
	return c.Action(ctx, "get_level_tasks", map[string]any{"self_id": selfID})
}

func (c *Client) ExecuteLevelTasks(ctx context.Context, selfID int64, clientType string, taskIDs []string, executionKeys []string) (json.RawMessage, error) {
	params := map[string]any{"self_id": selfID}
	tasks := []string{}
	if len(executionKeys) > 0 {
		tasks = append(tasks, executionKeys...)
	}
	if len(taskIDs) > 0 {
		tasks = append(tasks, taskIDs...)
	}
	params["tasks"] = tasks
	return c.Action(ctx, "execute_level_tasks", params)
}

func (c *Client) ExecuteLevelTaskSelection(ctx context.Context, selfID int64, clientType string, selection map[string]any) (json.RawMessage, error) {
	params := map[string]any{"self_id": selfID}
	for k, v := range selection {
		params[k] = v
	}
	return c.Action(ctx, "execute_level_task_selection", params)
}

func (c *Client) GetLevelTaskSettings(ctx context.Context, selfID int64, clientType string) (json.RawMessage, error) {
	return c.Action(ctx, "get_level_task_settings", map[string]any{"self_id": selfID})
}

func (c *Client) SaveLevelTaskSettings(ctx context.Context, selfID int64, clientType string, settings map[string]any) (json.RawMessage, error) {
	params := map[string]any{"self_id": selfID}
	for k, v := range settings {
		params[k] = v
	}
	return c.Action(ctx, "save_level_task_settings", params)
}

// —— 定制版 qqpet_* 宠物业务接口 ——
// 统一格式：self_id + protocol_id（由 action 发送层统一注入）+ request 业务参数包裹。
// 通用兜底：未单独封装的接口可直接调 PetAction。

func (c *Client) PetAction(ctx context.Context, action string, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.petAction(ctx, action, selfID, request, "", false)
}

func (c *Client) petAction(ctx context.Context, action string, selfID int64, request map[string]any, operation string, readOperation bool) (json.RawMessage, error) {
	route := c
	if c.manager != nil {
		if lease, _ := ctx.Value(petFlowKey{}).(*petFlowMarker); lease != nil && lease.self == selfID && lease.active.Load() {
			route = lease.owner
		} else {
			var err error
			route, err = c.manager.ClientForQQ(ctx, selfID)
			if err != nil {
				return nil, ErrNotConnected
			}
		}
	}
	params := map[string]any{"self_id": selfID, "protocol_id": route.resolveProtocolID(ctx, selfID)}
	if operation != "" {
		params["operation"] = operation
	}
	if request != nil {
		params["request"] = request
	}
	run := func(call context.Context) (json.RawMessage, error) { return route.rawPetAction(call, action, params) }
	if shareablePetRead(action) || readOperation {
		return route.sharedPetRead(ctx, action, selfID, route, params, run)
	}
	route.invalidatePetReads(selfID)
	defer route.invalidatePetReads(selfID)
	if action == "qqpet_start_story" || action == "qqpet_do_after_story_info" || operation == "activity.start" || operation == "activity.settle" || operation == "pk.start" || operation == "pk.settle" {
		var raw json.RawMessage
		err := route.WithPetStateFlow(ctx, selfID, func(scoped context.Context) error {
			var err error
			raw, err = run(scoped)
			return err
		})
		return raw, err
	}
	return run(ctx)
}

// protocolRank 给协议实例打分：同号多协议时优先安卓平板，其次安卓手机，最后 PC Linux。
func protocolRank(platformName, typeName string, id int64) int {
	p := strings.ToLower(strings.TrimSpace(platformName))
	t := strings.ToLower(strings.TrimSpace(typeName))
	switch {
	case t == "pad" || (p == "android" && id == ProtocolAndroidPad):
		return 3
	case t == "phone" || (p == "android" && id == ProtocolAndroidPhone):
		return 2
	case t == "linux" || strings.Contains(p, "linux"):
		return 1
	default:
		return 0
	}
}

// selfIDToInt64 把 params 里的 self_id（int64/int/string 等）归一为 int64。
func selfIDToInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	case int32:
		return int64(x)
	case float64:
		return int64(x)
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	}
	return 0
}

// resolveProtocolID 返回该 QQ 在线实例应使用的 protocol_id（安卓平板优先）。
// 直接读共享的后台在线列表缓存（每 10 秒刷新），不再单独发起 get_bot_list；
// 账号尚未上线（登录前）或缓存未就绪时回退默认平板协议（DefaultProtocolID）。
func (c *Client) resolveProtocolID(ctx context.Context, selfID int64) int64 {
	if id, _, ok := c.CachedProtocolID(selfID); ok {
		return id
	}
	return DefaultProtocolID
}

// —— 资料/属性 ——
func (c *Client) GetMyPet(ctx context.Context, selfID int64) (json.RawMessage, error) {
	return c.GetPetProfile(ctx, selfID)
}
func (c *Client) UpdatePetProfile(ctx context.Context, selfID int64, profile, filter map[string]any) (json.RawMessage, error) {
	req := map[string]any{"profile": profile}
	if filter != nil {
		req["filter"] = filter
	}
	return c.PetAction(ctx, "qqpet_update_profile", selfID, req)
}
func (c *Client) GetPetNumericMetrics(ctx context.Context, selfID int64, petID string, msgTypes []int) (json.RawMessage, error) {
	if len(msgTypes) == 1 && msgTypes[0] == 14 {
		bag, err := c.GetNativeCoinBag(ctx, selfID, petID)
		if err != nil {
			return nil, err
		}
		item := map[string]any{"msg_type": 14, "coin_bag": map[string]any{
			"coinbag_id": bag.ID, "pet_id": bag.OwnerPetID, "end_ts": strconv.FormatUint(bag.Expires, 10), "status": bag.Status,
			"total_times": bag.TotalTimes, "left_times": bag.LeftTimes, "opened_by_me": bag.OpenedByMe,
		}}
		return json.Marshal(map[string]any{"data": map[string]any{"response": map[string]any{"items": []any{item}}}})
	}
	return c.PetAction(ctx, "qqpet_get_numeric_metrics", selfID, map[string]any{"pet_id": petID, "msg_types": msgTypes})
}
func (c *Client) GetOtherPetStatus(ctx context.Context, selfID int64, friendUIN, friendPetID, petID string) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_other_pet_status_info", selfID, map[string]any{"friend_uin": friendUIN, "friend_pet_id": friendPetID, "pet_id": petID})
}
func (c *Client) CheckUserInGray(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_check_user_in_gray", selfID, request)
}

// —— 食物/喂食 ——
func (c *Client) ClaimDailyFood(ctx context.Context, selfID int64, petID string) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_claim_daily_food", selfID, map[string]any{"pet_id": petID})
}
func (c *Client) GetFoodShop(ctx context.Context, selfID int64, petID string) (json.RawMessage, error) {
	return c.readPetOperation(ctx, selfID, "food.catalog", map[string]any{})
}
func (c *Client) BuyFood(ctx context.Context, selfID int64, petID, foodID string, count int64) (json.RawMessage, error) {
	if foodID != "" {
		return nil, errors.New("节点仅支持购买默认食物")
	}
	return c.BuyPetFood(ctx, selfID, count)
}
func (c *Client) PushFeedMsg(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_push_feed_msg", selfID, request)
}
func (c *Client) GetFeedTimesInfo(ctx context.Context, selfID int64, petID string) (json.RawMessage, error) {
	return c.readPetOperation(ctx, selfID, "food.catalog", map[string]any{})
}
func (c *Client) GetFeedRedDot(ctx context.Context, selfID int64) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_feed_red_dot", selfID, map[string]any{})
}
func (c *Client) ReportFeedRedDot(ctx context.Context, selfID int64, redDots []map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_report_feed_red_dot", selfID, map[string]any{"red_dots": redDots})
}

// —— 洗护 ——
func (c *Client) UseBathItem(ctx context.Context, selfID int64, petID, itemID string, useNum int64, petUin string) (json.RawMessage, error) {
	if petUin != "" {
		return c.BatheFriendPet(ctx, selfID, petUin, petID, itemID, useNum)
	}
	return c.BathePet(ctx, selfID, petID, itemID, useNum)
}
func (c *Client) PlaceOrder(ctx context.Context, selfID int64, goods []map[string]any, scene, currencyType int64, account map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_place_order", selfID, map[string]any{
		"goods": goods, "scene": scene, "currency_type": currencyType, "account": account,
	})
}

// —— 照料/职业 ——
func (c *Client) GetCareConfig(ctx context.Context, selfID int64, petID string) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_care_config", selfID, map[string]any{"pet_id": petID, "version": 4})
}
func (c *Client) DoCare(ctx context.Context, selfID int64, petID string) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_do_care", selfID, map[string]any{"pet_id": petID, "version": 4, "show_card": true})
}
func (c *Client) SetCareConfig(ctx context.Context, selfID int64, useGold bool) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_set_care_config", selfID, map[string]any{"use_gold": useGold})
}
func (c *Client) GetCareSupplyInfo(ctx context.Context, selfID int64) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_care_supply_info", selfID, map[string]any{"version": 2})
}
func (c *Client) GetCareerTree(ctx context.Context, selfID int64, petID string) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_career_tree", selfID, map[string]any{"pet_id": petID, "outdoor_version": 2})
}
func (c *Client) EquipCareer(ctx context.Context, selfID int64, petID string, careerType, careerLevel int64) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_equip_career", selfID, map[string]any{"pet_id": petID, "career_type": careerType, "career_level": careerLevel})
}
func (c *Client) GetUpgradeConfig(ctx context.Context, selfID int64, petID string) (json.RawMessage, error) {
	_ = petID // 定制版 qqpet_get_upgrade_config 的 request 无 pet_id 字段（仅 field_1/field_2/field_3 扩展参数），传空 request。
	return c.PetAction(ctx, "qqpet_get_upgrade_config", selfID, map[string]any{})
}

// —— 活动/故事/PK ——
func (c *Client) StartStory(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_start_story", selfID, request)
}
func (c *Client) GetStoryInfo(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_story_info", selfID, request)
}
func (c *Client) GetStoryProcess(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_story_process", selfID, request)
}
func (c *Client) GetPetStoryStatus(ctx context.Context, selfID int64, petID string) (json.RawMessage, error) {
	return c.readPetOperation(ctx, selfID, "activity.status", map[string]any{"pet_id": petID})
}

// GetPetStatus 查询宠物当前状态（qqpet_get_pet_status，仅安卓，只读）：返回是否外出、活动类型、
// 进度（left_seconds/total_seconds）以及是否正被别人雇佣（hired/hire_role）。
// request.pet_id 原样传入，自己和他人宠物调用方式相同；本接口只查询，不结算/召回。
func (c *Client) GetPetStatus(ctx context.Context, selfID int64, petID string) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_pet_status", selfID, map[string]any{"pet_id": petID})
}
func (c *Client) DoAfterStoryInfo(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_do_after_story_info", selfID, request)
}
func (c *Client) GetEventRule(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_event_rule", selfID, request)
}
func (c *Client) GetPageRules(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_page_rules", selfID, request)
}

// —— 勋章 ——
func (c *Client) GetMedalDetail(ctx context.Context, selfID int64, petID, medalID string) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_medal_detail", selfID, map[string]any{"pet_id": petID, "medal_id": medalID})
}
func (c *Client) EquipMedal(ctx context.Context, selfID int64, petID, medalID string) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_equip_medal", selfID, map[string]any{"pet_id": petID, "medal_id": medalID})
}
func (c *Client) UnequipMedal(ctx context.Context, selfID int64, petID, medalID string) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_unequip_medal", selfID, map[string]any{"pet_id": petID, "medal_id": medalID})
}

// —— 互动 ——
func (c *Client) GetInteractionHistory(ctx context.Context, selfID int64, cursor string, count int64) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_interaction_history", selfID, map[string]any{"cursor_seq": cursor, "count": count})
}
func (c *Client) DeleteInteractionRecord(ctx context.Context, selfID int64, recordID string) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_delete_interaction_record", selfID, map[string]any{"record_id": recordID})
}
func (c *Client) LikePet(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	friendID := strings.TrimSpace(fmt.Sprint(request["friend_id"]))
	if friendID == "" || friendID == "<nil>" {
		friendID = strings.TrimSpace(fmt.Sprint(request["field_1"]))
	}
	if friendID == "" || friendID == "<nil>" {
		return nil, fmt.Errorf("踩一踩缺少好友 QQ")
	}
	return c.writePetOperation(ctx, selfID, "friend.poke", map[string]any{"friend_id": friendID})
}
func (c *Client) QueryLikeCount(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_query_like_count", selfID, request)
}
func (c *Client) GetReaction(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_reaction", selfID, request)
}

// —— 装扮/服装 ——
func (c *Client) GetClothing(ctx context.Context, selfID int64, clientVersion string) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_clothing", selfID, map[string]any{"client_version": clientVersion})
}
func (c *Client) GetClothingRedDot(ctx context.Context, selfID int64, clientVersion string) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_clothing_red_dot", selfID, map[string]any{"client_version": clientVersion})
}
func (c *Client) ReportClothingRedDot(ctx context.Context, selfID int64, redDots []map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_report_clothing_red_dot", selfID, map[string]any{"red_dots": redDots})
}
func (c *Client) GetMySuits(ctx context.Context, selfID int64, clientVersion, petResource string) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_my_suits", selfID, map[string]any{"client_version": clientVersion, "field_2": petResource})
}
func (c *Client) SaveOneSuit(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_save_one_suit", selfID, request)
}
func (c *Client) RemoveOneSuit(ctx context.Context, selfID int64, suitID string) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_remove_one_suit", selfID, map[string]any{"suit_id": suitID})
}
func (c *Client) SaveAvatar(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_save_avatar", selfID, request)
}

// —— 资源 ——
func (c *Client) GetHomeResource(ctx context.Context, selfID int64) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_home_resource", selfID, map[string]any{})
}
func (c *Client) GetResource(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_resource", selfID, request)
}
func (c *Client) GetIncrResource(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_incr_resource", selfID, request)
}
func (c *Client) GetResourceDetail(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_resource_detail", selfID, request)
}

// —— C2C 宠物信息 ——
func (c *Client) GetC2CPetInfo(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_c2c_pet_info", selfID, request)
}
func (c *Client) SetC2CPetInfo(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_set_c2c_pet_info", selfID, request)
}
func (c *Client) SetC2CPetSwitch(ctx context.Context, selfID int64, friendUIN string, isOpen int64) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_set_c2c_pet_switch", selfID, map[string]any{"friend_uin": friendUIN, "is_open": isOpen})
}

// —— 其他 ——
func (c *Client) GetCandidatePets(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_candidate_pets", selfID, request)
}
func (c *Client) GetRelationList(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_relation_list", selfID, request)
}
func (c *Client) AdoptPet(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_adopt_pet", selfID, request)
}
func (c *Client) HeartBeat(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_heart_beat", selfID, request)
}
func (c *Client) ReportAction(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_report_action", selfID, request)
}
func (c *Client) ReportEvent(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_report_event", selfID, request)
}
func (c *Client) ReportGuide(ctx context.Context, selfID int64, petID string, guideID int64) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_report_guide", selfID, map[string]any{"pet_id": petID, "guide_id": guideID, "outdoor_version": 2})
}
func (c *Client) SetDeviceInfo(ctx context.Context, selfID int64, deviceInfo map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_set_device_info", selfID, map[string]any{"device_info": deviceInfo})
}
func (c *Client) GetSequence(ctx context.Context, selfID int64, request map[string]any) (json.RawMessage, error) {
	return c.PetAction(ctx, "qqpet_get_sequence", selfID, request)
}

func (c *Client) SendFriendArk(ctx context.Context, selfID, protocolID, targetUserID int64, card map[string]any) (json.RawMessage, error) {
	params := map[string]any{
		"self_id":     selfID,
		"protocol_id": protocolID,
		"user_id":     targetUserID,
		"message":     []map[string]any{{"type": "ark", "data": card}},
	}
	return c.Action(ctx, "send_friend_msg", params)
}

func (c *Client) setStatus(state string, connected bool, lastError string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.status = Status{State: state, Connected: connected, LastChecked: time.Now().Format(time.RFC3339), LastError: lastError}
}

// —— 火花好友与摸一摸好友宠物 ——
// 文档：qqpet_get_relation_list（关系目录，火花在 item.spark_brief）、
// qqpet_get_other_user_pet（取好友宠物 pet.field_101）、qqpet_touch_friend_pet（摸一摸）。
//
// 实测机制（2026-11-15，双向验证 + 手机金币流水“摸金币–来自火花好友”）：
//   - 关系目录 source=7，首页省略 cursor，has_more=true 时把 next_cursor 原样回传；
//   - 每个 item：好友 QQ=field_1.field_5（=field_2.field_1）、宠物名=field_1.field_1、
//     宠物种类=field_1.field_11、复合宠物 ID=field_1.field_8、好友昵称=field_2.field_2、
//     火花摘要=spark_brief（spark_status、field_2 天数、field_4 关系串）；
//   - spark_status 文档定义 0 已点亮/1 待重燃/2 未点亮，实测另见 3；有实质火花数据的条目
//     field_4 关系串非空（主要是 status=1），字段全空的条目保留原值、不臆断语义；
//   - 摸一摸：先取好友 pet.field_101 作为 pet_id，再调 touch；同一好友每日仅首次触摸生效，
//     之后仍返回 ok=true 但服务端不再处理；有效触摸记录在被摸方互动历史，
//     被摸宠物心情可能 +2，“宠物大悦”时系统奖励摸的人金币（系统出，不扣好友）；
//   - touch 返回的 field_1 恒为空，奖励结果不在本接口返回里；该动作只提交一次，不自动重试。

// RelationFriend 关系目录中的好友条目（含火花摘要）。
type RelationFriend struct {
	FriendUIN   string // 好友 QQ（field_1.field_5）
	Nickname    string // 好友昵称（field_2.field_2）
	PetName     string // 宠物名（field_1.field_1）
	PetType     string // 宠物种类（field_1.field_11）
	PetID       string // 复合宠物 ID（field_1.field_8，base64）
	SparkStatus int    // 火花状态（spark_brief.spark_status，原值保留）
	SparkDays   int64  // 火花互动天数（spark_brief.field_2）
	HasSpark    bool   // 是否有实质火花关系数据（spark_brief.field_4 非空）
}

// TouchFriendResult records request acknowledgement and the observed balance change.
type TouchFriendResult struct {
	RawResponse    string // data.response.raw_response：空串或 base64 串（如 "EgcIAhUAAABA"）
	MoodUp         bool   // raw_response 非空时，解码对应好友宠物心情值+2；空串表示本次无心情变化
	CoinsBefore    int64  `json:"coins_before"`
	CoinsAfter     int64  `json:"coins_after"`
	CoinsDelta     int64  `json:"coins_delta"`
	BalanceChecked bool   `json:"balance_checked"`
	BalanceError   string `json:"balance_error,omitempty"`
}

// ListRelationFriends 翻页拉取完整关系目录（source=7），返回全部好友条目。
// 首页省略 cursor；has_more=true 时把 next_cursor 原样回传，has_more=false 停止。
// 服务端对连续翻页有 OIDB 配额：连续约 100 页后返回 code=153（queries beyond limit），
// 此时等待配额恢复并用同一 cursor 续翻，不丢位置，避免硬截断漏掉后面的好友。
// 另设最大页数兜底，防止异常游标导致无限翻页；不生成替代条目。
func (c *Client) ListRelationFriends(ctx context.Context, selfID int64) ([]RelationFriend, error) {
	const (
		maxPages        = 2000
		maxLimitRetries = 30
		limitBackoff    = 45 * time.Second
	)
	var friends []RelationFriend
	var cursor string
	limitRetries := 0
	seenCursors := map[string]bool{}
	for page := 0; page < maxPages; page++ {
		req := map[string]any{"source": 7}
		if cursor != "" {
			req["cursor"] = cursor
		}
		raw, err := c.PetAction(ctx, "qqpet_get_relation_list", selfID, req)
		if err != nil {
			if strings.Contains(err.Error(), "code=153") && limitRetries < maxLimitRetries {
				limitRetries++
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(limitBackoff):
				}
				continue // 用同一 cursor 重试，不推进游标，避免漏掉本页及之后的好友
			}
			return nil, err
		}
		var frame struct {
			Data struct {
				Response *struct {
					Items []struct {
						Field1 struct {
							Field1  string `json:"field_1"`
							Field5  string `json:"field_5"`
							Field8  string `json:"field_8"`
							Field11 string `json:"field_11"`
						} `json:"field_1"`
						Field2 struct {
							Field2 string `json:"field_2"`
						} `json:"field_2"`
						SparkBrief struct {
							SparkStatus int    `json:"spark_status"`
							Field2      int64  `json:"field_2"`
							Field4      string `json:"field_4"`
						} `json:"spark_brief"`
					} `json:"items"`
					NextCursor string `json:"next_cursor"`
					HasMore    bool   `json:"has_more"`
				} `json:"response"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &frame); err != nil {
			return nil, err
		}
		resp := frame.Data.Response
		if resp == nil || resp.Items == nil {
			return nil, errors.New("关系目录缺少完整条目数组，不能更新好友库")
		}
		for _, it := range resp.Items {
			if id, err := strconv.ParseInt(it.Field1.Field5, 10, 64); err != nil || id < 1 || strings.TrimSpace(it.Field1.Field5) != it.Field1.Field5 {
				return nil, errors.New("关系目录包含无效好友账号，不能更新好友库")
			}
			friends = append(friends, RelationFriend{
				FriendUIN:   it.Field1.Field5,
				Nickname:    it.Field2.Field2,
				PetName:     it.Field1.Field1,
				PetType:     it.Field1.Field11,
				PetID:       it.Field1.Field8,
				SparkStatus: it.SparkBrief.SparkStatus,
				SparkDays:   it.SparkBrief.Field2,
				HasSpark:    strings.TrimSpace(it.SparkBrief.Field4) != "",
			})
		}
		if !resp.HasMore {
			return friends, nil
		}
		if resp.NextCursor == "" || resp.NextCursor == cursor || seenCursors[resp.NextCursor] {
			return nil, errors.New("关系目录分页游标异常，不能保存部分名单")
		}
		seenCursors[resp.NextCursor] = true
		cursor = resp.NextCursor
	}
	return nil, errors.New("关系目录超过分页上限，不能保存部分名单")
}

// TouchFriendPet sends a provisional command inferred from a mixed capture.
// Its touch semantics remain unverified: 0x99c2_0 also occurs while switching
// friends in the bag capture. An acknowledgement is not proof of a touch.
func (c *Client) TouchFriendPet(ctx context.Context, selfID int64, friendUIN, petID string) (TouchFriendResult, error) {
	friend, err := strconv.ParseInt(friendUIN, 10, 64)
	if err != nil || friend <= 0 || friend == selfID || petID == "" {
		return TouchFriendResult{}, ErrActionNotSent
	}
	_, err = c.welfarePacket(ctx, selfID, 0x99c2, 0, packetNumber(nil, 1, uint64(friend)))
	return TouchFriendResult{}, err
}

// 只有主连接处理账号上下线。辅助连接仅接收请求结果。
func nodeEventPermissions(primary bool) map[string]bool {
	return map[string]bool{
		"group_message": false, "friend_message": false,
		"group_event": false, "friend_event": false,
		"bot_online": primary, "bot_offline": primary,
	}
}
