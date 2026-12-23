import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { useNexStore } from '../core/store';
import { ProjectSidebar } from '../features/ProjectSidebar';
import { SettingsWorktreesSection } from '../features/SettingsWorktrees';
import type { SessionRecord, WorktreeRecord, WorktreeSettings } from '../core/types';

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('Worktree Option C UI & Settings', () => {
  it('groups worktree sessions under parent project_path, shows branch pill, and drills into WorktreeDrillDown', async () => {
    const wt: WorktreeRecord = {
      id: 'wt_auth1234',
      runner_id: 'run_m4',
      repo_root_path: '/Users/dev/Nex-v3',
      worktree_path: '/Users/dev/.nex/worktrees/nex-v3-12345678/wt_auth1234',
      name: 'feat-auth',
      branch_mode: 'branch',
      branch_name: 'nex/feat-auth',
      base_ref: 'origin/main',
      origin: 'user',
      status: 'ready',
      keep_policy: 'auto',
      setup_status: 'ok',
      changed_files: 3,
      additions: 42,
      deletions: 8,
      ahead_count: 1,
      behind_count: 0,
      session_count: 1,
      created_at: Date.now(),
      updated_at: Date.now(),
      last_used_at: Date.now(),
    };

    const localSess: SessionRecord = {
      id: 'sess_local',
      runner_id: 'run_m4',
      depth: 0,
      title: 'Fix runner auth',
      workspace_path: '/Users/dev/Nex-v3',
      agent_profile_slug: 'main',
      model_id: 'm1',
      provider_id: 'p1',
      permission_mode: 'interactive',
      status: 'idle',
      latest_context_tokens: 0,
      context_window_limit: 128000,
      created_at: Date.now() - 60000,
      updated_at: Date.now() - 60000,
      last_active_at: Date.now() - 60000,
    };

    const wtSess: SessionRecord = {
      id: 'sess_wt',
      runner_id: 'run_m4',
      depth: 0,
      title: 'Refactor auth middleware',
      workspace_path: wt.worktree_path,
      worktree_id: wt.id,
      project_path: '/Users/dev/Nex-v3',
      agent_profile_slug: 'main',
      model_id: 'm1',
      provider_id: 'p1',
      permission_mode: 'interactive',
      status: 'idle',
      latest_context_tokens: 0,
      context_window_limit: 128000,
      created_at: Date.now(),
      updated_at: Date.now(),
      last_active_at: Date.now(),
    };

    useNexStore.setState({
      locale: 'en-US',
      mainView: 'workspace',
      activeSessionId: 'sess_wt',
      runners: [
        {
          id: 'run_m4',
          name: 'M4',
          hostname: 'm4',
          os: 'darwin',
          arch: 'arm64',
          shell: 'zsh',
          version: '1.0',
          tags: [],
          status: 'online',
          last_seen_at: Date.now(),
          synced_config_rev: 1,
          workspace_default: '/Users/dev/Nex-v3',
        },
      ],
      sessions: [wtSess, localSess],
      worktrees: [wt],
      loadWorktrees: vi.fn().mockResolvedValue([wt]),
      loadWorktreeRefs: vi.fn().mockResolvedValue({
        is_git_repo: true,
        repo_root_path: '/Users/dev/Nex-v3',
        recommended_base: 'origin/main',
        local_branches: ['main'],
        remote_branches: ['origin/main'],
      }),
    });

    render(<ProjectSidebar />);

    // Both sessions must stay under the single parent project group `/Users/dev/Nex-v3`
    expect(screen.getByTestId('project-group-run_m4::/Users/dev/Nex-v3')).toBeTruthy();
    expect(screen.queryByTestId(`project-group-run_m4::${wt.worktree_path}`)).toBeNull();

    // Worktree session shows inline branch pill
    const badge = screen.getByTestId('session-worktree-badge-sess_wt');
    expect(badge.textContent).toContain('nex/feat-auth');
    expect(badge.textContent).toContain('+42');

    // Project row shows [⎇ 1] trigger button; clicking opens WorktreeDrillDown
    const wtBtn = screen.getByTestId('project-worktrees-btn-run_m4::/Users/dev/Nex-v3');
    expect(wtBtn.textContent).toContain('1');
    fireEvent.click(wtBtn);

    await waitFor(() => {
      expect(screen.getByTestId('worktree-drilldown')).toBeTruthy();
      expect(screen.getByTestId('worktree-card-wt_auth1234')).toBeTruthy();
    });

    // Clicking Back returns to the flat project list
    fireEvent.click(screen.getByTestId('worktree-drilldown-back'));
    expect(screen.queryByTestId('worktree-drilldown')).toBeNull();
    expect(screen.getByTestId('project-group-run_m4::/Users/dev/Nex-v3')).toBeTruthy();
  });

  it('loads and saves WorktreeSettings in SettingsWorktreesSection', async () => {
    const initial: WorktreeSettings = {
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
    const saveMock = vi.fn().mockImplementation(async (next: WorktreeSettings) => next);
    useNexStore.setState({
      locale: 'en-US',
      runners: [],
      worktrees: [],
      loadWorktreeSettings: vi.fn().mockResolvedValue(initial),
      saveWorktreeSettings: saveMock,
      loadWorktrees: vi.fn().mockResolvedValue([]),
    });

    const onFlash = vi.fn();
    render(<SettingsWorktreesSection onFlash={onFlash} />);

    const branchSelect = await screen.findByTestId('wt-settings-branch-mode');
    fireEvent.change(branchSelect, { target: { value: 'detached' } });

    await waitFor(() => {
      expect(saveMock).toHaveBeenCalledWith(expect.objectContaining({ default_branch_mode: 'detached' }));
      expect(onFlash).toHaveBeenCalled();
    });
  });
});
