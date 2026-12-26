import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { applyDocumentAccent, applyDocumentTheme, useNexStore } from '../core/store';
import type { UserPreferences } from '../core/types';
import {
  resolveTerminalPrefs,
  resolveTerminalShell,
  terminalShellOpenParam,
  TERMINAL_FONT_SIZE_DEFAULT,
  TERMINAL_SCROLLBACK_DEFAULT,
} from '../core/terminalPrefs';
import {
  INTERFACE_TERMINAL_THEME_ID,
  resolveTerminalTheme,
  TERMINAL_THEMES,
} from '../core/terminalThemes';
import { wsClient } from '../core/wsClient';
import { GhosttyTerminal } from '../features/GhosttyTerminal';
import { SettingsPage } from '../features/SettingsPage';

const ghosttyMock = vi.hoisted(() => ({
  instances: [] as Array<{
    options: Record<string, unknown>;
    writes: Array<string | Uint8Array>;
    resetCount: number;
    lastRendererTheme?: unknown;
  }>,
  wasmLoads: 0,
}));

vi.mock('ghostty-web', () => {
  class FakeGhostty {
    id: number;
    constructor(id: number) {
      this.id = id;
    }
    static async load() {
      ghosttyMock.wasmLoads += 1;
      return new FakeGhostty(ghosttyMock.wasmLoads);
    }
  }
  class FakeTerminal {
    options: Record<string, unknown>;
    writes: Array<string | Uint8Array> = [];
    resetCount = 0;
    lastRendererTheme: unknown = null;
    renderer = {
      setTheme: (theme: unknown) => {
        this.lastRendererTheme = theme;
      },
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
    write(data: string | Uint8Array) {
      this.writes.push(data);
    }
    reset() {
      this.resetCount += 1;
    }
    focus() {}
    dispose() {}
    resize() {}
  }
  class FakeFitAddon {
    fit() {}
    dispose() {}
  }
  return { init: async () => {}, Ghostty: FakeGhostty, Terminal: FakeTerminal, FitAddon: FakeFitAddon };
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

  it('saves and previews the interface-following terminal theme with live CSS variable updates', async () => {
    const prevPrefs = useNexStore.getState().preferences;
    const prevLocale = useNexStore.getState().locale;
    const prevMainView = useNexStore.getState().mainView;
    const prevSection = useNexStore.getState().settingsSection;
    const root = document.documentElement;
    const prevStyle = root.getAttribute('style');
    const prevDark = root.classList.contains('dark');
    const putBodies: Array<Record<string, unknown>> = [];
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
        return okJson(prevPrefs);
      }
      return okJson([]);
    });

    try {
      root.classList.add('dark');
      root.style.setProperty('--color-background', '#101820');
      root.style.setProperty('--color-foreground', '#f0f4f8');
      root.style.setProperty('--color-accent', '#ff8800');
      root.style.setProperty('--color-card', '#1a2430');
      root.style.setProperty('--color-accent-soft', 'rgba(255, 136, 0, 0.2)');
      useNexStore.setState({
        locale: 'zh-CN',
        mainView: 'settings',
        settingsSection: 'appearance',
        preferences: { ...prevPrefs, theme: 'dark', terminal_theme: 'nex-dark' },
      });

      render(<SettingsPage />);
      const interfaceCard = screen.getByTestId('terminal-theme-interface');
      expect(interfaceCard.textContent).toContain('跟随界面');

      fireEvent.click(interfaceCard);
      await waitFor(() => expect(putBodies.some((b) => b.terminal_theme === 'interface')).toBe(true));
      expect(useNexStore.getState().preferences.terminal_theme).toBe('interface');
      expect(interfaceCard.className).toContain('border-brand-blue');

      const preview = screen.getByTestId('terminal-settings-preview');
      expect(preview.style.backgroundColor).toBe('rgb(16, 24, 32)');
      expect(preview.style.color).toBe('rgb(240, 244, 248)');
      const cursor = screen.getByTestId('terminal-preview-cursor');
      expect(cursor.style.backgroundColor).toBe('rgb(255, 136, 0)');

      act(() => {
        root.style.setProperty('--color-background', '#202830');
        root.style.setProperty('--color-foreground', '#dde6ee');
        root.style.setProperty('--color-accent', '#00ccff');
        window.dispatchEvent(new Event('nex-theme-change'));
      });
      expect(preview.style.backgroundColor).toBe('rgb(32, 40, 48)');
      expect(preview.style.color).toBe('rgb(221, 230, 238)');
      expect(cursor.style.backgroundColor).toBe('rgb(0, 204, 255)');

      // An explicit terminal palette stays independent from the interface variables.
      fireEvent.click(screen.getByTestId('terminal-theme-tokyo-night'));
      await waitFor(() => expect(putBodies.some((b) => b.terminal_theme === 'tokyo-night')).toBe(true));
      expect(preview.style.backgroundColor).toBe('rgb(26, 27, 38)');
      expect(preview.style.color).toBe('rgb(192, 202, 245)');
    } finally {
      useNexStore.setState({
        locale: prevLocale,
        mainView: prevMainView,
        settingsSection: prevSection,
        preferences: prevPrefs,
      });
      if (prevStyle === null) root.removeAttribute('style');
      else root.setAttribute('style', prevStyle);
      root.classList.toggle('dark', prevDark);
    }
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

  it('follows interface CSS variables in live terminals and updates on nex-theme-change', async () => {
    ghosttyMock.instances.length = 0;
    const prevPrefs = useNexStore.getState().preferences;
    const prevConnected = wsClient.connected;
    const prevOnPTYOutput = wsClient.onPTYOutput;
    const prevOnStatus = wsClient.onStatus;
    const prevRequestRPC = wsClient.requestRPC;
    const prevSendEnvelope = wsClient.sendEnvelope;
    const prevSendPTYStdin = wsClient.sendPTYStdin;
    const root = document.documentElement;
    const prevStyle = root.getAttribute('style');
    const prevDark = root.classList.contains('dark');
    try {
      wsClient.connected = true;
      wsClient.onPTYOutput = () => () => {};
      wsClient.onStatus = () => () => {};
      wsClient.requestRPC = vi.fn(async () => ({ payload: {} })) as unknown as typeof wsClient.requestRPC;
      wsClient.sendEnvelope = vi.fn();
      wsClient.sendPTYStdin = vi.fn();
      root.classList.add('dark');
      root.style.setProperty('--color-background', '#101820');
      root.style.setProperty('--color-foreground', '#f0f4f8');
      root.style.setProperty('--color-accent', '#ff8800');
      root.style.setProperty('--color-card', '#1a2430');
      root.style.setProperty('--color-accent-soft', 'rgba(255, 136, 0, 0.2)');
      useNexStore.setState({ preferences: { ...prevPrefs, terminal_theme: 'interface' } });

      const { unmount } = render(<GhosttyTerminal ptyId="pty_interface_1" runnerId="run_1" />);
      await waitFor(() => expect(ghosttyMock.instances.length).toBe(1));
      const term = ghosttyMock.instances[0];
      const initialTheme = term.options.theme as Record<string, string>;
      expect(initialTheme.background).toBe('#101820');
      expect(initialTheme.foreground).toBe('#f0f4f8');
      expect(initialTheme.cursor).toBe('#ff8800');
      expect(initialTheme.cursorAccent).toBe('#1a2430');
      expect(initialTheme.selectionBackground).toBe('rgba(255, 136, 0, 0.2)');
      expect(initialTheme.blue).toBe('#ff8800');

      act(() => {
        root.style.setProperty('--color-background', '#202830');
        root.style.setProperty('--color-accent', '#00ccff');
        window.dispatchEvent(new Event('nex-theme-change'));
      });
      await waitFor(() =>
        expect((term.lastRendererTheme as Record<string, string> | undefined)?.background).toBe('#202830'),
      );
      expect((term.lastRendererTheme as Record<string, string>).cursor).toBe('#00ccff');
      expect(screen.getByTestId('ghostty-terminal-container').style.backgroundColor).toBe('rgb(32, 40, 48)');

      // An explicit palette still wins over the interface theme.
      act(() => {
        useNexStore.setState({
          preferences: { ...useNexStore.getState().preferences, terminal_theme: 'tokyo-night' },
        });
      });
      await waitFor(() =>
        expect((term.lastRendererTheme as Record<string, string> | undefined)?.background).toBe('#1a1b26'),
      );
      expect((term.lastRendererTheme as Record<string, string>).foreground).toBe('#c0caf5');
      unmount();
    } finally {
      wsClient.connected = prevConnected;
      wsClient.onPTYOutput = prevOnPTYOutput;
      wsClient.onStatus = prevOnStatus;
      wsClient.requestRPC = prevRequestRPC;
      wsClient.sendEnvelope = prevSendEnvelope;
      wsClient.sendPTYStdin = prevSendPTYStdin;
      useNexStore.setState({ preferences: prevPrefs });
      if (prevStyle === null) root.removeAttribute('style');
      else root.setAttribute('style', prevStyle);
      root.classList.toggle('dark', prevDark);
    }
  });

  it('scopes bottom terminal panel visibility and tabs per conversation session', async () => {
    const prevConnected = wsClient.connected;
    const prevRequestRPC = wsClient.requestRPC;
    const prevSendEnvelope = wsClient.sendEnvelope;
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/events') || url.includes('/telemetry') || url.includes('/api/v1/sessions')) {
        return new Response(JSON.stringify([]), { status: 200 });
      }
      return new Response(JSON.stringify({}), { status: 200 });
    });

    let ptyCounter = 0;
    wsClient.connected = true;
    wsClient.requestRPC = vi.fn(async () => ({
      type: 'pty.opened',
      payload: { pty_id: `p${++ptyCounter}_abcdef1234`, title: 'Nex' },
    })) as unknown as typeof wsClient.requestRPC;
    const sentEnvelopes: Array<{ type: string; payload: unknown }> = [];
    wsClient.sendEnvelope = vi.fn((type: string, payload: unknown) => {
      sentEnvelopes.push({ type, payload });
    }) as unknown as typeof wsClient.sendEnvelope;

    const now = Date.now();
    const mkSession = (id: string) => ({
      id,
      runner_id: 'run_1',
      depth: 0,
      title: id,
      workspace_path: '/tmp',
      agent_profile_slug: 'main',
      model_id: 'm1',
      provider_id: 'p1',
      thinking_effort: '',
      permission_mode: 'interactive' as const,
      status: 'idle' as const,
      latest_context_tokens: 0,
      context_window_limit: 200000,
      created_at: now,
      updated_at: now,
      last_active_at: now,
    });

    try {
      useNexStore.setState({
        selectedRunnerId: 'run_1',
        activeSessionId: 'sess_a',
        sessions: [mkSession('sess_a'), mkSession('sess_b')],
        showBottomPanel: false,
        bottomTerminals: [],
        activeBottomTermId: '',
        bottomTerminalBySession: {},
      });

      // Open bottom terminal in sess_a
      await useNexStore.getState().spawnBottomTerminal();
      expect(useNexStore.getState().showBottomPanel).toBe(true);
      expect(useNexStore.getState().bottomTerminals).toHaveLength(1);
      const sessATermId = useNexStore.getState().bottomTerminals[0].id;
      const sessAPtyId = useNexStore.getState().bottomTerminals[0].ptyId;

      // Switch to sess_b -> panel must hide and show no terminals from sess_a
      await useNexStore.getState().selectSession('sess_b');
      expect(useNexStore.getState().activeSessionId).toBe('sess_b');
      expect(useNexStore.getState().showBottomPanel).toBe(false);
      expect(useNexStore.getState().bottomTerminals).toHaveLength(0);
      expect(useNexStore.getState().activeBottomTermId).toBe('');

      // Open a separate terminal in sess_b
      await useNexStore.getState().spawnBottomTerminal();
      expect(useNexStore.getState().showBottomPanel).toBe(true);
      expect(useNexStore.getState().bottomTerminals).toHaveLength(1);
      const sessBTermId = useNexStore.getState().bottomTerminals[0].id;
      expect(sessBTermId).not.toBe(sessATermId);

      // Switch back to sess_a -> restores sess_a's terminal panel and tabs
      await useNexStore.getState().selectSession('sess_a');
      expect(useNexStore.getState().showBottomPanel).toBe(true);
      expect(useNexStore.getState().bottomTerminals).toHaveLength(1);
      expect(useNexStore.getState().bottomTerminals[0].id).toBe(sessATermId);
      expect(useNexStore.getState().activeBottomTermId).toBe(sessATermId);

      // Starting a new conversation hides the terminal panel
      useNexStore.getState().startNewSession();
      expect(useNexStore.getState().activeSessionId).toBe('');
      expect(useNexStore.getState().showBottomPanel).toBe(false);
      expect(useNexStore.getState().bottomTerminals).toHaveLength(0);

      // Deleting sess_a closes its cached PTY and clears its saved terminal state
      const origRefresh = useNexStore.getState().refreshInitialData;
      useNexStore.setState({ refreshInitialData: vi.fn(async () => {}) });
      try {
        await useNexStore.getState().deleteSession('sess_a');
      } finally {
        useNexStore.setState({ refreshInitialData: origRefresh });
      }
      expect(sentEnvelopes.some((e) => e.type === 'pty.close' && (e.payload as { pty_id?: string })?.pty_id === sessAPtyId)).toBe(true);
      expect(useNexStore.getState().bottomTerminalBySession.sess_a).toBeUndefined();

      // sess_b still retains its own terminal
      await useNexStore.getState().selectSession('sess_b');
      expect(useNexStore.getState().showBottomPanel).toBe(true);
      expect(useNexStore.getState().bottomTerminals).toHaveLength(1);
      expect(useNexStore.getState().bottomTerminals[0].id).toBe(sessBTermId);
    } finally {
      wsClient.connected = prevConnected;
      wsClient.requestRPC = prevRequestRPC;
      wsClient.sendEnvelope = prevSendEnvelope;
      fetchSpy.mockRestore();
      useNexStore.setState({
        activeSessionId: '',
        sessions: [],
        showBottomPanel: false,
        bottomTerminals: [],
        activeBottomTermId: '',
        bottomTerminalBySession: {},
      });
    }
  });

  it('defines high-contrast selectionBackground and selectionForeground for every terminal theme', () => {
    const parseHex = (hex: string) => {
      const clean = hex.replace('#', '');
      return [
        Number.parseInt(clean.slice(0, 2), 16) / 255,
        Number.parseInt(clean.slice(2, 4), 16) / 255,
        Number.parseInt(clean.slice(4, 6), 16) / 255,
      ];
    };
    const relLum = (hex: string) => {
      const [r, g, b] = parseHex(hex).map((c) => (c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4));
      return 0.2126 * r + 0.7152 * g + 0.0722 * b;
    };
    const contrast = (a: string, b: string) => {
      const la = relLum(a);
      const lb = relLum(b);
      return (Math.max(la, lb) + 0.05) / (Math.min(la, lb) + 0.05);
    };

    for (const preset of TERMINAL_THEMES) {
      expect(preset.theme.selectionBackground, `${preset.id} selectionBackground`).toBeTruthy();
      expect(preset.theme.selectionForeground, `${preset.id} selectionForeground`).toBeTruthy();
      expect(
        contrast(preset.theme.selectionForeground!, preset.theme.selectionBackground!),
        `${preset.id} selection fg/bg contrast`,
      ).toBeGreaterThanOrEqual(4.5);
    }
  });

  it('resolves the interface terminal theme from root CSS variables and keeps explicit presets', () => {
    const root = document.documentElement;
    const prevStyle = root.getAttribute('style');
    const prevDark = root.classList.contains('dark');
    try {
      root.classList.add('dark');
      root.style.setProperty('--color-background', '#101820');
      root.style.setProperty('--color-foreground', '#f0f4f8');
      root.style.setProperty('--color-accent', '#ff8800');
      root.style.setProperty('--color-card', '#1a2430');
      root.style.setProperty('--color-accent-soft', 'rgba(255, 136, 0, 0.2)');

      const preset = resolveTerminalTheme(INTERFACE_TERMINAL_THEME_ID);
      expect(preset.id).toBe('interface');
      expect(preset.theme.background).toBe('#101820');
      expect(preset.theme.foreground).toBe('#f0f4f8');
      expect(preset.theme.cursor).toBe('#ff8800');
      expect(preset.theme.cursorAccent).toBe('#1a2430');
      expect(preset.theme.selectionBackground).toBe('rgba(255, 136, 0, 0.2)');
      expect(preset.theme.selectionForeground).toBe('#f0f4f8');
      expect(preset.theme.blue).toBe('#ff8800');
      expect(preset.theme.brightBlue).toBe('#ff8800');

      // Reuse the cached preset while the variables are unchanged, and rebuild on change.
      expect(resolveTerminalTheme(INTERFACE_TERMINAL_THEME_ID)).toBe(preset);
      root.style.setProperty('--color-background', '#202830');
      const updated = resolveTerminalTheme(INTERFACE_TERMINAL_THEME_ID);
      expect(updated).not.toBe(preset);
      expect(updated.theme.background).toBe('#202830');

      // Explicit palettes are untouched and unknown ids still fall back to Nex Dark.
      expect(resolveTerminalTheme('tokyo-night').theme.background).toBe('#1a1b26');
      expect(resolveTerminalTheme('unknown-theme').id).toBe('nex-dark');

      root.removeAttribute('style');
      root.classList.remove('dark');
      const lightFallback = resolveTerminalTheme(INTERFACE_TERMINAL_THEME_ID);
      expect(lightFallback.theme.background).toBe('#ffffff');
      expect(lightFallback.theme.cursor).toBe('#2563eb');
    } finally {
      if (prevStyle === null) root.removeAttribute('style');
      else root.setAttribute('style', prevStyle);
      root.classList.toggle('dark', prevDark);
    }
  });

  it('isolates Ghostty WASM instances per terminal, suppresses native caret, and resets history in-place', async () => {
    ghosttyMock.instances.length = 0;
    ghosttyMock.wasmLoads = 0;
    const prevConnected = wsClient.connected;
    const prevOnPTYOutput = wsClient.onPTYOutput;
    const prevOnStatus = wsClient.onStatus;
    const prevRequestRPC = wsClient.requestRPC;
    const prevSendEnvelope = wsClient.sendEnvelope;
    const prevSendPTYStdin = wsClient.sendPTYStdin;

    try {
      wsClient.connected = true;
      wsClient.onPTYOutput = () => () => {};
      wsClient.onStatus = () => () => {};
      wsClient.requestRPC = vi.fn(async () => ({
        type: 'pty.opened',
        payload: { history: btoa('hello\r\n'), history_only: true },
      })) as unknown as typeof wsClient.requestRPC;
      wsClient.sendEnvelope = vi.fn();
      wsClient.sendPTYStdin = vi.fn();

      const first = render(<GhosttyTerminal key="run_1:pty_iso_1" ptyId="pty_iso_1" runnerId="run_1" />);
      await waitFor(() => expect(ghosttyMock.instances.length).toBe(1));

      const container = screen.getByTestId('ghostty-terminal-container');
      expect(container.className).toContain('nex-ghostty-terminal');
      expect(container.className).toContain('caret-transparent');
      expect(container.className).toContain('outline-none');
      expect(container.className).toContain('relative');
      expect(container.style.caretColor).toBe('transparent');

      const term1 = ghosttyMock.instances[0];
      await waitFor(() => expect(term1.writes.length).toBeGreaterThanOrEqual(2));
      expect(term1.resetCount).toBe(0);
      expect(term1.writes[0]).toBe('\x1bc\x1b[3J');
      expect(new TextDecoder().decode(term1.writes[1] as Uint8Array)).toBe('hello\r\n');

      first.unmount();

      const second = render(<GhosttyTerminal key="run_1:pty_iso_2" ptyId="pty_iso_2" runnerId="run_1" />);
      await waitFor(() => expect(ghosttyMock.instances.length).toBe(2));
      const term2 = ghosttyMock.instances[1];
      expect(ghosttyMock.wasmLoads).toBe(2);
      expect(term1.options.ghostty).toBeDefined();
      expect(term2.options.ghostty).toBeDefined();
      expect(term2.options.ghostty).not.toBe(term1.options.ghostty);
      second.unmount();
    } finally {
      wsClient.connected = prevConnected;
      wsClient.onPTYOutput = prevOnPTYOutput;
      wsClient.onStatus = prevOnStatus;
      wsClient.requestRPC = prevRequestRPC;
      wsClient.sendEnvelope = prevSendEnvelope;
      wsClient.sendPTYStdin = prevSendPTYStdin;
    }
  });

  it('keeps unsaved font and terminal drafts across preference refreshes and instant toggles', async () => {
    const prevPrefs = useNexStore.getState().preferences;
    const prevLocale = useNexStore.getState().locale;
    const prevMainView = useNexStore.getState().mainView;
    const prevSection = useNexStore.getState().settingsSection;
    const basePrefs: UserPreferences = {
      ...prevPrefs,
      theme: 'dark',
      accent_color: 'cobalt',
      font_family: 'Inter, sans-serif',
      mono_font_family: 'JetBrains Mono, monospace',
      expand_thinking: false,
      show_live_process: false,
      runner_badge_style: 'tinted',
      terminal_theme: 'nex-dark',
      terminal_font_size: 13,
      terminal_cursor_style: 'block',
      terminal_cursor_blink: true,
      terminal_scrollback: 10000,
      terminal_smooth_scroll: true,
      terminal_shell: 'auto',
    };
    let serverPrefs: UserPreferences = { ...basePrefs };
    const putBodies: Array<Record<string, unknown>> = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      const method = (init?.method || 'GET').toUpperCase();
      const okJson = (data: unknown) =>
        new Response(JSON.stringify(data), { status: 200, headers: { 'Content-Type': 'application/json' } });
      if (url.includes('/api/v1/preferences') && method === 'PUT') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        putBodies.push(body);
        serverPrefs = { ...serverPrefs, ...body } as unknown as UserPreferences;
        return okJson(body);
      }
      if (url.includes('/api/v1/preferences')) {
        return okJson(serverPrefs);
      }
      return okJson([]);
    });

    try {
      useNexStore.setState({
        locale: 'zh-CN',
        mainView: 'settings',
        settingsSection: 'appearance',
        preferences: { ...basePrefs },
      });
      render(<SettingsPage />);

      const sansPlaceholder = 'Inter, system-ui, sans-serif';
      const monoPlaceholder = 'JetBrains Mono, Menlo, monospace';
      fireEvent.change(screen.getByPlaceholderText(sansPlaceholder), { target: { value: 'Draft Sans' } });
      fireEvent.change(screen.getByPlaceholderText(monoPlaceholder), { target: { value: 'Draft Mono' } });
      fireEvent.click(screen.getByTestId('terminal-shell-zsh'));
      fireEvent.change(screen.getByTestId('terminal-font-size-range'), { target: { value: '19' } });
      fireEvent.click(screen.getByTestId('terminal-cursor-style-underline'));
      fireEvent.click(screen.getByTestId('terminal-cursor-blink-toggle'));
      fireEvent.change(screen.getByTestId('terminal-scrollback-input'), { target: { value: '3300' } });
      fireEvent.click(screen.getByTestId('terminal-smooth-scroll-toggle'));

      const assertDrafts = () => {
        expect((screen.getByPlaceholderText(sansPlaceholder) as HTMLInputElement).value).toBe('Draft Sans');
        expect((screen.getByPlaceholderText(monoPlaceholder) as HTMLInputElement).value).toBe('Draft Mono');
        expect(screen.getByTestId('terminal-settings-preview').style.fontSize).toBe('19px');
        const cursor = screen.getByTestId('terminal-preview-cursor');
        expect(cursor.getAttribute('data-cursor-style')).toBe('underline');
        expect(cursor.className).toContain('nex-term-cursor-static');
        expect((screen.getByTestId('terminal-scrollback-input') as HTMLInputElement).value).toBe('3300');
        expect(screen.getByTestId('terminal-shell-zsh').className).toContain('bg-background');
      };
      assertDrafts();

      await act(async () => {
        fireEvent.click(screen.getByTestId('terminal-theme-tokyo-night'));
      });
      assertDrafts();

      await act(async () => {
        fireEvent.click(screen.getByTestId('appearance-show-live-process-toggle'));
      });
      assertDrafts();

      await act(async () => {
        fireEvent.click(screen.getByTestId('appearance-runner-badge-neutral'));
      });
      assertDrafts();
      expect(putBodies.some((b) => b.terminal_theme === 'tokyo-night')).toBe(true);
      expect(putBodies.some((b) => b.show_live_process === true)).toBe(true);
      expect(putBodies.some((b) => b.runner_badge_style === 'neutral')).toBe(true);

      // A fresh preferences object with the same server values must not clobber drafts.
      await act(async () => {
        await useNexStore.getState().refreshInitialData();
      });
      assertDrafts();

      // A real server-side change only resyncs its own field.
      act(() => {
        useNexStore.setState({
          preferences: {
            ...useNexStore.getState().preferences,
            font_family: 'Server Sans',
            terminal_font_size: 16,
          },
        });
      });
      expect((screen.getByPlaceholderText(sansPlaceholder) as HTMLInputElement).value).toBe('Server Sans');
      expect(screen.getByTestId('terminal-settings-preview').style.fontSize).toBe('16px');
      expect((screen.getByPlaceholderText(monoPlaceholder) as HTMLInputElement).value).toBe('Draft Mono');
      expect(screen.getByTestId('terminal-preview-cursor').getAttribute('data-cursor-style')).toBe('underline');
      expect((screen.getByTestId('terminal-scrollback-input') as HTMLInputElement).value).toBe('3300');
      expect(screen.getByTestId('terminal-shell-zsh').className).toContain('bg-background');
    } finally {
      useNexStore.setState({
        locale: prevLocale,
        mainView: prevMainView,
        settingsSection: prevSection,
        preferences: prevPrefs,
      });
      applyDocumentTheme(prevPrefs.theme);
      applyDocumentAccent(prevPrefs.accent_color);
    }
  });

  it('preserves appearance drafts and shows a retryable error when saving fails', async () => {
    const prevPrefs = useNexStore.getState().preferences;
    const prevLocale = useNexStore.getState().locale;
    const prevMainView = useNexStore.getState().mainView;
    const prevSection = useNexStore.getState().settingsSection;
    const serverPrefs: UserPreferences = {
      ...prevPrefs,
      theme: 'dark',
      accent_color: 'cobalt',
      font_family: 'Inter, sans-serif',
      mono_font_family: 'JetBrains Mono, monospace',
      expand_thinking: false,
      show_live_process: false,
      runner_badge_style: 'tinted',
      terminal_theme: 'nex-dark',
      terminal_font_size: 13,
      terminal_cursor_style: 'block',
      terminal_cursor_blink: true,
      terminal_scrollback: 10000,
      terminal_smooth_scroll: true,
      terminal_shell: 'auto',
    };
    const putBodies: Array<Record<string, unknown>> = [];
    let failNextPut = true;
    let getPrefsCalls = 0;
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      const method = (init?.method || 'GET').toUpperCase();
      const okJson = (data: unknown) =>
        new Response(JSON.stringify(data), { status: 200, headers: { 'Content-Type': 'application/json' } });
      if (url.includes('/api/v1/preferences') && method === 'PUT') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        putBodies.push(body);
        if (failNextPut) {
          failNextPut = false;
          return new Response('preferences write failed', { status: 500 });
        }
        return okJson(body);
      }
      if (url.includes('/api/v1/preferences')) {
        getPrefsCalls += 1;
        return okJson(serverPrefs);
      }
      return okJson([]);
    });

    try {
      useNexStore.setState({
        locale: 'zh-CN',
        mainView: 'settings',
        settingsSection: 'appearance',
        preferences: { ...serverPrefs },
      });
      render(<SettingsPage />);

      const sansPlaceholder = 'Inter, system-ui, sans-serif';
      fireEvent.change(screen.getByPlaceholderText(sansPlaceholder), { target: { value: 'Retry Sans' } });
      fireEvent.change(screen.getByTestId('terminal-font-size-range'), { target: { value: '20' } });
      fireEvent.change(screen.getByTestId('terminal-scrollback-input'), { target: { value: '4200' } });
      fireEvent.click(screen.getByTestId('terminal-shell-zsh'));

      await act(async () => {
        fireEvent.click(screen.getByTestId('appearance-save-btn'));
      });
      const errorToast = screen.getByTestId('settings-flash-toast');
      expect(errorToast.textContent).toContain('保存失败');
      expect(errorToast.textContent).toContain('500');
      expect(errorToast.textContent).not.toContain('已保存');
      // Failed save must not refresh preferences and must keep every draft for retry.
      expect(getPrefsCalls).toBe(0);
      expect((screen.getByPlaceholderText(sansPlaceholder) as HTMLInputElement).value).toBe('Retry Sans');
      expect(screen.getByTestId('terminal-settings-preview').style.fontSize).toBe('20px');
      expect((screen.getByTestId('terminal-scrollback-input') as HTMLInputElement).value).toBe('4200');
      expect(screen.getByTestId('terminal-shell-zsh').className).toContain('bg-background');
      expect((screen.getByTestId('appearance-save-btn') as HTMLButtonElement).disabled).toBe(false);

      await act(async () => {
        fireEvent.click(screen.getByTestId('appearance-save-btn'));
      });
      expect(putBodies.length).toBe(2);
      expect(screen.getByTestId('settings-flash-toast').textContent).toContain('已保存');
      expect(putBodies[1].font_family).toBe('Retry Sans');
      expect(putBodies[1].terminal_font_size).toBe(20);
      expect(putBodies[1].terminal_scrollback).toBe(4200);
      expect(putBodies[1].terminal_shell).toBe('zsh');
    } finally {
      useNexStore.setState({
        locale: prevLocale,
        mainView: prevMainView,
        settingsSection: prevSection,
        preferences: prevPrefs,
      });
      applyDocumentTheme(prevPrefs.theme);
      applyDocumentAccent(prevPrefs.accent_color);
    }
  });

  it('rolls back and reports errors when instant appearance switches fail', async () => {
    const prevPrefs = useNexStore.getState().preferences;
    const prevLocale = useNexStore.getState().locale;
    const prevMainView = useNexStore.getState().mainView;
    const prevSection = useNexStore.getState().settingsSection;
    const prevAccentAttr = document.documentElement.getAttribute('data-accent');
    const prevDarkClass = document.documentElement.classList.contains('dark');
    const basePrefs: UserPreferences = {
      ...prevPrefs,
      theme: 'light',
      accent_color: 'cobalt',
      show_live_process: false,
      runner_badge_style: 'tinted',
      terminal_theme: 'nex-dark',
      terminal_font_size: 13,
      terminal_cursor_style: 'block',
      terminal_cursor_blink: true,
      terminal_scrollback: 10000,
      terminal_smooth_scroll: true,
      terminal_shell: 'auto',
    };
    let rejectPut: ((reason?: unknown) => void) | null = null;
    const putBodies: Array<Record<string, unknown>> = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation((input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      const method = (init?.method || 'GET').toUpperCase();
      if (url.includes('/api/v1/preferences') && method === 'PUT') {
        putBodies.push(JSON.parse(String(init?.body || '{}')) as Record<string, unknown>);
        return new Promise<Response>((_, reject) => {
          rejectPut = reject;
        });
      }
      return Promise.resolve(
        new Response(JSON.stringify({}), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        }),
      );
    });

    const startPendingToggle = async (trigger: () => void) => {
      trigger();
      await waitFor(() => expect(rejectPut).not.toBeNull());
    };
    const rejectPendingToggle = async () => {
      const reject = rejectPut as ((reason?: unknown) => void) | null;
      rejectPut = null;
      await act(async () => {
        reject?.(new Error('API 500: write failed'));
      });
    };

    try {
      applyDocumentTheme('light');
      applyDocumentAccent('cobalt');
      useNexStore.setState({
        locale: 'zh-CN',
        mainView: 'settings',
        settingsSection: 'appearance',
        preferences: { ...basePrefs },
      });
      render(<SettingsPage />);

      await startPendingToggle(() => fireEvent.click(screen.getByTestId('appearance-show-live-process-toggle')));
      expect(screen.getByTestId('appearance-show-live-process-toggle').getAttribute('aria-checked')).toBe('true');
      await rejectPendingToggle();
      expect(screen.getByTestId('appearance-show-live-process-toggle').getAttribute('aria-checked')).toBe('false');
      expect(useNexStore.getState().preferences.show_live_process).toBe(false);
      expect(screen.getByTestId('settings-flash-toast').textContent).toContain('更新失败');
      expect(screen.getByTestId('settings-flash-toast').textContent).toContain('API 500');

      await startPendingToggle(() => fireEvent.click(screen.getByTestId('appearance-runner-badge-neutral')));
      expect(screen.getByTestId('appearance-runner-badge-neutral').className).toContain('bg-background');
      await rejectPendingToggle();
      expect(useNexStore.getState().preferences.runner_badge_style).toBe('tinted');
      expect(screen.getByTestId('appearance-runner-badge-tinted').className).toContain('bg-background');

      await startPendingToggle(() => fireEvent.click(screen.getByTestId('terminal-theme-tokyo-night')));
      expect(useNexStore.getState().preferences.terminal_theme).toBe('tokyo-night');
      await rejectPendingToggle();
      expect(useNexStore.getState().preferences.terminal_theme).toBe('nex-dark');
      expect(screen.getByTestId('terminal-theme-nex-dark').className).toContain('border-brand-blue');
      expect(screen.getByTestId('terminal-theme-tokyo-night').className).not.toContain('border-brand-blue');

      await startPendingToggle(() => fireEvent.click(screen.getByTestId('appearance-accent-emerald')));
      expect(document.documentElement.getAttribute('data-accent')).toBe('emerald');
      expect(useNexStore.getState().preferences.accent_color).toBe('emerald');
      await rejectPendingToggle();
      expect(document.documentElement.getAttribute('data-accent')).toBe('cobalt');
      expect(useNexStore.getState().preferences.accent_color).toBe('cobalt');
      expect(screen.getByTestId('appearance-accent-cobalt').className).toContain('border-accent');
      expect(putBodies.length).toBe(4);
    } finally {
      useNexStore.setState({
        locale: prevLocale,
        mainView: prevMainView,
        settingsSection: prevSection,
        preferences: prevPrefs,
      });
      if (prevAccentAttr === null) {
        document.documentElement.removeAttribute('data-accent');
      } else {
        document.documentElement.setAttribute('data-accent', prevAccentAttr);
      }
      document.documentElement.classList.toggle('dark', prevDarkClass);
    }
  });
});
