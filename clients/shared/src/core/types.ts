export interface KnownRepoHint {
  path: string;
  remote_url: string;
  branch?: string;
}

export interface RunnerEnvironmentProfile {
  os: string;
  arch: string;
  cpu_cores: number;
  memory_gb?: number;
  gpu?: string;
  has_gui: boolean;
  browser_ready: boolean;
  toolchains?: Record<string, string>;
  local_mcps?: string[];
  known_repos?: KnownRepoHint[];
}

export interface RunnerRecord {
  id: string;
  name: string;
  hostname: string;
  os: string;
  arch: string;
  shell: string;
  version: string;
  tags: string[];
  status: 'online' | 'offline';
  last_seen_at: number;
  synced_config_rev: number;
  workspace_default: string;
  auto_update?: boolean;
  update_mode?: 'self_update' | 'scp';
  color?: string;
  description?: string;
  delegation_policy?: 'allow' | 'read_only' | 'deny';
  environment?: RunnerEnvironmentProfile;
  build_sha?: string;
  binary_sha256?: string;
  protocol_version?: number;
  capabilities?: string[];
  is_dev?: boolean;
  elevated?: boolean;
  full_disk_access?: boolean;
  app_path?: string;
  update_status?: 'up_to_date' | 'update_available' | 'update_required' | string;
  update_reason?: string;
  target_version?: string;
  target_build_sha?: string;
  update_phase?: string;
  update_progress?: number;
  update_message?: string;
  update_error?: string;
  incompatible?: boolean;
  latency_ms?: number;
  latency_updated_at?: number;
}

export interface TeamTaskRecord {
  id: string;
  root_session_id: string;
  title: string;
  description?: string;
  status: 'pending' | 'in_progress' | 'completed' | 'failed' | 'blocked';
  assignee_runner_id?: string;
  assignee_session_id?: string;
  depends_on?: string[];
  result_summary?: string;
  created_at: number;
  updated_at: number;
}

export interface TeamMailRecord {
  id: string;
  root_session_id: string;
  from_session_id: string;
  from_runner_id?: string;
  to_session_id?: string;
  to_role?: string;
  subject?: string;
  body: string;
  read_at?: number;
  created_at: number;
}

export interface ProviderRecord {
  id: string;
  name: string;
  driver: 'openai_responses' | 'openai_chat' | 'anthropic';
  base_url: string;
  api_key: string;
  proxy_mode: 'direct' | 'server_proxy';
  allowed_runner_ids?: string[];
  enabled: boolean;
}

export interface PricingTier {
  context_over_tokens: number;
  input_per_1m: number;
  output_per_1m: number;
  cache_read_per_1m?: number;
  cache_write_per_1m?: number;
}

export interface ModelPricing {
  input_per_1m: number;
  output_per_1m: number;
  cache_read_per_1m: number;
  cache_write_per_1m: number;
  tiers?: PricingTier[];
}

export type ThinkingEffort = '' | 'minimal' | 'low' | 'medium' | 'on' | 'high' | 'xhigh' | 'max' | (string & {});

export interface ModelMeta {
  id: string;
  provider_id: string;
  display_name: string;
  source: string;
  context_window: number;
  max_output_tokens: number;
  auto_compact_threshold_pct?: number;
  supports_vision: boolean;
  supports_pdf: boolean;
  supports_audio?: boolean;
  supports_video?: boolean;
  supports_tools: boolean;
  supports_reasoning: boolean;
  supports_caching: boolean;
  reasoning_levels?: string[];
  reasoning_map?: Record<string, string>;
  pricing: ModelPricing;
}

export interface MultimodalProviderProfile {
  id: string;
  name: string;
  driver: string;
  base_url: string;
  api_key?: string;
  models?: string[];
}

export const paletteKeys = ['background', 'sidebar', 'surface', 'foreground', 'secondary', 'accent', 'selection', 'border'] as const;
export type Palette = Record<typeof paletteKeys[number], string>;
export interface InterfaceTheme {
  id: string;
  name: string;
  light: Palette;
  dark: Palette;
}

export interface RecentModelEntry {
  provider_id: string;
  model_id: string;
  last_used_at: number;
  pinned?: boolean;
}

