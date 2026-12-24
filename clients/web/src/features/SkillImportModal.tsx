import {
  AlertCircle,
  Check,
  Download,
  Folder,
  Globe,
  LoaderCircle,
  RefreshCw,
  Search,
  Sparkles,
  X,
} from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { apiFetch } from '../core/protocol';
import { useNexStore } from '../core/store';
import type { ExternalSkill, ImportSkillsResult } from '../core/types';
import { formatMsg } from '../i18n/messages';
import { groupWorkspacesByRunner, runnerDisplayName } from './runnerWorkspaces';
import { settingsInputClass, settingsSelectClass } from './SettingsPage';

function workspaceLeaf(p: string): string {
  const parts = p.split(/[\\/]/).filter(Boolean);
  return parts[parts.length - 1] || p;
}

function agentDisplayName(agent: string): string {
  switch (agent) {
    case 'claude':
      return 'Claude';
    case 'codex':
      return 'Codex';
    case 'pi':
      return 'Pi';
    case 'zcode':
      return 'ZCode';
    case 'agents':
      return '.agents';
    case 'cursor':
      return 'Cursor';
    case 'gemini':
      return 'Gemini';
    case 'opencode':
      return 'OpenCode';
    default:
      return agent;
  }
}

function agentBadgeClass(agent: string): string {
  switch (agent) {
    case 'claude':
      return 'border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300';
    case 'codex':
      return 'border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300';
    case 'pi':
      return 'border-violet-500/30 bg-violet-500/10 text-violet-700 dark:text-violet-300';
    case 'zcode':
      return 'border-sky-500/30 bg-sky-500/10 text-sky-700 dark:text-sky-300';
    default:
      return 'border-border bg-surface text-foreground-subtle';
  }
}

