package nodes

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"agu/internal/acp"
	"agu/internal/executor"
	"agu/internal/providers"
)

const (
	defaultWSReadLimit  int64 = 32 << 20 // 32 MiB (accommodates base64 image payloads)
	defaultPingInterval       = 20 * time.Second
	defaultPongTimeout        = 60 * time.Second
	defaultWriteTimeout       = 15 * time.Second
	defaultCancelGrace        = 2 * time.Second
)

// OnlineNodeInfo describes the live runtime state of a connected remote node.
type OnlineNodeInfo struct {
	NodeID        string                  `json:"nodeId"`
	Name          string                  `json:"name"`
	OS            string                  `json:"os"`
	Arch          string                  `json:"arch"`
	Hostname      string                  `json:"hostname,omitempty"`
	Version       string                  `json:"version,omitempty"`
	BinarySHA256  string                  `json:"binarySha256,omitempty"`
	Engines       []executor.EngineStatus `json:"engines,omitempty"`
	DefaultEngine string                  `json:"defaultEngine,omitempty"`
	WorkspaceRoot string                  `json:"workspaceRoot,omitempty"`
	ProjectRoots  map[string]string       `json:"projectRoots,omitempty"`
	RunningTurns  int                     `json:"runningTurns"`
	ConnectedAt   time.Time               `json:"connectedAt"`
	LastSeenAt    time.Time               `json:"lastSeenAt"`
}

func cloneOnlineNodeInfo(in OnlineNodeInfo) OnlineNodeInfo {
	out := in
	if len(in.Engines) > 0 {
		out.Engines = make([]executor.EngineStatus, len(in.Engines))
		for i, eng := range in.Engines {
			e := eng
			if len(eng.Models) > 0 {
				e.Models = append([]providers.ModelOption(nil), eng.Models...)
			}
			out.Engines[i] = e
		}
	}
	if len(in.ProjectRoots) > 0 {
		out.ProjectRoots = make(map[string]string, len(in.ProjectRoots))
		for k, v := range in.ProjectRoots {
			out.ProjectRoots[k] = v
		}
	}
	return out
}

// HubHooks are optional callbacks fired by Hub on node lifecycle transitions.
// Hooks are always invoked without holding Hub locks.
type HubHooks struct {
	OnNodeHello      func(OnlineNodeInfo)
	OnNodeDisconnect func(nodeID string)
	// ResolveBinary optionally overrides binary lookup for remote self-update checks.
	ResolveBinary func(osName, arch string) BinaryMeta
}

// Hub manages active reverse-WebSocket connections from remote agu agents and
// dispatches remote executor turns over them.
type Hub struct {
	mu     sync.RWMutex
	nodes  map[string]*nodeConn
	hooks  HubHooks
	closed bool

	pingInterval time.Duration
	pongTimeout  time.Duration
	writeTimeout time.Duration
	cancelGrace  time.Duration
}

// NewHub creates a ready-to-use remote node WebSocket hub.
func NewHub(hooks HubHooks) *Hub {
	return &Hub{
		nodes:        make(map[string]*nodeConn),
		hooks:        hooks,
		pingInterval: defaultPingInterval,
		pongTimeout:  defaultPongTimeout,
		writeTimeout: defaultWriteTimeout,
		cancelGrace:  defaultCancelGrace,
	}
}

var wsUpgrader = websocket.Upgrader{
	ReadBufferSize:  64 * 1024,
	WriteBufferSize: 64 * 1024,
	CheckOrigin: func(r *http.Request) bool {
		return true
	},
}

type turnOutcome struct {
	result    executor.TurnResult
	err       error
	cancelled bool
}

type inflightTurn struct {
	turnID     string
	ctx        context.Context
	cb         executor.Callbacks
	doneCh     chan turnOutcome
	finishOnce sync.Once
}

func (it *inflightTurn) finish(out turnOutcome) {
	it.finishOnce.Do(func() {
		it.doneCh <- out
	})
}

