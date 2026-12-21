import React from 'react';
import { AlertTriangle, Crown, LoaderCircle, RefreshCw, User } from 'lucide-react';
import type { ACPUsageBucket, ACPUsageResult } from '../core/acp';
import { formatMsg, type LocaleCode, type MessageKey } from '../i18n/messages';

const WINDOW_LABEL_KEYS: Record<string, MessageKey> = {
  weekly: 'composer.acp.usageWindow.weekly',
  '5h': 'composer.acp.usageWindow.5h',
  daily: 'composer.acp.usageWindow.daily',
  monthly: 'composer.acp.usageWindow.monthly',
  'on-demand': 'composer.acp.usageWindow.onDemand',
};

export function formatACPBucketLabel(bucket: ACPUsageBucket, locale: LocaleCode): string {
  const win = (bucket.window || '').trim().toLowerCase();
  if (win && WINDOW_LABEL_KEYS[win]) {
    return formatMsg(locale, WINDOW_LABEL_KEYS[win]);
  }
  return bucket.name || bucket.window || bucket.id || 'Quota';
}

export function formatACPResetCountdown(
  bucket: Pick<ACPUsageBucket, 'reset_at' | 'reset_after_seconds'>,
  locale: LocaleCode,
  nowMs: number = Date.now(),
): string {
  let diffSec = 0;
  if (bucket.reset_at) {
    const parsed = Date.parse(bucket.reset_at);
    if (!Number.isNaN(parsed)) {
      diffSec = Math.floor((parsed - nowMs) / 1000);
    }
  }
  if (diffSec <= 0 && !bucket.reset_at && typeof bucket.reset_after_seconds === 'number' && bucket.reset_after_seconds > 0) {
    diffSec = Math.floor(bucket.reset_after_seconds);
  }
  if (diffSec <= 0) return '';

  const days = Math.floor(diffSec / 86400);
  const hours = Math.floor((diffSec % 86400) / 3600);
  const minutes = Math.floor((diffSec % 3600) / 60);

  if (days > 0 && hours > 0) {
    return formatMsg(locale, 'composer.acp.usageResetInDH', { days, hours });
  }
  if (days > 0) {
    return formatMsg(locale, 'composer.acp.usageResetInD', { days });
  }
  if (hours > 0 && minutes > 0) {
    return formatMsg(locale, 'composer.acp.usageResetInHM', { hours, minutes });
  }
  if (hours > 0) {
    return formatMsg(locale, 'composer.acp.usageResetInH', { hours });
  }
  if (minutes > 0) {
    return formatMsg(locale, 'composer.acp.usageResetInM', { minutes });
  }
  return formatMsg(locale, 'composer.acp.usageResetSoon');
}

function formatAbsoluteTime(raw: string | undefined, locale: LocaleCode): string | undefined {
  if (!raw) return undefined;
  const d = new Date(raw);
  if (Number.isNaN(d.getTime())) return raw;
  try {
    return d.toLocaleString(locale, {
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
    });
  } catch {
    return d.toLocaleString();
  }
}

function UsageProgressRing({ percent }: { percent: number }) {
  const pct = Math.max(0, Math.min(100, percent));
  const size = 18;
  const radius = 6.8;
  const center = size / 2;
  const circ = 2 * Math.PI * radius;
  const dashOffset = circ * (1 - pct / 100);
  const colorClass =
    pct <= 10 ? 'text-destructive' : pct <= 25 ? 'text-warning' : 'text-success';

  return (
    <svg
      width={size}
      height={size}
      viewBox={`0 0 ${size} ${size}`}
      aria-hidden="true"
      className={`shrink-0 -rotate-90 ${colorClass}`}
    >
      <circle
        cx={center}
        cy={center}
        r={radius}
        stroke="var(--color-border-hover)"
        strokeWidth="2.1"
        fill="none"
      />
      {pct > 0 && (
        <circle
          cx={center}
          cy={center}
          r={radius}
          stroke="currentColor"
          strokeWidth="2.1"
          strokeLinecap="round"
          strokeDasharray={circ}
          strokeDashoffset={dashOffset}
          fill="none"
          className="transition-[stroke-dashoffset] duration-300"
        />
      )}
    </svg>
  );
}

