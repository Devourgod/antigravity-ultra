package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"agu/internal/agent"
	"agu/internal/bus"
	"agu/internal/config"
	"agu/internal/providers"
	"agu/internal/storage"
)

func TestSettingsPromptsRoundtrip(t *testing.T) {
	tmp := t.TempDir()
	st, err := storage.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cfg := config.Default()
	cfg.Provider = "mock"
	cfg.Server.Token = "tok"
	cfg.Path = filepath.Join(tmp, "settings.json")

	hub := bus.New()
	rt := agent.New(st, cfg, providers.NewMock(), hub)
	defer rt.Close()

	srv := New(st, rt, cfg, hub)
	h := srv.Handler()

	// 1. GET /api/settings exposes built-in defaultPrompts
	req := httptest.NewRequest(http.MethodGet, "/api/settings", nil)
	req.Header.Set("X-AGU-Token", "tok")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET /api/settings status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got struct {
		Prompts        config.PromptsConfig `json:"prompts"`
		DefaultPrompts config.PromptsConfig `json:"defaultPrompts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.DefaultPrompts.Coordinator == "" || got.DefaultPrompts.SessionWork == "" ||
		got.DefaultPrompts.MemoryScribe == "" || got.DefaultPrompts.MemoryCurator == "" ||
		got.DefaultPrompts.CoordinatorReport == "" {
		t.Fatalf("expected all 5 defaultPrompts populated, got %+v", got.DefaultPrompts)
	}

	// 2. PATCH /api/settings saves custom prompt override and collapses default-identical values to ""
	body, _ := json.Marshal(map[string]any{
		"prompts": config.PromptsConfig{
			Coordinator:   "自定义协调器规则",
			MemoryCurator: got.DefaultPrompts.MemoryCurator, // same as default -> stored as ""
		},
	})
	patchReq := httptest.NewRequest(http.MethodPatch, "/api/settings", strings.NewReader(string(body)))
	patchReq.Header.Set("X-AGU-Token", "tok")
	patchRec := httptest.NewRecorder()
	h.ServeHTTP(patchRec, patchReq)
	if patchRec.Code != 200 {
		t.Fatalf("PATCH /api/settings status=%d body=%s", patchRec.Code, patchRec.Body.String())
	}
	var after struct {
		Prompts config.PromptsConfig `json:"prompts"`
	}
	if err := json.Unmarshal(patchRec.Body.Bytes(), &after); err != nil {
		t.Fatal(err)
	}
	if after.Prompts.Coordinator != "自定义协调器规则" {
		t.Fatalf("expected custom coordinator prompt saved, got %q", after.Prompts.Coordinator)
	}
	if after.Prompts.MemoryCurator != "" {
		t.Fatalf("expected default-identical curator prompt normalized to empty, got %q", after.Prompts.MemoryCurator)
	}

	// 3. Reloading config from disk preserves custom prompt
	reloaded, err := config.Load(cfg.Path)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Prompts.Coordinator != "自定义协调器规则" {
		t.Fatalf("expected persisted prompt in settings.json, got %+v", reloaded.Prompts)
	}
}