export interface UserPreferences {
  theme: 'dark' | 'light' | 'system';
  interface_theme?: string;
  custom_themes?: InterfaceTheme[];
  accent_color?: 'cobalt' | 'indigo' | 'emerald' | 'amber' | 'rose' | 'graphite' | string;
  code_theme: string;
  terminal_theme?: string;
  terminal_font_size?: number;
  terminal_cursor_style?: 'block' | 'bar' | 'underline' | string;
  terminal_cursor_blink?: boolean;
  terminal_scrollback?: number;
  terminal_smooth_scroll?: boolean;
  terminal_shell?: 'auto' | 'bash' | 'zsh' | string;
  font_family: string;
  mono_font_family: string;
  expand_thinking: boolean;
  show_live_process?: boolean;
  runner_badge_style?: 'tinted' | 'neutral';
  runner_order?: string[];
  pinned_runner_ids?: string[];
  pinned_projects?: string[];
  provider_order?: string[];
  model_order?: Record<string, string[]>;
  model_efforts?: Record<string, string>;
  draft_models_by_scope?: Record<string, string>;
  recent_models?: RecentModelEntry[];
  auto_archive_after_days: number;
  cron_auto_archive_after_days?: number;
  memory_auto_extract?: boolean;
  memory_auto_dream?: boolean;
  memory_archive_retention_days?: number;
  memory_provider_id?: string;
  memory_model_id?: string;
  title_auto_rename?: boolean;
  title_provider_id?: string;
  title_model_id?: string;
  browser_enabled?: boolean;
  browser_mode?: 'managed_cdp' | 'attach_cdp' | string;
  browser_headless?: boolean;
  browser_profile_mode?: 'persistent' | 'ephemeral' | string;
  browser_attach_url?: string;
  browser_executable_path?: string;
  browser_download_mirror?: string;
  browser_allowed_domains?: string[];
  browser_blocked_domains?: string[];
  computer_enabled?: boolean;
  computer_mode?: 'companion' | 'host' | 'sandbox' | string;
  computer_max_long_edge?: number;
  computer_auto_screenshot?: boolean;
  computer_stream_fps?: number;
  computer_stream_quality?: number;
  display_browser_webrtc?: boolean;
  display_codec?: 'auto' | 'h264' | 'h265' | 'av1' | string;
  display_max_fps?: number;
  display_max_bitrate_kbps?: number;
  display_ice_servers?: Array<{ urls: string[]; username?: string; credential?: string }>;
  display_download_mirror?: string;
  notify_enabled?: boolean;
  notify_on_complete?: boolean;
  notify_on_input?: boolean;
  notify_only_background?: boolean;
  image_mode?: 'provider' | 'standalone' | string;
  image_driver?: 'openai_images' | 'openrouter_images' | 'xai_images' | 'minimax_images' | string;
  image_base_url?: string;
  image_api_key?: string;
  image_provider_id?: string;
  image_model_id?: string;
  classifier_mode?: 'provider' | 'standalone' | string;
  classifier_driver?: 'typesafe_system_one' | 'openrouter_system_one' | string;
  classifier_provider_id?: string;
  classifier_model_id?: string;
  classifier_base_url?: string;
  classifier_api_key?: string;
  jev_auto_approve_enabled?: boolean;
  jev_auto_router_enabled?: boolean;
  image_providers?: MultimodalProviderProfile[];
  active_image_provider_id?: string;
  active_image_model_id?: string;
  image_acp_agents?: Record<string, boolean>;
  classifier_providers?: MultimodalProviderProfile[];
  active_classifier_provider_id?: string;
  active_classifier_model_id?: string;
  chat_max_turns?: number;
  subagent_max_turns?: number;
  cron_max_turns?: number;
  goal_max_rounds?: number;
  goal_max_turns_per_round?: number;
  goal_max_consecutive_no_progress?: number;
  goal_verifier_provider_id?: string;
  goal_verifier_model_id?: string;
  auto_check_updates?: boolean;
  auto_download_updates?: boolean;
  skipped_update_version?: string;
  stt_enabled?: boolean;
  stt_engine?: 'auto' | 'api' | 'browser' | string;
  stt_base_url?: string;
  stt_api_key?: string;
  stt_model?: string;
  stt_language?: string;
  stt_auto_send?: boolean;
  web_search_backend?: 'auto' | 'duckduckgo' | 'searxng' | 'deepseek' | string;
  web_search_searx_url?: string;
  web_search_provider_id?: string;
  models_dev_url?: string;
}

export type ClientNotificationKind =
  | 'task_completed'
  | 'question'
  | 'approval'
  | 'plan_approval'
  | 'browser_handoff'
  | 'computer_handoff';

export interface ClientNotificationPayload {
  session_id: string;
  runner_id?: string;
  kind: ClientNotificationKind;
  session_title?: string;
  title?: string;
  body?: string;
  tool_name?: string;
  request_id?: string;
}

export interface InAppNotificationToast {
  id: string;
  kind: ClientNotificationKind;
  sessionId: string;
  title: string;
  body: string;
  createdAt: number;
}

export interface AgentProfile {
  id?: string;
  slug: string;
  display_name: string;
  description: string;
  system_prompt: string;
  model_ref: string;
  thinking_effort: string;
  tools_allow: string[];
  max_turns: number;
  isolation_mode: 'shared' | 'worktree';
}

export interface SkillRecord {
  id?: string;
  name: string;
  description: string;
  content_md: string;
  scope: string;
  target_runners: string[];
  enabled: boolean;
}

export interface DiscoveredSkill {
  name: string;
  description: string;
  scope: 'workspace' | 'user' | 'registry' | 'builtin' | string;
  source_kind: string;
  source_dir: string;
  file_path: string;
  workspace_path?: string;
  content_md?: string;
  license?: string;
  compatibility?: string;
  disable_model_invocation?: boolean;
  has_scripts?: boolean;
  has_references?: boolean;
  has_assets?: boolean;
  shadowed_by?: string;
  global_enabled: boolean;
  workspace_enabled: boolean;
  workspace_overridden: boolean;
  workspace_overrides?: Record<string, boolean>;
}

export type ExternalSessionSource = 'claude' | 'codex' | 'pi' | 'zcode';

export interface ExternalDiscoveredSession {
  id: string;
  source: ExternalSessionSource;
  file_path: string;
  title: string;
  workspace_path?: string;
  model?: string;
  message_count: number;
  created_at: number;
  updated_at: number;
  file_size: number;
  archived?: boolean;
}

export interface ExternalSkill {
  name: string;
  dir_name: string;
  description: string;
  agent: 'claude' | 'codex' | 'pi' | 'zcode' | 'agents' | 'cursor' | 'gemini' | 'opencode' | string;
  source_scope: 'user' | 'workspace' | string;
  source_kind: string;
  source_path: string;
  file_path: string;
  is_dir: boolean;
  has_scripts?: boolean;
  has_references?: boolean;
  has_assets?: boolean;
  exists_in_global: boolean;
  exists_in_workspace: boolean;
}

export interface ImportedSkillOutcome {
  name: string;
  source_path: string;
  target_path?: string;
  status: 'imported' | 'skipped' | 'error';
  reason?: string;
}

export interface ImportSkillsResult {
  target_scope: string;
  target_dir: string;
  imported_count: number;
  skipped_count: number;
  failed_count: number;
  items: ImportedSkillOutcome[];
}

export interface WorkflowRecord {
  id: string;
  name: string;
  title?: string;
  description: string;
  kind: 'prompt' | 'code';
  body: string;
  thinking_effort?: string;
  permission_mode?: string;
  enabled: boolean;
  updated_at?: number;
}

export interface WorkflowStepEntry {
  workflow_name: string;
  step_id: string;
  step_name: string;
  status: 'running' | 'completed' | 'failed';
  duration_ms?: number;
  output?: string;
  error?: string;
}

export interface PluginRecord {
  id?: string;
  name: string;
  source_ts: string;
  compiled_js?: string;
  compiled_js_hash?: string;
  scope: string;
  target_runners: string[];
  enabled: boolean;
}

export type MCPExposure = 'codemode' | 'deferred' | 'direct' | 'hidden';

export interface MCPToolEntry {
  namespace: string;
  name: string;
  full_name: string;
  description?: string;
  read_only?: boolean;
  host_mode?: string;
}

