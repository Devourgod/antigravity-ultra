package agent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"agu/internal/domain"
	"agu/internal/storage"
)

// decideExecMode always executes directly inside the project repository so the
// AI manages native Git branches, commits, and PRs without an extra AGU worktree layer.
func (r *Runtime) decideExecMode(_ context.Context, _ domain.Thread, _ domain.Project, _ bool) string {
	return "direct"
}

func isGitRepo(root string) bool {
	out, err := exec.Command("git", "-C", root, "rev-parse", "--is-inside-work-tree").Output()
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

func gitOriginURL(root string) string {
	root = strings.TrimSpace(root)
	if root == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", root, "remote", "get-url", "origin").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func gitDirty(root string) (bool, error) {
	out, err := exec.Command("git", "-C", root, "status", "--porcelain").Output()
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) != "", nil
}

func gitRun(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// PrepareWorktree creates or reuses an isolated git worktree + branch for a thread.
func (r *Runtime) PrepareWorktree(ctx context.Context, threadID string) (string, string, error) {
	t, err := r.store.GetThread(ctx, threadID)
	if err != nil {
		return "", "", err
	}
	project, err := r.store.GetProject(ctx, t.ProjectID)
	if err != nil {
		return "", "", err
	}
	if !isGitRepo(project.Root) {
		return project.Root, "", nil
	}
	wt := filepath.Join(r.Config().Server.WorktreeDir, threadID)
	branch := "agu/" + threadID
	if out, err := gitRun(wt, "rev-parse", "--is-inside-work-tree"); err == nil && strings.TrimSpace(out) == "true" {
		if b, err := gitRun(wt, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
			if name := strings.TrimSpace(b); name != "" && name != "HEAD" {
				branch = name
			}
		}
	} else {
		_, _ = gitRun(project.Root, "worktree", "prune")
		_ = os.MkdirAll(filepath.Dir(wt), 0o755)
		if _, err := os.Stat(wt); err == nil {
			_, _ = gitRun(project.Root, "worktree", "remove", "--force", wt)
			_ = os.RemoveAll(wt)
		}
		if _, err := gitRun(project.Root, "rev-parse", "--verify", branch); err == nil {
			if out, err := gitRun(project.Root, "worktree", "add", wt, branch); err != nil {
				return "", "", fmt.Errorf("创建工作树失败: %s", clip(out, 240))
			}
		} else if out, err := gitRun(project.Root, "worktree", "add", "-b", branch, wt, "HEAD"); err != nil {
			return "", "", fmt.Errorf("创建工作树失败: %s", clip(out, 240))
		}
	}
	_ = r.store.SetExecMode(ctx, threadID, "worktree")
	_ = r.store.SetWorkspaceRef(ctx, threadID, wt)
	return wt, branch, nil
}

// ThreadDiff extracts a structured file-by-file diff for a thread's worktree
// (or the project root when running in direct mode).
func (r *Runtime) ThreadDiff(ctx context.Context, threadID string) (domain.ThreadDiff, error) {
	t, err := r.store.GetThread(ctx, threadID)
	if err != nil {
		return domain.ThreadDiff{}, err
	}
	project, err := r.store.GetProject(ctx, t.ProjectID)
	if err != nil {
		return domain.ThreadDiff{}, err
	}
	dir := project.Root
	out := domain.ThreadDiff{
		ExecMode: t.ExecMode,
		Clean:    true,
		Files:    []domain.DiffFile{},
	}
	if strings.TrimSpace(t.NodeID) != "" && t.NodeID != domain.LocalNodeID {
		out.Summary = "远程节点会话暂不支持在中心节点直接读取远端本地工作区 Diff"
		return out, nil
	}
	if t.ExecMode == "worktree" && strings.TrimSpace(t.WorkspaceRef) != "" {
		if info, err := os.Stat(t.WorkspaceRef); err == nil && info.IsDir() {
			dir = t.WorkspaceRef
			out.WorktreePath = dir
			out.PreviewPath = "/w/" + t.ID + "/"
		}
	}
	if !isGitRepo(dir) {
		return out, nil
	}
	if b, err := gitRun(dir, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		out.Branch = strings.TrimSpace(b)
	}

	baseRef := "HEAD"
	if t.ExecMode == "worktree" && out.Branch != "" && out.Branch != "HEAD" {
		if rootHead, err := gitRun(project.Root, "rev-parse", "HEAD"); err == nil {
			rh := strings.TrimSpace(rootHead)
			if mb, err := gitRun(dir, "merge-base", rh, "HEAD"); err == nil && strings.TrimSpace(mb) != "" {
				baseRef = strings.TrimSpace(mb)
			}
		}
	}

	// Collect changed tracked files (baseRef vs working tree)
	statusMap := map[string]string{}
	fileOrder := []string{}
	addFile := func(path, st string) {
		path = filepath.ToSlash(strings.TrimSpace(path))
		if path == "" {
			return
		}
		if _, exists := statusMap[path]; !exists {
			fileOrder = append(fileOrder, path)
		}
		statusMap[path] = st
	}

	if ns, err := gitRun(dir, "diff", "--name-status", baseRef); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(ns), "\n") {
			if line == "" {
				continue
			}
			parts := strings.Split(line, "\t")
			if len(parts) >= 2 {
				st := parts[0]
				if len(st) > 1 {
					st = st[:1]
				}
				addFile(parts[len(parts)-1], st)
			}
		}
	}
	// Untracked files
	if ut, err := gitRun(dir, "ls-files", "--others", "--exclude-standard"); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(ut), "\n") {
			if strings.TrimSpace(line) != "" {
				addFile(line, "A")
			}
		}
	}

	numstat := map[string][2]int{}
	if num, err := gitRun(dir, "diff", "--numstat", baseRef); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(num), "\n") {
			parts := strings.Split(line, "\t")
			if len(parts) >= 3 {
				a, _ := strconv.Atoi(parts[0])
				d, _ := strconv.Atoi(parts[1])
				numstat[filepath.ToSlash(parts[2])] = [2]int{a, d}
			}
		}
	}

	for _, path := range fileOrder {
		st := statusMap[path]
		adds, dels := numstat[path][0], numstat[path][1]
		var patch string
		if st == "A" && adds == 0 {
			// Untracked new file: build synthetic unified diff preview (capped at 64KB, skipping binaries & symlinks escaping dir)
			abs := filepath.Join(dir, filepath.FromSlash(path))
			if f, err := os.Open(abs); err == nil {
				data, rerr := io.ReadAll(io.LimitReader(f, 64<<10))
				_ = f.Close()
				if rerr == nil && bytes.IndexByte(data, 0) < 0 {
					lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
					adds = len(lines)
					var pb strings.Builder
					fmt.Fprintf(&pb, "--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n", path, len(lines))
					for _, l := range lines {
						pb.WriteString("+" + l + "\n")
					}
					patch = pb.String()
				}
			}
		} else {
			if p, err := gitRun(dir, "diff", baseRef, "--", path); err == nil {
				if len(p) > 128<<10 {
					p = p[:128<<10] + "\n... (diff truncated)\n"
				}
				patch = p
			}
		}
		out.Additions += adds
		out.Deletions += dels
		out.Files = append(out.Files, domain.DiffFile{
			Path: path, Status: st, Additions: adds, Deletions: dels, Patch: patch,
		})
	}
	if len(out.Files) > 0 {
		out.Clean = false
		out.Summary = fmt.Sprintf("%d 个文件改动 (+%d / -%d)", len(out.Files), out.Additions, out.Deletions)
	}
	return out, nil
}

