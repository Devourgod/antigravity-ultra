package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Config struct {
	Provider    string            `json:"provider"` // agy | claude | gemini-cli | gemini | mock
	Gemini      GeminiConfig      `json:"gemini"`
	CLI         CLIConfig         `json:"cli"`
	Limits      LimitsConfig      `json:"limits"`
	Protected   []string          `json:"protectedPaths"`
	Server      ServerConfig      `json:"server"`
	Coordinator CoordinatorConfig `json:"coordinator"`
	Prompts     PromptsConfig     `json:"prompts,omitempty"`
	Path        string            `json:"-"`
}

// PromptsConfig holds optional user-customized system prompt rule blocks.
// Empty fields automatically fall back to AGU's built-in defaults.
type PromptsConfig struct {
	Coordinator       string `json:"coordinator,omitempty"`
	CoordinatorReport string `json:"coordinatorReport,omitempty"`
	SessionWork       string `json:"sessionWork,omitempty"`
	MemoryScribe      string `json:"memoryScribe,omitempty"`
	MemoryCurator     string `json:"memoryCurator,omitempty"`
}

type GeminiConfig struct {
	APIKeyEnv           string `json:"apiKeyEnv"`
	APIKey              string `json:"apiKey,omitempty"`
	CoordinatorModel    string `json:"coordinatorModel"`
	CuratorModel        string `json:"curatorModel"`
	CoordinatorThinking string `json:"coordinatorThinking"` // off | low | medium | high
}

type CLIConfig struct {
	// Engine chooses the local coding agent: "agy" (Antigravity CLI), "claude" (Claude Code CLI), "codex" (Codex CLI), or "gemini-cli".
	Engine string `json:"engine"` // agy | claude | codex | gemini-cli
	// AllowedEngines optionally restricts which CLIs may be selected on the local Hub node.
	// Empty means all detected CLIs are selectable.
	AllowedEngines []string `json:"allowedEngines,omitempty"`
	// Binary overrides the executable path (optional; defaults from Engine).
	Binary string `json:"binary,omitempty"`
	// AuthMode applies to gemini-cli: "oauth" (subscription quota) or "apikey".
	AuthMode          string   `json:"authMode"` // oauth | apikey
	Model             string   `json:"model,omitempty"`
	PermissionPolicy  string   `json:"permissionPolicy"` // smart | auto | yolo | ask
	Sandbox           bool     `json:"sandbox"`
	ShowActivityTrace bool     `json:"showActivityTrace"`
	ExtraArgs         []string `json:"extraArgs,omitempty"`
}

type LimitsConfig struct {
	ReadConcurrency       int `json:"readConcurrency"`
	WriteConcurrency      int `json:"writeConcurrency"`
	MaxConcurrentSessions int `json:"maxConcurrentSessions,omitempty"`
	MaxDepth              int `json:"maxDepth"`
}

type ServerConfig struct {
	Listen        string `json:"listen"`
	WebDir        string `json:"webDir"`
	ArtifactDir   string `json:"artifactDir"`
	UploadDir     string `json:"uploadDir"`
	CacheDir      string `json:"cacheDir,omitempty"`
	Token         string `json:"-"`
	InternalToken string `json:"-"`
	SkillsDir     string `json:"skillsDir"`
	WorktreeDir   string `json:"worktreeDir"`
	PreviewListen string `json:"previewListen"`
	PreviewOrigin string `json:"previewOrigin,omitempty"`
}

type CoordinatorConfig struct {
	BatchWindowMS int `json:"batchWindowMs"`
}

func Default() Config {
	return Config{
		Provider: "agy",
		Gemini: GeminiConfig{
			APIKeyEnv:           "GEMINI_API_KEY",
			CoordinatorModel:    "gemini-4-neon-high",
			CuratorModel:        "gemini-4-neon-medium",
			CoordinatorThinking: "high",
		},
		CLI: CLIConfig{
			Engine:           "agy",
			Binary:           "",
			AuthMode:         "oauth",
			Model:            "gemini-4-neon-xhigh",
			PermissionPolicy: "smart",
			Sandbox:          false,
		},
		Limits: LimitsConfig{
			ReadConcurrency:       6,
			WriteConcurrency:      2,
			MaxConcurrentSessions: 8,
			MaxDepth:              2,
		},
		Protected: []string{
			"internal/storage/migrations.go",
			".git/",
		},
		Server: ServerConfig{
			Listen:        "127.0.0.1:17890",
			WebDir:        "apps/web/dist",
			ArtifactDir:   ".local/artifacts",
			UploadDir:     ".local/uploads",
			CacheDir:      ".local/cache",
			SkillsDir:     "skills",
			WorktreeDir:   ".local/worktrees",
			PreviewListen: "127.0.0.1:17891",
		},
		Coordinator: CoordinatorConfig{BatchWindowMS: 250},
	}
}

