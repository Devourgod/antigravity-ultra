package executor

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agu/internal/acp"
	"agu/internal/providers"
)

const (
	EngineAgy       = "agy"
	EngineClaude    = "claude"
	EngineCodex     = "codex"
	EngineGeminiCLI = "gemini-cli"
)

// NormalizeEngine canonicalizes engine aliases to one of EngineAgy, EngineClaude, EngineCodex, or EngineGeminiCLI.
func NormalizeEngine(engine string) string {
	switch strings.ToLower(strings.TrimSpace(engine)) {
	case "", "agy", "antigravity", "antigravity-cli":
		return EngineAgy
	case "claude", "claude-code", "claude_code", "claudecode":
		return EngineClaude
	case "codex", "codex-cli", "codex_cli", "openai-codex":
		return EngineCodex
	case "gemini", "gemini-cli", "gemini_cli", "geminicli":
		return EngineGeminiCLI
	default:
		return strings.ToLower(strings.TrimSpace(engine))
	}
}

type EngineStatus struct {
	Engine       string                  `json:"engine"`
	Available    bool                    `json:"available"`
	Binary       string                  `json:"binary,omitempty"`
	ResolvedPath string                  `json:"resolvedPath,omitempty"`
	FallbackNpx  bool                    `json:"fallbackNpx,omitempty"`
	Models       []providers.ModelOption `json:"models,omitempty"`
}

type AttachmentInput struct {
	ID         string `json:"id,omitempty"`
	Name       string `json:"name"`
	Mime       string `json:"mime"`
	Size       int64  `json:"size,omitempty"`
	IsImage    bool   `json:"isImage"`
	LocalPath  string `json:"localPath,omitempty"`
	DataBase64 string `json:"dataBase64,omitempty"`
}

type TurnRequest struct {
	ProjectID        string            `json:"projectId,omitempty"`
	ThreadID         string            `json:"threadId,omitempty"`
	TurnID           string            `json:"turnId,omitempty"`
	WorkDir          string            `json:"workDir"`
	AutoCreateDir    bool              `json:"autoCreateDir,omitempty"`
	Engine           string            `json:"engine"`
	Binary           string            `json:"binary,omitempty"`
	Model            string            `json:"model,omitempty"`
	Mode             string            `json:"mode,omitempty"`
	PermissionPolicy string            `json:"permissionPolicy,omitempty"`
	ProtectedPaths   []string          `json:"protectedPaths,omitempty"`
	Sandbox          bool              `json:"sandbox,omitempty"`
	ExtraArgs        []string          `json:"extraArgs,omitempty"`
	AuthMode         string            `json:"authMode,omitempty"`
	APIKey           string            `json:"apiKey,omitempty"`
	ClaudeConfigDir  string            `json:"claudeConfigDir,omitempty"`
	CLISessionID     string            `json:"cliSessionId,omitempty"`
	SystemPrompt     string            `json:"systemPrompt,omitempty"`
	PromptText       string            `json:"promptText"`
	Attachments      []AttachmentInput `json:"attachments,omitempty"`
	MCPServerURL     string            `json:"mcpServerUrl,omitempty"`
	MCPToken         string            `json:"mcpToken,omitempty"`
	MCPTokenHeader   string            `json:"mcpTokenHeader,omitempty"`
	MCPRole          string            `json:"mcpRole,omitempty"`
	MCPCommand       string            `json:"mcpCommand,omitempty"`
}

type TurnResult struct {
	FinalText    string `json:"finalText"`
	CLISessionID string `json:"cliSessionId,omitempty"`
	UsageIn      int    `json:"usageIn,omitempty"`
	UsageOut     int    `json:"usageOut,omitempty"`
	StopReason   string `json:"stopReason,omitempty"`
}

type Callbacks struct {
	OnSessionID    func(string)
	OnTextDelta    func(string)
	OnThoughtDelta func(string)
	OnTextReset    func()
	OnToolUpdate   func(acp.ToolUpdate)
	OnPlan         func([]acp.PlanEntry)
	OnFocus        func(string)
	OnPermission   func(context.Context, acp.PermissionRequest) acp.PermissionResponse
	OnStderr       func(string)
}

// RunTurn dispatches a single coding-agent turn to the configured engine runner
// (Antigravity CLI via ACP, Gemini CLI via ACP, or native Claude Code CLI).
func RunTurn(ctx context.Context, req TurnRequest, cb Callbacks) (TurnResult, error) {
	engine := NormalizeEngine(req.Engine)
	req.Engine = engine
	switch engine {
	case EngineAgy, EngineGeminiCLI:
		return runACPTurn(ctx, req, cb)
	case EngineClaude:
		return runClaudeTurn(ctx, req, cb)
	case EngineCodex:
		return runCodexTurn(ctx, req, cb)
	default:
		return TurnResult{}, fmt.Errorf("不支持的执行引擎: %s", engine)
	}
}

// ResolveClaudeBinary locates `claude` / `claude.exe` from configured path, PATH,
// or standard local installation directories on Windows/Linux/macOS.
func ResolveClaudeBinary(configured string) (string, error) {
	return providers.ResolveClaudeBinary(configured)
}

