import { formatMsg, type LocaleCode, type MessageKey } from '../i18n';
import type { ModelMeta, RunnerRecord } from './types';

export interface ACPOption {
  value: string;
  name: string;
}

export interface ACPModeOption {
  id: string;
  name: string;
  description?: string;
}

export interface ACPProbeResult {
  name: string;
  version: string;
  protocol_version: number;
  auth_methods: string[] | null;
  installed?: boolean;
  authenticated?: boolean;
  account?: string;
  plan?: string;
  login_command?: string;
  install_command?: string;
  image: boolean;
  audio: boolean;
  http: boolean;
  load: boolean;
  resume: boolean;
  fork?: boolean;
  models: ACPOption[] | null;
  efforts: ACPOption[] | null;
  modes?: ACPModeOption[] | null;
  current_mode?: string;
  error?: string;
}

export interface ACPLoginResult {
  started: boolean;
  url?: string;
  code?: string;
  command?: string;
  message?: string;
  error?: string;
}

export interface ACPInstallResult {
  installed: boolean;
  command?: string;
  output?: string;
  error?: string;
}

export interface ACPUsageBucket {
  id?: string;
  name: string;
  window?: string;
  remaining_fraction: number;
  remaining_percent?: number;
  reset_at?: string;
  reset_after_seconds?: number;
}

export interface ACPUsageGroup {
  name: string;
  description?: string;
  buckets: ACPUsageBucket[];
}

export interface ACPUsageResult {
  agent_id?: string;
  supported: boolean;
  ok: boolean;
  command?: string;
  fetched_at?: string;
  account?: string;
  plan?: string;
  raw_text?: string;
  groups: ACPUsageGroup[];
  min_remaining_fraction?: number;
  next_reset_at?: string;
  error?: string;
}

export type BuiltinACPAgentId = 'grok' | 'agy' | 'claude' | 'codex';

export interface ACPConfig {
  runner_id: string;
  agent_id: string;
  name?: string;
  command?: string;
  usage_command?: string;
  enabled: boolean;
  tools: string[];
  probe?: ACPProbeResult;
  usage?: ACPUsageResult | null;
}

export const acpBuiltinOrder: readonly BuiltinACPAgentId[] = ['grok', 'agy', 'claude', 'codex'];

export const acpNames: Record<string, string> = {
  grok: 'Grok Build',
  agy: 'Antigravity',
  claude: 'Claude Code',
  codex: 'Codex',
};

export const acpDefaultCommands: Record<string, string> = {
  grok: 'grok agent stdio',
  agy: 'agy acp --process-per-session',
  claude: 'claude-agent-acp (or npx @agentclientprotocol/claude-agent-acp)',
  codex: 'codex-acp (or npx @agentclientprotocol/codex-acp)',
};

export const acpDefaultLoginCommands: Record<string, string> = {
  grok: 'grok login',
  agy: 'agy login',
  claude: 'claude auth login',
  codex: 'codex login',
};

export const acpDefaultInstallCommands: Record<string, string> = {
  grok: 'curl -fsSL https://x.ai/cli/install.sh | bash',
  agy: 'curl -fsSL https://antigravity.google/cli/install.sh | bash',
  claude: 'npm install -g @agentclientprotocol/claude-agent-acp',
  codex: 'npm install -g @agentclientprotocol/codex-acp',
};

export const acpDefaultUsageCommands: Record<string, string> = {
  grok: 'grok usage --json',
  agy: 'agy usage --json',
};

export function acpUsageKey(runnerId: string, agentId: string): string {
  return `${runnerId}::${agentId}`;
}

export function acpSupportsUsage(
  config?: Pick<ACPConfig, 'agent_id' | 'usage_command' | 'usage'> | null,
): boolean {
  if (!config) return false;
  if ((config.usage_command || '').trim()) return true;
  if (acpDefaultUsageCommands[config.agent_id]) return true;
  if (config.usage && config.usage.supported) return true;
  return false;
}

