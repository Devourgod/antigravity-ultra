package agent

import (
	"context"
	"strings"
	"testing"

	"agu/internal/config"
	"agu/internal/domain"
	"agu/internal/storage"
)

func TestCustomPromptsOverrideAndFallback(t *testing.T) {
	rt, store, p := newTestRuntime(t)
	ctx := context.Background()

	// 1. Built-in defaults used when overrides are empty
	coordSysDefault := rt.coordinatorSystem(p, "- 无会话", "MEMORY.md", "", "", "")
	if !strings.Contains(coordSysDefault, "像真人同事一样说话") {
		t.Fatalf("expected built-in coordinator rules in default prompt")
	}

	// Studio HQ uses dedicated cross-project coordinator rules + portfolio
	studio, err := store.EnsureStudioProject(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.WriteMemory(ctx, domain.StudioProjectID, "platforms/taptap.md", "TapTap 踩坑", "做 TapTap 上架时", "禁用 CSS inset", "[]", "user", false, "user"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.WriteMemory(ctx, domain.StudioProjectID, "preferences/remote.md", "异地交付", "交付预览时", "禁止 127.0.0.1", "[]", "user", true, "user"); err != nil {
		t.Fatal(err)
	}
	studioSys := rt.coordinatorSystem(studio, "- 无会话", "GLOBAL", "", "", "- [p1] 示例项目")
	if !strings.Contains(studioSys, "工作室总控") || !strings.Contains(studioSys, "示例项目") {
		t.Fatalf("expected studio coordinator prompt + portfolio, got:\n%s", studioSys)
	}

	th, err := store.CreateThread(ctx, p.ID, domain.ThreadSession, "", "测试提示词", domain.ModeWork)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: th.ID, Role: "user", Kind: "chat", Body: "测试一下",
	}); err != nil {
		t.Fatal(err)
	}
	sessDefault := rt.buildSessionPrompt(ctx, th, p, p.Root, false)
	if !strings.Contains(sessDefault, "大白话") {
		t.Fatalf("expected built-in session work rules in default prompt")
	}
	if !strings.Contains(sessDefault, "global:platforms/taptap.md") || !strings.Contains(sessDefault, "禁止 127.0.0.1") {
		t.Fatalf("expected inheriting project session to receive global memory index & pinned rule, got:\n%s", sessDefault)
	}
	pNoGlobal := p
	pNoGlobal.InheritGlobalMemory = false
	sessNoGlobal := rt.buildSessionPrompt(ctx, th, pNoGlobal, p.Root, false)
	if strings.Contains(sessNoGlobal, "global:platforms/taptap.md") {
		t.Fatalf("expected opt-out project session NOT to receive global memory, got:\n%s", sessNoGlobal)
	}

	// 2. Apply custom overrides via UpdateConfig (hot reload)
	cfg := rt.Config()
	cfg.Prompts = config.PromptsConfig{
		Coordinator: "自定义协调器原则：优先用一句大白话答复。",
		SessionWork: "自定义会话原则：每次回复控制在 5 句话以内。",
	}
	if err := rt.UpdateConfig(cfg); err != nil {
		t.Fatal(err)
	}

	coordSysCustom := rt.coordinatorSystem(p, "- 会话A", "MEMORY.md", "", "", "")
	if !strings.Contains(coordSysCustom, "自定义协调器原则") || !strings.Contains(coordSysCustom, "当前项目会话脉搏") {
		t.Fatalf("expected custom coordinator prompt + auto-injected pulse, got:\n%s", coordSysCustom)
	}
	if strings.Contains(coordSysCustom, "像真人同事一样说话") {
		t.Fatalf("default coordinator rules should be replaced by custom rules")
	}

	sessCustom := rt.buildSessionPrompt(ctx, th, p, p.Root, false)
	if !strings.Contains(sessCustom, "自定义会话原则") || !strings.Contains(sessCustom, "update_steps") {
		t.Fatalf("expected custom session prompt + update_steps note, got:\n%s", sessCustom)
	}
	if strings.Contains(sessCustom, "可用 AGU MCP 工具") {
		t.Fatalf("redundant MCP tool list should not be injected into prompt text, got:\n%s", sessCustom)
	}

	// Read-only guardrail stays enforced even with custom work rules
	thRO, err := store.CreateThread(ctx, p.ID, domain.ThreadSession, "", "只读测试", domain.ModeReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	sessRO := rt.buildSessionPrompt(ctx, thRO, p, p.Root, false)
	if !strings.Contains(sessRO, "不得修改源码") || !strings.Contains(sessRO, "自定义会话原则") {
		t.Fatalf("expected readonly guardrail + custom rules, got:\n%s", sessRO)
	}

	// 3. Normalization collapses default-equal string to ""
	if got := NormalizePromptOverride(DefaultCoordinatorRules+"\r\n", DefaultCoordinatorRules); got != "" {
		t.Fatalf("expected default-identical prompt to normalize to empty string, got %q", got)
	}
}
