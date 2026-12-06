package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// mcpServer exposes AGU's project context, memory, todos, artifacts, decisions,
// and verification spawning to @google/gemini-cli over stdio MCP.
type mcpServer struct {
	base        string
	token       string
	tokenHeader string
	project     string
	thread      string
	role        string // standard | studio
	client      *http.Client
}

func runMCP(args []string) error {
	fs := flag.NewFlagSet("mcp-serve", flag.ContinueOnError)
	server := fs.String("server", "http://127.0.0.1:17890", "节点地址")
	token := fs.String("token", "", "访问令牌")
	project := fs.String("project", "", "项目 ID")
	thread := fs.String("thread", "", "会话 ID")
	role := fs.String("role", "", "会话角色（standard | studio）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *project == "" || *thread == "" {
		return fmt.Errorf("mcp-serve 需要 --project 和 --thread")
	}
	r := strings.TrimSpace(*role)
	if r == "" {
		if *project == "prj_studio_hq" {
			r = "studio"
		} else {
			r = "standard"
		}
	}
	tok := strings.TrimSpace(*token)
	if tok == "" {
		tok = strings.TrimSpace(os.Getenv("AGU_MCP_TOKEN"))
	}
	hdr := strings.TrimSpace(os.Getenv("AGU_MCP_HEADER"))
	if hdr == "" {
		hdr = "X-AGU-Token"
	}
	s := &mcpServer{
		base:        strings.TrimRight(*server, "/"),
		token:       tok,
		tokenHeader: hdr,
		project:     *project,
		thread:      *thread,
		role:        r,
		client:      &http.Client{Timeout: 60 * time.Second},
	}
	return s.serve(os.Stdin, os.Stdout)
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResult struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func (s *mcpServer) serve(in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	writer := bufio.NewWriter(out)
	defer writer.Flush()
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			continue
		}
		if len(req.ID) == 0 {
			continue
		}
		resp := rpcResult{JSONRPC: "2.0", ID: req.ID}
		switch req.Method {
		case "initialize":
			var p struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(req.Params, &p)
			ver := p.ProtocolVersion
			if ver == "" {
				ver = "2024-11-05"
			}
			resp.Result = map[string]any{
				"protocolVersion": ver,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "agu", "version": "2.0.0"},
			}
		case "tools/list":
			resp.Result = map[string]any{"tools": s.tools()}
		case "tools/call":
			name, args, err := parseCall(req.Params)
			if err != nil {
				resp.Error = &rpcError{Code: -32602, Message: err.Error()}
				break
			}
			text, isErr := s.call(name, args)
			resp.Result = map[string]any{
				"content": []map[string]string{{"type": "text", "text": text}},
				"isError": isErr,
			}
		default:
			resp.Error = &rpcError{Code: -32601, Message: "unknown method " + req.Method}
		}
		data, err := json.Marshal(resp)
		if err != nil {
			continue
		}
		writer.Write(data)
		writer.WriteByte('\n')
		writer.Flush()
	}
	return scanner.Err()
}

func parseCall(params json.RawMessage) (string, json.RawMessage, error) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return "", nil, err
	}
	if p.Name == "" {
		return "", nil, fmt.Errorf("缺少工具名")
	}
	if len(p.Arguments) == 0 {
		p.Arguments = json.RawMessage("{}")
	}
	return p.Name, p.Arguments, nil
}

