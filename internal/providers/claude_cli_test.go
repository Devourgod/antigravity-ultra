package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseClaudeJSONOutput(t *testing.T) {
	seq := 0
	nextID := func() string {
		seq++
		return fmt.Sprintf("call_c_%d", seq)
	}

	// 1. Normal text response with cached + uncached input tokens
	rawText := `{"type":"result","subtype":"success","is_error":false,"result":"已分析完成。","usage":{"input_tokens":50,"cache_read_input_tokens":150,"output_tokens":30}}`
	var delta string
	res, err := parseClaudeJSONOutput(rawText, false, nextID, func(d Delta) { delta += d.Text })
	if err != nil {
		t.Fatalf("parse text: %v", err)
	}
	if res.Text != "已分析完成。" || delta != "已分析完成。" {
		t.Fatalf("unexpected text=%q delta=%q", res.Text, delta)
	}
	if res.Usage.PromptTokens != 200 || res.Usage.CompletionTokens != 30 || res.Usage.TotalTokens != 230 {
		t.Fatalf("unexpected usage: %+v", res.Usage)
	}

	// 2. Coordinator tool-call JSON inside result string
	rawTool := `{"type":"result","subtype":"success","is_error":false,"result":"{\"calls\":[{\"tool\":\"dispatch\",\"arguments\":{\"title\":\"修bug\",\"node_id\":\"node_b\",\"engine\":\"claude\"}}]}","usage":{"input_tokens":80,"output_tokens":20}}`
	res, err = parseClaudeJSONOutput(rawTool, true, nextID, nil)
	if err != nil {
		t.Fatalf("parse tool: %v", err)
	}
	if len(res.ToolCalls) != 1 || res.ToolCalls[0].Function.Name != "dispatch" {
		t.Fatalf("expected 1 dispatch tool call, got %+v", res.ToolCalls)
	}

	// 3. is_error returns error
	rawErr := `{"type":"result","subtype":"error_during_execution","is_error":true,"result":"not authenticated"}`
	if _, err := parseClaudeJSONOutput(rawErr, false, nextID, nil); err == nil || !strings.Contains(err.Error(), "not authenticated") {
		t.Fatalf("expected error for is_error=true, got %v", err)
	}
}

func TestPickClaudeModelSkipsNonClaudeIDs(t *testing.T) {
	if got := pickClaudeModel("gemini-4-neon-high", "claude-sonnet-4-6"); got != "claude-sonnet-4-6" {
		t.Fatalf("expected fallback to default claude model, got %q", got)
	}
	if got := pickClaudeModel("gemini-4-neon-high", "agy-default"); got != "" {
		t.Fatalf("expected empty model when both are non-claude placeholders, got %q", got)
	}
	if got := pickClaudeModel("claude-opus-4-6", "claude-sonnet-4-6"); got != "claude-opus-4-6" {
		t.Fatalf("expected request claude model, got %q", got)
	}
}

func TestHelperClaudeProviderProcess(t *testing.T) {
	if os.Getenv("AGU_TEST_CLAUDE_PROV_HELPER") != "1" {
		return
	}
	mode := os.Getenv("AGU_TEST_CLAUDE_PROV_MODE")
	stdinBytes, _ := io.ReadAll(os.Stdin)

	switch mode {
	case "text":
		out := map[string]any{
			"type":     "result",
			"subtype":  "success",
			"is_error": false,
			"result":   fmt.Sprintf("reply(len=%d,cfg=%s)", len(stdinBytes), os.Getenv("CLAUDE_CONFIG_DIR")),
			"usage":    map[string]any{"input_tokens": 40, "output_tokens": 15},
		}
		b, _ := json.Marshal(out)
		fmt.Fprintln(os.Stdout, string(b))

	case "tool":
		toolJSON := `{"tool":"dispatch","arguments":{"title":"并行构建","engine":"claude"}}`
		out := map[string]any{
			"type":     "result",
			"subtype":  "success",
			"is_error": false,
			"result":   toolJSON,
			"usage":    map[string]any{"input_tokens": 60, "output_tokens": 25},
		}
		b, _ := json.Marshal(out)
		fmt.Fprintln(os.Stdout, string(b))

	case "hang":
		time.Sleep(15 * time.Second)
	}
	os.Exit(0)
}

