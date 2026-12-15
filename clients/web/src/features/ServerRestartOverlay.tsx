import { AlertTriangle, LoaderCircle, RefreshCw } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { resolveApiBase } from '../core/protocol';
import { useNexStore } from '../core/store';
import { formatMsg } from '../i18n/messages';

/** Give the old server process time to exit before the first health probe. */
export const SERVER_RESTART_INITIAL_DELAY_MS = 1200;
export const SERVER_RESTART_POLL_INTERVAL_MS = 500;
export const SERVER_RESTART_TIMEOUT_MS = 60_000;
const HEALTH_PROBE_TIMEOUT_MS = 3_000;

/**
 * Probe `/api/v1/health` without throwing. Any 502/network failure while the
 * server is restarting is treated as "not ready yet".
 */
export async function probeServerHealth(): Promise<boolean> {
  const controller = typeof AbortController !== 'undefined' ? new AbortController() : null;
  const timer = controller ? setTimeout(() => controller.abort(), HEALTH_PROBE_TIMEOUT_MS) : null;
  try {
    const res = await fetch(`${resolveApiBase()}/api/v1/health?t=${Date.now()}`, {
      method: 'GET',
      cache: 'no-store',
      credentials: 'same-origin',
      signal: controller?.signal,
    });
    if (!res.ok) return false;
    const data = (await res.json().catch(() => null)) as { ok?: boolean } | null;
    return Boolean(data?.ok);
  } catch {
    return false;
  } finally {
    if (timer) clearTimeout(timer);
  }
}

export interface ServerRestartOverlayProps {
  onReload?: () => void;
  probe?: () => Promise<boolean>;
  initialDelayMs?: number;
  pollIntervalMs?: number;
  timeoutMs?: number;
}

export function ServerRestartOverlay({
  onReload,
  probe = probeServerHealth,
  initialDelayMs = SERVER_RESTART_INITIAL_DELAY_MS,
  pollIntervalMs = SERVER_RESTART_POLL_INTERVAL_MS,
  timeoutMs = SERVER_RESTART_TIMEOUT_MS,
}: ServerRestartOverlayProps = {}) {
  const locale = useNexStore((s) => s.locale);
  const [timedOut, setTimedOut] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [elapsedSec, setElapsedSec] = useState(0);
  const probeRef = useRef(probe);
  const onReloadRef = useRef(onReload);
  probeRef.current = probe;
  onReloadRef.current = onReload;

  const triggerReload = () => {
    if (onReloadRef.current) {
      onReloadRef.current();
      return;
    }
    window.location.reload();
  };

  useEffect(() => {
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout> | null = null;
    let finished = false;
    const startedAt = Date.now();
    setTimedOut(false);
    setElapsedSec(0);

    const schedule = (fn: () => void, ms: number) => {
      timer = setTimeout(() => {
        if (!cancelled) fn();
      }, ms);
    };

    const poll = async () => {
      if (cancelled || finished) return;
      const elapsed = Date.now() - startedAt;
      setElapsedSec(Math.floor(elapsed / 1000));
      if (elapsed >= timeoutMs) {
        setTimedOut(true);
        return;
      }
      const healthy = await probeRef.current();
      if (cancelled || finished) return;
      if (healthy) {
        finished = true;
        triggerReload();
        return;
      }
      schedule(() => void poll(), pollIntervalMs);
    };

    schedule(() => void poll(), initialDelayMs);
    return () => {
      cancelled = true;
      if (timer) clearTimeout(timer);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [attempt, initialDelayMs, pollIntervalMs, timeoutMs]);

  const retry = () => {
    setTimedOut(false);
    setAttempt((n) => n + 1);
  };

  return (
    <div
      data-testid="server-restart-overlay"
      role="status"
      aria-live="polite"
      className="fixed inset-0 z-[100] flex items-center justify-center bg-background/80 px-4 backdrop-blur-sm"
    >
      <div className="flex w-full max-w-sm flex-col items-center rounded-2xl border border-border bg-popover px-6 py-6 text-center text-foreground shadow-2xl">
        <div
          className={`flex size-12 items-center justify-center rounded-2xl ${
            timedOut ? 'bg-warning-surface text-warning' : 'bg-brand-blue/12 text-brand-blue'
          }`}
        >
          {timedOut ? (
            <AlertTriangle className="size-5" />
          ) : (
            <LoaderCircle className="size-5 animate-spin" />
          )}
        </div>
        <div className="mt-4 text-ui-base font-semibold text-foreground">
          {formatMsg(locale, timedOut ? 'update.restartTimeoutTitle' : 'update.restartingTitle')}
        </div>
        <div className="mt-1.5 text-ui-xs leading-relaxed text-foreground-subtle">
          {formatMsg(locale, timedOut ? 'update.restartTimeoutDesc' : 'update.restartingDesc')}
        </div>
        {!timedOut && elapsedSec >= 2 && (
          <div
            data-testid="server-restart-elapsed"
            className="mt-2 font-mono text-ui-xs tabular-nums text-foreground-subtlest"
          >
            {formatMsg(locale, 'update.restartingElapsed', { seconds: elapsedSec })}
          </div>
        )}
        {timedOut && (
          <div className="mt-4 flex items-center gap-2">
            <button
              type="button"
              data-testid="server-restart-retry-btn"
              onClick={retry}
              className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover"
            >
              <RefreshCw className="size-3.5" />
              <span>{formatMsg(locale, 'update.restartRetry')}</span>
            </button>
            <button
              type="button"
              data-testid="server-restart-reload-btn"
              onClick={triggerReload}
              className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-foreground px-3 text-ui-xs font-medium text-background transition-opacity hover:opacity-90"
            >
              <RefreshCw className="size-3.5" />
              <span>{formatMsg(locale, 'update.restartReloadNow')}</span>
            </button>
          </div>
        )}
      </div>
    </div>
  );
}
