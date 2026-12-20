package mokant

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"qq-pet/backend/internal/config"
	"qq-pet/backend/internal/database"
)

type Node struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	TokenSet  bool   `json:"token_set"`
	IsDefault bool   `json:"is_default"`
	CreatedAt string `json:"created_at,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
	Status    Status `json:"status"`
}

type Manager struct {
	db           database.Store
	cfg          config.Config
	logger       *slog.Logger
	mu           sync.RWMutex
	reloadMu     sync.Mutex
	clients      map[int64]*Client
	eventHandler func([]byte)

	// bindingNode 维护 qq_bindings 中每个 QQ 号指定的节点 ID，用于按账号分流。
	// 仅在内存中读取，后台定时刷新 + 节点/绑定变更后显式刷新，避免在持有外层 rows 游标时
	// 再触发 DB 查询（连接池 MaxOpenConns=1 会自死锁）。
	bindingMu   sync.RWMutex
	bindingNode map[int64]int64
	bindingAt   time.Time
}

// bindingRefreshInterval 节点分配映射的后台刷新间隔。
const bindingRefreshInterval = 30 * time.Second

func NewManager(db database.Store, cfg config.Config, logger *slog.Logger) (*Manager, error) {
	m := &Manager{db: db, cfg: cfg, logger: logger, clients: make(map[int64]*Client)}
	if err := m.refreshBindingNodes(context.Background()); err != nil {
		return nil, err
	}
	if err := m.Reload(context.Background()); err != nil {
		return nil, err
	}
	go m.runBindingRefresh()
	return m, nil
}

func (m *Manager) runBindingRefresh() {
	ticker := time.NewTicker(bindingRefreshInterval)
	defer ticker.Stop()
	for range ticker.C {
		_ = m.refreshBindingNodes(context.Background())
	}
}

// refreshBindingNodes 全量读取 qq_bindings 的节点分配，重建内存映射。
func (m *Manager) refreshBindingNodes(ctx context.Context) error {
	rows, err := m.db.QueryContext(ctx, "SELECT qq_number, node_id FROM qq_bindings")
	if err != nil {
		return err
	}
	defer rows.Close()
	out := make(map[int64]int64)
	for rows.Next() {
		var qqText string
		var nodeID int64
		if err := rows.Scan(&qqText, &nodeID); err != nil {
			return err
		}
		qq, parseErr := strconv.ParseInt(qqText, 10, 64)
		if parseErr != nil {
			continue
		}
		out[qq] = nodeID
	}
	if err := rows.Err(); err != nil {
		return err
	}
	m.bindingMu.Lock()
	m.bindingNode = out
	m.bindingAt = time.Now()
	m.bindingMu.Unlock()
	return nil
}

// RefreshBindingNodes 供绑定/节点变更后的显式刷新。
func (m *Manager) RefreshBindingNodes(ctx context.Context) {
	_ = m.refreshBindingNodes(ctx)
}

func (m *Manager) Reload(ctx context.Context) error {
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	m.mu.RLock()
	old := m.clients
	m.mu.RUnlock()

	// 连接全部已配置节点（不再 LIMIT 1）：后台新增节点后本方法被调用即自动连接，无需改源码。
	rows, err := m.db.QueryContext(ctx, "SELECT id, host, port, token FROM mokant_nodes ORDER BY is_default DESC, id")
	if err != nil {
		return err
	}
	defer rows.Close()
	configured := make(map[int64]*Client)
	for rows.Next() {
		var id int64
		var host, token string
		var port int
		if err := rows.Scan(&id, &host, &port, &token); err != nil {
			return err
		}
		if token == "" {
			// 未配置 token 的节点无法认证，跳过而非反复重连报错。
			continue
		}
		// 保留未改动节点的在线会话、重试计时及手动断开状态。
		if existing := old[id]; existing != nil {
			existing.cfgMu.RLock()
			same := existing.host == host && existing.port == port && existing.token == token
			existing.cfgMu.RUnlock()
			if same {
				configured[id] = existing
				continue
			}
		}
		client := NewClient(m.cfg, m.logger)
		client.Configure(host, port, token)
		client.syncProtocols = func(ctx context.Context, online map[int64]int64) {
			if err := m.syncBindingProtocols(ctx, id, online); err != nil && ctx.Err() == nil {
				m.logger.Warn("绑定协议同步失败", "node_id", id, "error", err)
			}
		}
		configured[id] = client
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	m.mu.Lock()
	for _, client := range configured {
		client.setEventHandler(m.eventHandler)
	}
	m.clients = configured
	m.mu.Unlock()
	for id, client := range old {
		if client != configured[id] {
			client.Stop()
		}
	}
	for id, client := range configured {
		if client != old[id] {
			_ = client.Connect(context.Background())
		}
	}
	return nil
}

func (m *Manager) SetEventHandler(handler func([]byte)) {
	m.mu.Lock()
	m.eventHandler = handler
	for _, client := range m.clients {
		client.setEventHandler(handler)
	}
	m.mu.Unlock()
}

func (m *Manager) Start(ctx context.Context) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, client := range m.clients {
		client.Start(ctx)
	}
}

// StartAllBotCaches 在每个已连接节点上启动在线列表缓存（各节点缓存各自账号）。
func (m *Manager) StartAllBotCaches(ctx context.Context) {
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	m.mu.RLock()
	clients := make([]*Client, 0, len(m.clients))
	for _, client := range m.clients {
		clients = append(clients, client)
	}
	m.mu.RUnlock()
	for _, client := range clients {
		client.StartBotCache(ctx)
	}
}

// AnyCacheReady 任一节点的在线列表缓存可信即返回 true，用于跨节点的保守展示判断。
func (m *Manager) AnyCacheReady() bool {
	m.mu.RLock()
	clients := make([]*Client, 0, len(m.clients))
	for _, client := range m.clients {
		clients = append(clients, client)
	}
	m.mu.RUnlock()
	for _, client := range clients {
		if client.BotCacheReady() {
			return true
		}
	}
	return false
}

func (m *Manager) Stop() {
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	m.mu.RLock()
	clients := make([]*Client, 0, len(m.clients))
	for _, client := range m.clients {
		clients = append(clients, client)
	}
	m.mu.RUnlock()
	for _, client := range clients {
		client.Stop()
	}
}

func (m *Manager) Client(nodeID int64) (*Client, error) {
	m.mu.RLock()
	client := m.clients[nodeID]
	m.mu.RUnlock()
	if client == nil {
		return nil, sql.ErrNoRows
	}
	return client, nil
}

func (m *Manager) DefaultClient(ctx context.Context) (*Client, error) {
	var id int64
	if err := m.db.QueryRowContext(ctx, "SELECT id FROM mokant_nodes WHERE is_default = 1 ORDER BY id LIMIT 1").Scan(&id); err == nil {
		if client, cerr := m.Client(id); cerr == nil && client.Status().Connected {
			return client, nil
		}
	}
	// 无默认节点（外部把 is_default 全部清零）或默认节点未连接：回退到第一个已连接节点，
	// 避免依赖默认节点的接口（协议/设备/选项等）直接 503，保证前台功能不被外部改动打崩。
	if fallback := m.firstConnectedClient(); fallback != nil {
		return fallback, nil
	}
	return nil, ErrNotConnected
}

// firstConnectedClient 返回节点 id 最小的已连接客户端；没有任何已连接节点时返回 nil。
func (m *Manager) firstConnectedClient() *Client {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := make([]int64, 0, len(m.clients))
	for id := range m.clients {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		if client := m.clients[id]; client != nil && client.Status().Connected {
			return client
		}
	}
	return nil
}

func (m *Manager) ClientForQQ(ctx context.Context, selfID int64) (*Client, error) {
	// 纯内存读取节点分配，避免在持有外层 rows 游标时触发 DB 查询。
	m.bindingMu.RLock()
	nodeID, found := m.bindingNode[selfID]
	m.bindingMu.RUnlock()
	if found {
		if client, err := m.Client(nodeID); err == nil && client.Status().Connected {
			// 该账号指定节点且连接正常：走该节点，实现按账号分流。
			return client, nil
		}
	}
	// 未分配或指定节点未连接：回退默认节点兜底，避免硬失败。
	return m.DefaultClient(ctx)
}

func (m *Manager) Nodes(ctx context.Context) ([]Node, error) {
	rows, err := m.db.QueryContext(ctx, "SELECT id, name, host, port, token <> '', is_default, created_at, updated_at FROM mokant_nodes ORDER BY is_default DESC, id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	nodes := make([]Node, 0)
	for rows.Next() {
		var node Node
		if err := rows.Scan(&node.ID, &node.Name, &node.Host, &node.Port, &node.TokenSet, &node.IsDefault, &node.CreatedAt, &node.UpdatedAt); err != nil {
			return nil, err
		}
		if client, err := m.Client(node.ID); err == nil {
			node.Status = client.Status()
		}
		nodes = append(nodes, node)
	}
	return nodes, rows.Err()
}

func (m *Manager) clientFor(ctx context.Context, selfID int64) (*Client, error) {
	return m.ClientForQQ(ctx, selfID)
}

func (m *Manager) ListBots(ctx context.Context) (json.RawMessage, error) {
	client, err := m.DefaultClient(ctx)
	if err != nil {
		return nil, ErrNotConnected
	}
	return client.ListBots(ctx)
}

// MergedBotList 合并所有已连接节点的 get_bot_list，使在线状态覆盖全部节点，
// 不再依赖单一默认节点。框架在节点间重新分配账号后，仍能正确同步每个 QQ 的真实状态。
// 各节点的 bot 列表互不相交；任一节点查询失败时跳过该节点，不影响其余节点的结果。
func (m *Manager) MergedBotList(ctx context.Context) (json.RawMessage, error) {
	m.mu.RLock()
	clients := make([]*Client, 0, len(m.clients))
	for _, client := range m.clients {
		clients = append(clients, client)
	}
	m.mu.RUnlock()

	merged := make([]json.RawMessage, 0)
	for _, client := range clients {
		data, err := client.ListBots(ctx)
		if err != nil {
			continue
		}
		// ListBots 通常直接返回 bot 数组；兼容带 data/bots 包裹的响应。
		var raw any
		if json.Unmarshal(data, &raw) != nil {
			continue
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
			continue
		}
		var arr []json.RawMessage
		if json.Unmarshal(encoded, &arr) != nil {
			continue
		}
		merged = append(merged, arr...)
	}
	if len(merged) == 0 {
		return nil, ErrNotConnected
	}
	return json.Marshal(merged)
}

func (m *Manager) ListProtocols(ctx context.Context) (json.RawMessage, error) {
	c, e := m.DefaultClient(ctx)
	if e != nil {
		return nil, e
	}
	return c.ListProtocols(ctx)
}
func (m *Manager) AddAccount(ctx context.Context, selfID int64, password string, protocolID, ntMode int64) (json.RawMessage, error) {
	c, e := m.DefaultClient(ctx)
	if e != nil {
		return nil, e
	}
	return c.AddAccount(ctx, selfID, password, protocolID, ntMode)
}
func (m *Manager) GetBotInfo(ctx context.Context, id int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.GetBotInfo(ctx, id)
}
func (m *Manager) GetFriendList(ctx context.Context, id int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.GetFriendList(ctx, id)
}
func (m *Manager) GetFriendPetProfile(ctx context.Context, id int64, friendID, petID string) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.GetFriendPetProfile(ctx, id, friendID, petID)
}
func (m *Manager) InspectFriendPet(ctx context.Context, id int64, friendID string) (string, bool, bool, json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return "", false, false, nil, e
	}
	return c.InspectFriendPet(ctx, id, friendID)
}
func (m *Manager) PokeFriendPet(ctx context.Context, id int64, friendID string) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.PokeFriendPet(ctx, id, friendID)
}
func (m *Manager) PokeFriendPetType(ctx context.Context, id int64, friendID string, patType int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.PokeFriendPetType(ctx, id, friendID, patType)
}
func (m *Manager) LikePet(ctx context.Context, id int64, request map[string]any) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.LikePet(ctx, id, request)
}
func (m *Manager) GetCoinBagDetail(ctx context.Context, id int64, myPetID, otherPetID, coinbagID string, source int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.GetCoinBagDetail(ctx, id, myPetID, otherPetID, coinbagID, source)
}
func (m *Manager) SnatchCoinBag(ctx context.Context, id int64, myPetID, coinbagID string) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.SnatchCoinBag(ctx, id, myPetID, coinbagID)
}
func (m *Manager) GetPetProfile(ctx context.Context, id int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.GetPetProfile(ctx, id)
}
func (m *Manager) GetPetVitals(ctx context.Context, id int64, petID string) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.GetPetVitals(ctx, id, petID)
}
func (m *Manager) GetPetAttributes(ctx context.Context, id int64, petID string) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.GetPetAttributes(ctx, id, petID)
}
func (m *Manager) GetPetFoodCatalog(ctx context.Context, id int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.GetPetFoodCatalog(ctx, id)
}
func (m *Manager) GetPetBathInventory(ctx context.Context, id int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.GetPetBathInventory(ctx, id)
}
func (m *Manager) GetPetBathCatalog(ctx context.Context, id int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.GetPetBathCatalog(ctx, id)
}
func (m *Manager) GetPetPKPower(ctx context.Context, id int64, petID string) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.GetPetPKPower(ctx, id, petID)
}
func (m *Manager) GetPetFatigueStatus(ctx context.Context, id int64, petID string) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.GetPetFatigueStatus(ctx, id, petID)
}
func (m *Manager) GetPetMedalGallery(ctx context.Context, id int64, petID string) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.GetPetMedalGallery(ctx, id, petID)
}
func (m *Manager) GetPetInteractionMessages(ctx context.Context, id int64, limit int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.GetPetInteractionMessages(ctx, id, limit)
}
func (m *Manager) GetPetActivityOverview(ctx context.Context, id int64, petID, activity string) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.GetPetActivityOverview(ctx, id, petID, activity)
}
func (m *Manager) GetPetActivityOptions(ctx context.Context, id int64, petID, activity string, careerType, schoolStage int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.GetPetActivityOptions(ctx, id, petID, activity, careerType, schoolStage)
}
func (m *Manager) StartPetActivity(ctx context.Context, id int64, petID, activity, optionName string, subEventType int64, hire HireTarget) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.StartPetActivity(ctx, id, petID, activity, optionName, subEventType, hire)
}
func (m *Manager) GetPetActivityStatus(ctx context.Context, id int64, petID string) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.GetPetActivityStatus(ctx, id, petID)
}
func (m *Manager) EncouragePet(ctx context.Context, id int64, petID, storyID string) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.EncouragePet(ctx, id, petID, storyID)
}
func (m *Manager) SettlePetActivity(ctx context.Context, id int64, petID, storyID string) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.SettlePetActivity(ctx, id, petID, storyID)
}
func (m *Manager) FeedPet(ctx context.Context, id int64, petID, foodID string) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.FeedPet(ctx, id, petID, foodID)
}
func (m *Manager) BuyPetFood(ctx context.Context, id, count int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.BuyPetFood(ctx, id, count)
}
func (m *Manager) BathePet(ctx context.Context, id int64, petID, itemID string, count int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.BathePet(ctx, id, petID, itemID, count)
}
func (m *Manager) BuyPetBathItem(ctx context.Context, id int64, petID, itemID string, count int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.BuyPetBathItem(ctx, id, petID, itemID, count)
}
func (m *Manager) UpdateAccount(ctx context.Context, id int64, oldProtocolID, newProtocolID int64, p string, ntMode int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.UpdateAccount(ctx, id, oldProtocolID, newProtocolID, p, ntMode)
}

// UpdateAccountAcrossNodes 跨全部已连接节点依次尝试 update_account。
// 用于账号在框架中的实际所在节点与系统节点映射不一致（框架侧漂移或人工调整）时的自愈：
// 在哪个节点更新成功就返回该节点 ID，由调用方纠正 qq_bindings.node_id。
// 对不存在该账号的节点，框架只返回“账号不属于当前节点”，无副作用。
func (m *Manager) UpdateAccountAcrossNodes(ctx context.Context, id int64, oldProtocolID, newProtocolID int64, p string, ntMode int64) (json.RawMessage, int64, error) {
	m.mu.RLock()
	clients := make(map[int64]*Client, len(m.clients))
	for nodeID, c := range m.clients {
		clients[nodeID] = c
	}
	m.mu.RUnlock()
	ids := make([]int64, 0, len(clients))
	for nodeID := range clients {
		ids = append(ids, nodeID)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	var lastErr error
	for _, nodeID := range ids {
		c := clients[nodeID]
		if c == nil || !c.Status().Connected {
			continue
		}
		// 先在本节点强制下线（账号不在线时忽略错误），再尝试更新。
		_, _ = c.OfflineAccount(ctx, id, oldProtocolID)
		result, err := c.UpdateAccount(ctx, id, oldProtocolID, newProtocolID, p, ntMode)
		if err == nil {
			return result, nodeID, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = ErrNotConnected
	}
	return nil, 0, lastErr
}

// MoveAccountToNode 按文档流程把账号迁移到目标节点。
// 框架按账号归属节点（集群感知）：账号仍在旧节点注册期间，目标节点会拒绝
// add_account 报「账号不属于当前节点」，因此必须先删后加——
// 旧节点先 offline_account 再 delete_account，然后目标节点 add_account
// （报“已存在”说明账号已在目标节点，退化为 update_account 应用新配置）。
// 目标节点添加失败时尽力把账号加回旧节点，避免账号在框架中完全丢失。
// 返回目标节点 ID，供调用方更新 qq_bindings.node_id 并刷新内存路由。
func (m *Manager) MoveAccountToNode(ctx context.Context, targetNodeID, selfID, oldProtocolID, newProtocolID int64, password string, oldNTMode, ntMode int64) (int64, error) {
	target, err := m.Client(targetNodeID)
	if err != nil || target == nil || !target.Status().Connected {
		return 0, ErrNotConnected
	}
	// 1. 先删后加：旧节点先下线，再删除。offline_account 后账号有约 1 秒的
	// 「运行或变更中」过渡窗口，此时 delete_account 会被拒——必须轮询重试直到
	// 删除确认成功（账号本就不在该节点视为已删）。删除未确认就 add 会被集群
	// 以「账号不属于当前节点」拒绝。
	m.mu.RLock()
	type oldNode struct {
		id int64
		c  *Client
	}
	oldClients := make([]oldNode, 0, len(m.clients))
	for nodeID, c := range m.clients {
		if nodeID == targetNodeID || c == nil || !c.Status().Connected {
			continue
		}
		oldClients = append(oldClients, oldNode{id: nodeID, c: c})
	}
	m.mu.RUnlock()
	for _, old := range oldClients {
		_, _ = old.c.OfflineAccount(ctx, selfID, oldProtocolID)
		var lastDelErr error
		deleted := false
		for attempt := 0; attempt < 14; attempt++ {
			if attempt > 0 {
				time.Sleep(500 * time.Millisecond)
			}
			_, dErr := old.c.DeleteAccount(ctx, selfID, oldProtocolID)
			switch {
			case dErr == nil:
				deleted = true
			case strings.Contains(dErr.Error(), "实例不存在") || strings.Contains(dErr.Error(), "不属于"):
				deleted = true // 账号本就不在该节点，无需删除
			default:
				lastDelErr = dErr // 「运行或变更中」等过渡错误，继续重试
			}
			if deleted {
				break
			}
		}
		if !deleted {
			m.logger.Warn("节点迁移：旧节点删除未确认，中止", "self_id", selfID, "node_id", old.id, "error", lastDelErr)
			return 0, fmt.Errorf("旧节点删除失败: %v", lastDelErr)
		}
		if oldProtocolID != newProtocolID {
			// 换协议与换节点同时发生时，旧节点实例可能登记在新协议下，兜底再删一次。
			_, _ = old.c.DeleteAccount(ctx, selfID, newProtocolID)
		}
	}
	// 2. 目标节点注册账号。delete 成功后集群状态落地也有短暂窗口，
	// add 可能报「运行或变更中，无法创建」——该过渡错误重试，其余错误直接处理。
	var addErr error
	for attempt := 0; attempt < 12; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Second)
		}
		_, addErr = target.AddAccount(ctx, selfID, password, newProtocolID, ntMode)
		if addErr == nil || !strings.Contains(addErr.Error(), "变更中") {
			break
		}
	}
	switch {
	case addErr == nil:
		// 新注册成功。
	case strings.Contains(addErr.Error(), "已存在"):
		// 账号已在目标节点：下线后用 update_account 应用本次新配置。
		_, _ = target.OfflineAccount(ctx, selfID, newProtocolID)
		if uErr := updateWithSettleRetry(ctx, target, selfID, newProtocolID, newProtocolID, password, ntMode); uErr != nil {
			return 0, uErr
		}
	default:
		// 补偿回滚：尽力把账号加回旧节点（同样可能遇「变更中」，重试几次），
		// 避免删除成功后账号在框架中无注册。
		for _, old := range oldClients {
			for attempt := 0; attempt < 6; attempt++ {
				if attempt > 0 {
					time.Sleep(time.Second)
				}
				_, rErr := old.c.AddAccount(ctx, selfID, password, oldProtocolID, oldNTMode)
				if rErr == nil {
					m.logger.Warn("节点迁移失败，账号已回滚到旧节点", "self_id", selfID, "node_id", old.id, "error", addErr)
					break
				}
				if !strings.Contains(rErr.Error(), "变更中") {
					break
				}
			}
		}
		return 0, addErr
	}
	return targetNodeID, nil
}

// updateWithSettleRetry offline_account 后账号有约 1 秒「运行或变更中」过渡窗口，
// 此时 update_account 会被拒；遇过渡错误重试，其他错误立即返回。
func updateWithSettleRetry(ctx context.Context, c *Client, selfID, oldProtocolID, newProtocolID int64, password string, ntMode int64) error {
	var lastErr error
	for attempt := 0; attempt < 8; attempt++ {
		if attempt > 0 {
			time.Sleep(500 * time.Millisecond)
		}
		_, lastErr = c.UpdateAccount(ctx, selfID, oldProtocolID, newProtocolID, password, ntMode)
		if lastErr == nil || !strings.Contains(lastErr.Error(), "变更中") {
			return lastErr
		}
	}
	return lastErr
}

// retryAcrossNodes 映射节点报「bot 不属于本节点」时，跨其余已连接节点重试同一动作；
// 成功后自愈内存路由与 qq_bindings.node_id。该错误下动作未在原节点执行，重试安全。
func (m *Manager) retryAcrossNodes(ctx context.Context, selfID int64, action string, params map[string]any) (json.RawMessage, error) {
	m.mu.RLock()
	clients := make(map[int64]*Client, len(m.clients))
	for id, c := range m.clients {
		clients[id] = c
	}
	m.mu.RUnlock()
	if len(clients) < 2 {
		return nil, ErrNotConnected
	}
	ids := make([]int64, 0, len(clients))
	for id := range clients {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	var lastErr error
	for _, nodeID := range ids {
		c := clients[nodeID]
		if c == nil || !c.Status().Connected {
			continue
		}
		raw, err := c.Action(ctx, action, params)
		if err == nil {
			m.healBindingNode(selfID, nodeID, action)
			return raw, nil
		}
		lastErr = err
		if !strings.Contains(err.Error(), "不属于本节点") {
			// 非归属类错误（如账号离线）按原样返回，不再换节点重试。
			return raw, err
		}
	}
	if lastErr == nil {
		lastErr = ErrNotConnected
	}
	return nil, lastErr
}

// healBindingNode 账号实际所在节点与系统映射不一致时，纠正内存路由并回写数据库；
// 框架面板人工调整（换登录/迁移）后，系统动作无需人工干预即可恢复。
func (m *Manager) healBindingNode(selfID, nodeID int64, action string) {
	m.bindingMu.Lock()
	current, found := m.bindingNode[selfID]
	if found && current == nodeID {
		m.bindingMu.Unlock()
		return
	}
	m.bindingNode[selfID] = nodeID
	m.bindingMu.Unlock()
	if m.db == nil {
		return
	}
	if _, err := m.db.ExecContext(context.Background(), "UPDATE qq_bindings SET node_id = ? WHERE qq_number = ?", nodeID, strconv.FormatInt(selfID, 10)); err != nil {
		m.logger.Warn("节点归属自愈回写失败", "self_id", selfID, "node_id", nodeID, "error", err)
		return
	}
	m.logger.Info("节点归属自愈", "self_id", selfID, "from", current, "to", nodeID, "action", action)
}

// NTLoginAccount 对 NT 模式账号发起密码登录。
// 登录时账号尚未上线，resolveProtocolID 回退默认平板协议（DefaultProtocolID=1）。
func (m *Manager) NTLoginAccount(ctx context.Context, id int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.NTLoginAccount(ctx, id, c.resolveProtocolID(ctx, id))
}

// WTLoginAccount 对 WT 模式账号发起密码登录。
func (m *Manager) WTLoginAccount(ctx context.Context, id int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.WTLoginAccount(ctx, id, c.resolveProtocolID(ctx, id))
}
func (m *Manager) OfflineAccount(ctx context.Context, id int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	// 下线时账号在线，按其实际协议定位实例
	return c.OfflineAccount(ctx, id, c.resolveProtocolID(ctx, id))
}
func (m *Manager) CheckCache(ctx context.Context, id int64, protocolID int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.CheckCache(ctx, id, protocolID)
}
func (m *Manager) CacheLogin(ctx context.Context, id int64, protocolID int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.CacheLogin(ctx, id, protocolID)
}

// NTGetSecurityVerifyMethods 获取 NT 账号可用的安全验证方式。
func (m *Manager) NTGetSecurityVerifyMethods(ctx context.Context, id int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.NTGetSecurityVerifyMethods(ctx, id, c.resolveProtocolID(ctx, id))
}

// NTGetSecurityVerifyQR 获取 NT 安全验证扫码二维码。
func (m *Manager) NTGetSecurityVerifyQR(ctx context.Context, id int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.NTGetSecurityVerifyQR(ctx, id, c.resolveProtocolID(ctx, id))
}

// NTQuerySecurityVerifyQR 轮询 NT 安全扫码结果。
func (m *Manager) NTQuerySecurityVerifyQR(ctx context.Context, id int64, t string) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.NTQuerySecurityVerifyQR(ctx, id, c.resolveProtocolID(ctx, id), t)
}

// NTGetSMS 为 NT 账号下发安全验证短信。
func (m *Manager) NTGetSMS(ctx context.Context, id int64, v int, s string) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.NTGetSMS(ctx, id, c.resolveProtocolID(ctx, id), v, s)
}

// NTCheckSMS 提交 NT 安全验证短信结果。
func (m *Manager) NTCheckSMS(ctx context.Context, id int64, v int, s, code string) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.NTCheckSMS(ctx, id, c.resolveProtocolID(ctx, id), v, s, code)
}

// NTSubmitSlider 提交 NT 登录滑块结果。
func (m *Manager) NTSubmitSlider(ctx context.Context, id, protocol int64, t, r string) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.NTSubmitSlider(ctx, id, protocol, t, r)
}

// WTGetSecurityVerifyMethods 获取 WT 账号等待短信时的安全验证方式（仅短信等待态可用）。
func (m *Manager) WTGetSecurityVerifyMethods(ctx context.Context, id int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.WTGetSecurityVerifyMethods(ctx, id, c.resolveProtocolID(ctx, id))
}

// WTSubmitSlider 提交 WT 登录滑块结果。
func (m *Manager) WTSubmitSlider(ctx context.Context, id, protocol int64, t, r string) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.WTSubmitSlider(ctx, id, protocol, t, r)
}

// WTGetSMS 为 WT 账号下发安全验证短信。
func (m *Manager) WTGetSMS(ctx context.Context, id int64) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.WTGetSMS(ctx, id, c.resolveProtocolID(ctx, id))
}

// WTCheckSMS 提交 WT 安全验证短信结果。
func (m *Manager) WTCheckSMS(ctx context.Context, id int64, code string) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.WTCheckSMS(ctx, id, c.resolveProtocolID(ctx, id), code)
}
func (m *Manager) RegisterCaptcha(ctx context.Context, id, protocol int64, sliderURL string) (json.RawMessage, error) {
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.RegisterCaptcha(ctx, id, protocol, sliderURL)
}
func (m *Manager) CaptchaHeartbeat(ctx context.Context, id int64, uuid string) (json.RawMessage, error) {
	// 注册和查询必须使用同一插件服务（同一节点），否则框架返回「滑块会话不属于当前插件服务」。
	// 与 RegisterCaptcha 保持一致的按账号路由，不能退到默认节点。
	c, e := m.clientFor(ctx, id)
	if e != nil {
		return nil, e
	}
	return c.CaptchaHeartbeat(ctx, id, uuid)
}

// 只同步所属节点唯一在线的协议。旧值和节点同时匹配才写入，避免覆盖并发修改。
func (m *Manager) syncBindingProtocols(ctx context.Context, nodeID int64, online map[int64]int64) error {
	rows, err := m.db.QueryContext(ctx, "SELECT id, qq_number, protocol_id FROM qq_bindings WHERE node_id = ?", nodeID)
	if err != nil {
		return err
	}
	defer rows.Close()
	type change struct{ id, old, next int64 }
	var changes []change
	for rows.Next() {
		var c change
		var qq string
		if err := rows.Scan(&c.id, &qq, &c.old); err != nil {
			return err
		}
		self, err := strconv.ParseInt(qq, 10, 64)
		if err != nil || self <= 0 {
			continue
		}
		next, ok := online[self]
		if !ok || next == c.old {
			continue
		}
		switch next {
		case 0, 1, 2, 4, 6:
			c.next = next
			changes = append(changes, c)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	for _, c := range changes {
		result, err := m.db.ExecContext(ctx, "UPDATE qq_bindings SET protocol_id = ? WHERE id = ? AND node_id = ? AND protocol_id = ?", c.next, c.id, nodeID, c.old)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n > 0 {
			m.logger.Info("已同步萌卡登录协议", "node_id", nodeID, "binding_id", c.id, "from", c.old, "to", c.next)
		}
	}
	return nil
}
