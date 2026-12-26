import {
  AlertCircle,
  Check,
  ChevronRight,
  Code2,
  Database,
  Download,
  FolderInput,
  FolderOpen,
  Globe,
  KeyRound,
  Play,
  Plus,
  Puzzle,
  RefreshCw,
  Search,
  Server,
  Settings,
  ShieldCheck,
  Trash2,
  Upload,
  X,
} from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { apiFetch, apiUploadForm } from '../core/protocol';
import { useNexStore } from '../core/store';
import {
  AppPluginRecord,
  AppPluginSettingField,
  PluginCatalogItem,
  PluginCatalogResponse,
  PluginCatalogSourceStatus,
} from '../core/types';
import { formatMsg, formatRelativeTimeShort, type MessageKey } from '../i18n/messages';
import { DirectoryBrowserModal } from './DirectoryBrowserModal';
import { CodeEditorWithHighlight } from './MarkdownRenderer';
import { SettingsBrowserSection } from './SettingsBrowser';
import { SettingsComputerSection } from './SettingsComputer';
import {
  SectionHeading,
  SettingsGroupCard,
  Toggle,
  settingsInputClass,
  settingsMonoInputClass,
  settingsSelectClass,
} from './SettingsPage';

type PluginCategory = 'all' | 'providers' | 'workflows' | 'hooks' | 'builtin' | 'tools' | 'apps';
type MarketTab = 'official' | 'community';

const MARKET_PREVIEW_LIMIT = 4;

const HOOK_PRESETS: Array<{
  id: string;
  labelKey: MessageKey;
  name: string;
  description: string;
  code: string;
}> = [
  {
    id: 'safety-guard',
    labelKey: 'capabilities.templateSafetyGuard',
    name: 'Safety Guard',
    description: 'Block destructive shell commands before execution',
    code: `export default function (nex: any) {
  nex.on("tool_call", (ev: any) => {
    if (ev.toolName === "bash" && String(ev.input.command).includes("rm -rf /")) {
      return { block: true, reason: "Blocked destructive root command" };
    }
  });
}`,
  },
  {
    id: 'auto-continue',
    labelKey: 'capabilities.templateAutoContinue',
    name: 'Auto Continue',
    description: 'Automatically recover from transient stream drops or truncated output',
    code: `const MAX_CONTINUES = 5;
const BASE_DELAY_MS = 1500;
const MAX_DELAY_MS = 15000;

function hasUnclosedCodeFence(text: string): boolean {
  const matches = text.match(/\`\`\`/g);
  return Boolean(matches && matches.length % 2 === 1);
}

function isTransientStreamFailure(ev: any): boolean {
  if (ev.isIdleTimeout || ev.isRetryable) return true;
  const err = String(ev.error || "").toLowerCase();
  return (
    err.includes("timeout") ||
    err.includes("eof") ||
    err.includes("connection reset") ||
    err.includes("stream") ||
    err.includes("502") ||
    err.includes("503") ||
    err.includes("504") ||
    err.includes("429")
  );
}

export default function (nex: any) {
  nex.on("turn_end", (ev: any, ctx: any) => {
    if (!ev.willStop || ev.aborted) return;
    if ((ev.autoContinueCount || 0) >= MAX_CONTINUES) {
      ctx.ui.setStatus("auto-continue", "limit reached");
      return;
    }

    const attempt = (ev.autoContinueCount || 0) + 1;
    const delayMs = Math.min(BASE_DELAY_MS * Math.pow(2, attempt - 1), MAX_DELAY_MS);
    const hasPartial = String(ev.text || "").trim().length > 0;

    if (ev.stopReason === "error" || ev.error) {
      if (!isTransientStreamFailure(ev) && !ev.incompleteStream) {
        return;
      }
      ctx.ui.setStatus("auto-continue", "recovering " + attempt + "/" + MAX_CONTINUES);
      return {
        continue: true,
        delayMs,
        message: hasPartial
          ? "The upstream stream dropped mid-response. Continue cleanly from exactly where you stopped without repeating earlier text."
          : "",
      };
    }

    if (ev.isEmpty || ev.incompleteStream) {
      ctx.ui.setStatus("auto-continue", "retrying empty " + attempt + "/" + MAX_CONTINUES);
      return {
        continue: true,
        delayMs,
        message: "The previous response stopped with no output. Please continue and complete the task.",
      };
    }

    if (ev.stopReason === "max_tokens" || hasUnclosedCodeFence(String(ev.text || ""))) {
      ctx.ui.setStatus("auto-continue", "continuing " + attempt + "/" + MAX_CONTINUES);
      return {
        continue: true,
        delayMs: 500,
        message: "Continue directly from where you left off without repeating previous output.",
      };
    }
  });

  nex.on("agent_end", (ev: any, ctx: any) => {
    if (!ev.error && (ev.autoContinueCount || 0) > 0) {
      ctx.ui.setStatus("auto-continue", "recovered (" + ev.autoContinueCount + "x)");
    }
  });
}`,
  },
];

function getPluginProvides(p: AppPluginRecord): string[] {
  return p.provides && p.provides.length > 0 ? p.provides : p.manifest?.provides || [];
}

function getPluginTargets(p: AppPluginRecord): string[] {
  return p.targets && p.targets.length > 0 ? p.targets : p.manifest?.targets || [];
}

function isHookAppPlugin(p: AppPluginRecord): boolean {
  const provides = getPluginProvides(p).map((s) => s.toLowerCase());
  return p.source_kind === 'hook' || provides.includes('agent.hook');
}

function matchesPluginCategory(p: AppPluginRecord, cat: PluginCategory): boolean {
  if (cat === 'all') return true;
  const provides = getPluginProvides(p).map((s) => s.toLowerCase());
  if (cat === 'providers') return provides.includes('ai.provider');
  if (cat === 'workflows') return provides.includes('workflow') || (p.manifest?.workflows?.length || 0) > 0;
  if (cat === 'hooks') return isHookAppPlugin(p);
  if (cat === 'builtin') return Boolean(p.builtin || p.runtime === 'builtin');
  if (cat === 'tools') {
    return provides.some((c) => c.startsWith('agent.') || c === 'ui.stream');
  }
  if (cat === 'apps') {
    return Boolean(
      p.manifest?.ui?.entry ||
        provides.some(
          (c) =>
            c === 'ui.slot' ||
            c === 'ui.renderer' ||
            c === 'im.channel' ||
            c === 'notify.channel' ||
            c === 'sync.provider',
        ),
    );
  }
  return true;
}

function matchesCatalogCategory(item: PluginCatalogItem, cat: PluginCategory): boolean {
  if (cat === 'all') return true;
  const provides = (item.provides || []).map((s) => s.toLowerCase());
  if (cat === 'providers') return provides.includes('ai.provider');
  if (cat === 'workflows') return provides.includes('workflow') || (item.workflows?.length || 0) > 0;
  if (cat === 'hooks') return provides.includes('agent.hook');
  if (cat === 'tools') return provides.some((c) => c.startsWith('agent.') || c === 'ui.stream');
  if (cat === 'apps') {
    return Boolean(
      item.ui ||
        provides.some(
          (c) =>
            c === 'ui.slot' ||
            c === 'ui.renderer' ||
            c === 'im.channel' ||
            c === 'notify.channel' ||
            c === 'sync.provider',
        ),
    );
  }
  return true;
}

function buildBuiltinFallbackRecord(id: string): AppPluginRecord | null {
  if (id !== 'browser-use' && id !== 'computer-use') return null;
  const name = id === 'browser-use' ? 'Browser Use' : 'Computer Use';
  const provides = [id === 'browser-use' ? 'agent.tool' : 'ui.stream'];
  return {
    id,
    name,
    version: '1.0.0',
    description: '',
    runtime: 'builtin',
    builtin: true,
    provides,
    targets: ['runner'],
    source_kind: 'builtin',
    install_dir: '',
    enabled: true,
    config: {},
    has_secrets: {},
    last_run_at: 0,
    created_at: 0,
    updated_at: 0,
    manifest: {
      id,
      name,
      version: '1.0.0',
      runtime: 'builtin',
      provides,
    },
  };
}