func TestClaudeCLIProviderStream(t *testing.T) {
	fakeBin := filepath.Join(t.TempDir(), "fake-claude.exe")
	if err := os.WriteFile(fakeBin, []byte("stub"), 0755); err != nil {
		t.Fatal(err)
	}
	customCfg := filepath.Join(t.TempDir(), "cfg")

	t.Setenv("AGU_TEST_CLAUDE_PROV_HELPER", "1")

	var capturedArgs []string
	orig := makeClaudeProviderCommand
	makeClaudeProviderCommand = func(ctx context.Context, bin string, args []string) *exec.Cmd {
		capturedArgs = append([]string(nil), args...)
		return exec.CommandContext(ctx, os.Args[0], "-test.run=TestHelperClaudeProviderProcess")
	}
	t.Cleanup(func() { makeClaudeProviderCommand = orig })

	prov := NewClaudeCLI(fakeBin, "claude-sonnet-4-6", customCfg)
	if prov.Name() != "claude" {
		t.Fatalf("expected provider name claude, got %q", prov.Name())
	}

	// 1. Plain text streaming (also verifies non-claude req.Model falls back to defaultModel)
	t.Setenv("AGU_TEST_CLAUDE_PROV_MODE", "text")
	var streamed string
	res, err := prov.Stream(context.Background(), Request{
		Model: "gemini-4-neon-high",
		Messages: []Message{
			{Role: "system", Content: "你是协调器"},
			{Role: "user", Content: "总结下状态"},
		},
	}, func(d Delta) { streamed += d.Text })
	if err != nil {
		t.Fatalf("Stream text failed: %v", err)
	}
	joined := strings.Join(capturedArgs, " ")
	for _, want := range []string{"-p", "--output-format json", "--permission-mode plan", "--no-session-persistence", "--model claude-sonnet-4-6"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing expected flag %q in %v", want, capturedArgs)
		}
	}
	if !strings.Contains(res.Text, "cfg="+customCfg) || streamed != res.Text {
		t.Fatalf("unexpected text=%q streamed=%q", res.Text, streamed)
	}
	if res.Usage.PromptTokens != 40 || res.Usage.CompletionTokens != 15 {
		t.Fatalf("unexpected usage: %+v", res.Usage)
	}

	// 2. Tool-call parsing
	t.Setenv("AGU_TEST_CLAUDE_PROV_MODE", "tool")
	res2, err := prov.Stream(context.Background(), Request{
		Messages: []Message{{Role: "user", Content: "帮我派发一个任务"}},
		Tools: []ToolSpec{{
			Type: "function",
			Function: FunctionSpec{
				Name:        "dispatch",
				Description: "派发工作会话",
				Parameters:  json.RawMessage(`{"type":"object"}`),
			},
		}},
	}, nil)
	if err != nil {
		t.Fatalf("Stream tool failed: %v", err)
	}
	if len(res2.ToolCalls) != 1 || res2.ToolCalls[0].Function.Name != "dispatch" {
		t.Fatalf("expected dispatch tool call, got %+v", res2.ToolCalls)
	}

	// 3. Effort suffix in model selector emits --model <base> --effort <level>
	t.Setenv("AGU_TEST_CLAUDE_PROV_MODE", "text")
	if _, err := prov.Stream(context.Background(), Request{
		Model:    "opus:max",
		Messages: []Message{{Role: "user", Content: "deep check"}},
	}, nil); err != nil {
		t.Fatalf("Stream with effort failed: %v", err)
	}
	joinedEffort := strings.Join(capturedArgs, " ")
	for _, want := range []string{"--model opus", "--effort max"} {
		if !strings.Contains(joinedEffort, want) {
			t.Errorf("missing expected flag %q in %v", want, capturedArgs)
		}
	}

	// 4. Cancellation
	t.Setenv("AGU_TEST_CLAUDE_PROV_MODE", "hang")
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := prov.Stream(ctx, Request{Messages: []Message{{Role: "user", Content: "wait"}}}, nil); err != context.DeadlineExceeded {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
}

func TestSplitClaudeModelEffortAndDefaults(t *testing.T) {
	cases := []struct {
		in         string
		wantModel  string
		wantEffort string
	}{
		{"", "", ""},
		{"opus", "opus", ""},
		{"opus:low", "opus", "low"},
		{"opus:medium", "opus", "medium"},
		{"opus:high", "opus", "high"},
		{"opus:xhigh", "opus", "xhigh"},
		{"opus:max", "opus", "max"},
		{"claude-opus-4-6:MAX", "claude-opus-4-6", "max"},
		{"custom:unknown", "custom:unknown", ""},
		{":max", ":max", ""},
	}
	for _, tc := range cases {
		gotM, gotE := SplitClaudeModelEffort(tc.in)
		if gotM != tc.wantModel || gotE != tc.wantEffort {
			t.Errorf("SplitClaudeModelEffort(%q) = (%q, %q), want (%q, %q)", tc.in, gotM, gotE, tc.wantModel, tc.wantEffort)
		}
	}

	defaults := DefaultClaudeModels()
	hasOpusMax := false
	hasSonnetXHigh := false
	for _, opt := range defaults {
		if opt.ID == "opus:max" && opt.Name == "Opus Latest (Max)" {
			hasOpusMax = true
		}
		if opt.ID == "sonnet:xhigh" && opt.Name == "Sonnet Latest (Extra High)" {
			hasSonnetXHigh = true
		}
	}
	if !hasOpusMax || !hasSonnetXHigh {
		t.Fatalf("DefaultClaudeModels missing expected effort tiers: %+v", defaults)
	}
}
