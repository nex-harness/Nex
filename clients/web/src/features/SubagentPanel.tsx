import {
  AlertCircle,
  Bot,
  Brain,
  Cpu,
  Loader2,
  Monitor,
} from 'lucide-react';
import { useEffect, useMemo, useRef } from 'react';
import { formatEffortValue } from '../core/effort';
import { getRunnerTint } from '../core/runnerColors';
import {
  formatModelDisplayName,
  resolveModelRefLabel,
  resolveSubagentChildSession,
} from '../core/sessionRefs';
import { useNexStore } from '../core/store';
import { ChatTurnItem, SessionRecord, SubagentInspectorData, ToolCallCard } from '../core/types';
import { formatMsg, type LocaleCode } from '../i18n/messages';
import { renderWebTimelineNode } from './ConversationPane';
import { MarkdownRenderer } from './MarkdownRenderer';
import { buildTurnTimeline } from './turnTimeline';

type SubagentStatus = 'running' | 'done' | 'error';

function parseToolArgs(tc?: ToolCallCard): Record<string, unknown> {
  if (!tc) return {};
  try {
    const parsed = JSON.parse(tc.argsText || '{}');
    return parsed && typeof parsed === 'object' ? (parsed as Record<string, unknown>) : {};
  } catch {
    return {};
  }
}

function findToolCallById(items: ChatTurnItem[] | undefined, toolCallId: string): ToolCallCard | undefined {
  if (!items || !toolCallId) return undefined;
  for (let i = items.length - 1; i >= 0; i--) {
    const tc = items[i].toolCalls.find((t) => t.id === toolCallId);
    if (tc) return tc;
  }
  return undefined;
}

function findSessionRecord(
  sessions: SessionRecord[],
  childSessionsByParent: Record<string, SessionRecord[]>,
  sessionId: string | undefined,
): SessionRecord | undefined {
  if (!sessionId) return undefined;
  const direct = sessions.find((s) => s.id === sessionId);
  if (direct) return direct;
  for (const children of Object.values(childSessionsByParent)) {
    const hit = children.find((c) => c.id === sessionId);
    if (hit) return hit;
  }
  return undefined;
}

function normalizeText(raw: string): string {
  return (raw || '').replace(/\s+/g, ' ').trim();
}

function isPlaceholderSubagentOutput(raw: string): boolean {
  return /^\[subagent\s+\S*\s*running\.\.\.\]$/i.test(raw.trim());
}

interface SubagentSpawnMetadata {
  agent_id?: string;
  session_id?: string;
  status?: string;
}

/** Background subagent tool calls return `{ agent_id, session_id, status: "running" }` JSON. */
function parseSubagentSpawnMetadata(raw: string): SubagentSpawnMetadata | null {
  const trimmed = (raw || '').trim();
  if (!trimmed.startsWith('{')) return null;
  try {
    const parsed = JSON.parse(trimmed) as Record<string, unknown>;
    if (typeof parsed.agent_id === 'string' && typeof parsed.session_id === 'string') {
      return {
        agent_id: parsed.agent_id,
        session_id: parsed.session_id,
        status: typeof parsed.status === 'string' ? parsed.status : undefined,
      };
    }
  } catch {
    // ignore non-JSON output
  }
  return null;
}

function SubagentStatusPill({ status, locale }: { status: SubagentStatus; locale: LocaleCode }) {
  const label = formatMsg(
    locale,
    status === 'running'
      ? 'subagent.status.running'
      : status === 'error'
        ? 'subagent.status.error'
        : 'subagent.status.done',
  );
  const tone =
    status === 'running'
      ? 'bg-success/12 text-success'
      : status === 'error'
        ? 'bg-destructive/12 text-destructive'
        : 'bg-surface text-foreground-subtle';
  const dot =
    status === 'running'
      ? 'animate-pulse bg-success'
      : status === 'error'
        ? 'bg-destructive'
        : 'bg-foreground-subtlest';
  return (
    <span
      data-testid="subagent-panel-status"
      className={`inline-flex shrink-0 items-center gap-1 rounded-full px-1.5 py-0.5 text-[11px] font-medium leading-none ${tone}`}
    >
      <span className={`size-1.5 rounded-full ${dot}`} />
      <span>{label}</span>
    </span>
  );
}