// MergeWorktree commits isolated worktree changes and cherry-picks them cleanly onto the main worktree.
func (r *Runtime) MergeWorktree(ctx context.Context, threadID string) error {
	t, err := r.store.GetThread(ctx, threadID)
	if err != nil {
		return err
	}
	if t.ExecMode != "worktree" || strings.TrimSpace(t.WorkspaceRef) == "" {
		return fmt.Errorf("这个会话没有独立工作树")
	}
	project, err := r.store.GetProject(ctx, t.ProjectID)
	if err != nil {
		return err
	}
	dirty, err := gitDirty(project.Root)
	if err != nil {
		return fmt.Errorf("检查主工作区状态失败：%w", err)
	}
	if dirty {
		return fmt.Errorf("主工作区有未提交改动，请先提交或清理后再合并")
	}
	wt := t.WorkspaceRef
	branch := ""
	if b, err := gitRun(wt, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		if name := strings.TrimSpace(b); name != "HEAD" {
			branch = name
		}
	}
	if _, err := gitRun(wt, "add", "-A"); err != nil {
		return fmt.Errorf("暂存改动失败")
	}
	out, err := gitRun(wt, "-c", "user.name=agu", "-c", "user.email=agu@local",
		"commit", "-m", "agu: "+t.Title)
	if err != nil && !strings.Contains(strings.ToLower(out), "nothing to commit") {
		return fmt.Errorf("提交改动失败：%s", clip(out, 240))
	}
	hash, err := gitRun(wt, "rev-parse", "HEAD")
	if err != nil {
		return fmt.Errorf("读取提交失败")
	}
	hash = strings.TrimSpace(hash)
	mainHead, _ := gitRun(project.Root, "rev-parse", "HEAD")
	mainHead = strings.TrimSpace(mainHead)
	needCherryPick := hash != "" && hash != mainHead
	args := []string{"cherry-pick", hash}
	if needCherryPick && branch != "" {
		if base, err := gitRun(project.Root, "merge-base", "HEAD", branch); err == nil {
			b := strings.TrimSpace(base)
			if b == hash {
				needCherryPick = false
			} else if b != "" {
				args = []string{"cherry-pick", b + ".." + hash}
			}
		}
	}
	if needCherryPick {
		out, err = gitRun(project.Root, args...)
		if err != nil {
			_, _ = gitRun(project.Root, "cherry-pick", "--abort")
			return fmt.Errorf("合并冲突，已自动回滚：%s", clip(out, 300))
		}
	}
	_, _ = gitRun(project.Root, "worktree", "remove", "--force", wt)
	_ = os.RemoveAll(wt)
	if strings.HasPrefix(branch, "agu/") {
		_, _ = gitRun(project.Root, "branch", "-D", "--", branch)
	}
	_ = r.store.SetWorkspaceRef(ctx, threadID, "")
	msg, _ := r.store.AddMessage(ctx, storage.MessageInput{
		ProjectID: t.ProjectID, ThreadID: threadID, Role: "system", Kind: "note",
		Body: "独立工作树改动已合并到主工作区。",
	})
	r.publishMessage(ctx, msg)
	_ = r.store.CompleteAllTodos(ctx, threadID)
	ev, err := r.store.CompleteThread(ctx, threadID)
	if err != nil {
		return err
	}
	r.publishEvent(ev)
	return nil
}

