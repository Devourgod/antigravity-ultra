package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"agu/internal/bus"
	"agu/internal/config"
	"agu/internal/domain"
	"agu/internal/storage"
)

func TestResolveProjectFilePath(t *testing.T) {
	root := t.TempDir()
	absRoot, err := filepath.Abs(root)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Relative path
	abs, rel, status, msg := resolveProjectFilePath(absRoot, "docs/plan.md")
	if status != 0 || rel != "docs/plan.md" || abs != filepath.Join(absRoot, "docs", "plan.md") {
		t.Fatalf("relative failed: abs=%q rel=%q status=%d msg=%q", abs, rel, status, msg)
	}

	// 2. Absolute path inside project
	insideAbs := filepath.Join(absRoot, "方案一 蚁巢纪元.md")
	abs, rel, status, msg = resolveProjectFilePath(absRoot, insideAbs)
	if status != 0 || rel != "方案一 蚁巢纪元.md" || abs != insideAbs {
		t.Fatalf("absolute inside failed: abs=%q rel=%q status=%d msg=%q", abs, rel, status, msg)
	}

	// 3. Windows URI-style leading slash (/F:/...) emitted by agy acp
	if runtime.GOOS == "windows" {
		slashForm := "/" + filepath.ToSlash(insideAbs)
		abs, rel, status, msg = resolveProjectFilePath(absRoot, slashForm)
		if status != 0 || rel != "方案一 蚁巢纪元.md" || abs != insideAbs {
			t.Fatalf("windows slash form %q failed: abs=%q rel=%q status=%d msg=%q", slashForm, abs, rel, status, msg)
		}
		fileURI := "file:///" + filepath.ToSlash(insideAbs)
		abs, rel, status, msg = resolveProjectFilePath(absRoot, fileURI)
		if status != 0 || rel != "方案一 蚁巢纪元.md" || abs != insideAbs {
			t.Fatalf("file URI form %q failed: abs=%q rel=%q status=%d msg=%q", fileURI, abs, rel, status, msg)
		}
	}

	// 4. Escape attempt blocked
	_, _, status, _ = resolveProjectFilePath(absRoot, "../secret.txt")
	if status != 403 {
		t.Fatalf("expected 403 for parent traversal, got %d", status)
	}

	// 5. .git / .local blocked
	_, _, status, _ = resolveProjectFilePath(absRoot, ".git/config")
	if status != 403 {
		t.Fatalf("expected 403 for .git/config, got %d", status)
	}
	_, _, status, _ = resolveProjectFilePath(absRoot, ".local/settings.json")
	if status != 403 {
		t.Fatalf("expected 403 for .local/settings.json, got %d", status)
	}

	// 6. Nested file fallback by bare filename (e.g. standalone HTML under apps/web/dist/)
	nestedDir := filepath.Join(absRoot, "apps", "web", "dist")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	nestedHTML := filepath.Join(nestedDir, "ant-era-stage-a-standalone.html")
	if err := os.WriteFile(nestedHTML, []byte("<html><body>ok</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	foundAbs, foundRel, ok := findFileInProject(absRoot, "ant-era-stage-a-standalone.html")
	if !ok || foundRel != "apps/web/dist/ant-era-stage-a-standalone.html" || foundAbs != nestedHTML {
		t.Fatalf("expected nested standalone html match, got ok=%v rel=%q abs=%q", ok, foundRel, foundAbs)
	}
	if prevRel, ok := findPreviewFallback(absRoot, "index.html"); !ok || prevRel != "apps/web/dist/ant-era-stage-a-standalone.html" {
		t.Fatalf("expected preview fallback to standalone html, got ok=%v rel=%q", ok, prevRel)
	}
}

func TestListThreadMessagesPagination(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st, err := storage.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	p, err := st.CreateProject(ctx, "PaginationDemo", t.TempDir(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.CreateThread(ctx, p.ID, domain.ThreadSession, "", "Long Session", domain.ModeWork)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 25; i++ {
		if _, err := st.AddMessage(ctx, storage.MessageInput{
			ProjectID: p.ID,
			ThreadID:  th.ID,
			Role:      "user",
			Body:      fmt.Sprintf("msg-%02d", i),
		}); err != nil {
			t.Fatal(err)
		}
	}

	srv := New(st, nil, config.Config{Server: config.ServerConfig{Token: "tok"}}, bus.New())
	h := srv.Handler()

	// 1. Initial GET /api/threads/{id} returns latest 20 messages + cursor
	req := httptest.NewRequest(http.MethodGet, "/api/threads/"+th.ID, nil)
	req.Header.Set("X-AGU-Token", "tok")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET thread status=%d body=%s", rec.Code, rec.Body.String())
	}
	var td struct {
		Messages           []domain.Message `json:"messages"`
		HasMoreMessages    bool             `json:"hasMoreMessages"`
		OldestMessageRowID int64            `json:"oldestMessageRowId"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &td); err != nil {
		t.Fatal(err)
	}
	if len(td.Messages) != 20 || !td.HasMoreMessages || td.OldestMessageRowID <= 0 {
		t.Fatalf("unexpected initial thread page: len=%d hasMore=%v oldest=%d", len(td.Messages), td.HasMoreMessages, td.OldestMessageRowID)
	}
	if td.Messages[0].Body != "msg-06" || td.Messages[19].Body != "msg-25" || td.Messages[0].RowID != td.OldestMessageRowID {
		t.Fatalf("unexpected initial boundaries: first=%q(rowId=%d) last=%q", td.Messages[0].Body, td.Messages[0].RowID, td.Messages[19].Body)
	}

	// 2. Reverse paginate GET /api/threads/{id}/messages?before=<oldest>&limit=20
	req2 := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/threads/%s/messages?before=%d&limit=20", th.ID, td.OldestMessageRowID), nil)
	req2.Header.Set("X-AGU-Token", "tok")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != 200 {
		t.Fatalf("GET messages page status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	var pg struct {
		Messages    []domain.Message `json:"messages"`
		HasMore     bool             `json:"hasMore"`
		OldestRowID int64            `json:"oldestRowId"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &pg); err != nil {
		t.Fatal(err)
	}
	if len(pg.Messages) != 5 || pg.HasMore || pg.OldestRowID <= 0 {
		t.Fatalf("unexpected older page: len=%d hasMore=%v oldest=%d", len(pg.Messages), pg.HasMore, pg.OldestRowID)
	}
	if pg.Messages[0].Body != "msg-01" || pg.Messages[4].Body != "msg-05" {
		t.Fatalf("unexpected older boundaries: first=%q last=%q", pg.Messages[0].Body, pg.Messages[4].Body)
	}
}

func TestScanProjectWebPages(t *testing.T) {
	root := t.TempDir()
	// 1. Raw Vite dev stub -> must be skipped
	devDir := filepath.Join(root, "apps", "web")
	if err := os.MkdirAll(devDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(devDir, "index.html"), []byte(`<!doctype html><html><head><title>Dev</title></head><body><script type="module" src="/src/main.tsx"></script></body></html>`), 0o644); err != nil {
		t.Fatal(err)
	}
	// 2. Nested dist/index.html with root-absolute /assets/ -> skipped alongside standalone
	distDir := filepath.Join(devDir, "dist")
	if err := os.MkdirAll(distDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(distDir, "index.html"), []byte(`<!doctype html><html><head><title>Dist</title><script src="/assets/index.js"></script></head><body></body></html>`), 0o644); err != nil {
		t.Fatal(err)
	}
	// 3. Standalone playable HTML + byte-identical legacy alias -> deduplicated to v2 name
	standaloneBody := []byte(`<!doctype html><html><head><title>蚁巢纪元 2.0 · 像素探索</title></head><body><canvas></canvas></body></html>`)
	if err := os.WriteFile(filepath.Join(distDir, "ant-era-stage-a-standalone.html"), standaloneBody, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(distDir, "ant-era-v2-pixel-explore.html"), standaloneBody, 0o644); err != nil {
		t.Fatal(err)
	}
	// 4. Independent screenshot preview HTML -> kept
	shotsDir := filepath.Join(root, "docs", "screenshots")
	if err := os.MkdirAll(shotsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shotsDir, "preview.html"), []byte(`<!doctype html><html><head><title>真机实测截图</title></head><body><img src="a.png"/></body></html>`), 0o644); err != nil {
		t.Fatal(err)
	}

	pages := scanProjectWebPages(root)
	if len(pages) != 2 {
		t.Fatalf("expected 2 deduplicated previewable pages, got %d: %+v", len(pages), pages)
	}
	byName := map[string]ProjectWebPage{}
	for _, p := range pages {
		byName[p.Name] = p
	}
	v2, ok := byName["ant-era-v2-pixel-explore.html"]
	if !ok || v2.Title != "蚁巢纪元 2.0 · 像素探索" {
		t.Fatalf("expected v2 standalone page with parsed title, got %+v", byName)
	}
	if _, legacyPresent := byName["ant-era-stage-a-standalone.html"]; legacyPresent {
		t.Fatalf("expected identical legacy alias to be deduplicated")
	}
	if prev, ok := byName["preview.html"]; !ok || prev.Title != "真机实测截图" {
		t.Fatalf("expected preview.html with parsed title, got %+v", byName)
	}
}

func TestMemoryStatsAndPinAPI(t *testing.T) {
	ctx := context.Background()
	st, err := storage.Open(filepath.Join(t.TempDir(), "mem.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	p, err := st.CreateProject(ctx, "MemAPI", t.TempDir(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.WriteMemory(ctx, p.ID, "project/rules.md", "项目红线", "所有会话", "全程中文回复。", "[]", "user", true, "user"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.WriteMemory(ctx, p.ID, "modules/grid.md", "网格模块", "改网格时", "使用 5x4 双栏网格。", "[]", "session", false, "ai"); err != nil {
		t.Fatal(err)
	}

	srv := New(st, nil, config.Config{Server: config.ServerConfig{Token: "tok"}}, bus.New())
	h := srv.Handler()

	// 1. GET /api/projects/{id}/memories/stats
	req := httptest.NewRequest(http.MethodGet, "/api/projects/"+p.ID+"/memories/stats", nil)
	req.Header.Set("X-AGU-Token", "tok")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET memory stats=%d body=%s", rec.Code, rec.Body.String())
	}
	var stResp struct {
		Bytes        int    `json:"bytes"`
		BudgetBytes  int    `json:"budgetBytes"`
		TotalCount   int    `json:"totalCount"`
		PinnedCount  int    `json:"pinnedCount"`
		TopicCount   int    `json:"topicCount"`
		IndexPreview string `json:"indexPreview"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &stResp); err != nil {
		t.Fatal(err)
	}
	if stResp.TotalCount != 2 || stResp.PinnedCount != 1 || stResp.TopicCount != 1 || stResp.BudgetBytes != storage.DefaultMemoryIndexBudgetBytes || stResp.Bytes <= 0 {
		t.Fatalf("unexpected memory stats: %+v", stResp)
	}

	// 2. PATCH /api/projects/{id}/memories/pin (unpin)
	req2 := httptest.NewRequest(http.MethodPatch, "/api/projects/"+p.ID+"/memories/pin", strings.NewReader(`{"path":"project/rules.md","pinned":false}`))
	req2.Header.Set("X-AGU-Token", "tok")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != 200 {
		t.Fatalf("PATCH pin=%d body=%s", rec2.Code, rec2.Body.String())
	}
	var m domain.Memory
	if err := json.Unmarshal(rec2.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m.Pinned {
		t.Fatalf("expected pinned=false after toggle")
	}
}

func TestProjectFileRawImage(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	st, err := storage.Open(filepath.Join(t.TempDir(), "img.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	p, err := st.CreateProject(ctx, "ImgProj", root, "", "")
	if err != nil {
		t.Fatal(err)
	}
	shotsDir := filepath.Join(root, "docs", "screenshots")
	if err := os.MkdirAll(shotsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Minimal valid PNG signature header bytes
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 13}
	if err := os.WriteFile(filepath.Join(shotsDir, "09_prestige_modal.png"), pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	srv := New(st, nil, config.Config{Server: config.ServerConfig{Token: "tok"}}, bus.New())
	h := srv.Handler()

	// 1. Bare nested filename resolved cleanly via /file/raw
	req := httptest.NewRequest(http.MethodGet, "/api/projects/"+p.ID+"/file/raw?path=09_prestige_modal.png", nil)
	req.Header.Set("X-AGU-Token", "tok")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" || rec.Body.Len() != len(pngBytes) {
		t.Fatalf("unexpected raw image response: code=%d ct=%q len=%d", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
	}

	// 2. /file reports kind=image instead of binary error
	req2 := httptest.NewRequest(http.MethodGet, "/api/projects/"+p.ID+"/file?path=09_prestige_modal.png", nil)
	req2.Header.Set("X-AGU-Token", "tok")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != 200 || !strings.Contains(rec2.Body.String(), `"kind":"image"`) {
		t.Fatalf("expected kind=image on /file, got code=%d body=%s", rec2.Code, rec2.Body.String())
	}

	// 3. Traversal blocked
	req3 := httptest.NewRequest(http.MethodGet, "/api/projects/"+p.ID+"/file/raw?path=../secret.png", nil)
	req3.Header.Set("X-AGU-Token", "tok")
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != 403 {
		t.Fatalf("expected 403 for traversal, got %d", rec3.Code)
	}

	// 4. Document-relative ../screenshots/ path resolved cleanly when `from` doc path is passed
	req4 := httptest.NewRequest(http.MethodGet, "/api/projects/"+p.ID+"/file/raw?path=../screenshots/09_prestige_modal.png&from=docs/reports/sprint1.md", nil)
	req4.Header.Set("X-AGU-Token", "tok")
	rec4 := httptest.NewRecorder()
	h.ServeHTTP(rec4, req4)
	if rec4.Code != 200 || rec4.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("expected 200 image/png for doc-relative path, got code=%d ct=%q", rec4.Code, rec4.Header().Get("Content-Type"))
	}

	// 5. Large (>8MB) single-file HTML bundle succeeds via metadata-only response for iframe preview
	distDir := filepath.Join(root, "dist")
	if err := os.MkdirAll(distDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bigHTML := make([]byte, 9<<20+512)
	copy(bigHTML, "<!doctype html><html><body>")
	for i := 27; i < len(bigHTML); i++ {
		bigHTML[i] = 'a'
	}
	if err := os.WriteFile(filepath.Join(distDir, "index.html"), bigHTML, 0o644); err != nil {
		t.Fatal(err)
	}
	req5 := httptest.NewRequest(http.MethodGet, "/api/projects/"+p.ID+"/file?path=dist/index.html", nil)
	req5.Header.Set("X-AGU-Token", "tok")
	rec5 := httptest.NewRecorder()
	h.ServeHTTP(rec5, req5)
	if rec5.Code != 200 || !strings.Contains(rec5.Body.String(), `"kind":"html"`) || !strings.Contains(rec5.Body.String(), `"body":""`) {
		t.Fatalf("expected 200 kind=html metadata for >8MB HTML, got code=%d body=%s", rec5.Code, rec5.Body.String())
	}

	// 6. Antigravity brain session artifacts (PNG & HTML) resolve cleanly via /file/raw, /file, and /b/ preview
	brainRoot := t.TempDir()
	prevRoots := brainArtifactRootsOverride
	brainArtifactRootsOverride = []string{brainRoot}
	t.Cleanup(func() { brainArtifactRootsOverride = prevRoots })

	sid := "2bcea698-c3a6-4f0f-973d-ac2f7e198939"
	sessionDir := filepath.Join(brainRoot, sid)
	if err := os.MkdirAll(filepath.Join(sessionDir, ".system_generated"), 0o755); err != nil {
		t.Fatal(err)
	}
	brainPNG := filepath.Join(sessionDir, "water_compare_sheet.png")
	brainHTML := filepath.Join(sessionDir, "water-compare.html")
	brainLog := filepath.Join(sessionDir, ".system_generated", "secret.log")
	if err := os.WriteFile(brainPNG, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(brainHTML, []byte("<!doctype html><h1>Water Compare</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(brainLog, []byte("internal log"), 0o644); err != nil {
		t.Fatal(err)
	}

	toFileURI := func(p string) string {
		sl := filepath.ToSlash(p)
		if !strings.HasPrefix(sl, "/") {
			sl = "/" + sl
		}
		return "file://" + sl
	}

	req6 := httptest.NewRequest(http.MethodGet, "/api/projects/"+p.ID+"/file/raw?path="+toFileURI(brainPNG), nil)
	req6.Header.Set("X-AGU-Token", "tok")
	rec6 := httptest.NewRecorder()
	h.ServeHTTP(rec6, req6)
	if rec6.Code != 200 || rec6.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("expected 200 image/png for brain artifact PNG, got code=%d ct=%q body=%s", rec6.Code, rec6.Header().Get("Content-Type"), rec6.Body.String())
	}

	req7 := httptest.NewRequest(http.MethodGet, "/api/projects/"+p.ID+"/file?path="+toFileURI(brainHTML), nil)
	req7.Header.Set("X-AGU-Token", "tok")
	rec7 := httptest.NewRecorder()
	h.ServeHTTP(rec7, req7)
	if rec7.Code != 200 || !strings.Contains(rec7.Body.String(), `"previewPath":"/b/`+sid+`/water-compare.html"`) {
		t.Fatalf("expected 200 with brain previewPath, got code=%d body=%s", rec7.Code, rec7.Body.String())
	}

	// Internal brain logs and unrelated paths outside project/brain must remain blocked
	req8 := httptest.NewRequest(http.MethodGet, "/api/projects/"+p.ID+"/file?path="+toFileURI(brainLog), nil)
	req8.Header.Set("X-AGU-Token", "tok")
	rec8 := httptest.NewRecorder()
	h.ServeHTTP(rec8, req8)
	if rec8.Code != 403 {
		t.Fatalf("expected 403 for brain .system_generated log, got %d", rec8.Code)
	}

	// PreviewServer /b/<sid>/water-compare.html serves HTML directly
	prevHandler := NewPreview(st, config.Config{Server: config.ServerConfig{Token: "tok"}}).Handler()
	req9 := httptest.NewRequest(http.MethodGet, "/b/"+sid+"/water-compare.html?token=tok", nil)
	rec9 := httptest.NewRecorder()
	prevHandler.ServeHTTP(rec9, req9)
	if rec9.Code != 200 || !strings.Contains(rec9.Body.String(), "Water Compare") {
		t.Fatalf("expected 200 from PreviewServer /b/, got code=%d body=%s", rec9.Code, rec9.Body.String())
	}

	// 7. Linked git worktree artifacts (registered under <project>/.git/worktrees/<name>/gitdir)
	// resolve cleanly via /file/raw, /file, bare filename fallback, and /g/ preview, while
	// unregistered sibling directories stay strictly blocked.
	wtRoot := t.TempDir()
	wtPNG := filepath.Join(wtRoot, "concepts", "24_gpt26_hero.png")
	wtHTML := filepath.Join(wtRoot, "play-mvp.html")
	if err := os.MkdirAll(filepath.Dir(wtPNG), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wtPNG, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wtHTML, []byte("<!doctype html><title>Worktree Play</title><h1>WT</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	wtMeta := filepath.Join(p.Root, ".git", "worktrees", "harbor-arch-voxels")
	if err := os.MkdirAll(wtMeta, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtMeta, "gitdir"), []byte(filepath.ToSlash(filepath.Join(wtRoot, ".git"))+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	req10 := httptest.NewRequest(http.MethodGet, "/api/projects/"+p.ID+"/file/raw?path="+toFileURI(wtPNG), nil)
	req10.Header.Set("X-AGU-Token", "tok")
	rec10 := httptest.NewRecorder()
	h.ServeHTTP(rec10, req10)
	if rec10.Code != 200 || rec10.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("expected 200 image/png for linked worktree PNG, got code=%d ct=%q body=%s", rec10.Code, rec10.Header().Get("Content-Type"), rec10.Body.String())
	}

	req11 := httptest.NewRequest(http.MethodGet, "/api/projects/"+p.ID+"/file?path="+toFileURI(wtHTML), nil)
	req11.Header.Set("X-AGU-Token", "tok")
	rec11 := httptest.NewRecorder()
	h.ServeHTTP(rec11, req11)
	wantWTPreview := `"previewPath":"/g/` + p.ID + `/harbor-arch-voxels/play-mvp.html"`
	if rec11.Code != 200 || !strings.Contains(rec11.Body.String(), wantWTPreview) {
		t.Fatalf("expected 200 with worktree previewPath %s, got code=%d body=%s", wantWTPreview, rec11.Code, rec11.Body.String())
	}

	// Bare filename living only in a linked worktree resolves too
	req12 := httptest.NewRequest(http.MethodGet, "/api/projects/"+p.ID+"/file/raw?path=24_gpt26_hero.png", nil)
	req12.Header.Set("X-AGU-Token", "tok")
	rec12 := httptest.NewRecorder()
	h.ServeHTTP(rec12, req12)
	if rec12.Code != 200 || rec12.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("expected 200 for bare filename in linked worktree, got code=%d ct=%q", rec12.Code, rec12.Header().Get("Content-Type"))
	}

	// PreviewServer /g/<pid>/<wt>/play-mvp.html serves HTML directly
	req13 := httptest.NewRequest(http.MethodGet, "/g/"+p.ID+"/harbor-arch-voxels/play-mvp.html?token=tok", nil)
	rec13 := httptest.NewRecorder()
	prevHandler.ServeHTTP(rec13, req13)
	if rec13.Code != 200 || !strings.Contains(rec13.Body.String(), "Worktree Play") {
		t.Fatalf("expected 200 from PreviewServer /g/, got code=%d body=%s", rec13.Code, rec13.Body.String())
	}

	// Unregistered external directory stays blocked (403)
	otherDir := t.TempDir()
	otherPNG := filepath.Join(otherDir, "secret.png")
	if err := os.WriteFile(otherPNG, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	req14 := httptest.NewRequest(http.MethodGet, "/api/projects/"+p.ID+"/file/raw?path="+toFileURI(otherPNG), nil)
	req14.Header.Set("X-AGU-Token", "tok")
	rec14 := httptest.NewRecorder()
	h.ServeHTTP(rec14, req14)
	if rec14.Code != 403 {
		t.Fatalf("expected 403 for unregistered external directory, got %d", rec14.Code)
	}
}

func TestUploadArbitraryFileSafeDownload(t *testing.T) {
	ctx := context.Background()
	st, err := storage.Open(filepath.Join(t.TempDir(), "agu.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	projDir := t.TempDir()
	uploadDir := t.TempDir()
	p, err := st.CreateProject(ctx, "P", projDir, "G", "")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Server: config.ServerConfig{Token: "tok", UploadDir: uploadDir, CacheDir: t.TempDir()}}
	srv := New(st, nil, cfg, bus.New())
	h := srv.Handler()

	// Upload a Markdown design doc (non-image)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "策划案-v1.md")
	if err != nil {
		t.Fatal(err)
	}
	docBytes := []byte("# 玩法策划案\n支持任意文件上传。\n")
	if _, err := fw.Write(docBytes); err != nil {
		t.Fatal(err)
	}
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/projects/"+p.ID+"/uploads", &body)
	req.Header.Set("X-AGU-Token", "tok")
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("expected 201 for md upload, got %d body=%s", rec.Code, rec.Body.String())
	}
	var att domain.Attachment
	if err := json.Unmarshal(rec.Body.Bytes(), &att); err != nil {
		t.Fatalf("decode attachment: %v", err)
	}
	if att.Name != "策划案-v1.md" || att.Size != int64(len(docBytes)) {
		t.Fatalf("unexpected attachment metadata: %+v", att)
	}

	// Serve uploaded non-image file: must force attachment download + nosniff
	dlReq := httptest.NewRequest(http.MethodGet, att.URL, nil)
	dlReq.Header.Set("X-AGU-Token", "tok")
	dlRec := httptest.NewRecorder()
	h.ServeHTTP(dlRec, dlReq)
	if dlRec.Code != 200 {
		t.Fatalf("expected 200 download, got %d", dlRec.Code)
	}
	if dlRec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("expected nosniff header, got %q", dlRec.Header().Get("X-Content-Type-Options"))
	}
	if !strings.HasPrefix(dlRec.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("expected attachment Content-Disposition, got %q", dlRec.Header().Get("Content-Disposition"))
	}
	if !bytes.Equal(dlRec.Body.Bytes(), docBytes) {
		t.Fatalf("downloaded bytes mismatch")
	}
}

func TestSetThreadModelAPI(t *testing.T) {
	ctx := context.Background()
	st, err := storage.Open(filepath.Join(t.TempDir(), "model.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	p, err := st.CreateProject(ctx, "ModelDemo", t.TempDir(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.CreateThread(ctx, p.ID, domain.ThreadSession, "", "Model Session", domain.ModeWork)
	if err != nil {
		t.Fatal(err)
	}

	srv := New(st, nil, config.Config{Server: config.ServerConfig{Token: "tok"}}, bus.New())
	h := srv.Handler()

	// 1. Set explicit per-session model override
	req := httptest.NewRequest(http.MethodPost, "/api/threads/"+th.ID+"/model", strings.NewReader(`{"model":"gemini-4-carbon-high"}`))
	req.Header.Set("X-AGU-Token", "tok")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("POST model status=%d body=%s", rec.Code, rec.Body.String())
	}
	var updated domain.Thread
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Model != "gemini-4-carbon-high" {
		t.Fatalf("expected updated model gemini-4-carbon-high, got %q", updated.Model)
	}

	// 2. Verify persisted in GET /api/threads/{id}
	getReq := httptest.NewRequest(http.MethodGet, "/api/threads/"+th.ID, nil)
	getReq.Header.Set("X-AGU-Token", "tok")
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != 200 {
		t.Fatalf("GET thread status=%d body=%s", getRec.Code, getRec.Body.String())
	}
	var detail struct {
		Thread domain.Thread `json:"thread"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Thread.Model != "gemini-4-carbon-high" {
		t.Fatalf("expected persisted model gemini-4-carbon-high, got %q", detail.Thread.Model)
	}

	// 3. Reset to follow default ("")
	resetReq := httptest.NewRequest(http.MethodPost, "/api/threads/"+th.ID+"/model", strings.NewReader(`{"model":""}`))
	resetReq.Header.Set("X-AGU-Token", "tok")
	resetRec := httptest.NewRecorder()
	h.ServeHTTP(resetRec, resetReq)
	if resetRec.Code != 200 {
		t.Fatalf("POST reset model status=%d body=%s", resetRec.Code, resetRec.Body.String())
	}
	var cleared domain.Thread
	if err := json.Unmarshal(resetRec.Body.Bytes(), &cleared); err != nil {
		t.Fatal(err)
	}
	if cleared.Model != "" {
		t.Fatalf("expected cleared model '', got %q", cleared.Model)
	}
}

func TestMessageDurationsAndActivityTraceGate(t *testing.T) {
	ctx := context.Background()
	st, err := storage.Open(filepath.Join(t.TempDir(), "dur.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	p, err := st.CreateProject(ctx, "DurDemo", t.TempDir(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.CreateThread(ctx, p.ID, domain.ThreadSession, "", "Multi-turn Session", domain.ModeWork)
	if err != nil {
		t.Fatal(err)
	}

	// Turn 1: user msg -> turn 1 -> assistant report
	if _, err := st.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: th.ID, Role: "user", Kind: "chat", Body: "first question",
	}); err != nil {
		t.Fatal(err)
	}
	turn1, err := st.StartTurn(ctx, th.ID, "gemini-4-neon-xhigh")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.UpsertActivity(ctx, storage.ActivityInput{
		ProjectID: p.ID, ThreadID: th.ID, TurnID: turn1.ID, ExternalID: "call-1",
		Kind: "read", Title: "read a.go", Status: "done",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishTurn(ctx, turn1.ID, "completed", 10, 20); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: th.ID, Role: "assistant", Kind: "report", Body: "first reply",
	}); err != nil {
		t.Fatal(err)
	}

	// Turn 2: user msg -> turn 2 -> assistant report
	if _, err := st.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: th.ID, Role: "user", Kind: "chat", Body: "second question",
	}); err != nil {
		t.Fatal(err)
	}
	turn2, err := st.StartTurn(ctx, th.ID, "gemini-4-neon-xhigh")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FinishTurn(ctx, turn2.ID, "completed", 15, 25); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID, ThreadID: th.ID, Role: "assistant", Kind: "report", Body: "second reply",
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Default config (ShowActivityTrace=false): activities omitted, BOTH assistant replies have durationMs > 0
	cfgOff := config.Config{Server: config.ServerConfig{Token: "tok"}}
	srvOff := New(st, nil, cfgOff, bus.New())
	req := httptest.NewRequest(http.MethodGet, "/api/threads/"+th.ID, nil)
	req.Header.Set("X-AGU-Token", "tok")
	rec := httptest.NewRecorder()
	srvOff.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET thread status=%d body=%s", rec.Code, rec.Body.String())
	}
	var td struct {
		Messages        []domain.Message       `json:"messages"`
		Activities      []domain.Activity      `json:"activities"`
		ActivitySummary domain.ActivitySummary `json:"activitySummary"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &td); err != nil {
		t.Fatal(err)
	}
	if len(td.Activities) != 0 || td.ActivitySummary.Total != 0 {
		t.Fatalf("expected activities gated off by default, got len=%d summary=%+v", len(td.Activities), td.ActivitySummary)
	}
	asstWithDur := 0
	for _, m := range td.Messages {
		if m.Role == "assistant" && m.DurationMs > 0 {
			asstWithDur++
		}
	}
	if asstWithDur != 2 {
		t.Fatalf("expected durationMs on both assistant replies, got %d (%+v)", asstWithDur, td.Messages)
	}

	// 2. Enabled config (ShowActivityTrace=true): activity summary returned
	cfgOn := config.Config{
		CLI:    config.CLIConfig{ShowActivityTrace: true},
		Server: config.ServerConfig{Token: "tok"},
	}
	srvOn := New(st, nil, cfgOn, bus.New())
	req2 := httptest.NewRequest(http.MethodGet, "/api/threads/"+th.ID, nil)
	req2.Header.Set("X-AGU-Token", "tok")
	rec2 := httptest.NewRecorder()
	srvOn.Handler().ServeHTTP(rec2, req2)
	if rec2.Code != 200 {
		t.Fatalf("GET thread (trace on) status=%d", rec2.Code)
	}
	var td2 struct {
		ActivitySummary domain.ActivitySummary `json:"activitySummary"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &td2); err != nil {
		t.Fatal(err)
	}
	if td2.ActivitySummary.Total != 1 {
		t.Fatalf("expected activitySummary.total=1 when trace enabled, got %+v", td2.ActivitySummary)
	}
}
