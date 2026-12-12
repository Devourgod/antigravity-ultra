package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
)

// DefaultCodexModels returns the default Codex CLI model choices.
func DefaultCodexModels() []ModelOption {
	return []ModelOption{
		{ID: "gpt-6.3-astra", Name: "GPT-6.3-Astra"},
		{ID: "gpt-6.2-sol", Name: "GPT-6.2-Sol"},
		{ID: "gpt-6.2-astra", Name: "GPT-6.2-Astra"},
		{ID: "gpt-6.1-terra", Name: "GPT-6.1 Terra"},
		{ID: "gpt-6.1-sol", Name: "GPT-6.1-Sol"},
		{ID: "gpt-6-astra", Name: "GPT-6-Astra"},
		{ID: "gpt-6-sol", Name: "GPT-6-Sol"},
		{ID: "gpt-6-luna", Name: "GPT-6-Luna"},
		{ID: "gpt-5.6-luna", Name: "GPT-5.6-Luna"},
	}
}

var codexReasoningEfforts = []struct {
	id    string
	label string
}{
	{id: "low", label: "Low"},
	{id: "medium", label: "Medium"},
	{id: "high", label: "High"},
	{id: "xhigh", label: "Extra High"},
	{id: "max", label: "Max"},
}

// SplitCodexModelAndEffort parses an optional "@<effort>" suffix (e.g. "gpt-6.3-astra@xhigh")
// into the base Codex model slug and reasoning effort.
func SplitCodexModelAndEffort(raw string) (string, string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ""
	}
	idx := strings.LastIndex(trimmed, "@")
	if idx <= 0 || idx == len(trimmed)-1 {
		return trimmed, ""
	}
	base := strings.TrimSpace(trimmed[:idx])
	effort := strings.ToLower(strings.TrimSpace(trimmed[idx+1:]))
	switch effort {
	case "low", "medium", "high", "xhigh", "max", "ultra", "persistent", "minimal":
		return base, effort
	default:
		return trimmed, ""
	}
}

func expandCodexModelTiers(base []ModelOption) []ModelOption {
	out := make([]ModelOption, 0, len(base)*len(codexReasoningEfforts))
	for _, m := range base {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = id
		}
		for _, eff := range codexReasoningEfforts {
			out = append(out, ModelOption{
				ID:   id + "@" + eff.id,
				Name: fmt.Sprintf("%s (%s)", name, eff.label),
			})
		}
	}
	return out
}

// ListCodexModels reads live models from ~/.codex/models_cache.json when available
// and merges them with DefaultCodexModels so newer built-in models (e.g. gpt-6.3-astra,
// gpt-6.2-sol) remain selectable even if the local cache omits them, expanded across
// the 5 reasoning effort tiers.
func ListCodexModels() []ModelOption {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return expandCodexModelTiers(DefaultCodexModels())
	}
	raw, err := os.ReadFile(filepath.Join(home, ".codex", "models_cache.json"))
	if err != nil {
		return expandCodexModelTiers(DefaultCodexModels())
	}
	return expandCodexModelTiers(mergeCodexModelsFromCache(raw))
}

