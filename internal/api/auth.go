package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"agu/internal/domain"
	"agu/internal/storage"
)

type principalCtxKey struct{}

// Principal represents the authenticated actor for the current HTTP request.
type Principal struct {
	UserID      string `json:"id,omitempty"`
	Username    string `json:"username,omitempty"`
	DisplayName string `json:"displayName,omitempty"`
	Role        string `json:"role"` // admin | user | node
	IsAdmin     bool   `json:"isAdmin"`
	AuthKind    string `json:"authKind"` // session | token | local | node
	NodeID      string `json:"nodeId,omitempty"`
	NodeName    string `json:"nodeName,omitempty"`
}

type loginRateLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
}

func newLoginRateLimiter() *loginRateLimiter {
	return &loginRateLimiter{attempts: map[string][]time.Time{}}
}

func (l *loginRateLimiter) pruneLocked(cutoff time.Time) {
	for k, list := range l.attempts {
		kept := list[:0]
		for _, ts := range list {
			if ts.After(cutoff) {
				kept = append(kept, ts)
			}
		}
		if len(kept) == 0 {
			delete(l.attempts, k)
		} else {
			l.attempts[k] = kept
		}
	}
}

func (l *loginRateLimiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := time.Now().Add(-5 * time.Minute)
	if len(l.attempts) > 1024 {
		l.pruneLocked(cutoff)
	}
	kept := l.attempts[key][:0]
	for _, ts := range l.attempts[key] {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) == 0 {
		delete(l.attempts, key)
		return true
	}
	l.attempts[key] = kept
	return len(kept) < 10
}

func (l *loginRateLimiter) recordFailure(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.attempts) >= 4096 {
		l.pruneLocked(time.Now().Add(-5 * time.Minute))
		if len(l.attempts) >= 4096 {
			// Evict oldest map entry defensively under flood.
			for k := range l.attempts {
				delete(l.attempts, k)
				break
			}
		}
	}
	l.attempts[key] = append(l.attempts[key], time.Now())
}

func (l *loginRateLimiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, key)
}

func isTrustedProxyAddr(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate()
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || host == "" {
		host = r.RemoteAddr
	}
	// Only honor forwarded headers when the direct peer is a local/private reverse proxy.
	// Use CF-Connecting-IP or the rightmost X-Forwarded-For hop added by the proxy.
	if isTrustedProxyAddr(r.RemoteAddr) {
		if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
			return cf
		}
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			parts := strings.Split(xff, ",")
			for i := len(parts) - 1; i >= 0; i-- {
				cand := strings.TrimSpace(parts[i])
				if cand != "" {
					return cand
				}
			}
		}
		if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
			return xri
		}
	}
	return host
}

func hasProxyHeaders(r *http.Request) bool {
	for _, h := range []string{
		"X-Forwarded-For", "X-Real-IP", "Forwarded",
		"CF-Connecting-IP", "True-Client-IP", "X-Forwarded-Host", "X-Forwarded-Proto",
	} {
		if strings.TrimSpace(r.Header.Get(h)) != "" {
			return true
		}
	}
	return false
}

