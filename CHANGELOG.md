# Changelog

All notable changes to Nex-v3 will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.16.3] - 2026-12-29

### Fixed
- **Workspace-Override MCP Enablement When Globally Disabled**: removed premature `!rec.Enabled` / `!srv.Enabled` skips in `HasExposureServers`, `HydrateLocalExposure`, and `hasCodemodeExposureServers` so MCP servers disabled globally but explicitly enabled via `WorkspaceOverrides` stay visible and hydrated in those workspaces (while remaining hidden in other and empty workspaces) across `codemode`, `direct`, and `deferred` exposure modes (`pkg/harness/codemode/direct_tools.go`, `pkg/harness/codemode/direct_tools_test.go`, `pkg/runner/execute.go`).
- **Sidebar Conversation Title Weight**: used a consistent regular font weight for sidebar conversation titles (`clients/web/src/features/ProjectSidebar.tsx`).

## [0.16.2] - 2026-12-29

### Fixed
- **AI Session Title Rename with Reasoning Models**: stripped inline `<think>…</think>` blocks from generated titles, selected the lowest declared reasoning effort (`off` / `none` / `minimal` / `low`) via `resolveTitleThinkingEffort`, raised `MaxOutputTokens` from `48` to `2048` so reasoning models do not exhaust the output cap before emitting the title text, extended manual/auto-rename timeouts (`20s → 30s` / `15s → 25s`), and logged stop reason and thinking bytes on empty-title errors (`pkg/server/session_title.go`, `pkg/server/session_title_test.go`).

## [0.16.1] - 2026-12-29

### Added
- **Command-Prefix & Scope Session Grants, Bash Risk Checks & Codemode Browser Guard**: added deterministic `AssessBashCommand` risk warnings and normalized workspace-scoped command prefixes (allowing workspace `cd` chains and safe null/fd redirections while blocking credential/env/fd/`git -c` escapes in `pkg/harness/tools/bash_policy.go`), Runner-computed `ApprovalScope` (`command_prefix`, `workspace_edits`, `tool`, `acp_always`) and `ApprovalWarning` with explicit `approve_scope` resolution (`pkg/runner/approval_grants.go`, `pkg/protocol/frames.go`), permission enforcement on codemode browser calls, shared session grants across codemode/direct MCP and code workflows, opt-in ACP `allow_always` without silently upgrading one-shot approvals, and high-risk warnings / formatted bash previews / scope grant buttons across Web, Mobile, and IM channels (en-US / zh-CN).
- **AI Session Title Rename & Pre-Plan Permission Restore**: added AI-powered session title generation with a dedicated model setting (`pkg/server/session_title.go`, `pkg/server/api.go`, Web UI) and restored the previous permission mode after exiting Plan Mode (`98181bbc`).

### Changed
- **Conversation Row & Pagination Polish**: simplified sidebar conversation rows, restored compact status dots, tightened desktop row spacing while preserving touch targets, and defaulted to showing 8 conversations per project.

### Fixed
- **ACP Session Fork & Fork/Archive Performance**: supported forking ACP sessions and optimized fork/archive database and WebSocket paths (`pkg/runner/acp_runtime.go`, `pkg/store/archive.go`, `pkg/store/entities.go`, `pkg/store/store.go`, `pkg/server/ws.go`).
- **Active Plan & Terminal Auto-Expand**: automatically expanded active plans and terminals regardless of available docking space (`f7504710`).
- **Plugin Theme Sync & Mount Persistence**: synced live Nex palettes into plugin frames and kept plugin frames mounted while navigating Settings (`0d87501b`).

## [0.16.0] - 2026-12-28

### Added
- **Theme Studio & Paired Interface Themes**: added paired light/dark interface themes with a persistent picker and keyboard preview, custom palette editing, validation, and sharing (`pkg/store/custom_themes.go`), and synchronized theme colors across the terminal, code highlighting, diffs, plugin frames, and desktop chrome.
- **Plugin Event Orchestration, Server Tools & Session Delegation**: added event orchestration and session delegation primitives across `pkg/appplugin/orchestration.go`, `pkg/server/plugin_orchestration.go`, `pkg/runner/plugin_server_tools.go`, `pkg/protocol/frames.go`, `pkg/harness/scheduler/cron.go`, `pkg/store`, and the Web UI, plus Goja runtime, bundle, installer, and manifest enhancements.
- **Bottom-Docked Plan Approval, Permission Order & Recent Models**: moved the plan approval card to a bottom-docked layout, unified permission mode ordering, and added a recent models switcher.
- **Sidebar Draft Previews**: unsent drafts now preview in regular and pinned sidebar session rows (shown only after leaving a conversation).

### Changed
- **Session State Visuals & Pagination Separation**: distinguished session states more clearly in the sidebar and separated pagination controls from conversation rows.

### Fixed
- **Image Payload Validation & Error Recovery**: validated image payloads in `read` and `generate_image` tools and recovered cleanly from unsupported image errors across AI/tool/agent layers (`a7f83eeb`).
- **Stable Conversation & Composer Widths**: kept conversation and composer widths steady when the status panel toggles or changes state (`71694584`).
- **MCP Connectivity Indicator**: showed MCP connectivity status exclusively in the status dot (`15b9f870`).

## [0.15.2] - 2026-12-26

### Added
- **Proactive Plan Mode & ACP Subagent Model Fallback**: made `enter_plan_mode` eager, auto-promoted `exit_plan_mode` mid-run on plan entry, added cache-safe proactive planning guidance (`pkg/agent/loop.go`, `pkg/harness/tools/plan_mode.go`, `pkg/harness/prompts/builder.go`, `pkg/runner/deferred_tools.go`), and resolved native subagents spawned from ACP sessions to the target runner's default native model (respecting `AllowedRunnerIDs` and synced `ProviderOrder`/`ModelOrder`) instead of leaking `acp:*` models (`pkg/runner/wiring.go`, `pkg/runner/team.go`).
- **Hierarchical Draft Default Models**: remembered new-session default models hierarchically (`workspace` → `runner` → `global`) with `UserPreferences` persistence and no cross-runner clobbering.
- **Control-Plane Discovered MCP Controls**: added `MCPVisibilityRules` (exposure, global/workspace visibility) synced from Server to Runners plus interactive exposure, visibility, test, and import controls for auto-discovered `.mcp.json` servers (`pkg/store/registries.go`, `pkg/server/capabilities_api.go`, `pkg/harness/codemode/`, `pkg/runner/node.go`).
- **Shared Runner & Workspace Pickers in Import Modals**: reused the Runner pill bar and `DirectoryBrowserModal`-backed `WorkspacePicker` in `SessionImportModal` and `SkillImportModal`.

### Changed
- **Runner Badges, Labels & Readability**: restored tinted Runner badges, hid the sole embedded identity, unified Runner labels, raised contrast for hints/metadata, and deepened secondary text.
- **Collapsed Tool Errors**: kept recovered intermediate tool errors inside the collapsed process summary and kept failed tool rows collapsed by default.

### Fixed
- **UI Correctness & Runner Targeting**: required explicit plans, honored runner targets, and preserved edits on failure (`e1614634`).
- **Narrow Panel Layout & Worktree Controls**: adapted the workspace, header, and composer to narrow panels, constrained worktree menus, and kept worktree controls next to short conversation titles.
- **Focus Outlines**: removed the duplicate inner focus outline in the composer and reused existing form borders instead of inset focus outlines.
- **Keyboard Navigation & Task Status Localization**: restored keyboard navigation and localized normalized task status labels.

## [0.15.1] - 2026-12-26

### Added
- **ACP Environment, Skills & MCP Bridge + Agents Settings Modals**: passed Nex environment variables, skills, and MCP servers into ACP sessions (`pkg/acp/stdio.go`, `pkg/runner/acp_mcp.go`, `pkg/runner/acp_runtime.go`, `pkg/runner/acp_events.go`, `pkg/server/acp.go`), added workspace file guidance (`pkg/harness/prompts/builder.go`), and refactored Settings → Agents to use modals (`SettingsCapabilities.tsx`, `SettingsACP.tsx`).
- **Smooth Workspace/Plugin Transitions & Dark Boot Theme Injection**: added smooth panel transitions, a keep-alive plugin stage (`App.tsx`, `ModeRail.tsx`, `PluginHostFrame.tsx`, `ProjectSidebar.tsx`, `index.css`), and dark boot theme injection (`pkg/server/app_plugins_api.go`) to eliminate white flash when opening plugins.

### Fixed
- **Desktop/iOS CI TypeScript Build (`TS18047`)**: guarded `desktopMetrics.metrics?.go_heap_alloc_bytes ?? 0` inside the GC button click handler in `SettingsPerformance.tsx` and updated `clients/web/src/host/mygo.gen.ts` (`metrics: ProcessMetricsSnapshot | null`) to match the Go pointer binding regenerated by `mygo build` on CI.
- **Sidebar & Worktree Menu Contrast**: improved sidebar and worktree menu contrast and truncated long session titles cleanly (`ProjectSidebar.tsx`, `WorktreeControls.tsx`, `index.css`).
- **External Plugins E2E Test Title**: updated `TestExternalNexappPluginsEndToEnd` to match the updated Nex Notes HTML title (`pkg/server/app_plugins_e2e_test.go`).

## [0.15.0] - 2026-12-25

