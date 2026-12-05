package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// MCPServerSpec describes a stdio MCP server passed to the ACP agent in session/new.
type MCPServerSpec struct {
	Name    string      `json:"name"`
	Command string      `json:"command"`
	Args    []string    `json:"args"`
	Env     []MCPEnvVar `json:"env"`
}

type MCPEnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type ContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

type PlanEntry struct {
	Content  string `json:"content"`
	Status   string `json:"status"` // pending | in_progress | completed
	Priority string `json:"priority,omitempty"`
}

type ToolUpdate struct {
	ToolCallID    string
	Title         string
	Kind          string // read | edit | command | search | mcp | thought | other
	Status        string // running | done | error
	InputSummary  string
	OutputSummary string
	Locations     []string
}

type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"` // allow_once | allow_always | reject_once | reject_always
}

type PermissionRequest struct {
	SessionID  string
	ToolCallID string
	Title      string
	Kind       string
	Detail     string
	Locations  []string
	Options    []PermissionOption
}

type PermissionResponse struct {
	OptionID  string
	Cancelled bool
}

type Handler struct {
	OnTextDelta    func(text string)
	OnThoughtDelta func(text string)
	OnToolUpdate   func(u ToolUpdate)
	OnPlan         func(entries []PlanEntry)
	OnFocus        func(text string)
	OnPermission   func(ctx context.Context, req PermissionRequest) PermissionResponse
	OnStderr       func(line string)
}

type Client struct {
	cmd      *exec.Cmd
	procGrp  *processGroup
	stdin    io.WriteCloser
	stdout   io.ReadCloser
	writeMu  sync.Mutex
	stderrWG sync.WaitGroup

	handler Handler
	nextID  atomic.Int64

	pendingMu sync.Mutex
	pending   map[string]chan rpcMessage
	closed    bool

	internalTools map[string]string // toolCallId -> "update_steps" | "update_focus" | "focus_emitted"

	done chan struct{}
	err  error

	supportsLoad               bool
	supportsSystemPromptAppend bool
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string {
	return fmt.Sprintf("acp error %d: %s", e.Code, e.Message)
}

// Start launches an ACP subprocess (e.g. `gemini --acp`) over stdio.
func Start(ctx context.Context, bin string, args []string, cwd string, env []string, h Handler) (*Client, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = cwd
	if len(env) > 0 {
		cmd.Env = env
	}
	applyLowPriority(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	pg := attachProcessGroup(cmd)
	c := &Client{
		cmd:     cmd,
		procGrp: pg,
		stdin:   stdin,
		stdout:  stdout,
		handler: h,
		pending: map[string]chan rpcMessage{},
		done:    make(chan struct{}),
	}
	c.stderrWG.Add(1)
	go func() {
		defer c.stderrWG.Done()
		c.readStderr(stderr)
	}()
	go c.readLoop(ctx, stdout)
	return c, nil
}

func (c *Client) readStderr(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 16*1024), 1024*1024)
	for sc.Scan() {
		if c.handler.OnStderr != nil {
			c.handler.OnStderr(sc.Text())
		}
	}
}

func (c *Client) readLoop(ctx context.Context, r io.Reader) {
	defer close(c.done)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var msg rpcMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			continue
		}
		// Response to one of our outgoing requests
		if msg.Method == "" && len(msg.ID) > 0 {
			key := normalizeID(msg.ID)
			c.pendingMu.Lock()
			ch := c.pending[key]
			delete(c.pending, key)
			c.pendingMu.Unlock()
			if ch != nil {
				ch <- msg
			}
			continue
		}
		// Notification or reverse request from agent
		if msg.Method != "" {
			c.handleIncoming(ctx, msg)
		}
	}
	c.err = sc.Err()
	if c.err != nil {
		// Scanner failed (e.g. >16MB single line); terminate process tree before Wait() to avoid deadlock.
		c.killTree()
	}
	// Go's StderrPipe contract requires finishing stderr reads before calling cmd.Wait().
	c.stderrWG.Wait()
	waitErr := c.cmd.Wait()
	if c.procGrp != nil {
		c.procGrp.Release()
	}
	if c.err == nil {
		c.err = waitErr
	}
	c.failAllPending()
}

