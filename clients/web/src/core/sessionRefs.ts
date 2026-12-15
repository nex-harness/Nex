import type { SessionRecord } from './types';

/**
 * Raw wire token syntax understood by backend `ExtractSessionReferences`: `#sess_...` / `#session_...`.
 */
export const SESSION_REF_REGEX = /#((?:sess|session)_[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)*)/g;

/**
 * Display token syntax shown inside the composer textarea so users see a readable
 * title pill (`#Title`) instead of an opaque `#sess_uuid` string, while still
 * allowing atomic cursor deletion and lossless wire-format serialization.
 *
 * We use the invisible Word Joiner (`\u2060`) as a zero-width delimiter around
 * `#<title>` (or `#<id>` when untitled) so that:
 * - Visual width / line-wrap matches 1:1 between the `<textarea>` and its
 *   highlight backdrop overlay (zero cursor drift!).
 * - Any title containing spaces or CJK punctuation stays unambiguously bounded
 *   for highlighting, atomic Backspace/Delete removal, and wire conversion.
 */
export const SESSION_REF_BOUNDARY = '\u2060';

export const COMPOSER_SESSION_TOKEN_RE = /\u2060#([^\u2060\n]+)\u2060/g;

export interface SessionRefSpan {
  start: number;
  end: number;
  raw: string;
  label: string;
  sessionId?: string;
}

export function extractPromptSessionRefs(text: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const m of text.matchAll(SESSION_REF_REGEX)) {
    const id = m[1];
    if (id && !seen.has(id)) {
      seen.add(id);
      out.push(id);
    }
  }
  return out;
}

/**
 * Sanitizes a session title for display inside a single-line composer token.
 */
export function formatSessionRefLabel(session: { id: string; title?: string }): string {
  const clean = (session.title || '')
    .replace(/[\u2060\r\n]+/g, ' ')
    .replace(/\s+/g, ' ')
    .trim();
  if (!clean) return session.id;
  return clean.length > 48 ? `${clean.slice(0, 48)}…` : clean;
}

/**
 * Builds an inline display token for the composer (`\u2060#Title\u2060`).
 */
export function buildSessionDisplayToken(label: string): string {
  const clean = label.replace(/[\u2060\r\n]+/g, ' ').trim();
  return `${SESSION_REF_BOUNDARY}#${clean}${SESSION_REF_BOUNDARY}`;
}

/**
 * Converts wire-format `#sess_...` tokens into readable `\u2060#Title\u2060` display tokens
 * and returns the accompanying `label -> sessionId` lookup map.
 */
export function wireTextToComposerDisplay(
  wireText: string,
  sessions: ReadonlyArray<Pick<SessionRecord, 'id' | 'title'>>,
): { text: string; refMap: Record<string, string> } {
  if (!wireText) return { text: wireText, refMap: {} };
  const byId = new Map<string, Pick<SessionRecord, 'id' | 'title'>>();
  for (const s of sessions) {
    byId.set(s.id, s);
  }
  const refMap: Record<string, string> = {};
  const text = wireText.replace(SESSION_REF_REGEX, (full, sid: string) => {
    const target = byId.get(sid);
    if (!target) return full;
    const label = formatSessionRefLabel(target);
    refMap[label] = sid;
    return buildSessionDisplayToken(label);
  });
  return { text, refMap };
}

/**
 * Converts composer display text (which may contain `\u2060#Title\u2060` tokens) back to
 * canonical wire format (`#sess_...`) before sending to the Runner / Server.
 */
export function composerDisplayToWireText(
  displayText: string,
  refMap: Readonly<Record<string, string>>,
  sessions?: ReadonlyArray<Pick<SessionRecord, 'id' | 'title'>>,
): string {
  if (!displayText || !displayText.includes(SESSION_REF_BOUNDARY)) return displayText;
  return displayText.replace(COMPOSER_SESSION_TOKEN_RE, (_full, label: string) => {
    const directId = refMap[label];
    if (directId) return `#${directId}`;
    if (sessions) {
      const matched = sessions.find((s) => formatSessionRefLabel(s) === label || s.id === label);
      if (matched) return `#${matched.id}`;
    }
    return `#${label}`;
  });
}

