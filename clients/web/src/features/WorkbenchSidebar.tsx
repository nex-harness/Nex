import {
  AlertCircle,
  Bot,
  Check,
  ChevronDown,
  ChevronRight,
  FileCode,
  FileDiff,
  Folder,
  FolderOpen,
  GitBranch,
  GitCommitHorizontal,
  Globe,
  Loader2,
  Maximize2,
  MessageSquare,
  MessageSquareText,
  Minimize2,
  Minus,
  Monitor,
  PanelRightClose,
  Plus,
  Puzzle,
  RefreshCw,
  RotateCcw,
  SquareTerminal,
  X,
} from 'lucide-react';
import { memo, type ReactNode, useCallback, useEffect, useRef, useState } from 'react';
import { useNexStore } from '../core/store';
import { AppPluginRecord, DirEntry, FilePreview, GitFileChange, WorkbenchTab, WorkbenchTabKind } from '../core/types';
import { wsClient } from '../core/wsClient';
import { formatMsg, type LocaleCode } from '../i18n/messages';
import { GhosttyTerminal } from './GhosttyTerminal';
import { BrowserTabPanel } from './BrowserTabPanel';
import { ComputerTabPanel } from './ComputerTabPanel';
import { highlightSourceLine, MarkdownRenderer } from './MarkdownRenderer';
import { PluginHostFrame } from './PluginHostFrame';
import { SubagentPanel } from './SubagentPanel';

const TAB_ICON: Record<WorkbenchTabKind, ReactNode> = {
  new_tab: <Plus className="size-3.5" />,
  files: <Folder className="size-3.5" />,
  file_preview: <FileCode className="size-3.5" />,
  review: <FileDiff className="size-3.5" />,
  terminal: <SquareTerminal className="size-3.5" />,
  side_chat: <MessageSquareText className="size-3.5" />,
  subagent: <Bot className="size-3.5" />,
  browser: <Globe className="size-3.5" />,
  computer: <Monitor className="size-3.5" />,
  plugin: <Puzzle className="size-3.5" />,
};

