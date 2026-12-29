import { create } from 'zustand';
import {
  apiFetch,
  applySessionEvent,
  applySessionEvents,
  DEFAULT_LOCALE,
  emptyStreamState,
  isSupportedLocale,
  resolveEffectiveEffort,
  safeStorageGet,
  safeStorageRemove,
  safeStorageSet,
  sealRunningItems,
  setRuntimeAuthToken,
  setRuntimeServerUrl,
  wsClient,
  type BrowseDirsResult,
  type ChatImageBlock,
  type Envelope,
  type LocaleCode,
  type ModelMeta,
  type PluginRecord,
  type RawSessionEventRow,
  type RunnerRecord,
  type SessionRecord,
  type SessionStreamState,
  type SkillRecord,
  type ThinkingEffort,
  type WorkflowRecord,
} from '@nex/shared';
import type { ThemePreference } from '@/theme/ThemeProvider';
import { hydrateNativeStorage } from '@/platform/storage';

export type MobilePermissionMode = SessionRecord['permission_mode'];

export interface SavedServerProfile {
  id: string;
  name: string;
  url: string;
  token?: string;
  lastUsedAt: number;
}

export interface RecentWorkspaceEntry {
  runnerId: string;
  path: string;
}

export interface MobileComposerAttachment {
  id: string;
  uri: string;
  mimeType: string;
  dataB64: string;
}

function appendOptimisticUserTurn(
  cur: SessionStreamState | undefined,
  text: string,
  images?: ChatImageBlock[],
): SessionStreamState {
  const base = cur || emptyStreamState();
  return {
    ...base,
    running: true,
    items: [
      ...base.items,
      {
        id: `opt_usr_${Date.now()}_${Math.random().toString(36).slice(2, 6)}`,
        role: 'user',
        text,
        thinking: '',
        images,
        toolCalls: [],
        optimistic: true,
      },
    ],
  };
}

export interface MobileState {
  hydrated: boolean;
  connected: boolean;
  connecting: boolean;
  serverUrl: string;
  savedServers: SavedServerProfile[];
  authEnabled: boolean;
  authenticated: boolean;
  authError: string;
  locale: LocaleCode;
  themePreference: ThemePreference;
  expandThinking: boolean;

  runners: RunnerRecord[];
  models: ModelMeta[];
  sessions: SessionRecord[];
  skills: SkillRecord[];
  plugins: PluginRecord[];
  workflows: WorkflowRecord[];
  recentWorkspaces: RecentWorkspaceEntry[];
  activeSessionId: string;
  selectedRunnerId: string;
  selectedWorkspacePath: string;
  selectedProviderId: string;
  selectedModelId: string;
  thinkingEffort: ThinkingEffort;
  permissionMode: MobilePermissionMode;

  streams: Record<string, SessionStreamState>;
  unreadSessionIds: Record<string, boolean>;
  errorSessionIds: Record<string, boolean>;
  loadingSessionId: string;
  errorBanner: string;

  bootstrap: () => Promise<void>;
  connectToServer: (
    url: string,
    opts?: { name?: string; token?: string },
  ) => Promise<{ ok: boolean; needsLogin?: boolean; error?: string }>;
  switchServer: (profile: SavedServerProfile) => Promise<{ ok: boolean; needsLogin?: boolean; error?: string }>;
  loginWithPassword: (password: string) => Promise<{ ok: boolean; error?: string }>;
  logout: () => Promise<void>;
  disconnectServer: () => void;
  removeSavedServer: (id: string) => void;
  setLocale: (locale: LocaleCode) => void;
  setThemePreference: (pref: ThemePreference) => void;
  setExpandThinking: (v: boolean) => void;

  refreshAll: () => Promise<void>;
  selectSession: (sessionId: string) => Promise<void>;
  loadOlderEvents: (sessionId: string) => Promise<void>;
  startNewChat: (runnerId?: string, workspacePath?: string) => void;
  selectRunner: (runnerId: string, workspacePath?: string) => void;
  selectWorkspace: (path: string, runnerId?: string) => void;
  browseRunnerDirs: (runnerId: string, path?: string) => Promise<BrowseDirsResult | null>;
  searchWorkspaceFiles: (query: string) => Promise<string[]>;
  listWorkspaceWorkflows: () => Promise<WorkflowRecord[]>;
  selectModel: (providerId: string, modelId: string) => void;
  setThinkingEffort: (effort: ThinkingEffort) => void;
  setPermissionMode: (mode: MobilePermissionMode) => void;
  sendMessage: (text: string, attachments?: MobileComposerAttachment[]) => Promise<void>;
  abortActiveSession: () => void;
  resolveApproval: (
    approvalId: string,
    approved: boolean,
    opts?: { switchToFullAccess?: boolean; approveDirectory?: boolean; approveScope?: boolean },
  ) => void;
  resolveUIPrompt: (requestId: string, confirmed: boolean, value: string, canceled?: boolean) => void;
  onAppForeground: () => Promise<void>;
  clearErrorBanner: () => void;
}

const INITIAL_EVENTS_LIMIT = 400;
const OLDER_EVENTS_LIMIT = 400;
const UNREAD_STORAGE_KEY = 'nex.mobile.unreadSessions';
const DRAFT_EFFORT_STORAGE_KEY = 'nex.mobile.draftThinkingEffort';
const DRAFT_PERM_STORAGE_KEY = 'nex.mobile.draftPermissionMode';
let wsListenersBound = false;

function encodeStoredEffort(effort: ThinkingEffort): string {
  const clean = String(effort || '').trim();
  return clean === '' ? 'off' : clean;
}

function decodeStoredEffort(raw?: string | null): ThinkingEffort | undefined {
  if (raw == null) return undefined;
  const trimmed = raw.trim();
  if (!trimmed) return undefined;
  if (trimmed === 'off' || trimmed === 'none') return '';
  return trimmed as ThinkingEffort;
}

function normalizePermissionMode(raw?: string | null): MobilePermissionMode | undefined {
  if (raw === 'full_access' || raw === 'interactive' || raw === 'read_only' || raw === 'plan') {
    return raw;
  }
  return undefined;
}

