import type { AssistantTimelinePart, ChatTurnItem, ToolCallCard } from './types';
import { extractToolFilePath, normalizeToolName, resolveToolDiffInfo } from './toolNormalization';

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
  'tool_search',
  'webfetch',
  'websearch',
]);

export function isExploreTool(tc: ToolCallCard): boolean {
  if (!EXPLORE_TOOL_NAMES.has(normalizeToolName(tc.name))) return false;
  // Tool calls that produced images (e.g. reading an image file) or errored stay surfaced
  if (tc.images && tc.images.length > 0) return false;
  if (tc.status === 'error') return false;
  return true;
}

export function isBrowserTool(tc: ToolCallCard): boolean {
  return normalizeToolName(tc.name) === 'browser';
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

export interface TurnProcessImage {
  src: string;
  toolName: string;
}

export interface TurnProcessSummary {
  stepCount: number;
  toolCount: number;
  thinkingCount: number;
  thinkingSec: number;
  editedFiles: number;
  additions: number;
  deletions: number;
  hasError: boolean;
  running: boolean;
  pinnedImages: TurnProcessImage[];
}

export interface PartitionedTurnTimeline {
  /** All non-prose execution nodes (thinking, exploration/browser groups, tool calls). */
  processNodes: TurnTimelineNode[];
  /** All user-facing assistant prose nodes (never folded into the process collapse). */
  finalNodes: TurnTimelineNode[];
  /** Compact summary metrics for rendering a collapsed process pill/card. */
  summary: TurnProcessSummary;
  /** True when processNodes can safely be collapsed into a single summary disclosure. */
  canCollapseProcess: boolean;
}

function collectNodeTools(node: TurnTimelineNode): ToolCallCard[] {
  if (node.kind === 'tool') return [node.tool];
  if (node.kind === 'explore_group' || node.kind === 'browser_group') return node.tools;
  return [];
}

function imageSrcFromAttachment(img: { mime_type?: string; data_b64?: string; image_url?: string }): string {
  if (img.image_url) return img.image_url;
  if (img.data_b64) return `data:${img.mime_type || 'image/png'};base64,${img.data_b64}`;
  return '';
}

function filePathFromTool(tc: ToolCallCard): string {
  try {
    const a = JSON.parse(tc.argsText || '{}');
    if (!a || typeof a !== 'object') return '';
    return extractToolFilePath(a as Record<string, unknown>);
  } catch {
    return '';
  }
}

export function isTimelineNodeActive(node: TurnTimelineNode): boolean {
  if (node.kind === 'thinking') return Boolean(node.streaming);
  if (node.kind === 'text') return Boolean(node.streaming);
  if (node.kind === 'tool') return node.tool.status === 'running';
  return node.tools.some((t) => t.status === 'running');
}

export function summarizeTimelineNodes(
  nodes: TurnTimelineNode[],
  options?: { running?: boolean; hasFinalNodes?: boolean },
): TurnProcessSummary {
  let toolCount = 0;
  let thinkingCount = 0;
  let thinkingMs = 0;
  let additions = 0;
  let deletions = 0;
  let errorCount = 0;
  let lastToolErrored = false;
  const running = Boolean(options?.running);
  const editedFileSet = new Set<string>();
  const pinnedImages: TurnProcessImage[] = [];

  for (const node of nodes) {
    if (node.kind === 'thinking') {
      thinkingCount += 1;
      if (node.startedAt && node.endedAt && node.endedAt >= node.startedAt) {
        thinkingMs += node.endedAt - node.startedAt;
      }
      continue;
    }
    const tools = collectNodeTools(node);
    for (const tc of tools) {
      toolCount += 1;
      lastToolErrored = tc.status === 'error';
      if (tc.status === 'error') errorCount += 1;
      const canonical = normalizeToolName(tc.name);
      const diffInfo = resolveToolDiffInfo(tc);
      if (diffInfo.additions) additions += diffInfo.additions;
      if (diffInfo.deletions) deletions += diffInfo.deletions;
      if (canonical === 'edit' || canonical === 'write' || diffInfo.additions || diffInfo.deletions) {
        const fp = filePathFromTool(tc);
        if (fp) editedFileSet.add(fp);
      }
      if (tc.images && tc.images.length > 0) {
        for (const img of tc.images) {
          const src = imageSrcFromAttachment(img);
          if (src) pinnedImages.push({ src, toolName: canonical || tc.name });
        }
      }
    }
  }

  const hasError = !running && !options?.hasFinalNodes && lastToolErrored && errorCount > 0;
  const stepCount = toolCount + thinkingCount;
  const thinkingSec = thinkingMs > 0 ? Math.max(1, Math.round(thinkingMs / 1000)) : 0;

  return {
    stepCount,
    toolCount,
    thinkingCount,
    thinkingSec,
    editedFiles: editedFileSet.size,
    additions,
    deletions,
    hasError,
    running,
    pinnedImages,
  };
}

function isNonWorkTailTool(node: TurnTimelineNode): boolean {
  if (node.kind !== 'tool') return false;
  const name = normalizeToolName(node.tool.name);
  return name === 'ask_user_question' || name === 'todo_write' || name === 'todo_read';
}

function isSubstantiveProse(text: string): boolean {
  const trimmed = text.trim();
  if (!trimmed) return false;
  if (trimmed.length >= 240) return true;
  if (/\n\s*\n/.test(trimmed)) return true;
  if (/^#{1,6}\s/m.test(trimmed)) return true;
  if (/^\s*(?:[-*+]|\d+\.)\s/m.test(trimmed)) return true;
  if (/```/.test(trimmed)) return true;
  const nonEmptyLines = trimmed.split('\n').filter((l) => l.trim().length > 0);
  return nonEmptyLines.length >= 3;
}

/**
 * Splits a turn's chronological timeline into:
 * - `processNodes`: thinking, tool execution steps, and brief 1-line transitional narration before work tools
 * - `finalNodes`: all user-facing assistant prose (final answers, substantive multi-line/Markdown outputs,
 *   and prose before/after trailing `ask_user_question` or `todo_write` calls — never folded or hidden)
 * - `summary`: step count, thinking duration, file diff stats, error flag, and pinned images
 *
 * Designed so both Web (auto-collapsing historical turns) and Mobile (live 2-step tail +
 * collapsed completed process pill -> detail bottom sheet) share identical semantics.
 */
export function partitionTurnTimeline(
  nodes: TurnTimelineNode[],
  options?: { streaming?: boolean },
): PartitionedTurnTimeline {
  let lastNonTextIdx = -1;
  let lastWorkIdx = -1;
  let lastTextIdx = -1;
  for (let i = 0; i < nodes.length; i++) {
    const node = nodes[i];
    if (node.kind === 'text') {
      lastTextIdx = i;
    } else {
      lastNonTextIdx = i;
      if (!isNonWorkTailTool(node)) {
        lastWorkIdx = i;
      }
    }
  }

  let processNodes: TurnTimelineNode[] = [];
  let finalNodes: TurnTimelineNode[] = [];

  if (lastNonTextIdx === -1) {
    // Pure prose turn — nothing to collapse
    finalNodes = nodes;
  } else {
    for (let i = 0; i < nodes.length; i++) {
      const node = nodes[i];
      if (node.kind !== 'text') {
        processNodes.push(node);
        continue;
      }
      const afterWork = i > lastWorkIdx;
      const substantive = isSubstantiveProse(node.text);
      if (substantive || (afterWork && (!options?.streaming || i > lastNonTextIdx))) {
        finalNodes.push(node);
      } else {
        processNodes.push(node);
      }
    }

    // If a completed turn ended with a work tool after a short text block and produced no
    // subsequent prose, still surface that latest text block outside the collapse.
    if (finalNodes.length === 0 && !options?.streaming && lastTextIdx >= 0) {
      const target = nodes[lastTextIdx];
      processNodes = processNodes.filter((n) => n !== target);
      finalNodes = [target];
    }
  }

  const summary = summarizeTimelineNodes(processNodes, {
    running: Boolean(options?.streaming),
    hasFinalNodes: finalNodes.length > 0,
  });

  return {
    processNodes,
    finalNodes,
    summary,
    canCollapseProcess: processNodes.length > 0 && summary.stepCount > 0,
  };
}