export function normalizeACPUsageResult(raw: unknown): ACPUsageResult {
  const obj = raw && typeof raw === 'object' ? (raw as Record<string, unknown>) : {};
  const rawGroups = Array.isArray(obj.groups) ? obj.groups : [];
  const groups: ACPUsageGroup[] = [];
  for (const g of rawGroups) {
    if (!g || typeof g !== 'object') continue;
    const gobj = g as Record<string, unknown>;
    const name = typeof gobj.name === 'string' && gobj.name.trim() ? gobj.name.trim() : 'Usage';
    const description = typeof gobj.description === 'string' ? gobj.description : '';
    const rawBuckets = Array.isArray(gobj.buckets) ? gobj.buckets : [];
    const buckets: ACPUsageBucket[] = [];
    for (const b of rawBuckets) {
      if (!b || typeof b !== 'object') continue;
      const bobj = b as Record<string, unknown>;
      const fracRaw = typeof bobj.remaining_fraction === 'number' ? bobj.remaining_fraction : null;
      const pctRaw = typeof bobj.remaining_percent === 'number' ? bobj.remaining_percent : null;
      let fraction = fracRaw ?? (pctRaw !== null ? pctRaw / 100 : 0);
      if (!Number.isFinite(fraction)) fraction = 0;
      fraction = Math.max(0, Math.min(1, fraction));
      buckets.push({
        id: typeof bobj.id === 'string' ? bobj.id : undefined,
        name:
          (typeof bobj.name === 'string' && bobj.name.trim()) ||
          (typeof bobj.window === 'string' && bobj.window.trim()) ||
          (typeof bobj.id === 'string' && bobj.id.trim()) ||
          'Quota',
        window: typeof bobj.window === 'string' ? bobj.window : undefined,
        remaining_fraction: fraction,
        remaining_percent:
          typeof bobj.remaining_percent === 'number' ? bobj.remaining_percent : Math.round(fraction * 10000) / 100,
        reset_at:
          typeof bobj.reset_at === 'string'
            ? bobj.reset_at
            : typeof bobj.reset_time === 'string'
              ? bobj.reset_time
              : undefined,
        reset_after_seconds:
          typeof bobj.reset_after_seconds === 'number' ? bobj.reset_after_seconds : undefined,
      });
    }
    if (buckets.length > 0) groups.push({ name, description, buckets });
  }
  const errorStr = typeof obj.error === 'string' ? obj.error : '';
  const supported =
    typeof obj.supported === 'boolean'
      ? obj.supported
      : !errorStr.toLowerCase().includes('no usage command');
  return {
    agent_id: typeof obj.agent_id === 'string' ? obj.agent_id : undefined,
    supported,
    ok: Boolean(obj.ok),
    command: typeof obj.command === 'string' ? obj.command : undefined,
    fetched_at: typeof obj.fetched_at === 'string' ? obj.fetched_at : undefined,
    account: typeof obj.account === 'string' ? obj.account.trim() || undefined : undefined,
    plan: typeof obj.plan === 'string' ? obj.plan.trim() || undefined : undefined,
    raw_text: typeof obj.raw_text === 'string' ? obj.raw_text : undefined,
    groups,
    min_remaining_fraction:
      typeof obj.min_remaining_fraction === 'number' ? obj.min_remaining_fraction : undefined,
    next_reset_at: typeof obj.next_reset_at === 'string' ? obj.next_reset_at : undefined,
    error: errorStr,
  };
}

export const isBuiltinACP = (id?: string): id is BuiltinACPAgentId =>
  !!id && Object.prototype.hasOwnProperty.call(acpNames, id);

export const isACP = (id?: string) => !!id?.startsWith('acp:');

export const changesRuntime = (from: string, to: string) =>
  !!from && from !== to && (isACP(from) || isACP(to));

export function runnerSupportsACP(runner?: RunnerRecord | null): boolean {
  if (!runner) return false;
  return Array.isArray(runner.capabilities) && runner.capabilities.includes('acp_v1');
}

/**
 * Resolve the effective ACP permission mode id for an agent.
 * Prefers the user's explicit selection when the agent still advertises it,
 * then the agent's current mode, then the first advertised mode.
 */
export function resolveACPMode(
  modes: ACPModeOption[] | null | undefined,
  currentMode: string | undefined,
  preferred?: string,
): string {
  const list = Array.isArray(modes) ? modes.filter((m) => m && m.id) : [];
  if (list.length === 0) return '';
  const pref = (preferred || '').trim();
  if (pref && list.some((m) => m.id === pref)) return pref;
  const cur = (currentMode || '').trim();
  if (cur && list.some((m) => m.id === cur)) return cur;
  return list[0].id;
}

