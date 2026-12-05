package agent

import (
	"context"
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

func newTestAutopilotRuntime(t *testing.T) (*Runtime, *storage.Store, domain.Project) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "agu.db")
	st, err := storage.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	_, _ = st.EnsureStudioProject(ctx, dir)
	prj, err := st.CreateProject(ctx, "测试游戏", dir, "打造高品质3D玩法", "")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	cfg := config.Default()
	cfg.Provider = "mock"
	cfg.Server.ArtifactDir = filepath.Join(dir, "artifacts")
	cfg.Server.UploadDir = filepath.Join(dir, "uploads")
	cfg.Limits.MaxConcurrentSessions = 2

	hub := bus.New()
	rt := New(st, cfg, providers.NewMock(), hub)
	if err := rt.Start(); err != nil {
		t.Fatalf("start runtime: %v", err)
	}
	t.Cleanup(rt.Close)
	return rt, st, prj
}

func TestAutopilotPersistentBuildAndExperienceCycle(t *testing.T) {
	rt, st, prj := newTestAutopilotRuntime(t)
	ctx := context.Background()

	// Refuse Studio HQ as direct autopilot target
	if _, err := rt.StartAutopilot(ctx, storage.AutopilotInput{
		ProjectID: domain.StudioProjectID,
		Title:     "非法总控值守",
		Goal:      "测试校验",
	}); err == nil {
		t.Fatalf("expected error when starting autopilot on studio project")
	}

	ap, err := rt.StartAutopilot(ctx, storage.AutopilotInput{
		ProjectID:       prj.ID,
		Title:           "核心玩法体验打磨",
		Goal:            "先出概念图再按图细做体素，持续优化画面质感与操作手感",
		ReviewPrompt:    "重点对照概念图肉眼检查体素是否敷衍随手捏，只给玩家视角直觉反馈",
		DurationMinutes: 60,
		MaxRounds:       2,
		ReviewEvery:     1,
	})
	if err != nil {
		t.Fatalf("start autopilot: %v", err)
	}

	deadline := time.Now().Add(20 * time.Second)
	var finalAp domain.Autopilot
	for time.Now().Before(deadline) {
		cur, err := st.GetAutopilot(ctx, ap.ID)
		if err != nil {
			t.Fatalf("get autopilot: %v", err)
		}
		if cur.Status == domain.AutopilotCompleted {
			finalAp = cur
			break
		}
		time.Sleep(150 * time.Millisecond)
	}

	if finalAp.Status != domain.AutopilotCompleted {
		cur, _ := st.GetAutopilot(ctx, ap.ID)
		th, _ := st.GetThread(ctx, cur.ActiveThreadID)
		t.Fatalf("expected autopilot completed within timeout, got status=%s phase=%s round=%d activeThread=%s(%s)",
			cur.Status, cur.Phase, cur.CurrentRound, cur.ActiveThreadID, th.Status)
	}
	if finalAp.CurrentRound != 2 {
		t.Fatalf("expected 2 build rounds completed, got %d", finalAp.CurrentRound)
	}
	if finalAp.BuildThreadID == "" || finalAp.ReviewThreadID == "" {
		t.Fatalf("expected persistent buildThreadId and reviewThreadId populated, got build=%q review=%q",
			finalAp.BuildThreadID, finalAp.ReviewThreadID)
	}
	if !strings.Contains(finalAp.LastReviewNotes, "实机试玩感受") {
		t.Fatalf("expected experience review feedback in LastReviewNotes, got: %q", finalAp.LastReviewNotes)
	}

	// Verify ONLY 2 persistent threads were created (NOT 1 per round) and BOTH stay open (NOT auto-resolved!)
	threads, err := st.ListThreads(ctx, prj.ID, true)
	if err != nil {
		t.Fatalf("list threads: %v", err)
	}
	var buildCount, reviewCount int
	for _, th := range threads {
		if strings.HasPrefix(th.Title, "[值守研发]") {
			buildCount++
			if th.ID != finalAp.BuildThreadID {
				t.Fatalf("unexpected extra build thread: %s vs %s", th.ID, finalAp.BuildThreadID)
			}
			if th.Resolution != domain.ResolutionOpen {
				t.Fatalf("expected persistent build thread to stay open, got %s", th.Resolution)
			}
		} else if strings.HasPrefix(th.Title, "[值守体验]") {
			reviewCount++
			if th.ID != finalAp.ReviewThreadID {
				t.Fatalf("unexpected extra review thread: %s vs %s", th.ID, finalAp.ReviewThreadID)
			}
			if th.Mode != domain.ModeReadOnly {
				t.Fatalf("expected experience reviewer thread to stay readonly, got %s", th.Mode)
			}
			if th.Resolution != domain.ResolutionOpen {
				t.Fatalf("expected persistent review thread to stay open, got %s", th.Resolution)
			}
		}
	}
	if buildCount != 1 || reviewCount != 1 {
		t.Fatalf("expected exactly 1 persistent build thread and 1 persistent review thread, got build=%d review=%d", buildCount, reviewCount)
	}

	// Verify the persistent build thread received BOTH Round 1 prompt and Round 2 reviewer feedback message
	buildMsgs, _ := st.ListMessages(ctx, finalAp.BuildThreadID, 20)
	var foundFeedbackInBuild bool
	for _, m := range buildMsgs {
		if m.Role == "user" && strings.Contains(m.Body, "实机试玩感受") {
			foundFeedbackInBuild = true
			break
		}
	}
	if !foundFeedbackInBuild {
		t.Fatalf("expected reviewer feedback delivered directly into persistent build thread")
	}

	// Verify the persistent review thread received the custom per-task reviewPrompt
	reviewMsgs, _ := st.ListMessages(ctx, finalAp.ReviewThreadID, 20)
	if len(reviewMsgs) == 0 || !strings.Contains(reviewMsgs[0].Body, "重点对照概念图肉眼检查体素是否敷衍随手捏") {
		t.Fatalf("expected custom reviewPrompt injected into review thread")
	}

	// Verify final battle report posted to Coordinator thread
	coord, err := st.CoordinatorThread(ctx, prj.ID)
	if err != nil {
		t.Fatalf("coordinator thread: %v", err)
	}
	coordMsgs, _ := st.ListMessages(ctx, coord.ID, 10)
	foundReport := false
	for _, m := range coordMsgs {
		if strings.Contains(m.Body, "通宵值守战报") {
			foundReport = true
			break
		}
	}
	if !foundReport {
		t.Fatalf("expected final battle report posted to project coordinator thread")
	}
}