type nodeConn struct {
	nodeID       string
	nodeName     string
	ws           *websocket.Conn
	writeTimeout time.Duration

	writeMu sync.Mutex

	infoMu sync.RWMutex
	info   OnlineNodeInfo

	turnsMu sync.Mutex
	turns   map[string]*inflightTurn
	closed  bool

	done      chan struct{}
	closeOnce sync.Once
}

func (nc *nodeConn) snapshot() OnlineNodeInfo {
	nc.infoMu.RLock()
	info := cloneOnlineNodeInfo(nc.info)
	nc.infoMu.RUnlock()
	return info
}

func (nc *nodeConn) touch() {
	nc.infoMu.Lock()
	nc.info.LastSeenAt = time.Now()
	nc.infoMu.Unlock()
}

func (nc *nodeConn) setRunningTurns(n int) {
	nc.infoMu.Lock()
	nc.info.RunningTurns = n
	nc.info.LastSeenAt = time.Now()
	nc.infoMu.Unlock()
}

func (nc *nodeConn) sendEnvelope(msgType, turnID, reqID string, payload any) error {
	select {
	case <-nc.done:
		return ErrNodeDisconnected
	default:
	}
	data, err := marshalEnvelope(msgType, turnID, reqID, payload)
	if err != nil {
		return err
	}
	nc.writeMu.Lock()
	defer nc.writeMu.Unlock()
	_ = nc.ws.SetWriteDeadline(time.Now().Add(nc.writeTimeout))
	return nc.ws.WriteMessage(websocket.TextMessage, data)
}

func (nc *nodeConn) sendPing() error {
	nc.writeMu.Lock()
	defer nc.writeMu.Unlock()
	_ = nc.ws.SetWriteDeadline(time.Now().Add(nc.writeTimeout))
	return nc.ws.WriteMessage(websocket.PingMessage, nil)
}

func (nc *nodeConn) sendPong() error {
	nc.writeMu.Lock()
	defer nc.writeMu.Unlock()
	_ = nc.ws.SetWriteDeadline(time.Now().Add(nc.writeTimeout))
	return nc.ws.WriteMessage(websocket.PongMessage, nil)
}

func (nc *nodeConn) registerTurn(it *inflightTurn) error {
	nc.turnsMu.Lock()
	if nc.closed {
		nc.turnsMu.Unlock()
		return ErrNodeOffline
	}
	nc.turns[it.turnID] = it
	running := len(nc.turns)
	nc.turnsMu.Unlock()
	nc.setRunningTurns(running)
	return nil
}

func (nc *nodeConn) removeTurn(turnID string) {
	nc.turnsMu.Lock()
	delete(nc.turns, turnID)
	running := len(nc.turns)
	nc.turnsMu.Unlock()
	nc.setRunningTurns(running)
}

func (nc *nodeConn) getTurn(turnID string) *inflightTurn {
	nc.turnsMu.Lock()
	it := nc.turns[turnID]
	nc.turnsMu.Unlock()
	return it
}

func (nc *nodeConn) popTurn(turnID string) *inflightTurn {
	nc.turnsMu.Lock()
	it := nc.turns[turnID]
	delete(nc.turns, turnID)
	running := len(nc.turns)
	nc.turnsMu.Unlock()
	nc.setRunningTurns(running)
	return it
}

func (nc *nodeConn) failAllTurns(err error) {
	nc.turnsMu.Lock()
	nc.closed = true
	pending := make([]*inflightTurn, 0, len(nc.turns))
	for id, it := range nc.turns {
		delete(nc.turns, id)
		pending = append(pending, it)
	}
	nc.turnsMu.Unlock()
	nc.setRunningTurns(0)
	for _, it := range pending {
		it.finish(turnOutcome{err: err})
	}
}

func (nc *nodeConn) closeWithError(err error) {
	nc.failAllTurns(err)
	nc.closeOnce.Do(func() {
		close(nc.done)
		nc.writeMu.Lock()
		_ = nc.ws.SetWriteDeadline(time.Now().Add(2 * time.Second))
		_ = nc.ws.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
		nc.writeMu.Unlock()
		_ = nc.ws.Close()
	})
}

