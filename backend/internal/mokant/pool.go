package mokant

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// heavyPoolSize 是节点连接池在“主连接”之外额外建立的重型动作专用连接数。
// 受控压测确认：框架单连接重型 per-bot 动作并发上限约 8，超过会挂起直到超时；
// 但同一节点开多条连接、每条各 8 并发可线性扩展（实测 8 连接 × 8 = 64 并发全部 ~50ms 成功，
// 未发现框架全局上限）。主连接本身仍保留 8 个重型槽位，故单节点重型总在途 = (1 + heavyPoolSize) × maxInFlightActions。
// 取 3 条额外连接（共 4 连接）：单节点重型并发由 8 提升到 32，且 4×8=32 是已逐帧验证的安全配置；
// 不一次性跳到 8 连接，避免在框架托管约 500 bot 的稳态下引入未验证的常驻连接开销。
const heavyPoolSize = 3

// heavyConn 是节点连接池中的一条重型动作专用 WS 连接：只跑带 self_id 的重型 per-bot action，
// 不处理事件/元数据，拥有独立的物理连接、读泵、待响应表与在途信号量（容量 8），并独立重连。
type heavyConn struct {
	owner *Client
	index int
	name  string
	stop  chan struct{}
	done  chan struct{}

	connMu    sync.RWMutex
	conn      *websocket.Conn
	connDone  chan struct{}
	writeMu   sync.Mutex
	pendingMu sync.Mutex
	pending   map[string]chan actionResponse
	nextID    uint64

	sem           chan struct{}
	backgroundSem chan struct{}
	coreSem       chan struct{}

	connected     atomic.Bool
	authenticated bool // 本轮是否完成认证，仅由拨号循环读写
}

func newHeavyConn(owner *Client, index int) *heavyConn {
	return &heavyConn{
		owner:         owner,
		index:         index,
		name:          fmt.Sprintf("Q宠物-池%d", index+1),
		stop:          make(chan struct{}),
		done:          make(chan struct{}),
		pending:       make(map[string]chan actionResponse),
		sem:           make(chan struct{}, maxInFlightActions),
		backgroundSem: make(chan struct{}, backgroundActionsPerConnection),
		coreSem:       make(chan struct{}, coreActionsPerConnection),
	}
}

func (h *heavyConn) start(ctx context.Context) { go h.run(ctx) }

func (h *heavyConn) shutdown() {
	select {
	case <-h.stop:
	default:
		close(h.stop)
	}
	<-h.done
}

func (h *heavyConn) isConnected() bool { return h.connected.Load() }

func (h *heavyConn) inflight() int { return len(h.sem) }

func (h *heavyConn) run(ctx context.Context) {
	defer close(h.done)
	var backoff time.Duration
	for {
		select {
		case <-ctx.Done():
			return
		case <-h.stop:
			return
		default:
		}
		h.authenticated = false
		err := h.connect(ctx)
		if err == nil || ctx.Err() != nil {
			// 正常返回只可能由 ctx/stop 触发。
			return
		}
		h.connected.Store(false)
		backoff = retryDelay(backoff, h.authenticated)
		h.owner.log.Warn("heavy pool connection lost, reconnecting",
			"pool_index", h.index, "error", err, "backoff_seconds", backoff.Seconds())
		select {
		case <-ctx.Done():
			return
		case <-h.stop:
			return
		case <-time.After(backoff):
		}
	}
}

func (h *heavyConn) connect(ctx context.Context) error {
	h.owner.cfgMu.RLock()
	cfg := h.owner.cfg
	host, port, token := h.owner.host, h.owner.port, h.owner.token
	h.owner.cfgMu.RUnlock()
	u := url.URL{Scheme: "ws", Host: fmt.Sprintf("%s:%d", host, port), Path: "/"}
	dialer := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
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
	conn.SetReadLimit(32 << 20)

	auth := map[string]any{"type": "auth", "token": token, "name": h.name, "version": cfg.Version,
		"author": "小七", "permissions": nodeEventPermissions(false)}
	h.writeMu.Lock()
	if err := conn.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
		h.writeMu.Unlock()
		return err
	}
	err = conn.WriteJSON(auth)
	h.writeMu.Unlock()
	if err != nil {
		return err
	}
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	var authReply struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}
	if err := conn.ReadJSON(&authReply); err != nil {
		return err
	}
	if authReply.Type != "auth_ok" {
		return fmt.Errorf("认证失败: %s", authReply.Message)
	}
	if err := conn.SetReadDeadline(time.Time{}); err != nil {
		return err
	}
	const pingInterval = 30 * time.Second
	const pongWait = 45 * time.Second
	_ = conn.SetReadDeadline(time.Now().Add(pongWait))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(pongWait)) })
	connDone := make(chan struct{})
	h.connMu.Lock()
	h.conn = conn
	h.connDone = connDone
	h.authenticated = true
	h.connected.Store(true)
	h.connMu.Unlock()
	defer func() {
		h.connMu.Lock()
		if h.conn == conn {
			h.conn = nil
			h.connDone = nil
			h.connected.Store(false)
		}
		close(connDone)
		h.connMu.Unlock()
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
			// 池连接只处理 action_result：事件帧一律忽略，避免与主连接重复处理。
			var frame actionResponse
			if json.Unmarshal(raw, &frame) != nil {
				continue
			}
			// Raw 字段为 json:"-"，不会被 Unmarshal 填充；必须像主连接读泵一样手动保留原始帧，
			// 否则上层 RawAction 取 reply.Raw 得到 nil，parsePetIdentity 解析空数据而稳定报 500。
			frame.Raw = json.RawMessage(raw)
			if frame.ID == "" {
				continue
			}
			h.pendingMu.Lock()
			waiter := h.pending[frame.ID]
			delete(h.pending, frame.ID)
			h.pendingMu.Unlock()
			if waiter != nil {
				waiter <- frame
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-h.stop:
			return nil
		case err := <-readErr:
			return err
		case <-ticker.C:
			h.writeMu.Lock()
			err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second))
			h.writeMu.Unlock()
			if err != nil {
				return err
			}
		}
	}
}

