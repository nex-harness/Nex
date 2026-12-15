import {
  AlertCircle,
  Check,
  Download,
  FolderInput,
  KeyRound,
  Play,
  Puzzle,
  RefreshCw,
  Search,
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
} from '../core/types';
import { formatMsg, formatRelativeTimeShort } from '../i18n/messages';
import {
  SectionHeading,
  SettingsGroupCard,
  Toggle,
  settingsInputClass,
  settingsSelectClass,
} from './SettingsPage';

type PluginCategory = 'all' | 'providers' | 'workflows' | 'builtin' | 'tools' | 'apps';
type MarketTab = 'official' | 'community';

function getPluginProvides(p: AppPluginRecord): string[] {
  return p.provides && p.provides.length > 0 ? p.provides : p.manifest?.provides || [];
}

function getPluginTargets(p: AppPluginRecord): string[] {
  return p.targets && p.targets.length > 0 ? p.targets : p.manifest?.targets || [];
}

function matchesPluginCategory(p: AppPluginRecord, cat: PluginCategory): boolean {
  if (cat === 'all') return true;
  const provides = getPluginProvides(p).map((s) => s.toLowerCase());
  if (cat === 'providers') return provides.includes('ai.provider');
  if (cat === 'workflows') return provides.includes('workflow') || (p.manifest?.workflows?.length || 0) > 0;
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

export function SettingsAppPlugins({ onFlash }: { onFlash: (msg: string) => void }) {
  const locale = useNexStore((s) => s.locale);
  const appPlugins = useNexStore((s) => s.appPlugins);
  const runners = useNexStore((s) => s.runners);
  const refreshAppPlugins = useNexStore((s) => s.refreshAppPlugins);
  const openPluginView = useNexStore((s) => s.openPluginView);
  const openPluginRightTab = useNexStore((s) => s.openPluginRightTab);

  // Marketplace catalog state
  const [marketTab, setMarketTab] = useState<MarketTab>('official');
  const [marketCategory, setMarketCategory] = useState<PluginCategory>('all');
  const [marketSearch, setMarketSearch] = useState('');
  const [catalog, setCatalog] = useState<PluginCatalogResponse | null>(null);
  const [catalogLoading, setCatalogLoading] = useState(false);
  const [installingCatalogId, setInstallingCatalogId] = useState<string | null>(null);
  const [selectedCatalogItem, setSelectedCatalogItem] = useState<PluginCatalogItem | null>(null);

  // Installed plugins state
  const [categoryFilter, setCategoryFilter] = useState<PluginCategory>('all');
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

  const fetchCatalog = useCallback(async () => {
    setCatalogLoading(true);
    try {
      const res = await apiFetch<PluginCatalogResponse>('/api/v1/app-plugins/catalog');
      if (res && typeof res === 'object' && Array.isArray(res.official)) {
        setCatalog(res);
      }
    } catch {
      // Non-fatal: keep existing catalog or empty fallback
    } finally {
      setCatalogLoading(false);
    }
  }, []);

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
    { id: 'builtin', labelKey: 'appPlugins.filterBuiltin' },
    { id: 'tools', labelKey: 'appPlugins.filterTools' },
    { id: 'apps', labelKey: 'appPlugins.filterApps' },
  ] as const;

  const marketCategoryTabs = [
    { id: 'all', labelKey: 'appPlugins.filterAll' },
    { id: 'providers', labelKey: 'appPlugins.filterProviders' },
    { id: 'workflows', labelKey: 'appPlugins.filterWorkflows' },
    { id: 'tools', labelKey: 'appPlugins.filterTools' },
    { id: 'apps', labelKey: 'appPlugins.filterApps' },
  ] as const;

  const officialItems = catalog?.official || [];
  const communityItems = catalog?.community || [];
  const activeCatalogRaw = marketTab === 'official' ? officialItems : communityItems;
  const installedIds = new Set(appPlugins.map((p) => p.id));
  const installedVersions = new Map(appPlugins.map((p) => [p.id, p.version]));

  const normalizedQuery = marketSearch.trim().toLowerCase();
  const activeCatalog = activeCatalogRaw
    .map((item) => {
      const localVer = installedVersions.get(item.id);
      const isInstalled = Boolean(item.installed || installedIds.has(item.id));
      const hasUpdate = Boolean(item.update_available || (isInstalled && localVer && item.version && localVer !== item.version));
      return {
        ...item,
        installed: isInstalled,
        installed_version: item.installed_version || localVer,
        update_available: hasUpdate,
      };
    })
    .filter((item) => {
      if (!matchesCatalogCategory(item, marketCategory)) return false;
      if (!normalizedQuery) return true;
      const hay = [
        item.name,
        item.id,
        item.description,
        ...(item.provides || []),
        ...(item.workflows || []).map((w) => w.name),
      ]
        .join(' ')
        .toLowerCase();
      return hay.includes(normalizedQuery);
    });

  const filteredPlugins = appPlugins.filter((p) => matchesPluginCategory(p, categoryFilter));

  return (
    <div data-testid="settings-app-plugins" className="space-y-6">
      <SectionHeading
        title={formatMsg(locale, 'appPlugins.marketTitle')}
        description={formatMsg(locale, 'appPlugins.marketDesc', {
          source: catalog?.source_url || 'https://api.nex.xnure.com/v1/plugins',
        })}
      />

      {/* Marketplace */}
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
            <button
              type="button"
              data-testid="app-plugins-catalog-refresh"
              disabled={catalogLoading}
              onClick={() => void fetchCatalog()}
              className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-ui-sm font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
            >
              <RefreshCw className={`size-3.5 ${catalogLoading ? 'animate-spin' : ''}`} />
              <span>{formatMsg(locale, catalogLoading ? 'appPlugins.marketRefreshing' : 'appPlugins.marketRefresh')}</span>
            </button>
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

        {catalog?.error && (
          <div className="flex items-center gap-2 rounded-xl border border-border bg-card px-4 py-2.5 text-ui-sm text-foreground-subtle">
            <AlertCircle className="size-4 shrink-0 text-destructive" />
            <span>{formatMsg(locale, 'appPlugins.marketError', { error: catalog.error })}</span>
          </div>
        )}

        {activeCatalogRaw.length === 0 ? (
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
        ) : activeCatalog.length === 0 ? (
          <SettingsGroupCard>
            <div className="px-5 py-10 text-center text-ui-sm text-foreground-subtlest">
              {formatMsg(locale, 'appPlugins.marketEmptySearch')}
            </div>
          </SettingsGroupCard>
        ) : (
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            {activeCatalog.map((item) => {
              const busy = installingCatalogId === item.id;
              return (
                <div
                  key={item.id}
                  data-testid={`app-plugins-catalog-card-${item.id}`}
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
                          <div className="flex items-center gap-1 text-ui-xs text-success-surface-fg">
                            <ShieldCheck className="size-3 shrink-0" />
                            <span className="truncate">
                              {formatMsg(
                                locale,
                                item.official ? 'appPlugins.marketOfficialBadge' : 'appPlugins.marketCommunityBadge',
                              )}
                            </span>
                          </div>
                        </div>
                      </div>

                      <button
                        type="button"
                        data-testid={`app-plugins-catalog-install-${item.id}`}
                        disabled={busy || (item.installed && !item.update_available) || !item.download_url}
                        onClick={(e) => {
                          e.stopPropagation();
                          void handleInstallCatalogItem(item);
                        }}
                        className={`inline-flex h-7 shrink-0 items-center gap-1 rounded-lg border px-2.5 text-ui-xs font-medium transition-colors ${
                          item.installed && !item.update_available
                            ? 'border-border bg-surface text-foreground-subtle'
                            : 'border-border bg-card text-foreground hover:bg-hover'
                        } disabled:opacity-60`}
                      >
                        {item.installed && !item.update_available ? (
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
                                    : 'appPlugins.marketInstall',
                              )}
                            </span>
                          </>
                        )}
                      </button>
                    </div>

                    {item.description && (
                      <p className="line-clamp-2 text-ui-sm leading-relaxed text-foreground-subtle">
                        {item.description}
                      </p>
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
                      data-testid={`app-plugins-catalog-detail-${item.id}`}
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
            })}
          </div>
        )}
      </div>

      {/* Installed & Built-in Plugins */}
      <div className="space-y-3">
        <SectionHeading title={formatMsg(locale, 'appPlugins.installedHeading')} />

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

        {appPlugins.length === 0 ? (
          <SettingsGroupCard>
            <div className="px-5 py-10 text-center text-ui-sm text-foreground-subtlest">
              {formatMsg(locale, 'appPlugins.empty')}
            </div>
          </SettingsGroupCard>
        ) : filteredPlugins.length === 0 ? (
          <SettingsGroupCard>
            <div className="px-5 py-10 text-center text-ui-sm text-foreground-subtlest">
              {formatMsg(locale, 'appPlugins.filterEmpty')}
            </div>
          </SettingsGroupCard>
        ) : (
          filteredPlugins.map((p) => {
            const schema = p.manifest?.settings_schema || [];
            const actions = p.manifest?.actions || [];
            const cfg = draftConfig[p.id] || p.config || {};
            const secs = draftSecrets[p.id] || {};
            const scopeVal = draftScope[p.id] ?? (p.scope === 'runners' ? 'runners' : 'global');
            const allowedRunnerIds = draftAllowedRunners[p.id] ?? p.allowed_runner_ids ?? [];
            const fb = feedbackById[p.id];
            const hasUi = Boolean(p.manifest?.ui?.entry);
            const hasRail = Boolean(p.manifest?.ui?.slots?.includes('rail'));
            const provides = getPluginProvides(p);
            const targets = getPluginTargets(p);
            const hasRunnerTarget = targets.includes('runner') || p.scope === 'runners' || runners.length > 0;
            const isBuiltin = Boolean(p.builtin || p.runtime === 'builtin');
            const isProviderPlugin = provides.some((c) => c.toLowerCase() === 'ai.provider');
            const providerDriver = p.manifest?.provider?.driver;
            const isOAuthProvider = isProviderPlugin && p.manifest?.provider?.auth_mode === 'oauth';
            const bundledWorkflows = p.manifest?.workflows || [];
            const bundledSkills = p.manifest?.skills || [];

            return (
              <SettingsGroupCard key={p.id}>
                <div data-testid={`app-plugin-card-${p.id}`} className="divide-y divide-border">
                  <div className="flex flex-wrap items-center justify-between gap-3 px-5 py-4">
                    <div className="min-w-0 flex-1 space-y-1.5">
                      <div className="flex flex-wrap items-center gap-2">
                        <Puzzle className="size-4 shrink-0 text-foreground-subtle" />
                        <span className="text-ui-base font-medium text-foreground">{p.name}</span>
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
                        <span
                          data-testid={`app-plugin-runtime-badge-${p.id}`}
                          className="rounded-md border border-border bg-surface px-1.5 py-0.5 font-mono text-ui-xs text-foreground-subtle"
                        >
                          {formatMsg(locale, 'appPlugins.badgeRuntime', { runtime: p.runtime || 'js' })}
                        </span>
                        <span className="rounded-md border border-border bg-surface px-1.5 py-0.5 text-ui-xs text-foreground-subtle">
                          {formatMsg(locale, hasUi ? 'appPlugins.badgeUi' : 'appPlugins.badgeHeadless')}
                        </span>
                        {!isBuiltin && (
                          <span className="rounded-md border border-border bg-surface px-1.5 py-0.5 text-ui-xs text-foreground-subtlest">
                            {formatMsg(locale, p.source_kind === 'archive' ? 'appPlugins.badgeArchive' : 'appPlugins.badgeDevDir')}
                          </span>
                        )}
                        {provides.map((cap) => (
                          <span
                            key={cap}
                            className="rounded-md border border-border bg-surface px-1.5 py-0.5 font-mono text-ui-xs text-foreground-subtle"
                          >
                            {cap}
                          </span>
                        ))}
                        {isProviderPlugin && providerDriver && (
                          <span
                            data-testid={`app-plugin-provider-driver-${p.id}`}
                            className="rounded-md border border-border bg-surface px-1.5 py-0.5 font-mono text-ui-xs text-foreground-subtle"
                          >
                            {formatMsg(locale, 'appPlugins.providerDriver', { driver: providerDriver })}
                          </span>
                        )}
                      </div>
                      {p.description && (
                        <p className="text-ui-sm leading-relaxed text-foreground-subtle">{p.description}</p>
                      )}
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
                      {(p.manifest?.permissions || []).length > 0 && (
                        <div className="flex flex-wrap items-center gap-1.5 text-ui-xs text-foreground-subtlest">
                          <span>
                            {formatMsg(locale, 'appPlugins.permissionsLabel', {
                              perms: (p.manifest?.permissions || []).join(', '),
                            })}
                          </span>
                        </div>
                      )}
                      {isBuiltin && (
                        <div className="text-ui-xs text-foreground-subtlest">
                          {formatMsg(locale, 'appPlugins.builtinProtected')}
                        </div>
                      )}
                    </div>

                    <div className="flex shrink-0 items-center gap-2">
                      {hasUi && p.enabled && (
                        <button
                          type="button"
                          data-testid={`app-plugin-open-${p.id}`}
                          onClick={() => (hasRail ? openPluginView(p.id) : openPluginRightTab(p.id))}
                          className="inline-flex h-8 items-center rounded-lg border border-border bg-card px-3 text-ui-sm font-medium text-foreground transition-colors hover:bg-hover"
                        >
                          {formatMsg(locale, 'appPlugins.openUi')}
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

                  {(schema.length > 0 || actions.length > 0 || hasRunnerTarget || isProviderPlugin) && (
                    <div className="space-y-4 px-5 py-4 text-ui-sm">
                      {schema.length > 0 && (
                        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                          {schema.map((field) => {
                            const testId = `app-plugin-field-${p.id}-${field.key}`;
                            if (field.type === 'boolean') {
                              const boolVal = Boolean(cfg[field.key] ?? field.default);
                              return (
                                <div key={field.key} className="flex items-center justify-between gap-4 rounded-xl border border-border px-4 py-3 sm:col-span-2">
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
                                  <label className="mb-1.5 block text-ui-xs font-medium text-foreground-subtle">
                                    {field.label}
                                  </label>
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
                                <label className="mb-1.5 block text-ui-xs font-medium text-foreground-subtle">
                                  {field.label}
                                </label>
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
                                    secretSet
                                      ? formatMsg(locale, 'appPlugins.secretSetPlaceholder')
                                      : field.placeholder || ''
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

                      <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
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
                            <div className="text-destructive">
                              {formatMsg(locale, 'appPlugins.lastError', { error: p.last_error })}
                            </div>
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
                  )}
                </div>
              </SettingsGroupCard>
            );
          })
        )}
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

      {/* Catalog Plugin Detail Modal */}
      {selectedCatalogItem && (
        <div
          data-testid="app-plugin-detail-modal"
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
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
                  (selectedCatalogItem.installed && !selectedCatalogItem.update_available) ||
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
                      : selectedCatalogItem.installed && !selectedCatalogItem.update_available
                        ? 'appPlugins.marketInstalled'
                        : selectedCatalogItem.update_available
                          ? 'appPlugins.marketUpdate'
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
