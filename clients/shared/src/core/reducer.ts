import {
  ApprovalScopeKind,
  AssistantTimelinePart,
  BackgroundNoticeCard,
  BackgroundTaskItem,
  ChatTurnItem,
  CompactionCard,
  ContextCategoryItem,
  GoalDividerCard,
  GoalEntry,
  GoalPhase,
  PendingApproval,
  PendingUIPrompt,
  TodoItem,
  TurnTelemetry,
  UIPromptOption,
  UIPromptQuestion,
  WorkflowStepEntry,
} from './types';
import { computeDiffStats, extractToolTodos, normalizeToolName } from './toolNormalization';

export interface SessionStreamState {
  firstSeq?: number;
  hasMoreHistory?: boolean;
  loadingOlderHistory?: boolean;
  lastSeq: number;
  running: boolean;
  runStartedAt?: number;
  items: ChatTurnItem[];
  latestTelemetry: TurnTelemetry | null;
  turnTelemetries: TurnTelemetry[];
  /** Unix timestamp (seconds) of the latest completed full compaction (excluding microcompact). */
  lastCompactedAt?: number;
  uiBadges: Record<string, string>;
  pendingApproval: PendingApproval | null;
  pendingUIPrompt: PendingUIPrompt | null;
  todos: TodoItem[];
  goals: GoalEntry[];
  workflowSteps?: WorkflowStepEntry[];
  backgroundTasks?: BackgroundTaskItem[];
  lastError?: string;
}

export function emptyStreamState(): SessionStreamState {
  return {
    lastSeq: 0,
    running: false,
    runStartedAt: undefined,
    items: [],
    latestTelemetry: null,
    turnTelemetries: [],
    lastCompactedAt: undefined,
    uiBadges: {},
    pendingApproval: null,
    pendingUIPrompt: null,
    todos: [],
    goals: [],
    workflowSteps: [],
    backgroundTasks: [],
    lastError: undefined,
  };
}

/** todo_write is emitted by harnesses as `todo_write` and by ACP/external agents as `TodoWrite`, `update_steps`, `update_plan`, etc. */
export function isTodoWriteTool(name: string): boolean {
  return normalizeToolName(name) === 'todo_write';
}

function mergeToolArgsText(prevArgsText: string, rawArgs: unknown): string {
  if (rawArgs === undefined || rawArgs === null) return prevArgsText;
  const serialized = typeof rawArgs === 'string' ? rawArgs : JSON.stringify(rawArgs);
  const trimmed = (serialized || '').trim();
  if (!trimmed || trimmed === '{}' || trimmed === 'null') return prevArgsText;
  return serialized;
}

function normalizeTodoStatus(raw: unknown): TodoItem['status'] {
  return raw === 'completed' || raw === 'in_progress' ? raw : 'pending';
}

/**
 * Normalizes a raw `todos` array (from `arguments.todos` or `tool_result.metadata.todos`) into
 * strictly typed TodoItem records. Returns null when the payload is not an array so callers can
 * keep the previous reference untouched.
 */
export function normalizeTodos(raw: unknown): TodoItem[] | null {
  if (!Array.isArray(raw)) return null;
  const out: TodoItem[] = [];
  for (const entry of raw) {
    if (!entry || typeof entry !== 'object') continue;
    const rec = entry as Record<string, unknown>;
    const content = typeof rec.content === 'string' ? rec.content.trim() : '';
    if (!content) continue;
    const priority =
      rec.priority === 'high' || rec.priority === 'medium' || rec.priority === 'low' ? rec.priority : undefined;
    const item: TodoItem = {
      content,
      status: normalizeTodoStatus(rec.status),
    };
    if (priority) item.priority = priority;
    out.push(item);
  }
  return out;
}

function parseArgumentTodos(rawArgs: unknown): TodoItem[] | null {
  if (typeof rawArgs === 'string') {
    try {
      return parseArgumentTodos(JSON.parse(rawArgs));
    } catch {
      return null;
    }
  }
  if (!rawArgs || typeof rawArgs !== 'object') return null;
  return extractToolTodos(rawArgs as Record<string, unknown>);
}

function countTodos(todos: TodoItem[]): { completed: number; total: number } {
  return {
    completed: todos.filter((t) => t.status === 'completed').length,
    total: todos.length,
  };
}

/** Extracts a concise goal title from a `/goal …` prompt or an `<untrusted_objective>` wrapper. */
export function parseGoalTitle(text: string): string | null {
  const trimmed = (text || '').trim();
  if (!trimmed) return null;
  const lower = trimmed.toLowerCase();
  const openIdx = lower.indexOf('<untrusted_objective>');
  if (openIdx >= 0) {
    const afterOpen = trimmed.slice(openIdx + '<untrusted_objective>'.length);
    const closeIdx = afterOpen.toLowerCase().indexOf('</untrusted_objective>');
    const body = (closeIdx >= 0 ? afterOpen.slice(0, closeIdx) : afterOpen).trim();
    return body || null;
  }
  if (/^\/goal(?:\s|$)/i.test(trimmed)) {
    const body = trimmed.replace(/^\/goal\s*/i, '').trim();
    return body || null;
  }
  return null;
}

/**
 * Parses a synthetic runner-injected background completion notification (stored as a user turn so
 * the model wakes up with the result) into a structured BackgroundNoticeCard for non-user rendering.
 */
export function parseBackgroundNotice(text: string): BackgroundNoticeCard | null {
  const trimmed = (text || '').trim();
  if (!trimmed.startsWith('[Background ')) return null;

  const nlIdx = trimmed.indexOf('\n');
  const firstLine = (nlIdx >= 0 ? trimmed.slice(0, nlIdx) : trimmed).trim();
  const rest = nlIdx >= 0 ? trimmed.slice(nlIdx + 1) : '';

  const cmdMatch = firstLine.match(/^\[Background command\s+(\S+)\s+(\S+?)(?:\s+\(exit_code=(-?\d+)\))?\]$/);
  if (cmdMatch) {
    const [, taskId, status, exitCodeRaw] = cmdMatch;
    const exitCode = exitCodeRaw !== undefined ? Number(exitCodeRaw) : undefined;
    let command: string | undefined;
    let output: string | undefined;
    const lines = rest.split('\n');
    let idx = 0;
    if (lines[idx] && lines[idx].startsWith('Command: ')) {
      command = lines[idx].slice('Command: '.length).trim();
      idx++;
    }
    if (lines[idx] && lines[idx].trim() === 'Output:') {
      idx++;
    }
    const tail = lines.slice(idx).join('\n').trim();
    if (tail) output = tail;
    return {
      kind: 'command',
      taskId,
      status,
      ...(exitCode !== undefined && Number.isFinite(exitCode) ? { exitCode } : {}),
      ...(command ? { command } : {}),
      ...(output ? { output } : {}),
    };
  }

  const subMatch = firstLine.match(/^\[Background subagent\s+(\S+)\s+(\S+)\]$/);
  if (subMatch) {
    const [, taskId, status] = subMatch;
    const output = rest.trim() || undefined;
    return {
      kind: 'subagent',
      taskId,
      status,
      ...(output ? { output } : {}),
    };
  }

  return null;
}

/**
 * Normalizes a user message for optimistic-vs-authoritative reconciliation so a
 * `/goal <objective>` optimistic bubble matches the runner-rewritten
 * `<untrusted_objective>...</untrusted_objective>` authoritative user message
 * instead of rendering duplicate user bubbles.
 */
function canonicalUserTextForMatch(raw: string): string {
  const trimmed = (raw || '').trim();
  if (!trimmed) return '';
  const goalMatch = trimmed.match(/<untrusted_objective>\s*([\s\S]*?)\s*<\/untrusted_objective>/i);
  if (goalMatch && goalMatch[1]) {
    return `/goal ${goalMatch[1].trim()}`;
  }
  const slashGoal = trimmed.match(/^\/goal(?:\s+([\s\S]*))?$/i);
  if (slashGoal) {
    const obj = (slashGoal[1] || '').trim();
    return obj ? `/goal ${obj}` : '/goal';
  }
  return trimmed;
}

function isOptimisticUserMatch(optimisticText: string, authText: string): boolean {
  if (!optimisticText) return true;
  if (optimisticText.trim() === authText.trim()) return true;
  const optCanon = canonicalUserTextForMatch(optimisticText);
  const authCanon = canonicalUserTextForMatch(authText);
  return Boolean(optCanon && authCanon && optCanon === authCanon);
}

/** Seals any trailing streaming/optimistic turns and settles dangling running tool calls. */
export function sealRunningItems(items: ChatTurnItem[]): ChatTurnItem[] {
  const needsSeal = items.some(
    (it) =>
      it.streaming ||
      it.optimistic ||
      it.compaction?.status === 'compacting' ||
      it.toolCalls.some((tc) => tc.status === 'running') ||
      Boolean(it.parts?.some((pt) => (pt.kind === 'thinking' || pt.kind === 'text') && pt.streaming)),
  );
  if (!needsSeal) return items;
  const now = Date.now();
  return items.map((it) => {
    const hasRunningTool = it.toolCalls.some((tc) => tc.status === 'running');
    const hasRunningCompaction = it.compaction?.status === 'compacting';
    const hasStreamingPart = Boolean(
      it.parts?.some((pt) => (pt.kind === 'thinking' || pt.kind === 'text') && pt.streaming),
    );
    if (!it.streaming && !it.optimistic && !hasRunningTool && !hasRunningCompaction && !hasStreamingPart) return it;
    return {
      ...it,
      streaming: false,
      optimistic: false,
      ...(hasStreamingPart && it.parts
        ? {
            parts: it.parts.map((pt) =>
              pt.kind === 'thinking' && pt.streaming
                ? { ...pt, streaming: false, endedAt: pt.endedAt ?? now }
                : pt.kind === 'text' && pt.streaming
                  ? { ...pt, streaming: false }
                  : pt,
            ),
          }
        : {}),
      ...(hasRunningCompaction && it.compaction
        ? { compaction: { ...it.compaction, status: 'failed' as const } }
        : {}),
      toolCalls: hasRunningTool
        ? it.toolCalls.map((tc) =>
            tc.status === 'running'
              ? { ...tc, status: 'error' as const, finalOutput: tc.finalOutput || tc.streamOutput }
              : tc,
          )
        : it.toolCalls,
    };
  });
}

export function mergeCompactedTelemetry(
  baseTelemetry: TurnTelemetry | null,
  afterTokens: number,
  options: {
    id: string;
    sessionId: string;
    turnIdx: number;
    runnerId: string;
    recordedAtSec: number;
    inlineMessages?: string;
  },
): TurnTelemetry {
  const prevWin = baseTelemetry?.context_window || 200000;
  const baseBreakdown = baseTelemetry?.breakdown || [];
  const nonMsgItems = baseBreakdown.filter((b) => b.category !== 'messages');
  const nonMsgTokens = nonMsgItems.reduce((acc, b) => acc + (b.tokens || 0), 0);
  const sectionTokens = nonMsgItems
    .filter((b) => b.category === 'system_prompt' || b.category === 'skills' || b.category === 'meta_context')
    .reduce((acc, b) => acc + (b.tokens || 0), 0);

  const messagesTokens =
    baseBreakdown.length > 0 && afterTokens > sectionTokens ? afterTokens - sectionTokens : afterTokens;
  const totalTokens = messagesTokens + nonMsgTokens;
  const pct = prevWin > 0 ? Math.min(100, Number(((totalTokens * 100) / prevWin).toFixed(1))) : 0;
  const pctFor = (tokens: number): number =>
    totalTokens > 0 ? Number(((tokens * 100) / totalTokens).toFixed(1)) : 0;

  const nextBreakdown: ContextCategoryItem[] =
    baseBreakdown.length > 0
      ? baseBreakdown.map((b) =>
          b.category === 'messages'
            ? {
                ...b,
                tokens: messagesTokens,
                pct: pctFor(messagesTokens),
                blob_hash: '',
                inline_content: options.inlineMessages ?? b.inline_content,
              }
            : { ...b, pct: pctFor(b.tokens) },
        )
      : [
          {
            category: 'messages' as const,
            bytes: 0,
            tokens: messagesTokens,
            pct: 100,
            blob_hash: '',
            inline_content: options.inlineMessages,
          },
        ];

  return baseTelemetry
    ? {
        ...baseTelemetry,
        id: options.id,
        total_context_tokens: totalTokens,
        window_utilization_pct: pct,
        input_tokens: totalTokens,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
        output_tokens: 0,
        raw_trace_blob_hash: '',
        breakdown: nextBreakdown,
        recorded_at: options.recordedAtSec,
      }
    : {
        id: options.id,
        session_id: options.sessionId,
        turn_idx: options.turnIdx,
        runner_id: options.runnerId,
        provider_id: '',
        model_id: '',
        trigger_source: 'chat',
        context_window: prevWin,
        total_context_tokens: totalTokens,
        window_utilization_pct: pct,
        input_tokens: totalTokens,
        output_tokens: 0,
        reasoning_tokens: 0,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
        cache_hit_rate_pct: 0,
        estimated_cost_usd: 0,
        cache_saved_usd: 0,
        breakdown: nextBreakdown,
        system_prompt_blob_hash: '',
        raw_trace_blob_hash: '',
        ttft_ms: 0,
        duration_ms: 0,
        recorded_at: options.recordedAtSec,
      };
}

