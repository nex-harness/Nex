// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { builtins, currentTheme, importTheme, minContrast, paintTheme } from '../core/interfaceThemes';
import { useNexStore } from '../core/store';

const defaults = { ...useNexStore.getState().preferences, theme: 'light' as const };
afterEach(() => { paintTheme(defaults); vi.unstubAllGlobals(); });
describe('interface themes', () => {
  it.each(builtins)('keeps $name small labels readable across surfaces', t => {
    expect(minContrast(t.light)).toBeGreaterThanOrEqual(4.5);
    expect(minContrast(t.dark)).toBeGreaterThanOrEqual(4.5);
  });
  it('imports only theme data under a new local identity', () => {
    const source = { ...builtins[1], css: 'ignored' };
    const theme = importTheme(JSON.stringify(source));
    expect(theme.id).toMatch(/^custom-/);
    expect(theme).toEqual({ ...builtins[1], id: theme.id });
    expect(importTheme(JSON.stringify(theme)).id).not.toBe(theme.id);
    const prefs = { ...defaults, custom_themes: [theme], interface_theme: theme.id };
    expect(currentTheme(prefs)).toBe(theme);
    paintTheme(prefs);
    expect(document.documentElement.style.getPropertyValue('--color-foreground')).toBe(theme.light.foreground);
  });
  it('rejects incomplete, oversized and non-color input and skips illegible palettes', () => {
    const source = builtins[1];
    for (const light of [null, {}, { ...source.light, extra: 'url(test)' }, { ...source.light, border: 'var(--x)' }]) {
      expect(() => importTheme(JSON.stringify({ ...source, light }))).toThrow();
    }
    expect(() => importTheme(' '.repeat(16384) + JSON.stringify(source))).toThrow();
    const theme = importTheme(JSON.stringify(source));
    theme.dark.foreground = theme.dark.sidebar;
    expect(currentTheme({ ...defaults, custom_themes: [theme], interface_theme: theme.id })).toBe(builtins[0]);
  });
  it('previews without updating the next boot, and restores default variables', () => {
    const values = new Map<string, string>();
    vi.stubGlobal('localStorage', { setItem: values.set.bind(values), getItem: values.get.bind(values) });
    const root = document.documentElement;
    paintTheme(defaults);
    const cache = JSON.stringify([builtins[0].light.background, builtins[0].dark.background]);
    paintTheme(defaults, builtins[1]);
    expect(root.style.getPropertyValue('--color-sidebar')).toBe(builtins[1].light.sidebar);
    expect(window.localStorage.getItem('nex.bootPalette')).toBe(cache);
    paintTheme({ ...defaults, theme: 'dark', interface_theme: 'paper', accent_color: 'theme' });
    expect(root.style.getPropertyValue('--color-accent')).toBe(builtins[1].dark.accent);
    paintTheme({ ...defaults, interface_theme: 'dusk', accent_color: 'rose' });
    expect(root.style.getPropertyValue('--color-accent')).toBe('');
    expect(root.dataset.accent).toBe('rose');
    paintTheme(defaults);
    expect(root.style.getPropertyValue('--color-sidebar')).toBe('');
    expect(currentTheme({ ...defaults, interface_theme: 'missing' })).toBe(builtins[0]);
  });
});
