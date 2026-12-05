package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/genai"
	gi "google.golang.org/genai/interactions/models/interactions"
	"google.golang.org/genai/interactions/models/operations"
)

// Gemini calls Google's Gemini API via the official google.golang.org/genai
// Interactions API. Local SQLite remains the authority (store=false).
type Gemini struct {
	apiKey string
	client *genai.Client
}

func NewGemini(ctx context.Context, apiKey string) (*Gemini, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, errors.New("未配置 GEMINI_API_KEY")
	}
	client, err := genai.NewClient(ctx, &genai.ClientConfig{
		APIKey:  strings.TrimSpace(apiKey),
		Backend: genai.BackendGeminiAPI,
	})
	if err != nil {
		return nil, fmt.Errorf("初始化 Gemini SDK 失败: %w", err)
	}
	return &Gemini{apiKey: strings.TrimSpace(apiKey), client: client}, nil
}

func (g *Gemini) Name() string { return "gemini" }

func (g *Gemini) Stream(ctx context.Context, req Request, onDelta func(Delta)) (Result, error) {
	body := buildInteractionRequest(req)
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return Result{}, ctx.Err()
			case <-time.After(time.Duration(attempt*attempt) * 2 * time.Second):
			}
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
		res, err := g.streamOnce(ctx, body, wrappedDelta)
		if err == nil {
			return res, nil
		}
		lastErr = err
		if emitted || !isRetryableGeminiErr(err) {
			return Result{}, err
		}
	}
	return Result{}, lastErr
}

func (g *Gemini) streamOnce(ctx context.Context, body operations.CreateInteractionRequestBody, onDelta func(Delta)) (Result, error) {
	res, err := g.client.Interactions.Create(ctx, operations.CreateInteractionRequest{Body: body})
	if err != nil {
		return Result{}, err
	}
	if res.InteractionSSEStreamEvent == nil {
		if res.Interaction != nil {
			return interactionToResult(res.Interaction), nil
		}
		return Result{}, errors.New("Gemini Interactions API 未返回流")
	}
	stream := res.InteractionSSEStreamEvent
	defer stream.Close()

	var textBuf, reasonBuf strings.Builder
	type partialCall struct {
		id        string
		name      string
		argsMap   map[string]any
		argsDelta strings.Builder
	}
	callsByIdx := map[int]*partialCall{}
	callOrder := []int{}
	var finalSteps []gi.Step
	var usage Usage
	finishReason := ""

	for stream.Next() {
		ev := stream.Value()
		if ev == nil {
			continue
		}
		if errEv := ev.GetDataError(); errEv != nil {
			raw, _ := json.Marshal(errEv)
			return Result{}, fmt.Errorf("Gemini 流式错误: %s", string(raw))
		}
		if start := ev.GetDataStepStart(); start != nil {
			if fc := start.GetStepFunctionCall(); fc != nil {
				idx := start.GetIndex()
				pc := &partialCall{id: fc.GetID(), name: fc.GetName(), argsMap: fc.GetArguments()}
				callsByIdx[idx] = pc
				callOrder = append(callOrder, idx)
			}
		}
		if sd := ev.GetDataStepDelta(); sd != nil {
			if td := sd.GetDeltaText(); td != nil && td.GetText() != "" {
				chunk := td.GetText()
				textBuf.WriteString(chunk)
				if onDelta != nil {
					onDelta(Delta{Text: chunk})
				}
			}
			if th := sd.GetDeltaThoughtSummary(); th != nil {
				if ct := th.GetContentText(); ct != nil && ct.GetText() != "" {
					chunk := ct.GetText()
					reasonBuf.WriteString(chunk)
					if onDelta != nil {
						onDelta(Delta{Reasoning: chunk})
					}
				}
			}
			if ad := sd.GetDeltaArgumentsDelta(); ad != nil && ad.GetArguments() != nil {
				if pc := callsByIdx[sd.GetIndex()]; pc != nil {
					pc.argsDelta.WriteString(*ad.GetArguments())
				}
			}
		}
		if done := ev.GetDataInteractionCompleted(); done != nil {
			inter := done.GetInteraction()
			finishReason = string(inter.GetStatus())
			if u := inter.GetUsage(); u != nil {
				if u.TotalInputTokens != nil {
					usage.PromptTokens = *u.TotalInputTokens
				}
				if u.TotalOutputTokens != nil {
					usage.CompletionTokens = *u.TotalOutputTokens
				}
				if u.TotalTokens != nil {
					usage.TotalTokens = *u.TotalTokens
				}
			}
			finalSteps = inter.GetSteps()
		}
	}
	if err := stream.Err(); err != nil {
		return Result{}, err
	}

	out := Result{
		Text:         textBuf.String(),
		Reasoning:    reasonBuf.String(),
		Usage:        usage,
		FinishReason: finishReason,
	}

	// Prefer authoritative function calls from completed steps if present.
	for _, st := range finalSteps {
		if st.FunctionCallStep != nil {
			argBytes, _ := json.Marshal(st.FunctionCallStep.Arguments)
			out.ToolCalls = append(out.ToolCalls, ToolCall{
				ID:   st.FunctionCallStep.ID,
				Type: "function",
				Function: FunctionCall{
					Name:      st.FunctionCallStep.Name,
					Arguments: string(argBytes),
				},
			})
		}
	}
	if len(out.ToolCalls) == 0 && len(callOrder) > 0 {
		for _, idx := range callOrder {
			pc := callsByIdx[idx]
			if pc == nil || pc.name == "" {
				continue
			}
			argsStr := strings.TrimSpace(pc.argsDelta.String())
			if argsStr == "" {
				if len(pc.argsMap) > 0 {
					b, _ := json.Marshal(pc.argsMap)
					argsStr = string(b)
				} else {
					argsStr = "{}"
				}
			}
			out.ToolCalls = append(out.ToolCalls, ToolCall{
				ID:   pc.id,
				Type: "function",
				Function: FunctionCall{
					Name:      pc.name,
					Arguments: argsStr,
				},
			})
		}
	}
	return out, nil
}