func isLoopbackRequest(r *http.Request) bool {
	// If coming through a reverse proxy, never treat as direct loopback.
	if hasProxyHeaders(r) {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func isLocalOrPrivateHost(hostHeader string) bool {
	h := strings.TrimSpace(hostHeader)
	if h == "" {
		return true
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	h = strings.ToLower(strings.Trim(h, "[]"))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}

func originMatchesRequest(r *http.Request, rawOrigin string) bool {
	u, err := url.Parse(strings.TrimSpace(rawOrigin))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	expectedScheme := "http"
	if isHTTPSRequest(r) {
		expectedScheme = "https"
	}
	if !strings.EqualFold(u.Scheme, expectedScheme) {
		return false
	}
	reqHost := strings.TrimSpace(r.Host)
	if fwdHost := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); fwdHost != "" && isTrustedProxyAddr(r.RemoteAddr) {
		if idx := strings.IndexByte(fwdHost, ','); idx > 0 {
			fwdHost = strings.TrimSpace(fwdHost[:idx])
		}
		if strings.EqualFold(u.Host, fwdHost) {
			return true
		}
	}
	return strings.EqualFold(u.Host, reqHost)
}

func isStateChangingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func isHTTPSRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	proto := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")))
	return proto == "https"
}

func constantTimeEquals(a, b string) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func extractSessionToken(r *http.Request) string {
	if c, err := r.Cookie("agu_session"); err == nil && strings.TrimSpace(c.Value) != "" {
		return strings.TrimSpace(c.Value)
	}
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return ""
}

func extractLegacyToken(r *http.Request) string {
	if t := strings.TrimSpace(r.Header.Get("X-AGU-Token")); t != "" {
		return t
	}
	if t := strings.TrimSpace(r.URL.Query().Get("token")); t != "" {
		return t
	}
	if c, err := r.Cookie("agu_token"); err == nil && strings.TrimSpace(c.Value) != "" {
		return strings.TrimSpace(c.Value)
	}
	return ""
}

func extractNodeToken(r *http.Request) string {
	if t := strings.TrimSpace(r.Header.Get("X-AGU-Node-Token")); t != "" {
		return t
	}
	if r.URL.Path == "/api/nodes/ws" {
		if t := strings.TrimSpace(r.URL.Query().Get("node_token")); t != "" {
			return t
		}
	}
	return ""
}

// isNodeAllowedEndpoint enforces a strict least-privilege allowlist for remote node tokens.
// Node principals MUST NOT access /api/admin/*, /api/settings*, /api/nodes CRUD, /api/auth/*, etc.
func isNodeAllowedEndpoint(method, rawPath string) bool {
	if strings.Contains(rawPath, "..") {
		return false
	}
	// 1. Reverse WebSocket endpoint & remote binary self-update endpoints
	if rawPath == "/api/nodes/ws" || rawPath == "/api/nodes/binary/meta" || rawPath == "/api/nodes/binary/download" {
		return method == http.MethodGet
	}
	// Explicitly block all other /api/nodes*, /api/admin*, /api/settings*, /api/auth*
	if strings.HasPrefix(rawPath, "/api/admin") ||
		strings.HasPrefix(rawPath, "/api/settings") ||
		strings.HasPrefix(rawPath, "/api/nodes") ||
		strings.HasPrefix(rawPath, "/api/auth") {
		return false
	}
	// 2. Upload download for remote attachment staging
	if strings.HasPrefix(rawPath, "/api/uploads/") {
		rest := strings.TrimPrefix(rawPath, "/api/uploads/")
		return method == http.MethodGet && rest != "" && !strings.Contains(rest, "/")
	}
	// 3. Project list (read-only for MCP)
	if rawPath == "/api/projects" {
		return method == http.MethodGet
	}
	// 4. Thread MCP endpoints (/api/threads/{id}*)
	if strings.HasPrefix(rawPath, "/api/threads/") {
		rest := strings.TrimPrefix(rawPath, "/api/threads/")
		return rest != ""
	}
	// 5. Project-scoped MCP tool endpoints
	if strings.HasPrefix(rawPath, "/api/projects/") {
		rest := strings.TrimPrefix(rawPath, "/api/projects/")
		slash := strings.IndexByte(rest, '/')
		if slash <= 0 {
			return false
		}
		sub := rest[slash:]
		switch {
		case sub == "/search/memory" && method == http.MethodGet:
			return true
		case sub == "/search/history" && method == http.MethodGet:
			return true
		case sub == "/memories" && (method == http.MethodGet || method == http.MethodPost || method == http.MethodDelete):
			return true
		case sub == "/memories/body" && method == http.MethodGet:
			return true
		case sub == "/memories/stats" && method == http.MethodGet:
			return true
		case sub == "/memories/pin" && method == http.MethodPatch:
			return true
		case sub == "/threads" && (method == http.MethodGet || method == http.MethodPost):
			return true
		case sub == "/messages" && method == http.MethodPost:
			return true
		default:
			return false
		}
	}
	return false
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, rawToken string) {
	http.SetCookie(w, &http.Cookie{
		Name:     "agu_session",
		Value:    rawToken,
		Path:     "/",
		MaxAge:   30 * 24 * 3600,
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     "agu_session",
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) resolvePrincipal(r *http.Request) (Principal, bool, bool) {
	userCount, err := s.store.CountUsers(r.Context())
	if err != nil {
		userCount = 0
	}
	hasUsers := userCount > 0

	// 0. Remote node token (X-AGU-Node-Token header, or ?node_token= on /api/nodes/ws).
	// Checked first so a node token never escalates to open localhost admin, and an invalid
	// node token fails closed instead of falling through.
	if nodeTok := extractNodeToken(r); nodeTok != "" {
		if node, err := s.store.ResolveNodeByToken(r.Context(), nodeTok); err == nil {
			return Principal{
				Username:    "node:" + node.ID,
				DisplayName: node.Name,
				Role:        "node",
				IsAdmin:     false,
				AuthKind:    "node",
				NodeID:      node.ID,
				NodeName:    node.Name,
			}, true, hasUsers
		}
		return Principal{}, false, hasUsers
	}

	// 1. Real user session cookie / Bearer token always takes precedence.
	if sesTok := extractSessionToken(r); sesTok != "" {
		if u, _, err := s.store.ResolveSession(r.Context(), sesTok); err == nil {
			return Principal{
				UserID:      u.ID,
				Username:    u.Username,
				DisplayName: u.DisplayName,
				Role:        u.Role,
				IsAdmin:     u.Role == domain.UserRoleAdmin,
				AuthKind:    "session",
			}, true, hasUsers
		}
	}

	// 2. Internal loopback token (always generated at startup for `agu mcp-serve` even in loopback + multi-user mode).
	cfg := s.config()
	if internalTok := strings.TrimSpace(cfg.Server.InternalToken); internalTok != "" {
		hdrTok := strings.TrimSpace(r.Header.Get("X-AGU-Token"))
		if isLoopbackRequest(r) && constantTimeEquals(hdrTok, internalTok) {
			return Principal{
				Username:    "system",
				DisplayName: "系统",
				Role:        domain.UserRoleAdmin,
				IsAdmin:     true,
				AuthKind:    "token",
			}, true, hasUsers
		}
	}

	// 3. Machine token (X-AGU-Token / ?token= / agu_token):
	//    - Before multi-user accounts exist: works across LAN/local just like before.
	//    - Once multi-user accounts exist: ONLY honored via X-AGU-Token header on direct loopback
	//      (so internal `agu mcp-serve` and local CLI continue to work while remote users MUST log in).
	serverToken := strings.TrimSpace(cfg.Server.Token)
	if serverToken != "" {
		if hasUsers {
			hdrTok := strings.TrimSpace(r.Header.Get("X-AGU-Token"))
			if isLoopbackRequest(r) && constantTimeEquals(hdrTok, serverToken) {
				return Principal{
					Username:    "system",
					DisplayName: "系统",
					Role:        domain.UserRoleAdmin,
					IsAdmin:     true,
					AuthKind:    "token",
				}, true, hasUsers
			}
			return Principal{}, false, hasUsers
		}
		if constantTimeEquals(extractLegacyToken(r), serverToken) {
			return Principal{
				Username:    "local-admin",
				DisplayName: "本地管理员",
				Role:        domain.UserRoleAdmin,
				IsAdmin:     true,
				AuthKind:    "token",
			}, true, hasUsers
		}
		return Principal{}, false, hasUsers
	}

	// 4. No users and no server token (pure localhost mode): open local admin (block DNS rebinding).
	if !hasUsers {
		if isLoopbackRequest(r) && !isLocalOrPrivateHost(r.Host) {
			return Principal{}, false, hasUsers
		}
		return Principal{
			Username:    "local-admin",
			DisplayName: "本地管理员",
			Role:        domain.UserRoleAdmin,
			IsAdmin:     true,
			AuthKind:    "local",
		}, true, hasUsers
	}

	return Principal{}, false, hasUsers
}

func (s *Server) principal(r *http.Request) Principal {
	if p, ok := r.Context().Value(principalCtxKey{}).(Principal); ok {
		return p
	}
	return Principal{}
}

func (s *Server) withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")

		path := r.URL.Path
		cfg := s.config()
		// Block cross-origin / cross-port / same-site sibling CSRF on all state-changing API requests.
		if strings.HasPrefix(path, "/api/") && isStateChangingMethod(r.Method) {
			if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" && sfs != "same-origin" && sfs != "none" {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "拒绝跨源状态变更请求"})
				return
			}
			if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && !originMatchesRequest(r, origin) {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "请求来源不匹配"})
				return
			}
		}
		// Legacy ?token= capture cookie when single-user LAN mode is active.
		if (path == "/" || path == "/index.html") && strings.TrimSpace(cfg.Server.Token) != "" {
			if q := strings.TrimSpace(r.URL.Query().Get("token")); constantTimeEquals(q, strings.TrimSpace(cfg.Server.Token)) {
				http.SetCookie(w, &http.Cookie{
					Name: "agu_token", Value: q, Path: "/",
					MaxAge: 30 * 24 * 3600, HttpOnly: true, Secure: isHTTPSRequest(r), SameSite: http.SameSiteLaxMode,
				})
			}
		}

		// Public endpoints: health, auth login/setup/invite, and static SPA assets so the React login gate loads cleanly.
		isPublic := path == "/api/health" ||
			path == "/api/auth/me" ||
			path == "/api/auth/setup" ||
			path == "/api/auth/login" ||
			path == "/api/auth/logout" ||
			path == "/api/auth/accept-invite" ||
			strings.HasPrefix(path, "/api/auth/invite/") ||
			(!strings.HasPrefix(path, "/api/") && !strings.HasPrefix(path, "/p/") && !strings.HasPrefix(path, "/w/") && !strings.HasPrefix(path, "/b/") && !strings.HasPrefix(path, "/g/"))

		p, ok, _ := s.resolvePrincipal(r)
		if ok {
			if p.AuthKind == "node" && !isNodeAllowedEndpoint(r.Method, path) {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "节点令牌无权访问此接口"})
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), principalCtxKey{}, p))
		}
		if !isPublic && !ok {
			if strings.HasPrefix(path, "/api/") {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "需要登录或访问令牌"})
			} else {
				http.Error(w, "需要登录后查看", http.StatusUnauthorized)
			}
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	p := s.principal(r)
	if !p.IsAdmin {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "仅管理员可执行此操作"})
		return false
	}
	return true
}

