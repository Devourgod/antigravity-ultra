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

func TestMultiNodeStorageMigrationCRUDAndThreadTarget(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)

	// Verify migration version 9 is recorded and historical v7/v8 remain intact.
	var maxVer int
	if err := s.DB().QueryRowContext(ctx, `SELECT MAX(version) FROM schema_migrations`).Scan(&maxVer); err != nil {
		t.Fatalf("query schema_migrations: %v", err)
	}
	if maxVer < 9 {
		t.Fatalf("expected schema_migrations >= 9, got %d", maxVer)
	}
	var v7Count, v8Count int
	_ = s.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = 7`).Scan(&v7Count)
	_ = s.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = 8`).Scan(&v8Count)
	if v7Count != 1 || v8Count != 1 {
		t.Fatalf("expected historical migrations v7 & v8 intact, got v7=%d v8=%d", v7Count, v8Count)
	}

	// Node CRUD + token hashing & rotation
	node, rawToken, err := s.CreateNode(ctx, "测试机B", "claude")
	if err != nil {
		t.Fatalf("CreateNode: %v", err)
	}
	if len(rawToken) != len("agu_node_")+32 || rawToken[:9] != "agu_node_" {
		t.Fatalf("unexpected token format: %q", rawToken)
	}
	if node.DefaultEngine != "claude" {
		t.Fatalf("expected default engine claude, got %q", node.DefaultEngine)
	}

	// Ensure raw token is NOT stored in DB, only SHA-256 hash
	var storedHash string
	if err := s.DB().QueryRowContext(ctx, `SELECT token_hash FROM nodes WHERE id = ?`, node.ID).Scan(&storedHash); err != nil {
		t.Fatalf("query token_hash: %v", err)
	}
	if storedHash == rawToken || storedHash != HashToken(rawToken) {
		t.Fatalf("expected SHA-256 hash stored, got %q", storedHash)
	}

	resolved, err := s.ResolveNodeByToken(ctx, rawToken)
	if err != nil || resolved.ID != node.ID {
		t.Fatalf("ResolveNodeByToken failed: resolved=%+v err=%v", resolved, err)
	}
	if _, err := s.ResolveNodeByToken(ctx, "agu_node_wrong"); err == nil {
		t.Fatal("expected invalid token to fail resolution")
	}

	// Update runtime info preserves explicit default_engine
	if err := s.UpdateNodeRuntime(ctx, node.ID, "linux", "amd64", "devbox-b", `[{"engine":"claude","available":true}]`, "agy"); err != nil {
		t.Fatalf("UpdateNodeRuntime: %v", err)
	}
	afterRT, err := s.GetNode(ctx, node.ID)
	if err != nil {
		t.Fatalf("GetNode: %v", err)
	}
	if afterRT.OS != "linux" || afterRT.Arch != "amd64" || afterRT.Hostname != "devbox-b" || afterRT.LastSeenAt == nil {
		t.Fatalf("runtime fields not persisted: %+v", afterRT)
	}
	if afterRT.DefaultEngine != "claude" {
		t.Fatalf("UpdateNodeRuntime should not overwrite explicit default_engine, got %q", afterRT.DefaultEngine)
	}

	// UpdateNodeMeta
	updated, err := s.UpdateNodeMeta(ctx, node.ID, "Linux编译机", "agy")
	if err != nil || updated.Name != "Linux编译机" || updated.DefaultEngine != "agy" {
		t.Fatalf("UpdateNodeMeta unexpected: %+v err=%v", updated, err)
	}

	// RotateNodeToken invalidates old token
	_, rotatedTok, err := s.RotateNodeToken(ctx, node.ID)
	if err != nil || rotatedTok == rawToken {
		t.Fatalf("RotateNodeToken failed: err=%v", err)
	}
	if _, err := s.ResolveNodeByToken(ctx, rawToken); err == nil {
		t.Fatal("expected old token to be invalidated after rotation")
	}
	if got, err := s.ResolveNodeByToken(ctx, rotatedTok); err != nil || got.ID != node.ID {
		t.Fatalf("expected rotated token to resolve, got %+v err=%v", got, err)
	}

	// Project node roots populated on GetProject and ListProjects
	p, err := s.CreateProject(ctx, "MultiNodeGame", t.TempDir(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetProjectNodeRoot(ctx, p.ID, node.ID, "/home/dev/MultiNodeGame"); err != nil {
		t.Fatalf("SetProjectNodeRoot: %v", err)
	}
	gotProj, err := s.GetProject(ctx, p.ID)
	if err != nil || gotProj.NodeRoots[node.ID] != "/home/dev/MultiNodeGame" {
		t.Fatalf("expected NodeRoots on GetProject, got %+v err=%v", gotProj.NodeRoots, err)
	}
	allProjs, err := s.ListProjects(ctx)
	if err != nil || len(allProjs) != 1 || allProjs[0].NodeRoots[node.ID] != "/home/dev/MultiNodeGame" {
		t.Fatalf("expected NodeRoots on ListProjects, got %+v err=%v", allProjs, err)
	}

	// CreateThreadWithTarget + SetThreadTarget clearing cli_session_id ONLY when node/engine changes
	th, err := s.CreateThreadWithTarget(ctx, p.ID, domain.ThreadSession, "", "Remote Task", domain.ModeWork, node.ID, "claude", "claude-sonnet-4-6")
	if err != nil {
		t.Fatalf("CreateThreadWithTarget: %v", err)
	}
	if th.NodeID != node.ID || th.Engine != "claude" || th.Model != "claude-sonnet-4-6" {
		t.Fatalf("unexpected thread target: %+v", th)
	}
	if err := s.SetCLISessionID(ctx, th.ID, "cli_sess_abc123"); err != nil {
		t.Fatal(err)
	}

	// Changing model ONLY must preserve cli_session_id
	th2, err := s.SetThreadTarget(ctx, th.ID, node.ID, "claude", "claude-opus-4-6")
	if err != nil {
		t.Fatalf("SetThreadTarget model-only: %v", err)
	}
	if th2.CLISessionID != "cli_sess_abc123" || th2.Model != "claude-opus-4-6" {
		t.Fatalf("model-only change should preserve cli_session_id, got %+v", th2)
	}

	// Changing engine MUST clear cli_session_id
	th3, err := s.SetThreadTarget(ctx, th.ID, node.ID, "agy", "gemini-4-neon-xhigh")
	if err != nil {
		t.Fatalf("SetThreadTarget engine change: %v", err)
	}
	if th3.CLISessionID != "" || th3.Engine != "agy" {
		t.Fatalf("engine change MUST clear cli_session_id, got %+v", th3)
	}

	// Changing node MUST clear cli_session_id
	if err := s.SetCLISessionID(ctx, th.ID, "cli_sess_def456"); err != nil {
		t.Fatal(err)
	}
	th4, err := s.SetThreadTarget(ctx, th.ID, domain.LocalNodeID, "agy", "gemini-4-neon-xhigh")
	if err != nil {
		t.Fatalf("SetThreadTarget node change: %v", err)
	}
	if th4.CLISessionID != "" || th4.NodeID != domain.LocalNodeID {
		t.Fatalf("node change MUST clear cli_session_id, got %+v", th4)
	}

	// DeleteNode removes project_node_roots too
	if err := s.DeleteNode(ctx, node.ID); err != nil {
		t.Fatalf("DeleteNode: %v", err)
	}
	rootsAfter, err := s.ProjectNodeRoots(ctx, p.ID)
	if err != nil || len(rootsAfter) != 0 {
		t.Fatalf("expected project_node_roots cleaned on DeleteNode, got %+v err=%v", rootsAfter, err)
	}
}
