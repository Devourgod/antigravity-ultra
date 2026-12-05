package storage

import (
	"context"
	"path/filepath"
	"testing"

	"agu/internal/domain"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestV2StoreBasics(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)

	p, err := s.CreateProject(ctx, "Demo", t.TempDir(), "Build v2", "Be concise")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	th, err := s.CreateThread(ctx, p.ID, domain.ThreadSession, "", "Refactor UI", domain.ModeWork)
	if err != nil {
		t.Fatalf("create thread: %v", err)
	}

	// Idempotent messages
	m1, inserted1, err := s.AddMessageOnce(ctx, MessageInput{
		ProjectID: p.ID, ThreadID: th.ID, Role: "user", Body: "hello", OperationKey: "op_1",
	})
	if err != nil || !inserted1 {
		t.Fatalf("first insert failed: %v %v", err, inserted1)
	}
	m2, inserted2, err := s.AddMessageOnce(ctx, MessageInput{
		ProjectID: p.ID, ThreadID: th.ID, Role: "user", Body: "hello", OperationKey: "op_1",
	})
	if err != nil || inserted2 || m2.ID != m1.ID {
		t.Fatalf("idempotency broken: inserted=%v m1=%s m2=%s err=%v", inserted2, m1.ID, m2.ID, err)
	}

	// Activities upsert
	a1, ev1, err := s.UpsertActivity(ctx, ActivityInput{
		ProjectID: p.ID, ThreadID: th.ID, ExternalID: "tc_1", Kind: "read",
		Title: "读取 server.go", Status: "running", Locations: []string{"internal/api/server.go"},
	})
	if err != nil || ev1.Seq == 0 {
		t.Fatalf("upsert running activity: %v seq=%d", err, ev1.Seq)
	}
	a2, _, err := s.UpsertActivity(ctx, ActivityInput{
		ProjectID: p.ID, ThreadID: th.ID, ExternalID: "tc_1", Kind: "read",
		Title: "读取 server.go", Status: "done", OutputSummary: "240 lines",
	})
	if err != nil || a2.ID != a1.ID || a2.Status != "done" {
		t.Fatalf("upsert update mismatch: a1=%s a2=%+v err=%v", a1.ID, a2, err)
	}
	acts, err := s.ListActivities(ctx, th.ID, 50)
	if err != nil || len(acts) != 1 {
		t.Fatalf("expected 1 activity, got %d err=%v", len(acts), err)
	}

	// Permissions lifecycle
	perm, _, err := s.CreatePermission(ctx, p.ID, th.ID, "tc_2", "执行 git push", "command", "git push origin main", []domain.PermissionOption{
		{OptionID: "allow_once", Name: "允许一次", Kind: "allow_once"},
		{OptionID: "reject_once", Name: "拒绝", Kind: "reject_once"},
	})
	if err != nil {
		t.Fatalf("create permission: %v", err)
	}
	decided, _, err := s.DecidePermission(ctx, perm.ID, "allow_once")
	if err != nil || decided.Status != "decided" || decided.ChosenOption != "allow_once" {
		t.Fatalf("decide permission: %+v err=%v", decided, err)
	}
	if _, _, err := s.DecidePermission(ctx, perm.ID, "reject_once"); err == nil {
		t.Fatalf("expected double decide error")
	}

	// Todos detailed
	todos, err := s.ReplaceTodosDetailed(ctx, th.ID, []TodoItem{
		{Text: "读代码", Status: "completed"},
		{Text: "改组件", Status: "in_progress"},
		{Text: "跑测试", Status: "pending"},
	})
	if err != nil || len(todos) != 3 || todos[0].Status != "done" || todos[1].Status != "active" {
		t.Fatalf("unexpected todos: %+v err=%v", todos, err)
	}

	// Event monotonicity
	evs, err := s.ListEvents(ctx, p.ID, 0, 100)
	if err != nil || len(evs) < 4 {
		t.Fatalf("list events: len=%d err=%v", len(evs), err)
	}
	for i := 1; i < len(evs); i++ {
		if evs[i].Seq != evs[i-1].Seq+1 {
			t.Fatalf("non-monotonic seq: %d -> %d", evs[i-1].Seq, evs[i].Seq)
		}
	}
}