### Added
- **Real-Time Resource Monitoring Panel**: new cross-platform `pkg/sysmetrics` collectors (macOS, Linux, Windows), Server aggregation/API (`pkg/server/performance.go`), Runner reporting frames, and a Web UI performance panel for Server, Desktop, and connected Runners.
- **Conversation & External Skill Import**: added `pkg/sessionimport` discovery and importers for **Claude**, **Codex**, **Pi**, and **ZCode** conversations plus `pkg/skills/import.go` for importing external agent skills, wired into `pkg/server/session_transfer.go`, `pkg/server/capabilities_api.go`, and the Web UI.
- **Multi-Source Plugin Catalog & Marketplace Modal**: plugins now support URL, local directory, and `runner://` catalog sources with conditional HTTP caching (`pkg/server/plugin_catalog_cache.go`, `pkg/runner/plugin_catalog.go`, `pkg/server/app_plugins_api.go`, `pkg/store/app_plugins.go`) and a marketplace modal in the Web UI.
- **Multi-Model Image Pool & ACP Image Agents**: extended `generate_image` and multimodal providers (`pkg/acp/image.go`, `pkg/runner/multimodal_providers.go`, `pkg/harness/tools/generate_image.go`) to support a multi-model image pool and ACP-backed image generation agents.
- **Per-Model Thinking Effort Persistence**: thinking effort selections are now persisted per model across switches and devices (`pkg/store`, Web UI).
- **Accent Color Presets & Multi-Filter Command Palette**: added user-selectable accent color presets synced via Server preferences (`pkg/server/api.go`, `SettingsPage.tsx`) and upgraded `CommandPaletteModal` with multi-filter navigation.
- **Magpie Auto-Detect, Bulk Clear & Archive Preview**: added Magpie auto-detection, bulk model and archive clearing (`pkg/store/archive.go`), and archive preview in Settings.
- **ACP Worktree Handoff & Context Telemetry**: handled ACP worktree handoff via a new session and captured ACP context usage telemetry (`pkg/runner/acp_events.go`, `pkg/runner/acp_runtime.go`, `pkg/harness/worktree`).

### Changed
- **Memory Defaults, Guardrails & Modal UI**: enabled memory auto-extraction by default with refined model fallback, tightened extraction / `memory_save` / Dream consolidation guardrails against ephemeral noise (`pkg/runner/memory_auto.go`, `pkg/server/memory_consolidate.go`, `pkg/harness/tools/memory.go`), and redesigned memory management with modal Markdown editing and read-only preview.
- **Quiet UI Hierarchy & Command Grouping**: refined sidebar typography, calm accent restraint, semantic running/tool status colors, two-line alignment, and consecutive command grouping (`ProjectSidebar.tsx`, `ConversationPane.tsx`, `ModeRail.tsx`, `WorktreeControls.tsx`, `index.css`).
- **Plugin Source Picker & Import Icon**: replaced the native runner `<select>` with a pill picker, reused `DirectoryBrowserModal` for plugin sources, and switched the import session button icon to `FileInput`.

### Fixed
- **Composer Highlight Caret Drift**: fixed caret alignment drift in the composer highlight overlay.
- **Terminal Caret, Selection & WASM Isolation**: hid the hidden contenteditable caret, improved selection contrast, and isolated `ghostty-web` WASM instances across terminal tabs.
- **Worktree & ACP Reconciliation**: reconciled deleted/merged worktrees, re-anchored deleted ACP sessions, and hid stale diff counts on merged worktree badges (`pkg/server/worktrees.go`, `pkg/harness/worktree/manager.go`, `pkg/runner/acp_runtime.go`).
- **Draft View & Workspace Picker Hygiene**: removed quick-resume and starter chips from the draft view and excluded worktree paths from the workspace picker.
- **Status Panel Auto-Collapse & Pinned Session Layout**: auto-collapsed `ConversationStatusPanel` once active workloads finish, and kept the pinned session status dot on the left while floating unpin/rename/archive actions on the right.

## [0.14.2] - 2026-12-24

### Added
- **Tiered Pricing & Auto-Compact Threshold Controls**: added `models.dev` tiered pricing parsing and metadata (`pkg/ai/models_catalog.go`, `pkg/ai/types.go`, `pkg/store`), lowered the minimum auto-compact threshold from `30%` to `10%` so 1M-context models can stay beneath tiered pricing cliffs, and kept the Tier 1 microcompact threshold monotonic below Tier 2 (`max(autoPct - 15, autoPct * 7 / 10)`, min `5%`, `pkg/agent/compact.go`). Settings → Models now displays tiered pricing notices with one-click suggested-threshold and reset-80% actions, and the composer `ContextPopover` shows the active auto-compact threshold and tiered pricing hint (en-US / zh-CN).
- **Existing Model Backfill**: the Server now backfills tiered pricing and default auto-compact thresholds for existing configured models on startup and during `models.dev` sync (`pkg/server/models_cache.go`, `pkg/server/server.go`, `pkg/server/api.go`).

### Changed
- **Client Event Payload Slimming**: extracted `stripClientUnusedEventPayloads` into `pkg/server/event_slim.go` to cap oversized tool outputs, diffs, and large edit arguments before serving session event history over HTTP and WebSocket replay (`pkg/server/ws.go`), and added matching output/diff/arg caps to Runner ACP event normalization (`pkg/runner/acp_events.go`).

### Fixed
- **ACP Prose Rendering & Interactive Questions**: kept assistant prose outside the collapsible process group in `clients/shared/src/core/turnTimeline.ts`, and added a lightweight `<system-reminder>` nudge in `pkg/runner/acp_mcp.go` / `pkg/runner/acp_runtime.go` so ACP agents use the connected `nex` MCP `ask_user_question` tool instead of falling back to plain-text option lists when an interactive UI is attached.
- **Per-Session Status Panel State**: scoped the conversation status panel expand/collapse mode and Git auto-expand baseline per session so switching sessions no longer carries over panel state (`ConversationPane.tsx`, `ConversationStatusPanel.tsx`).

## [0.14.1] - 2026-12-24

### Added
- **Models Metadata Source Modal & CDN Presets**: Settings → Models now includes a metadata source modal with Official (`models.dev`), jsDelivr Fastly / Gcore / Global CDN mirror presets, custom URL input, and one-click **Sync now** with full en-US / zh-CN copy (`clients/web/src/features/SettingsPage.tsx`, `clients/shared/src/i18n/locales/`). `handleModelsSync` also returns the resolved `source_url`, and updating `ModelsDevURL` invalidates the Server's in-memory catalog cache.
- **Models Seed Refresh Script (`scripts/update-models-seed.go`)**: added a standalone generator and refreshed `pkg/ai/models_seed.json` with the past 1 year of models across global and Chinese providers, expanding provider matching priority for `zhipuai`, `alibaba`/`alibaba-cn`, `moonshotai-cn`, `minimax-cn`, `volcengine`, `xiaomi`, `stepfun`, `siliconflow`/`siliconflow-cn`, `byteplus`, and `tencent-tokenhub`.
- **Unified ACP Tool Execution Timeline**: added shared `toolNormalization` helpers (`clients/shared/src/core/toolNormalization.ts`) to canonicalize tool names, file paths, commands, patterns, URLs, summaries, todos, and diff stats, and updated the Runner ACP event normalizer (`pkg/runner/acp_events.go`), shared reducer/timeline, Web UI, and Mobile `TurnItemRow` so ACP tool calls render with the same grouped exploration cards, diff stats, and execution timeline as native tools.

### Changed
- **Top-Anchored Active Turn Stage**: while a turn is actively running, the latest user turn stage is top-anchored and stays steady after completion to prevent layout jumps; idle historical sessions no longer reserve blank stage space. Duplicate live loading spinners during running turns were also removed (`clients/web/src/features/ConversationPane.tsx`).

### Fixed
- **Clickable `file://` Links in Markdown & Workspace Previews**: `MarkdownRenderer` and `pkg/harness/workspace/service.go` (`resolvePreviewPath`) now handle `file://` URLs (including `localhost`, query/fragment stripping, URL decoding, and Windows drive-letter paths) so file links open cleanly inside the workspace previewer.

## [0.14.0] - 2026-12-24

### Added
- **External Git Worktree Management (`docs/25-worktree-management-spec.md`)**: a unified `pkg/harness/worktree` manager creates worktrees **outside** the repository (no more `.nex/worktrees/<id>` dirt inside the main checkout), with branch/detached modes, optional dirty-carry, `.worktreeinclude` file copying and `.nex/worktrees.json` `setup` / `teardown` lifecycle hooks. The Server persists worktree records and exposes REST + WebSocket lifecycle events, `ConfigSnapshot.WorktreeSettings` syncs Runner policy, and the Web UI adds a sidebar `[⎇ N]` worktree drill-down, a session-header status capsule with quick actions, Workbench sidebar integration, Settings → Worktrees, and an inline draft-worktree toggle in the composer workspace header strip. Agents get `enter_worktree` / `exit_worktree` tools (with `keep` / `remove` / `apply_and_remove` landing flows), subagent isolation now uses external worktrees so they inherit setup hooks and appear in the worktree list, ACP agents run inside the managed worktree directory, and a safe Runner GC honors pinned / running / dirty / unmerged exemptions.
- **Bidirectional IM Channel Plugin Architecture (`docs/25-im-channel-plugin-spec.md`)**: plugins can declare an `im.channel` manifest block with `ws:*` permissions, compiled-JS caching, multi-instance isolated execution and `nex.media.downloadToTemp`. The Server persists `channel_instances` (one plugin → many bots, with encrypted secrets and policies) and `channel_bindings`, runs a `pkg/channel` Hub with host-managed `http_poll`, `websocket` and `webhook` transports, `/bind` auth, a running-session guard, streaming throttle + interaction seal, cross-client sync and slash commands, and adds headless session dispatch, abort, approval/UI-prompt resolution, audio transcription and an in-process event bus. New REST API under `/api/v1/channels/*` (plus a WebAuth-exempt `POST /api/v1/channels/webhook/{id}` ingress) and a Settings → **IM Channels** UI with full en-US / zh-CN parity.
- **Per-Bot Channel Defaults**: each channel bot can configure a default workspace (via the shared `DirectoryBrowserModal`), model, and thinking effort used for conversations it starts.
- **Live Process Folding Preference**: new `show_live_process` preference folds completed process steps during live turns, with a Settings toggle.
- **Sidebar Session Pagination**: sessions under each workspace are paged in batches of 10 with an "show more" control that displays the full count.

### Changed
- **UI Copy Polish (en-US / zh-CN)**: removed internal jargon and unified terminology across both locales.
- **Wider Settings Modals**: the IM channel settings modal and `DirectoryBrowserModal` were widened.
- **Composer Draft Worktree Toggle**: moved inline into the composer's workspace header strip instead of a separate control.

