package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"agu/internal/domain"
	"agu/internal/providers"
	"agu/internal/storage"
)

func (r *Runtime) coordinatorTools(isStudio bool) []providers.ToolSpec {
	spec := func(name, desc, params string) providers.ToolSpec {
		return providers.ToolSpec{Type: "function", Function: providers.FunctionSpec{
			Name: name, Description: desc, Parameters: json.RawMessage(params),
		}}
	}
	tools := []providers.ToolSpec{
		spec("answer", "直接回复用户（1-3 句，自然、结论先行）。用于不需要查代码/改代码的简单问答、进度说明、记忆确认或纯闲聊。",
			`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`),
		spec("dispatch", "开启一个新的工作会话（仅当没有可复用的同职责/同主题未归档会话，或已有会话正忙需要并行时使用）。若用户一句话含多个互不依赖的独立事项，可同轮多次调用并行派发。若用户希望用原生 agy /goal（或 /boost、/teamwork、/swarm）彻底自主跑完，请在 brief 最开头保留或加上 `/goal `（或 `/boost `、`/teamwork `、`/swarm `）。",
			`{"type":"object","properties":{"title":{"type":"string","description":"简洁的任务标题，不超过 24 字"},"brief":{"type":"string","description":"可选。若用户这句话本身独立完整，留空由系统原样转发；若承接了前几轮聊过的前提（如刚提到的某个 Skill、工具、对象、格式或约束）或同轮拆分多个任务，则保留用户原话并顺手补 1-2 句关键事实背景，确保新会话拿到就能直接上手。若需触发原生 /goal、/boost、/teamwork、/swarm 模式，请让 brief 严格以该斜杠命令开头。不要替会话拆 1/2/3 实现步骤或猜测代码路径"},"mode":{"type":"string","enum":["work","verify"],"description":"默认 work；仅独立验收用 verify"},"include_recent_images":{"type":"boolean","description":"若本轮用户未新传图，但本任务承接了上一轮用户发过的截图，设为 true；无关则不设"},"reply":{"type":"string","description":"像真人同事一样的 1-2 句自然回应"}},"required":["title"]}`),
		spec("forward", "把周期性职责或同一主题/模块的后续迭代、追问、返工转交给已有未归档会话（即使它当前状态为 completed 也优先复用上下文）。若需在已有会话中触发原生 /goal、/boost、/swarm、/compact 等命令，请让 message 严格以该斜杠命令开头。",
			`{"type":"object","properties":{"thread_id":{"type":"string"},"message":{"type":"string","description":"可选。若用户这句话本身独立完整，留空由系统原样转发；若承接了协调器里刚聊过的前提、指代或约束，保留原话并顺手补 1-2 句关键事实背景。不要替会话拆步骤或强加流程"},"include_recent_images":{"type":"boolean","description":"若本轮用户未新传图，但转交内容承接了上一轮用户发过的截图，设为 true"},"reply":{"type":"string","description":"1-2 句自然回应，务必包含目标会话的完整标题"}},"required":["thread_id"]}`),
		spec("verify", "针对某个已完成的工作会话，开启一个全新、只读的独立验收会话跑全量测试并出具证据。",
			`{"type":"object","properties":{"thread_id":{"type":"string"},"criteria":{"type":"string","description":"重点验收标准（可选）"}},"required":["thread_id"]}`),
		spec("inspect", "查看某个会话的详细进展、待办和最近消息。",
			`{"type":"object","properties":{"thread_id":{"type":"string"},"limit":{"type":"integer"}},"required":["thread_id"]}`),
		spec("read_memory", "读取一条记忆的正文（支持传入 global:<path> 读取工作室全局公共记忆）。",
			`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`),
		spec("write_memory", "记住用户明确表达的长期偏好、约束或项目约定。默认写入当前项目；仅当用户明确要求写入全局/公共记忆时设 scope=global。",
			`{"type":"object","properties":{"path":{"type":"string","description":"如 preferences/ui-style.md 或 platforms/taptap.md"},"title":{"type":"string"},"applies_when":{"type":"string"},"body":{"type":"string"},"pinned":{"type":"boolean"},"scope":{"type":"string","enum":["project","global"]}},"required":["path","title","body"]}`),
		spec("search_memory", "按关键词搜索记忆（自动包含继承的全局公共记忆）。",
			`{"type":"object","properties":{"query":{"type":"string"}},"required":["query"]}`),
		spec("search_history", "搜索项目历史消息（用户原话、报告）。",
			`{"type":"object","properties":{"query":{"type":"string"}},"required":["query"]}`),
		spec("start_autopilot", "为业务项目启动多小时「通宵值守（Autopilot）」持续研发+体验官反馈循环（研发会话全程保留不重置）。总控可同轮对多个项目分别调用以并行值守。",
			`{"type":"object","properties":{"project_id":{"type":"string","description":"目标业务项目 ID（在工作室总控必填；在具体项目内可留空默认当前项目）"},"title":{"type":"string","description":"值守标题"},"goal":{"type":"string","description":"总目标、制作标准与核心体验要求"},"review_prompt":{"type":"string","description":"可选：本次任务专属体验审查关注点（优先于设置面板默认体验官提示词）"},"duration_hours":{"type":"number","description":"持续值守小时数，默认 10，最大 24"},"review_every":{"type":"integer","description":"每几轮由独立体验官试玩反馈，默认 1；设 0 为纯单会话模式"},"max_rounds":{"type":"integer","description":"最大轮次上限，默认 30"}},"required":["goal"]}`),
		spec("list_autopilots", "查看当前运行中、已暂停或近期的通宵值守（Autopilot）任务进度。",
			`{"type":"object","properties":{}}`),
		spec("stop_autopilot", "停止指定的通宵值守任务。",
			`{"type":"object","properties":{"autopilot_id":{"type":"string"}},"required":["autopilot_id"]}`),
	}
	if isStudio {
		tools = append(tools,
			spec("list_projects", "获取工作室所有项目的实时进度、目录路径与活跃会话摘要。",
				`{"type":"object","properties":{}}`),
			spec("create_project", "在 AGU 中注册一个新项目（如目录不存在可传 create_dir=true 自动创建目录）。",
				`{"type":"object","properties":{"name":{"type":"string","description":"项目中文名"},"root":{"type":"string","description":"绝对目录路径，如 G:\\AI\\AGU\\project2"},"goal":{"type":"string"},"instructions":{"type":"string"},"create_dir":{"type":"boolean"},"inherit_global_memory":{"type":"boolean","description":"默认 true"}},"required":["name","root"]}`),
			spec("dispatch_to_project", "直接把任务派发给某个目标项目执行（可新建会话，或传入 thread_id 转发到目标项目已有会话）。",
				`{"type":"object","properties":{"project_id":{"type":"string"},"title":{"type":"string"},"brief":{"type":"string"},"thread_id":{"type":"string","description":"可选；若需转发到目标项目已有会话则填"},"mode":{"type":"string","enum":["work","verify","readonly"]},"reply":{"type":"string"}},"required":["project_id","brief"]}`),
			spec("read_project_memory", "读取指定项目的记忆索引（path 留空）或某条记忆全文。",
				`{"type":"object","properties":{"project_id":{"type":"string"},"path":{"type":"string","description":"留空返回该项目 MEMORY.md 总索引；填入路径返回该记忆全文"}},"required":["project_id"]}`),
			spec("promote_memory_to_global", "把指定项目里的一条记忆提炼/复制到工作室全局公共记忆库。",
				`{"type":"object","properties":{"project_id":{"type":"string"},"path":{"type":"string"},"global_path":{"type":"string","description":"可选，留空沿用原路径"},"pinned":{"type":"boolean"}},"required":["project_id","path"]}`),
		)
	}
	return tools
}