export interface MCPProbeResult {
  name: string;
  status: 'connected' | 'error' | 'disabled' | string;
  tool_count: number;
  tools?: MCPToolEntry[];
  error?: string;
  stderr_tail?: string;
  latency_ms: number;
  checked_at: number;
}

export interface MCPServerRecord {
  id?: string;
  name: string;
  description?: string;
  host_mode: 'runner_local' | 'server_hosted' | 'runner_relay';
  transport: 'stdio' | 'http';
  command: string;
  args: string[];
  env: Record<string, string>;
  url: string;
  headers?: Record<string, string>;
  exposure?: MCPExposure;
  scope: 'global' | 'workspace' | 'runner' | string;
  workspace_path?: string;
  workspace_overrides?: Record<string, boolean>;
  target_runners: string[];
  /** runner_local only: expose tools to non-install runners via Server relay. */
  share_remote?: boolean;
  idle_ttl_sec: number;
  enabled: boolean;
  catalog_cache?: MCPToolEntry[];
  last_status?: 'connected' | 'disconnected' | 'error' | 'disabled' | string;
  last_error?: string;
  last_checked_at?: number;
}

export interface CredentialEntry {
  key: string;
  value?: string;
  value_hint?: string;
  has_value?: boolean;
  clear_value?: boolean;
  note?: string;
}

export type CredentialStorageMode = 'server_synced' | 'runner_local';
export type CredentialUsagePolicy = 'all' | 'chat_only' | 'cron_explicit';
export type CredentialScope = 'global' | 'workspace' | 'runner';

export interface CredentialRecord {
  id: string;
  name: string;
  description?: string;
  preset?: string;
  storage_mode: CredentialStorageMode;
  usage_policy: CredentialUsagePolicy;
  scope: CredentialScope;
  workspace_path?: string;
  target_runners?: string[];
  entries: CredentialEntry[];
  runner_overrides?: Record<string, CredentialEntry[]>;
  probe_command?: string;
  enabled: boolean;
  updated_at?: number;
}

export interface CredentialProbeResult {
  ok: boolean;
  exit_code: number;
  output?: string;
  error?: string;
  latency_ms: number;
}

export interface CronJobRecord {
  id?: string;
  runner_id: string;
  title: string;
  cron_expr: string;
  timezone: string;
  prompt: string;
  workspace_path: string;
  provider_id?: string;
  model_id?: string;
  thinking_effort?: string;
  permission_mode: string;
  credential_ids?: string[];
  source_plugin_id?: string;
  target_session_id?: string;
  agent_profile_slug?: string;
  recurring: boolean;
  max_runs: number;
  run_count?: number;
  enabled: boolean;
  last_run_at?: number;
}

export interface SessionRecord {
  id: string;
  runner_id: string;
  parent_session_id?: string;
  parent_tool_call_id?: string;
  depth: number;
  title: string;
  workspace_path: string;
  worktree_id?: string;
  project_path?: string;
  agent_profile_slug: string;
  model_id: string;
  provider_id: string;
  thinking_effort?: string;
  permission_mode: 'full_access' | 'interactive' | 'autonomous' | 'read_only' | 'plan';
  acp_mode?: string;
  source_plugin_id?: string;
  external_key?: string;
  sidebar_visibility?: 'default' | 'attention_only' | 'hidden';
  status: string;
  latest_context_tokens: number;
  context_window_limit: number;
  has_teamwork?: boolean;
  created_at: number;
  updated_at: number;
  last_active_at: number;
  archived_at?: number;
}

export interface ContextCategoryItem {
  category: 'messages' | 'system_tools' | 'system_prompt' | 'mcp_tools' | 'skills' | 'meta_context';
  bytes: number;
  tokens: number;
  pct: number;
  blob_hash?: string;
  inline_content?: string;
}

export interface TurnTelemetry {
  id: string;
  session_id: string;
  turn_idx: number;
  runner_id: string;
  provider_id: string;
  model_id: string;
  trigger_source: string;
  context_window: number;
  total_context_tokens: number;
  window_utilization_pct: number;
  input_tokens: number;
  output_tokens: number;
  reasoning_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  cache_hit_rate_pct: number;
  estimated_cost_usd: number;
  cache_saved_usd: number;
  breakdown: ContextCategoryItem[];
  system_prompt_blob_hash?: string;
  raw_trace_blob_hash?: string;
  ttft_ms: number;
  duration_ms: number;
  recorded_at: number;
}

export interface TodoItem {
  content: string;
  status: 'pending' | 'in_progress' | 'completed';
  priority?: 'high' | 'medium' | 'low';
}

export type GoalPhase =
  | 'started'
  | 'round_start'
  | 'verifying'
  | 'round_verified'
  | 'completed'
  | 'failed'
  | 'aborted'
  | 'max_rounds'
  | 'blocked';

export interface GoalEntry {
  id: string;
  index: number;
  title: string;
  status: 'running' | 'completed' | 'failed' | 'aborted' | 'blocked';
  phase?: GoalPhase;
  round?: number;
  maxRounds?: number;
  lastVerdict?: string;
  missingItems?: string[];
  error?: string;
  startedAt: number;
  completedAt?: number;
  completedTodos: number;
  totalTodos: number;
}

export interface GoalDividerCard {
  goalId: string;
  phase: GoalPhase;
  round?: number;
  maxRounds?: number;
  achieved?: boolean;
  verdict?: string;
  missingItems?: string[];
  nextStep?: string;
  error?: string;
  objective?: string;
}

export interface ToolCallCard {
  id: string;
  name: string;
  argsText: string;
  status: 'running' | 'completed' | 'error';
  streamOutput: string;
  finalOutput?: string;
  images?: ChatImageBlock[];
  diff?: string;
  additions?: number;
  deletions?: number;
}

export interface ChatImageBlock {
  mime_type: string;
  data_b64?: string;
  image_url?: string;
}

export interface ComposerAttachment {
  id: string;
  name: string;
  mimeType: string;
  dataB64: string;
  previewUrl: string;
  size: number;
}

export interface ComposerFileAttachment {
  id: string;
  name: string;
  relPath?: string;
  absPath?: string;
  size?: number;
  status: 'uploading' | 'done' | 'error';
  error?: string;
}

export interface CompactionCard {
  status: 'compacting' | 'completed' | 'skipped' | 'failed';
  reason?: string;
  beforeMessages?: number;
  afterMessages?: number;
  beforeTokens?: number;
  afterTokens?: number;
  summary?: string;
  error?: string;
}

