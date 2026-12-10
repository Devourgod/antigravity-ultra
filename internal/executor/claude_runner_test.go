package executor

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agu/internal/acp"
)

// TestHelperClaudeSubprocess emulates the Claude Code CLI (`claude -p --output-format stream-json ...`)
// inside Go unit tests so every flag, stdin payload, temp MCP file, stream event, error path,
// and cancellation path is exercised against a real OS subprocess.
func TestHelperClaudeSubprocess(t *testing.T) {
	if os.Getenv("AGU_TEST_CLAUDE_HELPER") != "1" {
		return
	}
	mode := os.Getenv("AGU_TEST_CLAUDE_MODE")
	stdinBytes, _ := io.ReadAll(os.Stdin)

	var recordedArgs []string
	if raw := os.Getenv("AGU_TEST_CLAUDE_ARGS"); raw != "" {
		_ = json.Unmarshal([]byte(raw), &recordedArgs)
	}

	writeLine := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintln(os.Stdout, string(b))
	}

	switch mode {
	case "streaming-full":
		writeLine(map[string]any{
			"type":       "system",
			"subtype":    "init",
			"session_id": "cl_ses_100",
		})
		// Message 1: streamed thinking + text deltas, then assistant snapshot with duplicate text + tool_use + TodoWrite
		writeLine(map[string]any{
			"type": "stream_event",
			"event": map[string]any{
				"type":    "message_start",
				"message": map[string]any{"id": "msg_1"},
			},
		})
		writeLine(map[string]any{
			"type": "stream_event",
			"event": map[string]any{
				"type":  "content_block_delta",
				"delta": map[string]any{"type": "thinking_delta", "thinking": "先看主文件"},
			},
		})
		writeLine(map[string]any{
			"type": "stream_event",
			"event": map[string]any{
				"type":  "content_block_delta",
				"delta": map[string]any{"type": "text_delta", "text": "正在检查 "},
			},
		})
		writeLine(map[string]any{
			"type": "stream_event",
			"event": map[string]any{
				"type":  "content_block_delta",
				"delta": map[string]any{"type": "text_delta", "text": "main.go。"},
			},
		})
		writeLine(map[string]any{
			"type":  "stream_event",
			"event": map[string]any{"type": "message_stop"},
		})
		// Complete assistant message for msg_1 (text MUST NOT be duplicated!)
		writeLine(map[string]any{
			"type": "assistant",
			"message": map[string]any{
				"id": "msg_1",
				"content": []map[string]any{
					{"type": "thinking", "thinking": "先看主文件"},
					{"type": "text", "text": "正在检查 main.go。"},
					{
						"type": "tool_use",
						"id":   "toolu_todo",
						"name": "TodoWrite",
						"input": map[string]any{
							"todos": []map[string]any{
								{"content": "检查代码", "status": "completed", "priority": "high"},
								{"content": "运行测试", "status": "in_progress", "priority": "medium"},
							},
						},
					},
					{
						"type":  "tool_use",
						"id":    "toolu_read",
						"name":  "Read",
						"input": map[string]any{"file_path": "/repo/main.go"},
					},
					{
						"type":  "tool_use",
						"id":    "toolu_bash",
						"name":  "Bash",
						"input": map[string]any{"command": "go test ./...", "description": "运行单元测试"},
					},
				},
			},
		})
		// Tool results in user message (TodoWrite result suppressed; Read succeeds; Bash errors with array content)
		writeLine(map[string]any{
			"type": "user",
			"message": map[string]any{
				"role": "user",
				"content": []map[string]any{
					{"type": "tool_result", "tool_use_id": "toolu_todo", "content": "ok"},
					{"type": "tool_result", "tool_use_id": "toolu_read", "content": "package main"},
					{
						"type":        "tool_result",
						"tool_use_id": "toolu_bash",
						"is_error":    true,
						"content":     []map[string]any{{"type": "text", "text": "FAIL: exit status 1"}},
					},
				},
			},
		})
		// Message 2: streamed final answer
		writeLine(map[string]any{
			"type": "stream_event",
			"event": map[string]any{
				"type":    "message_start",
				"message": map[string]any{"id": "msg_2"},
			},
		})
		writeLine(map[string]any{
			"type": "stream_event",
			"event": map[string]any{
				"type":  "content_block_delta",
				"delta": map[string]any{"type": "text_delta", "text": "修复完成！"},
			},
		})
		writeLine(map[string]any{
			"type":  "stream_event",
			"event": map[string]any{"type": "message_stop"},
		})
		writeLine(map[string]any{
			"type": "assistant",
			"message": map[string]any{
				"id":      "msg_2",
				"content": []map[string]any{{"type": "text", "text": "修复完成！"}},
			},
		})
		writeLine(map[string]any{
			"type":       "result",
			"subtype":    "success",
			"is_error":   false,
			"session_id": "cl_ses_100",
			"result":     "修复完成！",
			"usage": map[string]any{
				"input_tokens":                200,
				"cache_read_input_tokens":     300,
				"cache_creation_input_tokens": 50,
				"output_tokens":               88,
			},
		})

	case "assistant-fallback":
		writeLine(map[string]any{"type": "system", "subtype": "init", "session_id": "cl_ses_fb"})
		writeLine(map[string]any{
			"type": "assistant",
			"message": map[string]any{
				"id":      "msg_fb",
				"content": []map[string]any{{"type": "text", "text": "仅 assistant 文本"}},
			},
		})
		writeLine(map[string]any{
			"type":       "result",
			"subtype":    "success",
			"is_error":   false,
			"session_id": "cl_ses_fb",
			"result":     "仅 assistant 文本",
			"usage":      map[string]any{"input_tokens": 10, "output_tokens": 4},
		})

	case "result-only":
		writeLine(map[string]any{
			"type":       "result",
			"subtype":    "success",
			"is_error":   false,
			"session_id": "cl_ses_res",
			"result":     "仅 result 文本",
			"usage":      map[string]any{"input_tokens": 12, "output_tokens": 6},
		})

	case "echo-stdin-and-mcp":
		// Verify --mcp-config file exists and is valid JSON while subprocess is alive!
		mcpSummary := ""
		for i := 0; i < len(recordedArgs)-1; i++ {
			if recordedArgs[i] == "--mcp-config" {
				raw, err := os.ReadFile(recordedArgs[i+1])
				if err != nil {
					fmt.Fprintf(os.Stderr, "failed reading mcp-config: %v\n", err)
					os.Exit(2)
				}
				mcpSummary = string(raw)
			}
		}
		out := map[string]any{
			"stdinLen":   len(stdinBytes),
			"stdinHead":  clipRunes(string(stdinBytes), 200),
			"stdinFull":  string(stdinBytes),
			"mcpConfig":  mcpSummary,
			"configDir":  os.Getenv("CLAUDE_CONFIG_DIR"),
			"claudecode": os.Getenv("CLAUDECODE"),
		}
		b, _ := json.Marshal(out)
		writeLine(map[string]any{
			"type":       "result",
			"subtype":    "success",
			"is_error":   false,
			"session_id": "cl_ses_echo",
			"result":     string(b),
		})

	case "error-result":
		fmt.Fprintln(os.Stderr, "stderr diagnostic line 1")
		writeLine(map[string]any{
			"type":       "result",
			"subtype":    "error_during_execution",
			"is_error":   true,
			"session_id": "cl_ses_err",
			"result":     "API quota exceeded",
		})
		os.Exit(1)

	case "exit-nonzero":
		fmt.Fprintln(os.Stderr, "fatal crash in claude")
		os.Exit(2)

	case "hang":
		writeLine(map[string]any{"type": "system", "subtype": "init", "session_id": "cl_ses_hang"})
		time.Sleep(30 * time.Second)
	}
	os.Exit(0)
}

