import { formatEffortLabel, resolveEffortLevels } from '../core/effort';
import { acpCatalogAllRunners } from '../core/acp';
import { formatMsg, type LocaleCode } from '../i18n/messages';
import type { MessageKey } from '../i18n/locales/en-US';
import { ChevronRight, Eye, History, LoaderCircle, MessageSquarePlus, Pencil, Pin, Play, Plus, RotateCcw, Search, Sparkles, Trash2, X } from 'lucide-react';
import { type ReactNode, useEffect, useMemo, useState } from 'react';
import { apiFetch } from '../core/protocol';
import { useNexStore } from '../core/store';
import type {
  AgentProfile,
  CronJobRecord,
  MemoryConsolidationLog,
  ModelMeta,
  ProviderRecord,
  ThinkingEffort,
  UserPreferences,
} from '../core/types';
import { CodeEditorWithHighlight, HighlightedCode, MarkdownRenderer } from './MarkdownRenderer';
import { MCPManagerSection } from './SettingsMCP';
import { SkillsManagerSection } from './SettingsSkills';
import {
  SectionHeading,
  SettingsGroupCard,
  SettingsRow,
  Toggle,
  settingsInputClass,
  settingsMonoInputClass,
  settingsSelectClass,
} from './SettingsPage';

const areaClass =
  'w-full rounded-lg border border-border bg-input p-3 text-ui-sm leading-relaxed text-foreground placeholder-foreground-subtlest';

function Field({
  label,
  description,
  children,
}: {
  label: string;
  description?: string;
  children: ReactNode;
}) {
  return (
    <label className="block min-w-0 space-y-1.5">
      <span className="text-ui-xs text-foreground-subtle">{label}</span>
      {description ? <p className="text-ui-xs text-foreground-subtlest">{description}</p> : null}
      {children}
    </label>
  );
}

function SaveButton({ label, onClick }: { label: string; onClick: () => void }) {
  return (
    <button
      type="button"
      onClick={onClick}
      className="h-8 rounded-lg bg-primary px-3.5 text-ui-sm font-medium text-primary-foreground transition-opacity hover:opacity-90"
    >
      {label}
    </button>
  );
}

function EmptyRow({ children }: { children: ReactNode }) {
  return (
    <div className="px-5 py-10 text-center text-ui-sm text-foreground-subtlest">{children}</div>
  );
}

function CardHeading({ title, trailing }: { title: string; trailing?: ReactNode }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 px-5 py-3.5">
      <h3 className="text-ui-base font-medium text-foreground">{title}</h3>
      {trailing}
    </div>
  );
}

function MetaBadge({ children, mono = false }: { children: ReactNode; mono?: boolean }) {
  return (
    <span
      className={`shrink-0 rounded-md border border-border bg-surface px-1.5 py-0.5 text-ui-xs text-foreground-subtle ${
        mono ? 'font-mono' : ''
      }`}
    >
      {children}
    </span>
  );
}

/* -------------------------------------------------------------------------- */
/* Subagents                                                                  */
/* -------------------------------------------------------------------------- */

interface BuiltInSubagentMeta {
  slug: 'explore' | 'worker' | 'browser' | 'computer';
  nameKey: MessageKey;
  descKey: MessageKey;
  defaultTools: string[];
  isolation: 'shared' | 'worktree';
}

const BUILT_IN_SUBAGENTS: BuiltInSubagentMeta[] = [
  {
    slug: 'explore',
    nameKey: 'capabilities.builtIn.explore.name',
    descKey: 'capabilities.builtIn.explore.desc',
    defaultTools: ['read', 'grep', 'glob', 'find_files'],
    isolation: 'shared',
  },
  {
    slug: 'worker',
    nameKey: 'capabilities.builtIn.worker.name',
    descKey: 'capabilities.builtIn.worker.desc',
    defaultTools: [],
    isolation: 'shared',
  },
  {
    slug: 'browser',
    nameKey: 'capabilities.builtIn.browser.name',
    descKey: 'capabilities.builtIn.browser.desc',
    defaultTools: ['browser'],
    isolation: 'shared',
  },
  {
    slug: 'computer',
    nameKey: 'capabilities.builtIn.computer.name',
    descKey: 'capabilities.builtIn.computer.desc',
    defaultTools: ['computer'],
    isolation: 'shared',
  },
];

function matchSubagentModel(models: ModelMeta[], modelRef: string): ModelMeta | undefined {
  const trimmed = (modelRef || '').trim();
  if (!trimmed) return undefined;
  const sepIdx = trimmed.indexOf('::');
  if (sepIdx >= 0) {
    const prov = trimmed.slice(0, sepIdx).trim();
    const mod = trimmed.slice(sepIdx + 2).trim();
    return models.find((m) => m.provider_id === prov && m.id === mod);
  }
  return models.find((m) => m.id === trimmed);
}

function SubagentModelControl({
  locale,
  providers,
  models,
  modelRef,
  thinkingEffort,
  onChange,
  testIdPrefix,
  disabled = false,
}: {
  locale: LocaleCode;
  providers: ProviderRecord[];
  models: ModelMeta[];
  modelRef: string;
  thinkingEffort: ThinkingEffort | '';
  onChange: (nextModelRef: string, nextEffort: ThinkingEffort | '') => void;
  testIdPrefix: string;
  disabled?: boolean;
}) {
  const providerNameMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const p of providers) map.set(p.id, p.name || p.id);
    return map;
  }, [providers]);

  const groupedModels = useMemo(() => {
    const enabledProviderIds = new Set(providers.filter((p) => p.enabled).map((p) => p.id));
    const groups = new Map<string, ModelMeta[]>();
    for (const m of models) {
      if (providers.length > 0 && !enabledProviderIds.has(m.provider_id)) continue;
      const list = groups.get(m.provider_id) ?? [];
      list.push(m);
      groups.set(m.provider_id, list);
    }
    return Array.from(groups.entries());
  }, [providers, models]);

  const matchedModel = useMemo(() => matchSubagentModel(models, modelRef), [models, modelRef]);
  const isMissingModel = Boolean((modelRef || '').trim()) && !matchedModel;
  const normalizedValue = matchedModel
    ? `${matchedModel.provider_id}::${matchedModel.id}`
    : (modelRef || '').trim();
  const effortOptions = useMemo(() => resolveEffortLevels(matchedModel), [matchedModel]);

  return (
    <div className="flex flex-wrap items-center gap-2">
      <select
        data-testid={`${testIdPrefix}-model-select`}
        value={normalizedValue}
        disabled={disabled}
        onChange={(e) => {
          const nextRef = e.target.value;
          const nextModel = matchSubagentModel(models, nextRef);
          const nextEfforts = resolveEffortLevels(nextModel);
          const keepEffort =
            nextRef &&
            nextModel &&
            thinkingEffort &&
            nextEfforts.some((opt) => opt.value === thinkingEffort)
              ? thinkingEffort
              : '';
          onChange(nextRef, keepEffort);
        }}
        className={`h-8 min-w-48 max-w-full rounded-lg border px-2.5 text-ui-xs outline-none transition-colors ${
          isMissingModel
            ? 'border-amber-500/60 bg-amber-500/5 text-amber-700 dark:text-amber-300'
            : 'border-border bg-input text-foreground'
        }`}
      >
        <option value="">{formatMsg(locale, 'capabilities.subagentModelDefaultMain')}</option>
        {isMissingModel ? (
          <option value={normalizedValue}>
            {`${normalizedValue} — ${formatMsg(locale, 'capabilities.subagentModelUnavailable')}`}
          </option>
        ) : null}
        {groupedModels.map(([providerId, items]) => (
          <optgroup key={providerId} label={providerNameMap.get(providerId) || providerId}>
            {items.map((m) => {
              const refValue = `${m.provider_id}::${m.id}`;
              return (
                <option key={refValue} value={refValue}>
                  {m.display_name || m.id}
                </option>
              );
            })}
          </optgroup>
        ))}
      </select>

      {matchedModel && effortOptions.length > 0 ? (
        <select
          data-testid={`${testIdPrefix}-effort-select`}
          value={thinkingEffort || ''}
          disabled={disabled}
          onChange={(e) => onChange(normalizedValue, e.target.value as ThinkingEffort | '')}
          className="h-8 rounded-lg border border-border bg-input px-2.5 text-ui-xs text-foreground outline-none"
        >
          <option value="">{formatMsg(locale, 'capabilities.subagentEffortDefault')}</option>
          {effortOptions.map((opt) => (
            <option key={opt.value} value={opt.value}>
              {formatEffortLabel(opt, locale)}
            </option>
          ))}
        </select>
      ) : null}
    </div>
  );
}

