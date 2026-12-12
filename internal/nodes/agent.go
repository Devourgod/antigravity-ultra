package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"agu/internal/acp"
	"agu/internal/executor"
)

const (
	defaultAgentHeartbeat   = 20 * time.Second
	defaultAgentReadTimeout = 60 * time.Second
	defaultAgentMinBackoff  = 1 * time.Second
	defaultAgentMaxBackoff  = 15 * time.Second
	maxAttachmentBytes      = 256 << 20 // 256 MiB safety cap per attachment download
)

// AgentConfig configures a remote AGU worker agent that maintains a persistent
// reverse-WebSocket connection to the central AGU Hub.
type AgentConfig struct {
	ServerURL       string
	Token           string
	Name            string
	DefaultEngine   string
	WorkspaceRoot   string
	AgyBin          string
	ClaudeBin       string
	CodexBin        string
	GeminiBin       string
	ClaudeConfigDir string
	Version           string
	ProjectRoots      map[string]string
	DisableAutoUpdate bool
	Runner            func(context.Context, executor.TurnRequest, executor.Callbacks) (executor.TurnResult, error) // optional override for tests, defaults to executor.RunTurn

	// Optional overrides for logging, testing, and engine detection.
	Logger            func(format string, args ...any)
	HeartbeatInterval time.Duration
	InitialBackoff    time.Duration
	MaxBackoff        time.Duration
	DetectEngines     func(ctx context.Context, agyBin, claudeBin, geminiBin string) []executor.EngineStatus
	BinarySHA256      string                                            // optional override for tests
	SelfUpdateHook    func(ctx context.Context, targetSHA string) error // optional override for tests
}

type updateTracker struct {
	mu        sync.Mutex
	failedSHA string
}

func (u *updateTracker) getFailed() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.failedSHA
}

func (u *updateTracker) setFailed(sha string) {
	u.mu.Lock()
	u.failedSHA = strings.ToLower(strings.TrimSpace(sha))
	u.mu.Unlock()
}

func (u *updateTracker) clearFailed() {
	u.mu.Lock()
	u.failedSHA = ""
	u.mu.Unlock()
}

