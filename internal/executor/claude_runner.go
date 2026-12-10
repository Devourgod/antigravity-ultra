package executor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"agu/internal/acp"
	"agu/internal/providers"
)

var makeClaudeCommand = func(bin string, args []string) *exec.Cmd {
	return exec.Command(bin, args...)
}

const maxClaudeSystemPromptArgBytes = 20000

func runClaudeTurn(ctx context.Context, req TurnRequest, cb Callbacks) (TurnResult, error) {
	bin, err := ResolveClaudeBinary(req.Binary)
	if err != nil {
		return TurnResult{}, err
	}

	images, fileLines := prepareAttachments(req.Attachments)
	promptText := appendAttachmentNotes(req.PromptText, len(images), fileLines)

	args := []string{
		"-p",
		"--output-format", "stream-json",
		"--verbose",
		"--include-partial-messages",
	}

	useStreamJSONInput := len(images) > 0
	if useStreamJSONInput {
		args = append(args, "--input-format", "stream-json")
	}

	resuming := strings.TrimSpace(req.CLISessionID) != ""
	if resuming {
		args = append(args, "--resume", strings.TrimSpace(req.CLISessionID))
	}

	if model, effort := splitClaudeModelEffort(req.Model); model != "" || effort != "" {
		if model != "" {
			args = append(args, "--model", model)
		}
		if effort != "" {
			args = append(args, "--effort", effort)
		}
	}

	if !resuming {
		if sysPrompt := strings.TrimSpace(req.SystemPrompt); sysPrompt != "" {
			if len(sysPrompt) <= maxClaudeSystemPromptArgBytes {
				args = append(args, "--append-system-prompt", sysPrompt)
			} else {
				// Defensive guard against Windows 32KB CreateProcess command-line limits
				// when a project has very large system context/pinned memories.
				promptText = "=== 系统上下文 ===\n" + sysPrompt + "\n\n=== 当前任务 ===\n" + promptText
			}
		}
	}

	permMode := claudePermissionMode(req.Mode, req.PermissionPolicy)
	args = append(args, "--permission-mode", permMode)

	if mcps := BuildMCPServerSpec(req); len(mcps) > 0 {
		mcpPath, err := writeClaudeMCPConfig(mcps)
		if err != nil {
			return TurnResult{}, fmt.Errorf("写入 Claude MCP 配置失败: %w", err)
		}
		defer os.Remove(mcpPath)
		// Intentionally omit --strict-mcp-config so user's own MCP servers stay active.
		args = append(args, "--mcp-config", mcpPath)
	}

	if len(req.ExtraArgs) > 0 {
		args = append(args, req.ExtraArgs...)
	}

	stdinPayload, err := buildClaudeStdinPayload(promptText, images, useStreamJSONInput)
	if err != nil {
		return TurnResult{}, fmt.Errorf("构建 Claude 输入失败: %w", err)
	}

	cmd := makeClaudeCommand(bin, args)
	if strings.TrimSpace(req.WorkDir) != "" {
		cmd.Dir = req.WorkDir
	}
	cmd.Env = buildClaudeRunnerEnv(req.ClaudeConfigDir, req.AuthMode, req.APIKey)
	applyLowPriority(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return TurnResult{}, fmt.Errorf("创建 Claude stdin 管道失败: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return TurnResult{}, fmt.Errorf("创建 Claude stdout 管道失败: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return TurnResult{}, fmt.Errorf("创建 Claude stderr 管道失败: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return TurnResult{}, fmt.Errorf("启动 Claude Code CLI 失败: %w", err)
	}

	pg := attachProcessGroup(cmd)
	defer pg.Release()

	done := make(chan struct{})
	defer close(done)

	var killOnce sync.Once
	go func() {
		select {
		case <-ctx.Done():
			killOnce.Do(func() {
				pg.Kill()
			})
		case <-done:
		}
	}()

	// Write prompt over stdin in a goroutine so large prompts never hit Windows
	// command-line length limits and never deadlock against stdout/stderr pipe buffers.
	go func() {
		_, _ = stdin.Write(stdinPayload)
		_ = stdin.Close()
	}()

	var stderrMu sync.Mutex
	var stderrTail []string
	var stderrWG sync.WaitGroup
	stderrWG.Add(1)
	go func() {
		defer stderrWG.Done()
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 16*1024), 1024*1024)
		for sc.Scan() {
			line := sc.Text()
			if strings.TrimSpace(line) == "" {
				continue
			}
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
	}()

	parser := newClaudeStreamParser(req.CLISessionID, cb)

	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		parser.HandleLine(line)
	}
	scanErr := sc.Err()
	if scanErr != nil {
		killOnce.Do(func() {
			pg.Kill()
		})
	}
	stderrWG.Wait()
	waitErr := cmd.Wait()

	res := parser.Result()

	if ctx.Err() != nil {
		if res.StopReason == "" {
			res.StopReason = "cancelled"
		}
		return res, ctx.Err()
	}
	if scanErr != nil {
		return res, fmt.Errorf("读取 Claude Code 输出流失败: %w", scanErr)
	}
	if parser.isError {
		msg := strings.TrimSpace(parser.errorMessage)
		if msg == "" {
			stderrMu.Lock()
			msg = strings.Join(stderrTail, "\n")
			stderrMu.Unlock()
		}
		if msg == "" {
			msg = "未知错误"
		}
		return res, fmt.Errorf("Claude Code 执行失败: %s", clipRunes(msg, 400))
	}
	if waitErr != nil {
		stderrMu.Lock()
		tailCopy := strings.TrimSpace(strings.Join(stderrTail, "\n"))
		stderrMu.Unlock()
		if tailCopy != "" {
			return res, fmt.Errorf("Claude Code 执行中断: %w (stderr: %s)", waitErr, clipRunes(tailCopy, 300))
		}
		return res, fmt.Errorf("Claude Code 执行中断: %w", waitErr)
	}
	return res, nil
}

