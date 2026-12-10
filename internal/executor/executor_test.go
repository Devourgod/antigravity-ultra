package executor

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agu/internal/acp"
	"agu/internal/providers"
)

func TestNormalizeEngine(t *testing.T) {
	cases := map[string]string{
		"":                EngineAgy,
		"agy":             EngineAgy,
		"AGY":             EngineAgy,
		"antigravity":     EngineAgy,
		"claude":          EngineClaude,
		"claude-code":     EngineClaude,
		"claude_code":     EngineClaude,
		"ClaudeCode":      EngineClaude,
		"gemini":          EngineGeminiCLI,
		"gemini-cli":      EngineGeminiCLI,
		"gemini_cli":      EngineGeminiCLI,
		" custom-engine ": "custom-engine",
	}
	for in, want := range cases {
		if got := NormalizeEngine(in); got != want {
			t.Errorf("NormalizeEngine(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildMCPServerSpec(t *testing.T) {
	if specs := BuildMCPServerSpec(TurnRequest{}); len(specs) != 0 {
		t.Fatalf("expected nil/empty specs when command/url missing, got %+v", specs)
	}

	specs := BuildMCPServerSpec(TurnRequest{
		ProjectID:      "prj_1",
		ThreadID:       "thr_2",
		MCPCommand:     "/usr/local/bin/agu",
		MCPServerURL:   "http://127.0.0.1:17890",
		MCPToken:       "tok_secret",
		MCPTokenHeader: "X-AGU-Node-Token",
		MCPRole:        "",
	})
	if len(specs) != 1 {
		t.Fatalf("expected 1 MCP spec, got %d", len(specs))
	}
	s := specs[0]
	if s.Name != "agu" || s.Command != "/usr/local/bin/agu" {
		t.Fatalf("unexpected spec header: %+v", s)
	}
	wantArgs := []string{"mcp-serve", "--server", "http://127.0.0.1:17890", "--project", "prj_1", "--thread", "thr_2", "--role", "standard"}
	if strings.Join(s.Args, "|") != strings.Join(wantArgs, "|") {
		t.Fatalf("args = %v, want %v", s.Args, wantArgs)
	}
	envMap := map[string]string{}
	for _, kv := range s.Env {
		envMap[kv.Name] = kv.Value
	}
	if envMap["AGU_MCP_TOKEN"] != "tok_secret" || envMap["AGU_MCP_HEADER"] != "X-AGU-Node-Token" {
		t.Fatalf("unexpected MCP env: %+v", s.Env)
	}
}

func TestDefaultClaudeModelsAndResolveBinary(t *testing.T) {
	models := DefaultClaudeModels()
	if len(models) < 6 {
		t.Fatalf("expected at least 6 default claude models, got %d", len(models))
	}
	seen := map[string]bool{}
	for _, m := range models {
		seen[m.ID] = true
	}
	for _, want := range []string{
		"opus:low", "opus:medium", "opus:high", "opus:xhigh", "opus:max",
		"sonnet:medium", "sonnet:high", "sonnet:max",
		"claude-opus-4-6:max", "claude-sonnet-4-6:high",
		"haiku", "claude-haiku-4-5",
	} {
		if !seen[want] {
			t.Errorf("missing expected Claude model %q in %+v", want, models)
		}
	}

	fakeBin := filepath.Join(t.TempDir(), "fake-claude.exe")
	if err := os.WriteFile(fakeBin, []byte("stub"), 0755); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveClaudeBinary(fakeBin)
	if err != nil || got != fakeBin {
		t.Fatalf("ResolveClaudeBinary(%q) = (%q, %v), want %q", fakeBin, got, err, fakeBin)
	}
	if _, err := ResolveClaudeBinary(filepath.Join(t.TempDir(), "does-not-exist-claude")); err == nil {
		t.Fatalf("expected error for missing explicit claude binary")
	}
}

func TestDetectEngines(t *testing.T) {
	tmp := t.TempDir()
	fakeClaude := filepath.Join(tmp, "claude-fake.exe")
	if err := os.WriteFile(fakeClaude, []byte("stub"), 0755); err != nil {
		t.Fatal(err)
	}

	origList := listAgyModelsFunc
	listAgyModelsFunc = func(ctx context.Context, binary string) ([]providers.ModelOption, error) {
		return []providers.ModelOption{{ID: "agy-test-model", Name: "Agy Test"}}, nil
	}
	defer func() { listAgyModelsFunc = origList }()

	statuses := DetectEngines(context.Background(), "", fakeClaude, "")
	if len(statuses) != 3 {
		t.Fatalf("expected 3 engine statuses, got %d", len(statuses))
	}
	if statuses[0].Engine != EngineAgy || statuses[1].Engine != EngineClaude || statuses[2].Engine != EngineGeminiCLI {
		t.Fatalf("unexpected engine order: %+v", statuses)
	}
	if !statuses[1].Available || statuses[1].ResolvedPath != fakeClaude {
		t.Fatalf("expected fake claude available at %q, got %+v", fakeClaude, statuses[1])
	}
	if len(statuses[1].Models) == 0 {
		t.Fatalf("expected claude models populated")
	}
}

func TestRunTurnUnsupportedEngine(t *testing.T) {
	_, err := RunTurn(context.Background(), TurnRequest{Engine: "unknown-engine"}, Callbacks{})
	if err == nil || !strings.Contains(err.Error(), "不支持的执行引擎") {
		t.Fatalf("expected unsupported engine error, got %v", err)
	}
}

// TestHelperACPSubprocess acts as a fake ACP stdio agent for acp_runner.go tests.
func TestHelperACPSubprocess(t *testing.T) {
	if os.Getenv("AGU_TEST_EXECUTOR_ACP") != "1" {
		return
	}
	mode := os.Getenv("AGU_TEST_EXECUTOR_ACP_MODE")
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)

	write := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintln(os.Stdout, string(b))
	}

	var promptCount int
	var lastModel, lastMode string
	var pendingPromptID json.RawMessage

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var msg struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}

		switch msg.Method {
		case "initialize":
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"protocolVersion": 1,
					"agentCapabilities": map[string]any{
						"loadSession": true,
						"_meta": map[string]any{
							"antigravity": map[string]any{
								"systemPrompt": map[string]any{"append": true},
							},
						},
					},
				},
			})

		case "session/load":
			var p struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			// Emit historical replay chunk during loadSession — runner MUST ignore it!
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": p.SessionID,
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": "REPLAYED_OLD_HISTORY_SHOULD_BE_IGNORED"},
					},
				},
			})
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result":  map[string]any{},
			})

		case "session/new":
			var p struct {
				MCPServers []acp.MCPServerSpec `json:"mcpServers"`
				Meta       struct {
					Antigravity struct {
						SystemPrompt struct {
							Append string `json:"append"`
						} `json:"systemPrompt"`
					} `json:"antigravity"`
				} `json:"_meta"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			sid := "ses_exec_1"
			if p.Meta.Antigravity.SystemPrompt.Append != "" {
				sid = "ses_exec_sys"
			}
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result":  map[string]any{"sessionId": sid},
			})

		case "session/set_model":
			var p struct {
				ModelID string `json:"modelId"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			lastModel = p.ModelID
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})

		case "session/set_mode":
			var p struct {
				ModeID string `json:"modeId"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			lastMode = p.ModeID
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})

		case "session/cancel":
			if len(pendingPromptID) > 0 {
				write(map[string]any{
					"jsonrpc": "2.0",
					"id":      pendingPromptID,
					"result":  map[string]any{"stopReason": "cancelled"},
				})
				pendingPromptID = nil
			}

		case "session/prompt":
			promptCount++
			var p struct {
				SessionID string             `json:"sessionId"`
				Prompt    []acp.ContentBlock `json:"prompt"`
			}
			_ = json.Unmarshal(msg.Params, &p)

			switch mode {
			case "cancel":
				pendingPromptID = msg.ID
				// Wait for session/cancel notification from runner.
				continue

			case "transient-retry":
				if promptCount == 1 {
					write(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": p.SessionID,
							"update": map[string]any{
								"sessionUpdate": "agent_message_chunk",
								"content":       map[string]any{"type": "text", "text": "⚠ NOT_FOUND (code 404): Requested entity was not found."},
							},
						},
					})
					write(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result": map[string]any{
							"stopReason": "end_turn",
							"usage":      map[string]any{"inputTokens": 10, "outputTokens": 5},
						},
					})
					continue
				}
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": p.SessionID,
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "重试后成功完成"},
						},
					},
				})
				write(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result": map[string]any{
						"stopReason": "end_turn",
						"usage":      map[string]any{"inputTokens": 30, "outputTokens": 20},
					},
				})

			case "transient-double-fail":
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": p.SessionID,
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "⚠ UNAVAILABLE (code 503): service overloaded"},
						},
					},
				})
				write(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result":  map[string]any{"stopReason": "end_turn"},
				})

			default:
				imgCount := 0
				promptText := ""
				for _, b := range p.Prompt {
					if b.Type == "text" {
						promptText = b.Text
					} else if b.Type == "image" && b.Data != "" {
						imgCount++
					}
				}
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": p.SessionID,
						"update": map[string]any{
							"sessionUpdate": "agent_thought_chunk",
							"content":       map[string]any{"type": "text", "text": "先看下附件和代码"},
						},
					},
				})
				reply := fmt.Sprintf("ok model=%s mode=%s imgs=%d hasFile=%v", lastModel, lastMode, imgCount, strings.Contains(promptText, "spec.txt"))
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": p.SessionID,
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": reply},
						},
					},
				})
				write(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result": map[string]any{
						"stopReason": "end_turn",
						"usage":      map[string]any{"inputTokens": 120, "outputTokens": 45},
					},
				})
			}
		}
	}
	os.Exit(0)
}

func withFakeACPProcess(t *testing.T, mode string, inspect func(bin string, args []string)) {
	t.Helper()
	origStart := startACPProcess
	origDelay := acpTransientRetryDelay
	acpTransientRetryDelay = 10 * time.Millisecond
	startACPProcess = func(ctx context.Context, bin string, args []string, cwd string, env []string, h acp.Handler) (*acp.Client, error) {
		if inspect != nil {
			inspect(bin, args)
		}
		testEnv := append([]string{}, env...)
		testEnv = append(testEnv, "AGU_TEST_EXECUTOR_ACP=1", "AGU_TEST_EXECUTOR_ACP_MODE="+mode)
		return acp.Start(ctx, os.Args[0], []string{"-test.run=TestHelperACPSubprocess"}, cwd, testEnv, h)
	}
	t.Cleanup(func() {
		startACPProcess = origStart
		acpTransientRetryDelay = origDelay
	})
}

func TestACPRunnerFreshSessionAndAttachments(t *testing.T) {
	tmp := t.TempDir()
	fakeBin := filepath.Join(tmp, "agy-fake.exe")
	if err := os.WriteFile(fakeBin, []byte("stub"), 0755); err != nil {
		t.Fatal(err)
	}
	docPath := filepath.Join(tmp, "spec.txt")
	if err := os.WriteFile(docPath, []byte("hello spec"), 0644); err != nil {
		t.Fatal(err)
	}

	var gotArgs []string
	withFakeACPProcess(t, "normal", func(_ string, args []string) {
		gotArgs = append([]string(nil), args...)
	})

	var mu sync.Mutex
	var gotSID string
	var gotText, gotThought strings.Builder

	res, err := RunTurn(context.Background(), TurnRequest{
		ProjectID:        "prj_1",
		ThreadID:         "thr_1",
		WorkDir:          tmp,
		Engine:           EngineAgy,
		Binary:           fakeBin,
		Model:            "gemini-4-neon-high",
		Mode:             "work",
		PermissionPolicy: "yolo",
		SystemPrompt:     "你是工作会话",
		PromptText:       "检查这个图和文档",
		Attachments: []AttachmentInput{
			{
				Name:       "shot.png",
				Mime:       "image/png",
				IsImage:    true,
				DataBase64: base64.StdEncoding.EncodeToString([]byte("fakepngbytes")),
			},
			{
				Name:      "spec.txt",
				Mime:      "text/plain",
				Size:      10,
				IsImage:   false,
				LocalPath: docPath,
			},
		},
	}, Callbacks{
		OnSessionID: func(sid string) {
			mu.Lock()
			gotSID = sid
			mu.Unlock()
		},
		OnTextDelta: func(d string) {
			mu.Lock()
			gotText.WriteString(d)
			mu.Unlock()
		},
		OnThoughtDelta: func(d string) {
			mu.Lock()
			gotThought.WriteString(d)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("RunTurn agy failed: %v", err)
	}
	if len(gotArgs) < 2 || gotArgs[0] != "acp" || gotArgs[1] != "--stdio" {
		t.Fatalf("expected agy acp --stdio args, got %v", gotArgs)
	}
	if gotSID != "ses_exec_sys" || res.CLISessionID != "ses_exec_sys" {
		t.Fatalf("expected session id ses_exec_sys, got cb=%q res=%q", gotSID, res.CLISessionID)
	}
	wantText := "ok model=gemini-4-neon-high mode=accept-edits imgs=1 hasFile=true"
	if res.FinalText != wantText || gotText.String() != wantText {
		t.Fatalf("got text=%q (cb=%q), want %q", res.FinalText, gotText.String(), wantText)
	}
	if gotThought.String() != "先看下附件和代码" {
		t.Fatalf("unexpected thought: %q", gotThought.String())
	}
	if res.UsageIn != 120 || res.UsageOut != 45 {
		t.Fatalf("unexpected usage: in=%d out=%d", res.UsageIn, res.UsageOut)
	}
}

func TestACPRunnerLoadSessionIgnoresReplay(t *testing.T) {
	tmp := t.TempDir()
	fakeBin := filepath.Join(tmp, "agy-fake.exe")
	if err := os.WriteFile(fakeBin, []byte("stub"), 0755); err != nil {
		t.Fatal(err)
	}
	withFakeACPProcess(t, "normal", nil)

	var streamed strings.Builder
	res, err := RunTurn(context.Background(), TurnRequest{
		WorkDir:      tmp,
		Engine:       EngineAgy,
		Binary:       fakeBin,
		CLISessionID: "ses_existing_99",
		Mode:         "readonly",
		PromptText:   "继续",
	}, Callbacks{
		OnTextDelta: func(d string) { streamed.WriteString(d) },
	})
	if err != nil {
		t.Fatalf("RunTurn load session failed: %v", err)
	}
	if strings.Contains(streamed.String(), "REPLAYED_OLD_HISTORY") || strings.Contains(res.FinalText, "REPLAYED_OLD_HISTORY") {
		t.Fatalf("loadSession replay leaked into current turn text: %q", streamed.String())
	}
	if res.CLISessionID != "ses_existing_99" {
		t.Fatalf("expected reused session id, got %q", res.CLISessionID)
	}
	if !strings.Contains(res.FinalText, "mode=plan") {
		t.Fatalf("expected readonly mode mapped to plan, got %q", res.FinalText)
	}
}

func TestACPRunnerTransientUpstreamAutoRetry(t *testing.T) {
	tmp := t.TempDir()
	fakeBin := filepath.Join(tmp, "agy-fake.exe")
	if err := os.WriteFile(fakeBin, []byte("stub"), 0755); err != nil {
		t.Fatal(err)
	}
	withFakeACPProcess(t, "transient-retry", nil)

	var resets int
	var thoughts strings.Builder
	res, err := RunTurn(context.Background(), TurnRequest{
		WorkDir:    tmp,
		Engine:     EngineAgy,
		Binary:     fakeBin,
		PromptText: "执行任务",
	}, Callbacks{
		OnTextReset:    func() { resets++ },
		OnThoughtDelta: func(d string) { thoughts.WriteString(d) },
	})
	if err != nil {
		t.Fatalf("expected auto-retry to succeed, got %v", err)
	}
	if resets != 1 {
		t.Fatalf("expected 1 OnTextReset, got %d", resets)
	}
	if !strings.Contains(thoughts.String(), "自动重试") {
		t.Fatalf("expected retry thought notice, got %q", thoughts.String())
	}
	if res.FinalText != "重试后成功完成" {
		t.Fatalf("expected retried text, got %q", res.FinalText)
	}
	if res.UsageIn != 40 || res.UsageOut != 25 {
		t.Fatalf("expected summed usage (40,25), got (%d,%d)", res.UsageIn, res.UsageOut)
	}
}

func TestACPRunnerTransientDoubleFail(t *testing.T) {
	tmp := t.TempDir()
	fakeBin := filepath.Join(tmp, "agy-fake.exe")
	if err := os.WriteFile(fakeBin, []byte("stub"), 0755); err != nil {
		t.Fatal(err)
	}
	withFakeACPProcess(t, "transient-double-fail", nil)

	_, err := RunTurn(context.Background(), TurnRequest{
		WorkDir:    tmp,
		Engine:     EngineAgy,
		Binary:     fakeBin,
		PromptText: "执行任务",
	}, Callbacks{})
	if err == nil || !strings.Contains(err.Error(), "连续瞬断") {
		t.Fatalf("expected double-transient failure error, got %v", err)
	}
}

func TestACPRunnerGracefulCancel(t *testing.T) {
	tmp := t.TempDir()
	fakeBin := filepath.Join(tmp, "agy-fake.exe")
	if err := os.WriteFile(fakeBin, []byte("stub"), 0755); err != nil {
		t.Fatal(err)
	}
	withFakeACPProcess(t, "cancel", nil)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(150 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	res, err := RunTurn(ctx, TurnRequest{
		WorkDir:    tmp,
		Engine:     EngineAgy,
		Binary:     fakeBin,
		PromptText: "长任务",
	}, Callbacks{})
	elapsed := time.Since(start)
	if err != context.Canceled {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if res.StopReason != "cancelled" {
		t.Fatalf("expected stopReason cancelled, got %q", res.StopReason)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("graceful cancel took too long: %v", elapsed)
	}
}