// RunAgent connects to the AGU Hub over reverse WebSocket, announces local engine
// capabilities, executes dispatched turns locally, and automatically reconnects
// with exponential backoff (1s -> 15s) until ctx is cancelled.
func RunAgent(ctx context.Context, cfg AgentConfig) error {
	httpBase, wsURL, err := normalizeServerURLs(cfg.ServerURL)
	if err != nil {
		return err
	}
	token := strings.TrimSpace(cfg.Token)
	if token == "" {
		return errors.New("缺少节点令牌（请通过 --token 或环境变量 AGU_NODE_TOKEN 指定）")
	}

	logf := cfg.Logger
	if logf == nil {
		logf = log.Printf
	}
	heartbeatInterval := cfg.HeartbeatInterval
	if heartbeatInterval <= 0 {
		heartbeatInterval = defaultAgentHeartbeat
	}
	minBackoff := cfg.InitialBackoff
	if minBackoff <= 0 {
		minBackoff = defaultAgentMinBackoff
	}
	maxBackoff := cfg.MaxBackoff
	if maxBackoff <= 0 {
		maxBackoff = defaultAgentMaxBackoff
	}
	if maxBackoff < minBackoff {
		maxBackoff = minBackoff
	}

	selfSHA := strings.TrimSpace(cfg.BinarySHA256)
	if cfg.Runner == nil && cfg.SelfUpdateHook == nil {
		if exePath, exeErr := SelfExecutablePath(); exeErr == nil && !isGoTestBinary(exePath) {
			CleanupOldBinary(exePath)
			if selfSHA == "" {
				if sum, _, sumErr := FileSHA256(exePath); sumErr == nil {
					selfSHA = sum
				}
			}
			if os.Getenv("AGU_AGENT_UPDATED") == "1" && selfSHA != "" {
				logf("[agu-agent] 自更新完成，当前已运行最新二进制 (sha256=%s)", shortSHA(selfSHA))
			}
		}
	}

	tracker := &updateTracker{}
	backoff := minBackoff
	attempt := 0
	for {
		if ctx.Err() != nil {
			return nil
		}
		attempt++
		connected, updatedExit, err := runAgentOnce(ctx, cfg, httpBase, wsURL, token, selfSHA, tracker, heartbeatInterval, logf)
		if updatedExit || ctx.Err() != nil {
			return nil
		}
		if connected {
			backoff = minBackoff
		}
		if err != nil {
			logf("[agu-agent] 连接中断（第 %d 次）: %v；将在 %s 后重连...", attempt, err, backoff)
		} else {
			logf("[agu-agent] 连接已关闭；将在 %s 后重连...", backoff)
		}

		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}

func normalizeServerURLs(raw string) (httpBase string, wsURL string, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", errors.New("缺少中心节点地址（请通过 --server 或环境变量 AGU_SERVER 指定）")
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", "", fmt.Errorf("无效的服务地址 %q: %w", raw, err)
	}
	if u.Host == "" {
		return "", "", fmt.Errorf("服务地址缺少主机名: %q", raw)
	}

	var httpScheme, wsScheme string
	switch strings.ToLower(u.Scheme) {
	case "http":
		httpScheme, wsScheme = "http", "ws"
	case "https":
		httpScheme, wsScheme = "https", "wss"
	case "ws":
		httpScheme, wsScheme = "http", "ws"
	case "wss":
		httpScheme, wsScheme = "https", "wss"
	default:
		return "", "", fmt.Errorf("不支持的地址协议 %q（请使用 http:// 或 https://）", u.Scheme)
	}

	basePath := strings.TrimRight(u.Path, "/")
	basePath = strings.TrimSuffix(basePath, "/api/nodes/ws")

	hu := *u
	hu.Scheme = httpScheme
	hu.Path = basePath
	hu.RawQuery = ""
	hu.Fragment = ""

	wu := *u
	wu.Scheme = wsScheme
	wu.Path = basePath + "/api/nodes/ws"
	wu.RawQuery = ""
	wu.Fragment = ""

	return strings.TrimRight(hu.String(), "/"), wu.String(), nil
}

type agentSession struct {
	cfg      AgentConfig
	httpBase string
	token    string
	logf     func(string, ...any)

	ws      *websocket.Conn
	writeMu sync.Mutex

	defaultEngine string
	selfSHA       string
	tracker       *updateTracker
	httpClient    *http.Client

	turnsMu     sync.Mutex
	activeTurns map[string]context.CancelFunc

	updateMu         sync.Mutex
	updating         bool
	pendingUpdateSHA string
	updatedRestart   atomic.Bool
	updateWG         sync.WaitGroup

	permsMu      sync.Mutex
	pendingPerms map[string]chan acp.PermissionResponse
	permSeq      atomic.Int64

	done      chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup
}

func (s *agentSession) sendEnvelope(msgType, turnID, reqID string, payload any) error {
	data, err := marshalEnvelope(msgType, turnID, reqID, payload)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = s.ws.SetWriteDeadline(time.Now().Add(defaultWriteTimeout))
	return s.ws.WriteMessage(websocket.TextMessage, data)
}

func (s *agentSession) sendPong() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = s.ws.SetWriteDeadline(time.Now().Add(defaultWriteTimeout))
	return s.ws.WriteMessage(websocket.PongMessage, nil)
}

func (s *agentSession) closeWS() {
	s.closeOnce.Do(func() {
		s.writeMu.Lock()
		_ = s.ws.SetWriteDeadline(time.Now().Add(2 * time.Second))
		_ = s.ws.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
		s.writeMu.Unlock()
		_ = s.ws.Close()
	})
}

