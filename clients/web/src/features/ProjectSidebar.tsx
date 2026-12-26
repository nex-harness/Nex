import { isMacOSPlatform } from '../core/shortcuts';
import {
  Activity,
  Archive,
  ArrowLeft,
  ArrowRight,
  Bot,
  Check,
  ChevronDown,
  ChevronRight,
  CirclePlus,
  CloudOff,
  ExternalLink,
  FileInput,
  Folder,
  FolderOpen,
  GitBranch,
  ListTodo,
  MessageSquare,
  PanelLeftClose,
  Pencil,
  Pin,
  PinOff,
  Plus,
  Search,
  X,
  Zap,
} from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { apiFetch } from '../core/protocol';
import { getRunnerTint } from '../core/runnerColors';
import { useNexStore } from '../core/store';
import { SessionRecord, TeamMailRecord, TeamTaskRecord } from '../core/types';
import { formatMsg, formatRelativeTimeShort } from '../i18n/messages';
import { ModeRail } from './ModeRail';
import { SessionImportModal } from './SessionImportModal';
import { WorktreeDrillDown } from './WorktreeDrillDown';

function projectLeaf(workspacePath: string, fallback: string): string {
  return workspacePath.split(/[\\/]/).filter(Boolean).pop() || fallback;
}

function sessionRowStyle(active: boolean, indicator: SessionIndicatorState) {
  const titleWeight = active
    ? 'font-semibold dark:font-medium'
    : indicator === 'idle' ? 'font-[450] dark:font-normal' : '';
  const rowSurfaceClass = active
    ? 'bg-accent/[0.12] text-foreground dark:bg-accent-soft dark:font-medium'
    : indicator === 'awaiting'
      ? 'bg-warning-surface/55 text-foreground hover:bg-warning-surface/80'
      : indicator === 'running'
        ? 'bg-brand-blue/[0.05] text-foreground hover:bg-brand-blue/[0.10] dark:bg-brand-blue/[0.10] dark:hover:bg-brand-blue/[0.15]'
        : indicator === 'unread'
          ? 'font-medium text-foreground hover:bg-hover'
          : 'text-foreground-subtle hover:bg-hover hover:text-foreground';
  return { rowSurfaceClass, titleWeight };
}

const TASKS_PER_PROJECT = 4;
const TASKS_LOAD_MORE_STEP = 10;
const SIDEBAR_GROUP_MODE_KEY = 'nex.sidebar.group_mode.v1';

function readPersistedGroupMode(): 'project' | 'recent' {
  try {
    if (typeof window !== 'undefined' && window.localStorage) {
      const v = window.localStorage.getItem(SIDEBAR_GROUP_MODE_KEY);
      if (v === 'recent' || v === 'project') return v;
    }
  } catch {
    // ignore storage errors
  }
  return 'project';
}

function persistGroupMode(mode: 'project' | 'recent') {
  try {
    if (typeof window !== 'undefined' && window.localStorage) {
      window.localStorage.setItem(SIDEBAR_GROUP_MODE_KEY, mode);
    }
  } catch {
    // ignore storage errors
  }
}

interface ProjectGroup {
  key: string;
  runnerId: string;
  runnerName: string;
  runnerStatus?: 'online' | 'offline';
  workspacePath: string;
  name: string;
  latestAt: number;
  sessions: SessionRecord[];
}

interface RunnerTab {
  id: string;
  name: string;
  status: 'online' | 'offline';
  hasAttention: boolean;
  attentionCount: number;
}

function runnerShortLabel(name: string): string {
  const trimmed = name.trim();
  if (!trimmed) return '?';
  if (trimmed.length <= 4) return trimmed;
  // Prefer uppercase/digit tokens or first 3 chars
  const compact = trimmed.replace(/[^a-zA-Z0-9\u4e00-\u9fa5]/g, '');
  if (compact.length <= 4) return compact || trimmed.slice(0, 3);
  return compact.slice(0, 3);
}

type SessionIndicatorState = 'awaiting' | 'running' | 'error' | 'unread' | 'idle';

function useSessionIndicator(sessionId: string, status: string): SessionIndicatorState {
  return useNexStore((s) => {
    const st = s.streams[sessionId];
    if (st?.pendingUIPrompt || st?.pendingApproval) return 'awaiting';
    if (st ? st.running : status === 'running') return 'running';
    if (status === 'error') return 'error';
    if (s.unreadSessionIds[sessionId]) return 'unread';
    return 'idle';
  });
}

function SessionStatusDot({
  sessionId,
  status,
  className = '',
}: {
  sessionId: string;
  status: string;
  className?: string;
}) {
  const indicator = useSessionIndicator(sessionId, status);
  if (indicator === 'idle') return null;

  if (indicator === 'running') {
    return (
      <span
        data-testid={`session-status-dot-${sessionId}`}
        data-status="running"
        className={`nex-running-dots shrink-0 text-brand-blue ${className}`.trim()}
      >
        <span />
        <span />
        <span />
        <span />
      </span>
    );
  }

  const toneClass =
    indicator === 'awaiting'
      ? 'animate-pulse bg-amber-500 ring-2 ring-amber-500/25'
      : indicator === 'unread'
        ? 'bg-brand-blue ring-2 ring-brand-blue/20'
        : 'bg-destructive ring-2 ring-destructive/20';

  return (
    <span
      data-testid={`session-status-dot-${sessionId}`}
      data-status={indicator}
      className={`size-2 shrink-0 rounded-full ${toneClass} ${className}`.trim()}
    />
  );
}

function PinnedLeadingSlot({ sessionId, status }: { sessionId: string; status: string }) {
  const indicator = useSessionIndicator(sessionId, status);
  if (indicator === 'idle') {
    return <Pin className="size-3.5 text-accent/80" />;
  }
  return <SessionStatusDot sessionId={sessionId} status={status} />;
}

