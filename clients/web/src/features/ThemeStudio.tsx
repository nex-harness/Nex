import { useEffect, useRef, useState } from 'react';
import { currentTheme, importTheme, isDarkMode, maxCustomThemes, maxThemeBytes,
  minContrast, newThemeId, paintTheme, validThemeName } from '../core/interfaceThemes';
import { useNexStore } from '../core/store';
import { paletteKeys, type InterfaceTheme } from '../core/types';
import { useT } from '../i18n/useT';
import type { SaveTheme } from './ThemePicker';

const button = 'rounded-lg border border-border px-2.5 py-1.5 hover:bg-hover disabled:opacity-50';

function exportTheme(theme: InterfaceTheme) {
  const file = new Blob([JSON.stringify(theme, null, 2)], { type: 'application/json' });
  const link = document.createElement('a');
  link.href = URL.createObjectURL(file);
  link.download = `${theme.id}.json`;
  link.click();
  setTimeout(() => URL.revokeObjectURL(link.href), 1000);
}

export function ThemeStudio({ save }: { save: SaveTheme }) {
  const t = useT();
  const prefs = useNexStore(s => s.preferences);
  const active = currentTheme(prefs);
  const custom = prefs.custom_themes ?? [];
  const [editing, setEditing] = useState<InterfaceTheme>();
  const [status, setStatus] = useState('');
  const fileInput = useRef<HTMLInputElement>(null);
  useEffect(() => setStatus(''), [active.id]);

  async function load(file: File) {
    try {
      if (file.size > maxThemeBytes) throw new Error('Oversize theme');
      setEditing(importTheme(await file.text()));
      setStatus('');
    } catch { setStatus(t('skins.invalid')); }
  }

  async function share() {
    try {
      await navigator.clipboard.writeText(JSON.stringify(active, null, 2));
      setStatus(t('skins.copied'));
    } catch { setStatus(t('skins.copyError')); }
  }

  function duplicate() {
    const name = t('skins.copyName', { name: Array.from(active.name).slice(0, 56).join('') });
    setEditing({ ...active, id: newThemeId(), name });
  }

  async function remove() {
    if (!window.confirm(t('skins.confirm', { name: active.name }))) return;
    await save({ interface_theme: 'classic', custom_themes: custom.filter(c => c.id !== active.id) });
  }

  return <div className="space-y-2 text-ui-sm">
    <div className="flex flex-wrap gap-1.5">
      {active.id.startsWith('custom-') && <>
        <button type="button" className={button} onClick={() => setEditing(active)}>{t('common.edit')}</button>
        <button type="button" className={button} onClick={remove}>{t('skins.remove')}</button>
      </>}
      {custom.length < maxCustomThemes && <>
        <button type="button" className={button} onClick={duplicate}>{t('skins.duplicate')}</button>
        <button type="button" className={button} onClick={() => fileInput.current?.click()}>{t('skins.import')}</button>
        <input ref={fileInput} type="file" hidden accept=".json,application/json" onChange={e => {
          const file = e.currentTarget.files?.[0];
          e.currentTarget.value = '';
          if (file) void load(file);
        }} />
      </>}
      <button type="button" className={button} onClick={() => exportTheme(active)}>{t('skins.export')}</button>
      <button type="button" className={button} onClick={share}>{t('skins.share')}</button>
      {active.id !== 'classic' && <button type="button" className={button}
        onClick={() => void save({ interface_theme: 'classic', accent_color: 'theme' })}>{t('skins.reset')}</button>}
    </div>
    {custom.length >= maxCustomThemes && <p>{t('skins.limit')}</p>}
    {status && <p role="status">{status}</p>}
    {editing && <ThemeEditor initial={editing} save={save} close={() => setEditing(undefined)} />}
  </div>;
}

function ThemeEditor({ initial, save, close }: { initial: InterfaceTheme; save: SaveTheme; close: () => void }) {
  const t = useT();
  const prefs = useNexStore(s => s.preferences);
  const dialog = useRef<HTMLDialogElement>(null);
  const [draft, setDraft] = useState(initial);
  const [mode, setMode] = useState<'light' | 'dark'>(() => isDarkMode(prefs.theme) ? 'dark' : 'light');
  const [saving, setSaving] = useState(false);
  const light = minContrast(draft.light);
  const dark = minContrast(draft.dark);
  const readable = Math.min(light, dark) >= 4.5;
  useEffect(() => {
    const el = dialog.current!;
    el.showModal();
    return () => {
      el.close();
      paintTheme(useNexStore.getState().preferences);
    };
  }, []);
  useEffect(() => {
    if (readable) paintTheme({ ...prefs, theme: mode }, draft);
    else paintTheme(prefs);
  }, [prefs, draft, mode, readable]);

  async function commit() {
    const themes = [...(prefs.custom_themes ?? [])];
    const index = themes.findIndex(c => c.id === draft.id);
    themes[index === -1 ? themes.length : index] = { ...draft, name: draft.name.trim() };
    setSaving(true);
    if (await save({ custom_themes: themes, interface_theme: draft.id })) close();
    else setSaving(false);
  }

  return <dialog ref={dialog} aria-label={t('skins.title')} onCancel={e => { e.preventDefault(); if (!saving) close(); }}
    className="m-auto w-[min(460px,95vw)] space-y-4 rounded-2xl border border-border bg-popover p-5 text-foreground shadow-xl backdrop:bg-black/25">
    <label className="block font-medium">{t('skins.name')}
      <input className="mt-1 w-full rounded-lg border border-border bg-input px-3 py-2" maxLength={64}
        value={draft.name} onChange={e => setDraft({ ...draft, name: e.target.value })} />
    </label>
    <div className="flex gap-2">
      {(['light', 'dark'] as const).map(m => <button key={m} type="button" aria-pressed={mode === m}
        className={`${button} flex-1 aria-pressed:border-accent aria-pressed:bg-accent-soft`}
        onClick={() => setMode(m)}>{t(`settings.theme.${m}`)}</button>)}
    </div>
    <div className="grid grid-cols-[repeat(auto-fit,minmax(158px,1fr))] gap-2">
      {paletteKeys.map(key => <label key={key} className="flex items-center gap-2 rounded-lg border border-border p-2">
        <input type="color" aria-label={t(`skins.${key}`)} value={draft[mode][key]} className="size-8 shrink-0 cursor-pointer"
          onChange={e => setDraft({ ...draft, [mode]: { ...draft[mode], [key]: e.target.value } })} />
        <span>{t(`skins.${key}`)}<span className="block font-mono text-foreground-subtle">{draft[mode][key]}</span></span>
      </label>)}
    </div>
    <p>{t('skins.contrast', { light: light.toFixed(2), dark: dark.toFixed(2) })}</p>
    {!readable && <p role="alert" className="text-destructive">{t('skins.low')}</p>}
    <div className="flex justify-end gap-2">
      <button type="button" className={button} disabled={saving} onClick={close}>{t('common.cancel')}</button>
      <button type="button" className="rounded-lg bg-accent px-4 py-1.5 text-accent-foreground disabled:opacity-50"
        disabled={saving || !readable || !validThemeName(draft.name)} onClick={commit}>{t('common.save')}</button>
    </div>
  </dialog>;
}
