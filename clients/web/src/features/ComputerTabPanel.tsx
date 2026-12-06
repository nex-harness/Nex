import React, { useEffect, useRef, useState } from 'react';
import { Monitor, Hand, OctagonX, Play, Square } from 'lucide-react';
import { useNexStore } from '../core/store';
import { wsClient } from '../core/wsClient';
import { formatMsg, type MessageKey } from '../i18n/messages';

export function ComputerTabPanel() {
  const locale = useNexStore((s) => s.locale);
  const t = (key: MessageKey) => formatMsg(locale, key);
  const activeSessionId = useNexStore((s) => s.activeSessionId) || 'default';
  const computerState = useNexStore((s) => s.computerStates[activeSessionId]);
  const sendComputerControl = useNexStore((s) => s.sendComputerControl);
  const sendComputerInput = useNexStore((s) => s.sendComputerInput);
  const resolveComputerHandoff = useNexStore((s) => s.resolveComputerHandoff);

  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const [humanControl, setHumanControl] = useState(false);
  const [hasFrame, setHasFrame] = useState(false);

  const streamId = computerState?.stream_id || `cu_${activeSessionId}`;
  const isStreaming = Boolean(computerState?.streaming);
  const handoff = computerState?.handoff;
  const awaitingHuman = handoff?.state === 'awaiting_human';
  const interactive = humanControl || awaitingHuman;

  const logicalW = computerState?.width || 1280;
  const logicalH = computerState?.height || 800;

  useEffect(() => {
    let active = true;
    void sendComputerControl({
      session_id: activeSessionId,
      stream_id: streamId,
      action: 'stream_start',
    });

    const off = wsClient.onComputerFrame(streamId, (jpeg) => {
      if (!active) return;
      const blob = new Blob([jpeg as unknown as BlobPart], { type: 'image/jpeg' });
      void createImageBitmap(blob)
        .then((bmp) => {
          if (!active) {
            bmp.close();
            return;
          }
          const canvas = canvasRef.current;
          if (canvas) {
            if (canvas.width !== bmp.width || canvas.height !== bmp.height) {
              canvas.width = bmp.width;
              canvas.height = bmp.height;
            }
            const ctx = canvas.getContext('2d');
            ctx?.drawImage(bmp, 0, 0);
            setHasFrame(true);
          }
          bmp.close();
        })
        .catch(() => {
          // ignore malformed frame
        });
    });

    return () => {
      active = false;
      off();
      void sendComputerControl({
        session_id: activeSessionId,
        stream_id: streamId,
        action: 'stream_stop',
      });
    };
  }, [activeSessionId, streamId, sendComputerControl]);

  const mapPointer = (e: React.MouseEvent<HTMLCanvasElement>) => {
    const rect = e.currentTarget.getBoundingClientRect();
    const scaleX = (e.currentTarget.width || logicalW) / Math.max(1, rect.width);
    const scaleY = (e.currentTarget.height || logicalH) / Math.max(1, rect.height);
    return {
      x: Math.round((e.clientX - rect.left) * scaleX),
      y: Math.round((e.clientY - rect.top) * scaleY),
    };
  };

  const handleMouseDown = (e: React.MouseEvent<HTMLCanvasElement>) => {
    if (!interactive) return;
    e.currentTarget.focus();
    const { x, y } = mapPointer(e);
    const btn = e.button === 2 ? 'right' : e.button === 1 ? 'middle' : 'left';
    sendComputerInput({
      session_id: activeSessionId,
      stream_id: streamId,
      kind: 'mouse',
      type: 'click',
      x,
      y,
      button: btn,
      click_count: e.detail || 1,
    });
  };

  const handleWheel = (e: React.WheelEvent<HTMLCanvasElement>) => {
    if (!interactive) return;
    const { x, y } = mapPointer(e);
    sendComputerInput({
      session_id: activeSessionId,
      stream_id: streamId,
      kind: 'wheel',
      x,
      y,
      delta_x: Math.round(e.deltaX / 30),
      delta_y: Math.round(-e.deltaY / 30),
    });
  };

  const handleKeyDown = (e: React.KeyboardEvent<HTMLCanvasElement>) => {
    if (!interactive) return;
    e.preventDefault();
    if (e.key.length === 1 && !e.metaKey && !e.ctrlKey && !e.altKey) {
      sendComputerInput({
        session_id: activeSessionId,
        stream_id: streamId,
        kind: 'key',
        text: e.key,
      });
      return;
    }
    const parts: string[] = [];
    if (e.metaKey) parts.push('cmd');
    if (e.ctrlKey) parts.push('ctrl');
    if (e.altKey) parts.push('alt');
    if (e.shiftKey) parts.push('shift');
    parts.push(e.key.toLowerCase());
    sendComputerInput({
      session_id: activeSessionId,
      stream_id: streamId,
      kind: 'key',
      key: parts.join('+'),
    });
  };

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

      {/* Live Desktop Canvas */}
      <div className="flex-1 relative overflow-auto flex items-center justify-center bg-black/90 p-2">
        <canvas
          ref={canvasRef}
          data-testid="computer-canvas"
          tabIndex={0}
          onMouseDown={handleMouseDown}
          onWheel={handleWheel}
          onKeyDown={handleKeyDown}
          onContextMenu={(e) => {
            if (interactive) e.preventDefault();
          }}
          className={`max-w-full max-h-full object-contain outline-none ${
            interactive ? 'cursor-crosshair ring-1 ring-accent' : 'cursor-default'
          }`}
        />
        {!hasFrame && (
          <div className="absolute inset-0 flex flex-col items-center justify-center text-xs text-ink-muted gap-2 pointer-events-none">
            <Monitor size={24} className="opacity-50" />
            <span>{t('computer.waitingFrame')}</span>
          </div>
        )}
      </div>
    </div>
  );
}