func (r *Runtime) runCoordinator(ctx context.Context, projectID string) error {
	project, err := r.store.GetProject(ctx, projectID)
	if err != nil {
		return err
	}
	isStudio := project.ID == domain.StudioProjectID
	coord, err := r.store.CoordinatorThread(ctx, projectID)
	if err != nil {
		return err
	}
	threads, err := r.store.ListThreads(ctx, projectID, true)
	if err != nil {
		return err
	}

	pulseLines := r.buildPulseSummary(ctx, threads)
	memoryIdx, _ := r.store.MemoryIndex(ctx, projectID, 0)
	if pinnedMem, err := r.store.PinnedMemoryBlock(ctx, projectID, 6000); err == nil && pinnedMem != "" {
		if memoryIdx != "" {
			memoryIdx += "\n" + pinnedMem
		} else {
			memoryIdx = pinnedMem
		}
	}
	if !isStudio && project.InheritGlobalMemory {
		if gIdx, gStats, err := r.store.GlobalMemoryIndex(ctx, 4096); err == nil && gStats.TotalCount > 0 && gIdx != "" {
			memoryIdx += "\n\n" + gIdx
		}
		if gPinned, err := r.store.GlobalPinnedMemoryBlock(ctx, 2400); err == nil && gPinned != "" {
			memoryIdx += "\n\n" + gPinned
		}
	}
	docsIdx := ""
	portfolio := ""
	if isStudio {
		portfolio = r.buildStudioPortfolioSummary(ctx)
	}
	ledger := r.buildWorkspaceLedger(ctx, project, "")
	system := r.coordinatorSystem(project, pulseLines, memoryIdx, docsIdx, ledger, portfolio)

	history, err := r.store.ListMessages(ctx, coord.ID, 14)
	if err != nil {
		return err
	}
	msgs := []providers.Message{{Role: "system", Content: system}}
	for _, m := range history {
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		if m.Kind == "dispatch" {
			// Compact representation of previous dispatches in coordinator memory.
			msgs = append(msgs, providers.Message{Role: "assistant", Content: "[已派发会话] " + m.Body})
			continue
		}
		msgs = append(msgs, r.toProviderMessage(ctx, m))
	}
	if len(msgs) == 1 {
		return nil
	}

	var trailingBodies []string
	var trailingAtts []domain.Attachment
	prevUserAttachments := "[]"
	endUserIdx := -1
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Role == "user" {
			endUserIdx = i
			break
		}
	}
	if endUserIdx >= 0 {
		i := endUserIdx
		for ; i >= 0 && history[i].Role == "user"; i-- {
			if body := strings.TrimSpace(history[i].Body); body != "" {
				trailingBodies = append([]string{body}, trailingBodies...)
			}
			if raw := strings.TrimSpace(history[i].Attachments); raw != "" && raw != "[]" {
				var atts []domain.Attachment
				if json.Unmarshal([]byte(raw), &atts) == nil && len(atts) > 0 {
					trailingAtts = append(atts, trailingAtts...)
				}
			}
		}
		for ; i >= 0; i-- {
			if history[i].Role != "user" {
				continue
			}
			if raw := strings.TrimSpace(history[i].Attachments); raw != "" && raw != "[]" {
				prevUserAttachments = raw
			}
			break
		}
	}
	lastUser := strings.Join(trailingBodies, "\n")
	lastAttachments := "[]"
	if len(trailingAtts) > 0 {
		lastAttachments = mustJSONStr(trailingAtts)
	}
	// Deterministic fast-path: if the user explicitly started their message with a native
	// Antigravity ACP slash command (e.g. /goal, /boost, /teamwork, /plan, /browser),
	// dispatch verbatim to a work session immediately so the command reaches agy ACP at
	// byte 0 without coordinator rewording or misrouting into Autopilot.
	if cmd, args, ok := extractLeadingSlashCommand(lastUser); ok && isNativeACPSessionCommand(cmd) && strings.TrimSpace(args) != "" {
		return r.dispatchNativeSlashSession(ctx, project, coord, cmd, args, lastUser, lastAttachments)
	}
	resolveAttachments := func(includeRecent bool) string {
		if lastAttachments != "" && lastAttachments != "[]" {
			return lastAttachments
		}
		if includeRecent && prevUserAttachments != "" && prevUserAttachments != "[]" {
			return prevUserAttachments
		}
		return "[]"
	}

	tools := r.coordinatorTools(isStudio)
	cfg := r.Config()
	prov := r.Provider()

	for round := 0; round < 20; round++ {
		res, err := prov.Stream(ctx, providers.Request{
			Model:    cfg.Gemini.CoordinatorModel,
			Messages: msgs,
			Tools:    tools,
			Thinking: cfg.Gemini.CoordinatorThinking,
		}, nil)
		if err != nil {
			return err
		}
		if len(res.ToolCalls) == 0 {
			text := strings.TrimSpace(res.Text)
			if text == "" {
				return r.coordinatorFallback(ctx, project, coord, lastUser, threads, lastAttachments)
			}
			return r.coordinatorAnswer(ctx, project, coord, text)
		}

		type actionOutcome struct {
			kind     string // dispatch | forward | verify
			threadID string
			title    string
			reply    string
		}
		var actions []actionOutcome
		var answerText string
		var toolResults []providers.Message
		for _, call := range res.ToolCalls {
			log.Printf("coordinator tool %s %s", call.Function.Name, clip(call.Function.Arguments, 160))
			switch call.Function.Name {
			case "answer":
				var in struct {
					Text string `json:"text"`
				}
				_ = json.Unmarshal([]byte(call.Function.Arguments), &in)
				if strings.TrimSpace(in.Text) != "" {
					answerText = strings.TrimSpace(in.Text)
				}

			case "dispatch":
				var in struct {
					Title               string `json:"title"`
					Brief               string `json:"brief"`
					Mode                string `json:"mode"`
					Isolated            bool   `json:"isolated"`
					IncludeRecentImages bool   `json:"include_recent_images"`
					Reply               string `json:"reply"`
				}
				_ = json.Unmarshal([]byte(call.Function.Arguments), &in)
				if strings.TrimSpace(in.Title) == "" {
					in.Title = clip(lastUser, 24)
					if in.Title == "" {
						in.Title = "查看并处理用户截图"
					}
				}
				if strings.TrimSpace(in.Brief) == "" {
					in.Brief = lastUser
					if strings.TrimSpace(in.Brief) == "" {
						in.Brief = "请查看用户上传的图片并处理。"
					}
				} else if cmd, _, ok := extractLeadingSlashCommand(lastUser); ok && isNativeACPSessionCommand(cmd) {
					if _, _, hasSlash := extractLeadingSlashCommand(in.Brief); !hasSlash {
						in.Brief = "/" + cmd + " " + strings.TrimSpace(in.Brief)
					}
				}
				if in.Mode == "" {
					in.Mode = domain.ModeWork
				}
				// If dispatching multiple sessions in a single round, isolate subsequent write sessions automatically.
				th, err := r.CreateSession(ctx, project.ID, "", in.Title, in.Brief, in.Mode, false, resolveAttachments(in.IncludeRecentImages))
				if err != nil {
					return err
				}
				reply := strings.TrimSpace(in.Reply)
				if reply == "" {
					reply = fmt.Sprintf("我开个会话帮你处理「%s」。", th.Title)
				}
				actions = append(actions, actionOutcome{
					kind: "dispatch", threadID: th.ID, title: th.Title, reply: reply,
				})

			case "forward":
				var in struct {
					ThreadID            string `json:"thread_id"`
					Message             string `json:"message"`
					IncludeRecentImages bool   `json:"include_recent_images"`
					Reply               string `json:"reply"`
				}
				_ = json.Unmarshal([]byte(call.Function.Arguments), &in)
				target, err := r.store.GetThread(ctx, in.ThreadID)
				if err != nil || target.ProjectID != project.ID {
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "forward", Content: "未找到该会话 ID，请检查活跃会话列表。",
					})
					continue
				}
				body := strings.TrimSpace(in.Message)
				if body == "" {
					body = lastUser
					if strings.TrimSpace(body) == "" {
						body = "请查看用户上传的图片并处理。"
					}
				} else if cmd, _, ok := extractLeadingSlashCommand(lastUser); ok && isNativeACPSessionCommand(cmd) {
					if _, _, hasSlash := extractLeadingSlashCommand(body); !hasSlash {
						body = "/" + cmd + " " + body
					}
				}
				if _, err := r.ForwardToSession(ctx, project.ID, target.ID, body, resolveAttachments(in.IncludeRecentImages)); err != nil {
					return err
				}
				reply := strings.TrimSpace(in.Reply)
				if reply == "" {
					reply = fmt.Sprintf("好，已经交给 %s 继续处理。", target.Title)
				} else if !strings.Contains(reply, target.Title) {
					reply = fmt.Sprintf("好，交给 %s：%s", target.Title, reply)
				}
				actions = append(actions, actionOutcome{
					kind: "forward", threadID: target.ID, title: target.Title, reply: reply,
				})

			case "verify":
				var in struct {
					ThreadID string `json:"thread_id"`
					Criteria string `json:"criteria"`
				}
				_ = json.Unmarshal([]byte(call.Function.Arguments), &in)
				targetTh, err := r.store.GetThread(ctx, strings.TrimSpace(in.ThreadID))
				if err != nil || (!isStudio && targetTh.ProjectID != project.ID) {
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "verify", Content: "拉起验收失败: 目标会话不存在或不属于当前项目",
					})
					continue
				}
				th, err := r.SpawnVerify(ctx, targetTh.ID, in.Criteria)
				if err != nil {
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "verify", Content: "拉起验收失败: " + err.Error(),
					})
					continue
				}
				actions = append(actions, actionOutcome{
					kind: "verify", threadID: th.ID, title: th.Title,
					reply: fmt.Sprintf("好，我开个独立只读会话 %s 帮你全量验收一下改动。", th.Title),
				})

			case "inspect":
				var in struct {
					ThreadID string `json:"thread_id"`
					Limit    int    `json:"limit"`
				}
				_ = json.Unmarshal([]byte(call.Function.Arguments), &in)
				toolResults = append(toolResults, providers.Message{
					Role: "tool", ToolCallID: call.ID, ToolName: "inspect",
					Content: r.inspectThreadText(ctx, project.ID, in.ThreadID, in.Limit),
				})

			case "read_memory":
				var in struct {
					Path string `json:"path"`
				}
				_ = json.Unmarshal([]byte(call.Function.Arguments), &in)
				targetPID := project.ID
				lookupPath := strings.TrimSpace(in.Path)
				if strings.HasPrefix(strings.ToLower(lookupPath), "global:") {
					targetPID = domain.StudioProjectID
					lookupPath = strings.TrimSpace(lookupPath[len("global:"):])
				}
				m, v, err := r.store.MemoryByPath(ctx, targetPID, lookupPath)
				if (err != nil || m == nil || v == nil) && targetPID != domain.StudioProjectID && project.InheritGlobalMemory {
					if gm, gv, gerr := r.store.MemoryByPath(ctx, domain.StudioProjectID, lookupPath); gerr == nil && gm != nil && gv != nil {
						targetPID, m, v, err = domain.StudioProjectID, gm, gv, nil
					}
				}
				text := "未找到该记忆。"
				if err == nil && m != nil && v != nil {
					_ = r.store.TouchMemory(ctx, targetPID, lookupPath)
					text = fmt.Sprintf("# %s (v%d)\n%s", m.Title, v.Version, v.Body)
				}
				toolResults = append(toolResults, providers.Message{
					Role: "tool", ToolCallID: call.ID, ToolName: "read_memory", Content: text,
				})

			case "write_memory":
				var in struct {
					Path        string `json:"path"`
					Title       string `json:"title"`
					AppliesWhen string `json:"applies_when"`
					Body        string `json:"body"`
					Pinned      bool   `json:"pinned"`
					Scope       string `json:"scope"`
				}
				_ = json.Unmarshal([]byte(call.Function.Arguments), &in)
				targetPID := project.ID
				if strings.EqualFold(strings.TrimSpace(in.Scope), "global") {
					if !isStudio {
						toolResults = append(toolResults, providers.Message{
							Role: "tool", ToolCallID: call.ID, ToolName: "write_memory", Content: "仅工作室总控可写入全局公共记忆。",
						})
						continue
					}
					if _, err := r.store.EnsureStudioProject(ctx, ""); err == nil {
						targetPID = domain.StudioProjectID
					}
				}
				if _, err := r.store.WriteMemory(ctx, targetPID, in.Path, in.Title, in.AppliesWhen, in.Body, mustJSONStr([]string{coord.ID}), "coordinator", in.Pinned, "user"); err != nil {
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "write_memory", Content: "写入失败: " + err.Error(),
					})
				} else {
					if targetPID != domain.StudioProjectID {
						r.MaybeScheduleConsolidation(ctx, targetPID)
					}
					r.publishEphemeral(targetPID, "", "", "memory.committed", map[string]string{"path": in.Path})
					label := in.Path
					if targetPID == domain.StudioProjectID {
						label = "global:" + in.Path + "（工作室全局公共记忆）"
					}
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "write_memory", Content: "已记住：" + label,
					})
				}

			case "search_memory":
				var in struct {
					Query string `json:"query"`
				}
				_ = json.Unmarshal([]byte(call.Function.Arguments), &in)
				hits, _ := r.store.SearchMemoryWithGlobal(ctx, project.ID, !isStudio && project.InheritGlobalMemory, in.Query, 8)
				var b strings.Builder
				for _, h := range hits {
					fmt.Fprintf(&b, "- %s (%s): %s\n", h.Path, h.Title, clip(h.Body, 180))
				}
				if b.Len() == 0 {
					b.WriteString("未命中记忆。")
				}
				toolResults = append(toolResults, providers.Message{
					Role: "tool", ToolCallID: call.ID, ToolName: "search_memory", Content: b.String(),
				})

			case "search_history":
				var in struct {
					Query string `json:"query"`
				}
				_ = json.Unmarshal([]byte(call.Function.Arguments), &in)
				hits, _ := r.store.SearchHistory(ctx, project.ID, in.Query, 8)
				var b strings.Builder
				for _, h := range hits {
					fmt.Fprintf(&b, "- [%s] %s: %s\n", h.ThreadID, h.Role, clip(h.Body, 160))
				}
				if b.Len() == 0 {
					b.WriteString("未命中历史消息。")
				}
				toolResults = append(toolResults, providers.Message{
					Role: "tool", ToolCallID: call.ID, ToolName: "search_history", Content: b.String(),
				})

			case "list_projects":
				if !isStudio {
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "list_projects", Content: "仅工作室总控可查看全部项目。",
					})
					continue
				}
				toolResults = append(toolResults, providers.Message{
					Role: "tool", ToolCallID: call.ID, ToolName: "list_projects",
					Content: r.buildStudioPortfolioSummary(ctx),
				})

			case "create_project":
				if !isStudio {
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "create_project", Content: "仅工作室总控可创建新项目。",
					})
					continue
				}
				var in struct {
					Name                string `json:"name"`
					Root                string `json:"root"`
					Goal                string `json:"goal"`
					Instructions        string `json:"instructions"`
					CreateDir           bool   `json:"create_dir"`
					InheritGlobalMemory *bool  `json:"inherit_global_memory"`
				}
				_ = json.Unmarshal([]byte(call.Function.Arguments), &in)
				in.Name = strings.TrimSpace(in.Name)
				in.Root = strings.TrimSpace(in.Root)
				if in.Name == "" || in.Root == "" {
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "create_project", Content: "名称和目录路径不能为空。",
					})
					continue
				}
				absRoot, err := filepath.Abs(in.Root)
				if err != nil {
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "create_project", Content: "目录路径无效: " + err.Error(),
					})
					continue
				}
				if in.CreateDir {
					if err := os.MkdirAll(absRoot, 0o755); err != nil {
						toolResults = append(toolResults, providers.Message{
							Role: "tool", ToolCallID: call.ID, ToolName: "create_project", Content: "创建目录失败: " + err.Error(),
						})
						continue
					}
				} else if info, err := os.Stat(absRoot); err != nil || !info.IsDir() {
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "create_project",
						Content: "目录不存在: " + absRoot + "（如需自动创建请传 create_dir=true）",
					})
					continue
				}
				inherit := true
				if in.InheritGlobalMemory != nil {
					inherit = *in.InheritGlobalMemory
				}
				created, err := r.store.CreateProject(ctx, in.Name, absRoot, strings.TrimSpace(in.Goal), in.Instructions, inherit)
				if err != nil {
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "create_project", Content: "创建项目失败: " + err.Error(),
					})
					continue
				}
				r.publishEphemeral(domain.StudioProjectID, "", "", "project.updated", map[string]string{
					"createdProjectId": created.ID, "name": created.Name,
				})
				toolResults = append(toolResults, providers.Message{
					Role: "tool", ToolCallID: call.ID, ToolName: "create_project",
					Content: fmt.Sprintf("已创建项目「%s」（ID: %s，目录: %s，继承全局记忆: %v）。", created.Name, created.ID, created.Root, created.InheritGlobalMemory),
				})

			case "dispatch_to_project":
				if !isStudio {
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "dispatch_to_project", Content: "仅工作室总控可跨项目派发任务。",
					})
					continue
				}
				var in struct {
					ProjectID string `json:"project_id"`
					Title     string `json:"title"`
					Brief     string `json:"brief"`
					ThreadID  string `json:"thread_id"`
					Mode      string `json:"mode"`
					Reply     string `json:"reply"`
				}
				_ = json.Unmarshal([]byte(call.Function.Arguments), &in)
				targetProj, err := r.store.GetProject(ctx, strings.TrimSpace(in.ProjectID))
				if err != nil {
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "dispatch_to_project", Content: "未找到目标项目: " + in.ProjectID,
					})
					continue
				}
				brief := strings.TrimSpace(in.Brief)
				if brief == "" {
					brief = lastUser
				}
				if tid := strings.TrimSpace(in.ThreadID); tid != "" {
					targetTh, err := r.store.GetThread(ctx, tid)
					if err != nil || targetTh.ProjectID != targetProj.ID {
						toolResults = append(toolResults, providers.Message{
							Role: "tool", ToolCallID: call.ID, ToolName: "dispatch_to_project", Content: "目标会话不存在或不属于该项目。",
						})
						continue
					}
					if _, err := r.ForwardToSession(ctx, targetProj.ID, targetTh.ID, brief, "[]"); err != nil {
						toolResults = append(toolResults, providers.Message{
							Role: "tool", ToolCallID: call.ID, ToolName: "dispatch_to_project", Content: "转发失败: " + err.Error(),
						})
						continue
					}
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "dispatch_to_project",
						Content: fmt.Sprintf("已转发给项目「%s」的会话「%s」（%s）。", targetProj.Name, targetTh.Title, targetTh.ID),
					})
				} else {
					title := strings.TrimSpace(in.Title)
					if title == "" {
						title = clip(brief, 24)
					}
					mode := strings.TrimSpace(in.Mode)
					if mode == "" {
						mode = domain.ModeWork
					}
					th, err := r.CreateSession(ctx, targetProj.ID, "", title, brief, mode, false, "[]")
					if err != nil {
						toolResults = append(toolResults, providers.Message{
							Role: "tool", ToolCallID: call.ID, ToolName: "dispatch_to_project", Content: "派发失败: " + err.Error(),
						})
						continue
					}
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "dispatch_to_project",
						Content: fmt.Sprintf("已在项目「%s」下新建并启动会话「%s」（%s）。", targetProj.Name, th.Title, th.ID),
					})
				}

			case "read_project_memory":
				if !isStudio {
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "read_project_memory", Content: "仅工作室总控可跨项目读取其他项目记忆。",
					})
					continue
				}
				var in struct {
					ProjectID string `json:"project_id"`
					Path      string `json:"path"`
				}
				_ = json.Unmarshal([]byte(call.Function.Arguments), &in)
				targetProj, err := r.store.GetProject(ctx, strings.TrimSpace(in.ProjectID))
				if err != nil {
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "read_project_memory", Content: "未找到项目: " + in.ProjectID,
					})
					continue
				}
				if p := strings.TrimSpace(in.Path); p == "" {
					idx, _ := r.store.MemoryIndex(ctx, targetProj.ID, 0)
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "read_project_memory",
						Content: fmt.Sprintf("项目「%s」记忆索引：\n%s", targetProj.Name, idx),
					})
				} else {
					m, v, err := r.store.MemoryByPath(ctx, targetProj.ID, p)
					if err != nil || m == nil || v == nil {
						toolResults = append(toolResults, providers.Message{
							Role: "tool", ToolCallID: call.ID, ToolName: "read_project_memory", Content: "未找到记忆: " + p,
						})
					} else {
						toolResults = append(toolResults, providers.Message{
							Role: "tool", ToolCallID: call.ID, ToolName: "read_project_memory",
							Content: fmt.Sprintf("# [%s] %s (v%d)\n适用：%s\n\n%s", targetProj.Name, m.Title, v.Version, m.AppliesWhen, v.Body),
						})
					}
				}

			case "promote_memory_to_global":
				if !isStudio {
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "promote_memory_to_global", Content: "仅工作室总控可将记忆提升为全局公共记忆。",
					})
					continue
				}
				var in struct {
					ProjectID  string `json:"project_id"`
					Path       string `json:"path"`
					GlobalPath string `json:"global_path"`
					Pinned     *bool  `json:"pinned"`
				}
				_ = json.Unmarshal([]byte(call.Function.Arguments), &in)
				m, err := r.store.PromoteMemoryToGlobal(ctx, strings.TrimSpace(in.ProjectID), strings.TrimSpace(in.Path), strings.TrimSpace(in.GlobalPath), in.Pinned)
				if err != nil {
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "promote_memory_to_global", Content: "提升失败: " + err.Error(),
					})
				} else {
					r.publishEphemeral(domain.StudioProjectID, "", "", "memory.committed", map[string]string{"path": m.Path})
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "promote_memory_to_global",
						Content: fmt.Sprintf("已提升到工作室全局公共记忆：global:%s（%s，常驻=%v）。", m.Path, m.Title, m.Pinned),
					})
				}

			case "start_autopilot":
				var in struct {
					ProjectID     string  `json:"project_id"`
					Title         string  `json:"title"`
					Goal          string  `json:"goal"`
					ReviewPrompt  string  `json:"review_prompt"`
					DurationHours float64 `json:"duration_hours"`
					ReviewEvery   *int    `json:"review_every"`
					MaxRounds     int     `json:"max_rounds"`
				}
				_ = json.Unmarshal([]byte(call.Function.Arguments), &in)
				targetID := strings.TrimSpace(in.ProjectID)
				if targetID == "" {
					targetID = project.ID
				}
				if !isStudio && targetID != project.ID {
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "start_autopilot",
						Content: "当前项目协调器只能为本项目启动通宵值守；跨项目值守请切到工作室总控。",
					})
					continue
				}
				durMins := int(in.DurationHours * 60)
				if durMins <= 0 {
					durMins = 600
				}
				revEvery := 1
				if in.ReviewEvery != nil {
					revEvery = *in.ReviewEvery
				}
				ap, err := r.StartAutopilot(ctx, storage.AutopilotInput{
					ProjectID:       targetID,
					Title:           in.Title,
					Goal:            in.Goal,
					ReviewPrompt:    in.ReviewPrompt,
					DurationMinutes: durMins,
					MaxRounds:       in.MaxRounds,
					ReviewEvery:     revEvery,
				})
				if err != nil {
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "start_autopilot",
						Content: "启动通宵值守失败: " + err.Error(),
					})
					continue
				}
				toolResults = append(toolResults, providers.Message{
					Role: "tool", ToolCallID: call.ID, ToolName: "start_autopilot",
					Content: fmt.Sprintf("已启动通宵值守 %s（项目：%s，标题：%s，时长：%d 分钟，最多 %d 轮，每 %d 轮自动独立审查）。",
						ap.ID, ap.ProjectName, ap.Title, ap.DurationMinutes, ap.MaxRounds, ap.ReviewEvery),
				})

			case "list_autopilots":
				scopeID := project.ID
				if isStudio {
					scopeID = domain.StudioProjectID
				}
				list, err := r.store.ListAutopilots(ctx, scopeID)
				if err != nil || len(list) == 0 {
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "list_autopilots",
						Content: "当前没有通宵值守任务。",
					})
					continue
				}
				var sb strings.Builder
				for _, ap := range list {
					rem := formatDurationCN(time.Until(ap.DeadlineAt))
					if time.Until(ap.DeadlineAt) <= 0 {
						rem = "已到期"
					}
					fmt.Fprintf(&sb, "- [%s] %s · 「%s」| 状态:%s | 阶段:%s | 轮次:%d/%d | 剩余:%s\n",
						ap.ID, ap.ProjectName, ap.Title, ap.Status, ap.Phase, ap.CurrentRound, ap.MaxRounds, rem)
				}
				toolResults = append(toolResults, providers.Message{
					Role: "tool", ToolCallID: call.ID, ToolName: "list_autopilots",
					Content: sb.String(),
				})

			case "stop_autopilot":
				var in struct {
					AutopilotID string `json:"autopilot_id"`
				}
				_ = json.Unmarshal([]byte(call.Function.Arguments), &in)
				ap, err := r.store.GetAutopilot(ctx, strings.TrimSpace(in.AutopilotID))
				if err != nil {
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "stop_autopilot",
						Content: "未找到该值守任务: " + in.AutopilotID,
					})
					continue
				}
				if !isStudio && ap.ProjectID != project.ID {
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "stop_autopilot",
						Content: "无权停止其他项目的值守任务。",
					})
					continue
				}
				stopped, err := r.StopAutopilot(ctx, ap.ID)
				if err != nil {
					toolResults = append(toolResults, providers.Message{
						Role: "tool", ToolCallID: call.ID, ToolName: "stop_autopilot",
						Content: "停止失败: " + err.Error(),
					})
					continue
				}
				toolResults = append(toolResults, providers.Message{
					Role: "tool", ToolCallID: call.ID, ToolName: "stop_autopilot",
					Content: fmt.Sprintf("已停止通宵值守 %s「%s」（状态：%s）。", stopped.ID, stopped.Title, stopped.Status),
				})

			default:
				toolResults = append(toolResults, providers.Message{
					Role: "tool", ToolCallID: call.ID, ToolName: call.Function.Name,
					Content: "未知或不可用的工具：" + call.Function.Name,
				})
			}
		}
		if len(actions) > 0 {
			refs := make([]string, 0, len(actions))
			for _, a := range actions {
				refs = append(refs, a.threadID)
			}
			var finalReply string
			msgKind := "dispatch"
			if len(actions) == 1 {
				finalReply = actions[0].reply
				if actions[0].kind == "forward" {
					msgKind = "chat"
				}
			} else {
				var titles []string
				for _, a := range actions {
					titles = append(titles, a.title)
				}
				if answerText != "" {
					finalReply = answerText
					for _, title := range titles {
						if !strings.Contains(finalReply, title) {
							finalReply += " " + title
						}
					}
				} else {
					finalReply = fmt.Sprintf("好，我同时开了 %d 个会话并行推进：%s（有进展我会随时汇报）。",
						len(actions), strings.Join(titles, "、"))
				}
			}
			msg, err := r.store.AddMessage(ctx, storage.MessageInput{
				ProjectID: project.ID, ThreadID: coord.ID, Role: "assistant", Kind: msgKind,
				Body: finalReply, Refs: mustJSONStr(refs),
			})
			if err == nil {
				r.publishMessage(ctx, msg)
			}
			return nil
		}
		if answerText != "" {
			return r.coordinatorAnswer(ctx, project, coord, answerText)
		}
		if len(toolResults) == 0 {
			break
		}
		msgs = append(msgs, providers.Message{Role: "assistant", ToolCalls: res.ToolCalls})
		msgs = append(msgs, toolResults...)
	}
	return r.coordinatorFallback(ctx, project, coord, lastUser, threads, lastAttachments)
}

