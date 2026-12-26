import {
  Check,
  ChevronDown,
  Folder,
  FolderOpen,
  FolderPlus,
  RotateCcw,
  Search,
  Server,
  X,
} from 'lucide-react';
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { getRunnerTint, hideLocalRunnerLabel } from '../core/runnerColors';
import { useNexStore } from '../core/store';
import type { RunnerRecord } from '../core/types';
import { formatMsg } from '../i18n/messages';
import { DirectoryBrowserModal } from './DirectoryBrowserModal';
import { resolveCanonicalProjectPath } from './runnerWorkspaces';

function folderLeafName(pathText: string): string {
  return pathText.split(/[\\/]/).filter(Boolean).pop() || pathText;
}

export function RunnerPillBar({
  runners,
  value,
  onChange,
  disabled = false,
  className = '',
  testIdPrefix = 'runner-pill-bar',
}: {
  runners: RunnerRecord[];
  value: string;
  onChange: (runnerId: string) => void;
  disabled?: boolean;
  className?: string;
  testIdPrefix?: string;
}) {
  if (runners.length <= 1) return null;

  return (
    <div
      data-testid={testIdPrefix}
      className={`flex items-center gap-1.5 overflow-x-auto border-b border-border bg-popover-header/60 px-5 py-2 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden ${className}`}
    >
      <Server className="size-3.5 shrink-0 text-foreground-subtlest" />
      {runners.map((r) => {
        const active = r.id === value;
        return (
          <button
            key={r.id}
            type="button"
            disabled={disabled}
            data-testid={`${testIdPrefix}-pill-${r.id}`}
            onClick={() => onChange(r.id)}
            className={`flex h-6 shrink-0 items-center gap-1.5 rounded-full px-2.5 text-ui-xs transition-colors disabled:opacity-50 ${
              active
                ? 'bg-selected font-medium text-foreground'
                : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
            }`}
          >
            <span
              className={`size-1.5 rounded-full ${
                r.status === 'online' ? 'bg-success' : 'bg-foreground-subtlest'
              }`}
            />
            <span>{r.name || r.id}</span>
          </button>
        );
      })}
    </div>
  );
}

export interface WorkspacePickerProps {
  value: string;
  runnerId?: string;
  placeholder: string;
  clearLabel?: string;
  disabled?: boolean;
  onSelect: (runnerId: string, path: string) => void;
  onClear?: () => void;
  onBrowserOpenChange?: (open: boolean) => void;
  testId?: string;
}

