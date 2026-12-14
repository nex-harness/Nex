import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  Download,
  ExternalLink,
  LogIn,
  Plus,
  RefreshCw,
  Server,
  ShieldAlert,
  Terminal,
  Trash2,
  Wrench,
} from 'lucide-react';
import { apiFetch } from '../core/protocol';
import { useNexStore } from '../core/store';
import {
  acpBuiltinOrder,
  acpDefaultCommands,
  acpDefaultInstallCommands,
  acpDefaultLoginCommands,
  acpDisplayName,
  isBuiltinACP,
  runnerSupportsACP,
  sortACPEffortOptions,
  type ACPConfig,
  type ACPInstallResult,
  type ACPLoginResult,
  type ACPOption,
  type ACPProbeResult,
  type BuiltinACPAgentId,
} from '../core/acp';
import { formatMsg, type LocaleCode, type MessageKey } from '../i18n/messages';

function cn(...parts: Array<string | false | null | undefined>): string {
  return parts.filter(Boolean).join(' ');
}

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
  enabled: boolean;
  tools: string[];
  probe?: ACPProbeResult | null;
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
  return {
    name: typeof obj.name === 'string' ? obj.name : '',
    version: typeof obj.version === 'string' ? obj.version : '',
    protocol_version: protocolVersion,
    auth_methods: authMethods,
    installed,
    authenticated,
    account: typeof obj.account === 'string' ? obj.account : '',
    login_command: typeof obj.login_command === 'string' ? obj.login_command : '',
    install_command: typeof obj.install_command === 'string' ? obj.install_command : '',
    image: Boolean(obj.image),
    audio: Boolean(obj.audio),
    http: Boolean(obj.http),
    resume: Boolean(obj.resume),
    load: Boolean(obj.load),
    models: normalizeOptions(obj.models),
    efforts: sortACPEffortOptions(normalizeOptions(obj.efforts)),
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
  const tools = Array.isArray(obj.tools)
    ? obj.tools.filter((v): v is string => typeof v === 'string' && v.trim().length > 0)
    : [];
  const probe = obj.probe && typeof obj.probe === 'object' ? normalizeACPProbeResult(obj.probe) : null;
  return {
    runner_id: runnerId,
    agent_id: agentId,
    name: name || undefined,
    command: command || undefined,
    enabled: Boolean(obj.enabled),
    tools,
    probe,
  };
}