func (r *Runtime) coordinatorAnswer(ctx context.Context, project domain.Project, coord domain.Thread, text string) error {
	msg, err := r.store.AddMessage(ctx, storage.MessageInput{
		ProjectID: project.ID, ThreadID: coord.ID, Role: "assistant", Kind: "chat", Body: strings.TrimSpace(text),
	})
	if err != nil {
		return err
	}
	r.publishMessage(ctx, msg)
	return nil
}

func nativeSlashSessionTitle(cmd, args string) string {
	label := cmd
	switch strings.ToLower(strings.TrimSpace(cmd)) {
	case "goal":
		label = "Goal"
	case "boost":
		label = "Boost"
	case "teamwork":
		label = "Teamwork"
	case "swarm":
		label = "Swarm"
	case "plan":
		label = "Plan"
	case "grill-me":
		label = "Grill"
	case "browser":
		label = "Browser"
	case "learn":
		label = "Learn"
	case "schedule":
		label = "Schedule"
	}
	prefix := "[" + label + "] "
	maxBody := 24 - utf8.RuneCountInString(prefix)
	if maxBody < 6 {
		maxBody = 6
	}
	trimmed := strings.TrimSpace(strings.ReplaceAll(args, "\n", " "))
	if trimmed == "" {
		return prefix + "原生命令任务"
	}
	return prefix + clip(trimmed, maxBody)
}

