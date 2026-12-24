import { Activity } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { apiFetchText, formatCompactTokens } from '../core/protocol';
import { useNexStore } from '../core/store';
import { ModelPricing, TurnTelemetry } from '../core/types';
import { formatMsg, type MessageKey } from '../i18n/messages';
import { ContextInspectorModal, ModelTrajectoryModal } from './ModelTrajectoryModal';

interface CategoryMeta {
  labelKey: MessageKey;
  colorVar: string;
}

const CATEGORY_META: Array<{ key: string; meta: CategoryMeta }> = [
  { key: 'messages', meta: { labelKey: 'chat.contextUsage.messages', colorVar: 'var(--color-ctx-1)' } },
  { key: 'system_tools', meta: { labelKey: 'chat.contextUsage.systemTools', colorVar: 'var(--color-ctx-2)' } },
  { key: 'system_prompt', meta: { labelKey: 'chat.contextUsage.systemPrompt', colorVar: 'var(--color-ctx-3)' } },
  { key: 'mcp_tools', meta: { labelKey: 'chat.contextUsage.mcpTools', colorVar: 'var(--color-ctx-4)' } },
  { key: 'skills', meta: { labelKey: 'chat.contextUsage.skills', colorVar: 'var(--color-ctx-5)' } },
  { key: 'meta_context', meta: { labelKey: 'chat.contextUsage.metaUserContext', colorVar: 'var(--color-ctx-6)' } },
];

function formatMultiplier(ratio: number): string {
  const rounded = Math.round(ratio * 10) / 10;
  return Number.isInteger(rounded) ? String(rounded) : rounded.toFixed(1);
}

function findPrimaryPricingCliff(pricing?: ModelPricing, limit?: number): { tokens: number; multiplier: string } | null {
  if (!pricing?.tiers?.length) return null;
  for (const t of pricing.tiers) {
    if (t.context_over_tokens <= 0) continue;
    if (limit && limit > 0 && t.context_over_tokens >= limit) continue;
    const inRatio = pricing.input_per_1m > 0 ? t.input_per_1m / pricing.input_per_1m : 0;
    const outRatio = pricing.output_per_1m > 0 ? t.output_per_1m / pricing.output_per_1m : 0;
    const ratio = Math.max(inRatio, outRatio);
    if (t.context_over_tokens >= 150_000 && ratio >= 1.5) {
      return { tokens: t.context_over_tokens, multiplier: formatMultiplier(inRatio >= 1.5 ? inRatio : ratio) };
    }
  }
  return null;
}

