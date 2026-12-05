package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agu/internal/acp"
	"agu/internal/bus"
	"agu/internal/domain"
	"agu/internal/providers"
	"agu/internal/storage"
)

const (
	watchdogReasonNone int32 = 0
	watchdogReasonIdle int32 = 1
	watchdogReasonMax  int32 = 2
)

var (
	// Disabled by default: rely on the underlying agy CLI's own failure/abort handling
	// rather than adding artificial outer timeouts. Tests may set non-zero values directly.
	sessionIdleTimeout time.Duration = 0
	sessionMaxDuration time.Duration = 0
)

type activityWatchdog struct {
	idleTimeout time.Duration
	maxDuration time.Duration
	lastActive  atomic.Int64
	paused      atomic.Int32
	reason      atomic.Int32
	cancel      context.CancelFunc
	stopCh      chan struct{}
	stopOnce    sync.Once
}

func startActivityWatchdog(parent context.Context, idleTimeout, maxDuration time.Duration) (context.Context, *activityWatchdog) {
	runCtx, cancel := context.WithCancel(parent)
	now := time.Now()
	w := &activityWatchdog{
		idleTimeout: idleTimeout,
		maxDuration: maxDuration,
		cancel:      cancel,
		stopCh:      make(chan struct{}),
	}
	w.lastActive.Store(now.UnixNano())
	if idleTimeout <= 0 && maxDuration <= 0 {
		return runCtx, w
	}

	tick := 5 * time.Second
	if idleTimeout > 0 && idleTimeout/4 < tick {
		tick = idleTimeout / 4
	}
	if maxDuration > 0 && maxDuration/4 < tick {
		tick = maxDuration / 4
	}
	if tick < 10*time.Millisecond {
		tick = 10 * time.Millisecond
	}

	go func() {
		t := time.NewTicker(tick)
		defer t.Stop()
		for {
			select {
			case <-w.stopCh:
				return
			case <-runCtx.Done():
				return
			case cur := <-t.C:
				if w.maxDuration > 0 && cur.Sub(now) >= w.maxDuration {
					if w.reason.CompareAndSwap(watchdogReasonNone, watchdogReasonMax) {
						w.cancel()
					}
					return
				}
				if w.paused.Load() > 0 {
					w.lastActive.Store(cur.UnixNano())
					continue
				}
				if w.idleTimeout > 0 && cur.Sub(time.Unix(0, w.lastActive.Load())) >= w.idleTimeout {
					if w.reason.CompareAndSwap(watchdogReasonNone, watchdogReasonIdle) {
						w.cancel()
					}
					return
				}
			}
		}
	}()

	return runCtx, w
}

func (w *activityWatchdog) Touch() {
	if w != nil {
		w.lastActive.Store(time.Now().UnixNano())
	}
}

func (w *activityWatchdog) Pause() {
	if w != nil {
		w.paused.Add(1)
	}
}

func (w *activityWatchdog) Resume() {
	if w != nil {
		w.Touch()
		w.paused.Add(-1)
	}
}

func (w *activityWatchdog) Cancel() {
	if w != nil && w.cancel != nil {
		w.cancel()
	}
}

func (w *activityWatchdog) Stop() {
	if w != nil {
		w.stopOnce.Do(func() { close(w.stopCh) })
	}
}

func (w *activityWatchdog) Reason() int32 {
	if w == nil {
		return watchdogReasonNone
	}
	return w.reason.Load()
}

func (w *activityWatchdog) LastActiveAt() time.Time {
	if w == nil {
		return time.Time{}
	}
	ns := w.lastActive.Load()
	if ns <= 0 {
		return time.Time{}
	}
	return time.Unix(0, ns).UTC()
}

type runningToolInfo struct {
	Title     string
	StartedAt time.Time
}

// RunHealth exposes ultra-lightweight live execution heartbeat & longest-running
// command info so the UI can flag stuck commands even when activity trace is OFF.
type RunHealth struct {
	RunningTool      string     `json:"runningTool,omitempty"`
	RunningToolSince *time.Time `json:"runningToolSince,omitempty"`
	LastActivityAt   time.Time  `json:"lastActivityAt"`
}

type activeSessionRun struct {
	cancel                 context.CancelFunc
	watchdog               *activityWatchdog
	procMu                 sync.Mutex
	acpClient              *acp.Client
	sessionID              string
	permChans              map[string]chan string
	doneCh                 chan struct{}
	interruptedForFollowup atomic.Bool

	healthMu       sync.Mutex
	runningTools   map[string]runningToolInfo
	reportedToolID string
}

func (run *activeSessionRun) setClient(c *acp.Client) {
	if run == nil {
		return
	}
	run.procMu.Lock()
	run.acpClient = c
	run.procMu.Unlock()
}

func (run *activeSessionRun) setSessionID(sid string) {
	if run == nil {
		return
	}
	run.procMu.Lock()
	run.sessionID = sid
	run.procMu.Unlock()
}

func (run *activeSessionRun) getClientSession() (*acp.Client, string) {
	if run == nil {
		return nil, ""
	}
	run.procMu.Lock()
	defer run.procMu.Unlock()
	return run.acpClient, run.sessionID
}

func (run *activeSessionRun) trackTool(id, title, kind, status string) (changed bool, oldest *runningToolInfo) {
	if run == nil || id == "" {
		return false, nil
	}
	// Track long-running/blocking tool categories (shell commands, MCP calls, subagents/workflows).
	if kind != "command" && kind != "mcp" && kind != "other" {
		return false, nil
	}
	run.healthMu.Lock()
	defer run.healthMu.Unlock()
	if run.runningTools == nil {
		run.runningTools = map[string]runningToolInfo{}
	}
	switch status {
	case "running":
		if existing, ok := run.runningTools[id]; ok {
			if existing.Title == "" && title != "" {
				existing.Title = title
				run.runningTools[id] = existing
			}
		} else {
			run.runningTools[id] = runningToolInfo{Title: clip(strings.TrimSpace(title), 72), StartedAt: time.Now().UTC()}
		}
	default: // done | error
		delete(run.runningTools, id)
	}
	var oldestID string
	var oldestInfo runningToolInfo
	for tid, info := range run.runningTools {
		if oldestID == "" || info.StartedAt.Before(oldestInfo.StartedAt) {
			oldestID = tid
			oldestInfo = info
		}
	}
	if oldestID == run.reportedToolID {
		return false, nil
	}
	run.reportedToolID = oldestID
	if oldestID == "" {
		return true, nil
	}
	cp := oldestInfo
	return true, &cp
}

func (run *activeSessionRun) healthSnapshot() *RunHealth {
	if run == nil {
		return nil
	}
	h := &RunHealth{LastActivityAt: run.watchdog.LastActiveAt()}
	run.healthMu.Lock()
	var oldest *runningToolInfo
	for _, info := range run.runningTools {
		cp := info
		if oldest == nil || cp.StartedAt.Before(oldest.StartedAt) {
			oldest = &cp
		}
	}
	run.healthMu.Unlock()
	if oldest != nil {
		h.RunningTool = oldest.Title
		ts := oldest.StartedAt
		h.RunningToolSince = &ts
	}
	return h
}

// ThreadRunHealth returns live in-memory command/heartbeat health for an active session.
func (r *Runtime) ThreadRunHealth(threadID string) *RunHealth {
	if r == nil || threadID == "" {
		return nil
	}
	r.mu.Lock()
	run := r.activeRuns[threadID]
	r.mu.Unlock()
	return run.healthSnapshot()
}

// cancelActiveRun sends graceful ACP session/cancel first so agy can persist
// a clean resumable session state, falling back to hard context cancellation
// if the child process does not exit within 1.5 seconds.
func (r *Runtime) cancelActiveRun(run *activeSessionRun) {
	if run == nil {
		return
	}
	if c, sid := run.getClientSession(); c != nil && sid != "" {
		_ = c.Cancel(sid)
		go func() {
			if run.doneCh != nil {
				select {
				case <-run.doneCh:
					return
				case <-time.After(1500 * time.Millisecond):
				}
			}
			if run.cancel != nil {
				run.cancel()
			}
		}()
		return
	}
	if run.cancel != nil {
		run.cancel()
	}
}