### Fixed
- **Worktree Index Migration Ordering**: `idx_sessions_worktree` is now created after the legacy `ALTER TABLE` migration so existing databases upgrade cleanly.
- **IM Channels Settings Navigation**: `channels` is now accepted by `VALID_SETTINGS_SECTIONS` so the section can be opened directly.
- **Model List Refresh**: re-added models now refresh immediately after a delete.
- **Per-Session Bottom Terminal**: the bottom terminal panel is scoped per session instead of leaking across sessions.
- **Wedged Reverse-Dial Tunnels**: the Server now auto-recycles stuck reverse-dial tunnels after a network change (plus a refined zh-CN fingerprint label).
- **Offline-Runner Guard Test**: hardened the web test that asserts the send button re-enables after switching to an online Runner.

## [0.13.5] - 2026-12-23

### Added
- **ACP Account & Plan Display**: ACP probe and usage payloads now carry the signed-in `account` and `plan` for each agent — resolved from `agy login --status`, `claude auth status --json`, `codex login status`, and the Grok auth email plus its billing subscription tier (e.g. "SuperGrok") — and the composer ACP usage panel displays them as an identity row (`pkg/acp/probe.go`, `pkg/acp/usage.go`).
- **ACP Status Auto-Refresh & Loading UI**: opening Model Settings → ACP Agent or switching to an online ACP-capable Runner now automatically refreshes probe status and quota usage (throttled per Runner with a 60s cooldown), with a manual **Refresh** button and inline "Refreshing status & models…" / "Refreshing…" indicators instead of stale empty cards.
- **README "For Agents" Install Guide**: `README.md` / `README.zh-CN.md` gained a dedicated section with copy-paste Desktop (`nex-app`) and Server (`nex-server`) install steps for macOS, Windows, and Linux — release asset naming, `SHA256SUMS.txt`, systemd/launchd/Windows service registration, health check, and pairing a Runner.

### Changed
- **README macOS Install**: removed the `xattr -dr com.apple.quarantine` workaround since the macOS app is now notarized.

## [0.13.4] - 2026-12-19

### Added
- **Browser Use Overhaul (Waves 1–4)**: the `browser` tool gained `downloads` and raw `cdp` escape-hatch actions, occlusion-aware target resolution (reporting the occluding element instead of clicking through it), download tracking, and `sensitive: true` on `fill`/`type` so secrets are redacted from persisted tool arguments; snapshots render a compact ARIA/DOM tree with `[eN]` refs and surface page-registered WebMCP tools. Settings → Browser adds `allowed_domains` / `blocked_domains` (blocklist wins and also blocks redirects). The Runner browser manager now single-flights backend startup, streams screencast frames with backpressure, tracks CDP event lifecycles, skips the headless shell when a headed browser is requested, cleans stale `SingletonLock` files, and pauses the agent (`human_control`) until the user hands the tab back — with handoff notifications from child browser-subagent sessions escalated to the parent session. The `codemode` sandbox exposes a Playwright-style `page` facade (`goto`, `locator`, `getByRole`, `snapshot`, `click`, `fill`, `press`, `downloads`, `cdp`, `tabs`, `screenshot`, …). The browser panel was rebuilt with multi-tab control, auto/custom viewport with rotation and DPR clarity, fit/100% zoom, a Console & Network diagnostics drawer, quick open, JS-dialog banner, IME/paste input bar, subagent-sourced tabs, and a CDP ↔ WebRTC transport switch. The browser extension bridge now authenticates its WebSocket with origin checks and enforces tool allowlists while driving the user's daily Chrome tabs through `chrome.debugger`.
- **Memory v2 (`pkg/memory`)**: memories now age through vitality tiers instead of living forever — category-specific half-lives (preference 180d, convention/architecture 90d, fact 30d), exposure-fatigue noise penalties, `active → dormant → archived` demotion, TTL expiry, pinning to exempt critical rules, file `anchors` that flag memories stale when referenced workspace files vanish or change, and `supersede_id` replacement chains. Project identity is now portable across machines via `ResolveProjectKey` (Git `origin` remote → repo root hash → normalized path), the `memories` table gained revision counters and tombstones for incremental multi-Runner delta sync (`delta` / `pull_delta` / `feedback` frames plus an offline outbox), and Auto-Dream silently consolidates duplicates and conflicts per project scope with sharded LLM patch ops. The Server adds `/api/v1/memories/sweep`, `/api/v1/memories/consolidations`, and `/api/v1/memories/consolidations/{id}/undo` for aging sweeps and one-click undo of a consolidation batch; Settings → Capabilities gained Active/Dormant/Archived memory management (pin, restore, vitality %, hits/confirmations, stale badges, anchor and TTL editing, consolidation history with undo).
- **Terminal Shell Selection**: Settings → Appearance now picks the shell used by new terminal tabs (`auto` / `bash` / `zsh`), persisted as `UserPreferences.terminal_shell` on the Server and sent with `pty.open`; the Runner whitelists the requested shell, resolves it on `PATH`, and falls back to its default shell when it is not installed.

### Changed
- **Sensitive Tool Arguments Redacted in History**: tools can implement `tools.ArgSanitizer`, and the agent loop now runs it over assistant tool-call arguments before persisting messages and emitting `message_end`, so `browser` `fill`/`type` with `sensitive: true` never leaves credentials in the event log.

### Fixed
- **ACP Permission Modes in the Nex MCP Tool Bridge**: Nex MCP tools exposed to an ACP agent (browser, computer, codemode) now honor the selected ACP permission mode — `full-access` / `turbo` / `bypassPermissions` authorizes unattended execution, `read-only` / `inspect` restricts the bridge to read-only tools, and ACP launch flags (e.g. `--dangerously-skip-permissions`) classify the mode as well (`pkg/acp/modes.go`, `pkg/runner/acp_mcp.go`).
- **Localized ACP Permission Modes & Composer Mode Truncation**: ACP permission mode labels and hints are now translated (en-US / zh-CN), and the composer permission-mode button no longer truncates longer mode names.
- **Running Background Subagents**: background subagents that are still running are no longer shown under the "Ended" list in the conversation status panel.
- **LLM Request Attribution Headers**: outbound model requests now send `X-Session-Id` (internal `sess_` prefix stripped) and a per-attempt `X-Request-Id` on the OpenAI Chat, OpenAI Responses, and Anthropic drivers, and the Server's `/llm-proxy` forwards both headers (synthesizing a request ID when absent) so upstream providers can attribute traffic to a session.
- **Integrated Terminal Layering & Height**: the bottom terminal panel now stacks above floating panels (status/progress card) and can be dragged up to ~88% of the viewport height instead of a fixed 520px cap.
- **New Terminal Garbled Prompt**: the Runner now holds live PTY output while an attach snapshot is in flight (`history_only`), so the client no longer renders duplicated startup/prompt fragments; the web terminal also replays the ring buffer once layout settles so resizes during the panel open animation cannot leave stale glyphs behind.

## [0.13.3] - 2026-12-18

### Fixed
- **Workspace Upload on Older Runners**: composer file uploads now surface an actionable "Runner version does not support workspace uploads" message (en-US / zh-CN) instead of the raw `unknown workspace action "fs_upload"` RPC error when the session runs on a Runner predating the `fs_upload` action.
- **Outdated Runner Detection Without Staged Binaries**: a Runner whose platform has no staged/bundled binary on the Server (and no reachable release manifest) is no longer reported `up_to_date` — the Server now compares version strings and reports `update_available` with the missing-platform reason. Failed release-manifest fetches are negatively cached so an unreachable manifest host never stalls runner listings. The Desktop all-in-one Server now points `ReleaseManifestURL` at the official GitHub Release manifest so remote Runners (e.g. Linux IDE Runners) can self-update, and the Desktop embedded Runner (`run_desktop_embedded`) is excluded from standalone runner-binary updates so the Desktop app executable is never swapped for a bare `nex-runner`.

## [0.13.2] - 2026-12-18

### Added
- **Web Search Backend Settings**: Deep Web Search settings section (`auto` / DuckDuckGo / SearXNG / DeepSeek) synced to Runners through `ConfigSnapshot.WebSearchSettings`. DeepSeek official Search API support resolves the bound `api.deepseek.com` provider (including plugin-provided ones), reuses its credentials automatically, and routes `server_proxy` providers through `/llm-proxy/{id}` so keys are never exposed; `GET /api/v1/websearch/status` reports the backend the Server will actually deliver.
- **Derived ACP Agent Profiles**: every enabled ACP agent (`grok`, `agy`, `claude`, `codex`, or a custom id) now gets an `acp-<agent>` agent profile bound to the synthetic `acp:<agent>::default` provider, so the main agent can delegate to it with the same `subagent` call as built-in roles. Profiles are synced on ACP config changes and startup, keep user edits, and are removed once the agent is disabled; the agents settings model picker offers ACP models plus a default entry.
- **Subagent Role Discovery**: the main agent now receives a `subagent_roles` system section listing the built-in roles, custom agent profiles, and ACP agents (with capability summary and the Runners where each is enabled). `ConfigSnapshot.ACPAvailability` reports cross-Runner ACP availability while the per-Runner `ACPAgents` list stays scoped to the requesting Runner; subagent sessions do not receive the section.
- **ACP Model Usage Panel**: the composer model popover now shows ACP model usage/quota for the active ACP agent, and the ACP settings section no longer duplicates it.

### Changed
- **Deterministic ACP Runner Selection**: an unqualified `subagent(agent_type=acp-<agent>)` resolves to this Runner when the agent is enabled locally, otherwise to the first online Runner where it is enabled and the delegation policy is `allow` (`read_only`/`deny` are skipped); an explicit `target_runner_id` still wins. The `subagent_roles` prompt lists the local Runner first and explains the fallback.
- **Prompt & Tooling Efficiency**: low-frequency built-in tools are deferred and materialized on demand, subagent prompt scope is narrowed, and Anthropic prompt caching is fixed.

