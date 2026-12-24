import { afterEach, describe, expect, it, vi } from 'vitest';
import type { ModelMeta, ProviderRecord, SessionRecord } from '../core/types';
import type { ACPConfig } from '../core/acp';
import { useNexStore } from '../core/store';

function makeModel(providerId: string, id: string, levels: string[]): ModelMeta {
  return {
    id,
    provider_id: providerId,
    display_name: id,
    source: 'custom',
    context_window: 128000,
    max_output_tokens: 16384,
    supports_vision: true,
    supports_pdf: false,
    supports_tools: true,
    supports_reasoning: levels.length > 0,
    supports_caching: true,
    reasoning_levels: levels,
    pricing: {
      input_per_1m: 0,
      output_per_1m: 0,
      cache_read_per_1m: 0,
      cache_write_per_1m: 0,
    },
  };
}

afterEach(() => {
  vi.restoreAllMocks();
  useNexStore.setState({
    activeSessionId: '',
    sessionEfforts: {},
    sessionModels: {},
    modelEfforts: {},
    draftThinkingEffort: 'high',
    thinkingEffort: 'high',
    acpAgents: [],
    sessions: [],
  });
});

describe('Per-model thinking effort persistence', () => {
  it('remembers thinking effort independently per API and ACP model and syncs to preferences and active session', async () => {
    const prefUpdates: Array<Record<string, unknown>> = [];
    const sessionPatches: Array<{ url: string; body: Record<string, unknown> }> = [];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();
      const body = typeof init?.body === 'string' && init.body ? JSON.parse(init.body) : {};
      if (url.endsWith('/api/v1/preferences') && method === 'PUT') {
        prefUpdates.push(body);
        return new Response(JSON.stringify(body), { status: 200 });
      }
      if (url.includes('/api/v1/sessions/') && method === 'PATCH') {
        sessionPatches.push({ url, body });
        return new Response(JSON.stringify({ ok: true }), { status: 200 });
      }
      return new Response(JSON.stringify([]), { status: 200 });
    });

    const providers: ProviderRecord[] = [
      {
        id: 'p1',
        name: 'Provider 1',
        driver: 'openai_responses',
        base_url: 'http://127.0.0.1:3425/v1',
        api_key: 'magpie',
        proxy_mode: 'direct',
        enabled: true,
      },
    ];
    const models: ModelMeta[] = [
      makeModel('p1', 'deepseek-flash', ['off', 'low', 'high', 'max']),
      makeModel('p1', 'claude-opus', ['off', 'low', 'medium', 'high', 'max']),
      makeModel('p1', 'gpt-mini', ['off', 'low', 'medium']),
    ];
    const acpAgents: ACPConfig[] = [
      {
        runner_id: 'run_1',
        agent_id: 'agy',
        enabled: true,
        tools: [],
        probe: {
          name: 'Antigravity',
          version: '1.0.0',
          protocol_version: 1,
          auth_methods: [],
          installed: true,
          authenticated: true,
          image: true,
          audio: false,
          http: true,
          resume: true,
          load: true,
          models: [
            { value: 'gemini-neon', name: 'Gemini Neon' },
            { value: 'claude-opus-5', name: 'Claude Opus 5.5' },
          ],
          efforts: [
            { value: 'low', name: 'Low' },
            { value: 'medium', name: 'Medium' },
            { value: 'high', name: 'High' },
            { value: 'xhigh', name: 'Extra High' },
          ],
          error: '',
        },
      },
    ];

    useNexStore.setState({
      activeSessionId: '',
      selectedRunnerId: 'run_1',
      providers,
      models,
      acpAgents,
      selectedProviderId: 'p1',
      selectedModelId: 'deepseek-flash',
      draftProviderId: 'p1',
      draftModelId: 'deepseek-flash',
      thinkingEffort: 'high',
      draftThinkingEffort: 'high',
      modelEfforts: {},
      sessionEfforts: {},
      sessionModels: {},
    });

    // 1. Set effort per model in draft mode
    useNexStore.getState().setThinkingEffort(''); // off for deepseek-flash
    expect(useNexStore.getState().modelEfforts['p1::deepseek-flash']).toBe('');
    expect(prefUpdates[prefUpdates.length - 1].model_efforts).toEqual({
      'p1::deepseek-flash': 'off',
    });

    useNexStore.getState().setSelectedModel('p1', 'claude-opus');
    useNexStore.getState().setThinkingEffort('max');
    expect(useNexStore.getState().modelEfforts['p1::claude-opus']).toBe('max');

    // Switching back to deepseek-flash restores '' (off), NOT 'max'
    useNexStore.getState().setSelectedModel('p1', 'deepseek-flash');
    expect(useNexStore.getState().thinkingEffort).toBe('');

    // Switching back to claude-opus restores 'max'
    useNexStore.getState().setSelectedModel('p1', 'claude-opus');
    expect(useNexStore.getState().thinkingEffort).toBe('max');

    // Switching to unconfigured gpt-mini clamps 'max' -> 'medium' (highest supported)
    useNexStore.getState().setSelectedModel('p1', 'gpt-mini');
    expect(useNexStore.getState().thinkingEffort).toBe('medium');

    // 2. ACP models also store effort independently per model
    useNexStore.getState().setSelectedProvider('acp:agy');
    useNexStore.getState().setSelectedModel('acp:agy', 'gemini-neon');
    useNexStore.getState().setThinkingEffort('high');

    useNexStore.getState().setSelectedModel('acp:agy', 'claude-opus-5');
    useNexStore.getState().setThinkingEffort('xhigh');

    useNexStore.getState().setSelectedModel('acp:agy', 'gemini-neon');
    expect(useNexStore.getState().thinkingEffort).toBe('high');

    useNexStore.getState().setSelectedModel('acp:agy', 'claude-opus-5');
    expect(useNexStore.getState().thinkingEffort).toBe('xhigh');

    // 3. Inside an active session, switching model restores that model's remembered effort and PATCHes session
    const sess: SessionRecord = {
      id: 'sess_active_1',
      runner_id: 'run_1',
      workspace_path: '/tmp/ws',
      title: 'Active Session',
      provider_id: 'p1',
      model_id: 'claude-opus',
      thinking_effort: 'max',
      depth: 0,
      agent_profile_slug: 'main',
      permission_mode: 'interactive',
      latest_context_tokens: 0,
      context_window_limit: 128000,
      status: 'idle',
      created_at: 1000,
      updated_at: 2000,
      last_active_at: 2000,
    };
    useNexStore.setState({
      activeSessionId: 'sess_active_1',
      sessions: [sess],
      selectedProviderId: 'p1',
      selectedModelId: 'claude-opus',
      thinkingEffort: 'max',
    });

    sessionPatches.length = 0;
    useNexStore.getState().setSelectedModel('p1', 'deepseek-flash');
    expect(useNexStore.getState().thinkingEffort).toBe('');
    expect(useNexStore.getState().sessions[0].thinking_effort).toBe('off');
    expect(sessionPatches).toHaveLength(1);
    expect(sessionPatches[0].body).toEqual({
      provider_id: 'p1',
      model_id: 'deepseek-flash',
      thinking_effort: 'off',
    });
  });
});