// runSession executes one turn of a work/readonly/verify session using
// @google/gemini-cli over ACP (or the built-in Mock ACP simulator in mock mode).
// When interrupted mid-turn for a new user steering message, or when follow-up
// user messages arrived while running, it returns requeue=true so handleSessionJob
// can enqueue the next turn strictly after clearing r.running[threadID].
func (r *Runtime) runSession(ctx context.Context, threadID string, interrupted bool, recovered ...bool) (requeue bool, nextInterrupted bool, err error) {
	isRecovered := len(recovered) > 0 && recovered[0]
	t, err := r.store.GetThread(ctx, threadID)
	if err != nil {
		return false, false, err
	}
	if t.Resolution == domain.ResolutionResolved || t.Status == domain.StatusCancelled {
		return false, false, nil
	}
	project, err := r.store.GetProject(ctx, t.ProjectID)
	if err != nil {
		return false, false, err
	}

	if t.Mode == domain.ModeReadOnly && !isAutopilotReviewTitle(t.Title) {
		if msgs, _ := r.store.ListMessages(ctx, t.ID, 6); len(msgs) > 1 {
			for i := len(msgs) - 1; i >= 0; i-- {
				if msgs[i].Role == "user" {
					if shouldPromoteReadOnlyToWork(msgs[i].Body) {
						if err := r.store.SetThreadMode(ctx, t.ID, domain.ModeWork); err == nil {
							t.Mode = domain.ModeWork
						}
					}
					break
				}
			}
		}
	}

	// Execute directly inside the project root so the AI handles native Git branches/PRs cleanly.
	dir := project.Root
	if t.ExecMode != "direct" || t.WorkspaceRef != "" {
		_ = r.store.SetExecMode(ctx, t.ID, "direct")
		_ = r.store.SetWorkspaceRef(ctx, t.ID, "")
		t.ExecMode = "direct"
		t.WorkspaceRef = ""
	}

	ev, _ := r.store.SetThreadStatus(ctx, t.ID, domain.StatusRunning)
	r.publishEvent(ev)

	cfg := r.Config()
	desiredModel := strings.TrimSpace(t.Model)
	if desiredModel == "" {
		desiredModel = strings.TrimSpace(cfg.CLI.Model)
	}
	modelLabel := desiredModel
	if modelLabel == "" {
		if cfg.CLI.Engine == "agy" {
			modelLabel = "agy-default"
		} else {
			modelLabel = "gemini-cli"
		}
	}
	if cfg.Provider == "mock" {
		modelLabel = "mock-acp"
	}
	_ = r.store.SetThreadModel(ctx, t.ID, modelLabel)

	turn, err := r.store.StartTurn(ctx, t.ID, modelLabel)
	if err != nil {
		return false, false, err
	}

	runCtx, watchdog := startActivityWatchdog(ctx, sessionIdleTimeout, sessionMaxDuration)
	run := &activeSessionRun{
		cancel:    watchdog.Cancel,
		watchdog:  watchdog,
		permChans: map[string]chan string{},
		doneCh:    make(chan struct{}),
	}
	r.registerRun(t.ID, run)
	defer func() {
		close(run.doneCh)
		watchdog.Stop()
		watchdog.Cancel()
		r.unregisterRun(t.ID)
	}()

	// Honor any CancelThread / InterruptThread that arrived during startup before registerRun.
	r.mu.Lock()
	earlyCancel := r.cancelPending[t.ID]
	earlyInterrupt := r.interruptPending[t.ID]
	r.mu.Unlock()
	if earlyCancel {
		_ = r.store.FinishTurn(ctx, turn.ID, "cancelled", 0, 0)
		return false, false, nil
	}
	if earlyInterrupt {
		_ = r.store.FinishTurn(ctx, turn.ID, "cancelled", 0, 0)
		return true, true, nil
	}

	artSnapBefore := r.threadArtifactSnapshot(ctx, t.ProjectID, t.ID)

	var finalText string
	var finalSegMs int64
	var lastFlushedText string
	var usageIn, usageOut int
	var runErr error

	if cfg.Provider == "mock" {
		finalText, usageIn, usageOut, runErr = r.runMockACPTurn(runCtx, t, turn, project, dir, run)
		if !turn.StartedAt.IsZero() {
			if durMs := time.Since(turn.StartedAt).Milliseconds(); durMs > 0 {
				finalSegMs = durMs
			} else {
				finalSegMs = 1
			}
		}
	} else {
		var res acpTurnResult
		res, runErr = r.runRealACPTurn(runCtx, t, turn, project, dir, run, interrupted, isRecovered)
		finalText = res.FinalText
		finalSegMs = res.FinalSegmentMs
		lastFlushedText = res.LastFlushedText
		usageIn = res.UsageIn
		usageOut = res.UsageOut
	}

	steered := run.interruptedForFollowup.Load()
	_ = r.store.FinishRunningActivities(ctx, t.ID, func() string {
		if runErr != nil && !steered {
			return "error"
		}
		return "done"
	}())

	if steered {
		_ = r.store.FinishTurn(ctx, turn.ID, "cancelled", usageIn, usageOut)
		return true, true, nil
	}

	if runErr != nil {
		switch watchdog.Reason() {
		case watchdogReasonIdle:
			_ = r.store.FinishTurn(ctx, turn.ID, "failed", usageIn, usageOut)
			return false, false, r.failSession(ctx, t, fmt.Sprintf("长时间无响应（已超过 %d 分钟未收到任何进展输出），已自动中断；直接回复「继续」或点重试可承接进度。", int(sessionIdleTimeout/time.Minute)))
		case watchdogReasonMax:
			_ = r.store.FinishTurn(ctx, turn.ID, "failed", usageIn, usageOut)
			return false, false, r.failSession(ctx, t, fmt.Sprintf("单轮执行已达到最大安全时长上限（%d 小时），已暂停以保护进度；直接回复「继续」即可承接当前进度收尾。", int(sessionMaxDuration/time.Hour)))
		}
		if runCtx.Err() == context.Canceled || runErr == context.Canceled {
			_ = r.store.FinishTurn(ctx, turn.ID, "cancelled", usageIn, usageOut)
			ev, _ := r.store.SetThreadStatus(ctx, t.ID, domain.StatusCancelled)
			r.publishEvent(ev)
			return false, false, nil
		}
		_ = r.store.FinishTurn(ctx, turn.ID, "failed", usageIn, usageOut)
		return false, false, r.failSession(ctx, t, runErr.Error())
	}

	_ = r.store.FinishTurn(ctx, turn.ID, "completed", usageIn, usageOut)

	finalText = stripGoalSentinels(finalText)
	turnArtIDs := r.artifactsChangedSince(ctx, t.ProjectID, t.ID, artSnapBefore)
	if finalText != "" {
		kind := "report"
		if t.Mode == domain.ModeReadOnly {
			kind = "chat"
		}
		if finalSegMs <= 0 && !turn.StartedAt.IsZero() {
			if durMs := time.Since(turn.StartedAt).Milliseconds(); durMs > 0 {
				finalSegMs = durMs
			} else {
				finalSegMs = 1
			}
		}
		msg, err := r.store.AddMessage(ctx, storage.MessageInput{
			ProjectID: t.ProjectID, ThreadID: t.ID, Role: "assistant", Kind: kind,
			Body: finalText, DurationMs: finalSegMs,
		})
		if err == nil {
			r.publishMessage(ctx, msg)
		}
	}
	reportSummary := finalText
	if reportSummary == "" {
		reportSummary = strings.TrimSpace(lastFlushedText)
	}

	// If a pending decision card was created via agu_ask_user, pause for user choice.
	if decs, _ := r.store.ListDecisions(ctx, t.ID, 10); len(decs) > 0 {
		for _, d := range decs {
			if d.Status == "pending" {
				ev, _ := r.store.SetThreadStatus(ctx, t.ID, domain.StatusWaitingDecision)
				r.publishEvent(ev)
				summary := d.Question
				if reportSummary != "" && !strings.Contains(reportSummary, d.Question) {
					summary = reportSummary + "\n等待拍板：" + d.Question
				}
				r.notifyCoordinatorReport(ctx, t, "waiting_decision", summary, turnArtIDs)
				return false, false, nil
			}
		}
	}

	// Check if user sent follow-up messages while CLI was running.
	// Return requeue=true so handleSessionJob re-enqueues strictly after clearing r.running[t.ID].
	if newCount, _ := r.store.UserMessagesAfter(ctx, t.ID, turn.StartRowID); newCount > 0 {
		return true, false, nil
	}

	_ = r.store.CompleteAllTodos(ctx, t.ID)
	ev, _ = r.store.CompleteThread(ctx, t.ID)
	r.publishEvent(ev)
	if !isAutopilotThreadTitle(t.Title) {
		r.notifyCoordinatorReport(ctx, t, "completed", reportSummary, turnArtIDs)
	}
	r.scheduleSessionMemorySync(ctx, t, "completed", reportSummary, turnArtIDs)
	return false, false, nil
}

func (r *Runtime) failSession(ctx context.Context, t domain.Thread, cause string) error {
	ev, _ := r.store.SetThreadStatus(ctx, t.ID, domain.StatusFailed)
	r.publishEvent(ev)
	msg, err := r.store.AddMessage(ctx, storage.MessageInput{
		ProjectID: t.ProjectID, ThreadID: t.ID, Role: "system", Kind: "note",
		Body: "执行异常：" + cause,
	})
	if err == nil {
		r.publishMessage(ctx, msg)
	}
	if !isAutopilotThreadTitle(t.Title) {
		r.notifyCoordinatorReport(ctx, t, "failed", cause, nil)
	}
	return nil
}

