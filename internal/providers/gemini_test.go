package providers

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBuildInteractionRequest(t *testing.T) {
	req := Request{
		Model:    "gemini-4-hydrogen",
		Thinking: "low",
		Messages: []Message{
			{Role: "system", Content: "You are a coordinator."},
			{
				Role: "user",
				Parts: []ContentPart{
					{Type: "text", Text: "Look at this screenshot"},
					{Type: "image_url", ImageURL: &ImageURL{URL: "data:image/png;base64,iVBORw0KGgo="}},
				},
			},
			{
				Role: "assistant",
				ToolCalls: []ToolCall{{
					ID: "call_1", Type: "function",
					Function: FunctionCall{Name: "dispatch", Arguments: `{"title":"Fix UI"}`},
				}},
			},
			{Role: "tool", ToolCallID: "call_1", ToolName: "dispatch", Content: "ok"},
		},
		Tools: []ToolSpec{{
			Type: "function",
			Function: FunctionSpec{
				Name:        "dispatch",
				Description: "Dispatch a task",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"title":{"type":"string"}}}`),
			},
		}},
	}

	body := buildInteractionRequest(req)
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal interaction request: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal json: %v", err)
	}
	if m["model"] != "gemini-4-hydrogen" {
		t.Fatalf("unexpected model: %v", m["model"])
	}
	if m["system_instruction"] != "You are a coordinator." {
		t.Fatalf("unexpected system_instruction: %v", m["system_instruction"])
	}
	if m["store"] != false {
		t.Fatalf("expected store=false, got %v", m["store"])
	}
	if m["stream"] != true {
		t.Fatalf("expected stream=true, got %v", m["stream"])
	}
}

func TestMockProviderDispatch(t *testing.T) {
	m := NewMock()
	res, err := m.Stream(context.Background(), Request{
		Messages: []Message{{Role: "user", Content: "重构设置面板的深色主题"}},
		Tools: []ToolSpec{{
			Type:     "function",
			Function: FunctionSpec{Name: "dispatch"},
		}},
	}, nil)
	if err != nil {
		t.Fatalf("mock stream: %v", err)
	}
	if len(res.ToolCalls) != 1 || res.ToolCalls[0].Function.Name != "dispatch" {
		t.Fatalf("expected dispatch call, got %+v", res.ToolCalls)
	}
}

func TestGeminiCLIOAuthEnvAndParsing(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "should-be-stripped")
	t.Setenv("GOOGLE_API_KEY", "also-stripped")

	oauthEnv := BuildCLIEnv("oauth", "secret-key")
	for _, kv := range oauthEnv {
		if kv == "GEMINI_API_KEY=should-be-stripped" || kv == "GEMINI_API_KEY=secret-key" || kv == "GOOGLE_API_KEY=also-stripped" {
			t.Fatalf("oauth env must strip API keys, found: %s", kv)
		}
	}

	raw := "warning line\n" +
		"{\"response\":\"```json\\n{\\\"tool\\\":\\\"dispatch\\\",\\\"arguments\\\":{\\\"title\\\":\\\"修登录页\\\",\\\"brief\\\":\\\"修复登录按钮\\\"}}\\n```\",\"stats\":{\"promptTokens\":100,\"responseTokens\":25}}"
	text, usage := parseCLIJSONOutput(raw)
	if usage.PromptTokens != 100 || usage.CompletionTokens != 25 {
		t.Fatalf("unexpected usage: %+v", usage)
	}
	tc, ok := parseCLIToolCall(text, "call_1")
	if !ok || tc.Function.Name != "dispatch" {
		t.Fatalf("expected dispatch tool call, got ok=%v tc=%+v text=%q", ok, tc, text)
	}
}

func TestParseAgyJSONOutput(t *testing.T) {
	raw := `{"conversation_id":"conv_1","status":"SUCCESS","response":"{\"tool\":\"dispatch\",\"arguments\":{\"title\":\"修首页\"}}","structured_output":{"tool":"dispatch","arguments":{"title":"修首页","brief":"优化首页布局"}},"usage":{"input_tokens":500,"output_tokens":32,"total_tokens":532}}`
	res, err := parseAgyJSONOutput(raw, true, func() string { return "call_agy_1" }, nil)
	if err != nil {
		t.Fatalf("parse agy json: %v", err)
	}
	if len(res.ToolCalls) != 1 || res.ToolCalls[0].Function.Name != "dispatch" {
		t.Fatalf("expected dispatch tool call, got %+v", res)
	}
	if res.Usage.PromptTokens != 500 || res.Usage.CompletionTokens != 32 || res.Usage.TotalTokens != 532 {
		t.Fatalf("unexpected usage: %+v", res.Usage)
	}
}

func TestBuildCLICoordinatorPromptWithImages(t *testing.T) {
	req := Request{
		Messages: []Message{
			{Role: "system", Content: "系统设定"},
			{
				Role:    "user",
				Content: "旧消息附图",
				Parts: []ContentPart{
					{Type: "text", Text: "旧消息附图"},
					{Type: "image_url", ImageURL: &ImageURL{URL: "data:image/png;base64,OLDIMG"}},
				},
			},
			{Role: "assistant", Content: "好的"},
			{
				Role:    "user",
				Content: "有玩家说有些灯太暗了，图片中的灯",
				Parts: []ContentPart{
					{Type: "text", Text: "有玩家说有些灯太暗了，图片中的灯"},
					{Type: "image_url", ImageURL: &ImageURL{URL: "data:image/png;base64,LAMPIMG1"}},
				},
			},
			{Role: "assistant", Content: "收到"},
			{
				Role:    "user",
				Content: "再看这张对比图",
				Parts: []ContentPart{
					{Type: "text", Text: "再看这张对比图"},
					{Type: "image_url", ImageURL: &ImageURL{URL: "data:image/jpeg;base64,LAMPIMG2"}},
				},
			},
		},
	}

	text, blocks := buildCLICoordinatorPrompt(req, true)
	if len(blocks) != 2 {
		t.Fatalf("expected 2 recent ACP image blocks, got %d: %+v", len(blocks), blocks)
	}
	if blocks[0].Type != "image" || blocks[0].MimeType != "image/png" || blocks[0].Data != "LAMPIMG1" {
		t.Fatalf("unexpected first image block: %+v", blocks[0])
	}
	if blocks[1].Type != "image" || blocks[1].MimeType != "image/jpeg" || blocks[1].Data != "LAMPIMG2" {
		t.Fatalf("unexpected second image block: %+v", blocks[1])
	}
	if !strings.Contains(text, "旧消息附图 [历史附图 1 张，未随本轮附带]") {
		t.Fatalf("expected older image to be marked as historical, got:\n%s", text)
	}
	if !strings.Contains(text, "有玩家说有些灯太暗了，图片中的灯 [已附带图片 #1]") {
		t.Fatalf("expected lamp message to annotate #1 even when Content is non-empty, got:\n%s", text)
	}
	if !strings.Contains(text, "再看这张对比图 [已附带图片 #2]") {
		t.Fatalf("expected latest message to annotate #2, got:\n%s", text)
	}

	// Text-only fallback must still tell the model an image was attached when Content is non-empty.
	textOnly, emptyBlocks := buildCLICoordinatorPrompt(req, false)
	if len(emptyBlocks) != 0 {
		t.Fatalf("expected 0 blocks in text-only mode, got %d", len(emptyBlocks))
	}
	if !strings.Contains(textOnly, "有玩家说有些灯太暗了，图片中的灯 [用户附带了 1 张图片") {
		t.Fatalf("expected text-only prompt to still indicate attached image, got:\n%s", textOnly)
	}
}

func TestAgyWarmPoolSlotConcurrency(t *testing.T) {
	var created int32
	a := &Agy{
		maxSlots: 2,
		notify:   make(chan struct{}),
		slotFactory: func(_ context.Context) (*agySlot, error) {
			atomic.AddInt32(&created, 1)
			return &agySlot{}, nil
		},
	}
	defer a.Close()

	// Acquire both slots concurrently.
	s1, err := a.acquireSlot(context.Background())
	if err != nil {
		t.Fatalf("acquire s1: %v", err)
	}
	s2, err := a.acquireSlot(context.Background())
	if err != nil {
		t.Fatalf("acquire s2: %v", err)
	}
	if atomic.LoadInt32(&created) != 2 {
		t.Fatalf("expected 2 created slots, got %d", atomic.LoadInt32(&created))
	}

	// Start 2 blocked waiters; releasing both slots rapidly must wake BOTH without lost wakeups.
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	got := make(chan *agySlot, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			s, err := a.acquireSlot(ctx)
			if err != nil {
				errs <- err
				return
			}
			got <- s
		}()
	}
	time.Sleep(25 * time.Millisecond)
	a.releaseSlot(s1, true)
	a.releaseSlot(s2, true)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("waiter failed: %v", err)
	}
	// Warm slots should have been reused rather than creating new ones.
	if atomic.LoadInt32(&created) != 2 {
		t.Fatalf("expected warm slot reuse (created=2), got %d", atomic.LoadInt32(&created))
	}
	close(got)
	for s := range got {
		a.releaseSlot(s, true)
	}

	// Close must immediately unblock any waiters with error.
	h1, _ := a.acquireSlot(context.Background())
	h2, _ := a.acquireSlot(context.Background())
	closeErr := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, err := a.acquireSlot(ctx)
		closeErr <- err
	}()
	time.Sleep(20 * time.Millisecond)
	_ = a.Close()
	if err := <-closeErr; err == nil {
		t.Fatalf("expected waiter to fail after Close()")
	}
	a.releaseSlot(h1, true)
	a.releaseSlot(h2, true)
}
