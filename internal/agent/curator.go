package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"agu/internal/domain"
	"agu/internal/providers"
	"agu/internal/storage"
)

type memoryOp struct {
	Op          string   `json:"op"`
	Path        string   `json:"path"`
	Title       string   `json:"title"`
	AppliesWhen string   `json:"applies_when"`
	Body        string   `json:"body"`
	From        []string `json:"from"`
	To          string   `json:"to"`
	Reason      string   `json:"reason"`
}

// MaybeScheduleConsolidation checks the project's MEMORY.md index budget and automatically
// enqueues a background Curator consolidation job when the index nears capacity (>=80%) or fragments pile up.
func (r *Runtime) MaybeScheduleConsolidation(ctx context.Context, projectID string) bool {
	if r == nil || projectID == "" {
		return false
	}
	_, stats, err := r.store.MemoryIndexWithStats(ctx, projectID, 0, storage.DefaultMemoryIndexBudgetBytes)
	if err != nil || !stats.NeedsCurator || stats.TotalCount < 2 {
		return false
	}
	r.mu.Lock()
	if last, ok := r.lastConsolidate[projectID]; ok && time.Since(last) < 10*time.Minute {
		r.mu.Unlock()
		return false
	}
	r.lastConsolidate[projectID] = time.Now()
	r.mu.Unlock()

	if changes, err := r.store.ListMemoryChanges(ctx, projectID, 1); err == nil && len(changes) > 0 {
		if time.Since(changes[0].CreatedAt) < 10*time.Minute {
			return false
		}
	}
	if err := r.store.EnqueueJob(ctx, projectID, "consolidate", projectID, map[string]string{"trigger": "auto"}, 2*time.Second); err != nil {
		return false
	}
	r.Wake()
	return true
}

func (r *Runtime) runConsolidation(ctx context.Context, projectID string) error {
	mems, err := r.store.ListMemories(ctx, projectID)
	if err != nil {
		return err
	}
	if len(mems) < 2 {
		return nil
	}
	bodies, _ := r.store.MemoryBodies(ctx, projectID)
	var b strings.Builder
	for _, m := range mems {
		body := bodies[m.Path]
		if runes := []rune(body); len(runes) > 600 {
			body = string(runes[:600]) + "…"
		}
		flag := ""
		if m.Pinned {
			flag = " [常驻]"
		}
		fmt.Fprintf(&b, "## %s%s\n标题：%s\n适用：%s\n%s\n\n", m.Path, flag, m.Title, m.AppliesWhen, body)
	}
	cfg := r.Config()
	systemPrompt := resolvePrompt(cfg.Prompts.MemoryCurator, DefaultMemoryCuratorRules) + "\n\n" + memoryCuratorOutputContract
	res, err := r.Provider().Stream(ctx, providers.Request{
		Model: cfg.Gemini.CuratorModel,
		Messages: []providers.Message{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: b.String()},
		},
		MaxTokens: 4096,
		Thinking:  "off",
	}, nil)
	if err != nil {
		return err
	}
	ops := parseMemoryOps(res.Text)
	if len(ops) == 0 {
		return nil
	}
	applied := 0
	for _, op := range ops {
		if err := r.applyMemoryOp(ctx, projectID, op); err != nil {
			continue
		}
		applied++
		if applied >= 12 {
			break
		}
	}
	if applied == 0 {
		return nil
	}
	raw, _ := json.Marshal(ops)
	summary := fmt.Sprintf("整理 %d 条记忆，应用 %d 个操作", len(mems), applied)
	_, _ = r.store.CreateMemoryChange(ctx, projectID, summary, string(raw))
	r.emit(ctx, projectID, "", "", "memory.consolidated", map[string]any{
		"ops": applied, "summary": summary,
	})
	return nil
}

