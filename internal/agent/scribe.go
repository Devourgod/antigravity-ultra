package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"
	"unicode/utf8"

	"agu/internal/bus"
	"agu/internal/domain"
	"agu/internal/providers"
)

type sessionMemorySyncPayload struct {
	ThreadID    string   `json:"threadId"`
	Event       string   `json:"event"` // completed | waiting_merge
	Summary     string   `json:"summary"`
	ArtifactIDs []string `json:"artifactIds,omitempty"`
}

type scribeOp struct {
	Op      string `json:"op"`      // upsert | noop
	Path    string `json:"path"`    // e.g. modules/shops.md
	Title   string `json:"title"`   // short Chinese topic title
	Summary string `json:"summary"` // 50-100 char high-density one-liner for MEMORY.md
	Body    string `json:"body"`    // 150-400 char clean topic brief
	Reason  string `json:"reason"`
}

// scheduleSessionMemorySync queues an asynchronous background topic-memory update
// after a work session finishes so MEMORY.md stays an accurate, up-to-date project atlas.
func (r *Runtime) scheduleSessionMemorySync(ctx context.Context, t domain.Thread, event, summary string, turnArtifactIDs []string) {
	if r == nil || t.Kind != domain.ThreadSession {
		return
	}
	// Studio HQ owns Global Shared Memory: never auto-pollute it via Scribe.
	if t.ProjectID == domain.StudioProjectID {
		return
	}
	// Never pollute permanent project memory with read-only or verification threads.
	if t.Mode == domain.ModeReadOnly || t.Mode == domain.ModeVerify {
		return
	}
	if r.Provider().Name() == "mock" {
		return
	}
	trimmed := strings.TrimSpace(summary)
	if trimmed == "" && len(turnArtifactIDs) == 0 {
		return
	}
	_ = r.store.EnqueueJob(ctx, t.ProjectID, "memory_sync", t.ID, sessionMemorySyncPayload{
		ThreadID:    t.ID,
		Event:       event,
		Summary:     clip(trimmed, 3200),
		ArtifactIDs: turnArtifactIDs,
	}, 2*time.Second)
	r.Wake()
}

func (r *Runtime) handleMemorySyncJob(job domain.Job) {
	defer func() {
		if rec := recover(); rec != nil {
			_ = r.store.FailJob(r.ctx, job.ID, "内部异常")
		}
	}()
	r.mu.Lock()
	if r.memBusy[job.ProjectID] {
		r.mu.Unlock()
		_ = r.store.CompleteJob(r.ctx, job.ID)
		var payload map[string]any
		_ = json.Unmarshal([]byte(job.Payload), &payload)
		_ = r.store.EnqueueJob(r.ctx, job.ProjectID, "memory_sync", job.Ref, payload, 1500*time.Millisecond)
		return
	}
	r.memBusy[job.ProjectID] = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.memBusy, job.ProjectID)
		r.mu.Unlock()
	}()

	var payload sessionMemorySyncPayload
	_ = json.Unmarshal([]byte(job.Payload), &payload)
	if payload.ThreadID == "" {
		payload.ThreadID = job.Ref
	}
	if err := r.runSessionMemorySync(r.ctx, job.ProjectID, payload); err != nil {
		log.Printf("memory_sync %s/%s: %v", job.ProjectID, payload.ThreadID, err)
		_ = r.store.FailJob(r.ctx, job.ID, err.Error())
		return
	}
	_ = r.store.CompleteJob(r.ctx, job.ID)
}