function SubagentTurnItem({ item, locale }: { item: ChatTurnItem; locale: LocaleCode }) {
  const nodes = useMemo(() => buildTurnTimeline(item), [item]);
  if (nodes.length === 0) return null;
  return (
    <div className="min-w-0 space-y-2" data-testid={`subagent-turn-${item.id}`}>
      {nodes.map((node) => renderWebTimelineNode(node, locale, false))}
    </div>
  );
}

function SubagentProcessEmpty({ status, locale }: { status: SubagentStatus; locale: LocaleCode }) {
  if (status === 'running') {
    return (
      <div
        data-testid="subagent-process-waiting"
        className="flex items-center gap-2 rounded-lg border border-dashed border-border px-3 py-2.5 text-ui-sm text-foreground-subtle"
      >
        <Loader2 className="size-3.5 shrink-0 animate-spin text-foreground-subtlest" />
        <span>{formatMsg(locale, 'subagent.waitingProcess')}</span>
      </div>
    );
  }
  return (
    <div className="text-ui-sm text-foreground-subtlest">{formatMsg(locale, 'subagent.noProcess')}</div>
  );
}

export function SubagentPanel({ data }: { data: SubagentInspectorData }) {
  const locale = useNexStore((s) => s.locale);
  const activeSessionId = useNexStore((s) => s.activeSessionId);
  const streams = useNexStore((s) => s.streams);
  const childSessionsByParent = useNexStore((s) => s.childSessionsByParent);
  const sessions = useNexStore((s) => s.sessions);
  const models = useNexStore((s) => s.models);
  const runners = useNexStore((s) => s.runners);
  const ensureSessionStream = useNexStore((s) => s.ensureSessionStream);
  const refreshSessions = useNexStore((s) => s.refreshSessions);

  const parentSessionId = data.parentSessionId || activeSessionId || undefined;
  const parentStream = parentSessionId ? streams[parentSessionId] : undefined;
  const toolCall = useMemo(
    () => findToolCallById(parentStream?.items, data.toolCallId),
    [parentStream?.items, data.toolCallId],
  );
  const args = useMemo(() => parseToolArgs(toolCall), [toolCall]);

  const agentName =
    String(args.agent_type || args.agent || args.name || data.agentName || '').trim() ||
    formatMsg(locale, 'tool.subagent');
  const prompt = String(args.prompt || args.description || '').trim() || data.prompt;

  const childSessions = parentSessionId ? childSessionsByParent[parentSessionId] || [] : [];
  const child = useMemo(
    () =>
      resolveSubagentChildSession({
        childSessions,
        toolCallId: data.toolCallId,
        childSessionId: data.childSessionId,
        agentName,
        prompt,
      }),
    [childSessions, data.toolCallId, data.childSessionId, agentName, prompt],
  );
  const spawnMeta = useMemo(
    () => parseSubagentSpawnMetadata(toolCall?.finalOutput || toolCall?.streamOutput || ''),
    [toolCall],
  );
  const childId = child?.id || spawnMeta?.session_id || data.childSessionId;
  const childStream = childId ? streams[childId] : undefined;

  const childRunning = child?.status === 'running' || Boolean(childStream?.running);
  const status: SubagentStatus =
    childStream?.lastError || child?.status === 'error' || toolCall?.status === 'error'
      ? 'error'
      : childRunning || toolCall?.status === 'running'
        ? 'running'
        : toolCall?.status === 'completed'
          ? 'done'
          : data.status;

  const parentSession = findSessionRecord(sessions, childSessionsByParent, parentSessionId);
  const explicitModel = typeof args.model === 'string' ? args.model : '';
  const modelLabel =
    (child?.model_id ? formatModelDisplayName(models, child.model_id, child.provider_id) : '') ||
    resolveModelRefLabel(models, explicitModel) ||
    data.model ||
    (parentSession?.model_id
      ? formatModelDisplayName(models, parentSession.model_id, parentSession.provider_id)
      : '');
  const effortRaw = child?.thinking_effort || data.thinkingEffort || '';
  const effortLabel = formatEffortValue(effortRaw, locale) || formatMsg(locale, 'subagent.effortDefault');
  const runnerId =
    child?.runner_id ||
    data.runnerId ||
    (typeof args.target_runner_id === 'string' ? args.target_runner_id.trim() : '') ||
    parentSession?.runner_id ||
    '';
  const runnerMeta = runners.find((r) => r.id === runnerId);
  const runnerName = runnerMeta?.name || runnerId;
  const runnerTint = runnerId
    ? getRunnerTint(runnerId, runnerMeta?.status, runners.length > 1 ? 'tinted' : 'neutral', runnerMeta?.color)
    : null;

  // Hydrate + live-subscribe the child session stream whenever the panel resolves a child session.
  useEffect(() => {
    if (!childId) return;
    // A background spawn can return an id before its session metadata arrives.
    if (childId !== data.childSessionId) {
      useNexStore.setState((s) => ({
        rightTabs: s.rightTabs.map((tab) => tab.subagent === data
          ? { ...tab, subagent: { ...data, childSessionId: childId } }
          : tab),
      }));
    }
    void ensureSessionStream(childId);
  }, [childId, data, ensureSessionStream]);

  // Fallback: if the child session meta was missed (e.g. started before connect), refresh the
  // lightweight session list until the bubbled/loaded record appears.
  useEffect(() => {
    if (child || status !== 'running') return;
    void refreshSessions();
    const timer = setInterval(() => void refreshSessions(), 2500);
    return () => clearInterval(timer);
  }, [child, status, refreshSessions]);

  const initialPromptNorm = useMemo(() => normalizeText(prompt), [prompt]);
  const visibleProcessItems = useMemo(
    () =>
      (childStream?.items || []).filter((it) => {
        if (it.role === 'assistant') return true;
        if (it.role !== 'user') return false;
        const norm = normalizeText(it.text);
        if (!norm) return false;
        return norm !== initialPromptNorm;
      }),
    [childStream?.items, initialPromptNorm],
  );

  const rawOutput = (toolCall?.finalOutput || toolCall?.streamOutput || data.resultText || '').trim();
  const finalOutput =
    isPlaceholderSubagentOutput(rawOutput) || parseSubagentSpawnMetadata(rawOutput) ? '' : rawOutput;
  const lastAssistantText = useMemo(() => {
    for (let i = visibleProcessItems.length - 1; i >= 0; i--) {
      const it = visibleProcessItems[i];
      if (it.role === 'assistant' && it.text.trim()) return normalizeText(it.text);
    }
    return '';
  }, [visibleProcessItems]);
  const showOutput =
    Boolean(finalOutput) &&
    (visibleProcessItems.length === 0 || normalizeText(finalOutput) !== lastAssistantText);

  const scrollRef = useRef<HTMLDivElement | null>(null);
  const stickToBottomRef = useRef(true);
  useEffect(() => {
    const el = scrollRef.current;
    if (!el || !stickToBottomRef.current) return;
    el.scrollTop = el.scrollHeight;
  }, [childStream?.lastSeq, visibleProcessItems.length, status]);

  const title = data.title || prompt || agentName;

  return (
    <div className="nex-view-enter flex h-full flex-col overflow-hidden text-ui-base" data-testid="subagent-panel">
      <div className="shrink-0 border-b border-border px-4 py-3">
        <div className="flex items-start gap-2">
          <Bot
            className={`mt-0.5 size-4 shrink-0 ${
              status === 'running'
                ? 'animate-pulse text-success'
                : status === 'error'
                  ? 'text-destructive'
                  : 'text-foreground-subtle'
            }`}
          />
          <div className="min-w-0 flex-1">
            <div className="truncate font-semibold text-foreground" title={title}>
              {title}
            </div>
            <div className="mt-1 flex flex-wrap items-center gap-1.5 text-ui-xs text-foreground-subtle">
              <span
                data-testid="subagent-panel-agent"
                className="rounded bg-surface px-1.5 py-0.5 font-mono text-[11px] leading-none text-foreground-subtle"
              >
                {agentName}
              </span>
              <SubagentStatusPill status={status} locale={locale} />
              {modelLabel && (
                <span
                  data-testid="subagent-panel-model"
                  className="inline-flex items-center gap-1 rounded bg-surface px-1.5 py-0.5 text-[11px] leading-none text-foreground-subtle"
                >
                  <Cpu className="size-3 shrink-0" />
                  <span className="max-w-[180px] truncate font-mono">{modelLabel}</span>
                </span>
              )}
              <span
                data-testid="subagent-panel-effort"
                className="inline-flex items-center gap-1 rounded bg-surface px-1.5 py-0.5 text-[11px] leading-none text-foreground-subtle"
              >
                <Brain className="size-3 shrink-0" />
                <span>
                  {formatMsg(locale, 'subagent.effort')} {effortLabel}
                </span>
              </span>
              {runnerName && (
                <span
                  data-testid="subagent-panel-runner"
                  title={runnerId}
                  className={`inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] leading-none ${
                    runnerTint?.badge || 'bg-surface text-foreground-subtle'
                  }`}
                >
                  <Monitor className="size-3 shrink-0" />
                  <span className="max-w-[160px] truncate">{runnerName}</span>
                </span>
              )}
            </div>
          </div>
        </div>
      </div>

      <div
        ref={scrollRef}
        onScroll={(e) => {
          const el = e.currentTarget;
          stickToBottomRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 48;
        }}
        className="min-h-0 flex-1 space-y-3 overflow-y-auto px-4 py-3"
      >
        {prompt && (
          <div className="rounded-lg border border-border bg-secondary/40 p-3">
            <div className="mb-1 text-ui-xs font-medium text-foreground-subtle">
              {formatMsg(locale, 'subagent.taskPrompt')}
            </div>
            <div className="whitespace-pre-wrap text-ui-sm text-foreground">{prompt}</div>
          </div>
        )}

        <div data-testid="subagent-process">
          <div className="mb-1 flex items-center gap-2 text-ui-xs font-medium text-foreground-subtle">
            <span>{formatMsg(locale, 'subagent.process')}</span>
            {status === 'running' && <Loader2 className="size-3 animate-spin text-foreground-subtlest" />}
          </div>
          {visibleProcessItems.length > 0 ? (
            <div className="space-y-3">
              {visibleProcessItems.map((item) =>
                item.role === 'user' ? (
                  <div
                    key={item.id}
                    data-testid={`subagent-steer-${item.id}`}
                    className="rounded-lg border border-border bg-surface/60 px-3 py-2"
                  >
                    <div className="mb-0.5 text-ui-xs font-medium text-foreground-subtle">
                      {formatMsg(locale, 'subagent.steering')}
                    </div>
                    <div className="whitespace-pre-wrap text-ui-sm text-foreground-subtle">{item.text}</div>
                  </div>
                ) : (
                  <SubagentTurnItem key={item.id} item={item} locale={locale} />
                ),
              )}
            </div>
          ) : (
            <SubagentProcessEmpty status={status} locale={locale} />
          )}
          {childStream?.lastError && (
            <div className="mt-2 flex items-start gap-2 rounded-lg border border-destructive/30 bg-destructive-surface/40 px-3 py-2 text-ui-sm text-destructive">
              <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
              <span className="min-w-0 whitespace-pre-wrap break-words">{childStream.lastError}</span>
            </div>
          )}
        </div>

        {showOutput && (
          <div data-testid="subagent-output">
            <div className="mb-1 text-ui-xs font-medium text-foreground-subtle">
              {formatMsg(locale, 'subagent.output')}
            </div>
            <MarkdownRenderer content={finalOutput} />
          </div>
        )}
      </div>
    </div>
  );
}
