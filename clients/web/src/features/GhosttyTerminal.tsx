import { useEffect, useRef, useState } from 'react';
import { useNexStore } from '../core/store';
import { resolveTerminalPrefs, TERMINAL_SMOOTH_SCROLL_DURATION_MS } from '../core/terminalPrefs';
import {
  INTERFACE_TERMINAL_THEME_ID,
  resolveTerminalTheme,
  useInterfaceTerminalTheme,
} from '../core/terminalThemes';
import { wsClient } from '../core/wsClient';

let ghosttyModulePromise: Promise<typeof import('ghostty-web')> | null = null;

async function loadIsolatedGhostty() {
  if (!ghosttyModulePromise) {
    ghosttyModulePromise = import('ghostty-web');
  }
  const mod = await ghosttyModulePromise;
  // Allocate a dedicated Ghostty WASM instance per terminal mount so unzeroed
  // cell buffers freed by a previous conversation's terminal can never flash
  // onto a newly opened terminal. Fall back to mod.init() when running under
  // unit-test mocks that don't expose Ghostty.load.
  if (typeof mod.Ghostty?.load === 'function') {
    const ghosttyInstance = await mod.Ghostty.load();
    return { mod, ghosttyInstance };
  }
  await mod.init();
  return { mod, ghosttyInstance: undefined };
}

type GhosttyModule = Awaited<ReturnType<typeof loadIsolatedGhostty>>['mod'];
type GhosttyTermInstance = InstanceType<GhosttyModule['Terminal']>;
type GhosttyFitAddonInstance = InstanceType<GhosttyModule['FitAddon']>;