func Load(path string) (Config, error) {
	cfg := Default()
	cfg.Path = path
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, err
	}
	cfg.Path = path
	// Normalize legacy provider names or empty defaults cleanly.
	switch cfg.Provider {
	case "agy", "claude", "codex", "gemini-cli", "gemini", "mock":
	default:
		cfg.Provider = "agy"
	}
	switch cfg.CLI.Engine {
	case "agy", "claude", "codex", "gemini-cli":
	default:
		cfg.CLI.Engine = "agy"
	}
	if cfg.CLI.AuthMode != "oauth" && cfg.CLI.AuthMode != "apikey" {
		cfg.CLI.AuthMode = "oauth"
	}
	if cfg.Gemini.APIKeyEnv == "" {
		cfg.Gemini.APIKeyEnv = "GEMINI_API_KEY"
	}
	if cfg.Gemini.CoordinatorModel == "" {
		cfg.Gemini.CoordinatorModel = "gemini-4-neon-high"
	}
	if cfg.Gemini.CuratorModel == "" {
		cfg.Gemini.CuratorModel = "gemini-4-neon-medium"
	}
	if cfg.Gemini.CoordinatorThinking == "" {
		cfg.Gemini.CoordinatorThinking = "high"
	}
	switch cfg.CLI.PermissionPolicy {
	case "smart", "auto", "yolo", "ask":
	default:
		cfg.CLI.PermissionPolicy = "smart"
	}
	if cfg.Server.WebDir == "" || strings.HasSuffix(filepath.ToSlash(cfg.Server.WebDir), "apps/web") {
		cfg.Server.WebDir = "apps/web/dist"
	}
	if cfg.Server.PreviewListen == "" {
		cfg.Server.PreviewListen = "127.0.0.1:17891"
	}
	if cfg.Server.CacheDir == "" {
		cfg.Server.CacheDir = ".local/cache"
	}
	if cfg.Limits.ReadConcurrency <= 0 {
		cfg.Limits.ReadConcurrency = 6
	}
	if cfg.Limits.WriteConcurrency <= 0 {
		cfg.Limits.WriteConcurrency = 2
	}
	if cfg.Coordinator.BatchWindowMS <= 0 {
		cfg.Coordinator.BatchWindowMS = 250
	}
	return cfg, nil
}

func (c *Config) Save() error {
	if c.Path == "" {
		return fmt.Errorf("未设置配置文件路径")
	}
	if err := os.MkdirAll(filepath.Dir(c.Path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(c.Path, raw, 0o600)
}

func (c Config) APIKey() string {
	if k := strings.TrimSpace(c.Gemini.APIKey); k != "" {
		return k
	}
	for _, env := range []string{c.Gemini.APIKeyEnv, "GEMINI_API_KEY", "GOOGLE_API_KEY"} {
		if strings.TrimSpace(env) == "" {
			continue
		}
		if k := strings.TrimSpace(os.Getenv(env)); k != "" {
			return k
		}
	}
	return ""
}

func (c *Config) Resolve(baseDir string) {
	resolve := func(p string) string {
		if p == "" || filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(baseDir, p)
	}
	c.Server.WebDir = resolve(c.Server.WebDir)
	c.Server.ArtifactDir = resolve(c.Server.ArtifactDir)
	c.Server.UploadDir = resolve(c.Server.UploadDir)
	c.Server.CacheDir = resolve(c.Server.CacheDir)
	c.Server.SkillsDir = resolve(c.Server.SkillsDir)
	c.Server.WorktreeDir = resolve(c.Server.WorktreeDir)
}
