package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agu/internal/domain"
	"agu/internal/providers"
	"agu/internal/storage"
)

func TestLatestUserAttachmentsScopingAndProviderMessage(t *testing.T) {
	rt, store, p := newTestRuntime(t)
	ctx := context.Background()

	rel := filepath.ToSlash(filepath.Join(p.ID, "upl_lamp.png"))
	abs := filepath.Join(rt.Config().Server.UploadDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	pngStub := []byte("\x89PNG\r\n\x1a\nfake-png-bytes")
	if err := os.WriteFile(abs, pngStub, 0o644); err != nil {
		t.Fatal(err)
	}
	u, err := store.CreateUpload(ctx, p.ID, rel, "image/png", "lamp.png", int64(len(pngStub)))
	if err != nil {
		t.Fatal(err)
	}
	attBytes, _ := json.Marshal([]domain.Attachment{{
		ID: u.ID, URL: "/api/uploads/" + u.ID, Mime: u.Mime, Name: u.Name,
	}})

	th, err := store.CreateThread(ctx, p.ID, domain.ThreadSession, "", "调亮烧烤店吊灯", domain.ModeWork)
	if err != nil {
		t.Fatal(err)
	}
	msg1, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID:   p.ID,
		ThreadID:    th.ID,
		Role:        "user",
		Kind:        "chat",
		Body:        "有玩家说有些灯太暗了，图片中的灯",
		Attachments: string(attBytes),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Verify toProviderMessage preserves both text and base64 image_url part.
	pm := rt.toProviderMessage(ctx, msg1)
	if pm.Content != msg1.Body || len(pm.Parts) != 2 {
		t.Fatalf("expected text + image_url parts, got content=%q parts=%+v", pm.Content, pm.Parts)
	}
	if pm.Parts[1].Type != "image_url" || pm.Parts[1].ImageURL == nil || !strings.HasPrefix(pm.Parts[1].ImageURL.URL, "data:image/png;base64,") {
		t.Fatalf("unexpected image part: %+v", pm.Parts[1])
	}

	// Turn 1: both resumed and cold-replay modes find the image.
	got1 := rt.latestUserAttachments(ctx, th.ID, true)
	if len(got1) != 1 || got1[0].Mime != "image/png" || got1[0].Path != abs {
		t.Fatalf("expected turn-1 attachment, got %+v", got1)
	}

	// Turn 2: text-only follow-up.
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID,
		ThreadID:  th.ID,
		Role:      "user",
		Kind:      "chat",
		Body:      "好的，开始修改吧",
	}); err != nil {
		t.Fatal(err)
	}

	// Resumed ACP session (onlyLatestUser=true) must NOT re-send Turn 1's image.
	if gotResumed := rt.latestUserAttachments(ctx, th.ID, true); len(gotResumed) != 0 {
		t.Fatalf("expected resumed session to skip old turn image, got %+v", gotResumed)
	}
	// Cold replay (onlyLatestUser=false) still recovers Turn 1's recent image within 2 user turns.
	if gotCold := rt.latestUserAttachments(ctx, th.ID, false); len(gotCold) != 1 {
		t.Fatalf("expected cold replay to recover recent image, got %+v", gotCold)
	}

	// Turn 3: another text-only turn pushes Turn 1 outside the 2-turn window.
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID,
		ThreadID:  th.ID,
		Role:      "user",
		Kind:      "chat",
		Body:      "顺便把字体也放大一点",
	}); err != nil {
		t.Fatal(err)
	}
	if gotOld := rt.latestUserAttachments(ctx, th.ID, false); len(gotOld) != 0 {
		t.Fatalf("expected image older than 2 user turns not to be re-attached, got %+v", gotOld)
	}
}

type staticToolProvider struct {
	args string
}

func (staticToolProvider) Name() string { return "test-static-tool" }