// ServeWS upgrades an authenticated remote node HTTP request to a persistent
// bidirectional WebSocket session. It blocks until the connection closes.
func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request, nodeID, nodeName string) {
	h.mu.RLock()
	closed := h.closed
	h.mu.RUnlock()
	if closed {
		http.Error(w, "node hub closed", http.StatusServiceUnavailable)
		return
	}

	ws, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	now := time.Now()
	nc := &nodeConn{
		nodeID:       nodeID,
		nodeName:     strings.TrimSpace(nodeName),
		ws:           ws,
		writeTimeout: h.writeTimeout,
		info: OnlineNodeInfo{
			NodeID:      nodeID,
			Name:        firstNonEmptyStr(nodeName, nodeID),
			ConnectedAt: now,
			LastSeenAt:  now,
		},
		turns: make(map[string]*inflightTurn),
		done:  make(chan struct{}),
	}

	ws.SetReadLimit(defaultWSReadLimit)
	_ = ws.SetReadDeadline(time.Now().Add(h.pongTimeout))
	ws.SetPongHandler(func(string) error {
		_ = ws.SetReadDeadline(time.Now().Add(h.pongTimeout))
		nc.touch()
		return nil
	})
	ws.SetPingHandler(func(string) error {
		_ = ws.SetReadDeadline(time.Now().Add(h.pongTimeout))
		nc.touch()
		return nc.sendPong()
	})

	var replaced *nodeConn
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		_ = ws.Close()
		return
	}
	replaced = h.nodes[nodeID]
	h.nodes[nodeID] = nc
	h.mu.Unlock()

	if replaced != nil {
		replaced.closeWithError(errors.New("远程节点建立了新连接，旧连接已替换"))
	}

	// Periodic ping keepalive loop.
	go h.pingLoop(nc)

	// Block in readLoop until socket closes or errors.
	h.readLoop(nc)

	// Cleanup when readLoop terminates.
	h.mu.Lock()
	wasCurrent := h.nodes[nodeID] == nc
	if wasCurrent {
		delete(h.nodes, nodeID)
	}
	h.mu.Unlock()

	nc.closeWithError(ErrNodeDisconnected)
	if wasCurrent && h.hooks.OnNodeDisconnect != nil {
		h.hooks.OnNodeDisconnect(nodeID)
	}
}

func (h *Hub) pingLoop(nc *nodeConn) {
	ticker := time.NewTicker(h.pingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-nc.done:
			return
		case <-ticker.C:
			if err := nc.sendPing(); err != nil {
				nc.closeWithError(ErrNodeDisconnected)
				return
			}
		}
	}
}

func (h *Hub) readLoop(nc *nodeConn) {
	for {
		msgType, data, err := nc.ws.ReadMessage()
		if err != nil {
			return
		}
		_ = nc.ws.SetReadDeadline(time.Now().Add(h.pongTimeout))
		nc.touch()
		if msgType != websocket.TextMessage && msgType != websocket.BinaryMessage {
			continue
		}
		var env Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		h.handleEnvelope(nc, env)
	}
}