type acpTurnResult struct {
	FinalText       string
	FinalSegmentMs  int64
	LastFlushedText string
	UsageIn         int
	UsageOut        int
}

type turnSegmentBuffer struct {
	mu           sync.Mutex
	buf          strings.Builder
	segmentStart time.Time
	lastFlushed  string
}

func newTurnSegmentBuffer(start time.Time) *turnSegmentBuffer {
	if start.IsZero() {
		start = time.Now().UTC()
	}
	return &turnSegmentBuffer{segmentStart: start}
}

func (s *turnSegmentBuffer) Append(delta string) {
	s.mu.Lock()
	s.buf.WriteString(delta)
	s.mu.Unlock()
}

// TakeForFlush atomically drains any non-empty, non-error text segment accumulated
// so far, records its elapsed duration, and advances segmentStart for the next segment.
func (s *turnSegmentBuffer) TakeForFlush(now time.Time) (body string, durMs int64, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.buf.Len() == 0 {
		return "", 0, false
	}
	body = stripGoalSentinels(s.buf.String())
	if body == "" || isTransientUpstreamErrorText(body) {
		return "", 0, false
	}
	s.buf.Reset()
	durMs = now.Sub(s.segmentStart).Milliseconds()
	if durMs <= 0 {
		durMs = 1
	}
	s.segmentStart = now
	s.lastFlushed = body
	return body, durMs, true
}

func (s *turnSegmentBuffer) ResetCurrent() {
	s.mu.Lock()
	s.buf.Reset()
	s.mu.Unlock()
}

func (s *turnSegmentBuffer) CurrentText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func (s *turnSegmentBuffer) BuildResult(usageIn, usageOut int) acpTurnResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	segMs := time.Since(s.segmentStart).Milliseconds()
	if segMs <= 0 {
		segMs = 1
	}
	return acpTurnResult{
		FinalText:       s.buf.String(),
		FinalSegmentMs:  segMs,
		LastFlushedText: s.lastFlushed,
		UsageIn:         usageIn,
		UsageOut:        usageOut,
	}
}

