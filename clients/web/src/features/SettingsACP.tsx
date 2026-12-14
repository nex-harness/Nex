import { AlertTriangle, CheckCircle2, LoaderCircle, RefreshCw, Shield, Terminal } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { apiFetch } from '../core/protocol';
import { useNexStore } from '../core/store';
import type { MessageKey } from '../i18n/messages';
import { useT } from '../i18n/useT';
import {
  SectionHeading,
  SettingsGroupCard,
  SettingsRow,
  Toggle,
  settingsSelectClass,
} from './SettingsPage';

/* -------------------------------------------------------------------------- */
/* Local wire types (mirror pkg/acp — docs/23-acp-agents-spec.md)              */
/* -------------------------------------------------------------------------- */

/** One selectable value advertised by an ACP agent (`Option {Value, Name}`). */
export interface ACPOption {
  value: string;
  name: string;
}

/** `acp.ProbeResult` — snake_case JSON, `HTTP` is serialized as `http`. */
export interface ACPProbeResult {
  name: string;
  version: string;
  protocol_version: number;
  auth_methods: string[];
  image: boolean;
  audio: boolean;
  http: boolean;
  resume: boolean;
  load: boolean;
  models: ACPOption[];
  efforts: ACPOption[];
  error: string;
}

/** `acp.Config` — one (runner, agent) pair persisted in Server SQLite KV. */
export interface ACPAgentConfig {
  runner_id: string;
  agent_id: string;
  enabled: boolean;
  tools: string[];
  probe: ACPProbeResult | null;
}

/** Fixed presets only — the browser can never send a command, argv or binary path. */
export const ACP_AGENT_IDS = ['grok', 'agy'] as const;
export type ACPAgentId = (typeof ACP_AGENT_IDS)[number];

const AGENT_PRESETS: Record<ACPAgentId, { nameKey: MessageKey; binary: string; command: string }> = {
  grok: { nameKey: 'settings.acp.agentGrok', binary: 'grok', command: 'grok agent stdio' },
  agy: { nameKey: 'settings.acp.agentAgy', binary: 'agy', command: 'agy acp --process-per-session' },
};

/** Every authorizable Nex tool group. All of them default to off. */
export const ACP_TOOL_GROUPS = [
  'sessions',
  'runners',
  'delegate',
  'schedule',
  'memory',
  'codemode',
  'browser',
  'computer',
  'image',
  'artifact',
  'team',
  'todo',
  'questions',
] as const;
export type ACPToolGroup = (typeof ACP_TOOL_GROUPS)[number];

const TOOL_KEYS: Record<ACPToolGroup, { label: MessageKey; desc: MessageKey }> = {
  sessions: { label: 'settings.acp.tool.sessions', desc: 'settings.acp.toolDesc.sessions' },
  runners: { label: 'settings.acp.tool.runners', desc: 'settings.acp.toolDesc.runners' },
  delegate: { label: 'settings.acp.tool.delegate', desc: 'settings.acp.toolDesc.delegate' },
  schedule: { label: 'settings.acp.tool.schedule', desc: 'settings.acp.toolDesc.schedule' },
  memory: { label: 'settings.acp.tool.memory', desc: 'settings.acp.toolDesc.memory' },
  codemode: { label: 'settings.acp.tool.codemode', desc: 'settings.acp.toolDesc.codemode' },
  browser: { label: 'settings.acp.tool.browser', desc: 'settings.acp.toolDesc.browser' },
  computer: { label: 'settings.acp.tool.computer', desc: 'settings.acp.toolDesc.computer' },
  image: { label: 'settings.acp.tool.image', desc: 'settings.acp.toolDesc.image' },
  artifact: { label: 'settings.acp.tool.artifact', desc: 'settings.acp.toolDesc.artifact' },
  team: { label: 'settings.acp.tool.team', desc: 'settings.acp.toolDesc.team' },
  todo: { label: 'settings.acp.tool.todo', desc: 'settings.acp.toolDesc.todo' },
  questions: { label: 'settings.acp.tool.questions', desc: 'settings.acp.toolDesc.questions' },
};

