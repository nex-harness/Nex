import { paintTheme } from './interfaceThemes';
import { applyDocumentLocale, detectBrowserLocale, formatMsg, type LocaleCode } from '../i18n/messages';
import { create } from 'zustand';
import { hostBridge, type HostInfo, type TransportStatus } from '../host/bridge';
import { resolveCanonicalProjectPath } from '../features/runnerWorkspaces';
import { resolveEffectiveEffort } from './effort';
import { terminalShellOpenParam } from './terminalPrefs';
import {
  acpCatalog,
  acpUsageKey,
  changesRuntime,
  isACP,
  normalizeACPUsageResult,
  resolveACPMode,
  type ACPConfig,
  type ACPUsageResult,
} from './acp';
import {
  apiFetch,
  safeStorageGet,
  safeStorageRemove,
  safeStorageSet,
  setAuthRequiredHandler,
  setRuntimeAuthToken,
  setRuntimeServerUrl,
} from './protocol';
import { applySessionEvents, emptyStreamState, mergeCompactedTelemetry, RawSessionEventRow, sealRunningItems, SessionStreamState } from './reducer';
import { composerDisplayToWireText, formatModelDisplayName, resolveSubagentChildSession, wireTextToComposerDisplay } from './sessionRefs';
import { formatPromptWithAttachedFiles, joinWorkspacePath } from './fileAttachments';
import {
  AgentProfile,
  AppPluginRecord,
  AppUpdateCheckResult,
  BrowseDirsResult,
  BrowserHandoffState,
  BrowserInstallProgress,
  BrowserProbeResult,
  BrowserSessionState,
  ComputerHandoffState,
  ComputerProbeResult,
  ComputerSessionState,
  ChatImageBlock,
  ClientNotificationPayload,
  ComposerAttachment,
  ComposerFileAttachment,
  CredentialRecord,
  CronJobRecord,
  RecentModelEntry,
  DirEntry,
  FilePreview,
  GitSummary,
  InAppNotificationToast,
  MCPServerRecord,
  MemoryRecord,
  ModelMeta,
  PluginRecord,
  WorkflowRecord,
  ProviderRecord,
  QueuedFollowUp,
  RewindResult,
  ReverseDialTargetRecord,
  RunnerRecord,
  SessionRecord,
  SessionSearchHit,
  SettingsSectionId,
  SkillRecord,
  SSHTargetRecord,
  SubagentInspectorData,
  ThinkingEffort,
  TurnTelemetry,
  UpdateDownloadProgress,
  UsageSummary,
  UserPreferences,
  WorkbenchTab,
  WorkbenchTabKind,
  WorktreeApplyResult,
  WorktreeDiffBaseResult,
  WorktreeEventPayload,
  WorktreeHandoffResult,
  WorktreeMergeResult,
  WorktreePRResult,
  WorktreePruneResult,
  WorktreePushResult,
  WorktreeRecord,
  WorktreeSettings,
  WorktreeSyncBaseResult,
  RepoRefsInfo,
} from './types';
import { wsClient } from './wsClient';

const ACTIVE_SESSION_STORAGE_KEY = 'nex.activeSessionId';
const MAIN_VIEW_STORAGE_KEY = 'nex.mainView';
const ACTIVE_PLUGIN_STORAGE_KEY = 'nex.activePluginId';
const SETTINGS_SECTION_STORAGE_KEY = 'nex.settingsSection';
const COMPOSER_DRAFTS_STORAGE_KEY = 'nex.composerDrafts';
const COMPOSER_DRAFT_NEW_KEY = '__draft__';
const MAX_CACHED_COMPOSER_DRAFTS = 48;
const MAX_CACHED_SESSION_STREAMS = 8;
const MAX_CACHED_SIDE_PANES = 12;
const INITIAL_SESSION_EVENTS_LIMIT = 1000;
const OLDER_SESSION_EVENTS_LIMIT = 800;

/**
 * Evict least-recently-touched inactive session streams so long desktop/web
 * sessions do not accumulate unbounded history/tool outputs in WKWebView RAM.
 * Running sessions, the currently active session, and streams explicitly pinned
 * by the caller (e.g. an open subagent inspector tab) are never evicted.
 */
export function pruneSessionStreams(
  streams: Record<string, SessionStreamState>,
  activeSessionId: string,
  maxCached = MAX_CACHED_SESSION_STREAMS,
  protectedIds?: ReadonlySet<string>,
): Record<string, SessionStreamState> {
  const keys = Object.keys(streams);
  if (keys.length <= maxCached) return streams;
  const next: Record<string, SessionStreamState> = { ...streams };
  let excess = keys.length - maxCached;
  for (const key of keys) {
    if (excess <= 0) break;
    if (key === activeSessionId) continue;
    if (protectedIds?.has(key)) continue;
    const st = next[key];
    if (st?.running || st?.backgroundTasks?.some((task) => task.status === 'running')) continue;
    delete next[key];
    excess--;
  }
  return next;
}

function openSubagentChildSessionIds(state: {
  rightTabs: WorkbenchTab[];
  childSessionsByParent: Record<string, SessionRecord[]>;
}): Set<string> {
  const ids = new Set<string>();
  for (const tab of state.rightTabs) {
    if (tab.kind !== 'subagent' || !tab.subagent) continue;
    if (tab.subagent.childSessionId) ids.add(tab.subagent.childSessionId);
    const parentId = tab.subagent.parentSessionId;
    if (!parentId) continue;
    const child = resolveSubagentChildSession({
      childSessions: state.childSessionsByParent[parentId],
      toolCallId: tab.subagent.toolCallId,
      childSessionId: tab.subagent.childSessionId,
      agentName: tab.subagent.agentName,
      prompt: tab.subagent.prompt,
    });
    if (child?.id) ids.add(child.id);
  }
  return ids;
}

function splitSessionsAndChildren(allSessions: SessionRecord[]): {
  sessions: SessionRecord[];
  childSessionsByParent: Record<string, SessionRecord[]>;
} {
  const isSubagentSession = (s: SessionRecord) =>
    Boolean(s.parent_session_id) || (s.depth ?? 0) > 0 || s.id.startsWith('sess_sub_');
  const sessions = allSessions.filter((s) => !isSubagentSession(s));
  const childSessionsByParent: Record<string, SessionRecord[]> = {};
  for (const s of allSessions) {
    if (s.parent_session_id) {
      if (!childSessionsByParent[s.parent_session_id]) {
        childSessionsByParent[s.parent_session_id] = [];
      }
      childSessionsByParent[s.parent_session_id].push(s);
    }
  }
  return { sessions, childSessionsByParent };
}

function findSessionRecordById(
  state: Pick<AppState, 'sessions' | 'childSessionsByParent'>,
  sessionId: string,
): SessionRecord | undefined {
  const direct = state.sessions.find((s) => s.id === sessionId);
  if (direct) return direct;
  for (const children of Object.values(state.childSessionsByParent)) {
    const hit = children.find((c) => c.id === sessionId);
    if (hit) return hit;
  }
  return undefined;
}

/** Sending prompts/steers/edits is disallowed while the target runner is offline. */
function isSessionRunnerOffline(
  state: Pick<AppState, 'sessions' | 'childSessionsByParent' | 'runners' | 'selectedRunnerId'>,
  sessionId?: string,
): boolean {
  const meta = sessionId ? findSessionRecordById(state, sessionId) : undefined;
  const runnerId = meta?.runner_id || state.selectedRunnerId;
  const runner = state.runners.find((r) => r.id === runnerId);
  return runner?.status === 'offline';
}

/** Fallback run start time for a Server-confirmed active run whose replay lost agent_start. */
function sessionRunStartedAt(meta: SessionRecord): number {
  const ts = meta.last_active_at;
  if (!ts) return Date.now();
  return ts < 1e12 ? ts * 1000 : ts;
}

/** Rebuild subscriptions from live UI state. Evicted history has no replay cursor. */
export function sessionSubscriptionIds(state: Pick<AppState,
  'activeSessionId' | 'streams' | 'rightTabs' | 'childSessionsByParent' | 'followUpQueues'
>): Set<string> {
  const ids = openSubagentChildSessionIds(state);
  if (state.activeSessionId) ids.add(state.activeSessionId);
  for (const [sid, stream] of Object.entries(state.streams)) {
    if (stream.running || stream.backgroundTasks?.some((task) => task.status === 'running') || state.followUpQueues[sid]?.length) {
      ids.add(sid);
    }
  }
  return ids;
}

const sessionStreamLoads = new Map<string, Promise<void>>();

export interface BottomTerminalEntry {
  id: string;
  title: string;
  ptyId: string;
  createdAt: number;
  runnerId?: string;
}

export interface BottomTerminalSessionState {
  showBottomPanel: boolean;
  bottomTerminals: BottomTerminalEntry[];
  activeBottomTermId: string;
}

const EMPTY_BOTTOM_TERMINAL_STATE: BottomTerminalSessionState = {
  showBottomPanel: false,
  bottomTerminals: [],
  activeBottomTermId: '',
};

function saveBottomTerminalForSession(
  cache: Record<string, BottomTerminalSessionState>,
  key: string,
  state: BottomTerminalSessionState,
): Record<string, BottomTerminalSessionState> {
  if (state.bottomTerminals.length === 0 && !state.showBottomPanel) {
    if (!Object.prototype.hasOwnProperty.call(cache, key)) return cache;
    const next = { ...cache };
    delete next[key];
    return next;
  }
  return {
    ...cache,
    [key]: {
      showBottomPanel: state.showBottomPanel,
      bottomTerminals: state.bottomTerminals,
      activeBottomTermId: state.activeBottomTermId,
    },
  };
}

export function pruneSidePaneCache<T>(
  cache: Record<string, T>,
  activeKey: string,
  maxCached = MAX_CACHED_SIDE_PANES,
): Record<string, T> {
  const keys = Object.keys(cache);
  if (keys.length <= maxCached) return cache;
  const next: Record<string, T> = { ...cache };
  let excess = keys.length - maxCached;
  for (const key of keys) {
    if (excess <= 0) break;
    if (key === activeKey) continue;
    delete next[key];
    excess--;
  }
  return next;
}
const UNREAD_SESSIONS_STORAGE_KEY = 'nex.unread.sessions';
const DRAFT_MODEL_STORAGE_KEY = 'nex.draftModel';
const DRAFT_MODELS_BY_SCOPE_STORAGE_KEY = 'nex.draftModelsByScope.v1';
const MAX_SCOPED_DRAFT_MODELS = 200;
const RECENT_MODELS_STORAGE_KEY = 'nex.recentModels.v1';
const MAX_UNPINNED_RECENT_MODELS = 6;
const MAX_TOTAL_RECENT_MODELS = 12;
const DRAFT_EFFORT_STORAGE_KEY = 'nex.draftThinkingEffort';
const DRAFT_ACP_MODE_STORAGE_KEY = 'nex.acpMode';
const FOLLOW_UP_QUEUES_STORAGE_KEY = 'nex.follow_up_queues.v1';
const PENDING_PROMPTS_STORAGE_KEY = 'nex.pending_prompts.v1';
const PENDING_PROMPT_TTL_MS = 10 * 60 * 1000;
const SESSION_EFFORTS_STORAGE_KEY = 'nex.sessionEfforts';
const MODEL_EFFORTS_STORAGE_KEY = 'nex.modelEfforts.v1';
const DEFAULT_NEW_SESSION_EFFORT: ThinkingEffort = 'high';

function encodeStoredEffort(effort: ThinkingEffort): string {
  return effort === '' ? 'off' : effort;
}

function decodeStoredEffort(raw?: string | null): ThinkingEffort | undefined {
  if (raw == null || raw === '') return undefined;
  const trimmed = raw.trim();
  if (!trimmed) return undefined;
  if (trimmed === 'off' || trimmed === 'none') return '';
  return trimmed as ThinkingEffort;
}

function readStoredDraftModel(): { providerId: string; modelId: string } {
  try {
    const raw = safeStorageGet(DRAFT_MODEL_STORAGE_KEY);
    if (!raw) return { providerId: '', modelId: '' };
    const parsed = JSON.parse(raw) as { providerId?: string; modelId?: string };
    return {
      providerId: typeof parsed.providerId === 'string' ? parsed.providerId : '',
      modelId: typeof parsed.modelId === 'string' ? parsed.modelId : '',
    };
  } catch {
    return { providerId: '', modelId: '' };
  }
}

function persistDraftModel(providerId: string, modelId: string): void {
  safeStorageSet(DRAFT_MODEL_STORAGE_KEY, JSON.stringify({ providerId, modelId }));
}

function normalizeScopeWorkspacePath(workspacePath?: string): string {
  const trimmed = (workspacePath || '').trim();
  if (!trimmed) return '';
  if (trimmed === '/' || /^[A-Za-z]:[\\/]?$/.test(trimmed)) return trimmed;
  return trimmed.replace(/[\\/]+$/, '');
}

function draftWorkspaceScopeKey(runnerId?: string, workspacePath?: string): string {
  const r = (runnerId || '').trim();
  const ws = normalizeScopeWorkspacePath(workspacePath);
  if (!r || !ws) return '';
  return `ws::${r}::${ws}`;
}

function draftRunnerScopeKey(runnerId?: string): string {
  const r = (runnerId || '').trim();
  if (!r) return '';
  return `runner::${r}`;
}

function encodeDraftModelRef(providerId: string, modelId: string): string {
  const p = providerId.trim();
  const m = modelId.trim();
  if (!p || !m) return '';
  return `${p}::${m}`;
}

function decodeDraftModelRef(raw?: string | null): { providerId: string; modelId: string } | null {
  if (typeof raw !== 'string') return null;
  const trimmed = raw.trim();
  const idx = trimmed.indexOf('::');
  if (idx <= 0) return null;
  const providerId = trimmed.slice(0, idx).trim();
  const modelId = trimmed.slice(idx + 2).trim();
  if (!providerId || !modelId) return null;
  return { providerId, modelId };
}

