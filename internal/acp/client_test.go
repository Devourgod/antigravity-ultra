package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestHelperACPProcess acts as a fake ACP subprocess when invoked by TestClientRoundTrip.
func TestHelperACPProcess(t *testing.T) {
	if os.Getenv("AGU_TEST_ACP_HELPER") != "1" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	write := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintln(os.Stdout, string(b))
	}
	var waitingPerm bool
	var promptID json.RawMessage
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var msg rpcMessage
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}
		if waitingPerm && msg.Method == "" && normalizeID(msg.ID) == "99" {
			// Permission response received -> complete tool & prompt!
			write(map[string]any{
				"jsonrpc": "2.0", "method": "session/update",
				"params": map[string]any{
					"sessionId": "ses_fake_1",
					"update": map[string]any{
						"sessionUpdate": "tool_call_update",
						"toolCallId":    "tc_1",
						"status":        "completed",
						"rawOutput":     "ok",
					},
				},
			})
			write(map[string]any{
				"jsonrpc": "2.0", "method": "session/update",
				"params": map[string]any{
					"sessionId": "ses_fake_1",
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": "已完成全部改动。"},
					},
				},
			})
			write(map[string]any{
				"jsonrpc": "2.0", "id": promptID,
				"result": map[string]any{"stopReason": "end_turn"},
			})
			waitingPerm = false
			continue
		}
		switch msg.Method {
		case "initialize":
			write(map[string]any{
				"jsonrpc": "2.0", "id": msg.ID,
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
		case "session/new":
			var sp struct {
				Meta struct {
					Antigravity struct {
						SystemPrompt struct {
							Append string `json:"append"`
						} `json:"systemPrompt"`
					} `json:"antigravity"`
				} `json:"_meta"`
			}
			_ = json.Unmarshal(msg.Params, &sp)
			sid := "ses_fake_1"
			if sp.Meta.Antigravity.SystemPrompt.Append != "" {
				sid = "ses_fake_sys:" + sp.Meta.Antigravity.SystemPrompt.Append
			}
			write(map[string]any{
				"jsonrpc": "2.0", "id": msg.ID,
				"result": map[string]any{"sessionId": sid},
			})
		case "session/prompt":
			promptID = msg.ID
			write(map[string]any{
				"jsonrpc": "2.0", "method": "session/update",
				"params": map[string]any{
					"sessionId": "ses_fake_1",
					"update": map[string]any{
						"sessionUpdate": "plan",
						"entries": []map[string]any{
							{"content": "检查代码", "status": "completed"},
							{"content": "执行命令", "status": "in_progress"},
						},
					},
				},
			})
			write(map[string]any{
				"jsonrpc": "2.0", "method": "session/update",
				"params": map[string]any{
					"sessionId": "ses_fake_1",
					"update": map[string]any{
						"sessionUpdate": "tool_call",
						"toolCallId":    "tc_1",
						"title":         "运行 git push",
						"kind":          "execute",
						"status":        "in_progress",
						"rawInput":      map[string]any{"command": "git push"},
					},
				},
			})
			write(map[string]any{
				"jsonrpc": "2.0", "id": 99, "method": "session/request_permission",
				"params": map[string]any{
					"sessionId": "ses_fake_1",
					"toolCall": map[string]any{
						"toolCallId": "tc_1",
						"title":      "运行 git push",
						"kind":       "execute",
						"rawInput":   map[string]any{"command": "git push"},
					},
					"options": []map[string]any{
						{"optionId": "allow_once", "name": "允许一次", "kind": "allow_once"},
						{"optionId": "reject_once", "name": "拒绝", "kind": "reject_once"},
					},
				},
			})
			waitingPerm = true
		}
	}
	os.Exit(0)
}