export function ContextWindowsButton({
  telemetry,
  turnTelemetries = [],
  lastCompactedAt,
  sessionTitle,
  contextLimit,
  autoCompactThresholdPct,
  pricing,
  isACP = false,
}: {
  telemetry: TurnTelemetry | null;
  turnTelemetries?: TurnTelemetry[];
  lastCompactedAt?: number;
  sessionTitle?: string;
  contextLimit: number;
  autoCompactThresholdPct?: number;
  pricing?: ModelPricing;
  isACP?: boolean;
}) {
  const locale = useNexStore((s) => s.locale);
  const rootRef = useRef<HTMLDivElement>(null);
  const [open, setOpen] = useState(false);
  const [inspectorModal, setInspectorModal] = useState<{
    category: string;
    title: string;
    colorVar: string;
    tokens?: number;
    content: string;
  } | null>(null);
  const [trajectoryOpen, setTrajectoryOpen] = useState(false);
  const [loadingBlob, setLoadingBlob] = useState(false);

  // Close popover on outside click or Escape key
  useEffect(() => {
    if (!open) return;
    const onMouseDown = (e: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setOpen(false);
      }
    };
    document.addEventListener('mousedown', onMouseDown);
    document.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('mousedown', onMouseDown);
      document.removeEventListener('keydown', onKeyDown);
    };
  }, [open]);

  const used = telemetry?.total_context_tokens || 0;
  const limit = isACP
    ? telemetry?.context_window || contextLimit || 0
    : telemetry?.context_window || contextLimit || 200000;
  const hasWindow = limit > 0;
  const pct = hasWindow ? Math.min(100, Number(((used * 100) / limit).toFixed(1))) : 0;
  const effectiveCompactPct =
    autoCompactThresholdPct && autoCompactThresholdPct > 0
      ? Math.min(95, Math.max(10, Math.round(autoCompactThresholdPct)))
      : 80;
  const compactTokens = Math.round((limit * effectiveCompactPct) / 100);
  const nearCompact = hasWindow && used > 0 && pct >= (isACP ? 80 : effectiveCompactPct * 0.85);
  const pricingCliff = !isACP ? findPrimaryPricingCliff(pricing, limit) : null;
  const compactSummary = formatMsg(locale, 'chat.contextUsage.autoCompactSummary', {
    pct: effectiveCompactPct,
    tokens: formatCompactTokens(compactTokens),
  });

  const allTelemetries =
    turnTelemetries.length > 0 ? turnTelemetries : telemetry ? [telemetry] : [];
  const currentCycleTelemetries =
    lastCompactedAt && lastCompactedAt > 0
      ? allTelemetries.filter((t) => (t.recorded_at || 0) >= lastCompactedAt)
      : allTelemetries;
  const displayTrajectoryCount =
    currentCycleTelemetries.length > 0 ? currentCycleTelemetries.length : allTelemetries.length;
  const hasTrajectory = !isACP && allTelemetries.some((t) => Boolean(t.raw_trace_blob_hash));

  const acpTotals = isACP
    ? allTelemetries.reduce(
        (acc, t) => {
          acc.input += (t.input_tokens || 0) + (t.cache_read_tokens || 0) + (t.cache_write_tokens || 0);
          acc.output += t.output_tokens || 0;
          acc.cacheRead += t.cache_read_tokens || 0;
          acc.reasoning += t.reasoning_tokens || 0;
          acc.costUSD += t.estimated_cost_usd || 0;
          return acc;
        },
        { input: 0, output: 0, cacheRead: 0, reasoning: 0, costUSD: 0 },
      )
    : null;
  const acpCacheHitPct =
    acpTotals && acpTotals.input > 0 && acpTotals.cacheRead > 0
      ? Math.min(100, (acpTotals.cacheRead * 100) / acpTotals.input)
      : telemetry?.cache_hit_rate_pct || 0;
  const ringTitle = isACP
    ? hasWindow
      ? `${formatMsg(locale, 'chat.contextUsage.title')}: ${formatCompactTokens(used)} / ${formatCompactTokens(limit)} (${pct}%)`
      : `${formatMsg(locale, 'chat.contextUsage.title')}: ${formatCompactTokens(used)}`
    : `${formatMsg(locale, 'chat.contextUsage.title')}: ${formatCompactTokens(used)} / ${formatCompactTokens(
        limit,
      )} (${pct}%) · ${compactSummary}`;

  const inspectCategory = async (
    category: string,
    title: string,
    colorVar: string,
    tokens: number | undefined,
    hash?: string,
    fallbackTraceHash?: string,
    inlineContent?: string,
  ) => {
    if (inlineContent) {
      setOpen(false);
      setInspectorModal({ category, title, colorVar, tokens, content: inlineContent });
      return;
    }
    const targetHash = hash || fallbackTraceHash;
    if (!targetHash) return;
    setOpen(false);
    setLoadingBlob(true);
    try {
      let txt = await apiFetchText(`/api/v1/blobs/${targetHash}`);
      // Older sessions without a standalone messages blob fall back to extracting `.messages` from raw trace
      if (!hash && fallbackTraceHash && category === 'messages') {
        try {
          const parsed = JSON.parse(txt);
          if (parsed && Array.isArray(parsed.messages)) {
            txt = JSON.stringify(parsed.messages, null, 2);
          }
        } catch {
          // Keep raw text as fallback
        }
      }
      setInspectorModal({ category, title, colorVar, tokens, content: txt });
    } catch (e) {
      setInspectorModal({
        category,
        title,
        colorVar,
        tokens,
        content: `Failed to fetch context blob: ${(e as Error).message}`,
      });
    } finally {
      setLoadingBlob(false);
    }
  };

  const radius = 5.4;
  const size = 14;
  const center = size / 2;
  const circ = 2 * Math.PI * radius;
  const dashOffset = circ - (pct / 100) * circ;

  return (
    <div ref={rootRef} className="relative inline-flex items-center">
      <button
        type="button"
        data-testid="context-ring-btn"
        aria-expanded={open}
        onClick={() => setOpen((v) => !v)}
        title={ringTitle}
        className={`flex size-7 items-center justify-center rounded-lg transition-colors hover:bg-hover hover:text-foreground ${
          open ? 'bg-hover text-foreground' : 'text-foreground-subtle'
        }`}
      >
        <svg width={size} height={size} viewBox={`0 0 ${size} ${size}`} className="-rotate-90">
          <circle cx={center} cy={center} r={radius} stroke="var(--color-border-hover)" strokeWidth="1.6" fill="none" />
          <circle
            cx={center}
            cy={center}
            r={radius}
            stroke={nearCompact ? 'var(--color-warning)' : 'var(--color-brand-blue)'}
            strokeWidth="1.6"
            fill="none"
            strokeDasharray={circ}
            strokeDashoffset={hasWindow ? dashOffset : circ * 0.75}
            strokeLinecap="round"
          />
        </svg>
      </button>

      {open && (
        <div
          data-testid="context-popover"
          className="nex-popover-up absolute bottom-9 right-0 z-40 w-80 rounded-xl border border-border bg-popover p-3.5 text-foreground shadow-lg"
        >
          <div className="flex items-center justify-between text-ui-sm">
            <span className="font-semibold text-foreground">{formatMsg(locale, 'chat.contextUsage.title')}</span>
            <span className="font-mono text-ui-xs tabular-nums text-foreground-subtle">
              {hasWindow
                ? `${formatCompactTokens(used)}/${formatCompactTokens(limit)} (${pct}%)`
                : formatCompactTokens(used)}
            </span>
          </div>

          {(!isACP || hasWindow) && (
            <div className="relative mt-2.5 h-1.5 w-full rounded-full bg-surface">
              <div
                className={`h-full rounded-full transition-all ${nearCompact ? 'bg-warning' : 'bg-brand-blue'}`}
                style={{ width: `${Math.max(pct, 2)}%` }}
              />
              {!isACP && (
                <span
                  data-testid="context-compact-marker"
                  title={compactSummary}
                  className="pointer-events-none absolute -top-0.5 h-2.5 w-0.5 -translate-x-1/2 rounded-full bg-foreground-subtle/75"
                  style={{ left: `${effectiveCompactPct}%` }}
                />
              )}
            </div>
          )}

          {!isACP && (
            <div
              data-testid="context-compact-threshold"
              className="mt-2 flex items-center justify-between gap-2 text-ui-xs tabular-nums text-foreground-subtle"
            >
              <span>{compactSummary}</span>
              {pricingCliff && (
                <span
                  data-testid="context-tiered-pricing-hint"
                  className="shrink-0 rounded bg-surface px-1.5 py-0.5 font-mono text-ui-2xs text-foreground-subtlest"
                >
                  {formatMsg(locale, 'chat.contextUsage.tieredPricingHint', {
                    tokens: formatCompactTokens(pricingCliff.tokens),
                    multiplier: pricingCliff.multiplier,
                  })}
                </span>
              )}
            </div>
          )}

          {!isACP && telemetry && (
            <div className="mt-1 flex items-center justify-between text-ui-xs tabular-nums text-foreground-subtle">
              <span>
                {formatMsg(locale, 'chat.contextUsage.cacheHitRate')}: {telemetry.cache_hit_rate_pct.toFixed(1)}%
              </span>
              <span>${telemetry.estimated_cost_usd.toFixed(4)}</span>
            </div>
          )}

          {isACP && acpTotals && (acpCacheHitPct > 0 || acpTotals.costUSD > 0) && (
            <div
              data-testid="context-acp-metrics-bar"
              className="mt-2 flex items-center justify-between text-ui-xs tabular-nums text-foreground-subtle"
            >
              <span>
                {acpCacheHitPct > 0
                  ? `${formatMsg(locale, 'chat.contextUsage.cacheHitRate')}: ${acpCacheHitPct.toFixed(1)}%`
                  : ''}
              </span>
              {acpTotals.costUSD > 0 && <span>${acpTotals.costUSD.toFixed(4)}</span>}
            </div>
          )}

          {isACP && acpTotals ? (
            <div data-testid="context-acp-summary" className="mt-3 space-y-1.5 border-t border-border/60 pt-2.5 text-ui-sm">
              {acpTotals.input > 0 && (
                <div className="flex items-center justify-between text-ui-xs">
                  <span className="text-foreground-subtle">{formatMsg(locale, 'chat.contextUsage.acpInputTokens')}</span>
                  <span className="font-mono tabular-nums text-foreground">{formatCompactTokens(acpTotals.input)}</span>
                </div>
              )}
              {acpTotals.output > 0 && (
                <div className="flex items-center justify-between text-ui-xs">
                  <span className="text-foreground-subtle">{formatMsg(locale, 'chat.contextUsage.acpOutputTokens')}</span>
                  <span className="font-mono tabular-nums text-foreground">{formatCompactTokens(acpTotals.output)}</span>
                </div>
              )}
              {acpTotals.cacheRead > 0 && (
                <div className="flex items-center justify-between text-ui-xs">
                  <span className="text-foreground-subtle">{formatMsg(locale, 'chat.contextUsage.acpCacheReadTokens')}</span>
                  <span className="font-mono tabular-nums text-foreground">{formatCompactTokens(acpTotals.cacheRead)}</span>
                </div>
              )}
              {acpTotals.reasoning > 0 && (
                <div className="flex items-center justify-between text-ui-xs">
                  <span className="text-foreground-subtle">{formatMsg(locale, 'chat.contextUsage.acpReasoningTokens')}</span>
                  <span className="font-mono tabular-nums text-foreground">{formatCompactTokens(acpTotals.reasoning)}</span>
                </div>
              )}
              {allTelemetries.length > 0 && (
                <div className="flex items-center justify-between text-ui-xs">
                  <span className="text-foreground-subtle">{formatMsg(locale, 'chat.contextUsage.acpTurns')}</span>
                  <span className="font-mono tabular-nums text-foreground">{allTelemetries.length}</span>
                </div>
              )}
              <p className="pt-1.5 text-ui-2xs leading-relaxed text-foreground-subtlest">
                {formatMsg(locale, 'chat.contextUsage.acpNote')}
              </p>
            </div>
          ) : (
            <div className="-mx-2 mt-3 space-y-0.5 text-ui-sm">
              {CATEGORY_META.map(({ key, meta }) => {
                const found = telemetry?.breakdown?.find((b) => b.category === key);
                const itemPct = found ? found.pct : 0;
                const inlineContent = found?.inline_content;
                const blobHash =
                  found?.blob_hash || (key === 'system_prompt' ? telemetry?.system_prompt_blob_hash : undefined);
                const fallbackTrace = key === 'messages' ? telemetry?.raw_trace_blob_hash : undefined;
                const clickable = Boolean(inlineContent || blobHash || fallbackTrace);
                const label = formatMsg(locale, meta.labelKey);
                return (
                  <button
                    key={key}
                    type="button"
                    disabled={!clickable || loadingBlob}
                    data-testid={`context-cat-${key}`}
                    onClick={() =>
                      clickable &&
                      void inspectCategory(key, label, meta.colorVar, found?.tokens, blobHash, fallbackTrace, inlineContent)
                    }
                    title={
                      found?.tokens
                        ? `${label}: ${formatCompactTokens(found.tokens)} tokens (${itemPct.toFixed(1)}%)`
                        : label
                    }
                    className={`flex w-full items-center justify-between rounded-lg px-2 py-1.5 text-left transition-colors ${
                      clickable ? 'cursor-pointer hover:bg-menu-hover' : 'cursor-default opacity-65'
                    }`}
                  >
                    <span className="flex min-w-0 items-center gap-2 text-foreground">
                      <span className="size-2 shrink-0 rounded-full" style={{ backgroundColor: meta.colorVar }} />
                      <span className="truncate">{label}</span>
                    </span>
                    <span className="shrink-0 font-mono text-ui-xs tabular-nums text-foreground-subtle">
                      {itemPct.toFixed(1)}%
                    </span>
                  </button>
                );
              })}
            </div>
          )}

          {hasTrajectory && (
            <div className="mt-3 border-t border-border/70 pt-2.5">
              <button
                type="button"
                data-testid="open-trajectory-btn"
                disabled={loadingBlob}
                onClick={() => {
                  setOpen(false);
                  setTrajectoryOpen(true);
                }}
                className="flex h-8 w-full items-center justify-center gap-1.5 rounded-lg border border-border bg-surface text-ui-sm font-medium text-foreground transition-colors hover:bg-surface-hover disabled:opacity-40"
              >
                <Activity className="size-3.5 text-foreground-subtle" />
                <span>
                  {displayTrajectoryCount > 1
                    ? formatMsg(locale, 'context.trajectoryCount', { count: displayTrajectoryCount })
                    : formatMsg(locale, 'context.trajectorySingle')}
                </span>
              </button>
            </div>
          )}
        </div>
      )}

      {inspectorModal && (
        <ContextInspectorModal
          category={inspectorModal.category}
          title={inspectorModal.title}
          colorVar={inspectorModal.colorVar}
          tokens={inspectorModal.tokens}
          rawContent={inspectorModal.content}
          locale={locale}
          onClose={() => setInspectorModal(null)}
        />
      )}

      {trajectoryOpen && (
        <ModelTrajectoryModal
          telemetries={allTelemetries}
          lastCompactedAt={lastCompactedAt}
          sessionTitle={sessionTitle}
          locale={locale}
          onClose={() => setTrajectoryOpen(false)}
        />
      )}
    </div>
  );
}
