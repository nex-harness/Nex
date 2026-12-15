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
  login_command?: string;
  install_command?: string;
  image: boolean;
  audio: boolean;
  http: boolean;
  load: boolean;
  resume: boolean;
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
export function acpCatalog(configs: ACPConfig[], runnerId: string) {
  const providers = configs
    .filter((c) => c.runner_id === runnerId && c.enabled && Boolean((c.agent_id || '').trim()))
    .map((c) => ({
      id: `acp:${c.agent_id}`,
      name: acpDisplayName(c),
      allowed_runner_ids: [runnerId],
      probe: c.probe,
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