func (s *mcpServer) tools() []map[string]any {
	tool := func(name, desc, schema string) map[string]any {
		return map[string]any{
			"name": name, "description": desc,
			"inputSchema": json.RawMessage(schema),
		}
	}
	list := []map[string]any{
		tool("agu_search_memory", "搜索项目长期记忆（自动包含继承的工作室全局公共记忆，全局条目以 global: 前缀返回）。",
			`{"type":"object","properties":{"query":{"type":"string"}},"required":["query"]}`),
		tool("agu_read_memory", "读取指定 path 的记忆全文（传入 global:<path> 可直接读取工作室全局公共记忆）。",
			`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`),
		tool("agu_search_history", "搜索项目全部会话的历史消息与用户原话。",
			`{"type":"object","properties":{"query":{"type":"string"}},"required":["query"]}`),
		tool("agu_publish_artifact", "上传单个本地文件到工作台（支持 HTML 试玩包、PNG/JPG/WebP 图片、MP3/WAV 音频、MP4 视频、Markdown、APK/ZIP 等任意单文件），自动生成局域网和公网手机都能直接预览/下载的访问链接；也兼容直接传 content 内联发布文本。凡是要发给用户查看、试玩或下载的文件，直接传 file_path 上传并引用返回的链接，不要只发本地磁盘路径。",
			`{"type":"object","properties":{"file_path":{"type":"string","description":"推荐：要上传的本地单文件路径（项目内相对路径或绝对路径，如 dist/play.html、concepts/hero.png、build/app.apk）"},"name":{"type":"string","description":"可选显示文件名（留空自动取原文件名；同名覆盖升级版本号）"},"kind":{"type":"string","enum":["html","markdown","image","audio","video","file","diff"],"description":"可选（留空按文件后缀自动识别）"},"content":{"type":"string","description":"可选：不传 file_path 时可直接内联发布文本/Markdown 内容"}}}`),
	}
	list = append(list,
		tool("agu_write_memory", "沉淀跨任务有价值的决策、规范、用户偏好或踩坑记录。默认写入当前项目；仅当用户明确要求记入全局/公共记忆时传 scope=global。",
			`{"type":"object","properties":{"path":{"type":"string"},"title":{"type":"string"},"applies_when":{"type":"string"},"body":{"type":"string"},"pinned":{"type":"boolean"},"scope":{"type":"string","enum":["project","global"]}},"required":["path","title","body"]}`),
	)
	if s.role == "standard" || s.role == "studio" {
		list = append(list,
			tool("agu_ask_user", "仅在遇到真正的大方向或破坏性分叉时，在工作台生成 2-4 个选项的决定卡并暂停等用户拍板；日常小细节请直接自主决策，勿滥用。",
				`{"type":"object","properties":{"question":{"type":"string"},"options":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"},"label":{"type":"string"},"detail":{"type":"string"}},"required":["id","label"]}}},"required":["question","options"]}`),
			tool("agu_spawn_session", "启动一个新的独立工作会话（支持在当前项目内拆分并行子任务，传 mode=verify 可拉起只读验收；工作室总控会话可传 project_id 跨项目启动会话）。",
				`{"type":"object","properties":{"title":{"type":"string","description":"简短会话标题"},"task":{"type":"string","description":"完整清晰的任务指令与验收标准"},"project_id":{"type":"string","description":"目标项目 ID（仅工作室总控会话可指定其他项目，默认当前项目）"},"mode":{"type":"string","enum":["work","readonly","verify"],"description":"默认 work"},"model":{"type":"string","description":"可选模型覆写"}},"required":["title","task"]}`),
			tool("agu_list_sessions", "列出当前项目（或工作室总控指定 project_id）下的工作会话列表与状态。",
				`{"type":"object","properties":{"project_id":{"type":"string","description":"目标项目 ID（默认当前项目）"},"include_resolved":{"type":"boolean","description":"是否包含已归档会话"}}}`),
			tool("agu_inspect_session", "查看指定工作会话（thread_id）的实时状态、待办进度与最近回复内容。",
				`{"type":"object","properties":{"thread_id":{"type":"string","description":"会话 ID"}},"required":["thread_id"]}`),
			tool("agu_send_session_message", "向已有工作会话（传 thread_id）发送跟进指令；或传 project_id（不传 thread_id）直接向该项目协调器发消息沟通。",
				`{"type":"object","properties":{"thread_id":{"type":"string","description":"目标工作会话 ID（与 project_id 二选一）"},"project_id":{"type":"string","description":"目标项目 ID（当不传 thread_id 时直接发给该项目协调器）"},"message":{"type":"string","description":"发送的消息/指令正文"},"interrupt":{"type":"boolean","description":"是否打断目标会话当前轮次立即切换方向"}},"required":["message"]}`),
		)
	}
	if s.role == "studio" || s.project == "prj_studio_hq" {
		list = append(list,
			tool("agu_list_projects", "列出工作室所有项目及其目录与活跃状态。",
				`{"type":"object","properties":{}}`),
			tool("agu_create_project", "在 AGU 工作台中注册一个新项目（如目录尚未创建可设 create_dir=true）。",
				`{"type":"object","properties":{"name":{"type":"string"},"root":{"type":"string"},"goal":{"type":"string"},"instructions":{"type":"string"},"create_dir":{"type":"boolean"},"inherit_global_memory":{"type":"boolean"}},"required":["name","root"]}`),
		)
	}
	return list
}

