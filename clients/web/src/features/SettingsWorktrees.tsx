import { GitBranch, Pin, PinOff, RefreshCw, Sparkles, Trash2 } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useNexStore } from '../core/store';
import { WorktreeSettings } from '../core/types';
import { formatMsg } from '../i18n/messages';
import { SettingsGroupCard, SettingsRow, settingsInputClass, settingsMonoInputClass, settingsSelectClass, Toggle } from './SettingsPage';

const DEFAULT_WT_SETTINGS: WorktreeSettings = {
  enabled: true,
  base_dir: '',
  default_base_ref_mode: 'remote_head',
  default_branch_mode: 'branch',
  branch_prefix: 'nex/',
  copy_ignored_files: true,
  global_include_patterns: [],
  run_setup_hooks: true,
  setup_timeout_sec: 180,
  auto_cleanup_clean_on_exit: true,
  auto_gc_enabled: true,
  gc_max_count_per_runner: 25,
  gc_idle_hours: 168,
  gc_interval_hours: 6,
};

export function SettingsWorktreesSection({ onFlash }: { onFlash: (msg: string) => void }) {
  const locale = useNexStore((s) => s.locale);
  const runners = useNexStore((s) => s.runners);
  const worktrees = useNexStore((s) => s.worktrees);
  const loadWorktreeSettings = useNexStore((s) => s.loadWorktreeSettings);
  const saveWorktreeSettings = useNexStore((s) => s.saveWorktreeSettings);
  const loadWorktrees = useNexStore((s) => s.loadWorktrees);
  const pruneWorktrees = useNexStore((s) => s.pruneWorktrees);
  const removeWorktree = useNexStore((s) => s.removeWorktree);
  const updateWorktreeMeta = useNexStore((s) => s.updateWorktreeMeta);

  const [cfg, setCfg] = useState<WorktreeSettings>(DEFAULT_WT_SETTINGS);
  const [includesText, setIncludesText] = useState('');
  const [saving, setSaving] = useState(false);
  const [refreshing, setRefreshing] = useState(false);

  useEffect(() => {
    void loadWorktreeSettings().then((loaded) => {
      if (loaded) {
        setCfg(loaded);
        setIncludesText((loaded.global_include_patterns || []).join('\n'));
      }
    });
    void loadWorktrees();
  }, [loadWorktreeSettings, loadWorktrees]);

  const persist = async (next: WorktreeSettings) => {
    setCfg(next);
    setSaving(true);
    try {
      const saved = await saveWorktreeSettings(next);
      if (saved) setCfg(saved);
      onFlash(formatMsg(locale, 'worktree.settings.saved'));
    } finally {
      setSaving(false);
    }
  };

  const runnerName = (id: string) => runners.find((r) => r.id === id)?.name || id;

  return (
    <div data-testid="settings-worktrees-section" className="space-y-6">
      <SettingsGroupCard>
        <SettingsRow
          label={formatMsg(locale, 'worktree.settings.enabled')}
          description={formatMsg(locale, 'worktree.settings.enabledDesc')}
        >
          <Toggle
            checked={cfg.enabled}
            onChange={(v) => void persist({ ...cfg, enabled: v })}
            testId="wt-settings-enabled"
          />
        </SettingsRow>

        <SettingsRow
          label={formatMsg(locale, 'worktree.settings.baseDir')}
          description={formatMsg(locale, 'worktree.settings.baseDirDesc')}
        >
          <input
            type="text"
            value={cfg.base_dir || ''}
            onChange={(e) => setCfg((c) => ({ ...c, base_dir: e.target.value }))}
            onBlur={() => void persist(cfg)}
            placeholder="~/.nex/worktrees"
            className={settingsMonoInputClass}
          />
        </SettingsRow>

        <SettingsRow
          label={formatMsg(locale, 'worktree.settings.defaultBaseRefMode')}
          description={formatMsg(locale, 'worktree.settings.defaultBaseRefModeDesc')}
        >
          <select
            data-testid="wt-settings-base-ref-mode"
            value={cfg.default_base_ref_mode}
            onChange={(e) =>
              void persist({ ...cfg, default_base_ref_mode: e.target.value as 'remote_head' | 'local_head' })
            }
            className={settingsSelectClass}
          >
            <option value="remote_head">{formatMsg(locale, 'worktree.settings.baseRemoteHead')}</option>
            <option value="local_head">{formatMsg(locale, 'worktree.settings.baseLocalHead')}</option>
          </select>
        </SettingsRow>

        <SettingsRow
          label={formatMsg(locale, 'worktree.settings.defaultBranchMode')}
          description={formatMsg(locale, 'worktree.settings.defaultBranchModeDesc')}
        >
          <select
            data-testid="wt-settings-branch-mode"
            value={cfg.default_branch_mode}
            onChange={(e) =>
              void persist({ ...cfg, default_branch_mode: e.target.value as 'branch' | 'detached' })
            }
            className={settingsSelectClass}
          >
            <option value="branch">{formatMsg(locale, 'worktree.branchModeBranch')}</option>
            <option value="detached">{formatMsg(locale, 'worktree.branchModeDetached')}</option>
          </select>
        </SettingsRow>

        <SettingsRow
          label={formatMsg(locale, 'worktree.settings.branchPrefix')}
          description={formatMsg(locale, 'worktree.settings.branchPrefixDesc')}
        >
          <input
            type="text"
            value={cfg.branch_prefix}
            onChange={(e) => setCfg((c) => ({ ...c, branch_prefix: e.target.value }))}
            onBlur={() => void persist(cfg)}
            placeholder="nex/"
            className={settingsMonoInputClass}
          />
        </SettingsRow>
      </SettingsGroupCard>

      <SettingsGroupCard>
        <SettingsRow
          label={formatMsg(locale, 'worktree.settings.copyIgnored')}
          description={formatMsg(locale, 'worktree.settings.copyIgnoredDesc')}
        >
          <Toggle
            checked={cfg.copy_ignored_files}
            onChange={(v) => void persist({ ...cfg, copy_ignored_files: v })}
          />
        </SettingsRow>

        <SettingsRow
          label={formatMsg(locale, 'worktree.settings.globalIncludes')}
          description={formatMsg(locale, 'worktree.settings.globalIncludesDesc')}
        >
          <textarea
            rows={3}
            value={includesText}
            onChange={(e) => setIncludesText(e.target.value)}
            onBlur={() => {
              const patterns = includesText
                .split('\n')
                .map((s) => s.trim())
                .filter(Boolean);
              void persist({ ...cfg, global_include_patterns: patterns });
            }}
            placeholder={'.env.local\nconfig/*.local.json'}
            className="w-full rounded-lg border border-border bg-input px-3 py-2 font-mono text-ui-sm text-foreground placeholder-foreground-subtlest"
          />
        </SettingsRow>

        <SettingsRow
          label={formatMsg(locale, 'worktree.settings.runSetupHooks')}
          description={formatMsg(locale, 'worktree.settings.runSetupHooksDesc')}
        >
          <Toggle
            checked={cfg.run_setup_hooks}
            onChange={(v) => void persist({ ...cfg, run_setup_hooks: v })}
          />
        </SettingsRow>

        <SettingsRow label={formatMsg(locale, 'worktree.settings.setupTimeout')}>
          <input
            type="number"
            min={10}
            max={1800}
            value={cfg.setup_timeout_sec}
            onChange={(e) => setCfg((c) => ({ ...c, setup_timeout_sec: Number(e.target.value) || 180 }))}
            onBlur={() => void persist(cfg)}
            className={settingsInputClass}
          />
        </SettingsRow>
      </SettingsGroupCard>

      <SettingsGroupCard>
        <SettingsRow
          label={formatMsg(locale, 'worktree.settings.autoCleanup')}
          description={formatMsg(locale, 'worktree.settings.autoCleanupDesc')}
        >
          <Toggle
            checked={cfg.auto_cleanup_clean_on_exit}
            onChange={(v) => void persist({ ...cfg, auto_cleanup_clean_on_exit: v })}
          />
        </SettingsRow>

        <SettingsRow
          label={formatMsg(locale, 'worktree.settings.autoGC')}
          description={formatMsg(locale, 'worktree.settings.autoGCDesc')}
        >
          <Toggle
            checked={cfg.auto_gc_enabled}
            onChange={(v) => void persist({ ...cfg, auto_gc_enabled: v })}
          />
        </SettingsRow>

        <SettingsRow label={formatMsg(locale, 'worktree.settings.gcMaxCount')}>
          <input
            type="number"
            min={1}
            max={500}
            value={cfg.gc_max_count_per_runner}
            onChange={(e) => setCfg((c) => ({ ...c, gc_max_count_per_runner: Number(e.target.value) || 25 }))}
            onBlur={() => void persist(cfg)}
            className={settingsInputClass}
          />
        </SettingsRow>

        <SettingsRow label={formatMsg(locale, 'worktree.settings.gcIdleHours')}>
          <input
            type="number"
            min={1}
            max={8760}
            value={cfg.gc_idle_hours}
            onChange={(e) => setCfg((c) => ({ ...c, gc_idle_hours: Number(e.target.value) || 168 }))}
            onBlur={() => void persist(cfg)}
            className={settingsInputClass}
          />
        </SettingsRow>

        <SettingsRow label={formatMsg(locale, 'worktree.settings.gcIntervalHours')}>
          <input
            type="number"
            min={1}
            max={168}
            value={cfg.gc_interval_hours}
            onChange={(e) => setCfg((c) => ({ ...c, gc_interval_hours: Number(e.target.value) || 6 }))}
            onBlur={() => void persist(cfg)}
            className={settingsInputClass}
          />
        </SettingsRow>
      </SettingsGroupCard>

      {/* Cross-Runner Active Worktrees Overview */}
      <div className="rounded-2xl border border-border bg-card">
        <div className="flex items-center justify-between border-b border-border px-5 py-3.5">
          <div className="flex items-center gap-2 text-ui-base font-medium text-foreground">
            <GitBranch className="size-4 text-primary" />
            <span>{formatMsg(locale, 'worktree.settings.managedListTitle')}</span>
            <span className="rounded-full bg-tag px-2 py-0.5 text-ui-xs text-foreground-subtle">
              {worktrees.filter((w) => w.status !== 'removed').length}
            </span>
          </div>
          <button
            type="button"
            disabled={refreshing || saving}
            onClick={async () => {
              setRefreshing(true);
              await loadWorktrees();
              setRefreshing(false);
            }}
            className="inline-flex h-7 items-center gap-1.5 rounded-lg border border-border px-2.5 text-ui-xs text-foreground-subtle hover:bg-hover hover:text-foreground"
          >
            <RefreshCw className={`size-3.5 ${refreshing ? 'animate-spin' : ''}`} />
            <span>{formatMsg(locale, 'worktree.refresh')}</span>
          </button>
        </div>

        <div className="divide-y divide-border">
          {worktrees.filter((w) => w.status !== 'removed').length === 0 ? (
            <div className="px-5 py-6 text-center text-ui-sm text-foreground-subtlest">
              {formatMsg(locale, 'worktree.settings.managedListEmpty')}
            </div>
          ) : (
            worktrees
              .filter((w) => w.status !== 'removed')
              .map((wt) => (
                <div key={wt.id} className="flex items-center justify-between gap-3 px-5 py-3 text-ui-sm">
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2">
                      <span className="font-mono font-medium text-foreground">
                        {wt.branch_name || formatMsg(locale, 'worktree.detached')}
                      </span>
                      <span className="rounded bg-tag px-1.5 py-0.5 text-ui-xs text-foreground-subtle">
                        {runnerName(wt.runner_id)}
                      </span>
                      <span className="font-mono text-ui-xs text-success">+{wt.additions}</span>
                      <span className="font-mono text-ui-xs text-destructive">-{wt.deletions}</span>
                    </div>
                    <div className="mt-0.5 truncate font-mono text-ui-xs text-foreground-subtlest">
                      {wt.worktree_path}
                    </div>
                  </div>

                  <div className="flex shrink-0 items-center gap-1.5">
                    <button
                      type="button"
                      title={wt.keep_policy === 'pinned' ? formatMsg(locale, 'worktree.unpin') : formatMsg(locale, 'worktree.pin')}
                      onClick={() =>
                        void updateWorktreeMeta(wt.id, {
                          keep_policy: wt.keep_policy === 'pinned' ? 'auto' : 'pinned',
                        })
                      }
                      className={`flex size-7 items-center justify-center rounded-lg border border-border hover:bg-hover ${
                        wt.keep_policy === 'pinned' ? 'text-primary' : 'text-foreground-subtle'
                      }`}
                    >
                      {wt.keep_policy === 'pinned' ? <PinOff className="size-3.5" /> : <Pin className="size-3.5" />}
                    </button>
                    <button
                      type="button"
                      title={formatMsg(locale, 'worktree.pruneBtn')}
                      onClick={async () => {
                        const res = await pruneWorktrees(wt.runner_id, wt.repo_root_path, 'merged');
                        onFlash(formatMsg(locale, 'worktree.prunedMsg', { count: res?.removed_ids?.length || 0 }));
                      }}
                      className="flex size-7 items-center justify-center rounded-lg border border-border text-foreground-subtle hover:bg-hover hover:text-foreground"
                    >
                      <Sparkles className="size-3.5" />
                    </button>
                    <button
                      type="button"
                      title={formatMsg(locale, 'worktree.delete')}
                      onClick={async () => {
                        const res = await removeWorktree(wt.id, { deleteBranch: true });
                        if (res.conflict) {
                          await removeWorktree(wt.id, { force: true, deleteBranch: true });
                        }
                      }}
                      className="flex size-7 items-center justify-center rounded-lg border border-border text-foreground-subtle hover:border-destructive/40 hover:bg-destructive/10 hover:text-destructive"
                    >
                      <Trash2 className="size-3.5" />
                    </button>
                  </div>
                </div>
              ))
          )}
        </div>
      </div>
    </div>
  );
}