export function GhosttyTerminal({
  ptyId,
  runnerId,
  visible = true,
}: {
  ptyId: string;
  runnerId: string;
  visible?: boolean;
}) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const termRef = useRef<GhosttyTermInstance | null>(null);
  const fitAddonRef = useRef<GhosttyFitAddonInstance | null>(null);
  const visibleRef = useRef(visible);
  visibleRef.current = visible;

  const terminalThemeId = useNexStore((s) => s.preferences.terminal_theme);
  const monoFont = useNexStore((s) => s.preferences.mono_font_family);
  const interfaceTheme = useInterfaceTerminalTheme();
  const resolvedTheme =
    terminalThemeId === INTERFACE_TERMINAL_THEME_ID
      ? interfaceTheme
      : resolveTerminalTheme(terminalThemeId);
  const themeRef = useRef(resolvedTheme.theme);
  themeRef.current = resolvedTheme.theme;
  const fontRef = useRef(monoFont || 'JetBrains Mono, Menlo, Consolas, monospace');
  fontRef.current = monoFont || 'JetBrains Mono, Menlo, Consolas, monospace';

  const terminalFontSize = useNexStore((s) => s.preferences.terminal_font_size);
  const terminalCursorStyle = useNexStore((s) => s.preferences.terminal_cursor_style);
  const terminalCursorBlink = useNexStore((s) => s.preferences.terminal_cursor_blink);
  const terminalScrollback = useNexStore((s) => s.preferences.terminal_scrollback);
  const terminalSmoothScroll = useNexStore((s) => s.preferences.terminal_smooth_scroll);
  const terminalPrefs = resolveTerminalPrefs({
    terminal_font_size: terminalFontSize,
    terminal_cursor_style: terminalCursorStyle,
    terminal_cursor_blink: terminalCursorBlink,
    terminal_scrollback: terminalScrollback,
    terminal_smooth_scroll: terminalSmoothScroll,
  });
  const terminalPrefsRef = useRef(terminalPrefs);
  terminalPrefsRef.current = terminalPrefs;

  const [fallbackMode, setFallbackMode] = useState<string | null>(null);

  useEffect(() => {
    const el = containerRef.current;
    if (!el || !ptyId) return;

    let disposed = false;
    let unsubOutput: (() => void) | null = null;
    let unsubStatus: (() => void) | null = null;
    let resizeObs: ResizeObserver | null = null;
    let resizeTimer: number | null = null;
    let settleTimer: number | null = null;
    let termInstance: GhosttyTermInstance | null = null;
    let lastSentCols = 0;
    let lastSentRows = 0;
    // Set once ghostty is ready; replays the Runner ring buffer after layout settles.
    let scheduleSettleReplay: (() => void) | null = null;

    const sendResizeIfNeeded = (cols: number, rows: number) => {
      if (cols < 2 || rows < 2) return;
      if (cols === lastSentCols && rows === lastSentRows) return;
      lastSentCols = cols;
      lastSentRows = rows;
      wsClient.sendEnvelope('pty.resize', { pty_id: ptyId, cols, rows }, { runner_id: runnerId });
      scheduleSettleReplay?.();
    };

    loadIsolatedGhostty()
      .then(({ mod: ghostty, ghosttyInstance }) => {
        if (disposed || !containerRef.current) return;
        const initialPrefs = terminalPrefsRef.current;
        const term = new ghostty.Terminal({
          ...(ghosttyInstance ? { ghostty: ghosttyInstance } : {}),
          fontSize: initialPrefs.fontSize,
          fontFamily: fontRef.current,
          cursorBlink: initialPrefs.cursorBlink,
          cursorStyle: initialPrefs.cursorStyle,
          scrollback: initialPrefs.scrollback,
          smoothScrollDuration: initialPrefs.smoothScroll ? TERMINAL_SMOOTH_SCROLL_DURATION_MS : 0,
          theme: themeRef.current,
        });
        const fitAddon = new ghostty.FitAddon();
        term.loadAddon(fitAddon);
        term.open(containerRef.current);
        if (!ghosttyInstance) {
          term.write('\x1bc\x1b[3J');
        }

        termInstance = term;
        termRef.current = term;
        fitAddonRef.current = fitAddon;

        const safeFit = () => {
          const target = containerRef.current;
          if (!target || disposed || !visibleRef.current) return;
          if (target.clientWidth < 20 || target.clientHeight < 20) return;
          try {
            fitAddon.fit();
          } catch {
            // ignore transient layout resize
          }
        };

        safeFit();

        term.onData((data: string) => {
          wsClient.sendPTYStdin(ptyId, data);
        });

        term.onResize(({ cols, rows }: { cols: number; rows: number }) => {
          sendResizeIfNeeded(cols, rows);
        });

        // Buffer incoming live PTY chunks while re-attach RPC is in flight so
        // RingBuffer history replays cleanly before live deltas without losing bytes.
        let attaching = true;
        let attachSeq = 0;
        let pendingChunks: Uint8Array[] = [];

        const flushPendingChunks = () => {
          attaching = false;
          if (pendingChunks.length === 0) return;
          for (const chunk of pendingChunks) {
            term.write(chunk);
          }
          pendingChunks = [];
        };

        unsubOutput = wsClient.onPTYOutput(ptyId, (bytes: Uint8Array) => {
          if (disposed) return;
          if (attaching) {
            pendingChunks.push(bytes);
          } else {
            term.write(bytes);
          }
        });

        const attachPTY = () => {
          if (disposed || !wsClient.connected) {
            flushPendingChunks();
            return;
          }
          const seq = ++attachSeq;
          attaching = true;
          const cols = Math.max(2, term.cols || 100);
          const rows = Math.max(2, term.rows || 24);
          wsClient
            .requestRPC<
              { pty_id: string; cols: number; rows: number },
              { history?: string; history_only?: boolean }
            >(
              'pty.open',
              { pty_id: ptyId, cols, rows },
              { runner_id: runnerId },
            )
            .then((resp) => {
              if (disposed || seq !== attachSeq) return;
              if (resp.payload?.history) {
                try {
                  const raw = Uint8Array.from(atob(resp.payload.history), (c) => c.charCodeAt(0));
                  // Reset in-place via RIS + clear scrollback instead of term.reset():
                  // ghostty-web's term.reset() frees and reallocates wasmTerm on the same
                  // WASM heap (re-exposing stale cells) and leaves SelectionManager holding
                  // the freed wasmTerm reference.
                  term.write('\x1bc\x1b[3J');
                  term.write(raw);
                } catch {
                  // ignore malformed base64 history
                }
              }
              if (resp.payload?.history_only) {
                // The Runner holds live output while the snapshot is in flight, so every chunk
                // buffered before this reply is already inside `history` — dropping it avoids
                // duplicating the start of the prompt/output on screen.
                pendingChunks = [];
                attaching = false;
              } else {
                flushPendingChunks();
              }
              safeFit();
              sendResizeIfNeeded(term.cols, term.rows);
            })
            .catch(() => {
              if (disposed || seq !== attachSeq) return;
              flushPendingChunks();
            });
        };

        // ghostty-web cannot reflow already-drawn glyphs when the terminal is resized, so a
        // terminal fitted while the bottom panel animates open (or while dragging the panel /
        // window) keeps stale prompt fragments on screen. Once the size stops changing, re-attach
        // to replay the Runner ring buffer at the final size — the same thing a remount does.
        scheduleSettleReplay = () => {
          if (settleTimer !== null) window.clearTimeout(settleTimer);
          settleTimer = window.setTimeout(() => {
            settleTimer = null;
            if (!disposed && visibleRef.current) attachPTY();
          }, 320);
        };

        attachPTY();

        unsubStatus = wsClient.onStatus((connected) => {
          if (connected && !disposed) {
            attachPTY();
          }
        });

        if (typeof ResizeObserver !== 'undefined') {
          resizeObs = new ResizeObserver(() => {
            if (resizeTimer !== null) window.clearTimeout(resizeTimer);
            resizeTimer = window.setTimeout(() => {
              resizeTimer = null;
              safeFit();
            }, 60);
          });
          resizeObs.observe(containerRef.current);
        }

        if (visibleRef.current) {
          term.focus();
        }
      })
      .catch((err) => {
        if (!disposed) {
          setFallbackMode(`Terminal unavailable in current environment (${(err as Error).message})`);
        }
      });

    return () => {
      disposed = true;
      scheduleSettleReplay = null;
      if (resizeTimer !== null) window.clearTimeout(resizeTimer);
      if (settleTimer !== null) window.clearTimeout(settleTimer);
      unsubOutput?.();
      unsubStatus?.();
      resizeObs?.disconnect();
      termRef.current = null;
      fitAddonRef.current = null;
      termInstance?.dispose();
    };
  }, [ptyId, runnerId]);

  useEffect(() => {
    if (!visible || !ptyId) return;
    const refitAndFocus = () => {
      const target = containerRef.current;
      const term = termRef.current;
      const fitAddon = fitAddonRef.current;
      if (!target || !term || !fitAddon) return;
      if (target.clientWidth < 20 || target.clientHeight < 20) return;
      try {
        fitAddon.fit();
      } catch {
        // ignore transient layout resize
      }
      term.focus();
    };
    refitAndFocus();
    const timer = window.setTimeout(refitAndFocus, 220);
    return () => window.clearTimeout(timer);
  }, [visible, ptyId]);

  useEffect(() => {
    const term = termRef.current;
    if (!term) return;
    const nextFont = monoFont || 'JetBrains Mono, Menlo, Consolas, monospace';
    term.renderer?.setTheme(resolvedTheme.theme);

    let fontChanged = false;
    if (term.options.fontFamily !== nextFont) {
      term.options.fontFamily = nextFont;
      fontChanged = true;
    }
    if (term.options.fontSize !== terminalPrefs.fontSize) {
      term.options.fontSize = terminalPrefs.fontSize;
      fontChanged = true;
    }
    if (term.options.cursorStyle !== terminalPrefs.cursorStyle) {
      term.options.cursorStyle = terminalPrefs.cursorStyle;
    }
    if (term.options.cursorBlink !== terminalPrefs.cursorBlink) {
      term.options.cursorBlink = terminalPrefs.cursorBlink;
    }
    const smoothDuration = terminalPrefs.smoothScroll ? TERMINAL_SMOOTH_SCROLL_DURATION_MS : 0;
    if (term.options.smoothScrollDuration !== smoothDuration) {
      term.options.smoothScrollDuration = smoothDuration;
    }

    if (!fontChanged) return;
    const timer = window.setTimeout(() => {
      const target = containerRef.current;
      const fitAddon = fitAddonRef.current;
      if (!target || target.clientWidth < 20 || target.clientHeight < 20) return;
      try {
        fitAddon?.fit();
      } catch {
        // ignore transient layout resize
      }
    }, 60);
    return () => window.clearTimeout(timer);
  }, [
    resolvedTheme,
    monoFont,
    terminalPrefs.fontSize,
    terminalPrefs.cursorStyle,
    terminalPrefs.cursorBlink,
    terminalPrefs.smoothScroll,
  ]);

  if (!ptyId) {
    return (
      <div className="flex h-full items-center justify-center text-xs text-zinc-500">
        Click + to launch a remote terminal session on the selected Runner
      </div>
    );
  }

  if (fallbackMode) {
    return <div className="p-3 font-mono text-xs text-zinc-400">{fallbackMode}</div>;
  }

  return (
    <div
      ref={containerRef}
      data-testid="ghostty-terminal-container"
      onClick={() => termRef.current?.focus()}
      style={{ backgroundColor: resolvedTheme.theme.background, caretColor: 'transparent' }}
      className="nex-ghostty-terminal relative h-full w-full overflow-hidden p-1 outline-none caret-transparent"
    />
  );
}
