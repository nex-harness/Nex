import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { useNexStore } from '../core/store';
import {
  resolveTerminalPrefs,
  resolveTerminalShell,
  terminalShellOpenParam,
  TERMINAL_FONT_SIZE_DEFAULT,
  TERMINAL_SCROLLBACK_DEFAULT,
} from '../core/terminalPrefs';
import { wsClient } from '../core/wsClient';
import { GhosttyTerminal } from '../features/GhosttyTerminal';
import { SettingsPage } from '../features/SettingsPage';

const ghosttyMock = vi.hoisted(() => ({
  instances: [] as Array<{ options: Record<string, unknown> }>,
}));

vi.mock('ghostty-web', () => {
  class FakeTerminal {
    options: Record<string, unknown>;
    renderer = {
      setTheme: () => {},
      setFontFamily: () => {},
      setFontSize: () => {},
      setCursorStyle: () => {},
      setCursorBlink: () => {},
    };
    cols = 80;
    rows = 24;
    constructor(options: Record<string, unknown>) {
      this.options = {
        fontFamily: '',
        fontSize: 13,
        cursorBlink: false,
        cursorStyle: 'block',
        scrollback: 10000,
        smoothScrollDuration: 100,
        ...options,
      };
      ghosttyMock.instances.push(this);
    }
    loadAddon() {}
    open() {}
    onData() {
      return { dispose() {} };
    }
    onResize() {
      return { dispose() {} };
    }
    write() {}
    reset() {}
    focus() {}
    dispose() {}
    resize() {}
  }
  class FakeFitAddon {
    fit() {}
    dispose() {}
  }
  return { init: async () => {}, Terminal: FakeTerminal, FitAddon: FakeFitAddon };
});

