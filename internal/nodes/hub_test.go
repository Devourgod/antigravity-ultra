package nodes

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agu/internal/acp"
	"agu/internal/executor"
	"agu/internal/providers"
)

func testFakeEngines(_ context.Context, _, _, _ string) []executor.EngineStatus {
	return []executor.EngineStatus{
		{
			Engine:    executor.EngineAgy,
			Available: true,
			Binary:    "agy",
			Models:    []providers.ModelOption{{ID: "gemini-2.5-pro", Name: "Gemini 2.5 Pro"}},
		},
		{
			Engine:    executor.EngineClaude,
			Available: true,
			Binary:    "claude",
			Models:    []providers.ModelOption{{ID: "claude-sonnet-4-6", Name: "Claude Sonnet 4.6"}},
		},
	}
}

func startTestNodeServer(t *testing.T, hub *Hub, nodeID, nodeName, expectedToken string, uploads map[string]string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/nodes/ws", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(NodeTokenHeader) != expectedToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		hub.ServeWS(w, r, nodeID, nodeName)
	})
	mux.HandleFunc("/api/uploads/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(NodeTokenHeader) != expectedToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/api/uploads/")
		body, ok := uploads[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestNormalizeServerURLs(t *testing.T) {
	cases := []struct {
		in       string
		wantHTTP string
		wantWS   string
		wantErr  bool
	}{
		{"http://127.0.0.1:17890", "http://127.0.0.1:17890", "ws://127.0.0.1:17890/api/nodes/ws", false},
		{"https://agu.example.com/", "https://agu.example.com", "wss://agu.example.com/api/nodes/ws", false},
		{"https://agu.example.com/sub/", "https://agu.example.com/sub", "wss://agu.example.com/sub/api/nodes/ws", false},
		{"ws://10.0.0.2:17890/api/nodes/ws", "http://10.0.0.2:17890", "ws://10.0.0.2:17890/api/nodes/ws", false},
		{"ftp://bad.example.com", "", "", true},
		{"", "", "", true},
	}
	for _, tc := range cases {
		gotHTTP, gotWS, err := normalizeServerURLs(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("normalizeServerURLs(%q) expected error, got nil", tc.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("normalizeServerURLs(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if gotHTTP != tc.wantHTTP || gotWS != tc.wantWS {
			t.Errorf("normalizeServerURLs(%q) = (%q, %q), want (%q, %q)", tc.in, gotHTTP, gotWS, tc.wantHTTP, tc.wantWS)
		}
	}
}

func TestHubOfflineNodeError(t *testing.T) {
	hub := NewHub(HubHooks{})
	defer hub.Close()

	_, err := hub.RunTurn(context.Background(), "node_missing", executor.TurnRequest{PromptText: "hi"}, executor.Callbacks{})
	if !errors.Is(err, ErrNodeOffline) {
		t.Fatalf("expected ErrNodeOffline, got: %v", err)
	}
	if !strings.Contains(err.Error(), "远程节点离线") {
		t.Fatalf("expected Chinese offline error, got: %v", err)
	}
}

func TestHubAgentFullStreamingPermissionAndAttachments(t *testing.T) {
	var helloMu sync.Mutex
	var lastHello OnlineNodeInfo
	helloCh := make(chan struct{}, 2)

	hub := NewHub(HubHooks{
		OnNodeHello: func(info OnlineNodeInfo) {
			helloMu.Lock()
			lastHello = info
			helloMu.Unlock()
			select {
			case helloCh <- struct{}{}:
			default:
			}
		},
	})
	defer hub.Close()

	const (
		nodeID = "node_win_b"
		token  = "agu_node_test_secret_token"
	)
	srv := startTestNodeServer(t, hub, nodeID, "测试机B", token, map[string]string{
		"up_spec": "# Remote Spec Content\nhello from hub",
	})

	var downloadedPath atomic.Value
	var capturedReqMu sync.Mutex
	var capturedReq executor.TurnRequest

	agentCtx, stopAgent := context.WithCancel(context.Background())
	defer stopAgent()

	agentDone := make(chan error, 1)
	go func() {
		agentDone <- RunAgent(agentCtx, AgentConfig{
			ServerURL:     srv.URL,
			Token:         token,
			Name:          "测试机B",
			DefaultEngine: "claude",
			Version:       "test-2.0.0",
			ProjectRoots:  map[string]string{"prj_demo": `D:\AI\Demo`},
			DetectEngines: testFakeEngines,
			Logger:        func(string, ...any) {},
			Runner: func(ctx context.Context, req executor.TurnRequest, cb executor.Callbacks) (executor.TurnResult, error) {
				capturedReqMu.Lock()
				capturedReq = req
				capturedReqMu.Unlock()

				// Verify non-image attachment was downloaded into temp dir.
				for _, att := range req.Attachments {
					if !att.IsImage && att.ID == "up_spec" {
						downloadedPath.Store(att.LocalPath)
						data, err := os.ReadFile(att.LocalPath)
						if err != nil {
							return executor.TurnResult{}, err
						}
						if string(data) != "# Remote Spec Content\nhello from hub" {
							return executor.TurnResult{}, errors.New("unexpected attachment content: " + string(data))
						}
					}
				}

				cb.OnSessionID("cli_sess_remote_1")
				cb.OnThoughtDelta("思考中...")
				cb.OnTextDelta("草稿片段")
				cb.OnTextReset()
				cb.OnTextDelta("你好，")
				cb.OnTextDelta("世界！")
				cb.OnFocus("正在检查权限")
				cb.OnStderr("debug stderr line")
				cb.OnToolUpdate(acp.ToolUpdate{
					ToolCallID:   "tc_1",
					Title:        "编辑 main.go",
					Kind:         "edit",
					Status:       "running",
					InputSummary: "main.go",
					Locations:    []string{"main.go"},
				})
				cb.OnPlan([]acp.PlanEntry{
					{Content: "分析需求", Status: "completed"},
					{Content: "修改代码", Status: "in_progress"},
				})

				// Exercise remote permission round-trip.
				permResp := cb.OnPermission(ctx, acp.PermissionRequest{
					SessionID:  "cli_sess_remote_1",
					ToolCallID: "tc_1",
					Title:      "允许写入 main.go？",
					Kind:       "edit",
					Detail:     "修改 protected 文件",
					Locations:  []string{"main.go"},
					Options: []acp.PermissionOption{
						{OptionID: "allow_once", Name: "允许一次", Kind: "allow_once"},
						{OptionID: "reject_once", Name: "拒绝", Kind: "reject_once"},
					},
				})
				if permResp.Cancelled || permResp.OptionID != "allow_once" {
					return executor.TurnResult{}, errors.New("permission was not approved: " + permResp.OptionID)
				}

				cb.OnToolUpdate(acp.ToolUpdate{
					ToolCallID:    "tc_1",
					Title:         "编辑 main.go",
					Kind:          "edit",
					Status:        "done",
					OutputSummary: "ok",
				})
				return executor.TurnResult{
					FinalText:    "你好，世界！",
					CLISessionID: "cli_sess_remote_1",
					UsageIn:      321,
					UsageOut:     654,
					StopReason:   "end_turn",
				}, nil
			},
		})
	}()

	// Wait for node hello registration.
	select {
	case <-helloCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for OnNodeHello")
	}

	helloMu.Lock()
	gotHello := lastHello
	helloMu.Unlock()
	if gotHello.NodeID != nodeID || gotHello.OS == "" || gotHello.Arch == "" || len(gotHello.Engines) != 2 {
		t.Fatalf("unexpected OnNodeHello payload: %+v", gotHello)
	}

	if !hub.IsOnline(nodeID) {
		t.Fatalf("expected %s online", nodeID)
	}
	info, ok := hub.GetOnline(nodeID)
	if !ok {
		t.Fatalf("GetOnline(%s) returned false", nodeID)
	}
	if info.Name != "测试机B" || info.DefaultEngine != executor.EngineClaude || len(info.Engines) != 2 {
		t.Fatalf("unexpected OnlineNodeInfo: %+v", info)
	}
	if info.ProjectRoots["prj_demo"] != `D:\AI\Demo` {
		t.Fatalf("expected project root D:\\AI\\Demo, got %+v", info.ProjectRoots)
	}
	if list := hub.ListOnline(); len(list) != 1 || list[0].NodeID != nodeID {
		t.Fatalf("unexpected ListOnline: %+v", list)
	}

	// Execute a full streaming turn with permission approval + attachment download.
	var (
		mu         sync.Mutex
		sessionID  string
		thoughts   strings.Builder
		textBuf    strings.Builder
		resetCount int
		focuses    []string
		stderrs    []string
		tools      []acp.ToolUpdate
		plans      [][]acp.PlanEntry
		permCalled bool
	)

	res, err := hub.RunTurn(context.Background(), nodeID, executor.TurnRequest{
		ProjectID:  "prj_demo",
		ThreadID:   "th_1",
		TurnID:     "turn_1",
		WorkDir:    `D:\AI\Demo`,
		Engine:     "claude",
		PromptText: "请修改 main.go",
		Attachments: []executor.AttachmentInput{
			{ID: "up_spec", Name: "spec.md", Mime: "text/markdown", IsImage: false},
			{ID: "up_img", Name: "shot.png", Mime: "image/png", IsImage: true, DataBase64: "iVBORw0KGgo="},
		},
	}, executor.Callbacks{
		OnSessionID: func(sid string) {
			mu.Lock()
			sessionID = sid
			mu.Unlock()
		},
		OnThoughtDelta: func(s string) {
			mu.Lock()
			thoughts.WriteString(s)
			mu.Unlock()
		},
		OnTextDelta: func(s string) {
			mu.Lock()
			textBuf.WriteString(s)
			mu.Unlock()
		},
		OnTextReset: func() {
			mu.Lock()
			resetCount++
			textBuf.Reset()
			mu.Unlock()
		},
		OnToolUpdate: func(u acp.ToolUpdate) {
			mu.Lock()
			tools = append(tools, u)
			mu.Unlock()
		},
		OnPlan: func(entries []acp.PlanEntry) {
			mu.Lock()
			plans = append(plans, entries)
			mu.Unlock()
		},
		OnFocus: func(s string) {
			mu.Lock()
			focuses = append(focuses, s)
			mu.Unlock()
		},
		OnStderr: func(s string) {
			mu.Lock()
			stderrs = append(stderrs, s)
			mu.Unlock()
		},
		OnPermission: func(ctx context.Context, req acp.PermissionRequest) acp.PermissionResponse {
			mu.Lock()
			permCalled = true
			mu.Unlock()
			if req.Title != "允许写入 main.go？" || len(req.Options) != 2 {
				return acp.PermissionResponse{Cancelled: true}
			}
			return acp.PermissionResponse{OptionID: "allow_once"}
		},
	})
	if err != nil {
		t.Fatalf("RunTurn failed: %v", err)
	}

	if res.FinalText != "你好，世界！" || res.CLISessionID != "cli_sess_remote_1" || res.UsageIn != 321 || res.UsageOut != 654 || res.StopReason != "end_turn" {
		t.Fatalf("unexpected TurnResult: %+v", res)
	}

	mu.Lock()
	defer mu.Unlock()
	if sessionID != "cli_sess_remote_1" {
		t.Errorf("sessionID = %q", sessionID)
	}
	if thoughts.String() != "思考中..." {
		t.Errorf("thoughts = %q", thoughts.String())
	}
	if resetCount != 1 || textBuf.String() != "你好，世界！" {
		t.Errorf("resetCount=%d text=%q", resetCount, textBuf.String())
	}
	if len(focuses) != 1 || focuses[0] != "正在检查权限" {
		t.Errorf("focuses = %v", focuses)
	}
	if len(stderrs) != 1 || stderrs[0] != "debug stderr line" {
		t.Errorf("stderrs = %v", stderrs)
	}
	if len(tools) != 2 || tools[0].Status != "running" || tools[1].Status != "done" {
		t.Errorf("tools = %+v", tools)
	}
	if len(plans) != 1 || len(plans[0]) != 2 {
		t.Errorf("plans = %+v", plans)
	}
	if !permCalled {
		t.Errorf("expected OnPermission to be invoked")
	}

	capturedReqMu.Lock()
	if capturedReq.MCPServerURL != srv.URL || capturedReq.MCPToken != token || capturedReq.MCPTokenHeader != NodeTokenHeader || capturedReq.MCPCommand == "" {
		t.Errorf("unexpected MCP injection: server=%q token=%q header=%q cmd=%q",
			capturedReq.MCPServerURL, capturedReq.MCPToken, capturedReq.MCPTokenHeader, capturedReq.MCPCommand)
	}
	capturedReqMu.Unlock()

	// Confirm the ephemeral attachment temp file was cleaned up after turn completion.
	if p, ok := downloadedPath.Load().(string); !ok || p == "" {
		t.Errorf("expected attachment download path to be recorded")
	} else {
		waitUntil(t, 2*time.Second, func() bool {
			_, statErr := os.Stat(p)
			return os.IsNotExist(statErr)
		}, "temp attachment cleanup")
	}

	stopAgent()
	select {
	case err := <-agentDone:
		if err != nil {
			t.Fatalf("RunAgent returned error on graceful stop: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("RunAgent did not exit promptly after context cancel")
	}
}

func TestHubTurnCancellationPropagatesToAgent(t *testing.T) {
	helloCh := make(chan struct{}, 2)
	hub := NewHub(HubHooks{
		OnNodeHello: func(OnlineNodeInfo) {
			select {
			case helloCh <- struct{}{}:
			default:
			}
		},
	})
	defer hub.Close()

	const (
		nodeID = "node_cancel"
		token  = "tok_cancel"
	)
	srv := startTestNodeServer(t, hub, nodeID, "CancelNode", token, nil)

	turnStarted := make(chan struct{}, 1)
	agentSawCancel := make(chan struct{}, 1)

	agentCtx, stopAgent := context.WithCancel(context.Background())
	defer stopAgent()
	go func() {
		_ = RunAgent(agentCtx, AgentConfig{
			ServerURL:     srv.URL,
			Token:         token,
			DetectEngines: testFakeEngines,
			Logger:        func(string, ...any) {},
			Runner: func(ctx context.Context, req executor.TurnRequest, cb executor.Callbacks) (executor.TurnResult, error) {
				select {
				case turnStarted <- struct{}{}:
				default:
				}
				<-ctx.Done()
				select {
				case agentSawCancel <- struct{}{}:
				default:
				}
				return executor.TurnResult{}, ctx.Err()
			},
		})
	}()

	select {
	case <-helloCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for node hello")
	}

	turnCtx, cancelTurn := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := hub.RunTurn(turnCtx, nodeID, executor.TurnRequest{TurnID: "turn_cancel_1"}, executor.Callbacks{})
		errCh <- err
	}()

	select {
	case <-turnStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("agent never received turn.start")
	}

	cancelTurn()

	select {
	case <-agentSawCancel:
	case <-time.After(2 * time.Second):
		t.Fatal("agent did not receive turn.cancel")
	}

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("RunTurn did not return after cancel")
	}
}

func TestHubMidTurnDisconnectUnblocksImmediately(t *testing.T) {
	helloCh := make(chan struct{}, 2)
	disconnectCh := make(chan string, 2)
	hub := NewHub(HubHooks{
		OnNodeHello: func(OnlineNodeInfo) {
			select {
			case helloCh <- struct{}{}:
			default:
			}
		},
		OnNodeDisconnect: func(id string) {
			select {
			case disconnectCh <- id:
			default:
			}
		},
	})
	defer hub.Close()

	const (
		nodeID = "node_drop"
		token  = "tok_drop"
	)
	srv := startTestNodeServer(t, hub, nodeID, "DropNode", token, nil)

	turnStarted := make(chan struct{}, 1)
	agentCtx, stopAgent := context.WithCancel(context.Background())
	defer stopAgent()
	go func() {
		_ = RunAgent(agentCtx, AgentConfig{
			ServerURL:      srv.URL,
			Token:          token,
			InitialBackoff: 10 * time.Second, // don't reconnect during disconnect assertion
			DetectEngines:  testFakeEngines,
			Logger:         func(string, ...any) {},
			Runner: func(ctx context.Context, req executor.TurnRequest, cb executor.Callbacks) (executor.TurnResult, error) {
				select {
				case turnStarted <- struct{}{}:
				default:
				}
				<-ctx.Done()
				return executor.TurnResult{}, ctx.Err()
			},
		})
	}()

	select {
	case <-helloCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for hello")
	}

	errCh := make(chan error, 1)
	go func() {
		_, err := hub.RunTurn(context.Background(), nodeID, executor.TurnRequest{TurnID: "turn_drop_1"}, executor.Callbacks{})
		errCh <- err
	}()

	select {
	case <-turnStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("agent never started turn")
	}

	// Simulate abrupt disconnect mid-turn (agent shuts down / drops TCP).
	stopAgent()

	select {
	case err := <-errCh:
		if !errors.Is(err, ErrNodeDisconnected) {
			t.Fatalf("expected ErrNodeDisconnected, got: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RunTurn hung after mid-turn node disconnect")
	}

	select {
	case id := <-disconnectCh:
		if id != nodeID {
			t.Fatalf("expected disconnect for %s, got %s", nodeID, id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OnNodeDisconnect did not fire")
	}
	if hub.IsOnline(nodeID) {
		t.Fatal("expected node to be offline after disconnect")
	}
}

func TestAgentAutoReconnectsAfterServerDrop(t *testing.T) {
	var helloCount atomic.Int32
	hub := NewHub(HubHooks{
		OnNodeHello: func(OnlineNodeInfo) {
			helloCount.Add(1)
		},
	})
	defer hub.Close()

	const (
		nodeID = "node_reconn"
		token  = "tok_reconn"
	)
	srv := startTestNodeServer(t, hub, nodeID, "ReconnNode", token, nil)

	agentCtx, stopAgent := context.WithCancel(context.Background())
	defer stopAgent()
	go func() {
		_ = RunAgent(agentCtx, AgentConfig{
			ServerURL:      srv.URL,
			Token:          token,
			InitialBackoff: 40 * time.Millisecond,
			MaxBackoff:     120 * time.Millisecond,
			DetectEngines:  testFakeEngines,
			Logger:         func(string, ...any) {},
			Runner: func(ctx context.Context, req executor.TurnRequest, cb executor.Callbacks) (executor.TurnResult, error) {
				cb.OnTextDelta("reconnected ok")
				return executor.TurnResult{FinalText: "reconnected ok"}, nil
			},
		})
	}()

	waitUntil(t, 3*time.Second, func() bool {
		return helloCount.Load() >= 1 && hub.IsOnline(nodeID)
	}, "initial connect")

	// Force-disconnect from server side.
	hub.Disconnect(nodeID)
	if hub.IsOnline(nodeID) {
		t.Fatal("expected node offline immediately after Hub.Disconnect")
	}

	// Agent should automatically reconnect.
	waitUntil(t, 4*time.Second, func() bool {
		return helloCount.Load() >= 2 && hub.IsOnline(nodeID)
	}, "automatic reconnect")

	// Verify turns succeed on the reconnected session.
	res, err := hub.RunTurn(context.Background(), nodeID, executor.TurnRequest{TurnID: "turn_after_reconn"}, executor.Callbacks{})
	if err != nil {
		t.Fatalf("RunTurn after reconnect failed: %v", err)
	}
	if res.FinalText != "reconnected ok" {
		t.Fatalf("unexpected FinalText: %q", res.FinalText)
	}
}

func TestHubReplacesStaleConnectionCleanly(t *testing.T) {
	var helloCount atomic.Int32
	var disconnectCount atomic.Int32
	hub := NewHub(HubHooks{
		OnNodeHello: func(OnlineNodeInfo) {
			helloCount.Add(1)
		},
		OnNodeDisconnect: func(string) {
			disconnectCount.Add(1)
		},
	})
	defer hub.Close()

	const (
		nodeID = "node_replace"
		token  = "tok_replace"
	)
	srv := startTestNodeServer(t, hub, nodeID, "ReplaceNode", token, nil)

	turnStarted := make(chan struct{}, 1)
	ctx1, stop1 := context.WithCancel(context.Background())
	defer stop1()
	go func() {
		_ = RunAgent(ctx1, AgentConfig{
			ServerURL:      srv.URL,
			Token:          token,
			Name:           "ReplaceNode",
			InitialBackoff: 10 * time.Second,
			DetectEngines:  testFakeEngines,
			Logger:         func(string, ...any) {},
			Runner: func(ctx context.Context, req executor.TurnRequest, cb executor.Callbacks) (executor.TurnResult, error) {
				select {
				case turnStarted <- struct{}{}:
				default:
				}
				<-ctx.Done()
				return executor.TurnResult{}, ctx.Err()
			},
		})
	}()

	waitUntil(t, 3*time.Second, func() bool {
		return helloCount.Load() == 1 && hub.IsOnline(nodeID)
	}, "first agent connect")

	// Start a turn on conn 1.
	oldTurnErrCh := make(chan error, 1)
	go func() {
		_, err := hub.RunTurn(context.Background(), nodeID, executor.TurnRequest{TurnID: "turn_stale"}, executor.Callbacks{})
		oldTurnErrCh <- err
	}()
	select {
	case <-turnStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("turn on conn 1 never started")
	}

	// Second agent connects with same nodeID, replacing conn 1.
	ctx2, stop2 := context.WithCancel(context.Background())
	defer stop2()
	go func() {
		_ = RunAgent(ctx2, AgentConfig{
			ServerURL:     srv.URL,
			Token:         token,
			Name:          "ReplaceNode",
			DetectEngines: testFakeEngines,
			Logger:        func(string, ...any) {},
			Runner: func(ctx context.Context, req executor.TurnRequest, cb executor.Callbacks) (executor.TurnResult, error) {
				return executor.TurnResult{FinalText: "from conn 2"}, nil
			},
		})
	}()

	waitUntil(t, 3*time.Second, func() bool {
		return helloCount.Load() >= 2
	}, "second agent hello")

	// Stale turn on conn 1 must immediately fail (not hang).
	select {
	case err := <-oldTurnErrCh:
		if err == nil {
			t.Fatal("expected error for replaced connection's in-flight turn")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stale turn hung after connection replacement")
	}

	// Node must remain online without spuriously triggering OnNodeDisconnect.
	if !hub.IsOnline(nodeID) {
		t.Fatal("expected node to remain online on new connection")
	}
	if disconnectCount.Load() != 0 {
		t.Fatalf("expected 0 disconnect hooks on replacement, got %d", disconnectCount.Load())
	}

	// New turns route cleanly to conn 2.
	res, err := hub.RunTurn(context.Background(), nodeID, executor.TurnRequest{TurnID: "turn_new"}, executor.Callbacks{})
	if err != nil {
		t.Fatalf("RunTurn on new conn failed: %v", err)
	}
	if res.FinalText != "from conn 2" {
		t.Fatalf("unexpected result: %q", res.FinalText)
	}
}

func TestHubPermissionDoesNotBlockConcurrentTurn(t *testing.T) {
	helloCh := make(chan struct{}, 2)
	hub := NewHub(HubHooks{
		OnNodeHello: func(OnlineNodeInfo) {
			select {
			case helloCh <- struct{}{}:
			default:
			}
		},
	})
	defer hub.Close()

	const (
		nodeID = "node_concurrent"
		token  = "tok_concurrent"
	)
	srv := startTestNodeServer(t, hub, nodeID, "ConcurrentNode", token, nil)

	agentCtx, stopAgent := context.WithCancel(context.Background())
	defer stopAgent()
	go func() {
		_ = RunAgent(agentCtx, AgentConfig{
			ServerURL:     srv.URL,
			Token:         token,
			DetectEngines: testFakeEngines,
			Logger:        func(string, ...any) {},
			Runner: func(ctx context.Context, req executor.TurnRequest, cb executor.Callbacks) (executor.TurnResult, error) {
				if req.TurnID == "turn_perm" {
					resp := cb.OnPermission(ctx, acp.PermissionRequest{Title: "Need approval"})
					if resp.OptionID != "allow_once" {
						return executor.TurnResult{}, errors.New("denied")
					}
					return executor.TurnResult{FinalText: "perm_done"}, nil
				}
				cb.OnTextDelta("fast_ok")
				return executor.TurnResult{FinalText: "fast_ok"}, nil
			},
		})
	}()

	select {
	case <-helloCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for hello")
	}

	permEntered := make(chan struct{}, 1)
	releasePerm := make(chan struct{})
	permDone := make(chan error, 1)

	go func() {
		res, err := hub.RunTurn(context.Background(), nodeID, executor.TurnRequest{TurnID: "turn_perm"}, executor.Callbacks{
			OnPermission: func(ctx context.Context, req acp.PermissionRequest) acp.PermissionResponse {
				close(permEntered)
				<-releasePerm
				return acp.PermissionResponse{OptionID: "allow_once"}
			},
		})
		if err == nil && res.FinalText != "perm_done" {
			err = errors.New("unexpected text: " + res.FinalText)
		}
		permDone <- err
	}()

	select {
	case <-permEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("OnPermission was not called")
	}

	// While turn_perm is blocked inside Hub's OnPermission callback, a second turn
	// on the exact same WebSocket connection must still stream and complete cleanly.
	fastRes, err := hub.RunTurn(context.Background(), nodeID, executor.TurnRequest{TurnID: "turn_fast"}, executor.Callbacks{})
	if err != nil {
		t.Fatalf("concurrent turn failed while permission pending: %v", err)
	}
	if fastRes.FinalText != "fast_ok" {
		t.Fatalf("unexpected fast turn result: %q", fastRes.FinalText)
	}

	close(releasePerm)
	select {
	case err := <-permDone:
		if err != nil {
			t.Fatalf("turn_perm failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("turn_perm did not complete after releasing permission")
	}
}

func TestAgentAutoCreatesWorkDirAndReportsWorkspaceRoot(t *testing.T) {
	helloCh := make(chan OnlineNodeInfo, 1)
	hub := NewHub(HubHooks{
		OnNodeHello: func(info OnlineNodeInfo) {
			select {
			case helloCh <- info:
			default:
			}
		},
	})
	defer hub.Close()

	nodeID := "node_ws_mkdir"
	srv := startTestNodeServer(t, hub, nodeID, "WorkspaceWin", "tok_ws", nil)

	wsBase := t.TempDir()
	targetSubdir := filepath.Join(wsBase, "AutoCreatedProj")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var seenDir string
	go func() {
		_ = RunAgent(ctx, AgentConfig{
			ServerURL:     srv.URL,
			Token:         "tok_ws",
			Name:          "WorkspaceWin",
			WorkspaceRoot: wsBase,
			Logger:        func(string, ...any) {},
			DetectEngines: func(context.Context, string, string, string) []executor.EngineStatus {
				return []executor.EngineStatus{{Engine: executor.EngineAgy, Available: true}}
			},
			Runner: func(ctx context.Context, req executor.TurnRequest, cb executor.Callbacks) (executor.TurnResult, error) {
				seenDir = req.WorkDir
				st, err := os.Stat(req.WorkDir)
				if err != nil || !st.IsDir() {
					return executor.TurnResult{}, errors.New("expected WorkDir to exist as directory")
				}
				return executor.TurnResult{FinalText: "created_ok"}, nil
			},
		})
	}()

	select {
	case info := <-helloCh:
		if info.WorkspaceRoot != wsBase {
			t.Fatalf("expected WorkspaceRoot=%q in hello, got %q", wsBase, info.WorkspaceRoot)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for hello")
	}

	if _, err := os.Stat(targetSubdir); !os.IsNotExist(err) {
		t.Fatalf("expected targetSubdir not to exist yet")
	}

	res, err := hub.RunTurn(context.Background(), nodeID, executor.TurnRequest{
		TurnID:        "turn_mkdir",
		WorkDir:       targetSubdir,
		AutoCreateDir: true,
		Engine:        executor.EngineAgy,
		PromptText:    "hi",
	}, executor.Callbacks{})
	if err != nil {
		t.Fatalf("RunTurn with AutoCreateDir failed: %v", err)
	}
	if res.FinalText != "created_ok" || seenDir != targetSubdir {
		t.Fatalf("unexpected result=%+v seenDir=%q", res, seenDir)
	}
	if st, err := os.Stat(targetSubdir); err != nil || !st.IsDir() {
		t.Fatalf("expected targetSubdir to exist on disk after RunTurn: %v", err)
	}
}
