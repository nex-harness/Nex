import {
  ArrowLeftRight,
  ChevronDown,
  Copy,
  ExternalLink,
  GitBranch,
  GitCommitHorizontal,
  GitMerge,
  GitPullRequest,
  Home,
  Pin,
  PinOff,
  RefreshCw,
  Tag,
  Trash2,
  Upload,
} from 'lucide-react';
import { type KeyboardEvent as ReactKeyboardEvent, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { isACP } from '../core/acp';
import { useNexStore } from '../core/store';
import { RepoRefsInfo } from '../core/types';
import { formatMsg } from '../i18n/messages';

/**
 * Interactive header pill shown in ConversationPane for worktree sessions (full landing menu)
 * or local git sessions (quick Handoff -> Worktree).
 */
export function WorktreeHeaderControl({ sessionId }: { sessionId: string }) {
  const locale = useNexStore((s) => s.locale);
  const sess = useNexStore((s) => s.sessions.find((it) => it.id === sessionId));
  const worktrees = useNexStore((s) => s.worktrees);
  const gitSummary = useNexStore((s) => s.gitSummary);
  const applyWorktree = useNexStore((s) => s.applyWorktree);
  const syncWorktreeBase = useNexStore((s) => s.syncWorktreeBase);
  const mergeWorktree = useNexStore((s) => s.mergeWorktree);
  const pushWorktree = useNexStore((s) => s.pushWorktree);
  const createWorktreePR = useNexStore((s) => s.createWorktreePR);
  const materializeWorktreeBranch = useNexStore((s) => s.materializeWorktreeBranch);
  const updateWorktreeMeta = useNexStore((s) => s.updateWorktreeMeta);
  const removeWorktree = useNexStore((s) => s.removeWorktree);
  const retryWorktreeSetup = useNexStore((s) => s.retryWorktreeSetup);
  const handoffSession = useNexStore((s) => s.handoffSession);
  const pushNotificationToast = useNexStore((s) => s.pushNotificationToast);
  const openRightTab = useNexStore((s) => s.openRightTab);
  const loadWorktreeDiff = useNexStore((s) => s.loadWorktreeDiff);

  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [feedback, setFeedback] = useState<{ ok: boolean; text: string } | null>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const menuPanelRef = useRef<HTMLDivElement>(null);

  const wt = useMemo(
    () => (sess?.worktree_id ? worktrees.find((w) => w.id === sess.worktree_id) : undefined),
    [sess?.worktree_id, worktrees],
  );

  const menuItems = useCallback((): HTMLElement[] => {
    const menu = menuPanelRef.current;
    if (!menu) return [];
    return Array.from(menu.querySelectorAll<HTMLElement>('button:not([disabled]), a[href]'));
  }, []);

  const focusMenuEdge = useCallback(
    (edge: 'first' | 'last') => {
      const items = menuItems();
      if (items.length === 0) return;
      items[edge === 'first' ? 0 : items.length - 1]?.focus();
    },
    [menuItems],
  );

  // Keep the floating branch menu inside the viewport (flip above / scroll when short on space).
  const positionMenu = useCallback(() => {
    const trigger = triggerRef.current;
    const menu = menuPanelRef.current;
    if (!trigger || !menu) return;
    const vw = window.innerWidth || document.documentElement.clientWidth || 0;
    const vh = window.innerHeight || document.documentElement.clientHeight || 0;
    if (!vw || !vh) return;
    const margin = 8;
    const gap = 6;
    const rect = trigger.getBoundingClientRect();
    const width = Math.min(256, Math.max(180, vw - margin * 2));
    const left = Math.max(margin, Math.min(rect.left, vw - width - margin));
    const contentHeight = menu.scrollHeight || 320;
    const spaceBelow = Math.max(0, vh - rect.bottom - gap - margin);
    const spaceAbove = Math.max(0, rect.top - gap - margin);
    const preferAbove = spaceBelow < Math.min(contentHeight, 200) && spaceAbove > spaceBelow;
    const maxHeight = Math.max(120, Math.min(contentHeight, preferAbove ? spaceAbove : spaceBelow));
    const renderedHeight = Math.min(contentHeight, maxHeight);
    const top = preferAbove
      ? Math.max(margin, rect.top - gap - renderedHeight)
      : Math.max(margin, Math.min(rect.bottom + gap, vh - margin - maxHeight));
    // A transformed / will-change ancestor (e.g. the workspace stage layer) becomes the containing
    // block for position: fixed. Measure its viewport origin so clamping stays truly viewport-based.
    menu.style.position = 'fixed';
    menu.style.left = '0px';
    menu.style.top = '0px';
    const origin = menu.getBoundingClientRect();
    menu.style.left = `${Math.round(left - origin.left)}px`;
    menu.style.top = `${Math.round(top - origin.top)}px`;
    menu.style.width = `${Math.round(width)}px`;
    menu.style.maxHeight = `${Math.round(maxHeight)}px`;
  }, []);

  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (menuRef.current && !menuRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return;
      e.preventDefault();
      e.stopPropagation();
      setOpen(false);
      triggerRef.current?.focus();
    };
    window.addEventListener('mousedown', onDown);
    document.addEventListener('keydown', onKeyDown, true);
    return () => {
      window.removeEventListener('mousedown', onDown);
      document.removeEventListener('keydown', onKeyDown, true);
    };
  }, [open]);

  useLayoutEffect(() => {
    if (!open) return;
    positionMenu();
    const onReflow = () => positionMenu();
    window.addEventListener('resize', onReflow);
    window.addEventListener('scroll', onReflow, true);
    return () => {
      window.removeEventListener('resize', onReflow);
      window.removeEventListener('scroll', onReflow, true);
    };
  }, [open, busy, feedback, positionMenu]);

  useLayoutEffect(() => {
    if (!open) return;
    focusMenuEdge('first');
  }, [open, focusMenuEdge]);

  const onMenuKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    if (e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      setOpen(false);
      triggerRef.current?.focus();
      return;
    }
    if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp' && e.key !== 'Home' && e.key !== 'End') return;
    const items = menuItems();
    if (items.length === 0) return;
    e.preventDefault();
    const current = items.indexOf(document.activeElement as HTMLElement);
    let nextIdx = current;
    if (e.key === 'Home') nextIdx = 0;
    else if (e.key === 'End') nextIdx = items.length - 1;
    else if (e.key === 'ArrowDown') nextIdx = current < 0 ? 0 : (current + 1) % items.length;
    else nextIdx = current <= 0 ? items.length - 1 : current - 1;
    items[nextIdx]?.focus();
  };

  if (!sess) return null;

  const acpSession = isACP(sess.provider_id);

  const notify = (ok: boolean, text: string) => {
    setFeedback({ ok, text });
    window.setTimeout(() => setFeedback((cur) => (cur?.text === text ? null : cur)), 4500);
  };

  // Local git session: show compact Handoff -> Worktree button when in a Git repo.
  if (!sess.worktree_id) {
    if (!gitSummary?.is_git_repo) return null;
    return (
      <div className="nex-no-drag relative" ref={menuRef}>
        <button
          type="button"
          data-testid="session-move-to-worktree-btn"
          disabled={busy}
          title={
            acpSession
              ? formatMsg(locale, 'worktree.acpHandoffToWorktreeHint')
              : formatMsg(locale, 'worktree.handoffToWorktree')
          }
          onClick={async () => {
            setBusy(true);
            try {
              const res = await handoffSession(sess.id, {
                direction: 'to_worktree',
                carry_dirty: (gitSummary?.changed_files || 0) > 0,
                preserve_session: acpSession || undefined,
              });
              if (!res.ok) {
                const msg = res.message || '';
                notify(false, msg);
                pushNotificationToast({
                  kind: 'task_completed',
                  sessionId: sess.id,
                  title: formatMsg(locale, 'worktree.handoffToWorktree'),
                  body: msg,
                });
              } else if (!acpSession) {
                notify(true, formatMsg(locale, 'worktree.handoffSuccess'));
              }
            } catch (err) {
              const msg = formatMsg(locale, 'worktree.actionFailed', {
                error: err instanceof Error ? err.message : String(err),
              });
              notify(false, msg);
              pushNotificationToast({
                kind: 'task_completed',
                sessionId: sess.id,
                title: formatMsg(locale, 'worktree.handoffToWorktree'),
                body: msg,
              });
            } finally {
              setBusy(false);
            }
          }}
          className="inline-flex h-7 items-center gap-1 rounded-lg border border-border/80 px-2 text-ui-xs text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground disabled:opacity-50"
        >
          <GitBranch className="size-3" />
          <span className="hidden sm:inline">{formatMsg(locale, 'worktree.handoffToWorktree')}</span>
        </button>
      </div>
    );
  }

  const branchLabel = wt?.branch_name || formatMsg(locale, 'worktree.detached');
  const isCleanMerged = Boolean(wt && wt.status === 'merged' && wt.changed_files === 0);

  return (
    <div className="nex-no-drag nex-navigation-contrast relative shrink-0" ref={menuRef}>
      <button
        type="button"
        ref={triggerRef}
        data-testid="session-worktree-pill"
        aria-haspopup="menu"
        aria-expanded={open}
        title={branchLabel}
        onClick={() => setOpen((v) => !v)}
        onKeyDown={(e) => {
          if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
            e.preventDefault();
            if (open) {
              focusMenuEdge(e.key === 'ArrowDown' ? 'first' : 'last');
            } else {
              setOpen(true);
            }
          }
        }}
        className="inline-flex h-7 max-w-[230px] items-center gap-1.5 rounded-lg px-2 font-mono text-ui-xs font-normal text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground @max-[480px]/conversation:px-1.5"
      >
        <GitBranch className="size-3.5 shrink-0 text-foreground-subtlest" />
        <span className="truncate @max-[480px]/conversation:hidden">{branchLabel}</span>
        {isCleanMerged && (
          <span
            data-testid="session-worktree-merged-tag"
            className="shrink-0 rounded bg-success-surface px-1 py-px font-sans text-[10px] font-medium text-success-surface-fg @max-[480px]/conversation:hidden"
          >
            {formatMsg(locale, 'worktree.statusMerged')}
          </span>
        )}
        {wt?.setup_status === 'running' && <span className="size-1.5 shrink-0 animate-pulse rounded-full bg-warning" />}
        {wt?.setup_status === 'failed' && <span className="size-1.5 shrink-0 rounded-full bg-destructive" />}
        <ChevronDown className="size-3 shrink-0 text-foreground-subtlest dark:opacity-80 @max-[480px]/conversation:hidden" />
      </button>

      {open && (
        <div
          ref={menuPanelRef}
          data-testid="session-worktree-menu"
          role="menu"
          aria-label={branchLabel}
          onKeyDown={onMenuKeyDown}
          className="fixed z-50 w-64 max-w-[calc(100vw-1rem)] overflow-y-auto overscroll-contain rounded-xl border border-border-hover bg-popover p-1.5 text-ui-xs font-[450] shadow-lg dark:border-border dark:font-normal"
        >
          <div className="border-b border-border-hover px-2 py-1.5 dark:border-border/60">
            <div className="flex items-center justify-between gap-1 font-mono font-medium text-foreground">
              <span className="truncate">{branchLabel}</span>
              {wt?.pr_url && (
                <a
                  href={wt.pr_url}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex shrink-0 items-center gap-0.5 text-primary hover:underline"
                >
                  <GitPullRequest className="size-3" />
                  <span>#{wt.pr_number}</span>
                  <ExternalLink className="size-2.5" />
                </a>
              )}
            </div>
            {wt?.base_ref && (
              <div className="mt-0.5 text-[11px] text-foreground-subtlest">
                {formatMsg(locale, 'worktree.fromBase', { base: wt.base_ref })} ·{' '}
                {formatMsg(locale, 'worktree.aheadBehind', { ahead: wt.ahead_count || 0, behind: wt.behind_count || 0 })}
              </div>
            )}
          </div>

          {feedback && (
            <div
              className={`mx-1 my-1 rounded-md px-2 py-1 text-[11px] ${
                feedback.ok ? 'bg-success/10 text-success' : 'bg-destructive/10 text-destructive'
              }`}
            >
              {feedback.text}
            </div>
          )}

          <div className="mt-1 space-y-0.5">
            <button
              type="button"
              disabled={busy}
              onClick={() => {
                setOpen(false);
                if (wt) {
                  void openRightTab('review').then(() => loadWorktreeDiff(wt.id, 'branch_vs_base'));
                }
              }}
              className="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-foreground hover:bg-hover"
            >
              <GitBranch className="size-3.5 text-foreground-subtle" />
              <span>{formatMsg(locale, 'worktree.openDiff')}</span>
            </button>

            {wt && wt.branch_mode === 'detached' && (
              <button
                type="button"
                disabled={busy}
                onClick={async () => {
                  setBusy(true);
                  await materializeWorktreeBranch(wt.id);
                  setBusy(false);
                }}
                className="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-foreground hover:bg-hover"
              >
                <GitBranch className="size-3.5 text-primary" />
                <span>{formatMsg(locale, 'worktree.materializeBranch')}</span>
              </button>
            )}

            <button
              type="button"
              disabled={busy || !wt}
              onClick={async () => {
                if (!wt) return;
                setBusy(true);
                try {
                  const res = await syncWorktreeBase(wt.id, { strategy: 'rebase', fetch: true });
                  notify(res.ok, res.ok ? formatMsg(locale, 'worktree.syncSuccess', { base: wt.base_ref || 'base' }) : res.output || '');
                } catch (err) {
                  notify(false, formatMsg(locale, 'worktree.actionFailed', { error: err instanceof Error ? err.message : String(err) }));
                } finally {
                  setBusy(false);
                }
              }}
              className="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-foreground hover:bg-hover"
            >
              <RefreshCw className="size-3.5 text-foreground-subtle" />
              <span>{formatMsg(locale, 'worktree.syncRebase')}</span>
            </button>

            <button
              type="button"
              disabled={busy || !wt}
              onClick={async () => {
                if (!wt) return;
                setBusy(true);
                try {
                  const res = await applyWorktree(wt.id, { scope: 'all' });
                  notify(
                    res.ok,
                    res.ok
                      ? formatMsg(locale, 'worktree.applySuccess', { count: res.applied_files })
                      : formatMsg(locale, 'worktree.applyConflict', { message: res.message || '' }),
                  );
                } catch (err) {
                  notify(false, formatMsg(locale, 'worktree.actionFailed', { error: err instanceof Error ? err.message : String(err) }));
                } finally {
                  setBusy(false);
                }
              }}
              className="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-foreground hover:bg-hover"
            >
              <ArrowLeftRight className="size-3.5 text-foreground-subtle" />
              <span>{formatMsg(locale, 'worktree.apply')}</span>
            </button>

            <button
              type="button"
              disabled={busy || !wt}
              onClick={async () => {
                if (!wt) return;
                setBusy(true);
                try {
                  const res = await mergeWorktree(wt.id, { strategy: 'squash', auto_commit: true });
                  notify(
                    res.ok,
                    res.ok
                      ? formatMsg(locale, 'worktree.mergeSuccess', { branch: res.target_branch, commit: res.merge_commit || '' })
                      : res.output || '',
                  );
                } catch (err) {
                  notify(false, formatMsg(locale, 'worktree.actionFailed', { error: err instanceof Error ? err.message : String(err) }));
                } finally {
                  setBusy(false);
                }
              }}
              className="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-foreground hover:bg-hover"
            >
              <GitMerge className="size-3.5 text-foreground-subtle" />
              <span>{formatMsg(locale, 'worktree.mergeSquash')}</span>
            </button>

            <button
              type="button"
              disabled={busy || !wt}
              onClick={async () => {
                if (!wt) return;
                setBusy(true);
                try {
                  const res = await createWorktreePR(wt.id, { title: sess.title || wt.name });
                  if (res.pr_url) {
                    notify(true, formatMsg(locale, 'worktree.prCreated', { url: res.pr_url }));
                  } else if (res.compare_url) {
                    notify(true, formatMsg(locale, 'worktree.prCompareFallback'));
                    window.open(res.compare_url, '_blank', 'noopener,noreferrer');
                  } else {
                    const p = await pushWorktree(wt.id, { set_upstream: true });
                    notify(true, formatMsg(locale, 'worktree.pushSuccess', { branch: p.branch_name }));
                  }
                } catch (err) {
                  notify(false, formatMsg(locale, 'worktree.actionFailed', { error: err instanceof Error ? err.message : String(err) }));
                } finally {
                  setBusy(false);
                }
              }}
              className="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-foreground hover:bg-hover"
            >
              <Upload className="size-3.5 text-foreground-subtle" />
              <span>{formatMsg(locale, 'worktree.createPR')}</span>
            </button>

            <div className="my-1 border-t border-border-hover dark:border-border/60" />

            <button
              type="button"
              data-testid="session-handoff-to-local-btn"
              disabled={busy}
              title={acpSession ? formatMsg(locale, 'worktree.acpHandoffToLocalHint') : undefined}
              onClick={async () => {
                setBusy(true);
                try {
                  const res = await handoffSession(sess.id, {
                    direction: 'to_local',
                    remove_after: false,
                    preserve_session: acpSession || undefined,
                  });
                  if (res.ok) {
                    setOpen(false);
                  } else {
                    notify(false, res.message || '');
                  }
                } catch (err) {
                  notify(false, formatMsg(locale, 'worktree.actionFailed', { error: err instanceof Error ? err.message : String(err) }));
                } finally {
                  setBusy(false);
                }
              }}
              className="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-foreground hover:bg-hover"
            >
              <Home className="size-3.5 text-foreground-subtle" />
              <span>
                {acpSession
                  ? formatMsg(locale, 'worktree.acpHandoffToLocalBtn')
                  : formatMsg(locale, 'worktree.handoffToLocal')}
              </span>
            </button>

            {wt && (
              <>
                <button
                  type="button"
                  onClick={() => {
                    void navigator.clipboard?.writeText(wt.worktree_path);
                    notify(true, formatMsg(locale, 'worktree.copiedPath'));
                  }}
                  className="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-foreground hover:bg-hover"
                >
                  <Copy className="size-3.5 text-foreground-subtle" />
                  <span>{formatMsg(locale, 'worktree.copyPath')}</span>
                </button>

                <button
                  type="button"
                  onClick={() =>
                    void updateWorktreeMeta(wt.id, {
                      keep_policy: wt.keep_policy === 'pinned' ? 'auto' : 'pinned',
                    })
                  }
                  className="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-foreground hover:bg-hover"
                >
                  {wt.keep_policy === 'pinned' ? (
                    <PinOff className="size-3.5 text-primary" />
                  ) : (
                    <Pin className="size-3.5 text-foreground-subtle" />
                  )}
                  <span>
                    {wt.keep_policy === 'pinned' ? formatMsg(locale, 'worktree.unpin') : formatMsg(locale, 'worktree.pin')}
                  </span>
                </button>

                {wt.setup_status === 'failed' && (
                  <button
                    type="button"
                    onClick={() => void retryWorktreeSetup(wt.id)}
                    className="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-warning hover:bg-hover"
                  >
                    <RefreshCw className="size-3.5" />
                    <span>{formatMsg(locale, 'worktree.setupRetry')}</span>
                  </button>
                )}

                <button
                  type="button"
                  disabled={busy}
                  onClick={async () => {
                    setBusy(true);
                    const res = await removeWorktree(wt.id, { deleteBranch: true });
                    if (res.conflict) {
                      const forceRes = await removeWorktree(wt.id, { force: true, deleteBranch: true });
                      if (!forceRes.ok) notify(false, forceRes.error || '');
                      else setOpen(false);
                    } else if (!res.ok) {
                      notify(false, res.error || '');
                    } else {
                      setOpen(false);
                    }
                    setBusy(false);
                  }}
                  className="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-destructive hover:bg-destructive/10"
                >
                  <Trash2 className="size-3.5" />
                  <span>{formatMsg(locale, 'worktree.delete')}</span>
                </button>
              </>
            )}
          </div>
        </div>
      )}
    </div>
  );
}

