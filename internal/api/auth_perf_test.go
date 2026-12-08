package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agu/internal/bus"
	"agu/internal/config"
	"agu/internal/domain"
	"agu/internal/storage"
)

func extractCookie(res *http.Response, name string) *http.Cookie {
	for _, c := range res.Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestMultiUserAuthAndRBAC(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	st, err := storage.Open(filepath.Join(tmp, "agu.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	root1 := filepath.Join(tmp, "proj1")
	root2 := filepath.Join(tmp, "proj2")
	_ = os.MkdirAll(root1, 0o755)
	_ = os.MkdirAll(root2, 0o755)
	_ = os.WriteFile(filepath.Join(root1, "index.html"), []byte("<html><body>P1 OK</body></html>"), 0o644)
	_ = os.WriteFile(filepath.Join(root2, "index.html"), []byte("<html><body>P2 SECRET</body></html>"), 0o644)

	p1, err := st.CreateProject(ctx, "项目一", root1, "", "")
	if err != nil {
		t.Fatal(err)
	}
	p2, err := st.CreateProject(ctx, "项目二", root2, "", "")
	if err != nil {
		t.Fatal(err)
	}

	cfg := config.Config{
		Server: config.ServerConfig{
			Token:    "lan-secret",
			CacheDir: filepath.Join(tmp, "cache"),
		},
	}
	srv := New(st, nil, cfg, bus.New())
	h := srv.Handler()

	// 1. Before setup: /api/auth/me reports authEnabled=false, tokenRequired=true.
	req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("/api/auth/me got %d", rec.Code)
	}
	var me map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &me)
	if me["authEnabled"] != false || me["tokenRequired"] != true || me["authenticated"] != false {
		t.Fatalf("unexpected initial /api/auth/me: %#v", me)
	}

	// 2. Setup first admin (with legacy token).
	setupReq := httptest.NewRequest(http.MethodPost, "/api/auth/setup",
		strings.NewReader(`{"username":"boss","displayName":"管理员","password":"password123"}`))
	setupReq.Header.Set("X-AGU-Token", "lan-secret")
	setupRec := httptest.NewRecorder()
	h.ServeHTTP(setupRec, setupReq)
	if setupRec.Code != 201 {
		t.Fatalf("setup failed: %d %s", setupRec.Code, setupRec.Body.String())
	}
	adminCookie := extractCookie(setupRec.Result(), "agu_session")
	if adminCookie == nil || adminCookie.Value == "" {
		t.Fatalf("expected agu_session cookie after setup")
	}

	// 3. Once users exist: remote X-AGU-Token is rejected (401), direct loopback X-AGU-Token works (200).
	remoteTokReq := httptest.NewRequest(http.MethodGet, "/api/projects", nil)
	remoteTokReq.RemoteAddr = "203.0.113.9:5555"
	remoteTokReq.Header.Set("X-AGU-Token", "lan-secret")
	remoteTokRec := httptest.NewRecorder()
	h.ServeHTTP(remoteTokRec, remoteTokReq)
	if remoteTokRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected remote X-AGU-Token to be rejected after setup, got %d", remoteTokRec.Code)
	}

	loopTokReq := httptest.NewRequest(http.MethodGet, "/api/projects", nil)
	loopTokReq.RemoteAddr = "127.0.0.1:5555"
	loopTokReq.Header.Set("X-AGU-Token", "lan-secret")
	loopTokRec := httptest.NewRecorder()
	h.ServeHTTP(loopTokRec, loopTokReq)
	if loopTokRec.Code != http.StatusOK {
		t.Fatalf("expected loopback X-AGU-Token to work for internal MCP, got %d", loopTokRec.Code)
	}

	// 4. Admin creates an invite granting P1 as viewer.
	invBody := `{"role":"user","note":"策划查看","expireHours":24,"projects":[{"projectId":"` + p1.ID + `","role":"viewer"}]}`
	invReq := httptest.NewRequest(http.MethodPost, "/api/admin/invites", strings.NewReader(invBody))
	invReq.AddCookie(adminCookie)
	invRec := httptest.NewRecorder()
	h.ServeHTTP(invRec, invReq)
	if invRec.Code != 201 {
		t.Fatalf("create invite failed: %d %s", invRec.Code, invRec.Body.String())
	}
	var invResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(invRec.Body.Bytes(), &invResp)
	if invResp.Token == "" {
		t.Fatalf("expected invite token")
	}

	// 5. Invitee accepts invite -> gets viewer session.
	accReq := httptest.NewRequest(http.MethodPost, "/api/auth/accept-invite",
		strings.NewReader(`{"token":"`+invResp.Token+`","username":"alice","displayName":"爱丽丝","password":"alicepassword"}`))
	accRec := httptest.NewRecorder()
	h.ServeHTTP(accRec, accReq)
	if accRec.Code != 201 {
		t.Fatalf("accept invite failed: %d %s", accRec.Code, accRec.Body.String())
	}
	aliceCookie := extractCookie(accRec.Result(), "agu_session")
	if aliceCookie == nil {
		t.Fatalf("expected alice session cookie")
	}

	// 6. Alice sees ONLY P1 with myRole=viewer.
	listReq := httptest.NewRequest(http.MethodGet, "/api/projects", nil)
	listReq.AddCookie(aliceCookie)
	listRec := httptest.NewRecorder()
	h.ServeHTTP(listRec, listReq)
	if listRec.Code != 200 {
		t.Fatalf("alice list projects: %d", listRec.Code)
	}
	var aliceProjs []domain.Project
	_ = json.Unmarshal(listRec.Body.Bytes(), &aliceProjs)
	if len(aliceProjs) != 1 || aliceProjs[0].ID != p1.ID || aliceProjs[0].MyRole != domain.ProjectRoleViewer {
		t.Fatalf("unexpected alice projects: %#v", aliceProjs)
	}

	// Alice cannot access P2 or write to P1 or view settings.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/projects/" + p2.ID, ""},
		{http.MethodPost, "/api/projects/" + p1.ID + "/messages", `{"content":"hi"}`},
		{http.MethodPost, "/api/projects/" + p1.ID + "/memories", `{"path":"a.md","body":"x"}`},
		{http.MethodGet, "/api/settings", ""},
		{http.MethodGet, "/p/" + p2.ID + "/index.html", ""},
	} {
		r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		r.AddCookie(aliceCookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for alice %s %s, got %d (%s)", tc.method, tc.path, w.Code, w.Body.String())
		}
	}

	// Alice CAN view single-port preview for P1!
	prevReq := httptest.NewRequest(http.MethodGet, "/p/"+p1.ID+"/index.html", nil)
	prevReq.AddCookie(aliceCookie)
	prevRec := httptest.NewRecorder()
	h.ServeHTTP(prevRec, prevReq)
	if prevRec.Code != 200 || !strings.Contains(prevRec.Body.String(), "P1 OK") {
		t.Fatalf("expected P1 preview 200, got %d %q", prevRec.Code, prevRec.Body.String())
	}

	// 7. Admin promotes Alice on P1 to member -> Alice can write memory on P1, still cannot access settings.
	usersReq := httptest.NewRequest(http.MethodGet, "/api/admin/users", nil)
	usersReq.AddCookie(adminCookie)
	usersRec := httptest.NewRecorder()
	h.ServeHTTP(usersRec, usersReq)
	var allUsers []struct {
		ID       string `json:"id"`
		Username string `json:"username"`
	}
	_ = json.Unmarshal(usersRec.Body.Bytes(), &allUsers)
	var aliceID string
	for _, u := range allUsers {
		if u.Username == "alice" {
			aliceID = u.ID
		}
	}
	if aliceID == "" {
		t.Fatalf("alice user id not found")
	}

	promoReq := httptest.NewRequest(http.MethodPut, "/api/admin/projects/"+p1.ID+"/members",
		strings.NewReader(`{"userId":"`+aliceID+`","role":"member"}`))
	promoReq.AddCookie(adminCookie)
	promoRec := httptest.NewRecorder()
	h.ServeHTTP(promoRec, promoReq)
	if promoRec.Code != 200 {
		t.Fatalf("promote failed: %d %s", promoRec.Code, promoRec.Body.String())
	}

	memReq := httptest.NewRequest(http.MethodPost, "/api/projects/"+p1.ID+"/memories",
		strings.NewReader(`{"path":"notes.md","title":"笔记","body":"协作者写入"}`))
	memReq.AddCookie(aliceCookie)
	memRec := httptest.NewRecorder()
	h.ServeHTTP(memRec, memReq)
	if memRec.Code != 201 {
		t.Fatalf("expected member write memory 201, got %d %s", memRec.Code, memRec.Body.String())
	}
}

