import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it } from 'vitest';
import { App } from '../App';
import { ConversationStatusPanel } from '../features/ConversationStatusPanel';
import { emptyStreamState } from '../core/reducer';
import { useNexStore } from '../core/store';
import type { SessionRecord } from '../core/types';

afterEach(() => {
  cleanup();
  useNexStore.setState({
    activeSessionId: '',
    sessions: [],
    streams: {},
    gitSummary: null,
    selectedWorkspacePath: '',
  });
});

function mkSession(id: string, workspacePath: string): SessionRecord {
  const now = Date.now();
  return {
    id,
    runner_id: 'run_1',
    depth: 0,
    title: id,
    workspace_path: workspacePath,
    agent_profile_slug: 'main',
    model_id: 'm1',
    provider_id: 'p1',
    thinking_effort: '',
    permission_mode: 'interactive',
    status: 'running',
    latest_context_tokens: 0,
    context_window_limit: 200000,
    created_at: now,
    updated_at: now,
    last_active_at: now,
  };
}

describe('ConversationStatusPanel per-session isolation', () => {
  it('isolates expand/collapse mode per conversation and does not falsely auto-expand on git change across session switches', () => {
    const sidA = 'sess_status_a';
    const sidB = 'sess_status_b';

    const streamA = {
      ...emptyStreamState(),
      running: true,
      todos: [
        { id: '1', content: 'Task A1', status: 'completed' as const },
        { id: '2', content: 'Task A2', status: 'in_progress' as const },
      ],
    };
    const streamB = {
      ...emptyStreamState(),
      running: true,
      todos: [
        { id: '1', content: 'Task B1', status: 'in_progress' as const },
      ],
    };

    useNexStore.setState({
      serverConnectRequired: false,
      authEnabled: false,
      authenticated: true,
      locale: 'zh-CN',
      mainView: 'workspace',
      activeSessionId: sidA,
      selectedRunnerId: 'run_1',
      selectedWorkspacePath: '/tmp/ws-a',
      sessions: [mkSession(sidA, '/tmp/ws-a'), mkSession(sidB, '/tmp/ws-b')],
      streams: { [sidA]: streamA, [sidB]: streamB },
      gitSummary: { is_git_repo: true, branch: 'main', changed_files: 0, additions: 0, deletions: 0 },
    });

    const { rerender } = render(<App />);

    // Session A starts in 'auto'
    expect(screen.getByTestId('conversation-status-panel').getAttribute('data-display-mode')).toBe('auto');

    // Manually collapse Session A to 'mini'
    fireEvent.click(screen.getByTestId('status-panel-collapse'));
    expect(screen.getByTestId('conversation-status-panel').getAttribute('data-display-mode')).toBe('mini');

    // Switch to Session B -> must stay independent ('auto'), NOT inherit Session A's 'mini'
    useNexStore.setState({
      activeSessionId: sidB,
      selectedWorkspacePath: '/tmp/ws-b',
      gitSummary: { is_git_repo: true, branch: 'feat-b', changed_files: 2, additions: 20, deletions: 5 },
    });
    rerender(<App />);
    expect(screen.getByTestId('conversation-status-panel').getAttribute('data-display-mode')).toBe('auto');

    // Collapse Session B to 'mini' as well
    fireEvent.click(screen.getByTestId('status-panel-collapse'));
    expect(screen.getByTestId('conversation-status-panel').getAttribute('data-display-mode')).toBe('mini');

    // Switch to Session A (0 changes) then back to Session B (25 changes) ->
    // switching sessions must NOT falsely trigger auto-expand on Session B!
    useNexStore.setState({
      activeSessionId: sidA,
      selectedWorkspacePath: '/tmp/ws-a',
      gitSummary: { is_git_repo: true, branch: 'main', changed_files: 0, additions: 0, deletions: 0 },
    });
    rerender(<App />);
    expect(screen.getByTestId('conversation-status-panel').getAttribute('data-display-mode')).toBe('mini');

    useNexStore.setState({
      activeSessionId: sidB,
      selectedWorkspacePath: '/tmp/ws-b',
      gitSummary: { is_git_repo: true, branch: 'feat-b', changed_files: 2, additions: 20, deletions: 5 },
    });
    rerender(<App />);
    expect(screen.getByTestId('conversation-status-panel').getAttribute('data-display-mode')).toBe('mini');

    // New changes within the same session must respect manual collapse too.
    useNexStore.setState({
      gitSummary: { is_git_repo: true, branch: 'feat-b', changed_files: 3, additions: 35, deletions: 5 },
    });
    rerender(<App />);
    expect(screen.getByTestId('conversation-status-panel').getAttribute('data-display-mode')).toBe('mini');

    // Session A is still untouched ('mini')
    useNexStore.setState({
      activeSessionId: sidA,
      selectedWorkspacePath: '/tmp/ws-a',
      gitSummary: { is_git_repo: true, branch: 'main', changed_files: 0, additions: 0, deletions: 0 },
    });
    rerender(<App />);
    expect(screen.getByTestId('conversation-status-panel').getAttribute('data-display-mode')).toBe('mini');
  });

  it('keeps unfinished progress expanded and collapses on completion even with Git changes', () => {
    const sid = 'sess_status_finish';

    useNexStore.setState({
      serverConnectRequired: false,
      authEnabled: false,
      authenticated: true,
      locale: 'zh-CN',
      mainView: 'workspace',
      activeSessionId: sid,
      selectedRunnerId: 'run_1',
      selectedWorkspacePath: '/tmp/ws-clean',
      sessions: [mkSession(sid, '/tmp/ws-clean')],
      streams: {
        [sid]: {
          ...emptyStreamState(),
          running: true,
          todos: [
            { content: 'Step 1', status: 'completed' as const },
            { content: 'Step 2', status: 'in_progress' as const },
          ],
        },
      },
      gitSummary: { is_git_repo: true, branch: 'main', changed_files: 0, additions: 0, deletions: 0 },
      bottomTerminals: [],
      rightTabs: [],
    });

    const { rerender } = render(<App />);

    expect(screen.getByTestId('conversation-status-panel').getAttribute('data-state')).toBe('expanded');

    // Ending the response must not hide pending work.
    useNexStore.setState({
      streams: {
        [sid]: {
          ...emptyStreamState(),
          running: false,
          todos: [
            { content: 'Step 1', status: 'completed' as const },
            { content: 'Step 2', status: 'pending' as const },
          ],
        },
      },
    });
    rerender(<App />);

    const panel = screen.getByTestId('conversation-status-panel');
    expect(panel.getAttribute('data-state')).toBe('expanded');
    expect(screen.getByTestId('status-panel-mini').textContent).not.toContain('+0');
    useNexStore.setState({
      gitSummary: { is_git_repo: true, branch: 'main', changed_files: 1, additions: 42, deletions: 3 },
      streams: { [sid]: { ...emptyStreamState(), running: true,
        todos: [{ content: 'Step 1', status: 'completed' }, { content: 'Step 2', status: 'completed' }],
      } },
    });
    rerender(<App />);
    expect(panel.getAttribute('data-state')).toBe('collapsed');

    // Manual expand after completion still works
    fireEvent.click(screen.getByTestId('status-panel-mini'));
    expect(panel.getAttribute('data-state')).toBe('expanded');
  });

  it('automatically shows active work at any width and allows explicit dismissal', () => {
    const sid = 'sess_float';
    useNexStore.setState({
      activeSessionId: sid,
      streams: { [sid]: { ...emptyStreamState(), backgroundTasks: [
        { task_id: 'bg1', kind: 'local_agent', status: 'running', title: 'Review', started_at: 1234 },
      ] } },
    });
    const { rerender } = render(<ConversationStatusPanel canDock={false} />);
    const panel = screen.getByTestId('conversation-status-panel');
    const trigger = screen.getByTestId('status-panel-mini');
    expect(panel.dataset.state).toBe('expanded');
    rerender(<ConversationStatusPanel canDock />);
    expect(panel.dataset.state).toBe('expanded');
    rerender(<ConversationStatusPanel canDock={false} />);
    fireEvent.mouseDown(document.body);
    expect(panel.dataset.state).toBe('expanded');
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(panel.dataset.state).toBe('collapsed');
    fireEvent.click(trigger);
    expect(panel.dataset.state).toBe('expanded');
    fireEvent.mouseDown(document.body);
    expect(panel.dataset.state).toBe('collapsed');
  });

  it('auto-expands a floating plan or open terminal and clears manual overrides across work cycles', () => {
    const sid = 'sess_plan';
    const progress = (completed: number) => ({
      [sid]: { ...emptyStreamState(), todos: ['A', 'B', 'C', 'D'].map((content, i) => ({
        content, status: i < completed ? 'completed' as const : 'pending' as const,
      })) },
    });
    useNexStore.setState({
      activeSessionId: sid, streams: progress(2), bottomTerminals: [], rightTabs: [],
      gitSummary: { is_git_repo: true, branch: 'main', changed_files: 1, additions: 1408, deletions: 6 },
    });
    render(<ConversationStatusPanel canDock={false} />);
    const panel = screen.getByTestId('conversation-status-panel');
    const update = (patch: Partial<ReturnType<typeof useNexStore.getState>>) => {
      act(() => useNexStore.setState(patch));
    };
    expect(panel.dataset.state).toBe('expanded');
    fireEvent.click(screen.getByTestId('status-panel-collapse'));
    update({ streams: progress(3) });
    expect(panel.dataset.state).toBe('collapsed');
    update({ streams: progress(4) });
    expect(panel.dataset.displayMode).toBe('auto');
    expect(panel.dataset.state).toBe('collapsed');
    update({ bottomTerminals: [{ id: 'term', ptyId: 'pty', runnerId: 'runner', title: 'bash', createdAt: Date.now() }] });
    expect(panel.dataset.state).toBe('expanded');
    update({ streams: progress(2) });
    update({ streams: progress(4) });
    expect(panel.dataset.state).toBe('expanded');
    update({ bottomTerminals: [] });
    expect(panel.dataset.state).toBe('collapsed');
    update({ streams: progress(2) });
    expect(panel.dataset.state).toBe('expanded');
    update({ streams: progress(4) });
    expect(panel.dataset.state).toBe('collapsed');
  });

  it('stays expanded when a terminal remains active after the run ends, then collapses once the terminal closes', () => {
    const sid = 'sess_status_term';

    useNexStore.setState({
      serverConnectRequired: false,
      authEnabled: false,
      authenticated: true,
      locale: 'zh-CN',
      mainView: 'workspace',
      activeSessionId: sid,
      selectedRunnerId: 'run_1',
      selectedWorkspacePath: '/tmp/ws-term',
      sessions: [mkSession(sid, '/tmp/ws-term')],
      streams: {
        [sid]: {
          ...emptyStreamState(),
          running: false,
          todos: [{ content: 'Done', status: 'completed' as const }],
        },
      },
      gitSummary: { is_git_repo: true, branch: 'main', changed_files: 0, additions: 0, deletions: 0 },
      bottomTerminals: [{ id: 'term_1', ptyId: 'pty_1', runnerId: 'run_1', title: 'bash', createdAt: Date.now() }],
      rightTabs: [],
    });

    const { rerender } = render(<App />);
    expect(screen.getByTestId('conversation-status-panel').getAttribute('data-state')).toBe('expanded');

    expect(screen.getByText('后台运行 1 个')).toBeTruthy();
    expect(screen.getByText(/^已运行 /)).toBeTruthy();

    // Close terminal -> nothing running anymore -> collapses cleanly
    useNexStore.setState({ bottomTerminals: [] });
    rerender(<App />);
    expect(screen.getByTestId('conversation-status-panel').getAttribute('data-state')).toBe('collapsed');
  });
});
