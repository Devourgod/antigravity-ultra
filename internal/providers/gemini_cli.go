package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	"agu/internal/acp"
)

// GeminiCLI invokes the locally installed `@google/gemini-cli` in headless JSON
// mode so the Coordinator and Memory Curator consume the user's native Google
// OAuth subscription quota (BYOS, like T3 Code) with zero API key billing.
type GeminiCLI struct {
	binary   string
	authMode string // oauth | apikey
	apiKey   string
	model    string
	seq      int64
}

func NewGeminiCLI(binary, authMode, apiKey, model string) *GeminiCLI {
	if strings.TrimSpace(binary) == "" {
		binary = "gemini"
	}
	if authMode != "apikey" {
		authMode = "oauth"
	}
	return &GeminiCLI{
		binary:   strings.TrimSpace(binary),
		authMode: authMode,
		apiKey:   strings.TrimSpace(apiKey),
		model:    strings.TrimSpace(model),
	}
}

func (g *GeminiCLI) Name() string { return "gemini-cli" }

func (g *GeminiCLI) nextID() string {
	return fmt.Sprintf("call_cli_%d", atomic.AddInt64(&g.seq, 1))
}

// BuildCLIEnv prepares child process environment variables so OAuth mode
// explicitly strips GEMINI_API_KEY / GOOGLE_API_KEY (preventing the CLI from
// bypassing the user's Google account subscription quota).
func BuildCLIEnv(authMode, apiKey string) []string {
	base := os.Environ()
	out := make([]string, 0, len(base)+1)
	for _, kv := range base {
		upper := strings.ToUpper(kv)
		if strings.HasPrefix(upper, "GEMINI_API_KEY=") || strings.HasPrefix(upper, "GOOGLE_API_KEY=") {
			continue
		}
		out = append(out, kv)
	}
	if authMode == "apikey" && strings.TrimSpace(apiKey) != "" {
		out = append(out, "GEMINI_API_KEY="+strings.TrimSpace(apiKey))
	}
	return out
}

// ResolveCLIBinary locates the configured Gemini CLI executable (or npx fallback).
func ResolveCLIBinary(configured string) (bin string, prefixArgs []string, viaNpx bool, err error) {
	if strings.TrimSpace(configured) == "" {
		configured = "gemini"
	}
	if p, e := exec.LookPath(configured); e == nil {
		return p, nil, false, nil
	}
	if p, e := exec.LookPath(configured + ".cmd"); e == nil {
		return p, nil, false, nil
	}
	if npx, e := exec.LookPath("npx"); e == nil {
		return npx, []string{"-y", "@google/gemini-cli"}, true, nil
	}
	if npx, e := exec.LookPath("npx.cmd"); e == nil {
		return npx, []string{"-y", "@google/gemini-cli"}, true, nil
	}
	return "", nil, false, fmt.Errorf("未找到 Gemini CLI（%s）或 npx，请先运行 npm install -g @google/gemini-cli", configured)
}

func (g *GeminiCLI) Stream(ctx context.Context, req Request, onDelta func(Delta)) (Result, error) {
	bin, prefix, _, err := ResolveCLIBinary(g.binary)
	if err != nil {
		return Result{}, err
	}

	runCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	args := append([]string{}, prefix...)
	args = append(args, "--skip-trust", "--approval-mode", "plan", "-o", "json")
	model := strings.TrimSpace(g.model)
	if model != "" {
		args = append(args, "-m", model)
	}
	promptFlag := "请根据标准输入中的完整上下文直接回答，不要调用任何文件系统或终端工具。"
	if len(req.Tools) > 0 {
		promptFlag = "请严格按标准输入中的指令返回一个 JSON 决策对象，不要调用任何本地工具，不要输出多余说明。"
	}
	args = append(args, "-p", promptFlag)

	cmd := exec.CommandContext(runCtx, bin, args...)
	cmd.WaitDelay = 3 * time.Second
	cmd.Env = BuildCLIEnv(g.authMode, g.apiKey)
	cmd.Stdin = strings.NewReader(buildCLICoordinatorInput(req))

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg == "" {
			errMsg = strings.TrimSpace(stdout.String())
		}
		if len([]rune(errMsg)) > 360 {
			errMsg = string([]rune(errMsg)[:360]) + "…"
		}
		return Result{}, fmt.Errorf("调用 Gemini CLI 失败（请确认终端已运行 gemini 完成 Google 账号登录）: %w — %s", err, errMsg)
	}

	respText, usage := parseCLIJSONOutput(stdout.String())
	if len(req.Tools) > 0 {
		if tcs, ok := parseCLIToolCalls(respText, g.nextID); ok {
			return Result{ToolCalls: tcs, Usage: usage}, nil
		}
	}
	if onDelta != nil && respText != "" {
		onDelta(Delta{Text: respText})
	}
	return Result{Text: respText, Usage: usage}, nil
}

func buildCLICoordinatorInput(req Request) string {
	text, _ := buildCLICoordinatorPrompt(req, false)
	return text
}