func withFakeClaudeCommand(t *testing.T, mode string, inspect func(bin string, args []string)) {
	t.Helper()
	t.Setenv("AGU_TEST_CLAUDE_HELPER", "1")
	t.Setenv("AGU_TEST_CLAUDE_MODE", mode)
	orig := makeClaudeCommand
	makeClaudeCommand = func(bin string, args []string) *exec.Cmd {
		if inspect != nil {
			inspect(bin, append([]string(nil), args...))
		}
		argsJSON, _ := json.Marshal(args)
		_ = os.Setenv("AGU_TEST_CLAUDE_ARGS", string(argsJSON))
		return exec.Command(os.Args[0], "-test.run=TestHelperClaudeSubprocess")
	}
	t.Cleanup(func() {
		makeClaudeCommand = orig
		_ = os.Unsetenv("AGU_TEST_CLAUDE_ARGS")
	})
}

func makeFakeClaudeBin(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "fake-claude.exe")
	if err := os.WriteFile(p, []byte("stub"), 0755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestClaudeRunnerStreamingNoDuplicateText(t *testing.T) {
	fakeBin := makeFakeClaudeBin(t)
	var capturedArgs []string
	withFakeClaudeCommand(t, "streaming-full", func(_ string, args []string) {
		capturedArgs = args
	})

	var mu sync.Mutex
	var gotSID string
	var textChunks []string
	var thoughts []string
	var tools []acp.ToolUpdate
	var plans [][]acp.PlanEntry

	res, err := RunTurn(context.Background(), TurnRequest{
		WorkDir:          t.TempDir(),
		Engine:           "claude-code", // alias should normalize to EngineClaude
		Binary:           fakeBin,
		Model:            "claude-sonnet-4-6",
		Mode:             "work",
		PermissionPolicy: "smart",
		SystemPrompt:     "你是项目工作会话",
		PromptText:       "请修复测试",
	}, Callbacks{
		OnSessionID: func(sid string) {
			mu.Lock()
			gotSID = sid
			mu.Unlock()
		},
		OnTextDelta: func(d string) {
			mu.Lock()
			textChunks = append(textChunks, d)
			mu.Unlock()
		},
		OnThoughtDelta: func(d string) {
			mu.Lock()
			thoughts = append(thoughts, d)
			mu.Unlock()
		},
		OnToolUpdate: func(u acp.ToolUpdate) {
			mu.Lock()
			tools = append(tools, u)
			mu.Unlock()
		},
		OnPlan: func(entries []acp.PlanEntry) {
			mu.Lock()
			plans = append(plans, entries)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("RunTurn claude failed: %v", err)
	}

	// Verify CLI flags
	joined := strings.Join(capturedArgs, " ")
	for _, want := range []string{
		"-p",
		"--output-format stream-json",
		"--verbose",
		"--include-partial-messages",
		"--model claude-sonnet-4-6",
		"--append-system-prompt 你是项目工作会话",
		"--permission-mode acceptEdits",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing expected arg %q in %v", want, capturedArgs)
		}
	}
	if strings.Contains(joined, "请修复测试") {
		t.Errorf("prompt text must NEVER be passed in argv, got %v", capturedArgs)
	}

	// Verify session_id, zero text duplication, thought, tools, plan, usage
	if gotSID != "cl_ses_100" || res.CLISessionID != "cl_ses_100" {
		t.Fatalf("session_id mismatch: cb=%q res=%q", gotSID, res.CLISessionID)
	}
	gotStreamed := strings.Join(textChunks, "")
	if gotStreamed != "正在检查 main.go。修复完成！" {
		t.Fatalf("unexpected streamed text (possible duplicate?): %q chunks=%v", gotStreamed, textChunks)
	}
	if res.FinalText != "修复完成！" {
		t.Fatalf("unexpected finalText: %q", res.FinalText)
	}
	if strings.Join(thoughts, "") != "先看主文件" {
		t.Fatalf("unexpected thoughts: %v", thoughts)
	}
	if len(plans) != 1 || len(plans[0]) != 2 || plans[0][0].Status != "completed" || plans[0][1].Status != "in_progress" {
		t.Fatalf("unexpected plans: %+v", plans)
	}
	// Expect 4 tool updates: Read(running), Bash(running), Read(done), Bash(error) — TodoWrite suppressed!
	if len(tools) != 4 {
		t.Fatalf("expected 4 tool updates (TodoWrite suppressed), got %d: %+v", len(tools), tools)
	}
	if tools[0].Kind != "read" || tools[0].Status != "running" || len(tools[0].Locations) != 1 {
		t.Fatalf("unexpected read running update: %+v", tools[0])
	}
	if tools[1].Kind != "command" || tools[1].Title != "运行单元测试" || tools[1].Status != "running" {
		t.Fatalf("unexpected bash running update: %+v", tools[1])
	}
	if tools[2].ToolCallID != "toolu_read" || tools[2].Status != "done" || tools[2].OutputSummary != "package main" {
		t.Fatalf("unexpected read done update: %+v", tools[2])
	}
	if tools[3].ToolCallID != "toolu_bash" || tools[3].Status != "error" || !strings.Contains(tools[3].OutputSummary, "FAIL") {
		t.Fatalf("unexpected bash error update: %+v", tools[3])
	}
	if res.UsageIn != 550 || res.UsageOut != 88 {
		t.Fatalf("unexpected usage: in=%d out=%d (want 550, 88)", res.UsageIn, res.UsageOut)
	}
}

func TestClaudeRunnerFallbackTextPaths(t *testing.T) {
	fakeBin := makeFakeClaudeBin(t)

	// 1. Assistant fallback when no partial stream_events arrive
	withFakeClaudeCommand(t, "assistant-fallback", nil)
	var chunks []string
	res, err := RunTurn(context.Background(), TurnRequest{
		WorkDir:    t.TempDir(),
		Engine:     EngineClaude,
		Binary:     fakeBin,
		PromptText: "hi",
	}, Callbacks{
		OnTextDelta: func(d string) { chunks = append(chunks, d) },
	})
	if err != nil {
		t.Fatalf("assistant-fallback failed: %v", err)
	}
	if len(chunks) != 1 || chunks[0] != "仅 assistant 文本" || res.FinalText != "仅 assistant 文本" {
		t.Fatalf("unexpected assistant fallback: chunks=%v final=%q", chunks, res.FinalText)
	}

	// 2. Result-only fallback
	withFakeClaudeCommand(t, "result-only", nil)
	chunks = nil
	res, err = RunTurn(context.Background(), TurnRequest{
		WorkDir:    t.TempDir(),
		Engine:     EngineClaude,
		Binary:     fakeBin,
		PromptText: "hi",
	}, Callbacks{
		OnTextDelta: func(d string) { chunks = append(chunks, d) },
	})
	if err != nil {
		t.Fatalf("result-only failed: %v", err)
	}
	if len(chunks) != 1 || chunks[0] != "仅 result 文本" || res.FinalText != "仅 result 文本" {
		t.Fatalf("unexpected result-only fallback: chunks=%v final=%q", chunks, res.FinalText)
	}
}

func TestClaudeRunnerResumeAndPermissionModes(t *testing.T) {
	fakeBin := makeFakeClaudeBin(t)

	cases := []struct {
		name     string
		mode     string
		policy   string
		resumeID string
		wantPerm string
	}{
		{"readonly", "readonly", "yolo", "", "plan"},
		{"verify", "verify", "smart", "", "plan"},
		{"work-yolo", "work", "yolo", "ses_resume_1", "bypassPermissions"},
		{"work-smart", "work", "smart", "", "acceptEdits"},
		{"work-auto", "work", "auto", "", "acceptEdits"},
		{"work-ask", "work", "ask", "", "default"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var capturedArgs []string
			withFakeClaudeCommand(t, "result-only", func(_ string, args []string) {
				capturedArgs = args
			})
			_, err := RunTurn(context.Background(), TurnRequest{
				WorkDir:          t.TempDir(),
				Engine:           EngineClaude,
				Binary:           fakeBin,
				Mode:             tc.mode,
				PermissionPolicy: tc.policy,
				CLISessionID:     tc.resumeID,
				SystemPrompt:     "fresh sys prompt",
				PromptText:       "do it",
			}, Callbacks{})
			if err != nil {
				t.Fatalf("RunTurn failed: %v", err)
			}
			joined := strings.Join(capturedArgs, " ")
			if !strings.Contains(joined, "--permission-mode "+tc.wantPerm) {
				t.Errorf("expected --permission-mode %s, got %v", tc.wantPerm, capturedArgs)
			}
			if tc.resumeID != "" {
				if !strings.Contains(joined, "--resume "+tc.resumeID) {
					t.Errorf("expected --resume %s, got %v", tc.resumeID, capturedArgs)
				}
				if strings.Contains(joined, "--append-system-prompt") {
					t.Errorf("resumed session must not pass --append-system-prompt, got %v", capturedArgs)
				}
			} else {
				if !strings.Contains(joined, "--append-system-prompt fresh sys prompt") {
					t.Errorf("fresh session should pass --append-system-prompt, got %v", capturedArgs)
				}
			}
		})
	}
}

func TestClaudeRunnerMCPConfigLifecycleAndEnv(t *testing.T) {
	fakeBin := makeFakeClaudeBin(t)
	t.Setenv("CLAUDECODE", "1")

	var capturedArgs []string
	var mcpPath string
	withFakeClaudeCommand(t, "echo-stdin-and-mcp", func(_ string, args []string) {
		capturedArgs = args
		for i := 0; i < len(args)-1; i++ {
			if args[i] == "--mcp-config" {
				mcpPath = args[i+1]
			}
		}
	})

	customCfgDir := filepath.Join(t.TempDir(), "claude-profile")
	res, err := RunTurn(context.Background(), TurnRequest{
		ProjectID:       "prj_9",
		ThreadID:        "thr_9",
		WorkDir:         t.TempDir(),
		Engine:          EngineClaude,
		Binary:          fakeBin,
		ClaudeConfigDir: customCfgDir,
		MCPCommand:      "/opt/agu",
		MCPServerURL:    "http://10.0.0.2:17890",
		MCPToken:        "node_tok_abc",
		MCPTokenHeader:  "X-AGU-Node-Token",
		MCPRole:         "standard",
		PromptText:      "测试 MCP 配置",
	}, Callbacks{})
	if err != nil {
		t.Fatalf("RunTurn failed: %v", err)
	}

	if mcpPath == "" {
		t.Fatalf("expected --mcp-config argument, got %v", capturedArgs)
	}
	for _, a := range capturedArgs {
		if a == "--strict-mcp-config" {
			t.Fatalf("must NOT pass --strict-mcp-config, got %v", capturedArgs)
		}
	}
	// Temp MCP config MUST be cleaned up after RunTurn returns!
	if _, err := os.Stat(mcpPath); !os.IsNotExist(err) {
		t.Fatalf("expected temp MCP config %q to be deleted, stat err=%v", mcpPath, err)
	}

	var echoed struct {
		MCPConfig  string `json:"mcpConfig"`
		ConfigDir  string `json:"configDir"`
		ClaudeCode string `json:"claudecode"`
	}
	if err := json.Unmarshal([]byte(res.FinalText), &echoed); err != nil {
		t.Fatalf("unmarshal echo result: %v (raw=%q)", err, res.FinalText)
	}
	if echoed.ConfigDir != customCfgDir {
		t.Fatalf("CLAUDE_CONFIG_DIR = %q, want %q", echoed.ConfigDir, customCfgDir)
	}
	if echoed.ClaudeCode != "" {
		t.Fatalf("CLAUDECODE should be stripped, got %q", echoed.ClaudeCode)
	}
	var mcpFile struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(echoed.MCPConfig), &mcpFile); err != nil {
		t.Fatalf("parse mcp config JSON: %v (raw=%q)", err, echoed.MCPConfig)
	}
	aguMCP, ok := mcpFile.MCPServers["agu"]
	if !ok {
		t.Fatalf("missing mcpServers.agu in %+v", mcpFile)
	}
	if aguMCP.Command != "/opt/agu" || aguMCP.Env["AGU_MCP_TOKEN"] != "node_tok_abc" || aguMCP.Env["AGU_MCP_HEADER"] != "X-AGU-Node-Token" {
		t.Fatalf("unexpected mcpServers.agu: %+v", aguMCP)
	}
}

