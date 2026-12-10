import {
  Activity,
  Archive,
  ArrowLeft,
  ArrowRight,
  Blocks,
  Bot,
  CalendarClock,
  Check,
  ChevronRight,
  CirclePlus,
  CloudOff,
  ExternalLink,
  Folder,
  Globe,
  Laptop,
  Layers,
  ListTodo,
  LoaderCircle,
  MessageSquare,
  PanelLeftClose,
  Pencil,
  Pin,
  Plus,
  Search,
  Server,
  Settings,
  ShieldCheck,
  Upload,
  X,
  Zap,
} from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { apiFetch } from '../core/protocol';
import { getRunnerTint } from '../core/runnerColors';
import { useNexStore } from '../core/store';
import { SessionRecord, TeamMailRecord, TeamTaskRecord } from '../core/types';
import { formatMsg, formatRelativeTimeShort } from '../i18n/messages';

function projectLeaf(workspacePath: string, fallback: string): string {
  return workspacePath.split(/[\\/]/).filter(Boolean).pop() || fallback;
}

const FADE_MASK = {
  WebkitMaskImage: 'linear-gradient(to right, black 82%, transparent 100%)',
  maskImage: 'linear-gradient(to right, black 82%, transparent 100%)',
};

const TASKS_PER_PROJECT = 4;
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
        className={`nex-running-dots shrink-0 text-foreground-subtle ${className}`.trim()}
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
      ? 'animate-pulse bg-amber-500'
      : indicator === 'unread'
        ? 'bg-brand-blue'
        : 'bg-destructive';

  return (
    <span
      data-testid={`session-status-dot-${sessionId}`}
      data-status={indicator}
      className={`size-1.5 shrink-0 rounded-full ${toneClass} ${className}`.trim()}
    />
  );
}

function PinnedLeadingSlot({ sessionId, status }: { sessionId: string; status: string }) {
  const indicator = useSessionIndicator(sessionId, status);
  if (indicator === 'idle') {
    return <Pin className="size-3.5" />;
  }
  return (
    <>
      <SessionStatusDot sessionId={sessionId} status={status} className="group-hover:hidden" />
      <Pin className="hidden size-3.5 group-hover:block" />
    </>
  );
}