func (s *Server) projectRole(ctx context.Context, p Principal, projectID string) string {
	if p.IsAdmin {
		return domain.ProjectRoleAdmin
	}
	if p.AuthKind == "node" {
		if projectID == "" {
			return ""
		}
		if projectID == domain.StudioProjectID {
			return domain.ProjectRoleViewer
		}
		return domain.ProjectRoleMember
	}
	if p.UserID == "" || projectID == "" {
		return ""
	}
	role, err := s.store.ProjectRoleForUser(ctx, projectID, p.UserID)
	if err != nil {
		return ""
	}
	return role
}

func (s *Server) requireProjectRead(w http.ResponseWriter, r *http.Request, projectID string) bool {
	role := s.projectRole(r.Context(), s.principal(r), projectID)
	if role == "" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "无权访问该项目"})
		return false
	}
	return true
}

func (s *Server) requireProjectWrite(w http.ResponseWriter, r *http.Request, projectID string) bool {
	role := s.projectRole(r.Context(), s.principal(r), projectID)
	if role != domain.ProjectRoleAdmin && role != domain.ProjectRoleMember {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "当前账号对该项目仅有只读权限"})
		return false
	}
	return true
}

func (s *Server) requireThreadRead(w http.ResponseWriter, r *http.Request, threadID string) (domain.Thread, bool) {
	t, err := s.store.GetThread(r.Context(), threadID)
	if err != nil {
		writeErr(w, err)
		return domain.Thread{}, false
	}
	if !s.requireProjectRead(w, r, t.ProjectID) {
		return domain.Thread{}, false
	}
	return t, true
}

