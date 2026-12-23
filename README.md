# Nex

English | [简体中文](./README.zh-CN.md)

**Nex** is a pure-Go (`CGO_ENABLED=0`), multi-runner AI Agent Workbench & Harness. It pairs a centralized Control Plane (`nex-server`) with distributed cross-platform Runners (`nex-runner` across macOS, Linux, and Windows), zero-trust E2EE NAT traversal (`nex-relay`), and a unified Web / Desktop / Mobile workbench (`nex-app` & `clients/web`).

---

## Architecture

```mermaid
flowchart LR
    Web["Web / Desktop / Mobile UI<br/>(React 19 + TypeScript)"] <-->|"WebSocket / REST<br/>Direct or E2EE Relay"| Server["Control Plane<br/>nex-server"]
    Server <-->|"Reverse WebSocket<br/>(LAN / Direct / E2EE Tunnel)"| RunnerA["nex-runner<br/>(macOS / Linux / Windows)"]
    Server <-->|"Optional E2EE Relay"| Relay["nex-relay<br/>Zero-Knowledge Blind Forwarder"]
    RunnerA <-->|"server_proxy or direct"| LLM["LLM Providers<br/>(OpenAI Responses / Anthropic Messages / OpenRouter)"]
```

- **`nex-server`** (`cmd/nex-server`): Control plane hosting SQLite WAL storage (`main.db` & cold `archive.db`), `models.dev` metadata cache, `/llm-proxy/*` gateway (injecting server-held API keys over `server_proxy`), SSH deployment orchestration, runner self-update coordinator, and embedded Web UI (`pkg/webui/dist`).
- **`nex-runner`** (`cmd/nex-runner`): Lightweight headless execution agent with local SQLite outbox/cache, zstd CAS blobs, file/git workspace services, ConPTY/PTY sessions, browser automation, `cron` scheduler, local MCP + `goja` Code Mode sandbox, and automatic reconnect via LAN, direct endpoint, or `nex-relay`.
- **`nex-relay`** (`cmd/nex-relay`): Blind encrypted WebSocket relay enabling `nex-runner` and remote clients to connect seamlessly behind NAT/firewalls without exposing inbound ports.
- **`nex-app`** (`cmd/nex-app`): `egoist/mygo`-based native Desktop & Mobile shell embedding the same React workbench.

---

## Core Capabilities

### Multi-Runner & Zero-Trust Connectivity
- **Distributed Runners**: Run agents simultaneously across local laptops, build servers, and remote Linux/macOS/Windows nodes. Rename any connected runner inline and filter workspaces by runner in the task sidebar.
- **One-Click SSH Deployment**: Import hosts from `~/.ssh/config`, paste `user@host:port`, test connectivity, deploy via SCP upload or remote install, inspect logs, and stop remote daemons directly in Settings.
- **E2EE Pairing & NAT Traversal**: Pair devices via `nex://pair?...` URIs backed by `nex-relay`. Runners configured with `server_proxy` automatically tunnel `/llm-proxy/*` requests over their active connection (including E2EE relay tunnels) so remote nodes never need raw API keys on disk.
- **Fleet Self-Update**: Zero-CGO cross-compiled runner updates with compatibility gates, idle draining (`when_idle` / `immediate`), SHA-256 verification, and automatic rollback.

### Multi-Provider LLMs, Multimodal & Guardrails
- **Dual Core Streaming Protocols**: Native streaming adapters for **OpenAI / Codex Responses API** (`/v1/responses`) and **Anthropic Messages API** (`/v1/messages`), preserving reasoning items and thinking signatures across multi-turn tool calls.
- **Multimodal Suite**: Image generation (`generate_image`), speech-to-text transcription, PDF & vision understanding, plus **Jev** fast classifier routing (`pkg/harness/tools/jev_guardrail.go`).
- **Permission Modes**: `interactive` (confirm before changes — default), `full_access`, `plan` (read-only plan before switching to execution), and `read_only`.

### Integrated Agent Workbench
- **Multi-Runner Sidebar Organization**: Smart project grouping by Runner + Workspace, Active & Unread section, Time-bucketed Recent view, colored/minimal Runner badge styles, and `Cmd/Ctrl+K` command palette.
- **Right-Side Multi-Tab Inspector**:
  - **Files Tree & Live Preview**: Lazy remote directory browser with new-tab code, image, and PDF preview.
  - **Git Review & Diff**: Inline `[+X -Y]` diff viewer for uncommitted changes across workspaces.
  - **Context Windows & Subagents**: 6-category token breakdown inspector, turn telemetry, and live subagent conversation inspection.
  - **Integrated Browser Use**: Embedded headless/controlled browser pane with screenshot inspection and interactive control.
- **`libghostty` WASM Terminal**: Embedded bottom and split-pane terminal powered by `coder/ghostty-web` (`libghostty-vt.wasm`) over binary WebSocket PTY (`ConPTY` on Windows, POSIX PTY on macOS/Linux).