export function ProjectSidebar() {
  const locale = useNexStore((s) => s.locale);
  const runnerBadgeStyle = useNexStore((s) => s.preferences.runner_badge_style || 'tinted');
  const runnerOrder = useNexStore((s) => s.preferences.runner_order);
  const [draggingRunnerId, setDraggingRunnerId] = useState<string | null>(null);
  const [dragOverRunnerId, setDragOverRunnerId] = useState<string | null>(null);
  const mainView = useNexStore((s) => s.mainView);
  const settingsSection = useNexStore((s) => s.settingsSection);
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
  const openSettings = useNexStore((s) => s.openSettings);
  const closeSettings = useNexStore((s) => s.closeSettings);
  const openServerConnect = useNexStore((s) => s.openServerConnect);
  const connectToServer = useNexStore((s) => s.connectToServer);
  const connectPairedHost = useNexStore((s) => s.connectPairedHost);
  const useLocalDesktopMode = useNexStore((s) => s.useLocalDesktopMode);
  const hostInfo = useNexStore((s) => s.hostInfo);
  const activeServerUrl = useNexStore((s) => s.activeServerUrl);
  const [serverMenuOpen, setServerMenuOpen] = useState(false);
  const [serverMenuPos, setServerMenuPos] = useState<{ left: number; bottom: number } | null>(null);
  const [switchingServerKey, setSwitchingServerKey] = useState('');
  const serverMenuRef = useRef<HTMLDivElement | null>(null);
  const serverBtnRef = useRef<HTMLButtonElement | null>(null);
  const setQuickSearchOpen = useNexStore((s) => s.setQuickSearchOpen);
  const selectedRunnerId = useNexStore((s) => s.selectedRunnerId);
  const refreshInitialData = useNexStore((s) => s.refreshInitialData);
  const importFileRef = useRef<HTMLInputElement | null>(null);

  const handleImportSessionFile = async (file: File) => {
    try {
      const text = await file.text();
      const parsed = JSON.parse(text) as Record<string, unknown>;
      const targetRunnerId =
        effectiveRunnerFilter !== 'all'
          ? effectiveRunnerFilter
          : selectedRunnerId || runners.find((r) => r.status === 'online')?.id || '';
      const res = await apiFetch<{ ok?: boolean; session?: SessionRecord }>('/api/v1/sessions/import', {
        method: 'POST',
        body: JSON.stringify({
          ...parsed,
          target_runner_id: targetRunnerId || undefined,
        }),
      });
      await refreshInitialData();
      if (res?.session?.id) {
        void selectSession(res.session.id);
      }
    } catch {
      // ignore invalid file
    }
  };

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
  const handleOpenSettings = (section?: 'automations' | 'plugins') => {
    openSettings(section);
    maybeCollapseOnMobile();
  };

  const [search, setSearch] = useState('');
  const [searchOpen, setSearchOpen] = useState(false);
  const [selectedRunnerFilter, setSelectedRunnerFilter] = useState<string>('all');
  const [groupMode, setGroupMode] = useState<'project' | 'recent'>(() => readPersistedGroupMode());
  const [expandedGroups, setExpandedGroups] = useState<Record<string, boolean>>({});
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
      const key = `${sess.runner_id}::${sess.workspace_path || ''}`;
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
          workspacePath: sess.workspace_path || '',
          name: projectLeaf(sess.workspace_path || '', sess.runner_id || 'Workspace'),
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
      if (b.latestAt !== a.latestAt) return b.latestAt - a.latestAt;
      return a.name.localeCompare(b.name) || a.runnerName.localeCompare(b.runnerName);
    });
  }, [filteredSessions, pinnedSessionIds, runnerById]);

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
    const children = childSessionsByParent[sess.id] || [];
    const hasCrossRunnerChild = children.some(
      (ch) => Boolean(ch.runner_id && sess.runner_id && ch.runner_id !== sess.runner_id),
    );
    const showTeamBadge = children.length > 0 && (Boolean(sess.has_teamwork) || hasCrossRunnerChild);
    const activeChildrenCount = children.filter((ch) => {
      const st = streams[ch.id];
      return st ? st.running : ch.status === 'running';
    }).length;

    return (
      <div
        key={sess.id}
        data-testid={`session-row-${sess.id}`}
        onClick={() => handleSelectSession(sess.id)}
        className={`group relative flex cursor-pointer items-center justify-between gap-2 rounded-lg pr-2 transition-colors ${
          contextLabel ? 'min-h-8 py-1.5' : 'h-8'
        } ${indent ? 'pl-6' : 'pl-2'} ${
          active ? 'bg-selected font-medium text-foreground' : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
        }`}
      >
        {indent && (
          <span className="pointer-events-none absolute left-2 flex w-4 items-center justify-center">
            <SessionStatusDot sessionId={sess.id} status={sess.status} />
          </span>
        )}
        <span className="flex min-w-0 flex-1 items-center gap-1.5">
          {!indent && <SessionStatusDot sessionId={sess.id} status={sess.status} />}
          <span className="min-w-0 flex-1">
            <span className="block overflow-hidden whitespace-nowrap text-ui-base" style={FADE_MASK}>
              {sess.title}
            </span>
            {contextLabel && (
              <span className="block truncate text-[11px] leading-tight text-foreground-subtlest">
                {contextLabel}
              </span>
            )}
          </span>
        </span>

        <span className="flex shrink-0 items-center gap-1.5 text-ui-xs tabular-nums text-foreground-subtlest">
          {showTeamBadge && (
            <button
              type="button"
              data-testid={`session-team-badge-${sess.id}`}
              onClick={(e) => {
                e.stopPropagation();
                setDrillDownParentId(sess.id);
              }}
              className={`inline-flex items-center gap-0.5 rounded px-1.5 py-0.5 text-[10px] font-medium transition-colors ${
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
          <span className="group-hover:hidden">
            {formatRelativeTimeShort(sess.last_active_at || sess.updated_at, locale)}
          </span>
        </span>

        <div className="hidden shrink-0 items-center gap-0.5 group-hover:flex">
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

    return (
      <div
        key={sess.id}
        data-testid={`session-row-${sess.id}`}
        onClick={() => handleSelectSession(sess.id)}
        className={`group flex h-8 cursor-pointer items-center justify-between gap-2 rounded-lg px-2 transition-colors ${
          active ? 'bg-selected font-medium text-foreground' : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
        }`}
      >
        <span className="flex min-w-0 flex-1 items-center gap-2">
          <button
            type="button"
            title={formatMsg(locale, 'taskList.unpin')}
            onClick={(e) => {
              e.stopPropagation();
              togglePinSession(sess.id);
            }}
            className="flex size-4 shrink-0 items-center justify-center text-foreground-subtle transition-colors hover:text-foreground"
          >
            <PinnedLeadingSlot sessionId={sess.id} status={sess.status} />
          </button>
          <span className="min-w-0 flex-1 overflow-hidden whitespace-nowrap text-ui-base" style={FADE_MASK}>
            {sess.title}
          </span>
        </span>

        <span className="flex shrink-0 items-center text-ui-xs tabular-nums text-foreground-subtlest">
          {formatRelativeTimeShort(sess.last_active_at || sess.updated_at, locale)}
        </span>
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
    const showAll = Boolean(expandedGroups[group.key]);
    const shown = showAll ? group.sessions : group.sessions.slice(0, TASKS_PER_PROJECT);
    const remainingCount = group.sessions.length - TASKS_PER_PROJECT;
    const hasMore = remainingCount > 0;

    return (
      <div key={group.key} className="space-y-0.5">
        <div
          data-testid={`project-group-${group.key}`}
          data-collapsed={collapsed ? 'true' : 'false'}
          className="group flex h-8 cursor-pointer items-center justify-between gap-1.5 rounded-lg px-2 transition-colors hover:bg-hover"
          onClick={() => setGroupOpenOverrides((p) => ({ ...p, [group.key]: collapsed }))}
        >
          <span className="flex min-w-0 flex-1 items-center gap-1.5 text-ui-base text-foreground">
            <ChevronRight
              className={`size-3 shrink-0 text-foreground-subtlest transition-transform duration-150 ${
                expanded ? 'rotate-90' : ''
              }`}
            />
            <Folder className="size-3.5 shrink-0 text-foreground-subtle transition-transform duration-150 group-hover:scale-105" />
            <span className="truncate">{group.name}</span>
            {effectiveRunnerFilter === 'all' && group.runnerName && (
              <span
                data-testid={`project-runner-badge-${group.key}`}
                title={group.workspacePath ? `${group.runnerName}: ${group.workspacePath}` : group.runnerName}
                className={`inline-flex max-w-[96px] shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[11px] leading-tight ${
                  getRunnerTint(group.runnerId, group.runnerStatus, runnerBadgeStyle, runnerById.get(group.runnerId)?.color).badge
                }`}
              >
                {group.runnerStatus === 'offline' && (
                  <CloudOff
                    data-testid={`project-runner-offline-${group.key}`}
                    className="size-3 shrink-0 text-foreground-subtlest"
                  />
                )}
                <span className="truncate">{group.runnerName}</span>
              </span>
            )}
          </span>
          <div className="flex shrink-0 items-center">
            {collapsed && group.sessions.length > 0 && (
              <span className="flex items-center gap-1 px-1 text-ui-xs tabular-nums text-foreground-subtlest group-hover:hidden">
                {group.sessions.some((s) => isSessionAttention(s)) && (
                  <span className="size-1.5 rounded-full bg-success animate-pulse" />
                )}
                {group.sessions.length}
              </span>
            )}
            <button
              type="button"
              title={formatMsg(locale, 'sidebar.newTask')}
              onClick={(e) => {
                e.stopPropagation();
                handleStartNewSession(group.runnerId, group.workspacePath);
              }}
              className="flex size-5 shrink-0 items-center justify-center rounded-md text-foreground-subtle opacity-0 transition-all hover:bg-selected hover:text-foreground group-hover:opacity-100"
            >
              <Plus className="size-3.5" />
            </button>
          </div>
        </div>

        <div className="nex-collapsible" data-open={expanded}>
          <div className="nex-collapsible-inner">
            <div className="space-y-0.5">
              {group.sessions.length === 0 ? (
                <button
                  type="button"
                  onClick={() => handleStartNewSession(group.runnerId, group.workspacePath)}
                  className="flex h-8 w-full items-center gap-2 rounded-lg pl-5 pr-2 text-left text-ui-sm text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground-subtle"
                >
                  <Plus className="size-3.5 shrink-0" />
                  <span className="truncate">{formatMsg(locale, 'sidebar.newTask')}</span>
                </button>
              ) : (
                shown.map((s) => renderSessionRow(s))
              )}

              {hasMore && (
                <button
                  type="button"
                  onClick={() => setExpandedGroups((p) => ({ ...p, [group.key]: !p[group.key] }))}
                  className="flex h-7 w-full items-center rounded-lg pl-6 pr-2 text-left text-ui-xs text-foreground-subtlest transition-colors hover:text-foreground-subtle"
                >
                  {showAll
                    ? formatMsg(locale, 'sidebar.showLess')
                    : formatMsg(locale, 'sidebar.showMoreCount', { count: remainingCount })}
                </button>
              )}
            </div>
          </div>
        </div>
      </div>
    );
  };

  useEffect(() => {
    if (!serverMenuOpen) return;
    const onPointerDown = (e: MouseEvent) => {
      const target = e.target as Node;
      if (
        serverMenuRef.current &&
        !serverMenuRef.current.contains(target) &&
        (!serverBtnRef.current || !serverBtnRef.current.contains(target))
      ) {
        setServerMenuOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setServerMenuOpen(false);
    };
    document.addEventListener('mousedown', onPointerDown);
    document.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('mousedown', onPointerDown);
      document.removeEventListener('keydown', onKeyDown);
    };
  }, [serverMenuOpen]);

  const serverMenuItems = useMemo(() => {
    if (!hostInfo) return [];
    const items: Array<{
      key: string;
      kind: 'local' | 'remote' | 'paired';
      label: string;
      sublabel?: string;
      active: boolean;
      url?: string;
      nodeId?: string;
    }> = [];
    if (hostInfo.supports_local_mode) {
      items.push({
        key: 'local',
        kind: 'local',
        label: formatMsg(locale, 'settings.connection.localMode'),
        active: hostInfo.connection_mode === 'local',
      });
    }
    const seenUrls = new Set<string>();
    const addRemote = (raw?: string) => {
      const u = (raw || '').trim().replace(/\/+$/, '');
      if (!u || seenUrls.has(u)) return;
      seenUrls.add(u);
      const display = u.replace(/^https?:\/\//i, '');
      const curNorm = (activeServerUrl || '').trim().replace(/\/+$/, '');
      items.push({
        key: `remote:${u}`,
        kind: 'remote',
        label: display,
        url: u,
        active: hostInfo.connection_mode === 'remote' && curNorm === u,
      });
    };
    if (hostInfo.connection_mode === 'remote' && activeServerUrl) {
      addRemote(activeServerUrl);
    }
    for (const r of hostInfo.recent_servers || []) {
      addRemote(r);
    }
    for (const p of hostInfo.paired_hosts || []) {
      items.push({
        key: `paired:${p.node_id}`,
        kind: 'paired',
        label: p.host_name || p.node_id,
        sublabel: p.last_transport || undefined,
        nodeId: p.node_id,
        active: hostInfo.connection_mode === 'paired' && hostInfo.active_node_id === p.node_id,
      });
    }
    return items;
  }, [hostInfo, activeServerUrl, locale]);

  const handleServerSwitchClick = () => {
    if (serverMenuItems.length > 1) {
      if (!serverMenuOpen && serverBtnRef.current) {
        const rect = serverBtnRef.current.getBoundingClientRect();
        const left = showLeftRail ? rect.right + 8 : Math.max(8, rect.left - 180);
        const bottom = Math.max(8, window.innerHeight - rect.bottom);
        setServerMenuPos({ left, bottom });
      }
      setServerMenuOpen((prev) => !prev);
    } else {
      openServerConnect();
    }
  };

  const handleSelectServerItem = async (item: (typeof serverMenuItems)[number]) => {
    if (switchingServerKey) return;
    if (item.active) {
      setServerMenuOpen(false);
      return;
    }
    setSwitchingServerKey(item.key);
    try {
      let res: { ok: boolean; error?: string } = { ok: false };
      if (item.kind === 'local') {
        res = await useLocalDesktopMode();
      } else if (item.kind === 'remote' && item.url) {
        res = await connectToServer(item.url);
      } else if (item.kind === 'paired' && item.nodeId) {
        res = await connectPairedHost(item.nodeId);
      }
      if (res.ok) {
        setServerMenuOpen(false);
      } else {
        setServerMenuOpen(false);
        openServerConnect();
      }
    } finally {
      setSwitchingServerKey('');
    }
  };

  const renderServerPopover = () => {
    if (!serverMenuOpen || serverMenuItems.length <= 1 || typeof document === 'undefined') return null;
    const style = serverMenuPos
      ? { left: `${serverMenuPos.left}px`, bottom: `${serverMenuPos.bottom}px` }
      : { left: '58px', bottom: '48px' };
    return createPortal(
      <div
        ref={serverMenuRef}
        data-testid="sidebar-server-popover"
        style={style}
        className="fixed z-50 w-56 rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-xl"
      >
        <div className="px-2 py-1 text-[11px] font-medium text-foreground-subtlest">
          {formatMsg(locale, 'settings.connection.switchServer')}
        </div>
        <div className="space-y-0.5">
          {serverMenuItems.map((item) => {
            const busy = switchingServerKey === item.key;
            return (
              <button
                key={item.key}
                type="button"
                data-testid={`sidebar-server-option-${item.key}`}
                disabled={Boolean(switchingServerKey)}
                onClick={() => void handleSelectServerItem(item)}
                className={`flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-ui-xs transition-colors hover:bg-hover disabled:opacity-60 ${
                  item.active ? 'bg-selected/70 font-medium text-foreground' : 'text-foreground-subtle hover:text-foreground'
                }`}
              >
                {busy ? (
                  <LoaderCircle className="size-3.5 shrink-0 animate-spin text-brand-blue" />
                ) : item.kind === 'local' ? (
                  <Laptop className="size-3.5 shrink-0 text-foreground-subtlest" />
                ) : item.kind === 'paired' ? (
                  <ShieldCheck className="size-3.5 shrink-0 text-success-surface-fg" />
                ) : (
                  <Globe className="size-3.5 shrink-0 text-brand-blue" />
                )}
                <span className="min-w-0 flex-1 truncate">{item.label}</span>
                {item.active && <Check className="size-3.5 shrink-0 text-brand-blue" />}
              </button>
            );
          })}
        </div>
        <div className="my-1 h-px bg-border/70" />
        <button
          type="button"
          data-testid="sidebar-server-add-btn"
          onClick={() => {
            setServerMenuOpen(false);
            openServerConnect();
          }}
          className="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-ui-xs text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
        >
          <Plus className="size-3.5 shrink-0" />
          <span>{formatMsg(locale, 'settings.connection.addServer')}</span>
        </button>
      </div>,
      document.body,
    );
  };

  const taskListLabel = formatMsg(locale, 'sidebar.taskList');
  const showLeftRail = runnerTabs.length > 1 || totalAttentionCount > 0;
  const serverSwitchTitle = hostInfo
    ? `${formatMsg(locale, 'settings.connection.switchServer')}${activeServerUrl ? ` · ${activeServerUrl}` : ''}`
    : '';

  return (
    <aside
      data-testid="project-sidebar"
      className="group/sidebar flex h-full w-full flex-col border-r border-border bg-sidebar text-foreground select-none"
    >
      {/* History Bar */}
      <div className="nex-drag-region nex-titlebar-inset-left flex h-10 shrink-0 items-center justify-between pr-3">
        <div className="nex-no-drag flex items-center gap-1">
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
          onClick={toggleSidebar}
          title={formatMsg(locale, 'sidePane.collapse')}
          className="nex-no-drag flex size-6 items-center justify-center rounded-md text-foreground-subtlest opacity-0 transition-colors hover:bg-hover hover:text-foreground-subtle focus-visible:opacity-100 group-hover/sidebar:opacity-100"
        >
          <PanelLeftClose className="size-3.5" />
        </button>
      </div>

      {/* Body: Left Icon Rail (All / Active / Runners) + Main Session List */}
      <div className="flex min-h-0 flex-1">
        {showLeftRail && (
          <nav
            data-testid="sidebar-runner-filter"
            aria-label={formatMsg(locale, 'sidebar.allRunners')}
            className="nex-no-scrollbar flex w-[50px] shrink-0 flex-col items-center gap-1.5 overflow-y-auto border-r border-border/60 bg-sidebar/60 px-1.5 py-2"
          >
            {/* All Chats */}
            <button
              type="button"
              data-testid="sidebar-runner-pill-all"
              title={formatMsg(locale, 'sidebar.allRunners')}
              onClick={() => setSelectedRunnerFilter('all')}
              className={`relative flex size-9 shrink-0 flex-col items-center justify-center rounded-xl transition-all ${
                effectiveRunnerFilter === 'all'
                  ? 'bg-background font-medium text-foreground shadow-[0_1px_2px_rgba(0,0,0,0.08)] ring-1 ring-border-hover'
                  : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
              }`}
            >
              <Layers className="size-4" />
            </button>

            {/* Active / Unread Filter */}
            <button
              type="button"
              data-testid="sidebar-runner-pill-active"
              title={formatMsg(locale, 'sidebar.activeSection')}
              onClick={() => setSelectedRunnerFilter(effectiveRunnerFilter === 'active' ? 'all' : 'active')}
              className={`relative flex size-9 shrink-0 flex-col items-center justify-center rounded-xl transition-all ${
                effectiveRunnerFilter === 'active'
                  ? 'bg-background font-medium text-foreground shadow-[0_1px_2px_rgba(0,0,0,0.08)] ring-1 ring-border-hover'
                  : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
              }`}
            >
              <Activity className={`size-4 ${totalAttentionCount > 0 ? 'text-success' : ''}`} />
              {totalAttentionCount > 0 && (
                <span
                  data-testid="sidebar-active-badge"
                  className="absolute -right-0.5 -top-0.5 flex h-4 min-w-4 items-center justify-center rounded-full bg-brand-blue px-1 text-[10px] font-semibold leading-none text-white tabular-nums"
                >
                  {totalAttentionCount > 99 ? '99+' : totalAttentionCount}
                </span>
              )}
            </button>

            {runnerTabs.length > 1 && <div className="my-0.5 h-px w-6 shrink-0 bg-border/70" />}

            {/* Runner Rail Tiles */}
            {runnerTabs.length > 1 &&
              runnerTabs.map((rt) => {
                const active = effectiveRunnerFilter === rt.id;
                const tint = getRunnerTint(rt.id, rt.status, runnerBadgeStyle, runnerById.get(rt.id)?.color);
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
                    className={`relative flex size-9 shrink-0 cursor-grab items-center justify-center rounded-xl px-1 text-[10.5px] leading-none ring-1 transition-all active:cursor-grabbing ${
                      active ? `font-semibold ${tint.active}` : `font-medium ${tint.idle}`
                    } ${rt.status === 'offline' ? 'opacity-55 grayscale' : ''} ${
                      draggingRunnerId === rt.id ? 'opacity-40 scale-95' : ''
                    } ${dragOverRunnerId === rt.id ? 'ring-2 ring-brand-blue ring-offset-1 ring-offset-sidebar' : ''}`}
                  >
                    <span className="truncate">{runnerShortLabel(rt.name)}</span>
                    {rt.attentionCount > 0 && (
                      <span className="absolute -right-0.5 -top-0.5 flex h-3.5 min-w-3.5 items-center justify-center rounded-full bg-brand-blue px-0.5 text-[9px] font-semibold leading-none text-white tabular-nums">
                        {rt.attentionCount > 9 ? '9+' : rt.attentionCount}
                      </span>
                    )}
                  </button>
                );
              })}

            <div className="flex-1" />

            {/* Server Switcher (desktop/native host only) above Settings, separated from Runner tiles */}
            {hostInfo && (
              <>
                <div className="my-0.5 h-px w-6 shrink-0 bg-border/70" />
                <div className="relative">
                  <button
                    ref={showLeftRail ? serverBtnRef : undefined}
                    type="button"
                    data-testid="sidebar-server-switch-btn"
                    onClick={handleServerSwitchClick}
                    title={serverSwitchTitle}
                    aria-label={formatMsg(locale, 'settings.connection.switchServer')}
                    className={`relative flex size-9 shrink-0 items-center justify-center rounded-xl transition-colors ${
                      serverMenuOpen
                        ? 'bg-selected text-foreground'
                        : hostInfo.connection_mode === 'remote' || hostInfo.connection_mode === 'paired'
                          ? 'text-brand-blue hover:bg-hover'
                          : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
                    }`}
                  >
                    <Server className="size-4" />
                  </button>
                </div>
              </>
            )}

            {/* Settings anchored at bottom of Rail */}
            <button
              type="button"
              data-testid="sidebar-settings-btn"
              onClick={() => (mainView === 'settings' ? closeSettings() : handleOpenSettings())}
              title={formatMsg(locale, mainView === 'settings' ? 'workspace.backToWorkspace' : 'settings.title')}
              className={`flex size-9 shrink-0 items-center justify-center rounded-xl transition-colors ${
                mainView === 'settings'
                  ? 'bg-selected text-foreground'
                  : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
              }`}
            >
              <Settings className="size-4" />
            </button>
          </nav>
        )}

        <div className="flex min-w-0 flex-1 flex-col">
      {(() => {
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
                        <span className="flex min-w-0 flex-1 items-center gap-1.5">
                          <SessionStatusDot sessionId={child.id} status={child.status} />
                          <Bot className="size-3 shrink-0 text-foreground-subtlest" />
                          <span className="truncate text-ui-sm">{child.title || child.agent_profile_slug || child.id}</span>
                        </span>
                        <span className="flex shrink-0 items-center gap-1">
                          <span className={`rounded px-1 py-0.5 font-mono text-[10px] leading-none ${rTint.badge}`}>
                            {rLabel}
                          </span>
                          <span className="text-[10px] tabular-nums text-foreground-subtlest group-hover:hidden">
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
                            className="hidden size-5 items-center justify-center rounded text-foreground-subtle transition-colors hover:bg-selected hover:text-foreground group-hover:flex"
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

      {/* Primary Navigation */}
      <div className="shrink-0 space-y-0.5 px-2 pb-2.5">
        <button
          type="button"
          data-testid="new-session-btn"
          onClick={() => {
            if (effectiveRunnerFilter !== 'all') {
              const targetRunner = runners.find((r) => r.id === effectiveRunnerFilter);
              handleStartNewSession(effectiveRunnerFilter, targetRunner?.workspace_default || '');
            } else {
              handleStartNewSession();
            }
          }}
          className="flex h-8 w-full items-center justify-between rounded-lg px-2.5 transition-colors hover:bg-hover"
        >
          <span className="flex items-center gap-2.5 text-ui-base font-normal text-foreground">
            <CirclePlus className="size-4 shrink-0" />
            <span className="truncate">{formatMsg(locale, 'sidebar.newTask')}</span>
          </span>
          <span className="shrink-0 text-ui-xs text-foreground-subtlest">⌘ N</span>
        </button>

        <button
          type="button"
          data-testid="open-command-palette-btn"
          onClick={() => setQuickSearchOpen(true)}
          className="flex h-8 w-full items-center justify-between rounded-lg px-2.5 transition-colors hover:bg-hover"
        >
          <span className="flex items-center gap-2.5 text-ui-base font-normal text-foreground">
            <Search className="size-4 shrink-0" />
            <span className="truncate">{formatMsg(locale, 'sidebar.searchCommands')}</span>
          </span>
          <span className="shrink-0 text-ui-xs text-foreground-subtlest">⌘ K</span>
        </button>

        <input
          ref={importFileRef}
          type="file"
          accept=".json,.nex.json,application/json"
          className="hidden"
          onChange={(e) => {
            const f = e.target.files?.[0];
            e.target.value = '';
            if (f) void handleImportSessionFile(f);
          }}
        />
        <button
          type="button"
          data-testid="import-session-btn"
          onClick={() => importFileRef.current?.click()}
          className="flex h-8 w-full items-center justify-between rounded-lg px-2.5 transition-colors hover:bg-hover"
        >
          <span className="flex items-center gap-2.5 text-ui-base font-normal text-foreground">
            <Upload className="size-4 shrink-0" />
            <span className="truncate">{formatMsg(locale, 'sidebar.importSession')}</span>
          </span>
        </button>

        <button
          type="button"
          onClick={() => handleOpenSettings('automations')}
          className={`flex h-8 w-full items-center gap-2.5 rounded-lg px-2.5 text-ui-base text-foreground transition-colors hover:bg-hover ${
            mainView === 'settings' && settingsSection === 'automations' ? 'bg-selected' : ''
          }`}
        >
          <CalendarClock className="size-4 shrink-0" />
          <span className="truncate">{formatMsg(locale, 'workspace.openScheduledSettings')}</span>
        </button>

        <button
          type="button"
          onClick={() => handleOpenSettings('plugins')}
          className={`flex h-8 w-full items-center gap-2.5 rounded-lg px-2.5 text-ui-base text-foreground transition-colors hover:bg-hover ${
            mainView === 'settings' && settingsSection === 'plugins' ? 'bg-selected' : ''
          }`}
        >
          <Blocks className="size-4 shrink-0" />
          <span className="truncate">{formatMsg(locale, 'workspace.openPluginsSettings')}</span>
        </button>
      </div>

      {/* Task List Header + Segmented View Switcher */}
      <div className="mx-2.5 flex shrink-0 items-center justify-between gap-2 border-t border-border/70 px-0.5 pb-1.5 pt-2.5">
        <span className="truncate text-ui-sm font-medium text-foreground-subtle">{taskListLabel}</span>
        <div className="flex shrink-0 items-center gap-1">
          <div className="inline-flex h-6 items-center rounded-md bg-selected/75 p-0.5 text-[11px]">
            <button
              type="button"
              data-testid="sidebar-mode-project"
              onClick={() => switchGroupMode('project')}
              className={`rounded-[4px] px-1.5 py-0.5 font-medium transition-all ${
                groupMode === 'project'
                  ? 'bg-background text-foreground shadow-[0_1px_2px_rgba(0,0,0,0.06)]'
                  : 'text-foreground-subtlest hover:text-foreground-subtle'
              }`}
            >
              {formatMsg(locale, 'sidebar.modeProject')}
            </button>
            <button
              type="button"
              data-testid="sidebar-mode-recent"
              onClick={() => switchGroupMode('recent')}
              className={`rounded-[4px] px-1.5 py-0.5 font-medium transition-all ${
                groupMode === 'recent'
                  ? 'bg-background text-foreground shadow-[0_1px_2px_rgba(0,0,0,0.06)]'
                  : 'text-foreground-subtlest hover:text-foreground-subtle'
              }`}
            >
              {formatMsg(locale, 'sidebar.modeRecent')}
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
            className={`flex size-6 items-center justify-center rounded-md transition-colors hover:bg-hover ${
              searchOpen ? 'bg-hover text-foreground' : 'text-foreground-subtlest hover:text-foreground-subtle'
            }`}
          >
            <Search className="size-3.5" />
          </button>
        </div>
      </div>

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
              <div className="px-2 pb-1 text-ui-xs font-medium text-foreground-subtlest">
                {formatMsg(locale, 'sidebar.activeSection')}
              </div>
              {attentionSessions.map((s) => renderSessionRow(s, false, formatSessionContext(s)))}
            </div>
          )
        ) : (
          <>
            {pinnedSessions.length > 0 && (
              <div className="space-y-0.5">
                <div className="px-2 pb-1 text-ui-xs font-medium text-foreground-subtlest">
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
                      <div className="px-2 pb-0.5 text-ui-xs font-medium text-foreground-subtlest">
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
                  <div className="px-2 pb-0.5 text-ui-xs font-medium text-foreground-subtlest">
                    {formatMsg(locale, 'sidebar.projects')}
                  </div>
                )}
                {groups.map((grp, idx) => renderGroup(grp, idx))}
              </div>
            )}
          </>
        )}
      </div>

      {/* Minimal Footer (only when left rail is hidden) */}
      {!showLeftRail && (
        <div className="flex h-11 shrink-0 items-center justify-end gap-1 px-3">
          {hostInfo && (
            <div className="relative">
              <button
                ref={!showLeftRail ? serverBtnRef : undefined}
                type="button"
                data-testid="sidebar-server-switch-btn"
                onClick={handleServerSwitchClick}
                title={serverSwitchTitle}
                aria-label={formatMsg(locale, 'settings.connection.switchServer')}
                className={`flex size-7 items-center justify-center rounded-lg transition-colors hover:bg-hover ${
                  serverMenuOpen
                    ? 'bg-selected text-foreground'
                    : hostInfo.connection_mode === 'remote' || hostInfo.connection_mode === 'paired'
                      ? 'text-brand-blue'
                      : 'text-foreground-subtle hover:text-foreground'
                }`}
              >
                <Server className="size-4" />
              </button>
            </div>
          )}
          <button
            type="button"
            data-testid="sidebar-settings-btn"
            onClick={() => (mainView === 'settings' ? closeSettings() : handleOpenSettings())}
            title={formatMsg(locale, mainView === 'settings' ? 'workspace.backToWorkspace' : 'settings.title')}
            className="flex size-7 items-center justify-center rounded-lg text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
          >
            <Settings className="size-4" />
          </button>
        </div>
      )}
          </>
        );
      })()}
        </div>
      </div>
      {renderServerPopover()}
    </aside>
  );
}