export type ACPModeTone = 'interactive' | 'full_access' | 'plan' | 'read_only';

const ACP_MODE_TONE_PATTERNS: Array<[ACPModeTone, RegExp]> = [
  ['full_access', /bypass|full[-_ ]?access|full[-_ ]?auto|unrestricted|yolo|danger|auto[-_ ]?approve|dont[-_ ]?ask/],
  ['plan', /plan/],
  ['read_only', /read[-_ ]?only|inspect|no[-_ ]?write/],
];

/**
 * Map an ACP mode to the closest Nex permission mode tone so the ACP composer
 * control can reuse the same icons and colors as the built-in permission modes.
 */
export function acpModeTone(mode?: Pick<ACPModeOption, 'id' | 'name'> | null): ACPModeTone {
  const key = `${mode?.id || ''} ${mode?.name || ''}`.trim().toLowerCase();
  if (!key) return 'interactive';
  for (const [tone, pattern] of ACP_MODE_TONE_PATTERNS) {
    if (pattern.test(key)) return tone;
  }
  return 'interactive';
}

const ACP_MODE_I18N_MAP: Record<string, { labelKey: MessageKey; descKey: MessageKey }> = {
  default: { labelKey: 'composer.acp.mode.default', descKey: 'composer.acp.mode.default.desc' },
  interactive: { labelKey: 'composer.acp.mode.default', descKey: 'composer.acp.mode.default.desc' },
  acceptedits: { labelKey: 'composer.acp.mode.acceptEdits', descKey: 'composer.acp.mode.acceptEdits.desc' },
  autoedit: { labelKey: 'composer.acp.mode.acceptEdits', descKey: 'composer.acp.mode.acceptEdits.desc' },
  auto: { labelKey: 'composer.acp.mode.auto', descKey: 'composer.acp.mode.auto.desc' },
  plan: { labelKey: 'composer.acp.mode.plan', descKey: 'composer.acp.mode.plan.desc' },
  planmode: { labelKey: 'composer.acp.mode.plan', descKey: 'composer.acp.mode.plan.desc' },
  fullaccess: { labelKey: 'composer.acp.mode.fullAccess', descKey: 'composer.acp.mode.fullAccess.desc' },
  fullaccessturbo: { labelKey: 'composer.acp.mode.fullAccessTurbo', descKey: 'composer.acp.mode.fullAccessTurbo.desc' },
  turbo: { labelKey: 'composer.acp.mode.fullAccessTurbo', descKey: 'composer.acp.mode.fullAccessTurbo.desc' },
  turbomode: { labelKey: 'composer.acp.mode.fullAccessTurbo', descKey: 'composer.acp.mode.fullAccessTurbo.desc' },
  bypasspermissions: { labelKey: 'composer.acp.mode.fullAccess', descKey: 'composer.acp.mode.fullAccess.desc' },
  bypass: { labelKey: 'composer.acp.mode.fullAccess', descKey: 'composer.acp.mode.fullAccess.desc' },
  fullauto: { labelKey: 'composer.acp.mode.fullAccess', descKey: 'composer.acp.mode.fullAccess.desc' },
  yolo: { labelKey: 'composer.acp.mode.fullAccess', descKey: 'composer.acp.mode.fullAccess.desc' },
  unrestricted: { labelKey: 'composer.acp.mode.fullAccess', descKey: 'composer.acp.mode.fullAccess.desc' },
  dontask: { labelKey: 'composer.acp.mode.dontAsk', descKey: 'composer.acp.mode.dontAsk.desc' },
  readonly: { labelKey: 'composer.acp.mode.readOnly', descKey: 'composer.acp.mode.readOnly.desc' },
  inspect: { labelKey: 'composer.acp.mode.readOnly', descKey: 'composer.acp.mode.readOnly.desc' },
  code: { labelKey: 'composer.acp.mode.code', descKey: 'composer.acp.mode.code.desc' },
  build: { labelKey: 'composer.acp.mode.code', descKey: 'composer.acp.mode.code.desc' },
  ask: { labelKey: 'composer.acp.mode.ask', descKey: 'composer.acp.mode.ask.desc' },
};