func (r *Runtime) dispatchNativeSlashSession(ctx context.Context, project domain.Project, coord domain.Thread, cmd, args, rawUser, attachments string) error {
	title := nativeSlashSessionTitle(cmd, args)
	th, err := r.CreateSession(ctx, project.ID, "", title, rawUser, domain.ModeWork, false, attachments)
	if err != nil {
		return err
	}
	var reply string
	switch cmd {
	case "goal":
		reply = fmt.Sprintf("已直接开启原生 /goal 会话 %s，会彻底自主推进并自检，直到目标完全达成。", th.Title)
	case "boost":
		reply = fmt.Sprintf("已直接开启原生 /boost 深度编排会话 %s，将启用多视角规划与严格验证。", th.Title)
	case "teamwork", "swarm":
		reply = fmt.Sprintf("已直接开启原生 /%s 多代理协作会话 %s。", cmd, th.Title)
	default:
		reply = fmt.Sprintf("已直接开启原生 /%s 会话 %s。", cmd, th.Title)
	}
	msg, err := r.store.AddMessage(ctx, storage.MessageInput{
		ProjectID: project.ID, ThreadID: coord.ID, Role: "assistant", Kind: "dispatch",
		Body: reply, Refs: mustJSONStr([]string{th.ID}),
	})
	if err == nil {
		r.publishMessage(ctx, msg)
	}
	return nil
}