describe('terminal preferences', () => {
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it('resolves and clamps terminal runtime prefs with safe defaults', () => {
    expect(resolveTerminalPrefs({})).toEqual({
      fontSize: TERMINAL_FONT_SIZE_DEFAULT,
      cursorStyle: 'block',
      cursorBlink: true,
      scrollback: TERMINAL_SCROLLBACK_DEFAULT,
      smoothScroll: true,
    });
    expect(
      resolveTerminalPrefs({
        terminal_font_size: 99,
        terminal_cursor_style: 'bar',
        terminal_cursor_blink: false,
        terminal_scrollback: 5,
        terminal_smooth_scroll: false,
      }),
    ).toEqual({
      fontSize: 24,
      cursorStyle: 'bar',
      cursorBlink: false,
      scrollback: 1000,
      smoothScroll: false,
    });
    expect(resolveTerminalPrefs({ terminal_cursor_style: 'bogus', terminal_font_size: 2 }).cursorStyle).toBe('block');
    expect(resolveTerminalPrefs({ terminal_font_size: 2 }).fontSize).toBe(10);
  });

  it('resolves the terminal shell preference into pty.open payload fields', () => {
    expect(resolveTerminalShell(undefined)).toBe('auto');
    expect(resolveTerminalShell('bash')).toBe('bash');
    expect(resolveTerminalShell('zsh')).toBe('zsh');
    expect(resolveTerminalShell('/bin/sh')).toBe('auto');
    expect(terminalShellOpenParam('auto')).toEqual({});
    expect(terminalShellOpenParam('bash')).toEqual({ shell: 'bash' });
    expect(terminalShellOpenParam('zsh')).toEqual({ shell: 'zsh' });
    expect(terminalShellOpenParam('bogus')).toEqual({});
  });

  it('saves terminal appearance options from settings and previews them live', async () => {
    const putBodies: Array<Record<string, unknown>> = [];
    const basePrefs = useNexStore.getState().preferences;
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      const method = (init?.method || 'GET').toUpperCase();
      const okJson = (data: unknown) =>
        new Response(JSON.stringify(data), { status: 200, headers: { 'Content-Type': 'application/json' } });
      if (url.includes('/api/v1/preferences') && method === 'PUT') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        putBodies.push(body);
        return okJson(body);
      }
      if (url.includes('/api/v1/preferences')) {
        return okJson({
          ...basePrefs,
          terminal_font_size: 18,
          terminal_cursor_style: 'bar',
          terminal_cursor_blink: false,
          terminal_scrollback: 2500,
          terminal_smooth_scroll: false,
        });
      }
      return okJson([]);
    });

    useNexStore.setState({
      locale: 'zh-CN',
      mainView: 'settings',
      settingsSection: 'appearance',
      preferences: { ...basePrefs },
    });

    render(<SettingsPage />);

    fireEvent.click(screen.getByTestId('terminal-shell-zsh'));
    fireEvent.change(screen.getByTestId('terminal-font-size-range'), { target: { value: '18' } });
    fireEvent.click(screen.getByTestId('terminal-cursor-style-bar'));
    fireEvent.click(screen.getByTestId('terminal-cursor-blink-toggle'));
    fireEvent.change(screen.getByTestId('terminal-scrollback-input'), { target: { value: '2500' } });
    fireEvent.click(screen.getByTestId('terminal-smooth-scroll-toggle'));

    const preview = screen.getByTestId('terminal-settings-preview');
    expect(preview.style.fontSize).toBe('18px');
    const cursor = screen.getByTestId('terminal-preview-cursor');
    expect(cursor.getAttribute('data-cursor-style')).toBe('bar');
    expect(cursor.className).toContain('nex-term-cursor-bar');
    expect(cursor.className).toContain('nex-term-cursor-static');

    fireEvent.click(screen.getByTestId('appearance-save-btn'));
    await waitFor(() => expect(putBodies.length).toBeGreaterThan(0));
    const saved = putBodies[putBodies.length - 1];
    expect(saved.terminal_font_size).toBe(18);
    expect(saved.terminal_cursor_style).toBe('bar');
    expect(saved.terminal_cursor_blink).toBe(false);
    expect(saved.terminal_scrollback).toBe(2500);
    expect(saved.terminal_smooth_scroll).toBe(false);
    expect(saved.terminal_shell).toBe('zsh');

    // Out-of-range scrollback is clamped before persisting.
    fireEvent.change(screen.getByTestId('terminal-scrollback-input'), { target: { value: '5' } });
    fireEvent.click(screen.getByTestId('appearance-save-btn'));
    await waitFor(() => expect(putBodies.length).toBeGreaterThan(1));
    expect(putBodies[putBodies.length - 1].terminal_scrollback).toBe(1000);
  });

  it('passes the preferred shell when spawning bottom terminals', async () => {
    const prevConnected = wsClient.connected;
    const prevSelectedRunner = useNexStore.getState().selectedRunnerId;
    const prevPrefs = useNexStore.getState().preferences;
    const prevTerms = useNexStore.getState().bottomTerminals;
    const requestSpy = vi.fn(async () => ({ type: 'pty.opened', payload: { pty_id: 'pty-shell-1', title: 'Nex' } }));
    wsClient.requestRPC = requestSpy as unknown as typeof wsClient.requestRPC;
    try {
      wsClient.connected = true;
      useNexStore.setState({
        selectedRunnerId: 'run_1',
        bottomTerminals: [],
        preferences: { ...prevPrefs, terminal_shell: 'zsh' },
      });
      await useNexStore.getState().spawnBottomTerminal();
      expect(requestSpy).toHaveBeenCalledTimes(1);
      const [type, payload] = requestSpy.mock.calls[0] as unknown as [string, Record<string, unknown>];
      expect(type).toBe('pty.open');
      expect(payload.shell).toBe('zsh');

      useNexStore.setState({ preferences: { ...prevPrefs, terminal_shell: 'auto' } });
      await useNexStore.getState().spawnBottomTerminal();
      const [, autoPayload] = requestSpy.mock.calls[1] as unknown as [string, Record<string, unknown>];
      expect(autoPayload.shell).toBeUndefined();
    } finally {
      wsClient.connected = prevConnected;
      useNexStore.setState({
        selectedRunnerId: prevSelectedRunner,
        preferences: prevPrefs,
        bottomTerminals: prevTerms,
        showBottomPanel: false,
        activeBottomTermId: '',
      });
    }
  });

  it('applies terminal options on open and updates runtime options without reopening', async () => {
    ghosttyMock.instances.length = 0;
    wsClient.onPTYOutput = () => () => {};
    wsClient.onStatus = () => () => {};
    wsClient.requestRPC = vi.fn(async () => ({ payload: {} })) as unknown as typeof wsClient.requestRPC;
    wsClient.sendEnvelope = vi.fn();
    wsClient.sendPTYStdin = vi.fn();

    useNexStore.setState({
      preferences: {
        ...useNexStore.getState().preferences,
        terminal_font_size: 16,
        terminal_cursor_style: 'bar',
        terminal_cursor_blink: false,
        terminal_scrollback: 50000,
        terminal_smooth_scroll: false,
      },
    });

    const { unmount } = render(<GhosttyTerminal ptyId="pty_settings_1" runnerId="run_1" />);
    await waitFor(() => expect(ghosttyMock.instances.length).toBe(1));
    const term = ghosttyMock.instances[0];
    expect(term.options.fontSize).toBe(16);
    expect(term.options.cursorStyle).toBe('bar');
    expect(term.options.cursorBlink).toBe(false);
    expect(term.options.scrollback).toBe(50000);
    expect(term.options.smoothScrollDuration).toBe(0);

    act(() => {
      useNexStore.setState({
        preferences: {
          ...useNexStore.getState().preferences,
          terminal_font_size: 20,
          terminal_cursor_style: 'underline',
          terminal_cursor_blink: true,
          terminal_smooth_scroll: true,
        },
      });
    });

    await waitFor(() => expect(term.options.fontSize).toBe(20));
    expect(term.options.cursorStyle).toBe('underline');
    expect(term.options.cursorBlink).toBe(true);
    expect(term.options.smoothScrollDuration).toBe(100);
    // Scrollback only applies when the terminal is constructed.
    expect(term.options.scrollback).toBe(50000);
    unmount();
  });
});
