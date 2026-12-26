import { paintTheme, themesFor, type InterfaceTheme } from '../core/interfaceThemes';
import { isMacOSPlatform } from '../core/shortcuts';
import { formatMsg, formatRelativeTimeShort } from '../i18n/messages';
import {
  Activity,
  Archive,
  Blocks,
  Brain,
  CirclePlus,
  Cpu,
  Download,
  Folder,
  GitBranch,
  ListTodo,
  LoaderCircle,
  MessageSquare,
  Moon,
  PanelLeft,
  PanelRight,
  Search,
  Sparkles,
  SquareTerminal,
  Sun,
} from 'lucide-react';
import { type ReactNode, useEffect, useMemo, useRef, useState } from 'react';
import { getRunnerTint, type RunnerTint } from '../core/runnerColors';
import { useNexStore } from '../core/store';
import { SessionSearchHit } from '../core/types';

type PaletteFilter = 'all' | 'active' | 'worktree' | 'project';
type PaletteStatus = 'awaiting' | 'running' | 'error' | 'unread' | 'idle';

interface PaletteItem {
  preview?: InterfaceTheme;
  id: string;
  section: 'command' | 'session' | 'project';
  title: string;
  subtitle?: string;
  badge?: string;
  runnerName?: string;
  runnerTint?: RunnerTint;
  worktreeBranch?: string;
  timeLabel?: string;
  status?: PaletteStatus;
  shortcut?: string;
  keywords?: string;
  icon: typeof Search;
  onSelect: () => void | Promise<void>;
}

function leafName(p?: string): string {
  if (!p) return '';
  return p.split(/[\\/]/).filter(Boolean).pop() || p;
}

