import {
  Blocks,
  BookOpen,
  CalendarClock,
  Check,
  CheckSquare,
  FileText,
  Globe,
  Laptop,
  LoaderCircle,
  MessageSquare,
  Plus,
  Puzzle,
  Server,
  Settings,
  ShieldCheck,
} from 'lucide-react';
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { useNexStore } from '../core/store';
import { formatMsg } from '../i18n/messages';

function renderPluginIcon(icon?: string) {
  switch ((icon || '').toLowerCase()) {
    case 'book-open':
    case 'book':
      return <BookOpen className="size-4" />;
    case 'check-square':
    case 'todo':
      return <CheckSquare className="size-4" />;
    case 'file-text':
    case 'note':
      return <FileText className="size-4" />;
    case 'blocks':
      return <Blocks className="size-4" />;
    default:
      return <Puzzle className="size-4" />;
  }
}

interface ModeRailProps {
  onNavigate?: () => void;
  withTopInset?: boolean;
}

export function ModeRail({ onNavigate, withTopInset = false }: ModeRailProps) {
  const locale = useNexStore((s) => s.locale);
  const mainView = useNexStore((s) => s.mainView);
  const settingsSection = useNexStore((s) => s.settingsSection);
  const activePluginId = useNexStore((s) => s.activePluginId);
  const appPlugins = useNexStore((s) => s.appPlugins);
  const hostInfo = useNexStore((s) => s.hostInfo);
  const activeServerUrl = useNexStore((s) => s.activeServerUrl);
  const openSettings = useNexStore((s) => s.openSettings);
  const closeSettings = useNexStore((s) => s.closeSettings);
  const openPluginView = useNexStore((s) => s.openPluginView);
  const closePluginView = useNexStore((s) => s.closePluginView);
  const openServerConnect = useNexStore((s) => s.openServerConnect);
  const connectToServer = useNexStore((s) => s.connectToServer);
  const connectPairedHost = useNexStore((s) => s.connectPairedHost);
  const useLocalDesktopMode = useNexStore((s) => s.useLocalDesktopMode);

  const railPlugins = useMemo(
    () =>
      (appPlugins || []).filter(
        (p) => p.enabled && p.manifest?.ui?.entry && p.manifest.ui.slots?.includes('rail'),
      ),
    [appPlugins],
  );

  const [serverMenuOpen, setServerMenuOpen] = useState(false);
  const [serverMenuPos, setServerMenuPos] = useState<{ left: number; bottom: number } | null>(null);
  const [switchingServerKey, setSwitchingServerKey] = useState('');
  const serverMenuRef = useRef<HTMLDivElement | null>(null);
  const serverBtnRef = useRef<HTMLButtonElement | null>(null);
  const railItemRefs = useRef<Record<string, HTMLButtonElement | null>>({});
  const [indicatorStyle, setIndicatorStyle] = useState<{ top: number; height: number; visible: boolean }>({
    top: 0,
    height: 20,
    visible: false,
  });

  const activeRailKey = useMemo(() => {
    if (mainView === 'workspace') return 'chat';
    if (mainView === 'plugin' && activePluginId) return `plugin:${activePluginId}`;
    if (mainView === 'settings' && settingsSection === 'automations') return 'settings:automations';
    if (mainView === 'settings' && settingsSection === 'plugins') return 'settings:plugins';
    return null;
  }, [mainView, activePluginId, settingsSection]);

  useLayoutEffect(() => {
    if (!activeRailKey) {
      setIndicatorStyle((prev) => (prev.visible ? { ...prev, visible: false } : prev));
      return;
    }
    const el = railItemRefs.current[activeRailKey];
    if (!el) {
      setIndicatorStyle((prev) => (prev.visible ? { ...prev, visible: false } : prev));
      return;
    }
    const nextTop = el.offsetTop + 8;
    const nextHeight = Math.max(16, el.offsetHeight - 16);
    setIndicatorStyle((prev) =>
      prev.visible && prev.top === nextTop && prev.height === nextHeight
        ? prev
        : { top: nextTop, height: nextHeight, visible: true },
    );
  }, [activeRailKey, railPlugins.length, withTopInset]);

  useEffect(() => {
    if (!serverMenuOpen) return;
    const onPointerDown = (e: MouseEvent) => {
      const target = e.target as Node;
      if (
        serverMenuRef.current &&
        !serverMenuRef.current.contains(target) &&
        (!serverBtnRef.current || !serverBtnRef.current.contains(target))
      ) {
        setServerMenuOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setServerMenuOpen(false);
    };
    document.addEventListener('mousedown', onPointerDown);
    document.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('mousedown', onPointerDown);
      document.removeEventListener('keydown', onKeyDown);
    };
  }, [serverMenuOpen]);

  const serverMenuItems = useMemo(() => {
    if (!hostInfo) return [];
    const items: Array<{
      key: string;
      kind: 'local' | 'remote' | 'paired';
      label: string;
      sublabel?: string;
      active: boolean;
      url?: string;
      nodeId?: string;
    }> = [];
    if (hostInfo.supports_local_mode) {
      items.push({
        key: 'local',
        kind: 'local',
        label: formatMsg(locale, 'settings.connection.localMode'),
        active: hostInfo.connection_mode === 'local',
      });
    }
    const seenUrls = new Set<string>();
    const addRemote = (raw?: string) => {
      const u = (raw || '').trim().replace(/\/+$/, '');
      if (!u || seenUrls.has(u)) return;
      seenUrls.add(u);
      const display = u.replace(/^https?:\/\//i, '');
      const curNorm = (activeServerUrl || '').trim().replace(/\/+$/, '');
      items.push({
        key: `remote:${u}`,
        kind: 'remote',
        label: display,
        url: u,
        active: hostInfo.connection_mode === 'remote' && curNorm === u,
      });
    };
    if (hostInfo.connection_mode === 'remote' && activeServerUrl) {
      addRemote(activeServerUrl);
    }
    for (const r of hostInfo.recent_servers || []) {
      addRemote(r);
    }
    for (const p of hostInfo.paired_hosts || []) {
      items.push({
        key: `paired:${p.node_id}`,
        kind: 'paired',
        label: p.host_name || p.node_id,
        sublabel: p.last_transport || undefined,
        nodeId: p.node_id,
        active: hostInfo.connection_mode === 'paired' && hostInfo.active_node_id === p.node_id,
      });
    }
    return items;
  }, [hostInfo, activeServerUrl, locale]);

  const handleServerSwitchClick = () => {
    if (serverMenuItems.length > 1) {
      if (!serverMenuOpen && serverBtnRef.current) {
        const rect = serverBtnRef.current.getBoundingClientRect();
        const left = rect.right + 8;
        const bottom = Math.max(8, window.innerHeight - rect.bottom);
        setServerMenuPos({ left, bottom });
      }
      setServerMenuOpen((prev) => !prev);
    } else {
      openServerConnect();
    }
  };

  const handleSelectServerItem = async (item: (typeof serverMenuItems)[number]) => {
    if (switchingServerKey) return;
    if (item.active) {
      setServerMenuOpen(false);
      return;
    }
    setSwitchingServerKey(item.key);
    try {
      let res: { ok: boolean; error?: string } = { ok: false };
      if (item.kind === 'local') {
        res = await useLocalDesktopMode();
      } else if (item.kind === 'remote' && item.url) {
        res = await connectToServer(item.url);
      } else if (item.kind === 'paired' && item.nodeId) {
        res = await connectPairedHost(item.nodeId);
      }
      if (res.ok) {
        setServerMenuOpen(false);
      } else {
        setServerMenuOpen(false);
        openServerConnect();
      }
    } finally {
      setSwitchingServerKey('');
    }
  };

  const serverSwitchTitle = hostInfo
    ? `${formatMsg(locale, 'settings.connection.switchServer')}${activeServerUrl ? ` · ${activeServerUrl}` : ''}`
    : '';

  const renderServerPopover = () => {
    if (!serverMenuOpen || serverMenuItems.length <= 1 || typeof document === 'undefined') return null;
    const style = serverMenuPos
      ? { left: `${serverMenuPos.left}px`, bottom: `${serverMenuPos.bottom}px` }
      : { left: '58px', bottom: '48px' };
    return createPortal(
      <div
        ref={serverMenuRef}
        data-testid="sidebar-server-popover"
        style={style}
        className="fixed z-50 w-56 rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-xl"
      >
        <div className="px-2 py-1 text-[11px] font-medium text-foreground-subtlest">
          {formatMsg(locale, 'settings.connection.switchServer')}
        </div>
        <div className="space-y-0.5">
          {serverMenuItems.map((item) => {
            const busy = switchingServerKey === item.key;
            return (
              <button
                key={item.key}
                type="button"
                data-testid={`sidebar-server-option-${item.key}`}
                disabled={Boolean(switchingServerKey)}
                onClick={() => void handleSelectServerItem(item)}
                className={`flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-ui-xs transition-colors hover:bg-hover disabled:opacity-60 ${
                  item.active ? 'bg-selected/70 font-medium text-foreground' : 'text-foreground-subtle hover:text-foreground'
                }`}
              >
                {busy ? (
                  <LoaderCircle className="size-3.5 shrink-0 animate-spin text-brand-blue" />
                ) : item.kind === 'local' ? (
                  <Laptop className="size-3.5 shrink-0 text-foreground-subtlest" />
                ) : item.kind === 'paired' ? (
                  <ShieldCheck className="size-3.5 shrink-0 text-success-surface-fg" />
                ) : (
                  <Globe className="size-3.5 shrink-0 text-brand-blue" />
                )}
                <span className="min-w-0 flex-1 truncate">{item.label}</span>
                {item.active && <Check className="size-3.5 shrink-0 text-brand-blue" />}
              </button>
            );
          })}
        </div>
        <div className="my-1 h-px bg-border/70" />
        <button
          type="button"
          data-testid="sidebar-server-add-btn"
          onClick={() => {
            setServerMenuOpen(false);
            openServerConnect();
          }}
          className="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-ui-xs text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
        >
          <Plus className="size-3.5 shrink-0" />
          <span>{formatMsg(locale, 'settings.connection.addServer')}</span>
        </button>
      </div>,
      document.body,
    );
  };

  return (
    <>
      <nav
        data-testid="mode-rail"
        aria-label={formatMsg(locale, 'rail.chat')}
        className={`nex-no-scrollbar relative flex w-[50px] shrink-0 flex-col items-center gap-1.5 overflow-y-auto border-r border-border/60 bg-sidebar/60 px-1.5 pb-2 ${
          withTopInset ? 'pt-10' : 'pt-2'
        }`}
      >
        <span
          aria-hidden="true"
          data-testid="rail-active-indicator"
          style={{
            transform: `translateY(${indicatorStyle.top}px)`,
            height: `${indicatorStyle.height}px`,
            opacity: indicatorStyle.visible ? 1 : 0,
          }}
          className="nex-rail-indicator pointer-events-none absolute left-0 top-0 w-[3px] rounded-r-full bg-accent"
        />

        <button
          ref={(el) => {
            railItemRefs.current.chat = el;
          }}
          type="button"
          data-testid="rail-mode-chat"
          title={formatMsg(locale, 'rail.chat')}
          aria-label={formatMsg(locale, 'rail.chat')}
          onClick={() => {
            closePluginView();
            onNavigate?.();
          }}
          className={`relative flex size-9 shrink-0 items-center justify-center rounded-xl transition-all duration-200 ease-out active:scale-95 ${
            mainView === 'workspace'
              ? 'bg-accent-soft font-medium text-accent shadow-[0_1px_2px_rgba(15,23,42,0.06)] ring-1 ring-accent-border'
              : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
          }`}
        >
          <MessageSquare className="size-4" />
        </button>

        {railPlugins.map((p) => {
          const active = mainView === 'plugin' && activePluginId === p.id;
          const label = p.manifest?.ui?.title || p.name || p.id;
          return (
            <button
              key={p.id}
              ref={(el) => {
                railItemRefs.current[`plugin:${p.id}`] = el;
              }}
              type="button"
              data-testid={`rail-plugin-${p.id}`}
              title={label}
              aria-label={label}
              onClick={() => {
                openPluginView(p.id);
                onNavigate?.();
              }}
              className={`relative flex size-9 shrink-0 items-center justify-center rounded-xl transition-all duration-200 ease-out active:scale-95 ${
                active
                  ? 'bg-accent-soft font-medium text-accent shadow-[0_1px_2px_rgba(15,23,42,0.06)] ring-1 ring-accent-border'
                  : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
              }`}
            >
              {renderPluginIcon(p.icon || p.manifest?.icon)}
            </button>
          );
        })}

        <div className="my-0.5 h-px w-5 shrink-0 bg-border/70" />

        <button
          ref={(el) => {
            railItemRefs.current['settings:automations'] = el;
          }}
          type="button"
          data-testid="rail-automations-btn"
          title={formatMsg(locale, 'workspace.openScheduledSettings')}
          aria-label={formatMsg(locale, 'workspace.openScheduledSettings')}
          onClick={() => {
            openSettings('automations');
            onNavigate?.();
          }}
          className={`relative flex size-9 shrink-0 items-center justify-center rounded-xl transition-all duration-200 ease-out active:scale-95 ${
            mainView === 'settings' && settingsSection === 'automations'
              ? 'bg-accent-soft font-medium text-accent ring-1 ring-accent-border'
              : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
          }`}
        >
          <CalendarClock className="size-4" />
        </button>

        <button
          ref={(el) => {
            railItemRefs.current['settings:plugins'] = el;
          }}
          type="button"
          data-testid="rail-plugins-btn"
          title={formatMsg(locale, 'workspace.openPluginsSettings')}
          aria-label={formatMsg(locale, 'workspace.openPluginsSettings')}
          onClick={() => {
            openSettings('plugins');
            onNavigate?.();
          }}
          className={`relative flex size-9 shrink-0 items-center justify-center rounded-xl transition-all duration-200 ease-out active:scale-95 ${
            mainView === 'settings' && settingsSection === 'plugins'
              ? 'bg-accent-soft font-medium text-accent ring-1 ring-accent-border'
              : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
          }`}
        >
          <Blocks className="size-4" />
        </button>

        <div className="flex-1" />

        {hostInfo && (
          <>
            <div className="my-0.5 h-px w-6 shrink-0 bg-border/70" />
            <div className="relative">
              <button
                ref={serverBtnRef}
                type="button"
                data-testid="sidebar-server-switch-btn"
                onClick={handleServerSwitchClick}
                title={serverSwitchTitle}
                aria-label={formatMsg(locale, 'settings.connection.switchServer')}
                className={`relative flex size-9 shrink-0 items-center justify-center rounded-xl transition-colors ${
                  serverMenuOpen
                    ? 'bg-selected text-foreground'
                    : hostInfo.connection_mode === 'remote' || hostInfo.connection_mode === 'paired'
                      ? 'text-brand-blue hover:bg-hover'
                      : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
                }`}
              >
                <Server className="size-4" />
              </button>
            </div>
          </>
        )}

        <button
          type="button"
          data-testid="sidebar-settings-btn"
          onClick={() => {
            if (mainView === 'settings') {
              closeSettings();
            } else {
              openSettings();
            }
            onNavigate?.();
          }}
          title={formatMsg(locale, mainView === 'settings' ? 'workspace.backToWorkspace' : 'rail.settings')}
          aria-label={formatMsg(locale, 'rail.settings')}
          className={`flex size-9 shrink-0 items-center justify-center rounded-xl transition-colors ${
            mainView === 'settings'
              ? 'bg-selected text-foreground'
              : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
          }`}
        >
          <Settings className="size-4" />
        </button>
      </nav>
      {renderServerPopover()}
    </>
  );
}