// action 在这条池连接上执行一个重型动作：先占本连接 8 槽之一，再发送并等待匹配回包。
func (h *heavyConn) action(ctx context.Context, actionName string, params map[string]any) (reply actionResponse, err error) {
	queued := time.Now()
	var admitted, slot, writing, written time.Time
	defer func() {
		h.owner.reportActionTiming(ctx, actionName, h.index, queued, admitted, slot, writing, written, err)
	}()
	if err := ctx.Err(); err != nil {
		return actionResponse{}, err
	}
	h.connMu.RLock()
	conn := h.conn
	connDone := h.connDone
	h.connMu.RUnlock()
	if conn == nil || connDone == nil {
		return actionResponse{}, ErrNotConnected
	}
	release, admissionErr := taskAdmission(ctx, connDone, h.backgroundSem, h.coreSem)
	if admissionErr != nil {
		return actionResponse{}, admissionErr
	}
	defer release()
	admitted = time.Now()
	select {
	case h.sem <- struct{}{}:
		defer func() { <-h.sem }()
	case <-ctx.Done():
		return actionResponse{}, ctx.Err()
	case <-connDone:
		return actionResponse{}, ErrNotConnected
	}
	slot = time.Now()
	if err := actionReady(ctx, connDone); err != nil {
		return actionResponse{}, err
	}
	id := strconv.FormatUint(atomic.AddUint64(&h.nextID, 1), 10)
	waiter := make(chan actionResponse, 1)
	h.pendingMu.Lock()
	h.pending[id] = waiter
	h.pendingMu.Unlock()
	defer func() {
		h.pendingMu.Lock()
		delete(h.pending, id)
		h.pendingMu.Unlock()
	}()
	if rawSelf, hasSelfID := params["self_id"]; hasSelfID {
		if _, hasProtocol := params["protocol_id"]; !hasProtocol {
			params["protocol_id"] = h.owner.resolveProtocolID(ctx, selfIDToInt64(rawSelf))
		}
	}
	request := map[string]any{"type": "action", "id": id, "action": actionName, "params": params}
	h.writeMu.Lock()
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
	h.writeMu.Unlock()
	if err == nil {
		written = time.Now()
	}
	if err != nil {
		if err == ErrActionNotSent {
			return actionResponse{}, err
		}
		h.owner.log.Error("heavy pool action write error", "pool_index", h.index, "action", actionName, "error", err)
		return actionResponse{}, err
	}
	select {
	case <-ctx.Done():
		h.owner.log.Error("heavy pool action timeout", "pool_index", h.index, "action", actionName, "id", id, "err", ctx.Err())
		return actionResponse{}, ctx.Err()
	case reply := <-waiter:
		return reply, nil
	case <-connDone:
		return actionResponse{}, ErrConnectionLost
	}
}

// startHeavyPool 建立并启动本节点的重型连接池（幂等）。
func (c *Client) startHeavyPool(ctx context.Context) {
	c.lifecycleMu.Lock()
	if len(c.heavyConns) > 0 {
		c.lifecycleMu.Unlock()
		return
	}
	conns := make([]*heavyConn, heavyPoolSize)
	for i := range conns {
		conns[i] = newHeavyConn(c, i)
	}
	c.heavyConns = conns
	c.lifecycleMu.Unlock()
	for _, hc := range conns {
		hc.start(ctx)
	}
}

func (c *Client) stopHeavyPool() {
	c.lifecycleMu.Lock()
	conns := c.heavyConns
	c.heavyConns = nil
	c.lifecycleMu.Unlock()
	for _, hc := range conns {
		hc.shutdown()
	}
}

// pickHeavyLane 返回在途最少的已连接池连接；没有可用池连接时返回 nil。
func (c *Client) pickHeavyLane() *heavyConn {
	return c.pickHeavyLaneForContext(context.Background())
}

func (c *Client) pickHeavyLaneForContext(ctx context.Context) *heavyConn {
	var best *heavyConn
	bestLoad := 1 << 30
	c.lifecycleMu.Lock()
	conns := c.heavyConns
	c.lifecycleMu.Unlock()
	for _, hc := range conns {
		if !hc.isConnected() {
			continue
		}
		load := actionLaneLoad(ctx, hc.sem, hc.backgroundSem, hc.coreSem)
		if load < bestLoad {
			bestLoad = load
			best = hc
		}
	}
	return best
}
