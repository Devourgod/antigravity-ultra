package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agu/internal/bus"
	"agu/internal/config"
	"agu/internal/domain"
	"agu/internal/providers"
	"agu/internal/storage"
)

func newTestRuntime(t *testing.T) (*Runtime, *storage.Store, domain.Project) {
	t.Helper()
	tmp := t.TempDir()
	store, err := storage.Open(filepath.Join(tmp, "agu.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	cfg := config.Default()
	cfg.Provider = "mock"
	cfg.Coordinator.BatchWindowMS = 20
	cfg.Server.ArtifactDir = filepath.Join(tmp, "artifacts")
	cfg.Server.UploadDir = filepath.Join(tmp, "uploads")
	cfg.Server.WorktreeDir = filepath.Join(tmp, "worktrees")
	cfg.Path = filepath.Join(tmp, "settings.json")

	hub := bus.New()
	rt := New(store, cfg, providers.NewMock(), hub)
	if err := rt.Start(); err != nil {
		t.Fatalf("start runtime: %v", err)
	}
	t.Cleanup(rt.Close)

	projRoot := filepath.Join(tmp, "repo")
	p, err := store.CreateProject(context.Background(), "TestProj", projRoot, "Ship v2", "")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	return rt, store, p
}

func waitUntil(t *testing.T, timeout time.Duration, check func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for: %s", msg)
}

func TestCoordinatorDispatchAndMockACPLifecycle(t *testing.T) {
	rt, store, p := newTestRuntime(t)
	ctx := context.Background()

	_, err := rt.SubmitUserMessage(ctx, p.ID, "", "优化工作台界面排版", "user", "op_dispatch_1", "[]")
	if err != nil {
		t.Fatalf("submit message: %v", err)
	}

	var sessionID string
	waitUntil(t, 8*time.Second, func() bool {
		threads, _ := store.ListThreads(ctx, p.ID, true)
		if len(threads) == 0 {
			return false
		}
		sessionID = threads[0].ID
		return threads[0].Status == domain.StatusCompleted
	}, "session completion")

	acts, err := store.ListActivities(ctx, sessionID, 50)
	if err != nil || len(acts) < 2 {
		t.Fatalf("expected recorded ACP activities, got %d err=%v", len(acts), err)
	}
	todos, err := store.ListTodos(ctx, sessionID)
	if err != nil || len(todos) == 0 {
		t.Fatalf("expected todos, got %d err=%v", len(todos), err)
	}
	for _, td := range todos {
		if td.Status != "done" {
			t.Fatalf("expected all todos done, got %+v", td)
		}
	}
	arts, err := store.ListArtifacts(ctx, p.ID)
	if err != nil || len(arts) == 0 {
		t.Fatalf("expected published artifact, got %d err=%v", len(arts), err)
	}

	// Verify proactive butler report was posted into Coordinator chat citing the finished session title
	coord, err := store.CoordinatorThread(ctx, p.ID)
	if err != nil {
		t.Fatalf("coordinator thread: %v", err)
	}
	finishedThread, err := store.GetThread(ctx, sessionID)
	if err != nil {
		t.Fatalf("get finished thread: %v", err)
	}
	waitUntil(t, 6*time.Second, func() bool {
		msgs, _ := store.ListMessages(ctx, coord.ID, 20)
		for _, m := range msgs {
			if m.Role == "assistant" && m.Kind == "chat" && len(m.Body) > 0 &&
				strings.Contains(m.Body, finishedThread.Title) &&
				strings.Contains(m.Body, "agu-artifact://") {
				return true
			}
		}
		return false
	}, "proactive butler completion report with artifact link in coordinator chat")

	// Independent verify session
	vth, err := rt.SpawnVerify(ctx, sessionID, "确认单元测试通过")
	if err != nil {
		t.Fatalf("spawn verify: %v", err)
	}
	waitUntil(t, 8*time.Second, func() bool {
		th, err := store.GetThread(ctx, vth.ID)
		return err == nil && th.Status == domain.StatusCompleted
	}, "verify session completion")
}

func TestDecisionAndPermissionResumeFlow(t *testing.T) {
	rt, store, p := newTestRuntime(t)
	ctx := context.Background()

	// 1. Decision card flow
	th, err := rt.CreateSession(ctx, p.ID, "", "风格选择", "帮我做界面选择方案", domain.ModeWork, false, "[]")
	if err != nil {
		t.Fatalf("create decision session: %v", err)
	}
	var decID string
	waitUntil(t, 6*time.Second, func() bool {
		cur, _ := store.GetThread(ctx, th.ID)
		if cur.Status != domain.StatusWaitingDecision {
			return false
		}
		decs, _ := store.ListDecisions(ctx, th.ID, 5)
		if len(decs) > 0 && decs[0].Status == "pending" {
			decID = decs[0].ID
			return true
		}
		return false
	}, "waiting_decision")

	if err := rt.Decide(ctx, th.ID, decID, "obsidian"); err != nil {
		t.Fatalf("decide: %v", err)
	}
	waitUntil(t, 6*time.Second, func() bool {
		cur, _ := store.GetThread(ctx, th.ID)
		return cur.Status == domain.StatusCompleted
	}, "decision session completed")

	// 2. Permission card flow
	pth, err := rt.CreateSession(ctx, p.ID, "", "推送测试", "请 git push 发布", domain.ModeWork, false, "[]")
	if err != nil {
		t.Fatalf("create perm session: %v", err)
	}
	var permID string
	waitUntil(t, 6*time.Second, func() bool {
		cur, _ := store.GetThread(ctx, pth.ID)
		if cur.Status != domain.StatusWaitingPermission {
			return false
		}
		perms, _ := store.ListPermissions(ctx, pth.ID, 5)
		if len(perms) > 0 && perms[0].Status == "pending" {
			permID = perms[0].ID
			return true
		}
		return false
	}, "waiting_permission")

	if _, err := rt.DecidePermission(ctx, permID, "allow_once"); err != nil {
		t.Fatalf("decide permission: %v", err)
	}
	waitUntil(t, 6*time.Second, func() bool {
		cur, _ := store.GetThread(ctx, pth.ID)
		return cur.Status == domain.StatusCompleted
	}, "permission session completed")
}

func TestCoordinatorReportOnlyIncludesTurnArtifacts(t *testing.T) {
	rt, store, p := newTestRuntime(t)
	ctx := context.Background()

	th, err := store.CreateThread(ctx, p.ID, domain.ThreadSession, "", "开发迭代", domain.ModeWork)
	if err != nil {
		t.Fatal(err)
	}
	oldArt, _, err := rt.publishArtifactRecord(ctx, th.ID, "markdown", "历史旧报告.md", "# 旧报告\n内容")
	if err != nil {
		t.Fatal(err)
	}

	// Simulate a code-only turn with zero new artifacts
	snapBefore := rt.threadArtifactSnapshot(ctx, p.ID, th.ID)
	if changed := rt.artifactsChangedSince(ctx, p.ID, th.ID, snapBefore); len(changed) != 0 {
		t.Fatalf("expected 0 changed artifacts, got %v", changed)
	}
	arts, _ := rt.threadDeliverables(ctx, p, th, nil, true)
	if len(arts) != 0 {
		t.Fatalf("code-only turn must not inherit old artifacts, got %+v", arts)
	}

	// Simulate a turn that publishes 1 new artifact: only the new one should be returned
	newArt, _, err := rt.publishArtifactRecord(ctx, th.ID, "markdown", "本轮路线图.md", "# 路线图\n内容")
	if err != nil {
		t.Fatal(err)
	}
	changed := rt.artifactsChangedSince(ctx, p.ID, th.ID, snapBefore)
	if len(changed) != 1 || changed[0] != newArt.ID {
		t.Fatalf("expected only %s changed, got %v", newArt.ID, changed)
	}
	arts, _ = rt.threadDeliverables(ctx, p, th, changed, true)
	if len(arts) != 1 || arts[0].ID != newArt.ID || arts[0].ID == oldArt.ID {
		t.Fatalf("expected only new artifact %s, got %+v", newArt.ID, arts)
	}
}

type multiDispatchProvider struct{}

func (multiDispatchProvider) Name() string { return "multi-dispatch-test" }
func (multiDispatchProvider) Stream(_ context.Context, _ providers.Request, _ func(providers.Delta)) (providers.Result, error) {
	return providers.Result{
		ToolCalls: []providers.ToolCall{
			{
				ID:   "call_1",
				Type: "function",
				Function: providers.FunctionCall{
					Name:      "dispatch",
					Arguments: `{"title":"前端摇杆优化","brief":"优化 apps/web/src/ui 摇杆布局"}`,
				},
			},
			{
				ID:   "call_2",
				Type: "function",
				Function: providers.FunctionCall{
					Name:      "dispatch",
					Arguments: `{"title":"像素音效系统","brief":"在 packages/audio 实现 8-bit 音效"}`,
				},
			},
		},
	}, nil
}

func TestCoordinatorParallelDispatchAndWorkspaceLedger(t *testing.T) {
	rt, store, p := newTestRuntime(t)
	ctx := context.Background()

	// Swap in test provider that emits 2 parallel dispatches in a single coordinator turn
	rt.cfgMu.Lock()
	rt.prov = multiDispatchProvider{}
	rt.cfgMu.Unlock()

	coord, err := store.CoordinatorThread(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: coord.ID, Role: "user", Kind: "chat", Body: "同时推进摇杆优化和 8-bit 音效系统",
	}); err != nil {
		t.Fatal(err)
	}

	if err := rt.runCoordinator(ctx, p.ID); err != nil {
		t.Fatalf("runCoordinator failed: %v", err)
	}

	threads, err := store.ListThreads(ctx, p.ID, true)
	if err != nil || len(threads) != 2 {
		t.Fatalf("expected 2 parallel dispatched sessions, got %d (err=%v)", len(threads), err)
	}
	msgs, err := store.ListMessages(ctx, coord.ID, 10)
	if err != nil || len(msgs) < 2 {
		t.Fatalf("expected coordinator reply, got %d", len(msgs))
	}
	last := msgs[len(msgs)-1].Body
	if !strings.Contains(last, "前端摇杆优化") || !strings.Contains(last, "像素音效系统") {
		t.Fatalf("expected combined coordinator reply citing both titles, got %q", last)
	}

	// Verify buildWorkspaceLedger surfaces active sibling session to the other thread
	ledger := rt.buildWorkspaceLedger(ctx, p, threads[0].ID)
	if !strings.Contains(ledger, threads[1].Title) {
		t.Fatalf("expected workspace ledger to cite sibling session %q, got %q", threads[1].Title, ledger)
	}
}

type verbatimRouterProvider struct {
	mode     string // "dispatch" | "forward"
	threadID string
}

func (p verbatimRouterProvider) Name() string { return "verbatim-router-test" }
func (p verbatimRouterProvider) Stream(_ context.Context, _ providers.Request, _ func(providers.Delta)) (providers.Result, error) {
	if p.mode == "forward" {
		args, _ := json.Marshal(map[string]any{
			"thread_id": p.threadID,
			"reply":     "好，交给 直播带货玩法结合 继续处理。",
		})
		return providers.Result{
			ToolCalls: []providers.ToolCall{{
				ID:       "call_fwd",
				Type:     "function",
				Function: providers.FunctionCall{Name: "forward", Arguments: string(args)},
			}},
		}, nil
	}
	return providers.Result{
		ToolCalls: []providers.ToolCall{{
			ID:   "call_disp",
			Type: "function",
			Function: providers.FunctionCall{
				Name:      "dispatch",
				Arguments: `{"title":"直播带货玩法结合","reply":"好，我开个会话看看怎么结合。"}`,
			},
		}},
	}, nil
}

func TestCoordinatorVerbatimRoutingAndPinnedSessionMemory(t *testing.T) {
	rt, store, p := newTestRuntime(t)
	ctx := context.Background()

	if _, err := store.WriteMemory(ctx, p.ID, "project/rules.md", "核心规范", "任何开发", "PINNED_2LAYER_BODY_777", "[]", "coordinator", true, "user"); err != nil {
		t.Fatalf("write pinned memory: %v", err)
	}
	coord, err := store.CoordinatorThread(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate 2 rapid batched user messages before coordinator runs.
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: coord.ID, Role: "user", Kind: "chat", Body: "玩家想玩直播带货赚钱",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: coord.ID, Role: "user", Kind: "chat", Body: "怎么结合？",
	}); err != nil {
		t.Fatal(err)
	}

	rt.cfgMu.Lock()
	rt.prov = verbatimRouterProvider{mode: "dispatch"}
	rt.cfgMu.Unlock()
	if err := rt.runCoordinator(ctx, p.ID); err != nil {
		t.Fatalf("runCoordinator dispatch failed: %v", err)
	}

	threads, err := store.ListThreads(ctx, p.ID, true)
	if err != nil || len(threads) != 1 {
		t.Fatalf("expected 1 dispatched thread, got %d (err=%v)", len(threads), err)
	}
	msgs, err := store.ListMessages(ctx, threads[0].ID, 10)
	if err != nil || len(msgs) == 0 {
		t.Fatalf("expected initial message in session, got %d err=%v", len(msgs), err)
	}
	wantDispatch := "玩家想玩直播带货赚钱\n怎么结合？"
	if msgs[0].Body != wantDispatch {
		t.Fatalf("expected exact verbatim batched dispatch body %q, got %q", wantDispatch, msgs[0].Body)
	}

	// Verify 2-layer fresh session prompt inlines pinned memory full body and separates cold-start history from latest turn.
	prompt := rt.buildSessionPrompt(ctx, threads[0], p, p.Root, false)
	if !strings.Contains(prompt, "PINNED_2LAYER_BODY_777") {
		t.Fatalf("expected fresh 2-layer session prompt to inline pinned memory body, got:\n%s", prompt)
	}

	// Simulate an earlier assistant completion report followed by a new user turn, then verify cold-start separation.
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: threads[0].ID, Role: "assistant", Kind: "report", Body: "第一阶段摇杆功能已完成交付。",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: threads[0].ID, Role: "user", Kind: "chat", Body: "加一个自动横屏全屏按钮",
	}); err != nil {
		t.Fatal(err)
	}
	coldPrompt := rt.buildSessionPrompt(ctx, threads[0], p, p.Root, false)
	if !strings.Contains(coldPrompt, "早期对话脉络") || !strings.Contains(coldPrompt, "第一阶段摇杆功能已完成交付") || !strings.Contains(coldPrompt, "=== 本轮最新指令") {
		t.Fatalf("expected cold-start prompt to separate completed history from latest instruction, got:\n%s", coldPrompt)
	}

	// Now test forward omitting message -> exact verbatim follow-up text.
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: coord.ID, Role: "user", Kind: "chat", Body: "按钮放右下角就行",
	}); err != nil {
		t.Fatal(err)
	}
	rt.cfgMu.Lock()
	rt.prov = verbatimRouterProvider{mode: "forward", threadID: threads[0].ID}
	rt.cfgMu.Unlock()
	if err := rt.runCoordinator(ctx, p.ID); err != nil {
		t.Fatalf("runCoordinator forward failed: %v", err)
	}

	msgs, err = store.ListMessages(ctx, threads[0].ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	foundVerbatimForward := false
	for _, m := range msgs {
		if m.Role == "user" && m.Body == "按钮放右下角就行" {
			foundVerbatimForward = true
			break
		}
	}
	if !foundVerbatimForward {
		t.Fatalf("expected exact verbatim forwarded message, got %+v", msgs)
	}
}