func (s *mcpServer) call(name string, args json.RawMessage) (string, bool) {
	switch name {
	case "agu_search_memory":
		var in struct {
			Query string `json:"query"`
		}
		_ = json.Unmarshal(args, &in)
		var hits []struct {
			Path        string `json:"path"`
			Title       string `json:"title"`
			AppliesWhen string `json:"appliesWhen"`
			Body        string `json:"body"`
			Pinned      bool   `json:"pinned"`
		}
		if err := s.getJSON(fmt.Sprintf("/api/projects/%s/search/memory?q=%s", s.project, url.QueryEscape(in.Query)), &hits); err != nil {
			return err.Error(), true
		}
		if len(hits) == 0 {
			return "没有找到相关记忆。", false
		}
		var b strings.Builder
		for _, h := range hits {
			mark := ""
			if h.Pinned {
				mark = " [常驻]"
			}
			fmt.Fprintf(&b, "- %s：%s%s（适用：%s）\n  %s\n", h.Path, h.Title, mark, h.AppliesWhen, clipText(h.Body, 240))
		}
		return b.String(), false

	case "agu_read_memory":
		var in struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal(args, &in)
		var res struct {
			Memory struct {
				Title       string `json:"title"`
				AppliesWhen string `json:"appliesWhen"`
				Version     int    `json:"currentVersion"`
			} `json:"memory"`
			Body string `json:"body"`
		}
		if err := s.getJSON(fmt.Sprintf("/api/projects/%s/memories/body?path=%s", s.project, url.QueryEscape(in.Path)), &res); err != nil {
			return err.Error(), true
		}
		return fmt.Sprintf("# %s (v%d)\n适用：%s\n\n%s", res.Memory.Title, res.Memory.Version, res.Memory.AppliesWhen, res.Body), false

	case "agu_write_memory":
		var in struct {
			Path        string `json:"path"`
			Title       string `json:"title"`
			AppliesWhen string `json:"applies_when"`
			Body        string `json:"body"`
			Pinned      bool   `json:"pinned"`
			Scope       string `json:"scope"`
		}
		_ = json.Unmarshal(args, &in)
		if strings.EqualFold(strings.TrimSpace(in.Scope), "global") && s.role != "studio" && s.project != "prj_studio_hq" {
			return "仅工作室总控会话可写入全局公共记忆。", true
		}
		payload, _ := json.Marshal(map[string]any{
			"path": in.Path, "title": in.Title, "appliesWhen": in.AppliesWhen,
			"body": in.Body, "pinned": in.Pinned, "scope": in.Scope,
			"source": "ai", "sources": []string{s.thread},
		})
		var res map[string]any
		if err := s.postJSON(fmt.Sprintf("/api/projects/%s/memories", s.project), payload, &res); err != nil {
			return err.Error(), true
		}
		if strings.EqualFold(strings.TrimSpace(in.Scope), "global") || s.project == "prj_studio_hq" {
			return "已写入工作室全局公共记忆：global:" + in.Path, false
		}
		return "已写入项目记忆：" + in.Path, false

	case "agu_list_projects":
		if s.role != "studio" && s.project != "prj_studio_hq" {
			return "仅工作室总控会话可列出全部项目。", true
		}
		var res struct {
			Projects []struct {
				ID           string `json:"id"`
				Name         string `json:"name"`
				Root         string `json:"root"`
				RunningCount int    `json:"runningCount"`
				WaitingCount int    `json:"waitingCount"`
				LatestTitle  string `json:"latestTitle"`
				LatestStatus string `json:"latestStatus"`
			} `json:"projects"`
		}
		if err := s.getJSON("/api/studio", &res); err != nil {
			return err.Error(), true
		}
		if len(res.Projects) == 0 {
			return "当前暂无业务项目。", false
		}
		var b strings.Builder
		for _, p := range res.Projects {
			fmt.Fprintf(&b, "- [%s] %s | 目录: %s | 运行中:%d 待处理:%d", p.ID, p.Name, p.Root, p.RunningCount, p.WaitingCount)
			if p.LatestTitle != "" {
				fmt.Fprintf(&b, " | 最近会话:%s (%s)", p.LatestTitle, p.LatestStatus)
			}
			b.WriteByte('\n')
		}
		return b.String(), false

	case "agu_create_project":
		if s.role != "studio" && s.project != "prj_studio_hq" {
			return "仅工作室总控会话可创建项目。", true
		}
		var in struct {
			Name                string `json:"name"`
			Root                string `json:"root"`
			Goal                string `json:"goal"`
			Instructions        string `json:"instructions"`
			CreateDir           bool   `json:"create_dir"`
			InheritGlobalMemory *bool  `json:"inherit_global_memory"`
		}
		_ = json.Unmarshal(args, &in)
		payload, _ := json.Marshal(map[string]any{
			"name":                in.Name,
			"root":                in.Root,
			"goal":                in.Goal,
			"instructions":        in.Instructions,
			"createDir":           in.CreateDir,
			"inheritGlobalMemory": in.InheritGlobalMemory,
		})
		var created struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Root string `json:"root"`
		}
		if err := s.postJSON("/api/projects", payload, &created); err != nil {
			return err.Error(), true
		}
		return fmt.Sprintf("已在 AGU 中创建项目「%s」（ID: %s，目录: %s）。", created.Name, created.ID, created.Root), false

	case "agu_search_history":
		var in struct {
			Query string `json:"query"`
		}
		_ = json.Unmarshal(args, &in)
		var msgs []struct {
			Role string `json:"role"`
			Body string `json:"body"`
			At   string `json:"at"`
		}
		if err := s.getJSON(fmt.Sprintf("/api/projects/%s/search/history?q=%s", s.project, url.QueryEscape(in.Query)), &msgs); err != nil {
			return err.Error(), true
		}
		if len(msgs) == 0 {
			return "历史消息中未命中。", false
		}
		var b strings.Builder
		for _, m := range msgs {
			fmt.Fprintf(&b, "- [%s] %s：%s\n", m.At, m.Role, clipText(strings.ReplaceAll(m.Body, "\n", " "), 200))
		}
		return b.String(), false

	case "agu_publish_artifact":
		var res struct {
			Result string `json:"result"`
		}
		if err := s.postJSON(fmt.Sprintf("/api/threads/%s/artifacts", s.thread), args, &res); err != nil {
			return err.Error(), true
		}
		return res.Result, false

	case "agu_ask_user":
		var in struct {
			Question string `json:"question"`
			Options  []struct {
				ID     string `json:"id"`
				Label  string `json:"label"`
				Detail string `json:"detail"`
			} `json:"options"`
		}
		_ = json.Unmarshal(args, &in)
		if len(in.Options) < 2 {
			return "至少需要两个选项。", true
		}
		payload, _ := json.Marshal(in)
		var dec struct {
			ID string `json:"id"`
		}
		if err := s.postJSON(fmt.Sprintf("/api/threads/%s/ask", s.thread), payload, &dec); err != nil {
			return err.Error(), true
		}
		return "决定卡已创建并展示给用户。请结束本轮并等待用户拍板，用户选择后 AGU 会自动恢复会话。", false

	case "agu_spawn_session":
		if s.role != "standard" && s.role != "studio" {
			return "当前会话角色不允许派生新工作会话。", true
		}
		var in struct {
			Title     string `json:"title"`
			Task      string `json:"task"`
			ProjectID string `json:"project_id"`
			Mode      string `json:"mode"`
			Model     string `json:"model"`
		}
		_ = json.Unmarshal(args, &in)
		target, err := s.resolveTargetProject(in.ProjectID)
		if err != nil {
			return err.Error(), true
		}
		payload, _ := json.Marshal(map[string]any{
			"title": in.Title,
			"task":  in.Task,
			"mode":  in.Mode,
			"model": in.Model,
		})
		var th struct {
			ID        string `json:"id"`
			ProjectID string `json:"projectId"`
			Title     string `json:"title"`
			Mode      string `json:"mode"`
			Status    string `json:"status"`
		}
		if err := s.postJSON(fmt.Sprintf("/api/projects/%s/threads", target), payload, &th); err != nil {
			return err.Error(), true
		}
		return fmt.Sprintf("已在项目 %s 启动工作会话 %s「%s」（模式：%s，状态：%s）。可用 agu_inspect_session 追踪进度或 agu_send_session_message 后续沟通。", th.ProjectID, th.ID, th.Title, th.Mode, th.Status), false

	case "agu_list_sessions":
		if s.role != "standard" && s.role != "studio" {
			return "当前会话角色不允许列出会话列表。", true
		}
		var in struct {
			ProjectID       string `json:"project_id"`
			IncludeResolved bool   `json:"include_resolved"`
		}
		_ = json.Unmarshal(args, &in)
		target, err := s.resolveTargetProject(in.ProjectID)
		if err != nil {
			return err.Error(), true
		}
		q := ""
		if in.IncludeResolved {
			q = "?includeResolved=1"
		}
		var threads []struct {
			ID         string `json:"id"`
			Title      string `json:"title"`
			Mode       string `json:"mode"`
			Status     string `json:"status"`
			Resolution string `json:"resolution"`
			UpdatedAt  string `json:"updatedAt"`
		}
		if err := s.getJSON(fmt.Sprintf("/api/projects/%s/threads%s", target, q), &threads); err != nil {
			return err.Error(), true
		}
		if len(threads) == 0 {
			return "该项目下暂无符合条件的工作会话。", false
		}
		var b strings.Builder
		for _, th := range threads {
			fmt.Fprintf(&b, "- [%s] %s | 模式:%s | 状态:%s | 归档:%s | 更新:%s\n", th.ID, th.Title, th.Mode, th.Status, th.Resolution, th.UpdatedAt)
		}
		return b.String(), false

	case "agu_inspect_session":
		if s.role != "standard" && s.role != "studio" {
			return "当前会话角色不允许查看其他会话详情。", true
		}
		var in struct {
			ThreadID string `json:"thread_id"`
		}
		_ = json.Unmarshal(args, &in)
		if strings.TrimSpace(in.ThreadID) == "" {
			return "缺少 thread_id。", true
		}
		var res struct {
			Thread struct {
				ID        string `json:"id"`
				ProjectID string `json:"projectId"`
				Title     string `json:"title"`
				Mode      string `json:"mode"`
				Status    string `json:"status"`
			} `json:"thread"`
			Todos []struct {
				Text   string `json:"text"`
				Status string `json:"status"`
			} `json:"todos"`
			Messages []struct {
				Role string `json:"role"`
				Kind string `json:"kind"`
				Body string `json:"body"`
				At   string `json:"at"`
			} `json:"messages"`
		}
		if err := s.getJSON(fmt.Sprintf("/api/threads/%s", url.PathEscape(strings.TrimSpace(in.ThreadID))), &res); err != nil {
			return err.Error(), true
		}
		if s.project != "prj_studio_hq" && res.Thread.ProjectID != s.project {
			return "无权跨项目查看其他项目的会话详情。", true
		}
		var b strings.Builder
		fmt.Fprintf(&b, "会话 %s「%s」（项目：%s | 模式：%s | 状态：%s）\n", res.Thread.ID, res.Thread.Title, res.Thread.ProjectID, res.Thread.Mode, res.Thread.Status)
		if len(res.Todos) > 0 {
			b.WriteString("待办进度：\n")
			for _, td := range res.Todos {
				fmt.Fprintf(&b, "- [%s] %s\n", td.Status, td.Text)
			}
		}
		start := 0
		if len(res.Messages) > 4 {
			start = len(res.Messages) - 4
		}
		if len(res.Messages) > 0 {
			b.WriteString("最近消息：\n")
			for _, m := range res.Messages[start:] {
				fmt.Fprintf(&b, "- [%s/%s] %s\n", m.Role, m.Kind, clipText(strings.ReplaceAll(m.Body, "\n", " "), 360))
			}
		}
		return b.String(), false

	case "agu_send_session_message":
		if s.role != "standard" && s.role != "studio" {
			return "当前会话角色不允许向其他会话发消息。", true
		}
		var in struct {
			ThreadID  string `json:"thread_id"`
			ProjectID string `json:"project_id"`
			Message   string `json:"message"`
			Interrupt bool   `json:"interrupt"`
		}
		_ = json.Unmarshal(args, &in)
		if strings.TrimSpace(in.Message) == "" {
			return "message 不能为空。", true
		}
		if tid := strings.TrimSpace(in.ThreadID); tid != "" {
			if s.project != "prj_studio_hq" {
				var check struct {
					Thread struct {
						ProjectID string `json:"projectId"`
					} `json:"thread"`
				}
				if err := s.getJSON(fmt.Sprintf("/api/threads/%s", url.PathEscape(tid)), &check); err != nil {
					return err.Error(), true
				}
				if check.Thread.ProjectID != s.project {
					return "无权跨项目向其他项目的会话发消息。", true
				}
			}
			payload, _ := json.Marshal(map[string]any{
				"content":   in.Message,
				"interrupt": in.Interrupt,
			})
			var res map[string]any
			if err := s.postJSON(fmt.Sprintf("/api/threads/%s/messages", url.PathEscape(tid)), payload, &res); err != nil {
				return err.Error(), true
			}
			return fmt.Sprintf("已向工作会话 %s 发送消息（interrupt=%v）。", tid, in.Interrupt), false
		}
		target, err := s.resolveTargetProject(in.ProjectID)
		if err != nil {
			return err.Error(), true
		}
		payload, _ := json.Marshal(map[string]any{"content": in.Message})
		var res map[string]any
		if err := s.postJSON(fmt.Sprintf("/api/projects/%s/messages", target), payload, &res); err != nil {
			return err.Error(), true
		}
		return fmt.Sprintf("已向项目 %s 的协调器（管家）发送消息。", target), false
	}
	return "未知工具：" + name, true
}

