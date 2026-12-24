import {
  ArrowLeft,
  Check,
  ExternalLink,
  GitBranch,
  GitMerge,
  GitPullRequest,
  Pin,
  PinOff,
  Plus,
  RefreshCw,
  Sparkles,
  Trash2,
  Upload,
} from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useNexStore } from '../core/store';
import { RepoRefsInfo, WorktreeRecord } from '../core/types';
import { formatMsg } from '../i18n/messages';

interface WorktreeDrillDownProps {
  runnerId: string;
  repoRootPath: string;
  projectName: string;
  onBack: () => void;
  onCollapseMobile?: () => void;
}

export function WorktreeDrillDown({
  runnerId,
  repoRootPath,
  projectName,
  onBack,
  onCollapseMobile,
}: WorktreeDrillDownProps) {
  const locale = useNexStore((s) => s.locale);
  const worktrees = useNexStore((s) => s.worktrees);
  const setupLogs = useNexStore((s) => s.worktreeSetupLogs);
  const loadWorktrees = useNexStore((s) => s.loadWorktrees);
  const loadWorktreeRefs = useNexStore((s) => s.loadWorktreeRefs);
  const createWorktree = useNexStore((s) => s.createWorktree);
  const updateWorktreeMeta = useNexStore((s) => s.updateWorktreeMeta);
  const removeWorktree = useNexStore((s) => s.removeWorktree);
  const pruneWorktrees = useNexStore((s) => s.pruneWorktrees);
  const retryWorktreeSetup = useNexStore((s) => s.retryWorktreeSetup);
  const applyWorktree = useNexStore((s) => s.applyWorktree);
  const mergeWorktree = useNexStore((s) => s.mergeWorktree);
  const pushWorktree = useNexStore((s) => s.pushWorktree);
  const createWorktreePR = useNexStore((s) => s.createWorktreePR);
  const startNewConversationInWorktree = useNexStore((s) => s.startNewConversationInWorktree);
  const openRightTab = useNexStore((s) => s.openRightTab);
  const loadWorktreeDiff = useNexStore((s) => s.loadWorktreeDiff);

  const [refreshing, setRefreshing] = useState(false);
  const [creatingOpen, setCreatingOpen] = useState(false);
  const [newName, setNewName] = useState('');
  const [newBaseRef, setNewBaseRef] = useState('');
  const [newBranchMode, setNewBranchMode] = useState<'branch' | 'detached'>('branch');
  const [carryDirty, setCarryDirty] = useState(false);
  const [refs, setRefs] = useState<RepoRefsInfo | null>(null);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [forceConfirmId, setForceConfirmId] = useState<string | null>(null);
  const [expandedLogId, setExpandedLogId] = useState<string | null>(null);
  const [banner, setBanner] = useState<{ ok: boolean; text: string } | null>(null);

  const projectWorktrees = useMemo(
    () =>
      worktrees.filter(
        (w) =>
          w.status !== 'removed' &&
          w.runner_id === runnerId &&
          (w.repo_root_path === repoRootPath || !repoRootPath),
      ),
    [worktrees, runnerId, repoRootPath],
  );

  const refresh = async () => {
    setRefreshing(true);
    await loadWorktrees({ runnerId, repoRootPath, reconcile: true, includeExternal: true });
    setRefreshing(false);
  };

  useEffect(() => {
    void refresh();
    void loadWorktreeRefs(runnerId, repoRootPath).then((r) => {
      if (r) {
        setRefs(r);
        if (r.recommended_base) setNewBaseRef(r.recommended_base);
      }
    });
  }, [runnerId, repoRootPath]);

  const flash = (ok: boolean, text: string) => {
    setBanner({ ok, text });
    window.setTimeout(() => {
      setBanner((cur) => (cur?.text === text ? null : cur));
    }, 4500);
  };

  const handleCreate = async () => {
    setBusyId('__create__');
    try {
      await createWorktree({
        runner_id: runnerId,
        repo_path: repoRootPath,
        name: newName.trim() || undefined,
        base_ref: newBaseRef.trim() || undefined,
        branch_mode: newBranchMode,
        carry_dirty: carryDirty,
      });
      setNewName('');
      setCarryDirty(false);
      setCreatingOpen(false);
    } catch (err) {
      flash(false, formatMsg(locale, 'worktree.actionFailed', { error: err instanceof Error ? err.message : String(err) }));
    } finally {
      setBusyId(null);
    }
  };

  const handlePrune = async () => {
    setBusyId('__prune__');
    const res = await pruneWorktrees(runnerId, repoRootPath, 'merged');
    setBusyId(null);
    flash(true, formatMsg(locale, 'worktree.prunedMsg', { count: res?.removed_ids?.length || 0 }));
  };

  const handleDelete = async (wt: WorktreeRecord, force = false) => {
    setBusyId(wt.id);
    const res = await removeWorktree(wt.id, { force, deleteBranch: true });
    setBusyId(null);
    if (res.ok) {
      setForceConfirmId(null);
      return;
    }
    if (res.conflict && !force) {
      setForceConfirmId(wt.id);
      return;
    }
    flash(false, formatMsg(locale, 'worktree.actionFailed', { error: res.error || '' }));
  };

  const handleApply = async (wt: WorktreeRecord) => {
    setBusyId(wt.id);
    try {
      const res = await applyWorktree(wt.id, { scope: 'all' });
      if (res.ok) {
        flash(true, formatMsg(locale, 'worktree.applySuccess', { count: res.applied_files }));
      } else {
        flash(false, formatMsg(locale, 'worktree.applyConflict', { message: res.message || '' }));
      }
    } catch (err) {
      flash(false, formatMsg(locale, 'worktree.actionFailed', { error: err instanceof Error ? err.message : String(err) }));
    } finally {
      setBusyId(null);
    }
  };

  const handleMerge = async (wt: WorktreeRecord) => {
    setBusyId(wt.id);
    try {
      const res = await mergeWorktree(wt.id, { strategy: 'squash', auto_commit: true, remove_after: false });
      if (res.ok) {
        flash(true, formatMsg(locale, 'worktree.mergeSuccess', { branch: res.target_branch, commit: res.merge_commit || '' }));
      } else {
        flash(false, formatMsg(locale, 'worktree.actionFailed', { error: res.output || '' }));
      }
    } catch (err) {
      flash(false, formatMsg(locale, 'worktree.actionFailed', { error: err instanceof Error ? err.message : String(err) }));
    } finally {
      setBusyId(null);
    }
  };

  const handlePushOrPR = async (wt: WorktreeRecord) => {
    setBusyId(wt.id);
    try {
      const res = await createWorktreePR(wt.id, { title: wt.name || wt.branch_name || 'Worktree changes' });
      if (res.pr_url) {
        flash(true, formatMsg(locale, 'worktree.prCreated', { url: res.pr_url }));
      } else if (res.compare_url) {
        flash(true, formatMsg(locale, 'worktree.prCompareFallback'));
        window.open(res.compare_url, '_blank', 'noopener,noreferrer');
      } else {
        const pushRes = await pushWorktree(wt.id, { set_upstream: true });
        flash(true, formatMsg(locale, 'worktree.pushSuccess', { branch: pushRes.branch_name }));
      }
    } catch (err) {
      flash(false, formatMsg(locale, 'worktree.actionFailed', { error: err instanceof Error ? err.message : String(err) }));
    } finally {
      setBusyId(null);
    }
  };

  const baseRefChoices = useMemo(() => {
    const out: string[] = [];
    const seen = new Set<string>();
    const add = (v?: string) => {
      if (v && !seen.has(v)) {
        seen.add(v);
        out.push(v);
      }
    };
    add(refs?.recommended_base);
    add(refs?.default_remote_ref);
    add(refs?.current_branch);
    (refs?.local_branches || []).forEach(add);
    (refs?.remote_branches || []).slice(0, 15).forEach(add);
    return out;
  }, [refs]);

  return (
    <div data-testid="worktree-drilldown" className="flex min-h-0 flex-1 flex-col">
      {/* Header */}
      <div className="flex items-center justify-between gap-1.5 border-b border-border/60 px-2.5 py-2">
        <button
          type="button"
          data-testid="worktree-drilldown-back"
          onClick={onBack}
          className="flex min-w-0 items-center gap-1.5 rounded-md px-1.5 py-1 text-ui-sm font-medium text-foreground hover:bg-hover"
        >
          <ArrowLeft className="size-3.5 shrink-0 text-foreground-subtle" />
          <span className="truncate">{projectName}</span>
          <span className="text-foreground-subtlest">·</span>
          <span className="shrink-0 text-foreground-subtle">{formatMsg(locale, 'worktree.title')}</span>
        </button>

        <div className="flex shrink-0 items-center gap-1">
          <button
            type="button"
            data-testid="worktree-drilldown-new-btn"
            title={formatMsg(locale, 'worktree.newWorktree')}
            onClick={() => setCreatingOpen((v) => !v)}
            className="flex size-6 items-center justify-center rounded-md text-foreground-subtle hover:bg-hover hover:text-foreground"
          >
            <Plus className="size-3.5" />
          </button>
          <button
            type="button"
            title={formatMsg(locale, 'worktree.pruneBtn')}
            disabled={busyId === '__prune__'}
            onClick={() => void handlePrune()}
            className="flex size-6 items-center justify-center rounded-md text-foreground-subtle hover:bg-hover hover:text-foreground disabled:opacity-40"
          >
            <Sparkles className="size-3.5" />
          </button>
          <button
            type="button"
            title={formatMsg(locale, 'worktree.refresh')}
            onClick={() => void refresh()}
            className="flex size-6 items-center justify-center rounded-md text-foreground-subtle hover:bg-hover hover:text-foreground"
          >
            <RefreshCw className={`size-3.5 ${refreshing ? 'animate-spin' : ''}`} />
          </button>
        </div>
      </div>

      {banner && (
        <div
          className={`mx-2.5 mt-2 rounded-lg border px-2.5 py-1.5 text-ui-xs ${
            banner.ok
              ? 'border-success/30 bg-success/10 text-success'
              : 'border-destructive/30 bg-destructive/10 text-destructive'
          }`}
        >
          {banner.text}
        </div>
      )}

      {/* Inline Create Form */}
      {creatingOpen && (
        <div
          data-testid="worktree-create-form"
          className="mx-2.5 mt-2 space-y-2 rounded-xl border border-border bg-card p-2.5 text-ui-xs"
        >
          <input
            type="text"
            value={newName}
            onChange={(e) => setNewName(e.target.value)}
            placeholder={formatMsg(locale, 'worktree.namePlaceholder')}
            className="h-7 w-full rounded-md border border-border bg-input px-2 text-ui-xs text-foreground placeholder-foreground-subtlest"
          />
          <div className="grid grid-cols-2 gap-1.5">
            <select
              value={newBaseRef}
              onChange={(e) => setNewBaseRef(e.target.value)}
              className="h-7 min-w-0 rounded-md border border-border bg-input px-1.5 text-ui-xs text-foreground"
            >
              {baseRefChoices.length === 0 ? (
                <option value="">HEAD</option>
              ) : (
                baseRefChoices.map((b) => (
                  <option key={b} value={b}>
                    {b}
                  </option>
                ))
              )}
            </select>
            <select
              value={newBranchMode}
              onChange={(e) => setNewBranchMode(e.target.value as 'branch' | 'detached')}
              className="h-7 min-w-0 rounded-md border border-border bg-input px-1.5 text-ui-xs text-foreground"
            >
              <option value="branch">{formatMsg(locale, 'worktree.branchModeBranch')}</option>
              <option value="detached">{formatMsg(locale, 'worktree.branchModeDetached')}</option>
            </select>
          </div>
          <label className="flex items-center gap-1.5 text-foreground-subtle">
            <input
              type="checkbox"
              checked={carryDirty}
              onChange={(e) => setCarryDirty(e.target.checked)}
              className="rounded border-border"
            />
            <span>{formatMsg(locale, 'worktree.carryDirty')}</span>
          </label>
          <div className="flex justify-end gap-1.5">
            <button
              type="button"
              onClick={() => setCreatingOpen(false)}
              className="h-7 rounded-md px-2 text-foreground-subtle hover:bg-hover"
            >
              {formatMsg(locale, 'common.cancel')}
            </button>
            <button
              type="button"
              disabled={busyId === '__create__'}
              onClick={() => void handleCreate()}
              className="flex h-7 items-center gap-1 rounded-md bg-primary px-2.5 font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
            >
              <Check className="size-3" />
              <span>{busyId === '__create__' ? formatMsg(locale, 'worktree.creating') : formatMsg(locale, 'worktree.createBtn')}</span>
            </button>
          </div>
        </div>
      )}

      {/* List */}
      <div className="min-h-0 flex-1 space-y-2 overflow-y-auto px-2.5 py-2.5">
        {projectWorktrees.length === 0 ? (
          <div className="rounded-xl border border-dashed border-border p-4 text-center text-ui-xs text-foreground-subtlest">
            {formatMsg(locale, 'worktree.emptyProject')}
          </div>
        ) : (
          projectWorktrees.map((wt) => {
            const isBusy = busyId === wt.id;
            const liveLog = setupLogs[wt.id] || wt.setup_log || '';
            const branchLabel = wt.branch_name || formatMsg(locale, 'worktree.detached');
            return (
              <div
                key={wt.id}
                data-testid={`worktree-card-${wt.id}`}
                className="space-y-1.5 rounded-xl border border-border/80 bg-card p-2.5 text-ui-xs"
              >
                <div className="flex items-start justify-between gap-1.5">
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-1.5 font-mono font-medium text-foreground">
                      <GitBranch className="size-3 shrink-0 text-primary" />
                      <span className="truncate" title={branchLabel}>
                        {branchLabel}
                      </span>
                    </div>
                    <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-[11px] text-foreground-subtlest">
                      {wt.base_ref && <span>{formatMsg(locale, 'worktree.fromBase', { base: wt.base_ref })}</span>}
                      {!(wt.status === 'merged' && wt.changed_files === 0) &&
                        (wt.additions > 0 || wt.deletions > 0 || wt.changed_files > 0) && (
                          <span className="font-mono">
                            <span className="text-success">+{wt.additions}</span>{' '}
                            <span className="text-destructive">-{wt.deletions}</span>
                          </span>
                        )}
                      <span>{formatMsg(locale, 'worktree.sessionsCount', { count: wt.session_count || 0 })}</span>
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-1">
                    {wt.origin === 'subagent' && (
                      <span className="rounded bg-tag px-1.5 py-0.5 text-[10px] text-foreground-subtle">
                        {formatMsg(locale, 'worktree.originSubagent')}
                      </span>
                    )}
                    {wt.origin === 'external' && (
                      <span className="rounded bg-tag px-1.5 py-0.5 text-[10px] text-foreground-subtle">
                        {formatMsg(locale, 'worktree.originExternal')}
                      </span>
                    )}
                    {wt.status === 'merged' && (
                      <span className="rounded bg-success/15 px-1.5 py-0.5 text-[10px] text-success">
                        {formatMsg(locale, 'worktree.statusMerged')}
                      </span>
                    )}
                    {wt.pr_url && (
                      <a
                        href={wt.pr_url}
                        target="_blank"
                        rel="noopener noreferrer"
                        className="inline-flex items-center gap-0.5 rounded bg-primary/15 px-1.5 py-0.5 text-[10px] text-primary hover:underline"
                      >
                        <GitPullRequest className="size-2.5" />
                        <span>{formatMsg(locale, 'worktree.openPR', { num: wt.pr_number || 0 })}</span>
                        <ExternalLink className="size-2.5" />
                      </a>
                    )}
                    <button
                      type="button"
                      title={wt.keep_policy === 'pinned' ? formatMsg(locale, 'worktree.unpin') : formatMsg(locale, 'worktree.pin')}
                      onClick={() =>
                        void updateWorktreeMeta(wt.id, {
                          keep_policy: wt.keep_policy === 'pinned' ? 'auto' : 'pinned',
                        })
                      }
                      className={`flex size-5 items-center justify-center rounded hover:bg-hover ${
                        wt.keep_policy === 'pinned' ? 'text-primary' : 'text-foreground-subtlest'
                      }`}
                    >
                      {wt.keep_policy === 'pinned' ? <PinOff className="size-3" /> : <Pin className="size-3" />}
                    </button>
                  </div>
                </div>

                {(wt.setup_status === 'running' || wt.setup_status === 'failed') && (
                  <div
                    className={`rounded-md border px-2 py-1 text-[11px] ${
                      wt.setup_status === 'failed'
                        ? 'border-destructive/30 bg-destructive/10 text-destructive'
                        : 'border-border bg-muted/40 text-foreground-subtle'
                    }`}
                  >
                    <div className="flex items-center justify-between gap-1">
                      <span>
                        {wt.setup_status === 'failed'
                          ? formatMsg(locale, 'worktree.setupFailed')
                          : formatMsg(locale, 'worktree.setupRunning')}
                      </span>
                      <div className="flex items-center gap-1.5">
                        {liveLog && (
                          <button
                            type="button"
                            onClick={() => setExpandedLogId((cur) => (cur === wt.id ? null : wt.id))}
                            className="underline"
                          >
                            {expandedLogId === wt.id
                              ? formatMsg(locale, 'worktree.setupHideLog')
                              : formatMsg(locale, 'worktree.setupShowLog')}
                          </button>
                        )}
                        {wt.setup_status === 'failed' && (
                          <button
                            type="button"
                            onClick={() => void retryWorktreeSetup(wt.id)}
                            className="underline"
                          >
                            {formatMsg(locale, 'worktree.setupRetry')}
                          </button>
                        )}
                      </div>
                    </div>
                    {expandedLogId === wt.id && liveLog && (
                      <pre className="mt-1 max-h-28 overflow-auto whitespace-pre-wrap rounded bg-background/80 p-1.5 font-mono text-[10px] text-foreground">
                        {liveLog}
                      </pre>
                    )}
                  </div>
                )}

                {forceConfirmId === wt.id && (
                  <div className="rounded-md border border-destructive/40 bg-destructive/10 p-2 text-[11px] text-destructive">
                    <p>{formatMsg(locale, 'worktree.dirtyDeleteConfirm')}</p>
                    <div className="mt-1.5 flex justify-end gap-1.5">
                      <button
                        type="button"
                        onClick={() => setForceConfirmId(null)}
                        className="rounded px-2 py-0.5 text-foreground hover:bg-hover"
                      >
                        {formatMsg(locale, 'common.cancel')}
                      </button>
                      <button
                        type="button"
                        disabled={isBusy}
                        onClick={() => void handleDelete(wt, true)}
                        className="rounded bg-destructive px-2 py-0.5 font-medium text-destructive-foreground"
                      >
                        {formatMsg(locale, 'worktree.forceDelete')}
                      </button>
                    </div>
                  </div>
                )}

                {/* Action row */}
                <div className="flex flex-wrap items-center gap-1 pt-0.5">
                  <button
                    type="button"
                    disabled={isBusy}
                    onClick={() => {
                      startNewConversationInWorktree(wt);
                      onCollapseMobile?.();
                    }}
                    className="inline-flex h-6 items-center gap-1 rounded-md border border-border bg-background px-2 text-[11px] font-medium text-foreground hover:bg-hover"
                  >
                    <Plus className="size-3" />
                    <span>{formatMsg(locale, 'worktree.newSessionHere')}</span>
                  </button>
                  <button
                    type="button"
                    disabled={isBusy}
                    onClick={() => {
                      void openRightTab('review').then(() => loadWorktreeDiff(wt.id, 'branch_vs_base'));
                    }}
                    className="inline-flex h-6 items-center gap-1 rounded-md border border-border px-1.5 text-[11px] text-foreground-subtle hover:bg-hover hover:text-foreground"
                  >
                    <span>{formatMsg(locale, 'worktree.openDiff')}</span>
                  </button>
                  <button
                    type="button"
                    disabled={isBusy}
                    onClick={() => void handleApply(wt)}
                    className="inline-flex h-6 items-center gap-1 rounded-md border border-border px-1.5 text-[11px] text-foreground-subtle hover:bg-hover hover:text-foreground"
                  >
                    <span>{formatMsg(locale, 'worktree.apply')}</span>
                  </button>
                  <button
                    type="button"
                    disabled={isBusy}
                    onClick={() => void handleMerge(wt)}
                    className="inline-flex h-6 items-center gap-1 rounded-md border border-border px-1.5 text-[11px] text-foreground-subtle hover:bg-hover hover:text-foreground"
                  >
                    <GitMerge className="size-3" />
                    <span>{formatMsg(locale, 'worktree.merge')}</span>
                  </button>
                  <button
                    type="button"
                    disabled={isBusy}
                    onClick={() => void handlePushOrPR(wt)}
                    className="inline-flex h-6 items-center gap-1 rounded-md border border-border px-1.5 text-[11px] text-foreground-subtle hover:bg-hover hover:text-foreground"
                  >
                    <Upload className="size-3" />
                    <span>{formatMsg(locale, 'worktree.createPR')}</span>
                  </button>
                  {wt.origin !== 'external' && (
                    <button
                      type="button"
                      disabled={isBusy}
                      title={formatMsg(locale, 'worktree.delete')}
                      onClick={() => void handleDelete(wt, false)}
                      className="ml-auto flex size-6 items-center justify-center rounded-md text-foreground-subtlest hover:bg-destructive/10 hover:text-destructive"
                    >
                      <Trash2 className="size-3" />
                    </button>
                  )}
                </div>
              </div>
            );
          })
        )}
      </div>
    </div>
  );
}