export interface RawSessionEventRow {
  session_id: string;
  seq: number;
  turn_idx: number;
  event_type: string;
  payload: Record<string, unknown>;
  created_at?: number;
}

/**
 * O(tail) reducer preserving exact object references for all earlier historical ChatTurnItems
 * so memoized turn rows NEVER re-render during high-frequency streaming!
 */
export function applySessionEvent(
  prev: SessionStreamState,
  runnerId: string,
  ev: RawSessionEventRow,
): SessionStreamState {
  if (ev.seq > 0 && ev.seq <= prev.lastSeq) {
    return prev;
  }

  let items = prev.items;
  let running = prev.running;
  let runStartedAt = prev.runStartedAt;
  let latestTelemetry = prev.latestTelemetry;
  let turnTelemetries = prev.turnTelemetries || [];
  let lastCompactedAt = prev.lastCompactedAt;
  let uiBadges = prev.uiBadges;
  let pendingApproval = prev.pendingApproval;
  let pendingUIPrompt = prev.pendingUIPrompt;
  let todos = prev.todos;
  let goals = prev.goals;
  let backgroundTasks = prev.backgroundTasks || [];
  let lastError = prev.lastError;

  const p = ev.payload || {};

  const sameTodos = (a: TodoItem[], b: TodoItem[]): boolean =>
    a === b ||
    (a.length === b.length &&
      a.every(
        (it, i) =>
          it.content === b[i].content && it.status === b[i].status && (it.priority || '') === (b[i].priority || ''),
      ));

  // Syncs the latest completed/total counters onto the active goal iteration (if any).
  const applyTodos = (next: TodoItem[] | null) => {
    if (!next) return;
    if (sameTodos(todos, next)) return;
    todos = next;
    if (goals.length === 0) return;
    const counts = countTodos(next);
    let targetIdx = -1;
    for (let i = goals.length - 1; i >= 0; i--) {
      if (goals[i].status === 'running') {
        targetIdx = i;
        break;
      }
    }
    if (targetIdx < 0) targetIdx = goals.length - 1;
    const target = goals[targetIdx];
    if (target.completedTodos === counts.completed && target.totalTodos === counts.total) return;
    const nextGoals = goals.slice();
    nextGoals[targetIdx] = { ...target, completedTodos: counts.completed, totalTodos: counts.total };
    goals = nextGoals;
  };

  const findToolName = (callId: string): string => {
    for (let i = items.length - 1; i >= 0; i--) {
      const it = items[i];
      if (it.role !== 'assistant') continue;
      const tc = it.toolCalls.find((t) => t.id === callId);
      if (tc) return tc.name;
    }
    return '';
  };

  // Clones ONLY the tail assistant item (or appends a new one if the last item was a user message),
  // keeping items[0 .. len-2] reference-identical (`prev.items[i] === next.items[i]`)!
  // If an optimistic steer user bubble is sitting at the tail while the previous assistant turn
  // is still flushing its final partial/interrupted events, route those trailing assistant updates
  // to the preceding streaming assistant item so the optimistic steer bubble stays cleanly at the end.
  const cloneOrAppendTailAssistant = (): ChatTurnItem => {
    const lastIdx = items.length - 1;
    if (lastIdx >= 0 && items[lastIdx].role === 'assistant') {
      const prevTail = items[lastIdx];
      const cloned: ChatTurnItem = {
        ...prevTail,
        toolCalls: prevTail.toolCalls,
        streaming: true,
      };
      items = items.slice();
      items[lastIdx] = cloned;
      return cloned;
    }
    if (lastIdx >= 1 && items[lastIdx].role === 'user' && items[lastIdx].optimistic) {
      const beforeOpt = items[lastIdx - 1];
      if (beforeOpt.role === 'assistant' && beforeOpt.streaming) {
        const cloned: ChatTurnItem = {
          ...beforeOpt,
          toolCalls: beforeOpt.toolCalls,
          streaming: true,
        };
        items = items.slice();
        items[lastIdx - 1] = cloned;
        return cloned;
      }
    }
    const created: ChatTurnItem = {
      id: `ast_${ev.seq || Date.now()}`,
      startSeq: ev.seq > 0 ? ev.seq : undefined,
      role: 'assistant',
      text: '',
      thinking: '',
      toolCalls: [],
      streaming: true,
    };
    items = [...items, created];
    return created;
  };

  // Mutates ONLY the single item containing callId (scanning backwards from tail in O(tail) time!).
  const updateToolCallFromTail = (
    callId: string,
    updater: (tc: ChatTurnItem['toolCalls'][number]) => ChatTurnItem['toolCalls'][number],
  ) => {
    for (let i = items.length - 1; i >= 0; i--) {
      const it = items[i];
      if (it.role !== 'assistant') continue;
      const tcIdx = it.toolCalls.findIndex((tc) => tc.id === callId);
      if (tcIdx >= 0) {
        const nextTools = it.toolCalls.slice();
        nextTools[tcIdx] = updater(nextTools[tcIdx]);
        const nextItems = items.slice();
        nextItems[i] = { ...it, toolCalls: nextTools };
        items = nextItems;
        return;
      }
    }
  };

  const eventTimestamp = (fallbackNow = Date.now()): number => {
    if (typeof ev.created_at === 'number' && Number.isFinite(ev.created_at) && ev.created_at > 0) {
      return ev.created_at < 1e12 ? ev.created_at * 1000 : ev.created_at;
    }
    const msgObj = p.message as { timestamp?: unknown } | undefined;
    if (msgObj && typeof msgObj.timestamp === 'number' && Number.isFinite(msgObj.timestamp) && msgObj.timestamp > 0) {
      return msgObj.timestamp < 1e12 ? msgObj.timestamp * 1000 : msgObj.timestamp;
    }
    return fallbackNow;
  };

  switch (ev.event_type) {
    case 'agent_start':
      running = true;
      lastError = undefined;
      if (!runStartedAt) runStartedAt = eventTimestamp();
      if (uiBadges['hook_continue'] || uiBadges['auto-continue']) {
        const nextBadges = { ...uiBadges };
        delete nextBadges['hook_continue'];
        delete nextBadges['auto-continue'];
        uiBadges = nextBadges;
      }
      break;

    case 'turn_start':
      // History is replayed from the newest page only, so a long run's original
      // agent_start may be outside the window. Any turn marker proves the run is
      // still active until its closing agent_end.
      running = true;
      if (!runStartedAt) runStartedAt = eventTimestamp();
      break;

    case 'agent_end': {
      running = false;
      runStartedAt = undefined;
      pendingUIPrompt = null;
      pendingApproval = null;
      items = sealRunningItems(items);
      if (typeof p.error === 'string' && p.error.trim()) {
        lastError = p.error.trim();
      }
      if (goals.some((g) => g.status === 'running')) {
        const completedAt = eventTimestamp();
        const reason = String(p.reason || '').trim().toLowerCase();
        const errText = typeof p.error === 'string' && p.error.trim() ? p.error.trim() : undefined;
        goals = goals.map((g) => {
          if (g.status !== 'running') return g;
          // Legacy goals (without explicit goal_lifecycle phases) complete on clean agent_end;
          // structured goals only reach 'completed' via goal_lifecycle(completed), so an
          // unexpected agent_end while still running marks them 'failed' (resumable).
          const terminalStatus: GoalEntry['status'] =
            reason === 'aborted'
              ? 'aborted'
              : errText || reason === 'error' || Boolean(g.phase)
                ? 'failed'
                : 'completed';
          return {
            ...g,
            status: terminalStatus,
            phase: terminalStatus,
            ...(errText ? { error: errText } : {}),
            completedAt,
          };
        });
      }
      break;
    }

    case 'workflow_step': {
      const ws = (p.workflow_step || {}) as Partial<WorkflowStepEntry>;
      if (!ws.step_id || !ws.workflow_name) break;
      const entry: WorkflowStepEntry = {
        workflow_name: ws.workflow_name,
        step_id: ws.step_id,
        step_name: ws.step_name || ws.step_id,
        status: ws.status === 'completed' || ws.status === 'failed' ? ws.status : 'running',
        duration_ms: ws.duration_ms,
        output: ws.output,
        error: ws.error,
      };
      const prevSteps: WorkflowStepEntry[] = prev.workflowSteps || [];
      const idx = prevSteps.findIndex((s) => s.workflow_name === entry.workflow_name && s.step_id === entry.step_id);
      const updated = idx >= 0
        ? prevSteps.map((s, i) => (i === idx ? entry : s))
        : [...prevSteps, entry];
      return {
        ...prev,
        lastSeq: ev.seq > 0 ? Math.max(prev.lastSeq, ev.seq) : prev.lastSeq,
        workflowSteps: updated,
      };
    }

    case 'goal_lifecycle': {
      const g = p.goal && typeof p.goal === 'object' ? (p.goal as Record<string, unknown>) : null;
      if (!g) break;
      const goalId = String(g.goal_id || `goal_${ev.seq || goals.length + 1}`);
      const phase = String(g.phase || 'started') as GoalPhase;
      const objective = String(g.objective || '').trim() || undefined;
      const round = typeof g.round === 'number' && g.round > 0 ? g.round : undefined;
      const maxRounds = typeof g.max_rounds === 'number' && g.max_rounds > 0 ? g.max_rounds : undefined;
      const achieved = typeof g.achieved === 'boolean' ? g.achieved : undefined;
      const verdict = String(g.verdict || '').trim() || undefined;
      const missingItems = Array.isArray(g.missing_items)
        ? g.missing_items.map((x) => String(x || '').trim()).filter(Boolean)
        : undefined;
      const nextStep = String(g.next_step || '').trim() || undefined;
      const errMsg = String(g.error || p.error || '').trim() || undefined;

      const mappedStatus: GoalEntry['status'] =
        phase === 'completed'
          ? 'completed'
          : phase === 'failed'
            ? 'failed'
            : phase === 'aborted'
              ? 'aborted'
              : phase === 'blocked' || phase === 'max_rounds'
                ? 'blocked'
                : 'running';

      const counts = countTodos(todos);
      const existingIdx = goals.findIndex((it) => it.id === goalId);
      const ts = eventTimestamp();
      if (existingIdx >= 0) {
        const nextGoals = goals.slice();
        const prevGoal = nextGoals[existingIdx];
        const isResuming = phase === 'started' && prevGoal.status !== 'running';
        nextGoals[existingIdx] = {
          ...prevGoal,
          title: objective || prevGoal.title,
          status: mappedStatus,
          phase,
          round: isResuming ? (round ?? 0) : (round ?? prevGoal.round),
          maxRounds: maxRounds ?? prevGoal.maxRounds,
          lastVerdict: isResuming ? undefined : (verdict ?? prevGoal.lastVerdict),
          missingItems: isResuming ? undefined : (missingItems ?? (achieved ? undefined : prevGoal.missingItems)),
          error: isResuming ? undefined : (errMsg ?? prevGoal.error),
          completedTodos: counts.completed,
          totalTodos: counts.total,
          completedAt: mappedStatus !== 'running' ? ts : undefined,
        };
        goals = nextGoals;
      } else {
        let nextGoals = goals;
        const lastGoal = nextGoals[nextGoals.length - 1];
        if (lastGoal && lastGoal.status === 'running') {
          nextGoals = nextGoals.slice();
          nextGoals[nextGoals.length - 1] = { ...lastGoal, status: 'completed', completedAt: ts };
        }
        goals = [
          ...nextGoals,
          {
            id: goalId,
            index: nextGoals.length + 1,
            title: objective || 'Goal',
            status: mappedStatus,
            phase,
            round,
            maxRounds,
            lastVerdict: verdict,
            missingItems,
            error: errMsg,
            startedAt: ts,
            completedAt: mappedStatus !== 'running' ? ts : undefined,
            completedTodos: counts.completed,
            totalTodos: counts.total,
          },
        ];
      }

      if (phase !== 'started') {
        const card: GoalDividerCard = {
          goalId,
          phase,
          round,
          maxRounds,
          achieved,
          verdict,
          missingItems,
          nextStep,
          error: errMsg,
          objective,
        };
        const nextItems = items.slice();
        const tail = nextItems[nextItems.length - 1];
        const canUpdateTail =
          tail &&
          tail.role === 'goal' &&
          tail.goalDivider?.goalId === goalId &&
          ((phase === 'round_verified' &&
            tail.goalDivider.phase === 'verifying' &&
            tail.goalDivider.round === round) ||
            ((phase === 'completed' ||
              phase === 'max_rounds' ||
              phase === 'failed' ||
              phase === 'aborted' ||
              phase === 'blocked') &&
              (tail.goalDivider.phase === 'round_verified' || tail.goalDivider.phase === 'verifying') &&
              (!round || tail.goalDivider.round === round)));

        if (canUpdateTail) {
          nextItems[nextItems.length - 1] = {
            ...tail,
            seq: ev.seq > 0 ? ev.seq : tail.seq,
            goalDivider: {
              ...tail.goalDivider,
              ...card,
            },
            streaming: false,
          };
        } else {
          nextItems.push({
            id: `goal_div_${ev.seq || Date.now()}_${nextItems.length}`,
            seq: ev.seq > 0 ? ev.seq : undefined,
            role: 'goal',
            text: '',
            thinking: '',
            toolCalls: [],
            goalDivider: card,
            streaming: phase === 'verifying',
          });
        }
        items = nextItems;
      }
      break;
    }

    case 'message_start': {
      // Keep multi-step tool-calling turns grouped into a single assistant item while preserving
      // every thinking block, user-facing prose block, and tool call chronologically in `parts`.
      const target = cloneOrAppendTailAssistant();
      const ts = eventTimestamp();
      const parts = target.parts;
      if (parts && parts.length > 0) {
        const lastPt = parts[parts.length - 1];
        if ((lastPt.kind === 'thinking' || lastPt.kind === 'text') && lastPt.streaming) {
          const nextParts = parts.slice();
          for (let i = nextParts.length - 1; i >= 0; i--) {
            const pt = nextParts[i];
            if (pt.kind === 'thinking' && pt.streaming) {
              nextParts[i] = { ...pt, streaming: false, endedAt: pt.endedAt ?? ts };
            } else if (pt.kind === 'text' && pt.streaming) {
              nextParts[i] = { ...pt, streaming: false };
            } else {
              break;
            }
          }
          target.parts = nextParts;
        }
      }
      break;
    }

    case 'message_update': {
      const target = cloneOrAppendTailAssistant();
      const kind = String(p.delta_kind || '');
      const delta = String(p.delta || '');
      const ts = eventTimestamp();
      if (kind === 'text' && delta) {
        target.text += delta;
        const nextParts = (target.parts || []).slice();
        // Finish any preceding streaming thinking block once prose starts.
        for (let i = nextParts.length - 1; i >= 0; i--) {
          const prevPart = nextParts[i];
          if (prevPart.kind === 'thinking' && prevPart.streaming) {
            nextParts[i] = { ...prevPart, streaming: false, endedAt: prevPart.endedAt ?? ts };
          }
        }
        const tailPart = nextParts[nextParts.length - 1];
        if (tailPart && tailPart.kind === 'text' && tailPart.streaming) {
          nextParts[nextParts.length - 1] = { ...tailPart, text: tailPart.text + delta };
        } else {
          nextParts.push({
            id: `txt_${ev.seq || Date.now()}_${nextParts.length}`,
            kind: 'text',
            text: delta,
            streaming: true,
          });
        }
        target.parts = nextParts;
      } else if (kind === 'thinking' && delta) {
        target.thinking += delta;
        const nextParts = (target.parts || []).slice();
        const tailPart = nextParts[nextParts.length - 1];
        if (tailPart && tailPart.kind === 'thinking' && tailPart.streaming) {
          nextParts[nextParts.length - 1] = { ...tailPart, text: tailPart.text + delta };
        } else {
          // Close any earlier streaming text part before starting a new thinking block.
          for (let i = nextParts.length - 1; i >= 0; i--) {
            const prevPart = nextParts[i];
            if (prevPart.kind === 'text' && prevPart.streaming) {
              nextParts[i] = { ...prevPart, streaming: false };
            }
          }
          nextParts.push({
            id: `thk_${ev.seq || Date.now()}_${nextParts.length}`,
            kind: 'thinking',
            text: delta,
            streaming: true,
            startedAt: ts,
          });
        }
        target.parts = nextParts;
      }
      break;
    }

    case 'message_end': {
      const msg = p.message as
        | { role?: string; content?: Array<Record<string, unknown>>; display_text?: string }
        | undefined;
      if (!msg) break;
      if (msg.role === 'user') {
        // Seal previous assistant turn if still marked streaming (including one right before an optimistic steer bubble)
        let sealed = false;
        for (let i = items.length - 1; i >= 0; i--) {
          if (items[i].role === 'assistant' && items[i].streaming) {
            if (!sealed) {
              items = items.slice();
              sealed = true;
            }
            items[i] = { ...items[i], streaming: false };
            break;
          }
          if (items[i].role === 'user' && !items[i].optimistic) {
            break;
          }
        }
        const rawText = (msg.content || [])
          .filter((b) => b.type === 'text')
          .map((b) => String(b.text || ''))
          .join('');
        // Workflow-expanded prompts carry a compact UI label (e.g. `/release`) while
        // Content keeps the full template for the model and history restore.
        const displayText = typeof msg.display_text === 'string' ? msg.display_text.trim() : '';
        const text = displayText || rawText;
        if (/^<goal-verification-feedback\b/i.test(rawText.trim())) {
          break;
        }
        const bgNotice = parseBackgroundNotice(rawText);
        if (bgNotice) {
          items = [
            ...items,
            {
              id: `bg_${ev.seq || items.length}`,
              seq: ev.seq || undefined,
              role: 'background',
              text: rawText,
              thinking: '',
              toolCalls: [],
              backgroundNotice: bgNotice,
            },
          ];
          break;
        }
        const images = (msg.content || [])
          .filter((b) => b.type === 'image')
          .map((b) => ({
            mime_type: String(b.mime_type || 'image/png'),
            data_b64: b.data_b64 ? String(b.data_b64) : undefined,
            image_url: b.image_url ? String(b.image_url) : undefined,
          }));
        if (text || images.length > 0) {
          const authUserItem: ChatTurnItem = {
            id: `usr_${ev.seq || items.length}`,
            seq: ev.seq || undefined,
            role: 'user',
            text,
            thinking: '',
            images: images.length > 0 ? images : undefined,
            toolCalls: [],
          };
          let replacedIdx = -1;
          for (let i = items.length - 1; i >= 0; i--) {
            const candidate = items[i];
            if (candidate.role === 'user' && candidate.optimistic) {
              if (isOptimisticUserMatch(candidate.text, text)) {
                replacedIdx = i;
                break;
              }
            }
          }
          if (replacedIdx >= 0) {
            if (replacedIdx === items.length - 1) {
              items = items.slice();
              items[replacedIdx] = authUserItem;
            } else {
              // If an optimistic steer bubble was appended before the interrupted assistant turn finished
              // emitting its trailing tool/partial events, drop the placeholder and place the authoritative
              // user message at its real chronological position at the tail.
              const nextItems = items.slice();
              nextItems.splice(replacedIdx, 1);
              nextItems.push(authUserItem);
              items = nextItems;
            }
          } else {
            items = [...items, authUserItem];
          }
          const goalTitle = parseGoalTitle(rawText);
          if (goalTitle) {
            const lastGoal = goals[goals.length - 1];
            const alreadyActive =
              lastGoal &&
              (lastGoal.title === goalTitle ||
                (lastGoal.status === 'running' && lastGoal.id.startsWith('goal_')));
            if (!alreadyActive) {
              if (lastGoal && lastGoal.status === 'running') {
                goals = goals.slice();
                goals[goals.length - 1] = { ...lastGoal, status: 'completed', completedAt: eventTimestamp() };
              }
              const counts = countTodos(todos);
              goals = [
                ...goals,
                {
                  id: `goal_${ev.seq || goals.length + 1}`,
                  index: goals.length + 1,
                  title: goalTitle,
                  status: 'running',
                  startedAt: eventTimestamp(),
                  completedTodos: counts.completed,
                  totalTodos: counts.total,
                },
              ];
            }
          }
        }
      } else if (msg.role === 'assistant') {
        const blocks = msg.content || [];
        const ts = eventTimestamp();
        const stepText = blocks
          .filter((b) => b.type === 'text')
          .map((b) => String(b.text || ''))
          .join('');
        const stepThink = blocks
          .filter((b) => b.type === 'thinking')
          .map((b) => String(b.thinking || ''))
          .join('');

        const target = cloneOrAppendTailAssistant();
        if (ev.seq) {
          target.seq = ev.seq;
        }

        // Preserve exact chronological order of thinking / text / tool_call blocks for this step.
        // Drop any live streaming tail parts belonging to this step before committing authoritative blocks.
        const nextParts: AssistantTimelinePart[] = (target.parts || []).slice();
        let streamingThinkingStart: number | undefined;
        while (nextParts.length > 0) {
          const tail = nextParts[nextParts.length - 1];
          if ((tail.kind === 'thinking' || tail.kind === 'text') && tail.streaming) {
            if (tail.kind === 'thinking' && tail.startedAt && streamingThinkingStart === undefined) {
              streamingThinkingStart = tail.startedAt;
            }
            nextParts.pop();
          } else {
            break;
          }
        }
        // Also close any non-tail thinking part that finished right before a streaming text part of the same step:
        // if blocks contains thinking and the tail of nextParts is a thinking part whose text is a prefix/match
        // of the first thinking block from this step, replace it in-place rather than duplicating.
        const stepBlocks: Array<
          | { kind: 'thinking'; text: string }
          | { kind: 'text'; text: string }
          | { kind: 'tool'; callId: string }
        > = [];
        let nextTools = target.toolCalls;
        for (const b of blocks) {
          if (b.type === 'thinking') {
            const t = String(b.thinking || '');
            if (t.trim()) stepBlocks.push({ kind: 'thinking', text: t });
          } else if (b.type === 'text') {
            const t = String(b.text || '');
            if (t.trim()) stepBlocks.push({ kind: 'text', text: t });
          } else if (b.type === 'tool_call') {
            const callId = String(b.tool_call_id || '');
            const toolName = String(b.tool_name || '');
            if (isTodoWriteTool(toolName)) {
              applyTodos(parseArgumentTodos(b.arguments));
            }
            if (callId && !nextTools.some((tc) => tc.id === callId)) {
              if (nextTools === target.toolCalls) nextTools = target.toolCalls.slice();
              nextTools.push({
                id: callId,
                name: toolName,
                argsText: typeof b.arguments === 'string' ? b.arguments : JSON.stringify(b.arguments || {}),
                status: 'running',
                streamOutput: '',
              });
            }
            if (callId) {
              stepBlocks.push({ kind: 'tool', callId });
            }
          }
        }

        // If a thinking part was already sealed during live message_update (when text deltas began),
        // reconcile it with the authoritative thinking block from this step's message_end instead of duplicating.
        if (
          stepBlocks.length > 0 &&
          stepBlocks[0].kind === 'thinking' &&
          nextParts.length > 0
        ) {
          const tail = nextParts[nextParts.length - 1];
          if (
            tail.kind === 'thinking' &&
            (tail.text === stepBlocks[0].text ||
              stepBlocks[0].text.startsWith(tail.text) ||
              tail.text.startsWith(stepBlocks[0].text))
          ) {
            if (tail.startedAt && streamingThinkingStart === undefined) {
              streamingThinkingStart = tail.startedAt;
            }
            nextParts.pop();
          }
        }

        for (let idx = 0; idx < stepBlocks.length; idx++) {
          const sb = stepBlocks[idx];
          if (sb.kind === 'thinking') {
            nextParts.push({
              id: `thk_${ev.seq || Date.now()}_${nextParts.length}`,
              kind: 'thinking',
              text: sb.text,
              streaming: false,
              startedAt: streamingThinkingStart,
              endedAt: streamingThinkingStart ? ts : undefined,
            });
            streamingThinkingStart = undefined;
          } else if (sb.kind === 'text') {
            nextParts.push({
              id: `txt_${ev.seq || Date.now()}_${nextParts.length}`,
              kind: 'text',
              text: sb.text,
              streaming: false,
            });
          } else if (!nextParts.some((pt) => pt.kind === 'tool' && pt.toolCallId === sb.callId)) {
            nextParts.push({
              id: `tool_${sb.callId}`,
              kind: 'tool',
              toolCallId: sb.callId,
            });
          }
        }

        target.parts = nextParts;
        target.toolCalls = nextTools;

        // Keep aggregate `text` (all user-facing prose) and `thinking` (reasoning only) in sync
        // for copy/export/search/plan-approval consumers.
        const allProse = nextParts
          .filter((pt): pt is Extract<AssistantTimelinePart, { kind: 'text' }> => pt.kind === 'text')
          .map((pt) => pt.text)
          .filter((t) => t.trim().length > 0);
        if (allProse.length > 0) {
          target.text = allProse.join('\n\n');
        } else if (stepText.trim()) {
          target.text = stepText;
        } else {
          target.text = '';
        }

        const allThinking = nextParts
          .filter((pt): pt is Extract<AssistantTimelinePart, { kind: 'thinking' }> => pt.kind === 'thinking')
          .map((pt) => pt.text)
          .filter((t) => t.trim().length > 0);
        if (allThinking.length > 0) {
          target.thinking = allThinking.join('\n\n');
        } else if (stepThink.trim()) {
          target.thinking = stepThink;
        }

        target.streaming = running;
      }
      break;
    }

    case 'tool_execution_start': {
      const callId = String(p.tool_call_id || '');
      const nextName = String(p.tool_name || '').trim();
      const toolName = nextName || findToolName(callId);
      updateToolCallFromTail(callId, (tc) => ({
        ...tc,
        name: nextName || tc.name,
        argsText: mergeToolArgsText(tc.argsText, p.tool_args ?? p.arguments),
        status: 'running',
      }));
      if (isTodoWriteTool(toolName)) {
        applyTodos(parseArgumentTodos(p.tool_args ?? p.arguments));
      }
      break;
    }

    case 'tool_execution_update': {
      const callId = String(p.tool_call_id || '');
      const delta = String(p.delta || '');
      const nextName = String(p.tool_name || '').trim();
      const tr = (p.tool_result || undefined) as
        | {
            output?: string;
            diff?: string;
            additions?: number;
            deletions?: number;
          }
        | undefined;
      updateToolCallFromTail(callId, (tc) => {
        let nextStream = tc.streamOutput;
        if (delta) {
          const combined = tc.streamOutput + delta;
          // Cap live stream preview buffer in UI state to 32KB to prevent DOM bloat
          nextStream = combined.length > 32768 ? combined.slice(-32768) : combined;
        } else if (typeof tr?.output === 'string' && tr.output.length > 0) {
          // ACP tool_call_update replaces output wholesale via tool_result.output
          nextStream = tr.output.length > 32768 ? tr.output.slice(-32768) : tr.output;
        }
        const nextDiff = tr?.diff || tc.diff;
        let nextAdds = tr?.additions ?? tc.additions;
        let nextDels = tr?.deletions ?? tc.deletions;
        if (nextDiff && nextAdds === undefined && nextDels === undefined) {
          const stats = computeDiffStats(nextDiff);
          nextAdds = stats.additions;
          nextDels = stats.deletions;
        }
        return {
          ...tc,
          name: nextName || tc.name,
          argsText: mergeToolArgsText(tc.argsText, p.tool_args ?? p.arguments),
          streamOutput: nextStream,
          ...(nextDiff ? { diff: nextDiff } : {}),
          ...(nextAdds !== undefined ? { additions: nextAdds } : {}),
          ...(nextDels !== undefined ? { deletions: nextDels } : {}),
        };
      });
      const updatedName = nextName || findToolName(callId);
      if (isTodoWriteTool(updatedName)) {
        applyTodos(parseArgumentTodos(p.tool_args ?? p.arguments));
      }
      break;
    }

    case 'tool_execution_end': {
      const callId = String(p.tool_call_id || '');
      const nextName = String(p.tool_name || '').trim();
      const tr = (p.tool_result || {}) as {
        output?: string;
        is_error?: boolean;
        extra_blocks?: Array<{
          type?: string;
          mime_type?: string;
          data_b64?: string;
          image_url?: string;
        }>;
        diff?: string;
        additions?: number;
        deletions?: number;
        metadata?: Record<string, unknown>;
      };
      const resultImages = (tr.extra_blocks || [])
        .filter((b) => b.type === 'image' && (b.data_b64 || b.image_url))
        .map((b) => ({
          mime_type: b.mime_type || 'image/jpeg',
          data_b64: b.data_b64,
          image_url: b.image_url,
        }));
      const endedToolName = nextName || findToolName(callId);
      let finalArgsText = '';
      updateToolCallFromTail(callId, (tc) => {
        finalArgsText = mergeToolArgsText(tc.argsText, p.tool_args ?? p.arguments);
        const diff = tr.diff || tc.diff;
        let additions = tr.additions ?? tc.additions;
        let deletions = tr.deletions ?? tc.deletions;
        if (diff && additions === undefined && deletions === undefined) {
          const stats = computeDiffStats(diff);
          additions = stats.additions;
          deletions = stats.deletions;
        }
        return {
          ...tc,
          name: nextName || tc.name,
          argsText: finalArgsText,
          status: tr.is_error ? 'error' : 'completed',
          finalOutput: tr.output || tc.streamOutput,
          images: resultImages.length > 0 ? resultImages : tc.images,
          diff,
          additions,
          deletions,
        };
      });
      if (isTodoWriteTool(endedToolName)) {
        applyTodos(
          normalizeTodos(tr.metadata?.todos) ??
            parseArgumentTodos(p.tool_args ?? p.arguments) ??
            parseArgumentTodos(finalArgsText),
        );
      }
      break;
    }

    case 'approval_requested': {
      const rawScopeKind = typeof p.approval_scope_kind === 'string' ? p.approval_scope_kind.trim() : '';
      const validScopeKind: ApprovalScopeKind | undefined =
        rawScopeKind === 'workspace_edits' ||
        rawScopeKind === 'command_prefix' ||
        rawScopeKind === 'tool' ||
        rawScopeKind === 'acp_always'
          ? rawScopeKind
          : undefined;
      const scopeLabel =
        typeof p.approval_scope_label === 'string' && p.approval_scope_label.trim()
          ? p.approval_scope_label.trim()
          : undefined;
      const warning =
        typeof p.approval_warning === 'string' && p.approval_warning.trim()
          ? p.approval_warning.trim()
          : undefined;
      pendingApproval = {
        approvalId: String(p.approval_id || ''),
        sessionId: ev.session_id,
        runnerId,
        toolCallId: String(p.tool_call_id || ''),
        toolName: String(p.tool_name || ''),
        argsJson: typeof p.tool_args === 'string' ? p.tool_args : JSON.stringify(p.tool_args || {}, null, 2),
        childSessionId: p.child_session_id ? String(p.child_session_id) : undefined,
        targetRunnerId: p.target_runner_id ? String(p.target_runner_id) : undefined,
        targetRunnerName: p.target_runner_name ? String(p.target_runner_name) : undefined,
        approvalDirectory: typeof p.approval_directory === 'string' && p.approval_directory.trim() ? p.approval_directory : undefined,
        approvalScopeKind: validScopeKind && scopeLabel ? validScopeKind : undefined,
        approvalScopeLabel: validScopeKind && scopeLabel ? scopeLabel : undefined,
        approvalWarning: warning,
        canSwitchToFullAccess: p.can_switch_to_full_access === true ? true : undefined,
      };
      break;
    }

    case 'approval_resolved':
      pendingApproval = null;
      break;

    case 'ui_prompt_requested': {
      const uip = (p.ui_prompt || {}) as Record<string, unknown>;
      const parseOptionItems = (raw: unknown): UIPromptOption[] | undefined => {
        if (!Array.isArray(raw)) return undefined;
        const parsed: UIPromptOption[] = [];
        for (const item of raw) {
          if (typeof item === 'string') {
            const label = item.trim();
            if (label) parsed.push({ label });
          } else if (item && typeof item === 'object') {
            const rec = item as Record<string, unknown>;
            const label = String(rec.label || rec.title || '').trim();
            const desc = rec.description ? String(rec.description).trim() : undefined;
            if (label) parsed.push({ label, description: desc || undefined });
          }
        }
        return parsed.length > 0 ? parsed : undefined;
      };
      const parseQuestions = (raw: unknown): UIPromptQuestion[] | undefined => {
        if (!Array.isArray(raw) || raw.length === 0) return undefined;
        const list: UIPromptQuestion[] = [];
        for (const q of raw) {
          if (!q || typeof q !== 'object') continue;
          const rec = q as Record<string, unknown>;
          const question = String(rec.question || '').trim();
          if (!question) continue;
          list.push({
            id: rec.id ? String(rec.id) : undefined,
            header: rec.header ? String(rec.header) : undefined,
            question,
            message: rec.message ? String(rec.message) : undefined,
            kind: rec.kind ? (rec.kind as 'select' | 'confirm' | 'input') : undefined,
            options: parseOptionItems(rec.options),
            multiSelect: typeof rec.multi_select === 'boolean' ? rec.multi_select : undefined,
            allowCustom: typeof rec.allow_custom === 'boolean' ? rec.allow_custom : undefined,
            placeholder: rec.placeholder ? String(rec.placeholder) : undefined,
            defaultValue: rec.default_value ? String(rec.default_value) : undefined,
          });
        }
        return list.length > 0 ? list : undefined;
      };
      pendingUIPrompt = {
        requestId: String(uip.request_id || ''),
        sessionId: ev.session_id,
        runnerId,
        kind: (uip.kind as 'select' | 'confirm' | 'input') || 'select',
        header: uip.header ? String(uip.header) : undefined,
        title: String(uip.title || ''),
        message: uip.message ? String(uip.message) : undefined,
        placeholder: uip.placeholder ? String(uip.placeholder) : undefined,
        options: Array.isArray(uip.options) ? uip.options.map(String) : undefined,
        optionItems: parseOptionItems(uip.option_items),
        multiSelect: typeof uip.multi_select === 'boolean' ? uip.multi_select : undefined,
        allowCustom: typeof uip.allow_custom === 'boolean' ? uip.allow_custom : undefined,
        questions: parseQuestions(uip.questions),
        defaultValue: uip.default_value ? String(uip.default_value) : undefined,
      };
      break;
    }

    case 'ui_prompt_resolved':
      pendingUIPrompt = null;
      break;

    case 'ui_status_updated': {
      const key = String(p.key || p.ui_status_key || '').trim();
      const badge = String(p.badge || p.ui_status_badge || '').trim();
      if (key && key !== 'context' && key !== 'plugins') {
        uiBadges = { ...uiBadges };
        if (badge) {
          uiBadges[key] = badge;
          const lastItem = items[items.length - 1];
          const isDuplicate =
            lastItem?.role === 'plugin' &&
            lastItem.pluginStatus?.key === key &&
            lastItem.pluginStatus?.badge === badge;
          if (!isDuplicate) {
            items = [
              ...items,
              {
                id: `plugin-${ev.seq || Date.now()}-${items.length}`,
                seq: ev.seq,
                startSeq: ev.seq,
                role: 'plugin',
                text: `${key}: ${badge}`,
                thinking: '',
                toolCalls: [],
                pluginStatus: { key, badge },
              },
            ];
          }
        } else {
          delete uiBadges[key];
        }
      }
      break;
    }

    case 'external_context_sync': {
      const text = String(p.text || '').trim();
      const sender = String(p.sender || 'external').trim() || 'external';
      const sourcePluginId = String(p.source_plugin_id || '').trim() || undefined;
      const timestamp = typeof p.timestamp === 'number' ? p.timestamp : ev.created_at;
      if (text) {
        const dup = ev.seq > 0 && items.some((it) => it.role === 'plugin' && it.seq === ev.seq && Boolean(it.externalContext));
        if (!dup) {
          items = [
            ...items,
            {
              id: `extctx-${ev.seq || Date.now()}-${items.length}`,
              seq: ev.seq,
              startSeq: ev.seq,
              role: 'plugin',
              text,
              thinking: '',
              toolCalls: [],
              externalContext: { sender, text, sourcePluginId, timestamp },
            },
          ];
        }
      }
      break;
    }

    case 'turn_end':
      if (typeof p.error === 'string' && p.error.trim()) {
        lastError = p.error.trim();
      } else if (p.telemetry) {
        lastError = undefined;
      }
      if (p.telemetry) {
        const tel = p.telemetry as TurnTelemetry;
        latestTelemetry = tel;
        const idx = turnTelemetries.findIndex(
          (t) =>
            (tel.raw_trace_blob_hash && t.raw_trace_blob_hash === tel.raw_trace_blob_hash && t.turn_idx === tel.turn_idx) ||
            (tel.recorded_at > 0 && t.recorded_at === tel.recorded_at && t.turn_idx === tel.turn_idx),
        );
        if (idx >= 0) {
          turnTelemetries = turnTelemetries.slice();
          turnTelemetries[idx] = tel;
        } else {
          turnTelemetries = [...turnTelemetries, tel];
        }
      }
      break;

    case 'compaction': {
      const reason = String(p.reason || 'compacted');
      const rawCompaction =
        p.compaction && typeof p.compaction === 'object' ? (p.compaction as Record<string, unknown>) : null;
      const rawStatus = String(rawCompaction?.status || 'completed');
      const status: CompactionCard['status'] =
        rawStatus === 'compacting' || rawStatus === 'skipped' || rawStatus === 'failed'
          ? rawStatus
          : 'completed';
      const beforeMessages =
        typeof rawCompaction?.before_messages === 'number' ? rawCompaction.before_messages : undefined;
      const afterMessages =
        typeof rawCompaction?.after_messages === 'number' ? rawCompaction.after_messages : undefined;
      const beforeTokens =
        typeof rawCompaction?.before_tokens === 'number' ? rawCompaction.before_tokens : undefined;
      const afterTokens =
        typeof rawCompaction?.after_tokens === 'number' ? rawCompaction.after_tokens : undefined;
      const summary = String(rawCompaction?.summary || p.delta || '').trim() || undefined;
      const errMsg = String(rawCompaction?.error || p.error || '').trim() || undefined;

      // Silent background microcompaction updates telemetry/badge without cluttering the chat timeline.
      if (reason !== 'microcompact') {
        const card: CompactionCard = {
          status,
          reason,
          beforeMessages,
          afterMessages,
          beforeTokens,
          afterTokens,
          summary,
          error: errMsg,
        };

        const nextItems = items.slice();
        const tail = nextItems[nextItems.length - 1];
        if (tail && tail.role === 'user' && tail.optimistic && /^\/compact(?:\s|$)/i.test(tail.text.trim())) {
          nextItems.pop();
        }
        const afterStripTail = nextItems[nextItems.length - 1];
        if (
          afterStripTail &&
          afterStripTail.role === 'compaction' &&
          afterStripTail.compaction?.status === 'compacting'
        ) {
          nextItems[nextItems.length - 1] = {
            ...afterStripTail,
            seq: ev.seq > 0 ? ev.seq : afterStripTail.seq,
            compaction: card,
            streaming: status === 'compacting',
            optimistic: false,
          };
        } else {
          nextItems.push({
            id: `cmp_${ev.seq || Date.now()}`,
            seq: ev.seq > 0 ? ev.seq : undefined,
            role: 'compaction',
            text: '',
            thinking: '',
            toolCalls: [],
            compaction: card,
            streaming: status === 'compacting',
          });
        }
        items = nextItems;
      }

      if (status === 'completed' && reason !== 'microcompact') {
        const compactedAtSec = Math.floor(eventTimestamp() / 1000);
        if (!lastCompactedAt || compactedAtSec > lastCompactedAt) {
          lastCompactedAt = compactedAtSec;
        }
      }

      if (status === 'completed' && typeof afterTokens === 'number' && afterTokens > 0) {
        latestTelemetry = mergeCompactedTelemetry(latestTelemetry, afterTokens, {
          id: `cmp_${ev.seq || Date.now()}`,
          sessionId: ev.session_id,
          turnIdx: ev.turn_idx,
          runnerId,
          recordedAtSec: Math.floor(eventTimestamp() / 1000),
          inlineMessages: summary,
        });
      }
      break;
    }

    case 'background_tasks_updated': {
      const rawTasks = Array.isArray(p.tasks) ? p.tasks : [];
      const nextTasks: BackgroundTaskItem[] = [];
      for (const raw of rawTasks) {
        if (!raw || typeof raw !== 'object') continue;
        const rec = raw as Record<string, unknown>;
        const taskId = String(rec.task_id || '').trim();
        const status = String(rec.status || 'running').trim();
        if (!taskId || status !== 'running') continue;
        nextTasks.push({
          task_id: taskId,
          kind: String(rec.kind || 'local_bash'),
          title: String(rec.title || taskId),
          status,
          started_at:
            typeof rec.started_at === 'number' && Number.isFinite(rec.started_at) ? rec.started_at : Date.now(),
          exit_code: typeof rec.exit_code === 'number' ? rec.exit_code : undefined,
          stopped_by: rec.stopped_by ? String(rec.stopped_by) : undefined,
        });
      }
      backgroundTasks = nextTasks;
      break;
    }
  }

  return {
    firstSeq: prev.firstSeq,
    hasMoreHistory: prev.hasMoreHistory,
    loadingOlderHistory: prev.loadingOlderHistory,
    lastSeq: ev.seq > 0 ? Math.max(prev.lastSeq, ev.seq) : prev.lastSeq,
    running,
    runStartedAt,
    items,
    latestTelemetry,
    turnTelemetries,
    lastCompactedAt,
    uiBadges,
    pendingApproval,
    pendingUIPrompt,
    todos,
    goals,
    workflowSteps: prev.workflowSteps,
    backgroundTasks,
    lastError,
  };
}

