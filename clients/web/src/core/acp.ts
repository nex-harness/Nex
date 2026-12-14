import type { ModelMeta } from './types';

export interface ACPOption { value: string; name: string }
export interface ACPProbeResult {
  name: string;
  version: string;
  protocol_version: number;
  auth_methods: string[] | null;
  image: boolean;
  audio: boolean;
  http: boolean;
  load: boolean;
  resume: boolean;
  models: ACPOption[] | null;
  efforts: ACPOption[] | null;
  error?: string;
}
export interface ACPConfig {
  runner_id: string;
  agent_id: 'grok' | 'agy';
  enabled: boolean;
  tools: string[];
  probe?: ACPProbeResult;
}

export const acpNames = { grok: 'Grok Build', agy: 'Antigravity' };
export const isACP = (id?: string) => !!id?.startsWith('acp:');
export const changesRuntime = (from: string, to: string) =>
  !!from && from !== to && (isACP(from) || isACP(to));

// Keep these channels out of the API provider registry and model pricing.
export function acpCatalog(configs: ACPConfig[], runnerId: string) {
  const providers = configs.filter((c) => c.runner_id === runnerId && c.enabled && acpNames[c.agent_id]).map((c) => ({
    id: `acp:${c.agent_id}`, name: acpNames[c.agent_id], allowed_runner_ids: [runnerId], probe: c.probe,
  }));
  const models = providers.flatMap(({ id, name, probe }): ModelMeta[] => {
    const options = probe?.models?.length ? probe.models : [{ value: 'default', name }];
    const efforts = (probe?.efforts || []).map((e) => e.value).filter(Boolean);
    return options.filter((o) => o.value).map((o) => ({
      provider_id: id, id: o.value, display_name: o.name || o.value, source: 'acp',
      context_window: 0, max_output_tokens: 0, supports_vision: !!probe?.image,
      supports_pdf: false, supports_tools: true, supports_caching: false,
      supports_reasoning: efforts.length > 0, reasoning_levels: efforts,
      pricing: { input_per_1m: 0, output_per_1m: 0, cache_read_per_1m: 0, cache_write_per_1m: 0 },
    }));
  });
  return { providers, models };
}
