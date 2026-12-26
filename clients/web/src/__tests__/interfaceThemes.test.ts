// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { builtins, currentTheme, minContrast, paintTheme } from '../core/interfaceThemes';
import { useNexStore } from '../core/store';

const defaults = { ...useNexStore.getState().preferences, theme: 'light' as const };
afterEach(() => { paintTheme(defaults); vi.unstubAllGlobals(); });
describe('interface themes', () => {
  it.each(builtins)('keeps $name small labels readable across surfaces', t => {
    expect(minContrast(t.light)).toBeGreaterThanOrEqual(4.5);
    expect(minContrast(t.dark)).toBeGreaterThanOrEqual(4.5);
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
