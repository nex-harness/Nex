import {
  AlertCircle,
  Check,
  Copy,
  FolderOpen,
  KeyRound,
  Link2,
  MessageSquare,
  Plus,
  RefreshCw,
  Settings,
  Trash2,
  Unlink,
  Wifi,
  X,
} from 'lucide-react';
import { useCallback, useEffect, useState } from 'react';
import { apiFetch } from '../core/protocol';
import { useNexStore } from '../core/store';
import type {
  AppPluginSettingField,
  ChannelBindCodeResult,
  ChannelBindingRecord,
  ChannelDriverInfo,
  ChannelInstancePolicy,
  ChannelInstanceView,
  ChannelProbeResult,
} from '../core/types';
import { formatMsg, type MessageKey } from '../i18n/messages';
import { DirectoryBrowserModal } from './DirectoryBrowserModal';
import {
  SectionHeading,
  SettingsGroupCard,
  Toggle,
  settingsInputClass,
  settingsMonoInputClass,
  settingsSelectClass,
} from './SettingsPage';

function statusBadgeMeta(status: string): { key: MessageKey; cls: string } {
  switch (status) {
    case 'polling':
      return { key: 'channels.statusPolling', cls: 'bg-emerald-500/15 text-emerald-500 border-emerald-500/30' };
    case 'connected':
      return { key: 'channels.statusConnected', cls: 'bg-emerald-500/15 text-emerald-500 border-emerald-500/30' };
    case 'webhook':
      return { key: 'channels.statusWebhook', cls: 'bg-sky-500/15 text-sky-500 border-sky-500/30' };
    case 'disabled':
      return { key: 'channels.statusDisabled', cls: 'bg-muted text-foreground-subtle border-border' };
    case 'error':
      return { key: 'channels.statusError', cls: 'bg-destructive/15 text-destructive border-destructive/30' };
    default:
      return { key: 'channels.statusIdle', cls: 'bg-muted text-foreground-subtle border-border' };
  }
}

