import type { AssistantTimelinePart, ChatTurnItem, ToolCallCard } from '../core/types';

/** Read-only workspace exploration tools that are safely coalesced when appearing consecutively. */
const EXPLORE_TOOL_NAMES = new Set([
  'read',
  'grep',
  'glob',
  'list_sessions',
  'search_sessions',
  'read_session_context',
  'memory_list',
  'memory_read',
  'todo_read',
  'webfetch',
  'websearch',
]);

export function isExploreTool(tc: ToolCallCard): boolean {
  if (!EXPLORE_TOOL_NAMES.has(tc.name)) return false;
  // Tool calls that produced images (e.g. reading an image file) or errored stay surfaced
  if (tc.images && tc.images.length > 0) return false;
  if (tc.status === 'error') return false;
  return true;
}

export function isBrowserTool(tc: ToolCallCard): boolean {
  return tc.name === 'browser';
}

export type TurnTimelineNode =
  | {
      id: string;
      kind: 'thinking';
      text: string;
      streaming?: boolean;
      startedAt?: number;
      endedAt?: number;
    }
  | {
      id: string;
      kind: 'text';
      text: string;
      streaming?: boolean;
    }
  | {
      id: string;
      kind: 'explore_group';
      tools: ToolCallCard[];
    }
  | {
      id: string;
      kind: 'browser_group';
      tools: ToolCallCard[];
    }
  | {
      id: string;
      kind: 'tool';
      tool: ToolCallCard;
    };

/**
 * Converts a ChatTurnItem into an ordered list of display nodes following industry agent UX:
 * 1. User-facing prose (`text`) is NEVER folded or hidden.
 * 2. Thinking blocks stay independent (streaming open, auto-collapsing when finished).
 * 3. Consecutive read-only exploration tools coalesce into a compact `explore_group`.
 * 4. Consecutive `browser` calls coalesce into a unified `browser_group` card with latest URL/screenshots.
 * 5. Side-effecting / error / interactive tools stay visible in chronological order as single-line rows.
 *
 * Legacy items without `parts` (e.g. hydrated mock fixtures) gracefully synthesize parts in
 * thinking -> toolCalls -> text order.
 */
export function buildTurnTimeline(item: ChatTurnItem): TurnTimelineNode[] {
  const toolById = new Map<string, ToolCallCard>();
  for (const tc of item.toolCalls) {
    toolById.set(tc.id, tc);
  }

  let rawParts: AssistantTimelinePart[];
  if (item.parts && item.parts.length > 0) {
    rawParts = item.parts;
    // Append any toolCalls not yet referenced in parts (defensive for partial/synthetic items)
    const seen = new Set<string>();
    for (const pt of rawParts) {
      if (pt.kind === 'tool') seen.add(pt.toolCallId);
    }
    const extraTools: AssistantTimelinePart[] = [];
    for (const tc of item.toolCalls) {
      if (!seen.has(tc.id)) {
        extraTools.push({ id: `tool_${tc.id}`, kind: 'tool', toolCallId: tc.id });
      }
    }
    if (extraTools.length > 0) {
      rawParts = [...rawParts, ...extraTools];
    }
  } else {
    rawParts = [];
    if (item.thinking && item.thinking.trim()) {
      rawParts.push({
        id: `${item.id}_thk`,
        kind: 'thinking',
        text: item.thinking,
        streaming: Boolean(item.streaming && !item.text && item.toolCalls.length === 0),
      });
    }
    for (const tc of item.toolCalls) {
      rawParts.push({ id: `tool_${tc.id}`, kind: 'tool', toolCallId: tc.id });
    }
    if (item.text && item.text.trim()) {
      rawParts.push({
        id: `${item.id}_txt`,
        kind: 'text',
        text: item.text,
        streaming: Boolean(item.streaming),
      });
    }
  }

  const nodes: TurnTimelineNode[] = [];
  for (const pt of rawParts) {
    if (pt.kind === 'thinking') {
      if (!pt.text.trim()) continue;
      const prev = nodes[nodes.length - 1];
      if (prev && prev.kind === 'thinking' && !prev.streaming && !pt.streaming) {
        // Merge adjacent completed thinking blocks if nothing appeared between them
        prev.text = `${prev.text}\n\n${pt.text}`;
        prev.endedAt = pt.endedAt ?? prev.endedAt;
      } else {
        nodes.push({
          id: pt.id,
          kind: 'thinking',
          text: pt.text,
          streaming: pt.streaming,
          startedAt: pt.startedAt,
          endedAt: pt.endedAt,
        });
      }
      continue;
    }

    if (pt.kind === 'text') {
      if (!pt.text.trim()) continue;
      const prev = nodes[nodes.length - 1];
      if (prev && prev.kind === 'text') {
        prev.text = `${prev.text}\n\n${pt.text}`;
        prev.streaming = Boolean(prev.streaming || pt.streaming);
      } else {
        nodes.push({
          id: pt.id,
          kind: 'text',
          text: pt.text,
          streaming: pt.streaming,
        });
      }
      continue;
    }

    const tc = toolById.get(pt.toolCallId);
    if (!tc) continue;

    if (isExploreTool(tc)) {
      const prev = nodes[nodes.length - 1];
      if (prev && prev.kind === 'explore_group') {
        prev.tools.push(tc);
      } else {
        nodes.push({
          id: `exp_${tc.id}`,
          kind: 'explore_group',
          tools: [tc],
        });
      }
      continue;
    }

    if (isBrowserTool(tc)) {
      const prev = nodes[nodes.length - 1];
      if (prev && prev.kind === 'browser_group') {
        prev.tools.push(tc);
      } else {
        nodes.push({
          id: `brw_${tc.id}`,
          kind: 'browser_group',
          tools: [tc],
        });
      }
      continue;
    }

    nodes.push({
      id: `tl_${tc.id}`,
      kind: 'tool',
      tool: tc,
    });
  }

  return nodes;
}