func (c *Client) killTree() {
	if c.procGrp != nil {
		c.procGrp.Kill()
		return
	}
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
}

func (c *Client) failAllPending() {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	c.closed = true
	for k, ch := range c.pending {
		delete(c.pending, k)
		close(ch)
	}
}

func (c *Client) handleIncoming(ctx context.Context, msg rpcMessage) {
	switch msg.Method {
	case "session/update":
		c.handleSessionUpdate(msg.Params)
	case "session/request_permission":
		// Handle asynchronously so stdout scanning never blocks waiting on user input.
		go c.handlePermissionRequest(ctx, msg.ID, msg.Params)
	default:
		if len(msg.ID) > 0 {
			_ = c.sendRaw(rpcMessage{
				JSONRPC: "2.0",
				ID:      msg.ID,
				Error:   &rpcError{Code: -32601, Message: "method not supported: " + msg.Method},
			})
		}
	}
}

func (c *Client) handleSessionUpdate(raw json.RawMessage) {
	var env struct {
		SessionID string          `json:"sessionId"`
		Update    json.RawMessage `json:"update"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || len(env.Update) == 0 {
		return
	}
	var base struct {
		SessionUpdate string `json:"sessionUpdate"`
		Type          string `json:"type"`
	}
	_ = json.Unmarshal(env.Update, &base)
	kind := base.SessionUpdate
	if kind == "" {
		kind = base.Type
	}
	switch kind {
	case "agent_message_chunk":
		var p struct {
			Content ContentBlock `json:"content"`
		}
		if json.Unmarshal(env.Update, &p) == nil && p.Content.Text != "" && c.handler.OnTextDelta != nil {
			c.handler.OnTextDelta(p.Content.Text)
		}
	case "agent_thought_chunk":
		var p struct {
			Content ContentBlock `json:"content"`
		}
		if json.Unmarshal(env.Update, &p) == nil && p.Content.Text != "" && c.handler.OnThoughtDelta != nil {
			c.handler.OnThoughtDelta(p.Content.Text)
		}
	case "tool_call", "tool_call_update":
		if c.handleNativeToolUpdate(env.Update) {
			return
		}
		if c.handler.OnToolUpdate != nil {
			c.handler.OnToolUpdate(parseToolUpdate(env.Update))
		}
	case "plan":
		var p struct {
			Entries []PlanEntry `json:"entries"`
		}
		if json.Unmarshal(env.Update, &p) == nil && c.handler.OnPlan != nil {
			c.handler.OnPlan(p.Entries)
		}
	}
}

// handleNativeToolUpdate bridges Antigravity CLI (`agy acp`) native UI tools
// (such as `update_steps`, `update_focus`, `invoke_subagent`, `run_workflow`,
// and `schedule`) directly into AGU's plan checklist and live focus indicator.
// Returns true when the tool call is purely UI metadata and should not be
// recorded as an activity step.
func (c *Client) handleNativeToolUpdate(raw json.RawMessage) bool {
	var p struct {
		ToolCallID string          `json:"toolCallId"`
		Title      string          `json:"title"`
		Status     string          `json:"status"`
		RawInput   json.RawMessage `json:"rawInput"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return false
	}
	if c.internalTools == nil {
		c.internalTools = map[string]string{}
	}
	name := strings.ToLower(strings.TrimSpace(p.Title))
	name = strings.TrimPrefix(name, "run ")
	name = strings.TrimSpace(name)

	tracked := ""
	if p.ToolCallID != "" {
		tracked = c.internalTools[p.ToolCallID]
	}

	// 1. Native `update_steps` -> AGU plan checklist (OnPlan)
	if name == "update_steps" || tracked == "update_steps" {
		if p.ToolCallID != "" {
			if st := normalizeToolStatus(p.Status); st == "done" || st == "error" {
				delete(c.internalTools, p.ToolCallID)
			} else {
				c.internalTools[p.ToolCallID] = "update_steps"
			}
		}
		if len(p.RawInput) > 0 && string(p.RawInput) != "null" && c.handler.OnPlan != nil {
			var in struct {
				Steps []struct {
					Title   string `json:"title"`
					Content string `json:"content"`
					Status  string `json:"status"`
				} `json:"steps"`
			}
			if json.Unmarshal(p.RawInput, &in) == nil && len(in.Steps) > 0 {
				entries := make([]PlanEntry, 0, len(in.Steps))
				for _, st := range in.Steps {
					txt := strings.TrimSpace(st.Title)
					if txt == "" {
						txt = strings.TrimSpace(st.Content)
					}
					if txt == "" {
						continue
					}
					status := strings.ToLower(strings.TrimSpace(st.Status))
					switch status {
					case "done", "completed", "skipped":
						status = "completed"
					case "in_progress", "active", "running":
						status = "in_progress"
					default:
						status = "pending"
					}
					entries = append(entries, PlanEntry{Content: txt, Status: status})
				}
				if len(entries) > 0 {
					c.handler.OnPlan(entries)
				}
			}
		}
		return true
	}

	// 2. Native `update_focus` -> live focus status line (OnFocus)
	if name == "update_focus" || tracked == "update_focus" {
		if p.ToolCallID != "" {
			if st := normalizeToolStatus(p.Status); st == "done" || st == "error" {
				delete(c.internalTools, p.ToolCallID)
			} else {
				c.internalTools[p.ToolCallID] = "update_focus"
			}
		}
		if len(p.RawInput) > 0 && string(p.RawInput) != "null" && c.handler.OnFocus != nil {
			var in struct {
				Focus string `json:"focus"`
			}
			if json.Unmarshal(p.RawInput, &in) == nil {
				if f := strings.TrimSpace(in.Focus); f != "" {
					c.handler.OnFocus(clipRunes(f, 72))
				}
			}
		}
		return true
	}

	// 3. High-signal background orchestration tools -> lightweight live focus line (still allow OnToolUpdate)
	if c.handler.OnFocus == nil || len(p.RawInput) == 0 || string(p.RawInput) == "null" {
		return false
	}
	if tracked == "focus_emitted" || normalizeToolStatus(p.Status) != "running" {
		return false
	}
	var focusText string
	switch name {
	case "invoke_subagent":
		var in struct {
			Role     string `json:"Role"`
			RoleLow  string `json:"role"`
			TypeName string `json:"TypeName"`
			TypeLow  string `json:"type_name"`
			Prompt   string `json:"Prompt"`
		}
		if json.Unmarshal(p.RawInput, &in) == nil {
			role := strings.TrimSpace(in.Role)
			if role == "" {
				role = strings.TrimSpace(in.RoleLow)
			}
			typ := strings.ToLower(strings.TrimSpace(in.TypeName))
			if typ == "" {
				typ = strings.ToLower(strings.TrimSpace(in.TypeLow))
			}
			if role == "" {
				switch typ {
				case "image-generator":
					role = "图像生成"
				case "browser":
					role = "浏览器核查"
				case "research":
					role = "深度调研"
				default:
					if typ != "" {
						role = typ
					} else {
						role = clipRunes(strings.TrimSpace(in.Prompt), 32)
					}
				}
			}
			if role != "" {
				focusText = "启动子代理：" + clipRunes(role, 52)
			}
		}
	case "run_workflow":
		var in struct {
			Description string `json:"Description"`
			DescLow     string `json:"description"`
		}
		if json.Unmarshal(p.RawInput, &in) == nil {
			desc := strings.TrimSpace(in.Description)
			if desc == "" {
				desc = strings.TrimSpace(in.DescLow)
			}
			if desc != "" {
				focusText = "运行工作流：" + clipRunes(desc, 52)
			}
		}
	case "schedule":
		var in struct {
			Prompt    string `json:"Prompt"`
			PromptLow string `json:"prompt"`
		}
		if json.Unmarshal(p.RawInput, &in) == nil {
			pr := strings.TrimSpace(in.Prompt)
			if pr == "" {
				pr = strings.TrimSpace(in.PromptLow)
			}
			if pr != "" {
				focusText = "等待后台任务：" + clipRunes(pr, 52)
			}
		}
	}
	if focusText != "" {
		if p.ToolCallID != "" {
			c.internalTools[p.ToolCallID] = "focus_emitted"
		}
		c.handler.OnFocus(focusText)
	}
	return false
}

