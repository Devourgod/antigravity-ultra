package executor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"agu/internal/acp"
	"agu/internal/providers"
)

var makeCodexCommand = func(bin string, args []string) *exec.Cmd {
	return exec.Command(bin, args...)
}

func runCodexTurn(ctx context.Context, req TurnRequest, cb Callbacks) (TurnResult, error) {
	bin, err := providers.ResolveCodexBinary(req.Binary)
	if err != nil {
		return TurnResult{}, err
	}

	images, fileLines := prepareAttachments(req.Attachments)
	imagePaths, cleanupImages, err := materializeCodexImages(images)
	if err != nil {
		return TurnResult{}, fmt.Errorf("准备 Codex 图片附件失败: %w", err)
	}
	defer cleanupImages()

	promptText := appendAttachmentNotes(req.PromptText, len(imagePaths), fileLines)
	resuming := strings.TrimSpace(req.CLISessionID) != ""
	if !resuming {
		if sysPrompt := strings.TrimSpace(req.SystemPrompt); sysPrompt != "" {
			promptText = "=== 系统上下文 ===\n" + sysPrompt + "\n\n=== 当前任务 ===\n" + promptText
		}
	}

	args := buildCodexExecArgs(req, imagePaths, resuming)

	cmd := makeCodexCommand(bin, args)
	if strings.TrimSpace(req.WorkDir) != "" {
		cmd.Dir = req.WorkDir
	}
	applyLowPriority(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return TurnResult{}, fmt.Errorf("创建 Codex stdin 管道失败: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return TurnResult{}, fmt.Errorf("创建 Codex stdout 管道失败: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return TurnResult{}, fmt.Errorf("创建 Codex stderr 管道失败: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return TurnResult{}, fmt.Errorf("启动 Codex CLI 失败: %w", err)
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

	go func() {
		_, _ = stdin.Write([]byte(promptText))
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

	parser := newCodexStreamParser(req.CLISessionID, cb)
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
		return res, fmt.Errorf("读取 Codex 输出流失败: %w", scanErr)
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
		return res, fmt.Errorf("Codex 执行失败: %s", clipRunes(msg, 400))
	}
	if waitErr != nil {
		stderrMu.Lock()
		tailCopy := strings.TrimSpace(strings.Join(stderrTail, "\n"))
		stderrMu.Unlock()
		if tailCopy != "" {
			return res, fmt.Errorf("Codex 执行中断: %w (stderr: %s)", waitErr, clipRunes(tailCopy, 300))
		}
		return res, fmt.Errorf("Codex 执行中断: %w", waitErr)
	}
	return res, nil
}

func buildCodexExecArgs(req TurnRequest, imagePaths []string, resuming bool) []string {
	args := []string{"exec"}
	if resuming {
		args = append(args, "resume")
	}
	args = append(args, "--json", "--skip-git-repo-check")

	if !resuming && strings.TrimSpace(req.WorkDir) != "" {
		args = append(args, "-C", req.WorkDir)
	}

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "readonly" || mode == "verify" {
		if resuming {
			args = append(args, "-c", `sandbox_mode="read-only"`)
		} else {
			args = append(args, "-s", "read-only")
		}
	} else if req.Sandbox {
		if resuming {
			args = append(args, "-c", `sandbox_mode="workspace-write"`)
		} else {
			args = append(args, "-s", "workspace-write")
		}
	} else {
		// Headless AGU work sessions run without an interactive approval TTY.
		args = append(args, "--dangerously-bypass-approvals-and-sandbox")
	}

	if model, effort := providers.SplitCodexModelAndEffort(cleanCodexModel(req.Model)); model != "" {
		args = append(args, "-m", model)
		if effort != "" {
			args = append(args, "-c", fmt.Sprintf("model_reasoning_effort=%q", effort))
		}
	}

	for _, spec := range BuildMCPServerSpec(req) {
		args = append(args, "-c", formatCodexMCPConfigArg(spec))
	}

	for _, imgPath := range imagePaths {
		if strings.TrimSpace(imgPath) != "" {
			args = append(args, "-i", imgPath)
		}
	}

	if len(req.ExtraArgs) > 0 {
		args = append(args, req.ExtraArgs...)
	}

	if resuming {
		args = append(args, strings.TrimSpace(req.CLISessionID))
	}
	args = append(args, "-")
	return args
}

func formatCodexMCPConfigArg(spec acp.MCPServerSpec) string {
	name := strings.TrimSpace(spec.Name)
	if name == "" {
		name = "agu"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "mcp_servers.%s={command=%s", name, strconv.Quote(spec.Command))
	if len(spec.Args) > 0 {
		quotedArgs := make([]string, 0, len(spec.Args))
		for _, a := range spec.Args {
			quotedArgs = append(quotedArgs, strconv.Quote(a))
		}
		fmt.Fprintf(&b, ",args=[%s]", strings.Join(quotedArgs, ","))
	}
	if len(spec.Env) > 0 {
		envPairs := make([]string, 0, len(spec.Env))
		for _, kv := range spec.Env {
			k := strings.TrimSpace(kv.Name)
			if k == "" {
				continue
			}
			envPairs = append(envPairs, fmt.Sprintf("%s=%s", k, strconv.Quote(kv.Value)))
		}
		if len(envPairs) > 0 {
			fmt.Fprintf(&b, ",env={%s}", strings.Join(envPairs, ","))
		}
	}
	b.WriteByte('}')
	return b.String()
}

func cleanCodexModel(model string) string {
	m := strings.TrimSpace(model)
	if m == "" {
		return ""
	}
	low := strings.ToLower(m)
	if strings.HasPrefix(low, "gemini-") ||
		strings.HasPrefix(low, "claude-") ||
		strings.HasPrefix(low, "agy-") ||
		strings.HasPrefix(low, "mock-") ||
		low == "sonnet" ||
		low == "opus" ||
		low == "haiku" ||
		low == "agy-default" ||
		low == "claude-default" ||
		low == "codex-default" ||
		low == "gemini-cli" ||
		low == "gemini-cli-default" ||
		low == "mock-acp" {
		return ""
	}
	return m
}

func materializeCodexImages(images []resolvedImage) ([]string, func(), error) {
	if len(images) == 0 {
		return nil, func() {}, nil
	}
	paths := make([]string, 0, len(images))
	cleanup := func() {
		for _, p := range paths {
			_ = os.Remove(p)
		}
	}
	for _, img := range images {
		raw, err := base64.StdEncoding.DecodeString(img.DataBase64)
		if err != nil || len(raw) == 0 {
			continue
		}
		ext := ".png"
		switch strings.ToLower(img.MimeType) {
		case "image/jpeg", "image/jpg":
			ext = ".jpg"
		case "image/webp":
			ext = ".webp"
		case "image/gif":
			ext = ".gif"
		}
		f, err := os.CreateTemp("", "agu-codex-img-*"+ext)
		if err != nil {
			cleanup()
			return nil, func() {}, err
		}
		p := f.Name()
		if _, werr := f.Write(raw); werr != nil {
			_ = f.Close()
			_ = os.Remove(p)
			cleanup()
			return nil, func() {}, werr
		}
		if cerr := f.Close(); cerr != nil {
			_ = os.Remove(p)
			cleanup()
			return nil, func() {}, cerr
		}
		paths = append(paths, p)
	}
	return paths, cleanup, nil
}

type codexStreamParser struct {
	cb           Callbacks
	sessionID    string
	finalText    string
	emittedText  map[string]int
	emittedThink map[string]int
	usageIn      int
	usageOut     int
	stopReason   string
	isError      bool
	errorMessage string
}

func newCodexStreamParser(initialSessionID string, cb Callbacks) *codexStreamParser {
	return &codexStreamParser{
		cb:           cb,
		sessionID:    strings.TrimSpace(initialSessionID),
		emittedText:  make(map[string]int),
		emittedThink: make(map[string]int),
	}
}

func (p *codexStreamParser) HandleLine(line []byte) {
	var ev struct {
		Type     string          `json:"type"`
		ThreadID string          `json:"thread_id"`
		Item     json.RawMessage `json:"item"`
		Usage    *struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(line, &ev) != nil {
		return
	}

	switch ev.Type {
	case "thread.started":
		if tid := strings.TrimSpace(ev.ThreadID); tid != "" && tid != p.sessionID {
			p.sessionID = tid
			if p.cb.OnSessionID != nil {
				p.cb.OnSessionID(tid)
			}
		}
	case "item.started", "item.updated", "item.completed":
		p.handleItem(ev.Type, ev.Item)
	case "turn.completed":
		p.stopReason = "end_turn"
		if ev.Usage != nil {
			p.usageIn = ev.Usage.InputTokens
			p.usageOut = ev.Usage.OutputTokens
		}
	case "turn.failed":
		p.isError = true
		p.stopReason = "error"
		if ev.Error != nil && strings.TrimSpace(ev.Error.Message) != "" {
			p.errorMessage = strings.TrimSpace(ev.Error.Message)
		}
	}
}

func (p *codexStreamParser) handleItem(eventType string, raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var item struct {
		ID               string `json:"id"`
		Type             string `json:"type"`
		Text             string `json:"text"`
		Message          string `json:"message"`
		Command          string `json:"command"`
		AggregatedOutput string `json:"aggregated_output"`
		ExitCode         *int   `json:"exit_code"`
		Status           string `json:"status"`
		Server           string `json:"server"`
		Tool             string `json:"tool"`
		Query            string `json:"query"`
		Changes          []struct {
			Path string `json:"path"`
			Kind string `json:"kind"`
		} `json:"changes"`
		Items []struct {
			Text      string `json:"text"`
			Completed bool   `json:"completed"`
		} `json:"items"`
	}
	if json.Unmarshal(raw, &item) != nil {
		return
	}

	id := strings.TrimSpace(item.ID)
	completed := eventType == "item.completed"

	switch item.Type {
	case "agent_message":
		if item.Text == "" {
			return
		}
		prev := p.emittedText[id]
		if len(item.Text) > prev {
			delta := item.Text[prev:]
			p.emittedText[id] = len(item.Text)
			if p.cb.OnTextDelta != nil {
				p.cb.OnTextDelta(delta)
			}
		}
		if completed {
			p.finalText = item.Text
		}
	case "reasoning":
		if item.Text == "" {
			return
		}
		prev := p.emittedThink[id]
		if len(item.Text) > prev {
			delta := item.Text[prev:]
			p.emittedThink[id] = len(item.Text)
			if p.cb.OnThoughtDelta != nil {
				p.cb.OnThoughtDelta(delta)
			}
		}
	case "command_execution":
		if p.cb.OnToolUpdate == nil {
			return
		}
		status := "running"
		if completed {
			if item.ExitCode != nil && *item.ExitCode != 0 {
				status = "error"
			} else if strings.EqualFold(item.Status, "failed") {
				status = "error"
			} else {
				status = "done"
			}
		}
		title := strings.TrimSpace(item.Command)
		if title == "" {
			title = "运行命令"
		}
		p.cb.OnToolUpdate(acp.ToolUpdate{
			ToolCallID:    id,
			Title:         clipRunes(title, 120),
			Kind:          "command",
			Status:        status,
			InputSummary:  item.Command,
			OutputSummary: item.AggregatedOutput,
		})
	case "file_change":
		if p.cb.OnToolUpdate == nil {
			return
		}
		locs := make([]string, 0, len(item.Changes))
		for _, ch := range item.Changes {
			if strings.TrimSpace(ch.Path) != "" {
				locs = append(locs, ch.Path)
			}
		}
		title := "修改文件"
		if len(locs) == 1 {
			title = "编辑 " + filepath.Base(locs[0])
		} else if len(locs) > 1 {
			title = fmt.Sprintf("修改 %d 个文件", len(locs))
		}
		status := "running"
		if completed {
			if strings.EqualFold(item.Status, "failed") {
				status = "error"
			} else {
				status = "done"
			}
		}
		p.cb.OnToolUpdate(acp.ToolUpdate{
			ToolCallID: id,
			Title:      title,
			Kind:       "edit",
			Status:     status,
			Locations:  locs,
		})
	case "mcp_tool_call":
		if p.cb.OnToolUpdate == nil {
			return
		}
		title := strings.TrimSpace(item.Tool)
		if item.Server != "" && title != "" {
			title = item.Server + "." + title
		}
		if title == "" {
			title = "MCP 调用"
		}
		status := "running"
		if completed {
			if strings.EqualFold(item.Status, "failed") {
				status = "error"
			} else {
				status = "done"
			}
		}
		p.cb.OnToolUpdate(acp.ToolUpdate{
			ToolCallID: id,
			Title:      title,
			Kind:       "mcp",
			Status:     status,
		})
	case "web_search":
		if p.cb.OnToolUpdate == nil {
			return
		}
		status := "running"
		if completed {
			status = "done"
		}
		p.cb.OnToolUpdate(acp.ToolUpdate{
			ToolCallID: id,
			Title:      "搜索 " + clipRunes(item.Query, 80),
			Kind:       "search",
			Status:     status,
		})
	case "todo_list":
		if p.cb.OnPlan == nil || len(item.Items) == 0 {
			return
		}
		entries := make([]acp.PlanEntry, 0, len(item.Items))
		for _, it := range item.Items {
			st := "pending"
			if it.Completed {
				st = "completed"
			}
			entries = append(entries, acp.PlanEntry{
				Content: it.Text,
				Status:  st,
			})
		}
		p.cb.OnPlan(entries)
	case "error":
		if p.cb.OnStderr != nil && strings.TrimSpace(item.Message) != "" {
			p.cb.OnStderr(item.Message)
		}
	}
}

func (p *codexStreamParser) Result() TurnResult {
	return TurnResult{
		FinalText:    strings.TrimSpace(p.finalText),
		CLISessionID: strings.TrimSpace(p.sessionID),
		UsageIn:      p.usageIn,
		UsageOut:     p.usageOut,
		StopReason:   p.stopReason,
	}
}