func TestMidRunInterruptSteerAndResetContext(t *testing.T) {
	rt, store, p := newTestRuntime(t)
	ctx := context.Background()

	// 1. Start a slow session and interrupt mid-run with a new steering message.
	th, err := rt.CreateSession(ctx, p.ID, "", "按钮布局调整", "长任务：按旧方案做大改动", domain.ModeWork, false, "[]")
	if err != nil {
		t.Fatalf("create slow session: %v", err)
	}
	waitUntil(t, 5*time.Second, func() bool {
		rt.mu.Lock()
		_, active := rt.activeRuns[th.ID]
		rt.mu.Unlock()
		return active
	}, "slow session active run")

	if _, err := rt.SubmitThreadMessage(ctx, p.ID, th.ID, "停一下，按钮直接放右下角就行", "op_steer_1", "[]", "管理员", true); err != nil {
		t.Fatalf("interrupt steer submit failed: %v", err)
	}

	// Verify the interrupted turn was cancelled and a steered follow-up turn ran to completion automatically.
	waitUntil(t, 10*time.Second, func() bool {
		cur, err := store.GetThread(ctx, th.ID)
		if err != nil || cur.Status != domain.StatusCompleted {
			return false
		}
		msgs, _ := store.ListMessages(ctx, th.ID, 20)
		for _, m := range msgs {
			if m.Role == "assistant" && strings.TrimSpace(m.Body) != "" {
				return true
			}
		}
		return false
	}, "steered follow-up completion after mid-run interrupt")

	cur, err := store.GetThread(ctx, th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cur.CLISessionID == "" {
		t.Fatalf("expected synthetic mock CLISessionID to be recorded on completed thread")
	}

	// Verify interrupted prompt wording on both resumed and cold-start paths.
	resumedPrompt := rt.buildSessionPrompt(ctx, cur, p, p.Root, true, true)
	if !strings.Contains(resumedPrompt, "中途打断了上一轮") || !strings.Contains(resumedPrompt, "按钮直接放右下角就行") {
		t.Fatalf("expected interrupted steering note in resumed prompt, got:\n%s", resumedPrompt)
	}
	coldPrompt := rt.buildSessionPrompt(ctx, cur, p, p.Root, false, true)
	if !strings.Contains(coldPrompt, "中途打断了上一轮") {
		t.Fatalf("expected interrupted steering note in cold prompt, got:\n%s", coldPrompt)
	}

	// 2. Test queued message + InterruptThread (resume=true).
	if _, err := rt.SubmitThreadMessage(ctx, p.ID, th.ID, "长任务：第二轮慢跑", "op_slow_2", "[]", "管理员", false); err != nil {
		t.Fatalf("submit slow turn 2: %v", err)
	}
	waitUntil(t, 5*time.Second, func() bool {
		rt.mu.Lock()
		_, active := rt.activeRuns[th.ID]
		rt.mu.Unlock()
		return active
	}, "second slow session active run")
	if _, err := rt.SubmitThreadMessage(ctx, p.ID, th.ID, "不用慢跑了，改成简单文案", "op_queued_2", "[]", "管理员", false); err != nil {
		t.Fatalf("queue follow-up: %v", err)
	}
	if err := rt.InterruptThread(ctx, th.ID); err != nil {
		t.Fatalf("InterruptThread failed: %v", err)
	}
	waitUntil(t, 10*time.Second, func() bool {
		c, err := store.GetThread(ctx, th.ID)
		return err == nil && c.Status == domain.StatusCompleted
	}, "queued follow-up completion via InterruptThread")
}

func TestIsTransientUpstreamErrorText(t *testing.T) {
	if !isTransientUpstreamErrorText("⚠ NOT_FOUND (code 404): Requested entity was not found.") {
		t.Fatalf("expected 404 banner to be detected as transient upstream error")
	}
	if !isTransientUpstreamErrorText("⚠ UNAVAILABLE (code 503): Service temporarily unavailable") {
		t.Fatalf("expected 503 banner to be detected as transient upstream error")
	}
	if isTransientUpstreamErrorText("已完成排查，刚才看到上游返回过 NOT_FOUND (code 404)，现已修复。") {
		t.Fatalf("normal assistant reply mentioning 404 should not trigger transient retry")
	}
}

func TestIsValidModelName(t *testing.T) {
	for _, valid := range []string{"", "gpt-6.3-astra", "gpt-6.3-astra@xhigh", "gpt-6.2-sol@max", "claude-sonnet-4-6", "gemini-4-neon-high"} {
		if !IsValidModelName(valid) {
			t.Fatalf("expected %q to be valid", valid)
		}
	}
	for _, invalid := range []string{"@bad", "bad model", "bad;rm", "bad$1"} {
		if IsValidModelName(invalid) {
			t.Fatalf("expected %q to be invalid", invalid)
		}
	}
}
