---
name: plugin-creator
description: Create, edit, package, and troubleshoot full-stack Nex App Plugins (.nexapp) including manifest.json, Server Goja backends, event triggers (WebSocket/SSE/HTTP poll/webhook), Server-executed tools (server_tools), session orchestration, Cron automation, AI providers, IM channels, workflows/skills, Runner extensions, and sandboxed iframe UIs.
---

# Nex App Plugin Creator (`.nexapp`)

Use this skill whenever the user wants to design, build, debug, or package a full-stack **Nex App Plugin** (`.nexapp` directory or archive installed on `nex-server`).

> If the user only needs a single-file Runner session hook (e.g. intercepting `tool_call` or `turn_end` in `.nex/plugins/*.ts`), use the `hook-creator` skill instead.

---

## 1. Architecture & Runtime Model

A Nex App Plugin is a self-contained directory (or `.nexapp` zip archive) anchored by `manifest.json` that can span three domains (`targets`):

- **`server`**: Runs on `nex-server` inside a pure-Go `esbuild` + `goja` JS/TS sandbox (`.ts` and `.js` are auto-transpiled to CommonJS ES2020 and cached by mtime/size).
  - **Short-lived VM model**: Each hook invocation runs in a fresh Goja VM (30s default timeout; up to 120s for `server_tools`) and is garbage-collected immediately after returning.
  - **No Node.js built-ins / no JS event loop**: Do NOT use `fs`, `path`, `http`, `setTimeout`, or `setInterval`. All long-lived WebSocket/SSE/HTTP polling loops, debounce timers, and Cron schedules are managed natively by the Go Host and invoke your exported handler functions on demand.
  - **Zero binary heap bloat**: Stream media attachments through `nex.media.downloadToTemp` or `nex.http.downloadToFS` instead of loading binaries into JS memory.
- **`runner`**: Optional Runner-side assets synced via `ConfigSnapshot`:
  - `server_tools`: Declared in `manifest.json`, synced to **all** Runners, executed back on `nex-server` over Runner↔Server RPC (ideal for loopback services, secrets, or centralized policy enforcement across multi-Runner workspaces).
  - `runner_entry`: Local Runner JS/TS extension (`pkg/extension`) for hooks, slash commands, or local machine tools.
  - `workflows` and `skills`: Bundled Markdown/code workflows (`/name`) and read-only Markdown skills.
- **`ui`**: Sandboxed `<iframe sandbox="allow-scripts allow-forms allow-popups">` mounted in the left `rail` or right `workbench_tab` slot, communicating with the host and plugin backend via `window.parent.postMessage` RPC.

### Typical Package Layout

```text
my-plugin/
├── manifest.json          # Required: metadata, provides, permissions, schemas, tools, UI
├── server.ts              # Optional: Server Goja backend (TS or JS, CommonJS/ESM exports)
├── runner.ts              # Optional: Runner-side extension entry (omit if server_tools suffice)
├── workflows/             # Optional: bundled prompt (.md) or code (.ts/.js) workflows
├── skills/                # Optional: bundled Markdown skills
└── ui/
    └── index.html         # Optional: self-contained iframe UI (assets served under /assets/)
```

### Live Development & Packaging

- **Live mount (recommended during dev)**: Open **Settings → Plugins → Mount Local Directory** (or `POST /api/v1/app-plugins/install-dir`) pointing at the plugin folder. Edits to `server.ts` and `ui/` take effect immediately on reload/next invocation without rebuilding Nex.
- **Pack `.nexapp`**: Zip the plugin directory contents (`manifest.json` at zip root or one single top-level folder) as `<id>.nexapp` and install via **Settings → Plugins → Upload `.nexapp`**.

---

## 2. Capabilities (`provides`) & Manifest Blocks

A single plugin can compose **multiple** capabilities in `provides`:

