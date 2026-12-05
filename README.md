<div align="center">

# AGU · Antigravity Ultra

**A local-first, multi-session AI collaboration workbench powered by Antigravity CLI (`agy`) & Gemini ACP.**

[English](./README.md) · [简体中文](./README.zh-CN.md)

[![Go](https://img.shields.io/badge/Go-1.27+-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![React](https://img.shields.io/badge/React-19-61DAFB?logo=react&logoColor=black)](https://react.dev/)
[![SQLite](https://img.shields.io/badge/SQLite-Pure_Go-003B57?logo=sqlite&logoColor=white)](https://sqlite.org/)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](./LICENSE)

</div>

---

**AGU (Antigravity Ultra)** turns your local machine into a multi-project, multi-agent engineering studio accessible from desktop, LAN mobile browsers, or public HTTPS—without requiring cloud API keys when paired with your local Antigravity (`agy`) or Gemini CLI subscription.

Instead of juggling terminal tabs or losing context across chats, AGU pairs a lightweight **Coordinator** with persistent **ACP Work Sessions**, **cross-project Studio HQ**, **overnight Autopilot iteration loops**, **automated topic memory**, and **remote-friendly artifact delivery** inside a single self-hosted Go binary.

---

## Core Architecture

```mermaid
flowchart LR
  User["Desktop / Mobile Web UI<br/>(React 19 + SSE)"] <--> Server["AGU Server<br/>(Go + Pure-Go SQLite)"]
  Server <--> Coord["Coordinator / Studio HQ<br/>(Parallel Tool Router)"]
  Coord -->|dispatch / forward / verify| Sess["ACP Work Sessions<br/>(agy acp / gemini --acp)"]
  Coord -->|start_autopilot| AP["Autopilot v2<br/>(Persistent Build + Reviewer Loop)"]
  Sess <--> MCP["Built-in Role-Scoped MCP<br/>(agu mcp-serve)"]
  AP <--> MCP
  MCP <--> DB["SQLite Store<br/>Threads · Memory · Artifacts"]
  Sess -->|on complete| Scribe["Memory Scribe & Curator<br/>(MEMORY.md + modules/*.md)"]
  Scribe --> DB
```

---

## Key Features

### 1. Two-Layer Orchestration & Studio HQ
- **Project Coordinator**: A concise conversational butler in the left pane that answers quick questions directly, reuses existing threads (`forward`), or dispatches multiple parallel work sessions (`dispatch`) in a single turn.
- **Studio HQ (`工作室总控`)**: A cross-project command center that sees all your repositories at a glance, spins up new projects, dispatches cross-repo tasks, launches multi-project Autopilots, and manages **Studio Global Memory**.
- **Native Slash Command Passthrough**: Type `/goal`, `/boost`, `/teamwork`, `/swarm`, `/plan`, `/grill-me`, or `/compact` directly to trigger native `agy` ACP workflows without prompt wrapper interference.

### 2. Persistent ACP Work Sessions
- **Standard ACP (JSON-RPC 2.0 over stdio)**: Streams live thinking, file reads/edits, shell commands, and `update_steps` plans with per-session model selection and mid-turn steering/interruption.
- **Role-Scoped Built-in MCP (`agu mcp-serve`)**: Exposes only the tools relevant to each session role (`standard`, `autopilot-build`, `autopilot-review`, `studio`)—keeping tool schemas crisp and avoiding prompt bloat.
- **Git Worktree Isolation & Independent Verify**: Optionally run risky changes in isolated `git worktree` sandboxes with built-in diff inspection and one-click merge/discard, or launch clean read-only `verify` sessions.
- **Desktop-Friendly Scheduling**: Automatically assigns `BELOW_NORMAL_PRIORITY_CLASS` to ACP subprocesses on Windows so heavy builds and Playwright runs stay smooth without freezing your desktop.

### 3. Autopilot v2 (Overnight Unattended Iteration)
- Run multi-hour autonomous build cycles (up to 24h) backed by **two persistent threads** per task:
  - A continuous **`[值守研发]` Build Session** that retains full architectural memory across every round.
  - An independent read-only **`[值守体验]` Reviewer Session** that inspects real builds from a player/user perspective and feeds concise, actionable impressions back into the build thread.
- Set `reviewEvery = 0` for pure single-session continuous iteration; customize rules via 3-tier prompt precedence (per-task override → Settings → built-in defaults).

### 4. Structured Long-Term Memory
- **Project Topic Memory**: After work sessions finish, **Memory Scribe** distills real milestones, key files, and remaining follow-ups into `modules/*.md` and `MEMORY.md` (automatically skipping read-only/reviewer threads).
- **Memory Curator**: Merges fragmented notes and prunes outdated status automatically when the index budget approaches capacity, or on demand.
- **Studio Global Memory**: Share pinned `[常驻]` standards and reusable engineering playbooks across every project with `global:` lookups.

### 5. Remote-Friendly Single-File Artifact Delivery
- Work sessions call `agu_publish_artifact` with any single local `file_path` (up to 256 MB—standalone HTML playables, PNG/JPG/WebP images, MP3/WAV audio, MP4/WebM video, PDF, Markdown, APK/ZIP) or inline content.
- AGU streams files via `/api/artifacts/{id}/raw` with inline image/audio/video/HTML/Markdown/PDF viewers and one-click download—working reliably across LAN and public HTTPS without ever exposing dead `127.0.0.1` links.

### 6. Multi-Device, Multi-User & Hot-Reloadable Prompts
- Built-in **responsive mobile & desktop UI** (React 19 + Tailwind CSS v4) with SSE real-time updates and Gzip compression.
- Optional **multi-user authentication**, invite links, and per-project permissions (`owner` / `admin` / `member`), plus quick LAN token mode (`--lan`).
- **System Prompts Editor**: Inspect the exact runtime context injected around every role and hot-reload custom prompt rules without restarting.

---

## Quick Start

### Prerequisites
- **Go 1.27+** (pure-Go SQLite via `modernc.org/sqlite` — no C compiler / CGO required)
- **Node.js 20+**
- **One of the following AI backends**:
  - **Antigravity CLI (`agy`)** *(recommended default — uses your existing subscription, zero API key)*
  - **Gemini CLI (`@google/gemini-cli`)** *(OAuth subscription or `GEMINI_API_KEY`)*
  - **Google GenAI Go SDK** *(set `GEMINI_API_KEY` and switch provider in Settings)*
  - **Offline Mock Mode (`--mock`)** *(zero cost, built-in simulated coordinator & ACP executor)*

### Build

```bash
# 1. Build the web UI
cd apps/web
npm install
npm run build
cd ../..

# 2. Build the single Go binary
# Linux / macOS
go build -o bin/agu ./cmd/agu

# Windows (PowerShell)
go build -o bin\agu.exe ./cmd/agu
```

### Run

```bash
# Local desktop mode (http://127.0.0.1:17890)
./bin/agu serve

# LAN / mobile access (auto-generates access token on first run)
./bin/agu serve --lan --data-dir .local

# Offline demo mode (no CLI or API key required)
./bin/agu serve --mock
```

Open `http://127.0.0.1:17890` in your browser. All runtime data (SQLite DB, settings, artifacts, uploads) is stored inside `.local/` by default.

---

## CLI Reference

AGU also ships a built-in CLI client that talks to your running server:

```bash
agu status
agu projects
agu create  --name "My App" --root /path/to/repo [--goal "Ship v1"]
agu chat    --project <id> --message "..."                              # Talk to coordinator
agu task    --project <id> --message "..." [--mode work|readonly|verify] [--isolated]
agu threads --project <id> [--all]
agu show    --thread <id>
agu verify  --thread <id> [--criteria "Focus on mobile layout"]
agu merge|discard|cancel|retry|resolve|reopen --thread <id>
```

---

## Remote / Public HTTPS Deployment

AGU is designed to run locally near your repositories and GPU while remaining securely accessible from phones or teammates over HTTPS:

- **Option 1 — Cloudflare Tunnel (zero VPS / zero public IP)**: See [`deploy/cloudflare-tunnel/README.md`](./deploy/cloudflare-tunnel/README.md).
- **Option 2 — VPS + frp + Caddy (low-latency direct HTTPS)**: See [`deploy/vps-frp-caddy/README.md`](./deploy/vps-frp-caddy/README.md).
- **Option 3 — Windows OpenSSH Reverse Tunnel & Detached Scripts**: Configure a host alias (default `agu-relay`) in `~/.ssh/config` and use [`scripts/start-agu-detached.ps1`](./scripts/start-agu-detached.ps1) / [`scripts/stop-agu.ps1`](./scripts/stop-agu.ps1).

> **Security Tip**: Before exposing AGU to the public internet, enable **Multi-User Auth** from the bottom-left settings panel to create an admin account and require login.

---

## Project Structure

```text
cmd/agu/                 CLI entry point, HTTP server bootstrap, and stdio MCP bridge (mcp-serve)
internal/domain/         Core domain models (Project, Thread, Activity, Permission, Decision, Autopilot, Diff)
internal/config/         Configuration & customizable system prompts persistence
internal/storage/        Pure-Go SQLite schema, migrations, events, auth, memory & artifact storage
internal/providers/      Antigravity CLI (agy), Gemini CLI, Google GenAI Go SDK & Mock providers
internal/acp/            ACP JSON-RPC 2.0 stdio client (streaming updates, permissions, OS priority)
internal/agent/          Coordinator, ACP session runtime, Autopilot v2, worktree diff/merge, Memory Scribe & Curator
internal/api/            HTTP + SSE API, artifact raw streaming, auth & isolated preview server
internal/bus/            In-process real-time pub/sub event bus
apps/web/                Vite + React 19 + TypeScript + Tailwind CSS v4 workbench UI
deploy/                  Cloudflare Tunnel & VPS (frp + Caddy) deployment templates
scripts/                 Windows detached daemon & OpenSSH reverse-tunnel helper scripts
```

---

## Development & Testing

```bash
# Backend unit & integration tests
go test -count=1 ./...

# Frontend typecheck & production bundle
cd apps/web && npm run build
```

---

## License

Released under the [MIT License](./LICENSE).
