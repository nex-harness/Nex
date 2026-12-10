import React, { useEffect, useRef, useState } from 'react';
import { Monitor } from 'lucide-react';
import { useNexStore } from '../core/store';
import { wsClient } from '../core/wsClient';
import { formatMsg, type MessageKey } from '../i18n/messages';

export interface WebRTCDisplaySurfaceProps {
  sessionId: string;
  streamId: string;
  runnerId?: string;
  targetKind?: 'desktop' | 'browser';
  initialDisplayId?: string;
  initialWidth?: number;
  initialHeight?: number;
  initialMaxFps?: number;
  fullscreen?: boolean;
  interactive: boolean;
  onStatsChange?: (stats: { transport: 'webrtc' | 'mjpeg_fallback'; codec?: string; rttMs?: number }) => void;
}

/**
 * Shared low-latency display surface (Spec 19):
 * 1. Negotiates WebRTC (video + RTCDataChannel "nex-input") via display.session.start / display.webrtc.offer / ice.
 * 2. Automatically falls back to 0x11 WS binary MJPEG <canvas> when WebRTC or UDP is unavailable.
 */
export function WebRTCDisplaySurface({
  sessionId,
  streamId,
  runnerId = '',
  targetKind = 'desktop',
  initialDisplayId,
  initialWidth,
  initialHeight,
  initialMaxFps,
  fullscreen = false,
  interactive,
  onStatsChange,
}: WebRTCDisplaySurfaceProps) {
  const locale = useNexStore((s) => s.locale);
  const t = (key: MessageKey) => formatMsg(locale, key);
  const startDisplaySession = useNexStore((s) => s.startDisplaySession);
  const updateDisplaySession = useNexStore((s) => s.updateDisplaySession);
  const stopDisplaySession = useNexStore((s) => s.stopDisplaySession);
  const sendDisplayWebRTCOffer = useNexStore((s) => s.sendDisplayWebRTCOffer);
  const sendDisplayWebRTCICE = useNexStore((s) => s.sendDisplayWebRTCICE);
  const sendComputerInput = useNexStore((s) => s.sendComputerInput);

  const videoRef = useRef<HTMLVideoElement | null>(null);
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const dcRef = useRef<RTCDataChannel | null>(null);
  const pcRef = useRef<RTCPeerConnection | null>(null);
  const sessionIdRef = useRef(sessionId);
  sessionIdRef.current = sessionId;
  const initialOptsRef = useRef({
    displayId: initialDisplayId,
    width: initialWidth,
    height: initialHeight,
    maxFps: initialMaxFps,
  });
  initialOptsRef.current = {
    displayId: initialDisplayId,
    width: initialWidth,
    height: initialHeight,
    maxFps: initialMaxFps,
  };
  const onStatsChangeRef = useRef(onStatsChange);
  onStatsChangeRef.current = onStatsChange;

  const [transport, setTransport] = useState<'webrtc' | 'mjpeg_fallback'>('mjpeg_fallback');
  const [hasFrame, setHasFrame] = useState(false);
  const [cursorStyle, setCursorStyle] = useState<string>('default');

  useEffect(() => {
    let alive = true;
    let unsubICE: (() => void) | null = null;
    let statsTimer: number | null = null;
    let connectTimer: number | null = null;
    let fellBack = false;
    const bootstrapSessionId = sessionIdRef.current;

    const clearConnectTimer = () => {
      if (connectTimer !== null) {
        window.clearTimeout(connectTimer);
        connectTimer = null;
      }
    };

    const triggerMJPEGFallback = () => {
      if (!alive || fellBack) return;
      fellBack = true;
      clearConnectTimer();
      if (statsTimer !== null) {
        window.clearInterval(statsTimer);
        statsTimer = null;
      }
      dcRef.current?.close();
      dcRef.current = null;
      pcRef.current?.close();
      pcRef.current = null;
      setTransport('mjpeg_fallback');
      setHasFrame(false);
      onStatsChangeRef.current?.({ transport: 'mjpeg_fallback' });
      void updateDisplaySession({
        session_id: sessionIdRef.current,
        stream_id: streamId,
        runner_id: runnerId || undefined,
        transport: 'mjpeg_fallback',
      });
    };

    // Always subscribe to 0x11 MJPEG fallback frames
    const offFrame = wsClient.onComputerFrame(streamId, (jpeg) => {
      if (!alive) return;
      const blob = new Blob([jpeg as unknown as BlobPart], { type: 'image/jpeg' });
      void createImageBitmap(blob)
        .then((bmp) => {
          if (!alive) {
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
          // ignore malformed JPEG frame
        });
    });

    const bootstrap = async () => {
      const initOpts = initialOptsRef.current;
      const st = await startDisplaySession({
        session_id: bootstrapSessionId,
        stream_id: streamId,
        target_kind: targetKind,
        ...(initOpts.displayId ? { display_id: initOpts.displayId } : {}),
        ...(initOpts.width && initOpts.width > 0 ? { width: initOpts.width } : {}),
        ...(initOpts.height && initOpts.height > 0 ? { height: initOpts.height } : {}),
        ...(initOpts.maxFps && initOpts.maxFps > 0 ? { max_fps: initOpts.maxFps } : {}),
      });
      if (!alive) return;

      const wantWebRTC = st?.transport === 'webrtc' && typeof RTCPeerConnection !== 'undefined';
      if (!wantWebRTC) {
        setTransport('mjpeg_fallback');
        onStatsChangeRef.current?.({ transport: 'mjpeg_fallback' });
        return;
      }

      try {
        const iceServers: RTCIceServer[] = Array.isArray(st.ice_servers)
          ? st.ice_servers
              .filter((s) => Array.isArray(s.urls) && s.urls.length > 0)
              .map((s) => ({
                urls: s.urls,
                ...(s.username ? { username: s.username, credential: s.credential } : {}),
              }))
          : [{ urls: ['stun:stun.l.google.com:19302'] }];

        const pc = new RTCPeerConnection({ iceServers });
        pcRef.current = pc;

        pc.addTransceiver('video', { direction: 'recvonly' });
        const dc = pc.createDataChannel('nex-input', { ordered: true });
        dcRef.current = dc;

        dc.onmessage = (ev) => {
          try {
            const msg = JSON.parse(String(ev.data)) as { kind?: string; shape?: string; text?: string };
            if (msg.kind === 'cursor_shape' && msg.shape) {
              setCursorStyle(msg.shape);
            }
          } catch {
            // ignore non-JSON control messages
          }
        };

        pc.ontrack = (ev) => {
          const video = videoRef.current;
          if (video && ev.streams[0]) {
            video.srcObject = ev.streams[0];
            void video.play().catch(() => {});
            setTransport('webrtc');
          }
        };

        pc.onicecandidate = (ev) => {
          if (ev.candidate) {
            sendDisplayWebRTCICE({
              session_id: sessionIdRef.current,
              stream_id: streamId,
              candidate: ev.candidate.candidate,
              sdp_mid: ev.candidate.sdpMid || undefined,
              sdp_mline_index: ev.candidate.sdpMLineIndex ?? undefined,
            });
          }
        };

        pc.onconnectionstatechange = () => {
          if (!alive) return;
          if (pc.connectionState === 'connected') {
            clearConnectTimer();
          } else if (pc.connectionState === 'failed' || pc.connectionState === 'disconnected') {
            triggerMJPEGFallback();
          }
        };

        unsubICE = wsClient.onFrame((env) => {
          if (env.type !== 'display.webrtc.ice' || !env.payload) return;
          const p = env.payload as { stream_id?: string; candidate?: string; sdp_mid?: string; sdp_mline_index?: number };
          if (p.stream_id !== streamId || !p.candidate) return;
          void pc.addIceCandidate({
            candidate: p.candidate,
            sdpMid: p.sdp_mid,
            sdpMLineIndex: p.sdp_mline_index,
          }).catch(() => {});
        });

        const offer = await pc.createOffer();
        await pc.setLocalDescription(offer);
        const answer = await sendDisplayWebRTCOffer({
          session_id: bootstrapSessionId,
          stream_id: streamId,
          sdp: offer.sdp || '',
          ice_servers: st.ice_servers,
        });
        if (!alive || !answer?.sdp) {
          triggerMJPEGFallback();
          return;
        }
        await pc.setRemoteDescription({ type: 'answer', sdp: answer.sdp });
        setTransport('webrtc');
        onStatsChangeRef.current?.({ transport: 'webrtc', codec: answer.codec || st.codec });

        // Fast ICE connection timeout guard (5s) for isolated networks where UDP is blocked.
        connectTimer = window.setTimeout(() => {
          if (!alive || fellBack) return;
          if (pc.connectionState !== 'connected') {
            triggerMJPEGFallback();
          }
        }, 5000);

        statsTimer = window.setInterval(async () => {
          if (!alive || pc.connectionState !== 'connected') return;
          try {
            const report = await pc.getStats();
            let rttMs: number | undefined;
            report.forEach((stat) => {
              if (stat.type === 'candidate-pair' && stat.state === 'succeeded' && typeof stat.currentRoundTripTime === 'number') {
                rttMs = Math.round(stat.currentRoundTripTime * 1000);
              }
            });
            onStatsChangeRef.current?.({ transport: 'webrtc', codec: answer.codec || st.codec, rttMs });
          } catch {
            // ignore stats errors
          }
        }, 2500);
      } catch {
        triggerMJPEGFallback();
      }
    };

    void bootstrap();

    return () => {
      alive = false;
      offFrame();
      unsubICE?.();
      clearConnectTimer();
      if (statsTimer !== null) window.clearInterval(statsTimer);
      dcRef.current?.close();
      dcRef.current = null;
      pcRef.current?.close();
      pcRef.current = null;
      void stopDisplaySession({ session_id: bootstrapSessionId, stream_id: streamId });
    };
  }, [streamId, runnerId, targetKind, startDisplaySession, updateDisplaySession, stopDisplaySession, sendDisplayWebRTCOffer, sendDisplayWebRTCICE]);

  const dispatchInput = (ev: Parameters<typeof sendComputerInput>[0]) => {
    const dc = dcRef.current;
    if (dc && dc.readyState === 'open') {
      try {
        dc.send(JSON.stringify({ ...ev, session_id: sessionId, stream_id: streamId }));
        return;
      } catch {
        // fallback to WS
      }
    }
    sendComputerInput({ ...ev, session_id: sessionId, stream_id: streamId });
  };

  const normalizedPointer = (e: React.MouseEvent<HTMLElement>) => {
    const el = e.currentTarget;
    const rect = el.getBoundingClientRect();
    let contentW = rect.width;
    let contentH = rect.height;
    let offX = rect.left;
    let offY = rect.top;
    // Account for object-contain letterboxing inside full-size <video> / <canvas>
    const intrinsicW =
      el instanceof HTMLVideoElement
        ? el.videoWidth
        : el instanceof HTMLCanvasElement
          ? el.width
          : 0;
    const intrinsicH =
      el instanceof HTMLVideoElement
        ? el.videoHeight
        : el instanceof HTMLCanvasElement
          ? el.height
          : 0;
    if (intrinsicW > 0 && intrinsicH > 0 && rect.width > 0 && rect.height > 0) {
      const scale = Math.min(rect.width / intrinsicW, rect.height / intrinsicH);
      contentW = intrinsicW * scale;
      contentH = intrinsicH * scale;
      offX = rect.left + (rect.width - contentW) / 2;
      offY = rect.top + (rect.height - contentH) / 2;
    }
    const nx = Math.max(0, Math.min(1, (e.clientX - offX) / Math.max(1, contentW)));
    const ny = Math.max(0, Math.min(1, (e.clientY - offY) / Math.max(1, contentH)));
    return { norm_x: nx, norm_y: ny, normalized: true };
  };

  const modifierBits = (e: { shiftKey: boolean; ctrlKey: boolean; altKey: boolean; metaKey: boolean }) =>
    (e.shiftKey ? 1 : 0) | (e.ctrlKey ? 2 : 0) | (e.altKey ? 4 : 0) | (e.metaKey ? 8 : 0);

  const handleMouseEvent = (type: 'move' | 'down' | 'up') => (e: React.MouseEvent<HTMLElement>) => {
    if (!interactive) return;
    if (type === 'down') e.currentTarget.focus();
    const btn = e.button === 2 ? 'right' : e.button === 1 ? 'middle' : 'left';
    dispatchInput({
      kind: 'mouse',
      type,
      ...normalizedPointer(e),
      button: type === 'move' ? 'none' : btn,
      modifiers: modifierBits(e),
    });
  };

  const handleWheel = (e: React.WheelEvent<HTMLElement>) => {
    if (!interactive) return;
    dispatchInput({
      kind: 'wheel',
      ...normalizedPointer(e),
      delta_x: Math.round(e.deltaX / 30),
      delta_y: Math.round(-e.deltaY / 30),
      modifiers: modifierBits(e),
    });
  };

  const handleKey = (type: 'keydown' | 'keyup') => (e: React.KeyboardEvent<HTMLElement>) => {
    if (!interactive) return;
    e.preventDefault();
    if (type === 'keydown' && e.key.length === 1 && !e.metaKey && !e.ctrlKey && !e.altKey) {
      dispatchInput({ kind: 'text_commit', text: e.key });
      return;
    }
    dispatchInput({
      kind: 'key',
      type,
      key: e.key,
      code: e.code,
      modifiers: modifierBits(e),
    });
  };

  const interactiveClass = interactive
    ? 'ring-1 ring-accent outline-none'
    : 'cursor-default outline-none';

  return (
    <div
      className={`flex-1 relative overflow-hidden flex items-center justify-center bg-black ${
        fullscreen ? 'p-0' : 'p-2'
      }`}
    >
      <video
        ref={videoRef}
        data-testid="display-webrtc-video"
        autoPlay
        playsInline
        muted
        tabIndex={0}
        onLoadedData={(e) => {
          if (e.currentTarget.videoWidth > 0) setHasFrame(true);
        }}
        onPlaying={(e) => {
          if (e.currentTarget.videoWidth > 0) setHasFrame(true);
        }}
        onMouseMove={handleMouseEvent('move')}
        onMouseDown={handleMouseEvent('down')}
        onMouseUp={handleMouseEvent('up')}
        onWheel={handleWheel}
        onKeyDown={handleKey('keydown')}
        onKeyUp={handleKey('keyup')}
        onContextMenu={(e) => {
          if (interactive) e.preventDefault();
        }}
        style={{ cursor: interactive ? cursorStyle : 'default' }}
        className={`${fullscreen ? 'w-full h-full' : 'max-w-full max-h-full'} object-contain ${interactiveClass} ${
          transport === 'webrtc' ? 'block' : 'hidden'
        }`}
      />
      <canvas
        ref={canvasRef}
        data-testid="computer-canvas"
        tabIndex={0}
        onMouseMove={handleMouseEvent('move')}
        onMouseDown={handleMouseEvent('down')}
        onMouseUp={handleMouseEvent('up')}
        onWheel={handleWheel}
        onKeyDown={handleKey('keydown')}
        onKeyUp={handleKey('keyup')}
        onContextMenu={(e) => {
          if (interactive) e.preventDefault();
        }}
        style={{ cursor: interactive ? cursorStyle : 'default' }}
        className={`${fullscreen ? 'w-full h-full' : 'max-w-full max-h-full'} object-contain ${interactiveClass} ${
          transport === 'mjpeg_fallback' ? 'block' : 'hidden'
        }`}
      />
      {!hasFrame && (
        <div className="absolute inset-0 flex flex-col items-center justify-center text-xs text-ink-muted gap-2 pointer-events-none">
          <Monitor size={24} className="opacity-50" />
          <span>{t('computer.waitingFrame')}</span>
        </div>
      )}
    </div>
  );
}