### Fixed
- **ACP Subagent Delegation**: the auto-resolved target runner ID is propagated into `SpawnRequest` before remote spawn, `acp:<agent>` model refs pass through remote subagent model resolution instead of silently falling back to the parent model, and freshly pre-registered child sessions (depth > 0, zero events) can start a new ACP session. Profile sync is limited to derived `acp-<agent>` profiles so user-owned ACP-backed profiles are never deleted or shadowed, and new `ACPAvailabilitySynced` / `AgentProfilesSynced` snapshot fields let Runners clear stale availability and prune deleted profiles.
- **ACP Config Sync & Settings**: enabled ACP agents are merged across all Runners in Settings → Agents, local-first Runner ordering in `cleanRoleRunners` is preserved, custom ACP profile descriptions are respected, and ACP subagent routing prefers the explicit model / `AgentProfile` `ModelRef` before slug fallback.
- **DeepSeek Websearch Routing**: official-endpoint detection is restricted to `https://api.deepseek.com(/v1)` and Anthropic-driver providers are excluded on both Server and Web UI; settings no longer refetch `/api/v1/websearch/status` on every keystroke, invalidate the response cache by target URL, over-fetch when domain filters are active, and warn when a bound provider is missing or unavailable. `WebSearchSettings` is persisted to Runner KV for offline fallback.
- **ACP Permission Mode UI**: ACP permission mode control now shares tone/icon helpers with the built-in permission mode button and maps `bypassPermissions`/`full-access`, `plan`, and `read-only` onto the matching permission tone, so colors, icons, and label width stay consistent.
- **Tunneled Runner Keepalive**: paired-tunnel Runners (connected through corporate LAN/VPN) no longer flap offline. The Server probes every 10s instead of 25s, retries a missed pong once before closing, and only evicts after two consecutive failures.
- **Runner Self-Update**: new tasks can be created while the Runner is waiting for an idle window to apply an update.

## [0.13.1] - 2026-12-17

### Added
- **ACP CLI Permission Modes**: `agy` and `grok` ACP agents now expose full-access / turbo permission modes, driven by probe-detected CLI capabilities (`pkg/acp/modes.go`, `docs/23-acp-agents-spec.md`).

### Changed
- **MCP Direct Tool Exposure**: direct-exposure MCP tools are mounted as native top-level tools with per-session wiring, and the codemode sandbox now provides a `console` shim that surfaces JS rejection messages instead of failing silently.

### Fixed
- **First Prompt Delivery (Half-Open Runner Connections)**: the Server now evicts Runner connections whose latency ping fails instead of leaving them "online" and writing prompts into a dead socket; every `session.prompt` must be acknowledged by the Runner (`session.prompt_ack`) and fails explicitly — persisting the user message plus an error — when no ack arrives, then re-syncs the authoritative Server history to the Runner (`session.fork_sync`) so "continue" keeps the earlier turns.
- **Runner Reconnect on Black-Holed Sockets**: the Runner records Server pings and closes the connection when they stay silent for 90s, so it reconnects cleanly after sleep, NAT timeouts, or corporate network-filter reloads even when the socket never delivers EOF/RST (`pkg/runner/node.go`).
- **WebSocket Client Resilience**: added `client.ping`/`client.pong` heartbeat with visibility/online reconnect, stale-socket handler guards, and `prompt_id` dedupe so a reconnected client retries an unconfirmed prompt without executing it twice; latency jitter no longer triggers a full `refreshInitialData` storm.
- **Session Snapshot Imports**: `ImportSessionSnapshot` now replaces the local event log instead of appending, fixing duplicated fork/truncate history and seq jumps; the Server assigns contiguous seqs for Runner events.
- **Long-Running Session Status**: sessions that stay busy for a long time are no longer dropped from the running list or shown with a stale status in the sidebar and status panel.
- **Agent Tool Loop Breaker**: identical failing tool loops are broken, the computer tool is hidden when no NexDisplay backend is available, and ACP MCP tool wiring follows the shared exposure mode.

## [0.13.0] - 2026-12-16

### Added
- **Composer Workspace File Upload**: pasting, dropping, or picking any file in the composer now uploads it into the Runner workspace through the new `fs_upload` workspace RPC (chunked base64 append, de-duplicated names, path-sanitized filenames, 8 MiB chunk / 512 MiB file caps, stale partial cleanup) and inserts an `@relative/path` reference with uploading/done/error chips; images keep the vision attachment path.
- **Resizable & Expanded Composer**: drag the composer top edge to resize (persisted in `localStorage`, double-click resets to auto-grow), and toggle a half-screen expanded compose mode with `Cmd/Ctrl+Enter` to send and `Esc` to collapse.

### Changed
- **Plugin Settings Consolidation**: plugins page now uses a compact plugin settings modal, unifies the `agent.hook` configuration surface, and merges the separate browser/computer settings sections.
- **Settings Layout**: settings sections reorganized with aligned plugins page styling.
- **CI (Gitea)**: deploy workflow no longer depends on GitHub-hosted actions, using plain-git checkout plus a persistent `~/.cache/nex-ci` Node 24 / Go toolchain cache with npmmirror and goproxy.cn mirrors.

