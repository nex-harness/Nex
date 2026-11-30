export interface RunnerTint {
  key: string;
  swatch: string;
  idle: string;
  active: string;
  badge: string;
}

export const RUNNER_TINT_PALETTE: RunnerTint[] = [
  {
    key: 'sky',
    swatch: 'bg-sky-500/75',
    idle: 'bg-sky-500/[0.08] text-sky-800/90 ring-sky-500/20 hover:bg-sky-500/[0.14] dark:bg-sky-400/15 dark:text-sky-200 dark:ring-sky-400/30 dark:hover:bg-sky-400/22',
    active: 'bg-sky-500/[0.16] text-sky-950 ring-sky-500/45 shadow-[0_1px_2px_rgba(0,0,0,0.06)] dark:bg-sky-400/25 dark:text-sky-100 dark:ring-sky-400/55',
    badge: 'bg-sky-500/[0.10] text-sky-800/90 ring-1 ring-sky-500/20 dark:bg-sky-400/15 dark:text-sky-200 dark:ring-sky-400/30',
  },
  {
    key: 'violet',
    swatch: 'bg-violet-500/75',
    idle: 'bg-violet-500/[0.08] text-violet-800/90 ring-violet-500/20 hover:bg-violet-500/[0.14] dark:bg-violet-400/15 dark:text-violet-200 dark:ring-violet-400/30 dark:hover:bg-violet-400/22',
    active: 'bg-violet-500/[0.16] text-violet-950 ring-violet-500/45 shadow-[0_1px_2px_rgba(0,0,0,0.06)] dark:bg-violet-400/25 dark:text-violet-100 dark:ring-violet-400/55',
    badge: 'bg-violet-500/[0.10] text-violet-800/90 ring-1 ring-violet-500/20 dark:bg-violet-400/15 dark:text-violet-200 dark:ring-violet-400/30',
  },
  {
    key: 'teal',
    swatch: 'bg-teal-500/75',
    idle: 'bg-teal-500/[0.08] text-teal-800/90 ring-teal-500/20 hover:bg-teal-500/[0.14] dark:bg-teal-400/15 dark:text-teal-200 dark:ring-teal-400/30 dark:hover:bg-teal-400/22',
    active: 'bg-teal-500/[0.16] text-teal-950 ring-teal-500/45 shadow-[0_1px_2px_rgba(0,0,0,0.06)] dark:bg-teal-400/25 dark:text-teal-100 dark:ring-teal-400/55',
    badge: 'bg-teal-500/[0.10] text-teal-800/90 ring-1 ring-teal-500/20 dark:bg-teal-400/15 dark:text-teal-200 dark:ring-teal-400/30',
  },
  {
    key: 'amber',
    swatch: 'bg-amber-500/80',
    idle: 'bg-amber-500/[0.09] text-amber-900/90 ring-amber-500/20 hover:bg-amber-500/[0.15] dark:bg-amber-400/15 dark:text-amber-200 dark:ring-amber-400/30 dark:hover:bg-amber-400/22',
    active: 'bg-amber-500/[0.18] text-amber-950 ring-amber-500/45 shadow-[0_1px_2px_rgba(0,0,0,0.06)] dark:bg-amber-400/25 dark:text-amber-100 dark:ring-amber-400/55',
    badge: 'bg-amber-500/[0.11] text-amber-900/90 ring-1 ring-amber-500/20 dark:bg-amber-400/15 dark:text-amber-200 dark:ring-amber-400/30',
  },
  {
    key: 'rose',
    swatch: 'bg-rose-500/75',
    idle: 'bg-rose-500/[0.08] text-rose-800/90 ring-rose-500/20 hover:bg-rose-500/[0.14] dark:bg-rose-400/15 dark:text-rose-200 dark:ring-rose-400/30 dark:hover:bg-rose-400/22',
    active: 'bg-rose-500/[0.16] text-rose-950 ring-rose-500/45 shadow-[0_1px_2px_rgba(0,0,0,0.06)] dark:bg-rose-400/25 dark:text-rose-100 dark:ring-rose-400/55',
    badge: 'bg-rose-500/[0.10] text-rose-800/90 ring-1 ring-rose-500/20 dark:bg-rose-400/15 dark:text-rose-200 dark:ring-rose-400/30',
  },
  {
    key: 'indigo',
    swatch: 'bg-indigo-500/75',
    idle: 'bg-indigo-500/[0.08] text-indigo-800/90 ring-indigo-500/20 hover:bg-indigo-500/[0.14] dark:bg-indigo-400/15 dark:text-indigo-200 dark:ring-indigo-400/30 dark:hover:bg-indigo-400/22',
    active: 'bg-indigo-500/[0.16] text-indigo-950 ring-indigo-500/45 shadow-[0_1px_2px_rgba(0,0,0,0.06)] dark:bg-indigo-400/25 dark:text-indigo-100 dark:ring-indigo-400/55',
    badge: 'bg-indigo-500/[0.10] text-indigo-800/90 ring-1 ring-indigo-500/20 dark:bg-indigo-400/15 dark:text-indigo-200 dark:ring-indigo-400/30',
  },
  {
    key: 'emerald',
    swatch: 'bg-emerald-500/75',
    idle: 'bg-emerald-500/[0.08] text-emerald-800/90 ring-emerald-500/20 hover:bg-emerald-500/[0.14] dark:bg-emerald-400/15 dark:text-emerald-200 dark:ring-emerald-400/30 dark:hover:bg-emerald-400/22',
    active: 'bg-emerald-500/[0.16] text-emerald-950 ring-emerald-500/45 shadow-[0_1px_2px_rgba(0,0,0,0.06)] dark:bg-emerald-400/25 dark:text-emerald-100 dark:ring-emerald-400/55',
    badge: 'bg-emerald-500/[0.10] text-emerald-800/90 ring-1 ring-emerald-500/20 dark:bg-emerald-400/15 dark:text-emerald-200 dark:ring-emerald-400/30',
  },
  {
    key: 'orange',
    swatch: 'bg-orange-500/75',
    idle: 'bg-orange-500/[0.08] text-orange-800/90 ring-orange-500/20 hover:bg-orange-500/[0.14] dark:bg-orange-400/15 dark:text-orange-200 dark:ring-orange-400/30 dark:hover:bg-orange-400/22',
    active: 'bg-orange-500/[0.16] text-orange-950 ring-orange-500/45 shadow-[0_1px_2px_rgba(0,0,0,0.06)] dark:bg-orange-400/25 dark:text-orange-100 dark:ring-orange-400/55',
    badge: 'bg-orange-500/[0.10] text-orange-800/90 ring-1 ring-orange-500/20 dark:bg-orange-400/15 dark:text-orange-200 dark:ring-orange-400/30',
  },
];

