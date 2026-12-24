import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { applySessionEvent, applySessionEvents, emptyStreamState, type RawSessionEventRow } from '@nex/shared/core/reducer';
import { buildTurnTimeline, partitionTurnTimeline } from '@nex/shared/core/turnTimeline';
import { useNexStore } from '../core/store';
import { wsClient } from '../core/wsClient';
import { ConversationPane } from '../features/ConversationPane';
import { MarkdownRenderer, parseFileLineRef } from '../features/MarkdownRenderer';
import { WorkbenchSidebar } from '../features/WorkbenchSidebar';

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('Markdown file link parsing and clicking', () => {
  it('parses file:// URLs, #L anchors, editor links, absolute and relative paths without false positives', () => {
    expect(
      parseFileLineRef('file:///Users/tylinux/Developer/Projects/Nex-v3/pkg/ai/models_catalog.go', { allowBareFile: true }),
    ).toEqual({
      path: '/Users/tylinux/Developer/Projects/Nex-v3/pkg/ai/models_catalog.go',
    });

    expect(
      parseFileLineRef('file:///Users/tylinux/Developer/Projects/Nex-v3/pkg/server/models_cache.go#L12-L30', {
        allowBareFile: true,
      }),
    ).toEqual({
      path: '/Users/tylinux/Developer/Projects/Nex-v3/pkg/server/models_cache.go',
      line: 12,
    });

    expect(
      parseFileLineRef('file:///Users/tylinux/docs/00-%E6%80%BB%E8%A7%88.md#L8', { allowBareFile: true }),
    ).toEqual({
      path: '/Users/tylinux/docs/00-总览.md',
      line: 8,
    });

    expect(parseFileLineRef('file:///C:/Users/dev/app.ts#L20', { allowBareFile: true })).toEqual({
      path: 'C:/Users/dev/app.ts',
      line: 20,
    });

    expect(
      parseFileLineRef('<file:///Users/tylinux/pkg/a.go#L15> "a.go"', { allowBareFile: true }),
    ).toEqual({
      path: '/Users/tylinux/pkg/a.go',
      line: 15,
    });

    expect(parseFileLineRef('file://Users/tylinux/pkg/a.go#L9C4', { allowBareFile: true })).toEqual({
      path: '/Users/tylinux/pkg/a.go',
      line: 9,
    });

    expect(parseFileLineRef('vscode://file/Users/tylinux/pkg/a.go:42:5', { allowBareFile: true })).toEqual({
      path: '/Users/tylinux/pkg/a.go',
      line: 42,
    });

    expect(parseFileLineRef('App.tsx:10-24')).toEqual({
      path: 'App.tsx',
      line: 10,
    });

    expect(parseFileLineRef('pkg/server/ws.go:162')).toEqual({
      path: 'pkg/server/ws.go',
      line: 162,
    });

    expect(parseFileLineRef('https://models.dev/api.json', { allowBareFile: true })).toBeNull();
    expect(parseFileLineRef('/api/v1/models/lookup', { allowBareFile: true })).toBeNull();
    expect(parseFileLineRef('v0.13.5..v0.14.0')).toBeNull();
    expect(parseFileLineRef('mailto:test@example.com', { allowBareFile: true })).toBeNull();
    expect(parseFileLineRef('#heading', { allowBareFile: true })).toBeNull();
  });

  it('renders file:// markdown links as clickable preview buttons instead of dead browser anchors', () => {
    const originalOpenFile = useNexStore.getState().openFileInPreviewTab;
    const openFileSpy = vi.fn().mockResolvedValue(undefined);
    useNexStore.setState({ openFileInPreviewTab: openFileSpy });

    try {
      const md =
        '检查 [models_catalog.go](file:///Users/tylinux/Developer/Projects/Nex-v3/pkg/ai/models_catalog.go) 和 [`models_cache.go`](file:///Users/tylinux/Developer/Projects/Nex-v3/pkg/server/models_cache.go#L45-L60) 与 [getModelsDevCatalog](file:///Users/tylinux/Developer/Projects/Nex-v3/pkg/server/models_cache.go#L88)。';
      const { container } = render(<MarkdownRenderer content={md} />);

      expect(container.querySelectorAll('a[href^="file://"]').length).toBe(0);

      const firstBtn = container.querySelector<HTMLButtonElement>(
        'button[data-file-ref="/Users/tylinux/Developer/Projects/Nex-v3/pkg/ai/models_catalog.go"]',
      );
      expect(firstBtn).not.toBeNull();
      fireEvent.click(firstBtn!);
      expect(openFileSpy).toHaveBeenCalledWith(
        '/Users/tylinux/Developer/Projects/Nex-v3/pkg/ai/models_catalog.go',
        undefined,
      );

      const secondBtn = container.querySelector<HTMLButtonElement>(
        'button[data-file-ref="/Users/tylinux/Developer/Projects/Nex-v3/pkg/server/models_cache.go:45"]',
      );
      expect(secondBtn).not.toBeNull();
      expect(secondBtn?.textContent).toBe('models_cache.go');
      fireEvent.click(secondBtn!);
      expect(openFileSpy).toHaveBeenCalledWith(
        '/Users/tylinux/Developer/Projects/Nex-v3/pkg/server/models_cache.go',
        45,
      );

      const thirdBtn = container.querySelector<HTMLButtonElement>(
        'button[data-file-ref="/Users/tylinux/Developer/Projects/Nex-v3/pkg/server/models_cache.go:88"]',
      );
      expect(thirdBtn).not.toBeNull();
      expect(thirdBtn?.textContent).toBe('getModelsDevCatalog');
      fireEvent.click(thirdBtn!);
      expect(openFileSpy).toHaveBeenCalledWith(
        '/Users/tylinux/Developer/Projects/Nex-v3/pkg/server/models_cache.go',
        88,
      );
    } finally {
      useNexStore.setState({ openFileInPreviewTab: originalOpenFile });
    }
  });

  it('opens and renders file preview content in WorkbenchSidebar when clicking a file:// link (using session runner)', async () => {
    const sid = 'sess_file_preview_e2e';
    useNexStore.setState({
      locale: 'zh-CN',
      mainView: 'workspace',
      activeSessionId: sid,
      selectedRunnerId: 'run_other',
      selectedWorkspacePath: '/other',
      sidePaneVisible: false,
      rightTabs: [],
      activeRightTabId: '',
      sessions: [
        {
          id: sid,
          runner_id: 'run_session',
          title: 'File Link E2E',
          workspace_path: '/Users/tylinux/Developer/Projects/Nex-v3',
          status: 'idle',
          created_at: 1000,
          updated_at: 2000,
        } as never,
      ],
    });

    const rpcSpy = vi.spyOn(wsClient, 'requestRPC').mockResolvedValue({
      v: 1,
      id: 'res_file_1',
      type: 'workspace.res',
      ts: Date.now(),
      payload: {
        rel_path: 'pkg/ai/models_catalog.go',
        name: 'models_catalog.go',
        preview_as: 'text',
        language: 'go',
        content: 'package ai\n\nfunc ParseModelsDevJSON() {}\n',
        total_size: 40,
        truncated: false,
      },
    } as never);

    try {
      const { container } = render(
        <div>
          <MarkdownRenderer content="查看 [models_catalog.go](file:///Users/tylinux/Developer/Projects/Nex-v3/pkg/ai/models_catalog.go#L3)" />
          <WorkbenchSidebar />
        </div>,
      );

      const btn = container.querySelector<HTMLButtonElement>(
        'button[data-file-ref="/Users/tylinux/Developer/Projects/Nex-v3/pkg/ai/models_catalog.go:3"]',
      );
      expect(btn).not.toBeNull();

      await act(async () => {
        fireEvent.click(btn!);
      });

      expect(rpcSpy).toHaveBeenCalledWith(
        'workspace.req',
        {
          action: 'fs_read_preview',
          rel_path: 'pkg/ai/models_catalog.go',
          workspace_path: '/Users/tylinux/Developer/Projects/Nex-v3',
        },
        { runner_id: 'run_session' },
      );
      expect(useNexStore.getState().sidePaneVisible).toBe(true);
      expect(screen.getByText(/ParseModelsDevJSON/)).toBeTruthy();
    } finally {
      rpcSpy.mockRestore();
    }
  });
});