function readDraftEffort(): ThinkingEffort {
  return decodeStoredEffort(safeStorageGet(DRAFT_EFFORT_STORAGE_KEY)) ?? 'medium';
}

function readDraftPermissionMode(): MobilePermissionMode {
  return normalizePermissionMode(safeStorageGet(DRAFT_PERM_STORAGE_KEY)) ?? 'interactive';
}

function loadUnreadMap(): Record<string, boolean> {
  const raw = safeStorageGet(UNREAD_STORAGE_KEY);
  if (!raw) return {};
  try {
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === 'object' ? (parsed as Record<string, boolean>) : {};
  } catch {
    return {};
  }
}

function persistUnreadMap(map: Record<string, boolean>): void {
  safeStorageSet(UNREAD_STORAGE_KEY, JSON.stringify(map));
}

function normalizeServerUrl(raw: string): string {
  const trimmed = raw.trim().replace(/\/+$/, '');
  if (!trimmed) return '';
  if (/^https?:\/\//i.test(trimmed)) return trimmed;
  return `https://${trimmed}`;
}

export function normalizeWorkspacePath(raw?: string): string {
  return (raw || '').trim().replace(/[\\/]+$/, '');
}

export function workspaceLeaf(raw?: string): string {
  const clean = normalizeWorkspacePath(raw);
  if (!clean) return '';
  const parts = clean.split(/[\\/]/).filter(Boolean);
  return parts[parts.length - 1] || clean;
}

export function parsePairingQR(raw: string): { url: string; token?: string; name?: string } | null {
  const s = raw.trim();
  if (!s) return null;
  try {
    if (/^nex:\/\//i.test(s)) {
      const normalized = s.replace(/^nex:\/\//i, 'https://nex.local/');
      const u = new URL(normalized);
      const target = u.searchParams.get('url') || u.searchParams.get('server') || u.searchParams.get('endpoint') || '';
      const token = u.searchParams.get('token') || u.searchParams.get('auth') || undefined;
      const name = u.searchParams.get('name') || undefined;
      if (target) return { url: normalizeServerUrl(target), token, name };
    }
    if (/^https?:\/\//i.test(s)) {
      const u = new URL(s);
      const token = u.searchParams.get('token') || undefined;
      const base = `${u.protocol}//${u.host}${u.pathname === '/' ? '' : u.pathname}`.replace(/\/+$/, '');
      return { url: base, token };
    }
  } catch {
    return null;
  }
  return null;
}

function loadSavedServerTokens(): Record<string, string> {
  const raw = safeStorageGet('nex.mobile.serverTokens');
  if (!raw) return {};
  try {
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === 'object' ? (parsed as Record<string, string>) : {};
  } catch {
    return {};
  }
}

function persistSavedServerTokens(tokens: Record<string, string>): void {
  safeStorageSet('nex.mobile.serverTokens', JSON.stringify(tokens));
}

function loadSavedServers(): SavedServerProfile[] {
  const raw = safeStorageGet('nex.mobile.servers');
  if (!raw) return [];
  try {
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    const tokens = loadSavedServerTokens();
    return parsed.map((srv: SavedServerProfile) => ({
      ...srv,
      // Prefer encrypted SecureStore token map; keep legacy inline token for one-time migration
      token: tokens[srv.url] || srv.token,
    }));
  } catch {
    return [];
  }
}

function persistSavedServers(list: SavedServerProfile[]): void {
  const trimmed = list.slice(0, 12);
  // Store tokens ONLY in SecureStore (`nex.mobile.serverTokens`), never plaintext in AsyncStorage
  const tokenMap = loadSavedServerTokens();
  const activeUrls = new Set(trimmed.map((s) => s.url));
  for (const k of Object.keys(tokenMap)) {
    if (!activeUrls.has(k)) delete tokenMap[k];
  }
  const stripped = trimmed.map(({ token, ...rest }) => {
    if (token) tokenMap[rest.url] = token;
    return rest;
  });
  persistSavedServerTokens(tokenMap);
  safeStorageSet('nex.mobile.servers', JSON.stringify(stripped));
}

function loadRecentWorkspaces(): RecentWorkspaceEntry[] {
  const raw = safeStorageGet('nex.mobile.recentWorkspaces');
  if (!raw) return [];
  try {
    const parsed = JSON.parse(raw);
    return Array.isArray(parsed) ? parsed : [];
  } catch {
    return [];
  }
}

function persistRecentWorkspaces(list: RecentWorkspaceEntry[]): void {
  safeStorageSet('nex.mobile.recentWorkspaces', JSON.stringify(list.slice(0, 30)));
}

function recordRecentWorkspace(
  list: RecentWorkspaceEntry[],
  runnerId: string,
  path: string,
): RecentWorkspaceEntry[] {
  const clean = normalizeWorkspacePath(path);
  if (!runnerId || !clean) return list;
  const next = [{ runnerId, path: clean }, ...list.filter((e) => !(e.runnerId === runnerId && e.path === clean))];
  persistRecentWorkspaces(next);
  return next;
}

function makeSessionId(): string {
  const rand = Math.random().toString(36).slice(2, 10) + Date.now().toString(36);
  return `sess_${rand}`;
}

function deriveTitle(text: string): string {
  const first = text.trim().split('\n')[0] || 'New task';
  return first.length > 48 ? `${first.slice(0, 48)}…` : first;
}

function bindWSListeners(set: (fn: (s: MobileState) => Partial<MobileState>) => void, get: () => MobileState) {
  if (wsListenersBound) return;
  wsListenersBound = true;

  wsClient.onStatus((isConn) => {
    set(() => ({ connected: isConn }));
    if (isConn) {
      const activeId = get().activeSessionId;
      if (activeId) {
        const lastSeq = get().streams[activeId]?.lastSeq || 0;
        wsClient.sendEnvelope('client.subscribe', { session_id: activeId, last_seen_seq: lastSeq });
      }
      void get().refreshAll();
    }
  });

  wsClient.onFrame((env: Envelope) => {
    if (env.type === 'error') {
      const errMsg = String((env.payload as { error?: string } | undefined)?.error || 'Server error');
      const sid = env.session_id || get().activeSessionId;
      set((prev) => {
        const nextErrors = sid ? { ...prev.errorSessionIds, [sid]: true } : prev.errorSessionIds;
        const curStream = sid ? prev.streams[sid] : undefined;
        return {
          errorBanner: errMsg,
          errorSessionIds: nextErrors,
          ...(sid && curStream
            ? {
                streams: {
                  ...prev.streams,
                  [sid]: {
                    ...curStream,
                    running: false,
                    lastError: errMsg,
                    items: sealRunningItems(curStream.items),
                  },
                },
                sessions: prev.sessions.map((s) => (s.id === sid ? { ...s, status: 'error' } : s)),
              }
            : {}),
        };
      });
      return;
    }

    if (env.type === 'session.event') {
      const ev = env.payload as RawSessionEventRow;
      if (!ev || !ev.session_id) return;
      const sid = ev.session_id;
      set((prev) => {
        if (ev.event_type === 'session_title_updated') {
          const newTitle = String((ev.payload || {}).title || '').trim();
          if (!newTitle) return {};
          return {
            sessions: prev.sessions.map((s) => (s.id === sid ? { ...s, title: newTitle } : s)),
          };
        }

        if (ev.event_type === 'permission_mode_changed') {
          // A replayed approval must not overwrite a newer composer choice.
          const stream = prev.streams[sid] || emptyStreamState();
          if (ev.seq > 0 && ev.seq <= stream.lastSeq) return {};
          const mode = normalizePermissionMode(
            (ev.payload as { permission_mode?: string } | undefined)?.permission_mode,
          );
          if (!mode) return {};
          return {
            streams: { ...prev.streams, [sid]: applySessionEvent(stream, env.runner_id || prev.selectedRunnerId, ev) },
            sessions: prev.sessions.map((s) => (s.id === sid ? { ...s, permission_mode: mode } : s)),
            ...(prev.activeSessionId === sid ? { permissionMode: mode } : {}),
          };
        }

        const curStream = prev.streams[sid] || emptyStreamState();
        const nextStream = applySessionEvent(curStream, env.runner_id || prev.selectedRunnerId, ev);
        let nextUnread = prev.unreadSessionIds;
        let nextErrors = prev.errorSessionIds;

        const isErrorEvent = ev.event_type === 'agent_error' || ev.event_type === 'error';
        if (ev.event_type === 'agent_start' && prev.errorSessionIds[sid]) {
          nextErrors = { ...prev.errorSessionIds };
          delete nextErrors[sid];
        } else if (isErrorEvent && !prev.errorSessionIds[sid]) {
          nextErrors = { ...prev.errorSessionIds, [sid]: true };
        }

        if ((ev.event_type === 'agent_end' || isErrorEvent) && prev.activeSessionId !== sid && !prev.unreadSessionIds[sid]) {
          nextUnread = { ...prev.unreadSessionIds, [sid]: true };
          persistUnreadMap(nextUnread);
        }

        const sessions = prev.sessions.map((s) => {
          if (s.id !== sid) return s;
          if (ev.event_type === 'agent_start') return { ...s, status: 'running', updated_at: Date.now() };
          if (isErrorEvent) return { ...s, status: 'error', updated_at: Date.now() };
          if (ev.event_type === 'agent_end') {
            return { ...s, status: 'idle', updated_at: Date.now() };
          }
          return s;
        });

        return {
          streams: { ...prev.streams, [sid]: nextStream },
          sessions,
          ...(nextUnread !== prev.unreadSessionIds ? { unreadSessionIds: nextUnread } : {}),
          ...(nextErrors !== prev.errorSessionIds ? { errorSessionIds: nextErrors } : {}),
        };
      });
      return;
    }

    if (env.type === 'runner.status') {
      void apiFetch<RunnerRecord[]>('/api/v1/runners')
        .then((runners) => set(() => ({ runners: runners || [] })))
        .catch(() => {});
    }
  });
}

export const useMobileStore = create<MobileState>((set, get) => ({
  hydrated: false,
  connected: false,
  connecting: false,
  serverUrl: '',
  savedServers: [],
  authEnabled: false,
  authenticated: false,
  authError: '',
  locale: DEFAULT_LOCALE,
  themePreference: 'system',
  expandThinking: false,

  runners: [],
  models: [],
  sessions: [],
  skills: [],
  plugins: [],
  workflows: [],
  recentWorkspaces: [],
  activeSessionId: '',
  selectedRunnerId: '',
  selectedWorkspacePath: '',
  selectedProviderId: '',
  selectedModelId: '',
  thinkingEffort: 'medium',
  permissionMode: 'interactive',

  streams: {},
  unreadSessionIds: {},
  errorSessionIds: {},
  loadingSessionId: '',
  errorBanner: '',

  bootstrap: async () => {
    await hydrateNativeStorage();
    bindWSListeners(set, get);

    const savedUrl = safeStorageGet('nex.server.url') || '';
    const savedToken = safeStorageGet('nex.auth.token') || '';
    const savedServers = loadSavedServers();
    const recentWorkspaces = loadRecentWorkspaces();
    const unreadSessionIds = loadUnreadMap();
    const rawLocale = safeStorageGet('nex.mobile.locale') || '';
    const locale: LocaleCode = isSupportedLocale(rawLocale) ? rawLocale : DEFAULT_LOCALE;
    const rawTheme = safeStorageGet('nex.mobile.theme');
    const themePreference: ThemePreference =
      rawTheme === 'dark' || rawTheme === 'light' || rawTheme === 'system' ? rawTheme : 'system';
    const expandThinking = safeStorageGet('nex.mobile.expandThinking') === '1';
    const savedWorkspacePath = safeStorageGet('nex.mobile.selectedWorkspacePath') || '';
    const draftEffort = readDraftEffort();
    const draftPerm = readDraftPermissionMode();

    set({
      serverUrl: savedUrl,
      savedServers,
      recentWorkspaces,
      unreadSessionIds,
      locale,
      themePreference,
      expandThinking,
      selectedWorkspacePath: savedWorkspacePath,
      thinkingEffort: draftEffort,
      permissionMode: draftPerm,
    });

    if (savedUrl) {
      await get().connectToServer(savedUrl, { token: savedToken || undefined });
    }
    set({ hydrated: true });
  },

  connectToServer: async (rawUrl, opts) => {
    const url = normalizeServerUrl(rawUrl);
    if (!url) return { ok: false, error: 'Server URL is required' };

    const switching = Boolean(get().serverUrl && get().serverUrl !== url);
    if (switching) {
      wsClient.disconnect();
    }

    const existingProfile = get().savedServers.find((p) => p.url === url);
    const effectiveToken = opts?.token !== undefined ? opts.token : existingProfile?.token || '';

    set({
      connecting: true,
      authError: '',
      errorBanner: '',
      ...(switching
        ? {
            connected: false,
            runners: [],
            models: [],
            sessions: [],
            activeSessionId: '',
            selectedRunnerId: '',
            selectedWorkspacePath: '',
            streams: {},
          }
        : {}),
    });

    setRuntimeServerUrl(url);
    safeStorageSet('nex.server.url', url);
    if (effectiveToken) {
      setRuntimeAuthToken(effectiveToken);
      safeStorageSet('nex.auth.token', effectiveToken);
    } else if (switching) {
      setRuntimeAuthToken('');
      safeStorageRemove('nex.auth.token');
    }

    try {
      const st = await apiFetch<{ enabled: boolean; authenticated: boolean }>('/api/v1/auth/status');
      const existing = get().savedServers;
      const hostLabel = (() => {
        try {
          return new URL(url).host;
        } catch {
          return url;
        }
      })();
      const nextProfile: SavedServerProfile = {
        id: url,
        name: opts?.name?.trim() || existingProfile?.name || hostLabel,
        url,
        token: effectiveToken || existingProfile?.token,
        lastUsedAt: Date.now(),
      };
      const updatedServers = [nextProfile, ...existing.filter((p) => p.url !== url)];
      persistSavedServers(updatedServers);

      const authed = !st.enabled || st.authenticated;
      set({
        connecting: false,
        serverUrl: url,
        savedServers: updatedServers,
        authEnabled: Boolean(st.enabled),
        authenticated: authed,
      });

      if (authed) {
        wsClient.connect();
        await get().refreshAll();
        return { ok: true, needsLogin: false };
      }
      return { ok: true, needsLogin: true };
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      set({ connecting: false, authError: msg });
      return { ok: false, error: msg };
    }
  },

  switchServer: async (profile) => {
    return get().connectToServer(profile.url, { name: profile.name, token: profile.token });
  },

  loginWithPassword: async (password) => {
    set({ connecting: true, authError: '' });
    try {
      const res = await apiFetch<{ ok?: boolean; token?: string }>('/api/v1/auth/login', {
        method: 'POST',
        body: JSON.stringify({ password }),
      });
      const currentUrl = get().serverUrl;
      if (res.token) {
        setRuntimeAuthToken(res.token);
        safeStorageSet('nex.auth.token', res.token);
        // Save per-server token so switching back later works seamlessly
        const updatedServers = get().savedServers.map((srv) =>
          srv.url === currentUrl ? { ...srv, token: res.token, lastUsedAt: Date.now() } : srv,
        );
        persistSavedServers(updatedServers);
        set({ savedServers: updatedServers });
      }
      set({ connecting: false, authenticated: true, authError: '' });
      wsClient.connect();
      await get().refreshAll();
      return { ok: true };
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      set({ connecting: false, authError: msg });
      return { ok: false, error: msg };
    }
  },

  logout: async () => {
    try {
      await apiFetch('/api/v1/auth/logout', { method: 'POST' });
    } catch {
      // ignore logout error
    }
    wsClient.disconnect();
    setRuntimeAuthToken('');
    safeStorageRemove('nex.auth.token');
    set({
      connected: false,
      authenticated: false,
      sessions: [],
      runners: [],
      activeSessionId: '',
      streams: {},
    });
  },

  disconnectServer: () => {
    wsClient.disconnect();
    setRuntimeAuthToken('');
    setRuntimeServerUrl('');
    safeStorageRemove('nex.server.url');
    safeStorageRemove('nex.auth.token');
    set({
      connected: false,
      authenticated: false,
      serverUrl: '',
      sessions: [],
      runners: [],
      models: [],
      activeSessionId: '',
      selectedRunnerId: '',
      selectedWorkspacePath: '',
      streams: {},
    });
  },

  removeSavedServer: (id) => {
    const next = get().savedServers.filter((s) => s.id !== id);
    persistSavedServers(next);
    set({ savedServers: next });
  },

  setLocale: (locale) => {
    safeStorageSet('nex.mobile.locale', locale);
    set({ locale });
  },

  setThemePreference: (pref) => {
    safeStorageSet('nex.mobile.theme', pref);
    set({ themePreference: pref });
  },

  setExpandThinking: (v) => {
    safeStorageSet('nex.mobile.expandThinking', v ? '1' : '0');
    set({ expandThinking: v });
  },

  refreshAll: async () => {
    try {
      const [runners, models, sessions, skills, plugins, workflows] = await Promise.all([
        apiFetch<RunnerRecord[]>('/api/v1/runners').catch(() => [] as RunnerRecord[]),
        apiFetch<ModelMeta[]>('/api/v1/models').catch(() => [] as ModelMeta[]),
        apiFetch<SessionRecord[]>('/api/v1/sessions').catch(() => [] as SessionRecord[]),
        apiFetch<SkillRecord[]>('/api/v1/skills').catch(() => [] as SkillRecord[]),
        apiFetch<PluginRecord[]>('/api/v1/plugins').catch(() => [] as PluginRecord[]),
        apiFetch<WorkflowRecord[]>('/api/v1/workflows').catch(() => [] as WorkflowRecord[]),
      ]);
      const prev = get();
      const onlineRunners = (runners || []).filter((r) => r.status === 'online');
      const savedRunnerId = safeStorageGet('nex.mobile.selectedRunnerId') || '';
      const runnerPool = onlineRunners.length > 0 ? onlineRunners : runners || [];
      const chosenRunner =
        runnerPool.find((r) => r.id === prev.selectedRunnerId) ||
        runnerPool.find((r) => r.id === savedRunnerId) ||
        runnerPool[0];

      const enabledModels = models || [];
      const savedModelKey = safeStorageGet('nex.mobile.selectedModel') || '';
      const [savedProv, savedMod] = savedModelKey.split('::');
      const chosenModel =
        enabledModels.find((m) => m.provider_id === prev.selectedProviderId && m.id === prev.selectedModelId) ||
        enabledModels.find((m) => m.provider_id === savedProv && m.id === savedMod) ||
        enabledModels[0];

      // Pick a workspace belonging to chosenRunner if current workspace is unset
      const nextRunnerId = chosenRunner?.id || prev.selectedRunnerId;
      let nextWorkspace = prev.selectedWorkspacePath;
      if (!nextWorkspace && nextRunnerId) {
        const recentForRunner = prev.recentWorkspaces.find((rw) => rw.runnerId === nextRunnerId);
        const sessForRunner = (sessions || []).find((s) => s.runner_id === nextRunnerId && s.workspace_path);
        nextWorkspace =
          recentForRunner?.path ||
          sessForRunner?.workspace_path ||
          chosenRunner?.workspace_default ||
          '';
      }

      // Sync active session's server-persisted model, thinking effort & permission mode
      const nextActiveSessionId = prev.activeSessionId;
      const activeMeta = nextActiveSessionId
        ? (sessions || []).find((s) => s.id === nextActiveSessionId)
        : undefined;
      const syncedEffort = activeMeta
        ? decodeStoredEffort(activeMeta.thinking_effort) ?? prev.thinkingEffort
        : prev.thinkingEffort;
      const syncedPerm = activeMeta
        ? normalizePermissionMode(activeMeta.permission_mode) ?? prev.permissionMode
        : prev.permissionMode;

      set({
        runners: runners || [],
        models: enabledModels,
        sessions: sessions || [],
        skills: skills || [],
        plugins: plugins || [],
        workflows: workflows || [],
        selectedRunnerId: activeMeta?.runner_id || nextRunnerId,
        selectedWorkspacePath: activeMeta?.workspace_path || nextWorkspace,
        selectedProviderId: activeMeta?.provider_id || chosenModel?.provider_id || prev.selectedProviderId,
        selectedModelId: activeMeta?.model_id || chosenModel?.id || prev.selectedModelId,
        thinkingEffort: syncedEffort,
        permissionMode: syncedPerm,
      });

      if (!nextActiveSessionId) {
        const latest = (sessions || [])
          .filter((s) => !s.archived_at)
          .sort((a, b) => (b.updated_at || 0) - (a.updated_at || 0))[0];
        if (latest) {
          void get().selectSession(latest.id);
        }
      }
    } catch (err) {
      set({ errorBanner: err instanceof Error ? err.message : String(err) });
    }
  },

  selectSession: async (sessionId) => {
    if (!sessionId) return;
    const sess = get().sessions.find((s) => s.id === sessionId);
    const nextRunnerId = sess?.runner_id || get().selectedRunnerId;
    const nextWorkspace = sess?.workspace_path || get().selectedWorkspacePath;
    set((prev) => {
      let nextUnread = prev.unreadSessionIds;
      if (prev.unreadSessionIds[sessionId]) {
        nextUnread = { ...prev.unreadSessionIds };
        delete nextUnread[sessionId];
        persistUnreadMap(nextUnread);
      }
      const nextEffort =
        decodeStoredEffort(sess?.thinking_effort) ?? readDraftEffort();
      const nextPerm =
        normalizePermissionMode(sess?.permission_mode) ?? readDraftPermissionMode();
      return {
        activeSessionId: sessionId,
        loadingSessionId: sessionId,
        selectedRunnerId: nextRunnerId,
        selectedWorkspacePath: nextWorkspace,
        selectedProviderId: sess?.provider_id || prev.selectedProviderId,
        selectedModelId: sess?.model_id || prev.selectedModelId,
        thinkingEffort: nextEffort,
        permissionMode: nextPerm,
        recentWorkspaces:
          nextRunnerId && nextWorkspace
            ? recordRecentWorkspace(prev.recentWorkspaces, nextRunnerId, nextWorkspace)
            : prev.recentWorkspaces,
        ...(nextUnread !== prev.unreadSessionIds ? { unreadSessionIds: nextUnread } : {}),
      };
    });

    try {
      const existing = get().streams[sessionId];
      const afterSeq = existing && existing.lastSeq > 0 ? existing.lastSeq : 0;
      const query =
        afterSeq > 0
          ? `after_seq=${afterSeq}&limit=${INITIAL_EVENTS_LIMIT}`
          : `limit=${INITIAL_EVENTS_LIMIT}`;
      const events = await apiFetch<RawSessionEventRow[]>(
        `/api/v1/sessions/${encodeURIComponent(sessionId)}/events?${query}`,
      );
      let stream = applySessionEvents(afterSeq > 0 && existing ? existing : emptyStreamState(), nextRunnerId, events || []);
      if (afterSeq === 0) {
        const firstSeq = (events || []).length > 0 ? events[0].seq : 0;
        stream = {
          ...stream,
          firstSeq,
          hasMoreHistory: firstSeq > 1 && (events || []).length >= INITIAL_EVENTS_LIMIT,
          loadingOlderHistory: false,
        };
      }
      // Sync latest session metadata from server (e.g. if thinking_effort / permission_mode
      // was updated on Web/Desktop) and check running state.
      const freshMeta = await apiFetch<SessionRecord>(
        `/api/v1/sessions/${encodeURIComponent(sessionId)}`,
      ).catch(() => null);
      const latestMeta = freshMeta || get().sessions.find((s) => s.id === sessionId);
      const effectiveRunnerId = latestMeta?.runner_id || nextRunnerId;
      const effectiveWorkspace = latestMeta?.workspace_path || nextWorkspace;
      if (latestMeta && latestMeta.status !== 'running') {
        stream = { ...stream, running: false, items: sealRunningItems(stream.items) };
      }
      set((prev) => {
        const isStillActive = prev.activeSessionId === sessionId;
        const freshEffort =
          freshMeta && isStillActive ? decodeStoredEffort(freshMeta.thinking_effort) : undefined;
        const freshPerm =
          freshMeta && isStillActive ? normalizePermissionMode(freshMeta.permission_mode) : undefined;
        return {
          streams: { ...prev.streams, [sessionId]: stream },
          loadingSessionId: prev.loadingSessionId === sessionId ? '' : prev.loadingSessionId,
          ...(freshMeta
            ? {
                sessions: prev.sessions.map((s) => (s.id === sessionId ? { ...s, ...freshMeta } : s)),
              }
            : {}),
          ...(isStillActive && effectiveRunnerId ? { selectedRunnerId: effectiveRunnerId } : {}),
          ...(isStillActive && effectiveWorkspace ? { selectedWorkspacePath: effectiveWorkspace } : {}),
          ...(freshEffort !== undefined ? { thinkingEffort: freshEffort } : {}),
          ...(freshPerm !== undefined ? { permissionMode: freshPerm } : {}),
          ...(freshMeta && isStillActive && freshMeta.provider_id && freshMeta.model_id
            ? {
                selectedProviderId: freshMeta.provider_id,
                selectedModelId: freshMeta.model_id,
              }
            : {}),
        };
      });
      // Subscribe on WS so we receive live session.event frames from other devices / runners!
      wsClient.sendEnvelope('client.subscribe', {
        session_id: sessionId,
        last_seen_seq: stream.lastSeq || 0,
      });
    } catch (err) {
      set((prev) => ({
        loadingSessionId: prev.loadingSessionId === sessionId ? '' : prev.loadingSessionId,
        errorBanner: err instanceof Error ? err.message : String(err),
      }));
    }
  },

  loadOlderEvents: async (sessionId) => {
    const current = get().streams[sessionId];
    if (
      !current ||
      !current.hasMoreHistory ||
      current.loadingOlderHistory ||
      !current.firstSeq ||
      current.firstSeq <= 1
    ) {
      return;
    }
    const beforeSeq = current.firstSeq;
    set((prev) => {
      const cur = prev.streams[sessionId];
      if (!cur) return {};
      return {
        streams: {
          ...prev.streams,
          [sessionId]: { ...cur, loadingOlderHistory: true },
        },
      };
    });
    try {
      const olderEvs = await apiFetch<RawSessionEventRow[]>(
        `/api/v1/sessions/${encodeURIComponent(sessionId)}/events?before_seq=${beforeSeq}&limit=${OLDER_EVENTS_LIMIT}`,
      );
      const meta = get().sessions.find((s) => s.id === sessionId);
      const runnerId = meta?.runner_id || get().selectedRunnerId;
      const olderState = applySessionEvents(emptyStreamState(), runnerId, olderEvs || []);
      const sealedOlderItems = sealRunningItems(olderState.items);
      const newFirstSeq = (olderEvs || []).length > 0 ? olderEvs[0].seq : beforeSeq;
      const hasMore = newFirstSeq > 1 && (olderEvs || []).length >= OLDER_EVENTS_LIMIT;
      set((prev) => {
        const latest = prev.streams[sessionId];
        if (!latest) return {};
        return {
          streams: {
            ...prev.streams,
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
    } catch (err) {
      set((prev) => {
        const latest = prev.streams[sessionId];
        return {
          errorBanner: err instanceof Error ? err.message : String(err),
          ...(latest
            ? {
                streams: {
                  ...prev.streams,
                  [sessionId]: { ...latest, loadingOlderHistory: false },
                },
              }
            : {}),
        };
      });
    }
  },

  startNewChat: (runnerId, workspacePath) => {
    const state = get();
    const chosen =
      (runnerId ? state.runners.find((r) => r.id === runnerId) : undefined) ||
      state.runners.find((r) => r.id === state.selectedRunnerId) ||
      state.runners.find((r) => r.status === 'online') ||
      state.runners[0];
    const nextRunnerId = chosen?.id || state.selectedRunnerId;
    const nextWs =
      workspacePath !== undefined
        ? workspacePath
        : runnerId && runnerId !== state.selectedRunnerId
          ? state.recentWorkspaces.find((rw) => rw.runnerId === nextRunnerId)?.path ||
            chosen?.workspace_default ||
            ''
          : state.selectedWorkspacePath || chosen?.workspace_default || '';

    set({
      activeSessionId: '',
      selectedRunnerId: nextRunnerId,
      selectedWorkspacePath: nextWs,
      thinkingEffort: readDraftEffort(),
      permissionMode: readDraftPermissionMode(),
    });
  },

  selectRunner: (runnerId, workspacePath) => {
    const state = get();
    const runner = state.runners.find((r) => r.id === runnerId);
    const sameRunner = runnerId === state.selectedRunnerId;
    const recentForRunner = state.recentWorkspaces.find((rw) => rw.runnerId === runnerId);
    const sessForRunner = state.sessions.find((s) => s.runner_id === runnerId && s.workspace_path);
    const nextWs = normalizeWorkspacePath(
      workspacePath ??
        (sameRunner ? state.selectedWorkspacePath : '') ??
        recentForRunner?.path ??
        sessForRunner?.workspace_path ??
        runner?.workspace_default ??
        '',
    );
    const resolvedWs =
      nextWs || recentForRunner?.path || sessForRunner?.workspace_path || runner?.workspace_default || '';
    safeStorageSet('nex.mobile.selectedRunnerId', runnerId);
    safeStorageSet('nex.mobile.selectedWorkspacePath', resolvedWs);
    set((prev) => ({
      selectedRunnerId: runnerId,
      selectedWorkspacePath: resolvedWs,
      recentWorkspaces: resolvedWs
        ? recordRecentWorkspace(prev.recentWorkspaces, runnerId, resolvedWs)
        : prev.recentWorkspaces,
    }));
  },

  selectWorkspace: (path, runnerId) => {
    const rid = runnerId || get().selectedRunnerId;
    const clean = normalizeWorkspacePath(path);
    if (!clean) return;
    if (rid) safeStorageSet('nex.mobile.selectedRunnerId', rid);
    safeStorageSet('nex.mobile.selectedWorkspacePath', clean);
    set((prev) => ({
      selectedRunnerId: rid || prev.selectedRunnerId,
      selectedWorkspacePath: clean,
      recentWorkspaces: rid ? recordRecentWorkspace(prev.recentWorkspaces, rid, clean) : prev.recentWorkspaces,
    }));
  },

  browseRunnerDirs: async (runnerId, path) => {
    if (!runnerId || !wsClient.connected) return null;
    try {
      const resp = await wsClient.requestRPC<{ action: string; path?: string }, BrowseDirsResult>(
        'workspace.req',
        { action: 'fs_browse_dirs', path: path || '' },
        { runner_id: runnerId },
      );
      return resp.payload || null;
    } catch {
      return null;
    }
  },

  searchWorkspaceFiles: async (query) => {
    const s = get();
    const sess = s.activeSessionId ? s.sessions.find((x) => x.id === s.activeSessionId) : undefined;
    const runnerId = sess?.runner_id || s.selectedRunnerId;
    const wsPath = sess?.workspace_path || s.selectedWorkspacePath;
    if (!runnerId || !wsClient.connected) return [];
    try {
      const resp = await wsClient.requestRPC<
        { action: string; query: string; workspace_path?: string },
        { files: string[] }
      >(
        'workspace.req',
        { action: 'file_search', query, workspace_path: wsPath || undefined },
        { runner_id: runnerId, session_id: s.activeSessionId || undefined },
      );
      return resp.payload?.files || [];
    } catch {
      return [];
    }
  },

  listWorkspaceWorkflows: async () => {
    const s = get();
    const sess = s.activeSessionId ? s.sessions.find((x) => x.id === s.activeSessionId) : undefined;
    const runnerId = sess?.runner_id || s.selectedRunnerId;
    const wsPath = sess?.workspace_path || s.selectedWorkspacePath;
    if (!runnerId || !wsClient.connected) return [];
    try {
      const resp = await wsClient.requestRPC<
        { action: string; workspace_path?: string },
        { workflows: Array<Omit<WorkflowRecord, 'id' | 'enabled' | 'body'> & { source?: string; body?: string }> }
      >(
        'workspace.req',
        { action: 'workflows_list', workspace_path: wsPath || undefined },
        { runner_id: runnerId, session_id: s.activeSessionId || undefined },
      );
      return (resp.payload?.workflows || []).map((wf) => ({
        id: `ws_${wf.name}`,
        name: wf.name,
        title: wf.title || wf.name,
        description: wf.description || '',
        kind: wf.kind === 'code' ? 'code' : 'prompt',
        body: wf.body || '',
        enabled: true,
      }));
    } catch {
      return [];
    }
  },

  selectModel: (providerId, modelId) => {
    safeStorageSet('nex.mobile.selectedModel', `${providerId}::${modelId}`);
    const cur = get();
    const sid = cur.activeSessionId;
    const hasSession = Boolean(sid && cur.sessions.some((sess) => sess.id === sid));
    set((s) => ({
      selectedProviderId: providerId,
      selectedModelId: modelId,
      sessions: hasSession
        ? s.sessions.map((sess) =>
            sess.id === sid ? { ...sess, provider_id: providerId, model_id: modelId } : sess,
          )
        : s.sessions,
    }));
    if (hasSession) {
      void apiFetch(`/api/v1/sessions/${encodeURIComponent(sid)}`, {
        method: 'PATCH',
        body: JSON.stringify({ provider_id: providerId, model_id: modelId }),
      }).catch(() => {});
    }
  },

  setThinkingEffort: (effort) => {
    const cur = get();
    const encoded = encodeStoredEffort(effort);
    safeStorageSet(DRAFT_EFFORT_STORAGE_KEY, encoded);
    const sid = cur.activeSessionId;
    const hasSession = Boolean(sid && cur.sessions.some((sess) => sess.id === sid));
    set((s) => ({
      thinkingEffort: effort,
      sessions: hasSession
        ? s.sessions.map((sess) => (sess.id === sid ? { ...sess, thinking_effort: encoded } : sess))
        : s.sessions,
    }));
    if (hasSession) {
      void apiFetch(`/api/v1/sessions/${encodeURIComponent(sid)}`, {
        method: 'PATCH',
        body: JSON.stringify({ thinking_effort: encoded }),
      }).catch(() => {});
    }
  },

  setPermissionMode: (mode) => {
    const cur = get();
    // Only persist the draft default while no session is open; with an active session the
    // mode belongs to that session and is updated by permission_mode_changed events.
    if (!cur.activeSessionId) {
      safeStorageSet(DRAFT_PERM_STORAGE_KEY, mode);
    }
    const sid = cur.activeSessionId;
    const hasSession = Boolean(sid && cur.sessions.some((sess) => sess.id === sid));
    set((s) => ({
      permissionMode: mode,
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

  sendMessage: async (text, attachments = []) => {
    const promptText = text.trim();
    if (!promptText && attachments.length === 0) return;

    const s = get();
    const existingSess = s.activeSessionId
      ? s.sessions.find((it) => it.id === s.activeSessionId)
      : undefined;
    const runnerId =
      existingSess?.runner_id || s.selectedRunnerId || s.runners.find((r) => r.status === 'online')?.id || '';
    if (!runnerId) {
      set({ errorBanner: 'No online runner available' });
      return;
    }

    // Ensure WebSocket is open before dispatching session.prompt / session.steer
    if (!wsClient.connected) {
      wsClient.reconnectNow();
    }

    const images =
      attachments.length > 0
        ? attachments.map((a) => ({
            type: 'image',
            mime_type: a.mimeType,
            data_b64: a.dataB64,
          }))
        : undefined;

    const activeModel = s.models.find(
      (m) => m.provider_id === s.selectedProviderId && m.id === s.selectedModelId,
    );
    const effectiveEffort = resolveEffectiveEffort(activeModel, s.thinkingEffort);

    let sessionId = s.activeSessionId;
    const nowMs = Date.now();
    if (!sessionId) {
      sessionId = makeSessionId();
      const newSess: SessionRecord = {
        id: sessionId,
        runner_id: runnerId,
        depth: 0,
        agent_profile_slug: '',
        workspace_path: s.selectedWorkspacePath || '',
        title: deriveTitle(promptText || 'Image message'),
        provider_id: s.selectedProviderId,
        model_id: s.selectedModelId,
        thinking_effort: encodeStoredEffort(s.thinkingEffort),
        permission_mode: s.permissionMode,
        status: 'running',
        latest_context_tokens: 0,
        context_window_limit: 128000,
        created_at: nowMs,
        updated_at: nowMs,
        last_active_at: nowMs,
      };
      set((prev) => ({
        activeSessionId: sessionId,
        sessions: [newSess, ...prev.sessions],
        recentWorkspaces: s.selectedWorkspacePath
          ? recordRecentWorkspace(prev.recentWorkspaces, runnerId, s.selectedWorkspacePath)
          : prev.recentWorkspaces,
        streams: {
          ...prev.streams,
          [sessionId]: appendOptimisticUserTurn(emptyStreamState(), promptText, images),
        },
      }));
    } else {
      const cur = s.streams[sessionId];
      const isActuallyRunning = Boolean(cur?.running || existingSess?.status === 'running');
      if (isActuallyRunning) {
        const steerPayload = {
          text: promptText,
          images,
          provider_id: s.selectedProviderId,
          model_id: s.selectedModelId,
          thinking_effort: effectiveEffort,
          permission_mode: s.permissionMode,
          workspace_path: s.selectedWorkspacePath || '',
        };
        set((prev) => ({
          streams: {
            ...prev.streams,
            [sessionId]: appendOptimisticUserTurn(prev.streams[sessionId], promptText, images),
          },
        }));
        wsClient.sendEnvelope('client.subscribe', {
          session_id: sessionId,
          last_seen_seq: cur?.lastSeq || 0,
        });
        wsClient.sendEnvelope('session.steer', steerPayload, { session_id: sessionId, runner_id: runnerId });
        return;
      }

      set((prev) => {
        const nextErrors = { ...prev.errorSessionIds };
        delete nextErrors[sessionId];
        return {
          errorSessionIds: nextErrors,
          sessions: prev.sessions.map((it) =>
            it.id === sessionId ? { ...it, status: 'running', updated_at: nowMs, last_active_at: nowMs } : it,
          ),
          streams: {
            ...prev.streams,
            [sessionId]: appendOptimisticUserTurn(prev.streams[sessionId], promptText, images),
          },
        };
      });
    }

    wsClient.sendEnvelope('client.subscribe', {
      session_id: sessionId,
      last_seen_seq: s.streams[sessionId]?.lastSeq || 0,
    });
    wsClient.sendEnvelope(
      'session.prompt',
      {
        session_id: sessionId,
        runner_id: runnerId,
        workspace_path: s.selectedWorkspacePath || undefined,
        provider_id: s.selectedProviderId,
        model_id: s.selectedModelId,
        thinking_effort: effectiveEffort,
        permission_mode: s.permissionMode,
        text: promptText,
        images,
      },
      { session_id: sessionId, runner_id: runnerId },
    );
  },

  abortActiveSession: () => {
    const { activeSessionId, selectedRunnerId, sessions } = get();
    if (!activeSessionId) return;
    const sess = sessions.find((s) => s.id === activeSessionId);
    const runnerId = sess?.runner_id || selectedRunnerId;
    wsClient.sendEnvelope('session.abort', {}, { session_id: activeSessionId, runner_id: runnerId });
    void apiFetch(`/api/v1/sessions/${encodeURIComponent(activeSessionId)}/abort`, { method: 'POST' }).catch(() => {});
  },

  resolveApproval: (approvalId, approved, opts) => {
    const { activeSessionId, selectedRunnerId, sessions } = get();
    const sess = sessions.find((s) => s.id === activeSessionId);
    wsClient.sendEnvelope(
      'approval.resolve',
      {
        approval_id: approvalId,
        approved,
        ...(approved && opts?.switchToFullAccess ? { switch_to_full_access: true } : {}),
        ...(approved && opts?.approveDirectory ? { approve_directory: true } : {}),
        ...(approved && opts?.approveScope ? { approve_scope: true } : {}),
      },
      { session_id: activeSessionId, runner_id: sess?.runner_id || selectedRunnerId },
    );
  },

  resolveUIPrompt: (requestId, confirmed, value, canceled = false) => {
    const { activeSessionId, selectedRunnerId, sessions } = get();
    const sess = sessions.find((s) => s.id === activeSessionId);
    wsClient.sendEnvelope(
      'ui_prompt.resolve',
      { request_id: requestId, confirmed, value, canceled },
      { session_id: activeSessionId, runner_id: sess?.runner_id || selectedRunnerId },
    );
    if (activeSessionId) {
      set((prev) => {
        const cur = prev.streams[activeSessionId];
        if (!cur) return {};
        return {
          streams: {
            ...prev.streams,
            [activeSessionId]: { ...cur, pendingUIPrompt: null },
          },
        };
      });
    }
  },

  onAppForeground: async () => {
    const s = get();
    if (!s.serverUrl || !s.authenticated) return;
    wsClient.reconnectNow();
    await get().refreshAll();
    if (s.activeSessionId) {
      await get().selectSession(s.activeSessionId);
    }
  },

  clearErrorBanner: () => set({ errorBanner: '' }),
}));