func (p staticToolProvider) Stream(_ context.Context, _ providers.Request, _ func(providers.Delta)) (providers.Result, error) {
	return providers.Result{
		ToolCalls: []providers.ToolCall{{
			ID:   "call_recent_img",
			Type: "function",
			Function: providers.FunctionCall{
				Name:      "dispatch",
				Arguments: p.args,
			},
		}},
	}, nil
}

func TestCoordinatorCrossTurnImageForwarding(t *testing.T) {
	rt, store, p := newTestRuntime(t)
	ctx := context.Background()

	rel := filepath.ToSlash(filepath.Join(p.ID, "upl_chart.png"))
	abs := filepath.Join(rt.Config().Server.UploadDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte("\x89PNG\r\n\x1a\nchart"), 0o644); err != nil {
		t.Fatal(err)
	}
	u, err := store.CreateUpload(ctx, p.ID, rel, "image/png", "chart.png", 13)
	if err != nil {
		t.Fatal(err)
	}
	attBytes, _ := json.Marshal([]domain.Attachment{{
		ID: u.ID, URL: "/api/uploads/" + u.ID, Mime: u.Mime, Name: u.Name,
	}})

	coord, err := store.CoordinatorThread(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Turn 1: user uploads screenshot and asks coordinator opinion.
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID:   p.ID,
		ThreadID:    coord.ID,
		Role:        "user",
		Kind:        "chat",
		Body:        "想把刮刮乐加到手机内，你怎么看？",
		Attachments: string(attBytes),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID,
		ThreadID:  coord.ID,
		Role:      "assistant",
		Kind:      "chat",
		Body:      "方向很准，要我开个会话摸底代码吗？",
	}); err != nil {
		t.Fatal(err)
	}
	// Turn 2: text-only confirmation ("可以 开个会话吧").
	if _, err := store.AddMessage(ctx, storage.MessageInput{
		ProjectID: p.ID,
		ThreadID:  coord.ID,
		Role:      "user",
		Kind:      "chat",
		Body:      "可以 开个会话吧",
	}); err != nil {
		t.Fatal(err)
	}

	// Case A: include_recent_images=true forwards Turn 1's screenshot into the new work session.
	rt.cfgMu.Lock()
	rt.prov = staticToolProvider{args: `{"title":"手机刮刮乐规划","brief":"摸底手机入口与广告埋点","include_recent_images":true}`}
	rt.cfgMu.Unlock()
	if err := rt.runCoordinator(ctx, p.ID); err != nil {
		t.Fatalf("runCoordinator include_recent_images=true failed: %v", err)
	}
	threads, err := store.ListThreads(ctx, p.ID, true)
	if err != nil || len(threads) != 1 {
		t.Fatalf("expected 1 dispatched thread, got %d (err=%v)", len(threads), err)
	}
	gotAtts := rt.latestUserAttachments(ctx, threads[0].ID, true)
	if len(gotAtts) != 1 || gotAtts[0].Attachment.ID != u.ID {
		t.Fatalf("expected previous turn screenshot to be forwarded, got %+v", gotAtts)
	}

	// Case B: unrelated follow-up with include_recent_images=false does NOT leak the previous screenshot.
	rt.cfgMu.Lock()
	rt.prov = staticToolProvider{args: `{"title":"无关任务","brief":"修一下设置页文案","include_recent_images":false}`}
	rt.cfgMu.Unlock()
	if err := rt.runCoordinator(ctx, p.ID); err != nil {
		t.Fatalf("runCoordinator include_recent_images=false failed: %v", err)
	}
	threads, err = store.ListThreads(ctx, p.ID, true)
	if err != nil || len(threads) != 2 {
		t.Fatalf("expected 2 threads, got %d (err=%v)", len(threads), err)
	}
	var unrelatedID string
	for _, th := range threads {
		if th.Title == "无关任务" {
			unrelatedID = th.ID
		}
	}
	if leaked := rt.latestUserAttachments(ctx, unrelatedID, true); len(leaked) != 0 {
		t.Fatalf("expected unrelated dispatch not to inherit previous screenshot, got %+v", leaked)
	}
}