export type AssistantTimelinePart =
  | {
      id: string;
      kind: 'thinking';
      text: string;
      streaming?: boolean;
      startedAt?: number;
      endedAt?: number;
    }
  | {
      id: string;
      kind: 'text';
      text: string;
      streaming?: boolean;
    }
  | {
      id: string;
      kind: 'tool';
      toolCallId: string;
    };

export interface PluginStatusCard {
  key: string;
  badge: string;
}

export interface BackgroundNoticeCard {
  kind: 'command' | 'subagent';
  taskId: string;
  status: string;
  exitCode?: number;
  command?: string;
  output?: string;
}

export interface ExternalContextSyncCard {
  sender: string;
  text: string;
  sourcePluginId?: string;
  timestamp?: number;
}

export interface ChatTurnItem {
  id: string;
  seq?: number;
  startSeq?: number;
  role: 'user' | 'assistant' | 'compaction' | 'goal' | 'plugin' | 'background';
  text: string;
  thinking: string;
  /** Ordered stream of thinking, user-facing prose, and tool references for chronological turn rendering. */
  parts?: AssistantTimelinePart[];
  images?: ChatImageBlock[];
  toolCalls: ToolCallCard[];
  compaction?: CompactionCard;
  goalDivider?: GoalDividerCard;
  pluginStatus?: PluginStatusCard;
  externalContext?: ExternalContextSyncCard;
  backgroundNotice?: BackgroundNoticeCard;
  streaming?: boolean;
  optimistic?: boolean;
}

export type ApprovalScopeKind = 'workspace_edits' | 'command_prefix' | 'tool' | 'acp_always';

export interface PendingApproval {
  approvalId: string;
  sessionId: string;
  runnerId: string;
  toolCallId: string;
  toolName: string;
  argsJson: string;
  childSessionId?: string;
  targetRunnerId?: string;
  targetRunnerName?: string;
  /** Real directory that write/edit calls may inherit for the rest of the session (empty = not eligible). */
  approvalDirectory?: string;
  /** Optional Runner-computed session scope grant (workspace edits, bash command prefix, tool, or ACP always). */
  approvalScopeKind?: ApprovalScopeKind;
  approvalScopeLabel?: string;
  /** Optional high-risk warning produced by the Runner deterministic bash policy. */
  approvalWarning?: string;
  /** Only true when the Runner can switch this in-flight run to full access (ACP/legacy runners omit it). */
  canSwitchToFullAccess?: boolean;
}

export interface UIPromptOption {
  label: string;
  description?: string;
}

export interface UIPromptQuestion {
  id?: string;
  header?: string;
  question: string;
  message?: string;
  kind?: 'select' | 'confirm' | 'input';
  options?: UIPromptOption[];
  multiSelect?: boolean;
  allowCustom?: boolean;
  placeholder?: string;
  defaultValue?: string;
}

export interface PendingUIPrompt {
  requestId: string;
  sessionId: string;
  runnerId: string;
  kind: 'select' | 'confirm' | 'input';
  header?: string;
  title: string;
  message?: string;
  placeholder?: string;
  options?: string[];
  optionItems?: UIPromptOption[];
  multiSelect?: boolean;
  allowCustom?: boolean;
  questions?: UIPromptQuestion[];
  defaultValue?: string;
}

export interface DirEntry {
  name: string;
  rel_path: string;
  kind: 'dir' | 'file' | 'symlink';
  size: number;
  mod_time_ms: number;
  git_ignored: boolean;
  git_status?: string;
}

export interface BrowseDirEntry {
  name: string;
  path: string;
  is_symlink?: boolean;
}

export interface BrowseDirsResult {
  current_path: string;
  parent_path: string;
  home_path: string;
  entries: BrowseDirEntry[];
}

export interface FilePreview {
  rel_path: string;
  name: string;
  preview_as: 'text' | 'markdown' | 'image' | 'binary';
  language?: string;
  mime_type?: string;
  content?: string;
  total_size: number;
  truncated: boolean;
  sha256?: string;
}

export interface GitFileChange {
  rel_path: string;
  status: string;
  staged?: boolean;
  unstaged?: boolean;
  additions: number;
  deletions: number;
  diff?: string;
  folded?: boolean;
}

export interface GitSummary {
  is_git_repo: boolean;
  branch?: string;
  changed_files: number;
  additions: number;
  deletions: number;
  files?: GitFileChange[];
}

export type WorkbenchTabKind = 'new_tab' | 'files' | 'file_preview' | 'review' | 'terminal' | 'side_chat' | 'subagent' | 'browser' | 'computer' | 'plugin';

export interface BrowserTabInfo {
  tab_id: string;
  url: string;
  title: string;
  viewport: { width: number; height: number };
  device_scale?: number;
  active: boolean;
  loading?: boolean;
  can_go_back: boolean;
  can_go_forward: boolean;
  console_errors?: number;
  network_errors?: number;
  human_control?: boolean;
  pending_dialog?: { type: string; message: string; default_prompt?: string } | null;
}

export interface BrowserConsoleEntry {
  level: string;
  text: string;
  url?: string;
  ts: number;
}

export interface BrowserNetworkEntry {
  url: string;
  method?: string;
  status?: number;
  error_text?: string;
  resource_type?: string;
  ts: number;
}

export interface BrowserSessionDiagnostics {
  tab_id: string;
  console: BrowserConsoleEntry[];
  network: BrowserNetworkEntry[];
}

export interface BrowserInstallProgress {
  runner_id?: string;
  phase: string;
  percent: number;
  message?: string;
}

export interface BrowserHandoffState {
  session_id: string;
  tab_id: string;
  state: 'idle' | 'awaiting_human' | 'resumed' | 'cancelled' | string;
  reason?: string;
  message?: string;
}

export interface BrowserSessionState {
  session_id: string;
  runner_id?: string;
  tabs: BrowserTabInfo[];
  active_tab_id?: string;
  human_control?: boolean;
  handoff?: BrowserHandoffState | null;
  diagnostics?: BrowserSessionDiagnostics | null;
}