func (s *Server) requireThreadWrite(w http.ResponseWriter, r *http.Request, threadID string) (domain.Thread, bool) {
	t, err := s.store.GetThread(r.Context(), threadID)
	if err != nil {
		writeErr(w, err)
		return domain.Thread{}, false
	}
	if !s.requireProjectWrite(w, r, t.ProjectID) {
		return domain.Thread{}, false
	}
	return t, true
}

// ---------- Auth & Invite HTTP Handlers ----------

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	p, ok, hasUsers := s.resolvePrincipal(r)
	cfg := s.config()
	previewPort := ""
	if _, port, err := net.SplitHostPort(cfg.Server.PreviewListen); err == nil {
		previewPort = port
	}
	resp := map[string]any{
		"authEnabled":     hasUsers,
		"tokenRequired":   !hasUsers && strings.TrimSpace(cfg.Server.Token) != "",
		"authenticated":   ok,
		"samePortPreview": true,
		"previewPort":     previewPort,
		"previewOrigin":   strings.TrimRight(strings.TrimSpace(cfg.Server.PreviewOrigin), "/"),
	}
	if ok {
		resp["user"] = p
	}
	writeJSON(w, 200, resp)
}

func (s *Server) handleAuthSetup(w http.ResponseWriter, r *http.Request) {
	if isLoopbackRequest(r) && !isLocalOrPrivateHost(r.Host) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "非法 Host 请求"})
		return
	}
	count, err := s.store.CountUsers(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	if count > 0 {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "系统已初始化管理员，请直接登录"})
		return
	}
	// If a server token is configured, require either the token or loopback to prevent public hijacking.
	serverTok := strings.TrimSpace(s.config().Server.Token)
	if serverTok != "" && !isLoopbackRequest(r) && !constantTimeEquals(extractLegacyToken(r), serverTok) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "首次初始化管理员需要提供本机访问令牌"})
		return
	}
	in, err := decode[struct {
		Username    string `json:"username"`
		DisplayName string `json:"displayName"`
		Password    string `json:"password"`
	}](r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	u, err := s.store.CreateInitialAdmin(r.Context(), in.Username, in.DisplayName, in.Password)
	if err != nil {
		if errors.Is(err, storage.ErrUserExists) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "系统已初始化管理员，请直接登录"})
			return
		}
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	rawSes, err := s.store.CreateSession(r.Context(), u.ID, "setup", 30*24*time.Hour)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.setSessionCookie(w, r, rawSes)
	writeJSON(w, 201, map[string]any{
		"user": Principal{
			UserID: u.ID, Username: u.Username, DisplayName: u.DisplayName,
			Role: u.Role, IsAdmin: true, AuthKind: "session",
		},
	})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	ipKey := "ip:" + clientIP(r)
	if !s.limiter.allow(ipKey) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "登录失败次数过多，请 5 分钟后再试"})
		return
	}
	in, err := decode[struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}](r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	userKey := "user:" + strings.ToLower(strings.TrimSpace(in.Username))
	if userKey != "user:" && !s.limiter.allow(userKey) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "该账号登录失败次数过多，请 5 分钟后再试"})
		return
	}
	u, err := s.store.AuthenticateUser(r.Context(), in.Username, in.Password)
	if err != nil {
		s.limiter.recordFailure(ipKey)
		if userKey != "user:" {
			s.limiter.recordFailure(userKey)
		}
		status := http.StatusUnauthorized
		if errors.Is(err, storage.ErrUserDisabled) {
			status = http.StatusForbidden
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	s.limiter.reset(ipKey)
	if userKey != "user:" {
		s.limiter.reset(userKey)
	}
	rawSes, err := s.store.CreateSession(r.Context(), u.ID, clipText(r.UserAgent(), 80), 30*24*time.Hour)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.setSessionCookie(w, r, rawSes)
	writeJSON(w, 200, map[string]any{
		"user": Principal{
			UserID: u.ID, Username: u.Username, DisplayName: u.DisplayName,
			Role: u.Role, IsAdmin: u.Role == domain.UserRoleAdmin, AuthKind: "session",
		},
	})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if tok := extractSessionToken(r); tok != "" {
		_ = s.store.DeleteSession(r.Context(), tok)
	}
	s.clearSessionCookie(w, r)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleAuthPassword(w http.ResponseWriter, r *http.Request) {
	p := s.principal(r)
	if p.UserID == "" {
		writeJSON(w, 400, map[string]string{"error": "当前未以账号登录"})
		return
	}
	pwKey := "pw:" + p.UserID
	if !s.limiter.allow(pwKey) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "密码验证失败次数过多，请 5 分钟后再试"})
		return
	}
	in, err := decode[struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}](r)
	if err != nil || in.CurrentPassword == "" || len(in.NewPassword) < 6 {
		writeJSON(w, 400, map[string]string{"error": "请填写当前密码，且新密码至少 6 位"})
		return
	}
	if _, err := s.store.AuthenticateUser(r.Context(), p.Username, in.CurrentPassword); err != nil {
		s.limiter.recordFailure(pwKey)
		writeJSON(w, 401, map[string]string{"error": "当前密码不正确"})
		return
	}
	s.limiter.reset(pwKey)
	if _, err := s.store.UpdateUser(r.Context(), p.UserID, nil, nil, nil, &in.NewPassword); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	// UpdateUser revoked all prior sessions; issue a fresh session for this active browser.
	if rawSes, err := s.store.CreateSession(r.Context(), p.UserID, clipText(r.UserAgent(), 80), 30*24*time.Hour); err == nil {
		s.setSessionCookie(w, r, rawSes)
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleGetInvite(w http.ResponseWriter, r *http.Request) {
	inv, err := s.store.GetInviteByToken(r.Context(), r.PathValue("token"))
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, inv)
}

