package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"agu/internal/agent"
	"agu/internal/bus"
	"agu/internal/config"
	"agu/internal/domain"
	"agu/internal/executor"
	"agu/internal/nodes"
	"agu/internal/storage"
)

type Server struct {
	store      *storage.Store
	rt         *agent.Runtime
	cfgMu      sync.RWMutex
	cfg        config.Config
	hub        *bus.Hub
	limiter    *loginRateLimiter
	preview    *PreviewServer
	extPreview *PreviewServer
}

func New(store *storage.Store, rt *agent.Runtime, cfg config.Config, hub *bus.Hub) *Server {
	s := &Server{
		store:   store,
		rt:      rt,
		cfg:     cfg,
		hub:     hub,
		limiter: newLoginRateLimiter(),
	}
	s.preview = newSameOriginPreview(store, s.config)
	s.extPreview = newExternalPreview(store, s.config)
	return s
}

func (s *Server) config() config.Config {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg
}

func (s *Server) setConfig(cfg config.Config) {
	s.cfgMu.Lock()
	s.cfg = cfg
	s.cfgMu.Unlock()
}

// ExternalPreviewHandler returns the preview HTTP handler for the dedicated cross-origin preview port.
func (s *Server) ExternalPreviewHandler() http.Handler {
	return s.extPreview.Handler()
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	// Auth & Invites
	mux.HandleFunc("GET /api/auth/me", s.handleAuthMe)
	mux.HandleFunc("POST /api/auth/setup", s.handleAuthSetup)
	mux.HandleFunc("POST /api/auth/login", s.handleAuthLogin)
	mux.HandleFunc("POST /api/auth/logout", s.handleAuthLogout)
	mux.HandleFunc("POST /api/auth/password", s.handleAuthPassword)
	mux.HandleFunc("GET /api/auth/invite/{token}", s.handleGetInvite)
	mux.HandleFunc("POST /api/auth/accept-invite", s.handleAcceptInvite)

	// Admin: Users, Project RBAC & Invites
	mux.HandleFunc("GET /api/admin/users", s.handleAdminListUsers)
	mux.HandleFunc("POST /api/admin/users", s.handleAdminCreateUser)
	mux.HandleFunc("PATCH /api/admin/users/{id}", s.handleAdminUpdateUser)
	mux.HandleFunc("DELETE /api/admin/users/{id}", s.handleAdminDeleteUser)
	mux.HandleFunc("GET /api/admin/projects/{id}/members", s.handleAdminProjectMembers)
	mux.HandleFunc("PUT /api/admin/projects/{id}/members", s.handleAdminSetProjectMember)
	mux.HandleFunc("DELETE /api/admin/projects/{id}/members/{userId}", s.handleAdminRemoveProjectMember)
	mux.HandleFunc("GET /api/admin/invites", s.handleAdminListInvites)
	mux.HandleFunc("POST /api/admin/invites", s.handleAdminCreateInvite)
	mux.HandleFunc("DELETE /api/admin/invites/{id}", s.handleAdminDeleteInvite)

	// System & Settings
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/system/status", s.handleSystemStatus)
	mux.HandleFunc("GET /api/system/models", s.handleSystemModels)
	mux.HandleFunc("GET /api/settings", s.handleGetSettings)
	mux.HandleFunc("PATCH /api/settings", s.handlePatchSettings)

	// Nodes & Multi-Machine Execution
	mux.HandleFunc("GET /api/nodes", s.handleListNodes)
	mux.HandleFunc("POST /api/nodes", s.handleCreateNode)
	mux.HandleFunc("PATCH /api/nodes/{id}", s.handleUpdateNode)
	mux.HandleFunc("DELETE /api/nodes/{id}", s.handleDeleteNode)
	mux.HandleFunc("POST /api/nodes/{id}/rotate-token", s.handleRotateNodeToken)
	mux.HandleFunc("POST /api/nodes/{id}/update", s.handleTriggerNodeUpdate)
	mux.HandleFunc("GET /api/nodes/ws", s.handleNodeWS)
	mux.HandleFunc("GET /api/nodes/binary/meta", s.handleNodeBinaryMeta)
	mux.HandleFunc("GET /api/nodes/binary/download", s.handleNodeBinaryDownload)

	// Projects & Studio HQ
	mux.HandleFunc("GET /api/studio", s.handleGetStudio)
	mux.HandleFunc("GET /api/global/memories", s.handleGlobalMemories)
	mux.HandleFunc("GET /api/global/memories/stats", s.handleGlobalMemoryStats)
	mux.HandleFunc("GET /api/projects", s.handleListProjects)
	mux.HandleFunc("POST /api/projects", s.handleCreateProject)
	mux.HandleFunc("GET /api/projects/{id}", s.handleGetProject)
	mux.HandleFunc("PATCH /api/projects/{id}", s.handleUpdateProject)
	mux.HandleFunc("DELETE /api/projects/{id}", s.handleDeleteProject)
	mux.HandleFunc("GET /api/projects/{id}/node-roots", s.handleGetProjectNodeRoots)
	mux.HandleFunc("PUT /api/projects/{id}/node-roots", s.handleSetProjectNodeRoot)
	mux.HandleFunc("GET /api/projects/{id}/threads", s.handleListThreads)
	mux.HandleFunc("POST /api/projects/{id}/threads", s.handleCreateThread)
	mux.HandleFunc("POST /api/projects/{id}/messages", s.handleProjectMessage)
	mux.HandleFunc("GET /api/projects/{id}/events", s.handleEvents)
	mux.HandleFunc("GET /api/projects/{id}/stream", s.handleStream)

	// Project Library: Artifacts, Memories, Docs, Files, Uploads
	mux.HandleFunc("GET /api/projects/{id}/artifacts", s.handleListProjectArtifacts)
	mux.HandleFunc("GET /api/projects/{id}/memories", s.handleMemories)
	mux.HandleFunc("GET /api/projects/{id}/memories/stats", s.handleMemoryStats)
	mux.HandleFunc("POST /api/projects/{id}/memories", s.handleWriteMemory)
	mux.HandleFunc("POST /api/projects/{id}/memories/promote", s.handlePromoteMemory)
	mux.HandleFunc("PATCH /api/projects/{id}/memories/pin", s.handlePinMemory)
	mux.HandleFunc("DELETE /api/projects/{id}/memories", s.handleDeleteMemory)
	mux.HandleFunc("GET /api/projects/{id}/memories/body", s.handleMemoryBody)
	mux.HandleFunc("POST /api/projects/{id}/memory/consolidate", s.handleConsolidate)
	mux.HandleFunc("GET /api/projects/{id}/memory/changes", s.handleMemoryChanges)
	mux.HandleFunc("GET /api/projects/{id}/search/memory", s.handleSearchMemoryAPI)
	mux.HandleFunc("GET /api/projects/{id}/search/history", s.handleSearchHistoryAPI)
	mux.HandleFunc("GET /api/projects/{id}/docs", s.handleDocs)
	mux.HandleFunc("GET /api/projects/{id}/docs/body", s.handleDocBody)
	mux.HandleFunc("GET /api/projects/{id}/file", s.handleProjectFile)
	mux.HandleFunc("GET /api/projects/{id}/file/raw", s.handleProjectFileRaw)
	mux.HandleFunc("POST /api/projects/{id}/uploads", s.handleUpload)
	mux.HandleFunc("GET /api/uploads/{id}", s.handleServeUpload)

	// Threads & Execution Controls
	mux.HandleFunc("GET /api/threads/{id}", s.handleGetThread)
	mux.HandleFunc("GET /api/threads/{id}/messages", s.handleListThreadMessages)
	mux.HandleFunc("GET /api/threads/{id}/activities", s.handleListThreadActivities)
	mux.HandleFunc("POST /api/threads/{id}/messages", s.handleThreadMessage)
	mux.HandleFunc("POST /api/threads/{id}/todos", s.handleReplaceTodos)
	mux.HandleFunc("POST /api/threads/{id}/ask", s.handleAsk)
	mux.HandleFunc("POST /api/threads/{id}/artifacts", s.handlePublishArtifact)
	mux.HandleFunc("GET /api/threads/{id}/diff", s.handleThreadDiff)
	mux.HandleFunc("POST /api/threads/{id}/verify", s.handleVerifyThread)
	mux.HandleFunc("POST /api/threads/{id}/merge", s.handleMerge)
	mux.HandleFunc("POST /api/threads/{id}/discard", s.handleDiscard)
	mux.HandleFunc("POST /api/threads/{id}/cancel", s.handleCancel)
	mux.HandleFunc("POST /api/threads/{id}/retry", s.handleRetry)
	mux.HandleFunc("POST /api/threads/{id}/resolve", s.handleResolve)
	mux.HandleFunc("POST /api/threads/{id}/reopen", s.handleReopen)
	mux.HandleFunc("POST /api/threads/{id}/mode", s.handleSetThreadMode)
	mux.HandleFunc("POST /api/threads/{id}/model", s.handleSetThreadModel)
	mux.HandleFunc("POST /api/threads/{id}/target", s.handleSetThreadTarget)
	mux.HandleFunc("POST /api/threads/{id}/decide", s.handleDecide)

	// Decisions, Permissions, Artifacts
	mux.HandleFunc("GET /api/decisions/{id}", s.handleGetDecision)
	mux.HandleFunc("POST /api/decisions/{id}/choose", s.handleChooseDecision)
	mux.HandleFunc("POST /api/permissions/{id}/decide", s.handleDecidePermission)
	mux.HandleFunc("GET /api/artifacts/{id}", s.handleGetArtifact)
	mux.HandleFunc("GET /api/artifacts/{id}/preview", s.handlePreview)
	mux.HandleFunc("GET /api/artifacts/{id}/raw", s.handleArtifactRaw)

	// Single-port preview routes (works out-of-the-box through any single-domain HTTPS tunnel/proxy)
	mux.HandleFunc("GET /p/{id}/{path...}", s.preview.ServeProject)
	mux.HandleFunc("GET /w/{id}/{path...}", s.preview.ServeWorktree)
	mux.HandleFunc("GET /b/{id}/{path...}", s.preview.ServeBrain)
	mux.HandleFunc("GET /g/{id}/{wt}/{path...}", s.preview.ServeGitWorktree)

	// SPA Static Workbench
	mux.HandleFunc("GET /", s.static)
	return withGzip(s.withAuth(mux))
}

var artifactPreviewCache sync.Map // key: "<artifactID>:<version>" -> string

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// writeJSONWithETag sends JSON with a weak content-hash ETag so background SWR refreshes
// return an empty 304 Not Modified when nothing changed, saving WAN bandwidth.
func writeJSONWithETag(w http.ResponseWriter, r *http.Request, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		writeErr(w, err)
		return
	}
	data := buf.Bytes()
	sum := sha256.Sum256(data)
	etag := `W/"` + hex.EncodeToString(sum[:12]) + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, no-cache")
	if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" {
		for _, part := range strings.Split(inm, ",") {
			if strings.TrimSpace(part) == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func writeErr(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	switch {
	case errors.Is(err, storage.ErrNotFound):
		code = http.StatusNotFound
	case errors.Is(err, storage.ErrStaleVersion):
		code = http.StatusConflict
	}
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func decode[T any](r *http.Request) (T, error) {
	var v T
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		return v, err
	}
	trimmed := strings.TrimSpace(string(body))
	if len(trimmed) == 0 {
		return v, nil
	}
	// Block CORS-simple text/plain JSON POSTs from untrusted browser origins.
	if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		if ct != "" && !strings.Contains(ct, "application/json") {
			return v, errors.New("Content-Type 必须为 application/json")
		}
	}
	err = json.Unmarshal(body, &v)
	return v, err
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	cfg := s.config()
	previewPort := ""
	if _, p, err := net.SplitHostPort(cfg.Server.PreviewListen); err == nil {
		previewPort = p
	}
	provider := cfg.Provider
	if s.rt != nil {
		provider = s.rt.SystemStatus().Provider
	}
	writeJSON(w, 200, map[string]any{
		"ok": true, "version": "2.0.0", "time": time.Now().UTC(),
		"provider": provider, "previewPort": previewPort,
		"previewOrigin": strings.TrimRight(strings.TrimSpace(cfg.Server.PreviewOrigin), "/"),
	})
}

func (s *Server) handleSystemStatus(w http.ResponseWriter, r *http.Request) {
	cfg := s.config()
	if s.rt == nil {
		writeJSON(w, 200, map[string]any{"provider": cfg.Provider})
		return
	}
	st := s.rt.SystemStatus()
	if !s.principal(r).IsAdmin {
		st.AgyResolvedPath = ""
		st.ClaudeResolvedPath = ""
		st.CLIResolvedPath = ""
		for i := range st.Engines {
			st.Engines[i].ResolvedPath = ""
		}
	}
	writeJSON(w, 200, st)
}

func (s *Server) handleSystemModels(w http.ResponseWriter, r *http.Request) {
	if s.rt == nil {
		writeJSON(w, 200, []any{})
		return
	}
	force := r.URL.Query().Get("refresh") == "1"
	if force && !s.requireAdmin(w, r) {
		return
	}
	writeJSON(w, 200, s.rt.ListModels(r.Context(), force))
}

func (s *Server) showActivityTrace() bool {
	if s.rt != nil {
		return s.rt.Config().CLI.ShowActivityTrace
	}
	return s.config().CLI.ShowActivityTrace
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	cfg := s.rt.Config()
	maxConc := cfg.Limits.MaxConcurrentSessions
	if maxConc <= 0 {
		maxConc = 8
	}
	writeJSON(w, 200, map[string]any{
		"provider":              cfg.Provider,
		"cliEngine":             cfg.CLI.Engine,
		"apiKeyConfigured":      cfg.APIKey() != "",
		"oauthConfigured":       agent.DetectGeminiOAuth(),
		"cliAuthMode":           cfg.CLI.AuthMode,
		"coordinatorModel":      cfg.Gemini.CoordinatorModel,
		"curatorModel":          cfg.Gemini.CuratorModel,
		"coordinatorThinking":   cfg.Gemini.CoordinatorThinking,
		"cliBinary":             cfg.CLI.Binary,
		"cliModel":              cfg.CLI.Model,
		"permissionPolicy":      cfg.CLI.PermissionPolicy,
		"sandbox":               cfg.CLI.Sandbox,
		"showActivityTrace":     cfg.CLI.ShowActivityTrace,
		"maxConcurrentSessions": maxConc,
		"previewOrigin":         strings.TrimRight(strings.TrimSpace(cfg.Server.PreviewOrigin), "/"),
		"prompts":               cfg.Prompts,
		"defaultPrompts":        agent.DefaultPrompts(),
	})
}

