import {
  AlertCircle,
  Check,
  FileInput,
  Folder,
  LoaderCircle,
  MessageSquare,
  RefreshCw,
  Search,
  Upload,
  X,
} from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { apiFetch } from '../core/protocol';
import { useNexStore } from '../core/store';
import type { ExternalDiscoveredSession, ExternalSessionSource, SessionRecord } from '../core/types';
import { formatMsg, formatRelativeTimeShort } from '../i18n/messages';
import { groupWorkspacesByRunner, runnerDisplayName } from './runnerWorkspaces';
import { settingsInputClass, settingsSelectClass } from './SettingsPage';

function workspaceLeaf(p: string): string {
  const parts = p.split(/[\\/]/).filter(Boolean);
  return parts[parts.length - 1] || p;
}

function sourceBadgeClass(source: ExternalSessionSource): string {
  switch (source) {
    case 'claude':
      return 'border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300';
    case 'codex':
      return 'border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300';
    case 'pi':
      return 'border-violet-500/30 bg-violet-500/10 text-violet-700 dark:text-violet-300';
    case 'zcode':
      return 'border-sky-500/30 bg-sky-500/10 text-sky-700 dark:text-sky-300';
  }
}

export function SessionImportModal({
  open,
  defaultRunnerId,
  onClose,
  onImported,
}: {
  open: boolean;
  defaultRunnerId?: string;
  onClose: () => void;
  onImported: (sessionId?: string) => void;
}) {
  const { locale, runners, sessions, recentWorkspaces, selectedRunnerId, selectedWorkspacePath } = useNexStore();

  const workspaceGroups = useMemo(
    () => groupWorkspacesByRunner({ runners, recentWorkspaces, sessions, selectedRunnerId, selectedWorkspacePath }),
    [recentWorkspaces, runners, selectedRunnerId, selectedWorkspacePath, sessions],
  );
  const runnerLabel = (rid: string) =>
    rid ? runnerDisplayName(rid, runners.find((r) => r.id === rid)) : formatMsg(locale, 'workspaces.unknownRunner');

  const [tab, setTab] = useState<'agent' | 'file'>('agent');
  const [targetRunner, setTargetRunner] = useState<string>(
    defaultRunnerId || selectedRunnerId || runners.find((r) => r.status === 'online')?.id || runners[0]?.id || '',
  );
  const [workspaceOverride, setWorkspaceOverride] = useState<string>('');
  const [sourceFilter, setSourceFilter] = useState<'all' | ExternalSessionSource>('all');
  const [searchQuery, setSearchQuery] = useState('');
  const [discovered, setDiscovered] = useState<ExternalDiscoveredSession[]>([]);
  const [loading, setLoading] = useState(false);
  const [selectedPaths, setSelectedPaths] = useState<Set<string>>(() => new Set());
  const [importing, setImporting] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  // File import tab state
  const [fileFormat, setFileFormat] = useState<'auto' | 'nex' | 'claude' | 'codex' | 'pi' | 'zcode'>('auto');
  const [pickedFile, setPickedFile] = useState<File | null>(null);
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    if (!open) return;
    setErrorMsg(null);
    setSelectedPaths(new Set());
    setPickedFile(null);
    if (defaultRunnerId) {
      setTargetRunner(defaultRunnerId);
    }
  }, [defaultRunnerId, open]);

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !importing) {
        onClose();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [importing, onClose, open]);

  const loadExternalSessions = useCallback(async () => {
    setLoading(true);
    setErrorMsg(null);
    try {
      const params = new URLSearchParams();
      if (targetRunner) params.set('runner_id', targetRunner);
      const res = await apiFetch<{ sessions?: ExternalDiscoveredSession[] }>(
        `/api/v1/sessions/external/discover${params.toString() ? `?${params.toString()}` : ''}`,
      );
      if (mountedRef.current) {
        setDiscovered(Array.isArray(res?.sessions) ? res.sessions : []);
      }
    } catch (err) {
      if (mountedRef.current) {
        setDiscovered([]);
        setErrorMsg(
          formatMsg(locale, 'sessionImport.errorGeneric', {
            error: err instanceof Error ? err.message : String(err),
          }),
        );
      }
    } finally {
      if (mountedRef.current) setLoading(false);
    }
  }, [locale, targetRunner]);

  useEffect(() => {
    if (open && tab === 'agent') {
      void loadExternalSessions();
    }
  }, [loadExternalSessions, open, tab]);

  const counts = useMemo(
    () => ({
      all: discovered.length,
      claude: discovered.filter((s) => s.source === 'claude').length,
      codex: discovered.filter((s) => s.source === 'codex').length,
      pi: discovered.filter((s) => s.source === 'pi').length,
      zcode: discovered.filter((s) => s.source === 'zcode').length,
    }),
    [discovered],
  );

  const filteredSessions = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return discovered.filter((s) => {
      if (sourceFilter !== 'all' && s.source !== sourceFilter) return false;
      if (!q) return true;
      return (
        s.title.toLowerCase().includes(q) ||
        (s.workspace_path || '').toLowerCase().includes(q) ||
        (s.model || '').toLowerCase().includes(q) ||
        s.source.toLowerCase().includes(q)
      );
    });
  }, [discovered, searchQuery, sourceFilter]);

  const toggleSelect = (filePath: string) => {
    setSelectedPaths((prev) => {
      const next = new Set(prev);
      if (next.has(filePath)) next.delete(filePath);
      else next.add(filePath);
      return next;
    });
  };

  const selectAllFiltered = () => {
    setSelectedPaths(new Set(filteredSessions.map((s) => s.file_path)));
  };

  const importExternalItems = async (items: ExternalDiscoveredSession[]) => {
    if (items.length === 0) return;
    setImporting(true);
    setErrorMsg(null);
    try {
      const res = await apiFetch<{
        ok?: boolean;
        imported_count?: number;
        failed_count?: number;
        sessions?: SessionRecord[];
      }>('/api/v1/sessions/import-external', {
        method: 'POST',
        body: JSON.stringify({
          runner_id: targetRunner || undefined,
          target_runner_id: targetRunner || undefined,
          workspace_path: workspaceOverride || undefined,
          items: items.map((it) => ({ source: it.source, file_path: it.file_path })),
        }),
      });
      const firstId = res?.sessions?.[0]?.id;
      onImported(firstId);
      onClose();
    } catch (err) {
      if (mountedRef.current) {
        setErrorMsg(
          formatMsg(locale, 'sessionImport.errorGeneric', {
            error: err instanceof Error ? err.message : String(err),
          }),
        );
      }
    } finally {
      if (mountedRef.current) setImporting(false);
    }
  };

  const handleImportFile = async () => {
    if (!pickedFile) return;
    setImporting(true);
    setErrorMsg(null);
    try {
      const text = await pickedFile.text();
      let payload: Record<string, unknown>;
      // Preserve native .nex.json bundle payload when format is nex/auto and JSON matches Nex export shape.
      let parsedNex: Record<string, unknown> | null = null;
      if (fileFormat === 'auto' || fileFormat === 'nex') {
        try {
          const obj = JSON.parse(text) as Record<string, unknown>;
          if (obj && typeof obj === 'object' && ('events' in obj || String(obj.format || '').startsWith('nex.'))) {
            parsedNex = obj;
          }
        } catch {
          // JSONL files won't parse as a single JSON object; handled via raw_content below.
        }
      }
      if (parsedNex) {
        payload = {
          ...parsedNex,
          target_runner_id: targetRunner || undefined,
          workspace_path: workspaceOverride || undefined,
        };
      } else {
        payload = {
          format: fileFormat,
          raw_content: text,
          filename: pickedFile.name,
          target_runner_id: targetRunner || undefined,
          workspace_path: workspaceOverride || undefined,
        };
      }

      const res = await apiFetch<{ ok?: boolean; session?: SessionRecord }>('/api/v1/sessions/import', {
        method: 'POST',
        body: JSON.stringify(payload),
      });
      onImported(res?.session?.id);
      onClose();
    } catch (err) {
      if (mountedRef.current) {
        setErrorMsg(
          formatMsg(locale, 'sessionImport.errorGeneric', {
            error: err instanceof Error ? err.message : String(err),
          }),
        );
      }
    } finally {
      if (mountedRef.current) setImporting(false);
    }
  };

  if (!open) return null;

  const selectedItems = discovered.filter((s) => selectedPaths.has(s.file_path));

  return (
    <div
      data-testid="session-import-modal"
      className="nex-dialog-overlay fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4 backdrop-blur-[2px]"
      onClick={() => {
        if (!importing) onClose();
      }}
    >
      <div
        className="flex max-h-[86vh] w-full max-w-2xl flex-col overflow-hidden rounded-2xl border border-border bg-card shadow-2xl"
        onClick={(e) => e.stopPropagation()}
      >
        {/* Header */}
        <div className="flex items-start justify-between gap-3 border-b border-border px-5 py-3.5">
          <div className="min-w-0">
            <div className="flex items-center gap-2 text-ui-base font-semibold text-foreground">
              <FileInput className="size-4 text-foreground-subtle" />
              <span>{formatMsg(locale, 'sessionImport.title')}</span>
            </div>
            <p className="mt-0.5 text-ui-xs text-foreground-subtle">
              {formatMsg(locale, 'sessionImport.subtitle')}
            </p>
          </div>
          <button
            type="button"
            disabled={importing}
            onClick={onClose}
            className="flex size-7 shrink-0 items-center justify-center rounded-lg text-foreground-subtlest hover:bg-hover hover:text-foreground disabled:opacity-50"
          >
            <X className="size-4" />
          </button>
        </div>

        {/* Mode Tabs */}
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border/70 px-5 py-2.5">
          <div className="inline-flex rounded-lg border border-border bg-surface p-0.5 text-ui-xs">
            <button
              type="button"
              data-testid="session-import-tab-agent"
              onClick={() => setTab('agent')}
              className={`rounded-md px-3 py-1 font-medium transition-colors ${
                tab === 'agent'
                  ? 'bg-popover text-foreground shadow-xs'
                  : 'text-foreground-subtle hover:text-foreground'
              }`}
            >
              {formatMsg(locale, 'sessionImport.tabAgent')}
            </button>
            <button
              type="button"
              data-testid="session-import-tab-file"
              onClick={() => setTab('file')}
              className={`rounded-md px-3 py-1 font-medium transition-colors ${
                tab === 'file'
                  ? 'bg-popover text-foreground shadow-xs'
                  : 'text-foreground-subtle hover:text-foreground'
              }`}
            >
              {formatMsg(locale, 'sessionImport.tabFile')}
            </button>
          </div>

          {tab === 'agent' ? (
            <button
              type="button"
              onClick={() => void loadExternalSessions()}
              disabled={loading || importing}
              className="inline-flex h-7 items-center gap-1.5 rounded-lg border border-border bg-surface px-2.5 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
            >
              {loading ? (
                <LoaderCircle className="size-3 animate-spin" />
              ) : (
                <RefreshCw className="size-3" />
              )}
              <span>{formatMsg(locale, 'sessionImport.refresh')}</span>
            </button>
          ) : null}
        </div>

        {/* Body */}
        <div className="flex min-h-0 flex-1 flex-col overflow-hidden">
          {errorMsg ? (
            <div className="mx-5 mt-3 flex items-center gap-2 rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2 text-ui-xs text-destructive">
              <AlertCircle className="size-3.5 shrink-0" />
              <span className="min-w-0 break-words">{errorMsg}</span>
            </div>
          ) : null}

          {/* Shared Runner & Workspace Override Row */}
          <div className="grid grid-cols-1 gap-2.5 border-b border-border/60 px-5 py-3 sm:grid-cols-2">
            {runners.length > 1 ? (
              <label className="block space-y-1">
                <span className="text-ui-xs text-foreground-subtle">
                  {formatMsg(locale, 'sessionImport.runnerLabel')}
                </span>
                <select
                  value={targetRunner}
                  onChange={(e) => setTargetRunner(e.target.value)}
                  className={settingsSelectClass}
                >
                  {runners.map((r) => (
                    <option key={r.id} value={r.id}>
                      {r.name} {r.status === 'online' ? '●' : '○'}
                    </option>
                  ))}
                </select>
              </label>
            ) : null}

            <label className={`block space-y-1 ${runners.length > 1 ? '' : 'sm:col-span-2'}`}>
              <span className="text-ui-xs text-foreground-subtle">
                {formatMsg(locale, 'sessionImport.workspaceOverride')}
              </span>
              <select
                value={workspaceOverride}
                onChange={(e) => setWorkspaceOverride(e.target.value)}
                className={settingsSelectClass}
              >
                <option value="">{formatMsg(locale, 'sessionImport.keepOriginalWorkspace')}</option>
                {workspaceGroups.map((g) => (
                  <optgroup key={g.runnerId || '__unknown__'} label={runnerLabel(g.runnerId)}>
                    {g.paths.map((ws) => (
                      <option key={`${g.runnerId}:${ws}`} value={ws}>
                        {workspaceLeaf(ws)} — {ws}
                      </option>
                    ))}
                  </optgroup>
                ))}
              </select>
            </label>
          </div>

          {tab === 'agent' ? (
            <>
              {/* Filter Pills + Search */}
              <div className="space-y-2.5 border-b border-border/60 px-5 py-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex flex-wrap items-center gap-1.5">
                    {(
                      [
                        { id: 'all', labelKey: 'sessionImport.sourceAll', count: counts.all },
                        { id: 'claude', labelKey: 'sessionImport.sourceClaude', count: counts.claude },
                        { id: 'codex', labelKey: 'sessionImport.sourceCodex', count: counts.codex },
                        { id: 'pi', labelKey: 'sessionImport.sourcePi', count: counts.pi },
                        { id: 'zcode', labelKey: 'sessionImport.sourceZCode', count: counts.zcode },
                      ] as const
                    ).map((pill) => (
                      <button
                        key={pill.id}
                        type="button"
                        data-testid={`session-import-filter-${pill.id}`}
                        onClick={() => setSourceFilter(pill.id)}
                        className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-ui-xs font-medium transition-colors ${
                          sourceFilter === pill.id
                            ? 'border-foreground/25 bg-selected text-foreground'
                            : 'border-border bg-surface text-foreground-subtle hover:text-foreground'
                        }`}
                      >
                        <span>{formatMsg(locale, pill.labelKey)}</span>
                        <span className="text-[11px] tabular-nums text-foreground-subtlest">{pill.count}</span>
                      </button>
                    ))}
                  </div>

                  {filteredSessions.length > 0 ? (
                    <div className="flex items-center gap-2 text-ui-xs">
                      <button
                        type="button"
                        onClick={selectAllFiltered}
                        className="text-foreground-subtle hover:text-foreground"
                      >
                        {formatMsg(locale, 'sessionImport.selectAll', { count: filteredSessions.length })}
                      </button>
                      {selectedPaths.size > 0 ? (
                        <button
                          type="button"
                          onClick={() => setSelectedPaths(new Set())}
                          className="text-foreground-subtlest hover:text-foreground"
                        >
                          {formatMsg(locale, 'sessionImport.clearSelection')}
                        </button>
                      ) : null}
                    </div>
                  ) : null}
                </div>

                <div className="relative">
                  <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-foreground-subtlest" />
                  <input
                    value={searchQuery}
                    onChange={(e) => setSearchQuery(e.target.value)}
                    placeholder={formatMsg(locale, 'sessionImport.searchPlaceholder')}
                    className={`${settingsInputClass} pl-8`}
                  />
                </div>
              </div>

              {/* Discovered Sessions List */}
              <div className="min-h-0 flex-1 overflow-y-auto px-5 py-3">
                {loading ? (
                  <div className="flex flex-col items-center justify-center gap-2 py-12 text-ui-sm text-foreground-subtle">
                    <LoaderCircle className="size-5 animate-spin text-foreground-subtlest" />
                    <span>{formatMsg(locale, 'sessionImport.scanning')}</span>
                  </div>
                ) : filteredSessions.length === 0 ? (
                  <div className="flex flex-col items-center justify-center gap-2 py-12 text-center">
                    <MessageSquare className="size-6 text-foreground-subtlest" />
                    <div className="text-ui-sm font-medium text-foreground">
                      {discovered.length === 0
                        ? formatMsg(locale, 'sessionImport.emptyTitle')
                        : formatMsg(locale, 'sessionImport.noMatches')}
                    </div>
                    {discovered.length === 0 ? (
                      <p className="max-w-md text-ui-xs leading-relaxed text-foreground-subtlest">
                        {formatMsg(locale, 'sessionImport.emptyHint')}
                      </p>
                    ) : null}
                  </div>
                ) : (
                  <div className="divide-y divide-border/60 rounded-xl border border-border bg-background/50">
                    {filteredSessions.map((item) => {
                      const checked = selectedPaths.has(item.file_path);
                      return (
                        <div
                          key={item.file_path}
                          data-testid={`external-session-row-${item.source}-${item.id}`}
                          onClick={() => toggleSelect(item.file_path)}
                          className={`flex cursor-pointer items-start gap-3 px-3.5 py-2.5 transition-colors hover:bg-hover/60 ${
                            checked ? 'bg-selected/60' : ''
                          }`}
                        >
                          <div
                            className={`mt-0.5 flex size-4 shrink-0 items-center justify-center rounded border transition-colors ${
                              checked
                                ? 'border-primary bg-primary text-primary-foreground'
                                : 'border-border bg-surface'
                            }`}
                          >
                            {checked ? <Check className="size-3" /> : null}
                          </div>

                          <div className="min-w-0 flex-1">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span
                                className={`rounded-md border px-1.5 py-px font-mono text-[10px] font-medium uppercase ${sourceBadgeClass(
                                  item.source,
                                )}`}
                              >
                                {item.source}
                              </span>
                              <span className="truncate text-ui-sm font-medium text-foreground">
                                {item.title}
                              </span>
                              {item.archived ? (
                                <span className="rounded bg-surface px-1.5 py-px text-[10px] text-foreground-subtlest">
                                  {formatMsg(locale, 'sessionImport.archivedBadge')}
                                </span>
                              ) : null}
                            </div>

                            <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[11px] text-foreground-subtlest">
                              {item.workspace_path ? (
                                <span
                                  className="inline-flex max-w-64 items-center gap-1 truncate font-mono"
                                  title={item.workspace_path}
                                >
                                  <Folder className="size-3 shrink-0" />
                                  <span className="truncate">{workspaceLeaf(item.workspace_path)}</span>
                                </span>
                              ) : null}
                              <span>
                                {formatMsg(locale, 'sessionImport.messagesCount', {
                                  count: item.message_count,
                                })}
                              </span>
                              {item.model ? <span className="font-mono">{item.model}</span> : null}
                              {item.updated_at ? (
                                <span>{formatRelativeTimeShort(item.updated_at, locale)}</span>
                              ) : null}
                            </div>
                          </div>

                          <button
                            type="button"
                            disabled={importing}
                            onClick={(e) => {
                              e.stopPropagation();
                              void importExternalItems([item]);
                            }}
                            className="shrink-0 rounded-lg border border-border bg-surface px-2.5 py-1 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
                          >
                            {formatMsg(locale, 'sessionImport.importOne')}
                          </button>
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            </>
          ) : (
            /* From File Tab */
            <div className="space-y-4 overflow-y-auto px-5 py-5">
              <label className="block space-y-1">
                <span className="text-ui-xs text-foreground-subtle">
                  {formatMsg(locale, 'sessionImport.fileFormatLabel')}
                </span>
                <select
                  data-testid="session-import-file-format"
                  value={fileFormat}
                  onChange={(e) =>
                    setFileFormat(e.target.value as 'auto' | 'nex' | 'claude' | 'codex' | 'pi' | 'zcode')
                  }
                  className={settingsSelectClass}
                >
                  <option value="auto">{formatMsg(locale, 'sessionImport.sourceAuto')}</option>
                  <option value="nex">{formatMsg(locale, 'sessionImport.sourceNex')}</option>
                  <option value="claude">{formatMsg(locale, 'sessionImport.sourceClaude')}</option>
                  <option value="codex">{formatMsg(locale, 'sessionImport.sourceCodex')}</option>
                  <option value="pi">{formatMsg(locale, 'sessionImport.sourcePi')}</option>
                  <option value="zcode">{formatMsg(locale, 'sessionImport.sourceZCode')}</option>
                </select>
              </label>

              <input
                ref={fileInputRef}
                data-testid="session-import-file-input"
                type="file"
                accept=".json,.nex.json,.jsonl,application/json"
                className="hidden"
                onChange={(e) => {
                  const f = e.target.files?.[0] || null;
                  e.target.value = '';
                  setPickedFile(f);
                  setErrorMsg(null);
                }}
              />

              <div
                onClick={() => fileInputRef.current?.click()}
                className="flex cursor-pointer flex-col items-center justify-center gap-2 rounded-xl border border-dashed border-border bg-surface/60 px-6 py-10 text-center transition-colors hover:border-foreground/30 hover:bg-surface"
              >
                <Upload className="size-6 text-foreground-subtlest" />
                <div className="text-ui-sm font-medium text-foreground">
                  {pickedFile
                    ? formatMsg(locale, 'sessionImport.fileSelected', { name: pickedFile.name })
                    : formatMsg(locale, 'sessionImport.fileDropHint')}
                </div>
                <button
                  type="button"
                  className="mt-1 rounded-lg border border-border bg-card px-3 py-1.5 text-ui-xs font-medium text-foreground shadow-2xs"
                >
                  {formatMsg(locale, 'sessionImport.fileChooseBtn')}
                </button>
              </div>
            </div>
          )}
        </div>

        {/* Footer */}
        <div className="flex items-center justify-end gap-2 border-t border-border px-5 py-3">
          <button
            type="button"
            disabled={importing}
            onClick={onClose}
            className="h-8 rounded-lg border border-border bg-surface px-3.5 text-ui-xs font-medium text-foreground hover:bg-hover disabled:opacity-50"
          >
            {formatMsg(locale, 'common.cancel')}
          </button>

          {tab === 'agent' ? (
            <button
              type="button"
              data-testid="session-import-submit-btn"
              disabled={importing || selectedItems.length === 0}
              onClick={() => void importExternalItems(selectedItems)}
              className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-primary px-3.5 text-ui-xs font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50"
            >
              {importing ? <LoaderCircle className="size-3.5 animate-spin" /> : null}
              <span>
                {importing
                  ? formatMsg(locale, 'sessionImport.importing')
                  : formatMsg(locale, 'sessionImport.importSelected', { count: selectedItems.length })}
              </span>
            </button>
          ) : (
            <button
              type="button"
              data-testid="session-import-file-submit-btn"
              disabled={importing || !pickedFile}
              onClick={() => void handleImportFile()}
              className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-primary px-3.5 text-ui-xs font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50"
            >
              {importing ? <LoaderCircle className="size-3.5 animate-spin" /> : null}
              <span>
                {importing
                  ? formatMsg(locale, 'sessionImport.importing')
                  : formatMsg(locale, 'sessionImport.fileImportBtn')}
              </span>
            </button>
          )}
        </div>
      </div>
    </div>
  );
}
