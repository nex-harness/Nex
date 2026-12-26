import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { App } from '../App';
import { useNexStore } from '../core/store';
import { WorktreeHeaderControl } from '../features/WorktreeControls';
import type { SessionRecord, WorktreeRecord } from '../core/types';

const originalInnerWidth = Object.getOwnPropertyDescriptor(window, 'innerWidth');
const originalInnerHeight = Object.getOwnPropertyDescriptor(window, 'innerHeight');

function setViewport(width: number, height: number) {
  Object.defineProperty(window, 'innerWidth', { configurable: true, writable: true, value: width });
  Object.defineProperty(window, 'innerHeight', { configurable: true, writable: true, value: height });
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  if (originalInnerWidth) Object.defineProperty(window, 'innerWidth', originalInnerWidth);
  if (originalInnerHeight) Object.defineProperty(window, 'innerHeight', originalInnerHeight);
  useNexStore.setState({
    bootstrap: vi.fn().mockResolvedValue(undefined),
    authEnabled: false,
    authenticated: true,
    serverConnectRequired: false,
    mainView: 'workspace',
    sidePaneVisible: false,
    sidePaneFullscreen: false,
    showBottomPanel: false,
    rightTabs: [],
    activeRightTabId: '',
    activeSessionId: '',
    streams: {},
    sessions: [],
    worktrees: [],
  });
});

const layoutSession: SessionRecord = {
  id: 'sess_layout',
  runner_id: 'run_1',
  depth: 0,
  title: 'Layout Test',
  workspace_path: '/tmp/ws',
  agent_profile_slug: 'main',
  model_id: 'm1',
  provider_id: 'p1',
  permission_mode: 'interactive',
  status: 'idle',
  latest_context_tokens: 0,
  context_window_limit: 128000,
  created_at: 1000,
  updated_at: 2000,
  last_active_at: 2000,
};

function seedLayoutSession() {
  useNexStore.setState({
    locale: 'en-US',
    mainView: 'workspace',
    authEnabled: false,
    authenticated: true,
    serverConnectRequired: false,
    bootstrap: vi.fn().mockResolvedValue(undefined),
    sidebarVisible: true,
    sidePaneVisible: false,
    rightTabs: [],
    activeRightTabId: '',
    activeSessionId: layoutSession.id,
    selectedRunnerId: 'run_1',
    selectedProviderId: 'p1',
    selectedModelId: 'm1',
    selectedWorkspacePath: '/tmp/ws',
    models: [
      {
        provider_id: 'p1',
        id: 'm1',
        display_name: 'Model Alpha',
        context_window: 128000,
        supports_vision: false,
        supports_reasoning: false,
      },
    ] as unknown as ReturnType<typeof useNexStore.getState>['models'],
    sessions: [layoutSession],
    streams: {
      [layoutSession.id]: {
        lastSeq: 1,
        running: false,
        items: [
          {
            id: 'usr_layout_1',
            seq: 1,
            role: 'user',
            text: 'Hello layout',
            thinking: '',
            toolCalls: [],
          },
        ],
        latestTelemetry: null,
        turnTelemetries: [],
        uiBadges: {},
        pendingApproval: null,
        pendingUIPrompt: null,
        todos: [],
        goals: [],
      },
    },
  });
}

