import { RunnerLabel } from './RunnerLabel';
import { isMacOSPlatform } from '../core/shortcuts';
import {
  AlertCircle,
  AlertTriangle,
  Archive,
  ArrowUp,
  ArrowUpCircle,
  AtSign,
  BookOpen,
  Bot,
  Check,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  ChevronUp,
  CircleHelp,
  CloudOff,
  Copy,
  Cpu,
  Download,
  Ellipsis,
  EllipsisVertical,
  Eye,
  FileText,
  Folder,
  FolderPlus,
  Gauge,
  GitBranch,
  Globe,
  Hand,
  Hash,
  ImagePlus,
  Info,
  ListTodo,
  LoaderCircle,
  Maximize2,
  Minimize2,
  MessageSquare,
  PanelLeft,
  PanelRight,
  Pencil,
  Trash2,
  Pin,
  PinOff,
  Plug,
  Plus,
  RotateCcw,
  Search,
  Settings,
  ShieldAlert,
  ShieldCheck,
  Sparkles,
  Square,
  SquarePen,
  SquareTerminal,
  Target,
  X,
  Zap,
} from 'lucide-react';
import { type PointerEvent as ReactPointerEvent, type ReactNode, memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { clampEffortIndex, formatEffortLabel, resolveEffortLevels } from '../core/effort';
import {
  extractPathsFromUriList,
  formatFileSize,
  isLikelyLocalPath,
  isUnreadableDirectoryFile,
  splitAttachedFilesFromUserText,
} from '../core/fileAttachments';
import { hostBridge } from '../host/bridge';
import { acpCatalog, acpModeTone, acpSupportsUsage, acpUsageKey, changesRuntime, isACP, localizeACPMode, resolveACPMode, runnerSupportsACP, sortACPModeOptions } from '../core/acp';
import { emptyStreamState, type SessionStreamState } from '../core/reducer';
import { getRunnerTint, hideLocalRunnerLabel } from '../core/runnerColors';
import {
  buildSessionDisplayToken,
  computeAtomicSessionRefDelete,
  formatModelDisplayName,
  formatSessionRefLabel,
  resolveSubagentModelLabel,
  SESSION_REF_BOUNDARY,
} from '../core/sessionRefs';
import { useNexStore } from '../core/store';
import {
  extractToolCommand,
  extractToolFilePath,
  extractToolPattern,
  extractToolSummary,
  extractToolTodos,
  extractToolUrl,
  normalizeToolName,
  resolveToolDiffInfo,
} from '../core/toolNormalization';
import { ChatTurnItem, ModelMeta, ThinkingEffort, ToolCallCard, WorkflowRecord } from '../core/types';
import { formatMsg, type LocaleCode, type MessageKey } from '../i18n/messages';
import { resolveCanonicalProjectPath } from './runnerWorkspaces';
import { AboutModal } from './AboutModal';
import { ACPUsagePanel } from './ACPUsagePanel';
import { ChatLoading } from './ChatLoading';
import { MagpieDetectBanner } from './MagpieDetectBanner';
import {
  applyConversationFindHighlights,
  clearConversationFindHighlights,
  collectConversationFindRanges,
  scrollConversationRangeIntoView,
} from './conversationFind';
import { ContextWindowsButton } from './ContextPopover';
import { InlinePlanApprovalCard, InlineQuestionCard, type PendingPlanApproval } from './ControlModals';
import {
  ConversationStatusPanel,
  useConversationStatusPanelHasContent,
} from './ConversationStatusPanel';
import { DirectoryBrowserModal } from './DirectoryBrowserModal';
import { MarkdownRenderer } from './MarkdownRenderer';
import {
  buildTurnTimeline,
  isTimelineNodeActive,
  partitionTurnTimeline,
  summarizeTimelineNodes,
  type TurnTimelineNode,
} from './turnTimeline';
import { VoiceInputButton } from './VoiceInputButton';
import { WorktreeDraftBar, WorktreeHeaderControl } from './WorktreeControls';

function getGreetingKey(hour: number): MessageKey {
  if (hour >= 5 && hour < 9) return 'chat.empty.greeting.morningEarly';
  if (hour >= 9 && hour < 12) return 'chat.empty.greeting.morning';
  if (hour >= 12 && hour < 14) return 'chat.empty.greeting.noon';
  if (hour >= 14 && hour < 18) return 'chat.empty.greeting.afternoon';
  if (hour >= 18 && hour < 23) return 'chat.empty.greeting.evening';
  return 'chat.empty.greeting.lateNight';
}

function parseToolArgs(tc: ToolCallCard): Record<string, unknown> {
  try {
    const parsed = JSON.parse(tc.argsText || '{}');
    return parsed && typeof parsed === 'object' ? (parsed as Record<string, unknown>) : {};
  } catch {
    return {};
  }
}

function extractPendingPlanApproval(
  sessionId: string | null,
  stream: SessionStreamState,
  permissionMode: 'full_access' | 'interactive' | 'read_only' | 'plan',
): PendingPlanApproval | null {
  if (!sessionId || stream.running || permissionMode !== 'plan') return null;
  const lastItem = stream.items[stream.items.length - 1];
  if (!lastItem || lastItem.role !== 'assistant' || lastItem.streaming) return null;
  let planCall: ToolCallCard | null = null;
  for (let i = lastItem.toolCalls.length - 1; i >= 0; i--) {
    const tc = lastItem.toolCalls[i];
    if (tc.status === 'completed' && normalizeToolName(tc.name) === 'exit_plan_mode') {
      planCall = tc;
      break;
    }
  }
  if (!planCall) return null;
  const args = parseToolArgs(planCall);
  const title = typeof args.title === 'string' ? args.title.trim() : '';
  const argMarkdown =
    (typeof args.plan_markdown === 'string' && args.plan_markdown.trim()) ||
    (typeof args.plan === 'string' && args.plan.trim()) ||
    (typeof args.content === 'string' && args.content.trim()) ||
    '';
  const markdown = argMarkdown || lastItem.text.trim();
  return {
    key: `${sessionId}:${planCall.id}`,
    toolCallId: planCall.id,
    title,
    markdown,
  };
}

interface ParsedArtifactRef {
  artifact_id: string;
  name: string;
  kind?: string;
  mime_type?: string;
  sha256?: string;
  download_url: string;
  size_bytes?: number;
}

function formatArtifactBytes(bytes?: number): string {
  if (!bytes || bytes <= 0) return '0 B';
  if (bytes >= 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  if (bytes >= 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${bytes} B`;
}

function detectArtifactPreviewKind(
  name?: string,
  mimeType?: string,
  kind?: string,
): 'image' | 'pdf' | 'html' | null {
  const lowerName = (name || '').toLowerCase();
  const lowerMime = (mimeType || '').toLowerCase().split(';')[0].trim();
  if (
    kind === 'screenshot' ||
    (lowerMime.startsWith('image/') && !lowerMime.includes('svg')) ||
    /\.(png|jpe?g|gif|webp)$/.test(lowerName)
  ) {
    return 'image';
  }
  if (lowerMime === 'application/pdf' || /\.pdf$/.test(lowerName)) {
    return 'pdf';
  }
  if (lowerMime === 'text/html' || /\.html?$/.test(lowerName)) {
    return 'html';
  }
  return null;
}

function ArtifactAttachmentCard({ art, locale }: { art: ParsedArtifactRef; locale: LocaleCode }) {
  const openImagePreview = useNexStore((s) => s.openImagePreview);
  const previewKind = detectArtifactPreviewKind(art.name, art.mime_type, art.kind);
  const isImage = previewKind === 'image';
  const dlHref = art.download_url.includes('?') ? `${art.download_url}&download=1` : `${art.download_url}?download=1`;
  const openInPagePreview = () => {
    if (!previewKind) return;
    openImagePreview({
      src: art.download_url,
      alt: art.name || art.artifact_id,
      kind: previewKind,
      downloadUrl: dlHref,
    });
  };
  return (
    <div
      data-testid={`artifact-card-${art.artifact_id}`}
      className="mt-1.5 rounded-xl border border-border bg-card p-2.5 text-ui-xs"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-2">
          <FileText className="size-3.5 shrink-0 text-brand-blue" />
          {previewKind ? (
            <button
              type="button"
              data-testid={`artifact-open-${art.artifact_id}`}
              onClick={openInPagePreview}
              className="truncate text-left font-medium text-foreground underline-offset-2 hover:text-brand-blue hover:underline"
            >
              {art.name || art.artifact_id}
            </button>
          ) : (
            <span className="truncate font-medium text-foreground">{art.name || art.artifact_id}</span>
          )}
          {art.kind && (
            <span className="rounded bg-surface px-1.5 py-0.5 font-mono text-[10px] text-foreground-subtle">
              {art.kind}
            </span>
          )}
          <span className="font-mono text-[11px] text-foreground-subtlest">
            {formatArtifactBytes(art.size_bytes)}
          </span>
          {art.sha256 && (
            <span className="hidden font-mono text-[10px] text-foreground-subtlest sm:inline">
              {art.sha256.slice(0, 12)}
            </span>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          {previewKind && (
            <button
              type="button"
              data-testid={`artifact-preview-${art.artifact_id}`}
              onClick={openInPagePreview}
              className="inline-flex h-6 shrink-0 items-center gap-1 rounded-md border border-border bg-surface px-2 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover"
            >
              <Eye className="size-3" />
              <span>{formatMsg(locale, 'artifact.preview')}</span>
            </button>
          )}
          <a
            href={dlHref}
            download={art.name || art.artifact_id}
            className="inline-flex h-6 shrink-0 items-center gap-1 rounded-md border border-border bg-surface px-2 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover"
          >
            <Download className="size-3" />
            <span>{formatMsg(locale, 'artifact.download')}</span>
          </a>
        </div>
      </div>
      {isImage && (
        <button
          type="button"
          data-testid={`artifact-thumb-${art.artifact_id}`}
          onClick={openInPagePreview}
          className="mt-2 block cursor-zoom-in text-left"
        >
          <img
            src={art.download_url}
            alt={art.name || art.artifact_id}
            className="max-h-48 rounded-lg border border-border object-contain transition-opacity hover:opacity-90"
          />
        </button>
      )}
    </div>
  );
}

function parseSingleArtifact(output: string): ParsedArtifactRef | null {
  try {
    const obj = JSON.parse(output) as Record<string, unknown>;
    if (obj && typeof obj.artifact_id === 'string' && typeof obj.download_url === 'string') {
      return obj as unknown as ParsedArtifactRef;
    }
  } catch {
    // ignore non-json
  }
  return null;
}

function parseRemoteSubagentExtras(output: string): {
  artifacts: ParsedArtifactRef[];
  patchHeader?: { id: string; files: number; add: number; del: number };
  patchDiff?: string;
} {
  const artifacts: ParsedArtifactRef[] = [];
  const artMarker = '[Remote Artifacts]\n';
  const artIdx = output.indexOf(artMarker);
  if (artIdx >= 0) {
    const rest = output.slice(artIdx + artMarker.length);
    const patchIdx = rest.indexOf('\n[Remote Patch ');
    const jsonChunk = (patchIdx >= 0 ? rest.slice(0, patchIdx) : rest).trim();
    try {
      const arr = JSON.parse(jsonChunk);
      if (Array.isArray(arr)) {
        for (const it of arr) {
          if (it && typeof it.artifact_id === 'string' && typeof it.download_url === 'string') {
            artifacts.push(it as ParsedArtifactRef);
          }
        }
      }
    } catch {
      // ignore malformed artifact slice
    }
  }
  let patchHeader: { id: string; files: number; add: number; del: number } | undefined;
  let patchDiff: string | undefined;
  const patchMatch = /\[Remote Patch ([^:]+): (\d+) file\(s\), \+(\d+)\/-(\d+)\]\n(?:```diff\n([\s\S]*?)```)?/.exec(output);
  if (patchMatch) {
    patchHeader = {
      id: patchMatch[1],
      files: Number(patchMatch[2]),
      add: Number(patchMatch[3]),
      del: Number(patchMatch[4]),
    };
    patchDiff = patchMatch[5]?.trimEnd();
  }
  return { artifacts, patchHeader, patchDiff };
}

function baseName(pathText: string): string {
  return pathText.split(/[\\/]/).filter(Boolean).pop() || pathText;
}

function truncateText(raw: string, max = 64): string {
  const single = raw.replace(/\s+/g, ' ').trim();
  return single.length > max ? `${single.slice(0, max)}…` : single;
}

function DiffBody({ diff }: { diff: string }) {
  const lines = diff.split('\n');
  return (
    <>
      {lines.map((line, idx) => {
        const added = line.startsWith('+') && !line.startsWith('+++');
        const removed = line.startsWith('-') && !line.startsWith('---');
        const style = added
          ? { backgroundColor: 'var(--color-diff-added-bg)', color: 'var(--color-diff-added-fg)' }
          : removed
            ? { backgroundColor: 'var(--color-diff-removed-bg)', color: 'var(--color-diff-removed-fg)' }
            : undefined;
        return (
          <div key={idx} style={style} className="whitespace-pre px-2.5 py-[1px] text-foreground-subtle">
            {line.length > 0 ? line : ' '}
          </div>
        );
      })}
    </>
  );
}

function ToolIndeterminateBar({ active }: { active: boolean }) {
  if (!active) return null;
  return (
    <div className="relative mt-1 h-[2px] w-48 overflow-hidden rounded-full bg-foreground/10">
      <div className="tool-call-progress-indeterminate absolute inset-y-0 w-1/3 rounded-full bg-foreground/45" />
    </div>
  );
}

function ToolSummaryRow({ tc, dense = false }: { tc: ToolCallCard; dense?: boolean }) {
  const locale = useNexStore((s) => s.locale);
  const openFileInPreviewTab = useNexStore((s) => s.openFileInPreviewTab);
  const activeSessionId = useNexStore((s) => s.activeSessionId);
  const childSessionsByParent = useNexStore((s) => s.childSessionsByParent);
  const models = useNexStore((s) => s.models);
  const [manualOpen, setManualOpen] = useState<boolean | null>(null);
  const open = manualOpen ?? false;
  const setOpen = (updater: boolean | ((v: boolean) => boolean)) => {
    setManualOpen((prev) => {
      const current = prev ?? false;
      return typeof updater === 'function' ? updater(current) : updater;
    });
  };

  const args = parseToolArgs(tc);
  const toolName = normalizeToolName(tc.name);
  const running = tc.status === 'running';
  const output = tc.finalOutput || tc.streamOutput || '';
  const filePath = extractToolFilePath(args);
  const diffInfo = resolveToolDiffInfo(tc, args);
  const diffText = diffInfo.diff;
  const additions = diffInfo.additions;
  const deletions = diffInfo.deletions;
  const rowClass = dense ? 'text-ui-sm' : 'text-ui-caption';
  const isError = tc.status === 'error';
  const iconToneClass = isError ? 'text-amber-600 dark:text-amber-400' : 'text-foreground-subtlest';

  const label = (key: MessageKey) =>
    running ? (
      <span className="shrink-0 font-normal animated-gradient-text">{formatMsg(locale, key)}</span>
    ) : (
      <span
        className={`inline-flex shrink-0 items-center gap-1 font-normal ${
          isError ? 'text-amber-700 dark:text-amber-400' : 'text-foreground-subtle'
        }`}
      >
        <span>{formatMsg(locale, key)}</span>
        {isError && (
          <span className="inline-flex items-center gap-0.5 rounded bg-warning-surface px-1.5 py-0.5 text-[11px] font-medium leading-none text-warning-surface-fg">
            <AlertCircle className="size-3 shrink-0" />
            <span>{formatMsg(locale, 'common.failed')}</span>
          </span>
        )}
      </span>
    );

  const chevron = () => (
    <ChevronRight
      className={`size-3.5 shrink-0 text-foreground-subtlest transition-transform ${
        open ? 'rotate-90' : isError ? 'opacity-60 group-hover/tool:opacity-100' : 'opacity-0 group-hover/tool:opacity-100'
      }`}
    />
  );

  if (toolName === 'read') {
    const canInspect = Boolean(output) && (!filePath || tc.status === 'error');
    return (
      <div className="flex max-w-full flex-col">
        <div className={`group/tool inline-flex max-w-full items-center gap-2 py-0.5 text-left ${rowClass}`}>
          <FileText className={`size-3.5 shrink-0 ${iconToneClass}`} />
          {label(running ? 'tool.reading' : 'tool.read')}
          {filePath && (
            <button
              type="button"
              onClick={() => void openFileInPreviewTab(filePath)}
              title={filePath}
              className="inline-flex min-w-0 items-center gap-1 text-foreground-subtle transition-colors hover:text-foreground hover:underline"
            >
              <span className="truncate font-mono text-ui-sm">{baseName(filePath)}</span>
            </button>
          )}
          {canInspect && (
            <button type="button" onClick={() => setOpen((v) => !v)} className="flex shrink-0 items-center">
              {chevron()}
            </button>
          )}
        </div>
        {open && canInspect && (
          <div className="nex-collapsible" data-open={true}>
            <div className="nex-collapsible-inner">
              <div className="ml-2 mt-1 max-h-60 overflow-auto border-l border-border pl-3.5 font-mono text-ui-sm whitespace-pre-wrap text-foreground-subtle">
                {output}
              </div>
            </div>
          </div>
        )}
      </div>
    );
  }

  if (toolName === 'grep' || toolName === 'glob') {
    const pattern = extractToolPattern(args, toolName);
    const summary =
      toolName === 'grep'
        ? formatMsg(locale, 'chat.find', { pattern })
        : formatMsg(locale, 'chat.listFilesMatching', { pattern });
    return (
      <div className="flex max-w-full flex-col">
        <button
          type="button"
          onClick={() => setOpen((v) => !v)}
          className={`group/tool inline-flex max-w-full items-center gap-2 py-0.5 text-left ${rowClass}`}
        >
          <Search className={`size-3.5 shrink-0 ${iconToneClass}`} />
          {label(running ? 'tool.searching' : 'tool.searched')}
          {summary && <span className="min-w-0 truncate text-foreground-subtle">{summary}</span>}
          {chevron()}
        </button>
        {open && output && (
          <div className="nex-collapsible" data-open={true}>
            <div className="nex-collapsible-inner">
              <div className="ml-2 mt-1 max-h-60 overflow-auto border-l border-border pl-3.5 font-mono text-ui-sm whitespace-pre-wrap text-foreground-subtle">
                {output}
              </div>
            </div>
          </div>
        )}
      </div>
    );
  }

  if (toolName === 'websearch') {
    const query = extractToolPattern(args, 'websearch');
    return (
      <div className="flex max-w-full flex-col">
        <button
          type="button"
          onClick={() => setOpen((v) => !v)}
          className={`group/tool inline-flex max-w-full items-center gap-2 py-0.5 text-left ${rowClass}`}
        >
          <Globe className={`size-3.5 shrink-0 ${iconToneClass}`} />
          {label(running ? 'tool.searching' : 'tool.searched')}
          {query && <span className="min-w-0 truncate text-foreground-subtle">{truncateText(query, 72)}</span>}
          {chevron()}
        </button>
        <ToolIndeterminateBar active={running} />
        {open && output && (
          <div className="nex-collapsible" data-open={true}>
            <div className="nex-collapsible-inner">
              <div className="ml-2 mt-1 max-h-60 overflow-auto border-l border-border pl-3.5 font-mono text-ui-sm whitespace-pre-wrap text-foreground-subtle">
                {output}
              </div>
            </div>
          </div>
        )}
      </div>
    );
  }

  if (toolName === 'edit' || toolName === 'write') {
    const isWrite = toolName === 'write';
    return (
      <div className="flex max-w-full flex-col">
        <div className={`group/tool inline-flex max-w-full items-center gap-2 py-0.5 text-left ${rowClass}`}>
          <Pencil className={`size-3.5 shrink-0 ${iconToneClass}`} />
          {label(running ? (isWrite ? 'tool.writing' : 'tool.editing') : isWrite ? 'tool.wrote' : 'tool.edited')}
          {filePath && (
            <button
              type="button"
              onClick={() => void openFileInPreviewTab(filePath)}
              title={filePath}
              className="inline-flex min-w-0 items-center gap-1 text-foreground-subtle transition-colors hover:text-foreground hover:underline"
            >
              <span className="truncate font-mono text-ui-sm">{baseName(filePath)}</span>
            </button>
          )}
          {(additions > 0 || deletions > 0) && (
            <span className="shrink-0 font-mono text-ui-xs tabular-nums">
              <span className="text-success">+{additions}</span> <span className="text-destructive">-{deletions}</span>
            </span>
          )}
          <button type="button" onClick={() => setOpen((v) => !v)} className="flex shrink-0 items-center">
            {chevron()}
          </button>
        </div>
        {open && Boolean(diffText || output) && (
          <div className="nex-collapsible" data-open={true}>
            <div className="nex-collapsible-inner">
              <div
                className="mb-2 mt-1.5 max-h-60 overflow-auto rounded-xl border border-border bg-card font-mono text-[12px] leading-5"
                style={{
                  boxShadow: `inset 3px 0 0 ${
                    deletions > 0 && additions === 0 ? 'var(--color-destructive)' : 'var(--color-success)'
                  }`,
                }}
              >
                {diffText ? (
                  <DiffBody diff={diffText} />
                ) : (
                  <pre className="whitespace-pre-wrap p-2.5 text-foreground-subtle">{output}</pre>
                )}
              </div>
            </div>
          </div>
        )}
      </div>
    );
  }

  if (toolName === 'bash') {
    const command = extractToolCommand(args);
    return (
      <div className="flex max-w-full flex-col">
        <button
          type="button"
          onClick={() => setOpen((v) => !v)}
          className={`group/tool inline-flex max-w-full items-center gap-2 py-0.5 text-left ${rowClass}`}
        >
          <SquareTerminal className={`size-3.5 shrink-0 ${iconToneClass}`} />
          {label(running ? 'tool.running' : 'tool.ran')}
          {command && (
            <span className="min-w-0 truncate font-mono text-ui-sm text-foreground-subtle">{truncateText(command, 68)}</span>
          )}
          {chevron()}
        </button>
        <ToolIndeterminateBar active={running} />
        {open && (
          <div className="nex-collapsible" data-open={true}>
            <div className="nex-collapsible-inner">
              <div className="mb-2 mt-1.5 rounded-xl border border-border bg-card px-3.5 py-2.5 font-mono text-ui-sm">
                <div className="truncate text-foreground-subtle">
                  <span className="text-foreground-subtlest">$ </span>
                  {command}
                </div>
                {output && (
                  <pre className="mt-1.5 max-h-52 overflow-auto whitespace-pre-wrap text-foreground-subtle">{output}</pre>
                )}
              </div>
            </div>
          </div>
        )}
      </div>
    );
  }

  if (toolName === 'browser') {
    const action = String(args.action || '');
    const targetDetail = String(
      args.url || args.ref || args.selector || args.text || args.reason || args.tab_id || '',
    );
    const images = tc.images || [];
    return (
      <div className="flex max-w-full flex-col">
        <button
          type="button"
          onClick={() => setOpen((v) => !v)}
          className={`group/tool inline-flex max-w-full items-center gap-2 py-0.5 text-left ${rowClass}`}
        >
          <Globe className={`size-3.5 shrink-0 ${iconToneClass}`} />
          <span className="shrink-0 font-medium text-foreground-subtle">
            {formatMsg(locale, running ? 'tool.browsing' : 'tool.browser')}
          </span>
          {(action || targetDetail) && (
            <span className="min-w-0 truncate font-mono text-ui-sm text-foreground-subtle">
              {truncateText([action, targetDetail].filter(Boolean).join(' '), 72)}
            </span>
          )}
          {chevron()}
        </button>
        <ToolIndeterminateBar active={running} />
        {images.length > 0 && (
          <div className="ml-5 mt-1.5 flex flex-wrap gap-2">
            {images.map((img, idx) => {
              const src =
                img.image_url ||
                (img.data_b64 ? `data:${img.mime_type || 'image/png'};base64,${img.data_b64}` : '');
              if (!src) return null;
              return (
                <button
                  key={`${tc.id}-img-${idx}`}
                  type="button"
                  data-testid={`tool-image-${idx}`}
                  onClick={() =>
                    useNexStore.getState().openImagePreview({
                      src,
                      alt: `browser-screenshot-${idx + 1}`,
                    })
                  }
                  className="group/thumb overflow-hidden rounded-lg border border-border bg-card transition-colors hover:border-foreground-subtle"
                >
                  <img
                    src={src}
                    alt={`browser-screenshot-${idx + 1}`}
                    className="max-h-28 w-auto object-cover"
                  />
                </button>
              );
            })}
          </div>
        )}
        {open && output && (
          <div className="nex-collapsible" data-open={true}>
            <div className="nex-collapsible-inner">
              <div className="ml-2 mt-1 max-h-60 overflow-auto border-l border-border pl-3.5 font-mono text-ui-sm whitespace-pre-wrap text-foreground-subtle">
                {output}
              </div>
            </div>
          </div>
        )}
      </div>
    );
  }

  if (toolName === 'webfetch') {
    const url = extractToolUrl(args);
    return (
      <div className="flex max-w-full flex-col">
        <button
          type="button"
          onClick={() => setOpen((v) => !v)}
          className={`group/tool inline-flex max-w-full items-center gap-2 py-0.5 text-left ${rowClass}`}
        >
          <Globe className={`size-3.5 shrink-0 ${iconToneClass}`} />
          <span className="shrink-0 font-medium text-foreground-subtle">
            {running ? (formatMsg(locale, 'chat.fetching')) : formatMsg(locale, 'chat.fetched')}
          </span>
          {url && <span className="min-w-0 truncate font-mono text-ui-sm text-foreground-subtle">{truncateText(url, 72)}</span>}
          {chevron()}
        </button>
        <ToolIndeterminateBar active={running} />
        {open && output && (
          <div className="nex-collapsible" data-open={true}>
            <div className="nex-collapsible-inner">
              <div className="ml-2 mt-1 max-h-60 overflow-auto border-l border-border pl-3.5 font-mono text-ui-sm whitespace-pre-wrap text-foreground-subtle">
                {output}
              </div>
            </div>
          </div>
        )}
      </div>
    );
  }

  if (toolName === 'enter_plan_mode') {
    const reason = String(args.reason || '').trim();
    return (
      <div className="flex max-w-full flex-col">
        <button
          type="button"
          onClick={() => setOpen((v) => !v)}
          className={`group/tool inline-flex max-w-full items-center gap-2 py-0.5 text-left ${rowClass}`}
        >
          <ListTodo className={`size-3.5 shrink-0 ${iconToneClass}`} />
          <span className="shrink-0 font-medium text-foreground-subtle">
            {running ? formatMsg(locale, 'planCard.enteringPlanMode') : formatMsg(locale, 'planCard.enteredPlanMode')}
          </span>
          {reason && <span className="min-w-0 truncate text-foreground-subtle">{truncateText(reason, 72)}</span>}
          {output && chevron()}
        </button>
        {open && output && (
          <div className="nex-collapsible" data-open={true}>
            <div className="nex-collapsible-inner">
              <div className="ml-2 mt-1 max-h-40 overflow-auto border-l border-border pl-3.5 text-ui-sm whitespace-pre-wrap text-foreground-subtle">
                {output}
              </div>
            </div>
          </div>
        )}
      </div>
    );
  }

  if (toolName === 'exit_plan_mode') {
    const planTitle = String(args.title || '').trim();
    const planMarkdown =
      (typeof args.plan_markdown === 'string' && args.plan_markdown.trim()) ||
      (typeof args.plan === 'string' && args.plan.trim()) ||
      '';
    return (
      <div className="flex max-w-full flex-col">
        <button
          type="button"
          onClick={() => setOpen((v) => !v)}
          className={`group/tool inline-flex max-w-full items-center gap-2 py-0.5 text-left ${rowClass}`}
        >
          <ListTodo className={`size-3.5 shrink-0 ${iconToneClass}`} />
          <span className="shrink-0 font-medium text-foreground-subtle">
            {running ? formatMsg(locale, 'planCard.submittingPlan') : formatMsg(locale, 'planCard.submittedPlan')}
          </span>
          {planTitle && <span className="min-w-0 truncate text-foreground-subtle">{truncateText(planTitle, 72)}</span>}
          {(planMarkdown || output) && chevron()}
        </button>
        {open && (planMarkdown || output) && (
          <div className="nex-collapsible" data-open={true}>
            <div className="nex-collapsible-inner">
              <div className="ml-2 mt-1.5 max-h-72 overflow-y-auto overflow-x-hidden rounded-xl border border-border bg-surface/60 px-3.5 py-2.5 text-foreground">
                {planMarkdown ? (
                  <MarkdownRenderer content={planMarkdown} compact />
                ) : (
                  <div className="text-ui-sm whitespace-pre-wrap text-foreground-subtle">{output}</div>
                )}
              </div>
            </div>
          </div>
        )}
      </div>
    );
  }

  if (toolName === 'ask_user_question') {
    const firstListed = Array.isArray(args.questions)
      ? (args.questions[0] as { question?: string } | undefined)?.question
      : undefined;
    const question = String(args.question || args.Question || firstListed || '');
    return (
      <div className="flex max-w-full flex-col">
        <button
          type="button"
          onClick={() => setOpen((v) => !v)}
          className={`group/tool inline-flex max-w-full items-center gap-2 py-0.5 text-left ${rowClass}`}
        >
          <CircleHelp className={`size-3.5 shrink-0 ${iconToneClass}`} />
          <span className="shrink-0 font-medium text-foreground-subtle">
            {running ? (formatMsg(locale, 'chat.asking')) : formatMsg(locale, 'chat.asked')}
          </span>
          {question && <span className="min-w-0 truncate text-foreground-subtle">{truncateText(question, 72)}</span>}
          {chevron()}
        </button>
        {open && output && (
          <div className="nex-collapsible" data-open={true}>
            <div className="nex-collapsible-inner">
              <div className="ml-2 mt-1 max-h-40 overflow-auto border-l border-border pl-3.5 text-ui-sm whitespace-pre-wrap text-foreground-subtle">
                {output}
              </div>
            </div>
          </div>
        )}
      </div>
    );
  }

  if (toolName === 'task_output' || toolName === 'task_stop') {
    const taskId = String(args.task_id || '');
    const title =
      toolName === 'task_stop'
        ? formatMsg(locale, 'chat.stoppedTask')
        : running
          ? formatMsg(locale, 'chat.checkingTask')
          : formatMsg(locale, 'chat.checkedTask');
    return (
      <div className="flex max-w-full flex-col">
        <button
          type="button"
          onClick={() => setOpen((v) => !v)}
          className={`group/tool inline-flex max-w-full items-center gap-2 py-0.5 text-left ${rowClass}`}
        >
          <SquareTerminal className={`size-3.5 shrink-0 ${iconToneClass}`} />
          <span className="shrink-0 font-medium text-foreground-subtle">{title}</span>
          {taskId && <span className="min-w-0 truncate font-mono text-ui-sm text-foreground-subtle">{taskId}</span>}
          {chevron()}
        </button>
        {open && output && (
          <div className="nex-collapsible" data-open={true}>
            <div className="nex-collapsible-inner">
              <pre className="ml-2 mt-1 max-h-60 overflow-auto border-l border-border pl-3.5 font-mono text-ui-sm whitespace-pre-wrap text-foreground-subtle">
                {output}
              </pre>
            </div>
          </div>
        )}
      </div>
    );
  }

  if (toolName === 'codemode') {
    const summary = truncateText(String(args.title || args.description || args.code || ''), 56);
    return (
      <div className="flex max-w-full flex-col">
        <button
          type="button"
          onClick={() => setOpen((v) => !v)}
          className={`group/tool inline-flex max-w-full items-center gap-2 py-0.5 text-left ${rowClass}`}
        >
          <Plug className={`size-3.5 shrink-0 ${iconToneClass}`} />
          <span className="shrink-0 font-medium text-foreground-subtle">{formatMsg(locale, 'tool.mcp')}</span>
          <span className="shrink-0 font-mono text-foreground-subtle">codemode</span>
          {summary && <span className="min-w-0 truncate text-foreground-subtle">{summary}</span>}
          {chevron()}
        </button>
        <ToolIndeterminateBar active={running} />
        {open && output && (
          <div className="nex-collapsible" data-open={true}>
            <div className="nex-collapsible-inner">
              <div className="mb-2 mt-1.5 max-h-60 overflow-auto rounded-xl border border-border bg-card p-2.5 font-mono text-[12px] leading-5 whitespace-pre-wrap text-foreground-subtle">
                {output}
              </div>
            </div>
          </div>
        )}
      </div>
    );
  }

  if (toolName === 'publish_artifact') {
    const art = !running && tc.status !== 'error' ? parseSingleArtifact(output) : null;
    const summary = String(args.name || args.path || '');
    return (
      <div className="flex max-w-full flex-col">
        <button
          type="button"
          onClick={() => setOpen((v) => !v)}
          className={`group/tool inline-flex max-w-full items-center gap-2 py-0.5 text-left ${rowClass}`}
        >
          <FileText className={`size-3.5 shrink-0 ${iconToneClass} ${running ? 'animate-pulse' : ''}`} />
          <span className={`shrink-0 font-medium ${running ? 'animated-gradient-text' : 'text-foreground-subtle'}`}>
            {formatMsg(locale, 'artifact.title')}
          </span>
          {summary && <span className="min-w-0 truncate font-mono text-foreground-subtle">{summary}</span>}
          {chevron()}
        </button>
        {art && <ArtifactAttachmentCard art={art} locale={locale} />}
        {!art && open && output && (
          <div className="mb-2 mt-1.5 max-h-60 overflow-auto rounded-xl border border-border bg-card p-2.5 font-mono text-[12px] leading-5 whitespace-pre-wrap text-foreground-subtle">
            {output}
          </div>
        )}
      </div>
    );
  }

  if (toolName === 'subagent') {
    const summary = truncateText(String(args.prompt || args.Prompt || args.description || args.title || ''), 60);
    const agentName = String(args.agent_type || args.Role || args.TypeName || args.agent || args.name || '').trim();
    const modelLabel = resolveSubagentModelLabel({
      models,
      childSessions: activeSessionId ? childSessionsByParent[activeSessionId] : undefined,
      toolCallId: tc.id,
      explicitModel: args.model ?? args.Model,
    });
    const extras = !running && output ? parseRemoteSubagentExtras(output) : { artifacts: [] };
    return (
      <div className="flex max-w-full flex-col">
        <button
          type="button"
          onClick={() => setOpen((v) => !v)}
          className={`group/tool inline-flex max-w-full items-center gap-2 py-0.5 text-left ${rowClass}`}
        >
          <Bot className={`size-3.5 shrink-0 ${iconToneClass} ${running ? 'animate-pulse' : ''}`} />
          <span className={`shrink-0 font-medium ${running ? 'animated-gradient-text' : 'text-foreground-subtle'}`}>
            {formatMsg(locale, 'tool.subagent')}
          </span>
          {agentName && (
            <span className="shrink-0 font-mono text-ui-xs text-foreground-subtle">{agentName}</span>
          )}
          {modelLabel && (
            <span
              data-testid={`subagent-tool-model-${tc.id}`}
              className="shrink-0 rounded bg-surface px-1.5 py-0.5 font-mono text-[11px] leading-none text-foreground-subtle"
            >
              {modelLabel}
            </span>
          )}
          {summary && <span className="min-w-0 truncate text-foreground-subtle">{summary}</span>}
          {chevron()}
        </button>
        <ToolIndeterminateBar active={running} />
        {extras.artifacts.map((art) => (
          <ArtifactAttachmentCard key={art.artifact_id} art={art} locale={locale} />
        ))}
        {extras.patchHeader && (
          <div
            data-testid={`remote-patch-card-${extras.patchHeader.id}`}
            className="mt-1.5 rounded-xl border border-border bg-card p-2.5 text-ui-xs"
          >
            <div className="flex items-center gap-1.5 font-medium text-foreground">
              <GitBranch className="size-3.5 shrink-0 text-brand-blue" />
              <span>
                {formatMsg(locale, 'patch.remoteSummary', {
                  id: extras.patchHeader.id,
                  files: extras.patchHeader.files,
                  add: extras.patchHeader.add,
                  del: extras.patchHeader.del,
                })}
              </span>
            </div>
            {open && extras.patchDiff && (
              <pre className="mt-2 max-h-60 overflow-auto rounded-lg border border-border bg-surface p-2 font-mono text-[11px] leading-relaxed whitespace-pre-wrap text-foreground-subtle">
                {extras.patchDiff}
              </pre>
            )}
          </div>
        )}
        {open && output && (
          <div className="nex-collapsible" data-open={true}>
            <div className="nex-collapsible-inner">
              <div className="ml-2 mt-1 max-h-60 overflow-auto border-l border-border pl-3.5 text-ui-sm whitespace-pre-wrap text-foreground-subtle">
                {output}
              </div>
            </div>
          </div>
        )}
      </div>
    );
  }

  if (toolName === 'todo_write' || toolName === 'todo_read') {
    const rawTodos = extractToolTodos(args) || [];
    const doneCount = rawTodos.filter((it) => it.status === 'completed').length;
    const activeTodo = rawTodos.find((it) => it.status === 'in_progress') || rawTodos[0];
    return (
      <div className={`group/tool inline-flex max-w-full items-center gap-2 py-0.5 text-left ${rowClass}`}>
        <ListTodo className="size-3.5 shrink-0 text-foreground-subtlest" />
        <span className="shrink-0 font-medium text-foreground-subtle">
          {formatMsg(locale, 'chat.updatedPlan')}
        </span>
        {activeTodo?.content && <span className="min-w-0 truncate text-foreground-subtle">{activeTodo.content}</span>}
        {rawTodos.length > 0 && (
          <span className="shrink-0 font-mono text-ui-xs tabular-nums text-nex-helper">
            {doneCount}/{rawTodos.length}
          </span>
        )}
      </div>
    );
  }

  return (
    <div className="flex max-w-full flex-col">
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        className={`group/tool inline-flex max-w-full items-center gap-2 py-0.5 text-left ${rowClass}`}
      >
        <Plug className="size-3.5 shrink-0 text-foreground-subtlest" />
        <span className={`shrink-0 font-mono font-medium ${running ? 'animated-gradient-text' : 'text-foreground-subtle'}`}>
          {toolName || tc.name}
        </span>
        <span className="min-w-0 truncate text-foreground-subtle">
          {truncateText(extractToolSummary(args), 56)}
        </span>
        {chevron()}
      </button>
      {open && output && (
        <div className="mb-2 mt-1.5 max-h-60 overflow-auto rounded-xl border border-border bg-card p-2.5 font-mono text-[12px] leading-5 whitespace-pre-wrap text-foreground-subtle">
          {output}
        </div>
      )}
    </div>
  );
}

function ChangeSummaryCard({ item }: { item: ChatTurnItem }) {
  const locale = useNexStore((s) => s.locale);
  const openRightTab = useNexStore((s) => s.openRightTab);
  const openFileInPreviewTab = useNexStore((s) => s.openFileInPreviewTab);
  const [open, setOpen] = useState(false);

  const files = useMemo(() => {
    const map = new Map<string, { path: string; adds: number; dels: number }>();
    for (const tc of item.toolCalls) {
      const canonical = normalizeToolName(tc.name);
      if ((canonical !== 'edit' && canonical !== 'write') || tc.status !== 'completed') continue;
      const args = parseToolArgs(tc);
      const path = extractToolFilePath(args);
      if (!path) continue;
      const diffInfo = resolveToolDiffInfo(tc, args);
      const prev = map.get(path) || { path, adds: 0, dels: 0 };
      prev.adds += diffInfo.additions;
      prev.dels += diffInfo.deletions;
      map.set(path, prev);
    }
    return Array.from(map.values());
  }, [item.toolCalls]);

  if (files.length === 0) return null;

  const totalAdds = files.reduce((sum, f) => sum + f.adds, 0);
  const totalDels = files.reduce((sum, f) => sum + f.dels, 0);

  return (
    <div className="rounded-xl border border-border bg-card">
      <div className="flex h-10 items-center justify-between gap-2 px-3">
        <button
          type="button"
          onClick={() => setOpen((v) => !v)}
          className="flex min-w-0 items-center gap-1.5 text-left text-ui-base text-foreground summary-hover-text"
        >
          <ChevronRight
            className={`size-3.5 shrink-0 text-foreground-subtle transition-transform ${open ? 'rotate-90' : ''}`}
          />
          <span className="truncate">{formatMsg(locale, 'tool.filesChanged', { n: files.length })}</span>
          <span className="shrink-0 font-mono text-ui-xs tabular-nums">
            <span className="text-success">+{totalAdds}</span> <span className="text-destructive">-{totalDels}</span>
          </span>
        </button>
        <div className="flex shrink-0 items-center gap-1">
          <button
            type="button"
            onClick={() => void openRightTab('review')}
            className="h-6 rounded-md px-2 text-ui-sm font-medium text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
          >
            {formatMsg(locale, 'sidePane.review')}
          </button>
          <button
            type="button"
            onClick={() => void openFileInPreviewTab(files[0].path)}
            className="h-6 rounded-md px-2 text-ui-sm font-medium text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
          >
            {formatMsg(locale, 'tool.open')}
          </button>
        </div>
      </div>
      {open && (
        <div className="nex-collapsible" data-open={true}>
          <div className="nex-collapsible-inner">
            <div className="border-t border-border py-1">
              {files.map((f) => (
                <button
                  key={f.path}
                  type="button"
                  onClick={() => void openFileInPreviewTab(f.path)}
                  className="flex w-full items-center justify-between gap-2 px-3 py-1 text-left text-ui-sm transition-colors hover:bg-hover"
                >
                  <span className="truncate font-mono text-foreground-subtle">{f.path}</span>
                  <span className="shrink-0 font-mono text-ui-xs tabular-nums">
                    <span className="text-success">+{f.adds}</span> <span className="text-destructive">-{f.dels}</span>
                  </span>
                </button>
              ))}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

function cleanUserDisplayText(raw: string): string {
  const goalMatch = /<untrusted_objective>\s*([\s\S]*?)\s*<\/untrusted_objective>/i.exec(raw);
  if (goalMatch && goalMatch[1]) {
    return `/goal ${goalMatch[1].trim()}`;
  }
  return raw.replace(/<system-reminder>[\s\S]*?<\/system-reminder>/gi, '').trim() || raw;
}

// Shared tokenizer for `/command`, `@file`, and `#session` tokens in both Composer and UserBubble.
// Matches delimited display session tokens (`\u2060#Title\u2060`) and `#sess_...` anywhere (including after CJK text
// without spaces), as well as whitespace-delimited `/command`, `@file`, and `#tag`.
const SPECIAL_TOKEN_RE = /(\u2060#[^\u2060\n]+\u2060|#(?:sess|session)_[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)*)|(^|[\s\n])(\/[a-zA-Z][a-zA-Z0-9:_-]*(?=$|[\s\n])|@[\p{L}\p{N}._/~:-]+|#[a-zA-Z][a-zA-Z0-9_-]*(?:\.[a-zA-Z0-9_-]+)*)/gu;

const BUILTIN_SLASH_COMMAND_SET = new Set([
  '/compact',
  '/goal',
  '/plan',
  '/exit-plan',
  '/clear',
  '/help',
  '/model',
  '/effort',
  '/status',
  '/new',
  '/fork',
  '/export',
  '/skills',
  '/agents',
  '/mcp',
]);

function isKnownSlashCommand(token: string, knownSlashCommands?: ReadonlySet<string>): boolean {
  const lower = token.toLowerCase();
  if (BUILTIN_SLASH_COMMAND_SET.has(lower)) return true;
  if (knownSlashCommands && knownSlashCommands.has(lower)) return true;
  return false;
}

function renderHighlightedSpecialTokens(
  raw: string,
  opts?: {
    onClickSessionRef?: (refId: string) => void;
    sessions?: Array<{ id: string; title?: string }>;
    locale?: LocaleCode;
    forBackdrop?: boolean;
    knownSlashCommands?: ReadonlySet<string>;
  },
) {
  if (!raw) return null;
  const nodes: ReactNode[] = [];
  let last = 0;
  let keyIdx = 0;
  for (const m of raw.matchAll(SPECIAL_TOKEN_RE)) {
    const matchStart = m.index ?? 0;
    const isDirectSessionRef = Boolean(m[1]);
    const prefix = isDirectSessionRef ? '' : m[2] || '';
    const token = isDirectSessionRef ? m[1] : m[3] || '';
    const tokenStart = matchStart + prefix.length;
    if (tokenStart > last) {
      nodes.push(<span key={`t_${keyIdx++}`}>{raw.slice(last, tokenStart)}</span>);
    }
    if (token.startsWith('/')) {
      if (!isKnownSlashCommand(token, opts?.knownSlashCommands)) {
        nodes.push(<span key={`plain_cmd_${keyIdx++}`}>{token}</span>);
        last = tokenStart + token.length;
        continue;
      }
      nodes.push(
        <span
          key={`cmd_${keyIdx++}`}
          className={
            opts?.forBackdrop
              ? 'rounded bg-violet-500/15 text-violet-600 dark:text-violet-400'
              : 'inline-block rounded bg-violet-500/12 px-1 py-0.5 font-mono text-[0.92em] font-medium text-violet-600 dark:text-violet-400'
          }
        >
          {token}
        </span>,
      );
    } else if (token.startsWith('@')) {
      nodes.push(
        <span
          key={`file_${keyIdx++}`}
          className={
            opts?.forBackdrop
              ? 'rounded bg-emerald-500/15 text-emerald-700 dark:text-emerald-400'
              : 'inline-block rounded bg-emerald-500/12 px-1 py-0.5 font-mono text-[0.92em] font-medium text-emerald-700 dark:text-emerald-400'
          }
        >
          {token}
        </span>,
      );
    } else if (token.startsWith(SESSION_REF_BOUNDARY)) {
      // Delimited inline session reference (`\u2060#Title\u2060`) rendered as a link-like highlighted span
      // in the composer backdrop so its character metrics stay 1:1 with the transparent textarea.
      nodes.push(
        <span
          key={`sref_${keyIdx++}`}
          data-testid={opts?.forBackdrop ? 'composer-inline-session-ref' : undefined}
          className="rounded bg-brand-blue/12 font-normal text-brand-blue underline decoration-brand-blue/45 underline-offset-2"
        >
          {token}
        </span>,
      );
    } else if (token.startsWith('#')) {
      const refId = token.slice(1);
      if (!opts?.forBackdrop && (refId.startsWith('sess_') || refId.startsWith('session_')) && opts?.onClickSessionRef) {
        const target = opts.sessions?.find((s) => s.id === refId);
        const label = target?.title || refId;
        nodes.push(
          <button
            key={`ref_${keyIdx++}`}
            type="button"
            onClick={() => opts.onClickSessionRef?.(refId)}
            title={opts.locale ? formatMsg(opts.locale, 'chat.openReferencedSession', { refId }) : refId}
            className="mx-0.5 inline-flex max-w-[260px] items-center gap-0.5 rounded bg-brand-blue/12 px-1 py-0.5 align-baseline font-medium text-brand-blue underline decoration-brand-blue/45 underline-offset-2 transition-colors hover:bg-brand-blue/20"
          >
            <Hash className="size-3 shrink-0" />
            <span className="truncate">{label}</span>
          </button>,
        );
      } else {
        nodes.push(
          <span
            key={`hash_${keyIdx++}`}
            className={
              opts?.forBackdrop
                ? 'rounded bg-brand-blue/12 text-brand-blue underline decoration-brand-blue/45 underline-offset-2'
                : 'inline-block rounded bg-brand-blue/12 px-1 py-0.5 font-mono text-[0.92em] font-medium text-brand-blue'
            }
          >
            {token}
          </span>,
        );
      }
    }
    last = tokenStart + token.length;
  }
  if (last < raw.length) {
    nodes.push(<span key={`tail_${keyIdx++}`}>{raw.slice(last)}</span>);
  }
  return nodes;
}

function UserBubble({
  text,
  images,
  seq,
  canEdit = true,
}: {
  text: string;
  images?: ChatTurnItem['images'];
  seq?: number;
  canEdit?: boolean;
}) {
  const locale = useNexStore((s) => s.locale);
  const activeSessionId = useNexStore((s) => s.activeSessionId);
  const sessions = useNexStore((s) => s.sessions);
  const selectSession = useNexStore((s) => s.selectSession);
  const setComposerText = useNexStore((s) => s.setComposerText);
  const startEditingMessage = useNexStore((s) => s.startEditingMessage);
  const deleteMessageFromSeq = useNexStore((s) => s.deleteMessageFromSeq);
  const forkSession = useNexStore((s) => s.forkSession);
  const forkingSessionId = useNexStore((s) => s.forkingSessionId);
  const openImagePreview = useNexStore((s) => s.openImagePreview);
  const isForking = Boolean(activeSessionId && forkingSessionId === activeSessionId);
  const [copied, setCopied] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const displayText = cleanUserDisplayText(text);
  const { bodyText, attachedFiles } = useMemo(
    () => splitAttachedFilesFromUserText(displayText),
    [displayText],
  );

  const renderRichUserText = (raw: string) =>
    renderHighlightedSpecialTokens(raw, {
      onClickSessionRef: (refId) => void selectSession(refId),
      sessions,
      locale,
    });

  const copy = () => {
    void navigator.clipboard?.writeText(displayText);
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1400);
  };

  return (
    <div className="group flex flex-col items-end">
      {images && images.length > 0 && (
        <div className="mb-1.5 flex flex-wrap justify-end gap-1.5">
          {images.map((img, idx) => {
            const src = img.image_url || (img.data_b64 ? `data:${img.mime_type || 'image/png'};base64,${img.data_b64}` : '');
            if (!src) return null;
            return (
              <button
                key={idx}
                type="button"
                data-testid={`user-image-${idx}`}
                onClick={() => openImagePreview({ src, alt: `attachment-${idx + 1}` })}
                className="group/img relative cursor-zoom-in overflow-hidden rounded-xl border border-border shadow-xs transition-shadow hover:shadow-md"
              >
                <img
                  src={src}
                  alt={`attachment-${idx + 1}`}
                  className="max-h-36 max-w-48 object-cover transition-transform duration-150 group-hover/img:scale-[1.02]"
                />
              </button>
            );
          })}
        </div>
      )}
      {attachedFiles.length > 0 && (
        <div
          data-testid="user-attached-files"
          className="mb-1.5 flex max-w-full flex-wrap justify-end gap-1.5 @min-[624px]/conversation:max-w-xl"
        >
          {attachedFiles.map((file, idx) => (
            <div
              key={`${file.path}-${idx}`}
              data-testid={`user-attached-file-${idx}`}
              title={file.path}
              className="flex max-w-[260px] items-center gap-1.5 rounded-xl border border-border/70 bg-surface/80 px-2.5 py-1.5 text-ui-xs text-foreground shadow-xs"
            >
              <FileText className="size-3.5 shrink-0 text-foreground-subtle" />
              <span className="truncate font-medium">{file.name}</span>
            </div>
          ))}
        </div>
      )}
      {bodyText && (
        <div className="max-w-full whitespace-pre-wrap break-words rounded-2xl rounded-tr-sm border border-border/50 bg-user-bubble px-4 py-3 text-ui-base leading-[1.55] text-foreground @min-[624px]/conversation:max-w-xl">
          {renderRichUserText(bodyText)}
        </div>
      )}
      <div className="mt-0.5 flex items-center gap-0.5 opacity-0 transition-opacity group-hover:opacity-100" data-nex-find-ignore="true">
        <button
          type="button"
          onClick={copy}
          title={formatMsg(locale, 'common.copy')}
          className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-ui-xs text-foreground-subtlest transition-colors hover:text-foreground"
        >
          {copied ? <Check className="nex-reaction-pop size-3 text-success" /> : <Copy className="size-3" />}
          <span>{copied ? (formatMsg(locale, 'common.copied')) : formatMsg(locale, 'common.copy')}</span>
        </button>
        {canEdit && (
          <button
            type="button"
            data-testid={seq ? `edit-msg-${seq}` : undefined}
            onClick={() => {
              if (activeSessionId && seq && seq > 0) {
                startEditingMessage(activeSessionId, seq, displayText);
              } else {
                setComposerText(displayText);
              }
              window.setTimeout(() => {
                const input = document.querySelector<HTMLTextAreaElement>('[data-testid="composer-input"]');
                input?.focus();
              }, 0);
            }}
            title={formatMsg(locale, 'chat.editInComposer')}
            className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-ui-xs text-foreground-subtlest transition-colors hover:text-foreground"
          >
            <Pencil className="size-3" />
            <span>{formatMsg(locale, 'common.edit')}</span>
          </button>
        )}
        {activeSessionId && seq && seq > 0 && (
          <button
            type="button"
            data-testid={`fork-before-${seq}`}
            disabled={isForking}
            onClick={() => void forkSession(activeSessionId, { beforeSeq: seq, prefillText: displayText })}
            title={formatMsg(locale, 'chat.branchEditFromBeforeThis')}
            className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-ui-xs text-foreground-subtlest transition-colors hover:text-foreground disabled:opacity-50"
          >
            {isForking ? <LoaderCircle className="size-3 animate-spin" /> : <GitBranch className="size-3" />}
            <span>{isForking ? formatMsg(locale, 'chat.forking') : formatMsg(locale, 'chat.branchEdit')}</span>
          </button>
        )}
        {canEdit && activeSessionId && seq && seq > 0 && (
          <button
            type="button"
            data-testid={`delete-msg-${seq}`}
            onClick={() => {
              if (!confirmDelete) {
                setConfirmDelete(true);
                window.setTimeout(() => setConfirmDelete(false), 3000);
                return;
              }
              setConfirmDelete(false);
              void deleteMessageFromSeq(activeSessionId, seq);
            }}
            onMouseLeave={() => setConfirmDelete(false)}
            title={formatMsg(locale, 'chat.deleteFromHere')}
            className={`inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-ui-xs transition-colors ${
              confirmDelete
                ? 'bg-destructive/10 font-medium text-destructive'
                : 'text-foreground-subtlest hover:text-destructive'
            }`}
          >
            <Trash2 className="size-3" />
            <span>
              {confirmDelete
                ? formatMsg(locale, 'chat.confirmDeleteMessage')
                : formatMsg(locale, 'chat.deleteMessage')}
            </span>
          </button>
        )}
      </div>
    </div>
  );
}

function toolActivityLabel(tc: ToolCallCard, locale: LocaleCode): string {
  const args = parseToolArgs(tc);
  const toolName = normalizeToolName(tc.name);
  const file = baseName(extractToolFilePath(args)) || formatMsg(locale, 'common.file');
  if (toolName === 'read') return formatMsg(locale, 'chat.activity.reading', { file });
  if (toolName === 'edit') return formatMsg(locale, 'chat.activity.editing', { file });
  if (toolName === 'write') return formatMsg(locale, 'chat.activity.writing', { file });
  if (toolName === 'bash') {
    const cmd = truncateText(extractToolCommand(args), 48);
    return formatMsg(locale, 'chat.running', { cmd });
  }
  if (toolName === 'grep' || toolName === 'glob' || toolName === 'websearch') {
    return formatMsg(locale, 'chat.searchingWorkspace');
  }
  if (toolName === 'subagent') return formatMsg(locale, 'chat.delegatingToSubagent');
  return formatMsg(locale, 'chat.running2', { name: toolName || tc.name });
}

function stripMarkdownInlinePreview(raw: string): string {
  return raw
    .replace(/^#{1,6}\s+/, '')
    .replace(/^[-*+]\s+/, '')
    .replace(/^>\s+/, '')
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/`([^`]+)`/g, '$1')
    .replace(/\*\*([^*]+)\*\*/g, '$1')
    .replace(/__([^_]+)__/g, '$1')
    .replace(/\*([^*]+)\*/g, '$1')
    .replace(/_([^_]+)_/g, '$1')
    .replace(/~~([^~]+)~~/g, '$1')
    .replace(/\s+/g, ' ')
    .trim();
}

function ThinkingDisclosure({
  node,
  locale,
  defaultExpanded,
}: {
  node: Extract<TurnTimelineNode, { kind: 'thinking' }>;
  locale: LocaleCode;
  defaultExpanded: boolean;
}) {
  const isStreaming = Boolean(node.streaming);
  const [manualOpen, setManualOpen] = useState<boolean | null>(null);
  const open = manualOpen !== null ? manualOpen : defaultExpanded || isStreaming;

  const durationSec = useMemo(() => {
    if (!node.startedAt || !node.endedAt || node.endedAt <= node.startedAt) return 0;
    return Math.max(1, Math.round((node.endedAt - node.startedAt) / 1000));
  }, [node.startedAt, node.endedAt]);

  const latestLine = useMemo(() => {
    const lines = node.text
      .split('\n')
      .map((l) => stripMarkdownInlinePreview(l.trim()))
      .filter(Boolean);
    return lines.length > 0 ? truncateText(lines[lines.length - 1], 110) : '';
  }, [node.text]);

  const headerLabel = isStreaming
    ? formatMsg(locale, 'chat.thinking')
    : durationSec > 0
      ? formatMsg(locale, 'chat.thoughtForSeconds', { seconds: durationSec })
      : formatMsg(locale, 'chat.thoughtProcess');

  return (
    <div className="min-w-0" data-testid="thinking-disclosure">
      <button
        type="button"
        data-testid="thinking-header"
        onClick={() => setManualOpen((prev) => !(prev !== null ? prev : defaultExpanded || isStreaming))}
        className="flex min-h-7 w-full max-w-full items-center gap-2 py-0.5 text-left text-ui-sm text-foreground-subtle transition-colors hover:text-foreground"
      >
        <span className="flex size-4 shrink-0 items-center justify-center">
          <Sparkles className="size-3.5 text-foreground-subtlest" />
        </span>
        <span className={`shrink-0 truncate ${isStreaming ? 'animated-gradient-text' : ''}`}>{headerLabel}</span>
        <ChevronRight className={`size-3.5 shrink-0 text-foreground-subtlest transition-transform ${open ? 'rotate-90' : ''}`} />
        {!open && latestLine && (
          <span
            data-testid="thinking-preview-line"
            className="min-w-0 flex-1 truncate text-ui-xs text-nex-helper"
          >
            {latestLine}
          </span>
        )}
      </button>
      {open && (
        <div data-testid="thinking-body" className="nex-collapsible" data-open={true}>
          <div className="nex-collapsible-inner">
            <div className="ml-1.5 mb-2 mt-1 max-h-64 overflow-auto whitespace-pre-wrap border-l border-border pl-3.5 py-0.5 text-ui-sm leading-[1.65] tracking-wide text-foreground-subtle">
              {node.text}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

function ExploreToolsGroup({
  tools,
  locale,
}: {
  tools: ToolCallCard[];
  locale: LocaleCode;
}) {
  const [open, setOpen] = useState(false);

  const { summary, detailPreview } = useMemo(() => {
    let reads = 0;
    let searches = 0;
    let other = 0;
    const readFiles: string[] = [];
    for (const tc of tools) {
      const toolName = normalizeToolName(tc.name);
      if (toolName === 'read') {
        reads++;
        const fp = extractToolFilePath(parseToolArgs(tc));
        const bn = fp ? baseName(fp) : '';
        if (bn && !readFiles.includes(bn)) readFiles.push(bn);
      } else if (toolName === 'grep' || toolName === 'glob' || toolName === 'search_sessions' || toolName === 'websearch') {
        searches++;
      } else {
        other++;
      }
    }
    const parts: string[] = [];
    if (reads > 0) parts.push(formatMsg(locale, 'chat.explore.reads', { count: reads }));
    if (searches > 0) parts.push(formatMsg(locale, 'chat.explore.searches', { count: searches }));
    if (other > 0) parts.push(formatMsg(locale, 'chat.explore.other', { count: other }));
    const preview =
      readFiles.length > 1
        ? formatMsg(locale, 'chat.explore.moreFiles', { file: readFiles[0] })
        : readFiles[0] || '';
    return { summary: parts.join(' · '), detailPreview: preview };
  }, [tools, locale]);

  // A single read-only tool doesn't need an extra wrapper — render it directly.
  if (tools.length === 1) {
    return <ToolSummaryRow tc={tools[0]} dense />;
  }

  const activeTool = [...tools].reverse().find((tc) => tc.status === 'running');
  const running = Boolean(activeTool);

  return (
    <div className="min-w-0" data-testid="explore-group">
      <button
        type="button"
        data-testid="explore-group-header"
        onClick={() => setOpen((v) => !v)}
        className="flex min-h-7 w-full max-w-full items-center gap-2 py-0.5 text-left text-ui-sm text-foreground-subtle transition-colors hover:text-foreground"
      >
        <ChevronRight className={`size-3.5 shrink-0 text-foreground-subtlest transition-transform ${open ? 'rotate-90' : ''}`} />
        <FileText className="size-3.5 shrink-0 text-foreground-subtlest" />
        <span className={`shrink-0 ${running ? 'animated-gradient-text' : ''}`}>
          {running ? (activeTool ? toolActivityLabel(activeTool, locale) : formatMsg(locale, 'chat.exploring')) : formatMsg(locale, 'chat.explored')}
        </span>
        {summary && <span className="shrink-0 text-ui-xs text-nex-helper">{summary}</span>}
        {detailPreview && (
          <span className="min-w-0 truncate font-mono text-ui-xs text-nex-helper">
            · {detailPreview}
          </span>
        )}
      </button>
      {open && (
        <div data-testid="explore-group-body" className="nex-collapsible" data-open={true}>
          <div className="nex-collapsible-inner">
            <div className="ml-1.5 mb-1.5 mt-1 space-y-1 border-l border-border pl-3.5">
              {tools.map((tc) => (
                <ToolSummaryRow key={tc.id} tc={tc} dense />
              ))}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

function CommandToolsGroup({
  tools,
  locale,
}: {
  tools: ToolCallCard[];
  locale: LocaleCode;
}) {
  const [open, setOpen] = useState(false);

  const preview = useMemo(() => {
    for (const tc of tools) {
      const args = parseToolArgs(tc);
      const desc = String(args.description || args.toolSummary || '').trim();
      if (desc) return truncateText(desc, 56);
      const cmd = extractToolCommand(args);
      if (cmd) return truncateText(cmd, 56);
    }
    return '';
  }, [tools]);

  if (tools.length === 1) {
    return <ToolSummaryRow tc={tools[0]} dense />;
  }

  return (
    <div className="min-w-0" data-testid="command-group">
      <button
        type="button"
        data-testid="command-group-header"
        onClick={() => setOpen((v) => !v)}
        className="flex min-h-7 w-full max-w-full items-center gap-2 py-0.5 text-left text-ui-sm text-foreground-subtle transition-colors hover:text-foreground"
      >
        <ChevronRight className={`size-3.5 shrink-0 text-foreground-subtlest transition-transform ${open ? 'rotate-90' : ''}`} />
        <SquareTerminal className="size-3.5 shrink-0 text-foreground-subtlest" />
        <span className="shrink-0">
          {formatMsg(locale, 'chat.commands.ran', { count: tools.length })}
        </span>
        {preview && (
          <span className="min-w-0 truncate text-ui-xs text-nex-helper">
            · {preview}
          </span>
        )}
      </button>
      {open && (
        <div data-testid="command-group-body" className="nex-collapsible" data-open={true}>
          <div className="nex-collapsible-inner">
            <div className="ml-1.5 mb-1.5 mt-1 space-y-1 border-l border-border pl-3.5">
              {tools.map((tc) => (
                <ToolSummaryRow key={tc.id} tc={tc} dense />
              ))}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

function BrowserSessionGroup({
  tools,
  locale,
}: {
  tools: ToolCallCard[];
  locale: LocaleCode;
}) {
  const hasError = tools.some((tc) => tc.status === 'error');
  const [manualOpen, setManualOpen] = useState<boolean | null>(null);
  const open = manualOpen ?? hasError;

  const latestUrl = useMemo(() => {
    for (let i = tools.length - 1; i >= 0; i--) {
      const a = parseToolArgs(tools[i]);
      if (typeof a.url === 'string' && a.url.trim()) return a.url.trim();
    }
    return '';
  }, [tools]);

  const latestImages = useMemo(() => {
    const imgs: Array<{ key: string; src: string }> = [];
    for (const tc of tools) {
      for (let i = 0; i < (tc.images || []).length; i++) {
        const img = tc.images![i];
        const src =
          img.image_url || (img.data_b64 ? `data:${img.mime_type || 'image/png'};base64,${img.data_b64}` : '');
        if (src) imgs.push({ key: `${tc.id}-${i}`, src });
      }
    }
    return imgs;
  }, [tools]);

  if (tools.length === 1) {
    return <ToolSummaryRow tc={tools[0]} />;
  }

  const running = tools.some((tc) => tc.status === 'running');

  return (
    <div
      data-testid="browser-session-group"
      className="min-w-0 rounded-xl border border-border bg-surface/50 px-3 py-2"
    >
      <button
        type="button"
        data-testid="browser-group-header"
        onClick={() => setManualOpen((prev) => !(prev ?? hasError))}
        className="flex w-full max-w-full items-center gap-2 text-left text-ui-sm text-foreground-subtle transition-colors hover:text-foreground"
      >
        <Globe className="size-3.5 shrink-0 text-foreground-subtlest" />
        <span className={`shrink-0 font-medium ${running ? 'animated-gradient-text' : 'text-foreground-subtle'}`}>
          {formatMsg(locale, running ? 'tool.browsing' : 'tool.browser')}
        </span>
        <span className="shrink-0 rounded-md bg-tag px-1.5 py-0.5 text-ui-xs tabular-nums text-nex-helper">
          {formatMsg(locale, 'chat.browser.steps', { count: tools.length })}
        </span>
        {latestUrl && (
          <span className="min-w-0 flex-1 truncate font-mono text-ui-xs text-nex-helper">
            {truncateText(latestUrl, 64)}
          </span>
        )}
        {hasError && (
          <span className="inline-flex shrink-0 items-center gap-0.5 rounded bg-destructive/12 px-1.5 py-0.5 text-[11px] font-medium leading-none text-destructive">
            <AlertCircle className="size-3 shrink-0" />
            <span>{formatMsg(locale, 'common.failed')}</span>
          </span>
        )}
        <ChevronRight className={`size-3.5 shrink-0 text-foreground-subtlest transition-transform ${open ? 'rotate-90' : ''}`} />
      </button>

      {!open && latestImages.length > 0 && (
        <div className="mt-2 flex flex-wrap gap-2">
          {latestImages.map((img, idx) => (
            <button
              key={img.key}
              type="button"
              data-testid={`tool-image-${idx}`}
              onClick={() =>
                useNexStore.getState().openImagePreview({
                  src: img.src,
                  alt: `browser-screenshot-${idx + 1}`,
                })
              }
              className="group/thumb overflow-hidden rounded-lg border border-border bg-card transition-colors hover:border-foreground-subtle"
            >
              <img src={img.src} alt={`browser-screenshot-${idx + 1}`} className="max-h-28 w-auto object-cover" />
            </button>
          ))}
        </div>
      )}

      {open && (
        <div data-testid="browser-group-body" className="nex-collapsible" data-open={true}>
          <div className="nex-collapsible-inner">
            <div className="mt-2 space-y-1.5 border-t border-border/70 pt-2">
              {tools.map((tc) => (
                <ToolSummaryRow key={tc.id} tc={tc} dense />
              ))}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

export function renderWebTimelineNode(
  node: TurnTimelineNode,
  locale: LocaleCode,
  expandThinking: boolean,
) {
  if (node.kind === 'thinking') {
    return (
      <ThinkingDisclosure
        key={node.id}
        node={node}
        locale={locale}
        defaultExpanded={expandThinking}
      />
    );
  }
  if (node.kind === 'text') {
    return (
      <div key={node.id} data-testid="assistant-prose" className="min-w-0 w-full">
        <MarkdownRenderer content={node.text} streaming={Boolean(node.streaming)} />
      </div>
    );
  }
  if (node.kind === 'explore_group') {
    return <ExploreToolsGroup key={node.id} tools={node.tools} locale={locale} />;
  }
  if (node.kind === 'browser_group') {
    return <BrowserSessionGroup key={node.id} tools={node.tools} locale={locale} />;
  }
  return <ToolSummaryRow key={node.id} tc={node.tool} />;
}

/**
 * Coalesces consecutive completed, non-error shell command calls into a compact collapsible
 * CommandToolsGroup while keeping errored and currently-running commands surfaced inline.
 */
function renderWebTimelineNodes(
  nodes: TurnTimelineNode[],
  locale: LocaleCode,
  expandThinking: boolean,
): ReactNode[] {
  const out: ReactNode[] = [];
  let i = 0;
  while (i < nodes.length) {
    const cur = nodes[i];
    if (
      cur.kind === 'tool' &&
      normalizeToolName(cur.tool.name) === 'bash' &&
      cur.tool.status !== 'error' &&
      cur.tool.status !== 'running'
    ) {
      const batch: ToolCallCard[] = [cur.tool];
      let j = i + 1;
      while (j < nodes.length) {
        const nxt = nodes[j];
        if (
          nxt.kind === 'tool' &&
          normalizeToolName(nxt.tool.name) === 'bash' &&
          nxt.tool.status !== 'error' &&
          nxt.tool.status !== 'running'
        ) {
          batch.push(nxt.tool);
          j++;
        } else {
          break;
        }
      }
      if (batch.length >= 2) {
        out.push(<CommandToolsGroup key={`cmdgrp_${batch[0].id}`} tools={batch} locale={locale} />);
        i = j;
        continue;
      }
    }
    out.push(renderWebTimelineNode(cur, locale, expandThinking));
    i++;
  }
  return out;
}

function collectErrorToolCalls(nodes: TurnTimelineNode[]): ToolCallCard[] {
  const errs: ToolCallCard[] = [];
  for (const node of nodes) {
    if (node.kind === 'tool' && node.tool.status === 'error') {
      errs.push(node.tool);
    } else if (node.kind === 'explore_group' || node.kind === 'browser_group') {
      for (const t of node.tools) {
        if (t.status === 'error') errs.push(t);
      }
    }
  }
  return errs;
}

function AssistantTurnTimeline({
  item,
  locale,
  expandThinking,
  showLiveProcess,
  sessionRunning,
}: {
  item: ChatTurnItem;
  locale: LocaleCode;
  expandThinking: boolean;
  showLiveProcess: boolean;
  sessionRunning: boolean;
}) {
  const isRunning = Boolean(item.streaming) || sessionRunning;
  const nodes = useMemo(() => buildTurnTimeline(item), [item]);
  const partitioned = useMemo(
    () => partitionTurnTimeline(nodes, { streaming: isRunning }),
    [nodes, isRunning],
  );
  const [expanded, setExpanded] = useState(false);

  if (nodes.length === 0) return null;

  const { processNodes, finalNodes, summary, canCollapseProcess } = partitioned;

  // Compact live mode (default when showLiveProcess is off and expandThinking is off):
  // fold completed intermediate steps into the collapsible summary pill while keeping
  // only the currently active step(s) and any streaming final answer visible live.
  if (isRunning && !showLiveProcess && !expandThinking) {
    const finalNodeSet = new Set(finalNodes);
    const completedLiveNodes = processNodes.filter((n) => !isTimelineNodeActive(n));
    const activeNodeSet = new Set(processNodes.filter((n) => isTimelineNodeActive(n)));
    // Keep surfaced prose and active thinking/tool steps in true chronological order so a new
    // streaming step after earlier prose renders below that prose while keeping a single top pill.
    const surfacedLiveNodes = nodes.filter((n) => finalNodeSet.has(n) || activeNodeSet.has(n));
    const completedSummary = summarizeTimelineNodes(completedLiveNodes, {
      running: true,
      hasFinalNodes: finalNodes.length > 0,
    });
    const showCompletedPill = completedLiveNodes.length > 0 && completedSummary.stepCount > 0;

    return (
      <div className="min-w-0 w-full space-y-2.5" data-testid="assistant-timeline">
        {showCompletedPill && (
          <div className="min-w-0" data-testid="turn-process-summary">
            <button
              type="button"
              data-testid="turn-process-toggle"
              onClick={() => setExpanded((v) => !v)}
              className="group/proc inline-flex max-w-full items-center gap-2 rounded-lg border border-border/80 bg-surface/60 px-2.5 py-1 text-left text-ui-xs text-foreground-subtle transition-colors hover:border-border-hover hover:bg-hover/70 hover:text-foreground"
            >
              <Sparkles className="size-3.5 shrink-0 opacity-75" />
              <span className="truncate font-medium">
                {completedSummary.stepCount === 1
                  ? formatMsg(locale, 'chat.process.completedStep')
                  : formatMsg(locale, 'chat.process.completedSteps', { count: completedSummary.stepCount })}
              </span>
              {completedSummary.editedFiles > 0 && (
                <span className="shrink-0 text-foreground-subtlest">
                  ·{' '}
                  {completedSummary.editedFiles === 1
                    ? formatMsg(locale, 'chat.process.editedFile')
                    : formatMsg(locale, 'chat.process.editedFiles', { count: completedSummary.editedFiles })}
                </span>
              )}
              {(completedSummary.additions > 0 || completedSummary.deletions > 0) && (
                <span className="inline-flex shrink-0 items-center gap-1 font-mono text-[11px]">
                  {completedSummary.additions > 0 && (
                    <span className="text-diff-added-fg">+{completedSummary.additions}</span>
                  )}
                  {completedSummary.deletions > 0 && (
                    <span className="text-diff-removed-fg">-{completedSummary.deletions}</span>
                  )}
                </span>
              )}
              {completedSummary.thinkingSec > 0 && completedSummary.toolCount > 0 && (
                <span className="shrink-0 text-foreground-subtlest tabular-nums">· {completedSummary.thinkingSec}s</span>
              )}
              <ChevronRight
                className={`size-3.5 shrink-0 text-foreground-subtlest transition-transform duration-200 ${
                  expanded ? 'rotate-90' : ''
                }`}
              />
            </button>

            {expanded && (
              <div
                data-testid="turn-process-expanded"
                className="mt-2 space-y-2 border-l border-border/80 pl-3"
              >
                {renderWebTimelineNodes(completedLiveNodes, locale, false)}
              </div>
            )}
          </div>
        )}

        {renderWebTimelineNodes(surfacedLiveNodes, locale, false)}
      </div>
    );
  }

  // Once a turn finishes executing, collapse its intermediate process steps (including
  // process thumbnails) into a clean one-line summary pill so the final answer takes focus.
  const shouldCollapseProcess =
    !isRunning &&
    !expandThinking &&
    canCollapseProcess &&
    (summary.toolCount > 0 || summary.stepCount > 1);

  if (!shouldCollapseProcess) {
    return (
      <div className="min-w-0 w-full space-y-2.5" data-testid="assistant-timeline">
        {renderWebTimelineNodes(nodes, locale, expandThinking)}
      </div>
    );
  }

  const collapsedErrors = collectErrorToolCalls(processNodes);

  const primaryLabel =
    summary.toolCount === 0
      ? summary.thinkingSec > 0
        ? formatMsg(locale, 'chat.process.thoughtOnly', { sec: summary.thinkingSec })
        : formatMsg(locale, 'chat.process.thoughtBrief')
      : summary.stepCount === 1
        ? formatMsg(locale, 'chat.process.completedStep')
        : formatMsg(locale, 'chat.process.completedSteps', { count: summary.stepCount });

  return (
    <div className="min-w-0 w-full space-y-2.5" data-testid="assistant-timeline">
      <div className="min-w-0" data-testid="turn-process-summary">
        <button
          type="button"
          data-testid="turn-process-toggle"
          onClick={() => setExpanded((v) => !v)}
          className={`group/proc inline-flex max-w-full items-center gap-2 rounded-lg border px-2.5 py-1 text-left text-ui-xs transition-colors ${
            summary.hasError
              ? 'border-destructive/30 bg-destructive-surface/40 text-destructive hover:bg-destructive-surface/70'
              : 'border-transparent bg-surface/60 text-foreground-subtle hover:border-border/80 hover:bg-hover/70 hover:text-foreground'
          }`}
        >
          <ChevronRight
            className={`size-3.5 shrink-0 text-foreground-subtlest transition-transform duration-200 ${
              expanded ? 'rotate-90' : ''
            }`}
          />
          <span className="truncate font-medium">{primaryLabel}</span>
          {summary.editedFiles > 0 && (
            <span className="shrink-0 text-foreground-subtlest">
              ·{' '}
              {summary.editedFiles === 1
                ? formatMsg(locale, 'chat.process.editedFile')
                : formatMsg(locale, 'chat.process.editedFiles', { count: summary.editedFiles })}
            </span>
          )}
          {(summary.additions > 0 || summary.deletions > 0) && (
            <span className="inline-flex shrink-0 items-center gap-1 font-mono text-[11px]">
              {summary.additions > 0 && <span className="text-diff-added-fg">+{summary.additions}</span>}
              {summary.deletions > 0 && <span className="text-diff-removed-fg">-{summary.deletions}</span>}
            </span>
          )}
          {summary.thinkingSec > 0 && summary.toolCount > 0 && (
            <span className="shrink-0 text-foreground-subtlest tabular-nums">· {summary.thinkingSec}s</span>
          )}
          {summary.hasError && (
            <span className="shrink-0 text-destructive">· {formatMsg(locale, 'chat.process.withErrors')}</span>
          )}
        </button>

        {!expanded && summary.hasError && collapsedErrors.length > 0 && (
          <div data-testid="turn-process-inline-errors" className="mt-1 space-y-1 pl-2">
            {collapsedErrors.slice(-1).map((tc) => (
              <ToolSummaryRow key={`err_${tc.id}`} tc={tc} dense />
            ))}
          </div>
        )}

        {expanded && (
          <div
            data-testid="turn-process-expanded"
            className="mt-2 space-y-2 border-l border-border/80 pl-3"
          >
            {renderWebTimelineNodes(processNodes, locale, expandThinking)}
          </div>
        )}
      </div>

      {renderWebTimelineNodes(finalNodes, locale, expandThinking)}
    </div>
  );
}

const PERMISSION_OPTIONS: Array<{
  value: 'interactive' | 'full_access' | 'read_only' | 'plan';
  icon: typeof Hand;
  labelKey: MessageKey;
  descKey: MessageKey;
}> = [
  { value: 'interactive', icon: Hand, labelKey: 'mode.default', descKey: 'mode.default.desc' },
  { value: 'full_access', icon: ShieldCheck, labelKey: 'mode.fullAccess', descKey: 'mode.fullAccess.desc' },
  { value: 'plan', icon: ListTodo, labelKey: 'mode.plan', descKey: 'mode.plan.desc' },
  { value: 'read_only', icon: BookOpen, labelKey: 'mode.readOnly', descKey: 'mode.readOnly.desc' },
];

type PermissionModeValue = (typeof PERMISSION_OPTIONS)[number]['value'];

function permissionOptionForTone(tone: PermissionModeValue) {
  return PERMISSION_OPTIONS.find((o) => o.value === tone) || PERMISSION_OPTIONS[0];
}

function permissionTriggerIcon(tone: PermissionModeValue) {
  return tone === 'full_access' ? ShieldAlert : permissionOptionForTone(tone).icon;
}

function permissionTriggerToneClass(tone: PermissionModeValue): string {
  switch (tone) {
    case 'full_access':
      return 'text-amber-600 dark:text-amber-400';
    case 'plan':
      return 'text-violet-600 dark:text-violet-400';
    case 'read_only':
      return 'text-brand-blue';
    default:
      return 'text-foreground-subtle';
  }
}

function formatContextLabel(n: number): string {
  if (n >= 1_000_000) return `${Number((n / 1_000_000).toFixed(1))}M`;
  if (n >= 1_000) return `${Math.round(n / 1_000)}K`;
  return String(n);
}

function isGlmHighspeedModel(name: string): boolean {
  return /glm/i.test(name) && /highspeed|flashx/i.test(name);
}

// Fixed seeds matching Nex ComposerModelMenu so bubbles flow smoothly without re-randomizing.
const EFFORT_BUBBLES = [
  { top: 4, size: 2, duration: 2.6, delay: -0.4 },
  { top: 14, size: 3, duration: 3.2, delay: -2.1 },
  { top: 8, size: 4, duration: 2.8, delay: -1.1 },
  { top: 18, size: 2, duration: 3.6, delay: -0.8 },
  { top: 3, size: 3, duration: 3.0, delay: -2.5 },
  { top: 12, size: 2, duration: 3.4, delay: -1.7 },
  { top: 6, size: 3, duration: 3.1, delay: -0.9 },
  { top: 17, size: 4, duration: 2.9, delay: -2.3 },
  { top: 10, size: 2, duration: 3.5, delay: -0.2 },
  { top: 2, size: 2, duration: 2.7, delay: -1.8 },
  { top: 15, size: 3, duration: 3.3, delay: -1.2 },
  { top: 7, size: 4, duration: 3.6, delay: -3.1 },
];

const HIGHSPEED_BUBBLES = Array.from({ length: 32 }, (_, index) => ({
  ...EFFORT_BUBBLES[index % EFFORT_BUBBLES.length],
  duration: (8 + (index % 5)) / 10,
  delay: -index * 0.137,
}));

function RollingLabel({ text, className = '' }: { text: string; className?: string }) {
  return (
    <span className={`relative inline-flex h-[1.3em] items-center overflow-hidden ${className}`}>
      <span key={text} className="nex-label-roll block min-w-0 max-w-full truncate leading-[1.25]">
        {text}
      </span>
    </span>
  );
}

const PROMPT_TEMPLATE_KEYS: MessageKey[] = [
  'chat.template.overview',
  'chat.template.review',
  'chat.template.tests',
];

type ComposerMenu = 'plus' | 'model' | 'perm' | 'runner' | null;

interface SlashCmdEntry {
  command: string;
  insertText: string;
  badge: string;
  description: string;
  group: 'builtin' | 'workflow' | 'plugin' | 'skill';
}

interface AutocompleteTrigger {
  kind: 'mention' | 'slash' | 'session';
  query: string;
  replaceStart: number;
  replaceEnd: number;
}

function detectAutocomplete(text: string, cursor: number): AutocompleteTrigger | null {
  const safeCursor = Math.max(0, Math.min(cursor, text.length));
  const before = text.slice(0, safeCursor);

  // Leading `/command` autocomplete (only on the first token)
  const slashMatch = /^\/([^\s]*)$/.exec(before);
  if (slashMatch) {
    return {
      kind: 'slash',
      query: slashMatch[1] || '',
      replaceStart: 0,
      replaceEnd: safeCursor,
    };
  }

  // Inline `@file` mention autocomplete (at start or after whitespace)
  const mentionMatch = /(?:^|\s)@([^\s@]*)$/.exec(before);
  if (mentionMatch) {
    const query = mentionMatch[1] || '';
    const atPos = safeCursor - query.length - 1;
    return {
      kind: 'mention',
      query,
      replaceStart: atPos,
      replaceEnd: safeCursor,
    };
  }

  // Inline `#session` conversation reference autocomplete (Nex `#` parity).
  // Allow `#` at start, after whitespace, or after CJK/punctuation, while avoiding re-triggering inside `\u2060#Title\u2060`.
  const sessionMatch = /(?:^|[\s\u3000-\u303f\uff00-\uffef\u4e00-\u9fff])#([^\s#\u2060]*)$/.exec(before);
  if (sessionMatch) {
    const query = sessionMatch[1] || '';
    const hashPos = safeCursor - query.length - 1;
    return {
      kind: 'session',
      query,
      replaceStart: hashPos,
      replaceEnd: safeCursor,
    };
  }

  return null;
}

interface DataTransferFileRecord {
  file: File | null;
  isDirectoryEntry: boolean;
  entryFullPath: string;
  entryName: string;
}

function safeGetTransferData(dt: DataTransfer | null | undefined, format: string): string {
  if (!dt || typeof dt.getData !== 'function') return '';
  try {
    return dt.getData(format) || '';
  } catch {
    return '';
  }
}

function extractDataTransferFileRecords(dt: DataTransfer | null | undefined): DataTransferFileRecord[] {
  if (!dt) return [];
  const records: DataTransferFileRecord[] = [];
  if (dt.items && dt.items.length > 0) {
    for (let i = 0; i < dt.items.length; i++) {
      const item = dt.items[i];
      if (!item || item.kind !== 'file') continue;
      let entry: { isDirectory?: boolean; fullPath?: string; name?: string } | null = null;
      const getEntry = (item as DataTransferItem & { webkitGetAsEntry?: () => { isDirectory?: boolean; fullPath?: string; name?: string } | null }).webkitGetAsEntry;
      if (typeof getEntry === 'function') {
        try {
          entry = getEntry.call(item);
        } catch {
          entry = null;
        }
      }
      const file = item.getAsFile();
      if (!file && !entry) continue;
      records.push({
        file,
        isDirectoryEntry: Boolean(entry?.isDirectory),
        entryFullPath: entry?.fullPath || '',
        entryName: entry?.name || file?.name || '',
      });
    }
  }
  if (records.length === 0 && dt.files && dt.files.length > 0) {
    for (let i = 0; i < dt.files.length; i++) {
      const file = dt.files[i];
      if (!file) continue;
      records.push({
        file,
        isDirectoryEntry: false,
        entryFullPath: '',
        entryName: file.name || '',
      });
    }
  }
  return records;
}

function readImageFileAsAttachment(file: File): Promise<import('../core/types').ComposerAttachment | null> {
  return new Promise((resolve) => {
    if (!file.type.startsWith('image/') || file.size > 8 * 1024 * 1024) {
      resolve(null);
      return;
    }
    const reader = new FileReader();
    reader.onload = () => {
      const dataUrl = typeof reader.result === 'string' ? reader.result : '';
      const commaIdx = dataUrl.indexOf(',');
      if (commaIdx < 0) {
        resolve(null);
        return;
      }
      resolve({
        id: `img_${crypto.randomUUID().slice(0, 8)}`,
        name: file.name || `image.${file.type.split('/')[1] || 'png'}`,
        mimeType: file.type,
        dataB64: dataUrl.slice(commaIdx + 1),
        previewUrl: dataUrl,
        size: file.size,
      });
    };
    reader.onerror = () => resolve(null);
    reader.readAsDataURL(file);
  });
}

const COMPOSER_HEIGHT_STORAGE_KEY = 'nex.composer.height.v1';
const COMPOSER_MANUAL_MIN_HEIGHT = 64;
const COMPOSER_MANUAL_MAX_HEIGHT = 560;
const COMPOSER_TEXT_METRICS_CLASS =
  'm-0 border-0 p-0 whitespace-pre-wrap break-words font-normal text-ui-base leading-relaxed';

function readPersistedComposerHeight(): number | null {
  try {
    if (typeof window !== 'undefined' && window.localStorage) {
      const raw = Number(window.localStorage.getItem(COMPOSER_HEIGHT_STORAGE_KEY));
      if (Number.isFinite(raw) && raw >= COMPOSER_MANUAL_MIN_HEIGHT && raw <= COMPOSER_MANUAL_MAX_HEIGHT) {
        return Math.round(raw);
      }
    }
  } catch {
    // ignore storage errors
  }
  return null;
}

function persistComposerHeight(height: number | null) {
  try {
    if (typeof window !== 'undefined' && window.localStorage) {
      if (height == null) {
        window.localStorage.removeItem(COMPOSER_HEIGHT_STORAGE_KEY);
      } else {
        window.localStorage.setItem(COMPOSER_HEIGHT_STORAGE_KEY, String(Math.round(height)));
      }
    }
  } catch {
    // ignore storage errors
  }
}

function Composer({
  isDraft,
  locale,
  stream,
  models: nativeModels,
  runners,
  selectedProviderId,
  selectedModelId,
  thinkingEffort,
  permissionMode,
  selectedRunnerId,
  selectedWorkspacePath,
  activeModelLimit,
  activeModelAutoCompactPct,
  activeModelPricing,
  setComposerText,
  setSelectedRunner,
  setSelectedProvider,
  setSelectedModel,
  setThinkingEffort,
  setPermissionMode,
  sendPromptOrSteer,
  abortActiveSession,
  composerText,
}: {
  isDraft: boolean;
  locale: LocaleCode;
  stream: ReturnType<typeof emptyStreamState>;
  models: ReturnType<typeof useNexStore.getState>['models'];
  runners: ReturnType<typeof useNexStore.getState>['runners'];
  selectedProviderId: string;
  selectedModelId: string;
  thinkingEffort: ThinkingEffort;
  permissionMode: 'full_access' | 'interactive' | 'read_only' | 'plan';
  selectedRunnerId: string;
  selectedWorkspacePath: string;
  activeModelLimit: number;
  activeModelAutoCompactPct?: number;
  activeModelPricing?: ReturnType<typeof useNexStore.getState>['models'][number]['pricing'];
  setComposerText: (text: string) => void;
  setSelectedRunner: (id: string, workspacePath?: string) => void;
  setSelectedProvider: (providerId: string) => void;
  setSelectedModel: (providerId: string, modelId: string) => void;
  setThinkingEffort: (effort: ThinkingEffort) => void;
  setPermissionMode: (mode: 'full_access' | 'interactive' | 'read_only' | 'plan') => void;
  sendPromptOrSteer: (overrideText?: string, mode?: 'follow_up' | 'steer') => void;
  abortActiveSession: () => void;
  composerText: string;
}) {
  const [openMenu, setOpenMenu] = useState<ComposerMenu>(null);
  const [providerMenuOpen, setProviderMenuOpen] = useState(false);
  const [providerSubmenuSide, setProviderSubmenuSide] = useState<'side' | 'inline'>('side');
  const [usageMenuOpen, setUsageMenuOpen] = useState(false);
  const [usageSubmenuSide, setUsageSubmenuSide] = useState<'side' | 'inline'>('side');
  const [dirBrowserOpen, setDirBrowserOpen] = useState(false);
  const [projectSearch, setProjectSearch] = useState('');
  const [hoveredStop, setHoveredStop] = useState<string | null>(null);
  const [cursorPos, setCursorPos] = useState<number>(composerText.length);
  const composerTextRef = useRef(composerText);
  composerTextRef.current = composerText;
  const cursorPosRef = useRef(cursorPos);
  cursorPosRef.current = cursorPos;
  const [mentionFiles, setMentionFiles] = useState<string[]>([]);
  const [mentionLoading, setMentionLoading] = useState(false);
  const [acDismissed, setAcDismissed] = useState(false);
  const [activeAcIdx, setActiveAcIdx] = useState(0);
  const acMenuRef = useRef<HTMLDivElement | null>(null);
  const [isDraggingImage, setIsDraggingImage] = useState(false);
  const rootRef = useRef<HTMLDivElement | null>(null);
  const modelPopoverRef = useRef<HTMLDivElement | null>(null);
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const backdropRef = useRef<HTMLDivElement | null>(null);
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const [manualHeight, setManualHeight] = useState<number | null>(() => readPersistedComposerHeight());
  const [expanded, setExpanded] = useState(false);
  const manualHeightRef = useRef(manualHeight);
  manualHeightRef.current = manualHeight;
  const expandedRef = useRef(expanded);
  expandedRef.current = expanded;
  const isDraftRef = useRef(isDraft);
  isDraftRef.current = isDraft;

  const MAX_COMPOSER_HEIGHT = 200;
  const syncBackdropGeometry = useCallback(() => {
    const el = textareaRef.current;
    const bd = backdropRef.current;
    if (!el || !bd) return;
    // Mirror any active vertical scrollbar width (e.g. custom 6px webkit scrollbar) so
    // the highlight backdrop wraps at the exact same column as the transparent textarea.
    const scrollbarWidth = Math.max(0, el.offsetWidth - el.clientWidth);
    bd.style.paddingRight = scrollbarWidth > 0 ? `${scrollbarWidth}px` : '';
    bd.scrollTop = el.scrollTop;
  }, []);

  const syncTextareaHeight = useCallback(() => {
    const el = textareaRef.current;
    if (!el) return;
    if (expandedRef.current) {
      // Expanded mode grows in-flow to roughly half the viewport, like a manual drag.
      const halfScreen = Math.round(window.innerHeight * 0.5);
      const target = Math.min(
        COMPOSER_MANUAL_MAX_HEIGHT,
        Math.max(140, halfScreen - (isDraftRef.current ? 118 : 70)),
      );
      el.style.height = `${target}px`;
      el.style.overflowY = 'auto';
      syncBackdropGeometry();
      return;
    }
    const manual = manualHeightRef.current;
    if (manual != null) {
      el.style.height = `${manual}px`;
      el.style.overflowY = 'auto';
      syncBackdropGeometry();
      return;
    }
    const prevScrollTop = el.scrollTop;
    el.style.height = 'auto';
    const scrollH = el.scrollHeight;
    if (scrollH > 0) {
      const clamped = Math.min(scrollH, MAX_COMPOSER_HEIGHT);
      el.style.height = `${clamped}px`;
    }
    el.style.overflowY = scrollH > MAX_COMPOSER_HEIGHT ? 'auto' : 'hidden';
    if (scrollH > MAX_COMPOSER_HEIGHT && prevScrollTop > 0) {
      el.scrollTop = prevScrollTop;
    }
    syncBackdropGeometry();
  }, [syncBackdropGeometry]);

  useLayoutEffect(() => {
    syncTextareaHeight();
  }, [composerText, isDraft, manualHeight, expanded, syncTextareaHeight]);

  useEffect(() => {
    const el = textareaRef.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(() => {
      syncTextareaHeight();
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, [syncTextareaHeight]);

  useEffect(() => {
    if (!expanded) return;
    const onWindowResize = () => syncTextareaHeight();
    window.addEventListener('resize', onWindowResize);
    return () => window.removeEventListener('resize', onWindowResize);
  }, [expanded, syncTextareaHeight]);

  const startComposerResize = (e: ReactPointerEvent<HTMLDivElement>) => {
    e.preventDefault();
    e.stopPropagation();
    const el = textareaRef.current;
    // Height transitions make dragging lag; disable them until pointer up.
    if (el) el.style.transition = 'none';
    const startHeight = manualHeightRef.current ?? (el ? Math.round(el.getBoundingClientRect().height) : 96);
    const startY = e.clientY;
    const maxHeight = Math.min(
      COMPOSER_MANUAL_MAX_HEIGHT,
      Math.max(COMPOSER_MANUAL_MIN_HEIGHT + 80, Math.round(window.innerHeight * 0.55)),
    );
    let latest = Math.max(COMPOSER_MANUAL_MIN_HEIGHT, Math.min(maxHeight, startHeight));
    const onMove = (ev: PointerEvent) => {
      const delta = startY - ev.clientY;
      latest = Math.max(COMPOSER_MANUAL_MIN_HEIGHT, Math.min(maxHeight, Math.round(startHeight + delta)));
      manualHeightRef.current = latest;
      setManualHeight(latest);
    };
    const onUp = () => {
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', onUp);
      if (el) el.style.transition = '';
      persistComposerHeight(latest);
    };
    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', onUp);
  };

  const toggleExpanded = () => {
    setExpanded(!expandedRef.current);
    window.requestAnimationFrame(() => textareaRef.current?.focus());
  };

  const sendFromComposer = (mode: 'follow_up' | 'steer' = 'follow_up') => {
    sendPromptOrSteer(undefined, mode);
    if (expandedRef.current) setExpanded(false);
  };

  const nativeProviders = useNexStore((s) => s.providers);
  const agents = useNexStore((s) => s.acpAgents);
  const acpUsageLoading = useNexStore((s) => s.acpUsageLoading);
  const acpUsageErrors = useNexStore((s) => s.acpUsageErrors);
  const refreshACPUsage = useNexStore((s) => s.refreshACPUsage);
  const channels = useMemo(() => acpCatalog(agents, selectedRunnerId), [agents, selectedRunnerId]);
  const providers = useMemo(() => [...nativeProviders, ...channels.providers], [nativeProviders, channels]);
  const models = useMemo(() => [...nativeModels, ...channels.models], [nativeModels, channels]);
  const external = isACP(selectedProviderId);
  const sessions = useNexStore((s) => s.sessions);
  const activeSessionId = useNexStore((s) => s.activeSessionId);
  const acpModeDraft = useNexStore((s) => s.acpMode);
  const setAcpMode = useNexStore((s) => s.setAcpMode);
  const activeChannelProvider = external
    ? channels.providers.find((p) => p.id === selectedProviderId)
    : undefined;
  const activeAcpConfig = activeChannelProvider?.config;
  const acpUsageSupported = Boolean(external && activeAcpConfig && acpSupportsUsage(activeAcpConfig));
  const activeAcpUsageKey = activeAcpConfig
    ? acpUsageKey(activeAcpConfig.runner_id, activeAcpConfig.agent_id)
    : '';
  const activeAcpUsageLoading = activeAcpUsageKey ? Boolean(acpUsageLoading[activeAcpUsageKey]) : false;
  const activeAcpUsageError = activeAcpUsageKey ? acpUsageErrors[activeAcpUsageKey] || '' : '';
  const acpModes = useMemo(
    () => sortACPModeOptions(activeChannelProvider?.probe?.modes),
    [activeChannelProvider?.probe?.modes],
  );
  const activeSessionRec = activeSessionId
    ? sessions.find((sess) => sess.id === activeSessionId)
    : undefined;
  const currentAcpModeId = external
    ? resolveACPMode(
        acpModes,
        activeChannelProvider?.probe?.current_mode,
        activeSessionRec ? activeSessionRec.acp_mode || '' : acpModeDraft,
      )
    : '';
  const currentAcpModeMeta = acpModes.find((m) => m.id === currentAcpModeId);
  const currentAcpModeDisplay = localizeACPMode(
    locale,
    currentAcpModeMeta || (currentAcpModeId ? { id: currentAcpModeId, name: currentAcpModeId } : null),
  );
  const currentAcpModeLabel = currentAcpModeDisplay.label || formatMsg(locale, 'composer.acp.cli');
  const currentAcpModeTone = acpModeTone(currentAcpModeMeta || { id: currentAcpModeId, name: '' });
  const AcpModeIcon = permissionTriggerIcon(currentAcpModeTone);
  const composerSessionRefs = useNexStore((s) => s.composerSessionRefs);
  const registerComposerSessionRef = useNexStore((s) => s.registerComposerSessionRef);
  const runnerBadgeStyle = useNexStore((s) => s.preferences.runner_badge_style);
  const skills = useNexStore((s) => s.skills);
  const plugins = useNexStore((s) => s.plugins);
  const appPlugins = useNexStore((s) => s.appPlugins);
  const workflows = useNexStore((s) => s.workflows);
  const recentWorkspaces = useNexStore((s) => s.recentWorkspaces);
  const hiddenModelKeys = useNexStore((s) => s.hiddenModelKeys);
  const providerOrder = useNexStore((s) => s.providerOrder);
  const modelOrder = useNexStore((s) => s.modelOrder);
  const recentModels = useNexStore((s) => s.recentModels);
  const togglePinRecentModel = useNexStore((s) => s.togglePinRecentModel);
  const startNewSessionWithModel = useNexStore((s) => s.startNewSessionWithModel);
  const composerAttachments = useNexStore((s) => s.composerAttachments);
  const addComposerAttachment = useNexStore((s) => s.addComposerAttachment);
  const composerFileAttachments = useNexStore((s) => s.composerFileAttachments);
  const addComposerFileAttachment = useNexStore((s) => s.addComposerFileAttachment);
  const updateComposerFileAttachment = useNexStore((s) => s.updateComposerFileAttachment);
  const removeComposerFileAttachment = useNexStore((s) => s.removeComposerFileAttachment);
  const uploadWorkspaceFile = useNexStore((s) => s.uploadWorkspaceFile);
  const editingMessage = useNexStore((s) => s.editingMessage);
  const cancelEditingMessage = useNexStore((s) => s.cancelEditingMessage);
  const removeComposerAttachment = useNexStore((s) => s.removeComposerAttachment);
  const openImagePreview = useNexStore((s) => s.openImagePreview);
  const searchWorkspaceFiles = useNexStore((s) => s.searchWorkspaceFiles);
  const listWorkspaceWorkflows = useNexStore((s) => s.listWorkspaceWorkflows);
  const [workspaceWorkflows, setWorkspaceWorkflows] = useState<WorkflowRecord[]>([]);
  const followUpQueues = useNexStore((s) => s.followUpQueues);
  const removeFollowUp = useNexStore((s) => s.removeFollowUp);
  const promoteFollowUpToSteer = useNexStore((s) => s.promoteFollowUpToSteer);
  const triggerRunnerUpdate = useNexStore((s) => s.triggerRunnerUpdate);
  const [upgradingRunner, setUpgradingRunner] = useState(false);
  const imeComposingRef = useRef(false);
  const imeCompositionEndAtRef = useRef(0);
  const activeFollowUps = activeSessionId ? followUpQueues[activeSessionId] || [] : [];

  useEffect(() => {
    if (!openMenu) {
      setProviderMenuOpen(false);
      setUsageMenuOpen(false);
      return;
    }
    const onDown = (event: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(event.target as Node)) {
        setOpenMenu(null);
        setProviderMenuOpen(false);
        setUsageMenuOpen(false);
      }
    };
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        if (providerMenuOpen) {
          setProviderMenuOpen(false);
        } else if (usageMenuOpen) {
          setUsageMenuOpen(false);
        } else {
          setOpenMenu(null);
        }
      }
    };
    document.addEventListener('mousedown', onDown);
    document.addEventListener('keydown', onKey);
    return () => {
      document.removeEventListener('mousedown', onDown);
      document.removeEventListener('keydown', onKey);
    };
  }, [openMenu, providerMenuOpen, usageMenuOpen]);

  useEffect(() => {
    setUsageMenuOpen(false);
  }, [selectedProviderId, selectedRunnerId]);

  const permissionMeta = PERMISSION_OPTIONS.find((o) => o.value === permissionMode) || PERMISSION_OPTIONS[0];
  const PermissionIcon = permissionTriggerIcon(permissionMode);

  const orderedProviders = useMemo(() => {
    if (!providerOrder || providerOrder.length === 0) return providers;
    const rank = new Map(providerOrder.map((id, idx) => [id, idx]));
    return [...providers].sort((a, b) => {
      const ra = rank.has(a.id) ? rank.get(a.id)! : Number.MAX_SAFE_INTEGER;
      const rb = rank.has(b.id) ? rank.get(b.id)! : Number.MAX_SAFE_INTEGER;
      return ra - rb;
    });
  }, [providers, providerOrder]);

  const activeProvider =
    (selectedProviderId ? orderedProviders.find((p) => p.id === selectedProviderId) : undefined) || (external ? undefined : orderedProviders[0]);
  const effectiveProviderId = selectedProviderId || activeProvider?.id || '';
  const activeProviderName = activeProvider?.name || effectiveProviderId || formatMsg(locale, 'chat.model.providers');

  const activeModel =
    selectedProviderId && selectedModelId
      ? models.find((m) => m.provider_id === selectedProviderId && m.id === selectedModelId)
      : undefined;
  const hasValidModel = Boolean(activeModel);
  const effortLevels = useMemo(() => resolveEffortLevels(activeModel), [activeModel]);
  const effortSupported = effortLevels.length >= 2;
  const currentEffortIdx = useMemo(
    () => clampEffortIndex(effortLevels, thinkingEffort),
    [effortLevels, thinkingEffort],
  );

  const effortMeta = effortLevels[currentEffortIdx] || effortLevels[0];
  const effortDisplayLabel = formatEffortLabel(effortMeta, locale);
  const sliderProgress =
    effortLevels.length > 1 ? (currentEffortIdx / (effortLevels.length - 1)) * 100 : 0;
  const sliderFilled = effortSupported && Boolean(effortMeta && effortMeta.value !== '');
  const isMaxEffort = sliderFilled && currentEffortIdx === effortLevels.length - 1;
  const isHighspeed = isGlmHighspeedModel(activeModel?.display_name || activeModel?.id || '');

  // Bind Ctrl+T (^T) globally to cycle thinking effort level smoothly (Nex parity)
  useEffect(() => {
    if (!effortSupported) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.ctrlKey && !e.metaKey && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 't') {
        e.preventDefault();
        const nextIdx = (currentEffortIdx + 1) % effortLevels.length;
        const nextOpt = effortLevels[nextIdx];
        if (nextOpt) setThinkingEffort(nextOpt.value);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [effortSupported, currentEffortIdx, effortLevels, setThinkingEffort]);

  const allVisibleModels = useMemo(() => {
    const providerMap = new Map(providers.map((p) => [p.id, p]));
    return models.filter((m) => {
      if (hiddenModelKeys[`${m.provider_id}::${m.id}`]) return false;
      if (selectedRunnerId) {
        const prov = providerMap.get(m.provider_id);
        if (prov && prov.allowed_runner_ids && prov.allowed_runner_ids.length > 0) {
          if (!prov.allowed_runner_ids.includes(selectedRunnerId)) return false;
        }
      }
      return true;
    });
  }, [models, hiddenModelKeys, providers, selectedRunnerId]);
  const pinnedModelKeys = useMemo(() => {
    const set = new Set<string>();
    for (const entry of recentModels) {
      if (entry.pinned) set.add(`${entry.provider_id}::${entry.model_id}`);
    }
    return set;
  }, [recentModels]);

  const recentModelItems = useMemo(() => {
    if (!recentModels || recentModels.length === 0) return [];
    const providerById = new Map(providers.map((p) => [p.id, p]));
    const modelByKey = new Map(allVisibleModels.map((m) => [`${m.provider_id}::${m.id}`, m]));
    const resolved: Array<{
      providerId: string;
      modelId: string;
      providerName: string;
      isAcp: boolean;
      model: ModelMeta;
      pinned: boolean;
      isCurrent: boolean;
      needsNewChat: boolean;
    }> = [];
    for (const entry of recentModels) {
      const m = modelByKey.get(`${entry.provider_id}::${entry.model_id}`);
      if (!m) continue;
      const prov = providerById.get(entry.provider_id);
      resolved.push({
        providerId: entry.provider_id,
        modelId: entry.model_id,
        providerName: prov?.name || entry.provider_id,
        isAcp: isACP(entry.provider_id),
        model: m,
        pinned: Boolean(entry.pinned),
        isCurrent: entry.provider_id === selectedProviderId && entry.model_id === selectedModelId,
        needsNewChat: !isDraft && changesRuntime(selectedProviderId, entry.provider_id),
      });
    }
    const pinnedCount = resolved.filter((r) => r.pinned).length;
    const maxItems = Math.max(4, Math.min(5, pinnedCount + 1));
    const trimmed = resolved.slice(0, maxItems);
    if (!trimmed.some((r) => !r.isCurrent) && !trimmed.some((r) => r.pinned)) return [];
    return trimmed;
  }, [recentModels, providers, allVisibleModels, selectedProviderId, selectedModelId, isDraft]);

  // Alt+M (Option+M on macOS) quick-switches to the most recent other compatible model.
  useEffect(() => {
    if (recentModelItems.length === 0) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.isComposing || e.repeat) return;
      if (!e.altKey || e.metaKey || e.ctrlKey || e.shiftKey) return;
      if (e.code !== 'KeyM') return;
      if (e.target instanceof Element && e.target.closest('[role="dialog"], .xterm')) return;
      const candidate = recentModelItems.find((r) => !r.isCurrent && !r.needsNewChat);
      if (!candidate) return;
      e.preventDefault();
      setSelectedModel(candidate.providerId, candidate.modelId);
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [recentModelItems, setSelectedModel]);

  const providerModels = useMemo(() => {
    const base = !effectiveProviderId
      ? allVisibleModels
      : allVisibleModels.filter((m) => m.provider_id === effectiveProviderId);
    const customOrder = effectiveProviderId ? modelOrder[effectiveProviderId] : undefined;
    if (!customOrder || customOrder.length === 0) return base;
    const rank = new Map(customOrder.map((id, i) => [id, i]));
    return [...base].sort((a, b) => {
      const ra = rank.has(a.id) ? rank.get(a.id)! : Number.MAX_SAFE_INTEGER;
      const rb = rank.has(b.id) ? rank.get(b.id)! : Number.MAX_SAFE_INTEGER;
      return ra - rb;
    });
  }, [allVisibleModels, effectiveProviderId, modelOrder]);

  const modelLabel = activeModel
    ? activeModel.display_name || activeModel.id
    : formatMsg(locale, external ? 'composer.acp.unavailable' : 'chat.model.selectModel');

  const worktrees = useNexStore((s) => s.worktrees);

  // Deduplicated known project workspaces (runner defaults + recent chosen folders + session projects; worktree checkouts excluded)
  const knownProjects = useMemo(() => {
    const items: Array<{ key: string; runnerId: string; runnerName: string; path: string; folderName: string; isDefault?: boolean }> = [];
    const seen = new Set<string>();
    const runnerMap = new Map(runners.map((r) => [r.id, r]));
    const lookupOpts = { worktrees, sessions };

    const add = (runnerId: string, path: string, isDefault = false) => {
      const cleanPath = resolveCanonicalProjectPath(path, runnerId, lookupOpts);
      if (!runnerId || !cleanPath) return;
      const key = `${runnerId}::${cleanPath}`;
      if (seen.has(key)) return;
      seen.add(key);
      const r = runnerMap.get(runnerId);
      items.push({
        key,
        runnerId,
        runnerName: r?.name || runnerId,
        path: cleanPath,
        folderName: cleanPath.split(/[\\/]/).filter(Boolean).pop() || cleanPath,
        isDefault,
      });
    };

    for (const rw of recentWorkspaces) {
      add(rw.runnerId, rw.path);
    }
    for (const r of runners) {
      if (r.workspace_default) add(r.id, r.workspace_default, true);
    }
    for (const sess of sessions) {
      const projPath = sess.project_path || sess.workspace_path;
      if (sess.runner_id && projPath) add(sess.runner_id, projPath);
    }
    return items;
  }, [runners, recentWorkspaces, sessions, worktrees]);

  const filteredProjects = useMemo(() => {
    const q = projectSearch.trim().toLowerCase();
    if (!q) return knownProjects;
    return knownProjects.filter(
      (p) =>
        p.folderName.toLowerCase().includes(q) ||
        p.path.toLowerCase().includes(q) ||
        p.runnerName.toLowerCase().includes(q),
    );
  }, [knownProjects, projectSearch]);

  const activeRunner = runners.find((r) => r.id === selectedRunnerId);
  const isRunnerOffline = activeRunner?.status === 'offline';
  const activeAcpRunnerId = activeAcpConfig?.runner_id || '';
  const activeAcpAgentId = activeAcpConfig?.agent_id || '';
  const canQueryAcpUsage = Boolean(
    acpUsageSupported &&
      activeAcpRunnerId &&
      activeAcpAgentId &&
      !isRunnerOffline &&
      (!activeRunner || runnerSupportsACP(activeRunner)),
  );
  const triggerActiveAcpUsageRefresh = useCallback(() => {
    if (!canQueryAcpUsage) return;
    void refreshACPUsage(activeAcpRunnerId, activeAcpAgentId);
  }, [canQueryAcpUsage, refreshACPUsage, activeAcpRunnerId, activeAcpAgentId]);

  useEffect(() => {
    if (openMenu !== 'model' || !usageMenuOpen) return;
    triggerActiveAcpUsageRefresh();
  }, [openMenu, usageMenuOpen, triggerActiveAcpUsageRefresh]);
  const isRunnerIncompatible = Boolean(
    activeRunner &&
      activeRunner.status === 'online' &&
      (activeRunner.incompatible || activeRunner.update_status === 'update_required'),
  );
  const displayWorkspacePath =
    resolveCanonicalProjectPath(selectedWorkspacePath, selectedRunnerId, { worktrees, sessions }) ||
    activeRunner?.workspace_default ||
    '';
  const projectFolderLabel =
    (displayWorkspacePath.split(/[\\/]/).filter(Boolean).pop() || '') ||
    activeRunner?.name ||
    (formatMsg(locale, 'chat.selectProject'));
  const showRunnerPrefixInProject =
    !hideLocalRunnerLabel(runners, activeRunner?.id) &&
    Boolean(activeRunner?.name) &&
    projectFolderLabel !== activeRunner?.name;
  const projectLabel = showRunnerPrefixInProject
    ? `${activeRunner!.name} · ${projectFolderLabel}`
    : projectFolderLabel;

  const templates = useMemo(() => PROMPT_TEMPLATE_KEYS.map((k) => formatMsg(locale, k)), [locale]);
  const isRunning = stream.running;
  const hasUploadingFiles = composerFileAttachments.some((f) => f.status === 'uploading');
  const hasReadyFiles = composerFileAttachments.some((f) => f.status === 'done');
  const canSend =
    (Boolean(composerText.trim()) || composerAttachments.length > 0 || hasReadyFiles) &&
    !hasUploadingFiles &&
    Boolean(selectedRunnerId) &&
    hasValidModel &&
    !isRunnerIncompatible &&
    !isRunnerOffline;

  const offlineRunnerBanner =
    isRunnerOffline && activeRunner ? (
      <div
        data-testid="runner-offline-banner"
        className="mb-2 flex items-start gap-2 rounded-xl border border-warning/40 bg-warning-surface px-3.5 py-2.5 text-ui-sm text-warning-surface-fg"
      >
        <CloudOff className="mt-0.5 size-4 shrink-0" />
        <div className="min-w-0">
          <div className="font-medium">
            {formatMsg(locale, 'chat.runnerOfflineTitle', { name: activeRunner.name || activeRunner.id })}
          </div>
          <div className="text-ui-xs opacity-90">{formatMsg(locale, 'chat.runnerOfflineDesc')}</div>
        </div>
      </div>
    ) : null;

  const incompatibleRunnerBanner =
    isRunnerIncompatible && activeRunner ? (
      <div
        data-testid="runner-incompatible-banner"
        className="mb-2 flex flex-wrap items-center justify-between gap-2 rounded-xl border border-destructive/40 bg-destructive-surface px-3.5 py-2.5 text-ui-sm text-destructive-surface-fg"
      >
        <div className="flex min-w-0 items-start gap-2">
          <ShieldAlert className="mt-0.5 size-4 shrink-0" />
          <div className="min-w-0">
            <div className="font-medium">
              {formatMsg(locale, 'chat.runnerIncompatibleTitle', { name: activeRunner.name || activeRunner.id })}
            </div>
            {activeRunner.update_reason && (
              <div className="text-ui-xs opacity-90">
                {formatMsg(locale, 'chat.runnerIncompatibleDesc', { reason: activeRunner.update_reason })}
              </div>
            )}
          </div>
        </div>
        <button
          type="button"
          data-testid="banner-upgrade-runner-btn"
          disabled={upgradingRunner}
          onClick={async () => {
            setUpgradingRunner(true);
            try {
              await triggerRunnerUpdate(activeRunner.id, { mode: 'immediate', force: true });
            } finally {
              setUpgradingRunner(false);
            }
          }}
          className="inline-flex h-7 shrink-0 items-center gap-1.5 rounded-lg bg-destructive px-3 text-ui-xs font-medium text-white transition-opacity hover:opacity-90 disabled:opacity-50"
        >
          {upgradingRunner ? <LoaderCircle className="size-3.5 animate-spin" /> : <ArrowUpCircle className="size-3.5" />}
          <span>
            {upgradingRunner
              ? formatMsg(locale, 'chat.upgradingRunner')
              : formatMsg(locale, 'chat.upgradeRunnerNow')}
          </span>
        </button>
      </div>
    ) : null;

  // Detect active `@` file mention or `/` slash command autocomplete trigger
  const acTrigger = useMemo(() => {
    if (acDismissed) return null;
    return detectAutocomplete(composerText, cursorPos);
  }, [composerText, cursorPos, acDismissed]);

  // Build available `/` slash commands (built-ins + enabled plugins + enabled skills)
  const slashCommands = useMemo<SlashCmdEntry[]>(() => {
    const list: SlashCmdEntry[] = [
      {
        command: '/goal',
        insertText: '/goal ',
        badge: formatMsg(locale, 'chat.builtIn'),
        group: 'builtin',
        description:
          formatMsg(locale, 'chat.goalDrivenThoroughExecutionLoop'),
      },
      {
        command: '/plan',
        insertText: '/plan ',
        badge: formatMsg(locale, 'chat.builtIn'),
        group: 'builtin',
        description:
          formatMsg(locale, 'chat.switchToPlanModeExplore'),
      },
      {
        command: '/schedule',
        insertText: '/schedule ',
        badge: formatMsg(locale, 'chat.builtIn'),
        group: 'builtin',
        description: formatMsg(locale, 'chat.scheduleAutomationDesc'),
      },
      {
        command: '/compact',
        insertText: '/compact ',
        badge: formatMsg(locale, 'chat.builtIn'),
        group: 'builtin',
        description:
          formatMsg(locale, 'chat.compactConversationContextOptionalFocus'),
      },
      {
        command: '/grill-me',
        insertText: '/grill-me ',
        badge: formatMsg(locale, 'chat.workflowBadge'),
        group: 'workflow',
        description: formatMsg(locale, 'chat.workflowGrillMeDesc'),
      },
      {
        command: '/boost',
        insertText: '/boost ',
        badge: formatMsg(locale, 'chat.workflowBadge'),
        group: 'workflow',
        description: formatMsg(locale, 'chat.workflowBoostDesc'),
      },
      {
        command: '/swarm',
        insertText: '/swarm ',
        badge: formatMsg(locale, 'chat.workflowBadge'),
        group: 'workflow',
        description: formatMsg(locale, 'chat.workflowSwarmDesc'),
      },
      {
        command: '/workflow',
        insertText: '/workflow ',
        badge: formatMsg(locale, 'chat.workflowBadge'),
        group: 'workflow',
        description: formatMsg(locale, 'chat.workflowRunDesc'),
      },
    ];

    const seen = new Set(list.map((c) => c.command));
    for (const pl of plugins) {
      if (!pl.enabled || !pl.source_ts) continue;
      const re = /registerCommand\(\s*["']([^"']+)["'](?:\s*,\s*\{[\s\S]*?description\s*:\s*["']([^"']*)["'])?/g;
      let m: RegExpExecArray | null;
      while ((m = re.exec(pl.source_ts)) !== null) {
        const name = '/' + m[1].replace(/^\/+/, '');
        if (seen.has(name)) continue;
        seen.add(name);
        list.push({
          command: name,
          insertText: `${name} `,
          badge: pl.name || 'Plugin',
          group: 'plugin',
          description: m[2] || (formatMsg(locale, 'chat.pluginCommandFrom', { name: pl.name })),
        });
      }
    }

    // Workspace/global .nex/workflows/* take precedence over server-managed ones (mirrors Runner resolution).
    for (const wf of [...workspaceWorkflows, ...workflows]) {
      if (!wf.enabled || !wf.name) continue;
      const cmd = `/${wf.name}`;
      if (seen.has(cmd)) continue;
      seen.add(cmd);
      list.push({
        command: cmd,
        insertText: `${cmd} `,
        badge: formatMsg(locale, 'chat.workflowBadge'),
        group: 'workflow',
        description: wf.description || wf.title || wf.name,
      });
    }

    for (const p of appPlugins) {
      if (!p.enabled) continue;
      for (const wf of p.manifest?.workflows || []) {
        if (!wf.name) continue;
        const baseCmd = `/${wf.name}`;
        const cmd = seen.has(baseCmd) ? `/${p.id}:${wf.name}` : baseCmd;
        if (seen.has(cmd)) continue;
        seen.add(cmd);
        list.push({
          command: cmd,
          insertText: `${cmd} `,
          badge: p.name || p.id,
          group: 'workflow',
          description: wf.description || wf.title || wf.name,
        });
      }
    }

    for (const sk of skills) {
      if (!sk.enabled || !sk.name) continue;
      const cmd = `/${sk.name}`;
      if (seen.has(cmd)) continue;
      seen.add(cmd);
      list.push({
        command: cmd,
        insertText: formatMsg(locale, 'chat.useSkill', { name: sk.name }),
        badge: 'Skill',
        group: 'skill',
        description: sk.description || sk.name,
      });
    }
    return list;
  }, [plugins, appPlugins, workflows, workspaceWorkflows, skills, locale]);

  // Discover workspace-local .nex/workflows/* from the Runner whenever the `/` menu opens.
  const slashMenuOpen = acTrigger?.kind === 'slash';
  useEffect(() => {
    if (!slashMenuOpen || !selectedRunnerId || !listWorkspaceWorkflows) return;
    let cancelled = false;
    void listWorkspaceWorkflows()
      .then((defs) => {
        if (!cancelled) setWorkspaceWorkflows(defs || []);
      })
      .catch(() => {
        if (!cancelled) setWorkspaceWorkflows([]);
      });
    return () => {
      cancelled = true;
    };
  }, [slashMenuOpen, selectedRunnerId, selectedWorkspacePath, listWorkspaceWorkflows]);

  const filteredSlashCommands = useMemo(() => {
    if (acTrigger?.kind !== 'slash') return [];
    const q = acTrigger.query.toLowerCase();
    return slashCommands
      .filter((c) => !q || c.command.toLowerCase().includes(q) || c.description.toLowerCase().includes(q))
      .slice(0, 12);
  }, [acTrigger, slashCommands]);

  const runnerById = useMemo(() => new Map(runners.map((r) => [r.id, r])), [runners]);

  const filteredSessions = useMemo(() => {
    if (acTrigger?.kind !== 'session') return [];
    const tokens = acTrigger.query.trim().toLowerCase().split(/\s+/).filter(Boolean);
    return sessions
      .filter((s) => {
        if (s.id === activeSessionId || (s.depth ?? 0) !== 0) return false;
        if (s.id.startsWith('sess_cron_') && s.status !== 'running') return false;
        return true;
      })
      .filter((s) => {
        if (tokens.length === 0) return true;
        const rName = runnerById.get(s.runner_id)?.name || '';
        const haystack = `${s.title || ''} ${s.id} ${s.workspace_path || ''} ${rName} ${s.runner_id || ''}`.toLowerCase();
        return tokens.every((tok) => haystack.includes(tok));
      })
      .sort((a, b) => (b.last_active_at || b.updated_at || b.created_at || 0) - (a.last_active_at || a.updated_at || a.created_at || 0));
  }, [acTrigger, sessions, activeSessionId, runnerById]);

  const activeSessionTitle = useMemo(
    () => sessions.find((s) => s.id === activeSessionId)?.title,
    [sessions, activeSessionId],
  );

  // Debounced workspace file search when `@` trigger is active
  useEffect(() => {
    if (acTrigger?.kind !== 'mention') {
      setMentionFiles([]);
      setMentionLoading(false);
      return;
    }
    let cancelled = false;
    setMentionLoading(true);
    const timer = window.setTimeout(() => {
      void searchWorkspaceFiles(acTrigger.query)
        .then((files) => {
          if (!cancelled) {
            setMentionFiles((files || []).slice(0, 12));
            setMentionLoading(false);
          }
        })
        .catch(() => {
          if (!cancelled) {
            setMentionFiles([]);
            setMentionLoading(false);
          }
        });
    }, 100);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [acTrigger?.kind, acTrigger?.query, searchWorkspaceFiles]);

  useEffect(() => {
    setActiveAcIdx(0);
  }, [acTrigger?.kind, acTrigger?.query, mentionFiles.length, filteredSlashCommands.length, filteredSessions.length]);

  const applyAutocompleteChoice = (insertValue: string) => {
    if (!acTrigger) return;
    const nextText =
      composerText.slice(0, acTrigger.replaceStart) + insertValue + composerText.slice(acTrigger.replaceEnd);
    const nextCursor = acTrigger.replaceStart + insertValue.length;
    setComposerText(nextText);
    setCursorPos(nextCursor);
    setAcDismissed(false);
    window.requestAnimationFrame(() => {
      const el = textareaRef.current;
      if (el) {
        el.focus();
        el.setSelectionRange(nextCursor, nextCursor);
      }
    });
  };

  const applySessionRefChoice = (sess: { id: string; title?: string }) => {
    const label = formatSessionRefLabel(sess);
    registerComposerSessionRef(label, sess.id);
    applyAutocompleteChoice(`${buildSessionDisplayToken(label)} `);
  };

  useEffect(() => {
    const container = acMenuRef.current;
    if (!container) return;
    const activeEl = container.querySelector(`[data-ac-idx="${activeAcIdx}"]`) as HTMLElement | null;
    if (!activeEl) return;
    if (typeof activeEl.scrollIntoView === 'function') {
      activeEl.scrollIntoView({ block: 'nearest' });
    }
    // Also ensure scroll container adjusts even when scrollIntoView is a no-op or in sticky headers
    if (container.scrollHeight > container.clientHeight && activeEl.offsetHeight > 0) {
      const itemTop = activeEl.offsetTop;
      const itemBottom = itemTop + activeEl.offsetHeight;
      const headerPad = 28;
      if (itemTop < container.scrollTop + headerPad) {
        container.scrollTop = Math.max(0, itemTop - headerPad);
      } else if (itemBottom > container.scrollTop + container.clientHeight) {
        container.scrollTop = itemBottom - container.clientHeight;
      }
    }
  }, [activeAcIdx, acTrigger?.kind, acTrigger?.query]);

  // Insert a snippet (e.g. a pasted directory path) at the current caret position.
  const insertComposerSnippet = (snippet: string) => {
    const prev = composerTextRef.current;
    const start = Math.min(Math.max(cursorPosRef.current, 0), prev.length);
    const next = prev.slice(0, start) + snippet + prev.slice(start);
    const nextCursor = start + snippet.length;
    composerTextRef.current = next;
    cursorPosRef.current = nextCursor;
    setComposerText(next);
    setCursorPos(nextCursor);
    window.requestAnimationFrame(() => {
      const el = textareaRef.current;
      if (el) {
        el.focus();
        el.setSelectionRange(nextCursor, nextCursor);
      }
    });
  };

  // Non-image files are chunk-uploaded into the runner workspace and pinned above the composer
  // (just like image attachments) until the message is sent or the user removes them.
  const uploadFilesToWorkspace = async (files: File[]) => {
    const targetSessionId = activeSessionId;
    for (const file of files) {
      const uploadId = `upl_${crypto.randomUUID().slice(0, 8)}`;
      const name = file.name || 'upload.bin';
      addComposerFileAttachment(
        { id: uploadId, name, size: file.size, status: 'uploading' },
        targetSessionId,
      );
      try {
        const res = await uploadWorkspaceFile(file);
        updateComposerFileAttachment(uploadId, {
          status: 'done',
          relPath: res.relPath,
          absPath: res.absPath,
          name: res.name,
          size: res.size,
        });
      } catch (err) {
        // Runners older than the fs_upload action answer with `unknown workspace action "fs_upload"`.
        const raw = err instanceof Error ? err.message : String(err || 'Upload failed');
        const message =
          /unknown workspace action/i.test(raw) && raw.includes('fs_upload')
            ? formatMsg(locale, 'chat.fileUploadRunnerUnsupported')
            : raw;
        updateComposerFileAttachment(uploadId, { status: 'error', error: message });
      }
    }
  };

  const handleAttachFiles = async (fileList: FileList | File[]) => {
    const arr = Array.from(fileList);
    const otherFiles: File[] = [];
    for (const file of arr) {
      if (file.type.startsWith('image/')) {
        const att = await readImageFileAsAttachment(file);
        if (att) addComposerAttachment(att);
        continue;
      }
      otherFiles.push(file);
    }
    if (otherFiles.length > 0) {
      void uploadFilesToWorkspace(otherFiles);
    }
  };

  const processDataTransferFiles = async (opts: {
    fileRecords: DataTransferFileRecord[];
    uriList: string;
    plainText: string;
    source: 'paste' | 'drop';
  }) => {
    const { fileRecords, uriList, plainText, source } = opts;
    if (fileRecords.length === 0) return;

    const nativeEntries =
      source === 'paste'
        ? await hostBridge.getClipboardFilePaths().catch(() => [])
        : [];
    const uriPaths = extractPathsFromUriList(uriList);
    const dirPaths: string[] = [];
    const regularFiles: File[] = [];

    for (let i = 0; i < fileRecords.length; i++) {
      const rec = fileRecords[i];
      const baseName = rec.file?.name || rec.entryName;

      // Match native OS clipboard entry by position (when counts match) or by basename.
      const nativeMatch =
        nativeEntries.length === fileRecords.length
          ? nativeEntries[i]
          : nativeEntries.find((entry) => {
              const seg = entry.path.split(/[\\/]/).filter(Boolean).pop() || '';
              return Boolean(baseName) && seg === baseName;
            });

      const isDir =
        rec.isDirectoryEntry ||
        Boolean(nativeMatch?.is_dir) ||
        (rec.file ? await isUnreadableDirectoryFile(rec.file) : false);

      if (isDir) {
        const uriMatch =
          uriPaths.length === fileRecords.length
            ? uriPaths[i]
            : uriPaths.find((p) => {
                const seg = p.split(/[\\/]/).filter(Boolean).pop() || '';
                return Boolean(baseName) && seg === baseName;
              });
        const fileWithPath = rec.file as (File & { path?: string }) | null;
        const plainTrimmed = plainText.trim().replace(/^["']|["']$/g, '');
        const resolvedPath =
          nativeMatch?.path ||
          uriMatch ||
          (typeof fileWithPath?.path === 'string' && fileWithPath.path.trim() ? fileWithPath.path.trim() : '') ||
          (isLikelyLocalPath(plainTrimmed) ? plainTrimmed : '') ||
          rec.entryFullPath.replace(/^\/+/, '') ||
          baseName;
        if (resolvedPath) {
          dirPaths.push(resolvedPath);
        }
        continue;
      }

      if (rec.file) {
        regularFiles.push(rec.file);
      }
    }

    if (dirPaths.length > 0) {
      const snippet = dirPaths.length === 1 ? `${dirPaths[0]} ` : `${dirPaths.join('\n')}\n`;
      insertComposerSnippet(snippet);
    }
    if (regularFiles.length > 0) {
      await handleAttachFiles(regularFiles);
    }
  };

  const acItemCount =
    acTrigger?.kind === 'slash'
      ? filteredSlashCommands.length
      : acTrigger?.kind === 'mention'
        ? mentionFiles.length
        : acTrigger?.kind === 'session'
          ? filteredSessions.length
          : 0;
  const showAcPopover =
    Boolean(acTrigger) &&
    (acItemCount > 0 ||
      (acTrigger?.kind === 'mention' && mentionLoading) ||
      acTrigger?.kind === 'session');
  const acPopoverOpenRef = useRef(false);
  acPopoverOpenRef.current = showAcPopover && Boolean(acTrigger);

  useEffect(() => {
    if (!expanded) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return;
      if (acPopoverOpenRef.current) return;
      if (openMenu || providerMenuOpen || usageMenuOpen || dirBrowserOpen) return;
      setExpanded(false);
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [expanded, openMenu, providerMenuOpen, usageMenuOpen, dirBrowserOpen]);

  const selectEffortByIndex = (idx: number) => {
    const opt = effortLevels[idx];
    if (opt && opt.value !== thinkingEffort) {
      setThinkingEffort(opt.value);
    }
  };

  const providerListContent = (
    <>
      <div className="max-h-64 overflow-y-auto p-1">
        {orderedProviders.length === 0 ? (
          <div className="px-2.5 py-3 text-ui-sm text-foreground-subtlest">
            {formatMsg(locale, 'chat.noProvidersConfigured')}
          </div>
        ) : (
          orderedProviders.map((p) => {
            const isSelected = p.id === effectiveProviderId;
            const locked = !isDraft && changesRuntime(selectedProviderId, p.id);
            const count = allVisibleModels.filter((m) => m.provider_id === p.id).length;
            return (
              <button
                key={p.id}
                type="button"
                data-testid={`provider-option-${p.id}`}
                disabled={locked}
                title={locked ? formatMsg(locale, 'composer.acp.change') : undefined}
                onClick={() => {
                  setSelectedProvider(p.id);
                  setProviderMenuOpen(false);
                  setUsageMenuOpen(false);
                }}
                className={`flex min-h-8 w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left transition-colors hover:bg-menu-hover ${
                  isSelected ? 'bg-selected' : ''
                }`}
              >
                <span className="flex min-w-0 items-center gap-2">
                  <Cpu className="size-3.5 shrink-0 text-foreground-subtle" />
                  <span className="truncate text-ui-base text-foreground">{p.name || p.id}</span>
                  <span className="shrink-0 rounded-full bg-surface px-1.5 py-px text-[10px] font-medium uppercase tracking-wide text-foreground-subtle">
                    {isACP(p.id) ? formatMsg(locale, 'composer.acp.badge') : 'API'}
                  </span>
                </span>
                <span className="flex shrink-0 items-center gap-1.5">
                  <span className="font-mono text-ui-xs tabular-nums text-nex-helper">{count}</span>
                  {isSelected && <Check className="size-3.5 text-foreground-subtle" />}
                </span>
              </button>
            );
          })
        )}
      </div>
      {!isDraft && orderedProviders.some(p => changesRuntime(selectedProviderId, p.id)) && (
        <p className="px-3 py-1 text-ui-xs text-foreground-subtle">{formatMsg(locale, 'composer.acp.change')}</p>
      )}
      <div className="border-t border-border p-1">
        <button
          type="button"
          data-testid="manage-providers-btn"
          onClick={() => {
            setProviderMenuOpen(false);
            setOpenMenu(null);
            useNexStore.getState().openSettings('providers');
          }}
          className="flex h-8 w-full items-center gap-2 rounded-lg px-2.5 text-left text-ui-sm text-foreground-subtle transition-colors hover:bg-menu-hover hover:text-foreground"
        >
          <Settings className="size-3.5 shrink-0" />
          <span>{formatMsg(locale, 'chat.model.manageProviders')}</span>
        </button>
      </div>
    </>
  );

  const autocompletePopover = showAcPopover && acTrigger ? (
    <div
      ref={acMenuRef}
      data-testid={
        acTrigger.kind === 'slash'
          ? 'composer-slash-menu'
          : acTrigger.kind === 'session'
            ? 'composer-session-menu'
            : 'composer-mention-menu'
      }
      className="nex-popover-up absolute bottom-full left-0 right-0 z-50 mb-2 max-h-64 overflow-y-auto rounded-xl border border-border bg-popover p-1.5 shadow-xl"
    >
      <div className="sticky top-0 z-10 flex items-center justify-between bg-popover px-2 py-1 text-[11px] font-medium text-foreground-subtlest">
        <span>
          {acTrigger.kind === 'slash'
            ? formatMsg(locale, 'chat.commandsSkills')
            : acTrigger.kind === 'session'
              ? formatMsg(locale, 'chat.referenceSession')
              : formatMsg(locale, 'chat.workspaceFiles')}
        </span>
        <span className="font-mono text-[10px]">↑↓ · Tab/Enter · Esc</span>
      </div>
      {acTrigger.kind === 'slash' ? (
        filteredSlashCommands.map((cmd, idx) => {
          const prevGroup = idx > 0 ? filteredSlashCommands[idx - 1].group : null;
          const showGroupHeader = cmd.group !== prevGroup;
          const groupLabel =
            cmd.group === 'builtin'
              ? formatMsg(locale, 'chat.builtIn')
              : cmd.group === 'workflow'
                ? formatMsg(locale, 'chat.workflowBadge')
                : cmd.group === 'plugin'
                  ? 'Plugins'
                  : 'Skills';
          return (
            <div key={cmd.command}>
              {showGroupHeader && (
                <div className="px-2.5 pb-0.5 pt-1.5 text-[10px] font-semibold uppercase tracking-wider text-foreground-subtlest">
                  {groupLabel}
                </div>
              )}
              <button
                type="button"
                data-ac-idx={idx}
                data-testid={`slash-option-${cmd.command.slice(1)}`}
                onMouseDown={(e) => {
                  e.preventDefault();
                  applyAutocompleteChoice(cmd.insertText);
                }}
                onMouseEnter={() => setActiveAcIdx(idx)}
                className={`flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left transition-colors ${
                  idx === activeAcIdx ? 'bg-menu-hover text-foreground' : 'text-foreground hover:bg-menu-hover/60'
                }`}
              >
                <span className="shrink-0 font-mono text-ui-sm font-semibold text-brand-blue">{cmd.command}</span>
                <span className="min-w-0 flex-1 truncate text-ui-xs text-foreground-subtle">{cmd.description}</span>
                <span className="shrink-0 rounded bg-surface px-1.5 py-0.5 text-[10px] text-foreground-subtlest">
                  {cmd.badge}
                </span>
              </button>
            </div>
          );
        })
      ) : acTrigger.kind === 'session' ? (
        filteredSessions.length === 0 ? (
          <div className="px-2.5 py-2 text-ui-xs text-foreground-subtlest">
            {formatMsg(locale, 'chat.noOtherSessionsToReference')}
          </div>
        ) : (
          filteredSessions.map((sess, idx) => {
            const folder = sess.workspace_path ? baseName(sess.workspace_path) : '';
            const runnerMeta = runnerById.get(sess.runner_id);
            const runnerName = runnerMeta?.name || sess.runner_id || '';
            const runnerTint =
              !hideLocalRunnerLabel(runners, sess.runner_id) && runnerName
                ? getRunnerTint(sess.runner_id, runnerMeta?.status, runnerBadgeStyle, runnerMeta?.color)
                : null;
            const shortId = sess.id.length > 16 ? `${sess.id.slice(0, 14)}…` : sess.id;
            return (
              <button
                key={sess.id}
                type="button"
                data-ac-idx={idx}
                data-testid={`session-ref-option-${idx}`}
                onMouseDown={(e) => {
                  e.preventDefault();
                  applySessionRefChoice(sess);
                }}
                onMouseEnter={() => setActiveAcIdx(idx)}
                className={`flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left transition-colors ${
                  idx === activeAcIdx ? 'bg-menu-hover text-foreground' : 'text-foreground hover:bg-menu-hover/60'
                }`}
              >
                <MessageSquare className="size-3.5 shrink-0 text-brand-blue/80" />
                <span className="min-w-0 flex-1 truncate text-ui-sm font-medium text-foreground">
                  {sess.title || sess.id}
                </span>
                {runnerTint && (
                  <span
                    className={`shrink-0 rounded px-1.5 py-0.5 text-[10px] font-medium ${runnerTint.badge}`}
                  >
                    {runnerName}
                  </span>
                )}
                {folder && (
                  <span className="hidden shrink-0 rounded bg-surface px-1.5 py-0.5 text-[10px] text-foreground-subtlest sm:inline">
                    {folder}
                  </span>
                )}
                <span className="shrink-0 font-mono text-[10px] text-foreground-subtlest">{shortId}</span>
              </button>
            );
          })
        )
      ) : mentionLoading && mentionFiles.length === 0 ? (
        <div className="flex items-center gap-2 px-2.5 py-2 text-ui-xs text-foreground-subtlest">
          <LoaderCircle className="size-3.5 animate-spin" />
          <span>{formatMsg(locale, 'chat.searchingFiles')}</span>
        </div>
      ) : (
        mentionFiles.map((relPath, idx) => {
          const fname = baseName(relPath);
          const dir = relPath.includes('/') ? relPath.slice(0, relPath.lastIndexOf('/')) : '';
          return (
            <button
              key={relPath}
              type="button"
              data-ac-idx={idx}
              data-testid={`mention-option-${idx}`}
              onMouseDown={(e) => {
                e.preventDefault();
                applyAutocompleteChoice(`@${relPath} `);
              }}
              onMouseEnter={() => setActiveAcIdx(idx)}
              className={`flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left transition-colors ${
                idx === activeAcIdx ? 'bg-menu-hover text-foreground' : 'text-foreground hover:bg-menu-hover/60'
              }`}
            >
              <FileText className="size-3.5 shrink-0 text-foreground-subtlest" />
              <span className="shrink-0 font-mono text-ui-sm font-medium">{fname}</span>
              {dir && <span className="min-w-0 flex-1 truncate font-mono text-ui-xs text-nex-helper">{dir}</span>}
            </button>
          );
        })
      )}
    </div>
  ) : null;

  const attachmentStrip = composerAttachments.length > 0 ? (
    <div data-testid="composer-attachments" className="mb-2 flex flex-wrap gap-2">
      {composerAttachments.map((att) => (
        <div
          key={att.id}
          className="group relative flex items-center gap-1.5 rounded-xl border border-border bg-surface/80 p-1 pr-2"
        >
          <button
            type="button"
            onClick={() => openImagePreview({ src: att.previewUrl, alt: att.name })}
            className="cursor-zoom-in overflow-hidden rounded-lg"
          >
            <img
              src={att.previewUrl}
              alt={att.name}
              className="size-10 rounded-lg object-cover"
            />
          </button>
          <div className="min-w-0 max-w-[120px]">
            <div className="truncate text-ui-xs font-medium text-foreground">{att.name}</div>
            <div className="text-[10px] text-foreground-subtlest">{Math.max(1, Math.round(att.size / 1024))} KB</div>
          </div>
          <button
            type="button"
            aria-label={formatMsg(locale, 'chat.removeImage')}
            onClick={() => removeComposerAttachment(att.id)}
            className="absolute -right-1.5 -top-1.5 flex size-4 items-center justify-center rounded-full border border-border bg-popover text-foreground-subtle shadow-xs transition-colors hover:bg-destructive hover:text-white"
          >
            <X className="size-2.5" />
          </button>
        </div>
      ))}
    </div>
  ) : null;

  const fileUploadStrip = composerFileAttachments.length > 0 ? (
    <div data-testid="composer-file-uploads" className="mb-2 flex flex-wrap gap-2">
      {composerFileAttachments.map((u) => {
        const sizeLabel = formatFileSize(u.size);
        const pathLabel = u.relPath || u.absPath || '';
        const doneSubtitle =
          sizeLabel && pathLabel && pathLabel !== u.name
            ? `${sizeLabel} · ${pathLabel}`
            : sizeLabel || formatMsg(locale, 'chat.fileUploadedTo', { path: pathLabel || u.name });
        return (
          <div
            key={u.id}
            data-testid={`composer-file-upload-${u.status}`}
            title={u.error || u.absPath || u.relPath || u.name}
            className={`group relative flex items-center gap-2 rounded-xl border p-1 pr-2.5 text-ui-xs ${
              u.status === 'error'
                ? 'border-destructive/50 bg-destructive/8 text-destructive'
                : 'border-border bg-surface/80 text-foreground'
            }`}
          >
            <div
              className={`flex size-10 shrink-0 items-center justify-center rounded-lg ${
                u.status === 'error'
                  ? 'bg-destructive/12 text-destructive'
                  : 'bg-hover/70 text-foreground-subtle'
              }`}
            >
              {u.status === 'uploading' ? (
                <LoaderCircle className="size-4 animate-spin" />
              ) : u.status === 'done' ? (
                <FileText className="size-4 text-brand-blue" />
              ) : (
                <AlertCircle className="size-4" />
              )}
            </div>
            <div className="min-w-0 max-w-[180px]">
              <div className="truncate font-medium">{u.name}</div>
              <div
                className={`truncate text-[10px] ${
                  u.status === 'error' ? 'text-destructive/90' : 'text-foreground-subtlest'
                }`}
              >
                {u.status === 'uploading'
                  ? formatMsg(locale, 'chat.fileUploading')
                  : u.status === 'done'
                    ? doneSubtitle
                    : u.error || formatMsg(locale, 'chat.fileUploadFailed')}
              </div>
            </div>
            <button
              type="button"
              aria-label={formatMsg(locale, 'chat.removeFile')}
              onClick={() => removeComposerFileAttachment(u.id)}
              className="absolute -right-1.5 -top-1.5 flex size-4 items-center justify-center rounded-full border border-border bg-popover text-foreground-subtle shadow-xs transition-colors hover:bg-destructive hover:text-white"
            >
              <X className="size-2.5" />
            </button>
          </div>
        );
      })}
    </div>
  ) : null;

  const knownSlashCommands = useMemo(() => {
    const set = new Set<string>(BUILTIN_SLASH_COMMAND_SET);
    for (const cmd of slashCommands) {
      if (cmd.command) {
        set.add(cmd.command.toLowerCase());
      }
    }
    return set;
  }, [slashCommands]);

  const hasSpecialTokens = useMemo(() => {
    const re = new RegExp(SPECIAL_TOKEN_RE.source, SPECIAL_TOKEN_RE.flags);
    let m: RegExpExecArray | null;
    while ((m = re.exec(composerText)) !== null) {
      const tok = m[1] || m[3] || '';
      if (tok && (tok[0] !== '/' || isKnownSlashCommand(tok, knownSlashCommands))) {
        return true;
      }
    }
    return false;
  }, [composerText, knownSlashCommands]);

  useLayoutEffect(() => {
    if (hasSpecialTokens) {
      syncBackdropGeometry();
    }
  }, [hasSpecialTokens, composerText, syncBackdropGeometry]);
  const textarea = (
    <>
      <input
        ref={fileInputRef}
        type="file"
        multiple
        className="sr-only"
        onChange={(e) => {
          if (e.target.files) {
            void handleAttachFiles(e.target.files);
            e.target.value = '';
          }
        }}
      />
      {editingMessage && editingMessage.sessionId === activeSessionId && (
        <div
          data-testid="composer-editing-banner"
          className="mb-2 flex items-center justify-between gap-2 rounded-lg border border-primary/35 bg-primary/8 px-2.5 py-1 text-ui-xs text-foreground"
        >
          <span className="inline-flex items-center gap-1.5 font-medium text-primary">
            <Pencil className="size-3 shrink-0" />
            <span>{formatMsg(locale, 'chat.editInComposer')}</span>
          </span>
          <button
            type="button"
            data-testid="composer-cancel-edit-btn"
            onClick={cancelEditingMessage}
            className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-ui-xs text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
          >
            <X className="size-3" />
            <span>{formatMsg(locale, 'common.cancel')}</span>
          </button>
        </div>
      )}
      {attachmentStrip}
      {fileUploadStrip}
      <div className="pr-6">
        <div className="relative w-full">
        {hasSpecialTokens && (
          <div
            ref={backdropRef}
            data-testid="composer-backdrop"
            aria-hidden="true"
            className={`${isDraft ? 'min-h-[52px]' : 'min-h-[24px]'} pointer-events-none absolute inset-0 ${
              expanded || manualHeight != null ? 'max-h-none' : 'max-h-[200px]'
            } overflow-hidden ${COMPOSER_TEXT_METRICS_CLASS} text-foreground`}
          >
            {renderHighlightedSpecialTokens(composerText, {
              forBackdrop: true,
              knownSlashCommands,
            })}
            {composerText.endsWith('\n') ? '\u200b' : ''}
          </div>
        )}
        <textarea
          ref={textareaRef}
          data-testid="composer-input"
          rows={isDraft ? 2 : 1}
          value={composerText}
        spellCheck={!hasSpecialTokens}
        onScroll={() => {
          syncBackdropGeometry();
        }}
        onTransitionEnd={() => {
          syncBackdropGeometry();
        }}
        onChange={(e) => {
          setComposerText(e.target.value);
          setCursorPos(e.target.selectionStart ?? e.target.value.length);
          setAcDismissed(false);
        }}
        onClick={(e) => setCursorPos(e.currentTarget.selectionStart ?? composerText.length)}
        onKeyUp={(e) => setCursorPos(e.currentTarget.selectionStart ?? composerText.length)}
        onPaste={(e) => {
          const dt = e.clipboardData;
          const fileRecords = extractDataTransferFileRecords(dt);
          if (fileRecords.length > 0) {
            e.preventDefault();
            const uriList = safeGetTransferData(dt, 'text/uri-list');
            const plainText = safeGetTransferData(dt, 'text/plain');
            void processDataTransferFiles({
              fileRecords,
              uriList,
              plainText,
              source: 'paste',
            });
          }
        }}
        onCompositionStart={() => {
          imeComposingRef.current = true;
        }}
        onCompositionEnd={() => {
          imeComposingRef.current = false;
          imeCompositionEndAtRef.current = Date.now();
        }}
        onKeyDown={(e) => {
          // Safari / WKWebView (macOS app) fires compositionend *before* the confirming Enter keydown,
          // so e.nativeEvent.isComposing is already false while keyCode===229 or within a few ms of compositionend.
          const isIMEEvent =
            e.nativeEvent.isComposing ||
            imeComposingRef.current ||
            e.keyCode === 229 ||
            Date.now() - imeCompositionEndAtRef.current < 100;
          if ((e.key === 'Backspace' || e.key === 'Delete') && !isIMEEvent) {
            const el = e.currentTarget;
            const selStart = el.selectionStart ?? composerText.length;
            const selEnd = el.selectionEnd ?? selStart;
            const atomic = computeAtomicSessionRefDelete(
              composerText,
              selStart,
              selEnd,
              e.key,
              composerSessionRefs,
            );
            if (atomic) {
              e.preventDefault();
              setComposerText(atomic.nextText);
              setCursorPos(atomic.nextCursor);
              setAcDismissed(false);
              window.requestAnimationFrame(() => {
                const ta = textareaRef.current;
                if (ta) {
                  ta.setSelectionRange(atomic.nextCursor, atomic.nextCursor);
                }
              });
              return;
            }
          }
          if (showAcPopover && acTrigger && acItemCount > 0) {
            if (e.key === 'ArrowDown' || (e.ctrlKey && !e.metaKey && !e.altKey && e.key.toLowerCase() === 'n')) {
              e.preventDefault();
              setActiveAcIdx((i) => (i + 1) % acItemCount);
              return;
            }
            if (e.key === 'ArrowUp' || (e.ctrlKey && !e.metaKey && !e.altKey && e.key.toLowerCase() === 'p')) {
              e.preventDefault();
              setActiveAcIdx((i) => (i - 1 + acItemCount) % acItemCount);
              return;
            }
            if (e.key === 'Escape') {
              e.preventDefault();
              setAcDismissed(true);
              return;
            }
            if ((e.key === 'Enter' || e.key === 'Tab') && !e.shiftKey && !isIMEEvent) {
              e.preventDefault();
              if (acTrigger.kind === 'slash') {
                const chosen = filteredSlashCommands[activeAcIdx];
                if (chosen) applyAutocompleteChoice(chosen.insertText);
              } else if (acTrigger.kind === 'session') {
                const chosenSess = filteredSessions[activeAcIdx];
                if (chosenSess) applySessionRefChoice(chosenSess);
              } else {
                const chosenFile = mentionFiles[activeAcIdx];
                if (chosenFile) applyAutocompleteChoice(`@${chosenFile} `);
              }
              return;
            }
          }
          if (e.key === 'Enter' && !e.shiftKey && !isIMEEvent) {
            if (e.altKey) {
              e.preventDefault();
              if (canSend) sendFromComposer('steer');
              return;
            }
            if (expanded) {
              // Half-screen compose mode: plain Enter inserts a newline; ⌘/Ctrl+Enter sends.
              if (e.metaKey || e.ctrlKey) {
                e.preventDefault();
                if (canSend) sendFromComposer('follow_up');
              }
              return;
            }
            e.preventDefault();
            if (canSend) {
              sendFromComposer('follow_up');
            }
          }
        }}
        placeholder={
          isDraft
            ? formatMsg(locale, 'chat.askNexAnythingFileSession')
            : formatMsg(locale, 'chat.askForFollowUpFile')
        }
        className={`${isDraft ? 'min-h-[52px]' : 'min-h-[24px]'} relative block w-full appearance-none resize-none bg-transparent ${COMPOSER_TEXT_METRICS_CLASS} enabled:placeholder:text-nex-helper transition-[height] duration-200 ease-out ${
          expanded || manualHeight != null ? 'overflow-y-auto' : 'max-h-[200px] overflow-y-hidden'
        } ${hasSpecialTokens ? 'text-transparent caret-foreground' : 'text-foreground'}`}
      />
      </div>
      </div>
    </>
  );

  const toolbar = (
    <div
      data-testid="composer-toolbar"
      className="mt-1.5 flex min-w-0 flex-wrap items-center justify-between gap-x-1.5 gap-y-1"
    >
      {/* Left: add context + permission mode */}
      <div className="relative flex min-w-0 max-w-full shrink-0 items-center gap-0.5">
        <button
          type="button"
          onClick={() => setOpenMenu((m) => (m === 'plus' ? null : 'plus'))}
          className="flex size-7 shrink-0 items-center justify-center rounded-lg text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
          title={formatMsg(locale, 'chat.addPromptOrContext')}
        >
          <Plus className="size-4" />
        </button>

        {openMenu === 'plus' && (
          <div className="nex-popover-up absolute bottom-9 left-0 z-40 w-72 rounded-xl border border-border bg-popover p-1.5 shadow-md">
            {templates.map((tpl) => (
              <button
                key={tpl}
                type="button"
                onClick={() => {
                  setComposerText(tpl);
                  setOpenMenu(null);
                }}
                className="flex w-full items-start gap-2 rounded-lg px-2 py-1.5 text-left text-ui-sm text-foreground transition-colors hover:bg-menu-hover"
              >
                <span className="mt-0.5 shrink-0 text-foreground-subtle">
                  <Sparkles className="size-3.5" />
                </span>
                <span className="line-clamp-2">{tpl}</span>
              </button>
            ))}
            <div className="my-1 h-px bg-border" />
            <button
              type="button"
              onClick={() => {
                const next = `${composerText}@`;
                setComposerText(next);
                setCursorPos(next.length);
                setAcDismissed(false);
                setOpenMenu(null);
                window.requestAnimationFrame(() => textareaRef.current?.focus());
              }}
              className="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-ui-sm text-foreground transition-colors hover:bg-menu-hover"
            >
              <AtSign className="size-3.5 shrink-0 text-foreground-subtle" />
              <span>{formatMsg(locale, 'chat.referenceAWorkspaceFile')}</span>
            </button>
            <button
              type="button"
              onClick={() => {
                const next = `${composerText}#`;
                setComposerText(next);
                setCursorPos(next.length);
                setAcDismissed(false);
                setOpenMenu(null);
                window.requestAnimationFrame(() => textareaRef.current?.focus());
              }}
              className="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-ui-sm text-foreground transition-colors hover:bg-menu-hover"
            >
              <Hash className="size-3.5 shrink-0 text-foreground-subtle" />
              <span>{formatMsg(locale, 'chat.referenceAnotherSession')}</span>
            </button>
            <button
              type="button"
              data-testid="attach-image-btn"
              onClick={() => {
                setOpenMenu(null);
                fileInputRef.current?.click();
              }}
              className="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-ui-sm text-foreground transition-colors hover:bg-menu-hover"
            >
              <ImagePlus className="size-3.5 shrink-0 text-foreground-subtle" />
              <span>{formatMsg(locale, 'chat.attachImageOrPaste')}</span>
            </button>
          </div>
        )}

        {external ? (
          acpModes.length > 0 ? (
            <button
              type="button"
              data-testid="acp-mode-btn"
              onClick={() => setOpenMenu((m) => (m === 'perm' ? null : 'perm'))}
              title={`${currentAcpModeLabel} · ${formatMsg(locale, 'composer.acp.modeHint')}`}
              className="flex h-7 min-w-0 shrink items-center gap-1.5 rounded-lg px-2 text-ui-sm text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
            >
              <AcpModeIcon className={`size-3.5 shrink-0 ${permissionTriggerToneClass(currentAcpModeTone)}`} />
              <RollingLabel
                text={currentAcpModeLabel}
                className="min-w-0 max-w-[160px] sm:max-w-[200px] font-medium"
              />
              <ChevronDown className="size-3.5 shrink-0 opacity-60" />
            </button>
          ) : (
            <span title={formatMsg(locale, 'composer.acp.cliHint')} className="flex h-7 items-center gap-1 px-2 text-ui-sm text-foreground-subtle">
              <ShieldAlert className="size-3.5" /> {formatMsg(locale, 'composer.acp.cli')}
            </span>
          )
        ) : <button
          type="button"
          data-testid="permission-mode-btn"
          onClick={() => setOpenMenu((m) => (m === 'perm' ? null : 'perm'))}
          title={formatMsg(locale, permissionMeta.labelKey)}
          className="flex h-7 min-w-0 shrink items-center gap-1.5 rounded-lg px-2 text-ui-sm text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
        >
          <PermissionIcon className={`size-3.5 shrink-0 ${permissionTriggerToneClass(permissionMode)}`} />
          <RollingLabel text={formatMsg(locale, permissionMeta.labelKey)} className="min-w-0 max-w-[160px] sm:max-w-[200px] font-medium" />
          <ChevronDown className="size-3.5 shrink-0 opacity-60" />
        </button>}

        {!external && openMenu === 'perm' && (
          <div className="nex-popover-up absolute bottom-9 left-0 z-40 max-h-[min(20rem,calc(100vh-9rem))] w-72 overflow-y-auto rounded-xl border border-border bg-popover p-1.5 shadow-md">
            {PERMISSION_OPTIONS.map((opt) => {
              const Icon = opt.icon;
              const active = opt.value === permissionMode;
              return (
                <button
                  key={opt.value}
                  type="button"
                  onClick={() => {
                    setPermissionMode(opt.value);
                    setOpenMenu(null);
                  }}
                  className={`flex w-full items-start gap-2 rounded-lg px-2 py-1.5 text-left transition-colors hover:bg-menu-hover ${
                    active ? 'bg-selected' : ''
                  }`}
                >
                  <Icon className="mt-0.5 size-4 shrink-0 text-foreground-subtle" />
                  <span className="min-w-0">
                    <span className="block text-ui-sm font-medium text-foreground">
                      {formatMsg(locale, opt.labelKey)}
                    </span>
                    <span className="mt-0.5 block text-ui-xs text-foreground-subtlest">
                      {formatMsg(locale, opt.descKey)}
                    </span>
                  </span>
                  {active && <Check className="ml-auto mt-0.5 size-3.5 shrink-0 text-success" />}
                </button>
              );
            })}
          </div>
        )}

        {external && acpModes.length > 0 && openMenu === 'perm' && (
          <div
            data-testid="acp-mode-menu"
            className="nex-popover-up absolute bottom-9 left-0 z-40 max-h-[min(20rem,calc(100vh-9rem))] w-72 overflow-y-auto rounded-xl border border-border bg-popover p-1.5 shadow-md"
          >
            {acpModes.map((mode) => {
              const active = mode.id === currentAcpModeId;
              const ModeIcon = permissionOptionForTone(acpModeTone(mode)).icon;
              const localized = localizeACPMode(locale, mode);
              return (
                <button
                  key={mode.id}
                  type="button"
                  data-testid={`acp-mode-option-${mode.id}`}
                  onClick={() => {
                    setAcpMode(mode.id);
                    setOpenMenu(null);
                  }}
                  className={`flex w-full items-start gap-2 rounded-lg px-2 py-1.5 text-left transition-colors hover:bg-menu-hover ${
                    active ? 'bg-selected' : ''
                  }`}
                >
                  <ModeIcon className="mt-0.5 size-4 shrink-0 text-foreground-subtle" />
                  <span className="min-w-0">
                    <span className="block text-ui-sm font-medium text-foreground">
                      {localized.label || mode.name || mode.id}
                    </span>
                    {localized.description && (
                      <span className="mt-0.5 block text-ui-xs text-foreground-subtlest">
                        {localized.description}
                      </span>
                    )}
                  </span>
                  {active && <Check className="ml-auto mt-0.5 size-3.5 shrink-0 text-success" />}
                </button>
              );
            })}
          </div>
        )}
      </div>

      {/* Right: context ring + model/effort + send */}
      <div className="ml-auto flex min-w-0 shrink items-center gap-0.5">
        {(!external || Boolean(stream.latestTelemetry)) && <ContextWindowsButton
          isACP={external}
          telemetry={stream.latestTelemetry}
          turnTelemetries={stream.turnTelemetries}
          lastCompactedAt={stream.lastCompactedAt}
          sessionTitle={activeSessionTitle}
          contextLimit={external ? 0 : activeModelLimit}
          autoCompactThresholdPct={external ? undefined : activeModelAutoCompactPct}
          pricing={external ? undefined : activeModelPricing}
        />}

        <div className="min-w-0 shrink">
          <button
            type="button"
            data-testid="model-effort-btn"
            onClick={() => {
              setProviderMenuOpen(false);
              setUsageMenuOpen(false);
              setOpenMenu((m) => (m === 'model' ? null : 'model'));
            }}
            title={effortSupported ? `${modelLabel} · ${effortDisplayLabel}` : modelLabel}
            className={`flex h-7 w-full max-w-[240px] min-w-0 items-center gap-1.5 rounded-lg px-2 text-ui-sm transition-colors hover:bg-hover hover:text-foreground @max-[560px]/conversation:max-w-[160px] ${
              !hasValidModel ? 'text-amber-600 dark:text-amber-400' : 'text-foreground-subtle'
            }`}
          >
            {external && <span className="text-ui-xs text-foreground-subtlest">{formatMsg(locale, 'composer.acp.badge')}</span>}
            <span className="min-w-0 truncate">{modelLabel}</span>
            {effortSupported && (
              <RollingLabel
                text={effortDisplayLabel}
                className="shrink-0 text-foreground-subtlest"
              />
            )}
            <ChevronDown
              className={`size-3.5 shrink-0 opacity-70 transition-transform duration-150 ${
                openMenu === 'model' ? 'rotate-180' : ''
              }`}
            />
          </button>

          {openMenu === 'model' && (
            <div
              ref={modelPopoverRef}
              className="nex-popover-up absolute bottom-12 right-2 z-50 w-80 max-w-[calc(100%-1rem)] rounded-2xl border border-border bg-popover shadow-xl"
            >
              {/* Provider Selector Trigger Row (click selects/switches provider via submenu — NEVER jumps straight to Settings!) */}
              <div className="relative">
                <button
                  type="button"
                  data-testid="composer-provider-trigger"
                  aria-expanded={providerMenuOpen}
                  onClick={() => {
                    setUsageMenuOpen(false);
                    if (!providerMenuOpen && modelPopoverRef.current) {
                      const rect = modelPopoverRef.current.getBoundingClientRect();
                      const container =
                        modelPopoverRef.current.closest('[data-testid="chat-stream"]') ||
                        modelPopoverRef.current.closest('section');
                      const containerLeft = container ? container.getBoundingClientRect().left : 0;
                      setProviderSubmenuSide(rect.left - containerLeft >= 272 ? 'side' : 'inline');
                    }
                    setProviderMenuOpen((v) => !v);
                  }}
                  className={`flex w-full items-center justify-between rounded-t-2xl border-b border-border px-3.5 py-2.5 text-left transition-colors hover:bg-menu-hover ${
                    providerMenuOpen ? 'bg-menu-hover/70' : ''
                  }`}
                >
                  <div className="flex min-w-0 items-center gap-2">
                    <Cpu className="size-4 shrink-0 text-foreground-subtle" />
                    <span className="truncate text-ui-base font-semibold text-foreground">
                      {activeProviderName}
                    </span>
                    <span className="shrink-0 rounded-full bg-surface px-1.5 py-px text-[10px] font-medium uppercase tracking-wide text-foreground-subtle">
                      {external ? formatMsg(locale, 'composer.acp.badge') : 'API'}
                    </span>
                  </div>
                  <ChevronRight
                    className={`size-4 shrink-0 text-foreground-subtlest transition-transform duration-150 ${
                      providerMenuOpen && providerSubmenuSide === 'inline' ? 'rotate-90' : ''
                    }`}
                  />
                </button>

                {/* Side Submenu when there is ample space to the left of the model popover */}
                {providerMenuOpen && providerSubmenuSide === 'side' && (
                  <div
                    data-testid="composer-provider-submenu"
                    className="nex-submenu-left absolute right-full top-0 z-50 mr-1.5 w-64 overflow-hidden rounded-xl border border-border bg-popover shadow-xl"
                  >
                    <div className="border-b border-border px-3 py-2 text-ui-xs font-medium text-foreground-subtlest">
                      {formatMsg(locale, 'chat.model.providers')}
                    </div>
                    {providerListContent}
                  </div>
                )}
              </div>

              {/* Inline Drill-down when viewport / center column is narrow */}
              {providerMenuOpen && providerSubmenuSide === 'inline' && (
                <div data-testid="composer-provider-submenu" className="border-b border-border">
                  <button
                    type="button"
                    onClick={() => setProviderMenuOpen(false)}
                    className="flex h-8 w-full items-center gap-1.5 border-b border-border px-3 text-ui-sm text-foreground-subtle hover:bg-menu-hover"
                  >
                    <ChevronLeft className="size-3.5" />
                    <span>{formatMsg(locale, 'chat.back')}</span>
                  </button>
                  {providerListContent}
                </div>
              )}

              {/* Inline Drill-down for ACP Usage when viewport / center column is narrow */}
              {usageMenuOpen && usageSubmenuSide === 'inline' && acpUsageSupported && (
                <div data-testid="composer-acp-usage-submenu">
                  <button
                    type="button"
                    data-testid="composer-acp-usage-back-btn"
                    onClick={() => setUsageMenuOpen(false)}
                    className="flex h-8 w-full items-center gap-1.5 border-b border-border px-3 text-ui-sm text-foreground-subtle hover:bg-menu-hover"
                  >
                    <ChevronLeft className="size-3.5" />
                    <span>{formatMsg(locale, 'chat.back')}</span>
                  </button>
                  <ACPUsagePanel
                    locale={locale}
                    usage={activeAcpConfig?.usage}
                    account={activeAcpConfig?.probe?.account || activeAcpConfig?.usage?.account}
                    plan={activeAcpConfig?.probe?.plan || activeAcpConfig?.usage?.plan}
                    loading={activeAcpUsageLoading}
                    error={activeAcpUsageError}
                    offline={isRunnerOffline}
                    onRefresh={triggerActiveAcpUsageRefresh}
                  />
                </div>
              )}

              {/* Recent & Pinned Models (cross-provider 1-click switch) */}
              {recentModelItems.length > 0 &&
                !((providerMenuOpen && providerSubmenuSide === 'inline') ||
                  (usageMenuOpen && usageSubmenuSide === 'inline' && acpUsageSupported)) && (
                <div data-testid="composer-recent-models" className="border-b border-border">
                  <div className="px-3 pt-2 pb-1 text-ui-xs font-medium text-foreground-subtlest">
                    {formatMsg(locale, 'chat.model.recent')}
                  </div>
                  <div className="px-1.5 pb-1.5">
                    {recentModelItems.map((item) => {
                      const displayLabel =
                        item.isAcp && item.modelId === 'default'
                          ? formatMsg(locale, 'composer.acp.default')
                          : item.model.display_name || item.modelId;
                      return (
                        <div
                          key={`recent::${item.providerId}::${item.modelId}`}
                          className={`group/recent flex items-center gap-1 rounded-lg transition-colors hover:bg-menu-hover ${
                            item.isCurrent ? 'bg-selected' : ''
                          }`}
                        >
                          <button
                            type="button"
                            data-testid={`recent-model-option-${item.providerId}::${item.modelId}`}
                            title={
                              item.needsNewChat
                                ? formatMsg(locale, 'chat.model.newChatWithModel')
                                : `${item.providerName} · ${displayLabel}`
                            }
                            onClick={() => {
                              if (item.needsNewChat) {
                                startNewSessionWithModel(item.providerId, item.modelId);
                              } else {
                                setSelectedModel(item.providerId, item.modelId);
                              }
                              setOpenMenu(null);
                              setProviderMenuOpen(false);
                              setUsageMenuOpen(false);
                            }}
                            className="flex min-w-0 flex-1 items-center justify-between gap-2 px-2.5 py-1.5 text-left"
                          >
                            <span className="flex min-w-0 items-center gap-1.5">
                              <span className="truncate text-ui-base text-foreground">{displayLabel}</span>
                              <span className="max-w-[108px] shrink-0 truncate rounded-full bg-surface px-1.5 py-px text-[10px] font-medium text-foreground-subtle">
                                {item.providerName}
                              </span>
                            </span>
                            {item.isCurrent ? (
                              <Check className="size-3.5 shrink-0 text-foreground-subtle" />
                            ) : item.needsNewChat ? (
                              <SquarePen
                                data-testid={`recent-model-new-chat-${item.providerId}::${item.modelId}`}
                                className="size-3.5 shrink-0 text-foreground-subtlest"
                              />
                            ) : null}
                          </button>
                          <button
                            type="button"
                            data-testid={`recent-model-pin-${item.providerId}::${item.modelId}`}
                            aria-label={formatMsg(locale, item.pinned ? 'chat.model.unpin' : 'chat.model.pin')}
                            title={formatMsg(locale, item.pinned ? 'chat.model.unpin' : 'chat.model.pin')}
                            onClick={(e) => {
                              e.stopPropagation();
                              togglePinRecentModel(item.providerId, item.modelId);
                            }}
                            className={`mr-1 flex size-6 shrink-0 items-center justify-center rounded-md transition-opacity hover:bg-hover ${
                              item.pinned
                                ? 'text-accent opacity-100'
                                : 'text-foreground-subtlest opacity-0 group-hover/recent:opacity-100 focus:opacity-100'
                            }`}
                          >
                            {item.pinned ? <PinOff className="size-3" /> : <Pin className="size-3" />}
                          </button>
                        </div>
                      );
                    })}
                  </div>
                </div>
              )}

              {/* Models List (scoped to selected provider) */}
              <div
                className={
                  (providerMenuOpen && providerSubmenuSide === 'inline') ||
                  (usageMenuOpen && usageSubmenuSide === 'inline' && acpUsageSupported)
                    ? 'hidden'
                    : 'block'
                }
              >
                <div className="px-3 pt-2.5 pb-1 text-ui-xs font-medium text-foreground-subtlest">
                  {formatMsg(locale, 'chat.model.models')}
                </div>
                <div className="max-h-56 overflow-y-auto px-1.5 pb-2">
                  {providerModels.length === 0 ? (
                    <div className="space-y-1.5 px-2.5 py-3 text-ui-sm text-foreground-subtlest">
                      <div>{formatMsg(locale, 'chat.model.noModels')}</div>
                      <button
                        type="button"
                        onClick={() => {
                          setOpenMenu(null);
                          useNexStore.getState().openSettings('providers');
                        }}
                        className="text-ui-xs font-medium text-brand-blue hover:underline"
                      >
                        {formatMsg(locale, 'chat.model.manageProviders')} →
                      </button>
                    </div>
                  ) : (
                    providerModels.map((m) => {
                      const active = m.provider_id === selectedProviderId && m.id === selectedModelId;
                      const pinned = pinnedModelKeys.has(`${m.provider_id}::${m.id}`);
                      return (
                        <div
                          key={`${m.provider_id}::${m.id}`}
                          className={`group/modelrow flex items-center gap-1 rounded-lg transition-colors hover:bg-menu-hover ${
                            active ? 'bg-selected' : ''
                          }`}
                        >
                          <button
                            type="button"
                            data-testid={`model-option-${m.id}`}
                            onClick={() => {
                              setSelectedModel(m.provider_id, m.id);
                              setOpenMenu(null);
                            }}
                            className="flex min-w-0 flex-1 items-center justify-between gap-2 px-2.5 py-1.5 text-left"
                          >
                            <span className="flex min-w-0 items-center gap-1.5">
                              <span className="truncate text-ui-base text-foreground">{external && m.id === 'default' ? formatMsg(locale, 'composer.acp.default') : m.display_name || m.id}</span>
                              {m.context_window > 0 && (
                                <span className="shrink-0 rounded bg-secondary/70 px-1.5 py-0.5 font-mono text-[10px] text-foreground-subtle">
                                  {formatContextLabel(m.context_window)}
                                </span>
                              )}
                              {m.supports_vision && (
                                <span className="shrink-0 rounded-full border border-border px-1.5 py-px text-[10px] text-foreground-subtle">
                                  Vision
                                </span>
                              )}
                            </span>
                            {active && <Check className="size-4 shrink-0 text-foreground-subtle" />}
                          </button>
                          <button
                            type="button"
                            data-testid={`model-pin-${m.provider_id}::${m.id}`}
                            aria-label={formatMsg(locale, pinned ? 'chat.model.unpin' : 'chat.model.pin')}
                            title={formatMsg(locale, pinned ? 'chat.model.unpin' : 'chat.model.pin')}
                            onClick={(e) => {
                              e.stopPropagation();
                              togglePinRecentModel(m.provider_id, m.id);
                            }}
                            className={`mr-1 flex size-6 shrink-0 items-center justify-center rounded-md transition-opacity hover:bg-hover ${
                              pinned
                                ? 'text-accent opacity-100'
                                : 'text-foreground-subtlest opacity-0 group-hover/modelrow:opacity-100 focus:opacity-100'
                            }`}
                          >
                            {pinned ? <PinOff className="size-3" /> : <Pin className="size-3" />}
                          </button>
                        </div>
                      );
                    })
                  )}
                </div>

                {/* ACP Account Usage Trigger + Submenu (only for ACP agents with a usage command) */}
                {acpUsageSupported && (
                  <div className="relative border-t border-border">
                    <button
                      type="button"
                      data-testid="composer-acp-usage-trigger"
                      aria-expanded={usageMenuOpen}
                      onClick={() => {
                        setProviderMenuOpen(false);
                        if (!usageMenuOpen && modelPopoverRef.current) {
                          const rect = modelPopoverRef.current.getBoundingClientRect();
                          const container =
                            modelPopoverRef.current.closest('[data-testid="chat-stream"]') ||
                            modelPopoverRef.current.closest('section');
                          const containerLeft = container ? container.getBoundingClientRect().left : 0;
                          setUsageSubmenuSide(rect.left - containerLeft >= 304 ? 'side' : 'inline');
                        }
                        setUsageMenuOpen((v) => !v);
                      }}
                      className={`flex w-full items-center justify-between px-3.5 py-2 text-left transition-colors hover:bg-menu-hover ${
                        usageMenuOpen ? 'bg-menu-hover/70' : ''
                      }`}
                    >
                      <span className="flex min-w-0 items-center gap-2 text-ui-sm font-medium text-foreground">
                        <Gauge className="size-4 shrink-0 text-foreground-subtle" />
                        <span className="truncate">{formatMsg(locale, 'composer.acp.viewUsage')}</span>
                      </span>
                      <ChevronRight
                        className={`size-4 shrink-0 text-foreground-subtlest transition-transform duration-150 ${
                          usageMenuOpen && usageSubmenuSide === 'inline' ? 'rotate-90' : ''
                        }`}
                      />
                    </button>

                    {usageMenuOpen && usageSubmenuSide === 'side' && (
                      <div
                        data-testid="composer-acp-usage-submenu"
                        className="nex-submenu-left absolute bottom-0 right-full z-50 mr-1.5 w-72 overflow-hidden rounded-xl border border-border bg-popover shadow-xl"
                      >
                        <ACPUsagePanel
                          locale={locale}
                          usage={activeAcpConfig?.usage}
                          account={activeAcpConfig?.probe?.account || activeAcpConfig?.usage?.account}
                          plan={activeAcpConfig?.probe?.plan || activeAcpConfig?.usage?.plan}
                          loading={activeAcpUsageLoading}
                          error={activeAcpUsageError}
                          offline={isRunnerOffline}
                          onRefresh={triggerActiveAcpUsageRefresh}
                        />
                      </div>
                    )}
                  </div>
                )}

                {/* Nex Effort Slider (strictly ordered per-model levels; hidden/disabled for non-reasoning models) */}
                {effortSupported ? (
                  <div className="border-t border-border px-3.5 py-3">
                    <div className="mb-2 flex items-center justify-between">
                      <div className="flex items-center gap-2">
                        <span className="text-ui-xs text-foreground-subtlest">
                          {formatMsg(locale, 'chat.toolbar.thoughtLevel')}
                        </span>
                        <RollingLabel
                          text={effortDisplayLabel}
                          className="text-ui-sm font-medium text-foreground"
                        />
                      </div>
                      <kbd className="rounded bg-secondary px-1.5 py-0.5 font-mono text-[10px] text-foreground-subtle">
                        ^ T
                      </kbd>
                    </div>

                    <div className="composer-thought-slider relative h-8 w-full rounded-full">
                      <div aria-hidden="true" className="pointer-events-none absolute inset-0">
                        {/* Track + Dynamic Fill */}
                        <div
                          data-testid="composer-thought-track"
                          data-progress={sliderFilled ? sliderProgress : 0}
                          className="absolute inset-x-0 top-1 h-6 overflow-hidden rounded-full bg-foreground/10"
                        >
                          <div className="absolute inset-0 rounded-full border border-foreground/10" />
                          <div
                            className="composer-thought-slider-fill absolute inset-y-0 left-0 overflow-hidden rounded-full"
                            data-max={isMaxEffort}
                            data-highspeed={isHighspeed}
                            style={{
                              width: sliderFilled
                                ? `calc(14px + (100% - 28px) * ${sliderProgress / 100})`
                                : 0,
                            }}
                          >
                            {isMaxEffort && (
                              <div
                                data-testid="composer-thought-bubbles"
                                className="composer-thought-bubbles absolute inset-0"
                              >
                                {(isHighspeed ? HIGHSPEED_BUBBLES : EFFORT_BUBBLES).map((bubble, idx) => (
                                  <span
                                    key={idx}
                                    className="composer-thought-bubble absolute inset-x-0"
                                    style={{
                                      top: bubble.top,
                                      animationDuration: `${bubble.duration}s`,
                                      animationDelay: `${bubble.delay}s`,
                                    }}
                                  >
                                    <span
                                      className="block rounded-full bg-white"
                                      style={{ width: bubble.size, height: bubble.size }}
                                    />
                                  </span>
                                ))}
                              </div>
                            )}
                          </div>
                        </div>

                        {/* Discrete Stop Dots */}
                        <div className="absolute inset-x-3.5 inset-y-0 flex items-center justify-between">
                          {effortLevels.map((lvl, idx) => (
                            <span
                              key={lvl.value || 'off'}
                              data-composer-thought-stop
                              data-filled={sliderFilled && idx <= currentEffortIdx}
                              data-hovered={hoveredStop === (lvl.value || 'off')}
                              className="composer-thought-slider-stop size-1 shrink-0 rounded-full"
                            />
                          ))}
                        </div>

                        {/* White Circular Thumb */}
                        <div
                          className="composer-thought-slider-thumb absolute top-0.5 size-7 rounded-full shadow-sm"
                          style={{ left: `calc((100% - 28px) * ${sliderProgress / 100})` }}
                        />
                      </div>

                      <input
                        type="range"
                        min={0}
                        max={Math.max(0, effortLevels.length - 1)}
                        step={1}
                        value={currentEffortIdx}
                        aria-label={formatMsg(locale, 'chat.toolbar.thoughtLevel')}
                        aria-valuetext={effortDisplayLabel}
                        data-testid="composer-thought-slider"
                        className="composer-thought-range absolute inset-0 m-0 h-8 w-full cursor-pointer appearance-none bg-transparent outline-none"
                        onPointerLeave={() => setHoveredStop(null)}
                        onPointerMove={(event) => {
                          const rect = event.currentTarget.getBoundingClientRect();
                          const trackWidth = Math.max(1, rect.width - 28);
                          const maxIdx = Math.max(1, effortLevels.length - 1);
                          const idx = Math.max(
                            0,
                            Math.min(maxIdx, Math.round(((event.clientX - rect.left - 14) / trackWidth) * maxIdx)),
                          );
                          const level = effortLevels[idx];
                          const center = rect.left + 14 + (trackWidth * idx) / maxIdx;
                          setHoveredStop(
                            event.pointerType !== 'touch' && level && Math.abs(event.clientX - center) <= 12
                              ? level.value || 'off'
                              : null,
                          );
                        }}
                        onChange={(e) => selectEffortByIndex(Number(e.target.value))}
                      />
                    </div>
                  </div>
                ) : (
                  <div
                    data-testid="composer-thought-unsupported"
                    className="border-t border-border px-3.5 py-2.5 text-ui-xs text-foreground-subtlest"
                  >
                    {formatMsg(locale, 'chat.thought.unsupported')}
                  </div>
                )}
              </div>
            </div>
          )}
        </div>

        {/* Automated-test compatible hidden selects (synced with the visual triggers) */}
        <select
          data-testid="model-select"
          aria-label={formatMsg(locale, 'chat.model')}
          value={selectedProviderId && selectedModelId ? `${selectedProviderId}::${selectedModelId}` : ''}
          onChange={(e) => {
            const [pid, mid] = e.target.value.split('::');
            if (pid && mid) setSelectedModel(pid, mid);
          }}
          className="sr-only"
        >
          {models.map((m) => (
            <option key={`${m.provider_id}::${m.id}`} value={`${m.provider_id}::${m.id}`}>
              {m.provider_id}/{m.id}
            </option>
          ))}
        </select>

        <div className="ml-0.5 flex items-center gap-1">
          {expanded && (
            <span
              data-testid="composer-expanded-hint"
              className="mr-1 hidden shrink-0 whitespace-nowrap text-ui-xs text-foreground-subtlest sm:inline"
            >
              {formatMsg(locale, 'chat.expandedComposerHint')}
            </span>
          )}
          <VoiceInputButton
            onTranscript={(text, autoSend) => {
              const trimmed = text.trim();
              if (!trimmed) return;
              const next = composerText.trim()
                ? `${composerText.trimEnd()} ${trimmed}`
                : trimmed;
              if (autoSend && !isRunning && hasValidModel && !isRunnerOffline) {
                setComposerText(next);
                window.setTimeout(() => {
                  sendPromptOrSteer(next, 'follow_up');
                  if (expandedRef.current) setExpanded(false);
                }, 0);
              } else {
                setComposerText(next);
                setCursorPos(next.length);
                textareaRef.current?.focus();
              }
            }}
          />
          {isRunning && (
            <button
              type="button"
              data-testid="abort-btn"
              onClick={abortActiveSession}
              title={formatMsg(locale, 'chat.stop')}
              className="flex size-7 shrink-0 items-center justify-center rounded-full bg-foreground text-background transition-transform hover:opacity-90 active:scale-95"
            >
              <Square className="size-3.5" />
            </button>
          )}
          {(!isRunning || Boolean(composerText.trim()) || composerAttachments.length > 0) && (
            <>
              {isRunning && canSend && (
                <button
                  type="button"
                  data-testid="steer-now-btn"
                  onClick={() => sendFromComposer('steer')}
                  title={formatMsg(locale, 'chat.steerImmediatelyAltEnter')}
                  className="flex h-7 shrink-0 items-center gap-1 rounded-full border border-amber-500/35 bg-amber-500/10 px-2 text-ui-xs font-medium text-amber-600 transition-colors hover:bg-amber-500/20 dark:text-amber-400"
                >
                  <Zap className="size-3" />
                  <span>{formatMsg(locale, 'chat.steer2')}</span>
                </button>
              )}
              <button
                type="button"
                data-testid="send-btn"
                disabled={!canSend}
                onClick={() => sendFromComposer('follow_up')}
                title={
                  isRunnerOffline
                    ? formatMsg(locale, 'chat.runnerOfflineDesc')
                    : !hasValidModel
                      ? formatMsg(locale, 'chat.model.missingTooltip')
                      : isRunning
                        ? formatMsg(locale, 'chat.queueFollowUpRunsAfter')
                        : formatMsg(locale, 'chat.send')
                }
                className="flex size-7 shrink-0 items-center justify-center rounded-full bg-primary text-primary-foreground shadow-2xs transition-all hover:opacity-90 active:scale-95 disabled:bg-foreground/15 disabled:text-foreground-subtlest"
              >
                <ArrowUp className="size-4" />
              </button>
            </>
          )}
        </div>
      </div>
    </div>
  );

  const dropProps = {
    onDragOver: (e: React.DragEvent) => {
      if (Array.from(e.dataTransfer.types).includes('Files')) {
        e.preventDefault();
        setIsDraggingImage(true);
      }
    },
    onDragLeave: () => setIsDraggingImage(false),
    onDrop: (e: React.DragEvent) => {
      setIsDraggingImage(false);
      const dt = e.dataTransfer;
      const fileRecords = extractDataTransferFileRecords(dt);
      if (fileRecords.length > 0) {
        e.preventDefault();
        const uriList = safeGetTransferData(dt, 'text/uri-list');
        const plainText = safeGetTransferData(dt, 'text/plain');
        void processDataTransferFiles({
          fileRecords,
          uriList,
          plainText,
          source: 'drop',
        });
      }
    },
  };

  const followUpQueueStrip = activeFollowUps.length > 0 && activeSessionId ? (
    <div
      data-testid="followup-queue"
      className="mb-2 space-y-1 rounded-xl border border-border/80 bg-surface/70 p-2"
    >
      <div className="flex items-center justify-between px-1 text-[11px] font-medium text-foreground-subtlest">
        <span>
          {formatMsg(locale, 'chat.queuedFollowUpsRunsAfter', { length: activeFollowUps.length })}
        </span>
      </div>
      {activeFollowUps.map((qItem, idx) => (
        <div
          key={qItem.id}
          className="flex items-center gap-2 rounded-lg border border-border/60 bg-card px-2.5 py-1.5 text-ui-xs"
        >
          <span className="shrink-0 font-mono text-[10px] text-foreground-subtlest">#{idx + 1}</span>
          {qItem.attachments && qItem.attachments.length > 0 && (
            <div className="flex shrink-0 items-center gap-1" data-testid={`followup-attachments-${idx}`}>
              {qItem.attachments.map((att) => (
                <img
                  key={att.id}
                  src={att.previewUrl || `data:${att.mimeType};base64,${att.dataB64}`}
                  alt={att.name}
                  title={att.name}
                  className="size-5 rounded border border-border/70 object-cover"
                />
              ))}
            </div>
          )}
          {qItem.files && qItem.files.length > 0 && (
            <div className="flex shrink-0 items-center gap-1" data-testid={`followup-files-${idx}`}>
              {qItem.files.map((f) => (
                <span
                  key={f.id}
                  title={f.absPath || f.relPath || f.name}
                  className="inline-flex max-w-[110px] items-center gap-1 rounded border border-border/70 bg-surface px-1.5 py-0.5 text-[10px] text-foreground-subtle"
                >
                  <FileText className="size-3 shrink-0" />
                  <span className="truncate">{f.name}</span>
                </span>
              ))}
            </div>
          )}
          <span className="min-w-0 flex-1 truncate text-foreground">
            {qItem.text ||
              (qItem.attachments && qItem.attachments.length > 0
                ? formatMsg(locale, 'chat.queuedImagesCount', { count: qItem.attachments.length })
                : qItem.files && qItem.files.length > 0
                  ? formatMsg(locale, 'chat.queuedFilesCount', { count: qItem.files.length })
                  : '')}
          </span>
          <button
            type="button"
            data-testid={`followup-edit-${idx}`}
            onClick={() => {
              removeFollowUp(activeSessionId, qItem.id);
              const existing = composerText.trim();
              setComposerText(
                qItem.text ? (existing ? `${qItem.text}\n${existing}` : qItem.text) : existing,
              );
              if (qItem.attachments && qItem.attachments.length > 0) {
                for (const att of qItem.attachments) {
                  addComposerAttachment(att);
                }
              }
              if (qItem.files && qItem.files.length > 0) {
                for (const f of qItem.files) {
                  addComposerFileAttachment(f, activeSessionId);
                }
              }
              window.requestAnimationFrame(() => textareaRef.current?.focus());
            }}
            title={formatMsg(locale, 'chat.recallQueuedToEdit')}
            className="inline-flex shrink-0 items-center gap-0.5 rounded px-1.5 py-0.5 text-[11px] text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
          >
            <Pencil className="size-3" />
            <span>{formatMsg(locale, 'common.edit')}</span>
          </button>
          <button
            type="button"
            data-testid={`followup-steer-${idx}`}
            disabled={isRunnerOffline}
            onClick={() => promoteFollowUpToSteer(activeSessionId, qItem.id)}
            title={formatMsg(locale, 'chat.interruptSteerNow')}
            className="inline-flex shrink-0 items-center gap-0.5 rounded px-1.5 py-0.5 text-[11px] font-medium text-amber-600 transition-colors hover:bg-amber-500/15 disabled:opacity-40 dark:text-amber-400"
          >
            <Zap className="size-3" />
            <span>{formatMsg(locale, 'chat.steer3')}</span>
          </button>
          <button
            type="button"
            data-testid={`followup-remove-${idx}`}
            onClick={() => removeFollowUp(activeSessionId, qItem.id)}
            aria-label={formatMsg(locale, 'chat.removeQueuedFollowUp')}
            className="flex size-5 shrink-0 items-center justify-center rounded text-foreground-subtlest transition-colors hover:bg-hover hover:text-destructive"
          >
            <X className="size-3" />
          </button>
        </div>
      ))}
    </div>
  ) : null;

  const cardClass = `group/composer relative rounded-2xl border bg-input px-4 transition-all focus-within:border-border-hover focus-within:shadow-[0_2px_12px_rgba(15,23,42,0.08)] dark:focus-within:shadow-[0_4px_18px_rgba(0,0,0,0.42)] composer-shadow ${
    isDraggingImage ? 'border-accent ring-2 ring-accent/25' : 'border-border'
  } ${isDraft ? 'py-3' : 'pb-2.5 pt-3'}`;

  const cardChrome = (
    <>
      {!expanded && (
        <div
          role="separator"
          aria-orientation="horizontal"
          aria-label={formatMsg(locale, 'chat.dragToResizeComposer')}
          title={formatMsg(locale, 'chat.dragToResizeComposer')}
          data-testid="composer-resize-handle"
          onPointerDown={startComposerResize}
          onDoubleClick={() => {
            manualHeightRef.current = null;
            setManualHeight(null);
            persistComposerHeight(null);
          }}
          className="group/handle absolute -top-2 left-0 right-0 z-20 flex h-3 cursor-row-resize touch-none items-center justify-center"
        >
          <span className="h-1 w-10 rounded-full bg-border opacity-0 transition-opacity group-hover/composer:opacity-100 group-hover/handle:opacity-100" />
        </div>
      )}
      <button
        type="button"
        data-testid="composer-expand-btn"
        aria-label={formatMsg(locale, expanded ? 'chat.collapseComposer' : 'chat.expandComposer')}
        aria-expanded={expanded}
        title={formatMsg(locale, expanded ? 'chat.collapseComposer' : 'chat.expandComposer')}
        onClick={toggleExpanded}
        className="absolute right-2 top-2 z-20 flex size-6 items-center justify-center rounded-md text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
      >
        {expanded ? <Minimize2 className="size-3.5" /> : <Maximize2 className="size-3.5" />}
      </button>
    </>
  );

  const card = (
    <div {...dropProps} className={cardClass}>
      {autocompletePopover}
      {followUpQueueStrip}
      {textarea}
      {toolbar}
      {cardChrome}
    </div>
  );

  const draftWorktreeMode = useNexStore((s) => s.draftWorktreeMode);
  const activeRunnerTint = activeRunner
    ? getRunnerTint(activeRunner.id, activeRunner.status, runnerBadgeStyle, activeRunner.color)
    : null;

  if (isDraft) {
    return (
      <div ref={rootRef} className="nex-bottom-dock relative z-30 mx-auto w-full max-w-4xl">
        {offlineRunnerBanner}
        {incompatibleRunnerBanner}
        <div
          className={`w-full rounded-2xl p-1.5 transition-colors ${
            draftWorktreeMode === 'worktree'
              ? 'bg-violet-500/[0.06] ring-1 ring-violet-500/20 dark:bg-violet-400/[0.08] dark:ring-violet-400/25'
              : 'bg-black/[0.035] dark:bg-white/[0.04]'
          }`}
        >
          <div className="relative flex flex-wrap items-center gap-x-2 gap-y-1.5 px-2.5 py-1.5">
            <button
              type="button"
              data-testid="project-select-btn"
              onClick={() => setOpenMenu((m) => (m === 'runner' ? null : 'runner'))}
              title={displayWorkspacePath || projectLabel}
              className="flex min-w-0 items-center gap-1.5 rounded-full px-2 py-0.5 text-ui-sm text-foreground transition-colors hover:bg-hover"
            >
              <Folder className="size-3.5 shrink-0 text-accent/80" />
              {showRunnerPrefixInProject && activeRunner && activeRunnerTint ? (
                <span className="flex min-w-0 items-center gap-1.5">
                  <span
                    className={`inline-flex shrink-0 items-center rounded px-1.5 py-px text-[11px] font-medium leading-tight ${activeRunnerTint.badge}`}
                  >
                    {activeRunner.name}
                  </span>
                  <span className="max-w-[200px] truncate font-medium text-foreground">
                    {projectFolderLabel}
                  </span>
                </span>
              ) : (
                <span className="max-w-[260px] truncate font-medium">{projectLabel}</span>
              )}
              <ChevronDown
                className={`size-3.5 shrink-0 text-foreground-subtle transition-transform duration-150 ${
                  openMenu === 'runner' ? 'rotate-180' : ''
                }`}
              />
            </button>

            {openMenu === 'runner' && (
              <div
                data-testid="composer-project-menu"
                className="nex-popover-up absolute bottom-9 left-1.5 z-50 flex w-80 max-w-[calc(100vw-2rem)] flex-col overflow-hidden rounded-xl border border-border bg-popover shadow-lg"
              >
                {/* Search Projects */}
                <div className="flex items-center gap-2 border-b border-border px-3 py-2">
                  <Search className="size-3.5 shrink-0 text-foreground-subtlest" />
                  <input
                    value={projectSearch}
                    onChange={(e) => setProjectSearch(e.target.value)}
                    placeholder={formatMsg(locale, 'dirBrowser.searchProjects')}
                    className="min-w-0 flex-1 bg-transparent text-ui-sm text-foreground enabled:placeholder:text-nex-helper"
                  />
                  {projectSearch && (
                    <button
                      type="button"
                      onClick={() => setProjectSearch('')}
                      className="text-foreground-subtlest hover:text-foreground"
                    >
                      <X className="size-3.5" />
                    </button>
                  )}
                </div>

                {/* Known & Recent Projects */}
                <div className="max-h-56 overflow-y-auto p-1">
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
                      const active =
                        proj.runnerId === selectedRunnerId && proj.path === selectedWorkspacePath;
                      const projRunner = runnerById.get(proj.runnerId);
                      const projTint = getRunnerTint(proj.runnerId, projRunner?.status, runnerBadgeStyle, projRunner?.color);
                      return (
                        <button
                          key={proj.key}
                          type="button"
                          onClick={() => {
                            setSelectedRunner(proj.runnerId, proj.path);
                            setProjectSearch('');
                            setOpenMenu(null);
                          }}
                          className={`flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-ui-sm transition-colors hover:bg-menu-hover ${
                            active ? 'bg-accent-soft/70' : ''
                          }`}
                        >
                          <Folder className="size-3.5 shrink-0 text-foreground-subtle" />
                          <span className="min-w-0 flex-1">
                            <span className="flex items-center gap-1.5">
                              <span className="truncate font-medium text-foreground">{proj.folderName}</span>
                              {proj.runnerName && !hideLocalRunnerLabel(runners, proj.runnerId) && (
                                <span className={`shrink-0 rounded px-1.5 py-px text-[10px] font-medium leading-tight ${projTint.badge}`}>
                                  {proj.runnerName}
                                </span>
                              )}
                            </span>
                            <span className="block truncate font-mono text-ui-xs text-nex-helper">
                              {proj.path}
                            </span>
                          </span>
                          {active && <Check className="size-3.5 shrink-0 text-accent" />}
                        </button>
                      );
                    })
                  )}
                </div>

                {/* Browse & Choose Folder Action (replaces manual path input!) */}
                <div className="border-t border-border p-1">
                  <button
                    type="button"
                    data-testid="choose-folder-btn"
                    disabled={runners.length === 0}
                    onClick={() => {
                      setOpenMenu(null);
                      setDirBrowserOpen(true);
                    }}
                    className="flex h-8 w-full items-center gap-2 rounded-lg px-2.5 text-left text-ui-sm font-medium text-foreground transition-colors hover:bg-menu-hover disabled:opacity-40"
                  >
                    <FolderPlus className="size-4 shrink-0 text-foreground-subtle" />
                    <span>{formatMsg(locale, 'dirBrowser.chooseFolder')}</span>
                  </button>
                </div>
              </div>
            )}

            <select
              data-testid="runner-select"
              aria-label={formatMsg(locale, 'chat.runner')}
              value={selectedRunnerId}
              onChange={(e) => setSelectedRunner(e.target.value)}
              className="sr-only"
            >
              {runners.length === 0 && <option value="">{formatMsg(locale, 'chat.noRunner')}</option>}
              {runners.map((r) => (
                <option key={r.id} value={r.id}>
                  {r.name}
                </option>
              ))}
            </select>
            <WorktreeDraftBar />
          </div>

          <div className="px-1">
            <div {...dropProps} className={cardClass}>
              {autocompletePopover}
              {textarea}
              {toolbar}
              {cardChrome}
            </div>
          </div>
        </div>

        <DirectoryBrowserModal
          open={dirBrowserOpen}
          initialRunnerId={selectedRunnerId || runners[0]?.id}
          initialPath={selectedWorkspacePath}
          onSelect={(rid, pickedPath) => {
            setSelectedRunner(rid, pickedPath);
            setDirBrowserOpen(false);
          }}
          onClose={() => setDirBrowserOpen(false)}
        />
      </div>
    );
  }

  return (
    <div ref={rootRef} className="nex-bottom-dock mx-auto w-full max-w-4xl">
      {offlineRunnerBanner}
      {incompatibleRunnerBanner}
      {card}
    </div>
  );
}

function formatCompactTokenCount(tokens?: number): string {
  if (!tokens || tokens <= 0) return '';
  if (tokens >= 1000) {
    return `${(tokens / 1000).toFixed(tokens >= 10000 ? 0 : 1)}K`;
  }
  return String(tokens);
}

function StreamErrorBanner({
  error,
  locale,
}: {
  error: string;
  locale: LocaleCode;
}) {
  const [dismissedFor, setDismissedFor] = useState<string | null>(null);
  const [detailsOpen, setDetailsOpen] = useState(false);
  const [copied, setCopied] = useState(false);

  if (!error || dismissedFor === error) return null;

  const firstLine = error.replace(/\s+/g, ' ').trim();
  const handleCopy = () => {
    void navigator.clipboard?.writeText(error);
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1500);
  };

  return (
    <div
      data-testid="stream-error-banner"
      className="rounded-2xl border border-border bg-surface/75 px-3.5 py-2.5 text-ui-sm text-foreground shadow-xs"
    >
      <div className="flex flex-wrap items-center gap-2">
        <Info className="size-4 shrink-0 text-foreground-subtle" />
        <div
          className="min-w-0 flex-1 truncate text-ui-sm text-foreground"
          title={firstLine}
        >
          {firstLine}
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          <button
            type="button"
            data-testid="stream-error-details-btn"
            onClick={() => setDetailsOpen((v) => !v)}
            className="h-7 rounded-lg border border-border bg-background/60 px-2.5 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover"
          >
            {formatMsg(locale, detailsOpen ? 'chat.streamError.hideDetails' : 'chat.streamError.showDetails')}
          </button>
          <button
            type="button"
            data-testid="stream-error-copy-btn"
            onClick={handleCopy}
            className="inline-flex h-7 items-center gap-1 rounded-lg border border-border bg-background/60 px-2.5 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover"
          >
            {copied ? <Check className="size-3.5 text-emerald-500" /> : <Copy className="size-3.5 text-foreground-subtle" />}
            <span>{formatMsg(locale, copied ? 'chat.streamError.copied' : 'chat.streamError.copy')}</span>
          </button>
          <button
            type="button"
            data-testid="stream-error-dismiss-btn"
            onClick={() => setDismissedFor(error)}
            aria-label={formatMsg(locale, 'chat.streamError.dismiss')}
            title={formatMsg(locale, 'chat.streamError.dismiss')}
            className="flex size-7 items-center justify-center rounded-lg border border-border bg-background/60 text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
          >
            <X className="size-3.5" />
          </button>
        </div>
      </div>
      {detailsOpen && (
        <pre
          data-testid="stream-error-details"
          className="mt-2.5 max-h-48 overflow-auto whitespace-pre-wrap break-all rounded-xl border border-border/80 bg-background/70 p-2.5 font-mono text-ui-xs text-foreground-subtle"
        >
          {error}
        </pre>
      )}
    </div>
  );
}

function CompactionDivider({
  item,
  locale,
}: {
  item: ChatTurnItem;
  locale: LocaleCode;
}) {
  const [summaryOpen, setSummaryOpen] = useState(false);
  const c = item.compaction || { status: 'completed' as const };
  const hasSummary = Boolean(c.summary && c.status === 'completed');
  const beforeStr = formatCompactTokenCount(c.beforeTokens);
  const afterStr = formatCompactTokenCount(c.afterTokens);
  const deltaText = beforeStr && afterStr ? `(${beforeStr} → ${afterStr})` : '';

  const label =
    c.status === 'compacting'
      ? formatMsg(locale, 'chat.compaction.compacting')
      : c.status === 'skipped'
        ? formatMsg(locale, 'chat.compaction.alreadyCompact')
        : c.status === 'failed'
          ? formatMsg(locale, 'chat.compaction.failed')
          : formatMsg(locale, 'chat.compaction.compacted');

  return (
    <div data-testid="compaction-divider" data-status={c.status} className="w-full py-1">
      <div className="flex items-center gap-3">
        <div className="h-px flex-1 bg-border/80" />
        {hasSummary ? (
          <button
            type="button"
            data-testid="compaction-toggle-summary"
            onClick={() => setSummaryOpen((v) => !v)}
            className="inline-flex cursor-pointer items-center gap-1.5 rounded-full border border-border bg-surface px-3 py-1 text-ui-xs text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
          >
            <Check className="size-3.5 text-success" />
            <span>{label}</span>
            {deltaText && <span className="tabular-nums text-foreground-subtlest">{deltaText}</span>}
            <ChevronDown
              className={`size-3.5 text-foreground-subtlest transition-transform ${summaryOpen ? 'rotate-180' : ''}`}
            />
          </button>
        ) : (
          <div
            className={`inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-ui-xs ${
              c.status === 'failed'
                ? 'border-destructive/30 bg-destructive/10 text-destructive'
                : 'border-border bg-surface text-foreground-subtle'
            }`}
          >
            {c.status === 'compacting' ? (
              <LoaderCircle className="size-3.5 animate-spin text-foreground-subtle" />
            ) : c.status === 'failed' ? (
              <AlertTriangle className="size-3.5 text-destructive" />
            ) : (
              <Check className="size-3.5 text-foreground-subtle" />
            )}
            <span>{label}</span>
            {deltaText && <span className="tabular-nums text-foreground-subtlest">{deltaText}</span>}
          </div>
        )}
        <div className="h-px flex-1 bg-border/80" />
      </div>
      {c.status === 'failed' && c.error && (
        <div className="mt-1.5 text-center font-mono text-ui-xs text-destructive/90">{c.error}</div>
      )}
      {summaryOpen && c.summary && (
        <div
          data-testid="compaction-summary-panel"
          className="mt-2 rounded-xl border border-border bg-surface/60 px-3.5 py-2.5 text-ui-sm text-foreground-subtle"
        >
          <MarkdownRenderer content={c.summary} />
        </div>
      )}
    </div>
  );
}

function PluginStatusDivider({ item, locale }: { item: ChatTurnItem; locale: LocaleCode }) {
  if (item.externalContext) {
    const ext = item.externalContext;
    return (
      <div data-testid="external-context-sync-card" className="my-2 w-full">
        <div className="rounded-xl border border-border/80 bg-surface/70 px-3.5 py-2 text-ui-xs text-foreground-subtle">
          <div className="mb-1 flex items-center justify-between gap-2 text-foreground-subtlest">
            <span className="font-medium">
              {formatMsg(locale, 'chat.externalContextSync', { sender: ext.sender })}
            </span>
            {ext.sourcePluginId && (
              <span className="font-mono text-[10px] opacity-80">{ext.sourcePluginId}</span>
            )}
          </div>
          <p className="whitespace-pre-wrap break-words text-ui-xs leading-relaxed text-foreground-subtle">
            {ext.text}
          </p>
        </div>
      </div>
    );
  }
  const ps = item.pluginStatus;
  if (!ps) return null;
  const isError = /error|fail/i.test(ps.badge);
  return (
    <div data-testid="plugin-status-divider" className="my-2 w-full">
      <div className="flex items-center gap-3">
        <div className="h-px flex-1 bg-border/80" />
        <div
          className={`inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-ui-xs ${
            isError
              ? 'border-destructive/30 bg-destructive/10 text-destructive'
              : 'border-border bg-surface text-foreground-subtle'
          }`}
        >
          <span className="font-mono text-foreground-subtlest">{ps.key}:</span>
          <span className="font-medium text-foreground">{ps.badge}</span>
        </div>
        <div className="h-px flex-1 bg-border/80" />
      </div>
    </div>
  );
}

function BackgroundNoticeDivider({
  item,
  locale,
}: {
  item: ChatTurnItem;
  locale: LocaleCode;
}) {
  const [detailsOpen, setDetailsOpen] = useState(false);
  const bg = item.backgroundNotice;
  if (!bg) return null;

  const isFailed =
    /fail|error/i.test(bg.status) || (bg.kind === 'command' && typeof bg.exitCode === 'number' && bg.exitCode !== 0);
  const label =
    bg.kind === 'command'
      ? isFailed
        ? formatMsg(locale, 'chat.background.commandFailed', { code: bg.exitCode ?? 1 })
        : formatMsg(locale, 'chat.background.commandCompleted')
      : isFailed
        ? formatMsg(locale, 'chat.background.subagentFailed')
        : formatMsg(locale, 'chat.background.subagentCompleted');

  const previewSubject = bg.command ? truncateText(bg.command.replace(/\s+/g, ' '), 42) : bg.taskId;
  const hasDetails = Boolean(bg.command || bg.output);
  const icon = isFailed ? (
    <AlertCircle className="size-3.5 shrink-0 text-destructive" />
  ) : bg.kind === 'command' ? (
    <SquareTerminal className="size-3.5 shrink-0 text-success" />
  ) : (
    <Check className="size-3.5 shrink-0 text-success" />
  );
  const toneClass = isFailed
    ? 'border-destructive/30 bg-destructive/8 text-foreground'
    : 'border-border bg-surface text-foreground-subtle';

  return (
    <div
      data-testid="background-notice-divider"
      data-kind={bg.kind}
      data-task-id={bg.taskId}
      className="my-1.5 w-full"
    >
      <div className="flex items-center gap-3">
        <div className="h-px flex-1 bg-border/80" />
        {hasDetails ? (
          <button
            type="button"
            data-testid="background-notice-toggle"
            onClick={() => setDetailsOpen((v) => !v)}
            className={`inline-flex max-w-[85%] cursor-pointer items-center gap-1.5 rounded-full border px-3 py-1 text-ui-xs transition-colors hover:bg-hover hover:text-foreground ${toneClass}`}
          >
            {icon}
            <span className="shrink-0">{label}</span>
            {previewSubject && (
              <span className="min-w-0 truncate font-mono text-nex-helper">{previewSubject}</span>
            )}
            <ChevronDown
              className={`size-3.5 shrink-0 text-foreground-subtlest transition-transform ${detailsOpen ? 'rotate-180' : ''}`}
            />
          </button>
        ) : (
          <div className={`inline-flex max-w-[85%] items-center gap-1.5 rounded-full border px-3 py-1 text-ui-xs ${toneClass}`}>
            {icon}
            <span className="shrink-0">{label}</span>
            {previewSubject && (
              <span className="min-w-0 truncate font-mono text-nex-helper">{previewSubject}</span>
            )}
          </div>
        )}
        <div className="h-px flex-1 bg-border/80" />
      </div>
      {detailsOpen && hasDetails && (
        <div
          data-testid="background-notice-details"
          className="mt-2 space-y-1.5 rounded-xl border border-border bg-surface/60 px-3.5 py-2.5 font-mono text-ui-xs text-foreground-subtle"
        >
          {bg.command && (
            <div className="truncate text-foreground">
              <span className="text-foreground-subtlest">$ </span>
              {bg.command}
            </div>
          )}
          {bg.output && (
            <pre className="max-h-60 overflow-auto whitespace-pre-wrap break-words text-foreground-subtle">
              {bg.output}
            </pre>
          )}
        </div>
      )}
    </div>
  );
}

function GoalDivider({
  item,
  locale,
}: {
  item: ChatTurnItem;
  locale: LocaleCode;
}) {
  const [detailsOpen, setDetailsOpen] = useState(false);
  const g = item.goalDivider;
  if (!g) return null;

  const round = g.round ?? 1;
  const maxRounds = g.maxRounds ?? 8;
  const missingCount = g.missingItems?.length ?? 0;
  const hasDetails = Boolean(g.verdict || missingCount > 0 || g.nextStep || g.error);

  let label: string;
  let icon = <Target className="size-3.5 text-foreground-subtle" />;
  let toneClass = 'border-border bg-surface text-foreground-subtle';

  switch (g.phase) {
    case 'round_start':
      label = formatMsg(locale, 'chat.goal.roundStarted', { round });
      break;
    case 'verifying':
      label = `${formatMsg(locale, 'chat.goal.roundLabel', { round })} · ${formatMsg(locale, 'chat.goal.verifying')}`;
      icon = <LoaderCircle className="size-3.5 animate-spin text-primary" />;
      toneClass = 'border-primary/30 bg-primary/8 text-foreground';
      break;
    case 'round_verified':
      if (g.achieved) {
        label = `${formatMsg(locale, 'chat.goal.roundLabel', { round })} · ${formatMsg(locale, 'chat.goal.achieved')}`;
        icon = <Check className="size-3.5 text-success" />;
        toneClass = 'border-success/30 bg-success/8 text-foreground';
      } else {
        const notMet =
          missingCount > 0
            ? formatMsg(locale, 'chat.goal.notYetMet', { count: missingCount })
            : formatMsg(locale, 'chat.goal.notYetMetPlain');
        label = `${formatMsg(locale, 'chat.goal.roundLabel', { round })} · ${notMet}`;
        icon = <RotateCcw className="size-3.5 text-amber-500" />;
        toneClass = 'border-amber-500/30 bg-amber-500/8 text-foreground';
      }
      break;
    case 'completed':
      label = `${formatMsg(locale, 'chat.goal.roundLabel', { round })} · ${formatMsg(locale, 'chat.goal.achieved')}`;
      icon = <Check className="size-3.5 text-success" />;
      toneClass = 'border-success/35 bg-success/10 text-foreground';
      break;
    case 'max_rounds':
      label = formatMsg(locale, 'chat.goal.maxRounds', { max: maxRounds });
      icon = <AlertTriangle className="size-3.5 text-amber-500" />;
      toneClass = 'border-amber-500/30 bg-amber-500/10 text-foreground';
      break;
    case 'blocked':
      label = formatMsg(locale, 'chat.goal.blocked');
      icon = <AlertTriangle className="size-3.5 text-amber-500" />;
      toneClass = 'border-amber-500/30 bg-amber-500/10 text-foreground';
      break;
    case 'aborted':
      label = formatMsg(locale, 'chat.goal.aborted');
      icon = <AlertTriangle className="size-3.5 text-amber-500" />;
      toneClass = 'border-amber-500/30 bg-amber-500/10 text-foreground';
      break;
    case 'failed':
      label = formatMsg(locale, 'chat.goal.failed');
      icon = <AlertCircle className="size-3.5 text-destructive" />;
      toneClass = 'border-destructive/30 bg-destructive/10 text-foreground';
      break;
    default:
      label = formatMsg(locale, 'chat.goal.roundLabel', { round, max: maxRounds });
  }

  return (
    <div data-testid="goal-divider" data-phase={g.phase} data-round={round} className="w-full py-1">
      <div className="flex items-center gap-3">
        <div className="h-px flex-1 bg-border/80" />
        {hasDetails ? (
          <button
            type="button"
            data-testid="goal-toggle-details"
            onClick={() => setDetailsOpen((v) => !v)}
            className={`inline-flex cursor-pointer items-center gap-1.5 rounded-full border px-3 py-1 text-ui-xs transition-colors hover:bg-hover ${toneClass}`}
          >
            {icon}
            <span>{label}</span>
            <ChevronDown
              className={`size-3.5 text-foreground-subtlest transition-transform ${detailsOpen ? 'rotate-180' : ''}`}
            />
          </button>
        ) : (
          <div className={`inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-ui-xs ${toneClass}`}>
            {icon}
            <span>{label}</span>
          </div>
        )}
        <div className="h-px flex-1 bg-border/80" />
      </div>
      {detailsOpen && hasDetails && (
        <div
          data-testid="goal-details-panel"
          className="mt-2 space-y-1.5 rounded-xl border border-border bg-surface/60 px-3.5 py-2.5 text-ui-xs text-foreground-subtle"
        >
          {g.verdict && <div className="text-foreground">{g.verdict}</div>}
          {g.error && <div className="font-mono text-destructive/90">{g.error}</div>}
          {missingCount > 0 && (
            <ul className="list-disc space-y-0.5 pl-4">
              {g.missingItems?.map((m, idx) => (
                <li key={idx}>{m}</li>
              ))}
            </ul>
          )}
          {g.nextStep && (
            <div className="text-foreground-subtlest">
              <span className="font-medium text-foreground-subtle">{formatMsg(locale, 'chat.goal.nextStep')}: </span>
              {g.nextStep}
            </div>
          )}
        </div>
      )}
    </div>
  );
}

const EMPTY_STREAM = emptyStreamState();
const INITIAL_VISIBLE_TURNS = 24;
const LOAD_MORE_TURNS_STEP = 24;

const MemoTurnItem = memo(function MemoTurnItemImpl({
  item,
  isLast,
  sessionRunning = false,
  canEdit = true,
  locale,
  registerRef,
}: {
  item: ChatTurnItem;
  isLast: boolean;
  sessionRunning?: boolean;
  canEdit?: boolean;
  locale: LocaleCode;
  registerRef: (id: string, el: HTMLDivElement | null) => void;
}) {
  const [copiedReply, setCopiedReply] = useState(false);
  const [rewindArmed, setRewindArmed] = useState(false);
  const [rewinding, setRewinding] = useState(false);
  const [rewindNotice, setRewindNotice] = useState('');
  const activeSessionId = useNexStore((s) => s.activeSessionId);
  const forkSession = useNexStore((s) => s.forkSession);
  const forkingSessionId = useNexStore((s) => s.forkingSessionId);
  const rewindSessionFiles = useNexStore((s) => s.rewindSessionFiles);
  const isForking = Boolean(activeSessionId && forkingSessionId === activeSessionId);
  const expandThinking = useNexStore((s) => s.preferences.expand_thinking);
  const showLiveProcess = useNexStore((s) => Boolean(s.preferences.show_live_process));
  const hasFileMutations = item.toolCalls.some((tc) => {
    const n = normalizeToolName(tc.name);
    return n === 'write' || n === 'edit';
  });
  const rewindBeforeSeq = item.startSeq || item.seq || 0;

  return (
    <div
      ref={(el) => registerRef(item.id, el)}
      data-nex-find-turn="true"
      style={{ contain: 'layout style' }}
      className={`flex flex-col ${
        item.role === 'user'
          ? 'items-end'
          : item.role === 'compaction' || item.role === 'goal' || item.role === 'plugin' || item.role === 'background'
            ? 'items-stretch'
            : 'items-start'
      }`}
    >
      {item.role === 'user' ? (
        <UserBubble text={item.text} images={item.images} seq={item.seq} canEdit={canEdit} />
      ) : item.role === 'compaction' ? (
        <CompactionDivider item={item} locale={locale} />
      ) : item.role === 'goal' ? (
        <GoalDivider item={item} locale={locale} />
      ) : item.role === 'plugin' ? (
        <PluginStatusDivider item={item} locale={locale} />
      ) : item.role === 'background' ? (
        <BackgroundNoticeDivider item={item} locale={locale} />
      ) : (
        <div className={`group/assistant min-w-0 w-full space-y-3 ${item.streaming ? 'nex-stream-in' : ''}`}>
          <AssistantTurnTimeline
            item={item}
            locale={locale}
            expandThinking={Boolean(expandThinking)}
            showLiveProcess={showLiveProcess}
            sessionRunning={Boolean(isLast && sessionRunning)}
          />

          <ChangeSummaryCard item={item} />

          {!item.streaming && (item.text || item.toolCalls.length > 0) && (
            <div className="flex items-center gap-1 pt-0.5 opacity-0 transition-opacity group-hover/assistant:opacity-100" data-nex-find-ignore="true">
              {item.text && (
                <button
                  type="button"
                  onClick={() => {
                    void navigator.clipboard?.writeText(item.text);
                    setCopiedReply(true);
                    window.setTimeout(() => setCopiedReply(false), 1400);
                  }}
                  className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-ui-xs text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground"
                >
                  {copiedReply ? <Check className="nex-reaction-pop size-3 text-success" /> : <Copy className="size-3" />}
                  <span>{copiedReply ? (formatMsg(locale, 'common.copied')) : formatMsg(locale, 'common.copy')}</span>
                </button>
              )}
              {activeSessionId && item.seq && item.seq > 0 && (
                <button
                  type="button"
                  data-testid={`fork-after-${item.seq}`}
                  disabled={isForking}
                  onClick={() => void forkSession(activeSessionId, { upToSeq: item.seq })}
                  className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-ui-xs text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground disabled:opacity-50"
                >
                  {isForking ? <LoaderCircle className="size-3 animate-spin" /> : <GitBranch className="size-3" />}
                  <span>{isForking ? formatMsg(locale, 'chat.forking') : formatMsg(locale, 'chat.forkHere')}</span>
                </button>
              )}
              {activeSessionId && hasFileMutations && rewindBeforeSeq > 0 && (
                <button
                  type="button"
                  data-testid={`rewind-turn-${rewindBeforeSeq}`}
                  disabled={rewinding}
                  onClick={async () => {
                    if (!rewindArmed) {
                      setRewindArmed(true);
                      window.setTimeout(() => setRewindArmed(false), 4000);
                      return;
                    }
                    setRewindArmed(false);
                    setRewinding(true);
                    const res = await rewindSessionFiles(activeSessionId, rewindBeforeSeq);
                    setRewinding(false);
                    if (res) {
                      const restoredCount = (res.restored_files?.length || 0) + (res.deleted_files?.length || 0);
                      setRewindNotice(
                        restoredCount > 0
                          ? formatMsg(locale, 'chat.rewoundFileS', { restoredCount })
                          : formatMsg(locale, 'chat.noCheckpointsToRewind'),
                      );
                      window.setTimeout(() => setRewindNotice(''), 4000);
                    }
                  }}
                  className={`inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-ui-xs transition-colors ${
                    rewindArmed
                      ? 'bg-amber-500/15 font-medium text-amber-600 dark:text-amber-400'
                      : 'text-foreground-subtlest hover:bg-hover hover:text-foreground'
                  }`}
                >
                  <RotateCcw className="size-3" />
                  <span>
                    {rewinding
                      ? formatMsg(locale, 'chat.rewinding')
                      : rewindArmed
                        ? formatMsg(locale, 'chat.confirmRewindFiles')
                        : formatMsg(locale, 'chat.rewindFiles')}
                  </span>
                </button>
              )}
              {rewindNotice && (
                <span
                  data-testid="rewind-notice"
                  className="rounded-md bg-success/12 px-2 py-0.5 text-ui-xs font-medium text-success"
                >
                  {rewindNotice}
                </span>
              )}
            </div>
          )}
        </div>
      )}
    </div>
  );
});

const TICK_RAIL_DEFAULT_BUDGET_PX = 360;
const TICK_RAIL_MAX_BUDGET_PX = 420;
const TICK_RAIL_MIN_BUDGET_PX = 120;
const TICK_DEFAULT_SLOT_PX = 16;
const TICK_DEFAULT_GAP_PX = 2;
const TICK_MIN_SLOT_PX = 4;

export interface TurnTickLayoutEntry {
  item: ChatTurnItem;
  idx: number;
}

export interface TurnTickLayout {
  entries: TurnTickLayoutEntry[];
  slotHeightPx: number;
  gapPx: number;
  totalHeightPx: number;
}

/**
 * Fits the left-edge turn tick rail within `railBudgetPx` by progressively increasing
 * vertical tick density and, for very long sessions, evenly sampling ticks while always
 * keeping the first, last, and active turn accessible.
 */
export function computeTurnTickLayout(
  items: ChatTurnItem[],
  activeTurnId: string,
  railBudgetPx: number = TICK_RAIL_DEFAULT_BUDGET_PX,
): TurnTickLayout {
  if (items.length === 0) {
    return { entries: [], slotHeightPx: TICK_DEFAULT_SLOT_PX, gapPx: TICK_DEFAULT_GAP_PX, totalHeightPx: 0 };
  }

  const budget = Math.max(40, Math.floor(railBudgetPx));
  const maxTicks = Math.max(2, Math.floor(budget / TICK_MIN_SLOT_PX));
  const rawActiveIdx = activeTurnId ? items.findIndex((it) => it.id === activeTurnId) : -1;
  const activeIdx = rawActiveIdx >= 0 ? rawActiveIdx : items.length - 1;

  let indices: number[];
  if (items.length <= maxTicks) {
    indices = items.map((_, i) => i);
  } else {
    const sampled: number[] = [];
    for (let k = 0; k < maxTicks; k++) {
      const idx = Math.round((k * (items.length - 1)) / (maxTicks - 1));
      if (sampled.length === 0 || sampled[sampled.length - 1] !== idx) {
        sampled.push(idx);
      }
    }
    if (!sampled.includes(activeIdx) && sampled.length >= 3) {
      let bestSlot = 1;
      let bestDist = Number.POSITIVE_INFINITY;
      for (let s = 1; s < sampled.length - 1; s++) {
        const d = Math.abs(sampled[s] - activeIdx);
        if (d < bestDist) {
          bestDist = d;
          bestSlot = s;
        }
      }
      sampled[bestSlot] = activeIdx;
      sampled.sort((a, b) => a - b);
    }
    indices = sampled;
  }

  const count = indices.length;
  const defaultTotal = count * (TICK_DEFAULT_SLOT_PX + TICK_DEFAULT_GAP_PX) - TICK_DEFAULT_GAP_PX;
  let slotHeightPx = TICK_DEFAULT_SLOT_PX;
  let gapPx = TICK_DEFAULT_GAP_PX;
  if (defaultTotal > budget) {
    gapPx = 0;
    slotHeightPx = Math.max(TICK_MIN_SLOT_PX, Math.floor(budget / count));
  }

  return {
    entries: indices.map((idx) => ({ item: items[idx], idx })),
    slotHeightPx,
    gapPx,
    totalHeightPx: count * slotHeightPx + Math.max(0, count - 1) * gapPx,
  };
}

export function ConversationPane() {
  const locale = useNexStore((s) => s.locale);
  const sidebarVisible = useNexStore((s) => s.sidebarVisible);
  const sidePaneVisible = useNexStore((s) => s.sidePaneVisible);
  const showBottomPanel = useNexStore((s) => s.showBottomPanel);
  const runners = useNexStore((s) => s.runners);
  const models = useNexStore((s) => s.models);
  const sessions = useNexStore((s) => s.sessions);
  const childSessionsByParent = useNexStore((s) => s.childSessionsByParent);
  const selectedRunnerId = useNexStore((s) => s.selectedRunnerId);
  const selectedWorkspacePath = useNexStore((s) => s.selectedWorkspacePath);
  const selectedProviderId = useNexStore((s) => s.selectedProviderId);
  const selectedModelId = useNexStore((s) => s.selectedModelId);
  const thinkingEffort = useNexStore((s) => s.thinkingEffort);
  const permissionMode = useNexStore((s) => s.permissionMode);
  const defaultPermissionMode = useNexStore((s) => s.defaultPermissionMode);
  const prePlanPermissionModes = useNexStore((s) => s.prePlanPermissionModes);
  const activeSessionId = useNexStore((s) => s.activeSessionId);
  const composerText = useNexStore((s) => s.composerText);
  const pinnedSessionIds = useNexStore((s) => s.pinnedSessionIds);
  const currentStream = useNexStore((s) => (s.activeSessionId ? s.streams[s.activeSessionId] || EMPTY_STREAM : EMPTY_STREAM));

  const toggleSidebar = useNexStore((s) => s.toggleSidebar);
  const toggleSidePane = useNexStore((s) => s.toggleSidePane);
  const toggleBottomPanel = useNexStore((s) => s.toggleBottomPanel);
  const loadOlderEvents = useNexStore((s) => s.loadOlderEvents);
  const setComposerText = useNexStore((s) => s.setComposerText);
  const setSelectedRunner = useNexStore((s) => s.setSelectedRunner);
  const setSelectedProvider = useNexStore((s) => s.setSelectedProvider);
  const setSelectedModel = useNexStore((s) => s.setSelectedModel);
  const setThinkingEffort = useNexStore((s) => s.setThinkingEffort);
  const setPermissionMode = useNexStore((s) => s.setPermissionMode);
  const sendPromptOrSteer = useNexStore((s) => s.sendPromptOrSteer);
  const abortActiveSession = useNexStore((s) => s.abortActiveSession);
  const togglePinSession = useNexStore((s) => s.togglePinSession);
  const renameSession = useNexStore((s) => s.renameSession);
  const aiRenameSession = useNexStore((s) => s.aiRenameSession);
  const aiRenamingSessionIds = useNexStore((s) => s.aiRenamingSessionIds);
  const archiveSession = useNexStore((s) => s.archiveSession);
  const exportSessionMarkdown = useNexStore((s) => s.exportSessionMarkdown);
  const exportSessionBundle = useNexStore((s) => s.exportSessionBundle);

  const [headerMenu, setHeaderMenu] = useState<'session' | 'help' | 'more' | null>(null);
  const [aboutOpen, setAboutOpen] = useState(false);
  const [renaming, setRenaming] = useState(false);
  const [renameDraft, setRenameDraft] = useState('');
  const [copiedId, setCopiedId] = useState(false);
  const [scrolledUp, setScrolledUp] = useState(false);
  const [activeTurnId, setActiveTurnId] = useState('');
  const [visibleTurnLimit, setVisibleTurnLimit] = useState(INITIAL_VISIBLE_TURNS);
  const [pendingJumpId, setPendingJumpId] = useState('');
  const [canDockStatus, setCanDockStatus] = useState(true);
  const [timelineHeight, setTimelineHeight] = useState(0);
  const [stageMinHeight, setStageMinHeight] = useState(0);
  const [stageSessionId, setStageSessionId] = useState('');
  const [findOpen, setFindOpen] = useState(false);
  const [findQuery, setFindQuery] = useState('');
  const [findMatches, setFindMatches] = useState<Range[]>([]);
  const [findActiveIdx, setFindActiveIdx] = useState(0);
  const [dismissedPlanKey, setDismissedPlanKey] = useState('');
  const hasStatusPanel = useConversationStatusPanelHasContent();

  const pendingPlanApproval = useMemo(
    () => extractPendingPlanApproval(activeSessionId, currentStream, permissionMode),
    [activeSessionId, currentStream, permissionMode],
  );
  const planApprovalDismissed = Boolean(pendingPlanApproval && dismissedPlanKey === pendingPlanApproval.key);
  const prePlanMode = activeSessionId ? prePlanPermissionModes[activeSessionId] : undefined;
  const defaultPlanApproveMode: 'interactive' | 'full_access' =
    prePlanMode === 'full_access' || (!prePlanMode && defaultPermissionMode === 'full_access')
      ? 'full_access'
      : 'interactive';

  const scrollRef = useRef<HTMLDivElement | null>(null);
  const scrollViewportRef = useRef<HTMLDivElement | null>(null);
  const draftHeroRef = useRef<HTMLDivElement | null>(null);
  const contentRef = useRef<HTMLDivElement | null>(null);
  const followingRef = useRef(true);
  const headerMenuRef = useRef<HTMLDivElement | null>(null);
  const helpMenuRef = useRef<HTMLDivElement | null>(null);
  const headerMoreRef = useRef<HTMLDivElement | null>(null);
  const sessionMenuBtnRef = useRef<HTMLButtonElement | null>(null);
  const helpBtnRef = useRef<HTMLButtonElement | null>(null);
  const moreMenuBtnRef = useRef<HTMLButtonElement | null>(null);
  const turnRefs = useRef<Record<string, HTMLDivElement | null>>({});
  const findInputRef = useRef<HTMLInputElement | null>(null);
  const findScrollKeyRef = useRef('');

  const activeSession =
    sessions.find((s) => s.id === activeSessionId) ||
    Object.values(childSessionsByParent).flat().find((s) => s.id === activeSessionId);
  const headerRunnerBadgeStyle = useNexStore((s) => s.preferences.runner_badge_style || 'tinted');
  const activeHeaderRunner = activeSession ? runners.find((r) => r.id === activeSession.runner_id) : undefined;
  const activeHeaderRunnerName = activeHeaderRunner?.name || activeHeaderRunner?.hostname || activeSession?.runner_id || '';
  const activeHeaderRunnerTint = activeSession && activeHeaderRunnerName && !hideLocalRunnerLabel(runners, activeSession.runner_id)
    ? getRunnerTint(activeSession.runner_id, activeHeaderRunner?.status, headerRunnerBadgeStyle, activeHeaderRunner?.color)
    : null;
  const activeHeaderProjectLeaf = (activeSession?.project_path || activeSession?.workspace_path || '')
    .split(/[\\/]/)
    .filter(Boolean)
    .pop() || '';
  const activeSessionModelLabel = activeSession?.parent_session_id
    ? formatModelDisplayName(models, activeSession.model_id, activeSession.provider_id)
    : '';
  const activeSessionRunnerName = activeSession?.parent_session_id
    ? runners.find((r) => r.id === activeSession.runner_id)?.name || activeSession.runner_id
    : '';
  const activeModelMeta = models.find((m) => m.provider_id === selectedProviderId && m.id === selectedModelId);

  const isDraft = currentStream.items.length === 0 && !activeSessionId;
  const items = currentStream.items;

  // Keep the latest turn top-anchored once a session runs (or sends a message) so
  // live steps expanding & collapsing beneath the latest user prompt never jump
  // the conversation up and down. Resets automatically when switching to another
  // idle historical session.
  useEffect(() => {
    if (activeSessionId && currentStream.running && stageSessionId !== activeSessionId) {
      setStageSessionId(activeSessionId);
    }
  }, [activeSessionId, currentStream.running, stageSessionId]);

  const isStageActive = Boolean(activeSessionId) && (Boolean(currentStream.running) || stageSessionId === activeSessionId);

  useLayoutEffect(() => {
    const el = scrollRef.current;
    if (!el) return;
    const updateLayout = () => {
      // Centered max-w-4xl (56rem) plus symmetric gutters for w-80 and 1rem on each side.
      const rem = parseFloat(getComputedStyle(document.documentElement).fontSize) || 16;
      if (el.offsetWidth > 0) setCanDockStatus(el.offsetWidth >= (56 + 2 * (20 + 2)) * rem);
      if (el.clientHeight > 0) {
        setTimelineHeight(el.clientHeight);
        const cs = typeof window !== 'undefined' ? window.getComputedStyle(el) : null;
        const padTop = cs ? parseFloat(cs.paddingTop) || 0 : 0;
        const padBottom = cs ? parseFloat(cs.paddingBottom) || 0 : 0;
        setStageMinHeight(Math.max(0, Math.floor(el.clientHeight - padTop - padBottom)));
      }
    };
    updateLayout();
    if (typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(updateLayout);
    ro.observe(el);
    return () => ro.disconnect();
  }, [isDraft, findOpen, hasStatusPanel, canDockStatus]);

  // Keep the content above the composer anchored while it grows or shrinks
  // (manual drag, expand/collapse, attachment strip): conversations stay
  // bottom-pinned when following the latest turn, and the draft hero pins its
  // bottom so the greeting above shifts up instead of being clipped.
  useEffect(() => {
    const scrollEl = scrollRef.current;
    if (!scrollEl || typeof ResizeObserver === 'undefined') return;
    let lastSize = 0;
    const ro = new ResizeObserver(() => {
      if (isDraft) {
        const hero = draftHeroRef.current;
        if (!hero) return;
        const next = hero.offsetHeight;
        if (next === lastSize) return;
        lastSize = next;
        const maxScroll = scrollEl.scrollHeight - scrollEl.clientHeight;
        if (maxScroll > 0) scrollEl.scrollTop = maxScroll;
        return;
      }
      const viewport = scrollViewportRef.current;
      if (!viewport) return;
      const next = viewport.clientHeight;
      if (next === lastSize) return;
      lastSize = next;
      const distFromBottom = scrollEl.scrollHeight - scrollEl.scrollTop - scrollEl.clientHeight;
      if (followingRef.current || distFromBottom <= 48) {
        scrollEl.scrollTop = scrollEl.scrollHeight;
      }
    });
    if (isDraft) {
      if (draftHeroRef.current) ro.observe(draftHeroRef.current);
    } else if (scrollViewportRef.current) {
      ro.observe(scrollViewportRef.current);
    }
    return () => ro.disconnect();
  }, [isDraft, activeSessionId]);

  const railBudgetPx =
    timelineHeight > 0
      ? Math.min(
          TICK_RAIL_MAX_BUDGET_PX,
          Math.max(80, Math.min(timelineHeight - 32, Math.max(TICK_RAIL_MIN_BUDGET_PX, Math.floor(timelineHeight * 0.72)))),
        )
      : TICK_RAIL_DEFAULT_BUDGET_PX;

  const tickLayout = useMemo(
    () => computeTurnTickLayout(items, activeTurnId, railBudgetPx),
    [items, activeTurnId, railBudgetPx],
  );
  const isCompacting = items.some((it) => it.role === 'compaction' && it.compaction?.status === 'compacting');
  const lastCompactionIdx = useMemo(() => {
    for (let i = items.length - 1; i >= 0; i--) {
      if (items[i].role === 'compaction' && items[i].compaction?.status === 'completed') {
        return i;
      }
    }
    return -1;
  }, [items]);

  const hiddenTurnCount = items.length > visibleTurnLimit ? items.length - visibleTurnLimit : 0;
  const visibleItems = useMemo(
    () => (hiddenTurnCount > 0 ? items.slice(hiddenTurnCount) : items),
    [items, hiddenTurnCount],
  );
  const prependScrollAnchorRef = useRef<{ prevScrollHeight: number; prevScrollTop: number } | null>(null);

  const loadEarlierTurns = useCallback(
    (expandAll = false) => {
      const scrollEl = scrollRef.current;
      if (scrollEl) {
        prependScrollAnchorRef.current = {
          prevScrollHeight: scrollEl.scrollHeight,
          prevScrollTop: scrollEl.scrollTop,
        };
      }
      followingRef.current = false;
      setVisibleTurnLimit((prev) =>
        expandAll ? Number.MAX_SAFE_INTEGER : prev + LOAD_MORE_TURNS_STEP,
      );
    },
    [],
  );

  const handleLoadOlderHistory = useCallback(() => {
    if (!activeSessionId || !currentStream.hasMoreHistory || currentStream.loadingOlderHistory) return;
    const scrollEl = scrollRef.current;
    if (scrollEl) {
      prependScrollAnchorRef.current = {
        prevScrollHeight: scrollEl.scrollHeight,
        prevScrollTop: scrollEl.scrollTop,
      };
    }
    followingRef.current = false;
    setVisibleTurnLimit((prev) => prev + LOAD_MORE_TURNS_STEP);
    void loadOlderEvents(activeSessionId);
  }, [activeSessionId, currentStream.hasMoreHistory, currentStream.loadingOlderHistory, loadOlderEvents]);

  useLayoutEffect(() => {
    const anchor = prependScrollAnchorRef.current;
    if (!anchor || currentStream.loadingOlderHistory) return;
    prependScrollAnchorRef.current = null;
    const scrollEl = scrollRef.current;
    if (!scrollEl) return;
    const delta = scrollEl.scrollHeight - anchor.prevScrollHeight;
    if (delta > 0) {
      scrollEl.scrollTop = anchor.prevScrollTop + delta;
    }
  }, [hiddenTurnCount, items.length, currentStream.loadingOlderHistory]);

  const registerTurnRef = useCallback((id: string, el: HTMLDivElement | null) => {
    if (el) {
      turnRefs.current[id] = el;
    } else {
      delete turnRefs.current[id];
    }
  }, []);

  const jumpToTurn = useCallback(
    (id: string) => {
      const el = turnRefs.current[id];
      if (!el) {
        const idx = items.findIndex((it) => it.id === id);
        if (idx >= 0) {
          followingRef.current = false;
          setActiveTurnId(id);
          setPendingJumpId(id);
          setVisibleTurnLimit((prev) => Math.max(prev, items.length - idx + 4));
        }
        return;
      }
      const scrollEl = scrollRef.current;
      followingRef.current = false;
      setActiveTurnId(id);
      if (scrollEl) {
        const elRect = el.getBoundingClientRect();
        const scrollRect = scrollEl.getBoundingClientRect();
        const targetTop = Math.max(0, scrollEl.scrollTop + (elRect.top - scrollRect.top) - 20);
        if (typeof scrollEl.scrollTo === 'function') {
          scrollEl.scrollTo({ top: targetTop, behavior: 'smooth' });
        } else {
          scrollEl.scrollTop = targetTop;
        }
        const distFromBottom = scrollEl.scrollHeight - targetTop - scrollEl.clientHeight;
        setScrolledUp(distFromBottom > 120);
      } else if (typeof el.scrollIntoView === 'function') {
        el.scrollIntoView({ behavior: 'smooth', block: 'start' });
      }
    },
    [items],
  );

  useEffect(() => {
    if (!pendingJumpId) return;
    const el = turnRefs.current[pendingJumpId];
    if (!el) return;
    setPendingJumpId('');
    jumpToTurn(pendingJumpId);
  }, [pendingJumpId, visibleItems, jumpToTurn]);

  const scrollToBottom = useCallback((behavior: ScrollBehavior = 'auto') => {
    const el = scrollRef.current;
    if (!el) return;
    followingRef.current = true;
    setScrolledUp(false);
    if (behavior === 'auto' || typeof el.scrollTo !== 'function') {
      el.scrollTop = el.scrollHeight;
    } else {
      el.scrollTo({ top: el.scrollHeight, behavior });
    }
  }, []);

  const handleSendPromptOrSteer = useCallback(
    (overrideText?: string, mode?: 'follow_up' | 'steer' | 'approve_plan' | 'approve_plan_full') => {
      followingRef.current = true;
      setScrolledUp(false);
      if (activeSessionId) {
        setStageSessionId(activeSessionId);
      }
      sendPromptOrSteer(overrideText, mode);
      window.requestAnimationFrame(() => {
        scrollToBottom('smooth');
      });
    },
    [activeSessionId, sendPromptOrSteer, scrollToBottom],
  );

  const closeConversationFind = useCallback(() => {
    setFindOpen(false);
    setFindQuery('');
    setFindMatches([]);
    setFindActiveIdx(0);
    findScrollKeyRef.current = '';
  }, []);

  const openConversationFind = useCallback(() => {
    if (isDraft) return;
    if (findOpen) {
      findInputRef.current?.focus();
      findInputRef.current?.select();
      return;
    }
    const root = scrollRef.current;
    const sel = typeof window !== 'undefined' ? window.getSelection?.() : null;
    if (root && sel && sel.rangeCount > 0 && !sel.isCollapsed) {
      const anchor = sel.anchorNode;
      if (anchor && root.contains(anchor)) {
        const picked = sel.toString().replace(/\s+/g, ' ').trim();
        if (picked && picked.length <= 80) {
          setFindQuery(picked);
          setFindActiveIdx(0);
        }
      }
    }
    setFindOpen(true);
  }, [isDraft, findOpen]);

  // Focus/select the find input once the bar is mounted (native keydown updates may commit after rAF).
  useEffect(() => {
    if (!findOpen) return;
    findInputRef.current?.focus();
    findInputRef.current?.select();
  }, [findOpen]);

  // On macOS only Cmd+F opens the find bar (Ctrl+F stays free for Emacs cursor movement);
  // on Windows/Linux Ctrl+F is the standard find shortcut.
  useEffect(() => {
    if (isDraft) return;
    const onKeyDown = (e: KeyboardEvent) => {
      const isMac = isMacOSPlatform();
      const isFindModifier = isMac ? e.metaKey && !e.ctrlKey : e.ctrlKey && !e.metaKey;
      if (isFindModifier && !e.altKey && e.key.toLowerCase() === 'f') {
        const st = useNexStore.getState();
        if (st.quickSearchOpen || st.previewImage) return;
        e.preventDefault();
        if (findOpen) {
          findInputRef.current?.focus();
          findInputRef.current?.select();
          return;
        }
        openConversationFind();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [isDraft, findOpen, openConversationFind]);

  // Expand hidden earlier turns when the query matches any of them so search covers the whole conversation.
  useEffect(() => {
    if (!findOpen || !findQuery.trim() || hiddenTurnCount === 0) return;
    const needle = findQuery.toLowerCase();
    const matchesHidden = items.slice(0, hiddenTurnCount).some((it) => {
      const chunks: string[] = [it.text || '', it.thinking || ''];
      for (const part of it.parts || []) {
        if (part.kind === 'text' || part.kind === 'thinking') chunks.push(part.text || '');
      }
      for (const tc of it.toolCalls || []) {
        chunks.push(tc.argsText || '', tc.finalOutput || '', tc.streamOutput || '');
      }
      return chunks.join('\n').toLowerCase().includes(needle);
    });
    if (matchesHidden) {
      setVisibleTurnLimit(Number.MAX_SAFE_INTEGER);
    }
  }, [findOpen, findQuery, hiddenTurnCount, items]);

  // Collect matches from rendered turn text whenever the conversation or query changes.
  useEffect(() => {
    if (!findOpen) {
      setFindMatches((prev) => (prev.length === 0 ? prev : []));
      return;
    }
    const root = scrollRef.current;
    if (!root || !findQuery.trim()) {
      setFindMatches((prev) => (prev.length === 0 ? prev : []));
      setFindActiveIdx(0);
      return;
    }
    const ranges = collectConversationFindRanges(root, findQuery);
    setFindMatches(ranges);
    setFindActiveIdx((prev) => (ranges.length === 0 ? 0 : Math.min(prev, ranges.length - 1)));
  }, [findOpen, findQuery, visibleItems, hiddenTurnCount, activeSessionId]);

  // Paint highlights and scroll the active match into view on query / navigation changes.
  useEffect(() => {
    if (!findOpen) {
      clearConversationFindHighlights();
      findScrollKeyRef.current = '';
      return;
    }
    applyConversationFindHighlights(findMatches, findActiveIdx);
    if (findMatches.length === 0) return;
    const scrollKey = `${findQuery}\u0000${findActiveIdx}`;
    if (findScrollKeyRef.current === scrollKey) return;
    findScrollKeyRef.current = scrollKey;
    const activeRange = findMatches[Math.max(0, Math.min(findActiveIdx, findMatches.length - 1))];
    const scrollEl = scrollRef.current;
    if (activeRange && scrollEl) {
      followingRef.current = false;
      scrollConversationRangeIntoView(activeRange, scrollEl);
      const distFromBottom = scrollEl.scrollHeight - scrollEl.scrollTop - scrollEl.clientHeight;
      setScrolledUp(distFromBottom > 120);
    }
  }, [findOpen, findQuery, findMatches, findActiveIdx]);

  useEffect(() => () => clearConversationFindHighlights(), []);

  // Reset bottom-following intent & tail window synchronously BEFORE paint when switching sessions
  useLayoutEffect(() => {
    followingRef.current = true;
    prependScrollAnchorRef.current = null;
    setScrolledUp(false);
    setVisibleTurnLimit(INITIAL_VISIBLE_TURNS);
    setPendingJumpId('');
    setFindOpen(false);
    setFindQuery('');
    setFindMatches([]);
    setFindActiveIdx(0);
    findScrollKeyRef.current = '';
    const el = scrollRef.current;
    if (el) el.scrollTop = el.scrollHeight;
    const rafId = window.requestAnimationFrame(() => {
      if (!followingRef.current) return;
      const cur = scrollRef.current;
      if (cur) cur.scrollTop = cur.scrollHeight;
    });
    return () => window.cancelAnimationFrame(rafId);
  }, [activeSessionId]);

  // Keep scroll pinned to bottom synchronously when async history replaces/populates items for the active session.
  useLayoutEffect(() => {
    if (!followingRef.current || prependScrollAnchorRef.current) return;
    const el = scrollRef.current;
    if (el) {
      el.scrollTop = el.scrollHeight;
    }
  }, [items, visibleItems.length]);

  // Nex ResizeObserver Scroll Anchor: tokens never drive scroll directly; ResizeObserver sticks cleanly when height grows!
  useEffect(() => {
    const contentEl = contentRef.current;
    const scrollEl = scrollRef.current;
    if (!contentEl || !scrollEl || typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(() => {
      if (followingRef.current) {
        scrollEl.scrollTop = scrollEl.scrollHeight;
      }
    });
    ro.observe(contentEl);
    return () => ro.disconnect();
  }, [isDraft]);

  useEffect(() => {
    if (!headerMenu) return;
    const onDown = (event: MouseEvent) => {
      const target = event.target as Node;
      const inSessionMenu = headerMenuRef.current?.contains(target) ?? false;
      const inHelpMenu = helpMenuRef.current?.contains(target) ?? false;
      const inMoreMenu = headerMoreRef.current?.contains(target) ?? false;
      if (!inSessionMenu && !inHelpMenu && !inMoreMenu) {
        setHeaderMenu(null);
        setRenaming(false);
      }
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return;
      event.preventDefault();
      const current = headerMenu;
      setHeaderMenu(null);
      setRenaming(false);
      const trigger =
        current === 'session'
          ? sessionMenuBtnRef.current
          : current === 'help'
            ? helpBtnRef.current
            : moreMenuBtnRef.current;
      trigger?.focus();
    };
    document.addEventListener('mousedown', onDown);
    document.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('mousedown', onDown);
      document.removeEventListener('keydown', onKeyDown);
    };
  }, [headerMenu]);

  const sessionTitle = activeSession?.title || (formatMsg(locale, 'chat.newTask'));
  const pinned = Boolean(activeSessionId && pinnedSessionIds[activeSessionId]);

  const commitRename = async () => {
    const next = renameDraft.trim();
    if (activeSessionId && next) {
      await renameSession(activeSessionId, next);
    }
    setRenaming(false);
    setHeaderMenu(null);
  };

  const copySessionId = () => {
    if (!activeSessionId) return;
    void navigator.clipboard?.writeText(activeSessionId);
    setCopiedId(true);
    window.setTimeout(() => setCopiedId(false), 1400);
    setHeaderMenu(null);
  };

  const headerControls = (
    <div className="nex-no-drag flex shrink-0 items-center gap-1">
      {!isDraft && (
        <button
          type="button"
          data-testid="conversation-find-btn"
          onClick={openConversationFind}
          title={formatMsg(locale, 'chat.findInConversation')}
          aria-label={formatMsg(locale, 'chat.findInConversation')}
          className="flex size-7 items-center justify-center rounded-lg text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
        >
          <Search className="size-4" />
        </button>
      )}
      <div className="relative" ref={helpMenuRef}>
        <button
          type="button"
          ref={helpBtnRef}
          data-testid="header-help-btn"
          onClick={() => {
            setRenaming(false);
            setHeaderMenu((m) => (m === 'help' ? null : 'help'));
          }}
          title={formatMsg(locale, 'header.help')}
          className="flex size-7 items-center justify-center rounded-lg text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
        >
          <CircleHelp className="size-4" />
        </button>
        {headerMenu === 'help' && (
          <div className="nex-popover-down absolute right-0 top-8 z-50 w-64 max-w-[calc(100vw-1rem)] rounded-xl border border-border bg-popover p-2 shadow-md">
            <div className="px-1 pb-1.5 text-ui-sm font-medium text-foreground">{formatMsg(locale, 'header.help')}</div>
            <div className="space-y-1 px-1 text-ui-sm text-foreground-subtle">
              <div className="flex items-center justify-between gap-3">
                <span>{formatMsg(locale, 'chat.sendPrompt')}</span>
                <kbd className="rounded bg-tag px-1.5 font-mono text-ui-xs">Enter</kbd>
              </div>
              <div className="flex items-center justify-between gap-3">
                <span>{formatMsg(locale, 'chat.newLine')}</span>
                <kbd className="rounded bg-tag px-1.5 font-mono text-ui-xs">Shift+Enter</kbd>
              </div>
              <div className="flex items-center justify-between gap-3">
                <span>{formatMsg(locale, 'chat.cycleReasoningEffort')}</span>
                <kbd className="rounded bg-tag px-1.5 font-mono text-ui-xs">^ T</kbd>
              </div>
              <div className="flex items-center justify-between gap-3">
                <span>{formatMsg(locale, 'chat.referenceFile')}</span>
                <kbd className="rounded bg-tag px-1.5 font-mono text-ui-xs">@</kbd>
              </div>
              <div className="flex items-center justify-between gap-3">
                <span>{formatMsg(locale, 'chat.steerRunningAgent')}</span>
                <kbd className="rounded bg-tag px-1.5 font-mono text-ui-xs">Alt+Enter</kbd>
              </div>
              <div className="flex items-center justify-between gap-3">
                <span>{formatMsg(locale, 'chat.findInConversation')}</span>
                <kbd className="inline-flex items-center gap-1 rounded bg-tag px-1.5 font-mono text-ui-xs">
                  {isMacOSPlatform() ? (
                    <>
                      <span>⌘</span>
                      <span>F</span>
                    </>
                  ) : (
                    'Ctrl+F'
                  )}
                </kbd>
              </div>
            </div>
            <div className="my-1.5 h-px bg-border" />
            <button
              type="button"
              data-testid="open-about-btn"
              onClick={() => {
                setHeaderMenu(null);
                setAboutOpen(true);
              }}
              className="flex h-8 w-full items-center gap-2 rounded-lg px-2 text-left text-ui-sm font-medium text-foreground transition-colors hover:bg-menu-hover"
            >
              <Info className="size-3.5 text-foreground-subtle" />
              <span>{formatMsg(locale, 'about.menuItem')}</span>
            </button>
          </div>
        )}
      </div>

      <button
        type="button"
        data-testid="terminal-toggle"
        onClick={toggleBottomPanel}
        title={formatMsg(locale, 'terminal.toggle')}
        className={`flex size-7 items-center justify-center rounded-lg transition-colors @max-[620px]/conversation:!hidden ${
          showBottomPanel ? 'bg-selected text-foreground' : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
        }`}
      >
        <SquareTerminal className="size-4" />
      </button>

      {!sidePaneVisible && (
        <button
          type="button"
          data-testid="side-pane-toggle"
          onClick={toggleSidePane}
          title={formatMsg(locale, 'sidePane.expand')}
          className="flex size-7 items-center justify-center rounded-lg text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground @max-[620px]/conversation:!hidden"
        >
          <PanelRight className="size-4" />
        </button>
      )}

      <div className="relative hidden @max-[620px]/conversation:!block" ref={headerMoreRef}>
        <button
          type="button"
          ref={moreMenuBtnRef}
          data-testid="header-overflow-btn"
          onClick={() => {
            setRenaming(false);
            setHeaderMenu((m) => (m === 'more' ? null : 'more'));
          }}
          title={formatMsg(locale, 'header.moreActions')}
          aria-label={formatMsg(locale, 'header.moreActions')}
          aria-haspopup="menu"
          aria-expanded={headerMenu === 'more'}
          className="flex size-7 items-center justify-center rounded-lg text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
        >
          <EllipsisVertical className="size-4" />
        </button>
        {headerMenu === 'more' && (
          <div
            data-testid="header-overflow-menu"
            role="menu"
            className="nex-popover-down absolute right-0 top-8 z-50 w-56 max-w-[calc(100vw-1rem)] rounded-xl border border-border bg-popover p-1 shadow-md"
          >
            <button
              type="button"
              data-testid="header-overflow-terminal-toggle"
              role="menuitem"
              onClick={() => {
                toggleBottomPanel();
                setHeaderMenu(null);
              }}
              className="flex h-8 w-full items-center gap-2 rounded-lg px-2 text-left text-ui-sm text-foreground hover:bg-menu-hover"
            >
              <SquareTerminal className="size-3.5 shrink-0 text-foreground-subtle" />
              <span>{formatMsg(locale, 'terminal.toggle')}</span>
              {showBottomPanel && <Check className="ml-auto size-3.5 shrink-0 text-success" />}
            </button>
            {!sidePaneVisible && (
              <button
                type="button"
                data-testid="header-overflow-side-pane-toggle"
                role="menuitem"
                onClick={() => {
                  toggleSidePane();
                  setHeaderMenu(null);
                }}
                className="flex h-8 w-full items-center gap-2 rounded-lg px-2 text-left text-ui-sm text-foreground hover:bg-menu-hover"
              >
                <PanelRight className="size-3.5 shrink-0 text-foreground-subtle" />
                <span>{formatMsg(locale, 'sidePane.expand')}</span>
              </button>
            )}
          </div>
        )}
      </div>
    </div>
  );

  const statusTopClearanceClass = !isDraft && hasStatusPanel && !canDockStatus ? 'pt-14 pb-5' : 'py-5';

  const collapsedHeaderPad = 'pl-[132px] nex-titlebar-collapsed-header';

  return (
    <section
      data-conversation-container="true"
      className="@container/conversation relative flex h-full min-h-0 min-w-0 flex-1 flex-col bg-background text-foreground"
    >
      {isDraft ? (
        <header
          className={`nex-drag-region flex h-12 shrink-0 items-center justify-between pr-4 transition-[padding] duration-200 ${
            sidebarVisible ? 'pl-4' : collapsedHeaderPad
          }`}
        >
          <div className="nex-no-drag flex min-w-0 items-center gap-1">
            {sidebarVisible && (
              <button
                type="button"
                data-testid="sidebar-toggle-btn"
                onClick={toggleSidebar}
                title={formatMsg(locale, 'chat.toggleSidebar')}
                className="flex size-7 items-center justify-center rounded-lg text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
              >
                <PanelLeft className="size-4" />
              </button>
            )}
          </div>
          {headerControls}
        </header>
      ) : (
        <header
          data-testid="conversation-header"
          className={`nex-drag-region flex h-12 shrink-0 items-center justify-between gap-2 border-b border-border bg-background pr-4 transition-[padding] duration-200 ${
            sidebarVisible ? 'pl-4' : collapsedHeaderPad
          }`}
        >
          <div className="flex min-w-0 flex-1 items-center gap-1.5">
            {sidebarVisible && (
              <button
                type="button"
                data-testid="sidebar-toggle-btn"
                onClick={toggleSidebar}
                title={formatMsg(locale, 'chat.toggleSidebar')}
                className="nex-no-drag flex size-7 shrink-0 items-center justify-center rounded-lg text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
              >
                <PanelLeft className="size-4" />
              </button>
            )}
            {activeSession && (activeHeaderRunnerTint || activeHeaderProjectLeaf) && (
              <div
                data-testid="conversation-header-context"
                className="nex-no-drag hidden shrink-0 items-center gap-1.5 text-ui-caption text-foreground-subtle md:inline-flex @max-[640px]/conversation:!hidden"
              >
                {activeHeaderProjectLeaf && (
                  <span
                    title={activeSession.project_path || activeSession.workspace_path}
                    className="inline-flex max-w-[160px] items-center gap-1.5 text-foreground-subtle"
                  >
                    <Folder className="size-3.5 shrink-0 text-foreground-subtlest" />
                    <span className="truncate font-medium">{activeHeaderProjectLeaf}</span>
                  </span>
                )}
                {activeHeaderRunnerTint && activeHeaderRunnerName && (
                  <RunnerLabel
                    name={activeHeaderRunnerName}
                    offline={activeHeaderRunner?.status === 'offline'}
                    badgeClass={activeHeaderRunnerTint.badge}
                    badgeStyle={headerRunnerBadgeStyle}
                  />
                )}
                <span aria-hidden="true" className="text-foreground-subtlest/55">/</span>
              </div>
            )}

            {renaming ? (
              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  void commitRename();
                }}
                className="nex-no-drag flex min-w-0 flex-1 max-w-xl items-center gap-1"
              >
                <input
                  autoFocus
                  data-testid="session-inline-rename-input"
                  value={renameDraft}
                  onChange={(e) => setRenameDraft(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Escape') {
                      setRenaming(false);
                    }
                  }}
                  onBlur={() => {
                    // Delay slightly so clicking the Check/X buttons still fires before blur
                    window.setTimeout(() => {
                      setRenaming((cur) => (cur ? false : cur));
                    }, 120);
                  }}
                  className="h-8 min-w-0 flex-1 rounded-lg border border-primary/50 bg-input px-2.5 text-ui-base font-semibold text-foreground outline-none focus:border-primary"
                />
                <button
                  type="submit"
                  onMouseDown={(e) => e.preventDefault()}
                  title={formatMsg(locale, 'common.confirm')}
                  className="flex size-7 shrink-0 items-center justify-center rounded-lg text-success hover:bg-hover"
                >
                  <Check className="size-4" />
                </button>
                <button
                  type="button"
                  onMouseDown={(e) => e.preventDefault()}
                  onClick={() => setRenaming(false)}
                  title={formatMsg(locale, 'common.cancel')}
                  className="flex size-7 shrink-0 items-center justify-center rounded-lg text-foreground-subtle hover:bg-hover"
                >
                  <X className="size-4" />
                </button>
              </form>
            ) : (
              <h1
                onDoubleClick={() => {
                  if (!activeSessionId) return;
                  setRenameDraft(sessionTitle);
                  setHeaderMenu(null);
                  setRenaming(true);
                }}
                title={sessionTitle}
                className="nex-no-drag min-w-0 max-w-md cursor-text truncate text-ui-base font-semibold text-foreground"
              >
                {sessionTitle}
              </h1>
            )}

            {activeSessionId && <WorktreeHeaderControl sessionId={activeSessionId} />}

            <div className="nex-no-drag relative shrink-0" ref={headerMenuRef}>
              <button
                type="button"
                ref={sessionMenuBtnRef}
                data-testid="session-menu-btn"
                onClick={() => {
                  setRenaming(false);
                  setHeaderMenu((m) => (m === 'session' ? null : 'session'));
                }}
                className="flex size-7 shrink-0 items-center justify-center rounded-lg text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
              >
                {activeSessionId && aiRenamingSessionIds[activeSessionId] ? (
                  <LoaderCircle className="size-3.5 animate-spin text-accent" />
                ) : (
                  <Ellipsis className="size-4" />
                )}
              </button>

              {headerMenu === 'session' && (
                <div className="nex-popover-down absolute left-0 top-8 z-50 w-52 max-w-[calc(100vw-1rem)] rounded-xl border border-border bg-popover p-1 shadow-md @max-[620px]/conversation:!left-auto @max-[620px]/conversation:!right-0">
                      <button
                        type="button"
                        onClick={() => {
                          if (activeSessionId) togglePinSession(activeSessionId);
                          setHeaderMenu(null);
                        }}
                        className="flex h-8 w-full items-center gap-2 rounded-lg px-2 text-left text-ui-sm text-foreground hover:bg-menu-hover"
                      >
                        {pinned ? (
                          <PinOff className="size-3.5 shrink-0 text-foreground-subtle" />
                        ) : (
                          <Pin className="size-3.5 shrink-0 text-foreground-subtle" />
                        )}
                        <span>{formatMsg(locale, pinned ? 'taskList.unpin' : 'taskList.pin')}</span>
                      </button>
                      <button
                        type="button"
                        onClick={() => {
                          setRenameDraft(sessionTitle);
                          setHeaderMenu(null);
                          setRenaming(true);
                        }}
                        className="flex h-8 w-full items-center gap-2 rounded-lg px-2 text-left text-ui-sm text-foreground hover:bg-menu-hover"
                      >
                        <Pencil className="size-3.5 shrink-0 text-foreground-subtle" />
                        <span>{formatMsg(locale, 'taskList.rename')}</span>
                      </button>
                      <button
                        type="button"
                        data-testid="ai-rename-session-btn"
                        disabled={!activeSessionId || Boolean(aiRenamingSessionIds[activeSessionId])}
                        onClick={() => {
                          if (!activeSessionId) return;
                          setHeaderMenu(null);
                          void aiRenameSession(activeSessionId);
                        }}
                        className="flex h-8 w-full items-center gap-2 rounded-lg px-2 text-left text-ui-sm text-foreground hover:bg-menu-hover disabled:opacity-50"
                      >
                        {activeSessionId && aiRenamingSessionIds[activeSessionId] ? (
                          <LoaderCircle className="size-3.5 shrink-0 animate-spin text-foreground-subtle" />
                        ) : (
                          <Sparkles className="size-3.5 shrink-0 text-foreground-subtle" />
                        )}
                        <span>
                          {formatMsg(
                            locale,
                            activeSessionId && aiRenamingSessionIds[activeSessionId]
                              ? 'taskList.aiRenaming'
                              : 'taskList.aiRename',
                          )}
                        </span>
                      </button>
                      <button
                        type="button"
                        data-testid="export-markdown-btn"
                        onClick={() => {
                          if (activeSessionId) void exportSessionMarkdown(activeSessionId);
                          setHeaderMenu(null);
                        }}
                        className="flex h-8 w-full items-center gap-2 rounded-lg px-2 text-left text-ui-sm text-foreground hover:bg-menu-hover"
                      >
                        <Download className="size-3.5 shrink-0 text-foreground-subtle" />
                        <span>{formatMsg(locale, 'chat.exportMarkdown')}</span>
                      </button>
                      <button
                        type="button"
                        data-testid="export-session-json-btn"
                        onClick={() => {
                          if (activeSessionId) void exportSessionBundle(activeSessionId);
                          setHeaderMenu(null);
                        }}
                        className="flex h-8 w-full items-center gap-2 rounded-lg px-2 text-left text-ui-sm text-foreground hover:bg-menu-hover"
                      >
                        <Download className="size-3.5 shrink-0 text-foreground-subtle" />
                        <span>{formatMsg(locale, 'chat.exportSessionJson')}</span>
                      </button>
                      <button
                        type="button"
                        onClick={() => {
                          if (activeSessionId) void archiveSession(activeSessionId);
                          setHeaderMenu(null);
                        }}
                        className="flex h-8 w-full items-center gap-2 rounded-lg px-2 text-left text-ui-sm text-foreground hover:bg-menu-hover"
                      >
                        <Archive className="size-3.5 shrink-0 text-foreground-subtle" />
                        <span>{formatMsg(locale, 'taskList.archive')}</span>
                      </button>
                      <div className="my-1 h-px bg-border" />
                      <button
                        type="button"
                        onClick={copySessionId}
                        className="flex h-8 w-full items-center gap-2 rounded-lg px-2 text-left text-ui-sm text-foreground hover:bg-menu-hover"
                      >
                        {copiedId ? (
                          <Check className="size-3.5 shrink-0 text-success" />
                        ) : (
                          <Copy className="size-3.5 shrink-0 text-foreground-subtle" />
                        )}
                        <span>
                          {copiedId
                            ? formatMsg(locale, 'common.copied')
                            : formatMsg(locale, 'chat.copySessionId')}
                        </span>
                      </button>
                </div>
              )}
            </div>
          </div>

          {headerControls}
        </header>
      )}

      {/* Scrollable conversation timeline */}
      <div ref={scrollViewportRef} className="relative min-h-0 flex-1">
        <div
          ref={scrollRef}
          data-testid="chat-stream"
          onWheelCapture={(e) => {
            if (e.deltaY < 0) {
              followingRef.current = false;
            }
          }}
          onScroll={(e) => {
            const el = e.currentTarget;
            const distFromBottom = el.scrollHeight - el.scrollTop - el.clientHeight;
            if (distFromBottom <= 48) {
              followingRef.current = true;
              if (scrolledUp) setScrolledUp(false);
            } else if (!followingRef.current && !scrolledUp) {
              setScrolledUp(true);
            }
            if (
              hiddenTurnCount > 0 &&
              !followingRef.current &&
              el.scrollTop <= 160 &&
              !prependScrollAnchorRef.current
            ) {
              loadEarlierTurns(false);
              return;
            }
            if (
              hiddenTurnCount === 0 &&
              currentStream.hasMoreHistory &&
              !currentStream.loadingOlderHistory &&
              !followingRef.current &&
              el.scrollTop <= 160 &&
              activeSessionId
            ) {
              handleLoadOlderHistory();
              return;
            }
            const scrollRect = el.getBoundingClientRect();
            const probeY = scrollRect.top + scrollRect.height * 0.25;
            let closestId = '';
            let closestDist = Number.POSITIVE_INFINITY;
            for (const it of visibleItems) {
              const node = turnRefs.current[it.id];
              if (!node) continue;
              const d = Math.abs(node.getBoundingClientRect().top - probeY);
              if (d < closestDist) {
                closestDist = d;
                closestId = it.id;
              }
            }
            if (closestId && closestId !== activeTurnId) {
              setActiveTurnId(closestId);
            }
          }}
          className={`absolute inset-0 overflow-y-auto px-4 @min-[640px]/conversation:px-8 [overflow-anchor:none] [scrollbar-gutter:stable_both-edges] ${statusTopClearanceClass} ${findOpen ? '!pt-16' : ''}`}
        >
          {isDraft ? (
            <div ref={draftHeroRef} className="flex min-h-full flex-col items-center justify-center pb-10">
              <div className="nex-draft-hero flex flex-col items-center">
                <h1 className="mb-7 text-center text-[26px] font-semibold tracking-tight text-foreground">
                  {formatMsg(locale, getGreetingKey(new Date().getHours()))}
                </h1>
              </div>

              <MagpieDetectBanner variant="workspace" />

              {currentStream.pendingUIPrompt ? (
                <InlineQuestionCard key={currentStream.pendingUIPrompt.requestId} prompt={currentStream.pendingUIPrompt} />
              ) : (
                <Composer
                  isDraft
                  locale={locale}
                  stream={currentStream}
                  models={models}
                  runners={runners}
                  selectedProviderId={selectedProviderId}
                  selectedModelId={selectedModelId}
                  thinkingEffort={thinkingEffort}
                  permissionMode={permissionMode}
                  selectedRunnerId={selectedRunnerId}
                  selectedWorkspacePath={selectedWorkspacePath}
                  activeModelLimit={activeModelMeta?.context_window || 200000}
                  activeModelAutoCompactPct={activeModelMeta?.auto_compact_threshold_pct}
                  activeModelPricing={activeModelMeta?.pricing}
                  setComposerText={setComposerText}
                  setSelectedRunner={setSelectedRunner}
                  setSelectedProvider={setSelectedProvider}
                  setSelectedModel={setSelectedModel}
                  setThinkingEffort={setThinkingEffort}
                  setPermissionMode={setPermissionMode}
                  sendPromptOrSteer={sendPromptOrSteer}
                  abortActiveSession={abortActiveSession}
                  composerText={composerText}
                />
              )}
            </div>
          ) : (
            <div ref={contentRef} className="mx-auto max-w-4xl space-y-5">
              {activeSession?.parent_session_id && (
                <div
                  data-testid="subagent-session-meta"
                  className="flex flex-wrap items-center gap-2 rounded-xl border border-border bg-surface/70 px-3 py-2 text-ui-xs text-foreground-subtle"
                >
                  <Bot className="size-3.5 shrink-0 text-success" />
                  <span className="font-medium text-foreground">
                    {activeSession.agent_profile_slug || formatMsg(locale, 'tool.subagent')}
                  </span>
                  {activeSessionModelLabel && (
                    <span
                      data-testid="subagent-session-model"
                      className="rounded bg-card px-1.5 py-0.5 font-mono text-[11px] text-foreground"
                    >
                      {activeSessionModelLabel}
                      {activeSession.thinking_effort ? ` · ${activeSession.thinking_effort}` : ''}
                    </span>
                  )}
                  {activeSessionRunnerName && (
                    <span className="rounded bg-card px-1.5 py-0.5 font-mono text-[11px] text-foreground-subtle">
                      {activeSessionRunnerName}
                    </span>
                  )}
                </div>
              )}
              {hiddenTurnCount === 0 && currentStream.hasMoreHistory && activeSessionId && (
                <div
                  data-testid="load-older-history-bar"
                  className="flex items-center justify-center gap-2 py-1"
                >
                  {currentStream.loadingOlderHistory ? (
                    <span className="text-ui-xs text-foreground-subtlest">
                      {formatMsg(locale, 'chat.loadingOlderHistory')}
                    </span>
                  ) : (
                    <button
                      type="button"
                      data-testid="load-older-history-btn"
                      onClick={handleLoadOlderHistory}
                      className="inline-flex h-7 items-center gap-1.5 rounded-full border border-border bg-card px-3.5 text-ui-xs font-medium text-foreground-subtle shadow-2xs transition-colors hover:border-border-hover hover:bg-hover hover:text-foreground"
                    >
                      <span>{formatMsg(locale, 'chat.loadOlderHistory')}</span>
                    </button>
                  )}
                </div>
              )}
              {hiddenTurnCount > 0 && (
                <div
                  data-testid="load-earlier-turns-bar"
                  className="flex items-center justify-center gap-2 py-1"
                >
                  <button
                    type="button"
                    data-testid="load-earlier-turns-btn"
                    onClick={() => loadEarlierTurns(false)}
                    className="inline-flex h-7 items-center gap-1.5 rounded-full border border-border bg-card px-3.5 text-ui-xs font-medium text-foreground-subtle shadow-2xs transition-colors hover:border-border-hover hover:bg-hover hover:text-foreground"
                  >
                    <span>
                      {formatMsg(locale, 'chat.loadEarlierTurns', {
                        count: Math.min(hiddenTurnCount, LOAD_MORE_TURNS_STEP),
                      })}
                    </span>
                  </button>
                  {hiddenTurnCount > LOAD_MORE_TURNS_STEP && (
                    <button
                      type="button"
                      data-testid="show-all-turns-btn"
                      onClick={() => loadEarlierTurns(true)}
                      className="inline-flex h-7 items-center rounded-full px-2.5 text-ui-xs text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground-subtle"
                    >
                      {formatMsg(locale, 'chat.showAllTurns', { total: items.length })}
                    </button>
                  )}
                </div>
              )}
              {(() => {
                let lastUserVisibleIdx = -1;
                for (let i = visibleItems.length - 1; i >= 0; i--) {
                  if (visibleItems[i].role === 'user') {
                    lastUserVisibleIdx = i;
                    break;
                  }
                }
                const renderItem = (item: ChatTurnItem, idx: number) => {
                  const fullIdx = hiddenTurnCount + idx;
                  const canEditTurn = !(lastCompactionIdx >= 0 && fullIdx < lastCompactionIdx);
                  return (
                    <MemoTurnItem
                      key={item.id}
                      item={item}
                      isLast={fullIdx === items.length - 1}
                      sessionRunning={Boolean(currentStream.running)}
                      canEdit={canEditTurn}
                      locale={locale}
                      registerRef={registerTurnRef}
                    />
                  );
                };
                const tailElements = (
                  <>
                    <ChatLoading
                      loading={Boolean(currentStream.running && !isCompacting && !currentStream.pendingApproval && !currentStream.pendingUIPrompt)}
                      startedAt={currentStream.runStartedAt}
                      locale={locale}
                      className="pt-0.5"
                    />
                    {currentStream.workflowSteps && currentStream.workflowSteps.length > 0 && (
                      <div
                        data-testid="workflow-progress-card"
                        className="rounded-xl border border-border bg-card/70 px-3.5 py-2.5 text-ui-xs shadow-2xs"
                      >
                        <div className="mb-1.5 flex items-center justify-between gap-2">
                          <span className="font-medium text-foreground">
                            {formatMsg(locale, 'chat.workflowProgressTitle', {
                              name: currentStream.workflowSteps[currentStream.workflowSteps.length - 1].workflow_name,
                            })}
                          </span>
                          <span className="text-foreground-subtlest tabular-nums">
                            {currentStream.workflowSteps.filter((s) => s.status === 'completed').length}/
                            {currentStream.workflowSteps.length}
                          </span>
                        </div>
                        <div className="space-y-1">
                          {currentStream.workflowSteps.map((step) => (
                            <div key={`${step.workflow_name}:${step.step_id}`} className="flex items-center justify-between gap-2 text-foreground-subtle">
                              <div className="flex min-w-0 items-center gap-1.5">
                                <span
                                  className={`inline-block size-1.5 shrink-0 rounded-full ${
                                    step.status === 'completed'
                                      ? 'bg-success'
                                      : step.status === 'failed'
                                        ? 'bg-destructive'
                                        : 'animate-pulse bg-brand-blue'
                                  }`}
                                />
                                <span className="truncate font-mono">{step.step_name}</span>
                              </div>
                              <div className="shrink-0 font-mono text-[11px] text-foreground-subtlest tabular-nums">
                                {step.duration_ms != null ? `${step.duration_ms}ms` : step.status}
                              </div>
                            </div>
                          ))}
                        </div>
                      </div>
                    )}
                    {!currentStream.running && currentStream.lastError && (
                      <StreamErrorBanner error={currentStream.lastError} locale={locale} />
                    )}
                  </>
                );

                if (lastUserVisibleIdx < 0) {
                  return (
                    <>
                      {visibleItems.map((item, idx) => renderItem(item, idx))}
                      {tailElements}
                    </>
                  );
                }

                const shouldReserveStage = isStageActive && stageMinHeight > 0;
                return (
                  <>
                    {visibleItems.slice(0, lastUserVisibleIdx).map((item, idx) => renderItem(item, idx))}
                    <div
                      data-testid="latest-turn-stage"
                      data-stage-active={isStageActive ? 'true' : 'false'}
                      className="space-y-5"
                      style={shouldReserveStage ? { minHeight: `${stageMinHeight}px` } : undefined}
                    >
                      {visibleItems.slice(lastUserVisibleIdx).map((item, offset) =>
                        renderItem(item, lastUserVisibleIdx + offset),
                      )}
                      {tailElements}
                    </div>
                  </>
                );
              })()}
            </div>
          )}
        </div>

        {/* In-conversation find bar (Cmd/Ctrl+F) */}
        {!isDraft && findOpen && (
          <div className="pointer-events-none absolute inset-x-0 top-3 z-30 flex justify-center px-4">
            <div
              data-testid="conversation-find-bar"
              className="nex-popover-down pointer-events-auto flex max-w-full items-center gap-0.5 rounded-xl border border-border bg-popover p-1 shadow-lg"
            >
              <Search className="ml-1.5 size-3.5 shrink-0 text-foreground-subtlest" />
              <input
                ref={findInputRef}
                data-testid="conversation-find-input"
                value={findQuery}
                onChange={(e) => {
                  setFindQuery(e.target.value);
                  setFindActiveIdx(0);
                }}
                onKeyDown={(e) => {
                  if (e.key === 'Escape') {
                    e.preventDefault();
                    e.stopPropagation();
                    closeConversationFind();
                    return;
                  }
                  if (e.key === 'Enter') {
                    e.preventDefault();
                    if (findMatches.length === 0) return;
                    setFindActiveIdx((idx) =>
                      e.shiftKey
                        ? (idx - 1 + findMatches.length) % findMatches.length
                        : (idx + 1) % findMatches.length,
                    );
                  }
                }}
                placeholder={formatMsg(locale, 'chat.findInConversationPlaceholder')}
                aria-label={formatMsg(locale, 'chat.findInConversation')}
                className="h-7 w-40 min-w-0 bg-transparent px-1.5 text-ui-sm text-foreground outline-none enabled:placeholder:text-nex-helper sm:w-56"
              />
              <span
                data-testid="conversation-find-count"
                className="min-w-[3.5rem] shrink-0 px-1 text-center font-mono text-ui-xs tabular-nums text-foreground-subtle"
              >
                {findQuery.trim()
                  ? findMatches.length > 0
                    ? `${findActiveIdx + 1}/${findMatches.length}`
                    : formatMsg(locale, 'chat.findNoResults')
                  : ''}
              </span>
              <button
                type="button"
                data-testid="conversation-find-prev"
                onClick={() => {
                  if (findMatches.length === 0) return;
                  setFindActiveIdx((idx) => (idx - 1 + findMatches.length) % findMatches.length);
                }}
                disabled={findMatches.length === 0}
                title={formatMsg(locale, 'chat.findPrevious')}
                aria-label={formatMsg(locale, 'chat.findPrevious')}
                className="flex size-7 shrink-0 items-center justify-center rounded-lg text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground disabled:opacity-35"
              >
                <ChevronUp className="size-3.5" />
              </button>
              <button
                type="button"
                data-testid="conversation-find-next"
                onClick={() => {
                  if (findMatches.length === 0) return;
                  setFindActiveIdx((idx) => (idx + 1) % findMatches.length);
                }}
                disabled={findMatches.length === 0}
                title={formatMsg(locale, 'chat.findNext')}
                aria-label={formatMsg(locale, 'chat.findNext')}
                className="flex size-7 shrink-0 items-center justify-center rounded-lg text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground disabled:opacity-35"
              >
                <ChevronDown className="size-3.5" />
              </button>
              <button
                type="button"
                data-testid="conversation-find-close"
                onClick={closeConversationFind}
                title={formatMsg(locale, 'chat.findClose')}
                aria-label={formatMsg(locale, 'chat.findClose')}
                className="flex size-7 shrink-0 items-center justify-center rounded-lg text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
              >
                <X className="size-3.5" />
              </button>
            </div>
          </div>
        )}

        {/* Left-edge turn tick navigator */}
        {!isDraft && tickLayout.entries.length > 0 && (
          <div
            data-testid="turn-tick-rail"
            data-tick-slot-height={tickLayout.slotHeightPx}
            style={{ maxHeight: 'calc(100% - 24px)', gap: `${tickLayout.gapPx}px` }}
            className="absolute left-1.5 top-1/2 z-20 hidden -translate-y-1/2 flex-col items-start lg:flex"
          >
            {tickLayout.entries.map(({ item, idx }) => {
              const isActive = activeTurnId ? activeTurnId === item.id : idx === items.length - 1;
              const isPreCompaction = lastCompactionIdx >= 0 && idx < lastCompactionIdx;
              const rawPreview =
                item.role === 'user'
                  ? cleanUserDisplayText(item.text)
                  : item.role === 'compaction'
                    ? formatMsg(locale, 'chat.compaction.compacted')
                    : item.role === 'background'
                      ? item.backgroundNotice?.command || item.backgroundNotice?.taskId || ''
                      : item.text || item.thinking || '';
              const preview = rawPreview.replace(/\s+/g, ' ').trim().slice(0, 36);
              const label = `${
                item.role === 'user'
                  ? formatMsg(locale, 'chat.you')
                  : item.role === 'compaction'
                    ? formatMsg(locale, 'chat.compaction.compacted')
                    : item.role === 'background'
                      ? formatMsg(locale, 'chat.background.label')
                      : 'Nex'
              } #${idx + 1}${preview ? ` · ${preview}` : ''}`;
              return (
                <button
                  key={item.id}
                  type="button"
                  data-testid={`turn-tick-${idx}`}
                  data-pre-compaction={isPreCompaction ? 'true' : undefined}
                  title={label}
                  aria-label={label}
                  onClick={() => jumpToTurn(item.id)}
                  style={{ height: `${tickLayout.slotHeightPx}px` }}
                  className={`group/tick relative flex cursor-pointer items-center px-1.5 transition-opacity focus:outline-none ${
                    isPreCompaction ? 'opacity-35 hover:opacity-80' : ''
                  }`}
                >
                  <span
                    className={`block ${tickLayout.slotHeightPx <= 5 ? 'h-[1.5px]' : 'h-[2px]'} rounded-full transition-all duration-150 ${
                      isActive
                        ? 'w-4 bg-accent'
                        : item.role === 'compaction'
                          ? 'w-4 bg-success/70'
                          : item.role === 'user'
                            ? 'w-3 bg-foreground/35 group-hover/tick:w-5 group-hover/tick:bg-foreground'
                            : 'w-2 bg-foreground/20 group-hover/tick:w-4 group-hover/tick:bg-foreground/80'
                    }`}
                  />
                  <span className="pointer-events-none absolute left-full top-1/2 z-30 ml-1.5 hidden max-w-[200px] -translate-y-1/2 truncate whitespace-nowrap rounded-md border border-border bg-popover px-2 py-0.5 text-ui-xs text-foreground shadow-md group-hover/tick:block">
                    {label}
                  </span>
                </button>
              );
            })}
          </div>
        )}

        {/* Floating scroll-to-bottom control */}
        {!isDraft && scrolledUp && (
          <div
            data-testid="scroll-to-bottom-wrap"
            className="pointer-events-none absolute inset-x-0 bottom-3 z-20 flex justify-center px-4 @min-[640px]/conversation:px-8"
          >
            <button
              type="button"
              data-testid="scroll-to-bottom-btn"
              onClick={() => scrollToBottom('smooth')}
              title={formatMsg(locale, 'chat.scrollToBottom')}
              className="nex-popover-up pointer-events-auto flex size-7 items-center justify-center rounded-full border border-border bg-card text-foreground-subtle shadow-sm transition-all hover:scale-105 hover:text-foreground active:scale-95"
            >
              <ChevronDown className="size-4" />
            </button>
          </div>
        )}

        <ConversationStatusPanel canDock={canDockStatus} />
      </div>

      {/* Sticky bottom Question Card, Plan Approval Card, or Composer (draft mode renders its own centered tray inside the canvas) */}
      {!isDraft && (
        <div className="shrink-0 px-4 pb-3.5 pt-2 @min-[640px]/conversation:px-8">
          <MagpieDetectBanner variant="workspace" />
          {currentStream.pendingUIPrompt ? (
            <InlineQuestionCard key={currentStream.pendingUIPrompt.requestId} prompt={currentStream.pendingUIPrompt} />
          ) : pendingPlanApproval && !planApprovalDismissed ? (
            <InlinePlanApprovalCard
              key={pendingPlanApproval.key}
              plan={pendingPlanApproval}
              defaultApproveMode={defaultPlanApproveMode}
              onApprove={(targetMode) => {
                setDismissedPlanKey('');
                handleSendPromptOrSteer(
                  formatMsg(locale, 'chat.planApprovedProceedWithImplementation'),
                  targetMode === 'full_access' ? 'approve_plan_full' : 'approve_plan',
                );
              }}
              onRevise={(feedback) => {
                setDismissedPlanKey('');
                handleSendPromptOrSteer(feedback);
              }}
              onDismiss={() => setDismissedPlanKey(pendingPlanApproval.key)}
            />
          ) : (
            <>
              {pendingPlanApproval && planApprovalDismissed && (
                <div
                  data-testid="plan-approval-reopen-bar"
                  className="mx-auto mb-2 flex w-full max-w-4xl items-center justify-between gap-2 rounded-xl border border-violet-500/30 bg-violet-500/8 px-3.5 py-2"
                >
                  <div className="flex min-w-0 items-center gap-2 text-ui-sm text-foreground">
                    <ListTodo className="size-4 shrink-0 text-violet-600 dark:text-violet-400" />
                    <span className="truncate font-medium">
                      {pendingPlanApproval.title || formatMsg(locale, 'planCard.defaultTitle')}
                    </span>
                  </div>
                  <button
                    type="button"
                    data-testid="plan-reopen-btn"
                    onClick={() => setDismissedPlanKey('')}
                    className="h-7 shrink-0 rounded-lg bg-foreground px-3 text-ui-xs font-medium text-background transition-opacity hover:opacity-90"
                  >
                    {formatMsg(locale, 'planCard.reviewPlan')}
                  </button>
                </div>
              )}
              <Composer
                isDraft={false}
                locale={locale}
                stream={currentStream}
                models={models}
                runners={runners}
                selectedProviderId={selectedProviderId}
                selectedModelId={selectedModelId}
                thinkingEffort={thinkingEffort}
                permissionMode={permissionMode}
                selectedRunnerId={selectedRunnerId}
                selectedWorkspacePath={selectedWorkspacePath}
                activeModelLimit={activeModelMeta?.context_window || 200000}
                activeModelAutoCompactPct={activeModelMeta?.auto_compact_threshold_pct}
                activeModelPricing={activeModelMeta?.pricing}
                setComposerText={setComposerText}
                setSelectedRunner={setSelectedRunner}
                setSelectedProvider={setSelectedProvider}
                setSelectedModel={setSelectedModel}
                setThinkingEffort={setThinkingEffort}
                setPermissionMode={setPermissionMode}
                sendPromptOrSteer={handleSendPromptOrSteer}
                abortActiveSession={abortActiveSession}
                composerText={composerText}
              />
            </>
          )}
        </div>
      )}
      <AboutModal open={aboutOpen} onClose={() => setAboutOpen(false)} />
    </section>
  );
}