### Extensibility, Memory & Analytics
- **Lazy MCP + `goja` Code Mode**: On-demand discovery (`searchTools` / `describeTool`), spawn-on-first-call with idle-TTL reaping for local `stdio` MCP servers, and sandboxed JS batching inside `goja`.
- **TypeScript Dynamic Plugins**: Server-side pure-Go `esbuild` bundling with Runner-side `goja` execution, `/slash` commands, lifecycle hooks, and declarative `ctx.ui` prompts.
- **Global Instructions & Memory**: Persistent Global Instructions (`~/.nex/AGENTS.md`) and scoped long-term memories synced to all connected runners.
- **Cold/Hot Archiving & Usage Analytics**: Non-blocking session archiving between `main.db` and `archive.db`, hourly rollups (`Today` / `7D` / `30D`), token composition & interactive trend charts, prompt-cache savings tracking, and per-model cost rankings.

---

## Quick Start

### Prerequisites
- **Go 1.24+** (`CGO_ENABLED=0` compatible, no C compiler needed)
- **Node.js 20+** and **npm** (for building `clients/web` into `pkg/webui/dist`)

### Run Locally (Server + Runner + Embedded Web UI)

```bash
# Build frontend assets and Go binaries (nex-server, nex-runner, nex-relay, nex-app) and start locally
make run-local
```

Then open `http://127.0.0.1:8080`.

### Build Binaries Manually

```bash
# 1. Build embedded Web UI (outputs to pkg/webui/dist)
npm --prefix clients/web install
npm --prefix clients/web run build

# 2. Build pure-Go binaries into bin/
make build
```

Cross-compile `nex-runner` across all supported OS/architectures:

```bash
make build-runners
```

### Connect a Remote Runner

Using direct LAN WebSocket:

```bash
./nex-runner -name "My-Linux-Box" -server ws://<server-host>:8080/ws/runner -token "<pairing-secret>"
```

Using NAT/E2EE pairing URI generated in **Settings -> Remote Devices**:

```bash
./nex-runner -name "My-Remote-Box" -pair "nex://pair?..."
```

---

## For Agents

If you are an AI agent installing Nex on a user's behalf: pick **Desktop** for the user's own machine (all-in-one: embedded Server + Runner + Web UI), or **Server** for a shared / always-on host (VPS, home lab, remote Linux box). Confirm `sudo`, system service registration, and firewall changes with the user before running them.