export interface ACPUsagePanelProps {
  locale: LocaleCode;
  usage?: ACPUsageResult | null;
  account?: string;
  plan?: string;
  loading: boolean;
  error?: string;
  offline?: boolean;
  onRefresh: () => void;
  nowMs?: number;
}

export const ACPUsagePanel: React.FC<ACPUsagePanelProps> = ({
  locale,
  usage,
  account,
  plan,
  loading,
  error,
  offline = false,
  onRefresh,
  nowMs,
}) => {
  const effectiveNow = nowMs ?? Date.now();
  const effectiveAccount = (account || usage?.account || '').trim();
  const effectivePlan = (plan || usage?.plan || '').trim();
  const groups = usage?.groups ?? [];
  const hasGroups = groups.length > 0;
  const rawText = (usage?.raw_text || '').trim();
  const hasRawText = !hasGroups && rawText.length > 0;
  const hasData = hasGroups || hasRawText;
  const effectiveError = (error || (!hasData ? usage?.error : '') || '').trim();

  return (
    <div data-testid="composer-acp-usage-content" className="flex flex-col">
      <div className="flex items-center justify-between gap-2 border-b border-border px-3.5 py-2">
        <span className="text-ui-xs font-medium text-foreground-subtlest">
          {formatMsg(locale, 'settings.acp.usageTitle')}
        </span>
        <button
          type="button"
          data-testid="composer-acp-usage-refresh-btn"
          disabled={loading || offline}
          onClick={onRefresh}
          title={formatMsg(locale, loading ? 'settings.acp.usageRefreshing' : 'settings.acp.usageRefresh')}
          aria-label={formatMsg(locale, loading ? 'settings.acp.usageRefreshing' : 'settings.acp.usageRefresh')}
          className="flex size-6 items-center justify-center rounded-md text-foreground-subtlest transition-colors hover:bg-menu-hover hover:text-foreground disabled:cursor-not-allowed disabled:opacity-50"
        >
          <RefreshCw className={`size-3.5 ${loading ? 'animate-spin' : ''}`} />
        </button>
      </div>

      {(effectiveAccount || effectivePlan) && (
        <div
          data-testid="composer-acp-usage-identity"
          className="flex flex-wrap items-center justify-between gap-1.5 border-b border-border/70 bg-surface/40 px-3.5 py-1.5 text-ui-xs"
        >
          {effectiveAccount && (
            <span
              className="inline-flex min-w-0 items-center gap-1 text-foreground-subtle"
              title={effectiveAccount}
            >
              <User className="size-3 shrink-0 text-foreground-subtlest" />
              <span className="truncate">{effectiveAccount}</span>
            </span>
          )}
          {effectivePlan && (
            <span
              className="inline-flex shrink-0 items-center gap-1 rounded-md border border-primary/25 bg-primary/10 px-1.5 py-0.5 text-[11px] font-medium text-foreground"
              title={effectivePlan}
            >
              <Crown className="size-2.5 shrink-0 text-primary" />
              <span>{effectivePlan}</span>
            </span>
          )}
        </div>
      )}

      <div className="max-h-80 overflow-y-auto px-3.5 py-3">
        {!hasData && loading ? (
          <div
            data-testid="composer-acp-usage-loading"
            className="flex items-center gap-2 py-3 text-ui-sm text-foreground-subtle"
          >
            <LoaderCircle className="size-4 animate-spin text-foreground-subtlest" />
            <span>{formatMsg(locale, 'settings.acp.usageRefreshing')}</span>
          </div>
        ) : !hasData && offline ? (
          <div
            data-testid="composer-acp-usage-offline"
            className="py-2 text-ui-xs leading-relaxed text-foreground-subtle"
          >
            {formatMsg(locale, 'composer.acp.usageRunnerOfflineEmpty')}
          </div>
        ) : !hasData && effectiveError ? (
          <div
            data-testid="composer-acp-usage-error"
            className="space-y-2 rounded-lg border border-warning/30 bg-warning-surface px-2.5 py-2 text-ui-xs text-warning-surface-fg"
          >
            <div className="flex items-start gap-1.5">
              <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
              <span className="break-words">
                {formatMsg(locale, 'settings.acp.usageFailed', { error: effectiveError })}
              </span>
            </div>
            {!offline && (
              <button
                type="button"
                data-testid="composer-acp-usage-retry-btn"
                onClick={onRefresh}
                className="inline-flex items-center gap-1 rounded-md border border-warning/40 bg-background/60 px-2 py-0.5 text-ui-xs font-medium text-foreground transition-colors hover:bg-background"
              >
                <RefreshCw className="size-3" />
                {formatMsg(locale, 'composer.acp.usageRetry')}
              </button>
            )}
          </div>
        ) : !hasData ? (
          <div
            data-testid="composer-acp-usage-empty"
            className="py-2 text-ui-xs text-foreground-subtlest"
          >
            {formatMsg(locale, 'composer.acp.usageEmpty')}
          </div>
        ) : (
          <div className="space-y-4">
            {hasGroups ? (
              groups.map((group) => (
                <div key={group.name} data-testid={`composer-acp-usage-group-${group.name}`}>
                  <div className="text-ui-sm font-semibold text-foreground">{group.name}</div>
                  <div className="mt-2 space-y-2.5">
                    {group.buckets.map((bucket) => {
                      const pct = Math.max(
                        0,
                        Math.min(100, Math.round(bucket.remaining_fraction * 100)),
                      );
                      const bucketKey = bucket.id || bucket.name;
                      const label = formatACPBucketLabel(bucket, locale);
                      const resetCountdown = formatACPResetCountdown(bucket, locale, effectiveNow);
                      const resetTitle = formatAbsoluteTime(bucket.reset_at, locale);
                      const pctClass =
                        pct <= 10
                          ? 'text-destructive'
                          : pct <= 25
                            ? 'text-warning-surface-fg'
                            : 'text-foreground-subtle';

                      return (
                        <div
                          key={bucketKey}
                          data-testid={`composer-acp-usage-bucket-${bucketKey}`}
                          className="flex items-center justify-between gap-3"
                        >
                          <div className="min-w-0">
                            <div className="truncate text-ui-sm text-foreground-subtle">
                              {label}
                            </div>
                            {resetCountdown && (
                              <div
                                title={resetTitle}
                                className="mt-0.5 text-ui-xs text-foreground-subtlest"
                              >
                                {resetCountdown}
                              </div>
                            )}
                          </div>
                          <div className="flex shrink-0 items-center gap-2">
                            <span className={`text-ui-sm tabular-nums ${pctClass}`}>
                              {formatMsg(locale, 'settings.acp.usageRemaining', { percent: pct })}
                            </span>
                            <UsageProgressRing percent={pct} />
                          </div>
                        </div>
                      );
                    })}
                  </div>
                </div>
              ))
            ) : (
              <pre
                data-testid="composer-acp-usage-raw"
                className="max-h-48 overflow-auto whitespace-pre-wrap rounded-lg bg-surface/60 px-2.5 py-2 font-mono text-ui-xs text-foreground-subtle"
              >
                {rawText}
              </pre>
            )}

            {offline && (
              <div
                data-testid="composer-acp-usage-offline"
                className="border-t border-border pt-2 text-ui-xs text-foreground-subtlest"
              >
                {formatMsg(locale, 'composer.acp.usageRunnerOffline')}
              </div>
            )}

            {!offline && effectiveError && (
              <div
                data-testid="composer-acp-usage-error"
                className="flex items-start gap-1.5 rounded-lg border border-warning/30 bg-warning-surface px-2 py-1.5 text-ui-xs text-warning-surface-fg"
              >
                <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
                <span className="min-w-0 flex-1 break-words">
                  {formatMsg(locale, 'settings.acp.usageFailed', { error: effectiveError })}
                </span>
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  );
};