/** Only v1 is negotiated; v2 Preview never enters the default path. */
const SUPPORTED_PROTOCOL_VERSION = 1;

/* -------------------------------------------------------------------------- */
/* Normalization (tolerant of a missing / partially populated backend)         */
/* -------------------------------------------------------------------------- */

function asRecord(value: unknown): Record<string, unknown> {
  return value && typeof value === 'object' ? (value as Record<string, unknown>) : {};
}

function asString(value: unknown): string {
  return typeof value === 'string' ? value : '';
}

function asBool(value: unknown): boolean {
  return value === true;
}

function asNumber(value: unknown): number {
  return typeof value === 'number' && Number.isFinite(value) ? value : 0;
}

function asOptions(value: unknown): ACPOption[] {
  if (!Array.isArray(value)) return [];
  const out: ACPOption[] = [];
  for (const item of value) {
    const raw = asRecord(item);
    const opt = { value: asString(raw.value ?? raw.id), name: asString(raw.name) };
    if (opt.value || opt.name) out.push(opt);
  }
  return out;
}

export function normalizeACPProbeResult(raw: unknown): ACPProbeResult {
  const r = asRecord(raw);
  const auth = r.auth_methods ?? r.authMethods;
  return {
    name: asString(r.name),
    version: asString(r.version),
    protocol_version: asNumber(r.protocol_version ?? r.protocolVersion),
    auth_methods: Array.isArray(auth) ? auth.map(asString).filter(Boolean) : [],
    image: asBool(r.image),
    audio: asBool(r.audio),
    http: asBool(r.http ?? r.HTTP),
    resume: asBool(r.resume),
    load: asBool(r.load),
    models: asOptions(r.models),
    efforts: asOptions(r.efforts),
    error: asString(r.error),
  };
}

export function normalizeACPAgentConfig(raw: unknown): ACPAgentConfig | null {
  const r = asRecord(raw);
  const agentId = asString(r.agent_id ?? r.agentId);
  if (!agentId) return null;
  const rawTools = Array.isArray(r.tools) ? r.tools.map(asString) : [];
  return {
    runner_id: asString(r.runner_id ?? r.runnerId),
    agent_id: agentId,
    enabled: r.enabled === true,
    tools: ACP_TOOL_GROUPS.filter((group) => rawTools.includes(group)),
    probe: r.probe ? normalizeACPProbeResult(r.probe) : null,
  };
}

function upsertConfig(list: ACPAgentConfig[], next: ACPAgentConfig): ACPAgentConfig[] {
  const idx = list.findIndex((c) => c.runner_id === next.runner_id && c.agent_id === next.agent_id);
  if (idx < 0) return [...list, next];
  const copy = [...list];
  copy[idx] = next;
  return copy;
}

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

/* -------------------------------------------------------------------------- */
/* Section                                                                     */
/* -------------------------------------------------------------------------- */