func (h *Hub) handleEnvelope(nc *nodeConn, env Envelope) {
	switch env.MsgType {
	case MsgHello:
		hello, err := unmarshalPayload[NodeHello](env.Payload)
		if err != nil {
			return
		}
		now := time.Now()
		nc.infoMu.Lock()
		nc.info.Name = firstNonEmptyStr(nc.nodeName, hello.Name, hello.Hostname, nc.nodeID)
		nc.info.OS = hello.OS
		nc.info.Arch = hello.Arch
		nc.info.Hostname = hello.Hostname
		nc.info.Version = hello.Version
		nc.info.BinarySHA256 = strings.TrimSpace(hello.BinarySHA256)
		if strings.TrimSpace(hello.DefaultEngine) != "" {
			nc.info.DefaultEngine = executor.NormalizeEngine(hello.DefaultEngine)
		} else {
			nc.info.DefaultEngine = ""
		}
		nc.info.Engines = append([]executor.EngineStatus(nil), hello.Engines...)
		nc.info.WorkspaceRoot = strings.TrimSpace(hello.WorkspaceRoot)
		if len(hello.ProjectRoots) > 0 {
			roots := make(map[string]string, len(hello.ProjectRoots))
			for k, v := range hello.ProjectRoots {
				roots[k] = v
			}
			nc.info.ProjectRoots = roots
		} else {
			nc.info.ProjectRoots = nil
		}
		nc.info.LastSeenAt = now
		snap := cloneOnlineNodeInfo(nc.info)
		nc.infoMu.Unlock()

		if h.hooks.OnNodeHello != nil {
			h.hooks.OnNodeHello(snap)
		}
		ack := HelloAck{
			NodeID:   snap.NodeID,
			NodeName: snap.Name,
		}
		if meta := h.ResolveBinary(snap.OS, snap.Arch); meta.Available && meta.SHA256 != "" {
			ack.TargetSHA256 = meta.SHA256
			if snap.BinarySHA256 != "" && !strings.EqualFold(meta.SHA256, snap.BinarySHA256) {
				ack.UpdateAvailable = true
			}
		}
		_ = nc.sendEnvelope(MsgHelloAck, "", env.RequestID, ack)

	case MsgHeartbeat:
		hb, err := unmarshalPayload[NodeHeartbeat](env.Payload)
		if err != nil {
			return
		}
		nc.setRunningTurns(hb.RunningTurns)

	case MsgPing:
		_ = nc.sendEnvelope(MsgPong, "", env.RequestID, nil)

	case MsgPong:
		// Read deadline and LastSeenAt already refreshed in readLoop.

	case MsgTurnSessionID:
		p, err := unmarshalPayload[TurnSessionIDPayload](env.Payload)
		if err != nil {
			return
		}
		turnID := firstNonEmptyStr(p.TurnID, env.TurnID)
		if it := nc.getTurn(turnID); it != nil && it.cb.OnSessionID != nil {
			it.cb.OnSessionID(p.SessionID)
		}

	case MsgTurnDelta:
		p, err := unmarshalPayload[TurnDeltaPayload](env.Payload)
		if err != nil {
			return
		}
		turnID := firstNonEmptyStr(p.TurnID, env.TurnID)
		it := nc.getTurn(turnID)
		if it == nil {
			return
		}
		switch p.Kind {
		case DeltaText:
			if it.cb.OnTextDelta != nil {
				it.cb.OnTextDelta(p.Text)
			}
		case DeltaThought:
			if it.cb.OnThoughtDelta != nil {
				it.cb.OnThoughtDelta(p.Text)
			}
		case DeltaTextReset:
			if it.cb.OnTextReset != nil {
				it.cb.OnTextReset()
			}
		case DeltaFocus:
			if it.cb.OnFocus != nil {
				it.cb.OnFocus(p.Text)
			}
		case DeltaStderr:
			if it.cb.OnStderr != nil {
				it.cb.OnStderr(p.Text)
			}
		}

	case MsgTurnTool:
		p, err := unmarshalPayload[TurnToolPayload](env.Payload)
		if err != nil {
			return
		}
		turnID := firstNonEmptyStr(p.TurnID, env.TurnID)
		if it := nc.getTurn(turnID); it != nil && it.cb.OnToolUpdate != nil {
			it.cb.OnToolUpdate(p.Update)
		}

	case MsgTurnPlan:
		p, err := unmarshalPayload[TurnPlanPayload](env.Payload)
		if err != nil {
			return
		}
		turnID := firstNonEmptyStr(p.TurnID, env.TurnID)
		if it := nc.getTurn(turnID); it != nil && it.cb.OnPlan != nil {
			it.cb.OnPlan(p.Entries)
		}

	case MsgTurnPermission:
		p, err := unmarshalPayload[TurnPermissionPayload](env.Payload)
		if err != nil {
			return
		}
		turnID := firstNonEmptyStr(p.TurnID, env.TurnID)
		permReqID := firstNonEmptyStr(p.PermReqID, env.RequestID)
		it := nc.getTurn(turnID)
		if it == nil {
			return
		}
		// Never block the WS readLoop waiting for user approval.
		go func(it *inflightTurn, turnID, permReqID string, req acp.PermissionRequest) {
			resp := acp.PermissionResponse{Cancelled: true}
			if it.cb.OnPermission != nil {
				permCtx, cancel := context.WithCancel(it.ctx)
				defer cancel()
				go func() {
					select {
					case <-nc.done:
						cancel()
					case <-permCtx.Done():
					}
				}()
				resp = it.cb.OnPermission(permCtx, req)
			}
			_ = nc.sendEnvelope(MsgPermissionReply, turnID, permReqID, PermissionReplyPayload{
				TurnID:    turnID,
				PermReqID: permReqID,
				Response:  resp,
			})
		}(it, turnID, permReqID, p.Request)

	case MsgTurnDone:
		p, err := unmarshalPayload[TurnDonePayload](env.Payload)
		if err != nil {
			return
		}
		turnID := firstNonEmptyStr(p.TurnID, env.TurnID)
		it := nc.popTurn(turnID)
		if it == nil {
			return
		}
		var turnErr error
		if p.Cancelled {
			if p.Error != "" {
				turnErr = fmt.Errorf("%w: %s", context.Canceled, p.Error)
			} else {
				turnErr = context.Canceled
			}
		} else if p.Error != "" {
			turnErr = errors.New(p.Error)
		}
		it.finish(turnOutcome{
			result:    p.Result,
			err:       turnErr,
			cancelled: p.Cancelled,
		})
	}
}