func (r *Runtime) runRealACPTurn(ctx context.Context, t domain.Thread, turn domain.Turn, project domain.Project, dir string, run *activeSessionRun, interrupted bool, recovered bool) (acpTurnResult, error) {
	cfg := r.Config()
	engine := cfg.CLI.Engine
	if engine == "" {
		engine = "agy"
	}
	desiredModel := strings.TrimSpace(t.Model)
	if desiredModel == "" || desiredModel == "agy-default" || desiredModel == "gemini-cli" || desiredModel == "mock-acp" {
		desiredModel = strings.TrimSpace(cfg.CLI.Model)
	}

	var bin string
	var args []string
	var env []string

	if engine == "agy" {
		var err error
		bin, err = providers.ResolveAgyBinary(cfg.CLI.Binary)
		if err != nil {
			return acpTurnResult{}, err
		}
		args = []string{"acp", "--stdio"}
		if cfg.CLI.Sandbox {
			args = append(args, "--sandbox")
		}
		if len(cfg.CLI.ExtraArgs) > 0 {
			args = append(args, cfg.CLI.ExtraArgs...)
		}
		env = os.Environ()
	} else {
		var prefix []string
		var err error
		bin, prefix, _, err = providers.ResolveCLIBinary(cfg.CLI.Binary)
		if err != nil {
			return acpTurnResult{}, err
		}
		args = append([]string{}, prefix...)
		args = append(args, "--acp", "--skip-trust")
		if t.Mode == domain.ModeReadOnly || t.Mode == domain.ModeVerify {
			args = append(args, "--approval-mode", "plan")
		}
		if desiredModel != "" {
			args = append(args, "-m", desiredModel)
		}
		if cfg.CLI.Sandbox {
			args = append(args, "--sandbox")
		}
		if len(cfg.CLI.ExtraArgs) > 0 {
			args = append(args, cfg.CLI.ExtraArgs...)
		}
		env = providers.BuildCLIEnv(cfg.CLI.AuthMode, cfg.APIKey())
	}

	segs := newTurnSegmentBuffer(turn.StartedAt)
	var seenToolMu sync.Mutex
	seenTools := map[string]bool{}
	var stderrMu sync.Mutex
	var stderrTail []string
	var activeTurn atomic.Bool

	// Flush accumulated visible text into a persisted mid-turn assistant chat message
	// whenever the agent transitions into a new tool call, thinking step, plan update,
	// or permission prompt — mirroring Antigravity's multi-step progress updates.
	flushMidTurnProgress := func() {
		body, durMs, ok := segs.TakeForFlush(time.Now().UTC())
		if !ok {
			return
		}
		msg, err := r.store.AddMessage(ctx, storage.MessageInput{
			ProjectID:  t.ProjectID,
			ThreadID:   t.ID,
			Role:       "assistant",
			Kind:       "chat",
			Body:       body,
			DurationMs: durMs,
		})
		if err == nil {
			r.publishMessage(ctx, msg)
			r.publishEphemeral(t.ProjectID, t.ID, turn.ID, "turn.delta", map[string]string{
				"kind": "text_reset",
			})
		}
	}

	handler := acp.Handler{
		OnTextDelta: func(delta string) {
			run.watchdog.Touch()
			if !activeTurn.Load() {
				return
			}
			segs.Append(delta)
			r.publishEphemeral(t.ProjectID, t.ID, turn.ID, "turn.delta", map[string]string{
				"kind": "text", "text": delta,
			})
		},
		OnThoughtDelta: func(delta string) {
			run.watchdog.Touch()
			if !activeTurn.Load() {
				return
			}
			// Thinking after visible text always marks a new LLM generation step (e.g. after background wakeup).
			flushMidTurnProgress()
			if !r.Config().CLI.ShowActivityTrace {
				return
			}
			r.publishEphemeral(t.ProjectID, t.ID, turn.ID, "turn.delta", map[string]string{
				"kind": "thought", "text": delta,
			})
		},
		OnToolUpdate: func(u acp.ToolUpdate) {
			run.watchdog.Touch()
			if !activeTurn.Load() {
				return
			}
			// Only flush when a NEW tool call starts (never split a streaming sentence when
			// an earlier background tool emits a late completion update).
			isNewTool := false
			if u.ToolCallID != "" {
				seenToolMu.Lock()
				if !seenTools[u.ToolCallID] {
					seenTools[u.ToolCallID] = true
					isNewTool = true
				}
				seenToolMu.Unlock()
			} else if u.Status == "running" {
				isNewTool = true
			}
			if isNewTool {
				flushMidTurnProgress()
			}
			locs := relativizeLocations(dir, project.Root, u.Locations)
			title := prettifyActivityTitle(u.Kind, u.Title, dir, project.Root, locs)
			if changed, oldest := run.trackTool(u.ToolCallID, title, u.Kind, u.Status); changed {
				payload := map[string]string{"kind": "running_tool"}
				if oldest != nil {
					payload["title"] = oldest.Title
					payload["since"] = oldest.StartedAt.Format(time.RFC3339)
				}
				r.publishEphemeral(t.ProjectID, t.ID, turn.ID, "turn.delta", payload)
			}
			if !r.Config().CLI.ShowActivityTrace {
				return
			}
			_, ev, err := r.store.UpsertActivity(ctx, storage.ActivityInput{
				ProjectID:     t.ProjectID,
				ThreadID:      t.ID,
				TurnID:        turn.ID,
				ExternalID:    u.ToolCallID,
				Kind:          u.Kind,
				Title:         title,
				Status:        u.Status,
				InputSummary:  u.InputSummary,
				OutputSummary: u.OutputSummary,
				Locations:     locs,
			})
			if err == nil {
				r.publishEvent(ev)
			}
		},
		OnPlan: func(entries []acp.PlanEntry) {
			run.watchdog.Touch()
			if !activeTurn.Load() {
				return
			}
			flushMidTurnProgress()
			items := make([]storage.TodoItem, 0, len(entries))
			for _, e := range entries {
				items = append(items, storage.TodoItem{Text: e.Content, Status: e.Status})
			}
			if todos, err := r.store.ReplaceTodosDetailed(ctx, t.ID, items); err == nil {
				r.publishEphemeral(t.ProjectID, t.ID, turn.ID, "todos.updated", todos)
				// Let the newly active plan step take over the live running bar cleanly.
				r.publishEphemeral(t.ProjectID, t.ID, turn.ID, "turn.delta", map[string]string{
					"kind": "focus", "text": "",
				})
			}
		},
		OnFocus: func(text string) {
			run.watchdog.Touch()
			if !activeTurn.Load() {
				return
			}
			flushMidTurnProgress()
			r.publishEphemeral(t.ProjectID, t.ID, turn.ID, "turn.delta", map[string]string{
				"kind": "focus", "text": strings.TrimSpace(text),
			})
		},
		OnPermission: func(pctx context.Context, req acp.PermissionRequest) acp.PermissionResponse {
			if activeTurn.Load() {
				flushMidTurnProgress()
			}
			run.watchdog.Pause()
			defer run.watchdog.Resume()
			return r.handleACPPermission(pctx, t, dir, run, req)
		},
		OnStderr: func(line string) {
			if strings.TrimSpace(line) != "" {
				run.watchdog.Touch()
				stderrMu.Lock()
				stderrTail = append(stderrTail, line)
				if len(stderrTail) > 12 {
					stderrTail = stderrTail[len(stderrTail)-12:]
				}
				stderrMu.Unlock()
			}
		},
	}

	client, err := acp.Start(ctx, bin, args, dir, env, handler)
	if err != nil {
		engineName := "Gemini CLI (ACP)"
		if engine == "agy" {
			engineName = "Antigravity CLI (agy acp)"
		}
		return acpTurnResult{}, fmt.Errorf("启动 %s 失败: %w", engineName, err)
	}
	defer client.Close()
	run.setClient(client)

	if err := client.Initialize(ctx); err != nil {
		stderrMu.Lock()
		tailCopy := strings.Join(stderrTail, "\n")
		stderrMu.Unlock()
		return acpTurnResult{}, fmt.Errorf("ACP 握手失败: %w (stderr: %s)", err, clip(tailCopy, 300))
	}

	mcps := r.buildMCPServers(project.ID, t)
	sessionID := t.CLISessionID
	loaded := false
	if sessionID != "" && client.SupportsLoadSession() {
		if err := client.LoadSession(ctx, sessionID, dir, mcps); err == nil {
			loaded = true
		}
	}
	sysInjected := false
	if !loaded {
		sysCtx := ""
		if client.SupportsSystemPromptAppend() {
			sysCtx = r.buildSessionSystemContext(ctx, t, project, dir)
			sysInjected = strings.TrimSpace(sysCtx) != ""
		}
		sessionID, err = client.NewSessionWithSystemPrompt(ctx, dir, mcps, sysCtx)
		if err != nil {
			return acpTurnResult{}, fmt.Errorf("创建 ACP 会话失败: %w", err)
		}
		_ = r.store.SetCLISessionID(ctx, t.ID, sessionID)
	}
	run.setSessionID(sessionID)

	// Apply ACP session mode & model for Antigravity ACP (best-effort if supported).
	if engine == "agy" {
		if desiredModel != "" {
			if err := client.SetModel(ctx, sessionID, desiredModel); err != nil {
				log.Printf("acp set_model %s: %v", desiredModel, err)
			}
		}
		acpMode := "default"
		if t.Mode == domain.ModeReadOnly || t.Mode == domain.ModeVerify {
			acpMode = "plan"
		} else if cfg.CLI.PermissionPolicy == "auto" || cfg.CLI.PermissionPolicy == "yolo" {
			acpMode = "accept-edits"
		}
		if err := client.SetMode(ctx, sessionID, acpMode); err != nil {
			log.Printf("acp set_mode %s: %v", acpMode, err)
		}
	}

	promptText := r.buildSessionPromptWithMode(ctx, t, project, dir, loaded, sysInjected, interrupted, recovered)
	// Pass user image attachments as ACP image blocks, and pass non-image uploaded files
	// with their absolute local disk paths so the agent can read/extract/copy them directly.
	// Skip re-attaching old files when seamlessly resuming a loaded session after a server restart.
	var userAtts []resolvedAttachment
	if !(loaded && recovered) {
		userAtts = r.latestUserAttachments(ctx, t.ID, loaded)
	}
	var imgBlocks []acp.ContentBlock
	var fileLines []string
	for _, a := range userAtts {
		if a.IsImage {
			if st, serr := os.Stat(a.Path); serr == nil && st.Mode().IsRegular() && st.Size() > 0 && st.Size() <= 8<<20 {
				if data, err := os.ReadFile(a.Path); err == nil && len(data) <= 8<<20 {
					imgBlocks = append(imgBlocks, acp.ContentBlock{
						Type:     "image",
						Data:     base64.StdEncoding.EncodeToString(data),
						MimeType: a.Mime,
					})
					continue
				}
			}
		}
		name := strings.TrimSpace(a.Attachment.Name)
		if name == "" {
			name = filepath.Base(a.Path)
		}
		fileLines = append(fileLines, fmt.Sprintf("- %s（%s，%s）-> %s", name, formatByteSize(a.Size), a.Mime, a.Path))
	}
	if len(imgBlocks) > 0 {
		promptText += fmt.Sprintf("\n\n（注：本轮附带了 %d 张用户上传的图片，已随本条请求直接传入，请直接结合图片内容处理。）", len(imgBlocks))
	}
	if len(fileLines) > 0 {
		promptText += "\n\n（注：本轮附带了以下用户上传的文件，已保存在本地可直接读取、解析或复制到项目中使用：\n" + strings.Join(fileLines, "\n") + "\n）"
	}
	blocks := make([]acp.ContentBlock, 0, 1+len(imgBlocks))
	blocks = append(blocks, acp.ContentBlock{Type: "text", Text: promptText})
	blocks = append(blocks, imgBlocks...)

	activeTurn.Store(true)
	res, err := client.Prompt(ctx, sessionID, blocks)
	if err != nil {
		return segs.BuildResult(res.PromptTokens, res.CompletionTokens), fmt.Errorf("ACP 执行中断: %w", err)
	}
	if strings.EqualFold(res.StopReason, "cancelled") {
		return segs.BuildResult(res.PromptTokens, res.CompletionTokens), context.Canceled
	}
	totalIn, totalOut := res.PromptTokens, res.CompletionTokens

	// Auto-retry once if agy surfaced a bare transient upstream API error (e.g. 404 NOT_FOUND
	// from expired upstream context cache or 503/504 blip) instead of a real assistant reply.
	if errBanner := strings.TrimSpace(segs.CurrentText()); isTransientUpstreamErrorText(errBanner) {
		log.Printf("acp transient upstream error on thread %s (%q); auto-retrying once", t.ID, clip(errBanner, 120))
		r.publishEphemeral(t.ProjectID, t.ID, turn.ID, "turn.delta", map[string]string{
			"kind": "thought", "text": "\n上游接口偶发瞬断，正在自动重试续跑…\n",
		})
		select {
		case <-ctx.Done():
			return segs.BuildResult(totalIn, totalOut), context.Canceled
		case <-time.After(2 * time.Second):
		}
		segs.ResetCurrent()
		r.publishEphemeral(t.ProjectID, t.ID, turn.ID, "turn.delta", map[string]string{
			"kind": "text_reset",
		})
		retryBlocks := []acp.ContentBlock{{
			Type: "text",
			Text: "刚才上游模型接口偶发瞬断，请基于当前已完成的步骤直接继续完成本轮任务。",
		}}
		res2, err2 := client.Prompt(ctx, sessionID, retryBlocks)
		totalIn += res2.PromptTokens
		totalOut += res2.CompletionTokens
		if err2 != nil {
			return segs.BuildResult(totalIn, totalOut), fmt.Errorf("ACP 重试中断: %w", err2)
		}
		if strings.EqualFold(res2.StopReason, "cancelled") {
			return segs.BuildResult(totalIn, totalOut), context.Canceled
		}
		if errBanner2 := strings.TrimSpace(segs.CurrentText()); isTransientUpstreamErrorText(errBanner2) {
			return acpTurnResult{UsageIn: totalIn, UsageOut: totalOut}, fmt.Errorf("上游模型接口连续瞬断（%s），请稍后点重试或回复「继续」", clip(errBanner2, 140))
		}
	}
	return segs.BuildResult(totalIn, totalOut), nil
}

// isTransientUpstreamErrorText detects bare upstream API error banners emitted as plain text
// by agy ACP (such as "⚠ NOT_FOUND (code 404): Requested entity was not found.") so AGU can
// auto-retry once instead of marking the thread completed with an error banner.
func isTransientUpstreamErrorText(text string) bool {
	s := strings.TrimSpace(text)
	if s == "" || len([]rune(s)) > 400 {
		return false
	}
	low := strings.ToLower(s)
	hasTransientCode := strings.Contains(low, "not_found (code 404)") ||
		strings.Contains(low, "requested entity was not found") ||
		strings.Contains(low, "unavailable (code 503)") ||
		strings.Contains(low, "deadline_exceeded (code 504)") ||
		strings.Contains(low, "internal (code 500)")
	if !hasTransientCode {
		return false
	}
	return strings.HasPrefix(s, "⚠") ||
		strings.HasPrefix(low, "error:") ||
		strings.HasPrefix(low, "api error") ||
		strings.HasPrefix(low, "not_found") ||
		strings.HasPrefix(low, "unavailable") ||
		strings.HasPrefix(low, "internal")
}

