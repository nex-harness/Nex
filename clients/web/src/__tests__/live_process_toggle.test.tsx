import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { App } from '../App';
import { applySessionEvent, emptyStreamState } from '../core/reducer';
import { useNexStore } from '../core/store';
import { SettingsPage } from '../features/SettingsPage';

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

function buildRunningMultiStepStream(sid: string) {
  let stream = emptyStreamState();
  stream = applySessionEvent(stream, 'run_1', {
    session_id: sid,
    seq: 1,
    turn_idx: 1,
    event_type: 'message_end',
    payload: { message: { role: 'user', content: [{ type: 'text', text: 'Inspect and test' }] } },
  });
  stream = { ...stream, running: true };
  stream = applySessionEvent(stream, 'run_1', {
    session_id: sid,
    seq: 2,
    turn_idx: 1,
    event_type: 'message_end',
    created_at: 1000,
    payload: {
      message: {
        role: 'assistant',
        content: [
          { type: 'thinking', thinking: 'Completed earlier reasoning step.' },
          { type: 'tool_call', tool_call_id: 'tc_read_1', tool_name: 'read', arguments: { file_path: 'foo.ts' } },
        ],
      },
    },
  });
  stream = applySessionEvent(stream, 'run_1', {
    session_id: sid,
    seq: 3,
    turn_idx: 1,
    event_type: 'tool_execution_end',
    created_at: 1002,
    payload: { tool_call_id: 'tc_read_1', tool_name: 'read', tool_result: { output: 'ok', is_error: false } },
  });
  stream = applySessionEvent(stream, 'run_1', {
    session_id: sid,
    seq: 4,
    turn_idx: 1,
    event_type: 'message_end',
    created_at: 1004,
    payload: {
      message: {
        role: 'assistant',
        content: [{ type: 'tool_call', tool_call_id: 'tc_bash_2', tool_name: 'bash', arguments: { command: 'npm test' } }],
      },
    },
  });
  return stream;
}