func TestAutopilotSingleSessionModeWithoutReviewer(t *testing.T) {
	rt, st, prj := newTestAutopilotRuntime(t)
	ctx := context.Background()

	ap, err := rt.StartAutopilot(ctx, storage.AutopilotInput{
		ProjectID:       prj.ID,
		Title:           "纯单会话持续推进",
		Goal:            "持续打磨手感和视觉细节",
		DurationMinutes: 60,
		MaxRounds:       2,
		ReviewEvery:     0,
	})
	if err != nil {
		t.Fatalf("start autopilot: %v", err)
	}

	deadline := time.Now().Add(15 * time.Second)
	var finalAp domain.Autopilot
	for time.Now().Before(deadline) {
		cur, _ := st.GetAutopilot(ctx, ap.ID)
		if cur.Status == domain.AutopilotCompleted {
			finalAp = cur
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if finalAp.Status != domain.AutopilotCompleted || finalAp.CurrentRound != 2 {
		t.Fatalf("expected single-session autopilot completed with 2 rounds, got status=%s round=%d", finalAp.Status, finalAp.CurrentRound)
	}
	if finalAp.BuildThreadID == "" || finalAp.ReviewThreadID != "" {
		t.Fatalf("expected only buildThreadId set in single-session mode, got build=%q review=%q", finalAp.BuildThreadID, finalAp.ReviewThreadID)
	}
	buildMsgs, _ := st.ListMessages(ctx, finalAp.BuildThreadID, 20)
	userTurns := 0
	for _, m := range buildMsgs {
		if m.Role == "user" {
			userTurns++
		}
	}
	if userTurns < 2 {
		t.Fatalf("expected at least 2 user turns inside the single persistent build thread, got %d", userTurns)
	}
}

func TestAutopilotPauseResumeStopAndSteer(t *testing.T) {
	rt, st, prj := newTestAutopilotRuntime(t)
	ctx := context.Background()

	ap, err := rt.StartAutopilot(ctx, storage.AutopilotInput{
		ProjectID:       prj.ID,
		Title:           "可控性测试",
		Goal:            "slow 长任务验证暂停与改方向",
		DurationMinutes: 120,
		MaxRounds:       5,
		ReviewEvery:     1,
	})
	if err != nil {
		t.Fatalf("start autopilot: %v", err)
	}

	paused, err := rt.PauseAutopilot(ctx, ap.ID)
	if err != nil {
		t.Fatalf("pause: %v", err)
	}
	if paused.Status != domain.AutopilotPaused {
		t.Fatalf("expected paused, got %s", paused.Status)
	}

	newRevPrompt := "重点检查光影氛围与动画丝滑度"
	steered, err := rt.UpdateAutopilotGoal(ctx, ap.ID, "更新后的方向：聚焦画面光影与手感", &newRevPrompt, 30)
	if err != nil {
		t.Fatalf("update goal: %v", err)
	}
	if steered.Goal != "更新后的方向：聚焦画面光影与手感" || steered.ReviewPrompt != newRevPrompt || steered.DurationMinutes != 150 {
		t.Fatalf("unexpected steered autopilot: %+v", steered)
	}

	resumed, err := rt.ResumeAutopilot(ctx, ap.ID)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if resumed.Status != domain.AutopilotRunning {
		t.Fatalf("expected running after resume, got %s", resumed.Status)
	}

	stopped, err := rt.StopAutopilot(ctx, ap.ID)
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
	if stopped.Status != domain.AutopilotStopped {
		t.Fatalf("expected stopped, got %s", stopped.Status)
	}
	got, _ := st.GetAutopilot(ctx, ap.ID)
	if got.FinishedAt == nil {
		t.Fatalf("expected finishedAt populated after stop")
	}
}
