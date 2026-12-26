import { useEffect, useMemo, useRef, useState } from 'react';
import { apiFetch, resolveApiBase } from '../core/protocol';
import { useNexStore } from '../core/store';

interface PluginHostFrameProps {
  pluginId: string;
  slot: 'rail' | 'workbench_tab';
  active?: boolean;
}

export function PluginHostFrame({ pluginId, slot, active = true }: PluginHostFrameProps) {
  const appPlugins = useNexStore((s) => s.appPlugins);
  const locale = useNexStore((s) => s.locale);
  const theme = useNexStore((s) => s.preferences.theme);
  const appendComposerRef = useNexStore((s) => s.appendComposerRef);
  const closePluginView = useNexStore((s) => s.closePluginView);
  const selectSession = useNexStore((s) => s.selectSession);
  const refreshSessions = useNexStore((s) => s.refreshSessions);

  const iframeRef = useRef<HTMLIFrameElement | null>(null);
  const revealTimerRef = useRef<number | null>(null);
  const plugin = useMemo(() => appPlugins.find((p) => p.id === pluginId), [appPlugins, pluginId]);

  const resolvedTheme = useMemo(() => {
    if (theme === 'light' || theme === 'dark') return theme;
    if (typeof document !== 'undefined' && document.documentElement.classList.contains('dark')) {
      return 'dark';
    }
    return 'light';
  }, [theme]);

  // Freeze the initial theme query param per plugin entry so live theme toggles update via
  // postMessage instead of tearing down and reloading the iframe.
  const bootThemeRef = useRef<{ key: string; theme: 'light' | 'dark' }>({
    key: `${pluginId}:${plugin?.manifest?.ui?.entry || ''}:${slot}`,
    theme: resolvedTheme,
  });
  const srcKey = `${pluginId}:${plugin?.manifest?.ui?.entry || ''}:${slot}`;
  if (bootThemeRef.current.key !== srcKey) {
    bootThemeRef.current = { key: srcKey, theme: resolvedTheme };
  }

  const iframeSrc = useMemo(() => {
    const entry = plugin?.manifest?.ui?.entry;
    if (!entry) return '';
    const params = new URLSearchParams({
      slot,
      theme: bootThemeRef.current.theme,
    });
    return `${resolveApiBase()}/api/v1/app-plugins/${encodeURIComponent(pluginId)}/assets/${entry}?${params.toString()}`;
  }, [pluginId, plugin?.manifest?.ui?.entry, slot]);

  const [iframeReady, setIframeReady] = useState(false);

  const scheduleRevealAfterPaint = (delayMs = 0) => {
    if (typeof window === 'undefined') {
      setIframeReady(true);
      return;
    }
    if (revealTimerRef.current !== null) {
      window.clearTimeout(revealTimerRef.current);
      revealTimerRef.current = null;
    }
    const reveal = () => {
      if (typeof window.requestAnimationFrame === 'function') {
        window.requestAnimationFrame(() => {
          window.requestAnimationFrame(() => setIframeReady(true));
        });
      } else {
        setIframeReady(true);
      }
    };
    if (delayMs > 0) {
      revealTimerRef.current = window.setTimeout(() => {
        revealTimerRef.current = null;
        reveal();
      }, delayMs);
    } else {
      reveal();
    }
  };

  useEffect(() => {
    setIframeReady(false);
    return () => {
      if (revealTimerRef.current !== null && typeof window !== 'undefined') {
        window.clearTimeout(revealTimerRef.current);
        revealTimerRef.current = null;
      }
    };
  }, [iframeSrc]);

  useEffect(() => {
    const win = iframeRef.current?.contentWindow;
    if (!win) return;
    win.postMessage(
      {
        type: 'nex.host.init',
        pluginId,
        slot,
        theme: resolvedTheme,
        locale,
      },
      '*',
    );
  }, [pluginId, slot, resolvedTheme, locale]);

  useEffect(() => {
    const onMessage = (e: MessageEvent) => {
      const iframeWin = iframeRef.current?.contentWindow;
      if (!iframeWin || e.source !== iframeWin) return;
      const msg = e.data as {
        type?: string;
        reqId?: string;
        method?: string;
        params?: Record<string, unknown>;
      };
      if (!msg || msg.type !== 'nex.rpc' || !msg.reqId || !msg.method) return;

      const reply = (ok: boolean, data?: unknown, error?: string) => {
        iframeWin.postMessage(
          {
            type: 'nex.rpc.result',
            reqId: msg.reqId,
            ok,
            data,
            error,
          },
          '*',
        );
      };

      if (msg.method === 'host.context') {
        reply(true, {
          pluginId,
          slot,
          theme: resolvedTheme,
          locale,
        });
        scheduleRevealAfterPaint(0);
        return;
      }

      if (msg.method === 'chat.insert') {
        const permitted =
          plugin?.manifest?.permissions?.includes('chat.insert') ||
          plugin?.manifest?.permissions?.includes('chat:*');
        if (!permitted) {
          reply(false, undefined, 'Plugin lacks chat.insert permission');
          return;
        }
        const text = typeof msg.params?.text === 'string' ? msg.params.text : '';
        if (text) {
          appendComposerRef(text);
        }
        if (slot === 'rail') {
          closePluginView();
        }
        reply(true, { ok: true });
        return;
      }

      if (msg.method === 'session.open') {
        const perms = plugin?.manifest?.permissions || [];
        const permitted =
          perms.includes('ui:navigate') ||
          perms.includes('sessions:drive') ||
          perms.includes('sessions:*');
        if (!permitted) {
          reply(false, undefined, 'Plugin lacks ui:navigate or sessions:drive permission');
          return;
        }
        const rawSid = msg.params?.sessionId ?? msg.params?.session_id;
        const sessionId = typeof rawSid === 'string' ? rawSid.trim() : '';
        if (!sessionId) {
          reply(false, undefined, 'sessionId is required');
          return;
        }
        const openNow = async () => {
          const st = useNexStore.getState();
          const exists = st.sessions.some((s) => s.id === sessionId);
          if (!exists && typeof refreshSessions === 'function') {
            await refreshSessions();
          }
          await selectSession(sessionId);
          if (slot === 'rail') {
            closePluginView();
          }
        };
        void openNow()
          .then(() => reply(true, { ok: true, sessionId }))
          .catch((err) => reply(false, undefined, err instanceof Error ? err.message : String(err)));
        return;
      }

      void apiFetch<{ ok?: boolean; data?: unknown; error?: string }>(
        `/api/v1/app-plugins/${encodeURIComponent(pluginId)}/rpc`,
        {
          method: 'POST',
          body: JSON.stringify({
            method: msg.method,
            params: msg.params || {},
          }),
        },
      )
        .then((res) => {
          if (res?.ok === false) {
            reply(false, undefined, res.error || 'RPC failed');
          } else {
            reply(true, res?.data);
          }
        })
        .catch((err) => {
          reply(false, undefined, err instanceof Error ? err.message : String(err));
        });
    };

    window.addEventListener('message', onMessage);
    return () => window.removeEventListener('message', onMessage);
  }, [pluginId, plugin?.manifest?.permissions, slot, resolvedTheme, locale, appendComposerRef, closePluginView, selectSession, refreshSessions]);

  if (!plugin || !iframeSrc) {
    return null;
  }

  return (
    <div className="relative h-full w-full bg-background">
      <iframe
        ref={iframeRef}
        data-testid={active ? 'plugin-host-frame' : `plugin-host-frame-bg-${pluginId}`}
        data-plugin-id={pluginId}
        title={plugin.manifest?.ui?.title || plugin.name || pluginId}
        src={iframeSrc}
        sandbox="allow-scripts allow-forms allow-popups"
        style={{ colorScheme: resolvedTheme, backgroundColor: 'var(--color-background)' }}
        onLoad={() => {
          iframeRef.current?.contentWindow?.postMessage(
            {
              type: 'nex.host.init',
              pluginId,
              slot,
              theme: resolvedTheme,
              locale,
            },
            '*',
          );
          scheduleRevealAfterPaint(120);
        }}
        className={`h-full w-full border-0 bg-background transition-opacity duration-200 ease-out ${
          iframeReady ? 'opacity-100' : 'opacity-0'
        }`}
      />
    </div>
  );
}