func claudePermissionMode(mode, policy string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "readonly", "verify":
		return "plan"
	}
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case "yolo":
		return "bypassPermissions"
	case "ask":
		return "default"
	case "smart", "auto", "":
		return "acceptEdits"
	default:
		return "acceptEdits"
	}
}

func cleanClaudeModel(model string) string {
	m := strings.TrimSpace(model)
	if m == "" {
		return ""
	}
	low := strings.ToLower(m)
	if strings.HasPrefix(low, "gemini-") || strings.HasPrefix(low, "agy-") || strings.HasPrefix(low, "mock-") ||
		low == "agy-default" || low == "gemini-cli" || low == "mock-acp" {
		return ""
	}
	return m
}

func splitClaudeModelEffort(raw string) (string, string) {
	cleaned := cleanClaudeModel(raw)
	if cleaned == "" {
		return "", ""
	}
	return providers.SplitClaudeModelEffort(cleaned)
}

func buildClaudeRunnerEnv(configDir, authMode, apiKey string) []string {
	dir := strings.TrimSpace(configDir)
	key := strings.TrimSpace(apiKey)
	base := os.Environ()
	out := make([]string, 0, len(base)+2)
	for _, kv := range base {
		upper := strings.ToUpper(kv)
		if strings.HasPrefix(upper, "CLAUDECODE=") {
			continue
		}
		if dir != "" && strings.HasPrefix(upper, "CLAUDE_CONFIG_DIR=") {
			continue
		}
		if authMode == "apikey" && key != "" && strings.HasPrefix(upper, "ANTHROPIC_API_KEY=") {
			continue
		}
		out = append(out, kv)
	}
	if dir != "" {
		out = append(out, "CLAUDE_CONFIG_DIR="+dir)
	}
	if authMode == "apikey" && key != "" {
		out = append(out, "ANTHROPIC_API_KEY="+key)
	}
	return out
}

