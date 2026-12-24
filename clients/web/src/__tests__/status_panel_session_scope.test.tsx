import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it } from 'vitest';
import { App } from '../App';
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

    // Genuine new git changes WITHIN Session B DO auto-expand Session B back to 'auto'
    useNexStore.setState({
      gitSummary: { is_git_repo: true, branch: 'feat-b', changed_files: 3, additions: 35, deletions: 5 },
    });
    rerender(<App />);
    expect(screen.getByTestId('conversation-status-panel').getAttribute('data-display-mode')).toBe('auto');

    // Session A is still untouched ('mini')
    useNexStore.setState({
      activeSessionId: sidA,
      selectedWorkspacePath: '/tmp/ws-a',
      gitSummary: { is_git_repo: true, branch: 'main', changed_files: 0, additions: 0, deletions: 0 },
    });
    rerender(<App />);
    expect(screen.getByTestId('conversation-status-panel').getAttribute('data-display-mode')).toBe('mini');
  });
});