const (
	maxCoordinatorACPImages      = 4
	maxCoordinatorACPBase64Bytes = 16 << 20 // ~12 MiB decoded images total
)

// buildCLICoordinatorPrompt serializes conversation history for CLI-backed coordinators
// and, when includeImages is true, extracts recent user data-URL images into ACP image
// ContentBlocks numbered chronologically so the model can inspect them directly.
func buildCLICoordinatorPrompt(req Request, includeImages bool) (string, []acp.ContentBlock) {
	// Collect image blocks from up to the last 2 user messages (prioritizing the newest
	// turn within budget), then re-order chronologically to match message order.
	type imgSlot struct {
		msgIdx int
		block  acp.ContentBlock
	}
	var selected []imgSlot
	if includeImages {
		userSeen := 0
		totalB64 := 0
		for i := len(req.Messages) - 1; i >= 0 && userSeen < 2 && len(selected) < maxCoordinatorACPImages; i-- {
			m := req.Messages[i]
			if m.Role != "user" {
				continue
			}
			userSeen++
			var msgSlots []imgSlot
			for _, p := range m.Parts {
				if p.Type != "image_url" || p.ImageURL == nil {
					continue
				}
				mime, b64, ok := parseDataURL(p.ImageURL.URL)
				if !ok {
					continue
				}
				if len(selected)+len(msgSlots) >= maxCoordinatorACPImages {
					break
				}
				if totalB64+len(b64) > maxCoordinatorACPBase64Bytes {
					continue
				}
				totalB64 += len(b64)
				msgSlots = append(msgSlots, imgSlot{
					msgIdx: i,
					block: acp.ContentBlock{
						Type:     "image",
						Data:     b64,
						MimeType: mime,
					},
				})
			}
			// Prepend this message's images so chronological order is preserved across messages.
			if len(msgSlots) > 0 {
				selected = append(msgSlots, selected...)
			}
		}
	}

	msgImgNums := make(map[int][]int)
	imgBlocks := make([]acp.ContentBlock, 0, len(selected))
	for idx, slot := range selected {
		imgBlocks = append(imgBlocks, slot.block)
		msgImgNums[slot.msgIdx] = append(msgImgNums[slot.msgIdx], idx+1)
	}

	var b strings.Builder
	for i, m := range req.Messages {
		switch m.Role {
		case "system":
			b.WriteString("=== 系统设定 ===\n")
			b.WriteString(m.Content)
			b.WriteString("\n\n")
		case "user":
			b.WriteString("用户：")
			var textParts []string
			imgCount := 0
			for _, p := range m.Parts {
				switch p.Type {
				case "text":
					if strings.TrimSpace(p.Text) != "" {
						textParts = append(textParts, p.Text)
					}
				case "image_url":
					if p.ImageURL != nil && strings.TrimSpace(p.ImageURL.URL) != "" {
						imgCount++
					}
				}
			}
			textBody := strings.Join(textParts, "\n")
			if strings.TrimSpace(textBody) == "" {
				textBody = m.Content
			}
			b.WriteString(textBody)
			if nums := msgImgNums[i]; len(nums) > 0 {
				if strings.TrimSpace(textBody) != "" {
					b.WriteString(" ")
				}
				for j, n := range nums {
					if j > 0 {
						b.WriteString(" ")
					}
					fmt.Fprintf(&b, "[已附带图片 #%d]", n)
				}
			} else if imgCount > 0 {
				if strings.TrimSpace(textBody) != "" {
					b.WriteString(" ")
				}
				if includeImages {
					fmt.Fprintf(&b, "[历史附图 %d 张，未随本轮附带]", imgCount)
				} else {
					fmt.Fprintf(&b, "[用户附带了 %d 张图片（当前纯文本通道未传图像数据，请直接派发工作会话看图处理）]", imgCount)
				}
			}
			b.WriteString("\n")
		case "assistant":
			if strings.TrimSpace(m.Content) != "" {
				b.WriteString("助手：" + m.Content + "\n")
			}
			for _, tc := range m.ToolCalls {
				fmt.Fprintf(&b, "助手调用工具 %s(%s)\n", tc.Function.Name, tc.Function.Arguments)
			}
		case "tool":
			fmt.Fprintf(&b, "工具[%s]返回：%s\n", m.ToolName, m.Content)
		}
	}

	if len(imgBlocks) > 0 {
		fmt.Fprintf(&b, "\n（说明：本条请求已直接随附上述 %d 张用户上传的图片，按 #1..#%d 编号顺序附在本请求中，请直接看图识别画面内容。）\n", len(imgBlocks), len(imgBlocks))
	}

	if len(req.Tools) > 0 {
		b.WriteString("\n=== 可选动作（你必须以纯 JSON 输出 1 个或多个动作）===\n")
		for _, t := range req.Tools {
			fmt.Fprintf(&b, "- %s: %s\n  参数 Schema: %s\n", t.Function.Name, t.Function.Description, string(t.Function.Parameters))
		}
		b.WriteString("\n输出格式（只输出纯 JSON，不要 Markdown 代码块外的多余文字）：\n")
		b.WriteString(`单个动作：{"tool":"<动作名>","arguments":{...}}` + "\n")
		b.WriteString(`同轮并行多个动作（如一次派发多个会话或同时启动多个通宵值守）：{"calls":[{"tool":"<动作名>","arguments":{...}},...]}` + "\n")
	}
	return b.String(), imgBlocks
}