func (s *mcpServer) resolveTargetProject(requested string) (string, error) {
	req := strings.TrimSpace(requested)
	if req == "" || req == s.project {
		return s.project, nil
	}
	if s.project == "prj_studio_hq" {
		return req, nil
	}
	return "", fmt.Errorf("仅工作室总控会话可跨项目指定其他 project_id（当前项目：%s）", s.project)
}

func (s *mcpServer) getJSON(path string, out any) error {
	req, err := http.NewRequest("GET", s.base+path, nil)
	if err != nil {
		return err
	}
	if s.token != "" {
		hdr := s.tokenHeader
		if hdr == "" {
			hdr = "X-AGU-Token"
		}
		req.Header.Set(hdr, s.token)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if res.StatusCode >= 400 {
		return fmt.Errorf("节点返回 %d: %s", res.StatusCode, clipText(string(data), 200))
	}
	return json.Unmarshal(data, out)
}

func (s *mcpServer) postJSON(path string, body []byte, out any) error {
	req, err := http.NewRequest("POST", s.base+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if s.token != "" {
		hdr := s.tokenHeader
		if hdr == "" {
			hdr = "X-AGU-Token"
		}
		req.Header.Set(hdr, s.token)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if res.StatusCode >= 400 {
		return fmt.Errorf("节点返回 %d: %s", res.StatusCode, clipText(string(data), 200))
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

func clipText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