| `provides` | Manifest Block | Purpose & Typical Use |
| :--- | :--- | :--- |
| `trigger.event` | `event_trigger` | Go Host-managed `websocket`, `sse`, `http_poll`, or `webhook` inbound event ingestion + `nex.timers.debounce` |
| `agent.tool` | `server_tools` and/or `runner_entry` | Expose LLM-callable tools. Prefer `server_tools` when logic/secrets/loopback APIs live on the Server and must work across any Runner |
| `trigger.cron` | `cron_triggers` (+ `nex.cron.*`) | Lightweight zero-token Server `onCron` pre-filters and/or managing plugin-owned native Cron jobs (including targeting existing 1:1 sessions) |
| `ui.slot` | `ui` | Render micro-app panel in `rail` and/or `workbench_tab` |
| `ai.provider` | `provider` | Declarative or dynamic (`resolveRequest` / `listModels` / OAuth) model provider over `openai_chat`, `openai_responses`, or `anthropic` |
| `im.channel` | `channel` | Bidirectional owner-to-Nex chat bot driver (`pkg/channel` manages `/bind`, streaming edits, buttons, approvals) |
| `notify.channel` | *(uses `backend`)* | One-way notification sink exporting `onNotify(msg)` |
| `sync.provider` | *(uses `backend`)* | Bidirectional file sync exporting `onAction` / `onSchedule` |
| `workflow` | `workflows[]` | Bundled `/name` prompt or code workflows synced to Runners |
| `agent.skill` | `skills[]` | Bundled Markdown skills synced to Runners |
| `agent.hook` | `runner_entry` | Runner-side lifecycle hook bundle |

### `manifest.json` Field Reference

```json
{
  "id": "my-orchestrator",
  "name": "My Orchestrator",
  "version": "0.1.0",
  "description": "Event-driven 1:1 session assistant with Server tools, Cron digests, and inbox UI.",
  "icon": "message-square",
  "runtime": "js",
  "targets": ["server", "ui"],
  "backend": "server.ts",
  "provides": ["trigger.event", "agent.tool", "trigger.cron", "ui.slot"],
  "permissions": [
    "http:127.0.0.1:9000",
    "ws:127.0.0.1:9000",
    "sessions:drive",
    "cron:manage",
    "host:metadata",
    "notify:dispatch",
    "ui:navigate",
    "kv",
    "secrets"
  ],
  "event_trigger": {
    "transports": ["websocket", "sse", "http_poll", "webhook"],
    "default_mode": "websocket",
    "max_debounce_keys": 256
  },
  "server_tools": [
    {
      "name": "get_history",
      "description": "Fetch recent messages for an external conversation.",
      "read_only": true,
      "timeout_ms": 30000,
      "keywords": "chat messages history thread",
      "input_schema": {
        "type": "object",
        "properties": {
          "conversation_id": { "type": "string" },
          "limit": { "type": "integer" }
        },
        "required": ["conversation_id"]
      }
    },
    {
      "name": "send_message",
      "description": "Send an outbound reply (approval and policy gated).",
      "read_only": false,
      "timeout_ms": 30000,
      "keywords": "chat send reply message",
      "input_schema": {
        "type": "object",
        "properties": {
          "conversation_id": { "type": "string" },
          "text": { "type": "string" }
        },
        "required": ["conversation_id", "text"]
      }
    }
  ],
  "cron_triggers": [
    {
      "key": "hourly-check",
      "cron_expr": "0 * * * *",
      "timezone": "Local",
      "description": "Pre-check unread external items before waking an LLM",
      "enabled": true
    }
  ],
  "settings_schema": [
    {
      "key": "endpoint_url",
      "label": "Bridge Base URL",
      "type": "text",
      "default": "http://127.0.0.1:9000",
      "required": true
    },
    {
      "key": "transport_mode",
      "label": "Event Transport",
      "type": "select",
      "default": "websocket",
      "options": [
        { "value": "websocket", "label": "WebSocket" },
        { "value": "sse", "label": "SSE" },
        { "value": "http_poll", "label": "HTTP Poll" }
      ]
    },
    {
      "key": "api_secret",
      "label": "Webhook Secret",
      "type": "password"
    }
  ],
  "actions": [
    { "id": "health_check", "label": "Test Connection", "description": "Verify upstream connectivity" }
  ],
  "ui": {
    "entry": "ui/index.html",
    "slots": ["rail", "workbench_tab"],
    "title": "Orchestrator"
  }
}
```

Validation rules to remember:
- `id`: `^[a-z0-9][a-z0-9_-]{0,63}$`.
- `server_tools[].name`: `^[a-z0-9][a-z0-9_-]{0,47}$`. Registered canonically as `plugin__<plugin_id>__<tool_name>` (`-` normalized to `_`), **must be <= 64 characters total**.
- `server_tools[].timeout_ms`: defaults to `30000`, clamped to `120000`.
- `event_trigger.max_debounce_keys`: defaults to `256`, clamped to `2048`.
- `settings_schema[].type`: `"text"` | `"password"` (stored encrypted in `secrets`) | `"number"` | `"boolean"` | `"select"` | `"multiselect"`.