export const NEUTRAL_RUNNER_TINT: RunnerTint = {
  key: 'neutral',
  swatch: 'bg-foreground-subtlest/60',
  idle: 'bg-background/45 text-foreground-subtle ring-border/60 hover:bg-background/80 hover:text-foreground dark:bg-surface dark:ring-border',
  active: 'bg-background text-foreground ring-border-hover shadow-[0_1px_2px_rgba(0,0,0,0.06)] dark:bg-card-selected dark:ring-border-hover',
  badge: 'bg-tag text-foreground-subtle ring-1 ring-border/40',
};

const OFFLINE_RUNNER_TINT: RunnerTint = {
  key: 'offline',
  swatch: 'bg-foreground-subtlest/40',
  idle: 'bg-background/40 text-foreground-subtlest ring-border/55 hover:bg-background/75 hover:text-foreground-subtle dark:bg-surface/60 dark:text-foreground-subtle dark:ring-border/70',
  active: 'bg-background text-foreground ring-border-hover shadow-[0_1px_2px_rgba(0,0,0,0.06)] dark:bg-card-selected dark:ring-border-hover',
  badge: 'bg-tag text-foreground-subtle ring-1 ring-border/40',
};

export function getRunnerTint(
  runnerId: string,
  status?: 'online' | 'offline',
  style: 'tinted' | 'neutral' = 'tinted',
  customColor?: string,
): RunnerTint {
  if (style === 'neutral') return NEUTRAL_RUNNER_TINT;
  if (status === 'offline') return OFFLINE_RUNNER_TINT;
  if (customColor) {
    const found = RUNNER_TINT_PALETTE.find((t) => t.key === customColor);
    if (found) return found;
  }
  let hash = 2166136261;
  for (let i = 0; i < runnerId.length; i++) {
    hash ^= runnerId.charCodeAt(i);
    hash = Math.imul(hash, 16777619);
  }
  return RUNNER_TINT_PALETTE[(hash >>> 0) % RUNNER_TINT_PALETTE.length];
}