### Fixed
- **Composer Expand Layout**: the expanded composer grows in place with an animated half-screen height instead of a dimmed fixed sheet, reserves a right gutter so the scrollbar and expand button never overlap, and keeps conversation/draft content anchored above while resizing.
- **Conversation Find Shortcut**: `Cmd+F` is only bound on macOS (platform read at keydown) and focuses the find input when opened.
- **ACP Usage Queries**: added a `_x.ai/billing` fallback for Grok 1.x usage and hardened `agy` usage queries (#11).
- **Read-Only Tool Ordering**: `ask_user_question`, `browser`, `memory_save`, and `memory_delete` now opt out of parallel tool batches so their call order is preserved and single-slot UI state is not overwritten.

## [0.12.1] - 2026-12-15

### Fixed
- **Plugin Marketplace Default Catalog URL**: updated the default plugin catalog endpoint from `https://api.nex.tylinux.cn/v1/plugins` to `https://api.nex.xnure.com/v1/plugins` across `pkg/server` and `clients/web`.

## [0.12.0] - 2026-12-15

### Added
- **Unified Plugin Architecture (`docs/24-unified-plugin-architecture-spec.md`)**: unified `.nexapp` manifests across `declarative`, `js`, `builtin`, and `sidecar` runtimes with inferred `targets` (`server`, `runner`, `ui`), `provides` capabilities, Runner scope filtering (`global` / `runners`), and `ConfigSnapshot.PluginBundles` sync with offline persistence (`$DATA_DIR/plugin_bundles.json`).
- **Builtin Native Plugins (`browser-use` & `computer-use`)**: seeded official `builtin` plugins with uninstall protection (`ErrBuiltinUninstall`), bidirectional `UserPreferences` sync, and on-demand Runner tool and system guidance gating (zero context injection when disabled or out of scope).
- **Model Provider Plugins (`ai.provider`)**: added declarative presets and dynamic Goja JS hooks (`resolveRequest`, `listModels`, `oauthStart`, `oauthCallback`, `nex.secrets.set`), `ExtraHeaders` and `HTTP/HTTPS/SOCKS5` `ProxyURL` support in `pkg/ai` (`NewProviderWithOptions`, `HTTPClientWithProxy`), Server provider materialization (`plugin:<id>`), `/sync-models` and `/oauth/*` endpoints, and dynamic header/proxy forwarding in `handleLLMProxy`.
- **Workflow Bundle Plugins (`workflow`)**: added `SourcePlugin` workflow discovery with precedence (`builtin < plugin < global < workspace < server`), conflict aliases (`/<plugin_id>:<name>`), bundled `skills` and compiled `runner_entry` JS tools/hooks/commands, and Chat `/` completion badges.
- **Plugin Marketplace & Magpie-style UI**: added `GET /api/v1/app-plugins/catalog` (fetching `https://api.nex.tylinux.cn/v1/plugins` or `NEX_PLUGIN_CATALOG_URL` with local install/update status annotation) and `POST /api/v1/app-plugins/install-url` (with SHA-256 verification), plus Official vs Community tabs, category/search filtering, card grid, detail modal, and unified quick-install bar.

## [0.11.0] - 2026-12-15

### Added
- **Reverse-Dial Auto-Connect on Send**: when sending `session.prompt` or control frames (`steer`, `follow_up`, `bg_task_stop`, `config`, `approval.resolve`, `ui.resolve`, `abort`, REST steer/abort/session config) to an offline Server → Runner active-dial target, the Server now wakes the reverse-dial worker and waits up to 5 seconds for the Runner to complete its WebSocket hello before dispatching.
- **Pending Prompt Cancellation**: aborting during the auto-connect wait cancels the pending prompt so it is never dispatched, persists the user message, and finalizes the session as aborted.
- **Reverse-Dial Target Lookup**: added `GetReverseDialTargetByRunner` store query and non-destructive `WakeTarget` worker wake-up.

### Changed
- **Runner Welcome Ordering**: the Server marks a Runner connection ready (`runnerConn.ready`) and wakes auto-connect waiters only after `runner.welcome` has been written, preventing prompt/control frames from preceding welcome.

### Fixed
- **Offline Runner Prompt Failures**: prompts sent during reverse-dial backoff or before Runner hello registration no longer fail immediately with "target runner is offline"; non-reverse-dial or disabled targets still fail fast.

## [0.10.1] - 2026-12-15

### Added
- **ACP Agent Support (Runner / Server / Web UI)**: added ACP runtime and transport, global tool authorization, built-in Claude/Codex and custom agents, one-click agent install, Runner version gating, login flow, effort slider ordering, Runner sidebar layout, and a single enable switch.
- **Model-Initiated Plan Mode**: models can enter plan mode via `enter_plan_mode` / present plans via `exit_plan_mode`, with a mode-free system prompt.
- **Subagent Side-Pane Inspector**: the Subagent tab now streams the child session's live process (thinking, tool calls, prose) with model, reasoning effort, and Runner badges; the status panel Agents list shows agent type, model, and reasoning effort.
- **In-Page Artifact Previews**: image, sandboxed HTML, and PDF artifacts preview in-page instead of opening new tabs.
- **Sidebar & Settings UX**: redesigned sidebar task header tabs, flat Runner filter bar, drag-reorder providers/models with persistence, and image/classifier model rename.

### Changed
- **Permission Mode Switching**: composer permission changes apply to the next turn, approval switch changes apply live, and mid-run mode switches survive the end-of-run write-back.
- **Subagent Inheritance & Linking**: child sessions inherit the parent's directory approvals and reasoning effort, and propagate `parent_tool_call_id` for accurate UI correlation.
- **Conversation Polish**: background task completion notices render as compact collapsible dividers; finished turn process/thumbnails auto-collapse; thinking previews strip Markdown; finished Progress auto-collapses without strikethrough.
- **Workflow Prompt Display**: workflow-expanded prompts show the original compact command (e.g. `/release`) in user bubbles while the model still receives the full expanded template.
- **Sidebar Sizing**: widened default sidebar width and persisted user resizing.

### Fixed
- **Approvals & Subagents**: scoped approvals to live requests, kept subagent permissions/subscriptions consistent, filtered orphan subagent sessions from the top-level list, preserved parent depth on resume, and backfilled parent/depth/workspace when a session row is created before `agent_start`.
- **Goal Mode**: deduplicated `/goal` prompts, added pause/resume and round reset, reset auto-continue on manual run, and fixed ghost background tasks.
- **Runner Reliability**: serialized prompts, restored checkpoints, synced skills, retained durable event receipts with replay dedupe, retried thinking-only empty streams, and suppressed late background wakeups after abort/error.
- **MCP & Tools**: scoped MCP discovery/connections, coalesced cold starts, cancelled async posts, preserved atomic writes/bounded output/complete spill logs, joined background child reports, and retained evidence through compaction.
- **CI**: added GitHub PR check workflow for tests and Linux builds.

## [0.10.0] - 2026-12-11

### Added
- **Generic App Plugin Host & Option A ModeRail (Spec 22)**:
  - Implemented Server-hosted App Plugin runtime (`pkg/appplugin`) with manifest parsing, GitHub/URL/local bundle installer (`installer.go`), `goja` JS backend runtime (`runtime_goja.go`), SQLite/KV/Blob/WebDAV/LLM primitives (`primitives.go`, `pkg/store/app_plugins.go`), REST & WebSocket APIs (`pkg/server/app_plugins_api.go`), and sandboxed iframe UI host (`PluginHostFrame.tsx`, `SettingsAppPlugins.tsx`).
  - Added Option A `ModeRail` (`clients/web/src/features/ModeRail.tsx`) and adaptive Runner filter bar (`ProjectSidebar.tsx`), allowing full-page plugin views, workbench plugin tabs, and URL-persisted plugin navigation (`?plugin=...` / hash).
  - Standardized external plugin ID prefix convention to `nex-plugin-`.

### Fixed
- **Sandboxed App Plugin Asset Serving**: Served sandboxed plugin assets (`sandbox="allow-scripts"`) without requiring cookie/header auth and persisted active plugin view in URL across reloads (`pkg/server/auth.go`, `clients/web/src/core/store.ts`).
- **Inline Plugin Status & Version-Scoped Runner Binary Cache**:
  - Rendered triggered plugin status updates inline in the conversation stream across Web and Mobile (`clients/shared/src/core/reducer.ts`, `ConversationPane.tsx`, `TurnItemRow.tsx`).
  - Scoped SSH deploy runner binary cache by target version to prevent stale cached binaries from being redeployed (`pkg/server/ssh_deploy.go`, `pkg/server/runner_update.go`).

## [0.9.1] - 2026-12-10

### Added
- **Keychain + Touch ID Saved Password Login (`clients/app`, `clients/web`)**:
  - Added macOS Keychain + Touch ID biometric credential storage and quick unlock in `AuthGate.tsx`, backed by `clients/app/biometrics_darwin.go` and Host bridge methods.

### Fixed
- **Reverse-Dial Keepalives**: Stabilized Server ↔ Runner reverse-dial tunnel keepalive handling (`pkg/remote/reverse_dial.go`, `cmd/nex-runner/remote_tunnel.go`).
- **Cron Scheduler & Background Task Wakeups**: Embedded `tzdata` in cron scheduler for reliable timezone evaluation without host tzdb, synced cron deletions and run statistics from runner to server, and suppressed duplicate background task wakeups (`pkg/harness/scheduler/cron.go`, `pkg/harness/tools/bg_tasks.go`, `pkg/server/ws.go`).
- **Sidebar, Teamwork & Status Panel UX**:
  - Excluded hidden cron and stale sessions from sidebar unread/attention badges (`clients/web/src/core/store.ts`, `ProjectSidebar.tsx`).
  - Scoped sidebar team drill-down to parent session, displayed subagent model names, cleaned up plugin status & runner UI (`ConversationStatusPanel.tsx`, `SettingsRunners.tsx`), and removed the sticky context auto-compacted badge above the composer (`clients/shared/src/core/reducer.ts`).

## [0.9.0] - 2026-12-10

### Added
- **Remote Desktop Control (Computer Use & WebRTC Display Streaming, Spec 19)**:
  - End-to-end Computer Use harness (`pkg/harness/computer`, `pkg/harness/display`) with `pion/webrtc` display streaming, WebRTC→MJPEG automatic fallback, HiDPI physical resolution normalization, live display/resolution/FPS switching, on-demand `nex-display` auto-provisioning & GitHub Release install/reinstall, plus standalone fullscreen Remote Control tab (`Open Remote Control`) and macOS `NexCompanion` app.
- **Cross-Runner Delegation & Teamwork (Spec 20)**:
  - Phase 1–3 complete: runner capability/environment probing (`pkg/runner/env_probe.go`), cross-runner subagent delegation, workspace sync (Git snapshot & content-addressable file pool with sensitive-file filtering) and patch return, shared artifact bus, persisted task board & mailbox (`pkg/store/teamwork.go`, `pkg/runner/team_tools.go`), built-in `/teamwork` workflow, and Sidebar drill-down UI (`ProjectSidebar.tsx`).
- **Server → Runner Reverse-Dial Tunnel (Spec 21)**:
  - Implemented `pkg/remote/reverse_dial.go`, `pkg/server/reverse_dial.go`, and `cmd/nex-runner/remote_tunnel.go` enabling Server-initiated outbound reverse-dial connections to NAT/firewalled runners, complete with Settings → Runners configuration UI.
- **Lossless Storage Optimizer & Trace Blob Deduplication**:
  - Deduplicated and sanitized LLM trace payloads, fixed blob reference leaks across checkpoints/archives, and added `OptimizeStorage` (`pkg/store/storage_optimize.go`) exposed in Settings → Storage & backup.
- **Mobile Autocomplete & Remote Sync**:
  - Added `@file`, `#session`, and `/command` composer autocomplete (`clients/shared/src/core/composerAutocomplete.ts`), remote `thinking_effort` / `permission_mode` sync, and compact status badge in `clients/mobile`.
- **Workspace Default & Plugin Observability**:
  - Defaulted workspace path to `$HOME/NexWorkspace` (auto-created if missing), added plugin execution observability in status panels, and added snapshot pruning.

### Changed & Fixed
- **Performance & Correctness Audit (`exp/extreme-audit`)**:
  - Sped up batch event reducer and store ingestion (100x+), pruned dead code, and added Go & TypeScript property-based tests and benchmarks (`pkg/store/store_prop_test.go`, `clients/web/src/__tests__/bug_properties.test.ts`).
- **PTY Terminal & Session UX**:
  - Fixed PTY terminal exit, freeze, and focus bugs, added custom Ghostty terminal themes (`clients/web/src/core/terminalThemes.ts`), rendered inline link-style `#session` references with atomic deletion, and added full multi-runner picker scrolling.
- **Context Compaction, Prompts & Background Tasks**:
  - Preserved observed token counts across microcompact cycles, fixed per-model auto-compact threshold propagation, preserved conversation history on microcompact batch replay with an explicit load-older-history control, persisted user prompts on network/dispatch errors with steer wake backoff, and suppressed duplicate background task wake-up notices after `task_output`.

## [0.8.0] - 2026-12-08

### Added
- **React Native + Expo Mobile App (`clients/mobile`) & Shared Core (`clients/shared`)**:
  - Extracted platform-agnostic core types, reducer, timeline builder, WebSocket client, and bilingual i18n into `@nex/shared`.
  - Built a native iOS/Android mobile client with multi-server switching (tokens stored securely in Keychain/Keystore), iPad split-view layout, Claude-style drawer navigation, runner/workspace picker, collapsible session list, interactive `ask_user` prompts, pull-to-load history, session status badges, and auto-scroll.
- **Chronological Assistant Timeline & Collapsed Process Traces (Web & Mobile)**:
  - Assistant turns now render thinking disclosures, grouped read-only explore steps (`ExploreToolsGroup`), and grouped browser sessions (`BrowserSessionGroup`) in chronological order, and historical multi-turn process traces auto-collapse into a clean summary pill while keeping final prose visible.
- **Storage & Backup Settings (`Settings → Storage & backup`)**:
  - **Overall & per-workspace disk usage**: inspects `main.db`, `archive.db`, content-addressable Zstd `blobs/`, and other files on disk, plus a per-workspace breakdown across active sessions, archived sessions, memories, and referenced blobs (`GET /api/v1/storage/usage`).
  - **Full backup export/import (`.tar.gz`)**: snapshots SQLite databases via `VACUUM INTO`, bundles `main.db`, `archive.db`, `vault.key`, and optional `blobs/` into a `.tar.gz` archive with optional PBKDF2-SHA256 + chunked AES-256-GCM password encryption (`POST /api/v1/backup/export`), and supports validated atomic restore with rollback (`POST /api/v1/backup/import`) plus native desktop save-dialog streaming (`HostService.ExportBackupToFile`).

### Changed
- **Web Access Password & LAN Access moved to Settings → Remote Access**, alongside pairing.
- **All local IPv4 addresses are listed** (private LAN, Tailscale/CGNAT, public) with their interface names instead of at most 4 private addresses.
- **Selectable pairing endpoints**: the pairing card lets you choose which LAN/direct addresses go into the invite, and paired devices only receive the selected addresses.

### Fixed
- **React Error #310 during live Browser Use / Explore tool streaming**: moved `useMemo` hooks above the `tools.length === 1` early return in `BrowserSessionGroup` / `ExploreToolsGroup` (Web) and `BrowserGroupCard` / `ExploreGroupRow` (Mobile), with live group-growth regression tests.
- **Queued follow-up & steer image attachments**: preserved image attachments in `QueuedFollowUp` across queuing, thumbnail display, recall-to-edit, auto-drain (`session.prompt`), promote-to-steer (`session.steer`), and runner `TypeSessionFollowUp`.
- **Desktop Remote Access advertised unreachable LAN URLs**: the desktop embedded server only listens on `127.0.0.1`, yet pairing invites advertised `<LAN IP>:<loopback port>`. LAN and system-Tailscale URLs are now only advertised through the LAN access port when "Allow LAN access" is on.
- **Mobile iOS & Hermes stability**: fixed `crypto.randomUUID` WebSocket send failure on Hermes, improved iOS keyboard avoidance, dismiss gestures, and send key handling.

## [0.7.2] - 2026-12-06

### Added
- **Desktop LAN Access**: Settings → General now offers an opt-in "Allow LAN access" switch for the desktop embedded server, binding an extra `0.0.0.0:<port>` listener (default `18081`) so another Nex desktop app or browser on the LAN can connect directly by URL (`pkg/server/lan_access.go`, `clients/web/src/features/SettingsLANAccess.tsx`).
  - Requires a strong Web access password (≥20 characters with upper-case, lower-case, digit and special characters); while enabled, weak password changes and password removal are refused, with a live policy checklist in the password form.
  - The LAN listener re-checks the strong password on every request, never exposes `/llm-proxy/*`, persists across restarts, and its port is advertised for Remote Access LAN pairing.
- **Per-Runner MCP Install Targets with Cross-Runner Relay**: MCP servers can be installed on selected runners and optionally shared; other runners receive a credential-free relay entry and the Server forwards `mcp.remote_call` to an online install runner. Settings shows per-runner Installed / Via relay / Not installed status, and MCP/Skills workspace visibility is grouped by runner.
- **Workspace Workflows in Slash Autocomplete**: `<workspace>/.nex/workflows/*` now appear in `/` autocomplete via the runner `workflows_list` call.

### Fixed
- **Stream Liveness & Empty Replies**: SSE keepalives (Anthropic `ping`, Responses `response.created`/`in_progress`, `:` comments) now reset the stream idle watchdog (capped at 10 minutes without real progress), and streams that end without content return a retryable `ErrStreamEndedEmpty` instead of a silent empty reply.
- **Linux Runners Survive Reboots**: SSH deploy and `install.sh` install a `systemd --user` service (`Restart=always`) with linger, move connection secrets into a `chmod 600` `runner.env`, and fall back to `nohup` + `@reboot` crontab when linger is unavailable.
- **SSH Deploy from Dev Builds**: Local/dev server builds now resolve the latest GitHub Release runner binary for SSH deploy.

## [0.7.1] - 2026-12-04

### Added
- **Grouped Slash Autocomplete Menu**: Organized `/` autocomplete options into clear `Built-in`, `Workflows`, `Plugins`, and `Skills` sections (`clients/web/src/features/ConversationPane.tsx`).
- **Project Release Workflow**: Added `.nex/workflows/release.md` so `/release patch|minor` automates changelog updates, test verification, tagging, and dual-remote pushing.

### Fixed
- **Runner Auto-Update & Release Manifest Priority**:
  - `PATCH /api/v1/runners/{id}` now immediately dispatches a `when_idle` update when `auto_update` is enabled for an online runner with an available update (`pkg/server/api.go`).
  - `pkg/server/runner_update.go` now compares semver and prefers newer GitHub Release runner manifests over stale local `manifest.json` files.
- **Desktop Session Export**: Added native `HostService.SaveTextFile` (`mygo.Dialog.Save`) so Markdown and `.nex.json` session exports work reliably in Desktop WKWebView (`clients/app/host.go`, `clients/web/src/core/store.ts`).
- **Workflows Settings Tab**: Added `'workflows'` to `SETTINGS_SECTION_SET` so opening Settings → Workflows works cleanly.
- **Conversation History & Autocomplete UX**:
  - Increased initial session event page to 1000 and replaced manual "Load earlier history" button with automatic top-scroll loading while preserving scroll position.
  - Auto-scroll active slash/mention autocomplete item into view on keyboard arrow navigation.

## [0.7.0] - 2026-12-04

### Added
- **Nex Workflows (Built-in Modes, Markdown Templates & Dynamic TS/JS Code Workflows)**:
  - Added `pkg/harness/workflow` with curated built-in featured workflows (`/grill-me` Design Interview, `/boost` Deep Reasoning, `/swarm` Parallel Swarm) and automatic discovery of `<workspace>/.nex/workflows/*.{md,js,ts}` and `~/.nex/workflows/`.
  - Added dynamic TS/JS code workflow runtime powered by `esbuild` + `goja` exposing `wf.step`, `wf.bash`, `wf.agent`, `wf.log`, `wf.args`, and `wf.state`, emitting real-time `workflow_step` events.
  - Added Server `workflows_registry` persistence, `/api/v1/workflows` CRUD endpoints, `ConfigSnapshot` sync to all Runners, Settings → Workflows management UI, dynamic `/` slash autocomplete, and inline Conversation Workflow Progress Card.
- **One-Click In-Place Server Self-Update (No `systemd` Required)**:
  - Added `POST /api/v1/updates/self-update` and `server_can_self_update` capability detection in `/api/v1/updates/check` (`pkg/server/app_update*.go`).
  - Downloads and extracts the matching release binary, atomically swaps the executable with `.bak` backup, and restarts in place via `syscall.Exec` (or `os.Exit(1)` under systemd), with a one-click "Update server" button in `UpdateBanner`.

### Changed & Fixed
- **Lightweight Microcompact Delta Persistence**: Replaced full `compacted_messages` duplication on every `microcompact` event with a tiny `pruned_tool_results` delta map (`pkg/agent`, `pkg/runner`), eliminating hundreds of megabytes of SQLite history bloat and WebSocket 16 MB frame limit disconnects.
- **Paginated Session Events & Payload Stripping**: Added `limit` / `before_seq` pagination to `GET /api/v1/sessions/{id}/events` and stripped client-unused `compacted_messages` / `pruned_tool_results` payloads on the server; Web UI now loads the latest 300 events first with an on-demand "Load earlier history" button.
- **Desktop & Web Memory Bounding**: Bounded Zustand cached `streams` (max 8 inactive) and `sidePaneBySession` (max 12) in `clients/web/src/core/store.ts`, and configured default `GOMEMLIMIT` (512 MiB) and `GOGC=50` in `cmd/nex-app/main_desktop.go`.

## [0.6.6] - 2026-12-03

### Added
- **`turn_end` & `agent_end` JS/TS Hook Lifecycle**: Added `TurnEndHook` / `AgentEndHook` in `pkg/agent` and exposed `nex.on("turn_end", ...)` / `nex.on("agent_end", ...)` plus `ctx.workDir` in `pkg/extension`, enabling plugins to observe turn outcomes and auto-continue on upstream idle timeouts, mid-stream drops, empty responses, and `max_tokens` truncation (with a 20-turn safety cap and abort respect).
- **Local Disk Plugin Hot-Discovery**: Added `DiscoverLocalPlugins` scanning `<workspace>/.nex/plugins` and `~/.nex/plugins` (`.ts`/`.js` files and `index.ts`/`index.js` directories) in `PrepareSession` before Server registry plugins, taking effect on the next prompt with no restart required.
- **Built-in `hook-creator` Skill**: Added embedded built-in skill discovery (`pkg/skills/builtin.go`) shipping `hook-creator` (including the unstable-upstream `auto-continue.ts` recipe) and added `builtin` scope filtering in Settings → Skills.
- **Plugin Editor Presets & Controls**: Added preset templates (`Safety Guard` and `Auto-Continue (Upstream Recovery)`), enable/disable toggle, and edit button in Settings → Plugins.

## [0.6.5] - 2026-12-03

### Added
- **Inline Server Switcher Popover**: Clicking the sidebar Server button now opens an in-place portal popover listing Local mode, saved/recent remote servers, and paired hosts with active checkmarks and one-click switching, plus an "Add new server…" shortcut.
- **Default `http://` Scheme for Server URLs**: Both `NormalizeServerURL` (`clients/app`) and `ServerConnectGate` now accept scheme-less host/IP addresses (e.g. `nex.example.com`, `192.168.1.10:8080`) by defaulting to `http://` while still rejecting invalid schemes.

## [0.6.4] - 2026-12-02

### Added
- **Multiple Relay Servers & Per-Runner Relay Selection**: Added multi-relay support in `HostManager` (concurrent control loops, per-relay status, `StartPairingForRelay`), persisted per-target `relay_url` in SSH targets, and added UI controls in Remote Access & Runner settings to assign a specific relay or leave blank for direct connection.
- **Per-Runner Provider Visibility Isolation**: Added `allowed_runner_ids` to providers so Server `ConfigSnapshot` filters out restricted providers/models and API keys for unauthorized runners, with Runner-aware model filtering and automatic fallback in the chat model picker.
- **Configurable Execution Turn Limits**: Made main chat max turns unlimited (`0`) by default and added unified Settings controls (synced to Runners via `ConfigSnapshot`) for Main Chat, Subagent, Cron, and Goal Mode turn limits.
- **Custom `models.dev` URL & Offline Fallback**: Added configurable `models_dev_url` in Settings, shortened first-lookup timeout with failure cooldown, and made `/api/v1/models/sync` gracefully fall back to local cache or embedded seed when upstream is unreachable.
- **Delete Message & Recall Queued Follow-Up**: Added inline-confirmed message deletion (truncating from selected user message) and a recall-to-edit button on queued follow-up messages.

### Fixed
- **Runner SSH Dropdown Clipping**: Fixed the SSH action menu on the last runner row being clipped by allowing card overflow and automatically opening upward near the viewport bottom.
- **Structured MCP Tools Inspector**: Fixed `mcp_tools` context inspection by separating the MCP namespace preamble from tool definition JSONs (and ensuring newline separation in telemetry).
- **Slash Command Highlighting**: Restricted purple slash highlighting in the composer and user bubbles to known slash commands followed by whitespace/EOL so Unix paths like `/root/...` are no longer highlighted.

## [0.6.3] - 2026-12-02

### Fixed
- **Steer Image Attachments**: Preserved pasted/attached images end-to-end across Web UI optimistic bubbles, `session.steer` WS frames, `POST /api/v1/sessions/{id}/steer`, and Runner `Steer()` / race-fallback execution.
- **Scroll-to-Bottom Alignment & Auto-Scroll on Send**: Centered the floating scroll-to-bottom button with the right status panel reserve padding and automatically scrolled to the bottom when sending messages.

## [0.6.2] - 2026-12-02

### Added
- **Markdown Inline HTML Support**: Added safe allowlisted inline HTML rendering (`<br>`, `<b>`/`<strong>`, `<i>`/`<em>`, `<u>`, `<s>`/`<del>`, `<kbd>`, `<sup>`, `<sub>`) in `MarkdownRenderer` without raw HTML injection.
- **Post-Compaction Model Trajectory Scope & Direct JSON Export**: Scoped the Model Trajectory button and modal to the current post-compaction context cycle by default with an inline toggle to inspect full history, and replaced the raw JSON view toggle with a direct JSON file export button.
- **REST Steer Fallback Endpoint**: Added `POST /api/v1/sessions/{id}/steer` and Runner race recovery so steering messages never drop when WebSocket disconnects or a turn finishes concurrently.

### Fixed
- **Live Steer Interruption & Optimistic UI**: Fixed `Steer()` reliably interrupting both active LLM streams (unblocking HTTP reads immediately and preventing canceled `StreamEventError` drops) and in-flight tool executions, with immediate optimistic user bubble rendering and clean reconciliation on `message_end`, plus corrected the `Alt+Enter` shortcut hint.
- **Auto-Compact Token Accounting**: Aligned pre-flight auto-compaction and `/compact` token calculations with authoritative provider-reported prompt token usage (`lastObservedInputTokens` / `InitialObservedInputTokens`).

## [0.6.1] - 2026-11-30

### Added
- **macOS In-Place DMG Self-Update**: `InstallUpdate` on macOS now silently mounts the notarized `.dmg`, swaps `Nex.app` in-place via `ditto` with rollback protection, unmounts the DMG, and relaunches automatically.
- **Check for Updates in App/Tray Menu & Settings**: Added "Check for Updates…" to the macOS application menu and system tray menu, plus a dedicated check-updates row in Settings → General, and removed raw release-note URL blocks from `UpdateBanner`.
- **Relay Tunnel Option for SSH & One-Liner Installers**: Added a "Connect via Relay tunnel" toggle for both SSH deployment targets (`use_relay`) and zero-SSH one-liner installers (`install.ps1` / `install.sh` `?pair=...`).

### Fixed
- **Desktop Runner Install URL**: Fixed `mygo://localhost` appearing in runner install commands inside the Desktop app by resolving from `activeServerUrl` / `hostInfo.server_url`.
- **Session Config Sync & Telemetry**: Synced per-session model, `thinking_effort`, and `permission_mode` from server as source of truth, and excluded base64 image payloads from token telemetry estimation.

## [0.6.0] - 2026-11-30

### Added
- **Telegram-Style Left Runner/Active Rail & Stable Sidebar**: Moved Runner and Active filtering to a dedicated vertical icon rail with drag-and-drop reordering, customizable per-runner colors, and spatially stable session ordering (no more jumping), plus defaulting new tasks to the filtered runner's `workspace_default`.
- **Desktop Connection Mode & Session Transfer**: Added a Desktop Local / Remote Server mode switcher in Settings, plus `.nex.json` session export (`GET /api/v1/sessions/{id}/export-bundle`) and import (`POST /api/v1/sessions/import`) with automatic RunnerID remapping.
- **Cross-Session Discovery Tools**: Added read-only `list_sessions` and `search_sessions` tools so agents can locate past conversations before calling `read_session_context`.
- **Automation Run History & Dedicated Retention**: Added expandable per-job run history in Settings → Automations (click any run to open and continue the conversation), dedicated `cron_auto_archive_after_days` retention (default 7 days), and automatic hiding of idle cron runs from the main sidebar.
- **Composer & Message Token Highlighting**: Added live syntax highlighting for `/command`, `@file`, and `#session` tokens in both the composer and user message bubbles.
- **Per-Session Side Pane Isolation & Model Auto-Compact**: Isolated right workbench tabs/visibility per session, auto-opened the browser pane at most once per session, added per-model auto-compact thresholds (default 80%), and persisted `FileStateTracker` per session for smoother exact-match edits.

### Fixed
- **Autonomous Cron Execution**: Allowed `PermissionAutonomous` scheduled jobs to execute non-read-only tools without hanging on headless UI approval prompts.
- **Windows Runner Experience**: Preferred PowerShell over WSL `bash.exe`, defaulted workspace to user home instead of `System32`, added Start Menu shortcut in `install.ps1`, hid standalone console in tray mode, and fixed auto-restart task launch.
- **UI & Server Polish**: Allowed `PATCH` in CORS `Access-Control-Allow-Methods` for WKWebView desktop runner renaming, folded errored tools cleanly with a clear `Failed` badge, fixed automation edit modal backdrop opacity, and fixed cron retention select layout.

## [0.5.0] - 2026-11-29

### Added
- **Voice Input (STT)**: End-to-end speech-to-text with server-side OpenAI-compatible `/api/v1/audio/transcribe` proxy (OpenAI, Groq, SiliconFlow, local Whisper), browser Web Speech API fallback, live audio level waveform, `Alt+V` shortcut, retry on error, optional auto-send, and Settings UI.
- **Code-First Browser Automation & MV3 Extension Bridge**: Exposed `browser.*` helpers inside the `codemode` Goja sandbox for single-turn multi-step browser automation, added the `clients/browser-ext` Manifest V3 extension (`Nex Browser Bridge`) + local WebSocket `BridgeServer`, `extension_bridge` mode in Settings, and release zip packaging (`nex-browser-ext-v0.5.0.zip`).
- **Zero-SSH Runner Installers**: Added `GET /api/v1/runners/install.ps1` (Windows PowerShell, auto Windows Service or no-UAC Scheduled Task) and `GET /api/v1/runners/install.sh` (Linux/macOS), with one-click copy cards in Settings → Runners.
- **Runner Restart & Embedded Hot-Restart**: Added `POST /api/v1/runners/{id}/restart` with confirmation modal, in-process hot-restart and panic recovery for Desktop's `run_desktop_embedded` runner, and remote restart support for online runners.
- **Staged Server Deploys**: CI now stages new server binaries on disk without interrupting active conversations and surfaces a "New server build ready · Restart & apply" banner in `UpdateBanner`.
- **Live Runner Latency & Per-Runner Update Policy**: Added live WebSocket RTT latency badge and on-demand speedtest, per-runner `auto_update` / `update_mode` (`self_update` / `scp`) configuration, and macOS Developer ID runner signing with guided Full Disk Access UI.

### Fixed
- **Persistent RunnerID Across Container Restarts**: Persisted auto-generated `RunnerID` to `<DataDir>/runner_id` so Docker/Kubernetes container hostname changes no longer orphan historical sessions.
- **Systemd Restart Compatibility**: Exited with non-zero status on server/runner restart so systemd restarts cleanly under both `Restart=on-failure` and `Restart=always`.
- **MCP & Update Reliability**: Preserved discovered local MCP servers across `SyncServers`, gzip-compressed runner binary downloads with extended timeouts, and collapsed SSH runner actions into a cleaner dropdown menu.

## [0.4.1] - 2026-11-28

### Added
- **Desktop & Server Self-Updater**: Cross-platform GitHub Release auto-check, optional auto-download, skip-version persistence, and install prompt across `UpdateBanner`, `AboutModal`, and Settings update preferences.
- **macOS Release Code Signing & Notarization**: Added conditional Developer ID code signing and Apple Notarization (`NEX_ENABLE_MAC_SIGN`) to GitHub Release CI workflows.

### Changed
- **Versioned Release Artifacts**: Added `v${VERSION}` tags to all server tarballs, standalone runner/relay binaries, and desktop/mobile release asset filenames.
- **Runner & Update Version Badges**: Injected base SemVer + `buildSHA` in CI and formatted Runner and target update badges as `vX.Y.Z(sha)`.

### Fixed
- **MCP Credentials Vault & Workspace Dir**: Injected Nex Credentials Vault environment variables (`ResolveEffectiveEnv`) and workspace `cmd.Dir` into runner-local `.mcp.json` stdio MCP subprocesses.

## [0.4.0] - 2026-11-28

### Added
- **Autonomous Goal Mode**: Multi-round autonomous Goal Mode with independent verifier, `ConfigSnapshot` sync, inline `GoalDivider`, and Web UI controls.
- **Conversational `/schedule` Automations**: Natural-language `/schedule` creation, per-job model selection, manual test-run, and redesigned Automations Settings UI.
- **Auto-Discovered MCP & Lazy Catalog Hydration**: Automatic discovery of workspace `.mcp.json` and user `~/.nex/mcp.json` / `~/.claude/mcp.json` servers with hot merge, plus on-demand `ListTools` lazy hydration in `codemode` (`searchTools` / `describeTool`) and object-argument support.
- **Multi-Runner Sidebar & Appearance**: Runner filter chips with Morandi tinted or minimal border badge styles (configurable in Appearance), Active & Unread section, recency-sorted smart-collapsing projects, and time-bucketed Recent view.
- **Runner Rename & Delete Confirmation**: Sticky inline runner renaming (`PATCH /api/v1/runners/{id}`) preserved across reconnects, plus confirmation dialog before removing runners.
- **Usage Analytics Trend Chart**: Interactive hourly (`24h`) and daily (`7d` / `30d`) stacked Token / Cost / Turns SVG chart with token composition bar, hover inspector, and provider display names.
- **Update Check & Bilingual Docs**: Server & Desktop update check API integrated into the About modal, plus comprehensive English and Chinese READMEs (`README.md` and `README.zh-CN.md`).

### Changed
- **Default Permission Mode & Persistence**: Changed default permission mode to `interactive` (confirm before changes) and persisted user selection in `localStorage`.
- **Model & Provider UX**: Removed auto-seeded placeholder `anthropic`/`openai` providers on fresh startup, hid internal Provider ID input, removed redundant inline model rename button, distinguished Add vs Edit model modal titles, and exposed `PDF`, `Tools`, and `Prompt Cache` capability toggles.
- **Question Card UX**: Single-select options now auto-advance to the next question or auto-submit on the last question, and question prompts render only inside conversation views (not over Settings).
- **SSH Runner Deployment**: Unified runner connect actions inside modal and streamlined deployment to version-matched GitHub Release downloads (`remote_install` or local download + SCP).
- **Conversation Timeline**: Folded intermediate tool-calling narration into a single `WorkGroup` per turn, enabled editing sent messages in the main composer, and kept the abort button visible while running.

### Fixed
- **Relay `server_proxy` Routing**: Routed `server_proxy` LLM providers over the Runner's active `ServerWSURL` origin so E2EE relay runners work without direct LAN access.
- **Runner Self-Update & Desktop**: Bypassed lingering idle PTYs on manual runner upgrades, surfaced draining workload details, injected Desktop version into embedded server/runner, defaulted workspace to `$HOME`, and protected embedded runner from deletion.
- **Web UI & Input**: Fixed Tailwind v4 `.dark` mode contrast, prevented IME Enter confirmation from prematurely sending messages on Safari/WKWebView, deduplicated identical assistant `message_end` events, fixed absolute file preview paths with visible load/error states, fixed literal `{path}` placeholder in Global Instructions heading, and restored macOS titlebar double-click maximize.

## [0.3.0] - 2026-11-24

### Added
- **About Modal**: Added About Nex modal in the Help menu displaying brand logo, version, conditional debug build hash, and keyboard shortcuts.
- **Stream Resilience & Error Banner**: Added resettable stream idle timeout, zero-delta retry, and a compact ZCode-style stream error banner with Show details, Copy, and Dismiss controls.
- **Inline Compaction Divider & Context Meter Refresh**: Rendered inline collapsible compaction dividers in the conversation timeline and preserved post-compaction context breakdown, inline inspection, and turn tick rail cues.
- **Detached Background Tasks**: Decoupled background `bash` and subagents from foreground abort with per-task stop controls.
- **Agent & Tool Performance**: Capped large-window compaction thresholds, spilled `bash` output at 16KB, and accelerated `grep` using `rg` when available.
- **Web UI Ergonomics**: Auto-linked bare `http(s)://` URLs in Markdown rendering and collapsed thinking/tool execution details by default during streaming with a 1-line thinking preview.

### Changed
- **Docker Build Performance**: Switched to native `BUILDPLATFORM` Go cross-compilation, BuildKit GHA cache, `node:24-bookworm-slim` web-builder, and `.dockerignore` (reducing Docker CI build time by ~92%).
- **Branch Session Naming**: Prefixed forked session titles with `branch of ` instead of trailing `(branch)`.
- **Running Timer**: Displayed whole-second elapsed duration (`1s`, `2s`) instead of tenths of a second.

### Fixed
- **Orphaned Sessions & Subagent Abort**: Reconciled orphaned running sessions, cascaded abort to subagents, finalized child sessions before parent `agent_end`, and sealed dangling tool calls.
- **Runner Status & Auth**: Fixed stale runner online status, legacy update detection, succeeded badge TTL, and co-located local runner auth.
- **Telemetry & Reload Timer**: Ordered session turn telemetry chronologically by `recorded_at` and normalized event timestamps on reload so running timers do not reset.
- **Web UI**: Fixed Help menu outside-click handling so "About Nex" opens reliably, isolated composer image attachments per session, and removed accidental `$` prefix before skill names in Settings → Skills.
- **Skills Discovery**: Parsed YAML multiline block scalars (`|` and `>`) in `SKILL.md` frontmatter.
- **Build Scripts**: Used POSIX `wc -c` in `gen-runner-manifest.sh` for Alpine BusyBox compatibility.

## [0.2.0] - 2026-11-24

### Added
- **Image Generation & Classifier (Jev / System One)**:
  - Unified `ModelType` (`chat` / `image` / `classifier`), `ImageProvider` (OpenAI, OpenRouter, Grok/xAI, MiniMax), and `ClassifierProvider` (TypeSafe System One / local `llama.cpp`).
  - Built-in `generate_image` tool (text-to-image & reference editing, auto-saved to `.nex/generated/` with inline image rendering) and `codemode` `models.generateImages()` / `models.classify()` / `image()` bridge.
  - Multi-provider single-active profiles, connection tests (`POST /api/v1/image/test`, `POST /api/v1/classifier/test`), and Jev Guardrail / Auto Router toggles in Settings → Providers & Models.
- **Runner Self-Update & Windows Experience**:
  - Runner self-update engine with idle drain, watchdog rollback, cross-platform binary swap, compatibility gating, and batch upgrade UI.
  - Pure-Go Windows UAC elevation, Task Scheduler autostart, and Win32 system tray.
- **Runner Auth Hardening & Intranet Relay Tunnel**:
  - Persistent runner pairing auth, secret rotation API, paired-device token support, and `nex://pair` intranet & `nex-relay` E2EE tunnel connection.
- **Encrypted CLI Credentials Vault**:
  - Multi-runner encrypted CLI credentials vault, output redactor, and Settings management UI.
- **Global Instructions (`AGENTS.md`) Editor**:
  - `GET/PUT /api/v1/instructions/global` with Settings UI editor and automatic sync to Runners.
- **Conversation & UI Enhancements**:
  - Immediate mid-stream `Steer` interruption (`Loop.Steer` cancels active LLM stream and pivots immediately).
  - In-place message edit-and-resend (`POST /api/v1/sessions/{id}/truncate`), inline session title rename, and fullscreen image/PDF overlay modal with bottom zoom/rotate bar.
  - Inline `QuestionCard`, auto-growing composer, per-session `thinking_effort` isolation, HTTP gzip, and tail-window session rendering.

### Changed
- **Prompt Cache Optimization**: Removed volatile `Today's date` and `# gitStatus` from system prompts and reordered sections (`core` → `instructions` → `skills` → `mcp` → `environment`) for maximum prefix-cache hit rate.
- Renamed legacy `zcode-*` CSS classes/animations to `nex-*` and cleaned branding references from source.

### Fixed
- Auto-append `/v1` for bare-origin BaseURLs on image and classifier endpoints.
- Sync `MultimodalSettings` in `ConfigSnapshot` from Server to Runners.
- Preserve user-renamed session titles when ingesting runner `SessionMeta`.
- Decouple `ImagePreviewModal` image transform from dialog entrance animation so zoom and rotate controls work reliably.
- Mint short-lived download tokens for runner binary fallback URLs.

## [0.1.2] - 2026-11-23

### Fixed
- Desktop builds are split by runner: macOS `.dmg` now builds on `macos-latest`, Linux/Windows on `ubuntu-latest`, and Android APK/AAB on a runner with JDK 21 + Android SDK.
- App bundles (`mygo.json` / `clients/web/package.json`) now inherit the release version via `scripts/set-app-version.sh` instead of a hardcoded `0.3.0`.

### Added
- iOS Simulator `.app` is published as `nex-ios-simulator.app.zip`; a signed device IPA will be added once Apple signing credentials are available.
- `scripts/build-clients.sh` now supports per-platform targets (`desktop-macos`, `desktop-linux`, `desktop-windows`).
- Release job aggregates every build job's artifacts and publishes `latest.json` + `SHA256SUMS.txt` alongside them.

## [0.1.1] - 2026-11-23

### Added
- Dockerfiles for `nex-server` (`deploy/Dockerfile.server`) and `nex-relay` (`deploy/Dockerfile.relay`) with multi-arch (`linux/amd64`, `linux/arm64`) GHCR publishing.
- `-version` flag and `ldflags` version injection for `nex-server` and `nex-relay`.
- `version.json` in packaged server distributions and `latest.json` update manifest in release artifacts for in-app update checks.
- Desktop (macOS/Linux/Windows) and mobile (Android APK / iOS IPA) build jobs in GitHub Actions workflow.
- `CHANGELOG.md` release history.

### Fixed
- Docker builds now set `GOTOOLCHAIN=auto` so the Go version required by `go.mod` is used automatically.

## [0.1.0] - 2026-11-23

### Added
- Remote Access: system Tailscale probe, on-demand `nex-tsnet` sidecar, relay screencast adaptation, sleep guard, E2EE multi-path tunnel proxy, offline QR pairing, and paired host switcher.
- Web UI: ZCode-aligned chat loading indicator (`ChatLoading`), Settings UI, Markdown export, Cmd+K command palette, full-text session search, and turn checkpoint/rewind.
- Capabilities: Plan mode approval loop, built-in `websearch`, pure-Go PDF reading, persistent memory system, Skills discovery, and MCP manager.
- Multi-platform `nex-server` packaging and `nex-runner` / `nex-relay` binaries.
