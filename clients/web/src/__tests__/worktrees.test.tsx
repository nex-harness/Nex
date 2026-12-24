import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { useNexStore } from '../core/store';
import { ProjectSidebar } from '../features/ProjectSidebar';
import { SettingsWorktreesSection } from '../features/SettingsWorktrees';
import { WorktreeHeaderControl } from '../features/WorktreeControls';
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

  it('creates a worktree and opens a new ACP draft session when moving an ACP session to Worktree without mutating the original session', async () => {
    const repoPath = '/Users/dev/Nex-v3';
    const createdWT: WorktreeRecord = {
      id: 'wt_acp_new1',
      runner_id: 'run_m4',
      repo_root_path: repoPath,
      worktree_path: '/Users/dev/.nex/worktrees/nex-v3/wt_acp_new1',
      name: 'wt-acp-new1',
      branch_mode: 'branch',
      branch_name: 'nex/wt_acp_new1',
      base_ref: 'main',
      origin: 'user',
      status: 'ready',
      keep_policy: 'auto',
      setup_status: 'ok',
      changed_files: 0,
      additions: 0,
      deletions: 0,
      ahead_count: 0,
      behind_count: 0,
      session_count: 0,
      created_at: Date.now(),
      updated_at: Date.now(),
      last_used_at: Date.now(),
    };
    const acpSess: SessionRecord = {
      id: 'sess_acp_orig',
      runner_id: 'run_m4',
      depth: 0,
      title: 'Magpie local chat',
      workspace_path: repoPath,
      project_path: repoPath,
      agent_profile_slug: 'main',
      model_id: 'Gemini Neon (High)',
      provider_id: 'acp:agy',
      thinking_effort: 'high',
      permission_mode: 'interactive',
      acp_mode: 'full_access',
      status: 'idle',
      latest_context_tokens: 0,
      context_window_limit: 200000,
      created_at: Date.now(),
      updated_at: Date.now(),
      last_active_at: Date.now(),
    };

    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({
        ok: true,
        direction: 'to_worktree',
        workspace_path: createdWT.worktree_path,
        project_path: repoPath,
        worktree_id: createdWT.id,
        worktree: createdWT,
        session_preserved: true,
      }),
    });
    vi.stubGlobal('fetch', fetchMock);

    useNexStore.setState({
      locale: 'en-US',
      mainView: 'workspace',
      activeSessionId: acpSess.id,
      selectedRunnerId: 'run_m4',
      selectedWorkspacePath: repoPath,
      selectedProviderId: 'acp:agy',
      selectedModelId: 'Gemini Neon (High)',
      acpMode: 'full_access',
      composerText: '',
      composerSessionRefs: {},
      notificationToasts: [],
      acpAgents: [
        {
          runner_id: 'run_m4',
          agent_id: 'agy',
          enabled: true,
          tools: ['sessions', 'questions'],
          probe: {
            name: 'Antigravity',
            version: '1.0',
            protocol_version: 1,
            auth_methods: [],
            installed: true,
            authenticated: true,
            image: true,
            audio: false,
            http: true,
            resume: true,
            load: true,
            models: [{ value: 'Gemini Neon (High)', name: 'Gemini Neon (High)' }],
            efforts: [],
            modes: [],
          },
        },
      ],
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
          workspace_default: repoPath,
        },
      ],
      sessions: [acpSess],
      worktrees: [],
      gitSummary: {
        is_git_repo: true,
        branch: 'main',
        changed_files: 1,
        additions: 5,
        deletions: 0,
        files: [],
      },
      refreshGitSummary: vi.fn().mockResolvedValue(undefined),
    });

    render(<WorktreeHeaderControl sessionId={acpSess.id} />);

    fireEvent.click(screen.getByTestId('session-move-to-worktree-btn'));

    await waitFor(() => {
      expect(useNexStore.getState().activeSessionId).toBe('');
    });

    // Verify preserve_session=true was sent to backend
    const [, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(JSON.parse(String(init.body))).toMatchObject({
      direction: 'to_worktree',
      carry_dirty: true,
      preserve_session: true,
    });

    const st = useNexStore.getState();
    // Original ACP session stays untouched on local repoPath
    const origAfter = st.sessions.find((s) => s.id === acpSess.id);
    expect(origAfter?.workspace_path).toBe(repoPath);
    expect(origAfter?.worktree_id || '').toBe('');

    // New draft is pre-configured with the created worktree and same ACP backend/model/mode
    expect(st.draftWorktreeMode).toBe('worktree');
    expect(st.draftWorktreeId).toBe(createdWT.id);
    expect(st.selectedWorkspacePath).toBe(createdWT.worktree_path);
    expect(st.selectedProviderId).toBe('acp:agy');
    expect(st.selectedModelId).toBe('Gemini Neon (High)');
    expect(st.acpMode).toBe('full_access');

    // Draft composer pre-fills clickable reference to original session since `sessions` tool is enabled
    expect(st.composerText).toContain('#Magpie local chat');
    expect(Object.values(st.composerSessionRefs)).toContain(acpSess.id);

    // User gets an explicit toast notification
    expect(st.notificationToasts.length).toBeGreaterThan(0);
  });

  it('opens a new Local ACP draft when handing off a Worktree ACP session to Local while preserving the Worktree session', async () => {
    const repoPath = '/Users/dev/Nex-v3';
    const wt: WorktreeRecord = {
      id: 'wt_acp_existing',
      runner_id: 'run_m4',
      repo_root_path: repoPath,
      worktree_path: '/Users/dev/.nex/worktrees/nex-v3/wt_acp_existing',
      name: 'wt-acp-existing',
      branch_mode: 'branch',
      branch_name: 'nex/wt_acp_existing',
      base_ref: 'main',
      origin: 'user',
      status: 'ready',
      keep_policy: 'auto',
      setup_status: 'ok',
      changed_files: 0,
      additions: 0,
      deletions: 0,
      ahead_count: 1,
      behind_count: 0,
      session_count: 1,
      created_at: Date.now(),
      updated_at: Date.now(),
      last_used_at: Date.now(),
    };
    const acpWtSess: SessionRecord = {
      id: 'sess_acp_wt_orig',
      runner_id: 'run_m4',
      depth: 0,
      title: 'ACP WT Work',
      workspace_path: wt.worktree_path,
      worktree_id: wt.id,
      project_path: repoPath,
      agent_profile_slug: 'main',
      model_id: 'default',
      provider_id: 'acp:claude',
      permission_mode: 'interactive',
      acp_mode: 'acceptEdits',
      status: 'idle',
      latest_context_tokens: 0,
      context_window_limit: 200000,
      created_at: Date.now(),
      updated_at: Date.now(),
      last_active_at: Date.now(),
    };

    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({
        ok: true,
        direction: 'to_local',
        workspace_path: repoPath,
        project_path: repoPath,
        worktree_id: '',
        session_preserved: true,
      }),
    });
    vi.stubGlobal('fetch', fetchMock);

    useNexStore.setState({
      locale: 'en-US',
      mainView: 'workspace',
      activeSessionId: acpWtSess.id,
      selectedRunnerId: 'run_m4',
      selectedWorkspacePath: wt.worktree_path,
      selectedProviderId: 'acp:claude',
      selectedModelId: 'default',
      acpMode: 'acceptEdits',
      composerText: '',
      composerSessionRefs: {},
      notificationToasts: [],
      acpAgents: [],
      sessions: [acpWtSess],
      worktrees: [wt],
      refreshGitSummary: vi.fn().mockResolvedValue(undefined),
    });

    render(<WorktreeHeaderControl sessionId={acpWtSess.id} />);

    fireEvent.click(screen.getByTestId('session-worktree-pill'));
    fireEvent.click(screen.getByTestId('session-handoff-to-local-btn'));

    await waitFor(() => {
      expect(useNexStore.getState().activeSessionId).toBe('');
    });

    const st = useNexStore.getState();
    const origAfter = st.sessions.find((s) => s.id === acpWtSess.id);
    expect(origAfter?.worktree_id).toBe(wt.id);
    expect(origAfter?.workspace_path).toBe(wt.worktree_path);
    expect(st.draftWorktreeMode).toBe('local');
    expect(st.draftWorktreeId).toBe('');
    expect(st.selectedWorkspacePath).toBe(repoPath);
    expect(st.selectedProviderId).toBe('acp:claude');
    expect(st.acpMode).toBe('acceptEdits');
  });

  it('shows Merged status instead of diff stats for clean merged worktrees, and shows diffs again when dirty', () => {
    const repoPath = '/Users/dev/Nex-v3';
    const mergedClean: WorktreeRecord = {
      id: 'wt_merged_clean',
      runner_id: 'run_m4',
      repo_root_path: repoPath,
      worktree_path: '/Users/dev/.nex/worktrees/nex-v3/wt_merged_clean',
      name: 'memory',
      branch_mode: 'branch',
      branch_name: 'nex/memory',
      base_ref: 'origin/main',
      origin: 'user',
      status: 'merged',
      keep_policy: 'auto',
      setup_status: 'ok',
      changed_files: 0,
      additions: 28,
      deletions: 14,
      ahead_count: 0,
      behind_count: 0,
      session_count: 1,
      created_at: Date.now(),
      updated_at: Date.now(),
      last_used_at: Date.now(),
    };
    const mergedDirty: WorktreeRecord = {
      ...mergedClean,
      id: 'wt_merged_dirty',
      worktree_path: '/Users/dev/.nex/worktrees/nex-v3/wt_merged_dirty',
      branch_name: 'nex/memory-v2',
      changed_files: 2,
      additions: 5,
      deletions: 1,
    };

    const sessClean: SessionRecord = {
      id: 'sess_clean_merged',
      runner_id: 'run_m4',
      depth: 0,
      title: 'Merged memory fix',
      workspace_path: mergedClean.worktree_path,
      worktree_id: mergedClean.id,
      project_path: repoPath,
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
    const sessDirty: SessionRecord = {
      ...sessClean,
      id: 'sess_dirty_merged',
      title: 'Follow-up edits',
      workspace_path: mergedDirty.worktree_path,
      worktree_id: mergedDirty.id,
    };

    useNexStore.setState({
      locale: 'en-US',
      mainView: 'workspace',
      activeSessionId: sessClean.id,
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
          workspace_default: repoPath,
        },
      ],
      sessions: [sessClean, sessDirty],
      worktrees: [mergedClean, mergedDirty],
    });

    render(
      <>
        <ProjectSidebar />
        <WorktreeHeaderControl sessionId={sessClean.id} />
      </>,
    );

    const cleanBadge = screen.getByTestId('session-worktree-badge-sess_clean_merged');
    expect(cleanBadge.textContent).toContain('nex/memory');
    expect(cleanBadge.textContent).toContain('Merged');
    expect(cleanBadge.textContent).not.toContain('+28');
    expect(cleanBadge.textContent).not.toContain('-14');

    const dirtyBadge = screen.getByTestId('session-worktree-badge-sess_dirty_merged');
    expect(dirtyBadge.textContent).toContain('nex/memory-v2');
    expect(dirtyBadge.textContent).toContain('+5');
    expect(dirtyBadge.textContent).toContain('-1');

    expect(screen.getByTestId('session-worktree-merged-tag').textContent).toContain('Merged');
  });
});