// IsOnline reports whether nodeID currently has an active WebSocket connection.
func (h *Hub) IsOnline(nodeID string) bool {
	h.mu.RLock()
	_, ok := h.nodes[nodeID]
	h.mu.RUnlock()
	return ok
}

// GetOnline returns a snapshot of the online node's runtime state.
func (h *Hub) GetOnline(nodeID string) (OnlineNodeInfo, bool) {
	h.mu.RLock()
	nc := h.nodes[nodeID]
	h.mu.RUnlock()
	if nc == nil {
		return OnlineNodeInfo{}, false
	}
	return nc.snapshot(), true
}

// ListOnline returns snapshots of all currently connected remote nodes sorted by NodeID.
func (h *Hub) ListOnline() []OnlineNodeInfo {
	h.mu.RLock()
	conns := make([]*nodeConn, 0, len(h.nodes))
	for _, nc := range h.nodes {
		conns = append(conns, nc)
	}
	h.mu.RUnlock()

	out := make([]OnlineNodeInfo, 0, len(conns))
	for _, nc := range conns {
		out = append(out, nc.snapshot())
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].NodeID < out[j].NodeID
	})
	return out
}

// Disconnect forcefully closes an online node's WebSocket session and fails its
// in-flight turns.
func (h *Hub) Disconnect(nodeID string) {
	h.mu.Lock()
	nc := h.nodes[nodeID]
	if nc != nil {
		delete(h.nodes, nodeID)
	}
	h.mu.Unlock()
	if nc != nil {
		nc.closeWithError(ErrNodeDisconnected)
		if h.hooks.OnNodeDisconnect != nil {
			h.hooks.OnNodeDisconnect(nodeID)
		}
	}
}

// Close closes the hub and disconnects every connected remote node.
func (h *Hub) Close() {
	h.mu.Lock()
	h.closed = true
	conns := make([]*nodeConn, 0, len(h.nodes))
	for id, nc := range h.nodes {
		delete(h.nodes, id)
		conns = append(conns, nc)
	}
	h.mu.Unlock()
	for _, nc := range conns {
		nc.closeWithError(ErrHubClosed)
	}
}