func (r *Runtime) handleACPPermission(ctx context.Context, t domain.Thread, dir string, run *activeSessionRun, req acp.PermissionRequest) acp.PermissionResponse {
	pickByKind := func(kinds ...string) string {
		for _, k := range kinds {
			for _, o := range req.Options {
				if o.Kind == k {
					return o.OptionID
				}
			}
		}
		return ""
	}
	allowID := pickByKind("allow_once", "allow_always")
	rejectID := pickByKind("reject_once", "reject_always")

	// Read-only / verify sessions strictly refuse edits and risky shell commands.
	if t.Mode == domain.ModeReadOnly || t.Mode == domain.ModeVerify {
		if req.Kind == "read" || req.Kind == "search" || req.Kind == "thought" || req.Kind == "mcp" {
			return acp.PermissionResponse{OptionID: allowID}
		}
		if req.Kind == "command" && !isDangerousCommand(req.Detail+" "+req.Title) {
			return acp.PermissionResponse{OptionID: allowID}
		}
		if rejectID != "" {
			return acp.PermissionResponse{OptionID: rejectID}
		}
		return acp.PermissionResponse{Cancelled: true}
	}

	cfg := r.Config()
	switch cfg.CLI.PermissionPolicy {
	case "yolo":
		if id := pickByKind("allow_always", "allow_once"); id != "" {
			return acp.PermissionResponse{OptionID: id}
		}
		if len(req.Options) > 0 {
			return acp.PermissionResponse{OptionID: req.Options[0].OptionID}
		}
		return acp.PermissionResponse{OptionID: "allow_once"}
	case "auto":
		if !touchesProtectedPath(req.Locations, req.Detail, cfg.Protected) && allowID != "" {
			return acp.PermissionResponse{OptionID: allowID}
		}
	case "smart":
		if (req.Kind == "read" || req.Kind == "search" || req.Kind == "thought" || req.Kind == "mcp") && allowID != "" {
			return acp.PermissionResponse{OptionID: allowID}
		}
		if req.Kind == "edit" && !touchesProtectedPath(req.Locations, req.Detail, cfg.Protected) && allowID != "" {
			return acp.PermissionResponse{OptionID: allowID}
		}
		if req.Kind == "command" && !isDangerousCommand(req.Detail+" "+req.Title) && !touchesProtectedPath(req.Locations, req.Detail, cfg.Protected) && allowID != "" {
			return acp.PermissionResponse{OptionID: allowID}
		}
	case "ask":
		if (req.Kind == "read" || req.Kind == "search" || req.Kind == "thought") && allowID != "" {
			return acp.PermissionResponse{OptionID: allowID}
		}
	}

	// Unattended Autopilot runs must never stall overnight waiting on a human permission card.
	if isAutopilotThreadTitle(t.Title) {
		if rej := pickByKind("reject_once", "reject_always"); rej != "" {
			return acp.PermissionResponse{OptionID: rej}
		}
		return acp.PermissionResponse{Cancelled: true}
	}

	// Pause and surface a crisp Permission Card in the workbench!
	opts := make([]domain.PermissionOption, 0, len(req.Options))
	for _, o := range req.Options {
		opts = append(opts, domain.PermissionOption{OptionID: o.OptionID, Name: o.Name, Kind: o.Kind})
	}
	if len(opts) == 0 {
		opts = []domain.PermissionOption{
			{OptionID: "allow_once", Name: "允许一次", Kind: "allow_once"},
			{OptionID: "reject_once", Name: "拒绝", Kind: "reject_once"},
		}
	}
	shortTitle := firstParagraphSummary(req.Title, 110)
	if shortTitle == "" {
		shortTitle = "执行终端或敏感操作"
	}
	detail := strings.TrimSpace(req.Detail)
	if detail == "" && strings.TrimSpace(req.Title) != shortTitle {
		detail = strings.TrimSpace(req.Title)
	}
	perm, ev, err := r.store.CreatePermission(ctx, t.ProjectID, t.ID, req.ToolCallID, shortTitle, req.Kind, detail, opts)
	if err != nil {
		return acp.PermissionResponse{Cancelled: true}
	}
	r.publishEvent(ev)
	stEv, _ := r.store.SetThreadStatus(ctx, t.ID, domain.StatusWaitingPermission)
	r.publishEvent(stEv)
	r.notifyCoordinatorReport(ctx, t, "waiting_permission", req.Title+" "+req.Detail, nil)

	ch := r.registerPermChan(t.ID, perm.ID)
	defer r.unregisterPermChan(t.ID, perm.ID)

	select {
	case <-ctx.Done():
		return acp.PermissionResponse{Cancelled: true}
	case chosen := <-ch:
		stEv, _ := r.store.SetThreadStatus(ctx, t.ID, domain.StatusRunning)
		r.publishEvent(stEv)
		if chosen == "" {
			return acp.PermissionResponse{Cancelled: true}
		}
		return acp.PermissionResponse{OptionID: chosen}
	}
}

func touchesProtectedPath(locs []string, detail string, protected []string) bool {
	check := func(s string) bool {
		norm := strings.ToLower(filepath.ToSlash(s))
		for _, p := range protected {
			p = strings.ToLower(strings.TrimSpace(filepath.ToSlash(p)))
			if p != "" && strings.Contains(norm, p) {
				return true
			}
		}
		return false
	}
	for _, l := range locs {
		if check(l) {
			return true
		}
	}
	return check(detail)
}