export interface BrowserProbeResult {
  status: 'ready' | 'missing_binary' | 'missing_deps' | 'unsupported_arch' | 'error' | 'backend_unavailable' | string;
  browser_name?: string;
  version?: string;
  executable_path?: string;
  mode?: string;
  os?: string;
  arch?: string;
  missing_deps?: string[];
  suggested_command?: string;
  error?: string;
}

export interface DisplayCodecCapability {
  codec: string;
  accel: 'hardware' | 'software' | string;
  encoder?: string;
  priority?: number;
}

export interface ComputerDisplayInfo {
  id: string;
  name: string;
  x: number;
  y: number;
  width: number;
  height: number;
  physical_width?: number;
  physical_height?: number;
  scale?: number;
  scale_factor?: number;
  primary: boolean;
}

export interface ComputerWindowInfo {
  app_name: string;
  bundle_id?: string;
  title?: string;
  pid?: number;
}

export interface ComputerHandoffState {
  session_id: string;
  stream_id?: string;
  target_kind?: 'desktop' | 'browser' | string;
  state: 'idle' | 'awaiting_human' | 'resumed' | 'cancelled' | string;
  reason?: string;
  message?: string;
}

export interface ComputerSessionState {
  session_id: string;
  runner_id?: string;
  stream_id: string;
  target_kind?: 'desktop' | 'browser' | string;
  transport?: 'webrtc' | 'mjpeg_fallback' | string;
  codec?: string;
  active: boolean;
  streaming: boolean;
  mode?: string;
  display_id?: string;
  displays?: ComputerDisplayInfo[];
  width?: number;
  height?: number;
  logical_width?: number;
  logical_height?: number;
  scale_factor?: number;
  fps?: number;
  ice_servers?: Array<{ urls: string[]; username?: string; credential?: string }>;
  active_window?: ComputerWindowInfo | null;
  handoff?: ComputerHandoffState | null;
}

export interface ComputerProbeResult {
  platform?: 'darwin' | 'linux' | 'windows' | string;
  arch?: string;
  installed?: boolean;
  available: boolean;
  mode?: string;
  version?: string;
  latest_version?: string;
  backend?: string;
  has_gpu?: boolean;
  codecs?: DisplayCodecCapability[];
  companion_ready: boolean;
  socket_path?: string;
  install_hint?: string;
  permissions: {
    screen_recording: boolean;
    accessibility: boolean;
  };
  displays?: ComputerDisplayInfo[];
  message?: string;
}

export interface SubagentInspectorData {
  toolCallId: string;
  title: string;
  agentName?: string;
  model?: string;
  status: 'running' | 'done' | 'error';
  prompt: string;
  resultText: string;
  /** Parent session owning the `subagent` tool call. */
  parentSessionId?: string;
  /** Child session id once resolved (used for live event subscription). */
  childSessionId?: string;
  /** Runner executing the subagent (may differ from the parent runner). */
  runnerId?: string;
  /** Reasoning effort resolved for the child session (raw wire value). */
  thinkingEffort?: string;
}

export interface QueuedFollowUp {
  id: string;
  text: string;
  attachments?: ComposerAttachment[];
  files?: ComposerFileAttachment[];
  createdAt: number;
}

export interface WorkbenchTab {
  id: string;
  kind: WorkbenchTabKind;
  title: string;
  relPath?: string;
  highlightLine?: number;
  preview?: FilePreview;
  loading?: boolean;
  error?: string;
  ptyId?: string;
  sideSessionId?: string;
  pluginId?: string;
  subagent?: SubagentInspectorData;
  closable: boolean;
}

export interface UsageTimePoint {
  bucket_unix_sec: number;
  label: string;
  turn_count: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  total_tokens: number;
  estimated_cost_usd: number;
}

export interface UsageSummary {
  runner_id?: string;
  window: 'today' | '7d' | '30d';
  turn_count: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  total_tokens: number;
  cache_hit_rate_pct: number;
  estimated_cost_usd: number;
  cache_saved_usd: number;
  by_source_tokens: Record<string, number>;
  models: Array<{
    provider_id: string;
    model_id: string;
    turn_count: number;
    total_tokens: number;
    estimated_cost_usd: number;
    cache_saved_usd: number;
  }>;
  series?: UsageTimePoint[];
}

export interface MemoryRecord {
  id: string;
  scope: 'global' | 'project';
  workspace_path?: string;
  project_key?: string;
  category: 'preference' | 'architecture' | 'convention' | 'fact' | string;
  title: string;
  content: string;
  status?: 'active' | 'dormant' | 'archived' | 'superseded' | 'deleted' | string;
  pinned?: boolean;
  source?: string;
  source_session_id?: string;
  anchors?: string[];
  ttl_expires_at?: number;
  exposure_count?: number;
  hit_count?: number;
  reinforce_count?: number;
  last_hit_at?: number;
  last_reinforced_at?: number;
  last_verified_at?: number;
  superseded_by?: string;
  stale_reason?: string;
  revision?: number;
  vitality?: number;
  created_at: number;
  updated_at: number;
}

export interface MemoryConsolidationLog {
  id: string;
  scope_key: string;
  trigger_source: 'auto' | 'manual' | string;
  summary: string;
  ops_json: string;
  reverted_at?: number;
  created_at: number;
}

export interface SessionSearchHit {
  session: SessionRecord;
  match_type: 'title' | 'workspace' | 'message';
  snippet: string;
  matched_seq?: number;
}

export interface RewindResult {
  session_id: string;
  before_seq: number;
  restored_files: string[];
  deleted_files: string[];
  errors?: string[];
}

export interface SSHConfigHost {
  alias: string;
  hostname: string;
  user?: string;
  port: number;
  identity_file?: string;
}

export type SSHConnectionMode = 'runner_to_server' | 'relay' | 'server_to_runner';

export interface SSHTargetRecord {
  id: string;
  name: string;
  ssh_alias?: string;
  host: string;
  port: number;
  username: string;
  auth_method: 'agent' | 'key' | 'password';
  key_path?: string;
  password?: string;
  has_password?: boolean;
  workspace_path?: string;
  install_dir?: string;
  server_ws_url?: string;
  use_relay?: boolean;
  relay_url?: string;
  connection_mode?: SSHConnectionMode;
  runner_listen_port?: number;
  dial_host_override?: string;
  install_mode: 'scp' | 'remote_install';
  download_url?: string;
  last_status: 'idle' | 'testing' | 'deploying' | 'connected' | 'error' | string;
  last_error?: string;
  last_log?: string;
  last_deployed_at?: number;
  created_at?: number;
  updated_at?: number;
}

