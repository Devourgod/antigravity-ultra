package storage

import (
	"context"
	"strings"
	"testing"

	"agu/internal/domain"
)

func TestStudioProjectAndGlobalMemories(t *testing.T) {
	ctx := context.Background()
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Create two regular projects
	p1, err := st.CreateProject(ctx, "示例项目", t.TempDir(), "goal1", "")
	if err != nil {
		t.Fatal(err)
	}
	if !p1.InheritGlobalMemory || p1.Kind != domain.ProjectKindRegular {
		t.Fatalf("expected regular project inheriting global memory, got %+v", p1)
	}
	p2, err := st.CreateProject(ctx, "闲聊对话", t.TempDir(), "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if p2.InheritGlobalMemory {
		t.Fatalf("expected p2 not to inherit global memory")
	}

	// EnsureStudioProject creates prj_studio_hq without polluting ListProjects
	studio, err := st.EnsureStudioProject(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if studio.ID != domain.StudioProjectID || studio.Kind != domain.ProjectKindStudio {
		t.Fatalf("unexpected studio project: %+v", studio)
	}
	regulars, err := st.ListProjects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(regulars) != 2 {
		t.Fatalf("ListProjects should exclude studio project, got %d", len(regulars))
	}
	if err := st.DeleteProject(ctx, domain.StudioProjectID); err == nil {
		t.Fatalf("DeleteProject must refuse deleting Studio HQ")
	}

	// Write a project memory and promote it to Global Shared Memory
	if _, err := st.WriteMemory(ctx, p1.ID, "platforms/taptap.md", "TapTap 踩坑手册", "做 TapTap H5/APK 提审时", "禁用旧版 WebView 不支持的 CSS inset。", "[]", "user", false, "user"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.WriteMemory(ctx, domain.StudioProjectID, "preferences/remote.md", "异地交付红线", "所有项目交付预览时", "禁止 127.0.0.1，一律自包含 HTML。", "[]", "user", true, "user"); err != nil {
		t.Fatal(err)
	}
	promoted, err := st.PromoteMemoryToGlobal(ctx, p1.ID, "platforms/taptap.md", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if promoted.ProjectID != domain.StudioProjectID {
		t.Fatalf("expected promoted memory under studio, got %+v", promoted)
	}

	idx, stats, err := st.GlobalMemoryIndex(ctx, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if stats.TotalCount != 2 || stats.PinnedCount != 1 || !strings.Contains(idx, "global:platforms/taptap.md") {
		t.Fatalf("unexpected global index: stats=%+v idx=%s", stats, idx)
	}

	pinnedBlock, err := st.GlobalPinnedMemoryBlock(ctx, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pinnedBlock, "global:preferences/remote.md") || strings.Contains(pinnedBlock, "platforms/taptap.md") {
		t.Fatalf("unexpected global pinned block: %s", pinnedBlock)
	}

	// SearchMemoryWithGlobal finds global hits with global: prefix
	hits, err := st.SearchMemoryWithGlobal(ctx, p2.ID, true, "inset", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Path != "global:platforms/taptap.md" {
		t.Fatalf("expected global search hit, got %+v", hits)
	}
}