// DiscardWorktree drops isolated worktree changes and marks the thread cancelled.
func (r *Runtime) DiscardWorktree(ctx context.Context, threadID string) error {
	t, err := r.store.GetThread(ctx, threadID)
	if err != nil {
		return err
	}
	if t.ExecMode == "worktree" && t.WorkspaceRef != "" {
		project, perr := r.store.GetProject(ctx, t.ProjectID)
		if perr == nil && strings.TrimSpace(project.Root) != "" {
			branch := ""
			if b, err := gitRun(t.WorkspaceRef, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
				if name := strings.TrimSpace(b); name != "HEAD" {
					branch = name
				}
			}
			_, _ = gitRun(project.Root, "worktree", "remove", "--force", t.WorkspaceRef)
			_ = os.RemoveAll(t.WorkspaceRef)
			if strings.HasPrefix(branch, "agu/") {
				_, _ = gitRun(project.Root, "branch", "-D", "--", branch)
			}
		}
		_ = r.store.SetWorkspaceRef(ctx, threadID, "")
	}
	_ = r.store.DeletePendingSessionJobs(ctx, threadID)
	ev, err := r.store.SetThreadStatus(ctx, threadID, domain.StatusCancelled)
	if err != nil {
		return err
	}
	r.publishEvent(ev)
	msg, _ := r.store.AddMessage(ctx, storage.MessageInput{
		ProjectID: t.ProjectID, ThreadID: threadID, Role: "system", Kind: "note",
		Body: "已丢弃独立工作树改动。",
	})
	r.publishMessage(ctx, msg)
	return nil
}
