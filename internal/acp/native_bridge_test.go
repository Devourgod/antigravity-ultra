package acp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNativeToolBridgeUpdateStepsAndFocus(t *testing.T) {
	var plans [][]PlanEntry
	var focuses []string
	var tools []ToolUpdate

	c := &Client{
		handler: Handler{
			OnPlan: func(entries []PlanEntry) {
				plans = append(plans, entries)
			},
			OnFocus: func(text string) {
				focuses = append(focuses, text)
			},
			OnToolUpdate: func(u ToolUpdate) {
				tools = append(tools, u)
			},
		},
	}

	// 1. Native `Run update_steps` with >400-char steps list -> routed to OnPlan and suppressed from OnToolUpdate
	stepsPayload := map[string]any{
		"sessionId": "s1",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "tc_steps_1",
			"title":         "Run update_steps",
			"kind":          "execute",
			"status":        "in_progress",
			"rawInput": map[string]any{
				"steps": []map[string]string{
					{"status": "done", "title": "步骤一：完成基础场景与体素着色器排查，确认没有额外的光照溢出问题"},
					{"status": "done", "title": "步骤二：重构屋顶海风菜园全部交互与动画循环并补充完整单元测试覆盖"},
					{"status": "skipped", "title": "步骤三：跳过无需变更的旧存档迁移脚本"},
					{"status": "in_progress", "title": "步骤四：运行全量构建、Playwright 浏览器截图验证并检查控制台报错"},
					{"status": "pending", "title": "步骤五：提交分支代码并创建 PR 附上本地试玩链接"},
				},
			},
		},
	}
	b, _ := json.Marshal(stepsPayload)
	c.handleSessionUpdate(b)

	// Follow-up completion update for the same update_steps toolCallId (no rawInput) must also be suppressed
	stepsDone := map[string]any{
		"sessionId": "s1",
		"update": map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "tc_steps_1",
			"title":         "",
			"status":        "completed",
		},
	}
	bDone, _ := json.Marshal(stepsDone)
	c.handleSessionUpdate(bDone)

	if len(plans) != 1 || len(plans[0]) != 5 {
		t.Fatalf("expected 1 plan with 5 untruncated entries, got %+v", plans)
	}
	if plans[0][0].Status != "completed" || plans[0][2].Status != "completed" || plans[0][3].Status != "in_progress" || plans[0][4].Status != "pending" {
		t.Fatalf("unexpected status mapping: %+v", plans[0])
	}
	if len(tools) != 0 {
		t.Fatalf("expected update_steps suppressed from OnToolUpdate, got %+v", tools)
	}

	// 2. Native `update_focus` -> OnFocus and suppressed from OnToolUpdate
	focusMsg, _ := json.Marshal(map[string]any{
		"sessionId": "s1",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "tc_focus_1",
			"title":         "Run update_focus",
			"status":        "in_progress",
			"rawInput":      map[string]any{"focus": "正在对比三套体素渲染管线"},
		},
	})
	c.handleSessionUpdate(focusMsg)
	if len(focuses) != 1 || focuses[0] != "正在对比三套体素渲染管线" {
		t.Fatalf("unexpected focus: %+v", focuses)
	}
	if len(tools) != 0 {
		t.Fatalf("expected update_focus suppressed from OnToolUpdate, got %+v", tools)
	}

	// 3. Native `invoke_subagent` (image-generator without Role) -> OnFocus + still forwarded to OnToolUpdate
	subMsg, _ := json.Marshal(map[string]any{
		"sessionId": "s1",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "tc_sub_1",
			"title":         "Run invoke_subagent",
			"status":        "in_progress",
			"rawInput": map[string]any{
				"TypeName": "image-generator",
				"Prompt":   "Generate voxel art sheet",
			},
		},
	})
	c.handleSessionUpdate(subMsg)
	if len(focuses) != 2 || focuses[1] != "启动子代理：图像生成" {
		t.Fatalf("expected image-generator focus, got %+v", focuses)
	}
	if len(tools) != 1 {
		t.Fatalf("expected invoke_subagent still forwarded to OnToolUpdate, got %d", len(tools))
	}

	// 4. Native `run_workflow` & `schedule` -> OnFocus
	wfMsg, _ := json.Marshal(map[string]any{
		"sessionId": "s1",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "tc_wf_1",
			"title":         "Run run_workflow",
			"status":        "in_progress",
			"rawInput":      map[string]any{"Description": "并行跑 4 套 Playwright 回归测试"},
		},
	})
	c.handleSessionUpdate(wfMsg)

	schedMsg, _ := json.Marshal(map[string]any{
		"sessionId": "s1",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "tc_sc_1",
			"title":         "Run schedule",
			"status":        "in_progress",
			"rawInput":      map[string]any{"Prompt": "Check APK build completion", "DurationSeconds": 180},
		},
	})
	c.handleSessionUpdate(schedMsg)

	if len(focuses) != 4 || !strings.HasPrefix(focuses[2], "运行工作流：") || !strings.HasPrefix(focuses[3], "等待后台任务：") {
		t.Fatalf("unexpected workflow/schedule focuses: %+v", focuses)
	}
}
