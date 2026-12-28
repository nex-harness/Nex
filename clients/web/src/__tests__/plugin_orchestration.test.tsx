import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { builtins, paintTheme } from '../core/interfaceThemes';
import { applySessionEvent, applySessionEvents, emptyStreamState } from '../core/reducer';
import { useNexStore } from '../core/store';
import { PluginHostFrame } from '../features/PluginHostFrame';
import { ProjectSidebar } from '../features/ProjectSidebar';
import type { AppPluginRecord, SessionRecord } from '../core/types';

function makeSession(overrides: Partial<SessionRecord>): SessionRecord {
  return {
    id: 'sess_1',
    runner_id: 'run_1',
    depth: 0,
    title: 'Session 1',
    workspace_path: '/work/proj',
    agent_profile_slug: 'main',
    model_id: 'model-a',
    provider_id: 'prov-a',
    permission_mode: 'interactive',
    status: 'idle',
    latest_context_tokens: 0,
    context_window_limit: 200000,
    created_at: 1000,
    updated_at: 1000,
    last_active_at: 1000,
    ...overrides,
  };
}

describe('Plugin Event Orchestration Web UI', () => {
  const initialState = useNexStore.getState();

  beforeEach(() => {
    useNexStore.setState({
      ...initialState,
      locale: 'en-US',
      runners: [
        {
          id: 'run_1',
          name: 'Local Runner',
          hostname: 'localhost',
          os: 'darwin',
          arch: 'arm64',
          shell: 'zsh',
          version: '0.15.2',
          tags: [],
          status: 'online',
          last_seen_at: Date.now(),
          synced_config_rev: 1,
          workspace_default: '/work/proj',
        },
      ],
      sessions: [],
      childSessionsByParent: {},
      streams: {},
      activeSessionId: '',
      unreadSessionIds: {},
      pinnedSessionIds: {},
      appPlugins: [],
    });
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it('hides idle attention_only plugin sessions in ProjectSidebar and surfaces them on running or pending prompt', () => {
    const normal = makeSession({ id: 'sess_normal', title: 'Normal Coding Chat' });
    const idleManaged = makeSession({
      id: 'sess_managed_idle',
      title: 'Idle Managed Chat',
      source_plugin_id: 'chat-delegate',
      external_key: 'conv-1',
      sidebar_visibility: 'attention_only',
      status: 'idle',
    });
    const blockedManaged = makeSession({
      id: 'sess_managed_ask',
      title: 'Blocked Managed Chat',
      source_plugin_id: 'chat-delegate',
      external_key: 'conv-2',
      sidebar_visibility: 'attention_only',
      status: 'idle',
    });
    const hiddenManaged = makeSession({
      id: 'sess_managed_hidden',
      title: 'Always Hidden Chat',
      source_plugin_id: 'chat-delegate',
      external_key: 'conv-3',
      sidebar_visibility: 'hidden',
      status: 'running',
    });

    useNexStore.setState({
      sessions: [normal, idleManaged, blockedManaged, hiddenManaged],
      streams: {
        sess_managed_ask: {
          ...emptyStreamState(),
          lastSeq: 1,
          pendingUIPrompt: {
            requestId: 'req_1',
            sessionId: 'sess_managed_ask',
            runnerId: 'run_1',
            kind: 'select',
            title: 'Confirm reply',
            options: ['Send', 'Draft'],
          },
        },
      },
    });

    render(<ProjectSidebar />);

    expect(screen.getByText('Normal Coding Chat')).toBeTruthy();
    expect(screen.queryByText('Idle Managed Chat')).toBeNull();
    expect(screen.getByText('Blocked Managed Chat')).toBeTruthy();
    expect(screen.queryByText('Always Hidden Chat')).toBeNull();
  });

  it('reduces external_context_sync events cleanly on live stream and replay without duplication', () => {
    const ev = {
      session_id: 'sess_1',
      seq: 7,
      turn_idx: 0,
      event_type: 'external_context_sync',
      payload: {
        sender: 'owner_external',
        text: 'Confirmed on external client',
        source_plugin_id: 'chat-delegate',
        timestamp: 1700000000000,
      },
      created_at: 1700000000000,
    };

    const replayed = applySessionEvents(emptyStreamState(), 'run_1', [ev, ev]);
    expect(replayed.items).toHaveLength(1);
    expect(replayed.items[0].role).toBe('plugin');
    expect(replayed.items[0].externalContext).toEqual({
      sender: 'owner_external',
      text: 'Confirmed on external client',
      sourcePluginId: 'chat-delegate',
      timestamp: 1700000000000,
    });

    const live = applySessionEvent(replayed, 'run_1', ev);
    expect(live.items).toHaveLength(1);
  });

  it.each(['rail', 'workbench_tab'] as const)('syncs the painted palette without navigating a hidden %s', async slot => {
    const prefs = { ...initialState.preferences, theme: 'light' as const, interface_theme: 'paper', accent_color: 'theme' };
    const plugin = { id: 'demo', manifest: { ui: { entry: 'ui/index.html', slots: [slot] } } } as AppPluginRecord;
    useNexStore.setState({ preferences: prefs, appPlugins: [plugin] });
    paintTheme(prefs);
    try {
      const { rerender } = render(<PluginHostFrame pluginId="demo" slot={slot} active={false} />);
      const frame = screen.getByTestId('plugin-host-frame-bg-demo') as HTMLIFrameElement;
      const src = frame.src;
      const query = new URL(src).searchParams;
      expect(query.get('skin')).toBe('paper');
      expect(query.get('t_sidebar')).toBe(builtins[1].light.sidebar);
      const post = vi.fn();
      Object.defineProperty(frame, 'contentWindow', { value: { postMessage: post }, configurable: true });
      const draft = { ...builtins[2], id: 'custom-demo' };
      act(() => paintTheme(prefs, draft)); // changed during load
      fireEvent.load(frame);
      expect(post).toHaveBeenCalledWith(expect.objectContaining({ type: 'nex.host.init', skin: draft.id }), '*');
      post.mockClear();
      const next = { ...draft, light: { ...draft.light, accent: '#246813' } };
      await act(async () => { paintTheme(prefs, next); paintTheme(prefs, next); });
      expect(post).toHaveBeenCalledTimes(1);
      expect(post.mock.calls[0][0]).toMatchObject({ type: 'nex.theme.change', theme: 'light', skin: draft.id,
        tokens: { accent: '#246813', background: draft.light.background } });
      vi.stubGlobal('matchMedia', () => ({ matches: true }));
      act(() => paintTheme({ ...prefs, theme: 'system' }));
      const dark = { theme: 'dark', skin: 'paper', tokens: { accent: builtins[1].dark.accent } };
      expect(post).toHaveBeenCalledWith(expect.objectContaining({ type: 'nex.host.init', theme: 'dark' }), '*');
      expect(post.mock.calls.at(-1)?.[0]).toMatchObject({ type: 'nex.theme.change', ...dark });
      for (const method of ['host.context', 'host.theme']) {
        window.dispatchEvent(new MessageEvent('message', { source: frame.contentWindow,
          data: { type: 'nex.rpc', reqId: method, method } }));
        expect(post.mock.calls.at(-1)?.[0]).toMatchObject({ type: 'nex.rpc.result', reqId: method, data: dark });
      }
      rerender(<PluginHostFrame pluginId="demo" slot={slot} active />);
      expect(screen.getByTestId('plugin-host-frame')).toBe(frame);
      expect(frame.src).toBe(src);
    } finally {
      cleanup();
      vi.unstubAllGlobals();
      paintTheme(initialState.preferences);
    }
  });

  it('enforces ui:navigate / sessions:drive permission for session.open in PluginHostFrame', async () => {
    const selectSpy = vi.fn().mockResolvedValue(undefined);
    const closeSpy = vi.fn();
    const refreshSpy = vi.fn().mockResolvedValue(undefined);

    const makePlugin = (id: string, permissions: string[]): AppPluginRecord => ({
      id,
      name: id,
      version: '1.0.0',
      description: '',
      runtime: 'js',
      source_kind: 'dir',
      install_dir: '/tmp/' + id,
      enabled: true,
      config: {},
      has_secrets: {},
      last_run_at: 0,
      created_at: 1,
      updated_at: 1,
      manifest: {
        id,
        name: id,
        version: '1.0.0',
        permissions,
        ui: { entry: 'ui/index.html', slots: ['rail'], title: id },
      },
    });

    useNexStore.setState({
      sessions: [makeSession({ id: 'sess_target', title: 'Target Chat' })],
      appPlugins: [
        makePlugin('no-perm', ['kv']),
        makePlugin('with-perm', ['ui:navigate']),
      ],
      selectSession: selectSpy,
      closePluginView: closeSpy,
      refreshSessions: refreshSpy,
    });

    const { rerender } = render(<PluginHostFrame pluginId="no-perm" slot="rail" active />);
    const iframe1 = screen.getByTestId('plugin-host-frame') as HTMLIFrameElement;
    const postSpy1 = vi.fn();
    Object.defineProperty(iframe1, 'contentWindow', {
      value: { postMessage: postSpy1 },
      configurable: true,
    });

    window.dispatchEvent(
      new MessageEvent('message', {
        source: iframe1.contentWindow,
        data: { type: 'nex.rpc', reqId: 'r1', method: 'session.open', params: { sessionId: 'sess_target' } },
      }),
    );

    await waitFor(() => {
      expect(postSpy1).toHaveBeenCalledWith(
        expect.objectContaining({ type: 'nex.rpc.result', reqId: 'r1', ok: false }),
        '*',
      );
    });
    expect(selectSpy).not.toHaveBeenCalled();

    rerender(<PluginHostFrame pluginId="with-perm" slot="rail" active />);
    const iframe2 = screen.getByTestId('plugin-host-frame') as HTMLIFrameElement;
    const postSpy2 = vi.fn();
    Object.defineProperty(iframe2, 'contentWindow', {
      value: { postMessage: postSpy2 },
      configurable: true,
    });

    window.dispatchEvent(
      new MessageEvent('message', {
        source: iframe2.contentWindow,
        data: { type: 'nex.rpc', reqId: 'r2', method: 'session.open', params: { sessionId: 'sess_target' } },
      }),
    );

    await waitFor(() => {
      expect(selectSpy).toHaveBeenCalledWith('sess_target');
      expect(closeSpy).toHaveBeenCalled();
      expect(postSpy2).toHaveBeenCalledWith(
        expect.objectContaining({ type: 'nex.rpc.result', reqId: 'r2', ok: true }),
        '*',
      );
    });
  });
});
