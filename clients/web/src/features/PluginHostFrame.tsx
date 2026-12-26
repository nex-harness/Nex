import { useEffect, useMemo, useRef, useState } from 'react';
import { apiFetch, resolveApiBase } from '../core/protocol';
import { useNexStore } from '../core/store';

interface PluginHostFrameProps {
  pluginId: string;
  slot: 'rail' | 'workbench_tab';
  active?: boolean;
}

type PluginThemeMode = 'light' | 'dark';
type PluginThemeTokens = Record<string, string>;

interface PluginHostTheme {
  theme: PluginThemeMode;
  skin: string;
  tokens: PluginThemeTokens;
}

// Fixed, safe theme fields shared with plugin iframes. Keep keys and query params in sync with
// pkg/server/app_plugins_api.go (pluginThemeTokenSpecs); arbitrary styles are never forwarded.
const PLUGIN_THEME_FIELDS = [
  { key: 'background', cssVar: '--color-background', query: 't_background' },
  { key: 'foreground', cssVar: '--color-foreground', query: 't_foreground' },
  { key: 'card', cssVar: '--color-card', query: 't_card' },
  { key: 'sidebar', cssVar: '--color-sidebar', query: 't_sidebar' },
  { key: 'border', cssVar: '--color-border', query: 't_border' },
  { key: 'accent', cssVar: '--color-accent', query: 't_accent' },
  { key: 'accentSoft', cssVar: '--color-accent-soft', query: 't_accent_soft' },
] as const;