// RunTurn dispatches an executor.TurnRequest to an online remote node, streams
// all incremental callbacks back into cb, forwards permission prompts, and
// propagates cancellation or disconnects cleanly.
func (h *Hub) RunTurn(ctx context.Context, nodeID string, req executor.TurnRequest, cb executor.Callbacks) (executor.TurnResult, error) {
	if err := ctx.Err(); err != nil {
		return executor.TurnResult{}, err
	}

	h.mu.RLock()
	closed := h.closed
	nc := h.nodes[nodeID]
	h.mu.RUnlock()
	if closed {
		return executor.TurnResult{}, ErrHubClosed
	}
	if nc == nil {
		return executor.TurnResult{}, ErrNodeOffline
	}

	turnID := strings.TrimSpace(req.TurnID)
	if turnID == "" {
		turnID = newRandomID("turn")
		req.TurnID = turnID
	}

	it := &inflightTurn{
		turnID: turnID,
		ctx:    ctx,
		cb:     cb,
		doneCh: make(chan turnOutcome, 1),
	}
	if err := nc.registerTurn(it); err != nil {
		return executor.TurnResult{}, err
	}
	defer nc.removeTurn(turnID)

	if err := nc.sendEnvelope(MsgTurnStart, turnID, "", TurnStartPayload{
		TurnID:  turnID,
		Request: req,
	}); err != nil {
		return executor.TurnResult{}, fmt.Errorf("向远程节点发送任务失败: %w", err)
	}

	select {
	case out := <-it.doneCh:
		return out.result, out.err
	case <-ctx.Done():
		_ = nc.sendEnvelope(MsgTurnCancel, turnID, "", TurnCancelPayload{TurnID: turnID})
		timer := time.NewTimer(h.cancelGrace)
		defer timer.Stop()
		select {
		case out := <-it.doneCh:
			if out.cancelled {
				return out.result, ctx.Err()
			}
			if out.err != nil {
				return out.result, out.err
			}
			return out.result, nil
		case <-timer.C:
			return executor.TurnResult{}, ctx.Err()
		}
	}
}

// SetBinaryResolver overrides how the Hub resolves distributable agent binaries (mainly for tests).
func (h *Hub) SetBinaryResolver(fn func(osName, arch string) BinaryMeta) {
	h.mu.Lock()
	h.hooks.ResolveBinary = fn
	h.mu.Unlock()
}

// ResolveBinary returns the best distributable AGU binary metadata for (osName, arch).
func (h *Hub) ResolveBinary(osName, arch string) BinaryMeta {
	h.mu.RLock()
	fn := h.hooks.ResolveBinary
	h.mu.RUnlock()
	if fn != nil {
		return fn(osName, arch)
	}
	return ResolveHubBinary(osName, arch)
}

// RequestNodeUpdate pushes a `node.update` command to an online remote node if a
// newer matching binary is available on the Hub.
func (h *Hub) RequestNodeUpdate(nodeID string) (BinaryMeta, error) {
	h.mu.RLock()
	nc := h.nodes[nodeID]
	closed := h.closed
	h.mu.RUnlock()
	if closed {
		return BinaryMeta{}, ErrHubClosed
	}
	if nc == nil {
		return BinaryMeta{}, ErrNodeOffline
	}
	snap := nc.snapshot()
	meta := h.ResolveBinary(snap.OS, snap.Arch)
	if !meta.Available || meta.SHA256 == "" {
		return meta, fmt.Errorf("主控端未找到适配 %s/%s 的 agu 二进制包（可在主控 bin/ 目录放置 agu-%s-%s）",
			firstNonEmptyStr(snap.OS, "?"), firstNonEmptyStr(snap.Arch, "?"),
			firstNonEmptyStr(snap.OS, "linux"), firstNonEmptyStr(snap.Arch, "amd64"))
	}
	if snap.BinarySHA256 != "" && strings.EqualFold(snap.BinarySHA256, meta.SHA256) {
		return meta, nil
	}
	if err := nc.sendEnvelope(MsgNodeUpdate, "", newRandomID("upd"), NodeUpdatePayload{
		TargetSHA256: meta.SHA256,
	}); err != nil {
		return meta, fmt.Errorf("下发更新指令失败: %w", err)
	}
	return meta, nil
}

func newRandomID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
