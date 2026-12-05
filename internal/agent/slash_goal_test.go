package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"agu/internal/domain"
	"agu/internal/providers"
	"agu/internal/storage"
)

func TestExtractLeadingSlashCommand(t *testing.T) {
	cases := []struct {
		in       string
		wantCmd  string
		wantArgs string
		wantOK   bool
	}{
		{"/goal 做一个像素风塔防游戏", "goal", "做一个像素风塔防游戏", true},
		{"  /GOAL\n做完并实测", "goal", "做完并实测", true},
		{"/boost 深度重构渲染管线", "boost", "深度重构渲染管线", true},
		{"/grill-me 先对齐关卡设计", "grill-me", "先对齐关卡设计", true},
		{"/compact", "compact", "", true},
		{"/p/prj_1/index.html 看看这个页面", "", "", false},
		{"/usr/local/bin/go test", "", "", false},
		{"普通需求 /goal 不在开头", "", "", false},
		{"/a 太短", "", "", false},
	}
	for _, tc := range cases {
		cmd, args, ok := extractLeadingSlashCommand(tc.in)
		if ok != tc.wantOK || cmd != tc.wantCmd || args != tc.wantArgs {
			t.Fatalf("extractLeadingSlashCommand(%q) = (%q, %q, %v), want (%q, %q, %v)",
				tc.in, cmd, args, ok, tc.wantCmd, tc.wantArgs, tc.wantOK)
		}
	}
}

func TestStripGoalSentinels(t *testing.T) {
	got := stripGoalSentinels("全部功能与浏览器实测均已通过。\n\n<!-- GOAL_COMPLETE -->\n")
	if got != "全部功能与浏览器实测均已通过。" {
		t.Fatalf("unexpected stripped text: %q", got)
	}
	got2 := stripGoalSentinels("已按要求取消任务。<!-- GOAL_CANCELLED -->")
	if got2 != "已按要求取消任务。" {
		t.Fatalf("unexpected stripped cancelled text: %q", got2)
	}
}

func TestBuildSessionPromptNativeSlashPassthrough(t *testing.T) {
	rt, store, p := newTestRuntime(t)
	ctx := context.Background()

	if _, err := store.WriteMemory(ctx, p.ID, "project/rules.md", "核心规范", "始终生效", "PINNED_GAME_SPEC_999", "[]", "user", true, "user"); err != nil {
		t.Fatal(err)
	}

	th, err := store.CreateThread(ctx, p.ID, domain.ThreadSession, "", "[Goal] 塔防游戏", domain.ModeWork)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: th.ID, Role: "user", Kind: "chat", Body: "/goal 做一个像素风塔防游戏并浏览器实测",
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Fresh turn with ACP systemPrompt.append: system context carries pinned memory & rules,
	//    while session/prompt starts strictly at byte 0 with "/goal ".
	sysCtx := rt.buildSessionSystemContext(ctx, th, p, p.Root)
	if !strings.Contains(sysCtx, "PINNED_GAME_SPEC_999") || !strings.Contains(sysCtx, "update_steps") {
		t.Fatalf("expected system context to carry pinned memory & update_steps hint, got:\n%s", sysCtx)
	}
	if strings.Contains(sysCtx, "可用 AGU MCP 工具") {
		t.Fatalf("system context should not repeat MCP tool list in plain text, got:\n%s", sysCtx)
	}
	promptFresh := rt.buildSessionPromptWithMode(ctx, th, p, p.Root, false, true, false, false)
	if !strings.HasPrefix(promptFresh, "/goal 做一个像素风塔防游戏并浏览器实测") {
		t.Fatalf("expected fresh sysInjected prompt to start at byte 0 with /goal, got:\n%s", promptFresh)
	}
	if strings.Contains(promptFresh, "PINNED_GAME_SPEC_999") {
		t.Fatalf("sysInjected user prompt should not duplicate system context:\n%s", promptFresh)
	}

	// 2. Resumed turn with /goal: must stay at byte 0 without "用户发来了新指令" prefix.
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: th.ID, Role: "assistant", Kind: "report", Body: "第一版已完成。",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: th.ID, Role: "user", Kind: "chat", Body: "/goal 补齐音效和三张新地图直到完美",
	}); err != nil {
		t.Fatal(err)
	}
	promptResumedGoal := rt.buildSessionPromptWithMode(ctx, th, p, p.Root, true, false, false, false)
	if !strings.HasPrefix(promptResumedGoal, "/goal 补齐音效和三张新地图直到完美") {
		t.Fatalf("expected resumed /goal prompt to start at byte 0, got:\n%s", promptResumedGoal)
	}
	if strings.Contains(promptResumedGoal, "用户发来了新指令") {
		t.Fatalf("resumed /goal prompt must not prepend wrapper prefix:\n%s", promptResumedGoal)
	}

	// 3. Resumed turn with bare /compact: sent cleanly with no trailing ledger noise.
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: th.ID, Role: "assistant", Kind: "report", Body: "音效和三张地图已完成。",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: th.ID, Role: "user", Kind: "chat", Body: "/compact",
	}); err != nil {
		t.Fatal(err)
	}
	promptCompact := rt.buildSessionPromptWithMode(ctx, th, p, p.Root, true, false, false, false)
	if promptCompact != "/compact" {
		t.Fatalf("expected bare /compact prompt, got %q", promptCompact)
	}

	// 4. Cold-start fallback with earlier history + sysInjected + /boost: /boost still stays at byte 0.
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: th.ID, Role: "assistant", Kind: "report", Body: "已完成上下文压缩。",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: th.ID, Role: "user", Kind: "chat", Body: "/boost 全面优化帧率与内存",
	}); err != nil {
		t.Fatal(err)
	}
	promptColdSlash := rt.buildSessionPromptWithMode(ctx, th, p, p.Root, false, true, false, false)
	if !strings.HasPrefix(promptColdSlash, "/boost 全面优化帧率与内存") || !strings.Contains(promptColdSlash, "早期对话脉络") {
		t.Fatalf("expected cold sysInjected slash prompt to start with /boost and append history, got:\n%s", promptColdSlash)
	}
}