export interface ReverseDialTargetRecord {
  id: string;
  name: string;
  runner_id?: string;
  ssh_target_id?: string;
  dial_addr: string;
  expected_fp?: string;
  enabled: boolean;
  last_status: 'idle' | 'connecting' | 'connected' | 'error' | string;
  last_error?: string;
  last_connected_at?: number;
  latency_ms?: number;
  created_at?: number;
  updated_at?: number;
}

export type SettingsSectionId =
  | 'general'
  | 'appearance'
  | 'providers'
  | 'runners'
  | 'worktrees'
  | 'credentials'
  | 'remote'
  | 'browser'
  | 'computer'
  | 'agents'
  | 'memories'
  | 'plugins'
  | 'channels'
  | 'mcp'
  | 'skills'
  | 'websearch'
  | 'workflows'
  | 'automations'
  | 'usage'
  | 'performance'
  | 'archives'
  | 'storage';

export interface WorktreeRecord {
  id: string;
  runner_id: string;
  project_key?: string;
  repo_root_path: string;
  worktree_path: string;
  name: string;
  branch_mode: 'branch' | 'detached' | string;
  branch_name?: string;
  base_ref?: string;
  base_commit?: string;
  origin: 'user' | 'agent' | 'subagent' | 'external' | string;
  status: 'creating' | 'ready' | 'setup_failed' | 'merged' | 'pr_open' | 'removing' | 'removed' | 'orphaned' | string;
  keep_policy: 'auto' | 'pinned' | string;
  setup_status: 'none' | 'running' | 'ok' | 'failed' | string;
  setup_log?: string;
  changed_files: number;
  additions: number;
  deletions: number;
  ahead_count: number;
  behind_count: number;
  pr_url?: string;
  pr_number?: number;
  pr_state?: string;
  ci_status?: string;
  created_by_session_id?: string;
  session_count?: number;
  created_at: number;
  updated_at: number;
  last_used_at: number;
  archived_at?: number;
}

export interface WorktreeSettings {
  enabled: boolean;
  base_dir?: string;
  default_base_ref_mode: 'remote_head' | 'local_head';
  default_branch_mode: 'branch' | 'detached';
  branch_prefix: string;
  copy_ignored_files: boolean;
  global_include_patterns?: string[];
  run_setup_hooks: boolean;
  setup_timeout_sec: number;
  auto_cleanup_clean_on_exit: boolean;
  auto_gc_enabled: boolean;
  gc_max_count_per_runner: number;
  gc_idle_hours: number;
  gc_interval_hours: number;
}

export interface WorktreeEventPayload {
  kind: 'created' | 'updated' | 'removed' | 'setup_log';
  worktree_id: string;
  runner_id?: string;
  worktree?: WorktreeRecord;
  chunk?: string;
  setup_status?: string;
}

export interface RepoRefsInfo {
  is_git_repo: boolean;
  repo_root_path?: string;
  project_key?: string;
  current_branch?: string;
  default_remote_ref?: string;
  recommended_base?: string;
  local_branches?: string[];
  remote_branches?: string[];
}

export interface WorktreeDiffBaseResult {
  mode: 'working' | 'branch_vs_base' | 'commits_only' | string;
  base_ref?: string;
  base_commit?: string;
  ahead_count: number;
  behind_count: number;
  summary: GitSummary;
}

export interface WorktreeApplyResult {
  ok: boolean;
  applied_files: number;
  conflicts?: string[];
  removed?: boolean;
  message?: string;
}

export interface WorktreeSyncBaseResult {
  ok: boolean;
  strategy: string;
  conflicts?: string[];
  output?: string;
  worktree?: WorktreeRecord;
}

export interface WorktreeMergeResult {
  ok: boolean;
  strategy: string;
  target_branch: string;
  merge_commit?: string;
  conflicts?: string[];
  removed?: boolean;
  output?: string;
  worktree?: WorktreeRecord;
}

export interface WorktreePushResult {
  ok: boolean;
  remote: string;
  branch_name: string;
  output?: string;
  compare_url?: string;
  worktree?: WorktreeRecord;
}

export interface WorktreePRResult {
  ok: boolean;
  provider?: string;
  pr_url?: string;
  pr_number?: number;
  pr_state?: string;
  ci_status?: string;
  compare_url?: string;
  message?: string;
  worktree?: WorktreeRecord;
}

export interface WorktreeHandoffResult {
  ok: boolean;
  direction: 'to_local' | 'to_worktree' | string;
  workspace_path: string;
  project_path: string;
  worktree_id?: string;
  worktree?: WorktreeRecord;
  conflicts?: string[];
  message?: string;
  session_preserved?: boolean;
}

export interface WorktreePruneResult {
  removed_ids: string[];
  removed_paths: string[];
  skipped?: string[];
}

export interface WorkspaceStorageUsage {
  workspace_path: string;
  active_session_count: number;
  archive_session_count: number;
  event_count: number;
  active_data_bytes: number;
  archive_data_bytes: number;
  blob_bytes: number;
  blob_count: number;
  total_bytes: number;
  last_active_at: number;
}

export interface StorageUsageSummary {
  data_dir: string;
  total_bytes: number;
  main_db_bytes: number;
  archive_db_bytes: number;
  blobs_bytes: number;
  blobs_count: number;
  other_bytes: number;
  active_session_count: number;
  archive_session_count: number;
  workspaces: WorkspaceStorageUsage[];
}

export interface RelayEndpointConfig {
  name?: string;
  url: string;
  token?: string;
}

export interface RelayEndpointStatus {
  name?: string;
  url: string;
  connected: boolean;
  last_error?: string;
}

export interface RemoteHostConfig {
  enabled: boolean;
  host_name: string;
  relay_url: string;
  relay_token?: string;
  relays?: RelayEndpointConfig[];
  direct_urls?: string[];
  prefer_lan: boolean;
  tsnet_enabled?: boolean;
  tsnet_control_url?: string;
  tsnet_hostname?: string;
  tsnet_download_mirror?: string;
}

