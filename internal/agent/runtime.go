package agent

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"agu/internal/bus"
	"agu/internal/config"
	"agu/internal/domain"
	"agu/internal/executor"
	"agu/internal/nodes"
	"agu/internal/providers"
	"agu/internal/storage"
)

type CoordinatorState struct {
	Busy  bool      `json:"busy"`
	Phase string    `json:"phase,omitempty"` // thinking | reporting
	Label string    `json:"label,omitempty"`
	Since time.Time `json:"since,omitempty"`
}

type Runtime struct {
	store   *storage.Store
	hub     *bus.Hub
	nodeHub *nodes.Hub

	cfgMu sync.RWMutex
	cfg   config.Config
	prov  providers.Provider

	ctx    context.Context
	cancel context.CancelFunc
	wake   chan struct{}
	wg     sync.WaitGroup

	mu               sync.Mutex
	running          map[string]bool
	followupPending  map[string]bool
	cancelPending    map[string]bool
	interruptPending map[string]bool
	coordBusy        map[string]bool
	memBusy          map[string]bool
	coordState       map[string]CoordinatorState
	activeRuns       map[string]*activeSessionRun
	lastConsolidate  map[string]time.Time
	modelsCache      []providers.ModelOption
	modelsCacheAt    time.Time
	modelsRefreshing bool
}

func New(store *storage.Store, cfg config.Config, prov providers.Provider, hub *bus.Hub) *Runtime {
	ctx, cancel := context.WithCancel(context.Background())
	r := &Runtime{
		store:            store,
		cfg:              cfg,
		prov:             prov,
		hub:              hub,
		ctx:              ctx,
		cancel:           cancel,
		wake:             make(chan struct{}, 1),
		running:          map[string]bool{},
		followupPending:  map[string]bool{},
		cancelPending:    map[string]bool{},
		interruptPending: map[string]bool{},
		coordBusy:        map[string]bool{},
		memBusy:          map[string]bool{},
		coordState:       map[string]CoordinatorState{},
		activeRuns:       map[string]*activeSessionRun{},
		lastConsolidate:  map[string]time.Time{},
	}
	r.nodeHub = nodes.NewHub(nodes.HubHooks{
		OnNodeHello:      r.handleNodeHello,
		OnNodeDisconnect: r.handleNodeDisconnect,
	})
	return r
}

func (r *Runtime) NodeHub() *nodes.Hub {
	if r == nil {
		return nil
	}
	return r.nodeHub
}

func (r *Runtime) handleNodeHello(info nodes.OnlineNodeInfo) {
	enginesJSON := "[]"
	if len(info.Engines) > 0 {
		if b, err := json.Marshal(info.Engines); err == nil {
			enginesJSON = string(b)
		}
	}
	if err := r.store.UpdateNodeRuntime(r.ctx, info.NodeID, info.OS, info.Arch, info.Hostname, enginesJSON, info.DefaultEngine, info.WorkspaceRoot); err != nil {
		log.Printf("persist node hello %s: %v", info.NodeID, err)
	}
	if len(info.ProjectRoots) > 0 {
		projects, err := r.store.ListProjects(r.ctx)
		if err == nil {
			byID := make(map[string]string, len(projects)+1)
			byName := make(map[string]string, len(projects)+1)
			for _, p := range projects {
				byID[p.ID] = p.ID
				byName[strings.ToLower(strings.TrimSpace(p.Name))] = p.ID
			}
			if studio, serr := r.store.GetProject(r.ctx, domain.StudioProjectID); serr == nil {
				byID[studio.ID] = studio.ID
				byName[strings.ToLower(strings.TrimSpace(studio.Name))] = studio.ID
			}
			for rawKey, rawPath := range info.ProjectRoots {
				key := strings.TrimSpace(rawKey)
				rootPath := strings.TrimSpace(rawPath)
				if key == "" || rootPath == "" {
					continue
				}
				projID := byID[key]
				if projID == "" {
					projID = byName[strings.ToLower(key)]
				}
				if projID == "" {
					continue
				}
				if err := r.store.SetProjectNodeRoot(r.ctx, projID, info.NodeID, rootPath); err != nil {
					log.Printf("merge node root %s/%s: %v", info.NodeID, projID, err)
				}
			}
		}
	}
	r.BroadcastNodeUpdated(r.ctx, info.NodeID)
}

func (r *Runtime) handleNodeDisconnect(nodeID string) {
	_ = r.store.TouchNodeLastSeen(r.ctx, nodeID)
	r.BroadcastNodeUpdated(r.ctx, nodeID)
}

// BroadcastNodeUpdated pushes an ephemeral node.updated SSE notification across
// Studio HQ and all active projects so any open workbench tab refreshes node status.
func (r *Runtime) BroadcastNodeUpdated(ctx context.Context, nodeID string) {
	if r == nil || r.hub == nil {
		return
	}
	payload := map[string]string{"nodeId": nodeID}
	r.publishEphemeral(domain.StudioProjectID, "", "", "node.updated", payload)
	if r.store != nil {
		if projects, err := r.store.ListProjects(ctx); err == nil {
			for _, p := range projects {
				r.publishEphemeral(p.ID, "", "", "node.updated", payload)
			}
		}
	}
}

func (r *Runtime) CoordinatorStatus(projectID string) CoordinatorState {
	r.mu.Lock()
	st := r.coordState[projectID]
	r.mu.Unlock()
	return st
}

func (r *Runtime) setCoordinatorState(projectID string, st CoordinatorState) {
	r.mu.Lock()
	if st.Busy {
		if cur := r.coordState[projectID]; cur.Busy && st.Since.IsZero() {
			st.Since = cur.Since
		}
		if st.Since.IsZero() {
			st.Since = time.Now().UTC()
		}
		r.coordState[projectID] = st
	} else {
		delete(r.coordState, projectID)
	}
	r.mu.Unlock()
	r.publishEphemeral(projectID, "", "", "coordinator.status", st)
}

func (r *Runtime) Config() config.Config {
	r.cfgMu.RLock()
	defer r.cfgMu.RUnlock()
	return r.cfg
}

func (r *Runtime) Provider() providers.Provider {
	r.cfgMu.RLock()
	defer r.cfgMu.RUnlock()
	return r.prov
}

// UpdateConfig hot-applies new Gemini / Antigravity CLI settings and swaps the provider live.
func (r *Runtime) UpdateConfig(cfg config.Config) error {
	var nextProv providers.Provider
	switch cfg.Provider {
	case "mock":
		nextProv = providers.NewMock()
	case "agy":
		bin := ""
		if cfg.CLI.Engine == "agy" {
			bin = cfg.CLI.Binary
		}
		if _, err := providers.ResolveAgyBinary(bin); err != nil {
			return err
		}
		nextProv = providers.NewAgy(bin, cfg.Gemini.CoordinatorModel)
	case "claude":
		bin := ""
		if cfg.CLI.Engine == "claude" {
			bin = cfg.CLI.Binary
		}
		if _, err := providers.ResolveClaudeBinary(bin); err != nil {
			return err
		}
		nextProv = providers.NewClaudeCLI(bin, cfg.Gemini.CoordinatorModel)
	case "codex":
		bin := ""
		if cfg.CLI.Engine == "codex" {
			bin = cfg.CLI.Binary
		}
		if _, err := providers.ResolveCodexBinary(bin); err != nil {
			return err
		}
		nextProv = providers.NewCodexCLI(bin, cfg.Gemini.CoordinatorModel)
	case "gemini":
		if cfg.APIKey() == "" {
			return fmt.Errorf("切换到 Gemini Go SDK 模式需要先填写 GEMINI_API_KEY")
		}
		p, err := providers.NewGemini(r.ctx, cfg.APIKey())
		if err != nil {
			return err
		}
		nextProv = p
	default: // gemini-cli (BYOS OAuth subscription)
		bin := ""
		if cfg.CLI.Engine == "gemini-cli" {
			bin = cfg.CLI.Binary
		}
		nextProv = providers.NewGeminiCLI(bin, cfg.CLI.AuthMode, cfg.APIKey(), cfg.CLI.Model)
	}
	r.cfgMu.Lock()
	oldProv := r.prov
	r.cfg = cfg
	r.prov = nextProv
	r.cfgMu.Unlock()
	if closer, ok := oldProv.(io.Closer); ok && oldProv != nextProv {
		_ = closer.Close()
	}
	return nil
}