func parseToolUpdate(raw json.RawMessage) ToolUpdate {
	var p struct {
		ToolCallID string          `json:"toolCallId"`
		Title      string          `json:"title"`
		Kind       string          `json:"kind"`
		Status     string          `json:"status"`
		RawInput   json.RawMessage `json:"rawInput"`
		RawOutput  json.RawMessage `json:"rawOutput"`
		Content    []struct {
			Type    string        `json:"type"`
			Text    string        `json:"text"`
			Path    string        `json:"path"`
			Content *ContentBlock `json:"content"`
		} `json:"content"`
		Locations []struct {
			Path string `json:"path"`
		} `json:"locations"`
	}
	_ = json.Unmarshal(raw, &p)
	u := ToolUpdate{
		ToolCallID: p.ToolCallID,
		Title:      cleanToolTitle(strings.TrimSpace(p.Title)),
		Kind:       normalizeToolKind(p.Kind, p.Title),
		Status:     normalizeToolStatus(p.Status),
	}
	for _, loc := range p.Locations {
		if cleaned := normalizeLocationPath(loc.Path); cleaned != "" {
			u.Locations = append(u.Locations, cleaned)
		}
	}
	if len(p.RawInput) > 0 && string(p.RawInput) != "null" {
		if u.Kind == "command" && len([]rune(u.Title)) > 72 {
			if summary := lookupJSONString(p.RawInput, "toolSummary", "tool_summary"); summary != "" {
				u.Title = clipRunes(summary, 96)
			}
		}
		u.InputSummary = summarizeInputJSON(p.RawInput, 400)
		// Avoid duplicating the exact file path when Locations already displays it as a clickable pill.
		if u.Kind == "read" && len(u.Locations) > 0 && sameNormalizedPath(u.InputSummary, u.Locations[0]) {
			u.InputSummary = ""
		}
	}
	if len(p.RawOutput) > 0 && string(p.RawOutput) != "null" {
		u.OutputSummary = summarizeOutputJSON(p.RawOutput, 1600)
	}
	if u.OutputSummary == "" && len(p.Content) > 0 {
		var parts []string
		for _, item := range p.Content {
			switch {
			case item.Text != "":
				parts = append(parts, item.Text)
			case item.Content != nil && item.Content.Text != "":
				parts = append(parts, item.Content.Text)
			case item.Path != "":
				parts = append(parts, normalizeLocationPath(item.Path))
			}
		}
		if len(parts) > 0 {
			u.OutputSummary = clipRunes(cleanCommandOutput(strings.Join(parts, "\n")), 1600)
		}
	}
	return u
}

