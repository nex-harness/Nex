import { useSyncExternalStore } from 'react';
import type { ITheme } from 'ghostty-web';

export const INTERFACE_TERMINAL_THEME_ID = 'interface';
export const TERMINAL_THEME_CHANGE_EVENT = 'nex-theme-change';

export interface TerminalThemePreset {
  id: string;
  name: string;
  theme: ITheme;
}

export const TERMINAL_THEMES: TerminalThemePreset[] = [
  {
    id: 'nex-dark',
    name: 'Nex Dark',
    theme: {
      background: '#09090b',
      foreground: '#e4e4e7',
      cursor: '#3b82f6',
      cursorAccent: '#09090b',
      selectionBackground: '#264f78',
      selectionForeground: '#ffffff',
      black: '#18181b',
      red: '#ef4444',
      green: '#22c55e',
      yellow: '#eab308',
      blue: '#3b82f6',
      magenta: '#a855f7',
      cyan: '#06b6d4',
      white: '#e4e4e7',
      brightBlack: '#52525b',
      brightRed: '#f87171',
      brightGreen: '#4ade80',
      brightYellow: '#facc15',
      brightBlue: '#60a5fa',
      brightMagenta: '#c084fc',
      brightCyan: '#22d3ee',
      brightWhite: '#fafafa',
    },
  },
  {
    id: 'tokyo-night',
    name: 'Tokyo Night',
    theme: {
      background: '#1a1b26',
      foreground: '#c0caf5',
      cursor: '#7aa2f7',
      cursorAccent: '#1a1b26',
      selectionBackground: '#33467c',
      selectionForeground: '#ffffff',
      black: '#15161e',
      red: '#f7768e',
      green: '#9ece6a',
      yellow: '#e0af68',
      blue: '#7aa2f7',
      magenta: '#bb9af7',
      cyan: '#7dcfff',
      white: '#a9b1d6',
      brightBlack: '#414868',
      brightRed: '#f7768e',
      brightGreen: '#9ece6a',
      brightYellow: '#e0af68',
      brightBlue: '#7aa2f7',
      brightMagenta: '#bb9af7',
      brightCyan: '#7dcfff',
      brightWhite: '#c0caf5',
    },
  },
  {
    id: 'dracula',
    name: 'Dracula',
    theme: {
      background: '#282a36',
      foreground: '#f8f8f2',
      cursor: '#ff79c6',
      cursorAccent: '#282a36',
      selectionBackground: '#44475a',
      selectionForeground: '#f8f8f2',
      black: '#21222c',
      red: '#ff5555',
      green: '#50fa7b',
      yellow: '#f1fa8c',
      blue: '#bd93f9',
      magenta: '#ff79c6',
      cyan: '#8be9fd',
      white: '#f8f8f2',
      brightBlack: '#6272a4',
      brightRed: '#ff6e6e',
      brightGreen: '#69ff94',
      brightYellow: '#ffffa5',
      brightBlue: '#d6acff',
      brightMagenta: '#ff92df',
      brightCyan: '#a4ffff',
      brightWhite: '#ffffff',
    },
  },
  {
    id: 'catppuccin-mocha',
    name: 'Catppuccin Mocha',
    theme: {
      background: '#1e1e2e',
      foreground: '#cdd6f4',
      cursor: '#f5e0dc',
      cursorAccent: '#1e1e2e',
      selectionBackground: '#45475a',
      selectionForeground: '#cdd6f4',
      black: '#45475a',
      red: '#f38ba8',
      green: '#a6e3a1',
      yellow: '#f9e2af',
      blue: '#89b4fa',
      magenta: '#f5c2e7',
      cyan: '#94e2d5',
      white: '#bac2de',
      brightBlack: '#585b70',
      brightRed: '#f38ba8',
      brightGreen: '#a6e3a1',
      brightYellow: '#f9e2af',
      brightBlue: '#89b4fa',
      brightMagenta: '#f5c2e7',
      brightCyan: '#94e2d5',
      brightWhite: '#a6adc8',
    },
  },
  {
    id: 'solarized-dark',
    name: 'Solarized Dark',
    theme: {
      background: '#002b36',
      foreground: '#93a1a1',
      cursor: '#268bd2',
      cursorAccent: '#002b36',
      selectionBackground: '#164e63',
      selectionForeground: '#fdf6e3',
      black: '#073642',
      red: '#dc322f',
      green: '#859900',
      yellow: '#b58900',
      blue: '#268bd2',
      magenta: '#d33682',
      cyan: '#2aa198',
      white: '#eee8d5',
      brightBlack: '#586e75',
      brightRed: '#cb4b16',
      brightGreen: '#859900',
      brightYellow: '#b58900',
      brightBlue: '#268bd2',
      brightMagenta: '#6c71c4',
      brightCyan: '#2aa198',
      brightWhite: '#fdf6e3',
    },
  },
  {
    id: 'github-light',
    name: 'GitHub Light',
    theme: {
      background: '#ffffff',
      foreground: '#24292f',
      cursor: '#0969da',
      cursorAccent: '#ffffff',
      selectionBackground: '#b6e3ff',
      selectionForeground: '#24292f',
      black: '#24292f',
      red: '#cf222e',
      green: '#116329',
      yellow: '#4d2d00',
      blue: '#0969da',
      magenta: '#8250df',
      cyan: '#1b7c83',
      white: '#6e7781',
      brightBlack: '#57606a',
      brightRed: '#a40e26',
      brightGreen: '#1a7f37',
      brightYellow: '#633c01',
      brightBlue: '#218bff',
      brightMagenta: '#a475f9',
      brightCyan: '#3192aa',
      brightWhite: '#8c959f',
    },
  },
];

