import { useEffect, useState } from 'react';
import { useNexStore } from '../core/store';
import { ThemeStudio } from './ThemeStudio';
import { currentTheme, isDarkMode, themesFor } from '../core/interfaceThemes';
import { formatMsg } from '../i18n/messages';
import type { UserPreferences } from '../core/types';

export type SaveTheme = (patch: Partial<UserPreferences>) => Promise<boolean>;
export function ThemePicker({ save }: { save: SaveTheme }) {
  const prefs = useNexStore(s => s.preferences);
  const locale = useNexStore(s => s.locale);
  const activeId = currentTheme(prefs).id;
  const [dark, setDark] = useState(() => isDarkMode(prefs.theme));
  useEffect(() => {
    const sync = () => setDark(document.documentElement.classList.contains('dark'));
    sync();
    window.addEventListener('nex-theme-change', sync);
    return () => window.removeEventListener('nex-theme-change', sync);
  }, []);
  return (
    <div className="space-y-2">
      <div className="text-ui-base font-semibold">{formatMsg(locale, 'skins.title')}</div>
      <div className="grid grid-cols-[repeat(auto-fit,minmax(130px,1fr))] gap-3">
        {themesFor(prefs).map(t => {
          const p = dark ? t.dark : t.light;
          const active = activeId === t.id;
          return <button key={t.id} type="button" aria-pressed={active} data-testid={`theme-card-${t.id}`}
            onClick={() => void save({ interface_theme: t.id })}
            className={`rounded-xl border p-2 text-left ${active ? 'border-accent bg-accent-soft' : 'border-border hover:border-border-hover'}`}>
            <span className="flex h-20 overflow-hidden rounded-lg border" style={{ background: p.background, borderColor: p.border }}>
              <span className="w-1/3 space-y-2 p-2" style={{ background: p.sidebar }}>
                <span className="block h-2 rounded" style={{ background: p.secondary }} />
                <span className="block h-3 rounded" style={{ background: p.selection }} />
              </span>
              <span className="flex flex-1 flex-col gap-2 p-2">
                <span className="h-1.5 w-2/3 rounded" style={{ background: p.foreground }} />
                <span className="h-1 w-4/5 rounded" style={{ background: p.secondary }} />
                <span className="mt-auto flex justify-end rounded border p-1" style={{ background: p.surface, borderColor: p.border }}>
                  <span className="size-2.5 rounded-full" style={{ background: p.accent }} />
                </span>
              </span>
            </span>
            <span className="mt-1.5 block truncate text-ui-sm font-medium">{active && '✓ '}{t.name}</span>
          </button>;
        })}
      </div>
      <ThemeStudio save={save} />
      <label className="flex flex-wrap items-center justify-between gap-2 pt-3 text-ui-sm">
        {formatMsg(locale, 'skins.code')}
        <select data-testid="code-theme" className="rounded-md border border-border bg-input px-2 py-1"
          value={['fixed-light', 'fixed-dark'].includes(prefs.code_theme) ? prefs.code_theme : 'auto'}
          onChange={e => void save({ code_theme: e.target.value })}>
          <option value="auto">{formatMsg(locale, 'skins.follow')}</option>
          <option value="fixed-light">{formatMsg(locale, 'settings.theme.light')}</option>
          <option value="fixed-dark">{formatMsg(locale, 'settings.theme.dark')}</option>
        </select>
      </label>
    </div>
  );
}
