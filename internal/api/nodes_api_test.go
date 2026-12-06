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
