import {
  AlertTriangle,
  ArrowLeft,
  ArrowRight,
  Bot,
  Check,
  ChevronDown,
  Copy,
  Globe,
  Hand,
  LoaderCircle,
  Lock,
  Monitor,
  Plus,
  RotateCcw,
  RotateCw,
  Send,
  Smartphone,
  Terminal,
  X,
} from 'lucide-react';
import {
  type ClipboardEvent,
  type CompositionEvent,
  type KeyboardEvent,
  type MouseEvent,
  type TouchEvent,
  type WheelEvent,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import { useNexStore } from '../core/store';
import { wsClient } from '../core/wsClient';
import { formatMsg } from '../i18n/messages';
import { WebRTCDisplaySurface } from './WebRTCDisplaySurface';

const LOCAL_HOST_RE =
  /^(localhost|127(?:\.\d{1,3}){3}|0\.0\.0\.0|\[::1\]|::1|10(?:\.\d{1,3}){3}|192\.168(?:\.\d{1,3}){2}|172\.(?:1[6-9]|2\d|3[01])(?:\.\d{1,3}){2}|[^/]+\.(?:local|localhost))(?::\d+)?$/i;

const VIEWPORT_PRESETS = [
  { id: '1280x720', label: '1280 × 720', width: 1280, height: 720, mobile: false },
  { id: '1440x900', label: '1440 × 900', width: 1440, height: 900, mobile: false },
  { id: '1920x1080', label: '1920 × 1080', width: 1920, height: 1080, mobile: false },
  { id: '393x852', label: 'iPhone · 393 × 852', width: 393, height: 852, mobile: true },
  { id: '820x1180', label: 'iPad · 820 × 1180', width: 820, height: 1180, mobile: true },
] as const;

const QUICK_LOCAL_URLS = ['http://localhost:3000', 'http://localhost:5173', 'http://localhost:8080'] as const;

/**
 * Normalizes a user-entered address bar value into a full URL:
 * - Preserves explicit schemes (http://, https://, about:blank, etc.)
 * - Uses http:// for localhost, loopback, .local, and RFC1918 LAN addresses (e.g. localhost:3000)
 * - Uses https:// for public hostnames
 */
export function normalizeBrowserURL(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return '';
  if (/^about:/i.test(trimmed) || /^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(trimmed)) {
    return trimmed;
  }
  const authority = trimmed.split(/[/?#]/, 1)[0] || '';
  if (LOCAL_HOST_RE.test(authority)) {
    return `http://${trimmed}`;
  }
  return `https://${trimmed}`;
}

function compactTabLabel(title: string, url: string, fallbackIndex: number): string {
  const t = title.trim();
  if (t) return t;
  if (url && url !== 'about:blank') {
    try {
      const u = new URL(url);
      return u.host || url;
    } catch {
      return url;
    }
  }
  return `Tab ${fallbackIndex + 1}`;
}

export function BrowserTabPanel() {
  const locale = useNexStore((s) => s.locale);
  const activeSessionId = useNexStore((s) => s.activeSessionId);
  const sessions = useNexStore((s) => s.sessions);
  const selectedRunnerId = useNexStore((s) => s.selectedRunnerId);
  const wsConnected = useNexStore((s) => s.wsConnected);
  const hostInfo = useNexStore((s) => s.hostInfo);
  const remoteTransportStatus = useNexStore((s) => s.remoteTransportStatus);
  const preferences = useNexStore((s) => s.preferences);
  const computerProbes = useNexStore((s) => s.computerProbes);
  const browserStates = useNexStore((s) => s.browserStates);
  const browserErrors = useNexStore((s) => s.browserErrors);
  const clearBrowserError = useNexStore((s) => s.clearBrowserError);
  const sendBrowserControl = useNexStore((s) => s.sendBrowserControl);
  const sendBrowserInput = useNexStore((s) => s.sendBrowserInput);
  const resolveBrowserHandoff = useNexStore((s) => s.resolveBrowserHandoff);

  const primarySessionKey = activeSessionId || 'default';

  // Discover any child browser-subagent sessions belonging to the active session that have live tabs or handoffs.
  const childBrowserSessions = useMemo(() => {
    if (!activeSessionId) return [];
    return sessions
      .filter((s) => s.parent_session_id === activeSessionId)
      .filter((s) => {
        const st = browserStates[s.id];
        return Boolean(st && ((st.tabs && st.tabs.length > 0) || st.handoff?.state === 'awaiting_human'));
      });
  }, [activeSessionId, sessions, browserStates]);

  const [selectedSourceSessionId, setSelectedSourceSessionId] = useState<string>('');

  // Auto-select an active child browser subagent session if it requests handoff or if parent has no tabs yet.
  const effectiveSessionKey = useMemo(() => {
    const handoffChild = childBrowserSessions.find((c) => browserStates[c.id]?.handoff?.state === 'awaiting_human');
    if (handoffChild) return handoffChild.id;
    if (selectedSourceSessionId && (selectedSourceSessionId === primarySessionKey || childBrowserSessions.some((c) => c.id === selectedSourceSessionId))) {
      return selectedSourceSessionId;
    }
    const parentHasTabs = (browserStates[primarySessionKey]?.tabs || []).length > 0;
    if (!parentHasTabs && childBrowserSessions.length > 0) {
      return childBrowserSessions[0].id;
    }
    return primarySessionKey;
  }, [primarySessionKey, childBrowserSessions, browserStates, selectedSourceSessionId]);

  const isViewingSubagent = effectiveSessionKey !== primarySessionKey;
  const sessionState = browserStates[effectiveSessionKey];
  const browserError = browserErrors[effectiveSessionKey] || browserErrors[primarySessionKey] || '';
  const effectiveRunnerId =
    sessionState?.runner_id ||
    sessions.find((s) => s.id === effectiveSessionKey)?.runner_id ||
    selectedRunnerId;

  const tabs = sessionState?.tabs || [];
  const activeTab = useMemo(
    () => tabs.find((t) => t.tab_id === sessionState?.active_tab_id) || tabs[0] || null,
    [tabs, sessionState?.active_tab_id],
  );
  const activeTabId = activeTab?.tab_id || '';
  const handoff = sessionState?.handoff;
  const humanControl = Boolean(activeTab?.human_control || sessionState?.human_control || handoff?.state === 'awaiting_human');
  const pendingDialog = activeTab?.pending_dialog || null;

  const [urlDraft, setUrlDraft] = useState(activeTab?.url || '');
  const [copiedUrl, setCopiedUrl] = useState(false);
  const [hasFrame, setHasFrame] = useState(false);

  // Viewport, resolution popover, DPR, and zoom mode
  const [viewportPopoverOpen, setViewportPopoverOpen] = useState(false);
  const [autoFitViewport, setAutoFitViewport] = useState(false);
  const [zoomMode, setZoomMode] = useState<'fit' | 'actual'>('fit');
  const [customW, setCustomW] = useState('1280');
  const [customH, setCustomH] = useState('720');
  const [dpr, setDpr] = useState<1 | 2>(1);

  // Diagnostics drawer
  const [diagOpen, setDiagOpen] = useState(false);
  const [diagTab, setDiagTab] = useState<'console' | 'network'>('console');

  // IME / mobile / paste input bar
  const [imeInput, setImeInput] = useState('');
  const composingRef = useRef(false);
  const touchStartRef = useRef<{ x: number; y: number; moved: boolean } | null>(null);

  // Optional WebRTC dual-track streaming (Wave 4 / Spec 19) with seamless CDP fallback
  const runnerDisplayProbe = effectiveRunnerId ? computerProbes[effectiveRunnerId] : undefined;
  const webrtcDisplayReady = Boolean(
    preferences.display_browser_webrtc &&
      (runnerDisplayProbe?.available || runnerDisplayProbe?.companion_ready),
  );
  const [preferWebRTC, setPreferWebRTC] = useState(false);
  const [webrtcStats, setWebrtcStats] = useState<{ transport: 'webrtc' | 'mjpeg_fallback'; codec?: string; rttMs?: number } | null>(null);
  const useWebRTCSurface = Boolean(webrtcDisplayReady && preferWebRTC && activeTabId);

  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const viewportHostRef = useRef<HTMLDivElement | null>(null);
  const lastMoveSentRef = useRef(0);
  const mouseButtonsRef = useRef(0);

  // Sync live browser state from Runner on mount / session switch / WS reconnect so refresh never shows stale empty state.
  useEffect(() => {
    if (!wsConnected || !effectiveRunnerId || !effectiveSessionKey) return;
    void sendBrowserControl({ session_id: effectiveSessionKey, action: 'get_state' });
  }, [wsConnected, effectiveRunnerId, effectiveSessionKey, sendBrowserControl]);

  useEffect(() => {
    setUrlDraft(activeTab?.url || '');
    if (activeTab?.viewport?.width && activeTab?.viewport?.height) {
      setCustomW(String(activeTab.viewport.width));
      setCustomH(String(activeTab.viewport.height));
    }
    if (activeTab?.device_scale && activeTab.device_scale >= 1.5) {
      setDpr(2);
    } else if (activeTab?.device_scale) {
      setDpr(1);
    }
  }, [activeTab?.tab_id, activeTab?.url, activeTab?.viewport?.width, activeTab?.viewport?.height, activeTab?.device_scale]);

  // Auto-fit viewport to container width/height when Auto mode is enabled.
  useEffect(() => {
    if (!autoFitViewport || !activeTabId || !wsConnected) return;
    const host = viewportHostRef.current;
    if (!host || typeof ResizeObserver === 'undefined') return;
    let timer: ReturnType<typeof setTimeout> | null = null;
    const syncSize = () => {
      const rect = host.getBoundingClientRect();
      const targetW = Math.max(320, Math.min(3840, Math.round(rect.width - 16)));
      const targetH = Math.max(320, Math.min(2160, Math.round(rect.height - 16)));
      if (activeTab && Math.abs(targetW - activeTab.viewport.width) < 16 && Math.abs(targetH - activeTab.viewport.height) < 16) {
        return;
      }
      void sendBrowserControl({
        session_id: effectiveSessionKey,
        tab_id: activeTabId,
        action: 'set_viewport',
        width: targetW,
        height: targetH,
        device_scale: dpr,
      });
    };
    const ro = new ResizeObserver(() => {
      if (timer) clearTimeout(timer);
      timer = setTimeout(syncSize, 300);
    });
    ro.observe(host);
    syncSize();
    return () => {
      ro.disconnect();
      if (timer) clearTimeout(timer);
    };
  }, [autoFitViewport, activeTabId, wsConnected, effectiveSessionKey, dpr, sendBrowserControl, activeTab?.viewport?.width, activeTab?.viewport?.height]);

  // Fetch console/network diagnostics when drawer opens or tab changes.
  useEffect(() => {
    if (!diagOpen || !activeTabId || !wsConnected) return;
    void sendBrowserControl({ session_id: effectiveSessionKey, tab_id: activeTabId, action: 'get_diagnostics' });
  }, [diagOpen, activeTabId, wsConnected, effectiveSessionKey, sendBrowserControl]);

  const activeTransport = remoteTransportStatus?.transport || hostInfo?.active_transport || '';
  const isRelayed = hostInfo?.connection_mode === 'paired' && activeTransport === 'relay';

  // CDP 0x10 Screencast subscription (automatically paused when WebRTC display surface is active).
  useEffect(() => {
    setHasFrame(false);
    if (!activeTabId || !effectiveRunnerId || !wsConnected || useWebRTCSurface) return;

    const vw = activeTab?.viewport?.width || 1280;
    const vh = activeTab?.viewport?.height || 720;
    const scale = isRelayed ? 1 : dpr;
    void sendBrowserControl({
      session_id: effectiveSessionKey,
      tab_id: activeTabId,
      action: 'stream_start',
      max_width: isRelayed ? Math.min(vw, 960) : Math.min(vw * scale, 2560),
      max_height: isRelayed ? Math.min(vh, 540) : Math.min(vh * scale, 1440),
      quality: isRelayed ? 58 : 76,
    });

    const off = wsClient.onBrowserFrame(activeTabId, (jpegBytes) => {
      setHasFrame(true);
      const canvas = canvasRef.current;
      if (!canvas) return;
      const copy = new Uint8Array(jpegBytes.length);
      copy.set(jpegBytes);
      const blob = new Blob([copy], { type: 'image/jpeg' });

      if (typeof createImageBitmap === 'function') {
        void createImageBitmap(blob)
          .then((bmp) => {
            const c = canvasRef.current;
            if (!c) {
              bmp.close();
              return;
            }
            if (c.width !== bmp.width || c.height !== bmp.height) {
              c.width = bmp.width;
              c.height = bmp.height;
            }
            const ctx = c.getContext('2d');
            if (ctx) ctx.drawImage(bmp, 0, 0);
            bmp.close();
          })
          .catch(() => {
            // ignore corrupted/stale frame
          });
      } else {
        const imgUrl = URL.createObjectURL(blob);
        const img = new Image();
        img.onload = () => {
          const c = canvasRef.current;
          if (c) {
            if (c.width !== img.naturalWidth || c.height !== img.naturalHeight) {
              c.width = img.naturalWidth;
              c.height = img.naturalHeight;
            }
            const ctx = c.getContext('2d');
            ctx?.drawImage(img, 0, 0);
          }
          URL.revokeObjectURL(imgUrl);
        };
        img.src = imgUrl;
      }
    });

    return () => {
      off();
      void sendBrowserControl({
        session_id: effectiveSessionKey,
        tab_id: activeTabId,
        action: 'stream_stop',
      });
    };
  }, [activeTabId, effectiveRunnerId, wsConnected, effectiveSessionKey, activeTab?.viewport?.width, activeTab?.viewport?.height, isRelayed, dpr, useWebRTCSurface, sendBrowserControl]);

  const toViewportCoords = useCallback(
    (clientX: number, clientY: number) => {
      const canvas = canvasRef.current;
      if (!canvas) return { x: 0, y: 0 };
      const rect = canvas.getBoundingClientRect();
      const vw = activeTab?.viewport?.width || 1280;
      const vh = activeTab?.viewport?.height || 720;
      const scale = Math.min(rect.width / vw, rect.height / vh);
      const drawW = vw * scale;
      const drawH = vh * scale;
      const offX = rect.left + (rect.width - drawW) / 2;
      const offY = rect.top + (rect.height - drawH) / 2;
      const x = Math.max(0, Math.min(vw, Math.round((clientX - offX) / (scale || 1))));
      const y = Math.max(0, Math.min(vh, Math.round((clientY - offY) / (scale || 1))));
      return { x, y };
    },
    [activeTab?.viewport?.width, activeTab?.viewport?.height],
  );

  const mapMouseBtn = (btn: number) => (btn === 2 ? 'right' : btn === 1 ? 'middle' : 'left');
  const mapMouseBtnBit = (btn: number) => (btn === 2 ? 2 : btn === 1 ? 4 : 1);

  const handleMouseMove = (e: MouseEvent<HTMLCanvasElement>) => {
    if (!activeTabId) return;
    const now = performance.now();
    if (now - lastMoveSentRef.current < 33) return;
    lastMoveSentRef.current = now;
    const pt = toViewportCoords(e.clientX, e.clientY);
    const heldButtons = e.buttons || mouseButtonsRef.current;
    sendBrowserInput({
      session_id: effectiveSessionKey,
      tab_id: activeTabId,
      kind: 'mouse',
      type: 'mouseMoved',
      x: pt.x,
      y: pt.y,
      button: heldButtons & 1 ? 'left' : heldButtons & 2 ? 'right' : heldButtons & 4 ? 'middle' : 'none',
      buttons: heldButtons,
    });
  };

  const handleMouseDown = (e: MouseEvent<HTMLCanvasElement>) => {
    if (!activeTabId) return;
    e.currentTarget.focus();
    const bit = mapMouseBtnBit(e.button);
    mouseButtonsRef.current |= bit;
    const pt = toViewportCoords(e.clientX, e.clientY);
    sendBrowserInput({
      session_id: effectiveSessionKey,
      tab_id: activeTabId,
      kind: 'mouse',
      type: 'mousePressed',
      x: pt.x,
      y: pt.y,
      button: mapMouseBtn(e.button),
      buttons: mouseButtonsRef.current,
      click_count: Math.max(1, e.detail || 1),
    });
  };

  const handleMouseUp = (e: MouseEvent<HTMLCanvasElement>) => {
    if (!activeTabId) return;
    const bit = mapMouseBtnBit(e.button);
    mouseButtonsRef.current &= ~bit;
    const pt = toViewportCoords(e.clientX, e.clientY);
    sendBrowserInput({
      session_id: effectiveSessionKey,
      tab_id: activeTabId,
      kind: 'mouse',
      type: 'mouseReleased',
      x: pt.x,
      y: pt.y,
      button: mapMouseBtn(e.button),
      buttons: mouseButtonsRef.current,
      click_count: Math.max(1, e.detail || 1),
    });
  };

  const handleWheel = (e: WheelEvent<HTMLCanvasElement>) => {
    if (!activeTabId) return;
    const pt = toViewportCoords(e.clientX, e.clientY);
    sendBrowserInput({
      session_id: effectiveSessionKey,
      tab_id: activeTabId,
      kind: 'wheel',
      x: pt.x,
      y: pt.y,
      delta_x: e.deltaX,
      delta_y: e.deltaY,
    });
  };

  const handleTouchStart = (e: TouchEvent<HTMLCanvasElement>) => {
    if (!activeTabId || e.touches.length !== 1) return;
    const t = e.touches[0];
    touchStartRef.current = { x: t.clientX, y: t.clientY, moved: false };
  };

  const handleTouchMove = (e: TouchEvent<HTMLCanvasElement>) => {
    if (!activeTabId || e.touches.length !== 1 || !touchStartRef.current) return;
    const t = e.touches[0];
    const dx = touchStartRef.current.x - t.clientX;
    const dy = touchStartRef.current.y - t.clientY;
    if (Math.abs(dx) > 6 || Math.abs(dy) > 6) {
      touchStartRef.current.moved = true;
      touchStartRef.current.x = t.clientX;
      touchStartRef.current.y = t.clientY;
      const pt = toViewportCoords(t.clientX, t.clientY);
      sendBrowserInput({
        session_id: effectiveSessionKey,
        tab_id: activeTabId,
        kind: 'wheel',
        x: pt.x,
        y: pt.y,
        delta_x: dx * 1.5,
        delta_y: dy * 1.5,
      });
    }
  };

  const handleTouchEnd = (e: TouchEvent<HTMLCanvasElement>) => {
    if (!activeTabId || !touchStartRef.current) return;
    const start = touchStartRef.current;
    touchStartRef.current = null;
    if (start.moved) return;
    const t = e.changedTouches[0];
    const pt = toViewportCoords(t ? t.clientX : start.x, t ? t.clientY : start.y);
    sendBrowserInput({
      session_id: effectiveSessionKey,
      tab_id: activeTabId,
      kind: 'mouse',
      type: 'mousePressed',
      x: pt.x,
      y: pt.y,
      button: 'left',
      buttons: 1,
      click_count: 1,
    });
    sendBrowserInput({
      session_id: effectiveSessionKey,
      tab_id: activeTabId,
      kind: 'mouse',
      type: 'mouseReleased',
      x: pt.x,
      y: pt.y,
      button: 'left',
      buttons: 0,
      click_count: 1,
    });
  };

  const handleCanvasPaste = (e: ClipboardEvent<HTMLCanvasElement>) => {
    if (!activeTabId) return;
    const text = e.clipboardData?.getData('text/plain');
    if (!text) return;
    e.preventDefault();
    sendBrowserInput({
      session_id: effectiveSessionKey,
      tab_id: activeTabId,
      kind: 'text',
      text,
    });
  };

  const handleKey = (kind: 'keyDown' | 'keyUp') => (e: KeyboardEvent<HTMLCanvasElement>) => {
    if (!activeTabId) return;
    // Allow native paste event to trigger handleCanvasPaste on Cmd/Ctrl+V.
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'v') {
      return;
    }
    if (e.nativeEvent.isComposing || e.key === 'Process') {
      return;
    }
    e.preventDefault();
    const modifiers =
      (e.altKey ? 1 : 0) |
      (e.ctrlKey ? 2 : 0) |
      (e.metaKey ? 4 : 0) |
      (e.shiftKey ? 8 : 0);
    const printable = kind === 'keyDown' && e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey ? e.key : undefined;
    sendBrowserInput({
      session_id: effectiveSessionKey,
      tab_id: activeTabId,
      kind: 'key',
      type: kind,
      key: e.key,
      code: e.code,
      text: printable,
      modifiers,
    });
  };

  const sendComposedText = (text: string) => {
    if (!activeTabId || !text) return;
    sendBrowserInput({
      session_id: effectiveSessionKey,
      tab_id: activeTabId,
      kind: 'text',
      text,
    });
  };

  const handleImeCompositionEnd = (e: CompositionEvent<HTMLInputElement>) => {
    composingRef.current = false;
    if (e.data) {
      sendComposedText(e.data);
      setImeInput('');
    }
  };

  const handleImeSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    if (!imeInput) {
      if (activeTabId) {
        sendBrowserInput({
          session_id: effectiveSessionKey,
          tab_id: activeTabId,
          kind: 'key',
          type: 'keyDown',
          key: 'Enter',
          code: 'Enter',
        });
        sendBrowserInput({
          session_id: effectiveSessionKey,
          tab_id: activeTabId,
          kind: 'key',
          type: 'keyUp',
          key: 'Enter',
          code: 'Enter',
        });
      }
      return;
    }
    sendComposedText(imeInput);
    setImeInput('');
  };

  const submitURL = (e: React.FormEvent) => {
    e.preventDefault();
    const normalized = normalizeBrowserURL(urlDraft);
    if (!normalized) return;
    setUrlDraft(normalized);
    void sendBrowserControl({
      session_id: effectiveSessionKey,
      tab_id: activeTabId || undefined,
      action: 'navigate',
      url: normalized,
    });
  };

  const applyViewport = (width: number, height: number, scale: 1 | 2 = dpr) => {
    setAutoFitViewport(false);
    setViewportPopoverOpen(false);
    if (!activeTabId) return;
    const clampedW = Math.max(320, Math.min(3840, Math.round(width)));
    const clampedH = Math.max(320, Math.min(2160, Math.round(height)));
    setCustomW(String(clampedW));
    setCustomH(String(clampedH));
    void sendBrowserControl({
      session_id: effectiveSessionKey,
      tab_id: activeTabId,
      action: 'set_viewport',
      width: clampedW,
      height: clampedH,
      device_scale: scale,
    });
  };

  const copyCurrentUrl = () => {
    const val = activeTab?.url || urlDraft;
    if (!val || !navigator.clipboard) return;
    void navigator.clipboard.writeText(val).then(() => {
      setCopiedUrl(true);
      setTimeout(() => setCopiedUrl(false), 1500);
    });
  };

  const isMobileViewport = Boolean(activeTab && activeTab.viewport.width <= 500);
  const isHTTPS = Boolean((activeTab?.url || urlDraft).startsWith('https://'));
  const totalDiagErrors = (activeTab?.console_errors || 0) + (activeTab?.network_errors || 0);
  const diagnostics = sessionState?.diagnostics;

  return (
    <div data-testid="browser-tab-panel" className="flex h-full min-h-0 flex-col bg-background">
      {/* Subagent Source Strip (only shown when child browser subagents are active) */}
      {childBrowserSessions.length > 0 && (
        <div className="flex items-center gap-1.5 border-b border-border bg-surface/60 px-2.5 py-1 text-ui-xs">
          <Bot className="size-3.5 shrink-0 text-primary" />
          <div className="flex min-w-0 flex-1 items-center gap-1 overflow-x-auto">
            <button
              type="button"
              onClick={() => setSelectedSourceSessionId(primarySessionKey)}
              className={`shrink-0 rounded-md px-2 py-0.5 font-medium transition-colors ${
                !isViewingSubagent ? 'bg-card text-foreground shadow-xs' : 'text-foreground-subtle hover:bg-hover'
              }`}
            >
              Main
            </button>
            {childBrowserSessions.map((cs) => {
              const active = effectiveSessionKey === cs.id;
              const waiting = browserStates[cs.id]?.handoff?.state === 'awaiting_human';
              return (
                <button
                  key={cs.id}
                  type="button"
                  onClick={() => setSelectedSourceSessionId(cs.id)}
                  className={`inline-flex shrink-0 items-center gap-1 rounded-md px-2 py-0.5 font-medium transition-colors ${
                    active ? 'bg-card text-foreground shadow-xs' : 'text-foreground-subtle hover:bg-hover'
                  }`}
                >
                  <span>{cs.title || formatMsg(locale, 'browser.subagentSource')}</span>
                  {waiting && <span className="size-1.5 rounded-full bg-amber-500" />}
                </button>
              );
            })}
          </div>
        </div>
      )}

      {/* Browser Multi-Tab Strip (shown when at least 1 web tab exists) */}
      {tabs.length > 0 && (
        <div
          data-testid="browser-tab-strip"
          className="flex h-8 shrink-0 items-center gap-1 overflow-x-auto border-b border-border bg-surface/70 px-2"
        >
          {tabs.map((tab, idx) => {
            const isAct = tab.tab_id === activeTabId;
            const label = compactTabLabel(tab.title, tab.url, idx);
            return (
              <div
                key={tab.tab_id}
                data-testid={`browser-tab-${tab.tab_id}`}
                onClick={() => {
                  if (!isAct) {
                    void sendBrowserControl({
                      session_id: effectiveSessionKey,
                      tab_id: tab.tab_id,
                      action: 'switch_tab',
                    });
                  }
                }}
                role="tab"
                aria-selected={isAct}
                className={`group flex h-6 max-w-[180px] shrink-0 cursor-pointer items-center gap-1.5 rounded-md border px-2 text-ui-xs transition-colors ${
                  isAct
                    ? 'border-border bg-background font-medium text-foreground shadow-xs'
                    : 'border-transparent text-foreground-subtle hover:bg-hover hover:text-foreground'
                }`}
              >
                {tab.loading ? (
                  <LoaderCircle className="size-3 shrink-0 animate-spin text-primary" />
                ) : (
                  <Globe className="size-3 shrink-0 text-foreground-subtlest" />
                )}
                <span className="truncate" title={tab.url || label}>
                  {label}
                </span>
                <button
                  type="button"
                  data-testid={`browser-tab-close-${tab.tab_id}`}
                  title={formatMsg(locale, 'browser.closeTab')}
                  aria-label={formatMsg(locale, 'browser.closeTab')}
                  onClick={(e) => {
                    e.stopPropagation();
                    void sendBrowserControl({
                      session_id: effectiveSessionKey,
                      tab_id: tab.tab_id,
                      action: 'close_tab',
                    });
                  }}
                  className="ml-0.5 flex size-4 shrink-0 items-center justify-center rounded opacity-60 hover:bg-hover hover:opacity-100"
                >
                  <X className="size-2.5" />
                </button>
              </div>
            );
          })}
          <button
            type="button"
            data-testid="browser-newtab-btn"
            onClick={() => void sendBrowserControl({ session_id: effectiveSessionKey, action: 'new_tab', url: 'about:blank' })}
            title={formatMsg(locale, 'browser.newWebTab')}
            aria-label={formatMsg(locale, 'browser.newWebTab')}
            className="flex size-6 shrink-0 items-center justify-center rounded-md text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
          >
            <Plus className="size-3.5" />
          </button>
        </div>
      )}

      {/* Navigation & Control Toolbar */}
      <div className="flex flex-wrap items-center gap-1.5 border-b border-border bg-surface px-2.5 py-1.5">
        <div className="flex items-center gap-0.5">
          <button
            type="button"
            data-testid="browser-back-btn"
            disabled={!activeTabId || activeTab?.can_go_back === false}
            onClick={() => void sendBrowserControl({ session_id: effectiveSessionKey, tab_id: activeTabId, action: 'back' })}
            title={formatMsg(locale, 'browser.back')}
            className="flex size-7 items-center justify-center rounded-md text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground disabled:opacity-40"
          >
            <ArrowLeft className="size-3.5" />
          </button>
          <button
            type="button"
            data-testid="browser-forward-btn"
            disabled={!activeTabId || activeTab?.can_go_forward === false}
            onClick={() => void sendBrowserControl({ session_id: effectiveSessionKey, tab_id: activeTabId, action: 'forward' })}
            title={formatMsg(locale, 'browser.forward')}
            className="flex size-7 items-center justify-center rounded-md text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground disabled:opacity-40"
          >
            <ArrowRight className="size-3.5" />
          </button>
          <button
            type="button"
            data-testid="browser-reload-btn"
            disabled={!activeTabId}
            onClick={() =>
              void sendBrowserControl({
                session_id: effectiveSessionKey,
                tab_id: activeTabId,
                action: activeTab?.loading ? 'stop' : 'reload',
              })
            }
            title={formatMsg(locale, activeTab?.loading ? 'browser.stopLoading' : 'browser.reload')}
            className="flex size-7 items-center justify-center rounded-md text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground disabled:opacity-40"
          >
            {activeTab?.loading ? <X className="size-3.5" /> : <RotateCw className="size-3.5" />}
          </button>
        </div>

        <form onSubmit={submitURL} className="flex min-w-0 flex-1 items-center">
          <div className="flex h-7 w-full items-center gap-1.5 rounded-lg border border-border bg-input px-2 focus-within:border-primary/50">
            {isHTTPS ? (
              <Lock className="size-3 shrink-0 text-emerald-600 dark:text-emerald-400" />
            ) : (
              <Globe className="size-3 shrink-0 text-foreground-subtlest" />
            )}
            <input
              data-testid="browser-url-input"
              value={urlDraft}
              onChange={(e) => setUrlDraft(e.target.value)}
              placeholder={formatMsg(locale, 'browser.urlPlaceholder')}
              className="min-w-0 flex-1 bg-transparent font-mono text-ui-xs text-foreground placeholder-foreground-subtlest focus:outline-none"
            />
            {(activeTab?.url || urlDraft) && (
              <button
                type="button"
                onClick={copyCurrentUrl}
                title={formatMsg(locale, copiedUrl ? 'browser.copiedUrl' : 'browser.copyUrl')}
                className="flex size-5 shrink-0 items-center justify-center rounded text-foreground-subtlest hover:bg-hover hover:text-foreground"
              >
                {copiedUrl ? <Check className="size-3 text-emerald-600" /> : <Copy className="size-3" />}
              </button>
            )}
          </div>
        </form>

        {/* Resolution / Viewport Popover */}
        <div className="relative">
          <button
            type="button"
            data-testid="browser-viewport-toggle"
            disabled={!activeTabId}
            onClick={() => setViewportPopoverOpen((v) => !v)}
            title={formatMsg(locale, isMobileViewport ? 'browser.mobileViewport' : 'browser.desktopViewport')}
            className="inline-flex h-7 items-center gap-1 rounded-md border border-border bg-card px-2 font-mono text-ui-xs text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground disabled:opacity-40"
          >
            {isMobileViewport ? <Smartphone className="size-3" /> : <Monitor className="size-3" />}
            <span>
              {autoFitViewport
                ? 'Auto'
                : activeTab
                  ? `${activeTab.viewport.width}×${activeTab.viewport.height}`
                  : '1280×720'}
            </span>
            <ChevronDown className="size-3 opacity-60" />
          </button>

          {viewportPopoverOpen && activeTab && (
            <>
              <div className="fixed inset-0 z-40" onClick={() => setViewportPopoverOpen(false)} />
              <div
                data-testid="browser-viewport-popover"
                className="nex-popover-down absolute right-0 top-8 z-50 w-64 space-y-2 rounded-xl border border-border bg-menu p-2.5 text-ui-xs shadow-lg"
              >
                <button
                  type="button"
                  onClick={() => {
                    setAutoFitViewport((v) => !v);
                    setViewportPopoverOpen(false);
                  }}
                  className={`flex w-full items-center justify-between rounded-md px-2 py-1.5 text-left transition-colors ${
                    autoFitViewport ? 'bg-primary/12 font-medium text-primary' : 'text-foreground hover:bg-menu-hover'
                  }`}
                >
                  <span>{formatMsg(locale, 'browser.viewportAuto')}</span>
                  {autoFitViewport && <Check className="size-3.5" />}
                </button>

                <div className="border-t border-border pt-1.5">
                  {VIEWPORT_PRESETS.map((p) => {
                    const active = !autoFitViewport && activeTab.viewport.width === p.width && activeTab.viewport.height === p.height;
                    return (
                      <button
                        key={p.id}
                        type="button"
                        onClick={() => applyViewport(p.width, p.height)}
                        className={`flex w-full items-center justify-between rounded-md px-2 py-1 text-left transition-colors ${
                          active ? 'bg-primary/12 font-medium text-primary' : 'text-foreground hover:bg-menu-hover'
                        }`}
                      >
                        <span className="flex items-center gap-1.5">
                          {p.mobile ? <Smartphone className="size-3 opacity-70" /> : <Monitor className="size-3 opacity-70" />}
                          <span>{p.label}</span>
                        </span>
                        {active && <Check className="size-3" />}
                      </button>
                    );
                  })}
                </div>

                {/* Custom W x H + Rotate */}
                <div className="space-y-1.5 border-t border-border pt-2">
                  <div className="flex items-center justify-between text-foreground-subtlest">
                    <span>{formatMsg(locale, 'browser.viewportCustom')}</span>
                    <button
                      type="button"
                      title={formatMsg(locale, 'browser.viewportRotate')}
                      onClick={() => applyViewport(activeTab.viewport.height, activeTab.viewport.width)}
                      className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-foreground-subtle hover:bg-menu-hover hover:text-foreground"
                    >
                      <RotateCcw className="size-3" />
                    </button>
                  </div>
                  <div className="flex items-center gap-1">
                    <input
                      type="number"
                      min={320}
                      max={3840}
                      value={customW}
                      onChange={(e) => setCustomW(e.target.value)}
                      className="h-7 w-20 rounded-md border border-border bg-input px-2 font-mono text-ui-xs text-foreground"
                    />
                    <span className="text-foreground-subtlest">×</span>
                    <input
                      type="number"
                      min={320}
                      max={2160}
                      value={customH}
                      onChange={(e) => setCustomH(e.target.value)}
                      className="h-7 w-20 rounded-md border border-border bg-input px-2 font-mono text-ui-xs text-foreground"
                    />
                    <button
                      type="button"
                      onClick={() => applyViewport(Number(customW) || 1280, Number(customH) || 720)}
                      className="h-7 flex-1 rounded-md bg-primary px-2 font-medium text-primary-foreground hover:opacity-90"
                    >
                      {formatMsg(locale, 'browser.viewportApply')}
                    </button>
                  </div>
                </div>

                {/* DPR & Zoom Mode */}
                <div className="flex items-center justify-between gap-2 border-t border-border pt-2">
                  <div className="flex items-center gap-1">
                    <span className="text-foreground-subtlest">{formatMsg(locale, 'browser.viewportScale')}</span>
                    {([1, 2] as const).map((scaleVal) => (
                      <button
                        key={scaleVal}
                        type="button"
                        onClick={() => {
                          setDpr(scaleVal);
                          applyViewport(activeTab.viewport.width, activeTab.viewport.height, scaleVal);
                        }}
                        className={`rounded px-1.5 py-0.5 font-mono ${
                          dpr === scaleVal ? 'bg-primary text-primary-foreground' : 'bg-surface text-foreground-subtle hover:bg-hover'
                        }`}
                      >
                        {scaleVal}x
                      </button>
                    ))}
                  </div>
                  <div className="flex items-center gap-1">
                    <button
                      type="button"
                      onClick={() => setZoomMode('fit')}
                      className={`rounded px-1.5 py-0.5 ${
                        zoomMode === 'fit' ? 'bg-primary text-primary-foreground' : 'bg-surface text-foreground-subtle hover:bg-hover'
                      }`}
                    >
                      {formatMsg(locale, 'browser.zoomFit')}
                    </button>
                    <button
                      type="button"
                      onClick={() => setZoomMode('actual')}
                      className={`rounded px-1.5 py-0.5 ${
                        zoomMode === 'actual' ? 'bg-primary text-primary-foreground' : 'bg-surface text-foreground-subtle hover:bg-hover'
                      }`}
                    >
                      {formatMsg(locale, 'browser.zoomActual')}
                    </button>
                  </div>
                </div>
              </div>
            </>
          )}
        </div>

        {/* Diagnostics Drawer Toggle */}
        {activeTabId && (
          <button
            type="button"
            data-testid="browser-diagnostics-btn"
            onClick={() => setDiagOpen((v) => !v)}
            title={formatMsg(locale, 'browser.diagnostics')}
            className={`inline-flex h-7 items-center gap-1 rounded-md border px-2 text-ui-xs font-medium transition-colors ${
              totalDiagErrors > 0
                ? 'border-destructive/40 bg-destructive/10 text-destructive hover:bg-destructive/15'
                : diagOpen
                  ? 'border-primary/40 bg-primary/10 text-primary'
                  : 'border-border bg-card text-foreground-subtle hover:bg-hover hover:text-foreground'
            }`}
          >
            <Terminal className="size-3" />
            {totalDiagErrors > 0 && <span className="font-mono tabular-nums">{totalDiagErrors}</span>}
          </button>
        )}

        {/* Takeover / Handback Toggle */}
        {activeTabId && (
          <button
            type="button"
            data-testid="browser-takeover-btn"
            onClick={() =>
              void sendBrowserControl({
                session_id: effectiveSessionKey,
                tab_id: activeTabId,
                action: humanControl ? 'handback' : 'takeover',
              })
            }
            className={`inline-flex h-7 items-center gap-1 rounded-md border px-2 text-ui-xs font-medium transition-colors ${
              humanControl
                ? 'border-amber-500/40 bg-amber-500/12 text-amber-700 dark:text-amber-300'
                : 'border-border bg-card text-foreground-subtle hover:bg-hover hover:text-foreground'
            }`}
          >
            <Hand className="size-3" />
            <span>{formatMsg(locale, humanControl ? 'browser.handback' : 'browser.takeover')}</span>
          </button>
        )}
      </div>

      {/* Browser Control Error Banner */}
      {browserError && (
        <div
          data-testid="browser-error-banner"
          className="flex items-center justify-between gap-2 border-b border-destructive/30 bg-destructive/10 px-3 py-1.5 text-ui-xs text-destructive"
        >
          <div className="flex min-w-0 flex-1 items-center gap-1.5">
            <AlertTriangle className="size-3.5 shrink-0" />
            <span className="truncate">{browserError}</span>
          </div>
          <button
            type="button"
            onClick={() => clearBrowserError(effectiveSessionKey)}
            title={formatMsg(locale, 'common.close')}
            aria-label={formatMsg(locale, 'common.close')}
            className="flex size-5 shrink-0 items-center justify-center rounded text-destructive/80 hover:bg-destructive/15 hover:text-destructive"
          >
            <X className="size-3" />
          </button>
        </div>
      )}

      {/* Pending JS Dialog Notice */}
      {pendingDialog && (
        <div
          data-testid="browser-dialog-banner"
          className="flex items-center justify-between gap-2 border-b border-amber-500/30 bg-amber-500/10 px-3 py-1.5 text-ui-xs"
        >
          <div className="min-w-0 flex-1 truncate text-amber-800 dark:text-amber-300">
            <span className="font-semibold">
              {formatMsg(locale, 'browser.dialogTitle', { type: pendingDialog.type })}:
            </span>{' '}
            <span>{pendingDialog.message}</span>
          </div>
        </div>
      )}

      {/* Human Handoff Banner */}
      {handoff?.state === 'awaiting_human' && (
        <div
          data-testid="browser-handoff-banner"
          className="flex flex-wrap items-center justify-between gap-2 border-b border-amber-500/30 bg-amber-500/10 px-3 py-2 text-ui-xs"
        >
          <div className="min-w-0 flex-1">
            <div className="font-semibold text-amber-800 dark:text-amber-300">
              {formatMsg(locale, 'browser.handoffTitle')}
            </div>
            <div className="truncate text-foreground-subtle">
              {handoff.reason}
              {handoff.message ? ` — ${handoff.message}` : ''}
            </div>
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            <button
              type="button"
              data-testid="browser-handoff-resume"
              onClick={() => resolveBrowserHandoff(effectiveSessionKey, handoff.tab_id || activeTabId, true)}
              className="h-7 rounded-md bg-primary px-2.5 text-ui-xs font-medium text-primary-foreground transition-opacity hover:opacity-90"
            >
              {formatMsg(locale, 'browser.handoffResume')}
            </button>
            <button
              type="button"
              data-testid="browser-handoff-cancel"
              onClick={() => resolveBrowserHandoff(effectiveSessionKey, handoff.tab_id || activeTabId, false)}
              className="h-7 rounded-md border border-border bg-card px-2.5 text-ui-xs text-foreground-subtle hover:bg-hover hover:text-foreground"
            >
              {formatMsg(locale, 'browser.handoffCancel')}
            </button>
          </div>
        </div>
      )}

      {/* Screencast Canvas / WebRTC Viewport */}
      <div
        ref={viewportHostRef}
        className={`relative flex min-h-0 flex-1 bg-black/5 p-2 dark:bg-black/30 ${
          zoomMode === 'actual' ? 'items-start justify-start overflow-auto' : 'items-center justify-center overflow-hidden'
        }`}
      >
        {!activeTabId ? (
          <div className="mx-auto my-auto max-w-sm space-y-3 text-center">
            <Globe className="mx-auto size-8 text-foreground-subtlest" />
            <div className="text-ui-base font-medium text-foreground">{formatMsg(locale, 'browser.emptyTitle')}</div>
            <p className="text-ui-xs leading-relaxed text-foreground-subtle">
              {formatMsg(locale, 'browser.emptyHint')}
            </p>
            <div className="space-y-1.5 pt-1">
              <div className="text-ui-xs font-medium text-foreground-subtlest">{formatMsg(locale, 'browser.quickOpen')}</div>
              <div className="flex flex-wrap justify-center gap-1.5">
                {QUICK_LOCAL_URLS.map((u) => (
                  <button
                    key={u}
                    type="button"
                    onClick={() => {
                      setUrlDraft(u);
                      void sendBrowserControl({ session_id: effectiveSessionKey, action: 'navigate', url: u });
                    }}
                    className="rounded-md border border-border bg-card px-2.5 py-1 font-mono text-ui-xs text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
                  >
                    {u.replace('http://', '')}
                  </button>
                ))}
              </div>
            </div>
          </div>
        ) : useWebRTCSurface ? (
          <div className="h-full w-full overflow-hidden rounded-lg border border-border bg-black">
            <WebRTCDisplaySurface
              sessionId={effectiveSessionKey}
              streamId={`disp_browser_${effectiveSessionKey}`}
              runnerId={effectiveRunnerId}
              targetKind="browser"
              initialWidth={activeTab.viewport.width}
              initialHeight={activeTab.viewport.height}
              interactive={humanControl}
              onStatsChange={(stats) => setWebrtcStats(stats)}
            />
          </div>
        ) : (
          <>
            <canvas
              ref={canvasRef}
              data-testid="browser-canvas"
              tabIndex={0}
              onMouseMove={handleMouseMove}
              onMouseDown={handleMouseDown}
              onMouseUp={handleMouseUp}
              onWheel={handleWheel}
              onTouchStart={handleTouchStart}
              onTouchMove={handleTouchMove}
              onTouchEnd={handleTouchEnd}
              onPaste={handleCanvasPaste}
              onKeyDown={handleKey('keyDown')}
              onKeyUp={handleKey('keyUp')}
              onContextMenu={(e) => e.preventDefault()}
              className={`cursor-pointer rounded-lg border bg-white shadow-sm outline-none ${
                humanControl ? 'border-amber-500/60 ring-2 ring-amber-500/20' : 'border-border'
              } ${zoomMode === 'actual' ? 'shrink-0' : 'max-h-full max-w-full'}`}
              style={
                zoomMode === 'actual'
                  ? {
                      width: `${activeTab.viewport.width}px`,
                      height: `${activeTab.viewport.height}px`,
                    }
                  : {
                      aspectRatio: `${activeTab?.viewport?.width || 1280} / ${activeTab?.viewport?.height || 720}`,
                    }
              }
            />
            {!hasFrame && (
              <div className="pointer-events-none absolute inset-0 flex items-center justify-center text-ui-xs text-foreground-subtlest">
                {formatMsg(locale, 'browser.connectingStream')}
              </div>
            )}
          </>
        )}
      </div>

      {/* IME / Mobile / Paste Quick-Text Input Bar (shown while in Human Control or Handoff) */}
      {activeTabId && humanControl && !useWebRTCSurface && (
        <form
          onSubmit={handleImeSubmit}
          className="flex items-center gap-1.5 border-t border-border bg-surface/80 px-2.5 py-1.5"
        >
          <input
            data-testid="browser-text-input"
            value={imeInput}
            onChange={(e) => setImeInput(e.target.value)}
            onCompositionStart={() => {
              composingRef.current = true;
            }}
            onCompositionEnd={handleImeCompositionEnd}
            placeholder={formatMsg(locale, 'browser.inputPlaceholder')}
            className="h-7 min-w-0 flex-1 rounded-md border border-border bg-input px-2 text-ui-xs text-foreground placeholder-foreground-subtlest focus:border-primary/50 focus:outline-none"
          />
          <button
            type="submit"
            className="inline-flex h-7 items-center gap-1 rounded-md bg-primary px-2.5 text-ui-xs font-medium text-primary-foreground hover:opacity-90"
          >
            <Send className="size-3" />
            <span>{formatMsg(locale, 'browser.sendText')}</span>
          </button>
        </form>
      )}

      {/* Collapsible Console & Network Diagnostics Drawer */}
      {diagOpen && activeTabId && (
        <div
          data-testid="browser-diagnostics-drawer"
          className="flex h-44 shrink-0 flex-col border-t border-border bg-surface text-ui-xs"
        >
          <div className="flex items-center justify-between border-b border-border px-2.5 py-1">
            <div className="flex items-center gap-1">
              <button
                type="button"
                onClick={() => setDiagTab('console')}
                className={`rounded px-2 py-0.5 font-medium ${
                  diagTab === 'console' ? 'bg-card text-foreground shadow-xs' : 'text-foreground-subtle hover:bg-hover'
                }`}
              >
                {formatMsg(locale, 'browser.consoleTab')} ({diagnostics?.console?.length || 0})
              </button>
              <button
                type="button"
                onClick={() => setDiagTab('network')}
                className={`rounded px-2 py-0.5 font-medium ${
                  diagTab === 'network' ? 'bg-card text-foreground shadow-xs' : 'text-foreground-subtle hover:bg-hover'
                }`}
              >
                {formatMsg(locale, 'browser.networkTab')} ({diagnostics?.network?.length || 0})
              </button>
            </div>
            <div className="flex items-center gap-1">
              <button
                type="button"
                onClick={() =>
                  void sendBrowserControl({
                    session_id: effectiveSessionKey,
                    tab_id: activeTabId,
                    action: 'get_diagnostics',
                  })
                }
                title={formatMsg(locale, 'browser.reload')}
                className="flex size-5 items-center justify-center rounded text-foreground-subtle hover:bg-hover hover:text-foreground"
              >
                <RotateCw className="size-3" />
              </button>
              <button
                type="button"
                onClick={() => setDiagOpen(false)}
                title={formatMsg(locale, 'common.close')}
                className="flex size-5 items-center justify-center rounded text-foreground-subtle hover:bg-hover hover:text-foreground"
              >
                <X className="size-3" />
              </button>
            </div>
          </div>
          <div className="min-h-0 flex-1 overflow-auto p-2 font-mono text-[11px]">
            {diagTab === 'console' ? (
              diagnostics?.console && diagnostics.console.length > 0 ? (
                <div className="space-y-1">
                  {diagnostics.console.map((entry, idx) => (
                    <div
                      key={`${entry.ts}-${idx}`}
                      className={`rounded px-1.5 py-0.5 break-all ${
                        entry.level === 'error'
                          ? 'bg-destructive/10 text-destructive'
                          : entry.level === 'warning' || entry.level === 'warn'
                            ? 'bg-amber-500/10 text-amber-700 dark:text-amber-300'
                            : 'text-foreground-subtle'
                      }`}
                    >
                      <span className="mr-1.5 uppercase opacity-70">[{entry.level}]</span>
                      <span>{entry.text}</span>
                    </div>
                  ))}
                </div>
              ) : (
                <div className="py-4 text-center text-foreground-subtlest">
                  {formatMsg(locale, 'browser.diagnosticsEmpty')}
                </div>
              )
            ) : diagnostics?.network && diagnostics.network.length > 0 ? (
              <div className="space-y-1">
                {diagnostics.network.map((entry, idx) => {
                  const failed = (entry.status && entry.status >= 400) || Boolean(entry.error_text);
                  return (
                    <div
                      key={`${entry.ts}-${idx}`}
                      className={`flex items-center gap-2 rounded px-1.5 py-0.5 ${
                        failed ? 'bg-destructive/10 text-destructive' : 'text-foreground-subtle'
                      }`}
                    >
                      <span className="w-10 shrink-0 font-semibold">{entry.method || 'GET'}</span>
                      <span className="w-10 shrink-0 tabular-nums">{entry.status || 'ERR'}</span>
                      <span className="min-w-0 flex-1 truncate">{entry.url || entry.error_text}</span>
                      {entry.error_text && <span className="shrink-0 opacity-80">{entry.error_text}</span>}
                    </div>
                  );
                })}
              </div>
            ) : (
              <div className="py-4 text-center text-foreground-subtlest">
                {formatMsg(locale, 'browser.diagnosticsEmpty')}
              </div>
            )}
          </div>
        </div>
      )}

      {/* Bottom Status Strip */}
      {activeTab && (
        <div className="flex items-center justify-between gap-2 border-t border-border bg-surface px-3 py-1 text-ui-xs text-foreground-subtlest">
          <span className="truncate font-mono">
            {activeTab.viewport.width}x{activeTab.viewport.height}
            {dpr > 1 ? ` @${dpr}x` : ''} ·{' '}
            {formatMsg(locale, humanControl ? 'browser.humanActive' : 'browser.agentActive')}
          </span>
          <div className="flex shrink-0 items-center gap-2">
            {webrtcDisplayReady && (
              <button
                type="button"
                data-testid="browser-transport-toggle"
                onClick={() => setPreferWebRTC((v) => !v)}
                title={formatMsg(locale, useWebRTCSurface ? 'browser.switchToCdp' : 'browser.switchToWebrtc')}
                className="rounded border border-border bg-card px-1.5 py-0.5 font-mono text-[10px] text-foreground-subtle hover:bg-hover hover:text-foreground"
              >
                {useWebRTCSurface
                  ? `${formatMsg(locale, 'browser.transportWebrtc')}${webrtcStats?.codec ? ` · ${webrtcStats.codec}` : ''}`
                  : formatMsg(locale, 'browser.transportCdp')}
              </button>
            )}
            <span>{formatMsg(locale, 'browser.tabsCount', { count: tabs.length })}</span>
          </div>
        </div>
      )}
    </div>
  );
}
