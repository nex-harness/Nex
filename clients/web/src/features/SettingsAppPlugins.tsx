import { AlertCircle, Check, FolderInput, Play, Puzzle, Trash2, Upload } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { apiFetch, apiUploadForm } from '../core/protocol';
import { useNexStore } from '../core/store';
import { AppPluginRecord, AppPluginSettingField } from '../core/types';
import { formatMsg, formatRelativeTimeShort } from '../i18n/messages';
import { SectionHeading, SettingsGroupCard, Toggle } from './SettingsPage';

export function SettingsAppPlugins({ onFlash }: { onFlash: (msg: string) => void }) {
  const locale = useNexStore((s) => s.locale);
  const appPlugins = useNexStore((s) => s.appPlugins);
  const refreshAppPlugins = useNexStore((s) => s.refreshAppPlugins);
  const openPluginView = useNexStore((s) => s.openPluginView);
  const openPluginRightTab = useNexStore((s) => s.openPluginRightTab);

  const [dirInput, setDirInput] = useState('');
  const [mounting, setMounting] = useState(false);
  const [uploading, setUploading] = useState(false);
  const [installError, setInstallError] = useState('');
  const fileInputRef = useRef<HTMLInputElement | null>(null);

  const [draftConfig, setDraftConfig] = useState<Record<string, Record<string, unknown>>>({});
  const [draftSecrets, setDraftSecrets] = useState<Record<string, Record<string, string>>>({});
  const [savingId, setSavingId] = useState<string | null>(null);
  const [invokingKey, setInvokingKey] = useState<string | null>(null);
  const [feedbackById, setFeedbackById] = useState<Record<string, { ok: boolean; text: string }>>({});

  useEffect(() => {
    void refreshAppPlugins();
  }, [refreshAppPlugins]);

  useEffect(() => {
    setDraftConfig((prev) => {
      const next = { ...prev };
      for (const p of appPlugins) {
        if (!next[p.id]) {
          next[p.id] = { ...(p.config || {}) };
        }
      }
      return next;
    });
  }, [appPlugins]);

  const handleMountDir = async () => {
    const trimmed = dirInput.trim();
    if (!trimmed) return;
    setMounting(true);
    setInstallError('');
    try {
      await apiFetch<AppPluginRecord>('/api/v1/app-plugins/install-dir', {
        method: 'POST',
        body: JSON.stringify({ path: trimmed }),
      });
      setDirInput('');
      await refreshAppPlugins();
    } catch (e) {
      setInstallError(e instanceof Error ? e.message : String(e));
    } finally {
      setMounting(false);
    }
  };

  const handleUploadArchive = async (file: File) => {
    setUploading(true);
    setInstallError('');
    try {
      const fd = new FormData();
      fd.append('file', file);
      await apiUploadForm<AppPluginRecord>('/api/v1/app-plugins/install-archive', fd);
      await refreshAppPlugins();
    } catch (e) {
      setInstallError(e instanceof Error ? e.message : String(e));
    } finally {
      setUploading(false);
    }
  };

  const updateFieldVal = (pluginId: string, field: AppPluginSettingField, val: unknown) => {
    if (field.type === 'password') {
      setDraftSecrets((prev) => ({
        ...prev,
        [pluginId]: { ...(prev[pluginId] || {}), [field.key]: String(val ?? '') },
      }));
      return;
    }
    setDraftConfig((prev) => ({
      ...prev,
      [pluginId]: { ...(prev[pluginId] || {}), [field.key]: val },
    }));
  };

  const handleSavePlugin = async (p: AppPluginRecord, overrideEnabled?: boolean) => {
    setSavingId(p.id);
    try {
      const cfg = draftConfig[p.id] || p.config || {};
      const secs = draftSecrets[p.id] || {};
      const saved = await apiFetch<AppPluginRecord>(`/api/v1/app-plugins/${encodeURIComponent(p.id)}`, {
        method: 'PUT',
        body: JSON.stringify({
          enabled: overrideEnabled !== undefined ? overrideEnabled : p.enabled,
          config: cfg,
          secrets: secs,
        }),
      });
      setDraftConfig((prev) => ({ ...prev, [p.id]: { ...(saved.config || {}) } }));
      setDraftSecrets((prev) => ({ ...prev, [p.id]: {} }));
      setFeedbackById((prev) => ({
        ...prev,
        [p.id]: { ok: true, text: formatMsg(locale, 'appPlugins.saved', { name: p.name }) },
      }));
      onFlash(formatMsg(locale, 'appPlugins.saved', { name: p.name }));
      await refreshAppPlugins();
    } catch (e) {
      setFeedbackById((prev) => ({
        ...prev,
        [p.id]: { ok: false, text: e instanceof Error ? e.message : String(e) },
      }));
    } finally {
      setSavingId(null);
    }
  };

  const handleInvokeAction = async (p: AppPluginRecord, actionId: string, actionLabel: string) => {
    const key = `${p.id}:${actionId}`;
    setInvokingKey(key);
    try {
      await handleSavePlugin(p);
      const res = await apiFetch<{ ok?: boolean; error?: string; result?: unknown }>(
        `/api/v1/app-plugins/${encodeURIComponent(p.id)}/invoke`,
        {
          method: 'POST',
          body: JSON.stringify({ action: actionId, payload: {} }),
        },
      );
      await refreshAppPlugins();
      if (res?.ok === false) {
        setFeedbackById((prev) => ({
          ...prev,
          [p.id]: {
            ok: false,
            text: formatMsg(locale, 'appPlugins.actionFailed', {
              action: actionLabel,
              error: res.error || 'unknown',
            }),
          },
        }));
      } else {
        setFeedbackById((prev) => ({
          ...prev,
          [p.id]: {
            ok: true,
            text: formatMsg(locale, 'appPlugins.actionSuccess', { action: actionLabel }),
          },
        }));
      }
    } catch (e) {
      setFeedbackById((prev) => ({
        ...prev,
        [p.id]: {
          ok: false,
          text: formatMsg(locale, 'appPlugins.actionFailed', {
            action: actionLabel,
            error: e instanceof Error ? e.message : String(e),
          }),
        },
      }));
    } finally {
      setInvokingKey(null);
    }
  };

  const handleUninstall = async (pluginId: string) => {
    await apiFetch(`/api/v1/app-plugins/${encodeURIComponent(pluginId)}`, { method: 'DELETE' });
    await refreshAppPlugins();
  };

  return (
    <div data-testid="settings-app-plugins" className="space-y-4">
      <SectionHeading
        title={formatMsg(locale, 'appPlugins.title')}
        description={formatMsg(locale, 'appPlugins.desc')}
      />

      <SettingsGroupCard>
        <div className="space-y-3 p-4 text-ui-xs">
          <div className="font-medium text-foreground-subtle">{formatMsg(locale, 'appPlugins.installDirLabel')}</div>
          <div className="flex flex-wrap items-center gap-2">
            <input
              data-testid="app-plugins-install-dir-input"
              value={dirInput}
              onChange={(e) => setDirInput(e.target.value)}
              placeholder={formatMsg(locale, 'appPlugins.installDirPlaceholder')}
              className="h-8 min-w-[220px] flex-1 rounded-lg border border-border bg-background px-2.5 text-ui-xs text-foreground focus:outline-none"
            />
            <button
              type="button"
              data-testid="app-plugins-mount-btn"
              disabled={mounting || !dirInput.trim()}
              onClick={() => void handleMountDir()}
              className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-brand-blue px-3 text-ui-xs font-medium text-white disabled:opacity-60"
            >
              <FolderInput className="size-3.5" />
              <span>{formatMsg(locale, mounting ? 'appPlugins.mounting' : 'appPlugins.mountBtn')}</span>
            </button>

            <input
              ref={fileInputRef}
              type="file"
              accept=".nexapp,.zip"
              className="hidden"
              onChange={(e) => {
                const f = e.target.files?.[0];
                e.target.value = '';
                if (f) void handleUploadArchive(f);
              }}
            />
            <button
              type="button"
              data-testid="app-plugins-upload-btn"
              disabled={uploading}
              onClick={() => fileInputRef.current?.click()}
              className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-ui-xs font-medium text-foreground hover:bg-hover disabled:opacity-60"
            >
              <Upload className="size-3.5" />
              <span>{formatMsg(locale, uploading ? 'appPlugins.uploading' : 'appPlugins.uploadArchiveBtn')}</span>
            </button>
          </div>
          {installError && (
            <div className="flex items-center gap-1.5 text-destructive">
              <AlertCircle className="size-3.5 shrink-0" />
              <span>{installError}</span>
            </div>
          )}
        </div>
      </SettingsGroupCard>

      {appPlugins.length === 0 ? (
        <SettingsGroupCard>
          <div className="p-5 text-center text-ui-xs text-foreground-subtlest">
            {formatMsg(locale, 'appPlugins.empty')}
          </div>
        </SettingsGroupCard>
      ) : (
        appPlugins.map((p) => {
          const schema = p.manifest?.settings_schema || [];
          const actions = p.manifest?.actions || [];
          const cfg = draftConfig[p.id] || p.config || {};
          const secs = draftSecrets[p.id] || {};
          const fb = feedbackById[p.id];
          const hasUi = Boolean(p.manifest?.ui?.entry);
          const hasRail = Boolean(p.manifest?.ui?.slots?.includes('rail'));

          return (
            <SettingsGroupCard key={p.id}>
              <div data-testid={`app-plugin-card-${p.id}`} className="divide-y divide-border/70">
                <div className="flex flex-wrap items-center justify-between gap-2 p-4">
                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <Puzzle className="size-4 text-brand-blue" />
                      <span className="text-ui-sm font-semibold text-foreground">{p.name}</span>
                      <span className="rounded bg-surface px-1.5 py-0.5 font-mono text-[10px] text-foreground-subtle">
                        v{p.version}
                      </span>
                      <span className="rounded bg-surface px-1.5 py-0.5 text-[10px] text-foreground-subtle">
                        {formatMsg(locale, hasUi ? 'appPlugins.badgeUi' : 'appPlugins.badgeHeadless')}
                      </span>
                      <span className="rounded bg-surface px-1.5 py-0.5 text-[10px] text-foreground-subtlest">
                        {formatMsg(locale, p.source_kind === 'archive' ? 'appPlugins.badgeArchive' : 'appPlugins.badgeDevDir')}
                      </span>
                      {(p.manifest?.provides || []).map((cap) => (
                        <span
                          key={cap}
                          className="rounded border border-border/70 px-1.5 py-0.5 font-mono text-[10px] text-foreground-subtle"
                        >
                          {cap}
                        </span>
                      ))}
                    </div>
                    {p.description && <p className="text-ui-xs text-foreground-subtle">{p.description}</p>}
                    {(p.manifest?.permissions || []).length > 0 && (
                      <div className="text-[11px] text-foreground-subtlest">
                        {formatMsg(locale, 'appPlugins.permissionsLabel', {
                          perms: (p.manifest?.permissions || []).join(', '),
                        })}
                      </div>
                    )}
                  </div>

                  <div className="flex shrink-0 items-center gap-2">
                    {hasUi && p.enabled && (
                      <button
                        type="button"
                        data-testid={`app-plugin-open-${p.id}`}
                        onClick={() => (hasRail ? openPluginView(p.id) : openPluginRightTab(p.id))}
                        className="inline-flex h-7 items-center rounded-lg border border-border bg-card px-2.5 text-ui-xs font-medium text-foreground hover:bg-hover"
                      >
                        {formatMsg(locale, 'appPlugins.openUi')}
                      </button>
                    )}
                    <Toggle
                      testId={`app-plugin-toggle-${p.id}`}
                      checked={p.enabled}
                      onChange={(checked) => void handleSavePlugin(p, checked)}
                      label={formatMsg(locale, 'appPlugins.enabled')}
                    />
                    <button
                      type="button"
                      data-testid={`app-plugin-uninstall-${p.id}`}
                      title={formatMsg(locale, 'appPlugins.uninstall')}
                      onClick={() => void handleUninstall(p.id)}
                      className="flex size-7 items-center justify-center rounded-lg text-foreground-subtlest hover:bg-destructive/10 hover:text-destructive"
                    >
                      <Trash2 className="size-3.5" />
                    </button>
                  </div>
                </div>

                {(schema.length > 0 || actions.length > 0) && (
                  <div className="space-y-3 p-4 text-ui-xs">
                    {schema.length > 0 && (
                      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                        {schema.map((field) => {
                          const testId = `app-plugin-field-${p.id}-${field.key}`;
                          if (field.type === 'boolean') {
                            const boolVal = Boolean(cfg[field.key] ?? field.default);
                            return (
                              <div key={field.key} className="flex items-center justify-between rounded-lg border border-border/70 px-3 py-2 sm:col-span-2">
                                <div>
                                  <div className="font-medium text-foreground">{field.label}</div>
                                  {field.description && <div className="text-[11px] text-foreground-subtlest">{field.description}</div>}
                                </div>
                                <Toggle
                                  testId={testId}
                                  checked={boolVal}
                                  onChange={(checked) => updateFieldVal(p.id, field, checked)}
                                  label={field.label}
                                />
                              </div>
                            );
                          }

                          if (field.type === 'multiselect' && Array.isArray(field.options)) {
                            const selected = Array.isArray(cfg[field.key])
                              ? (cfg[field.key] as string[])
                              : Array.isArray(field.default)
                                ? (field.default as string[])
                                : [];
                            return (
                              <div key={field.key} className="space-y-1.5 sm:col-span-2">
                                <div className="font-medium text-foreground-subtle">{field.label}</div>
                                <div className="flex flex-wrap gap-3">
                                  {field.options.map((opt) => {
                                    const checked = selected.includes(opt.value);
                                    return (
                                      <label key={opt.value} className="inline-flex cursor-pointer items-center gap-1.5 text-ui-xs">
                                        <input
                                          type="checkbox"
                                          checked={checked}
                                          onChange={() => {
                                            const next = checked
                                              ? selected.filter((v) => v !== opt.value)
                                              : [...selected, opt.value];
                                            updateFieldVal(p.id, field, next);
                                          }}
                                        />
                                        <span>{opt.label}</span>
                                      </label>
                                    );
                                  })}
                                </div>
                              </div>
                            );
                          }

                          if (field.type === 'select' && Array.isArray(field.options)) {
                            const selVal = String(cfg[field.key] ?? field.default ?? '');
                            return (
                              <div key={field.key}>
                                <label className="mb-1 block font-medium text-foreground-subtle">{field.label}</label>
                                <select
                                  data-testid={testId}
                                  value={selVal}
                                  onChange={(e) => updateFieldVal(p.id, field, e.target.value)}
                                  className="h-8 w-full rounded-lg border border-border bg-background px-2.5 text-ui-xs text-foreground focus:outline-none"
                                >
                                  {field.options.map((opt) => (
                                    <option key={opt.value} value={opt.value}>
                                      {opt.label}
                                    </option>
                                  ))}
                                </select>
                              </div>
                            );
                          }

                          const isSecret = field.type === 'password';
                          const rawVal = isSecret
                            ? secs[field.key] || ''
                            : cfg[field.key] !== undefined
                              ? String(cfg[field.key])
                              : field.default !== undefined
                                ? String(field.default)
                                : '';
                          const secretSet = isSecret && Boolean(p.has_secrets?.[field.key]);

                          return (
                            <div key={field.key}>
                              <label className="mb-1 block font-medium text-foreground-subtle">{field.label}</label>
                              <input
                                type={isSecret ? 'password' : field.type === 'number' ? 'number' : 'text'}
                                data-testid={testId}
                                value={rawVal}
                                onChange={(e) =>
                                  updateFieldVal(
                                    p.id,
                                    field,
                                    field.type === 'number' ? Number(e.target.value) || 0 : e.target.value,
                                  )
                                }
                                placeholder={
                                  secretSet
                                    ? formatMsg(locale, 'appPlugins.secretSetPlaceholder')
                                    : field.placeholder || ''
                                }
                                className="h-8 w-full rounded-lg border border-border bg-background px-2.5 text-ui-xs text-foreground focus:outline-none"
                              />
                              {field.description && (
                                <div className="mt-0.5 text-[11px] text-foreground-subtlest">{field.description}</div>
                              )}
                            </div>
                          );
                        })}
                      </div>
                    )}

                    <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
                      <div className="space-y-0.5 text-[11px]">
                        {fb && (
                          <div
                            data-testid={`app-plugin-feedback-${p.id}`}
                            className={`flex items-center gap-1 ${fb.ok ? 'text-success-surface-fg' : 'text-destructive'}`}
                          >
                            {fb.ok ? <Check className="size-3" /> : <AlertCircle className="size-3" />}
                            <span>{fb.text}</span>
                          </div>
                        )}
                        {p.last_run_at > 0 && (
                          <div className="text-foreground-subtlest">
                            {formatMsg(locale, 'appPlugins.lastRun', {
                              time: formatRelativeTimeShort(p.last_run_at, locale),
                            })}
                          </div>
                        )}
                        {p.last_error && (
                          <div className="text-destructive">
                            {formatMsg(locale, 'appPlugins.lastError', { error: p.last_error })}
                          </div>
                        )}
                      </div>

                      <div className="flex flex-wrap items-center gap-2">
                        {actions.map((act) => {
                          const busy = invokingKey === `${p.id}:${act.id}`;
                          return (
                            <button
                              key={act.id}
                              type="button"
                              data-testid={`app-plugin-action-${p.id}-${act.id}`}
                              disabled={Boolean(invokingKey) || savingId === p.id}
                              onClick={() => void handleInvokeAction(p, act.id, act.label)}
                              className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-ui-xs font-medium text-foreground hover:bg-hover disabled:opacity-60"
                            >
                              <Play className="size-3" />
                              <span>{act.label}</span>
                              {busy && <span>…</span>}
                            </button>
                          );
                        })}

                        {schema.length > 0 && (
                          <button
                            type="button"
                            data-testid={`app-plugin-save-${p.id}`}
                            disabled={savingId === p.id || Boolean(invokingKey)}
                            onClick={() => void handleSavePlugin(p)}
                            className="inline-flex h-8 items-center rounded-lg bg-brand-blue px-3 text-ui-xs font-medium text-white disabled:opacity-60"
                          >
                            {formatMsg(locale, savingId === p.id ? 'appPlugins.saving' : 'appPlugins.saveConfig')}
                          </button>
                        )}
                      </div>
                    </div>
                  </div>
                )}
              </div>
            </SettingsGroupCard>
          );
        })
      )}
    </div>
  );
}