func normalizeToolKind(kind, title string) string {
	k := strings.ToLower(strings.TrimSpace(kind))
	tl := strings.ToLower(title)
	if strings.Contains(tl, "agu_") || strings.Contains(tl, "mcp") {
		return "mcp"
	}
	switch k {
	case "read":
		return "read"
	case "edit", "delete", "move", "write":
		return "edit"
	case "execute", "command", "shell":
		return "command"
	case "search", "fetch":
		return "search"
	case "think":
		return "thought"
	}
	switch {
	case strings.Contains(tl, "read") || strings.Contains(tl, "查看") || strings.Contains(tl, "读取"):
		return "read"
	case strings.Contains(tl, "edit") || strings.Contains(tl, "write") || strings.Contains(tl, "修改"):
		return "edit"
	case strings.Contains(tl, "run") || strings.Contains(tl, "shell") || strings.Contains(tl, "command") || strings.Contains(tl, "执行"):
		return "command"
	case strings.Contains(tl, "search") || strings.Contains(tl, "grep") || strings.Contains(tl, "find"):
		return "search"
	}
	return "other"
}

func normalizeToolStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed", "done", "success":
		return "done"
	case "failed", "error", "cancelled":
		return "error"
	default:
		return "running"
	}
}

func (c *Client) handlePermissionRequest(ctx context.Context, id json.RawMessage, raw json.RawMessage) {
	var p struct {
		SessionID string `json:"sessionId"`
		ToolCall  struct {
			ToolCallID string          `json:"toolCallId"`
			Title      string          `json:"title"`
			Kind       string          `json:"kind"`
			RawInput   json.RawMessage `json:"rawInput"`
			Locations  []struct {
				Path string `json:"path"`
			} `json:"locations"`
		} `json:"toolCall"`
		Options []PermissionOption `json:"options"`
	}
	_ = json.Unmarshal(raw, &p)
	req := PermissionRequest{
		SessionID:  p.SessionID,
		ToolCallID: p.ToolCall.ToolCallID,
		Title:      strings.TrimSpace(p.ToolCall.Title),
		Kind:       normalizeToolKind(p.ToolCall.Kind, p.ToolCall.Title),
		Detail:     summarizeJSON(p.ToolCall.RawInput, 500),
		Options:    p.Options,
	}
	for _, loc := range p.ToolCall.Locations {
		if loc.Path != "" {
			req.Locations = append(req.Locations, loc.Path)
		}
	}
	if req.Title == "" {
		req.Title = "请求执行敏感操作"
	}

	var resp PermissionResponse
	if c.handler.OnPermission != nil {
		resp = c.handler.OnPermission(ctx, req)
	} else if len(req.Options) > 0 {
		resp = PermissionResponse{OptionID: req.Options[0].OptionID}
	} else {
		resp = PermissionResponse{Cancelled: true}
	}

	outcome := map[string]any{"outcome": "cancelled"}
	if !resp.Cancelled && resp.OptionID != "" {
		outcome = map[string]any{"outcome": "selected", "optionId": resp.OptionID}
	}
	resJSON, _ := json.Marshal(map[string]any{"outcome": outcome})
	_ = c.sendRaw(rpcMessage{
		JSONRPC: "2.0",
		ID:      id,
		Result:  resJSON,
	})
}