type failIfCalledProvider struct{}

func (failIfCalledProvider) Name() string { return "fail-if-called" }
func (failIfCalledProvider) Stream(context.Context, providers.Request, func(providers.Delta)) (providers.Result, error) {
	return providers.Result{}, errors.New("coordinator LLM should not be invoked for native slash fast-path")
}

func TestCoordinatorNativeSlashFastPath(t *testing.T) {
	rt, store, p := newTestRuntime(t)
	ctx := context.Background()

	coord, err := store.CoordinatorThread(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	const wantCmd = "/goal 一句话做一个赛博朋克像素风肉鸽射击游戏"
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: coord.ID, Role: "user", Kind: "chat", Body: wantCmd,
	}); err != nil {
		t.Fatal(err)
	}

	// Replace coordinator provider with a sentinel that errors if called,
	// proving /goal takes the deterministic zero-latency fast-path.
	rt.cfgMu.Lock()
	rt.prov = failIfCalledProvider{}
	rt.cfgMu.Unlock()

	if err := rt.runCoordinator(ctx, p.ID); err != nil {
		t.Fatalf("runCoordinator fast-path failed: %v", err)
	}

	threads, err := store.ListThreads(ctx, p.ID, false)
	if err != nil || len(threads) != 1 {
		t.Fatalf("expected 1 fast-path session, got %d (err=%v)", len(threads), err)
	}
	if !strings.HasPrefix(threads[0].Title, "[Goal] ") {
		t.Fatalf("expected [Goal] title prefix, got %q", threads[0].Title)
	}
	msgs, err := store.ListMessages(ctx, threads[0].ID, 10)
	if err != nil || len(msgs) == 0 || msgs[0].Body != wantCmd {
		t.Fatalf("expected verbatim /goal message in dispatched session, got %+v", msgs)
	}
	coordMsgs, err := store.ListMessages(ctx, coord.ID, 10)
	if err != nil || len(coordMsgs) < 2 {
		t.Fatalf("expected coordinator dispatch message, got %+v", coordMsgs)
	}
	lastCoord := coordMsgs[len(coordMsgs)-1]
	if lastCoord.Kind != "dispatch" || !strings.Contains(lastCoord.Body, threads[0].Title) {
		t.Fatalf("expected coordinator dispatch reply citing exact thread title, got %+v", lastCoord)
	}
}
