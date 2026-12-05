package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agu/internal/domain"
)

// buildWorkspaceLedger dynamically builds a compact, always-fresh engineering ledger from
// Git and SQLite (current HEAD, recent commits, and sibling parallel sessions + touched files).
// Unlike hand-written memory files, this ledger never drifts or suffers concurrent-write races.
func (r *Runtime) buildWorkspaceLedger(ctx context.Context, project domain.Project, excludeThreadID string) string {
	var lines []string

	// 1. Live Git repository baseline (branch, HEAD, dirty status, recent commits)
	if isGitRepo(project.Root) {
		branch := ""
		if b, err := gitRun(project.Root, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
			branch = strings.TrimSpace(b)
		}
		head := ""
		if h, err := gitRun(project.Root, "log", "-n", "1", "--format=%h %s"); err == nil {
			head = clip(strings.TrimSpace(h), 80)
		}
		dirtyTag := "工作区干净"
		if dirty, err := gitDirty(project.Root); err == nil && dirty {
			dirtyTag = "主工作区有未提交改动"
		}
		if branch != "" || head != "" {
			lines = append(lines, fmt.Sprintf("- 主仓库基线：%s @ %s（%s）", firstNonEmpty(branch, "HEAD"), head, dirtyTag))
		}
		if hist, err := gitRun(project.Root, "log", "-n", "3", "--oneline"); err == nil {
			var commits []string
			for _, l := range strings.Split(strings.TrimSpace(hist), "\n") {
				l = strings.TrimSpace(l)
				if l != "" {
					commits = append(commits, clip(l, 72))
				}
			}
			if len(commits) > 1 {
				lines = append(lines, "- 最近提交："+strings.Join(commits[1:], " | "))
			}
		}
	}

	// 2. Sibling parallel sessions (running / queued / waiting_decision / waiting_permission / waiting_merge)
	threads, err := r.store.ListThreads(ctx, project.ID, true)
	if err == nil {
		var siblingLines []string
		for _, t := range threads {
			if t.ID == excludeThreadID || t.Resolution != domain.ResolutionOpen {
				continue
			}
			switch t.Status {
			case domain.StatusRunning, domain.StatusQueued, domain.StatusWaitingDecision,
				domain.StatusWaitingPermission, domain.StatusWaitingMerge:
			default:
				continue
			}
			loc := "当前目录"
			touched := []string(nil)
			if t.ExecMode == "worktree" && strings.TrimSpace(t.WorkspaceRef) != "" {
				if info, err := os.Stat(t.WorkspaceRef); err == nil && info.IsDir() {
					wtBranch := "agu/" + t.ID
					if b, err := gitRun(t.WorkspaceRef, "rev-parse", "--abbrev-ref", "HEAD"); err == nil && strings.TrimSpace(b) != "" {
						wtBranch = strings.TrimSpace(b)
					}
					loc = "独立分支 " + wtBranch
					touched = quickTouchedFiles(project.Root, t.WorkspaceRef, 8)
				}
			}
			entry := fmt.Sprintf("  - 「%s」(%s, %s)", t.Title, t.Status, loc)
			if len(touched) > 0 {
				entry += "，已改文件：" + strings.Join(touched, ", ")
			}
			siblingLines = append(siblingLines, entry)
			if len(siblingLines) >= 6 {
				break
			}
		}
		if len(siblingLines) > 0 {
			lines = append(lines, "- 当前并行活跃会话（请避免无故修改重叠文件，修改公共接口请保持兼容）：")
			lines = append(lines, siblingLines...)
		}
	}

	if len(lines) == 0 {
		return ""
	}
	return "实时仓库与并行协作台账（系统自动生成，始终准确）：\n" + strings.Join(lines, "\n")
}

// quickTouchedFiles returns up to `limit` modified/untracked relative file paths in a worktree.
func quickTouchedFiles(mainRoot, wtDir string, limit int) []string {
	if limit <= 0 {
		limit = 8
	}
	baseRef := "HEAD"
	if rootHead, err := gitRun(mainRoot, "rev-parse", "HEAD"); err == nil {
		rh := strings.TrimSpace(rootHead)
		if mb, err := gitRun(wtDir, "merge-base", rh, "HEAD"); err == nil && strings.TrimSpace(mb) != "" {
			baseRef = strings.TrimSpace(mb)
		}
	}
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		p = filepath.ToSlash(strings.TrimSpace(p))
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	if ns, err := gitRun(wtDir, "diff", "--name-only", baseRef); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(ns), "\n") {
			add(line)
			if len(out) >= limit {
				return out
			}
		}
	}
	if ut, err := gitRun(wtDir, "ls-files", "--others", "--exclude-standard"); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(ut), "\n") {
			add(line)
			if len(out) >= limit {
				return out
			}
		}
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