/**
 * Compact [Local | Worktree] selector shown in the draft (new conversation) composer.
 */
export function WorktreeDraftBar() {
  const locale = useNexStore((s) => s.locale);
  const activeSessionId = useNexStore((s) => s.activeSessionId);
  const selectedRunnerId = useNexStore((s) => s.selectedRunnerId);
  const selectedRunnerOnline = useNexStore(
    (s) => s.runners.find((r) => r.id === s.selectedRunnerId)?.status === 'online',
  );
  const selectedWorkspacePath = useNexStore((s) => s.selectedWorkspacePath);
  const worktrees = useNexStore((s) => s.worktrees);
  const draftWorktreeMode = useNexStore((s) => s.draftWorktreeMode);
  const draftWorktreeId = useNexStore((s) => s.draftWorktreeId);
  const draftWorktreeName = useNexStore((s) => s.draftWorktreeName);
  const draftWorktreeBaseRef = useNexStore((s) => s.draftWorktreeBaseRef);
  const draftWorktreeBranchMode = useNexStore((s) => s.draftWorktreeBranchMode);
  const draftWorktreeCarryDirty = useNexStore((s) => s.draftWorktreeCarryDirty);
  const setDraftWorktreeConfig = useNexStore((s) => s.setDraftWorktreeConfig);
  const loadWorktreeRefs = useNexStore((s) => s.loadWorktreeRefs);

  const [refs, setRefs] = useState<RepoRefsInfo | null>(null);

  useEffect(() => {
    if (activeSessionId || !selectedRunnerId || !selectedRunnerOnline || !selectedWorkspacePath) {
      setRefs(null);
      return;
    }
    let cancelled = false;
    void loadWorktreeRefs(selectedRunnerId, selectedWorkspacePath).then((r) => {
      if (!cancelled) {
        setRefs(r);
        if (r?.recommended_base && !useNexStore.getState().draftWorktreeBaseRef) {
          setDraftWorktreeConfig({ draftWorktreeBaseRef: r.recommended_base });
        }
      }
    });
    return () => {
      cancelled = true;
    };
  }, [activeSessionId, selectedRunnerId, selectedRunnerOnline, selectedWorkspacePath, loadWorktreeRefs, setDraftWorktreeConfig]);

  const existingForRepo = useMemo(() => {
    const repoRoot = refs?.repo_root_path || selectedWorkspacePath;
    return worktrees.filter(
      (w) =>
        w.status !== 'removed' &&
        w.runner_id === selectedRunnerId &&
        (w.repo_root_path === repoRoot || w.id === draftWorktreeId || w.worktree_path === selectedWorkspacePath),
    );
  }, [worktrees, selectedRunnerId, refs?.repo_root_path, selectedWorkspacePath, draftWorktreeId]);

  const baseChoices = useMemo(() => {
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
    (refs?.remote_branches || []).slice(0, 12).forEach(add);
    return out;
  }, [refs]);

  if (activeSessionId || (!refs?.is_git_repo && draftWorktreeMode !== 'worktree')) {
    return null;
  }

  return (
    <>
      {/* Inline segmented Local | Worktree pill inside the draft workspace header strip */}
      <div
        data-testid="worktree-draft-bar"
        className="ml-auto inline-flex shrink-0 items-center rounded-full bg-black/[0.045] p-0.5 text-ui-xs dark:bg-white/[0.07]"
      >
        <button
          type="button"
          data-testid="worktree-mode-local"
          onClick={() => setDraftWorktreeConfig({ draftWorktreeMode: 'local', draftWorktreeId: '' })}
          className={`inline-flex h-6 items-center gap-1 rounded-full px-2.5 text-ui-xs transition-all ${
            draftWorktreeMode === 'local'
              ? 'bg-background font-medium text-foreground shadow-2xs'
              : 'text-foreground-subtle hover:text-foreground'
          }`}
        >
          <Home className="size-3" />
          <span>{formatMsg(locale, 'worktree.local')}</span>
        </button>
        <button
          type="button"
          data-testid="worktree-mode-isolated"
          onClick={() => setDraftWorktreeConfig({ draftWorktreeMode: 'worktree' })}
          className={`inline-flex h-6 items-center gap-1 rounded-full px-2.5 text-ui-xs transition-all ${
            draftWorktreeMode === 'worktree'
              ? 'bg-violet-500/15 font-semibold text-violet-700 shadow-2xs ring-1 ring-violet-500/30 dark:bg-violet-400/22 dark:text-violet-200 dark:ring-violet-400/35'
              : 'text-foreground-subtle hover:text-foreground'
          }`}
        >
          <GitBranch className="size-3" />
          <span>{formatMsg(locale, 'worktree.isolated')}</span>
        </button>
      </div>

      {/* Expanded inline options row inside the same composer header shell when Worktree is active */}
      {draftWorktreeMode === 'worktree' && (
        <div
          data-testid="worktree-draft-options"
          className="flex w-full flex-wrap items-center gap-1.5 border-t border-violet-500/15 pt-1.5 text-ui-xs dark:border-violet-400/20"
        >
          {existingForRepo.length > 0 && (
            <div className="inline-flex h-6 items-center gap-1 rounded-full border border-violet-500/25 bg-card px-2 text-foreground shadow-2xs dark:border-violet-400/25">
              <GitBranch className="size-3 shrink-0 text-violet-600 dark:text-violet-300" />
              <select
                data-testid="worktree-draft-attach-select"
                value={draftWorktreeId}
                onChange={(e) => setDraftWorktreeConfig({ draftWorktreeId: e.target.value })}
                className="h-full max-w-[155px] bg-transparent pr-1 text-ui-xs text-foreground outline-none"
              >
                <option value="">+ {formatMsg(locale, 'worktree.createNew')}</option>
                {existingForRepo.map((w) => (
                  <option key={w.id} value={w.id}>
                    {w.branch_name || w.name}
                  </option>
                ))}
              </select>
            </div>
          )}

          {!draftWorktreeId && (
            <>
              <div className="inline-flex h-6 items-center gap-1.5 rounded-full border border-border bg-card px-2.5 text-foreground shadow-2xs focus-within:border-violet-500/50">
                <Tag className="size-3 shrink-0 text-violet-600/80 dark:text-violet-300/80" />
                <input
                  type="text"
                  data-testid="worktree-draft-name-input"
                  value={draftWorktreeName}
                  onChange={(e) => setDraftWorktreeConfig({ draftWorktreeName: e.target.value })}
                  placeholder={formatMsg(locale, 'worktree.namePlaceholder')}
                  className="h-full w-36 bg-transparent text-ui-xs text-foreground placeholder-foreground-subtlest outline-none"
                />
              </div>
              {baseChoices.length > 0 && (
                <div className="inline-flex h-6 items-center gap-1 rounded-full border border-border bg-card px-2 text-foreground shadow-2xs">
                  <GitCommitHorizontal className="size-3 shrink-0 text-foreground-subtlest" />
                  <select
                    data-testid="worktree-draft-base-select"
                    value={draftWorktreeBaseRef}
                    onChange={(e) => setDraftWorktreeConfig({ draftWorktreeBaseRef: e.target.value })}
                    className="h-full max-w-[145px] bg-transparent pr-1 font-mono text-ui-xs text-foreground outline-none"
                  >
                    {baseChoices.map((b) => (
                      <option key={b} value={b}>
                        {b}
                      </option>
                    ))}
                  </select>
                </div>
              )}
              <select
                value={draftWorktreeBranchMode}
                onChange={(e) =>
                  setDraftWorktreeConfig({ draftWorktreeBranchMode: e.target.value as 'branch' | 'detached' | '' })
                }
                className="h-6 rounded-full border border-border bg-card px-2.5 text-ui-xs text-foreground shadow-2xs"
              >
                <option value="">{formatMsg(locale, 'worktree.branchModeBranch')}</option>
                <option value="detached">{formatMsg(locale, 'worktree.branchModeDetached')}</option>
              </select>
              <label className="inline-flex cursor-pointer items-center gap-1 px-1 text-foreground-subtle hover:text-foreground">
                <input
                  type="checkbox"
                  checked={draftWorktreeCarryDirty}
                  onChange={(e) => setDraftWorktreeConfig({ draftWorktreeCarryDirty: e.target.checked })}
                  className="rounded border-border accent-violet-600"
                />
                <span>{formatMsg(locale, 'worktree.carryDirty')}</span>
              </label>
            </>
          )}
        </div>
      )}
    </>
  );
}