func isDangerousCommand(s string) bool {
	lower := strings.ToLower(s)
	for _, kw := range []string{
		"git push", "git reset --hard", "rm -rf", "del /s", "format ", "npm publish",
		"kubectl apply", "terraform apply", "drop table",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func mcpRoleForThread(projectID string, t domain.Thread) string {
	if isAutopilotReviewTitle(t.Title) {
		return "autopilot-review"
	}
	if isAutopilotThreadTitle(t.Title) {
		return "autopilot-build"
	}
	if projectID == domain.StudioProjectID {
		return "studio"
	}
	return "standard"
}

func (r *Runtime) buildMCPServers(projectID string, t domain.Thread) []acp.MCPServerSpec {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	cfg := r.Config()
	port := "17890"
	if _, p, err := net.SplitHostPort(cfg.Server.Listen); err == nil && p != "" {
		port = p
	}
	base := "http://127.0.0.1:" + port
	tok := strings.TrimSpace(cfg.Server.InternalToken)
	if tok == "" {
		tok = strings.TrimSpace(cfg.Server.Token)
	}
	env := []acp.MCPEnvVar{}
	if tok != "" {
		env = append(env, acp.MCPEnvVar{Name: "AGU_MCP_TOKEN", Value: tok})
	}
	return []acp.MCPServerSpec{{
		Name:    "agu",
		Command: exe,
		Args: []string{
			"mcp-serve",
			"--server", base,
			"--project", projectID,
			"--thread", t.ID,
			"--role", mcpRoleForThread(projectID, t),
		},
		Env: env,
	}}
}

// stripGoalSentinels removes internal HTML sentinel comments emitted by agy's native
// /goal runner (e.g. <!-- GOAL_COMPLETE --> / <!-- GOAL_CANCELLED -->) so persisted
// reports, coordinator notifications, and summaries stay clean.
func stripGoalSentinels(s string) string {
	s = strings.ReplaceAll(s, "<!-- GOAL_COMPLETE -->", "")
	s = strings.ReplaceAll(s, "<!-- GOAL_CANCELLED -->", "")
	return strings.TrimSpace(s)
}

// extractLeadingSlashCommand checks whether text begins with a native ACP slash command
// such as "/goal ...", "/boost ...", "/teamwork ...", or "/compact".
// File paths like "/usr/bin/foo" or "/p/prj_1/index.html" return ok=false because the
// token immediately after "/" is followed by "/" rather than whitespace or EOF.
func extractLeadingSlashCommand(text string) (cmd string, args string, ok bool) {
	s := strings.TrimSpace(strings.TrimPrefix(text, "\uFEFF"))
	if !strings.HasPrefix(s, "/") || len(s) < 3 {
		return "", "", false
	}
	rest := s[1:]
	end := 0
	for end < len(rest) {
		ch := rest[end]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') ||
			(end > 0 && ((ch >= '0' && ch <= '9') || ch == '-' || ch == '_')) {
			end++
			continue
		}
		break
	}
	if end < 2 || end > 48 {
		return "", "", false
	}
	if end < len(rest) {
		next := rest[end]
		if next != ' ' && next != '\t' && next != '\n' && next != '\r' {
			return "", "", false
		}
	}
	return strings.ToLower(rest[:end]), strings.TrimSpace(rest[end:]), true
}

// isNativeACPSessionCommand reports whether a slash command typed in project coordinator
// chat should be fast-path dispatched verbatim to a work session so agy ACP expands it natively.
func isNativeACPSessionCommand(cmd string) bool {
	switch strings.ToLower(strings.TrimSpace(cmd)) {
	case "goal", "boost", "teamwork", "swarm", "plan", "grill-me", "browser", "learn", "schedule":
		return true
	default:
		return false
	}
}

func (r *Runtime) buildSessionSystemContext(ctx context.Context, t domain.Thread, project domain.Project, dir string) string {
	var b strings.Builder
	ledger := r.buildWorkspaceLedger(ctx, project, t.ID)
	fmt.Fprintf(&b, "你是项目「%s」的工作会话，工作目录：%s。\n", project.Name, dir)
	if strings.TrimSpace(project.Goal) != "" {
		fmt.Fprintf(&b, "项目目标：%s\n", project.Goal)
	}
	if strings.TrimSpace(project.Instructions) != "" {
		fmt.Fprintf(&b, "项目约定：\n%s\n", clip(project.Instructions, 3000))
	}
	if project.ID == domain.StudioProjectID {
		if portfolio := r.buildStudioPortfolioSummary(ctx); portfolio != "" {
			fmt.Fprintf(&b, "\n全工作室现有项目总览：\n%s\n", portfolio)
		}
		b.WriteString("\n你是工作室总控工作会话，负责跨项目代码模板克隆、新项目初始化、跨项目基建或整理全局公共记忆。若要将新建/克隆的目录注册进 AGU，可调用 agu_create_project。\n")
	} else {
		if ovName, ovBody := readProjectOverview(3200, dir, project.Root); ovBody != "" {
			fmt.Fprintf(&b, "\n项目静态地图（%s）：\n%s\n", ovName, ovBody)
		}
	}
	if ledger != "" {
		fmt.Fprintf(&b, "\n%s\n", ledger)
	}
	if memIdx, err := r.store.MemoryIndex(ctx, project.ID, 0); err == nil && memIdx != "" {
		fmt.Fprintf(&b, "\n%s\n", memIdx)
	}
	if pinnedMem, err := r.store.PinnedMemoryBlock(ctx, project.ID, 6000); err == nil && pinnedMem != "" {
		fmt.Fprintf(&b, "\n%s\n", pinnedMem)
	}
	if project.ID != domain.StudioProjectID && project.InheritGlobalMemory {
		if gIdx, gStats, err := r.store.GlobalMemoryIndex(ctx, 4096); err == nil && gStats.TotalCount > 0 && gIdx != "" {
			fmt.Fprintf(&b, "\n%s\n", gIdx)
		}
		if gPinned, err := r.store.GlobalPinnedMemoryBlock(ctx, 2400); err == nil && gPinned != "" {
			fmt.Fprintf(&b, "\n%s\n", gPinned)
		}
	}
	if mcpRoleForThread(project.ID, t) != "autopilot-review" {
		b.WriteString("\n（任务计划直接用原生 update_steps，工作台会自动同步。）\n")
	}
	switch t.Mode {
	case domain.ModeVerify:
		b.WriteString("\n【只读验收硬性限制】严格只读验收：不得修改源码，跑通构建与测试并给出明确的通过/失败结论。\n")
	case domain.ModeReadOnly:
		if isAutopilotReviewTitle(t.Title) {
			b.WriteString("\n【独立体验官只读限制】严格只读：不得修改业务源码，请以真实玩家视角看画面/试玩体验，用简洁大白话输出体验感受反馈。\n")
		} else {
			b.WriteString("\n【只读模式硬性限制】严格只读：不得修改源码，分析后给出结论或通过 agu_publish_artifact 发布方案。\n")
		}
	}
	if !isAutopilotThreadTitle(t.Title) && t.Mode != domain.ModeVerify {
		b.WriteString("\n" + resolvePrompt(r.Config().Prompts.SessionWork, DefaultSessionWorkRules) + "\n")
	}
	return strings.TrimSpace(b.String())
}

func (r *Runtime) buildSessionPrompt(ctx context.Context, t domain.Thread, project domain.Project, dir string, resumed bool, flags ...bool) string {
	wasInterrupted := len(flags) > 0 && flags[0]
	wasRecovered := len(flags) > 1 && flags[1]
	return r.buildSessionPromptWithMode(ctx, t, project, dir, resumed, false, wasInterrupted, wasRecovered)
}

func (r *Runtime) buildSessionPromptWithMode(ctx context.Context, t domain.Thread, project domain.Project, dir string, resumed, sysInjected, wasInterrupted, wasRecovered bool) string {
	var b strings.Builder
	ledger := r.buildWorkspaceLedger(ctx, project, t.ID)
	if resumed {
		if wasRecovered && !wasInterrupted {
			if ledger != "" {
				b.WriteString(ledger + "\n\n")
			}
			b.WriteString("[系统提示] 工作台服务刚才进行了平滑重启，导致上一轮连接短暂断开；你之前的全部历史上下文与工作区改动均已保留。请直接从刚才中断的位置继续往下推进并收尾，不要重复做已完成的工作。\n")
			return b.String()
		}
		msgs, _ := r.store.ListMessages(ctx, t.ID, 6)
		var latest []string
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Role != "user" {
				if len(latest) > 0 {
					break
				}
				continue
			}
			if body := strings.TrimSpace(msgs[i].Body); body != "" {
				latest = append([]string{body}, latest...)
				if wasInterrupted {
					break
				}
			}
		}
		latestText := strings.Join(latest, "\n")
		// Preserve native ACP slash commands (e.g. /goal, /boost, /teamwork, /compact) at byte 0
		// so agy ACP recognizes and expands them on resumed turns too.
		if cmd, _, isSlash := extractLeadingSlashCommand(latestText); isSlash {
			if cmd == "compact" {
				return latestText
			}
			b.WriteString(latestText)
			if wasInterrupted {
				b.WriteString("\n\n（注：用户刚才中途打断了上一轮并发来本条新指令，请停止旧方向，直接按本条指令推进。）")
			}
			if ledger != "" {
				b.WriteString("\n\n" + ledger)
			}
			return b.String()
		}
		if ledger != "" {
			b.WriteString(ledger + "\n\n")
		}
		if wasInterrupted {
			b.WriteString("用户中途打断了上一轮并发来新指令，请立即停止旧方向，直接按下方内容处理：\n\n")
		} else {
			b.WriteString("用户发来了新指令，请基于当前上下文继续：\n\n")
		}
		b.WriteString(latestText)
		return b.String()
	}

	if !sysInjected {
		b.WriteString(r.buildSessionSystemContext(ctx, t, project, dir))
		b.WriteString("\n")
	}

	msgs, _ := r.store.ListMessages(ctx, t.ID, 24)
	lastUserEnd := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			lastUserEnd = i
			break
		}
	}
	if lastUserEnd < 0 {
		return b.String()
	}
	lastUserStart := lastUserEnd
	if !wasInterrupted {
		for lastUserStart > 0 && msgs[lastUserStart-1].Role == "user" {
			lastUserStart--
		}
	}
	type histItem struct {
		role string
		body string
	}
	var earlier []histItem
	lastAssistIdx := -1
	for i := 0; i < lastUserStart; i++ {
		body := strings.TrimSpace(msgs[i].Body)
		if body == "" {
			continue
		}
		if msgs[i].Role == "user" {
			earlier = append(earlier, histItem{role: "user", body: body})
		} else if msgs[i].Role == "assistant" && (msgs[i].Kind == "report" || msgs[i].Kind == "chat") {
			earlier = append(earlier, histItem{role: "assistant", body: body})
			lastAssistIdx = len(earlier) - 1
		}
	}
	if len(earlier) > 8 {
		shift := len(earlier) - 8
		earlier = earlier[shift:]
		lastAssistIdx -= shift
	}

	var latestParts []string
	for i := lastUserStart; i <= lastUserEnd; i++ {
		if body := strings.TrimSpace(msgs[i].Body); body != "" {
			latestParts = append(latestParts, body)
		}
	}
	latestText := strings.Join(latestParts, "\n")

	// When system context was injected cleanly via ACP _meta.antigravity.systemPrompt.append,
	// keep the user prompt clean — and strictly keep leading slash commands (/goal, /boost,
	// /teamwork, /plan, /compact, etc.) at byte 0 so agy ACP activates them natively.
	if sysInjected {
		if cmd, _, isSlash := extractLeadingSlashCommand(latestText); isSlash {
			if cmd == "compact" {
				return latestText
			}
			b.WriteString(latestText)
			if len(earlier) > 0 {
				b.WriteString("\n\n=== 早期对话脉络（已完成或已打断，供承接上下文，切勿重复做旧任务）===\n")
				for idx, item := range earlier {
					if item.role == "user" {
						b.WriteString("- 早期用户：" + clip(item.body, 600) + "\n")
					} else if idx == lastAssistIdx {
						b.WriteString("- 最近一次交付结论：" + clip(item.body, 1500) + "\n")
					} else {
						b.WriteString("- 早期助手进展：" + clip(item.body, 500) + "\n")
					}
				}
			}
			if wasInterrupted {
				b.WriteString("\n\n（注：用户刚才中途打断了上一轮执行，请直接按本条新指令调整方向。）")
			} else if wasRecovered {
				b.WriteString("\n\n（注：工作台服务刚才进行了平滑重启，请先核查工作区已有改动后直接续做收尾，不要重复已完成步骤。）")
			}
			return strings.TrimSpace(b.String())
		}
		if len(earlier) == 0 && !wasInterrupted && !wasRecovered {
			return latestText
		}
	}

	if len(earlier) > 0 {
		b.WriteString("\n=== 早期对话脉络（已完成或已打断，供承接上下文，切勿重复做旧任务）===\n")
		for idx, item := range earlier {
			if item.role == "user" {
				b.WriteString("- 早期用户：" + clip(item.body, 600) + "\n")
			} else if idx == lastAssistIdx {
				b.WriteString("- 最近一次交付结论：" + clip(item.body, 1500) + "\n")
			} else {
				b.WriteString("- 早期助手进展：" + clip(item.body, 500) + "\n")
			}
		}
		if wasInterrupted {
			b.WriteString("\n=== 本轮最新指令（用户刚才中途打断了上一轮执行，请直接按此新指令调整方向）===\n")
		} else if wasRecovered {
			b.WriteString("\n=== 本轮待续接任务（工作台服务刚才进行了平滑重启，请先核查工作区已有改动后直接续做收尾，不要重复已完成步骤）===\n")
		} else {
			b.WriteString("\n=== 本轮最新指令（请直接聚焦完成此项）===\n")
		}
	} else if wasInterrupted {
		b.WriteString("\n=== 本轮最新指令（用户刚才中途打断了上一轮执行，请直接按此新指令调整方向）===\n")
	} else if wasRecovered {
		b.WriteString("\n=== 本轮待续接任务（工作台服务刚才进行了平滑重启，请先核查工作区已有改动后直接续做收尾，不要重复已完成步骤）===\n")
	} else {
		b.WriteString("\n用户任务：\n")
	}
	if latestText != "" {
		b.WriteString(latestText + "\n")
	}
	return strings.TrimSpace(b.String())
}