func (c *Client) Initialize(ctx context.Context) error {
	params := map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"fs": map[string]any{
				"readTextFile":  false,
				"writeTextFile": false,
			},
		},
		"clientInfo": map[string]any{
			"name":    "agu",
			"version": "2.0.0",
		},
	}
	raw, err := c.call(ctx, "initialize", params)
	if err != nil {
		return err
	}
	var res struct {
		AgentCapabilities struct {
			LoadSession bool `json:"loadSession"`
			Meta        struct {
				Antigravity struct {
					SystemPrompt struct {
						Append bool `json:"append"`
					} `json:"systemPrompt"`
				} `json:"antigravity"`
			} `json:"_meta"`
		} `json:"agentCapabilities"`
	}
	_ = json.Unmarshal(raw, &res)
	c.supportsLoad = res.AgentCapabilities.LoadSession
	c.supportsSystemPromptAppend = res.AgentCapabilities.Meta.Antigravity.SystemPrompt.Append
	return nil
}

func (c *Client) SupportsLoadSession() bool        { return c.supportsLoad }
func (c *Client) SupportsSystemPromptAppend() bool { return c.supportsSystemPromptAppend }

func (c *Client) NewSession(ctx context.Context, cwd string, mcps []MCPServerSpec) (string, error) {
	return c.NewSessionWithSystemPrompt(ctx, cwd, mcps, "")
}

func (c *Client) NewSessionWithSystemPrompt(ctx context.Context, cwd string, mcps []MCPServerSpec, systemPromptAppend string) (string, error) {
	if mcps == nil {
		mcps = []MCPServerSpec{}
	}
	params := map[string]any{
		"cwd":        cwd,
		"mcpServers": mcps,
	}
	if s := strings.TrimSpace(systemPromptAppend); s != "" {
		params["_meta"] = map[string]any{
			"antigravity": map[string]any{
				"systemPrompt": map[string]any{
					"append": s,
				},
			},
		}
	}
	raw, err := c.call(ctx, "session/new", params)
	if err != nil {
		return "", err
	}
	var res struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", err
	}
	if res.SessionID == "" {
		return "", errors.New("acp session/new returned empty sessionId")
	}
	return res.SessionID, nil
}