function normalizeACPModeKey(raw?: string): string {
  return (raw || '').trim().toLowerCase().replace(/[^a-z0-9]/g, '');
}

const ACP_MODE_ORDER_RANK: Record<string, number> = {
  default: 10,
  interactive: 10,
  acceptedits: 20,
  autoedit: 20,
  auto: 25,
  code: 28,
  build: 28,
  ask: 28,
  fullaccess: 30,
  fullaccessturbo: 30,
  turbo: 30,
  turbomode: 30,
  bypasspermissions: 30,
  bypass: 30,
  fullauto: 30,
  yolo: 30,
  unrestricted: 30,
  dontask: 32,
  plan: 40,
  planmode: 40,
  readonly: 50,
  inspect: 50,
};

function acpModeOrderRank(mode: Pick<ACPModeOption, 'id' | 'name'>): number {
  const idKey = normalizeACPModeKey(mode.id);
  if (idKey in ACP_MODE_ORDER_RANK) return ACP_MODE_ORDER_RANK[idKey];
  const nameKey = normalizeACPModeKey(mode.name);
  if (nameKey in ACP_MODE_ORDER_RANK) return ACP_MODE_ORDER_RANK[nameKey];
  switch (acpModeTone(mode)) {
    case 'full_access':
      return 30;
    case 'plan':
      return 40;
    case 'read_only':
      return 50;
    default:
      return 99;
  }
}

/**
 * Sort ACP permission modes into the same canonical order as Nex's built-in API
 * permission menu: Default -> (Accept edits / Auto) -> Full access -> Plan -> Read-only -> Custom.
 */
export function sortACPModeOptions(modes: ACPModeOption[] | null | undefined): ACPModeOption[] {
  if (!modes || modes.length === 0) return [];
  const deduped: ACPModeOption[] = [];
  const seen = new Set<string>();
  for (const m of modes) {
    const id = (m?.id || '').trim();
    if (!id || seen.has(id)) continue;
    seen.add(id);
    deduped.push(m);
  }
  return deduped
    .map((mode, idx) => ({ mode, idx, rank: acpModeOrderRank(mode) }))
    .sort((a, b) => (a.rank !== b.rank ? a.rank - b.rank : a.idx - b.idx))
    .map((x) => x.mode);
}

/**
 * Localize well-known ACP permission mode names/descriptions while preserving
 * raw agent-advertised labels for unrecognized custom modes.
 */
export function localizeACPMode(
  locale: LocaleCode,
  mode?: Pick<ACPModeOption, 'id' | 'name' | 'description'> | null,
): { label: string; description: string } {
  if (!mode) return { label: '', description: '' };
  const idKey = normalizeACPModeKey(mode.id);
  const nameKey = normalizeACPModeKey(mode.name);
  const isTurboFullAccess =
    idKey === 'fullaccess' && /turbo|--dangerously-skip-permissions/i.test(`${mode.name || ''} ${mode.description || ''}`);
  const entry =
    (isTurboFullAccess ? ACP_MODE_I18N_MAP.fullaccessturbo : undefined) ||
    ACP_MODE_I18N_MAP[idKey] ||
    ACP_MODE_I18N_MAP[nameKey];
  if (entry) {
    return {
      label: formatMsg(locale, entry.labelKey),
      description: formatMsg(locale, entry.descKey),
    };
  }
  return {
    label: (mode.name || mode.id || '').trim(),
    description: (mode.description || '').trim(),
  };
}

const EFFORT_RANK: Record<string, number> = {
  none: 0,
  off: 0,
  disabled: 0,
  minimal: 1,
  min: 1,
  low: 2,
  medium: 3,
  med: 3,
  normal: 3,
  default: 3,
  high: 4,
  extra: 5,
  xhigh: 5,
  extra_high: 5,
  'extra-high': 5,
  very_high: 5,
  max: 6,
  maximum: 6,
};

function effortRank(raw: string): number {
  const key = raw.trim().toLowerCase().replace(/\s+/g, '_');
  if (key in EFFORT_RANK) return EFFORT_RANK[key];
  return 99;
}

/**
 * Sort ACP reasoning effort options from lowest (left of slider) to highest (right of slider).
 * Some CLIs (e.g. grok) return thought_level descending: [xhigh, high, medium, low].
 */