func writeClaudeMCPConfig(specs []acp.MCPServerSpec) (string, error) {
	type mcpEntry struct {
		Command string            `json:"command"`
		Args    []string          `json:"args,omitempty"`
		Env     map[string]string `json:"env,omitempty"`
	}
	payload := struct {
		MCPServers map[string]mcpEntry `json:"mcpServers"`
	}{
		MCPServers: make(map[string]mcpEntry, len(specs)),
	}
	for _, s := range specs {
		name := strings.TrimSpace(s.Name)
		if name == "" {
			name = "agu"
		}
		envMap := make(map[string]string, len(s.Env))
		for _, kv := range s.Env {
			if strings.TrimSpace(kv.Name) != "" {
				envMap[kv.Name] = kv.Value
			}
		}
		payload.MCPServers[name] = mcpEntry{
			Command: s.Command,
			Args:    s.Args,
			Env:     envMap,
		}
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp("", "agu-claude-mcp-*.json")
	if err != nil {
		return "", err
	}
	path := f.Name()
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

func buildClaudeStdinPayload(promptText string, images []resolvedImage, streamJSON bool) ([]byte, error) {
	if !streamJSON {
		return []byte(promptText), nil
	}
	content := make([]map[string]any, 0, 1+len(images))
	if promptText != "" {
		content = append(content, map[string]any{
			"type": "text",
			"text": promptText,
		})
	}
	for _, img := range images {
		content = append(content, map[string]any{
			"type": "image",
			"source": map[string]any{
				"type":       "base64",
				"media_type": img.MimeType,
				"data":       img.DataBase64,
			},
		})
	}
	msg := map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": content,
		},
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// claudeStreamParser decodes Claude Code CLI `--output-format stream-json --verbose --include-partial-messages`
// NDJSON lines into AGU Callbacks without duplicating streamed text across partial stream_events,
// assistant snapshots, and the final result envelope.
type claudeStreamParser struct {
	cb Callbacks

	sessionID         string
	reportedSessionID string

	curStreamMsgID          string
	curStreamEmittedText    bool
	curStreamEmittedThought bool

	streamedTextMsgIDs     map[string]bool
	streamedThoughtMsgIDs  map[string]bool
	assistantFallbackMsgID map[string]bool

	seenToolIDs map[string]bool
	todoToolIDs map[string]bool
	toolsByID   map[string]acp.ToolUpdate

	anyTextEmitted bool
	textBuf        strings.Builder
	resultText     string
	usageIn        int
	usageOut       int
	stopReason     string
	isError        bool
	errorMessage   string
}

func newClaudeStreamParser(initialSessionID string, cb Callbacks) *claudeStreamParser {
	return &claudeStreamParser{
		cb:                     cb,
		sessionID:              strings.TrimSpace(initialSessionID),
		streamedTextMsgIDs:     map[string]bool{},
		streamedThoughtMsgIDs:  map[string]bool{},
		assistantFallbackMsgID: map[string]bool{},
		seenToolIDs:            map[string]bool{},
		todoToolIDs:            map[string]bool{},
		toolsByID:              map[string]acp.ToolUpdate{},
	}
}

func (p *claudeStreamParser) reportSessionID(sid string) {
	sid = strings.TrimSpace(sid)
	if sid == "" {
		return
	}
	p.sessionID = sid
	if sid != p.reportedSessionID {
		p.reportedSessionID = sid
		if p.cb.OnSessionID != nil {
			p.cb.OnSessionID(sid)
		}
	}
}

func (p *claudeStreamParser) emitText(delta string) {
	if delta == "" {
		return
	}
	p.anyTextEmitted = true
	p.textBuf.WriteString(delta)
	if p.cb.OnTextDelta != nil {
		p.cb.OnTextDelta(delta)
	}
}

func (p *claudeStreamParser) HandleLine(line []byte) {
	var env struct {
		Type            string          `json:"type"`
		Subtype         string          `json:"subtype"`
		SessionID       string          `json:"session_id"`
		ParentToolUseID string          `json:"parent_tool_use_id"`
		Event           json.RawMessage `json:"event"`
		Message         json.RawMessage `json:"message"`
		IsError         bool            `json:"is_error"`
		Result          string          `json:"result"`
		Errors          []string        `json:"errors"`
		Usage           *claudeUsage    `json:"usage"`
	}
	if err := json.Unmarshal(line, &env); err != nil {
		return
	}
	if env.SessionID != "" {
		p.reportSessionID(env.SessionID)
	}

	switch env.Type {
	case "system":
		// session_id already reported above on init or other system events.
	case "stream_event":
		if env.ParentToolUseID != "" {
			return
		}
		p.handleStreamEvent(env.Event)
	case "assistant":
		if env.ParentToolUseID != "" {
			return
		}
		p.handleAssistantMessage(env.Message)
	case "user":
		if env.ParentToolUseID != "" {
			return
		}
		p.handleUserMessage(env.Message)
	case "result":
		p.handleResult(env.Subtype, env.IsError, env.Result, env.Errors, env.Usage)
	}
}

type claudeUsage struct {
	InputTokens              int `json:"input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	OutputTokens             int `json:"output_tokens"`
}

func (u *claudeUsage) totalInput() int {
	if u == nil {
		return 0
	}
	return u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens
}

func (p *claudeStreamParser) handleStreamEvent(raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var ev struct {
		Type    string `json:"type"`
		Message *struct {
			ID    string       `json:"id"`
			Usage *claudeUsage `json:"usage"`
		} `json:"message"`
		ContentBlock *struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Thinking string `json:"thinking"`
		} `json:"content_block"`
		Delta *struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Thinking string `json:"thinking"`
		} `json:"delta"`
		Usage *claudeUsage `json:"usage"`
	}
	if err := json.Unmarshal(raw, &ev); err != nil {
		return
	}
	switch ev.Type {
	case "message_start":
		p.curStreamEmittedText = false
		p.curStreamEmittedThought = false
		p.curStreamMsgID = ""
		if ev.Message != nil {
			p.curStreamMsgID = strings.TrimSpace(ev.Message.ID)
		}
	case "content_block_start":
		if ev.ContentBlock != nil {
			switch ev.ContentBlock.Type {
			case "text":
				if ev.ContentBlock.Text != "" {
					p.curStreamEmittedText = true
					if p.curStreamMsgID != "" {
						p.streamedTextMsgIDs[p.curStreamMsgID] = true
					}
					p.emitText(ev.ContentBlock.Text)
				}
			case "thinking":
				if ev.ContentBlock.Thinking != "" {
					p.curStreamEmittedThought = true
					if p.curStreamMsgID != "" {
						p.streamedThoughtMsgIDs[p.curStreamMsgID] = true
					}
					if p.cb.OnThoughtDelta != nil {
						p.cb.OnThoughtDelta(ev.ContentBlock.Thinking)
					}
				}
			}
		}
	case "content_block_delta":
		if ev.Delta == nil {
			return
		}
		switch ev.Delta.Type {
		case "text_delta":
			if ev.Delta.Text != "" {
				p.curStreamEmittedText = true
				if p.curStreamMsgID != "" {
					p.streamedTextMsgIDs[p.curStreamMsgID] = true
				}
				p.emitText(ev.Delta.Text)
			}
		case "thinking_delta":
			if ev.Delta.Thinking != "" {
				p.curStreamEmittedThought = true
				if p.curStreamMsgID != "" {
					p.streamedThoughtMsgIDs[p.curStreamMsgID] = true
				}
				if p.cb.OnThoughtDelta != nil {
					p.cb.OnThoughtDelta(ev.Delta.Thinking)
				}
			}
		}
	case "message_stop":
		p.curStreamEmittedText = false
		p.curStreamEmittedThought = false
		p.curStreamMsgID = ""
	}
}

func (p *claudeStreamParser) handleAssistantMessage(raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var msg struct {
		ID      string `json:"id"`
		Content []struct {
			Type     string          `json:"type"`
			ID       string          `json:"id"`
			Name     string          `json:"name"`
			Text     string          `json:"text"`
			Thinking string          `json:"thinking"`
			Input    json.RawMessage `json:"input"`
		} `json:"content"`
		Usage *claudeUsage `json:"usage"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return
	}
	msgID := strings.TrimSpace(msg.ID)
	textAlreadyStreamed := (msgID != "" && p.streamedTextMsgIDs[msgID]) || p.curStreamEmittedText
	thoughtAlreadyStreamed := (msgID != "" && p.streamedThoughtMsgIDs[msgID]) || p.curStreamEmittedThought
	fallbackAlreadyDone := msgID != "" && p.assistantFallbackMsgID[msgID]

	for _, blk := range msg.Content {
		switch blk.Type {
		case "thinking":
			if !thoughtAlreadyStreamed && !fallbackAlreadyDone && blk.Thinking != "" && p.cb.OnThoughtDelta != nil {
				p.cb.OnThoughtDelta(blk.Thinking)
			}
		case "text":
			if !textAlreadyStreamed && !fallbackAlreadyDone && blk.Text != "" {
				p.emitText(blk.Text)
				if msgID != "" {
					p.assistantFallbackMsgID[msgID] = true
				}
			}
		case "tool_use":
			p.handleToolUse(blk.ID, blk.Name, blk.Input)
		}
	}

	// Reset un-keyed partial tracking once the corresponding assistant message is processed
	// so any later assistant message without partial stream_events can still emit fallback text.
	p.curStreamEmittedText = false
	p.curStreamEmittedThought = false
}

func (p *claudeStreamParser) handleToolUse(id, name string, input json.RawMessage) {
	id = strings.TrimSpace(id)
	name = strings.TrimSpace(name)
	if id != "" {
		if p.seenToolIDs[id] {
			return
		}
		p.seenToolIDs[id] = true
	}

	if strings.EqualFold(name, "TodoWrite") {
		if id != "" {
			p.todoToolIDs[id] = true
		}
		if entries := parseClaudeTodoWrite(input); len(entries) > 0 && p.cb.OnPlan != nil {
			p.cb.OnPlan(entries)
		}
		return
	}

	u := buildClaudeToolUpdate(id, name, input)
	if id != "" {
		p.toolsByID[id] = u
	}
	if (strings.EqualFold(name, "Agent") || strings.EqualFold(name, "Task")) && p.cb.OnFocus != nil {
		if desc := lookupJSONField(input, "description", "prompt"); desc != "" {
			p.cb.OnFocus("启动子代理：" + clipRunes(desc, 52))
		}
	}
	if p.cb.OnToolUpdate != nil {
		p.cb.OnToolUpdate(u)
	}
}

func (p *claudeStreamParser) handleUserMessage(raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var msg struct {
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil || len(msg.Content) == 0 {
		return
	}
	// user.content may be a plain string or an array of content blocks containing tool_result.
	trimmed := bytes.TrimSpace(msg.Content)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return
	}
	var blocks []struct {
		Type      string          `json:"type"`
		ToolUseID string          `json:"tool_use_id"`
		Content   json.RawMessage `json:"content"`
		IsError   bool            `json:"is_error"`
	}
	if err := json.Unmarshal(trimmed, &blocks); err != nil {
		return
	}
	for _, blk := range blocks {
		if blk.Type != "tool_result" {
			continue
		}
		tid := strings.TrimSpace(blk.ToolUseID)
		if tid != "" && p.todoToolIDs[tid] {
			continue
		}
		u, ok := p.toolsByID[tid]
		if !ok {
			u = acp.ToolUpdate{
				ToolCallID: tid,
				Title:      "tool_result",
				Kind:       "other",
			}
		}
		if blk.IsError {
			u.Status = "error"
		} else {
			u.Status = "done"
		}
		u.OutputSummary = clipRunes(extractClaudeToolResultText(blk.Content), 1600)
		if p.cb.OnToolUpdate != nil {
			p.cb.OnToolUpdate(u)
		}
	}
}

func (p *claudeStreamParser) handleResult(subtype string, isError bool, resultText string, errs []string, usage *claudeUsage) {
	if usage != nil {
		p.usageIn = usage.totalInput()
		p.usageOut = usage.OutputTokens
	}
	if strings.TrimSpace(subtype) != "" {
		p.stopReason = strings.TrimSpace(subtype)
	} else if p.stopReason == "" {
		p.stopReason = "end_turn"
	}
	if isError {
		p.isError = true
		msg := strings.TrimSpace(resultText)
		if msg == "" && len(errs) > 0 {
			msg = strings.Join(errs, "; ")
		}
		if msg == "" {
			msg = subtype
		}
		p.errorMessage = msg
		return
	}
	p.resultText = resultText
	if !p.anyTextEmitted && resultText != "" {
		p.emitText(resultText)
	}
}

func (p *claudeStreamParser) Result() TurnResult {
	finalText := p.resultText
	if strings.TrimSpace(finalText) == "" {
		finalText = p.textBuf.String()
	}
	return TurnResult{
		FinalText:    finalText,
		CLISessionID: p.sessionID,
		UsageIn:      p.usageIn,
		UsageOut:     p.usageOut,
		StopReason:   p.stopReason,
	}
}

func parseClaudeTodoWrite(raw json.RawMessage) []acp.PlanEntry {
	if len(raw) == 0 {
		return nil
	}
	var in struct {
		Todos []struct {
			Content  string `json:"content"`
			Title    string `json:"title"`
			Status   string `json:"status"`
			Priority string `json:"priority"`
		} `json:"todos"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || len(in.Todos) == 0 {
		return nil
	}
	entries := make([]acp.PlanEntry, 0, len(in.Todos))
	for _, t := range in.Todos {
		txt := strings.TrimSpace(t.Content)
		if txt == "" {
			txt = strings.TrimSpace(t.Title)
		}
		if txt == "" {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(t.Status))
		switch status {
		case "completed", "done", "skipped":
			status = "completed"
		case "in_progress", "active", "running":
			status = "in_progress"
		default:
			status = "pending"
		}
		entries = append(entries, acp.PlanEntry{
			Content:  txt,
			Status:   status,
			Priority: strings.TrimSpace(t.Priority),
		})
	}
	return entries
}

func buildClaudeToolUpdate(id, name string, input json.RawMessage) acp.ToolUpdate {
	low := strings.ToLower(name)
	u := acp.ToolUpdate{
		ToolCallID: id,
		Title:      name,
		Kind:       "other",
		Status:     "running",
	}

	filePath := lookupJSONField(input, "file_path", "path", "notebook_path")
	if filePath != "" {
		u.Locations = []string{filePath}
	}

	switch {
	case strings.HasPrefix(low, "mcp__") || strings.Contains(low, "agu_"):
		u.Kind = "mcp"
		u.Title = cleanMCPToolTitle(name)
		u.InputSummary = summarizeToolInput(input, 400)
	case low == "read" || low == "notebookread" || low == "ls" || low == "view":
		u.Kind = "read"
		if filePath != "" {
			u.Title = "读取 " + filepath.Base(filePath)
		} else {
			u.InputSummary = summarizeToolInput(input, 400)
		}
	case low == "edit" || low == "multiedit" || low == "write" || low == "notebookedit":
		u.Kind = "edit"
		if filePath != "" {
			u.Title = name + " " + filepath.Base(filePath)
		} else {
			u.InputSummary = summarizeToolInput(input, 400)
		}
	case low == "bash" || low == "powershell" || low == "shell" || low == "bashoutput" || low == "killshell":
		u.Kind = "command"
		cmdStr := lookupJSONField(input, "command", "cmd")
		desc := lookupJSONField(input, "description")
		if desc != "" {
			u.Title = clipRunes(desc, 96)
		} else if cmdStr != "" {
			u.Title = name + ": " + clipRunes(cmdStr, 72)
		}
		if cmdStr != "" {
			u.InputSummary = clipRunes(cmdStr, 400)
		} else {
			u.InputSummary = summarizeToolInput(input, 400)
		}
	case low == "grep" || low == "glob" || low == "websearch" || low == "webfetch" || low == "toolsearch":
		u.Kind = "search"
		if q := lookupJSONField(input, "pattern", "query", "url"); q != "" {
			u.Title = name + ": " + clipRunes(q, 72)
			u.InputSummary = clipRunes(q, 400)
		} else {
			u.InputSummary = summarizeToolInput(input, 400)
		}
	default:
		u.InputSummary = summarizeToolInput(input, 400)
	}
	return u
}

func cleanMCPToolTitle(name string) string {
	s := strings.TrimSpace(name)
	if strings.HasPrefix(s, "mcp__") {
		parts := strings.SplitN(s[5:], "__", 2)
		if len(parts) == 2 && parts[1] != "" {
			return parts[0] + ":" + parts[1]
		}
	}
	return s
}

func extractClaudeToolResultText(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return strings.TrimSpace(s)
		}
	}
	if trimmed[0] == '[' {
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(trimmed, &parts) == nil {
			var lines []string
			for _, part := range parts {
				if strings.TrimSpace(part.Text) != "" {
					lines = append(lines, part.Text)
				}
			}
			return strings.TrimSpace(strings.Join(lines, "\n"))
		}
	}
	return strings.TrimSpace(string(trimmed))
}

func lookupJSONField(raw json.RawMessage, keys ...string) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || len(m) == 0 {
		return ""
	}
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					return trimmed
				}
			}
		}
	}
	return ""
}

func summarizeToolInput(raw json.RawMessage, maxRunes int) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" || s == "{}" {
		return ""
	}
	if v := lookupJSONField(raw, "command", "cmd", "file_path", "path", "pattern", "query", "url", "description"); v != "" {
		return clipRunes(v, maxRunes)
	}
	return clipRunes(s, maxRunes)
}
