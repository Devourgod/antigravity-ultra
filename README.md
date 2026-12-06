<div align="center">

# AGU · Antigravity Ultra

**A fast lookup, multi-node & multi-agent Coordinator workbench on top of Antigravity CLI (`agy`), Claude Code CLI (`claude`) & Gemini CLI.**

[English](./README.md) · [简体中文](./README.zh-CN.md)

[![Go](https://img.shields.io/badge/Go-1.27+-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![React](https://img.shields.io/badge/React-19-61DAFB?logo=react&logoColor=black)](https://react.dev/)
[![SQLite](https://img.shields.io/badge/SQLite-Pure_Go-003B57?logo=sqlite&logoColor=white)](https://sqlite.org/)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](./LICENSE)

</div>

---

## Why AGU? (How It Differs From Raw Codex / Antigravity)

If you use **Codex, Antigravity, or Claude Code** heavily every day, the real bottleneck usually isn't whether the model can write code—it's **you getting stuck as the human dispatcher**:

- Want to tweak something you worked on yesterday? You end up scrolling through 15 old tabs to find the right chat—or starting a blank one and watching the AI re-explore the codebase from scratch.
- One agent is busy running builds or tests when 2–3 new ideas pop into your head? You have to manually open new windows, paste context, and keep switching tabs to check what finished.
- If a background agent gets blocked waiting for a decision, you won't notice until you click back into that specific tab.
- Once you juggle multiple repos—or step away from your desk and want to check progress or test a build on your phone—everything gets scattered fast.

**AGU's core superpower is putting a lightweight, always-aware Coordinator right in front of your heavy coding sessions.**

You mostly talk in **one main chat box**. Finding the right old thread, forwarding follow-ups, splitting parallel tasks, and reporting back when work finishes all happen automatically:

| Everyday Situation | Raw Codex / Antigravity | AGU (With Coordinator) |
| :--- | :--- | :--- |
| **Continue yesterday's task** | Dig through history tabs—or start fresh and lose context | Just say it in the main chat; the Coordinator checks project memory & live threads and **routes straight into the right existing session** |
| **3 unrelated ideas at once** | Manually open 3 tabs, re-explain context, babysit each one | Drop them in one message; the Coordinator **dispatches parallel background sessions in a single turn** |
| **Quick "where are we at?" check** | Wait for a heavy coding agent to spin up and grep the repo | Coordinator reads auto-maintained memory & live session pulse and **answers in seconds** |
| **Knowing when something finishes** | Keep tab-switching to see if builds passed or got stuck | Coordinator **proactively reports back in 1–4 plain sentences** with direct clickable links to the session & preview |
| **Multi-repo & phone check-ins** | Separate silos; agents send dead `127.0.0.1` or local disk paths | **Studio HQ** manages all projects + shared global memory; single-file artifact uploads open cleanly on your phone |

---

## How It Flows

```mermaid
flowchart LR
  You["You (Desktop / Mobile Browser)<br/>Talk casually in one main chat"] <--> Coord["Lightweight Coordinator<br/>Instant lookup · Smart reuse · Parallel dispatch"]
  Coord -->|"Quick status / preference"| You
  Coord -->|"Same topic → forward"| Old["Existing Work Session<br/>(Full prior context preserved)"]
  Coord -->|"New / parallel tasks → dispatch"| New["Parallel Multi-Node Work Sessions<br/>(Native agy / claude / gemini-cli across PCs)"]
  Old & New -->|"Done / needs decision / new artifact"| Coord
  Old & New -->|"Auto-distilled on completion"| Mem["Topic Memory + Studio Global Memory<br/>(Instant context for future routing & tasks)"]
  Mem -.-> Coord
```

---

## Everything Else Built Around Keeping You Fast

### 1. Coordinator: Fast Lookup, Smart Forwarding, Plain-Language Reports
- **Automatic thread reuse**: Mention a feature or ongoing workflow and the Coordinator automatically locates the right existing session (even if its last turn completed) and forwards your message directly—**without micromanaging the worker with rigid step-by-step recipes**.
- **Single-turn parallel fan-out**: Ask for multiple independent changes in one sentence and the Coordinator spawns parallel background sessions at once.
- **No tab babysitting**: Whenever a background session finishes, hits a key decision point, or publishes a playable/screenshot, the Coordinator drops a crisp 1–4 sentence update right into the main chat with clickable links.

### 2. Studio HQ: Manage All Projects + Shared Global Memory
- Ask Studio HQ across all your repositories at once ("what's blocked?", "spin up 5 blank repos", "tell Project A to run release build") without switching workspaces.
- **Studio Global Memory**: Save hard-won lessons and pinned conventions once in Studio HQ so every inheriting project automatically follows them.

### 3. Native `agy` / `claude` / `gemini-cli` Power Underneath (Zero Extra API Fees)
- Connects straight to your local **Antigravity CLI (`agy acp`)**, **Claude Code CLI (`claude -p --output-format stream-json`)**, or **Gemini CLI (`gemini --acp`)** subscription by default (**no API key needed**), with optional support for the official **Google GenAI Go SDK** or an offline zero-cost `--mock` demo mode.
- **Native slash commands pass right through**: Type `/goal`, `/boost`, `/teamwork`, `/swarm`, `/plan`, `/grill-me`, or `/compact` and AGU hands them directly to `agy` without wrapper interference.
- **Safe isolation & verification**: Run risky edits inside isolated `git worktree` sandboxes with built-in diff review and one-click merge/discard, or spin up an independent read-only `verify` session anytime.
- **Smooth desktop responsiveness**: Automatically runs Windows child processes in Job Objects at `BELOW_NORMAL_PRIORITY_CLASS` so heavy builds and browser checks don't stutter your foreground desktop.

### 4. Automatic Memory Bookkeeping
- When a work session wraps up, a background **Memory Scribe** distills real outcomes, touched files, node/engine provenance (`[节点: ... | 引擎: ...]`), and remaining follow-ups into concise `modules/*.md` notes and `MEMORY.md` (automatically skipping read-only/verify threads).
- Both the Coordinator and future work sessions stay up to speed without you maintaining status docs by hand.

### 5. Multi-Node Execution (`agu agent`) & Phone-Friendly Artifact Previews
- **One Hub, multiple machines (`agu agent`)**: Run a single AGU Hub on your main computer and join any Windows/Linux/macOS worker behind LAN or NAT via a persistent reverse WebSocket (`agu agent --server ... --token ...`)—no public IP or open inbound port needed on worker machines. Configure per-project directory mappings in Project Settings and pick any `<Node> · <Engine>` (`agy` / `claude` / `gemini-cli`) per session or straight from the Coordinator chat.
- **One-call file sharing (`agu_publish_artifact`)**: Sessions upload any single local file up to 256 MB (standalone HTML playables, images, audio, video, PDF, Markdown, APK/ZIP) and get a link that opens directly on LAN or public HTTPS mobile browsers—no more unusable `127.0.0.1` or local file paths.

### 6. Transparent Hot-Reloadable Prompts & Multi-User Ready
- Inspect and trim every role's system prompt visually in **Settings → System Prompts** with instant hot reload.
- Supports quick LAN token access (`--lan`) or full multi-user auth with invite links and per-project roles (`owner` / `admin` / `member`).

---

## Quick Start (3 Minutes)

### Prerequisites
- **Go 1.27+** (uses pure-Go SQLite `modernc.org/sqlite` — no C compiler / CGO required)
- **Node.js 20+**
- **Pick any backend**:
  - **Antigravity CLI (`agy`)** *(recommended default — uses your existing subscription, zero API key)*
  - **Claude Code CLI (`claude`)** *(uses your local Claude Code login & subscription)*
  - **Gemini CLI (`gemini`)** *(OAuth subscription or `GEMINI_API_KEY`)*
  - **Google GenAI Go SDK** *(set `GEMINI_API_KEY` and switch in Settings)*
  - **Offline `--mock` mode** *(zero cost, built-in simulated coordinator & executor)*

### Build

```bash
# 1. Build the frontend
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

# Offline zero-cost demo mode
./bin/agu serve --mock

# Join a remote Windows/Linux worker machine to the Hub (get token in Settings -> Node Management)
./bin/agu agent --server http://<hub-host>:17890 --token <agu_node_token> --name "Worker-B"
```

Open `http://127.0.0.1:17890` in your browser. Runtime data (SQLite DB, settings, uploads, artifacts) is stored in `.local/` by default.

---

## Built-in CLI

```bash
agu status
agu projects
agu create  --name "My App" --root /path/to/repo [--goal "Ship v1"]
agu chat    --project <id> --message "..."                              # Talk to Coordinator
agu task    --project <id> --message "..." [--mode work|readonly|verify] [--isolated]
agu threads --project <id> [--all]
agu show    --thread <id>
agu verify  --thread <id> [--criteria "Focus on mobile layout"]
agu merge|discard|cancel|retry|resolve|reopen --thread <id>
```

---

## Public HTTPS Remote Access

Keep AGU running right next to your local repos and GPU, and expose it safely over HTTPS:

- **Option 1 — Cloudflare Tunnel (no VPS / no public IP)**: [`deploy/cloudflare-tunnel/README.md`](./deploy/cloudflare-tunnel/README.md)
- **Option 2 — VPS + frp + Caddy (low-latency direct HTTPS)**: [`deploy/vps-frp-caddy/README.md`](./deploy/vps-frp-caddy/README.md)
- **Option 3 — Windows OpenSSH Reverse Tunnel Scripts**: Configure a host alias (default `agu-relay`) in `~/.ssh/config` and run [`scripts/start-agu-detached.ps1`](./scripts/start-agu-detached.ps1) / [`scripts/stop-agu.ps1`](./scripts/stop-agu.ps1).

> **Security Tip**: Before exposing AGU publicly, enable **Multi-User Auth** from the bottom-left settings menu to create an admin account.

---

## Project Structure

```text
cmd/agu/                 CLI entry point, HTTP/WS server bootstrap, remote worker (`agent`) & built-in MCP server (`mcp-serve`)
internal/domain/         Domain models (Project, Node, Thread, Activity, Permission, Decision, Diff)
internal/config/         Config & hot-reloadable system prompts storage
internal/storage/        Pure-Go SQLite schema, migrations, nodes/roots, events, auth, memory & artifact store
internal/providers/      Antigravity CLI (`agy`), Claude Code CLI (`claude`), Gemini CLI, Google GenAI Go SDK & Mock providers
internal/acp/            ACP JSON-RPC 2.0 stdio client (streaming updates, permissions, OS priority)
internal/executor/       Shared coding-agent engine runner (`agy`, `claude`, `gemini-cli`) used by both Hub & remote agents
internal/nodes/          Reverse-WebSocket NodeHub & `agu agent` remote worker client with auto-reconnect
internal/agent/          Coordinator router, multi-node session runtime, worktree diff/merge, Memory Scribe & Curator
internal/api/            HTTP + SSE + WS API, scoped node-token RBAC, artifact streaming, multi-user auth & isolated preview server
internal/bus/            In-process real-time pub/sub event bus
apps/web/                React 19 + TypeScript + Tailwind CSS v4 desktop & mobile workbench
deploy/                  Cloudflare Tunnel & VPS (frp + Caddy) deployment templates
scripts/                 Windows detached daemon & OpenSSH reverse-tunnel helper scripts
```

---

## Testing

```bash
go test -count=1 ./...
cd apps/web && npm run build
```

---

## License

Released under the [MIT License](./LICENSE).
