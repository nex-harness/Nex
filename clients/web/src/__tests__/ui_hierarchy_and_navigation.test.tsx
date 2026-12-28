import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { emptyStreamState } from '../core/reducer';
import { useNexStore } from '../core/store';
import type { RunnerRecord, SessionRecord, WorktreeRecord } from '../core/types';
import { CommandPaletteModal } from '../features/CommandPaletteModal';
import { ConversationPane } from '../features/ConversationPane';
import { ProjectSidebar } from '../features/ProjectSidebar';
import { SettingsPage } from '../features/SettingsPage';

const ORIG_START_NEW_SESSION = useNexStore.getState().startNewSession;
const ORIG_TOGGLE_PIN_SESSION = useNexStore.getState().togglePinSession;

function makeRunner(id: string, name: string): RunnerRecord {
  return {
    id,
    name,
    hostname: name.toLowerCase(),
    os: 'darwin',
    arch: 'arm64',
    shell: '/bin/zsh',
    tags: [],
    synced_config_rev: 1,
    status: 'online',
    workspace_default: `/Users/dev/${name}`,
    version: '0.16.0',
    last_seen_at: Date.now(),
  };
}

function makeSession(overrides: Partial<SessionRecord> & { id: string }): SessionRecord {
  const now = Date.now();
  return {
    runner_id: 'run_m4',
    depth: 0,
    title: overrides.id,
    workspace_path: '/Users/dev/Nex-v3',
    agent_profile_slug: 'main',
    model_id: 'm1',
    provider_id: 'p1',
    thinking_effort: '',
    permission_mode: 'interactive',
    status: 'idle',
    latest_context_tokens: 0,
    context_window_limit: 200000,
    created_at: now,
    updated_at: now,
    last_active_at: now,
    ...overrides,
  };
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  document.documentElement.removeAttribute('data-accent');
  try {
    window.localStorage.removeItem('nex.draft.quick_resume_collapsed.v1');
    window.localStorage.removeItem('nex.accent');
  } catch {
    // ignore
  }
  useNexStore.setState({
    sessions: [],
    runners: [],
    worktrees: [],
    streams: {},
    unreadSessionIds: {},
    activeSessionId: '',
    quickSearchOpen: false,
    pinnedSessionIds: {},
    startNewSession: ORIG_START_NEW_SESSION,
    togglePinSession: ORIG_TOGGLE_PIN_SESSION,
    preferences: {
      ...useNexStore.getState().preferences,
      accent_color: 'cobalt',
      pinned_projects: [],
    },
  });
});