interface InterfaceTerminalPalette {
  background: string;
  foreground: string;
  accent: string;
  card: string;
  accentSoft: string;
}

// Mirrors the default :root / .dark tokens in index.css. These only kick in when the
// host theme has not published its CSS variables yet (for example during early boot).
const LIGHT_INTERFACE_FALLBACK: InterfaceTerminalPalette = {
  background: '#ffffff',
  foreground: '#18181b',
  accent: '#2563eb',
  card: '#ffffff',
  accentSoft: 'rgba(37, 99, 235, 0.09)',
};

const DARK_INTERFACE_FALLBACK: InterfaceTerminalPalette = {
  background: '#18191d',
  foreground: '#f4f5f7',
  accent: '#4f94ff',
  card: '#212329',
  accentSoft: 'rgba(79, 148, 255, 0.16)',
};

let cachedInterfaceTheme: TerminalThemePreset | null = null;
let cachedInterfaceThemeKey = '';

function isDarkDocument(): boolean {
  return typeof document !== 'undefined' && document.documentElement.classList.contains('dark');
}

function readRootCssVariable(name: string): string {
  if (typeof document === 'undefined') return '';
  if (typeof window !== 'undefined' && typeof window.getComputedStyle === 'function') {
    try {
      const computed = window.getComputedStyle(document.documentElement).getPropertyValue(name).trim();
      if (computed) return computed;
    } catch {
      // fall through to the inline style value
    }
  }
  return document.documentElement.style.getPropertyValue(name).trim();
}

function readInterfacePalette(dark: boolean): InterfaceTerminalPalette {
  const fallback = dark ? DARK_INTERFACE_FALLBACK : LIGHT_INTERFACE_FALLBACK;
  return {
    background: readRootCssVariable('--color-background') || fallback.background,
    foreground: readRootCssVariable('--color-foreground') || fallback.foreground,
    accent: readRootCssVariable('--color-accent') || fallback.accent,
    card: readRootCssVariable('--color-card') || fallback.card,
    accentSoft: readRootCssVariable('--color-accent-soft') || fallback.accentSoft,
  };
}

export function resolveInterfaceTerminalTheme(): TerminalThemePreset {
  const dark = isDarkDocument();
  const palette = readInterfacePalette(dark);
  const key = [
    dark ? 'dark' : 'light',
    palette.background,
    palette.foreground,
    palette.accent,
    palette.card,
    palette.accentSoft,
  ].join('\u0000');
  if (cachedInterfaceTheme && cachedInterfaceThemeKey === key) return cachedInterfaceTheme;
  const baseTheme =
    TERMINAL_THEMES.find((t) => t.id === (dark ? 'nex-dark' : 'github-light'))?.theme ??
    TERMINAL_THEMES[0].theme;
  cachedInterfaceThemeKey = key;
  cachedInterfaceTheme = {
    id: INTERFACE_TERMINAL_THEME_ID,
    name: 'Follow Interface',
    theme: {
      ...baseTheme,
      background: palette.background,
      foreground: palette.foreground,
      cursor: palette.accent,
      cursorAccent: palette.card,
      selectionBackground: palette.accentSoft,
      selectionForeground: palette.foreground,
      blue: palette.accent,
      brightBlue: palette.accent,
    },
  };
  return cachedInterfaceTheme;
}

function subscribeThemeChange(onChange: () => void): () => void {
  if (typeof window === 'undefined') return () => {};
  window.addEventListener(TERMINAL_THEME_CHANGE_EVENT, onChange);
  return () => window.removeEventListener(TERMINAL_THEME_CHANGE_EVENT, onChange);
}

function getInterfaceThemeSnapshot(): TerminalThemePreset {
  return resolveInterfaceTerminalTheme();
}

export function useInterfaceTerminalTheme(): TerminalThemePreset {
  return useSyncExternalStore(
    subscribeThemeChange,
    getInterfaceThemeSnapshot,
    getInterfaceThemeSnapshot,
  );
}

export function resolveTerminalTheme(id?: string): TerminalThemePreset {
  if (id === INTERFACE_TERMINAL_THEME_ID) {
    return resolveInterfaceTerminalTheme();
  }
  if (id) {
    const found = TERMINAL_THEMES.find((t) => t.id === id);
    if (found) return found;
  }
  return TERMINAL_THEMES[0];
}