// runMockACPTurn simulates a rich, transparent ACP session end-to-end when running
// with `agu serve --mock` so UI, SSE, activities, todos, decisions, permissions,
// and artifacts can be exercised and verified without API spend.
func (r *Runtime) runMockACPTurn(ctx context.Context, t domain.Thread, turn domain.Turn, project domain.Project, dir string, run *activeSessionRun) (string, int, int, error) {
	if strings.TrimSpace(t.CLISessionID) == "" {
		sid := "mock_acp_" + turn.ID
		_ = r.store.SetCLISessionID(ctx, t.ID, sid)
		run.setSessionID(sid)
	} else {
		run.setSessionID(t.CLISessionID)
	}
	lastUser := ""
	if msgs, _ := r.store.ListMessages(ctx, t.ID, 10); len(msgs) > 0 {
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Role == "user" {
				lastUser = msgs[i].Body
				break
			}
		}
	}
	slowMode := strings.Contains(strings.ToLower(lastUser), "slow") || strings.Contains(lastUser, "长任务")
	sleep := func(d time.Duration) error {
		if slowMode {
			d = d * 6
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
			return nil
		}
	}

	// Emit plan / todos
	todos := []storage.TodoItem{
		{Text: "扫描项目结构与相关文件", Status: "in_progress"},
		{Text: "设计并实现核心改动", Status: "pending"},
		{Text: "运行测试与成果验证", Status: "pending"},
	}
	if t.Mode == domain.ModeVerify {
		todos = []storage.TodoItem{
			{Text: "检查工作区改动与受影响模块", Status: "in_progress"},
			{Text: "执行全量构建与单元测试", Status: "pending"},
			{Text: "汇总验收证据与结论", Status: "pending"},
		}
	}
	if _, err := r.store.ReplaceTodosDetailed(ctx, t.ID, todos); err == nil {
		r.publishEphemeral(t.ProjectID, t.ID, turn.ID, "todos.updated", todos)
	}

	// Stream thought
	r.publishEphemeral(t.ProjectID, t.ID, turn.ID, "turn.delta", map[string]string{
		"kind": "thought", "text": "先读取项目文档与核心入口文件，确认现有结构后再推进…",
	})
	if err := sleep(180 * time.Millisecond); err != nil {
		return "", 0, 0, err
	}

	// Activity 1: read file
	_, ev, _ := r.store.UpsertActivity(ctx, storage.ActivityInput{
		ProjectID: t.ProjectID, ThreadID: t.ID, TurnID: turn.ID,
		ExternalID: "mock_tc_1_" + turn.ID, Kind: "read", Title: "读取 README.md 与项目结构",
		Status: "running", InputSummary: "README.md", Locations: []string{"README.md"},
	})
	r.publishEvent(ev)
	if err := sleep(240 * time.Millisecond); err != nil {
		return "", 0, 0, err
	}
	_, ev, _ = r.store.UpsertActivity(ctx, storage.ActivityInput{
		ProjectID: t.ProjectID, ThreadID: t.ID, TurnID: turn.ID,
		ExternalID: "mock_tc_1_" + turn.ID, Kind: "read", Title: "读取 README.md 与项目结构",
		Status: "done", OutputSummary: "已识别 Go 单节点服务与 Vite React 工作台结构", Locations: []string{"README.md"},
	})
	r.publishEvent(ev)

	todos[0].Status = "completed"
	todos[1].Status = "in_progress"
	_, _ = r.store.ReplaceTodosDetailed(ctx, t.ID, todos)
	r.publishEphemeral(t.ProjectID, t.ID, turn.ID, "todos.updated", todos)

	// Optional interactive Decision demo if user prompt asks for choice/scheme
	if !isAutopilotThreadTitle(t.Title) && (strings.Contains(lastUser, "选择") || strings.Contains(lastUser, "分叉")) && turn.Seq == 1 {
		dec, err := r.store.CreateDecision(ctx, t.ProjectID, t.ID, "界面视觉方案你想优先走哪种风格？", []domain.DecisionOption{
			{ID: "obsidian", Label: "深空黑曜石（推荐）", Detail: "低噪深色层叠表面 + 柔和微光分隔线"},
			{ID: "paper", Label: "极简暖白编辑风", Detail: "高可读浅色纸面质感，适合长时间文档阅读"},
		})
		if err == nil {
			msg, _ := r.store.AddMessage(ctx, storage.MessageInput{
				ProjectID: t.ProjectID, ThreadID: t.ID, Role: "assistant", Kind: "decision",
				Body: dec.Question, Refs: mustJSONStr([]string{dec.ID}),
			})
			r.publishMessage(ctx, msg)
			r.emit(ctx, t.ProjectID, t.ID, turn.ID, "decision.requested", dec)
		}
		return "遇到关键方向分叉，请在下方决定卡中选择，选完我会立刻继续。", 320, 80, nil
	}

	// Optional interactive Permission demo if prompt mentions push/deploy
	if !isAutopilotThreadTitle(t.Title) && (strings.Contains(strings.ToLower(lastUser), "push") || strings.Contains(lastUser, "发布")) {
		resp := r.handleACPPermission(ctx, t, dir, run, acp.PermissionRequest{
			ToolCallID: "mock_perm_" + turn.ID,
			Title:      "执行外部发布命令",
			Kind:       "command",
			Detail:     "git push origin feat/agu-v2",
			Options: []acp.PermissionOption{
				{OptionID: "allow_once", Name: "允许本次执行", Kind: "allow_once"},
				{OptionID: "reject_once", Name: "拒绝并跳过", Kind: "reject_once"},
			},
		})
		if resp.Cancelled || resp.OptionID == "reject_once" {
			return "已按你的决定跳过外部发布操作，本地改动保留完整。", 340, 70, nil
		}
	}

	// Activity 2: edit / verify
	if t.Mode == domain.ModeWork {
		_, ev, _ = r.store.UpsertActivity(ctx, storage.ActivityInput{
			ProjectID: t.ProjectID, ThreadID: t.ID, TurnID: turn.ID,
			ExternalID: "mock_tc_2_" + turn.ID, Kind: "edit", Title: "更新工作台布局与状态流",
			Status: "running", InputSummary: "apps/web/src/App.tsx", Locations: []string{"apps/web/src/App.tsx"},
		})
		r.publishEvent(ev)
		if err := sleep(260 * time.Millisecond); err != nil {
			return "", 0, 0, err
		}
		_, ev, _ = r.store.UpsertActivity(ctx, storage.ActivityInput{
			ProjectID: t.ProjectID, ThreadID: t.ID, TurnID: turn.ID,
			ExternalID: "mock_tc_2_" + turn.ID, Kind: "edit", Title: "更新工作台布局与状态流",
			Status: "done", OutputSummary: "完成组件更新与样式优化", Locations: []string{"apps/web/src/App.tsx"},
		})
		r.publishEvent(ev)
	}

	todos[1].Status = "completed"
	todos[2].Status = "in_progress"
	_, _ = r.store.ReplaceTodosDetailed(ctx, t.ID, todos)
	r.publishEphemeral(t.ProjectID, t.ID, turn.ID, "todos.updated", todos)

	// Activity 3: run test
	_, ev, _ = r.store.UpsertActivity(ctx, storage.ActivityInput{
		ProjectID: t.ProjectID, ThreadID: t.ID, TurnID: turn.ID,
		ExternalID: "mock_tc_3_" + turn.ID, Kind: "command", Title: "运行 go test ./...",
		Status: "running", InputSummary: "go test ./...",
	})
	r.publishEvent(ev)
	if err := sleep(220 * time.Millisecond); err != nil {
		return "", 0, 0, err
	}
	_, ev, _ = r.store.UpsertActivity(ctx, storage.ActivityInput{
		ProjectID: t.ProjectID, ThreadID: t.ID, TurnID: turn.ID,
		ExternalID: "mock_tc_3_" + turn.ID, Kind: "command", Title: "运行 go test ./...",
		Status: "done", OutputSummary: "PASS (所有单元测试通过)",
	})
	r.publishEvent(ev)

	// Publish a sample markdown artifact on first turn
	if turn.Seq == 1 {
		_, _ = r.PublishArtifact(ctx, t.ID, "markdown", "任务交付摘要.md",
			fmt.Sprintf("# %s\n\n- **执行模式**：%s / %s\n- **验证结果**：`go test ./...` 全部通过\n- **说明**：当前为本地 Mock ACP 演示会话，已完整演练实时活动流、待办同步与成果预览。\n", t.Title, t.Mode, t.ExecMode))
		_, _ = r.store.WriteMemory(ctx, t.ProjectID, "notes/v2-demo.md", "v2 工作台基线",
			"验证新版 Gemini 工作台流程时", "采用轻两层架构：Gemini SDK 协调器 + Gemini CLI (ACP) 工作会话。", mustJSONStr([]string{t.ID}), "session", false, "ai")
	}

	report := fmt.Sprintf("### 执行完成\n\n已针对「**%s**」完成本轮推进：\n\n- 读取项目上下文并按计划拆分 3 个步骤执行\n- 已运行 `go test ./...` 验证通过\n- 交付文档已发布至右侧 **成果** 面板，可直接预览", t.Title)
	if isAutopilotReviewTitle(t.Title) {
		report = "实机试玩感受：核心交互已经跑通，但画面层次还偏素，角色与建筑细节不够贴合参考图风格；建议下一轮放开思路把视觉质感与即时操作爽感拉满。"
	} else if t.Mode == domain.ModeVerify {
		report = fmt.Sprintf("### 独立验收通过\n\n- 只读检查工作目录 `%s`，未修改任何源码\n- `go test ./...` 与前端构建均通过\n- 未发现回归或越界改动，可以放心合并。", dir)
	}
	for _, chunk := range splitRunes(report, 18) {
		r.publishEphemeral(t.ProjectID, t.ID, turn.ID, "turn.delta", map[string]string{
			"kind": "text", "text": chunk,
		})
		if err := sleep(25 * time.Millisecond); err != nil {
			return "", 0, 0, err
		}
	}
	return report, 480, 140, nil
}