export interface SystemTailscaleStatus {
  available: boolean;
  running: boolean;
  backend_state: string;
  dns_name?: string;
  tailscale_ips?: string[];
  suggested_urls?: string[];
  error?: string;
}

export interface TSNetSidecarStatus {
  platform_supported: boolean;
  installed: boolean;
  binary_path?: string;
  running: boolean;
  state: 'not_installed' | 'stopped' | 'starting' | 'needs_login' | 'running' | 'error' | 'unsupported_mobile' | string;
  auth_url?: string;
  dns_name?: string;
  tailscale_ips?: string[];
  listen_url?: string;
  error?: string;
}

export interface LANAddress {
  url: string;
  ip: string;
  interface: string;
  private: boolean;
}

export interface RemoteHostStatus {
  node_id: string;
  fingerprint: string;
  short_fingerprint: string;
  enabled: boolean;
  host_name: string;
  relay_url: string;
  relay_connected: boolean;
  last_relay_error?: string;
  relays?: RelayEndpointStatus[];
  direct_urls: string[];
  lan_urls: string[];
  lan_addresses?: LANAddress[];
  loopback_only?: boolean;
  active_tunnels: number;
  system_tailscale?: SystemTailscaleStatus;
  tsnet?: TSNetSidecarStatus;
  config: RemoteHostConfig;
}

export interface RemotePairingSession {
  pair_uri: string;
  token: string;
  expires_at: number;
  node_id: string;
  fingerprint: string;
  short_fingerprint: string;
  host_name: string;
  relay_url?: string;
  direct_urls?: string[];
  lan_urls?: string[];
}

export interface RemotePairedDevice {
  id: string;
  name: string;
  platform: string;
  pubkey_fp: string;
  created_at: number;
  last_seen_at: number;
  last_transport: string;
  revoked_at: number;
}

export interface BackgroundTaskItem {
  task_id: string;
  kind: 'local_bash' | 'local_agent' | string;
  title: string;
  status: 'running' | 'completed' | 'failed' | 'killed' | string;
  started_at: number;
  exit_code?: number;
  stopped_by?: string;
}

export interface AppUpdateCheckResult {
  checked_at: number;
  release_url: string;
  latest_version: string;
  published_at?: string;
  release_notes?: string;
  server_version: string;
  server_is_dev: boolean;
  server_has_update: boolean;
  server_can_self_update?: boolean;
  server_download_url?: string;
  server_asset_name?: string;
  client_version?: string;
  client_platform?: string;
  client_is_dev?: boolean;
  client_has_update?: boolean;
  client_download_url?: string;
  client_asset_name?: string;
  staged_server_update?: boolean;
  staged_version?: string;
  staged_build_sha?: string;
  cached?: boolean;
  error?: string;
}

export interface UpdateDownloadProgress {
  version: string;
  asset_name: string;
  downloaded_bytes: number;
  total_bytes: number;
  percent: number;
  status: 'downloading' | 'ready' | 'error' | string;
  local_path?: string;
  error?: string;
}

export interface AppPluginUIManifest {
  entry: string;
  slots?: Array<'rail' | 'workbench_tab' | string>;
  title?: string;
  description?: string;
}

export interface AppPluginSettingOption {
  value: string;
  label: string;
}

export interface AppPluginSettingField {
  key: string;
  label: string;
  type: 'text' | 'password' | 'number' | 'boolean' | 'select' | 'multiselect' | string;
  required?: boolean;
  placeholder?: string;
  default?: unknown;
  description?: string;
  options?: AppPluginSettingOption[];
}

export interface AppPluginAction {
  id: string;
  label: string;
  description?: string;
}

export interface AppPluginWorkflowManifest {
  name: string;
  title?: string;
  description?: string;
  kind?: 'prompt' | 'code' | string;
  entry?: string;
  body?: string;
  thinking_effort?: string;
  permission_mode?: string;
}

export interface AppPluginSkillManifest {
  name: string;
  description?: string;
  entry: string;
}

export interface AppPluginProviderManifest {
  driver?: string;
  base_url?: string;
  default_headers?: Record<string, string>;
  proxy_url?: string;
  proxy_mode?: 'direct' | 'server_proxy' | string;
  auth_mode?: 'api_key' | 'oauth' | 'custom' | 'none' | string;
}

export interface AppPluginStreamManifest {
  kind?: 'screencast' | 'webrtc' | 'iframe' | string;
  supports_handoff?: boolean;
  tool_prefix?: string;
}

export interface ChannelCapabilities {
  edit_message?: boolean;
  delete_message?: boolean;
  inline_buttons?: boolean;
  select_menu?: boolean;
  threads?: boolean;
  typing?: boolean;
  attachments?: boolean;
  max_text_len?: number;
  callback_data_max_bytes?: number;
}

export interface ChannelManifest {
  transports?: string[];
  multi_instance?: boolean;
  capabilities?: ChannelCapabilities;
}

export interface ChannelDriverInfo {
  id: string;
  name: string;
  version: string;
  description?: string;
  icon?: string;
  enabled: boolean;
  channel?: ChannelManifest;
  settings_schema?: AppPluginSettingField[];
  permissions?: string[];
}

export interface ChannelInstancePolicy {
  allowed_runners?: string[];
  allowed_workspaces?: string[];
  allowed_commands?: string[];
  max_permission_mode?: 'read_only' | 'plan' | 'interactive' | 'full_access' | string;
  default_runner_id?: string;
  default_workspace_path?: string;
  default_provider_id?: string;
  default_model_id?: string;
  default_permission_mode?: string;
  default_thinking_effort?: string;
  reply_mode?: 'summary' | 'standard' | 'verbose' | 'streaming' | string;
  allow_group_threads?: boolean;
}

export interface ChannelInstanceView {
  id: string;
  plugin_id: string;
  name: string;
  enabled: boolean;
  config: Record<string, unknown>;
  has_secrets: Record<string, boolean>;
  policy: ChannelInstancePolicy;
  transport_state?: Record<string, unknown>;
  last_status?: string;
  last_error?: string;
  last_event_at: number;
  created_at: number;
  updated_at: number;
  driver_name?: string;
  transports?: string[];
  capabilities?: ChannelCapabilities;
  binding_count: number;
  live_status?: string;
  live_error?: string;
}

