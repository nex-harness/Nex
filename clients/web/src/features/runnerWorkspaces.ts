import type { RunnerRecord, SessionRecord } from '../core/types';

export interface RunnerWorkspaceGroup {
  /** Runner ID, or '' for workspaces whose owning runner is unknown. */
  runnerId: string;
  runner?: RunnerRecord;
  paths: string[];
}

export function normalizeWorkspacePath(p?: string): string {
  return (p || '').trim().replace(/[\\/]+$/, '');
}

/**
 * Groups known workspace paths by the runner they live on, so identical-looking paths on different
 * machines (e.g. /Users/me on two Macs, C:\Users\me on Windows) are shown under their owning runner.
 * Order: selected runner, then online, then offline runners, then workspaces with an unknown runner.
 */
export function groupWorkspacesByRunner(opts: {
  runners: RunnerRecord[];
  recentWorkspaces: Array<{ runnerId: string; path: string }>;
  sessions: Array<Pick<SessionRecord, 'runner_id' | 'workspace_path'>>;
  selectedRunnerId?: string;
  selectedWorkspacePath?: string;
  extraPaths?: string[];
}): RunnerWorkspaceGroup[] {
  const byRunner = new Map<string, Set<string>>();
  const assigned = new Set<string>();
  const add = (runnerId: string | undefined, path?: string) => {
    const clean = normalizeWorkspacePath(path);
    if (!clean) return;
    const rid = runnerId || '';
    if (!byRunner.has(rid)) byRunner.set(rid, new Set());
    byRunner.get(rid)!.add(clean);
    if (rid) assigned.add(clean);
  };

  add(opts.selectedRunnerId, opts.selectedWorkspacePath);
  for (const rw of opts.recentWorkspaces) add(rw.runnerId, rw.path);
  for (const s of opts.sessions) add(s.runner_id, s.workspace_path);
  for (const r of opts.runners) add(r.id, r.workspace_default);
  for (const p of opts.extraPaths || []) {
    const clean = normalizeWorkspacePath(p);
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
