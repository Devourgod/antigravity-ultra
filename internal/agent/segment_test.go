package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"agu/internal/domain"
	"agu/internal/storage"
)

func TestTurnSegmentBufferMidTurnFlushingAndPersistence(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	segs := newTurnSegmentBuffer(t0)

	// 1. First mid-turn progress message flushed after 11 minutes
	segs.Append("两批 Playwright 回归测试正在后台并行运行，")
	segs.Append("跑完后继续提 PR。")
	body1, dur1, ok := segs.TakeForFlush(t0.Add(11 * time.Minute))
	if !ok || body1 != "两批 Playwright 回归测试正在后台并行运行，跑完后继续提 PR。" || dur1 != 11*60*1000 {
		t.Fatalf("unexpected flush 1: ok=%v body=%q dur=%d", ok, body1, dur1)
	}

	// Empty flush is a no-op
	if _, _, ok := segs.TakeForFlush(t0.Add(12 * time.Minute)); ok {
		t.Fatalf("expected empty buffer not to flush")
	}

	// Transient upstream error banner must NOT be flushed as a mid-turn progress update
	segs.Append("⚠ NOT_FOUND (code 404): Requested entity was not found.")
	if _, _, ok := segs.TakeForFlush(t0.Add(12 * time.Minute)); ok {
		t.Fatalf("expected transient error banner not to flush")
	}
	segs.ResetCurrent()

	// 2. Second mid-turn progress message after 2 minutes
	segs.Append("第一批回归测试已全部通过，继续等第二批。")
	body2, dur2, ok := segs.TakeForFlush(t0.Add(13 * time.Minute))
	if !ok || body2 != "第一批回归测试已全部通过，继续等第二批。" || dur2 != 2*60*1000 {
		t.Fatalf("unexpected flush 2: ok=%v body=%q dur=%d", ok, body2, dur2)
	}

	// 3. Final report text preserved cleanly without earlier flushed progress messages
	segs.Append("已提交 PR #617。")
	res := segs.BuildResult(100, 50)
	if res.FinalText != "已提交 PR #617。" || res.LastFlushedText != body2 || res.UsageIn != 100 || res.UsageOut != 50 {
		t.Fatalf("unexpected final result: %+v", res)
	}

	// 4. Verify persisted duration_ms is preserved by storage & PopulateMessageDurations
	_, store, p := newTestRuntime(t)
	ctx := context.Background()
	th, err := store.CreateThread(ctx, p.ID, domain.ThreadSession, "", "分段进度测试", domain.ModeWork)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: th.ID, Role: "user", Kind: "chat", Body: "开始改造",
	}); err != nil {
		t.Fatal(err)
	}
	turn, err := store.StartTurn(ctx, th.ID, "gemini-4-neon-xhigh")
	if err != nil {
		t.Fatal(err)
	}
	m1, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: th.ID, Role: "assistant", Kind: "chat", Body: body1, DurationMs: dur1,
	})
	if err != nil {
		t.Fatal(err)
	}
	m2, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: th.ID, Role: "assistant", Kind: "report", Body: res.FinalText, DurationMs: 8 * 60 * 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = store.FinishTurn(ctx, turn.ID, "completed", 100, 50)

	loaded, err := store.ListMessages(ctx, th.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.PopulateMessageDurations(ctx, th.ID, loaded); err != nil {
		t.Fatal(err)
	}
	byID := map[string]domain.Message{}
	for _, m := range loaded {
		byID[m.ID] = m
	}
	if byID[m1.ID].DurationMs != dur1 {
		t.Fatalf("expected mid-turn msg duration %d preserved, got %d", dur1, byID[m1.ID].DurationMs)
	}
	if byID[m2.ID].DurationMs != 8*60*1000 {
		t.Fatalf("expected final report duration %d preserved, got %d", 8*60*1000, byID[m2.ID].DurationMs)
	}
}

func TestBuildSessionPromptSeamlessRestartRecovery(t *testing.T) {
	rt, store, p := newTestRuntime(t)
	ctx := context.Background()
	th, err := store.CreateThread(ctx, p.ID, domain.ThreadSession, "", "重启续接测试", domain.ModeWork)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: th.ID, Role: "user", Kind: "chat", Body: "排查蓝图码损坏原因并修复",
	}); err != nil {
		t.Fatal(err)
	}

	// Resumed via LoadSession after server restart: must NOT look like a brand-new user instruction
	promptResumed := rt.buildSessionPrompt(ctx, th, p, p.Root, true, false, true)
	if !strings.Contains(promptResumed, "工作台服务刚才进行了平滑重启") || !strings.Contains(promptResumed, "不要重复做已完成的工作") {
		t.Fatalf("expected seamless restart continuation prompt, got:\n%s", promptResumed)
	}
	if strings.Contains(promptResumed, "用户发来了新指令") {
		t.Fatalf("recovered prompt should not claim user sent a new instruction:\n%s", promptResumed)
	}

	// Non-resumed fallback after restart still notes restart recovery
	promptFresh := rt.buildSessionPrompt(ctx, th, p, p.Root, false, false, true)
	if !strings.Contains(promptFresh, "工作台服务刚才进行了平滑重启") || !strings.Contains(promptFresh, "排查蓝图码损坏原因并修复") {
		t.Fatalf("expected restart note + task in fresh fallback prompt, got:\n%s", promptFresh)
	}
}

func TestActiveSessionRunHealthTracking(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, w := startActivityWatchdog(ctx, time.Minute, time.Hour)
	defer w.Stop()
	run := &activeSessionRun{watchdog: w}

	// Fast read/edit ignored
	if changed, _ := run.trackTool("r1", "Read a.go", "read", "running"); changed {
		t.Fatalf("read tools should not emit running_tool health changes")
	}

	// Command starts -> reported as oldest running tool
	changed, oldest := run.trackTool("c1", "Inspect jigsaw-prod SSH", "command", "running")
	if !changed || oldest == nil || oldest.Title != "Inspect jigsaw-prod SSH" {
		t.Fatalf("expected c1 tracked as oldest, got changed=%v oldest=%+v", changed, oldest)
	}

	// Second concurrent command starts -> oldest stays c1, no redundant event
	time.Sleep(5 * time.Millisecond)
	if changed2, _ := run.trackTool("c2", "List local files", "command", "running"); changed2 {
		t.Fatalf("expected oldest to remain c1")
	}

	// Snapshot reports c1
	snap := run.healthSnapshot()
	if snap == nil || snap.RunningTool != "Inspect jigsaw-prod SSH" || snap.RunningToolSince == nil || snap.LastActivityAt.IsZero() {
		t.Fatalf("unexpected health snapshot: %+v", snap)
	}

	// c1 finishes -> transitions cleanly to c2
	changed3, oldest3 := run.trackTool("c1", "Inspect jigsaw-prod SSH", "command", "done")
	if !changed3 || oldest3 == nil || oldest3.Title != "List local files" {
		t.Fatalf("expected transition to c2, got changed=%v oldest=%+v", changed3, oldest3)
	}

	// c2 finishes -> clears running tool
	changed4, oldest4 := run.trackTool("c2", "List local files", "command", "done")
	if !changed4 || oldest4 != nil {
		t.Fatalf("expected cleared running tool, got changed=%v oldest=%+v", changed4, oldest4)
	}
}