func (r *Runtime) coordinatorFallback(ctx context.Context, project domain.Project, coord domain.Thread, lastUser string, threads []domain.Thread, attachments string) error {
	title := clip(lastUser, 24)
	if title == "" {
		title = "新工作会话"
	}
	th, err := r.CreateSession(ctx, project.ID, "", title, lastUser, domain.ModeWork, false, attachments)
	if err != nil {
		return err
	}
	msg, err := r.store.AddMessage(ctx, storage.MessageInput{
		ProjectID: project.ID, ThreadID: coord.ID, Role: "assistant", Kind: "dispatch",
		Body: fmt.Sprintf("我开个会话帮你处理「%s」。", th.Title), Refs: mustJSONStr([]string{th.ID}),
	})
	if err == nil {
		r.publishMessage(ctx, msg)
	}
	return nil
}

func (r *Runtime) coordinatorSystem(project domain.Project, pulse, memory, docs, ledger, portfolio string) string {
	var b strings.Builder
	isStudio := project.ID == domain.StudioProjectID
	if isStudio {
		b.WriteString("你是「工作室总控（Studio HQ）」的跨项目统筹管家。\n")
		fmt.Fprintf(&b, "总控工作目录：%s\n", project.Root)
		if strings.TrimSpace(project.Goal) != "" {
			fmt.Fprintf(&b, "总控定位：%s\n", project.Goal)
		}
		if strings.TrimSpace(project.Instructions) != "" {
			fmt.Fprintf(&b, "工作室全局指令：%s\n", clip(project.Instructions, 1600))
		}
		b.WriteString("\n" + DefaultStudioCoordinatorRules + "\n")
		if portfolio != "" {
			b.WriteString("\n全工作室项目态势（实时）：\n" + portfolio + "\n")
		}
		b.WriteString("\n总控自身会话脉搏：\n" + pulse + "\n")
		b.WriteString("\n工作室全局公共记忆（由总控直接维护）：\n" + memory + "\n")
		return b.String()
	}
	b.WriteString("你是项目「" + project.Name + "」的协调器，只负责和用户自然对话、把任务路由到合适的工作会话，以及汇报进展。\n")
	fmt.Fprintf(&b, "目录：%s\n", project.Root)
	if strings.TrimSpace(project.Goal) != "" {
		fmt.Fprintf(&b, "目标：%s\n", project.Goal)
	}
	if strings.TrimSpace(project.Instructions) != "" {
		fmt.Fprintf(&b, "项目指令：%s\n", clip(project.Instructions, 1600))
	}
	if ovName, ovBody := readProjectOverview(1200, project.Root); ovBody != "" {
		fmt.Fprintf(&b, "\n项目静态概览（%s）：\n%s\n", ovName, ovBody)
	}
	b.WriteString("\n" + resolvePrompt(r.Config().Prompts.Coordinator, DefaultCoordinatorRules) + "\n")
	if _, err := os.Stat(filepath.Join(project.Root, "index.html")); err == nil {
		fmt.Fprintf(&b, "\n项目网页预览入口：[项目预览页](/p/%s/index.html)\n", project.ID)
	}
	if ledger != "" {
		b.WriteString("\n" + ledger + "\n")
	}
	b.WriteString("\n当前项目会话脉搏：\n" + pulse + "\n")
	b.WriteString("\n" + memory + "\n")
	if docs != "" {
		b.WriteString("\n项目文档索引：\n" + docs)
	}
	return b.String()
}