func splitRunes(s string, n int) []string {
	r := []rune(s)
	var out []string
	for i := 0; i < len(r); i += n {
		end := i + n
		if end > len(r) {
			end = len(r)
		}
		out = append(out, string(r[i:end]))
	}
	return out
}

func guessImageMime(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	default:
		return "image/png"
	}
}

func (r *Runtime) publishEvent(ev domain.Event) {
	if ev.Seq == 0 {
		return
	}
	r.hub.Publish(bus.FromEvent(ev))
}

func (r *Runtime) publishEphemeral(projectID, threadID, turnID, typ string, payload any) {
	raw, _ := json.Marshal(payload)
	r.hub.Publish(bus.Envelope{
		ProjectID: projectID,
		ThreadID:  threadID,
		TurnID:    turnID,
		Type:      typ,
		Payload:   raw,
		At:        time.Now().UTC(),
		Ephemeral: true,
	})
}

func (r *Runtime) publishMessage(ctx context.Context, msg domain.Message) {
	if msg.ID == "" {
		return
	}
	ev, err := r.store.AppendEvent(ctx, msg.ProjectID, msg.ThreadID, "", "message.added", msg)
	if err != nil {
		log.Printf("append message event: %v", err)
		return
	}
	r.hub.Publish(bus.FromEvent(ev))
}

func relativizeLocations(dir, projectRoot string, locs []string) []string {
	if len(locs) == 0 {
		return nil
	}
	roots := make([]string, 0, 2)
	for _, r := range []string{dir, projectRoot} {
		if strings.TrimSpace(r) == "" {
			continue
		}
		if abs, err := filepath.Abs(r); err == nil {
			roots = append(roots, abs)
		}
	}
	out := make([]string, 0, len(locs))
	for _, raw := range locs {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if len(p) >= 3 && p[0] == '/' && ((p[1] >= 'a' && p[1] <= 'z') || (p[1] >= 'A' && p[1] <= 'Z')) && p[2] == ':' {
			p = p[1:]
		}
		norm := filepath.Clean(filepath.FromSlash(p))
		if filepath.IsAbs(norm) {
			matched := false
			for _, absRoot := range roots {
				if rel, err := filepath.Rel(absRoot, norm); err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					out = append(out, filepath.ToSlash(rel))
					matched = true
					break
				}
			}
			if !matched {
				out = append(out, filepath.ToSlash(norm))
			}
		} else {
			out = append(out, filepath.ToSlash(norm))
		}
	}
	return out
}

func shouldPromoteReadOnlyToWork(userMsg string) bool {
	s := strings.ToLower(strings.TrimSpace(userMsg))
	for _, kw := range []string{
		"开始执行", "开始做", "动手", "开始写", "写代码", "落地", "实现", "实施", "初始化",
		"创建项目", "脚手架", "修改", "修复", "改一下", "帮我改", "执行阶段", "开干", "做吧",
		"implement", "start coding", "write code", "apply", "execute", "scaffold", "git init",
	} {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

func prettifyActivityTitle(kind, title, dir, projectRoot string, locs []string) string {
	t := strings.TrimSpace(title)
	if kind == "read" && len(locs) > 0 && strings.HasPrefix(t, "File ") {
		return "读取 " + locs[0]
	}
	if strings.HasPrefix(t, "Run mcp_agu_") {
		return "调用 MCP · " + strings.TrimPrefix(t, "Run mcp_agu_")
	}
	if strings.HasPrefix(t, "File ") {
		rest := strings.TrimSpace(strings.TrimPrefix(t, "File "))
		rels := relativizeLocations(dir, projectRoot, []string{rest})
		if len(rels) > 0 {
			return "文件 " + rels[0]
		}
	}
	return t
}

func (r *Runtime) threadArtifactSnapshot(ctx context.Context, projectID, threadID string) map[string]int {
	snap := map[string]int{}
	arts, err := r.store.ListArtifacts(ctx, projectID)
	if err != nil {
		return snap
	}
	for _, a := range arts {
		if a.ThreadID == threadID {
			snap[a.ID] = a.CurrentVersion
		}
	}
	return snap
}

func (r *Runtime) artifactsChangedSince(ctx context.Context, projectID, threadID string, before map[string]int) []string {
	arts, err := r.store.ListArtifacts(ctx, projectID)
	if err != nil {
		return nil
	}
	var changed []string
	for _, a := range arts {
		if a.ThreadID != threadID {
			continue
		}
		if prev, ok := before[a.ID]; !ok || a.CurrentVersion > prev {
			changed = append(changed, a.ID)
		}
	}
	return changed
}