func (s *Server) handleAcceptInvite(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if !s.limiter.allow(ip) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "请求过于频繁，请稍后再试"})
		return
	}
	in, err := decode[struct {
		Token       string `json:"token"`
		Username    string `json:"username"`
		DisplayName string `json:"displayName"`
		Password    string `json:"password"`
	}](r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	u, err := s.store.AcceptInvite(r.Context(), in.Token, in.Username, in.DisplayName, in.Password)
	if err != nil {
		s.limiter.recordFailure(ip)
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	rawSes, err := s.store.CreateSession(r.Context(), u.ID, "invite", 30*24*time.Hour)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.setSessionCookie(w, r, rawSes)
	writeJSON(w, 201, map[string]any{
		"user": Principal{
			UserID: u.ID, Username: u.Username, DisplayName: u.DisplayName,
			Role: u.Role, IsAdmin: u.Role == domain.UserRoleAdmin, AuthKind: "session",
		},
	})
}

// ---------- Admin: Users, Project Members & Invites ----------

func (s *Server) handleAdminListUsers(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	users, err := s.store.ListUsers(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	type userWithProjects struct {
		domain.User
		Projects map[string]string `json:"projects"`
	}
	out := make([]userWithProjects, 0, len(users))
	for _, u := range users {
		roles, _ := s.store.UserProjectRoles(r.Context(), u.ID)
		if roles == nil {
			roles = map[string]string{}
		}
		out = append(out, userWithProjects{User: u, Projects: roles})
	}
	writeJSON(w, 200, out)
}

func (s *Server) handleAdminCreateUser(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	in, err := decode[struct {
		Username    string                      `json:"username"`
		DisplayName string                      `json:"displayName"`
		Password    string                      `json:"password"`
		Role        string                      `json:"role"`
		Projects    []domain.InviteProjectGrant `json:"projects"`
	}](r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	u, err := s.store.CreateUser(r.Context(), in.Username, in.DisplayName, in.Password, in.Role)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	for _, g := range in.Projects {
		if strings.TrimSpace(g.ProjectID) != "" {
			_ = s.store.SetProjectMember(r.Context(), g.ProjectID, u.ID, g.Role)
		}
	}
	writeJSON(w, 201, u)
}

func (s *Server) handleAdminUpdateUser(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	in, err := decode[struct {
		DisplayName *string `json:"displayName"`
		Role        *string `json:"role"`
		Disabled    *bool   `json:"disabled"`
		Password    *string `json:"password"`
	}](r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	u, err := s.store.UpdateUser(r.Context(), r.PathValue("id"), in.DisplayName, in.Role, in.Disabled, in.Password)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, u)
}

func (s *Server) handleAdminDeleteUser(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	if err := s.store.DeleteUser(r.Context(), r.PathValue("id")); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleAdminProjectMembers(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	members, err := s.store.ListProjectMembers(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, members)
}

func (s *Server) handleAdminSetProjectMember(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	in, err := decode[struct {
		UserID string `json:"userId"`
		Role   string `json:"role"` // member | viewer | "" (remove)
	}](r)
	if err != nil || strings.TrimSpace(in.UserID) == "" {
		writeJSON(w, 400, map[string]string{"error": "userId 不能为空"})
		return
	}
	projectID := r.PathValue("id")
	if strings.TrimSpace(in.Role) == "" || in.Role == "none" {
		if err := s.store.RemoveProjectMember(r.Context(), projectID, in.UserID); err != nil {
			writeErr(w, err)
			return
		}
	} else {
		if err := s.store.SetProjectMember(r.Context(), projectID, in.UserID, in.Role); err != nil {
			writeErr(w, err)
			return
		}
	}
	members, _ := s.store.ListProjectMembers(r.Context(), projectID)
	writeJSON(w, 200, members)
}

func (s *Server) handleAdminRemoveProjectMember(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	if err := s.store.RemoveProjectMember(r.Context(), r.PathValue("id"), r.PathValue("userId")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleAdminListInvites(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	invites, err := s.store.ListInvites(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, invites)
}

func (s *Server) handleAdminCreateInvite(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	in, err := decode[struct {
		Role        string                      `json:"role"`
		Projects    []domain.InviteProjectGrant `json:"projects"`
		Note        string                      `json:"note"`
		ExpireHours int                         `json:"expireHours"`
	}](r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	ttl := 7 * 24 * time.Hour
	if in.ExpireHours > 0 && in.ExpireHours <= 24*90 {
		ttl = time.Duration(in.ExpireHours) * time.Hour
	}
	p := s.principal(r)
	inv, rawToken, err := s.store.CreateInvite(r.Context(), in.Role, in.Projects, p.Username, in.Note, ttl)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 201, map[string]any{
		"invite": inv,
		"token":  rawToken,
	})
}

func (s *Server) handleAdminDeleteInvite(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	if err := s.store.DeleteInvite(r.Context(), r.PathValue("id")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