func (s *Server) handlePatchSettings(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	in, err := decode[struct {
		Provider              *string               `json:"provider"`
		CLIEngine             *string               `json:"cliEngine"`
		APIKey                *string               `json:"apiKey"`
		CLIAuthMode           *string               `json:"cliAuthMode"`
		CoordinatorModel      *string               `json:"coordinatorModel"`
		CuratorModel          *string               `json:"curatorModel"`
		CoordinatorThinking   *string               `json:"coordinatorThinking"`
		CLIBinary             *string               `json:"cliBinary"`
		CLIModel              *string               `json:"cliModel"`
		PermissionPolicy      *string               `json:"permissionPolicy"`
		Sandbox               *bool                 `json:"sandbox"`
		ShowActivityTrace     *bool                 `json:"showActivityTrace"`
		MaxConcurrentSessions *int                  `json:"maxConcurrentSessions"`
		PreviewOrigin         *string               `json:"previewOrigin"`
		Prompts               *config.PromptsConfig `json:"prompts"`
	}](r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	cfg := s.rt.Config()
	if in.Provider != nil && (*in.Provider == "agy" || *in.Provider == "claude" || *in.Provider == "codex" || *in.Provider == "gemini-cli" || *in.Provider == "gemini" || *in.Provider == "mock") {
		cfg.Provider = *in.Provider
	}
	if in.CLIEngine != nil && (*in.CLIEngine == "agy" || *in.CLIEngine == "claude" || *in.CLIEngine == "codex" || *in.CLIEngine == "gemini-cli") {
		cfg.CLI.Engine = *in.CLIEngine
	}
	if in.APIKey != nil {
		cfg.Gemini.APIKey = strings.TrimSpace(*in.APIKey)
	}
	if in.CLIAuthMode != nil && (*in.CLIAuthMode == "oauth" || *in.CLIAuthMode == "apikey") {
		cfg.CLI.AuthMode = *in.CLIAuthMode
	}
	if in.CoordinatorModel != nil && strings.TrimSpace(*in.CoordinatorModel) != "" {
		if !agent.IsValidModelName(*in.CoordinatorModel) {
			writeJSON(w, 400, map[string]string{"error": "协调器模型标识包含非法字符"})
			return
		}
		cfg.Gemini.CoordinatorModel = strings.TrimSpace(*in.CoordinatorModel)
	}
	if in.CuratorModel != nil && strings.TrimSpace(*in.CuratorModel) != "" {
		if !agent.IsValidModelName(*in.CuratorModel) {
			writeJSON(w, 400, map[string]string{"error": "整理器模型标识包含非法字符"})
			return
		}
		cfg.Gemini.CuratorModel = strings.TrimSpace(*in.CuratorModel)
	}
	if in.CoordinatorThinking != nil {
		cfg.Gemini.CoordinatorThinking = strings.TrimSpace(*in.CoordinatorThinking)
	}
	if in.CLIBinary != nil {
		bin := strings.TrimSpace(*in.CLIBinary)
		if bin != "" && bin != "agy" && bin != "claude" && bin != "codex" && bin != "gemini" {
			writeJSON(w, 400, map[string]string{"error": "安全限制：不允许通过 HTTP 修改为自定义可执行文件路径"})
			return
		}
		cfg.CLI.Binary = bin
	}
	if in.CLIModel != nil {
		if !agent.IsValidModelName(*in.CLIModel) {
			writeJSON(w, 400, map[string]string{"error": "会话模型标识包含非法字符"})
			return
		}
		cfg.CLI.Model = strings.TrimSpace(*in.CLIModel)
	}
	if in.PermissionPolicy != nil {
		switch *in.PermissionPolicy {
		case "smart", "auto", "yolo", "ask":
			cfg.CLI.PermissionPolicy = *in.PermissionPolicy
		}
	}
	if in.Sandbox != nil {
		cfg.CLI.Sandbox = *in.Sandbox
	}
	if in.ShowActivityTrace != nil {
		cfg.CLI.ShowActivityTrace = *in.ShowActivityTrace
	}
	if in.MaxConcurrentSessions != nil && *in.MaxConcurrentSessions >= 1 && *in.MaxConcurrentSessions <= 32 {
		cfg.Limits.MaxConcurrentSessions = *in.MaxConcurrentSessions
	}
	if in.PreviewOrigin != nil {
		cfg.Server.PreviewOrigin = strings.TrimRight(strings.TrimSpace(*in.PreviewOrigin), "/")
	}
	if in.Prompts != nil {
		defs := agent.DefaultPrompts()
		clipPrompt := func(raw, def string) string {
			v := agent.NormalizePromptOverride(raw, def)
			if utf8.RuneCountInString(v) > 12000 {
				v = string([]rune(v)[:12000])
			}
			return v
		}
		cfg.Prompts = config.PromptsConfig{
			Coordinator:       clipPrompt(in.Prompts.Coordinator, defs.Coordinator),
			CoordinatorReport: clipPrompt(in.Prompts.CoordinatorReport, defs.CoordinatorReport),
			SessionWork:       clipPrompt(in.Prompts.SessionWork, defs.SessionWork),
			MemoryScribe:      clipPrompt(in.Prompts.MemoryScribe, defs.MemoryScribe),
			MemoryCurator:     clipPrompt(in.Prompts.MemoryCurator, defs.MemoryCurator),
		}
	}
	if err := s.rt.UpdateConfig(cfg); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if err := cfg.Save(); err != nil {
		writeErr(w, err)
		return
	}
	s.setConfig(cfg)
	s.handleGetSettings(w, r)
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := s.store.ListProjects(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	p := s.principal(r)
	if p.IsAdmin || p.AuthKind == "node" {
		role := domain.ProjectRoleAdmin
		if p.AuthKind == "node" {
			role = domain.ProjectRoleMember
		}
		for i := range projects {
			projects[i].MyRole = role
		}
		if projects == nil {
			projects = []domain.Project{}
		}
		writeJSONWithETag(w, r, projects)
		return
	}
	roles, err := s.store.UserProjectRoles(r.Context(), p.UserID)
	if err != nil {
		writeErr(w, err)
		return
	}
	filtered := make([]domain.Project, 0, len(projects))
	for _, prj := range projects {
		if role, ok := roles[prj.ID]; ok && role != "" {
			prj.MyRole = role
			filtered = append(filtered, prj)
		}
	}
	writeJSONWithETag(w, r, filtered)
}

func (s *Server) handleGetStudio(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	studio, err := s.store.EnsureStudioProject(r.Context(), "")
	if err != nil {
		writeErr(w, err)
		return
	}
	studio.MyRole = domain.ProjectRoleAdmin
	projects, err := s.store.ListProjects(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	type studioProjectSummary struct {
		ID                  string    `json:"id"`
		Name                string    `json:"name"`
		Root                string    `json:"root"`
		Goal                string    `json:"goal"`
		InheritGlobalMemory bool      `json:"inheritGlobalMemory"`
		RunningCount        int       `json:"runningCount"`
		WaitingCount        int       `json:"waitingCount"`
		OpenCount           int       `json:"openCount"`
		MemoryCount         int       `json:"memoryCount"`
		LatestTitle         string    `json:"latestTitle,omitempty"`
		LatestStatus        string    `json:"latestStatus,omitempty"`
		UpdatedAt           time.Time `json:"updatedAt,omitempty"`
	}
	summaries := make([]studioProjectSummary, 0, len(projects))
	for _, prj := range projects {
		threads, _ := s.store.ListThreads(r.Context(), prj.ID, false)
		mems, _ := s.store.ListMemories(r.Context(), prj.ID)
		sum := studioProjectSummary{
			ID:                  prj.ID,
			Name:                prj.Name,
			Root:                prj.Root,
			Goal:                prj.Goal,
			InheritGlobalMemory: prj.InheritGlobalMemory,
			OpenCount:           len(threads),
			MemoryCount:         len(mems),
		}
		for i, th := range threads {
			if i == 0 {
				sum.LatestTitle = th.Title
				sum.LatestStatus = th.Status
				sum.UpdatedAt = th.UpdatedAt
			}
			switch th.Status {
			case domain.StatusRunning, domain.StatusQueued:
				sum.RunningCount++
			case domain.StatusWaitingDecision, domain.StatusWaitingPermission, domain.StatusWaitingMerge:
				sum.WaitingCount++
			}
		}
		summaries = append(summaries, sum)
	}
	_, gStats, _ := s.store.MemoryIndexWithStats(r.Context(), domain.StudioProjectID, 0, storage.DefaultMemoryIndexBudgetBytes)
	writeJSONWithETag(w, r, map[string]any{
		"project":           studio,
		"projects":          summaries,
		"globalMemoryStats": gStats,
	})
}

func (s *Server) requireGlobalMemoryRead(w http.ResponseWriter, r *http.Request) bool {
	p := s.principal(r)
	if p.IsAdmin {
		return true
	}
	if p.UserID != "" {
		if projs, err := s.store.ListProjects(r.Context()); err == nil {
			for _, prj := range projs {
				if prj.InheritGlobalMemory && s.projectRole(r.Context(), p, prj.ID) != "" {
					return true
				}
			}
		}
	}
	writeJSON(w, http.StatusForbidden, map[string]string{"error": "无权访问工作室全局记忆"})
	return false
}

func (s *Server) handleGlobalMemories(w http.ResponseWriter, r *http.Request) {
	if !s.requireGlobalMemoryRead(w, r) {
		return
	}
	if _, err := s.store.EnsureStudioProject(r.Context(), ""); err != nil {
		writeErr(w, err)
		return
	}
	mems, err := s.store.ListMemories(r.Context(), domain.StudioProjectID)
	if err != nil {
		writeErr(w, err)
		return
	}
	if mems == nil {
		mems = []domain.Memory{}
	}
	writeJSONWithETag(w, r, mems)
}

func (s *Server) handleGlobalMemoryStats(w http.ResponseWriter, r *http.Request) {
	if !s.requireGlobalMemoryRead(w, r) {
		return
	}
	if _, err := s.store.EnsureStudioProject(r.Context(), ""); err != nil {
		writeErr(w, err)
		return
	}
	indexText, stats, err := s.store.GlobalMemoryIndex(r.Context(), 4096)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{
		"bytes":        stats.Bytes,
		"budgetBytes":  stats.BudgetBytes,
		"totalCount":   stats.TotalCount,
		"pinnedCount":  stats.PinnedCount,
		"topicCount":   stats.TopicCount,
		"omittedCount": stats.OmittedCount,
		"needsCurator": stats.NeedsCurator,
		"indexPreview": indexText,
	})
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	in, err := decode[struct {
		Name                string `json:"name"`
		Root                string `json:"root"`
		Goal                string `json:"goal"`
		Instructions        string `json:"instructions"`
		CreateDir           bool   `json:"createDir"`
		InheritGlobalMemory *bool  `json:"inheritGlobalMemory"`
	}](r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if strings.TrimSpace(in.Name) == "" || strings.TrimSpace(in.Root) == "" {
		writeJSON(w, 400, map[string]string{"error": "项目名称和目录路径不能为空"})
		return
	}
	root, err := filepath.Abs(in.Root)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if in.CreateDir {
		if err := os.MkdirAll(root, 0o755); err != nil {
			writeJSON(w, 400, map[string]string{"error": "创建目录失败: " + err.Error()})
			return
		}
	} else {
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			writeJSON(w, 400, map[string]string{"error": "目录不存在: " + root})
			return
		}
	}
	inherit := true
	if in.InheritGlobalMemory != nil {
		inherit = *in.InheritGlobalMemory
	}
	project, err := s.store.CreateProject(r.Context(), strings.TrimSpace(in.Name), root, strings.TrimSpace(in.Goal), in.Instructions, inherit)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Publish(bus.Envelope{
		ProjectID: domain.StudioProjectID,
		Type:      "project.updated",
		At:        time.Now().UTC(),
		Ephemeral: true,
	})
	project.MyRole = domain.ProjectRoleAdmin
	writeJSON(w, 201, project)
}

func (s *Server) handleGetProject(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.requireProjectRead(w, r, id) {
		return
	}
	project, err := s.store.GetProject(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	project.MyRole = s.projectRole(r.Context(), s.principal(r), id)
	coord, err := s.store.CoordinatorThread(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	threads, err := s.store.ListThreads(r.Context(), id, true)
	if err != nil {
		writeErr(w, err)
		return
	}
	if threads == nil {
		threads = []domain.Thread{}
	}
	type pulse struct {
		Todo           string `json:"todo,omitempty"`
		TodoDone       int    `json:"todoDone"`
		TodoTotal      int    `json:"todoTotal"`
		Report         string `json:"report,omitempty"`
		ActivityTitle  string `json:"activityTitle,omitempty"`
		PendingActions int    `json:"pendingActions"`
	}
	pulses := map[string]pulse{}
	for _, t := range threads {
		var p pulse
		if todos, _ := s.store.ListTodos(r.Context(), t.ID); len(todos) > 0 {
			p.TodoTotal = len(todos)
			for _, td := range todos {
				if td.Status == "done" {
					p.TodoDone++
				} else if p.Todo == "" {
					p.Todo = clipText(td.Text, 48)
				}
			}
		}
		if s.showActivityTrace() {
			if acts, _ := s.store.ListActivities(r.Context(), t.ID, 1); len(acts) > 0 {
				p.ActivityTitle = acts[len(acts)-1].Title
			}
		}
		if decs, _ := s.store.ListDecisions(r.Context(), t.ID, 20); len(decs) > 0 {
			for _, d := range decs {
				if d.Status == "pending" {
					p.PendingActions++
				}
			}
		}
		if perms, _ := s.store.ListPermissions(r.Context(), t.ID, 20); len(perms) > 0 {
			for _, pm := range perms {
				if pm.Status == "pending" {
					p.PendingActions++
				}
			}
		}
		if msgs, _ := s.store.ListMessages(r.Context(), t.ID, 8); len(msgs) > 0 {
			for i := len(msgs) - 1; i >= 0; i-- {
				if msgs[i].Role == "assistant" && (msgs[i].Kind == "report" || msgs[i].Kind == "chat") {
					p.Report = clipText(msgs[i].Body, 110)
					break
				}
			}
		}
		pulses[t.ID] = p
	}
	coordMsgs, coordHasMore, coordOldest, _ := s.store.ListMessagesPage(r.Context(), coord.ID, 0, 20)
	if coordMsgs == nil {
		coordMsgs = []domain.Message{}
	}
	artifacts, _ := s.store.ListArtifacts(r.Context(), project.ID)
	if artifacts == nil {
		artifacts = []domain.Artifact{}
	}
	s.populateArtifactPreviews(r.Context(), artifacts)
	webPages := scanProjectWebPages(project.Root)
	var coordStatus any
	if s.rt != nil {
		coordStatus = s.rt.CoordinatorStatus(id)
	}
	writeJSONWithETag(w, r, map[string]any{
		"project":                project,
		"myRole":                 project.MyRole,
		"coordinatorId":          coord.ID,
		"coordinatorMessages":    coordMsgs,
		"coordinatorHasMore":     coordHasMore,
		"coordinatorOldestRowId": coordOldest,
		"coordinatorStatus":      coordStatus,
		"threads":                threads,
		"pulse":                  pulses,
		"artifacts":              artifacts,
		"webPages":               webPages,
	})
}

func (s *Server) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id := r.PathValue("id")
	current, err := s.store.GetProject(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	in, err := decode[struct {
		Name                *string `json:"name"`
		Root                *string `json:"root"`
		Goal                *string `json:"goal"`
		Instructions        *string `json:"instructions"`
		InheritGlobalMemory *bool   `json:"inheritGlobalMemory"`
	}](r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	name, root, goal, instructions, inherit := current.Name, current.Root, current.Goal, current.Instructions, current.InheritGlobalMemory
	if in.Name != nil {
		name = strings.TrimSpace(*in.Name)
	}
	if in.Root != nil && strings.TrimSpace(*in.Root) != "" {
		abs, err := filepath.Abs(strings.TrimSpace(*in.Root))
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		if info, err := os.Stat(abs); err != nil || !info.IsDir() {
			writeJSON(w, 400, map[string]string{"error": "目录不存在: " + abs})
			return
		}
		root = abs
	}
	if in.Goal != nil {
		goal = *in.Goal
	}
	if in.Instructions != nil {
		instructions = *in.Instructions
	}
	if in.InheritGlobalMemory != nil {
		inherit = *in.InheritGlobalMemory
	}
	if name == "" {
		writeJSON(w, 400, map[string]string{"error": "名称不能为空"})
		return
	}
	if err := s.store.UpdateProjectFields(r.Context(), id, name, root, goal, instructions, inherit); err != nil {
		writeErr(w, err)
		return
	}
	updated, err := s.store.GetProject(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	updated.MyRole = domain.ProjectRoleAdmin
	writeJSON(w, 200, updated)
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	if err := s.rt.DeleteProject(r.Context(), r.PathValue("id")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) authorNameForRequest(r *http.Request) string {
	p := s.principal(r)
	if p.UserID == "" {
		return ""
	}
	return firstNonEmpty(p.DisplayName, p.Username)
}

func (s *Server) handleListThreads(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.requireProjectRead(w, r, id) {
		return
	}
	includeResolved := r.URL.Query().Get("includeResolved") == "1"
	threads, err := s.store.ListThreads(r.Context(), id, includeResolved)
	if err != nil {
		writeErr(w, err)
		return
	}
	if threads == nil {
		threads = []domain.Thread{}
	}
	writeJSON(w, 200, threads)
}

func (s *Server) handleCreateThread(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if !s.requireProjectWrite(w, r, projectID) {
		return
	}
	in, err := decode[struct {
		Title         string   `json:"title"`
		Task          string   `json:"task"`
		Mode          string   `json:"mode"` // work | readonly | verify
		NodeID        string   `json:"nodeId"`
		Engine        string   `json:"engine"`
		Model         string   `json:"model"`
		Isolated      bool     `json:"isolated"`
		AttachmentIDs []string `json:"attachmentIds"`
	}](r)
	if err != nil || strings.TrimSpace(in.Task) == "" {
		writeJSON(w, 400, map[string]string{"error": "任务内容不能为空"})
		return
	}
	if existing, err := s.store.ListThreads(r.Context(), projectID, false); err == nil {
		activeCount := 0
		for _, th := range existing {
			if domain.Active(th.Status) {
				activeCount++
			}
		}
		if activeCount >= 12 {
			writeJSON(w, 429, map[string]string{"error": "该项目当前已有 12 个活跃会话正在运行或排队，请等待部分完成或归档后再新建。"})
			return
		}
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = clipText(in.Task, 26)
	}
	mode := in.Mode
	if mode == "" {
		mode = domain.ModeWork
	}
	if !agent.IsValidModelName(in.Model) {
		writeJSON(w, 400, map[string]string{"error": "模型标识包含非法字符"})
		return
	}
	nodeID := strings.TrimSpace(in.NodeID)
	if nodeID != "" && nodeID != domain.LocalNodeID {
		if _, err := s.store.GetNode(r.Context(), nodeID); err != nil {
			writeJSON(w, 400, map[string]string{"error": "目标执行节点不存在"})
			return
		}
	}
	engine := strings.TrimSpace(in.Engine)
	if engine != "" {
		norm := executor.NormalizeEngine(engine)
		switch norm {
		case executor.EngineAgy, executor.EngineClaude, executor.EngineCodex, executor.EngineGeminiCLI:
			engine = norm
		default:
			writeJSON(w, 400, map[string]string{"error": "不支持的执行引擎：" + engine})
			return
		}
		if s.rt != nil {
			if err := s.rt.ValidateNodeEngine(r.Context(), nodeID, engine); err != nil {
				writeJSON(w, 400, map[string]string{"error": err.Error()})
				return
			}
		}
	}
	th, err := s.rt.CreateSessionWithOptions(r.Context(), agent.CreateSessionOptions{
		ProjectID:     projectID,
		Title:         title,
		Brief:         in.Task,
		Mode:          mode,
		ForceWorktree: in.Isolated,
		Attachments:   s.attachmentJSON(r.Context(), projectID, in.AttachmentIDs),
		NodeID:        nodeID,
		Engine:        engine,
		Model:         strings.TrimSpace(in.Model),
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 201, th)
}

func (s *Server) handleProjectMessage(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if !s.requireProjectWrite(w, r, projectID) {
		return
	}
	in, err := decode[struct {
		Content       string   `json:"content"`
		OperationID   string   `json:"operationId"`
		AttachmentIDs []string `json:"attachmentIds"`
	}](r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	attJSON := s.attachmentJSON(r.Context(), projectID, in.AttachmentIDs)
	if strings.TrimSpace(in.Content) == "" && attJSON == "[]" {
		writeJSON(w, 400, map[string]string{"error": "消息内容不能为空"})
		return
	}
	msg, err := s.rt.SubmitUserMessage(r.Context(), projectID, "", in.Content, "user", in.OperationID, attJSON, s.authorNameForRequest(r))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 201, msg)
}

func (s *Server) handleThreadMessage(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("id")
	t, ok := s.requireThreadWrite(w, r, threadID)
	if !ok {
		return
	}
	in, err := decode[struct {
		Content       string   `json:"content"`
		OperationID   string   `json:"operationId"`
		AttachmentIDs []string `json:"attachmentIds"`
		Interrupt     bool     `json:"interrupt"`
	}](r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	attJSON := s.attachmentJSON(r.Context(), t.ProjectID, in.AttachmentIDs)
	if strings.TrimSpace(in.Content) == "" && attJSON == "[]" {
		writeJSON(w, 400, map[string]string{"error": "消息内容不能为空"})
		return
	}
	msg, err := s.rt.SubmitThreadMessage(r.Context(), t.ProjectID, threadID, in.Content, in.OperationID, attJSON, s.authorNameForRequest(r), in.Interrupt)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 201, msg)
}

func (s *Server) handleGetThread(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("id")
	t, ok := s.requireThreadRead(w, r, threadID)
	if !ok {
		return
	}
	todos, _ := s.store.ListTodos(r.Context(), threadID)
	if todos == nil {
		todos = []domain.Todo{}
	}
	messages, hasMoreMsgs, oldestMsgRowID, _ := s.store.ListMessagesPage(r.Context(), threadID, 0, 20)
	if messages == nil {
		messages = []domain.Message{}
	}
	_ = s.store.PopulateMessageDurations(r.Context(), threadID, messages)
	var actSummary domain.ActivitySummary
	var activities []domain.Activity
	activitiesLoaded := true
	if s.showActivityTrace() || r.URL.Query().Get("includeActivities") == "1" {
		actSummary, _ = s.store.SummarizeActivities(r.Context(), threadID)
		if r.URL.Query().Get("includeActivities") == "1" {
			activities, _ = s.store.ListActivities(r.Context(), threadID, 250)
			activitiesLoaded = true
		} else {
			activities, _ = s.store.ListRunningActivities(r.Context(), threadID)
			activitiesLoaded = actSummary.Total == len(activities)
		}
	}
	if activities == nil {
		activities = []domain.Activity{}
	}
	decisions, _ := s.store.ListDecisions(r.Context(), threadID, 30)
	if decisions == nil {
		decisions = []domain.Decision{}
	}
	permissions, _ := s.store.ListPermissions(r.Context(), threadID, 30)
	if permissions == nil {
		permissions = []domain.Permission{}
	}
	allArtifacts, _ := s.store.ListArtifacts(r.Context(), t.ProjectID)
	threadArtifacts := []domain.Artifact{}
	for _, a := range allArtifacts {
		if a.ThreadID == threadID {
			threadArtifacts = append(threadArtifacts, a)
		}
	}
	s.populateArtifactPreviews(r.Context(), threadArtifacts)
	usage, _ := s.store.UsageByThread(r.Context(), threadID)
	timing, _ := s.store.ThreadTiming(r.Context(), threadID)
	var runningSince any
	if started, ok, _ := s.store.RunningTurnStartedAt(r.Context(), threadID); ok {
		runningSince = started
	}
	var runHealth any
	if s.rt != nil {
		if rh := s.rt.ThreadRunHealth(threadID); rh != nil {
			runHealth = rh
		}
	}
	writeJSONWithETag(w, r, map[string]any{
		"thread":             t,
		"todos":              todos,
		"messages":           messages,
		"hasMoreMessages":    hasMoreMsgs,
		"oldestMessageRowId": oldestMsgRowID,
		"activities":         activities,
		"activitySummary":    actSummary,
		"activitiesLoaded":   activitiesLoaded,
		"decisions":          decisions,
		"permissions":        permissions,
		"artifacts":          threadArtifacts,
		"usage":              usage,
		"runningSince":       runningSince,
		"runHealth":          runHealth,
		"lastTurnMs":         timing.LastTurnMs,
		"totalRunMs":         timing.TotalRunMs,
		"turnCount":          timing.TurnCount,
	})
}

func (s *Server) handleListThreadActivities(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("id")
	if _, ok := s.requireThreadRead(w, r, threadID); !ok {
		return
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 60
	}
	acts, total, err := s.store.ListActivitiesPage(r.Context(), threadID, offset, limit)
	if err != nil {
		writeErr(w, err)
		return
	}
	if acts == nil {
		acts = []domain.Activity{}
	}
	writeJSON(w, 200, map[string]any{
		"activities": acts,
		"total":      total,
		"offset":     offset,
		"limit":      limit,
		"hasMore":    offset+len(acts) < total,
	})
}

func (s *Server) handleListThreadMessages(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("id")
	if _, ok := s.requireThreadRead(w, r, threadID); !ok {
		return
	}
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	msgs, hasMore, oldest, err := s.store.ListMessagesPage(r.Context(), threadID, before, limit)
	if err != nil {
		writeErr(w, err)
		return
	}
	if msgs == nil {
		msgs = []domain.Message{}
	}
	_ = s.store.PopulateMessageDurations(r.Context(), threadID, msgs)
	writeJSON(w, 200, map[string]any{
		"messages":    msgs,
		"hasMore":     hasMore,
		"oldestRowId": oldest,
	})
}

func (s *Server) handleReplaceTodos(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("id")
	t, ok := s.requireThreadWrite(w, r, threadID)
	if !ok {
		return
	}
	in, err := decode[struct {
		Items []storage.TodoItem `json:"items"`
	}](r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	todos, err := s.store.ReplaceTodosDetailed(r.Context(), threadID, in.Items)
	if err != nil {
		writeErr(w, err)
		return
	}
	raw, _ := json.Marshal(todos)
	s.hub.Publish(bus.Envelope{
		ProjectID: t.ProjectID, ThreadID: threadID, Type: "todos.updated",
		Payload: raw, At: time.Now().UTC(), Ephemeral: true,
	})
	writeJSON(w, 200, todos)
}

func (s *Server) handleThreadDiff(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("id")
	if _, ok := s.requireThreadRead(w, r, threadID); !ok {
		return
	}
	diff, err := s.rt.ThreadDiff(r.Context(), threadID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, diff)
}

func (s *Server) handleSetThreadMode(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("id")
	if _, ok := s.requireThreadWrite(w, r, threadID); !ok {
		return
	}
	in, err := decode[struct {
		Mode string `json:"mode"`
	}](r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	switch in.Mode {
	case domain.ModeWork, domain.ModeReadOnly:
	default:
		writeJSON(w, 400, map[string]string{"error": "mode 必须是 work 或 readonly"})
		return
	}
	if err := s.store.SetThreadMode(r.Context(), threadID, in.Mode); err != nil {
		writeErr(w, err)
		return
	}
	t, err := s.store.GetThread(r.Context(), threadID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, t)
}

func (s *Server) handleSetThreadModel(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("id")
	if _, ok := s.requireThreadWrite(w, r, threadID); !ok {
		return
	}
	in, err := decode[struct {
		Model string `json:"model"`
	}](r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	model := strings.TrimSpace(in.Model)
	if !agent.IsValidModelName(model) {
		writeJSON(w, 400, map[string]string{"error": "模型标识不合法或过长"})
		return
	}
	if err := s.store.SetThreadModel(r.Context(), threadID, model); err != nil {
		writeErr(w, err)
		return
	}
	t, err := s.store.GetThread(r.Context(), threadID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, t)
}

func (s *Server) handleSetThreadTarget(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("id")
	cur, ok := s.requireThreadWrite(w, r, threadID)
	if !ok {
		return
	}
	in, err := decode[struct {
		NodeID *string `json:"nodeId"`
		Engine *string `json:"engine"`
		Model  *string `json:"model"`
	}](r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	nextNode := cur.NodeID
	if nextNode == "" {
		nextNode = domain.LocalNodeID
	}
	if in.NodeID != nil {
		v := strings.TrimSpace(*in.NodeID)
		if v == "" {
			v = domain.LocalNodeID
		}
		if v != domain.LocalNodeID {
			if _, err := s.store.GetNode(r.Context(), v); err != nil {
				writeJSON(w, 400, map[string]string{"error": "目标执行节点不存在"})
				return
			}
		}
		nextNode = v
	}
	nextEngine := cur.Engine
	if in.Engine != nil {
		v := strings.TrimSpace(*in.Engine)
		if v != "" {
			norm := executor.NormalizeEngine(v)
			switch norm {
			case executor.EngineAgy, executor.EngineClaude, executor.EngineCodex, executor.EngineGeminiCLI:
				v = norm
			default:
				writeJSON(w, 400, map[string]string{"error": "不支持的执行引擎：" + v})
				return
			}
		}
		nextEngine = v
	}
	nextModel := cur.Model
	if in.Model != nil {
		v := strings.TrimSpace(*in.Model)
		if !agent.IsValidModelName(v) {
			writeJSON(w, 400, map[string]string{"error": "模型标识不合法或过长"})
			return
		}
		nextModel = v
	} else if nextNode != cur.NodeID || nextEngine != cur.Engine {
		// Clear stale cross-engine model ID when switching node/engine without explicit model.
		nextModel = ""
	}
	if in.NodeID != nil && in.Engine == nil && nextEngine != "" && s.rt != nil {
		// Switching node without specifying engine: if the old engine is disallowed on the new node,
		// cleanly fall back to the new node's allowed default engine.
		if s.rt.ValidateNodeEngine(r.Context(), nextNode, nextEngine) != nil {
			nextEngine = ""
			nextModel = ""
		}
	}
	if nextEngine != "" && s.rt != nil {
		if err := s.rt.ValidateNodeEngine(r.Context(), nextNode, nextEngine); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
	}
	updated, err := s.store.SetThreadTarget(r.Context(), threadID, nextNode, nextEngine, nextModel)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, updated)
}

// ---------- Nodes & Project Node Roots ----------

func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request) {
	isAdmin := s.principal(r).IsAdmin
	if s.rt == nil {
		writeJSON(w, 200, []domain.NodeInfo{})
		return
	}
	nodes, err := s.rt.ListNodeInfos(r.Context(), isAdmin)
	if err != nil {
		writeErr(w, err)
		return
	}
	if nodes == nil {
		nodes = []domain.NodeInfo{}
	}
	writeJSON(w, 200, nodes)
}

func validateAllowedEnginesInput(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		norm := executor.NormalizeEngine(trimmed)
		switch norm {
		case executor.EngineAgy, executor.EngineClaude, executor.EngineCodex, executor.EngineGeminiCLI:
			if !seen[norm] {
				seen[norm] = true
				out = append(out, norm)
			}
		default:
			return nil, fmt.Errorf("不支持的允许引擎：%s", trimmed)
		}
	}
	return out, nil
}

func engineInList(list []string, eng string) bool {
	for _, item := range list {
		if item == eng {
			return true
		}
	}
	return false
}

func (s *Server) handleCreateNode(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	in, err := decode[struct {
		Name           string   `json:"name"`
		DefaultEngine  string   `json:"defaultEngine"`
		WorkspaceRoot  string   `json:"workspaceRoot"`
		AllowedEngines []string `json:"allowedEngines"`
	}](r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		writeJSON(w, 400, map[string]string{"error": "节点名称不能为空"})
		return
	}
	allowed, err := validateAllowedEnginesInput(in.AllowedEngines)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	defEngine := strings.TrimSpace(in.DefaultEngine)
	if defEngine != "" {
		norm := executor.NormalizeEngine(defEngine)
		switch norm {
		case executor.EngineAgy, executor.EngineClaude, executor.EngineCodex, executor.EngineGeminiCLI:
			defEngine = norm
		default:
			writeJSON(w, 400, map[string]string{"error": "不支持的默认引擎：" + defEngine})
			return
		}
		if len(allowed) > 0 && !engineInList(allowed, defEngine) {
			defEngine = allowed[0]
		}
	}
	node, rawToken, err := s.store.CreateNode(r.Context(), name, defEngine, in.WorkspaceRoot)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if len(allowed) > 0 {
		if updated, err := s.store.SetNodeAllowedEngines(r.Context(), node.ID, allowed); err == nil {
			node = updated
		}
	}
	var info domain.NodeInfo
	if s.rt != nil {
		info = s.rt.MergeRemoteNodeInfo(node, true)
		s.rt.BroadcastNodeUpdated(r.Context(), node.ID)
	} else {
		created := node.CreatedAt
		info = domain.NodeInfo{
			ID: node.ID, Name: node.Name, Engines: []domain.EngineStatus{},
			AllowedEngines: storage.ParseAllowedEngines(node.AllowedEnginesJSON),
			DefaultEngine:  node.DefaultEngine, WorkspaceRoot: node.WorkspaceRoot, CreatedAt: &created,
		}
	}
	writeJSON(w, 201, map[string]any{
		"node":  info,
		"token": rawToken,
	})
}

func (s *Server) handleUpdateNode(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	in, err := decode[struct {
		Name           *string   `json:"name"`
		DefaultEngine  *string   `json:"defaultEngine"`
		WorkspaceRoot  *string   `json:"workspaceRoot"`
		AllowedEngines *[]string `json:"allowedEngines"`
	}](r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	if id == domain.LocalNodeID {
		if s.rt == nil {
			writeJSON(w, 503, map[string]string{"error": "运行时未初始化"})
			return
		}
		cfg := s.rt.Config()
		changed := false
		if in.AllowedEngines != nil {
			allowed, err := validateAllowedEnginesInput(*in.AllowedEngines)
			if err != nil {
				writeJSON(w, 400, map[string]string{"error": err.Error()})
				return
			}
			cfg.CLI.AllowedEngines = allowed
			if len(allowed) > 0 && !engineInList(allowed, executor.NormalizeEngine(cfg.CLI.Engine)) {
				cfg.CLI.Engine = allowed[0]
			}
			changed = true
		}
		if in.DefaultEngine != nil {
			eng := executor.NormalizeEngine(strings.TrimSpace(*in.DefaultEngine))
			switch eng {
			case executor.EngineAgy, executor.EngineClaude, executor.EngineCodex, executor.EngineGeminiCLI:
			default:
				writeJSON(w, 400, map[string]string{"error": "不支持的引擎：" + *in.DefaultEngine})
				return
			}
			if len(cfg.CLI.AllowedEngines) > 0 && !engineInList(cfg.CLI.AllowedEngines, eng) {
				writeJSON(w, 400, map[string]string{"error": fmt.Sprintf("本机已限制仅允许使用：%s，不能将默认引擎设为 %s", strings.Join(cfg.CLI.AllowedEngines, " / "), eng)})
				return
			}
			cfg.CLI.Engine = eng
			changed = true
		}
		if changed {
			if err := s.rt.UpdateConfig(cfg); err != nil {
				writeJSON(w, 400, map[string]string{"error": err.Error()})
				return
			}
			if cfg.Path != "" {
				if err := cfg.Save(); err != nil {
					writeErr(w, err)
					return
				}
			}
			s.setConfig(cfg)
		}
		s.rt.BroadcastNodeUpdated(r.Context(), domain.LocalNodeID)
		writeJSON(w, 200, s.rt.LocalNodeInfo(r.Context(), true))
		return
	}

	cur, err := s.store.GetNode(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	nextAllowed := storage.ParseAllowedEngines(cur.AllowedEnginesJSON)
	if in.AllowedEngines != nil {
		parsed, err := validateAllowedEnginesInput(*in.AllowedEngines)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		nextAllowed = parsed
	}
	nextName := cur.Name
	if in.Name != nil {
		v := strings.TrimSpace(*in.Name)
		if v == "" {
			writeJSON(w, 400, map[string]string{"error": "节点名称不能为空"})
			return
		}
		nextName = v
	}
	nextEngine := cur.DefaultEngine
	if in.DefaultEngine != nil {
		v := strings.TrimSpace(*in.DefaultEngine)
		if v != "" {
			norm := executor.NormalizeEngine(v)
			switch norm {
			case executor.EngineAgy, executor.EngineClaude, executor.EngineCodex, executor.EngineGeminiCLI:
				v = norm
			default:
				writeJSON(w, 400, map[string]string{"error": "不支持的默认引擎：" + v})
				return
			}
			if len(nextAllowed) > 0 && !engineInList(nextAllowed, v) {
				writeJSON(w, 400, map[string]string{"error": fmt.Sprintf("节点「%s」已限制仅允许使用：%s，不能将默认引擎设为 %s", nextName, strings.Join(nextAllowed, " / "), v)})
				return
			}
		}
		nextEngine = v
	}
	nextWS := cur.WorkspaceRoot
	if in.WorkspaceRoot != nil {
		nextWS = strings.TrimSpace(*in.WorkspaceRoot)
	}
	if in.AllowedEngines != nil {
		if cur, err = s.store.SetNodeAllowedEngines(r.Context(), id, nextAllowed); err != nil {
			writeErr(w, err)
			return
		}
		if in.DefaultEngine == nil {
			nextEngine = cur.DefaultEngine
		}
	}
	updated, err := s.store.UpdateNodeMeta(r.Context(), id, nextName, nextEngine, nextWS)
	if err != nil {
		writeErr(w, err)
		return
	}
	if s.rt != nil {
		s.rt.BroadcastNodeUpdated(r.Context(), id)
		writeJSON(w, 200, s.rt.MergeRemoteNodeInfo(updated, true))
		return
	}
	writeJSON(w, 200, updated)
}

func (s *Server) handleDeleteNode(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" || id == domain.LocalNodeID {
		writeJSON(w, 400, map[string]string{"error": "不能删除本机节点"})
		return
	}
	if err := s.store.DeleteNode(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}
	if s.rt != nil {
		if nh := s.rt.NodeHub(); nh != nil {
			nh.Disconnect(id)
		}
		s.rt.BroadcastNodeUpdated(r.Context(), id)
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleRotateNodeToken(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" || id == domain.LocalNodeID {
		writeJSON(w, 400, map[string]string{"error": "本机节点无需令牌"})
		return
	}
	node, rawToken, err := s.store.RotateNodeToken(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	if s.rt != nil {
		if nh := s.rt.NodeHub(); nh != nil {
			nh.Disconnect(id)
		}
		s.rt.BroadcastNodeUpdated(r.Context(), id)
		writeJSON(w, 200, map[string]any{
			"node":  s.rt.MergeRemoteNodeInfo(node, true),
			"token": rawToken,
		})
		return
	}
	writeJSON(w, 200, map[string]any{
		"node":  node,
		"token": rawToken,
	})
}

func (s *Server) handleNodeWS(w http.ResponseWriter, r *http.Request) {
	p := s.principal(r)
	if p.AuthKind != "node" || p.NodeID == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "需要有效的节点令牌"})
		return
	}
	if s.rt == nil || s.rt.NodeHub() == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "节点调度中心未就绪"})
		return
	}
	s.rt.NodeHub().ServeWS(w, r, p.NodeID, p.NodeName)
}

func (s *Server) resolveDistributableBinary(osName, arch string) nodes.BinaryMeta {
	if s.rt != nil && s.rt.NodeHub() != nil {
		return s.rt.NodeHub().ResolveBinary(osName, arch)
	}
	return nodes.ResolveHubBinary(osName, arch)
}

func (s *Server) handleNodeBinaryMeta(w http.ResponseWriter, r *http.Request) {
	p := s.principal(r)
	if p.AuthKind != "node" && !p.IsAdmin {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "需要管理员或有效节点权限"})
		return
	}
	osName := strings.TrimSpace(r.URL.Query().Get("os"))
	arch := strings.TrimSpace(r.URL.Query().Get("arch"))
	if !nodes.ValidBinaryPlatform(osName, arch) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "不支持的系统或架构参数"})
		return
	}
	meta := s.resolveDistributableBinary(osName, arch)
	writeJSON(w, http.StatusOK, meta)
}

func (s *Server) handleNodeBinaryDownload(w http.ResponseWriter, r *http.Request) {
	p := s.principal(r)
	if p.AuthKind != "node" && !p.IsAdmin {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "需要管理员或有效节点权限"})
		return
	}
	osName := strings.TrimSpace(r.URL.Query().Get("os"))
	arch := strings.TrimSpace(r.URL.Query().Get("arch"))
	if !nodes.ValidBinaryPlatform(osName, arch) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "不支持的系统或架构参数"})
		return
	}
	meta := s.resolveDistributableBinary(osName, arch)
	if !meta.Available || strings.TrimSpace(meta.Path) == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "主控端暂未提供该平台的 agu 可执行文件"})
		return
	}
	f, err := os.Open(meta.Path)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-AGU-Binary-SHA256", meta.SHA256)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	http.ServeContent(w, r, filepath.Base(meta.Path), st.ModTime(), f)
}

