import { paintTheme } from './core/interfaceThemes';
import { matchesCommandPalette } from './core/shortcuts';
import { Plus, SquareTerminal, X } from 'lucide-react';
import { type PointerEvent as ReactPointerEvent, useEffect, useState } from 'react';
import { readPersistedSessionId, readPersistedViewState, useNexStore } from './core/store';
import { AuthGate } from './features/AuthGate';
import { CommandPaletteModal } from './features/CommandPaletteModal';
import { ComputerTabPanel } from './features/ComputerTabPanel';
import { ApprovalModal } from './features/ControlModals';
import { ConversationPane } from './features/ConversationPane';
import { DesktopTopOverlay } from './features/DesktopTopOverlay';
import { GhosttyTerminal } from './features/GhosttyTerminal';
import { ImagePreviewModal } from './features/ImagePreviewModal';
import { ModeRail } from './features/ModeRail';
import { NotificationToastStack } from './features/NotificationToastStack';
import { PluginHostFrame } from './features/PluginHostFrame';
import { ProjectSidebar } from './features/ProjectSidebar';
import { ServerConnectGate } from './features/ServerConnectGate';
import { SettingsPage } from './features/SettingsPage';
import { UpdateBanner } from './features/UpdateBanner';
import { WorkbenchSidebar } from './features/WorkbenchSidebar';
import { hostBridge } from './host/bridge';
import { formatMsg } from './i18n/messages';

function readStandaloneRemoteRunnerId(): string {
  if (typeof window === 'undefined') return '';
  try {
    const params = new URLSearchParams(window.location.search);
    if (params.get('view') !== 'remote-desktop') return '';
    return (params.get('runner') || '').trim();
  } catch {
    return '';
  }
}

const SIDEBAR_WIDTH_KEY = 'nex.sidebar.width.v1';
const SIDEBAR_DEFAULT_WIDTH = 308;
const SIDEBAR_MIN_WIDTH = 240;
const SIDEBAR_MAX_WIDTH = 440;
const SIDE_PANE_MIN_WIDTH = 280;
const CONVERSATION_MIN_WIDTH = 560;

function readPersistedSidebarWidth(): number {
  try {
    if (typeof window !== 'undefined' && window.localStorage) {
      const raw = Number(window.localStorage.getItem(SIDEBAR_WIDTH_KEY));
      if (Number.isFinite(raw) && raw >= SIDEBAR_MIN_WIDTH && raw <= SIDEBAR_MAX_WIDTH) {
        return Math.round(raw);
      }
    }
  } catch {
    // ignore storage errors
  }
  return SIDEBAR_DEFAULT_WIDTH;
}

function persistSidebarWidth(width: number) {
  try {
    if (typeof window !== 'undefined' && window.localStorage) {
      window.localStorage.setItem(SIDEBAR_WIDTH_KEY, String(Math.round(width)));
    }
  } catch {
    // ignore storage errors
  }
}