describe('Live process visibility preference (show_live_process)', () => {
  it('folds completed steps while running by default and shows only the active step, expanding on click, then folds all on completion', () => {
    const sid = 'sess_live_compact_default';
    const prevPrefs = useNexStore.getState().preferences;
    let stream = buildRunningMultiStepStream(sid);

    useNexStore.setState({
      serverConnectRequired: false,
      authEnabled: false,
      authenticated: true,
      locale: 'zh-CN',
      mainView: 'workspace',
      activeSessionId: sid,
      selectedRunnerId: 'run_1',
      preferences: { ...prevPrefs, expand_thinking: false, show_live_process: false },
      sessions: [
        {
          id: sid,
          runner_id: 'run_1',
          depth: 0,
          title: 'Live Compact',
          workspace_path: '/tmp/ws',
          agent_profile_slug: 'main',
          model_id: 'm1',
          provider_id: 'p1',
          thinking_effort: '',
          permission_mode: 'interactive',
          status: 'running',
          latest_context_tokens: 0,
          context_window_limit: 200000,
          created_at: 1000,
          updated_at: 2000,
          last_active_at: 2000,
        },
      ],
      streams: { [sid]: stream },
    });

    try {
      const { rerender } = render(<App />);

      // Completed thinking + read tool are folded into the running summary pill
      const toggle = screen.getByTestId('turn-process-toggle');
      expect(toggle.textContent).toContain('执行中 · 已完成 2 步');
      expect(screen.queryByTestId('turn-process-expanded')).toBeNull();
      expect(screen.queryByTestId('thinking-header')).toBeNull();
      expect(screen.queryByText(/foo\.ts/)).toBeNull();

      // The currently running bash tool IS shown live
      expect(screen.getByTestId('assistant-timeline').textContent).toContain('npm test');

      // Clicking the pill manually expands completed steps
      fireEvent.click(toggle);
      const expanded = screen.getByTestId('turn-process-expanded');
      expect(expanded).toBeTruthy();
      expect(screen.getByTestId('thinking-header')).toBeTruthy();
      expect(expanded.textContent).toContain('foo.ts');

      // Collapse again before completing the turn
      fireEvent.click(toggle);
      expect(screen.queryByTestId('turn-process-expanded')).toBeNull();

      // Finish the running bash tool and emit final answer + agent_end
      stream = applySessionEvent(stream, 'run_1', {
        session_id: sid,
        seq: 5,
        turn_idx: 1,
        event_type: 'tool_execution_end',
        created_at: 1006,
        payload: { tool_call_id: 'tc_bash_2', tool_name: 'bash', tool_result: { output: 'pass', is_error: false } },
      });
      stream = applySessionEvent(stream, 'run_1', {
        session_id: sid,
        seq: 6,
        turn_idx: 1,
        event_type: 'message_end',
        created_at: 1008,
        payload: { message: { role: 'assistant', content: [{ type: 'text', text: 'All tests passed.' }] } },
      });
      stream = applySessionEvent(stream, 'run_1', {
        session_id: sid,
        seq: 7,
        turn_idx: 1,
        event_type: 'agent_end',
        payload: {},
      });
      useNexStore.setState((s) => ({ streams: { ...s.streams, [sid]: stream } }));
      rerender(<App />);

      const doneToggle = screen.getByTestId('turn-process-toggle');
      expect(doneToggle.textContent).toContain('已完成 3 步');
      expect(screen.getByText('All tests passed.')).toBeTruthy();
      expect(screen.queryByText('npm test')).toBeNull();
    } finally {
      useNexStore.setState({ preferences: prevPrefs, streams: {}, sessions: [], activeSessionId: '' });
    }
  });

  it('expands all steps while running when show_live_process is enabled and collapses once finished', () => {
    const sid = 'sess_live_expanded_on';
    const prevPrefs = useNexStore.getState().preferences;
    let stream = buildRunningMultiStepStream(sid);

    useNexStore.setState({
      serverConnectRequired: false,
      authEnabled: false,
      authenticated: true,
      locale: 'zh-CN',
      mainView: 'workspace',
      activeSessionId: sid,
      selectedRunnerId: 'run_1',
      preferences: { ...prevPrefs, expand_thinking: false, show_live_process: true },
      sessions: [
        {
          id: sid,
          runner_id: 'run_1',
          depth: 0,
          title: 'Live Expanded',
          workspace_path: '/tmp/ws',
          agent_profile_slug: 'main',
          model_id: 'm1',
          provider_id: 'p1',
          thinking_effort: '',
          permission_mode: 'interactive',
          status: 'running',
          latest_context_tokens: 0,
          context_window_limit: 200000,
          created_at: 1000,
          updated_at: 2000,
          last_active_at: 2000,
        },
      ],
      streams: { [sid]: stream },
    });

    try {
      const { rerender } = render(<App />);

      // While running with toggle ON: no summary pill, all intermediate steps are visible directly
      expect(screen.queryByTestId('turn-process-toggle')).toBeNull();
      expect(screen.getByTestId('thinking-header')).toBeTruthy();
      expect(screen.getByTestId('assistant-timeline').textContent).toContain('foo.ts');
      expect(screen.getByTestId('assistant-timeline').textContent).toContain('npm test');

      // Once finished: collapses into "已完成 3 步"
      stream = applySessionEvent(stream, 'run_1', {
        session_id: sid,
        seq: 5,
        turn_idx: 1,
        event_type: 'tool_execution_end',
        created_at: 1006,
        payload: { tool_call_id: 'tc_bash_2', tool_name: 'bash', tool_result: { output: 'pass', is_error: false } },
      });
      stream = applySessionEvent(stream, 'run_1', {
        session_id: sid,
        seq: 6,
        turn_idx: 1,
        event_type: 'message_end',
        created_at: 1008,
        payload: { message: { role: 'assistant', content: [{ type: 'text', text: 'Done!' }] } },
      });
      stream = applySessionEvent(stream, 'run_1', {
        session_id: sid,
        seq: 7,
        turn_idx: 1,
        event_type: 'agent_end',
        payload: {},
      });
      useNexStore.setState((s) => ({ streams: { ...s.streams, [sid]: stream } }));
      rerender(<App />);

      expect(screen.getByTestId('turn-process-toggle').textContent).toContain('已完成 3 步');
      expect(screen.getByText('Done!')).toBeTruthy();
    } finally {
      useNexStore.setState({ preferences: prevPrefs, streams: {}, sessions: [], activeSessionId: '' });
    }
  });

  it('persists show_live_process toggle in Appearance settings', async () => {
    const prevPrefs = useNexStore.getState().preferences;
    const putBodies: Array<Record<string, unknown>> = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/api/v1/preferences') && init?.method === 'PUT') {
        putBodies.push(JSON.parse(String(init.body || '{}')) as Record<string, unknown>);
      }
      return new Response(JSON.stringify({ ok: true }), { status: 200 });
    });

    try {
      useNexStore.setState({
        locale: 'zh-CN',
        mainView: 'settings',
        settingsSection: 'appearance',
        preferences: { ...prevPrefs, show_live_process: false },
      });

      render(<SettingsPage />);
      const sw = screen.getByTestId('appearance-show-live-process-toggle');
      expect(sw.getAttribute('aria-checked')).toBe('false');

      fireEvent.click(sw);
      await waitFor(() => {
        expect(putBodies.some((b) => b.show_live_process === true)).toBe(true);
      });
      expect(useNexStore.getState().preferences.show_live_process).toBe(true);
      expect(sw.getAttribute('aria-checked')).toBe('true');
    } finally {
      useNexStore.setState({ mainView: 'workspace', preferences: prevPrefs });
    }
  });
});