func (c *Client) LoadSession(ctx context.Context, sessionID, cwd string, mcps []MCPServerSpec) error {
	if mcps == nil {
		mcps = []MCPServerSpec{}
	}
	_, err := c.call(ctx, "session/load", map[string]any{
		"sessionId":  sessionID,
		"cwd":        cwd,
		"mcpServers": mcps,
	})
	return err
}

func (c *Client) SetMode(ctx context.Context, sessionID, modeID string) error {
	if strings.TrimSpace(modeID) == "" {
		return nil
	}
	_, err := c.call(ctx, "session/set_mode", map[string]any{
		"sessionId": sessionID,
		"modeId":    modeID,
	})
	return err
}

func (c *Client) SetModel(ctx context.Context, sessionID, modelID string) error {
	if strings.TrimSpace(modelID) == "" {
		return nil
	}
	_, err := c.call(ctx, "session/set_model", map[string]any{
		"sessionId": sessionID,
		"modelId":   modelID,
	})
	return err
}

type PromptResult struct {
	StopReason       string
	PromptTokens     int
	CompletionTokens int
}

func (c *Client) Prompt(ctx context.Context, sessionID string, blocks []ContentBlock) (PromptResult, error) {
	raw, err := c.call(ctx, "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    blocks,
	})
	if err != nil {
		return PromptResult{}, err
	}
	var res struct {
		StopReason string `json:"stopReason"`
		Usage      *struct {
			InputTokens  int `json:"inputTokens"`
			OutputTokens int `json:"outputTokens"`
		} `json:"usage"`
	}
	_ = json.Unmarshal(raw, &res)
	out := PromptResult{StopReason: res.StopReason}
	if res.Usage != nil {
		out.PromptTokens = res.Usage.InputTokens
		out.CompletionTokens = res.Usage.OutputTokens
	}
	return out, nil
}

func (c *Client) Cancel(sessionID string) error {
	params, _ := json.Marshal(map[string]any{"sessionId": sessionID})
	return c.sendRaw(rpcMessage{
		JSONRPC: "2.0",
		Method:  "session/cancel",
		Params:  params,
	})
}

func (c *Client) Close() error {
	_ = c.stdin.Close()
	c.killTree()
	select {
	case <-c.done:
		return c.err
	case <-time.After(3 * time.Second):
		// Defensive fallback if an orphaned grandchild kept stdout open across OS boundaries.
		if c.stdout != nil {
			_ = c.stdout.Close()
		}
		select {
		case <-c.done:
		case <-time.After(1 * time.Second):
			c.failAllPending()
		}
		return c.err
	}
}

func (c *Client) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	idNum := c.nextID.Add(1)
	idRaw := json.RawMessage(fmt.Sprintf("%d", idNum))
	key := normalizeID(idRaw)
	pRaw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	ch := make(chan rpcMessage, 1)
	c.pendingMu.Lock()
	if c.closed {
		c.pendingMu.Unlock()
		return nil, errors.New("acp 连接已关闭")
	}
	c.pending[key] = ch
	c.pendingMu.Unlock()

	if err := c.sendRaw(rpcMessage{
		JSONRPC: "2.0",
		ID:      idRaw,
		Method:  method,
		Params:  pRaw,
	}); err != nil {
		c.pendingMu.Lock()
		delete(c.pending, key)
		c.pendingMu.Unlock()
		return nil, err
	}

	select {
	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, key)
		c.pendingMu.Unlock()
		return nil, ctx.Err()
	case <-c.done:
		c.pendingMu.Lock()
		delete(c.pending, key)
		c.pendingMu.Unlock()
		if c.err != nil {
			return nil, fmt.Errorf("acp 进程已退出: %w", c.err)
		}
		return nil, errors.New("acp 连接已关闭")
	case msg, ok := <-ch:
		if !ok {
			if c.err != nil {
				return nil, fmt.Errorf("acp 进程已退出: %w", c.err)
			}
			return nil, errors.New("acp 连接已关闭")
		}
		if msg.Error != nil {
			return nil, msg.Error
		}
		return msg.Result, nil
	}
}