func (s *Server) handleTriggerNodeUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" || id == domain.LocalNodeID {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "本机节点无需远程下发更新"})
		return
	}
	if s.rt == nil || s.rt.NodeHub() == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "节点调度中心未就绪"})
		return
	}
	meta, err := s.rt.NodeHub().RequestNodeUpdate(id)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, nodes.ErrNodeOffline) {
			code = http.StatusConflict
		}
		writeJSON(w, code, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"sha256": meta.SHA256,
		"size":   meta.Size,
	})
}

func (s *Server) handleGetProjectNodeRoots(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if !s.requireProjectRead(w, r, projectID) {
		return
	}
	if _, err := s.store.GetProject(r.Context(), projectID); err != nil {
		writeErr(w, err)
		return
	}
	roots, err := s.store.ProjectNodeRoots(r.Context(), projectID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, roots)
}

func (s *Server) handleSetProjectNodeRoot(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	projectID := r.PathValue("id")
	if _, err := s.store.GetProject(r.Context(), projectID); err != nil {
		writeErr(w, err)
		return
	}
	in, err := decode[struct {
		NodeID   string `json:"nodeId"`
		RootPath string `json:"rootPath"`
	}](r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	nodeID := strings.TrimSpace(in.NodeID)
	if nodeID == "" || nodeID == domain.LocalNodeID {
		writeJSON(w, 400, map[string]string{"error": "请指定有效的远程节点 ID（本机目录请直接修改项目根目录）"})
		return
	}
	rootPath := strings.TrimSpace(in.RootPath)
	if rootPath != "" {
		if _, err := s.store.GetNode(r.Context(), nodeID); err != nil {
			writeJSON(w, 400, map[string]string{"error": "远程节点不存在"})
			return
		}
	}
	if err := s.store.SetProjectNodeRoot(r.Context(), projectID, nodeID, rootPath); err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Publish(bus.Envelope{
		ProjectID: projectID,
		Type:      "project.updated",
		At:        time.Now().UTC(),
		Ephemeral: true,
	})
	roots, err := s.store.ProjectNodeRoots(r.Context(), projectID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, roots)
}

func (s *Server) handleVerifyThread(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("id")
	if _, ok := s.requireThreadWrite(w, r, threadID); !ok {
		return
	}
	in, _ := decode[struct {
		Criteria string `json:"criteria"`
	}](r)
	th, err := s.rt.SpawnVerify(r.Context(), threadID, in.Criteria)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 201, th)
}