func (s *agentSession) runningCount() int {
	s.turnsMu.Lock()
	n := len(s.activeTurns)
	s.turnsMu.Unlock()
	return n
}

func runAgentOnce(
	ctx context.Context,
	cfg AgentConfig,
	httpBase, wsURL, token, selfSHA string,
	tracker *updateTracker,
	heartbeatInterval time.Duration,
	logf func(string, ...any),
) (bool, bool, error) {
	headers := http.Header{}
	headers.Set(NodeTokenHeader, token)

	dialer := websocket.Dialer{
		HandshakeTimeout: 15 * time.Second,
		Proxy:            http.ProxyFromEnvironment,
	}
	ws, resp, err := dialer.DialContext(ctx, wsURL, headers)
	if err != nil {
		if resp != nil {
			defer resp.Body.Close()
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				return false, false, fmt.Errorf("认证失败 (HTTP %d)，请确认节点令牌是否正确或未重置: %s", resp.StatusCode, strings.TrimSpace(string(body)))
			}
			return false, false, fmt.Errorf("握手失败 (HTTP %d): %v %s", resp.StatusCode, err, strings.TrimSpace(string(body)))
		}
		return false, false, fmt.Errorf("无法连接中心节点 %s: %w", wsURL, err)
	}

	detectCtx, cancelDetect := context.WithTimeout(ctx, 10*time.Second)
	var engines []executor.EngineStatus
	if cfg.DetectEngines != nil {
		engines = cfg.DetectEngines(detectCtx, cfg.AgyBin, cfg.ClaudeBin, cfg.GeminiBin)
	} else {
		engines = executor.DetectEnginesWithCodex(detectCtx, cfg.AgyBin, cfg.ClaudeBin, cfg.CodexBin, cfg.GeminiBin)
	}
	cancelDetect()

	hostname, _ := os.Hostname()
	nodeName := firstNonEmptyStr(cfg.Name, hostname)
	defaultEngine := ""
	if strings.TrimSpace(cfg.DefaultEngine) != "" {
		defaultEngine = executor.NormalizeEngine(cfg.DefaultEngine)
	} else {
		for _, eng := range engines {
			if eng.Available {
				defaultEngine = eng.Engine
				break
			}
		}
	}

	sessCtx, cancelSess := context.WithCancel(ctx)
	sess := &agentSession{
		cfg:           cfg,
		httpBase:      httpBase,
		token:         token,
		logf:          logf,
		ws:            ws,
		defaultEngine: defaultEngine,
		selfSHA:       selfSHA,
		tracker:       tracker,
		httpClient:    &http.Client{Timeout: 5 * time.Minute},
		activeTurns:   make(map[string]context.CancelFunc),
		pendingPerms:  make(map[string]chan acp.PermissionResponse),
		done:          make(chan struct{}),
	}

	ws.SetReadLimit(defaultWSReadLimit)
	_ = ws.SetReadDeadline(time.Now().Add(defaultAgentReadTimeout))
	ws.SetPingHandler(func(string) error {
		_ = ws.SetReadDeadline(time.Now().Add(defaultAgentReadTimeout))
		return sess.sendPong()
	})
	ws.SetPongHandler(func(string) error {
		_ = ws.SetReadDeadline(time.Now().Add(defaultAgentReadTimeout))
		return nil
	})

	defer func() {
		close(sess.done)
		cancelSess()
		sess.closeWS()
		// Give active turn goroutines a brief grace period to observe cancel and clean up temp dirs.
		waitDone := make(chan struct{})
		go func() {
			sess.wg.Wait()
			close(waitDone)
		}()
		select {
		case <-waitDone:
		case <-time.After(3 * time.Second):
		}
	}()

	// Unblock ws.ReadMessage promptly when caller cancels ctx.
	go func() {
		select {
		case <-ctx.Done():
			sess.closeWS()
		case <-sess.done:
		}
	}()

	// Announce local capabilities via hello.
	var rootsCopy map[string]string
	if len(cfg.ProjectRoots) > 0 {
		rootsCopy = make(map[string]string, len(cfg.ProjectRoots))
		for k, v := range cfg.ProjectRoots {
			rootsCopy[k] = v
		}
	}
	hello := NodeHello{
		Name:          nodeName,
		OS:            runtime.GOOS,
		Arch:          runtime.GOARCH,
		Hostname:      hostname,
		Version:       cfg.Version,
		BinarySHA256:  selfSHA,
		Engines:       engines,
		DefaultEngine: defaultEngine,
		WorkspaceRoot: strings.TrimSpace(cfg.WorkspaceRoot),
		ProjectRoots:  rootsCopy,
	}
	if err := sess.sendEnvelope(MsgHello, "", newRandomID("hello"), hello); err != nil {
		return false, false, fmt.Errorf("发送节点注册消息失败: %w", err)
	}

	// Periodic heartbeat loop.
	go func() {
		ticker := time.NewTicker(heartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-sess.done:
				return
			case <-ticker.C:
				if err := sess.sendEnvelope(MsgHeartbeat, "", "", NodeHeartbeat{
					RunningTurns: sess.runningCount(),
				}); err != nil {
					sess.closeWS()
					return
				}
			}
		}
	}()

	connected := false
	for {
		msgType, data, err := ws.ReadMessage()
		if err != nil {
			if sess.updatedRestart.Load() {
				// Wait until performSelfUpdate finishes binary swap & spawning the new process
				// so main() never exits before the replacement process is launched!
				sess.updateWG.Wait()
				if sess.updatedRestart.Load() {
					return connected, true, nil
				}
			}
			return connected, false, err
		}
		_ = ws.SetReadDeadline(time.Now().Add(defaultAgentReadTimeout))
		if msgType != websocket.TextMessage && msgType != websocket.BinaryMessage {
			continue
		}
		var env Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}

		switch env.MsgType {
		case MsgHelloAck:
			ack, err := unmarshalPayload[HelloAck](env.Payload)
			if err == nil {
				connected = true
				logf("[agu-agent] 已在线接入中心节点: %s | 节点ID: %s | 名称: %s | 引擎: %s",
					httpBase, ack.NodeID, firstNonEmptyStr(ack.NodeName, nodeName), formatEnginesSummary(engines))
				if ack.UpdateAvailable && strings.TrimSpace(ack.TargetSHA256) != "" {
					sess.requestSelfUpdate(sessCtx, ack.TargetSHA256, false)
				}
			}

		case MsgNodeUpdate:
			p, err := unmarshalPayload[NodeUpdatePayload](env.Payload)
			if err == nil && strings.TrimSpace(p.TargetSHA256) != "" {
				sess.requestSelfUpdate(sessCtx, p.TargetSHA256, true)
			}

		case MsgPing:
			_ = sess.sendEnvelope(MsgPong, "", env.RequestID, nil)

		case MsgPong:
			// Deadline already refreshed.

		case MsgTurnStart:
			p, err := unmarshalPayload[TurnStartPayload](env.Payload)
			if err != nil {
				continue
			}
			turnID := firstNonEmptyStr(p.TurnID, env.TurnID, p.Request.TurnID)
			if turnID == "" {
				continue
			}
			p.TurnID = turnID
			p.Request.TurnID = turnID
			sess.wg.Add(1)
			go func(payload TurnStartPayload) {
				defer sess.wg.Done()
				sess.handleTurnStart(sessCtx, payload)
			}(p)

		case MsgTurnCancel:
			p, err := unmarshalPayload[TurnCancelPayload](env.Payload)
			if err != nil {
				continue
			}
			turnID := firstNonEmptyStr(p.TurnID, env.TurnID)
			sess.cancelTurn(turnID)

		case MsgPermissionReply:
			p, err := unmarshalPayload[PermissionReplyPayload](env.Payload)
			if err != nil {
				continue
			}
			permReqID := firstNonEmptyStr(p.PermReqID, env.RequestID)
			sess.deliverPermissionReply(permReqID, p.Response)
		}
	}
}