func (r *Runtime) applyMemoryOp(ctx context.Context, projectID string, op memoryOp) error {
	isPinned := func(path string) bool {
		if m, _, err := r.store.MemoryByPath(ctx, projectID, path); err == nil && m != nil {
			return m.Pinned
		}
		return false
	}
	switch op.Op {
	case "merge":
		if op.To == "" || len(op.From) == 0 || strings.TrimSpace(op.Body) == "" {
			return fmt.Errorf("merge 缺少 to、from 或 body")
		}
		pinned := isPinned(op.To)
		for _, from := range op.From {
			if isPinned(from) {
				pinned = true
			}
		}
		if _, err := r.store.WriteMemory(ctx, projectID, op.To, titleOr(op.Title, op.To),
			op.AppliesWhen, op.Body, r.memorySources(ctx, projectID, append(op.From, op.To)...), "curator", pinned, "ai"); err != nil {
			return err
		}
		for _, from := range op.From {
			if from == op.To {
				continue
			}
			if isPinned(from) {
				continue
			}
			if err := r.store.DeprecateMemory(ctx, projectID, from, "合并到 "+op.To+"："+op.Reason); err != nil {
				return err
			}
		}
		return nil
	case "update", "add":
		if op.Path == "" || op.Body == "" {
			return fmt.Errorf("%s 缺少 path 或 body", op.Op)
		}
		pinned := op.Op == "update" && isPinned(op.Path)
		_, err := r.store.WriteMemory(ctx, projectID, op.Path, titleOr(op.Title, op.Path),
			op.AppliesWhen, op.Body, r.memorySources(ctx, projectID, op.Path), "curator", pinned, "ai")
		return err
	case "deprecate":
		if op.Path == "" {
			return fmt.Errorf("deprecate 缺少 path")
		}
		if isPinned(op.Path) {
			return fmt.Errorf("不能删除常驻记忆: %s", op.Path)
		}
		return r.store.DeprecateMemory(ctx, projectID, op.Path, op.Reason)
	}
	return fmt.Errorf("未知操作: %s", op.Op)
}

func (r *Runtime) memorySources(ctx context.Context, projectID string, paths ...string) string {
	seen := map[string]bool{}
	out := []string{}
	for _, path := range paths {
		_, v, err := r.store.MemoryByPath(ctx, projectID, path)
		if err != nil || v == nil {
			continue
		}
		var refs []string
		_ = json.Unmarshal([]byte(v.SourceRefs), &refs)
		for _, ref := range refs {
			ref = strings.TrimSpace(ref)
			if ref == "" || seen[ref] {
				continue
			}
			seen[ref] = true
			out = append(out, ref)
		}
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func titleOr(title, path string) string {
	if strings.TrimSpace(title) != "" {
		return title
	}
	return path
}

func parseMemoryOps(text string) []memoryOp {
	start := strings.Index(text, "[")
	end := strings.LastIndex(text, "]")
	if start < 0 || end <= start {
		return nil
	}
	var ops []memoryOp
	if err := json.Unmarshal([]byte(text[start:end+1]), &ops); err != nil {
		return nil
	}
	return ops
}

func (r *Runtime) handleConsolidateJob(job domain.Job) {
	defer func() {
		if rec := recover(); rec != nil {
			_ = r.store.FailJob(r.ctx, job.ID, "内部异常")
		}
	}()
	r.mu.Lock()
	if r.memBusy[job.Ref] {
		r.mu.Unlock()
		_ = r.store.CompleteJob(r.ctx, job.ID)
		_ = r.store.EnqueueJob(r.ctx, job.ProjectID, "consolidate", job.Ref, map[string]any{}, 2*time.Second)
		return
	}
	r.memBusy[job.Ref] = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.memBusy, job.Ref)
		r.mu.Unlock()
	}()
	if err := r.runConsolidation(r.ctx, job.Ref); err != nil {
		_ = r.store.FailJob(r.ctx, job.ID, err.Error())
		return
	}
	_ = r.store.CompleteJob(r.ctx, job.ID)
}