/**
 * Locates all atomic session-reference spans in the composer text — both
 * delimited display tokens (`\u2060#Title\u2060`) and raw `#sess_...` tokens.
 */
export function findSessionRefSpans(
  text: string,
  refMap?: Readonly<Record<string, string>>,
): SessionRefSpan[] {
  const spans: SessionRefSpan[] = [];
  if (!text) return spans;

  for (const m of text.matchAll(COMPOSER_SESSION_TOKEN_RE)) {
    const start = m.index ?? 0;
    const raw = m[0];
    const label = m[1] || '';
    spans.push({
      start,
      end: start + raw.length,
      raw,
      label,
      sessionId: refMap?.[label],
    });
  }

  for (const m of text.matchAll(SESSION_REF_REGEX)) {
    const start = m.index ?? 0;
    const raw = m[0];
    const end = start + raw.length;
    // Skip if already covered by a delimited display token.
    if (spans.some((sp) => start >= sp.start && end <= sp.end)) continue;
    spans.push({
      start,
      end,
      raw,
      label: m[1] || raw.slice(1),
      sessionId: m[1],
    });
  }

  spans.sort((a, b) => a.start - b.start);
  return spans;
}

/**
 * Computes the resulting text and caret position when pressing Backspace or Delete
 * adjacent to (or inside) an atomic session-reference token.
 *
 * Returns `null` if the keypress should fall through to normal character editing.
 */
export function computeAtomicSessionRefDelete(
  text: string,
  selectionStart: number,
  selectionEnd: number,
  key: 'Backspace' | 'Delete',
  refMap?: Readonly<Record<string, string>>,
): { nextText: string; nextCursor: number } | null {
  if (selectionStart !== selectionEnd) return null;
  const spans = findSessionRefSpans(text, refMap);
  if (spans.length === 0) return null;

  const cursor = selectionStart;
  for (const sp of spans) {
    if (key === 'Backspace') {
      // Case 1: Caret is right after the token, or right after a single trailing space following the token.
      const trailingSpaceEnd = text[sp.end] === ' ' ? sp.end + 1 : sp.end;
      if ((cursor > sp.start && cursor <= sp.end) || (cursor === trailingSpaceEnd && text[sp.end] === ' ')) {
        const deleteEnd = cursor === trailingSpaceEnd ? trailingSpaceEnd : text[sp.end] === ' ' ? sp.end + 1 : sp.end;
        const nextText = text.slice(0, sp.start) + text.slice(deleteEnd);
        return { nextText, nextCursor: sp.start };
      }
    } else {
      // Delete forward: caret is at the start of the token or anywhere inside it.
      if (cursor >= sp.start && cursor < sp.end) {
        const deleteEnd = text[sp.end] === ' ' ? sp.end + 1 : sp.end;
        const nextText = text.slice(0, sp.start) + text.slice(deleteEnd);
        return { nextText, nextCursor: sp.start };
      }
    }
  }

  return null;
}

/**
 * Formats a provider/model pair into a human-friendly label using the model catalog when available.
 */
export function formatModelDisplayName(
  models: Array<{ id: string; provider_id: string; display_name?: string }>,
  modelId?: string,
  providerId?: string,
): string {
  const cleanId = (modelId || '').trim();
  if (!cleanId) return '';
  const match = models.find((m) => m.id === cleanId && (!providerId || m.provider_id === providerId));
  return match?.display_name || cleanId;
}

/**
 * Resolves a raw model reference (`provider::model`, `provider/model`, or bare model id)
 * into a catalog display name, falling back to the raw reference when unknown.
 */