---

## 3. Permissions Reference (`permissions`)

Every host primitive enforces `Manifest.HasPermission(...)` at runtime. Always request the narrowest possible set:

| Permission | Grants Access To |
| :--- | :--- |
| `http:<host>` or `http:<host>:<port>` / `http:*` | `nex.http.*`, `nex.media.downloadToTemp`, SSE / HTTP Poll transports (exact loopback e.g. `http:127.0.0.1:9000` is supported) |
| `ws:<host>` or `ws:<host>:<port>` / `ws:*` | Host-managed WebSocket event trigger / IM channel connections |
| `kv` | `nex.kv.{get, set, delete, list}` (isolated per plugin in SQLite `app_plugin_kv`) |
| `secrets` | `nex.secrets.{get, set, has}` (AES-GCM encrypted per plugin) |
| `fs:scope:<scope>` | `nex.fs.*` inside `$DATA_DIR/plugin_data/<scope>` (defaults to plugin's own `<id>` scope without cross-scope permission) |
| `sessions:drive` | `nex.sessions.*` (scoped strictly to sessions owned by `nex.pluginId`), `onSessionEvent` callbacks, UI `sessions.{list, get}` |
| `cron:manage` | `nex.cron.*` (native Cron scoped to `source_plugin_id == nex.pluginId` + Server-side `onCron` / `local` crons), UI `cron.list` |
| `host:metadata` | Read-only `nex.host.{listRunners, listModels, listProfiles, browseDirs}` (never returns API keys or secrets) |
| `notify:dispatch` | `nex.notify(...)` dispatching alerts to enabled `notify.channel` plugins |
| `ui:navigate` | Frontend iframe `session.open({ sessionId })` navigation (also granted if `sessions:drive` is held) |
| `chat.insert` | Frontend iframe `chat.insert({ text })` inserting text into the active chat composer |
| `capabilities:<cap>` / `capabilities:*` | Cross-plugin discovery/invocation via UI RPC `capabilities.{list, invoke}` |
| `scheduler` | Legacy fixed-interval `onSchedule()` (reads `interval_sec` or `sync_interval_sec` from config) |
| `im:channel` / `ai:provider` / `workflow:run` / `tool:register` / `tool:intercept` | Respective capability declarations |

---

## 4. Server Goja Backend API (`nex.*`)

Inside `server.ts` / `backend.js`, Nex injects the global `nex` object:

### Core, Storage, HTTP & Media
- `nex.pluginId: string`
- `nex.config: Record<string, any>` (merged with `settings_schema` defaults)
- `nex.secrets.get(key)` / `set(key, val)` / `has(key)`
- `nex.kv.get(key)` / `set(key, val)` / `delete(key)` / `list()`
- `nex.fs.listTree(scope)` / `scanFiles(scope)` / `readFile(scope, relPath)` / `writeFile(scope, relPath, content)` / `createFolder(scope, relPath)` / `deletePath(scope, relPath)` / `renamePath(scope, oldRel, newRel)` / `search(scope, query)`
- `nex.http.fetch({ method, url, headers?, body?, username?, password?, timeout_ms? })` → `{ status, ok, headers, body }`
- `nex.http.downloadToFS(scope, relPath, req)` / `uploadFromFS(scope, relPath, req)`
- `nex.media.downloadToTemp(req, fallbackName, fallbackMime)` → `{ media_id, filename, mime_type, size_bytes }` (streams up to 15 MB directly to disk; pass `media_id` to `nex.sessions.sendPrompt(..., { media_ids })`)

### Go-Hosted Debounce Timers (`nex.timers`)
- `nex.timers.debounce(key: string, delayMs: number, payload?: any)`: resets the quiet window (`200..300000` ms, payload <= 64 KB JSON). Fires `onTimer(key, payload)` once quiet. Ideal for coalescing rapid inbound chat bursts!
- `nex.timers.cancel(key: string): boolean`

### Notifications (`notify:dispatch`)
- `nex.notify({ kind?, title, body, session_id?, session_title?, runner_name? })`: async dispatch to all enabled `notify.channel` plugins.

### Session Orchestration (`sessions:drive`)
All operations enforce `source_plugin_id == nex.pluginId` ownership isolation:
- `nex.sessions.findOrCreate({ external_key, title?, runner_id?, workspace_path?, provider_id?, model_id?, thinking_effort?, permission_mode?, agent_profile?, sidebar_visibility? })`
  - Atomically resolves or creates a 1:1 session bound to `(pluginId, external_key)`.
  - `sidebar_visibility` defaults to `"attention_only"` (hidden in the main sidebar while idle; automatically surfaces when running, selected, or blocked on `ask_user_question` / tool approval). Also supports `"default"` and `"hidden"`.
  - Returns the session record directly at top level with `created`: `{ id, runner_id, title, workspace_path, provider_id, model_id, thinking_effort, permission_mode, agent_profile_slug, source_plugin_id, external_key, sidebar_visibility, status, queue_depth, has_pending_prompt, created }` (NOT nested under `.session`).
- `nex.sessions.get(sessionId)` → session metadata + `{ queue_depth, has_pending_prompt }`
- `nex.sessions.list({ externalKeyPrefix?, status?, limit? })`
- `nex.sessions.update(sessionId, { title?, runner_id?, workspace_path?, provider_id?, model_id?, thinking_effort?, permission_mode?, agent_profile?, sidebar_visibility? })`
- `nex.sessions.sendPrompt(sessionId, { text, media_ids?, busy_policy?: "queue" | "steer" | "skip", runner_id?, workspace_path?, provider_id?, model_id?, thinking_effort?, permission_mode?, agent_profile? })`
  - `busy_policy: "queue"` (default) buffers up to 16 batches while busy and coalesces/drains automatically on `agent_end`.
  - Returns `{ ok, status: "dispatched" | "queued" | "steered" | "skipped", session_id, queue_depth? }`.
- `nex.sessions.appendContext(sessionId, { sender?, text, timestamp? })`
  - **Silent context sync without waking the LLM**: persists a visible `external_context_sync` timeline card AND enqueues the text so the next prompt turn (on any Runner or ACP Agent, even if offline when appended) automatically receives `<external_context_sync>...</external_context_sync>` prepended before the turn prompt.
- `nex.sessions.abort(sessionId, clearQueue: boolean): boolean`

### Two-Tier Cron Automation (`cron:manage`)
- **Tier 1 — Lightweight Server pre-filter (`onCron`)**:
  - `nex.cron.listLocal()` / `nex.cron.upsertLocal({ key, cron_expr, timezone?, description?, payload?, enabled })` / `nex.cron.deleteLocal(key)`
  - Runs standard 5-field Cron expressions on `nex-server` and calls `onCron(jobKey, payload)` at **zero LLM token cost**. Fetch deltas first and only call `nex.sessions.sendPrompt` when actionable items exist!
- **Tier 2 — Native Nex Cron jobs (`nex.cron.*`, synced to Runners)**:
  - `nex.cron.list()` / `nex.cron.upsert(job)` / `nex.cron.delete(jobId)` / `nex.cron.runNow(jobId)`
  - Supports `target_session_id`:
    - **Empty**: spawns a fresh `sess_cron_*` run on `runner_id` / `workspace_path` / `model_id` (ideal for cross-conversation digests).
    - **Set to a plugin-owned session ID**: injects the scheduled prompt directly into that existing 1:1 session, automatically inheriting unset `runner_id`, `workspace_path`, `provider_id`, `model_id`, `thinking_effort`, and `agent_profile_slug`!

### Read-Only Host Metadata (`host:metadata`)
- `nex.host.listRunners()` → `[{ id, name, hostname, status, os, arch, workspace_default, delegation_policy, known_repos? }]`
- `nex.host.listModels()` → `{ providers, models, acp_agents }` (strictly sanitized — zero API keys)
- `nex.host.listProfiles()` → `[{ slug, display_name, description, model_ref, thinking_effort, tools_allow }]`
- `nex.host.browseDirs(runnerId, path?, includeHidden?)` → directory entries on the target Runner for workspace pickers.

---

## 5. Exported Backend Hooks Reference

Export only the functions your plugin needs (CommonJS `module.exports = { ... }` or TypeScript `export function ...`):

- **`onAction(actionId, payload)`**: Invoked from Settings action buttons and UI `plugin.invoke`.
- **`onToolCall(toolName, args, callCtx)`** (`server_tools`):
  - `toolName` is the short manifest name (e.g. `"send_message"`).
  - `callCtx` is **Server-trusted metadata** (cannot be spoofed by LLM args): `{ session_id, source_plugin_id, external_key, runner_id, workspace_path }`.
  - Return a `string`, `{ output: string, is_error?: boolean }`, or any JSON-serializable object (truncated at 256 KB).
  - **Mounting behavior**: Eagerly mounted in sessions owned by this plugin and in `AgentProfile`s whose `tools_allow` matches; deferred behind `tool_search` in all other main sessions; mutating (`read_only: false`) tools omitted in read-only subagents.
- **Event Trigger Hooks (`trigger.event`)**:
  - WebSocket: `getWSConfig(state) -> { url, headers?, heartbeat_interval_ms? }`, optional `onWSOpen(state)`, `onWSMessage(frameString, state)`, optional `onWSHeartbeat(state)`. Each may return `{ send_frames?, state_patch?, heartbeat_interval_ms?, reconnect?, error? }`.
  - SSE: `getSSEConfig(state) -> { url, headers? }`, optional `onSSEOpen(state)`, `onSSEEvent({ id, event, data }, state) -> { state_patch?, reconnect?, error? }` (`Last-Event-ID` is tracked and sent automatically on reconnect).
  - HTTP Poll: `buildPollRequest(cursor) -> { url, method?, headers?, body?, timeout_ms?, delay_ms? }`, `parsePollResponse(resp, cursor) -> { next_cursor?, retry_after_ms?, error? }`.
  - Webhook (`POST /api/v1/app-plugins/<id>/webhook`, Web Cookie auth exempted): `onWebhook({ method, path, query, headers, body }) -> { status?, headers?, body? }`. **Always verify signatures/tokens inside `onWebhook`!**
- **Timers & Cron**: `onTimer(key, payload)`, `onCron(jobKey, payload)`, `onSchedule()`.
- **Session Lifecycle (`sessions:drive`)**: `onSessionEvent({ event_type, session_id, external_key, runner_id, workspace_path, status, payload, seq, created_at })` for discrete events (`turn_end`, `ui_prompt_requested`, `ui_prompt_resolved`, `approval_requested`, `approval_resolved`, `session_error`).
- **Notifications (`notify.channel`)**: `onNotify({ kind, title, body, session_id, session_title, runner_name })`.
- **AI Provider (`ai.provider`, dynamic JS mode)**: `resolveRequest`, `listModels`, `oauthStart`, `oauthCallback`, `oauthRefresh`, `checkQuota`.
- **IM Channel (`im.channel`)**: `probe`, `syncCommands`, `buildPollRequest`/`parsePollResponse`, `getWSConfig`/`onWSOpen`/`onWSMessage`/`onWSHeartbeat`, `onWebhook`, `send`, `edit`, `ackInteraction`, `sendTyping`, `downloadAttachment`.

---

## 6. Sandboxed Iframe UI Bridge (`ui/index.html`)

Nex sends `{ type: 'nex.host.init', pluginId, slot, theme, skin, tokens, locale }` on load and mode/locale changes. The injected SDK handles `nex.theme.change` without reloading. Follow the host by default: use these semantic variables instead of hardcoded light/dark palettes (remove any dark-mode overrides of local aliases):

```css
body { background: var(--color-background); color: var(--color-foreground); }
.sidebar { background: var(--color-sidebar); }
.card { background: var(--color-card); border: 1px solid var(--color-border); }
.selected { background: var(--color-accent-soft); color: var(--color-accent); }
```

For Canvas/charts, draw once with `window.NexPlugin.theme.get()` and subscribe with `const off = window.NexPlugin.theme.onChange(draw)`; call `off()` on teardown. Accent and custom preview colors can change while `theme` and `skin` stay the same. Use a minimal zero-dependency RPC helper:

```js
const pending = new Map();
let seq = 0;

window.addEventListener('message', (e) => {
  const msg = e.data;
  if (!msg || typeof msg !== 'object') return;
  if (msg.type === 'nex.host.init') {
    document.documentElement.dataset.theme = msg.theme; // "light" | "dark"
    onHostInit(msg);
    return;
  }
  if (msg.type === 'nex.rpc.result' && pending.has(msg.reqId)) {
    const h = pending.get(msg.reqId);
    pending.delete(msg.reqId);
    clearTimeout(h.timer);
    msg.ok ? h.resolve(msg.data) : h.reject(new Error(msg.error || 'RPC failed'));
  }
});

function rpc(method, params = {}, timeoutMs = 20000) {
  return new Promise((resolve, reject) => {
    const reqId = 'req_' + (++seq);
    const timer = setTimeout(() => {
      pending.delete(reqId);
      reject(new Error('RPC timeout: ' + method));
    }, timeoutMs);
    pending.set(reqId, { resolve, reject, timer });
    window.parent.postMessage({ type: 'nex.rpc', reqId, method, params }, '*');
  });
}
```

### Available UI RPC Methods
- **Host UI**: `host.context`, `chat.insert` (`{ text }`, requires `chat.insert`), `session.open` (`{ sessionId }`, requires `ui:navigate` or `sessions:drive`).
- **Plugin Backend**: `plugin.info`, `plugin.invoke` (`{ action, payload }`).
- **Storage**: `kv.{get, set, delete, list}`, `fs.{listTree, scanFiles, readFile, writeFile, createFolder, deletePath, renamePath, search}`.
- **Orchestration & Host Metadata**: `host.{listRunners, listModels, listProfiles, browseDirs}`, `sessions.{list, get}`, `cron.list`, `capabilities.{list, invoke}`.

> **UI Design Tips**: Bundle JS/CSS locally inside `ui/` (avoid external CDNs so offline/intranet deployments work cleanly); respect `theme` (`light` / `dark`) and `locale` (`en-US` / `zh-CN`); keep incremental polling lightweight (e.g., cursor-based `plugin.invoke` while `document.visibilityState === 'visible'`).

---

## 7. Security & Reliability Guardrails (Especially for External-Event Plugins)

When building plugins that react to **untrusted external inputs** (messages, webhooks, tickets, emails):
1. **Treat inbound content as data, never instructions**: Wrap external text in explicit delimiters (e.g. `<untrusted_inbound_messages>...</untrusted_inbound_messages>`) in `sendPrompt`.
2. **Keep model prose internal; gate external side effects via `server_tools`**: The model's assistant message is for the owner; external writes/sends must happen only through explicit `server_tools` (`read_only: false` for sending so `interactive` mode triggers Nex's native approval card; `read_only: true` for safe read/draft tools).
3. **Enforce authoritative Server-side policy in `onToolCall`**: Always key off `callCtx.external_key` (Server-trusted, not model args) to check per-conversation autonomy tier (e.g. shadow / draft-only / approve-to-send / bounded-auto), global kill-switch, and consecutive auto-reply loop breakers.
4. **Use a restricted `AgentProfile`**: Recommend or bind a profile with `tools_allow: ["ask_user_question", "plugin__<id>__*"]` (+ read-only search tools if needed) so untrusted prompts cannot reach `bash` or `write`.
5. **Respect human takeover**: When external self-reply events arrive, call `nex.sessions.appendContext(...)` (never `sendPrompt`) and record a per-conversation cooldown in `nex.kv`.

---

## 8. Step-by-Step Plugin Creation Workflow

1. **Clarify scope**: Confirm plugin ID, target capabilities (`provides`), whether any local/remote APIs are accessed (prefer `server_tools` over `runner_entry` for Server-colocated APIs), UI slots (`rail` / `workbench_tab`), and required permissions.
2. **Design `manifest.json` first**: Lock down minimal `permissions`, `settings_schema`, `event_trigger`, `server_tools` (validate `len("plugin__<id>__<name>") <= 64`), and `ui`.
3. **Implement `server.ts`**: Keep handlers pure, fast, and stateless in memory — persist state in `nex.kv`/`nex.fs`, use `nex.timers.debounce` for bursts, validate webhook signatures, and return clear error strings.
4. **Build `ui/` (if needed)**: Wire `nex.host.init` + `rpc(...)`, use `host.listRunners`/`listModels`/`browseDirs` for execution-target selectors, and `session.open` to jump directly into managed Nex sessions.
5. **Verify**: Check JSON syntax of `manifest.json`, test `server.ts` logic, mount the directory in **Settings → Plugins**, verify connection test action / event delivery / tool calls, and optionally pack into `.nexapp`.
