/**
 * In-conversation text search helpers.
 *
 * Matches are collected from rendered turn DOM text nodes (never mutating React's
 * text nodes). Highlighting prefers the CSS Custom Highlight API and falls back
 * to native Selection on older WebKit/WebView builds.
 */

export const CONVERSATION_FIND_MATCH_HIGHLIGHT = 'nex-conversation-find-match';
export const CONVERSATION_FIND_ACTIVE_HIGHLIGHT = 'nex-conversation-find-active';

interface HighlightRegistryLike {
  set(name: string, highlight: Highlight): void;
  delete(name: string): boolean;
}

function getHighlightRegistry(): HighlightRegistryLike | null {
  if (typeof CSS === 'undefined' || !CSS.highlights || typeof Highlight === 'undefined') return null;
  const registry = CSS.highlights as unknown as Partial<HighlightRegistryLike>;
  if (typeof registry.set !== 'function' || typeof registry.delete !== 'function') return null;
  return registry as HighlightRegistryLike;
}

function escapeRegExp(text: string): string {
  return text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function shouldSkipTextNode(node: Text): boolean {
  const parent = node.parentElement;
  if (!parent) return true;
  if (parent.closest('[data-nex-find-ignore]')) return true;
  if (parent.closest('script, style, textarea, input')) return true;
  return false;
}

/**
 * Collect non-overlapping case-insensitive matches for `query` across every rendered
 * conversation turn inside `root`, in DOM (reading) order.
 */
export function collectConversationFindRanges(root: HTMLElement, query: string): Range[] {
  if (!query.trim()) return [];
  let pattern: RegExp;
  try {
    pattern = new RegExp(escapeRegExp(query), 'gi');
  } catch {
    return [];
  }

  const ranges: Range[] = [];
  const turns = Array.from(root.querySelectorAll<HTMLElement>('[data-nex-find-turn]'));
  for (const turn of turns) {
    const walker = document.createTreeWalker(turn, NodeFilter.SHOW_TEXT, {
      acceptNode(node) {
        return shouldSkipTextNode(node as Text) ? NodeFilter.FILTER_REJECT : NodeFilter.FILTER_ACCEPT;
      },
    });
    let node = walker.nextNode();
    while (node) {
      const text = node.nodeValue || '';
      if (text.trim()) {
        pattern.lastIndex = 0;
        let match: RegExpExecArray | null;
        while ((match = pattern.exec(text)) !== null) {
          if (match[0].length === 0) {
            pattern.lastIndex += 1;
            continue;
          }
          const range = document.createRange();
          range.setStart(node, match.index);
          range.setEnd(node, match.index + match[0].length);
          ranges.push(range);
        }
      }
      node = walker.nextNode();
    }
  }
  return ranges;
}

function clearFallbackSelection(): void {
  if (typeof window === 'undefined') return;
  const sel = window.getSelection?.();
  if (sel && sel.rangeCount > 0) {
    try {
      sel.removeAllRanges();
    } catch {
      // ignore
    }
  }
}

export function applyConversationFindHighlights(ranges: Range[], activeIdx: number): void {
  const activeRange = activeIdx >= 0 && activeIdx < ranges.length ? ranges[activeIdx] : null;
  const registry = getHighlightRegistry();
  if (registry) {
    if (ranges.length > 0) {
      registry.set(CONVERSATION_FIND_MATCH_HIGHLIGHT, new Highlight(...ranges));
    } else {
      registry.delete(CONVERSATION_FIND_MATCH_HIGHLIGHT);
    }
    if (activeRange) {
      registry.set(CONVERSATION_FIND_ACTIVE_HIGHLIGHT, new Highlight(activeRange));
    } else {
      registry.delete(CONVERSATION_FIND_ACTIVE_HIGHLIGHT);
    }
    return;
  }

  // Fallback for engines without CSS Custom Highlight API: select the active match.
  const sel = typeof window !== 'undefined' ? window.getSelection?.() : null;
  if (!sel) return;
  if (activeRange) {
    try {
      sel.removeAllRanges();
      sel.addRange(activeRange);
    } catch {
      // ignore
    }
  } else {
    clearFallbackSelection();
  }
}

export function clearConversationFindHighlights(): void {
  const registry = getHighlightRegistry();
  if (registry) {
    registry.delete(CONVERSATION_FIND_MATCH_HIGHLIGHT);
    registry.delete(CONVERSATION_FIND_ACTIVE_HIGHLIGHT);
  }
  clearFallbackSelection();
}

export function scrollConversationRangeIntoView(range: Range, scrollEl: HTMLElement): void {
  const rect = typeof range.getBoundingClientRect === 'function' ? range.getBoundingClientRect() : null;
  if (rect && (rect.height > 0 || rect.width > 0)) {
    const containerRect = scrollEl.getBoundingClientRect();
    const offset = Math.max(48, scrollEl.clientHeight * 0.32);
    const targetTop = scrollEl.scrollTop + (rect.top - containerRect.top) - offset;
    const maxTop = Math.max(0, scrollEl.scrollHeight - scrollEl.clientHeight);
    const clamped = Math.max(0, Math.min(maxTop, targetTop));
    if (typeof scrollEl.scrollTo === 'function') {
      scrollEl.scrollTo({ top: clamped, behavior: 'smooth' });
    } else {
      scrollEl.scrollTop = clamped;
    }
    return;
  }
  const parentEl = range.startContainer.parentElement;
  if (parentEl && typeof parentEl.scrollIntoView === 'function') {
    parentEl.scrollIntoView({ block: 'center', behavior: 'smooth' });
  }
}