func interactionToResult(inter *gi.Interaction) Result {
	var out Result
	if inter == nil {
		return out
	}
	if inter.OutputText != nil {
		out.Text = *inter.OutputText
	}
	out.FinishReason = string(inter.Status)
	if inter.Usage != nil {
		if inter.Usage.TotalInputTokens != nil {
			out.Usage.PromptTokens = *inter.Usage.TotalInputTokens
		}
		if inter.Usage.TotalOutputTokens != nil {
			out.Usage.CompletionTokens = *inter.Usage.TotalOutputTokens
		}
		if inter.Usage.TotalTokens != nil {
			out.Usage.TotalTokens = *inter.Usage.TotalTokens
		}
	}
	for _, st := range inter.Steps {
		if st.FunctionCallStep != nil {
			argBytes, _ := json.Marshal(st.FunctionCallStep.Arguments)
			out.ToolCalls = append(out.ToolCalls, ToolCall{
				ID:   st.FunctionCallStep.ID,
				Type: "function",
				Function: FunctionCall{
					Name:      st.FunctionCallStep.Name,
					Arguments: string(argBytes),
				},
			})
		}
	}
	return out
}

func buildInteractionRequest(req Request) operations.CreateInteractionRequestBody {
	modelName := strings.TrimSpace(req.Model)
	if modelName == "" {
		modelName = "gemini-4-hydrogen"
	}

	var sysParts []string
	var steps []gi.Step

	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			if strings.TrimSpace(m.Content) != "" {
				sysParts = append(sysParts, m.Content)
			}
		case "user":
			contents := messageToContents(m)
			if len(contents) > 0 {
				steps = append(steps, gi.NewStep(gi.UserInputStep{Content: contents}))
			}
		case "assistant":
			if strings.TrimSpace(m.Content) != "" {
				steps = append(steps, gi.NewStep(gi.ModelOutputStep{
					Content: []gi.Content{gi.NewContent(gi.TextContent{Text: m.Content})},
				}))
			}
			for _, tc := range m.ToolCalls {
				args := map[string]any{}
				if strings.TrimSpace(tc.Function.Arguments) != "" {
					_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
				}
				steps = append(steps, gi.NewStep(gi.FunctionCallStep{
					ID:        tc.ID,
					Name:      tc.Function.Name,
					Arguments: args,
				}))
			}
		case "tool":
			fr := gi.FunctionResultStep{
				CallID: m.ToolCallID,
				Result: gi.NewFunctionResultStepResultUnion(m.Content),
			}
			if strings.TrimSpace(m.ToolName) != "" {
				name := m.ToolName
				fr.Name = &name
			}
			steps = append(steps, gi.NewStep(fr))
		}
	}

	if len(steps) == 0 {
		steps = append(steps, gi.NewStep(gi.UserInputStep{
			Content: []gi.Content{gi.NewContent(gi.TextContent{Text: "请继续。"})},
		}))
	}

	var tools []gi.Tool
	for _, ts := range req.Tools {
		var schema map[string]any
		if len(ts.Function.Parameters) > 0 {
			_ = json.Unmarshal(ts.Function.Parameters, &schema)
		}
		name := ts.Function.Name
		desc := ts.Function.Description
		tools = append(tools, gi.NewTool(gi.Function{
			Name:        &name,
			Description: &desc,
			Parameters:  schema,
		}))
	}

	var genCfg *gi.GenerationConfig
	if req.MaxTokens > 0 || req.Thinking != "" {
		genCfg = &gi.GenerationConfig{}
		if req.MaxTokens > 0 {
			mt := req.MaxTokens
			genCfg.MaxOutputTokens = &mt
		}
		switch strings.ToLower(strings.TrimSpace(req.Thinking)) {
		case "off", "minimal":
			tl := gi.ThinkingLevelMinimal
			genCfg.ThinkingLevel = &tl
		case "low":
			tl := gi.ThinkingLevelLow
			genCfg.ThinkingLevel = &tl
		case "medium":
			tl := gi.ThinkingLevelMedium
			genCfg.ThinkingLevel = &tl
		case "high":
			tl := gi.ThinkingLevelHigh
			genCfg.ThinkingLevel = &tl
		}
	}

	inter := gi.CreateModelInteraction{
		Model:            gi.Model(modelName),
		Input:            ptrVal(gi.NewInteractionsInput(steps)),
		Tools:            tools,
		GenerationConfig: genCfg,
		Store:            ptrVal(false),
		Stream:           ptrVal(true),
	}
	if len(sysParts) > 0 {
		sys := strings.Join(sysParts, "\n\n")
		inter.SystemInstruction = &sys
	}
	return operations.NewCreateInteractionRequestBody(inter)
}