func TestLazyActivitiesGzipAndThumb(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	st, err := storage.Open(filepath.Join(tmp, "agu.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	projRoot := filepath.Join(tmp, "proj")
	_ = os.MkdirAll(projRoot, 0o755)

	// Create a 640x480 noisy PNG so its original size is large (> 50KB) and thumbnailing clearly shrinks it.
	img := image.NewRGBA(image.Rect(0, 0, 640, 480))
	for y := 0; y < 480; y++ {
		for x := 0; x < 640; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8((x*7 + y*13) % 256),
				G: uint8((x*17 ^ y*23) % 256),
				B: uint8((x*y + x + y) % 256),
				A: 255,
			})
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	shotPath := filepath.Join(projRoot, "shot.png")
	if err := os.WriteFile(shotPath, pngBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	prj, err := st.CreateProject(ctx, "测试项目", projRoot, "", "")
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.CreateThread(ctx, prj.ID, "session", "", "测试会话", domain.ModeWork)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		_, _, _ = st.UpsertActivity(ctx, storage.ActivityInput{
			ProjectID: prj.ID, ThreadID: th.ID, ExternalID: "tc_" + string(rune('a'+i)),
			Kind: "read", Title: "读取文件", Status: "done", OutputSummary: strings.Repeat("stdout ", 200),
		})
	}
	_, _, _ = st.UpsertActivity(ctx, storage.ActivityInput{
		ProjectID: prj.ID, ThreadID: th.ID, ExternalID: "tc_run",
		Kind: "execute", Title: "构建中", Status: "running", OutputSummary: "building...",
	})

	cfg := config.Config{
		CLI: config.CLIConfig{
			ShowActivityTrace: true,
		},
		Server: config.ServerConfig{
			CacheDir: filepath.Join(tmp, "cache"),
		},
	}
	srv := New(st, nil, cfg, bus.New())
	h := srv.Handler()

	// 1. Lazy GET /api/threads/{id} with Accept-Encoding: gzip + ETag 304 support.
	req := httptest.NewRequest(http.MethodGet, "/api/threads/"+th.ID, nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("get thread got %d", rec.Code)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected ETag header on thread response")
	}
	req304 := httptest.NewRequest(http.MethodGet, "/api/threads/"+th.ID, nil)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	h.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified || rec304.Body.Len() != 0 {
		t.Fatalf("expected 304 Not Modified with empty body, got %d (%d bytes)", rec304.Code, rec304.Body.Len())
	}
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip Content-Encoding, got %q", rec.Header().Get("Content-Encoding"))
	}
	gzr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip decode: %v", err)
	}
	raw, err := io.ReadAll(gzr)
	_ = gzr.Close()
	if err != nil {
		t.Fatalf("gzip read: %v", err)
	}

	var detail struct {
		Activities       []domain.Activity      `json:"activities"`
		ActivitiesLoaded bool                   `json:"activitiesLoaded"`
		ActivitySummary  domain.ActivitySummary `json:"activitySummary"`
	}
	if err := json.Unmarshal(raw, &detail); err != nil {
		t.Fatalf("unmarshal detail: %v", err)
	}
	if detail.ActivitiesLoaded {
		t.Fatalf("expected activitiesLoaded=false when completed activities are deferred")
	}
	if len(detail.Activities) != 1 || detail.Activities[0].Status != "running" {
		t.Fatalf("expected only 1 running activity upfront, got %#v", detail.Activities)
	}
	if detail.ActivitySummary.Total != 6 || detail.ActivitySummary.Running != 1 || detail.ActivitySummary.Read != 5 {
		t.Fatalf("unexpected activitySummary: %#v", detail.ActivitySummary)
	}

	// 2. Paginated GET /api/threads/{id}/activities.
	p1Req := httptest.NewRequest(http.MethodGet, "/api/threads/"+th.ID+"/activities?offset=0&limit=4", nil)
	p1Rec := httptest.NewRecorder()
	h.ServeHTTP(p1Rec, p1Req)
	var page1 struct {
		Activities []domain.Activity `json:"activities"`
		Total      int               `json:"total"`
		HasMore    bool              `json:"hasMore"`
	}
	_ = json.Unmarshal(p1Rec.Body.Bytes(), &page1)
	if len(page1.Activities) != 4 || page1.Total != 6 || !page1.HasMore {
		t.Fatalf("unexpected page1: %#v", page1)
	}

	// 3. Thumbnail GET /api/projects/{id}/file/raw?path=shot.png&w=160.
	thReq := httptest.NewRequest(http.MethodGet, "/api/projects/"+prj.ID+"/file/raw?path=shot.png&w=160", nil)
	thRec := httptest.NewRecorder()
	h.ServeHTTP(thRec, thReq)
	if thRec.Code != 200 {
		t.Fatalf("thumb status=%d", thRec.Code)
	}
	if ct := thRec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("expected image/jpeg thumb, got %q", ct)
	}
	if thRec.Body.Len() >= pngBuf.Len()/2 {
		t.Fatalf("expected thumb (%d bytes) to be much smaller than original PNG (%d bytes)", thRec.Body.Len(), pngBuf.Len())
	}
	// Mutable project images (both thumb and original) must use no-cache + strong ETag so overwritten files never stay stale.
	if cc := thRec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-cache") {
		t.Fatalf("expected no-cache on project image thumb, got %q", cc)
	}
	thumbETag1 := thRec.Header().Get("ETag")
	if thumbETag1 == "" {
		t.Fatal("expected ETag on project image thumb")
	}
	// Full-size original image check
	origReq1 := httptest.NewRequest(http.MethodGet, "/api/projects/"+prj.ID+"/file/raw?path=shot.png", nil)
	origRec1 := httptest.NewRecorder()
	h.ServeHTTP(origRec1, origReq1)
	if origRec1.Code != 200 {
		t.Fatalf("orig status=%d", origRec1.Code)
	}
	if cc := origRec1.Header().Get("Cache-Control"); !strings.Contains(cc, "no-cache") {
		t.Fatalf("expected no-cache on project image raw, got %q", cc)
	}
	origETag1 := origRec1.Header().Get("ETag")
	if origETag1 == "" {
		t.Fatal("expected ETag on project image raw")
	}
	// Matching ETag returns 304 Not Modified
	orig304Req := httptest.NewRequest(http.MethodGet, "/api/projects/"+prj.ID+"/file/raw?path=shot.png", nil)
	orig304Req.Header.Set("If-None-Match", origETag1)
	orig304Rec := httptest.NewRecorder()
	h.ServeHTTP(orig304Rec, orig304Req)
	if orig304Rec.Code != http.StatusNotModified {
		t.Fatalf("expected 304 for matching project image ETag, got %d", orig304Rec.Code)
	}
	// Overwriting the same filename (even with a different mtime) must immediately invalidate the ETag and return 200 with new bytes.
	img2 := image.NewRGBA(image.Rect(0, 0, 640, 360))
	for y := 0; y < 360; y++ {
		for x := 0; x < 640; x++ {
			img2.SetRGBA(x, y, color.RGBA{R: 220, G: uint8(y % 256), B: uint8(x % 256), A: 255})
		}
	}
	var pngBuf2 bytes.Buffer
	if err := png.Encode(&pngBuf2, img2); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prj.Root, "shot.png"), pngBuf2.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	backTime := time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Second)
	_ = os.Chtimes(filepath.Join(prj.Root, "shot.png"), backTime, backTime)
	origReq2 := httptest.NewRequest(http.MethodGet, "/api/projects/"+prj.ID+"/file/raw?path=shot.png", nil)
	origReq2.Header.Set("If-None-Match", origETag1)
	origRec2 := httptest.NewRecorder()
	h.ServeHTTP(origRec2, origReq2)
	if origRec2.Code != http.StatusOK || !bytes.Equal(origRec2.Body.Bytes(), pngBuf2.Bytes()) {
		t.Fatalf("expected 200 with overwritten image bytes, got %d (len=%d vs %d)", origRec2.Code, origRec2.Body.Len(), pngBuf2.Len())
	}
	if origRec2.Header().Get("ETag") == origETag1 {
		t.Fatalf("expected new ETag after image overwrite, still got %q", origETag1)
	}
}
