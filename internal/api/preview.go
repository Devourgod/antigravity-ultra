package api

import (
	"crypto/sha256"
	"encoding/hex"
	"html"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"agu/internal/config"
	"agu/internal/storage"
)

// ProjectWebPage describes a directly previewable HTML page discovered in the project directory.
type ProjectWebPage struct {
	Path      string    `json:"path"`
	Name      string    `json:"name"`
	Title     string    `json:"title"`
	Preview   string    `json:"preview,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
}

var htmlTitleRe = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

// PreviewServer serves project files on a dedicated origin (or same-origin sandboxed fallback),
// so generated pages get working execution without compromising the workbench origin.
type PreviewServer struct {
	store      *storage.Store
	cfgMu      sync.RWMutex
	cfg        config.Config
	cfgFn      func() config.Config
	sameOrigin bool
}

func NewPreview(store *storage.Store, cfg config.Config) *PreviewServer {
	return &PreviewServer{store: store, cfg: cfg}
}

func newSameOriginPreview(store *storage.Store, cfgFn func() config.Config) *PreviewServer {
	return &PreviewServer{store: store, cfgFn: cfgFn, sameOrigin: true}
}

func newExternalPreview(store *storage.Store, cfgFn func() config.Config) *PreviewServer {
	return &PreviewServer{store: store, cfgFn: cfgFn, sameOrigin: false}
}

func (p *PreviewServer) currentConfig() config.Config {
	if p.cfgFn != nil {
		return p.cfgFn()
	}
	p.cfgMu.RLock()
	defer p.cfgMu.RUnlock()
	return p.cfg
}

func (p *PreviewServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /p/{id}/{path...}", p.ServeProject)
	mux.HandleFunc("GET /w/{id}/{path...}", p.ServeWorktree)
	mux.HandleFunc("GET /b/{id}/{path...}", p.ServeBrain)
	mux.HandleFunc("GET /g/{id}/{wt}/{path...}", p.ServeGitWorktree)
	return withGzip(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		mux.ServeHTTP(w, r)
	}))
}

// resolvePreviewActor checks either an active user session cookie (`agu_session`) or
// legacy machine token (`agu_token` / `?token=` when multi-user accounts have not been set up).
func (p *PreviewServer) resolvePreviewActor(w http.ResponseWriter, r *http.Request) (userID string, isAdmin bool, ok bool) {
	if sesTok := extractSessionToken(r); sesTok != "" {
		if u, _, err := p.store.ResolveSession(r.Context(), sesTok); err == nil {
			return u.ID, u.Role == "admin", true
		}
	}
	userCount, _ := p.store.CountUsers(r.Context())
	cfg := p.currentConfig()
	token := strings.TrimSpace(cfg.Server.Token)
	internalToken := strings.TrimSpace(cfg.Server.InternalToken)
	if internalToken != "" && isLoopbackRequest(r) && constantTimeEquals(strings.TrimSpace(r.Header.Get("X-AGU-Token")), internalToken) {
		return "", true, true
	}
	if userCount > 0 {
		// Multi-user mode: require real session cookie (or direct loopback X-AGU-Token).
		if token != "" && isLoopbackRequest(r) && constantTimeEquals(strings.TrimSpace(r.Header.Get("X-AGU-Token")), token) {
			return "", true, true
		}
		return "", false, false
	}
	if token == "" {
		return "", true, true
	}
	qTok := strings.TrimSpace(r.URL.Query().Get("token"))
	got := qTok
	if got == "" {
		if c, err := r.Cookie("agu_token"); err == nil {
			got = strings.TrimSpace(c.Value)
		}
	}
	if !constantTimeEquals(got, token) {
		return "", false, false
	}
	if constantTimeEquals(qTok, token) {
		http.SetCookie(w, &http.Cookie{
			Name: "agu_token", Value: token, Path: "/",
			MaxAge: 30 * 24 * 3600, HttpOnly: true, Secure: isHTTPSRequest(r), SameSite: http.SameSiteLaxMode,
		})
	}
	return "", true, true
}

func (p *PreviewServer) authorizeProject(w http.ResponseWriter, r *http.Request, projectID string) bool {
	userID, isAdmin, ok := p.resolvePreviewActor(w, r)
	if !ok {
		http.Error(w, "需要登录后预览", http.StatusUnauthorized)
		return false
	}
	if isAdmin {
		return true
	}
	role, err := p.store.ProjectRoleForUser(r.Context(), projectID, userID)
	if err != nil || role == "" {
		http.Error(w, "无权预览该项目", http.StatusForbidden)
		return false
	}
	return true
}

func (p *PreviewServer) ServeProject(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if !p.authorizeProject(w, r, projectID) {
		return
	}
	project, err := p.store.GetProject(r.Context(), projectID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	p.serveRoot(w, r, project.Root)
}

// ServeWorktree serves a session's isolated tree, so a change can be played
// before it is merged.
func (p *PreviewServer) ServeWorktree(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := p.resolvePreviewActor(w, r); !ok {
		http.Error(w, "需要登录后预览", http.StatusUnauthorized)
		return
	}
	t, err := p.store.GetThread(r.Context(), r.PathValue("id"))
	if err != nil || strings.TrimSpace(t.WorkspaceRef) == "" {
		http.NotFound(w, r)
		return
	}
	if !p.authorizeProject(w, r, t.ProjectID) {
		return
	}
	p.serveRoot(w, r, t.WorkspaceRef)
}

// ServeBrain serves HTML/image artifacts generated inside an Antigravity CLI session's
// brain directory (e.g. comparison pages or screenshots) while blocking internal logs.
func (p *PreviewServer) ServeBrain(w http.ResponseWriter, r *http.Request) {
	userID, isAdmin, ok := p.resolvePreviewActor(w, r)
	if !ok {
		http.Error(w, "需要登录后预览", http.StatusUnauthorized)
		return
	}
	sid := strings.TrimSpace(r.PathValue("id"))
	if !isSafeBrainSessionID(sid) {
		http.Error(w, "invalid session id", http.StatusForbidden)
		return
	}
	if !isAdmin {
		th, err := p.store.GetThreadByCLISessionID(r.Context(), sid)
		if err != nil {
			http.Error(w, "无权访问该会话产物", http.StatusForbidden)
			return
		}
		role, rerr := p.store.ProjectRoleForUser(r.Context(), th.ProjectID, userID)
		if rerr != nil || role == "" {
			http.Error(w, "无权访问该会话产物", http.StatusForbidden)
			return
		}
	}
	rel := strings.ToLower(strings.TrimPrefix(filepath.ToSlash(filepath.Clean("/"+strings.ReplaceAll(r.PathValue("path"), "\\", "/"))), "/"))
	if strings.HasPrefix(rel, ".system_generated/") || rel == ".system_generated" ||
		strings.HasPrefix(rel, ".user_uploaded/") || rel == ".user_uploaded" ||
		strings.HasSuffix(rel, ".metadata.json") || hasBlockedPathSegment(rel) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	for _, root := range allowedBrainArtifactRoots() {
		dir := filepath.Join(root, sid)
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			p.serveRoot(w, r, dir)
			return
		}
	}
	http.NotFound(w, r)
}

// ServeGitWorktree serves previewable files (e.g. HTML pages or images) inside a
// linked git worktree registered under the project's own .git/worktrees/ metadata.
func (p *PreviewServer) ServeGitWorktree(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if !p.authorizeProject(w, r, projectID) {
		return
	}
	wtName := strings.TrimSpace(r.PathValue("wt"))
	if !isSafeWorktreeName(wtName) {
		http.Error(w, "invalid worktree name", http.StatusForbidden)
		return
	}
	project, err := p.store.GetProject(r.Context(), projectID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	absRoot, err := filepath.Abs(project.Root)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	wtDir, ok := projectLinkedWorktrees(absRoot)[wtName]
	if !ok || wtDir == "" {
		http.NotFound(w, r)
		return
	}
	p.serveRoot(w, r, wtDir)
}

func hasBlockedPathSegment(slashPath string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(slashPath), "/") {
		low := strings.ToLower(strings.TrimSpace(seg))
		if low == ".git" || low == ".local" {
			return true
		}
	}
	return false
}

func isActiveScriptableExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".html", ".htm", ".xhtml", ".svg", ".xml", ".mjs", ".js":
		return true
	default:
		return false
	}
}

func (p *PreviewServer) serveRoot(w http.ResponseWriter, r *http.Request, rootPath string) {
	rawPath := strings.ReplaceAll(r.PathValue("path"), "\\", "/")
	clean := strings.TrimPrefix(filepath.ToSlash(filepath.Clean("/"+rawPath)), "/")
	if clean == "" || clean == "." {
		clean = "index.html"
	}
	if hasBlockedPathSegment(clean) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	root, err := filepath.Abs(rootPath)
	if err != nil {
		http.Error(w, "bad root", http.StatusInternalServerError)
		return
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	abs, err := filepath.Abs(filepath.Join(root, filepath.FromSlash(clean)))
	if err != nil {
		http.Error(w, "path escapes project", http.StatusForbidden)
		return
	}
	if _, inside := relWithinRootDir(root, abs); !inside && !strings.EqualFold(abs, root) {
		http.Error(w, "path escapes project", http.StatusForbidden)
		return
	}
	info, err := os.Stat(abs)
	if err != nil {
		// If the caller requested root index.html (e.g. clicking the top Play button) or a
		// bare .html filename living under dist/apps/web/dist, redirect to the real nested path
		// so relative JS/CSS asset URLs inside that page still resolve cleanly.
		if targetRel, ok := findPreviewFallback(root, clean); ok && targetRel != clean {
			prefix := "/p/" + r.PathValue("id")
			if strings.HasPrefix(r.URL.Path, "/w/") {
				prefix = "/w/" + r.PathValue("id")
			} else if strings.HasPrefix(r.URL.Path, "/g/") {
				prefix = "/g/" + r.PathValue("id") + "/" + r.PathValue("wt")
			}
			dest := prefix + "/" + targetRel
			if r.URL.RawQuery != "" {
				dest += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, dest, http.StatusFound)
			return
		}
		http.NotFound(w, r)
		return
	}
	if info.IsDir() {
		abs = filepath.Join(abs, "index.html")
		info, err = os.Stat(abs)
		if err != nil {
			http.NotFound(w, r)
			return
		}
	}
	realAbs, err := filepath.EvalSymlinks(abs)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	realRel, inside := relWithinRootDir(realRoot, realAbs)
	if !inside || hasBlockedPathSegment(realRel) {
		http.Error(w, "path escapes project", http.StatusForbidden)
		return
	}
	if !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	if p.sameOrigin && isActiveScriptableExt(filepath.Ext(realAbs)) {
		// Force opaque origin on same-port workbench previews so untrusted HTML/SVG cannot read
		// AGU session cookies, localStorage, or invoke authenticated /api/* endpoints.
		w.Header().Set("Content-Security-Policy", "sandbox allow-scripts allow-forms allow-popups allow-modals allow-pointer-lock")
	}
	w.Header().Set("Cache-Control", "no-cache")
	f, err := os.Open(realAbs)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	// ServeContent avoids ServeFile's /index.html -> ./ redirect, which would
	// break relative asset URLs inside the preview iframe.
	http.ServeContent(w, r, filepath.Base(realAbs), info.ModTime(), f)
}

func findPreviewFallback(absRoot, clean string) (string, bool) {
	if clean == "index.html" {
		// 1. Prefer self-contained standalone HTML prototypes (work with zero base-path issues)
		var standalone, anyHTML string
		_ = filepath.WalkDir(absRoot, func(path string, d os.DirEntry, err error) error {
			if err != nil || path == absRoot {
				return nil
			}
			rel, rerr := filepath.Rel(absRoot, path)
			if rerr != nil {
				return nil
			}
			relSlash := filepath.ToSlash(rel)
			if d.IsDir() {
				name := strings.ToLower(d.Name())
				if name == ".git" || name == ".local" || name == "node_modules" || strings.Count(relSlash, "/") >= 5 {
					return filepath.SkipDir
				}
				return nil
			}
			low := strings.ToLower(d.Name())
			if strings.HasSuffix(low, ".html") {
				if strings.Contains(low, "standalone") {
					standalone = relSlash
					return filepath.SkipAll
				}
				if anyHTML == "" {
					anyHTML = relSlash
				}
			}
			return nil
		})
		if standalone != "" {
			return standalone, true
		}
		// 2. Common built web entrypoints
		for _, cand := range []string{
			"dist/index.html",
			"apps/web/dist/index.html",
			"build/index.html",
			"public/index.html",
			"apps/web/index.html",
		} {
			if info, err := os.Stat(filepath.Join(absRoot, filepath.FromSlash(cand))); err == nil && !info.IsDir() {
				return cand, true
			}
		}
		if anyHTML != "" {
			return anyHTML, true
		}
		return "", false
	}
	if strings.HasSuffix(strings.ToLower(clean), ".html") || strings.HasSuffix(strings.ToLower(clean), ".htm") {
		if _, foundRel, ok := findFileInProject(absRoot, clean); ok {
			return foundRel, true
		}
	}
	return "", false
}

type webPagesCacheEntry struct {
	pages      []ProjectWebPage
	at         time.Time
	refreshing bool
}

var (
	webPagesCacheMu sync.Mutex
	webPagesCache   = map[string]*webPagesCacheEntry{}
)

// scanProjectWebPages discovers previewable HTML pages in the project workspace for the 看板 (board),
// with a 30s fresh / 5m stale-while-revalidate in-memory cache so project switches never block on disk walks.
func scanProjectWebPages(root string) []ProjectWebPage {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return []ProjectWebPage{}
	}
	now := time.Now()
	webPagesCacheMu.Lock()
	entry, ok := webPagesCache[absRoot]
	if ok && now.Sub(entry.at) < 30*time.Second {
		pages := entry.pages
		webPagesCacheMu.Unlock()
		return pages
	}
	if ok && now.Sub(entry.at) < 5*time.Minute {
		pages := entry.pages
		if !entry.refreshing {
			entry.refreshing = true
			go func(r string) {
				fresh := scanProjectWebPagesUncached(r)
				webPagesCacheMu.Lock()
				webPagesCache[r] = &webPagesCacheEntry{pages: fresh, at: time.Now()}
				webPagesCacheMu.Unlock()
			}(absRoot)
		}
		webPagesCacheMu.Unlock()
		return pages
	}
	webPagesCacheMu.Unlock()

	fresh := scanProjectWebPagesUncached(absRoot)
	webPagesCacheMu.Lock()
	webPagesCache[absRoot] = &webPagesCacheEntry{pages: fresh, at: time.Now()}
	webPagesCacheMu.Unlock()
	return fresh
}

func scanProjectWebPagesUncached(absRoot string) []ProjectWebPage {
	type candidate struct {
		page           ProjectWebPage
		dir            string
		hash           string
		usesRootAssets bool
	}
	var cands []candidate
	dirHasSelfContained := map[string]bool{}

	_ = filepath.WalkDir(absRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil || path == absRoot {
			return nil
		}
		rel, rerr := filepath.Rel(absRoot, path)
		if rerr != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if d.IsDir() {
			name := strings.ToLower(d.Name())
			if name == ".git" || name == ".local" || name == ".worktrees" || name == "worktrees" ||
				name == "node_modules" || name == ".next" || name == "vendor" || name == "__pycache__" ||
				name == "coverage" || name == ".cache" || name == "tmp" || name == ".tmp" ||
				name == "taptap-h5" || name == "qq-feedback" || name == "apk" || name == "android" ||
				name == "ios" || name == "backups" || name == "builds" ||
				strings.HasPrefix(name, "worktree-") || strings.Count(relSlash, "/") >= 4 {
				return filepath.SkipDir
			}
			return nil
		}
		low := strings.ToLower(d.Name())
		if !strings.HasSuffix(low, ".html") && !strings.HasSuffix(low, ".htm") {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil || info.IsDir() || info.Size() == 0 {
			return nil
		}
		f, ferr := os.Open(path)
		if ferr != nil {
			return nil
		}
		headBuf := make([]byte, 8192)
		n, _ := f.Read(headBuf)
		head := string(headBuf[:n])
		headLow := strings.ToLower(head)

		// Skip raw unbuilt Vite/CRA dev HTML templates that cannot run standalone via static preview.
		if strings.Contains(headLow, `src="/src/`) ||
			strings.Contains(headLow, `src="./src/`) ||
			strings.Contains(headLow, `src='/src/`) ||
			strings.Contains(headLow, `src='./src/`) ||
			strings.Contains(headLow, `/@vite/client`) {
			_ = f.Close()
			return nil
		}

		// Compute content hash (up to 4MB) for deduplicating identical alias copies in the same directory.
		h := sha256.New()
		_, _ = h.Write(headBuf[:n])
		if info.Size() <= 4<<20 {
			_, _ = io.Copy(h, f)
		}
		_ = f.Close()

		usesRootAssets := strings.Contains(headLow, `src="/assets/`) ||
			strings.Contains(headLow, `href="/assets/`) ||
			strings.Contains(headLow, `src='/assets/`) ||
			strings.Contains(headLow, `href='/assets/`)

		title := d.Name()
		if m := htmlTitleRe.FindStringSubmatch(head); len(m) > 1 {
			cleaned := strings.Join(strings.Fields(html.UnescapeString(m[1])), " ")
			if cleaned != "" {
				title = clipText(cleaned, 72)
			}
		}

		dir := filepath.ToSlash(filepath.Dir(relSlash))
		if !usesRootAssets {
			dirHasSelfContained[dir] = true
		}
		cands = append(cands, candidate{
			page: ProjectWebPage{
				Path:      relSlash,
				Name:      d.Name(),
				Title:     title,
				Preview:   relSlash,
				UpdatedAt: info.ModTime().UTC(),
			},
			dir:            dir,
			hash:           hex.EncodeToString(h.Sum(nil)),
			usesRootAssets: usesRootAssets,
		})
		return nil
	})

	// Filter out broken nested dist/index.html that relies on root-absolute /assets/
	filtered := make([]candidate, 0, len(cands))
	for _, c := range cands {
		if c.usesRootAssets && (dirHasSelfContained[c.dir] || strings.Contains(c.page.Path, "/")) {
			continue
		}
		filtered = append(filtered, c)
	}

	// Deduplicate byte-identical copies in the same directory (e.g. legacy stage-a alias of v2 build)
	isLegacyAlias := func(name string) bool {
		l := strings.ToLower(name)
		return strings.Contains(l, "stage-a") || strings.Contains(l, "legacy") || strings.Contains(l, "old") || strings.Contains(l, "backup")
	}
	byKey := map[string]candidate{}
	for _, c := range filtered {
		key := c.dir + "|" + c.hash
		prev, exists := byKey[key]
		if !exists {
			byKey[key] = c
			continue
		}
		prevLegacy := isLegacyAlias(prev.page.Name)
		curLegacy := isLegacyAlias(c.page.Name)
		if prevLegacy && !curLegacy {
			byKey[key] = c
		} else if prevLegacy == curLegacy {
			if c.page.UpdatedAt.After(prev.page.UpdatedAt) ||
				(c.page.UpdatedAt.Equal(prev.page.UpdatedAt) && c.page.Name > prev.page.Name) {
				byKey[key] = c
			}
		}
	}

	out := make([]ProjectWebPage, 0, len(byKey))
	for _, c := range byKey {
		out = append(out, c.page)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > 12 {
		out = out[:12]
	}
	return out
}