func messageToContents(m Message) []gi.Content {
	var out []gi.Content
	if len(m.Parts) == 0 {
		if strings.TrimSpace(m.Content) != "" {
			out = append(out, gi.NewContent(gi.TextContent{Text: m.Content}))
		}
		return out
	}
	for _, p := range m.Parts {
		switch p.Type {
		case "text":
			if strings.TrimSpace(p.Text) != "" {
				out = append(out, gi.NewContent(gi.TextContent{Text: p.Text}))
			}
		case "image_url":
			if p.ImageURL == nil || strings.TrimSpace(p.ImageURL.URL) == "" {
				continue
			}
			mime, b64, ok := parseDataURL(p.ImageURL.URL)
			if !ok {
				continue
			}
			mt := gi.ImageContentMimeType(mime)
			out = append(out, gi.NewContent(gi.ImageContent{
				Data:     &b64,
				MimeType: &mt,
			}))
		}
	}
	return out
}

func parseDataURL(u string) (mime, b64 string, ok bool) {
	if !strings.HasPrefix(u, "data:") {
		return "", "", false
	}
	rest := strings.TrimPrefix(u, "data:")
	comma := strings.IndexByte(rest, ',')
	if comma < 0 {
		return "", "", false
	}
	header := rest[:comma]
	b64 = rest[comma+1:]
	if !strings.HasSuffix(header, ";base64") {
		return "", "", false
	}
	mime = strings.TrimSuffix(header, ";base64")
	if mime == "" || b64 == "" {
		return "", "", false
	}
	return mime, b64, true
}

func isRetryableGeminiErr(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "429") || strings.Contains(s, "500") ||
		strings.Contains(s, "502") || strings.Contains(s, "503") ||
		strings.Contains(s, "504") || strings.Contains(s, "timeout") ||
		strings.Contains(s, "connection reset")
}

func ptrVal[T any](v T) *T { return &v }