describe('UI hierarchy, accent themes, and multi-dimensional navigation', () => {
  it('switches accent color in SettingsPage and persists accent_color preference', async () => {
    const putBodies: string[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes('/api/v1/preferences') && (init?.method || '').toUpperCase() === 'PUT') {
        putBodies.push(String(init?.body || ''));
      }
      return new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    });

    useNexStore.setState({
      locale: 'zh-CN',
      mainView: 'settings',
      settingsSection: 'appearance',
      preferences: { ...useNexStore.getState().preferences, accent_color: 'cobalt' },
    });

    render(<SettingsPage />);

    const emeraldBtn = screen.getByTestId('appearance-accent-emerald');
    fireEvent.click(emeraldBtn);

    await waitFor(() => {
      expect(document.documentElement.getAttribute('data-accent')).toBe('emerald');
      expect(useNexStore.getState().preferences.accent_color).toBe('emerald');
      expect(putBodies.some((b) => b.includes('"accent_color":"emerald"'))).toBe(true);
    });
  });

  it('pins projects to the top in ProjectSidebar and exposes Automations/Plugins in ModeRail', async () => {
    const putBodies: string[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes('/api/v1/preferences') && (init?.method || '').toUpperCase() === 'PUT') {
        putBodies.push(String(init?.body || ''));
      }
      return new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    });

    const now = Date.now();
    useNexStore.setState({
      locale: 'zh-CN',
      mainView: 'workspace',
      runners: [makeRunner('run_m4', 'M4'), makeRunner('run_hk', 'HK')],
      sessions: [
        makeSession({ id: 'sess_new', title: 'Recent Alpha', workspace_path: '/Users/dev/Alpha', last_active_at: now }),
        makeSession({
          id: 'sess_old',
          title: 'Older Beta',
          workspace_path: '/Users/dev/Beta',
          last_active_at: now - 3600_000,
        }),
      ],
      preferences: { ...useNexStore.getState().preferences, pinned_projects: [] },
    });

    render(<ProjectSidebar />);

    // ModeRail provides Automations and Plugins shortcuts
    expect(screen.getByTestId('rail-automations-btn')).toBeTruthy();
    expect(screen.getByTestId('rail-plugins-btn')).toBeTruthy();

    const group = screen.getByTestId('project-group-run_m4::/Users/dev/Alpha');
    const disclosure = group.querySelector<HTMLButtonElement>('button[aria-expanded]')!;
    expect(disclosure.getAttribute('aria-expanded')).toBe('true');
    expect(screen.getByText('Recent Alpha').closest('button')?.tabIndex).toBe(0);
    disclosure.focus();
    fireEvent.click(disclosure);
    expect(disclosure.getAttribute('aria-expanded')).toBe('false');
    fireEvent.click(disclosure);

    // Pin Beta so it moves above Alpha
    fireEvent.click(screen.getByTestId('project-pin-btn-run_m4::/Users/dev/Beta'));

    await waitFor(() => {
      expect(useNexStore.getState().preferences.pinned_projects).toContain('run_m4::/Users/dev/Beta');
      expect(putBodies.some((b) => b.includes('run_m4::/Users/dev/Beta'))).toBe(true);
    });

    const headers = screen.getAllByTestId(/^project-group-/);
    expect(headers[0].getAttribute('data-testid')).toBe('project-group-run_m4::/Users/dev/Beta');
  });

  it('filters CommandPaletteModal by Active and Worktree chips and surfaces matching Projects', () => {
    const startNewSpy = vi.fn();
    const wt: WorktreeRecord = {
      id: 'wt_ui',
      runner_id: 'run_m4',
      repo_root_path: '/Users/dev/Nex-v3',
      worktree_path: '/Users/dev/.wt/ui',
      name: 'ui',
      branch_mode: 'branch',
      branch_name: 'nex/ui-polish',
      base_ref: 'origin/main',
      origin: 'user',
      status: 'ready',
      keep_policy: 'auto',
      setup_status: 'ok',
      changed_files: 2,
      additions: 12,
      deletions: 3,
      ahead_count: 0,
      behind_count: 0,
      session_count: 1,
      created_at: Date.now(),
      updated_at: Date.now(),
      last_used_at: Date.now(),
    };

    useNexStore.setState({
      locale: 'zh-CN',
      quickSearchOpen: true,
      selectedRunnerId: 'run_m4',
      selectedWorkspacePath: '/Users/dev/Nex-v3',
      runners: [makeRunner('run_m4', 'M4')],
      worktrees: [wt],
      sessions: [
        makeSession({ id: 'sess_idle', title: 'Idle Chat', workspace_path: '/Users/dev/Nex-v3' }),
        makeSession({
          id: 'sess_wt_run',
          title: 'UI Redesign',
          workspace_path: '/Users/dev/Nex-v3',
          worktree_id: 'wt_ui',
          status: 'running',
        }),
      ],
      streams: {
        sess_wt_run: { ...emptyStreamState(), running: true },
      },
      startNewSession: startNewSpy,
    });

    render(<CommandPaletteModal />);

    // Filter to Active -> only running session remains
    fireEvent.click(screen.getByTestId('palette-filter-active'));
    expect(screen.getByTestId('palette-item-sess-sess_wt_run')).toBeTruthy();
    expect(screen.queryByTestId('palette-item-sess-sess_idle')).toBeNull();

    // Filter to Worktree -> only worktree session remains
    fireEvent.click(screen.getByTestId('palette-filter-worktree'));
    expect(screen.getByTestId('palette-item-sess-sess_wt_run')).toBeTruthy();
    expect(screen.queryByTestId('palette-item-sess-sess_idle')).toBeNull();

    // Back to All + search project name -> Surfaces matching project quick-jump
    fireEvent.click(screen.getByTestId('palette-filter-all'));
    fireEvent.change(screen.getByTestId('command-palette-input'), { target: { value: 'Nex-v3' } });
    const projItem = screen.getByTestId('palette-item-proj-run_m4::/Users/dev/Nex-v3');
    fireEvent.click(projItem);
    expect(startNewSpy).toHaveBeenCalledWith('run_m4', '/Users/dev/Nex-v3');
  });

  it('keeps draft view clean without duplicate running cards or starter chips and excludes worktree paths from workspace selection', () => {
    const now = Date.now();
    const wtPath = '/Users/tylinux/.nex-runner/data/worktrees/nex-v3-ff5dbe5a/wt_d806116c';
    const repoRoot = '/Users/tylinux/Developer/Projects/Nex-v3';
    const wt: WorktreeRecord = {
      id: 'wt_d806116c',
      runner_id: 'run_m4',
      repo_root_path: repoRoot,
      worktree_path: wtPath,
      name: 'memory',
      branch_mode: 'branch',
      branch_name: 'nex/memory',
      base_ref: 'origin/main',
      origin: 'user',
      status: 'ready',
      keep_policy: 'auto',
      setup_status: 'ok',
      changed_files: 0,
      additions: 0,
      deletions: 0,
      ahead_count: 0,
      behind_count: 0,
      session_count: 1,
      created_at: now,
      updated_at: now,
      last_used_at: now,
    };

    useNexStore.setState({
      locale: 'zh-CN',
      activeSessionId: 'sess_in_wt',
      selectedRunnerId: 'run_m4',
      selectedWorkspacePath: wtPath,
      recentWorkspaces: [
        { runnerId: 'run_m4', path: wtPath },
        { runnerId: 'run_m4', path: repoRoot },
      ],
      runners: [makeRunner('run_m4', 'M4')],
      worktrees: [wt],
      sessions: [
        makeSession({
          id: 'sess_in_wt',
          title: 'Working in worktree',
          workspace_path: wtPath,
          project_path: repoRoot,
          worktree_id: wt.id,
          status: 'running',
          last_active_at: now,
        }),
      ],
      streams: {
        sess_in_wt: { ...emptyStreamState(), running: true },
      },
    });

    // Starting a new task from inside a worktree session must resolve back to the canonical project repo
    useNexStore.getState().startNewSession();
    expect(useNexStore.getState().selectedWorkspacePath).toBe(repoRoot);

    render(<ConversationPane />);

    // No duplicate active/recent strip and no 4 starter chips
    expect(screen.queryByTestId('draft-quick-resume')).toBeNull();
    expect(screen.queryByText('周报总结')).toBeNull();
    expect(screen.queryByText('排查报错')).toBeNull();

    // Workspace selector shows parent repo, never wt_d806116c
    const projectBtn = screen.getByTestId('project-select-btn');
    expect(projectBtn.textContent).toContain('Nex-v3');
    expect(projectBtn.textContent).not.toContain('wt_d806116c');

    // Workspace dropdown excludes all worktree checkout paths
    fireEvent.click(projectBtn);
    const menu = screen.getByTestId('composer-project-menu');
    expect(menu.textContent).toContain('Nex-v3');
    expect(menu.textContent).not.toContain('wt_d806116c');
  });

  it('isolates one-line draft previews between regular and pinned rows', () => {
    useNexStore.setState({
      locale: 'zh-CN', mainView: 'workspace', activeSessionId: 'sess_regular',
      runners: [makeRunner('run_m4', 'M4')],
      pinnedSessionIds: { sess_pinned: true },
      sessions: [makeSession({ id: 'sess_regular' }), makeSession({ id: 'sess_pinned' })],
    });
    render(<ProjectSidebar />);
    const type = (text: string) => act(() => useNexStore.getState().setComposerText(text));
    const row = (id: string) => screen.getByTestId(`session-row-${id}`);
    const select = (activeSessionId: string) => act(() => useNexStore.setState({ activeSessionId }));
    type('第一行\n  第二行');
    expect(screen.queryByText('[草稿]')).toBeNull();
    select('sess_pinned');
    type('置顶草稿');
    expect(row('sess_regular').textContent).toContain('[草稿]第一行 第二行');
    expect(row('sess_pinned').textContent).not.toContain('[草稿]');
    select('sess_regular');
    expect(row('sess_regular').textContent).not.toContain('[草稿]');
    expect(row('sess_pinned').textContent).toContain('[草稿]置顶草稿');
    type('  \n ');
    select('sess_pinned');
    expect(screen.queryByText('[草稿]')).toBeNull();
    type('');
    select('sess_regular');
    type('');
    expect(screen.queryByText('[草稿]')).toBeNull();
  });

  it('keeps running indicator cleanly on left and floats unpin on the right for pinned running sessions', () => {
    const togglePinSpy = vi.fn();
    useNexStore.setState({
      locale: 'zh-CN',
      mainView: 'workspace',
      runners: [makeRunner('run_m4', 'M4')],
      pinnedSessionIds: { sess_pinned_run: true },
      sessions: [
        makeSession({
          id: 'sess_pinned_run',
          title: 'Pinned Running Session',
          status: 'running',
        }),
      ],
      streams: {
        sess_pinned_run: { ...emptyStreamState(), running: true },
      },
      togglePinSession: togglePinSpy,
    });

    render(<ProjectSidebar />);

    const row = screen.getByTestId('session-row-sess_pinned_run');
    const dot = screen.getByTestId('session-status-dot-sess_pinned_run');
    expect(row.textContent).toBe(row.querySelector('[title].truncate')?.textContent);
    expect(dot.getAttribute('data-status')).toBe('running');
    // Leading status container holds only the running dot (no overlapping Pin svg)
    expect(dot.parentElement?.querySelector('.lucide-pin')).toBeNull();

    // Unpin action lives in the right-side hover toolbar, aligned with normal pin action
    const unpinBtn = screen.getByTestId('session-unpin-sess_pinned_run');
    expect(row.contains(unpinBtn)).toBe(true);
    fireEvent.click(unpinBtn);
    expect(togglePinSpy).toHaveBeenCalledWith('sess_pinned_run');
  });
});
