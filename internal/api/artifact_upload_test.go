package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agu/internal/agent"
	"agu/internal/bus"
	"agu/internal/config"
	"agu/internal/domain"
	"agu/internal/providers"
	"agu/internal/storage"
)

func TestPublishArtifactSingleFileUploadAndRawServe(t *testing.T) {
	dir := t.TempDir()
	projDir := filepath.Join(dir, "game")
	if err := os.MkdirAll(filepath.Join(projDir, "concepts"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R'}
	if err := os.WriteFile(filepath.Join(projDir, "concepts", "hero.png"), pngBytes, 0o644); err != nil {
		t.Fatalf("write png: %v", err)
	}
	apkBytes := []byte("PK\x03\x04fake-apk-binary-payload-0123456789")
	if err := os.WriteFile(filepath.Join(projDir, "game-release.apk"), apkBytes, 0o644); err != nil {
		t.Fatalf("write apk: %v", err)
	}
	htmlBytes := []byte("<!doctype html><html><head><title>测试试玩</title></head><body>ok</body></html>")
	if err := os.WriteFile(filepath.Join(projDir, "play.html"), htmlBytes, 0o644); err != nil {
		t.Fatalf("write html: %v", err)
	}

	st, err := storage.Open(filepath.Join(dir, "agu.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	prj, err := st.CreateProject(ctx, "单文件测试", projDir, "", "")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	th, err := st.CreateThread(ctx, prj.ID, domain.ThreadSession, "", "上传测试", domain.ModeWork)
	if err != nil {
		t.Fatalf("create thread: %v", err)
	}

	cfg := config.Default()
	cfg.Provider = "mock"
	cfg.Server.ArtifactDir = filepath.Join(dir, "artifacts")
	cfg.Server.UploadDir = filepath.Join(dir, "uploads")
	hub := bus.New()
	rt := agent.New(st, cfg, providers.NewMock(), hub)
	srv := New(st, rt, cfg, hub)
	h := srv.Handler()

	// 1. Upload PNG image via relative file_path
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/threads/"+th.ID+"/artifacts", bytes.NewBufferString(`{"file_path":"concepts/hero.png"}`))
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("upload png status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "/api/artifacts/") || !strings.Contains(rec.Body.String(), "/raw") {
		t.Fatalf("expected direct /raw image link in response, got: %s", rec.Body.String())
	}

	// 2. Upload APK binary via relative file_path
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/threads/"+th.ID+"/artifacts", bytes.NewBufferString(`{"file_path":"game-release.apk"}`))
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("upload apk status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 3. Upload HTML playable file via file_path
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/threads/"+th.ID+"/artifacts", bytes.NewBufferString(`{"file_path":"play.html"}`))
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("upload html status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "/preview") {
		t.Fatalf("expected /preview link for html upload, got: %s", rec.Body.String())
	}

	// Verify stored artifacts, raw bytes, Content-Type, Content-Disposition, and binary-safe JSON GET
	arts, err := st.ListArtifacts(ctx, prj.ID)
	if err != nil || len(arts) != 3 {
		t.Fatalf("expected 3 artifacts, got %d err=%v", len(arts), err)
	}
	byName := map[string]domain.Artifact{}
	for _, a := range arts {
		byName[a.Name] = a
	}

	pngArt := byName["hero.png"]
	if pngArt.Kind != "image" {
		t.Fatalf("expected hero.png kind=image, got %q", pngArt.Kind)
	}
	// GET JSON metadata must not inline binary bytes
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/artifacts/"+pngArt.ID, nil))
	if rec.Code != 200 {
		t.Fatalf("get png metadata status=%d", rec.Code)
	}
	var meta struct {
		Binary  bool   `json:"binary"`
		Content string `json:"content"`
		Size    int64  `json:"size"`
		RawURL  string `json:"rawUrl"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil {
		t.Fatalf("decode meta: %v", err)
	}
	if !meta.Binary || meta.Content != "" || meta.Size != int64(len(pngBytes)) || meta.RawURL == "" {
		t.Fatalf("unexpected binary metadata: %+v", meta)
	}

	// GET /raw must return exact PNG bytes and image/png
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/artifacts/"+pngArt.ID+"/raw", nil))
	if rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), pngBytes) {
		t.Fatalf("raw png mismatch: code=%d len=%d", rec.Code, rec.Body.Len())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "image/png") {
		t.Fatalf("expected image/png, got %q", ct)
	}

	// GET /raw?download=1 for APK must set attachment header and return exact bytes
	apkArt := byName["game-release.apk"]
	if apkArt.Kind != "file" {
		t.Fatalf("expected apk kind=file, got %q", apkArt.Kind)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/artifacts/"+apkArt.ID+"/raw?download=1", nil))
	if rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), apkBytes) {
		t.Fatalf("raw apk mismatch: code=%d len=%d", rec.Code, rec.Body.Len())
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") || !strings.Contains(cd, "game-release.apk") {
		t.Fatalf("expected attachment disposition for apk, got %q", cd)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/vnd.android.package-archive" {
		t.Fatalf("expected apk mime type, got %q", ct)
	}

	// GET /preview for HTML must serve HTML content
	htmlArt := byName["play.html"]
	if htmlArt.Kind != "html" {
		t.Fatalf("expected play.html kind=html, got %q", htmlArt.Kind)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/artifacts/"+htmlArt.ID+"/preview", nil))
	if rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), htmlBytes) {
		t.Fatalf("preview html mismatch: code=%d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("expected text/html, got %q", ct)
	}
}