func TestClientRoundTrip(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var mu sync.Mutex
	var gotText strings.Builder
	var tools []ToolUpdate
	var planCount int
	var permAsked bool

	env := append(os.Environ(), "AGU_TEST_ACP_HELPER=1")
	client, err := Start(ctx, os.Args[0], []string{"-test.run=TestHelperACPProcess"}, t.TempDir(), env, Handler{
		OnTextDelta: func(text string) {
			mu.Lock()
			gotText.WriteString(text)
			mu.Unlock()
		},
		OnToolUpdate: func(u ToolUpdate) {
			mu.Lock()
			tools = append(tools, u)
			mu.Unlock()
		},
		OnPlan: func(entries []PlanEntry) {
			mu.Lock()
			planCount = len(entries)
			mu.Unlock()
		},
		OnPermission: func(ctx context.Context, req PermissionRequest) PermissionResponse {
			mu.Lock()
			permAsked = true
			mu.Unlock()
			return PermissionResponse{OptionID: "allow_once"}
		},
	})
	if err != nil {
		t.Fatalf("start acp helper: %v", err)
	}
	defer client.Close()

	if err := client.Initialize(ctx); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	if !client.SupportsLoadSession() {
		t.Fatalf("expected loadSession capability")
	}
	if !client.SupportsSystemPromptAppend() {
		t.Fatalf("expected antigravity systemPrompt.append capability")
	}
	sidWithSys, err := client.NewSessionWithSystemPrompt(ctx, t.TempDir(), nil, "SYS_CTX_OK")
	if err != nil || sidWithSys != "ses_fake_sys:SYS_CTX_OK" {
		t.Fatalf("new session with system prompt: sid=%q err=%v", sidWithSys, err)
	}
	sid, err := client.NewSession(ctx, t.TempDir(), nil)
	if err != nil || sid != "ses_fake_1" {
		t.Fatalf("new session: sid=%q err=%v", sid, err)
	}
	res, err := client.Prompt(ctx, sid, []ContentBlock{{Type: "text", Text: "hello"}})
	if err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if res.StopReason != "end_turn" {
		t.Fatalf("unexpected stopReason: %s", res.StopReason)
	}
	if !permAsked || planCount != 2 || len(tools) < 2 || gotText.String() != "已完成全部改动。" {
		t.Fatalf("unexpected callbacks: perm=%v plan=%d tools=%d text=%q", permAsked, planCount, len(tools), gotText.String())
	}
}

func TestParseToolUpdateAgyPayloads(t *testing.T) {
	// 1. agy run_command with PascalCase CommandLine, toolSummary, and {"output":"Created At:..."}
	cmdRaw := json.RawMessage(`{
		"toolCallId": "call_1",
		"title": "Get-ChildItem -Force; Write-Host \"--- GIT CHECK ---\"; if (Test-Path .git) { git status -sb } else { Write-Host \"Not a git repo\" }",
		"kind": "execute",
		"status": "completed",
		"rawInput": {"CommandLine": "Get-ChildItem -Force", "WaitMsBeforeAsync": 5000, "toolSummary": "Inspect workspace files"},
		"rawOutput": {"output": "Created At: 2026-11-27T16:47:55+08:00\nCompleted At: 2026-11-27T16:47:56+08:00\nCommand exited with code 0.\n\nCommand output:\nREADME.md\nmain.go"}
	}`)
	u1 := parseToolUpdate(cmdRaw)
	if u1.Title != "Inspect workspace files" {
		t.Fatalf("expected toolSummary title, got %q", u1.Title)
	}
	if u1.InputSummary != "Get-ChildItem -Force" {
		t.Fatalf("expected clean CommandLine, got %q", u1.InputSummary)
	}
	if u1.OutputSummary != "README.md\nmain.go" {
		t.Fatalf("expected stripped command output, got %q", u1.OutputSummary)
	}

	// 2. agy read_file with Windows /C:/... URI-style location and Path rawInput
	readRaw := json.RawMessage(`{
		"toolCallId": "call_2",
		"title": "File /C:/workspace/test/方案一.md",
		"kind": "read",
		"status": "completed",
		"rawInput": {"Path": "C:\\workspace\\test\\方案一.md"},
		"locations": [{"path": "/C:/workspace/test/方案一.md"}]
	}`)
	u2 := parseToolUpdate(readRaw)
	if u2.Title != "File C:/workspace/test/方案一.md" {
		t.Fatalf("expected cleaned title, got %q", u2.Title)
	}
	if len(u2.Locations) != 1 || u2.Locations[0] != "C:/workspace/test/方案一.md" {
		t.Fatalf("expected cleaned Windows location, got %#v", u2.Locations)
	}
	if u2.InputSummary != "" {
		t.Fatalf("expected redundant read Path input to be omitted, got %q", u2.InputSummary)
	}
}