export interface ChannelBindingRecord {
  id: string;
  instance_id: string;
  chat_key: string;
  chat_type: 'private' | 'group' | 'thread' | string;
  chat_id: string;
  thread_id?: string;
  provider_user_id: string;
  display_name?: string;
  active_session_id?: string;
  runner_id?: string;
  workspace_path?: string;
  provider_id?: string;
  model_id?: string;
  permission_mode?: string;
  thinking_effort?: string;
  reply_mode?: string;
  created_at: number;
  updated_at: number;
}

export interface ChannelBindCodeResult {
  instance_id: string;
  code: string;
  expires_at: number;
}

export interface ChannelProbeResult {
  ok: boolean;
  bot_id?: string;
  bot_name?: string;
  username?: string;
  message?: string;
}

export interface AppPluginEventTriggerManifest {
  transports?: string[];
  default_mode?: string;
  max_debounce_keys?: number;
}

export interface AppPluginServerToolManifest {
  name: string;
  description: string;
  input_schema?: Record<string, unknown>;
  read_only?: boolean;
  timeout_ms?: number;
  keywords?: string;
}

export interface AppPluginCronTriggerManifest {
  key: string;
  cron_expr: string;
  timezone?: string;
  description?: string;
  enabled?: boolean;
}

export interface AppPluginManifest {
  id: string;
  name: string;
  version: string;
  description?: string;
  icon?: string;
  runtime?: 'declarative' | 'js' | 'builtin' | 'sidecar' | 'wasm' | string;
  targets?: string[];
  backend?: string;
  runner_entry?: string;
  ui?: AppPluginUIManifest;
  provides?: string[];
  permissions?: string[];
  settings_schema?: AppPluginSettingField[];
  actions?: AppPluginAction[];
  provider?: AppPluginProviderManifest;
  workflows?: AppPluginWorkflowManifest[];
  skills?: AppPluginSkillManifest[];
  stream?: AppPluginStreamManifest;
  channel?: ChannelManifest;
  event_trigger?: AppPluginEventTriggerManifest;
  server_tools?: AppPluginServerToolManifest[];
  cron_triggers?: AppPluginCronTriggerManifest[];
}

export interface AppPluginRecord {
  id: string;
  name: string;
  version: string;
  description: string;
  icon?: string;
  runtime: string;
  builtin?: boolean;
  targets?: string[];
  provides?: string[];
  scope?: 'global' | 'runners' | string;
  allowed_runner_ids?: string[];
  source_kind: 'dir' | 'archive' | 'builtin' | string;
  source_path?: string;
  install_dir: string;
  manifest: AppPluginManifest;
  enabled: boolean;
  config: Record<string, unknown>;
  has_secrets: Record<string, boolean>;
  last_status?: string;
  last_error?: string;
  last_run_at: number;
  created_at: number;
  updated_at: number;
}

export interface PluginCatalogSourceStatus {
  id: string;
  name?: string;
  url: string;
  enabled: boolean;
  builtin?: boolean;
  cached: boolean;
  item_count: number;
  last_checked_at: number;
  last_changed_at: number;
  error?: string;
}

export interface PluginCatalogItem {
  id: string;
  name: string;
  version: string;
  description: string;
  icon?: string;
  runtime: string;
  targets?: string[];
  provides?: string[];
  permissions?: string[];
  provider?: AppPluginProviderManifest & {
    models?: Array<{ id: string; display_name?: string }>;
  };
  workflows?: AppPluginWorkflowManifest[];
  skills?: AppPluginSkillManifest[];
  ui?: AppPluginUIManifest | null;
  filename?: string;
  download_url: string;
  sha256?: string;
  official: boolean;
  author?: string;
  source_id?: string;
  source_name?: string;
  source_url?: string;
  installed?: boolean;
  installed_version?: string;
  update_available?: boolean;
}

export interface PluginCatalogResponse {
  official: PluginCatalogItem[];
  community: PluginCatalogItem[];
  updated_at: number;
  source_url?: string;
  sources?: PluginCatalogSourceStatus[];
  from_cache?: boolean;
  has_updates?: boolean;
  error?: string;
}

export interface ChildProcessMetric {
  pid: number;
  name: string;
  rss_bytes: number;
  cpu_pct: number;
}

export interface ProcessMetricsSnapshot {
  timestamp_ms: number;
  pid: number;
  hostname?: string;
  os: string;
  arch: string;
  go_version: string;
  uptime_sec: number;
  cpu_cores: number;
  process_cpu_pct: number;
  process_rss_bytes: number;
  open_fds?: number;
  child_process_count?: number;
  child_rss_bytes?: number;
  child_cpu_pct?: number;
  top_children?: ChildProcessMetric[];
  go_heap_alloc_bytes: number;
  go_heap_inuse_bytes: number;
  go_heap_sys_bytes: number;
  go_stack_inuse_bytes: number;
  go_sys_bytes: number;
  go_mem_limit_bytes?: number;
  goroutines: number;
  num_gc: number;
  last_gc_pause_us?: number;
  host_cpu_pct?: number;
  host_mem_total_bytes?: number;
  host_mem_used_bytes?: number;
  host_mem_avail_bytes?: number;
  host_load_1?: number;
  host_load_5?: number;
  host_load_15?: number;
}

export interface ServerPerformanceInfo {
  version: string;
  build_sha?: string;
  deployment_mode: 'desktop_embedded' | 'standalone' | string;
  connected_clients: number;
  online_runners: number;
  total_runners: number;
  running_sessions: number;
  total_sessions: number;
  active_ptys: number;
  active_browsers: number;
  active_computers: number;
  metrics: ProcessMetricsSnapshot;
}

export interface RunnerPerformanceInfo {
  id: string;
  name: string;
  hostname?: string;
  os?: string;
  arch?: string;
  version?: string;
  build_sha?: string;
  color?: string;
  status: 'online' | 'offline' | string;
  last_seen_at?: number;
  latency_ms?: number;
  shared_process_with_server?: boolean;
  active_turns: number;
  active_sessions: number;
  active_ptys: number;
  active_browsers: number;
  draining?: boolean;
  unsupported?: boolean;
  error?: string;
  environment?: RunnerEnvironmentProfile;
  metrics?: ProcessMetricsSnapshot;
}

export interface SystemPerformanceResponse {
  sampled_at: number;
  server: ServerPerformanceInfo;
  runners: RunnerPerformanceInfo[];
}