describe('Responsive layout (batch UI-05/06/10)', () => {
  it.each([
    ['run_desktop_embedded', false, false],
    ['run_desktop_embedded', true, true],
    ['run_remote', false, true],
  ] as const)('shows the correct Runner label for %s, multi=%s', (id, multi, visible) => {
    setViewport(1440, 900);
    seedLayoutSession();
    const runner = {
      id, name: 'Local', hostname: 'dev', os: 'darwin', arch: 'arm64', shell: 'zsh', version: '1',
      status: 'online' as const, tags: [], last_seen_at: 1, synced_config_rev: 0, workspace_default: '/tmp/ws',
    };
    useNexStore.setState({
      selectedRunnerId: id,
      runners: multi ? [runner, { ...runner, id: 'remote', name: 'Remote' }] : [runner],
      sessions: [{ ...layoutSession, runner_id: id }],
    });
    render(<App />);
    expect(Boolean(screen.queryByTestId('header-runner-badge'))).toBe(visible);
    expect(Boolean(screen.queryByTestId(/^project-runner-badge-/))).toBe(visible);
    expect(Boolean(screen.queryByTestId(`sidebar-runner-pill-${id}`))).toBe(multi);
  });

  it('switches the right side pane to a fixed overlay on narrow desktop widths and restores docked layout when wide', () => {
    setViewport(1024, 768);
    seedLayoutSession();
    useNexStore.setState({ sidebarVisible: true, sidePaneVisible: true });
    const { rerender } = render(<App />);

    for (const width of [1024, 800]) {
      setViewport(width, 768);
      fireEvent(window, new Event('resize'));
      rerender(<App />);
      const pane = screen.getByTestId('side-pane-container');
      expect(pane.getAttribute('data-overlay')).toBe('true');
      expect(pane.className).toContain('fixed');
      expect(pane.className).toContain('right-0');
      expect(pane.className).not.toContain('relative h-full shrink-0');
    }

    setViewport(1440, 900);
    fireEvent(window, new Event('resize'));
    rerender(<App />);
    const widePane = screen.getByTestId('side-pane-container');
    expect(widePane.getAttribute('data-overlay')).toBe('false');
    expect(widePane.className).toContain('relative h-full shrink-0');
    expect((widePane as HTMLElement).style.width).toBe('520px');
  });

  it('keeps secondary header actions reachable through the overflow menu, closes it with Escape, and restores focus', () => {
    setViewport(390, 844);
    seedLayoutSession();
    useNexStore.setState({ sidebarVisible: false, sidePaneVisible: false });
    render(<App />);

    const overflowBtn = screen.getByTestId('header-overflow-btn');
    expect(overflowBtn.parentElement?.className).toContain('@max-[620px]/conversation:!block');
    expect(screen.getByTestId('header-help-btn').closest('div')?.className).not.toContain('!hidden');
    expect(screen.getByTestId('terminal-toggle').className).toContain('@max-[620px]/conversation:!hidden');
    expect(screen.queryByTestId('header-overflow-menu')).toBeNull();

    fireEvent.click(overflowBtn);
    expect(screen.getByTestId('header-overflow-menu')).toBeTruthy();
    expect(screen.getByTestId('header-overflow-terminal-toggle')).toBeTruthy();
    expect(screen.getByTestId('header-overflow-side-pane-toggle')).toBeTruthy();

    fireEvent.keyDown(document, { key: 'Escape' });
    expect(screen.queryByTestId('header-overflow-menu')).toBeNull();
    expect(document.activeElement).toBe(overflowBtn);

    fireEvent.click(overflowBtn);
    fireEvent.click(screen.getByTestId('header-overflow-side-pane-toggle'));
    expect(useNexStore.getState().sidePaneVisible).toBe(true);
    expect(screen.queryByTestId('header-overflow-menu')).toBeNull();
  });

  it('keeps permission, model and send controls in the composer with wrap-friendly compact classes', () => {
    setViewport(390, 844);
    seedLayoutSession();
    render(<App />);

    const toolbar = screen.getByTestId('composer-toolbar');
    expect(toolbar.className).toContain('flex-wrap');
    expect(screen.getByTestId('permission-mode-btn').textContent).toContain('Ask before changes');
    expect(screen.getByTestId('model-effort-btn').textContent).toContain('Model Alpha');
    expect(screen.getByTestId('send-btn')).toBeTruthy();
    expect(screen.getByTestId('model-effort-btn').className).toContain('@max-[560px]/conversation:max-w-[160px]');
  });

  it('clamps the branch menu inside short viewports, scrolls it, supports arrow navigation and closes on Escape with focus return', () => {
    setViewport(844, 350);
    const wt: WorktreeRecord = {
      id: 'wt_layout',
      runner_id: 'run_1',
      repo_root_path: '/Users/dev/Nex-v3',
      worktree_path: '/Users/dev/.nex/worktrees/nex-v3-1/wt_layout',
      name: 'layout',
      branch_mode: 'branch',
      branch_name: 'nex/wt_layout_branch',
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
      created_at: Date.now(),
      updated_at: Date.now(),
      last_used_at: Date.now(),
    };
    const sess: SessionRecord = {
      ...layoutSession,
      id: 'sess_wt_layout',
      workspace_path: wt.worktree_path,
      worktree_id: wt.id,
      project_path: wt.repo_root_path,
    };
    useNexStore.setState({
      locale: 'en-US',
      sessions: [sess],
      worktrees: [wt],
      runners: [],
    });

    render(<WorktreeHeaderControl sessionId={sess.id} />);
    const pill = screen.getByTestId('session-worktree-pill');
    expect(pill.className).toContain('@max-[480px]/conversation:px-1.5');
    expect(pill.getAttribute('title')).toBe('nex/wt_layout_branch');
    vi.spyOn(pill, 'getBoundingClientRect').mockReturnValue({
      x: 518,
      y: 10,
      left: 518,
      top: 10,
      right: 662,
      bottom: 38,
      width: 144,
      height: 28,
      toJSON: () => ({}),
    } as DOMRect);

    fireEvent.click(pill);
    const menu = screen.getByTestId('session-worktree-menu');
    expect(menu.className).toContain('overflow-y-auto');
    expect(menu.style.position).toBe('fixed');
    expect(menu.style.left).toBe('518px');
    expect(parseInt(menu.style.top, 10)).toBe(44);
    expect(parseInt(menu.style.maxHeight, 10)).toBe(298);
    expect(parseInt(menu.style.top, 10) + parseInt(menu.style.maxHeight, 10)).toBeLessThanOrEqual(342);

    const items = within(menu).getAllByRole('button') as HTMLElement[];
    expect(document.activeElement).toBe(items[0]);
    fireEvent.keyDown(menu, { key: 'ArrowDown' });
    expect(document.activeElement).toBe(items[1]);
    fireEvent.keyDown(menu, { key: 'End' });
    expect(document.activeElement).toBe(items[items.length - 1]);
    fireEvent.keyDown(menu, { key: 'Home' });
    expect(document.activeElement).toBe(items[0]);
    fireEvent.keyDown(menu, { key: 'Escape' });
    expect(screen.queryByTestId('session-worktree-menu')).toBeNull();
    expect(document.activeElement).toBe(pill);

    fireEvent.keyDown(pill, { key: 'ArrowDown' });
    expect(screen.getByTestId('session-worktree-menu')).toBeTruthy();
    expect(document.activeElement).toBe(within(screen.getByTestId('session-worktree-menu')).getAllByRole('button')[0]);
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(screen.queryByTestId('session-worktree-menu')).toBeNull();
    expect(document.activeElement).toBe(pill);
  });
});