describe('ACP execution timeline parity with native Nex turns', () => {
  const buildLegacyACPEvents = (sid: string): RawSessionEventRow[] => [
    { session_id: sid, seq: 1, turn_idx: 1, event_type: 'agent_start', payload: {} },
    {
      session_id: sid,
      seq: 2,
      turn_idx: 1,
      event_type: 'message_end',
      payload: { message: { role: 'user', content: [{ type: 'text', text: 'Update models catalog' }] } },
    },
    {
      session_id: sid,
      seq: 3,
      turn_idx: 1,
      event_type: 'message_end',
      payload: {
        message: {
          role: 'assistant',
          content: [
            {
              type: 'tool_call',
              tool_call_id: 'acp_r1',
              tool_name: 'read_file',
              arguments: JSON.stringify({ Path: '/ws/pkg/ai/models_catalog.go' }),
            },
          ],
        },
      },
    },
    {
      session_id: sid,
      seq: 4,
      turn_idx: 1,
      event_type: 'tool_execution_end',
      payload: {
        tool_call_id: 'acp_r1',
        tool_name: 'read_file',
        tool_result: { output: 'Showing lines 1-50 of 50', is_error: false },
      },
    },
    {
      session_id: sid,
      seq: 5,
      turn_idx: 1,
      event_type: 'message_end',
      payload: {
        message: {
          role: 'assistant',
          content: [
            {
              type: 'tool_call',
              tool_call_id: 'acp_g1',
              tool_name: 'grep_search',
              arguments: JSON.stringify({ Query: 'models.dev' }),
            },
          ],
        },
      },
    },
    {
      session_id: sid,
      seq: 6,
      turn_idx: 1,
      event_type: 'tool_execution_end',
      payload: {
        tool_call_id: 'acp_g1',
        tool_name: 'grep_search',
        tool_result: { output: 'pkg/server/models_cache.go:10', is_error: false },
      },
    },
    {
      session_id: sid,
      seq: 7,
      turn_idx: 1,
      event_type: 'message_end',
      payload: {
        message: {
          role: 'assistant',
          content: [
            {
              type: 'tool_call',
              tool_call_id: 'acp_s1',
              tool_name: 'update_steps',
              arguments: JSON.stringify({
                steps: [
                  { title: 'Inspect files', status: 'done' },
                  { title: 'Edit cache', status: 'in_progress' },
                ],
              }),
            },
          ],
        },
      },
    },
    {
      session_id: sid,
      seq: 8,
      turn_idx: 1,
      event_type: 'tool_execution_end',
      payload: {
        tool_call_id: 'acp_s1',
        tool_name: 'update_steps',
        tool_result: { output: 'OK', is_error: false },
      },
    },
    {
      session_id: sid,
      seq: 9,
      turn_idx: 1,
      event_type: 'message_end',
      payload: {
        message: {
          role: 'assistant',
          content: [
            {
              type: 'tool_call',
              tool_call_id: 'acp_e1',
              tool_name: 'edit_file',
              arguments: '{}',
            },
          ],
        },
      },
    },
    {
      session_id: sid,
      seq: 10,
      turn_idx: 1,
      event_type: 'tool_execution_update',
      payload: {
        tool_call_id: 'acp_e1',
        tool_name: 'edit_file',
        tool_args: {
          Path: '/ws/pkg/server/models_cache.go',
          Target: 'oldLine',
          Replacement: 'newLine1\nnewLine2',
        },
        tool_result: { output: 'applying edit...' },
      },
    },
    {
      session_id: sid,
      seq: 11,
      turn_idx: 1,
      event_type: 'tool_execution_end',
      payload: {
        tool_call_id: 'acp_e1',
        tool_name: 'edit_file',
        tool_args: {
          Path: '/ws/pkg/server/models_cache.go',
          Target: 'oldLine',
          Replacement: 'newLine1\nnewLine2',
        },
        tool_result: { output: 'Made 1 replacement', is_error: false },
      },
    },
    {
      session_id: sid,
      seq: 12,
      turn_idx: 1,
      event_type: 'message_end',
      payload: {
        message: {
          role: 'assistant',
          content: [{ type: 'text', text: 'Done updating models cache.' }],
        },
      },
    },
    { session_id: sid, seq: 13, turn_idx: 1, event_type: 'agent_end', payload: { reason: 'completed' } },
  ];

  it('keeps single-event and batch reducers identical and coalesces ACP exploration, todos, and edit diffs', () => {
    const sid = 'sess_acp_parity';
    const events = buildLegacyACPEvents(sid);

    const single = events.reduce((st, ev) => applySessionEvent(st, 'run_1', ev), emptyStreamState());
    const batch = applySessionEvents(emptyStreamState(), 'run_1', events);

    expect(batch.todos).toEqual([
      { content: 'Inspect files', status: 'completed' },
      { content: 'Edit cache', status: 'in_progress' },
    ]);
    expect(single.todos).toEqual(batch.todos);

    const ast = batch.items.find((it) => it.role === 'assistant');
    expect(ast).toBeDefined();

    const nodes = buildTurnTimeline(ast!);
    expect(nodes.some((n) => n.kind === 'explore_group' && n.tools.length === 2)).toBe(true);

    const partitioned = partitionTurnTimeline(nodes, { streaming: false });
    expect(partitioned.summary.editedFiles).toBe(1);
    expect(partitioned.summary.additions).toBe(2);
    expect(partitioned.summary.deletions).toBe(1);
  });

  it('renders historical ACP read_file/edit_file/update_steps using unified native Nex UI rows and ChangeSummaryCard', () => {
    const sid = 'sess_acp_ui';
    const stream = applySessionEvents(emptyStreamState(), 'run_1', buildLegacyACPEvents(sid));
    const originalOpenFile = useNexStore.getState().openFileInPreviewTab;
    const openFileSpy = vi.fn().mockResolvedValue(undefined);

    useNexStore.setState({
      locale: 'zh-CN',
      mainView: 'workspace',
      activeSessionId: sid,
      selectedRunnerId: 'run_1',
      selectedWorkspacePath: '/ws',
      openFileInPreviewTab: openFileSpy,
      preferences: { ...useNexStore.getState().preferences, expand_thinking: true },
      sessions: [
        {
          id: sid,
          runner_id: 'run_1',
          title: 'ACP Parity',
          workspace_path: '/ws',
          provider_id: 'acp:agy',
          model_id: 'default',
          status: 'idle',
          created_at: 1000,
          updated_at: 2000,
        } as never,
      ],
      streams: { [sid]: stream },
    });

    try {
      render(<ConversationPane />);

      // Consecutive read_file + grep_search are grouped into ExploreToolsGroup ("已探索")
      expect(screen.getByTestId('explore-group')).toBeTruthy();
      expect(screen.getByTestId('explore-group-header').textContent).toContain('已探索');

      // update_steps renders native plan row ("更新进度清单" + 1/2) and updates the status panel todo counter
      expect(screen.getByText('更新进度清单')).toBeTruthy();
      expect(screen.getAllByText('1/2').length).toBeGreaterThanOrEqual(2);

      // edit_file renders native "已编辑" + clickable models_cache.go + +2 -1 AND ChangeSummaryCard
      expect(screen.getByText('已编辑')).toBeTruthy();
      expect(screen.getByText('1 个文件已更改')).toBeTruthy();

      const fileButtons = screen.getAllByText('models_cache.go');
      fireEvent.click(fileButtons[0]);
      expect(openFileSpy).toHaveBeenCalledWith('/ws/pkg/server/models_cache.go');
    } finally {
      useNexStore.setState({ openFileInPreviewTab: originalOpenFile });
    }
  });

  it('never folds earlier assistant prose into the collapsed process pill when a trailing tool call follows it', () => {
    const sid = 'sess_acp_no_fold_prose';
    const events: RawSessionEventRow[] = [
      { session_id: sid, seq: 1, turn_idx: 1, event_type: 'agent_start', payload: {} },
      {
        session_id: sid,
        seq: 2,
        turn_idx: 1,
        event_type: 'message_end',
        payload: { message: { role: 'user', content: [{ type: 'text', text: 'Design share feature' }] } },
      },
      {
        session_id: sid,
        seq: 3,
        turn_idx: 1,
        event_type: 'message_end',
        payload: {
          message: {
            role: 'assistant',
            content: [
              { type: 'tool_call', tool_call_id: 'r1', tool_name: 'read', arguments: { file_path: 'auth.go' } },
            ],
          },
        },
      },
      {
        session_id: sid,
        seq: 4,
        turn_idx: 1,
        event_type: 'tool_execution_end',
        payload: { tool_call_id: 'r1', tool_name: 'read', tool_result: { output: 'ok', is_error: false } },
      },
      {
        session_id: sid,
        seq: 5,
        turn_idx: 1,
        event_type: 'message_end',
        payload: {
          message: {
            role: 'assistant',
            content: [{ type: 'text', text: '四、关键安全与工程边界：这是完整的方案说明。' }],
          },
        },
      },
      {
        session_id: sid,
        seq: 6,
        turn_idx: 1,
        event_type: 'message_end',
        payload: {
          message: {
            role: 'assistant',
            content: [
              {
                type: 'tool_call',
                tool_call_id: 'q1',
                tool_name: 'ask_user_question',
                arguments: { question: '链接分享你希望采用哪种架构路线？' },
              },
            ],
          },
        },
      },
      {
        session_id: sid,
        seq: 7,
        turn_idx: 1,
        event_type: 'tool_execution_end',
        payload: { tool_call_id: 'q1', tool_name: 'ask_user_question', tool_result: { output: '', is_error: false } },
      },
      {
        session_id: sid,
        seq: 8,
        turn_idx: 1,
        event_type: 'message_end',
        payload: {
          message: {
            role: 'assistant',
            content: [{ type: 'text', text: '[1] (Recommended) 方案 A + B' }],
          },
        },
      },
      { session_id: sid, seq: 9, turn_idx: 1, event_type: 'agent_end', payload: { reason: 'completed' } },
    ];

    const stream = applySessionEvents(emptyStreamState(), 'run_1', events);
    useNexStore.setState({
      locale: 'zh-CN',
      mainView: 'workspace',
      activeSessionId: sid,
      selectedRunnerId: 'run_1',
      selectedWorkspacePath: '/ws',
      preferences: { ...useNexStore.getState().preferences, expand_thinking: false },
      sessions: [
        {
          id: sid,
          runner_id: 'run_1',
          title: 'No Fold Prose',
          workspace_path: '/ws',
          provider_id: 'acp:agy',
          model_id: 'default',
          status: 'idle',
          created_at: 1000,
          updated_at: 2000,
        } as never,
      ],
      streams: { [sid]: stream },
    });

    render(<ConversationPane />);

    // Process pill is collapsed by default
    expect(screen.getByTestId('turn-process-toggle')).toBeTruthy();
    expect(screen.queryByTestId('turn-process-expanded')).toBeNull();

    // BOTH the design report written before ask_user_question AND the options written after it remain visible!
    const proseBlocks = screen.getAllByTestId('assistant-prose');
    expect(proseBlocks.length).toBe(2);
    expect(proseBlocks[0].textContent).toContain('四、关键安全与工程边界：这是完整的方案说明');
    expect(proseBlocks[1].textContent).toContain('[1] (Recommended) 方案 A + B');
  });
});