export function AgentsSettingsSection({ onFlash }: { onFlash: (msg: string) => void }) {
  const {
    locale,
    agentProfiles,
    providers,
    models,
    acpAgents,
    selectedRunnerId,
    refreshRegistries,
    defaultPermissionMode,
    setDefaultPermissionMode,
    preferences,
    refreshInitialData,
  } = useNexStore();

  // ACP agents are synthetic providers (`acp:<agent>`) that live outside the model registry.
  // Agent profiles are global across Runners (cross-runner delegation routes ACP roles to any
  // Runner where that agent is enabled), so merge enabled ACP agents across all Runners here.
  const acpCatalogForRunner = useMemo(
    () => acpCatalogAllRunners(acpAgents, selectedRunnerId),
    [acpAgents, selectedRunnerId],
  );
  const allProviders = useMemo<ProviderRecord[]>(
    () => [
      ...providers,
      ...acpCatalogForRunner.providers.map((p) => ({
        id: p.id,
        name: p.name,
        driver: 'openai_chat' as const,
        base_url: '',
        api_key: '',
        proxy_mode: 'direct' as const,
        enabled: true,
      })),
    ],
    [providers, acpCatalogForRunner],
  );
  const allModels = useMemo<ModelMeta[]>(() => {
    const acpModels = acpCatalogForRunner.models;
    const withDefault: ModelMeta[] = [];
    for (const p of acpCatalogForRunner.providers) {
      if (!acpModels.some((m) => m.provider_id === p.id && m.id === 'default')) {
        withDefault.push({
          provider_id: p.id,
          id: 'default',
          display_name: formatMsg(locale, 'capabilities.acpAgentDefaultModel'),
          source: 'acp',
          context_window: 0,
          max_output_tokens: 0,
          supports_vision: false,
          supports_pdf: false,
          supports_tools: true,
          supports_caching: false,
          supports_reasoning: false,
          reasoning_levels: [],
          pricing: { input_per_1m: 0, output_per_1m: 0, cache_read_per_1m: 0, cache_write_per_1m: 0 },
        });
      }
    }
    return [...models, ...acpModels, ...withDefault];
  }, [models, acpCatalogForRunner, locale]);

  const [globalInstr, setGlobalInstr] = useState('');
  const [globalInstrDraft, setGlobalInstrDraft] = useState('');
  const [globalInstrPath, setGlobalInstrPath] = useState('~/.nex/AGENTS.md');
  const [globalInstrLoading, setGlobalInstrLoading] = useState(true);
  const [globalInstrSaving, setGlobalInstrSaving] = useState(false);
  const [globalInstrModalOpen, setGlobalInstrModalOpen] = useState(false);

  useEffect(() => {
    let cancelled = false;
    apiFetch<{ content: string; path: string }>('/api/v1/instructions/global')
      .then((res) => {
        if (cancelled) return;
        setGlobalInstr(res?.content ?? '');
        if (res?.path) setGlobalInstrPath(res.path);
      })
      .catch(() => {})
      .finally(() => {
        if (!cancelled) setGlobalInstrLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const openGlobalInstrModal = () => {
    setGlobalInstrDraft(globalInstr);
    setGlobalInstrModalOpen(true);
  };

  const saveGlobalInstructions = async () => {
    setGlobalInstrSaving(true);
    try {
      const res = await apiFetch<{ content: string; path: string }>('/api/v1/instructions/global', {
        method: 'PUT',
        body: JSON.stringify({ content: globalInstrDraft }),
      });
      const nextContent = res?.content ?? globalInstrDraft;
      setGlobalInstr(nextContent);
      if (res?.path) setGlobalInstrPath(res.path);
      setGlobalInstrModalOpen(false);
      onFlash(formatMsg(locale, 'settings.instructions.saved'));
    } catch (err) {
      onFlash(formatMsg(locale, 'settings.multimodalSaveFailed', { error: String(err) }));
    } finally {
      setGlobalInstrSaving(false);
    }
  };

  const savePreferences = async (patch: Partial<UserPreferences>) => {
    const next = { ...preferences, ...patch };
    useNexStore.setState({ preferences: next });
    await apiFetch('/api/v1/preferences', {
      method: 'PUT',
      body: JSON.stringify(next),
    }).catch(() => {});
    await refreshInitialData();
  };

  const enabledProviderIds = new Set(providers.filter((p) => p.enabled).map((p) => p.id));
  const providerNameById = new Map(providers.map((p) => [p.id, p.name || p.id]));
  const selectableGoalVerifierModels = models.filter(
    (m) => enabledProviderIds.size === 0 || enabledProviderIds.has(m.provider_id),
  );
  const titleAutoRename = preferences.title_auto_rename !== false;
  const titleModelValue =
    preferences.title_provider_id && preferences.title_model_id
      ? `${preferences.title_provider_id}::${preferences.title_model_id}`
      : '';
  const chatMaxTurns = preferences.chat_max_turns ?? 0;
  const subagentMaxTurns = preferences.subagent_max_turns ?? 40;
  const cronMaxTurns = preferences.cron_max_turns ?? 40;
  const goalMaxRounds = preferences.goal_max_rounds ?? 8;
  const goalMaxTurnsPerRound = preferences.goal_max_turns_per_round ?? 40;
  const goalMaxNoProgress = preferences.goal_max_consecutive_no_progress ?? 2;
  const goalVerifierValue =
    preferences.goal_verifier_provider_id && preferences.goal_verifier_model_id
      ? `${preferences.goal_verifier_provider_id}::${preferences.goal_verifier_model_id}`
      : '';

  const [profileModalMode, setProfileModalMode] = useState<'create' | 'edit' | null>(null);
  const [slug, setSlug] = useState('');
  const [name, setName] = useState('');
  const [prompt, setPrompt] = useState('');
  const [isolation, setIsolation] = useState<'shared' | 'worktree'>('shared');
  const [toolsCsv, setToolsCsv] = useState('');
  const [newModelRef, setNewModelRef] = useState('');
  const [newEffort, setNewEffort] = useState<ThinkingEffort | ''>('');
  const [editingMaxTurns, setEditingMaxTurns] = useState<number>(25);
  const [profileSaving, setProfileSaving] = useState(false);
  const [savingSlug, setSavingSlug] = useState<string | null>(null);

  const openCreateProfileModal = () => {
    setSlug('code-reviewer');
    setName('Code Reviewer');
    setPrompt('You are a strict read-only code reviewer focusing on concurrency and edge cases.');
    setIsolation('shared');
    setToolsCsv('read,grep,glob,codemode');
    setNewModelRef('');
    setNewEffort('');
    setEditingMaxTurns(25);
    setProfileModalMode('create');
  };

  const openEditProfileModal = (ap: AgentProfile) => {
    setSlug(ap.slug);
    setName(ap.display_name || ap.slug);
    setPrompt(ap.system_prompt || '');
    setIsolation(ap.isolation_mode === 'worktree' ? 'worktree' : 'shared');
    setToolsCsv((ap.tools_allow || []).join(','));
    setNewModelRef(ap.model_ref || '');
    setNewEffort((ap.thinking_effort as ThinkingEffort | undefined) || '');
    setEditingMaxTurns(ap.max_turns ?? 25);
    setProfileModalMode('edit');
  };

  useEffect(() => {
    if (!globalInstrModalOpen && !profileModalMode) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        if (globalInstrModalOpen && !globalInstrSaving) setGlobalInstrModalOpen(false);
        if (profileModalMode && !profileSaving) setProfileModalMode(null);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [globalInstrModalOpen, globalInstrSaving, profileModalMode, profileSaving]);

  const profileBySlug = useMemo(() => {
    const map = new Map<string, AgentProfile>();
    for (const ap of agentProfiles) {
      map.set(ap.slug.toLowerCase(), ap);
    }
    return map;
  }, [agentProfiles]);

  const builtInSlugs = useMemo(() => new Set(BUILT_IN_SUBAGENTS.map((b) => b.slug)), []);
  const customProfiles = useMemo(
    () => agentProfiles.filter((ap) => !builtInSlugs.has(ap.slug.toLowerCase() as BuiltInSubagentMeta['slug'])),
    [agentProfiles, builtInSlugs],
  );

  const saveBuiltInOverride = async (
    meta: BuiltInSubagentMeta,
    nextModelRef: string,
    nextEffort: ThinkingEffort | '',
  ) => {
    const existing = profileBySlug.get(meta.slug);
    setSavingSlug(meta.slug);
    try {
      await apiFetch('/api/v1/agents', {
        method: 'POST',
        body: JSON.stringify({
          slug: meta.slug,
          display_name: existing?.display_name || formatMsg(locale, meta.nameKey),
          description: existing?.description || formatMsg(locale, meta.descKey),
          system_prompt: existing?.system_prompt || '',
          model_ref: nextModelRef,
          thinking_effort: nextEffort,
          tools_allow: existing?.tools_allow ?? meta.defaultTools,
          max_turns: existing?.max_turns ?? 25,
          isolation_mode: existing?.isolation_mode || meta.isolation,
        }),
      });
      await refreshRegistries();
      onFlash(formatMsg(locale, 'capabilities.subagentProfileSaved', { slug: meta.slug }));
    } finally {
      setSavingSlug(null);
    }
  };

  const saveCustomModelOverride = async (
    ap: AgentProfile,
    nextModelRef: string,
    nextEffort: ThinkingEffort | '',
  ) => {
    setSavingSlug(ap.slug);
    try {
      await apiFetch('/api/v1/agents', {
        method: 'POST',
        body: JSON.stringify({
          ...ap,
          model_ref: nextModelRef,
          thinking_effort: nextEffort,
        }),
      });
      await refreshRegistries();
      onFlash(formatMsg(locale, 'capabilities.subagentProfileSaved', { slug: ap.slug }));
    } finally {
      setSavingSlug(null);
    }
  };

  const saveAgent = async () => {
    const trimmedSlug = slug.trim();
    if (!trimmedSlug) return;
    setProfileSaving(true);
    try {
      await apiFetch('/api/v1/agents', {
        method: 'POST',
        body: JSON.stringify({
          slug: trimmedSlug,
          display_name: name.trim() || trimmedSlug,
          description: name.trim() || trimmedSlug,
          system_prompt: prompt,
          model_ref: newModelRef,
          thinking_effort: newEffort,
          tools_allow: toolsCsv
            .split(',')
            .map((s) => s.trim())
            .filter(Boolean),
          max_turns: editingMaxTurns,
          isolation_mode: isolation,
        }),
      });
      await refreshRegistries();
      setProfileModalMode(null);
      onFlash(formatMsg(locale, 'capabilities.subagentProfileSaved', { slug: trimmedSlug }));
    } finally {
      setProfileSaving(false);
    }
  };

  const removeAgent = async (targetSlug: string) => {
    await apiFetch(`/api/v1/agents/${encodeURIComponent(targetSlug)}`, { method: 'DELETE' });
    await refreshRegistries();
  };

  const globalInstrTrimmed = globalInstr.trim();
  const globalInstrPreview = globalInstrTrimmed
    ? globalInstrTrimmed.split(/\r?\n/).find((line) => line.trim().length > 0) || ''
    : '';

  return (
    <div className="space-y-6">
      <div className="space-y-3">
        <SectionHeading
          title={formatMsg(locale, 'settings.agentDefaults.title')}
          description={formatMsg(locale, 'settings.agentDefaults.desc')}
        />
        <SettingsGroupCard>
          <SettingsRow
            label={formatMsg(locale, 'settings.defaultPermissionMode')}
            description={formatMsg(locale, 'settings.appliedToNewSessionsUntil')}
          >
            <select
              value={defaultPermissionMode}
              onChange={(e) =>
                setDefaultPermissionMode(e.target.value as 'full_access' | 'interactive' | 'read_only' | 'plan')
              }
              className={settingsSelectClass}
            >
              <option value="interactive">{formatMsg(locale, 'mode.default')}</option>
              <option value="full_access">{formatMsg(locale, 'mode.fullAccess')}</option>
              <option value="plan">{formatMsg(locale, 'mode.plan')}</option>
              <option value="read_only">{formatMsg(locale, 'mode.readOnly')}</option>
            </select>
          </SettingsRow>

          <div
            data-testid="settings-global-instructions"
            className="flex flex-col gap-3 px-5 py-4 sm:flex-row sm:items-center sm:justify-between"
          >
            <div className="min-w-0 flex-1 space-y-1">
              <div className="flex flex-wrap items-center gap-1.5">
                <span className="text-ui-base font-medium text-foreground">
                  {formatMsg(locale, 'settings.instructions.title')}
                </span>
                <MetaBadge mono>
                  {globalInstrPath || formatMsg(locale, 'settings.instructions.path')}
                </MetaBadge>
                {globalInstrLoading ? (
                  <MetaBadge>{formatMsg(locale, 'settings.instructions.loading')}</MetaBadge>
                ) : globalInstrTrimmed ? (
                  <MetaBadge>
                    {formatMsg(locale, 'settings.instructions.charCount', {
                      count: globalInstr.length,
                    })}
                  </MetaBadge>
                ) : (
                  <MetaBadge>{formatMsg(locale, 'settings.instructions.notConfigured')}</MetaBadge>
                )}
              </div>
              <p className="text-ui-xs text-foreground-subtle">
                {formatMsg(locale, 'settings.instructions.desc')}
              </p>
              {globalInstrPreview ? (
                <p className="truncate font-mono text-ui-xs text-foreground-subtlest">
                  {globalInstrPreview}
                </p>
              ) : null}
            </div>
            <button
              type="button"
              data-testid="edit-global-instructions-btn"
              disabled={globalInstrLoading}
              onClick={openGlobalInstrModal}
              className="inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg border border-border bg-surface px-3 text-ui-sm font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
            >
              <Pencil className="size-3.5" />
              {formatMsg(locale, 'common.edit')}
            </button>
          </div>
        </SettingsGroupCard>
      </div>

      <div className="space-y-3" data-testid="settings-session-title-section">
        <SectionHeading
          title={formatMsg(locale, 'settings.sessionTitle.title')}
          description={formatMsg(locale, 'settings.sessionTitle.desc')}
        />
        <SettingsGroupCard>
          <SettingsRow
            label={formatMsg(locale, 'settings.sessionTitle.autoRename')}
            description={formatMsg(locale, 'settings.sessionTitle.autoRenameDesc')}
          >
            <Toggle
              testId="settings-title-auto-rename-toggle"
              checked={titleAutoRename}
              label={formatMsg(locale, 'settings.sessionTitle.autoRename')}
              onChange={(next) => void savePreferences({ title_auto_rename: next })}
            />
          </SettingsRow>

          <SettingsRow
            label={formatMsg(locale, 'settings.sessionTitle.model')}
            description={formatMsg(locale, 'settings.sessionTitle.modelDesc')}
          >
            <select
              data-testid="settings-title-model-select"
              value={titleModelValue}
              onChange={(e) => {
                const val = e.target.value;
                if (!val) {
                  void savePreferences({ title_provider_id: '', title_model_id: '' });
                } else {
                  const [pid, mid] = val.split('::');
                  void savePreferences({ title_provider_id: pid, title_model_id: mid });
                }
              }}
              className={settingsSelectClass}
            >
              <option value="">{formatMsg(locale, 'settings.sessionTitle.modelAuto')}</option>
              {selectableGoalVerifierModels.map((m) => (
                <option key={`${m.provider_id}::${m.id}`} value={`${m.provider_id}::${m.id}`}>
                  {m.display_name || m.id} ({providerNameById.get(m.provider_id) || m.provider_id})
                </option>
              ))}
            </select>
          </SettingsRow>
        </SettingsGroupCard>
      </div>

      <div className="space-y-3">
        <SectionHeading
          title={formatMsg(locale, 'settings.turnLimits.title')}
          description={formatMsg(locale, 'settings.turnLimits.desc')}
        />
        <SettingsGroupCard>
          <SettingsRow
            label={formatMsg(locale, 'settings.turnLimits.chat')}
            description={formatMsg(locale, 'settings.turnLimits.chatDesc')}
          >
            <div className="flex items-center gap-2">
              <input
                type="number"
                min={0}
                max={500}
                data-testid="settings-chat-max-turns"
                value={chatMaxTurns}
                onChange={(e) => {
                  const raw = Number(e.target.value);
                  const clamped = Number.isFinite(raw) ? Math.max(0, Math.min(500, Math.round(raw))) : 0;
                  void savePreferences({ chat_max_turns: clamped });
                }}
                className={`${settingsInputClass} w-24 text-right tabular-nums`}
              />
              {chatMaxTurns === 0 && (
                <span className="text-ui-xs text-foreground-subtlest">
                  {formatMsg(locale, 'settings.turnLimits.unlimited')}
                </span>
              )}
            </div>
          </SettingsRow>

          <SettingsRow
            label={formatMsg(locale, 'settings.turnLimits.subagent')}
            description={formatMsg(locale, 'settings.turnLimits.subagentDesc')}
          >
            <div className="flex items-center gap-2">
              <input
                type="number"
                min={0}
                max={500}
                data-testid="settings-subagent-max-turns"
                value={subagentMaxTurns}
                onChange={(e) => {
                  const raw = Number(e.target.value);
                  const clamped = Number.isFinite(raw) ? Math.max(0, Math.min(500, Math.round(raw))) : 40;
                  void savePreferences({ subagent_max_turns: clamped });
                }}
                className={`${settingsInputClass} w-24 text-right tabular-nums`}
              />
              {subagentMaxTurns === 0 && (
                <span className="text-ui-xs text-foreground-subtlest">
                  {formatMsg(locale, 'settings.turnLimits.unlimited')}
                </span>
              )}
            </div>
          </SettingsRow>

          <SettingsRow
            label={formatMsg(locale, 'settings.turnLimits.cron')}
            description={formatMsg(locale, 'settings.turnLimits.cronDesc')}
          >
            <div className="flex items-center gap-2">
              <input
                type="number"
                min={0}
                max={500}
                data-testid="settings-cron-max-turns"
                value={cronMaxTurns}
                onChange={(e) => {
                  const raw = Number(e.target.value);
                  const clamped = Number.isFinite(raw) ? Math.max(0, Math.min(500, Math.round(raw))) : 40;
                  void savePreferences({ cron_max_turns: clamped });
                }}
                className={`${settingsInputClass} w-24 text-right tabular-nums`}
              />
              {cronMaxTurns === 0 && (
                <span className="text-ui-xs text-foreground-subtlest">
                  {formatMsg(locale, 'settings.turnLimits.unlimited')}
                </span>
              )}
            </div>
          </SettingsRow>
        </SettingsGroupCard>
      </div>

      <div className="space-y-3">
        <SectionHeading
          title={formatMsg(locale, 'settings.goal.title')}
          description={formatMsg(locale, 'settings.goal.desc')}
        />
        <SettingsGroupCard>
          <SettingsRow
            label={formatMsg(locale, 'settings.goal.maxRounds')}
            description={formatMsg(locale, 'settings.goal.maxRoundsDesc')}
          >
            <input
              type="number"
              min={1}
              max={30}
              data-testid="settings-goal-max-rounds"
              value={goalMaxRounds}
              onChange={(e) => {
                const raw = Number(e.target.value);
                const clamped = Number.isFinite(raw) ? Math.max(1, Math.min(30, Math.round(raw))) : 8;
                void savePreferences({ goal_max_rounds: clamped });
              }}
              className={`${settingsInputClass} w-24 text-right tabular-nums`}
            />
          </SettingsRow>

          <SettingsRow
            label={formatMsg(locale, 'settings.goal.maxTurnsPerRound')}
            description={formatMsg(locale, 'settings.goal.maxTurnsPerRoundDesc')}
          >
            <input
              type="number"
              min={10}
              max={100}
              data-testid="settings-goal-max-turns"
              value={goalMaxTurnsPerRound}
              onChange={(e) => {
                const raw = Number(e.target.value);
                const clamped = Number.isFinite(raw) ? Math.max(10, Math.min(100, Math.round(raw))) : 40;
                void savePreferences({ goal_max_turns_per_round: clamped });
              }}
              className={`${settingsInputClass} w-24 text-right tabular-nums`}
            />
          </SettingsRow>

          <SettingsRow
            label={formatMsg(locale, 'settings.goal.maxNoProgress')}
            description={formatMsg(locale, 'settings.goal.maxNoProgressDesc')}
          >
            <input
              type="number"
              min={1}
              max={5}
              data-testid="settings-goal-max-no-progress"
              value={goalMaxNoProgress}
              onChange={(e) => {
                const raw = Number(e.target.value);
                const clamped = Number.isFinite(raw) ? Math.max(1, Math.min(5, Math.round(raw))) : 2;
                void savePreferences({ goal_max_consecutive_no_progress: clamped });
              }}
              className={`${settingsInputClass} w-24 text-right tabular-nums`}
            />
          </SettingsRow>

          <SettingsRow
            label={formatMsg(locale, 'settings.goal.verifierModel')}
            description={formatMsg(locale, 'settings.goal.verifierModelDesc')}
          >
            <select
              data-testid="settings-goal-verifier-model"
              value={goalVerifierValue}
              onChange={(e) => {
                const val = e.target.value;
                if (!val) {
                  void savePreferences({ goal_verifier_provider_id: '', goal_verifier_model_id: '' });
                } else {
                  const [pid, mid] = val.split('::');
                  void savePreferences({ goal_verifier_provider_id: pid, goal_verifier_model_id: mid });
                }
              }}
              className={settingsSelectClass}
            >
              <option value="">{formatMsg(locale, 'capabilities.followActiveSessionModel')}</option>
              {selectableGoalVerifierModels.map((m) => (
                <option key={`${m.provider_id}::${m.id}`} value={`${m.provider_id}::${m.id}`}>
                  {m.display_name || m.id} ({m.provider_id})
                </option>
              ))}
            </select>
          </SettingsRow>
        </SettingsGroupCard>
      </div>

      <div className="space-y-3">
        <SectionHeading
          title={formatMsg(locale, 'capabilities.builtInSubagents')}
          description={formatMsg(locale, 'capabilities.builtInSubagentsDesc')}
        />
        <SettingsGroupCard>
          <div data-testid="builtin-subagents-section" className="divide-y divide-border">
            {BUILT_IN_SUBAGENTS.map((b) => {
              const override = profileBySlug.get(b.slug);
              const currentModelRef = override?.model_ref || '';
              const currentEffort = (override?.thinking_effort as ThinkingEffort | undefined) || '';
              const matched = matchSubagentModel(allModels, currentModelRef);
              return (
                <div
                  key={b.slug}
                  data-testid={`builtin-subagent-${b.slug}`}
                  className="flex flex-col gap-3 px-5 py-4 sm:flex-row sm:items-center sm:justify-between"
                >
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="text-ui-base font-medium text-foreground">
                        {formatMsg(locale, b.nameKey)}
                      </span>
                      <MetaBadge mono>{b.slug}</MetaBadge>
                      {currentModelRef && !matched ? (
                        <MetaBadge>{formatMsg(locale, 'capabilities.subagentModelUnavailable')}</MetaBadge>
                      ) : null}
                    </div>
                    <p className="mt-1 text-ui-xs text-foreground-subtle">
                      {formatMsg(locale, b.descKey)}
                    </p>
                  </div>
                  <div className="shrink-0">
                    <SubagentModelControl
                      locale={locale}
                      providers={allProviders}
                      models={allModels}
                      modelRef={currentModelRef}
                      thinkingEffort={currentEffort}
                      disabled={savingSlug === b.slug}
                      testIdPrefix={`builtin-subagent-${b.slug}`}
                      onChange={(nextRef, nextEffort) =>
                        void saveBuiltInOverride(b, nextRef, nextEffort)
                      }
                    />
                  </div>
                </div>
              );
            })}
          </div>
        </SettingsGroupCard>
      </div>

      <div className="space-y-3">
        <div className="flex flex-wrap items-end justify-between gap-3">
          <SectionHeading
            title={formatMsg(locale, 'capabilities.customSubagents')}
            description={formatMsg(locale, 'capabilities.customSubagentsDesc')}
          />
          <button
            type="button"
            data-testid="new-subagent-btn"
            onClick={openCreateProfileModal}
            className="inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg bg-primary px-3 text-ui-sm font-medium text-primary-foreground transition-opacity hover:opacity-90"
          >
            <Plus className="size-3.5" />
            {formatMsg(locale, 'capabilities.newSubagentProfile')}
          </button>
        </div>

        <SettingsGroupCard>
          {customProfiles.length === 0 ? (
            <EmptyRow>
              {formatMsg(locale, 'capabilities.usingTheBuiltInExplore')}
            </EmptyRow>
          ) : (
            customProfiles.map((ap) => {
              const matched = matchSubagentModel(allModels, ap.model_ref || '');
              return (
                <div
                  key={ap.slug}
                  data-testid={`custom-subagent-${ap.slug}`}
                  className="flex flex-col gap-3 px-5 py-3.5 sm:flex-row sm:items-center sm:justify-between"
                >
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="text-ui-base font-medium text-foreground">
                        {ap.display_name}
                      </span>
                      <MetaBadge mono>{ap.slug}</MetaBadge>
                      <MetaBadge mono>{ap.isolation_mode}</MetaBadge>
                      {ap.model_ref && !matched ? (
                        <MetaBadge>{formatMsg(locale, 'capabilities.subagentModelUnavailable')}</MetaBadge>
                      ) : null}
                    </div>
                    {ap.system_prompt ? (
                      <p className="mt-1 truncate text-ui-xs text-foreground-subtle">
                        {ap.system_prompt}
                      </p>
                    ) : null}
                  </div>
                  <div className="flex shrink-0 items-center gap-2">
                    <SubagentModelControl
                      locale={locale}
                      providers={allProviders}
                      models={allModels}
                      modelRef={ap.model_ref || ''}
                      thinkingEffort={(ap.thinking_effort as ThinkingEffort | undefined) || ''}
                      disabled={savingSlug === ap.slug}
                      testIdPrefix={`custom-subagent-${ap.slug}`}
                      onChange={(nextRef, nextEffort) =>
                        void saveCustomModelOverride(ap, nextRef, nextEffort)
                      }
                    />
                    <button
                      type="button"
                      data-testid={`edit-subagent-${ap.slug}`}
                      onClick={() => openEditProfileModal(ap)}
                      aria-label={formatMsg(locale, 'capabilities.editSubagent')}
                      className="flex size-7 shrink-0 items-center justify-center rounded-md text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
                    >
                      <Pencil className="size-3.5" />
                    </button>
                    <button
                      type="button"
                      onClick={() => void removeAgent(ap.slug)}
                      aria-label={formatMsg(locale, 'capabilities.deleteSubagent')}
                      className="flex size-7 shrink-0 items-center justify-center rounded-md text-foreground-subtlest transition-colors hover:bg-destructive-surface hover:text-destructive-surface-fg"
                    >
                      <Trash2 className="size-4" />
                    </button>
                  </div>
                </div>
              );
            })
          )}
        </SettingsGroupCard>
      </div>

      {/* Global Instructions Modal */}
      {globalInstrModalOpen && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/45 p-4 backdrop-blur-[2px]"
          onClick={() => !globalInstrSaving && setGlobalInstrModalOpen(false)}
        >
          <div
            role="dialog"
            aria-modal="true"
            data-testid="global-instructions-modal"
            className="w-full max-w-2xl rounded-2xl border border-border bg-popover text-foreground shadow-2xl"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center justify-between gap-3 border-b border-border px-5 py-3.5">
              <div className="flex min-w-0 items-center gap-2">
                <h3 className="text-ui-base font-semibold text-foreground">
                  {formatMsg(locale, 'settings.instructions.editModalTitle')}
                </h3>
                <MetaBadge mono>
                  {globalInstrPath || formatMsg(locale, 'settings.instructions.path')}
                </MetaBadge>
              </div>
              <button
                type="button"
                disabled={globalInstrSaving}
                onClick={() => setGlobalInstrModalOpen(false)}
                aria-label={formatMsg(locale, 'common.close')}
                className="flex size-7 items-center justify-center rounded-md text-foreground-subtle hover:bg-hover hover:text-foreground disabled:opacity-50"
              >
                <X className="size-4" />
              </button>
            </div>
            <div className="space-y-3 px-5 py-4">
              <p className="text-ui-xs leading-relaxed text-foreground-subtle">
                {formatMsg(locale, 'settings.instructions.hint', {
                  path: globalInstrPath || formatMsg(locale, 'settings.instructions.path'),
                })}
              </p>
              <textarea
                rows={14}
                data-testid="global-instructions-textarea"
                value={globalInstrDraft}
                disabled={globalInstrSaving}
                onChange={(e) => setGlobalInstrDraft(e.target.value)}
                placeholder={formatMsg(locale, 'settings.instructions.placeholder')}
                className="w-full resize-y rounded-lg border border-border bg-input p-3 font-mono text-ui-sm leading-relaxed text-foreground placeholder-foreground-subtlest outline-none focus:border-primary"
              />
            </div>
            <div className="flex items-center justify-between gap-3 border-t border-border px-5 py-3">
              <span className="text-ui-xs text-foreground-subtlest">
                {formatMsg(locale, 'settings.instructions.charCount', {
                  count: globalInstrDraft.length,
                })}
              </span>
              <div className="flex items-center gap-2">
                <button
                  type="button"
                  disabled={globalInstrSaving}
                  onClick={() => setGlobalInstrModalOpen(false)}
                  className="h-8 rounded-lg border border-border bg-surface px-3.5 text-ui-sm font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
                >
                  {formatMsg(locale, 'common.cancel')}
                </button>
                <button
                  type="button"
                  data-testid="save-global-instructions-btn"
                  disabled={globalInstrSaving}
                  onClick={() => void saveGlobalInstructions()}
                  className="h-8 rounded-lg bg-primary px-4 text-ui-sm font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50"
                >
                  {globalInstrSaving
                    ? formatMsg(locale, 'settings.saving')
                    : formatMsg(locale, 'settings.saveChanges')}
                </button>
              </div>
            </div>
          </div>
        </div>
      )}

      {/* Create / Edit Subagent Profile Modal */}
      {profileModalMode && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/45 p-4 backdrop-blur-[2px]"
          onClick={() => !profileSaving && setProfileModalMode(null)}
        >
          <div
            role="dialog"
            aria-modal="true"
            data-testid="subagent-editor-modal"
            className="w-full max-w-2xl rounded-2xl border border-border bg-popover text-foreground shadow-2xl"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center justify-between gap-3 border-b border-border px-5 py-3.5">
              <div className="flex min-w-0 items-center gap-2">
                <h3 className="text-ui-base font-semibold text-foreground">
                  {profileModalMode === 'edit'
                    ? formatMsg(locale, 'capabilities.editSubagentProfile')
                    : formatMsg(locale, 'capabilities.newSubagentProfile')}
                </h3>
                {profileModalMode === 'edit' && slug ? <MetaBadge mono>{slug}</MetaBadge> : null}
              </div>
              <button
                type="button"
                disabled={profileSaving}
                onClick={() => setProfileModalMode(null)}
                aria-label={formatMsg(locale, 'common.close')}
                className="flex size-7 items-center justify-center rounded-md text-foreground-subtle hover:bg-hover hover:text-foreground disabled:opacity-50"
              >
                <X className="size-4" />
              </button>
            </div>
            <div className="max-h-[75vh] space-y-4 overflow-y-auto px-5 py-4">
              <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <Field label={formatMsg(locale, 'capabilities.slug')}>
                  <input
                    data-testid="subagent-modal-slug"
                    value={slug}
                    disabled={profileModalMode === 'edit'}
                    onChange={(e) => setSlug(e.target.value)}
                    placeholder="explore / reviewer"
                    className={`${settingsMonoInputClass} disabled:cursor-not-allowed disabled:opacity-60`}
                  />
                </Field>
                <Field label={formatMsg(locale, 'capabilities.displayName')}>
                  <input
                    data-testid="subagent-modal-name"
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    className={settingsInputClass}
                  />
                </Field>
              </div>

              <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <Field
                  label={formatMsg(locale, 'capabilities.allowedTools')}
                  description={formatMsg(locale, 'capabilities.commaSeparatedToolAllowlist')}
                >
                  <input
                    data-testid="subagent-modal-tools"
                    value={toolsCsv}
                    onChange={(e) => setToolsCsv(e.target.value)}
                    placeholder="read,grep,glob"
                    className={settingsMonoInputClass}
                  />
                </Field>
                <Field
                  label={formatMsg(locale, 'capabilities.isolation')}
                  description={formatMsg(locale, 'capabilities.sharedWorkspaceOrAnIndependent')}
                >
                  <select
                    data-testid="subagent-modal-isolation"
                    value={isolation}
                    onChange={(e) => setIsolation(e.target.value as 'shared' | 'worktree')}
                    className={settingsSelectClass}
                  >
                    <option value="shared">{formatMsg(locale, 'capabilities.sharedWorkspace')}</option>
                    <option value="worktree">{formatMsg(locale, 'capabilities.gitWorktree')}</option>
                  </select>
                </Field>
              </div>

              <Field label={formatMsg(locale, 'capabilities.subagentModel')}>
                <SubagentModelControl
                  locale={locale}
                  providers={allProviders}
                  models={allModels}
                  modelRef={newModelRef}
                  thinkingEffort={newEffort}
                  testIdPrefix="subagent-modal"
                  onChange={(nextRef, nextEffort) => {
                    setNewModelRef(nextRef);
                    setNewEffort(nextEffort);
                  }}
                />
              </Field>

              <Field
                label={formatMsg(locale, 'chat.contextUsage.systemPrompt')}
                description={formatMsg(locale, 'capabilities.appendedWhenThisSubagentIs')}
              >
                <CodeEditorWithHighlight
                  rows={8}
                  language="markdown"
                  value={prompt}
                  onChange={setPrompt}
                  placeholder={formatMsg(locale, 'capabilities.roleSpecificSystemPrompt')}
                />
              </Field>
            </div>
            <div className="flex items-center justify-end gap-2 border-t border-border px-5 py-3">
              <button
                type="button"
                disabled={profileSaving}
                onClick={() => setProfileModalMode(null)}
                className="h-8 rounded-lg border border-border bg-surface px-3.5 text-ui-sm font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
              >
                {formatMsg(locale, 'common.cancel')}
              </button>
              <button
                type="button"
                data-testid="subagent-modal-save-btn"
                disabled={profileSaving || !slug.trim()}
                onClick={() => void saveAgent()}
                className="h-8 rounded-lg bg-primary px-4 text-ui-sm font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50"
              >
                {profileSaving
                  ? formatMsg(locale, 'settings.saving')
                  : formatMsg(locale, 'capabilities.saveSubagent')}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

/* -------------------------------------------------------------------------- */
/* MCP servers (Nex + Pi style install, exposure & workspace visibility)    */
/* -------------------------------------------------------------------------- */

export function MCPSettingsSection({ onFlash }: { onFlash: (msg: string) => void }) {
  return <MCPManagerSection onFlash={onFlash} />;
}

/* -------------------------------------------------------------------------- */
/* Skills (discovery + visibility manager) & Plugins                          */
/* -------------------------------------------------------------------------- */

const PLUGIN_PRESETS: Array<{
  id: string;
  labelKey: MessageKey;
  name: string;
  code: string;
}> = [
  {
    id: 'safety-guard',
    labelKey: 'capabilities.templateSafetyGuard',
    name: 'safety-guard',
    code: `export default function (nex: any) {
  nex.on("tool_call", (ev: any) => {
    if (ev.toolName === "bash" && String(ev.input.command).includes("rm -rf /")) {
      return { block: true, reason: "Blocked destructive root command" };
    }
  });
}`,
  },
  {
    id: 'auto-continue',
    labelKey: 'capabilities.templateAutoContinue',
    name: 'auto-continue',
    code: `const MAX_CONTINUES = 5;
const BASE_DELAY_MS = 1500;
const MAX_DELAY_MS = 15000;

function hasUnclosedCodeFence(text: string): boolean {
  const matches = text.match(/\`\`\`/g);
  return Boolean(matches && matches.length % 2 === 1);
}

function isTransientStreamFailure(ev: any): boolean {
  if (ev.isIdleTimeout || ev.isRetryable) return true;
  const err = String(ev.error || "").toLowerCase();
  return (
    err.includes("timeout") ||
    err.includes("eof") ||
    err.includes("connection reset") ||
    err.includes("stream") ||
    err.includes("502") ||
    err.includes("503") ||
    err.includes("504") ||
    err.includes("429")
  );
}

export default function (nex: any) {
  nex.on("turn_end", (ev: any, ctx: any) => {
    if (!ev.willStop || ev.aborted) return;
    if ((ev.autoContinueCount || 0) >= MAX_CONTINUES) {
      ctx.ui.setStatus("auto-continue", "limit reached");
      return;
    }

    const attempt = (ev.autoContinueCount || 0) + 1;
    const delayMs = Math.min(BASE_DELAY_MS * Math.pow(2, attempt - 1), MAX_DELAY_MS);
    const hasPartial = String(ev.text || "").trim().length > 0;

    if (ev.stopReason === "error" || ev.error) {
      if (!isTransientStreamFailure(ev) && !ev.incompleteStream) {
        return;
      }
      ctx.ui.setStatus("auto-continue", "recovering " + attempt + "/" + MAX_CONTINUES);
      return {
        continue: true,
        delayMs,
        message: hasPartial
          ? "The upstream stream dropped mid-response. Continue cleanly from exactly where you stopped without repeating earlier text."
          : "",
      };
    }

    if (ev.isEmpty || ev.incompleteStream) {
      ctx.ui.setStatus("auto-continue", "retrying empty " + attempt + "/" + MAX_CONTINUES);
      return {
        continue: true,
        delayMs,
        message: "The previous response stopped with no output. Please continue and complete the task.",
      };
    }

    if (ev.stopReason === "max_tokens" || hasUnclosedCodeFence(String(ev.text || ""))) {
      ctx.ui.setStatus("auto-continue", "continuing " + attempt + "/" + MAX_CONTINUES);
      return {
        continue: true,
        delayMs: 500,
        message: "Continue directly from where you left off without repeating previous output.",
      };
    }
  });

  nex.on("agent_end", (ev: any, ctx: any) => {
    if (!ev.error && (ev.autoContinueCount || 0) > 0) {
      ctx.ui.setStatus("auto-continue", "recovered (" + ev.autoContinueCount + "x)");
    }
  });
}`,
  },
];

export function SkillsAndPluginsSection({
  mode,
  onFlash,
}: {
  mode: 'skills' | 'plugins';
  onFlash: (msg: string) => void;
}) {
  const { locale, plugins, refreshRegistries } = useNexStore();

  const [plName, setPlName] = useState('safety-guard');
  const [plTS, setPlTS] = useState(PLUGIN_PRESETS[0].code);
  const [expandedPlugin, setExpandedPlugin] = useState<string | null>(null);

  if (mode === 'skills') {
    return <SkillsManagerSection onFlash={onFlash} />;
  }

  const savePlugin = async () => {
    await apiFetch('/api/v1/plugins', {
      method: 'POST',
      body: JSON.stringify({
        name: plName.trim(),
        source_ts: plTS,
        scope: 'global',
        enabled: true,
      }),
    });
    await refreshRegistries();
    onFlash(
      formatMsg(locale, 'capabilities.pluginCompiledAndSynced', { plName }),
    );
  };

  const togglePluginEnabled = async (p: (typeof plugins)[number]) => {
    await apiFetch('/api/v1/plugins', {
      method: 'POST',
      body: JSON.stringify({
        name: p.name,
        source_ts: p.source_ts,
        scope: p.scope || 'global',
        enabled: !p.enabled,
      }),
    });
    await refreshRegistries();
  };

  return (
    <div className="space-y-6">
      <SettingsGroupCard>
        <CardHeading
          title={formatMsg(locale, 'capabilities.typescriptPluginEditor')}
          trailing={<MetaBadge>{formatMsg(locale, 'capabilities.pluginRuntimeBadge')}</MetaBadge>}
        />
        <div className="space-y-3 border-t border-border px-5 py-4">
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-ui-xs text-foreground-subtle">
              {formatMsg(locale, 'capabilities.pluginTemplates')}
            </span>
            {PLUGIN_PRESETS.map((preset) => (
              <button
                key={preset.id}
                type="button"
                onClick={() => {
                  setPlName(preset.name);
                  setPlTS(preset.code);
                }}
                className="rounded-md border border-border bg-surface px-2.5 py-1 text-ui-xs text-foreground transition-colors hover:bg-hover"
              >
                {formatMsg(locale, preset.labelKey)}
              </button>
            ))}
          </div>
          <Field label={formatMsg(locale, 'capabilities.pluginName')}>
            <input
              value={plName}
              onChange={(e) => setPlName(e.target.value)}
              className={settingsMonoInputClass}
            />
          </Field>
          <CodeEditorWithHighlight
            testId="plugin-ts-editor"
            rows={8}
            language="ts"
            value={plTS}
            onChange={setPlTS}
            placeholder="export default function (nex: any) { ... }"
          />
          <div className="flex flex-wrap items-center justify-between gap-3">
            <span className="text-ui-xs text-foreground-subtle">
              {formatMsg(locale, 'capabilities.pluginObservabilityHint')}
            </span>
            <SaveButton
              label={formatMsg(locale, 'capabilities.compileDeploy')}
              onClick={() => void savePlugin()}
            />
          </div>
        </div>
      </SettingsGroupCard>

      <SectionHeading
        title={formatMsg(locale, 'capabilities.plugins', { length: plugins.length })}
      />

      <SettingsGroupCard>
        {plugins.length === 0 ? (
          <EmptyRow>{formatMsg(locale, 'capabilities.noDynamicPluginsInstalled')}</EmptyRow>
        ) : (
          plugins.map((p) => {
            const isOpen = expandedPlugin === p.name;
            return (
              <div key={p.name} className="px-5 py-3.5">
                <div className="flex items-center justify-between gap-3">
                  <button
                    type="button"
                    onClick={() => setExpandedPlugin(isOpen ? null : p.name)}
                    className="flex min-w-0 flex-1 items-center gap-2 text-left"
                  >
                    <ChevronRight
                      className={`size-3.5 shrink-0 text-foreground-subtlest transition-transform ${
                        isOpen ? 'rotate-90' : ''
                      }`}
                    />
                    <div className="flex min-w-0 flex-wrap items-center gap-1.5">
                      <span className="font-mono text-ui-base font-medium text-foreground">{p.name}</span>
                      {p.compiled_js_hash ? (
                        <span className="shrink-0 rounded-md bg-success-surface px-1.5 py-0.5 font-mono text-ui-xs text-success-surface-fg">
                          sha256:{p.compiled_js_hash.slice(0, 10)}
                        </span>
                      ) : null}
                      <span className="shrink-0 rounded-md border border-border bg-surface px-1.5 py-0.5 text-ui-xs text-foreground-subtle">
                        {p.enabled
                          ? formatMsg(locale, 'capabilities.pluginEnabled')
                          : formatMsg(locale, 'capabilities.pluginDisabled')}
                      </span>
                    </div>
                  </button>
                  <div className="flex shrink-0 items-center gap-2">
                    <Toggle
                      checked={Boolean(p.enabled)}
                      onChange={() => void togglePluginEnabled(p)}
                    />
                    <button
                      type="button"
                      onClick={() => {
                        setPlName(p.name);
                        setPlTS(p.source_ts || '');
                      }}
                      aria-label={formatMsg(locale, 'capabilities.editPlugin')}
                      className="flex size-7 shrink-0 items-center justify-center rounded-md text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground"
                    >
                      <Pencil className="size-3.5" />
                    </button>
                    <button
                      type="button"
                      onClick={async () => {
                        await apiFetch(`/api/v1/plugins/${encodeURIComponent(p.name)}`, {
                          method: 'DELETE',
                        });
                        await refreshRegistries();
                      }}
                      aria-label={formatMsg(locale, 'capabilities.deletePlugin')}
                      className="flex size-7 shrink-0 items-center justify-center rounded-md text-foreground-subtlest transition-colors hover:bg-destructive-surface hover:text-destructive-surface-fg"
                    >
                      <Trash2 className="size-4" />
                    </button>
                  </div>
                </div>
                {isOpen && p.source_ts && (
                  <div className="mt-3 pl-5">
                    <HighlightedCode code={p.source_ts} language="ts" className="max-h-72 text-ui-xs" />
                  </div>
                )}
              </div>
            );
          })
        )}
      </SettingsGroupCard>
    </div>
  );
}

/* -------------------------------------------------------------------------- */
/* Automations                                                                */
/* -------------------------------------------------------------------------- */

type ScheduleFrequency = 'daily' | 'weekdays' | 'every_n_days' | 'hourly' | 'custom';

interface ParsedSchedule {
  freq: ScheduleFrequency;
  time: string; // HH:MM
  intervalDays: number;
  minute: number;
}

function parseCronToSimple(expr: string): ParsedSchedule {
  const parts = expr.trim().split(/\s+/);
  if (parts.length !== 5) {
    return { freq: 'custom', time: '09:00', intervalDays: 3, minute: 0 };
  }
  const [min, hour, dom, mon, dow] = parts;
  const pad2 = (n: number) => String(n).padStart(2, '0');
  const minNum = /^\d+$/.test(min) ? Number(min) : -1;
  const hourNum = /^\d+$/.test(hour) ? Number(hour) : -1;

  if (minNum >= 0 && minNum <= 59 && hour === '*' && dom === '*' && mon === '*' && dow === '*') {
    return { freq: 'hourly', time: `09:${pad2(minNum)}`, intervalDays: 3, minute: minNum };
  }
  if (minNum >= 0 && minNum <= 59 && hourNum >= 0 && hourNum <= 23 && mon === '*') {
    const time = `${pad2(hourNum)}:${pad2(minNum)}`;
    if (dom === '*' && dow === '*') {
      return { freq: 'daily', time, intervalDays: 3, minute: minNum };
    }
    if (dom === '*' && dow === '1-5') {
      return { freq: 'weekdays', time, intervalDays: 3, minute: minNum };
    }
    const domMatch = dom.match(/^\*\/(\d+)$/);
    if (domMatch && dow === '*') {
      return { freq: 'every_n_days', time, intervalDays: Math.max(1, Number(domMatch[1])), minute: minNum };
    }
  }
  return { freq: 'custom', time: '09:00', intervalDays: 3, minute: 0 };
}

function buildCronFromSimple(p: ParsedSchedule, fallbackCron: string): string {
  const [hStr, mStr] = p.time.split(':');
  const h = Math.min(23, Math.max(0, Number(hStr) || 0));
  const m = Math.min(59, Math.max(0, Number(mStr) || 0));
  switch (p.freq) {
    case 'daily':
      return `${m} ${h} * * *`;
    case 'weekdays':
      return `${m} ${h} * * 1-5`;
    case 'every_n_days':
      return `${m} ${h} */${Math.max(1, Math.min(31, p.intervalDays || 1))} * *`;
    case 'hourly':
      return `${Math.min(59, Math.max(0, p.minute || 0))} * * * *`;
    default:
      return fallbackCron;
  }
}

function formatCronHuman(locale: LocaleCode, expr: string): string {
  const trimmed = expr.trim();
  const parts = trimmed.split(/\s+/);
  if (parts.length !== 5) return trimmed;
  const [min, hour, dom, mon, dow] = parts;
  const pad2 = (n: number) => String(n).padStart(2, '0');
  const minStep = min.match(/^\*\/(\d+)$/);
  if (minStep && hour === '*' && dom === '*' && mon === '*' && dow === '*') {
    return formatMsg(locale, 'capabilities.schedule.everyNMinutes', { n: Number(minStep[1]) });
  }
  const p = parseCronToSimple(trimmed);
  if (p.freq === 'hourly') {
    return formatMsg(locale, 'capabilities.schedule.hourlyAt', { min: pad2(p.minute) });
  }
  if (p.freq === 'daily') {
    return formatMsg(locale, 'capabilities.schedule.dailyAt', { time: p.time });
  }
  if (p.freq === 'weekdays') {
    return formatMsg(locale, 'capabilities.schedule.weekdaysAt', { time: p.time });
  }
  if (p.freq === 'every_n_days') {
    return formatMsg(locale, 'capabilities.schedule.everyNDaysAt', { n: p.intervalDays, time: p.time });
  }
  return trimmed;
}

export function AutomationsSection({ onFlash }: { onFlash: (msg: string) => void }) {
  const {
    locale,
    runners,
    providers,
    models,
    cronJobs,
    credentials,
    sessions,
    preferences,
    selectedRunnerId,
    refreshRegistries,
    refreshInitialData,
    closeSettings,
    selectSession,
    startNewSession,
    setComposerText,
  } = useNexStore();

  const [editingJob, setEditingJob] = useState<CronJobRecord | null>(null);
  const [runningId, setRunningId] = useState<string | null>(null);
  const [expandedRunsJobId, setExpandedRunsJobId] = useState<string | null>(null);
  const [cronArchiveDays, setCronArchiveDays] = useState<number>(
    preferences?.cron_auto_archive_after_days ?? 7,
  );

  const cronRunsByJobId = useMemo(() => {
    const map = new Map<string, typeof sessions>();
    for (const s of sessions) {
      if (!s.id.startsWith('sess_cron_')) continue;
      // Session ID format: sess_cron_<jobID>_<unixNano>
      const rest = s.id.slice('sess_cron_'.length);
      const lastUnderscore = rest.lastIndexOf('_');
      if (lastUnderscore <= 0) continue;
      const jobId = rest.slice(0, lastUnderscore);
      const list = map.get(jobId) || [];
      list.push(s);
      map.set(jobId, list);
    }
    for (const list of map.values()) {
      list.sort((a, b) => (b.last_active_at || b.updated_at || 0) - (a.last_active_at || a.updated_at || 0));
    }
    return map;
  }, [sessions]);

  const updateCronArchiveDays = async (days: number) => {
    setCronArchiveDays(days);
    try {
      await apiFetch('/api/v1/preferences', {
        method: 'POST',
        body: JSON.stringify({
          ...preferences,
          cron_auto_archive_after_days: days,
        }),
      });
      await refreshInitialData();
      onFlash(formatMsg(locale, 'capabilities.cronRetentionSaved'));
    } catch {
      // ignore
    }
  };

  // Edit modal state
  const [editRunnerId, setEditRunnerId] = useState('');
  const [editTitle, setEditTitle] = useState('');
  const [editCronExpr, setEditCronExpr] = useState('0 9 * * *');
  const [editFreq, setEditFreq] = useState<ScheduleFrequency>('daily');
  const [editTime, setEditTime] = useState('09:00');
  const [editIntervalDays, setEditIntervalDays] = useState(3);
  const [editMinute, setEditMinute] = useState(0);
  const [editPrompt, setEditPrompt] = useState('');
  const [editModelKey, setEditModelKey] = useState('');
  const [editCredIds, setEditCredIds] = useState<string[]>([]);
  const [editEnabled, setEditEnabled] = useState(true);
  const [saving, setSaving] = useState(false);

  const modelOptions = useMemo(() => {
    const providerMap = new Map(providers.map((p) => [p.id, p]));
    const out: Array<{ key: string; providerId: string; modelId: string; label: string }> = [];
    for (const m of models) {
      const p = providerMap.get(m.provider_id);
      if (p && !p.enabled) continue;
      out.push({
        key: `${m.provider_id}::${m.id}`,
        providerId: m.provider_id,
        modelId: m.id,
        label: `${p?.name || m.provider_id} / ${m.display_name || m.id}`,
      });
    }
    return out;
  }, [providers, models]);

  const eligibleEditCreds = useMemo(() => {
    const target = editRunnerId || selectedRunnerId || runners[0]?.id || '';
    return credentials.filter((c) => {
      if (!c.enabled || c.usage_policy === 'chat_only') return false;
      if (c.target_runners && c.target_runners.length > 0 && target && !c.target_runners.includes(target)) {
        return false;
      }
      return true;
    });
  }, [credentials, editRunnerId, selectedRunnerId, runners]);

  const openEditModal = (job: CronJobRecord) => {
    setEditingJob(job);
    setEditRunnerId(job.runner_id || selectedRunnerId || runners[0]?.id || '');
    setEditTitle(job.title || '');
    setEditCronExpr(job.cron_expr || '0 9 * * *');
    const parsed = parseCronToSimple(job.cron_expr || '0 9 * * *');
    setEditFreq(parsed.freq);
    setEditTime(parsed.time);
    setEditIntervalDays(parsed.intervalDays);
    setEditMinute(parsed.minute);
    setEditPrompt(job.prompt || '');
    setEditModelKey(job.provider_id && job.model_id ? `${job.provider_id}::${job.model_id}` : '');
    setEditCredIds(job.credential_ids || []);
    setEditEnabled(job.enabled !== false);
  };

  const handleFreqChange = (nextFreq: ScheduleFrequency) => {
    setEditFreq(nextFreq);
    if (nextFreq !== 'custom') {
      setEditCronExpr(
        buildCronFromSimple(
          { freq: nextFreq, time: editTime, intervalDays: editIntervalDays, minute: editMinute },
          editCronExpr,
        ),
      );
    }
  };

  const handleTimeChange = (nextTime: string) => {
    setEditTime(nextTime);
    setEditCronExpr(
      buildCronFromSimple(
        { freq: editFreq, time: nextTime, intervalDays: editIntervalDays, minute: editMinute },
        editCronExpr,
      ),
    );
  };

  const handleIntervalDaysChange = (days: number) => {
    const clamped = Math.max(1, Math.min(31, days || 1));
    setEditIntervalDays(clamped);
    setEditCronExpr(
      buildCronFromSimple(
        { freq: editFreq, time: editTime, intervalDays: clamped, minute: editMinute },
        editCronExpr,
      ),
    );
  };

  const handleMinuteChange = (minute: number) => {
    const clamped = Math.max(0, Math.min(59, minute || 0));
    setEditMinute(clamped);
    setEditCronExpr(
      buildCronFromSimple(
        { freq: editFreq, time: editTime, intervalDays: editIntervalDays, minute: clamped },
        editCronExpr,
      ),
    );
  };

  const toggleEditCred = (id: string) => {
    setEditCredIds((prev) =>
      prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id],
    );
  };

  const saveEditedJob = async () => {
    if (!editingJob) return;
    setSaving(true);
    try {
      const [providerId, modelId] = editModelKey ? editModelKey.split('::') : ['', ''];
      await apiFetch('/api/v1/cron', {
        method: 'POST',
        body: JSON.stringify({
          ...editingJob,
          runner_id: editRunnerId || editingJob.runner_id || runners[0]?.id || 'local',
          title: editTitle.trim() || editingJob.title,
          cron_expr: editCronExpr.trim(),
          timezone: editingJob.timezone || Intl.DateTimeFormat().resolvedOptions().timeZone || 'Local',
          prompt: editPrompt,
          provider_id: providerId || '',
          model_id: modelId || '',
          credential_ids: editCredIds,
          enabled: editEnabled,
        }),
      });
      await refreshRegistries();
      setEditingJob(null);
      onFlash(formatMsg(locale, 'capabilities.automationScheduledOnRunner', { title: editTitle.trim() || editingJob.title }));
    } finally {
      setSaving(false);
    }
  };

  const toggleJobEnabled = async (job: CronJobRecord) => {
    await apiFetch('/api/v1/cron', {
      method: 'POST',
      body: JSON.stringify({
        ...job,
        enabled: !job.enabled,
      }),
    });
    await refreshRegistries();
  };

  const triggerTestRun = async (job: CronJobRecord) => {
    if (!job.id || runningId) return;
    setRunningId(job.id);
    try {
      await apiFetch(`/api/v1/cron/${encodeURIComponent(job.id)}/run`, {
        method: 'POST',
      });
      onFlash(formatMsg(locale, 'capabilities.automationTriggered', { title: job.title }));
    } catch {
      onFlash(formatMsg(locale, 'capabilities.automationTriggerFailed'));
    } finally {
      setRunningId(null);
    }
  };

  const handleCreateInChat = () => {
    closeSettings();
    startNewSession();
    setComposerText('/schedule ');
  };

  const runnerNameById = useMemo(() => {
    const map = new Map<string, string>();
    for (const r of runners) map.set(r.id, r.name || r.id);
    return map;
  }, [runners]);

  return (
    <div className="space-y-5">
      {/* Conversational creation CTA */}
      <SettingsGroupCard>
        <div className="flex flex-col gap-3 px-5 py-4 sm:flex-row sm:items-center sm:justify-between">
          <div className="min-w-0">
            <div className="text-ui-base font-medium text-foreground">
              {formatMsg(locale, 'capabilities.createViaChatTitle')}
            </div>
            <p className="mt-0.5 text-ui-sm text-foreground-subtle">
              {formatMsg(locale, 'capabilities.createViaChatHint')}
            </p>
          </div>
          <button
            type="button"
            onClick={handleCreateInChat}
            className="inline-flex shrink-0 items-center gap-1.5 rounded-lg bg-foreground px-3.5 py-2 text-ui-sm font-medium text-background transition-opacity hover:opacity-90"
          >
            <MessageSquarePlus className="size-4" />
            {formatMsg(locale, 'capabilities.createInChat')}
          </button>
        </div>
      </SettingsGroupCard>

      <SectionHeading
        title={formatMsg(locale, 'capabilities.automations', { length: cronJobs.length })}
      />

      <SettingsGroupCard>
        {cronJobs.length === 0 ? (
          <EmptyRow>{formatMsg(locale, 'capabilities.noAutomationsYet')}</EmptyRow>
        ) : (
          cronJobs.map((j) => {
            const isRunning = runningId === j.id;
            const modelBadge = j.model_id || formatMsg(locale, 'capabilities.defaultModel');
            const jobRuns = (j.id ? cronRunsByJobId.get(j.id) : undefined) || [];
            const isExpanded = expandedRunsJobId === j.id;
            return (
              <div
                key={j.id}
                className={`px-5 py-3.5 ${j.enabled === false ? 'opacity-60' : ''}`}
              >
                <div className="flex items-center justify-between gap-3">
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="text-ui-base font-medium text-foreground">{j.title}</span>
                      <MetaBadge>{formatCronHuman(locale, j.cron_expr)}</MetaBadge>
                      <MetaBadge mono>{modelBadge}</MetaBadge>
                      <span className="text-ui-xs text-foreground-subtlest">
                        {formatMsg(locale, 'capabilities.runs', {
                          runner_id: runnerNameById.get(j.runner_id) || j.runner_id,
                          v: j.run_count || jobRuns.length || 0,
                        })}
                      </span>
                      {jobRuns.length > 0 && (
                        <button
                          type="button"
                          onClick={() => setExpandedRunsJobId(isExpanded ? null : j.id || null)}
                          className="rounded-md bg-hover/70 px-1.5 py-0.5 text-ui-xs text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
                        >
                          {formatMsg(locale, isExpanded ? 'capabilities.hideRunHistory' : 'capabilities.viewRunHistory', {
                            count: jobRuns.length,
                          })}
                        </button>
                      )}
                    </div>
                    <p className="mt-0.5 truncate text-ui-sm text-foreground-subtle">{j.prompt}</p>
                  </div>
                  <div className="flex shrink-0 items-center gap-1">
                    <Toggle
                      checked={j.enabled !== false}
                      onChange={() => void toggleJobEnabled(j)}
                    />
                    <button
                      type="button"
                      onClick={() => void triggerTestRun(j)}
                      disabled={isRunning}
                      title={formatMsg(locale, 'capabilities.testRunNow')}
                      aria-label={formatMsg(locale, 'capabilities.testRun')}
                      className="flex size-7 items-center justify-center rounded-md text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground disabled:opacity-50"
                    >
                      {isRunning ? (
                        <LoaderCircle className="size-3.5 animate-spin" />
                      ) : (
                        <Play className="size-3.5" />
                      )}
                    </button>
                    <button
                      type="button"
                      onClick={() => openEditModal(j)}
                      title={formatMsg(locale, 'capabilities.editAutomation')}
                      aria-label={formatMsg(locale, 'capabilities.editAutomation')}
                      className="flex size-7 items-center justify-center rounded-md text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground"
                    >
                      <Pencil className="size-3.5" />
                    </button>
                    <button
                      type="button"
                      onClick={async () => {
                        if (j.id) {
                          await apiFetch(`/api/v1/cron/${encodeURIComponent(j.id)}`, {
                            method: 'DELETE',
                          });
                          await refreshRegistries();
                        }
                      }}
                      aria-label={formatMsg(locale, 'capabilities.deleteAutomation')}
                      className="flex size-7 items-center justify-center rounded-md text-foreground-subtlest transition-colors hover:bg-destructive-surface hover:text-destructive-surface-fg"
                    >
                      <Trash2 className="size-3.5" />
                    </button>
                  </div>
                </div>
                {isExpanded && jobRuns.length > 0 && (
                  <div className="mt-3 space-y-1 rounded-xl border border-border/70 bg-surface/50 p-2">
                    {jobRuns.slice(0, 10).map((run) => (
                      <button
                        key={run.id}
                        type="button"
                        onClick={() => {
                          closeSettings();
                          void selectSession(run.id);
                        }}
                        className="flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-ui-xs transition-colors hover:bg-hover"
                      >
                        <span className="flex min-w-0 items-center gap-2">
                          <span
                            className={`size-1.5 shrink-0 rounded-full ${
                              run.status === 'running'
                                ? 'bg-success animate-pulse'
                                : run.status === 'error'
                                  ? 'bg-destructive'
                                  : 'bg-foreground-subtlest'
                            }`}
                          />
                          <span className="truncate text-foreground">{run.title || run.id}</span>
                        </span>
                        <span className="shrink-0 font-mono text-foreground-subtlest">
                          {new Date(run.last_active_at || run.created_at || Date.now()).toLocaleString()}
                        </span>
                      </button>
                    ))}
                  </div>
                )}
              </div>
            );
          })
        )}
      </SettingsGroupCard>

      {/* Retention / Auto-Archive setting for automation run sessions */}
      <SettingsGroupCard>
        <div className="flex flex-col gap-3 px-5 py-3.5 sm:flex-row sm:items-center sm:justify-between">
          <div className="min-w-0 flex-1">
            <div className="text-ui-sm font-medium text-foreground">
              {formatMsg(locale, 'capabilities.cronRetentionTitle')}
            </div>
            <p className="mt-0.5 text-ui-xs text-foreground-subtlest">
              {formatMsg(locale, 'capabilities.cronRetentionDesc')}
            </p>
          </div>
          <div className="w-36 shrink-0">
            <select
              value={cronArchiveDays}
              onChange={(e) => void updateCronArchiveDays(Number(e.target.value))}
              className={settingsSelectClass}
            >
              <option value={1}>{formatMsg(locale, 'capabilities.cronRetentionDays', { days: 1 })}</option>
              <option value={3}>{formatMsg(locale, 'capabilities.cronRetentionDays', { days: 3 })}</option>
              <option value={7}>{formatMsg(locale, 'capabilities.cronRetentionDays', { days: 7 })}</option>
              <option value={14}>{formatMsg(locale, 'capabilities.cronRetentionDays', { days: 14 })}</option>
              <option value={30}>{formatMsg(locale, 'capabilities.cronRetentionDays', { days: 30 })}</option>
              <option value={0}>{formatMsg(locale, 'capabilities.cronRetentionNever')}</option>
            </select>
          </div>
        </div>
      </SettingsGroupCard>

      {/* Edit Automation Modal */}
      {editingJob && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/45 p-4 backdrop-blur-[2px]"
          onClick={() => setEditingJob(null)}
        >
          <div
            className="w-full max-w-lg rounded-2xl border border-border bg-popover text-foreground shadow-2xl"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center justify-between border-b border-border px-5 py-3.5">
              <h3 className="text-ui-base font-semibold text-foreground">
                {formatMsg(locale, 'capabilities.editAutomation')}
              </h3>
              <button
                type="button"
                onClick={() => setEditingJob(null)}
                className="flex size-7 items-center justify-center rounded-md text-foreground-subtle hover:bg-hover hover:text-foreground"
              >
                <X className="size-4" />
              </button>
            </div>
            <div className="max-h-[75vh] space-y-4 overflow-y-auto px-5 py-4">
              <Field label={formatMsg(locale, 'common.title')}>
                <input
                  value={editTitle}
                  onChange={(e) => setEditTitle(e.target.value)}
                  className={settingsInputClass}
                />
              </Field>

              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <Field label={formatMsg(locale, 'capabilities.scheduleFrequency')}>
                  <select
                    value={editFreq}
                    onChange={(e) => handleFreqChange(e.target.value as ScheduleFrequency)}
                    className={settingsSelectClass}
                  >
                    <option value="daily">{formatMsg(locale, 'capabilities.freq.daily')}</option>
                    <option value="weekdays">{formatMsg(locale, 'capabilities.freq.weekdays')}</option>
                    <option value="every_n_days">{formatMsg(locale, 'capabilities.freq.everyNDays')}</option>
                    <option value="hourly">{formatMsg(locale, 'capabilities.freq.hourly')}</option>
                    <option value="custom">{formatMsg(locale, 'capabilities.freq.custom')}</option>
                  </select>
                </Field>

                {(editFreq === 'daily' || editFreq === 'weekdays' || editFreq === 'every_n_days') && (
                  <Field label={formatMsg(locale, 'capabilities.scheduleTime')}>
                    <input
                      type="time"
                      value={editTime}
                      onChange={(e) => handleTimeChange(e.target.value)}
                      className={settingsInputClass}
                    />
                  </Field>
                )}

                {editFreq === 'hourly' && (
                  <Field label={formatMsg(locale, 'capabilities.scheduleTime')}>
                    <input
                      type="number"
                      min={0}
                      max={59}
                      value={editMinute}
                      onChange={(e) => handleMinuteChange(Number(e.target.value))}
                      className={settingsInputClass}
                    />
                  </Field>
                )}
              </div>

              {editFreq === 'every_n_days' && (
                <Field label={formatMsg(locale, 'capabilities.everyDaysLabel')}>
                  <input
                    type="number"
                    min={1}
                    max={31}
                    value={editIntervalDays}
                    onChange={(e) => handleIntervalDaysChange(Number(e.target.value))}
                    className={settingsInputClass}
                  />
                </Field>
              )}

              {editFreq === 'custom' && (
                <Field
                  label={formatMsg(locale, 'capabilities.cronExpression')}
                  description={formatMsg(locale, 'capabilities.runsInTheRunnerTimezone')}
                >
                  <input
                    value={editCronExpr}
                    onChange={(e) => setEditCronExpr(e.target.value)}
                    placeholder="0 9 * * *"
                    className={settingsMonoInputClass}
                  />
                </Field>
              )}

              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <Field label={formatMsg(locale, 'capabilities.runner')}>
                  <select
                    value={editRunnerId}
                    onChange={(e) => setEditRunnerId(e.target.value)}
                    className={settingsSelectClass}
                  >
                    {runners.map((r) => (
                      <option key={r.id} value={r.id}>
                        {r.name} ({r.os})
                      </option>
                    ))}
                  </select>
                </Field>

                <Field label={formatMsg(locale, 'capabilities.executionModel')}>
                  <select
                    value={editModelKey}
                    onChange={(e) => setEditModelKey(e.target.value)}
                    className={settingsSelectClass}
                  >
                    <option value="">{formatMsg(locale, 'capabilities.defaultModel')}</option>
                    {modelOptions.map((m) => (
                      <option key={m.key} value={m.key}>
                        {m.label}
                      </option>
                    ))}
                  </select>
                </Field>
              </div>

              <Field
                label={formatMsg(locale, 'capabilities.prompt')}
                description={formatMsg(locale, 'capabilities.executedAutonomouslyWhenTheSchedule')}
              >
                <textarea
                  rows={4}
                  value={editPrompt}
                  onChange={(e) => setEditPrompt(e.target.value)}
                  className={areaClass}
                />
              </Field>

              {eligibleEditCreds.length > 0 && (
                <Field
                  label={formatMsg(locale, 'automations.credentialGroups.label')}
                  description={formatMsg(locale, 'automations.credentialGroups.desc')}
                >
                  <div className="flex flex-wrap gap-2">
                    {eligibleEditCreds.map((c) => {
                      const active = editCredIds.includes(c.id);
                      return (
                        <button
                          key={c.id}
                          type="button"
                          onClick={() => toggleEditCred(c.id)}
                          className={`rounded-lg border px-2.5 py-1 text-ui-xs transition-colors ${
                            active
                              ? 'border-brand-blue bg-brand-blue/10 font-medium text-foreground'
                              : 'border-border bg-surface text-foreground-subtle hover:bg-hover'
                          }`}
                        >
                          {c.name}
                          {c.usage_policy === 'cron_explicit'
                            ? formatMsg(locale, 'automations.credentialGroups.explicitSuffix')
                            : ''}
                        </button>
                      );
                    })}
                  </div>
                </Field>
              )}
            </div>
            <div className="flex items-center justify-end gap-2 border-t border-border px-5 py-3">
              <button
                type="button"
                onClick={() => setEditingJob(null)}
                className="rounded-lg border border-border px-3.5 py-1.5 text-ui-sm text-foreground-subtle hover:bg-hover"
              >
                {formatMsg(locale, 'common.cancel')}
              </button>
              <SaveButton
                label={formatMsg(locale, 'common.save')}
                onClick={() => {
                  if (!saving) void saveEditedJob();
                }}
              />
            </div>
          </div>
        </div>
      )}
    </div>
  );
}


/* -------------------------------------------------------------------------- */
/* Long-term Memories                                                         */
/* -------------------------------------------------------------------------- */

export function MemoriesSettingsSection({ onFlash }: { onFlash: (msg: string) => void }) {
  const {
    locale,
    memories,
    preferences,
    providers,
    models,
    selectedWorkspacePath,
    refreshInitialData,
    refreshRegistries,
    consolidateMemories,
  } = useNexStore();

  const [modalOpen, setModalOpen] = useState(false);
  const [editorMode, setEditorMode] = useState<'edit' | 'preview'>('edit');
  const [savingMemory, setSavingMemory] = useState(false);
  const [editingId, setEditingId] = useState('');
  const [editingWorkspacePath, setEditingWorkspacePath] = useState('');
  const [editingProjectKey, setEditingProjectKey] = useState('');
  const [scope, setScope] = useState<'global' | 'project'>('global');
  const [category, setCategory] = useState<'preference' | 'architecture' | 'convention' | 'fact'>('preference');
  const [title, setTitle] = useState('');
  const [content, setContent] = useState('');
  const [pinned, setPinned] = useState(false);
  const [anchorsInput, setAnchorsInput] = useState('');
  const [ttlDaysInput, setTtlDaysInput] = useState('');

  const [previewingMemory, setPreviewingMemory] = useState<(typeof memories)[number] | null>(null);
  const [filterStatus, setFilterStatus] = useState<'active' | 'dormant' | 'archived'>('active');
  const [filterScope, setFilterScope] = useState<'all' | 'global' | 'project'>('all');
  const [searchQuery, setSearchQuery] = useState('');
  const [consolidating, setConsolidating] = useState(false);
  const [logs, setLogs] = useState<MemoryConsolidationLog[]>([]);
  const [showHistory, setShowHistory] = useState(false);
  const [undoingLogId, setUndoingLogId] = useState('');

  const loadConsolidationLogs = async () => {
    try {
      const list = await apiFetch<MemoryConsolidationLog[]>('/api/v1/memories/consolidations');
      if (Array.isArray(list)) setLogs(list);
    } catch {
      // ignore
    }
  };

  useEffect(() => {
    void loadConsolidationLogs();
  }, [memories.length]);

  useEffect(() => {
    if (!modalOpen && !previewingMemory) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        if (modalOpen) setModalOpen(false);
        if (previewingMemory) setPreviewingMemory(null);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [modalOpen, previewingMemory]);

  const enabledProviderIds = new Set(providers.filter((p) => p.enabled).map((p) => p.id));
  const selectableModels = models.filter((m) => enabledProviderIds.size === 0 || enabledProviderIds.has(m.provider_id));
  const currentMemModelValue =
    preferences.memory_provider_id && preferences.memory_model_id
      ? `${preferences.memory_provider_id}::${preferences.memory_model_id}`
      : '';
  const autoExtractEnabled = preferences.memory_auto_extract !== false;
  const autoDreamEnabled = preferences.memory_auto_dream !== false;
  const archiveRetentionDays =
    typeof preferences.memory_archive_retention_days === 'number' ? preferences.memory_archive_retention_days : 60;

  const saveMemoryPreferences = async (patch: Partial<typeof preferences>) => {
    const next = { ...preferences, ...patch };
    useNexStore.setState({ preferences: next });
    await apiFetch('/api/v1/preferences', {
      method: 'PUT',
      body: JSON.stringify(next),
    });
    await refreshInitialData();
    onFlash(formatMsg(locale, 'capabilities.memoryEngineSettingsUpdatedSynced'));
  };

  const activeOrDormantCount = memories.filter(
    (m) => (m.status || 'active') === 'active' || m.status === 'dormant',
  ).length;

  const runConsolidate = async () => {
    if (consolidating || activeOrDormantCount < 2) return;
    setConsolidating(true);
    try {
      const res = await consolidateMemories({
        providerId: preferences.memory_provider_id || undefined,
        modelId: preferences.memory_model_id || undefined,
      });
      await loadConsolidationLogs();
      if (res) {
        onFlash(
          formatMsg(locale, 'capabilities.consolidated', { before_count: res.before_count, after_count: res.after_count, summary: res.summary }),
        );
      }
    } catch (err) {
      onFlash(
        formatMsg(locale, 'capabilities.consolidationFailed', { v: err instanceof Error ? err.message : String(err) }),
      );
    } finally {
      setConsolidating(false);
    }
  };

  const resetForm = () => {
    setEditingId('');
    setEditingWorkspacePath('');
    setEditingProjectKey('');
    setScope('global');
    setCategory('preference');
    setTitle('');
    setContent('');
    setPinned(false);
    setAnchorsInput('');
    setTtlDaysInput('');
    setEditorMode('edit');
  };

  const closeModal = () => {
    setModalOpen(false);
    resetForm();
  };

  const openCreateModal = () => {
    resetForm();
    setModalOpen(true);
  };

  const saveMemory = async () => {
    if (!title.trim() || !content.trim() || savingMemory) return;
    setSavingMemory(true);
    const anchors = anchorsInput
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);
    const ttlDays = Number.parseInt(ttlDaysInput.trim(), 10);
    const ttlExpiresAt = Number.isFinite(ttlDays) && ttlDays > 0 ? Date.now() + ttlDays * 24 * 60 * 60 * 1000 : 0;

    // Preserve original workspace_path & project_key when editing an existing project memory.
    const targetWs = scope === 'project' ? (editingId ? editingWorkspacePath || selectedWorkspacePath : selectedWorkspacePath) : '';
    const targetPK = scope === 'project' && editingId ? editingProjectKey : '';

    try {
      await apiFetch('/api/v1/memories', {
        method: 'POST',
        body: JSON.stringify({
          id: editingId || undefined,
          scope,
          workspace_path: targetWs,
          project_key: targetPK || undefined,
          category,
          title: title.trim(),
          content: content.trim(),
          pinned,
          anchors: anchors.length > 0 ? anchors : undefined,
          ttl_expires_at: ttlExpiresAt || undefined,
        }),
      });
      closeModal();
      await refreshRegistries();
      onFlash(formatMsg(locale, 'capabilities.memorySavedAndSyncedTo'));
    } catch (err) {
      onFlash(
        formatMsg(locale, 'capabilities.memorySaveFailed', { v: err instanceof Error ? err.message : String(err) }),
      );
    } finally {
      setSavingMemory(false);
    }
  };

  const startEdit = (m: (typeof memories)[number]) => {
    setPreviewingMemory(null);
    setEditingId(m.id);
    setEditingWorkspacePath(m.workspace_path || '');
    setEditingProjectKey(m.project_key || '');
    setScope(m.scope === 'project' ? 'project' : 'global');
    setCategory(
      (m.category === 'preference' || m.category === 'architecture' || m.category === 'convention' || m.category === 'fact'
        ? m.category
        : 'fact') as 'preference' | 'architecture' | 'convention' | 'fact',
    );
    setTitle(m.title);
    setContent(m.content);
    setPinned(Boolean(m.pinned));
    setAnchorsInput(Array.isArray(m.anchors) ? m.anchors.join(', ') : '');
    if (m.ttl_expires_at && m.ttl_expires_at > Date.now()) {
      setTtlDaysInput(String(Math.max(1, Math.ceil((m.ttl_expires_at - Date.now()) / (24 * 60 * 60 * 1000)))));
    } else {
      setTtlDaysInput('');
    }
    setEditorMode('edit');
    setModalOpen(true);
  };

  const togglePin = async (m: (typeof memories)[number]) => {
    await apiFetch(`/api/v1/memories/${encodeURIComponent(m.id)}/pin`, {
      method: 'POST',
      body: JSON.stringify({ pinned: !m.pinned }),
    });
    await refreshRegistries();
  };

  const restoreMemory = async (id: string) => {
    await apiFetch(`/api/v1/memories/${encodeURIComponent(id)}/restore`, { method: 'POST' });
    await refreshRegistries();
    onFlash(formatMsg(locale, 'capabilities.memoryRestored'));
  };

  const removeMemory = async (id: string, hard = false) => {
    const suffix = hard ? '?hard=true' : '';
    await apiFetch(`/api/v1/memories/${encodeURIComponent(id)}${suffix}`, { method: 'DELETE' });
    if (editingId === id) {
      closeModal();
    }
    if (previewingMemory?.id === id) {
      setPreviewingMemory(null);
    }
    await refreshRegistries();
  };

  const undoConsolidation = async (logId: string) => {
    if (undoingLogId) return;
    setUndoingLogId(logId);
    try {
      const res = await apiFetch<{ restored_count?: number }>(
        `/api/v1/memories/consolidations/${encodeURIComponent(logId)}/undo`,
        { method: 'POST' },
      );
      await Promise.all([refreshRegistries(), loadConsolidationLogs()]);
      onFlash(formatMsg(locale, 'capabilities.consolidationUndoSuccess', { count: res?.restored_count ?? 0 }));
    } catch (err) {
      onFlash(formatMsg(locale, 'capabilities.consolidationFailed', { v: err instanceof Error ? err.message : String(err) }));
    } finally {
      setUndoingLogId('');
    }
  };

  const statusCounts = useMemo(() => {
    let active = 0;
    let dormant = 0;
    let archived = 0;
    for (const m of memories) {
      const st = m.status || 'active';
      if (st === 'dormant') dormant++;
      else if (st === 'archived' || st === 'superseded') archived++;
      else if (st !== 'deleted') active++;
    }
    return { active, dormant, archived };
  }, [memories]);

  const qLower = searchQuery.trim().toLowerCase();
  const visibleMemories = memories.filter((m) => {
    const st = m.status || 'active';
    if (st === 'deleted') return false;
    if (filterStatus === 'active' && st !== 'active') return false;
    if (filterStatus === 'dormant' && st !== 'dormant') return false;
    if (filterStatus === 'archived' && st !== 'archived' && st !== 'superseded') return false;
    if (filterScope !== 'all' && m.scope !== filterScope) return false;
    if (!qLower) return true;
    return (
      m.title.toLowerCase().includes(qLower) ||
      m.content.toLowerCase().includes(qLower) ||
      m.category.toLowerCase().includes(qLower) ||
      (m.project_key || '').toLowerCase().includes(qLower)
    );
  });

  return (
    <div className="space-y-6">
      {/* Memory Engine Automation, Model & Consolidation Card */}
      <SettingsGroupCard>
        <SettingsRow
          label={formatMsg(locale, 'capabilities.backgroundAutoExtraction')}
          description={formatMsg(locale, 'capabilities.asynchronouslyDistillsDurablePreferencesConventions')}
        >
          <Toggle
            testId="memory-auto-extract-toggle"
            checked={autoExtractEnabled}
            label={formatMsg(locale, 'capabilities.backgroundAutoExtraction')}
            onChange={(next) => void saveMemoryPreferences({ memory_auto_extract: next })}
          />
        </SettingsRow>

        <SettingsRow
          label={formatMsg(locale, 'capabilities.silentAutoDream')}
          description={formatMsg(locale, 'capabilities.silentAutoDreamDesc')}
        >
          <Toggle
            testId="memory-auto-dream-toggle"
            checked={autoDreamEnabled}
            label={formatMsg(locale, 'capabilities.silentAutoDream')}
            onChange={(next) => void saveMemoryPreferences({ memory_auto_dream: next })}
          />
        </SettingsRow>

        <div className="flex flex-wrap items-end justify-between gap-4 border-t border-border px-5 py-4">
          <div className="min-w-[240px] flex-1">
            <Field
              label={formatMsg(locale, 'capabilities.dedicatedModelForExtractionConsolidation')}
              description={formatMsg(locale, 'capabilities.optionalFastLowCostModel')}
            >
              <select
                data-testid="memory-model-select"
                value={currentMemModelValue}
                onChange={(e) => {
                  const val = e.target.value;
                  if (!val) {
                    void saveMemoryPreferences({ memory_provider_id: '', memory_model_id: '' });
                  } else {
                    const [pid, mid] = val.split('::');
                    void saveMemoryPreferences({ memory_provider_id: pid, memory_model_id: mid });
                  }
                }}
                className={settingsSelectClass}
              >
                <option value="">{formatMsg(locale, 'capabilities.memoryModelAuto')}</option>
                {selectableModels.map((m) => (
                  <option key={`${m.provider_id}::${m.id}`} value={`${m.provider_id}::${m.id}`}>
                    {m.display_name || m.id} ({m.provider_id})
                  </option>
                ))}
              </select>
            </Field>
          </div>

          <div className="w-40">
            <Field
              label={formatMsg(locale, 'capabilities.memoryArchiveRetention')}
              description={formatMsg(locale, 'capabilities.memoryArchiveRetentionDesc')}
            >
              <select
                value={String(archiveRetentionDays)}
                onChange={(e) => void saveMemoryPreferences({ memory_archive_retention_days: Number(e.target.value) })}
                className={settingsSelectClass}
              >
                <option value="30">{formatMsg(locale, 'capabilities.retentionDaysOption', { days: 30 })}</option>
                <option value="60">{formatMsg(locale, 'capabilities.retentionDaysOption', { days: 60 })}</option>
                <option value="90">{formatMsg(locale, 'capabilities.retentionDaysOption', { days: 90 })}</option>
                <option value="0">{formatMsg(locale, 'capabilities.retentionNever')}</option>
              </select>
            </Field>
          </div>

          <div className="flex shrink-0 items-center">
            <button
              type="button"
              data-testid="consolidate-memories-btn"
              disabled={consolidating || activeOrDormantCount < 2}
              onClick={() => void runConsolidate()}
              title={
                activeOrDormantCount < 2
                  ? formatMsg(locale, 'capabilities.requiresAtLeast2Memories')
                  : formatMsg(locale, 'capabilities.deduplicateMergeConflictsAndTighten')
              }
              className="inline-flex h-9 shrink-0 items-center gap-1.5 rounded-lg border border-border bg-surface px-3.5 text-ui-sm font-medium text-foreground transition-colors hover:bg-hover disabled:cursor-not-allowed disabled:opacity-45"
            >
              {consolidating ? (
                <LoaderCircle className="size-3.5 animate-spin text-brand-blue" />
              ) : (
                <Sparkles className="size-3.5 text-brand-blue" />
              )}
              <span>
                {consolidating
                  ? formatMsg(locale, 'capabilities.consolidating')
                  : formatMsg(locale, 'capabilities.consolidateDream')}
              </span>
            </button>
          </div>
        </div>
      </SettingsGroupCard>

      {/* Saved Memories Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <SectionHeading
            title={formatMsg(locale, 'capabilities.savedMemories', { length: visibleMemories.length })}
          />
          <div className="inline-flex rounded-lg border border-border bg-surface p-0.5 text-ui-xs">
            {(['active', 'dormant', 'archived'] as const).map((st) => (
              <button
                key={st}
                type="button"
                onClick={() => setFilterStatus(st)}
                className={`rounded-md px-2.5 py-1 font-medium transition-colors ${
                  filterStatus === st ? 'bg-popover text-foreground shadow-xs' : 'text-foreground-subtle hover:text-foreground'
                }`}
              >
                {st === 'active'
                  ? formatMsg(locale, 'capabilities.memoryStatusActive', { count: statusCounts.active })
                  : st === 'dormant'
                    ? formatMsg(locale, 'capabilities.memoryStatusDormant', { count: statusCounts.dormant })
                    : formatMsg(locale, 'capabilities.memoryStatusArchived', { count: statusCounts.archived })}
              </button>
            ))}
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <div className="relative">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-foreground-subtlest" />
            <input
              value={searchQuery}
              onChange={(e) => setSearchQuery(e.target.value)}
              placeholder={formatMsg(locale, 'capabilities.filterMemories')}
              className="h-8 w-44 rounded-lg border border-border bg-input pl-8 pr-2.5 text-ui-xs text-foreground placeholder-foreground-subtlest"
            />
          </div>
          <div className="inline-flex rounded-lg border border-border bg-surface p-0.5 text-ui-xs">
            {(['all', 'global', 'project'] as const).map((sc) => (
              <button
                key={sc}
                type="button"
                onClick={() => setFilterScope(sc)}
                className={`rounded-md px-2.5 py-1 font-medium transition-colors ${
                  filterScope === sc ? 'bg-popover text-foreground shadow-xs' : 'text-foreground-subtle hover:text-foreground'
                }`}
              >
                {sc === 'all'
                  ? formatMsg(locale, 'common.all')
                  : sc === 'global'
                    ? formatMsg(locale, 'common.global')
                    : formatMsg(locale, 'common.project')}
              </button>
            ))}
          </div>
          <button
            type="button"
            data-testid="memory-new-btn"
            onClick={openCreateModal}
            className="inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg bg-primary px-3 text-ui-xs font-medium text-primary-foreground transition-opacity hover:opacity-90"
          >
            <Plus className="size-3.5" />
            <span>{formatMsg(locale, 'capabilities.newMemory')}</span>
          </button>
        </div>
      </div>

      {/* Saved Memories List */}
      <SettingsGroupCard>
        {visibleMemories.length === 0 ? (
          <EmptyRow>
            {formatMsg(locale, 'capabilities.noMemoriesSavedYetAdd')}
          </EmptyRow>
        ) : (
          visibleMemories.map((m) => {
            const st = m.status || 'active';
            const vitalityPct = Math.round((typeof m.vitality === 'number' ? m.vitality : 1) * 100);
            const isRecoverable = st === 'dormant' || st === 'archived' || st === 'superseded';
            const isArchivedView = filterStatus === 'archived';
            const remainingTtlDays =
              m.ttl_expires_at && m.ttl_expires_at > Date.now()
                ? Math.max(1, Math.ceil((m.ttl_expires_at - Date.now()) / (24 * 60 * 60 * 1000)))
                : 0;

            return (
              <div key={m.id} data-testid={`memory-row-${m.id}`} className="flex items-start justify-between gap-3 px-5 py-3.5">
                <div className="min-w-0 flex-1 space-y-1">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="text-ui-base font-medium text-foreground">{m.title}</span>
                    {m.pinned ? <MetaBadge>{formatMsg(locale, 'capabilities.memoryPinned')}</MetaBadge> : null}
                    <MetaBadge mono>{m.scope}</MetaBadge>
                    <MetaBadge mono>{m.category}</MetaBadge>
                    <MetaBadge mono>{formatMsg(locale, 'capabilities.memoryVitality', { pct: vitalityPct })}</MetaBadge>
                    {(m.hit_count ?? 0) > 0 ? (
                      <MetaBadge mono>{formatMsg(locale, 'capabilities.memoryHits', { count: m.hit_count ?? 0 })}</MetaBadge>
                    ) : null}
                    {(m.reinforce_count ?? 0) > 0 ? (
                      <MetaBadge mono>{formatMsg(locale, 'capabilities.memoryReinforced', { count: m.reinforce_count ?? 0 })}</MetaBadge>
                    ) : null}
                    {remainingTtlDays > 0 ? (
                      <MetaBadge mono>{formatMsg(locale, 'capabilities.memoryExpiresInDays', { days: remainingTtlDays })}</MetaBadge>
                    ) : null}
                    {m.stale_reason ? (
                      <MetaBadge>{formatMsg(locale, 'capabilities.memoryStaleBadge', { reason: m.stale_reason })}</MetaBadge>
                    ) : null}
                    {m.superseded_by ? (
                      <MetaBadge mono>{formatMsg(locale, 'capabilities.memorySupersededBy', { id: m.superseded_by })}</MetaBadge>
                    ) : null}
                  </div>
                  <p className="line-clamp-2 text-ui-sm text-foreground-subtle">{m.content}</p>
                  {m.project_key || m.workspace_path || (Array.isArray(m.anchors) && m.anchors.length > 0) ? (
                    <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5 font-mono text-ui-xs text-foreground-subtlest">
                      {m.project_key || m.workspace_path ? (
                        <span className="truncate">{m.project_key || m.workspace_path}</span>
                      ) : null}
                      {Array.isArray(m.anchors) && m.anchors.length > 0 ? (
                        <span className="truncate">anchors: {m.anchors.join(', ')}</span>
                      ) : null}
                    </div>
                  ) : null}
                </div>
                <div className="flex shrink-0 items-center gap-1">
                  <button
                    type="button"
                    data-testid={`memory-preview-btn-${m.id}`}
                    onClick={() => setPreviewingMemory(m)}
                    aria-label={formatMsg(locale, 'capabilities.memoryPreviewToggle')}
                    title={formatMsg(locale, 'capabilities.memoryPreviewToggle')}
                    className="flex size-7 items-center justify-center rounded-md text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground"
                  >
                    <Eye className="size-3.5" />
                  </button>
                  <button
                    type="button"
                    onClick={() => void togglePin(m)}
                    aria-label={
                      m.pinned
                        ? formatMsg(locale, 'capabilities.memoryUnpin')
                        : formatMsg(locale, 'capabilities.memoryPin')
                    }
                    title={
                      m.pinned
                        ? formatMsg(locale, 'capabilities.memoryUnpin')
                        : formatMsg(locale, 'capabilities.memoryPin')
                    }
                    className={`flex size-7 items-center justify-center rounded-md transition-colors hover:bg-hover ${
                      m.pinned ? 'text-brand-blue' : 'text-foreground-subtlest hover:text-foreground'
                    }`}
                  >
                    <Pin className="size-3.5" />
                  </button>
                  {isRecoverable ? (
                    <button
                      type="button"
                      onClick={() => void restoreMemory(m.id)}
                      aria-label={formatMsg(locale, 'capabilities.memoryRestore')}
                      title={formatMsg(locale, 'capabilities.memoryRestore')}
                      className="flex size-7 items-center justify-center rounded-md text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground"
                    >
                      <RotateCcw className="size-3.5" />
                    </button>
                  ) : null}
                  <button
                    type="button"
                    data-testid={`memory-edit-btn-${m.id}`}
                    onClick={() => startEdit(m)}
                    aria-label={formatMsg(locale, 'capabilities.editMemory')}
                    title={formatMsg(locale, 'capabilities.editMemory')}
                    className="flex size-7 items-center justify-center rounded-md text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground"
                  >
                    <Pencil className="size-3.5" />
                  </button>
                  <button
                    type="button"
                    onClick={() => void removeMemory(m.id, isArchivedView)}
                    aria-label={
                      isArchivedView
                        ? formatMsg(locale, 'capabilities.memoryDeletePermanent')
                        : formatMsg(locale, 'capabilities.deleteMemory')
                    }
                    title={
                      isArchivedView
                        ? formatMsg(locale, 'capabilities.memoryDeletePermanent')
                        : formatMsg(locale, 'capabilities.deleteMemory')
                    }
                    className="flex size-7 items-center justify-center rounded-md text-foreground-subtlest transition-colors hover:bg-destructive-surface hover:text-destructive-surface-fg"
                  >
                    <Trash2 className="size-4" />
                  </button>
                </div>
              </div>
            );
          })
        )}
      </SettingsGroupCard>

      {/* Consolidation Audit History & One-Click Undo */}
      <SettingsGroupCard>
        <button
          type="button"
          onClick={() => setShowHistory((v) => !v)}
          className="flex w-full items-center justify-between px-5 py-3.5 text-left transition-colors hover:bg-hover/40"
        >
          <span className="inline-flex items-center gap-2 text-ui-sm font-medium text-foreground">
            <History className="size-4 text-foreground-subtle" />
            {formatMsg(locale, 'capabilities.consolidationHistory', { count: logs.length })}
          </span>
          <ChevronRight
            className={`size-4 text-foreground-subtlest transition-transform ${showHistory ? 'rotate-90' : ''}`}
          />
        </button>
        {showHistory ? (
          <div className="divide-y divide-border border-t border-border">
            {logs.length === 0 ? (
              <EmptyRow>{formatMsg(locale, 'capabilities.consolidationHistoryEmpty')}</EmptyRow>
            ) : (
              logs.map((log) => (
                <div key={log.id} className="flex items-center justify-between gap-3 px-5 py-3">
                  <div className="min-w-0 space-y-0.5">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <MetaBadge>
                        {log.trigger_source === 'auto'
                          ? formatMsg(locale, 'capabilities.consolidationTriggerAuto')
                          : formatMsg(locale, 'capabilities.consolidationTriggerManual')}
                      </MetaBadge>
                      <MetaBadge mono>{log.scope_key}</MetaBadge>
                      <span className="text-ui-xs text-foreground-subtlest">
                        {new Date(log.created_at).toLocaleString()}
                      </span>
                    </div>
                    <p className="text-ui-sm text-foreground-subtle">{log.summary}</p>
                  </div>
                  <div className="shrink-0">
                    {log.reverted_at ? (
                      <MetaBadge>{formatMsg(locale, 'capabilities.consolidationReverted')}</MetaBadge>
                    ) : (
                      <button
                        type="button"
                        disabled={undoingLogId === log.id}
                        onClick={() => void undoConsolidation(log.id)}
                        className="inline-flex h-7 items-center gap-1 rounded-md border border-border bg-surface px-2.5 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
                      >
                        <RotateCcw className="size-3" />
                        <span>{formatMsg(locale, 'capabilities.consolidationUndo')}</span>
                      </button>
                    )}
                  </div>
                </div>
              ))
            )}
          </div>
        ) : null}
      </SettingsGroupCard>

      {/* Read-only Markdown Preview Modal */}
      {previewingMemory && (
        <div
          data-testid="memory-preview-modal"
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4 backdrop-blur-xs"
          onClick={() => setPreviewingMemory(null)}
        >
          <div
            className="flex max-h-[88vh] w-full max-w-2xl flex-col overflow-hidden rounded-2xl border border-border bg-popover shadow-2xl"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-start justify-between gap-3 border-b border-border px-5 py-3.5">
              <div className="min-w-0 space-y-1.5">
                <h3 className="text-ui-base font-semibold text-foreground">{previewingMemory.title}</h3>
                <div className="flex flex-wrap items-center gap-1.5">
                  <MetaBadge mono>{previewingMemory.id}</MetaBadge>
                  {previewingMemory.pinned ? <MetaBadge>{formatMsg(locale, 'capabilities.memoryPinned')}</MetaBadge> : null}
                  <MetaBadge mono>{previewingMemory.scope}</MetaBadge>
                  <MetaBadge mono>{previewingMemory.category}</MetaBadge>
                  <MetaBadge mono>
                    {formatMsg(locale, 'capabilities.memoryVitality', {
                      pct: Math.round((typeof previewingMemory.vitality === 'number' ? previewingMemory.vitality : 1) * 100),
                    })}
                  </MetaBadge>
                  {previewingMemory.ttl_expires_at && previewingMemory.ttl_expires_at > Date.now() ? (
                    <MetaBadge mono>
                      {formatMsg(locale, 'capabilities.memoryExpiresInDays', {
                        days: Math.max(1, Math.ceil((previewingMemory.ttl_expires_at - Date.now()) / (24 * 60 * 60 * 1000))),
                      })}
                    </MetaBadge>
                  ) : null}
                </div>
              </div>
              <button
                type="button"
                onClick={() => setPreviewingMemory(null)}
                aria-label={formatMsg(locale, 'common.close')}
                className="flex size-7 shrink-0 items-center justify-center rounded-md text-foreground-subtle hover:bg-hover hover:text-foreground"
              >
                <X className="size-4" />
              </button>
            </div>

            <div className="space-y-4 overflow-y-auto px-5 py-4">
              <div data-testid="memory-preview-markdown" className="text-ui-sm">
                <MarkdownRenderer content={previewingMemory.content} streaming={false} />
              </div>
              {previewingMemory.project_key ||
              previewingMemory.workspace_path ||
              (Array.isArray(previewingMemory.anchors) && previewingMemory.anchors.length > 0) ? (
                <div className="space-y-1 border-t border-border/60 pt-3 font-mono text-ui-xs text-foreground-subtlest">
                  {previewingMemory.project_key || previewingMemory.workspace_path ? (
                    <div className="break-all">{previewingMemory.project_key || previewingMemory.workspace_path}</div>
                  ) : null}
                  {Array.isArray(previewingMemory.anchors) && previewingMemory.anchors.length > 0 ? (
                    <div className="break-all">anchors: {previewingMemory.anchors.join(', ')}</div>
                  ) : null}
                </div>
              ) : null}
            </div>

            <div className="flex items-center justify-end gap-2 border-t border-border px-5 py-3">
              <button
                type="button"
                data-testid="memory-preview-to-edit-btn"
                onClick={() => startEdit(previewingMemory)}
                className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border px-3.5 text-ui-sm text-foreground transition-colors hover:bg-hover"
              >
                <Pencil className="size-3.5" />
                <span>{formatMsg(locale, 'capabilities.editMemory')}</span>
              </button>
              <button
                type="button"
                onClick={() => setPreviewingMemory(null)}
                className="h-8 rounded-lg bg-primary px-3.5 text-ui-sm font-medium text-primary-foreground transition-opacity hover:opacity-90"
              >
                {formatMsg(locale, 'common.close')}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Create / Edit Memory Modal with Markdown Editor & Preview */}
      {modalOpen && (
        <div
          data-testid="memory-editor-modal"
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4 backdrop-blur-xs"
          onClick={closeModal}
        >
          <div
            className="flex max-h-[88vh] w-full max-w-2xl flex-col overflow-hidden rounded-2xl border border-border bg-popover shadow-2xl"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center justify-between border-b border-border px-5 py-3.5">
              <div className="flex items-center gap-2">
                <h3 className="text-ui-base font-semibold text-foreground">
                  {editingId
                    ? formatMsg(locale, 'capabilities.editMemory')
                    : formatMsg(locale, 'capabilities.newMemory')}
                </h3>
                {editingId ? <MetaBadge mono>{editingId}</MetaBadge> : null}
              </div>
              <button
                type="button"
                onClick={closeModal}
                aria-label={formatMsg(locale, 'common.close')}
                className="flex size-7 items-center justify-center rounded-md text-foreground-subtle hover:bg-hover hover:text-foreground"
              >
                <X className="size-4" />
              </button>
            </div>

            <div className="space-y-4 overflow-y-auto px-5 py-4">
              <Field label={formatMsg(locale, 'common.title2')}>
                <input
                  data-testid="memory-title-input"
                  value={title}
                  onChange={(e) => setTitle(e.target.value)}
                  placeholder={formatMsg(locale, 'capabilities.eGPreferCgoEnabled')}
                  className={settingsInputClass}
                />
              </Field>

              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <Field label={formatMsg(locale, 'capabilities.scope')}>
                  <select
                    value={scope}
                    onChange={(e) => setScope(e.target.value as 'global' | 'project')}
                    className={settingsSelectClass}
                  >
                    <option value="global">{formatMsg(locale, 'capabilities.globalAllWorkspaces')}</option>
                    <option value="project">{formatMsg(locale, 'capabilities.currentProject')}</option>
                  </select>
                </Field>
                <Field label={formatMsg(locale, 'capabilities.category')}>
                  <select
                    value={category}
                    onChange={(e) => setCategory(e.target.value as 'preference' | 'architecture' | 'convention' | 'fact')}
                    className={settingsSelectClass}
                  >
                    <option value="preference">{formatMsg(locale, 'capabilities.preference')}</option>
                    <option value="convention">{formatMsg(locale, 'capabilities.convention')}</option>
                    <option value="architecture">{formatMsg(locale, 'capabilities.architecture')}</option>
                    <option value="fact">{formatMsg(locale, 'capabilities.fact')}</option>
                  </select>
                </Field>
              </div>

              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-ui-xs text-foreground-subtle">
                    {formatMsg(locale, 'capabilities.memoryContent')}
                  </span>
                  <div className="inline-flex rounded-lg border border-border bg-surface p-0.5 text-[11px]">
                    <button
                      type="button"
                      data-testid="memory-editor-tab-edit"
                      onClick={() => setEditorMode('edit')}
                      className={`rounded-md px-2.5 py-0.5 font-medium transition-colors ${
                        editorMode === 'edit'
                          ? 'bg-popover text-foreground shadow-xs'
                          : 'text-foreground-subtle hover:text-foreground'
                      }`}
                    >
                      {formatMsg(locale, 'capabilities.memoryEditorTabEdit')}
                    </button>
                    <button
                      type="button"
                      data-testid="memory-editor-tab-preview"
                      onClick={() => setEditorMode('preview')}
                      className={`rounded-md px-2.5 py-0.5 font-medium transition-colors ${
                        editorMode === 'preview'
                          ? 'bg-popover text-foreground shadow-xs'
                          : 'text-foreground-subtle hover:text-foreground'
                      }`}
                    >
                      {formatMsg(locale, 'capabilities.memoryEditorTabPreview')}
                    </button>
                  </div>
                </div>

                {editorMode === 'edit' ? (
                  <CodeEditorWithHighlight
                    testId="memory-content-editor"
                    rows={8}
                    language="markdown"
                    value={content}
                    onChange={setContent}
                    placeholder={formatMsg(locale, 'capabilities.conciseFactOrPreferenceRecalled')}
                  />
                ) : (
                  <div
                    data-testid="memory-editor-preview"
                    className="min-h-[192px] max-h-80 overflow-y-auto rounded-lg border border-border bg-surface/60 px-4 py-3 text-ui-sm"
                  >
                    {content.trim() ? (
                      <MarkdownRenderer content={content} streaming={false} />
                    ) : (
                      <p className="text-foreground-subtlest">
                        {formatMsg(locale, 'capabilities.memoryPreviewEmpty')}
                      </p>
                    )}
                  </div>
                )}
              </div>

              <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                <div className="sm:col-span-2">
                  <Field label={formatMsg(locale, 'capabilities.memoryAnchors')}>
                    <input
                      value={anchorsInput}
                      onChange={(e) => setAnchorsInput(e.target.value)}
                      placeholder={formatMsg(locale, 'capabilities.memoryAnchorsPlaceholder')}
                      className={settingsMonoInputClass}
                    />
                  </Field>
                </div>
                <Field label={formatMsg(locale, 'capabilities.memoryTtlDays')}>
                  <input
                    type="number"
                    min={1}
                    value={ttlDaysInput}
                    onChange={(e) => setTtlDaysInput(e.target.value)}
                    placeholder={formatMsg(locale, 'capabilities.memoryTtlPlaceholder')}
                    className={settingsInputClass}
                  />
                </Field>
              </div>

              <label className="inline-flex cursor-pointer items-center gap-2 text-ui-xs text-foreground-subtle">
                <input
                  type="checkbox"
                  checked={pinned}
                  onChange={(e) => setPinned(e.target.checked)}
                  className="size-3.5 accent-brand-blue"
                />
                <span>{formatMsg(locale, 'capabilities.memoryPinLabel')}</span>
              </label>
            </div>

            <div className="flex items-center justify-end gap-2 border-t border-border px-5 py-3">
              <button
                type="button"
                onClick={closeModal}
                className="h-8 rounded-lg border border-border px-3.5 text-ui-sm text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
              >
                {formatMsg(locale, 'common.cancel')}
              </button>
              <button
                type="button"
                data-testid="memory-save-btn"
                disabled={savingMemory || !title.trim() || !content.trim()}
                onClick={() => void saveMemory()}
                className="h-8 rounded-lg bg-primary px-3.5 text-ui-sm font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:cursor-not-allowed disabled:opacity-45"
              >
                {editingId
                  ? formatMsg(locale, 'capabilities.updateMemory')
                  : formatMsg(locale, 'capabilities.saveMemory')}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