/**
 * High-throughput O(N) batch replay of session events, preserving exact equivalence with
 * `events.reduce((s, ev) => applySessionEvent(s, runnerId, ev), prev)` while eliminating
 * O(N^2) per-delta array copies, linear tool-call scans, and repeated prose/thinking joins.
 */
export function applySessionEvents(
  prev: SessionStreamState,
  runnerId: string,
  events: RawSessionEventRow[],
): SessionStreamState {
  if (!events || events.length === 0) return prev;
  if (events.length === 1) return applySessionEvent(prev, runnerId, events[0]);

  let lastSeq = prev.lastSeq;
  let running = prev.running;
  let runStartedAt = prev.runStartedAt;
  let latestTelemetry = prev.latestTelemetry;
  let turnTelemetries = prev.turnTelemetries ? prev.turnTelemetries.slice() : [];
  let lastCompactedAt = prev.lastCompactedAt;
  let uiBadges = prev.uiBadges;
  let badgesCloned = false;
  let pendingApproval = prev.pendingApproval;
  let pendingUIPrompt = prev.pendingUIPrompt;
  let todos = prev.todos;
  let goals = prev.goals;
  let goalsCloned = false;
  let workflowSteps = prev.workflowSteps;
  let workflowCloned = false;
  let backgroundTasks = prev.backgroundTasks || [];
  let lastError = prev.lastError;

  const items = prev.items.slice();
  const dirtyItems = new Set<number>();
  const dirtyParts = new Set<number>();
  const dirtyTools = new Set<number>();

  // O(1) lookup from callId -> { itemIdx, tcIdx } (lazily seeded from existing items when needed).
  let toolIndexSeeded = false;
  const toolLoc = new Map<string, { itemIdx: number; tcIdx: number }>();
  const seedToolIndex = () => {
    if (toolIndexSeeded) return;
    toolIndexSeeded = true;
    for (let i = 0; i < items.length; i++) {
      const it = items[i];
      if (it.role !== 'assistant') continue;
      for (let j = 0; j < it.toolCalls.length; j++) {
        const cid = it.toolCalls[j].id;
        if (cid) toolLoc.set(cid, { itemIdx: i, tcIdx: j });
      }
    }
  };

  interface AssistantItemCache {
    toolIds: Set<string>;
    partToolIds: Set<string>;
    proseJoined: string;
    thinkingJoined: string;
    thinkingStack: string[]; // tracks non-empty completed thinking entries for rare prefix-reconcile pop
  }
  const itemCaches = new Map<number, AssistantItemCache>();
  const getItemCache = (idx: number): AssistantItemCache => {
    let c = itemCaches.get(idx);
    if (c) return c;
    const it = items[idx];
    const toolIds = new Set<string>();
    for (const tc of it.toolCalls) {
      if (tc.id) toolIds.add(tc.id);
    }
    const partToolIds = new Set<string>();
    const prose: string[] = [];
    const thinking: string[] = [];
    if (it.parts) {
      for (const pt of it.parts) {
        if (pt.kind === 'tool') {
          partToolIds.add(pt.toolCallId);
        } else if (pt.kind === 'text' && !pt.streaming && pt.text.trim().length > 0) {
          prose.push(pt.text);
        } else if (pt.kind === 'thinking' && !pt.streaming && pt.text.trim().length > 0) {
          thinking.push(pt.text);
        }
      }
    }
    c = {
      toolIds,
      partToolIds,
      proseJoined: prose.join('\n\n'),
      thinkingJoined: thinking.join('\n\n'),
      thinkingStack: thinking,
    };
    itemCaches.set(idx, c);
    return c;
  };

  const ensureMutableItem = (idx: number): ChatTurnItem => {
    if (!dirtyItems.has(idx)) {
      dirtyItems.add(idx);
      const orig = items[idx];
      items[idx] = { ...orig };
    }
    return items[idx];
  };

  const ensureMutableParts = (idx: number): AssistantTimelinePart[] => {
    const it = ensureMutableItem(idx);
    if (!dirtyParts.has(idx)) {
      dirtyParts.add(idx);
      it.parts = it.parts ? it.parts.slice() : [];
    } else if (!it.parts) {
      it.parts = [];
    }
    return it.parts;
  };

  const ensureMutableTools = (idx: number): ChatTurnItem['toolCalls'] => {
    const it = ensureMutableItem(idx);
    if (!dirtyTools.has(idx)) {
      dirtyTools.add(idx);
      it.toolCalls = it.toolCalls.slice();
    }
    return it.toolCalls;
  };

  const sameTodos = (a: TodoItem[], b: TodoItem[]): boolean =>
    a === b ||
    (a.length === b.length &&
      a.every(
        (it, i) =>
          it.content === b[i].content && it.status === b[i].status && (it.priority || '') === (b[i].priority || ''),
      ));

  const applyTodos = (next: TodoItem[] | null) => {
    if (!next || sameTodos(todos, next)) return;
    todos = next;
    if (goals.length === 0) return;
    const counts = countTodos(next);
    let targetIdx = -1;
    for (let i = goals.length - 1; i >= 0; i--) {
      if (goals[i].status === 'running') {
        targetIdx = i;
        break;
      }
    }
    if (targetIdx < 0) targetIdx = goals.length - 1;
    const target = goals[targetIdx];
    if (target.completedTodos === counts.completed && target.totalTodos === counts.total) return;
    if (!goalsCloned) {
      goals = goals.slice();
      goalsCloned = true;
    }
    goals[targetIdx] = { ...target, completedTodos: counts.completed, totalTodos: counts.total };
  };

  const getTailAssistantIdx = (evSeq: number): number => {
    const lastIdx = items.length - 1;
    if (lastIdx >= 0 && items[lastIdx].role === 'assistant') {
      const it = ensureMutableItem(lastIdx);
      it.streaming = true;
      return lastIdx;
    }
    if (lastIdx >= 1 && items[lastIdx].role === 'user' && items[lastIdx].optimistic) {
      const beforeOpt = items[lastIdx - 1];
      if (beforeOpt.role === 'assistant' && beforeOpt.streaming) {
        const it = ensureMutableItem(lastIdx - 1);
        it.streaming = true;
        return lastIdx - 1;
      }
    }
    const newIdx = items.length;
    dirtyItems.add(newIdx);
    dirtyTools.add(newIdx);
    items.push({
      id: `ast_${evSeq || Date.now()}`,
      startSeq: evSeq > 0 ? evSeq : undefined,
      role: 'assistant',
      text: '',
      thinking: '',
      toolCalls: [],
      streaming: true,
    });
    return newIdx;
  };

  const telemetryIdxMap = new Map<string, number>();
  for (let i = 0; i < turnTelemetries.length; i++) {
    const t = turnTelemetries[i];
    if (t.raw_trace_blob_hash) telemetryIdxMap.set(`h:${t.turn_idx}:${t.raw_trace_blob_hash}`, i);
    if (t.recorded_at > 0) telemetryIdxMap.set(`r:${t.turn_idx}:${t.recorded_at}`, i);
  }

  const appendProse = (c: AssistantItemCache, t: string) => {
    c.proseJoined = c.proseJoined ? `${c.proseJoined}\n\n${t}` : t;
  };
  const appendThinking = (c: AssistantItemCache, t: string) => {
    c.thinkingStack.push(t);
    c.thinkingJoined = c.thinkingJoined ? `${c.thinkingJoined}\n\n${t}` : t;
  };
  const popThinking = (c: AssistantItemCache) => {
    const popped = c.thinkingStack.pop();
    if (popped !== undefined) {
      if (c.thinkingStack.length === 0) {
        c.thinkingJoined = '';
      } else {
        const suffixLen = popped.length + 2;
        c.thinkingJoined = c.thinkingJoined.slice(0, c.thinkingJoined.length - suffixLen);
      }
    }
  };

  const evTimestamp = (ev: RawSessionEventRow, p: Record<string, unknown>, fallbackNow = Date.now()): number => {
    if (typeof ev.created_at === 'number' && Number.isFinite(ev.created_at) && ev.created_at > 0) {
      return ev.created_at < 1e12 ? ev.created_at * 1000 : ev.created_at;
    }
    const msgObj = p.message as { timestamp?: unknown } | undefined;
    if (msgObj && typeof msgObj.timestamp === 'number' && Number.isFinite(msgObj.timestamp) && msgObj.timestamp > 0) {
      return msgObj.timestamp < 1e12 ? msgObj.timestamp * 1000 : msgObj.timestamp;
    }
    return fallbackNow;
  };

  let changed = false;

  for (let ei = 0; ei < events.length; ei++) {
    const ev = events[ei];
    if (ev.seq > 0 && ev.seq <= lastSeq) continue;
    changed = true;
    if (ev.seq > 0) lastSeq = ev.seq;

    const p = ev.payload || {};
    const eventTimestamp = (fallbackNow = Date.now()): number => evTimestamp(ev, p, fallbackNow);

    switch (ev.event_type) {
      case 'agent_start':
        running = true;
        lastError = undefined;
        if (!runStartedAt) runStartedAt = eventTimestamp();
        if (uiBadges['hook_continue'] || uiBadges['auto-continue']) {
          if (!badgesCloned) {
            uiBadges = { ...uiBadges };
            badgesCloned = true;
          }
          delete uiBadges['hook_continue'];
          delete uiBadges['auto-continue'];
        }
        break;

      case 'turn_start':
        // Same as agent_start: a replayed page may start mid-run, and every turn
        // marker keeps the run active until the closing agent_end.
        running = true;
        if (!runStartedAt) runStartedAt = eventTimestamp();
        break;

      case 'agent_end': {
        running = false;
        runStartedAt = undefined;
        pendingUIPrompt = null;
        pendingApproval = null;
        const sealed = sealRunningItems(items);
        if (sealed !== items) {
          for (let i = 0; i < sealed.length; i++) {
            if (items[i] !== sealed[i]) {
              items[i] = sealed[i];
              dirtyItems.delete(i);
              dirtyParts.delete(i);
              dirtyTools.delete(i);
              itemCaches.delete(i);
            }
          }
        }
        if (typeof p.error === 'string' && p.error.trim()) {
          lastError = p.error.trim();
        }
        if (goals.some((g) => g.status === 'running')) {
          const completedAt = eventTimestamp();
          const reason = String(p.reason || '').trim().toLowerCase();
          const errText = typeof p.error === 'string' && p.error.trim() ? p.error.trim() : undefined;
          goals = goals.map((g) => {
            if (g.status !== 'running') return g;
            const terminalStatus: GoalEntry['status'] =
              reason === 'aborted'
                ? 'aborted'
                : errText || reason === 'error' || Boolean(g.phase)
                  ? 'failed'
                  : 'completed';
            return {
              ...g,
              status: terminalStatus,
              phase: terminalStatus,
              ...(errText ? { error: errText } : {}),
              completedAt,
            };
          });
          goalsCloned = true;
        }
        break;
      }

      case 'workflow_step': {
        const ws = (p.workflow_step || {}) as Partial<WorkflowStepEntry>;
        if (!ws.step_id || !ws.workflow_name) break;
        const entry: WorkflowStepEntry = {
          workflow_name: ws.workflow_name,
          step_id: ws.step_id,
          step_name: ws.step_name || ws.step_id,
          status: ws.status === 'completed' || ws.status === 'failed' ? ws.status : 'running',
          duration_ms: ws.duration_ms,
          output: ws.output,
          error: ws.error,
        };
        if (!workflowSteps) workflowSteps = [];
        if (!workflowCloned) {
          workflowSteps = workflowSteps.slice();
          workflowCloned = true;
        }
        const idx = workflowSteps.findIndex((s) => s.workflow_name === entry.workflow_name && s.step_id === entry.step_id);
        if (idx >= 0) workflowSteps[idx] = entry;
        else workflowSteps.push(entry);
        break;
      }

      case 'goal_lifecycle': {
        const g = p.goal && typeof p.goal === 'object' ? (p.goal as Record<string, unknown>) : null;
        if (!g) break;
        const goalId = String(g.goal_id || `goal_${ev.seq || goals.length + 1}`);
        const phase = String(g.phase || 'started') as GoalPhase;
        const objective = String(g.objective || '').trim() || undefined;
        const round = typeof g.round === 'number' && g.round > 0 ? g.round : undefined;
        const maxRounds = typeof g.max_rounds === 'number' && g.max_rounds > 0 ? g.max_rounds : undefined;
        const achieved = typeof g.achieved === 'boolean' ? g.achieved : undefined;
        const verdict = String(g.verdict || '').trim() || undefined;
        const missingItems = Array.isArray(g.missing_items)
          ? g.missing_items.map((x) => String(x || '').trim()).filter(Boolean)
          : undefined;
        const nextStep = String(g.next_step || '').trim() || undefined;
        const errMsg = String(g.error || p.error || '').trim() || undefined;
        const mappedStatus: GoalEntry['status'] =
          phase === 'completed'
            ? 'completed'
            : phase === 'failed'
              ? 'failed'
              : phase === 'aborted'
                ? 'aborted'
                : phase === 'blocked' || phase === 'max_rounds'
                  ? 'blocked'
                  : 'running';

        const counts = countTodos(todos);
        const existingIdx = goals.findIndex((it) => it.id === goalId);
        const ts = eventTimestamp();
        if (!goalsCloned) {
          goals = goals.slice();
          goalsCloned = true;
        }
        if (existingIdx >= 0) {
          const prevGoal = goals[existingIdx];
          const isResuming = phase === 'started' && prevGoal.status !== 'running';
          goals[existingIdx] = {
            ...prevGoal,
            title: objective || prevGoal.title,
            status: mappedStatus,
            phase,
            round: isResuming ? (round ?? 0) : (round ?? prevGoal.round),
            maxRounds: maxRounds ?? prevGoal.maxRounds,
            lastVerdict: isResuming ? undefined : (verdict ?? prevGoal.lastVerdict),
            missingItems: isResuming ? undefined : (missingItems ?? (achieved ? undefined : prevGoal.missingItems)),
            error: isResuming ? undefined : (errMsg ?? prevGoal.error),
            completedTodos: counts.completed,
            totalTodos: counts.total,
            completedAt: mappedStatus !== 'running' ? ts : undefined,
          };
        } else {
          const lastGoal = goals[goals.length - 1];
          if (lastGoal && lastGoal.status === 'running') {
            goals[goals.length - 1] = { ...lastGoal, status: 'completed', completedAt: ts };
          }
          goals.push({
            id: goalId,
            index: goals.length + 1,
            title: objective || 'Goal',
            status: mappedStatus,
            phase,
            round,
            maxRounds,
            lastVerdict: verdict,
            missingItems,
            error: errMsg,
            startedAt: ts,
            completedAt: mappedStatus !== 'running' ? ts : undefined,
            completedTodos: counts.completed,
            totalTodos: counts.total,
          });
        }

        if (phase !== 'started') {
          const card: GoalDividerCard = {
            goalId,
            phase,
            round,
            maxRounds,
            achieved,
            verdict,
            missingItems,
            nextStep,
            error: errMsg,
            objective,
          };
          const tail = items[items.length - 1];
          const canUpdateTail =
            tail &&
            tail.role === 'goal' &&
            tail.goalDivider?.goalId === goalId &&
            ((phase === 'round_verified' &&
              tail.goalDivider.phase === 'verifying' &&
              tail.goalDivider.round === round) ||
              ((phase === 'completed' ||
                phase === 'max_rounds' ||
                phase === 'failed' ||
                phase === 'aborted' ||
                phase === 'blocked') &&
                (tail.goalDivider.phase === 'round_verified' || tail.goalDivider.phase === 'verifying') &&
                (!round || tail.goalDivider.round === round)));

          if (canUpdateTail) {
            const mTail = ensureMutableItem(items.length - 1);
            mTail.seq = ev.seq > 0 ? ev.seq : mTail.seq;
            mTail.goalDivider = { ...tail.goalDivider, ...card };
            mTail.streaming = false;
          } else {
            const newIdx = items.length;
            dirtyItems.add(newIdx);
            items.push({
              id: `goal_div_${ev.seq || Date.now()}_${items.length}`,
              seq: ev.seq > 0 ? ev.seq : undefined,
              role: 'goal',
              text: '',
              thinking: '',
              toolCalls: [],
              goalDivider: card,
              streaming: phase === 'verifying',
            });
          }
        }
        break;
      }

      case 'message_start': {
        const idx = getTailAssistantIdx(ev.seq);
        const it = items[idx];
        const len = it.parts ? it.parts.length : 0;
        if (len > 0) {
          const tailPt = it.parts![len - 1];
          if ((tailPt.kind === 'thinking' || tailPt.kind === 'text') && tailPt.streaming) {
            const parts = ensureMutableParts(idx);
            const ts = eventTimestamp();
            const c = itemCaches.get(idx);
            for (let i = parts.length - 1; i >= 0; i--) {
              const pt = parts[i];
              if (pt.kind === 'thinking' && pt.streaming) {
                parts[i] = { ...pt, streaming: false, endedAt: pt.endedAt ?? ts };
                if (c && pt.text.trim().length > 0) appendThinking(c, pt.text);
              } else if (pt.kind === 'text' && pt.streaming) {
                parts[i] = { ...pt, streaming: false };
                if (c && pt.text.trim().length > 0) appendProse(c, pt.text);
              } else {
                break;
              }
            }
          }
        }
        break;
      }

      case 'message_update': {
        const kind = String(p.delta_kind || '');
        const delta = String(p.delta || '');
        const idx = getTailAssistantIdx(ev.seq);
        const target = items[idx];
        const ts = eventTimestamp();
        if (kind === 'text' && delta) {
          target.text += delta;
          const parts = ensureMutableParts(idx);
          for (let i = parts.length - 1; i >= 0; i--) {
            const prevPart = parts[i];
            if (prevPart.kind === 'thinking' && prevPart.streaming) {
              parts[i] = { ...prevPart, streaming: false, endedAt: prevPart.endedAt ?? ts };
              // Update cache if already initialized
              const c = itemCaches.get(idx);
              if (c && prevPart.text.trim().length > 0) appendThinking(c, prevPart.text);
            } else if (prevPart.kind === 'tool' || !prevPart.streaming) {
              break;
            }
          }
          const tailPart = parts[parts.length - 1];
          if (tailPart && tailPart.kind === 'text' && tailPart.streaming) {
            tailPart.text += delta;
          } else {
            parts.push({
              id: `txt_${ev.seq || Date.now()}_${parts.length}`,
              kind: 'text',
              text: delta,
              streaming: true,
            });
          }
        } else if (kind === 'thinking' && delta) {
          target.thinking += delta;
          const parts = ensureMutableParts(idx);
          const tailPart = parts[parts.length - 1];
          if (tailPart && tailPart.kind === 'thinking' && tailPart.streaming) {
            tailPart.text += delta;
          } else {
            for (let i = parts.length - 1; i >= 0; i--) {
              const prevPart = parts[i];
              if (prevPart.kind === 'text' && prevPart.streaming) {
                parts[i] = { ...prevPart, streaming: false };
                const c = itemCaches.get(idx);
                if (c && prevPart.text.trim().length > 0) appendProse(c, prevPart.text);
              } else if (prevPart.kind === 'tool' || !prevPart.streaming) {
                break;
              }
            }
            parts.push({
              id: `thk_${ev.seq || Date.now()}_${parts.length}`,
              kind: 'thinking',
              text: delta,
              streaming: true,
              startedAt: ts,
            });
          }
        }
        break;
      }

      case 'message_end': {
        const msg = p.message as
          | { role?: string; content?: Array<Record<string, unknown>>; display_text?: string }
          | undefined;
        if (!msg) break;
        if (msg.role === 'user') {
          for (let i = items.length - 1; i >= 0; i--) {
            if (items[i].role === 'assistant' && items[i].streaming) {
              ensureMutableItem(i).streaming = false;
              break;
            }
            if (items[i].role === 'user' && !items[i].optimistic) break;
          }
          const rawText = (msg.content || [])
            .filter((b) => b.type === 'text')
            .map((b) => String(b.text || ''))
            .join('');
          // Workflow-expanded prompts carry a compact UI label (e.g. `/release`) while
          // Content keeps the full template for the model and history restore.
          const displayText = typeof msg.display_text === 'string' ? msg.display_text.trim() : '';
          const text = displayText || rawText;
          if (/^<goal-verification-feedback\b/i.test(rawText.trim())) break;
          const bgNotice = parseBackgroundNotice(rawText);
          if (bgNotice) {
            items.push({
              id: `bg_${ev.seq || items.length}`,
              seq: ev.seq || undefined,
              role: 'background',
              text: rawText,
              thinking: '',
              toolCalls: [],
              backgroundNotice: bgNotice,
            });
            break;
          }
          const images = (msg.content || [])
            .filter((b) => b.type === 'image')
            .map((b) => ({
              mime_type: String(b.mime_type || 'image/png'),
              data_b64: b.data_b64 ? String(b.data_b64) : undefined,
              image_url: b.image_url ? String(b.image_url) : undefined,
            }));
          if (text || images.length > 0) {
            const authUserItem: ChatTurnItem = {
              id: `usr_${ev.seq || items.length}`,
              seq: ev.seq || undefined,
              role: 'user',
              text,
              thinking: '',
              images: images.length > 0 ? images : undefined,
              toolCalls: [],
            };
            let replacedIdx = -1;
            for (let i = items.length - 1; i >= 0; i--) {
              const candidate = items[i];
              if (candidate.role === 'user' && candidate.optimistic) {
                if (isOptimisticUserMatch(candidate.text, text)) {
                  replacedIdx = i;
                  break;
                }
              }
            }
            if (replacedIdx >= 0) {
              if (replacedIdx === items.length - 1) {
                items[replacedIdx] = authUserItem;
                dirtyItems.delete(replacedIdx);
              } else {
                items.splice(replacedIdx, 1);
                items.push(authUserItem);
                // Re-index invalidation if splice shifted items
                dirtyItems.clear();
                dirtyParts.clear();
                dirtyTools.clear();
                itemCaches.clear();
                toolIndexSeeded = false;
                toolLoc.clear();
              }
            } else {
              items.push(authUserItem);
            }
            const goalTitle = parseGoalTitle(rawText);
            if (goalTitle) {
              const lastGoal = goals[goals.length - 1];
              const alreadyActive =
                lastGoal &&
                (lastGoal.title === goalTitle ||
                  (lastGoal.status === 'running' && lastGoal.id.startsWith('goal_')));
              if (!alreadyActive) {
                if (!goalsCloned) {
                  goals = goals.slice();
                  goalsCloned = true;
                }
                if (lastGoal && lastGoal.status === 'running') {
                  goals[goals.length - 1] = { ...lastGoal, status: 'completed', completedAt: eventTimestamp() };
                }
                const counts = countTodos(todos);
                goals.push({
                  id: `goal_${ev.seq || goals.length + 1}`,
                  index: goals.length + 1,
                  title: goalTitle,
                  status: 'running',
                  startedAt: eventTimestamp(),
                  completedTodos: counts.completed,
                  totalTodos: counts.total,
                });
              }
            }
          }
        } else if (msg.role === 'assistant') {
          const blocks = msg.content || [];
          const ts = eventTimestamp();
          let stepText = '';
          let stepThink = '';
          const idx = getTailAssistantIdx(ev.seq);
          const target = items[idx];
          if (ev.seq) target.seq = ev.seq;

          const parts = ensureMutableParts(idx);
          const tools = ensureMutableTools(idx);
          const cache = getItemCache(idx);

          let streamingThinkingStart: number | undefined;
          while (parts.length > 0) {
            const tail = parts[parts.length - 1];
            if ((tail.kind === 'thinking' || tail.kind === 'text') && tail.streaming) {
              if (tail.kind === 'thinking' && tail.startedAt && streamingThinkingStart === undefined) {
                streamingThinkingStart = tail.startedAt;
              }
              parts.pop();
            } else {
              break;
            }
          }

          const stepBlocks: Array<
            | { kind: 'thinking'; text: string }
            | { kind: 'text'; text: string }
            | { kind: 'tool'; callId: string }
          > = [];

          for (let bi = 0; bi < blocks.length; bi++) {
            const b = blocks[bi];
            if (b.type === 'thinking') {
              const t = String(b.thinking || '');
              stepThink += t;
              if (t.trim()) stepBlocks.push({ kind: 'thinking', text: t });
            } else if (b.type === 'text') {
              const t = String(b.text || '');
              stepText += t;
              if (t.trim()) stepBlocks.push({ kind: 'text', text: t });
            } else if (b.type === 'tool_call') {
              const callId = String(b.tool_call_id || '');
              const toolName = String(b.tool_name || '');
              if (isTodoWriteTool(toolName)) {
                applyTodos(parseArgumentTodos(b.arguments));
              }
              if (callId && !cache.toolIds.has(callId)) {
                cache.toolIds.add(callId);
                const tcIdx = tools.length;
                tools.push({
                  id: callId,
                  name: toolName,
                  argsText: typeof b.arguments === 'string' ? b.arguments : JSON.stringify(b.arguments || {}),
                  status: 'running',
                  streamOutput: '',
                });
                if (toolIndexSeeded) {
                  toolLoc.set(callId, { itemIdx: idx, tcIdx });
                }
              }
              if (callId) {
                stepBlocks.push({ kind: 'tool', callId });
              }
            }
          }

          if (stepBlocks.length > 0 && stepBlocks[0].kind === 'thinking' && parts.length > 0) {
            const tail = parts[parts.length - 1];
            if (
              tail.kind === 'thinking' &&
              (tail.text === stepBlocks[0].text ||
                stepBlocks[0].text.startsWith(tail.text) ||
                tail.text.startsWith(stepBlocks[0].text))
            ) {
              if (tail.startedAt && streamingThinkingStart === undefined) {
                streamingThinkingStart = tail.startedAt;
              }
              parts.pop();
              if (tail.text.trim().length > 0) {
                popThinking(cache);
              }
            }
          }

          for (let sbi = 0; sbi < stepBlocks.length; sbi++) {
            const sb = stepBlocks[sbi];
            if (sb.kind === 'thinking') {
              parts.push({
                id: `thk_${ev.seq || Date.now()}_${parts.length}`,
                kind: 'thinking',
                text: sb.text,
                streaming: false,
                startedAt: streamingThinkingStart,
                endedAt: streamingThinkingStart ? ts : undefined,
              });
              appendThinking(cache, sb.text);
              streamingThinkingStart = undefined;
            } else if (sb.kind === 'text') {
              parts.push({
                id: `txt_${ev.seq || Date.now()}_${parts.length}`,
                kind: 'text',
                text: sb.text,
                streaming: false,
              });
              appendProse(cache, sb.text);
            } else if (!cache.partToolIds.has(sb.callId)) {
              cache.partToolIds.add(sb.callId);
              parts.push({
                id: `tool_${sb.callId}`,
                kind: 'tool',
                toolCallId: sb.callId,
              });
            }
          }

          if (cache.proseJoined) {
            target.text = cache.proseJoined;
          } else if (stepText.trim()) {
            target.text = stepText;
          } else {
            target.text = '';
          }

          if (cache.thinkingJoined) {
            target.thinking = cache.thinkingJoined;
          } else if (stepThink.trim()) {
            target.thinking = stepThink;
          }

          target.streaming = running;
        }
        break;
      }

      case 'tool_execution_start': {
        seedToolIndex();
        const callId = String(p.tool_call_id || '');
        const loc = toolLoc.get(callId);
        const nextName = String(p.tool_name || '').trim();
        const toolName = nextName || (loc ? items[loc.itemIdx].toolCalls[loc.tcIdx].name : '');
        if (loc) {
          const tools = ensureMutableTools(loc.itemIdx);
          const tc = tools[loc.tcIdx];
          tools[loc.tcIdx] = {
            ...tc,
            name: nextName || tc.name,
            argsText: mergeToolArgsText(tc.argsText, p.tool_args ?? p.arguments),
            status: 'running',
          };
        }
        if (isTodoWriteTool(toolName)) {
          applyTodos(parseArgumentTodos(p.tool_args ?? p.arguments));
        }
        break;
      }

      case 'tool_execution_update': {
        seedToolIndex();
        const callId = String(p.tool_call_id || '');
        const delta = String(p.delta || '');
        const nextName = String(p.tool_name || '').trim();
        const tr = (p.tool_result || undefined) as
          | {
              output?: string;
              diff?: string;
              additions?: number;
              deletions?: number;
            }
          | undefined;
        const loc = toolLoc.get(callId);
        if (loc) {
          const tools = ensureMutableTools(loc.itemIdx);
          const tc = tools[loc.tcIdx];
          let nextStream = tc.streamOutput;
          if (delta) {
            const combined = tc.streamOutput + delta;
            nextStream = combined.length > 32768 ? combined.slice(-32768) : combined;
          } else if (typeof tr?.output === 'string' && tr.output.length > 0) {
            nextStream = tr.output.length > 32768 ? tr.output.slice(-32768) : tr.output;
          }
          const nextDiff = tr?.diff || tc.diff;
          let nextAdds = tr?.additions ?? tc.additions;
          let nextDels = tr?.deletions ?? tc.deletions;
          if (nextDiff && nextAdds === undefined && nextDels === undefined) {
            const stats = computeDiffStats(nextDiff);
            nextAdds = stats.additions;
            nextDels = stats.deletions;
          }
          tools[loc.tcIdx] = {
            ...tc,
            name: nextName || tc.name,
            argsText: mergeToolArgsText(tc.argsText, p.tool_args ?? p.arguments),
            streamOutput: nextStream,
            ...(nextDiff ? { diff: nextDiff } : {}),
            ...(nextAdds !== undefined ? { additions: nextAdds } : {}),
            ...(nextDels !== undefined ? { deletions: nextDels } : {}),
          };
        }
        const updatedName = nextName || (loc ? items[loc.itemIdx].toolCalls[loc.tcIdx].name : '');
        if (isTodoWriteTool(updatedName)) {
          applyTodos(parseArgumentTodos(p.tool_args ?? p.arguments));
        }
        break;
      }

      case 'tool_execution_end': {
        seedToolIndex();
        const callId = String(p.tool_call_id || '');
        const nextName = String(p.tool_name || '').trim();
        const loc = toolLoc.get(callId);
        const tr = (p.tool_result || {}) as {
          output?: string;
          is_error?: boolean;
          extra_blocks?: Array<{
            type?: string;
            mime_type?: string;
            data_b64?: string;
            image_url?: string;
          }>;
          diff?: string;
          additions?: number;
          deletions?: number;
          metadata?: Record<string, unknown>;
        };
        const resultImages = (tr.extra_blocks || [])
          .filter((b) => b.type === 'image' && (b.data_b64 || b.image_url))
          .map((b) => ({
            mime_type: b.mime_type || 'image/jpeg',
            data_b64: b.data_b64,
            image_url: b.image_url,
          }));
        const endedToolName = nextName || (loc ? items[loc.itemIdx].toolCalls[loc.tcIdx].name : '');
        let finalArgsText = '';
        if (loc) {
          const tools = ensureMutableTools(loc.itemIdx);
          const tc = tools[loc.tcIdx];
          finalArgsText = mergeToolArgsText(tc.argsText, p.tool_args ?? p.arguments);
          const diff = tr.diff || tc.diff;
          let additions = tr.additions ?? tc.additions;
          let deletions = tr.deletions ?? tc.deletions;
          if (diff && additions === undefined && deletions === undefined) {
            const stats = computeDiffStats(diff);
            additions = stats.additions;
            deletions = stats.deletions;
          }
          tools[loc.tcIdx] = {
            ...tc,
            name: nextName || tc.name,
            argsText: finalArgsText,
            status: tr.is_error ? 'error' : 'completed',
            finalOutput: tr.output || tc.streamOutput,
            images: resultImages.length > 0 ? resultImages : tc.images,
            diff,
            additions,
            deletions,
          };
        }
        if (isTodoWriteTool(endedToolName)) {
          applyTodos(
            normalizeTodos(tr.metadata?.todos) ??
              parseArgumentTodos(p.tool_args ?? p.arguments) ??
              parseArgumentTodos(finalArgsText),
          );
        }
        break;
      }

      case 'approval_requested': {
        const rawScopeKind = typeof p.approval_scope_kind === 'string' ? p.approval_scope_kind.trim() : '';
        const validScopeKind: ApprovalScopeKind | undefined =
          rawScopeKind === 'workspace_edits' ||
          rawScopeKind === 'command_prefix' ||
          rawScopeKind === 'tool' ||
          rawScopeKind === 'acp_always'
            ? rawScopeKind
            : undefined;
        const scopeLabel =
          typeof p.approval_scope_label === 'string' && p.approval_scope_label.trim()
            ? p.approval_scope_label.trim()
            : undefined;
        const warning =
          typeof p.approval_warning === 'string' && p.approval_warning.trim()
            ? p.approval_warning.trim()
            : undefined;
        pendingApproval = {
          approvalId: String(p.approval_id || ''),
          sessionId: ev.session_id,
          runnerId,
          toolCallId: String(p.tool_call_id || ''),
          toolName: String(p.tool_name || ''),
          argsJson: typeof p.tool_args === 'string' ? p.tool_args : JSON.stringify(p.tool_args || {}, null, 2),
          childSessionId: p.child_session_id ? String(p.child_session_id) : undefined,
          targetRunnerId: p.target_runner_id ? String(p.target_runner_id) : undefined,
          targetRunnerName: p.target_runner_name ? String(p.target_runner_name) : undefined,
          approvalDirectory: typeof p.approval_directory === 'string' && p.approval_directory.trim() ? p.approval_directory : undefined,
          approvalScopeKind: validScopeKind && scopeLabel ? validScopeKind : undefined,
          approvalScopeLabel: validScopeKind && scopeLabel ? scopeLabel : undefined,
          approvalWarning: warning,
          canSwitchToFullAccess: p.can_switch_to_full_access === true ? true : undefined,
        };
        break;
      }

      case 'approval_resolved':
        pendingApproval = null;
        break;

      case 'ui_prompt_requested': {
        const single = applySessionEvent(
          {
            ...emptyStreamState(),
            lastSeq: 0,
          },
          runnerId,
          { ...ev, seq: 0 },
        );
        pendingUIPrompt = single.pendingUIPrompt;
        break;
      }

      case 'ui_prompt_resolved':
        pendingUIPrompt = null;
        break;

      case 'ui_status_updated': {
        const key = String(p.key || p.ui_status_key || '').trim();
        const badge = String(p.badge || p.ui_status_badge || '').trim();
        if (key && key !== 'context' && key !== 'plugins') {
          if (!badgesCloned) {
            uiBadges = { ...uiBadges };
            badgesCloned = true;
          }
          if (badge) {
            uiBadges[key] = badge;
            const lastItem = items[items.length - 1];
            const isDuplicate =
              lastItem?.role === 'plugin' &&
              lastItem.pluginStatus?.key === key &&
              lastItem.pluginStatus?.badge === badge;
            if (!isDuplicate) {
              items.push({
                id: `plugin-${ev.seq || Date.now()}-${items.length}`,
                seq: ev.seq,
                startSeq: ev.seq,
                role: 'plugin',
                text: `${key}: ${badge}`,
                thinking: '',
                toolCalls: [],
                pluginStatus: { key, badge },
              });
            }
          } else {
            delete uiBadges[key];
          }
        }
        break;
      }

      case 'external_context_sync': {
        const text = String(p.text || '').trim();
        const sender = String(p.sender || 'external').trim() || 'external';
        const sourcePluginId = String(p.source_plugin_id || '').trim() || undefined;
        const timestamp = typeof p.timestamp === 'number' ? p.timestamp : ev.created_at;
        if (text) {
          const dup = ev.seq > 0 && items.some((it) => it.role === 'plugin' && it.seq === ev.seq && Boolean(it.externalContext));
          if (!dup) {
            items.push({
              id: `extctx-${ev.seq || Date.now()}-${items.length}`,
              seq: ev.seq,
              startSeq: ev.seq,
              role: 'plugin',
              text,
              thinking: '',
              toolCalls: [],
              externalContext: { sender, text, sourcePluginId, timestamp },
            });
          }
        }
        break;
      }

      case 'turn_end': {
        if (typeof p.error === 'string' && p.error.trim()) {
          lastError = p.error.trim();
        } else if (p.telemetry) {
          lastError = undefined;
        }
        if (p.telemetry) {
          const tel = p.telemetry as TurnTelemetry;
          latestTelemetry = tel;
          const hKey = tel.raw_trace_blob_hash ? `h:${tel.turn_idx}:${tel.raw_trace_blob_hash}` : '';
          const rKey = tel.recorded_at > 0 ? `r:${tel.turn_idx}:${tel.recorded_at}` : '';
          let existingIdx = hKey ? telemetryIdxMap.get(hKey) : undefined;
          if (existingIdx === undefined && rKey) existingIdx = telemetryIdxMap.get(rKey);
          if (existingIdx !== undefined) {
            turnTelemetries[existingIdx] = tel;
          } else {
            const newIdx = turnTelemetries.length;
            turnTelemetries.push(tel);
            if (hKey) telemetryIdxMap.set(hKey, newIdx);
            if (rKey) telemetryIdxMap.set(rKey, newIdx);
          }
        }
        break;
      }

      case 'compaction': {
        const single = applySessionEvent(
          {
            firstSeq: prev.firstSeq,
            hasMoreHistory: prev.hasMoreHistory,
            loadingOlderHistory: prev.loadingOlderHistory,
            lastSeq: 0,
            running,
            runStartedAt,
            items,
            latestTelemetry,
            turnTelemetries,
            lastCompactedAt,
            uiBadges,
            pendingApproval,
            pendingUIPrompt,
            todos,
            goals,
            workflowSteps,
            backgroundTasks,
            lastError,
          },
          runnerId,
          { ...ev, seq: ev.seq },
        );
        // Sync updated compaction fields
        if (single.items !== items) {
          items.length = 0;
          items.push(...single.items);
          dirtyItems.clear();
          dirtyParts.clear();
          dirtyTools.clear();
          itemCaches.clear();
          toolIndexSeeded = false;
          toolLoc.clear();
        }
        uiBadges = single.uiBadges;
        badgesCloned = true;
        lastCompactedAt = single.lastCompactedAt;
        latestTelemetry = single.latestTelemetry;
        break;
      }

      case 'background_tasks_updated': {
        const rawTasks = Array.isArray(p.tasks) ? p.tasks : [];
        const nextTasks: BackgroundTaskItem[] = [];
        for (const raw of rawTasks) {
          if (!raw || typeof raw !== 'object') continue;
          const rec = raw as Record<string, unknown>;
          const taskId = String(rec.task_id || '').trim();
          const status = String(rec.status || 'running').trim();
          if (!taskId || status !== 'running') continue;
          nextTasks.push({
            task_id: taskId,
            kind: String(rec.kind || 'local_bash'),
            title: String(rec.title || taskId),
            status,
            started_at:
              typeof rec.started_at === 'number' && Number.isFinite(rec.started_at) ? rec.started_at : Date.now(),
            exit_code: typeof rec.exit_code === 'number' ? rec.exit_code : undefined,
            stopped_by: rec.stopped_by ? String(rec.stopped_by) : undefined,
          });
        }
        backgroundTasks = nextTasks;
        break;
      }
    }
  }

  if (!changed) return prev;

  return {
    firstSeq: prev.firstSeq,
    hasMoreHistory: prev.hasMoreHistory,
    loadingOlderHistory: prev.loadingOlderHistory,
    lastSeq,
    running,
    runStartedAt,
    items,
    latestTelemetry,
    turnTelemetries,
    lastCompactedAt,
    uiBadges,
    pendingApproval,
    pendingUIPrompt,
    todos,
    goals,
    workflowSteps,
    backgroundTasks,
    lastError,
  };
}
