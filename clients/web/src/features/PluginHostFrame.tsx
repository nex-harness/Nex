import { useEffect, useMemo, useRef } from 'react';
import { apiFetch, resolveApiBase } from '../core/protocol';
import { useNexStore } from '../core/store';

interface PluginHostFrameProps {
  pluginId: string;
  slot: 'rail' | 'workbench_tab';
}

export function PluginHostFrame({ pluginId, slot }: PluginHostFrameProps) {
  const appPlugins = useNexStore((s) => s.appPlugins);
  const locale = useNexStore((s) => s.locale);
  const theme = useNexStore((s) => s.preferences.theme);
  const appendComposerRef = useNexStore((s) => s.appendComposerRef);
  const closePluginView = useNexStore((s) => s.closePluginView);

  const iframeRef = useRef<HTMLIFrameElement | null>(null);
  const plugin = useMemo(() => appPlugins.find((p) => p.id === pluginId), [appPlugins, pluginId]);

  const iframeSrc = useMemo(() => {
    const entry = plugin?.manifest?.ui?.entry;
    if (!entry) return '';
    return `${resolveApiBase()}/api/v1/app-plugins/${encodeURIComponent(pluginId)}/assets/${entry}?slot=${encodeURIComponent(slot)}`;
  }, [pluginId, plugin?.manifest?.ui?.entry, slot]);

  const resolvedTheme = useMemo(() => {
    if (theme === 'light' || theme === 'dark') return theme;
    if (typeof document !== 'undefined' && document.documentElement.classList.contains('dark')) {
      return 'dark';
    }
    return 'light';
  }, [theme]);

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
  }, [pluginId, plugin?.manifest?.permissions, slot, resolvedTheme, locale, appendComposerRef, closePluginView]);

  if (!plugin || !iframeSrc) {
    return null;
  }

  return (
    <iframe
      ref={iframeRef}
      data-testid="plugin-host-frame"
      data-plugin-id={pluginId}
      title={plugin.manifest?.ui?.title || plugin.name || pluginId}
      src={iframeSrc}
      sandbox="allow-scripts allow-forms allow-popups"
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
      }}
      className="h-full w-full border-0 bg-background"
    />
  );
}