func (c *Client) sendRaw(msg rpcMessage) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := c.stdin.Write(append(data, '\n')); err != nil {
		return err
	}
	return nil
}

func normalizeID(raw json.RawMessage) string {
	return strings.TrimSpace(string(raw))
}

func summarizeJSON(raw json.RawMessage, maxRunes int) string {
	return summarizeInputJSON(raw, maxRunes)
}

func summarizeInputJSON(raw json.RawMessage, maxRunes int) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" || s == "{}" {
		return ""
	}
	if v := lookupJSONString(raw,
		"CommandLine", "command", "cmd",
		"Path", "path", "file_path", "filePath",
		"Query", "query", "Pattern", "pattern",
		"url", "URL", "toolSummary", "tool_summary",
	); v != "" {
		return clipRunes(v, maxRunes)
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return clipRunes(str, maxRunes)
	}
	return clipRunes(s, maxRunes)
}

func summarizeOutputJSON(raw json.RawMessage, maxRunes int) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" || s == "{}" {
		return ""
	}
	if v := lookupJSONString(raw, "output", "Output", "text", "Text", "content", "result", "message", "error"); v != "" {
		return clipRunes(cleanCommandOutput(v), maxRunes)
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return clipRunes(cleanCommandOutput(str), maxRunes)
	}
	return clipRunes(s, maxRunes)
}

func lookupJSONString(raw json.RawMessage, keys ...string) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || len(m) == 0 {
		return ""
	}
	lower := make(map[string]any, len(m))
	for k, v := range m {
		lower[strings.ToLower(k)] = v
	}
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if str := strings.TrimSpace(fmt.Sprintf("%v", v)); str != "" && str != "<nil>" {
				return str
			}
		}
		if v, ok := lower[strings.ToLower(k)]; ok {
			if str := strings.TrimSpace(fmt.Sprintf("%v", v)); str != "" && str != "<nil>" {
				return str
			}
		}
	}
	return ""
}

func cleanCommandOutput(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	trimmed := strings.TrimSpace(s)
	if !strings.HasPrefix(trimmed, "Created At:") {
		return trimmed
	}
	var exitNote string
	for _, line := range strings.Split(trimmed, "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, "Command exited with code ") && l != "Command exited with code 0." {
			exitNote = "[" + strings.TrimSuffix(l, ".") + "]\n"
			break
		}
	}
	if idx := strings.Index(trimmed, "Command output:"); idx >= 0 {
		body := strings.TrimSpace(trimmed[idx+len("Command output:"):])
		if body != "" {
			return exitNote + body
		}
	}
	return trimmed
}

func normalizeLocationPath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(p), "file:///") {
		p = p[len("file:///"):]
		if !hasWindowsDrive(p) {
			p = "/" + p
		}
	}
	if len(p) >= 3 && p[0] == '/' && isASCIIAlpha(p[1]) && p[2] == ':' {
		p = p[1:]
	}
	return p
}

func cleanToolTitle(title string) string {
	if strings.HasPrefix(title, "File /") && len(title) >= 8 && isASCIIAlpha(title[6]) && title[7] == ':' {
		return "File " + title[6:]
	}
	return title
}

func sameNormalizedPath(a, b string) bool {
	na := strings.ReplaceAll(normalizeLocationPath(a), "\\", "/")
	nb := strings.ReplaceAll(normalizeLocationPath(b), "\\", "/")
	return na != "" && strings.EqualFold(na, nb)
}

func hasWindowsDrive(p string) bool {
	return len(p) >= 2 && isASCIIAlpha(p[0]) && p[1] == ':'
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func clipRunes(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}