func (r *Runtime) buildStudioPortfolioSummary(ctx context.Context) string {
	projects, err := r.store.ListProjects(ctx)
	if err != nil || len(projects) == 0 {
		return "（暂无业务项目）"
	}
	var b strings.Builder
	for _, p := range projects {
		threads, _ := r.store.ListThreads(ctx, p.ID, false)
		running, waiting := 0, 0
		latestTitle, latestStatus := "", ""
		for i, th := range threads {
			if i == 0 {
				latestTitle = th.Title
				latestStatus = th.Status
			}
			switch th.Status {
			case domain.StatusRunning, domain.StatusQueued:
				running++
			case domain.StatusWaitingDecision, domain.StatusWaitingPermission, domain.StatusWaitingMerge:
				waiting++
			}
		}
		mems, _ := r.store.ListMemories(ctx, p.ID)
		inheritLabel := "否"
		if p.InheritGlobalMemory {
			inheritLabel = "是"
		}
		fmt.Fprintf(&b, "- [%s] %s | 目录:%s | 进行中:%d 待处理:%d 未归档:%d | 记忆:%d 继承全局:%s",
			p.ID, p.Name, p.Root, running, waiting, len(threads), len(mems), inheritLabel)
		if aps, _ := r.store.ListAutopilots(ctx, p.ID); len(aps) > 0 {
			for _, ap := range aps {
				if ap.Status == domain.AutopilotRunning || ap.Status == domain.AutopilotPaused {
					fmt.Fprintf(&b, " | 值守:%s(%s %d/%d轮)", ap.Title, ap.Status, ap.CurrentRound, ap.MaxRounds)
					break
				}
			}
		}
		if latestTitle != "" {
			fmt.Fprintf(&b, " | 最近会话:%s(%s)", clip(latestTitle, 24), latestStatus)
		}
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}

type coordinatorReportPayload struct {
	ThreadID    string   `json:"threadId"`
	Event       string   `json:"event"` // completed | waiting_decision | waiting_permission | waiting_merge | failed
	Summary     string   `json:"summary"`
	ArtifactIDs []string `json:"artifactIds,omitempty"`
	ScopedArts  bool     `json:"scopedArts,omitempty"`
}

// notifyCoordinatorReport schedules a proactive, human-like butler update in the coordinator stream
// whenever a work session finishes, pauses for user input, is ready to merge, or fails.
func (r *Runtime) notifyCoordinatorReport(ctx context.Context, t domain.Thread, event, summary string, turnArtifactIDs []string) {
	if t.Kind != domain.ThreadSession {
		return
	}
	r.setCoordinatorState(t.ProjectID, CoordinatorState{
		Busy:  true,
		Phase: "reporting",
		Label: fmt.Sprintf("管家正在整理「%s」的进展汇报…", t.Title),
		Since: time.Now().UTC(),
	})
	_ = r.store.EnqueueJob(ctx, t.ProjectID, "coordinator_report", t.ID, coordinatorReportPayload{
		ThreadID:    t.ID,
		Event:       event,
		Summary:     clip(summary, 2400),
		ArtifactIDs: turnArtifactIDs,
		ScopedArts:  true,
	}, 0)
	r.Wake()
}

func (r *Runtime) runCoordinatorReport(ctx context.Context, projectID string, p coordinatorReportPayload) error {
	project, err := r.store.GetProject(ctx, projectID)
	if err != nil {
		return err
	}
	coord, err := r.store.CoordinatorThread(ctx, projectID)
	if err != nil {
		return err
	}
	t, err := r.store.GetThread(ctx, p.ThreadID)
	if err != nil {
		return err
	}

	threadArts, previewPath := r.threadDeliverables(ctx, project, t, p.ArtifactIDs, p.ScopedArts)

	cfg := r.Config()
	prov := r.Provider()
	var reply string

	if prov.Name() != "mock" {
		var sb strings.Builder
		fmt.Fprintf(&sb, "你是项目「%s」的贴身管家（协调器）。\n", project.Name)
		fmt.Fprintf(&sb, "本轮汇报关联的会话完整标题：%s\n\n", t.Title)
		sb.WriteString(resolvePrompt(cfg.Prompts.CoordinatorReport, DefaultCoordinatorReportRules))
		sb.WriteString("\n\n硬性输出约束：必须在句子里原样提到会话完整标题 " + t.Title + "（不要改字，不要在标题外加书名号或引号），只输出给用户看的最终汇报正文，不要输出 JSON。\n")

		var userPrompt strings.Builder
		fmt.Fprintf(&userPrompt, "会话标题：%s\n事件类型：%s\n", t.Title, p.Event)
		if len(threadArts) > 0 || previewPath != "" {
			userPrompt.WriteString("本轮新产出/更新的可直达文档或试玩页（只提下方列出的，勿翻旧文档）：\n")
			for _, a := range threadArts {
				fmt.Fprintf(&userPrompt, "- %s (%s): [%s](agu-artifact://%s)\n", a.Name, a.Kind, a.Name, a.ID)
			}
			if previewPath != "" {
				fmt.Fprintf(&userPrompt, "- 网页实时预览: [试玩页](%s)\n", previewPath)
			}
		}
		fmt.Fprintf(&userPrompt, "本轮最新摘要/结果：\n%s\n", p.Summary)

		streamed := false
		res, err := prov.Stream(ctx, providers.Request{
			Model: cfg.Gemini.CoordinatorModel,
			Messages: []providers.Message{
				{Role: "system", Content: sb.String()},
				{Role: "user", Content: userPrompt.String()},
			},
			Thinking: cfg.Gemini.CoordinatorThinking,
		}, func(d providers.Delta) {
			if d.Text != "" {
				streamed = true
				r.publishEphemeral(project.ID, coord.ID, "", "turn.delta", map[string]string{
					"kind": "text", "text": d.Text,
				})
			}
		})
		if streamed {
			defer r.publishEphemeral(project.ID, coord.ID, "", "turn.ended", map[string]any{})
		}
		if err == nil {
			reply = strings.TrimSpace(res.Text)
		}
	}

	if reply == "" {
		reply = fallbackButlerReport(t.Title, p.Event, p.Summary, threadArts, previewPath)
	} else {
		if len(threadArts) > 0 && !strings.Contains(reply, "agu-artifact://") && !strings.Contains(reply, threadArts[0].Name) {
			reply = reply + fmt.Sprintf(" 完整文档在 [这里](agu-artifact://%s)。", threadArts[0].ID)
		}
		if !strings.Contains(reply, t.Title) {
			reply = reply + fmt.Sprintf(" 详情在 %s。", t.Title)
		}
	}

	msg, err := r.store.AddMessage(ctx, storage.MessageInput{
		ProjectID: project.ID, ThreadID: coord.ID, Role: "assistant", Kind: "chat",
		Body: reply, Refs: mustJSONStr([]string{t.ID}),
	})
	if err == nil {
		r.publishMessage(ctx, msg)
	}
	return nil
}

func (r *Runtime) threadDeliverables(ctx context.Context, project domain.Project, t domain.Thread, turnArtifactIDs []string, scopedArts bool) ([]domain.Artifact, string) {
	allArts, _ := r.store.ListArtifacts(ctx, project.ID)
	var mine []domain.Artifact
	if scopedArts {
		if len(turnArtifactIDs) > 0 {
			wanted := make(map[string]struct{}, len(turnArtifactIDs))
			for _, id := range turnArtifactIDs {
				wanted[id] = struct{}{}
			}
			for _, a := range allArts {
				if a.ThreadID != t.ID {
					continue
				}
				if _, ok := wanted[a.ID]; ok {
					mine = append(mine, a)
					if len(mine) >= 2 {
						break
					}
				}
			}
		}
	} else {
		// Backward-compatibility for legacy queued jobs without turn-scoped IDs:
		// only surface at most 1 artifact updated within the last 10 minutes.
		cutoff := time.Now().UTC().Add(-10 * time.Minute)
		for _, a := range allArts {
			if a.ThreadID == t.ID && a.UpdatedAt.After(cutoff) {
				mine = append(mine, a)
				break
			}
		}
	}
	var previewPath string
	if diff, err := r.ThreadDiff(ctx, t.ID); err == nil && diff.PreviewPath != "" {
		previewPath = diff.PreviewPath
	} else if _, err := os.Stat(filepath.Join(project.Root, "index.html")); err == nil {
		// Only surface project web preview if an HTML artifact was produced/updated in this turn.
		for _, a := range mine {
			if a.Kind == "html" {
				previewPath = fmt.Sprintf("/p/%s/index.html", project.ID)
				break
			}
		}
	}
	return mine, previewPath
}

func fallbackButlerReport(title, event, summary string, arts []domain.Artifact, previewPath string) string {
	brief := firstParagraphSummary(summary, 140)
	docHint := ""
	if len(arts) > 0 {
		docHint = fmt.Sprintf("文档在 [这里](agu-artifact://%s)。", arts[0].ID)
	}
	if previewPath != "" {
		docHint += fmt.Sprintf(" 网页可以直接看 [预览页](%s)。", previewPath)
	}
	switch event {
	case "waiting_decision":
		if brief != "" {
			return strings.TrimSpace(fmt.Sprintf("%s 有个方向需要你拍板：%s，点进 %s 选完就会继续。", docHint, brief, title))
		}
		return strings.TrimSpace(fmt.Sprintf("%s 在等你拍板选一个方向，点进 %s 选完就会继续。", docHint, title))
	case "waiting_permission":
		if brief != "" {
			return fmt.Sprintf("有个高风险操作需要授权（%s），点进 %s 确认后就会继续执行。", brief, title)
		}
		return fmt.Sprintf("等待你的操作授权，点进 %s 确认后就会继续。", title)
	case "failed":
		if brief != "" {
			return fmt.Sprintf("执行时遇到异常：%s，可以点进 %s 看具体报错或点重试。", brief, title)
		}
		return fmt.Sprintf("执行异常中断，可以点进 %s 查看原因并重试。", title)
	default:
		if len(arts) > 0 && brief != "" {
			return fmt.Sprintf("写好了，在 [这里](agu-artifact://%s)。%s 详情在 %s。", arts[0].ID, brief, title)
		}
		if len(arts) > 0 {
			return fmt.Sprintf("已经做完了，文档在 [这里](agu-artifact://%s)，详情在 %s。", arts[0].ID, title)
		}
		if brief != "" {
			return fmt.Sprintf("已经做完了：%s 详情在 %s。", brief, title)
		}
		return fmt.Sprintf("已经执行完成，详情可以点进 %s 查看。", title)
	}
}

func firstParagraphSummary(s string, maxRunes int) string {
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(strings.TrimLeft(line, "#-*•> "))
		if t != "" {
			return clip(t, maxRunes)
		}
	}
	return ""
}

