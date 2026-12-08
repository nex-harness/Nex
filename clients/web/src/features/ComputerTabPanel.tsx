import React, { useMemo, useState } from 'react';
import { Monitor, Hand, OctagonX, Play, Square, Maximize2, Minimize2 } from 'lucide-react';
import { useNexStore } from '../core/store';
import { formatMsg, type MessageKey } from '../i18n/messages';
import { WebRTCDisplaySurface } from './WebRTCDisplaySurface';

const RESOLUTION_PRESETS = [
  { key: 'native', width: 0, height: 0 },
  { key: '1920x1080', width: 1920, height: 1080 },
  { key: '1600x900', width: 1600, height: 900 },
  { key: '1280x720', width: 1280, height: 720 },
  { key: '960x540', width: 960, height: 540 },
] as const;

const FPS_PRESETS = [15, 30, 60] as const;

export function ComputerTabPanel() {
  const locale = useNexStore((s) => s.locale);
  const t = (key: MessageKey) => formatMsg(locale, key);
  const activeSessionId = useNexStore((s) => s.activeSessionId) || 'default';
  const selectedRunnerId = useNexStore((s) => s.selectedRunnerId);
  const computerState = useNexStore((s) => s.computerStates[activeSessionId]);
  const runnerProbe = useNexStore((s) => (selectedRunnerId ? s.computerProbes[selectedRunnerId] : undefined));
  const sendComputerControl = useNexStore((s) => s.sendComputerControl);
  const updateDisplaySession = useNexStore((s) => s.updateDisplaySession);
  const resolveComputerHandoff = useNexStore((s) => s.resolveComputerHandoff);
  const sidePaneFullscreen = useNexStore((s) => s.sidePaneFullscreen);
  const toggleSidePaneFullscreen = useNexStore((s) => s.toggleSidePaneFullscreen);

  const [humanControl, setHumanControl] = useState(false);
  const [selectedDisplayId, setSelectedDisplayId] = useState<string>('');
  const [selectedResolution, setSelectedResolution] = useState<string>('native');
  const [selectedFps, setSelectedFps] = useState<number>(30);
  const [surfaceStats, setSurfaceStats] = useState<{
    transport: 'webrtc' | 'mjpeg_fallback';
    codec?: string;
    rttMs?: number;
  }>({ transport: 'mjpeg_fallback' });

  const streamId = computerState?.stream_id || `disp_${activeSessionId}`;
  const isStreaming = Boolean(computerState?.streaming);
  const handoff = computerState?.handoff;
  const awaitingHuman = handoff?.state === 'awaiting_human';
  const interactive = humanControl || awaitingHuman;

  const displays = useMemo(
    () => (computerState?.displays && computerState.displays.length > 0 ? computerState.displays : runnerProbe?.displays || []),
    [computerState?.displays, runnerProbe?.displays],
  );

  const activeDisplayId = selectedDisplayId || computerState?.display_id || displays.find((d) => d.primary)?.id || displays[0]?.id || '';
  const effectiveFps = computerState?.fps || selectedFps;

  const applyStreamSettings = (next: { displayId?: string; resKey?: string; fps?: number }) => {
    const nextDisplay = next.displayId !== undefined ? next.displayId : activeDisplayId;
    const nextResKey = next.resKey !== undefined ? next.resKey : selectedResolution;
    const nextFps = next.fps !== undefined ? next.fps : effectiveFps;
    const preset = RESOLUTION_PRESETS.find((p) => p.key === nextResKey) || RESOLUTION_PRESETS[0];

    if (next.displayId !== undefined) setSelectedDisplayId(next.displayId);
    if (next.resKey !== undefined) setSelectedResolution(next.resKey);
    if (next.fps !== undefined) setSelectedFps(next.fps);

    void updateDisplaySession({
      session_id: activeSessionId,
      stream_id: streamId,
      display_id: nextDisplay || undefined,
      width: preset.width,
      height: preset.height,
      max_fps: nextFps,
    });
  };

  return (
    <div data-testid="computer-tab-panel" className="flex flex-col h-full bg-surface text-ink">
      {/* Primary Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-2 border-b border-border text-xs">
        <div className="flex items-center gap-2 min-w-0">
          <Monitor size={14} className="shrink-0 text-accent" />
          <span className="font-medium truncate">
            {computerState?.active_window?.app_name
              ? `${computerState.active_window.app_name}${computerState.active_window.title ? ` — ${computerState.active_window.title}` : ''}`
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
          {computerState?.logical_width && computerState?.logical_height ? (
            <span className="text-[11px] text-ink-muted shrink-0">
              {computerState.logical_width}×{computerState.logical_height}
            </span>
          ) : null}
        </div>
        <div className="flex items-center gap-1.5 shrink-0 flex-wrap">
          <button
            type="button"
            onClick={() => setHumanControl((v) => !v)}
            className={`inline-flex items-center gap-1 px-2 py-1 rounded-md border text-[11px] transition-colors ${
              interactive
                ? 'bg-accent/15 border-accent text-accent'
                : 'border-border text-ink-muted hover:text-ink'
            }`}
          >
            <Hand size={12} />
            {interactive ? t('computer.releaseControl') : t('computer.takeControl')}
          </button>
          <button
            type="button"
            onClick={() =>
              void sendComputerControl({
                session_id: activeSessionId,
                stream_id: streamId,
                action: isStreaming ? 'stream_stop' : 'stream_start',
              })
            }
            className="inline-flex items-center gap-1 px-2 py-1 rounded-md border border-border text-[11px] text-ink-muted hover:text-ink"
          >
            {isStreaming ? <Square size={11} /> : <Play size={11} />}
            {isStreaming ? t('computer.stopStream') : t('computer.startStream')}
          </button>
          <button
            type="button"
            onClick={() =>
              void sendComputerControl({
                session_id: activeSessionId,
                stream_id: streamId,
                action: 'emergency_stop',
              })
            }
            className="inline-flex items-center gap-1 px-2 py-1 rounded-md border border-danger/40 text-[11px] text-danger hover:bg-danger/10"
          >
            <OctagonX size={12} />
            {t('computer.emergencyStop')}
          </button>
          <button
            type="button"
            data-testid="computer-fullscreen-toggle"
            onClick={toggleSidePaneFullscreen}
            title={t(sidePaneFullscreen ? 'sidePane.exitFullscreen' : 'sidePane.enterFullscreen')}
            className={`inline-flex items-center justify-center size-7 rounded-md border text-[11px] transition-colors ${
              sidePaneFullscreen
                ? 'bg-accent/15 border-accent text-accent'
                : 'border-border text-ink-muted hover:text-ink'
            }`}
          >
            {sidePaneFullscreen ? <Minimize2 size={12} /> : <Maximize2 size={12} />}
          </button>
        </div>
      </div>

      {/* Display / Resolution / Refresh Rate Controls Bar */}
      <div className="flex flex-wrap items-center gap-2 px-3 py-1.5 border-b border-border bg-surface-elevated/50 text-[11px]">
        {displays.length > 0 && (
          <label className="inline-flex items-center gap-1.5">
            <span className="text-ink-muted">{t('computer.displaySelect')}</span>
            <select
              data-testid="computer-display-select"
              value={activeDisplayId}
              onChange={(e) => applyStreamSettings({ displayId: e.target.value })}
              className="rounded-md border border-border bg-surface px-2 py-0.5 text-[11px] text-ink outline-none focus:border-accent"
            >
              {displays.map((d, idx) => (
                <option key={d.id} value={d.id}>
                  {d.name || `#${idx + 1}`} ({d.width}×{d.height}){d.primary ? ' ★' : ''}
                </option>
              ))}
            </select>
          </label>
        )}

        <label className="inline-flex items-center gap-1.5">
          <span className="text-ink-muted">{t('computer.resolutionSelect')}</span>
          <select
            data-testid="computer-resolution-select"
            value={selectedResolution}
            onChange={(e) => applyStreamSettings({ resKey: e.target.value })}
            className="rounded-md border border-border bg-surface px-2 py-0.5 text-[11px] text-ink outline-none focus:border-accent"
          >
            {RESOLUTION_PRESETS.map((p) => (
              <option key={p.key} value={p.key}>
                {p.key === 'native' ? t('computer.resolutionNative') : p.key}
              </option>
            ))}
          </select>
        </label>

        <label className="inline-flex items-center gap-1.5">
          <span className="text-ink-muted">{t('computer.fpsSelect')}</span>
          <select
            data-testid="computer-fps-select"
            value={effectiveFps}
            onChange={(e) => applyStreamSettings({ fps: Number(e.target.value) })}
            className="rounded-md border border-border bg-surface px-2 py-0.5 text-[11px] text-ink outline-none focus:border-accent"
          >
            {FPS_PRESETS.map((fps) => (
              <option key={fps} value={fps}>
                {fps} FPS
              </option>
            ))}
          </select>
        </label>
      </div>

      {/* Handoff banner */}
      {awaitingHuman && (
        <div
          data-testid="computer-handoff-banner"
          className="flex items-center justify-between gap-3 px-3 py-2 bg-warning/15 border-b border-warning/30 text-xs"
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
        targetKind="desktop"
        interactive={interactive}
        onStatsChange={setSurfaceStats}
      />
    </div>
  );
}
