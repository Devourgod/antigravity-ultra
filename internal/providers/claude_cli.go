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

// claudeEffortTiers lists the official Claude Code CLI `--effort` levels in ascending order.
var claudeEffortTiers = []struct {
	ID    string
	Label string
}{
	{ID: "low", Label: "Low"},
	{ID: "medium", Label: "Medium"},
	{ID: "high", Label: "High"},
	{ID: "xhigh", Label: "Extra High"},
	{ID: "max", Label: "Max"},
}

// SplitClaudeModelEffort splits a combined AGU model selector like "opus:max" or
// "claude-opus-4-6:xhigh" into its base Claude model ID/alias and `--effort` level.
// Unknown suffixes are preserved untouched as part of the model name.
func SplitClaudeModelEffort(raw string) (model string, effort string) {
	m := strings.TrimSpace(raw)
	if m == "" {
		return "", ""
	}
	idx := strings.LastIndex(m, ":")
	if idx <= 0 || idx == len(m)-1 {
		return m, ""
	}
	candidate := strings.ToLower(strings.TrimSpace(m[idx+1:]))
	switch candidate {
	case "low", "medium", "high", "xhigh", "max":
		return strings.TrimSpace(m[:idx]), candidate
	default:
		return m, ""
	}
}

func claudeModelsWithEffort(baseID, familyName string) []ModelOption {
	out := make([]ModelOption, 0, len(claudeEffortTiers))
	for _, tier := range claudeEffortTiers {
		out = append(out, ModelOption{
			ID:   baseID + ":" + tier.ID,
			Name: fmt.Sprintf("%s (%s)", familyName, tier.Label),
		})
	}
	return out
}

// DefaultClaudeModels returns the standard Claude Code CLI model choices,
// including official aliases and concrete model IDs with `--effort` tiers.
func DefaultClaudeModels() []ModelOption {
	out := make([]ModelOption, 0, 22)
	out = append(out, claudeModelsWithEffort("opus", "Opus Latest")...)
	out = append(out, claudeModelsWithEffort("sonnet", "Sonnet Latest")...)
	out = append(out, ModelOption{ID: "haiku", Name: "Haiku (Latest Alias)"})
	out = append(out, claudeModelsWithEffort("claude-opus-4-6", "Claude Opus 4.6")...)
	out = append(out, claudeModelsWithEffort("claude-sonnet-4-6", "Claude Sonnet 4.6")...)
	out = append(out, ModelOption{ID: "claude-haiku-4-5", Name: "Claude Haiku 4.5"})
	return out
}