func TestListMessagesPage(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)

	p, err := s.CreateProject(ctx, "Pager", t.TempDir(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	th, err := s.CreateThread(ctx, p.ID, domain.ThreadSession, "", "Long chat", domain.ModeWork)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 25; i++ {
		if _, err := s.AddMessage(ctx, MessageInput{
			ProjectID: p.ID, ThreadID: th.ID, Role: "user", Body: string(rune('a' + (i-1)%26)),
		}); err != nil {
			t.Fatal(err)
		}
	}

	page1, more1, oldest1, err := s.ListMessagesPage(ctx, th.ID, 0, 10)
	if err != nil || len(page1) != 10 || !more1 || oldest1 <= 0 {
		t.Fatalf("page1 unexpected: len=%d more=%v oldest=%d err=%v", len(page1), more1, oldest1, err)
	}
	page2, more2, oldest2, err := s.ListMessagesPage(ctx, th.ID, oldest1, 10)
	if err != nil || len(page2) != 10 || !more2 || oldest2 >= oldest1 {
		t.Fatalf("page2 unexpected: len=%d more=%v oldest=%d err=%v", len(page2), more2, oldest2, err)
	}
	page3, more3, oldest3, err := s.ListMessagesPage(ctx, th.ID, oldest2, 10)
	if err != nil || len(page3) != 5 || more3 || oldest3 >= oldest2 {
		t.Fatalf("page3 unexpected: len=%d more=%v oldest=%d err=%v", len(page3), more3, oldest3, err)
	}
	if page2[len(page2)-1].RowID >= page1[0].RowID || page3[len(page3)-1].RowID >= page2[0].RowID {
		t.Fatalf("pages out of chronological order")
	}
}

func TestMemoryIndexBudgetAndPinToggle(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)

	p, err := s.CreateProject(ctx, "MemBudget", t.TempDir(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteMemory(ctx, p.ID, "project/rules.md", "核心规范", "所有任务", "全程中文回复，严禁破坏现有测试。", "[]", "user", true, "user"); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 10; i++ {
		path := "modules/m" + string(rune('a'+i-1)) + ".md"
		if _, err := s.WriteMemory(ctx, p.ID, path, "模块说明 "+string(rune('A'+i-1)), "改动该模块时", "这是一段模块约定与接口说明，用来测试索引字节预算截断与自动整理触发逻辑。", "[]", "session", false, "ai"); err != nil {
			t.Fatal(err)
		}
	}

	// Tight budget forces truncation and marks NeedsCurator=true
	idx, stats, err := s.MemoryIndexWithStats(ctx, p.ID, 40, 480)
	if err != nil {
		t.Fatal(err)
	}
	if stats.PinnedCount != 1 || stats.TopicCount != 10 || stats.TotalCount != 11 {
		t.Fatalf("unexpected counts: %+v", stats)
	}
	if stats.OmittedCount == 0 || !stats.NeedsCurator {
		t.Fatalf("expected budget truncation & NeedsCurator=true, got %+v\nidx=%s", stats, idx)
	}

	// Toggle pin off and back on
	unpinned, err := s.SetMemoryPinned(ctx, p.ID, "project/rules.md", false)
	if err != nil || unpinned.Pinned {
		t.Fatalf("expected unpinned, got pinned=%v err=%v", unpinned.Pinned, err)
	}
	repinned, err := s.SetMemoryPinned(ctx, p.ID, "project/rules.md", true)
	if err != nil || !repinned.Pinned {
		t.Fatalf("expected repinned, got pinned=%v err=%v", repinned.Pinned, err)
	}
}
