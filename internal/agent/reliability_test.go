package agent

import (
	"context"
	"testing"

	"agu/internal/domain"
	"agu/internal/storage"
)

func TestHasQueuedPendingJobAllowsFollowupWhileRunning(t *testing.T) {
	_, st, p := newTestRuntime(t)
	ctx := context.Background()

	if err := st.EnqueueJob(ctx, p.ID, "coordinator", p.ID, map[string]any{}, 0); err != nil {
		t.Fatal(err)
	}
	// Lease moves the job to 'running'.
	leased, err := st.LeaseJobs(ctx, 10)
	if err != nil || len(leased) != 1 {
		t.Fatalf("expected 1 leased job, got %d err=%v", len(leased), err)
	}
	// HasPendingJob sees the running job, while HasQueuedPendingJob returns false so a new user message queues cleanly.
	if has, _ := st.HasPendingJob(ctx, p.ID, "coordinator", p.ID); !has {
		t.Fatal("expected HasPendingJob=true while running")
	}
	if has, _ := st.HasQueuedPendingJob(ctx, p.ID, "coordinator", p.ID); has {
		t.Fatal("expected HasQueuedPendingJob=false while only a running job exists")
	}
}

func TestCancelThreadClearsPendingSessionJobsAndPreventsRevival(t *testing.T) {
	rt, st, p := newTestRuntime(t)
	ctx := context.Background()

	th, err := st.CreateThread(ctx, p.ID, domain.ThreadSession, "", "CancelMe", domain.ModeWork)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.EnqueueJob(ctx, p.ID, "session", th.ID, map[string]any{}, 0); err != nil {
		t.Fatal(err)
	}
	if err := rt.CancelThread(ctx, th.ID); err != nil {
		t.Fatal(err)
	}
	if has, _ := st.HasQueuedPendingJob(ctx, p.ID, "session", th.ID); has {
		t.Fatal("expected pending session job to be purged on CancelThread")
	}
	// Calling runSession directly on a cancelled thread must exit cleanly without reviving it.
	if _, _, err := rt.runSession(ctx, th.ID, false); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	after, _ := st.GetThread(ctx, th.ID)
	if after.Status != domain.StatusCancelled {
		t.Fatalf("cancelled thread must stay cancelled, got %s", after.Status)
	}
}

func TestCuratorEmptyBodyMergeRefusesToDeleteSourceMemories(t *testing.T) {
	rt, st, p := newTestRuntime(t)
	ctx := context.Background()

	if _, err := st.WriteMemory(ctx, p.ID, "modules/a.md", "A", "when A", "body A", "[]", "ai", false, "ai"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.WriteMemory(ctx, p.ID, "modules/b.md", "B", "when B", "body B", "[]", "ai", false, "ai"); err != nil {
		t.Fatal(err)
	}
	err := rt.applyMemoryOp(ctx, p.ID, memoryOp{
		Op:   "merge",
		From: []string{"modules/a.md", "modules/b.md"},
		To:   "modules/ab.md",
		Body: "",
	})
	if err == nil {
		t.Fatal("expected empty-body merge to fail")
	}
	// Both source memories must remain intact.
	if m, _, _ := st.MemoryByPath(ctx, p.ID, "modules/a.md"); m == nil {
		t.Fatal("source memory a.md should not have been deprecated on failed merge")
	}
	if m, _, _ := st.MemoryByPath(ctx, p.ID, "modules/b.md"); m == nil {
		t.Fatal("source memory b.md should not have been deprecated on failed merge")
	}
}

func TestStartAutopilotRejectsConcurrentActiveLoopOnSameProject(t *testing.T) {
	rt, _, p := newTestRuntime(t)
	ctx := context.Background()

	ap1, err := rt.StartAutopilot(ctx, storage.AutopilotInput{
		ProjectID:       p.ID,
		Title:           "Loop 1",
		Goal:            "Polish UI",
		DurationMinutes: 60,
		MaxRounds:       5,
	})
	if err != nil {
		t.Fatalf("first StartAutopilot failed: %v", err)
	}
	if _, err := rt.StartAutopilot(ctx, storage.AutopilotInput{
		ProjectID:       p.ID,
		Title:           "Loop 2",
		Goal:            "Conflicting loop",
		DurationMinutes: 60,
		MaxRounds:       5,
	}); err == nil {
		t.Fatal("expected second concurrent autopilot on same project to be rejected")
	}
	if _, err := rt.StopAutopilot(ctx, ap1.ID); err != nil {
		t.Fatalf("StopAutopilot failed: %v", err)
	}
}
