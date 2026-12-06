<div align="center">

# AGU · Antigravity Ultra

**给 Antigravity (`agy`) / Claude Code (`claude`) / Gemini CLI 加上一个「多机多引擎、秒查进度、自动找会话、一键并行派活」的协调器工作台**

[English](./README.md) · [简体中文](./README.zh-CN.md)

[![Go](https://img.shields.io/badge/Go-1.27+-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![React](https://img.shields.io/badge/React-19-61DAFB?logo=react&logoColor=black)](https://react.dev/)
[![SQLite](https://img.shields.io/badge/SQLite-Pure_Go-003B57?logo=sqlite&logoColor=white)](https://sqlite.org/)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](./LICENSE)

</div>

---

## 为什么做 AGU？（和直接用 Codex / 反重力有什么区别）

用过 **Codex、Antigravity、Claude Code** 深度写项目的人，大概率都遇到过同一个瓶颈：
**瓶颈往往不是 AI 写不动代码，而是你自己被迫当起了“人工调度员”。**

- 想接着昨天改到一半的模块继续调？得翻一长串历史记录找是哪个会话；懒得找直接开新窗口，AI 又得重新摸半天代码。
- 手头一个会话正在改代码、跑测试，你脑子里突然又冒出两三个互不干扰的想法？只能手动开新标签页、重新交代背景，然后来回切窗口盯进度。
- 后台哪个干完了、哪个卡在需要你拍板的分叉点，全靠自己一个个点进去翻。
- 一旦同时推进好几个项目，或者出门想用手机看一眼进度和试玩效果，就更散、更乱。

**AGU 最核心、用起来最舒服的地方，就是在这些重型干活会话前面，多加了一层极轻的「协调器（管家）」。**

你以后基本只需要对着左侧**同一个主对话框**随口说话，找会话、转消息、拆并行、追进度全交给它：

| 常见场景 | 直接用 Codex / 反重力 | 用 AGU（带协调器） |
| :--- | :--- | :--- |
| **接着昨天的活继续改** | 自己翻十几个历史窗口找；找不到开新窗，上下文断档 | 主框里直接说，协调器秒扫项目记忆和会话状态，**自动转发到对应旧会话**继续干 |
| **脑子里一次冒出 3 个活** | 手动开 3 个窗口、一个个交代背景、自己管并发 | 一句话全丢给主框，协调器**同轮拆出多个后台会话并行推进**，不卡当前思路 |
| **顺口问一句当前进度** | 启动重型 Agent 现查代码和日志，等半天 | 协调器看着自动记好的记忆和会话脉搏，**几秒直接大白话答你** |
| **盯后台跑完没** | 来回切标签页刷新，卡在确认环节半小时都不知道 | 哪个会话做完或等你拍板，协调器**主动用 1~4 句大白话来汇报**，自带直达链接 |
| **多项目 + 手机出门跟进** | 各项目隔离，AI 还老发打不开的 `127.0.0.1` 或本地路径 | **工作室总控**统一调度多项目 + 全局记忆；成果单文件上传，手机公网点开就能看 |

---

## 工作方式一眼看懂

```mermaid
flowchart LR
  You["你（桌面 / 手机浏览器）<br/>只管在主对话框里随口说话"] <--> Coord["轻量协调器（管家）<br/>秒查记忆与会话状态 · 自动找旧会话或并行派活"]
  Coord -->|"简单问进度 / 记偏好"| You
  Coord -->|"同主题续聊 → 自动转发"| Old["已有工作会话<br/>（无缝保留原上下文）"]
  Coord -->|"新需求 / 多任务 → 同轮并行"| New["多个跨机后台工作会话<br/>（原汁原味 agy / claude / gemini-cli）"]
  Old & New -->|"干完活 / 需拍板 / 出了新文件"| Coord
  Old & New -->|"结束后自动记账"| Mem["项目主题记忆 + 全局记忆<br/>（下次找会话、开新活都秒懂背景）"]
  Mem -.-> Coord
```

---

## 围绕“省心提效”的几个顺手能力

### 1. 协调器：快速查找、精准转发、干完主动汇报
- **自动复用旧会话**：问到或要改之前做过的模块时，协调器会自动定位未归档的老会话（哪怕上一轮已经完成），直接把你的原话（必要时顺手补 1~2 句上下文）转过去，**绝不替干活会话瞎写 1/2/3 步骤限制 AI 智商**。
- **一句话并行派活**：一句话里带两三件互不干扰的事，协调器一轮就能同时拉起多个工作会话并发推进。
- **做完主动用大白话找你**：后台任何会话完成、等你选方案、或产出新试玩页/截图，协调器立刻在主对话框里简短汇报，并自动把会话标题变成可点击跳转链接。

### 2. 「工作室总控（Studio HQ）」：跨项目统一调度 + 全局公共记忆
- 同时推进多个项目时，不用挨个切进去问——在总控里一句话就能盘点全部项目做到哪了、一键批量新建多个项目，或顺手给某个指定项目派单。
- **全局公共记忆**：在一个项目里踩过的坑、定好的通用规范，写进工作室全局记忆后，所有开启继承的项目每次开工都会自动生效。

### 3. 后台干活依然是原汁原味的 `agy` / `claude` / `gemini-cli`（不额外花 API 钱）
- 默认直接调用你本机已登录的 **Antigravity CLI (`agy`)**、**Claude Code CLI (`claude`)** 或 **Gemini CLI (`gemini`)** 订阅额度（**0 API Key**），也支持切换到 Google GenAI Go SDK 或零费用离线 `--mock` 演示模式。
- **原生指令零干扰直通**：直接输入 `/goal`、`/boost`、`/teamwork`、`/swarm`、`/plan`、`/grill-me`、`/compact`，原样透传给底层 `agy` 执行。
- **防冲突与兜底**：高风险改动可一键开独立 `git worktree` 隔离，做完可视化看 Diff 一键合并或丢弃；也可以随时一键拉起严格只读的「验收会话」帮忙跑构建和核查。
- **不卡桌面**：Windows 下自动把后台干活进程放入 Job Object 并设为低于正常 CPU 优先级，一边跑构建/浏览器测试一边用电脑依然顺手。

### 4. 自动记忆记账，越用越顺手
- 每次工作会话干完活，后台自动提炼这次改了什么、涉及哪些核心文件、执行节点与引擎来源（`[节点: ... | 引擎: ...]`）、合了没、还剩什么尾巴，更新到项目记忆里（只读/验收会话会自动跳过，不污染记忆）。
- 以后不管是协调器找旧会话，还是新会话接手老模块，都不用你反复重新解释一遍前情提要。

### 5. 多机多引擎远程协作（`agu agent`）+ 手机异地随时看效果
- **单中心调度多台电脑（`agu agent`）**：主电脑跑一个 AGU 中心服务，其他 Windows / Linux / macOS 电脑只需一行 `agu agent --server ... --token ...` 建立反向 WebSocket 长连接（子机无需公网 IP 或开入站端口）。在项目设置里配好「多机目录映射」后，即可在新建或切换会话时任意挑选 `本机 · agy`、`测试机B · claude` 等组合，或在协调器里直接口头指派。
- **单文件成果直接上传预览**：AI 做完离线试玩 HTML、截图、音视频、PDF 或 APK，直接传文件路径上传到工作台，局域网和公网手机点开链接就能直接预览或下载，不再给你甩打不开的 `127.0.0.1` 或本地磁盘路径。

### 6. 透明可改的系统提示词 & 多人协作
- 在「设置 → 系统提示词」里可以直观看到每个角色收到的完整提示词，按你的习惯随手精简或定制，改完即刻热生效。
- 支持局域网令牌直连（`--lan`），也支持一键开启多人账号登录、一次性邀请链接和项目级权限管理，配合 Cloudflare Tunnel / frp+Caddy / OpenSSH 反向隧道即可安全公网访问。

---

## 3 分钟快速跑起来

### 依赖准备
- **Go 1.27+**（内置纯 Go 版 SQLite `modernc.org/sqlite`，无需安装 C 编译器 / CGO）
- **Node.js 20+**
- **AI 后端任选其一**：
  - 本机已登录 **Antigravity CLI (`agy`)** *（默认推荐，用你现有订阅，无需 API Key）*
  - 本机已登录 **Claude Code CLI (`claude`)** *（直接复用本地 Claude Code 登录态与订阅）*
  - 本机已登录 **Gemini CLI (`gemini`)** *（OAuth 订阅或 `GEMINI_API_KEY`）*
  - 配置 `GEMINI_API_KEY` 并在设置页切换为 **Gemini Go SDK**
  - 或直接用 `--mock` 本地离线体验（零费用、无需任何 CLI 或 Key）

### 编译

```bash
# 1. 构建前端
cd apps/web
npm install
npm run build
cd ../..

# 2. 编译单个 Go 二进制
# Linux / macOS
go build -o bin/agu ./cmd/agu

# Windows (PowerShell)
go build -o bin\agu.exe ./cmd/agu
```

### 启动

```bash
# 默认：仅本机访问（http://127.0.0.1:17890）
./bin/agu serve

# 局域网 / 手机访问（首次自动生成访问令牌）
./bin/agu serve --lan --data-dir .local

# 离线零费用体验模式
./bin/agu serve --mock

# 将另一台 Windows / Linux 电脑作为远程执行节点接入中心（令牌在「设置 → 节点管理」中生成）
./bin/agu agent --server http://<中心机IP>:17890 --token <agu_node_token> --name "测试机B"
```

浏览器打开 `http://127.0.0.1:17890` 即可使用。所有运行数据（数据库、配置、上传与成果文件）默认保存在 `.local/` 目录。

---

## 附带命令行（CLI）

除了 Web 界面，AGU 也自带命令行客户端：

```bash
agu status
agu projects
agu create  --name "项目名称" --root /path/to/repo [--goal "阶段目标"]
agu chat    --project <id> --message "..."                              # 发给协调器
agu task    --project <id> --message "..." [--mode work|readonly|verify] [--isolated]
agu threads --project <id> [--all]
agu show    --thread <id>
agu verify  --thread <id> [--criteria "重点验收标准"]
agu merge|discard|cancel|retry|resolve|reopen --thread <id>
```

---

## 公网 HTTPS 远程访问（手机出门也能用）

AGU 跑在你自己的开发机上（直接挨着代码仓库和显卡），配合轻量隧道就能安全挂上自己的域名：

- **方案一 · Cloudflare Tunnel（不用买 VPS、零公网 IP）**：见 [`deploy/cloudflare-tunnel/README.md`](./deploy/cloudflare-tunnel/README.md)
- **方案二 · VPS + frp + Caddy（国内低延迟直连 HTTPS）**：见 [`deploy/vps-frp-caddy/README.md`](./deploy/vps-frp-caddy/README.md)
- **方案三 · Windows 内置 OpenSSH 反向隧道脚本**：在 `~/.ssh/config` 配好中转别名（默认 `agu-relay`）后，直接用 [`scripts/start-agu-detached.ps1`](./scripts/start-agu-detached.ps1) / [`scripts/stop-agu.ps1`](./scripts/stop-agu.ps1) 一键后台启停。

> **安全提醒**：挂公网前，请先在工作台左下角点 **「开启多人权限」** 创建管理员账号，避免裸奔访问。

---

## 目录结构

```text
cmd/agu/                 命令行入口、HTTP/WS 服务启动、远程节点（agent）与内置 MCP 服务（mcp-serve）
internal/domain/         核心数据模型（项目 / 节点 / 会话 / 活动流 / 权限 / 决定卡 / Diff）
internal/config/         配置与可热重载的系统提示词管理
internal/storage/        纯 Go SQLite 表结构、迁移、节点与目录映射、事件流、账号鉴权、记忆与成果存储
internal/providers/      Antigravity CLI (agy)、Claude Code CLI (claude)、Gemini CLI、Gemini Go SDK 与 Mock 适配
internal/acp/            ACP JSON-RPC 2.0 客户端（流式推送、双向权限、子进程优先级）
internal/executor/       统一的本地/远端 CLI 执行器（agy / claude / gemini-cli）
internal/nodes/          反向 WebSocket 节点调度中心（NodeHub）与远程节点守护（agu agent）
internal/agent/          协调器路由、多节点会话运行时、Worktree Diff/合并、记忆沉淀整理
internal/api/            HTTP + SSE + WS 接口、节点令牌最小权限鉴权、成果流式预览下载、多人权限与隔离预览服务
internal/bus/            进程内实时事件总线
apps/web/                React 19 + TypeScript + Tailwind CSS v4 桌面/手机工作台
deploy/                  Cloudflare Tunnel 与 VPS (frp + Caddy) 部署示例
scripts/                 Windows 独立后台启动与 OpenSSH 反向隧道守护脚本
```

---

## 测试

```bash
go test -count=1 ./...
cd apps/web && npm run build
```

---

## 开源协议

基于 [MIT License](./LICENSE) 开源。