// DefaultClaudeModels returns the default list of Claude Code CLI models and aliases.
func DefaultClaudeModels() []providers.ModelOption {
	return providers.DefaultClaudeModels()
}

// ResolveCodexBinary locates `codex` / `codex.exe` from configured path, PATH,
// or standard local installation directories on Windows/Linux/macOS.
func ResolveCodexBinary(configured string) (string, error) {
	return providers.ResolveCodexBinary(configured)
}

// DefaultCodexModels returns the default list of Codex CLI models.
func DefaultCodexModels() []providers.ModelOption {
	return providers.DefaultCodexModels()
}

// BuildMCPServerSpec constructs the stdio AGU MCP server specification used by both
// ACP runners (`session/new` / `session/load`) and Claude Code (`--mcp-config`).
func BuildMCPServerSpec(req TurnRequest) []acp.MCPServerSpec {
	cmd := strings.TrimSpace(req.MCPCommand)
	serverURL := strings.TrimSpace(req.MCPServerURL)
	if cmd == "" || serverURL == "" {
		return nil
	}
	role := strings.TrimSpace(req.MCPRole)
	if role == "" {
		role = "standard"
	}
	env := []acp.MCPEnvVar{}
	if tok := strings.TrimSpace(req.MCPToken); tok != "" {
		env = append(env, acp.MCPEnvVar{Name: "AGU_MCP_TOKEN", Value: tok})
	}
	if hdr := strings.TrimSpace(req.MCPTokenHeader); hdr != "" {
		env = append(env, acp.MCPEnvVar{Name: "AGU_MCP_HEADER", Value: hdr})
	}
	return []acp.MCPServerSpec{{
		Name:    "agu",
		Command: cmd,
		Args: []string{
			"mcp-serve",
			"--server", serverURL,
			"--project", strings.TrimSpace(req.ProjectID),
			"--thread", strings.TrimSpace(req.ThreadID),
			"--role", role,
		},
		Env: env,
	}}
}

var (
	agyModelsCacheMu sync.Mutex
	agyModelsCache   = map[string]cachedModels{}
)

type cachedModels struct {
	models []providers.ModelOption
	at     time.Time
}

const agyModelsCacheTTL = 5 * time.Minute

var listAgyModelsFunc = providers.ListAgyModels

// DetectEngines probes local availability and model lists for agy, claude, codex, and gemini-cli.
func DetectEngines(ctx context.Context, agyBin, claudeBin, geminiBin string) []EngineStatus {
	return DetectEnginesWithCodex(ctx, agyBin, claudeBin, "", geminiBin)
}

// DetectEnginesWithCodex probes local availability and model lists for agy, claude, codex, and gemini-cli
// with an explicit optional binary path for codex.
func DetectEnginesWithCodex(ctx context.Context, agyBin, claudeBin, codexBin, geminiBin string) []EngineStatus {
	if ctx == nil {
		ctx = context.Background()
	}

	out := make([]EngineStatus, 4)

	// 1. agy
	agyStatus := EngineStatus{
		Engine: EngineAgy,
		Binary: strings.TrimSpace(agyBin),
	}
	if p, err := providers.ResolveAgyBinary(agyBin); err == nil {
		agyStatus.Available = true
		agyStatus.ResolvedPath = p
		agyStatus.Models = resolveAgyModelsCached(ctx, p)
	}
	out[0] = agyStatus

	// 2. claude
	claudeStatus := EngineStatus{
		Engine: EngineClaude,
		Binary: strings.TrimSpace(claudeBin),
		Models: DefaultClaudeModels(),
	}
	if p, err := ResolveClaudeBinary(claudeBin); err == nil {
		claudeStatus.Available = true
		claudeStatus.ResolvedPath = p
	}
	out[1] = claudeStatus

	// 3. codex
	codexStatus := EngineStatus{
		Engine: EngineCodex,
		Binary: strings.TrimSpace(codexBin),
		Models: providers.ListCodexModels(),
	}
	if p, err := ResolveCodexBinary(codexBin); err == nil {
		codexStatus.Available = true
		codexStatus.ResolvedPath = p
	}
	out[2] = codexStatus

	// 4. gemini-cli
	geminiStatus := EngineStatus{
		Engine: EngineGeminiCLI,
		Binary: strings.TrimSpace(geminiBin),
		Models: defaultGeminiCLIModels(),
	}
	if p, _, viaNpx, err := providers.ResolveCLIBinary(geminiBin); err == nil {
		geminiStatus.Available = true
		geminiStatus.ResolvedPath = p
		geminiStatus.FallbackNpx = viaNpx
	}
	out[3] = geminiStatus

	return out
}

