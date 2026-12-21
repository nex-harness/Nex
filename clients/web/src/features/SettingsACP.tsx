import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  Crown,
  Download,
  ExternalLink,
  Gauge,
  LoaderCircle,
  LogIn,
  Plus,
  RefreshCw,
  Server,
  ShieldAlert,
  Terminal,
  Trash2,
  User,
  Wrench,
  X,
} from 'lucide-react';
import { apiFetch } from '../core/protocol';
import { useNexStore } from '../core/store';
import {
  acpBuiltinOrder,
  acpDefaultCommands,
  acpDefaultInstallCommands,
  acpDefaultLoginCommands,
  acpDefaultUsageCommands,
  acpDisplayName,
  acpSupportsUsage,
  isBuiltinACP,
  normalizeACPUsageResult,
  runnerSupportsACP,
  sortACPEffortOptions,
  type ACPConfig,
  type ACPInstallResult,
  type ACPLoginResult,
  type ACPModeOption,
  type ACPOption,
  type ACPProbeResult,
  type ACPUsageResult,
  type BuiltinACPAgentId,
} from '../core/acp';

export { normalizeACPUsageResult };
import { formatMsg, type LocaleCode, type MessageKey } from '../i18n/messages';

/* -------------------------------------------------------------------------- */
/* Types & Constants                                                           */
/* -------------------------------------------------------------------------- */

export type ACPAgentId = string;

export const ACP_AGENT_IDS = acpBuiltinOrder;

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

export interface ACPAgentConfig {
  runner_id: string;
  agent_id: ACPAgentId;
  name?: string;
  command?: string;
  usage_command?: string;
  enabled: boolean;
  tools: string[];
  probe?: ACPProbeResult | null;
  usage?: ACPUsageResult | null;
}

const BUILTIN_META: Record<BuiltinACPAgentId, { nameKey: MessageKey }> = {
  grok: { nameKey: 'settings.acp.agentGrok' },
  agy: { nameKey: 'settings.acp.agentAgy' },
  claude: { nameKey: 'settings.acp.agentClaude' },
  codex: { nameKey: 'settings.acp.agentCodex' },
};

const CAPABILITY_KEYS: Array<{
  field: keyof Pick<ACPProbeResult, 'image' | 'audio' | 'http' | 'resume' | 'load'>;
  labelKey: MessageKey;
}> = [
  { field: 'image', labelKey: 'settings.acp.cap.image' },
  { field: 'audio', labelKey: 'settings.acp.cap.audio' },
  { field: 'http', labelKey: 'settings.acp.cap.http' },
  { field: 'resume', labelKey: 'settings.acp.cap.resume' },
  { field: 'load', labelKey: 'settings.acp.cap.load' },
];

const TOOL_GROUP_KEYS: Record<ACPToolGroup, { title: MessageKey; desc: MessageKey }> = {
  sessions: { title: 'settings.acp.tool.sessions', desc: 'settings.acp.toolDesc.sessions' },
  runners: { title: 'settings.acp.tool.runners', desc: 'settings.acp.toolDesc.runners' },
  delegate: { title: 'settings.acp.tool.delegate', desc: 'settings.acp.toolDesc.delegate' },
  schedule: { title: 'settings.acp.tool.schedule', desc: 'settings.acp.toolDesc.schedule' },
  memory: { title: 'settings.acp.tool.memory', desc: 'settings.acp.toolDesc.memory' },
  codemode: { title: 'settings.acp.tool.codemode', desc: 'settings.acp.toolDesc.codemode' },
  browser: { title: 'settings.acp.tool.browser', desc: 'settings.acp.toolDesc.browser' },
  computer: { title: 'settings.acp.tool.computer', desc: 'settings.acp.toolDesc.computer' },
  image: { title: 'settings.acp.tool.image', desc: 'settings.acp.toolDesc.image' },
  artifact: { title: 'settings.acp.tool.artifact', desc: 'settings.acp.toolDesc.artifact' },
  team: { title: 'settings.acp.tool.team', desc: 'settings.acp.toolDesc.team' },
  todo: { title: 'settings.acp.tool.todo', desc: 'settings.acp.toolDesc.todo' },
  questions: { title: 'settings.acp.tool.questions', desc: 'settings.acp.toolDesc.questions' },
};

const CUSTOM_ID_RE = /^[a-z0-9][a-z0-9_-]{1,47}$/;

export const ACP_AUTO_REFRESH_COOLDOWN_MS = 60_000;
const lastAutoRefreshByRunner = new Map<string, number>();

export function resetACPAutoRefreshCooldown(): void {
  lastAutoRefreshByRunner.clear();
}

/* -------------------------------------------------------------------------- */
/* Normalization Helpers                                                       */
/* -------------------------------------------------------------------------- */

function normalizeOptions(raw: unknown): ACPOption[] {
  if (!Array.isArray(raw)) return [];
  const out: ACPOption[] = [];
  for (const item of raw) {
    if (!item || typeof item !== 'object') continue;
    const obj = item as Record<string, unknown>;
    const value = typeof obj.value === 'string' ? obj.value.trim() : '';
    const name = typeof obj.name === 'string' ? obj.name.trim() : '';
    if (value) out.push({ value, name: name || value });
  }
  return out;
}

export function normalizeACPProbeResult(raw: unknown): ACPProbeResult {
  const obj = raw && typeof raw === 'object' ? (raw as Record<string, unknown>) : {};
  const authMethods = Array.isArray(obj.auth_methods)
    ? obj.auth_methods.filter((v): v is string => typeof v === 'string' && v.trim().length > 0)
    : [];
  const protocolVersion = typeof obj.protocol_version === 'number' ? obj.protocol_version : 0;
  const errorStr = typeof obj.error === 'string' ? obj.error : '';
  const installed =
    typeof obj.installed === 'boolean'
      ? obj.installed
      : protocolVersion > 0 || (!errorStr && authMethods.length > 0);
  const authenticated =
    typeof obj.authenticated === 'boolean'
      ? obj.authenticated
      : protocolVersion === 1 && !errorStr;
  const rawModes = Array.isArray(obj.modes) ? obj.modes : [];
  const modes: ACPModeOption[] = [];
  for (const item of rawModes) {
    if (!item || typeof item !== 'object') continue;
    const mobj = item as Record<string, unknown>;
    const id =
      (typeof mobj.id === 'string' && mobj.id.trim()) ||
      (typeof mobj.value === 'string' && mobj.value.trim()) ||
      '';
    if (!id) continue;
    const name = (typeof mobj.name === 'string' && mobj.name.trim()) || id;
    const description = typeof mobj.description === 'string' ? mobj.description.trim() : '';
    modes.push({ id, name, description: description || undefined });
  }
  return {
    name: typeof obj.name === 'string' ? obj.name : '',
    version: typeof obj.version === 'string' ? obj.version : '',
    protocol_version: protocolVersion,
    auth_methods: authMethods,
    installed,
    authenticated,
    account: typeof obj.account === 'string' ? obj.account.trim() : '',
    plan: typeof obj.plan === 'string' ? obj.plan.trim() : '',
    login_command: typeof obj.login_command === 'string' ? obj.login_command : '',
    install_command: typeof obj.install_command === 'string' ? obj.install_command : '',
    image: Boolean(obj.image),
    audio: Boolean(obj.audio),
    http: Boolean(obj.http),
    resume: Boolean(obj.resume),
    load: Boolean(obj.load),
    models: normalizeOptions(obj.models),
    efforts: sortACPEffortOptions(normalizeOptions(obj.efforts)),
    modes,
    current_mode: typeof obj.current_mode === 'string' ? obj.current_mode.trim() : '',
    error: errorStr,
  };
}

export function normalizeACPAgentConfig(raw: unknown): ACPAgentConfig | null {
  if (!raw || typeof raw !== 'object') return null;
  const obj = raw as Record<string, unknown>;
  const agentId = typeof obj.agent_id === 'string' ? obj.agent_id.trim() : '';
  if (!agentId) return null;
  const runnerId = typeof obj.runner_id === 'string' ? obj.runner_id.trim() : '';
  const name = typeof obj.name === 'string' ? obj.name.trim() : '';
  const command = typeof obj.command === 'string' ? obj.command.trim() : '';
  const usageCommand = typeof obj.usage_command === 'string' ? obj.usage_command.trim() : '';
  const tools = Array.isArray(obj.tools)
    ? obj.tools.filter((v): v is string => typeof v === 'string' && v.trim().length > 0)
    : [];
  const probe = obj.probe && typeof obj.probe === 'object' ? normalizeACPProbeResult(obj.probe) : null;
  const usage = obj.usage && typeof obj.usage === 'object' ? normalizeACPUsageResult(obj.usage) : null;
  return {
    runner_id: runnerId,
    agent_id: agentId,
    name: name || undefined,
    command: command || undefined,
    usage_command: usageCommand || undefined,
    enabled: Boolean(obj.enabled),
    tools,
    probe,
    usage,
  };
}

function looksMissingBinary(probe: ACPProbeResult | null | undefined): boolean {
  if (!probe) return false;
  if (probe.installed === false && probe.error) {
    const lower = probe.error.toLowerCase();
    if (
      lower.includes('install ') ||
      lower.includes('not found') ||
      lower.includes('executable file not found') ||
      lower.includes('no such file')
    ) {
      return true;
    }
  }
  return false;
}

function looksUnauthenticated(probe: ACPProbeResult | null | undefined): boolean {
  if (!probe || looksMissingBinary(probe)) return false;
  if (probe.authenticated === false && probe.error) return true;
  if (probe.error) {
    const lower = probe.error.toLowerCase();
    if (
      lower.includes('sign in') ||
      lower.includes('login') ||
      lower.includes('unauthenticated') ||
      lower.includes('auth') ||
      lower.includes('-32000')
    ) {
      return true;
    }
  }
  return false;
}

function isSignedIn(probe: ACPProbeResult | null | undefined): boolean {
  if (!probe) return false;
  if (probe.error) return false;
  if (probe.authenticated === true) return true;
  return probe.protocol_version === 1 && !looksUnauthenticated(probe);
}

function formatRunnerVersion(version?: string): string {
  const v = (version || '').trim();
  if (!v) return '';
  if (v === 'dev' || v.startsWith('v')) return v;
  return `v${v}`;
}

function formatUsageTime(raw: string | undefined, locale: LocaleCode): string {
  if (!raw) return '';
  const d = new Date(raw);
  if (Number.isNaN(d.getTime())) return raw;
  try {
    return d.toLocaleString(locale, {
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
    });
  } catch {
    return d.toLocaleString();
  }
}

/* -------------------------------------------------------------------------- */
/* Reusable Switch Control (matches SettingsPage Toggle)                       */
/* -------------------------------------------------------------------------- */