function readStoredDraftModelsByScope(): Record<string, string> {
  try {
    const raw = safeStorageGet(DRAFT_MODELS_BY_SCOPE_STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as Record<string, unknown>;
    if (!parsed || typeof parsed !== 'object') return {};
    const out: Record<string, string> = {};
    for (const [k, v] of Object.entries(parsed)) {
      if (typeof v === 'string' && decodeDraftModelRef(v)) {
        out[k] = v.trim();
      }
    }
    return out;
  } catch {
    return {};
  }
}

function persistDraftModelsByScope(map: Record<string, string>): void {
  safeStorageSet(DRAFT_MODELS_BY_SCOPE_STORAGE_KEY, JSON.stringify(map));
}

function normalizeRecentModels(raw: unknown): RecentModelEntry[] {
  if (!Array.isArray(raw)) return [];
  const byKey = new Map<string, RecentModelEntry>();
  for (const item of raw) {
    if (!item || typeof item !== 'object') continue;
    const rec = item as Partial<RecentModelEntry>;
    const providerId = typeof rec.provider_id === 'string' ? rec.provider_id.trim() : '';
    const modelId = typeof rec.model_id === 'string' ? rec.model_id.trim() : '';
    if (!providerId || !modelId) continue;
    const key = `${providerId}::${modelId}`;
    const lastUsed =
      typeof rec.last_used_at === 'number' && Number.isFinite(rec.last_used_at) && rec.last_used_at > 0
        ? rec.last_used_at
        : 0;
    const pinned = Boolean(rec.pinned);
    const existing = byKey.get(key);
    if (!existing) {
      byKey.set(key, {
        provider_id: providerId,
        model_id: modelId,
        last_used_at: lastUsed,
        ...(pinned ? { pinned: true } : {}),
      });
    } else {
      byKey.set(key, {
        provider_id: providerId,
        model_id: modelId,
        last_used_at: Math.max(existing.last_used_at, lastUsed),
        ...(existing.pinned || pinned ? { pinned: true } : {}),
      });
    }
  }
  const all = Array.from(byKey.values());
  const pinnedList = all
    .filter((e) => e.pinned)
    .sort((a, b) => b.last_used_at - a.last_used_at)
    .slice(0, MAX_TOTAL_RECENT_MODELS);
  const unpinnedBudget = Math.max(0, Math.min(MAX_UNPINNED_RECENT_MODELS, MAX_TOTAL_RECENT_MODELS - pinnedList.length));
  const unpinnedList = all
    .filter((e) => !e.pinned)
    .sort((a, b) => b.last_used_at - a.last_used_at)
    .slice(0, unpinnedBudget);
  return [...pinnedList, ...unpinnedList];
}

function readStoredRecentModels(): RecentModelEntry[] {
  try {
    const raw = safeStorageGet(RECENT_MODELS_STORAGE_KEY);
    if (!raw) return [];
    return normalizeRecentModels(JSON.parse(raw));
  } catch {
    return [];
  }
}

function persistRecentModels(entries: RecentModelEntry[]): void {
  safeStorageSet(RECENT_MODELS_STORAGE_KEY, JSON.stringify(entries));
}

function recordRecentModel(
  current: RecentModelEntry[],
  providerId: string,
  modelId: string,
  nowMs = Date.now(),
): RecentModelEntry[] {
  const pid = (providerId || '').trim();
  const mid = (modelId || '').trim();
  if (!pid || !mid) return current;
  const existing = current.find((e) => e.provider_id === pid && e.model_id === mid);
  const nextEntry: RecentModelEntry = {
    provider_id: pid,
    model_id: mid,
    last_used_at: Math.max(nowMs, (existing?.last_used_at || 0) + 1),
    ...(existing?.pinned ? { pinned: true } : {}),
  };
  return normalizeRecentModels([
    nextEntry,
    ...current.filter((e) => !(e.provider_id === pid && e.model_id === mid)),
  ]);
}

function togglePinnedRecentModel(
  current: RecentModelEntry[],
  providerId: string,
  modelId: string,
  nowMs = Date.now(),
): RecentModelEntry[] {
  const pid = (providerId || '').trim();
  const mid = (modelId || '').trim();
  if (!pid || !mid) return current;
  const existing = current.find((e) => e.provider_id === pid && e.model_id === mid);
  const nextPinned = !existing?.pinned;
  const updated: RecentModelEntry = {
    provider_id: pid,
    model_id: mid,
    last_used_at: existing?.last_used_at || nowMs,
    ...(nextPinned ? { pinned: true } : {}),
  };
  return normalizeRecentModels([
    updated,
    ...current.filter((e) => !(e.provider_id === pid && e.model_id === mid)),
  ]);
}

function mergeRecentModels(local: RecentModelEntry[], remote: RecentModelEntry[]): RecentModelEntry[] {
  if (remote.length === 0) return local;
  if (local.length === 0) return remote;
  const byKey = new Map<string, RecentModelEntry>();
  for (const e of local) {
    byKey.set(`${e.provider_id}::${e.model_id}`, e);
  }
  for (const r of remote) {
    const k = `${r.provider_id}::${r.model_id}`;
    const prev = byKey.get(k);
    if (!prev) {
      byKey.set(k, r);
    } else {
      byKey.set(k, {
        provider_id: r.provider_id,
        model_id: r.model_id,
        last_used_at: Math.max(prev.last_used_at, r.last_used_at),
        // Server pin state is authoritative when the entry exists on server.
        ...(r.pinned ? { pinned: true } : {}),
      });
    }
  }
  return normalizeRecentModels(Array.from(byKey.values()));
}

function seedRecentModelsFromSessions(sessions: SessionRecord[]): RecentModelEntry[] {
  if (!Array.isArray(sessions) || sessions.length === 0) return [];
  const sorted = sessions
    .filter((s) => !s.parent_session_id && Boolean((s.provider_id || '').trim()) && Boolean((s.model_id || '').trim()))
    .slice()
    .sort((a, b) => (b.last_active_at || b.updated_at || 0) - (a.last_active_at || a.updated_at || 0));
  const out: RecentModelEntry[] = [];
  const seen = new Set<string>();
  for (const s of sorted) {
    const pid = (s.provider_id || '').trim();
    const mid = (s.model_id || '').trim();
    const key = `${pid}::${mid}`;
    if (seen.has(key)) continue;
    seen.add(key);
    out.push({
      provider_id: pid,
      model_id: mid,
      last_used_at: s.last_active_at || s.updated_at || Date.now(),
    });
    if (out.length >= 4) break;
  }
  return normalizeRecentModels(out);
}

function recordScopedDraftModel(
  current: Record<string, string>,
  runnerId: string | undefined,
  workspacePath: string | undefined,
  providerId: string,
  modelId: string,
): Record<string, string> {
  const ref = encodeDraftModelRef(providerId, modelId);
  if (!ref) return current;
  const wsKey = draftWorkspaceScopeKey(runnerId, workspacePath);
  const runnerKey = draftRunnerScopeKey(runnerId);
  if (!wsKey && !runnerKey) return current;
  const next: Record<string, string> = { ...current };
  if (runnerKey) {
    delete next[runnerKey];
    next[runnerKey] = ref;
  }
  if (wsKey) {
    delete next[wsKey];
    next[wsKey] = ref;
  }
  const keys = Object.keys(next);
  let excess = keys.length - MAX_SCOPED_DRAFT_MODELS;
  for (const k of keys) {
    if (excess <= 0) break;
    if (k === wsKey || k === runnerKey) continue;
    delete next[k];
    excess--;
  }
  return next;
}

function resolveScopedDraftModel(opts: {
  runnerId: string;
  workspacePath?: string;
  draftModelsByScope: Record<string, string>;
  fallbackProviderId?: string;
  fallbackModelId?: string;
  providers: ProviderRecord[];
  models: ModelMeta[];
  acpAgents: ACPConfig[];
  hiddenModelKeys: Record<string, boolean>;
}): { providerId: string; modelId: string } {
  const {
    runnerId,
    workspacePath,
    draftModelsByScope,
    fallbackProviderId,
    fallbackModelId,
    providers,
    models,
    acpAgents,
    hiddenModelKeys,
  } = opts;
  const acpModelsForRunner = acpCatalog(acpAgents, runnerId).models;
  const catalogLoaded = models.length > 0 || acpAgents.length > 0;

  const isNativeProviderAllowed = (providerId: string): boolean => {
    if (!runnerId) return true;
    const prov = providers.find((it) => it.id === providerId);
    if (!prov || !prov.allowed_runner_ids || prov.allowed_runner_ids.length === 0) return true;
    return prov.allowed_runner_ids.includes(runnerId);
  };

  const validateCandidate = (providerId?: string, modelId?: string): { providerId: string; modelId: string } | null => {
    const p = (providerId || '').trim();
    const m = (modelId || '').trim();
    if (!p || !m) return null;
    if (!catalogLoaded) {
      return { providerId: p, modelId: m };
    }
    if (isACP(p)) {
      if (acpModelsForRunner.some((it) => it.provider_id === p && it.id === m)) {
        return { providerId: p, modelId: m };
      }
      const firstForAgent = acpModelsForRunner.find((it) => it.provider_id === p);
      if (firstForAgent) {
        return { providerId: firstForAgent.provider_id, modelId: firstForAgent.id };
      }
      return null;
    }
    if (!isNativeProviderAllowed(p)) {
      return null;
    }
    if (models.some((it) => it.provider_id === p && it.id === m)) {
      return { providerId: p, modelId: m };
    }
    return null;
  };

  // 1. Per-workspace default (runnerId + canonical workspace path)
  const wsKey = draftWorkspaceScopeKey(runnerId, workspacePath);
  if (wsKey) {
    const decoded = decodeDraftModelRef(draftModelsByScope[wsKey]);
    const valid = decoded ? validateCandidate(decoded.providerId, decoded.modelId) : null;
    if (valid) return valid;
  }

  // 2. Per-runner default (runnerId)
  const rKey = draftRunnerScopeKey(runnerId);
  if (rKey) {
    const decoded = decodeDraftModelRef(draftModelsByScope[rKey]);
    const valid = decoded ? validateCandidate(decoded.providerId, decoded.modelId) : null;
    if (valid) return valid;
  }

  // 3. Global fallback default
  const globalValid = validateCandidate(fallbackProviderId, fallbackModelId);
  if (globalValid) return globalValid;

  // 4. First available model allowed on this runner (native -> ACP)
  const allowedNative = models.filter((m) => isNativeProviderAllowed(m.provider_id));
  const visibleNative = allowedNative.filter((m) => !hiddenModelKeys[`${m.provider_id}::${m.id}`]);
  const picked =
    visibleNative.find((m) => m.source === 'custom') ||
    visibleNative[0] ||
    allowedNative.find((m) => m.source === 'custom') ||
    allowedNative[0] ||
    acpModelsForRunner[0];
  return picked ? { providerId: picked.provider_id, modelId: picked.id } : { providerId: '', modelId: '' };
}

function readStoredSessionEfforts(): Record<string, ThinkingEffort> {
  try {
    const raw = safeStorageGet(SESSION_EFFORTS_STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as Record<string, string>;
    if (!parsed || typeof parsed !== 'object') return {};
    const out: Record<string, ThinkingEffort> = {};
    for (const [sid, val] of Object.entries(parsed)) {
      const dec = decodeStoredEffort(val);
      if (dec !== undefined) out[sid] = dec;
    }
    return out;
  } catch {
    return {};
  }
}

function persistSessionEfforts(next: Record<string, ThinkingEffort>): void {
  const encoded: Record<string, string> = {};
  for (const [sid, eff] of Object.entries(next)) {
    encoded[sid] = encodeStoredEffort(eff);
  }
  safeStorageSet(SESSION_EFFORTS_STORAGE_KEY, JSON.stringify(encoded));
}

function modelEffortKey(providerId?: string, modelId?: string): string {
  if (!providerId || !modelId) return '';
  return `${providerId}::${modelId}`;
}

function decodeModelEffortsMap(raw?: Record<string, string> | null): Record<string, ThinkingEffort> {
  if (!raw || typeof raw !== 'object') return {};
  const out: Record<string, ThinkingEffort> = {};
  for (const [key, val] of Object.entries(raw)) {
    if (!key) continue;
    const dec = decodeStoredEffort(val);
    if (dec !== undefined) out[key] = dec;
  }
  return out;
}

function encodeModelEffortsMap(efforts: Record<string, ThinkingEffort>): Record<string, string> {
  const encoded: Record<string, string> = {};
  for (const [key, eff] of Object.entries(efforts)) {
    if (!key) continue;
    encoded[key] = encodeStoredEffort(eff);
  }
  return encoded;
}

function readStoredModelEfforts(): Record<string, ThinkingEffort> {
  try {
    const raw = safeStorageGet(MODEL_EFFORTS_STORAGE_KEY);
    if (!raw) return {};
    return decodeModelEffortsMap(JSON.parse(raw) as Record<string, string>);
  } catch {
    return {};
  }
}

function persistModelEfforts(next: Record<string, ThinkingEffort>): void {
  safeStorageSet(MODEL_EFFORTS_STORAGE_KEY, JSON.stringify(encodeModelEffortsMap(next)));
}

function resolveModelEffort(
  modelEfforts: Record<string, ThinkingEffort>,
  providerId: string,
  modelId: string,
  modelMeta: ModelMeta | undefined,
  fallback: ThinkingEffort,
): ThinkingEffort {
  const key = modelEffortKey(providerId, modelId);
  if (key && Object.prototype.hasOwnProperty.call(modelEfforts, key)) {
    const saved = modelEfforts[key];
    return modelMeta ? resolveEffectiveEffort(modelMeta, saved) : saved;
  }
  if (modelMeta && modelMeta.supports_reasoning) {
    return resolveEffectiveEffort(modelMeta, fallback);
  }
  return fallback;
}

function resolveSessionEffort(
  sessionId: string,
  sessionEfforts: Record<string, ThinkingEffort>,
  meta?: SessionRecord,
  fallback: ThinkingEffort = DEFAULT_NEW_SESSION_EFFORT,
): ThinkingEffort {
  // Server-persisted thinking_effort is the source of truth across browsers/devices.
  const fromMeta = decodeStoredEffort(meta?.thinking_effort);
  if (fromMeta !== undefined) return fromMeta;
  if (Object.prototype.hasOwnProperty.call(sessionEfforts, sessionId)) {
    return sessionEfforts[sessionId];
  }
  return fallback;
}

type PermissionModeValue = 'full_access' | 'interactive' | 'read_only' | 'plan';

function normalizePermissionMode(raw?: string | null): PermissionModeValue | undefined {
  if (raw === 'full_access' || raw === 'interactive' || raw === 'read_only' || raw === 'plan') {
    return raw;
  }
  return undefined;
}

const PRE_PLAN_PERMISSION_MODES_KEY = 'nex.prePlanPermissionModes.v1';
const MAX_PRE_PLAN_PERMISSION_MODES = 60;
const PRE_PLAN_DRAFT_KEY = '__draft__';

type PlanExitMode = 'interactive' | 'full_access';

function readStoredPrePlanModes(): Record<string, PlanExitMode> {
  try {
    const raw = safeStorageGet(PRE_PLAN_PERMISSION_MODES_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as Record<string, unknown>;
    if (!parsed || typeof parsed !== 'object') return {};
    const out: Record<string, PlanExitMode> = {};
    for (const [k, v] of Object.entries(parsed)) {
      if (v === 'interactive' || v === 'full_access') out[k] = v;
    }
    return out;
  } catch {
    return {};
  }
}

function persistPrePlanModes(map: Record<string, PlanExitMode>): void {
  safeStorageSet(PRE_PLAN_PERMISSION_MODES_KEY, JSON.stringify(map));
}

function recordPrePlanMode(
  current: Record<string, PlanExitMode>,
  key: string,
  prevMode?: PermissionModeValue | null,
): Record<string, PlanExitMode> {
  if (!key || (prevMode !== 'interactive' && prevMode !== 'full_access')) return current;
  if (current[key] === prevMode) return current;
  const next: Record<string, PlanExitMode> = { ...current };
  delete next[key];
  next[key] = prevMode;
  const keys = Object.keys(next);
  let excess = keys.length - MAX_PRE_PLAN_PERMISSION_MODES;
  for (const k of keys) {
    if (excess <= 0) break;
    if (k === key || k === PRE_PLAN_DRAFT_KEY) continue;
    delete next[k];
    excess--;
  }
  return next;
}

function clearPrePlanMode(
  current: Record<string, PlanExitMode>,
  key: string,
): Record<string, PlanExitMode> {
  if (!key || !Object.prototype.hasOwnProperty.call(current, key)) return current;
  const next = { ...current };
  delete next[key];
  return next;
}

function readDraftPermissionMode(): PermissionModeValue {
  return normalizePermissionMode(safeStorageGet('nex.permissionMode')) || 'interactive';
}

function resolveSessionPermissionMode(meta?: SessionRecord, fallback?: PermissionModeValue): PermissionModeValue {
  const fromMeta = normalizePermissionMode(meta?.permission_mode);
  if (fromMeta) return fromMeta;
  return fallback || readDraftPermissionMode();
}

function resolveCurrentAcpMode(
  state: Pick<
    AppState,
    'acpAgents' | 'selectedRunnerId' | 'selectedProviderId' | 'acpMode' | 'activeSessionId' | 'sessions'
  >,
  providerId: string,
  sessionId?: string,
  runnerId?: string,
): string {
  if (!isACP(providerId)) return '';
  const rid = runnerId || state.selectedRunnerId;
  const probe = acpCatalog(state.acpAgents, rid).providers.find((p) => p.id === providerId)?.probe;
  const sid = sessionId === undefined ? state.activeSessionId : sessionId;
  const sess = sid ? state.sessions.find((x) => x.id === sid) : undefined;
  const preferred = sess ? sess.acp_mode || '' : state.acpMode;
  return resolveACPMode(probe?.modes, probe?.current_mode, preferred);
}

function persistUnreadSessions(next: Record<string, boolean>): void {
  safeStorageSet(UNREAD_SESSIONS_STORAGE_KEY, JSON.stringify(next));
}

function sanitizeFollowUpAttachments(raw: unknown): ComposerAttachment[] | undefined {
  if (!Array.isArray(raw) || raw.length === 0) return undefined;
  const valid = raw.filter(
    (a): a is ComposerAttachment =>
      Boolean(a) &&
      typeof a === 'object' &&
      typeof (a as ComposerAttachment).id === 'string' &&
      typeof (a as ComposerAttachment).mimeType === 'string' &&
      typeof (a as ComposerAttachment).dataB64 === 'string' &&
      (a as ComposerAttachment).dataB64.length > 0,
  );
  return valid.length > 0 ? valid : undefined;
}

function sanitizeFollowUpFiles(raw: unknown): ComposerFileAttachment[] | undefined {
  if (!Array.isArray(raw) || raw.length === 0) return undefined;
  const valid = raw.filter(
    (f): f is ComposerFileAttachment =>
      Boolean(f) &&
      typeof f === 'object' &&
      typeof (f as ComposerFileAttachment).id === 'string' &&
      typeof (f as ComposerFileAttachment).name === 'string' &&
      (f as ComposerFileAttachment).status === 'done' &&
      (typeof (f as ComposerFileAttachment).absPath === 'string' ||
        typeof (f as ComposerFileAttachment).relPath === 'string'),
  );
  return valid.length > 0 ? valid : undefined;
}

function attachmentsToWireImages(attachments?: ComposerAttachment[]) {
  if (!attachments || attachments.length === 0) return undefined;
  return attachments.map((a) => ({
    type: 'image' as const,
    mime_type: a.mimeType,
    data_b64: a.dataB64,
  }));
}

// Chunked uploads into the runner workspace (fs_upload). The Server WS read limit is 16 MiB, so
// 512 KiB raw chunks keep every frame comfortably small.
const WORKSPACE_UPLOAD_CHUNK_BYTES = 512 * 1024;
const WORKSPACE_UPLOAD_MAX_BYTES = 512 * 1024 * 1024;

interface WorkspaceUploadPayload {
  upload_id?: string;
  rel_path?: string;
  abs_path?: string;
  name?: string;
  size?: number;
  done?: boolean;
}

function blobToBase64(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => {
      const dataUrl = typeof reader.result === 'string' ? reader.result : '';
      const idx = dataUrl.indexOf(',');
      if (idx < 0) {
        reject(new Error('Failed to read file chunk'));
        return;
      }
      resolve(dataUrl.slice(idx + 1));
    };
    reader.onerror = () => reject(reader.error || new Error('Failed to read file chunk'));
    reader.readAsDataURL(blob);
  });
}

function readPersistedFollowUpQueues(): Record<string, QueuedFollowUp[]> {
  try {
    const raw = safeStorageGet(FOLLOW_UP_QUEUES_STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as Record<string, QueuedFollowUp[]>;
    if (!parsed || typeof parsed !== 'object') return {};
    const out: Record<string, QueuedFollowUp[]> = {};
    for (const [sid, list] of Object.entries(parsed)) {
      if (sid && Array.isArray(list) && list.length > 0) {
        const cleaned: QueuedFollowUp[] = list
          .filter((it) => it && typeof it.id === 'string' && typeof it.text === 'string')
          .map((it): QueuedFollowUp => {
            const attachments = sanitizeFollowUpAttachments(it.attachments);
            const files = sanitizeFollowUpFiles(it.files);
            return {
              id: it.id,
              text: it.text,
              ...(attachments ? { attachments } : {}),
              ...(files ? { files } : {}),
              createdAt: it.createdAt,
            };
          })
          .filter(
            (it) =>
              it.text.trim().length > 0 ||
              (it.attachments && it.attachments.length > 0) ||
              (it.files && it.files.length > 0),
          );
        if (cleaned.length > 0) {
          out[sid] = cleaned;
        }
      }
    }
    return out;
  } catch {
    return {};
  }
}

function persistFollowUpQueues(next: Record<string, QueuedFollowUp[]>): void {
  const compact: Record<string, QueuedFollowUp[]> = {};
  for (const [sid, list] of Object.entries(next)) {
    if (sid && Array.isArray(list) && list.length > 0) {
      compact[sid] = list;
    }
  }
  if (Object.keys(compact).length === 0) {
    safeStorageRemove(FOLLOW_UP_QUEUES_STORAGE_KEY);
    return;
  }
  try {
    safeStorageSet(FOLLOW_UP_QUEUES_STORAGE_KEY, JSON.stringify(compact));
    if (safeStorageGet(FOLLOW_UP_QUEUES_STORAGE_KEY) !== null) {
      return;
    }
  } catch {
    // fall through to text-only fallback
  }
  // Fallback when large base64 attachments exceed localStorage quota: keep metadata/text persisted
  // while full attachments remain intact in the in-memory Zustand store for the active session.
  const textOnly: Record<string, QueuedFollowUp[]> = {};
  for (const [sid, list] of Object.entries(compact)) {
    textOnly[sid] = list.map((it) => ({ id: it.id, text: it.text, createdAt: it.createdAt }));
  }
  safeStorageSet(FOLLOW_UP_QUEUES_STORAGE_KEY, JSON.stringify(textOnly));
}

interface PendingUserPromptEntry {
  text: string;
  createdAt: number;
}

interface PendingPromptPayload {
  payload: Record<string, unknown>;
  runnerId: string;
  createdAt: number;
}

// Full prompt frames awaiting confirmation, kept in memory (base64 images would overflow
// localStorage). On WebSocket reconnect an unconfirmed prompt is re-sent with the same
// prompt_id; the Server dedupes by prompt_id so a retry can never double-execute.
const pendingPromptPayloads = new Map<string, PendingPromptPayload>();

function setPendingPromptPayload(sessionId: string, payload: Record<string, unknown>, runnerId: string): void {
  if (!sessionId) return;
  pendingPromptPayloads.set(sessionId, { payload, runnerId, createdAt: Date.now() });
}

function makePromptId(): string {
  try {
    if (typeof globalThis.crypto?.randomUUID === 'function') {
      return `prm_${globalThis.crypto.randomUUID()}`;
    }
  } catch {
    // fall through to timestamp-based id
  }
  return `prm_${Date.now()}_${Math.random().toString(36).slice(2, 10)}`;
}

function readPendingUserPrompts(): Record<string, PendingUserPromptEntry> {
  try {
    const raw = safeStorageGet(PENDING_PROMPTS_STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as Record<string, PendingUserPromptEntry>;
    if (!parsed || typeof parsed !== 'object') return {};
    const now = Date.now();
    const out: Record<string, PendingUserPromptEntry> = {};
    for (const [sid, entry] of Object.entries(parsed)) {
      if (
        sid &&
        entry &&
        typeof entry.text === 'string' &&
        typeof entry.createdAt === 'number' &&
        now - entry.createdAt <= PENDING_PROMPT_TTL_MS
      ) {
        out[sid] = entry;
      }
    }
    return out;
  } catch {
    return {};
  }
}

function setPendingUserPrompt(sessionId: string, text: string): void {
  const trimmed = text.trim();
  if (!sessionId || !trimmed || /^\/compact(?:\s|$)/i.test(trimmed)) return;
  const current = readPendingUserPrompts();
  current[sessionId] = { text: trimmed, createdAt: Date.now() };
  safeStorageSet(PENDING_PROMPTS_STORAGE_KEY, JSON.stringify(current));
}

function clearPendingUserPrompt(sessionId: string): void {
  if (!sessionId) return;
  pendingPromptPayloads.delete(sessionId);
  const current = readPendingUserPrompts();
  if (!(sessionId in current)) return;
  delete current[sessionId];
  if (Object.keys(current).length === 0) {
    safeStorageRemove(PENDING_PROMPTS_STORAGE_KEY);
  } else {
    safeStorageSet(PENDING_PROMPTS_STORAGE_KEY, JSON.stringify(current));
  }
}

function isViewingSession(state: { mainView: string; activeSessionId: string }, sid: string): boolean {
  return Boolean(sid) && state.mainView === 'workspace' && state.activeSessionId === sid;
}

function isTrackableUnreadSession(
  state: { sessions: SessionRecord[]; childSessionsByParent: Record<string, SessionRecord[]> },
  sid: string,
): boolean {
  if (!sid || sid.startsWith('sess_cron_')) return false;
  for (const children of Object.values(state.childSessionsByParent)) {
    if (children.some((c) => c.id === sid)) return false;
  }
  return true;
}

const VALID_SETTINGS_SECTIONS = new Set<SettingsSectionId>([
  'general',
  'appearance',
  'providers',
  'runners',
  'worktrees',
  'credentials',
  'remote',
  'browser',
  'computer',
  'agents',
  'memories',
  'plugins',
  'channels',
  'mcp',
  'skills',
  'websearch',
  'workflows',
  'automations',
  'usage',
  'performance',
  'archives',
  'storage',
]);

function normalizeSettingsSection(raw?: string | null): SettingsSectionId {
  const clean = (raw || '').trim() as SettingsSectionId;
  return VALID_SETTINGS_SECTIONS.has(clean) ? clean : 'general';
}

export function readPersistedViewState(): {
  mainView: 'workspace' | 'plugin' | 'settings';
  settingsSection: SettingsSectionId;
  activePluginId?: string;
} {
  if (typeof window !== 'undefined') {
    try {
      const params = new URLSearchParams(window.location.search);
      const qView = params.get('view')?.trim();
      const qSection = params.get('section')?.trim();
      const qPlugin = params.get('plugin')?.trim() || '';
      if (qView === 'settings') {
        return {
          mainView: 'settings',
          settingsSection: normalizeSettingsSection(qSection || safeStorageGet(SETTINGS_SECTION_STORAGE_KEY)),
        };
      }
      if (qView === 'plugin') {
        const pid = qPlugin || safeStorageGet(ACTIVE_PLUGIN_STORAGE_KEY)?.trim() || '';
        if (pid) {
          return {
            mainView: 'plugin',
            settingsSection: normalizeSettingsSection(safeStorageGet(SETTINGS_SECTION_STORAGE_KEY)),
            activePluginId: pid,
          };
        }
      }
      if (qView === 'workspace' || params.has('session')) {
        return {
          mainView: 'workspace',
          settingsSection: normalizeSettingsSection(safeStorageGet(SETTINGS_SECTION_STORAGE_KEY)),
        };
      }
    } catch {
      // ignore URL parse errors
    }
  }
  const savedView = safeStorageGet(MAIN_VIEW_STORAGE_KEY)?.trim();
  const savedSection = normalizeSettingsSection(safeStorageGet(SETTINGS_SECTION_STORAGE_KEY));
  const savedPlugin = safeStorageGet(ACTIVE_PLUGIN_STORAGE_KEY)?.trim() || '';
  if (savedView === 'plugin' && savedPlugin) {
    return {
      mainView: 'plugin',
      settingsSection: savedSection,
      activePluginId: savedPlugin,
    };
  }
  return {
    mainView: savedView === 'settings' ? 'settings' : 'workspace',
    settingsSection: savedSection,
  };
}

export function persistViewState(
  mainView: 'workspace' | 'plugin' | 'settings',
  settingsSection?: SettingsSectionId,
  activePluginId?: string,
): void {
  const section = settingsSection ? normalizeSettingsSection(settingsSection) : undefined;
  const pluginId = (activePluginId || '').trim();
  safeStorageSet(MAIN_VIEW_STORAGE_KEY, mainView);
  if (pluginId) {
    safeStorageSet(ACTIVE_PLUGIN_STORAGE_KEY, pluginId);
  }
  if (section) {
    safeStorageSet(SETTINGS_SECTION_STORAGE_KEY, section);
  }
  if (typeof window !== 'undefined' && typeof window.history?.replaceState === 'function') {
    try {
      const url = new URL(window.location.href);
      if (mainView === 'settings') {
        url.searchParams.set('view', 'settings');
        url.searchParams.set(
          'section',
          section || normalizeSettingsSection(safeStorageGet(SETTINGS_SECTION_STORAGE_KEY)),
        );
        url.searchParams.delete('plugin');
      } else if (mainView === 'plugin' && pluginId) {
        url.searchParams.set('view', 'plugin');
        url.searchParams.set('plugin', pluginId);
        url.searchParams.delete('section');
      } else {
        url.searchParams.delete('view');
        url.searchParams.delete('section');
        url.searchParams.delete('plugin');
      }
      window.history.replaceState(null, '', url.pathname + url.search + url.hash);
    } catch {
      // ignore history errors in non-http test environments
    }
  }
}

function composerDraftKey(sessionId?: string | null): string {
  const clean = (sessionId || '').trim();
  return clean || COMPOSER_DRAFT_NEW_KEY;
}

function readComposerDraftsMap(): Record<string, string> {
  try {
    const raw = safeStorageGet(COMPOSER_DRAFTS_STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    if (!parsed || typeof parsed !== 'object') return {};
    const out: Record<string, string> = {};
    for (const [k, v] of Object.entries(parsed as Record<string, unknown>)) {
      if (typeof v === 'string' && v.length > 0) {
        out[k] = v;
      }
    }
    return out;
  } catch {
    return {};
  }
}

// Share the existing draft snapshot with sidebar rows without reading storage per row.
export const useComposerDrafts = create<Record<string, string>>(() => readComposerDraftsMap());

export function readPersistedComposerDraft(sessionId?: string | null): string {
  const map = readComposerDraftsMap();
  return map[composerDraftKey(sessionId)] || '';
}

export function persistComposerDraft(sessionId: string | null | undefined, text: string): void {
  const key = composerDraftKey(sessionId);
  const map = readComposerDraftsMap();
  if (!text) {
    if (!(key in map)) return;
    delete map[key];
  } else {
    delete map[key];
    map[key] = text;
    const keys = Object.keys(map);
    if (keys.length > MAX_CACHED_COMPOSER_DRAFTS) {
      for (const oldKey of keys.slice(0, keys.length - MAX_CACHED_COMPOSER_DRAFTS)) {
        delete map[oldKey];
      }
    }
  }
  if (Object.keys(map).length === 0) {
    safeStorageRemove(COMPOSER_DRAFTS_STORAGE_KEY);
  } else {
    safeStorageSet(COMPOSER_DRAFTS_STORAGE_KEY, JSON.stringify(map));
  }
  useComposerDrafts.setState(map, true);
}

export function readPersistedSessionId(): string {
  if (typeof window !== 'undefined') {
    try {
      const fromQuery = new URLSearchParams(window.location.search).get('session')?.trim();
      if (fromQuery) return fromQuery;
    } catch {
      // ignore URL parse errors
    }
  }
  return safeStorageGet(ACTIVE_SESSION_STORAGE_KEY)?.trim() || '';
}

export function persistActiveSessionId(sessionId: string): void {
  const clean = (sessionId || '').trim();
  if (clean) {
    safeStorageSet(ACTIVE_SESSION_STORAGE_KEY, clean);
  } else {
    safeStorageRemove(ACTIVE_SESSION_STORAGE_KEY);
  }
  if (typeof window !== 'undefined' && typeof window.history?.replaceState === 'function') {
    try {
      const url = new URL(window.location.href);
      if (clean) {
        url.searchParams.set('session', clean);
      } else {
        url.searchParams.delete('session');
      }
      window.history.replaceState(null, '', url.pathname + url.search + url.hash);
    } catch {
      // ignore history errors in non-http test environments
    }
  }
}

let wsHandlersWired = false;
let hostEventsWired = false;

export function applyDocumentTheme(theme: UserPreferences['theme']): void {
  safeStorageSet('nex.theme', theme);
  if (typeof document === 'undefined') return;
  const prefersDark =
    typeof window !== 'undefined' && typeof window.matchMedia === 'function'
      ? window.matchMedia('(prefers-color-scheme: dark)').matches
      : true;
  const isDark = theme === 'dark' || (theme === 'system' && prefersDark);
  document.documentElement.classList.toggle('dark', isDark);
}

const VALID_ACCENTS = new Set(['theme', 'cobalt', 'indigo', 'emerald', 'amber', 'rose', 'graphite']);

export function applyDocumentAccent(accent?: string): void {
  const normalized = accent && VALID_ACCENTS.has(accent) ? accent : 'cobalt';
  safeStorageSet('nex.accent', normalized);
  if (typeof document === 'undefined') return;
  document.documentElement.setAttribute('data-accent', normalized);
}

function appendOptimisticUserPrompt(
  prev: SessionStreamState | undefined,
  text: string,
  images?: ChatImageBlock[],
): SessionStreamState {
  const base = prev || emptyStreamState();
  if ((!images || images.length === 0) && /^\/compact(?:\s|$)/i.test(text.trim())) {
    const optId = `opt_cmp_${crypto.randomUUID().slice(0, 8)}`;
    return {
      ...base,
      running: true,
      runStartedAt: Date.now(),
      items: [
        ...base.items,
        {
          id: optId,
          role: 'compaction',
          text: '',
          thinking: '',
          toolCalls: [],
          compaction: { status: 'compacting', reason: 'manual' },
          streaming: true,
          optimistic: true,
        },
      ],
    };
  }
  const optId = `opt_usr_${crypto.randomUUID().slice(0, 8)}`;
  return {
    ...base,
    running: true,
    runStartedAt: Date.now(),
    items: [
      ...base.items,
      {
        id: optId,
        role: 'user',
        text,
        thinking: '',
        images: images && images.length > 0 ? images : undefined,
        toolCalls: [],
        optimistic: true,
      },
    ],
  };
}

function resolveCatalogModel(
  models: ModelMeta[],
  providerId?: string,
  modelId?: string,
  acpModels: ModelMeta[] = [],
): { providerId: string; modelId: string } {
  const p = (providerId || '').trim();
  const m = (modelId || '').trim();
  if (!p || !m) return { providerId: '', modelId: '' };
  if (isACP(p)) {
    if (acpModels.some((it) => it.provider_id === p && it.id === m)) {
      return { providerId: p, modelId: m };
    }
    const first = acpModels.find((it) => it.provider_id === p);
    if (first) {
      return { providerId: first.provider_id, modelId: first.id };
    }
    return { providerId: p, modelId: m };
  }
  if (models.some((it) => it.provider_id === p && it.id === m)) {
    return { providerId: p, modelId: m };
  }
  return { providerId: '', modelId: '' };
}

function insertConcreteRightTab(
  tabs: WorkbenchTab[],
  activeId: string,
  sidePaneWasOpen: boolean,
  newTab: WorkbenchTab,
): { rightTabs: WorkbenchTab[]; activeRightTabId: string } {
  if (!sidePaneWasOpen) {
    const clean = tabs.filter((t) => t.kind !== 'new_tab');
    return { rightTabs: [...clean, newTab], activeRightTabId: newTab.id };
  }
  const activeIdx = tabs.findIndex((t) => t.id === activeId);
  if (activeIdx >= 0 && tabs[activeIdx].kind === 'new_tab') {
    const nextTabs = [...tabs];
    nextTabs[activeIdx] = newTab;
    return { rightTabs: nextTabs, activeRightTabId: newTab.id };
  }
  return { rightTabs: [...tabs, newTab], activeRightTabId: newTab.id };
}

let gitSummaryInFlight: Promise<GitSummary | null> | null = null;
let gitSummaryInFlightDiffs = false;
const acpUsageInFlight = new Map<string, Promise<ACPUsageResult | null>>();
let magpieDetectInFlight: Promise<void> | null = null;

export interface AppState {
  hostInfo: HostInfo | null;
  remoteTransportStatus: TransportStatus | null;
  pendingPairInviteURI: string;
  serverConnectRequired: boolean;
  activeServerUrl: string;
  wsConnected: boolean;
  authChecked: boolean;
  authEnabled: boolean;
  authenticated: boolean;
  locale: LocaleCode;
  mainView: 'workspace' | 'plugin' | 'settings';
  activePluginId: string;
  settingsSection: SettingsSectionId;
  sidebarVisible: boolean;
  sidePaneVisible: boolean;
  sidePaneFullscreen: boolean;
  showBottomPanel: boolean;
  quickSearchOpen: boolean;
  previewImage: {
    src: string;
    alt?: string;
    kind?: 'image' | 'pdf' | 'html';
    downloadUrl?: string;
  } | null;
  pinnedSessionIds: Record<string, boolean>;
  unreadSessionIds: Record<string, boolean>;

  runners: RunnerRecord[];
  providers: ProviderRecord[];
  magpieDetect: {
    checked: boolean;
    available: boolean;
    base_url: string;
    name: string;
    driver: ProviderRecord['driver'];
    models: string[];
    model_count: number;
  } | null;
  magpieBannerDismissed: boolean;
  magpieSettingUp: boolean;
  acpAgents: ACPConfig[];
  acpUsageLoading: Record<string, boolean>;
  acpUsageErrors: Record<string, string>;
  models: ModelMeta[];
  preferences: UserPreferences;
  sessions: SessionRecord[];
  childSessionsByParent: Record<string, SessionRecord[]>;
  archivedSessions: SessionRecord[];
  agentProfiles: AgentProfile[];
  memories: MemoryRecord[];
  sshTargets: SSHTargetRecord[];
  reverseDialTargets: ReverseDialTargetRecord[];
  skills: SkillRecord[];
  plugins: PluginRecord[];
  appPlugins: AppPluginRecord[];
  workflows: WorkflowRecord[];
  mcpServers: MCPServerRecord[];
  cronJobs: CronJobRecord[];
  credentials: CredentialRecord[];
  worktrees: WorktreeRecord[];
  worktreeSettings: WorktreeSettings | null;
  worktreeSetupLogs: Record<string, string>;
  draftWorktreeMode: 'local' | 'worktree';
  draftWorktreeId: string;
  draftWorktreeName: string;
  draftWorktreeBaseRef: string;
  draftWorktreeBranchMode: 'branch' | 'detached' | '';
  draftWorktreeCarryDirty: boolean;
  draftWorktreeCreating: boolean;
  worktreeDiffMode: 'working' | 'branch_vs_base';
  worktreeDiffMeta: { base_ref?: string; base_commit?: string; ahead_count?: number; behind_count?: number } | null;
  todaySummary: UsageSummary | null;

  selectedRunnerId: string;
  selectedWorkspacePath: string;
  recentWorkspaces: Array<{ runnerId: string; path: string }>;
  selectedProviderId: string;
  selectedModelId: string;
  draftProviderId: string;
  draftModelId: string;
  draftModelsByScope: Record<string, string>;
  recentModels: RecentModelEntry[];
  draftThinkingEffort: ThinkingEffort;
  sessionModels: Record<string, { providerId: string; modelId: string }>;
  sessionEfforts: Record<string, ThinkingEffort>;
  modelEfforts: Record<string, ThinkingEffort>;
  hiddenModelKeys: Record<string, boolean>;
  providerOrder: string[];
  modelOrder: Record<string, string[]>;
  thinkingEffort: ThinkingEffort;
  permissionMode: 'full_access' | 'interactive' | 'read_only' | 'plan';
  /** Default mode applied to brand-new sessions (persisted in localStorage). */
  defaultPermissionMode: 'full_access' | 'interactive' | 'read_only' | 'plan';
  /** Remembers each session's pre-plan execution mode so approving a plan restores it instead of always dropping to interactive. */
  prePlanPermissionModes: Record<string, 'interactive' | 'full_access'>;
  /** Draft ACP permission mode id for new ACP conversations. */
  acpMode: string;
  activeSessionId: string;
  composerText: string;
  composerSessionRefs: Record<string, string>;
  composerAttachments: ComposerAttachment[];
  composerAttachmentsBySession: Record<string, ComposerAttachment[]>;
  composerFileAttachments: ComposerFileAttachment[];
  composerFileAttachmentsBySession: Record<string, ComposerFileAttachment[]>;
  editingMessage: { sessionId: string; seq: number; originalText: string } | null;
  forkingSessionId: string;
  archivingSessionIds: Record<string, boolean>;
  aiRenamingSessionIds: Record<string, boolean>;

  streams: Record<string, SessionStreamState>;
  followUpQueues: Record<string, QueuedFollowUp[]>;
  gitSummary: GitSummary | null;
  gitDiffLoading: boolean;
  browserStates: Record<string, BrowserSessionState>;
  browserErrors: Record<string, string>;
  browserAutoOpenedSessions: Record<string, boolean>;
  browserProbes: Record<string, BrowserProbeResult>;
  browserInstalling: Record<string, boolean>;
  browserInstallProgress: Record<string, BrowserInstallProgress>;
  computerStates: Record<string, ComputerSessionState>;
  computerStreamPrefs: Record<string, { displayId: string; resolutionKey: string; fps: number }>;
  computerAutoOpenedSessions: Record<string, boolean>;
  computerProbes: Record<string, ComputerProbeResult>;
  notificationToasts: InAppNotificationToast[];
  appUpdate: AppUpdateCheckResult | null;
  checkingAppUpdate: boolean;
  appUpdateError: string;
  updateDownload: UpdateDownloadProgress | null;
  updateBannerDismissed: boolean;
  serverRestarting: boolean;

  rightTabs: WorkbenchTab[];
  activeRightTabId: string;
  sidePaneBySession: Record<string, { sidePaneVisible: boolean; rightTabs: WorkbenchTab[]; activeRightTabId: string }>;
  bottomTerminals: BottomTerminalEntry[];
  activeBottomTermId: string;
  bottomTerminalBySession: Record<string, BottomTerminalSessionState>;

  openSettings: (section?: SettingsSectionId) => void;
  closeSettings: () => void;
  openPluginView: (pluginId: string) => void;
  closePluginView: () => void;
  refreshAppPlugins: () => Promise<void>;
  openPluginRightTab: (pluginId: string, title?: string) => void;
  setLocale: (loc: LocaleCode) => void;
  togglePinSession: (sessionId: string) => void;
  toggleSidebar: () => void;
  toggleSidePane: () => void;
  setSidePaneFullscreen: (fullscreen: boolean) => void;
  toggleSidePaneFullscreen: () => void;
  toggleBottomPanel: () => void;
  setQuickSearchOpen: (open: boolean) => void;
  openImagePreview: (img: {
    src: string;
    alt?: string;
    kind?: 'image' | 'pdf' | 'html';
    downloadUrl?: string;
  }) => void;
  closeImagePreview: () => void;

  setComposerText: (text: string) => void;
  registerComposerSessionRef: (label: string, sessionId: string) => void;
  startEditingMessage: (sessionId: string, seq: number, text: string) => void;
  cancelEditingMessage: () => void;
  addComposerAttachment: (att: ComposerAttachment) => void;
  removeComposerAttachment: (id: string) => void;
  clearComposerAttachments: () => void;
  addComposerFileAttachment: (att: ComposerFileAttachment, sessionId?: string) => void;
  updateComposerFileAttachment: (id: string, patch: Partial<ComposerFileAttachment>) => void;
  removeComposerFileAttachment: (id: string) => void;
  clearComposerFileAttachments: () => void;
  appendComposerRef: (refText: string) => void;
  setSelectedRunner: (id: string, workspacePath?: string) => void;
  setSelectedProvider: (providerId: string) => void;
  setSelectedModel: (providerId: string, modelId: string) => void;
  toggleModelVisibility: (providerId: string, modelId: string) => void;
  reorderProviders: (orderedIds: string[]) => void;
  reorderProviderModels: (providerId: string, orderedIds: string[]) => void;
  setThinkingEffort: (effort: ThinkingEffort) => void;
  setPermissionMode: (mode: 'full_access' | 'interactive' | 'read_only' | 'plan') => void;
  setDefaultPermissionMode: (mode: 'full_access' | 'interactive' | 'read_only' | 'plan') => void;
  setAcpMode: (mode: string) => void;
  patchACPUsage: (runnerId: string, agentId: string, usage: ACPUsageResult) => void;
  refreshACPUsage: (
    runnerId: string,
    agentId: string,
    opts?: { command?: string },
  ) => Promise<ACPUsageResult | null>;
  updateSkin: (id: string) => Promise<void>;
  updateThemeQuick: (theme: UserPreferences['theme']) => Promise<void>;
  updateAccentQuick: (accent: NonNullable<UserPreferences['accent_color']>) => Promise<void>;
  pushNotificationToast: (toast: Omit<InAppNotificationToast, 'id' | 'createdAt'>) => void;
  dismissNotificationToast: (id: string) => void;
  dispatchClientNotification: (payload: ClientNotificationPayload) => Promise<void>;
  checkForAppUpdates: (force?: boolean) => Promise<AppUpdateCheckResult | null>;
  downloadAppUpdate: () => Promise<void>;
  installAppUpdate: () => Promise<void>;
  setAutoCheckUpdates: (enabled: boolean) => Promise<void>;
  setAutoDownloadUpdates: (enabled: boolean) => Promise<void>;
  skipAppUpdateVersion: (version: string) => Promise<void>;
  dismissUpdateBanner: () => void;
  detectLocalMagpie: (opts?: { force?: boolean }) => Promise<void>;
  setupLocalMagpie: () => Promise<{
    ok: boolean;
    addedCount: number;
    matchedCount: number;
    provider?: ProviderRecord;
    error?: string;
  }>;
  dismissMagpieBanner: () => void;
  setUpdateDownload: (progress: UpdateDownloadProgress | null) => void;
  setServerRestarting: (restarting: boolean) => void;

  bootstrap: () => Promise<void>;
  connectToServer: (rawUrl: string) => Promise<{ ok: boolean; error?: string }>;
  useLocalDesktopMode: () => Promise<{ ok: boolean; error?: string }>;
  pairWithURI: (rawURI: string, deviceName?: string) => Promise<{ ok: boolean; error?: string }>;
  connectPairedHost: (nodeID: string) => Promise<{ ok: boolean; error?: string }>;
  removePairedHost: (nodeID: string) => Promise<{ ok: boolean; error?: string }>;
  reconnectRemote: () => Promise<void>;
  clearPendingPairInvite: () => void;
  openServerConnect: () => void;
  cancelServerConnect: () => void;
  checkAuthStatus: () => Promise<{ enabled: boolean; authenticated: boolean }>;
  loginWithPassword: (password: string, opts?: { rememberPassword?: boolean }) => Promise<{ ok: boolean; error?: string }>;
  logoutWeb: () => Promise<void>;
  updateWebPassword: (currentPassword: string, newPassword: string) => Promise<{ ok: boolean; enabled?: boolean; error?: string }>;
  refreshInitialData: () => Promise<void>;
  refreshRegistries: () => Promise<void>;
  /** Lightweight refresh of top-level sessions + child session metadata only. */
  refreshSessions: () => Promise<void>;
  /**
   * Ensures a (child) session stream is hydrated from REST and live-subscribed via WS
   * without changing the active conversation.
   */
  ensureSessionStream: (sessionId: string) => Promise<void>;
  selectSession: (
    sessionId: string,
    opts?: { preserveView?: boolean; preloaded?: [RawSessionEventRow[], TurnTelemetry[]] },
  ) => Promise<void>;
  loadOlderEvents: (sessionId: string) => Promise<void>;
  startNewSession: (runnerId?: string, workspacePath?: string) => void;
  startNewSessionWithModel: (providerId: string, modelId: string) => void;
  togglePinRecentModel: (providerId: string, modelId: string) => void;
  renameSession: (sessionId: string, newTitle: string) => Promise<void>;
  aiRenameSession: (sessionId: string) => Promise<{ title?: string; error?: string }>;
  detachSession: (sessionId: string) => Promise<SessionRecord | null>;
  renameRunner: (runnerId: string, name: string) => Promise<void>;
  deleteSession: (sessionId: string) => Promise<void>;
  forkSession: (
    sessionId: string,
    opts?: { upToSeq?: number; beforeSeq?: number; title?: string; prefillText?: string },
  ) => Promise<string | null>;
  searchSessions: (query: string) => Promise<SessionSearchHit[]>;
  exportSessionMarkdown: (sessionId: string) => Promise<{ filename: string; markdown: string } | null>;
  exportSessionBundle: (sessionId: string) => Promise<void>;
  rewindSessionFiles: (sessionId: string, beforeSeq: number) => Promise<RewindResult | null>;
  consolidateMemories: (opts?: {
    providerId?: string;
    modelId?: string;
  }) => Promise<{ before_count: number; after_count: number; summary: string; memories: MemoryRecord[] } | null>;
  sendPromptOrSteer: (
    overrideText?: string,
    mode?: 'follow_up' | 'steer' | 'approve_plan' | 'approve_plan_full',
    overrideAttachments?: ComposerAttachment[],
    overrideFiles?: ComposerFileAttachment[],
  ) => void;
  resumeGoal: (goalId: string, objective: string) => void;
  editAndResendMessage: (sessionId: string, fromSeq: number, newText: string) => Promise<void>;
  deleteMessageFromSeq: (sessionId: string, fromSeq: number) => Promise<void>;
  queueFollowUp: (text: string) => void;
  removeFollowUp: (sessionId: string, id: string) => void;
  promoteFollowUpToSteer: (sessionId: string, id: string) => void;
  abortActiveSession: () => void;
  stopBackgroundTask: (taskId: string, sessionId?: string) => void;
  resolveApproval: (
    approvalId: string,
    approved: boolean,
    opts?: { switchToFullAccess?: boolean; approveDirectory?: boolean; approveScope?: boolean },
  ) => void;
  resolveUIPrompt: (requestId: string, confirmed: boolean, value: string, canceled?: boolean) => void;

  archiveSession: (sessionId: string) => Promise<void>;
  unarchiveSession: (sessionId: string) => Promise<void>;
  deleteArchivedPermanently: (sessionId: string) => Promise<void>;
  deleteAllArchivedPermanently: () => Promise<number>;

  openSubagentTab: (data: SubagentInspectorData) => void;
  openRightTab: (kind: WorkbenchTabKind, title?: string) => Promise<void>;
  closeRightTab: (tabId: string) => void;
  setActiveRightTab: (tabId: string) => void;
  focusRightTab: (tabId: string) => void;
  openFileInPreviewTab: (relPath: string, line?: number) => Promise<void>;
  listWorkspaceDir: (relPath: string) => Promise<DirEntry[]>;
  uploadWorkspaceFile: (
    file: File,
  ) => Promise<{ relPath: string; absPath: string; name: string; size: number }>;
  browseRunnerDirs: (runnerId: string, dirPath?: string, includeHidden?: boolean) => Promise<BrowseDirsResult>;
  searchWorkspaceFiles: (query: string) => Promise<string[]>;
  listWorkspaceWorkflows: () => Promise<WorkflowRecord[]>;
  refreshGitSummary: (includeDiffs?: boolean) => Promise<GitSummary | null>;
  gitStage: (relPath?: string) => Promise<void>;
  gitUnstage: (relPath?: string) => Promise<void>;
  gitDiscard: (relPath: string) => Promise<void>;
  gitCommit: (message: string) => Promise<{ ok: boolean; commit?: string; error?: string }>;
  gitListBranches: () => Promise<{ current: string; branches: string[] }>;
  gitCheckout: (branch: string, createBranch?: boolean) => Promise<{ ok: boolean; error?: string }>;
  setDraftWorktreeConfig: (patch: Partial<{
    draftWorktreeMode: 'local' | 'worktree';
    draftWorktreeId: string;
    draftWorktreeName: string;
    draftWorktreeBaseRef: string;
    draftWorktreeBranchMode: 'branch' | 'detached' | '';
    draftWorktreeCarryDirty: boolean;
  }>) => void;
  startNewConversationInWorktree: (wt: WorktreeRecord) => void;
  loadWorktrees: (opts?: { runnerId?: string; repoRootPath?: string; reconcile?: boolean; includeExternal?: boolean }) => Promise<WorktreeRecord[]>;
  loadWorktreeRefs: (runnerId: string, repoPath: string) => Promise<RepoRefsInfo | null>;
  loadWorktreeSettings: () => Promise<WorktreeSettings | null>;
  saveWorktreeSettings: (cfg: WorktreeSettings) => Promise<WorktreeSettings | null>;
  createWorktree: (req: {
    runner_id: string;
    repo_path: string;
    name?: string;
    base_ref?: string;
    branch_mode?: string;
    checkout_branch?: string;
    carry_dirty?: boolean;
    attach_session_id?: string;
  }) => Promise<WorktreeRecord>;
  updateWorktreeMeta: (id: string, patch: { name?: string; keep_policy?: 'auto' | 'pinned' }) => Promise<WorktreeRecord | null>;
  removeWorktree: (id: string, opts?: { force?: boolean; deleteBranch?: boolean }) => Promise<{ ok: boolean; conflict?: boolean; error?: string }>;
  pruneWorktrees: (runnerId: string, repoPath?: string, scope?: 'orphaned' | 'merged' | 'clean_stale') => Promise<WorktreePruneResult | null>;
  retryWorktreeSetup: (id: string) => Promise<WorktreeRecord | null>;
  materializeWorktreeBranch: (id: string, branchName?: string) => Promise<WorktreeRecord | null>;
  setWorktreeDiffMode: (mode: 'working' | 'branch_vs_base') => Promise<void>;
  loadWorktreeDiff: (id: string, mode?: 'working' | 'branch_vs_base', relPath?: string) => Promise<WorktreeDiffBaseResult | null>;
  applyWorktree: (id: string, opts?: { scope?: 'all' | 'committed' | 'working'; remove_after?: boolean; force?: boolean }) => Promise<WorktreeApplyResult>;
  syncWorktreeBase: (id: string, opts?: { strategy?: 'rebase' | 'merge'; base_ref?: string; fetch?: boolean }) => Promise<WorktreeSyncBaseResult>;
  mergeWorktree: (id: string, opts?: { target_branch?: string; strategy?: 'squash' | 'merge' | 'ff'; commit_message?: string; auto_commit?: boolean; remove_after?: boolean }) => Promise<WorktreeMergeResult>;
  pushWorktree: (id: string, opts?: { remote?: string; branch_name?: string; set_upstream?: boolean; force_with_lease?: boolean }) => Promise<WorktreePushResult>;
  createWorktreePR: (id: string, opts?: { title?: string; body?: string; base_branch?: string; draft?: boolean }) => Promise<WorktreePRResult>;
  refreshWorktreePR: (id: string) => Promise<WorktreePRResult | null>;
  handoffSession: (sessionId: string, req: {
    direction: 'to_local' | 'to_worktree';
    name?: string;
    base_ref?: string;
    branch_mode?: string;
    carry_dirty?: boolean;
    clean_source_dirty?: boolean;
    remove_after?: boolean;
    force?: boolean;
    preserve_session?: boolean;
  }) => Promise<WorktreeHandoffResult>;
  spawnBottomTerminal: () => Promise<void>;
  closeBottomTerminal: (id: string) => void;
  focusBottomTerminal: (id: string) => void;

  openBrowserTab: () => void;
  clearBrowserError: (sessionId: string) => void;
  sendBrowserControl: (req: {
    session_id?: string;
    tab_id?: string;
    action: string;
    url?: string;
    width?: number;
    height?: number;
    device_scale?: number;
    quality?: number;
    max_width?: number;
    max_height?: number;
  }) => Promise<BrowserSessionState | null>;
  sendBrowserInput: (ev: {
    session_id?: string;
    tab_id?: string;
    kind: 'mouse' | 'wheel' | 'key' | 'text';
    type?: string;
    x?: number;
    y?: number;
    button?: string;
    buttons?: number;
    click_count?: number;
    delta_x?: number;
    delta_y?: number;
    key?: string;
    code?: string;
    text?: string;
    modifiers?: number;
  }) => void;
  resolveBrowserHandoff: (sessionId: string, tabId: string, resumed: boolean) => void;
  probeRunnerBrowser: (runnerId: string) => Promise<BrowserProbeResult | null>;
  installRunnerBrowser: (runnerId: string, mirror?: string) => Promise<BrowserProbeResult | null>;
  openComputerTab: () => void;
  sendComputerControl: (req: {
    session_id?: string;
    stream_id?: string;
    action: string;
    display_id?: string;
    fps?: number;
    quality?: number;
  }) => Promise<ComputerSessionState | null>;
  sendComputerInput: (ev: {
    session_id?: string;
    stream_id?: string;
    kind: 'mouse' | 'wheel' | 'key' | 'text_commit' | 'clipboard_set' | 'viewport_resize';
    type?: string;
    x?: number;
    y?: number;
    norm_x?: number;
    norm_y?: number;
    normalized?: boolean;
    button?: string;
    click_count?: number;
    delta_x?: number;
    delta_y?: number;
    key?: string;
    code?: string;
    text?: string;
    modifiers?: number;
    width?: number;
    height?: number;
    dpr?: number;
  }) => void;
  resolveComputerHandoff: (sessionId: string, resumed: boolean) => void;
  probeRunnerComputer: (runnerId: string) => Promise<ComputerProbeResult | null>;
  installRunnerDisplay: (runnerId: string, mirror?: string) => Promise<ComputerProbeResult | null>;
  setComputerStreamPrefs: (
    runnerId: string,
    prefs: Partial<{ displayId: string; resolutionKey: string; fps: number }>,
  ) => void;
  startDisplaySession: (req: {
    session_id?: string;
    stream_id?: string;
    target_kind?: 'desktop' | 'browser';
    display_id?: string;
    codec?: string;
    max_fps?: number;
    width?: number;
    height?: number;
  }) => Promise<ComputerSessionState | null>;
  updateDisplaySession: (req: {
    session_id?: string;
    stream_id?: string;
    runner_id?: string;
    display_id?: string;
    width?: number;
    height?: number;
    max_fps?: number;
    transport?: 'webrtc' | 'mjpeg_fallback';
  }) => Promise<ComputerSessionState | null>;
  stopDisplaySession: (req: { session_id?: string; stream_id?: string }) => Promise<void>;
  sendDisplayWebRTCOffer: (offer: {
    session_id?: string;
    stream_id: string;
    sdp: string;
    ice_servers?: Array<{ urls: string[]; username?: string; credential?: string }>;
  }) => Promise<{ sdp: string; codec?: string } | null>;
  sendDisplayWebRTCICE: (cand: {
    session_id?: string;
    stream_id: string;
    candidate: string;
    sdp_mid?: string;
    sdp_mline_index?: number;
  }) => void;
  triggerRunnerUpdate: (
    runnerId: string,
    opts?: { mode?: 'when_idle' | 'immediate'; force?: boolean },
  ) => Promise<{ ok: boolean; error?: string }>;
  triggerAllRunnersUpdate: (opts?: {
    mode?: 'when_idle' | 'immediate';
    force?: boolean;
  }) => Promise<{ ok: boolean; triggered?: number; skipped?: number; error?: string }>;
  clearRunnerBrowserData: (runnerId: string, mode: 'cache' | 'all') => Promise<boolean>;
}

const DEFAULT_PREFS: UserPreferences = {
  theme: 'light',
  code_theme: 'github-light',
  terminal_theme: 'nex-dark',
  terminal_font_size: 13,
  terminal_cursor_style: 'block',
  terminal_cursor_blink: true,
  terminal_scrollback: 10000,
  terminal_smooth_scroll: true,
  terminal_shell: 'auto',
  font_family: 'Inter, -apple-system, BlinkMacSystemFont, "PingFang SC", sans-serif',
  mono_font_family: 'JetBrains Mono, SFMono-Regular, Menlo, monospace',
  expand_thinking: false,
  show_live_process: false,
  auto_archive_after_days: 30,
  memory_auto_extract: true,
  title_auto_rename: true,
  memory_auto_dream: true,
  notify_enabled: true,
  notify_on_complete: true,
  notify_on_input: true,
  notify_only_background: true,
};

const NOTIFY_DEDUP_WINDOW_MS = 5000;
const recentNotifyKeys = new Map<string, number>();

function formatClientNotificationCopy(
  locale: LocaleCode,
  payload: ClientNotificationPayload,
  sessions: SessionRecord[],
): { title: string; body: string } {
  const fromList = sessions.find((s) => s.id === payload.session_id)?.title?.trim() || '';
  const sessionLabel = (payload.session_title || '').trim() || fromList || formatMsg(locale, 'notify.defaultSessionTitle');

  switch (payload.kind) {
    case 'task_completed':
      return {
        title: formatMsg(locale, 'notify.taskCompletedTitle', { session: sessionLabel }),
        body: payload.body?.trim()
          ? formatMsg(locale, 'notify.taskCompletedErrorBody', { error: payload.body.trim() })
          : formatMsg(locale, 'notify.taskCompletedBody'),
      };
    case 'question':
      return {
        title: formatMsg(locale, 'notify.questionTitle', { session: sessionLabel }),
        body: [payload.title?.trim(), payload.body?.trim()].filter(Boolean).join(' — ') || formatMsg(locale, 'notify.questionDefaultBody'),
      };
    case 'approval':
      return {
        title: formatMsg(locale, 'notify.approvalTitle', { session: sessionLabel }),
        body: formatMsg(locale, 'notify.approvalBody', { tool: payload.tool_name || 'tool' }),
      };
    case 'plan_approval':
      return {
        title: formatMsg(locale, 'notify.planApprovalTitle', { session: sessionLabel }),
        body: formatMsg(locale, 'notify.planApprovalBody'),
      };
    case 'browser_handoff':
      return {
        title: formatMsg(locale, 'notify.browserHandoffTitle', { session: sessionLabel }),
        body: [payload.title?.trim(), payload.body?.trim()].filter(Boolean).join(' — ') || formatMsg(locale, 'notify.browserHandoffDefaultBody'),
      };
    case 'computer_handoff':
      return {
        title: formatMsg(locale, 'notify.computerHandoffTitle', { session: sessionLabel }),
        body: [payload.title?.trim(), payload.body?.trim()].filter(Boolean).join(' — ') || formatMsg(locale, 'notify.computerHandoffDefaultBody'),
      };
  }
}

const INITIAL_LOCALE: LocaleCode = detectBrowserLocale(safeStorageGet('nex.locale'));
applyDocumentLocale(INITIAL_LOCALE);
const INITIAL_VIEW_STATE = readPersistedViewState();

export const useNexStore = create<AppState>((set, get) => ({
  hostInfo: null,
  remoteTransportStatus: null,
  pendingPairInviteURI: '',
  serverConnectRequired: false,
  activeServerUrl: '',
  wsConnected: false,
  authChecked: false,
  authEnabled: false,
  authenticated: true,
  locale: INITIAL_LOCALE,
  mainView: INITIAL_VIEW_STATE.mainView,
  activePluginId: INITIAL_VIEW_STATE.activePluginId || '',
  settingsSection: INITIAL_VIEW_STATE.settingsSection,
  sidebarVisible: typeof window !== 'undefined' ? window.innerWidth >= 768 : true,
  sidePaneVisible: false,
  sidePaneFullscreen: false,
  showBottomPanel: false,
  quickSearchOpen: false,
  previewImage: null,
  pinnedSessionIds: (() => {
    try {
      return JSON.parse(safeStorageGet('nex.pinned.sessions') || '{}');
    } catch {
      return {};
    }
  })(),
  unreadSessionIds: (() => {
    try {
      const parsed = JSON.parse(safeStorageGet(UNREAD_SESSIONS_STORAGE_KEY) || '{}');
      if (!parsed || typeof parsed !== 'object') return {};
      const cleaned: Record<string, boolean> = {};
      for (const [sid, val] of Object.entries(parsed as Record<string, unknown>)) {
        if (val && sid && !sid.startsWith('sess_cron_')) {
          cleaned[sid] = true;
        }
      }
      return cleaned;
    } catch {
      return {};
    }
  })(),

  runners: [],
  providers: [],
  magpieDetect: null,
  magpieBannerDismissed: false,
  magpieSettingUp: false,
  acpAgents: [],
  acpUsageLoading: {},
  acpUsageErrors: {},
  models: [],
  preferences: DEFAULT_PREFS,
  sessions: [],
  childSessionsByParent: {},
  archivedSessions: [],
  agentProfiles: [],
  memories: [],
  sshTargets: [],
  reverseDialTargets: [],
  skills: [],
  plugins: [],
  appPlugins: [],
  workflows: [],
  mcpServers: [],
  cronJobs: [],
  credentials: [],
  worktrees: [],
  worktreeSettings: null,
  worktreeSetupLogs: {},
  draftWorktreeMode: 'local',
  draftWorktreeId: '',
  draftWorktreeName: '',
  draftWorktreeBaseRef: '',
  draftWorktreeBranchMode: '',
  draftWorktreeCarryDirty: false,
  draftWorktreeCreating: false,
  worktreeDiffMode: 'working',
  worktreeDiffMeta: null,
  todaySummary: null,

  selectedRunnerId: '',
  selectedWorkspacePath: '',
  recentWorkspaces: (() => {
    try {
      const raw = safeStorageGet('nex.recentWorkspaces');
      const parsed = raw ? JSON.parse(raw) : [];
      return Array.isArray(parsed) ? parsed : [];
    } catch {
      return [];
    }
  })(),
  selectedProviderId: '',
  selectedModelId: '',
  draftProviderId: readStoredDraftModel().providerId,
  draftModelId: readStoredDraftModel().modelId,
  draftModelsByScope: readStoredDraftModelsByScope(),
  recentModels: readStoredRecentModels(),
  draftThinkingEffort: (() => {
    const saved = decodeStoredEffort(safeStorageGet(DRAFT_EFFORT_STORAGE_KEY));
    return saved !== undefined ? saved : DEFAULT_NEW_SESSION_EFFORT;
  })(),
  sessionModels: {},
  sessionEfforts: readStoredSessionEfforts(),
  modelEfforts: readStoredModelEfforts(),
  hiddenModelKeys: (() => {
    try {
      const raw = safeStorageGet('nex.hiddenModels');
      return raw ? (JSON.parse(raw) as Record<string, boolean>) : {};
    } catch {
      return {};
    }
  })(),
  providerOrder: (() => {
    try {
      const raw = safeStorageGet('nex.providerOrder');
      const parsed = raw ? JSON.parse(raw) : [];
      return Array.isArray(parsed) ? (parsed as string[]) : [];
    } catch {
      return [];
    }
  })(),
  modelOrder: (() => {
    try {
      const raw = safeStorageGet('nex.modelOrder');
      return raw ? (JSON.parse(raw) as Record<string, string[]>) : {};
    } catch {
      return {};
    }
  })(),
  thinkingEffort: (() => {
    const dm = readStoredDraftModel();
    const me = readStoredModelEfforts();
    const mk = modelEffortKey(dm.providerId, dm.modelId);
    if (mk && Object.prototype.hasOwnProperty.call(me, mk)) {
      return me[mk];
    }
    const saved = decodeStoredEffort(safeStorageGet(DRAFT_EFFORT_STORAGE_KEY));
    return saved !== undefined ? saved : DEFAULT_NEW_SESSION_EFFORT;
  })(),
  permissionMode: (() => {
    const saved = safeStorageGet('nex.permissionMode');
    if (saved === 'full_access' || saved === 'interactive' || saved === 'read_only' || saved === 'plan') {
      return saved;
    }
    return 'interactive';
  })(),
  defaultPermissionMode: readDraftPermissionMode(),
  prePlanPermissionModes: readStoredPrePlanModes(),
  acpMode: safeStorageGet(DRAFT_ACP_MODE_STORAGE_KEY) || '',
  activeSessionId: '',
  composerText: readPersistedComposerDraft(''),
  composerSessionRefs: {},
  composerAttachments: [],
  composerAttachmentsBySession: {},
  composerFileAttachments: [],
  composerFileAttachmentsBySession: {},
  editingMessage: null,
  forkingSessionId: '',
  archivingSessionIds: {},
  aiRenamingSessionIds: {},

  streams: {},
  followUpQueues: readPersistedFollowUpQueues(),
  gitSummary: null,
  gitDiffLoading: false,

  rightTabs: [],
  activeRightTabId: '',
  sidePaneBySession: {},
  bottomTerminals: [],
  activeBottomTermId: '',
  bottomTerminalBySession: {},
  browserStates: {},
  browserErrors: {},
  browserAutoOpenedSessions: {},
  browserProbes: {},
  browserInstalling: {},
  browserInstallProgress: {},
  computerStates: {},
  computerStreamPrefs: {},
  computerAutoOpenedSessions: {},
  computerProbes: {},
  notificationToasts: [],
  appUpdate: null,
  checkingAppUpdate: false,
  appUpdateError: '',
  updateDownload: null,
  updateBannerDismissed: false,
  serverRestarting: false,

  openSettings: (section) => {
    const nextSection = normalizeSettingsSection(section || get().settingsSection);
    persistViewState('settings', nextSection);
    set({ mainView: 'settings', settingsSection: nextSection });
    void get().refreshRegistries();
  },
  closeSettings: () => {
    persistViewState('workspace', get().settingsSection);
    set((s) => {
      if (s.activeSessionId && s.unreadSessionIds[s.activeSessionId]) {
        const nextUnread = { ...s.unreadSessionIds };
        delete nextUnread[s.activeSessionId];
        persistUnreadSessions(nextUnread);
        return { mainView: 'workspace' as const, unreadSessionIds: nextUnread };
      }
      return { mainView: 'workspace' as const };
    });
  },
  openPluginView: (pluginId) => {
    persistViewState('plugin', get().settingsSection, pluginId);
    set({ mainView: 'plugin', activePluginId: pluginId });
  },
  closePluginView: () => {
    persistViewState('workspace', get().settingsSection);
    set({ mainView: 'workspace' as const });
  },
  refreshAppPlugins: async () => {
    const appPlugins = await apiFetch<AppPluginRecord[]>('/api/v1/app-plugins').catch(() => []);
    set({ appPlugins: appPlugins || [] });
  },
  openPluginRightTab: (pluginId, title) => {
    const plugin = get().appPlugins.find((p) => p.id === pluginId);
    const resolvedTitle = title || plugin?.manifest?.ui?.title || plugin?.name || pluginId;
    set((s) => {
      const existing = s.rightTabs.find((t) => t.kind === 'plugin' && t.pluginId === pluginId);
      const activeIdx = s.rightTabs.findIndex((t) => t.id === s.activeRightTabId);
      const wasOpen = s.sidePaneVisible && activeIdx >= 0;
      if (existing) {
        return {
          mainView: 'workspace' as const,
          sidePaneVisible: true,
          activeRightTabId: existing.id,
          rightTabs: wasOpen ? s.rightTabs : s.rightTabs.filter((t) => t.kind !== 'new_tab'),
        };
      }
      const id = `tab_${crypto.randomUUID().slice(0, 8)}`;
      const tab: WorkbenchTab = {
        id,
        kind: 'plugin',
        pluginId,
        title: resolvedTitle,
        closable: true,
      };
      return {
        mainView: 'workspace' as const,
        sidePaneVisible: true,
        ...insertConcreteRightTab(s.rightTabs, s.activeRightTabId, wasOpen, tab),
      };
    });
  },
  setLocale: (loc) => {
    safeStorageSet('nex.locale', loc);
    applyDocumentLocale(loc);
    set({ locale: loc });
  },
  togglePinSession: (sessionId) => {
    set((s) => {
      const next = { ...s.pinnedSessionIds };
      if (next[sessionId]) delete next[sessionId];
      else next[sessionId] = true;
      safeStorageSet('nex.pinned.sessions', JSON.stringify(next));
      return { pinnedSessionIds: next };
    });
  },
  toggleSidebar: () => set((s) => ({ sidebarVisible: !s.sidebarVisible })),
  toggleSidePane: () =>
    set((s) => {
      const nextOpen = !s.sidePaneVisible;
      if (nextOpen && s.rightTabs.length === 0) {
        const launcherTab: WorkbenchTab = {
          id: `tab_${crypto.randomUUID().slice(0, 8)}`,
          kind: 'new_tab',
          title: formatMsg(s.locale, 'sidePane.newTab'),
          closable: true,
        };
        return { sidePaneVisible: true, rightTabs: [launcherTab], activeRightTabId: launcherTab.id };
      }
      if (!nextOpen && s.rightTabs.length === 1 && s.rightTabs[0].kind === 'new_tab') {
        return { sidePaneVisible: false, sidePaneFullscreen: false, rightTabs: [], activeRightTabId: '' };
      }
      return { sidePaneVisible: nextOpen, ...(nextOpen ? {} : { sidePaneFullscreen: false }) };
    }),
  setSidePaneFullscreen: (fullscreen) => set({ sidePaneFullscreen: fullscreen }),
  toggleSidePaneFullscreen: () => set((s) => ({ sidePaneFullscreen: !s.sidePaneFullscreen })),
  toggleBottomPanel: () => {
    const next = !get().showBottomPanel;
    set({ showBottomPanel: next });
    if (next && get().bottomTerminals.length === 0) {
      void get().spawnBottomTerminal();
    }
  },
  setQuickSearchOpen: (open) => set({ quickSearchOpen: open }),
  openImagePreview: (img) => set({ previewImage: img }),
  closeImagePreview: () => set({ previewImage: null }),

  setComposerText: (text) => {
    const st = get();
    const wire = composerDisplayToWireText(text, st.composerSessionRefs, st.sessions);
    persistComposerDraft(st.activeSessionId, wire);
    set({ composerText: text });
  },
  registerComposerSessionRef: (label, sessionId) =>
    set((s) => ({
      composerSessionRefs: { ...s.composerSessionRefs, [label]: sessionId },
    })),
  startEditingMessage: (sessionId, seq, text) => {
    const converted = wireTextToComposerDisplay(text, get().sessions);
    persistComposerDraft(sessionId, text);
    set((s) => ({
      composerText: converted.text,
      composerSessionRefs: { ...s.composerSessionRefs, ...converted.refMap },
      editingMessage: { sessionId, seq, originalText: text },
    }));
  },
  cancelEditingMessage: () => {
    const cur = get();
    if (!cur.editingMessage) return;
    persistComposerDraft(cur.activeSessionId, '');
    set({ composerText: '', composerSessionRefs: {}, editingMessage: null });
  },
  addComposerAttachment: (att) =>
    set((s) => {
      const key = composerDraftKey(s.activeSessionId);
      const next = s.composerAttachments.length >= 4 ? s.composerAttachments : [...s.composerAttachments, att];
      return {
        composerAttachments: next,
        composerAttachmentsBySession: { ...s.composerAttachmentsBySession, [key]: next },
      };
    }),
  removeComposerAttachment: (id) =>
    set((s) => {
      const key = composerDraftKey(s.activeSessionId);
      const next = s.composerAttachments.filter((a) => a.id !== id);
      const nextMap = { ...s.composerAttachmentsBySession };
      if (next.length > 0) {
        nextMap[key] = next;
      } else {
        delete nextMap[key];
      }
      return {
        composerAttachments: next,
        composerAttachmentsBySession: nextMap,
      };
    }),
  clearComposerAttachments: () =>
    set((s) => {
      const key = composerDraftKey(s.activeSessionId);
      const nextMap = { ...s.composerAttachmentsBySession };
      delete nextMap[key];
      return {
        composerAttachments: [],
        composerAttachmentsBySession: nextMap,
      };
    }),
  addComposerFileAttachment: (att, sessionId) =>
    set((s) => {
      const targetSid = sessionId !== undefined ? sessionId : s.activeSessionId;
      const key = composerDraftKey(targetSid);
      const currentKey = composerDraftKey(s.activeSessionId);
      const existing = s.composerFileAttachmentsBySession[key] || [];
      const next = [...existing, att];
      return {
        composerFileAttachments: key === currentKey ? next : s.composerFileAttachments,
        composerFileAttachmentsBySession: { ...s.composerFileAttachmentsBySession, [key]: next },
      };
    }),
  updateComposerFileAttachment: (id, patch) =>
    set((s) => {
      const currentKey = composerDraftKey(s.activeSessionId);
      let found = false;
      const nextMap: Record<string, ComposerFileAttachment[]> = { ...s.composerFileAttachmentsBySession };
      for (const [key, list] of Object.entries(nextMap)) {
        if (list.some((item) => item.id === id)) {
          found = true;
          nextMap[key] = list.map((item) => (item.id === id ? { ...item, ...patch } : item));
        }
      }
      if (!found) {
        return {};
      }
      return {
        composerFileAttachments: nextMap[currentKey] || [],
        composerFileAttachmentsBySession: nextMap,
      };
    }),
  removeComposerFileAttachment: (id) =>
    set((s) => {
      const currentKey = composerDraftKey(s.activeSessionId);
      const nextMap: Record<string, ComposerFileAttachment[]> = { ...s.composerFileAttachmentsBySession };
      let changed = false;
      for (const [key, list] of Object.entries(nextMap)) {
        const filtered = list.filter((item) => item.id !== id);
        if (filtered.length !== list.length) {
          changed = true;
          if (filtered.length > 0) {
            nextMap[key] = filtered;
          } else {
            delete nextMap[key];
          }
        }
      }
      if (!changed) return {};
      return {
        composerFileAttachments: nextMap[currentKey] || [],
        composerFileAttachmentsBySession: nextMap,
      };
    }),
  clearComposerFileAttachments: () =>
    set((s) => {
      const key = composerDraftKey(s.activeSessionId);
      const nextMap = { ...s.composerFileAttachmentsBySession };
      delete nextMap[key];
      return {
        composerFileAttachments: [],
        composerFileAttachmentsBySession: nextMap,
      };
    }),
  appendComposerRef: (refText) =>
    set((s) => {
      const next = s.composerText ? `${s.composerText} ${refText} ` : `${refText} `;
      persistComposerDraft(s.activeSessionId, next);
      return { composerText: next };
    }),
  setSelectedRunner: (id, workspacePath) => {
    const cur = get();
    const activeSess = cur.activeSessionId
      ? cur.sessions.find((sess) => sess.id === cur.activeSessionId)
      : undefined;
    const effectiveSessionProvider = activeSess?.provider_id || cur.selectedProviderId;
    if (cur.activeSessionId && isACP(effectiveSessionProvider) && id && id !== (activeSess?.runner_id || cur.selectedRunnerId)) {
      return;
    }
    const r = cur.runners.find((it) => it.id === id);
    const rawResolved = workspacePath ?? r?.workspace_default ?? '';
    const canonicalPath = resolveCanonicalProjectPath(rawResolved, id, {
      worktrees: cur.worktrees,
      sessions: cur.sessions,
    });
    const resolvedPath = !cur.activeSessionId
      ? canonicalPath || r?.workspace_default || ''
      : rawResolved;
    const isProviderAllowedForRunner = (providerId: string): boolean => {
      if (!id) return true;
      if (isACP(providerId)) {
        return acpCatalog(cur.acpAgents, id).providers.some((p) => p.id === providerId);
      }
      const p = cur.providers.find((it) => it.id === providerId);
      if (!p || !p.allowed_runner_ids || p.allowed_runner_ids.length === 0) return true;
      return p.allowed_runner_ids.includes(id);
    };
    let nextProviderId = cur.selectedProviderId;
    let nextModelId = cur.selectedModelId;
    let nextEffort = cur.thinkingEffort;
    let nextAcpMode = cur.acpMode;
    if (!cur.activeSessionId) {
      const resolved = resolveScopedDraftModel({
        runnerId: id,
        workspacePath: resolvedPath,
        draftModelsByScope: cur.draftModelsByScope,
        fallbackProviderId: cur.draftProviderId || cur.selectedProviderId,
        fallbackModelId: cur.draftModelId || cur.selectedModelId,
        providers: cur.providers,
        models: cur.models,
        acpAgents: cur.acpAgents,
        hiddenModelKeys: cur.hiddenModelKeys,
      });
      nextProviderId = resolved.providerId;
      nextModelId = resolved.modelId;
      const nextCatalog = isACP(nextProviderId) ? acpCatalog(cur.acpAgents, id).models : cur.models;
      const nextMeta = nextCatalog.find((m) => m.provider_id === nextProviderId && m.id === nextModelId);
      nextEffort = resolveModelEffort(
        cur.modelEfforts,
        nextProviderId,
        nextModelId,
        nextMeta,
        cur.draftThinkingEffort,
      );
      if (nextProviderId !== cur.selectedProviderId && (isACP(nextProviderId) || isACP(cur.selectedProviderId))) {
        nextAcpMode = '';
      }
    } else if (id && nextProviderId && !isProviderAllowedForRunner(nextProviderId)) {
      const candidateModels = cur.models.filter(
        (m) => isProviderAllowedForRunner(m.provider_id) && !cur.hiddenModelKeys[`${m.provider_id}::${m.id}`],
      );
      const fallback =
        candidateModels[0] ||
        cur.models.find((m) => isProviderAllowedForRunner(m.provider_id)) ||
        acpCatalog(cur.acpAgents, id).models[0];
      if (fallback) {
        nextProviderId = fallback.provider_id;
        nextModelId = fallback.id;
      } else if (isACP(nextProviderId)) {
        nextProviderId = '';
        nextModelId = '';
      }
    }
    set((s) => {
      let nextRecent = s.recentWorkspaces;
      const recentPath = resolveCanonicalProjectPath(resolvedPath, id, {
        worktrees: s.worktrees,
        sessions: s.sessions,
      });
      if (id && recentPath) {
        const filtered = s.recentWorkspaces.filter((item) => !(item.runnerId === id && item.path === recentPath));
        nextRecent = [{ runnerId: id, path: recentPath }, ...filtered].slice(0, 12);
        safeStorageSet('nex.recentWorkspaces', JSON.stringify(nextRecent));
      }
      return {
        selectedRunnerId: id,
        selectedWorkspacePath: resolvedPath,
        recentWorkspaces: nextRecent,
        selectedProviderId: nextProviderId,
        selectedModelId: nextModelId,
        thinkingEffort: nextEffort,
        acpMode: nextAcpMode,
      };
    });
    void get().refreshGitSummary(false);
  },
  setSelectedProvider: (providerId) => {
    const cur = get();
    const activeSess = cur.activeSessionId
      ? cur.sessions.find((sess) => sess.id === cur.activeSessionId)
      : undefined;
    const lockedProvider = activeSess?.provider_id || cur.selectedProviderId;
    if (cur.activeSessionId && changesRuntime(lockedProvider, providerId)) return;
    const catalog = isACP(providerId) ? acpCatalog(cur.acpAgents, cur.selectedRunnerId).models : cur.models;
    const providerModels = catalog.filter(
      (m) => m.provider_id === providerId && !cur.hiddenModelKeys[`${m.provider_id}::${m.id}`],
    );
    const keepCurrent =
      cur.selectedProviderId === providerId && providerModels.some((m) => m.id === cur.selectedModelId);
    const fallbackAll = catalog.filter((m) => m.provider_id === providerId);
    const nextModelId = keepCurrent
      ? cur.selectedModelId
      : providerModels[0]?.id || fallbackAll[0]?.id || '';
    const nextModelMeta = catalog.find((m) => m.provider_id === providerId && m.id === nextModelId);
    const nextEffort = resolveModelEffort(
      cur.modelEfforts,
      providerId,
      nextModelId,
      nextModelMeta,
      cur.thinkingEffort,
    );
    if (!cur.activeSessionId) {
      const nextAcpMode = isACP(providerId) && providerId !== cur.selectedProviderId ? '' : cur.acpMode;
      if (nextAcpMode !== cur.acpMode) safeStorageRemove(DRAFT_ACP_MODE_STORAGE_KEY);
      persistDraftModel(providerId, nextModelId);
      const canonicalWs =
        resolveCanonicalProjectPath(cur.selectedWorkspacePath, cur.selectedRunnerId, {
          worktrees: cur.worktrees,
          sessions: cur.sessions,
        }) || cur.selectedWorkspacePath;
      const nextScoped = recordScopedDraftModel(
        cur.draftModelsByScope,
        cur.selectedRunnerId,
        canonicalWs,
        providerId,
        nextModelId,
      );
      const nextRecent = nextModelId
        ? recordRecentModel(cur.recentModels, providerId, nextModelId)
        : cur.recentModels;
      if (nextRecent !== cur.recentModels) persistRecentModels(nextRecent);
      let nextPrefs = cur.preferences;
      if (nextScoped !== cur.draftModelsByScope || nextRecent !== cur.recentModels) {
        if (nextScoped !== cur.draftModelsByScope) persistDraftModelsByScope(nextScoped);
        nextPrefs = {
          ...cur.preferences,
          ...(nextScoped !== cur.draftModelsByScope ? { draft_models_by_scope: nextScoped } : {}),
          ...(nextRecent !== cur.recentModels ? { recent_models: nextRecent } : {}),
        };
        void apiFetch('/api/v1/preferences', {
          method: 'PUT',
          body: JSON.stringify(nextPrefs),
        }).catch(() => {});
      }
      set({
        selectedProviderId: providerId,
        selectedModelId: nextModelId,
        draftProviderId: providerId,
        draftModelId: nextModelId,
        draftModelsByScope: nextScoped,
        recentModels: nextRecent,
        preferences: nextPrefs,
        thinkingEffort: nextEffort,
        draftThinkingEffort: nextEffort,
        acpMode: nextAcpMode,
      });
      return;
    }
    const sid = cur.activeSessionId;
    const hasSession = cur.sessions.some((sess) => sess.id === sid);
    const effortChanged = nextEffort !== cur.thinkingEffort;
    const encodedEffort = encodeStoredEffort(nextEffort);
    const nextRecent = nextModelId
      ? recordRecentModel(cur.recentModels, providerId, nextModelId)
      : cur.recentModels;
    let nextPrefs = cur.preferences;
    if (nextRecent !== cur.recentModels) {
      persistRecentModels(nextRecent);
      nextPrefs = { ...cur.preferences, recent_models: nextRecent };
      void apiFetch('/api/v1/preferences', {
        method: 'PUT',
        body: JSON.stringify(nextPrefs),
      }).catch(() => {});
    }
    set((s) => {
      const nextEfforts = effortChanged ? { ...s.sessionEfforts, [sid]: nextEffort } : s.sessionEfforts;
      if (effortChanged) persistSessionEfforts(nextEfforts);
      return {
        selectedProviderId: providerId,
        selectedModelId: nextModelId,
        recentModels: nextRecent,
        preferences: nextPrefs,
        thinkingEffort: nextEffort,
        sessionEfforts: nextEfforts,
        sessionModels: {
          ...s.sessionModels,
          [sid]: { providerId, modelId: nextModelId },
        },
        sessions: hasSession
          ? s.sessions.map((sess) =>
              sess.id === sid
                ? {
                    ...sess,
                    provider_id: providerId,
                    model_id: nextModelId,
                    ...(effortChanged ? { thinking_effort: encodedEffort } : {}),
                  }
                : sess,
            )
          : s.sessions,
      };
    });
    if (hasSession) {
      void apiFetch(`/api/v1/sessions/${encodeURIComponent(sid)}`, {
        method: 'PATCH',
        body: JSON.stringify({
          provider_id: providerId,
          model_id: nextModelId,
          ...(effortChanged ? { thinking_effort: encodedEffort } : {}),
        }),
      }).catch(() => {});
    }
  },
  setSelectedModel: (providerId, modelId) => {
    const cur = get();
    const activeSess = cur.activeSessionId
      ? cur.sessions.find((sess) => sess.id === cur.activeSessionId)
      : undefined;
    const lockedProvider = activeSess?.provider_id || cur.selectedProviderId;
    if (cur.activeSessionId && changesRuntime(lockedProvider, providerId)) return;
    const catalog = isACP(providerId) ? acpCatalog(cur.acpAgents, cur.selectedRunnerId).models : cur.models;
    const nextModelMeta = catalog.find((m) => m.provider_id === providerId && m.id === modelId);
    const nextEffort = resolveModelEffort(
      cur.modelEfforts,
      providerId,
      modelId,
      nextModelMeta,
      cur.thinkingEffort,
    );
    const nextRecent = recordRecentModel(cur.recentModels, providerId, modelId);
    if (nextRecent !== cur.recentModels) persistRecentModels(nextRecent);
    if (!cur.activeSessionId) {
      const nextAcpMode = isACP(providerId) && providerId !== cur.selectedProviderId ? '' : cur.acpMode;
      if (nextAcpMode !== cur.acpMode) safeStorageRemove(DRAFT_ACP_MODE_STORAGE_KEY);
      persistDraftModel(providerId, modelId);
      const canonicalWs =
        resolveCanonicalProjectPath(cur.selectedWorkspacePath, cur.selectedRunnerId, {
          worktrees: cur.worktrees,
          sessions: cur.sessions,
        }) || cur.selectedWorkspacePath;
      const nextScoped = recordScopedDraftModel(
        cur.draftModelsByScope,
        cur.selectedRunnerId,
        canonicalWs,
        providerId,
        modelId,
      );
      let nextPrefs = cur.preferences;
      if (nextScoped !== cur.draftModelsByScope || nextRecent !== cur.recentModels) {
        if (nextScoped !== cur.draftModelsByScope) persistDraftModelsByScope(nextScoped);
        nextPrefs = {
          ...cur.preferences,
          ...(nextScoped !== cur.draftModelsByScope ? { draft_models_by_scope: nextScoped } : {}),
          ...(nextRecent !== cur.recentModels ? { recent_models: nextRecent } : {}),
        };
        void apiFetch('/api/v1/preferences', {
          method: 'PUT',
          body: JSON.stringify(nextPrefs),
        }).catch(() => {});
      }
      set({
        selectedProviderId: providerId,
        selectedModelId: modelId,
        draftProviderId: providerId,
        draftModelId: modelId,
        draftModelsByScope: nextScoped,
        recentModels: nextRecent,
        preferences: nextPrefs,
        thinkingEffort: nextEffort,
        draftThinkingEffort: nextEffort,
        acpMode: nextAcpMode,
      });
      return;
    }
    const sid = cur.activeSessionId;
    const hasSession = cur.sessions.some((sess) => sess.id === sid);
    const effortChanged = nextEffort !== cur.thinkingEffort;
    const encodedEffort = encodeStoredEffort(nextEffort);
    let nextPrefs = cur.preferences;
    if (nextRecent !== cur.recentModels) {
      nextPrefs = { ...cur.preferences, recent_models: nextRecent };
      void apiFetch('/api/v1/preferences', {
        method: 'PUT',
        body: JSON.stringify(nextPrefs),
      }).catch(() => {});
    }
    set((s) => {
      const nextEfforts = effortChanged ? { ...s.sessionEfforts, [sid]: nextEffort } : s.sessionEfforts;
      if (effortChanged) persistSessionEfforts(nextEfforts);
      return {
        selectedProviderId: providerId,
        selectedModelId: modelId,
        recentModels: nextRecent,
        preferences: nextPrefs,
        thinkingEffort: nextEffort,
        sessionEfforts: nextEfforts,
        sessionModels: {
          ...s.sessionModels,
          [sid]: { providerId, modelId },
        },
        sessions: hasSession
          ? s.sessions.map((sess) =>
              sess.id === sid
                ? {
                    ...sess,
                    provider_id: providerId,
                    model_id: modelId,
                    ...(effortChanged ? { thinking_effort: encodedEffort } : {}),
                  }
                : sess,
            )
          : s.sessions,
      };
    });
    if (hasSession) {
      void apiFetch(`/api/v1/sessions/${encodeURIComponent(sid)}`, {
        method: 'PATCH',
        body: JSON.stringify({
          provider_id: providerId,
          model_id: modelId,
          ...(effortChanged ? { thinking_effort: encodedEffort } : {}),
        }),
      }).catch(() => {});
    }
  },
  toggleModelVisibility: (providerId, modelId) =>
    set((s) => {
      const key = `${providerId}::${modelId}`;
      const next = { ...s.hiddenModelKeys, [key]: !s.hiddenModelKeys[key] };
      safeStorageSet('nex.hiddenModels', JSON.stringify(next));
      return { hiddenModelKeys: next };
    }),
  reorderProviders: (orderedIds) => {
    const nextPrefs = { ...get().preferences, provider_order: orderedIds };
    safeStorageSet('nex.providerOrder', JSON.stringify(orderedIds));
    set({ providerOrder: orderedIds, preferences: nextPrefs });
    void apiFetch('/api/v1/preferences', { method: 'PUT', body: JSON.stringify(nextPrefs) }).catch(() => {});
  },
  reorderProviderModels: (providerId, orderedIds) => {
    const next = { ...get().modelOrder, [providerId]: orderedIds };
    const nextPrefs = { ...get().preferences, model_order: next };
    safeStorageSet('nex.modelOrder', JSON.stringify(next));
    set({ modelOrder: next, preferences: nextPrefs });
    void apiFetch('/api/v1/preferences', { method: 'PUT', body: JSON.stringify(nextPrefs) }).catch(() => {});
  },
  setThinkingEffort: (effort) => {
    const cur = get();
    const encoded = encodeStoredEffort(effort);
    const mKey = modelEffortKey(cur.selectedProviderId, cur.selectedModelId);
    let nextModelEfforts = cur.modelEfforts;
    let nextPrefs = cur.preferences;
    if (mKey) {
      nextModelEfforts = { ...cur.modelEfforts, [mKey]: effort };
      persistModelEfforts(nextModelEfforts);
      nextPrefs = {
        ...cur.preferences,
        model_efforts: encodeModelEffortsMap(nextModelEfforts),
      };
      void apiFetch('/api/v1/preferences', {
        method: 'PUT',
        body: JSON.stringify(nextPrefs),
      }).catch(() => {});
    }
    if (!cur.activeSessionId) {
      safeStorageSet(DRAFT_EFFORT_STORAGE_KEY, encoded);
      set({
        thinkingEffort: effort,
        draftThinkingEffort: effort,
        modelEfforts: nextModelEfforts,
        preferences: nextPrefs,
      });
      return;
    }
    const sid = cur.activeSessionId;
    const hasSession = cur.sessions.some((sess) => sess.id === sid);
    set((s) => {
      const nextEfforts = { ...s.sessionEfforts, [sid]: effort };
      persistSessionEfforts(nextEfforts);
      return {
        thinkingEffort: effort,
        sessionEfforts: nextEfforts,
        modelEfforts: nextModelEfforts,
        preferences: nextPrefs,
        sessions: hasSession
          ? s.sessions.map((sess) => (sess.id === sid ? { ...sess, thinking_effort: encoded } : sess))
          : s.sessions,
      };
    });
    if (hasSession) {
      void apiFetch(`/api/v1/sessions/${encodeURIComponent(sid)}`, {
        method: 'PATCH',
        body: JSON.stringify({ thinking_effort: encoded }),
      }).catch(() => {});
    }
  },
  setPermissionMode: (mode) => {
    const cur = get();
    if (!cur.activeSessionId) {
      safeStorageSet('nex.permissionMode', mode);
      let nextPrePlan = cur.prePlanPermissionModes;
      if (mode === 'plan') {
        nextPrePlan = recordPrePlanMode(nextPrePlan, PRE_PLAN_DRAFT_KEY, cur.permissionMode);
      } else {
        nextPrePlan = clearPrePlanMode(nextPrePlan, PRE_PLAN_DRAFT_KEY);
      }
      if (nextPrePlan !== cur.prePlanPermissionModes) persistPrePlanModes(nextPrePlan);
      set({ permissionMode: mode, defaultPermissionMode: mode, prePlanPermissionModes: nextPrePlan });
      return;
    }
    const sid = cur.activeSessionId;
    const hasSession = cur.sessions.some((sess) => sess.id === sid);
    let nextPrePlan = cur.prePlanPermissionModes;
    if (mode === 'plan') {
      const prevMode =
        normalizePermissionMode(cur.sessions.find((sess) => sess.id === sid)?.permission_mode) || cur.permissionMode;
      nextPrePlan = recordPrePlanMode(nextPrePlan, sid, prevMode);
    } else {
      nextPrePlan = clearPrePlanMode(nextPrePlan, sid);
    }
    if (nextPrePlan !== cur.prePlanPermissionModes) persistPrePlanModes(nextPrePlan);
    set((s) => ({
      permissionMode: mode,
      prePlanPermissionModes: nextPrePlan,
      sessions: hasSession
        ? s.sessions.map((sess) => (sess.id === sid ? { ...sess, permission_mode: mode } : sess))
        : s.sessions,
    }));
    if (hasSession) {
      void apiFetch(`/api/v1/sessions/${encodeURIComponent(sid)}`, {
        method: 'PATCH',
        body: JSON.stringify({ permission_mode: mode }),
      }).catch(() => {});
    }
  },
  setDefaultPermissionMode: (mode) => {
    // The default for new sessions is a client-side preference and must persist even
    // while a conversation is open (Settings used to silently patch the active session
    // instead, so the chosen default never survived "New task").
    safeStorageSet('nex.permissionMode', mode);
    set((s) => ({
      defaultPermissionMode: mode,
      ...(s.activeSessionId ? {} : { permissionMode: mode }),
    }));
  },
  setAcpMode: (mode) => {
    const cur = get();
    const clean = (mode || '').trim();
    if (!cur.activeSessionId) {
      if (clean) safeStorageSet(DRAFT_ACP_MODE_STORAGE_KEY, clean);
      else safeStorageRemove(DRAFT_ACP_MODE_STORAGE_KEY);
      set({ acpMode: clean });
      return;
    }
    const sid = cur.activeSessionId;
    const hasSession = cur.sessions.some((sess) => sess.id === sid);
    set((s) => ({
      acpMode: clean,
      sessions: hasSession
        ? s.sessions.map((sess) => (sess.id === sid ? { ...sess, acp_mode: clean } : sess))
        : s.sessions,
    }));
    if (hasSession) {
      void apiFetch(`/api/v1/sessions/${encodeURIComponent(sid)}`, {
        method: 'PATCH',
        body: JSON.stringify({ acp_mode: clean }),
      }).catch(() => {});
    }
  },
  patchACPUsage: (runnerId, agentId, usage) => {
    const key = acpUsageKey(runnerId, agentId);
    set((s) => ({
      acpAgents: s.acpAgents.map((c) =>
        c.runner_id === runnerId && c.agent_id === agentId ? { ...c, usage } : c,
      ),
      acpUsageErrors: {
        ...s.acpUsageErrors,
        [key]: usage.error || '',
      },
    }));
  },
  refreshACPUsage: async (runnerId, agentId, opts) => {
    const rid = (runnerId || '').trim();
    const aid = (agentId || '').trim();
    if (!rid || !aid) return null;
    const key = acpUsageKey(rid, aid);
    const existing = acpUsageInFlight.get(key);
    if (existing) return existing;

    const task = (async (): Promise<ACPUsageResult | null> => {
      set((s) => ({
        acpUsageLoading: { ...s.acpUsageLoading, [key]: true },
      }));
      try {
        const cfg = get().acpAgents.find((c) => c.runner_id === rid && c.agent_id === aid);
        const raw = await apiFetch<unknown>('/api/v1/acp/usage', {
          method: 'POST',
          body: JSON.stringify({
            runner_id: rid,
            agent_id: aid,
            command: opts?.command ?? cfg?.usage_command ?? '',
          }),
        });
        const usage = normalizeACPUsageResult(raw);
        set((s) => {
          const nextAgents = s.acpAgents.map((c) => {
            if (c.runner_id !== rid || c.agent_id !== aid) return c;
            // Keep the last successful cached usage on transient refresh failure.
            if (!usage.ok && usage.supported && c.usage && c.usage.ok) {
              return c;
            }
            return { ...c, usage };
          });
          return {
            acpAgents: nextAgents,
            acpUsageErrors: {
              ...s.acpUsageErrors,
              [key]: usage.error || '',
            },
          };
        });
        return usage;
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        set((s) => ({
          acpUsageErrors: { ...s.acpUsageErrors, [key]: msg },
        }));
        return null;
      } finally {
        acpUsageInFlight.delete(key);
        set((s) => ({
          acpUsageLoading: { ...s.acpUsageLoading, [key]: false },
        }));
      }
    })();

    acpUsageInFlight.set(key, task);
    return task;
  },

  updateSkin: async (id) => {
    const prev = get().preferences;
    const next = { ...prev, interface_theme: id };
    set({ preferences: next });
    try {
      await apiFetch('/api/v1/preferences', { method: 'PUT', body: JSON.stringify(next) });
    } catch (error) {
      if (get().preferences === next) set({ preferences: prev });
      window.alert(formatMsg(get().locale, 'settings.appearanceSettingsSaveFailed', { error: String(error) }));
    }
  },

  updateThemeQuick: async (theme) => {
    const nextPrefs = { ...get().preferences, theme };
    applyDocumentTheme(theme);
    set({ preferences: nextPrefs });
    await apiFetch('/api/v1/preferences', { method: 'PUT', body: JSON.stringify(nextPrefs) }).catch(() => {});
  },

  updateAccentQuick: async (accent) => {
    const nextPrefs = { ...get().preferences, accent_color: accent };
    applyDocumentAccent(accent);
    set({ preferences: nextPrefs });
    await apiFetch('/api/v1/preferences', { method: 'PUT', body: JSON.stringify(nextPrefs) }).catch(() => {});
  },

  setUpdateDownload: (progress) => set({ updateDownload: progress }),

  dismissUpdateBanner: () => set({ updateBannerDismissed: true }),

  dismissMagpieBanner: () => set({ magpieBannerDismissed: true }),

  detectLocalMagpie: async (opts) => {
    const st = get();
    if (st.providers.length > 0 && !opts?.force) {
      if (st.magpieDetect !== null) set({ magpieDetect: null });
      return;
    }
    if (!opts?.force && st.magpieDetect?.checked) return;
    if (magpieDetectInFlight && !opts?.force) return magpieDetectInFlight;
    const task = (async () => {
      try {
        const res = await apiFetch<{
          available?: boolean;
          base_url?: string;
          name?: string;
          driver?: ProviderRecord['driver'];
          models?: string[];
          model_count?: number;
        }>('/api/v1/providers/magpie/detect');
        const models = Array.isArray(res?.models)
          ? res.models.filter((id): id is string => typeof id === 'string' && id.trim().length > 0)
          : [];
        const available = Boolean(res && typeof res === 'object' && res.available && models.length > 0);
        set({
          magpieDetect: {
            checked: true,
            available,
            base_url: res?.base_url || 'http://127.0.0.1:3425/v1',
            name: res?.name || 'Magpie',
            driver: res?.driver || 'openai_responses',
            models: available ? models : [],
            model_count: available ? (res?.model_count ?? models.length) : 0,
          },
        });
      } catch {
        set({
          magpieDetect: {
            checked: true,
            available: false,
            base_url: 'http://127.0.0.1:3425/v1',
            name: 'Magpie',
            driver: 'openai_responses',
            models: [],
            model_count: 0,
          },
        });
      } finally {
        magpieDetectInFlight = null;
      }
    })();
    magpieDetectInFlight = task;
    return task;
  },

  setupLocalMagpie: async () => {
    if (get().magpieSettingUp) {
      return { ok: false, addedCount: 0, matchedCount: 0 };
    }
    set({ magpieSettingUp: true });
    try {
      const res = await apiFetch<{
        provider?: ProviderRecord;
        models?: ModelMeta[];
        added_count?: number;
        matched_count?: number;
      }>('/api/v1/providers/magpie/setup', {
        method: 'POST',
        body: JSON.stringify({}),
      });
      set({ magpieDetect: null, magpieBannerDismissed: false });
      await get().refreshInitialData();
      if (res?.provider?.id) {
        get().setSelectedProvider(res.provider.id);
      }
      return {
        ok: true,
        addedCount: res?.added_count ?? res?.models?.length ?? 0,
        matchedCount: res?.matched_count ?? 0,
        provider: res?.provider,
      };
    } catch (err) {
      return {
        ok: false,
        addedCount: 0,
        matchedCount: 0,
        error: err instanceof Error ? err.message : String(err),
      };
    } finally {
      set({ magpieSettingUp: false });
    }
  },

  setServerRestarting: (restarting) => set({ serverRestarting: restarting }),

  setAutoCheckUpdates: async (enabled) => {
    const nextPrefs = { ...get().preferences, auto_check_updates: enabled };
    set({ preferences: nextPrefs });
    await apiFetch('/api/v1/preferences', { method: 'PUT', body: JSON.stringify(nextPrefs) }).catch(() => {});
  },

  setAutoDownloadUpdates: async (enabled) => {
    const nextPrefs = { ...get().preferences, auto_download_updates: enabled };
    set({ preferences: nextPrefs });
    await apiFetch('/api/v1/preferences', { method: 'PUT', body: JSON.stringify(nextPrefs) }).catch(() => {});
    const st = get();
    if (
      enabled &&
      hostBridge.kind !== 'browser' &&
      st.appUpdate?.client_has_update &&
      st.appUpdate?.client_download_url &&
      st.updateDownload?.status !== 'downloading' &&
      st.updateDownload?.status !== 'ready'
    ) {
      void st.downloadAppUpdate();
    }
  },

  skipAppUpdateVersion: async (version) => {
    const trimmed = version.trim();
    if (!trimmed) return;
    const nextPrefs = { ...get().preferences, skipped_update_version: trimmed };
    set({ preferences: nextPrefs, updateBannerDismissed: true });
    await apiFetch('/api/v1/preferences', { method: 'PUT', body: JSON.stringify(nextPrefs) }).catch(() => {});
  },

  checkForAppUpdates: async (force = false) => {
    set({
      checkingAppUpdate: true,
      appUpdateError: '',
      ...(force ? { updateBannerDismissed: false } : {}),
    });
    try {
      let clientVer = (get().hostInfo?.version || '').trim();
      let clientPlat = (get().hostInfo?.platform || '').trim();
      if (hostBridge.kind !== 'browser' && (!clientVer || !clientPlat)) {
        const info = await hostBridge.getHostInfo().catch(() => null);
        if (info) {
          clientVer = (info.version || '').trim();
          clientPlat = (info.platform || hostBridge.platform || '').trim();
          set({ hostInfo: info });
        }
      }
      const params = new URLSearchParams();
      if (force) params.set('force', '1');
      if (clientVer) params.set('client_version', clientVer);
      if (clientPlat) params.set('client_platform', clientPlat);
      const qs = params.toString();
      const res = await apiFetch<AppUpdateCheckResult>(`/api/v1/updates/check${qs ? `?${qs}` : ''}`);
      if (res && typeof res === 'object') {
        const nextPrefs = get().preferences;
        // Manual check overrides previously skipped version.
        if (force && nextPrefs.skipped_update_version && nextPrefs.skipped_update_version === res.latest_version) {
          const cleared = { ...nextPrefs, skipped_update_version: '' };
          set({ preferences: cleared });
          void apiFetch('/api/v1/preferences', { method: 'PUT', body: JSON.stringify(cleared) }).catch(() => {});
        }
        set({
          appUpdate: res,
          appUpdateError: res.error || '',
        });
        const prefsNow = get().preferences;
        if (
          !res.error &&
          res.client_has_update &&
          res.client_download_url &&
          hostBridge.kind !== 'browser' &&
          prefsNow.auto_download_updates &&
          prefsNow.skipped_update_version !== res.latest_version &&
          get().updateDownload?.status !== 'downloading' &&
          get().updateDownload?.status !== 'ready'
        ) {
          void get().downloadAppUpdate();
        }
        return res;
      }
      return null;
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      set({ appUpdateError: msg });
      return null;
    } finally {
      set({ checkingAppUpdate: false });
    }
  },

  downloadAppUpdate: async () => {
    const up = get().appUpdate;
    if (!up?.client_download_url) {
      if (up?.release_url) {
        await hostBridge.openExternal(up.release_url);
      }
      return;
    }
    const assetName = up.client_asset_name || 'nex-update';
    const version = up.latest_version || 'latest';
    set({
      updateDownload: {
        version,
        asset_name: assetName,
        downloaded_bytes: 0,
        total_bytes: 0,
        percent: 0,
        status: 'downloading',
      },
    });
    try {
      const progress = await hostBridge.downloadUpdate(up.client_download_url, assetName, version);
      set({ updateDownload: progress });
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      set({
        updateDownload: {
          version,
          asset_name: assetName,
          downloaded_bytes: 0,
          total_bytes: 0,
          percent: 0,
          status: 'error',
          error: msg,
        },
      });
    }
  },

  installAppUpdate: async () => {
    const st = get();
    if (st.updateDownload?.status === 'ready' && st.updateDownload.local_path && hostBridge.kind !== 'browser') {
      try {
        await hostBridge.installUpdate(st.updateDownload.local_path);
        return;
      } catch (err) {
        set({
          appUpdateError: err instanceof Error ? err.message : String(err),
        });
      }
    }
    const targetUrl = st.appUpdate?.client_download_url || st.appUpdate?.release_url;
    if (targetUrl) {
      await hostBridge.openExternal(targetUrl);
    }
  },

  pushNotificationToast: (toast) => {
    const id = `toast_${crypto.randomUUID().slice(0, 8)}`;
    const nextToast: InAppNotificationToast = {
      ...toast,
      id,
      createdAt: Date.now(),
    };
    set((s) => ({
      notificationToasts: [...s.notificationToasts, nextToast].slice(-3),
    }));
    setTimeout(() => {
      get().dismissNotificationToast(id);
    }, 7000);
  },

  dismissNotificationToast: (id) =>
    set((s) => ({
      notificationToasts: s.notificationToasts.filter((t) => t.id !== id),
    })),

  dispatchClientNotification: async (payload) => {
    const st = get();
    const prefs = st.preferences;
    if (prefs.notify_enabled === false) return;
    if (payload.kind === 'task_completed' && prefs.notify_on_complete === false) return;
    if (payload.kind !== 'task_completed' && prefs.notify_on_input === false) return;

    const focused = hostBridge.isWindowFocused();
    const viewingSameSession =
      st.mainView === 'workspace' &&
      Boolean(payload.session_id) &&
      st.activeSessionId === payload.session_id;
    if (prefs.notify_only_background !== false && focused && viewingSameSession) {
      return;
    }

    const now = Date.now();
    for (const [k, ts] of recentNotifyKeys.entries()) {
      if (now - ts > NOTIFY_DEDUP_WINDOW_MS) {
        recentNotifyKeys.delete(k);
      }
    }
    const dedupKey = `${payload.kind}:${payload.session_id}:${payload.request_id || ''}`;
    const prevTs = recentNotifyKeys.get(dedupKey);
    if (prevTs && now - prevTs < NOTIFY_DEDUP_WINDOW_MS) {
      return;
    }
    recentNotifyKeys.set(dedupKey, now);

    const { title, body } = formatClientNotificationCopy(st.locale, payload, st.sessions);
    hostBridge.haptic(payload.kind === 'task_completed' ? 'success' : 'warning');

    const result = await hostBridge.notify({
      title,
      body,
      sessionId: payload.session_id,
      tag: `nex:${payload.session_id}:${payload.kind}`,
      onClick: () => {
        set({ mainView: 'workspace', serverConnectRequired: false });
        if (payload.session_id) {
          void get().selectSession(payload.session_id);
        }
      },
    });

    if (focused && (!viewingSameSession || !result.delivered)) {
      get().pushNotificationToast({
        kind: payload.kind,
        sessionId: payload.session_id,
        title,
        body,
      });
    }
  },

  openServerConnect: () => set({ serverConnectRequired: true }),
  cancelServerConnect: () => {
    if (get().activeServerUrl) {
      set({ serverConnectRequired: false });
    }
  },

  connectToServer: async (rawUrl) => {
    try {
      const info = await hostBridge.setServerUrl(rawUrl);
      const nextUrl = info.server_url || rawUrl.trim().replace(/\/+$/, '');
      setRuntimeServerUrl(nextUrl);
      const tok = (await hostBridge.getAuthToken(nextUrl)) || '';
      setRuntimeAuthToken(tok);
      if (tok) safeStorageSet('nex.auth.token', tok);
      else safeStorageRemove('nex.auth.token');
      wsClient.disconnect();
      persistActiveSessionId('');
      set({
        hostInfo: info,
        activeServerUrl: nextUrl,
        serverConnectRequired: false,
        authChecked: false,
        authenticated: true,
        activeSessionId: '',
        sessions: [],
        runners: [],
        streams: {},
        selectedRunnerId: '',
        selectedWorkspacePath: '',
      });
      await get().bootstrap();
      return { ok: true };
    } catch (err) {
      return { ok: false, error: err instanceof Error ? err.message : 'Failed to connect' };
    }
  },

  useLocalDesktopMode: async () => {
    try {
      const info = await hostBridge.switchConnectionMode('local');
      const nextUrl = info.server_url || info.local_url || '';
      setRuntimeServerUrl(nextUrl);
      const tok = nextUrl ? (await hostBridge.getAuthToken(nextUrl)) || '' : '';
      setRuntimeAuthToken(tok);
      if (tok) safeStorageSet('nex.auth.token', tok);
      else safeStorageRemove('nex.auth.token');
      wsClient.disconnect();
      persistActiveSessionId('');
      set({
        hostInfo: info,
        remoteTransportStatus: null,
        activeServerUrl: nextUrl,
        serverConnectRequired: false,
        authChecked: false,
        authenticated: true,
        activeSessionId: '',
        sessions: [],
        runners: [],
        streams: {},
        selectedRunnerId: '',
        selectedWorkspacePath: '',
      });
      await get().bootstrap();
      return { ok: true };
    } catch (err) {
      return { ok: false, error: err instanceof Error ? err.message : 'Local mode unavailable' };
    }
  },

  clearPendingPairInvite: () => set({ pendingPairInviteURI: '' }),

  pairWithURI: async (rawURI, deviceName = '') => {
    try {
      const info = await hostBridge.pairWithURI(rawURI, deviceName);
      const nextUrl = info.server_url || '';
      setRuntimeServerUrl(nextUrl);
      setRuntimeAuthToken('');
      safeStorageRemove('nex.auth.token');
      wsClient.disconnect();
      persistActiveSessionId('');
      const rStatus = await hostBridge.remoteStatus();
      set({
        hostInfo: info,
        remoteTransportStatus: rStatus,
        pendingPairInviteURI: '',
        activeServerUrl: nextUrl,
        serverConnectRequired: false,
        authChecked: false,
        authenticated: true,
        activeSessionId: '',
        sessions: [],
        runners: [],
        streams: {},
        selectedRunnerId: '',
        selectedWorkspacePath: '',
      });
      await get().bootstrap();
      return { ok: true };
    } catch (err) {
      return { ok: false, error: err instanceof Error ? err.message : 'Pairing failed' };
    }
  },

  connectPairedHost: async (nodeID) => {
    try {
      const info = await hostBridge.connectPairedHost(nodeID);
      const nextUrl = info.server_url || '';
      setRuntimeServerUrl(nextUrl);
      setRuntimeAuthToken('');
      safeStorageRemove('nex.auth.token');
      wsClient.disconnect();
      persistActiveSessionId('');
      const rStatus = await hostBridge.remoteStatus();
      set({
        hostInfo: info,
        remoteTransportStatus: rStatus,
        activeServerUrl: nextUrl,
        serverConnectRequired: !nextUrl,
        authChecked: false,
        authenticated: true,
        activeSessionId: '',
        sessions: [],
        runners: [],
        streams: {},
        selectedRunnerId: '',
        selectedWorkspacePath: '',
      });
      if (nextUrl) {
        await get().bootstrap();
      }
      return { ok: true };
    } catch (err) {
      return { ok: false, error: err instanceof Error ? err.message : 'Failed to connect paired host' };
    }
  },

  removePairedHost: async (nodeID) => {
    try {
      const info = await hostBridge.removePairedHost(nodeID);
      const nextUrl = info.server_url || '';
      setRuntimeServerUrl(nextUrl);
      set((s) => ({
        hostInfo: info,
        activeServerUrl: nextUrl,
        remoteTransportStatus: info.connection_mode === 'paired' ? s.remoteTransportStatus : null,
        serverConnectRequired: !nextUrl,
      }));
      if (nextUrl) {
        await get().bootstrap();
      } else {
        wsClient.disconnect();
      }
      return { ok: true };
    } catch (err) {
      return { ok: false, error: err instanceof Error ? err.message : 'Failed to remove paired host' };
    }
  },

  reconnectRemote: async () => {
    const st = await hostBridge.reconnectRemote();
    const info = await hostBridge.getHostInfo();
    set((prev) => ({
      remoteTransportStatus: st ?? prev.remoteTransportStatus,
      hostInfo: info ?? prev.hostInfo,
    }));
  },

  checkAuthStatus: async () => {
    try {
      const st = await apiFetch<{ enabled: boolean; authenticated: boolean }>('/api/v1/auth/status');
      const enabled = Boolean(st?.enabled);
      const authenticated = enabled ? Boolean(st?.authenticated) : true;
      set({ authChecked: true, authEnabled: enabled, authenticated });
      return { enabled, authenticated };
    } catch {
      if (hostBridge.kind !== 'browser') {
        set({ authChecked: false, authenticated: false, serverConnectRequired: true });
        return { enabled: true, authenticated: false };
      }
      set({ authChecked: true, authEnabled: false, authenticated: true });
      return { enabled: false, authenticated: true };
    }
  },

  loginWithPassword: async (password, opts) => {
    try {
      const serverUrl = get().activeServerUrl || undefined;
      const res = await apiFetch<{ ok?: boolean; enabled?: boolean; token?: string }>('/api/v1/auth/login', {
        method: 'POST',
        body: JSON.stringify({ password }),
      });
      if (res?.token) {
        setRuntimeAuthToken(res.token);
        safeStorageSet('nex.auth.token', res.token);
        await hostBridge.setAuthToken(res.token, serverUrl);
      }
      if (opts?.rememberPassword && (hostBridge.kind !== 'browser' || Boolean(get().hostInfo))) {
        try {
          await hostBridge.setSavedPassword(password, serverUrl);
        } catch {
          // non-fatal: login already succeeded
        }
      }
      set({ authChecked: true, authEnabled: Boolean(res?.enabled ?? true), authenticated: true });
      await get().bootstrap();
      return { ok: true };
    } catch (err) {
      return { ok: false, error: err instanceof Error ? err.message : 'Login failed' };
    }
  },

  logoutWeb: async () => {
    try {
      await apiFetch('/api/v1/auth/logout', { method: 'POST' });
    } catch {
      // ignore
    }
    setRuntimeAuthToken('');
    safeStorageRemove('nex.auth.token');
    await hostBridge.clearAuthToken(get().activeServerUrl || undefined);
    wsClient.disconnect();
    persistViewState('workspace', get().settingsSection);
    set({ authenticated: false, wsConnected: false, mainView: 'workspace' });
  },

  updateWebPassword: async (currentPassword, newPassword) => {
    try {
      const res = await apiFetch<{ ok?: boolean; enabled?: boolean; token?: string }>('/api/v1/auth/password', {
        method: 'PUT',
        body: JSON.stringify({ current_password: currentPassword, new_password: newPassword }),
      });
      const serverUrl = get().activeServerUrl || undefined;
      if (res?.token) {
        setRuntimeAuthToken(res.token);
        safeStorageSet('nex.auth.token', res.token);
        await hostBridge.setAuthToken(res.token, serverUrl);
        if ((hostBridge.kind !== 'browser' || Boolean(get().hostInfo)) && newPassword.trim()) {
          if (await hostBridge.hasSavedPassword(serverUrl)) {
            await hostBridge.setSavedPassword(newPassword, serverUrl);
          }
        }
      } else if (!res?.enabled) {
        setRuntimeAuthToken('');
        safeStorageRemove('nex.auth.token');
        await hostBridge.clearAuthToken(serverUrl);
        if (hostBridge.kind !== 'browser' || Boolean(get().hostInfo)) {
          await hostBridge.clearSavedPassword(serverUrl);
        }
      }
      set({ authEnabled: Boolean(res?.enabled), authenticated: true });
      return { ok: true, enabled: Boolean(res?.enabled) };
    } catch (err) {
      return { ok: false, error: err instanceof Error ? err.message : 'Failed to update password' };
    }
  },

  bootstrap: async () => {
    hostBridge.setDeviceFontScale(hostBridge.getDeviceFontScale());
    applyDocumentLocale(get().locale);

    setAuthRequiredHandler(() => {
      setRuntimeAuthToken('');
      safeStorageRemove('nex.auth.token');
      void hostBridge.clearAuthToken(get().activeServerUrl || undefined);
      wsClient.disconnect();
      set({ authEnabled: true, authenticated: false, wsConnected: false });
    });

    if (!hostEventsWired) {
      hostEventsWired = true;
      hostBridge.onAppResume(() => {
        if (!get().serverConnectRequired && (!get().authEnabled || get().authenticated)) {
          wsClient.reconnectNow();
        }
      });
      hostBridge.onOpenSession((sid) => {
        if (sid) {
          set({ mainView: 'workspace', serverConnectRequired: false });
          void get().selectSession(sid);
        }
      });
      hostBridge.onOpenSettings((section) => {
        set({ serverConnectRequired: false });
        get().openSettings((section || 'general') as SettingsSectionId);
      });
      hostBridge.onNewTask(() => {
        set({ serverConnectRequired: false, mainView: 'workspace' });
        get().startNewSession();
      });
      hostBridge.onCheckUpdates(() => {
        set({ serverConnectRequired: false, updateBannerDismissed: false });
        void get().checkForAppUpdates(true);
        get().openSettings('general');
      });
      hostBridge.onServerChanged((info) => {
        const nextUrl = info.server_url || '';
        const prevUrl = get().activeServerUrl;
        set({ hostInfo: info });
        if (!nextUrl) {
          setRuntimeServerUrl('');
          set({ activeServerUrl: '', serverConnectRequired: true });
          wsClient.disconnect();
          return;
        }
        if (nextUrl !== prevUrl) {
          void (async () => {
            setRuntimeServerUrl(nextUrl);
            const tok = (await hostBridge.getAuthToken(nextUrl)) || '';
            setRuntimeAuthToken(tok);
            set({
              activeServerUrl: nextUrl,
              serverConnectRequired: false,
              activeSessionId: '',
              sessions: [],
              runners: [],
              streams: {},
            });
            wsClient.disconnect();
            await get().bootstrap();
          })();
        }
      });
      hostBridge.onRemoteStatus((st) => {
        set({ remoteTransportStatus: st });
      });
      hostBridge.onPairInvite((rawURI) => {
        if (rawURI) {
          set({ pendingPairInviteURI: rawURI, serverConnectRequired: true });
        }
      });
    }

    const info = await hostBridge.getHostInfo();
    if (info) {
      set({ hostInfo: info });
      if (info.connection_mode === 'paired') {
        const rStatus = await hostBridge.remoteStatus();
        set({ remoteTransportStatus: rStatus });
      }
      if (!info.server_url) {
        setRuntimeServerUrl('');
        set({ activeServerUrl: '', serverConnectRequired: true });
        return;
      }
      setRuntimeServerUrl(info.server_url);
      const tok = (await hostBridge.getAuthToken(info.server_url)) || '';
      setRuntimeAuthToken(tok);
      if (tok) safeStorageSet('nex.auth.token', tok);
      set({ activeServerUrl: info.server_url, serverConnectRequired: false });
    }

    const auth = await get().checkAuthStatus();
    if (auth.enabled && !auth.authenticated) {
      return;
    }

    if (!wsHandlersWired) {
      wsHandlersWired = true;
      // Drop inactive subscriptions on the current socket as well as on reconnect.
      useNexStore.subscribe((state, prev) => {
        if (!state.wsConnected || (state.streams === prev.streams && state.activeSessionId === prev.activeSessionId &&
          state.rightTabs === prev.rightTabs && state.childSessionsByParent === prev.childSessionsByParent &&
          state.followUpQueues === prev.followUpQueues)) return;
        const next = sessionSubscriptionIds(state);
        for (const sid of sessionSubscriptionIds(prev)) {
          if (!next.has(sid)) wsClient.sendEnvelope('client.unsubscribe', { session_id: sid });
        }
      });
      wsClient.onStatus((connected) => {
        set({ wsConnected: connected });
        if (connected) {
          const state = get();
          for (const sid of sessionSubscriptionIds(state)) {
            const stream = state.streams[sid];
            if (!stream || sessionStreamLoads.has(sid)) continue; // REST hydration subscribes after loading.
            wsClient.sendEnvelope('client.subscribe', { session_id: sid, last_seen_seq: stream.lastSeq });
          }
          void get().refreshGitSummary(false);
          // Re-send prompts that were optimistically shown but never confirmed (e.g. a
          // message written into a half-open socket before the reconnect). The Server
          // dedupes by prompt_id, so retries are safe if the original did arrive.
          setTimeout(() => {
            if (!wsClient.connected) return;
            const now = Date.now();
            for (const [sid, pending] of Array.from(pendingPromptPayloads.entries())) {
              if (now - pending.createdAt > PENDING_PROMPT_TTL_MS) {
                pendingPromptPayloads.delete(sid);
                continue;
              }
              const stream = get().streams[sid];
              if (!stream) continue;
              wsClient.sendEnvelope('session.prompt', pending.payload, {
                session_id: sid,
                runner_id: pending.runnerId,
              });
            }
          }, 1500);
        }
      });

      // Per-frame event coalescing buffer (Nex style): at most ONE Zustand commit per animation frame!
      const pendingEvents = new Map<string, { runnerId: string; rows: RawSessionEventRow[] }>();
      let flushScheduled = false;

      const flushPendingEvents = () => {
        flushScheduled = false;
        if (pendingEvents.size === 0) return;
        const batch = Array.from(pendingEvents.entries());
        pendingEvents.clear();

        let shouldRefreshGit = false;
        let shouldRefreshData = false;
        const endedSessions: string[] = [];

        set((state) => {
          const nextStreams = { ...state.streams };
          let nextSessions = state.sessions;
          let nextChildSessions = state.childSessionsByParent;
          let nextUnread = state.unreadSessionIds;
          let nextPermissionMode = state.permissionMode;
          let nextPrePlanModes = state.prePlanPermissionModes;

          const ensureChildSessionMap = () => {
            if (nextChildSessions === state.childSessionsByParent) {
              nextChildSessions = { ...state.childSessionsByParent };
            }
            return nextChildSessions;
          };
          const upsertChildSession = (child: SessionRecord) => {
            const parentId = child.parent_session_id;
            if (!parentId || !child.id) return;
            const list = nextChildSessions[parentId] || [];
            const idx = list.findIndex((c) => c.id === child.id);
            if (idx >= 0) {
              const prev = list[idx];
              const merged: SessionRecord = { ...prev, ...child };
              if (
                merged.status === prev.status &&
                merged.model_id === prev.model_id &&
                merged.provider_id === prev.provider_id &&
                merged.thinking_effort === prev.thinking_effort &&
                merged.runner_id === prev.runner_id &&
                merged.parent_tool_call_id === prev.parent_tool_call_id &&
                merged.title === prev.title &&
                merged.agent_profile_slug === prev.agent_profile_slug
              ) {
                return;
              }
              const map = ensureChildSessionMap();
              map[parentId] = list.map((c, i) => (i === idx ? merged : c));
            } else {
              const map = ensureChildSessionMap();
              map[parentId] = [...list, child];
            }
          };
          const updateChildSessionStatus = (sid: string, status: string) => {
            for (const [parentId, list] of Object.entries(nextChildSessions)) {
              const idx = list.findIndex((c) => c.id === sid);
              if (idx < 0) continue;
              if (list[idx].status === status) return;
              const map = ensureChildSessionMap();
              map[parentId] = list.map((c, i) => (i === idx ? { ...c, status } : c));
              return;
            }
          };

          for (const [sid, group] of batch) {
            let cur = nextStreams[sid] || emptyStreamState();
            const reducerRows: RawSessionEventRow[] = [];
            for (const raw of group.rows) {
              if (raw.event_type === 'session_title_updated') {
                const newTitle = String((raw.payload || {}).title || '').trim();
                if (newTitle) {
                  nextSessions = nextSessions.map((s) => (s.id === sid ? { ...s, title: newTitle } : s));
                }
                continue;
              }
              if (raw.event_type === 'permission_mode_changed') {
                // Only apply fresh Runner confirmations (plan entry or a consumed approval).
                if (raw.seq > 0 && raw.seq <= cur.lastSeq) continue;
                reducerRows.push(raw);
                const mode = normalizePermissionMode(
                  (raw.payload as { permission_mode?: string } | undefined)?.permission_mode,
                );
                if (mode) {
                  if (mode === 'plan') {
                    const prevSessMode =
                      normalizePermissionMode(nextSessions.find((s) => s.id === sid)?.permission_mode) ||
                      (sid === state.activeSessionId ? nextPermissionMode : undefined);
                    nextPrePlanModes = recordPrePlanMode(nextPrePlanModes, sid, prevSessMode);
                  } else {
                    nextPrePlanModes = clearPrePlanMode(nextPrePlanModes, sid);
                  }
                  nextSessions = nextSessions.map((s) => (s.id === sid ? { ...s, permission_mode: mode } : s));
                  if (sid === state.activeSessionId) nextPermissionMode = mode;
                }
                continue;
              }
              if (raw.event_type === 'subagent_session') {
                const child = (raw.payload as { subagent_session?: SessionRecord } | undefined)?.subagent_session;
                if (child?.id && child.parent_session_id) {
                  upsertChildSession(child);
                }
                continue;
              }
              const payloadMeta = (raw.payload as { session_meta?: SessionRecord } | undefined)?.session_meta;
              if (payloadMeta?.id && payloadMeta.parent_session_id) {
                upsertChildSession(payloadMeta);
              }
              reducerRows.push(raw);
              if (raw.event_type === 'message_end') {
                const msgRole = (raw.payload as { message?: { role?: string } } | undefined)?.message?.role;
                if (msgRole === 'user') {
                  clearPendingUserPrompt(sid);
                }
              }
              if (raw.event_type === 'agent_start' && nextSessions.some((s) => s.id === sid && s.status !== 'running')) {
                nextSessions = nextSessions.map((s) => (s.id === sid ? { ...s, status: 'running' } : s));
              }
              if (raw.event_type === 'agent_start') updateChildSessionStatus(sid, 'running');
              if (raw.event_type === 'tool_execution_end') shouldRefreshGit = true;
              if (raw.event_type === 'agent_end') {
                shouldRefreshGit = true;
                shouldRefreshData = true;
                const reason = String((raw.payload || {}).reason || '');
                const wasInterrupted = reason.startsWith('aborted') || reason === 'runner_restarted';
                if (!wasInterrupted) {
                  endedSessions.push(sid);
                }
                if (nextSessions.some((s) => s.id === sid && s.status !== 'idle')) {
                  nextSessions = nextSessions.map((s) => (s.id === sid ? { ...s, status: 'idle' } : s));
                }
                updateChildSessionStatus(sid, 'idle');
                if (!isViewingSession(state, sid) && isTrackableUnreadSession(state, sid) && !nextUnread[sid]) {
                  if (nextUnread === state.unreadSessionIds) nextUnread = { ...state.unreadSessionIds };
                  nextUnread[sid] = true;
                }
              }
            }
            nextStreams[sid] = applySessionEvents(cur, group.runnerId, reducerRows);
          }
          if (nextUnread !== state.unreadSessionIds) {
            persistUnreadSessions(nextUnread);
          }
          if (nextPrePlanModes !== state.prePlanPermissionModes) {
            persistPrePlanModes(nextPrePlanModes);
          }
          return {
            streams: pruneSessionStreams(
              nextStreams,
              state.activeSessionId,
              MAX_CACHED_SESSION_STREAMS,
              openSubagentChildSessionIds(state),
            ),
            ...(nextSessions !== state.sessions ? { sessions: nextSessions } : {}),
            ...(nextChildSessions !== state.childSessionsByParent
              ? { childSessionsByParent: nextChildSessions }
              : {}),
            ...(nextUnread !== state.unreadSessionIds ? { unreadSessionIds: nextUnread } : {}),
            ...(nextPermissionMode !== state.permissionMode ? { permissionMode: nextPermissionMode } : {}),
            ...(nextPrePlanModes !== state.prePlanPermissionModes ? { prePlanPermissionModes: nextPrePlanModes } : {}),
          };
        });

        // Automatically drain next queued follow-up message once the session run completes
        for (const sid of endedSessions) {
          if (isSessionRunnerOffline(get(), sid)) continue;
          const q = get().followUpQueues[sid];
          if (q && q.length > 0) {
            const [nextItem, ...rest] = q;
            const nextImages = attachmentsToWireImages(nextItem.attachments);
            const nextPromptText = formatPromptWithAttachedFiles(nextItem.text, nextItem.files);
            set((st) => {
              const nextQueues = {
                ...st.followUpQueues,
                [sid]: rest,
              };
              persistFollowUpQueues(nextQueues);
              return {
                followUpQueues: nextQueues,
                streams: {
                  ...st.streams,
                  [sid]: appendOptimisticUserPrompt(st.streams[sid], nextPromptText, nextImages),
                },
              };
            });
            setPendingUserPrompt(sid, nextPromptText);
            const stNow = get();
            const sessMeta = stNow.sessions.find((it) => it.id === sid);
            const boundModel = stNow.sessionModels[sid];
            const targetProviderId = boundModel?.providerId ?? sessMeta?.provider_id ?? stNow.selectedProviderId;
            const targetModelId = boundModel?.modelId ?? sessMeta?.model_id ?? stNow.selectedModelId;
            const catalog = isACP(targetProviderId) ? acpCatalog(stNow.acpAgents, sessMeta?.runner_id || stNow.selectedRunnerId).models : stNow.models;
            const activeModel = catalog.find(
              (m) => m.provider_id === targetProviderId && m.id === targetModelId,
            );
            const targetEffort = resolveSessionEffort(sid, stNow.sessionEfforts, sessMeta, stNow.thinkingEffort);
            const effectiveThinkingEffort = resolveEffectiveEffort(activeModel, targetEffort);
            const targetRunnerId = sessMeta?.runner_id || stNow.selectedRunnerId;
            const followUpPayload = {
              session_id: sid,
              runner_id: targetRunnerId,
              prompt_id: makePromptId(),
              workspace_path: sessMeta?.workspace_path || stNow.selectedWorkspacePath || undefined,
              provider_id: targetProviderId,
              model_id: targetModelId,
              thinking_effort: effectiveThinkingEffort,
              permission_mode: isACP(targetProviderId) ? 'interactive' : resolveSessionPermissionMode(sessMeta, sid === stNow.activeSessionId ? stNow.permissionMode : 'interactive'),
              acp_mode: isACP(targetProviderId)
                ? resolveCurrentAcpMode(stNow, targetProviderId, sid, sessMeta?.runner_id) || undefined
                : undefined,
              text: nextPromptText,
              images: nextImages,
            };
            setPendingPromptPayload(sid, followUpPayload, targetRunnerId);
            wsClient.sendEnvelope('session.prompt', followUpPayload, { session_id: sid, runner_id: targetRunnerId });
          }
        }

        if (shouldRefreshGit) void get().refreshGitSummary(false);
        if (shouldRefreshData) void get().refreshInitialData();
      };

      const scheduleFrameFlush = (immediate: boolean) => {
        if (immediate) {
          flushPendingEvents();
          return;
        }
        if (flushScheduled) return;
        flushScheduled = true;
        if (typeof requestAnimationFrame === 'function') {
          requestAnimationFrame(flushPendingEvents);
        } else {
          setTimeout(flushPendingEvents, 16);
        }
      };

      wsClient.onFrame((env) => {
        if (env.type === 'runner.status') {
          // Latency probes broadcast runner.status on jitter; only a real online/offline
          // transition warrants a full refreshInitialData sweep.
          const payload = (env.payload || {}) as { runner_id?: string; status?: string };
          const rid = payload.runner_id || env.runner_id || '';
          const nextStatus = payload.status || '';
          const cur = get().runners.find((r) => r.id === rid);
          if (!cur || (nextStatus && cur.status !== nextStatus)) {
            void get().refreshInitialData();
          }
          return;
        }
        if (env.type === 'memory.sync') {
          void get().refreshRegistries();
          return;
        }
        if (env.type === 'worktree.event' && env.payload) {
          const ev = env.payload as WorktreeEventPayload;
          set((state) => {
            if (ev.kind === 'setup_log' && ev.worktree_id && ev.chunk) {
              const prevLog = state.worktreeSetupLogs[ev.worktree_id] || '';
              return {
                worktreeSetupLogs: {
                  ...state.worktreeSetupLogs,
                  [ev.worktree_id]: (prevLog + ev.chunk).slice(-32768),
                },
                worktrees: state.worktrees.map((w) =>
                  w.id === ev.worktree_id && ev.setup_status
                    ? { ...w, setup_status: ev.setup_status }
                    : w,
                ),
              };
            }
            if (ev.kind === 'removed' && ev.worktree_id) {
              const removedWT = state.worktrees.find((w) => w.id === ev.worktree_id);
              const nextLogs = { ...state.worktreeSetupLogs };
              delete nextLogs[ev.worktree_id];
              const hadBoundSession = state.sessions.some((it) => it.worktree_id === ev.worktree_id);
              const nextSessions = hadBoundSession
                ? state.sessions.map((it) =>
                    it.worktree_id === ev.worktree_id
                      ? {
                          ...it,
                          worktree_id: '',
                          workspace_path: it.project_path || removedWT?.repo_root_path || it.workspace_path,
                        }
                      : it,
                  )
                : state.sessions;
              const activeSession = nextSessions.find((it) => it.id === state.activeSessionId);
              const activeWasBound =
                hadBoundSession && state.sessions.some((it) => it.id === state.activeSessionId && it.worktree_id === ev.worktree_id);
              return {
                worktrees: state.worktrees.filter((w) => w.id !== ev.worktree_id),
                worktreeSetupLogs: nextLogs,
                ...(hadBoundSession ? { sessions: nextSessions } : {}),
                ...(activeWasBound && activeSession?.workspace_path
                  ? { selectedWorkspacePath: activeSession.workspace_path }
                  : {}),
                ...(state.draftWorktreeId === ev.worktree_id
                  ? { draftWorktreeId: '', draftWorktreeMode: 'local' as const }
                  : {}),
              };
            }
            if ((ev.kind === 'created' || ev.kind === 'updated') && ev.worktree) {
              const wt = ev.worktree;
              const exists = state.worktrees.some((w) => w.id === wt.id);
              return {
                worktrees: exists
                  ? state.worktrees.map((w) => (w.id === wt.id ? { ...w, ...wt } : w))
                  : [wt, ...state.worktrees],
                ...(wt.setup_log
                  ? { worktreeSetupLogs: { ...state.worktreeSetupLogs, [wt.id]: wt.setup_log } }
                  : {}),
              };
            }
            return {};
          });
          return;
        }
        if (env.type === 'session.updated' && env.payload) {
          const p = env.payload as {
            session_id?: string;
            workspace_path?: string;
            worktree_id?: string;
            project_path?: string;
          };
          const sid = p.session_id || env.session_id || '';
          if (sid) {
            const isActive = get().activeSessionId === sid;
            set((state) => ({
              sessions: state.sessions.map((it) =>
                it.id === sid
                  ? {
                      ...it,
                      workspace_path: p.workspace_path || it.workspace_path,
                      worktree_id: p.worktree_id ?? '',
                      project_path: p.project_path || it.project_path,
                    }
                  : it,
              ),
              ...(isActive && p.workspace_path ? { selectedWorkspacePath: p.workspace_path } : {}),
            }));
            if (isActive) {
              void get().refreshGitSummary(true);
            }
          }
          return;
        }
        if (env.type === 'client.notify' && env.payload) {
          const payload = env.payload as ClientNotificationPayload;
          if (payload.kind === 'task_completed' && payload.session_id) {
            const sid = payload.session_id;
            set((state) => {
              const hasRunningStatus = state.sessions.some((s) => s.id === sid && s.status === 'running');
              const st = state.streams[sid];
              const hasRunningStream = Boolean(st?.running);
              const markUnread =
                !isViewingSession(state, sid) &&
                isTrackableUnreadSession(state, sid) &&
                !state.unreadSessionIds[sid];
              if (!hasRunningStatus && !hasRunningStream && !markUnread) return {};
              let nextUnread = state.unreadSessionIds;
              if (markUnread) {
                nextUnread = { ...state.unreadSessionIds, [sid]: true };
                persistUnreadSessions(nextUnread);
              }
              return {
                ...(hasRunningStatus
                  ? { sessions: state.sessions.map((s) => (s.id === sid ? { ...s, status: 'idle' } : s)) }
                  : {}),
                ...(hasRunningStream && st
                  ? {
                      streams: {
                        ...state.streams,
                        [sid]: { ...st, running: false, runStartedAt: undefined },
                      },
                    }
                  : {}),
                ...(markUnread ? { unreadSessionIds: nextUnread } : {}),
              };
            });
          }
          void get().dispatchClientNotification(payload);
          return;
        }
        if (env.type === 'browser.install' && env.payload && !env.reply_to) {
          const prog = env.payload as BrowserInstallProgress;
          const rid = prog.runner_id || env.runner_id || '';
          if (rid && prog.phase) {
            set((state) => ({
              browserInstallProgress: { ...state.browserInstallProgress, [rid]: prog },
            }));
          }
          return;
        }
        if (env.type === 'browser.state' && env.payload) {
          const st = env.payload as BrowserSessionState;
          const sid = st.session_id || env.session_id || '';
          if (!sid) return;
          const curState = get();
          const activeSid = curState.activeSessionId;
          const childSess = curState.sessions.find((s) => s.id === sid);
          const isChildOfActive = Boolean(activeSid && childSess?.parent_session_id === activeSid);
          const matchesActive = sid === activeSid || isChildOfActive;
          const autoOpenKey = isChildOfActive ? activeSid : sid;
          const hadAutoOpened = Boolean(curState.browserAutoOpenedSessions[autoOpenKey]);
          const hasBrowserContent = (st.tabs || []).length > 0 || Boolean(st.active_tab_id);
          set((state) => ({
            browserStates: {
              ...state.browserStates,
              [sid]: {
                ...st,
                // Preserve existing diagnostics when periodic browser.state updates arrive.
                diagnostics: st.diagnostics ?? state.browserStates[sid]?.diagnostics,
              },
            },
            ...(hasBrowserContent && matchesActive && !hadAutoOpened
              ? { browserAutoOpenedSessions: { ...state.browserAutoOpenedSessions, [autoOpenKey]: true } }
              : {}),
          }));
          // Auto-open the browser tab at most once per session so user closing/collapsing it is respected.
          if (matchesActive && hasBrowserContent && !hadAutoOpened) {
            get().openBrowserTab();
          }
          return;
        }
        if (env.type === 'browser.handoff' && env.payload) {
          const hst = env.payload as BrowserHandoffState;
          const sid = hst.session_id || env.session_id || '';
          if (!sid) return;
          const curState = get();
          const activeSid = curState.activeSessionId;
          const childSess = curState.sessions.find((s) => s.id === sid);
          const matchesActive = sid === activeSid || Boolean(activeSid && childSess?.parent_session_id === activeSid);
          set((state) => {
            const prev = state.browserStates[sid] || { session_id: sid, tabs: [] };
            return {
              browserStates: {
                ...state.browserStates,
                [sid]: {
                  ...prev,
                  handoff: hst.state === 'awaiting_human' ? hst : null,
                },
              },
            };
          });
          if (matchesActive && hst.state === 'awaiting_human') {
            get().openBrowserTab();
          }
          return;
        }
        if ((env.type === 'computer.state' || env.type === 'display.state') && env.payload) {
          const st = env.payload as ComputerSessionState;
          const sid = st.session_id || env.session_id || '';
          if (!sid) return;
          const hadAutoOpened = Boolean(get().computerAutoOpenedSessions[sid]);
          set((state) => {
            const prev = state.computerStates[sid];
            return {
              computerStates: {
                ...state.computerStates,
                [sid]: {
                  ...st,
                  displays: st.displays && st.displays.length > 0 ? st.displays : prev?.displays,
                  handoff: st.handoff !== undefined ? st.handoff : (prev?.handoff ?? null),
                },
              },
              ...(st.active && sid === state.activeSessionId && !hadAutoOpened
                ? { computerAutoOpenedSessions: { ...state.computerAutoOpenedSessions, [sid]: true } }
                : {}),
            };
          });
          if (sid === get().activeSessionId && st.active && !hadAutoOpened) {
            get().openComputerTab();
          }
          return;
        }
        if ((env.type === 'computer.handoff' || env.type === 'display.handoff') && env.payload) {
          const hst = env.payload as ComputerHandoffState;
          const sid = hst.session_id || env.session_id || '';
          if (!sid) return;
          set((state) => {
            const prev = state.computerStates[sid] || {
              session_id: sid,
              stream_id: hst.stream_id || `cu_${sid}`,
              active: true,
              streaming: false,
            };
            return {
              computerStates: {
                ...state.computerStates,
                [sid]: {
                  ...prev,
                  handoff: hst.state === 'awaiting_human' ? hst : null,
                },
              },
            };
          });
          if (sid === get().activeSessionId && hst.state === 'awaiting_human') {
            get().openComputerTab();
          }
          return;
        }
        if (env.type === 'pty.closed' && env.payload) {
          const closedPtyId = String((env.payload as { pty_id?: string } | undefined)?.pty_id || '');
          if (!closedPtyId) return;
          set((state) => {
            const hasBottom = state.bottomTerminals.some((t) => t.ptyId === closedPtyId);
            const hasRight = state.rightTabs.some((t) => t.kind === 'terminal' && t.ptyId === closedPtyId);
            const hasSavedBottom = Object.values(state.bottomTerminalBySession).some((entry) =>
              entry.bottomTerminals.some((t) => t.ptyId === closedPtyId),
            );
            const hasSavedRight = Object.values(state.sidePaneBySession).some((entry) =>
              entry.rightTabs.some((t) => t.kind === 'terminal' && t.ptyId === closedPtyId),
            );
            if (!hasBottom && !hasRight && !hasSavedBottom && !hasSavedRight) return {};
            const patch: Partial<AppState> = {};
            if (hasBottom) {
              const remBottom = state.bottomTerminals.filter((t) => t.ptyId !== closedPtyId);
              const activeRemoved = state.bottomTerminals.some(
                (t) => t.ptyId === closedPtyId && t.id === state.activeBottomTermId,
              );
              patch.bottomTerminals = remBottom;
              patch.activeBottomTermId = activeRemoved
                ? remBottom[remBottom.length - 1]?.id || ''
                : state.activeBottomTermId;
              patch.showBottomPanel = remBottom.length > 0 ? state.showBottomPanel : false;
            }
            if (hasSavedBottom) {
              let nextBySession = { ...state.bottomTerminalBySession };
              for (const [k, entry] of Object.entries(state.bottomTerminalBySession)) {
                if (!entry.bottomTerminals.some((t) => t.ptyId === closedPtyId)) continue;
                const rem = entry.bottomTerminals.filter((t) => t.ptyId !== closedPtyId);
                const activeRemoved = entry.bottomTerminals.some(
                  (t) => t.ptyId === closedPtyId && t.id === entry.activeBottomTermId,
                );
                nextBySession = saveBottomTerminalForSession(nextBySession, k, {
                  bottomTerminals: rem,
                  activeBottomTermId: activeRemoved ? rem[rem.length - 1]?.id || '' : entry.activeBottomTermId,
                  showBottomPanel: rem.length > 0 ? entry.showBottomPanel : false,
                });
              }
              patch.bottomTerminalBySession = nextBySession;
            }
            if (hasRight) {
              const remRight = state.rightTabs.filter(
                (t) => !(t.kind === 'terminal' && t.ptyId === closedPtyId),
              );
              const activeRightRemoved = state.rightTabs.some(
                (t) => t.kind === 'terminal' && t.ptyId === closedPtyId && t.id === state.activeRightTabId,
              );
              patch.rightTabs = remRight;
              if (remRight.length === 0) {
                patch.activeRightTabId = '';
                patch.sidePaneVisible = false;
                patch.sidePaneFullscreen = false;
              } else if (activeRightRemoved) {
                patch.activeRightTabId = remRight[remRight.length - 1]?.id || '';
              }
            }
            if (hasSavedRight) {
              const nextSidePane = { ...state.sidePaneBySession };
              for (const [k, entry] of Object.entries(state.sidePaneBySession)) {
                if (!entry.rightTabs.some((t) => t.kind === 'terminal' && t.ptyId === closedPtyId)) continue;
                const remRight = entry.rightTabs.filter(
                  (t) => !(t.kind === 'terminal' && t.ptyId === closedPtyId),
                );
                const activeRightRemoved = entry.rightTabs.some(
                  (t) => t.kind === 'terminal' && t.ptyId === closedPtyId && t.id === entry.activeRightTabId,
                );
                nextSidePane[k] = {
                  sidePaneVisible: remRight.length > 0 ? entry.sidePaneVisible : false,
                  rightTabs: remRight,
                  activeRightTabId:
                    remRight.length === 0
                      ? ''
                      : activeRightRemoved
                        ? remRight[remRight.length - 1]?.id || ''
                        : entry.activeRightTabId,
                };
              }
              patch.sidePaneBySession = nextSidePane;
            }
            return patch;
          });
          return;
        }
        if (env.type === 'session.event' && env.payload) {
          const raw = env.payload as RawSessionEventRow;
          const sid = raw.session_id || env.session_id || '';
          if (!sid) return;
          const rid = env.runner_id || get().selectedRunnerId;
          let group = pendingEvents.get(sid);
          if (!group) {
            group = { runnerId: rid, rows: [] };
            pendingEvents.set(sid, group);
          }
          group.rows.push(raw);

          const isHighFreqDelta = raw.event_type === 'message_update' || raw.event_type === 'tool_execution_update';
          scheduleFrameFlush(!isHighFreqDelta);
          return;
        }
        if (env.type === 'error' && env.session_id) {
          const sid = env.session_id;
          const errText = String((env.payload as { error?: string } | undefined)?.error || '').trim();
          clearPendingUserPrompt(sid);
          set((state) => {
            const cur = state.streams[sid];
            if (!cur || !cur.running) return {};
            const last = cur.items[cur.items.length - 1];
            const hasTailErr = Boolean(last && last.role === 'assistant' && errText && last.text.includes(errText));
            const nextItems =
              errText && !hasTailErr
                ? [
                    ...cur.items,
                    {
                      id: `err_${Date.now()}`,
                      role: 'assistant' as const,
                      text: `**Error:** ${errText}`,
                      thinking: '',
                      toolCalls: [],
                      streaming: false,
                    },
                  ]
                : cur.items.map((it) => (it.streaming || it.optimistic ? { ...it, streaming: false, optimistic: false } : it));
            return {
              streams: {
                ...state.streams,
                [sid]: {
                  ...cur,
                  running: false,
                  runStartedAt: undefined,
                  items: nextItems,
                },
              },
            };
          });
        }
      });
    }

    const persistedView = readPersistedViewState();
    const persistedPluginId = persistedView.activePluginId || '';
    if (
      persistedView.mainView !== get().mainView ||
      persistedView.settingsSection !== get().settingsSection ||
      persistedPluginId !== get().activePluginId
    ) {
      set({
        mainView: persistedView.mainView,
        settingsSection: persistedView.settingsSection,
        activePluginId: persistedPluginId,
      });
    }

    const savedSessionId = !get().activeSessionId ? readPersistedSessionId() : '';
    const preloadedSessionPromise = savedSessionId
      ? Promise.all([
          apiFetch<RawSessionEventRow[]>(
            `/api/v1/sessions/${savedSessionId}/events?limit=${INITIAL_SESSION_EVENTS_LIMIT}`,
          ).catch(() => []),
          apiFetch<TurnTelemetry[]>(`/api/v1/sessions/${savedSessionId}/telemetry`).catch(() => []),
        ])
      : null;

    wsClient.connect();
    await get().refreshInitialData();
    void get().refreshRegistries();

    // Restore active conversation across page reload (from URL `?session=` or localStorage)
    // while keeping Settings or Plugin view open if the user refreshed on that view!
    if (!get().activeSessionId && savedSessionId) {
      const exists = get().sessions.some((s) => s.id === savedSessionId);
      if (exists) {
        const preloaded = preloadedSessionPromise ? await preloadedSessionPromise : undefined;
        await get().selectSession(savedSessionId, {
          preserveView: get().mainView === 'settings' || get().mainView === 'plugin',
          preloaded,
        });
      } else {
        persistActiveSessionId('');
      }
    }
  },

  refreshInitialData: async () => {
    const tz = Intl.DateTimeFormat().resolvedOptions().timeZone || 'Asia/Shanghai';
    const [runners, providers, models, prefs, allSessions, archives, todaySummary, appPlugins, agents, worktrees] = await Promise.all([
      apiFetch<RunnerRecord[]>('/api/v1/runners').catch(() => []),
      apiFetch<ProviderRecord[]>('/api/v1/providers').catch(() => []),
      apiFetch<ModelMeta[]>('/api/v1/models').catch(() => []),
      apiFetch<UserPreferences>('/api/v1/preferences').catch(() => get().preferences),
      apiFetch<SessionRecord[]>('/api/v1/sessions?include_children=1').catch(() => []),
      apiFetch<SessionRecord[]>('/api/v1/archives').catch(() => []),
      apiFetch<UsageSummary>(`/api/v1/stats?window=today&tz=${encodeURIComponent(tz)}`).catch(() => null),
      apiFetch<AppPluginRecord[]>('/api/v1/app-plugins').catch(() => []),
      apiFetch<ACPConfig[] | { agents?: ACPConfig[] }>('/api/v1/acp/agents').catch(() => []),
      apiFetch<WorktreeRecord[]>('/api/v1/worktrees').catch(() => []),
    ]);

    const { sessions, childSessionsByParent } = splitSessionsAndChildren(allSessions || []);

    paintTheme(prefs);
    if (typeof document !== 'undefined') {
      if (prefs.font_family) document.documentElement.style.setProperty('--nex-font-sans', prefs.font_family);
      if (prefs.mono_font_family) document.documentElement.style.setProperty('--nex-font-mono', prefs.mono_font_family);
    }

    set((state) => {
      const onlineRunner = (runners || []).find((r) => r.status === 'online') || (runners || [])[0];
      const nextRunner = state.selectedRunnerId || onlineRunner?.id || '';
      const chosenRunnerObj = (runners || []).find((r) => r.id === nextRunner);
      const loadedModels = models || [];
      const loadedProviders = providers || [];
      const loadedWorktrees = Array.isArray(worktrees) ? worktrees : [];
      const acpAgents = Array.isArray(agents) ? agents : Array.isArray(agents?.agents) ? agents.agents : [];
      const acpModelsForRunner = acpCatalog(acpAgents, nextRunner).models;

      const loadedPrefs = prefs || DEFAULT_PREFS;
      const serverScopedDrafts =
        loadedPrefs.draft_models_by_scope && typeof loadedPrefs.draft_models_by_scope === 'object'
          ? loadedPrefs.draft_models_by_scope
          : {};
      const nextDraftModelsByScope =
        Object.keys(serverScopedDrafts).length > 0
          ? { ...state.draftModelsByScope, ...serverScopedDrafts }
          : state.draftModelsByScope;
      if (nextDraftModelsByScope !== state.draftModelsByScope) {
        persistDraftModelsByScope(nextDraftModelsByScope);
      }

      const serverRecentModels = normalizeRecentModels(loadedPrefs.recent_models);
      let nextRecentModels = mergeRecentModels(state.recentModels, serverRecentModels);
      if (nextRecentModels.length === 0 && Array.isArray(allSessions) && allSessions.length > 0) {
        nextRecentModels = seedRecentModelsFromSessions(allSessions);
      }
      if (nextRecentModels !== state.recentModels) {
        persistRecentModels(nextRecentModels);
      }

      const nextDraftWorkspacePath = !state.activeSessionId
        ? resolveCanonicalProjectPath(state.selectedWorkspacePath, nextRunner, {
            worktrees: loadedWorktrees,
            sessions: allSessions || [],
          }) ||
          chosenRunnerObj?.workspace_default ||
          ''
        : state.selectedWorkspacePath || chosenRunnerObj?.workspace_default || '';

      // Resolve draft-mode default model (workspace -> runner -> global -> first available)
      // without clobbering active session bindings.
      const resolvedDraft = resolveScopedDraftModel({
        runnerId: nextRunner,
        workspacePath: nextDraftWorkspacePath,
        draftModelsByScope: nextDraftModelsByScope,
        fallbackProviderId: state.draftProviderId,
        fallbackModelId: state.draftModelId,
        providers: loadedProviders,
        models: loadedModels,
        acpAgents,
        hiddenModelKeys: state.hiddenModelKeys,
      });

      const serverModelEfforts = decodeModelEffortsMap(loadedPrefs.model_efforts);
      const nextModelEfforts =
        Object.keys(serverModelEfforts).length > 0
          ? { ...state.modelEfforts, ...serverModelEfforts }
          : state.modelEfforts;
      if (nextModelEfforts !== state.modelEfforts) {
        persistModelEfforts(nextModelEfforts);
      }

      const draftCatalog = isACP(resolvedDraft.providerId) ? acpModelsForRunner : loadedModels;
      const draftModelMeta = draftCatalog.find(
        (m) => m.provider_id === resolvedDraft.providerId && m.id === resolvedDraft.modelId,
      );
      let nextProviderId = resolvedDraft.providerId;
      let nextModelId = resolvedDraft.modelId;
      let nextThinkingEffort = resolveModelEffort(
        nextModelEfforts,
        resolvedDraft.providerId,
        resolvedDraft.modelId,
        draftModelMeta,
        state.draftThinkingEffort,
      );
      let nextPermissionMode = readDraftPermissionMode();
      if (state.activeSessionId) {
        const bound = state.sessionModels[state.activeSessionId];
        const sessMeta = (allSessions || []).find((s) => s.id === state.activeSessionId);
        const rawProv = sessMeta?.provider_id || bound?.providerId || state.selectedProviderId;
        const rawMod = sessMeta?.model_id || bound?.modelId || state.selectedModelId;
        const sessAcpModels = acpCatalog(acpAgents, sessMeta?.runner_id || nextRunner).models;
        const resolvedSess = resolveCatalogModel(loadedModels, rawProv, rawMod, sessAcpModels);
        nextProviderId = resolvedSess.providerId;
        nextModelId = resolvedSess.modelId;
        const sessModelCatalog = isACP(nextProviderId) ? sessAcpModels : loadedModels;
        const sessModelMeta = sessModelCatalog.find(
          (m) => m.provider_id === nextProviderId && m.id === nextModelId,
        );
        const sessFallbackEffort = resolveModelEffort(
          nextModelEfforts,
          nextProviderId,
          nextModelId,
          sessModelMeta,
          state.thinkingEffort,
        );
        nextThinkingEffort = resolveSessionEffort(
          state.activeSessionId,
          state.sessionEfforts,
          sessMeta,
          sessFallbackEffort,
        );
        nextPermissionMode = resolveSessionPermissionMode(sessMeta, state.permissionMode);
      }

      const fetchedSessions = sessions || [];
      const fetchedIds = new Set(fetchedSessions.map((it) => it.id));
      const preservedOptimistic = state.sessions.filter(
        (it) => !fetchedIds.has(it.id) && Boolean(state.streams[it.id]?.running),
      );
      const mergedSessions =
        preservedOptimistic.length > 0 ? [...preservedOptimistic, ...fetchedSessions] : fetchedSessions;
      const visibleSessionIds = new Set(mergedSessions.map((it) => it.id));
      let nextUnread = state.unreadSessionIds;
      for (const sid of Object.keys(state.unreadSessionIds)) {
        if (!visibleSessionIds.has(sid) || sid.startsWith('sess_cron_')) {
          if (nextUnread === state.unreadSessionIds) nextUnread = { ...state.unreadSessionIds };
          delete nextUnread[sid];
        }
      }
      if (nextUnread !== state.unreadSessionIds) {
        persistUnreadSessions(nextUnread);
      }
      const upgradedComposer =
        state.composerText && /#(?:sess|session)_/.test(state.composerText)
          ? wireTextToComposerDisplay(state.composerText, mergedSessions)
          : null;

      const nextProviderOrder =
        Array.isArray(loadedPrefs.provider_order) && loadedPrefs.provider_order.length > 0
          ? loadedPrefs.provider_order
          : state.providerOrder;
      const nextModelOrder =
        loadedPrefs.model_order && Object.keys(loadedPrefs.model_order).length > 0
          ? { ...state.modelOrder, ...loadedPrefs.model_order }
          : state.modelOrder;
      if (nextProviderOrder !== state.providerOrder) {
        safeStorageSet('nex.providerOrder', JSON.stringify(nextProviderOrder));
      }
      if (nextModelOrder !== state.modelOrder) {
        safeStorageSet('nex.modelOrder', JSON.stringify(nextModelOrder));
      }

      const cleanedRecent: Array<{ runnerId: string; path: string }> = [];
      const seenRecent = new Set<string>();
      for (const rw of state.recentWorkspaces) {
        const cp = resolveCanonicalProjectPath(rw.path, rw.runnerId, {
          worktrees: loadedWorktrees,
          sessions: mergedSessions,
        });
        if (!cp) continue;
        const rk = `${rw.runnerId}::${cp}`;
        if (seenRecent.has(rk)) continue;
        seenRecent.add(rk);
        cleanedRecent.push({ runnerId: rw.runnerId, path: cp });
      }
      if (cleanedRecent.length !== state.recentWorkspaces.length) {
        safeStorageSet('nex.recentWorkspaces', JSON.stringify(cleanedRecent));
      }
      const nextWorkspacePath = !state.activeSessionId
        ? resolveCanonicalProjectPath(state.selectedWorkspacePath, nextRunner, {
            worktrees: loadedWorktrees,
            sessions: mergedSessions,
          }) ||
          chosenRunnerObj?.workspace_default ||
          ''
        : state.selectedWorkspacePath || chosenRunnerObj?.workspace_default || '';

      return {
        runners: runners || [],
        providers: providers || [],
        ...((providers || []).length > 0 && state.magpieDetect !== null ? { magpieDetect: null } : {}),
        acpAgents,
        models: loadedModels,
        appPlugins: appPlugins || [],
        preferences: loadedPrefs,
        providerOrder: nextProviderOrder,
        modelOrder: nextModelOrder,
        modelEfforts: nextModelEfforts,
        draftModelsByScope: nextDraftModelsByScope,
        recentModels: nextRecentModels,
        sessions: mergedSessions,
        childSessionsByParent,
        archivedSessions: archives || [],
        worktrees: loadedWorktrees,
        todaySummary,
        selectedRunnerId: nextRunner,
        selectedWorkspacePath: nextWorkspacePath,
        recentWorkspaces: cleanedRecent,
        draftProviderId: state.draftProviderId || resolvedDraft.providerId,
        draftModelId: state.draftModelId || resolvedDraft.modelId,
        selectedProviderId: nextProviderId,
        selectedModelId: nextModelId,
        thinkingEffort: nextThinkingEffort,
        permissionMode: nextPermissionMode,
        ...(nextUnread !== state.unreadSessionIds ? { unreadSessionIds: nextUnread } : {}),
        ...(upgradedComposer
          ? {
              composerText: upgradedComposer.text,
              composerSessionRefs: { ...state.composerSessionRefs, ...upgradedComposer.refMap },
            }
          : {}),
      };
    });
  },

  refreshSessions: async () => {
    const allSessions = await apiFetch<SessionRecord[]>('/api/v1/sessions?include_children=1').catch(() => null);
    if (!allSessions) return;
    const { sessions, childSessionsByParent } = splitSessionsAndChildren(allSessions);
    set((state) => {
      const fetchedIds = new Set(sessions.map((it) => it.id));
      const preservedOptimistic = state.sessions.filter(
        (it) => !fetchedIds.has(it.id) && Boolean(state.streams[it.id]?.running),
      );
      return {
        sessions: preservedOptimistic.length > 0 ? [...preservedOptimistic, ...sessions] : sessions,
        childSessionsByParent,
      };
    });
  },

  ensureSessionStream: async (sessionId) => {
    if (!sessionId) return;
    const existing = get().streams[sessionId];
    if (existing && (existing.lastSeq > 0 || existing.items.length > 0 || existing.running)) {
      if (get().wsConnected) wsClient.sendEnvelope('client.subscribe', { session_id: sessionId, last_seen_seq: existing.lastSeq });
      return;
    }
    const inflight = sessionStreamLoads.get(sessionId);
    if (inflight) return inflight;
    const load = (async () => {
      const meta = findSessionRecordById(get(), sessionId);
      const runnerId = meta?.runner_id || get().selectedRunnerId;
      const evs = await apiFetch<RawSessionEventRow[]>(
        `/api/v1/sessions/${encodeURIComponent(sessionId)}/events?limit=${INITIAL_SESSION_EVENTS_LIMIT}`,
      ).catch(() => []);
      // The inspector may have closed while the history request was in flight.
      if (!sessionSubscriptionIds(get()).has(sessionId)) return;
      let st = applySessionEvents(emptyStreamState(), runnerId, evs || []);
      const firstSeq = (evs || []).length > 0 ? evs[0].seq : 0;
      st = {
        ...st,
        firstSeq,
        hasMoreHistory: firstSeq > 1 && (evs || []).length >= INITIAL_SESSION_EVENTS_LIMIT,
        loadingOlderHistory: false,
      };
      // The events endpoint only returns the newest page, so a long active run's
      // agent_start can be outside the window. Server metadata is authoritative.
      if (meta?.status === 'running' && !st.running) {
        st = { ...st, running: true, runStartedAt: st.runStartedAt ?? sessionRunStartedAt(meta) };
      }
      if (
        meta &&
        meta.status !== 'running' &&
        (st.running || st.items.some((it) => it.streaming || it.toolCalls.some((tc) => tc.status === 'running')))
      ) {
        st = { ...st, running: false, runStartedAt: undefined, items: sealRunningItems(st.items) };
      }
      set((state) => {
        const live = state.streams[sessionId];
        // Live WS events may have already advanced past the REST snapshot; never rewind.
        if (live && live.lastSeq > st.lastSeq) return {};
        return {
          streams: pruneSessionStreams(
            { ...state.streams, [sessionId]: st },
            state.activeSessionId,
            MAX_CACHED_SESSION_STREAMS,
            openSubagentChildSessionIds(state),
          ),
        };
      });
      if (get().wsConnected) wsClient.sendEnvelope('client.subscribe', {
        session_id: sessionId,
        last_seen_seq: Math.max(st.lastSeq, get().streams[sessionId]?.lastSeq || 0),
      });
    })().finally(() => {
      sessionStreamLoads.delete(sessionId);
    });
    sessionStreamLoads.set(sessionId, load);
    return load;
  },

  refreshRegistries: async () => {
    const [agentProfiles, memories, sshTargets, reverseDialTargets, skills, plugins, workflows, mcpServers, cronJobs, credentials] = await Promise.all([
      apiFetch<AgentProfile[]>('/api/v1/agents').catch(() => []),
      apiFetch<MemoryRecord[]>('/api/v1/memories?status=all').catch(() => []),
      apiFetch<SSHTargetRecord[]>('/api/v1/ssh/targets').catch(() => []),
      apiFetch<ReverseDialTargetRecord[]>('/api/v1/runners/reverse-targets').catch(() => []),
      apiFetch<SkillRecord[]>('/api/v1/skills').catch(() => []),
      apiFetch<PluginRecord[]>('/api/v1/plugins').catch(() => []),
      apiFetch<WorkflowRecord[]>('/api/v1/workflows').catch(() => []),
      apiFetch<MCPServerRecord[]>('/api/v1/mcp').catch(() => []),
      apiFetch<CronJobRecord[]>('/api/v1/cron').catch(() => []),
      apiFetch<CredentialRecord[]>('/api/v1/credentials').catch(() => []),
    ]);
    set({
      agentProfiles: agentProfiles || [],
      memories: memories || [],
      sshTargets: sshTargets || [],
      reverseDialTargets: reverseDialTargets || [],
      skills: skills || [],
      plugins: plugins || [],
      workflows: workflows || [],
      mcpServers: mcpServers || [],
      cronJobs: cronJobs || [],
      credentials: credentials || [],
    });
  },

  selectSession: async (sessionId, opts) => {
    const preserveView = Boolean(opts?.preserveView);
    persistActiveSessionId(sessionId);
    if (!preserveView) {
      persistViewState('workspace', get().settingsSection);
    }
    const metaBefore =
      get().sessions.find((s) => s.id === sessionId) ||
      Object.values(get().childSessionsByParent)
        .flat()
        .find((s) => s.id === sessionId);
    const boundBefore = get().sessionModels[sessionId];
    const resolvedBefore = resolveCatalogModel(
      get().models,
      metaBefore?.provider_id || boundBefore?.providerId,
      metaBefore?.model_id || boundBefore?.modelId,
    );
    set((s) => {
      let nextUnread = s.unreadSessionIds;
      if (!preserveView && s.unreadSessionIds[sessionId]) {
        nextUnread = { ...s.unreadSessionIds };
        delete nextUnread[sessionId];
        persistUnreadSessions(nextUnread);
      }
      const beforeCatalog = isACP(resolvedBefore.providerId)
        ? acpCatalog(s.acpAgents, metaBefore?.runner_id || s.selectedRunnerId).models
        : s.models;
      const beforeModelMeta = beforeCatalog.find(
        (m) => m.provider_id === resolvedBefore.providerId && m.id === resolvedBefore.modelId,
      );
      const nextEffort = resolveSessionEffort(
        sessionId,
        s.sessionEfforts,
        metaBefore,
        resolveModelEffort(
          s.modelEfforts,
          resolvedBefore.providerId,
          resolvedBefore.modelId,
          beforeModelMeta,
          DEFAULT_NEW_SESSION_EFFORT,
        ),
      );
      const nextPerm = resolveSessionPermissionMode(metaBefore, s.permissionMode);
      const prevKey = composerDraftKey(s.activeSessionId);
      const nextKey = composerDraftKey(sessionId);
      const savedSidePaneBySession =
        prevKey !== nextKey
          ? {
              ...s.sidePaneBySession,
              [prevKey]: {
                sidePaneVisible: s.sidePaneVisible,
                rightTabs: s.rightTabs,
                activeRightTabId: s.activeRightTabId,
              },
            }
          : s.sidePaneBySession;
      const restoredSidePane =
        prevKey !== nextKey
          ? savedSidePaneBySession[nextKey] || { sidePaneVisible: false, rightTabs: [], activeRightTabId: '' }
          : { sidePaneVisible: s.sidePaneVisible, rightTabs: s.rightTabs, activeRightTabId: s.activeRightTabId };
      // Preserve an active Computer Use desktop tab across session switches when staying on the same runner
      // so the live WebRTC desktop stream & selected display stay alive without reloading.
      const nextRunnerId = metaBefore?.runner_id || s.selectedRunnerId;
      const activeWasComputer =
        prevKey !== nextKey &&
        s.sidePaneVisible &&
        nextRunnerId === s.selectedRunnerId &&
        s.rightTabs.some((t) => t.id === s.activeRightTabId && t.kind === 'computer');
      const finalSidePane = activeWasComputer
        ? (() => {
            const existingComp = restoredSidePane.rightTabs.find((t) => t.kind === 'computer');
            const prevComp = s.rightTabs.find((t) => t.kind === 'computer')!;
            const mergedTabs = existingComp ? restoredSidePane.rightTabs : [...restoredSidePane.rightTabs, prevComp];
            return {
              sidePaneVisible: true,
              rightTabs: mergedTabs,
              activeRightTabId: existingComp ? existingComp.id : prevComp.id,
            };
          })()
        : restoredSidePane;
      const savedBottomTerminalBySession =
        prevKey !== nextKey
          ? saveBottomTerminalForSession(s.bottomTerminalBySession, prevKey, {
              showBottomPanel: s.showBottomPanel,
              bottomTerminals: s.bottomTerminals,
              activeBottomTermId: s.activeBottomTermId,
            })
          : s.bottomTerminalBySession;
      const restoredBottomTerminal =
        prevKey !== nextKey
          ? savedBottomTerminalBySession[nextKey] || EMPTY_BOTTOM_TERMINAL_STATE
          : {
              showBottomPanel: s.showBottomPanel,
              bottomTerminals: s.bottomTerminals,
              activeBottomTermId: s.activeBottomTermId,
            };
      const restoredDraft = wireTextToComposerDisplay(readPersistedComposerDraft(sessionId), s.sessions);
      return {
        mainView: preserveView ? s.mainView : 'workspace',
        activeSessionId: sessionId,
        composerText: restoredDraft.text,
        composerSessionRefs: restoredDraft.refMap,
        composerAttachments: s.composerAttachmentsBySession[nextKey] || [],
        composerFileAttachments: s.composerFileAttachmentsBySession[nextKey] || [],
        editingMessage: s.editingMessage?.sessionId === sessionId ? s.editingMessage : null,
        selectedProviderId: resolvedBefore.providerId,
        selectedModelId: resolvedBefore.modelId,
        thinkingEffort: nextEffort,
        permissionMode: nextPerm,
        sidePaneBySession: pruneSidePaneCache(savedSidePaneBySession, nextKey),
        sidePaneVisible: finalSidePane.sidePaneVisible,
        rightTabs: finalSidePane.rightTabs,
        activeRightTabId: finalSidePane.activeRightTabId,
        bottomTerminalBySession: savedBottomTerminalBySession,
        showBottomPanel: restoredBottomTerminal.showBottomPanel,
        bottomTerminals: restoredBottomTerminal.bottomTerminals,
        activeBottomTermId: restoredBottomTerminal.activeBottomTermId,
        ...(nextUnread !== s.unreadSessionIds ? { unreadSessionIds: nextUnread } : {}),
      };
    });
    const [evs, tels] = opts?.preloaded
      ? opts.preloaded
      : await Promise.all([
          apiFetch<RawSessionEventRow[]>(
            `/api/v1/sessions/${sessionId}/events?limit=${INITIAL_SESSION_EVENTS_LIMIT}`,
          ).catch(() => []),
          apiFetch<TurnTelemetry[]>(`/api/v1/sessions/${sessionId}/telemetry`).catch(() => []),
        ]);
    const meta =
      get().sessions.find((s) => s.id === sessionId) ||
      Object.values(get().childSessionsByParent)
        .flat()
        .find((s) => s.id === sessionId);
    const runnerId = meta?.runner_id || get().selectedRunnerId;
    const prevStream = get().streams[sessionId];
    let st = applySessionEvents(emptyStreamState(), runnerId, evs || []);
    const firstSeq = (evs || []).length > 0 ? evs[0].seq : 0;
    st = {
      ...st,
      firstSeq,
      hasMoreHistory: firstSeq > 1 && (evs || []).length >= INITIAL_SESSION_EVENTS_LIMIT,
      loadingOlderHistory: false,
    };
    // A tail-only event page can miss the original agent_start, so replay reports
    // running=false for long active sessions; the Server's session status wins.
    if (meta?.status === 'running' && !st.running) {
      st = { ...st, running: true };
    }
    // If server metadata marks session as idle (e.g., forked or completed historical session),
    // ensure no trailing item or dangling tool call stays stuck in streaming/running state (which also blocks Shiki highlight!).
    if (
      meta &&
      meta.status !== 'running' &&
      (st.running || st.items.some((it) => it.streaming || it.toolCalls.some((tc) => tc.status === 'running')))
    ) {
      st = {
        ...st,
        running: false,
        runStartedAt: undefined,
        items: sealRunningItems(st.items),
      };
    } else if (st.running) {
      // Preserve earliest known start time across session switches if replay lacked created_at
      if (prevStream?.running && prevStream.runStartedAt && (!st.runStartedAt || prevStream.runStartedAt < st.runStartedAt)) {
        st = { ...st, runStartedAt: prevStream.runStartedAt };
      } else if (!st.runStartedAt) {
        const fallbackTs = meta?.last_active_at
          ? meta.last_active_at < 1e12
            ? meta.last_active_at * 1000
            : meta.last_active_at
          : Date.now();
        st = { ...st, runStartedAt: fallbackTs };
      }
    }
    if (tels && tels.length > 0) {
      const sortedTels = tels.slice().sort((a, b) => (a.recorded_at || 0) - (b.recorded_at || 0));
      const latestFromTels = sortedTels[sortedTels.length - 1];
      const keepSyntheticCompaction =
        st.latestTelemetry?.id?.startsWith('cmp_') &&
        (latestFromTels.recorded_at || 0) <= (st.latestTelemetry.recorded_at || 0);
      if (keepSyntheticCompaction && st.latestTelemetry) {
        const hasNonMsg = st.latestTelemetry.breakdown?.some((b) => b.category !== 'messages');
        if (!hasNonMsg && latestFromTels.breakdown?.some((b) => b.category !== 'messages')) {
          const inlineMsg = st.latestTelemetry.breakdown?.find((b) => b.category === 'messages')?.inline_content;
          st.latestTelemetry = mergeCompactedTelemetry(latestFromTels, st.latestTelemetry.total_context_tokens, {
            id: st.latestTelemetry.id,
            sessionId,
            turnIdx: st.latestTelemetry.turn_idx,
            runnerId,
            recordedAtSec: st.latestTelemetry.recorded_at,
            inlineMessages: inlineMsg,
          });
        }
      } else if (!st.latestTelemetry || (latestFromTels.recorded_at || 0) >= (st.latestTelemetry.recorded_at || 0)) {
        st.latestTelemetry = latestFromTels;
      }
      if (sortedTels.length >= st.turnTelemetries.length) {
        st.turnTelemetries = sortedTels;
      }
    }
    const pendingPrompt = readPendingUserPrompts()[sessionId];
    if (pendingPrompt) {
      const targetText = pendingPrompt.text.trim();
      const alreadyConfirmed = st.items.some(
        (it) => it.role === 'user' && it.text.trim() === targetText,
      );
      if (alreadyConfirmed) {
        clearPendingUserPrompt(sessionId);
      } else {
        st = appendOptimisticUserPrompt(st, pendingPrompt.text);
        if (meta && meta.status !== 'running') {
          st = { ...st, running: false, runStartedAt: undefined };
        }
      }
    }
    set((s) => {
      const bound = s.sessionModels[sessionId];
      const latestMeta = s.sessions.find((it) => it.id === sessionId);
      const resolvedModel = resolveCatalogModel(
        s.models,
        latestMeta?.provider_id || bound?.providerId,
        latestMeta?.model_id || bound?.modelId,
      );
      const latestCatalog = isACP(resolvedModel.providerId)
        ? acpCatalog(s.acpAgents, latestMeta?.runner_id || s.selectedRunnerId).models
        : s.models;
      const latestModelMeta = latestCatalog.find(
        (m) => m.provider_id === resolvedModel.providerId && m.id === resolvedModel.modelId,
      );
      const resolvedEffort = resolveSessionEffort(
        sessionId,
        s.sessionEfforts,
        latestMeta,
        resolveModelEffort(
          s.modelEfforts,
          resolvedModel.providerId,
          resolvedModel.modelId,
          latestModelMeta,
          DEFAULT_NEW_SESSION_EFFORT,
        ),
      );
      const resolvedPerm = resolveSessionPermissionMode(latestMeta, s.permissionMode);
      return {
        selectedRunnerId: runnerId || s.selectedRunnerId,
        selectedWorkspacePath: latestMeta?.workspace_path || s.selectedWorkspacePath,
        ...(s.activeSessionId === sessionId
          ? {
              selectedProviderId: resolvedModel.providerId,
              selectedModelId: resolvedModel.modelId,
              thinkingEffort: resolvedEffort,
              permissionMode: resolvedPerm,
            }
          : {}),
        streams: pruneSessionStreams(
          { ...s.streams, [sessionId]: st },
          s.activeSessionId || sessionId,
          MAX_CACHED_SESSION_STREAMS,
          openSubagentChildSessionIds(s),
        ),
      };
    });
    if (get().wsConnected && sessionSubscriptionIds(get()).has(sessionId)) {
      wsClient.sendEnvelope('client.subscribe', { session_id: sessionId, last_seen_seq: st.lastSeq });
    }
    void get().refreshGitSummary(false);
  },

  loadOlderEvents: async (sessionId) => {
    const current = get().streams[sessionId];
    if (!current || !current.hasMoreHistory || current.loadingOlderHistory || !current.firstSeq || current.firstSeq <= 1) {
      return;
    }
    const beforeSeq = current.firstSeq;
    set((s) => {
      const cur = s.streams[sessionId];
      if (!cur) return {};
      return {
        streams: {
          ...s.streams,
          [sessionId]: { ...cur, loadingOlderHistory: true },
        },
      };
    });
    const olderEvs = await apiFetch<RawSessionEventRow[]>(
      `/api/v1/sessions/${sessionId}/events?before_seq=${beforeSeq}&limit=${OLDER_SESSION_EVENTS_LIMIT}`,
    ).catch(() => []);
    const meta =
      get().sessions.find((s) => s.id === sessionId) ||
      Object.values(get().childSessionsByParent)
        .flat()
        .find((s) => s.id === sessionId);
    const runnerId = meta?.runner_id || get().selectedRunnerId;
    const olderState = applySessionEvents(emptyStreamState(), runnerId, olderEvs || []);
    const sealedOlderItems = sealRunningItems(olderState.items);
    const newFirstSeq = (olderEvs || []).length > 0 ? olderEvs[0].seq : beforeSeq;
    const hasMore = newFirstSeq > 1 && (olderEvs || []).length >= OLDER_SESSION_EVENTS_LIMIT;
    set((s) => {
      const latest = s.streams[sessionId];
      if (!latest) return {};
      return {
        streams: {
          ...s.streams,
          [sessionId]: {
            ...latest,
            firstSeq: newFirstSeq,
            hasMoreHistory: hasMore,
            loadingOlderHistory: false,
            items: [...sealedOlderItems, ...latest.items],
          },
        },
      };
    });
  },

  startNewSession: (runnerId, workspacePath) => {
    persistActiveSessionId('');
    persistViewState('workspace', get().settingsSection);
    set((s) => {
      const nextRunnerId = runnerId || s.selectedRunnerId;
      const activeSessObj = s.activeSessionId ? s.sessions.find((it) => it.id === s.activeSessionId) : undefined;
      const nextRunnerObj = s.runners.find((r) => r.id === nextRunnerId);
      const rawNextWorkspace =
        workspacePath !== undefined
          ? workspacePath
          : activeSessObj?.project_path || s.selectedWorkspacePath;
      const canonicalNextWorkspace =
        resolveCanonicalProjectPath(rawNextWorkspace, nextRunnerId, {
          worktrees: s.worktrees,
          sessions: s.sessions,
        }) ||
        nextRunnerObj?.workspace_default ||
        '';
      const resolvedDraft = resolveScopedDraftModel({
        runnerId: nextRunnerId,
        workspacePath: canonicalNextWorkspace,
        draftModelsByScope: s.draftModelsByScope,
        fallbackProviderId: s.draftProviderId,
        fallbackModelId: s.draftModelId,
        providers: s.providers,
        models: s.models,
        acpAgents: s.acpAgents,
        hiddenModelKeys: s.hiddenModelKeys,
      });
      const prevKey = composerDraftKey(s.activeSessionId);
      const nextKey = composerDraftKey('');
      const savedSidePaneBySession =
        prevKey !== nextKey
          ? {
              ...s.sidePaneBySession,
              [prevKey]: {
                sidePaneVisible: s.sidePaneVisible,
                rightTabs: s.rightTabs,
                activeRightTabId: s.activeRightTabId,
              },
            }
          : s.sidePaneBySession;
      const restoredSidePane =
        prevKey !== nextKey
          ? savedSidePaneBySession[nextKey] || { sidePaneVisible: false, rightTabs: [], activeRightTabId: '' }
          : { sidePaneVisible: s.sidePaneVisible, rightTabs: s.rightTabs, activeRightTabId: s.activeRightTabId };
      const activeWasComputer =
        prevKey !== nextKey &&
        s.sidePaneVisible &&
        nextRunnerId === s.selectedRunnerId &&
        s.rightTabs.some((t) => t.id === s.activeRightTabId && t.kind === 'computer');
      const finalSidePane = activeWasComputer
        ? (() => {
            const existingComp = restoredSidePane.rightTabs.find((t) => t.kind === 'computer');
            const prevComp = s.rightTabs.find((t) => t.kind === 'computer')!;
            const mergedTabs = existingComp ? restoredSidePane.rightTabs : [...restoredSidePane.rightTabs, prevComp];
            return {
              sidePaneVisible: true,
              rightTabs: mergedTabs,
              activeRightTabId: existingComp ? existingComp.id : prevComp.id,
            };
          })()
        : restoredSidePane;
      const savedBottomTerminalBySession =
        prevKey !== nextKey
          ? saveBottomTerminalForSession(s.bottomTerminalBySession, prevKey, {
              showBottomPanel: s.showBottomPanel,
              bottomTerminals: s.bottomTerminals,
              activeBottomTermId: s.activeBottomTermId,
            })
          : s.bottomTerminalBySession;
      const restoredBottomTerminal =
        prevKey !== nextKey
          ? savedBottomTerminalBySession[nextKey] || EMPTY_BOTTOM_TERMINAL_STATE
          : {
              showBottomPanel: s.showBottomPanel,
              bottomTerminals: s.bottomTerminals,
              activeBottomTermId: s.activeBottomTermId,
            };
      const restoredDraft = wireTextToComposerDisplay(readPersistedComposerDraft(''), s.sessions);
      const draftModelCatalog = isACP(resolvedDraft.providerId)
        ? acpCatalog(s.acpAgents, runnerId || s.selectedRunnerId).models
        : s.models;
      const draftModelMeta = draftModelCatalog.find(
        (m) => m.provider_id === resolvedDraft.providerId && m.id === resolvedDraft.modelId,
      );
      const nextDraftEffort = resolveModelEffort(
        s.modelEfforts,
        resolvedDraft.providerId,
        resolvedDraft.modelId,
        draftModelMeta,
        s.draftThinkingEffort,
      );
      const nextAcpMode =
        resolvedDraft.providerId !== s.selectedProviderId &&
        (isACP(resolvedDraft.providerId) || isACP(s.selectedProviderId))
          ? ''
          : s.acpMode;
      return {
        mainView: 'workspace',
        activeSessionId: '',
        composerText: restoredDraft.text,
        composerSessionRefs: restoredDraft.refMap,
        composerAttachments: s.composerAttachmentsBySession[nextKey] || [],
        composerFileAttachments: s.composerFileAttachmentsBySession[nextKey] || [],
        editingMessage: null,
  forkingSessionId: '',
  archivingSessionIds: {},
  aiRenamingSessionIds: {},
        selectedRunnerId: nextRunnerId,
        selectedWorkspacePath: canonicalNextWorkspace,
        draftWorktreeMode: 'local',
        draftWorktreeId: '',
        draftWorktreeName: '',
        draftWorktreeBaseRef: '',
        draftWorktreeCarryDirty: false,
        draftProviderId: s.draftProviderId || resolvedDraft.providerId,
        draftModelId: s.draftModelId || resolvedDraft.modelId,
        selectedProviderId: resolvedDraft.providerId,
        selectedModelId: resolvedDraft.modelId,
        thinkingEffort: nextDraftEffort,
        acpMode: nextAcpMode,
        permissionMode: s.defaultPermissionMode,
        sidePaneBySession: pruneSidePaneCache(savedSidePaneBySession, nextKey),
        sidePaneVisible: finalSidePane.sidePaneVisible,
        rightTabs: finalSidePane.rightTabs,
        activeRightTabId: finalSidePane.activeRightTabId,
        bottomTerminalBySession: savedBottomTerminalBySession,
        showBottomPanel: restoredBottomTerminal.showBottomPanel,
        bottomTerminals: restoredBottomTerminal.bottomTerminals,
        activeBottomTermId: restoredBottomTerminal.activeBottomTermId,
      };
    });
  },

  startNewSessionWithModel: (providerId, modelId) => {
    get().startNewSession();
    get().setSelectedModel(providerId, modelId);
  },

  togglePinRecentModel: (providerId, modelId) => {
    const cur = get();
    const nextRecent = togglePinnedRecentModel(cur.recentModels, providerId, modelId);
    persistRecentModels(nextRecent);
    const nextPrefs = { ...cur.preferences, recent_models: nextRecent };
    set({ recentModels: nextRecent, preferences: nextPrefs });
    void apiFetch('/api/v1/preferences', {
      method: 'PUT',
      body: JSON.stringify(nextPrefs),
    }).catch(() => {});
  },

  renameSession: async (sessionId, newTitle) => {
    await apiFetch(`/api/v1/sessions/${sessionId}`, {
      method: 'PUT',
      body: JSON.stringify({ title: newTitle }),
    });
    set((s) => {
      const nextSessions = s.sessions.map((it) => (it.id === sessionId ? { ...it, title: newTitle } : it));
      let nextChildren = s.childSessionsByParent;
      for (const [pid, list] of Object.entries(s.childSessionsByParent)) {
        if (list.some((it) => it.id === sessionId)) {
          if (nextChildren === s.childSessionsByParent) nextChildren = { ...s.childSessionsByParent };
          nextChildren[pid] = list.map((it) => (it.id === sessionId ? { ...it, title: newTitle } : it));
        }
      }
      return { sessions: nextSessions, childSessionsByParent: nextChildren };
    });
  },

  aiRenameSession: async (sessionId) => {
    const sid = (sessionId || '').trim();
    if (!sid) return { error: 'session id is required' };
    if (get().aiRenamingSessionIds[sid]) return {};
    set((s) => ({
      aiRenamingSessionIds: { ...s.aiRenamingSessionIds, [sid]: true },
    }));
    try {
      const res = await apiFetch<{ session_id?: string; title?: string }>(
        `/api/v1/sessions/${encodeURIComponent(sid)}/ai-rename`,
        { method: 'POST', body: JSON.stringify({}) },
      );
      const nextTitle = (res?.title || '').trim();
      if (nextTitle) {
        set((s) => {
          const nextSessions = s.sessions.map((it) => (it.id === sid ? { ...it, title: nextTitle } : it));
          let nextChildren = s.childSessionsByParent;
          for (const [pid, list] of Object.entries(s.childSessionsByParent)) {
            if (list.some((it) => it.id === sid)) {
              if (nextChildren === s.childSessionsByParent) nextChildren = { ...s.childSessionsByParent };
              nextChildren[pid] = list.map((it) => (it.id === sid ? { ...it, title: nextTitle } : it));
            }
          }
          return { sessions: nextSessions, childSessionsByParent: nextChildren };
        });
      }
      return { title: nextTitle || undefined };
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      get().pushNotificationToast({
        kind: 'task_completed',
        sessionId: sid,
        title: formatMsg(get().locale, 'taskList.aiRenameFailed'),
        body: msg,
      });
      return { error: msg };
    } finally {
      set((s) => {
        const next = { ...s.aiRenamingSessionIds };
        delete next[sid];
        return { aiRenamingSessionIds: next };
      });
    }
  },

  detachSession: async (sessionId) => {
    try {
      const res = await apiFetch<{ ok?: boolean; session?: SessionRecord }>(
        `/api/v1/sessions/${encodeURIComponent(sessionId)}/detach`,
        { method: 'POST' },
      );
      if (res?.session?.id) {
        const detached = res.session;
        set((s) => ({
          sessions: s.sessions.map((it) => (it.id === detached.id ? { ...it, ...detached } : it)),
        }));
      } else {
        await get().refreshSessions();
      }
      return res?.session || null;
    } catch {
      return null;
    }
  },

  renameRunner: async (runnerId, name) => {
    const trimmed = name.trim();
    if (!trimmed) {
      throw new Error('Runner name is required');
    }
    const updated = await apiFetch<RunnerRecord>(`/api/v1/runners/${encodeURIComponent(runnerId)}`, {
      method: 'PATCH',
      body: JSON.stringify({ name: trimmed }),
    });
    set((s) => ({
      runners: s.runners.map((r) => (r.id === runnerId ? { ...r, ...updated, name: updated.name || trimmed } : r)),
    }));
  },

  deleteSession: async (sessionId) => {
    const before = get();
    const doomedKey = composerDraftKey(sessionId);
    const doomedTerminals =
      before.activeSessionId === sessionId
        ? before.bottomTerminals
        : before.bottomTerminalBySession[doomedKey]?.bottomTerminals || [];
    for (const term of doomedTerminals) {
      if (term.ptyId) {
        wsClient.sendEnvelope('pty.close', { pty_id: term.ptyId }, { runner_id: term.runnerId || before.selectedRunnerId });
      }
    }
    await apiFetch(`/api/v1/sessions/${sessionId}`, { method: 'DELETE' });
    persistComposerDraft(sessionId, '');
    set((s) => {
      const updates: Partial<AppState> = {};
      updates.sessions = s.sessions.filter((it) => it.id !== sessionId);
      if (Object.prototype.hasOwnProperty.call(s.childSessionsByParent, sessionId)) {
        const nextChildren = { ...s.childSessionsByParent };
        delete nextChildren[sessionId];
        updates.childSessionsByParent = nextChildren;
      }
      if (Object.prototype.hasOwnProperty.call(s.streams, sessionId)) {
        const nextStreams = { ...s.streams };
        delete nextStreams[sessionId];
        updates.streams = nextStreams;
      }
      const nextAttachMap = { ...s.composerAttachmentsBySession };
      delete nextAttachMap[doomedKey];
      const nextFileAttachMap = { ...s.composerFileAttachmentsBySession };
      delete nextFileAttachMap[doomedKey];
      const nextBottomMap = { ...s.bottomTerminalBySession };
      delete nextBottomMap[doomedKey];
      updates.bottomTerminalBySession = nextBottomMap;
      if (s.activeSessionId === sessionId) {
        persistActiveSessionId('');
        const restoredDraft = wireTextToComposerDisplay(readPersistedComposerDraft(''), updates.sessions);
        const restoredBottom = nextBottomMap[COMPOSER_DRAFT_NEW_KEY] || EMPTY_BOTTOM_TERMINAL_STATE;
        updates.activeSessionId = '';
        updates.composerText = restoredDraft.text;
        updates.composerSessionRefs = restoredDraft.refMap;
        updates.composerAttachments = nextAttachMap[composerDraftKey('')] || [];
        updates.composerFileAttachments = nextFileAttachMap[composerDraftKey('')] || [];
        updates.showBottomPanel = restoredBottom.showBottomPanel;
        updates.bottomTerminals = restoredBottom.bottomTerminals;
        updates.activeBottomTermId = restoredBottom.activeBottomTermId;
      }
      updates.composerAttachmentsBySession = nextAttachMap;
      updates.composerFileAttachmentsBySession = nextFileAttachMap;
      if (s.unreadSessionIds[sessionId]) {
        const nextUnread = { ...s.unreadSessionIds };
        delete nextUnread[sessionId];
        persistUnreadSessions(nextUnread);
        updates.unreadSessionIds = nextUnread;
      }
      if (Object.prototype.hasOwnProperty.call(s.sessionEfforts, sessionId)) {
        const nextEfforts = { ...s.sessionEfforts };
        delete nextEfforts[sessionId];
        persistSessionEfforts(nextEfforts);
        updates.sessionEfforts = nextEfforts;
      }
      return updates;
    });
  },

  forkSession: async (sessionId, opts) => {
    if (!sessionId || get().forkingSessionId) return null;
    set({ forkingSessionId: sessionId });
    try {
      const res = await apiFetch<{ session?: SessionRecord; copied_events?: number }>(
        `/api/v1/sessions/${encodeURIComponent(sessionId)}/fork`,
        {
          method: 'POST',
          body: JSON.stringify({
            up_to_seq: opts?.upToSeq || 0,
            before_seq: opts?.beforeSeq || 0,
            title: opts?.title || '',
          }),
        },
      );
      const forked = res?.session;
      if (!forked?.id) return null;
      set((s) => ({
        sessions: [forked, ...s.sessions.filter((it) => it.id !== forked.id)],
      }));
      const copiedCount = res?.copied_events ?? -1;
      let preloaded: [RawSessionEventRow[], TurnTelemetry[]] | undefined;
      if (copiedCount === 0) {
        preloaded = [[], []];
      } else {
        // Freshly forked sessions have no turn_telemetry yet; fetch only the event page.
        const evs = await apiFetch<RawSessionEventRow[]>(
          `/api/v1/sessions/${encodeURIComponent(forked.id)}/events?limit=${INITIAL_SESSION_EVENTS_LIMIT}`,
        ).catch(() => []);
        preloaded = [evs || [], []];
      }
      await get().selectSession(forked.id, { preloaded });
      if (opts?.prefillText !== undefined) {
        const converted = wireTextToComposerDisplay(opts.prefillText, get().sessions);
        persistComposerDraft(forked.id, opts.prefillText);
        set((s) => ({
          composerText: converted.text,
          composerSessionRefs: { ...s.composerSessionRefs, ...converted.refMap },
        }));
      }
      return forked.id;
    } finally {
      set((s) => (s.forkingSessionId === sessionId ? { forkingSessionId: '' } : {}));
    }
  },

  editAndResendMessage: async (sessionId, fromSeq, newText) => {
    const trimmed = newText.trim();
    if (!sessionId || !trimmed) return;
    if (isSessionRunnerOffline(get(), sessionId)) return;
    if (fromSeq > 0) {
      try {
        await apiFetch(`/api/v1/sessions/${encodeURIComponent(sessionId)}/truncate`, {
          method: 'POST',
          body: JSON.stringify({ from_seq: fromSeq }),
        });
      } catch {
        // Fallback: still reload session state
      }
      await get().selectSession(sessionId);
    }
    get().sendPromptOrSteer(trimmed, 'follow_up');
  },

  deleteMessageFromSeq: async (sessionId, fromSeq) => {
    if (!sessionId || fromSeq <= 0) return;
    try {
      await apiFetch(`/api/v1/sessions/${encodeURIComponent(sessionId)}/truncate`, {
        method: 'POST',
        body: JSON.stringify({ from_seq: fromSeq }),
      });
    } catch {
      // Fallback: reload session state to stay consistent with server
    }
    if (get().editingMessage?.sessionId === sessionId) {
      set({ editingMessage: null });
    }
    await get().selectSession(sessionId);
  },

  sendPromptOrSteer: (overrideText, mode = 'follow_up', overrideAttachments, overrideFiles) => {
    const s = get();
    if (isSessionRunnerOffline(s, s.activeSessionId)) return;
    const rawText = (overrideText ?? s.composerText).trim();
    const text = composerDisplayToWireText(rawText, s.composerSessionRefs, s.sessions).trim();
    if (
      overrideText === undefined &&
      s.editingMessage &&
      s.editingMessage.sessionId === s.activeSessionId
    ) {
      const { sessionId: editSid, seq: editSeq } = s.editingMessage;
      set({ editingMessage: null, composerText: '', composerSessionRefs: {} });
      persistComposerDraft(editSid, '');
      if (text) {
        void get().editAndResendMessage(editSid, editSeq, text);
      }
      return;
    }
    const attachments =
      overrideAttachments !== undefined
        ? overrideAttachments
        : overrideText === undefined
          ? s.composerAttachments
          : [];
    const fileAttachments = (
      overrideFiles !== undefined
        ? overrideFiles
        : overrideText === undefined
          ? s.composerFileAttachments
          : []
    ).filter((f) => f.status === 'done' && Boolean((f.absPath || f.relPath || '').trim()));
    const activeModel = (isACP(s.selectedProviderId) ? acpCatalog(s.acpAgents, s.selectedRunnerId).models : s.models).find(
      (m) => m.provider_id === s.selectedProviderId && m.id === s.selectedModelId,
    );
    if ((!text && attachments.length === 0 && fileAttachments.length === 0) || !s.selectedRunnerId || !activeModel) return;

    const wasDraft = !s.activeSessionId;
    let sessionId = s.activeSessionId;
    const currentStream = sessionId ? s.streams[sessionId] : undefined;

    // Validate the model and runner before leaving plan mode. Approval is never queued.
    const isApprovePlan = mode === 'approve_plan' || mode === 'approve_plan_full';
    if (isApprovePlan && (!sessionId || currentStream?.running || s.permissionMode !== 'plan')) return;

    if (sessionId && currentStream?.running) {
      if (mode === 'steer') {
        const sessObj = s.sessions.find((it) => it.id === sessionId);
        const targetRunnerId = sessObj?.runner_id || s.selectedRunnerId;
        const steerImages = attachmentsToWireImages(attachments);
        const steerText = formatPromptWithAttachedFiles(text, fileAttachments);
        const steerPayload = {
          text: steerText,
          images: steerImages,
          provider_id: activeModel.provider_id,
          model_id: activeModel.id,
          thinking_effort: resolveEffectiveEffort(activeModel, s.thinkingEffort),
          permission_mode: isACP(s.selectedProviderId) ? 'interactive' : s.permissionMode,
          acp_mode: isACP(s.selectedProviderId)
            ? resolveCurrentAcpMode(s, s.selectedProviderId, sessionId, targetRunnerId) || undefined
            : undefined,
          workspace_path: sessObj?.workspace_path || s.selectedWorkspacePath || '',
        };
        set((prev) => ({
          streams: {
            ...prev.streams,
            [sessionId]: appendOptimisticUserPrompt(prev.streams[sessionId], steerText, steerImages),
          },
        }));
        if (wsClient.connected) {
          wsClient.sendEnvelope('session.steer', steerPayload, {
            session_id: sessionId,
            runner_id: targetRunnerId,
          });
        } else {
          void apiFetch(`/api/v1/sessions/${encodeURIComponent(sessionId)}/steer`, {
            method: 'POST',
            body: JSON.stringify(steerPayload),
          }).catch(() => {});
        }
      } else {
        const entry: QueuedFollowUp = {
          id: `fu_${crypto.randomUUID().slice(0, 8)}`,
          text,
          attachments: attachments.length > 0 ? attachments.slice() : undefined,
          files: fileAttachments.length > 0 ? fileAttachments.slice() : undefined,
          createdAt: Date.now(),
        };
        set((prev) => {
          const nextQueues = {
            ...prev.followUpQueues,
            [sessionId]: [...(prev.followUpQueues[sessionId] || []), entry],
          };
          persistFollowUpQueues(nextQueues);
          return { followUpQueues: nextQueues };
        });
      }
      if (overrideText === undefined) {
        persistComposerDraft(sessionId, '');
        set((prev) => {
          const nextMap = { ...prev.composerAttachmentsBySession };
          delete nextMap[composerDraftKey(sessionId)];
          const nextFileMap = { ...prev.composerFileAttachmentsBySession };
          delete nextFileMap[composerDraftKey(sessionId)];
          return {
            composerText: '',
            composerSessionRefs: {},
            composerAttachments: [],
            composerAttachmentsBySession: nextMap,
            composerFileAttachments: [],
            composerFileAttachmentsBySession: nextFileMap,
          };
        });
      }
      return;
    }

    let effectivePermMode =
      mode === 'approve_plan_full' && !isACP(s.selectedProviderId)
        ? ('full_access' as const)
        : mode === 'approve_plan' || isACP(s.selectedProviderId)
          ? ('interactive' as const)
          : s.permissionMode;
    const effectiveAcpMode = isACP(s.selectedProviderId)
      ? resolveCurrentAcpMode(s, s.selectedProviderId, sessionId)
      : '';
    let basePromptText = text;
    if (!isACP(s.selectedProviderId) && /^\/plan(?:\s+|$)/i.test(text)) {
      effectivePermMode = 'plan';
      basePromptText = text.replace(/^\/plan\s*/i, '').trim() || text;
    }
    const promptText = formatPromptWithAttachedFiles(basePromptText, fileAttachments);

    const effectiveThinkingEffort = resolveEffectiveEffort(activeModel, s.thinkingEffort);
    const storedEffort = encodeStoredEffort(effectiveThinkingEffort);

    if (!sessionId && s.draftWorktreeMode === 'worktree' && !s.draftWorktreeId) {
      if (s.draftWorktreeCreating) return;
      const runnerObj = s.runners.find((r) => r.id === s.selectedRunnerId);
      const baseRepoPath = s.selectedWorkspacePath || runnerObj?.workspace_default || '';
      if (baseRepoPath) {
        set({ draftWorktreeCreating: true });
        void get()
          .createWorktree({
            runner_id: s.selectedRunnerId,
            repo_path: baseRepoPath,
            name: s.draftWorktreeName.trim() || undefined,
            base_ref: s.draftWorktreeBaseRef.trim() || undefined,
            branch_mode: s.draftWorktreeBranchMode || undefined,
            carry_dirty: s.draftWorktreeCarryDirty,
          })
          .then((wt) => {
            set({
              draftWorktreeCreating: false,
              draftWorktreeId: wt.id,
              selectedWorkspacePath: wt.worktree_path,
            });
            get().sendPromptOrSteer(overrideText, mode, overrideAttachments, overrideFiles);
          })
          .catch(() => {
            set({ draftWorktreeCreating: false });
          });
        return;
      }
    }

    let boundWorktreeId = '';
    let boundProjectPath = '';
    let effectiveWorkspacePath = s.selectedWorkspacePath || '';

    if (!sessionId) {
      sessionId = `sess_${crypto.randomUUID()}`;
      persistActiveSessionId(sessionId);
      persistViewState('workspace', s.settingsSection);
      persistDraftModel(activeModel.provider_id, activeModel.id);
      safeStorageSet(DRAFT_EFFORT_STORAGE_KEY, encodeStoredEffort(s.thinkingEffort));
      const nowMs = Date.now();
      const runnerObj = s.runners.find((r) => r.id === s.selectedRunnerId);
      effectiveWorkspacePath = s.selectedWorkspacePath || runnerObj?.workspace_default || '';
      if (s.draftWorktreeMode === 'worktree' && s.draftWorktreeId) {
        const wtObj = s.worktrees.find((w) => w.id === s.draftWorktreeId);
        if (wtObj) {
          boundWorktreeId = wtObj.id;
          boundProjectPath = wtObj.repo_root_path;
          effectiveWorkspacePath = wtObj.worktree_path;
        }
      }
      const canonicalScopeWs =
        boundProjectPath ||
        resolveCanonicalProjectPath(effectiveWorkspacePath, s.selectedRunnerId, {
          worktrees: s.worktrees,
          sessions: s.sessions,
        }) ||
        effectiveWorkspacePath;
      const nextScopedDrafts = recordScopedDraftModel(
        s.draftModelsByScope,
        s.selectedRunnerId,
        canonicalScopeWs,
        activeModel.provider_id,
        activeModel.id,
      );
      const nextRecentDraft = recordRecentModel(s.recentModels, activeModel.provider_id, activeModel.id, nowMs);
      if (nextRecentDraft !== s.recentModels) persistRecentModels(nextRecentDraft);
      let nextPrefsForScope = s.preferences;
      if (nextScopedDrafts !== s.draftModelsByScope || nextRecentDraft !== s.recentModels) {
        if (nextScopedDrafts !== s.draftModelsByScope) persistDraftModelsByScope(nextScopedDrafts);
        nextPrefsForScope = {
          ...s.preferences,
          ...(nextScopedDrafts !== s.draftModelsByScope ? { draft_models_by_scope: nextScopedDrafts } : {}),
          ...(nextRecentDraft !== s.recentModels ? { recent_models: nextRecentDraft } : {}),
        };
        void apiFetch('/api/v1/preferences', {
          method: 'PUT',
          body: JSON.stringify(nextPrefsForScope),
        }).catch(() => {});
      }
      const optimisticTitle =
        (basePromptText || text || fileAttachments[0]?.name || attachments[0]?.name || 'New task')
          .replace(/\s+/g, ' ')
          .trim()
          .slice(0, 60);
      const optimisticSession: SessionRecord = {
        id: sessionId,
        runner_id: s.selectedRunnerId,
        depth: 0,
        title: optimisticTitle,
        workspace_path: effectiveWorkspacePath,
        worktree_id: boundWorktreeId || undefined,
        project_path: boundProjectPath || undefined,
        agent_profile_slug: 'main',
        model_id: activeModel.id,
        provider_id: activeModel.provider_id,
        thinking_effort: storedEffort,
        permission_mode: effectivePermMode,
        acp_mode: effectiveAcpMode || undefined,
        status: 'running',
        latest_context_tokens: 0,
        context_window_limit: activeModel.context_window || 128000,
        created_at: nowMs,
        updated_at: nowMs,
        last_active_at: nowMs,
      };
      let nextPrePlanDraft = s.prePlanPermissionModes;
      if (effectivePermMode === 'plan') {
        const prevDraftMode =
          s.permissionMode === 'full_access' || s.permissionMode === 'interactive'
            ? s.permissionMode
            : s.prePlanPermissionModes[PRE_PLAN_DRAFT_KEY] ||
              (s.defaultPermissionMode === 'full_access' ? 'full_access' : undefined);
        nextPrePlanDraft = recordPrePlanMode(nextPrePlanDraft, sessionId, prevDraftMode);
        if (nextPrePlanDraft !== s.prePlanPermissionModes) persistPrePlanModes(nextPrePlanDraft);
      }
      set((prev) => {
        const nextEfforts = { ...prev.sessionEfforts, [sessionId]: s.thinkingEffort };
        persistSessionEfforts(nextEfforts);
        let nextBottomMap = prev.bottomTerminalBySession;
        if (Object.prototype.hasOwnProperty.call(prev.bottomTerminalBySession, COMPOSER_DRAFT_NEW_KEY)) {
          nextBottomMap = { ...prev.bottomTerminalBySession };
          delete nextBottomMap[COMPOSER_DRAFT_NEW_KEY];
        }
        return {
          mainView: 'workspace',
          activeSessionId: sessionId,
          selectedWorkspacePath: effectiveWorkspacePath,
          draftWorktreeMode: 'local',
          draftWorktreeId: '',
          draftWorktreeName: '',
          draftWorktreeBaseRef: '',
          draftWorktreeCarryDirty: false,
          permissionMode: effectivePermMode,
          ...(nextPrePlanDraft !== s.prePlanPermissionModes ? { prePlanPermissionModes: nextPrePlanDraft } : {}),
          acpMode: effectiveAcpMode || s.acpMode,
          draftProviderId: activeModel.provider_id,
          draftModelId: activeModel.id,
          draftModelsByScope: nextScopedDrafts,
          recentModels: nextRecentDraft,
          preferences: nextPrefsForScope,
          draftThinkingEffort: s.thinkingEffort,
          sessions: [optimisticSession, ...prev.sessions.filter((it) => it.id !== sessionId)],
          sessionModels: {
            ...prev.sessionModels,
            [sessionId]: { providerId: activeModel.provider_id, modelId: activeModel.id },
          },
          sessionEfforts: nextEfforts,
          streams: { ...prev.streams, [sessionId]: emptyStreamState() },
          ...(nextBottomMap !== prev.bottomTerminalBySession ? { bottomTerminalBySession: nextBottomMap } : {}),
        };
      });
    } else {
      const existingSess = s.sessions.find((it) => it.id === sessionId);
      if (existingSess) {
        boundWorktreeId = existingSess.worktree_id || '';
        boundProjectPath = existingSess.project_path || '';
        effectiveWorkspacePath = existingSess.workspace_path || effectiveWorkspacePath;
      }
      const nowMs = Date.now();
      const nextRecentExisting = recordRecentModel(s.recentModels, activeModel.provider_id, activeModel.id, nowMs);
      let nextPrefsExisting = s.preferences;
      if (nextRecentExisting !== s.recentModels) {
        persistRecentModels(nextRecentExisting);
        nextPrefsExisting = { ...s.preferences, recent_models: nextRecentExisting };
        void apiFetch('/api/v1/preferences', {
          method: 'PUT',
          body: JSON.stringify(nextPrefsExisting),
        }).catch(() => {});
      }
      let nextPrePlanExisting = s.prePlanPermissionModes;
      if (effectivePermMode === 'plan' && s.permissionMode !== 'plan') {
        const prevExistingMode =
          normalizePermissionMode(existingSess?.permission_mode) || s.permissionMode;
        nextPrePlanExisting = recordPrePlanMode(nextPrePlanExisting, sessionId, prevExistingMode);
      } else if (isApprovePlan || effectivePermMode !== 'plan') {
        nextPrePlanExisting = clearPrePlanMode(nextPrePlanExisting, sessionId);
      }
      if (nextPrePlanExisting !== s.prePlanPermissionModes) persistPrePlanModes(nextPrePlanExisting);
      set((prev) => {
        let nextUnread = prev.unreadSessionIds;
        if (prev.unreadSessionIds[sessionId]) {
          nextUnread = { ...prev.unreadSessionIds };
          delete nextUnread[sessionId];
          persistUnreadSessions(nextUnread);
        }
        const nextEfforts = { ...prev.sessionEfforts, [sessionId]: s.thinkingEffort };
        persistSessionEfforts(nextEfforts);
        return {
          permissionMode: effectivePermMode,
          ...(nextPrePlanExisting !== s.prePlanPermissionModes
            ? { prePlanPermissionModes: nextPrePlanExisting }
            : {}),
          acpMode: effectiveAcpMode || prev.acpMode,
          recentModels: nextRecentExisting,
          preferences: nextPrefsExisting,
          sessions: prev.sessions.map((it) =>
            it.id === sessionId
              ? {
                  ...it,
                  status: 'running',
                  ...(isApprovePlan ? { permission_mode: effectivePermMode } : {}),
                  thinking_effort: storedEffort,
                  ...(effectiveAcpMode ? { acp_mode: effectiveAcpMode } : {}),
                  updated_at: nowMs,
                  last_active_at: nowMs,
                }
              : it,
          ),
          sessionModels: {
            ...prev.sessionModels,
            [sessionId]: { providerId: activeModel.provider_id, modelId: activeModel.id },
          },
          sessionEfforts: nextEfforts,
          ...(nextUnread !== prev.unreadSessionIds ? { unreadSessionIds: nextUnread } : {}),
        };
      });
    }

    const images =
      attachments.length > 0
        ? attachments.map((a) => ({
            type: 'image',
            mime_type: a.mimeType,
            data_b64: a.dataB64,
          }))
        : undefined;

    const promptId = makePromptId();
    const promptPayload = {
      session_id: sessionId,
      runner_id: s.selectedRunnerId,
      prompt_id: promptId,
      workspace_path: effectiveWorkspacePath || s.selectedWorkspacePath || undefined,
      worktree_id: boundWorktreeId || undefined,
      project_path: boundProjectPath || undefined,
      provider_id: s.selectedProviderId,
      model_id: s.selectedModelId,
      thinking_effort: effectiveThinkingEffort,
      permission_mode: effectivePermMode,
      acp_mode: effectiveAcpMode || undefined,
      text: promptText,
      images,
    };
    setPendingUserPrompt(sessionId, promptText);
    setPendingPromptPayload(sessionId, promptPayload, s.selectedRunnerId);
    set((prev) => ({
      streams: {
        ...prev.streams,
        [sessionId]: appendOptimisticUserPrompt(prev.streams[sessionId], promptText, images),
      },
    }));

    hostBridge.haptic('light');
    wsClient.sendEnvelope('session.prompt', promptPayload, {
      session_id: sessionId,
      runner_id: s.selectedRunnerId,
    });
    if (overrideText === undefined) {
      if (wasDraft) persistComposerDraft('', '');
      persistComposerDraft(sessionId, '');
      set((prev) => {
        const nextMap = { ...prev.composerAttachmentsBySession };
        const nextFileMap = { ...prev.composerFileAttachmentsBySession };
        if (wasDraft) {
          delete nextMap[composerDraftKey('')];
          delete nextFileMap[composerDraftKey('')];
        }
        delete nextMap[composerDraftKey(sessionId)];
        delete nextFileMap[composerDraftKey(sessionId)];
        return {
          composerText: '',
          composerSessionRefs: {},
          composerAttachments: [],
          composerAttachmentsBySession: nextMap,
          composerFileAttachments: [],
          composerFileAttachmentsBySession: nextFileMap,
        };
      });
    }
  },

  resumeGoal: (goalId, objective) => {
    const s = get();
    const sessionId = s.activeSessionId;
    const cleanGoalId = goalId.trim();
    const cleanObjective = objective.trim();
    if (!sessionId || !cleanGoalId || !cleanObjective || !s.selectedRunnerId) return;
    if (isSessionRunnerOffline(s, sessionId)) return;
    if (s.streams[sessionId]?.running) return;
    const activeModel = s.models.find((m) => m.provider_id === s.selectedProviderId && m.id === s.selectedModelId);
    if (!activeModel) return;

    const effectiveThinkingEffort = activeModel.supports_reasoning ? s.thinkingEffort : 'off';
    const effectivePermMode = s.permissionMode;
    const effectiveAcpMode = resolveCurrentAcpMode(s, s.selectedProviderId, sessionId);
    const storedEffort = activeModel.supports_reasoning ? s.thinkingEffort : '';
    const nowMs = Date.now();

    set((prev) => ({
      sessions: prev.sessions.map((it) =>
        it.id === sessionId
          ? { ...it, status: 'running', thinking_effort: storedEffort, updated_at: nowMs, last_active_at: nowMs }
          : it,
      ),
      streams: {
        ...prev.streams,
        [sessionId]: {
          ...(prev.streams[sessionId] || emptyStreamState()),
          running: true,
        },
      },
    }));

    hostBridge.haptic('light');
    wsClient.sendEnvelope(
      'session.prompt',
      {
        session_id: sessionId,
        runner_id: s.selectedRunnerId,
        workspace_path: s.selectedWorkspacePath || undefined,
        provider_id: s.selectedProviderId,
        model_id: s.selectedModelId,
        thinking_effort: effectiveThinkingEffort,
        permission_mode: effectivePermMode,
        acp_mode: effectiveAcpMode || undefined,
        text: '',
        resume_goal_id: cleanGoalId,
        resume_objective: cleanObjective,
        reset_goal_rounds: true,
      },
      { session_id: sessionId, runner_id: s.selectedRunnerId },
    );
  },

  queueFollowUp: (text) => {
    get().sendPromptOrSteer(text, 'follow_up');
  },

  removeFollowUp: (sessionId, id) => {
    set((prev) => {
      const nextQueues = {
        ...prev.followUpQueues,
        [sessionId]: (prev.followUpQueues[sessionId] || []).filter((item) => item.id !== id),
      };
      persistFollowUpQueues(nextQueues);
      return { followUpQueues: nextQueues };
    });
  },

  promoteFollowUpToSteer: (sessionId, id) => {
    const s = get();
    const list = s.followUpQueues[sessionId] || [];
    const target = list.find((item) => item.id === id);
    if (!target) return;
    if (isSessionRunnerOffline(s, sessionId)) return;
    set((prev) => {
      const nextQueues = {
        ...prev.followUpQueues,
        [sessionId]: (prev.followUpQueues[sessionId] || []).filter((item) => item.id !== id),
      };
      persistFollowUpQueues(nextQueues);
      return { followUpQueues: nextQueues };
    });
    const targetImages = attachmentsToWireImages(target.attachments);
    const targetText = formatPromptWithAttachedFiles(target.text, target.files);
    const cur = s.streams[sessionId];
    if (cur?.running) {
      const sessObj = s.sessions.find((it) => it.id === sessionId);
      const targetRunnerId = sessObj?.runner_id || s.selectedRunnerId;
      const activeModel = (isACP(s.selectedProviderId) ? acpCatalog(s.acpAgents, s.selectedRunnerId).models : s.models).find(
        (m) => m.provider_id === s.selectedProviderId && m.id === s.selectedModelId,
      );
      const steerPayload = {
        text: targetText,
        images: targetImages,
        provider_id: activeModel?.provider_id || sessObj?.provider_id || '',
        model_id: activeModel?.id || sessObj?.model_id || '',
        thinking_effort: resolveEffectiveEffort(activeModel, s.thinkingEffort),
        permission_mode: isACP(s.selectedProviderId) ? 'interactive' : s.permissionMode,
        acp_mode: isACP(s.selectedProviderId)
          ? resolveCurrentAcpMode(s, s.selectedProviderId, sessionId, targetRunnerId) || undefined
          : undefined,
        workspace_path: sessObj?.workspace_path || s.selectedWorkspacePath || '',
      };
      set((prev) => ({
        streams: {
          ...prev.streams,
          [sessionId]: appendOptimisticUserPrompt(prev.streams[sessionId], targetText, targetImages),
        },
      }));
      if (wsClient.connected) {
        wsClient.sendEnvelope('session.steer', steerPayload, {
          session_id: sessionId,
          runner_id: targetRunnerId,
        });
      } else {
        void apiFetch(`/api/v1/sessions/${encodeURIComponent(sessionId)}/steer`, {
          method: 'POST',
          body: JSON.stringify(steerPayload),
        }).catch(() => {});
      }
    } else {
      get().sendPromptOrSteer(target.text, 'steer', target.attachments, target.files);
    }
  },

  abortActiveSession: () => {
    const { activeSessionId, selectedRunnerId, sessions } = get();
    if (!activeSessionId) return;
    clearPendingUserPrompt(activeSessionId);
    const sess = sessions.find((s) => s.id === activeSessionId);
    const targetRunnerId = sess?.runner_id || selectedRunnerId;
    wsClient.sendEnvelope('session.abort', {}, { session_id: activeSessionId, runner_id: targetRunnerId });
    // Always also fire REST abort as a reliable fallback in case WS is reconnecting or lagging
    void apiFetch(`/api/v1/sessions/${encodeURIComponent(activeSessionId)}/abort`, { method: 'POST' }).catch(() => {});
  },

  stopBackgroundTask: (taskId, sessionId) => {
    const { activeSessionId, selectedRunnerId, sessions } = get();
    const sid = sessionId || activeSessionId;
    if (!sid || !taskId) return;
    const sess = sessions.find((s) => s.id === sid);
    const targetRunnerId = sess?.runner_id || selectedRunnerId;
    wsClient.sendEnvelope(
      'session.bg_task_stop',
      { session_id: sid, task_id: taskId },
      { session_id: sid, runner_id: targetRunnerId },
    );
  },

  resolveApproval: (approvalId, approved, opts) => {
    const { activeSessionId, selectedRunnerId, streams } = get();
    const pendingApproval = activeSessionId ? streams[activeSessionId]?.pendingApproval || null : null;
    const targetApproval =
      pendingApproval && pendingApproval.approvalId === approvalId ? pendingApproval : null;
    hostBridge.haptic('light');
    wsClient.sendEnvelope(
      'approval.resolve',
      {
        approval_id: approvalId,
        approved,
        ...(approved && opts?.switchToFullAccess ? { switch_to_full_access: true } : {}),
        ...(approved && opts?.approveDirectory ? { approve_directory: true } : {}),
        ...(approved && opts?.approveScope ? { approve_scope: true } : {}),
        ...(targetApproval?.childSessionId ? { child_session_id: targetApproval.childSessionId } : {}),
        ...(targetApproval?.targetRunnerId ? { target_runner_id: targetApproval.targetRunnerId } : {}),
      },
      {
        session_id: targetApproval?.childSessionId || activeSessionId,
        runner_id: targetApproval?.targetRunnerId || selectedRunnerId,
      },
    );
  },

  resolveUIPrompt: (requestId, confirmed, value, canceled = false) => {
    const { activeSessionId, selectedRunnerId, streams } = get();
    wsClient.sendEnvelope(
      'ui.resolve',
      { request_id: requestId, confirmed, value, canceled },
      { session_id: activeSessionId, runner_id: selectedRunnerId },
    );
    if (activeSessionId && streams[activeSessionId]) {
      set({
        streams: {
          ...streams,
          [activeSessionId]: { ...streams[activeSessionId], pendingUIPrompt: null },
        },
      });
    }
  },

  archiveSession: async (sessionId) => {
    if (!sessionId || get().archivingSessionIds[sessionId]) return;
    const before = get();
    const removedIdx = before.sessions.findIndex((it) => it.id === sessionId);
    const removedSession = removedIdx >= 0 ? before.sessions[removedIdx] : undefined;
    const removedChildren = before.childSessionsByParent[sessionId];
    const wasActive = before.activeSessionId === sessionId;
    const archivedKey = composerDraftKey(sessionId);

    // Optimistically remove from the active sidebar immediately so archiving feels instant.
    set((s) => {
      const nextSessions = s.sessions.filter((it) => it.id !== sessionId);
      const updates: Partial<AppState> = {
        sessions: nextSessions,
        archivingSessionIds: { ...s.archivingSessionIds, [sessionId]: true },
      };
      if (Object.prototype.hasOwnProperty.call(s.childSessionsByParent, sessionId)) {
        const nextChildren = { ...s.childSessionsByParent };
        delete nextChildren[sessionId];
        updates.childSessionsByParent = nextChildren;
      }
      const nextAttachMap = { ...s.composerAttachmentsBySession };
      delete nextAttachMap[archivedKey];
      updates.composerAttachmentsBySession = nextAttachMap;
      const nextFileAttachMap = { ...s.composerFileAttachmentsBySession };
      delete nextFileAttachMap[archivedKey];
      updates.composerFileAttachmentsBySession = nextFileAttachMap;
      if (s.activeSessionId === sessionId) {
        persistActiveSessionId('');
        const nextBottomMap = saveBottomTerminalForSession(s.bottomTerminalBySession, archivedKey, {
          showBottomPanel: s.showBottomPanel,
          bottomTerminals: s.bottomTerminals,
          activeBottomTermId: s.activeBottomTermId,
        });
        const restoredBottom = nextBottomMap[COMPOSER_DRAFT_NEW_KEY] || EMPTY_BOTTOM_TERMINAL_STATE;
        const restoredDraft = wireTextToComposerDisplay(readPersistedComposerDraft(''), nextSessions);
        updates.activeSessionId = '';
        updates.composerText = restoredDraft.text;
        updates.composerSessionRefs = restoredDraft.refMap;
        updates.composerAttachments = nextAttachMap[composerDraftKey('')] || [];
        updates.composerFileAttachments = nextFileAttachMap[composerDraftKey('')] || [];
        updates.bottomTerminalBySession = nextBottomMap;
        updates.showBottomPanel = restoredBottom.showBottomPanel;
        updates.bottomTerminals = restoredBottom.bottomTerminals;
        updates.activeBottomTermId = restoredBottom.activeBottomTermId;
      }
      if (s.unreadSessionIds[sessionId]) {
        const nextUnread = { ...s.unreadSessionIds };
        delete nextUnread[sessionId];
        persistUnreadSessions(nextUnread);
        updates.unreadSessionIds = nextUnread;
      }
      if (Object.prototype.hasOwnProperty.call(s.sessionEfforts, sessionId)) {
        const nextEfforts = { ...s.sessionEfforts };
        delete nextEfforts[sessionId];
        persistSessionEfforts(nextEfforts);
        updates.sessionEfforts = nextEfforts;
      }
      return updates;
    });

    try {
      const res = await apiFetch<{ archived?: boolean; session_id?: string; session?: SessionRecord }>(
        `/api/v1/sessions/${encodeURIComponent(sessionId)}/archive`,
        { method: 'POST' },
      );
      persistComposerDraft(sessionId, '');
      const archivedEntry: SessionRecord | undefined = res?.session
        ? res.session
        : removedSession
          ? { ...removedSession, status: 'archived', archived_at: Date.now() }
          : undefined;
      set((s) => {
        const nextArchiving = { ...s.archivingSessionIds };
        delete nextArchiving[sessionId];
        const updates: Partial<AppState> = { archivingSessionIds: nextArchiving };
        if (archivedEntry) {
          updates.archivedSessions = [
            archivedEntry,
            ...s.archivedSessions.filter((it) => it.id !== archivedEntry.id),
          ];
        }
        if (Object.prototype.hasOwnProperty.call(s.streams, sessionId)) {
          const nextStreams = { ...s.streams };
          delete nextStreams[sessionId];
          updates.streams = nextStreams;
        }
        return updates;
      });
    } catch (err) {
      // Roll back optimistic removal if the backend archive request failed.
      set((s) => {
        const nextArchiving = { ...s.archivingSessionIds };
        delete nextArchiving[sessionId];
        const updates: Partial<AppState> = { archivingSessionIds: nextArchiving };
        if (removedSession && !s.sessions.some((it) => it.id === sessionId)) {
          const restored = s.sessions.slice();
          const insertAt = Math.min(Math.max(removedIdx, 0), restored.length);
          restored.splice(insertAt, 0, removedSession);
          updates.sessions = restored;
        }
        if (removedChildren) {
          updates.childSessionsByParent = {
            ...s.childSessionsByParent,
            [sessionId]: removedChildren,
          };
        }
        if (wasActive && !s.activeSessionId) {
          persistActiveSessionId(sessionId);
          updates.activeSessionId = sessionId;
        }
        return updates;
      });
      throw err;
    }
  },

  unarchiveSession: async (sessionId) => {
    await apiFetch(`/api/v1/archives/${encodeURIComponent(sessionId)}/unarchive`, { method: 'POST' });
    set((s) => ({
      archivedSessions: s.archivedSessions.filter((it) => it.id !== sessionId),
    }));
    await get().refreshSessions();
  },

  deleteArchivedPermanently: async (sessionId) => {
    await apiFetch(`/api/v1/archives/${encodeURIComponent(sessionId)}`, { method: 'DELETE' });
    set((s) => ({
      archivedSessions: s.archivedSessions.filter((it) => it.id !== sessionId),
    }));
  },

  deleteAllArchivedPermanently: async () => {
    const res = await apiFetch<{ deleted?: number }>('/api/v1/archives', { method: 'DELETE' });
    set({ archivedSessions: [] });
    return res?.deleted ?? 0;
  },

  openSubagentTab: (data) => {
    const id = `subagent:${data.toolCallId}`;
    const state = get();
    const parentSessionId = data.parentSessionId || state.activeSessionId || undefined;
    const child = resolveSubagentChildSession({
      childSessions: parentSessionId ? state.childSessionsByParent[parentSessionId] : undefined,
      toolCallId: data.toolCallId,
      childSessionId: data.childSessionId,
      agentName: data.agentName,
      prompt: data.prompt,
    });
    const enriched: SubagentInspectorData = {
      ...data,
      parentSessionId,
      childSessionId: data.childSessionId || child?.id,
      runnerId: data.runnerId || child?.runner_id,
      thinkingEffort: data.thinkingEffort || child?.thinking_effort,
      model:
        data.model ||
        (child?.model_id ? formatModelDisplayName(state.models, child.model_id, child.provider_id) : undefined),
    };
    let merged: SubagentInspectorData = enriched;
    set((s) => {
      const wasOpen = s.sidePaneVisible;
      const existing = s.rightTabs.find((t) => t.id === id);
      if (existing) {
        const prev = existing.subagent;
        merged = {
          ...prev,
          ...enriched,
          parentSessionId: enriched.parentSessionId || prev?.parentSessionId,
          childSessionId: enriched.childSessionId || prev?.childSessionId,
          runnerId: enriched.runnerId || prev?.runnerId,
          thinkingEffort: enriched.thinkingEffort || prev?.thinkingEffort,
          model: enriched.model || prev?.model,
        };
        return {
          rightTabs: s.rightTabs
            .filter((t) => wasOpen || t.kind !== 'new_tab')
            .map((t) => (t.id === id ? { ...t, title: merged.title, subagent: merged } : t)),
          activeRightTabId: id,
          sidePaneVisible: true,
        };
      }
      const next = insertConcreteRightTab(s.rightTabs, s.activeRightTabId, wasOpen, {
        id,
        kind: 'subagent',
        title: enriched.title,
        subagent: enriched,
        closable: true,
      });
      return { ...next, sidePaneVisible: true };
    });
    if (merged.childSessionId) {
      void get().ensureSessionStream(merged.childSessionId);
    }
  },

  openRightTab: async (kind, title) => {
    const wasOpen = get().sidePaneVisible;
    const existing = get().rightTabs.find(
      (t) => t.kind === kind && (kind === 'files' || kind === 'review' || kind === 'browser' || kind === 'computer'),
    );
    if (existing) {
      set((s) => ({
        sidePaneVisible: true,
        activeRightTabId: existing.id,
        rightTabs: wasOpen ? s.rightTabs : s.rightTabs.filter((t) => t.kind !== 'new_tab'),
      }));
      if (kind === 'review') void get().refreshGitSummary(true);
      return;
    }

    const id = `tab_${crypto.randomUUID().slice(0, 8)}`;
    const defaultTitles: Record<WorkbenchTabKind, string> = {
      new_tab: formatMsg(get().locale, 'sidePane.newTab'),
      files: formatMsg(get().locale, 'fileManager.title'),
      file_preview: 'Preview',
      review: formatMsg(get().locale, 'sidePane.review'),
      terminal: formatMsg(get().locale, 'terminal.title'),
      side_chat: formatMsg(get().locale, 'sidePane.selectionChat'),
      subagent: 'Subagent',
      browser: formatMsg(get().locale, 'sidePane.browser'),
      computer: formatMsg(get().locale, 'sidePane.computer'),
      plugin: formatMsg(get().locale, 'sidePane.plugin'),
    };

    if (kind === 'new_tab') {
      const tab: WorkbenchTab = { id, kind: 'new_tab', title: title || defaultTitles.new_tab, closable: true };
      set((s) => ({ sidePaneVisible: true, rightTabs: [...s.rightTabs, tab], activeRightTabId: id }));
      return;
    }

    if (kind === 'terminal') {
      set({ sidePaneVisible: true });
      const rid = get().selectedRunnerId;
      let ptyId = '';
      try {
        const resp = await wsClient.requestRPC<{ cols: number; rows: number; shell?: string }, { pty_id: string }>(
          'pty.open',
          { cols: 90, rows: 28, ...terminalShellOpenParam(get().preferences.terminal_shell) },
          { runner_id: rid },
        );
        ptyId = resp.payload?.pty_id || '';
      } catch {
        // ignore
      }
      const tab: WorkbenchTab = { id, kind: 'terminal', title: title || defaultTitles.terminal, ptyId, closable: true };
      set((s) => insertConcreteRightTab(s.rightTabs, s.activeRightTabId, wasOpen, tab));
      return;
    }

    const tab: WorkbenchTab = {
      id,
      kind,
      title: title || defaultTitles[kind],
      sideSessionId: kind === 'side_chat' ? `sess_side_${crypto.randomUUID().slice(0, 8)}` : undefined,
      closable: true,
    };
    // Mount/activate tab immediately so UI transitions smoothly without waiting for git diff RPC!
    set((s) => ({
      sidePaneVisible: true,
      ...insertConcreteRightTab(s.rightTabs, s.activeRightTabId, wasOpen, tab),
    }));
    if (kind === 'review') {
      void get().refreshGitSummary(true);
    }
  },

  closeRightTab: (tabId) => {
    const tab = get().rightTabs.find((t) => t.id === tabId);
    if (tab?.kind === 'terminal' && tab.ptyId) {
      wsClient.sendEnvelope('pty.close', { pty_id: tab.ptyId }, { runner_id: get().selectedRunnerId });
    }
    const childIds = tab?.kind === 'subagent' ? openSubagentChildSessionIds(get()) : undefined;
    set((s) => {
      const filtered = s.rightTabs.filter((t) => t.id !== tabId);
      if (filtered.length === 0) {
        return { rightTabs: [], activeRightTabId: '', sidePaneVisible: false, sidePaneFullscreen: false };
      }
      const nextActive = s.activeRightTabId === tabId ? filtered[filtered.length - 1]?.id || '' : s.activeRightTabId;
      return { rightTabs: filtered, activeRightTabId: nextActive };
    });
    if (childIds?.size) {
      const open = openSubagentChildSessionIds(get());
      set((s) => {
        const streams = { ...s.streams };
        for (const sid of childIds) {
          if (!open.has(sid) && sid !== s.activeSessionId && !s.followUpQueues[sid]?.length) delete streams[sid];
        }
        return { streams };
      });
    }
  },

  setActiveRightTab: (tabId) => set({ activeRightTabId: tabId }),

  focusRightTab: (tabId) =>
    set((s) => {
      if (!s.rightTabs.some((t) => t.id === tabId)) return {};
      return { mainView: 'workspace', sidePaneVisible: true, activeRightTabId: tabId };
    }),

  openFileInPreviewTab: async (relPath, line) => {
    const stateNow = get();
    const activeSession = stateNow.sessions.find((s) => s.id === stateNow.activeSessionId);
    const targetRunnerId = activeSession?.runner_id || stateNow.selectedRunnerId;
    const workspacePath = (activeSession?.workspace_path || stateNow.selectedWorkspacePath || '').replace(/[\\/]+$/, '');
    let cleanRel = relPath.trim();
    if (/^file:\/\//i.test(cleanRel)) {
      cleanRel = cleanRel.replace(/^file:\/\/(?:localhost)?/i, '').split(/[?#]/)[0];
      try {
        cleanRel = decodeURIComponent(cleanRel);
      } catch {
        // keep raw path if decode fails
      }
      if (/^\/[A-Za-z]:[\\/]/.test(cleanRel)) {
        cleanRel = cleanRel.slice(1);
      }
    }
    cleanRel = cleanRel.replace(/^\.\//, '');
    const requestPath =
      workspacePath && (cleanRel.startsWith(`${workspacePath}/`) || cleanRel.startsWith(`${workspacePath}\\`))
        ? cleanRel.slice(workspacePath.length + 1)
        : cleanRel;
    const baseNameFromPath = (p: string) => p.split(/[\\/]/).filter(Boolean).pop() || p;
    const isMediaModalPath = /\.(png|jpe?g|gif|webp|svg|bmp|ico|avif|pdf)$/i.test(requestPath);

    if (isMediaModalPath) {
      try {
        const resp = await wsClient.requestRPC<
          { action: string; rel_path: string; workspace_path?: string },
          FilePreview
        >(
          'workspace.req',
          {
            action: 'fs_read_preview',
            rel_path: requestPath,
            workspace_path: workspacePath || undefined,
          },
          { runner_id: targetRunnerId, ...(!targetRunnerId && activeSession?.id ? { session_id: activeSession.id } : {}) },
        );
        const preview = resp.payload;
        if (preview) {
          const mime = preview.mime_type || (requestPath.toLowerCase().endsWith('.pdf') ? 'application/pdf' : 'image/png');
          const rawContent = preview.content || '';
          if (preview.preview_as === 'image' || mime.startsWith('image/')) {
            const src = rawContent
              ? rawContent.startsWith('data:')
                ? rawContent
                : `data:${mime};base64,${rawContent}`
              : '';
            if (src) {
              set({ previewImage: { src, alt: preview.name || requestPath, kind: 'image' } });
              return;
            }
          }
          if (mime === 'application/pdf' || requestPath.toLowerCase().endsWith('.pdf')) {
            const src = rawContent
              ? rawContent.startsWith('data:')
                ? rawContent
                : `data:application/pdf;base64,${rawContent}`
              : '';
            if (src) {
              set({ previewImage: { src, alt: preview.name || requestPath, kind: 'pdf' } });
              return;
            }
          }
        }
      } catch {
        // Fall through to opening a preview tab so the error is shown visibly instead of silently failing.
      }
    }

    const wasOpen = get().sidePaneVisible;
    const existing = get().rightTabs.find(
      (t) =>
        t.kind === 'file_preview' &&
        (t.relPath === requestPath || t.relPath === cleanRel || t.preview?.rel_path === requestPath),
    );
    if (existing && !existing.error && (existing.preview || existing.loading)) {
      set((s) => ({
        mainView: 'workspace',
        sidePaneVisible: true,
        activeRightTabId: existing.id,
        rightTabs: (wasOpen ? s.rightTabs : s.rightTabs.filter((t) => t.kind !== 'new_tab')).map((t) =>
          typeof line === 'number' && t.id === existing.id ? { ...t, highlightLine: line } : t,
        ),
      }));
      return;
    }

    const tabId = existing ? existing.id : `prev_${crypto.randomUUID().slice(0, 8)}`;
    const placeholderTab: WorkbenchTab = {
      id: tabId,
      kind: 'file_preview',
      title: existing?.title || baseNameFromPath(requestPath),
      relPath: requestPath,
      highlightLine: line,
      loading: true,
      error: undefined,
      closable: true,
    };

    if (existing) {
      set((s) => ({
        mainView: 'workspace',
        sidePaneVisible: true,
        activeRightTabId: tabId,
        rightTabs: (wasOpen ? s.rightTabs : s.rightTabs.filter((t) => t.kind !== 'new_tab')).map((t) =>
          t.id === tabId ? { ...t, ...placeholderTab } : t,
        ),
      }));
    } else {
      set((s) => ({
        mainView: 'workspace',
        sidePaneVisible: true,
        ...insertConcreteRightTab(s.rightTabs, s.activeRightTabId, wasOpen, placeholderTab),
      }));
    }

    try {
      const resp = await wsClient.requestRPC<
        { action: string; rel_path: string; workspace_path?: string },
        FilePreview & { error?: string }
      >(
        'workspace.req',
        {
          action: 'fs_read_preview',
          rel_path: requestPath,
          workspace_path: workspacePath || undefined,
        },
        { runner_id: targetRunnerId, ...(!targetRunnerId && activeSession?.id ? { session_id: activeSession.id } : {}) },
      );
      const preview = resp.payload;
      if (!preview || (typeof preview.error === 'string' && !preview.preview_as)) {
        const errMsg = preview?.error || 'Failed to load file preview';
        set((s) => ({
          rightTabs: s.rightTabs.map((t) =>
            t.id === tabId ? { ...t, loading: false, error: errMsg } : t,
          ),
        }));
        return;
      }
      if (preview.preview_as === 'image' && preview.content) {
        const mime = preview.mime_type || 'image/png';
        const src = preview.content.startsWith('data:') ? preview.content : `data:${mime};base64,${preview.content}`;
        set((s) => {
          const remaining = s.rightTabs.filter((t) => t.id !== tabId);
          return {
            rightTabs: remaining,
            activeRightTabId: s.activeRightTabId === tabId ? remaining[remaining.length - 1]?.id || '' : s.activeRightTabId,
            sidePaneVisible: wasOpen || remaining.length > 0,
            previewImage: { src, alt: preview.name || requestPath, kind: 'image' },
          };
        });
        return;
      }
      set((s) => ({
        rightTabs: s.rightTabs.map((t) =>
          t.id === tabId
            ? {
                ...t,
                title: preview.name || baseNameFromPath(requestPath),
                relPath: preview.rel_path || requestPath,
                preview,
                loading: false,
                error: undefined,
              }
            : t,
        ),
      }));
    } catch (err) {
      const errMsg = err instanceof Error ? err.message : String(err || 'Failed to load file preview');
      set((s) => ({
        rightTabs: s.rightTabs.map((t) =>
          t.id === tabId ? { ...t, loading: false, error: errMsg } : t,
        ),
      }));
    }
  },

  listWorkspaceDir: async (relPath) => {
    const rid = get().selectedRunnerId;
    if (!rid || !wsClient.connected) return [];
    const resp = await wsClient.requestRPC<
      { action: string; rel_path: string; workspace_path?: string },
      { entries: DirEntry[] }
    >(
      'workspace.req',
      {
        action: 'fs_list',
        rel_path: relPath,
        workspace_path: get().selectedWorkspacePath || undefined,
      },
      { runner_id: rid },
    );
    return resp.payload?.entries || [];
  },

  uploadWorkspaceFile: async (file) => {
    const st = get();
    const activeSess = st.activeSessionId
      ? st.sessions.find((sess) => sess.id === st.activeSessionId)
      : undefined;
    const rid = activeSess?.runner_id || st.selectedRunnerId;
    if (!rid || !wsClient.connected) {
      throw new Error('No connected runner');
    }
    if (file.size > WORKSPACE_UPLOAD_MAX_BYTES) {
      throw new Error(`File exceeds the ${WORKSPACE_UPLOAD_MAX_BYTES / (1024 * 1024)} MiB upload limit`);
    }
    const runnerObj = st.runners.find((r) => r.id === rid);
    const workspacePath =
      activeSess?.workspace_path || st.selectedWorkspacePath || runnerObj?.workspace_default || undefined;
    const fileName = file.name || 'upload.bin';
    let uploadId = '';
    let offset = 0;
    for (;;) {
      const end = Math.min(offset + WORKSPACE_UPLOAD_CHUNK_BYTES, file.size);
      const final = end >= file.size;
      const dataB64 = file.size === 0 ? '' : await blobToBase64(file.slice(offset, end));
      const resp = await wsClient.requestRPC<
        {
          action: string;
          workspace_path?: string;
          upload_id?: string;
          file_name?: string;
          offset: number;
          final: boolean;
          data_b64: string;
        },
        WorkspaceUploadPayload
      >(
        'workspace.req',
        {
          action: 'fs_upload',
          workspace_path: workspacePath,
          upload_id: uploadId || undefined,
          file_name: offset === 0 ? fileName : undefined,
          offset,
          final,
          data_b64: dataB64,
        },
        { runner_id: rid },
        60000,
      );
      const payload = resp.payload;
      if (!payload?.rel_path) {
        throw new Error('Upload failed: empty response');
      }
      uploadId = payload.upload_id || uploadId;
      if (final) {
        const relPath = payload.rel_path;
        const absPath = payload.abs_path || joinWorkspacePath(workspacePath, relPath);
        return {
          relPath,
          absPath,
          name: payload.name || fileName,
          size: payload.size ?? file.size,
        };
      }
      offset = end;
    }
  },

  browseRunnerDirs: async (runnerId, dirPath = '', includeHidden = false) => {
    const rid = runnerId || get().selectedRunnerId;
    if (!rid) {
      throw new Error('No runner selected');
    }
    if (wsClient.connected) {
      const resp = await wsClient.requestRPC<
        { action: string; workspace_path?: string; include_hidden?: boolean },
        BrowseDirsResult
      >(
        'workspace.req',
        {
          action: 'fs_browse_dirs',
          workspace_path: dirPath || undefined,
          include_hidden: includeHidden,
        },
        { runner_id: rid },
      );
      if (resp.payload) return resp.payload;
    }
    const params = new URLSearchParams();
    if (dirPath) params.set('path', dirPath);
    if (includeHidden) params.set('include_hidden', '1');
    const qs = params.toString();
    return apiFetch<BrowseDirsResult>(`/api/v1/runners/${encodeURIComponent(rid)}/dirs${qs ? `?${qs}` : ''}`);
  },

  searchWorkspaceFiles: async (query) => {
    const rid = get().selectedRunnerId;
    if (!rid || !wsClient.connected) return [];
    const resp = await wsClient.requestRPC<
      { action: string; query: string; workspace_path?: string },
      { files: string[] }
    >(
      'workspace.req',
      {
        action: 'fs_search',
        query,
        workspace_path: get().selectedWorkspacePath || undefined,
      },
      { runner_id: rid },
    );
    return resp.payload?.files || [];
  },

  listWorkspaceWorkflows: async () => {
    const rid = get().selectedRunnerId;
    if (!rid || !wsClient.connected) return [];
    const resp = await wsClient.requestRPC<
      { action: string; workspace_path?: string },
      { workflows: Array<Omit<WorkflowRecord, 'id' | 'enabled' | 'body'> & { source?: string; body?: string }> }
    >(
      'workspace.req',
      {
        action: 'workflows_list',
        workspace_path: get().selectedWorkspacePath || undefined,
      },
      { runner_id: rid },
    );
    return (resp.payload?.workflows || []).map((wf) => ({
      ...wf,
      id: `${wf.source || 'workspace'}:${wf.name}`,
      body: wf.body || '',
      enabled: true,
    }));
  },

  refreshGitSummary: async (includeDiffs = false) => {
    const rid = get().selectedRunnerId;
    if (!rid || !wsClient.connected) return null;
    if (gitSummaryInFlight && (gitSummaryInFlightDiffs || !includeDiffs)) {
      return gitSummaryInFlight;
    }
    if (includeDiffs) set({ gitDiffLoading: true });
    gitSummaryInFlightDiffs = includeDiffs;
    let req: Promise<GitSummary | null> | null = null;
    req = (async () => {
      try {
        const resp = await wsClient.requestRPC<{ action: string; workspace_path?: string }, GitSummary>(
          'workspace.req',
          {
            action: includeDiffs ? 'git_diff' : 'git_summary',
            workspace_path: get().selectedWorkspacePath || undefined,
          },
          { runner_id: rid },
        );
        if (resp.payload) {
          set({ gitSummary: resp.payload });
          return resp.payload;
        }
      } catch {
        // ignore
      } finally {
        if (includeDiffs) set({ gitDiffLoading: false });
        if (gitSummaryInFlight === req) {
          gitSummaryInFlight = null;
          gitSummaryInFlightDiffs = false;
        }
      }
      return null;
    })();
    gitSummaryInFlight = req;
    return req;
  },

  gitStage: async (relPath = '') => {
    const rid = get().selectedRunnerId;
    if (!rid || !wsClient.connected) return;
    const resp = await wsClient.requestRPC<
      { action: string; rel_path?: string; workspace_path?: string },
      GitSummary
    >(
      'workspace.req',
      {
        action: 'git_stage',
        rel_path: relPath || undefined,
        workspace_path: get().selectedWorkspacePath || undefined,
      },
      { runner_id: rid },
    );
    if (resp.payload) set({ gitSummary: resp.payload });
  },

  gitUnstage: async (relPath = '') => {
    const rid = get().selectedRunnerId;
    if (!rid || !wsClient.connected) return;
    const resp = await wsClient.requestRPC<
      { action: string; rel_path?: string; workspace_path?: string },
      GitSummary
    >(
      'workspace.req',
      {
        action: 'git_unstage',
        rel_path: relPath || undefined,
        workspace_path: get().selectedWorkspacePath || undefined,
      },
      { runner_id: rid },
    );
    if (resp.payload) set({ gitSummary: resp.payload });
  },

  gitDiscard: async (relPath) => {
    const rid = get().selectedRunnerId;
    if (!rid || !wsClient.connected || !relPath) return;
    const resp = await wsClient.requestRPC<
      { action: string; rel_path: string; workspace_path?: string },
      GitSummary
    >(
      'workspace.req',
      {
        action: 'git_discard',
        rel_path: relPath,
        workspace_path: get().selectedWorkspacePath || undefined,
      },
      { runner_id: rid },
    );
    if (resp.payload) set({ gitSummary: resp.payload });
  },

  gitCommit: async (message) => {
    const rid = get().selectedRunnerId;
    if (!rid || !wsClient.connected) return { ok: false, error: 'Runner offline' };
    try {
      const resp = await wsClient.requestRPC<
        { action: string; message: string; workspace_path?: string },
        { ok?: boolean; commit?: string; summary?: GitSummary; error?: string }
      >(
        'workspace.req',
        {
          action: 'git_commit',
          message,
          workspace_path: get().selectedWorkspacePath || undefined,
        },
        { runner_id: rid },
      );
      if (resp.type === 'error' || resp.payload?.error) {
        return { ok: false, error: resp.payload?.error || 'Commit failed' };
      }
      if (resp.payload?.summary) set({ gitSummary: resp.payload.summary });
      else void get().refreshGitSummary(true);
      return { ok: true, commit: resp.payload?.commit };
    } catch (err) {
      return { ok: false, error: err instanceof Error ? err.message : String(err) };
    }
  },

  gitListBranches: async () => {
    const rid = get().selectedRunnerId;
    if (!rid || !wsClient.connected) return { current: '', branches: [] };
    try {
      const resp = await wsClient.requestRPC<
        { action: string; workspace_path?: string },
        { current?: string; branches?: string[] }
      >(
        'workspace.req',
        {
          action: 'git_branches',
          workspace_path: get().selectedWorkspacePath || undefined,
        },
        { runner_id: rid },
      );
      return {
        current: resp.payload?.current || '',
        branches: resp.payload?.branches || [],
      };
    } catch {
      return { current: '', branches: [] };
    }
  },

  gitCheckout: async (branch, createBranch = false) => {
    const rid = get().selectedRunnerId;
    if (!rid || !wsClient.connected) return { ok: false, error: 'Runner offline' };
    try {
      const resp = await wsClient.requestRPC<
        { action: string; branch: string; create_branch?: boolean; workspace_path?: string },
        { ok?: boolean; summary?: GitSummary; error?: string }
      >(
        'workspace.req',
        {
          action: 'git_checkout',
          branch,
          create_branch: createBranch,
          workspace_path: get().selectedWorkspacePath || undefined,
        },
        { runner_id: rid },
      );
      if (resp.type === 'error' || resp.payload?.error) {
        return { ok: false, error: resp.payload?.error || 'Checkout failed' };
      }
      if (resp.payload?.summary) set({ gitSummary: resp.payload.summary });
      else void get().refreshGitSummary(true);
      return { ok: true };
    } catch (err) {
      return { ok: false, error: err instanceof Error ? err.message : String(err) };
    }
  },

  spawnBottomTerminal: async () => {
    const rid = get().selectedRunnerId;
    if (!rid || !wsClient.connected) return;
    const targetSessionKey = composerDraftKey(get().activeSessionId);
    const resp = await wsClient.requestRPC<
      { cols: number; rows: number; title: string; shell?: string },
      { pty_id: string; title: string }
    >(
      'pty.open',
      { cols: 100, rows: 18, title: 'Nex', ...terminalShellOpenParam(get().preferences.terminal_shell) },
      { runner_id: rid },
    );
    const ptyId = resp.payload?.pty_id;
    if (!ptyId) return;
    const id = `bterm_${ptyId.slice(0, 8)}`;
    const entry: BottomTerminalEntry = { id, title: 'Nex', ptyId, createdAt: Date.now(), runnerId: rid };
    set((s) => {
      if (composerDraftKey(s.activeSessionId) === targetSessionKey) {
        return {
          showBottomPanel: true,
          bottomTerminals: [...s.bottomTerminals, entry],
          activeBottomTermId: id,
        };
      }
      const prevSaved = s.bottomTerminalBySession[targetSessionKey] || EMPTY_BOTTOM_TERMINAL_STATE;
      return {
        bottomTerminalBySession: saveBottomTerminalForSession(s.bottomTerminalBySession, targetSessionKey, {
          showBottomPanel: true,
          bottomTerminals: [...prevSaved.bottomTerminals, entry],
          activeBottomTermId: id,
        }),
      };
    });
  },

  closeBottomTerminal: (id) => {
    const term = get().bottomTerminals.find((t) => t.id === id);
    if (term?.ptyId) {
      wsClient.sendEnvelope('pty.close', { pty_id: term.ptyId }, { runner_id: term.runnerId || get().selectedRunnerId });
    }
    set((s) => {
      const rem = s.bottomTerminals.filter((t) => t.id !== id);
      return {
        bottomTerminals: rem,
        activeBottomTermId: s.activeBottomTermId === id ? rem[rem.length - 1]?.id || '' : s.activeBottomTermId,
        showBottomPanel: rem.length > 0 ? s.showBottomPanel : false,
      };
    });
  },

  focusBottomTerminal: (id) =>
    set((s) => {
      if (!s.bottomTerminals.some((t) => t.id === id)) return {};
      return { mainView: 'workspace', showBottomPanel: true, activeBottomTermId: id };
    }),

  searchSessions: async (query) => {
    const q = query.trim();
    try {
      const hits = await apiFetch<SessionSearchHit[]>(
        `/api/v1/sessions/search?q=${encodeURIComponent(q)}&limit=20`,
      );
      if (Array.isArray(hits)) return hits;
    } catch {
      // fallback to in-memory session title/workspace filter
    }
    const lower = q.toLowerCase();
    return get()
      .sessions.filter(
        (s) =>
          !lower ||
          s.title.toLowerCase().includes(lower) ||
          (s.workspace_path || '').toLowerCase().includes(lower),
      )
      .slice(0, 20)
      .map((s) => ({
        session: s,
        match_type: 'title' as const,
        snippet: s.workspace_path || '',
      }));
  },

  exportSessionMarkdown: async (sessionId) => {
    if (!sessionId) return null;
    let payload: { filename: string; markdown: string } | null = null;
    try {
      const res = await apiFetch<{ filename?: string; markdown?: string }>(
        `/api/v1/sessions/${encodeURIComponent(sessionId)}/export?format=json`,
      );
      if (res && typeof res.markdown === 'string') {
        payload = {
          filename: res.filename || `${sessionId}.md`,
          markdown: res.markdown,
        };
      }
    } catch {
      // client-side fallback from active stream items
    }
    if (!payload) {
      const sess = get().sessions.find((s) => s.id === sessionId);
      const stream = get().streams[sessionId];
      const title = sess?.title || 'Nex Conversation';
      const lines: string[] = [`# ${title}`, ''];
      if (sess?.model_id) lines.push(`- **Model**: \`${sess.model_id}\``);
      if (sess?.workspace_path) lines.push(`- **Workspace**: \`${sess.workspace_path}\``);
      lines.push('', '---', '');
      for (const item of stream?.items || []) {
        lines.push(item.role === 'user' ? '## User' : '## Assistant', '');
        if (item.thinking) {
          lines.push('<details>', '<summary>Thinking</summary>', '', item.thinking, '', '</details>', '');
        }
        if (item.text) lines.push(item.text, '');
      }
      const safeName = title.replace(/[/\\:*?"<>|]/g, '-').trim().slice(0, 64) || sessionId;
      payload = { filename: `${safeName}.md`, markdown: lines.join('\n') };
    }

    const savedNatively = await hostBridge.saveTextFile(payload.filename, payload.markdown);
    if (!savedNatively && typeof document !== 'undefined' && typeof Blob !== 'undefined' && typeof URL !== 'undefined') {
      try {
        const blob = new Blob([payload.markdown], { type: 'text/markdown;charset=utf-8' });
        const url = URL.createObjectURL(blob);
        const a = document.createElement('a');
        a.href = url;
        a.download = payload.filename;
        document.body.appendChild(a);
        a.click();
        a.remove();
        window.setTimeout(() => URL.revokeObjectURL(url), 1000);
      } catch {
        // ignore download error in headless test envs
      }
    }
    return payload;
  },

  exportSessionBundle: async (sessionId) => {
    if (!sessionId) return;
    try {
      const bundle = await apiFetch<unknown>(`/api/v1/sessions/${encodeURIComponent(sessionId)}/export-bundle`);
      const content = JSON.stringify(bundle, null, 2);
      const filename = `${sessionId}.nex.json`;
      const savedNatively = await hostBridge.saveTextFile(filename, content);
      if (!savedNatively && typeof document !== 'undefined' && typeof Blob !== 'undefined' && typeof URL !== 'undefined') {
        const blob = new Blob([content], { type: 'application/json;charset=utf-8' });
        const url = URL.createObjectURL(blob);
        const a = document.createElement('a');
        a.href = url;
        a.download = filename;
        document.body.appendChild(a);
        a.click();
        a.remove();
        window.setTimeout(() => URL.revokeObjectURL(url), 1000);
      }
    } catch {
      // ignore export error
    }
  },

  rewindSessionFiles: async (sessionId, beforeSeq) => {
    if (!sessionId) return null;
    try {
      const res = await apiFetch<RewindResult>(
        `/api/v1/sessions/${encodeURIComponent(sessionId)}/rewind`,
        {
          method: 'POST',
          body: JSON.stringify({ before_seq: beforeSeq }),
        },
      );
      void get().refreshGitSummary(false);
      return res;
    } catch {
      return null;
    }
  },

  consolidateMemories: async (opts) => {
    const res = await apiFetch<{
      before_count: number;
      after_count: number;
      summary: string;
      memories: MemoryRecord[];
    }>('/api/v1/memories/consolidate', {
      method: 'POST',
      body: JSON.stringify({
        provider_id: opts?.providerId || undefined,
        model_id: opts?.modelId || undefined,
      }),
    });
    if (res && Array.isArray(res.memories)) {
      await get().refreshRegistries();
    } else {
      await get().refreshRegistries();
    }
    return res;
  },

  openBrowserTab: () => {
    set((s) => {
      const wasOpen = s.sidePaneVisible;
      const existing = s.rightTabs.find((t) => t.kind === 'browser');
      if (existing) {
        return {
          sidePaneVisible: true,
          activeRightTabId: existing.id,
          rightTabs: wasOpen ? s.rightTabs : s.rightTabs.filter((t) => t.kind !== 'new_tab'),
        };
      }
      const tab: WorkbenchTab = {
        id: 'tab_browser',
        kind: 'browser',
        title: formatMsg(s.locale, 'sidePane.browser'),
        closable: true,
      };
      return {
        sidePaneVisible: true,
        ...insertConcreteRightTab(s.rightTabs, s.activeRightTabId, wasOpen, tab),
      };
    });
  },

  openComputerTab: () => {
    set((s) => {
      const wasOpen = s.sidePaneVisible;
      const existing = s.rightTabs.find((t) => t.kind === 'computer');
      if (existing) {
        return {
          sidePaneVisible: true,
          activeRightTabId: existing.id,
          rightTabs: wasOpen ? s.rightTabs : s.rightTabs.filter((t) => t.kind !== 'new_tab'),
        };
      }
      const tab: WorkbenchTab = {
        id: 'tab_computer',
        kind: 'computer',
        title: formatMsg(s.locale, 'sidePane.computer'),
        closable: true,
      };
      return {
        sidePaneVisible: true,
        ...insertConcreteRightTab(s.rightTabs, s.activeRightTabId, wasOpen, tab),
      };
    });
  },

  sendComputerControl: async (req) => {
    const rid = get().selectedRunnerId;
    const sid = req.session_id || get().activeSessionId || 'default';
    if (!rid || !wsClient.connected) return null;
    try {
      const resp = await wsClient.requestRPC<typeof req & { session_id: string }, ComputerSessionState>(
        'computer.control',
        { ...req, session_id: sid },
        { runner_id: rid, session_id: sid },
      );
      if (resp.payload) {
        const st = resp.payload;
        const targetSid = st.session_id || sid;
        set((s) => {
          const prev = s.computerStates[targetSid];
          return {
            computerStates: {
              ...s.computerStates,
              [targetSid]: {
                ...st,
                displays: st.displays && st.displays.length > 0 ? st.displays : prev?.displays,
                handoff: st.handoff !== undefined ? st.handoff : (prev?.handoff ?? null),
              },
            },
          };
        });
        return st;
      }
    } catch {
      // ignore transient RPC errors
    }
    return null;
  },

  sendComputerInput: (ev) => {
    const rid = get().selectedRunnerId;
    const sid = ev.session_id || get().activeSessionId || 'default';
    if (!rid || !wsClient.connected) return;
    wsClient.sendEnvelope('computer.input', { ...ev, session_id: sid }, { runner_id: rid, session_id: sid });
  },

  resolveComputerHandoff: (sessionId, resumed) => {
    const rid = get().selectedRunnerId;
    if (!rid || !wsClient.connected) return;
    wsClient.sendEnvelope(
      'computer.handoff',
      { session_id: sessionId, action: resumed ? 'resume' : 'cancel' },
      { runner_id: rid, session_id: sessionId },
    );
    set((s) => {
      const prev = s.computerStates[sessionId];
      if (!prev) return {};
      return {
        computerStates: {
          ...s.computerStates,
          [sessionId]: { ...prev, handoff: null },
        },
      };
    });
  },

  probeRunnerComputer: async (runnerId) => {
    if (!runnerId) return null;
    try {
      const resp = await wsClient.requestRPC<Record<string, never>, ComputerProbeResult>(
        'display.probe',
        {},
        { runner_id: runnerId },
      );
      if (resp.payload) {
        set((s) => ({ computerProbes: { ...s.computerProbes, [runnerId]: resp.payload! } }));
        return resp.payload;
      }
    } catch (err) {
      const errRes: ComputerProbeResult = {
        available: false,
        companion_ready: false,
        permissions: { screen_recording: false, accessibility: false },
        message: String(err),
      };
      set((s) => ({ computerProbes: { ...s.computerProbes, [runnerId]: errRes } }));
      return errRes;
    }
    return null;
  },

  installRunnerDisplay: async (runnerId, mirror) => {
    if (!runnerId) return null;
    try {
      const resp = await wsClient.requestRPC<{ mirror?: string }, ComputerProbeResult>(
        'display.install',
        mirror ? { mirror } : {},
        { runner_id: runnerId },
        600_000,
      );
      if (resp.payload) {
        set((s) => ({ computerProbes: { ...s.computerProbes, [runnerId]: resp.payload! } }));
        return resp.payload;
      }
    } catch (err) {
      const errRes: ComputerProbeResult = {
        available: false,
        companion_ready: false,
        permissions: { screen_recording: false, accessibility: false },
        message: String(err),
      };
      set((s) => ({ computerProbes: { ...s.computerProbes, [runnerId]: errRes } }));
      return errRes;
    }
    return null;
  },

  setComputerStreamPrefs: (runnerId, prefs) => {
    const key = runnerId || 'default';
    set((s) => {
      const prev = s.computerStreamPrefs[key] || { displayId: '', resolutionKey: 'native', fps: 30 };
      return {
        computerStreamPrefs: {
          ...s.computerStreamPrefs,
          [key]: { ...prev, ...prefs },
        },
      };
    });
  },

  startDisplaySession: async (req) => {
    const rid = get().selectedRunnerId;
    const sid = req.session_id || get().activeSessionId || 'default';
    if (!rid || !wsClient.connected) return null;
    try {
      const resp = await wsClient.requestRPC<typeof req & { session_id: string }, ComputerSessionState>(
        'display.session.start',
        { ...req, session_id: sid },
        { runner_id: rid, session_id: sid },
      );
      if (resp.payload) {
        const st = resp.payload;
        const targetSid = st.session_id || sid;
        set((s) => {
          const prev = s.computerStates[targetSid];
          return {
            computerStates: {
              ...s.computerStates,
              [targetSid]: {
                ...st,
                displays: st.displays && st.displays.length > 0 ? st.displays : prev?.displays,
                handoff: st.handoff !== undefined ? st.handoff : (prev?.handoff ?? null),
              },
            },
          };
        });
        return st;
      }
    } catch {
      // ignore transient RPC errors
    }
    return null;
  },

  stopDisplaySession: async (req) => {
    const rid = get().selectedRunnerId;
    const sid = req.session_id || get().activeSessionId || 'default';
    if (!rid || !wsClient.connected) return;
    try {
      await wsClient.requestRPC('display.session.stop', { ...req, session_id: sid }, { runner_id: rid, session_id: sid });
    } catch {
      // ignore
    }
  },

  updateDisplaySession: async (req) => {
    const { runner_id: overrideRunnerId, ...payload } = req;
    const rid = overrideRunnerId || get().selectedRunnerId;
    const sid = payload.session_id || get().activeSessionId || 'default';
    if (!rid || !wsClient.connected) return null;
    try {
      const resp = await wsClient.requestRPC<typeof payload & { session_id: string }, ComputerSessionState>(
        'display.session.update',
        { ...payload, session_id: sid },
        { runner_id: rid, session_id: sid },
      );
      if (resp.payload) {
        const st = resp.payload;
        const targetSid = st.session_id || sid;
        set((s) => {
          const prev = s.computerStates[targetSid];
          return {
            computerStates: {
              ...s.computerStates,
              [targetSid]: {
                ...st,
                displays: st.displays && st.displays.length > 0 ? st.displays : prev?.displays,
                handoff: st.handoff !== undefined ? st.handoff : (prev?.handoff ?? null),
              },
            },
          };
        });
        return st;
      }
    } catch {
      // ignore transient RPC errors
    }
    return null;
  },

  sendDisplayWebRTCOffer: async (offer) => {
    const rid = get().selectedRunnerId;
    const sid = offer.session_id || get().activeSessionId || 'default';
    if (!rid || !wsClient.connected) return null;
    try {
      const resp = await wsClient.requestRPC<typeof offer & { session_id: string; type: string }, { sdp: string; codec?: string }>(
        'display.webrtc.offer',
        { ...offer, session_id: sid, type: 'offer' },
        { runner_id: rid, session_id: sid },
      );
      return resp.payload || null;
    } catch {
      return null;
    }
  },

  sendDisplayWebRTCICE: (cand) => {
    const rid = get().selectedRunnerId;
    const sid = cand.session_id || get().activeSessionId || 'default';
    if (!rid || !wsClient.connected) return;
    wsClient.sendEnvelope('display.webrtc.ice', { ...cand, session_id: sid }, { runner_id: rid, session_id: sid });
  },

  clearBrowserError: (sessionId) => {
    set((s) => {
      if (!s.browserErrors[sessionId]) return s;
      const next = { ...s.browserErrors };
      delete next[sessionId];
      return { browserErrors: next };
    });
  },

  sendBrowserControl: async (req) => {
    const cur = get();
    const sid = req.session_id || cur.activeSessionId || 'default';
    const sessRunner = cur.browserStates[sid]?.runner_id || cur.sessions.find((s) => s.id === sid)?.runner_id;
    const rid = sessRunner || cur.selectedRunnerId;
    if (!rid || !wsClient.connected) return null;
    try {
      const resp = await wsClient.requestRPC<typeof req & { session_id: string }, BrowserSessionState>(
        'browser.control',
        { ...req, session_id: sid },
        { runner_id: rid, session_id: sid },
      );
      if (resp.payload) {
        const st = resp.payload;
        const targetSid = st.session_id || sid;
        set((s) => {
          const nextErrors = { ...s.browserErrors };
          delete nextErrors[sid];
          delete nextErrors[targetSid];
          const prevDiag = s.browserStates[targetSid]?.diagnostics;
          return {
            browserStates: {
              ...s.browserStates,
              [targetSid]: { ...st, diagnostics: st.diagnostics ?? prevDiag },
            },
            browserErrors: nextErrors,
          };
        });
        return st;
      }
    } catch (err) {
      if (req.action !== 'stream_stop' && req.action !== 'get_state') {
        const msg = err instanceof Error ? err.message : String(err || 'Browser action failed');
        set((s) => ({
          browserErrors: { ...s.browserErrors, [sid]: msg },
        }));
      }
    }
    return null;
  },

  sendBrowserInput: (ev) => {
    const cur = get();
    const sid = ev.session_id || cur.activeSessionId || 'default';
    const sessRunner = cur.browserStates[sid]?.runner_id || cur.sessions.find((s) => s.id === sid)?.runner_id;
    const rid = sessRunner || cur.selectedRunnerId;
    if (!rid || !wsClient.connected) return;
    wsClient.sendEnvelope('browser.input', { ...ev, session_id: sid }, { runner_id: rid, session_id: sid });
  },

  resolveBrowserHandoff: (sessionId, tabId, resumed) => {
    const cur = get();
    const sessRunner = cur.browserStates[sessionId]?.runner_id || cur.sessions.find((s) => s.id === sessionId)?.runner_id;
    const rid = sessRunner || cur.selectedRunnerId;
    if (!rid || !wsClient.connected) return;
    wsClient.sendEnvelope(
      'browser.handoff',
      { session_id: sessionId, tab_id: tabId, state: resumed ? 'resumed' : 'cancelled', resumed },
      { runner_id: rid, session_id: sessionId },
    );
    set((s) => {
      const prev = s.browserStates[sessionId];
      if (!prev) return {};
      return {
        browserStates: {
          ...s.browserStates,
          [sessionId]: { ...prev, handoff: null, human_control: false },
        },
      };
    });
  },

  probeRunnerBrowser: async (runnerId) => {
    if (!runnerId) return null;
    try {
      const resp = await wsClient.requestRPC<Record<string, never>, BrowserProbeResult>(
        'browser.probe',
        {},
        { runner_id: runnerId },
      );
      if (resp.payload) {
        set((s) => ({ browserProbes: { ...s.browserProbes, [runnerId]: resp.payload! } }));
        return resp.payload;
      }
    } catch (err) {
      const errRes: BrowserProbeResult = { status: 'error', error: String(err) };
      set((s) => ({ browserProbes: { ...s.browserProbes, [runnerId]: errRes } }));
      return errRes;
    }
    return null;
  },

  installRunnerBrowser: async (runnerId, mirror) => {
    if (!runnerId) return null;
    set((s) => ({ browserInstalling: { ...s.browserInstalling, [runnerId]: true } }));
    try {
      const resp = await wsClient.requestRPC<{ mirror?: string }, BrowserProbeResult>(
        'browser.install',
        { mirror: mirror || undefined },
        { runner_id: runnerId },
        300000,
      );
      if (resp.payload) {
        set((s) => ({ browserProbes: { ...s.browserProbes, [runnerId]: resp.payload! } }));
        return resp.payload;
      }
    } catch (err) {
      const errRes: BrowserProbeResult = { status: 'error', error: String(err) };
      set((s) => ({ browserProbes: { ...s.browserProbes, [runnerId]: errRes } }));
      return errRes;
    } finally {
      set((s) => ({ browserInstalling: { ...s.browserInstalling, [runnerId]: false } }));
    }
    return null;
  },

  clearRunnerBrowserData: async (runnerId, mode) => {
    if (!runnerId) return false;
    try {
      await wsClient.requestRPC('browser.clear_data', { mode }, { runner_id: runnerId });
      return true;
    } catch {
      return false;
    }
  },

  triggerRunnerUpdate: async (runnerId, opts) => {
    try {
      await apiFetch(`/api/v1/runners/${encodeURIComponent(runnerId)}/update`, {
        method: 'POST',
        body: JSON.stringify({
          mode: opts?.mode,
          force: opts?.force,
        }),
      });
      await get().refreshInitialData();
      return { ok: true };
    } catch (err) {
      return { ok: false, error: err instanceof Error ? err.message : String(err) };
    }
  },

  triggerAllRunnersUpdate: async (opts) => {
    try {
      const resp = await apiFetch<{
        triggered?: Array<{ runner_id: string }>;
        skipped?: Array<{ runner_id: string; reason: string }>;
      }>('/api/v1/runners/update-all', {
        method: 'POST',
        body: JSON.stringify({
          mode: opts?.mode,
          force: opts?.force,
        }),
      });
      await get().refreshInitialData();
      return {
        ok: true,
        triggered: resp?.triggered?.length ?? 0,
        skipped: resp?.skipped?.length ?? 0,
      };
    } catch (err) {
      return { ok: false, error: err instanceof Error ? err.message : String(err) };
    }
  },

  setDraftWorktreeConfig: (patch) => set(patch),

  startNewConversationInWorktree: (wt) => {
    get().startNewSession(wt.runner_id, wt.repo_root_path);
    set({
      selectedRunnerId: wt.runner_id,
      selectedWorkspacePath: wt.repo_root_path,
      draftWorktreeMode: 'worktree',
      draftWorktreeId: wt.id,
      draftWorktreeName: wt.name,
      draftWorktreeBaseRef: wt.base_ref || '',
    });
  },

  loadWorktrees: async (opts) => {
    const params = new URLSearchParams();
    if (opts?.runnerId) params.set('runner_id', opts.runnerId);
    if (opts?.repoRootPath) params.set('repo_root_path', opts.repoRootPath);
    if (opts?.reconcile) params.set('reconcile', '1');
    if (opts?.includeExternal) params.set('include_external', '1');
    const qs = params.toString();
    const list = await apiFetch<WorktreeRecord[]>(`/api/v1/worktrees${qs ? `?${qs}` : ''}`).catch(() => []);
    if (!opts?.repoRootPath && !opts?.runnerId) {
      set({ worktrees: list || [] });
    } else if (Array.isArray(list)) {
      set((state) => {
        const fetchedIds = new Set(list.map((w) => w.id));
        const kept = state.worktrees.filter((w) => {
          if (fetchedIds.has(w.id)) return false;
          if (opts?.runnerId && w.runner_id !== opts.runnerId) return true;
          if (opts?.repoRootPath && w.repo_root_path !== opts.repoRootPath) return true;
          return false;
        });
        return { worktrees: [...list, ...kept] };
      });
    }
    return list || [];
  },

  loadWorktreeRefs: async (runnerId, repoPath) => {
    if (!runnerId || !repoPath) return null;
    try {
      const qs = new URLSearchParams({ runner_id: runnerId, repo_path: repoPath }).toString();
      return await apiFetch<RepoRefsInfo>(`/api/v1/worktrees/refs?${qs}`);
    } catch {
      return null;
    }
  },

  loadWorktreeSettings: async () => {
    try {
      const cfg = await apiFetch<WorktreeSettings>('/api/v1/settings/worktrees');
      set({ worktreeSettings: cfg });
      return cfg;
    } catch {
      return null;
    }
  },

  saveWorktreeSettings: async (cfg) => {
    const saved = await apiFetch<WorktreeSettings>('/api/v1/settings/worktrees', {
      method: 'PUT',
      body: JSON.stringify(cfg),
    });
    set({ worktreeSettings: saved });
    return saved;
  },

  createWorktree: async (req) => {
    const created = await apiFetch<WorktreeRecord>('/api/v1/worktrees', {
      method: 'POST',
      body: JSON.stringify(req),
    });
    set((state) => ({
      worktrees: [created, ...state.worktrees.filter((w) => w.id !== created.id)],
    }));
    return created;
  },

  updateWorktreeMeta: async (id, patch) => {
    try {
      const updated = await apiFetch<WorktreeRecord>(`/api/v1/worktrees/${encodeURIComponent(id)}`, {
        method: 'PATCH',
        body: JSON.stringify(patch),
      });
      set((state) => ({
        worktrees: state.worktrees.map((w) => (w.id === id ? { ...w, ...updated } : w)),
      }));
      return updated;
    } catch {
      return null;
    }
  },

  removeWorktree: async (id, opts) => {
    try {
      const qs = new URLSearchParams();
      if (opts?.force) qs.set('force', '1');
      if (opts?.deleteBranch === false) qs.set('delete_branch', '0');
      const query = qs.toString();
      await apiFetch(`/api/v1/worktrees/${encodeURIComponent(id)}${query ? `?${query}` : ''}`, {
        method: 'DELETE',
      });
      set((state) => ({
        worktrees: state.worktrees.filter((w) => w.id !== id),
      }));
      return { ok: true };
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      const conflict = msg.includes('pass force=true') || msg.includes('409');
      return { ok: false, conflict, error: msg };
    }
  },

  pruneWorktrees: async (runnerId, repoPath, scope = 'merged') => {
    try {
      const res = await apiFetch<WorktreePruneResult>('/api/v1/worktrees/prune', {
        method: 'POST',
        body: JSON.stringify({ runner_id: runnerId, repo_path: repoPath || '', scope }),
      });
      if (res?.removed_ids?.length) {
        const removedSet = new Set(res.removed_ids);
        set((state) => ({
          worktrees: state.worktrees.filter((w) => !removedSet.has(w.id)),
        }));
      }
      return res;
    } catch {
      return null;
    }
  },

  retryWorktreeSetup: async (id) => {
    try {
      const updated = await apiFetch<WorktreeRecord>(`/api/v1/worktrees/${encodeURIComponent(id)}/retry-setup`, {
        method: 'POST',
      });
      set((state) => ({
        worktrees: state.worktrees.map((w) => (w.id === id ? { ...w, ...updated } : w)),
      }));
      return updated;
    } catch {
      return null;
    }
  },

  materializeWorktreeBranch: async (id, branchName) => {
    try {
      const updated = await apiFetch<WorktreeRecord>(`/api/v1/worktrees/${encodeURIComponent(id)}/branch`, {
        method: 'POST',
        body: JSON.stringify({ branch_name: branchName || '' }),
      });
      set((state) => ({
        worktrees: state.worktrees.map((w) => (w.id === id ? { ...w, ...updated } : w)),
      }));
      return updated;
    } catch {
      return null;
    }
  },

  setWorktreeDiffMode: async (mode) => {
    set({ worktreeDiffMode: mode });
    const s = get();
    const sess = s.sessions.find((it) => it.id === s.activeSessionId);
    if (sess?.worktree_id && mode === 'branch_vs_base') {
      await get().loadWorktreeDiff(sess.worktree_id, 'branch_vs_base');
    } else {
      set({ worktreeDiffMeta: null });
      await get().refreshGitSummary(true);
    }
  },

  loadWorktreeDiff: async (id, mode = 'branch_vs_base', relPath) => {
    set({ gitDiffLoading: true });
    try {
      const qs = new URLSearchParams({ mode });
      if (relPath) qs.set('rel_path', relPath);
      const res = await apiFetch<WorktreeDiffBaseResult>(`/api/v1/worktrees/${encodeURIComponent(id)}/diff?${qs.toString()}`);
      set({
        gitDiffLoading: false,
        gitSummary: res.summary,
        worktreeDiffMode: mode === 'working' ? 'working' : 'branch_vs_base',
        worktreeDiffMeta: {
          base_ref: res.base_ref,
          base_commit: res.base_commit,
          ahead_count: res.ahead_count,
          behind_count: res.behind_count,
        },
      });
      return res;
    } catch {
      set({ gitDiffLoading: false });
      return null;
    }
  },

  applyWorktree: async (id, opts) => {
    return apiFetch<WorktreeApplyResult>(`/api/v1/worktrees/${encodeURIComponent(id)}/apply`, {
      method: 'POST',
      body: JSON.stringify(opts || {}),
    });
  },

  syncWorktreeBase: async (id, opts) => {
    const res = await apiFetch<WorktreeSyncBaseResult>(`/api/v1/worktrees/${encodeURIComponent(id)}/sync-base`, {
      method: 'POST',
      body: JSON.stringify(opts || {}),
    });
    if (res.worktree) {
      set((state) => ({
        worktrees: state.worktrees.map((w) => (w.id === id ? { ...w, ...res.worktree! } : w)),
      }));
    }
    return res;
  },

  mergeWorktree: async (id, opts) => {
    const res = await apiFetch<WorktreeMergeResult>(`/api/v1/worktrees/${encodeURIComponent(id)}/merge`, {
      method: 'POST',
      body: JSON.stringify(opts || {}),
    });
    if (res.ok && res.removed) {
      set((state) => ({ worktrees: state.worktrees.filter((w) => w.id !== id) }));
    } else if (res.worktree) {
      set((state) => ({
        worktrees: state.worktrees.map((w) => (w.id === id ? { ...w, ...res.worktree! } : w)),
      }));
    }
    return res;
  },

  pushWorktree: async (id, opts) => {
    const res = await apiFetch<WorktreePushResult>(`/api/v1/worktrees/${encodeURIComponent(id)}/push`, {
      method: 'POST',
      body: JSON.stringify(opts || {}),
    });
    if (res.worktree) {
      set((state) => ({
        worktrees: state.worktrees.map((w) => (w.id === id ? { ...w, ...res.worktree! } : w)),
      }));
    }
    return res;
  },

  createWorktreePR: async (id, opts) => {
    const res = await apiFetch<WorktreePRResult>(`/api/v1/worktrees/${encodeURIComponent(id)}/pr`, {
      method: 'POST',
      body: JSON.stringify(opts || {}),
    });
    if (res.worktree) {
      set((state) => ({
        worktrees: state.worktrees.map((w) => (w.id === id ? { ...w, ...res.worktree! } : w)),
      }));
    }
    return res;
  },

  refreshWorktreePR: async (id) => {
    try {
      const res = await apiFetch<WorktreePRResult>(`/api/v1/worktrees/${encodeURIComponent(id)}/pr`);
      if (res.worktree) {
        set((state) => ({
          worktrees: state.worktrees.map((w) => (w.id === id ? { ...w, ...res.worktree! } : w)),
        }));
      }
      return res;
    } catch {
      return null;
    }
  },

  handoffSession: async (sessionId, req) => {
    const srcSess = get().sessions.find((it) => it.id === sessionId);
    const preserveSession = Boolean(req.preserve_session || isACP(srcSess?.provider_id));
    const res = await apiFetch<WorktreeHandoffResult>(`/api/v1/sessions/${encodeURIComponent(sessionId)}/handoff`, {
      method: 'POST',
      body: JSON.stringify({
        ...req,
        ...(preserveSession ? { preserve_session: true } : {}),
      }),
    });
    if (res.ok) {
      if (res.session_preserved || preserveSession) {
        if (res.worktree) {
          set((state) => ({
            worktrees: [res.worktree!, ...state.worktrees.filter((w) => w.id !== res.worktree!.id)],
          }));
        }
        const runnerId = srcSess?.runner_id || get().selectedRunnerId;
        const targetWorkspace =
          res.worktree?.worktree_path || res.workspace_path || res.project_path || get().selectedWorkspacePath;
        if (res.worktree) {
          get().startNewConversationInWorktree(res.worktree);
        } else {
          get().startNewSession(runnerId, targetWorkspace);
          set({
            selectedRunnerId: runnerId,
            selectedWorkspacePath: targetWorkspace,
            draftWorktreeMode: 'local',
            draftWorktreeId: '',
            draftWorktreeName: '',
            draftWorktreeBaseRef: '',
            draftWorktreeCarryDirty: false,
          });
        }
        if (srcSess) {
          const nextProviderId = srcSess.provider_id || get().selectedProviderId;
          const nextModelId = srcSess.model_id || get().selectedModelId;
          const nextEffort = decodeStoredEffort(srcSess.thinking_effort) ?? get().thinkingEffort;
          const nextAcpMode = srcSess.acp_mode || '';
          persistDraftModel(nextProviderId, nextModelId);
          const handoffCanonicalWs =
            resolveCanonicalProjectPath(targetWorkspace, runnerId, {
              worktrees: get().worktrees,
              sessions: get().sessions,
            }) || targetWorkspace;
          const handoffScoped = recordScopedDraftModel(
            get().draftModelsByScope,
            runnerId,
            handoffCanonicalWs,
            nextProviderId,
            nextModelId,
          );
          if (handoffScoped !== get().draftModelsByScope) {
            persistDraftModelsByScope(handoffScoped);
          }
          safeStorageSet(DRAFT_EFFORT_STORAGE_KEY, encodeStoredEffort(nextEffort));
          if (nextAcpMode) safeStorageSet(DRAFT_ACP_MODE_STORAGE_KEY, nextAcpMode);
          else safeStorageRemove(DRAFT_ACP_MODE_STORAGE_KEY);

          const agentId = nextProviderId.startsWith('acp:') ? nextProviderId.slice(4) : '';
          const acpCfg = agentId
            ? get().acpAgents.find((a) => a.runner_id === runnerId && a.agent_id === agentId)
            : undefined;
          const canReadSessions = Boolean(acpCfg?.tools?.includes('sessions'));
          const curDraft = get().composerText;
          let nextComposerPatch: { composerText: string; composerSessionRefs: Record<string, string> } | null = null;
          if (canReadSessions && !curDraft.trim()) {
            const wire = `#${srcSess.id} `;
            const converted = wireTextToComposerDisplay(wire, get().sessions);
            persistComposerDraft('', wire);
            nextComposerPatch = {
              composerText: converted.text,
              composerSessionRefs: { ...get().composerSessionRefs, ...converted.refMap },
            };
          }

          set((state) => ({
            selectedProviderId: nextProviderId,
            selectedModelId: nextModelId,
            draftProviderId: nextProviderId,
            draftModelId: nextModelId,
            draftModelsByScope: handoffScoped,
            thinkingEffort: nextEffort,
            draftThinkingEffort: nextEffort,
            acpMode: nextAcpMode,
            ...(nextComposerPatch || {}),
            selectedWorkspacePath: targetWorkspace || state.selectedWorkspacePath,
          }));
        }
        void get().refreshGitSummary(true);
        const locale = get().locale;
        const targetLabel = res.worktree?.branch_name || res.worktree?.name || '';
        get().pushNotificationToast({
          kind: 'task_completed',
          sessionId: '',
          title:
            res.direction === 'to_local'
              ? formatMsg(locale, 'worktree.acpHandoffToLocalTitle')
              : formatMsg(locale, 'worktree.acpHandoffToWorktreeTitle'),
          body:
            res.direction === 'to_local'
              ? formatMsg(locale, 'worktree.acpHandoffToLocalBody')
              : formatMsg(locale, 'worktree.acpHandoffToWorktreeBody', {
                  branch: targetLabel || formatMsg(locale, 'worktree.detached'),
                }),
        });
      } else {
        set((state) => ({
          sessions: state.sessions.map((it) =>
            it.id === sessionId
              ? {
                  ...it,
                  workspace_path: res.workspace_path,
                  worktree_id: res.worktree_id || '',
                  project_path: res.project_path || it.project_path,
                }
              : it,
          ),
          ...(state.activeSessionId === sessionId ? { selectedWorkspacePath: res.workspace_path } : {}),
          ...(res.worktree
            ? { worktrees: [res.worktree, ...state.worktrees.filter((w) => w.id !== res.worktree!.id)] }
            : {}),
        }));
        if (get().activeSessionId === sessionId) {
          void get().refreshGitSummary(true);
        }
      }
    }
    return res;
  },
}));
