import React, { useState } from 'react';
import { Monitor, Hand, OctagonX, Play, Square } from 'lucide-react';
import { useNexStore } from '../core/store';
import { formatMsg, type MessageKey } from '../i18n/messages';
import { WebRTCDisplaySurface } from './WebRTCDisplaySurface';

export function ComputerTabPanel() {
  const locale = useNexStore((s) => s.locale);
  const t = (key: MessageKey) => formatMsg(locale, key);
  const activeSessionId = useNexStore((s) => s.activeSessionId) || 'default';
  const computerState = useNexStore((s) => s.computerStates[activeSessionId]);
  const sendComputerControl = useNexStore((s) => s.sendComputerControl);
  const resolveComputerHandoff = useNexStore((s) => s.resolveComputerHandoff);

  const [humanControl, setHumanControl] = useState(false);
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

  return (
    <div data-testid="computer-tab-panel" className="flex flex-col h-full bg-surface text-ink">
      {/* Toolbar */}
      <div className="flex items-center justify-between gap-2 px-3 py-2 border-b border-border text-xs">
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
        <div className="flex items-center gap-1.5 shrink-0">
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
        </div>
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