export function WorkbenchSidebar() {
  const rightTabs = useNexStore((s) => s.rightTabs);
  const activeRightTabId = useNexStore((s) => s.activeRightTabId);
  const selectedRunnerId = useNexStore((s) => s.selectedRunnerId);
  const wsConnected = useNexStore((s) => s.wsConnected);
  const gitSummary = useNexStore((s) => s.gitSummary);
  const gitDiffLoading = useNexStore((s) => s.gitDiffLoading);
  const locale = useNexStore((s) => s.locale);
  const appPlugins = useNexStore((s) => s.appPlugins);
  const openRightTab = useNexStore((s) => s.openRightTab);
  const openPluginRightTab = useNexStore((s) => s.openPluginRightTab);
  const closeRightTab = useNexStore((s) => s.closeRightTab);
  const setActiveRightTab = useNexStore((s) => s.setActiveRightTab);
  const openFileInPreviewTab = useNexStore((s) => s.openFileInPreviewTab);
  const listWorkspaceDir = useNexStore((s) => s.listWorkspaceDir);
  const searchWorkspaceFiles = useNexStore((s) => s.searchWorkspaceFiles);
  const refreshGitSummary = useNexStore((s) => s.refreshGitSummary);
  const appendComposerRef = useNexStore((s) => s.appendComposerRef);
  const toggleSidePane = useNexStore((s) => s.toggleSidePane);
  const sidePaneFullscreen = useNexStore((s) => s.sidePaneFullscreen);
  const toggleSidePaneFullscreen = useNexStore((s) => s.toggleSidePaneFullscreen);
  const setSidePaneFullscreen = useNexStore((s) => s.setSidePaneFullscreen);

  const handleReviewRefresh = useCallback(() => {
    void refreshGitSummary(true);
  }, [refreshGitSummary]);
  const handleOpenPreviewFile = useCallback(
    (rel: string) => {
      void openFileInPreviewTab(rel);
    },
    [openFileInPreviewTab],
  );

  const [plusMenuOpen, setPlusMenuOpen] = useState(false);
  const activeTab = rightTabs.find((t) => t.id === activeRightTabId) || rightTabs[0];

  useEffect(() => {
    if (!plusMenuOpen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setPlusMenuOpen(false);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [plusMenuOpen]);

  useEffect(() => {
    if (!sidePaneFullscreen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return;
      const target = e.target as HTMLElement | null;
      // Do not steal Escape when user is interactively controlling remote desktop/browser canvas or typing inside an input.
      if (target && (target.tagName === 'CANVAS' || target.tagName === 'VIDEO' || target.tagName === 'INPUT' || target.tagName === 'TEXTAREA')) {
        return;
      }
      setSidePaneFullscreen(false);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [sidePaneFullscreen, setSidePaneFullscreen]);

  const tabPlugins = (appPlugins || []).filter(
    (p) => p.enabled && p.manifest?.ui?.entry && p.manifest.ui.slots?.includes('workbench_tab'),
  );

  const menuItems: Array<{ kind: WorkbenchTabKind; pluginId?: string; label: string; icon: ReactNode }> = [
    { kind: 'new_tab', label: formatMsg(locale, 'sidePane.newTab'), icon: <Plus className="size-3.5" /> },
    { kind: 'side_chat', label: formatMsg(locale, 'sidePane.selectionChat'), icon: <MessageSquare className="size-3.5" /> },
    { kind: 'review', label: formatMsg(locale, 'sidePane.review'), icon: <FileDiff className="size-3.5" /> },
    { kind: 'files', label: formatMsg(locale, 'fileManager.title'), icon: <Folder className="size-3.5" /> },
    { kind: 'terminal', label: formatMsg(locale, 'terminal.title'), icon: <SquareTerminal className="size-3.5" /> },
    { kind: 'browser', label: formatMsg(locale, 'sidePane.browser'), icon: <Globe className="size-3.5" /> },
    { kind: 'computer', label: formatMsg(locale, 'sidePane.computer'), icon: <Monitor className="size-3.5" /> },
    ...tabPlugins.map((p) => ({
      kind: 'plugin' as const,
      pluginId: p.id,
      label: p.manifest?.ui?.title || p.name,
      icon: <Puzzle className="size-3.5" />,
    })),
  ];

  const hideTabStripInFullscreen = sidePaneFullscreen && activeTab?.kind === 'computer';

  return (
    <section
      className={`flex h-full w-full flex-col overflow-hidden bg-background text-foreground ${
        hideTabStripInFullscreen ? '' : 'border-l border-border'
      }`}
    >
      {/* Tab Strip (hidden in immersive Computer fullscreen; controls live in draggable floating bubble) */}
      {!hideTabStripInFullscreen && (
      <div className="flex h-12 shrink-0 items-center justify-between gap-1 border-b border-border px-3">
        <div className="flex min-w-0 flex-1 items-center gap-1">
          <div className="flex min-w-0 flex-1 items-center gap-1 overflow-x-auto">
            {rightTabs.map((tab) => (
              <TabChip
                key={tab.id}
                tab={tab}
                active={tab.id === activeTab?.id}
                canClose={tab.closable}
                onSelect={() => setActiveRightTab(tab.id)}
                onClose={() => closeRightTab(tab.id)}
              />
            ))}
          </div>

          <div className="relative shrink-0">
            <button
              type="button"
              data-testid="workbench-plus-btn"
              onClick={() => {
                if (rightTabs.length === 1) {
                  setPlusMenuOpen(false);
                  void openRightTab('new_tab', formatMsg(locale, 'sidePane.newTab'));
                  return;
                }
                setPlusMenuOpen((v) => !v);
              }}
              className="flex size-7 items-center justify-center rounded-lg text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
            >
              <Plus className="size-3.5" />
            </button>

            {plusMenuOpen && (
              <>
                <div className="fixed inset-0 z-40" onClick={() => setPlusMenuOpen(false)} />
                <div
                  data-testid="workbench-plus-menu"
                  className="nex-popover-down absolute right-0 top-8 z-50 w-52 max-w-[calc(100vw-24px)] space-y-0.5 rounded-xl border border-border bg-menu p-1 shadow-lg"
                >
                  {menuItems.map((m) => (
                    <button
                      key={m.pluginId ? `${m.kind}:${m.pluginId}` : m.kind}
                      type="button"
                      onClick={() => {
                        setPlusMenuOpen(false);
                        if (m.kind === 'plugin' && m.pluginId) {
                          openPluginRightTab(m.pluginId, m.label);
                        } else {
                          void openRightTab(m.kind, m.label);
                        }
                      }}
                      className="flex h-8 w-full items-center gap-2 rounded-md px-2.5 text-left text-ui-base text-foreground hover:bg-menu-hover"
                    >
                      <span className="text-foreground-subtle">{m.icon}</span>
                      <span>{m.label}</span>
                    </button>
                  ))}
                </div>
              </>
            )}
          </div>
        </div>

        <div className="flex shrink-0 items-center gap-0.5">
          <button
            type="button"
            data-testid="side-pane-fullscreen-toggle"
            onClick={toggleSidePaneFullscreen}
            title={formatMsg(locale, sidePaneFullscreen ? 'sidePane.exitFullscreen' : 'sidePane.enterFullscreen')}
            aria-label={formatMsg(locale, sidePaneFullscreen ? 'sidePane.exitFullscreen' : 'sidePane.enterFullscreen')}
            className={`flex size-7 shrink-0 items-center justify-center rounded-lg transition-colors ${
              sidePaneFullscreen
                ? 'bg-accent/15 text-accent hover:bg-accent/25'
                : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
            }`}
          >
            {sidePaneFullscreen ? <Minimize2 className="size-3.5" /> : <Maximize2 className="size-3.5" />}
          </button>
          <button
            type="button"
            data-testid="side-pane-close"
            onClick={toggleSidePane}
            title={formatMsg(locale, 'sidePane.collapse')}
            className="flex size-7 shrink-0 items-center justify-center rounded-lg text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
          >
            <PanelRightClose className="size-4" />
          </button>
        </div>
      </div>
      )}

      {/* Tab Body */}
      <div className="min-h-0 flex-1 overflow-auto">
        {activeTab?.kind === 'new_tab' && (
          <TabLauncher
            locale={locale}
            gitSummary={gitSummary}
            tabPlugins={tabPlugins}
            onOpen={(kind) => void openRightTab(kind)}
            onOpenPlugin={(pid, title) => openPluginRightTab(pid, title)}
          />
        )}

        {activeTab?.kind === 'files' && (
          <FilesTreePanel
            wsConnected={wsConnected}
            runnerId={selectedRunnerId}
            listDir={listWorkspaceDir}
            searchFiles={searchWorkspaceFiles}
            onOpenFile={(rel) => void openFileInPreviewTab(rel)}
          />
        )}

        {activeTab?.kind === 'file_preview' && (
          activeTab.preview ? (
            <FilePreviewPanel
              preview={activeTab.preview}
              highlightLine={activeTab.highlightLine}
              onAddRef={appendComposerRef}
            />
          ) : activeTab.error ? (
            <div
              data-testid="file-preview-error"
              className="flex h-full flex-col items-center justify-center gap-3 p-6 text-center"
            >
              <AlertCircle className="size-6 text-destructive" />
              <div className="space-y-1">
                <div className="text-ui-base font-medium text-foreground">
                  {formatMsg(locale, 'workbench.previewFailed')}
                </div>
                {activeTab.relPath && (
                  <div className="break-all font-mono text-ui-xs text-foreground-subtle">{activeTab.relPath}</div>
                )}
                <div className="max-w-md break-words text-ui-xs text-foreground-subtlest">{activeTab.error}</div>
              </div>
              {activeTab.relPath && (
                <button
                  type="button"
                  onClick={() => void openFileInPreviewTab(activeTab.relPath || '', activeTab.highlightLine)}
                  className="inline-flex items-center gap-1.5 rounded-lg border border-border px-3 py-1.5 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover"
                >
                  <RefreshCw className="size-3.5" />
                  <span>{formatMsg(locale, 'workbench.retry')}</span>
                </button>
              )}
            </div>
          ) : (
            <div
              data-testid="file-preview-loading"
              className="flex h-full flex-col items-center justify-center gap-2 p-6 text-center text-ui-sm text-foreground-subtle"
            >
              <Loader2 className="size-5 animate-spin text-foreground-subtlest" />
              <span>{formatMsg(locale, 'workbench.loadingFile')}</span>
              {activeTab.relPath && (
                <span className="max-w-full truncate font-mono text-ui-xs text-foreground-subtlest">
                  {activeTab.relPath}
                </span>
              )}
            </div>
          )
        )}

        {activeTab?.kind === 'review' && (
          <GitReviewPanel
            summary={gitSummary}
            loading={gitDiffLoading}
            onRefresh={handleReviewRefresh}
            onOpenFile={handleOpenPreviewFile}
          />
        )}

        {activeTab?.kind === 'terminal' && (
          <GhosttyTerminal
            key={`${selectedRunnerId}:${activeTab.ptyId || ''}`}
            ptyId={activeTab.ptyId || ''}
            runnerId={selectedRunnerId}
            visible
          />
        )}

        {activeTab?.kind === 'side_chat' && (
          <SideConversationPanel runnerId={selectedRunnerId} sideSessionId={activeTab.sideSessionId || ''} />
        )}

        {activeTab?.kind === 'browser' && <BrowserTabPanel />}

        {activeTab?.kind === 'computer' && <ComputerTabPanel />}

        {activeTab?.kind === 'plugin' && activeTab.pluginId && (
          <PluginHostFrame pluginId={activeTab.pluginId} slot="workbench_tab" />
        )}

        {activeTab?.kind === 'subagent' && activeTab.subagent && (
          <SubagentPanel data={activeTab.subagent} />
        )}
      </div>
    </section>
  );
}

function TabChip({
  tab,
  active,
  canClose,
  onSelect,
  onClose,
}: {
  tab: WorkbenchTab;
  active: boolean;
  canClose: boolean;
  onSelect: () => void;
  onClose: () => void;
}) {
  return (
    <div
      onClick={onSelect}
      data-testid={`workbench-tab-${tab.kind}`}
      className={`group flex h-7 shrink-0 cursor-pointer items-center gap-1.5 rounded-lg px-2 text-ui-sm transition-colors ${
        active
          ? 'bg-selected font-medium text-foreground'
          : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
      }`}
    >
      <span className={active ? 'text-foreground-subtle' : 'text-foreground-subtlest'}>{TAB_ICON[tab.kind]}</span>
      <span className="max-w-[140px] truncate">{tab.title}</span>
      {canClose && (
        <button
          type="button"
          data-testid={`workbench-tab-close-${tab.kind}`}
          onClick={(e) => {
            e.stopPropagation();
            onClose();
          }}
          className="rounded-sm p-0.5 text-foreground-subtlest hover:bg-selected hover:text-foreground"
        >
          <X className="size-3" />
        </button>
      )}
    </div>
  );
}

function TabLauncher({
  locale,
  gitSummary,
  tabPlugins,
  onOpen,
  onOpenPlugin,
}: {
  locale: LocaleCode;
  gitSummary: ReturnType<typeof useNexStore.getState>['gitSummary'];
  tabPlugins: AppPluginRecord[];
  onOpen: (kind: WorkbenchTabKind) => void;
  onOpenPlugin: (pluginId: string, title?: string) => void;
}) {
  const dirty = Boolean(gitSummary?.is_git_repo && (gitSummary?.changed_files || 0) > 0);

  return (
    <div className="mx-auto max-w-2xl px-6 py-6">
      <h2 className="mb-4 text-ui-xl font-semibold text-foreground">{formatMsg(locale, 'sidePane.newTab')}</h2>
      <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
        <LauncherRow
          icon={<FolderOpen className="size-5" />}
          title={formatMsg(locale, 'fileManager.title')}
          description={formatMsg(locale, 'fileManager.desc')}
          onClick={() => onOpen('files')}
        />
        <LauncherRow
          icon={<FileDiff className="size-5" />}
          title={formatMsg(locale, 'sidePane.review')}
          description={formatMsg(locale, 'sidePane.launcher.review')}
          onClick={() => onOpen('review')}
          badge={
            dirty ? (
              <span className="flex items-center gap-1 font-mono text-ui-xs tabular-nums">
                <span className="text-success">+{gitSummary?.additions || 0}</span>
                <span className="text-destructive">-{gitSummary?.deletions || 0}</span>
              </span>
            ) : null
          }
        />
        <LauncherRow
          icon={<SquareTerminal className="size-5" />}
          title={formatMsg(locale, 'terminal.title')}
          description={formatMsg(locale, 'sidePane.launcher.terminal')}
          onClick={() => onOpen('terminal')}
        />
        <LauncherRow
          icon={<Globe className="size-5" />}
          title={formatMsg(locale, 'sidePane.browser')}
          description={formatMsg(locale, 'sidePane.launcher.browser')}
          onClick={() => onOpen('browser')}
        />
        <LauncherRow
          icon={<Monitor className="size-5" />}
          title={formatMsg(locale, 'sidePane.computer')}
          description={formatMsg(locale, 'sidePane.launcher.computer')}
          onClick={() => onOpen('computer')}
        />
        <LauncherRow
          icon={<MessageSquareText className="size-5" />}
          title={formatMsg(locale, 'sidePane.selectionChat')}
          description={formatMsg(locale, 'sidePane.launcher.sideChat')}
          onClick={() => onOpen('side_chat')}
        />
        {tabPlugins.map((p) => (
          <LauncherRow
            key={p.id}
            icon={<Puzzle className="size-5" />}
            title={p.manifest?.ui?.title || p.name}
            description={p.manifest?.ui?.description || p.description || formatMsg(locale, 'sidePane.plugin')}
            onClick={() => onOpenPlugin(p.id, p.manifest?.ui?.title || p.name)}
          />
        ))}
      </div>
    </div>
  );
}

function LauncherRow({
  icon,
  title,
  description,
  onClick,
  badge,
}: {
  icon: ReactNode;
  title: string;
  description: string;
  onClick: () => void;
  badge?: ReactNode;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      className="flex items-center gap-3 rounded-xl px-2.5 py-2.5 text-left transition-colors hover:bg-hover"
    >
      <span className="flex size-11 shrink-0 items-center justify-center rounded-xl bg-surface text-foreground-subtle">
        {icon}
      </span>
      <span className="min-w-0 flex-1">
        <span className="flex items-center gap-2">
          <span className="truncate text-ui-base font-semibold text-foreground">{title}</span>
          {badge}
        </span>
        <span className="mt-0.5 block truncate text-ui-sm text-foreground-subtle">{description}</span>
      </span>
    </button>
  );
}

function FilesTreePanel({
  wsConnected,
  runnerId,
  listDir,
  searchFiles,
  onOpenFile,
}: {
  wsConnected: boolean;
  runnerId: string;
  listDir: (rel: string) => Promise<DirEntry[]>;
  searchFiles: (q: string) => Promise<string[]>;
  onOpenFile: (relPath: string) => void;
}) {
  const [rootEntries, setRootEntries] = useState<DirEntry[]>([]);
  const [expanded, setExpanded] = useState<Record<string, DirEntry[]>>({});
  const [query, setQuery] = useState('');
  const [searchResults, setSearchResults] = useState<string[]>([]);

  useEffect(() => {
    if (wsConnected && runnerId) {
      void listDir('').then(setRootEntries).catch(() => {});
    }
  }, [wsConnected, runnerId, listDir]);

  useEffect(() => {
    if (!query.trim()) {
      setSearchResults([]);
      return;
    }
    const timer = setTimeout(() => {
      void searchFiles(query).then(setSearchResults).catch(() => {});
    }, 160);
    return () => clearTimeout(timer);
  }, [query, searchFiles]);

  const toggleFolder = async (relPath: string) => {
    if (expanded[relPath]) {
      const cp = { ...expanded };
      delete cp[relPath];
      setExpanded(cp);
      return;
    }
    const children = await listDir(relPath);
    setExpanded((prev) => ({ ...prev, [relPath]: children }));
  };

  const renderNodes = (entries: DirEntry[], depth: number) =>
    entries.map((entry) => {
      const isDir = entry.kind === 'dir';
      const isOpen = Boolean(expanded[entry.rel_path]);
      return (
        <div key={entry.rel_path}>
          <div
            style={{ paddingLeft: `${depth * 14 + 10}px` }}
            onClick={() => (isDir ? void toggleFolder(entry.rel_path) : onOpenFile(entry.rel_path))}
            className={`flex h-7 cursor-pointer items-center justify-between pr-3 text-ui-sm hover:bg-hover ${
              entry.git_ignored ? 'text-foreground-subtlest' : 'text-foreground'
            }`}
          >
            <span className="flex min-w-0 items-center gap-1.5">
              {isDir ? (
                isOpen ? (
                  <ChevronDown className="size-3.5 shrink-0 text-foreground-subtlest" />
                ) : (
                  <ChevronRight className="size-3.5 shrink-0 text-foreground-subtlest" />
                )
              ) : (
                <FileCode className="size-3.5 shrink-0 text-brand-blue" />
              )}
              <span className="truncate">{entry.name}</span>
            </span>
            {entry.git_status && <span className="font-mono text-ui-xs text-warning">{entry.git_status}</span>}
          </div>
          {isDir && isOpen && expanded[entry.rel_path] && renderNodes(expanded[entry.rel_path], depth + 1)}
        </div>
      );
    });

  return (
    <div className="flex flex-col">
      <div className="border-b border-border/60 p-2">
        <input
          type="text"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          placeholder="搜索文件..."
          className="h-7 w-full rounded-lg border border-border bg-input px-2.5 text-ui-sm text-foreground placeholder-foreground-subtlest focus:border-border-hover"
        />
      </div>

      {query.trim() ? (
        <div className="py-1">
          {searchResults.map((rel) => (
            <div
              key={rel}
              onClick={() => onOpenFile(rel)}
              className="cursor-pointer truncate px-3 py-1.5 font-mono text-ui-sm text-foreground hover:bg-hover"
            >
              {rel}
            </div>
          ))}
          {searchResults.length === 0 && (
            <div className="p-6 text-center text-ui-sm text-foreground-subtlest">无匹配文件</div>
          )}
        </div>
      ) : (
        <div className="py-1">{renderNodes(rootEntries, 0)}</div>
      )}
    </div>
  );
}

function FilePreviewPanel({
  preview,
  highlightLine,
  onAddRef,
}: {
  preview: FilePreview;
  highlightLine?: number;
  onAddRef: (ref: string) => void;
}) {
  const [rawView, setRawView] = useState(Boolean(highlightLine));

  useEffect(() => {
    if (highlightLine && highlightLine > 0) {
      setRawView(true);
      window.requestAnimationFrame(() => {
        const el = document.querySelector(`[data-preview-line="${preview.rel_path}:${highlightLine}"]`);
        if (el && typeof (el as HTMLElement).scrollIntoView === 'function') {
          (el as HTMLElement).scrollIntoView({ behavior: 'smooth', block: 'center' });
        }
      });
    }
  }, [highlightLine, preview.rel_path]);

  if (preview.preview_as === 'binary') {
    return (
      <div className="p-6 text-center text-ui-sm text-foreground-subtle">
        <p className="font-medium text-foreground">{preview.rel_path}</p>
        <p className="mt-1">二进制文件 ({preview.total_size} bytes) — 暂不支持文本预览</p>
      </div>
    );
  }

  if (preview.preview_as === 'image') {
    const imgSrc = `data:${preview.mime_type || 'image/png'};base64,${preview.content || ''}`;
    return (
      <div className="flex flex-col items-center p-4">
        <button
          type="button"
          onClick={() => useNexStore.getState().openImagePreview({ src: imgSrc, alt: preview.name })}
          className="cursor-zoom-in overflow-hidden rounded-lg border border-border transition-shadow hover:shadow-md"
        >
          <img
            src={imgSrc}
            alt={preview.name}
            className="max-h-[70vh] max-w-full object-contain"
          />
        </button>
        <span className="mt-2 font-mono text-ui-xs text-foreground-subtle">
          {preview.rel_path} ({preview.total_size} bytes)
        </span>
      </div>
    );
  }

  const lines = (preview.content || '').split('\n');

  return (
    <div className="flex flex-col">
      <div className="flex items-center justify-between border-b border-border/60 bg-surface px-3 py-1.5 text-ui-xs">
        <span className="truncate font-mono text-foreground-subtle">{preview.rel_path}</span>
        <div className="flex items-center gap-1.5">
          {preview.preview_as === 'markdown' && (
            <button
              type="button"
              onClick={() => setRawView((v) => !v)}
              className="rounded-md border border-border px-2 py-0.5 text-ui-xs text-foreground hover:bg-hover"
            >
              {rawView ? 'Rendered' : 'Source'}
            </button>
          )}
          <button
            type="button"
            onClick={() => onAddRef(`@${preview.rel_path}`)}
            className="rounded-md bg-selected px-2 py-0.5 text-ui-xs font-medium text-foreground hover:bg-hover"
          >
            @ 引用到对话
          </button>
        </div>
      </div>

      {preview.preview_as === 'markdown' && !rawView ? (
        <div className="p-4">
          <MarkdownRenderer content={preview.content || ''} />
        </div>
      ) : (
        <div className="overflow-x-auto py-2 font-mono text-[12.5px] leading-5">
          {lines.map((line, idx) => {
            const lineNo = idx + 1;
            const isHighlighted = highlightLine === lineNo;
            return (
              <div
                key={idx}
                data-preview-line={`${preview.rel_path}:${lineNo}`}
                className={`flex ${
                  isHighlighted
                    ? 'border-l-2 border-brand-blue bg-brand-blue/15'
                    : 'hover:bg-hover'
                }`}
              >
                <span
                  onClick={() => onAddRef(`@${preview.rel_path}:L${lineNo}`)}
                  title="点击行号引用至输入框"
                  className={`w-11 shrink-0 cursor-pointer select-none pr-3 text-right tabular-nums hover:text-brand-blue ${
                    isHighlighted ? 'font-semibold text-brand-blue' : 'text-foreground-subtlest'
                  }`}
                >
                  {lineNo}
                </span>
                <span className="whitespace-pre pr-4 text-foreground">
                  {highlightSourceLine(line, idx, preview.preview_as === 'markdown' ? 'markdown' : 'code')}
                </span>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

const INITIAL_DIFF_LINES = 200;

const DiffFileCard = memo(function DiffFileCard({
  file,
  viewMode,
  staged,
  unstaged,
  expanded,
  onToggleExpand,
  onOpenFile,
  onStage,
  onUnstage,
  onDiscard,
  locale,
}: {
  file: GitFileChange;
  viewMode: 'unified' | 'split';
  staged: boolean;
  unstaged: boolean;
  expanded: boolean;
  onToggleExpand: (relPath: string) => void;
  onOpenFile: (rel: string) => void;
  onStage: (rel: string) => void;
  onUnstage: (rel: string) => void;
  onDiscard: (rel: string) => void;
  locale: LocaleCode;
}) {
  const [showAllLines, setShowAllLines] = useState(false);
  const diffLines = expanded && file.diff ? file.diff.split('\n') : [];
  const unifiedLines = expanded
    ? viewMode === 'unified'
      ? diffLines
      : splitDiffLines(diffLines)
    : [];
  const truncated = !showAllLines && unifiedLines.length > INITIAL_DIFF_LINES;
  const visibleLines = truncated ? unifiedLines.slice(0, INITIAL_DIFF_LINES) : unifiedLines;

  return (
    <div style={{ contain: 'layout style' }} className="p-2.5">
      <div className="flex items-center justify-between gap-2 text-ui-sm">
        <div className="flex min-w-0 flex-1 items-center gap-1">
          <button
            type="button"
            onClick={() => onToggleExpand(file.rel_path)}
            aria-expanded={expanded}
            className="flex size-5 shrink-0 items-center justify-center rounded text-foreground-subtlest hover:bg-hover hover:text-foreground"
          >
            <ChevronRight className={`size-3.5 transition-transform duration-150 ${expanded ? 'rotate-90' : ''}`} />
          </button>
          <button
            type="button"
            onClick={() => onOpenFile(file.rel_path)}
            className="min-w-0 truncate text-left font-mono font-medium text-foreground hover:text-brand-blue"
          >
            [{file.status}] {file.rel_path}
          </button>
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          <span className="font-mono text-ui-xs tabular-nums">
            <span className="text-success">+{file.additions}</span>{' '}
            <span className="text-destructive">-{file.deletions}</span>
          </span>
          {unstaged && (
            <button
              type="button"
              onClick={() => onStage(file.rel_path)}
              title={formatMsg(locale, 'workbench.stageFile')}
              className="flex size-5 items-center justify-center rounded border border-border text-foreground-subtle hover:bg-hover hover:text-success"
            >
              <Plus className="size-3" />
            </button>
          )}
          {staged && (
            <button
              type="button"
              onClick={() => onUnstage(file.rel_path)}
              title={formatMsg(locale, 'workbench.unstageFile')}
              className="flex size-5 items-center justify-center rounded border border-border text-foreground-subtle hover:bg-hover hover:text-warning"
            >
              <Minus className="size-3" />
            </button>
          )}
          {unstaged && (
            <button
              type="button"
              onClick={() => onDiscard(file.rel_path)}
              title={formatMsg(locale, 'workbench.discardUnstagedChanges')}
              className="flex size-5 items-center justify-center rounded border border-border text-foreground-subtle hover:bg-hover hover:text-destructive"
            >
              <RotateCcw className="size-3" />
            </button>
          )}
        </div>
      </div>

      {expanded && file.folded && !file.diff && (
        <div className="mt-2 rounded-lg border border-border/60 bg-surface px-2 py-1.5 text-ui-xs text-foreground-subtlest">
          大文件差异已折叠（{file.additions} 行新增 / {file.deletions} 行删除）
        </div>
      )}

      {expanded && file.diff && (
        <div className="mt-2 overflow-hidden rounded-lg border border-border/60 bg-surface">
          <pre className="overflow-x-auto p-2 font-mono text-[11.5px] leading-5">
            {visibleLines.map((dl, i) => {
              const style = dl.startsWith('+')
                ? { backgroundColor: 'var(--color-diff-added-bg)', color: 'var(--color-diff-added-fg)' }
                : dl.startsWith('-')
                  ? { backgroundColor: 'var(--color-diff-removed-bg)', color: 'var(--color-diff-removed-fg)' }
                  : undefined;
              return (
                <div key={i} style={style} className="px-1.5 text-foreground-subtle">
                  {dl || ' '}
                </div>
              );
            })}
          </pre>
          {truncated && (
            <button
              type="button"
              onClick={() => setShowAllLines(true)}
              className="flex w-full items-center justify-center border-t border-border/60 bg-card/60 py-1.5 text-ui-xs font-medium text-brand-blue hover:bg-hover"
            >
              {formatMsg(locale, 'workbench.showAllLines', { count: unifiedLines.length })}
            </button>
          )}
        </div>
      )}
    </div>
  );
});

const GitReviewPanel = memo(function GitReviewPanelImpl({
  summary,
  loading,
  onRefresh,
  onOpenFile,
}: {
  summary: ReturnType<typeof useNexStore.getState>['gitSummary'];
  loading: boolean;
  onRefresh: () => void;
  onOpenFile: (rel: string) => void;
}) {
  const locale = useNexStore((s) => s.locale);
  const activeSessionId = useNexStore((s) => s.activeSessionId);
  const activeSession = useNexStore((s) => s.sessions.find((it) => it.id === s.activeSessionId));
  const activeWorktree = useNexStore((s) =>
    activeSession?.worktree_id ? s.worktrees.find((w) => w.id === activeSession.worktree_id) : undefined,
  );
  const worktreeDiffMode = useNexStore((s) => s.worktreeDiffMode);
  const worktreeDiffMeta = useNexStore((s) => s.worktreeDiffMeta);
  const worktreeSetupLogs = useNexStore((s) => s.worktreeSetupLogs);
  const setWorktreeDiffMode = useNexStore((s) => s.setWorktreeDiffMode);
  const applyWorktree = useNexStore((s) => s.applyWorktree);
  const syncWorktreeBase = useNexStore((s) => s.syncWorktreeBase);
  const mergeWorktree = useNexStore((s) => s.mergeWorktree);
  const createWorktreePR = useNexStore((s) => s.createWorktreePR);
  const retryWorktreeSetup = useNexStore((s) => s.retryWorktreeSetup);
  const gitStage = useNexStore((s) => s.gitStage);
  const gitUnstage = useNexStore((s) => s.gitUnstage);
  const gitDiscard = useNexStore((s) => s.gitDiscard);
  const gitCommit = useNexStore((s) => s.gitCommit);
  const gitListBranches = useNexStore((s) => s.gitListBranches);
  const gitCheckout = useNexStore((s) => s.gitCheckout);

  const [viewMode, setViewMode] = useState<'unified' | 'split'>('unified');
  const [sourceFilter, setSourceFilter] = useState<'all' | 'staged' | 'unstaged'>('all');
  const [commitMsg, setCommitMsg] = useState('');
  const [commitStatus, setCommitStatus] = useState<{ ok: boolean; text: string } | null>(null);
  const [busyAction, setBusyAction] = useState(false);
  const [branchMenuOpen, setBranchMenuOpen] = useState(false);
  const [branches, setBranches] = useState<string[]>([]);
  const [newBranchName, setNewBranchName] = useState('');
  const [toggledFiles, setToggledFiles] = useState<Record<string, boolean>>({});
  const [bulkExpand, setBulkExpand] = useState<boolean | null>(null);
  const [wtActionMsg, setWtActionMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [wtLogOpen, setWtLogOpen] = useState(false);
  const didMountFetchRef = useRef(false);

  useEffect(() => {
    if (didMountFetchRef.current) return;
    didMountFetchRef.current = true;
    if (!summary?.files) {
      onRefresh();
    }
  }, [summary?.files, onRefresh]);

  const handleStage = useCallback((rel: string) => {
    void gitStage(rel);
  }, [gitStage]);
  const handleUnstage = useCallback((rel: string) => {
    void gitUnstage(rel);
  }, [gitUnstage]);
  const handleDiscard = useCallback((rel: string) => {
    void gitDiscard(rel);
  }, [gitDiscard]);

  if (!summary || !summary.is_git_repo) {
    return (
      <div className="p-6 text-center text-ui-sm text-foreground-subtlest">
        {formatMsg(locale, 'workbench.noGitRepositoryDetectedIn')}
      </div>
    );
  }

  const files = summary.files || [];
  const isStaged = (f: (typeof files)[number]) =>
    f.staged !== undefined ? f.staged : f.status === 'A' || f.status === 'R';
  const isUnstaged = (f: (typeof files)[number]) =>
    f.unstaged !== undefined ? f.unstaged : !isStaged(f);

  const stagedCount = files.filter(isStaged).length;
  const unstagedCount = files.filter(isUnstaged).length;

  const filteredFiles =
    sourceFilter === 'all'
      ? files
      : files.filter((f) => (sourceFilter === 'staged' ? isStaged(f) : isUnstaged(f)));

  const openBranches = async () => {
    const next = !branchMenuOpen;
    setBranchMenuOpen(next);
    if (next) {
      const res = await gitListBranches();
      setBranches(res.branches);
    }
  };

  const handleCommit = async () => {
    const msg = commitMsg.trim();
    if (!msg || busyAction) return;
    setBusyAction(true);
    setCommitStatus(null);
    const res = await gitCommit(msg);
    setBusyAction(false);
    if (res.ok) {
      setCommitMsg('');
      setCommitStatus({
        ok: true,
        text: formatMsg(locale, 'workbench.committed', { v: res.commit || '' }),
      });
    } else {
      setCommitStatus({ ok: false, text: res.error || (formatMsg(locale, 'workbench.commitFailed')) });
    }
  };

  return (
    <div className="flex flex-col">
      {/* Worktree Context Bar: Setup Status + Diff Mode (Working vs Branch-vs-Base) + Landing Actions */}
      {activeWorktree && activeSessionId && (
        <div
          data-testid="workbench-worktree-bar"
          className="space-y-1.5 border-b border-border/60 bg-primary/[0.04] px-3 py-2 text-ui-xs"
        >
          {(activeWorktree.setup_status === 'running' || activeWorktree.setup_status === 'failed') && (
            <div
              className={`rounded-md border px-2 py-1 text-[11px] ${
                activeWorktree.setup_status === 'failed'
                  ? 'border-destructive/30 bg-destructive/10 text-destructive'
                  : 'border-border bg-background text-foreground-subtle'
              }`}
            >
              <div className="flex items-center justify-between gap-2">
                <span>
                  {activeWorktree.setup_status === 'failed'
                    ? formatMsg(locale, 'worktree.setupFailed')
                    : formatMsg(locale, 'worktree.setupRunning')}
                </span>
                <div className="flex items-center gap-2">
                  {(worktreeSetupLogs[activeWorktree.id] || activeWorktree.setup_log) && (
                    <button type="button" onClick={() => setWtLogOpen((v) => !v)} className="underline">
                      {wtLogOpen ? formatMsg(locale, 'worktree.setupHideLog') : formatMsg(locale, 'worktree.setupShowLog')}
                    </button>
                  )}
                  {activeWorktree.setup_status === 'failed' && (
                    <button
                      type="button"
                      onClick={() => void retryWorktreeSetup(activeWorktree.id)}
                      className="underline"
                    >
                      {formatMsg(locale, 'worktree.setupRetry')}
                    </button>
                  )}
                </div>
              </div>
              {wtLogOpen && (
                <pre className="mt-1 max-h-32 overflow-auto whitespace-pre-wrap rounded bg-background p-1.5 font-mono text-[10px] text-foreground">
                  {worktreeSetupLogs[activeWorktree.id] || activeWorktree.setup_log || ''}
                </pre>
              )}
            </div>
          )}

          <div className="flex flex-wrap items-center justify-between gap-1.5">
            <div className="inline-flex rounded-md border border-border bg-background p-0.5">
              <button
                type="button"
                data-testid="wt-diff-mode-working"
                onClick={() => void setWorktreeDiffMode('working')}
                className={`rounded px-2 py-0.5 text-[11px] transition-colors ${
                  worktreeDiffMode === 'working'
                    ? 'bg-selected font-medium text-foreground'
                    : 'text-foreground-subtle hover:text-foreground'
                }`}
              >
                {formatMsg(locale, 'worktree.diffWorking')}
              </button>
              <button
                type="button"
                data-testid="wt-diff-mode-base"
                onClick={() => void setWorktreeDiffMode('branch_vs_base')}
                className={`rounded px-2 py-0.5 text-[11px] transition-colors ${
                  worktreeDiffMode === 'branch_vs_base'
                    ? 'bg-primary/15 font-medium text-primary'
                    : 'text-foreground-subtle hover:text-foreground'
                }`}
              >
                {formatMsg(locale, 'worktree.diffBranchVsBase')}
              </button>
            </div>
            {(worktreeDiffMeta || activeWorktree.base_ref) && (
              <span className="font-mono text-[11px] text-foreground-subtlest">
                {formatMsg(locale, 'worktree.aheadBehind', {
                  ahead: worktreeDiffMeta?.ahead_count ?? activeWorktree.ahead_count ?? 0,
                  behind: worktreeDiffMeta?.behind_count ?? activeWorktree.behind_count ?? 0,
                })}
              </span>
            )}
          </div>

          <div className="flex flex-wrap items-center gap-1">
            <button
              type="button"
              disabled={busyAction}
              onClick={async () => {
                setBusyAction(true);
                setWtActionMsg(null);
                try {
                  const res = await applyWorktree(activeWorktree.id, { scope: 'all' });
                  setWtActionMsg({
                    ok: res.ok,
                    text: res.ok
                      ? formatMsg(locale, 'worktree.applySuccess', { count: res.applied_files })
                      : formatMsg(locale, 'worktree.applyConflict', { message: res.message || '' }),
                  });
                } catch (err) {
                  setWtActionMsg({
                    ok: false,
                    text: formatMsg(locale, 'worktree.actionFailed', { error: err instanceof Error ? err.message : String(err) }),
                  });
                } finally {
                  setBusyAction(false);
                }
              }}
              className="rounded-md border border-border bg-background px-2 py-0.5 text-[11px] text-foreground hover:bg-hover disabled:opacity-40"
            >
              {formatMsg(locale, 'worktree.apply')}
            </button>
            <button
              type="button"
              disabled={busyAction}
              onClick={async () => {
                setBusyAction(true);
                setWtActionMsg(null);
                try {
                  const res = await syncWorktreeBase(activeWorktree.id, { strategy: 'rebase', fetch: true });
                  setWtActionMsg({
                    ok: res.ok,
                    text: res.ok
                      ? formatMsg(locale, 'worktree.syncSuccess', { base: activeWorktree.base_ref || 'base' })
                      : res.output || '',
                  });
                } catch (err) {
                  setWtActionMsg({
                    ok: false,
                    text: formatMsg(locale, 'worktree.actionFailed', { error: err instanceof Error ? err.message : String(err) }),
                  });
                } finally {
                  setBusyAction(false);
                }
              }}
              className="rounded-md border border-border bg-background px-2 py-0.5 text-[11px] text-foreground hover:bg-hover disabled:opacity-40"
            >
              {formatMsg(locale, 'worktree.syncBase')}
            </button>
            <button
              type="button"
              disabled={busyAction}
              onClick={async () => {
                setBusyAction(true);
                setWtActionMsg(null);
                try {
                  const res = await mergeWorktree(activeWorktree.id, { strategy: 'squash', auto_commit: true });
                  setWtActionMsg({
                    ok: res.ok,
                    text: res.ok
                      ? formatMsg(locale, 'worktree.mergeSuccess', { branch: res.target_branch, commit: res.merge_commit || '' })
                      : res.output || '',
                  });
                } catch (err) {
                  setWtActionMsg({
                    ok: false,
                    text: formatMsg(locale, 'worktree.actionFailed', { error: err instanceof Error ? err.message : String(err) }),
                  });
                } finally {
                  setBusyAction(false);
                }
              }}
              className="rounded-md border border-border bg-background px-2 py-0.5 text-[11px] text-foreground hover:bg-hover disabled:opacity-40"
            >
              {formatMsg(locale, 'worktree.merge')}
            </button>
            <button
              type="button"
              disabled={busyAction}
              onClick={async () => {
                setBusyAction(true);
                setWtActionMsg(null);
                try {
                  const res = await createWorktreePR(activeWorktree.id, { title: activeSession?.title || activeWorktree.name });
                  if (res.pr_url) {
                    setWtActionMsg({ ok: true, text: formatMsg(locale, 'worktree.prCreated', { url: res.pr_url }) });
                  } else if (res.compare_url) {
                    setWtActionMsg({ ok: true, text: formatMsg(locale, 'worktree.prCompareFallback') });
                    window.open(res.compare_url, '_blank', 'noopener,noreferrer');
                  }
                } catch (err) {
                  setWtActionMsg({
                    ok: false,
                    text: formatMsg(locale, 'worktree.actionFailed', { error: err instanceof Error ? err.message : String(err) }),
                  });
                } finally {
                  setBusyAction(false);
                }
              }}
              className="rounded-md border border-border bg-background px-2 py-0.5 text-[11px] text-foreground hover:bg-hover disabled:opacity-40"
            >
              {formatMsg(locale, 'worktree.createPR')}
            </button>
          </div>

          {wtActionMsg && (
            <div
              className={`rounded px-2 py-1 text-[11px] ${
                wtActionMsg.ok ? 'bg-success/10 text-success' : 'bg-destructive/10 text-destructive'
              }`}
            >
              {wtActionMsg.text}
            </div>
          )}
        </div>
      )}

      {/* Header: Branch Switcher + Stats + Stage All / Refresh */}
      <div className="relative flex items-center justify-between gap-2 border-b border-border/60 px-3 py-2 text-ui-sm">
        <div className="flex min-w-0 items-center gap-2">
          <button
            type="button"
            data-testid="git-branch-btn"
            onClick={() => void openBranches()}
            className="inline-flex max-w-[160px] items-center gap-1 rounded-md bg-tag px-2 py-0.5 font-mono text-ui-xs text-foreground transition-colors hover:bg-hover"
          >
            <GitBranch className="size-3 shrink-0 text-foreground-subtle" />
            <span className="truncate">{summary.branch || 'HEAD'}</span>
            <ChevronDown className="size-3 shrink-0 text-foreground-subtlest" />
          </button>
          <span className="font-mono text-ui-xs tabular-nums text-success">+{summary.additions}</span>
          <span className="font-mono text-ui-xs tabular-nums text-destructive">-{summary.deletions}</span>
        </div>

        <div className="flex shrink-0 items-center gap-1">
          {unstagedCount > 0 && (
            <button
              type="button"
              disabled={busyAction}
              onClick={() => void gitStage('')}
              title={formatMsg(locale, 'workbench.stageAllChanges')}
              className="flex h-6 items-center gap-1 rounded-md border border-border px-2 text-ui-xs text-foreground-subtle hover:bg-hover hover:text-foreground disabled:opacity-40"
            >
              <Plus className="size-3" />
              <span>{formatMsg(locale, 'workbench.stageAll')}</span>
            </button>
          )}
          {stagedCount > 0 && (
            <button
              type="button"
              disabled={busyAction}
              onClick={() => void gitUnstage('')}
              title={formatMsg(locale, 'workbench.unstageAll')}
              className="flex h-6 items-center gap-1 rounded-md border border-border px-2 text-ui-xs text-foreground-subtle hover:bg-hover hover:text-foreground disabled:opacity-40"
            >
              <Minus className="size-3" />
            </button>
          )}
          <button
            type="button"
            onClick={onRefresh}
            className="flex h-6 items-center gap-1 rounded-md border border-border px-2 text-ui-xs text-foreground-subtle hover:bg-hover hover:text-foreground"
          >
            <RefreshCw className="size-3" />
            <span>{formatMsg(locale, 'common.refresh')}</span>
          </button>
        </div>

        {branchMenuOpen && (
          <div className="nex-popover-down absolute left-3 top-10 z-40 w-64 rounded-xl border border-border bg-popover p-1.5 shadow-xl">
            <div className="mb-1 flex items-center gap-1 px-1">
              <input
                value={newBranchName}
                onChange={(e) => setNewBranchName(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter' && newBranchName.trim()) {
                    void gitCheckout(newBranchName.trim(), true).then(() => {
                      setNewBranchName('');
                      setBranchMenuOpen(false);
                    });
                  }
                }}
                placeholder={formatMsg(locale, 'workbench.newBranchName')}
                className="h-7 min-w-0 flex-1 rounded-md border border-border bg-input px-2 font-mono text-ui-xs text-foreground"
              />
              <button
                type="button"
                disabled={!newBranchName.trim()}
                onClick={() =>
                  void gitCheckout(newBranchName.trim(), true).then(() => {
                    setNewBranchName('');
                    setBranchMenuOpen(false);
                  })
                }
                className="flex h-7 items-center rounded-md bg-foreground px-2 text-ui-xs text-background disabled:opacity-40"
              >
                <Plus className="size-3" />
              </button>
            </div>
            <div className="max-h-44 overflow-y-auto">
              {branches.map((br) => (
                <button
                  key={br}
                  type="button"
                  onClick={() => void gitCheckout(br, false).then(() => setBranchMenuOpen(false))}
                  className={`flex w-full items-center justify-between rounded-lg px-2 py-1.5 text-left font-mono text-ui-xs hover:bg-menu-hover ${
                    br === summary.branch ? 'bg-selected font-medium text-foreground' : 'text-foreground-subtle'
                  }`}
                >
                  <span className="truncate">{br}</span>
                  {br === summary.branch && <Check className="size-3 text-success" />}
                </button>
              ))}
            </div>
          </div>
        )}
      </div>

      {/* Quick Commit Bar (shown when there are staged changes or any changes) */}
      {files.length > 0 && (
        <div className="border-b border-border/60 bg-surface/40 px-3 py-2">
          <div className="flex items-center gap-1.5">
            <input
              data-testid="git-commit-input"
              type="text"
              value={commitMsg}
              onChange={(e) => setCommitMsg(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
                  e.preventDefault();
                  void handleCommit();
                }
              }}
              placeholder={
                stagedCount > 0
                  ? formatMsg(locale, 'workbench.commitStagedFileS', { stagedCount })
                  : formatMsg(locale, 'workbench.stageFilesFirstToCommit')
              }
              className="h-7 min-w-0 flex-1 rounded-lg border border-border bg-input px-2.5 text-ui-xs text-foreground placeholder-foreground-subtlest focus:border-border-hover"
            />
            <button
              type="button"
              data-testid="git-commit-btn"
              disabled={busyAction || !commitMsg.trim() || stagedCount === 0}
              onClick={() => void handleCommit()}
              className="flex h-7 shrink-0 items-center gap-1 rounded-lg bg-foreground px-2.5 text-ui-xs font-medium text-background transition-opacity hover:opacity-90 disabled:opacity-35"
            >
              <GitCommitHorizontal className="size-3.5" />
              <span>{formatMsg(locale, 'workbench.commit')}</span>
            </button>
          </div>
          {commitStatus && (
            <div className={`mt-1 text-ui-xs ${commitStatus.ok ? 'text-success' : 'text-destructive'}`}>
              {commitStatus.text}
            </div>
          )}
        </div>
      )}

      <div className="flex items-center justify-between border-b border-border/60 px-3 py-1.5">
        <div className="flex items-center gap-0.5">
          {(
            [
              { id: 'all', label: `${formatMsg(locale, 'common.all')} (${files.length})` },
              { id: 'staged', label: `${formatMsg(locale, 'workbench.staged')} (${stagedCount})` },
              { id: 'unstaged', label: `${formatMsg(locale, 'workbench.unstaged')} (${unstagedCount})` },
            ] as const
          ).map((f) => (
            <button
              key={f.id}
              type="button"
              onClick={() => setSourceFilter(f.id)}
              className={`h-6 rounded-md px-2 text-ui-xs transition-colors ${
                sourceFilter === f.id
                  ? 'bg-selected font-medium text-foreground'
                  : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
              }`}
            >
              {f.label}
            </button>
          ))}
        </div>

        <div className="flex items-center gap-1.5">
          {filteredFiles.length > 0 && (
            <button
              type="button"
              onClick={() => {
                const next = bulkExpand === false || (bulkExpand === null && filteredFiles.length > 3);
                setBulkExpand(next);
                setToggledFiles({});
              }}
              className="h-6 rounded-md border border-border px-2 text-ui-xs text-foreground-subtle hover:bg-hover hover:text-foreground"
            >
              {bulkExpand === false || (bulkExpand === null && filteredFiles.length > 3)
                ? formatMsg(locale, 'workbench.expandAll')
                : formatMsg(locale, 'workbench.collapseAll')}
            </button>
          )}
          <div className="flex items-center rounded-md border border-border bg-surface p-0.5">
            {(
              [
                { id: 'unified', label: 'Unified' },
                { id: 'split', label: 'Split' },
              ] as const
            ).map((m) => (
              <button
                key={m.id}
                type="button"
                onClick={() => setViewMode(m.id)}
                className={`h-5 rounded px-1.5 text-ui-xs transition-colors ${
                  viewMode === m.id ? 'bg-card text-foreground shadow-2xs' : 'text-foreground-subtlest hover:text-foreground'
                }`}
              >
                {m.label}
              </button>
            ))}
          </div>
        </div>
      </div>

      {loading && filteredFiles.length === 0 && (
        <div className="p-8 text-center text-ui-sm text-foreground-subtlest">
          {formatMsg(locale, 'workbench.loadingDiff')}
        </div>
      )}

      {!loading && filteredFiles.length === 0 && (
        <div className="p-8 text-center text-ui-sm text-foreground-subtlest">
          {formatMsg(locale, 'workbench.workingTreeClean')}
        </div>
      )}

      <div className="divide-y divide-border">
        {filteredFiles.map((f, idx) => {
          const defaultExpanded =
            bulkExpand !== null ? bulkExpand : filteredFiles.length <= 3 || idx === 0;
          const isExpanded = toggledFiles[f.rel_path] ?? defaultExpanded;
          return (
            <DiffFileCard
              key={f.rel_path}
              file={f}
              viewMode={viewMode}
              staged={isStaged(f)}
              unstaged={isUnstaged(f)}
              expanded={isExpanded}
              onToggleExpand={(rel) =>
                setToggledFiles((prev) => ({
                  ...prev,
                  [rel]: !(prev[rel] ?? defaultExpanded),
                }))
              }
              onOpenFile={onOpenFile}
              onStage={handleStage}
              onUnstage={handleUnstage}
              onDiscard={handleDiscard}
              locale={locale}
            />
          );
        })}
      </div>
    </div>
  );
});

function splitDiffLines(lines: string[]): string[] {
  const out: string[] = [];
  let removals: string[] = [];
  let additions: string[] = [];

  const flush = () => {
    const rows = Math.max(removals.length, additions.length);
    for (let i = 0; i < rows; i++) {
      out.push(`${(removals[i] || '').padEnd(44)} │ ${additions[i] || ''}`);
    }
    removals = [];
    additions = [];
  };

  for (const line of lines) {
    if (line.startsWith('-') && !line.startsWith('---')) {
      if (additions.length > 0) flush();
      removals.push(line);
      continue;
    }
    if (line.startsWith('+') && !line.startsWith('+++')) {
      additions.push(line);
      continue;
    }
    flush();
    out.push(line);
  }
  flush();
  return out;
}

function SideConversationPanel({ runnerId, sideSessionId }: { runnerId: string; sideSessionId: string }) {
  const { streams, selectedProviderId, selectedModelId, locale } = useNexStore();
  const [input, setInput] = useState('');
  const st = streams[sideSessionId];

  const sendSide = () => {
    const text = input.trim();
    if (!text || !runnerId || !sideSessionId) return;
    wsClient.sendEnvelope('client.subscribe', { session_id: sideSessionId, last_seen_seq: st?.lastSeq || 0 });
    wsClient.sendEnvelope(
      'session.prompt',
      {
        session_id: sideSessionId,
        runner_id: runnerId,
        provider_id: selectedProviderId,
        model_id: selectedModelId,
        permission_mode: 'read_only',
        text,
      },
      { session_id: sideSessionId, runner_id: runnerId },
    );
    setInput('');
  };

  return (
    <div className="flex h-full flex-col">
      <div className="flex-1 space-y-3 overflow-auto p-3 text-ui-sm">
        {(!st || st.items.length === 0) && (
          <p className="text-foreground-subtlest">{formatMsg(locale, 'sidePane.launcher.sideChat')}</p>
        )}
        {st?.items.map((m) => (
          <div
            key={m.id}
            className={`rounded-xl p-2.5 ${
              m.role === 'user' ? 'bg-user-bubble text-foreground' : 'bg-surface text-foreground'
            }`}
          >
            <MarkdownRenderer content={m.text} />
          </div>
        ))}
      </div>
      <div className="flex gap-1.5 border-t border-border/60 p-2">
        <input
          value={input}
          onChange={(e) => setInput(e.target.value)}
          onKeyDown={(e) => e.key === 'Enter' && sendSide()}
          placeholder="输入旁路问题..."
          className="h-8 flex-1 rounded-lg border border-border bg-input px-2.5 text-ui-sm text-foreground placeholder-foreground-subtlest"
        />
        <button
          type="button"
          onClick={sendSide}
          className="h-8 rounded-lg bg-primary px-3 text-ui-sm font-medium text-primary-foreground hover:opacity-90"
        >
          {formatMsg(locale, 'chat.send')}
        </button>
      </div>
    </div>
  );
}