func TestClaudeRunnerLargePromptAndImageStreamJSON(t *testing.T) {
	fakeBin := makeFakeClaudeBin(t)
	t.Setenv("AGU_TEST_CLAUDE_HELPER", "1")
	t.Setenv("AGU_TEST_CLAUDE_MODE", "echo-stdin-and-mcp")

	// 1. Large 50KB prompt over plain stdin (never in argv)
	var capturedArgs []string
	orig := makeClaudeCommand
	makeClaudeCommand = func(bin string, args []string) *exec.Cmd {
		capturedArgs = append([]string(nil), args...)
		return exec.Command(os.Args[0], "-test.run=TestHelperClaudeSubprocess")
	}
	t.Cleanup(func() { makeClaudeCommand = orig })

	hugePrompt := strings.Repeat("A", 50*1024)
	res, err := RunTurn(context.Background(), TurnRequest{
		WorkDir:    t.TempDir(),
		Engine:     EngineClaude,
		Binary:     fakeBin,
		PromptText: hugePrompt,
	}, Callbacks{})
	if err != nil {
		t.Fatalf("huge prompt RunTurn failed: %v", err)
	}
	for _, a := range capturedArgs {
		if len(a) > 1000 {
			t.Fatalf("unexpected oversized argv element (%d bytes)", len(a))
		}
	}
	var echoed struct {
		StdinLen  int    `json:"stdinLen"`
		StdinFull string `json:"stdinFull"`
	}
	if err := json.Unmarshal([]byte(res.FinalText), &echoed); err != nil {
		t.Fatalf("unmarshal echo: %v", err)
	}
	if echoed.StdinLen != len(hugePrompt) {
		t.Fatalf("stdin len = %d, want %d", echoed.StdinLen, len(hugePrompt))
	}

	// 2. Image attachment switches to --input-format stream-json NDJSON user message
	b64 := base64.StdEncoding.EncodeToString([]byte("png-image-bytes"))
	res2, err := RunTurn(context.Background(), TurnRequest{
		WorkDir:    t.TempDir(),
		Engine:     EngineClaude,
		Binary:     fakeBin,
		PromptText: "请看这张截图",
		Attachments: []AttachmentInput{
			{
				Name:       "ui.png",
				Mime:       "IMAGE/PNG",
				IsImage:    true,
				DataBase64: b64,
			},
		},
	}, Callbacks{})
	if err != nil {
		t.Fatalf("image stream-json RunTurn failed: %v", err)
	}
	joined := strings.Join(capturedArgs, " ")
	if !strings.Contains(joined, "--input-format stream-json") {
		t.Fatalf("expected --input-format stream-json for image attachments, got %v", capturedArgs)
	}
	var echoed2 struct {
		StdinFull string `json:"stdinFull"`
	}
	if err := json.Unmarshal([]byte(res2.FinalText), &echoed2); err != nil {
		t.Fatalf("unmarshal echo2: %v", err)
	}
	var ndjsonMsg struct {
		Type    string `json:"type"`
		Message struct {
			Role    string `json:"role"`
			Content []struct {
				Type   string `json:"type"`
				Text   string `json:"text"`
				Source *struct {
					Type      string `json:"type"`
					MediaType string `json:"media_type"`
					Data      string `json:"data"`
				} `json:"source"`
			} `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(echoed2.StdinFull)), &ndjsonMsg); err != nil {
		t.Fatalf("stdin is not valid stream-json NDJSON: %v (raw=%q)", err, echoed2.StdinFull)
	}
	if ndjsonMsg.Type != "user" || ndjsonMsg.Message.Role != "user" || len(ndjsonMsg.Message.Content) != 2 {
		t.Fatalf("unexpected NDJSON user message: %+v", ndjsonMsg)
	}
	imgBlk := ndjsonMsg.Message.Content[1]
	if imgBlk.Type != "image" || imgBlk.Source == nil || imgBlk.Source.Type != "base64" || imgBlk.Source.MediaType != "image/png" || imgBlk.Source.Data != b64 {
		t.Fatalf("unexpected image content block: %+v", imgBlk)
	}
}

func TestClaudeRunnerErrorAndCancellation(t *testing.T) {
	fakeBin := makeFakeClaudeBin(t)

	// 1. Structured is_error result + stderr callback
	withFakeClaudeCommand(t, "error-result", nil)
	var stderrLines []string
	_, err := RunTurn(context.Background(), TurnRequest{
		WorkDir:    t.TempDir(),
		Engine:     EngineClaude,
		Binary:     fakeBin,
		PromptText: "fail",
	}, Callbacks{
		OnStderr: func(line string) { stderrLines = append(stderrLines, line) },
	})
	if err == nil || !strings.Contains(err.Error(), "API quota exceeded") {
		t.Fatalf("expected structured error message, got %v", err)
	}
	if len(stderrLines) != 1 || stderrLines[0] != "stderr diagnostic line 1" {
		t.Fatalf("expected stderr callback, got %v", stderrLines)
	}

	// 2. Non-zero exit without result envelope
	withFakeClaudeCommand(t, "exit-nonzero", nil)
	_, err = RunTurn(context.Background(), TurnRequest{
		WorkDir:    t.TempDir(),
		Engine:     EngineClaude,
		Binary:     fakeBin,
		PromptText: "crash",
	}, Callbacks{})
	if err == nil || !strings.Contains(err.Error(), "fatal crash in claude") {
		t.Fatalf("expected stderr tail in exit error, got %v", err)
	}

	// 3. Context cancellation kills hanging subprocess cleanly
	withFakeClaudeCommand(t, "hang", nil)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(150 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	res, err := RunTurn(ctx, TurnRequest{
		WorkDir:    t.TempDir(),
		Engine:     EngineClaude,
		Binary:     fakeBin,
		PromptText: "sleep",
	}, Callbacks{})
	elapsed := time.Since(start)
	if err != context.Canceled {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if res.StopReason != "cancelled" {
		t.Fatalf("expected cancelled stopReason, got %q", res.StopReason)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("cancellation took too long: %v", elapsed)
	}
}

func TestClaudeRunnerEffortFlag(t *testing.T) {
	fakeBin := makeFakeClaudeBin(t)

	// 1. Model with effort suffix emits both --model and --effort
	var gotArgs []string
	withFakeClaudeCommand(t, "echo-args", func(_ string, args []string) { gotArgs = append([]string(nil), args...) })
	if _, err := RunTurn(context.Background(), TurnRequest{
		WorkDir:    t.TempDir(),
		Engine:     EngineClaude,
		Binary:     fakeBin,
		Model:      "opus:xhigh",
		PromptText: "check effort",
	}, Callbacks{}); err != nil {
		t.Fatalf("RunTurn(opus:xhigh) failed: %v", err)
	}
	joined := strings.Join(gotArgs, " ")
	if !strings.Contains(joined, "--model opus") || !strings.Contains(joined, "--effort xhigh") {
		t.Fatalf("expected --model opus and --effort xhigh in args, got %v", gotArgs)
	}

	// 2. Plain model ID without effort suffix omits --effort
	gotArgs = nil
	withFakeClaudeCommand(t, "echo-args", func(_ string, args []string) { gotArgs = append([]string(nil), args...) })
	if _, err := RunTurn(context.Background(), TurnRequest{
		WorkDir:    t.TempDir(),
		Engine:     EngineClaude,
		Binary:     fakeBin,
		Model:      "claude-opus-4-6",
		PromptText: "check plain model",
	}, Callbacks{}); err != nil {
		t.Fatalf("RunTurn(claude-opus-4-6) failed: %v", err)
	}
	joined = strings.Join(gotArgs, " ")
	if !strings.Contains(joined, "--model claude-opus-4-6") || strings.Contains(joined, "--effort") {
		t.Fatalf("expected --model claude-opus-4-6 without --effort, got %v", gotArgs)
	}

	// 3. Cross-engine model placeholder is stripped and never emits --effort
	gotArgs = nil
	withFakeClaudeCommand(t, "echo-args", func(_ string, args []string) { gotArgs = append([]string(nil), args...) })
	if _, err := RunTurn(context.Background(), TurnRequest{
		WorkDir:    t.TempDir(),
		Engine:     EngineClaude,
		Binary:     fakeBin,
		Model:      "gemini-4-neon-high",
		PromptText: "check cross-engine model",
	}, Callbacks{}); err != nil {
		t.Fatalf("RunTurn(gemini-4-neon-high) failed: %v", err)
	}
	joined = strings.Join(gotArgs, " ")
	if strings.Contains(joined, "--model") || strings.Contains(joined, "--effort") {
		t.Fatalf("expected no --model or --effort for non-claude placeholder, got %v", gotArgs)
	}
}
