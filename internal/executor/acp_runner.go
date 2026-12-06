package executor

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agu/internal/acp"
	"agu/internal/providers"
)

var (
	startACPProcess        = acp.Start
	acpTransientRetryDelay = 2 * time.Second
	acpCancelGraceWindow   = 1500 * time.Millisecond
)

func runACPTurn(ctx context.Context, req TurnRequest, cb Callbacks) (TurnResult, error) {
	engine := NormalizeEngine(req.Engine)
	desiredModel := strings.TrimSpace(req.Model)
	if desiredModel == "agy-default" || desiredModel == "gemini-cli" || desiredModel == "mock-acp" {
		desiredModel = ""
	}

	var bin string
	var args []string
	var env []string

	if engine == EngineAgy {
		var err error
		bin, err = providers.ResolveAgyBinary(req.Binary)
		if err != nil {
			return TurnResult{}, err
		}
		args = []string{"acp", "--stdio"}
		if req.Sandbox {
			args = append(args, "--sandbox")
		}
		if len(req.ExtraArgs) > 0 {
			args = append(args, req.ExtraArgs...)
		}
		env = os.Environ()
	} else {
		var prefix []string
		var err error
		bin, prefix, _, err = providers.ResolveCLIBinary(req.Binary)
		if err != nil {
			return TurnResult{}, err
		}
		args = append([]string{}, prefix...)
		args = append(args, "--acp", "--skip-trust")
		if req.Mode == "readonly" || req.Mode == "verify" {
			args = append(args, "--approval-mode", "plan")
		}
		if desiredModel != "" {
			args = append(args, "-m", desiredModel)
		}
		if req.Sandbox {
			args = append(args, "--sandbox")
		}
		if len(req.ExtraArgs) > 0 {
			args = append(args, req.ExtraArgs...)
		}
		env = providers.BuildCLIEnv(req.AuthMode, req.APIKey)
	}

	var textMu sync.Mutex
	var prevText strings.Builder
	var curSegText strings.Builder
	var seenToolMu sync.Mutex
	seenTools := map[string]bool{}

	flushCurrentSegment := func() {
		textMu.Lock()
		if curSegText.Len() > 0 {
			s := curSegText.String()
			curSegText.Reset()
			if !isTransientUpstreamErrorText(s) {
				prevText.WriteString(s)
			}
		}
		textMu.Unlock()
	}

	var stderrMu sync.Mutex
	var stderrTail []string
	var activeTurn atomic.Bool

	handler := acp.Handler{
		OnTextDelta: func(delta string) {
			if !activeTurn.Load() {
				return
			}
			textMu.Lock()
			curSegText.WriteString(delta)
			textMu.Unlock()
			if cb.OnTextDelta != nil {
				cb.OnTextDelta(delta)
			}
		},
		OnThoughtDelta: func(delta string) {
			if !activeTurn.Load() {
				return
			}
			flushCurrentSegment()
			if cb.OnThoughtDelta != nil {
				cb.OnThoughtDelta(delta)
			}
		},
		OnToolUpdate: func(u acp.ToolUpdate) {
			if !activeTurn.Load() {
				return
			}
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
				flushCurrentSegment()
			}
			if cb.OnToolUpdate != nil {
				cb.OnToolUpdate(u)
			}
		},
		OnPlan: func(entries []acp.PlanEntry) {
			if !activeTurn.Load() {
				return
			}
			if cb.OnPlan != nil {
				cb.OnPlan(entries)
			}
		},
		OnFocus: func(text string) {
			if !activeTurn.Load() {
				return
			}
			if cb.OnFocus != nil {
				cb.OnFocus(text)
			}
		},
		OnPermission: func(_ context.Context, permReq acp.PermissionRequest) acp.PermissionResponse {
			if cb.OnPermission != nil {
				return cb.OnPermission(ctx, permReq)
			}
			if len(permReq.Options) > 0 {
				return acp.PermissionResponse{OptionID: permReq.Options[0].OptionID}
			}
			return acp.PermissionResponse{Cancelled: true}
		},
		OnStderr: func(line string) {
			if strings.TrimSpace(line) != "" {
				stderrMu.Lock()
				stderrTail = append(stderrTail, line)
				if len(stderrTail) > 12 {
					stderrTail = stderrTail[len(stderrTail)-12:]
				}
				stderrMu.Unlock()
				if cb.OnStderr != nil {
					cb.OnStderr(line)
				}
			}
		},
	}

	// Keep the subprocess bound to a separate procCtx so ctx.Done() can send a graceful
	// ACP session/cancel before forcefully terminating the process tree.
	procCtx, procCancel := context.WithCancel(context.Background())
	defer procCancel()

	client, err := startACPProcess(procCtx, bin, args, req.WorkDir, env, handler)
	if err != nil {
		engineName := "Gemini CLI (ACP)"
		if engine == EngineAgy {
			engineName = "Antigravity CLI (agy acp)"
		}
		return TurnResult{}, fmt.Errorf("启动 %s 失败: %w", engineName, err)
	}
	defer client.Close()

	var sidMu sync.Mutex
	var currentSessionID string
	setSessionID := func(id string) {
		sidMu.Lock()
		currentSessionID = id
		sidMu.Unlock()
	}
	getSessionID := func() string {
		sidMu.Lock()
		defer sidMu.Unlock()
		return currentSessionID
	}

	turnDone := make(chan struct{})
	defer close(turnDone)

	promptCtx, promptCancel := context.WithCancel(context.Background())
	defer promptCancel()

	go func() {
		select {
		case <-ctx.Done():
			if sid := getSessionID(); sid != "" {
				_ = client.Cancel(sid)
			}
			select {
			case <-turnDone:
				return
			case <-time.After(acpCancelGraceWindow):
			}
			promptCancel()
			procCancel()
		case <-turnDone:
		}
	}()

	if err := client.Initialize(ctx); err != nil {
		if ctx.Err() != nil {
			return TurnResult{}, ctx.Err()
		}
		stderrMu.Lock()
		tailCopy := strings.Join(stderrTail, "\n")
		stderrMu.Unlock()
		return TurnResult{}, fmt.Errorf("ACP 握手失败: %w (stderr: %s)", err, clipRunes(tailCopy, 300))
	}

	mcps := BuildMCPServerSpec(req)
	sessionID := strings.TrimSpace(req.CLISessionID)
	loaded := false
	if sessionID != "" && client.SupportsLoadSession() {
		if err := client.LoadSession(ctx, sessionID, req.WorkDir, mcps); err == nil {
			loaded = true
		}
	}
	sysInjected := false
	if !loaded {
		sysCtx := ""
		if client.SupportsSystemPromptAppend() {
			sysCtx = strings.TrimSpace(req.SystemPrompt)
			sysInjected = sysCtx != ""
		}
		sessionID, err = client.NewSessionWithSystemPrompt(ctx, req.WorkDir, mcps, sysCtx)
		if err != nil {
			if ctx.Err() != nil {
				return TurnResult{}, ctx.Err()
			}
			return TurnResult{}, fmt.Errorf("创建 ACP 会话失败: %w", err)
		}
	}
	setSessionID(sessionID)
	if cb.OnSessionID != nil && sessionID != "" {
		cb.OnSessionID(sessionID)
	}

	// Apply ACP session mode & model for Antigravity ACP (best-effort if supported).
	if engine == EngineAgy {
		if desiredModel != "" {
			if err := client.SetModel(ctx, sessionID, desiredModel); err != nil {
				log.Printf("acp set_model %s: %v", desiredModel, err)
			}
		}
		acpMode := "default"
		if req.Mode == "readonly" || req.Mode == "verify" {
			acpMode = "plan"
		} else if req.PermissionPolicy == "auto" || req.PermissionPolicy == "yolo" {
			acpMode = "accept-edits"
		}
		if err := client.SetMode(ctx, sessionID, acpMode); err != nil {
			log.Printf("acp set_mode %s: %v", acpMode, err)
		}
	}

	promptText := req.PromptText
	if !loaded && !sysInjected {
		if sysCtx := strings.TrimSpace(req.SystemPrompt); sysCtx != "" && !strings.HasPrefix(strings.TrimSpace(promptText), sysCtx) {
			if strings.TrimSpace(promptText) != "" {
				promptText = sysCtx + "\n\n" + promptText
			} else {
				promptText = sysCtx
			}
		}
	}

	images, fileLines := prepareAttachments(req.Attachments)
	promptText = appendAttachmentNotes(promptText, len(images), fileLines)

	blocks := make([]acp.ContentBlock, 0, 1+len(images))
	blocks = append(blocks, acp.ContentBlock{Type: "text", Text: promptText})
	for _, img := range images {
		blocks = append(blocks, acp.ContentBlock{
			Type:     "image",
			Data:     img.DataBase64,
			MimeType: img.MimeType,
		})
	}

	snapshotCurText := func() string {
		textMu.Lock()
		defer textMu.Unlock()
		return curSegText.String()
	}
	snapshotFinalText := func() string {
		textMu.Lock()
		defer textMu.Unlock()
		return prevText.String() + curSegText.String()
	}
	resetCurrentText := func() {
		textMu.Lock()
		curSegText.Reset()
		textMu.Unlock()
	}

	activeTurn.Store(true)
	res, err := client.Prompt(promptCtx, sessionID, blocks)
	totalIn, totalOut := res.PromptTokens, res.CompletionTokens
	stopReason := res.StopReason

	if err != nil {
		if ctx.Err() != nil {
			return TurnResult{
				FinalText:    snapshotFinalText(),
				CLISessionID: sessionID,
				UsageIn:      totalIn,
				UsageOut:     totalOut,
				StopReason:   "cancelled",
			}, ctx.Err()
		}
		return TurnResult{
			FinalText:    snapshotFinalText(),
			CLISessionID: sessionID,
			UsageIn:      totalIn,
			UsageOut:     totalOut,
			StopReason:   stopReason,
		}, fmt.Errorf("ACP 执行中断: %w", err)
	}
	if strings.EqualFold(res.StopReason, "cancelled") {
		errOut := context.Canceled
		if ctx.Err() != nil {
			errOut = ctx.Err()
		}
		return TurnResult{
			FinalText:    snapshotFinalText(),
			CLISessionID: sessionID,
			UsageIn:      totalIn,
			UsageOut:     totalOut,
			StopReason:   res.StopReason,
		}, errOut
	}

	// Auto-retry once if agy surfaced a bare transient upstream API error (e.g. 404 NOT_FOUND
	// from expired upstream context cache or 503/504/500 blip) instead of a real assistant reply.
	if errBanner := strings.TrimSpace(snapshotCurText()); isTransientUpstreamErrorText(errBanner) {
		log.Printf("acp transient upstream error on thread %s (%q); auto-retrying once", req.ThreadID, clipRunes(errBanner, 120))
		if cb.OnThoughtDelta != nil {
			cb.OnThoughtDelta("\n上游接口偶发瞬断，正在自动重试续跑…\n")
		}
		select {
		case <-ctx.Done():
			return TurnResult{
				FinalText:    snapshotFinalText(),
				CLISessionID: sessionID,
				UsageIn:      totalIn,
				UsageOut:     totalOut,
				StopReason:   "cancelled",
			}, ctx.Err()
		case <-time.After(acpTransientRetryDelay):
		}
		resetCurrentText()
		if cb.OnTextReset != nil {
			cb.OnTextReset()
		}
		retryBlocks := []acp.ContentBlock{{
			Type: "text",
			Text: "刚才上游模型接口偶发瞬断，请基于当前已完成的步骤直接继续完成本轮任务。",
		}}
		res2, err2 := client.Prompt(promptCtx, sessionID, retryBlocks)
		totalIn += res2.PromptTokens
		totalOut += res2.CompletionTokens
		if res2.StopReason != "" {
			stopReason = res2.StopReason
		}
		if err2 != nil {
			if ctx.Err() != nil {
				return TurnResult{
					FinalText:    snapshotFinalText(),
					CLISessionID: sessionID,
					UsageIn:      totalIn,
					UsageOut:     totalOut,
					StopReason:   "cancelled",
				}, ctx.Err()
			}
			return TurnResult{
				FinalText:    snapshotFinalText(),
				CLISessionID: sessionID,
				UsageIn:      totalIn,
				UsageOut:     totalOut,
				StopReason:   stopReason,
			}, fmt.Errorf("ACP 重试中断: %w", err2)
		}
		if strings.EqualFold(res2.StopReason, "cancelled") {
			errOut := context.Canceled
			if ctx.Err() != nil {
				errOut = ctx.Err()
			}
			return TurnResult{
				FinalText:    snapshotFinalText(),
				CLISessionID: sessionID,
				UsageIn:      totalIn,
				UsageOut:     totalOut,
				StopReason:   res2.StopReason,
			}, errOut
		}
		if errBanner2 := strings.TrimSpace(snapshotCurText()); isTransientUpstreamErrorText(errBanner2) {
			return TurnResult{
				CLISessionID: sessionID,
				UsageIn:      totalIn,
				UsageOut:     totalOut,
				StopReason:   stopReason,
			}, fmt.Errorf("上游模型接口连续瞬断（%s），请稍后点重试或回复「继续」", clipRunes(errBanner2, 140))
		}
	}

	return TurnResult{
		FinalText:    snapshotFinalText(),
		CLISessionID: sessionID,
		UsageIn:      totalIn,
		UsageOut:     totalOut,
		StopReason:   stopReason,
	}, nil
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
