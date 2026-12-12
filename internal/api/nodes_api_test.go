package api

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agu/internal/acp"
	"agu/internal/agent"
	"agu/internal/bus"
	"agu/internal/config"
	"agu/internal/domain"
	"agu/internal/executor"
	"agu/internal/nodes"
	"agu/internal/providers"
	"agu/internal/storage"
)

func TestNodeTokenRBACIsolation(t *testing.T) {
	srv, store, _, _, p, th := newSecurityTestEnv(t)
	h := srv.Handler()
	ctx := context.Background()

	// Create an admin + regular member user so multi-user RBAC is active.
	admin, err := store.CreateInitialAdmin(ctx, "admin", "Admin", "password123")
	if err != nil {
		t.Fatal(err)
	}
	adminSes, err := store.CreateSession(ctx, admin.ID, "test-admin", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	member, err := store.CreateUser(ctx, "dev1", "Dev One", "password123", domain.UserRoleUser)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetProjectMember(ctx, p.ID, member.ID, domain.ProjectRoleMember); err != nil {
		t.Fatal(err)
	}
	memberSes, err := store.CreateSession(ctx, member.ID, "test-member", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	// Register a remote node via storage and obtain its raw node token.
	node, nodeToken, err := store.CreateNode(ctx, "Node-Sec", "claude")
	if err != nil {
		t.Fatal(err)
	}

	// Seed a memory and an upload to test allowed MCP + upload fetch endpoints.
	if _, err := store.WriteMemory(ctx, p.ID, "modules/core.md", "核心", "测试", "核心正文", "[]", "user", false, "user"); err != nil {
		t.Fatal(err)
	}
	// Upload a file as admin so /api/uploads/{id} exists.
	var upBuf bytes.Buffer
	mw := multipart.NewWriter(&upBuf)
	fw, err := mw.CreateFormFile("file", "spec.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte("hello remote agent"))
	_ = mw.Close()
	upReq := httptest.NewRequest(http.MethodPost, "/api/projects/"+p.ID+"/uploads", &upBuf)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upReq.Header.Set("Authorization", "Bearer "+adminSes)
	upRec := httptest.NewRecorder()
	h.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusCreated {
		t.Fatalf("upload failed: %d %s", upRec.Code, upRec.Body.String())
	}
	var uploaded domain.Attachment
	if err := json.Unmarshal(upRec.Body.Bytes(), &uploaded); err != nil {
		t.Fatal(err)
	}

	doNodeReq := func(method, path, body string) *httptest.ResponseRecorder {
		var rBody *strings.Reader
		if body != "" {
			rBody = strings.NewReader(body)
		} else {
			rBody = strings.NewReader("")
		}
		req := httptest.NewRequest(method, path, rBody)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("X-AGU-Node-Token", nodeToken)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. Explicitly DENIED endpoints for AuthKind == "node" (must return 403).
	denied := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/admin/users", ""},
		{http.MethodPost, "/api/admin/users", `{"username":"x","password":"password123","role":"admin"}`},
		{http.MethodGet, "/api/admin/invites", ""},
		{http.MethodGet, "/api/settings", ""},
		{http.MethodPatch, "/api/settings", `{"cliEngine":"claude"}`},
		{http.MethodGet, "/api/nodes", ""},
		{http.MethodPost, "/api/nodes", `{"name":"rogue"}`},
		{http.MethodPatch, "/api/nodes/" + node.ID, `{"name":"hacked"}`},
		{http.MethodDelete, "/api/nodes/" + node.ID, ""},
		{http.MethodPost, "/api/nodes/" + node.ID + "/rotate-token", `{}`},
		{http.MethodGet, "/api/auth/me", ""},
		{http.MethodPost, "/api/auth/login", `{"username":"admin","password":"password123"}`},
		{http.MethodPost, "/api/auth/password", `{"currentPassword":"password123","newPassword":"newpass123"}`},
		{http.MethodPost, "/api/projects", `{"name":"p","root":"/tmp"}`},
		{http.MethodPatch, "/api/projects/" + p.ID, `{"name":"pwned"}`},
		{http.MethodDelete, "/api/projects/" + p.ID, ""},
		{http.MethodPut, "/api/projects/" + p.ID + "/node-roots", `{"nodeId":"` + node.ID + `","rootPath":"/tmp"}`},
		// Global memory write requires IsAdmin -> must be denied for node token!
		{http.MethodPost, "/api/projects/" + p.ID + "/memories", `{"path":"global/pwn.md","title":"x","body":"y","scope":"global"}`},
	}
	for _, tc := range denied {
		rec := doNodeReq(tc.method, tc.path, tc.body)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("node token MUST be denied (403) on %s %s, got %d: %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 2. ALLOWED endpoints for AuthKind == "node" (uploads + MCP endpoints).
	allowed := []struct {
		method string
		path   string
		body   string
		wantOK func(int) bool
	}{
		{http.MethodGet, "/api/uploads/" + uploaded.ID, "", func(c int) bool { return c == http.StatusOK }},
		{http.MethodGet, "/api/projects", "", func(c int) bool { return c == http.StatusOK }},
		{http.MethodGet, "/api/projects/" + p.ID + "/search/memory?q=核心", "", func(c int) bool { return c == http.StatusOK }},
		{http.MethodGet, "/api/projects/" + p.ID + "/memories", "", func(c int) bool { return c == http.StatusOK }},
		{http.MethodGet, "/api/projects/" + p.ID + "/memories/body?path=modules/core.md", "", func(c int) bool { return c == http.StatusOK }},
		{http.MethodPost, "/api/projects/" + p.ID + "/memories", `{"path":"modules/remote.md","title":"远程记忆","body":"ok"}`, func(c int) bool { return c == http.StatusCreated }},
		{http.MethodGet, "/api/projects/" + p.ID + "/search/history?q=test", "", func(c int) bool { return c == http.StatusOK }},
		{http.MethodGet, "/api/projects/" + p.ID + "/threads", "", func(c int) bool { return c == http.StatusOK }},
		{http.MethodPost, "/api/projects/" + p.ID + "/messages", `{"content":"from mcp"}`, func(c int) bool { return c == http.StatusCreated }},
		{http.MethodGet, "/api/threads/" + th.ID, "", func(c int) bool { return c == http.StatusOK }},
		{http.MethodPost, "/api/threads/" + th.ID + "/messages", `{"content":"followup"}`, func(c int) bool { return c == http.StatusCreated }},
	}
	for _, tc := range allowed {
		rec := doNodeReq(tc.method, tc.path, tc.body)
		if !tc.wantOK(rec.Code) {
			t.Fatalf("node token MUST be allowed on %s %s, got %d: %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 3. Non-admin member calling GET /api/nodes must NOT see resolvedPath.
	if err := store.UpdateNodeRuntime(ctx, node.ID, "linux", "amd64", "box", `[{"engine":"claude","available":true,"resolvedPath":"/usr/local/bin/claude"}]`, "claude"); err != nil {
		t.Fatal(err)
	}
	memReq := httptest.NewRequest(http.MethodGet, "/api/nodes", nil)
	memReq.Header.Set("Authorization", "Bearer "+memberSes)
	memRec := httptest.NewRecorder()
	h.ServeHTTP(memRec, memReq)
	if memRec.Code != http.StatusOK {
		t.Fatalf("member GET /api/nodes status=%d body=%s", memRec.Code, memRec.Body.String())
	}
	var nodeList []domain.NodeInfo
	if err := json.Unmarshal(memRec.Body.Bytes(), &nodeList); err != nil {
		t.Fatal(err)
	}
	if len(nodeList) < 2 || !nodeList[0].IsLocal || nodeList[0].ID != domain.LocalNodeID {
		t.Fatalf("expected virtual local node first, got %+v", nodeList)
	}
	for _, ni := range nodeList {
		for _, eng := range ni.Engines {
			if eng.ResolvedPath != "" {
				t.Fatalf("non-admin must not receive resolvedPath for node %s engine %s: %q", ni.ID, eng.Engine, eng.ResolvedPath)
			}
		}
	}

	// 4. Invalid node token must fail closed (401) even in pure localhost mode (no users).
	srvLocal, _, _, _, _, _ := newSecurityTestEnv(t)
	badReq := httptest.NewRequest(http.MethodGet, "/api/projects", nil)
	badReq.RemoteAddr = "127.0.0.1:54321"
	badReq.Host = "127.0.0.1:17890"
	badReq.Header.Set("X-AGU-Node-Token", "agu_node_invalid_token")
	badRec := httptest.NewRecorder()
	srvLocal.Handler().ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on invalid node token even in localhost mode, got %d", badRec.Code)
	}
}

func TestNodesAPILifecycleWebSocketGzipBypassAndRemoteDispatch(t *testing.T) {
	dir := t.TempDir()
	projRoot := filepath.Join(dir, "proj")
	remoteRoot := filepath.Join(dir, "remote-proj")
	if err := os.MkdirAll(projRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(remoteRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(dir, ".local")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Provider = "mock"
	cfg.Path = filepath.Join(dataDir, "settings.json")
	cfg.Server.ArtifactDir = filepath.Join(dataDir, "artifacts")
	cfg.Server.UploadDir = filepath.Join(dataDir, "uploads")
	cfg.Server.CacheDir = filepath.Join(dataDir, "cache")
	cfg.Server.InternalToken = "internal-test-tok"

	store, err := storage.Open(filepath.Join(dataDir, "agu.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	hub := bus.New()
	rt := agent.New(store, cfg, providers.NewMock(), hub)
	if err := rt.Start(); err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	srv := New(store, rt, cfg, hub)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx := context.Background()
	p, err := store.CreateProject(ctx, "RemoteGame", projRoot, "Ship multi-node", "", true)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Create a remote node via POST /api/nodes
	createResp, err := http.Post(ts.URL+"/api/nodes", "application/json", strings.NewReader(`{"name":"测试机B","defaultEngine":"claude"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer createResp.Body.Close()
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/nodes status=%d", createResp.StatusCode)
	}
	var created struct {
		Node  domain.NodeInfo `json:"node"`
		Token string          `json:"token"`
	}
	if err := json.NewDecoder(createResp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	if created.Node.ID == "" || !strings.HasPrefix(created.Token, "agu_node_") {
		t.Fatalf("unexpected create node response: %+v", created)
	}

	// 2. Connect a real remote agent over /api/nodes/ws (HTTP handler includes withGzip — proves WS bypass works!)
	agentCtx, agentCancel := context.WithCancel(ctx)
	defer agentCancel()

	var capturedWorkDir atomic.Value
	var capturedEngine atomic.Value
	agentDone := make(chan error, 1)
	go func() {
		agentDone <- nodes.RunAgent(agentCtx, nodes.AgentConfig{
			ServerURL:     ts.URL,
			Token:         created.Token,
			Name:          "测试机B",
			DefaultEngine: "claude",
			ProjectRoots:  map[string]string{p.ID: remoteRoot},
			Runner: func(rctx context.Context, req executor.TurnRequest, cb executor.Callbacks) (executor.TurnResult, error) {
				capturedWorkDir.Store(req.WorkDir)
				capturedEngine.Store(req.Engine)
				if cb.OnSessionID != nil {
					cb.OnSessionID("remote_claude_sess_01")
				}
				if cb.OnToolUpdate != nil {
					cb.OnToolUpdate(acp.ToolUpdate{
						ToolCallID: "rt_tc_1",
						Kind:       "command",
						Title:      "运行远端构建",
						Status:     "running",
					})
				}
				if cb.OnTextDelta != nil {
					cb.OnTextDelta("远程节点已完成构建验证。")
				}
				if cb.OnToolUpdate != nil {
					cb.OnToolUpdate(acp.ToolUpdate{
						ToolCallID: "rt_tc_1",
						Kind:       "command",
						Title:      "运行远端构建",
						Status:     "done",
					})
				}
				return executor.TurnResult{
					FinalText:    "远程节点已完成构建验证。",
					CLISessionID: "remote_claude_sess_01",
					UsageIn:      120,
					UsageOut:     40,
				}, nil
			},
		})
	}()

	// Wait for agent hello to reach Hub and persist project_node_roots
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if rt.NodeHub().IsOnline(created.Node.ID) {
			if rp, ok, _ := store.ProjectNodeRoot(ctx, p.ID, created.Node.ID); ok && rp == remoteRoot {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !rt.NodeHub().IsOnline(created.Node.ID) {
		t.Fatal("expected remote agent to connect online via /api/nodes/ws")
	}

	// Verify GET /api/nodes shows local first and remote online
	resp, err := http.Get(ts.URL + "/api/nodes")
	if err != nil {
		t.Fatal(err)
	}
	var list []domain.NodeInfo
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if len(list) != 2 || !list[0].IsLocal || !list[0].Online || list[1].ID != created.Node.ID || !list[1].Online {
		t.Fatalf("unexpected GET /api/nodes result: %+v", list)
	}

	// 3. Dispatch a remote session via POST /api/projects/{id}/threads with nodeId + engine
	threadBody, _ := json.Marshal(map[string]any{
		"title":  "远端 Claude 构建",
		"task":   "跑一下远端测试",
		"nodeId": created.Node.ID,
		"engine": "claude",
	})
	thResp, err := http.Post(ts.URL+"/api/projects/"+p.ID+"/threads", "application/json", bytes.NewReader(threadBody))
	if err != nil {
		t.Fatal(err)
	}
	if thResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /threads status=%d", thResp.StatusCode)
	}
	var createdTh domain.Thread
	if err := json.NewDecoder(thResp.Body).Decode(&createdTh); err != nil {
		t.Fatal(err)
	}
	_ = thResp.Body.Close()
	if createdTh.NodeID != created.Node.ID || createdTh.Engine != "claude" {
		t.Fatalf("expected thread target saved, got %+v", createdTh)
	}

	// Wait for remote session turn to complete!
	deadline = time.Now().Add(8 * time.Second)
	var finalTh domain.Thread
	for time.Now().Before(deadline) {
		finalTh, _ = store.GetThread(ctx, createdTh.ID)
		if finalTh.Status == domain.StatusCompleted || finalTh.Status == domain.StatusFailed {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if finalTh.Status != domain.StatusCompleted {
		msgs, _ := store.ListMessages(ctx, createdTh.ID, 10)
		t.Fatalf("expected remote thread completed, got %s msgs=%+v", finalTh.Status, msgs)
	}
	if gotDir, _ := capturedWorkDir.Load().(string); gotDir != remoteRoot {
		t.Fatalf("expected remote runner workDir=%q, got %q", remoteRoot, gotDir)
	}
	if gotEng, _ := capturedEngine.Load().(string); gotEng != "claude" {
		t.Fatalf("expected remote runner engine=claude, got %q", gotEng)
	}
	if finalTh.CLISessionID != "remote_claude_sess_01" {
		t.Fatalf("expected CLISessionID persisted from remote turn, got %q", finalTh.CLISessionID)
	}

	// 4. Target switch via POST /api/threads/{id}/target MUST clear cli_session_id when node/engine changes
	targetReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/threads/"+createdTh.ID+"/target", strings.NewReader(`{"nodeId":"local","engine":"agy"}`))
	targetReq.Header.Set("Content-Type", "application/json")
	targetResp, err := http.DefaultClient.Do(targetReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = targetResp.Body.Close()
	if targetResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /target status=%d", targetResp.StatusCode)
	}
	afterSwitch, _ := store.GetThread(ctx, createdTh.ID)
	if afterSwitch.NodeID != domain.LocalNodeID || afterSwitch.Engine != "agy" || afterSwitch.CLISessionID != "" {
		t.Fatalf("expected target switch to clear cli_session_id, got %+v", afterSwitch)
	}

	// 5. PATCH /api/nodes/local updates cfg.CLI.Engine and persists settings.json
	patchLocalReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/nodes/local", strings.NewReader(`{"defaultEngine":"claude"}`))
	patchLocalReq.Header.Set("Content-Type", "application/json")
	patchLocalResp, err := http.DefaultClient.Do(patchLocalReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = patchLocalResp.Body.Close()
	if patchLocalResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH /api/nodes/local status=%d", patchLocalResp.StatusCode)
	}
	reloadedCfg, err := config.Load(cfg.Path)
	if err != nil || reloadedCfg.CLI.Engine != "claude" {
		t.Fatalf("expected local defaultEngine saved to settings.json, got %q err=%v", reloadedCfg.CLI.Engine, err)
	}

	// 6. Unmapped project root on remote node produces clear Chinese error
	pUnmapped, err := store.CreateProject(ctx, "UnmappedProj", projRoot, "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	unmappedTh, err := rt.CreateSessionWithOptions(ctx, agent.CreateSessionOptions{
		ProjectID: pUnmapped.ID,
		Title:     "缺目录映射测试",
		Brief:     "试试跑",
		NodeID:    created.Node.ID,
		Engine:    "claude",
	})
	if err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ := store.GetThread(ctx, unmappedTh.ID)
		if cur.Status == domain.StatusFailed {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	msgs, _ := store.ListMessages(ctx, unmappedTh.ID, 10)
	foundMsg := false
	for _, m := range msgs {
		if strings.Contains(m.Body, "尚未配置远程节点") {
			foundMsg = true
			break
		}
	}
	if !foundMsg {
		t.Fatalf("expected clear Chinese missing-root error, got msgs=%+v", msgs)
	}

	// 7. Rotate token disconnects active WS and invalidates old token
	rotResp, err := http.Post(ts.URL+"/api/nodes/"+created.Node.ID+"/rotate-token", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	var rotated struct {
		Node  domain.NodeInfo `json:"node"`
		Token string          `json:"token"`
	}
	if err := json.NewDecoder(rotResp.Body).Decode(&rotated); err != nil {
		t.Fatal(err)
	}
	_ = rotResp.Body.Close()
	if rotResp.StatusCode != http.StatusOK || rotated.Token == created.Token {
		t.Fatalf("unexpected rotate response: code=%d tok=%q", rotResp.StatusCode, rotated.Token)
	}
	// Agent should NOT be able to reconnect with old token; wait briefly and cancel agent
	time.Sleep(150 * time.Millisecond)
	if rt.NodeHub().IsOnline(created.Node.ID) {
		t.Fatal("expected rotated node to stay disconnected when agent only has old token")
	}

	agentCancel()
	<-agentDone
}

func TestNodeWorkspaceRootAutoDerivesAndCreatesRemoteProjectDir(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, ".local")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Provider = "mock"
	cfg.Path = filepath.Join(dataDir, "settings.json")
	cfg.Server.ArtifactDir = filepath.Join(dataDir, "artifacts")
	cfg.Server.UploadDir = filepath.Join(dataDir, "uploads")
	cfg.Server.CacheDir = filepath.Join(dataDir, "cache")
	cfg.Server.InternalToken = "internal-test-tok"

	store, err := storage.Open(filepath.Join(dataDir, "agu.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	hub := bus.New()
	rt := agent.New(store, cfg, providers.NewMock(), hub)
	if err := rt.Start(); err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	srv := New(store, rt, cfg, hub)
	ctx := context.Background()

	if got := agent.DeriveNodeProjectDir(domain.Project{ID: "prj_1", Name: "AGU", Root: `F:\AI\YMXC`}, `D:\AGU-Work\`, "windows"); got != `D:\AGU-Work\YMXC` {
		t.Fatalf("unexpected Windows derived dir: %q", got)
	}
	if got := agent.DeriveNodeProjectDir(domain.Project{ID: "prj_1", Name: "AGU", Root: `F:\AI\YMXC`}, `/home/dev/work/`, "linux"); got != `/home/dev/work/YMXC` {
		t.Fatalf("unexpected Linux derived dir: %q", got)
	}
	if got := agent.DeriveNodeProjectDir(domain.Project{ID: "prj_2", Name: "我的:项目/测试", Root: ``}, `D:\Work`, "windows"); got != `D:\Work\我的_项目_测试` {
		t.Fatalf("unexpected sanitized name derived dir: %q", got)
	}

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	wsBase := t.TempDir()
	// 1. Create node with workspaceRoot via POST /api/nodes
	bodyJSON, _ := json.Marshal(map[string]string{
		"name":          "自动目录测试机",
		"defaultEngine": "agy",
		"workspaceRoot": wsBase,
	})
	resp, err := http.Post(ts.URL+"/api/nodes", "application/json", bytes.NewReader(bodyJSON))
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		Node  domain.NodeInfo `json:"node"`
		Token string          `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || created.Node.WorkspaceRoot != wsBase {
		t.Fatalf("unexpected create response: code=%d ws=%q", resp.StatusCode, created.Node.WorkspaceRoot)
	}

	// 2. Connect remote agent (without explicit --root) and verify unmapped project auto-creates subdir!
	hubProjectDir := filepath.Join(t.TempDir(), "DemoRepo")
	if err := os.MkdirAll(hubProjectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := store.CreateProject(ctx, "示例项目", hubProjectDir, "", "", true)
	if err != nil {
		t.Fatal(err)
	}

	agentCtx, agentCancel := context.WithCancel(ctx)
	defer agentCancel()
	var ranDir atomic.Value
	agentDone := make(chan struct{})
	go func() {
		defer close(agentDone)
		_ = nodes.RunAgent(agentCtx, nodes.AgentConfig{
			ServerURL:     ts.URL,
			Token:         created.Token,
			Name:          "自动目录测试机",
			DefaultEngine: "agy",
			Logger:        func(string, ...any) {},
			DetectEngines: func(context.Context, string, string, string) []executor.EngineStatus {
				return []executor.EngineStatus{{Engine: executor.EngineAgy, Available: true}}
			},
			Runner: func(ctx context.Context, req executor.TurnRequest, cb executor.Callbacks) (executor.TurnResult, error) {
				ranDir.Store(req.WorkDir)
				if st, err := os.Stat(req.WorkDir); err != nil || !st.IsDir() {
					return executor.TurnResult{}, err
				}
				return executor.TurnResult{FinalText: "auto dir ok"}, nil
			},
		})
	}()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if rt.NodeHub().IsOnline(created.Node.ID) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !rt.NodeHub().IsOnline(created.Node.ID) {
		t.Fatal("agent did not come online")
	}

	th, err := rt.CreateSessionWithOptions(ctx, agent.CreateSessionOptions{
		ProjectID: p.ID,
		Title:     "总目录自动建子目录测试",
		Brief:     "测试自动建目录",
		NodeID:    created.Node.ID,
		Engine:    "agy",
	})
	if err != nil {
		t.Fatal(err)
	}

	deadline = time.Now().Add(8 * time.Second)
	var finalTh domain.Thread
	for time.Now().Before(deadline) {
		finalTh, _ = store.GetThread(ctx, th.ID)
		if finalTh.Status == domain.StatusCompleted || finalTh.Status == domain.StatusFailed {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if finalTh.Status != domain.StatusCompleted {
		msgs, _ := store.ListMessages(ctx, th.ID, 10)
		t.Fatalf("expected auto-dir thread completed, got %s msgs=%+v", finalTh.Status, msgs)
	}
	expectedDir := filepath.Join(wsBase, "DemoRepo")
	if got, _ := ranDir.Load().(string); got != expectedDir {
		t.Fatalf("expected auto-derived dir %q, got %q", expectedDir, got)
	}
	if st, err := os.Stat(expectedDir); err != nil || !st.IsDir() {
		t.Fatalf("expected %q created on disk, err=%v", expectedDir, err)
	}

	// 3. PATCH /api/nodes/{id} can update and clear workspaceRoot
	patchReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/nodes/"+created.Node.ID, strings.NewReader(`{"workspaceRoot":""}`))
	patchReq.Header.Set("Content-Type", "application/json")
	patchResp, err := http.DefaultClient.Do(patchReq)
	if err != nil {
		t.Fatal(err)
	}
	var updated domain.NodeInfo
	if err := json.NewDecoder(patchResp.Body).Decode(&updated); err != nil {
		t.Fatal(err)
	}
	_ = patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusOK || updated.WorkspaceRoot != "" {
		t.Fatalf("expected cleared workspaceRoot, code=%d ws=%q", patchResp.StatusCode, updated.WorkspaceRoot)
	}

	agentCancel()
	<-agentDone
}

func TestNodeBinaryDistributionEndpointsAndRBAC(t *testing.T) {
	srv, store, _, _, _, _ := newSecurityTestEnv(t)
	ctx := context.Background()

	// Enable multi-user RBAC so node token vs admin enforcement is strictly exercised.
	admin, err := store.CreateInitialAdmin(ctx, "admin2", "Admin", "password123")
	if err != nil {
		t.Fatal(err)
	}
	adminSes, err := store.CreateSession(ctx, admin.ID, "adm", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	node, nodeToken, err := store.CreateNode(ctx, "UpdWin", "agy")
	if err != nil {
		t.Fatal(err)
	}

	fakeWinBin := append([]byte{'M', 'Z', 0x90, 0x00}, []byte("agu-windows-dist-payload-v99")...)
	binPath := filepath.Join(t.TempDir(), "agu-windows-amd64.exe")
	if err := os.WriteFile(binPath, fakeWinBin, 0o755); err != nil {
		t.Fatal(err)
	}
	binSHA, binSize, err := nodes.FileSHA256(binPath)
	if err != nil {
		t.Fatal(err)
	}
	srv.rt.NodeHub().SetBinaryResolver(func(osName, arch string) nodes.BinaryMeta {
		if osName == "windows" && arch == "amd64" {
			return nodes.BinaryMeta{Available: true, OS: osName, Arch: arch, SHA256: binSHA, Size: binSize, Path: binPath}
		}
		return nodes.BinaryMeta{Available: false, OS: osName, Arch: arch}
	})

	h := srv.Handler()

	// 1. Node token can query /api/nodes/binary/meta
	reqMeta := httptest.NewRequest(http.MethodGet, "/api/nodes/binary/meta?os=windows&arch=amd64", nil)
	reqMeta.Header.Set("X-AGU-Node-Token", nodeToken)
	recMeta := httptest.NewRecorder()
	h.ServeHTTP(recMeta, reqMeta)
	if recMeta.Code != http.StatusOK {
		t.Fatalf("binary meta status=%d body=%s", recMeta.Code, recMeta.Body.String())
	}
	var gotMeta nodes.BinaryMeta
	if err := json.Unmarshal(recMeta.Body.Bytes(), &gotMeta); err != nil {
		t.Fatal(err)
	}
	if !gotMeta.Available || gotMeta.SHA256 != binSHA || gotMeta.Size != binSize {
		t.Fatalf("unexpected meta: %+v", gotMeta)
	}

	// 2. Node token can download /api/nodes/binary/download uncompressed even when Accept-Encoding: gzip
	reqDL := httptest.NewRequest(http.MethodGet, "/api/nodes/binary/download?os=windows&arch=amd64", nil)
	reqDL.Header.Set("X-AGU-Node-Token", nodeToken)
	reqDL.Header.Set("Accept-Encoding", "gzip")
	recDL := httptest.NewRecorder()
	h.ServeHTTP(recDL, reqDL)
	if recDL.Code != http.StatusOK {
		t.Fatalf("binary download status=%d body=%s", recDL.Code, recDL.Body.String())
	}
	if recDL.Header().Get("Content-Encoding") != "" {
		t.Fatalf("expected binary download to bypass gzip, got Content-Encoding=%q", recDL.Header().Get("Content-Encoding"))
	}
	if recDL.Header().Get("X-AGU-Binary-SHA256") != binSHA || !bytes.Equal(recDL.Body.Bytes(), fakeWinBin) {
		t.Fatalf("downloaded payload or SHA header mismatch")
	}

	// 3. Node token MUST be forbidden from calling POST /api/nodes/{id}/update
	reqNodeUpd := httptest.NewRequest(http.MethodPost, "/api/nodes/"+node.ID+"/update", strings.NewReader(`{}`))
	reqNodeUpd.Header.Set("X-AGU-Node-Token", nodeToken)
	reqNodeUpd.Header.Set("Content-Type", "application/json")
	recNodeUpd := httptest.NewRecorder()
	h.ServeHTTP(recNodeUpd, reqNodeUpd)
	if recNodeUpd.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for node token on POST /api/nodes/{id}/update, got %d", recNodeUpd.Code)
	}

	// 4. Invalid platform returns 400
	reqBad := httptest.NewRequest(http.MethodGet, "/api/nodes/binary/meta?os=../../etc&arch=amd64", nil)
	reqBad.Header.Set("X-AGU-Node-Token", nodeToken)
	recBad := httptest.NewRecorder()
	h.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid platform, got %d", recBad.Code)
	}

	// 5. Admin calling POST /api/nodes/{id}/update on offline node returns 409 Conflict
	reqAdmUpd := httptest.NewRequest(http.MethodPost, "/api/nodes/"+node.ID+"/update", strings.NewReader(`{}`))
	reqAdmUpd.Header.Set("Authorization", "Bearer "+adminSes)
	reqAdmUpd.Header.Set("Content-Type", "application/json")
	recAdmUpd := httptest.NewRecorder()
	h.ServeHTTP(recAdmUpd, reqAdmUpd)
	if recAdmUpd.Code != http.StatusConflict {
		t.Fatalf("expected 409 for offline node update, got %d body=%s", recAdmUpd.Code, recAdmUpd.Body.String())
	}
}

func TestNodeAllowedEnginesRestrictionAndEnforcement(t *testing.T) {
	dir := t.TempDir()
	projRoot := filepath.Join(dir, "repo")
	if err := os.MkdirAll(projRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(dir, ".local")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Provider = "mock"
	cfg.Path = filepath.Join(dataDir, "settings.json")
	cfg.Server.ArtifactDir = filepath.Join(dataDir, "artifacts")
	cfg.Server.UploadDir = filepath.Join(dataDir, "uploads")
	cfg.Server.CacheDir = filepath.Join(dataDir, "cache")
	cfg.Server.InternalToken = "internal-test-tok"

	store, err := storage.Open(filepath.Join(dataDir, "agu.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	hub := bus.New()
	rt := agent.New(store, cfg, providers.NewMock(), hub)
	if err := rt.Start(); err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	srv := New(store, rt, cfg, hub)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx := context.Background()
	p, err := store.CreateProject(ctx, "AllowlistProj", projRoot, "", "", true)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Create remote node restricted to claude only (even if defaultEngine="agy" is sent, snaps to claude)
	createResp, err := http.Post(ts.URL+"/api/nodes", "application/json",
		strings.NewReader(`{"name":"ClaudeOnly","defaultEngine":"agy","allowedEngines":["claude"]}`))
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		Node domain.NodeInfo `json:"node"`
	}
	if err := json.NewDecoder(createResp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	_ = createResp.Body.Close()
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/nodes status=%d", createResp.StatusCode)
	}
	if len(created.Node.AllowedEngines) != 1 || created.Node.AllowedEngines[0] != "claude" || created.Node.DefaultEngine != "claude" {
		t.Fatalf("unexpected created node allowlist/default: %+v", created.Node)
	}

	// 2. Creating a thread with disallowed engine ("agy") on ClaudeOnly node MUST return 400
	badThreadResp, err := http.Post(ts.URL+"/api/projects/"+p.ID+"/threads", "application/json",
		strings.NewReader(`{"title":"误选agy","task":"test","nodeId":"`+created.Node.ID+`","engine":"agy"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = badThreadResp.Body.Close()
	if badThreadResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 when selecting disallowed engine on remote node, got %d", badThreadResp.StatusCode)
	}

	// 3. Restrict local node to agy+codex via PATCH /api/nodes/local and verify persistence + rejection of claude
	patchLocalReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/nodes/local",
		strings.NewReader(`{"allowedEngines":["agy","codex"],"defaultEngine":"codex"}`))
	patchLocalReq.Header.Set("Content-Type", "application/json")
	patchLocalResp, err := http.DefaultClient.Do(patchLocalReq)
	if err != nil {
		t.Fatal(err)
	}
	var localInfo domain.NodeInfo
	if err := json.NewDecoder(patchLocalResp.Body).Decode(&localInfo); err != nil {
		t.Fatal(err)
	}
	_ = patchLocalResp.Body.Close()
	if patchLocalResp.StatusCode != http.StatusOK || len(localInfo.AllowedEngines) != 2 || localInfo.AllowedEngines[0] != "agy" || localInfo.AllowedEngines[1] != "codex" || localInfo.DefaultEngine != "codex" {
		t.Fatalf("unexpected local patch response: code=%d info=%+v", patchLocalResp.StatusCode, localInfo)
	}
	reloadedCfg, err := config.Load(cfg.Path)
	if err != nil || len(reloadedCfg.CLI.AllowedEngines) != 2 || reloadedCfg.CLI.AllowedEngines[1] != "codex" || reloadedCfg.CLI.Engine != "codex" {
		t.Fatalf("expected local allowedEngines + codex default persisted in settings.json, got %+v engine=%q err=%v", reloadedCfg.CLI.AllowedEngines, reloadedCfg.CLI.Engine, err)
	}

	// Disallowed claude on local MUST fail with 400
	badLocalResp, err := http.Post(ts.URL+"/api/projects/"+p.ID+"/threads", "application/json",
		strings.NewReader(`{"title":"本机误选claude","task":"test","nodeId":"local","engine":"claude"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = badLocalResp.Body.Close()
	if badLocalResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 when selecting disallowed engine on local node, got %d", badLocalResp.StatusCode)
	}

	// Allowed agy on local succeeds
	okLocalResp, err := http.Post(ts.URL+"/api/projects/"+p.ID+"/threads", "application/json",
		strings.NewReader(`{"title":"本机agy","task":"test","nodeId":"local","engine":"agy"}`))
	if err != nil {
		t.Fatal(err)
	}
	var okTh domain.Thread
	if err := json.NewDecoder(okLocalResp.Body).Decode(&okTh); err != nil {
		t.Fatal(err)
	}
	_ = okLocalResp.Body.Close()
	if okLocalResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for allowed local agy thread, got %d", okLocalResp.StatusCode)
	}

	// 4. Switching thread target to ClaudeOnly with disallowed explicit engine returns 400
	badTargetReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/threads/"+okTh.ID+"/target",
		strings.NewReader(`{"nodeId":"`+created.Node.ID+`","engine":"gemini-cli"}`))
	badTargetReq.Header.Set("Content-Type", "application/json")
	badTargetResp, err := http.DefaultClient.Do(badTargetReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = badTargetResp.Body.Close()
	if badTargetResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for disallowed target switch, got %d", badTargetResp.StatusCode)
	}

	// 5. Switching node without specifying engine auto-clears incompatible old engine ("agy") -> ""
	switchNodeReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/threads/"+okTh.ID+"/target",
		strings.NewReader(`{"nodeId":"`+created.Node.ID+`"}`))
	switchNodeReq.Header.Set("Content-Type", "application/json")
	switchNodeResp, err := http.DefaultClient.Do(switchNodeReq)
	if err != nil {
		t.Fatal(err)
	}
	var switchedTh domain.Thread
	if err := json.NewDecoder(switchNodeResp.Body).Decode(&switchedTh); err != nil {
		t.Fatal(err)
	}
	_ = switchNodeResp.Body.Close()
	if switchNodeResp.StatusCode != http.StatusOK || switchedTh.NodeID != created.Node.ID || switchedTh.Engine != "" {
		t.Fatalf("expected smooth node switch resetting incompatible engine, code=%d th=%+v", switchNodeResp.StatusCode, switchedTh)
	}

	// 6. Clearing allowlist restores all engines
	clearReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/nodes/"+created.Node.ID,
		strings.NewReader(`{"allowedEngines":[]}`))
	clearReq.Header.Set("Content-Type", "application/json")
	clearResp, err := http.DefaultClient.Do(clearReq)
	if err != nil {
		t.Fatal(err)
	}
	var clearedNode domain.NodeInfo
	if err := json.NewDecoder(clearResp.Body).Decode(&clearedNode); err != nil {
		t.Fatal(err)
	}
	_ = clearResp.Body.Close()
	if clearResp.StatusCode != http.StatusOK || len(clearedNode.AllowedEngines) != 0 {
		t.Fatalf("expected cleared allowedEngines, code=%d node=%+v", clearResp.StatusCode, clearedNode)
	}
}
