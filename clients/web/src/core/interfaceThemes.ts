import { paletteKeys, type InterfaceTheme, type Palette, type UserPreferences } from './types';
export type { InterfaceTheme, Palette } from './types';

function palette(colors: string): Palette {
  const values = colors.split(' ');
  return Object.fromEntries(paletteKeys.map((k, i) => [k, '#' + values[i]])) as Palette;
}
export const builtins: InterfaceTheme[] = [
  { id: 'classic', name: 'Nex', light: palette('ffffff f4f5f7 ffffff 18181b 454c59 2256b5 dee8fc d7dbe3'), dark: palette('18191d 131418 23252b f4f5f7 bdc4d0 95baff 273a59 393d47') },
  { id: 'paper', name: 'Paper', light: palette('fffaf0 f3ebdd fffdf7 30261f 625447 97451f f3dac3 ddccb6'), dark: palette('241f1d 1a1716 302925 f6ebdc c6b6a5 f5b487 503426 50443b') },
  { id: 'grove', name: 'Grove', light: palette('f7fbf8 e6f0eb ffffff 182e2a 40594e 006952 c6e6db c5d9ce'), dark: palette('122522 0d1b19 1d312e e2f4ee abc8bf 7ce3be 21493e 324e47') },
  { id: 'dusk', name: 'Dusk', light: palette('f8f9ff e9edfa ffffff 1e2847 465375 473db0 dcdffc ccd3ec'), dark: palette('191c31 111526 232940 edeeff b8c1e1 b7b4ff 353963 393f61') },
];
export function contrast(a: string, b: string): number {
  function lum(hex: string) {
    return [0.2126, 0.7152, 0.0722].reduce((sum, weight, i) => {
      const v = parseInt(hex.slice(i * 2 + 1, i * 2 + 3), 16) / 255;
      return sum + weight * (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
    }, 0.05);
  }
  const ratio = lum(a) / lum(b);
  return Math.max(ratio, 1 / ratio);
}
export function minContrast(p: Palette) {
  return Math.min(...[p.background, p.sidebar, p.surface, p.selection].flatMap(bg =>
    [p.foreground, p.secondary, p.accent].map(text => contrast(bg, text))));
}
export function isDarkMode(mode: UserPreferences['theme']) {
  return mode === 'dark' || (mode === 'system' && !!window.matchMedia?.('(prefers-color-scheme: dark)').matches);
}
export const maxCustomThemes = 32;
export const maxThemeBytes = 16 * 1024;

export function validThemeName(name: unknown): name is string {
  return typeof name === 'string' && !!name.trim() && Array.from(name).length <= 64 && !/\p{Cc}/u.test(name);
}

function validPalette(p: unknown): p is Palette {
  if (!p || typeof p !== 'object' || Object.keys(p).length !== paletteKeys.length) return false;
  return paletteKeys.every(k => {
    const color = (p as Palette)[k];
    return typeof color === 'string' && /^#[0-9a-f]{6}$/i.test(color);
  });
}

// Files cannot supply a local identity, CSS declarations or executable content.
export function importTheme(json: string): InterfaceTheme {
  if (new TextEncoder().encode(json).length > maxThemeBytes) throw new Error('Oversize theme');
  const t = JSON.parse(json);
  if (!validThemeName(t?.name) || !validPalette(t.light) || !validPalette(t.dark)) throw new Error('Invalid theme');
  return { id: newThemeId(), name: t.name.trim(), light: t.light, dark: t.dark };
}

export function newThemeId() {
  const random = crypto.getRandomValues(new Uint32Array(4));
  return 'custom-' + Array.from(random, n => n.toString(16).padStart(8, '0')).join('');
}

export function readableTheme(t: InterfaceTheme) {
  return minContrast(t.light) >= 4.5 && minContrast(t.dark) >= 4.5;
}

export function themesFor(prefs: UserPreferences): InterfaceTheme[] {
  if (!Array.isArray(prefs.custom_themes)) return builtins;
  const custom = prefs.custom_themes.slice(0, maxCustomThemes).filter(t =>
    /^custom-[a-z0-9-]{1,64}$/.test(t?.id) && validThemeName(t.name) &&
    validPalette(t.light) && validPalette(t.dark) && readableTheme(t));
  return [...builtins, ...custom];
}
export function currentTheme(prefs: UserPreferences) {
  return themesFor(prefs).find(t => t.id === prefs.interface_theme) || builtins[0];
}
export function themeColors(p: Palette, accent?: string): Record<string, string> {
  const colors: Record<string, string> = {};
  function assign(value: string, names: string) {
    for (const name of names.split(' ')) colors['--color-' + name] = value;
  }
  assign(p.background, 'background header panel');
  assign(p.sidebar, 'sidebar background-shell user-message-bubble popover-header tab surface');
  assign(p.surface, 'input input-focused card popover menu tab-active');
  assign(p.foreground, 'foreground primary');
  assign(p.background, 'primary-foreground');
  assign(p.secondary, 'foreground-subtle foreground-subtlest remote-muted');
  colors['--nex-helper'] = p.secondary;
  assign(p.border, 'border');
  assign(p.secondary + '70', 'border-hover');
  assign(p.foreground + '10', 'hover surface-hover menu-hover');
  assign(p.foreground + '18', 'selected tag secondary markdown-inline-code');
  assign(p.selection, 'card-selected');
  if (!accent || accent === 'theme') {
    assign(p.accent, 'accent brand-blue icon-blue');
    assign(p.selection, 'accent-soft');
    assign(p.accent + '55', 'accent-border');
    assign(contrast('#ffffff', p.accent) >= 4.5 ? '#ffffff' : '#101114', 'accent-foreground');
  }
  return colors;
}

// Previews are deliberately not written to preferences or the first-paint cache.
let previous: string[] = [];
export function paintTheme(prefs: UserPreferences, preview?: InterfaceTheme) {
  if (typeof document === 'undefined') return;
  const root = document.documentElement;
  const theme = preview || currentTheme(prefs);
  const dark = isDarkMode(prefs.theme);
  root.classList.toggle('dark', dark);
  root.classList.toggle('light-forced', !dark);
  root.style.colorScheme = dark ? 'dark' : 'light';
  root.dataset.nexTheme = theme.id;
  root.dataset.nexCodeTheme = prefs.code_theme === 'fixed-light' ? 'light' : prefs.code_theme === 'fixed-dark' ? 'dark' : 'auto';
  root.dataset.accent = prefs.accent_color || 'cobalt';
  const colors = theme.id === 'classic' ? {} : themeColors(dark ? theme.dark : theme.light, prefs.accent_color);
  for (const key of previous) if (!(key in colors)) root.style.removeProperty(key);
  for (const [key, value] of Object.entries(colors)) root.style.setProperty(key, value);
  previous = Object.keys(colors);
  root.style.removeProperty('background-color');
  if (!preview) {
    try {
      localStorage.setItem('nex.theme', prefs.theme);
      localStorage.setItem('nex.accent', prefs.accent_color || 'cobalt');
      localStorage.setItem('nex.bootPalette', JSON.stringify([theme.light.background, theme.dark.background]));
    } catch { /* storage may be unavailable in private mode */ }
  }
  window.dispatchEvent(new Event('nex-theme-change'));
}