type SystemStatus struct {
	Provider           string                  `json:"provider"`
	CLIEngine          string                  `json:"cliEngine"`
	AgyAvailable       bool                    `json:"agyAvailable"`
	AgyResolvedPath    string                  `json:"agyResolvedPath,omitempty"`
	ClaudeAvailable    bool                    `json:"claudeAvailable"`
	ClaudeResolvedPath string                  `json:"claudeResolvedPath,omitempty"`
	CodexAvailable     bool                    `json:"codexAvailable"`
	CodexResolvedPath  string                  `json:"codexResolvedPath,omitempty"`
	APIKeyConfigured   bool                    `json:"apiKeyConfigured"`
	OAuthConfigured    bool                    `json:"oauthConfigured"`
	CLIAuthMode        string                  `json:"cliAuthMode"`
	CoordinatorModel   string                  `json:"coordinatorModel"`
	CuratorModel       string                  `json:"curatorModel"`
	CLIBinary          string                  `json:"cliBinary"`
	CLIAvailable       bool                    `json:"cliAvailable"`
	CLIResolvedPath    string                  `json:"cliResolvedPath,omitempty"`
	CLIFallbackNpx     bool                    `json:"cliFallbackNpx"`
	CLIModel           string                  `json:"cliModel,omitempty"`
	PermissionPolicy   string                  `json:"permissionPolicy"`
	ShowActivityTrace  bool                    `json:"showActivityTrace"`
	Engines            []executor.EngineStatus `json:"engines,omitempty"`
}

func DetectGeminiOAuth() bool {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return false
	}
	for _, rel := range []string{
		filepath.Join(".gemini", "oauth_creds.json"),
		filepath.Join(".gemini", "google_accounts.json"),
	} {
		if info, err := os.Stat(filepath.Join(home, rel)); err == nil && info.Size() > 2 {
			return true
		}
	}
	return false
}

// LocalEngines detects installed coding CLI engines on the Hub host using fast
// binary resolution paired with Runtime's non-blocking SWR model cache.
func (r *Runtime) LocalEngines(ctx context.Context) []executor.EngineStatus {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg := r.Config()
	var agyBin, claudeBin, codexBin, geminiBin string
	switch cfg.CLI.Engine {
	case executor.EngineAgy:
		agyBin = cfg.CLI.Binary
	case executor.EngineClaude:
		claudeBin = cfg.CLI.Binary
	case executor.EngineCodex:
		codexBin = cfg.CLI.Binary
	case executor.EngineGeminiCLI:
		geminiBin = cfg.CLI.Binary
	}
	// Avoid blocking HTTP status/node polling on slow `agy models` subprocesses;
	// Runtime's SWR cache fills live agy models in the background.
	probeCtx, cancel := context.WithCancel(ctx)
	cancel()
	engines := executor.DetectEnginesWithCodex(probeCtx, agyBin, claudeBin, codexBin, geminiBin)
	for i := range engines {
		if engines[i].Engine == executor.EngineAgy && engines[i].Available {
			engines[i].Models = r.ListModels(ctx)
		}
	}
	return engines
}

func toDomainEngines(in []executor.EngineStatus, includeResolvedPaths bool) []domain.EngineStatus {
	out := make([]domain.EngineStatus, 0, len(in))
	for _, e := range in {
		de := domain.EngineStatus{
			Engine:      e.Engine,
			Available:   e.Available,
			Binary:      e.Binary,
			FallbackNpx: e.FallbackNpx,
		}
		if includeResolvedPaths {
			de.ResolvedPath = e.ResolvedPath
		}
		if len(e.Models) > 0 {
			de.Models = make([]domain.ModelOption, len(e.Models))
			for j, m := range e.Models {
				de.Models[j] = domain.ModelOption{ID: m.ID, Name: m.Name}
			}
		}
		out = append(out, de)
	}
	return out
}

func (r *Runtime) LocalRunningTurns() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := 0
	for _, run := range r.activeRuns {
		if run != nil && (run.nodeID == "" || run.nodeID == domain.LocalNodeID) {
			count++
		}
	}
	return count
}

func (r *Runtime) LocalNodeInfo(ctx context.Context, includeResolvedPaths bool) domain.NodeInfo {
	cfg := r.Config()
	hostname, _ := os.Hostname()
	allowed := storage.NormalizeAllowedEngines(cfg.CLI.AllowedEngines)
	defEngine := cfg.CLI.Engine
	if defEngine == "" {
		defEngine = executor.EngineAgy
	}
	if len(allowed) > 0 && !containsStr(allowed, executor.NormalizeEngine(defEngine)) {
		defEngine = allowed[0]
	}
	return domain.NodeInfo{
		ID:             domain.LocalNodeID,
		Name:           "本机",
		IsLocal:        true,
		Online:         true,
		OS:             runtime.GOOS,
		Arch:           runtime.GOARCH,
		Hostname:       hostname,
		Engines:        toDomainEngines(r.LocalEngines(ctx), includeResolvedPaths),
		AllowedEngines: allowed,
		DefaultEngine:  defEngine,
		RunningTurns:   r.LocalRunningTurns(),
	}
}

func containsStr(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

func (r *Runtime) MergeRemoteNodeInfo(n domain.Node, includeResolvedPaths bool) domain.NodeInfo {
	created := n.CreatedAt
	allowed := storage.ParseAllowedEngines(n.AllowedEnginesJSON)
	info := domain.NodeInfo{
		ID:             n.ID,
		Name:           n.Name,
		IsLocal:        false,
		Online:         false,
		OS:             n.OS,
		Arch:           n.Arch,
		Hostname:       n.Hostname,
		Engines:        []domain.EngineStatus{},
		AllowedEngines: allowed,
		DefaultEngine:  n.DefaultEngine,
		WorkspaceRoot:  strings.TrimSpace(n.WorkspaceRoot),
		RunningTurns:   0,
		LastSeenAt:     n.LastSeenAt,
		CreatedAt:      &created,
	}
	if strings.TrimSpace(n.EnginesJSON) != "" {
		var parsed []domain.EngineStatus
		if json.Unmarshal([]byte(n.EnginesJSON), &parsed) == nil && parsed != nil {
			info.Engines = parsed
		}
	}
	if r.nodeHub != nil {
		if live, ok := r.nodeHub.GetOnline(n.ID); ok {
			info.Online = true
			if live.OS != "" {
				info.OS = live.OS
			}
			if live.Arch != "" {
				info.Arch = live.Arch
			}
			if live.Hostname != "" {
				info.Hostname = live.Hostname
			}
			info.RunningTurns = live.RunningTurns
			if !live.LastSeenAt.IsZero() {
				ts := live.LastSeenAt
				info.LastSeenAt = &ts
			}
			if len(live.Engines) > 0 {
				info.Engines = toDomainEngines(live.Engines, includeResolvedPaths)
			}
			if info.DefaultEngine == "" && live.DefaultEngine != "" {
				info.DefaultEngine = live.DefaultEngine
			}
			if info.WorkspaceRoot == "" && strings.TrimSpace(live.WorkspaceRoot) != "" {
				info.WorkspaceRoot = strings.TrimSpace(live.WorkspaceRoot)
			}
			if live.BinarySHA256 != "" {
				info.BinarySHA256 = live.BinarySHA256
				if meta := r.nodeHub.ResolveBinary(info.OS, info.Arch); meta.Available && meta.SHA256 != "" && !strings.EqualFold(meta.SHA256, live.BinarySHA256) {
					info.UpdateAvailable = true
				}
			}
		}
	}
	if !includeResolvedPaths {
		for i := range info.Engines {
			info.Engines[i].ResolvedPath = ""
		}
	}
	if len(info.AllowedEngines) > 0 {
		if info.DefaultEngine == "" || !containsStr(info.AllowedEngines, executor.NormalizeEngine(info.DefaultEngine)) {
			info.DefaultEngine = info.AllowedEngines[0]
		}
	} else {
		if info.DefaultEngine == "" {
			for _, e := range info.Engines {
				if e.Available {
					info.DefaultEngine = e.Engine
					break
				}
			}
		}
		if info.DefaultEngine == "" {
			info.DefaultEngine = executor.EngineAgy
		}
	}
	return info
}

// ListNodeInfos returns the built-in virtual "local" node first followed by all
// registered remote nodes merged with live NodeHub connection state.
func (r *Runtime) ListNodeInfos(ctx context.Context, includeResolvedPaths bool) ([]domain.NodeInfo, error) {
	out := []domain.NodeInfo{r.LocalNodeInfo(ctx, includeResolvedPaths)}
	dbNodes, err := r.store.ListNodes(ctx)
	if err != nil {
		return out, err
	}
	for _, n := range dbNodes {
		out = append(out, r.MergeRemoteNodeInfo(n, includeResolvedPaths))
	}
	return out, nil
}

// ResolveNodeID maps a user/coordinator-provided node ID or display name to a canonical node ID.
func (r *Runtime) ResolveNodeID(ctx context.Context, raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.EqualFold(s, domain.LocalNodeID) || s == "本机" || s == "本地" {
		return domain.LocalNodeID, nil
	}
	if n, err := r.store.GetNode(ctx, s); err == nil {
		return n.ID, nil
	}
	dbNodes, err := r.store.ListNodes(ctx)
	if err == nil {
		for _, n := range dbNodes {
			if strings.EqualFold(strings.TrimSpace(n.Name), s) || strings.EqualFold(strings.TrimSpace(n.Hostname), s) {
				return n.ID, nil
			}
		}
	}
	return "", fmt.Errorf("未找到执行节点「%s」", s)
}

// ResolveNodeAndEngine returns the effective (nodeID, nodeName, engine) for a thread.
func (r *Runtime) ResolveNodeAndEngine(ctx context.Context, t domain.Thread) (nodeID, nodeName, engine string) {
	nodeID = strings.TrimSpace(t.NodeID)
	if nodeID == "" {
		nodeID = domain.LocalNodeID
	}
	engine = strings.TrimSpace(t.Engine)
	if nodeID == domain.LocalNodeID {
		info := r.LocalNodeInfo(ctx, false)
		nodeName = "本机"
		if engine == "" {
			engine = info.DefaultEngine
		}
		return nodeID, nodeName, executor.NormalizeEngine(engine)
	}
	nodeName = nodeID
	if n, err := r.store.GetNode(ctx, nodeID); err == nil {
		info := r.MergeRemoteNodeInfo(n, false)
		if info.Name != "" {
			nodeName = info.Name
		}
		if engine == "" {
			engine = info.DefaultEngine
		}
	} else if r.nodeHub != nil {
		if live, ok := r.nodeHub.GetOnline(nodeID); ok {
			if live.Name != "" {
				nodeName = live.Name
			}
			if engine == "" {
				engine = live.DefaultEngine
			}
		}
	}
	return nodeID, nodeName, executor.NormalizeEngine(engine)
}

func sanitizeDirSegment(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r < 0x20 || r == 0x7f:
			continue
		case r == '<' || r == '>' || r == ':' || r == '"' || r == '/' || r == '\\' || r == '|' || r == '?' || r == '*':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	cleaned := strings.Trim(strings.TrimSpace(b.String()), ".")
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return ""
	}
	return cleaned
}