export function WorkspacePicker({
  value,
  runnerId,
  placeholder,
  clearLabel,
  disabled = false,
  onSelect,
  onClear,
  onBrowserOpenChange,
  testId = 'workspace-picker',
}: WorkspacePickerProps) {
  const locale = useNexStore((s) => s.locale);
  const runners = useNexStore((s) => s.runners);
  const sessions = useNexStore((s) => s.sessions);
  const recentWorkspaces = useNexStore((s) => s.recentWorkspaces);
  const worktrees = useNexStore((s) => s.worktrees);
  const runnerBadgeStyle = useNexStore((s) => s.preferences.runner_badge_style);

  const [menuOpen, setMenuOpen] = useState(false);
  const [dirBrowserOpen, setDirBrowserOpen] = useState(false);
  const [searchQuery, setSearchQuery] = useState('');
  const [popoverRect, setPopoverRect] = useState<{ top: number; left: number; width: number } | null>(null);

  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const popoverRef = useRef<HTMLDivElement | null>(null);

  const runnerById = useMemo(() => new Map(runners.map((r) => [r.id, r])), [runners]);

  const setBrowserOpen = (next: boolean) => {
    setDirBrowserOpen(next);
    onBrowserOpenChange?.(next);
  };

  useEffect(() => {
    return () => {
      onBrowserOpenChange?.(false);
    };
  }, [onBrowserOpenChange]);

  const knownProjects = useMemo(() => {
    const items: Array<{
      key: string;
      runnerId: string;
      runnerName: string;
      path: string;
      folderName: string;
    }> = [];
    const seen = new Set<string>();
    const lookupOpts = { worktrees, sessions };

    const add = (rid: string, path: string) => {
      const cleanPath = resolveCanonicalProjectPath(path, rid, lookupOpts);
      if (!rid || !cleanPath) return;
      const key = `${rid}::${cleanPath}`;
      if (seen.has(key)) return;
      seen.add(key);
      const r = runnerById.get(rid);
      items.push({
        key,
        runnerId: rid,
        runnerName: r?.name || rid,
        path: cleanPath,
        folderName: folderLeafName(cleanPath),
      });
    };

    for (const rw of recentWorkspaces) {
      add(rw.runnerId, rw.path);
    }
    for (const r of runners) {
      if (r.workspace_default) add(r.id, r.workspace_default);
    }
    for (const sess of sessions) {
      const projPath = sess.project_path || sess.workspace_path;
      if (sess.runner_id && projPath) add(sess.runner_id, projPath);
    }

    // Prioritize projects on the currently active runner while keeping other runners accessible.
    if (runnerId) {
      items.sort((a, b) => {
        const aMatch = a.runnerId === runnerId ? 0 : 1;
        const bMatch = b.runnerId === runnerId ? 0 : 1;
        return aMatch - bMatch;
      });
    }
    return items;
  }, [recentWorkspaces, runnerById, runnerId, runners, sessions, worktrees]);

  const filteredProjects = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    if (!q) return knownProjects;
    return knownProjects.filter(
      (p) =>
        p.folderName.toLowerCase().includes(q) ||
        p.path.toLowerCase().includes(q) ||
        p.runnerName.toLowerCase().includes(q),
    );
  }, [knownProjects, searchQuery]);

  const updatePopoverPosition = () => {
    const el = triggerRef.current;
    if (!el) return;
    const rect = el.getBoundingClientRect();
    const width = Math.max(rect.width, 320);
    const maxLeft = typeof window !== 'undefined' ? Math.max(8, window.innerWidth - width - 8) : rect.left;
    setPopoverRect({
      top: rect.bottom + 6,
      left: Math.min(Math.max(8, rect.left), maxLeft),
      width,
    });
  };

  useLayoutEffect(() => {
    if (!menuOpen) return;
    updatePopoverPosition();
  }, [menuOpen]);

  useEffect(() => {
    if (!menuOpen) return;
    const onPointerDown = (e: MouseEvent) => {
      const target = e.target as Node | null;
      if (
        target &&
        (triggerRef.current?.contains(target) || popoverRef.current?.contains(target))
      ) {
        return;
      }
      setMenuOpen(false);
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation();
        setMenuOpen(false);
      }
    };
    const onReposition = () => updatePopoverPosition();
    window.addEventListener('mousedown', onPointerDown);
    window.addEventListener('keydown', onKeyDown, true);
    window.addEventListener('resize', onReposition);
    return () => {
      window.removeEventListener('mousedown', onPointerDown);
      window.removeEventListener('keydown', onKeyDown, true);
      window.removeEventListener('resize', onReposition);
    };
  }, [menuOpen]);

  const selectedRunner = runnerId ? runnerById.get(runnerId) : undefined;
  const selectedRunnerTint = selectedRunner
    ? getRunnerTint(selectedRunner.id, selectedRunner.status, runnerBadgeStyle, selectedRunner.color)
    : null;
  const showRunnerBadge = !hideLocalRunnerLabel(runners, selectedRunner?.id) && Boolean(selectedRunner && selectedRunnerTint && value);

  const popoverNode =
    menuOpen && popoverRect ? (
      <div
        ref={popoverRef}
        data-testid={`${testId}-menu`}
        style={{
          position: 'fixed',
          top: popoverRect.top,
          left: popoverRect.left,
          width: popoverRect.width,
        }}
        className="z-[60] flex max-w-[calc(100vw-1rem)] flex-col overflow-hidden rounded-xl border border-border bg-popover text-foreground shadow-xl"
      >
        {/* Search Projects */}
        <div className="flex items-center gap-2 border-b border-border px-3 py-2">
          <Search className="size-3.5 shrink-0 text-foreground-subtlest" />
          <input
            value={searchQuery}
            onChange={(e) => setSearchQuery(e.target.value)}
            placeholder={formatMsg(locale, 'dirBrowser.searchProjects')}
            className="min-w-0 flex-1 bg-transparent text-ui-sm text-foreground enabled:placeholder:text-nex-helper focus:outline-none"
          />
          {searchQuery ? (
            <button
              type="button"
              onClick={() => setSearchQuery('')}
              className="text-foreground-subtlest hover:text-foreground"
            >
              <X className="size-3.5" />
            </button>
          ) : null}
        </div>

        {/* Known & Recent Projects */}
        <div className="max-h-56 overflow-y-auto p-1">
          {onClear && !searchQuery.trim() ? (
            <button
              type="button"
              data-testid={`${testId}-keep-original`}
              onClick={() => {
                onClear();
                setSearchQuery('');
                setMenuOpen(false);
              }}
              className={`mb-1 flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-ui-sm transition-colors hover:bg-menu-hover ${
                !value ? 'bg-accent-soft/70' : ''
              }`}
            >
              <RotateCcw className="size-3.5 shrink-0 text-foreground-subtle" />
              <span className="min-w-0 flex-1 truncate font-medium text-foreground">
                {clearLabel || placeholder}
              </span>
              {!value ? <Check className="size-3.5 shrink-0 text-accent" /> : null}
            </button>
          ) : null}

          {runners.length === 0 ? (
            <div className="px-2 py-3 text-center text-ui-sm text-foreground-subtlest">
              {formatMsg(locale, 'dirBrowser.noRunner')}
            </div>
          ) : filteredProjects.length === 0 ? (
            <div className="px-2 py-3 text-center text-ui-sm text-foreground-subtlest">
              {formatMsg(locale, 'chat.noMatchingProjects')}
            </div>
          ) : (
            filteredProjects.map((proj) => {
              const active = proj.path === value && (!runnerId || proj.runnerId === runnerId);
              const projRunner = runnerById.get(proj.runnerId);
              const projTint = getRunnerTint(
                proj.runnerId,
                projRunner?.status,
                runnerBadgeStyle,
                projRunner?.color,
              );
              return (
                <button
                  key={proj.key}
                  type="button"
                  data-testid={`${testId}-option-${proj.folderName}`}
                  onClick={() => {
                    onSelect(proj.runnerId, proj.path);
                    setSearchQuery('');
                    setMenuOpen(false);
                  }}
                  className={`flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-ui-sm transition-colors hover:bg-menu-hover ${
                    active ? 'bg-accent-soft/70' : ''
                  }`}
                >
                  <Folder className="size-3.5 shrink-0 text-foreground-subtle" />
                  <span className="min-w-0 flex-1">
                    <span className="flex items-center gap-1.5">
                      <span className="truncate font-medium text-foreground">{proj.folderName}</span>
                      {!hideLocalRunnerLabel(runners, proj.runnerId) && proj.runnerName ? (
                        <span
                          className={`shrink-0 rounded px-1.5 py-px text-[10px] font-medium leading-tight ${projTint.badge}`}
                        >
                          {proj.runnerName}
                        </span>
                      ) : null}
                    </span>
                    <span className="block truncate font-mono text-ui-xs text-foreground-subtlest">
                      {proj.path}
                    </span>
                  </span>
                  {active ? <Check className="size-3.5 shrink-0 text-accent" /> : null}
                </button>
              );
            })
          )}
        </div>

        {/* Browse & Choose Folder Action (DirectoryBrowserModal) */}
        <div className="border-t border-border p-1">
          <button
            type="button"
            data-testid={`${testId}-choose-folder-btn`}
            disabled={runners.length === 0}
            onClick={() => {
              setMenuOpen(false);
              setBrowserOpen(true);
            }}
            className="flex h-8 w-full items-center gap-2 rounded-lg px-2.5 text-left text-ui-sm font-medium text-foreground transition-colors hover:bg-menu-hover disabled:opacity-40"
          >
            <FolderPlus className="size-4 shrink-0 text-foreground-subtle" />
            <span>{formatMsg(locale, 'dirBrowser.chooseFolder')}</span>
          </button>
        </div>
      </div>
    ) : null;

  return (
    <div className="flex items-center gap-1.5">
      <button
        ref={triggerRef}
        type="button"
        disabled={disabled}
        data-testid={`${testId}-trigger`}
        title={value || placeholder}
        onClick={() => setMenuOpen((prev) => !prev)}
        className="flex h-9 min-w-0 flex-1 items-center gap-2 rounded-lg border border-border bg-input px-3 text-left text-ui-sm transition-colors hover:border-border-hover hover:bg-hover/50 disabled:opacity-50"
      >
        <Folder
          className={`size-3.5 shrink-0 ${value ? 'text-accent/80' : 'text-foreground-subtlest'}`}
        />
        {value ? (
          <span className="flex min-w-0 flex-1 items-center gap-1.5">
            {showRunnerBadge && selectedRunner && selectedRunnerTint ? (
              <span
                className={`inline-flex shrink-0 items-center rounded px-1.5 py-px text-[10px] font-medium leading-tight ${selectedRunnerTint.badge}`}
              >
                {selectedRunner.name}
              </span>
            ) : null}
            <span className="shrink-0 font-medium text-foreground">{folderLeafName(value)}</span>
            <span className="min-w-0 truncate font-mono text-ui-xs text-foreground-subtlest">
              {value}
            </span>
          </span>
        ) : (
          <span className="min-w-0 flex-1 truncate text-foreground-subtle">{placeholder}</span>
        )}
        <ChevronDown
          className={`size-3.5 shrink-0 text-foreground-subtle transition-transform duration-150 ${
            menuOpen ? 'rotate-180' : ''
          }`}
        />
      </button>

      {value && onClear ? (
        <button
          type="button"
          disabled={disabled}
          data-testid={`${testId}-clear-btn`}
          aria-label={clearLabel || formatMsg(locale, 'common.close')}
          title={clearLabel || formatMsg(locale, 'common.close')}
          onClick={onClear}
          className="flex size-9 shrink-0 items-center justify-center rounded-lg border border-border bg-surface text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground disabled:opacity-50"
        >
          <X className="size-3.5" />
        </button>
      ) : null}

      <button
        type="button"
        disabled={disabled || runners.length === 0}
        data-testid={`${testId}-browse-btn`}
        title={formatMsg(locale, 'dirBrowser.chooseFolder')}
        onClick={() => {
          setMenuOpen(false);
          setBrowserOpen(true);
        }}
        className="inline-flex h-9 shrink-0 items-center gap-1.5 rounded-lg border border-border bg-surface px-2.5 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
      >
        <FolderOpen className="size-3.5 text-foreground-subtle" />
        <span className="hidden sm:inline">{formatMsg(locale, 'dirBrowser.chooseFolder')}</span>
      </button>

      {popoverNode && (typeof document !== 'undefined' ? createPortal(popoverNode, document.body) : popoverNode)}

      <DirectoryBrowserModal
        open={dirBrowserOpen}
        initialRunnerId={runnerId || runners[0]?.id}
        initialPath={value || runners.find((r) => r.id === runnerId)?.workspace_default || ''}
        onSelect={(rid, pickedPath) => {
          onSelect(rid, pickedPath);
          setBrowserOpen(false);
        }}
        onClose={() => setBrowserOpen(false)}
      />
    </div>
  );
}
