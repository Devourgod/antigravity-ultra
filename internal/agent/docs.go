package agent

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type DocInfo struct {
	Path    string `json:"path"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
}

const maxProjectDocs = 120

const maxInlineReadmeBytes = 16 << 10

// readProjectOverview finds a concise static project map/overview file in the given
// directories (preferring AGENTS.md > CLAUDE.md > GEMINI.md > small README.md).
// Oversized README files (>16KB, e.g. long changelogs) are skipped to avoid prompt bloat.
func readProjectOverview(maxRunes int, dirs ...string) (string, string) {
	if maxRunes <= 0 {
		maxRunes = 3000
	}
	seen := make(map[string]struct{}, len(dirs))
	candidates := []string{"AGENTS.md", "CLAUDE.md", "GEMINI.md", "README.md"}
	for _, rawDir := range dirs {
		d := strings.TrimSpace(rawDir)
		if d == "" {
			continue
		}
		abs, err := filepath.Abs(d)
		if err == nil {
			d = abs
		}
		if _, ok := seen[d]; ok {
			continue
		}
		seen[d] = struct{}{}
		for _, name := range candidates {
			p := filepath.Join(d, name)
			info, err := os.Stat(p)
			if err != nil || info.IsDir() || info.Size() == 0 {
				continue
			}
			// Guard against huge historical README dumps while still allowing concise READMEs.
			if strings.EqualFold(name, "README.md") && info.Size() > maxInlineReadmeBytes {
				continue
			}
			f, err := os.Open(p)
			if err != nil {
				continue
			}
			raw, err := io.ReadAll(io.LimitReader(f, 32<<10))
			_ = f.Close()
			if err != nil {
				continue
			}
			text := strings.TrimSpace(strings.ReplaceAll(string(raw), "\r\n", "\n"))
			if text == "" {
				continue
			}
			return name, clip(text, maxRunes)
		}
	}
	return "", ""
}

// ProjectDocs lists recent markdown documents under the project root (bounded and excluding
// worktree/vendor clutter so public-network /docs responses stay fast and tiny).
func ProjectDocs(root string) []DocInfo {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	type docEntry struct {
		path    string
		modTime time.Time
	}
	var entries []docEntry
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			switch strings.ToLower(name) {
			case ".git", ".local", ".worktrees", ".cache", ".next", ".turbo", "node_modules", "dist", "build", ".playwright-mcp", "vendor", "taptap-h5", "qq-feedback":
				return filepath.SkipDir
			}
			if path != root {
				// Skip nested sibling git worktrees/checkouts inside workspace folders.
				if _, err := os.Stat(filepath.Join(path, ".git")); err == nil {
					if rel, rerr := filepath.Rel(root, path); rerr == nil && strings.Contains(rel, "-") {
						return filepath.SkipDir
					}
				}
				if rel, err := filepath.Rel(root, path); err == nil && strings.Count(rel, string(filepath.Separator)) >= 2 {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.EqualFold(filepath.Ext(name), ".md") {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > 512<<10 {
			return nil
		}
		entries = append(entries, docEntry{path: path, modTime: info.ModTime()})
		return nil
	})
	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].modTime.Equal(entries[j].modTime) {
			return entries[i].modTime.After(entries[j].modTime)
		}
		return entries[i].path < entries[j].path
	})
	if len(entries) > maxProjectDocs {
		entries = entries[:maxProjectDocs]
	}
	out := make([]DocInfo, 0, len(entries))
	for _, entry := range entries {
		f, err := os.Open(entry.path)
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(f, 4096))
		_ = f.Close()
		if err != nil {
			continue
		}
		rel, _ := filepath.Rel(root, entry.path)
		title, summary := docHead(string(data))
		if title == "" {
			title = filepath.Base(entry.path)
		}
		if r := []rune(title); len(r) > 80 {
			title = string(r[:80]) + "…"
		}
		out = append(out, DocInfo{Path: filepath.ToSlash(rel), Title: title, Summary: summary})
	}
	return out
}

// ReadDoc reads a markdown document, refusing paths outside the project, symlinks escaping root,
// hidden .git/.local segments, and non-markdown files.
func ReadDoc(root, rel string) (string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", err
	}
	cleanSlash := strings.TrimPrefix(filepath.ToSlash(filepath.Clean("/"+strings.ReplaceAll(rel, "\\", "/"))), "/")
	if cleanSlash == "" || cleanSlash == "." || hasHiddenSensitiveSegment(cleanSlash) {
		return "", fmt.Errorf("该路径不允许打开")
	}
	ext := strings.ToLower(filepath.Ext(cleanSlash))
	if ext != ".md" && ext != ".markdown" {
		return "", fmt.Errorf("仅支持读取 Markdown 文档")
	}
	abs := filepath.Join(absRoot, filepath.FromSlash(cleanSlash))
	realAbs, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	relReal, err := filepath.Rel(realRoot, realAbs)
	if err != nil || relReal == "." || relReal == ".." || strings.HasPrefix(filepath.ToSlash(relReal), "../") {
		return "", fmt.Errorf("路径超出项目目录")
	}
	info, err := os.Stat(realAbs)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("仅支持读取普通文档文件")
	}
	f, err := os.Open(realAbs)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 200<<10))
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func hasHiddenSensitiveSegment(slashPath string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(slashPath), "/") {
		low := strings.ToLower(strings.TrimSpace(seg))
		if low == ".git" || low == ".local" {
			return true
		}
	}
	return false
}

// projectDocsIndex lists markdown documents for the coordinator context.
func projectDocsIndex(root string) string {
	docs := ProjectDocs(root)
	if len(docs) == 0 {
		return ""
	}
	var b strings.Builder
	shown := 0
	for _, d := range docs {
		if shown >= 24 {
			b.WriteString("…（其余文档省略）\n")
			break
		}
		line := fmt.Sprintf("- %s：%s", d.Path, d.Title)
		if d.Summary != "" {
			line += " — " + d.Summary
		}
		b.WriteString(line + "\n")
		shown++
	}
	return b.String()
}

func docHead(text string) (title, summary string) {
	if len(text) > 4096 {
		text = text[:4096]
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	inFence := false
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") {
			inFence = !inFence
			continue
		}
		if inFence || t == "" {
			continue
		}
		if title == "" && strings.HasPrefix(t, "#") {
			title = strings.TrimSpace(strings.TrimLeft(t, "#"))
			continue
		}
		if title != "" && !strings.HasPrefix(t, "#") && !strings.HasPrefix(t, "|") && !strings.HasPrefix(t, "-") {
			summary = string([]rune(t)[:min(len([]rune(t)), 80)])
			break
		}
	}
	return title, summary
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