func (s *Server) handleMerge(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("id")
	if _, ok := s.requireThreadWrite(w, r, threadID); !ok {
		return
	}
	if err := s.rt.MergeWorktree(r.Context(), threadID); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleDiscard(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("id")
	if _, ok := s.requireThreadWrite(w, r, threadID); !ok {
		return
	}
	if err := s.rt.DiscardWorktree(r.Context(), threadID); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("id")
	if _, ok := s.requireThreadWrite(w, r, threadID); !ok {
		return
	}
	in, _ := decode[struct {
		Resume bool `json:"resume"`
	}](r)
	var err error
	if in.Resume || r.URL.Query().Get("resume") == "1" {
		err = s.rt.InterruptThread(r.Context(), threadID)
	} else {
		err = s.rt.CancelThread(r.Context(), threadID)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleRetry(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("id")
	if _, ok := s.requireThreadWrite(w, r, threadID); !ok {
		return
	}
	if err := s.rt.RetryThread(r.Context(), threadID); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleResolve(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("id")
	if _, ok := s.requireThreadWrite(w, r, threadID); !ok {
		return
	}
	if err := s.rt.ResolveThread(r.Context(), threadID); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleReopen(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("id")
	if _, ok := s.requireThreadWrite(w, r, threadID); !ok {
		return
	}
	if err := s.rt.ReopenThread(r.Context(), threadID); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if !s.requireProjectRead(w, r, projectID) {
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	events, err := s.store.ListEvents(r.Context(), projectID, after, 300)
	if err != nil {
		writeErr(w, err)
		return
	}
	if events == nil {
		events = []domain.Event{}
	}
	writeJSON(w, 200, events)
}

func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if !s.requireProjectRead(w, r, projectID) {
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	if hdr := r.Header.Get("Last-Event-ID"); hdr != "" {
		if parsed, err := strconv.ParseInt(hdr, 10, 64); err == nil && parsed > after {
			after = parsed
		}
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, 500, map[string]string{"error": "streaming unsupported"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	fmt.Fprint(w, "retry: 2000\n\n")
	flusher.Flush()

	ch, cancel := s.hub.Subscribe(projectID)
	defer cancel()

	cursor := after
	if cursor <= 0 {
		// Fresh stream without a resume cursor starts live from the project's current sequence
		// instead of dumping megabytes of historical events over WAN (the UI loads initial state via REST).
		if prj, err := s.store.GetProject(r.Context(), projectID); err == nil {
			cursor = prj.LastSeq
		}
	} else {
		// Reconnecting client: replay at most 200 missed events; if further behind, client onopen refreshes REST state.
		if prj, err := s.store.GetProject(r.Context(), projectID); err == nil && prj.LastSeq-cursor > 200 {
			cursor = prj.LastSeq - 200
		}
		events, err := s.store.ListEvents(r.Context(), projectID, cursor, 200)
		if err != nil {
			return
		}
		for _, e := range events {
			if e.Type == "activity.upsert" && !s.showActivityTrace() {
				cursor = e.Seq
				continue
			}
			if err := writeSSE(w, bus.FromEvent(e)); err != nil {
				return
			}
			cursor = e.Seq
		}
	}
	// Send an immediate observable heartbeat frame so reverse proxies & browsers mark the stream open and set Last-Event-ID.
	if _, err := fmt.Fprintf(w, "id: %d\nevent: ping\ndata: {\"seq\":%d}\n\n", cursor, cursor); err != nil {
		return
	}
	flusher.Flush()

	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	streamPrincipal := s.principal(r)
	streamSesTok := extractSessionToken(r)
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			// Re-verify session & project access periodically so disabled users or revoked memberships disconnect promptly.
			if streamPrincipal.AuthKind == "session" && streamSesTok != "" {
				u, _, err := s.store.ResolveSession(r.Context(), streamSesTok)
				if err != nil {
					return
				}
				if u.Role != domain.UserRoleAdmin {
					role, rerr := s.store.ProjectRoleForUser(r.Context(), projectID, u.ID)
					if rerr != nil || role == "" {
						return
					}
				}
			}
			if _, err := fmt.Fprintf(w, "event: ping\ndata: {\"seq\":%d}\n\n", cursor); err != nil {
				return
			}
			flusher.Flush()
		case env, ok := <-ch:
			if !ok {
				return
			}
			if !env.Ephemeral && env.Seq > 0 && env.Seq <= cursor {
				continue
			}
			if env.Type == "activity.upsert" && !s.showActivityTrace() {
				if !env.Ephemeral && env.Seq > cursor {
					cursor = env.Seq
				}
				continue
			}
			if err := writeSSE(w, env); err != nil {
				return
			}
			if !env.Ephemeral && env.Seq > cursor {
				cursor = env.Seq
			}
			flusher.Flush()
		}
	}
}

func writeSSE(w io.Writer, env bus.Envelope) error {
	b, err := json.Marshal(env)
	if err != nil {
		return err
	}
	if !env.Ephemeral && env.Seq > 0 {
		if _, err := fmt.Fprintf(w, "id: %d\n", env.Seq); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", env.Type, b)
	return err
}

func (s *Server) handleListProjectArtifacts(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if !s.requireProjectRead(w, r, projectID) {
		return
	}
	arts, err := s.store.ListArtifacts(r.Context(), projectID)
	if err != nil {
		writeErr(w, err)
		return
	}
	if arts == nil {
		arts = []domain.Artifact{}
	}
	s.populateArtifactPreviews(r.Context(), arts)
	writeJSONWithETag(w, r, arts)
}

func isBinaryArtifactKind(kind, name, blobRef string) bool {
	switch kind {
	case "image", "audio", "video":
		return true
	case "html", "markdown", "diff":
		return false
	}
	ext := strings.ToLower(filepath.Ext(blobRef))
	if ext == "" {
		ext = strings.ToLower(filepath.Ext(name))
	}
	switch ext {
	case ".txt", ".md", ".markdown", ".html", ".htm", ".css", ".js", ".ts", ".tsx", ".jsx",
		".json", ".yaml", ".yml", ".toml", ".xml", ".csv", ".sql", ".go", ".py", ".sh", ".ps1",
		".diff", ".patch", ".log", ".ini", ".env":
		return false
	default:
		return ext != ""
	}
}

func artifactContentType(kind, name, blobRef string) string {
	ext := strings.ToLower(filepath.Ext(blobRef))
	if ext == "" {
		ext = strings.ToLower(filepath.Ext(name))
	}
	switch ext {
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".md", ".markdown":
		return "text/markdown; charset=utf-8"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".svg":
		return "image/svg+xml"
	case ".mp3":
		return "audio/mpeg"
	case ".wav":
		return "audio/wav"
	case ".ogg":
		return "audio/ogg"
	case ".m4a":
		return "audio/mp4"
	case ".mp4":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	case ".pdf":
		return "application/pdf"
	case ".apk":
		return "application/vnd.android.package-archive"
	case ".zip":
		return "application/zip"
	case ".json":
		return "application/json; charset=utf-8"
	}
	if ext != "" {
		if m := mime.TypeByExtension(ext); m != "" {
			return m
		}
	}
	switch kind {
	case "html":
		return "text/html; charset=utf-8"
	case "markdown":
		return "text/markdown; charset=utf-8"
	case "image":
		return "application/octet-stream"
	case "file":
		return "application/octet-stream"
	default:
		return "text/plain; charset=utf-8"
	}
}

func formatArtifactSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/float64(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/float64(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func (s *Server) populateArtifactPreviews(ctx context.Context, arts []domain.Artifact) {
	for i := range arts {
		cacheKey := arts[i].ID + ":" + strconv.Itoa(arts[i].CurrentVersion)
		if cached, ok := artifactPreviewCache.Load(cacheKey); ok {
			arts[i].Preview = cached.(string)
			continue
		}
		ver, err := s.store.ArtifactVersion(ctx, arts[i].ID, arts[i].CurrentVersion)
		if err != nil || ver.BlobRef == "" {
			continue
		}
		abs := filepath.Join(s.config().Server.ArtifactDir, filepath.FromSlash(ver.BlobRef))
		info, err := os.Stat(abs)
		if err != nil || info.Size() == 0 {
			continue
		}
		var preview string
		if isBinaryArtifactKind(arts[i].Kind, arts[i].Name, ver.BlobRef) || info.Size() > 4<<20 {
			label := "单文件"
			switch arts[i].Kind {
			case "image":
				label = "图片"
			case "audio":
				label = "音频"
			case "video":
				label = "视频"
			case "html":
				label = "HTML 试玩页"
			}
			preview = fmt.Sprintf("%s · %s · 点击预览或下载", label, formatArtifactSize(info.Size()))
		} else {
			data, err := os.ReadFile(abs)
			if err != nil || len(data) == 0 {
				continue
			}
			preview = artifactSnippet(arts[i].Kind, string(data))
		}
		artifactPreviewCache.Store(cacheKey, preview)
		arts[i].Preview = preview
	}
}

func artifactSnippet(kind, body string) string {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	if kind == "html" {
		if idx := strings.Index(strings.ToLower(body), "<title>"); idx >= 0 {
			rest := body[idx+7:]
			if end := strings.Index(strings.ToLower(rest), "</title>"); end > 0 {
				if title := strings.TrimSpace(rest[:end]); title != "" {
					return clipText("HTML 交互页面 · "+title, 110)
				}
			}
		}
		return "可交互 HTML 预览页面，点击即可在工作台打开体验"
	}
	var lines []string
	inFence := false
	for _, raw := range strings.Split(body, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "```") {
			inFence = !inFence
			continue
		}
		if inFence || line == "" || line == "---" || line == "***" {
			continue
		}
		line = strings.TrimLeft(line, "#-*•> ")
		line = strings.ReplaceAll(line, "**", "")
		line = strings.ReplaceAll(line, "`", "")
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		lines = append(lines, line)
		if len(lines) >= 3 || utf8.RuneCountInString(strings.Join(lines, " ")) >= 110 {
			break
		}
	}
	return clipText(strings.Join(lines, "\n"), 120)
}

func (s *Server) handlePublishArtifact(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("id")
	if _, ok := s.requireThreadWrite(w, r, threadID); !ok {
		return
	}
	in, err := decode[struct {
		FilePath  string `json:"filePath"`
		FilePath2 string `json:"file_path"`
		Kind      string `json:"kind"`
		Name      string `json:"name"`
		Content   string `json:"content"`
	}](r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	fp := strings.TrimSpace(in.FilePath)
	if fp == "" {
		fp = strings.TrimSpace(in.FilePath2)
	}
	if in.Kind != "" {
		switch in.Kind {
		case "html", "markdown", "image", "audio", "video", "file", "diff":
		default:
			writeJSON(w, 400, map[string]string{"error": "kind 只能是 html、markdown、image、audio、video、file、diff"})
			return
		}
	}
	if fp != "" {
		text, err := s.rt.PublishArtifactFile(r.Context(), threadID, fp, in.Name, in.Kind)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]string{"result": text})
		return
	}
	if strings.TrimSpace(in.Name) == "" || strings.TrimSpace(in.Content) == "" {
		writeJSON(w, 400, map[string]string{"error": "请传入 file_path 上传本地单文件，或同时提供 name 与 content"})
		return
	}
	text, err := s.rt.PublishArtifact(r.Context(), threadID, in.Kind, in.Name, in.Content)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"result": text})
}

func (s *Server) handleGetArtifact(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.GetArtifact(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	if !s.requireProjectRead(w, r, a.ProjectID) {
		return
	}
	ver, err := s.store.ArtifactVersion(r.Context(), a.ID, a.CurrentVersion)
	if err != nil {
		writeErr(w, err)
		return
	}
	abs := filepath.Join(s.config().Server.ArtifactDir, filepath.FromSlash(ver.BlobRef))
	info, _ := os.Stat(abs)
	var size int64
	if info != nil {
		size = info.Size()
	}
	ct := artifactContentType(a.Kind, a.Name, ver.BlobRef)
	if a.Kind == "file" && isActiveArtifactContentType(ct) {
		ct = "application/octet-stream"
	}
	binary := isBinaryArtifactKind(a.Kind, a.Name, ver.BlobRef) || size > 4<<20
	content := ""
	if !binary {
		if body, err := os.ReadFile(abs); err == nil {
			content = string(body)
		}
	}
	writeJSONWithETag(w, r, map[string]any{
		"artifact": a,
		"version":  ver,
		"content":  content,
		"binary":   binary,
		"size":     size,
		"mime":     ct,
		"rawUrl":   "/api/artifacts/" + a.ID + "/raw",
	})
}

func isActiveArtifactContentType(ct string) bool {
	low := strings.ToLower(ct)
	return strings.HasPrefix(low, "text/html") ||
		strings.HasPrefix(low, "image/svg+xml") ||
		strings.HasPrefix(low, "application/xhtml+xml") ||
		strings.HasPrefix(low, "text/xml") ||
		strings.HasPrefix(low, "application/xml") ||
		strings.Contains(low, "javascript")
}

func (s *Server) resolveArtifactVersion(r *http.Request, a domain.Artifact) (domain.ArtifactVersion, error) {
	vNum := a.CurrentVersion
	if raw := strings.TrimSpace(r.URL.Query().Get("v")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			vNum = parsed
		}
	}
	return s.store.ArtifactVersion(r.Context(), a.ID, vNum)
}

func artifactServeMeta(a domain.Artifact, ver domain.ArtifactVersion, info os.FileInfo) (etag string, modTime time.Time) {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%s:%d", a.ID, ver.Version, ver.BlobRef, info.Size())))
	etag = `"` + hex.EncodeToString(sum[:12]) + `"`
	modTime = ver.CreatedAt
	if modTime.IsZero() {
		modTime = a.UpdatedAt
	}
	if modTime.IsZero() {
		modTime = info.ModTime()
	}
	return etag, modTime
}

func (s *Server) handlePreview(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.GetArtifact(r.Context(), r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if s.projectRole(r.Context(), s.principal(r), a.ProjectID) == "" {
		http.Error(w, "无权访问该项目", http.StatusForbidden)
		return
	}
	ver, err := s.resolveArtifactVersion(r, a)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	abs := filepath.Join(s.config().Server.ArtifactDir, filepath.FromSlash(ver.BlobRef))
	f, err := os.Open(abs)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// Always isolate preview in an opaque sandbox origin (without allow-same-origin) so even direct
	// top-level navigation cannot read AGU session cookies, localStorage, or call authenticated APIs.
	etag, modTime := artifactServeMeta(a, ver, info)
	w.Header().Set("Content-Security-Policy", "sandbox allow-scripts allow-forms allow-popups allow-modals allow-pointer-lock; default-src * data: blob: 'unsafe-inline' 'unsafe-eval'")
	w.Header().Set("Content-Type", artifactContentType(a.Kind, a.Name, ver.BlobRef))
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, no-cache")
	http.ServeContent(w, r, a.Name, modTime, f)
}

func (s *Server) handleArtifactRaw(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.GetArtifact(r.Context(), r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if s.projectRole(r.Context(), s.principal(r), a.ProjectID) == "" {
		http.Error(w, "无权访问该项目", http.StatusForbidden)
		return
	}
	ver, err := s.resolveArtifactVersion(r, a)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	abs := filepath.Join(s.config().Server.ArtifactDir, filepath.FromSlash(ver.BlobRef))
	f, err := os.Open(abs)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ct := artifactContentType(a.Kind, a.Name, ver.BlobRef)
	if a.Kind == "file" && isActiveArtifactContentType(ct) {
		ct = "application/octet-stream"
	}
	etag, modTime := artifactServeMeta(a, ver, info)
	w.Header().Set("Content-Type", ct)
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, no-cache")
	forceDownload := r.URL.Query().Get("download") == "1"
	if isActiveArtifactContentType(ct) {
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
		// HTML/XML/JS must always download on /raw (use /preview for sandboxed HTML rendering);
		// SVG keeps sandbox CSP so <img> renders safely while direct tab navigation cannot run scripts.
		if !strings.HasPrefix(strings.ToLower(ct), "image/svg+xml") {
			forceDownload = true
		}
	}
	if forceDownload {
		fname := filepath.Base(strings.TrimSpace(a.Name))
		if fname == "" || fname == "." {
			fname = a.ID + filepath.Ext(ver.BlobRef)
		}
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": fname}))
	}
	http.ServeContent(w, r, a.Name, modTime, f)
}

func (s *Server) handleAsk(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("id")
	t, ok := s.requireThreadWrite(w, r, threadID)
	if !ok {
		return
	}
	in, err := decode[struct {
		Question string                  `json:"question"`
		Options  []domain.DecisionOption `json:"options"`
	}](r)
	if err != nil || strings.TrimSpace(in.Question) == "" || len(in.Options) < 2 {
		writeJSON(w, 400, map[string]string{"error": "question 与至少两个选项不能为空"})
		return
	}
	dec, err := s.store.CreateDecision(r.Context(), t.ProjectID, threadID, in.Question, in.Options)
	if err != nil {
		writeErr(w, err)
		return
	}
	msg, err := s.store.AddMessage(r.Context(), storage.MessageInput{
		ProjectID: t.ProjectID, ThreadID: threadID, Role: "assistant", Kind: "decision",
		Body: in.Question, Refs: `["` + dec.ID + `"]`,
	})
	if err == nil {
		ev, _ := s.store.AppendEvent(r.Context(), t.ProjectID, threadID, "", "message.added", msg)
		s.hub.Publish(bus.FromEvent(ev))
	}
	ev, _ := s.store.AppendEvent(r.Context(), t.ProjectID, threadID, "", "decision.requested", dec)
	s.hub.Publish(bus.FromEvent(ev))
	writeJSON(w, 201, dec)
}

func (s *Server) handleGetDecision(w http.ResponseWriter, r *http.Request) {
	dec, err := s.store.GetDecision(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	if !s.requireProjectRead(w, r, dec.ProjectID) {
		return
	}
	writeJSON(w, 200, dec)
}

func (s *Server) handleDecide(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("id")
	if _, ok := s.requireThreadWrite(w, r, threadID); !ok {
		return
	}
	in, err := decode[struct {
		DecisionID string `json:"decisionId"`
		OptionID   string `json:"optionId"`
	}](r)
	if err != nil || in.DecisionID == "" || in.OptionID == "" {
		writeJSON(w, 400, map[string]string{"error": "decisionId 和 optionId 不能为空"})
		return
	}
	if err := s.rt.Decide(r.Context(), threadID, in.DecisionID, in.OptionID); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleChooseDecision(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	in, err := decode[struct {
		OptionID string `json:"optionId"`
	}](r)
	if err != nil || in.OptionID == "" {
		writeJSON(w, 400, map[string]string{"error": "optionId 不能为空"})
		return
	}
	dec, err := s.store.GetDecision(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !s.requireProjectWrite(w, r, dec.ProjectID) {
		return
	}
	if err := s.rt.Decide(r.Context(), dec.ThreadID, id, in.OptionID); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	updated, _ := s.store.GetDecision(r.Context(), id)
	writeJSON(w, 200, updated)
}

func (s *Server) handleDecidePermission(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	existing, err := s.store.GetPermission(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !s.requireProjectWrite(w, r, existing.ProjectID) {
		return
	}
	in, err := decode[struct {
		OptionID string `json:"optionId"`
	}](r)
	if err != nil || strings.TrimSpace(in.OptionID) == "" {
		writeJSON(w, 400, map[string]string{"error": "optionId 不能为空"})
		return
	}
	perm, err := s.rt.DecidePermission(r.Context(), id, in.OptionID)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, perm)
}

func (s *Server) handleMemories(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if !s.requireProjectRead(w, r, projectID) {
		return
	}
	mems, err := s.store.ListMemories(r.Context(), projectID)
	if err != nil {
		writeErr(w, err)
		return
	}
	if mems == nil {
		mems = []domain.Memory{}
	}
	writeJSONWithETag(w, r, mems)
}

func (s *Server) handleWriteMemory(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if !s.requireProjectWrite(w, r, projectID) {
		return
	}
	in, err := decode[struct {
		Path        string   `json:"path"`
		Title       string   `json:"title"`
		AppliesWhen string   `json:"appliesWhen"`
		Body        string   `json:"body"`
		Pinned      bool     `json:"pinned"`
		Scope       string   `json:"scope"`
		Source      string   `json:"source"`
		Sources     []string `json:"sources"`
	}](r)
	if err != nil || strings.TrimSpace(in.Path) == "" || strings.TrimSpace(in.Body) == "" {
		writeJSON(w, 400, map[string]string{"error": "path 和 body 不能为空"})
		return
	}
	targetPID := projectID
	if strings.EqualFold(strings.TrimSpace(in.Scope), "global") {
		if !s.requireAdmin(w, r) {
			return
		}
		if _, err := s.store.EnsureStudioProject(r.Context(), ""); err != nil {
			writeErr(w, err)
			return
		}
		targetPID = domain.StudioProjectID
	}
	if strings.TrimSpace(in.Title) == "" {
		in.Title = in.Path
	}
	srcJSON := "[]"
	if len(in.Sources) > 0 {
		if b, err := json.Marshal(in.Sources); err == nil {
			srcJSON = string(b)
		}
	}
	m, err := s.store.WriteMemory(r.Context(), targetPID, strings.TrimSpace(in.Path), strings.TrimSpace(in.Title),
		strings.TrimSpace(in.AppliesWhen), in.Body, srcJSON, "user", in.Pinned, firstNonEmpty(in.Source, "user"))
	if err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Publish(bus.Envelope{
		ProjectID: targetPID,
		Type:      "memory.committed",
		At:        time.Now().UTC(),
		Ephemeral: true,
	})
	if s.rt != nil && targetPID != domain.StudioProjectID {
		s.rt.MaybeScheduleConsolidation(r.Context(), targetPID)
	}
	writeJSON(w, 201, m)
}

func (s *Server) handlePromoteMemory(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	projectID := r.PathValue("id")
	in, err := decode[struct {
		Path       string `json:"path"`
		GlobalPath string `json:"globalPath"`
		Pinned     *bool  `json:"pinned"`
	}](r)
	if err != nil || strings.TrimSpace(in.Path) == "" {
		writeJSON(w, 400, map[string]string{"error": "path 不能为空"})
		return
	}
	m, err := s.store.PromoteMemoryToGlobal(r.Context(), projectID, strings.TrimSpace(in.Path), strings.TrimSpace(in.GlobalPath), in.Pinned)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Publish(bus.Envelope{
		ProjectID: domain.StudioProjectID,
		Type:      "memory.committed",
		At:        time.Now().UTC(),
		Ephemeral: true,
	})
	writeJSON(w, 200, m)
}

func (s *Server) handleMemoryStats(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if !s.requireProjectRead(w, r, projectID) {
		return
	}
	indexText, stats, err := s.store.MemoryIndexWithStats(r.Context(), projectID, 0, storage.DefaultMemoryIndexBudgetBytes)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{
		"bytes":        stats.Bytes,
		"budgetBytes":  stats.BudgetBytes,
		"totalCount":   stats.TotalCount,
		"pinnedCount":  stats.PinnedCount,
		"topicCount":   stats.TopicCount,
		"omittedCount": stats.OmittedCount,
		"needsCurator": stats.NeedsCurator,
		"indexPreview": indexText,
	})
}

func (s *Server) handlePinMemory(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if !s.requireProjectWrite(w, r, projectID) {
		return
	}
	in, err := decode[struct {
		Path   string `json:"path"`
		Pinned bool   `json:"pinned"`
	}](r)
	if err != nil || strings.TrimSpace(in.Path) == "" {
		writeJSON(w, 400, map[string]string{"error": "path 不能为空"})
		return
	}
	m, err := s.store.SetMemoryPinned(r.Context(), projectID, strings.TrimSpace(in.Path), in.Pinned)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Publish(bus.Envelope{
		ProjectID: projectID,
		Type:      "memory.committed",
		At:        time.Now().UTC(),
		Ephemeral: true,
	})
	writeJSON(w, 200, m)
}

func (s *Server) handleMemoryBody(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if !s.requireProjectRead(w, r, projectID) {
		return
	}
	rawPath := strings.TrimSpace(r.URL.Query().Get("path"))
	targetPID := projectID
	lookupPath := rawPath
	p := s.principal(r)
	if strings.HasPrefix(strings.ToLower(lookupPath), "global:") {
		if !p.IsAdmin && projectID != domain.StudioProjectID {
			if prj, perr := s.store.GetProject(r.Context(), projectID); perr != nil || !prj.InheritGlobalMemory {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "该项目未开启全局记忆继承"})
				return
			}
		}
		targetPID = domain.StudioProjectID
		lookupPath = strings.TrimSpace(lookupPath[len("global:"):])
	}
	m, v, err := s.store.MemoryByPath(r.Context(), targetPID, lookupPath)
	if err != nil {
		writeErr(w, err)
		return
	}
	if m == nil && targetPID != domain.StudioProjectID {
		if prj, perr := s.store.GetProject(r.Context(), projectID); perr == nil && prj.InheritGlobalMemory {
			if gm, gv, gerr := s.store.MemoryByPath(r.Context(), domain.StudioProjectID, lookupPath); gerr == nil && gm != nil {
				targetPID, m, v = domain.StudioProjectID, gm, gv
			}
		}
	}
	if m == nil {
		writeJSON(w, 404, map[string]string{"error": "记忆不存在"})
		return
	}
	_ = s.store.TouchMemory(r.Context(), targetPID, lookupPath)
	body := ""
	refs := []string{}
	if v != nil {
		body = v.Body
		_ = json.Unmarshal([]byte(v.SourceRefs), &refs)
	}
	type sourceInfo struct {
		ID        string    `json:"id"`
		Title     string    `json:"title"`
		Status    string    `json:"status"`
		UpdatedAt time.Time `json:"updatedAt"`
	}
	sources := []sourceInfo{}
	for _, ref := range refs {
		id := strings.TrimPrefix(strings.TrimSpace(ref), "thread:")
		if id == "" {
			continue
		}
		if t, err := s.store.GetThread(r.Context(), id); err == nil {
			if s.projectRole(r.Context(), p, t.ProjectID) != "" {
				sources = append(sources, sourceInfo{ID: t.ID, Title: t.Title, Status: t.Status, UpdatedAt: t.UpdatedAt})
			}
		}
	}
	writeJSONWithETag(w, r, map[string]any{"memory": m, "body": body, "sources": sources})
}

func (s *Server) handleDeleteMemory(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if !s.requireProjectWrite(w, r, projectID) {
		return
	}
	path := strings.TrimSpace(r.URL.Query().Get("path"))
	if path == "" {
		writeJSON(w, 400, map[string]string{"error": "path 不能为空"})
		return
	}
	if err := s.store.DeprecateMemory(r.Context(), projectID, path, "用户在工作台删除"); err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Publish(bus.Envelope{
		ProjectID: projectID,
		Type:      "memory.committed",
		At:        time.Now().UTC(),
		Ephemeral: true,
	})
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleConsolidate(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if !s.requireProjectWrite(w, r, projectID) {
		return
	}
	if _, err := s.store.GetProject(r.Context(), projectID); err != nil {
		writeErr(w, err)
		return
	}
	if err := s.store.EnqueueJob(r.Context(), projectID, "consolidate", projectID, map[string]string{}, 0); err != nil {
		writeErr(w, err)
		return
	}
	s.rt.Wake()
	writeJSON(w, 202, map[string]any{"ok": true})
}

func (s *Server) handleMemoryChanges(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if !s.requireProjectRead(w, r, projectID) {
		return
	}
	changes, err := s.store.ListMemoryChanges(r.Context(), projectID, 20)
	if err != nil {
		writeErr(w, err)
		return
	}
	if changes == nil {
		changes = []domain.MemoryChange{}
	}
	writeJSON(w, 200, changes)
}

func (s *Server) handleSearchMemoryAPI(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if !s.requireProjectRead(w, r, projectID) {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSON(w, 400, map[string]string{"error": "q 不能为空"})
		return
	}
	includeGlobal := false
	if projectID != domain.StudioProjectID {
		if prj, err := s.store.GetProject(r.Context(), projectID); err == nil && prj.InheritGlobalMemory {
			includeGlobal = true
		}
	}
	hits, err := s.store.SearchMemoryWithGlobal(r.Context(), projectID, includeGlobal, q, 12)
	if err != nil {
		writeErr(w, err)
		return
	}
	if hits == nil {
		hits = []storage.MemoryHit{}
	}
	writeJSON(w, 200, hits)
}

func (s *Server) handleSearchHistoryAPI(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if !s.requireProjectRead(w, r, projectID) {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSON(w, 400, map[string]string{"error": "q 不能为空"})
		return
	}
	msgs, err := s.store.SearchHistory(r.Context(), projectID, q, 12)
	if err != nil {
		writeErr(w, err)
		return
	}
	if msgs == nil {
		msgs = []domain.Message{}
	}
	writeJSON(w, 200, msgs)
}

func (s *Server) handleDocs(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if !s.requireProjectRead(w, r, projectID) {
		return
	}
	project, err := s.store.GetProject(r.Context(), projectID)
	if err != nil {
		writeErr(w, err)
		return
	}
	docs := agent.ProjectDocs(project.Root)
	if docs == nil {
		docs = []agent.DocInfo{}
	}
	writeJSONWithETag(w, r, docs)
}

func (s *Server) handleDocBody(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if !s.requireProjectRead(w, r, projectID) {
		return
	}
	project, err := s.store.GetProject(r.Context(), projectID)
	if err != nil {
		writeErr(w, err)
		return
	}
	body, err := agent.ReadDoc(project.Root, r.URL.Query().Get("path"))
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSONWithETag(w, r, map[string]string{"path": r.URL.Query().Get("path"), "body": body})
}

func imageMimeType(path string) (string, bool) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png", true
	case ".jpg", ".jpeg":
		return "image/jpeg", true
	case ".webp":
		return "image/webp", true
	case ".gif":
		return "image/gif", true
	case ".svg":
		return "image/svg+xml", true
	case ".bmp":
		return "image/bmp", true
	case ".ico":
		return "image/x-icon", true
	case ".avif":
		return "image/avif", true
	default:
		return "", false
	}
}

func (s *Server) resolveProjectDiskFile(r *http.Request) (absPath, cleanRel, previewPath string, info os.FileInfo, status int, errMsg string) {
	project, err := s.store.GetProject(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return "", "", "", nil, http.StatusNotFound, "项目不存在"
		}
		return "", "", "", nil, http.StatusInternalServerError, err.Error()
	}
	root := project.Root
	if threadID := strings.TrimSpace(r.URL.Query().Get("thread")); threadID != "" {
		if t, err := s.store.GetThread(r.Context(), threadID); err == nil && t.ProjectID == project.ID && strings.TrimSpace(t.WorkspaceRef) != "" {
			if st, err := os.Stat(t.WorkspaceRef); err == nil && st.IsDir() {
				root = t.WorkspaceRef
			}
		}
	}
	rel := strings.TrimSpace(r.URL.Query().Get("path"))
	if rel == "" {
		return "", "", "", nil, http.StatusBadRequest, "path 不能为空"
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", "", "", nil, http.StatusInternalServerError, "项目路径无效"
	}
	if from := strings.TrimSpace(r.URL.Query().Get("from")); from != "" &&
		!strings.HasPrefix(strings.ToLower(rel), "file:///") &&
		!filepath.IsAbs(filepath.FromSlash(rel)) {
		if _, fromRel, fStatus, _ := resolveProjectFilePath(absRoot, from); fStatus == 0 {
			joined := filepath.ToSlash(filepath.Join(filepath.Dir(fromRel), filepath.FromSlash(rel)))
			if jAbs, jClean, jStatus, _ := resolveProjectFilePath(absRoot, joined); jStatus == 0 {
				if jInfo, jErr := os.Stat(jAbs); jErr == nil && !jInfo.IsDir() {
					return jAbs, jClean, "", jInfo, 0, ""
				}
			}
		}
	}
	abs, clean, stCode, msg := resolveProjectFilePath(absRoot, rel)
	if stCode != 0 {
		// Allow read-only access to files inside linked git worktrees registered under this
		// project's own .git/worktrees/ metadata (e.g. agent-created parallel worktrees).
		if wtAbs, wtName, wtRel, wtInfo, ok := resolveLinkedWorktreeFile(absRoot, rel); ok {
			return wtAbs, wtRel, "/g/" + project.ID + "/" + wtName + "/" + wtRel, wtInfo, 0, ""
		}
		// Allow read-only access to Antigravity CLI session artifact files (e.g. screenshots / HTML
		// comparison pages saved under ~/.gemini/antigravity-cli/brain/<session-id>/).
		if bAbs, bSID, bRel, bInfo, ok := resolveBrainArtifactFile(rel); ok {
			p := s.principal(r)
			if !p.IsAdmin {
				th, terr := s.store.GetThreadByCLISessionID(r.Context(), bSID)
				if terr != nil || th.ProjectID != project.ID {
					return "", "", "", nil, http.StatusForbidden, "无权访问该会话产物"
				}
			}
			return bAbs, bRel, "/b/" + bSID + "/" + bRel, bInfo, 0, ""
		}
		return "", "", "", nil, stCode, msg
	}
	fi, err := os.Stat(abs)
	if err != nil || fi.IsDir() {
		if foundAbs, foundRel, ok := findFileInProject(absRoot, clean); ok {
			abs = foundAbs
			clean = foundRel
			fi, err = os.Stat(abs)
		}
	}
	if err != nil || fi.IsDir() {
		if wtAbs, wtName, wtRel, wtInfo, ok := findFileInLinkedWorktrees(absRoot, clean); ok {
			return wtAbs, wtRel, "/g/" + project.ID + "/" + wtName + "/" + wtRel, wtInfo, 0, ""
		}
		return "", "", "", nil, http.StatusNotFound, "文件不存在"
	}
	return abs, clean, "", fi, 0, ""
}

func (s *Server) handleProjectFile(w http.ResponseWriter, r *http.Request) {
	if !s.requireProjectRead(w, r, r.PathValue("id")) {
		return
	}
	abs, clean, previewPath, info, status, errMsg := s.resolveProjectDiskFile(r)
	if status != 0 {
		writeJSON(w, status, map[string]string{"error": errMsg})
		return
	}
	if _, isImg := imageMimeType(clean); isImg {
		writeJSON(w, 200, map[string]any{"path": clean, "kind": "image", "body": ""})
		return
	}
	isHTML := strings.HasSuffix(strings.ToLower(clean), ".html") || strings.HasSuffix(strings.ToLower(clean), ".htm")
	if isHTML && info.Size() > 2<<20 {
		// Large HTML bundles (e.g. single-file games) are rendered directly in the preview iframe
		// without serializing megabytes of HTML source into JSON.
		resp := map[string]any{"path": clean, "kind": "html", "body": "", "size": info.Size()}
		if previewPath != "" {
			resp["previewPath"] = previewPath
		}
		writeJSON(w, 200, resp)
		return
	}
	if info.Size() > 2<<20 {
		writeJSON(w, 400, map[string]string{"error": "文件超过 2MB"})
		return
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		writeJSON(w, 400, map[string]string{"error": "二进制文件暂不支持文本预览"})
		return
	}
	resp := map[string]any{"path": clean, "body": string(data)}
	if previewPath != "" {
		resp["previewPath"] = previewPath
	}
	writeJSONWithETag(w, r, resp)
}

func (s *Server) handleProjectFileRaw(w http.ResponseWriter, r *http.Request) {
	if !s.requireProjectRead(w, r, r.PathValue("id")) {
		return
	}
	abs, clean, _, info, status, errMsg := s.resolveProjectDiskFile(r)
	if status != 0 {
		http.Error(w, errMsg, status)
		return
	}
	if info.Size() > 25<<20 {
		http.Error(w, "文件超过 25MB", http.StatusBadRequest)
		return
	}
	if imgMime, ok := imageMimeType(clean); ok {
		serveImageWithOptionalThumb(w, r, abs, imgMime, s.config().Server.CacheDir)
		return
	}
	f, err := os.Open(abs)
	if err != nil {
		http.Error(w, "无法读取文件", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	if isActiveScriptableExt(filepath.Ext(abs)) {
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(abs)}))
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, filepath.Base(abs), info.ModTime(), f)
}

// brainArtifactRootsOverride is used by unit tests to inject isolated temp brain roots.
var brainArtifactRootsOverride []string

func allowedBrainArtifactRoots() []string {
	if len(brainArtifactRootsOverride) > 0 {
		return brainArtifactRootsOverride
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".gemini", "antigravity-cli", "brain"),
		filepath.Join(home, ".gemini", "antigravity", "brain"),
	}
}

func isSafeBrainSessionID(id string) bool {
	if len(id) < 8 || len(id) > 80 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func normalizeRawDiskPath(rawPath string) string {
	p := strings.TrimSpace(rawPath)
	if strings.HasPrefix(strings.ToLower(p), "file:///") {
		p = p[len("file:///"):]
		if len(p) < 2 || p[1] != ':' {
			p = "/" + p
		}
	}
	if len(p) >= 3 && p[0] == '/' && ((p[1] >= 'a' && p[1] <= 'z') || (p[1] >= 'A' && p[1] <= 'Z')) && p[2] == ':' {
		p = p[1:]
	}
	return filepath.Clean(filepath.FromSlash(p))
}

// resolveBrainArtifactFile safely resolves an absolute path or file:/// URI pointing into
// Antigravity's per-session brain artifact folder while blocking internal logs and traversal.
func resolveBrainArtifactFile(rawPath string) (absPath, sessionID, cleanRel string, info os.FileInfo, ok bool) {
	norm := normalizeRawDiskPath(rawPath)
	if !filepath.IsAbs(norm) {
		return "", "", "", nil, false
	}
	cand, err := filepath.Abs(norm)
	if err != nil {
		return "", "", "", nil, false
	}
	for _, root := range allowedBrainArtifactRoots() {
		absRoot, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(absRoot, cand)
		if err != nil {
			continue
		}
		clean := filepath.ToSlash(filepath.Clean(rel))
		if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
			continue
		}
		slash := strings.IndexByte(clean, '/')
		if slash <= 0 {
			continue
		}
		sid := clean[:slash]
		sub := clean[slash+1:]
		if !isSafeBrainSessionID(sid) || sub == "" || sub == "." {
			continue
		}
		lowSub := strings.ToLower(sub)
		if strings.HasPrefix(lowSub, ".system_generated/") || lowSub == ".system_generated" ||
			strings.HasPrefix(lowSub, ".user_uploaded/") || lowSub == ".user_uploaded" ||
			hasBlockedPathSegment(sub) || strings.HasSuffix(lowSub, ".metadata.json") {
			return "", "", "", nil, false
		}
		realRoot, rerr := filepath.EvalSymlinks(filepath.Join(absRoot, sid))
		if rerr != nil {
			return "", "", "", nil, false
		}
		realCand, cerr := filepath.EvalSymlinks(cand)
		if cerr != nil {
			return "", "", "", nil, false
		}
		if realSub, inside := relWithinRootDir(realRoot, realCand); !inside || hasBlockedPathSegment(realSub) {
			return "", "", "", nil, false
		}
		fi, err := os.Stat(realCand)
		if err != nil || fi.IsDir() || !fi.Mode().IsRegular() {
			return "", "", "", nil, false
		}
		return realCand, sid, sub, fi, true
	}
	return "", "", "", nil, false
}

func isSafeWorktreeName(name string) bool {
	if len(name) == 0 || len(name) > 120 || name == "." || name == ".." {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

func projectGitWorktreesDir(absProjectRoot string) string {
	gitPath := filepath.Join(absProjectRoot, ".git")
	fi, err := os.Stat(gitPath)
	if err != nil {
		return ""
	}
	if fi.IsDir() {
		return filepath.Join(gitPath, "worktrees")
	}
	raw, err := os.ReadFile(gitPath)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(strings.ToLower(line), "gitdir:") {
			continue
		}
		gdir := strings.TrimSpace(line[len("gitdir:"):])
		if gdir == "" {
			return ""
		}
		if !filepath.IsAbs(gdir) {
			gdir = filepath.Join(absProjectRoot, filepath.FromSlash(gdir))
		}
		gdir = filepath.Clean(gdir)
		if commRaw, cerr := os.ReadFile(filepath.Join(gdir, "commondir")); cerr == nil {
			comm := strings.TrimSpace(string(commRaw))
			if comm != "" {
				if !filepath.IsAbs(comm) {
					comm = filepath.Join(gdir, filepath.FromSlash(comm))
				}
				return filepath.Join(filepath.Clean(comm), "worktrees")
			}
		}
		return filepath.Join(gdir, "worktrees")
	}
	return ""
}

// projectLinkedWorktrees discovers active git worktrees registered in this project's own
// .git/worktrees/*/gitdir metadata without spawning subprocesses.
func projectLinkedWorktrees(absProjectRoot string) map[string]string {
	wtMetaDir := projectGitWorktreesDir(absProjectRoot)
	if wtMetaDir == "" {
		return nil
	}
	entries, err := os.ReadDir(wtMetaDir)
	if err != nil {
		return nil
	}
	out := make(map[string]string, len(entries))
	for _, ent := range entries {
		if !ent.IsDir() || !isSafeWorktreeName(ent.Name()) {
			continue
		}
		gdRaw, err := os.ReadFile(filepath.Join(wtMetaDir, ent.Name(), "gitdir"))
		if err != nil {
			continue
		}
		p := strings.TrimSpace(string(gdRaw))
		if p == "" {
			continue
		}
		p = filepath.Clean(filepath.FromSlash(p))
		if !filepath.IsAbs(p) {
			p = filepath.Join(wtMetaDir, ent.Name(), p)
		}
		if strings.EqualFold(filepath.Base(p), ".git") {
			p = filepath.Dir(p)
		}
		wtAbs, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		realWt, err := filepath.EvalSymlinks(wtAbs)
		if err != nil {
			continue
		}
		// Reject filesystem/drive roots from crafted .git/worktrees metadata.
		if filepath.Dir(realWt) == realWt {
			continue
		}
		if st, err := os.Stat(realWt); err == nil && st.IsDir() {
			out[ent.Name()] = realWt
		}
	}
	return out
}

func relWithinRootDir(absDir, absCand string) (string, bool) {
	if os.PathSeparator == '\\' {
		lowDir := strings.ToLower(absDir)
		lowCand := strings.ToLower(absCand)
		prefix := lowDir
		if !strings.HasSuffix(prefix, `\`) {
			prefix += `\`
		}
		if !strings.HasPrefix(lowCand, prefix) {
			return "", false
		}
		clean := filepath.ToSlash(filepath.Clean(absCand[len(prefix):]))
		if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
			return "", false
		}
		return clean, true
	}
	rel, err := filepath.Rel(absDir, absCand)
	if err != nil {
		return "", false
	}
	clean := filepath.ToSlash(filepath.Clean(rel))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", false
	}
	return clean, true
}

func resolveLinkedWorktreeFile(absProjectRoot, rawPath string) (absPath, wtName, cleanRel string, info os.FileInfo, ok bool) {
	norm := normalizeRawDiskPath(rawPath)
	if !filepath.IsAbs(norm) {
		return "", "", "", nil, false
	}
	cand, err := filepath.Abs(norm)
	if err != nil {
		return "", "", "", nil, false
	}
	realCand, err := filepath.EvalSymlinks(cand)
	if err != nil {
		return "", "", "", nil, false
	}
	wts := projectLinkedWorktrees(absProjectRoot)
	if len(wts) == 0 {
		return "", "", "", nil, false
	}
	names := make([]string, 0, len(wts))
	for k := range wts {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		wtDir := wts[name]
		clean, inside := relWithinRootDir(wtDir, realCand)
		if !inside {
			continue
		}
		if hasBlockedPathSegment(clean) {
			return "", "", "", nil, false
		}
		fi, err := os.Stat(realCand)
		if err != nil || fi.IsDir() || !fi.Mode().IsRegular() {
			return "", "", "", nil, false
		}
		return realCand, name, clean, fi, true
	}
	return "", "", "", nil, false
}

func findFileInLinkedWorktrees(absProjectRoot, cleanRel string) (absPath, wtName, foundRel string, info os.FileInfo, ok bool) {
	wts := projectLinkedWorktrees(absProjectRoot)
	if len(wts) == 0 {
		return "", "", "", nil, false
	}
	names := make([]string, 0, len(wts))
	for k := range wts {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		wtDir := wts[name]
		cand := filepath.Join(wtDir, filepath.FromSlash(cleanRel))
		if fi, err := os.Stat(cand); err == nil && !fi.IsDir() {
			return cand, name, cleanRel, fi, true
		}
		if fAbs, fRel, found := findFileInProject(wtDir, cleanRel); found {
			if fi, err := os.Stat(fAbs); err == nil && !fi.IsDir() {
				return fAbs, name, fRel, fi, true
			}
		}
	}
	return "", "", "", nil, false
}

func resolveProjectFilePath(absRoot, rawPath string) (absPath string, cleanRel string, errStatus int, errMsg string) {
	norm := normalizeRawDiskPath(rawPath)

	var cand string
	var err error
	if filepath.IsAbs(norm) {
		cand, err = filepath.Abs(norm)
	} else {
		cand, err = filepath.Abs(filepath.Join(absRoot, norm))
	}
	if err != nil {
		return "", "", 403, "路径无效"
	}
	rel, err := filepath.Rel(absRoot, cand)
	if err != nil {
		return "", "", 403, "路径超出项目目录"
	}
	clean := filepath.ToSlash(filepath.Clean(rel))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", "", 403, "路径超出项目目录"
	}
	if hasBlockedPathSegment(clean) {
		return "", "", 403, "该路径不允许打开"
	}
	if realRoot, rerr := filepath.EvalSymlinks(absRoot); rerr == nil {
		if realCand, cerr := filepath.EvalSymlinks(cand); cerr == nil {
			if realRel, inside := relWithinRootDir(realRoot, realCand); !inside || hasBlockedPathSegment(realRel) {
				return "", "", 403, "路径超出项目目录"
			}
			cand = realCand
		}
	}
	return cand, clean, 0, ""
}

// findFileInProject searches subdirectories of absRoot when a referenced relative path or
// bare filename (e.g. "ant-era-stage-a-standalone.html") lives in a nested folder like "apps/web/dist/".
func findFileInProject(absRoot, targetRel string) (string, string, bool) {
	want := strings.ToLower(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(targetRel)), "/"))
	if want == "" {
		return "", "", false
	}
	wantBase := strings.ToLower(filepath.Base(want))
	hasSlash := strings.Contains(want, "/")

	skipDirs := map[string]bool{
		".git": true, ".local": true, "node_modules": true, ".next": true,
		".cache": true, ".worktrees": true, "vendor": true, ".turbo": true,
	}

	var bestAbs, bestRel string
	bestScore := -1

	_ = filepath.WalkDir(absRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path == absRoot {
			return nil
		}
		rel, rerr := filepath.Rel(absRoot, path)
		if rerr != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		depth := strings.Count(relSlash, "/")
		if d.IsDir() {
			if skipDirs[strings.ToLower(d.Name())] || depth >= 6 {
				return filepath.SkipDir
			}
			return nil
		}
		lowerRel := strings.ToLower(relSlash)
		lowerBase := strings.ToLower(d.Name())

		matched := false
		score := 0
		if lowerRel == want {
			matched = true
			score = 100
		} else if hasSlash && strings.HasSuffix(lowerRel, "/"+want) {
			matched = true
			score = 80
		} else if !hasSlash && lowerBase == wantBase {
			matched = true
			score = 60
		}
		if !matched {
			return nil
		}
		if strings.Contains(lowerRel, "/dist/") || strings.HasPrefix(lowerRel, "dist/") ||
			strings.Contains(lowerRel, "/build/") || strings.HasPrefix(lowerRel, "build/") {
			score += 10
		}
		score -= depth
		if score > bestScore {
			bestScore = score
			bestAbs = path
			bestRel = relSlash
		}
		return nil
	})
	if bestScore < 0 {
		return "", "", false
	}
	return bestAbs, bestRel, true
}

const maxUploadBytes = 50 << 20 // 50 MB per uploaded file

func isInlineImageMime(m string) bool {
	base := strings.ToLower(strings.TrimSpace(strings.Split(m, ";")[0]))
	switch base {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return true
	default:
		return false
	}
}

func safeUploadExt(filename, detectedMime string) string {
	ext := strings.ToLower(filepath.Ext(strings.ReplaceAll(strings.TrimSpace(filename), "\\", "/")))
	if len(ext) > 1 && len(ext) <= 13 && ext[0] == '.' {
		ok := true
		for i := 1; i < len(ext); i++ {
			c := ext[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
				ok = false
				break
			}
		}
		if ok {
			return ext
		}
	}
	switch strings.ToLower(strings.TrimSpace(strings.Split(detectedMime, ";")[0])) {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "application/pdf":
		return ".pdf"
	case "application/zip":
		return ".zip"
	case "text/plain":
		return ".txt"
	default:
		return ".bin"
	}
}

func detectUploadMime(head []byte, ext, headerCT string) string {
	detected := strings.ToLower(strings.TrimSpace(strings.Split(http.DetectContentType(head), ";")[0]))
	if isInlineImageMime(detected) {
		return detected
	}
	if ext != "" {
		if byExt := mime.TypeByExtension(ext); byExt != "" {
			return strings.ToLower(strings.TrimSpace(strings.Split(byExt, ";")[0]))
		}
	}
	if headerCT != "" {
		hc := strings.ToLower(strings.TrimSpace(strings.Split(headerCT, ";")[0]))
		if hc != "" && hc != "application/octet-stream" {
			return hc
		}
	}
	if detected != "" {
		return detected
	}
	return "application/octet-stream"
}

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if !s.requireProjectWrite(w, r, projectID) {
		return
	}
	if _, err := s.store.GetProject(r.Context(), projectID); err != nil {
		writeErr(w, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes+(2<<20))
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeJSON(w, 400, map[string]string{"error": "解析上传失败或文件超过 50MB 上限"})
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	file, header, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "缺少 file 字段"})
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxUploadBytes+1))
	if err != nil || len(data) > maxUploadBytes {
		writeJSON(w, 400, map[string]string{"error": "单个文件不能超过 50MB"})
		return
	}
	head := data
	if len(head) > 512 {
		head = head[:512]
	}
	cleanName := filepath.Base(strings.ReplaceAll(strings.TrimSpace(header.Filename), "\\", "/"))
	if cleanName == "" || cleanName == "." || cleanName == "/" {
		cleanName = "file"
	}
	detected := http.DetectContentType(head)
	ext := safeUploadExt(cleanName, detected)
	mimeType := detectUploadMime(head, ext, header.Header.Get("Content-Type"))

	rel := filepath.Join(projectID, newUploadID()+ext)
	abs := filepath.Join(s.config().Server.UploadDir, rel)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		writeErr(w, err)
		return
	}
	if err := os.WriteFile(abs, data, 0o644); err != nil {
		writeErr(w, err)
		return
	}
	u, err := s.store.CreateUpload(r.Context(), projectID, filepath.ToSlash(rel), mimeType, cleanName, int64(len(data)))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 201, domain.Attachment{
		ID: u.ID, URL: "/api/uploads/" + u.ID, Mime: u.Mime, Name: u.Name, Size: u.Size,
	})
}

func (s *Server) handleServeUpload(w http.ResponseWriter, r *http.Request) {
	u, err := s.store.GetUpload(r.Context(), r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if !s.requireProjectRead(w, r, u.ProjectID) {
		return
	}
	cfg := s.config()
	abs := filepath.Join(cfg.Server.UploadDir, filepath.FromSlash(u.Path))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if isInlineImageMime(u.Mime) {
		serveImageWithOptionalThumb(w, r, abs, u.Mime, cfg.Server.CacheDir)
		return
	}
	info, err := os.Stat(abs)
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(abs)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	dlName := filepath.Base(strings.ReplaceAll(strings.TrimSpace(u.Name), "\\", "/"))
	if dlName == "" || dlName == "." {
		dlName = filepath.Base(abs)
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q; filename*=UTF-8''%s", dlName, url.PathEscape(dlName)))
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeContent(w, r, dlName, info.ModTime(), f)
}

func (s *Server) attachmentJSON(ctx context.Context, projectID string, ids []string) string {
	if len(ids) == 0 {
		return "[]"
	}
	var out []domain.Attachment
	for _, id := range ids {
		u, err := s.store.GetUpload(ctx, id)
		if err != nil || u.ProjectID != projectID {
			continue
		}
		out = append(out, domain.Attachment{
			ID: u.ID, URL: "/api/uploads/" + u.ID, Mime: u.Mime, Name: u.Name, Size: u.Size,
		})
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	webDir := s.config().Server.WebDir
	rawPath := strings.ReplaceAll(r.URL.Path, "\\", "/")
	clean := filepath.ToSlash(filepath.Clean("/" + rawPath))
	if clean == "/" || clean == "." {
		clean = "/index.html"
	}
	absWebDir, _ := filepath.Abs(webDir)
	target := filepath.Join(absWebDir, filepath.FromSlash(strings.TrimPrefix(clean, "/")))
	if _, inside := relWithinRootDir(absWebDir, target); inside {
		if info, err := os.Stat(target); err == nil && !info.IsDir() {
			if strings.HasSuffix(strings.ToLower(target), ".html") {
				w.Header().Set("Cache-Control", "no-cache")
			} else if strings.HasPrefix(clean, "/assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			http.ServeFile(w, r, target)
			return
		}
	}
	// SPA fallback to index.html for client-side routes
	index := filepath.Join(absWebDir, "index.html")
	if _, err := os.Stat(index); err == nil {
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, index)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(503)
	fmt.Fprint(w, `<!doctype html><html><body style="font-family:system-ui;background:#0b0d10;color:#e6edf3;padding:40px">
<h2>AGU 前端尚未构建</h2><p>请在 <code>apps/web</code> 目录运行 <code>npm install &amp;&amp; npm run build</code>。</p></body></html>`)
}

func newUploadID() string {
	var b [10]byte
	_, _ = rand.Read(b[:])
	return "upl_" + hex.EncodeToString(b[:])
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func clipText(s string, n int) string {
	r := []rune(strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}