export function ProjectSidebar({ railOnly = false }: { railOnly?: boolean } = {}) {
  const locale = useNexStore((s) => s.locale);
  const runnerBadgeStyle = useNexStore((s) => s.preferences.runner_badge_style || 'tinted');
  const runnerOrder = useNexStore((s) => s.preferences.runner_order);
  const pinnedRunnerIds = useNexStore((s) => s.preferences.pinned_runner_ids);
  const pinnedProjectKeys = useNexStore((s) => s.preferences.pinned_projects);
  const [draggingRunnerId, setDraggingRunnerId] = useState<string | null>(null);
  const [dragOverRunnerId, setDragOverRunnerId] = useState<string | null>(null);
  const [runnerMoreOpen, setRunnerMoreOpen] = useState(false);
  const [runnerMoreQuery, setRunnerMoreQuery] = useState('');
  const runnerMoreRef = useRef<HTMLDivElement | null>(null);
  const mainView = useNexStore((s) => s.mainView);
  const runners = useNexStore((s) => s.runners);
  const sessions = useNexStore((s) => s.sessions);
  const childSessionsByParent = useNexStore((s) => s.childSessionsByParent);
  const streams = useNexStore((s) => s.streams);
  const unreadSessionIds = useNexStore((s) => s.unreadSessionIds);
  const activeSessionId = useNexStore((s) => s.activeSessionId);
  const pinnedSessionIds = useNexStore((s) => s.pinnedSessionIds);
  const startNewSession = useNexStore((s) => s.startNewSession);
  const selectSession = useNexStore((s) => s.selectSession);
  const renameSession = useNexStore((s) => s.renameSession);
  const detachSession = useNexStore((s) => s.detachSession);
  const archiveSession = useNexStore((s) => s.archiveSession);
  const togglePinSession = useNexStore((s) => s.togglePinSession);
  const toggleSidebar = useNexStore((s) => s.toggleSidebar);
  const setQuickSearchOpen = useNexStore((s) => s.setQuickSearchOpen);
  const selectedRunnerId = useNexStore((s) => s.selectedRunnerId);
  const refreshInitialData = useNexStore((s) => s.refreshInitialData);
  const [importModalOpen, setImportModalOpen] = useState(false);

  const maybeCollapseOnMobile = () => {
    if (typeof window !== 'undefined' && window.innerWidth < 768 && useNexStore.getState().sidebarVisible) {
      toggleSidebar();
    }
  };
  const handleSelectSession = (id: string) => {
    void selectSession(id);
    maybeCollapseOnMobile();
  };
  const handleStartNewSession = (runnerId?: string, workspacePath?: string) => {
    startNewSession(runnerId, workspacePath);
    maybeCollapseOnMobile();
  };

  const [search, setSearch] = useState('');
  const [searchOpen, setSearchOpen] = useState(false);
  const worktrees = useNexStore((s) => s.worktrees);
  const [wtDrillProject, setWtDrillProject] = useState<{ runnerId: string; repoRootPath: string; name: string } | null>(null);
  const [selectedRunnerFilter, setSelectedRunnerFilter] = useState<string>('all');
  const [groupMode, setGroupMode] = useState<'project' | 'recent'>(() => readPersistedGroupMode());
  const [visibleCountByGroup, setVisibleCountByGroup] = useState<Record<string, number>>({});
  const [groupOpenOverrides, setGroupOpenOverrides] = useState<Record<string, boolean>>({});
  const [editingId, setEditingId] = useState<string | null>(null);
  const [editingTitle, setEditingTitle] = useState('');
  const [drillDownParentId, setDrillDownParentId] = useState<string | null>(null);
  const [teamBoardOpen, setTeamBoardOpen] = useState(false);
  const [teamDetail, setTeamDetail] = useState<{
    tasks: TeamTaskRecord[];
    messages: TeamMailRecord[];
  }>({ tasks: [], messages: [] });

  useEffect(() => {
    if (!drillDownParentId) return;
    let cancelled = false;
    apiFetch<{ children?: SessionRecord[]; tasks?: TeamTaskRecord[]; messages?: TeamMailRecord[] }>(
      `/api/v1/sessions/${encodeURIComponent(drillDownParentId)}/teamwork`,
    )
      .then((res) => {
        if (!cancelled && res) {
          setTeamDetail({
            tasks: res.tasks || [],
            messages: res.messages || [],
          });
        }
      })
      .catch(() => {
        // fallback gracefully when mocked/offline
      });
    return () => {
      cancelled = true;
    };
  }, [drillDownParentId, childSessionsByParent]);

  const switchGroupMode = (mode: 'project' | 'recent') => {
    setGroupMode(mode);
    persistGroupMode(mode);
  };

  const runnerById = useMemo(() => {
    const map = new Map<string, { name: string; status: 'online' | 'offline'; color?: string }>();
    for (const r of runners) {
      map.set(r.id, { name: r.name || r.hostname || r.id, status: r.status, color: r.color });
    }
    return map;
  }, [runners]);

  const isHiddenCronSession = (s: SessionRecord): boolean => {
    const st = streams[s.id];
    const running = st ? st.running : s.status === 'running';
    return s.id.startsWith('sess_cron_') && s.id !== activeSessionId && !running;
  };

  const isSessionAttention = (s: SessionRecord): boolean => {
    if (isHiddenCronSession(s)) return false;
    const st = streams[s.id];
    if (st?.pendingUIPrompt || st?.pendingApproval) return true;
    if (st ? st.running : s.status === 'running') return true;
    return Boolean(unreadSessionIds[s.id]);
  };

  const runnerTabs = useMemo<RunnerTab[]>(() => {
    const map = new Map<string, RunnerTab>();
    for (const r of runners) {
      map.set(r.id, {
        id: r.id,
        name: r.name || r.hostname || r.id,
        status: r.status,
        hasAttention: false,
        attentionCount: 0,
      });
    }
    for (const s of sessions) {
      if (!s.runner_id) continue;
      const existing = map.get(s.runner_id);
      const attn = isSessionAttention(s);
      if (existing) {
        if (attn) {
          existing.hasAttention = true;
          existing.attentionCount += 1;
        }
      } else {
        map.set(s.runner_id, {
          id: s.runner_id,
          name: s.runner_id,
          status: 'offline',
          hasAttention: attn,
          attentionCount: attn ? 1 : 0,
        });
      }
    }
    const orderIndex = new Map<string, number>();
    if (Array.isArray(runnerOrder)) {
      runnerOrder.forEach((id, idx) => orderIndex.set(id, idx));
    }
    return Array.from(map.values()).sort((a, b) => {
      const ia = orderIndex.has(a.id) ? orderIndex.get(a.id)! : Number.MAX_SAFE_INTEGER;
      const ib = orderIndex.has(b.id) ? orderIndex.get(b.id)! : Number.MAX_SAFE_INTEGER;
      if (ia !== ib) return ia - ib;
      if (a.status !== b.status) return a.status === 'online' ? -1 : 1;
      return a.name.localeCompare(b.name);
    });
  }, [runners, sessions, streams, unreadSessionIds, runnerOrder, activeSessionId]);

  const togglePinRunner = (runnerId: string) => {
    const current = Array.isArray(useNexStore.getState().preferences.pinned_runner_ids)
      ? useNexStore.getState().preferences.pinned_runner_ids!
      : [];
    const exists = current.includes(runnerId);
    const nextPinned = exists ? current.filter((id) => id !== runnerId) : [...current, runnerId];
    const nextPrefs = { ...useNexStore.getState().preferences, pinned_runner_ids: nextPinned };
    useNexStore.setState({ preferences: nextPrefs });
    void apiFetch('/api/v1/preferences', { method: 'PUT', body: JSON.stringify(nextPrefs) }).catch(() => {});
  };

  const pinnedProjectSet = useMemo(
    () => new Set(Array.isArray(pinnedProjectKeys) ? pinnedProjectKeys : []),
    [pinnedProjectKeys],
  );

  const togglePinProject = (projectKey: string) => {
    const current = Array.isArray(useNexStore.getState().preferences.pinned_projects)
      ? useNexStore.getState().preferences.pinned_projects!
      : [];
    const exists = current.includes(projectKey);
    const nextPinned = exists ? current.filter((k) => k !== projectKey) : [...current, projectKey];
    const nextPrefs = { ...useNexStore.getState().preferences, pinned_projects: nextPinned };
    useNexStore.setState({ preferences: nextPrefs });
    void apiFetch('/api/v1/preferences', { method: 'PUT', body: JSON.stringify(nextPrefs) }).catch(() => {});
  };

  useEffect(() => {
    if (!runnerMoreOpen) return;
    const onPointerDown = (e: MouseEvent) => {
      if (runnerMoreRef.current && !runnerMoreRef.current.contains(e.target as Node)) {
        setRunnerMoreOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setRunnerMoreOpen(false);
    };
    document.addEventListener('mousedown', onPointerDown);
    document.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('mousedown', onPointerDown);
      document.removeEventListener('keydown', onKeyDown);
    };
  }, [runnerMoreOpen]);

  const reorderRunners = (sourceId: string, targetId: string) => {
    if (!sourceId || !targetId || sourceId === targetId) return;
    const ids = runnerTabs.map((t) => t.id);
    const from = ids.indexOf(sourceId);
    const to = ids.indexOf(targetId);
    if (from < 0 || to < 0) return;
    ids.splice(from, 1);
    ids.splice(to, 0, sourceId);
    const nextPrefs = { ...useNexStore.getState().preferences, runner_order: ids };
    useNexStore.setState({ preferences: nextPrefs });
    void apiFetch('/api/v1/preferences', { method: 'PUT', body: JSON.stringify(nextPrefs) }).catch(() => {});
  };

  const totalAttentionCount = useMemo(
    () => sessions.reduce((acc, s) => acc + (isSessionAttention(s) ? 1 : 0), 0),
    [sessions, streams, unreadSessionIds, activeSessionId],
  );

  const effectiveRunnerFilter =
    selectedRunnerFilter === 'active'
      ? 'active'
      : selectedRunnerFilter !== 'all' && runnerTabs.some((r) => r.id === selectedRunnerFilter)
        ? selectedRunnerFilter
        : 'all';

  const filteredSessions = useMemo(() => {
    const tokens = search.trim().toLowerCase().split(/\s+/).filter(Boolean);
    return sessions.filter((s) => {
      // Hide idle/completed scheduled automation runs from the main list (viewable under Automations -> Run History),
      // while still showing currently running or active-selected cron sessions.
      if (isHiddenCronSession(s)) {
        return false;
      }
      if (effectiveRunnerFilter === 'active') {
        if (!isSessionAttention(s)) return false;
      } else if (effectiveRunnerFilter !== 'all' && s.runner_id !== effectiveRunnerFilter) {
        return false;
      }
      if (tokens.length === 0) return true;
      const rName = runnerById.get(s.runner_id)?.name || '';
      const haystack = `${s.title} ${s.workspace_path || ''} ${rName} ${s.runner_id}`.toLowerCase();
      return tokens.every((tok) => haystack.includes(tok));
    });
  }, [sessions, search, runnerById, effectiveRunnerFilter, streams, unreadSessionIds, activeSessionId]);

  const attentionSessions = useMemo(() => {
    if (effectiveRunnerFilter !== 'active') return [];
    return [...filteredSessions].sort((a, b) => (b.last_active_at || b.updated_at) - (a.last_active_at || a.updated_at));
  }, [filteredSessions, effectiveRunnerFilter]);

  const pinnedSessions = useMemo(
    () => (effectiveRunnerFilter === 'active' ? [] : filteredSessions.filter((s) => pinnedSessionIds[s.id])),
    [filteredSessions, pinnedSessionIds, effectiveRunnerFilter],
  );

  const groups = useMemo<ProjectGroup[]>(() => {
    const map = new Map<string, ProjectGroup>();
    for (const sess of filteredSessions) {
      const groupPath = sess.project_path || sess.workspace_path || '';
      const key = `${sess.runner_id}::${groupPath}`;
      const ts = sess.last_active_at || sess.updated_at || sess.created_at || 0;
      const hiddenFromGroup = Boolean(pinnedSessionIds[sess.id]);
      let grp = map.get(key);
      if (!grp) {
        const runnerMeta = runnerById.get(sess.runner_id);
        grp = {
          key,
          runnerId: sess.runner_id,
          runnerName: runnerMeta?.name || sess.runner_id || '',
          runnerStatus: runnerMeta?.status,
          workspacePath: groupPath,
          name: projectLeaf(groupPath, sess.runner_id || 'Workspace'),
          latestAt: ts,
          sessions: [],
        };
        map.set(key, grp);
      } else if (ts > grp.latestAt) {
        grp.latestAt = ts;
      }
      if (!hiddenFromGroup) {
        grp.sessions.push(sess);
      }
    }
    const list = Array.from(map.values());
    for (const grp of list) {
      grp.sessions.sort((a, b) => (b.last_active_at || b.updated_at) - (a.last_active_at || a.updated_at));
    }
    return list.sort((a, b) => {
      const aPinned = pinnedProjectSet.has(a.key);
      const bPinned = pinnedProjectSet.has(b.key);
      if (aPinned !== bPinned) return aPinned ? -1 : 1;
      if (b.latestAt !== a.latestAt) return b.latestAt - a.latestAt;
      return a.name.localeCompare(b.name) || a.runnerName.localeCompare(b.runnerName);
    });
  }, [filteredSessions, pinnedSessionIds, runnerById, pinnedProjectSet]);

  const recentBuckets = useMemo(() => {
    const items = filteredSessions
      .filter((s) => !pinnedSessionIds[s.id])
      .sort((a, b) => (b.last_active_at || b.updated_at) - (a.last_active_at || a.updated_at));

    const now = new Date();
    const startOfToday = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
    const dayMs = 24 * 60 * 60 * 1000;
    const startOfYesterday = startOfToday - dayMs;
    const startOf7Days = startOfToday - 6 * dayMs;

    const buckets: Array<{ key: 'today' | 'yesterday' | 'week' | 'earlier'; label: string; sessions: SessionRecord[] }> = [
      { key: 'today', label: formatMsg(locale, 'sidebar.bucketToday'), sessions: [] },
      { key: 'yesterday', label: formatMsg(locale, 'sidebar.bucketYesterday'), sessions: [] },
      { key: 'week', label: formatMsg(locale, 'sidebar.bucketLast7Days'), sessions: [] },
      { key: 'earlier', label: formatMsg(locale, 'sidebar.bucketEarlier'), sessions: [] },
    ];

    for (const s of items) {
      const ts = s.last_active_at || s.updated_at || s.created_at || 0;
      if (ts >= startOfToday) {
        buckets[0].sessions.push(s);
      } else if (ts >= startOfYesterday) {
        buckets[1].sessions.push(s);
      } else if (ts >= startOf7Days) {
        buckets[2].sessions.push(s);
      } else {
        buckets[3].sessions.push(s);
      }
    }
    return buckets.filter((b) => b.sessions.length > 0);
  }, [filteredSessions, pinnedSessionIds, locale]);

  const formatSessionContext = (sess: SessionRecord): string => {
    const wsLeaf = sess.workspace_path ? projectLeaf(sess.workspace_path, '') : '';
    const rName = runnerById.get(sess.runner_id)?.name || sess.runner_id || '';
    if (effectiveRunnerFilter !== 'all' && effectiveRunnerFilter !== 'active') {
      return wsLeaf;
    }
    return [rName, wsLeaf].filter(Boolean).join(' · ');
  };

  const commitRename = async (id: string) => {
    if (editingTitle.trim()) {
      await renameSession(id, editingTitle.trim());
    }
    setEditingId(null);
  };

  const startRename = (sess: SessionRecord) => {
    setEditingId(sess.id);
    setEditingTitle(sess.title);
  };

  const renderEditingRow = (sess: SessionRecord) => (
    <div key={sess.id} className="flex h-8 items-center gap-1 rounded-lg bg-selected pl-4 pr-1">
      <input
        autoFocus
        value={editingTitle}
        onChange={(e) => setEditingTitle(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Enter') void commitRename(sess.id);
          if (e.key === 'Escape') setEditingId(null);
        }}
        className="min-w-0 flex-1 bg-transparent text-ui-sm text-foreground"
      />
      <button
        type="button"
        onClick={() => void commitRename(sess.id)}
        className="flex size-6 items-center justify-center rounded-md text-success hover:bg-hover"
      >
        <Check className="size-3.5" />
      </button>
      <button
        type="button"
        onClick={() => setEditingId(null)}
        className="flex size-6 items-center justify-center rounded-md text-foreground-subtle hover:bg-hover"
      >
        <X className="size-3.5" />
      </button>
    </div>
  );

  const renderSessionRow = (sess: SessionRecord, indent = true, contextLabel?: string) => {
    if (editingId === sess.id) return renderEditingRow(sess);

    const active = mainView === 'workspace' && sess.id === activeSessionId;
    const pinned = Boolean(pinnedSessionIds[sess.id]);
    const st = streams[sess.id];
    const indicator: SessionIndicatorState = st?.pendingUIPrompt || st?.pendingApproval
      ? 'awaiting'
      : (st ? st.running : sess.status === 'running')
        ? 'running'
        : sess.status === 'error'
          ? 'error'
          : unreadSessionIds[sess.id]
            ? 'unread'
            : 'idle';
    const children = childSessionsByParent[sess.id] || [];
    const hasCrossRunnerChild = children.some(
      (ch) => Boolean(ch.runner_id && sess.runner_id && ch.runner_id !== sess.runner_id),
    );
    const showTeamBadge = children.length > 0 && (Boolean(sess.has_teamwork) || hasCrossRunnerChild);
    const activeChildrenCount = children.filter((ch) => {
      const chSt = streams[ch.id];
      return chSt ? chSt.running : ch.status === 'running';
    }).length;
    const sessWorktree = sess.worktree_id
      ? worktrees.find((w) => w.id === sess.worktree_id && w.status !== 'removed')
      : undefined;
    const wtBranchLabel = sessWorktree
      ? sessWorktree.branch_name || formatMsg(locale, 'worktree.detached')
      : sess.worktree_id
        ? sess.worktree_id
        : '';
    const wtIsCleanMerged = Boolean(
      sessWorktree && sessWorktree.status === 'merged' && sessWorktree.changed_files === 0,
    );

    const hasSubLine = Boolean(contextLabel || wtBranchLabel);
    const { rowSurfaceClass, titleWeight } = sessionRowStyle(active, indicator);

    return (
      <div
        key={sess.id}
        data-testid={`session-row-${sess.id}`}
        onClick={() => handleSelectSession(sess.id)}
        className={`group relative flex cursor-pointer justify-between gap-2 overflow-hidden rounded-lg pr-2 transition-colors ${
          hasSubLine ? 'items-start py-1.5' : 'h-8.5 items-center'
        } ${indent ? 'pl-4.5' : 'pl-2.5'} ${rowSurfaceClass}`}
      >
        {indent && (
          <span
            className={`pointer-events-none absolute left-1 flex w-3.5 items-center justify-center ${
              hasSubLine ? 'top-[10px]' : ''
            }`}
          >
            <SessionStatusDot sessionId={sess.id} status={sess.status} />
          </span>
        )}
        <button
          type="button"
          aria-current={active ? 'true' : undefined}
          className={`flex min-w-0 flex-1 gap-1.5 rounded-md text-left ${
            hasSubLine ? 'items-start' : 'items-center'
          }`}
        >
          {!indent && (
            <span className={hasSubLine ? 'mt-[5px] flex shrink-0 items-center' : 'flex shrink-0 items-center'}>
              <SessionStatusDot sessionId={sess.id} status={sess.status} />
            </span>
          )}
          <span className="min-w-0 flex-1">
            <span className={`block truncate text-ui-caption leading-snug ${titleWeight}`} title={sess.title}>
              {sess.title}
            </span>
            {wtBranchLabel && (
              <span
                data-testid={`session-worktree-badge-${sess.id}`}
                className="mt-0.5 inline-flex max-w-full items-center gap-1.5 truncate font-mono text-[11px] leading-tight text-foreground-subtlest"
              >
                <GitBranch className="size-2.5 shrink-0 dark:opacity-80" />
                <span className="truncate">{wtBranchLabel}</span>
                {wtIsCleanMerged ? (
                  <span className="shrink-0 font-sans text-success">
                    {formatMsg(locale, 'worktree.statusMerged')}
                  </span>
                ) : (
                  sessWorktree &&
                  (sessWorktree.additions > 0 || sessWorktree.deletions > 0) && (
                    <span className="shrink-0">
                      <span className="text-success">+{sessWorktree.additions}</span>{' '}
                      <span className="text-destructive">-{sessWorktree.deletions}</span>
                    </span>
                  )
                )}
              </span>
            )}
            {contextLabel && (
              <span className="mt-0.5 block truncate text-[11px] leading-tight text-foreground-subtlest">
                {contextLabel}
              </span>
            )}
          </span>
        </button>

        <span
          className={`flex min-w-0 items-center gap-1.5 overflow-hidden text-[11px] tabular-nums text-foreground-subtlest ${
            hasSubLine ? 'mt-[2px]' : ''
          }`}
        >
          {indicator === 'awaiting' && (
            <span
              data-testid={`session-status-badge-${sess.id}`}
              data-status="awaiting"
              className="min-w-0 truncate rounded bg-warning-surface px-1.5 py-0.5 text-[11px] font-medium leading-none text-warning-surface-fg"
            >
              {formatMsg(locale, 'sidebar.statusAwaiting')}
            </span>
          )}
          {indicator === 'error' && (
            <span
              data-testid={`session-status-badge-${sess.id}`}
              data-status="error"
              className="min-w-0 truncate rounded bg-destructive-surface px-1.5 py-0.5 text-[11px] font-medium leading-none text-destructive-surface-fg"
            >
              {formatMsg(locale, 'sidebar.statusError')}
            </span>
          )}
          {showTeamBadge && (
            <button
              type="button"
              data-testid={`session-team-badge-${sess.id}`}
              onClick={(e) => {
                e.stopPropagation();
                setDrillDownParentId(sess.id);
              }}
              className={`inline-flex items-center gap-0.5 rounded px-1.5 py-0.5 text-[11px] font-medium transition-colors ${
                activeChildrenCount > 0
                  ? 'bg-brand-blue/15 text-brand-blue hover:bg-brand-blue/25'
                  : 'border border-border bg-surface text-foreground-subtle hover:bg-selected hover:text-foreground'
              }`}
            >
              <Zap className="size-2.5 shrink-0" />
              <span>
                {activeChildrenCount > 0 ? `${activeChildrenCount}/${children.length}` : children.length}
              </span>
            </button>
          )}
          {indicator !== 'awaiting' && indicator !== 'error' && (
            <span className="group-hover:hidden group-focus-within:hidden pointer-coarse:hidden">
              {formatRelativeTimeShort(sess.last_active_at || sess.updated_at, locale)}
            </span>
          )}
        </span>

        <div className={`hidden shrink-0 items-center gap-0.5 group-hover:flex group-focus-within:flex pointer-coarse:flex ${hasSubLine ? 'mt-[1px]' : ''}`}>
          <button
            type="button"
            title={formatMsg(locale, pinned ? 'taskList.unpin' : 'taskList.pin')}
            onClick={(e) => {
              e.stopPropagation();
              togglePinSession(sess.id);
            }}
            className="flex size-5 items-center justify-center rounded-md text-foreground-subtle transition-colors hover:bg-selected hover:text-foreground"
          >
            <Pin className="size-3" />
          </button>
          <button
            type="button"
            title={formatMsg(locale, 'taskList.rename')}
            onClick={(e) => {
              e.stopPropagation();
              startRename(sess);
            }}
            className="flex size-5 items-center justify-center rounded-md text-foreground-subtle transition-colors hover:bg-selected hover:text-foreground"
          >
            <Pencil className="size-3" />
          </button>
          <button
            type="button"
            title={formatMsg(locale, 'taskList.archive')}
            onClick={(e) => {
              e.stopPropagation();
              void archiveSession(sess.id);
            }}
            className="flex size-5 items-center justify-center rounded-md text-foreground-subtle transition-colors hover:bg-selected hover:text-foreground"
          >
            <Archive className="size-3" />
          </button>
        </div>
      </div>
    );
  };

  const renderPinnedRow = (sess: SessionRecord) => {
    if (editingId === sess.id) return renderEditingRow(sess);

    const active = mainView === 'workspace' && sess.id === activeSessionId;
    const st = streams[sess.id];
    const indicator: SessionIndicatorState = st?.pendingUIPrompt || st?.pendingApproval
      ? 'awaiting'
      : (st ? st.running : sess.status === 'running')
        ? 'running'
        : sess.status === 'error'
          ? 'error'
          : unreadSessionIds[sess.id]
            ? 'unread'
            : 'idle';

    const { rowSurfaceClass, titleWeight } = sessionRowStyle(active, indicator);

    return (
      <div
        key={sess.id}
        data-testid={`session-row-${sess.id}`}
        onClick={() => handleSelectSession(sess.id)}
        className={`group relative flex h-8.5 cursor-pointer items-center justify-between gap-2 rounded-lg px-2 transition-colors ${rowSurfaceClass}`}
      >
        <button type="button" aria-current={active ? 'true' : undefined} className="flex rounded-md text-left min-w-0 flex-1 items-center gap-2">
          <span className="flex size-4 shrink-0 items-center justify-center">
            <PinnedLeadingSlot sessionId={sess.id} status={sess.status} />
          </span>
          <span className={`min-w-0 flex-1 truncate text-ui-caption ${titleWeight}`} title={sess.title}>
            {sess.title}
          </span>
        </button>

        <span className="flex shrink-0 items-center gap-1.5 text-[11px] tabular-nums text-foreground-subtlest">
          {indicator === 'awaiting' && (
            <span className="rounded bg-warning-surface px-1.5 py-0.5 text-[11px] font-medium leading-none text-warning-surface-fg">
              {formatMsg(locale, 'sidebar.statusAwaiting')}
            </span>
          )}
          {indicator === 'error' && (
            <span className="rounded bg-destructive-surface px-1.5 py-0.5 text-[11px] font-medium leading-none text-destructive-surface-fg">
              {formatMsg(locale, 'sidebar.statusError')}
            </span>
          )}
          {indicator !== 'awaiting' && indicator !== 'error' && (
            <span className="group-hover:hidden group-focus-within:hidden pointer-coarse:hidden">
              {formatRelativeTimeShort(sess.last_active_at || sess.updated_at, locale)}
            </span>
          )}
        </span>

        <div className="hidden shrink-0 items-center gap-0.5 group-hover:flex group-focus-within:flex pointer-coarse:flex">
          <button
            type="button"
            data-testid={`session-unpin-${sess.id}`}
            title={formatMsg(locale, 'taskList.unpin')}
            onClick={(e) => {
              e.stopPropagation();
              togglePinSession(sess.id);
            }}
            className="flex size-5 items-center justify-center rounded-md text-accent/80 transition-colors hover:bg-selected hover:text-accent"
          >
            <PinOff className="size-3" />
          </button>
          <button
            type="button"
            title={formatMsg(locale, 'taskList.rename')}
            onClick={(e) => {
              e.stopPropagation();
              startRename(sess);
            }}
            className="flex size-5 items-center justify-center rounded-md text-foreground-subtle transition-colors hover:bg-selected hover:text-foreground"
          >
            <Pencil className="size-3" />
          </button>
          <button
            type="button"
            title={formatMsg(locale, 'taskList.archive')}
            onClick={(e) => {
              e.stopPropagation();
              void archiveSession(sess.id);
            }}
            className="flex size-5 items-center justify-center rounded-md text-foreground-subtle transition-colors hover:bg-selected hover:text-foreground"
          >
            <Archive className="size-3" />
          </button>
        </div>
      </div>
    );
  };

  const isGroupExpanded = (group: ProjectGroup, idx: number): boolean => {
    if (search.trim() !== '') return true;
    const override = groupOpenOverrides[group.key];
    if (typeof override === 'boolean') return override;
    if (activeSessionId && group.sessions.some((s) => s.id === activeSessionId)) return true;
    return idx < 2;
  };

  const renderGroup = (group: ProjectGroup, idx: number) => {
    const expanded = isGroupExpanded(group, idx);
    const collapsed = !expanded;
    const visibleLimit = visibleCountByGroup[group.key] ?? TASKS_PER_PROJECT;
    const shown = group.sessions.slice(0, visibleLimit);
    const remainingCount = Math.max(0, group.sessions.length - visibleLimit);
    const isExpandedBeyondDefault = visibleLimit > TASKS_PER_PROJECT && group.sessions.length > TASKS_PER_PROJECT;

    const resetGroupVisibleCount = () => {
      setVisibleCountByGroup((p) => {
        if (!(group.key in p)) return p;
        const next = { ...p };
        delete next[group.key];
        return next;
      });
    };

    const projectPinned = pinnedProjectSet.has(group.key);
    const groupRunnerTint = getRunnerTint(
      group.runnerId,
      group.runnerStatus,
      runnerBadgeStyle,
      runnerById.get(group.runnerId)?.color,
    );
    const hasAttentionInGroup = group.sessions.some((s) => isSessionAttention(s));

    return (
      <div
        key={group.key}
        className={`space-y-0.5 ${idx > 0 ? 'mt-2' : ''}`}
      >
        <div
          data-testid={`project-group-${group.key}`}
          data-collapsed={collapsed ? 'true' : 'false'}
          className="group flex h-8.5 cursor-pointer items-center justify-between gap-1.5 rounded-lg px-2 transition-colors hover:bg-hover"
          onClick={() => {
            setGroupOpenOverrides((p) => ({ ...p, [group.key]: collapsed }));
            resetGroupVisibleCount();
          }}
        >
          <button type="button" aria-expanded={expanded} className="flex rounded-md text-left min-w-0 flex-1 items-center gap-1.5 text-ui-base font-medium text-foreground">
            <ChevronRight
              className={`size-3.5 shrink-0 text-foreground-subtlest transition-transform duration-150 ${
                expanded ? 'rotate-90' : ''
              }`}
            />
            {expanded ? (
              <FolderOpen className="size-3.5 shrink-0 text-foreground-subtlest transition-colors group-hover:text-foreground-subtle" />
            ) : (
              <Folder className="size-3.5 shrink-0 text-foreground-subtlest transition-colors group-hover:text-foreground-subtle" />
            )}
            <span className="truncate font-semibold">{group.name}</span>
            {projectPinned && (
              <Pin className="size-2.5 shrink-0 text-accent/80" />
            )}
            {effectiveRunnerFilter === 'all' && group.runnerName && (
              <span
                data-testid={`project-runner-badge-${group.key}`}
                data-runner-style={runnerBadgeStyle}
                title={group.workspacePath ? `${group.runnerName}: ${group.workspacePath}` : group.runnerName}
                className="inline-flex max-w-[96px] shrink-0 items-center gap-1 text-[11.5px] font-normal leading-tight text-foreground-subtlest"
              >
                {group.runnerStatus === 'offline' ? (
                  <CloudOff
                    data-testid={`project-runner-offline-${group.key}`}
                    className="size-3 shrink-0 dark:text-foreground-subtlest/80"
                  />
                ) : (
                  <span
                    data-testid={`project-runner-dot-${group.key}`}
                    className={`size-1.5 shrink-0 rounded-full brightness-85 dark:brightness-100 ${groupRunnerTint.swatch}`}
                  />
                )}
                <span className="truncate">{group.runnerName}</span>
              </span>
            )}
          </button>
          <div className="flex shrink-0 items-center gap-1">
            {(() => {
              const wtCount = worktrees.filter(
                (w) => w.status !== 'removed' && w.runner_id === group.runnerId && w.repo_root_path === group.workspacePath,
              ).length;
              return (
                <button
                  type="button"
                  data-testid={`project-worktrees-btn-${group.key}`}
                  title={formatMsg(locale, 'worktree.title')}
                  onClick={(e) => {
                    e.stopPropagation();
                    setWtDrillProject({
                      runnerId: group.runnerId,
                      repoRootPath: group.workspacePath,
                      name: group.name,
                    });
                  }}
                  className={`inline-flex h-5 shrink-0 items-center gap-0.5 rounded px-1 font-mono text-[11px] font-normal transition-colors ${
                    wtCount > 0
                      ? 'text-foreground-subtlest hover:bg-selected hover:text-foreground'
                      : 'hidden text-foreground-subtlest hover:bg-selected hover:text-foreground group-hover:inline-flex group-focus-within:inline-flex pointer-coarse:inline-flex'
                  }`}
                >
                  <GitBranch className="size-3 shrink-0 dark:opacity-75" />
                  {wtCount > 0 && <span className="tabular-nums">{wtCount}</span>}
                </button>
              );
            })()}
            {group.sessions.length > 0 && (
              <span
                data-testid={`project-group-count-${group.key}`}
                className="flex items-center gap-1 text-[11px] tabular-nums text-foreground-subtlest group-hover:hidden group-focus-within:hidden pointer-coarse:hidden"
              >
                {collapsed && hasAttentionInGroup && (
                  <span className="size-1.5 rounded-full bg-brand-blue animate-pulse" />
                )}
                {group.sessions.length}
              </span>
            )}
            <button
              type="button"
              data-testid={`project-pin-btn-${group.key}`}
              title={formatMsg(locale, projectPinned ? 'sidebar.unpinProject' : 'sidebar.pinProject')}
              onClick={(e) => {
                e.stopPropagation();
                togglePinProject(group.key);
              }}
              className={`hidden size-5 shrink-0 items-center justify-center rounded-md transition-colors hover:bg-selected group-hover:flex group-focus-within:flex pointer-coarse:flex ${
                projectPinned ? 'text-accent' : 'text-foreground-subtle hover:text-foreground'
              }`}
            >
              <Pin className="size-3" />
            </button>
            <button
              type="button"
              title={formatMsg(locale, 'sidebar.newTask')}
              onClick={(e) => {
                e.stopPropagation();
                handleStartNewSession(group.runnerId, group.workspacePath);
              }}
              className={`size-5 shrink-0 items-center justify-center rounded-md text-foreground-subtle transition-all hover:bg-selected hover:text-foreground ${
                group.sessions.length > 0
                  ? 'hidden group-hover:flex group-focus-within:flex pointer-coarse:flex'
                  : 'flex opacity-0 group-hover:opacity-100 group-focus-within:opacity-100 pointer-coarse:opacity-100'
              }`}
            >
              <Plus className="size-3.5" />
            </button>
          </div>
        </div>

        <div className="nex-collapsible" data-open={expanded}>
          <div className="nex-collapsible-inner">
            <div className="ml-2 space-y-0.5 pl-1">
              {group.sessions.length === 0 ? (
                <button
                  type="button"
                  onClick={() => handleStartNewSession(group.runnerId, group.workspacePath)}
                  className="flex h-8.5 w-full items-center gap-2 rounded-lg pl-4 pr-2 text-left text-ui-caption text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground-subtle"
                >
                  <Plus className="size-3.5 shrink-0" />
                  <span className="truncate">{formatMsg(locale, 'sidebar.newTask')}</span>
                </button>
              ) : (
                shown.map((s) => renderSessionRow(s))
              )}

              {(remainingCount > 0 || isExpandedBeyondDefault) && (
                <div className="flex h-7 items-center justify-between gap-2 pl-4.5 pr-2">
                  {remainingCount > 0 ? (
                    <div className="flex items-center gap-1.5">
                      <button
                        type="button"
                        data-testid={`project-load-more-${group.key}`}
                        onClick={() =>
                          setVisibleCountByGroup((p) => ({
                            ...p,
                            [group.key]: (p[group.key] ?? TASKS_PER_PROJECT) + TASKS_LOAD_MORE_STEP,
                          }))
                        }
                        className="text-left text-ui-sm font-medium text-foreground-subtle transition-colors hover:text-foreground"
                      >
                        {formatMsg(locale, 'sidebar.loadMore')}
                      </button>
                      <span className="rounded bg-surface px-1.5 py-px text-[11px] tabular-nums text-foreground-subtlest">
                        {formatMsg(locale, 'sidebar.remainingCount', { count: remainingCount })}
                      </span>
                    </div>
                  ) : (
                    <button
                      type="button"
                      data-testid={`project-show-less-${group.key}`}
                      onClick={resetGroupVisibleCount}
                      className="text-left text-ui-sm text-foreground-subtlest transition-colors hover:text-foreground-subtle"
                    >
                      {formatMsg(locale, 'sidebar.showLess')}
                    </button>
                  )}
                  {remainingCount > 0 && isExpandedBeyondDefault && (
                    <button
                      type="button"
                      data-testid={`project-show-less-${group.key}`}
                      onClick={resetGroupVisibleCount}
                      className="text-right text-ui-sm text-foreground-subtlest transition-colors hover:text-foreground-subtle"
                    >
                      {formatMsg(locale, 'sidebar.showLess')}
                    </button>
                  )}
                </div>
              )}
            </div>
          </div>
        </div>
      </div>
    );
  };

  const showRunnerFilter = runnerTabs.length > 1 || totalAttentionCount > 0;
  const isDenseRunners = runnerTabs.length > 3;

  const pinnedSet = useMemo(() => new Set(Array.isArray(pinnedRunnerIds) ? pinnedRunnerIds : []), [pinnedRunnerIds]);

  const inlineRunnerTabs = useMemo(() => {
    if (runnerTabs.length <= 1) return [];
    if (!isDenseRunners) return runnerTabs;
    const pinned = runnerTabs.filter((rt) => pinnedSet.has(rt.id));
    if (effectiveRunnerFilter !== 'all' && effectiveRunnerFilter !== 'active') {
      const activeTab = runnerTabs.find((rt) => rt.id === effectiveRunnerFilter);
      if (activeTab && !pinned.some((rt) => rt.id === activeTab.id)) {
        return [...pinned, activeTab];
      }
    }
    return pinned;
  }, [runnerTabs, isDenseRunners, pinnedSet, effectiveRunnerFilter]);

  const filteredMoreRunners = useMemo(() => {
    const q = runnerMoreQuery.trim().toLowerCase();
    if (!q) return runnerTabs;
    return runnerTabs.filter((rt) => rt.name.toLowerCase().includes(q) || rt.id.toLowerCase().includes(q));
  }, [runnerTabs, runnerMoreQuery]);

  const hiddenRunnerCount = Math.max(0, runnerTabs.length - inlineRunnerTabs.length);

  return (
    <aside
      data-testid="project-sidebar"
      className="nex-navigation-contrast group/sidebar flex h-full w-full flex-col border-r border-border bg-sidebar text-foreground select-none"
    >
      {/* History Bar */}
      <div className="nex-drag-region nex-titlebar-inset-left flex h-10 shrink-0 items-center justify-between pr-3">
        <div
          inert={railOnly}
          className={`nex-no-drag flex items-center gap-1 transition-opacity duration-200 ease-out ${
            railOnly ? 'pointer-events-none opacity-0' : 'opacity-100'
          }`}
        >
          <button
            type="button"
            onClick={() => window.history.back()}
            className="flex size-6 items-center justify-center rounded-md text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground-subtle"
          >
            <ArrowLeft className="size-3.5" />
          </button>
          <button
            type="button"
            onClick={() => window.history.forward()}
            className="flex size-6 items-center justify-center rounded-md text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground-subtle"
          >
            <ArrowRight className="size-3.5" />
          </button>
        </div>
        <button
          type="button"
          inert={railOnly}
          onClick={() => {
            toggleSidebar();
            requestAnimationFrame(() => document.querySelector<HTMLButtonElement>(
              '[data-testid="top-overlay-sidebar-open"], [data-testid="sidebar-toggle-btn"]',
            )?.focus());
          }}
          title={formatMsg(locale, 'sidePane.collapse')}
          className={`nex-no-drag flex size-6 items-center justify-center rounded-md text-foreground-subtlest transition-opacity duration-200 ease-out hover:bg-hover hover:text-foreground-subtle ${
            railOnly
              ? 'pointer-events-none opacity-0'
              : 'opacity-0 focus-visible:opacity-100 group-hover/sidebar:opacity-100'
          }`}
        >
          <PanelLeftClose className="size-3.5" />
        </button>
      </div>

      {/* Body: Far-left Mode Icon Rail + Main Chat Session List */}
      <div className="flex min-h-0 flex-1">
        <ModeRail onNavigate={maybeCollapseOnMobile} />

        <div
          aria-hidden={railOnly}
          inert={railOnly}
          className={`flex min-w-0 flex-1 flex-col transition-opacity duration-200 ease-out ${
            railOnly ? 'pointer-events-none opacity-0' : 'opacity-100'
          }`}
        >
      {(() => {
        if (wtDrillProject) {
          return (
            <WorktreeDrillDown
              runnerId={wtDrillProject.runnerId}
              repoRootPath={wtDrillProject.repoRootPath}
              projectName={wtDrillProject.name}
              onBack={() => setWtDrillProject(null)}
              onCollapseMobile={maybeCollapseOnMobile}
            />
          );
        }
        const drillParent = drillDownParentId ? sessions.find((s) => s.id === drillDownParentId) || null : null;
        const drillChildren = drillParent ? childSessionsByParent[drillParent.id] || [] : [];
        if (drillParent) {
          const doneTasks = teamDetail.tasks.filter((t) => t.status === 'completed').length;
          return (
            <div data-testid="sidebar-team-drilldown" className="flex min-h-0 flex-1 flex-col">
              {/* Drill-down Header */}
              <div className="mx-2.5 flex shrink-0 items-center justify-between gap-2 border-b border-border/70 pb-2 pt-1">
                <button
                  type="button"
                  data-testid="team-drilldown-back-btn"
                  onClick={() => {
                    setDrillDownParentId(null);
                    setTeamBoardOpen(false);
                  }}
                  className="inline-flex h-6 shrink-0 items-center gap-1 rounded-md px-1.5 text-ui-xs font-medium text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
                >
                  <ArrowLeft className="size-3.5" />
                  <span>{formatMsg(locale, 'sidebar.team.back')}</span>
                </button>
                <span className="min-w-0 truncate text-ui-sm font-medium text-foreground">
                  {drillParent.title}
                </span>
                <span className="shrink-0 text-[11px] tabular-nums text-foreground-subtlest">
                  {formatMsg(locale, 'sidebar.team.agentsCount', { count: drillChildren.length })}
                </span>
              </div>

              <div className="flex-1 space-y-1 overflow-y-auto px-2 py-2">
                {/* Pinned Root Coordinator */}
                <button
                  type="button"
                  data-testid="team-drilldown-main-btn"
                  onClick={() => handleSelectSession(drillParent.id)}
                  className={`flex h-8 w-full items-center gap-2 rounded-lg px-2 text-left text-ui-sm transition-colors ${
                    mainView === 'workspace' && activeSessionId === drillParent.id
                      ? 'bg-selected font-medium text-foreground'
                      : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
                  }`}
                >
                  <SessionStatusDot sessionId={drillParent.id} status={drillParent.status} />
                  <span className="truncate">{formatMsg(locale, 'sidebar.team.mainCoordinator')}</span>
                </button>

                {/* Shared Task Board & Peer Mailbox Summary */}
                <button
                  type="button"
                  data-testid="team-drilldown-board-toggle"
                  onClick={() => setTeamBoardOpen((v) => !v)}
                  className="flex h-8 w-full items-center justify-between gap-2 rounded-lg px-2 text-left text-ui-xs text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
                >
                  <span className="flex min-w-0 items-center gap-2">
                    <ListTodo className="size-3.5 shrink-0 text-brand-blue" />
                    <span className="truncate font-medium">{formatMsg(locale, 'sidebar.team.boardAndMailbox')}</span>
                  </span>
                  <span className="shrink-0 font-mono text-[10px] tabular-nums text-foreground-subtlest">
                    {formatMsg(locale, 'sidebar.team.tasksCount', {
                      done: doneTasks,
                      total: teamDetail.tasks.length,
                      mail: teamDetail.messages.length,
                    })}
                  </span>
                </button>

                {teamBoardOpen && (
                  <div
                    data-testid="team-drilldown-board-panel"
                    className="space-y-2 rounded-lg border border-border bg-surface/60 p-2 text-[11px]"
                  >
                    <div className="space-y-1">
                      {teamDetail.tasks.length === 0 ? (
                        <div className="text-foreground-subtlest">{formatMsg(locale, 'sidebar.team.tasksEmpty')}</div>
                      ) : (
                        teamDetail.tasks.map((task) => (
                          <div key={task.id} className="flex items-start justify-between gap-1.5 rounded bg-card px-2 py-1">
                            <span className="min-w-0 flex-1 truncate font-medium text-foreground">{task.title}</span>
                            <span className="shrink-0 font-mono text-[10px] text-foreground-subtle">{task.status}</span>
                          </div>
                        ))
                      )}
                    </div>
                    <div className="space-y-1 border-t border-border/60 pt-1.5">
                      {teamDetail.messages.length === 0 ? (
                        <div className="text-foreground-subtlest">{formatMsg(locale, 'sidebar.team.mailboxEmpty')}</div>
                      ) : (
                        teamDetail.messages.map((msg) => (
                          <div key={msg.id} className="rounded bg-card px-2 py-1">
                            <div className="flex items-center gap-1 font-medium text-foreground">
                              <MessageSquare className="size-2.5 shrink-0 text-brand-blue" />
                              <span className="truncate">{msg.subject || msg.to_role || msg.from_runner_id}</span>
                            </div>
                            <div className="truncate text-foreground-subtle">{msg.body}</div>
                          </div>
                        ))
                      )}
                    </div>
                  </div>
                )}

                {/* Flat Subagent Member List */}
                <div className="space-y-0.5 pt-1">
                  {drillChildren.map((child) => {
                    const childActive = mainView === 'workspace' && activeSessionId === child.id;
                    const rObj = runnerById.get(child.runner_id);
                    const rLabel = runnerShortLabel(rObj?.name || child.runner_id || 'local');
                    const rTint = getRunnerTint(child.runner_id, rObj?.status, runnerBadgeStyle, rObj?.color);
                    return (
                      <div
                        key={child.id}
                        data-testid={`team-member-row-${child.id}`}
                        onClick={() => handleSelectSession(child.id)}
                        className={`group flex min-h-8 cursor-pointer items-center justify-between gap-1.5 rounded-lg px-2 py-1 transition-colors ${
                          childActive
                            ? 'bg-selected font-medium text-foreground'
                            : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
                        }`}
                      >
                        <button type="button" aria-current={childActive ? 'true' : undefined} className="flex rounded-md text-left min-w-0 flex-1 items-center gap-1.5">
                          <SessionStatusDot sessionId={child.id} status={child.status} />
                          <Bot className="size-3 shrink-0 text-foreground-subtlest" />
                          <span className="truncate text-ui-sm">{child.title || child.agent_profile_slug || child.id}</span>
                        </button>
                        <span className="flex shrink-0 items-center gap-1">
                          <span className={`rounded px-1 py-0.5 font-mono text-[10px] leading-none ${rTint.badge}`}>
                            {rLabel}
                          </span>
                          <span className="text-[10px] tabular-nums text-foreground-subtlest group-hover:hidden group-focus-within:hidden pointer-coarse:hidden">
                            {formatRelativeTimeShort(child.last_active_at || child.updated_at, locale)}
                          </span>
                          <button
                            type="button"
                            data-testid={`detach-subagent-${child.id}`}
                            title={formatMsg(locale, 'sidebar.team.detach')}
                            onClick={(e) => {
                              e.stopPropagation();
                              void detachSession(child.id);
                            }}
                            className="hidden size-5 items-center justify-center rounded text-foreground-subtle transition-colors hover:bg-selected hover:text-foreground group-hover:flex group-focus-within:flex pointer-coarse:flex"
                          >
                            <ExternalLink className="size-3" />
                          </button>
                        </span>
                      </div>
                    );
                  })}
                </div>
              </div>
            </div>
          );
        }
        return (
          <>

      {/* Primary Actions: Clean New Task + Quiet Import + Borderless Search Bar */}
      <div className="shrink-0 space-y-1 px-2.5 pb-1.5 pt-0.5">
        <div className="flex items-center gap-1.5">
          <button
            type="button"
            data-testid="new-session-btn"
            onClick={() => {
              if (effectiveRunnerFilter !== 'all' && effectiveRunnerFilter !== 'active') {
                const targetRunner = runners.find((r) => r.id === effectiveRunnerFilter);
                handleStartNewSession(effectiveRunnerFilter, targetRunner?.workspace_default || '');
              } else {
                handleStartNewSession();
              }
            }}
            className="flex h-8.5 min-w-0 flex-1 items-center justify-between rounded-lg border border-border-hover/85 bg-card px-2.5 text-foreground shadow-[0_1px_2px_rgba(15,23,42,0.03)] transition-colors hover:border-border-hover hover:bg-card"
          >
            <span className="flex min-w-0 items-center gap-2 text-ui-base font-medium">
              <CirclePlus className="size-4 shrink-0 text-foreground-subtle" />
              <span className="truncate">{formatMsg(locale, 'sidebar.newTask')}</span>
            </span>
            {isMacOSPlatform() && (
              <span className="inline-flex shrink-0 rounded border border-border/80 bg-surface px-1.5 py-px font-mono text-[11px] leading-tight text-foreground-subtlest">⌘N</span>
            )}
          </button>

          <button
            type="button"
            data-testid="import-session-btn"
            title={formatMsg(locale, 'sidebar.importSession')}
            aria-label={formatMsg(locale, 'sidebar.importSession')}
            onClick={() => setImportModalOpen(true)}
            className="flex size-8.5 shrink-0 items-center justify-center rounded-lg border border-border/70 bg-transparent text-foreground-subtle transition-colors hover:border-border-hover hover:bg-card hover:text-foreground"
          >
            <FileInput className="size-4" />
          </button>
        </div>

        <button
          type="button"
          data-testid="open-command-palette-btn"
          onClick={() => setQuickSearchOpen(true)}
          className="flex h-8 w-full items-center justify-between rounded-lg border border-transparent bg-transparent px-2.5 text-foreground-subtle transition-colors hover:bg-hover/80 hover:text-foreground"
        >
          <span className="flex min-w-0 items-center gap-2 text-ui-caption">
            <Search className="size-3.5 shrink-0 text-foreground-subtlest" />
            <span className="truncate">{formatMsg(locale, 'sidebar.searchCommands')}</span>
          </span>
          <span className="inline-flex shrink-0 items-center gap-1 rounded px-1 py-px font-mono text-[11px] leading-tight text-foreground-subtlest">
            {isMacOSPlatform() ? '⌘K' : 'Ctrl+K'}
          </span>
        </button>
      </div>

      {/* Task List Title Tabs (Projects / Recent) + Inline Filter Search */}
      <div className="mx-2.5 mt-1 flex shrink-0 items-center justify-between gap-2 border-b border-border/70 px-0.5 pt-1.5">
        <div className="flex items-center gap-4">
          <button
            type="button"
            data-testid="sidebar-mode-project"
            onClick={() => switchGroupMode('project')}
            className={`relative pb-1.5 text-ui-base transition-colors ${
              groupMode === 'project'
                ? 'font-semibold text-foreground'
                : 'font-medium text-foreground-subtlest hover:text-foreground-subtle'
            }`}
          >
            {formatMsg(locale, 'sidebar.modeProject')}
            {groupMode === 'project' && (
              <span className="absolute inset-x-0 -bottom-px h-[2px] rounded-full bg-accent" />
            )}
          </button>
          <button
            type="button"
            data-testid="sidebar-mode-recent"
            onClick={() => switchGroupMode('recent')}
            className={`relative pb-1.5 text-ui-base transition-colors ${
              groupMode === 'recent'
                ? 'font-semibold text-foreground'
                : 'font-medium text-foreground-subtlest hover:text-foreground-subtle'
            }`}
          >
            {formatMsg(locale, 'sidebar.modeRecent')}
            {groupMode === 'recent' && (
              <span className="absolute inset-x-0 -bottom-px h-[2px] rounded-full bg-accent" />
            )}
          </button>
        </div>
        <button
          type="button"
          data-testid="sidebar-search-toggle"
          title={formatMsg(locale, 'sidebar.search')}
          onClick={() => {
            setSearchOpen((v) => {
              if (v) setSearch('');
              return !v;
            });
          }}
          className={`mb-1 flex size-6 items-center justify-center rounded-md transition-colors hover:bg-hover ${
            searchOpen ? 'bg-hover text-foreground' : 'text-foreground-subtlest hover:text-foreground-subtle'
          }`}
        >
          <Search className="size-3.5" />
        </button>
      </div>

      {/* Adaptive Runner Filter Bar (Calm dot mapping when idle, full tint when active) */}
      {showRunnerFilter && (
        <div
          ref={runnerMoreRef}
          data-testid="sidebar-runner-filter"
          className="relative mx-2.5 flex shrink-0 flex-wrap items-center gap-1 pt-2 pb-1"
        >
          <button
            type="button"
            data-testid="sidebar-runner-pill-active"
            title={formatMsg(locale, 'sidebar.activeSection')}
            onClick={() => setSelectedRunnerFilter(effectiveRunnerFilter === 'active' ? 'all' : 'active')}
            className={`relative inline-flex h-6 shrink-0 items-center gap-1 rounded-md px-1.5 text-[11.5px] transition-all ${
              effectiveRunnerFilter === 'active'
                ? 'bg-brand-blue font-semibold text-white shadow-2xs'
                : totalAttentionCount > 0
                  ? 'bg-brand-blue/12 font-semibold text-brand-blue ring-1 ring-brand-blue/30 hover:bg-brand-blue/18'
                  : 'text-foreground-subtlest hover:bg-hover hover:text-foreground'
            }`}
          >
            <Activity className="size-3 shrink-0" />
            {totalAttentionCount > 0 && (
              <span data-testid="sidebar-active-badge" className="text-[11px] font-semibold leading-none tabular-nums">
                {totalAttentionCount > 99 ? '99+' : totalAttentionCount}
              </span>
            )}
          </button>

          <span aria-hidden="true" className="mx-0.5 h-3 w-px shrink-0 bg-border/80" />

          <button
            type="button"
            data-testid="sidebar-runner-pill-all"
            title={formatMsg(locale, 'sidebar.allRunners')}
            onClick={() => setSelectedRunnerFilter('all')}
            className={`inline-flex h-6 shrink-0 items-center rounded-md px-2 text-[11.5px] transition-all ${
              effectiveRunnerFilter === 'all'
                ? 'bg-card font-semibold text-foreground shadow-2xs ring-1 ring-border-hover'
                : 'font-medium text-foreground-subtle hover:bg-hover hover:text-foreground'
            }`}
          >
            {formatMsg(locale, 'sidebar.allRunners')}
          </button>

          {inlineRunnerTabs.map((rt) => {
            const active = effectiveRunnerFilter === rt.id;
            const rtTint = getRunnerTint(rt.id, rt.status, runnerBadgeStyle, runnerById.get(rt.id)?.color);
            return (
              <button
                key={rt.id}
                type="button"
                draggable
                data-testid={`sidebar-runner-pill-${rt.id}`}
                title={rt.name}
                onClick={() => setSelectedRunnerFilter(active ? 'all' : rt.id)}
                onDragStart={(e) => {
                  setDraggingRunnerId(rt.id);
                  e.dataTransfer.effectAllowed = 'move';
                  try {
                    e.dataTransfer.setData('text/plain', rt.id);
                  } catch {
                    // ignore
                  }
                }}
                onDragOver={(e) => {
                  if (!draggingRunnerId || draggingRunnerId === rt.id) return;
                  e.preventDefault();
                  e.dataTransfer.dropEffect = 'move';
                  if (dragOverRunnerId !== rt.id) setDragOverRunnerId(rt.id);
                }}
                onDragLeave={() => {
                  if (dragOverRunnerId === rt.id) setDragOverRunnerId(null);
                }}
                onDrop={(e) => {
                  e.preventDefault();
                  const src = draggingRunnerId || e.dataTransfer.getData('text/plain');
                  setDraggingRunnerId(null);
                  setDragOverRunnerId(null);
                  reorderRunners(src, rt.id);
                }}
                onDragEnd={() => {
                  setDraggingRunnerId(null);
                  setDragOverRunnerId(null);
                }}
                className={`relative inline-flex h-6 max-w-[82px] shrink-0 cursor-grab items-center gap-1.5 rounded-md px-1.5 text-[11.5px] leading-none transition-all active:cursor-grabbing ${
                  active
                    ? `${rtTint.active} font-semibold ring-1`
                    : 'font-medium text-foreground-subtle hover:bg-hover hover:text-foreground'
                } ${rt.status === 'offline' ? 'opacity-50' : ''} ${
                  draggingRunnerId === rt.id ? 'opacity-40 scale-95' : ''
                } ${dragOverRunnerId === rt.id ? 'ring-2 ring-accent' : ''}`}
              >
                <span
                  className={`size-2 shrink-0 rounded-full brightness-85 dark:brightness-100 ${
                    rt.status === 'online' ? rtTint.swatch : 'bg-foreground-subtlest'
                  }`}
                />
                <span className="truncate">{runnerShortLabel(rt.name)}</span>
              </button>
            );
          })}

          {isDenseRunners && (
            <button
              type="button"
              data-testid="sidebar-runner-more-btn"
              title={formatMsg(locale, 'sidebar.runnerMore', { count: hiddenRunnerCount })}
              onClick={() => setRunnerMoreOpen((v) => !v)}
              className={`inline-flex h-6 shrink-0 items-center gap-0.5 rounded-md px-1 text-[11px] font-medium tabular-nums transition-colors ${
                runnerMoreOpen ? 'bg-selected text-foreground' : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
              }`}
            >
              <span>+{hiddenRunnerCount}</span>
              <ChevronDown className="size-3" />
            </button>
          )}

          {runnerMoreOpen && isDenseRunners && (
            <div
              data-testid="sidebar-runner-more-popover"
              className="absolute left-0 top-full z-40 mt-1 w-full min-w-[200px] rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-xl"
            >
              <div className="mb-1 flex h-7 items-center gap-1.5 rounded-lg bg-surface px-2">
                <Search className="size-3 shrink-0 text-foreground-subtlest" />
                <input
                  autoFocus
                  data-testid="sidebar-runner-search"
                  value={runnerMoreQuery}
                  onChange={(e) => setRunnerMoreQuery(e.target.value)}
                  placeholder={formatMsg(locale, 'sidebar.runnerSearchPlaceholder')}
                  className="min-w-0 flex-1 bg-transparent text-ui-xs text-foreground placeholder-foreground-subtlest focus:outline-none"
                />
              </div>
              <div className="max-h-56 space-y-0.5 overflow-y-auto">
                {filteredMoreRunners.map((rt) => {
                  const selected = effectiveRunnerFilter === rt.id;
                  const pinned = pinnedSet.has(rt.id);
                  const rtTint = getRunnerTint(rt.id, rt.status, runnerBadgeStyle, runnerById.get(rt.id)?.color);
                  return (
                    <div
                      key={rt.id}
                      className={`flex items-center justify-between gap-1 rounded-lg px-2 py-1 text-ui-xs ${
                        selected ? 'bg-accent-soft font-medium text-foreground' : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
                      }`}
                    >
                      <button
                        type="button"
                        onClick={() => {
                          setSelectedRunnerFilter(selected ? 'all' : rt.id);
                          setRunnerMoreOpen(false);
                        }}
                        className="flex min-w-0 flex-1 items-center gap-1.5 text-left"
                      >
                        <span
                          className={`size-2 shrink-0 rounded-full brightness-85 dark:brightness-100 ${
                            rt.status === 'online' ? rtTint.swatch : 'bg-foreground-subtlest/50'
                          }`}
                        />
                        <span className="truncate">{rt.name}</span>
                        {rt.attentionCount > 0 && (
                          <span className="shrink-0 rounded-full bg-accent-soft px-1.5 py-px text-[10px] font-semibold tabular-nums text-accent">
                            {rt.attentionCount}
                          </span>
                        )}
                      </button>
                      <button
                        type="button"
                        data-testid={`sidebar-runner-pin-${rt.id}`}
                        title={formatMsg(locale, pinned ? 'sidebar.unpinRunner' : 'sidebar.pinRunner')}
                        onClick={(e) => {
                          e.stopPropagation();
                          togglePinRunner(rt.id);
                        }}
                        className={`flex size-5 shrink-0 items-center justify-center rounded transition-colors ${
                          pinned
                            ? 'text-accent hover:bg-background/60'
                            : 'text-foreground-subtlest hover:bg-background/60 hover:text-foreground'
                        }`}
                      >
                        <Pin className="size-3" />
                      </button>
                    </div>
                  );
                })}
              </div>
            </div>
          )}
        </div>
      )}

      {searchOpen && (
        <div className="nex-popover-down mx-3 mb-1 flex h-7 shrink-0 items-center gap-1.5 rounded-lg bg-surface px-2">
          <Search className="size-3 shrink-0 text-foreground-subtlest" />
          <input
            autoFocus
            data-testid="sidebar-search-input"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={formatMsg(locale, 'sidebar.search')}
            className="min-w-0 flex-1 bg-transparent text-ui-sm text-foreground placeholder-foreground-subtlest"
          />
          {search && (
            <button
              type="button"
              onClick={() => setSearch('')}
              className="flex size-4 items-center justify-center rounded text-foreground-subtlest hover:text-foreground"
            >
              <X className="size-3" />
            </button>
          )}
        </div>
      )}

      {/* Task Sections */}
      <div className="flex-1 space-y-3 overflow-y-auto px-2 py-1">
        {effectiveRunnerFilter === 'active' ? (
          attentionSessions.length === 0 ? (
            <div className="px-3 py-6 text-center text-ui-sm text-foreground-subtlest">
              {formatMsg(locale, 'taskList.noTasks')}
            </div>
          ) : (
            <div data-testid="sidebar-active-section" className="space-y-0.5">
              <div className="px-2 pb-1 text-[11px] font-medium text-foreground-subtlest">
                {formatMsg(locale, 'sidebar.activeSection')}
              </div>
              {attentionSessions.map((s) => renderSessionRow(s, false, formatSessionContext(s)))}
            </div>
          )
        ) : (
          <>
            {pinnedSessions.length > 0 && (
              <div className="space-y-0.5">
                <div className="px-2 pb-1 text-[11px] font-medium text-foreground-subtlest">
                  {formatMsg(locale, 'taskList.pinnedSection')}
                </div>
                {pinnedSessions.map(renderPinnedRow)}
              </div>
            )}

            {groupMode === 'recent' ? (
              recentBuckets.length === 0 ? (
                pinnedSessions.length === 0 && (
                  <div className="px-3 py-6 text-center text-ui-sm text-foreground-subtlest">
                    {formatMsg(locale, 'taskList.noTasks')}
                  </div>
                )
              ) : (
                <div data-testid="sidebar-recent-view" className="space-y-3">
                  {recentBuckets.map((bucket) => (
                    <div key={bucket.key} className="space-y-0.5">
                      <div className="px-2 pb-0.5 text-[11px] font-medium text-foreground-subtlest">
                        {bucket.label}
                      </div>
                      {bucket.sessions.map((s) => renderSessionRow(s, false, formatSessionContext(s)))}
                    </div>
                  ))}
                </div>
              )
            ) : groups.length === 0 ? (
              pinnedSessions.length === 0 && (
                <div className="px-3 py-6 text-center text-ui-sm text-foreground-subtlest">
                  {formatMsg(locale, 'taskList.noTasks')}
                </div>
              )
            ) : (
              <div className="space-y-1">
                {pinnedSessions.length > 0 && (
                  <div className="px-2 pb-0.5 text-[11px] font-medium text-foreground-subtlest">
                    {formatMsg(locale, 'sidebar.projects')}
                  </div>
                )}
                {groups.map((grp, idx) => renderGroup(grp, idx))}
              </div>
            )}
          </>
        )}
      </div>
          </>
        );
      })()}
        </div>
      </div>

      <SessionImportModal
        open={importModalOpen}
        defaultRunnerId={
          effectiveRunnerFilter !== 'all'
            ? effectiveRunnerFilter
            : selectedRunnerId || runners.find((r) => r.status === 'online')?.id || ''
        }
        onClose={() => setImportModalOpen(false)}
        onImported={(sessionId) => {
          void refreshInitialData().then(() => {
            if (sessionId) {
              void selectSession(sessionId);
            }
          });
        }}
      />
    </aside>
  );
}
