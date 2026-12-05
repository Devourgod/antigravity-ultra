<div align="center">

# AGU · Antigravity Ultra

**本地优先的多会话 AI 协作工作台 —— 基于 Antigravity CLI (`agy`) 与 Gemini ACP 驱动**

[English](./README.md) · [简体中文](./README.zh-CN.md)

[![Go](https://img.shields.io/badge/Go-1.27+-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![React](https://img.shields.io/badge/React-19-61DAFB?logo=react&logoColor=black)](https://react.dev/)
[![SQLite](https://img.shields.io/badge/SQLite-Pure_Go-003B57?logo=sqlite&logoColor=white)](https://sqlite.org/)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](./LICENSE)

</div>

---

**AGU (Antigravity Ultra)** 将你的本机开发机变成一个随时随地可访问的多项目、多会话 AI 研发工作台——单二进制部署、内置 SQLite，默认直连你本机的 Antigravity (`agy`) 或 Gemini CLI 订阅（**无需额外 API Key**），桌面端、局域网手机与公网 HTTPS 均可顺畅协作。

区别于零散的终端标签页或一次性聊天框，AGU 把 **轻量管家协调器**、**可并行/可隔离的 ACP 工作会话**、**跨项目工作室总控**、**通宵值守双会话迭代（Autopilot v2）**、**自动主题记忆沉淀** 以及 **单文件成果远程预览交付** 整合进了同一套工作流。

---

## 核心架构

```mermaid
flowchart LR
  User["桌面 / 手机 Web 工作台<br/>(React 19 + SSE)"] <--> Server["AGU 服务端<br/>(Go + 纯 Go SQLite)"]
  Server <--> Coord["项目协调器 / 工作室总控<br/>(支持同轮并行多工具调用)"]
  Coord -->|dispatch / forward / verify| Sess["ACP 工作会话<br/>(agy acp / gemini --acp)"]
  Coord -->|start_autopilot| AP["通宵值守 Autopilot v2<br/>(常驻研发 + 独立体验官循环)"]
  Sess <--> MCP["内置按角色精简 MCP 服务<br/>(agu mcp-serve)"]
  AP <--> MCP
  MCP <--> DB["SQLite 持久化存储<br/>会话 · 长期记忆 · 交付成果"]
  Sess -->|会话完成触发| Scribe["记忆沉淀器 & 整理器<br/>(MEMORY.md + modules/*.md)"]
  Scribe --> DB
```

---

## 核心亮点

### 1. 轻两层协调架构与「工作室总控（Studio HQ）」
- **项目协调器（管家）**：左侧主对话框里的轻量同事——简单问题直接秒答，同主题后续自动复用已有会话（`forward`），复杂或并行需求可在同一轮同时发起多个工作会话（`dispatch`），并在后台完成后用大白话带直达链接向你汇报。
- **工作室总控（Studio HQ）**：跨项目统筹中枢，一眼看清所有项目进度，支持批量新建项目、跨项目派活、同时启动多个项目的通宵值守，以及维护全工作室共享的 **全局公共记忆**。
- **原生斜杠指令直通**：支持直接输入 `/goal`、`/boost`、`/teamwork`、`/swarm`、`/plan`、`/grill-me`、`/compact`，零包裹直达 `agy` ACP 原生自主模式。

### 2. 标准 ACP 工作会话与按角色精简 MCP
- **流式 ACP 执行器（JSON-RPC 2.0 over stdio）**：实时透出思考过程、文件读写/命令执行活动流与原生 `update_steps` 任务清单；支持按会话切换模型、运行中随时插话纠偏（打断重排）、服务重启后自动续跑。
- **按角色精简的内置 MCP（`agu mcp-serve`）**：根据会话身份（`standard` / `autopilot-build` / `autopilot-review` / `studio`）精准暴露工具，支持跨会话协同、记忆检索写入、决定卡（`agu_ask_user`）与单文件成果上传，不向模型塞无关噪音。
- **Git Worktree 隔离与独立验收（`verify`）**：高风险改动可一键在独立 `git worktree` 中进行并可视化看 Diff / 一键合并或丢弃；也可随时拉起严格只读的独立验收会话跑全量构建测试。
- **防桌面卡顿调度**：Windows 下自动为 ACP 子进程设置 `BELOW_NORMAL_PRIORITY_CLASS`，后台重构建或跑浏览器验收时不抢前台桌面手感。

### 3. 通宵值守（Autopilot v2）
- 面向数小时无人值守连续打磨（最长 24 小时）的 **常驻双会话循环**：
  - **`[值守研发]` 持续研发会话**：全周期保留完整上下文，围绕总目标与制作标准持续推进，不自动归档清空。
  - **`[值守体验]` 独立体验官（严格只读）**：定期以真实用户/玩家视角直接体验最新产物，将 4~8 句直观感受反馈回传给研发会话驱动下一轮突破。
- 可将 `reviewEvery` 设为 `0` 切为纯单会话持续研发；支持三级提示词优先级（单任务专属覆写 → 设置面板默认 → 内置默认）。

### 4. 分层主题记忆与全局公共记忆
- **自动记忆沉淀（Memory Scribe）**：工作会话结束后自动提炼真实里程碑、核心文件与待办尾巴，归并写入 `modules/*.md` 并刷新 `MEMORY.md` 总索引（自动跳过只读验收与体验官会话，避免污染记忆）。
- **记忆整理器（Memory Curator）**：索引容量逼近上限或手动触发时，自动合并同模块碎片、刷新过时状态、保持记忆高纯度。
- **工作室全局公共记忆**：通用避坑经验与置顶 `[常驻]` 规范可一键共享给所有继承全局记忆的项目，支持 `global:` 前缀跨库读取。

### 5. 单文件成果上传与异地无障碍预览
- 会话调用 `agu_publish_artifact` 直接传入单个本地文件路径 `file_path`（最大支持 256 MB，自动识别离线单文件 HTML、PNG/JPG/WebP 图片、MP3/WAV 音频、MP4/WebM 视频、PDF、Markdown、APK/ZIP 等）或内联内容。
- 后端通过 `/api/artifacts/{id}/raw` 流式提供预览与下载，前端内置图片/音视频/HTML/Markdown/PDF 预览器——局域网和公网手机点开即看，彻底告别打不开的本地路径与 `127.0.0.1` 死链。

### 6. 多端协作、多人权限与可视化提示词管理
- **现代响应式界面**：基于 React 19 + TypeScript + Tailwind CSS v4，内置 Gzip 压缩与 SSE 毫秒级实时推送，桌面端与手机端体验一致。
- **多人账号与权限体系**：支持开启多用户登录、生成一次性邀请链接与项目级权限控制（`owner` / `admin` / `member`），也支持轻量的局域网令牌模式（`--lan`）。
- **系统提示词可视化定制**：在「设置 → 系统提示词」中可直观查看各角色前后拼接的上下文，修改后热加载立即生效。

---

## 快速开始

### 环境准备
- **Go 1.27+**（使用纯 Go SQLite 驱动 `modernc.org/sqlite`，无需安装 C 编译器 / CGO）
- **Node.js 20+**
- **任选以下一种 AI 后端**：
  - **Antigravity CLI（`agy`）** *（默认推荐，直连本机订阅，0 API Key）*
  - **Gemini CLI（`@google/gemini-cli`）** *（OAuth 订阅或 `GEMINI_API_KEY`）*
  - **Google GenAI Go SDK** *（配置 `GEMINI_API_KEY` 并在设置页切换）*
  - **离线演示模式（`--mock`）** *（零费用，内置模拟协调器与 ACP 执行器）*

### 构建前后端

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

### 启动服务

```bash
# 默认：仅本机访问（http://127.0.0.1:17890）
./bin/agu serve

# 局域网 / 手机访问（首次自动生成访问令牌）
./bin/agu serve --lan --data-dir .local

# 离线零费用演示模式
./bin/agu serve --mock
```

浏览器打开 `http://127.0.0.1:17890` 即可使用。运行数据（SQLite 数据库、配置、成果与上传文件）默认存放在 `.local/` 目录中。

---

## 命令行（CLI）

AGU 同样内置了简洁的命令行客户端，可直接与运行中的服务端交互：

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

## 异地与公网 HTTPS 部署

AGU 适合运行在拥有代码仓库与独显的本机上，同时通过轻量隧道实现安全的公网 HTTPS 访问：

- **方案一 — Cloudflare Tunnel（零 VPS / 零公网 IP）**：详见 [`deploy/cloudflare-tunnel/README.md`](./deploy/cloudflare-tunnel/README.md)。
- **方案二 — 公网 VPS + frp + Caddy（低延迟直连）**：详见 [`deploy/vps-frp-caddy/README.md`](./deploy/vps-frp-caddy/README.md)。
- **方案三 — Windows 内置 OpenSSH 反向隧道与后台守护脚本**：在 `~/.ssh/config` 中配置中转主机别名（默认 `agu-relay`），即可使用 [`scripts/start-agu-detached.ps1`](./scripts/start-agu-detached.ps1) 与 [`scripts/stop-agu.ps1`](./scripts/stop-agu.ps1) 一键启停。

> **安全提示**：公网暴露前，请先在工作台左下角 **「开启多人权限」** 创建管理员账号，避免裸奔访问。

---

## 项目结构

```text
cmd/agu/                 serve / CLI 入口与 stdio MCP 桥接（mcp-serve）
internal/domain/         核心领域模型（Project / Thread / Activity / Permission / Decision / Autopilot / Diff）
internal/config/         配置与可定制系统提示词读写
internal/storage/        纯 Go SQLite 表结构、迁移、事件流、鉴权、记忆与成果存储
internal/providers/      Antigravity CLI (agy)、Gemini CLI、Google GenAI Go SDK 与 Mock 提供器
internal/acp/            ACP JSON-RPC 2.0 stdio 客户端（流式更新、权限回调、进程优先级控制）
internal/agent/          协调器、ACP 会话运行时、通宵值守 Autopilot v2、Worktree Diff/合并、记忆沉淀与整理
internal/api/            HTTP + SSE API、单文件成果流式传输、多人鉴权与预览服务
internal/bus/            进程内实时事件总线
apps/web/                Vite + React 19 + TypeScript + Tailwind CSS v4 前端工作台
deploy/                  Cloudflare Tunnel 与 VPS（frp + Caddy）部署示例配置
scripts/                 Windows 独立后台启动与 OpenSSH 反向隧道守护脚本
```

---

## 测试与验证

```bash
# 运行全部后端测试
go test -count=1 ./...

# 前端类型检查与生产构建
cd apps/web && npm run build
```

---

## 开源协议

本项目基于 [MIT License](./LICENSE) 开源。