func (r *Runtime) buildPulseSummary(ctx context.Context, threads []domain.Thread) string {
	if len(threads) == 0 {
		return "（暂无工作会话）"
	}
	var b strings.Builder
	allArts, _ := r.store.ListArtifacts(ctx, threads[0].ProjectID)
	artsByThread := map[string][]domain.Artifact{}
	for _, a := range allArts {
		artsByThread[a.ThreadID] = append(artsByThread[a.ThreadID], a)
	}
	shown := 0
	for _, t := range threads {
		if t.Resolution == domain.ResolutionResolved && shown >= 4 {
			continue
		}
		if shown >= 20 {
			break
		}
		shown++
		if shown > 8 {
			// Compact one-line summary for older open threads so recurring-role sessions
			// (e.g. release/merge/changelog) stay visible to the coordinator for reuse.
			fmt.Fprintf(&b, "- [%s] %s | 状态:%s", t.ID, t.Title, t.Status)
			if msgs, _ := r.store.ListMessages(ctx, t.ID, 4); len(msgs) > 0 {
				for i := len(msgs) - 1; i >= 0; i-- {
					if msgs[i].Role == "assistant" && strings.TrimSpace(msgs[i].Body) != "" {
						fmt.Fprintf(&b, " | 摘要:%s", firstParagraphSummary(msgs[i].Body, 60))
						break
					}
				}
			}
			b.WriteByte('\n')
			continue
		}
		fmt.Fprintf(&b, "- [%s] %s | 状态:%s", t.ID, t.Title, t.Status)
		if todos, _ := r.store.ListTodos(ctx, t.ID); len(todos) > 0 {
			done := 0
			active := ""
			for _, td := range todos {
				if td.Status == "done" {
					done++
				} else if active == "" {
					active = td.Text
				}
			}
			fmt.Fprintf(&b, " | 进度:%d/%d", done, len(todos))
			if active != "" {
				fmt.Fprintf(&b, " (%s)", clip(active, 32))
			}
		}
		if ta := artsByThread[t.ID]; len(ta) > 0 {
			var refs []string
			for _, a := range ta {
				refs = append(refs, fmt.Sprintf("[%s](agu-artifact://%s)", a.Name, a.ID))
				if len(refs) >= 2 {
					break
				}
			}
			fmt.Fprintf(&b, " | 最新文档:%s", strings.Join(refs, ", "))
		}
		if msgs, _ := r.store.ListMessages(ctx, t.ID, 6); len(msgs) > 0 {
			for i := len(msgs) - 1; i >= 0; i-- {
				if msgs[i].Role == "assistant" && strings.TrimSpace(msgs[i].Body) != "" {
					fmt.Fprintf(&b, " | 最新结论:%s", firstParagraphSummary(msgs[i].Body, 110))
					break
				}
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func (r *Runtime) inspectThreadText(ctx context.Context, projectID, threadID string, limit int) string {
	t, err := r.store.GetThread(ctx, threadID)
	if err != nil || t.ProjectID != projectID {
		return "会话不存在。"
	}
	if limit <= 0 {
		limit = 6
	}
	var b strings.Builder
	fmt.Fprintf(&b, "会话 %s「%s」 状态=%s\n", t.ID, t.Title, t.Status)
	if allArts, err := r.store.ListArtifacts(ctx, projectID); err == nil {
		var mine []string
		for _, a := range allArts {
			if a.ThreadID == t.ID {
				mine = append(mine, fmt.Sprintf("- [%s](agu-artifact://%s) (%s v%d)", a.Name, a.ID, a.Kind, a.CurrentVersion))
			}
		}
		if len(mine) > 0 {
			b.WriteString("已发布文档/成果：\n" + strings.Join(mine, "\n") + "\n")
		}
	}
	if todos, _ := r.store.ListTodos(ctx, t.ID); len(todos) > 0 {
		b.WriteString("待办：\n")
		for _, td := range todos {
			fmt.Fprintf(&b, "- [%s] %s\n", td.Status, td.Text)
		}
	}
	if msgs, _ := r.store.ListMessages(ctx, t.ID, limit); len(msgs) > 0 {
		b.WriteString("最近消息：\n")
		for _, m := range msgs {
			fmt.Fprintf(&b, "- %s(%s): %s\n", m.Role, m.Kind, clip(m.Body, 220))
		}
	}
	return b.String()
}

func clip(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	return string(r[:maxRunes]) + "…"
}

func mustJSONStr(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