export function resolveModelRefLabel(
  models: Array<{ id: string; provider_id: string; display_name?: string }>,
  rawRef?: string,
  fallbackProviderId?: string,
): string {
  const trimmed = (rawRef || '').trim();
  if (!trimmed) return '';
  if (trimmed.includes('::')) {
    const [prov, mod] = trimmed.split('::');
    const label = formatModelDisplayName(models, (mod || '').trim(), (prov || '').trim());
    if (label) return label;
  }
  const direct = formatModelDisplayName(models, trimmed, fallbackProviderId);
  if (direct && direct !== trimmed) return direct;
  if (trimmed.includes('/')) {
    const idx = trimmed.indexOf('/');
    const prov = trimmed.slice(0, idx).trim();
    const mod = trimmed.slice(idx + 1).trim();
    const matched = formatModelDisplayName(models, mod, prov);
    if (matched && matched !== mod) return matched;
  }
  return direct;
}

export interface SubagentChildSessionLike {
  id?: string;
  parent_session_id?: string;
  parent_tool_call_id?: string;
  model_id?: string;
  provider_id?: string;
  thinking_effort?: string;
  runner_id?: string;
  agent_profile_slug?: string;
  title?: string;
  status?: string;
}

/**
 * Resolves the child session backing a `subagent` tool call.
 * Prefers the exact `parent_tool_call_id` link, then an explicit `childSessionId`,
 * and finally falls back to legacy child rows spawned before `parent_tool_call_id`
 * was propagated (matched by agent role + truncated prompt title, or the only candidate).
 */
export function resolveSubagentChildSession<T extends SubagentChildSessionLike>(params: {
  childSessions?: T[];
  toolCallId?: string;
  childSessionId?: string;
  agentName?: string;
  prompt?: string;
}): T | undefined {
  const { childSessions, toolCallId, childSessionId, agentName, prompt } = params;
  if (!childSessions || childSessions.length === 0) return undefined;
  if (toolCallId) {
    const byToolCall = childSessions.find((c) => c.parent_tool_call_id === toolCallId);
    if (byToolCall) return byToolCall;
  }
  if (childSessionId) {
    const byId = childSessions.find((c) => c.id === childSessionId);
    if (byId) return byId;
  }
  const legacy = childSessions.filter((c) => !c.parent_tool_call_id);
  if (legacy.length === 0) return undefined;
  const role = (agentName || '').trim().toLowerCase();
  const roleMatches = role
    ? legacy.filter((c) => (c.agent_profile_slug || '').trim().toLowerCase() === role)
    : legacy;
  const rawPrompt = (prompt || '').trim();
  const collapsedPrompt = rawPrompt.replace(/\s+/g, ' ');
  const prefixes = Array.from(new Set([rawPrompt.slice(0, 40), collapsedPrompt.slice(0, 40)].filter(Boolean)));
  for (const prefix of prefixes) {
    const titleMatch = roleMatches.find((c) => (c.title || '').includes(prefix));
    if (titleMatch) return titleMatch;
  }
  if (roleMatches.length === 1) return roleMatches[0];
  if (legacy.length === 1) return legacy[0];
  return undefined;
}

/**
 * Resolves the model label for a subagent tool call from its persisted child session or tool arguments.
 */
export function resolveSubagentModelLabel(params: {
  models: Array<{ id: string; provider_id: string; display_name?: string }>;
  childSessions?: Array<{ parent_tool_call_id?: string; model_id?: string; provider_id?: string }>;
  toolCallId?: string;
  explicitModel?: unknown;
}): string {
  const { models, childSessions, toolCallId, explicitModel } = params;
  const child = resolveSubagentChildSession({ childSessions, toolCallId });
  if (child?.model_id) {
    const label = formatModelDisplayName(models, child.model_id, child.provider_id);
    if (label) return label;
  }
  const explicit = typeof explicitModel === 'string' ? explicitModel : '';
  return resolveModelRefLabel(models, explicit);
}

/**
 * Filters active plugin status badges, suppressing legacy non-plugin `context` entries
 * and static loaded-plugin inventory (`plugins`) entries.
 */
export function filterPluginStatusEntries(uiBadges?: Record<string, string>): Array<[string, string]> {
  return Object.entries(uiBadges || {}).filter(([key, val]) => Boolean(val) && key !== 'context' && key !== 'plugins');
}