func baseSegmentCrossOS(rawPath string) string {
	s := strings.TrimSpace(rawPath)
	s = strings.TrimRight(s, `/\`)
	if s == "" {
		return ""
	}
	// Reject bare Windows drive like "C:" or "D:".
	if len(s) == 2 && s[1] == ':' {
		return ""
	}
	idxSlash := strings.LastIndexByte(s, '/')
	idxBack := strings.LastIndexByte(s, '\\')
	idx := idxSlash
	if idxBack > idx {
		idx = idxBack
	}
	if idx >= 0 {
		s = s[idx+1:]
	}
	return s
}

// ProjectFolderName returns a clean, cross-OS-safe directory name for a project when
// deriving its subdirectory under a remote node's default workspace root.
// It prefers the Hub root folder's basename (e.g. "F:\AI\YMXC" -> "YMXC") and falls
// back to the sanitized project name or project ID.
func ProjectFolderName(project domain.Project) string {
	if base := sanitizeDirSegment(baseSegmentCrossOS(project.Root)); base != "" {
		return base
	}
	if name := sanitizeDirSegment(project.Name); name != "" {
		return name
	}
	return sanitizeDirSegment(project.ID)
}

// DeriveNodeProjectDir joins a remote node's workspaceRoot with the project's folder name
// using the path separator appropriate for targetOS.
func DeriveNodeProjectDir(project domain.Project, workspaceRoot, targetOS string) string {
	base := strings.TrimSpace(workspaceRoot)
	if base == "" {
		return ""
	}
	folder := ProjectFolderName(project)
	if folder == "" {
		return ""
	}
	isWin := strings.EqualFold(strings.TrimSpace(targetOS), "windows") ||
		(strings.TrimSpace(targetOS) == "" && strings.Contains(base, `\`))
	if isWin {
		trimmed := strings.TrimRight(base, `/\`)
		if trimmed == "" {
			return `\` + folder
		}
		return trimmed + `\` + folder
	}
	trimmed := strings.TrimRight(base, `/\`)
	if trimmed == "" {
		return "/" + folder
	}
	return trimmed + "/" + folder
}

// ResolveProjectDirForNode returns the working directory for a project on nodeID.
// For remote nodes, an explicit entry in project_node_roots takes precedence; otherwise
// if the node has a configured WorkspaceRoot, a project subdirectory path is derived
// and autoDerived=true signals the remote agent to create it on demand.
func (r *Runtime) ResolveProjectDirForNode(ctx context.Context, project domain.Project, nodeID string) (dir string, autoDerived bool) {
	if nodeID == "" || nodeID == domain.LocalNodeID {
		return project.Root, false
	}
	if rootPath, _, _ := r.store.ProjectNodeRoot(ctx, project.ID, nodeID); strings.TrimSpace(rootPath) != "" {
		return strings.TrimSpace(rootPath), false
	}
	var wsRoot, targetOS string
	if n, err := r.store.GetNode(ctx, nodeID); err == nil {
		info := r.MergeRemoteNodeInfo(n, false)
		wsRoot = info.WorkspaceRoot
		targetOS = info.OS
	} else if r.nodeHub != nil {
		if live, ok := r.nodeHub.GetOnline(nodeID); ok {
			wsRoot = live.WorkspaceRoot
			targetOS = live.OS
		}
	}
	if strings.TrimSpace(wsRoot) != "" {
		if derived := DeriveNodeProjectDir(project, wsRoot, targetOS); derived != "" {
			return derived, true
		}
	}
	return "", false
}

func (r *Runtime) SystemStatus() SystemStatus {
	cfg := r.Config()
	prov := r.Provider()
	engines := r.LocalEngines(context.Background())
	st := SystemStatus{
		Provider:          prov.Name(),
		CLIEngine:         cfg.CLI.Engine,
		APIKeyConfigured:  cfg.APIKey() != "",
		OAuthConfigured:   DetectGeminiOAuth(),
		CLIAuthMode:       cfg.CLI.AuthMode,
		CoordinatorModel:  cfg.Gemini.CoordinatorModel,
		CuratorModel:      cfg.Gemini.CuratorModel,
		CLIBinary:         cfg.CLI.Binary,
		CLIModel:          cfg.CLI.Model,
		PermissionPolicy:  cfg.CLI.PermissionPolicy,
		ShowActivityTrace: cfg.CLI.ShowActivityTrace,
		Engines:           engines,
	}
	for _, e := range engines {
		switch e.Engine {
		case executor.EngineAgy:
			st.AgyAvailable = e.Available
			st.AgyResolvedPath = e.ResolvedPath
		case executor.EngineClaude:
			st.ClaudeAvailable = e.Available
			st.ClaudeResolvedPath = e.ResolvedPath
		case executor.EngineCodex:
			st.CodexAvailable = e.Available
			st.CodexResolvedPath = e.ResolvedPath
		case executor.EngineGeminiCLI:
			st.CLIAvailable = e.Available
			st.CLIResolvedPath = e.ResolvedPath
			st.CLIFallbackNpx = e.FallbackNpx
		}
	}
	return st
}

var fallbackModelOptions = []providers.ModelOption{
	{ID: "gemini-4-neon-xhigh", Name: "Gemini 4 Neon (XHigh)"},
	{ID: "gemini-4-neon-high", Name: "Gemini 4 Neon (High)"},
	{ID: "gemini-4-neon-medium", Name: "Gemini 4 Neon (Medium)"},
	{ID: "gemini-4-neon-low", Name: "Gemini 4 Neon (Low)"},
	{ID: "gemini-4-carbon-high", Name: "Gemini 4 Carbon (High)"},
	{ID: "gemini-4-carbon-medium", Name: "Gemini 4 Carbon (Medium)"},
	{ID: "gemini-4-carbon-low", Name: "Gemini 4 Carbon (Low)"},
	{ID: "gemini-4-hydrogen-xhigh", Name: "Gemini 4 Hydrogen (XHigh)"},
	{ID: "gemini-4-hydrogen-high", Name: "Gemini 4 Hydrogen (High)"},
	{ID: "gemini-4-hydrogen-medium", Name: "Gemini 4 Hydrogen (Medium)"},
	{ID: "gemini-4-hydrogen-low", Name: "Gemini 4 Hydrogen (Low)"},
	{ID: "claude-opus-5-5-high", Name: "Claude Opus 5.5 (High)"},
	{ID: "claude-opus-5-5-medium", Name: "Claude Opus 5.5 (Medium)"},
	{ID: "claude-opus-5-5-low", Name: "Claude Opus 5.5 (Low)"},
	{ID: "claude-sonnet-5-5-high", Name: "Claude Sonnet 5.5 (High)"},
	{ID: "claude-sonnet-5-5-medium", Name: "Claude Sonnet 5.5 (Medium)"},
	{ID: "claude-sonnet-5-5-low", Name: "Claude Sonnet 5.5 (Low)"},
}

func (r *Runtime) refreshModelsAsync() {
	r.mu.Lock()
	if r.modelsRefreshing {
		r.mu.Unlock()
		return
	}
	r.modelsRefreshing = true
	r.mu.Unlock()

	go func() {
		defer func() {
			r.mu.Lock()
			r.modelsRefreshing = false
			r.mu.Unlock()
		}()
		cfg := r.Config()
		if cfg.CLI.Engine != "agy" && cfg.Provider != "agy" {
			return
		}
		if list, err := providers.ListAgyModels(r.ctx, ""); err == nil && len(list) > 0 {
			r.mu.Lock()
			r.modelsCache = list
			r.modelsCacheAt = time.Now()
			r.mu.Unlock()
		}
	}()
}

// ListModels returns available models instantaneously from an in-memory SWR cache
// (refreshing from `agy models` asynchronously in the background) so settings and
// per-session model pickers never block on a 4-5s CLI subprocess call.
func (r *Runtime) ListModels(ctx context.Context, forceRefresh ...bool) []providers.ModelOption {
	force := len(forceRefresh) > 0 && forceRefresh[0]
	cfg := r.Config()
	if cfg.CLI.Engine == "agy" || cfg.Provider == "agy" {
		if force {
			if list, err := providers.ListAgyModels(ctx, ""); err == nil && len(list) > 0 {
				r.mu.Lock()
				r.modelsCache = list
				r.modelsCacheAt = time.Now()
				r.mu.Unlock()
				return append([]providers.ModelOption(nil), list...)
			}
		}
		r.mu.Lock()
		cached := r.modelsCache
		age := time.Since(r.modelsCacheAt)
		r.mu.Unlock()
		if len(cached) > 0 {
			if age > 15*time.Minute {
				r.refreshModelsAsync()
			}
			return append([]providers.ModelOption(nil), cached...)
		}
		// Cache cold: return instant fallback list right away and warm real `agy models` in background.
		r.refreshModelsAsync()
	}
	return append([]providers.ModelOption(nil), fallbackModelOptions...)
}

func (r *Runtime) Start() error {
	// Warm the live `agy models` cache in the background on startup so the first UI request is 0ms.
	r.refreshModelsAsync()
	_ = r.store.RecoverStaleRunningJobs(r.ctx)
	threads, err := r.store.RecoverInterrupted(r.ctx)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, threadID := range threads {
		t, err := r.store.GetThread(r.ctx, threadID)
		if err != nil || t.Kind != domain.ThreadSession {
			continue
		}
		seen[t.ID] = true
		_ = r.store.EnqueueJob(r.ctx, t.ProjectID, "session", t.ID, map[string]any{"recovered": true}, time.Second)
	}
	if queued, err := r.store.QueuedSessions(r.ctx); err == nil {
		for _, t := range queued {
			if seen[t.ID] {
				continue
			}
			if has, _ := r.store.HasPendingJob(r.ctx, t.ProjectID, "session", t.ID); has {
				continue
			}
			_ = r.store.EnqueueJob(r.ctx, t.ProjectID, "session", t.ID, map[string]any{}, time.Second)
		}
	}
	r.wg.Add(1)
	go r.jobLoop()
	r.Wake()
	return nil
}

func (r *Runtime) Close() {
	r.cancel()
	if r.nodeHub != nil {
		r.nodeHub.Close()
	}
	r.mu.Lock()
	for _, run := range r.activeRuns {
		if run.cancel != nil {
			run.cancel()
		}
	}
	r.mu.Unlock()
	r.wg.Wait()
	if closer, ok := r.Provider().(io.Closer); ok {
		_ = closer.Close()
	}
}

func (r *Runtime) Wake() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *Runtime) jobLoop() {
	defer r.wg.Done()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		jobs, err := r.store.LeaseJobs(r.ctx, 32)
		if err != nil {
			log.Printf("lease jobs: %v", err)
		}
		for _, job := range jobs {
			j := job
			switch j.Kind {
			case "coordinator":
				r.wg.Add(1)
				go func() {
					defer r.wg.Done()
					r.handleCoordinatorJob(j)
				}()
			case "coordinator_report":
				r.wg.Add(1)
				go func() {
					defer r.wg.Done()
					r.handleCoordinatorReportJob(j)
				}()
			case "session":
				r.wg.Add(1)
				go func() {
					defer r.wg.Done()
					r.handleSessionJob(j)
				}()
			case "consolidate":
				r.wg.Add(1)
				go func() {
					defer r.wg.Done()
					r.handleConsolidateJob(j)
				}()
			case "memory_sync":
				r.wg.Add(1)
				go func() {
					defer r.wg.Done()
					r.handleMemorySyncJob(j)
				}()
			default:
				_ = r.store.CompleteJob(r.ctx, j.ID)
			}
		}
		select {
		case <-r.ctx.Done():
			return
		case <-r.wake:
		case <-ticker.C:
		}
	}
}

func (r *Runtime) handleCoordinatorJob(job domain.Job) {
	r.mu.Lock()
	if r.coordBusy[job.ProjectID] {
		r.mu.Unlock()
		_ = r.store.CompleteJob(r.ctx, job.ID)
		_ = r.store.EnqueueJob(r.ctx, job.ProjectID, "coordinator", job.ProjectID, map[string]any{}, 300*time.Millisecond)
		return
	}
	r.coordBusy[job.ProjectID] = true
	r.mu.Unlock()
	r.setCoordinatorState(job.ProjectID, CoordinatorState{
		Busy:  true,
		Phase: "thinking",
		Label: "管家正在思考与安排…",
	})
	defer func() {
		r.mu.Lock()
		delete(r.coordBusy, job.ProjectID)
		r.mu.Unlock()
		r.setCoordinatorState(job.ProjectID, CoordinatorState{Busy: false})
	}()

	if err := r.runCoordinator(r.ctx, job.ProjectID); err != nil {
		log.Printf("coordinator %s: %v", job.ProjectID, err)
		_ = r.store.FailJob(r.ctx, job.ID, err.Error())
		if coord, err2 := r.store.CoordinatorThread(r.ctx, job.ProjectID); err2 == nil {
			msg, _ := r.store.AddMessage(r.ctx, storage.MessageInput{
				ProjectID: job.ProjectID, ThreadID: coord.ID, Role: "system", Kind: "note",
				Body: "协调器调用失败：" + err.Error(),
			})
			r.publishMessage(r.ctx, msg)
		}
		return
	}
	_ = r.store.CompleteJob(r.ctx, job.ID)
}

func (r *Runtime) handleCoordinatorReportJob(job domain.Job) {
	r.mu.Lock()
	if r.coordBusy[job.ProjectID] {
		r.mu.Unlock()
		_ = r.store.CompleteJob(r.ctx, job.ID)
		var payload map[string]any
		_ = json.Unmarshal([]byte(job.Payload), &payload)
		_ = r.store.EnqueueJob(r.ctx, job.ProjectID, "coordinator_report", job.Ref, payload, 400*time.Millisecond)
		return
	}
	r.coordBusy[job.ProjectID] = true
	r.mu.Unlock()
	var payload coordinatorReportPayload
	_ = json.Unmarshal([]byte(job.Payload), &payload)
	if payload.ThreadID == "" {
		payload.ThreadID = job.Ref
	}
	label := "管家正在整理进展汇报…"
	if th, err := r.store.GetThread(r.ctx, payload.ThreadID); err == nil && th.Title != "" {
		label = fmt.Sprintf("管家正在整理「%s」的进展汇报…", th.Title)
	}
	r.setCoordinatorState(job.ProjectID, CoordinatorState{
		Busy:  true,
		Phase: "reporting",
		Label: label,
	})
	defer func() {
		r.mu.Lock()
		delete(r.coordBusy, job.ProjectID)
		r.mu.Unlock()
		r.setCoordinatorState(job.ProjectID, CoordinatorState{Busy: false})
	}()

	if err := r.runCoordinatorReport(r.ctx, job.ProjectID, payload); err != nil {
		log.Printf("coordinator_report %s/%s: %v", job.ProjectID, payload.ThreadID, err)
	}
	_ = r.store.CompleteJob(r.ctx, job.ID)
}

func (r *Runtime) handleSessionJob(job domain.Job) {
	threadID := job.Ref
	var payload struct {
		Interrupted bool `json:"interrupted"`
		Recovered   bool `json:"recovered"`
	}
	_ = json.Unmarshal([]byte(job.Payload), &payload)

	maxConcurrent := r.Config().Limits.MaxConcurrentSessions
	if maxConcurrent <= 0 {
		maxConcurrent = 8
	}
	effectiveLimit := maxConcurrent

	r.mu.Lock()
	if r.running[threadID] {
		// Preserve queued Retry/Decide/follow-up intent instead of silently dropping the job.
		r.followupPending[threadID] = true
		if payload.Interrupted {
			r.interruptPending[threadID] = true
		}
		r.mu.Unlock()
		_ = r.store.CompleteJob(r.ctx, job.ID)
		return
	}
	if len(r.running) >= effectiveLimit {
		r.mu.Unlock()
		_ = r.store.CompleteJob(r.ctx, job.ID)
		_ = r.store.EnqueueJob(r.ctx, job.ProjectID, "session", threadID, map[string]any{
			"interrupted": payload.Interrupted,
			"recovered":   payload.Recovered,
		}, 2500*time.Millisecond)
		return
	}
	r.running[threadID] = true
	delete(r.followupPending, threadID)
	delete(r.cancelPending, threadID)
	delete(r.interruptPending, threadID)
	r.mu.Unlock()

	requeue, nextInterrupted, err := r.runSession(r.ctx, threadID, payload.Interrupted, payload.Recovered)

	r.mu.Lock()
	pendingFollowup := r.followupPending[threadID]
	pendingInterrupt := r.interruptPending[threadID]
	wasCancelled := r.cancelPending[threadID]
	delete(r.running, threadID)
	delete(r.followupPending, threadID)
	delete(r.cancelPending, threadID)
	delete(r.interruptPending, threadID)
	r.mu.Unlock()

	if !wasCancelled && (pendingFollowup || pendingInterrupt) {
		requeue = true
		if pendingInterrupt {
			nextInterrupted = true
		}
	}

	if err != nil {
		log.Printf("session %s: %v", threadID, err)
		_ = r.store.FailJob(r.ctx, job.ID, err.Error())
		r.Wake()
		return
	}
	_ = r.store.CompleteJob(r.ctx, job.ID)

	if requeue {
		ev, _ := r.store.SetThreadStatus(r.ctx, threadID, domain.StatusQueued)
		r.publishEvent(ev)
		_ = r.store.EnqueueJob(r.ctx, job.ProjectID, "session", threadID, map[string]any{"interrupted": nextInterrupted}, 0)
	}
	r.Wake()
}

// SubmitUserMessage appends a user message to either the coordinator (threadID=="")
// or a specific work session and wakes the appropriate handler.
func (r *Runtime) SubmitUserMessage(ctx context.Context, projectID, threadID, body, role, opID, attachments string, authorName ...string) (domain.Message, error) {
	author := ""
	if len(authorName) > 0 {
		author = strings.TrimSpace(authorName[0])
	}
	return r.submitMessageWithRefs(ctx, projectID, threadID, body, role, opID, attachments, "[]", author, false)
}

// SubmitThreadMessage appends a user message to a work session with optional immediate
// mid-run interruption so the agent immediately switches to the new steering instruction.
func (r *Runtime) SubmitThreadMessage(ctx context.Context, projectID, threadID, body, opID, attachments, authorName string, interrupt bool) (domain.Message, error) {
	return r.submitMessageWithRefs(ctx, projectID, threadID, body, "user", opID, attachments, "[]", strings.TrimSpace(authorName), interrupt)
}

// ForwardToSession relays a message from the coordinator into an existing work session,
// tagging refs=["coordinator"] so the session UI renders it as a subtle collapsible relay note.
func (r *Runtime) ForwardToSession(ctx context.Context, projectID, threadID, body, attachments string) (domain.Message, error) {
	return r.submitMessageWithRefs(ctx, projectID, threadID, body, "user", "", attachments, `["coordinator"]`, "", false)
}

func (r *Runtime) submitMessageWithRefs(ctx context.Context, projectID, threadID, body, role, opID, attachments, refs, authorName string, interrupt bool) (domain.Message, error) {
	if role == "" {
		role = "user"
	}
	if attachments == "" {
		attachments = "[]"
	}
	if refs == "" {
		refs = "[]"
	}
	var target domain.Thread
	var err error
	if threadID == "" {
		target, err = r.store.CoordinatorThread(ctx, projectID)
	} else {
		target, err = r.store.GetThread(ctx, threadID)
	}
	if err != nil {
		return domain.Message{}, err
	}
	msg, inserted, err := r.store.AddMessageOnce(ctx, storage.MessageInput{
		ProjectID: projectID, ThreadID: target.ID, Role: role, Kind: "chat",
		Body: body, Refs: refs, Attachments: attachments, AuthorName: authorName, OperationKey: opID,
	})
	if err != nil {
		return domain.Message{}, err
	}
	if !inserted {
		return msg, nil
	}
	r.publishMessage(ctx, msg)

	if target.Kind == domain.ThreadCoordinator {
		r.setCoordinatorState(projectID, CoordinatorState{
			Busy:  true,
			Phase: "thinking",
			Label: "管家正在理解你的需求…",
			Since: time.Now().UTC(),
		})
		delay := time.Duration(r.Config().Coordinator.BatchWindowMS) * time.Millisecond
		// Check only 'pending' jobs (not 'running') so messages sent while the coordinator
		// is currently thinking queue a follow-up turn instead of being silently dropped.
		if has, _ := r.store.HasQueuedPendingJob(ctx, projectID, "coordinator", projectID); !has {
			_ = r.store.EnqueueJob(ctx, projectID, "coordinator", projectID, map[string]any{}, delay)
		}
		r.Wake()
		return msg, nil
	}

	// User sent a message directly to a work session: supersede open decision cards & wake it.
	_ = r.store.SupersedePendingDecisions(ctx, target.ID)
	if target.Resolution == domain.ResolutionResolved {
		ev, _ := r.store.SetResolution(ctx, target.ID, domain.ResolutionOpen)
		r.publishEvent(ev)
	}
	r.mu.Lock()
	busy := r.running[target.ID]
	run := r.activeRuns[target.ID]
	if busy {
		r.followupPending[target.ID] = true
		if interrupt {
			r.interruptPending[target.ID] = true
		}
	}
	r.mu.Unlock()
	if !busy {
		ev, _ := r.store.SetThreadStatus(ctx, target.ID, domain.StatusQueued)
		r.publishEvent(ev)
		_ = r.store.EnqueueJob(ctx, projectID, "session", target.ID, map[string]any{"interrupted": interrupt}, 0)
		r.Wake()
	} else if interrupt {
		_ = r.store.CancelPendingPermissions(ctx, target.ID)
		if run != nil {
			run.interruptedForFollowup.Store(true)
			r.cancelActiveRun(run)
		}
	}
	return msg, nil
}

// CreateSessionOptions specifies target node, engine, and model for a new session.
type CreateSessionOptions struct {
	ProjectID     string
	ParentID      string
	Title         string
	Brief         string
	Mode          string
	ForceWorktree bool
	Attachments   string
	NodeID        string
	Engine        string
	Model         string
}

// CreateSession opens a new work/readonly/verify session and queues its first turn.
func (r *Runtime) CreateSession(ctx context.Context, projectID, parentID, title, brief, mode string, forceWorktree bool, attachments string, modelOverride ...string) (domain.Thread, error) {
	model := ""
	if len(modelOverride) > 0 {
		model = strings.TrimSpace(modelOverride[0])
	}
	return r.CreateSessionWithOptions(ctx, CreateSessionOptions{
		ProjectID:     projectID,
		ParentID:      parentID,
		Title:         title,
		Brief:         brief,
		Mode:          mode,
		ForceWorktree: forceWorktree,
		Attachments:   attachments,
		Model:         model,
	})
}

// ValidateNodeEngine verifies that engine (when non-empty) is permitted by nodeID's
// configured allowedEngines allowlist. An empty allowlist permits all valid engines.
func (r *Runtime) ValidateNodeEngine(ctx context.Context, nodeID, engine string) error {
	eng := strings.TrimSpace(engine)
	if eng == "" {
		return nil
	}
	norm := executor.NormalizeEngine(eng)
	id := strings.TrimSpace(nodeID)
	if id == "" {
		id = domain.LocalNodeID
	}
	var info domain.NodeInfo
	if id == domain.LocalNodeID {
		info = r.LocalNodeInfo(ctx, false)
	} else {
		n, err := r.store.GetNode(ctx, id)
		if err != nil {
			return fmt.Errorf("未找到执行节点「%s」", id)
		}
		info = r.MergeRemoteNodeInfo(n, false)
	}
	if len(info.AllowedEngines) > 0 && !containsStr(info.AllowedEngines, norm) {
		return fmt.Errorf("节点「%s」已限制仅允许使用：%s，不能选择 %s", info.Name, strings.Join(info.AllowedEngines, " / "), norm)
	}
	return nil
}

// CreateSessionWithOptions opens a new work/readonly/verify session targeted at a
// specific node and engine, then queues its first turn.
func (r *Runtime) CreateSessionWithOptions(ctx context.Context, opts CreateSessionOptions) (domain.Thread, error) {
	mode := opts.Mode
	if mode == "" {
		mode = domain.ModeWork
	}
	attachments := opts.Attachments
	if attachments == "" {
		attachments = "[]"
	}
	project, err := r.store.GetProject(ctx, opts.ProjectID)
	if err != nil {
		return domain.Thread{}, err
	}
	nodeID, err := r.ResolveNodeID(ctx, opts.NodeID)
	if err != nil {
		return domain.Thread{}, err
	}
	engine := strings.TrimSpace(opts.Engine)
	if engine != "" {
		engine = executor.NormalizeEngine(engine)
		switch engine {
		case executor.EngineAgy, executor.EngineClaude, executor.EngineCodex, executor.EngineGeminiCLI:
		default:
			return domain.Thread{}, fmt.Errorf("不支持的执行引擎：%s", opts.Engine)
		}
		if err := r.ValidateNodeEngine(ctx, nodeID, engine); err != nil {
			return domain.Thread{}, err
		}
	}
	th, err := r.store.CreateThreadWithTarget(ctx, project.ID, domain.ThreadSession, opts.ParentID, opts.Title, mode, nodeID, engine, strings.TrimSpace(opts.Model))
	if err != nil {
		return domain.Thread{}, err
	}
	r.emit(ctx, project.ID, th.ID, "", "thread.created", th)

	msg, err := r.store.AddMessage(ctx, storage.MessageInput{
		ProjectID: project.ID, ThreadID: th.ID, Role: "user", Kind: "chat",
		Body: opts.Brief, Attachments: attachments,
	})
	if err != nil {
		return th, err
	}
	r.publishMessage(ctx, msg)
	_ = r.store.EnqueueJob(ctx, project.ID, "session", th.ID, map[string]any{}, 0)
	r.Wake()
	return th, nil
}

// SpawnVerify starts an independent read-only verification session targeting an
// existing session on the same node & engine.
func (r *Runtime) SpawnVerify(ctx context.Context, targetThreadID, criteria string) (domain.Thread, error) {
	target, err := r.store.GetThread(ctx, targetThreadID)
	if err != nil {
		return domain.Thread{}, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "请对会话「%s」的改动执行独立全量验收（只读，不修改源码）。\n", target.Title)
	if strings.TrimSpace(criteria) != "" {
		fmt.Fprintf(&b, "重点验收标准：%s\n", criteria)
	}
	if msgs, _ := r.store.ListMessages(ctx, target.ID, 6); len(msgs) > 0 {
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Role == "assistant" && strings.TrimSpace(msgs[i].Body) != "" {
				fmt.Fprintf(&b, "\n实现会话提交的报告摘要：\n%s\n", clip(msgs[i].Body, 1200))
				break
			}
		}
	}
	title := "验收：" + clip(target.Title, 18)
	return r.CreateSessionWithOptions(ctx, CreateSessionOptions{
		ProjectID:   target.ProjectID,
		ParentID:    target.ID,
		Title:       title,
		Brief:       b.String(),
		Mode:        domain.ModeVerify,
		Attachments: "[]",
		NodeID:      target.NodeID,
		Engine:      target.Engine,
		Model:       target.Model,
	})
}

func (r *Runtime) Decide(ctx context.Context, threadID, decisionID, optionID string) error {
	dec, err := r.store.Decide(ctx, threadID, decisionID, optionID)
	if err != nil {
		return err
	}
	var opts []domain.DecisionOption
	_ = json.Unmarshal([]byte(dec.Options), &opts)
	label := optionID
	for _, o := range opts {
		if o.ID == optionID {
			label = o.Label
			break
		}
	}
	r.emit(ctx, dec.ProjectID, threadID, "", "decision.chosen", map[string]any{
		"decisionId": decisionID, "optionId": optionID, "label": label,
	})
	msg, err := r.store.AddMessage(ctx, storage.MessageInput{
		ProjectID: dec.ProjectID, ThreadID: threadID, Role: "user", Kind: "chat",
		Body: "选择：" + label,
	})
	if err == nil {
		r.publishMessage(ctx, msg)
	}
	ev, _ := r.store.SetThreadStatus(ctx, threadID, domain.StatusQueued)
	r.publishEvent(ev)
	_ = r.store.EnqueueJob(ctx, dec.ProjectID, "session", threadID, map[string]any{}, 0)
	r.Wake()
	return nil
}

func (r *Runtime) DecidePermission(ctx context.Context, permissionID, optionID string) (domain.Permission, error) {
	perm, ev, err := r.store.DecidePermission(ctx, permissionID, optionID)
	if err != nil {
		return perm, err
	}
	r.publishEvent(ev)
	r.signalPermChan(perm.ThreadID, perm.ID, optionID)
	return perm, nil
}

func (r *Runtime) CancelThread(ctx context.Context, threadID string) error {
	r.mu.Lock()
	if r.running[threadID] {
		r.cancelPending[threadID] = true
		delete(r.followupPending, threadID)
		delete(r.interruptPending, threadID)
	}
	run := r.activeRuns[threadID]
	r.mu.Unlock()
	if run != nil {
		run.interruptedForFollowup.Store(false)
		r.cancelActiveRun(run)
	}
	_ = r.store.DeletePendingSessionJobs(ctx, threadID)
	_ = r.store.CancelPendingPermissions(ctx, threadID)
	_ = r.store.FinishRunningActivities(ctx, threadID, "error")
	ev, err := r.store.SetThreadStatus(ctx, threadID, domain.StatusCancelled)
	if err != nil {
		return err
	}
	r.publishEvent(ev)
	return nil
}

// InterruptThread immediately stops the currently running turn and re-queues the
// session to process queued follow-up user messages without requiring a manual retry.
func (r *Runtime) InterruptThread(ctx context.Context, threadID string) error {
	r.mu.Lock()
	busy := r.running[threadID]
	run := r.activeRuns[threadID]
	if busy {
		r.followupPending[threadID] = true
		r.interruptPending[threadID] = true
	}
	r.mu.Unlock()
	if !busy {
		return r.RetryThread(ctx, threadID)
	}
	_ = r.store.CancelPendingPermissions(ctx, threadID)
	if run != nil {
		run.interruptedForFollowup.Store(true)
		r.cancelActiveRun(run)
	}
	return nil
}

func (r *Runtime) RetryThread(ctx context.Context, threadID string) error {
	t, err := r.store.GetThread(ctx, threadID)
	if err != nil {
		return err
	}
	ev, err := r.store.SetThreadStatus(ctx, threadID, domain.StatusQueued)
	if err != nil {
		return err
	}
	r.publishEvent(ev)
	_ = r.store.EnqueueJob(ctx, t.ProjectID, "session", threadID, map[string]any{}, 0)
	r.Wake()
	return nil
}

func (r *Runtime) ResolveThread(ctx context.Context, threadID string) error {
	ev, err := r.store.SetResolution(ctx, threadID, domain.ResolutionResolved)
	if err != nil {
		return err
	}
	r.publishEvent(ev)
	return nil
}

func (r *Runtime) ReopenThread(ctx context.Context, threadID string) error {
	ev, err := r.store.SetResolution(ctx, threadID, domain.ResolutionOpen)
	if err != nil {
		return err
	}
	r.publishEvent(ev)
	return nil
}

// DeleteProject stops any in-flight sessions belonging to the project and removes its
// workbench metadata (threads, messages, artifacts, memories, jobs) without touching files on disk.
func (r *Runtime) DeleteProject(ctx context.Context, projectID string) error {
	if threads, err := r.store.ListThreads(ctx, projectID, true); err == nil {
		for _, th := range threads {
			r.mu.Lock()
			if r.running[th.ID] {
				r.cancelPending[th.ID] = true
				delete(r.followupPending, th.ID)
				delete(r.interruptPending, th.ID)
			}
			run := r.activeRuns[th.ID]
			r.mu.Unlock()
			if run != nil {
				if c, sid := run.getClientSession(); c != nil && sid != "" {
					_ = c.Cancel(sid)
				}
				if run.cancel != nil {
					run.cancel()
				}
			}
		}
	}
	r.mu.Lock()
	delete(r.coordState, projectID)
	r.mu.Unlock()
	if err := r.store.DeleteProject(ctx, projectID); err != nil {
		return err
	}
	// Clean up project-scoped artifact and upload blobs from AGU's data dir (never touches project.Root).
	cfg := r.Config()
	if strings.TrimSpace(cfg.Server.ArtifactDir) != "" && projectID != "" {
		_ = os.RemoveAll(filepath.Join(cfg.Server.ArtifactDir, projectID))
	}
	if strings.TrimSpace(cfg.Server.UploadDir) != "" && projectID != "" {
		_ = os.RemoveAll(filepath.Join(cfg.Server.UploadDir, projectID))
	}
	return nil
}

func detectArtifactKind(name, ext string) string {
	e := strings.ToLower(strings.TrimSpace(ext))
	if e == "" {
		e = strings.ToLower(filepath.Ext(strings.TrimSpace(name)))
	}
	switch e {
	case ".html", ".htm":
		return "html"
	case ".md", ".markdown":
		return "markdown"
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".svg", ".bmp", ".ico":
		return "image"
	case ".mp3", ".wav", ".ogg", ".m4a", ".flac", ".aac":
		return "audio"
	case ".mp4", ".webm", ".mov":
		return "video"
	case ".diff", ".patch":
		return "diff"
	default:
		return "file"
	}
}

func formatArtifactReply(art domain.Artifact, ver int, size int64) string {
	sz := formatByteSize(size)
	switch art.Kind {
	case "image":
		return fmt.Sprintf("已上传图片「%s」（v%d，%s），局域网与公网手机均可直接预览。正文请直接贴：![%s](/api/artifacts/%s/raw) 或链接 [%s](agu-artifact://%s)",
			art.Name, ver, sz, art.Name, art.ID, art.Name, art.ID)
	case "html":
		return fmt.Sprintf("已上传网页「%s」（v%d，%s），局域网与公网手机均可直接点开试玩。正文请直接贴：[%s](agu-artifact://%s)（直链：/api/artifacts/%s/preview）",
			art.Name, ver, sz, art.Name, art.ID, art.ID)
	case "audio", "video":
		return fmt.Sprintf("已上传媒体「%s」（v%d，%s），局域网与公网手机均可在线播放或下载。正文请直接贴：[%s](agu-artifact://%s)（直链：/api/artifacts/%s/raw）",
			art.Name, ver, sz, art.Name, art.ID, art.ID)
	default:
		return fmt.Sprintf("已上传文件「%s」（v%d，%s），局域网与公网手机均可直接查看或下载。正文请直接贴：[%s](agu-artifact://%s)（下载直链：/api/artifacts/%s/raw?download=1）",
			art.Name, ver, sz, art.Name, art.ID, art.ID)
	}
}

func (r *Runtime) PublishArtifact(ctx context.Context, threadID, kind, name, content string) (string, error) {
	if strings.TrimSpace(kind) == "" {
		kind = detectArtifactKind(name, "")
	}
	art, ver, err := r.publishArtifactRecord(ctx, threadID, kind, name, content)
	if err != nil {
		return "", err
	}
	return formatArtifactReply(art, ver, int64(len(content))), nil
}

// IsValidModelName validates that a model identifier is empty or uses only safe characters,
// preventing shell/batch metacharacter injection when passed to CLI flags on Windows/Unix.
func IsValidModelName(model string) bool {
	m := strings.TrimSpace(model)
	if m == "" {
		return true
	}
	if len(m) > 120 {
		return false
	}
	for i := 0; i < len(m); i++ {
		c := m[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if i > 0 {
			ok = ok || c == '.' || c == '_' || c == ':' || c == '/' || c == '-' || c == '@'
		}
		if !ok {
			return false
		}
	}
	return true
}

func isWithinCanonicalDir(realRoot, realTarget string) (string, bool) {
	if realRoot == "" || realTarget == "" {
		return "", false
	}
	if os.PathSeparator == '\\' {
		lowRoot := strings.ToLower(realRoot)
		lowTarget := strings.ToLower(realTarget)
		prefix := lowRoot
		if !strings.HasSuffix(prefix, `\`) {
			prefix += `\`
		}
		if !strings.HasPrefix(lowTarget, prefix) {
			return "", false
		}
		rel := filepath.ToSlash(filepath.Clean(realTarget[len(prefix):]))
		if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
			return "", false
		}
		return rel, true
	}
	rel, err := filepath.Rel(realRoot, realTarget)
	if err != nil {
		return "", false
	}
	clean := filepath.ToSlash(filepath.Clean(rel))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", false
	}
	return clean, true
}

func (r *Runtime) validateArtifactSourcePath(t domain.Thread, project domain.Project, absSrc string) (string, error) {
	realSrc, err := filepath.EvalSymlinks(absSrc)
	if err != nil {
		return "", fmt.Errorf("找不到要上传的文件 %s：%w", absSrc, err)
	}
	realSrc, err = filepath.Abs(realSrc)
	if err != nil {
		return "", fmt.Errorf("无效的文件路径：%w", err)
	}
	cfg := r.Config()

	// Always allow project-scoped uploads directory explicitly (it lives under .local/uploads/<projectID>).
	if strings.TrimSpace(cfg.Server.UploadDir) != "" {
		projUploadDir := filepath.Join(cfg.Server.UploadDir, t.ProjectID)
		if realUpload, err := filepath.EvalSymlinks(projUploadDir); err == nil {
			if realUpload, err = filepath.Abs(realUpload); err == nil {
				if _, ok := isWithinCanonicalDir(realUpload, realSrc); ok {
					return realSrc, nil
				}
			}
		}
	}

	// Never allow reading AGU's own runtime data directories/files (DB, settings, token, other projects' uploads/artifacts).
	realProjRoot, _ := filepath.EvalSymlinks(project.Root)
	if realProjRoot != "" {
		realProjRoot, _ = filepath.Abs(realProjRoot)
	}
	denyDirs := []string{}
	if strings.TrimSpace(cfg.Path) != "" {
		cfgDir := filepath.Dir(cfg.Path)
		if realCfgDir, err := filepath.EvalSymlinks(cfgDir); err == nil {
			if realCfgDir, err = filepath.Abs(realCfgDir); err == nil {
				// Only deny cfgDir wholesale if it isn't an ancestor of project.Root (e.g. .local/ is safe to deny).
				if _, projInCfg := isWithinCanonicalDir(realCfgDir, realProjRoot); !projInCfg && !strings.EqualFold(realCfgDir, realProjRoot) {
					denyDirs = append(denyDirs, realCfgDir)
				}
			}
		}
		if realCfgFile, err := filepath.EvalSymlinks(cfg.Path); err == nil && strings.EqualFold(realCfgFile, realSrc) {
			return "", fmt.Errorf("安全限制：禁止上传 AGU 配置文件")
		}
	}
	if strings.TrimSpace(cfg.Server.ArtifactDir) != "" {
		denyDirs = append(denyDirs, cfg.Server.ArtifactDir)
	}
	if strings.TrimSpace(cfg.Server.UploadDir) != "" {
		denyDirs = append(denyDirs, cfg.Server.UploadDir)
	}
	if strings.TrimSpace(cfg.Server.CacheDir) != "" {
		denyDirs = append(denyDirs, cfg.Server.CacheDir)
	}
	for _, d := range denyDirs {
		if strings.TrimSpace(d) == "" {
			continue
		}
		if realD, err := filepath.EvalSymlinks(d); err == nil {
			if realD, err = filepath.Abs(realD); err == nil {
				if _, inside := isWithinCanonicalDir(realD, realSrc); inside {
					return "", fmt.Errorf("安全限制：禁止上传 AGU 内部数据目录文件")
				}
			}
		}
	}

	allowedRoots := []string{}
	if strings.TrimSpace(project.Root) != "" {
		allowedRoots = append(allowedRoots, project.Root)
	}
	if strings.TrimSpace(t.WorkspaceRef) != "" {
		allowedRoots = append(allowedRoots, t.WorkspaceRef)
	}
	if sid := strings.TrimSpace(t.CLISessionID); sid != "" && !strings.ContainsAny(sid, `/\..`) {
		if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
			allowedRoots = append(allowedRoots,
				filepath.Join(home, ".gemini", "antigravity-cli", "brain", sid),
				filepath.Join(home, ".gemini", "antigravity", "brain", sid),
			)
		}
	}

	for _, root := range allowedRoots {
		realRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		realRoot, err = filepath.Abs(realRoot)
		if err != nil {
			continue
		}
		if rel, ok := isWithinCanonicalDir(realRoot, realSrc); ok {
			if hasHiddenSensitiveSegment(rel) {
				return "", fmt.Errorf("安全限制：禁止上传 .git 或 .local 目录下的文件")
			}
			lowRel := strings.ToLower(rel)
			if strings.HasPrefix(lowRel, ".system_generated/") || strings.HasPrefix(lowRel, ".user_uploaded/") || strings.HasSuffix(lowRel, ".metadata.json") {
				return "", fmt.Errorf("安全限制：禁止上传内部日志或元数据文件")
			}
			return realSrc, nil
		}
	}
	return "", fmt.Errorf("安全限制：只能上传当前项目目录、工作树或本会话产物目录内的文件")
}

// PublishArtifactFile uploads a single local file (HTML, image, audio, video, markdown, APK, ZIP, etc.)
// into AGU's artifact store so remote/mobile clients can preview or download it directly over HTTP(S).
func (r *Runtime) PublishArtifactFile(ctx context.Context, threadID, rawPath, name, kind string) (string, error) {
	t, err := r.store.GetThread(ctx, threadID)
	if err != nil {
		return "", err
	}
	project, err := r.store.GetProject(ctx, t.ProjectID)
	if err != nil {
		return "", err
	}
	p := strings.TrimSpace(rawPath)
	if strings.HasPrefix(strings.ToLower(p), "file:///") {
		p = p[len("file:///"):]
		if len(p) >= 2 && p[1] != ':' && !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
	} else if strings.HasPrefix(strings.ToLower(p), "file://") {
		p = p[len("file://"):]
	}
	p = filepath.Clean(filepath.FromSlash(p))
	baseDir := strings.TrimSpace(project.Root)
	if t.ExecMode == "worktree" && strings.TrimSpace(t.WorkspaceRef) != "" {
		baseDir = strings.TrimSpace(t.WorkspaceRef)
	}
	if !filepath.IsAbs(p) && baseDir != "" {
		p = filepath.Join(baseDir, p)
	}
	absSrc, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("无效的文件路径：%w", err)
	}
	realSrc, err := r.validateArtifactSourcePath(t, project, absSrc)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(realSrc)
	if err != nil {
		return "", fmt.Errorf("找不到要上传的文件 %s：%w", realSrc, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("agu_publish_artifact 仅支持上传单个文件，不能传目录：%s", realSrc)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("agu_publish_artifact 仅支持上传普通文件：%s", realSrc)
	}
	const maxArtifactBytes = 256 << 20 // 256 MB
	if info.Size() <= 0 {
		return "", fmt.Errorf("文件为空，无法上传：%s", realSrc)
	}
	if info.Size() > maxArtifactBytes {
		return "", fmt.Errorf("文件过大（%s），单文件上传上限为 256 MB", formatByteSize(info.Size()))
	}

	displayName := strings.TrimSpace(name)
	if displayName == "" {
		displayName = filepath.Base(realSrc)
	}
	ext := strings.ToLower(filepath.Ext(realSrc))
	if ext == "" {
		ext = strings.ToLower(filepath.Ext(displayName))
	}
	resolvedKind := strings.TrimSpace(kind)
	if resolvedKind == "" {
		resolvedKind = detectArtifactKind(displayName, ext)
	}
	if ext == "" {
		switch resolvedKind {
		case "html":
			ext = ".html"
		case "markdown":
			ext = ".md"
		case "diff":
			ext = ".diff"
		default:
			ext = ".bin"
		}
	}

	dstDir := filepath.Join(r.Config().Server.ArtifactDir, t.ProjectID)
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return "", err
	}
	srcFile, err := os.Open(realSrc)
	if err != nil {
		return "", err
	}
	defer srcFile.Close()

	tmpFile, err := os.CreateTemp(dstDir, "upload-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(tmpFile, hasher), io.LimitReader(srcFile, maxArtifactBytes+1))
	if closeErr := tmpFile.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", fmt.Errorf("复制上传文件失败：%w", err)
	}
	if written <= 0 {
		return "", fmt.Errorf("文件为空，无法上传：%s", realSrc)
	}
	if written > maxArtifactBytes {
		return "", fmt.Errorf("文件过大，单文件上传上限为 256 MB")
	}

	rel := filepath.Join(t.ProjectID, hex.EncodeToString(hasher.Sum(nil))+ext)
	finalAbs := filepath.Join(r.Config().Server.ArtifactDir, rel)
	if _, statErr := os.Stat(finalAbs); statErr == nil {
		// Identical content blob already exists; remove temp copy cleanly.
		_ = os.Remove(tmpPath)
		cleanupTmp = false
	} else {
		if err := os.Rename(tmpPath, finalAbs); err != nil {
			if st, serr := os.Stat(finalAbs); serr == nil && st.Size() == written {
				_ = os.Remove(tmpPath)
				cleanupTmp = false
			} else {
				return "", fmt.Errorf("保存上传文件失败：%w", err)
			}
		} else {
			cleanupTmp = false
		}
	}

	art, ver, err := r.store.PublishArtifact(ctx, t.ProjectID, threadID, resolvedKind, displayName, filepath.ToSlash(rel))
	if err != nil {
		return "", err
	}
	r.emit(ctx, t.ProjectID, threadID, "", "artifact.published", map[string]any{
		"artifactId": art.ID, "name": art.Name, "kind": art.Kind, "version": ver,
	})
	return formatArtifactReply(art, ver, written), nil
}

func (r *Runtime) publishArtifactRecord(ctx context.Context, threadID, kind, name, content string) (domain.Artifact, int, error) {
	t, err := r.store.GetThread(ctx, threadID)
	if err != nil {
		return domain.Artifact{}, 0, err
	}
	sum := sha256.Sum256([]byte(content))
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(name)))
	if ext == "" {
		ext = ".txt"
		switch kind {
		case "html":
			ext = ".html"
		case "markdown":
			ext = ".md"
		case "diff":
			ext = ".diff"
		}
	}
	rel := filepath.Join(t.ProjectID, hex.EncodeToString(sum[:])+ext)
	abs := filepath.Join(r.Config().Server.ArtifactDir, rel)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return domain.Artifact{}, 0, err
	}
	if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
		return domain.Artifact{}, 0, err
	}
	art, ver, err := r.store.PublishArtifact(ctx, t.ProjectID, threadID, kind, name, filepath.ToSlash(rel))
	if err != nil {
		return domain.Artifact{}, 0, err
	}
	r.emit(ctx, t.ProjectID, threadID, "", "artifact.published", map[string]any{
		"artifactId": art.ID, "name": art.Name, "kind": art.Kind, "version": ver,
	})
	return art, ver, nil
}

func (r *Runtime) emit(ctx context.Context, projectID, threadID, turnID, typ string, payload any) {
	ev, err := r.store.AppendEvent(ctx, projectID, threadID, turnID, typ, payload)
	if err != nil {
		return
	}
	r.hub.Publish(bus.FromEvent(ev))
}

func (r *Runtime) toProviderMessage(ctx context.Context, m domain.Message) providers.Message {
	pm := providers.Message{Role: m.Role, Content: m.Body}
	if m.Role != "user" || m.Attachments == "" || m.Attachments == "[]" {
		return pm
	}
	var atts []domain.Attachment
	if json.Unmarshal([]byte(m.Attachments), &atts) != nil || len(atts) == 0 {
		return pm
	}
	parts := []providers.ContentPart{}
	if strings.TrimSpace(m.Body) != "" {
		parts = append(parts, providers.ContentPart{Type: "text", Text: m.Body})
	}
	uploadDir := r.Config().Server.UploadDir
	var fileNotes []string
	for _, a := range atts {
		u, err := r.store.GetUpload(ctx, a.ID)
		if err != nil || u.ProjectID != m.ProjectID {
			continue
		}
		abs := filepath.Join(uploadDir, filepath.FromSlash(u.Path))
		if full, err := filepath.Abs(abs); err == nil {
			abs = full
		}
		mime := strings.TrimSpace(u.Mime)
		if mime == "" {
			mime = "application/octet-stream"
		}
		if isInlineImageMime(mime) {
			if st, serr := os.Stat(abs); serr == nil && st.Mode().IsRegular() && st.Size() > 0 && st.Size() <= 8<<20 {
				if data, err := os.ReadFile(abs); err == nil && len(data) <= 8<<20 {
					url := fmt.Sprintf("data:%s;base64,%s", mime, base64.StdEncoding.EncodeToString(data))
					parts = append(parts, providers.ContentPart{Type: "image_url", ImageURL: &providers.ImageURL{URL: url}})
					continue
				}
			}
		}
		name := strings.TrimSpace(u.Name)
		if name == "" {
			name = filepath.Base(abs)
		}
		fileNotes = append(fileNotes, fmt.Sprintf("[用户上传文件: %s (%s, %s), 本地路径: %s]", name, formatByteSize(u.Size), mime, abs))
	}
	if len(fileNotes) > 0 {
		noteText := strings.Join(fileNotes, "\n")
		if len(parts) > 0 && parts[0].Type == "text" {
			parts[0].Text += "\n" + noteText
		} else {
			parts = append([]providers.ContentPart{{Type: "text", Text: noteText}}, parts...)
		}
	}
	if len(parts) > 0 {
		pm.Parts = parts
	}
	return pm
}

func (r *Runtime) registerRun(threadID string, run *activeSessionRun) {
	r.mu.Lock()
	r.activeRuns[threadID] = run
	r.mu.Unlock()
}

func (r *Runtime) unregisterRun(threadID string) {
	r.mu.Lock()
	delete(r.activeRuns, threadID)
	r.mu.Unlock()
}

func (r *Runtime) registerPermChan(threadID, permID string) chan string {
	ch := make(chan string, 1)
	r.mu.Lock()
	if run := r.activeRuns[threadID]; run != nil {
		run.permChans[permID] = ch
	}
	r.mu.Unlock()
	return ch
}

func (r *Runtime) unregisterPermChan(threadID, permID string) {
	r.mu.Lock()
	if run := r.activeRuns[threadID]; run != nil {
		delete(run.permChans, permID)
	}
	r.mu.Unlock()
}

func (r *Runtime) signalPermChan(threadID, permID, optionID string) {
	r.mu.Lock()
	var ch chan string
	if run := r.activeRuns[threadID]; run != nil {
		ch = run.permChans[permID]
	}
	r.mu.Unlock()
	if ch != nil {
		select {
		case ch <- optionID:
		default:
		}
	}
}