export function SettingsChannelsSection({ onFlash }: { onFlash: (msg: string) => void }) {
  const { locale, runners, providers, models, sessions, recentWorkspaces, openSettings, activeServerUrl } = useNexStore();

  const [drivers, setDrivers] = useState<ChannelDriverInfo[]>([]);
  const [instances, setInstances] = useState<ChannelInstanceView[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState('');

  // Active modals / panels
  const [modalOpen, setModalOpen] = useState(false);
  const [editingInstance, setEditingInstance] = useState<ChannelInstanceView | null>(null);
  const [formDriverId, setFormDriverId] = useState('');
  const [formName, setFormName] = useState('');
  const [formConfig, setFormConfig] = useState<Record<string, unknown>>({});
  const [formSecrets, setFormSecrets] = useState<Record<string, string>>({});
  const [formMaxMode, setFormMaxMode] = useState('interactive');
  const [formReplyMode, setFormReplyMode] = useState('standard');
  const [formDefaultRunner, setFormDefaultRunner] = useState('');
  const [formDefaultWorkspace, setFormDefaultWorkspace] = useState('');
  const [formDefaultProvider, setFormDefaultProvider] = useState('');
  const [formDefaultModel, setFormDefaultModel] = useState('');
  const [formDefaultThinking, setFormDefaultThinking] = useState('off');
  const [formRunnerScope, setFormRunnerScope] = useState<'all' | 'specific'>('all');
  const [formAllowedRunners, setFormAllowedRunners] = useState<string[]>([]);
  const [formAllowGroups, setFormAllowGroups] = useState(false);
  const [dirBrowserOpen, setDirBrowserOpen] = useState(false);
  const [saving, setSaving] = useState(false);

  const [testingId, setTestingId] = useState<string | null>(null);
  const [bindCode, setBindCode] = useState<ChannelBindCodeResult | null>(null);
  const [expandedBindingsId, setExpandedBindingsId] = useState<string | null>(null);
  const [bindingsByInstance, setBindingsByInstance] = useState<Record<string, ChannelBindingRecord[]>>({});

  const loadAll = useCallback(async () => {
    setLoading(true);
    setLoadError('');
    try {
      const [drvList, instList] = await Promise.all([
        apiFetch<ChannelDriverInfo[]>('/api/v1/channels/drivers'),
        apiFetch<ChannelInstanceView[]>('/api/v1/channels'),
      ]);
      setDrivers(Array.isArray(drvList) ? drvList : []);
      setInstances(Array.isArray(instList) ? instList : []);
    } catch (err) {
      setLoadError(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const enabledDrivers = drivers.filter((d) => d.enabled);
  const selectedDriver = drivers.find((d) => d.id === formDriverId) || null;

  const openCreateModal = (presetDriverId?: string) => {
    const drv =
      enabledDrivers.find((d) => d.id === presetDriverId) ||
      enabledDrivers[0] ||
      drivers[0] ||
      null;
    setEditingInstance(null);
    setFormDriverId(drv?.id || '');
    setFormName(drv ? drv.name : '');
    const defaults: Record<string, unknown> = {};
    if (drv?.channel?.transports && drv.channel.transports.length > 0) {
      defaults.transport = drv.channel.transports[0];
    }
    for (const f of drv?.settings_schema || []) {
      if (f.type !== 'password' && f.default !== undefined) {
        defaults[f.key] = f.default;
      }
    }
    setFormConfig(defaults);
    setFormSecrets({});
    setFormMaxMode('interactive');
    setFormReplyMode(drv?.channel?.capabilities?.edit_message ? 'streaming' : 'standard');
    setFormDefaultRunner('');
    setFormDefaultWorkspace('');
    setFormDefaultProvider('');
    setFormDefaultModel('');
    setFormDefaultThinking('off');
    setFormRunnerScope('all');
    setFormAllowedRunners([]);
    setFormAllowGroups(false);
    setModalOpen(true);
  };

  const openEditModal = (inst: ChannelInstanceView) => {
    setEditingInstance(inst);
    setFormDriverId(inst.plugin_id);
    setFormName(inst.name);
    setFormConfig({ ...(inst.config || {}) });
    setFormSecrets({});
    setFormMaxMode(inst.policy?.max_permission_mode || 'interactive');
    setFormReplyMode(inst.policy?.reply_mode || 'standard');
    setFormDefaultRunner(inst.policy?.default_runner_id || '');
    setFormDefaultWorkspace(inst.policy?.default_workspace_path || '');
    setFormDefaultProvider(inst.policy?.default_provider_id || '');
    setFormDefaultModel(inst.policy?.default_model_id || '');
    setFormDefaultThinking(inst.policy?.default_thinking_effort || 'off');
    const allowed = inst.policy?.allowed_runners || ['*'];
    if (allowed.length === 0 || allowed.includes('*')) {
      setFormRunnerScope('all');
      setFormAllowedRunners([]);
    } else {
      setFormRunnerScope('specific');
      setFormAllowedRunners(allowed);
    }
    setFormAllowGroups(Boolean(inst.policy?.allow_group_threads));
    setModalOpen(true);
  };

  const handleDriverChange = (nextDriverId: string) => {
    setFormDriverId(nextDriverId);
    const drv = drivers.find((d) => d.id === nextDriverId);
    if (drv && !editingInstance) {
      setFormName(drv.name);
      const defaults: Record<string, unknown> = {};
      if (drv.channel?.transports && drv.channel.transports.length > 0) {
        defaults.transport = drv.channel.transports[0];
      }
      for (const f of drv.settings_schema || []) {
        if (f.type !== 'password' && f.default !== undefined) {
          defaults[f.key] = f.default;
        }
      }
      setFormConfig(defaults);
      setFormSecrets({});
    }
  };

  const handleSave = async () => {
    if (!formDriverId) return;
    setSaving(true);
    try {
      const policy: ChannelInstancePolicy = {
        allowed_runners:
          formRunnerScope === 'specific' && formAllowedRunners.length > 0
            ? formAllowedRunners
            : ['*'],
        allowed_workspaces: ['*'],
        max_permission_mode: formMaxMode,
        default_permission_mode: formMaxMode === 'read_only' ? 'read_only' : 'interactive',
        default_runner_id: formDefaultRunner,
        default_workspace_path: formDefaultWorkspace.trim(),
        default_provider_id: formDefaultProvider,
        default_model_id: formDefaultProvider ? formDefaultModel : '',
        default_thinking_effort: formDefaultThinking || 'off',
        reply_mode: formReplyMode,
        allow_group_threads: formAllowGroups,
      };
      const cleanSecrets: Record<string, string> = {};
      for (const [k, v] of Object.entries(formSecrets)) {
        if (v.trim() !== '') {
          cleanSecrets[k] = v.trim();
        }
      }
      if (editingInstance) {
        await apiFetch<ChannelInstanceView>(`/api/v1/channels/${encodeURIComponent(editingInstance.id)}`, {
          method: 'PUT',
          body: JSON.stringify({
            name: formName.trim() || editingInstance.name,
            config: formConfig,
            secrets: Object.keys(cleanSecrets).length > 0 ? cleanSecrets : undefined,
            policy,
          }),
        });
        onFlash(formatMsg(locale, 'channels.updateSuccess', { name: formName.trim() || editingInstance.name }));
      } else {
        await apiFetch<ChannelInstanceView>('/api/v1/channels', {
          method: 'POST',
          body: JSON.stringify({
            plugin_id: formDriverId,
            name: formName.trim() || selectedDriver?.name || formDriverId,
            enabled: true,
            config: formConfig,
            secrets: cleanSecrets,
            policy,
          }),
        });
        onFlash(formatMsg(locale, 'channels.createSuccess', { name: formName.trim() || selectedDriver?.name || formDriverId }));
      }
      setModalOpen(false);
      await loadAll();
    } catch (err) {
      onFlash(err instanceof Error ? err.message : String(err));
    } finally {
      setSaving(false);
    }
  };

  const handleToggleEnabled = async (inst: ChannelInstanceView, next: boolean) => {
    try {
      await apiFetch<ChannelInstanceView>(`/api/v1/channels/${encodeURIComponent(inst.id)}`, {
        method: 'PUT',
        body: JSON.stringify({ enabled: next }),
      });
      await loadAll();
    } catch (err) {
      onFlash(err instanceof Error ? err.message : String(err));
    }
  };

  const handleDelete = async (inst: ChannelInstanceView) => {
    const ok = window.confirm(formatMsg(locale, 'channels.deleteConfirm', { name: inst.name }));
    if (!ok) return;
    try {
      await apiFetch(`/api/v1/channels/${encodeURIComponent(inst.id)}`, { method: 'DELETE' });
      onFlash(formatMsg(locale, 'channels.deleteSuccess'));
      if (bindCode?.instance_id === inst.id) setBindCode(null);
      await loadAll();
    } catch (err) {
      onFlash(err instanceof Error ? err.message : String(err));
    }
  };

  const handleTest = async (inst: ChannelInstanceView) => {
    setTestingId(inst.id);
    try {
      const res = await apiFetch<ChannelProbeResult>(`/api/v1/channels/${encodeURIComponent(inst.id)}/test`, {
        method: 'POST',
      });
      if (res.ok) {
        onFlash(formatMsg(locale, 'channels.testOk', { name: res.bot_name || res.username || inst.name }));
      } else {
        onFlash(formatMsg(locale, 'channels.testFail', { error: res.message || 'unknown' }));
      }
    } catch (err) {
      onFlash(formatMsg(locale, 'channels.testFail', { error: err instanceof Error ? err.message : String(err) }));
    } finally {
      setTestingId(null);
    }
  };

  const handleCreateBindCode = async (inst: ChannelInstanceView) => {
    try {
      const res = await apiFetch<ChannelBindCodeResult>(`/api/v1/channels/${encodeURIComponent(inst.id)}/bind-code`, {
        method: 'POST',
      });
      setBindCode(res);
    } catch (err) {
      onFlash(err instanceof Error ? err.message : String(err));
    }
  };

  const loadBindings = async (instanceId: string) => {
    try {
      const list = await apiFetch<ChannelBindingRecord[]>(`/api/v1/channels/${encodeURIComponent(instanceId)}/bindings`);
      setBindingsByInstance((prev) => ({ ...prev, [instanceId]: Array.isArray(list) ? list : [] }));
    } catch (err) {
      onFlash(err instanceof Error ? err.message : String(err));
    }
  };

  const handleToggleBindings = async (instanceId: string) => {
    if (expandedBindingsId === instanceId) {
      setExpandedBindingsId(null);
      return;
    }
    setExpandedBindingsId(instanceId);
    await loadBindings(instanceId);
  };

  const handleUnbind = async (instanceId: string, bindingId: string) => {
    try {
      await apiFetch(`/api/v1/channels/${encodeURIComponent(instanceId)}/bindings/${encodeURIComponent(bindingId)}`, {
        method: 'DELETE',
      });
      onFlash(formatMsg(locale, 'channels.unbindSuccess'));
      await Promise.all([loadBindings(instanceId), loadAll()]);
    } catch (err) {
      onFlash(err instanceof Error ? err.message : String(err));
    }
  };

  const copyText = (text: string, flashMessage: string) => {
    if (typeof navigator !== 'undefined' && navigator.clipboard) {
      void navigator.clipboard.writeText(text);
    }
    onFlash(flashMessage);
  };

  const buildWebhookURL = (instanceId: string) => {
    const base = (activeServerUrl || (typeof window !== 'undefined' ? window.location.origin : '')).replace(/\/+$/, '');
    return `${base}/api/v1/channels/webhook/${encodeURIComponent(instanceId)}`;
  };

  const enabledProviders = providers.filter((p) => p.enabled !== false);
  const providerModels = formDefaultProvider
    ? models.filter((m) => m.provider_id === formDefaultProvider)
    : [];
  const selectedRunnerRecord = runners.find((r) => r.id === formDefaultRunner) || null;
  const workspaceSuggestions = Array.from(
    new Set(
      [
        selectedRunnerRecord?.workspace_default || '',
        ...recentWorkspaces
          .filter((w) => !formDefaultRunner || w.runnerId === formDefaultRunner)
          .map((w) => w.path || ''),
        ...sessions
          .filter((s) => !formDefaultRunner || s.runner_id === formDefaultRunner)
          .map((s) => s.workspace_path || ''),
      ].filter((w) => w.trim() !== ''),
    ),
  ).slice(0, 6);

  const handleDefaultProviderChange = (nextProviderId: string) => {
    setFormDefaultProvider(nextProviderId);
    if (!nextProviderId) {
      setFormDefaultModel('');
      return;
    }
    const matching = models.filter((m) => m.provider_id === nextProviderId);
    if (matching.length > 0 && !matching.some((m) => m.id === formDefaultModel)) {
      setFormDefaultModel(matching[0].id);
    } else if (matching.length === 0) {
      setFormDefaultModel('');
    }
  };

  const renderSchemaField = (field: AppPluginSettingField) => {
    if (field.type === 'password') {
      const hasSaved = Boolean(editingInstance?.has_secrets?.[field.key]);
      return (
        <div key={field.key} className="space-y-1">
          <label className="text-ui-sm font-medium text-foreground">
            {field.label}
            {field.required && !hasSaved ? <span className="ml-1 text-destructive">*</span> : null}
          </label>
          <input
            type="password"
            className={settingsMonoInputClass}
            value={formSecrets[field.key] || ''}
            onChange={(e) => setFormSecrets((prev) => ({ ...prev, [field.key]: e.target.value }))}
            placeholder={
              hasSaved
                ? formatMsg(locale, 'channels.secretSavedPlaceholder')
                : field.placeholder || ''
            }
          />
          {field.description ? (
            <p className="text-ui-xs text-foreground-subtle">{field.description}</p>
          ) : null}
        </div>
      );
    }
    if (field.type === 'boolean') {
      const checked = Boolean(formConfig[field.key]);
      return (
        <div key={field.key} className="flex items-center justify-between gap-3 py-1">
          <div>
            <div className="text-ui-sm font-medium text-foreground">{field.label}</div>
            {field.description ? (
              <p className="text-ui-xs text-foreground-subtle">{field.description}</p>
            ) : null}
          </div>
          <Toggle
            checked={checked}
            onChange={(v) => setFormConfig((prev) => ({ ...prev, [field.key]: v }))}
            label={field.label}
          />
        </div>
      );
    }
    if (field.type === 'select' && Array.isArray(field.options)) {
      return (
        <div key={field.key} className="space-y-1">
          <label className="text-ui-sm font-medium text-foreground">{field.label}</label>
          <select
            className={settingsSelectClass}
            value={String(formConfig[field.key] ?? field.default ?? '')}
            onChange={(e) => setFormConfig((prev) => ({ ...prev, [field.key]: e.target.value }))}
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
    return (
      <div key={field.key} className="space-y-1">
        <label className="text-ui-sm font-medium text-foreground">{field.label}</label>
        <input
          type={field.type === 'number' ? 'number' : 'text'}
          className={settingsInputClass}
          value={String(formConfig[field.key] ?? '')}
          onChange={(e) =>
            setFormConfig((prev) => ({
              ...prev,
              [field.key]: field.type === 'number' ? Number(e.target.value) : e.target.value,
            }))
          }
          placeholder={field.placeholder || ''}
        />
        {field.description ? (
          <p className="text-ui-xs text-foreground-subtle">{field.description}</p>
        ) : null}
      </div>
    );
  };

  return (
    <div className="space-y-6" data-testid="settings-channels-section">
      {loadError ? (
        <div className="flex items-center gap-2 rounded-xl border border-destructive/30 bg-destructive/10 px-4 py-3 text-ui-sm text-destructive">
          <AlertCircle className="size-4 shrink-0" />
          <span>{formatMsg(locale, 'channels.loadError', { error: loadError })}</span>
        </div>
      ) : null}

      {/* Installed Drivers */}
      <div className="space-y-3">
        <div className="flex items-center justify-between gap-2">
          <SectionHeading title={formatMsg(locale, 'channels.driversHeading')} />
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() => void loadAll()}
              className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-ui-xs font-medium text-foreground hover:bg-muted"
            >
              <RefreshCw className={`size-3.5 ${loading ? 'animate-spin' : ''}`} />
            </button>
            <button
              type="button"
              onClick={() => openSettings('plugins')}
              className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-ui-xs font-medium text-foreground hover:bg-muted"
            >
              {formatMsg(locale, 'channels.openPluginsBtn')}
            </button>
          </div>
        </div>

        {drivers.length === 0 ? (
          <SettingsGroupCard>
            <div className="flex flex-col items-start justify-between gap-3 px-5 py-5 sm:flex-row sm:items-center">
              <p className="text-ui-sm text-foreground-subtle">
                {formatMsg(locale, 'channels.noDrivers')}
              </p>
              <button
                type="button"
                onClick={() => openSettings('plugins')}
                className="inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg bg-primary px-3 text-ui-xs font-medium text-primary-foreground"
              >
                {formatMsg(locale, 'channels.openPluginsBtn')}
              </button>
            </div>
          </SettingsGroupCard>
        ) : (
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            {drivers.map((drv) => (
              <div
                key={drv.id}
                className="flex items-center justify-between gap-3 rounded-xl border border-border bg-card px-4 py-3"
              >
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <MessageSquare className="size-4 text-primary shrink-0" />
                    <span className="truncate text-ui-base font-medium text-foreground">{drv.name}</span>
                    <span className="rounded bg-muted px-1.5 py-0.5 text-[11px] font-mono text-foreground-subtle">
                      v{drv.version}
                    </span>
                  </div>
                  {drv.description ? (
                    <p className="mt-1 line-clamp-1 text-ui-xs text-foreground-subtle">{drv.description}</p>
                  ) : null}
                  {drv.channel?.transports && drv.channel.transports.length > 0 ? (
                    <div className="mt-1.5 flex flex-wrap gap-1">
                      {drv.channel.transports.map((tr) => (
                        <span
                          key={tr}
                          className="rounded-md border border-border bg-background px-1.5 py-0.5 text-[10px] font-mono text-foreground-subtle"
                        >
                          {tr}
                        </span>
                      ))}
                    </div>
                  ) : null}
                </div>
                <button
                  type="button"
                  disabled={!drv.enabled}
                  onClick={() => openCreateModal(drv.id)}
                  className="inline-flex h-8 shrink-0 items-center gap-1 rounded-lg border border-border bg-background px-2.5 text-ui-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
                >
                  <Plus className="size-3.5" />
                  {formatMsg(locale, 'channels.addBotBtn')}
                </button>
              </div>
            ))}
          </div>
        )}
      </div>

      {/* Configured Bot Instances */}
      <div className="space-y-3">
        <div className="flex items-center justify-between gap-2">
          <SectionHeading title={formatMsg(locale, 'channels.botsHeading')} />
          <button
            type="button"
            data-testid="channels-add-bot-btn"
            disabled={enabledDrivers.length === 0}
            onClick={() => openCreateModal()}
            className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-primary px-3 text-ui-xs font-medium text-primary-foreground disabled:opacity-50"
          >
            <Plus className="size-3.5" />
            {formatMsg(locale, 'channels.addBotBtn')}
          </button>
        </div>

        {instances.length === 0 ? (
          <SettingsGroupCard>
            <div className="px-5 py-6 text-ui-sm text-foreground-subtle">
              {formatMsg(locale, 'channels.emptyBots')}
            </div>
          </SettingsGroupCard>
        ) : (
          <SettingsGroupCard>
            {instances.map((inst) => {
              const badge = statusBadgeMeta(inst.live_status || inst.last_status || (inst.enabled ? 'idle' : 'disabled'));
              const supportsWebhook = (inst.transports || []).includes('webhook');
              const activeBind = bindCode?.instance_id === inst.id ? bindCode : null;
              const isExpanded = expandedBindingsId === inst.id;
              const bindings = bindingsByInstance[inst.id] || [];

              return (
                <div key={inst.id} className="space-y-3 px-5 py-4" data-testid={`channel-instance-${inst.id}`}>
                  <div className="flex flex-wrap items-center justify-between gap-3">
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-ui-base font-semibold text-foreground">{inst.name}</span>
                        <span className="rounded-md bg-muted px-2 py-0.5 text-[11px] text-foreground-subtle">
                          {inst.driver_name || inst.plugin_id}
                        </span>
                        <span className={`rounded-full border px-2 py-0.5 text-[11px] font-medium ${badge.cls}`}>
                          {formatMsg(locale, badge.key)}
                        </span>
                      </div>
                      {inst.live_error || inst.last_error ? (
                        <p className="mt-1 text-ui-xs text-destructive">
                          {inst.live_error || inst.last_error}
                        </p>
                      ) : null}
                      {(inst.policy?.default_workspace_path ||
                        inst.policy?.default_model_id ||
                        (inst.policy?.default_thinking_effort && inst.policy.default_thinking_effort !== 'off')) ? (
                        <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-[11px] text-foreground-subtle">
                          {inst.policy?.default_workspace_path ? (
                            <span className="rounded bg-muted px-1.5 py-0.5 font-mono">
                              {inst.policy.default_workspace_path}
                            </span>
                          ) : null}
                          {inst.policy?.default_model_id ? (
                            <span className="rounded bg-muted px-1.5 py-0.5 font-mono">
                              {inst.policy.default_provider_id
                                ? `${inst.policy.default_provider_id}/${inst.policy.default_model_id}`
                                : inst.policy.default_model_id}
                            </span>
                          ) : null}
                          {inst.policy?.default_thinking_effort && inst.policy.default_thinking_effort !== 'off' ? (
                            <span className="rounded bg-muted px-1.5 py-0.5 font-mono">
                              think:{inst.policy.default_thinking_effort}
                            </span>
                          ) : null}
                        </div>
                      ) : null}
                    </div>

                    <div className="flex flex-wrap items-center gap-2">
                      <Toggle
                        checked={inst.enabled}
                        onChange={(v) => void handleToggleEnabled(inst, v)}
                        label={inst.name}
                      />
                      <button
                        type="button"
                        disabled={testingId === inst.id}
                        onClick={() => void handleTest(inst)}
                        className="inline-flex h-8 items-center gap-1 rounded-lg border border-border bg-background px-2.5 text-ui-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
                      >
                        <Wifi className="size-3.5" />
                        {testingId === inst.id
                          ? formatMsg(locale, 'channels.testingBtn')
                          : formatMsg(locale, 'channels.testBtn')}
                      </button>
                      <button
                        type="button"
                        onClick={() => void handleCreateBindCode(inst)}
                        className="inline-flex h-8 items-center gap-1 rounded-lg border border-border bg-background px-2.5 text-ui-xs font-medium text-foreground hover:bg-muted"
                      >
                        <KeyRound className="size-3.5" />
                        {formatMsg(locale, 'channels.bindBtn')}
                      </button>
                      <button
                        type="button"
                        onClick={() => void handleToggleBindings(inst.id)}
                        className="inline-flex h-8 items-center gap-1 rounded-lg border border-border bg-background px-2.5 text-ui-xs font-medium text-foreground hover:bg-muted"
                      >
                        <Link2 className="size-3.5" />
                        {formatMsg(locale, 'channels.bindingsBtn', { count: String(inst.binding_count) })}
                      </button>
                      <button
                        type="button"
                        onClick={() => openEditModal(inst)}
                        className="inline-flex h-8 items-center gap-1 rounded-lg border border-border bg-background px-2.5 text-ui-xs font-medium text-foreground hover:bg-muted"
                      >
                        <Settings className="size-3.5" />
                        {formatMsg(locale, 'channels.editBtn')}
                      </button>
                      <button
                        type="button"
                        onClick={() => void handleDelete(inst)}
                        className="inline-flex h-8 items-center gap-1 rounded-lg border border-border bg-background px-2.5 text-ui-xs font-medium text-destructive hover:bg-destructive/10"
                      >
                        <Trash2 className="size-3.5" />
                      </button>
                    </div>
                  </div>

                  {activeBind ? (
                    <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-primary/30 bg-primary/5 px-3.5 py-2.5 text-ui-xs">
                      <span className="text-foreground">
                        {formatMsg(locale, 'channels.bindCodeHint', { code: activeBind.code })}
                      </span>
                      <button
                        type="button"
                        onClick={() =>
                          copyText(
                            `/bind ${activeBind.code}`,
                            formatMsg(locale, 'channels.bindCodeCopied', { code: activeBind.code }),
                          )
                        }
                        className="inline-flex h-7 items-center gap-1 rounded-md border border-border bg-background px-2 text-ui-xs font-medium text-foreground hover:bg-muted"
                      >
                        <Copy className="size-3" />
                        {formatMsg(locale, 'channels.copyBtn')}
                      </button>
                    </div>
                  ) : null}

                  {supportsWebhook ? (
                    <div className="flex flex-wrap items-center gap-2 text-ui-xs text-foreground-subtle">
                      <span className="font-medium">{formatMsg(locale, 'channels.webhookUrlLabel')}:</span>
                      <code className="rounded bg-muted px-2 py-0.5 font-mono text-[11px] text-foreground">
                        {buildWebhookURL(inst.id)}
                      </code>
                      <button
                        type="button"
                        onClick={() =>
                          copyText(buildWebhookURL(inst.id), formatMsg(locale, 'channels.webhookUrlCopied'))
                        }
                        className="inline-flex items-center gap-1 text-primary hover:underline"
                      >
                        <Copy className="size-3" />
                        {formatMsg(locale, 'channels.copyBtn')}
                      </button>
                    </div>
                  ) : null}

                  {isExpanded ? (
                    <div className="rounded-xl border border-border bg-background p-3 space-y-2">
                      {bindings.length === 0 ? (
                        <p className="text-ui-xs text-foreground-subtle">
                          {formatMsg(locale, 'channels.bindingsEmpty')}
                        </p>
                      ) : (
                        bindings.map((b) => (
                          <div
                            key={b.id}
                            className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-card px-3 py-2 text-ui-xs"
                          >
                            <div className="min-w-0">
                              <div className="font-medium text-foreground">
                                {b.display_name || b.provider_user_id}{' '}
                                <span className="font-mono text-[11px] text-foreground-subtle">
                                  ({b.chat_key})
                                </span>
                              </div>
                              <div className="mt-0.5 text-foreground-subtle">
                                {b.active_session_id
                                  ? formatMsg(locale, 'channels.activeSession', { session: b.active_session_id })
                                  : formatMsg(locale, 'channels.noActiveSession')}
                              </div>
                            </div>
                            <button
                              type="button"
                              onClick={() => void handleUnbind(inst.id, b.id)}
                              className="inline-flex h-7 items-center gap-1 rounded-md border border-border bg-background px-2 text-ui-xs text-destructive hover:bg-destructive/10"
                            >
                              <Unlink className="size-3" />
                              {formatMsg(locale, 'channels.unbindBtn')}
                            </button>
                          </div>
                        ))
                      )}
                    </div>
                  ) : null}
                </div>
              );
            })}
          </SettingsGroupCard>
        )}
      </div>

      {/* Create / Edit Bot Modal */}
      {modalOpen ? (
        <div
          className="fixed inset-0 z-40 flex items-center justify-center bg-black/50 p-4"
          onMouseDown={(e) => {
            if (e.target === e.currentTarget) setModalOpen(false);
          }}
        >
          <div className="flex max-h-[88vh] w-full max-w-3xl flex-col overflow-hidden rounded-2xl border border-border bg-card shadow-2xl">
            <div className="flex items-center justify-between border-b border-border px-6 py-4">
              <h3 className="text-ui-lg font-semibold text-foreground">
                {editingInstance
                  ? formatMsg(locale, 'channels.modalEditTitle', { name: editingInstance.name })
                  : formatMsg(locale, 'channels.modalCreateTitle')}
              </h3>
              <button
                type="button"
                onClick={() => setModalOpen(false)}
                className="rounded-lg p-1 text-foreground-subtle hover:bg-muted"
              >
                <X className="size-4" />
              </button>
            </div>

            <div className="flex-1 overflow-y-auto px-6 py-5 space-y-4">
              {!editingInstance ? (
                <div className="space-y-1">
                  <label className="text-ui-sm font-medium text-foreground">
                    {formatMsg(locale, 'channels.fieldDriver')}
                  </label>
                  <select
                    className={settingsSelectClass}
                    value={formDriverId}
                    onChange={(e) => handleDriverChange(e.target.value)}
                  >
                    {enabledDrivers.map((d) => (
                      <option key={d.id} value={d.id}>
                        {d.name} (v{d.version})
                      </option>
                    ))}
                  </select>
                </div>
              ) : null}

              <div className="space-y-1">
                <label className="text-ui-sm font-medium text-foreground">
                  {formatMsg(locale, 'channels.fieldName')}
                </label>
                <input
                  type="text"
                  className={settingsInputClass}
                  value={formName}
                  onChange={(e) => setFormName(e.target.value)}
                  placeholder={formatMsg(locale, 'channels.fieldNamePlaceholder')}
                />
              </div>

              {selectedDriver?.channel?.transports && selectedDriver.channel.transports.length > 1 ? (
                <div className="space-y-1">
                  <label className="text-ui-sm font-medium text-foreground">
                    {formatMsg(locale, 'channels.fieldTransport')}
                  </label>
                  <select
                    className={settingsSelectClass}
                    value={String(formConfig.transport || selectedDriver.channel.transports[0])}
                    onChange={(e) => setFormConfig((prev) => ({ ...prev, transport: e.target.value }))}
                  >
                    {selectedDriver.channel.transports.map((tr) => (
                      <option key={tr} value={tr}>
                        {tr}
                      </option>
                    ))}
                  </select>
                </div>
              ) : null}

              {selectedDriver?.settings_schema && selectedDriver.settings_schema.length > 0 ? (
                <div className="space-y-3 rounded-xl border border-border bg-background p-4">
                  <div className="text-ui-xs font-semibold uppercase tracking-wide text-foreground-subtle">
                    {formatMsg(locale, 'channels.driverConfigSection')}
                  </div>
                  {selectedDriver.settings_schema.map(renderSchemaField)}
                </div>
              ) : null}

              <div className="space-y-3 rounded-xl border border-border bg-background p-4">
                <div className="text-ui-xs font-semibold uppercase tracking-wide text-foreground-subtle">
                  {formatMsg(locale, 'channels.policySection')}
                </div>

                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div className="space-y-1">
                    <label className="text-ui-sm font-medium text-foreground">
                      {formatMsg(locale, 'channels.fieldMaxMode')}
                    </label>
                    <select
                      className={settingsSelectClass}
                      value={formMaxMode}
                      onChange={(e) => setFormMaxMode(e.target.value)}
                    >
                      <option value="read_only">{formatMsg(locale, 'channels.permReadOnly')}</option>
                      <option value="plan">{formatMsg(locale, 'channels.permPlan')}</option>
                      <option value="interactive">{formatMsg(locale, 'channels.permInteractive')}</option>
                      <option value="full_access">{formatMsg(locale, 'channels.permFullAccess')}</option>
                    </select>
                  </div>

                  <div className="space-y-1">
                    <label className="text-ui-sm font-medium text-foreground">
                      {formatMsg(locale, 'channels.fieldReplyMode')}
                    </label>
                    <select
                      className={settingsSelectClass}
                      value={formReplyMode}
                      onChange={(e) => setFormReplyMode(e.target.value)}
                    >
                      <option value="summary">{formatMsg(locale, 'channels.replyModeSummary')}</option>
                      <option value="standard">{formatMsg(locale, 'channels.replyModeStandard')}</option>
                      <option value="verbose">{formatMsg(locale, 'channels.replyModeVerbose')}</option>
                      {selectedDriver?.channel?.capabilities?.edit_message ? (
                        <option value="streaming">{formatMsg(locale, 'channels.replyModeStreaming')}</option>
                      ) : null}
                    </select>
                  </div>
                </div>

                <div className="space-y-1">
                  <label className="text-ui-sm font-medium text-foreground">
                    {formatMsg(locale, 'channels.fieldDefaultRunner')}
                  </label>
                  <select
                    className={settingsSelectClass}
                    value={formDefaultRunner}
                    onChange={(e) => setFormDefaultRunner(e.target.value)}
                  >
                    <option value="">{formatMsg(locale, 'channels.fieldDefaultRunnerAuto')}</option>
                    {runners.map((r) => (
                      <option key={r.id} value={r.id}>
                        {r.name || r.id}
                      </option>
                    ))}
                  </select>
                </div>

                <div className="space-y-1.5">
                  <label className="text-ui-sm font-medium text-foreground">
                    {formatMsg(locale, 'channels.fieldDefaultWorkspace')}
                  </label>
                  <div className="flex items-center gap-2">
                    <button
                      type="button"
                      data-testid="channels-choose-workspace-btn"
                      disabled={runners.length === 0}
                      onClick={() => setDirBrowserOpen(true)}
                      className="flex h-9 min-w-0 flex-1 items-center gap-2 rounded-lg border border-border bg-input px-3 text-left text-ui-sm transition-colors hover:bg-muted disabled:opacity-50"
                    >
                      <FolderOpen className="size-4 shrink-0 text-foreground-subtle" />
                      {formDefaultWorkspace ? (
                        <span
                          data-testid="channels-default-workspace-value"
                          className="truncate font-mono text-foreground"
                        >
                          {formDefaultWorkspace}
                        </span>
                      ) : (
                        <span className="truncate text-foreground-subtlest">
                          {selectedRunnerRecord?.workspace_default ||
                            formatMsg(locale, 'channels.fieldDefaultWorkspacePlaceholder')}
                        </span>
                      )}
                      <span className="ml-auto shrink-0 text-ui-xs font-medium text-primary">
                        {formatMsg(locale, 'dirBrowser.chooseFolder')}
                      </span>
                    </button>
                    {formDefaultWorkspace ? (
                      <button
                        type="button"
                        data-testid="channels-clear-workspace-btn"
                        aria-label={formatMsg(locale, 'common.close')}
                        onClick={() => setFormDefaultWorkspace('')}
                        className="inline-flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border border-border bg-card text-foreground-subtle hover:bg-muted hover:text-foreground"
                      >
                        <X className="size-4" />
                      </button>
                    ) : null}
                  </div>
                  {workspaceSuggestions.length > 0 ? (
                    <div className="flex flex-wrap gap-1.5">
                      {workspaceSuggestions.map((ws) => (
                        <button
                          key={ws}
                          type="button"
                          onClick={() => setFormDefaultWorkspace(ws)}
                          className={`max-w-full truncate rounded-md border px-2 py-0.5 font-mono text-[11px] ${
                            formDefaultWorkspace === ws
                              ? 'border-primary bg-primary/10 text-primary'
                              : 'border-border bg-card text-foreground-subtle hover:text-foreground'
                          }`}
                        >
                          {ws}
                        </button>
                      ))}
                    </div>
                  ) : null}
                </div>

                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div className="space-y-1">
                    <label className="text-ui-sm font-medium text-foreground">
                      {formatMsg(locale, 'channels.fieldDefaultProvider')}
                    </label>
                    <select
                      data-testid="channels-default-provider-select"
                      className={settingsSelectClass}
                      value={formDefaultProvider}
                      onChange={(e) => handleDefaultProviderChange(e.target.value)}
                    >
                      <option value="">{formatMsg(locale, 'channels.fieldDefaultProviderAuto')}</option>
                      {enabledProviders.map((p) => (
                        <option key={p.id} value={p.id}>
                          {p.name || p.id}
                        </option>
                      ))}
                    </select>
                  </div>

                  <div className="space-y-1">
                    <label className="text-ui-sm font-medium text-foreground">
                      {formatMsg(locale, 'channels.fieldDefaultModel')}
                    </label>
                    <select
                      data-testid="channels-default-model-select"
                      className={settingsSelectClass}
                      disabled={!formDefaultProvider}
                      value={formDefaultModel}
                      onChange={(e) => setFormDefaultModel(e.target.value)}
                    >
                      {!formDefaultProvider ? (
                        <option value="">{formatMsg(locale, 'channels.fieldDefaultModelAuto')}</option>
                      ) : providerModels.length === 0 ? (
                        <option value="">{formatMsg(locale, 'channels.fieldDefaultModelAuto')}</option>
                      ) : (
                        providerModels.map((m) => (
                          <option key={m.id} value={m.id}>
                            {m.display_name || m.id}
                          </option>
                        ))
                      )}
                    </select>
                  </div>
                </div>

                <div className="space-y-1">
                  <label className="text-ui-sm font-medium text-foreground">
                    {formatMsg(locale, 'channels.fieldDefaultThinking')}
                  </label>
                  <select
                    data-testid="channels-default-thinking-select"
                    className={settingsSelectClass}
                    value={formDefaultThinking}
                    onChange={(e) => setFormDefaultThinking(e.target.value)}
                  >
                    <option value="off">{formatMsg(locale, 'channels.thinkOff')}</option>
                    <option value="low">{formatMsg(locale, 'channels.thinkLow')}</option>
                    <option value="medium">{formatMsg(locale, 'channels.thinkMedium')}</option>
                    <option value="high">{formatMsg(locale, 'channels.thinkHigh')}</option>
                    <option value="xhigh">{formatMsg(locale, 'channels.thinkXHigh')}</option>
                  </select>
                  <p className="text-ui-xs text-foreground-subtle">
                    {formatMsg(locale, 'channels.defaultsHint')}
                  </p>
                </div>

                <div className="space-y-2">
                  <label className="text-ui-sm font-medium text-foreground">
                    {formatMsg(locale, 'channels.fieldAllowedRunners')}
                  </label>
                  <select
                    className={settingsSelectClass}
                    value={formRunnerScope}
                    onChange={(e) => setFormRunnerScope(e.target.value === 'specific' ? 'specific' : 'all')}
                  >
                    <option value="all">{formatMsg(locale, 'channels.fieldAllowedRunnersAll')}</option>
                    <option value="specific">{formatMsg(locale, 'channels.fieldAllowedRunnersSpecific')}</option>
                  </select>
                  {formRunnerScope === 'specific' ? (
                    <div className="flex flex-wrap gap-2 pt-1">
                      {runners.map((r) => {
                        const checked = formAllowedRunners.includes(r.id);
                        return (
                          <button
                            key={r.id}
                            type="button"
                            onClick={() =>
                              setFormAllowedRunners((prev) =>
                                prev.includes(r.id) ? prev.filter((id) => id !== r.id) : [...prev, r.id],
                              )
                            }
                            className={`inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1 text-ui-xs ${
                              checked
                                ? 'border-primary bg-primary/10 text-primary'
                                : 'border-border bg-card text-foreground-subtle'
                            }`}
                          >
                            {checked ? <Check className="size-3" /> : null}
                            {r.name || r.id}
                          </button>
                        );
                      })}
                    </div>
                  ) : null}
                </div>

                <div className="flex items-center justify-between gap-3 pt-1">
                  <div>
                    <div className="text-ui-sm font-medium text-foreground">
                      {formatMsg(locale, 'channels.fieldAllowGroupThreads')}
                    </div>
                    <p className="text-ui-xs text-foreground-subtle">
                      {formatMsg(locale, 'channels.fieldAllowGroupThreadsDesc')}
                    </p>
                  </div>
                  <Toggle
                    checked={formAllowGroups}
                    onChange={setFormAllowGroups}
                    label={formatMsg(locale, 'channels.fieldAllowGroupThreads')}
                  />
                </div>
              </div>
            </div>

            <div className="flex items-center justify-end gap-2 border-t border-border px-6 py-4">
              <button
                type="button"
                onClick={() => setModalOpen(false)}
                className="inline-flex h-9 items-center rounded-lg border border-border bg-background px-4 text-ui-sm font-medium text-foreground hover:bg-muted"
              >
                {formatMsg(locale, 'channels.cancelBtn')}
              </button>
              <button
                type="button"
                disabled={saving || !formDriverId}
                onClick={() => void handleSave()}
                className="inline-flex h-9 items-center rounded-lg bg-primary px-4 text-ui-sm font-medium text-primary-foreground disabled:opacity-50"
              >
                {saving
                  ? formatMsg(locale, 'channels.savingBtn')
                  : formatMsg(locale, 'channels.saveBtn')}
              </button>
            </div>
          </div>
        </div>
      ) : null}

      <DirectoryBrowserModal
        open={dirBrowserOpen}
        initialRunnerId={formDefaultRunner || runners[0]?.id}
        initialPath={formDefaultWorkspace || selectedRunnerRecord?.workspace_default || ''}
        onSelect={(rid, pickedPath) => {
          if (rid) {
            setFormDefaultRunner(rid);
          }
          setFormDefaultWorkspace(pickedPath);
          setDirBrowserOpen(false);
        }}
        onClose={() => setDirBrowserOpen(false)}
      />
    </div>
  );
}