export function App() {
  useEffect(() => {
    const media = window.matchMedia?.('(prefers-color-scheme: dark)');
    const sync = () => paintTheme(useNexStore.getState().preferences);
    const unsubscribe = useNexStore.subscribe((state, prev) => {
      if (state.preferences !== prev.preferences) sync();
    });
    media?.addEventListener?.('change', sync);
    return () => {
      unsubscribe();
      media?.removeEventListener?.('change', sync);
    };
  }, []);
  const serverConnectRequired = useNexStore((s) => s.serverConnectRequired);
  const authEnabled = useNexStore((s) => s.authEnabled);
  const authenticated = useNexStore((s) => s.authenticated);
  const wsConnected = useNexStore((s) => s.wsConnected);
  const runners = useNexStore((s) => s.runners);
  const locale = useNexStore((s) => s.locale);
  const mainView = useNexStore((s) => s.mainView);
  const activePluginId = useNexStore((s) => s.activePluginId);
  const appPlugins = useNexStore((s) => s.appPlugins);
  const sidebarVisible = useNexStore((s) => s.sidebarVisible);
  const sidePaneVisible = useNexStore((s) => s.sidePaneVisible);
  const sidePaneFullscreen = useNexStore((s) => s.sidePaneFullscreen);
  const showBottomPanel = useNexStore((s) => s.showBottomPanel);
  const selectedRunnerId = useNexStore((s) => s.selectedRunnerId);
  const standaloneRemoteRunnerId = readStandaloneRemoteRunnerId();
  const bottomTerminals = useNexStore((s) => s.bottomTerminals);
  const activeBottomTermId = useNexStore((s) => s.activeBottomTermId);
  const bootstrap = useNexStore((s) => s.bootstrap);
  const spawnBottomTerminal = useNexStore((s) => s.spawnBottomTerminal);
  const closeBottomTerminal = useNexStore((s) => s.closeBottomTerminal);
  const autoCheckUpdates = useNexStore((s) => s.preferences.auto_check_updates !== false);

  // Subscribe ONLY to blocking modal states so App shell NEVER re-renders on text/tool streaming frames!
  const pendingApproval = useNexStore((s) =>
    s.activeSessionId ? s.streams[s.activeSessionId]?.pendingApproval || null : null,
  );

  const [sidebarWidth, setSidebarWidth] = useState<number>(() => readPersistedSidebarWidth());
  const [sidePaneWidth, setSidePaneWidth] = useState(520);
  const [terminalHeight, setTerminalHeight] = useState(220);
  const [viewportWidth, setViewportWidth] = useState(() =>
    typeof window !== 'undefined' ? window.innerWidth : 1440,
  );
  const [draggingPanel, setDraggingPanel] = useState<'sidebar' | 'sidepane' | 'terminal' | null>(null);
  const [hasOpenedSidePane, setHasOpenedSidePane] = useState(sidePaneVisible);
  const [hasOpenedTerminal, setHasOpenedTerminal] = useState(showBottomPanel);
  const [mountedPluginIds, setMountedPluginIds] = useState<string[]>(() =>
    mainView === 'plugin' && activePluginId ? [activePluginId] : [],
  );

  useEffect(() => {
    if (mainView === 'plugin' && activePluginId) {
      setMountedPluginIds((prev) => (prev.includes(activePluginId) ? prev : [...prev, activePluginId]));
    }
  }, [mainView, activePluginId]);

  const enabledRailPluginIds = new Set(
    (appPlugins || [])
      .filter((p) => p.enabled && p.manifest?.ui?.entry && p.manifest.ui.slots?.includes('rail'))
      .map((p) => p.id),
  );
  const liveMountedPluginIds = mountedPluginIds.filter((id) => enabledRailPluginIds.has(id));
  if (
    mainView === 'plugin' &&
    activePluginId &&
    enabledRailPluginIds.has(activePluginId) &&
    !liveMountedPluginIds.includes(activePluginId)
  ) {
    liveMountedPluginIds.push(activePluginId);
  }

  useEffect(() => {
    void bootstrap();
  }, [bootstrap]);

  useEffect(() => {
    if (!standaloneRemoteRunnerId) return;
    if (selectedRunnerId !== standaloneRemoteRunnerId) {
      useNexStore.setState({ selectedRunnerId: standaloneRemoteRunnerId });
    }
    const target = runners.find((r) => r.id === standaloneRemoteRunnerId);
    const label = target?.name || standaloneRemoteRunnerId;
    document.title = `${label} — ${formatMsg(locale, 'settings.computer.title')}`;
  }, [standaloneRemoteRunnerId, selectedRunnerId, runners, locale]);

  useEffect(() => {
    const offProgress = hostBridge.onUpdateProgress((p) => {
      useNexStore.getState().setUpdateDownload(p);
    });
    return () => offProgress();
  }, []);

  useEffect(() => {
    if (serverConnectRequired || (authEnabled && !authenticated) || !autoCheckUpdates) return;
    const startupTimer = window.setTimeout(() => {
      void useNexStore.getState().checkForAppUpdates(false);
    }, 4000);
    const pollTimer = window.setInterval(() => {
      void useNexStore.getState().checkForAppUpdates(false);
    }, 30 * 60 * 1000);
    return () => {
      window.clearTimeout(startupTimer);
      window.clearInterval(pollTimer);
    };
  }, [serverConnectRequired, authEnabled, authenticated, autoCheckUpdates]);

  useEffect(() => {
    if (typeof window === 'undefined') return;
    const onResize = () => setViewportWidth(window.innerWidth);
    const onKeyDown = (e: KeyboardEvent) => {
      if (matchesCommandPalette(e)) {
        e.preventDefault();
        const st = useNexStore.getState();
        st.setQuickSearchOpen(!st.quickSearchOpen);
      }
    };
    const onPopState = () => {
      const sid = readPersistedSessionId();
      const view = readPersistedViewState();
      const st = useNexStore.getState();
      if (view.mainView === 'settings') {
        if (st.mainView !== 'settings' || st.settingsSection !== view.settingsSection) {
          useNexStore.setState({ mainView: 'settings', settingsSection: view.settingsSection });
        }
        return;
      }
      if (st.mainView !== 'workspace') {
        useNexStore.setState({ mainView: 'workspace' });
      }
      if (sid && sid !== st.activeSessionId) {
        void st.selectSession(sid);
      } else if (!sid && st.activeSessionId) {
        st.startNewSession();
      }
    };
    window.addEventListener('resize', onResize);
    window.addEventListener('keydown', onKeyDown);
    window.addEventListener('popstate', onPopState);
    return () => {
      window.removeEventListener('resize', onResize);
      window.removeEventListener('keydown', onKeyDown);
      window.removeEventListener('popstate', onPopState);
    };
  }, []);

  const isCompact = viewportWidth < 768;
  const leftOccupied = !isCompact && sidebarVisible ? sidebarWidth : 0;
  const availableForCenterAndPane = Math.max(0, viewportWidth - leftOccupied);
  const maxSidePaneWidth = Math.max(SIDE_PANE_MIN_WIDTH, availableForCenterAndPane - CONVERSATION_MIN_WIDTH);
  const effectiveSidePaneWidth = Math.max(SIDE_PANE_MIN_WIDTH, Math.min(sidePaneWidth, maxSidePaneWidth));
  // When the center column can no longer keep a readable width alongside the docked right pane,
  // switch the right pane to a fixed overlay (right-docked) instead of crushing the conversation.
  const sidePaneOverlay =
    !isCompact && availableForCenterAndPane - CONVERSATION_MIN_WIDTH < SIDE_PANE_MIN_WIDTH;
  const overlaySidePaneWidth = Math.max(
    SIDE_PANE_MIN_WIDTH,
    Math.min(sidePaneWidth, Math.max(availableForCenterAndPane, SIDE_PANE_MIN_WIDTH)),
  );
  const sidePaneFixedOverlay = isCompact || sidePaneFullscreen;

  useEffect(() => {
    if (sidePaneVisible) setHasOpenedSidePane(true);
  }, [sidePaneVisible]);

  useEffect(() => {
    if (showBottomPanel) setHasOpenedTerminal(true);
  }, [showBottomPanel]);

  const startHorizontalDrag = (
    e: ReactPointerEvent<HTMLDivElement>,
    kind: 'sidebar' | 'sidepane',
    initialWidth: number,
    minW: number,
    maxW: number,
    invert: boolean,
    setter: (w: number) => void,
    onCommit?: (w: number) => void,
  ) => {
    e.preventDefault();
    setDraggingPanel(kind);
    const startX = e.clientX;
    let latestWidth = initialWidth;
    const onMove = (ev: PointerEvent) => {
      const delta = invert ? startX - ev.clientX : ev.clientX - startX;
      latestWidth = Math.max(minW, Math.min(maxW, Math.round(initialWidth + delta)));
      setter(latestWidth);
    };
    const onUp = () => {
      setDraggingPanel(null);
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', onUp);
      onCommit?.(latestWidth);
    };
    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', onUp);
  };

  const startVerticalDrag = (e: ReactPointerEvent<HTMLDivElement>, initialH: number) => {
    e.preventDefault();
    setDraggingPanel('terminal');
    const startY = e.clientY;
    const onMove = (ev: PointerEvent) => {
      const delta = startY - ev.clientY;
      const viewportBasedMax = Math.max(520, Math.round(window.innerHeight * 0.88));
      setTerminalHeight(Math.max(140, Math.min(viewportBasedMax, Math.round(initialH + delta))));
    };
    const onUp = () => {
      setDraggingPanel(null);
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', onUp);
    };
    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', onUp);
  };

  const shouldMountSidePane = sidePaneVisible || hasOpenedSidePane;
  const shouldMountTerminal = showBottomPanel || hasOpenedTerminal;

  const activeBottomTerm = bottomTerminals.find((t) => t.id === activeBottomTermId) || bottomTerminals[0];

  if (serverConnectRequired) {
    return <ServerConnectGate />;
  }

  if (authEnabled && !authenticated) {
    return <AuthGate />;
  }

  if (standaloneRemoteRunnerId) {
    const targetRunner = runners.find((r) => r.id === standaloneRemoteRunnerId);
    const runnerLabel = targetRunner?.name || standaloneRemoteRunnerId;
    return (
      <div
        data-testid="standalone-remote-desktop"
        data-runner-id={standaloneRemoteRunnerId}
        className="nex-safe-top nex-safe-bottom h-dvh w-screen overflow-hidden bg-black text-foreground"
      >
        {wsConnected && selectedRunnerId === standaloneRemoteRunnerId ? (
          <ComputerTabPanel standaloneRunnerId={standaloneRemoteRunnerId} defaultControl />
        ) : (
          <div className="flex h-full w-full items-center justify-center text-ui-sm text-white/75">
            {formatMsg(locale, 'computer.connectingRunner', { runner: runnerLabel })}
          </div>
        )}
        <NotificationToastStack />
      </div>
    );
  }

  if (mainView === 'settings') {
    return (
      <div key="view-settings" className="nex-view-enter nex-safe-top nex-safe-bottom h-dvh w-screen overflow-hidden">
        <SettingsPage />
        <CommandPaletteModal />
        <ImagePreviewModal />
        <NotificationToastStack />
        <UpdateBanner />
        {pendingApproval && <ApprovalModal approval={pendingApproval} />}
      </div>
    );
  }

  const isPluginView = mainView === 'plugin' && Boolean(activePluginId);
  const desktopSidebarWidth = isPluginView ? 50 : sidebarVisible ? sidebarWidth : 0;
  const desktopSidebarOpen = isPluginView || sidebarVisible;
  const sidebarHidden = isCompact ? !sidebarVisible || isPluginView : !desktopSidebarOpen;

  return (
    <div
      key="view-main"
      className="nex-view-enter nex-safe-top nex-safe-bottom relative flex h-dvh w-screen overflow-hidden bg-background text-foreground"
    >
      {/* Top-Left Floating Controls when Left Sidebar is Collapsed in Workspace mode */}
      {!isPluginView && <DesktopTopOverlay />}

      {isCompact && sidebarVisible && !isPluginView && (
        <div
          data-testid="mobile-sidebar-backdrop"
          onClick={() => useNexStore.getState().toggleSidebar()}
          className="fixed inset-0 z-30 bg-black/40 backdrop-blur-[1px]"
        />
      )}

      {/* Compact mobile rail when viewing a rail plugin */}
      {isCompact && isPluginView && <ModeRail withTopInset />}

      {/* Smooth Nex Animated Full-Height Left Sidebar (shrinks seamlessly to 50px ModeRail in Plugin mode) */}
      <div
        data-testid="sidebar-panel"
        data-state={desktopSidebarOpen ? 'open' : 'closed'}
        data-rail-only={isPluginView ? 'true' : 'false'}
        aria-hidden={sidebarHidden}
        inert={sidebarHidden}
        style={isCompact ? undefined : { width: `${desktopSidebarWidth}px` }}
        className={
          isCompact
            ? `nex-safe-top nex-safe-bottom fixed inset-y-0 left-0 z-40 w-[85vw] max-w-[320px] overflow-hidden shadow-2xl transition-transform duration-200 ease-out ${
                sidebarVisible && !isPluginView
                  ? 'translate-x-0 opacity-100'
                  : 'pointer-events-none -translate-x-full opacity-0'
              }`
            : `relative h-full shrink-0 overflow-hidden ${
                draggingPanel === 'sidebar'
                  ? ''
                  : 'transition-[width,opacity] duration-[240ms] ease-[cubic-bezier(0.22,1,0.36,1)]'
              } ${desktopSidebarOpen ? 'opacity-100' : 'pointer-events-none opacity-0'}`
        }
      >
        <div style={isCompact ? undefined : { width: `${sidebarWidth}px` }} className="h-full w-full">
          <ProjectSidebar railOnly={isPluginView} />
        </div>
        {!isCompact && sidebarVisible && !isPluginView && (
          <div
            role="separator"
            aria-label="Resize sidebar"
            onPointerDown={(e) =>
              startHorizontalDrag(
                e,
                'sidebar',
                sidebarWidth,
                SIDEBAR_MIN_WIDTH,
                SIDEBAR_MAX_WIDTH,
                false,
                setSidebarWidth,
                persistSidebarWidth,
              )
            }
            className="absolute top-0 right-0 z-20 h-full w-1.5 cursor-col-resize transition-colors hover:bg-resize-handle/40"
          />
        )}
      </div>

      {/* Unified Cross-Fading Main Stage: Workspace (Chat + Terminal + SidePane) <-> Keep-Alive Plugin Panels */}
      <div className="relative flex min-h-0 min-w-0 flex-1 overflow-hidden bg-background">
        <div
          data-testid="workspace-stage"
          data-active={isPluginView ? 'false' : 'true'}
          aria-hidden={isPluginView}
          inert={isPluginView}
          className="nex-stage-layer absolute inset-0 flex min-h-0 min-w-0 bg-background"
        >
          {/* Seamless Full-Bleed Center Column: Conversation + Smooth Animated Bottom Terminal */}
          <div className="flex min-h-0 min-w-0 flex-1 flex-col bg-background">
            <ConversationPane />

        {shouldMountTerminal && (
          <section
            data-testid="bottom-terminal-panel"
            data-state={showBottomPanel ? 'open' : 'closed'}
            aria-hidden={!showBottomPanel}
            inert={!showBottomPanel}
            style={{ height: showBottomPanel ? `${terminalHeight}px` : '0px' }}
            className={`relative z-30 flex shrink-0 flex-col overflow-hidden bg-panel ${
              draggingPanel === 'terminal' ? '' : 'transition-[height,opacity] duration-200 ease-out'
            } ${showBottomPanel ? 'border-t border-border opacity-100' : 'pointer-events-none border-t-0 opacity-0'}`}
          >
            {showBottomPanel && (
              <div
                role="separator"
                onPointerDown={(e) => startVerticalDrag(e, terminalHeight)}
                className="absolute top-0 left-0 z-20 h-1.5 w-full cursor-row-resize transition-colors hover:bg-resize-handle/40"
              />
            )}
            <div className="flex h-9 shrink-0 items-center justify-between border-b border-border bg-background px-3">
              <div className="flex items-center gap-1 overflow-x-auto">
                <span className="mr-1.5 flex items-center gap-1.5 text-ui-sm font-medium text-foreground-subtle">
                  <SquareTerminal className="size-3.5" />
                  <span>{formatMsg(locale, 'terminal.title')}</span>
                </span>
                {bottomTerminals.map((bt) => (
                  <div
                    key={bt.id}
                    onClick={() => useNexStore.setState({ activeBottomTermId: bt.id })}
                    className={`flex h-6 cursor-pointer items-center gap-1.5 rounded-md px-2 text-ui-xs transition-colors ${
                      bt.id === activeBottomTerm?.id
                        ? 'bg-selected font-medium text-foreground'
                        : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
                    }`}
                  >
                    <span>{bt.title}</span>
                    <button
                      type="button"
                      onClick={(e) => {
                        e.stopPropagation();
                        closeBottomTerminal(bt.id);
                      }}
                      className="text-foreground-subtlest hover:text-foreground"
                    >
                      <X className="size-3" />
                    </button>
                  </div>
                ))}
                <button
                  type="button"
                  onClick={() => void spawnBottomTerminal()}
                  title={formatMsg(locale, 'terminal.newTerminal')}
                  className="flex size-6 items-center justify-center rounded-md text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
                >
                  <Plus className="size-3.5" />
                </button>
              </div>

              <button
                type="button"
                onClick={() => useNexStore.setState({ showBottomPanel: false })}
                className="flex size-6 items-center justify-center rounded-md text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground"
              >
                <X className="size-3.5" />
              </button>
            </div>

            <div className="min-h-0 flex-1 overflow-hidden">
              <GhosttyTerminal
                key={activeBottomTerm ? `${activeBottomTerm.runnerId || selectedRunnerId}:${activeBottomTerm.ptyId}` : 'empty'}
                ptyId={activeBottomTerm?.ptyId || ''}
                runnerId={activeBottomTerm?.runnerId || selectedRunnerId}
                visible={showBottomPanel}
              />
            </div>
          </section>
        )}
      </div>

      {/* Smooth Nex Animated Right Side Pane (Full-screen overlay on Mobile or when Fullscreen expanded) */}
      {shouldMountSidePane && (
        <div
          data-testid="side-pane-container"
          data-state={sidePaneVisible ? 'open' : 'closed'}
          data-fullscreen={sidePaneFullscreen ? 'true' : 'false'}
          data-overlay={sidePaneOverlay ? 'true' : 'false'}
          aria-hidden={!sidePaneVisible}
          inert={!sidePaneVisible}
          style={
            sidePaneFixedOverlay
              ? undefined
              : { width: sidePaneVisible ? `${sidePaneOverlay ? overlaySidePaneWidth : effectiveSidePaneWidth}px` : '0px' }
          }
          className={
            sidePaneFixedOverlay
              ? `nex-safe-top nex-safe-bottom fixed inset-0 z-40 bg-background transition-opacity duration-200 ease-out ${
                  sidePaneVisible ? 'opacity-100' : 'pointer-events-none opacity-0'
                }`
              : sidePaneOverlay
                ? `fixed inset-y-0 right-0 z-40 overflow-hidden border-l border-border bg-background shadow-2xl transition-[width,opacity] duration-200 ease-out ${
                    sidePaneVisible ? 'opacity-100' : 'pointer-events-none opacity-0'
                  }`
                : `relative h-full shrink-0 overflow-hidden ${
                    draggingPanel === 'sidepane' ? '' : 'transition-[width,opacity] duration-200 ease-out'
                  } ${sidePaneVisible ? 'opacity-100' : 'pointer-events-none opacity-0'}`
          }
        >
          {!sidePaneFixedOverlay && !sidePaneOverlay && sidePaneVisible && (
            <div
              role="separator"
              onPointerDown={(e) =>
                startHorizontalDrag(e, 'sidepane', effectiveSidePaneWidth, SIDE_PANE_MIN_WIDTH, maxSidePaneWidth, true, setSidePaneWidth)
              }
              className="absolute top-0 left-0 z-20 h-full w-1.5 cursor-col-resize transition-colors hover:bg-resize-handle/40"
            />
          )}
          <div
            style={
              sidePaneFixedOverlay
                ? undefined
                : { width: `${sidePaneOverlay ? overlaySidePaneWidth : effectiveSidePaneWidth}px` }
            }
            className="h-full w-full"
          >
            <WorkbenchSidebar />
          </div>
        </div>
      )}
        </div>

        {/* Keep-Alive Rail Plugin Panels with smooth cross-fade & slide transitions */}
        {liveMountedPluginIds.map((pid) => {
          const isActivePlugin = isPluginView && activePluginId === pid;
          return (
            <div
              key={pid}
              data-testid={`plugin-stage-${pid}`}
              data-active={isActivePlugin ? 'true' : 'false'}
              aria-hidden={!isActivePlugin}
              inert={!isActivePlugin}
              className={`nex-stage-layer absolute inset-0 min-h-0 min-w-0 bg-background ${
                isActivePlugin ? 'z-10' : 'z-0'
              }`}
            >
              <PluginHostFrame pluginId={pid} slot="rail" active={isActivePlugin} />
            </div>
          );
        })}
      </div>

      {/* Command Palette, Image Preview & Blocking Interaction Dialogs */}
      <CommandPaletteModal />
      <ImagePreviewModal />
      <NotificationToastStack />
      <UpdateBanner />
      {pendingApproval && <ApprovalModal approval={pendingApproval} />}
    </div>
  );
}