export function ACPAgentsSettingsCard({ onFlash }: { onFlash: (msg: string) => void }) {
  const t = useT();
  const runners = useNexStore((s) => s.runners);
  const selectedRunnerId = useNexStore((s) => s.selectedRunnerId);

  const [configs, setConfigs] = useState<ACPAgentConfig[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState('');
  const [runnerId, setRunnerId] = useState('');
  const [savingKey, setSavingKey] = useState<string | null>(null);
  const [probingKey, setProbingKey] = useState<string | null>(null);

  const mountedRef = useRef(true);
  const autoProbedRef = useRef<Set<string>>(new Set());

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const list = await apiFetch<unknown>('/api/v1/acp/agents');
      if (!mountedRef.current) return;
      const normalized = (Array.isArray(list) ? list : [])
        .map(normalizeACPAgentConfig)
        .filter((c): c is ACPAgentConfig => c !== null);
      setConfigs(normalized);
      setLoadError('');
    } catch (err) {
      if (!mountedRef.current) return;
      setConfigs([]);
      setLoadError(errorText(err));
    } finally {
      if (mountedRef.current) setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  // Keep the runner selection valid; prefer the runner the workbench already targets.
  useEffect(() => {
    if (runners.length === 0) return;
    if (runnerId && runners.some((r) => r.id === runnerId)) return;
    const preferred =
      (selectedRunnerId && runners.find((r) => r.id === selectedRunnerId)) ||
      runners.find((r) => r.status === 'online') ||
      runners[0];
    if (preferred && preferred.id !== runnerId) setRunnerId(preferred.id);
  }, [runners, selectedRunnerId, runnerId]);

  const configFor = useCallback(
    (rid: string, aid: string) => configs.find((c) => c.runner_id === rid && c.agent_id === aid) || null,
    [configs],
  );

  const persist = useCallback(
    async (rid: string, aid: string, patch: Partial<ACPAgentConfig>): Promise<boolean> => {
      const key = `${rid}:${aid}`;
      const previous = configs;
      const existing = configFor(rid, aid);
      const next: ACPAgentConfig = {
        runner_id: rid,
        agent_id: aid,
        enabled: existing?.enabled ?? false,
        tools: existing?.tools ?? [],
        probe: existing?.probe ?? null,
        ...patch,
      };
      setConfigs((cur) => upsertConfig(cur, next));
      setSavingKey(key);
      try {
        const saved = await apiFetch<unknown>('/api/v1/acp/agents', {
          method: 'PUT',
          body: JSON.stringify(next),
        });
        const normalized = normalizeACPAgentConfig(saved);
        if (mountedRef.current) {
          setConfigs((cur) => upsertConfig(cur, normalized && normalized.agent_id === aid ? normalized : next));
        }
        onFlash(t('settings.acp.saved', { agent: t(AGENT_PRESETS[aid as ACPAgentId]?.nameKey ?? 'settings.acp.agentGrok') }));
        await useNexStore.getState().refreshInitialData();
        return true;
      } catch (err) {
        if (mountedRef.current) setConfigs(previous);
        onFlash(t('settings.acp.saveFailed', { error: errorText(err) }));
        return false;
      } finally {
        if (mountedRef.current) setSavingKey(null);
      }
    },
    [configs, configFor, onFlash, t],
  );

  const runProbe = useCallback(
    async (rid: string, aid: string) => {
      const key = `${rid}:${aid}`;
      setProbingKey(key);
      try {
        const raw = await apiFetch<unknown>('/api/v1/acp/probe', {
          method: 'POST',
          body: JSON.stringify({ runner_id: rid, agent_id: aid }),
        });
        const probe = normalizeACPProbeResult(raw);
        if (mountedRef.current) {
          setConfigs((cur) => {
            const existing = cur.find((c) => c.runner_id === rid && c.agent_id === aid);
            const base: ACPAgentConfig = existing ?? {
              runner_id: rid,
              agent_id: aid,
              enabled: false,
              tools: [],
              probe: null,
            };
            return upsertConfig(cur, { ...base, probe });
          });
        }
        if (probe.error) {
          onFlash(t('settings.acp.probeFailed', { error: probe.error }));
        } else {
          onFlash(t('settings.acp.probeDone', { agent: t(AGENT_PRESETS[aid as ACPAgentId]?.nameKey ?? 'settings.acp.agentGrok'), version: probe.version || '-' }));
        }
        await useNexStore.getState().refreshInitialData();
      } catch (err) {
        onFlash(t('settings.acp.probeFailed', { error: errorText(err) }));
      } finally {
        if (mountedRef.current) setProbingKey(null);
      }
    },
    [onFlash, t],
  );

  // Enabling an agent probes it; already-probed agents are refreshed manually only.
  useEffect(() => {
    if (loading || !runnerId) return;
    const runner = runners.find((r) => r.id === runnerId);
    if (!runner || runner.status !== 'online') return;
    for (const aid of ACP_AGENT_IDS) {
      const key = `${runnerId}:${aid}`;
      if (autoProbedRef.current.has(key)) continue;
      const cfg = configs.find((c) => c.runner_id === runnerId && c.agent_id === aid);
      if (!cfg?.enabled) continue;
      if (cfg.probe && !cfg.probe.error) continue;
      autoProbedRef.current.add(key);
      void runProbe(runnerId, aid);
    }
  }, [loading, runnerId, runners, configs, runProbe]);

  const selectedRunner = runners.find((r) => r.id === runnerId) || null;
  const runnerOnline = selectedRunner?.status === 'online';

  const toggleEnabled = (aid: ACPAgentId, checked: boolean) => {
    void persist(runnerId, aid, { enabled: checked }).then((ok) => {
      if (!ok || !checked) return;
      const key = `${runnerId}:${aid}`;
      if (autoProbedRef.current.has(key)) return;
      autoProbedRef.current.add(key);
      void runProbe(runnerId, aid);
    });
  };

  const toggleTool = (aid: ACPAgentId, group: ACPToolGroup, checked: boolean) => {
    const current = configFor(runnerId, aid)?.tools ?? [];
    const wanted = checked ? [...current, group] : current.filter((g) => g !== group);
    void persist(runnerId, aid, { tools: ACP_TOOL_GROUPS.filter((g) => wanted.includes(g)) });
  };

  return (
    <div data-testid="settings-acp-section" className="mt-5 space-y-6">
      <SectionHeading title={t('settings.acp.title')} description={t('settings.acp.desc')} />

      <SettingsGroupCard>
        <SettingsRow label={t('settings.acp.runnerLabel')} description={t('settings.acp.runnerDesc')}>
          <select
            data-testid="acp-runner-select"
            value={runnerId}
            onChange={(e) => setRunnerId(e.target.value)}
            className={settingsSelectClass}
          >
            {runners.length === 0 ? <option value="">{t('settings.acp.noRunners')}</option> : null}
            {runners.map((r) => (
              <option key={r.id} value={r.id}>
                {r.name || r.id} · {r.status}
              </option>
            ))}
          </select>
        </SettingsRow>
        <SettingsRow label={t('settings.acp.securityLabel')} description={t('settings.acp.securityDesc')}>
          <Shield className="size-4 text-foreground-subtlest" />
        </SettingsRow>
      </SettingsGroupCard>

      {loadError ? (
        <div
          data-testid="acp-load-error"
          className="flex items-start gap-2 rounded-xl border border-destructive/30 bg-destructive/10 px-4 py-3 text-ui-sm text-destructive"
        >
          <AlertTriangle className="mt-0.5 size-4 shrink-0" />
          <span>{t('settings.acp.loadFailed', { error: loadError })}</span>
        </div>
      ) : null}

      {loading ? (
        <div className="flex items-center gap-2 px-1 text-ui-sm text-foreground-subtlest">
          <LoaderCircle className="size-3.5 animate-spin" />
          <span>{t('settings.acp.loading')}</span>
        </div>
      ) : null}

      {selectedRunner && !runnerOnline ? (
        <div
          data-testid="acp-runner-offline"
          className="flex items-start gap-2 rounded-xl border border-border bg-surface px-4 py-3 text-ui-sm text-foreground-subtle"
        >
          <AlertTriangle className="mt-0.5 size-4 shrink-0" />
          <span>{t('settings.acp.offlineDesc', { runner: selectedRunner.name || selectedRunner.id })}</span>
        </div>
      ) : null}

      {!loading && runners.length === 0 ? (
        <div className="px-1 text-ui-sm text-foreground-subtlest">{t('settings.acp.noRunners')}</div>
      ) : null}

      {ACP_AGENT_IDS.map((aid) => {
        const preset = AGENT_PRESETS[aid];
        const cfg = configFor(runnerId, aid);
        const probe = cfg?.probe ?? null;
        const enabled = cfg?.enabled ?? false;
        const tools = cfg?.tools ?? [];
        const key = `${runnerId}:${aid}`;
        const saving = savingKey === key;
        const probing = probingKey === key;
        const protocolMismatch =
          Boolean(probe) && probe!.protocol_version > 0 && probe!.protocol_version !== SUPPORTED_PROTOCOL_VERSION;
        const needsLogin = Boolean(probe) && !probe!.error && probe!.auth_methods.length === 0;

        return (
          <div key={aid} data-testid={`acp-agent-card-${aid}`} className="space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div className="flex min-w-0 items-center gap-2">
                <Terminal className="size-4 shrink-0 text-foreground-subtle" />
                <span className="truncate text-ui-base font-semibold text-foreground">{t(preset.nameKey)}</span>
                <code className="rounded bg-surface px-1.5 py-0.5 font-mono text-ui-xs text-foreground-subtlest">
                  {preset.command}
                </code>
                {enabled ? (
                  <span className="inline-flex items-center gap-1 rounded-md bg-emerald-500/12 px-2 py-0.5 text-ui-xs font-medium text-emerald-700 dark:text-emerald-300">
                    <CheckCircle2 className="size-3" />
                    {t('settings.acp.enabled')}
                  </span>
                ) : (
                  <span className="inline-flex items-center rounded-md bg-surface px-2 py-0.5 text-ui-xs font-medium text-foreground-subtlest">
                    {t('settings.acp.disabled')}
                  </span>
                )}
              </div>
              <div className="flex items-center gap-2">
                <button
                  type="button"
                  data-testid={`acp-probe-btn-${aid}`}
                  disabled={probing || !runnerId || !runnerOnline}
                  onClick={() => void runProbe(runnerId, aid)}
                  className="flex h-8 items-center gap-1 rounded-lg border border-border bg-card px-2.5 text-ui-xs font-medium text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground disabled:opacity-50"
                >
                  {probing ? <LoaderCircle className="size-3.5 animate-spin" /> : <RefreshCw className="size-3.5" />}
                  <span>{probing ? t('settings.acp.probing') : t('settings.acp.probeBtn')}</span>
                </button>
                <Toggle
                  checked={enabled}
                  disabled={saving || !runnerId}
                  onChange={(checked) => toggleEnabled(aid, checked)}
                  label={t('settings.acp.enabled')}
                  testId={`acp-enable-toggle-${aid}`}
                />
              </div>
            </div>

            <SettingsGroupCard>
              <SettingsRow label={t('settings.acp.enabled')} description={t('settings.acp.enabledDesc')}>
                <Toggle
                  checked={enabled}
                  disabled={saving || !runnerId}
                  onChange={(checked) => toggleEnabled(aid, checked)}
                  label={t('settings.acp.enabled')}
                />
              </SettingsRow>

              {!probe ? (
                <div className="px-5 py-4 text-ui-sm text-foreground-subtlest">{t('settings.acp.notProbed')}</div>
              ) : (
                <>
                  {probe.error ? (
                    <div
                      data-testid={`acp-probe-error-${aid}`}
                      className="flex items-start gap-2 px-5 py-4 text-ui-sm text-destructive"
                    >
                      <AlertTriangle className="mt-0.5 size-4 shrink-0" />
                      <span>{probe.error}</span>
                    </div>
                  ) : null}

                  <SettingsRow label={t('settings.acp.versionLabel')}>
                    <span
                      data-testid={`acp-probe-version-${aid}`}
                      className="font-mono text-ui-sm text-foreground"
                    >
                      {probe.version || '-'}
                    </span>
                  </SettingsRow>

                  <SettingsRow
                    label={t('settings.acp.protocolLabel')}
                    description={protocolMismatch ? t('settings.acp.protocolMismatch', { version: probe.protocol_version }) : undefined}
                  >
                    <span className="font-mono text-ui-sm text-foreground">v{probe.protocol_version || '-'}</span>
                  </SettingsRow>

                  <SettingsRow label={t('settings.acp.authLabel')}>
                    <span className="text-ui-sm text-foreground">
                      {probe.auth_methods.length > 0 ? probe.auth_methods.join(', ') : t('settings.acp.authNone')}
                    </span>
                  </SettingsRow>

                  <SettingsRow label={t('settings.acp.capLabel')} description={t('settings.acp.capDesc')}>
                    <div className="flex flex-wrap justify-end gap-1">
                      {probe.image ? <span className="rounded bg-surface px-1.5 py-0.5 text-ui-xs">{t('settings.acp.cap.image')}</span> : null}
                      {probe.audio ? <span className="rounded bg-surface px-1.5 py-0.5 text-ui-xs">{t('settings.acp.cap.audio')}</span> : null}
                      {probe.http ? <span className="rounded bg-surface px-1.5 py-0.5 text-ui-xs">{t('settings.acp.cap.http')}</span> : null}
                      {probe.resume ? <span className="rounded bg-surface px-1.5 py-0.5 text-ui-xs">{t('settings.acp.cap.resume')}</span> : null}
                      {probe.load ? <span className="rounded bg-surface px-1.5 py-0.5 text-ui-xs">{t('settings.acp.cap.load')}</span> : null}
                      {!probe.image && !probe.audio && !probe.http && !probe.resume && !probe.load ? (
                        <span className="text-ui-xs text-foreground-subtlest">{t('settings.acp.capNone')}</span>
                      ) : null}
                    </div>
                  </SettingsRow>

                  <SettingsRow label={t('settings.acp.modelsLabel')} description={t('settings.acp.modelsHint')}>
                    <div data-testid={`acp-models-${aid}`} className="flex flex-wrap justify-end gap-1">
                      {probe.models.length > 0 ? (
                        probe.models.map((m) => (
                          <span key={m.value || m.name} className="rounded bg-surface px-1.5 py-0.5 font-mono text-ui-xs text-foreground">
                            {m.name || m.value}
                          </span>
                        ))
                      ) : (
                        <span className="text-ui-xs text-foreground-subtlest">{t('settings.acp.modelsNone')}</span>
                      )}
                    </div>
                  </SettingsRow>

                  {probe.efforts.length > 0 ? (
                    <SettingsRow label={t('settings.acp.effortsLabel')}>
                      <div className="flex flex-wrap justify-end gap-1">
                        {probe.efforts.map((e) => (
                          <span key={e.value || e.name} className="rounded bg-surface px-1.5 py-0.5 font-mono text-ui-xs text-foreground">
                            {e.name || e.value}
                          </span>
                        ))}
                      </div>
                    </SettingsRow>
                  ) : null}
                </>
              )}

              <div
                data-testid={`acp-login-hint-${aid}`}
                className="space-y-1 px-5 py-4 text-ui-sm text-foreground-subtle"
              >
                <div className="font-medium text-foreground">{t('settings.acp.loginTitle')}</div>
                <p className="leading-relaxed">
                  {needsLogin || !probe || probe.error
                    ? t('settings.acp.loginRequired', {
                        agent: preset.binary,
                        runner: selectedRunner?.name || selectedRunner?.id || runnerId,
                      })
                    : t('settings.acp.loginReused', { agent: preset.binary })}
                </p>
                <p className="text-ui-xs text-foreground-subtlest">{t('settings.acp.searchDirs')}</p>
              </div>
            </SettingsGroupCard>

            <div className="space-y-2">
              <div className="space-y-1">
                <h4 className="text-ui-base font-semibold text-foreground">{t('settings.acp.toolsTitle')}</h4>
                <p className="text-ui-sm leading-relaxed text-foreground-subtle">{t('settings.acp.toolsDesc')}</p>
              </div>
              <SettingsGroupCard>
                {ACP_TOOL_GROUPS.map((group) => (
                  <SettingsRow key={group} label={t(TOOL_KEYS[group].label)} description={t(TOOL_KEYS[group].desc)}>
                    <Toggle
                      checked={tools.includes(group)}
                      disabled={saving || !runnerId}
                      onChange={(checked) => toggleTool(aid, group, checked)}
                      label={t(TOOL_KEYS[group].label)}
                      testId={`acp-tool-${aid}-${group}`}
                    />
                  </SettingsRow>
                ))}
              </SettingsGroupCard>
            </div>
          </div>
        );
      })}
    </div>
  );
}
