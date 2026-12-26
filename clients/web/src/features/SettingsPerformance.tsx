import {
  Activity,
  AlertTriangle,
  ChevronDown,
  ChevronRight,
  Cpu,
  HardDrive,
  Info,
  Laptop,
  Layers,
  MemoryStick,
  RefreshCw,
  Server,
  Sparkles,
  Terminal,
  Wifi,
} from 'lucide-react';
import { type ReactNode, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { apiFetch } from '../core/protocol';
import { getRunnerTint } from '../core/runnerColors';
import { useNexStore } from '../core/store';
import type {
  ProcessMetricsSnapshot,
  RunnerPerformanceInfo,
  SystemPerformanceResponse,
} from '../core/types';
import { type DesktopRuntimeMetrics, hostBridge } from '../host/bridge';
import { formatMsg, formatRelativeTimeShort, type LocaleCode } from '../i18n/messages';
import { SectionHeading } from './SettingsPage';
import { formatRunnerVersion } from './SettingsRunners';
import { formatBytes } from './SettingsStorageBackup';

type RefreshIntervalMs = 0 | 2000 | 5000 | 10000;
type RunnerFilter = 'all' | 'online' | 'offline';

interface HistoryPoint {
  ts: number;
  cpu: number;
  memBytes: number;
}

const MAX_HISTORY_POINTS = 30;

function formatUptime(sec: number): string {
  if (!Number.isFinite(sec) || sec < 0) return '0s';
  const s = Math.floor(sec);
  const days = Math.floor(s / 86400);
  const hours = Math.floor((s % 86400) / 3600);
  const mins = Math.floor((s % 3600) / 60);
  const rem = s % 60;
  if (days > 0) return `${days}d ${hours}h`;
  if (hours > 0) return `${hours}h ${mins}m`;
  if (mins > 0) return `${mins}m ${rem}s`;
  return `${rem}s`;
}

function formatClockTime(ts: number): string {
  if (!ts) return '';
  const d = new Date(ts);
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

function usageToneClass(pct: number): string {
  if (pct >= 90) return 'bg-rose-500';
  if (pct >= 75) return 'bg-amber-500';
  return 'bg-brand-blue';
}

function usageTextClass(pct: number): string {
  if (pct >= 90) return 'text-rose-500';
  if (pct >= 75) return 'text-amber-500';
  return 'text-foreground';
}

function readBrowserMemory(): { used: number; limit: number } | null {
  if (typeof performance === 'undefined') return null;
  const mem = (
    performance as Performance & {
      memory?: { usedJSHeapSize?: number; jsHeapSizeLimit?: number };
    }
  ).memory;
  if (!mem || !mem.usedJSHeapSize || !mem.jsHeapSizeLimit) return null;
  return { used: mem.usedJSHeapSize, limit: mem.jsHeapSizeLimit };
}

function Sparkline({
  points,
  valueOf,
  strokeClass,
  fillClass,
  minMaxFloor = 1,
  label,
  currentLabel,
}: {
  points: HistoryPoint[];
  valueOf: (pt: HistoryPoint) => number;
  strokeClass: string;
  fillClass: string;
  minMaxFloor?: number;
  label: string;
  currentLabel: string;
}) {
  const width = 180;
  const height = 34;
  const pad = 2;

  const vals = points.map(valueOf);
  const maxVal = Math.max(minMaxFloor, ...vals);
  const count = vals.length;

  let linePath = '';
  let areaPath = '';
  if (count >= 2) {
    const stepX = (width - pad * 2) / (count - 1);
    const coords = vals.map((v, i) => {
      const x = pad + i * stepX;
      const y = height - pad - (Math.max(0, v) / maxVal) * (height - pad * 2);
      return [x, y] as const;
    });
    linePath = coords.map(([x, y], i) => `${i === 0 ? 'M' : 'L'}${x.toFixed(1)},${y.toFixed(1)}`).join(' ');
    areaPath = `${linePath} L${coords[coords.length - 1][0].toFixed(1)},${(height - pad).toFixed(1)} L${coords[0][0].toFixed(1)},${(height - pad).toFixed(1)} Z`;
  } else if (count === 1) {
    const y = height - pad - (Math.max(0, vals[0]) / maxVal) * (height - pad * 2);
    linePath = `M${pad},${y.toFixed(1)} L${width - pad},${y.toFixed(1)}`;
    areaPath = `${linePath} L${width - pad},${height - pad} L${pad},${height - pad} Z`;
  }

  return (
    <div className="flex flex-col gap-1 rounded-xl border border-border/70 bg-surface/60 px-3 py-2">
      <div className="flex items-center justify-between gap-2 text-ui-xs">
        <span className="text-foreground-subtlest">{label}</span>
        <span className="font-mono font-medium text-foreground">{currentLabel}</span>
      </div>
      <svg
        viewBox={`0 0 ${width} ${height}`}
        className="h-[34px] w-full overflow-visible"
        preserveAspectRatio="none"
        aria-hidden="true"
      >
        {areaPath ? <path d={areaPath} className={fillClass} /> : null}
        {linePath ? (
          <path d={linePath} fill="none" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" className={strokeClass} />
        ) : null}
      </svg>
    </div>
  );
}

function ProgressMeter({
  label,
  valueText,
  subText,
  pct,
}: {
  label: string;
  valueText: string;
  subText?: string;
  pct: number;
}) {
  const clamped = Math.max(0, Math.min(100, Number.isFinite(pct) ? pct : 0));
  return (
    <div className="space-y-1.5">
      <div className="flex items-baseline justify-between gap-2 text-ui-xs">
        <span className="font-medium text-foreground-subtle">{label}</span>
        <div className="flex items-baseline gap-2">
          {subText ? <span className="text-foreground-subtlest">{subText}</span> : null}
          <span className={`font-mono font-semibold ${usageTextClass(clamped)}`}>{valueText}</span>
        </div>
      </div>
      <div className="h-1.5 w-full overflow-hidden rounded-full bg-tag">
        <div
          className={`h-full rounded-full transition-all duration-300 ${usageToneClass(clamped)}`}
          style={{ width: `${clamped.toFixed(1)}%` }}
        />
      </div>
    </div>
  );
}

function MetricsDetailBody({
  locale,
  metrics,
  history,
  workloadPills,
  sharedNotePid,
}: {
  locale: LocaleCode;
  metrics: ProcessMetricsSnapshot;
  history: HistoryPoint[];
  workloadPills?: ReactNode;
  sharedNotePid?: number;
}) {
  const [childrenOpen, setChildrenOpen] = useState(false);

  const hostMemPct =
    metrics.host_mem_total_bytes && metrics.host_mem_total_bytes > 0
      ? ((metrics.host_mem_used_bytes || 0) / metrics.host_mem_total_bytes) * 100
      : null;

  const hasHostBar = metrics.host_cpu_pct !== undefined || hostMemPct !== null;
  const totalFootprintBytes = metrics.process_rss_bytes + (metrics.child_rss_bytes || 0);
  const totalCpuPct = metrics.process_cpu_pct + (metrics.child_cpu_pct || 0);

  return (
    <div className="space-y-3.5 px-5 py-4">
      {sharedNotePid ? (
        <div className="flex items-center gap-2 rounded-lg border border-border/70 bg-surface/70 px-3 py-2 text-ui-xs text-foreground-subtle">
          <Info className="size-3.5 shrink-0 text-brand-blue" />
          <span>{formatMsg(locale, 'settings.performance.sharedNote', { pid: sharedNotePid })}</span>
        </div>
      ) : null}

      {/* Host machine CPU & RAM utilization bars */}
      {hasHostBar ? (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          {metrics.host_cpu_pct !== undefined ? (
            <ProgressMeter
              label={formatMsg(locale, 'settings.performance.metricHostCpu')}
              valueText={`${metrics.host_cpu_pct.toFixed(1)}%`}
              subText={
                metrics.host_load_1 !== undefined &&
                metrics.host_load_5 !== undefined &&
                metrics.host_load_15 !== undefined
                  ? formatMsg(locale, 'settings.performance.metricLoadAvg', {
                      l1: metrics.host_load_1.toFixed(2),
                      l5: metrics.host_load_5.toFixed(2),
                      l15: metrics.host_load_15.toFixed(2),
                    })
                  : formatMsg(locale, 'settings.performance.metricCores', { cores: metrics.cpu_cores })
              }
              pct={metrics.host_cpu_pct}
            />
          ) : null}
          {hostMemPct !== null && metrics.host_mem_total_bytes ? (
            <ProgressMeter
              label={formatMsg(locale, 'settings.performance.metricHostMem')}
              valueText={`${hostMemPct.toFixed(1)}%`}
              subText={`${formatBytes(metrics.host_mem_used_bytes || 0)} / ${formatBytes(metrics.host_mem_total_bytes)}`}
              pct={hostMemPct}
            />
          ) : null}
        </div>
      ) : null}

      {/* Process & Go runtime metrics tiles */}
      <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-4">
        <div className="rounded-xl border border-border/70 bg-surface/50 px-3 py-2.5">
          <div className="text-ui-xs text-foreground-subtlest">
            {formatMsg(locale, 'settings.performance.metricProcessRss')}
          </div>
          <div className="mt-0.5 font-mono text-ui-base font-semibold text-foreground">
            {formatBytes(metrics.process_rss_bytes)}
          </div>
          {metrics.child_process_count ? (
            <div className="mt-0.5 truncate text-ui-xs text-foreground-subtle">
              +{formatBytes(metrics.child_rss_bytes || 0)} ({metrics.child_process_count})
            </div>
          ) : (
            <div className="mt-0.5 truncate text-ui-xs text-foreground-subtlest">
              {formatMsg(locale, 'settings.performance.metricHeapSys', {
                sys: formatBytes(metrics.go_sys_bytes),
              })}
            </div>
          )}
        </div>

        <div className="rounded-xl border border-border/70 bg-surface/50 px-3 py-2.5">
          <div className="text-ui-xs text-foreground-subtlest">
            {formatMsg(locale, 'settings.performance.metricProcessCpu')}
          </div>
          <div className="mt-0.5 font-mono text-ui-base font-semibold text-foreground">
            {metrics.process_cpu_pct.toFixed(1)}%
          </div>
          <div className="mt-0.5 truncate text-ui-xs text-foreground-subtlest">
            {metrics.child_cpu_pct && metrics.child_cpu_pct > 0
              ? `+${metrics.child_cpu_pct.toFixed(1)}% · ${formatMsg(locale, 'settings.performance.metricCores', { cores: metrics.cpu_cores })}`
              : formatMsg(locale, 'settings.performance.metricCores', { cores: metrics.cpu_cores })}
          </div>
        </div>

        <div className="rounded-xl border border-border/70 bg-surface/50 px-3 py-2.5">
          <div className="text-ui-xs text-foreground-subtlest">
            {formatMsg(locale, 'settings.performance.metricGoHeap')}
          </div>
          <div className="mt-0.5 font-mono text-ui-base font-semibold text-foreground">
            {formatBytes(metrics.go_heap_alloc_bytes)}
          </div>
          <div className="mt-0.5 truncate text-ui-xs text-foreground-subtlest">
            {metrics.go_mem_limit_bytes && metrics.go_mem_limit_bytes > 0
              ? formatMsg(locale, 'settings.performance.metricMemLimit', {
                  limit: formatBytes(metrics.go_mem_limit_bytes),
                })
              : formatMsg(locale, 'settings.performance.metricHeapSys', {
                  sys: formatBytes(metrics.go_heap_sys_bytes),
                })}
          </div>
        </div>

        <div className="rounded-xl border border-border/70 bg-surface/50 px-3 py-2.5">
          <div className="text-ui-xs text-foreground-subtlest">
            {formatMsg(locale, 'settings.performance.metricGoroutines')}
          </div>
          <div className="mt-0.5 font-mono text-ui-base font-semibold text-foreground">
            {metrics.goroutines.toLocaleString()}
          </div>
          <div className="mt-0.5 truncate text-ui-xs text-foreground-subtlest">
            {metrics.open_fds
              ? `${formatMsg(locale, 'settings.performance.metricFds', { count: metrics.open_fds })} · ${formatMsg(locale, 'settings.performance.metricGcCount', { count: metrics.num_gc })}`
              : formatMsg(locale, 'settings.performance.metricGcCount', { count: metrics.num_gc })}
          </div>
        </div>
      </div>

      {/* Rolling sparklines */}
      {history.length >= 2 ? (
        <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
          <Sparkline
            points={history}
            valueOf={(pt) => pt.cpu}
            strokeClass="stroke-brand-blue"
            fillClass="fill-brand-blue/15"
            minMaxFloor={10}
            label={formatMsg(locale, 'settings.performance.trendCpu')}
            currentLabel={`${totalCpuPct.toFixed(1)}%`}
          />
          <Sparkline
            points={history}
            valueOf={(pt) => pt.memBytes}
            strokeClass="stroke-emerald-500"
            fillClass="fill-emerald-500/15"
            minMaxFloor={64 * 1024 * 1024}
            label={formatMsg(locale, 'settings.performance.trendMem')}
            currentLabel={formatBytes(totalFootprintBytes)}
          />
        </div>
      ) : null}

      {/* Active workload pills */}
      {workloadPills ? <div className="flex flex-wrap items-center gap-1.5">{workloadPills}</div> : null}

      {/* Expandable child processes table */}
      {metrics.child_process_count && metrics.child_process_count > 0 && metrics.top_children && metrics.top_children.length > 0 ? (
        <div className="overflow-hidden rounded-xl border border-border/70 bg-surface/40">
          <button
            type="button"
            onClick={() => setChildrenOpen((prev) => !prev)}
            className="flex w-full items-center justify-between gap-2 px-3 py-2 text-left text-ui-xs font-medium text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
          >
            <span className="flex items-center gap-1.5">
              {childrenOpen ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
              <Terminal className="size-3.5 text-foreground-subtlest" />
              <span>
                {formatMsg(locale, 'settings.performance.childrenToggle', {
                  count: metrics.child_process_count,
                  rss: formatBytes(metrics.child_rss_bytes || 0),
                  cpu: (metrics.child_cpu_pct || 0).toFixed(1),
                })}
              </span>
            </span>
          </button>
          {childrenOpen ? (
            <div className="border-t border-border/70 px-3 py-2">
              <table className="w-full text-left text-ui-xs">
                <thead>
                  <tr className="text-foreground-subtlest">
                    <th className="pb-1.5 pr-3 font-medium">
                      {formatMsg(locale, 'settings.performance.childrenColName')}
                    </th>
                    <th className="pb-1.5 pr-3 font-medium">
                      {formatMsg(locale, 'settings.performance.childrenColPid')}
                    </th>
                    <th className="pb-1.5 pr-3 text-right font-medium">
                      {formatMsg(locale, 'settings.performance.childrenColCpu')}
                    </th>
                    <th className="pb-1.5 text-right font-medium">
                      {formatMsg(locale, 'settings.performance.childrenColRss')}
                    </th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-border/50 font-mono">
                  {metrics.top_children.map((ch) => (
                    <tr key={ch.pid} className="text-foreground-subtle">
                      <td className="max-w-[200px] truncate py-1 pr-3 font-sans text-foreground">
                        {ch.name}
                      </td>
                      <td className="py-1 pr-3 text-foreground-subtlest">{ch.pid}</td>
                      <td className="py-1 pr-3 text-right">{ch.cpu_pct.toFixed(1)}%</td>
                      <td className="py-1 text-right text-foreground">{formatBytes(ch.rss_bytes)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}

export function SettingsPerformanceSection({ onFlash }: { onFlash: (msg: string) => void }) {
  const { locale, preferences } = useNexStore();

  const [perf, setPerf] = useState<SystemPerformanceResponse | null>(null);
  const [desktopMetrics, setDesktopMetrics] = useState<DesktopRuntimeMetrics | null>(null);
  const [browserMem, setBrowserMem] = useState<{ used: number; limit: number } | null>(() =>
    readBrowserMemory(),
  );
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [loadErr, setLoadErr] = useState('');
  const [intervalMs, setIntervalMs] = useState<RefreshIntervalMs>(5000);
  const [runnerFilter, setRunnerFilter] = useState<RunnerFilter>('all');
  const [gcBusyByKey, setGcBusyByKey] = useState<Record<string, boolean>>({});
  const [historyByKey, setHistoryByKey] = useState<Record<string, HistoryPoint[]>>({});

  const inFlightRef = useRef(false);

  const appendHistory = useCallback(
    (nextPerf: SystemPerformanceResponse | null, nextDesktop: DesktopRuntimeMetrics | null) => {
      const ts = nextPerf?.sampled_at || Date.now();
      setHistoryByKey((prev) => {
        const next: Record<string, HistoryPoint[]> = { ...prev };
        const push = (key: string, snap?: ProcessMetricsSnapshot) => {
          if (!snap) return;
          const pt: HistoryPoint = {
            ts,
            cpu: snap.process_cpu_pct + (snap.child_cpu_pct || 0),
            memBytes: snap.process_rss_bytes + (snap.child_rss_bytes || 0),
          };
          const arr = prev[key] ? [...prev[key], pt] : [pt];
          next[key] = arr.length > MAX_HISTORY_POINTS ? arr.slice(arr.length - MAX_HISTORY_POINTS) : arr;
        };
        if (nextPerf?.server.metrics) {
          push('server', nextPerf.server.metrics);
        }
        if (nextDesktop?.metrics) {
          push('desktop', nextDesktop.metrics);
        }
        for (const r of nextPerf?.runners || []) {
          if (r.metrics) {
            push(`runner:${r.id}`, r.metrics);
          }
        }
        return next;
      });
    },
    [],
  );

  const loadSnapshot = useCallback(
    async (isInitial = false) => {
      if (inFlightRef.current) return;
      inFlightRef.current = true;
      if (isInitial) {
        setLoading(true);
      } else {
        setRefreshing(true);
      }
      try {
        const [srvRes, deskRes] = await Promise.all([
          apiFetch<SystemPerformanceResponse>('/api/v1/system/performance'),
          hostBridge.getRuntimeMetrics().catch(() => null),
        ]);
        setPerf(srvRes);
        setDesktopMetrics(deskRes);
        setBrowserMem(readBrowserMemory());
        setLoadErr('');
        appendHistory(srvRes, deskRes);
      } catch (err) {
        setLoadErr(err instanceof Error ? err.message : String(err ?? ''));
      } finally {
        inFlightRef.current = false;
        setLoading(false);
        setRefreshing(false);
      }
    },
    [appendHistory],
  );

  useEffect(() => {
    void loadSnapshot(true);
  }, [loadSnapshot]);

  useEffect(() => {
    if (intervalMs <= 0) return;
    const timer = window.setInterval(() => {
      if (typeof document !== 'undefined' && document.visibilityState === 'hidden') {
        return;
      }
      void loadSnapshot(false);
    }, intervalMs);
    return () => window.clearInterval(timer);
  }, [intervalMs, loadSnapshot]);

  // Determine whether Desktop and Server share the exact same OS process (All-in-One mode).
  const isAllInOne = useMemo(() => {
    if (!perf) return false;
    if (perf.server.deployment_mode === 'desktop_embedded') return true;
    if (
      desktopMetrics?.metrics &&
      perf.server.metrics &&
      desktopMetrics.metrics.pid === perf.server.metrics.pid &&
      desktopMetrics.mode === 'local'
    ) {
      return true;
    }
    return false;
  }, [perf, desktopMetrics]);

  const showSeparateDesktopCard = Boolean(desktopMetrics?.metrics && !isAllInOne);

  const summary = useMemo(() => {
    const runners = perf?.runners || [];
    const onlineRunners = runners.filter((r) => r.status === 'online').length;
    const totalRunners = runners.length;
    const hostCount = (perf ? 1 : 0) + (showSeparateDesktopCard ? 1 : 0);

    let procRSS = 0;
    let childRSS = 0;
    let peakCpu = 0;
    let peakNodeName = '';

    const seenPids = new Set<string>();
    const addNode = (name: string, snap?: ProcessMetricsSnapshot, skipRss?: boolean) => {
      if (!snap) return;
      const pidKey = `${snap.hostname || 'local'}:${snap.pid}`;
      const cpu = snap.process_cpu_pct + (snap.child_cpu_pct || 0);
      if (cpu >= peakCpu) {
        peakCpu = cpu;
        peakNodeName = name;
      }
      if (!skipRss && !seenPids.has(pidKey)) {
        seenPids.add(pidKey);
        procRSS += snap.process_rss_bytes;
        childRSS += snap.child_rss_bytes || 0;
      }
    };

    if (perf?.server.metrics) {
      addNode(
        isAllInOne
          ? formatMsg(locale, 'settings.performance.roleAllInOne')
          : formatMsg(locale, 'settings.performance.roleServer'),
        perf.server.metrics,
      );
    }
    if (showSeparateDesktopCard && desktopMetrics?.metrics) {
      addNode(formatMsg(locale, 'settings.performance.roleDesktop'), desktopMetrics.metrics);
    }
    for (const r of runners) {
      if (r.metrics) {
        addNode(r.name || r.id, r.metrics, r.shared_process_with_server);
      }
    }

    const totalSessions =
      perf?.server.running_sessions ??
      runners.reduce((acc, r) => acc + (r.active_sessions || 0), 0);
    const totalPtys =
      perf?.server.active_ptys ?? runners.reduce((acc, r) => acc + (r.active_ptys || 0), 0);
    const totalClients = perf?.server.connected_clients ?? 0;

    return {
      onlineRunners,
      totalRunners,
      hostCount,
      totalRSS: procRSS + childRSS,
      procRSS,
      childRSS,
      peakCpu,
      peakNodeName: peakNodeName || '-',
      totalSessions,
      totalPtys,
      totalClients,
    };
  }, [perf, desktopMetrics, isAllInOne, showSeparateDesktopCard, locale]);

  const triggerGC = async (
    key: string,
    displayName: string,
    beforeHeapBytes: number,
    action: () => Promise<ProcessMetricsSnapshot | null>,
  ) => {
    setGcBusyByKey((prev) => ({ ...prev, [key]: true }));
    try {
      const afterSnap = await action();
      const afterHeap = afterSnap?.go_heap_alloc_bytes ?? beforeHeapBytes;
      onFlash(
        formatMsg(locale, 'settings.performance.gcDone', {
          name: displayName,
          before: formatBytes(beforeHeapBytes),
          after: formatBytes(afterHeap),
        }),
      );
      await loadSnapshot(false);
    } catch (err) {
      onFlash(
        formatMsg(locale, 'settings.performance.gcFailed', {
          name: displayName,
          error: err instanceof Error ? err.message : String(err ?? ''),
        }),
      );
    } finally {
      setGcBusyByKey((prev) => ({ ...prev, [key]: false }));
    }
  };

  const runners = perf?.runners || [];
  const onlineCount = runners.filter((r) => r.status === 'online').length;
  const offlineCount = runners.length - onlineCount;
  const filteredRunners = runners.filter((r) => {
    if (runnerFilter === 'online') return r.status === 'online';
    if (runnerFilter === 'offline') return r.status !== 'online';
    return true;
  });

  const runnerBadgeStyle = preferences.runner_badge_style === 'neutral' ? 'neutral' : 'tinted';

  return (
    <div data-testid="settings-performance-section" className="space-y-6">
      {/* Top Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-border bg-card px-4 py-3">
        <div className="flex flex-wrap items-center gap-2">
          <span
            className={`inline-block size-2 rounded-full ${
              intervalMs > 0 ? 'bg-emerald-500' : 'bg-foreground-subtlest/50'
            }`}
          />
          <span className="text-ui-xs font-medium text-foreground-subtle">
            {formatMsg(locale, 'settings.performance.autoRefresh')}
          </span>
          <div className="inline-flex items-center gap-0.5 rounded-lg border border-border bg-surface p-0.5">
            {(
              [
                { value: 2000 as const, label: formatMsg(locale, 'settings.performance.intervalSeconds', { seconds: 2 }) },
                { value: 5000 as const, label: formatMsg(locale, 'settings.performance.intervalSeconds', { seconds: 5 }) },
                { value: 10000 as const, label: formatMsg(locale, 'settings.performance.intervalSeconds', { seconds: 10 }) },
                { value: 0 as const, label: formatMsg(locale, 'settings.performance.intervalOff') },
              ] as const
            ).map((opt) => (
              <button
                key={opt.value}
                type="button"
                data-testid={`perf-interval-${opt.value}`}
                onClick={() => setIntervalMs(opt.value)}
                className={`h-6 rounded-md px-2 text-ui-xs transition-colors ${
                  intervalMs === opt.value
                    ? 'bg-card font-medium text-foreground shadow-2xs'
                    : 'text-foreground-subtle hover:text-foreground'
                }`}
              >
                {opt.label}
              </button>
            ))}
          </div>
        </div>

        <div className="flex items-center gap-3">
          {perf?.sampled_at ? (
            <span className="text-ui-xs text-foreground-subtlest">
              {formatMsg(locale, 'settings.performance.lastUpdated', {
                time: formatClockTime(perf.sampled_at),
              })}
            </span>
          ) : null}
          <button
            type="button"
            data-testid="perf-refresh-btn"
            disabled={refreshing || loading}
            onClick={() => void loadSnapshot(false)}
            className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-surface px-3 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
          >
            <RefreshCw className={`size-3.5 ${refreshing || loading ? 'animate-spin' : ''}`} />
            <span>
              {refreshing || loading
                ? formatMsg(locale, 'settings.performance.refreshing')
                : formatMsg(locale, 'settings.performance.refresh')}
            </span>
          </button>
        </div>
      </div>

      {loadErr ? (
        <div
          role="alert"
          className="flex items-center gap-2 rounded-xl border border-rose-500/30 bg-rose-500/10 px-4 py-3 text-ui-sm text-rose-600 dark:text-rose-300"
        >
          <AlertTriangle className="size-4 shrink-0" />
          <span>{formatMsg(locale, 'settings.performance.loadError', { error: loadErr })}</span>
        </div>
      ) : null}

      {loading && !perf ? (
        <div className="flex items-center justify-center gap-2 rounded-2xl border border-border bg-card py-14 text-ui-sm text-foreground-subtle">
          <RefreshCw className="size-4 animate-spin" />
          <span>{formatMsg(locale, 'settings.performance.loading')}</span>
        </div>
      ) : null}

      {perf ? (
        <>
          {/* Summary KPI Strip */}
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
            <div className="rounded-2xl border border-border bg-card px-4 py-3.5">
              <div className="flex items-center gap-1.5 text-ui-xs text-foreground-subtlest">
                <HardDrive className="size-3.5 text-brand-blue" />
                <span>{formatMsg(locale, 'settings.performance.kpiNodes')}</span>
              </div>
              <div className="mt-1.5 font-mono text-[22px] font-bold tracking-tight text-foreground">
                {summary.onlineRunners + summary.hostCount}
              </div>
              <div className="mt-0.5 truncate text-ui-xs text-foreground-subtle">
                {formatMsg(locale, 'settings.performance.kpiNodesSub', {
                  online: summary.onlineRunners,
                  total: summary.totalRunners,
                  hosts: summary.hostCount,
                })}
              </div>
            </div>

            <div className="rounded-2xl border border-border bg-card px-4 py-3.5">
              <div className="flex items-center gap-1.5 text-ui-xs text-foreground-subtlest">
                <MemoryStick className="size-3.5 text-emerald-500" />
                <span>{formatMsg(locale, 'settings.performance.kpiMemory')}</span>
              </div>
              <div className="mt-1.5 font-mono text-[22px] font-bold tracking-tight text-foreground">
                {formatBytes(summary.totalRSS)}
              </div>
              <div className="mt-0.5 truncate text-ui-xs text-foreground-subtle">
                {formatMsg(locale, 'settings.performance.kpiMemorySub', {
                  proc: formatBytes(summary.procRSS),
                  children: formatBytes(summary.childRSS),
                })}
              </div>
            </div>

            <div className="rounded-2xl border border-border bg-card px-4 py-3.5">
              <div className="flex items-center gap-1.5 text-ui-xs text-foreground-subtlest">
                <Cpu className="size-3.5 text-amber-500" />
                <span>{formatMsg(locale, 'settings.performance.kpiPeakCpu')}</span>
              </div>
              <div className="mt-1.5 font-mono text-[22px] font-bold tracking-tight text-foreground">
                {summary.peakCpu.toFixed(1)}%
              </div>
              <div className="mt-0.5 truncate text-ui-xs text-foreground-subtle">
                {formatMsg(locale, 'settings.performance.kpiPeakCpuSub', {
                  procPct: summary.peakCpu.toFixed(1),
                  node: summary.peakNodeName,
                })}
              </div>
            </div>

            <div className="rounded-2xl border border-border bg-card px-4 py-3.5">
              <div className="flex items-center gap-1.5 text-ui-xs text-foreground-subtlest">
                <Layers className="size-3.5 text-violet-500" />
                <span>{formatMsg(locale, 'settings.performance.kpiWorkload')}</span>
              </div>
              <div className="mt-1.5 font-mono text-[22px] font-bold tracking-tight text-foreground">
                {summary.totalSessions + summary.totalPtys}
              </div>
              <div className="mt-0.5 truncate text-ui-xs text-foreground-subtle">
                {formatMsg(locale, 'settings.performance.kpiWorkloadSub', {
                  sessions: summary.totalSessions,
                  ptys: summary.totalPtys,
                  clients: summary.totalClients,
                })}
              </div>
            </div>
          </div>

          {/* Server & Desktop Section */}
          <section className="space-y-3">
            <div className="flex flex-wrap items-end justify-between gap-2">
              <SectionHeading
                title={formatMsg(locale, 'settings.performance.sectionHost')}
                description={formatMsg(locale, 'settings.performance.sectionHostDesc')}
              />
              {!desktopMetrics && browserMem ? (
                <span className="inline-flex items-center gap-1.5 rounded-full border border-border bg-surface px-2.5 py-1 font-mono text-ui-xs text-foreground-subtle">
                  {formatMsg(locale, 'settings.performance.badgeBrowserClient', {
                    used: formatBytes(browserMem.used),
                    limit: formatBytes(browserMem.limit),
                  })}
                </span>
              ) : null}
            </div>

            {/* Separate Desktop App Card (shown in Remote / Paired desktop mode) */}
            {showSeparateDesktopCard && desktopMetrics?.metrics ? (
              <div
                data-testid="perf-desktop-card"
                className="overflow-hidden rounded-2xl border border-border bg-card"
              >
                <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border px-5 py-3.5">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <Laptop className="size-4 shrink-0 text-brand-blue" />
                      <h3 className="text-ui-base font-semibold text-foreground">
                        {formatMsg(locale, 'settings.performance.roleDesktop')}
                      </h3>
                      <span className="rounded-full bg-brand-blue/12 px-2 py-0.5 text-ui-xs font-medium text-brand-blue">
                        {desktopMetrics.mode === 'paired'
                          ? formatMsg(locale, 'settings.performance.badgePairedClient')
                          : formatMsg(locale, 'settings.performance.badgeRemoteClient')}
                      </span>
                    </div>
                    <div className="mt-1 flex flex-wrap items-center gap-x-2.5 gap-y-0.5 text-ui-xs text-foreground-subtlest">
                      {desktopMetrics.metrics.hostname ? <span>{desktopMetrics.metrics.hostname}</span> : null}
                      <span>
                        {desktopMetrics.metrics.os}/{desktopMetrics.metrics.arch}
                      </span>
                      {desktopMetrics.version ? (
                        <span className="font-mono">{formatRunnerVersion(desktopMetrics.version)}</span>
                      ) : null}
                      <span className="font-mono">
                        {formatMsg(locale, 'settings.performance.metricPid', { pid: desktopMetrics.metrics.pid })}
                      </span>
                      <span>
                        {formatMsg(locale, 'settings.performance.metricUptime', {
                          duration: formatUptime(desktopMetrics.metrics.uptime_sec),
                        })}
                      </span>
                    </div>
                  </div>
                  <button
                    type="button"
                    data-testid="perf-gc-desktop-btn"
                    disabled={Boolean(gcBusyByKey.desktop)}
                    onClick={() =>
                      void triggerGC(
                        'desktop',
                        formatMsg(locale, 'settings.performance.roleDesktop'),
                        desktopMetrics.metrics?.go_heap_alloc_bytes ?? 0,
                        async () => (await hostBridge.triggerHostGC())?.metrics ?? null,
                      )
                    }
                    className="inline-flex h-7 items-center gap-1.5 rounded-lg border border-border bg-surface px-2.5 text-ui-xs font-medium text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground disabled:opacity-50"
                  >
                    <Sparkles className="size-3.5" />
                    <span>
                      {gcBusyByKey.desktop
                        ? formatMsg(locale, 'settings.performance.freeingMemory')
                        : formatMsg(locale, 'settings.performance.freeMemory')}
                    </span>
                  </button>
                </div>
                <MetricsDetailBody
                  locale={locale}
                  metrics={desktopMetrics.metrics}
                  history={historyByKey.desktop || []}
                />
              </div>
            ) : null}

            {/* Control Plane Server Card (or Unified Desktop & Embedded Server Card) */}
            <div
              data-testid="perf-server-card"
              className="overflow-hidden rounded-2xl border border-border bg-card"
            >
              <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border px-5 py-3.5">
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    {isAllInOne ? (
                      <Laptop className="size-4 shrink-0 text-brand-blue" />
                    ) : (
                      <Server className="size-4 shrink-0 text-brand-blue" />
                    )}
                    <h3 className="text-ui-base font-semibold text-foreground">
                      {isAllInOne
                        ? formatMsg(locale, 'settings.performance.roleAllInOne')
                        : formatMsg(locale, 'settings.performance.roleServer')}
                    </h3>
                    <span className="rounded-full bg-emerald-500/12 px-2 py-0.5 text-ui-xs font-medium text-emerald-600 dark:text-emerald-300">
                      {isAllInOne
                        ? formatMsg(locale, 'settings.performance.badgeAllInOne')
                        : formatMsg(locale, 'settings.performance.badgeStandalone')}
                    </span>
                  </div>
                  <div className="mt-1 flex flex-wrap items-center gap-x-2.5 gap-y-0.5 text-ui-xs text-foreground-subtlest">
                    {perf.server.metrics?.hostname ? <span>{perf.server.metrics.hostname}</span> : null}
                    {perf.server.metrics ? (
                      <span>
                        {perf.server.metrics.os}/{perf.server.metrics.arch}
                      </span>
                    ) : null}
                    {perf.server.version || perf.server.build_sha ? (
                      <span className="font-mono">
                        {formatRunnerVersion(perf.server.version, perf.server.build_sha)}
                      </span>
                    ) : null}
                    {perf.server.metrics ? (
                      <>
                        <span className="font-mono">
                          {formatMsg(locale, 'settings.performance.metricPid', { pid: perf.server.metrics.pid })}
                        </span>
                        <span>
                          {formatMsg(locale, 'settings.performance.metricUptime', {
                            duration: formatUptime(perf.server.metrics.uptime_sec),
                          })}
                        </span>
                      </>
                    ) : null}
                  </div>
                </div>
                <button
                  type="button"
                  data-testid="perf-gc-server-btn"
                  disabled={Boolean(gcBusyByKey.server)}
                  onClick={() =>
                    void triggerGC(
                      'server',
                      isAllInOne
                        ? formatMsg(locale, 'settings.performance.roleAllInOne')
                        : formatMsg(locale, 'settings.performance.roleServer'),
                      perf.server.metrics?.go_heap_alloc_bytes ?? 0,
                      async () => {
                        const res = await apiFetch<{ metrics?: ProcessMetricsSnapshot }>(
                          '/api/v1/system/performance/gc',
                          {
                            method: 'POST',
                            body: JSON.stringify({ target: 'server' }),
                          },
                        );
                        return res.metrics ?? null;
                      },
                    )
                  }
                  className="inline-flex h-7 items-center gap-1.5 rounded-lg border border-border bg-surface px-2.5 text-ui-xs font-medium text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground disabled:opacity-50"
                >
                  <Sparkles className="size-3.5" />
                  <span>
                    {gcBusyByKey.server
                      ? formatMsg(locale, 'settings.performance.freeingMemory')
                      : formatMsg(locale, 'settings.performance.freeMemory')}
                  </span>
                </button>
              </div>
              {perf.server.metrics ? (
                <MetricsDetailBody
                  locale={locale}
                  metrics={perf.server.metrics}
                  history={historyByKey.server || []}
                  workloadPills={
                    <>
                      <span className="rounded-md bg-tag px-2 py-0.5 text-ui-xs text-foreground-subtle">
                        {formatMsg(locale, 'settings.performance.workloadClients', {
                          count: perf.server.connected_clients,
                        })}
                      </span>
                      <span className="rounded-md bg-tag px-2 py-0.5 text-ui-xs text-foreground-subtle">
                        {formatMsg(locale, 'settings.performance.workloadRunners', {
                          online: perf.server.online_runners,
                          total: perf.server.total_runners,
                        })}
                      </span>
                      <span className="rounded-md bg-tag px-2 py-0.5 text-ui-xs text-foreground-subtle">
                        {formatMsg(locale, 'settings.performance.workloadSessions', {
                          count: perf.server.running_sessions,
                        })}
                      </span>
                      {perf.server.active_ptys > 0 ? (
                        <span className="rounded-md bg-tag px-2 py-0.5 text-ui-xs text-foreground-subtle">
                          {formatMsg(locale, 'settings.performance.workloadPtys', {
                            count: perf.server.active_ptys,
                          })}
                        </span>
                      ) : null}
                      {perf.server.active_browsers > 0 ? (
                        <span className="rounded-md bg-tag px-2 py-0.5 text-ui-xs text-foreground-subtle">
                          {formatMsg(locale, 'settings.performance.workloadBrowsers', {
                            count: perf.server.active_browsers,
                          })}
                        </span>
                      ) : null}
                    </>
                  }
                />
              ) : null}
            </div>
          </section>

          {/* Runners Section */}
          <section className="space-y-3">
            <div className="flex flex-wrap items-end justify-between gap-3">
              <SectionHeading
                title={formatMsg(locale, 'settings.performance.sectionRunners')}
                description={formatMsg(locale, 'settings.performance.sectionRunnersDesc')}
              />
              {runners.length > 0 ? (
                <div className="inline-flex items-center gap-0.5 rounded-lg border border-border bg-surface p-0.5">
                  {(
                    [
                      { id: 'all' as const, label: formatMsg(locale, 'settings.performance.filterAll', { count: runners.length }) },
                      { id: 'online' as const, label: formatMsg(locale, 'settings.performance.filterOnline', { count: onlineCount }) },
                      { id: 'offline' as const, label: formatMsg(locale, 'settings.performance.filterOffline', { count: offlineCount }) },
                    ] as const
                  ).map((tab) => (
                    <button
                      key={tab.id}
                      type="button"
                      data-testid={`perf-filter-${tab.id}`}
                      onClick={() => setRunnerFilter(tab.id)}
                      className={`h-7 rounded-md px-2.5 text-ui-xs transition-colors ${
                        runnerFilter === tab.id
                          ? 'bg-card font-medium text-foreground shadow-2xs'
                          : 'text-foreground-subtle hover:text-foreground'
                      }`}
                    >
                      {tab.label}
                    </button>
                  ))}
                </div>
              ) : null}
            </div>

            {runners.length === 0 ? (
              <div className="rounded-2xl border border-border bg-card px-5 py-8 text-center text-ui-sm text-foreground-subtlest">
                {formatMsg(locale, 'settings.performance.noRunners')}
              </div>
            ) : filteredRunners.length === 0 ? (
              <div className="rounded-2xl border border-border bg-card px-5 py-8 text-center text-ui-sm text-foreground-subtlest">
                {formatMsg(locale, 'settings.performance.noMatchingRunners')}
              </div>
            ) : (
              <div className="space-y-3">
                {filteredRunners.map((runner: RunnerPerformanceInfo) => {
                  const isOnline = runner.status === 'online';
                  const tint = getRunnerTint(
                    runner.id,
                    isOnline ? 'online' : 'offline',
                    runnerBadgeStyle,
                    runner.color,
                  );
                  const gcKey = `runner:${runner.id}`;
                  const canGC = isOnline && Boolean(runner.metrics) && !runner.unsupported;

                  return (
                    <div
                      key={runner.id}
                      data-testid={`perf-runner-card-${runner.id}`}
                      className={`overflow-hidden rounded-2xl border border-border bg-card ${
                        isOnline ? '' : 'opacity-75'
                      }`}
                    >
                      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border px-5 py-3.5">
                        <div className="min-w-0">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className={`inline-block size-2.5 shrink-0 rounded-full ${tint.swatch}`} />
                            <h3 className="truncate text-ui-base font-semibold text-foreground">
                              {runner.name || runner.id}
                            </h3>
                            <span
                              className={`rounded-full px-2 py-0.5 text-ui-xs font-medium ${
                                isOnline
                                  ? 'bg-emerald-500/12 text-emerald-600 dark:text-emerald-300'
                                  : 'bg-tag text-foreground-subtlest'
                              }`}
                            >
                              {isOnline
                                ? formatMsg(locale, 'settings.performance.badgeOnline')
                                : formatMsg(locale, 'settings.performance.badgeOffline')}
                            </span>
                            {runner.shared_process_with_server ? (
                              <span className="rounded-full bg-brand-blue/12 px-2 py-0.5 text-ui-xs font-medium text-brand-blue">
                                {formatMsg(locale, 'settings.performance.badgeSharedProcess')}
                              </span>
                            ) : null}
                            {runner.draining ? (
                              <span className="rounded-full bg-amber-500/15 px-2 py-0.5 text-ui-xs font-medium text-amber-600 dark:text-amber-300">
                                {formatMsg(locale, 'settings.performance.badgeDraining')}
                              </span>
                            ) : null}
                          </div>

                          <div className="mt-1 flex flex-wrap items-center gap-x-2.5 gap-y-0.5 text-ui-xs text-foreground-subtlest">
                            {runner.hostname ? <span>{runner.hostname}</span> : null}
                            {runner.os || runner.arch ? (
                              <span>
                                {runner.os}/{runner.arch}
                              </span>
                            ) : null}
                            {runner.version || runner.build_sha ? (
                              <span className="font-mono">
                                {formatRunnerVersion(runner.version, runner.build_sha)}
                              </span>
                            ) : null}
                            {isOnline && runner.latency_ms !== undefined ? (
                              <span className="inline-flex items-center gap-1 font-mono">
                                <Wifi className="size-3" />
                                {formatMsg(locale, 'settings.performance.metricLatency', {
                                  ms: runner.latency_ms,
                                })}
                              </span>
                            ) : null}
                            {runner.metrics ? (
                              <>
                                <span className="font-mono">
                                  {formatMsg(locale, 'settings.performance.metricPid', {
                                    pid: runner.metrics.pid,
                                  })}
                                </span>
                                <span>
                                  {formatMsg(locale, 'settings.performance.metricUptime', {
                                    duration: formatUptime(runner.metrics.uptime_sec),
                                  })}
                                </span>
                              </>
                            ) : null}
                          </div>
                        </div>

                        {canGC ? (
                          <button
                            type="button"
                            data-testid={`perf-gc-runner-${runner.id}`}
                            disabled={Boolean(gcBusyByKey[gcKey])}
                            onClick={() =>
                              void triggerGC(
                                gcKey,
                                runner.name || runner.id,
                                runner.metrics?.go_heap_alloc_bytes ?? 0,
                                async () => {
                                  const res = await apiFetch<{ metrics?: ProcessMetricsSnapshot }>(
                                    '/api/v1/system/performance/gc',
                                    {
                                      method: 'POST',
                                      body: JSON.stringify({
                                        target: 'runner',
                                        runner_id: runner.id,
                                      }),
                                    },
                                  );
                                  return res.metrics ?? null;
                                },
                              )
                            }
                            className="inline-flex h-7 items-center gap-1.5 rounded-lg border border-border bg-surface px-2.5 text-ui-xs font-medium text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground disabled:opacity-50"
                          >
                            <Sparkles className="size-3.5" />
                            <span>
                              {gcBusyByKey[gcKey]
                                ? formatMsg(locale, 'settings.performance.freeingMemory')
                                : formatMsg(locale, 'settings.performance.freeMemory')}
                            </span>
                          </button>
                        ) : null}
                      </div>

                      {/* Body by runner state */}
                      {isOnline && runner.metrics ? (
                        <MetricsDetailBody
                          locale={locale}
                          metrics={runner.metrics}
                          history={historyByKey[gcKey] || []}
                          sharedNotePid={runner.shared_process_with_server ? runner.metrics.pid : undefined}
                          workloadPills={
                            <>
                              <span className="rounded-md bg-tag px-2 py-0.5 text-ui-xs text-foreground-subtle">
                                {formatMsg(locale, 'settings.performance.workloadSessions', {
                                  count: runner.active_sessions,
                                })}
                              </span>
                              {runner.active_turns > 0 ? (
                                <span className="rounded-md bg-brand-blue/12 px-2 py-0.5 text-ui-xs font-medium text-brand-blue">
                                  {formatMsg(locale, 'settings.performance.workloadTurns', {
                                    count: runner.active_turns,
                                  })}
                                </span>
                              ) : null}
                              <span className="rounded-md bg-tag px-2 py-0.5 text-ui-xs text-foreground-subtle">
                                {formatMsg(locale, 'settings.performance.workloadPtys', {
                                  count: runner.active_ptys,
                                })}
                              </span>
                              {runner.active_browsers > 0 ? (
                                <span className="rounded-md bg-tag px-2 py-0.5 text-ui-xs text-foreground-subtle">
                                  {formatMsg(locale, 'settings.performance.workloadBrowsers', {
                                    count: runner.active_browsers,
                                  })}
                                </span>
                              ) : null}
                            </>
                          }
                        />
                      ) : isOnline && runner.unsupported ? (
                        <div className="flex flex-wrap items-center justify-between gap-2 px-5 py-3.5 text-ui-xs text-foreground-subtle">
                          <div className="flex items-center gap-2">
                            <Activity className="size-4 shrink-0 text-amber-500" />
                            <span>{formatMsg(locale, 'settings.performance.unsupportedNotice')}</span>
                          </div>
                          {runner.environment?.cpu_cores ? (
                            <span className="font-mono text-foreground-subtlest">
                              {runner.environment.memory_gb
                                ? formatMsg(locale, 'settings.performance.hardwareSpec', {
                                    cores: runner.environment.cpu_cores,
                                    memGb: runner.environment.memory_gb,
                                  })
                                : formatMsg(locale, 'settings.performance.hardwareCoresOnly', {
                                    cores: runner.environment.cpu_cores,
                                  })}
                            </span>
                          ) : null}
                        </div>
                      ) : isOnline && runner.error ? (
                        <div className="flex items-center gap-2 px-5 py-3.5 text-ui-xs text-amber-600 dark:text-amber-300">
                          <AlertTriangle className="size-4 shrink-0" />
                          <span>
                            {formatMsg(locale, 'settings.performance.errorNotice', { error: runner.error })}
                          </span>
                        </div>
                      ) : (
                        <div className="flex flex-wrap items-center justify-between gap-2 px-5 py-3.5 text-ui-xs text-foreground-subtlest">
                          <span>
                            {runner.last_seen_at
                              ? formatMsg(locale, 'settings.performance.offlineLastSeen', {
                                  time: formatRelativeTimeShort(runner.last_seen_at, locale),
                                })
                              : formatMsg(locale, 'settings.performance.offlineNever')}
                          </span>
                          {runner.environment?.cpu_cores ? (
                            <span className="font-mono">
                              {runner.environment.memory_gb
                                ? formatMsg(locale, 'settings.performance.hardwareSpec', {
                                    cores: runner.environment.cpu_cores,
                                    memGb: runner.environment.memory_gb,
                                  })
                                : formatMsg(locale, 'settings.performance.hardwareCoresOnly', {
                                    cores: runner.environment.cpu_cores,
                                  })}
                            </span>
                          ) : null}
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            )}
          </section>
        </>
      ) : null}
    </div>
  );
}
