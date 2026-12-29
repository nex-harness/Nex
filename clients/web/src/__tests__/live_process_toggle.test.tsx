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
      expect(toggle.textContent).toContain('已完成 2 步');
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

  it('top-anchors the latest user turn stage while running and keeps it steady after completion, but does not reserve blank space on idle historical sessions', () => {
    const sidRun = 'sess_stage_running';
    const sidHist = 'sess_stage_history';
    const prevPrefs = useNexStore.getState().preferences;

    let runningStream = buildRunningMultiStepStream(sidRun);
    let histStream = emptyStreamState();
    histStream = applySessionEvent(histStream, 'run_1', {
      session_id: sidHist,
      seq: 1,
      turn_idx: 1,
      event_type: 'message_end',
      payload: { message: { role: 'user', content: [{ type: 'text', text: 'Past prompt' }] } },
    });
    histStream = applySessionEvent(histStream, 'run_1', {
      session_id: sidHist,
      seq: 2,
      turn_idx: 1,
      event_type: 'message_end',
      payload: { message: { role: 'assistant', content: [{ type: 'text', text: 'Past reply' }] } },
    });
    histStream = applySessionEvent(histStream, 'run_1', {
      session_id: sidHist,
      seq: 3,
      turn_idx: 1,
      event_type: 'agent_end',
      payload: {},
    });

    const mkSession = (id: string, status: 'running' | 'idle') => ({
      id,
      runner_id: 'run_1',
      depth: 0,
      title: id,
      workspace_path: '/tmp/ws',
      agent_profile_slug: 'main',
      model_id: 'm1',
      provider_id: 'p1',
      thinking_effort: '',
      permission_mode: 'interactive' as const,
      status,
      latest_context_tokens: 0,
      context_window_limit: 200000,
      created_at: 1000,
      updated_at: 2000,
      last_active_at: 2000,
    });

    try {
      // 1. Opening a completed historical session does NOT activate the stage spacer
      useNexStore.setState({
        serverConnectRequired: false,
        authEnabled: false,
        authenticated: true,
        locale: 'zh-CN',
        mainView: 'workspace',
        activeSessionId: sidHist,
        selectedRunnerId: 'run_1',
        preferences: { ...prevPrefs, expand_thinking: false, show_live_process: false },
        sessions: [mkSession(sidHist, 'idle'), mkSession(sidRun, 'running')],
        streams: { [sidHist]: histStream, [sidRun]: runningStream },
      });

      const { rerender } = render(<App />);
      const histStage = screen.getByTestId('latest-turn-stage');
      expect(histStage.getAttribute('data-stage-active')).toBe('false');
      expect(histStage.style.minHeight).toBe('');

      // 2. Switching to a running session activates top-anchor stage around the latest user turn
      useNexStore.setState({ activeSessionId: sidRun });
      rerender(<App />);
      const runStage = screen.getByTestId('latest-turn-stage');
      expect(runStage.getAttribute('data-stage-active')).toBe('true');
      expect(runStage.textContent).toContain('Inspect and test');

      // 3. When the turn completes and folds, stage stays active so layout does not jump
      runningStream = applySessionEvent(runningStream, 'run_1', {
        session_id: sidRun,
        seq: 5,
        turn_idx: 1,
        event_type: 'tool_execution_end',
        payload: { tool_call_id: 'tc_bash_2', tool_name: 'bash', tool_result: { output: 'ok', is_error: false } },
      });
      runningStream = applySessionEvent(runningStream, 'run_1', {
        session_id: sidRun,
        seq: 6,
        turn_idx: 1,
        event_type: 'message_end',
        payload: { message: { role: 'assistant', content: [{ type: 'text', text: 'Finished cleanly.' }] } },
      });
      runningStream = applySessionEvent(runningStream, 'run_1', {
        session_id: sidRun,
        seq: 7,
        turn_idx: 1,
        event_type: 'agent_end',
        payload: {},
      });
      useNexStore.setState((s) => ({ streams: { ...s.streams, [sidRun]: runningStream } }));
      rerender(<App />);
      expect(screen.getByTestId('latest-turn-stage').getAttribute('data-stage-active')).toBe('true');

      // 4. Switching back to an idle historical session immediately clears stage activation
      useNexStore.setState({ activeSessionId: sidHist });
      rerender(<App />);
      expect(screen.getByTestId('latest-turn-stage').getAttribute('data-stage-active')).toBe('false');
    } finally {
      useNexStore.setState({ preferences: prevPrefs, streams: {}, sessions: [], activeSessionId: '' });
    }
  });

  it('groups consecutive completed bash commands and keeps recovered intermediate errors inside the collapsed summary', () => {
    const sid = 'sess_cmd_group_and_err';
    const prevPrefs = useNexStore.getState().preferences;
    let stream = emptyStreamState();
    stream = applySessionEvent(stream, 'run_1', {
      session_id: sid,
      seq: 1,
      turn_idx: 1,
      event_type: 'message_end',
      payload: { message: { role: 'user', content: [{ type: 'text', text: 'Check styles' }] } },
    });
    stream = applySessionEvent(stream, 'run_1', {
      session_id: sid,
      seq: 2,
      turn_idx: 1,
      event_type: 'message_end',
      payload: {
        message: {
          role: 'assistant',
          content: [
            { type: 'tool_call', tool_call_id: 'cmd_1', tool_name: 'bash', arguments: { command: 'rg -n textarea src/' } },
            { type: 'tool_call', tool_call_id: 'cmd_2', tool_name: 'bash', arguments: { command: 'ls -la clients/web' } },
            { type: 'tool_call', tool_call_id: 'rd_err', tool_name: 'read', arguments: { file_path: 'preflight.css' } },
          ],
        },
      },
    });
    stream = applySessionEvent(stream, 'run_1', {
      session_id: sid,
      seq: 3,
      turn_idx: 1,
      event_type: 'tool_execution_end',
      payload: { tool_call_id: 'cmd_1', tool_name: 'bash', tool_result: { output: 'hit 1', is_error: false } },
    });
    stream = applySessionEvent(stream, 'run_1', {
      session_id: sid,
      seq: 4,
      turn_idx: 1,
      event_type: 'tool_execution_end',
      payload: { tool_call_id: 'cmd_2', tool_name: 'bash', tool_result: { output: 'hit 2', is_error: false } },
    });
    stream = applySessionEvent(stream, 'run_1', {
      session_id: sid,
      seq: 5,
      turn_idx: 1,
      event_type: 'tool_execution_end',
      payload: { tool_call_id: 'rd_err', tool_name: 'read', tool_result: { output: 'ENOENT: preflight.css', is_error: true } },
    });
    stream = applySessionEvent(stream, 'run_1', {
      session_id: sid,
      seq: 6,
      turn_idx: 1,
      event_type: 'message_end',
      payload: { message: { role: 'assistant', content: [{ type: 'text', text: 'Done checking.' }] } },
    });
    stream = applySessionEvent(stream, 'run_1', {
      session_id: sid,
      seq: 7,
      turn_idx: 1,
      event_type: 'agent_end',
      payload: {},
    });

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
          title: 'Command Grouping',
          workspace_path: '/tmp/ws',
          agent_profile_slug: 'main',
          model_id: 'm1',
          provider_id: 'p1',
          thinking_effort: '',
          permission_mode: 'interactive',
          status: 'idle',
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
      render(<App />);

      // A recovered intermediate error (turn finished cleanly with final prose) must NOT leak outside the collapsed summary
      expect(screen.queryByTestId('turn-process-inline-errors')).toBeNull();

      // Expanding the process summary reveals both the grouped bash commands row and the errored read row (collapsed by default)
      fireEvent.click(screen.getByTestId('turn-process-toggle'));
      const expanded = screen.getByTestId('turn-process-expanded');
      expect(expanded.textContent).toContain('preflight.css');
      expect(expanded.textContent).not.toContain('no such file or directory');
      const cmdGroupHeader = screen.getByTestId('command-group-header');
      expect(cmdGroupHeader.textContent).toContain('运行了 2 条命令');
      expect(screen.queryByTestId('command-group-body')).toBeNull();

      // Clicking the command group reveals individual shell commands
      fireEvent.click(cmdGroupHeader);
      const cmdBody = screen.getByTestId('command-group-body');
      expect(cmdBody.textContent).toContain('rg -n textarea src/');
      expect(cmdBody.textContent).toContain('ls -la clients/web');
    } finally {
      useNexStore.setState({ preferences: prevPrefs, streams: {}, sessions: [], activeSessionId: '' });
    }
  });

  it('surfaces only the terminal error row (collapsed by default) when a turn ends in failure without a final answer', () => {
    const prevPrefs = useNexStore.getState().preferences;
    const sid = 'sess_terminal_err';
    let stream = emptyStreamState();
    stream = applySessionEvent(stream, 'run_1', {
      session_id: sid,
      seq: 1,
      turn_idx: 1,
      event_type: 'message_end',
      payload: { message: { role: 'user', content: [{ type: 'text', text: 'Run failing check' }] } },
    });
    stream = applySessionEvent(stream, 'run_1', {
      session_id: sid,
      seq: 2,
      turn_idx: 1,
      event_type: 'message_end',
      payload: {
        message: {
          role: 'assistant',
          content: [
            { type: 'tool_call', tool_call_id: 'tc_ok_1', tool_name: 'read', arguments: { file_path: '/tmp/ws/a.go' } },
            { type: 'tool_call', tool_call_id: 'tc_fail_final', tool_name: 'bash', arguments: { command: 'go test ./pkg/broken' } },
          ],
        },
      },
    });
    stream = applySessionEvent(stream, 'run_1', {
      session_id: sid,
      seq: 3,
      turn_idx: 1,
      event_type: 'tool_execution_end',
      payload: {
        tool_call_id: 'tc_ok_1',
        tool_name: 'read',
        tool_result: { output: 'package a', is_error: false },
      },
    });
    stream = applySessionEvent(stream, 'run_1', {
      session_id: sid,
      seq: 4,
      turn_idx: 1,
      event_type: 'tool_execution_end',
      payload: {
        tool_call_id: 'tc_fail_final',
        tool_name: 'bash',
        tool_result: { output: 'FAIL pkg/broken: assertion boom', is_error: true },
      },
    });
    stream = applySessionEvent(stream, 'run_1', {
      session_id: sid,
      seq: 5,
      turn_idx: 1,
      event_type: 'agent_end',
      payload: {},
    });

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
          title: 'Terminal Error',
          workspace_path: '/tmp/ws',
          agent_profile_slug: 'main',
          model_id: 'm1',
          provider_id: 'p1',
          thinking_effort: '',
          permission_mode: 'interactive',
          status: 'idle',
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
      render(<App />);
      const inlineErr = screen.getByTestId('turn-process-inline-errors');
      expect(inlineErr.textContent).toContain('go test ./pkg/broken');
      // Error output starts collapsed instead of blowing up the transcript
      expect(inlineErr.textContent).not.toContain('assertion boom');
    } finally {
      useNexStore.setState({ preferences: prevPrefs, streams: {}, sessions: [], activeSessionId: '' });
    }
  });

  it('keeps earlier surfaced prose above a newly started live thinking block while preserving a single top pill', () => {
    const sid = 'sess_live_prose_before_thinking';
    const prevPrefs = useNexStore.getState().preferences;
    let stream = emptyStreamState();
    stream = applySessionEvent(stream, 'run_1', {
      session_id: sid,
      seq: 1,
      turn_idx: 1,
      event_type: 'message_end',
      payload: { message: { role: 'user', content: [{ type: 'text', text: '分析多实例方案' }] } },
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
            { type: 'thinking', thinking: 'Earlier step reasoning.' },
            { type: 'tool_call', tool_call_id: 'tc_r1', tool_name: 'read', arguments: { file_path: 'a.go' } },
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
      payload: { tool_call_id: 'tc_r1', tool_name: 'read', tool_result: { output: 'ok', is_error: false } },
    });
    // Substantive prose emitted before the next thinking step begins
    const earlierProse =
      '当前内嵌 CPA 的方案在多实例部署下确实有状态不一致的问题：\n\n- 每个实例各自启动一份 CPA，文件保存在本地临时目录\n- OAuth 刷新多实例并发还可能互相把 refresh token 刷失效';
    stream = applySessionEvent(stream, 'run_1', {
      session_id: sid,
      seq: 4,
      turn_idx: 1,
      event_type: 'message_end',
      created_at: 1005,
      payload: {
        message: {
          role: 'assistant',
          content: [{ type: 'text', text: earlierProse }],
        },
      },
    });
    // New streaming thinking block starts AFTER earlier prose
    stream = applySessionEvent(stream, 'run_1', {
      session_id: sid,
      seq: 5,
      turn_idx: 1,
      event_type: 'message_update',
      created_at: 1008,
      payload: { delta_kind: 'thinking', delta: 'Now explain how multi-instance sync works.' },
    });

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
          title: 'Chronological Live Order',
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
      render(<App />);

      // Exactly one collapsed summary pill at the top
      const pills = screen.getAllByTestId('turn-process-summary');
      expect(pills).toHaveLength(1);
      expect(pills[0].textContent).toContain('已完成 2 步');

      // Earlier prose MUST appear BEFORE the newly streaming thinking disclosure in DOM order
      const proseEl = screen.getByTestId('assistant-prose');
      const thinkingEl = screen.getByTestId('thinking-disclosure');
      expect(proseEl.compareDocumentPosition(thinkingEl) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
      expect(thinkingEl.textContent).toContain('Now explain how multi-instance sync works.');
    } finally {
      useNexStore.setState({ preferences: prevPrefs, streams: {}, sessions: [], activeSessionId: '' });
    }
  });
});
