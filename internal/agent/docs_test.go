package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadProjectOverview(t *testing.T) {
	dir := t.TempDir()

	// Empty dir returns empty
	if name, body := readProjectOverview(1000, dir); name != "" || body != "" {
		t.Fatalf("expected empty overview, got %q %q", name, body)
	}

	// Small README.md is used as fallback
	readmePath := filepath.Join(dir, "README.md")
	if err := os.WriteFile(readmePath, []byte("# Demo\nA small project."), 0o644); err != nil {
		t.Fatal(err)
	}
	name, body := readProjectOverview(1000, dir)
	if name != "README.md" || !strings.Contains(body, "A small project.") {
		t.Fatalf("expected README.md fallback, got %q %q", name, body)
	}

	// Oversized README.md (>16KB) is skipped to avoid prompt bloat
	if err := os.WriteFile(readmePath, []byte(strings.Repeat("x", (20<<10))), 0o644); err != nil {
		t.Fatal(err)
	}
	if name, body := readProjectOverview(1000, dir); name != "" || body != "" {
		t.Fatalf("expected oversized README.md to be skipped, got %q len=%d", name, len(body))
	}

	// AGENTS.md takes priority over README.md and respects maxRunes cap
	agentsPath := filepath.Join(dir, "AGENTS.md")
	if err := os.WriteFile(agentsPath, []byte("# 项目静态地图\n"+strings.Repeat("甲", 200)), 0o644); err != nil {
		t.Fatal(err)
	}
	name, body = readProjectOverview(60, dir)
	if name != "AGENTS.md" || !strings.HasPrefix(body, "# 项目静态地图") || !strings.HasSuffix(body, "…") {
		t.Fatalf("expected capped AGENTS.md, got %q %q", name, body)
	}
}