func (r *Runtime) runSessionMemorySync(ctx context.Context, projectID string, p sessionMemorySyncPayload) error {
	prov := r.Provider()
	if prov == nil || prov.Name() == "mock" {
		return nil
	}
	project, err := r.store.GetProject(ctx, projectID)
	if err != nil {
		return err
	}
	t, err := r.store.GetThread(ctx, p.ThreadID)
	if err != nil {
		return err
	}

	mems, _ := r.store.ListMemories(ctx, projectID)
	bodies, _ := r.store.MemoryBodies(ctx, projectID)

	var userPrompt strings.Builder
	fmt.Fprintf(&userPrompt, "项目：%s\n当前日期：%s\n\n", project.Name, time.Now().Format("2006-01-02"))
	userPrompt.WriteString("=== 现有主题记忆（优先归并到匹配的已有 path）===\n")
	if len(mems) == 0 {
		userPrompt.WriteString("（暂无记忆）\n")
	} else {
		for _, m := range mems {
			flag := ""
			if m.Pinned {
				flag = " [常驻]"
			}
			fmt.Fprintf(&userPrompt, "- %s%s（%s） — %s\n", m.Path, flag, m.Title, m.Summary)
			if !m.Pinned {
				if body := strings.TrimSpace(bodies[m.Path]); body != "" {
					fmt.Fprintf(&userPrompt, "  现有正文：\n  %s\n", strings.ReplaceAll(clip(body, 600), "\n", "\n  "))
				}
			}
		}
	}

	_, nodeName, effectiveEngine := r.ResolveNodeAndEngine(ctx, t)
	provenanceTag := fmt.Sprintf("[节点: %s | 引擎: %s]", nodeName, effectiveEngine)

	userPrompt.WriteString("\n=== 刚刚完成的工作会话 ===\n")
	fmt.Fprintf(&userPrompt, "会话 ID：%s\n会话标题：%s\n执行环境：%s\n模式：%s | 结束事件：%s\n", t.ID, t.Title, provenanceTag, t.Mode, p.Event)
	if msgs, err := r.store.ListMessages(ctx, t.ID, 12); err == nil {
		var userReqs []string
		for _, m := range msgs {
			if m.Role == "user" && strings.TrimSpace(m.Body) != "" {
				userReqs = append(userReqs, clip(m.Body, 220))
			}
		}
		if len(userReqs) > 0 {
			if len(userReqs) > 3 {
				userReqs = userReqs[len(userReqs)-3:]
			}
			userPrompt.WriteString("用户诉求：\n")
			for _, u := range userReqs {
				fmt.Fprintf(&userPrompt, "- %s\n", u)
			}
		}
	}
	if len(p.ArtifactIDs) > 0 {
		if allArts, err := r.store.ListArtifacts(ctx, projectID); err == nil {
			wanted := map[string]bool{}
			for _, id := range p.ArtifactIDs {
				wanted[id] = true
			}
			var artNames []string
			for _, a := range allArts {
				if wanted[a.ID] {
					artNames = append(artNames, fmt.Sprintf("%s (%s v%d)", a.Name, a.Kind, a.CurrentVersion))
				}
			}
			if len(artNames) > 0 {
				fmt.Fprintf(&userPrompt, "本轮产出文档：%s\n", strings.Join(artNames, "、"))
			}
		}
	}
	fmt.Fprintf(&userPrompt, "会话最终交付总结：\n%s\n", clip(p.Summary, 2800))

	cfg := r.Config()
	model := strings.TrimSpace(cfg.Gemini.CuratorModel)
	if model == "" {
		model = cfg.Gemini.CoordinatorModel
	}
	systemPrompt := resolvePrompt(cfg.Prompts.MemoryScribe, DefaultMemoryScribeRules) + "\n\n" + memoryScribeOutputContract
	res, err := prov.Stream(ctx, providers.Request{
		Model: model,
		Messages: []providers.Message{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: userPrompt.String()},
		},
		MaxTokens: 1200,
		Thinking:  "off",
	}, nil)
	if err != nil {
		return err
	}
	op, ok := parseScribeOp(res.Text)
	if !ok || op.Op != "upsert" {
		return nil
	}
	path := normalizeTopicMemoryPath(op.Path)
	body := strings.TrimSpace(op.Body)
	if path == "" || body == "" {
		return nil
	}
	if !strings.Contains(body, provenanceTag) {
		body = body + "\n\n" + provenanceTag
	}
	// Never overwrite a pinned project convention file automatically from topic scribe.
	if existing, _, err := r.store.MemoryByPath(ctx, projectID, path); err == nil && existing != nil && existing.Pinned {
		return nil
	}
	title := strings.TrimSpace(op.Title)
	if title == "" {
		title = clip(t.Title, 18)
	}
	summary := strings.TrimSpace(op.Summary)
	if summary != "" {
		summary = clip(strings.Join(strings.Fields(summary), " "), 110)
	}
	sources := mergeSourceRef(r.memorySources(ctx, projectID, path), "thread:"+t.ID)
	if _, err := r.store.WriteMemory(ctx, projectID, path, title, summary, body, sources, "scribe", false, "ai"); err != nil {
		return err
	}
	r.hub.Publish(bus.Envelope{
		ProjectID: projectID,
		ThreadID:  t.ID,
		Type:      "memory.committed",
		At:        time.Now().UTC(),
		Ephemeral: true,
	})
	r.MaybeScheduleConsolidation(ctx, projectID)
	return nil
}

func parseScribeOp(raw string) (scribeOp, bool) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "```") {
		if idx := strings.IndexByte(s, '\n'); idx > 0 {
			s = s[idx+1:]
		}
		s = strings.TrimSuffix(strings.TrimSpace(s), "```")
		s = strings.TrimSpace(s)
	}
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start < 0 || end <= start {
		return scribeOp{}, false
	}
	var op scribeOp
	if err := json.Unmarshal([]byte(s[start:end+1]), &op); err != nil {
		return scribeOp{}, false
	}
	op.Op = strings.ToLower(strings.TrimSpace(op.Op))
	if op.Op == "update" || op.Op == "add" {
		op.Op = "upsert"
	}
	return op, op.Op == "upsert" || op.Op == "noop"
}

func normalizeTopicMemoryPath(raw string) string {
	p := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	p = strings.TrimLeft(p, "/")
	if p == "" || strings.Contains(p, "..") {
		return ""
	}
	if !strings.Contains(p, "/") {
		p = "modules/" + p
	}
	if !strings.HasSuffix(strings.ToLower(p), ".md") {
		p += ".md"
	}
	if utf8.RuneCountInString(p) > 80 {
		return ""
	}
	return p
}

func mergeSourceRef(existingJSON, newRef string) string {
	var refs []string
	_ = json.Unmarshal([]byte(existingJSON), &refs)
	newRef = strings.TrimSpace(newRef)
	if newRef != "" {
		found := false
		for _, r := range refs {
			if r == newRef {
				found = true
				break
			}
		}
		if !found {
			refs = append(refs, newRef)
		}
	}
	if len(refs) > 12 {
		refs = refs[len(refs)-12:]
	}
	b, _ := json.Marshal(refs)
	return string(b)
}
