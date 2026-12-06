import { create } from 'zustand';
import {
  apiFetch,
  applySessionEvent,
  DEFAULT_LOCALE,
  emptyStreamState,
  isSupportedLocale,
  safeStorageGet,
  safeStorageRemove,
  safeStorageSet,
  sealRunningItems,
  setRuntimeAuthToken,
  setRuntimeServerUrl,
  wsClient,
  type ChatImageBlock,
  type Envelope,
  type LocaleCode,
  type ModelMeta,
  type RawSessionEventRow,
  type RunnerRecord,
  type SessionRecord,
  type SessionStreamState,
  type ThinkingEffort,
} from '@nex/shared';
import type { ThemePreference } from '@/theme/ThemeProvider';
import { hydrateNativeStorage } from '@/platform/storage';

export type MobilePermissionMode = SessionRecord['permission_mode'];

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

export interface SavedServerProfile {
  id: string;
  name: string;
  url: string;
  token?: string;
  lastUsedAt: number;
}

export interface MobileComposerAttachment {
  id: string;
  uri: string;
  mimeType: string;
  dataB64: string;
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
  activeSessionId: string;
  selectedRunnerId: string;
  selectedWorkspacePath: string;
  selectedProviderId: string;
  selectedModelId: string;
  thinkingEffort: ThinkingEffort;
  permissionMode: MobilePermissionMode;

  streams: Record<string, SessionStreamState>;
  loadingSessionId: string;
  errorBanner: string;

  bootstrap: () => Promise<void>;
  connectToServer: (url: string, opts?: { name?: string; token?: string }) => Promise<{ ok: boolean; needsLogin?: boolean; error?: string }>;
  loginWithPassword: (password: string) => Promise<{ ok: boolean; error?: string }>;
  logout: () => Promise<void>;
  disconnectServer: () => void;
  removeSavedServer: (id: string) => void;
  setLocale: (locale: LocaleCode) => void;
  setThemePreference: (pref: ThemePreference) => void;
  setExpandThinking: (v: boolean) => void;

  refreshAll: () => Promise<void>;
  selectSession: (sessionId: string) => Promise<void>;
  startNewChat: (runnerId?: string, workspacePath?: string) => void;
  selectRunner: (runnerId: string, workspacePath?: string) => void;
  selectModel: (providerId: string, modelId: string) => void;
  setThinkingEffort: (effort: ThinkingEffort) => void;
  setPermissionMode: (mode: MobilePermissionMode) => void;
  sendMessage: (text: string, attachments?: MobileComposerAttachment[]) => Promise<void>;
  abortActiveSession: () => void;
  resolveApproval: (approvalId: string, approved: boolean) => void;
  resolveUIPrompt: (requestId: string, confirmed: boolean, value?: string, canceled?: boolean) => void;
  onAppForeground: () => Promise<void>;
  clearErrorBanner: () => void;
}

const INITIAL_EVENTS_LIMIT = 400;
let wsListenersBound = false;

