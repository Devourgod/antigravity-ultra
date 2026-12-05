package providers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agu/internal/acp"
)

type ModelOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ResolveAgyBinary locates `agy` / `agy.exe` on PATH or the standard local install path.
func ResolveAgyBinary(configured string) (string, error) {
	candidates := []string{}
	if s := strings.TrimSpace(configured); s != "" {
		candidates = append(candidates, s)
	}
	candidates = append(candidates, "agy", "agy.exe")
	for _, c := range candidates {
		if p, err := exec.LookPath(c); err == nil {
			return p, nil
		}
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		p := filepath.Join(local, "agy", "bin", "agy.exe")
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	return "", fmt.Errorf("未找到 Antigravity CLI (agy)，请确认已安装反重力 CLI")
}

// ListAgyModels queries `agy models` to return the live models available on the user's account.
func ListAgyModels(ctx context.Context, binary string) ([]ModelOption, error) {
	bin, err := ResolveAgyBinary(binary)
	if err != nil {
		return nil, err
	}
	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(runCtx, bin, "models").Output()
	if err != nil {
		return nil, err
	}
	var models []ModelOption
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "Fetching") {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) == 2 {
			id := strings.TrimSpace(parts[0])
			name := strings.TrimSpace(parts[1])
			if id != "" {
				models = append(models, ModelOption{ID: id, Name: name})
			}
		}
	}
	return models, nil
}

// Agy invokes the local Antigravity CLI on the user's Antigravity subscription.
// It maintains a small concurrent pool of warm, isolated `agy acp --stdio`
// subprocesses so the coordinator and multiple session leads can stream in
// parallel with zero cold-start overhead (~15ms session/new) and never block
// each other; if a warm channel fails, it falls back once to `agy -p --output-format json`.
type agySlot struct {
	client  *acp.Client
	cancel  context.CancelFunc
	workDir string

	deltaMu sync.Mutex
	onText  func(string)
}

func (s *agySlot) close() {
	if s == nil {
		return
	}
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	if s.client != nil {
		_ = s.client.Close()
		s.client = nil
	}
	if s.workDir != "" {
		_ = os.RemoveAll(s.workDir)
		s.workDir = ""
	}
}

type Agy struct {
	binary       string
	defaultModel string
	seq          int64
	maxSlots     int
	slotFactory  func(context.Context) (*agySlot, error)

	poolMu sync.Mutex
	idle   []*agySlot
	inUse  int
	notify      chan struct{}
	closed      bool
	closeCtx    context.Context
	closeCancel context.CancelFunc
}

const defaultAgyPoolSize = 4

func NewAgy(binary, defaultModel string) *Agy {
	cctx, ccancel := context.WithCancel(context.Background())
	a := &Agy{
		binary:       strings.TrimSpace(binary),
		defaultModel: strings.TrimSpace(defaultModel),
		maxSlots:     defaultAgyPoolSize,
		notify:       make(chan struct{}),
		closeCtx:     cctx,
		closeCancel:  ccancel,
	}
	// Pre-warm Slot 0 asynchronously so the very first coordinator / session lead turn is fast.
	go a.warmup()
	return a
}

func (a *Agy) Name() string { return "agy" }

func (a *Agy) broadcastLocked() {
	if a.notify != nil {
		close(a.notify)
	}
	a.notify = make(chan struct{})
}

func (a *Agy) Close() error {
	if a.closeCancel != nil {
		a.closeCancel()
	}
	a.poolMu.Lock()
	a.closed = true
	toClose := a.idle
	a.idle = nil
	a.broadcastLocked()
	a.poolMu.Unlock()
	for _, s := range toClose {
		s.close()
	}
	return nil
}

func (a *Agy) nextID() string {
	return fmt.Sprintf("call_agy_%d", atomic.AddInt64(&a.seq, 1))
}

func (a *Agy) warmup() {
	baseCtx := a.closeCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(baseCtx, 35*time.Second)
	defer cancel()
	slot, err := a.acquireSlot(ctx)
	if err != nil {
		log.Printf("agy warm pool skipped: %v", err)
		return
	}
	// Create one initial session to warm up the language server backend so future NewSession calls take ~15ms.
	if _, err := slot.client.NewSession(ctx, slot.workDir, nil); err != nil {
		log.Printf("agy warm pool session: %v", err)
		a.releaseSlot(slot, false)
		return
	}
	a.releaseSlot(slot, true)
}