All artifacts are published on the [`nex-harness/Nex` releases](https://github.com/nex-harness/Nex/releases) page together with `SHA256SUMS.txt`:

```bash
VER="$(curl -fsSLI -o /dev/null -w '%{url_effective}' https://github.com/nex-harness/Nex/releases/latest | sed 's#.*/tag/##')" # e.g. v0.13.4
RELEASE="https://github.com/nex-harness/Nex/releases/download/${VER}"
```

### Desktop (`nex-app`, local all-in-one)

Embeds the control plane, a local Runner, and the Web UI. Data lives in `~/.nex-desktop`; the default workspace is `~/NexWorkspace`. A remote `nex-server` can be attached from the app UI.

**macOS 12+ (Apple Silicon)** — asset `nex-<version>-arm64.dmg` (note: no `v` prefix on the version):

```bash
curl -fL -o /tmp/nex.dmg "${RELEASE}/nex-${VER#v}-arm64.dmg"
hdiutil attach /tmp/nex.dmg -nobrowse -quiet
cp -R "/Volumes/Nex/Nex.app" /Applications/
hdiutil detach "/Volumes/Nex" -quiet
xattr -dr com.apple.quarantine /Applications/Nex.app 2>/dev/null || true # only needed when Gatekeeper blocks an unsigned build
open -a Nex
```

**Windows x64** — asset `Nex-v<version>-windows-amd64.exe`:

```powershell
Invoke-WebRequest -Uri "${RELEASE}/Nex-${VER}-windows-amd64.exe" -OutFile "$env:TEMP\Nex.exe"
Start-Process "$env:TEMP\Nex.exe"
```

**Linux x64** — pick `nex_<version>_amd64.deb`, `nex-<version>-1.x86_64.rpm`, `nex-<version>-linux-amd64.tar.gz`, or `PKGBUILD`:

```bash
curl -fLO "${RELEASE}/nex_${VER#v}_amd64.deb"
sudo apt install "./nex_${VER#v}_amd64.deb"
nex
```

The desktop binary also runs headless as an all-in-one workbench: `Nex -open=false -addr 127.0.0.1:18080`.

### Server (`nex-server`, headless control plane)

**Release tarball + `install.sh`** (Linux / macOS; installs to `/opt/nex-v3`, override with `INSTALL_PREFIX`):

```bash
ARCH=amd64 # or arm64
curl -fLO "${RELEASE}/nex-server-${VER}-linux-${ARCH}.tar.gz"
tar -xzf "nex-server-${VER}-linux-${ARCH}.tar.gz"
sudo "./nex-server-${VER}-linux-${ARCH}/install.sh"

# Linux (systemd):
sudo cp /opt/nex-v3/config/systemd/nex-v3-server.service /etc/systemd/system/
sudo systemctl daemon-reload && sudo systemctl enable --now nex-v3-server
# macOS (launchd):
mkdir -p ~/Library/LaunchAgents
cp /opt/nex-v3/config/launchd/com.nex.server.plist ~/Library/LaunchAgents/
launchctl load -w ~/Library/LaunchAgents/com.nex.server.plist
```

On Windows use `config/windows/install-server.ps1` from the same tarball.

**Docker**:

```bash
docker run -d --name nex-server --restart unless-stopped \
  -p 8080:8080 -v nex-data:/data \
  -e NEX_PAIRING_TOKEN="<pairing-secret>" \
  "ghcr.io/nex-harness/nex/nex-server:${VER#v}" # or :latest
```

Configuration lives in `/opt/nex-v3/config/nex-server.env` (`NEX_ADDR`, `NEX_DATA_DIR`, `NEX_RUNNERS_DIR`, `NEX_PUBLIC_URL`, `NEX_PAIRING_TOKEN`). Every `NEX_*` variable except `NEX_ADDR` / `NEX_DATA_DIR` (which the Docker image supplies via its default `-addr` / `-data-dir` flags) is also read directly from the environment, so it works with `docker run -e`. Setting `NEX_PAIRING_TOKEN` requires Runners to present the token. Verify and open the Web UI:

```bash
curl -fsS http://127.0.0.1:8080/api/v1/health # {"ok":true,...,"version":"0.13.4"}
```

### Connect a Runner (after Server install)

The quickest way is the Server-hosted, zero-SSH installer (needs the pairing token when `NEX_PAIRING_TOKEN` is set; for NAT/E2EE pass `pair=<nex://pair?...>` from **Settings -> Remote Devices** instead, and add `admin=1` on Windows for elevated auto-start):

```bash
# Linux / macOS
curl -fsSL "http://<server-host>:8080/api/v1/runners/install.sh?token=<PAIRING_TOKEN>" | sh
```

```powershell
# Windows (PowerShell)
irm "http://<server-host>:8080/api/v1/runners/install.ps1?token=<PAIRING_TOKEN>" | iex
```

These download from `/api/v1/runners/binary/<os>/<arch>`, which serves binaries staged in `NEX_RUNNERS_DIR` (filenames like `nex-runner-linux-amd64`). Without staged binaries, download `nex-runner-<version>-<os>-<arch>[.exe]` from the release and run it directly:

```bash
./nex-runner -name "My-Machine" -server "ws://<server-host>:8080/ws/runner" -token "<PAIRING_TOKEN>"
./nex-runner -name "My-Machine" -pair "nex://pair?..." # E2EE / NAT traversal
./nex-runner service install -name "My-Machine" -server "ws://<server-host>:8080/ws/runner" -token "<PAIRING_TOKEN>" # register as an OS service
```

---

## Verification & Development

```bash
# Run Web unit tests (Vitest + strict i18n parity check)
make test-web

# Build Web UI bundle (updates pkg/webui/dist)
make build-web

# Run full pure-Go test suite with race detector & coverage
make test

# Verify pure-Go CGO_ENABLED=0 cross-compilation
make verify-nocgo
```

## Project Structure

- `cmd/nex-server` — Control Plane Server CLI & entrypoint
- `cmd/nex-runner` — Cross-platform Agent Runner daemon
- `cmd/nex-relay` — Zero-knowledge E2EE WebSocket relay server
- `cmd/nex-app` — Desktop & Mobile shell (`egoist/mygo`)
- `pkg/agent` — Core agent loop, prompt builder, compaction, and hooks
- `pkg/ai` — Streaming provider adapters (OpenAI Responses, Anthropic Messages, multimodal, classifiers)
- `pkg/harness` — Tools (`bash`, `edit`, `read`, `write`, MCP Code Mode, browser, Jev guardrail), workspace & git services
- `pkg/store` — Pure-Go SQLite (`main.db` / `archive.db`), CAS blobs, usage rollups, encrypted credential vault
- `pkg/server` — REST/WS API, `/llm-proxy/*` gateway, SSH orchestration, runner updater
- `pkg/remote` & `pkg/relay` — Zero-trust device pairing & E2EE tunnel transport
- `clients/web` — React 19 + TypeScript + Tailwind v4 + Zustand workbench UI
- `docs/` — Detailed architecture specifications ([`docs/01-architecture-spec.md`](docs/01-architecture-spec.md) – [`docs/08-implementation-roadmap.md`](docs/08-implementation-roadmap.md))
