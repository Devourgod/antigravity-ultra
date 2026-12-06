package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agu/internal/agent"
	"agu/internal/bus"
	"agu/internal/config"
	"agu/internal/domain"
	"agu/internal/providers"
	"agu/internal/storage"
)

func newSecurityTestEnv(t *testing.T) (*Server, *storage.Store, *agent.Runtime, config.Config, domain.Project, domain.Thread) {
	t.Helper()
	dir := t.TempDir()
	projRoot := filepath.Join(dir, "proj")
	if err := os.MkdirAll(projRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(dir, ".local")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Provider = "mock"
	cfg.Path = filepath.Join(dataDir, "settings.json")
	cfg.Server.ArtifactDir = filepath.Join(dataDir, "artifacts")
	cfg.Server.UploadDir = filepath.Join(dataDir, "uploads")
	cfg.Server.CacheDir = filepath.Join(dataDir, "cache")
	cfg.Server.InternalToken = "internal-mcp-secret-0123456789abcdef"

	store, err := storage.Open(filepath.Join(dataDir, "agu.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	hub := bus.New()
	rt := agent.New(store, cfg, providers.NewMock(), hub)
	srv := New(store, rt, cfg, hub)

	ctx := context.Background()
	p, err := store.CreateProject(ctx, "SecTest", projRoot, "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	th, err := store.CreateThread(ctx, p.ID, domain.ThreadSession, "", "SecThread", domain.ModeWork)
	if err != nil {
		t.Fatal(err)
	}
	return srv, store, rt, cfg, p, th
}

func TestPublishArtifactFileBlocksHostAndDotLocalExfiltration(t *testing.T) {
	srv, _, _, cfg, p, th := newSecurityTestEnv(t)
	h := srv.Handler()

	// Create sensitive host file outside project root + sensitive .git/.local inside project root.
	outsideFile := filepath.Join(filepath.Dir(p.Root), "secret-host.txt")
	if err := os.WriteFile(outsideFile, []byte("TOP_SECRET_HOST"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(p.Root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Root, ".git", "config"), []byte("git-secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(p.Root, ".local"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Root, ".local", "token"), []byte("tok-secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.Path, []byte(`{"secret":"yes"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	okFile := filepath.Join(p.Root, "demo.html")
	if err := os.WriteFile(okFile, []byte("<h1>Safe Demo</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}

	postArtifact := func(fp, name, kind string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"file_path": fp, "name": name, "kind": kind})
		req := httptest.NewRequest(http.MethodPost, "/api/threads/"+th.ID+"/artifacts", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	for _, blocked := range []string{
		outsideFile,
		cfg.Path,
		filepath.Join(p.Root, ".git", "config"),
		filepath.Join(p.Root, ".GIT", "config"),
		filepath.Join(p.Root, ".local", "token"),
		"../secret-host.txt",
	} {
		rec := postArtifact(blocked, "", "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 blocking %q, got %d: %s", blocked, rec.Code, rec.Body.String())
		}
	}

	// Valid file inside project root must succeed.
	recOK := postArtifact("demo.html", "", "")
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected valid project file upload to succeed, got %d: %s", recOK.Code, recOK.Body.String())
	}
}

func TestArtifactRawAndPreviewSandboxHeaders(t *testing.T) {
	srv, store, _, _, p, th := newSecurityTestEnv(t)
	h := srv.Handler()

	// Disguised HTML uploaded as kind="file" with name="report.pdf"
	evilHTML := filepath.Join(p.Root, "payload.html")
	if err := os.WriteFile(evilHTML, []byte("<script>alert(1)</script>"), 0o644); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{
		"file_path": "payload.html",
		"name":      "report.pdf",
		"kind":      "file",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/threads/"+th.ID+"/artifacts", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("upload failed: %d %s", rec.Code, rec.Body.String())
	}
	arts, err := store.ListArtifacts(context.Background(), p.ID)
	if err != nil || len(arts) != 1 {
		t.Fatalf("expected 1 artifact, got %d err=%v", len(arts), err)
	}

	// 1. /raw must NOT serve text/html for disguised file artifact
	rawReq := httptest.NewRequest(http.MethodGet, "/api/artifacts/"+arts[0].ID+"/raw", nil)
	rawRec := httptest.NewRecorder()
	h.ServeHTTP(rawRec, rawReq)
	if strings.Contains(strings.ToLower(rawRec.Header().Get("Content-Type")), "text/html") {
		t.Fatalf("disguised file artifact must not serve text/html, got %q", rawRec.Header().Get("Content-Type"))
	}

	// 2. /preview must ALWAYS enforce sandbox CSP without allow-same-origin
	prevReq := httptest.NewRequest(http.MethodGet, "/api/artifacts/"+arts[0].ID+"/preview", nil)
	prevRec := httptest.NewRecorder()
	h.ServeHTTP(prevRec, prevReq)
	csp := prevRec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "sandbox") || strings.Contains(csp, "allow-same-origin") {
		t.Fatalf("expected sandbox CSP without allow-same-origin on /preview, got %q", csp)
	}

	// 3. Same-origin /p/{id}/payload.html must also enforce sandbox CSP without allow-same-origin
	pReq := httptest.NewRequest(http.MethodGet, "/p/"+p.ID+"/payload.html", nil)
	pRec := httptest.NewRecorder()
	h.ServeHTTP(pRec, pReq)
	pCSP := pRec.Header().Get("Content-Security-Policy")
	if !strings.Contains(pCSP, "sandbox") || strings.Contains(pCSP, "allow-same-origin") {
		t.Fatalf("expected sandbox CSP without allow-same-origin on same-port /p/, got %q", pCSP)
	}
}

func TestPreviewBlocksDotGitAndDotLocalCaseInsensitive(t *testing.T) {
	srv, _, _, _, p, _ := newSecurityTestEnv(t)
	h := srv.Handler()

	_ = os.MkdirAll(filepath.Join(p.Root, ".git"), 0o755)
	_ = os.WriteFile(filepath.Join(p.Root, ".git", "config"), []byte("secret"), 0o644)
	_ = os.MkdirAll(filepath.Join(p.Root, ".local"), 0o755)
	_ = os.WriteFile(filepath.Join(p.Root, ".local", "agu.db"), []byte("db"), 0o644)

	for _, path := range []string{
		"/p/" + p.ID + "/.git/config",
		"/p/" + p.ID + "/.GIT/config",
		"/p/" + p.ID + "/.local/agu.db",
		"/p/" + p.ID + "/.Local/agu.db",
		"/api/projects/" + p.ID + "/file?path=.GIT/config",
		"/api/projects/" + p.ID + "/docs/body?path=.git/config",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code == http.StatusOK {
			t.Fatalf("expected %s to be blocked, got 200: %s", path, rec.Body.String())
		}
	}
}

func TestCSRFOriginAndDNSRebindingAndValidation(t *testing.T) {
	srv, _, _, _, p, th := newSecurityTestEnv(t)
	h := srv.Handler()

	// 1. Cross-port same-site CSRF blocked via Sec-Fetch-Site
	csrfReq := httptest.NewRequest(http.MethodPost, "/api/projects/"+p.ID+"/messages", strings.NewReader(`{"content":"hi"}`))
	csrfReq.Header.Set("Sec-Fetch-Site", "same-site")
	csrfReq.Header.Set("Content-Type", "application/json")
	csrfRec := httptest.NewRecorder()
	h.ServeHTTP(csrfRec, csrfReq)
	if csrfRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on Sec-Fetch-Site: same-site POST, got %d", csrfRec.Code)
	}

	// 2. Mismatched Origin header blocked
	origReq := httptest.NewRequest(http.MethodPost, "/api/projects/"+p.ID+"/messages", strings.NewReader(`{"content":"hi"}`))
	origReq.Host = "127.0.0.1:17890"
	origReq.Header.Set("Origin", "http://127.0.0.1:17891")
	origReq.Header.Set("Content-Type", "application/json")
	origRec := httptest.NewRecorder()
	h.ServeHTTP(origRec, origReq)
	if origRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-port Origin mismatch, got %d", origRec.Code)
	}

	// 3. DNS rebinding blocked on loopback with non-local Host
	rebindReq := httptest.NewRequest(http.MethodGet, "/api/projects", nil)
	rebindReq.RemoteAddr = "127.0.0.1:54321"
	rebindReq.Host = "attacker.evil.com:17890"
	rebindRec := httptest.NewRecorder()
	h.ServeHTTP(rebindRec, rebindReq)
	if rebindRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on loopback DNS rebinding host, got %d", rebindRec.Code)
	}

	// 4. Reject arbitrary cliBinary over HTTP PATCH /api/settings
	binReq := httptest.NewRequest(http.MethodPatch, "/api/settings", strings.NewReader(`{"cliBinary":"C:\\Windows\\System32\\calc.exe"}`))
	binReq.Header.Set("Content-Type", "application/json")
	binRec := httptest.NewRecorder()
	h.ServeHTTP(binRec, binReq)
	if binRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting arbitrary cliBinary, got %d: %s", binRec.Code, binRec.Body.String())
	}

	// 5. Reject shell metacharacters in model parameter
	modReq := httptest.NewRequest(http.MethodPost, "/api/threads/"+th.ID+"/model", strings.NewReader(`{"model":"gemini-2.5&calc.exe"}`))
	modReq.Header.Set("Content-Type", "application/json")
	modRec := httptest.NewRecorder()
	h.ServeHTTP(modRec, modReq)
	if modRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting unsafe model name, got %d: %s", modRec.Code, modRec.Body.String())
	}
}

func TestLoopbackInternalTokenWorksInMultiUserModeAndPasswordRevokesSessions(t *testing.T) {
	srv, store, _, cfg, _, _ := newSecurityTestEnv(t)
	h := srv.Handler()
	ctx := context.Background()

	admin, err := store.CreateInitialAdmin(ctx, "admin", "Admin", "password123")
	if err != nil {
		t.Fatal(err)
	}
	// Second CreateInitialAdmin must fail atomically
	if _, err := store.CreateInitialAdmin(ctx, "admin2", "Admin2", "password123"); err == nil {
		t.Fatal("expected second CreateInitialAdmin to fail")
	}

	// Internal loopback token must authenticate even when multi-user mode is active and Server.Token is empty
	mcpReq := httptest.NewRequest(http.MethodGet, "/api/projects", nil)
	mcpReq.RemoteAddr = "127.0.0.1:45678"
	mcpReq.Header.Set("X-AGU-Token", cfg.Server.InternalToken)
	mcpRec := httptest.NewRecorder()
	h.ServeHTTP(mcpRec, mcpReq)
	if mcpRec.Code != http.StatusOK {
		t.Fatalf("expected 200 with internal loopback token in multi-user mode, got %d: %s", mcpRec.Code, mcpRec.Body.String())
	}
	// Same internal token with X-Real-IP proxy header must be rejected
	proxyReq := httptest.NewRequest(http.MethodGet, "/api/projects", nil)
	proxyReq.RemoteAddr = "127.0.0.1:45678"
	proxyReq.Header.Set("X-Real-IP", "203.0.113.5")
	proxyReq.Header.Set("X-AGU-Token", cfg.Server.InternalToken)
	proxyRec := httptest.NewRecorder()
	h.ServeHTTP(proxyRec, proxyReq)
	if proxyRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when proxy header accompanies internal token, got %d", proxyRec.Code)
	}

	// Password rotation must revoke prior sessions
	oldSes, err := store.CreateSession(ctx, admin.ID, "old-device", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	newPw := "newpassword456"
	if _, err := store.UpdateUser(ctx, admin.ID, nil, nil, nil, &newPw); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ResolveSession(ctx, oldSes); err == nil {
		t.Fatal("expected old session to be revoked after password change")
	}
}

func TestArtifactPreviewRollbackDoesNotReturnStale304(t *testing.T) {
	srv, store, rt, cfg, p, th := newSecurityTestEnv(t)
	h := srv.Handler()
	ctx := context.Background()

	// Publish v1 and backdate its content-addressed blob file on disk to simulate an older version.
	if _, err := rt.PublishArtifact(ctx, th.ID, "html", "demo.html", "<!doctype html><h1>VERSION-1</h1>"); err != nil {
		t.Fatalf("publish v1: %v", err)
	}
	arts, err := store.ListArtifacts(ctx, p.ID)
	if err != nil || len(arts) == 0 {
		t.Fatalf("list artifacts: %v", err)
	}
	artID := arts[0].ID
	v1, err := store.ArtifactVersion(ctx, artID, 1)
	if err != nil {
		t.Fatalf("get v1: %v", err)
	}
	v1Path := filepath.Join(cfg.Server.ArtifactDir, filepath.FromSlash(v1.BlobRef))
	oldTime := time.Now().Add(-3 * time.Hour).UTC().Truncate(time.Second)
	if err := os.Chtimes(v1Path, oldTime, oldTime); err != nil {
		t.Fatalf("chtimes v1 blob: %v", err)
	}

	// Publish v2 (newer content, newer mtime) and fetch /preview as a browser would.
	if _, err := rt.PublishArtifact(ctx, th.ID, "html", "demo.html", "<!doctype html><h1>VERSION-2</h1>"); err != nil {
		t.Fatalf("publish v2: %v", err)
	}
	req2 := httptest.NewRequest(http.MethodGet, "/api/artifacts/"+artID+"/preview", nil)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), "VERSION-2") {
		t.Fatalf("expected v2 body, got %d: %s", rec2.Code, rec2.Body.String())
	}
	v2LM := rec2.Header().Get("Last-Modified")
	v2ETag := rec2.Header().Get("ETag")
	if v2ETag == "" {
		t.Fatal("expected strong ETag on /preview")
	}
	if !strings.Contains(rec2.Header().Get("Cache-Control"), "no-cache") {
		t.Fatalf("expected no-cache on /preview, got %q", rec2.Header().Get("Cache-Control"))
	}

	// Ensure v3's created_at advances past v2's HTTP-date second boundary before rolling back to v1 content.
	time.Sleep(1100 * time.Millisecond)
	if _, err := rt.PublishArtifact(ctx, th.ID, "html", "demo.html", "<!doctype html><h1>VERSION-1</h1>"); err != nil {
		t.Fatalf("publish v3 rollback: %v", err)
	}

	// Browser revalidating with v2's If-Modified-Since only (legacy cache) MUST receive 200 VERSION-1, NOT 304!
	reqIMS := httptest.NewRequest(http.MethodGet, "/api/artifacts/"+artID+"/preview", nil)
	reqIMS.Header.Set("If-Modified-Since", v2LM)
	recIMS := httptest.NewRecorder()
	h.ServeHTTP(recIMS, reqIMS)
	if recIMS.Code != http.StatusOK || !strings.Contains(recIMS.Body.String(), "VERSION-1") {
		t.Fatalf("expected 200 VERSION-1 on rollback with If-Modified-Since=%q, got %d: %s", v2LM, recIMS.Code, recIMS.Body.String())
	}

	// Browser revalidating with v2's ETag + If-Modified-Since MUST also receive 200 VERSION-1.
	reqBoth := httptest.NewRequest(http.MethodGet, "/api/artifacts/"+artID+"/preview", nil)
	reqBoth.Header.Set("If-None-Match", v2ETag)
	reqBoth.Header.Set("If-Modified-Since", v2LM)
	recBoth := httptest.NewRecorder()
	h.ServeHTTP(recBoth, reqBoth)
	if recBoth.Code != http.StatusOK || !strings.Contains(recBoth.Body.String(), "VERSION-1") {
		t.Fatalf("expected 200 VERSION-1 on rollback with ETag, got %d", recBoth.Code)
	}
	v3ETag := recBoth.Header().Get("ETag")
	if v3ETag == "" || v3ETag == v2ETag {
		t.Fatalf("expected distinct v3 ETag, got %q vs %q", v3ETag, v2ETag)
	}

	// Matching v3 ETag returns 304 Not Modified.
	req304 := httptest.NewRequest(http.MethodGet, "/api/artifacts/"+artID+"/preview", nil)
	req304.Header.Set("If-None-Match", v3ETag)
	rec304 := httptest.NewRecorder()
	h.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 for matching v3 ETag, got %d", rec304.Code)
	}

	// Explicit ?v=2 returns v2 content; /raw uses private, no-cache and returns v3 on rollback.
	reqV2 := httptest.NewRequest(http.MethodGet, "/api/artifacts/"+artID+"/preview?v=2", nil)
	recV2 := httptest.NewRecorder()
	h.ServeHTTP(recV2, reqV2)
	if recV2.Code != http.StatusOK || !strings.Contains(recV2.Body.String(), "VERSION-2") {
		t.Fatalf("expected 200 VERSION-2 for ?v=2, got %d", recV2.Code)
	}
	reqRaw := httptest.NewRequest(http.MethodGet, "/api/artifacts/"+artID+"/raw", nil)
	reqRaw.Header.Set("If-Modified-Since", v2LM)
	recRaw := httptest.NewRecorder()
	h.ServeHTTP(recRaw, reqRaw)
	if recRaw.Code != http.StatusOK || !strings.Contains(recRaw.Body.String(), "VERSION-1") {
		t.Fatalf("expected 200 VERSION-1 on /raw rollback, got %d", recRaw.Code)
	}
	if !strings.Contains(recRaw.Header().Get("Cache-Control"), "no-cache") {
		t.Fatalf("expected no-cache on /raw, got %q", recRaw.Header().Get("Cache-Control"))
	}
}