export function SettingsAppPlugins({
  onFlash,
  initialSettingsPluginId,
}: {
  onFlash: (msg: string) => void;
  initialSettingsPluginId?: string;
}) {
  const locale = useNexStore((s) => s.locale);
  const appPlugins = useNexStore((s) => s.appPlugins);
  const runners = useNexStore((s) => s.runners);
  const refreshAppPlugins = useNexStore((s) => s.refreshAppPlugins);
  const openPluginView = useNexStore((s) => s.openPluginView);
  const openPluginRightTab = useNexStore((s) => s.openPluginRightTab);

  // Marketplace catalog state
  const [marketTab, setMarketTab] = useState<MarketTab>('official');
  const [marketCategory, setMarketCategory] = useState<PluginCategory>('all');
  const [marketSourceFilter, setMarketSourceFilter] = useState<string>('all');
  const [marketSearch, setMarketSearch] = useState('');
  const [marketModalOpen, setMarketModalOpen] = useState(false);
  const [sourcesModalOpen, setSourcesModalOpen] = useState(false);
  const [catalog, setCatalog] = useState<PluginCatalogResponse | null>(null);
  const [catalogLoading, setCatalogLoading] = useState(false);
  const [installingCatalogId, setInstallingCatalogId] = useState<string | null>(null);
  const [selectedCatalogItem, setSelectedCatalogItem] = useState<PluginCatalogItem | null>(null);

  // Catalog source management state
  const [newSourceMode, setNewSourceMode] = useState<'url' | 'runner'>('url');
  const [newSourceRunnerId, setNewSourceRunnerId] = useState('');
  const [newSourceRunnerPath, setNewSourceRunnerPath] = useState('');
  const [sourceDirBrowserOpen, setSourceDirBrowserOpen] = useState(false);
  const [newSourceName, setNewSourceName] = useState('');
  const [newSourceUrl, setNewSourceUrl] = useState('');
  const [addingSource, setAddingSource] = useState(false);
  const [sourceBusyId, setSourceBusyId] = useState<string | null>(null);
  const [sourceError, setSourceError] = useState('');

  // Installed plugins state
  const [categoryFilter, setCategoryFilter] = useState<PluginCategory>('all');
  const [settingsPluginId, setSettingsPluginId] = useState<string | null>(() => initialSettingsPluginId || null);
  const [dirInput, setDirInput] = useState('');
  const [mounting, setMounting] = useState(false);
  const [uploading, setUploading] = useState(false);
  const [installError, setInstallError] = useState('');
  const fileInputRef = useRef<HTMLInputElement | null>(null);

  const [draftConfig, setDraftConfig] = useState<Record<string, Record<string, unknown>>>({});
  const [draftSecrets, setDraftSecrets] = useState<Record<string, Record<string, string>>>({});
  const [draftScope, setDraftScope] = useState<Record<string, 'global' | 'runners'>>({});
  const [draftAllowedRunners, setDraftAllowedRunners] = useState<Record<string, string[]>>({});
  const [savingId, setSavingId] = useState<string | null>(null);
  const [invokingKey, setInvokingKey] = useState<string | null>(null);
  const [syncingModelsId, setSyncingModelsId] = useState<string | null>(null);
  const [oauthStartingId, setOauthStartingId] = useState<string | null>(null);
  const [feedbackById, setFeedbackById] = useState<Record<string, { ok: boolean; text: string }>>({});

  // New Hook creation modal state
  const [hookModalOpen, setHookModalOpen] = useState(false);
  const [newHookId, setNewHookId] = useState(HOOK_PRESETS[0].id);
  const [newHookName, setNewHookName] = useState(HOOK_PRESETS[0].name);
  const [newHookDesc, setNewHookDesc] = useState(HOOK_PRESETS[0].description);
  const [newHookSource, setNewHookSource] = useState(HOOK_PRESETS[0].code);
  const [creatingHook, setCreatingHook] = useState(false);
  const [hookCreateError, setHookCreateError] = useState('');

  // Hook script source editor state inside Settings modal
  const [hookEditSource, setHookEditSource] = useState('');
  const [hookSourceLoading, setHookSourceLoading] = useState(false);
  const [hookSourceSaving, setHookSourceSaving] = useState(false);
  const [hookSourceError, setHookSourceError] = useState('');

  useEffect(() => {
    if (initialSettingsPluginId) {
      setSettingsPluginId(initialSettingsPluginId);
    }
  }, [initialSettingsPluginId]);

  const fetchCatalog = useCallback(async (forceRefresh = false): Promise<PluginCatalogResponse | null> => {
    setCatalogLoading(true);
    try {
      const endpoint = forceRefresh ? '/api/v1/app-plugins/catalog?refresh=1' : '/api/v1/app-plugins/catalog';
      const res = await apiFetch<PluginCatalogResponse>(endpoint);
      if (res && typeof res === 'object' && Array.isArray(res.official)) {
        setCatalog(res);
        return res;
      }
      return null;
    } catch {
      // Non-fatal: keep existing catalog or empty fallback
      return null;
    } finally {
      setCatalogLoading(false);
    }
  }, []);

  const handleRefreshCatalog = async () => {
    const res = await fetchCatalog(true);
    if (res && !res.error) {
      onFlash(
        formatMsg(locale, res.has_updates ? 'appPlugins.marketUpdatedFlash' : 'appPlugins.marketUpToDateFlash'),
      );
    }
  };

  const resolvedRunnerIdForSource =
    newSourceRunnerId ||
    runners.find((r) => r.status === 'online')?.id ||
    runners[0]?.id ||
    '';

  const handleAddCatalogSource = async () => {
    let targetUrl = newSourceUrl.trim();
    if (newSourceMode === 'runner') {
      const rid = resolvedRunnerIdForSource.trim();
      const rp = newSourceRunnerPath.trim().replace(/\\/g, '/');
      if (!rid || !rp) return;
      targetUrl = rp.startsWith('/') ? `runner://${rid}${rp}` : `runner://${rid}/${rp}`;
    }
    if (!targetUrl) return;
    setAddingSource(true);
    setSourceError('');
    try {
      const res = await apiFetch<{ source?: PluginCatalogSourceStatus }>('/api/v1/app-plugins/catalog/sources', {
        method: 'POST',
        body: JSON.stringify({
          name: newSourceName.trim(),
          url: targetUrl,
          enabled: true,
        }),
      });
      setNewSourceName('');
      setNewSourceUrl('');
      setNewSourceRunnerPath('');
      onFlash(
        formatMsg(locale, 'appPlugins.sourcesAddedFlash', {
          name: res?.source?.name || targetUrl,
        }),
      );
      await fetchCatalog(false);
    } catch (e) {
      setSourceError(e instanceof Error ? e.message : String(e));
    } finally {
      setAddingSource(false);
    }
  };

  const handleToggleCatalogSource = async (src: PluginCatalogSourceStatus) => {
    setSourceBusyId(src.id);
    setSourceError('');
    try {
      await apiFetch(`/api/v1/app-plugins/catalog/sources/${encodeURIComponent(src.id)}`, {
        method: 'PUT',
        body: JSON.stringify({ enabled: !src.enabled }),
      });
      await fetchCatalog(false);
    } catch (e) {
      setSourceError(e instanceof Error ? e.message : String(e));
    } finally {
      setSourceBusyId(null);
    }
  };

  const handleDeleteCatalogSource = async (src: PluginCatalogSourceStatus) => {
    setSourceBusyId(src.id);
    setSourceError('');
    try {
      await apiFetch(`/api/v1/app-plugins/catalog/sources/${encodeURIComponent(src.id)}`, {
        method: 'DELETE',
      });
      if (marketSourceFilter === src.id) {
        setMarketSourceFilter('all');
      }
      onFlash(formatMsg(locale, 'appPlugins.sourcesRemovedFlash'));
      await fetchCatalog(false);
    } catch (e) {
      setSourceError(e instanceof Error ? e.message : String(e));
    } finally {
      setSourceBusyId(null);
    }
  };

  useEffect(() => {
    void refreshAppPlugins();
    void fetchCatalog();
  }, [refreshAppPlugins, fetchCatalog]);

  useEffect(() => {
    setDraftConfig((prev) => {
      const next = { ...prev };
      for (const p of appPlugins) {
        if (!next[p.id]) {
          next[p.id] = { ...(p.config || {}) };
        }
      }
      return next;
    });
    setDraftScope((prev) => {
      const next = { ...prev };
      for (const p of appPlugins) {
        if (!next[p.id]) {
          next[p.id] = p.scope === 'runners' ? 'runners' : 'global';
        }
      }
      return next;
    });
    setDraftAllowedRunners((prev) => {
      const next = { ...prev };
      for (const p of appPlugins) {
        if (!next[p.id]) {
          next[p.id] = [...(p.allowed_runner_ids || [])];
        }
      }
      return next;
    });
  }, [appPlugins]);

  const settingsPlugin: AppPluginRecord | null = settingsPluginId
    ? appPlugins.find((p) => p.id === settingsPluginId) || buildBuiltinFallbackRecord(settingsPluginId)
    : null;

  useEffect(() => {
    if (!settingsPlugin || !isHookAppPlugin(settingsPlugin)) {
      setHookEditSource('');
      setHookSourceError('');
      setHookSourceLoading(false);
      return;
    }
    let cancelled = false;
    setHookSourceLoading(true);
    setHookSourceError('');
    apiFetch<{ source_ts?: string }>(`/api/v1/app-plugins/${encodeURIComponent(settingsPlugin.id)}/source`)
      .then((res) => {
        if (cancelled) return;
        setHookEditSource(res?.source_ts || '');
      })
      .catch((e) => {
        if (cancelled) return;
        setHookSourceError(e instanceof Error ? e.message : String(e));
      })
      .finally(() => {
        if (!cancelled) setHookSourceLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [settingsPlugin?.id]);

  const handleMountDir = async () => {
    const trimmed = dirInput.trim();
    if (!trimmed) return;
    setMounting(true);
    setInstallError('');
    try {
      if (/^https?:\/\//i.test(trimmed)) {
        await apiFetch<AppPluginRecord>('/api/v1/app-plugins/install-url', {
          method: 'POST',
          body: JSON.stringify({ url: trimmed }),
        });
      } else {
        await apiFetch<AppPluginRecord>('/api/v1/app-plugins/install-dir', {
          method: 'POST',
          body: JSON.stringify({ path: trimmed }),
        });
      }
      setDirInput('');
      await refreshAppPlugins();
      await fetchCatalog();
    } catch (e) {
      setInstallError(e instanceof Error ? e.message : String(e));
    } finally {
      setMounting(false);
    }
  };

  const handleUploadArchive = async (file: File) => {
    setUploading(true);
    setInstallError('');
    try {
      const fd = new FormData();
      fd.append('file', file);
      await apiUploadForm<AppPluginRecord>('/api/v1/app-plugins/install-archive', fd);
      await refreshAppPlugins();
      await fetchCatalog();
    } catch (e) {
      setInstallError(e instanceof Error ? e.message : String(e));
    } finally {
      setUploading(false);
    }
  };

  const handleInstallCatalogItem = async (item: PluginCatalogItem) => {
    if (!item.download_url) return;
    setInstallingCatalogId(item.id);
    setInstallError('');
    try {
      await apiFetch<AppPluginRecord>('/api/v1/app-plugins/install-url', {
        method: 'POST',
        body: JSON.stringify({ url: item.download_url, sha256: item.sha256 || '' }),
      });
      await refreshAppPlugins();
      await fetchCatalog();
      onFlash(formatMsg(locale, 'appPlugins.marketInstalledSuccess', { name: item.name }));
      setSelectedCatalogItem((prev) =>
        prev && prev.id === item.id
          ? { ...prev, installed: true, installed_version: item.version, update_available: false }
          : prev,
      );
    } catch (e) {
      setInstallError(e instanceof Error ? e.message : String(e));
    } finally {
      setInstallingCatalogId(null);
    }
  };

  const handleCreateHook = async () => {
    const id = newHookId.trim();
    if (!id || !newHookSource.trim()) return;
    setCreatingHook(true);
    setHookCreateError('');
    try {
      const created = await apiFetch<AppPluginRecord>('/api/v1/app-plugins/install-hook', {
        method: 'POST',
        body: JSON.stringify({
          id,
          name: newHookName.trim() || id,
          description: newHookDesc.trim(),
          source_ts: newHookSource,
        }),
      });
      setHookModalOpen(false);
      await refreshAppPlugins();
      onFlash(formatMsg(locale, 'appPlugins.hookSourceSaved', { name: created.name || id }));
    } catch (e) {
      setHookCreateError(e instanceof Error ? e.message : String(e));
    } finally {
      setCreatingHook(false);
    }
  };

  const handleSaveHookSource = async (p: AppPluginRecord) => {
    setHookSourceSaving(true);
    setHookSourceError('');
    try {
      const saved = await apiFetch<AppPluginRecord>(`/api/v1/app-plugins/${encodeURIComponent(p.id)}/source`, {
        method: 'PUT',
        body: JSON.stringify({
          name: p.name,
          description: p.description,
          source_ts: hookEditSource,
        }),
      });
      setFeedbackById((prev) => ({
        ...prev,
        [p.id]: { ok: true, text: formatMsg(locale, 'appPlugins.hookSourceSaved', { name: saved.name || p.name }) },
      }));
      onFlash(formatMsg(locale, 'appPlugins.hookSourceSaved', { name: saved.name || p.name }));
      await refreshAppPlugins();
    } catch (e) {
      const msg = e instanceof Error ? e.message : String(e);
      setHookSourceError(msg);
      setFeedbackById((prev) => ({
        ...prev,
        [p.id]: { ok: false, text: msg },
      }));
    } finally {
      setHookSourceSaving(false);
    }
  };

  const updateFieldVal = (pluginId: string, field: AppPluginSettingField, val: unknown) => {
    if (field.type === 'password') {
      setDraftSecrets((prev) => ({
        ...prev,
        [pluginId]: { ...(prev[pluginId] || {}), [field.key]: String(val ?? '') },
      }));
      return;
    }
    setDraftConfig((prev) => ({
      ...prev,
      [pluginId]: { ...(prev[pluginId] || {}), [field.key]: val },
    }));
  };

  const handleSavePlugin = async (p: AppPluginRecord, overrideEnabled?: boolean) => {
    setSavingId(p.id);
    try {
      const cfg = draftConfig[p.id] || p.config || {};
      const secs = draftSecrets[p.id] || {};
      const scope = draftScope[p.id] ?? (p.scope === 'runners' ? 'runners' : 'global');
      const allowedRunners = draftAllowedRunners[p.id] ?? p.allowed_runner_ids ?? [];
      const saved = await apiFetch<AppPluginRecord>(`/api/v1/app-plugins/${encodeURIComponent(p.id)}`, {
        method: 'PUT',
        body: JSON.stringify({
          enabled: overrideEnabled !== undefined ? overrideEnabled : p.enabled,
          config: cfg,
          secrets: secs,
          scope,
          allowed_runner_ids: allowedRunners,
        }),
      });
      setDraftConfig((prev) => ({ ...prev, [p.id]: { ...(saved.config || {}) } }));
      setDraftSecrets((prev) => ({ ...prev, [p.id]: {} }));
      setDraftScope((prev) => ({ ...prev, [p.id]: saved.scope === 'runners' ? 'runners' : 'global' }));
      setDraftAllowedRunners((prev) => ({ ...prev, [p.id]: [...(saved.allowed_runner_ids || [])] }));
      setFeedbackById((prev) => ({
        ...prev,
        [p.id]: { ok: true, text: formatMsg(locale, 'appPlugins.saved', { name: p.name }) },
      }));
      onFlash(formatMsg(locale, 'appPlugins.saved', { name: p.name }));
      await refreshAppPlugins();
    } catch (e) {
      setFeedbackById((prev) => ({
        ...prev,
        [p.id]: { ok: false, text: e instanceof Error ? e.message : String(e) },
      }));
    } finally {
      setSavingId(null);
    }
  };

  const handleInvokeAction = async (p: AppPluginRecord, actionId: string, actionLabel: string) => {
    const key = `${p.id}:${actionId}`;
    setInvokingKey(key);
    try {
      await handleSavePlugin(p);
      const res = await apiFetch<{ ok?: boolean; error?: string; result?: unknown }>(
        `/api/v1/app-plugins/${encodeURIComponent(p.id)}/invoke`,
        {
          method: 'POST',
          body: JSON.stringify({ action: actionId, payload: {} }),
        },
      );
      await refreshAppPlugins();
      if (res?.ok === false) {
        setFeedbackById((prev) => ({
          ...prev,
          [p.id]: {
            ok: false,
            text: formatMsg(locale, 'appPlugins.actionFailed', {
              action: actionLabel,
              error: res.error || 'unknown',
            }),
          },
        }));
      } else {
        setFeedbackById((prev) => ({
          ...prev,
          [p.id]: {
            ok: true,
            text: formatMsg(locale, 'appPlugins.actionSuccess', { action: actionLabel }),
          },
        }));
      }
    } catch (e) {
      setFeedbackById((prev) => ({
        ...prev,
        [p.id]: {
          ok: false,
          text: formatMsg(locale, 'appPlugins.actionFailed', {
            action: actionLabel,
            error: e instanceof Error ? e.message : String(e),
          }),
        },
      }));
    } finally {
      setInvokingKey(null);
    }
  };

  const handleUninstall = async (pluginId: string) => {
    if (settingsPluginId === pluginId) {
      setSettingsPluginId(null);
    }
    await apiFetch(`/api/v1/app-plugins/${encodeURIComponent(pluginId)}`, { method: 'DELETE' });
    await refreshAppPlugins();
    await fetchCatalog();
  };

  const handleSyncProviderModels = async (p: AppPluginRecord) => {
    setSyncingModelsId(p.id);
    try {
      const res = await apiFetch<{ ok?: boolean; error?: string; models?: unknown[] }>(
        `/api/v1/app-plugins/${encodeURIComponent(p.id)}/sync-models`,
        { method: 'POST', body: JSON.stringify({}) },
      );
      const count = Array.isArray(res?.models) ? res.models.length : 0;
      const msg = formatMsg(locale, 'appPlugins.modelsSynced', { count });
      setFeedbackById((prev) => ({ ...prev, [p.id]: { ok: true, text: msg } }));
      onFlash(msg);
      await refreshAppPlugins();
    } catch (e) {
      setFeedbackById((prev) => ({
        ...prev,
        [p.id]: { ok: false, text: e instanceof Error ? e.message : String(e) },
      }));
    } finally {
      setSyncingModelsId(null);
    }
  };

  const handleOAuthStart = async (p: AppPluginRecord) => {
    setOauthStartingId(p.id);
    try {
      const res = await apiFetch<{
        ok?: boolean;
        error?: string;
        data?: { auth_url?: string; verification_uri?: string; user_code?: string };
      }>(`/api/v1/app-plugins/${encodeURIComponent(p.id)}/oauth/start`, {
        method: 'POST',
        body: JSON.stringify({}),
      });
      const data = res?.data || {};
      if (data.user_code) {
        const msg = formatMsg(locale, 'appPlugins.oauthDeviceCode', {
          code: data.user_code,
          url: data.verification_uri || data.auth_url || '',
        });
        setFeedbackById((prev) => ({ ...prev, [p.id]: { ok: true, text: msg } }));
      }
      if (data.auth_url && typeof window !== 'undefined' && typeof window.open === 'function') {
        window.open(data.auth_url, '_blank', 'noopener,noreferrer');
      }
    } catch (e) {
      setFeedbackById((prev) => ({
        ...prev,
        [p.id]: { ok: false, text: e instanceof Error ? e.message : String(e) },
      }));
    } finally {
      setOauthStartingId(null);
    }
  };

  const categoryTabs = [
    { id: 'all', labelKey: 'appPlugins.filterAll' },
    { id: 'providers', labelKey: 'appPlugins.filterProviders' },
    { id: 'workflows', labelKey: 'appPlugins.filterWorkflows' },
    { id: 'hooks', labelKey: 'appPlugins.filterHooks' },
    { id: 'builtin', labelKey: 'appPlugins.filterBuiltin' },
    { id: 'tools', labelKey: 'appPlugins.filterTools' },
    { id: 'apps', labelKey: 'appPlugins.filterApps' },
  ] as const;

  const marketCategoryTabs = [
    { id: 'all', labelKey: 'appPlugins.filterAll' },
    { id: 'providers', labelKey: 'appPlugins.filterProviders' },
    { id: 'workflows', labelKey: 'appPlugins.filterWorkflows' },
    { id: 'hooks', labelKey: 'appPlugins.filterHooks' },
    { id: 'tools', labelKey: 'appPlugins.filterTools' },
    { id: 'apps', labelKey: 'appPlugins.filterApps' },
  ] as const;

  const officialItems = catalog?.official || [];
  const communityItems = catalog?.community || [];
  const catalogSources = catalog?.sources || [];
  const enabledCatalogSources = catalogSources.filter((s) => s.enabled);
  const totalCatalogCount = officialItems.length + communityItems.length;
  const activeCatalogRaw = marketTab === 'official' ? officialItems : communityItems;
  const installedIds = new Set(appPlugins.map((p) => p.id));
  const installedVersions = new Map(appPlugins.map((p) => [p.id, p.version]));

  const activeCatalogAnnotated = activeCatalogRaw.map((item) => {
    const localVer = installedVersions.get(item.id);
    const isInstalled = Boolean(item.installed || installedIds.has(item.id));
    const hasUpdate = Boolean(
      item.update_available || (isInstalled && localVer && item.version && localVer !== item.version),
    );
    return {
      ...item,
      installed: isInstalled,
      installed_version: item.installed_version || localVer,
      update_available: hasUpdate,
    };
  });

  const previewCatalog = activeCatalogAnnotated.slice(0, MARKET_PREVIEW_LIMIT);
  const remainingPreviewCount = Math.max(0, activeCatalogAnnotated.length - MARKET_PREVIEW_LIMIT);

  const normalizedQuery = marketSearch.trim().toLowerCase();
  const modalFilteredCatalog = activeCatalogAnnotated.filter((item) => {
    if (marketSourceFilter !== 'all' && item.source_id !== marketSourceFilter) return false;
    if (!matchesCatalogCategory(item, marketCategory)) return false;
    if (!normalizedQuery) return true;
    const hay = [
      item.name,
      item.id,
      item.description,
      item.source_name || '',
      ...(item.provides || []),
      ...(item.workflows || []).map((w) => w.name),
    ]
      .join(' ')
      .toLowerCase();
    return hay.includes(normalizedQuery);
  });

  const filteredPlugins = appPlugins.filter((p) => matchesPluginCategory(p, categoryFilter));

  const renderCatalogCard = (item: PluginCatalogItem, inModal: boolean) => {
    const busy = installingCatalogId === item.id;
    const prefix = inModal ? 'app-plugins-modal-catalog' : 'app-plugins-catalog';
    const dlLower = (item.download_url || '').toLowerCase();
    const srcLower = (item.source_url || '').toLowerCase();
    const isLocalItem = dlLower.startsWith('file://') || srcLower.startsWith('file://');
    const isRunnerItem = dlLower.startsWith('runner://') || srcLower.startsWith('runner://');
    const isDirectDevItem = isLocalItem || isRunnerItem;
    const canReinstallDirect = Boolean(isDirectDevItem && item.installed && !item.update_available);
    const showSourceTag = (enabledCatalogSources.length > 1 || isDirectDevItem) && Boolean(item.source_name);
    return (
      <div
        key={`${inModal ? 'modal' : 'preview'}-${item.id}`}
        data-testid={`${prefix}-card-${item.id}`}
        onClick={() => setSelectedCatalogItem(item)}
        className="flex cursor-pointer flex-col justify-between gap-3 rounded-2xl border border-border bg-card p-5 transition-colors hover:border-border-hover hover:bg-hover/30"
      >
        <div className="space-y-2.5">
          <div className="flex items-start justify-between gap-2.5">
            <div className="flex min-w-0 items-center gap-3">
              <div className="flex size-9 shrink-0 items-center justify-center rounded-xl border border-border bg-surface text-foreground-subtle">
                <Puzzle className="size-4" />
              </div>
              <div className="min-w-0">
                <div className="truncate text-ui-base font-medium text-foreground">{item.name}</div>
                <div className="flex items-center gap-1.5 text-ui-xs text-success-surface-fg">
                  <ShieldCheck className="size-3 shrink-0" />
                  <span className="truncate">
                    {formatMsg(
                      locale,
                      item.official ? 'appPlugins.marketOfficialBadge' : 'appPlugins.marketCommunityBadge',
                    )}
                  </span>
                  {isLocalItem && (
                    <span className="rounded border border-border bg-surface px-1 py-0.2 text-[10px] font-medium text-foreground-subtle">
                      {formatMsg(locale, 'appPlugins.sourcesLocalBadge')}
                    </span>
                  )}
                  {isRunnerItem && (
                    <span className="rounded border border-border bg-surface px-1 py-0.2 text-[10px] font-medium text-foreground-subtle">
                      {formatMsg(locale, 'appPlugins.sourcesRunnerBadge')}
                    </span>
                  )}
                  {showSourceTag && (
                    <span className="truncate rounded border border-border bg-surface px-1 py-0.2 text-[10px] text-foreground-subtlest">
                      {item.source_name}
                    </span>
                  )}
                </div>
              </div>
            </div>

            <button
              type="button"
              data-testid={`${prefix}-install-${item.id}`}
              disabled={busy || (item.installed && !item.update_available && !canReinstallDirect) || !item.download_url}
              onClick={(e) => {
                e.stopPropagation();
                void handleInstallCatalogItem(item);
              }}
              className={`inline-flex h-7 shrink-0 items-center gap-1 rounded-lg border px-2.5 text-ui-xs font-medium transition-colors ${
                item.installed && !item.update_available && !canReinstallDirect
                  ? 'border-border bg-surface text-foreground-subtle'
                  : 'border-border bg-card text-foreground hover:bg-hover'
              } disabled:opacity-60`}
            >
              {item.installed && !item.update_available && !canReinstallDirect ? (
                <>
                  <Check className="size-3 text-success-surface-fg" />
                  <span>{formatMsg(locale, 'appPlugins.marketInstalled')}</span>
                </>
              ) : (
                <>
                  <Download className="size-3" />
                  <span>
                    {formatMsg(
                      locale,
                      busy
                        ? 'appPlugins.marketInstalling'
                        : item.update_available
                          ? 'appPlugins.marketUpdate'
                          : canReinstallDirect
                            ? 'appPlugins.marketReinstall'
                            : 'appPlugins.marketInstall',
                    )}
                  </span>
                </>
              )}
            </button>
          </div>

          {item.description && (
            <p className="line-clamp-2 text-ui-sm leading-relaxed text-foreground-subtle">{item.description}</p>
          )}
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border/60 pt-3 text-ui-xs text-foreground-subtlest">
          <div className="flex flex-wrap items-center gap-1.5">
            {(item.provides || []).slice(0, 3).map((cap) => (
              <span
                key={cap}
                className="rounded-md border border-border bg-surface px-1.5 py-0.5 font-mono text-ui-xs text-foreground-subtle"
              >
                {cap}
              </span>
            ))}
            <span className="font-mono text-ui-xs">v{item.version}</span>
          </div>
          <button
            type="button"
            data-testid={`${prefix}-detail-${item.id}`}
            onClick={(e) => {
              e.stopPropagation();
              setSelectedCatalogItem(item);
            }}
            className="text-ui-xs font-medium text-foreground-subtle hover:text-foreground hover:underline"
          >
            {formatMsg(locale, 'appPlugins.marketDetails')}
          </button>
        </div>
      </div>
    );
  };

  const renderSettingsModalBody = (p: AppPluginRecord) => {
    const schema = p.manifest?.settings_schema || [];
    const actions = p.manifest?.actions || [];
    const cfg = draftConfig[p.id] || p.config || {};
    const secs = draftSecrets[p.id] || {};
    const scopeVal = draftScope[p.id] ?? (p.scope === 'runners' ? 'runners' : 'global');
    const allowedRunnerIds = draftAllowedRunners[p.id] ?? p.allowed_runner_ids ?? [];
    const fb = feedbackById[p.id];
    const provides = getPluginProvides(p);
    const targets = getPluginTargets(p);
    const hasRunnerTarget = targets.includes('runner') || p.scope === 'runners' || runners.length > 0;
    const isBuiltin = Boolean(p.builtin || p.runtime === 'builtin');
    const isProviderPlugin = provides.some((c) => c.toLowerCase() === 'ai.provider');
    const isHookPlugin = isHookAppPlugin(p);
    const providerDriver = p.manifest?.provider?.driver;
    const isOAuthProvider = isProviderPlugin && p.manifest?.provider?.auth_mode === 'oauth';
    const bundledWorkflows = p.manifest?.workflows || [];
    const bundledSkills = p.manifest?.skills || [];
    const serverTools = p.manifest?.server_tools || [];
    const eventTransports = p.manifest?.event_trigger?.transports || [];
    const cronTriggers = p.manifest?.cron_triggers || [];

    return (
      <div className="space-y-4">
        <div className="space-y-2 rounded-xl border border-border bg-surface/60 p-4 text-ui-xs">
          <div className="flex flex-wrap items-center gap-1.5">
            {isBuiltin && (
              <span
                data-testid={`app-plugin-builtin-badge-${p.id}`}
                className="rounded-md border border-border bg-card px-1.5 py-0.5 text-ui-xs font-medium text-foreground"
              >
                {formatMsg(locale, 'appPlugins.badgeBuiltin')}
              </span>
            )}
            <span
              data-testid={`app-plugin-runtime-badge-${p.id}`}
              className="rounded-md border border-border bg-card px-1.5 py-0.5 font-mono text-ui-xs text-foreground-subtle"
            >
              {formatMsg(locale, 'appPlugins.badgeRuntime', { runtime: p.runtime || 'js' })}
            </span>
            {provides.map((cap) => (
              <span
                key={cap}
                className="rounded-md border border-border bg-card px-1.5 py-0.5 font-mono text-ui-xs text-foreground-subtle"
              >
                {cap}
              </span>
            ))}
            {isProviderPlugin && providerDriver && (
              <span
                data-testid={`app-plugin-provider-driver-${p.id}`}
                className="rounded-md border border-border bg-card px-1.5 py-0.5 font-mono text-ui-xs text-foreground-subtle"
              >
                {formatMsg(locale, 'appPlugins.providerDriver', { driver: providerDriver })}
              </span>
            )}
          </div>
          {p.description && <p className="text-ui-sm leading-relaxed text-foreground-subtle">{p.description}</p>}
          {bundledWorkflows.length > 0 && (
            <div data-testid={`app-plugin-workflows-${p.id}`} className="font-mono text-ui-xs text-foreground-subtle">
              {formatMsg(locale, 'appPlugins.bundledWorkflows', {
                list: bundledWorkflows.map((w) => `/${w.name}`).join(', '),
              })}
            </div>
          )}
          {bundledSkills.length > 0 && (
            <div data-testid={`app-plugin-skills-${p.id}`} className="text-ui-xs text-foreground-subtlest">
              {formatMsg(locale, 'appPlugins.bundledSkills', {
                count: bundledSkills.length,
              })}
            </div>
          )}
          {serverTools.length > 0 && (
            <div data-testid={`app-plugin-server-tools-${p.id}`} className="font-mono text-ui-xs text-foreground-subtle">
              {formatMsg(locale, 'appPlugins.serverToolsLabel', {
                list: serverTools.map((t) => t.name).join(', '),
              })}
            </div>
          )}
          {eventTransports.length > 0 && (
            <div data-testid={`app-plugin-event-transports-${p.id}`} className="text-ui-xs text-foreground-subtlest">
              {formatMsg(locale, 'appPlugins.eventTriggerLabel', {
                list: eventTransports.join(', '),
              })}
            </div>
          )}
          {cronTriggers.length > 0 && (
            <div data-testid={`app-plugin-cron-triggers-${p.id}`} className="text-ui-xs text-foreground-subtlest">
              {formatMsg(locale, 'appPlugins.cronTriggersLabel', {
                count: cronTriggers.length,
              })}
            </div>
          )}
          {(p.manifest?.permissions || []).length > 0 && (
            <div className="text-ui-xs text-foreground-subtlest">
              {formatMsg(locale, 'appPlugins.permissionsLabel', {
                perms: (p.manifest?.permissions || []).join(', '),
              })}
            </div>
          )}
        </div>

        {/* Dedicated rich panels for builtin Browser Use & Computer Use */}
        {p.id === 'browser-use' && <SettingsBrowserSection onFlash={onFlash} />}
        {p.id === 'computer-use' && <SettingsComputerSection onFlash={onFlash} />}

        {/* TypeScript Hook Script editor for agent.hook plugins */}
        {isHookPlugin && (
          <div className="space-y-3 rounded-xl border border-border p-4">
            <div className="flex items-center justify-between gap-2">
              <span className="inline-flex items-center gap-1.5 text-ui-xs font-medium text-foreground-subtle">
                <Code2 className="size-3.5" />
                <span>{formatMsg(locale, 'appPlugins.hookSourceLabel')}</span>
              </span>
              {hookSourceLoading && (
                <span className="text-ui-xs text-foreground-subtlest">
                  {formatMsg(locale, 'appPlugins.hookLoadingSource')}
                </span>
              )}
            </div>
            <CodeEditorWithHighlight
              value={hookEditSource}
              onChange={setHookEditSource}
              language="ts"
              rows={11}
            />
            {hookSourceError && (
              <div className="flex items-center gap-1.5 text-ui-xs text-destructive">
                <AlertCircle className="size-3.5 shrink-0" />
                <span>{hookSourceError}</span>
              </div>
            )}
            <div className="flex justify-end">
              <button
                type="button"
                data-testid={`app-plugin-hook-save-${p.id}`}
                disabled={hookSourceLoading || hookSourceSaving}
                onClick={() => void handleSaveHookSource(p)}
                className="inline-flex h-8 items-center rounded-lg bg-primary px-3.5 text-ui-sm font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50"
              >
                {formatMsg(locale, 'appPlugins.hookSaveSource')}
              </button>
            </div>
          </div>
        )}

        {/* Generic Schema Fields */}
        {schema.length > 0 && (
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            {schema.map((field) => {
              const testId = `app-plugin-field-${p.id}-${field.key}`;
              if (field.type === 'boolean') {
                const boolVal = Boolean(cfg[field.key] ?? field.default);
                return (
                  <div
                    key={field.key}
                    className="flex items-center justify-between gap-4 rounded-xl border border-border px-4 py-3 sm:col-span-2"
                  >
                    <div className="min-w-0">
                      <div className="text-ui-sm font-medium text-foreground">{field.label}</div>
                      {field.description && (
                        <div className="mt-0.5 text-ui-xs text-foreground-subtle">{field.description}</div>
                      )}
                    </div>
                    <Toggle
                      testId={testId}
                      checked={boolVal}
                      onChange={(checked) => updateFieldVal(p.id, field, checked)}
                      label={field.label}
                    />
                  </div>
                );
              }

              if (field.type === 'multiselect' && Array.isArray(field.options)) {
                const selected = Array.isArray(cfg[field.key])
                  ? (cfg[field.key] as string[])
                  : Array.isArray(field.default)
                    ? (field.default as string[])
                    : [];
                return (
                  <div key={field.key} className="space-y-1.5 sm:col-span-2">
                    <div className="text-ui-xs font-medium text-foreground-subtle">{field.label}</div>
                    <div className="flex flex-wrap gap-3">
                      {field.options.map((opt) => {
                        const checked = selected.includes(opt.value);
                        return (
                          <label key={opt.value} className="inline-flex cursor-pointer items-center gap-1.5 text-ui-sm text-foreground">
                            <input
                              type="checkbox"
                              checked={checked}
                              onChange={() => {
                                const next = checked
                                  ? selected.filter((v) => v !== opt.value)
                                  : [...selected, opt.value];
                                updateFieldVal(p.id, field, next);
                              }}
                            />
                            <span>{opt.label}</span>
                          </label>
                        );
                      })}
                    </div>
                  </div>
                );
              }

              if (field.type === 'select' && Array.isArray(field.options)) {
                const selVal = String(cfg[field.key] ?? field.default ?? '');
                return (
                  <div key={field.key}>
                    <label className="mb-1.5 block text-ui-xs font-medium text-foreground-subtle">{field.label}</label>
                    <select
                      data-testid={testId}
                      value={selVal}
                      onChange={(e) => updateFieldVal(p.id, field, e.target.value)}
                      className={settingsSelectClass}
                    >
                      {field.options.map((opt) => (
                        <option key={opt.value} value={opt.value}>
                          {opt.label}
                        </option>
                      ))}
                    </select>
                  </div>
                );
              }

              const isSecret = field.type === 'password';
              const rawVal = isSecret
                ? secs[field.key] || ''
                : cfg[field.key] !== undefined
                  ? String(cfg[field.key])
                  : field.default !== undefined
                    ? String(field.default)
                    : '';
              const secretSet = isSecret && Boolean(p.has_secrets?.[field.key]);

              return (
                <div key={field.key}>
                  <label className="mb-1.5 block text-ui-xs font-medium text-foreground-subtle">{field.label}</label>
                  <input
                    type={isSecret ? 'password' : field.type === 'number' ? 'number' : 'text'}
                    data-testid={testId}
                    value={rawVal}
                    onChange={(e) =>
                      updateFieldVal(
                        p.id,
                        field,
                        field.type === 'number' ? Number(e.target.value) || 0 : e.target.value,
                      )
                    }
                    placeholder={
                      secretSet ? formatMsg(locale, 'appPlugins.secretSetPlaceholder') : field.placeholder || ''
                    }
                    className={settingsInputClass}
                  />
                  {field.description && (
                    <div className="mt-1 text-ui-xs text-foreground-subtlest">{field.description}</div>
                  )}
                </div>
              );
            })}
          </div>
        )}

        {/* Runner Scope */}
        {hasRunnerTarget && (
          <div className="space-y-2.5 rounded-xl border border-border p-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-ui-xs font-medium text-foreground-subtle">
                {formatMsg(locale, 'appPlugins.scopeLabel')}
              </span>
              <select
                data-testid={`app-plugin-scope-select-${p.id}`}
                value={scopeVal}
                onChange={(e) =>
                  setDraftScope((prev) => ({
                    ...prev,
                    [p.id]: e.target.value === 'runners' ? 'runners' : 'global',
                  }))
                }
                className={`${settingsSelectClass} h-8 w-auto min-w-[140px] text-ui-xs`}
              >
                <option value="global">{formatMsg(locale, 'appPlugins.scopeGlobal')}</option>
                <option value="runners">{formatMsg(locale, 'appPlugins.scopeRunners')}</option>
              </select>
            </div>
            {scopeVal === 'runners' &&
              (runners.length === 0 ? (
                <div className="text-ui-xs text-foreground-subtlest">
                  {formatMsg(locale, 'appPlugins.scopeNoRunners')}
                </div>
              ) : (
                <div className="flex flex-wrap gap-3 pt-1">
                  {runners.map((r) => {
                    const checked = allowedRunnerIds.includes(r.id);
                    return (
                      <label key={r.id} className="inline-flex cursor-pointer items-center gap-1.5 text-ui-sm text-foreground">
                        <input
                          type="checkbox"
                          data-testid={`app-plugin-runner-${p.id}-${r.id}`}
                          checked={checked}
                          onChange={() => {
                            const next = checked
                              ? allowedRunnerIds.filter((id) => id !== r.id)
                              : [...allowedRunnerIds, r.id];
                            setDraftAllowedRunners((prev) => ({ ...prev, [p.id]: next }));
                          }}
                        />
                        <span>{r.name || r.id}</span>
                      </label>
                    );
                  })}
                </div>
              ))}
          </div>
        )}

        {/* Status, Actions & Save */}
        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border pt-3">
          <div className="space-y-0.5 text-ui-xs">
            {fb && (
              <div
                data-testid={`app-plugin-feedback-${p.id}`}
                className={`flex items-center gap-1 ${fb.ok ? 'text-success-surface-fg' : 'text-destructive'}`}
              >
                {fb.ok ? <Check className="size-3.5" /> : <AlertCircle className="size-3.5" />}
                <span>{fb.text}</span>
              </div>
            )}
            {p.last_run_at > 0 && (
              <div className="text-foreground-subtlest">
                {formatMsg(locale, 'appPlugins.lastRun', {
                  time: formatRelativeTimeShort(p.last_run_at, locale),
                })}
              </div>
            )}
            {p.last_error && (
              <div className="text-destructive">{formatMsg(locale, 'appPlugins.lastError', { error: p.last_error })}</div>
            )}
          </div>

          <div className="flex flex-wrap items-center gap-2">
            {isProviderPlugin && (
              <button
                type="button"
                data-testid={`app-plugin-sync-models-${p.id}`}
                disabled={syncingModelsId === p.id || savingId === p.id || Boolean(invokingKey)}
                onClick={() => void handleSyncProviderModels(p)}
                className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-ui-sm font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
              >
                <RefreshCw className="size-3.5" />
                <span>
                  {formatMsg(locale, syncingModelsId === p.id ? 'appPlugins.syncingModels' : 'appPlugins.syncModels')}
                </span>
              </button>
            )}
            {isOAuthProvider && (
              <button
                type="button"
                data-testid={`app-plugin-oauth-start-${p.id}`}
                disabled={oauthStartingId === p.id || savingId === p.id || Boolean(invokingKey)}
                onClick={() => void handleOAuthStart(p)}
                className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-ui-sm font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
              >
                <KeyRound className="size-3.5" />
                <span>
                  {formatMsg(locale, oauthStartingId === p.id ? 'appPlugins.oauthStarting' : 'appPlugins.oauthConnect')}
                </span>
              </button>
            )}
            {actions.map((act) => {
              const busy = invokingKey === `${p.id}:${act.id}`;
              return (
                <button
                  key={act.id}
                  type="button"
                  data-testid={`app-plugin-action-${p.id}-${act.id}`}
                  disabled={Boolean(invokingKey) || savingId === p.id}
                  onClick={() => void handleInvokeAction(p, act.id, act.label)}
                  className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-ui-sm font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
                >
                  <Play className="size-3.5" />
                  <span>{act.label}</span>
                  {busy && <span>…</span>}
                </button>
              );
            })}

            {(schema.length > 0 || hasRunnerTarget) && (
              <button
                type="button"
                data-testid={`app-plugin-save-${p.id}`}
                disabled={savingId === p.id || Boolean(invokingKey)}
                onClick={() => void handleSavePlugin(p)}
                className="inline-flex h-8 items-center rounded-lg bg-primary px-3.5 text-ui-sm font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50"
              >
                {formatMsg(locale, savingId === p.id ? 'appPlugins.saving' : 'appPlugins.saveConfig')}
              </button>
            )}
          </div>
        </div>
      </div>
    );
  };

  return (
    <div data-testid="settings-app-plugins" className="space-y-6">
      <SectionHeading
        title={formatMsg(locale, 'appPlugins.marketTitle')}
        description={
          catalogSources.length > 1
            ? formatMsg(locale, 'appPlugins.marketSourcesDesc', {
                enabled: enabledCatalogSources.length,
                total: catalogSources.length,
              })
            : formatMsg(locale, 'appPlugins.marketDesc', {
                source: catalog?.source_url || 'https://api.nex.xnure.com/v1/plugins',
              })
        }
      />

      {/* Marketplace Preview (shows up to 4 cards inline; rest in Marketplace Modal) */}
      <div data-testid="app-plugins-marketplace" className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="inline-flex items-center gap-0.5 rounded-lg border border-border bg-surface p-0.5 text-ui-xs">
            <button
              type="button"
              data-testid="app-plugins-market-tab-official"
              onClick={() => setMarketTab('official')}
              className={`rounded-md px-3 py-1 transition-colors ${
                marketTab === 'official'
                  ? 'bg-card font-medium text-foreground shadow-2xs'
                  : 'text-foreground-subtle hover:text-foreground'
              }`}
            >
              {formatMsg(locale, 'appPlugins.marketOfficialTab', { count: officialItems.length })}
            </button>
            <button
              type="button"
              data-testid="app-plugins-market-tab-community"
              onClick={() => setMarketTab('community')}
              className={`rounded-md px-3 py-1 transition-colors ${
                marketTab === 'community'
                  ? 'bg-card font-medium text-foreground shadow-2xs'
                  : 'text-foreground-subtle hover:text-foreground'
              }`}
            >
              {formatMsg(locale, 'appPlugins.marketCommunityTab', { count: communityItems.length })}
            </button>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            {totalCatalogCount > 0 && (
              <button
                type="button"
                data-testid="app-plugins-market-browse-all"
                onClick={() => setMarketModalOpen(true)}
                className="inline-flex h-8 items-center gap-1 rounded-lg border border-border bg-card px-3 text-ui-sm font-medium text-foreground transition-colors hover:bg-hover"
              >
                <span>{formatMsg(locale, 'appPlugins.marketBrowseAll', { count: totalCatalogCount })}</span>
                <ChevronRight className="size-3.5 text-foreground-subtlest" />
              </button>
            )}
            <button
              type="button"
              data-testid="app-plugins-manage-sources-btn"
              onClick={() => {
                setSourceError('');
                setSourcesModalOpen(true);
              }}
              className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-ui-sm font-medium text-foreground transition-colors hover:bg-hover"
            >
              <Globe className="size-3.5" />
              <span>
                {formatMsg(locale, 'appPlugins.marketManageSources', {
                  count: catalogSources.length || 1,
                })}
              </span>
            </button>
            <button
              type="button"
              data-testid="app-plugins-catalog-refresh"
              disabled={catalogLoading}
              onClick={() => void handleRefreshCatalog()}
              className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-ui-sm font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
            >
              <RefreshCw className={`size-3.5 ${catalogLoading ? 'animate-spin' : ''}`} />
              <span>{formatMsg(locale, catalogLoading ? 'appPlugins.marketRefreshing' : 'appPlugins.marketRefresh')}</span>
            </button>
          </div>
        </div>

        {catalog?.error && (
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-border bg-card px-4 py-2.5 text-ui-sm text-foreground-subtle">
            <div className="flex min-w-0 items-center gap-2">
              <AlertCircle className="size-4 shrink-0 text-destructive" />
              <span className="truncate">{formatMsg(locale, 'appPlugins.marketError', { error: catalog.error })}</span>
            </div>
            {totalCatalogCount > 0 && (
              <span className="shrink-0 text-ui-xs text-foreground-subtlest">
                {formatMsg(locale, 'appPlugins.marketCachedFallbackHint')}
              </span>
            )}
          </div>
        )}

        {activeCatalogAnnotated.length === 0 ? (
          <SettingsGroupCard>
            <div
              data-testid={marketTab === 'community' ? 'app-plugins-community-empty' : 'app-plugins-official-empty'}
              className="px-5 py-10 text-center text-ui-sm text-foreground-subtlest"
            >
              {formatMsg(
                locale,
                marketTab === 'community' ? 'appPlugins.marketEmptyCommunity' : 'appPlugins.marketEmptyOfficial',
              )}
            </div>
          </SettingsGroupCard>
        ) : (
          <div className="space-y-3">
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              {previewCatalog.map((item) => renderCatalogCard(item, false))}
            </div>
            {remainingPreviewCount > 0 && (
              <button
                type="button"
                data-testid="app-plugins-market-view-more"
                onClick={() => setMarketModalOpen(true)}
                className="flex w-full items-center justify-center gap-1.5 rounded-xl border border-dashed border-border bg-card px-4 py-2.5 text-ui-sm font-medium text-foreground-subtle transition-colors hover:border-border-hover hover:bg-hover hover:text-foreground"
              >
                <span>{formatMsg(locale, 'appPlugins.marketViewMore', { count: remainingPreviewCount })}</span>
                <ChevronRight className="size-4" />
              </button>
            )}
          </div>
        )}
      </div>

      {/* Compact Single-Row Installed & Built-in Plugins */}
      <div className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <SectionHeading title={formatMsg(locale, 'appPlugins.installedHeading')} />
          <button
            type="button"
            data-testid="app-plugins-new-hook-btn"
            onClick={() => {
              setHookCreateError('');
              setHookModalOpen(true);
            }}
            className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-ui-sm font-medium text-foreground transition-colors hover:bg-hover"
          >
            <Plus className="size-3.5" />
            <span>{formatMsg(locale, 'appPlugins.newHookBtn')}</span>
          </button>
        </div>

        {appPlugins.length > 0 && (
          <div data-testid="app-plugins-category-tabs" className="flex flex-wrap items-center gap-1.5">
            {categoryTabs.map((tab) => {
              const active = categoryFilter === tab.id;
              return (
                <button
                  key={tab.id}
                  type="button"
                  data-testid={`app-plugins-filter-${tab.id}`}
                  onClick={() => setCategoryFilter(tab.id)}
                  className={`rounded-lg border px-2.5 py-1 text-ui-xs font-medium transition-colors ${
                    active
                      ? 'border-transparent bg-primary text-primary-foreground'
                      : 'border-border bg-card text-foreground-subtle hover:bg-hover hover:text-foreground'
                  }`}
                >
                  {formatMsg(locale, tab.labelKey)}
                </button>
              );
            })}
          </div>
        )}

        <SettingsGroupCard>
          {appPlugins.length === 0 ? (
            <div className="px-5 py-10 text-center text-ui-sm text-foreground-subtlest">
              {formatMsg(locale, 'appPlugins.empty')}
            </div>
          ) : filteredPlugins.length === 0 ? (
            <div className="px-5 py-10 text-center text-ui-sm text-foreground-subtlest">
              {formatMsg(locale, 'appPlugins.filterEmpty')}
            </div>
          ) : (
            filteredPlugins.map((p) => {
              const schema = p.manifest?.settings_schema || [];
              const actions = p.manifest?.actions || [];
              const hasUi = Boolean(p.manifest?.ui?.entry);
              const hasRail = Boolean(p.manifest?.ui?.slots?.includes('rail'));
              const provides = getPluginProvides(p);
              const targets = getPluginTargets(p);
              const hasRunnerTarget = targets.includes('runner') || p.scope === 'runners' || runners.length > 0;
              const isBuiltin = Boolean(p.builtin || p.runtime === 'builtin');
              const isProviderPlugin = provides.some((c) => c.toLowerCase() === 'ai.provider');
              const isHookPlugin = isHookAppPlugin(p);
              const isSpecialBuiltin = p.id === 'browser-use' || p.id === 'computer-use';
              const hasSettings =
                isSpecialBuiltin ||
                isHookPlugin ||
                schema.length > 0 ||
                actions.length > 0 ||
                hasRunnerTarget ||
                isProviderPlugin;

              return (
                <div
                  key={p.id}
                  data-testid={`app-plugin-card-${p.id}`}
                  className="flex items-center justify-between gap-3 px-5 py-3.5"
                >
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <Puzzle className="size-4 shrink-0 text-foreground-subtle" />
                      <span className="truncate text-ui-base font-medium text-foreground">{p.name}</span>
                      <span className="rounded-md border border-border bg-surface px-1.5 py-0.5 font-mono text-ui-xs text-foreground-subtle">
                        v{p.version}
                      </span>
                      {isBuiltin && (
                        <span
                          data-testid={`app-plugin-builtin-badge-${p.id}`}
                          className="rounded-md border border-border bg-surface px-1.5 py-0.5 text-ui-xs font-medium text-foreground"
                        >
                          {formatMsg(locale, 'appPlugins.badgeBuiltin')}
                        </span>
                      )}
                      {isHookPlugin && (
                        <span className="rounded-md border border-border bg-surface px-1.5 py-0.5 text-ui-xs text-foreground-subtle">
                          {formatMsg(locale, 'appPlugins.badgeHook')}
                        </span>
                      )}
                      {provides.slice(0, 2).map((cap) => (
                        <span
                          key={cap}
                          className="rounded-md border border-border bg-surface px-1.5 py-0.5 font-mono text-ui-xs text-foreground-subtle"
                        >
                          {cap}
                        </span>
                      ))}
                      {p.last_error && (
                        <span className="inline-flex items-center gap-1 text-ui-xs text-destructive">
                          <AlertCircle className="size-3.5 shrink-0" />
                        </span>
                      )}
                    </div>
                    {p.description && (
                      <p className="mt-0.5 truncate text-ui-sm text-foreground-subtle">{p.description}</p>
                    )}
                  </div>

                  <div className="flex shrink-0 items-center gap-2">
                    {hasUi && p.enabled && (
                      <button
                        type="button"
                        data-testid={`app-plugin-open-${p.id}`}
                        onClick={() => (hasRail ? openPluginView(p.id) : openPluginRightTab(p.id))}
                        className="inline-flex h-8 items-center rounded-lg border border-border bg-card px-2.5 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover"
                      >
                        {formatMsg(locale, 'appPlugins.openUi')}
                      </button>
                    )}
                    {hasSettings && (
                      <button
                        type="button"
                        data-testid={`app-plugin-settings-${p.id}`}
                        onClick={() => setSettingsPluginId(p.id)}
                        className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-2.5 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover"
                      >
                        <Settings className="size-3.5" />
                        <span>{formatMsg(locale, 'appPlugins.settingsBtn')}</span>
                      </button>
                    )}
                    <Toggle
                      testId={`app-plugin-toggle-${p.id}`}
                      checked={p.enabled}
                      onChange={(checked) => void handleSavePlugin(p, checked)}
                      label={formatMsg(locale, 'appPlugins.enabled')}
                    />
                    {!isBuiltin && (
                      <button
                        type="button"
                        data-testid={`app-plugin-uninstall-${p.id}`}
                        title={formatMsg(locale, 'appPlugins.uninstall')}
                        onClick={() => void handleUninstall(p.id)}
                        className="flex size-8 items-center justify-center rounded-lg text-foreground-subtlest transition-colors hover:bg-destructive/10 hover:text-destructive"
                      >
                        <Trash2 className="size-4" />
                      </button>
                    )}
                  </div>
                </div>
              );
            })
          )}
        </SettingsGroupCard>
      </div>

      {/* Quick-Install Bar (local folder / URL / .nexapp archive) */}
      <div className="space-y-3">
        <SectionHeading title={formatMsg(locale, 'appPlugins.quickInstallLabel')} />
        <SettingsGroupCard>
          <div className="space-y-3 p-5 text-ui-sm">
            <div className="flex flex-wrap items-center gap-2">
              <input
                data-testid="app-plugins-install-dir-input"
                value={dirInput}
                onChange={(e) => setDirInput(e.target.value)}
                placeholder={formatMsg(locale, 'appPlugins.quickInstallPlaceholder')}
                className={`${settingsInputClass} min-w-[220px] flex-1`}
              />
              <button
                type="button"
                data-testid="app-plugins-mount-btn"
                disabled={mounting || !dirInput.trim()}
                onClick={() => void handleMountDir()}
                className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-primary px-3.5 text-ui-sm font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50"
              >
                <FolderInput className="size-3.5" />
                <span>{formatMsg(locale, mounting ? 'appPlugins.mounting' : 'appPlugins.marketInstall')}</span>
              </button>

              <input
                ref={fileInputRef}
                type="file"
                accept=".nexapp,.zip"
                className="hidden"
                onChange={(e) => {
                  const f = e.target.files?.[0];
                  e.target.value = '';
                  if (f) void handleUploadArchive(f);
                }}
              />
              <button
                type="button"
                data-testid="app-plugins-upload-btn"
                disabled={uploading}
                onClick={() => fileInputRef.current?.click()}
                className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-ui-sm font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
              >
                <Upload className="size-3.5" />
                <span>{formatMsg(locale, uploading ? 'appPlugins.uploading' : 'appPlugins.uploadArchiveBtn')}</span>
              </button>
            </div>
            {installError && (
              <div className="flex items-center gap-1.5 text-ui-xs text-destructive">
                <AlertCircle className="size-3.5 shrink-0" />
                <span>{installError}</span>
              </div>
            )}
          </div>
        </SettingsGroupCard>
      </div>

      {/* Plugin Settings Modal */}
      {settingsPlugin && (
        <div
          data-testid="app-plugin-settings-modal"
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
          onClick={() => setSettingsPluginId(null)}
        >
          <div
            className="flex max-h-[85vh] w-full max-w-2xl flex-col rounded-2xl border border-border bg-card shadow-xl"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center justify-between gap-3 border-b border-border px-6 py-4">
              <div className="flex min-w-0 items-center gap-3">
                <div className="flex size-9 shrink-0 items-center justify-center rounded-xl border border-border bg-surface text-foreground-subtle">
                  <Puzzle className="size-4" />
                </div>
                <div className="min-w-0">
                  <h3 className="truncate text-ui-lg font-semibold text-foreground">
                    {formatMsg(locale, 'appPlugins.settingsModalTitle', { name: settingsPlugin.name })}
                  </h3>
                  <div className="font-mono text-ui-xs text-foreground-subtlest">
                    {settingsPlugin.id} · v{settingsPlugin.version}
                  </div>
                </div>
              </div>
              <button
                type="button"
                aria-label={formatMsg(locale, 'appPlugins.marketClose')}
                onClick={() => setSettingsPluginId(null)}
                className="rounded-lg p-1 text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground"
              >
                <X className="size-4" />
              </button>
            </div>

            <div className="min-h-0 flex-1 overflow-y-auto px-6 py-5">
              {renderSettingsModalBody(settingsPlugin)}
            </div>
          </div>
        </div>
      )}

      {/* New Hook Script Modal */}
      {hookModalOpen && (
        <div
          data-testid="app-plugins-hook-modal"
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
          onClick={() => setHookModalOpen(false)}
        >
          <div
            className="flex max-h-[85vh] w-full max-w-2xl flex-col rounded-2xl border border-border bg-card shadow-xl"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-start justify-between gap-3 border-b border-border px-6 py-4">
              <div>
                <h3 className="text-ui-lg font-semibold text-foreground">
                  {formatMsg(locale, 'appPlugins.hookModalTitle')}
                </h3>
                <p className="mt-0.5 text-ui-xs text-foreground-subtle">
                  {formatMsg(locale, 'appPlugins.hookModalDesc')}
                </p>
              </div>
              <button
                type="button"
                aria-label={formatMsg(locale, 'appPlugins.marketClose')}
                onClick={() => setHookModalOpen(false)}
                className="rounded-lg p-1 text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground"
              >
                <X className="size-4" />
              </button>
            </div>

            <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-6 py-5">
              <div className="flex flex-wrap items-center gap-2">
                <span className="text-ui-xs text-foreground-subtle">
                  {formatMsg(locale, 'capabilities.pluginTemplates')}
                </span>
                {HOOK_PRESETS.map((preset) => (
                  <button
                    key={preset.id}
                    type="button"
                    onClick={() => {
                      setNewHookId(preset.id);
                      setNewHookName(preset.name);
                      setNewHookDesc(preset.description);
                      setNewHookSource(preset.code);
                    }}
                    className="rounded-lg border border-border bg-surface px-2.5 py-1 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover"
                  >
                    {formatMsg(locale, preset.labelKey)}
                  </button>
                ))}
              </div>

              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div>
                  <label className="mb-1.5 block text-ui-xs font-medium text-foreground-subtle">
                    {formatMsg(locale, 'appPlugins.hookIdLabel')}
                  </label>
                  <input
                    data-testid="app-plugins-hook-id-input"
                    value={newHookId}
                    onChange={(e) => setNewHookId(e.target.value)}
                    className={settingsMonoInputClass}
                  />
                </div>
                <div>
                  <label className="mb-1.5 block text-ui-xs font-medium text-foreground-subtle">
                    {formatMsg(locale, 'appPlugins.hookNameLabel')}
                  </label>
                  <input
                    data-testid="app-plugins-hook-name-input"
                    value={newHookName}
                    onChange={(e) => setNewHookName(e.target.value)}
                    className={settingsInputClass}
                  />
                </div>
              </div>

              <div>
                <label className="mb-1.5 block text-ui-xs font-medium text-foreground-subtle">
                  {formatMsg(locale, 'appPlugins.hookDescLabel')}
                </label>
                <input
                  data-testid="app-plugins-hook-desc-input"
                  value={newHookDesc}
                  onChange={(e) => setNewHookDesc(e.target.value)}
                  className={settingsInputClass}
                />
              </div>

              <div>
                <label className="mb-1.5 block text-ui-xs font-medium text-foreground-subtle">
                  {formatMsg(locale, 'appPlugins.hookSourceLabel')}
                </label>
                <CodeEditorWithHighlight
                  testId="plugin-ts-editor"
                  value={newHookSource}
                  onChange={setNewHookSource}
                  language="ts"
                  rows={11}
                />
              </div>

              {hookCreateError && (
                <div className="flex items-center gap-1.5 text-ui-xs text-destructive">
                  <AlertCircle className="size-3.5 shrink-0" />
                  <span>{hookCreateError}</span>
                </div>
              )}
            </div>

            <div className="flex items-center justify-end gap-2 border-t border-border px-6 py-4">
              <button
                type="button"
                onClick={() => setHookModalOpen(false)}
                className="inline-flex h-8 items-center rounded-lg border border-border bg-card px-3 text-ui-sm font-medium text-foreground transition-colors hover:bg-hover"
              >
                {formatMsg(locale, 'appPlugins.marketClose')}
              </button>
              <button
                type="button"
                data-testid="app-plugins-hook-submit-btn"
                disabled={creatingHook || !newHookId.trim() || !newHookSource.trim()}
                onClick={() => void handleCreateHook()}
                className="inline-flex h-8 items-center rounded-lg bg-primary px-4 text-ui-sm font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50"
              >
                {formatMsg(locale, 'appPlugins.hookCreateSubmit')}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Full Marketplace Modal */}
      {marketModalOpen && (
        <div
          data-testid="app-plugins-market-modal"
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
          onClick={() => setMarketModalOpen(false)}
        >
          <div
            className="flex max-h-[85vh] w-full max-w-4xl flex-col rounded-2xl border border-border bg-card shadow-xl"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-start justify-between gap-3 border-b border-border px-6 py-4">
              <div className="min-w-0">
                <div className="flex flex-wrap items-center gap-2">
                  <h3 className="text-ui-lg font-semibold text-foreground">
                    {formatMsg(locale, 'appPlugins.marketModalTitle')}
                  </h3>
                  {catalog?.from_cache && (
                    <span className="inline-flex items-center gap-1 rounded-md border border-border bg-surface px-1.5 py-0.5 text-ui-xs text-foreground-subtle">
                      <Database className="size-3" />
                      <span>{formatMsg(locale, 'appPlugins.marketCachedBadge')}</span>
                    </span>
                  )}
                </div>
                <p className="mt-0.5 text-ui-xs text-foreground-subtle">
                  {formatMsg(locale, 'appPlugins.marketModalDesc', {
                    count: totalCatalogCount,
                    sources: enabledCatalogSources.length || 1,
                  })}
                </p>
              </div>
              <div className="flex shrink-0 items-center gap-2">
                <button
                  type="button"
                  data-testid="app-plugins-market-modal-sources-btn"
                  onClick={() => {
                    setSourceError('');
                    setSourcesModalOpen(true);
                  }}
                  className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover"
                >
                  <Globe className="size-3.5" />
                  <span>
                    {formatMsg(locale, 'appPlugins.marketManageSources', {
                      count: catalogSources.length || 1,
                    })}
                  </span>
                </button>
                <button
                  type="button"
                  data-testid="app-plugins-market-modal-refresh"
                  disabled={catalogLoading}
                  onClick={() => void handleRefreshCatalog()}
                  className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
                >
                  <RefreshCw className={`size-3.5 ${catalogLoading ? 'animate-spin' : ''}`} />
                  <span>
                    {formatMsg(locale, catalogLoading ? 'appPlugins.marketRefreshing' : 'appPlugins.marketRefresh')}
                  </span>
                </button>
                <button
                  type="button"
                  aria-label={formatMsg(locale, 'appPlugins.marketClose')}
                  onClick={() => setMarketModalOpen(false)}
                  className="rounded-lg p-1 text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground"
                >
                  <X className="size-4" />
                </button>
              </div>
            </div>

            <div className="space-y-2.5 border-b border-border bg-surface/40 px-6 py-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="inline-flex items-center gap-0.5 rounded-lg border border-border bg-surface p-0.5 text-ui-xs">
                  <button
                    type="button"
                    data-testid="app-plugins-modal-tab-official"
                    onClick={() => setMarketTab('official')}
                    className={`rounded-md px-3 py-1 transition-colors ${
                      marketTab === 'official'
                        ? 'bg-card font-medium text-foreground shadow-2xs'
                        : 'text-foreground-subtle hover:text-foreground'
                    }`}
                  >
                    {formatMsg(locale, 'appPlugins.marketOfficialTab', { count: officialItems.length })}
                  </button>
                  <button
                    type="button"
                    data-testid="app-plugins-modal-tab-community"
                    onClick={() => setMarketTab('community')}
                    className={`rounded-md px-3 py-1 transition-colors ${
                      marketTab === 'community'
                        ? 'bg-card font-medium text-foreground shadow-2xs'
                        : 'text-foreground-subtle hover:text-foreground'
                    }`}
                  >
                    {formatMsg(locale, 'appPlugins.marketCommunityTab', { count: communityItems.length })}
                  </button>
                </div>

                <div className="flex flex-wrap items-center gap-2">
                  {enabledCatalogSources.length > 1 && (
                    <select
                      data-testid="app-plugins-market-source-filter"
                      value={marketSourceFilter}
                      onChange={(e) => setMarketSourceFilter(e.target.value)}
                      className={`${settingsSelectClass} h-8 w-auto min-w-[140px] text-ui-xs`}
                    >
                      <option value="all">{formatMsg(locale, 'appPlugins.marketSourceAll')}</option>
                      {enabledCatalogSources.map((src) => (
                        <option key={src.id} value={src.id}>
                          {src.name || src.url}
                        </option>
                      ))}
                    </select>
                  )}
                  <div className="relative">
                    <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-foreground-subtlest" />
                    <input
                      type="text"
                      data-testid="app-plugins-market-search"
                      value={marketSearch}
                      onChange={(e) => setMarketSearch(e.target.value)}
                      placeholder={formatMsg(locale, 'appPlugins.marketSearchPlaceholder')}
                      className="h-8 w-56 rounded-lg border border-border bg-input pl-8 pr-2.5 text-ui-sm text-foreground placeholder-foreground-subtlest focus:outline-none"
                    />
                  </div>
                </div>
              </div>

              <div className="flex flex-wrap items-center gap-1.5">
                {marketCategoryTabs.map((tab) => {
                  const active = marketCategory === tab.id;
                  return (
                    <button
                      key={tab.id}
                      type="button"
                      data-testid={`app-plugins-market-filter-${tab.id}`}
                      onClick={() => setMarketCategory(tab.id)}
                      className={`rounded-lg border px-2.5 py-1 text-ui-xs font-medium transition-colors ${
                        active
                          ? 'border-transparent bg-primary text-primary-foreground'
                          : 'border-border bg-card text-foreground-subtle hover:bg-hover hover:text-foreground'
                      }`}
                    >
                      {formatMsg(locale, tab.labelKey)}
                    </button>
                  );
                })}
              </div>
            </div>

            <div className="min-h-0 flex-1 overflow-y-auto px-6 py-5">
              {activeCatalogAnnotated.length === 0 ? (
                <div className="py-12 text-center text-ui-sm text-foreground-subtlest">
                  {formatMsg(
                    locale,
                    marketTab === 'community' ? 'appPlugins.marketEmptyCommunity' : 'appPlugins.marketEmptyOfficial',
                  )}
                </div>
              ) : modalFilteredCatalog.length === 0 ? (
                <div className="py-12 text-center text-ui-sm text-foreground-subtlest">
                  {formatMsg(locale, 'appPlugins.marketEmptySearch')}
                </div>
              ) : (
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  {modalFilteredCatalog.map((item) => renderCatalogCard(item, true))}
                </div>
              )}
            </div>
          </div>
        </div>
      )}

      {/* Catalog Sources Manager Modal */}
      {sourcesModalOpen && (
        <div
          data-testid="app-plugins-sources-modal"
          className="fixed inset-0 z-[60] flex items-center justify-center bg-black/50 p-4"
          onClick={() => setSourcesModalOpen(false)}
        >
          <div
            className="flex max-h-[85vh] w-full max-w-2xl flex-col rounded-2xl border border-border bg-card shadow-xl"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-start justify-between gap-3 border-b border-border px-6 py-4">
              <div>
                <h3 className="text-ui-lg font-semibold text-foreground">
                  {formatMsg(locale, 'appPlugins.sourcesModalTitle')}
                </h3>
                <p className="mt-0.5 text-ui-xs text-foreground-subtle">
                  {formatMsg(locale, 'appPlugins.sourcesModalDesc')}
                </p>
              </div>
              <button
                type="button"
                aria-label={formatMsg(locale, 'appPlugins.marketClose')}
                onClick={() => setSourcesModalOpen(false)}
                className="rounded-lg p-1 text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground"
              >
                <X className="size-4" />
              </button>
            </div>

            <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-6 py-5">
              <div className="divide-y divide-border rounded-xl border border-border bg-surface/40">
                {catalogSources.map((src) => {
                  const busy = sourceBusyId === src.id;
                  return (
                    <div
                      key={src.id}
                      data-testid={`app-plugins-source-row-${src.id}`}
                      className="flex items-center justify-between gap-3 px-4 py-3"
                    >
                      <div className="min-w-0 flex-1 space-y-0.5">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="truncate text-ui-sm font-medium text-foreground">
                            {src.name || src.url}
                          </span>
                          {src.builtin && (
                            <span className="rounded-md border border-border bg-card px-1.5 py-0.5 text-ui-xs text-foreground-subtle">
                              {formatMsg(locale, 'appPlugins.sourcesBuiltinBadge')}
                            </span>
                          )}
                          {src.url.toLowerCase().startsWith('file://') && (
                            <span className="rounded-md border border-border bg-card px-1.5 py-0.5 text-ui-xs text-foreground-subtle">
                              {formatMsg(locale, 'appPlugins.sourcesLocalBadge')}
                            </span>
                          )}
                          {src.url.toLowerCase().startsWith('runner://') && (
                            <span className="rounded-md border border-border bg-card px-1.5 py-0.5 text-ui-xs text-foreground-subtle">
                              {formatMsg(locale, 'appPlugins.sourcesRunnerBadge')}
                            </span>
                          )}
                          {src.cached && (
                            <span className="rounded-md bg-success-surface px-1.5 py-0.5 text-ui-xs text-success-surface-fg">
                              {formatMsg(locale, 'appPlugins.sourcesItemCount', { count: src.item_count })}
                            </span>
                          )}
                        </div>
                        <div className="truncate font-mono text-ui-xs text-foreground-subtlest">{src.url}</div>
                        <div className="flex flex-wrap items-center gap-2 text-ui-xs text-foreground-subtlest">
                          {src.cached ? (
                            <>
                              {src.last_changed_at > 0 && (
                                <span>
                                  {formatMsg(locale, 'appPlugins.sourcesLastUpdated', {
                                    time: formatRelativeTimeShort(src.last_changed_at, locale),
                                  })}
                                </span>
                              )}
                              {src.last_checked_at > 0 && (
                                <span>
                                  ·{' '}
                                  {formatMsg(locale, 'appPlugins.sourcesLastChecked', {
                                    time: formatRelativeTimeShort(src.last_checked_at, locale),
                                  })}
                                </span>
                              )}
                            </>
                          ) : (
                            <span>{formatMsg(locale, 'appPlugins.sourcesNotCached')}</span>
                          )}
                        </div>
                        {src.error && (
                          <div className="flex items-center gap-1 text-ui-xs text-destructive">
                            <AlertCircle className="size-3 shrink-0" />
                            <span className="truncate">{src.error}</span>
                          </div>
                        )}
                      </div>

                      <div className="flex shrink-0 items-center gap-2">
                        <Toggle
                          testId={`app-plugins-source-toggle-${src.id}`}
                          checked={src.enabled}
                          disabled={busy}
                          onChange={() => void handleToggleCatalogSource(src)}
                          label={src.name || src.url}
                        />
                        {!src.builtin && (
                          <button
                            type="button"
                            data-testid={`app-plugins-source-delete-${src.id}`}
                            disabled={busy}
                            title={formatMsg(locale, 'appPlugins.sourcesRemove')}
                            onClick={() => void handleDeleteCatalogSource(src)}
                            className="flex size-8 items-center justify-center rounded-lg text-foreground-subtlest transition-colors hover:bg-destructive/10 hover:text-destructive disabled:opacity-50"
                          >
                            <Trash2 className="size-4" />
                          </button>
                        )}
                      </div>
                    </div>
                  );
                })}
              </div>

              <div className="space-y-3 rounded-xl border border-border p-4">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-ui-xs font-medium text-foreground-subtle">
                    {formatMsg(locale, 'appPlugins.sourcesAddHeading')}
                  </span>
                  <div className="inline-flex items-center gap-0.5 rounded-lg border border-border bg-surface p-0.5 text-ui-xs">
                    <button
                      type="button"
                      data-testid="app-plugins-source-mode-url"
                      onClick={() => setNewSourceMode('url')}
                      className={`rounded-md px-2.5 py-0.5 transition-colors ${
                        newSourceMode === 'url'
                          ? 'bg-card font-medium text-foreground shadow-2xs'
                          : 'text-foreground-subtle hover:text-foreground'
                      }`}
                    >
                      {formatMsg(locale, 'appPlugins.sourcesModeUrl')}
                    </button>
                    <button
                      type="button"
                      data-testid="app-plugins-source-mode-runner"
                      onClick={() => setNewSourceMode('runner')}
                      className={`rounded-md px-2.5 py-0.5 transition-colors ${
                        newSourceMode === 'runner'
                          ? 'bg-card font-medium text-foreground shadow-2xs'
                          : 'text-foreground-subtle hover:text-foreground'
                      }`}
                    >
                      {formatMsg(locale, 'appPlugins.sourcesModeRunner')}
                    </button>
                  </div>
                </div>

                {newSourceMode === 'url' ? (
                  <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
                    <input
                      data-testid="app-plugins-source-name-input"
                      value={newSourceName}
                      onChange={(e) => setNewSourceName(e.target.value)}
                      placeholder={formatMsg(locale, 'appPlugins.sourcesNamePlaceholder')}
                      className={settingsInputClass}
                    />
                    <input
                      data-testid="app-plugins-source-url-input"
                      value={newSourceUrl}
                      onChange={(e) => setNewSourceUrl(e.target.value)}
                      placeholder={formatMsg(locale, 'appPlugins.sourcesUrlPlaceholder')}
                      className={`${settingsMonoInputClass} sm:col-span-2`}
                    />
                  </div>
                ) : (
                  <div className="space-y-2.5">
                    {runners.length === 0 ? (
                      <div className="rounded-lg border border-border bg-surface/50 px-3 py-2 text-ui-xs text-foreground-subtlest">
                        {formatMsg(locale, 'appPlugins.scopeNoRunners')}
                      </div>
                    ) : (
                      <div
                        data-testid="app-plugins-source-runner-picker"
                        className="flex flex-wrap items-center gap-1.5 rounded-xl border border-border bg-surface/40 px-2.5 py-2"
                      >
                        <Server className="mr-0.5 size-3.5 shrink-0 text-foreground-subtlest" />
                        {runners.map((r) => {
                          const active = r.id === resolvedRunnerIdForSource;
                          return (
                            <button
                              key={r.id}
                              type="button"
                              data-testid={`app-plugins-source-runner-pill-${r.id}`}
                              onClick={() => setNewSourceRunnerId(r.id)}
                              className={`inline-flex h-6 items-center gap-1.5 rounded-full border px-2.5 text-ui-xs transition-colors ${
                                active
                                  ? 'border-primary/40 bg-selected font-medium text-foreground shadow-2xs'
                                  : 'border-transparent text-foreground-subtle hover:bg-hover hover:text-foreground'
                              }`}
                            >
                              <span
                                className={`size-1.5 rounded-full ${
                                  r.status === 'online' ? 'bg-success' : 'bg-foreground-subtlest'
                                }`}
                              />
                              <span>{r.name || r.id}</span>
                            </button>
                          );
                        })}
                      </div>
                    )}

                    <div className="flex items-center gap-2">
                      <input
                        data-testid="app-plugins-source-runner-path-input"
                        value={newSourceRunnerPath}
                        onChange={(e) => setNewSourceRunnerPath(e.target.value)}
                        placeholder={formatMsg(locale, 'appPlugins.sourcesRunnerPathPlaceholder')}
                        className={`${settingsMonoInputClass} min-w-0 flex-1`}
                      />
                      <button
                        type="button"
                        data-testid="app-plugins-source-browse-dir-btn"
                        disabled={runners.length === 0}
                        onClick={() => setSourceDirBrowserOpen(true)}
                        className="inline-flex h-9 shrink-0 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
                      >
                        <FolderOpen className="size-3.5 text-foreground-subtle" />
                        <span>{formatMsg(locale, 'dirBrowser.chooseFolder')}</span>
                      </button>
                    </div>

                    <input
                      data-testid="app-plugins-source-name-input"
                      value={newSourceName}
                      onChange={(e) => setNewSourceName(e.target.value)}
                      placeholder={formatMsg(locale, 'appPlugins.sourcesNamePlaceholder')}
                      className={settingsInputClass}
                    />
                  </div>
                )}

                {sourceError && (
                  <div className="flex items-center gap-1.5 text-ui-xs text-destructive">
                    <AlertCircle className="size-3.5 shrink-0" />
                    <span>{sourceError}</span>
                  </div>
                )}
                <div className="flex justify-end">
                  <button
                    type="button"
                    data-testid="app-plugins-source-add-btn"
                    disabled={
                      addingSource ||
                      (newSourceMode === 'url'
                        ? !newSourceUrl.trim()
                        : !resolvedRunnerIdForSource.trim() || !newSourceRunnerPath.trim())
                    }
                    onClick={() => void handleAddCatalogSource()}
                    className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-primary px-3.5 text-ui-sm font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50"
                  >
                    <Plus className="size-3.5" />
                    <span>
                      {formatMsg(locale, addingSource ? 'appPlugins.sourcesAdding' : 'appPlugins.sourcesAddBtn')}
                    </span>
                  </button>
                </div>
              </div>
            </div>

            <div className="flex items-center justify-between gap-2 border-t border-border px-6 py-4">
              <button
                type="button"
                data-testid="app-plugins-sources-check-btn"
                disabled={catalogLoading}
                onClick={() => void handleRefreshCatalog()}
                className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-ui-sm font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
              >
                <RefreshCw className={`size-3.5 ${catalogLoading ? 'animate-spin' : ''}`} />
                <span>{formatMsg(locale, 'appPlugins.sourcesCheckUpdates')}</span>
              </button>
              <button
                type="button"
                onClick={() => setSourcesModalOpen(false)}
                className="inline-flex h-8 items-center rounded-lg border border-border bg-card px-3 text-ui-sm font-medium text-foreground transition-colors hover:bg-hover"
              >
                {formatMsg(locale, 'appPlugins.marketClose')}
              </button>
            </div>
          </div>
        </div>
      )}

      <DirectoryBrowserModal
        open={sourceDirBrowserOpen}
        initialRunnerId={resolvedRunnerIdForSource || runners[0]?.id}
        initialPath={
          newSourceRunnerPath.trim() ||
          runners.find((r) => r.id === resolvedRunnerIdForSource)?.workspace_default ||
          ''
        }
        onSelect={(rid, pickedPath) => {
          if (rid) {
            setNewSourceRunnerId(rid);
          }
          setNewSourceRunnerPath(pickedPath);
          setSourceDirBrowserOpen(false);
        }}
        onClose={() => setSourceDirBrowserOpen(false)}
      />

      {/* Catalog Plugin Detail Modal */}
      {selectedCatalogItem && (
        <div
          data-testid="app-plugin-detail-modal"
          className="fixed inset-0 z-[60] flex items-center justify-center bg-black/50 p-4"
          onClick={() => setSelectedCatalogItem(null)}
        >
          <div
            className="w-full max-w-lg space-y-4 rounded-2xl border border-border bg-card p-6 shadow-xl"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-start justify-between gap-3">
              <div className="flex items-center gap-3">
                <div className="flex size-10 shrink-0 items-center justify-center rounded-xl border border-border bg-surface text-foreground-subtle">
                  <Puzzle className="size-5" />
                </div>
                <div>
                  <div className="flex flex-wrap items-center gap-2">
                    <h3 className="text-ui-lg font-semibold text-foreground">{selectedCatalogItem.name}</h3>
                    <span className="rounded-md border border-border bg-surface px-1.5 py-0.5 font-mono text-ui-xs text-foreground-subtle">
                      v{selectedCatalogItem.version}
                    </span>
                    <span className="rounded-md bg-success-surface px-2 py-0.5 text-ui-xs font-medium text-success-surface-fg">
                      {formatMsg(
                        locale,
                        selectedCatalogItem.official
                          ? 'appPlugins.marketOfficialBadge'
                          : 'appPlugins.marketCommunityBadge',
                      )}
                    </span>
                  </div>
                  <div className="mt-0.5 text-ui-xs text-foreground-subtlest">
                    {formatMsg(locale, 'appPlugins.marketAuthor', {
                      author: selectedCatalogItem.author || 'Nex Official',
                    })}{' '}
                    · {formatMsg(locale, 'appPlugins.badgeRuntime', { runtime: selectedCatalogItem.runtime })}
                  </div>
                </div>
              </div>
              <button
                type="button"
                aria-label={formatMsg(locale, 'appPlugins.marketClose')}
                onClick={() => setSelectedCatalogItem(null)}
                className="rounded-lg p-1 text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground"
              >
                <X className="size-4" />
              </button>
            </div>

            {selectedCatalogItem.description && (
              <p className="text-ui-sm leading-relaxed text-foreground-subtle">{selectedCatalogItem.description}</p>
            )}

            <div className="space-y-2 rounded-xl border border-border bg-surface/60 p-4 text-ui-xs">
              {(selectedCatalogItem.provides || []).length > 0 && (
                <div className="flex flex-wrap items-center gap-1.5">
                  {(selectedCatalogItem.provides || []).map((cap) => (
                    <span
                      key={cap}
                      className="rounded-md border border-border bg-card px-1.5 py-0.5 font-mono text-ui-xs text-foreground-subtle"
                    >
                      {cap}
                    </span>
                  ))}
                </div>
              )}
              {(selectedCatalogItem.targets || []).length > 0 && (
                <div className="text-ui-xs text-foreground-subtle">
                  {formatMsg(locale, 'appPlugins.marketTargets', {
                    targets: (selectedCatalogItem.targets || []).join(', '),
                  })}
                </div>
              )}
              {(selectedCatalogItem.permissions || []).length > 0 && (
                <div className="text-ui-xs text-foreground-subtlest">
                  {formatMsg(locale, 'appPlugins.permissionsLabel', {
                    perms: (selectedCatalogItem.permissions || []).join(', '),
                  })}
                </div>
              )}
              {selectedCatalogItem.provider?.driver && (
                <div className="text-ui-xs text-foreground-subtle">
                  {formatMsg(locale, 'appPlugins.providerDriver', { driver: selectedCatalogItem.provider.driver })}
                </div>
              )}
              {(selectedCatalogItem.provider?.models || []).length > 0 && (
                <div className="text-ui-xs text-foreground-subtlest">
                  {formatMsg(locale, 'appPlugins.marketModels', {
                    models: (selectedCatalogItem.provider?.models || [])
                      .map((m) => m.display_name || m.id)
                      .join(', '),
                  })}
                </div>
              )}
              {(selectedCatalogItem.workflows || []).length > 0 && (
                <div className="font-mono text-ui-xs text-foreground-subtle">
                  {formatMsg(locale, 'appPlugins.bundledWorkflows', {
                    list: (selectedCatalogItem.workflows || []).map((w) => `/${w.name}`).join(', '),
                  })}
                </div>
              )}
              {(selectedCatalogItem.source_name || selectedCatalogItem.source_url) && (
                <div className="text-ui-xs text-foreground-subtlest">
                  {formatMsg(locale, 'appPlugins.marketSourceLabel', {
                    source: selectedCatalogItem.source_name || selectedCatalogItem.source_url || '',
                  })}
                </div>
              )}
              {(selectedCatalogItem.skills || []).length > 0 && (
                <div className="text-ui-xs text-foreground-subtlest">
                  {formatMsg(locale, 'appPlugins.bundledSkills', {
                    count: (selectedCatalogItem.skills || []).length,
                  })}
                </div>
              )}
            </div>

            <div className="flex items-center justify-end gap-2">
              <button
                type="button"
                onClick={() => setSelectedCatalogItem(null)}
                className="inline-flex h-8 items-center rounded-lg border border-border bg-card px-3 text-ui-sm font-medium text-foreground transition-colors hover:bg-hover"
              >
                {formatMsg(locale, 'appPlugins.marketClose')}
              </button>
              <button
                type="button"
                data-testid="app-plugin-detail-install"
                disabled={
                  installingCatalogId === selectedCatalogItem.id ||
                  (selectedCatalogItem.installed &&
                    !selectedCatalogItem.update_available &&
                    !selectedCatalogItem.download_url?.toLowerCase().startsWith('file://') &&
                    !selectedCatalogItem.download_url?.toLowerCase().startsWith('runner://')) ||
                  !selectedCatalogItem.download_url
                }
                onClick={() => void handleInstallCatalogItem(selectedCatalogItem)}
                className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-primary px-4 text-ui-sm font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50"
              >
                <Download className="size-3.5" />
                <span>
                  {formatMsg(
                    locale,
                    installingCatalogId === selectedCatalogItem.id
                      ? 'appPlugins.marketInstalling'
                      : selectedCatalogItem.installed &&
                          !selectedCatalogItem.update_available &&
                          !selectedCatalogItem.download_url?.toLowerCase().startsWith('file://') &&
                          !selectedCatalogItem.download_url?.toLowerCase().startsWith('runner://')
                        ? 'appPlugins.marketInstalled'
                        : selectedCatalogItem.update_available
                          ? 'appPlugins.marketUpdate'
                          : selectedCatalogItem.installed &&
                              (selectedCatalogItem.download_url?.toLowerCase().startsWith('file://') ||
                                selectedCatalogItem.download_url?.toLowerCase().startsWith('runner://'))
                            ? 'appPlugins.marketReinstall'
                            : 'appPlugins.marketInstall',
                  )}
                </span>
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