function highlightQuery(text: string, query: string): ReactNode {
  const trimmed = query.trim();
  if (!trimmed) return text;
  const tokens = trimmed
    .split(/\s+/)
    .filter(Boolean)
    .map((t) => t.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'));
  if (tokens.length === 0) return text;
  const re = new RegExp(`(${tokens.join('|')})`, 'gi');
  const parts = text.split(re);
  return parts.map((part, idx) =>
    idx % 2 === 1 ? (
      <mark key={idx} className="rounded bg-accent-soft px-0.5 font-semibold text-foreground">
        {part}
      </mark>
    ) : (
      part
    ),
  );
}

export function CommandPaletteModal() {
  const open = useNexStore((s) => s.quickSearchOpen);
  const setOpen = useNexStore((s) => s.setQuickSearchOpen);
  const locale = useNexStore((s) => s.locale);
  const activeSessionId = useNexStore((s) => s.activeSessionId);
  const selectedRunnerId = useNexStore((s) => s.selectedRunnerId);
  const selectedWorkspacePath = useNexStore((s) => s.selectedWorkspacePath);
  const sessions = useNexStore((s) => s.sessions);
  const streams = useNexStore((s) => s.streams);
  const unreadSessionIds = useNexStore((s) => s.unreadSessionIds);
  const worktrees = useNexStore((s) => s.worktrees);
  const runners = useNexStore((s) => s.runners);
  const permissionMode = useNexStore((s) => s.permissionMode);
  const preferences = useNexStore((s) => s.preferences);
  const runnerBadgeStyle = preferences.runner_badge_style || 'tinted';

  const startNewSession = useNexStore((s) => s.startNewSession);
  const selectSession = useNexStore((s) => s.selectSession);
  const searchSessions = useNexStore((s) => s.searchSessions);
  const exportSessionMarkdown = useNexStore((s) => s.exportSessionMarkdown);
  const setPermissionMode = useNexStore((s) => s.setPermissionMode);
  const toggleSidebar = useNexStore((s) => s.toggleSidebar);
  const toggleSidePane = useNexStore((s) => s.toggleSidePane);
  const toggleBottomPanel = useNexStore((s) => s.toggleBottomPanel);
  const updateThemeQuick = useNexStore((s) => s.updateThemeQuick);
  const openSettings = useNexStore((s) => s.openSettings);

  const [query, setQuery] = useState('');
  const [filter, setFilter] = useState<PaletteFilter>('all');
  const [hits, setHits] = useState<SessionSearchHit[]>([]);
  const [searching, setSearching] = useState(false);
  const [activeIdx, setActiveIdx] = useState(0);
  const inputRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    if (!open) {
      setQuery('');
      setFilter('all');
      setActiveIdx(0);
      return;
    }
    window.setTimeout(() => inputRef.current?.focus(), 0);
  }, [open]);

  const runnerById = useMemo(() => {
    const map = new Map<string, (typeof runners)[number]>();
    for (const r of runners) {
      map.set(r.id, r);
    }
    return map;
  }, [runners]);

  const worktreeById = useMemo(() => {
    const map = new Map<string, (typeof worktrees)[number]>();
    for (const w of worktrees) {
      if (w.status !== 'removed') map.set(w.id, w);
    }
    return map;
  }, [worktrees]);

  const getStatus = (sessionId: string, status: string): PaletteStatus => {
    const st = streams[sessionId];
    if (st?.pendingUIPrompt || st?.pendingApproval) return 'awaiting';
    if (st ? st.running : status === 'running') return 'running';
    if (status === 'error') return 'error';
    if (unreadSessionIds[sessionId]) return 'unread';
    return 'idle';
  };

  const activeCount = useMemo(() => {
    return sessions.reduce((acc, s) => {
      const st = getStatus(s.id, s.status);
      return acc + (st === 'awaiting' || st === 'running' || st === 'unread' ? 1 : 0);
    }, 0);
  }, [sessions, streams, unreadSessionIds]);

  const worktreeCount = useMemo(
    () => sessions.filter((s) => Boolean(s.worktree_id)).length,
    [sessions],
  );

  const currentProjectPath = useMemo(() => {
    const activeSess = sessions.find((s) => s.id === activeSessionId);
    return activeSess?.project_path || activeSess?.workspace_path || selectedWorkspacePath || '';
  }, [sessions, activeSessionId, selectedWorkspacePath]);

  const matchesFilter = (s: (typeof sessions)[number]): boolean => {
    if (filter === 'active') {
      const st = getStatus(s.id, s.status);
      return st === 'awaiting' || st === 'running' || st === 'unread';
    }
    if (filter === 'worktree') {
      return Boolean(s.worktree_id);
    }
    if (filter === 'project' && currentProjectPath) {
      const p = s.project_path || s.workspace_path || '';
      return p === currentProjectPath;
    }
    return true;
  };

  useEffect(() => {
    if (!open) return;
    let cancelled = false;
    const trimmed = query.trim();

    if (!trimmed) {
      const scoped = sessions.filter(matchesFilter);
      setHits(
        scoped.slice(0, 10).map((s) => ({
          session: s,
          match_type: 'title',
          snippet: s.workspace_path || '',
        })),
      );
      setSearching(false);
      return;
    }

    const tokens = trimmed.toLowerCase().split(/\s+/).filter(Boolean);
    const localHits: SessionSearchHit[] = sessions
      .filter((s) => {
        if (!matchesFilter(s)) return false;
        const rObj = runnerById.get(s.runner_id);
        const rName = rObj?.name || rObj?.hostname || '';
        const wtBranch = s.worktree_id ? worktreeById.get(s.worktree_id)?.branch_name || '' : '';
        const haystack = `${s.title} ${s.workspace_path || ''} ${s.project_path || ''} ${rName} ${s.runner_id} ${wtBranch}`.toLowerCase();
        return tokens.every((tok) => haystack.includes(tok));
      })
      .slice(0, 12)
      .map((s) => ({
        session: s,
        match_type: 'title',
        snippet: s.workspace_path || '',
      }));
    setHits(localHits);

    setSearching(true);
    const timer = window.setTimeout(async () => {
      try {
        const res = await searchSessions(trimmed);
        if (cancelled) return;
        const seen = new Set<string>();
        const merged: SessionSearchHit[] = [];
        for (const h of [...localHits, ...res]) {
          if (!h?.session?.id || seen.has(h.session.id)) continue;
          if (!matchesFilter(h.session)) continue;
          seen.add(h.session.id);
          merged.push(h);
        }
        setHits(merged);
      } finally {
        if (!cancelled) setSearching(false);
      }
    }, 120);

    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [open, query, filter, sessions, searchSessions, runnerById, worktreeById, currentProjectPath]);

  const projectItems = useMemo<PaletteItem[]>(() => {
    const q = query.trim().toLowerCase();
    if (!q || filter === 'active' || filter === 'worktree') return [];
    const map = new Map<string, { runnerId: string; path: string; name: string; latestAt: number }>();
    for (const s of sessions) {
      const p = s.project_path || s.workspace_path || '';
      if (!p) continue;
      const key = `${s.runner_id}::${p}`;
      const ts = s.last_active_at || s.updated_at || 0;
      const cur = map.get(key);
      if (!cur || ts > cur.latestAt) {
        map.set(key, { runnerId: s.runner_id, path: p, name: leafName(p), latestAt: ts });
      }
    }
    const tokens = q.split(/\s+/).filter(Boolean);
    return Array.from(map.entries())
      .filter(([, proj]) => {
        const rObj = runnerById.get(proj.runnerId);
        const rName = rObj?.name || rObj?.hostname || proj.runnerId;
        const haystack = `${proj.name} ${proj.path} ${rName}`.toLowerCase();
        return tokens.every((tok) => haystack.includes(tok));
      })
      .sort((a, b) => b[1].latestAt - a[1].latestAt)
      .slice(0, 4)
      .map(([key, proj]) => {
        const rObj = runnerById.get(proj.runnerId);
        const rName = rObj?.name || rObj?.hostname || proj.runnerId;
        const rTint = getRunnerTint(proj.runnerId, rObj?.status, runnerBadgeStyle, rObj?.color);
        return {
          id: `proj-${key}`,
          section: 'project' as const,
          title: proj.name,
          subtitle: formatMsg(locale, 'palette.openProjectNewTask', { project: proj.path }),
          runnerName: rName,
          runnerTint: rTint,
          icon: Folder,
          onSelect: () => {
            setOpen(false);
            startNewSession(proj.runnerId, proj.path);
          },
        };
      });
  }, [query, filter, sessions, runnerById, runnerBadgeStyle, locale, setOpen, startNewSession]);

  const commands = useMemo<PaletteItem[]>(() => {
    const closeAnd = (fn: () => void | Promise<void>) => () => {
      setOpen(false);
      void fn();
    };
    const nextTheme = preferences.theme === 'dark' ? 'light' : 'dark';
    const items: PaletteItem[] = [
      {
        id: 'cmd-new-task',
        section: 'command',
        title: formatMsg(locale, 'sidebar.newTask'),
        subtitle: formatMsg(locale, 'palette.startAFreshConversationDraft'),
        shortcut: isMacOSPlatform() ? '⌘N' : undefined,
        keywords: 'new task session chat 新建 任务 对话',
        icon: CirclePlus,
        onSelect: closeAnd(() => startNewSession()),
      },
      {
        id: 'cmd-plan-mode',
        section: 'command',
        title:
          permissionMode === 'plan'
            ? formatMsg(locale, 'palette.exitPlanModeSwitchTo')
            : formatMsg(locale, 'palette.switchToPlanMode'),
        subtitle: formatMsg(locale, 'palette.readOnlyPlanningApprovalFlow'),
        badge: permissionMode === 'plan' ? 'ON' : 'Plan',
        keywords: 'plan mode architecture 计划 规划 模式',
        icon: ListTodo,
        onSelect: closeAnd(() => setPermissionMode(permissionMode === 'plan' ? 'full_access' : 'plan')),
      },
    ];

    if (activeSessionId) {
      items.push({
        id: 'cmd-export-md',
        section: 'command',
        title: formatMsg(locale, 'palette.exportCurrentConversationAsMarkdown'),
        subtitle: formatMsg(locale, 'palette.downloadTranscriptIncludingThinkingTool'),
        badge: '.md',
        keywords: 'export markdown download transcript 导出 下载 记录',
        icon: Download,
        onSelect: closeAnd(() => {
          void exportSessionMarkdown(activeSessionId);
        }),
      });
    }

    items.push(
      {
        id: 'cmd-toggle-sidebar',
        section: 'command',
        title: formatMsg(locale, 'palette.toggleLeftSidebar'),
        keywords: 'sidebar left panel 侧边栏 任务栏',
        icon: PanelLeft,
        onSelect: closeAnd(() => toggleSidebar()),
      },
      {
        id: 'cmd-toggle-sidepane',
        section: 'command',
        title: formatMsg(locale, 'palette.toggleRightWorkbenchPanel'),
        keywords: 'workbench right side pane files git review 右侧 工作台',
        icon: PanelRight,
        onSelect: closeAnd(() => toggleSidePane()),
      },
      {
        id: 'cmd-toggle-terminal',
        section: 'command',
        title: formatMsg(locale, 'palette.toggleBottomTerminal'),
        keywords: 'terminal pty shell bash 终端',
        icon: SquareTerminal,
        onSelect: closeAnd(() => toggleBottomPanel()),
      },
      {
        id: 'cmd-toggle-theme',
        section: 'command',
        title:
          nextTheme === 'dark'
            ? formatMsg(locale, 'palette.switchToDarkTheme')
            : formatMsg(locale, 'palette.switchToLightTheme'),
        keywords: 'theme dark light appearance 主题 深色 浅色 外观',
        icon: nextTheme === 'dark' ? Moon : Sun,
        onSelect: closeAnd(() => updateThemeQuick(nextTheme)),
      },
      {
        id: 'cmd-settings-memories',
        section: 'command',
        title: formatMsg(locale, 'palette.openLongTermMemory'),
        keywords: 'memory memories preferences facts 长期记忆 记忆 偏好',
        icon: Brain,
        onSelect: closeAnd(() => openSettings('memories')),
      },
      {
        id: 'cmd-settings-providers',
        section: 'command',
        title: formatMsg(locale, 'palette.openProvidersModelsSettings'),
        keywords: 'providers models api key 模型 供应商 设置',
        icon: Cpu,
        onSelect: closeAnd(() => openSettings('providers')),
      },
      {
        id: 'cmd-settings-skills',
        section: 'command',
        title: formatMsg(locale, 'palette.openSkillsSettings'),
        keywords: 'skills prompt 技能',
        icon: Sparkles,
        onSelect: closeAnd(() => openSettings('skills')),
      },
      {
        id: 'cmd-settings-plugins',
        section: 'command',
        title: formatMsg(locale, 'palette.openPluginsSettings'),
        keywords: 'plugins extensions 插件 扩展',
        icon: Blocks,
        onSelect: closeAnd(() => openSettings('plugins')),
      },
      {
        id: 'cmd-settings-archives',
        section: 'command',
        title: formatMsg(locale, 'palette.openArchivedSessions'),
        keywords: 'archive history 归档 历史',
        icon: Archive,
        onSelect: closeAnd(() => openSettings('archives')),
      },
    );

    for (const theme of themesFor(preferences)) {
      items.push({
        id: `cmd-skin-${theme.id}`, section: 'command', icon: Search, preview: theme,
        title: `${formatMsg(locale, 'skins.title')} · ${theme.name}`,
        keywords: `theme ${theme.name} ${theme.id}`,
        onSelect: closeAnd(() => useNexStore.getState().updateSkin(theme.id)),
      });
    }
    if (filter !== 'all') return [];
    const q = query.trim().toLowerCase();
    if (!q) return items.slice(0, 6);
    return items.filter(
      (it) =>
        it.title.toLowerCase().includes(q) ||
        (it.subtitle || '').toLowerCase().includes(q) ||
        (it.keywords || '').toLowerCase().includes(q),
    );
  }, [
    activeSessionId,
    exportSessionMarkdown,
    filter,
    locale,
    openSettings,
    permissionMode,
    preferences,
    query,
    setOpen,
    setPermissionMode,
    startNewSession,
    toggleBottomPanel,
    toggleSidePane,
    toggleSidebar,
    updateThemeQuick,
  ]);

  const sessionItems = useMemo<PaletteItem[]>(() => {
    return hits.map((hit) => {
      const rObj = runnerById.get(hit.session.runner_id);
      const rName = rObj?.name || rObj?.hostname || hit.session.runner_id;
      const rTint = getRunnerTint(hit.session.runner_id, rObj?.status, runnerBadgeStyle, rObj?.color);
      const wsLeaf = leafName(hit.session.project_path || hit.session.workspace_path);
      const wt = hit.session.worktree_id ? worktreeById.get(hit.session.worktree_id) : undefined;
      const status = getStatus(hit.session.id, hit.session.status);
      return {
        id: `sess-${hit.session.id}`,
        section: 'session',
        title: hit.session.title || hit.session.id,
        subtitle: hit.match_type === 'message' && hit.snippet ? hit.snippet : wsLeaf,
        badge: hit.match_type === 'message' ? formatMsg(locale, 'palette.messageMatch') : undefined,
        runnerName: rName,
        runnerTint: rTint,
        worktreeBranch: wt?.branch_name || undefined,
        timeLabel: formatRelativeTimeShort(hit.session.last_active_at || hit.session.updated_at, locale),
        status,
        icon: MessageSquare,
        onSelect: () => {
          setOpen(false);
          void selectSession(hit.session.id);
        },
      };
    });
  }, [hits, locale, runnerById, runnerBadgeStyle, worktreeById, streams, unreadSessionIds, selectSession, setOpen]);

  const flatItems = useMemo(
    () => [...sessionItems, ...projectItems, ...commands],
    [sessionItems, projectItems, commands],
  );

  const preview = open ? flatItems[activeIdx]?.preview : undefined;
  useEffect(() => {
    if (!preview) return;
    paintTheme(preferences, preview);
    return () => paintTheme(useNexStore.getState().preferences);
  }, [preferences, preview]);

  useEffect(() => {
    setActiveIdx(0);
  }, [query, filter, flatItems.length]);

  if (!open) return null;

  const filterChips: Array<{ id: PaletteFilter; label: string; count?: number; show: boolean }> = [
    { id: 'all', label: formatMsg(locale, 'palette.filterAll'), show: true },
    { id: 'active', label: formatMsg(locale, 'palette.filterActive'), count: activeCount, show: true },
    { id: 'worktree', label: formatMsg(locale, 'palette.filterWorktree'), count: worktreeCount, show: worktreeCount > 0 },
    {
      id: 'project',
      label: currentProjectPath ? leafName(currentProjectPath) : formatMsg(locale, 'palette.filterCurrentProject'),
      show: Boolean(currentProjectPath && selectedRunnerId),
    },
  ];

  const renderStatusLeading = (item: PaletteItem) => {
    if (item.status === 'running') {
      return (
        <span className="mt-1 nex-running-dots shrink-0 text-accent">
          <span />
          <span />
          <span />
          <span />
        </span>
      );
    }
    if (item.status === 'awaiting') {
      return <span className="mt-1.5 size-2 shrink-0 animate-pulse rounded-full bg-amber-500 ring-2 ring-amber-500/25" />;
    }
    if (item.status === 'unread') {
      return <span className="mt-1.5 size-2 shrink-0 rounded-full bg-accent ring-2 ring-accent/20" />;
    }
    if (item.status === 'error') {
      return <span className="mt-1.5 size-2 shrink-0 rounded-full bg-destructive" />;
    }
    const Icon = item.icon;
    return <Icon className="mt-0.5 size-4 shrink-0 text-foreground-subtle" />;
  };

  return (
    <div
      data-testid="command-palette-backdrop"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) setOpen(false);
      }}
      className="fixed inset-0 z-50 flex items-start justify-center bg-black/35 px-4 pt-[11vh] backdrop-blur-[2px]"
    >
      <div
        data-testid="command-palette-modal"
        role="dialog"
        aria-modal="true"
        aria-label={formatMsg(locale, 'palette.commandPalette')}
        className="nex-dialog-content w-full max-w-[600px] overflow-hidden rounded-2xl border border-border bg-popover text-foreground shadow-2xl"
      >
        {/* Search bar */}
        <div className="flex items-center gap-2.5 border-b border-border px-3.5 py-3">
          {searching ? (
            <LoaderCircle className="size-4 shrink-0 animate-spin text-accent" />
          ) : (
            <Search className="size-4 shrink-0 text-accent/80" />
          )}
          <input
            ref={inputRef}
            data-testid="command-palette-input"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Escape') {
                e.preventDefault();
                setOpen(false);
              } else if (e.key === 'ArrowDown' || (e.ctrlKey && !e.metaKey && e.key.toLowerCase() === 'n')) {
                e.preventDefault();
                if (flatItems.length > 0) setActiveIdx((i) => (i + 1) % flatItems.length);
              } else if (e.key === 'ArrowUp' || (e.ctrlKey && !e.metaKey && e.key.toLowerCase() === 'p')) {
                e.preventDefault();
                if (flatItems.length > 0) setActiveIdx((i) => (i - 1 + flatItems.length) % flatItems.length);
              } else if (e.key === 'Enter') {
                e.preventDefault();
                const chosen = flatItems[activeIdx];
                if (chosen) void chosen.onSelect();
              }
            }}
            placeholder={formatMsg(locale, 'palette.searchConversationsMessageContentOr')}
            className="min-w-0 flex-1 bg-transparent text-ui-base text-foreground outline-none enabled:placeholder:text-nex-helper"
          />
          <kbd className="rounded-md border border-border bg-surface px-1.5 py-0.5 font-mono text-[10px] text-foreground-subtlest">
            Esc
          </kbd>
        </div>

        {/* Multi-dimensional filter chips */}
        <div
          data-testid="command-palette-filters"
          className="flex flex-wrap items-center gap-1.5 border-b border-border/70 bg-surface/40 px-3.5 py-2"
        >
          {filterChips
            .filter((c) => c.show)
            .map((chip) => {
              const selected = filter === chip.id;
              return (
                <button
                  key={chip.id}
                  type="button"
                  data-testid={`palette-filter-${chip.id}`}
                  onClick={() => setFilter(chip.id)}
                  className={`inline-flex h-6 items-center gap-1 rounded-full px-2.5 text-[11px] font-medium transition-colors ${
                    selected
                      ? 'bg-accent text-accent-foreground shadow-2xs'
                      : 'border border-border bg-card text-foreground-subtle hover:border-border-hover hover:text-foreground'
                  }`}
                >
                  {chip.id === 'active' && <Activity className="size-3" />}
                  {chip.id === 'worktree' && <GitBranch className="size-3" />}
                  {chip.id === 'project' && <Folder className="size-3" />}
                  <span className="max-w-[120px] truncate">{chip.label}</span>
                  {typeof chip.count === 'number' && chip.count > 0 && (
                    <span
                      className={`rounded-full px-1 text-[10px] tabular-nums ${
                        selected ? 'bg-white/20 text-accent-foreground' : 'bg-surface text-foreground-subtlest'
                      }`}
                    >
                      {chip.count}
                    </span>
                  )}
                </button>
              );
            })}
        </div>

        {/* Results list */}
        <div className="max-h-[58vh] overflow-y-auto p-1.5">
          {flatItems.length === 0 ? (
            <div className="px-3 py-8 text-center text-ui-sm text-foreground-subtlest">
              {formatMsg(locale, 'palette.noMatchingConversationsOrCommands')}
            </div>
          ) : (
            <>
              {sessionItems.length > 0 && (
                <div className="mb-1.5">
                  <div className="px-2.5 py-1 text-[11px] font-medium text-foreground-subtlest">
                    {query.trim()
                      ? formatMsg(locale, 'palette.matchingConversations')
                      : formatMsg(locale, 'palette.recentConversations')}
                  </div>
                  {sessionItems.map((item, idx) => {
                    const active = idx === activeIdx;
                    return (
                      <button
                        key={item.id}
                        type="button"
                        data-testid={`palette-item-${item.id}`}
                        onMouseEnter={() => setActiveIdx(idx)}
                        onClick={() => void item.onSelect()}
                        className={`flex w-full items-start gap-2.5 rounded-xl px-2.5 py-2 text-left transition-colors ${
                          active ? 'bg-accent-soft/80 text-foreground' : 'text-foreground hover:bg-menu-hover/70'
                        }`}
                      >
                        {renderStatusLeading(item)}
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center gap-1.5">
                            <span className="min-w-0 flex-1 truncate text-ui-sm font-medium">
                              {highlightQuery(item.title, query)}
                            </span>
                            {item.status === 'awaiting' && (
                              <span className="shrink-0 rounded bg-warning-surface px-1.5 py-px text-[10px] font-medium text-warning-surface-fg">
                                {formatMsg(locale, 'sidebar.statusAwaiting')}
                              </span>
                            )}
                            {item.badge && (
                              <span className="shrink-0 rounded-full bg-accent-soft px-1.5 py-px text-[10px] font-medium text-accent">
                                {item.badge}
                              </span>
                            )}
                            {item.timeLabel && (
                              <span className="shrink-0 text-[11px] tabular-nums text-foreground-subtlest">
                                {item.timeLabel}
                              </span>
                            )}
                          </div>
                          <div className="mt-1 flex items-center gap-1.5 text-ui-xs text-foreground-subtlest">
                            {item.runnerName && item.runnerTint && (
                              <span
                                className={`inline-flex max-w-[90px] shrink-0 items-center rounded px-1.5 py-px text-[10px] font-medium leading-tight ${item.runnerTint.badge}`}
                              >
                                <span className="truncate">{item.runnerName}</span>
                              </span>
                            )}
                            {item.worktreeBranch && (
                              <span className="inline-flex max-w-[110px] shrink-0 items-center gap-0.5 rounded bg-violet-500/10 px-1 py-px font-mono text-[10px] text-violet-700 dark:bg-violet-400/15 dark:text-violet-300">
                                <GitBranch className="size-2.5 shrink-0" />
                                <span className="truncate">{item.worktreeBranch}</span>
                              </span>
                            )}
                            {item.subtitle && (
                              <span className="min-w-0 truncate">{highlightQuery(item.subtitle, query)}</span>
                            )}
                          </div>
                        </div>
                      </button>
                    );
                  })}
                </div>
              )}

              {projectItems.length > 0 && (
                <div className="mb-1.5">
                  <div className="px-2.5 py-1 text-[11px] font-medium text-foreground-subtlest">
                    {formatMsg(locale, 'palette.matchingProjects')}
                  </div>
                  {projectItems.map((item, idx) => {
                    const flatIdx = sessionItems.length + idx;
                    const active = flatIdx === activeIdx;
                    return (
                      <button
                        key={item.id}
                        type="button"
                        data-testid={`palette-item-${item.id}`}
                        onMouseEnter={() => setActiveIdx(flatIdx)}
                        onClick={() => void item.onSelect()}
                        className={`flex w-full items-center gap-2.5 rounded-xl px-2.5 py-2 text-left transition-colors ${
                          active ? 'bg-accent-soft/80 text-foreground' : 'text-foreground hover:bg-menu-hover/70'
                        }`}
                      >
                        <Folder className="size-4 shrink-0 text-accent/80" />
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center gap-1.5">
                            <span className="truncate text-ui-sm font-medium">
                              {highlightQuery(item.title, query)}
                            </span>
                            {item.runnerName && item.runnerTint && (
                              <span
                                className={`shrink-0 rounded px-1.5 py-px text-[10px] font-medium leading-tight ${item.runnerTint.badge}`}
                              >
                                {item.runnerName}
                              </span>
                            )}
                          </div>
                          {item.subtitle && (
                            <div className="mt-0.5 truncate text-ui-xs text-foreground-subtlest">{item.subtitle}</div>
                          )}
                        </div>
                      </button>
                    );
                  })}
                </div>
              )}

              {commands.length > 0 && (
                <div>
                  <div className="px-2.5 py-1 text-[11px] font-medium text-foreground-subtlest">
                    {formatMsg(locale, 'palette.commands')}
                  </div>
                  {commands.map((item, idx) => {
                    const flatIdx = sessionItems.length + projectItems.length + idx;
                    const Icon = item.icon;
                    const active = flatIdx === activeIdx;
                    return (
                      <button
                        key={item.id}
                        type="button"
                        data-testid={`palette-item-${item.id}`}
                        onMouseEnter={() => setActiveIdx(flatIdx)}
                        onClick={() => void item.onSelect()}
                        className={`flex w-full items-center justify-between gap-2.5 rounded-xl px-2.5 py-2 text-left transition-colors ${
                          active ? 'bg-accent-soft/80 text-foreground' : 'text-foreground hover:bg-menu-hover/70'
                        }`}
                      >
                        <div className="flex min-w-0 items-center gap-2.5">
                          <Icon className="size-4 shrink-0 text-foreground-subtle" />
                          <div className="min-w-0">
                            <div className="truncate text-ui-sm font-medium">{item.title}</div>
                            {item.subtitle && (
                              <div className="truncate text-ui-xs text-foreground-subtlest">{item.subtitle}</div>
                            )}
                          </div>
                        </div>
                        <div className="flex shrink-0 items-center gap-1.5">
                          {item.badge && (
                            <span className="rounded bg-surface px-1.5 py-0.5 font-mono text-[10px] text-foreground-subtle">
                              {item.badge}
                            </span>
                          )}
                          {item.shortcut && (
                            <kbd className="inline-flex items-center gap-1 rounded border border-border bg-surface px-1.5 py-0.5 font-mono text-[10px] text-foreground-subtlest">
                              {item.shortcut.startsWith('⌘') && item.shortcut.length > 1 ? (
                                <>
                                  <span>⌘</span>
                                  <span>{item.shortcut.slice(1).trim()}</span>
                                </>
                              ) : (
                                item.shortcut
                              )}
                            </kbd>
                          )}
                        </div>
                      </button>
                    );
                  })}
                </div>
              )}
            </>
          )}
        </div>

        {/* Footer hints */}
        <div className="flex items-center justify-between border-t border-border bg-surface/40 px-3.5 py-1.5 text-[11px] text-foreground-subtlest">
          <span>{formatMsg(locale, 'palette.fullTextSearchAcrossTitles')}</span>
          <span className="font-mono">↑↓ · Enter · Esc</span>
        </div>
      </div>
    </div>
  );
}