export function sortACPEffortOptions(options: ACPOption[] | null | undefined): ACPOption[] {
  if (!options || options.length === 0) return [];
  const deduped: ACPOption[] = [];
  const seen = new Set<string>();
  for (const item of options) {
    const val = (item?.value || '').trim();
    if (!val || seen.has(val)) continue;
    seen.add(val);
    deduped.push({ value: val, name: (item.name || val).trim() });
  }
  return deduped
    .map((opt, idx) => ({ opt, idx, rank: effortRank(opt.value) }))
    .sort((a, b) => (a.rank !== b.rank ? a.rank - b.rank : a.idx - b.idx))
    .map((x) => x.opt);
}

export function acpDisplayName(config: Pick<ACPConfig, 'agent_id' | 'name' | 'probe'>): string {
  const customName = (config.name || '').trim();
  if (customName) return customName;
  if (acpNames[config.agent_id]) return acpNames[config.agent_id];
  const probeName = (config.probe?.name || '').trim();
  if (probeName) return probeName;
  return config.agent_id;
}

// Keep these channels out of the API provider registry and model pricing.
function buildACPCatalogEntries(
  entries: Array<{ agentId: string; runnerIds: string[]; config: ACPConfig }>,
) {
  const providers = entries.map(({ agentId, runnerIds, config }) => ({
    id: `acp:${agentId}`,
    name: acpDisplayName(config),
    allowed_runner_ids: runnerIds,
    probe: config.probe,
    config,
  }));
  const models = providers.flatMap(({ id, name, probe }): ModelMeta[] => {
    const options = probe?.models?.length ? probe.models : [{ value: 'default', name }];
    const efforts = sortACPEffortOptions(probe?.efforts).map((e) => e.value);
    return options
      .filter((o) => o.value)
      .map((o) => ({
        provider_id: id,
        id: o.value,
        display_name: o.name || o.value,
        source: 'acp',
        context_window: 0,
        max_output_tokens: 0,
        supports_vision: !!probe?.image,
        supports_pdf: false,
        supports_tools: true,
        supports_caching: false,
        supports_reasoning: efforts.length > 0,
        reasoning_levels: efforts,
        pricing: { input_per_1m: 0, output_per_1m: 0, cache_read_per_1m: 0, cache_write_per_1m: 0 },
      }));
  });
  return { providers, models };
}

export function acpCatalog(configs: ACPConfig[], runnerId: string) {
  const entries = configs
    .filter((c) => c.runner_id === runnerId && c.enabled && Boolean((c.agent_id || '').trim()))
    .map((c) => ({
      agentId: c.agent_id.trim(),
      runnerIds: [runnerId],
      config: c,
    }));
  return buildACPCatalogEntries(entries);
}

// Merge enabled ACP agents across all Runners (for global settings like subagent profiles),
// deduplicating by agent_id and preferring the selected Runner's probe metadata when present.
export function acpCatalogAllRunners(configs: ACPConfig[], preferredRunnerId?: string) {
  const byAgent = new Map<string, { runnerIds: string[]; config: ACPConfig }>();
  for (const c of configs) {
    const agentId = (c.agent_id || '').trim();
    if (!c.enabled || !agentId) continue;
    const existing = byAgent.get(agentId);
    if (!existing) {
      byAgent.set(agentId, { runnerIds: c.runner_id ? [c.runner_id] : [], config: c });
      continue;
    }
    if (c.runner_id && !existing.runnerIds.includes(c.runner_id)) {
      existing.runnerIds.push(c.runner_id);
    }
    const existingPreferred = Boolean(preferredRunnerId) && existing.config.runner_id === preferredRunnerId;
    const nextPreferred = Boolean(preferredRunnerId) && c.runner_id === preferredRunnerId;
    if (nextPreferred && !existingPreferred) {
      existing.config = c;
    } else if (!existingPreferred && !existing.config.probe?.models?.length && c.probe?.models?.length) {
      existing.config = c;
    }
  }
  const entries = Array.from(byAgent.entries()).map(([agentId, value]) => ({
    agentId,
    runnerIds: value.runnerIds,
    config: value.config,
  }));
  return buildACPCatalogEntries(entries);
}