const PLUGIN_THEME_COLOR_RE =
  /^(?:#[0-9a-fA-F]{3,8}|(?:rgb|rgba|hsl|hsla|oklch|oklab|lab|lch|color)\(\s*[0-9a-zA-Z%.,/+\-\s]+\)|[a-zA-Z]{3,20})$/;
const PLUGIN_THEME_SKIN_RE = /^[A-Za-z0-9._-]{1,64}$/;

const DEFAULT_PLUGIN_THEME_TOKENS: Record<PluginThemeMode, Record<string, string>> = {
  light: {
    background: '#ffffff',
    foreground: '#18181b',
    card: '#ffffff',
    sidebar: '#f4f5f7',
    border: 'rgba(15, 23, 42, 0.10)',
    accent: '#2563eb',
    accentSoft: 'rgba(37, 99, 235, 0.09)',
  },
  dark: {
    background: '#18191d',
    foreground: '#f4f5f7',
    card: '#212329',
    sidebar: '#131418',
    border: 'rgba(255, 255, 255, 0.095)',
    accent: '#4f94ff',
    accentSoft: 'rgba(79, 148, 255, 0.16)',
  },
};

function sanitizePluginSkin(raw: string | undefined | null): string {
  const skin = (raw || '').trim();
  return PLUGIN_THEME_SKIN_RE.test(skin) ? skin : 'default';
}

function sanitizePluginColor(raw: string): string {
  const value = raw.trim();
  if (!value || value.length > 80 || /[;{}<>"'\\]/.test(value)) return '';
  return PLUGIN_THEME_COLOR_RE.test(value) ? value : '';
}

function readRootCssValue(varName: string): string {
  if (typeof document === 'undefined' || typeof window === 'undefined') return '';
  const root = document.documentElement;
  let value = '';
  try {
    value = window.getComputedStyle(root).getPropertyValue(varName).trim();
  } catch {
    value = '';
  }
  if (!value) value = root.style.getPropertyValue(varName).trim();
  return value;
}

function resolvePluginHostTheme(themePref: string | undefined): PluginHostTheme {
  const root = typeof document !== 'undefined' ? document.documentElement : null;
  let theme: PluginThemeMode;
  if (root?.classList.contains('dark')) {
    theme = 'dark';
  } else if (root?.classList.contains('light-forced')) {
    theme = 'light';
  } else if (themePref === 'dark' || themePref === 'light') {
    theme = themePref;
  } else {
    theme = 'light';
  }
  const defaults = DEFAULT_PLUGIN_THEME_TOKENS[theme];
  const tokens: PluginThemeTokens = {};
  for (const field of PLUGIN_THEME_FIELDS) {
    tokens[field.key] = sanitizePluginColor(readRootCssValue(field.cssVar)) || defaults[field.key];
  }
  return {
    theme,
    skin: sanitizePluginSkin(root?.dataset?.nexTheme),
    tokens,
  };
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

  // The host switches .dark / dataset.nexTheme / CSS vars on <html> and dispatches
  // 'nex-theme-change'. Observe both the event and root attribute changes so live skin/accent
  // updates (and legacy light/dark toggles) always reach the plugin iframe without a reload.
  const [themeRevision, setThemeRevision] = useState(0);
  useEffect(() => {
    if (typeof window === 'undefined' || typeof document === 'undefined') return;
    const signatureOf = () => JSON.stringify(resolvePluginHostTheme(useNexStore.getState().preferences.theme));
    let lastSignature = signatureOf();
    const sync = () => {
      const nextSignature = signatureOf();
      if (nextSignature === lastSignature) return;
      lastSignature = nextSignature;
      setThemeRevision((v) => v + 1);
    };
    window.addEventListener('nex-theme-change', sync);
    let observer: MutationObserver | null = null;
    if (typeof MutationObserver !== 'undefined') {
      observer = new MutationObserver(sync);
      observer.observe(document.documentElement, {
        attributes: true,
        attributeFilter: ['class', 'style', 'data-nex-theme', 'data-accent'],
      });
    }
    return () => {
      window.removeEventListener('nex-theme-change', sync);
      observer?.disconnect();
    };
  }, []);

  const hostTheme = useMemo<PluginHostTheme>(() => {
    // themeRevision forces re-reading root CSS vars after a live 'nex-theme-change'.
    void themeRevision;
    return resolvePluginHostTheme(theme);
  }, [theme, themeRevision]);
  const resolvedTheme = hostTheme.theme;

  // Freeze the initial theme snapshot per plugin entry so live theme toggles update via
  // postMessage instead of tearing down and reloading the iframe.
  const bootThemeRef = useRef<{ key: string; hostTheme: PluginHostTheme }>({
    key: `${pluginId}:${plugin?.manifest?.ui?.entry || ''}:${slot}`,
    hostTheme,
  });
  const srcKey = `${pluginId}:${plugin?.manifest?.ui?.entry || ''}:${slot}`;
  if (bootThemeRef.current.key !== srcKey) {
    bootThemeRef.current = { key: srcKey, hostTheme };
  }

  const iframeSrc = useMemo(() => {
    const entry = plugin?.manifest?.ui?.entry;
    if (!entry) return '';
    const bootTheme = bootThemeRef.current.hostTheme;
    const params = new URLSearchParams({
      slot,
      theme: bootTheme.theme,
      skin: bootTheme.skin,
    });
    for (const field of PLUGIN_THEME_FIELDS) {
      params.set(field.query, bootTheme.tokens[field.key]);
    }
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

  const hostThemeSignature = JSON.stringify(hostTheme);

  useEffect(() => {
    const win = iframeRef.current?.contentWindow;
    if (!win) return;
    win.postMessage(
      {
        type: 'nex.host.init',
        pluginId,
        slot,
        theme: hostTheme.theme,
        skin: hostTheme.skin,
        tokens: hostTheme.tokens,
        locale,
      },
      '*',
    );
    win.postMessage(
      {
        type: 'nex.theme.change',
        pluginId,
        slot,
        theme: hostTheme.theme,
        skin: hostTheme.skin,
        tokens: hostTheme.tokens,
      },
      '*',
    );
    // hostThemeSignature tracks live .dark / dataset.nexTheme / token updates.
  }, [pluginId, slot, hostThemeSignature, locale]);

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

      if (msg.method === 'host.context' || msg.method === 'host.theme') {
        reply(true, {
          pluginId,
          slot,
          theme: hostTheme.theme,
          skin: hostTheme.skin,
          tokens: hostTheme.tokens,
          locale,
        });
        if (msg.method === 'host.context') {
          scheduleRevealAfterPaint(0);
        }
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
  }, [
    pluginId,
    plugin?.manifest?.permissions,
    slot,
    hostTheme,
    locale,
    appendComposerRef,
    closePluginView,
    selectSession,
    refreshSessions,
  ]);

  if (!plugin || !iframeSrc) {
    return null;
  }

  return (
    <div className="relative h-full w-full bg-background">
      <iframe
        ref={iframeRef}
        data-testid={active ? 'plugin-host-frame' : `plugin-host-frame-bg-${pluginId}`}
        data-plugin-id={pluginId}
        data-nex-theme={hostTheme.skin}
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
              theme: hostTheme.theme,
              skin: hostTheme.skin,
              tokens: hostTheme.tokens,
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