export function SkillImportModal({
  open,
  defaultRunnerId,
  defaultWorkspacePath,
  onClose,
  onImported,
  onFlash,
}: {
  open: boolean;
  defaultRunnerId?: string;
  defaultWorkspacePath?: string;
  onClose: () => void;
  onImported: () => void;
  onFlash: (msg: string) => void;
}) {
  const { locale, runners, sessions, recentWorkspaces, selectedRunnerId, selectedWorkspacePath } = useNexStore();

  const workspaceGroups = useMemo(
    () => groupWorkspacesByRunner({ runners, recentWorkspaces, sessions, selectedRunnerId, selectedWorkspacePath }),
    [recentWorkspaces, runners, selectedRunnerId, selectedWorkspacePath, sessions],
  );
  const firstKnownWorkspace = useMemo(() => workspaceGroups.flatMap((g) => g.paths)[0] || '', [workspaceGroups]);
  const runnerLabel = (rid: string) =>
    rid ? runnerDisplayName(rid, runners.find((r) => r.id === rid)) : formatMsg(locale, 'workspaces.unknownRunner');

  const [targetRunner, setTargetRunner] = useState<string>(
    defaultRunnerId || selectedRunnerId || runners.find((r) => r.status === 'online')?.id || runners[0]?.id || '',
  );
  const [targetScope, setTargetScope] = useState<'global' | 'workspace'>(
    defaultWorkspacePath ? 'workspace' : 'global',
  );
  const [targetWorkspace, setTargetWorkspace] = useState<string>(
    defaultWorkspacePath || selectedWorkspacePath || firstKnownWorkspace,
  );
  const [agentFilter, setAgentFilter] = useState<string>('all');
  const [searchQuery, setSearchQuery] = useState('');
  const [overwrite, setOverwrite] = useState(false);
  const [externalSkills, setExternalSkills] = useState<ExternalSkill[]>([]);
  const [loading, setLoading] = useState(false);
  const [selectedPaths, setSelectedPaths] = useState<Set<string>>(() => new Set());
  const [submitting, setSubmitting] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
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
    if (defaultRunnerId) setTargetRunner(defaultRunnerId);
    if (defaultWorkspacePath) {
      setTargetWorkspace(defaultWorkspacePath);
      setTargetScope('workspace');
    } else if (!targetWorkspace && firstKnownWorkspace) {
      setTargetWorkspace(firstKnownWorkspace);
    }
  }, [defaultRunnerId, defaultWorkspacePath, firstKnownWorkspace, open]);

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !submitting) onClose();
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [onClose, open, submitting]);

  const loadExternalSkills = useCallback(async () => {
    setLoading(true);
    setErrorMsg(null);
    try {
      const params = new URLSearchParams();
      if (targetRunner) params.set('runner_id', targetRunner);
      if (targetWorkspace) params.set('workspace_path', targetWorkspace);
      const res = await apiFetch<{ skills?: ExternalSkill[] }>(
        `/api/v1/skills/external${params.toString() ? `?${params.toString()}` : ''}`,
      );
      if (mountedRef.current) {
        setExternalSkills(Array.isArray(res?.skills) ? res.skills : []);
      }
    } catch (err) {
      if (mountedRef.current) {
        setExternalSkills([]);
        setErrorMsg(
          formatMsg(locale, 'skills.import.errorGeneric', {
            error: err instanceof Error ? err.message : String(err),
          }),
        );
      }
    } finally {
      if (mountedRef.current) setLoading(false);
    }
  }, [locale, targetRunner, targetWorkspace]);

  useEffect(() => {
    if (open) {
      void loadExternalSkills();
    }
  }, [loadExternalSkills, open]);

  const agentCounts = useMemo(() => {
    const map = new Map<string, number>();
    for (const sk of externalSkills) {
      map.set(sk.agent, (map.get(sk.agent) || 0) + 1);
    }
    return map;
  }, [externalSkills]);

  const agentTabs = useMemo(() => {
    const order = ['claude', 'codex', 'pi', 'zcode', 'agents', 'cursor', 'gemini', 'opencode'];
    const present = Array.from(agentCounts.keys()).sort((a, b) => {
      const ia = order.indexOf(a);
      const ib = order.indexOf(b);
      if (ia !== -1 || ib !== -1) return (ia === -1 ? 99 : ia) - (ib === -1 ? 99 : ib);
      return a.localeCompare(b);
    });
    return present;
  }, [agentCounts]);

  const filteredSkills = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return externalSkills.filter((sk) => {
      if (agentFilter !== 'all' && sk.agent !== agentFilter) return false;
      if (!q) return true;
      return (
        sk.name.toLowerCase().includes(q) ||
        sk.dir_name.toLowerCase().includes(q) ||
        (sk.description || '').toLowerCase().includes(q) ||
        (sk.source_kind || '').toLowerCase().includes(q) ||
        (sk.source_path || '').toLowerCase().includes(q)
      );
    });
  }, [agentFilter, externalSkills, searchQuery]);

  const existsInTarget = useCallback(
    (sk: ExternalSkill) => (targetScope === 'global' ? sk.exists_in_global : sk.exists_in_workspace),
    [targetScope],
  );

  const toggleSelect = (sourcePath: string) => {
    setSelectedPaths((prev) => {
      const next = new Set(prev);
      if (next.has(sourcePath)) next.delete(sourcePath);
      else next.add(sourcePath);
      return next;
    });
  };

  const selectAllFiltered = () => {
    const candidates = filteredSkills.filter((sk) => overwrite || !existsInTarget(sk));
    setSelectedPaths(new Set(candidates.map((sk) => sk.source_path)));
  };

  const selectedItems = useMemo(
    () => externalSkills.filter((sk) => selectedPaths.has(sk.source_path)),
    [externalSkills, selectedPaths],
  );

  const missingProjectWorkspace = targetScope === 'workspace' && !targetWorkspace.trim();

  const handleSubmit = async () => {
    if (selectedItems.length === 0 || missingProjectWorkspace) return;
    setSubmitting(true);
    setErrorMsg(null);
    try {
      const res = await apiFetch<{ ok?: boolean; result?: ImportSkillsResult }>('/api/v1/skills/import', {
        method: 'POST',
        body: JSON.stringify({
          runner_id: targetRunner || undefined,
          target_scope: targetScope,
          workspace_path: targetScope === 'workspace' ? targetWorkspace : undefined,
          overwrite,
          items: selectedItems.map((sk) => ({
            source_path: sk.source_path,
            target_name: sk.dir_name,
          })),
        }),
      });
      const r = res?.result;
      if (r) {
        if (r.skipped_count === 0 && r.failed_count === 0) {
          onFlash(
            formatMsg(locale, 'skills.import.successSummary', {
              imported: r.imported_count,
              target: r.target_dir,
            }),
          );
        } else {
          onFlash(
            formatMsg(locale, 'skills.import.partialSummary', {
              imported: r.imported_count,
              skipped: r.skipped_count,
              failed: r.failed_count,
            }),
          );
        }
      }
      onImported();
      onClose();
    } catch (err) {
      if (mountedRef.current) {
        setErrorMsg(
          formatMsg(locale, 'skills.import.errorGeneric', {
            error: err instanceof Error ? err.message : String(err),
          }),
        );
      }
    } finally {
      if (mountedRef.current) setSubmitting(false);
    }
  };

  if (!open) return null;

  return (
    <div
      data-testid="skill-import-modal"
      className="nex-dialog-overlay fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4 backdrop-blur-[2px]"
      onClick={() => {
        if (!submitting) onClose();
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
              <Download className="size-4 text-foreground-subtle" />
              <span>{formatMsg(locale, 'skills.import.title')}</span>
            </div>
            <p className="mt-0.5 text-ui-xs text-foreground-subtle">
              {formatMsg(locale, 'skills.import.subtitle')}
            </p>
          </div>
          <button
            type="button"
            disabled={submitting}
            onClick={onClose}
            className="flex size-7 shrink-0 items-center justify-center rounded-lg text-foreground-subtlest hover:bg-hover hover:text-foreground disabled:opacity-50"
          >
            <X className="size-4" />
          </button>
        </div>

        {/* Destination & Runner Controls */}
        <div className="space-y-3 border-b border-border/70 px-5 py-3.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-ui-xs font-medium text-foreground-subtle">
              {formatMsg(locale, 'skills.import.targetLabel')}
            </span>
            <button
              type="button"
              onClick={() => void loadExternalSkills()}
              disabled={loading || submitting}
              className="inline-flex h-7 items-center gap-1.5 rounded-lg border border-border bg-surface px-2.5 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
            >
              {loading ? <LoaderCircle className="size-3 animate-spin" /> : <RefreshCw className="size-3" />}
              <span>{formatMsg(locale, 'skills.refresh')}</span>
            </button>
          </div>

          <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
            <button
              type="button"
              data-testid="skill-import-target-global"
              onClick={() => setTargetScope('global')}
              className={`flex items-center gap-2 rounded-xl border px-3 py-2 text-left text-ui-xs font-medium transition-colors ${
                targetScope === 'global'
                  ? 'border-primary bg-primary/8 text-foreground'
                  : 'border-border bg-surface text-foreground-subtle hover:text-foreground'
              }`}
            >
              <Globe className="size-3.5 shrink-0" />
              <span className="truncate">{formatMsg(locale, 'skills.import.targetGlobal')}</span>
            </button>

            <button
              type="button"
              data-testid="skill-import-target-project"
              onClick={() => setTargetScope('workspace')}
              className={`flex items-center gap-2 rounded-xl border px-3 py-2 text-left text-ui-xs font-medium transition-colors ${
                targetScope === 'workspace'
                  ? 'border-primary bg-primary/8 text-foreground'
                  : 'border-border bg-surface text-foreground-subtle hover:text-foreground'
              }`}
            >
              <Folder className="size-3.5 shrink-0" />
              <span className="truncate">{formatMsg(locale, 'skills.import.targetProject')}</span>
            </button>
          </div>

          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
            {targetScope === 'workspace' ? (
              <label className={`block space-y-1 ${runners.length > 1 ? '' : 'sm:col-span-2'}`}>
                <span className="text-ui-xs text-foreground-subtle">
                  {formatMsg(locale, 'skills.import.projectWorkspace')}
                </span>
                <select
                  data-testid="skill-import-workspace-select"
                  value={targetWorkspace}
                  onChange={(e) => setTargetWorkspace(e.target.value)}
                  className={settingsSelectClass}
                >
                  <option value="">{formatMsg(locale, 'skills.import.selectProjectPlaceholder')}</option>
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
            ) : null}

            {runners.length > 1 ? (
              <label className={`block space-y-1 ${targetScope === 'workspace' ? '' : 'sm:col-span-2'}`}>
                <span className="text-ui-xs text-foreground-subtle">
                  {formatMsg(locale, 'capabilities.runner')}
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
          </div>

          {missingProjectWorkspace ? (
            <div className="flex items-center gap-2 rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-ui-xs text-amber-700 dark:text-amber-300">
              <AlertCircle className="size-3.5 shrink-0" />
              <span>{formatMsg(locale, 'skills.import.noProjectWarning')}</span>
            </div>
          ) : null}

          {errorMsg ? (
            <div className="flex items-center gap-2 rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2 text-ui-xs text-destructive">
              <AlertCircle className="size-3.5 shrink-0" />
              <span className="min-w-0 break-words">{errorMsg}</span>
            </div>
          ) : null}
        </div>

        {/* Agent Filter Pills & Search */}
        <div className="space-y-2.5 border-b border-border/60 px-5 py-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-1.5">
              <button
                type="button"
                onClick={() => setAgentFilter('all')}
                className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-ui-xs font-medium transition-colors ${
                  agentFilter === 'all'
                    ? 'border-foreground/25 bg-selected text-foreground'
                    : 'border-border bg-surface text-foreground-subtle hover:text-foreground'
                }`}
              >
                <span>{formatMsg(locale, 'skills.import.agentAll')}</span>
                <span className="text-[11px] tabular-nums text-foreground-subtlest">
                  {externalSkills.length}
                </span>
              </button>
              {agentTabs.map((ag) => (
                <button
                  key={ag}
                  type="button"
                  data-testid={`skill-import-filter-${ag}`}
                  onClick={() => setAgentFilter(ag)}
                  className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-ui-xs font-medium transition-colors ${
                    agentFilter === ag
                      ? 'border-foreground/25 bg-selected text-foreground'
                      : 'border-border bg-surface text-foreground-subtle hover:text-foreground'
                  }`}
                >
                  <span>{agentDisplayName(ag)}</span>
                  <span className="text-[11px] tabular-nums text-foreground-subtlest">
                    {agentCounts.get(ag) || 0}
                  </span>
                </button>
              ))}
            </div>

            {filteredSkills.length > 0 ? (
              <div className="flex items-center gap-2 text-ui-xs">
                <button
                  type="button"
                  onClick={selectAllFiltered}
                  className="text-foreground-subtle hover:text-foreground"
                >
                  {formatMsg(locale, 'skills.import.selectAll', { count: filteredSkills.length })}
                </button>
                {selectedPaths.size > 0 ? (
                  <button
                    type="button"
                    onClick={() => setSelectedPaths(new Set())}
                    className="text-foreground-subtlest hover:text-foreground"
                  >
                    {formatMsg(locale, 'skills.import.clearSelection')}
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
              placeholder={formatMsg(locale, 'skills.import.searchPlaceholder')}
              className={`${settingsInputClass} pl-8`}
            />
          </div>
        </div>

        {/* Discovered External Skills List */}
        <div className="min-h-0 flex-1 overflow-y-auto px-5 py-3">
          {loading ? (
            <div className="flex flex-col items-center justify-center gap-2 py-12 text-ui-sm text-foreground-subtle">
              <LoaderCircle className="size-5 animate-spin text-foreground-subtlest" />
              <span>{formatMsg(locale, 'skills.import.scanning')}</span>
            </div>
          ) : filteredSkills.length === 0 ? (
            <div className="flex flex-col items-center justify-center gap-2 py-12 text-center">
              <Sparkles className="size-6 text-foreground-subtlest" />
              <div className="text-ui-sm font-medium text-foreground">
                {externalSkills.length === 0
                  ? formatMsg(locale, 'skills.import.emptyTitle')
                  : formatMsg(locale, 'skills.import.noMatches')}
              </div>
              {externalSkills.length === 0 ? (
                <p className="max-w-md text-ui-xs leading-relaxed text-foreground-subtlest">
                  {formatMsg(locale, 'skills.import.emptyHint')}
                </p>
              ) : null}
            </div>
          ) : (
            <div className="divide-y divide-border/60 rounded-xl border border-border bg-background/50">
              {filteredSkills.map((sk) => {
                const checked = selectedPaths.has(sk.source_path);
                const alreadyExists = existsInTarget(sk);
                return (
                  <div
                    key={sk.source_path}
                    data-testid={`external-skill-row-${sk.agent}-${sk.dir_name}`}
                    onClick={() => toggleSelect(sk.source_path)}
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
                        <span className="font-mono text-ui-sm font-medium text-foreground">
                          {sk.name}
                        </span>
                        <span
                          className={`rounded-md border px-1.5 py-px font-mono text-[10px] font-medium ${agentBadgeClass(
                            sk.agent,
                          )}`}
                        >
                          {agentDisplayName(sk.agent)}
                        </span>
                        <span className="rounded-md border border-border/70 bg-background px-1.5 py-px font-mono text-[10px] text-foreground-subtlest">
                          {sk.source_kind}
                        </span>
                        {sk.has_scripts ? (
                          <span className="rounded bg-surface px-1.5 py-px font-mono text-[10px] text-foreground-subtle">
                            {formatMsg(locale, 'skills.bundle.scripts')}
                          </span>
                        ) : null}
                        {sk.has_references ? (
                          <span className="rounded bg-surface px-1.5 py-px font-mono text-[10px] text-foreground-subtle">
                            {formatMsg(locale, 'skills.bundle.references')}
                          </span>
                        ) : null}
                        {sk.has_assets ? (
                          <span className="rounded bg-surface px-1.5 py-px font-mono text-[10px] text-foreground-subtle">
                            {formatMsg(locale, 'skills.bundle.assets')}
                          </span>
                        ) : null}
                        {alreadyExists ? (
                          <span className="rounded-md border border-brand-blue/30 bg-brand-blue/10 px-1.5 py-px text-[10px] font-medium text-brand-blue">
                            {formatMsg(locale, 'skills.import.alreadyInNex')}
                          </span>
                        ) : null}
                      </div>
                      {sk.description ? (
                        <p className="mt-1 line-clamp-2 text-ui-xs text-foreground-subtle">
                          {sk.description}
                        </p>
                      ) : null}
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </div>

        {/* Footer */}
        <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border px-5 py-3">
          <label className="inline-flex cursor-pointer items-center gap-2 text-ui-xs text-foreground-subtle">
            <input
              type="checkbox"
              data-testid="skill-import-overwrite-checkbox"
              checked={overwrite}
              onChange={(e) => setOverwrite(e.target.checked)}
              className="size-3.5 rounded border-border accent-primary"
            />
            <span>{formatMsg(locale, 'skills.import.overwriteLabel')}</span>
          </label>

          <div className="flex items-center gap-2">
            <button
              type="button"
              disabled={submitting}
              onClick={onClose}
              className="h-8 rounded-lg border border-border bg-surface px-3.5 text-ui-xs font-medium text-foreground hover:bg-hover disabled:opacity-50"
            >
              {formatMsg(locale, 'common.cancel')}
            </button>
            <button
              type="button"
              data-testid="skill-import-submit-btn"
              disabled={submitting || selectedItems.length === 0 || missingProjectWorkspace}
              onClick={() => void handleSubmit()}
              className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-primary px-3.5 text-ui-xs font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50"
            >
              {submitting ? <LoaderCircle className="size-3.5 animate-spin" /> : null}
              <span>
                {submitting
                  ? formatMsg(locale, 'skills.import.submitting')
                  : formatMsg(locale, 'skills.import.submitBtn', { count: selectedItems.length })}
              </span>
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