func (s *agentSession) cancelTurn(turnID string) {
	s.turnsMu.Lock()
	cancel := s.activeTurns[turnID]
	s.turnsMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *agentSession) deliverPermissionReply(permReqID string, resp acp.PermissionResponse) {
	s.permsMu.Lock()
	ch := s.pendingPerms[permReqID]
	if ch != nil {
		delete(s.pendingPerms, permReqID)
	}
	s.permsMu.Unlock()
	if ch != nil {
		select {
		case ch <- resp:
		default:
		}
	}
}

func (s *agentSession) handleTurnStart(sessCtx context.Context, payload TurnStartPayload) {
	turnID := payload.TurnID
	req := payload.Request

	turnCtx, turnCancel := context.WithCancel(sessCtx)
	s.turnsMu.Lock()
	s.activeTurns[turnID] = turnCancel
	s.turnsMu.Unlock()
	defer func() {
		turnCancel()
		s.turnsMu.Lock()
		delete(s.activeTurns, turnID)
		remaining := len(s.activeTurns)
		s.turnsMu.Unlock()
		if remaining == 0 {
			s.triggerPendingUpdateIfIdle(sessCtx)
		}
	}()

	// Ensure working directory exists on this node when auto-derived from WorkspaceRoot.
	if workDir := strings.TrimSpace(req.WorkDir); workDir != "" {
		if req.AutoCreateDir {
			if info, statErr := os.Stat(workDir); statErr != nil {
				if os.IsNotExist(statErr) {
					if mkErr := os.MkdirAll(workDir, 0o755); mkErr != nil {
						s.sendTurnError(turnID, fmt.Errorf("自动创建项目工作目录 %s 失败: %w", workDir, mkErr), false)
						return
					}
					s.logf("[agu-agent] 自动创建项目工作目录: %s", workDir)
				} else {
					s.sendTurnError(turnID, fmt.Errorf("无法访问远程工作目录 %s: %w", workDir, statErr), false)
					return
				}
			} else if !info.IsDir() {
				s.sendTurnError(turnID, fmt.Errorf("远程工作路径不是目录: %s", workDir), false)
				return
			}
		} else if s.cfg.Runner == nil {
			if info, statErr := os.Stat(workDir); statErr != nil {
				if os.IsNotExist(statErr) {
					s.sendTurnError(turnID, fmt.Errorf("远程工作目录不存在: %s（请先创建该目录，或在节点设置中配置默认总目录以自动创建）", workDir), false)
					return
				}
			} else if !info.IsDir() {
				s.sendTurnError(turnID, fmt.Errorf("远程工作路径不是目录: %s", workDir), false)
				return
			}
		}
	}

	// Download non-image attachments from Hub into an ephemeral temp dir.
	var tmpDir string
	if len(req.Attachments) > 0 {
		atts := append([]executor.AttachmentInput(nil), req.Attachments...)
		for i := range atts {
			if atts[i].IsImage || strings.TrimSpace(atts[i].ID) == "" {
				continue
			}
			if tmpDir == "" {
				dir, err := os.MkdirTemp("", "agu-node-att-*")
				if err != nil {
					s.sendTurnError(turnID, fmt.Errorf("创建临时附件目录失败: %w", err), false)
					return
				}
				tmpDir = dir
				defer os.RemoveAll(tmpDir)
			}
			dst, err := s.downloadAttachment(turnCtx, tmpDir, i, atts[i])
			if err != nil {
				s.sendTurnError(turnID, fmt.Errorf("下载附件 %s 失败: %w", firstNonEmptyStr(atts[i].Name, atts[i].ID), err), turnCtx.Err() != nil)
				return
			}
			atts[i].LocalPath = dst
		}
		req.Attachments = atts
	}

	// Configure remote MCP bridge pointing back to the Hub using the node token.
	req.MCPServerURL = s.httpBase
	req.MCPToken = s.token
	req.MCPTokenHeader = NodeTokenHeader
	req.MCPCommand = resolveSelfExecutable()

	// Apply local binary / config overrides and protect against cross-OS Hub paths.
	if strings.TrimSpace(req.Engine) == "" && s.defaultEngine != "" {
		req.Engine = s.defaultEngine
	}
	switch executor.NormalizeEngine(req.Engine) {
	case executor.EngineAgy:
		if strings.TrimSpace(s.cfg.AgyBin) != "" {
			req.Binary = s.cfg.AgyBin
		} else if strings.ContainsAny(req.Binary, `/\`) {
			req.Binary = ""
		}
	case executor.EngineClaude:
		if strings.TrimSpace(s.cfg.ClaudeBin) != "" {
			req.Binary = s.cfg.ClaudeBin
		} else if strings.ContainsAny(req.Binary, `/\`) {
			req.Binary = ""
		}
	case executor.EngineCodex:
		if strings.TrimSpace(s.cfg.CodexBin) != "" {
			req.Binary = s.cfg.CodexBin
		} else if strings.ContainsAny(req.Binary, `/\`) {
			req.Binary = ""
		}
	case executor.EngineGeminiCLI:
		if strings.TrimSpace(s.cfg.GeminiBin) != "" {
			req.Binary = s.cfg.GeminiBin
		} else if strings.ContainsAny(req.Binary, `/\`) {
			req.Binary = ""
		}
	}
	if strings.TrimSpace(s.cfg.ClaudeConfigDir) != "" {
		req.ClaudeConfigDir = s.cfg.ClaudeConfigDir
	}

	cb := executor.Callbacks{
		OnSessionID: func(sid string) {
			_ = s.sendEnvelope(MsgTurnSessionID, turnID, "", TurnSessionIDPayload{
				TurnID:    turnID,
				SessionID: sid,
			})
		},
		OnTextDelta: func(text string) {
			_ = s.sendEnvelope(MsgTurnDelta, turnID, "", TurnDeltaPayload{
				TurnID: turnID,
				Kind:   DeltaText,
				Text:   text,
			})
		},
		OnThoughtDelta: func(text string) {
			_ = s.sendEnvelope(MsgTurnDelta, turnID, "", TurnDeltaPayload{
				TurnID: turnID,
				Kind:   DeltaThought,
				Text:   text,
			})
		},
		OnTextReset: func() {
			_ = s.sendEnvelope(MsgTurnDelta, turnID, "", TurnDeltaPayload{
				TurnID: turnID,
				Kind:   DeltaTextReset,
			})
		},
		OnToolUpdate: func(u acp.ToolUpdate) {
			_ = s.sendEnvelope(MsgTurnTool, turnID, "", TurnToolPayload{
				TurnID: turnID,
				Update: u,
			})
		},
		OnPlan: func(entries []acp.PlanEntry) {
			_ = s.sendEnvelope(MsgTurnPlan, turnID, "", TurnPlanPayload{
				TurnID:  turnID,
				Entries: entries,
			})
		},
		OnFocus: func(text string) {
			_ = s.sendEnvelope(MsgTurnDelta, turnID, "", TurnDeltaPayload{
				TurnID: turnID,
				Kind:   DeltaFocus,
				Text:   text,
			})
		},
		OnStderr: func(line string) {
			_ = s.sendEnvelope(MsgTurnDelta, turnID, "", TurnDeltaPayload{
				TurnID: turnID,
				Kind:   DeltaStderr,
				Text:   line,
			})
		},
		OnPermission: func(pCtx context.Context, permReq acp.PermissionRequest) acp.PermissionResponse {
			permReqID := fmt.Sprintf("perm_%d_%s", s.permSeq.Add(1), newRandomID("r"))
			ch := make(chan acp.PermissionResponse, 1)
			s.permsMu.Lock()
			s.pendingPerms[permReqID] = ch
			s.permsMu.Unlock()
			defer func() {
				s.permsMu.Lock()
				delete(s.pendingPerms, permReqID)
				s.permsMu.Unlock()
			}()

			if err := s.sendEnvelope(MsgTurnPermission, turnID, permReqID, TurnPermissionPayload{
				TurnID:    turnID,
				PermReqID: permReqID,
				Request:   permReq,
			}); err != nil {
				return acp.PermissionResponse{Cancelled: true}
			}

			select {
			case resp := <-ch:
				return resp
			case <-pCtx.Done():
				return acp.PermissionResponse{Cancelled: true}
			case <-turnCtx.Done():
				return acp.PermissionResponse{Cancelled: true}
			}
		},
	}

	runner := s.cfg.Runner
	if runner == nil {
		runner = executor.RunTurn
	}

	res, err := runner(turnCtx, req, cb)
	done := TurnDonePayload{
		TurnID: turnID,
		Result: res,
	}
	if err != nil {
		done.Error = err.Error()
		if errors.Is(err, context.Canceled) || turnCtx.Err() != nil {
			done.Cancelled = true
		}
	}
	_ = s.sendEnvelope(MsgTurnDone, turnID, "", done)
}

func (s *agentSession) sendTurnError(turnID string, err error, cancelled bool) {
	_ = s.sendEnvelope(MsgTurnDone, turnID, "", TurnDonePayload{
		TurnID:    turnID,
		Error:     err.Error(),
		Cancelled: cancelled,
	})
}

func (s *agentSession) downloadAttachment(ctx context.Context, tmpDir string, idx int, att executor.AttachmentInput) (string, error) {
	dlURL := s.httpBase + "/api/uploads/" + url.PathEscape(strings.TrimSpace(att.ID))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return "", err
	}
	httpReq.Header.Set(NodeTokenHeader, s.token)

	resp, err := s.httpClient.Do(httpReq)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return "", fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
	}

	safeName := filepath.Base(strings.ReplaceAll(strings.TrimSpace(att.Name), "\\", "/"))
	if safeName == "" || safeName == "." || safeName == ".." || safeName == string(filepath.Separator) {
		safeName = strings.TrimSpace(att.ID)
	}
	subDir := filepath.Join(tmpDir, fmt.Sprintf("%d", idx))
	if err := os.MkdirAll(subDir, 0o700); err != nil {
		return "", err
	}
	dstPath := filepath.Join(subDir, safeName)
	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	_, copyErr := io.Copy(f, io.LimitReader(resp.Body, maxAttachmentBytes))
	closeErr := f.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	return dstPath, nil
}

func (s *agentSession) requestSelfUpdate(sessCtx context.Context, targetSHA string, manual bool) {
	targetSHA = strings.ToLower(strings.TrimSpace(targetSHA))
	if targetSHA == "" {
		return
	}
	if !manual && s.cfg.DisableAutoUpdate {
		return
	}
	if s.selfSHA != "" && strings.EqualFold(s.selfSHA, targetSHA) {
		if manual {
			s.logf("[agu-agent] 当前已是最新版本 (sha256=%s)，无需更新。", shortSHA(s.selfSHA))
		}
		return
	}
	if manual && s.tracker != nil {
		s.tracker.clearFailed()
	}
	if !manual && s.tracker != nil && strings.EqualFold(s.tracker.getFailed(), targetSHA) {
		return
	}

	s.updateMu.Lock()
	if s.updating {
		s.pendingUpdateSHA = targetSHA
		s.updateMu.Unlock()
		return
	}
	if running := s.runningCount(); running > 0 {
		s.pendingUpdateSHA = targetSHA
		s.updateMu.Unlock()
		s.logf("[agu-agent] 检测到新版本 (%s)，等待当前 %d 个运行中任务完成后自动更新...", shortSHA(targetSHA), running)
		return
	}
	s.updating = true
	s.pendingUpdateSHA = ""
	s.updateMu.Unlock()

	s.updateWG.Add(1)
	go func() {
		defer s.updateWG.Done()
		s.performSelfUpdate(sessCtx, targetSHA)
	}()
}

func (s *agentSession) triggerPendingUpdateIfIdle(sessCtx context.Context) {
	s.updateMu.Lock()
	if s.updating || s.pendingUpdateSHA == "" || s.runningCount() > 0 {
		s.updateMu.Unlock()
		return
	}
	targetSHA := s.pendingUpdateSHA
	s.pendingUpdateSHA = ""
	s.updating = true
	s.updateMu.Unlock()

	s.updateWG.Add(1)
	go func() {
		defer s.updateWG.Done()
		s.performSelfUpdate(sessCtx, targetSHA)
	}()
}

func (s *agentSession) performSelfUpdate(sessCtx context.Context, targetSHA string) {
	finishFailure := func(err error) {
		if s.tracker != nil {
			s.tracker.setFailed(targetSHA)
		}
		s.logf("[agu-agent] 自动更新失败（保持当前版本继续运行）: %v", err)
		s.updateMu.Lock()
		s.updating = false
		s.updateMu.Unlock()
	}

	if s.cfg.SelfUpdateHook != nil {
		if err := s.cfg.SelfUpdateHook(sessCtx, targetSHA); err != nil {
			finishFailure(err)
			return
		}
		s.updatedRestart.Store(true)
		s.closeWS()
		return
	}

	exePath, err := SelfExecutablePath()
	if err != nil {
		finishFailure(err)
		return
	}
	if isGoTestBinary(exePath) {
		s.updateMu.Lock()
		s.updating = false
		s.updateMu.Unlock()
		return
	}

	s.logf("[agu-agent] 发现主控端新版本 (%s -> %s)，正在下载并校验...", shortSHA(s.selfSHA), shortSHA(targetSHA))
	newPath := exePath + ".new"
	dlCtx, cancel := context.WithTimeout(sessCtx, 3*time.Minute)
	err = DownloadAndVerifyBinary(dlCtx, s.httpClient, s.httpBase, s.token, runtime.GOOS, runtime.GOARCH, targetSHA, newPath)
	cancel()
	if err != nil {
		finishFailure(err)
		return
	}

	// Re-check idle status before touching the binary so an active turn is never disrupted.
	if running := s.runningCount(); running > 0 {
		_ = os.Remove(newPath)
		s.updateMu.Lock()
		s.updating = false
		s.pendingUpdateSHA = targetSHA
		s.updateMu.Unlock()
		s.logf("[agu-agent] 下载完成但当前有 %d 个任务在执行，待任务结束后再重启更新。", running)
		return
	}

	s.logf("[agu-agent] 新版本 SHA-256 校验通过 (%s)，正在原子替换并重启...", shortSHA(targetSHA))
	s.updatedRestart.Store(true)
	s.closeWS()

	newPID, err := ApplyBinarySwapAndRestart(exePath, newPath, os.Args[1:])
	if err != nil {
		s.updatedRestart.Store(false)
		_ = os.Remove(newPath)
		finishFailure(err)
		return
	}
	s.logf("[agu-agent] 新版进程已拉起 (PID=%d)，旧进程即将退出。", newPID)
}

func resolveSelfExecutable() string {
	if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
		return exe
	}
	return "agu"
}

func formatEnginesSummary(engines []executor.EngineStatus) string {
	if len(engines) == 0 {
		return "无"
	}
	parts := make([]string, 0, len(engines))
	for _, e := range engines {
		mark := "✗"
		if e.Available {
			mark = "✓"
		}
		parts = append(parts, fmt.Sprintf("%s(%s)", e.Engine, mark))
	}
	return strings.Join(parts, ", ")
}
