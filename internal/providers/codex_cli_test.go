package providers

import "testing"

func TestMergeCodexModelsFromCachePreservesDefaultsAndAddsExtras(t *testing.T) {
	raw := []byte(`{
		"models": [
			{"slug": "gpt-6.4-pro", "display_name": "GPT-6.4-Pro", "visibility": "list"},
			{"slug": "gpt-6.1-terra", "display_name": "GPT-6.1 Terra Custom", "visibility": "list"},
			{"slug": "gpt-reserve", "display_name": "GPT-Reserve", "visibility": "hide"}
		]
	}`)
	got := mergeCodexModelsFromCache(raw)
	if len(got) < len(DefaultCodexModels())+1 {
		t.Fatalf("expected extra + defaults, got %+v", got)
	}
	if got[0].ID != "gpt-6.4-pro" {
		t.Fatalf("expected extra cache model first, got %+v", got[0])
	}
	has := map[string]string{}
	for _, m := range got {
		has[m.ID] = m.Name
	}
	for _, req := range []string{"gpt-6.3-astra", "gpt-6.2-sol", "gpt-6.2-astra", "gpt-6.1-terra"} {
		if _, ok := has[req]; !ok {
			t.Fatalf("missing required model %q in %+v", req, got)
		}
	}
	if has["gpt-6.1-terra"] != "GPT-6.1 Terra Custom" {
		t.Fatalf("expected cache display name override, got %q", has["gpt-6.1-terra"])
	}
	if _, hidden := has["gpt-reserve"]; hidden {
		t.Fatalf("expected hidden model omitted")
	}
}
