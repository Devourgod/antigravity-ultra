package executor

import (
	"context"
	"strings"
	"testing"

	"agu/internal/acp"
)

func TestNormalizeEngineCodex(t *testing.T) {
	for _, alias := range []string{"codex", "codex-cli", "codex_cli", "openai-codex", " Codex "} {
		if got := NormalizeEngine(alias); got != EngineCodex {
			t.Fatalf("NormalizeEngine(%q) = %q, want %q", alias, got, EngineCodex)
		}
	}
}

func TestCleanCodexModel(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"codex-default", ""},
		{"agy-default", ""},
		{"claude-sonnet-4-6", ""},
		{"gemini-4-neon-xhigh", ""},
		{"sonnet", ""},
		{"gpt-6.3-astra", "gpt-6.3-astra"},
		{"o3", "o3"},
	}
	for _, tc := range cases {
		if got := cleanCodexModel(tc.in); got != tc.want {
			t.Fatalf("cleanCodexModel(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFormatCodexMCPConfigArg(t *testing.T) {
	arg := formatCodexMCPConfigArg(acp.MCPServerSpec{
		Name:    "agu",
		Command: `F:\AI\YMXC\bin\agu.exe`,
		Args:    []string{"mcp-serve", "--server", "http://127.0.0.1:17890"},
		Env: []acp.MCPEnvVar{
			{Name: "AGU_MCP_TOKEN", Value: "tok123"},
		},
	})
	if !strings.HasPrefix(arg, `mcp_servers.agu={command="F:\\AI\\YMXC\\bin\\agu.exe"`) {
		t.Fatalf("unexpected mcp_servers prefix: %s", arg)
	}
	if !strings.Contains(arg, `args=["mcp-serve","--server","http://127.0.0.1:17890"]`) {
		t.Fatalf("missing args in %s", arg)
	}
	if !strings.Contains(arg, `env={AGU_MCP_TOKEN="tok123"}`) {
		t.Fatalf("missing env in %s", arg)
	}
}

func TestBuildCodexExecArgs(t *testing.T) {
	args := buildCodexExecArgs(TurnRequest{
		WorkDir:     `F:\AI\YMXC`,
		Mode:        "work",
		Model:       "gpt-6.3-astra@xhigh",
		ProjectID:   "prj_1",
		ThreadID:    "thd_1",
		MCPCommand:  "agu.exe",
		MCPServerURL: "http://127.0.0.1:17890",
	}, []string{`C:\tmp\img1.png`}, false)

	joined := strings.Join(args, " ")
	for _, want := range []string{
		"exec --json --skip-git-repo-check",
		`-C F:\AI\YMXC`,
		"--dangerously-bypass-approvals-and-sandbox",
		"-m gpt-6.3-astra",
		`-c model_reasoning_effort="xhigh"`,
		"-c mcp_servers.agu=",
		`-i C:\tmp\img1.png`,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in %q", want, joined)
		}
	}
	if args[len(args)-1] != "-" {
		t.Fatalf("expected trailing stdin marker '-', got %q", args[len(args)-1])
	}

	resumeArgs := buildCodexExecArgs(TurnRequest{
		CLISessionID: "01a26a0c-a524-71a0-9c02-f57c3371ecb8",
		Mode:         "verify",
	}, nil, true)
	rJoined := strings.Join(resumeArgs, " ")
	if !strings.Contains(rJoined, "exec resume --json --skip-git-repo-check") {
		t.Fatalf("unexpected resume args: %q", rJoined)
	}
	if !strings.Contains(rJoined, `sandbox_mode="read-only"`) {
		t.Fatalf("expected read-only sandbox on verify resume: %q", rJoined)
	}
	if resumeArgs[len(resumeArgs)-2] != "01a26a0c-a524-71a0-9c02-f57c3371ecb8" || resumeArgs[len(resumeArgs)-1] != "-" {
		t.Fatalf("expected <session_id> - at end, got %v", resumeArgs)
	}
}

func TestCodexStreamParser(t *testing.T) {
	var sid string
	var textBuf strings.Builder
	var thoughtBuf strings.Builder
	var tools []acp.ToolUpdate
	var plan []acp.PlanEntry
	var stderrs []string

	p := newCodexStreamParser("", Callbacks{
		OnSessionID:    func(id string) { sid = id },
		OnTextDelta:    func(s string) { textBuf.WriteString(s) },
		OnThoughtDelta: func(s string) { thoughtBuf.WriteString(s) },
		OnToolUpdate:   func(u acp.ToolUpdate) { tools = append(tools, u) },
		OnPlan:         func(e []acp.PlanEntry) { plan = e },
		OnStderr:       func(s string) { stderrs = append(stderrs, s) },
	})

	lines := []string{
		`{"type":"thread.started","thread_id":"01a26a0c-a524-71a0-9c02-f57c3371ecb8"}`,
		`{"type":"item.completed","item":{"id":"item_0","type":"error","message":"metadata warning"}}`,
		`{"type":"turn.started"}`,
		`{"type":"item.completed","item":{"id":"item_1","type":"reasoning","text":"Checking repo..."}}`,
		`{"type":"item.started","item":{"id":"item_2","type":"command_execution","command":"go test ./...","status":"in_progress"}}`,
		`{"type":"item.completed","item":{"id":"item_2","type":"command_execution","command":"go test ./...","aggregated_output":"ok","exit_code":0,"status":"completed"}}`,
		`{"type":"item.completed","item":{"id":"item_3","type":"file_change","changes":[{"path":"main.go","kind":"update"}],"status":"completed"}}`,
		`{"type":"item.completed","item":{"id":"item_4","type":"todo_list","items":[{"text":"Run tests","completed":true}]}}`,
		`{"type":"item.updated","item":{"id":"item_5","type":"agent_message","text":"Hello"}}`,
		`{"type":"item.completed","item":{"id":"item_5","type":"agent_message","text":"Hello world"}}`,
		`{"type":"turn.completed","usage":{"input_tokens":120,"output_tokens":45}}`,
	}
	for _, ln := range lines {
		p.HandleLine([]byte(ln))
	}

	res := p.Result()
	if sid != "01a26a0c-a524-71a0-9c02-f57c3371ecb8" || res.CLISessionID != sid {
		t.Fatalf("unexpected session id: sid=%q res=%q", sid, res.CLISessionID)
	}
	if textBuf.String() != "Hello world" || res.FinalText != "Hello world" {
		t.Fatalf("unexpected text: stream=%q final=%q", textBuf.String(), res.FinalText)
	}
	if thoughtBuf.String() != "Checking repo..." {
		t.Fatalf("unexpected thought: %q", thoughtBuf.String())
	}
	if len(tools) != 3 || tools[0].Status != "running" || tools[1].Status != "done" || tools[2].Kind != "edit" {
		t.Fatalf("unexpected tools: %+v", tools)
	}
	if len(plan) != 1 || plan[0].Status != "completed" {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	if len(stderrs) != 1 || stderrs[0] != "metadata warning" {
		t.Fatalf("unexpected stderrs: %+v", stderrs)
	}
	if res.UsageIn != 120 || res.UsageOut != 45 {
		t.Fatalf("unexpected usage: in=%d out=%d", res.UsageIn, res.UsageOut)
	}
	if p.isError {
		t.Fatal("non-fatal error item must not mark turn failed")
	}

	// Verify turn.failed sets isError
	p.HandleLine([]byte(`{"type":"turn.failed","error":{"message":"quota exceeded"}}`))
	if !p.isError || p.errorMessage != "quota exceeded" {
		t.Fatalf("expected turn.failed error, got isError=%v msg=%q", p.isError, p.errorMessage)
	}
	_ = context.Background()
}