func (a *Agy) startSlot(ctx context.Context) (*agySlot, error) {
	bin, err := ResolveAgyBinary(a.binary)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "agu-agy-lead-*")
	if err != nil {
		return nil, err
	}
	slot := &agySlot{workDir: dir}
	procCtx, procCancel := context.WithCancel(context.Background())
	client, err := acp.Start(procCtx, bin, []string{"acp", "--stdio"}, dir, os.Environ(), acp.Handler{
		OnTextDelta: func(delta string) {
			slot.deltaMu.Lock()
			fn := slot.onText
			if fn != nil {
				fn(delta)
			}
			slot.deltaMu.Unlock()
		},
		OnPermission: func(_ context.Context, _ acp.PermissionRequest) acp.PermissionResponse {
			// Coordinator and Session Lead never execute local file/shell tools directly.
			return acp.PermissionResponse{Cancelled: true}
		},
	})
	if err != nil {
		procCancel()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	initCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := client.Initialize(initCtx); err != nil {
		procCancel()
		_ = client.Close()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	slot.client = client
	slot.cancel = procCancel
	return slot, nil
}

func (a *Agy) acquireSlot(ctx context.Context) (*agySlot, error) {
	for {
		a.poolMu.Lock()
		if a.closed {
			a.poolMu.Unlock()
			return nil, fmt.Errorf("agy provider closed")
		}
		if n := len(a.idle); n > 0 {
			slot := a.idle[n-1]
			a.idle = a.idle[:n-1]
			a.inUse++
			a.poolMu.Unlock()
			return slot, nil
		}
		if a.inUse < a.maxSlots {
			a.inUse++
			factory := a.slotFactory
			if factory == nil {
				factory = a.startSlot
			}
			a.poolMu.Unlock()
			slot, err := factory(ctx)
			if err != nil {
				a.poolMu.Lock()
				a.inUse--
				a.broadcastLocked()
				a.poolMu.Unlock()
				return nil, err
			}
			return slot, nil
		}
		if a.notify == nil {
			a.notify = make(chan struct{})
		}
		wait := a.notify
		a.poolMu.Unlock()

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-wait:
		}
	}
}

func (a *Agy) releaseSlot(slot *agySlot, healthy bool) {
	if slot == nil {
		return
	}
	slot.deltaMu.Lock()
	slot.onText = nil
	slot.deltaMu.Unlock()

	var drop *agySlot
	a.poolMu.Lock()
	if a.inUse > 0 {
		a.inUse--
	}
	if !healthy || a.closed || len(a.idle) >= a.maxSlots {
		drop = slot
	} else {
		a.idle = append(a.idle, slot)
	}
	a.broadcastLocked()
	a.poolMu.Unlock()
	if drop != nil {
		drop.close()
	}
}

func (a *Agy) isClosed() bool {
	a.poolMu.Lock()
	defer a.poolMu.Unlock()
	return a.closed
}

func (a *Agy) Stream(ctx context.Context, req Request, onDelta func(Delta)) (Result, error) {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = a.defaultModel
	}

	emitted := false
	wrappedDelta := onDelta
	if onDelta != nil {
		wrappedDelta = func(d Delta) {
			if d.Text != "" || d.Reasoning != "" {
				emitted = true
			}
			onDelta(d)
		}
	}

	if res, err := a.streamWarmACP(ctx, model, req, wrappedDelta); err == nil {
		return res, nil
	} else {
		// Do not spawn a fallback oneshot CLI if cancelled, shutting down, or partial text was already streamed.
		if ctx.Err() != nil || a.isClosed() || emitted {
			return Result{}, err
		}
		log.Printf("agy warm acp fallback to oneshot: %v", err)
	}
	return a.streamOneshot(ctx, model, req, onDelta)
}

func (a *Agy) streamWarmACP(ctx context.Context, model string, req Request, onDelta func(Delta)) (Result, error) {
	slot, err := a.acquireSlot(ctx)
	if err != nil {
		return Result{}, err
	}
	healthy := false
	defer func() {
		slot.deltaMu.Lock()
		slot.onText = nil
		slot.deltaMu.Unlock()
		a.releaseSlot(slot, healthy)
	}()

	sid, err := slot.client.NewSession(ctx, slot.workDir, nil)
	if err != nil {
		return Result{}, err
	}
	if model != "" {
		_ = slot.client.SetModel(ctx, sid, model)
	}
	_ = slot.client.SetMode(ctx, sid, "plan")

	expectTool := len(req.Tools) > 0
	var textBuf strings.Builder
	slot.deltaMu.Lock()
	slot.onText = func(delta string) {
		textBuf.WriteString(delta)
		if !expectTool && onDelta != nil && delta != "" {
			onDelta(Delta{Text: delta})
		}
	}
	slot.deltaMu.Unlock()

	promptText, imgBlocks := buildCLICoordinatorPrompt(req, true)
	blocks := make([]acp.ContentBlock, 0, 1+len(imgBlocks))
	blocks = append(blocks, acp.ContentBlock{
		Type: "text",
		Text: "（重要提示：不要调用任何本地文件或终端工具，直接按要求给出回复。）\n\n" + promptText,
	})
	blocks = append(blocks, imgBlocks...)
	res, err := slot.client.Prompt(ctx, sid, blocks)
	if err != nil {
		return Result{}, err
	}
	healthy = true

	// Detach callback under lock before reading textBuf so trailing chunks cannot race.
	slot.deltaMu.Lock()
	slot.onText = nil
	full := strings.TrimSpace(textBuf.String())
	slot.deltaMu.Unlock()

	u := Usage{
		PromptTokens:     res.PromptTokens,
		CompletionTokens: res.CompletionTokens,
		TotalTokens:      res.PromptTokens + res.CompletionTokens,
	}
	if expectTool {
		if tcs, ok := parseCLIToolCalls(full, a.nextID); ok {
			return Result{ToolCalls: tcs, Usage: u}, nil
		}
	}
	return Result{Text: full, Usage: u}, nil
}