function normalizeServerUrl(raw: string): string {
  const trimmed = raw.trim().replace(/\/+$/, '');
  if (!trimmed) return '';
  if (/^https?:\/\//i.test(trimmed)) return trimmed;
  return `https://${trimmed}`;
}

export function parsePairingQR(raw: string): { url: string; token?: string; name?: string } | null {
  const s = raw.trim();
  if (!s) return null;
  // Support nex://connect?url=...&token=...&name=... or nex://pair?url=... or plain http(s) URL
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

function loadSavedServers(): SavedServerProfile[] {
  const raw = safeStorageGet('nex.mobile.servers');
  if (!raw) return [];
  try {
    const parsed = JSON.parse(raw);
    return Array.isArray(parsed) ? parsed : [];
  } catch {
    return [];
  }
}

function persistSavedServers(list: SavedServerProfile[]): void {
  safeStorageSet('nex.mobile.servers', JSON.stringify(list.slice(0, 12)));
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
      void get().refreshAll();
    }
  });

  wsClient.onFrame((env: Envelope) => {
    if (env.type === 'session.event') {
      const ev = env.payload as RawSessionEventRow;
      if (!ev || !ev.session_id) return;
      const sid = ev.session_id;
      set((prev) => {
        const curStream = prev.streams[sid] || emptyStreamState();
        const nextStream = applySessionEvent(curStream, env.runner_id || prev.selectedRunnerId, ev);
        const sessions = prev.sessions.map((s) => {
          if (s.id !== sid) return s;
          if (ev.event_type === 'agent_start') return { ...s, status: 'running', updated_at: Date.now() };
          if (ev.event_type === 'agent_end' || ev.event_type === 'agent_error') {
            return { ...s, status: 'idle', updated_at: Date.now() };
          }
          return s;
        });
        return {
          streams: { ...prev.streams, [sid]: nextStream },
          sessions,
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
  activeSessionId: '',
  selectedRunnerId: '',
  selectedWorkspacePath: '',
  selectedProviderId: '',
  selectedModelId: '',
  thinkingEffort: 'medium',
  permissionMode: 'interactive',

  streams: {},
  loadingSessionId: '',
  errorBanner: '',

  bootstrap: async () => {
    await hydrateNativeStorage();
    bindWSListeners(set, get);

    const savedUrl = safeStorageGet('nex.server.url') || '';
    const savedToken = safeStorageGet('nex.auth.token') || '';
    const savedServers = loadSavedServers();
    const rawLocale = safeStorageGet('nex.mobile.locale') || '';
    const locale: LocaleCode = isSupportedLocale(rawLocale) ? rawLocale : DEFAULT_LOCALE;
    const rawTheme = safeStorageGet('nex.mobile.theme');
    const themePreference: ThemePreference =
      rawTheme === 'dark' || rawTheme === 'light' || rawTheme === 'system' ? rawTheme : 'system';
    const expandThinking = safeStorageGet('nex.mobile.expandThinking') === '1';

    set({
      hydrated: true,
      serverUrl: savedUrl,
      savedServers,
      locale,
      themePreference,
      expandThinking,
    });

    if (savedUrl) {
      await get().connectToServer(savedUrl, { token: savedToken || undefined });
    }
  },

  connectToServer: async (rawUrl, opts) => {
    const url = normalizeServerUrl(rawUrl);
    if (!url) return { ok: false, error: 'Server URL is required' };
    set({ connecting: true, authError: '', errorBanner: '' });

    setRuntimeServerUrl(url);
    safeStorageSet('nex.server.url', url);
    if (opts?.token) {
      setRuntimeAuthToken(opts.token);
      safeStorageSet('nex.auth.token', opts.token);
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
        name: opts?.name?.trim() || existing.find((p) => p.url === url)?.name || hostLabel,
        url,
        token: opts?.token || existing.find((p) => p.url === url)?.token,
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

  loginWithPassword: async (password) => {
    set({ connecting: true, authError: '' });
    try {
      const res = await apiFetch<{ ok?: boolean; token?: string }>('/api/v1/auth/login', {
        method: 'POST',
        body: JSON.stringify({ password }),
      });
      if (res.token) {
        setRuntimeAuthToken(res.token);
        safeStorageSet('nex.auth.token', res.token);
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
      const [runners, models, sessions] = await Promise.all([
        apiFetch<RunnerRecord[]>('/api/v1/runners').catch(() => [] as RunnerRecord[]),
        apiFetch<ModelMeta[]>('/api/v1/models').catch(() => [] as ModelMeta[]),
        apiFetch<SessionRecord[]>('/api/v1/sessions').catch(() => [] as SessionRecord[]),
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

      set({
        runners: runners || [],
        models: enabledModels,
        sessions: sessions || [],
        selectedRunnerId: chosenRunner?.id || prev.selectedRunnerId,
        selectedWorkspacePath: prev.selectedWorkspacePath || chosenRunner?.workspace_default || '',
        selectedProviderId: chosenModel?.provider_id || prev.selectedProviderId,
        selectedModelId: chosenModel?.id || prev.selectedModelId,
      });
    } catch (err) {
      set({ errorBanner: err instanceof Error ? err.message : String(err) });
    }
  },

  selectSession: async (sessionId) => {
    if (!sessionId) return;
    const sess = get().sessions.find((s) => s.id === sessionId);
    set({
      activeSessionId: sessionId,
      loadingSessionId: sessionId,
      ...(sess
        ? {
            selectedRunnerId: sess.runner_id || get().selectedRunnerId,
            selectedWorkspacePath: sess.workspace_path || get().selectedWorkspacePath,
            selectedProviderId: sess.provider_id || get().selectedProviderId,
            selectedModelId: sess.model_id || get().selectedModelId,
          }
        : {}),
    });

    try {
      const events = await apiFetch<RawSessionEventRow[]>(
        `/api/v1/sessions/${encodeURIComponent(sessionId)}/events?limit=${INITIAL_EVENTS_LIMIT}`,
      );
      let stream = emptyStreamState();
      const runnerId = sess?.runner_id || get().selectedRunnerId;
      for (const ev of events || []) {
        stream = applySessionEvent(stream, runnerId, ev);
      }
      if (sess?.status !== 'running') {
        stream = { ...stream, running: false, items: sealRunningItems(stream.items) };
      }
      set((prev) => ({
        streams: { ...prev.streams, [sessionId]: stream },
        loadingSessionId: prev.loadingSessionId === sessionId ? '' : prev.loadingSessionId,
      }));
    } catch (err) {
      set((prev) => ({
        loadingSessionId: prev.loadingSessionId === sessionId ? '' : prev.loadingSessionId,
        errorBanner: err instanceof Error ? err.message : String(err),
      }));
    }
  },

  startNewChat: (runnerId, workspacePath) => {
    const runners = get().runners;
    const chosen =
      (runnerId ? runners.find((r) => r.id === runnerId) : undefined) ||
      runners.find((r) => r.id === get().selectedRunnerId) ||
      runners.find((r) => r.status === 'online') ||
      runners[0];
    set({
      activeSessionId: '',
      selectedRunnerId: chosen?.id || get().selectedRunnerId,
      selectedWorkspacePath: workspacePath ?? chosen?.workspace_default ?? get().selectedWorkspacePath,
    });
  },

  selectRunner: (runnerId, workspacePath) => {
    const runner = get().runners.find((r) => r.id === runnerId);
    safeStorageSet('nex.mobile.selectedRunnerId', runnerId);
    set({
      selectedRunnerId: runnerId,
      selectedWorkspacePath: workspacePath ?? runner?.workspace_default ?? '',
    });
  },

  selectModel: (providerId, modelId) => {
    safeStorageSet('nex.mobile.selectedModel', `${providerId}::${modelId}`);
    set({ selectedProviderId: providerId, selectedModelId: modelId });
  },

  setThinkingEffort: (effort) => set({ thinkingEffort: effort }),
  setPermissionMode: (mode) => set({ permissionMode: mode }),

  sendMessage: async (text, attachments = []) => {
    const promptText = text.trim();
    if (!promptText && attachments.length === 0) return;

    const s = get();
    const runnerId = s.selectedRunnerId || s.runners.find((r) => r.status === 'online')?.id || '';
    if (!runnerId) {
      set({ errorBanner: 'No online runner available' });
      return;
    }

    const images =
      attachments.length > 0
        ? attachments.map((a) => ({
            type: 'image',
            mime_type: a.mimeType,
            data_b64: a.dataB64,
          }))
        : undefined;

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
        thinking_effort: s.thinkingEffort,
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
        streams: {
          ...prev.streams,
          [sessionId]: appendOptimisticUserTurn(emptyStreamState(), promptText, images),
        },
      }));
    } else {
      const cur = s.streams[sessionId];
      if (cur?.running) {
        // Steer running turn
        const steerPayload = {
          text: promptText,
          provider_id: s.selectedProviderId,
          model_id: s.selectedModelId,
          permission_mode: s.permissionMode,
          workspace_path: s.selectedWorkspacePath || '',
        };
        set((prev) => ({
          streams: {
            ...prev.streams,
            [sessionId]: appendOptimisticUserTurn(prev.streams[sessionId], promptText, images),
          },
        }));
        wsClient.sendEnvelope('session.steer', steerPayload, { session_id: sessionId, runner_id: runnerId });
        return;
      }

      set((prev) => ({
        sessions: prev.sessions.map((it) =>
          it.id === sessionId ? { ...it, status: 'running', updated_at: nowMs, last_active_at: nowMs } : it,
        ),
        streams: {
          ...prev.streams,
          [sessionId]: appendOptimisticUserTurn(prev.streams[sessionId], promptText, images),
        },
      }));
    }

    wsClient.sendEnvelope(
      'session.prompt',
      {
        session_id: sessionId,
        runner_id: runnerId,
        workspace_path: s.selectedWorkspacePath || undefined,
        provider_id: s.selectedProviderId,
        model_id: s.selectedModelId,
        thinking_effort: s.thinkingEffort,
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

  resolveApproval: (approvalId, approved) => {
    const { activeSessionId, selectedRunnerId } = get();
    wsClient.sendEnvelope(
      'approval.resolve',
      { approval_id: approvalId, approved },
      { session_id: activeSessionId, runner_id: selectedRunnerId },
    );
  },

  resolveUIPrompt: (requestId, confirmed, value, canceled = false) => {
    const { activeSessionId, selectedRunnerId } = get();
    wsClient.sendEnvelope(
      'ui_prompt.resolve',
      { request_id: requestId, confirmed, value, canceled },
      { session_id: activeSessionId, runner_id: selectedRunnerId },
    );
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