function defaultAgentConfig(runnerId: string, agentId: ACPAgentId): ACPAgentConfig {
  return {
    runner_id: runnerId,
    agent_id: agentId,
    enabled: false,
    tools: [],
    probe: null,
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

/* -------------------------------------------------------------------------- */
/* Reusable Switch Control (matches SettingsPage SettingsToggle)               */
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
      className={cn(
        'relative inline-flex h-5 w-9 shrink-0 items-center rounded-full transition-colors focus:outline-none focus:ring-2 focus:ring-primary/30',
        checked ? 'bg-primary' : 'bg-tag border border-line',
        disabled ? 'opacity-50 cursor-not-allowed' : 'cursor-pointer',
      )}
    >
      <span
        className={cn(
          'inline-block h-4 w-4 rounded-full bg-background shadow-sm transition-transform',
          checked ? 'translate-x-[18px]' : 'translate-x-0.5',
        )}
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
  const [upgradingRunner, setUpgradingRunner] = useState(false);

  // Add custom agent form state
  const [showAddCustom, setShowAddCustom] = useState(false);
  const [customId, setCustomId] = useState('');
  const [customName, setCustomName] = useState('');
  const [customCmd, setCustomCmd] = useState('');
  const [addingCustom, setAddingCustom] = useState(false);

  const mountedRef = useRef(true);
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

  const visibleAgents = useMemo(() => {
    if (!selectedRunnerId) return [];
    const byId = new Map<string, ACPAgentConfig>();
    for (const c of configs) {
      if (c.runner_id === selectedRunnerId) {
        byId.set(c.agent_id, c);
      }
    }
    const items: ACPAgentConfig[] = acpBuiltinOrder.map(
      (id) => byId.get(id) || defaultAgentConfig(selectedRunnerId, id),
    );
    for (const c of configs) {
      if (c.runner_id === selectedRunnerId && !isBuiltinACP(c.agent_id)) {
        items.push(c);
      }
    }
    return items;
  }, [configs, selectedRunnerId]);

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

  const runProbe = useCallback(
    async (runnerId: string, cfg: ACPAgentConfig, opts?: { silentSuccess?: boolean }) => {
      if (!runnerId) return;
      const runnerObj = runners.find((r) => r.id === runnerId);
      if (runnerObj && runnerObj.status === 'online' && !runnerSupportsACP(runnerObj)) {
        const errMsg = formatMsg(locale, 'settings.acp.runnerOutdated', {
          runner: runnerObj.name || runnerObj.id,
          version: runnerObj.version || 'unknown',
        });
        const failedProbe = normalizeACPProbeResult({ error: errMsg });
        upsertLocalConfig({ ...cfg, probe: failedProbe });
        flash(errMsg, true);
        return;
      }

      const key = `${runnerId}::${cfg.agent_id}`;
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
        upsertLocalConfig({ ...cfg, probe });
        if (probe.error) {
          flash(formatMsg(locale, 'settings.acp.probeFailed', { error: probe.error }), true);
        } else if (!opts?.silentSuccess) {
          flash(
            formatMsg(locale, 'settings.acp.probeDone', {
              agent: agentLabel(cfg),
              version: probe.version || '—',
            }),
          );
        }
        void refreshInitialData();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        if (mountedRef.current) {
          upsertLocalConfig({ ...cfg, probe: normalizeACPProbeResult({ error: msg }) });
        }
        flash(formatMsg(locale, 'settings.acp.probeFailed', { error: msg }), true);
      } finally {
        if (mountedRef.current) {
          setProbingAgents((prev) => ({ ...prev, [key]: false }));
        }
      }
    },
    [agentLabel, flash, locale, refreshInitialData, runners, upsertLocalConfig],
  );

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
          enabled: true,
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
        setShowAddCustom(false);
      }
    } finally {
      if (mountedRef.current) setAddingCustom(false);
    }
  };

  const handleDeleteCustomAgent = async (cfg: ACPAgentConfig) => {
    if (isBuiltinACP(cfg.agent_id)) return;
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
      flash(formatMsg(locale, 'settings.acp.customDeleted', { agent: agentLabel(cfg) }));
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

  return (
    <div className="space-y-4" data-testid="settings-acp-panel">
      {/* Global Nex Tool Authorization (shared across all Runners & ACP agents) */}
      <div
        data-testid="acp-global-tools-card"
        className="rounded-2xl border border-border bg-card p-5 space-y-3"
      >
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="space-y-0.5 min-w-0 flex-1">
            <div className="flex items-center gap-1.5 text-[13px] font-semibold text-ink">
              <Wrench size={14} className="text-ink-muted" />
              <span>{formatMsg(locale, 'settings.acp.toolsTitle')}</span>
            </div>
            <p className="text-[11px] text-ink-muted leading-relaxed">
              {formatMsg(locale, 'settings.acp.toolsDesc')}
            </p>
          </div>
          <div className="flex items-center gap-2 shrink-0">
            <button
              type="button"
              data-testid="acp-tools-allow-all-btn"
              disabled={savingTools || allToolsEnabled}
              onClick={handleAllowAllTools}
              className="inline-flex items-center gap-1 rounded-lg border border-primary/40 bg-primary/10 px-2.5 py-1 text-[11px] font-medium text-primary hover:bg-primary/20 disabled:opacity-50 disabled:cursor-not-allowed"
            >
              {formatMsg(locale, 'settings.acp.toolsAllowAll')}
            </button>
            <button
              type="button"
              data-testid="acp-tools-revoke-all-btn"
              disabled={savingTools || globalTools.length === 0}
              onClick={handleRevokeAllTools}
              className="inline-flex items-center gap-1 rounded-lg border border-line bg-canvas px-2.5 py-1 text-[11px] font-medium text-ink-muted hover:text-ink hover:bg-surface-hover disabled:opacity-50 disabled:cursor-not-allowed"
            >
              {formatMsg(locale, 'settings.acp.toolsRevokeAll')}
            </button>
          </div>
        </div>

        <div className="grid grid-cols-1 md:grid-cols-2 gap-2">
          {ACP_TOOL_GROUPS.map((group) => {
            const on = globalTools.includes(group);
            const keys = TOOL_GROUP_KEYS[group];
            return (
              <div
                key={group}
                className={cn(
                  'flex items-start justify-between gap-3 rounded-lg border px-3 py-2 transition-colors',
                  on ? 'border-primary/35 bg-primary/5' : 'border-line bg-canvas/50',
                )}
              >
                <div className="min-w-0 flex-1">
                  <div className="text-[12px] font-medium text-ink">
                    {formatMsg(locale, keys.title)}
                  </div>
                  <div className="text-[11px] text-ink-muted leading-snug mt-0.5">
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

      {/* Master-detail split layout: Left Runner Sidebar + Right Agent Detail Pane (same pattern as Providers & Chat Models) */}
      <div className="grid grid-cols-1 overflow-hidden rounded-2xl border border-border bg-card md:grid-cols-[220px_minmax(0,1fr)]">
        {/* Left Runner Sidebar */}
        <aside
          data-testid="acp-runner-sidebar"
          className="border-b border-border bg-sidebar/40 p-2 md:border-r md:border-b-0"
        >
          <div className="px-2 pb-2 pt-1 text-[11px] font-medium text-muted-foreground">
            {formatMsg(locale, 'settings.acp.runnerLabel')}
          </div>
          {runners.length === 0 ? (
            <div className="px-2 py-4 text-[12px] text-muted-foreground">
              {formatMsg(locale, 'settings.acp.noRunners')}
            </div>
          ) : (
            <div className="space-y-1">
              {runners.map((r) => {
                const active = r.id === selectedRunnerId;
                const online = r.status === 'online';
                const supported = !online || runnerSupportsACP(r);
                const enabledCount = enabledCountByRunner[r.id] || 0;
                return (
                  <button
                    key={r.id}
                    type="button"
                    data-testid={`acp-runner-item-${r.id}`}
                    aria-pressed={active}
                    onClick={() => setSelectedRunnerId(r.id)}
                    className={cn(
                      'flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-left text-[12px] transition-colors cursor-pointer',
                      active
                        ? 'bg-accent font-medium text-foreground'
                        : 'text-muted-foreground hover:bg-hover hover:text-foreground',
                    )}
                  >
                    <div className="flex min-w-0 items-center gap-2">
                      <span
                        className={cn(
                          'h-2 w-2 shrink-0 rounded-full',
                          !online
                            ? 'bg-muted-foreground/40'
                            : supported
                              ? 'bg-emerald-500'
                              : 'bg-red-500',
                        )}
                      />
                      <div className="min-w-0">
                        <div className="truncate">{r.name || r.id}</div>
                        <div className="truncate text-[10px] font-mono text-muted-foreground">
                          {r.os}/{r.arch} {r.version ? `· v${r.version}` : ''}
                        </div>
                      </div>
                    </div>
                    {enabledCount > 0 && (
                      <span className="shrink-0 rounded-full bg-tag px-1.5 py-0.5 text-[10px] font-mono text-muted-foreground">
                        {enabledCount}
                      </span>
                    )}
                  </button>
                );
              })}
            </div>
          )}
        </aside>

        {/* Right Detail Area for Selected Runner */}
        <div className="min-w-0 p-5 space-y-4">
          {/* Runner header + description */}
          <div className="space-y-2 border-b border-border pb-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <Server size={15} className="text-muted-foreground" />
                <h3 className="text-[14px] font-semibold text-ink">
                  {activeRunner ? activeRunner.name || activeRunner.id : formatMsg(locale, 'settings.acp.title')}
                </h3>
                {activeRunner && (
                  <span className="font-mono text-[11px] text-muted-foreground">
                    {activeRunner.id}
                  </span>
                )}
              </div>
              {activeRunner && (
                <span
                  className={cn(
                    'inline-flex items-center rounded-full px-2 py-0.5 text-[10px] font-medium',
                    isRunnerOnline
                      ? 'bg-emerald-500/15 text-emerald-600 dark:text-emerald-400'
                      : 'bg-surface-hover text-ink-muted',
                  )}
                >
                  {isRunnerOnline ? 'online' : 'offline'}
                </span>
              )}
            </div>
            <p className="text-[12px] text-ink-muted leading-relaxed">
              {formatMsg(locale, 'settings.acp.desc')}
            </p>
            <div className="flex items-start gap-2 rounded-lg border border-line bg-canvas/60 px-3 py-2 text-[11px] text-ink-muted leading-relaxed">
              <ShieldAlert size={13} className="shrink-0 mt-0.5" />
              <div>
                <span className="font-medium text-ink">
                  {formatMsg(locale, 'settings.acp.securityLabel')}:{' '}
                </span>
                {formatMsg(locale, 'settings.acp.securityDesc')}
              </div>
            </div>
          </div>

          {/* Outdated runner warning */}
          {activeRunner && isRunnerOnline && !runnerHasACP && (
            <div
              data-testid="acp-runner-outdated-banner"
              className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-red-500/35 bg-red-500/10 px-3.5 py-2.5 text-[12px] text-red-500"
            >
              <div className="flex items-start gap-2 min-w-0 flex-1">
                <AlertTriangle size={15} className="shrink-0 mt-0.5" />
                <p className="leading-relaxed">
                  {formatMsg(locale, 'settings.acp.runnerOutdated', {
                    runner: activeRunner.name || activeRunner.id,
                    version: activeRunner.version || 'unknown',
                  })}
                </p>
              </div>
              <button
                type="button"
                data-testid="acp-upgrade-runner-btn"
                disabled={upgradingRunner}
                onClick={() => void handleUpgradeRunner()}
                className="inline-flex items-center gap-1.5 rounded-lg bg-red-500 px-3 py-1.5 text-[11px] font-medium text-white hover:bg-red-600 disabled:opacity-50"
              >
                {formatMsg(locale, 'settings.acp.upgradeRunnerBtn')}
              </button>
            </div>
          )}

          {/* Offline warning */}
          {activeRunner && !isRunnerOnline && (
            <div className="flex items-start gap-2 rounded-lg border border-amber-500/30 bg-amber-500/5 px-3 py-2 text-[12px] text-amber-600 dark:text-amber-400">
              <AlertTriangle size={14} className="shrink-0 mt-0.5" />
              <span>
                {formatMsg(locale, 'settings.acp.offlineDesc', {
                  runner: activeRunner.name || activeRunner.id,
                })}
              </span>
            </div>
          )}

          {loading && configs.length === 0 && (
            <div className="rounded-xl border border-line bg-canvas/40 p-4 text-[12px] text-ink-muted">
              {formatMsg(locale, 'settings.acp.loading')}
            </div>
          )}
          {loadError && (
            <div className="rounded-xl border border-red-500/30 bg-red-500/5 p-4 text-[12px] text-red-500">
              {formatMsg(locale, 'settings.acp.loadFailed', { error: loadError })}
            </div>
          )}

          {!selectedRunnerId && (
            <div className="rounded-xl border border-dashed border-line p-6 text-center text-[12px] text-ink-muted">
              {formatMsg(locale, 'settings.acp.selectRunnerHint')}
            </div>
          )}

          {/* Agent cards for the selected Runner — single enable switch per card */}
          {selectedRunnerId &&
            visibleAgents.map((cfg) => {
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

              return (
                <div
                  key={agentId}
                  data-testid={`acp-agent-card-${agentId}`}
                  className="rounded-xl border border-line bg-surface/60 p-4 space-y-3"
                >
                  {/* Card header: single enable switch on right */}
                  <div className="flex flex-wrap items-center justify-between gap-3">
                    <div className="flex items-center gap-2.5 min-w-0">
                      <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-canvas border border-line text-ink-muted">
                        <Terminal size={15} />
                      </div>
                      <div className="min-w-0">
                        <div className="flex items-center gap-2 flex-wrap">
                          <span className="text-[13px] font-semibold text-ink">{name}</span>
                          <span className="font-mono text-[10px] text-ink-muted px-1.5 py-0.5 rounded bg-canvas border border-line">
                            acp:{agentId}
                          </span>
                          <span
                            className={cn(
                              'inline-flex items-center rounded-full px-2 py-0.5 text-[10px] font-medium',
                              cfg.enabled
                                ? 'bg-emerald-500/15 text-emerald-600 dark:text-emerald-400'
                                : 'bg-surface-hover text-ink-muted',
                            )}
                          >
                            {formatMsg(
                              locale,
                              cfg.enabled ? 'settings.acp.enabled' : 'settings.acp.disabled',
                            )}
                          </span>
                        </div>
                        <div className="text-[11px] font-mono text-ink-muted truncate max-w-[420px]">
                          {cfg.command || defaultCmd}
                        </div>
                      </div>
                    </div>

                    <div className="flex items-center gap-2 flex-wrap">
                      {/* Install button when built-in CLI is missing (or not yet installed/probed) */}
                      {builtin && !signedIn && (missingBinary || !probe) && (
                        <button
                          type="button"
                          data-testid={`acp-install-btn-${agentId}`}
                          disabled={!isRunnerOnline || !runnerHasACP || isInstalling}
                          onClick={() => void handleInstallAgent(cfg)}
                          className={cn(
                            'inline-flex items-center gap-1.5 rounded-lg border border-line bg-canvas px-2.5 py-1.5 text-[12px] font-medium text-ink transition-colors',
                            !isRunnerOnline || !runnerHasACP || isInstalling
                              ? 'opacity-50 cursor-not-allowed'
                              : 'hover:bg-surface-hover cursor-pointer',
                          )}
                        >
                          <Download size={12} className={cn(isInstalling && 'animate-bounce')} />
                          {formatMsg(
                            locale,
                            isInstalling ? 'settings.acp.installing' : 'settings.acp.installBtn',
                          )}
                        </button>
                      )}

                      {/* Login badge or button */}
                      {signedIn ? (
                        <span
                          data-testid={`acp-login-status-${agentId}`}
                          className="inline-flex items-center gap-1 rounded-lg border border-emerald-500/30 bg-emerald-500/10 px-2.5 py-1.5 text-[12px] font-medium text-emerald-600 dark:text-emerald-400"
                        >
                          <CheckCircle2 size={13} />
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
                            className={cn(
                              'inline-flex items-center gap-1.5 rounded-lg border border-primary/40 bg-primary/10 px-2.5 py-1.5 text-[12px] font-medium text-primary transition-colors',
                              !isRunnerOnline || !runnerHasACP || isLoggingIn
                                ? 'opacity-50 cursor-not-allowed'
                                : 'hover:bg-primary/20 cursor-pointer',
                            )}
                          >
                            <LogIn size={13} />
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
                        className={cn(
                          'inline-flex items-center gap-1.5 rounded-lg border border-line bg-canvas px-2.5 py-1.5 text-[12px] text-ink transition-colors',
                          !isRunnerOnline || !runnerHasACP || isProbing
                            ? 'opacity-50 cursor-not-allowed'
                            : 'hover:bg-surface-hover cursor-pointer',
                        )}
                      >
                        <RefreshCw size={12} className={cn(isProbing && 'animate-spin')} />
                        {formatMsg(locale, isProbing ? 'settings.acp.probing' : 'settings.acp.probeBtn')}
                      </button>

                      {!builtin && (
                        <button
                          type="button"
                          data-testid={`acp-delete-btn-${agentId}`}
                          disabled={isSaving}
                          onClick={() => void handleDeleteCustomAgent(cfg)}
                          className="inline-flex items-center gap-1 rounded-lg border border-red-500/30 bg-red-500/5 px-2.5 py-1.5 text-[12px] text-red-500 hover:bg-red-500/15 disabled:opacity-50"
                        >
                          <Trash2 size={12} />
                          {formatMsg(locale, 'settings.acp.customDeleteBtn')}
                        </button>
                      )}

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
                  <div className="flex flex-wrap items-center gap-2">
                    <label className="text-[11px] text-ink-muted shrink-0">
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
                      className="flex-1 min-w-[200px] h-8 rounded-lg border border-line bg-canvas px-2.5 font-mono text-[11px] text-ink focus:outline-none focus:border-accent"
                    />
                    {cmdDirty && (
                      <button
                        type="button"
                        data-testid={`acp-cmd-save-${agentId}`}
                        disabled={isSaving}
                        onClick={() => handleSaveCommand(cfg)}
                        className="h-8 rounded-lg bg-primary px-3 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                      >
                        {formatMsg(locale, 'settings.acp.commandSaveBtn')}
                      </button>
                    )}
                  </div>

                  {/* Install output log */}
                  {installInfo && (
                    <div
                      data-testid={`acp-install-output-${agentId}`}
                      className={cn(
                        'rounded-lg border px-3 py-2 text-[11px] space-y-1',
                        installInfo.error
                          ? 'border-red-500/30 bg-red-500/5 text-red-500'
                          : 'border-emerald-500/30 bg-emerald-500/5 text-emerald-600 dark:text-emerald-400',
                      )}
                    >
                      {installInfo.command && (
                        <div className="font-mono">$ {installInfo.command}</div>
                      )}
                      {installInfo.error && <div>{installInfo.error}</div>}
                      {installInfo.output && (
                        <pre className="whitespace-pre-wrap font-mono text-[10px] text-ink-muted max-h-28 overflow-auto">
                          {installInfo.output}
                        </pre>
                      )}
                    </div>
                  )}

                  {/* Active login URL / device code box */}
                  {loginInfo && !loginInfo.error && (
                    <div
                      data-testid={`acp-login-info-${agentId}`}
                      className="rounded-lg border border-primary/30 bg-primary/5 px-3.5 py-2.5 space-y-1.5 text-[12px]"
                    >
                      <div className="flex flex-wrap items-center gap-2">
                        {loginInfo.url && (
                          <a
                            href={loginInfo.url}
                            target="_blank"
                            rel="noopener noreferrer"
                            className="inline-flex items-center gap-1 font-medium text-primary underline break-all"
                          >
                            <ExternalLink size={12} />
                            {formatMsg(locale, 'settings.acp.loginOpenLink')}
                          </a>
                        )}
                        {loginInfo.code && (
                          <span className="rounded bg-surface border border-line px-2 py-0.5 font-mono text-[11px] font-semibold text-ink">
                            {formatMsg(locale, 'settings.acp.loginCodeLabel', { code: loginInfo.code })}
                          </span>
                        )}
                      </div>
                      {loginInfo.message && (
                        <pre className="whitespace-pre-wrap font-mono text-[11px] text-ink-muted leading-snug max-h-28 overflow-auto">
                          {loginInfo.message}
                        </pre>
                      )}
                    </div>
                  )}

                  {/* Probe status */}
                  {!probe ? (
                    <div className="rounded-lg border border-dashed border-line bg-canvas/40 px-3 py-2 text-[12px] text-ink-muted">
                      {formatMsg(locale, 'settings.acp.notProbed')}
                    </div>
                  ) : probe.error ? (
                    <div
                      data-testid={`acp-probe-error-${agentId}`}
                      className="flex flex-wrap items-start justify-between gap-2 rounded-lg border border-red-500/30 bg-red-500/5 px-3 py-2.5 text-[12px] text-red-500"
                    >
                      <div className="flex items-start gap-2 min-w-0 flex-1">
                        <AlertTriangle size={14} className="shrink-0 mt-0.5" />
                        <div className="space-y-1 min-w-0">
                          <div>{formatMsg(locale, 'settings.acp.probeFailed', { error: probe.error })}</div>
                          {missingBinary && installCmd && (
                            <div className="text-[11px] text-ink-muted">
                              {formatMsg(locale, 'settings.acp.notInstalled', {
                                runner: activeRunner?.name || selectedRunnerId,
                                command: installCmd,
                              })}
                            </div>
                          )}
                          {looksUnauthenticated(probe) && loginCmd && (
                            <div className="text-[11px] text-ink-muted">
                              {formatMsg(locale, 'settings.acp.loginRequired', {
                                command: loginCmd,
                                runner: activeRunner?.name || selectedRunnerId,
                              })}
                            </div>
                          )}
                        </div>
                      </div>
                    </div>
                  ) : (
                    <div className="space-y-2.5 rounded-lg border border-line bg-canvas/50 p-3">
                      {protocolMismatch && (
                        <div className="flex items-start gap-2 rounded-lg border border-red-500/30 bg-red-500/10 px-3 py-2 text-[12px] text-red-500">
                          <AlertTriangle size={14} className="shrink-0 mt-0.5" />
                          <span>
                            {formatMsg(locale, 'settings.acp.protocolMismatch', {
                              version: probe.protocol_version,
                            })}
                          </span>
                        </div>
                      )}

                      <div className="grid grid-cols-1 sm:grid-cols-3 gap-3 text-[12px]">
                        <div>
                          <div className="text-[11px] text-ink-muted">
                            {formatMsg(locale, 'settings.acp.versionLabel')}
                          </div>
                          <div className="font-mono text-ink mt-0.5">{probe.version || '—'}</div>
                        </div>
                        <div>
                          <div className="text-[11px] text-ink-muted">
                            {formatMsg(locale, 'settings.acp.protocolLabel')}
                          </div>
                          <div className="font-mono text-ink mt-0.5">
                            {probe.protocol_version ? `v${probe.protocol_version}` : '—'}
                          </div>
                        </div>
                        <div>
                          <div className="text-[11px] text-ink-muted">
                            {formatMsg(locale, 'settings.acp.authLabel')}
                          </div>
                          <div className="text-ink mt-0.5">
                            {probe.auth_methods && probe.auth_methods.length > 0
                              ? probe.auth_methods.join(', ')
                              : formatMsg(locale, 'settings.acp.authNone')}
                          </div>
                        </div>
                      </div>

                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="text-[11px] font-medium text-ink mr-1">
                          {formatMsg(locale, 'settings.acp.capLabel')}:
                        </span>
                        {activeCaps.length > 0 ? (
                          activeCaps.map((c) => (
                            <span
                              key={c.field}
                              className="inline-flex items-center gap-1 rounded-md border border-line bg-surface px-2 py-0.5 text-[11px] text-ink"
                            >
                              <CheckCircle2 size={11} className="text-emerald-500" />
                              {formatMsg(locale, c.labelKey)}
                            </span>
                          ))
                        ) : (
                          <span className="text-[11px] text-ink-muted">
                            {formatMsg(locale, 'settings.acp.capNone')}
                          </span>
                        )}
                      </div>

                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="text-[11px] font-medium text-ink mr-1">
                          {formatMsg(locale, 'settings.acp.modelsLabel')}:
                        </span>
                        {probe.models && probe.models.length > 0 ? (
                          probe.models.map((m) => (
                            <span
                              key={m.value}
                              title={m.value}
                              className="rounded-md border border-line bg-surface px-2 py-0.5 text-[11px] text-ink"
                            >
                              {m.name || m.value}
                            </span>
                          ))
                        ) : (
                          <span className="text-[11px] text-ink-muted">
                            {formatMsg(locale, 'settings.acp.modelsNone')}
                          </span>
                        )}
                      </div>

                      {sortedEfforts.length > 0 && (
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="text-[11px] font-medium text-ink mr-1">
                            {formatMsg(locale, 'settings.acp.effortsLabel')}:
                          </span>
                          {sortedEfforts.map((e) => (
                            <span
                              key={e.value}
                              className="rounded-md border border-line bg-surface px-2 py-0.5 text-[11px] text-ink"
                            >
                              {e.name || e.value}
                            </span>
                          ))}
                        </div>
                      )}
                    </div>
                  )}
                </div>
              );
            })}

          {/* Add custom ACP agent */}
          {selectedRunnerId && (
            <div className="rounded-xl border border-line bg-surface/60 p-4 space-y-3">
              <div className="flex items-center justify-between gap-3">
                <div>
                  <div className="text-[13px] font-semibold text-ink">
                    {formatMsg(locale, 'settings.acp.customTitle')}
                  </div>
                  <p className="text-[11px] text-ink-muted mt-0.5">
                    {formatMsg(locale, 'settings.acp.customDesc')}
                  </p>
                </div>
                <button
                  type="button"
                  data-testid="acp-add-custom-toggle"
                  onClick={() => setShowAddCustom((v) => !v)}
                  className="inline-flex items-center gap-1.5 rounded-lg border border-line bg-canvas px-3 py-1.5 text-[12px] font-medium text-ink hover:bg-surface-hover"
                >
                  <Plus size={13} />
                  {formatMsg(locale, 'settings.acp.customAddBtn')}
                </button>
              </div>

              {showAddCustom && (
                <form
                  data-testid="acp-custom-form"
                  onSubmit={(e) => void handleAddCustomAgent(e)}
                  className="grid grid-cols-1 sm:grid-cols-3 gap-3 pt-2 border-t border-line"
                >
                  <div className="space-y-1">
                    <label className="text-[11px] text-ink-muted">
                      {formatMsg(locale, 'settings.acp.customIdLabel')}
                    </label>
                    <input
                      type="text"
                      data-testid="acp-custom-id-input"
                      value={customId}
                      onChange={(e) => setCustomId(e.target.value)}
                      placeholder={formatMsg(locale, 'settings.acp.customIdPlaceholder')}
                      className="w-full h-8 rounded-lg border border-line bg-canvas px-2.5 font-mono text-[12px] text-ink focus:outline-none focus:border-accent"
                    />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[11px] text-ink-muted">
                      {formatMsg(locale, 'settings.acp.customNameLabel')}
                    </label>
                    <input
                      type="text"
                      data-testid="acp-custom-name-input"
                      value={customName}
                      onChange={(e) => setCustomName(e.target.value)}
                      placeholder={formatMsg(locale, 'settings.acp.customNamePlaceholder')}
                      className="w-full h-8 rounded-lg border border-line bg-canvas px-2.5 text-[12px] text-ink focus:outline-none focus:border-accent"
                    />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[11px] text-ink-muted">
                      {formatMsg(locale, 'settings.acp.customCmdLabel')}
                    </label>
                    <input
                      type="text"
                      data-testid="acp-custom-cmd-input"
                      value={customCmd}
                      onChange={(e) => setCustomCmd(e.target.value)}
                      placeholder={formatMsg(locale, 'settings.acp.customCmdPlaceholder')}
                      className="w-full h-8 rounded-lg border border-line bg-canvas px-2.5 font-mono text-[12px] text-ink focus:outline-none focus:border-accent"
                    />
                  </div>
                  <div className="sm:col-span-3 flex justify-end">
                    <button
                      type="submit"
                      data-testid="acp-custom-submit-btn"
                      disabled={addingCustom}
                      className="inline-flex items-center gap-1.5 rounded-lg bg-primary px-3.5 py-1.5 text-[12px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                    >
                      <Plus size={13} />
                      {formatMsg(locale, 'settings.acp.customAddBtn')}
                    </button>
                  </div>
                </form>
              )}
            </div>
          )}
        </div>
      </div>
    </div>
  );
};
