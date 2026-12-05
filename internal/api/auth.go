package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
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
	Role        string `json:"role"` // admin | user
	IsAdmin     bool   `json:"isAdmin"`
	AuthKind    string `json:"authKind"` // session | token | local
}

type loginRateLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
}

func newLoginRateLimiter() *loginRateLimiter {
	return &loginRateLimiter{attempts: map[string][]time.Time{}}
}

func (l *loginRateLimiter) allow(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := time.Now().Add(-5 * time.Minute)
	kept := l.attempts[ip][:0]
	for _, ts := range l.attempts[ip] {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	l.attempts[ip] = kept
	return len(kept) < 10
}

func (l *loginRateLimiter) recordFailure(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.attempts[ip] = append(l.attempts[ip], time.Now())
}

func (l *loginRateLimiter) reset(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, ip)
}

func clientIP(r *http.Request) string {
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		if idx := strings.IndexByte(xff, ','); idx > 0 {
			xff = strings.TrimSpace(xff[:idx])
		}
		if xff != "" {
			return xff
		}
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		return xri
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}

func isLoopbackRequest(r *http.Request) bool {
	// If coming through a reverse proxy, never treat as direct loopback.
	if r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("CF-Connecting-IP") != "" {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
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

	// 2. Machine token (X-AGU-Token / ?token= / agu_token):
	//    - Before multi-user accounts exist: works across LAN/local just like before.
	//    - Once multi-user accounts exist: ONLY honored via X-AGU-Token header on direct loopback
	//      (so internal `agu mcp-serve` and local CLI continue to work while remote users MUST log in).
	serverToken := strings.TrimSpace(s.cfg.Server.Token)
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

	// 3. No users and no server token (pure localhost mode): open local admin.
	if !hasUsers {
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
		// Legacy ?token= capture cookie when single-user LAN mode is active.
		if (path == "/" || path == "/index.html") && strings.TrimSpace(s.cfg.Server.Token) != "" {
			if q := strings.TrimSpace(r.URL.Query().Get("token")); constantTimeEquals(q, strings.TrimSpace(s.cfg.Server.Token)) {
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
	previewPort := ""
	if _, port, err := net.SplitHostPort(s.cfg.Server.PreviewListen); err == nil {
		previewPort = port
	}
	resp := map[string]any{
		"authEnabled":     hasUsers,
		"tokenRequired":   !hasUsers && strings.TrimSpace(s.cfg.Server.Token) != "",
		"authenticated":   ok,
		"samePortPreview": true,
		"previewPort":     previewPort,
		"previewOrigin":   strings.TrimRight(strings.TrimSpace(s.cfg.Server.PreviewOrigin), "/"),
	}
	if ok {
		resp["user"] = p
	}
	writeJSON(w, 200, resp)
}

func (s *Server) handleAuthSetup(w http.ResponseWriter, r *http.Request) {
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
	serverTok := strings.TrimSpace(s.cfg.Server.Token)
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
	u, err := s.store.CreateUser(r.Context(), in.Username, in.DisplayName, in.Password, domain.UserRoleAdmin)
	if err != nil {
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
	ip := clientIP(r)
	if !s.limiter.allow(ip) {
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
	u, err := s.store.AuthenticateUser(r.Context(), in.Username, in.Password)
	if err != nil {
		s.limiter.recordFailure(ip)
		status := http.StatusUnauthorized
		if errors.Is(err, storage.ErrUserDisabled) {
			status = http.StatusForbidden
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	s.limiter.reset(ip)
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
	in, err := decode[struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}](r)
	if err != nil || in.CurrentPassword == "" || len(in.NewPassword) < 6 {
		writeJSON(w, 400, map[string]string{"error": "请填写当前密码，且新密码至少 6 位"})
		return
	}
	if _, err := s.store.AuthenticateUser(r.Context(), p.Username, in.CurrentPassword); err != nil {
		writeJSON(w, 401, map[string]string{"error": "当前密码不正确"})
		return
	}
	if _, err := s.store.UpdateUser(r.Context(), p.UserID, nil, nil, nil, &in.NewPassword); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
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
