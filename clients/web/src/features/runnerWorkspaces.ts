import type { RunnerRecord, SessionRecord, WorktreeRecord } from '../core/types';

export interface RunnerWorkspaceGroup {
  /** Runner ID, or '' for workspaces whose owning runner is unknown. */
  runnerId: string;
  runner?: RunnerRecord;
  paths: string[];
}

export function normalizeWorkspacePath(p?: string): string {
  return (p || '').trim().replace(/[\\/]+$/, '');
}

const MANAGED_WORKTREE_PATH_RE = /(?:^|[\\/])(?:worktrees[\\/][^\\/]+[\\/]|(?:\.nex(?:-runner)?[\\/].*[\\/]))wt_[a-zA-Z0-9_-]+$/i;

export function isManagedWorktreePathPattern(path?: string): boolean {
  const clean = normalizeWorkspacePath(path);
  return Boolean(clean && MANAGED_WORKTREE_PATH_RE.test(clean));
}

export function isWorktreeWorkspacePath(
  path: string | undefined,
  runnerId: string | undefined,
  opts?: {
    worktrees?: Array<Pick<WorktreeRecord, 'runner_id' | 'worktree_path' | 'repo_root_path'>>;
    sessions?: Array<Pick<SessionRecord, 'runner_id' | 'workspace_path' | 'project_path' | 'worktree_id'>>;
  },
): boolean {
  const clean = normalizeWorkspacePath(path);
  if (!clean) return false;
  if (isManagedWorktreePathPattern(clean)) return true;
  if (opts?.worktrees) {
    for (const wt of opts.worktrees) {
      if (runnerId && wt.runner_id && wt.runner_id !== runnerId) continue;
      if (normalizeWorkspacePath(wt.worktree_path) === clean) return true;
    }
  }
  if (opts?.sessions) {
    for (const s of opts.sessions) {
      if (!s.worktree_id) continue;
      if (runnerId && s.runner_id && s.runner_id !== runnerId) continue;
      const ws = normalizeWorkspacePath(s.workspace_path);
      const proj = normalizeWorkspacePath(s.project_path);
      if (ws === clean && (!proj || proj !== clean)) return true;
    }
  }
  return false;
}

/**
 * Resolves a workspace path to its canonical project repository path (never a worktree checkout).
 * Returns '' if the path is an orphaned/deleted managed worktree whose parent repo is unknown.
 */
export function resolveCanonicalProjectPath(
  rawPath: string | undefined,
  runnerId: string | undefined,
  opts?: {
    worktrees?: Array<Pick<WorktreeRecord, 'runner_id' | 'worktree_path' | 'repo_root_path'>>;
    sessions?: Array<Pick<SessionRecord, 'runner_id' | 'workspace_path' | 'project_path' | 'worktree_id'>>;
  },
): string {
  const clean = normalizeWorkspacePath(rawPath);
  if (!clean) return '';
  if (opts?.worktrees) {
    for (const wt of opts.worktrees) {
      if (runnerId && wt.runner_id && wt.runner_id !== runnerId) continue;
      if (normalizeWorkspacePath(wt.worktree_path) === clean) {
        const root = normalizeWorkspacePath(wt.repo_root_path);
        return root && !isManagedWorktreePathPattern(root) ? root : '';
      }
    }
  }
  if (opts?.sessions) {
    for (const s of opts.sessions) {
      if (!s.worktree_id) continue;
      if (runnerId && s.runner_id && s.runner_id !== runnerId) continue;
      if (normalizeWorkspacePath(s.workspace_path) === clean) {
        const proj = normalizeWorkspacePath(s.project_path);
        if (proj && proj !== clean && !isManagedWorktreePathPattern(proj)) return proj;
        return '';
      }
    }
  }
  if (isManagedWorktreePathPattern(clean)) return '';
  return clean;
}

/**
 * Groups known workspace paths by the runner they live on, so identical-looking paths on different
 * machines (e.g. /Users/me on two Macs, C:\Users\me on Windows) are shown under their owning runner.
 * Order: selected runner, then online, then offline runners, then workspaces with an unknown runner.
 */
export function groupWorkspacesByRunner(opts: {
  runners: RunnerRecord[];
  recentWorkspaces: Array<{ runnerId: string; path: string }>;
  sessions: Array<Pick<SessionRecord, 'runner_id' | 'workspace_path' | 'project_path' | 'worktree_id'>>;
  worktrees?: Array<Pick<WorktreeRecord, 'runner_id' | 'worktree_path' | 'repo_root_path'>>;
  selectedRunnerId?: string;
  selectedWorkspacePath?: string;
  extraPaths?: string[];
}): RunnerWorkspaceGroup[] {
  const byRunner = new Map<string, Set<string>>();
  const assigned = new Set<string>();
  const lookupOpts = { worktrees: opts.worktrees, sessions: opts.sessions };
  const add = (runnerId: string | undefined, path?: string) => {
    const clean = resolveCanonicalProjectPath(path, runnerId, lookupOpts);
    if (!clean) return;
    const rid = runnerId || '';
    if (!byRunner.has(rid)) byRunner.set(rid, new Set());
    byRunner.get(rid)!.add(clean);
    if (rid) assigned.add(clean);
  };

  add(opts.selectedRunnerId, opts.selectedWorkspacePath);
  for (const rw of opts.recentWorkspaces) add(rw.runnerId, rw.path);
  for (const s of opts.sessions) add(s.runner_id, s.project_path || s.workspace_path);
  for (const r of opts.runners) add(r.id, r.workspace_default);
  for (const p of opts.extraPaths || []) {
    const clean = resolveCanonicalProjectPath(p, undefined, lookupOpts);
    if (clean && !assigned.has(clean)) add('', clean);
  }
  // Paths later attributed to a runner should not also linger under "unknown runner".
  const unknown = byRunner.get('');
  if (unknown) {
    for (const p of Array.from(unknown)) if (assigned.has(p)) unknown.delete(p);
  }

  const runnerById = new Map(opts.runners.map((r) => [r.id, r]));
  const rank = (rid: string) => {
    if (!rid) return 3;
    if (rid === opts.selectedRunnerId) return 0;
    return runnerById.get(rid)?.status === 'online' ? 1 : 2;
  };
  return Array.from(byRunner.entries())
    .filter(([, paths]) => paths.size > 0)
    .map(([runnerId, paths]) => ({
      runnerId,
      runner: runnerById.get(runnerId),
      paths: Array.from(paths).sort((a, b) => a.localeCompare(b)),
    }))
    .sort((a, b) => {
      const d = rank(a.runnerId) - rank(b.runnerId);
      if (d !== 0) return d;
      const an = a.runner?.name || a.runnerId;
      const bn = b.runner?.name || b.runnerId;
      return an.localeCompare(bn);
    });
}

export function runnerDisplayName(runnerId: string, runner?: RunnerRecord): string {
  return runner?.name || runner?.hostname || runnerId;
}
