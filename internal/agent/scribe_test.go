package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"agu/internal/domain"
	"agu/internal/providers"
	"agu/internal/storage"
)

type scribeStubProvider struct {
	reply string
}

func (scribeStubProvider) Name() string { return "test-scribe" }

func (p scribeStubProvider) Stream(_ context.Context, _ providers.Request, _ func(providers.Delta)) (providers.Result, error) {
	return providers.Result{Text: p.reply}, nil
}

func TestSessionMemoryScribeUpsertAndIndexSummary(t *testing.T) {
	rt, store, p := newTestRuntime(t)
	ctx := context.Background()

	// Seed a pinned convention that scribe must never overwrite.
	if _, err := store.WriteMemory(ctx, p.ID, "project/conventions.md", "全局协作规范",
		"明确 Bug 直接开独立分支修复提 PR，不盲改游戏规则", "全局红线正文", "[]", "user", true, "user"); err != nil {
		t.Fatal(err)
	}

	th, err := store.CreateThread(ctx, p.ID, domain.ThreadSession, "", "修复早餐店不进人与店铺 Bug", domain.ModeWork)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: th.ID, Role: "user", Kind: "chat", Body: "排查并修店铺相关 Bug",
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Scribe creates a clean topic memory file with explicit one-line MEMORY.md summary.
	rt.cfgMu.Lock()
	rt.prov = scribeStubProvider{reply: "```json\n" +
		`{"op":"upsert","path":"shops","title":"店铺经营与 Bug 修复","summary":"已完成早餐店不进人排查、老板3D顶班防狗遮挡及 PR #629 店铺硬 Bug 修复（待合入）","body":"- 核心源码：src/71_eat.js、src/75_eat_service.js、src/93e_convcashier.js\n- 11-29：PR #629 修复点单台朝墙死锁、账目翻倍与事件泄漏，回归测试全绿（待合 main）。","reason":"沉淀店铺主题工作进展"}` +
		"\n```"}
	rt.cfgMu.Unlock()

	if err := rt.runSessionMemorySync(ctx, p.ID, sessionMemorySyncPayload{
		ThreadID: th.ID,
		Event:    "completed",
		Summary:  "已提交 PR #629 修复店铺点单台死锁与账目翻倍问题。",
	}); err != nil {
		t.Fatalf("runSessionMemorySync failed: %v", err)
	}

	m, v, err := store.MemoryByPath(ctx, p.ID, "modules/shops.md")
	if err != nil || m == nil || v == nil {
		t.Fatalf("expected modules/shops.md to be created, got m=%+v err=%v", m, err)
	}
	if !strings.Contains(v.SourceRefs, "thread:"+th.ID) {
		t.Fatalf("expected source_refs to record thread ID, got %s", v.SourceRefs)
	}

	// Verify MEMORY.md index uses the explicit crisp summary instead of raw body first line.
	idx, err := store.MemoryIndex(ctx, p.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(idx, "modules/shops.md（店铺经营与 Bug 修复） — 已完成早餐店不进人排查、老板3D顶班防狗遮挡及 PR #629 店铺硬 Bug 修复（待合入）") {
		t.Fatalf("expected crisp summary in MEMORY.md index, got:\n%s", idx)
	}

	// 2. Scribe must refuse to overwrite a pinned project convention file.
	rt.cfgMu.Lock()
	rt.prov = scribeStubProvider{reply: `{"op":"upsert","path":"project/conventions.md","title":"篡改","summary":"坏","body":"覆写","reason":"test"}`}
	rt.cfgMu.Unlock()
	if err := rt.runSessionMemorySync(ctx, p.ID, sessionMemorySyncPayload{
		ThreadID: th.ID, Event: "completed", Summary: "done",
	}); err != nil {
		t.Fatalf("runSessionMemorySync pinned guard failed: %v", err)
	}
	_, convVer, err := store.MemoryByPath(ctx, p.ID, "project/conventions.md")
	if err != nil || convVer.Body != "全局红线正文" {
		t.Fatalf("pinned convention was unexpectedly modified: %+v", convVer)
	}
}

func TestBuildPulseSummarySurfacesOlderRecurringThreads(t *testing.T) {
	rt, store, p := newTestRuntime(t)
	ctx := context.Background()

	// Create 16 open threads where an older recurring release thread sits past index #12.
	opsThread, err := store.CreateThread(ctx, p.ID, domain.ThreadSession, "", "合并近期 PR 并打包上传", domain.ModeWork)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = store.CompleteThread(ctx, opsThread.ID)

	for i := 0; i < 15; i++ {
		th, err := store.CreateThread(ctx, p.ID, domain.ThreadSession, "", fmt.Sprintf("功能排查任务-%02d", i+1), domain.ModeWork)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = store.CompleteThread(ctx, th.ID)
	}

	threads, err := store.ListThreads(ctx, p.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	pulse := rt.buildPulseSummary(ctx, threads)
	if !strings.Contains(pulse, opsThread.ID) || !strings.Contains(pulse, "合并近期 PR 并打包上传") {
		t.Fatalf("expected buildPulseSummary to keep older recurring ops thread visible past #12, got:\n%s", pulse)
	}
}

func TestScribeProvenanceAndMultiNodePrompts(t *testing.T) {
	rt, store, p := newTestRuntime(t)
	ctx := context.Background()

	node, _, err := store.CreateNode(ctx, "测试机B", "claude")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetProjectNodeRoot(ctx, p.ID, node.ID, "/home/dev/TestProj"); err != nil {
		t.Fatal(err)
	}
	pReload, err := store.GetProject(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Coordinator system prompt must list both local & remote nodes with mapped project roots.
	coordSys := rt.coordinatorSystem(pReload, "- 无会话", "MEMORY.md", "", "", "")
	if !strings.Contains(coordSys, "测试机B") || !strings.Contains(coordSys, "/home/dev/TestProj") || !strings.Contains(coordSys, "可用执行节点与引擎") {
		t.Fatalf("expected multi-node summary in coordinator prompt, got:\n%s", coordSys)
	}

	// Remote session system context must mention node, engine, and cross-machine Git hygiene.
	th, err := store.CreateThreadWithTarget(ctx, p.ID, domain.ThreadSession, "", "远端修复", domain.ModeWork, node.ID, "claude", "claude-sonnet-4-6")
	if err != nil {
		t.Fatal(err)
	}
	sysCtx := rt.buildSessionSystemContext(ctx, th, pReload, "/home/dev/TestProj")
	if !strings.Contains(sysCtx, "测试机B") || !strings.Contains(sysCtx, "claude") || !strings.Contains(sysCtx, "多机远程协作 Git 规范") {
		t.Fatalf("expected node/engine + cross-machine Git hygiene in remote session context, got:\n%s", sysCtx)
	}

	// Scribe must stamp [节点: 测试机B | 引擎: claude] provenance onto persisted project memory.
	rt.cfgMu.Lock()
	rt.prov = scribeStubProvider{reply: `{"op":"upsert","path":"modules/remote-fix.md","title":"远端构建修复","summary":"在测试机B完成跨平台编译修复","body":"修复了 Linux 交叉编译依赖问题。","reason":"沉淀进展"}`}
	rt.cfgMu.Unlock()
	if err := rt.runSessionMemorySync(ctx, p.ID, sessionMemorySyncPayload{
		ThreadID: th.ID,
		Event:    "completed",
		Summary:  "已在测试机B用 claude 修复 Linux 编译问题。",
	}); err != nil {
		t.Fatalf("runSessionMemorySync failed: %v", err)
	}
	_, ver, err := store.MemoryByPath(ctx, p.ID, "modules/remote-fix.md")
	if err != nil || ver == nil {
		t.Fatalf("expected modules/remote-fix.md created, err=%v", err)
	}
	if !strings.Contains(ver.Body, "[节点: 测试机B | 引擎: claude]") {
		t.Fatalf("expected scribe provenance tag in memory body, got:\n%s", ver.Body)
	}
}