func mergeCodexModelsFromCache(raw []byte) []ModelOption {
	defaults := DefaultCodexModels()
	var cache struct {
		Models []struct {
			Slug        string `json:"slug"`
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
			Name        string `json:"name"`
			Visibility  string `json:"visibility"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &cache); err != nil || len(cache.Models) == 0 {
		return defaults
	}
	defaultIdx := make(map[string]int, len(defaults))
	for i, d := range defaults {
		defaultIdx[d.ID] = i
	}
	extra := make([]ModelOption, 0, len(cache.Models))
	seen := make(map[string]bool, len(cache.Models))
	for _, m := range cache.Models {
		if strings.EqualFold(strings.TrimSpace(m.Visibility), "hide") {
			continue
		}
		id := strings.TrimSpace(m.Slug)
		if id == "" {
			id = strings.TrimSpace(m.ID)
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		name := strings.TrimSpace(m.DisplayName)
		if name == "" {
			name = strings.TrimSpace(m.Name)
		}
		if name == "" {
			name = id
		}
		if idx, ok := defaultIdx[id]; ok {
			defaults[idx].Name = name
			continue
		}
		extra = append(extra, ModelOption{ID: id, Name: name})
	}
	if len(extra) == 0 {
		return defaults
	}
	out := make([]ModelOption, 0, len(extra)+len(defaults))
	out = append(out, extra...)
	out = append(out, defaults...)
	return out
}

// ResolveCodexBinary locates `codex` / `codex.exe` from the configured path,
// system PATH, or standard local installation directories on Windows/Linux/macOS.
func ResolveCodexBinary(configured string) (string, error) {
	cfg := strings.TrimSpace(configured)
	if cfg != "" && !isDefaultCodexName(cfg) {
		if p, ok := resolveExplicitBinary(cfg); ok {
			return p, nil
		}
		return "", fmt.Errorf("未找到指定的 Codex CLI (%s)，请检查路径配置", cfg)
	}

	candidates := []string{}
	if cfg != "" {
		candidates = append(candidates, cfg)
	}
	if runtime.GOOS == "windows" {
		candidates = append(candidates, "codex.exe", "codex", "codex.cmd")
	} else {
		candidates = append(candidates, "codex")
	}
	for _, c := range candidates {
		if p, err := exec.LookPath(c); err == nil {
			return p, nil
		}
	}

	for _, p := range standardCodexBinaryPaths() {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	return "", fmt.Errorf("未找到 Codex CLI (codex)，请确认已安装并登录 Codex")
}

func isDefaultCodexName(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	return low == "codex" || low == "codex.exe" || low == "codex.cmd"
}

func standardCodexBinaryPaths() []string {
	var paths []string
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
			paths = append(paths,
				filepath.Join(localAppData, "Programs", "OpenAI", "Codex", "bin", "codex.exe"),
				filepath.Join(localAppData, "Programs", "codex", "codex.exe"),
				filepath.Join(localAppData, "codex", "codex.exe"),
			)
		}
		if appData := os.Getenv("APPDATA"); appData != "" {
			paths = append(paths,
				filepath.Join(appData, "npm", "codex.cmd"),
				filepath.Join(appData, "npm", "codex.exe"),
			)
		}
		if home != "" {
			paths = append(paths,
				filepath.Join(home, ".local", "bin", "codex.exe"),
				filepath.Join(home, ".codex", "bin", "codex.exe"),
			)
		}
		return paths
	}
	if home != "" {
		paths = append(paths,
			filepath.Join(home, ".local", "bin", "codex"),
			filepath.Join(home, ".npm-global", "bin", "codex"),
		)
	}
	paths = append(paths,
		"/Applications/Codex.app/Contents/Resources/codex",
		"/usr/local/bin/codex",
		"/opt/homebrew/bin/codex",
		"/usr/bin/codex",
	)
	return paths
}

// CodexCLI invokes the locally installed OpenAI Codex CLI (`codex exec --json`)
// so AGU's Coordinator / Scribe / Curator can also run on the user's Codex subscription.
type CodexCLI struct {
	binary       string
	defaultModel string
	seq          int64
}

// NewCodexCLI creates a Codex CLI backed Provider.
func NewCodexCLI(binary, defaultModel string) *CodexCLI {
	return &CodexCLI{
		binary:       strings.TrimSpace(binary),
		defaultModel: strings.TrimSpace(defaultModel),
	}
}

func (c *CodexCLI) Name() string { return "codex" }

func (c *CodexCLI) nextID() string {
	return fmt.Sprintf("call_codex_%d", atomic.AddInt64(&c.seq, 1))
}

var makeCodexProviderCommand = func(ctx context.Context, bin string, args []string) *exec.Cmd {
	return exec.CommandContext(ctx, bin, args...)
}

func (c *CodexCLI) Stream(ctx context.Context, req Request, onDelta func(Delta)) (Result, error) {
	bin, err := ResolveCodexBinary(c.binary)
	if err != nil {
		return Result{}, err
	}

	runCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	workDir, dirErr := os.MkdirTemp("", "agu-codex-oneshot-*")
	if dirErr == nil {
		defer os.RemoveAll(workDir)
	}

	args := []string{
		"exec",
		"--json",
		"--skip-git-repo-check",
		"--ephemeral",
		"-s", "read-only",
	}
	if workDir != "" {
		args = append(args, "-C", workDir)
	}
	if model, effort := SplitCodexModelAndEffort(pickCodexModel(req.Model, c.defaultModel)); model != "" {
		args = append(args, "-m", model)
		if effort != "" {
			args = append(args, "-c", fmt.Sprintf("model_reasoning_effort=%q", effort))
		}
	}
	args = append(args, "-")

	promptText := buildCLICoordinatorInput(req)
	if len(req.Tools) > 0 {
		promptText = "（重要提示：不要调用任何本地工具，严格按下方格式返回纯 JSON 决策对象，不要输出多余说明。）\n\n" + promptText
	} else {
		promptText = "（重要提示：不要调用任何本地工具，直接按下方要求给出回复。）\n\n" + promptText
	}

	cmd := makeCodexProviderCommand(runCtx, bin, args)
	if workDir != "" {
		cmd.Dir = workDir
	}
	cmd.WaitDelay = 3 * time.Second
	cmd.Stdin = strings.NewReader(promptText)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg == "" {
			errMsg = strings.TrimSpace(stdout.String())
		}
		if len([]rune(errMsg)) > 360 {
			errMsg = string([]rune(errMsg)[:360]) + "…"
		}
		return Result{}, fmt.Errorf("调用 Codex CLI 失败: %w — %s", err, errMsg)
	}

	return parseCodexJSONLOutput(stdout.String(), len(req.Tools) > 0, c.nextID, onDelta)
}

func pickCodexModel(reqModel, defaultModel string) string {
	for _, candidate := range []string{reqModel, defaultModel} {
		m := strings.TrimSpace(candidate)
		if m == "" || isNonCodexModelID(m) {
			continue
		}
		return m
	}
	return ""
}

func isNonCodexModelID(model string) bool {
	low := strings.ToLower(strings.TrimSpace(model))
	return strings.HasPrefix(low, "gemini-") ||
		strings.HasPrefix(low, "claude-") ||
		strings.HasPrefix(low, "agy-") ||
		strings.HasPrefix(low, "mock-") ||
		low == "sonnet" ||
		low == "opus" ||
		low == "haiku" ||
		low == "gemini-cli" ||
		low == "gemini-cli-default" ||
		low == "agy-default" ||
		low == "claude-default" ||
		low == "codex-default" ||
		low == "mock-acp"
}

func parseCodexJSONLOutput(raw string, expectTool bool, nextID func() string, onDelta func(Delta)) (Result, error) {
	var finalText string
	var u Usage
	var failMsg string

	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || trimmed[0] != '{' {
			continue
		}
		var ev struct {
			Type  string `json:"type"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
			Usage *struct {
				InputTokens  int `json:"input_tokens"`
				OutputTokens int `json:"output_tokens"`
			} `json:"usage"`
			Item *struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"item"`
		}
		if json.Unmarshal([]byte(trimmed), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "item.completed":
			if ev.Item != nil && ev.Item.Type == "agent_message" && strings.TrimSpace(ev.Item.Text) != "" {
				finalText = strings.TrimSpace(ev.Item.Text)
			}
		case "turn.completed":
			if ev.Usage != nil {
				u.PromptTokens = ev.Usage.InputTokens
				u.CompletionTokens = ev.Usage.OutputTokens
				u.TotalTokens = u.PromptTokens + u.CompletionTokens
			}
		case "turn.failed":
			if ev.Error != nil && strings.TrimSpace(ev.Error.Message) != "" {
				failMsg = strings.TrimSpace(ev.Error.Message)
			}
		}
	}

	if failMsg != "" {
		return Result{Usage: u}, fmt.Errorf("Codex CLI 返回错误: %s", failMsg)
	}

	if expectTool && finalText != "" {
		if tcs, ok := parseCLIToolCalls(finalText, nextID); ok {
			return Result{ToolCalls: tcs, Usage: u, FinishReason: "stop"}, nil
		}
	}
	if onDelta != nil && finalText != "" {
		onDelta(Delta{Text: finalText})
	}
	return Result{Text: finalText, Usage: u, FinishReason: "stop"}, nil
}