// ResolveClaudeBinary locates `claude` / `claude.exe` from the configured path,
// system PATH, or standard local installation directories on Windows/Linux/macOS.
func ResolveClaudeBinary(configured string) (string, error) {
	cfg := strings.TrimSpace(configured)
	if cfg != "" && !isDefaultClaudeName(cfg) {
		if p, ok := resolveExplicitBinary(cfg); ok {
			return p, nil
		}
		return "", fmt.Errorf("未找到指定的 Claude Code CLI (%s)，请检查路径配置", cfg)
	}

	candidates := []string{}
	if cfg != "" {
		candidates = append(candidates, cfg)
	}
	if runtime.GOOS == "windows" {
		candidates = append(candidates, "claude.exe", "claude", "claude.cmd")
	} else {
		candidates = append(candidates, "claude")
	}
	for _, c := range candidates {
		if p, err := exec.LookPath(c); err == nil {
			return p, nil
		}
	}

	for _, p := range standardClaudeBinaryPaths() {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	return "", fmt.Errorf("未找到 Claude Code CLI (claude)，请确认已安装并登录 Claude Code")
}

func isDefaultClaudeName(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	return low == "claude" || low == "claude.exe" || low == "claude.cmd"
}

func resolveExplicitBinary(cfg string) (string, bool) {
	if strings.ContainsAny(cfg, `/\`) || filepath.IsAbs(cfg) {
		if info, err := os.Stat(cfg); err == nil && !info.IsDir() {
			return cfg, true
		}
		if runtime.GOOS == "windows" && filepath.Ext(cfg) == "" {
			for _, ext := range []string{".exe", ".cmd", ".bat"} {
				if info, err := os.Stat(cfg + ext); err == nil && !info.IsDir() {
					return cfg + ext, true
				}
			}
		}
		return "", false
	}
	if p, err := exec.LookPath(cfg); err == nil {
		return p, true
	}
	if runtime.GOOS == "windows" && filepath.Ext(cfg) == "" {
		for _, ext := range []string{".exe", ".cmd"} {
			if p, err := exec.LookPath(cfg + ext); err == nil {
				return p, true
			}
		}
	}
	return "", false
}

func standardClaudeBinaryPaths() []string {
	var paths []string
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		if home != "" {
			paths = append(paths,
				filepath.Join(home, ".local", "bin", "claude.exe"),
				filepath.Join(home, ".claude", "local", "claude.exe"),
				filepath.Join(home, ".local", "bin", "claude.cmd"),
			)
		}
		if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
			paths = append(paths,
				filepath.Join(localAppData, "Programs", "claude", "claude.exe"),
				filepath.Join(localAppData, "claude", "claude.exe"),
				filepath.Join(localAppData, "AnthropicClaude", "claude.exe"),
			)
		}
		if appData := os.Getenv("APPDATA"); appData != "" {
			paths = append(paths,
				filepath.Join(appData, "npm", "claude.cmd"),
				filepath.Join(appData, "npm", "claude.exe"),
			)
		}
		return paths
	}
	if home != "" {
		paths = append(paths,
			filepath.Join(home, ".local", "bin", "claude"),
			filepath.Join(home, ".claude", "local", "claude"),
			filepath.Join(home, ".npm-global", "bin", "claude"),
		)
	}
	paths = append(paths,
		"/usr/local/bin/claude",
		"/opt/homebrew/bin/claude",
		"/usr/bin/claude",
	)
	return paths
}

// ClaudeCLI invokes the locally installed Claude Code CLI (`claude -p --output-format json`)
// so AGU's Coordinator / Scribe / Curator can run on the user's Claude Code subscription.
type ClaudeCLI struct {
	binary       string
	defaultModel string
	configDir    string
	seq          int64
}

// NewClaudeCLI creates a Claude Code CLI backed Provider.
// Optional configDir sets CLAUDE_CONFIG_DIR on spawned processes.
func NewClaudeCLI(binary, defaultModel string, configDir ...string) *ClaudeCLI {
	dir := ""
	if len(configDir) > 0 {
		dir = strings.TrimSpace(configDir[0])
	}
	return &ClaudeCLI{
		binary:       strings.TrimSpace(binary),
		defaultModel: strings.TrimSpace(defaultModel),
		configDir:    dir,
	}
}

func (c *ClaudeCLI) Name() string { return "claude" }

func (c *ClaudeCLI) nextID() string {
	return fmt.Sprintf("call_claude_%d", atomic.AddInt64(&c.seq, 1))
}

var makeClaudeProviderCommand = func(ctx context.Context, bin string, args []string) *exec.Cmd {
	return exec.CommandContext(ctx, bin, args...)
}

func (c *ClaudeCLI) Stream(ctx context.Context, req Request, onDelta func(Delta)) (Result, error) {
	bin, err := ResolveClaudeBinary(c.binary)
	if err != nil {
		return Result{}, err
	}

	runCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	args := []string{
		"-p",
		"--output-format", "json",
		"--permission-mode", "plan",
		"--no-session-persistence",
		"--tools", "",
	}
	model, effort := SplitClaudeModelEffort(pickClaudeModel(req.Model, c.defaultModel))
	if model != "" {
		args = append(args, "--model", model)
	}
	if effort != "" {
		args = append(args, "--effort", effort)
	}

	promptText := buildCLICoordinatorInput(req)
	if len(req.Tools) > 0 {
		promptText = "（重要提示：不要调用任何本地工具，严格按下方格式返回纯 JSON 决策对象，不要输出多余说明。）\n\n" + promptText
	} else {
		promptText = "（重要提示：不要调用任何本地工具，直接按下方要求给出回复。）\n\n" + promptText
	}

	workDir, dirErr := os.MkdirTemp("", "agu-claude-oneshot-*")
	if dirErr == nil {
		defer os.RemoveAll(workDir)
	}

	// Always pass the prompt over stdin so Windows 32KB command-line limits are never hit.
	cmd := makeClaudeProviderCommand(runCtx, bin, args)
	if workDir != "" {
		cmd.Dir = workDir
	}
	cmd.WaitDelay = 3 * time.Second
	cmd.Env = buildClaudeProviderEnv(c.configDir)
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
		return Result{}, fmt.Errorf("调用 Claude Code CLI 失败: %w — %s", err, errMsg)
	}

	return parseClaudeJSONOutput(stdout.String(), len(req.Tools) > 0, c.nextID, onDelta)
}

func pickClaudeModel(reqModel, defaultModel string) string {
	for _, candidate := range []string{reqModel, defaultModel} {
		m := strings.TrimSpace(candidate)
		if m == "" || isNonClaudeModelID(m) {
			continue
		}
		return m
	}
	return ""
}

func isNonClaudeModelID(model string) bool {
	low := strings.ToLower(strings.TrimSpace(model))
	return strings.HasPrefix(low, "gemini-") ||
		strings.HasPrefix(low, "agy-") ||
		strings.HasPrefix(low, "mock-") ||
		low == "gemini-cli" ||
		low == "agy-default" ||
		low == "mock-acp"
}

func buildClaudeProviderEnv(configDir string) []string {
	base := os.Environ()
	out := make([]string, 0, len(base)+1)
	for _, kv := range base {
		upper := strings.ToUpper(kv)
		if strings.HasPrefix(upper, "CLAUDECODE=") {
			continue
		}
		if configDir != "" && strings.HasPrefix(upper, "CLAUDE_CONFIG_DIR=") {
			continue
		}
		out = append(out, kv)
	}
	if configDir != "" {
		out = append(out, "CLAUDE_CONFIG_DIR="+configDir)
	}
	return out
}

func parseClaudeJSONOutput(raw string, expectTool bool, nextID func() string, onDelta func(Delta)) (Result, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Result{}, nil
	}
	start := strings.IndexByte(trimmed, '{')
	end := strings.LastIndexByte(trimmed, '}')
	if start >= 0 && end > start {
		var env struct {
			Type    string   `json:"type"`
			Subtype string   `json:"subtype"`
			IsError bool     `json:"is_error"`
			Result  string   `json:"result"`
			Errors  []string `json:"errors"`
			Usage   *struct {
				InputTokens              int `json:"input_tokens"`
				CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
				CacheReadInputTokens     int `json:"cache_read_input_tokens"`
				OutputTokens             int `json:"output_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal([]byte(trimmed[start:end+1]), &env) == nil && (env.Type == "result" || env.Result != "" || env.IsError || env.Usage != nil) {
			var u Usage
			if env.Usage != nil {
				u.PromptTokens = env.Usage.InputTokens + env.Usage.CacheCreationInputTokens + env.Usage.CacheReadInputTokens
				u.CompletionTokens = env.Usage.OutputTokens
				u.TotalTokens = u.PromptTokens + u.CompletionTokens
			}
			if env.IsError {
				msg := strings.TrimSpace(env.Result)
				if msg == "" && len(env.Errors) > 0 {
					msg = strings.Join(env.Errors, "; ")
				}
				if msg == "" {
					msg = env.Subtype
				}
				return Result{Usage: u}, fmt.Errorf("Claude Code CLI 返回错误: %s", msg)
			}
			text := strings.TrimSpace(env.Result)
			if expectTool && text != "" {
				if tcs, ok := parseCLIToolCalls(text, nextID); ok {
					return Result{ToolCalls: tcs, Usage: u, FinishReason: env.Subtype}, nil
				}
			}
			if onDelta != nil && text != "" {
				onDelta(Delta{Text: text})
			}
			return Result{Text: text, Usage: u, FinishReason: env.Subtype}, nil
		}
	}

	if expectTool {
		if tcs, ok := parseCLIToolCalls(trimmed, nextID); ok {
			return Result{ToolCalls: tcs}, nil
		}
	}
	if onDelta != nil {
		onDelta(Delta{Text: trimmed})
	}
	return Result{Text: trimmed}, nil
}