func parseCLIJSONOutput(raw string) (string, Usage) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", Usage{}
	}
	// Gemini CLI may print warnings before the final JSON object; locate outer JSON.
	start := strings.IndexByte(trimmed, '{')
	end := strings.LastIndexByte(trimmed, '}')
	if start >= 0 && end > start {
		var env struct {
			Response string `json:"response"`
			Stats    *struct {
				Models map[string]struct {
					Tokens struct {
						Prompt     int `json:"prompt"`
						Candidates int `json:"candidates"`
						Total      int `json:"total"`
					} `json:"tokens"`
				} `json:"models"`
				PromptTokens   int `json:"promptTokens"`
				ResponseTokens int `json:"responseTokens"`
			} `json:"stats"`
		}
		if json.Unmarshal([]byte(trimmed[start:end+1]), &env) == nil && env.Response != "" {
			var u Usage
			if env.Stats != nil {
				u.PromptTokens = env.Stats.PromptTokens
				u.CompletionTokens = env.Stats.ResponseTokens
				for _, m := range env.Stats.Models {
					u.PromptTokens += m.Tokens.Prompt
					u.CompletionTokens += m.Tokens.Candidates
					u.TotalTokens += m.Tokens.Total
				}
				if u.TotalTokens == 0 {
					u.TotalTokens = u.PromptTokens + u.CompletionTokens
				}
			}
			return strings.TrimSpace(env.Response), u
		}
	}
	return trimmed, Usage{}
}

type cliToolPayload struct {
	Tool      string          `json:"tool"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

func (p cliToolPayload) toToolCall(id string) (ToolCall, bool) {
	name := strings.TrimSpace(p.Tool)
	if name == "" {
		name = strings.TrimSpace(p.Name)
	}
	if name == "" {
		return ToolCall{}, false
	}
	args := strings.TrimSpace(string(p.Arguments))
	if args == "" || args == "null" {
		args = "{}"
	}
	return ToolCall{
		ID:   id,
		Type: "function",
		Function: FunctionCall{
			Name:      name,
			Arguments: args,
		},
	}, true
}

func parseCLIToolCalls(text string, nextID func() string) ([]ToolCall, bool) {
	s := strings.TrimSpace(text)
	// Strip optional markdown fence
	if strings.HasPrefix(s, "```") {
		if idx := strings.IndexByte(s, '\n'); idx > 0 {
			s = s[idx+1:]
		}
		s = strings.TrimSuffix(strings.TrimSpace(s), "```")
		s = strings.TrimSpace(s)
	}
	if s == "" {
		return nil, false
	}
	// 1. Bare JSON array: [{"tool":...}, ...]
	if arrStart, arrEnd := strings.IndexByte(s, '['), strings.LastIndexByte(s, ']'); arrStart >= 0 && arrEnd > arrStart {
		objStart := strings.IndexByte(s, '{')
		if objStart < 0 || arrStart < objStart {
			var list []cliToolPayload
			if err := json.Unmarshal([]byte(s[arrStart:arrEnd+1]), &list); err == nil && len(list) > 0 {
				var out []ToolCall
				for _, item := range list {
					if tc, ok := item.toToolCall(nextID()); ok {
						out = append(out, tc)
					}
				}
				if len(out) > 0 {
					return out, true
				}
			}
		}
	}
	// 2. JSON object: either {"calls":[...]} or single {"tool":...,"arguments":{...}}
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start < 0 || end <= start {
		return nil, false
	}
	slice := []byte(s[start : end+1])
	var batch struct {
		Calls     []cliToolPayload `json:"calls"`
		ToolCalls []cliToolPayload `json:"tool_calls"`
	}
	if err := json.Unmarshal(slice, &batch); err == nil {
		items := batch.Calls
		if len(items) == 0 {
			items = batch.ToolCalls
		}
		if len(items) > 0 {
			var out []ToolCall
			for _, item := range items {
				if tc, ok := item.toToolCall(nextID()); ok {
					out = append(out, tc)
				}
			}
			if len(out) > 0 {
				return out, true
			}
		}
	}
	var single cliToolPayload
	if err := json.Unmarshal(slice, &single); err == nil {
		if tc, ok := single.toToolCall(nextID()); ok {
			return []ToolCall{tc}, true
		}
	}
	return nil, false
}

func parseCLIToolCall(text, callID string) (ToolCall, bool) {
	calls, ok := parseCLIToolCalls(text, func() string { return callID })
	if !ok || len(calls) == 0 {
		return ToolCall{}, false
	}
	return calls[0], true
}