func (a *Agy) streamOneshot(ctx context.Context, model string, req Request, onDelta func(Delta)) (Result, error) {
	bin, err := ResolveAgyBinary(a.binary)
	if err != nil {
		return Result{}, err
	}

	args := []string{
		"--disable-slash-commands",
		"--output-format", "json",
	}
	if model != "" {
		args = append(args, "--model", model)
	}

	var schemaFile string
	if len(req.Tools) > 0 {
		enumNames := make([]string, 0, len(req.Tools))
		for _, t := range req.Tools {
			enumNames = append(enumNames, t.Function.Name)
		}
		itemSchema := map[string]any{
			"type": "object",
			"properties": map[string]any{
				"tool":      map[string]any{"type": "string", "enum": enumNames},
				"arguments": map[string]any{"type": "object"},
			},
			"required": []string{"tool", "arguments"},
		}
		schemaObj := map[string]any{
			"type": "object",
			"properties": map[string]any{
				"tool":      map[string]any{"type": "string", "enum": enumNames},
				"arguments": map[string]any{"type": "object"},
				"calls":     map[string]any{"type": "array", "items": itemSchema},
			},
		}
		schemaBytes, _ := json.Marshal(schemaObj)
		f, err := os.CreateTemp("", "agu-agy-schema-*.json")
		if err == nil {
			_, _ = f.Write(schemaBytes)
			_ = f.Close()
			schemaFile = f.Name()
			defer os.Remove(schemaFile)
			args = append(args, "--json-schema", schemaFile)
		}
	}

	runCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	promptText := buildCLICoordinatorInput(req)
	workDir, dirErr := os.MkdirTemp("", "agu-agy-oneshot-*")
	if dirErr == nil {
		defer os.RemoveAll(workDir)
	}

	var cmd *exec.Cmd
	if len(promptText) > 24000 {
		// Pass large prompts via stdin to avoid Windows 32KB CreateProcess command-line limits.
		args = append(args, "-p", "请根据标准输入中的完整指令直接给出回复，不要调用任何本地工具。")
		cmd = exec.CommandContext(runCtx, bin, args...)
		cmd.Stdin = strings.NewReader(promptText)
	} else {
		args = append(args, "-p", promptText)
		cmd = exec.CommandContext(runCtx, bin, args...)
	}
	if workDir != "" {
		cmd.Dir = workDir
	}
	cmd.WaitDelay = 3 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg == "" {
			errMsg = strings.TrimSpace(stdout.String())
		}
		if len([]rune(errMsg)) > 360 {
			errMsg = string([]rune(errMsg)[:360]) + "…"
		}
		return Result{}, fmt.Errorf("调用 Antigravity CLI (agy) 失败: %w — %s", err, errMsg)
	}

	return parseAgyJSONOutput(stdout.String(), len(req.Tools) > 0, a.nextID, onDelta)
}

func parseAgyJSONOutput(raw string, expectTool bool, nextID func() string, onDelta func(Delta)) (Result, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Result{}, nil
	}
	start := strings.IndexByte(trimmed, '{')
	end := strings.LastIndexByte(trimmed, '}')
	if start >= 0 && end > start {
		var env struct {
			Status           string          `json:"status"`
			Response         string          `json:"response"`
			StructuredOutput json.RawMessage `json:"structured_output"`
			Usage            *struct {
				InputTokens  int `json:"input_tokens"`
				OutputTokens int `json:"output_tokens"`
				TotalTokens  int `json:"total_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal([]byte(trimmed[start:end+1]), &env) == nil && (env.Status != "" || env.Response != "" || len(env.StructuredOutput) > 0) {
			var u Usage
			if env.Usage != nil {
				u.PromptTokens = env.Usage.InputTokens
				u.CompletionTokens = env.Usage.OutputTokens
				u.TotalTokens = env.Usage.TotalTokens
				if u.TotalTokens == 0 {
					u.TotalTokens = u.PromptTokens + u.CompletionTokens
				}
			}
			if expectTool && len(env.StructuredOutput) > 0 && string(env.StructuredOutput) != "null" {
				if tcs, ok := parseCLIToolCalls(string(env.StructuredOutput), nextID); ok {
					return Result{ToolCalls: tcs, Usage: u}, nil
				}
			}
			if expectTool && env.Response != "" {
				if tcs, ok := parseCLIToolCalls(env.Response, nextID); ok {
					return Result{ToolCalls: tcs, Usage: u}, nil
				}
			}
			text := strings.TrimSpace(env.Response)
			if text == "" && len(env.StructuredOutput) > 0 && string(env.StructuredOutput) != "null" {
				text = string(env.StructuredOutput)
			}
			if onDelta != nil && text != "" {
				onDelta(Delta{Text: text})
			}
			return Result{Text: text, Usage: u}, nil
		}
	}
	if onDelta != nil {
		onDelta(Delta{Text: trimmed})
	}
	return Result{Text: trimmed}, nil
}
