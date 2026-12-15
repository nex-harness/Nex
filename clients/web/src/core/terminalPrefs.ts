import type { UserPreferences } from './types';

export type TerminalCursorStyle = 'block' | 'bar' | 'underline';

export interface TerminalRuntimePrefs {
  fontSize: number;
  cursorStyle: TerminalCursorStyle;
  cursorBlink: boolean;
  scrollback: number;
  smoothScroll: boolean;
}

export const TERMINAL_FONT_SIZE_DEFAULT = 13;
export const TERMINAL_FONT_SIZE_MIN = 10;
export const TERMINAL_FONT_SIZE_MAX = 24;
export const TERMINAL_SCROLLBACK_DEFAULT = 10000;
export const TERMINAL_SCROLLBACK_MIN = 1000;
export const TERMINAL_SCROLLBACK_MAX = 100000;
export const TERMINAL_SMOOTH_SCROLL_DURATION_MS = 100;

function clampInt(value: unknown, min: number, max: number, fallback: number): number {
  const num = Number(value);
  if (!Number.isFinite(num) || num <= 0) return fallback;
  return Math.min(max, Math.max(min, Math.round(num)));
}

export function resolveTerminalFontSize(value: unknown): number {
  return clampInt(value, TERMINAL_FONT_SIZE_MIN, TERMINAL_FONT_SIZE_MAX, TERMINAL_FONT_SIZE_DEFAULT);
}

export function resolveTerminalScrollback(value: unknown): number {
  return clampInt(value, TERMINAL_SCROLLBACK_MIN, TERMINAL_SCROLLBACK_MAX, TERMINAL_SCROLLBACK_DEFAULT);
}

export function resolveTerminalCursorStyle(value: unknown): TerminalCursorStyle {
  return value === 'bar' || value === 'underline' ? value : 'block';
}

export function resolveTerminalPrefs(prefs: Partial<UserPreferences>): TerminalRuntimePrefs {
  return {
    fontSize: resolveTerminalFontSize(prefs.terminal_font_size),
    cursorStyle: resolveTerminalCursorStyle(prefs.terminal_cursor_style),
    cursorBlink: prefs.terminal_cursor_blink !== false,
    scrollback: resolveTerminalScrollback(prefs.terminal_scrollback),
    smoothScroll: prefs.terminal_smooth_scroll !== false,
  };
}
