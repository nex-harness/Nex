import React, { useEffect, useMemo, useRef, useState } from 'react';
import { Monitor, Hand, OctagonX, Minimize2, SlidersHorizontal, X } from 'lucide-react';
import { useNexStore } from '../core/store';
import { formatMsg, type MessageKey } from '../i18n/messages';
import { WebRTCDisplaySurface } from './WebRTCDisplaySurface';

const RESOLUTION_PRESETS = [
  { key: 'native', width: 0, height: 0 },
  { key: '3840x2160', width: 3840, height: 2160 },
  { key: '2560x1440', width: 2560, height: 1440 },
  { key: '1920x1080', width: 1920, height: 1080 },
  { key: '1600x900', width: 1600, height: 900 },
  { key: '1280x720', width: 1280, height: 720 },
  { key: '960x540', width: 960, height: 540 },
] as const;

const FPS_PRESETS = [15, 30, 60] as const;
const FLOATING_FAB_SIZE = 44;
const FLOATING_MARGIN = 12;

export function ComputerTabPanel({
  standaloneRunnerId,
  defaultControl = false,
}: {
  standaloneRunnerId?: string;
  defaultControl?: boolean;
} = {}) {
  const locale = useNexStore((s) => s.locale);
  const t = (key: MessageKey) => formatMsg(locale, key);
  const activeSessionId = useNexStore((s) => s.activeSessionId) || 'default';
  const selectedRunnerId = useNexStore((s) => s.selectedRunnerId);
  const effectiveRunnerId = standaloneRunnerId || selectedRunnerId;
  const runnerKey = effectiveRunnerId || 'default';
  const computerState = useNexStore((s) => s.computerStates[activeSessionId]);
  const runnerComputerState = useNexStore((s) => {
    const cur = s.computerStates[activeSessionId];
    if (cur) return cur;
    const all = Object.values(s.computerStates);
    return (
      all.find((st) => st.stream_id === `disp_${runnerKey}`) ||
      all.find((st) => (st.displays && st.displays.length > 0) || st.streaming) ||
      undefined
    );
  });
  const streamPrefs = useNexStore((s) => s.computerStreamPrefs[runnerKey]);
  const setComputerStreamPrefs = useNexStore((s) => s.setComputerStreamPrefs);
  const runnerProbe = useNexStore((s) => (effectiveRunnerId ? s.computerProbes[effectiveRunnerId] : undefined));
  const probeRunnerComputer = useNexStore((s) => s.probeRunnerComputer);
  const sendComputerControl = useNexStore((s) => s.sendComputerControl);
  const abortActiveSession = useNexStore((s) => s.abortActiveSession);
  const updateDisplaySession = useNexStore((s) => s.updateDisplaySession);
  const resolveComputerHandoff = useNexStore((s) => s.resolveComputerHandoff);
  const sidePaneFullscreen = useNexStore((s) => s.sidePaneFullscreen);
  const setSidePaneFullscreen = useNexStore((s) => s.setSidePaneFullscreen);
  const isFullscreen = Boolean(standaloneRunnerId) || sidePaneFullscreen;

  const [humanControl, setHumanControl] = useState(defaultControl);
  const [floatingOpen, setFloatingOpen] = useState(false);
  const [fabPos, setFabPos] = useState<{ x: number; y: number }>(() => ({
    x: typeof window !== 'undefined' ? Math.max(FLOATING_MARGIN, window.innerWidth - FLOATING_FAB_SIZE - 20) : 24,
    y: 20,
  }));
  const [surfaceStats, setSurfaceStats] = useState<{
    transport: 'webrtc' | 'mjpeg_fallback';
    codec?: string;
    rttMs?: number;
  }>({ transport: 'mjpeg_fallback' });

  const containerRef = useRef<HTMLDivElement | null>(null);
  const suppressClickRef = useRef(false);
  const dragRef = useRef<{
    pointerId: number;
    startClientX: number;
    startClientY: number;
    origX: number;
    origY: number;
    moved: boolean;
  } | null>(null);

  useEffect(() => {
    if (standaloneRunnerId && !runnerProbe) {
      void probeRunnerComputer(standaloneRunnerId);
    }
  }, [standaloneRunnerId, runnerProbe, probeRunnerComputer]);

  // Close the floating drawer whenever leaving fullscreen.
  useEffect(() => {
    if (!isFullscreen) {
      setFloatingOpen(false);
    }
  }, [isFullscreen]);

  // Keep floating orb within viewport bounds on resize.
  useEffect(() => {
    if (!isFullscreen) return;
    const clampToContainer = () => {
      const rect = containerRef.current?.getBoundingClientRect();
      const maxX = Math.max(FLOATING_MARGIN, (rect?.width || window.innerWidth) - FLOATING_FAB_SIZE - FLOATING_MARGIN);
      const maxY = Math.max(FLOATING_MARGIN, (rect?.height || window.innerHeight) - FLOATING_FAB_SIZE - FLOATING_MARGIN);
      setFabPos((prev) => ({
        x: Math.min(Math.max(FLOATING_MARGIN, prev.x), maxX),
        y: Math.min(Math.max(FLOATING_MARGIN, prev.y), maxY),
      }));
    };
    clampToContainer();
    window.addEventListener('resize', clampToContainer);
    return () => window.removeEventListener('resize', clampToContainer);
  }, [isFullscreen]);

  const effectiveState = computerState || runnerComputerState;
  // Keep streamId stable across session switches on the same runner so switching conversations
  // never tears down the live WebRTC desktop stream or resets the chosen monitor.
  const activeStreamIdRef = useRef<{ runnerKey: string; streamId: string }>({
    runnerKey,
    streamId: effectiveState?.stream_id || `disp_${runnerKey}`,
  });
  if (activeStreamIdRef.current.runnerKey !== runnerKey) {
    activeStreamIdRef.current = {
      runnerKey,
      streamId: effectiveState?.stream_id || `disp_${runnerKey}`,
    };
  }
  const streamId = activeStreamIdRef.current.streamId;
  const isStreaming = Boolean(effectiveState?.streaming);
  const handoff = computerState?.handoff;
  const awaitingHuman = handoff?.state === 'awaiting_human';
  const interactive = humanControl || awaitingHuman;

  const displays = useMemo(
    () => (effectiveState?.displays && effectiveState.displays.length > 0 ? effectiveState.displays : runnerProbe?.displays || []),
    [effectiveState?.displays, runnerProbe?.displays],
  );

  const selectedDisplayId = streamPrefs?.displayId || '';
  const selectedResolution = streamPrefs?.resolutionKey || 'native';
  const selectedFps = streamPrefs?.fps || 30;

  const activeDisplayId =
    selectedDisplayId || effectiveState?.display_id || displays.find((d) => d.primary)?.id || displays[0]?.id || '';
  const effectiveFps = streamPrefs?.fps || effectiveState?.fps || selectedFps;
  const activeDisplay = useMemo(
    () => displays.find((d) => d.id === activeDisplayId) || displays.find((d) => d.primary) || displays[0] || null,
    [displays, activeDisplayId],
  );
  const initialResPreset = useMemo(
    () => RESOLUTION_PRESETS.find((p) => p.key === selectedResolution) || RESOLUTION_PRESETS[0],
    [selectedResolution],
  );

  const displayNativePixels = (d: { width: number; height: number; physical_width?: number; physical_height?: number; scale_factor?: number }) => {
    const pw = d.physical_width && d.physical_width > 0
      ? d.physical_width
      : d.scale_factor && d.scale_factor > 1
        ? Math.round(d.width * d.scale_factor)
        : d.width;
    const ph = d.physical_height && d.physical_height > 0
      ? d.physical_height
      : d.scale_factor && d.scale_factor > 1
        ? Math.round(d.height * d.scale_factor)
        : d.height;
    return { pw, ph };
  };

  const resolutionBadge = useMemo(() => {
    const w = effectiveState?.width || (activeDisplay ? displayNativePixels(activeDisplay).pw : 0);
    const h = effectiveState?.height || (activeDisplay ? displayNativePixels(activeDisplay).ph : 0);
    if (!w || !h) return null;
    const sf = effectiveState?.scale_factor || activeDisplay?.scale_factor || 1;
    return sf > 1 ? `${w}×${h} · ${sf}x` : `${w}×${h}`;
  }, [effectiveState?.width, effectiveState?.height, effectiveState?.scale_factor, activeDisplay]);

  const applyStreamSettings = (next: { displayId?: string; resKey?: string; fps?: number }) => {
    const nextDisplay = next.displayId !== undefined ? next.displayId : activeDisplayId;
    const nextResKey = next.resKey !== undefined ? next.resKey : selectedResolution;
    const nextFps = next.fps !== undefined ? next.fps : effectiveFps;
    const preset = RESOLUTION_PRESETS.find((p) => p.key === nextResKey) || RESOLUTION_PRESETS[0];

    setComputerStreamPrefs(runnerKey, {
      displayId: nextDisplay,
      resolutionKey: nextResKey,
      fps: nextFps,
    });

    void updateDisplaySession({
      session_id: activeSessionId,
      stream_id: streamId,
      display_id: nextDisplay || undefined,
      width: preset.width,
      height: preset.height,
      max_fps: nextFps,
    });
  };

  const handleFabPointerDown = (e: React.PointerEvent<HTMLButtonElement>) => {
    if (e.button !== 0) return;
    if (typeof e.currentTarget.setPointerCapture === 'function') {
      try {
        e.currentTarget.setPointerCapture(e.pointerId);
      } catch {
        // ignore synthetic events without active pointer
      }
    }
    dragRef.current = {
      pointerId: e.pointerId ?? 0,
      startClientX: e.clientX,
      startClientY: e.clientY,
      origX: fabPos.x,
      origY: fabPos.y,
      moved: false,
    };
  };

  const handleFabPointerMove = (e: React.PointerEvent<HTMLButtonElement>) => {
    const d = dragRef.current;
    if (!d || d.pointerId !== (e.pointerId ?? 0)) return;
    const dx = e.clientX - d.startClientX;
    const dy = e.clientY - d.startClientY;
    if (!d.moved && Math.hypot(dx, dy) > 4) {
      d.moved = true;
    }
    if (!d.moved) return;
    const rect = containerRef.current?.getBoundingClientRect();
    const maxX = Math.max(FLOATING_MARGIN, (rect?.width || window.innerWidth) - FLOATING_FAB_SIZE - FLOATING_MARGIN);
    const maxY = Math.max(FLOATING_MARGIN, (rect?.height || window.innerHeight) - FLOATING_FAB_SIZE - FLOATING_MARGIN);
    setFabPos({
      x: Math.min(Math.max(FLOATING_MARGIN, d.origX + dx), maxX),
      y: Math.min(Math.max(FLOATING_MARGIN, d.origY + dy), maxY),
    });
  };

  const handleFabPointerUp = (e: React.PointerEvent<HTMLButtonElement>) => {
    const d = dragRef.current;
    if (!d || d.pointerId !== (e.pointerId ?? 0)) return;
    dragRef.current = null;
    if (typeof e.currentTarget.hasPointerCapture === 'function' && e.currentTarget.hasPointerCapture(e.pointerId)) {
      e.currentTarget.releasePointerCapture(e.pointerId);
    }
    if (d.moved) {
      suppressClickRef.current = true;
    }
  };

  const handleFabClick = () => {
    if (suppressClickRef.current) {
      suppressClickRef.current = false;
      return;
    }
    setFloatingOpen((v) => !v);
  };

  const containerWidth = containerRef.current?.clientWidth || (typeof window !== 'undefined' ? window.innerWidth : 1280);
  const containerHeight = containerRef.current?.clientHeight || (typeof window !== 'undefined' ? window.innerHeight : 720);
  const openMenuLeft = fabPos.x > containerWidth / 2;
  const openMenuUp = fabPos.y > containerHeight / 2;

  const renderDisplaySelectors = (inFloating = false) => {
    const selectClass = inFloating
      ? 'rounded-md border border-white/15 bg-zinc-800/95 px-2 py-1 text-[11px] text-zinc-100 outline-none focus:border-sky-400 max-w-[180px]'
      : 'rounded-md border border-border bg-input px-2 py-1 text-[11px] text-foreground outline-none focus:border-accent';
    const labelClass = inFloating ? 'text-zinc-400 shrink-0' : 'text-foreground-subtle shrink-0';
    return (
      <>
        {displays.length > 0 && (
          <label className={`inline-flex items-center gap-1.5 ${inFloating ? 'justify-between w-full' : ''}`}>
            <span className={labelClass}>{t('computer.displaySelect')}</span>
            <select
              data-testid="computer-display-select"
              value={activeDisplayId}
              onChange={(e) => applyStreamSettings({ displayId: e.target.value })}
              className={selectClass}
            >
              {displays.map((d, idx) => {
                const { pw, ph } = displayNativePixels(d);
                const resLabel = d.scale_factor && d.scale_factor > 1
                  ? `${pw}×${ph} · ${d.scale_factor}x`
                  : `${d.width}×${d.height}`;
                return (
                  <option key={d.id} value={d.id} className={inFloating ? 'bg-zinc-900 text-zinc-100' : ''}>
                    {d.name || `#${idx + 1}`} ({resLabel}){d.primary ? ' ★' : ''}
                  </option>
                );
              })}
            </select>
          </label>
        )}

        <label className={`inline-flex items-center gap-1.5 ${inFloating ? 'justify-between w-full' : ''}`}>
          <span className={labelClass}>{t('computer.resolutionSelect')}</span>
          <select
            data-testid="computer-resolution-select"
            value={selectedResolution}
            onChange={(e) => applyStreamSettings({ resKey: e.target.value })}
            className={selectClass}
          >
            {RESOLUTION_PRESETS.map((p) => (
              <option key={p.key} value={p.key} className={inFloating ? 'bg-zinc-900 text-zinc-100' : ''}>
                {p.key === 'native' ? t('computer.resolutionNative') : p.key}
              </option>
            ))}
          </select>
        </label>

        <label className={`inline-flex items-center gap-1.5 ${inFloating ? 'justify-between w-full' : ''}`}>
          <span className={labelClass}>{t('computer.fpsSelect')}</span>
          <select
            data-testid="computer-fps-select"
            value={effectiveFps}
            onChange={(e) => applyStreamSettings({ fps: Number(e.target.value) })}
            className={selectClass}
          >
            {FPS_PRESETS.map((fps) => (
              <option key={fps} value={fps} className={inFloating ? 'bg-zinc-900 text-zinc-100' : ''}>
                {fps} FPS
              </option>
            ))}
          </select>
        </label>
      </>
    );
  };

  const renderActionButtons = (inFloating = false) => {
    const baseBtn = inFloating
      ? 'border-white/15 bg-white/5 text-zinc-200 hover:bg-white/15 hover:text-white'
      : 'border-border text-foreground-subtle hover:text-foreground hover:bg-hover';
    const activeControlBtn = inFloating
      ? 'bg-sky-500/25 border-sky-400/70 text-sky-200'
      : 'bg-accent/15 border-accent text-accent';
    const dangerBtn = inFloating
      ? 'border-red-400/50 bg-red-500/15 text-red-200 hover:bg-red-500/25'
      : 'border-destructive/40 text-destructive hover:bg-destructive/10';
    return (
      <>
        <button
          type="button"
          onClick={() => setHumanControl((v) => !v)}
          className={`inline-flex items-center justify-center gap-1 px-2.5 py-1.5 rounded-md border text-[11px] transition-colors ${
            interactive ? activeControlBtn : baseBtn
          }`}
        >
          <Hand size={12} />
          {interactive ? t('computer.releaseControl') : t('computer.takeControl')}
        </button>
        <button
          type="button"
          data-testid="computer-abort-action"
          onClick={() => {
            abortActiveSession();
            void sendComputerControl({
              session_id: activeSessionId,
              stream_id: streamId,
              action: 'emergency_stop',
            });
          }}
          className={`inline-flex items-center justify-center gap-1 px-2.5 py-1.5 rounded-md border text-[11px] transition-colors ${dangerBtn}`}
        >
          <OctagonX size={12} />
          {t('computer.emergencyStop')}
        </button>
        {inFloating && (
          <button
            type="button"
            data-testid="computer-floating-exit-fullscreen"
            onClick={() => {
              setFloatingOpen(false);
              if (standaloneRunnerId) {
                window.close();
                if (!window.closed) {
                  window.location.assign('/');
                }
              } else {
                setSidePaneFullscreen(false);
              }
            }}
            className="col-span-2 inline-flex items-center justify-center gap-1 px-2.5 py-1.5 rounded-md border border-white/20 bg-white/10 text-[11px] text-white hover:bg-white/20 transition-colors"
          >
            <Minimize2 size={12} />
            {t('computer.exitFullscreen')}
          </button>
        )}
      </>
    );
  };

  return (
    <div ref={containerRef} data-testid="computer-tab-panel" className="relative flex flex-col h-full bg-surface text-ink">
      {/* Docked toolbars (hidden in immersive fullscreen; collapsed into draggable floating orb) */}
      {!isFullscreen && (
        <>
          <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-2 border-b border-border text-xs">
            <div className="flex items-center gap-2 min-w-0">
              <Monitor size={14} className="shrink-0 text-accent" />
              <span className="font-medium truncate">
                {effectiveState?.active_window?.app_name
                  ? `${effectiveState.active_window.app_name}${effectiveState.active_window.title ? ` — ${effectiveState.active_window.title}` : ''}`
                  : t('computer.title')}
              </span>
              <span
                data-testid="display-transport-badge"
                className="px-1.5 py-0.5 rounded text-[10px] font-mono border border-border bg-surface-elevated text-ink-muted shrink-0"
              >
                {surfaceStats.transport === 'webrtc'
                  ? `WebRTC${surfaceStats.codec ? ` · ${surfaceStats.codec.toUpperCase()}` : ''}${surfaceStats.rttMs != null ? ` · ${surfaceStats.rttMs}ms` : ''}`
                  : 'MJPEG'}
              </span>
              {resolutionBadge ? (
                <span data-testid="computer-resolution-badge" className="text-[11px] text-ink-muted shrink-0">
                  {resolutionBadge}
                </span>
              ) : null}
            </div>
            <div className="flex items-center gap-1.5 shrink-0 flex-wrap">
              {renderActionButtons(false)}
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2 px-3 py-1.5 border-b border-border bg-surface-elevated/50 text-[11px]">
            {renderDisplaySelectors(false)}
          </div>
        </>
      )}

      {/* Handoff banner */}
      {awaitingHuman && (
        <div
          data-testid="computer-handoff-banner"
          className={
            isFullscreen
              ? 'absolute top-3 left-1/2 -translate-x-1/2 z-30 flex items-center justify-between gap-3 px-4 py-2 rounded-xl bg-surface/90 backdrop-blur-md border border-warning/40 shadow-lg text-xs max-w-[90vw]'
              : 'flex items-center justify-between gap-3 px-3 py-2 bg-warning/15 border-b border-warning/30 text-xs'
          }
        >
          <div className="min-w-0">
            <div className="font-medium text-warning">{t('computer.handoffTitle')}</div>
            <div className="text-ink-muted truncate">
              {[handoff?.reason, handoff?.message].filter(Boolean).join(' — ') || t('computer.handoffDesc')}
            </div>
          </div>
          <div className="flex items-center gap-1.5 shrink-0">
            <button
              type="button"
              data-testid="computer-handoff-resume"
              onClick={() => resolveComputerHandoff(activeSessionId, true)}
              className="px-2.5 py-1 rounded-md bg-accent text-white text-[11px] font-medium"
            >
              {t('computer.handoffResume')}
            </button>
            <button
              type="button"
              data-testid="computer-handoff-cancel"
              onClick={() => resolveComputerHandoff(activeSessionId, false)}
              className="px-2.5 py-1 rounded-md border border-border text-[11px] text-ink-muted hover:text-ink"
            >
              {t('computer.handoffCancel')}
            </button>
          </div>
        </div>
      )}

      {/* Shared WebRTC + MJPEG fallback surface */}
      <WebRTCDisplaySurface
        sessionId={activeSessionId}
        streamId={streamId}
        runnerId={runnerKey}
        targetKind="desktop"
        initialDisplayId={activeDisplayId || undefined}
        initialWidth={initialResPreset.width}
        initialHeight={initialResPreset.height}
        initialMaxFps={effectiveFps}
        fullscreen={isFullscreen}
        interactive={interactive}
        onStatsChange={setSurfaceStats}
      />

      {/* Fullscreen draggable translucent floating orb & expandable control card */}
      {isFullscreen && (
        <div
          style={{ left: `${fabPos.x}px`, top: `${fabPos.y}px` }}
          className="absolute z-40 select-none"
        >
          <button
            type="button"
            data-testid="computer-floating-orb"
            title={t('computer.floatingControls')}
            aria-label={t('computer.floatingControls')}
            onPointerDown={handleFabPointerDown}
            onPointerMove={handleFabPointerMove}
            onPointerUp={handleFabPointerUp}
            onClick={handleFabClick}
            className={`relative flex size-11 items-center justify-center rounded-full border shadow-lg backdrop-blur-md transition-all touch-none cursor-grab active:cursor-grabbing ${
              floatingOpen
                ? 'bg-zinc-900/92 border-sky-400/70 text-sky-300 opacity-100'
                : 'bg-zinc-900/55 border-white/25 text-white/90 opacity-70 hover:opacity-100 hover:bg-zinc-900/85'
            }`}
          >
            {floatingOpen ? <X size={18} /> : <SlidersHorizontal size={18} />}
            <span
              className={`absolute top-1.5 right-1.5 size-2 rounded-full ${
                interactive ? 'bg-emerald-400' : isStreaming ? 'bg-sky-400' : 'bg-zinc-400'
              }`}
            />
          </button>

          {floatingOpen && (
            <div
              data-testid="computer-floating-menu"
              className={`absolute ${openMenuLeft ? 'right-0' : 'left-0'} ${
                openMenuUp ? 'bottom-13' : 'top-13'
              } w-76 max-w-[calc(100vw-24px)] rounded-xl border border-white/15 bg-zinc-900/90 text-zinc-100 backdrop-blur-xl shadow-2xl p-3 space-y-3 text-xs`}
            >
              <div className="flex items-center justify-between gap-2 pb-2 border-b border-white/10">
                <div className="flex items-center gap-1.5 min-w-0">
                  <Monitor size={14} className="shrink-0 text-sky-400" />
                  <span className="font-medium text-zinc-100 truncate">{t('computer.floatingControlsTitle')}</span>
                </div>
                <span
                  data-testid="display-transport-badge"
                  className="px-1.5 py-0.5 rounded text-[10px] font-mono border border-white/15 bg-white/10 text-zinc-200 shrink-0"
                >
                  {surfaceStats.transport === 'webrtc'
                    ? `WebRTC${surfaceStats.codec ? ` · ${surfaceStats.codec.toUpperCase()}` : ''}${surfaceStats.rttMs != null ? ` · ${surfaceStats.rttMs}ms` : ''}`
                    : 'MJPEG'}
                </span>
              </div>

              {resolutionBadge && (
                <div className="flex items-center justify-between text-[11px] text-zinc-300">
                  <span className="truncate">
                    {effectiveState?.active_window?.app_name || activeDisplay?.name || t('computer.title')}
                  </span>
                  <span data-testid="computer-resolution-badge" className="font-mono text-zinc-200 shrink-0">
                    {resolutionBadge}
                  </span>
                </div>
              )}

              <div className="space-y-2 text-[11px]">
                {renderDisplaySelectors(true)}
              </div>

              <div className="grid grid-cols-2 gap-1.5 pt-2 border-t border-white/10">
                {renderActionButtons(true)}
              </div>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