func resolveAgyModelsCached(ctx context.Context, resolvedBin string) []providers.ModelOption {
	agyModelsCacheMu.Lock()
	if entry, ok := agyModelsCache[resolvedBin]; ok && time.Since(entry.at) < agyModelsCacheTTL && len(entry.models) > 0 {
		copied := append([]providers.ModelOption(nil), entry.models...)
		agyModelsCacheMu.Unlock()
		return copied
	}
	agyModelsCacheMu.Unlock()

	if ctx.Err() == nil {
		probeCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		if list, err := listAgyModelsFunc(probeCtx, resolvedBin); err == nil && len(list) > 0 {
			agyModelsCacheMu.Lock()
			agyModelsCache[resolvedBin] = cachedModels{
				models: append([]providers.ModelOption(nil), list...),
				at:     time.Now(),
			}
			agyModelsCacheMu.Unlock()
			return list
		}
	}
	return defaultAgyModels()
}

func defaultAgyModels() []providers.ModelOption {
	return []providers.ModelOption{
		{ID: "gemini-4-neon-xhigh", Name: "Gemini 4 Neon (XHigh)"},
		{ID: "gemini-4-neon-high", Name: "Gemini 4 Neon (High)"},
		{ID: "gemini-4-neon-medium", Name: "Gemini 4 Neon (Medium)"},
		{ID: "gemini-4-neon-low", Name: "Gemini 4 Neon (Low)"},
		{ID: "gemini-4-carbon-high", Name: "Gemini 4 Carbon (High)"},
		{ID: "gemini-4-carbon-medium", Name: "Gemini 4 Carbon (Medium)"},
		{ID: "gemini-4-carbon-low", Name: "Gemini 4 Carbon (Low)"},
		{ID: "claude-opus-5-5-high", Name: "Claude Opus 5.5 (High)"},
		{ID: "claude-sonnet-5-5-high", Name: "Claude Sonnet 5.5 (High)"},
	}
}

func defaultGeminiCLIModels() []providers.ModelOption {
	return []providers.ModelOption{
		{ID: "gemini-2.5-pro", Name: "Gemini 2.5 Pro"},
		{ID: "gemini-2.5-flash", Name: "Gemini 2.5 Flash"},
		{ID: "gemini-2.5-flash-lite", Name: "Gemini 2.5 Flash Lite"},
	}
}

const maxInlineImageBytes = 8 << 20 // 8 MiB raw image limit

type resolvedImage struct {
	DataBase64 string
	MimeType   string
}

func prepareAttachments(atts []AttachmentInput) ([]resolvedImage, []string) {
	var images []resolvedImage
	var fileLines []string

	for _, a := range atts {
		mime := strings.TrimSpace(a.Mime)
		if a.IsImage {
			if b64, parsedMime, ok := normalizeBase64Image(a.DataBase64, mime); ok {
				if base64.StdEncoding.DecodedLen(len(b64)) <= maxInlineImageBytes {
					images = append(images, resolvedImage{
						DataBase64: b64,
						MimeType:   parsedMime,
					})
					continue
				}
			}
			if p := strings.TrimSpace(a.LocalPath); p != "" {
				if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Size() > 0 && st.Size() <= maxInlineImageBytes {
					if data, err := os.ReadFile(p); err == nil && len(data) <= maxInlineImageBytes {
						if mime == "" {
							mime = "image/png"
						} else {
							mime = strings.ToLower(mime)
						}
						images = append(images, resolvedImage{
							DataBase64: base64.StdEncoding.EncodeToString(data),
							MimeType:   mime,
						})
						continue
					}
				}
			}
		}

		localPath := strings.TrimSpace(a.LocalPath)
		if localPath == "" {
			continue
		}
		name := strings.TrimSpace(a.Name)
		if name == "" {
			name = filepath.Base(localPath)
		}
		size := a.Size
		if size <= 0 {
			if st, err := os.Stat(localPath); err == nil {
				size = st.Size()
			}
		}
		if mime == "" {
			mime = "application/octet-stream"
		}
		fileLines = append(fileLines, fmt.Sprintf("- %s（%s，%s）-> %s", name, formatByteSize(size), mime, localPath))
	}
	return images, fileLines
}

func normalizeBase64Image(raw, fallbackMime string) (b64 string, mime string, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", false
	}
	mime = strings.TrimSpace(fallbackMime)
	if strings.HasPrefix(strings.ToLower(s), "data:") {
		if comma := strings.IndexByte(s, ','); comma > 0 {
			header := s[5:comma]
			if semi := strings.IndexByte(header, ';'); semi > 0 {
				if parsed := strings.TrimSpace(header[:semi]); parsed != "" {
					mime = parsed
				}
			}
			s = strings.TrimSpace(s[comma+1:])
		}
	}
	if s == "" {
		return "", "", false
	}
	if mime == "" {
		mime = "image/png"
	} else {
		mime = strings.ToLower(mime)
	}
	return s, mime, true
}

func appendAttachmentNotes(promptText string, imgCount int, fileLines []string) string {
	if imgCount > 0 {
		promptText += fmt.Sprintf("\n\n（注：本轮附带了 %d 张用户上传的图片，已随本条请求直接传入，请直接结合图片内容处理。）", imgCount)
	}
	if len(fileLines) > 0 {
		promptText += "\n\n（注：本轮附带了以下用户上传的文件，已保存在本地可直接读取、解析或复制到项目中使用：\n" + strings.Join(fileLines, "\n") + "\n）"
	}
	return promptText
}

func formatByteSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func clipRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max]) + "…"
}
