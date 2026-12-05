package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
)

// Mock provides a deterministic offline Gemini-compatible coordinator and
// memory curator so the full AGU v2 workbench can run and be tested with zero spend.
type Mock struct {
	seq int64
}

func NewMock() *Mock { return &Mock{} }

func (m *Mock) Name() string { return "mock" }

func (m *Mock) nextID() string {
	return fmt.Sprintf("call_mock_%d", atomic.AddInt64(&m.seq, 1))
}

func lastUser(messages []Message) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			if strings.TrimSpace(messages[i].Content) != "" {
				return messages[i].Content
			}
			for _, p := range messages[i].Parts {
				if p.Type == "text" && strings.TrimSpace(p.Text) != "" {
					return p.Text
				}
			}
		}
	}
	return ""
}

func hasTool(tools []ToolSpec, name string) bool {
	for _, t := range tools {
		if t.Function.Name == name {
			return true
		}
	}
	return false
}

func (m *Mock) Stream(ctx context.Context, req Request, onDelta func(Delta)) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	user := strings.TrimSpace(lastUser(req.Messages))

	emitText := func(text string) (Result, error) {
		if onDelta != nil {
			onDelta(Delta{Text: text})
		}
		return Result{
			Text:  text,
			Usage: Usage{PromptTokens: 120, CompletionTokens: len([]rune(text)), TotalTokens: 120 + len([]rune(text))},
		}, nil
	}

	// Memory curator call (no tools)
	if len(req.Tools) == 0 {
		return emitText("[]")
	}

	// Coordinator tools
	if hasTool(req.Tools, "dispatch") {
		lower := strings.ToLower(user)
		// Simple meta / status questions answered directly
		if strings.Contains(user, "你好") || strings.Contains(user, "状态") || strings.Contains(lower, "hello") || strings.Contains(user, "多少") {
			args, _ := json.Marshal(map[string]string{
				"text": "当前工作台运行正常（本地 Mock 演示模式）。直接发具体需求，我会立刻开启工作会话并实时展示执行过程。",
			})
			return Result{
				ToolCalls: []ToolCall{{
					ID: m.nextID(), Type: "function",
					Function: FunctionCall{Name: "answer", Arguments: string(args)},
				}},
				Usage: Usage{PromptTokens: 110, CompletionTokens: 32, TotalTokens: 142},
			}, nil
		}

		// Dispatch a work session
		title := user
		if runes := []rune(title); len(runes) > 26 {
			title = string(runes[:26]) + "…"
		}
		if title == "" {
			title = "新工作会话"
		}
		mode := "work"
		if strings.Contains(user, "验收") || strings.Contains(lower, "verify") {
			mode = "verify"
		} else if strings.Contains(user, "只读") || strings.Contains(user, "调研") || strings.Contains(user, "分析") {
			mode = "readonly"
		}
		args, _ := json.Marshal(map[string]any{
			"title": title,
			"brief": user,
			"mode":  mode,
		})
		return Result{
			ToolCalls: []ToolCall{{
				ID: m.nextID(), Type: "function",
				Function: FunctionCall{Name: "dispatch", Arguments: string(args)},
			}},
			Usage: Usage{PromptTokens: 150, CompletionTokens: 35, TotalTokens: 185},
		}, nil
	}

	return emitText("已收到。")
}