function SwitchControl({
  checked,
  disabled,
  onToggle,
  ariaLabel,
  testId,
}: {
  checked: boolean;
  disabled?: boolean;
  onToggle: () => void;
  ariaLabel: string;
  testId: string;
}) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={ariaLabel}
      data-testid={testId}
      disabled={disabled}
      onClick={onToggle}
      className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full transition-colors disabled:opacity-50 ${
        checked ? 'bg-primary' : 'bg-tag'
      }`}
    >
      <span
        className={`inline-block size-4 rounded-full bg-background shadow-sm transition-transform ${
          checked ? 'translate-x-[18px]' : 'translate-x-0.5'
        }`}
      />
    </button>
  );
}

/* -------------------------------------------------------------------------- */
/* Component                                                                   */
/* -------------------------------------------------------------------------- */

export interface ACPAgentsSettingsCardProps {
  locale?: LocaleCode;
  onFlash?: (msg: string, isErr?: boolean) => void;
}

export const ACPAgentsSettingsCard: React.FC<ACPAgentsSettingsCardProps> = ({
  locale: localeProp,
  onFlash,
}) => {
  const storeLocale = useNexStore((s) => s.locale);
  const locale: LocaleCode = localeProp || storeLocale;
  const runners = useNexStore((s) => s.runners);
  const selectedRunnerIdFromStore = useNexStore((s) => s.selectedRunnerId);
  const refreshInitialData = useNexStore((s) => s.refreshInitialData);
  const triggerRunnerUpdate = useNexStore((s) => s.triggerRunnerUpdate);

  const [selectedRunnerId, setSelectedRunnerId] = useState<string>(() => {
    if (selectedRunnerIdFromStore && runners.some((r) => r.id === selectedRunnerIdFromStore)) {
      return selectedRunnerIdFromStore;
    }
    const online = runners.find((r) => r.status === 'online');
    return online?.id || runners[0]?.id || '';
  });

  const [configs, setConfigs] = useState<ACPAgentConfig[]>([]);
  const [hasLoaded, setHasLoaded] = useState(false);
  const [globalTools, setGlobalTools] = useState<string[]>([]);
  const [savingTools, setSavingTools] = useState(false);
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [savingAgents, setSavingAgents] = useState<Record<string, boolean>>({});
  const [probingAgents, setProbingAgents] = useState<Record<string, boolean>>({});
  const [loggingInAgents, setLoggingInAgents] = useState<Record<string, boolean>>({});
  const [installingAgents, setInstallingAgents] = useState<Record<string, boolean>>({});
  const [loginResults, setLoginResults] = useState<Record<string, ACPLoginResult>>({});
  const [installOutputs, setInstallOutputs] = useState<Record<string, ACPInstallResult>>({});
  const [commandDrafts, setCommandDrafts] = useState<Record<string, string>>({});
  const [usageCommandDrafts, setUsageCommandDrafts] = useState<Record<string, string>>({});
  const [refreshingUsage, setRefreshingUsage] = useState<Record<string, boolean>>({});
  const [upgradingRunner, setUpgradingRunner] = useState(false);

  // Add-agent dialog state
  const [pickerOpen, setPickerOpen] = useState(false);
  const [pickerMode, setPickerMode] = useState<'list' | 'custom'>('list');
  const [customId, setCustomId] = useState('');
  const [customName, setCustomName] = useState('');
  const [customCmd, setCustomCmd] = useState('');
  const [addingCustom, setAddingCustom] = useState(false);

  const mountedRef = useRef(true);
  const autoRefreshedRunnersRef = useRef<Set<string>>(new Set());
  const probingRef = useRef<Set<string>>(new Set());
  const refreshingUsageRef = useRef<Set<string>>(new Set());
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    if (runners.length === 0) {
      if (selectedRunnerId) setSelectedRunnerId('');
      return;
    }
    if (!runners.some((r) => r.id === selectedRunnerId)) {
      const preferred =
        runners.find((r) => r.id === selectedRunnerIdFromStore) ||
        runners.find((r) => r.status === 'online') ||
        runners[0];
      if (preferred) setSelectedRunnerId(preferred.id);
    }
  }, [runners, selectedRunnerId, selectedRunnerIdFromStore]);

  const activeRunner = useMemo(
    () => runners.find((r) => r.id === selectedRunnerId) || null,
    [runners, selectedRunnerId],
  );
  const isRunnerOnline = activeRunner?.status === 'online';
  const runnerHasACP = isRunnerOnline ? runnerSupportsACP(activeRunner) : true;

  const flash = useCallback(
    (msg: string, isErr = false) => {
      onFlash?.(msg, isErr);
    },
    [onFlash],
  );

  const loadData = useCallback(async () => {
    setLoading(true);
    setLoadError('');
    try {
      const [rawAgents, rawTools] = await Promise.all([
        apiFetch<unknown>('/api/v1/acp/agents'),
        apiFetch<{ tools?: string[] }>('/api/v1/acp/tools').catch(() => null),
      ]);
      const list = Array.isArray(rawAgents)
        ? rawAgents
        : rawAgents && typeof rawAgents === 'object' && Array.isArray((rawAgents as { agents?: unknown[] }).agents)
          ? (rawAgents as { agents: unknown[] }).agents
          : [];
      const normalized = list
        .map(normalizeACPAgentConfig)
        .filter((c): c is ACPAgentConfig => c !== null);

      let toolsList: string[] = [];
      if (rawTools && Array.isArray(rawTools.tools)) {
        toolsList = rawTools.tools.filter((v): v is string => typeof v === 'string' && v.trim().length > 0);
      } else {
        const union = new Set<string>();
        for (const c of normalized) {
          for (const g of c.tools) union.add(g);
        }
        toolsList = Array.from(union);
      }

      if (mountedRef.current) {
        setConfigs(normalized);
        setGlobalTools(toolsList);
        setHasLoaded(true);
      }
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      if (mountedRef.current) setLoadError(msg);
    } finally {
      if (mountedRef.current) setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadData();
  }, [loadData]);

  // Count enabled ACP agents per runner for sidebar badge
  const enabledCountByRunner = useMemo(() => {
    const map: Record<string, number> = {};
    for (const c of configs) {
      if (c.enabled) {
        map[c.runner_id] = (map[c.runner_id] || 0) + 1;
      }
    }
    return map;
  }, [configs]);

  // Only explicitly added agents are listed for a Runner; nothing is shown by default.
  const configuredAgents = useMemo(
    () => configs.filter((c) => c.runner_id === selectedRunnerId),
    [configs, selectedRunnerId],
  );

  const availableBuiltinIds = useMemo(() => {
    const added = new Set(configuredAgents.map((c) => c.agent_id));
    return acpBuiltinOrder.filter((id) => !added.has(id));
  }, [configuredAgents]);

  const upsertLocalConfig = useCallback((updated: ACPAgentConfig) => {
    setConfigs((prev) => {
      const idx = prev.findIndex(
        (c) => c.runner_id === updated.runner_id && c.agent_id === updated.agent_id,
      );
      if (idx >= 0) {
        const next = [...prev];
        next[idx] = updated;
        return next;
      }
      return [...prev, updated];
    });
  }, []);

  const patchLocalConfig = useCallback(
    (runnerId: string, agentId: string, patch: Partial<ACPAgentConfig>) => {
      setConfigs((prev) =>
        prev.map((c) =>
          c.runner_id === runnerId && c.agent_id === agentId ? { ...c, ...patch } : c,
        ),
      );
    },
    [],
  );

  const agentLabel = useCallback(
    (cfg: Pick<ACPAgentConfig, 'agent_id' | 'name' | 'probe'>) => {
      if (isBuiltinACP(cfg.agent_id)) {
        return formatMsg(locale, BUILTIN_META[cfg.agent_id].nameKey);
      }
      return acpDisplayName(cfg as ACPConfig);
    },
    [locale],
  );

  const saveGlobalTools = useCallback(
    async (nextTools: string[]) => {
      setSavingTools(true);
      try {
        const resp = await apiFetch<{ tools?: string[] }>('/api/v1/acp/tools', {
          method: 'PUT',
          body: JSON.stringify({ tools: nextTools }),
        });
        const saved = Array.isArray(resp?.tools) ? resp.tools : nextTools;
        if (mountedRef.current) {
          setGlobalTools(saved);
          setConfigs((prev) => prev.map((c) => ({ ...c, tools: saved })));
        }
        flash(formatMsg(locale, 'settings.acp.toolsSaved', { count: saved.length }));
        void refreshInitialData();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        flash(formatMsg(locale, 'settings.acp.saveFailed', { error: msg }), true);
      } finally {
        if (mountedRef.current) setSavingTools(false);
      }
    },
    [flash, locale, refreshInitialData],
  );

  const handleToggleGlobalTool = (group: ACPToolGroup) => {
    if (savingTools) return;
    const set = new Set(globalTools);
    if (set.has(group)) set.delete(group);
    else set.add(group);
    const nextTools = ACP_TOOL_GROUPS.filter((g) => set.has(g));
    void saveGlobalTools(nextTools);
  };

  const handleAllowAllTools = () => {
    if (savingTools) return;
    void saveGlobalTools([...ACP_TOOL_GROUPS]);
  };

  const handleRevokeAllTools = () => {
    if (savingTools) return;
    void saveGlobalTools([]);
  };

  const refreshUsage = useCallback(
    async (
      runnerId: string,
      cfg: ACPAgentConfig,
      opts?: { silent?: boolean },
    ) => {
      if (!runnerId) return;
      const key = `${runnerId}::${cfg.agent_id}`;
      if (refreshingUsageRef.current.has(key)) return;
      refreshingUsageRef.current.add(key);
      setRefreshingUsage((prev) => ({ ...prev, [key]: true }));
      try {
        const raw = await apiFetch<unknown>('/api/v1/acp/usage', {
          method: 'POST',
          body: JSON.stringify({
            runner_id: runnerId,
            agent_id: cfg.agent_id,
            command: cfg.usage_command || '',
          }),
        });
        const usage = normalizeACPUsageResult(raw);
        if (!mountedRef.current) return;
        patchLocalConfig(runnerId, cfg.agent_id, { usage });
        useNexStore.getState().patchACPUsage(runnerId, cfg.agent_id, usage);
        if (usage.supported && usage.error && !opts?.silent) {
          flash(formatMsg(locale, 'settings.acp.usageFailed', { error: usage.error }), true);
        }
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        if (mountedRef.current) {
          // Keep the last good cached usage on transient failures; only surface the
          // error if there is nothing cached to display.
          setConfigs((prev) =>
            prev.map((c) =>
              c.runner_id === runnerId && c.agent_id === cfg.agent_id && !c.usage
                ? {
                    ...c,
                    usage: normalizeACPUsageResult({
                      supported: true,
                      ok: false,
                      error: msg,
                      fetched_at: new Date().toISOString(),
                    }),
                  }
                : c,
            ),
          );
        }
        if (!opts?.silent) {
          flash(formatMsg(locale, 'settings.acp.usageFailed', { error: msg }), true);
        }
      } finally {
        refreshingUsageRef.current.delete(key);
        if (mountedRef.current) {
          setRefreshingUsage((prev) => ({ ...prev, [key]: false }));
        }
      }
    },
    [flash, locale, patchLocalConfig],
  );

  const runProbe = useCallback(
    async (
      runnerId: string,
      cfg: ACPAgentConfig,
      opts?: { silentSuccess?: boolean; silentError?: boolean; skipUsage?: boolean },
    ) => {
      if (!runnerId) return;
      const runnerObj = runners.find((r) => r.id === runnerId);
      if (runnerObj && runnerObj.status === 'online' && !runnerSupportsACP(runnerObj)) {
        const errMsg = formatMsg(locale, 'settings.acp.runnerOutdated', {
          runner: runnerObj.name || runnerObj.id,
          version: (runnerObj.version || 'unknown').replace(/^v/, ''),
        });
        const failedProbe = normalizeACPProbeResult({ error: errMsg });
        patchLocalConfig(runnerId, cfg.agent_id, { probe: failedProbe });
        if (!opts?.silentError) flash(errMsg, true);
        return;
      }

      const key = `${runnerId}::${cfg.agent_id}`;
      if (probingRef.current.has(key)) return;
      probingRef.current.add(key);
      setProbingAgents((prev) => ({ ...prev, [key]: true }));
      try {
        const raw = await apiFetch<unknown>('/api/v1/acp/probe', {
          method: 'POST',
          body: JSON.stringify({
            runner_id: runnerId,
            agent_id: cfg.agent_id,
            command: cfg.command || '',
          }),
        });
        const probe = normalizeACPProbeResult(raw);
        if (!mountedRef.current) return;
        const mergedCfg: ACPAgentConfig = { ...cfg, probe };
        patchLocalConfig(runnerId, cfg.agent_id, { probe });
        if (probe.error) {
          if (!opts?.silentError) {
            flash(formatMsg(locale, 'settings.acp.probeFailed', { error: probe.error }), true);
          }
        } else {
          if (!opts?.silentSuccess) {
            flash(
              formatMsg(locale, 'settings.acp.probeDone', {
                agent: agentLabel(cfg),
                version: probe.version || '—',
              }),
            );
          }
          if (!opts?.skipUsage && isRunnerOnline && runnerHasACP && acpSupportsUsage(mergedCfg)) {
            void refreshUsage(runnerId, mergedCfg, { silent: true });
          }
        }
        void refreshInitialData();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        if (mountedRef.current && !(opts?.silentError && cfg.probe && !cfg.probe.error)) {
          patchLocalConfig(runnerId, cfg.agent_id, {
            probe: normalizeACPProbeResult({ error: msg }),
          });
        }
        if (!opts?.silentError) {
          flash(formatMsg(locale, 'settings.acp.probeFailed', { error: msg }), true);
        }
      } finally {
        probingRef.current.delete(key);
        if (mountedRef.current) {
          setProbingAgents((prev) => ({ ...prev, [key]: false }));
        }
      }
    },
    [agentLabel, flash, isRunnerOnline, locale, patchLocalConfig, refreshInitialData, refreshUsage, runnerHasACP, runners],
  );

  const refreshRunnerAgents = useCallback(
    (runnerId: string, agents: ACPAgentConfig[], opts?: { silent?: boolean }) => {
      if (!runnerId || agents.length === 0) return;
      let triggered = false;
      for (const cfg of agents) {
        if (opts?.silent && looksMissingBinary(cfg.probe)) continue;
        triggered = true;
        const shouldRefreshUsage = acpSupportsUsage(cfg) && (!cfg.probe || isSignedIn(cfg.probe));
        void runProbe(runnerId, cfg, {
          silentSuccess: true,
          silentError: Boolean(opts?.silent),
          skipUsage: shouldRefreshUsage,
        });
        if (shouldRefreshUsage) {
          void refreshUsage(runnerId, cfg, { silent: Boolean(opts?.silent) });
        }
      }
      if (triggered) {
        lastAutoRefreshByRunner.set(runnerId, Date.now());
      }
    },
    [refreshUsage, runProbe],
  );

  // Automatically refresh configured ACP agents (probe + quota usage) when entering
  // Model Settings → ACP Agent or switching to an online ACP-capable Runner,
  // throttled per Runner with a 60-second cooldown across tab/settings remounts.
  useEffect(() => {
    if (!hasLoaded || !selectedRunnerId || !isRunnerOnline || !runnerHasACP) return;
    if (autoRefreshedRunnersRef.current.has(selectedRunnerId)) return;
    autoRefreshedRunnersRef.current.add(selectedRunnerId);
    const targets = configs.filter((c) => c.runner_id === selectedRunnerId);
    if (targets.length === 0) return;
    const lastAt = lastAutoRefreshByRunner.get(selectedRunnerId) ?? 0;
    if (Date.now() - lastAt < ACP_AUTO_REFRESH_COOLDOWN_MS) return;
    refreshRunnerAgents(selectedRunnerId, targets, { silent: true });
  }, [configs, hasLoaded, isRunnerOnline, refreshRunnerAgents, runnerHasACP, selectedRunnerId]);

  const persistAgentConfig = useCallback(
    async (
      nextCfg: ACPAgentConfig,
      opts?: { autoProbe?: boolean; silentToast?: boolean },
    ): Promise<ACPAgentConfig | null> => {
      const key = `${nextCfg.runner_id}::${nextCfg.agent_id}`;
      setSavingAgents((prev) => ({ ...prev, [key]: true }));
      try {
        const raw = await apiFetch<unknown>('/api/v1/acp/agents', {
          method: 'PUT',
          body: JSON.stringify({
            runner_id: nextCfg.runner_id,
            agent_id: nextCfg.agent_id,
            name: nextCfg.name || '',
            command: nextCfg.command || '',
            usage_command: nextCfg.usage_command || '',
            enabled: nextCfg.enabled,
            tools: globalTools,
          }),
        });
        const normalized = normalizeACPAgentConfig(raw) || {
          ...nextCfg,
          tools: globalTools,
        };
        const merged: ACPAgentConfig = {
          ...normalized,
          probe: normalized.probe ?? nextCfg.probe ?? null,
          usage: normalized.usage ?? null,
        };
        if (mountedRef.current) {
          upsertLocalConfig(merged);
        }
        if (!opts?.silentToast) {
          flash(formatMsg(locale, 'settings.acp.saved', { agent: agentLabel(merged) }));
        }
        void refreshInitialData();
        if (opts?.autoProbe && isRunnerOnline && runnerHasACP) {
          void runProbe(merged.runner_id, merged);
        }
        return merged;
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        flash(formatMsg(locale, 'settings.acp.saveFailed', { error: msg }), true);
        return null;
      } finally {
        if (mountedRef.current) {
          setSavingAgents((prev) => ({ ...prev, [key]: false }));
        }
      }
    },
    [agentLabel, flash, globalTools, isRunnerOnline, locale, refreshInitialData, runProbe, runnerHasACP, upsertLocalConfig],
  );

  const handleToggleEnabled = (cfg: ACPAgentConfig) => {
    const nextEnabled = !cfg.enabled;
    const key = `${cfg.runner_id}::${cfg.agent_id}`;
    const draftCmd = commandDrafts[key];
    const nextCmd = draftCmd !== undefined ? draftCmd.trim() : cfg.command || '';
    void persistAgentConfig(
      { ...cfg, command: nextCmd || undefined, enabled: nextEnabled },
      { autoProbe: nextEnabled && isRunnerOnline && runnerHasACP },
    );
  };

  const handleSaveCommand = (cfg: ACPAgentConfig) => {
    const key = `${cfg.runner_id}::${cfg.agent_id}`;
    const nextCmd = (commandDrafts[key] ?? cfg.command ?? '').trim();
    if (!isBuiltinACP(cfg.agent_id) && !nextCmd) {
      flash(formatMsg(locale, 'settings.acp.customValidation'), true);
      return;
    }
    void persistAgentConfig(
      { ...cfg, command: nextCmd || undefined, probe: null },
      { autoProbe: cfg.enabled && isRunnerOnline && runnerHasACP },
    );
  };

  const handleSaveUsageCommand = async (cfg: ACPAgentConfig) => {
    const key = `${cfg.runner_id}::${cfg.agent_id}`;
    const nextCmd = (usageCommandDrafts[key] ?? cfg.usage_command ?? '').trim();
    const saved = await persistAgentConfig(
      { ...cfg, usage_command: nextCmd || undefined, usage: null },
      { silentToast: true },
    );
    if (saved) {
      flash(formatMsg(locale, 'settings.acp.usageCommandSaved', { agent: agentLabel(saved) }));
      if (isRunnerOnline && runnerHasACP) {
        void refreshUsage(saved.runner_id, saved);
      }
    }
  };

  const handleInstallAgent = async (cfg: ACPAgentConfig) => {
    if (!selectedRunnerId || !isRunnerOnline || !runnerHasACP || !isBuiltinACP(cfg.agent_id)) return;
    const key = `${selectedRunnerId}::${cfg.agent_id}`;
    setInstallingAgents((prev) => ({ ...prev, [key]: true }));
    try {
      const res = await apiFetch<ACPInstallResult>('/api/v1/acp/install', {
        method: 'POST',
        body: JSON.stringify({ runner_id: selectedRunnerId, agent_id: cfg.agent_id }),
      });
      if (!mountedRef.current) return;
      setInstallOutputs((prev) => ({ ...prev, [key]: res }));
      if (res.error || !res.installed) {
        flash(
          formatMsg(locale, 'settings.acp.installFailed', { error: res.error || 'unknown error' }),
          true,
        );
        return;
      }
      flash(
        formatMsg(locale, 'settings.acp.installDone', {
          agent: agentLabel(cfg),
          runner: activeRunner?.name || selectedRunnerId,
        }),
      );
      void runProbe(selectedRunnerId, cfg);
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      flash(formatMsg(locale, 'settings.acp.installFailed', { error: msg }), true);
    } finally {
      if (mountedRef.current) {
        setInstallingAgents((prev) => ({ ...prev, [key]: false }));
      }
    }
  };

  const handleTriggerLogin = async (cfg: ACPAgentConfig) => {
    if (!selectedRunnerId || !isRunnerOnline || !runnerHasACP) return;
    const key = `${selectedRunnerId}::${cfg.agent_id}`;
    setLoggingInAgents((prev) => ({ ...prev, [key]: true }));
    try {
      const res = await apiFetch<ACPLoginResult>('/api/v1/acp/login', {
        method: 'POST',
        body: JSON.stringify({ runner_id: selectedRunnerId, agent_id: cfg.agent_id }),
      });
      if (!mountedRef.current) return;
      setLoginResults((prev) => ({ ...prev, [key]: res }));
      if (res.error) {
        flash(formatMsg(locale, 'settings.acp.loginFailed', { error: res.error }), true);
        return;
      }
      if (res.url && typeof window !== 'undefined' && typeof window.open === 'function') {
        window.open(res.url, '_blank', 'noopener,noreferrer');
      }
      flash(
        formatMsg(locale, 'settings.acp.loginStarted', {
          runner: activeRunner?.name || selectedRunnerId,
        }),
      );
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      flash(formatMsg(locale, 'settings.acp.loginFailed', { error: msg }), true);
    } finally {
      if (mountedRef.current) {
        setLoggingInAgents((prev) => ({ ...prev, [key]: false }));
      }
    }
  };

  const closePicker = () => {
    setPickerOpen(false);
    setPickerMode('list');
  };

  const handleAddBuiltinAgent = async (agentId: BuiltinACPAgentId) => {
    if (!selectedRunnerId || addingCustom) return;
    setAddingCustom(true);
    try {
      const saved = await persistAgentConfig(
        {
          runner_id: selectedRunnerId,
          agent_id: agentId,
          enabled: false,
          tools: globalTools,
          probe: null,
        },
        { autoProbe: isRunnerOnline && runnerHasACP, silentToast: true },
      );
      if (saved && mountedRef.current) {
        flash(formatMsg(locale, 'settings.acp.agentAdded', { agent: agentLabel(saved) }));
        closePicker();
      }
    } finally {
      if (mountedRef.current) setAddingCustom(false);
    }
  };

  const handleAddCustomAgent = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedRunnerId || addingCustom) return;
    const id = customId.trim().toLowerCase();
    const name = customName.trim();
    const cmd = customCmd.trim();
    if (!CUSTOM_ID_RE.test(id) || !cmd) {
      flash(formatMsg(locale, 'settings.acp.customValidation'), true);
      return;
    }
    setAddingCustom(true);
    try {
      const saved = await persistAgentConfig(
        {
          runner_id: selectedRunnerId,
          agent_id: id,
          name: name || id,
          command: cmd,
          enabled: false,
          tools: globalTools,
          probe: null,
        },
        { autoProbe: isRunnerOnline && runnerHasACP, silentToast: true },
      );
      if (saved && mountedRef.current) {
        flash(formatMsg(locale, 'settings.acp.customAdded', { agent: name || id }));
        setCustomId('');
        setCustomName('');
        setCustomCmd('');
        closePicker();
      }
    } finally {
      if (mountedRef.current) setAddingCustom(false);
    }
  };

  const handleDeleteAgent = async (cfg: ACPAgentConfig) => {
    const key = `${cfg.runner_id}::${cfg.agent_id}`;
    setSavingAgents((prev) => ({ ...prev, [key]: true }));
    try {
      await apiFetch(
        `/api/v1/acp/agents?runner_id=${encodeURIComponent(cfg.runner_id)}&agent_id=${encodeURIComponent(cfg.agent_id)}`,
        { method: 'DELETE' },
      );
      if (mountedRef.current) {
        setConfigs((prev) =>
          prev.filter((c) => !(c.runner_id === cfg.runner_id && c.agent_id === cfg.agent_id)),
        );
      }
      flash(formatMsg(locale, 'settings.acp.agentRemoved', { agent: agentLabel(cfg) }));
      void refreshInitialData();
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      flash(formatMsg(locale, 'settings.acp.saveFailed', { error: msg }), true);
    } finally {
      if (mountedRef.current) {
        setSavingAgents((prev) => ({ ...prev, [key]: false }));
      }
    }
  };

  const handleUpgradeRunner = async () => {
    if (!activeRunner || upgradingRunner) return;
    setUpgradingRunner(true);
    try {
      const res = await triggerRunnerUpdate(activeRunner.id);
      if (!res.ok) {
        flash(res.error || 'Runner update failed', true);
      }
    } finally {
      if (mountedRef.current) setUpgradingRunner(false);
    }
  };

  const allToolsEnabled = globalTools.length >= ACP_TOOL_GROUPS.length;
  const activeRunnerVersionRaw = (activeRunner?.version || 'unknown').replace(/^v/, '');
  const anyRunnerRefreshing = configuredAgents.some((cfg) => {
    const k = `${selectedRunnerId}::${cfg.agent_id}`;
    return Boolean(probingAgents[k] || refreshingUsage[k]);
  });

  return (
    <div className="mt-4 space-y-4" data-testid="settings-acp-panel">
      {/* Master-detail split layout matching the Providers & Chat Models tab */}
      <div className="grid grid-cols-1 overflow-hidden rounded-2xl border border-border bg-card md:grid-cols-[220px_minmax(0,1fr)]">
        {/* Left: Runner sidebar */}
        <aside
          data-testid="acp-runner-sidebar"
          className="space-y-1 border-b border-border p-3 md:border-r md:border-b-0"
        >
          <div className="px-2.5 py-1 text-ui-xs font-medium text-foreground-subtlest">
            {formatMsg(locale, 'settings.acp.runnerLabel')}
          </div>
          {runners.length === 0 ? (
            <p className="px-2.5 py-2 text-ui-sm text-foreground-subtlest">
              {formatMsg(locale, 'settings.acp.noRunners')}
            </p>
          ) : (
            runners.map((r) => {
              const active = r.id === selectedRunnerId;
              const online = r.status === 'online';
              const enabledCount = enabledCountByRunner[r.id] || 0;
              const ver = formatRunnerVersion(r.version);
              return (
                <button
                  key={r.id}
                  type="button"
                  data-testid={`acp-runner-item-${r.id}`}
                  aria-pressed={active}
                  onClick={() => {
                    setSelectedRunnerId(r.id);
                    closePicker();
                  }}
                  className={`flex w-full items-center justify-between gap-2 rounded-lg px-2 py-1.5 text-left transition-colors ${
                    active
                      ? 'bg-selected font-medium text-foreground'
                      : 'text-foreground-subtle hover:bg-hover hover:text-foreground'
                  }`}
                >
                  <span className="flex min-w-0 items-center gap-2">
                    <span
                      className={`size-2 shrink-0 rounded-full ${
                        online ? 'bg-success' : 'bg-foreground-subtlest'
                      }`}
                    />
                    <span className="min-w-0">
                      <span className="block truncate text-ui-base">{r.name || r.id}</span>
                      <span className="block truncate text-ui-xs text-foreground-subtlest">
                        {r.os}/{r.arch}
                        {ver ? ` · ${ver}` : ''}
                      </span>
                    </span>
                  </span>
                  {enabledCount > 0 && (
                    <span className="shrink-0 rounded-md bg-tag px-1.5 py-0.5 text-ui-xs text-foreground-subtle">
                      {enabledCount}
                    </span>
                  )}
                </button>
              );
            })
          )}
        </aside>

        {/* Right: Selected Runner detail */}
        <div className="min-w-0 p-5">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-0">
              <div className="flex items-center gap-2">
                <Server className="size-[18px] shrink-0 text-foreground" />
                <h3 className="truncate text-ui-lg font-semibold text-foreground">
                  {activeRunner
                    ? activeRunner.name || activeRunner.id
                    : formatMsg(locale, 'settings.acp.title')}
                </h3>
                {activeRunner && (
                  <span className="shrink-0 font-mono text-ui-xs text-foreground-subtlest">
                    {activeRunner.id}
                  </span>
                )}
              </div>
              <p className="mt-2 text-ui-sm leading-relaxed text-foreground-subtle">
                {formatMsg(locale, 'settings.acp.desc')}
              </p>
            </div>
            {activeRunner && (
              <span
                className={`shrink-0 rounded-md px-1.5 py-0.5 text-ui-xs font-medium ${
                  isRunnerOnline
                    ? 'bg-success-surface text-success-surface-fg'
                    : 'bg-surface text-foreground-subtle'
                }`}
              >
                {isRunnerOnline ? 'online' : 'offline'}
              </span>
            )}
          </div>

          <div className="mt-3 flex items-start gap-2 rounded-xl border border-border bg-surface/50 px-3 py-2 text-ui-xs leading-relaxed text-foreground-subtle">
            <ShieldAlert className="mt-0.5 size-3.5 shrink-0" />
            <div>
              <span className="font-medium text-foreground">
                {formatMsg(locale, 'settings.acp.securityLabel')}:{' '}
              </span>
              {formatMsg(locale, 'settings.acp.securityDesc')}
            </div>
          </div>

          {/* Outdated runner notice (gentle warning tone, not destructive red) */}
          {activeRunner && isRunnerOnline && !runnerHasACP && (
            <div
              data-testid="acp-runner-outdated-banner"
              className="mt-3 flex flex-wrap items-center justify-between gap-3 rounded-xl border border-warning/30 bg-warning-surface px-3.5 py-2.5 text-ui-sm text-warning-surface-fg"
            >
              <div className="flex min-w-0 flex-1 items-start gap-2">
                <AlertTriangle className="mt-0.5 size-4 shrink-0" />
                <p className="leading-relaxed">
                  {formatMsg(locale, 'settings.acp.runnerOutdated', {
                    runner: activeRunner.name || activeRunner.id,
                    version: activeRunnerVersionRaw,
                  })}
                </p>
              </div>
              <button
                type="button"
                data-testid="acp-upgrade-runner-btn"
                disabled={upgradingRunner}
                onClick={() => void handleUpgradeRunner()}
                className="inline-flex h-7 shrink-0 items-center rounded-lg bg-primary px-2.5 text-ui-xs font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50"
              >
                {formatMsg(locale, 'settings.acp.upgradeRunnerBtn')}
              </button>
            </div>
          )}

          {/* Offline notice (neutral) */}
          {activeRunner && !isRunnerOnline && (
            <div className="mt-3 flex items-start gap-2 rounded-xl border border-border bg-surface/50 px-3 py-2 text-ui-xs text-foreground-subtle">
              <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
              <span>
                {formatMsg(locale, 'settings.acp.offlineDesc', {
                  runner: activeRunner.name || activeRunner.id,
                })}
              </span>
            </div>
          )}

          {loading && configs.length === 0 && (
            <div
              data-testid="acp-initial-loading"
              className="mt-3 space-y-2.5 rounded-xl border border-border bg-surface/50 p-4"
            >
              <div className="flex items-center gap-2 text-ui-sm text-foreground-subtle">
                <LoaderCircle className="size-4 shrink-0 animate-spin text-primary" />
                <span>{formatMsg(locale, 'settings.acp.loading')}</span>
              </div>
              <div className="space-y-2 animate-pulse">
                <div className="h-3 w-1/3 rounded bg-tag" />
                <div className="h-14 w-full rounded-lg bg-tag/60" />
              </div>
            </div>
          )}
          {loadError && (
            <div className="mt-3 rounded-xl border border-warning/30 bg-warning-surface p-4 text-ui-sm text-warning-surface-fg">
              {formatMsg(locale, 'settings.acp.loadFailed', { error: loadError })}
            </div>
          )}

          {!selectedRunnerId ? (
            <div className="mt-4 rounded-xl border border-dashed border-border p-8 text-center text-ui-sm text-foreground-subtle">
              {formatMsg(locale, 'settings.acp.selectRunnerHint')}
            </div>
          ) : (
            <>
              {/* Section header + Refresh All + Add Agent */}
              <div className="mt-4 flex flex-wrap items-center justify-between gap-3 border-t border-border pt-4">
                <div className="flex items-center gap-2 text-ui-xs font-medium text-foreground-subtlest">
                  <span>{formatMsg(locale, 'settings.acp.agentsSectionTitle')}</span>
                  {anyRunnerRefreshing && (
                    <span
                      data-testid="acp-runner-refreshing-badge"
                      className="inline-flex items-center gap-1 rounded-full border border-border bg-surface px-2 py-0.5 text-[11px] font-normal text-foreground-subtle"
                    >
                      <LoaderCircle className="size-3 animate-spin text-primary" />
                      <span>{formatMsg(locale, 'settings.acp.refreshingAll')}</span>
                    </span>
                  )}
                </div>
                <div className="flex items-center gap-2">
                  {configuredAgents.length > 0 && (
                    <button
                      type="button"
                      data-testid="acp-refresh-all-btn"
                      disabled={!isRunnerOnline || !runnerHasACP || anyRunnerRefreshing}
                      onClick={() => refreshRunnerAgents(selectedRunnerId, configuredAgents)}
                      className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-2.5 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover disabled:cursor-not-allowed disabled:opacity-50"
                    >
                      <RefreshCw className={`size-3.5 ${anyRunnerRefreshing ? 'animate-spin' : ''}`} />
                      <span>
                        {formatMsg(
                          locale,
                          anyRunnerRefreshing ? 'settings.acp.refreshingAll' : 'settings.acp.refreshAllBtn',
                        )}
                      </span>
                    </button>
                  )}
                  <button
                    type="button"
                    data-testid="acp-add-agent-btn"
                    onClick={() => {
                      setPickerMode('list');
                      setPickerOpen(true);
                    }}
                    className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-primary px-3 text-ui-xs font-medium text-primary-foreground transition-opacity hover:opacity-90"
                  >
                    <Plus className="size-3.5" />
                    <span>{formatMsg(locale, 'settings.acp.addAgentBtn')}</span>
                  </button>
                </div>
              </div>

              {configuredAgents.length === 0 ? (
                <div
                  data-testid="acp-empty-agents"
                  className="mt-3 flex flex-col items-center justify-center gap-1.5 rounded-xl border border-dashed border-border px-4 py-8 text-center"
                >
                  <Terminal className="size-5 text-foreground-subtlest" />
                  <div className="text-ui-sm font-medium text-foreground">
                    {formatMsg(locale, 'settings.acp.emptyAgentsTitle')}
                  </div>
                  <div className="max-w-[420px] text-ui-xs leading-relaxed text-foreground-subtle">
                    {formatMsg(locale, 'settings.acp.emptyAgentsDesc')}
                  </div>
                </div>
              ) : (
                <div className="mt-3 space-y-3">
                  {configuredAgents.map((cfg) => {
                    const agentId = cfg.agent_id;
                    const builtin = isBuiltinACP(agentId);
                    const key = `${selectedRunnerId}::${agentId}`;
                    const isSaving = Boolean(savingAgents[key]);
                    const isProbing = Boolean(probingAgents[key]);
                    const isLoggingIn = Boolean(loggingInAgents[key]);
                    const isInstalling = Boolean(installingAgents[key]);
                    const loginInfo = loginResults[key];
                    const installInfo = installOutputs[key];
                    const probe = cfg.probe;
                    const name = agentLabel(cfg);
                    const defaultCmd = acpDefaultCommands[agentId] || '';
                    const cmdDraft = commandDrafts[key] ?? cfg.command ?? '';
                    const cmdDirty = cmdDraft.trim() !== (cfg.command || '').trim();
                    const missingBinary = looksMissingBinary(probe);
                    const signedIn = isSignedIn(probe);
                    const loginCmd = probe?.login_command || acpDefaultLoginCommands[agentId] || '';
                    const installCmd = probe?.install_command || acpDefaultInstallCommands[agentId] || '';
                    const protocolMismatch =
                      probe && !probe.error && probe.protocol_version > 0 && probe.protocol_version !== 1;
                    const activeCaps = probe
                      ? CAPABILITY_KEYS.filter((c) => Boolean(probe[c.field]))
                      : [];
                    const sortedEfforts = sortACPEffortOptions(probe?.efforts);
                    const usage = cfg.usage ?? null;
                    const effectiveAccount = (probe?.account || usage?.account || '').trim();
                    const effectivePlan = (probe?.plan || usage?.plan || '').trim();
                    const isRefreshingUsage = Boolean(refreshingUsage[key]);
                    const hasUsageData = Boolean(
                      usage && usage.supported && (usage.groups.length > 0 || Boolean(usage.raw_text)),
                    );
                    const defaultUsageCmd = acpDefaultUsageCommands[agentId] || '';
                    const usageCmdDraft = usageCommandDrafts[key] ?? cfg.usage_command ?? '';
                    const usageCmdDirty = usageCmdDraft.trim() !== (cfg.usage_command || '').trim();
                    const usageUnsupported = usage
                      ? !usage.supported
                      : !defaultUsageCmd && !cfg.usage_command;

                    return (
                      <div
                        key={agentId}
                        data-testid={`acp-agent-card-${agentId}`}
                        className="rounded-xl border border-border bg-surface/50 p-4"
                      >
                        {/* Card header */}
                        <div className="flex flex-wrap items-center justify-between gap-3">
                          <div className="flex min-w-0 items-center gap-2.5">
                            <div className="flex size-8 shrink-0 items-center justify-center rounded-lg border border-border bg-card text-foreground-subtle">
                              <Terminal className="size-4" />
                            </div>
                            <div className="min-w-0">
                              <div className="flex flex-wrap items-center gap-2">
                                <span className="text-ui-base font-semibold text-foreground">
                                  {name}
                                </span>
                                <span className="rounded-md bg-tag px-1.5 py-0.5 font-mono text-ui-xs text-foreground-subtle">
                                  acp:{agentId}
                                </span>
                                <span
                                  className={`rounded-md px-1.5 py-0.5 text-ui-xs font-medium ${
                                    cfg.enabled
                                      ? 'bg-success-surface text-success-surface-fg'
                                      : 'bg-surface text-foreground-subtle'
                                  }`}
                                >
                                  {formatMsg(
                                    locale,
                                    cfg.enabled ? 'settings.acp.enabled' : 'settings.acp.disabled',
                                  )}
                                </span>
                              </div>
                              <div className="mt-0.5 max-w-[420px] truncate font-mono text-ui-xs text-foreground-subtlest">
                                {cfg.command || defaultCmd}
                              </div>
                            </div>
                          </div>

                          <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                            {builtin && !signedIn && (missingBinary || !probe) && (
                              <button
                                type="button"
                                data-testid={`acp-install-btn-${agentId}`}
                                disabled={!isRunnerOnline || !runnerHasACP || isInstalling}
                                onClick={() => void handleInstallAgent(cfg)}
                                className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-2.5 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover disabled:cursor-not-allowed disabled:opacity-50"
                              >
                                <Download className={`size-3.5 ${isInstalling ? 'animate-bounce' : ''}`} />
                                {formatMsg(
                                  locale,
                                  isInstalling ? 'settings.acp.installing' : 'settings.acp.installBtn',
                                )}
                              </button>
                            )}

                            {signedIn ? (
                              <span
                                data-testid={`acp-login-status-${agentId}`}
                                className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-success/30 bg-success-surface px-2.5 text-ui-xs font-medium text-success-surface-fg"
                              >
                                <CheckCircle2 className="size-3.5" />
                                {formatMsg(locale, 'settings.acp.loggedInBtn')}
                              </span>
                            ) : (
                              builtin &&
                              !missingBinary && (
                                <button
                                  type="button"
                                  data-testid={`acp-login-btn-${agentId}`}
                                  disabled={!isRunnerOnline || !runnerHasACP || isLoggingIn}
                                  onClick={() => void handleTriggerLogin(cfg)}
                                  className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-2.5 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover disabled:cursor-not-allowed disabled:opacity-50"
                                >
                                  <LogIn className="size-3.5" />
                                  {formatMsg(
                                    locale,
                                    isLoggingIn ? 'settings.acp.loggingIn' : 'settings.acp.loginBtn',
                                  )}
                                </button>
                              )
                            )}

                            <button
                              type="button"
                              data-testid={`acp-probe-btn-${agentId}`}
                              disabled={!isRunnerOnline || !runnerHasACP || isProbing}
                              onClick={() => void runProbe(selectedRunnerId, cfg)}
                              className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-2.5 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover disabled:cursor-not-allowed disabled:opacity-50"
                            >
                              <RefreshCw className={`size-3.5 ${isProbing ? 'animate-spin' : ''}`} />
                              {formatMsg(locale, isProbing ? 'settings.acp.probing' : 'settings.acp.probeBtn')}
                            </button>

                            <button
                              type="button"
                              data-testid={`acp-delete-btn-${agentId}`}
                              disabled={isSaving}
                              onClick={() => void handleDeleteAgent(cfg)}
                              aria-label={formatMsg(locale, 'settings.acp.removeBtn')}
                              title={formatMsg(locale, 'settings.acp.removeBtn')}
                              className="flex size-8 items-center justify-center rounded-lg text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground disabled:opacity-50"
                            >
                              <Trash2 className="size-4" />
                            </button>

                            <SwitchControl
                              checked={cfg.enabled}
                              disabled={isSaving}
                              onToggle={() => handleToggleEnabled(cfg)}
                              ariaLabel={`${name} ${formatMsg(locale, 'settings.acp.enabled')}`}
                              testId={`acp-enable-toggle-${agentId}`}
                            />
                          </div>
                        </div>

                        {/* Startup command override */}
                        <div className="mt-3 flex flex-wrap items-center gap-2">
                          <label className="shrink-0 text-ui-xs text-foreground-subtlest">
                            {formatMsg(locale, 'settings.acp.commandLabel')}
                          </label>
                          <input
                            type="text"
                            data-testid={`acp-cmd-input-${agentId}`}
                            value={cmdDraft}
                            onChange={(e) =>
                              setCommandDrafts((prev) => ({ ...prev, [key]: e.target.value }))
                            }
                            placeholder={
                              defaultCmd
                                ? formatMsg(locale, 'settings.acp.commandPlaceholder', { defaultCmd })
                                : formatMsg(locale, 'settings.acp.customCmdPlaceholder')
                            }
                            className="h-8 min-w-[200px] flex-1 rounded-lg border border-border bg-input px-2.5 font-mono text-ui-xs text-foreground placeholder-foreground-subtlest focus:border-primary focus:outline-none"
                          />
                          {cmdDirty && (
                            <button
                              type="button"
                              data-testid={`acp-cmd-save-${agentId}`}
                              disabled={isSaving}
                              onClick={() => handleSaveCommand(cfg)}
                              className="h-8 rounded-lg bg-primary px-3 text-ui-xs font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50"
                            >
                              {formatMsg(locale, 'settings.acp.commandSaveBtn')}
                            </button>
                          )}
                        </div>

                        {/* Install output */}
                        {installInfo && (
                          <div
                            data-testid={`acp-install-output-${agentId}`}
                            className={`mt-3 space-y-1 rounded-xl border px-3 py-2 text-ui-xs ${
                              installInfo.error
                                ? 'border-warning/30 bg-warning-surface text-warning-surface-fg'
                                : 'border-success/30 bg-success-surface text-success-surface-fg'
                            }`}
                          >
                            {installInfo.command && (
                              <div className="font-mono">$ {installInfo.command}</div>
                            )}
                            {installInfo.error && <div>{installInfo.error}</div>}
                            {installInfo.output && (
                              <pre className="max-h-28 overflow-auto whitespace-pre-wrap font-mono text-ui-xs text-foreground-subtle">
                                {installInfo.output}
                              </pre>
                            )}
                          </div>
                        )}

                        {/* Login URL / device code */}
                        {loginInfo && !loginInfo.error && (
                          <div
                            data-testid={`acp-login-info-${agentId}`}
                            className="mt-3 space-y-1.5 rounded-xl border border-border bg-card px-3.5 py-2.5 text-ui-sm"
                          >
                            <div className="flex flex-wrap items-center gap-2">
                              {loginInfo.url && (
                                <a
                                  href={loginInfo.url}
                                  target="_blank"
                                  rel="noopener noreferrer"
                                  className="inline-flex items-center gap-1 font-medium text-brand-blue underline break-all"
                                >
                                  <ExternalLink className="size-3.5" />
                                  {formatMsg(locale, 'settings.acp.loginOpenLink')}
                                </a>
                              )}
                              {loginInfo.code && (
                                <span className="rounded-md border border-border bg-surface px-2 py-0.5 font-mono text-ui-xs font-semibold text-foreground">
                                  {formatMsg(locale, 'settings.acp.loginCodeLabel', {
                                    code: loginInfo.code,
                                  })}
                                </span>
                              )}
                            </div>
                            {loginInfo.message && (
                              <pre className="max-h-28 overflow-auto whitespace-pre-wrap font-mono text-ui-xs leading-snug text-foreground-subtle">
                                {loginInfo.message}
                              </pre>
                            )}
                          </div>
                        )}

                        {/* Probe status */}
                        {!probe && isProbing ? (
                          <div
                            data-testid={`acp-probe-loading-${agentId}`}
                            className="mt-3 space-y-2.5 rounded-xl border border-border bg-card p-3"
                          >
                            <div className="flex items-center gap-2 text-ui-xs font-medium text-foreground-subtle">
                              <LoaderCircle className="size-3.5 shrink-0 animate-spin text-primary" />
                              <span>{formatMsg(locale, 'settings.acp.refreshingStatus')}</span>
                            </div>
                            <div className="grid grid-cols-1 gap-3 animate-pulse sm:grid-cols-3">
                              <div className="space-y-1.5">
                                <div className="h-2.5 w-12 rounded bg-tag" />
                                <div className="h-4 w-20 rounded bg-tag/70" />
                              </div>
                              <div className="space-y-1.5">
                                <div className="h-2.5 w-12 rounded bg-tag" />
                                <div className="h-4 w-10 rounded bg-tag/70" />
                              </div>
                              <div className="space-y-1.5">
                                <div className="h-2.5 w-16 rounded bg-tag" />
                                <div className="h-4 w-32 rounded bg-tag/70" />
                              </div>
                            </div>
                            <div className="flex flex-wrap gap-1.5 animate-pulse">
                              <div className="h-5 w-20 rounded-md bg-tag/70" />
                              <div className="h-5 w-24 rounded-md bg-tag/70" />
                              <div className="h-5 w-28 rounded-md bg-tag/70" />
                            </div>
                          </div>
                        ) : !probe ? (
                          <div className="mt-3 rounded-xl border border-dashed border-border px-3 py-2 text-ui-sm text-foreground-subtle">
                            {formatMsg(locale, 'settings.acp.notProbed')}
                          </div>
                        ) : probe.error ? (
                          <div
                            data-testid={`acp-probe-error-${agentId}`}
                            className="mt-3 flex items-start gap-2 rounded-xl border border-warning/30 bg-warning-surface px-3 py-2.5 text-ui-sm text-warning-surface-fg"
                          >
                            {isProbing ? (
                              <LoaderCircle className="mt-0.5 size-4 shrink-0 animate-spin" />
                            ) : (
                              <AlertTriangle className="mt-0.5 size-4 shrink-0" />
                            )}
                            <div className="min-w-0 space-y-1">
                              <div>
                                {isProbing
                                  ? formatMsg(locale, 'settings.acp.refreshingStatus')
                                  : formatMsg(locale, 'settings.acp.probeFailed', { error: probe.error })}
                              </div>
                              {!isProbing && missingBinary && installCmd && (
                                <div className="text-ui-xs opacity-80">
                                  {formatMsg(locale, 'settings.acp.notInstalled', {
                                    runner: activeRunner?.name || selectedRunnerId,
                                    command: installCmd,
                                  })}
                                </div>
                              )}
                              {!isProbing && looksUnauthenticated(probe) && loginCmd && (
                                <div className="text-ui-xs opacity-80">
                                  {formatMsg(locale, 'settings.acp.loginRequired', {
                                    command: loginCmd,
                                    runner: activeRunner?.name || selectedRunnerId,
                                  })}
                                </div>
                              )}
                            </div>
                          </div>
                        ) : (
                          <div className="relative mt-3 overflow-hidden rounded-xl border border-border bg-card p-3">
                            {isProbing && (
                              <div className="absolute inset-x-0 top-0 h-0.5 overflow-hidden bg-tag/60">
                                <div className="h-full w-full animate-pulse bg-primary/70" />
                              </div>
                            )}

                            {isProbing && (
                              <div
                                data-testid={`acp-probe-loading-${agentId}`}
                                className="mb-2.5 flex items-center gap-1.5 text-ui-xs font-medium text-primary"
                              >
                                <LoaderCircle className="size-3.5 shrink-0 animate-spin" />
                                <span>{formatMsg(locale, 'settings.acp.refreshingStatus')}</span>
                              </div>
                            )}

                            <div className={`space-y-2.5 transition-opacity ${isProbing ? 'opacity-60' : ''}`}>
                              {protocolMismatch && (
                                <div className="flex items-start gap-2 rounded-lg border border-warning/30 bg-warning-surface px-3 py-2 text-ui-xs text-warning-surface-fg">
                                  <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
                                  <span>
                                    {formatMsg(locale, 'settings.acp.protocolMismatch', {
                                      version: probe.protocol_version,
                                    })}
                                  </span>
                                </div>
                              )}

                              {(effectiveAccount || effectivePlan) && (
                                <div
                                  data-testid={`acp-identity-${agentId}`}
                                  className="grid grid-cols-1 gap-3 border-b border-border/60 pb-2.5 sm:grid-cols-2"
                                >
                                  {effectiveAccount && (
                                    <div data-testid={`acp-account-${agentId}`} className="min-w-0">
                                      <div className="text-ui-xs text-foreground-subtlest">
                                        {formatMsg(locale, 'settings.acp.accountLabel')}
                                      </div>
                                      <div className="mt-0.5 flex items-center gap-1.5 text-ui-sm font-medium text-foreground">
                                        <User className="size-3.5 shrink-0 text-foreground-subtlest" />
                                        <span className="truncate" title={effectiveAccount}>
                                          {effectiveAccount}
                                        </span>
                                      </div>
                                    </div>
                                  )}
                                  {effectivePlan && (
                                    <div data-testid={`acp-plan-${agentId}`} className="min-w-0">
                                      <div className="text-ui-xs text-foreground-subtlest">
                                        {formatMsg(locale, 'settings.acp.planLabel')}
                                      </div>
                                      <div className="mt-0.5 flex items-center gap-1.5">
                                        <span className="inline-flex max-w-full items-center gap-1 rounded-md border border-primary/25 bg-primary/10 px-2 py-0.5 text-ui-xs font-medium text-foreground">
                                          <Crown className="size-3 shrink-0 text-primary" />
                                          <span className="truncate" title={effectivePlan}>
                                            {effectivePlan}
                                          </span>
                                        </span>
                                      </div>
                                    </div>
                                  )}
                                </div>
                              )}

                              <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                                <div>
                                  <div className="text-ui-xs text-foreground-subtlest">
                                    {formatMsg(locale, 'settings.acp.versionLabel')}
                                  </div>
                                  <div className="mt-0.5 font-mono text-ui-sm text-foreground">
                                    {probe.version || '—'}
                                  </div>
                                </div>
                                <div>
                                  <div className="text-ui-xs text-foreground-subtlest">
                                    {formatMsg(locale, 'settings.acp.protocolLabel')}
                                  </div>
                                  <div className="mt-0.5 font-mono text-ui-sm text-foreground">
                                    {probe.protocol_version ? `v${probe.protocol_version}` : '—'}
                                  </div>
                                </div>
                                <div>
                                  <div className="text-ui-xs text-foreground-subtlest">
                                    {formatMsg(locale, 'settings.acp.authLabel')}
                                  </div>
                                  <div className="mt-0.5 text-ui-sm text-foreground">
                                    {probe.auth_methods && probe.auth_methods.length > 0
                                      ? probe.auth_methods.join(', ')
                                      : formatMsg(locale, 'settings.acp.authNone')}
                                  </div>
                                </div>
                              </div>

                              <div className="flex flex-wrap items-center gap-1.5">
                                <span className="mr-1 text-ui-xs font-medium text-foreground-subtle">
                                  {formatMsg(locale, 'settings.acp.capLabel')}:
                                </span>
                                {activeCaps.length > 0 ? (
                                  activeCaps.map((c) => (
                                    <span
                                      key={c.field}
                                      className="inline-flex items-center gap-1 rounded-md border border-border bg-surface px-2 py-0.5 text-ui-xs text-foreground-subtle"
                                    >
                                      <CheckCircle2 className="size-3 text-success" />
                                      {formatMsg(locale, c.labelKey)}
                                    </span>
                                  ))
                                ) : (
                                  <span className="text-ui-xs text-foreground-subtlest">
                                    {formatMsg(locale, 'settings.acp.capNone')}
                                  </span>
                                )}
                              </div>

                              <div className="flex flex-wrap items-center gap-1.5">
                                <span className="mr-1 text-ui-xs font-medium text-foreground-subtle">
                                  {formatMsg(locale, 'settings.acp.modelsLabel')}:
                                </span>
                                {probe.models && probe.models.length > 0 ? (
                                  probe.models.map((m) => (
                                    <span
                                      key={m.value}
                                      title={m.value}
                                      className="rounded-md border border-border bg-surface px-2 py-0.5 text-ui-xs text-foreground-subtle"
                                    >
                                      {m.name || m.value}
                                    </span>
                                  ))
                                ) : (
                                  <span className="text-ui-xs text-foreground-subtlest">
                                    {formatMsg(locale, 'settings.acp.modelsNone')}
                                  </span>
                                )}
                              </div>

                              {sortedEfforts.length > 0 && (
                                <div className="flex flex-wrap items-center gap-1.5">
                                  <span className="mr-1 text-ui-xs font-medium text-foreground-subtle">
                                    {formatMsg(locale, 'settings.acp.effortsLabel')}:
                                  </span>
                                  {sortedEfforts.map((e) => (
                                    <span
                                      key={e.value}
                                      className="rounded-md border border-border bg-surface px-2 py-0.5 text-ui-xs text-foreground-subtle"
                                    >
                                      {e.name || e.value}
                                    </span>
                                  ))}
                                </div>
                              )}

                              {probe.modes && probe.modes.length > 0 && (
                                <div className="flex flex-wrap items-center gap-1.5">
                                  <span className="mr-1 text-ui-xs font-medium text-foreground-subtle">
                                    {formatMsg(locale, 'settings.acp.modesLabel')}:
                                  </span>
                                  {probe.modes.map((m) => (
                                    <span
                                      key={m.id}
                                      title={m.description || m.id}
                                      className={`rounded-md border px-2 py-0.5 text-ui-xs ${
                                        m.id === probe.current_mode
                                          ? 'border-primary/40 bg-primary/5 text-foreground'
                                          : 'border-border bg-surface text-foreground-subtle'
                                      }`}
                                    >
                                      {m.name || m.id}
                                    </span>
                                  ))}
                                </div>
                              )}
                            </div>
                          </div>
                        )}

                        {/* Usage / account quota */}
                        <div
                          data-testid={`acp-usage-section-${agentId}`}
                          className="relative mt-3 space-y-2.5 overflow-hidden rounded-xl border border-border bg-card p-3"
                        >
                          {isRefreshingUsage && (
                            <div className="absolute inset-x-0 top-0 h-0.5 overflow-hidden bg-tag/60">
                              <div className="h-full w-full animate-pulse bg-primary/70" />
                            </div>
                          )}

                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <div className="flex flex-wrap items-center gap-1.5 text-ui-xs font-medium text-foreground-subtle">
                              {isRefreshingUsage ? (
                                <LoaderCircle className="size-3.5 shrink-0 animate-spin text-primary" />
                              ) : (
                                <Gauge className="size-3.5 shrink-0" />
                              )}
                              <span>{formatMsg(locale, 'settings.acp.usageTitle')}</span>
                              {isRefreshingUsage ? (
                                <span
                                  data-testid={`acp-usage-loading-${agentId}`}
                                  className="font-normal text-primary"
                                >
                                  · {formatMsg(locale, 'settings.acp.usageRefreshing')}
                                </span>
                              ) : (
                                usage?.fetched_at && (
                                  <span className="font-normal text-foreground-subtlest">
                                    ·{' '}
                                    {formatMsg(locale, 'settings.acp.usageUpdatedAt', {
                                      time: formatUsageTime(usage.fetched_at, locale),
                                    })}
                                  </span>
                                )
                              )}
                            </div>
                            <button
                              type="button"
                              data-testid={`acp-usage-refresh-${agentId}`}
                              disabled={!isRunnerOnline || !runnerHasACP || isRefreshingUsage}
                              onClick={() => void refreshUsage(selectedRunnerId, cfg)}
                              className="inline-flex h-7 items-center gap-1.5 rounded-lg border border-border bg-card px-2 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover disabled:cursor-not-allowed disabled:opacity-50"
                            >
                              <RefreshCw
                                className={`size-3 ${isRefreshingUsage ? 'animate-spin' : ''}`}
                              />
                              {formatMsg(
                                locale,
                                isRefreshingUsage
                                  ? 'settings.acp.usageRefreshing'
                                  : 'settings.acp.usageRefresh',
                              )}
                            </button>
                          </div>

                          {!hasUsageData && isRefreshingUsage && (
                            <div
                              data-testid={`acp-usage-skeleton-${agentId}`}
                              className="grid grid-cols-1 gap-1.5 animate-pulse sm:grid-cols-2"
                            >
                              <div className="space-y-2 rounded-lg border border-border/70 bg-surface/40 px-2.5 py-2.5">
                                <div className="flex justify-between gap-2">
                                  <div className="h-3 w-28 rounded bg-tag" />
                                  <div className="h-3 w-12 rounded bg-tag" />
                                </div>
                                <div className="h-1.5 w-full rounded-full bg-tag" />
                                <div className="h-2.5 w-20 rounded bg-tag/70" />
                              </div>
                              <div className="space-y-2 rounded-lg border border-border/70 bg-surface/40 px-2.5 py-2.5">
                                <div className="flex justify-between gap-2">
                                  <div className="h-3 w-28 rounded bg-tag" />
                                  <div className="h-3 w-12 rounded bg-tag" />
                                </div>
                                <div className="h-1.5 w-full rounded-full bg-tag" />
                                <div className="h-2.5 w-20 rounded bg-tag/70" />
                              </div>
                            </div>
                          )}

                          {usage && usage.supported && usage.groups.length > 0 && (
                            <div className={`space-y-2 transition-opacity ${isRefreshingUsage ? 'opacity-60' : ''}`}>
                              {usage.groups.map((group) => (
                                <div key={group.name}>
                                  <div className="text-ui-xs font-medium text-foreground">
                                    {group.name}
                                  </div>
                                  {group.description && (
                                    <div className="mt-0.5 text-ui-xs text-foreground-subtlest">
                                      {group.description}
                                    </div>
                                  )}
                                  <div className="mt-1 grid grid-cols-1 gap-1.5 sm:grid-cols-2">
                                    {group.buckets.map((bucket) => {
                                      const pct = Math.max(
                                        0,
                                        Math.min(100, Math.round(bucket.remaining_fraction * 100)),
                                      );
                                      const low = pct <= 15;
                                      const bucketKey = bucket.id || bucket.name;
                                      return (
                                        <div
                                          key={bucketKey}
                                          data-testid={`acp-usage-bucket-${agentId}-${bucketKey}`}
                                          className="rounded-lg border border-border/70 bg-surface/40 px-2.5 py-2"
                                        >
                                          <div className="flex items-center justify-between gap-2 text-ui-xs">
                                            <span className="truncate text-foreground-subtle">
                                              {bucket.name}
                                            </span>
                                            <span
                                              className={`shrink-0 font-mono font-medium ${
                                                low ? 'text-warning-surface-fg' : 'text-foreground'
                                              }`}
                                            >
                                              {formatMsg(locale, 'settings.acp.usageRemaining', {
                                                percent: pct,
                                              })}
                                            </span>
                                          </div>
                                          <div className="mt-1.5 h-1.5 overflow-hidden rounded-full bg-tag">
                                            <div
                                              className={`h-full rounded-full ${
                                                low ? 'bg-warning' : 'bg-success'
                                              }`}
                                              style={{ width: `${pct}%` }}
                                            />
                                          </div>
                                          {bucket.reset_at && (
                                            <div className="mt-1 text-ui-xs text-foreground-subtlest">
                                              {formatMsg(locale, 'settings.acp.usageResetAt', {
                                                time: formatUsageTime(bucket.reset_at, locale),
                                              })}
                                            </div>
                                          )}
                                        </div>
                                      );
                                    })}
                                  </div>
                                </div>
                              ))}
                            </div>
                          )}

                          {usage && usage.supported && usage.groups.length === 0 && usage.raw_text && (
                            <pre
                              className={`max-h-32 overflow-auto whitespace-pre-wrap rounded-lg bg-surface/50 px-2.5 py-2 font-mono text-ui-xs text-foreground-subtle transition-opacity ${
                                isRefreshingUsage ? 'opacity-60' : ''
                              }`}
                            >
                              {usage.raw_text}
                            </pre>
                          )}

                          {usageUnsupported && !isRefreshingUsage && (
                            <div
                              data-testid={`acp-usage-unsupported-${agentId}`}
                              className="text-ui-xs leading-relaxed text-foreground-subtle"
                            >
                              {formatMsg(locale, 'settings.acp.usageUnsupported')}
                            </div>
                          )}

                          {!usage && !usageUnsupported && !isRefreshingUsage && (
                            <div
                              data-testid={`acp-usage-empty-${agentId}`}
                              className="text-ui-xs leading-relaxed text-foreground-subtle"
                            >
                              {formatMsg(locale, 'settings.acp.usageEmpty')}
                            </div>
                          )}

                          {usage && usage.supported && usage.error && (
                            <div
                              data-testid={`acp-usage-error-${agentId}`}
                              className="flex items-start gap-2 rounded-lg border border-warning/30 bg-warning-surface px-2.5 py-2 text-ui-xs text-warning-surface-fg"
                            >
                              <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
                              <span className="break-all">
                                {formatMsg(locale, 'settings.acp.usageFailed', {
                                  error: usage.error,
                                })}
                              </span>
                            </div>
                          )}

                          <div className="flex flex-wrap items-center gap-2">
                            <label className="shrink-0 text-ui-xs text-foreground-subtlest">
                              {formatMsg(locale, 'settings.acp.usageCommandLabel')}
                            </label>
                            <input
                              type="text"
                              data-testid={`acp-usage-cmd-input-${agentId}`}
                              value={usageCmdDraft}
                              onChange={(e) =>
                                setUsageCommandDrafts((prev) => ({
                                  ...prev,
                                  [key]: e.target.value,
                                }))
                              }
                              placeholder={
                                defaultUsageCmd
                                  ? formatMsg(locale, 'settings.acp.usageCommandPlaceholder', {
                                      defaultCmd: defaultUsageCmd,
                                    })
                                  : formatMsg(locale, 'settings.acp.usageCommandPlaceholderCustom')
                              }
                              className="h-7 min-w-[180px] flex-1 rounded-lg border border-border bg-input px-2 font-mono text-ui-xs text-foreground placeholder-foreground-subtlest focus:border-primary focus:outline-none"
                            />
                            {usageCmdDirty && (
                              <button
                                type="button"
                                data-testid={`acp-usage-cmd-save-${agentId}`}
                                disabled={isSaving}
                                onClick={() => void handleSaveUsageCommand(cfg)}
                                className="h-7 rounded-lg bg-primary px-2.5 text-ui-xs font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50"
                              >
                                {formatMsg(locale, 'settings.acp.usageCommandSaveBtn')}
                              </button>
                            )}
                          </div>
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </>
          )}
        </div>
      </div>

      {/* Global Nex Tool Authorization (shared across all Runners & ACP agents) */}
      <div
        data-testid="acp-global-tools-card"
        className="rounded-2xl border border-border bg-card p-5"
      >
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1.5 text-ui-base font-medium text-foreground">
              <Wrench className="size-4 shrink-0 text-foreground-subtle" />
              <span>{formatMsg(locale, 'settings.acp.toolsTitle')}</span>
            </div>
            <p className="mt-1 text-ui-sm leading-relaxed text-foreground-subtle">
              {formatMsg(locale, 'settings.acp.toolsDesc')}
            </p>
          </div>
          <div className="flex shrink-0 items-center gap-2">
            <button
              type="button"
              data-testid="acp-tools-allow-all-btn"
              disabled={savingTools || allToolsEnabled}
              onClick={handleAllowAllTools}
              className="inline-flex h-8 items-center rounded-lg border border-border bg-card px-3 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover disabled:cursor-not-allowed disabled:opacity-50"
            >
              {formatMsg(locale, 'settings.acp.toolsAllowAll')}
            </button>
            <button
              type="button"
              data-testid="acp-tools-revoke-all-btn"
              disabled={savingTools || globalTools.length === 0}
              onClick={handleRevokeAllTools}
              className="inline-flex h-8 items-center rounded-lg border border-border bg-card px-3 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover disabled:cursor-not-allowed disabled:opacity-50"
            >
              {formatMsg(locale, 'settings.acp.toolsRevokeAll')}
            </button>
          </div>
        </div>

        <div className="mt-3 grid grid-cols-1 gap-2 md:grid-cols-2">
          {ACP_TOOL_GROUPS.map((group) => {
            const on = globalTools.includes(group);
            const keys = TOOL_GROUP_KEYS[group];
            return (
              <div
                key={group}
                className={`flex items-start justify-between gap-3 rounded-xl border px-3 py-2.5 transition-colors ${
                  on ? 'border-border bg-surface' : 'border-border/70 bg-surface/40'
                }`}
              >
                <div className="min-w-0 flex-1">
                  <div className="text-ui-sm font-medium text-foreground">
                    {formatMsg(locale, keys.title)}
                  </div>
                  <div className="mt-0.5 text-ui-xs leading-relaxed text-foreground-subtle">
                    {formatMsg(locale, keys.desc)}
                  </div>
                </div>
                <SwitchControl
                  checked={on}
                  disabled={savingTools}
                  onToggle={() => handleToggleGlobalTool(group)}
                  ariaLabel={formatMsg(locale, keys.title)}
                  testId={`acp-global-tool-${group}`}
                />
              </div>
            );
          })}
        </div>
      </div>

      {/* Add Agent picker dialog */}
      {pickerOpen && selectedRunnerId && (
        <div
          className="nex-dialog-overlay fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4"
          onClick={closePicker}
        >
          <div
            data-testid="acp-add-agent-dialog"
            className="nex-dialog-content w-full max-w-md rounded-2xl border border-border bg-card p-5 shadow-xl"
            onClick={(e) => e.stopPropagation()}
          >
            {pickerMode === 'list' ? (
              <>
                <div className="flex items-start justify-between gap-3">
                  <div>
                    <h3 className="text-ui-lg font-semibold text-foreground">
                      {formatMsg(locale, 'settings.acp.pickAgentTitle')}
                    </h3>
                    <p className="mt-1 text-ui-sm text-foreground-subtle">
                      {formatMsg(locale, 'settings.acp.pickAgentDesc')}
                    </p>
                  </div>
                  <button
                    type="button"
                    onClick={closePicker}
                    aria-label={formatMsg(locale, 'common.close')}
                    className="flex size-7 shrink-0 items-center justify-center rounded-lg text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground"
                  >
                    <X className="size-4" />
                  </button>
                </div>
                <div className="mt-4 space-y-1.5">
                  {availableBuiltinIds.map((id) => (
                    <button
                      key={id}
                      type="button"
                      data-testid={`acp-add-option-${id}`}
                      disabled={addingCustom}
                      onClick={() => void handleAddBuiltinAgent(id)}
                      className="flex w-full items-center justify-between gap-3 rounded-xl border border-border bg-surface/40 px-3 py-2.5 text-left transition-colors hover:bg-hover disabled:opacity-50"
                    >
                      <span className="flex min-w-0 items-center gap-2.5">
                        <span className="flex size-8 shrink-0 items-center justify-center rounded-lg border border-border bg-card text-foreground-subtle">
                          <Terminal className="size-4" />
                        </span>
                        <span className="min-w-0">
                          <span className="block text-ui-sm font-medium text-foreground">
                            {formatMsg(locale, BUILTIN_META[id].nameKey)}
                          </span>
                          <span className="block truncate font-mono text-ui-xs text-foreground-subtlest">
                            {acpDefaultCommands[id]}
                          </span>
                        </span>
                      </span>
                      <Plus className="size-4 shrink-0 text-foreground-subtlest" />
                    </button>
                  ))}
                  <button
                    type="button"
                    data-testid="acp-add-option-custom"
                    disabled={addingCustom}
                    onClick={() => setPickerMode('custom')}
                    className="flex w-full items-center justify-between gap-3 rounded-xl border border-border bg-surface/40 px-3 py-2.5 text-left transition-colors hover:bg-hover disabled:opacity-50"
                  >
                    <span className="min-w-0">
                      <span className="block text-ui-sm font-medium text-foreground">
                        {formatMsg(locale, 'settings.acp.pickCustomTitle')}
                      </span>
                      <span className="block text-ui-xs text-foreground-subtle">
                        {formatMsg(locale, 'settings.acp.pickCustomDesc')}
                      </span>
                    </span>
                    <Plus className="size-4 shrink-0 text-foreground-subtlest" />
                  </button>
                </div>
              </>
            ) : (
              <form data-testid="acp-custom-form" onSubmit={(e) => void handleAddCustomAgent(e)}>
                <div className="flex items-start justify-between gap-3">
                  <div>
                    <h3 className="text-ui-lg font-semibold text-foreground">
                      {formatMsg(locale, 'settings.acp.customTitle')}
                    </h3>
                    <p className="mt-1 text-ui-sm text-foreground-subtle">
                      {formatMsg(locale, 'settings.acp.customDesc')}
                    </p>
                  </div>
                  <button
                    type="button"
                    onClick={closePicker}
                    aria-label={formatMsg(locale, 'common.close')}
                    className="flex size-7 shrink-0 items-center justify-center rounded-lg text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground"
                  >
                    <X className="size-4" />
                  </button>
                </div>
                <div className="mt-4 space-y-3">
                  <div>
                    <label className="text-ui-xs text-foreground-subtle">
                      {formatMsg(locale, 'settings.acp.customIdLabel')}
                    </label>
                    <input
                      type="text"
                      data-testid="acp-custom-id-input"
                      value={customId}
                      onChange={(e) => setCustomId(e.target.value)}
                      placeholder={formatMsg(locale, 'settings.acp.customIdPlaceholder')}
                      className="mt-1 h-8 w-full rounded-lg border border-border bg-input px-2.5 font-mono text-ui-sm text-foreground placeholder-foreground-subtlest focus:border-primary focus:outline-none"
                    />
                  </div>
                  <div>
                    <label className="text-ui-xs text-foreground-subtle">
                      {formatMsg(locale, 'settings.acp.customNameLabel')}
                    </label>
                    <input
                      type="text"
                      data-testid="acp-custom-name-input"
                      value={customName}
                      onChange={(e) => setCustomName(e.target.value)}
                      placeholder={formatMsg(locale, 'settings.acp.customNamePlaceholder')}
                      className="mt-1 h-8 w-full rounded-lg border border-border bg-input px-2.5 text-ui-sm text-foreground placeholder-foreground-subtlest focus:border-primary focus:outline-none"
                    />
                  </div>
                  <div>
                    <label className="text-ui-xs text-foreground-subtle">
                      {formatMsg(locale, 'settings.acp.customCmdLabel')}
                    </label>
                    <input
                      type="text"
                      data-testid="acp-custom-cmd-input"
                      value={customCmd}
                      onChange={(e) => setCustomCmd(e.target.value)}
                      placeholder={formatMsg(locale, 'settings.acp.customCmdPlaceholder')}
                      className="mt-1 h-8 w-full rounded-lg border border-border bg-input px-2.5 font-mono text-ui-sm text-foreground placeholder-foreground-subtlest focus:border-primary focus:outline-none"
                    />
                  </div>
                </div>
                <div className="mt-4 flex items-center justify-between gap-2">
                  <button
                    type="button"
                    onClick={() => setPickerMode('list')}
                    className="inline-flex h-8 items-center rounded-lg border border-border bg-card px-3 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover"
                  >
                    {formatMsg(locale, 'settings.acp.backBtn')}
                  </button>
                  <button
                    type="submit"
                    data-testid="acp-custom-submit-btn"
                    disabled={addingCustom}
                    className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-primary px-3.5 text-ui-xs font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50"
                  >
                    <Plus className="size-3.5" />
                    {formatMsg(locale, 'settings.acp.customAddBtn')}
                  </button>
                </div>
              </form>
            )}
          </div>
        </div>
      )}
    </div>
  );
};
