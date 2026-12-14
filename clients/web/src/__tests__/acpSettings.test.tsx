import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { useNexStore, type AppState } from '../core/store';
import { acpCatalog } from '../core/acp';
import type { RunnerRecord } from '../core/types';
import {
  ACP_AGENT_IDS,
  ACP_TOOL_GROUPS,
  ACPAgentsSettingsCard,
  normalizeACPAgentConfig,
  normalizeACPProbeResult,
} from '../features/SettingsACP';

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

/* -------------------------------------------------------------------------- */
/* Fixtures                                                                    */
/* -------------------------------------------------------------------------- */

function makeRunner(id: string, status: 'online' | 'offline'): RunnerRecord {
  return {
    id,
    name: id === 'run_a' ? 'Alpha' : 'Beta',
    hostname: `${id}.local`,
    os: 'linux',
    arch: 'amd64',
    shell: '/bin/bash',
    version: '0.10.0',
    tags: [],
    status,
    last_seen_at: Date.now(),
    synced_config_rev: 1,
    workspace_default: `/tmp/${id}`,
  };
}

const OK_PROBE = {
  name: 'grok',
  version: '0.4.2',
  protocol_version: 1,
  auth_methods: ['oauth'],
  image: true,
  audio: false,
  http: true,
  resume: false,
  load: true,
  models: [
    { value: 'grok-4', name: 'Grok 4' },
    { value: 'grok-4-mini', name: 'Grok 4 Mini' },
  ],
  efforts: [{ value: 'high', name: 'High' }],
  error: '',
};

interface RecordedRequest {
  url: string;
  method: string;
  body: Record<string, unknown> | null;
}

interface HandlerResult {
  status?: number;
  data?: unknown;
}

interface FetchHandlers {
  agents?: () => HandlerResult;
  put?: (body: Record<string, unknown>) => HandlerResult;
  probe?: (body: Record<string, unknown>) => HandlerResult;
}

function jsonResponse(data: unknown, status = 200): Response {
  return new Response(JSON.stringify(data), { status, headers: { 'Content-Type': 'application/json' } });
}

function installFetch(handlers: FetchHandlers) {
  const requests: RecordedRequest[] = [];
  const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const url =
      typeof input === 'string' ? input : input instanceof URL ? input.toString() : (input as Request).url;
    const method = (init?.method || 'GET').toUpperCase();
    const rawBody = typeof init?.body === 'string' ? init.body : '';
    const body = rawBody ? (JSON.parse(rawBody) as Record<string, unknown>) : null;
    requests.push({ url, method, body });

    if (url.includes('/api/v1/acp/agents') && method === 'PUT') {
      const res = handlers.put?.(body ?? {}) ?? { data: body };
      return jsonResponse(res.data ?? null, res.status ?? 200);
    }
    if (url.includes('/api/v1/acp/agents')) {
      const res = handlers.agents?.() ?? { data: [] };
      return jsonResponse(res.data ?? [], res.status ?? 200);
    }
    if (url.includes('/api/v1/acp/probe') && method === 'POST') {
      const res = handlers.probe?.(body ?? {}) ?? { data: OK_PROBE };
      return jsonResponse(res.data ?? null, res.status ?? 200);
    }
    return jsonResponse([]);
  });
  return { fetchMock, requests };
}

function findRequests(requests: RecordedRequest[], path: string, method: string): RecordedRequest[] {
  return requests.filter((r) => r.url.includes(path) && r.method === method);
}

/* -------------------------------------------------------------------------- */
/* DOM helpers (react-dom/client + act, no testing-library)                    */
/* -------------------------------------------------------------------------- */

const mountedRoots: { root: Root; container: HTMLElement }[] = [];

function renderCard(onFlash: (msg: string) => void): HTMLElement {
  const container = document.createElement('div');
  document.body.appendChild(container);
  const root = createRoot(container);
  act(() => {
    root.render(<ACPAgentsSettingsCard onFlash={onFlash} />);
  });
  mountedRoots.push({ root, container });
  return container;
}

async function flush(rounds = 6): Promise<void> {
  for (let i = 0; i < rounds; i++) {
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
  }
}

function testId(container: HTMLElement, id: string): HTMLElement {
  const el = container.querySelector<HTMLElement>(`[data-testid="${id}"]`);
  if (!el) throw new Error(`missing data-testid="${id}"`);
  return el;
}

function queryTestId(container: HTMLElement, id: string): HTMLElement | null {
  return container.querySelector<HTMLElement>(`[data-testid="${id}"]`);
}

function click(el: HTMLElement): void {
  act(() => {
    el.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
  });
}

function selectValue(el: HTMLSelectElement, value: string): void {
  const descriptor = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el) as HTMLSelectElement, 'value');
  act(() => {
    descriptor?.set?.call(el, value);
    el.dispatchEvent(new Event('change', { bubbles: true }));
  });
}

function isChecked(el: HTMLElement): boolean {
  return el.getAttribute('aria-checked') === 'true';
}

function toolToggles(container: HTMLElement, agent: string): HTMLElement[] {
  return Array.from(container.querySelectorAll<HTMLElement>(`[data-testid^="acp-tool-${agent}-"]`));
}

/* -------------------------------------------------------------------------- */
/* Store isolation                                                             */
/* -------------------------------------------------------------------------- */

let originalRunners: RunnerRecord[] = [];
let originalSelectedRunnerId = '';
let originalLocale: AppState['locale'] = 'zh-CN';
let originalRefreshInitialData: () => Promise<void>;

beforeAll(() => {
  const s = useNexStore.getState();
  originalRunners = s.runners;
  originalSelectedRunnerId = s.selectedRunnerId;
  originalLocale = s.locale;
  originalRefreshInitialData = s.refreshInitialData;
});

beforeEach(() => {
  useNexStore.setState({
    locale: 'zh-CN',
    runners: [makeRunner('run_a', 'online'), makeRunner('run_b', 'online')],
    selectedRunnerId: 'run_a',
    // The card refreshes global data after every save/probe; keep that off the network.
    refreshInitialData: vi.fn().mockResolvedValue(undefined),
  });
});

afterEach(() => {
  while (mountedRoots.length > 0) {
    const entry = mountedRoots.pop();
    if (!entry) break;
    act(() => {
      entry.root.unmount();
    });
    entry.container.remove();
  }
  vi.restoreAllMocks();
});

afterAll(() => {
  useNexStore.setState({
    runners: originalRunners,
    selectedRunnerId: originalSelectedRunnerId,
    locale: originalLocale,
    refreshInitialData: originalRefreshInitialData,
  });
});

/* -------------------------------------------------------------------------- */
/* Tests                                                                       */
/* -------------------------------------------------------------------------- */

describe('SettingsACP agents card', () => {
  it('enabling an agent persists only the enable flag, grants no Nex tool, and probes once', async () => {
    const { requests } = installFetch({ agents: () => ({ data: [] }) });
    const onFlash = vi.fn();
    const container = renderCard(onFlash);
    await flush();

    expect(queryTestId(container, 'settings-acp-section')).toBeTruthy();
    expect((testId(container, 'acp-runner-select') as HTMLSelectElement).value).toBe('run_a');
    // Mount only performs the list load: no save and no probe.
    expect(findRequests(requests, '/api/v1/acp/agents', 'GET')).toHaveLength(1);
    expect(findRequests(requests, '/api/v1/acp/agents', 'PUT')).toHaveLength(0);
    expect(findRequests(requests, '/api/v1/acp/probe', 'POST')).toHaveLength(0);

    for (const aid of ACP_AGENT_IDS) {
      expect(isChecked(testId(container, `acp-enable-toggle-${aid}`))).toBe(false);
      expect(toolToggles(container, aid)).toHaveLength(ACP_TOOL_GROUPS.length);
    }

    click(testId(container, 'acp-enable-toggle-grok'));
    await flush();

    const puts = findRequests(requests, '/api/v1/acp/agents', 'PUT');
    expect(puts).toHaveLength(1);
    // Enabling must not smuggle any tool authorization along with it.
    expect(puts[0].body).toEqual({
      runner_id: 'run_a',
      agent_id: 'grok',
      enabled: true,
      tools: [],
      probe: null,
    });

    const probes = findRequests(requests, '/api/v1/acp/probe', 'POST');
    expect(probes).toHaveLength(1);
    // The browser may only name the preset; never a command, argv, env or binary path.
    expect(probes[0].body).toEqual({ runner_id: 'run_a', agent_id: 'grok' });
    expect(JSON.stringify(probes[0].body)).not.toContain('stdio');

    expect(isChecked(testId(container, 'acp-enable-toggle-grok'))).toBe(true);
    expect(testId(container, 'acp-probe-version-grok').textContent).toBe('0.4.2');
    expect(testId(container, 'acp-models-grok').textContent).toContain('Grok 4');
    expect(queryTestId(container, 'acp-probe-error-grok')).toBeNull();
    for (const toggle of toolToggles(container, 'grok')) {
      expect(isChecked(toggle)).toBe(false);
    }
    // save flash + probe flash, and no second probe for the now-healthy agent.
    expect(onFlash).toHaveBeenCalledTimes(2);
    expect(findRequests(requests, '/api/v1/acp/probe', 'POST')).toHaveLength(1);
    // The other preset stayed untouched.
    expect(isChecked(testId(container, 'acp-enable-toggle-agy'))).toBe(false);
  });

  it('rolls the optimistic toggle back when the save fails and never probes an offline runner', async () => {
    useNexStore.setState({ runners: [makeRunner('run_off', 'offline')], selectedRunnerId: '' });
    const { requests } = installFetch({
      agents: () => ({
        data: [{ runner_id: 'run_off', agent_id: 'grok', enabled: false, tools: ['sessions'], probe: null }],
      }),
      put: () => ({ status: 500, data: { error: 'kv write failed' } }),
    });
    const onFlash = vi.fn();
    const container = renderCard(onFlash);
    await flush();

    expect(queryTestId(container, 'acp-runner-offline')).toBeTruthy();
    expect((testId(container, 'acp-probe-btn-grok') as HTMLButtonElement).disabled).toBe(true);
    expect(isChecked(testId(container, 'acp-tool-grok-sessions'))).toBe(true);

    click(testId(container, 'acp-enable-toggle-grok'));
    await flush();

    const puts = findRequests(requests, '/api/v1/acp/agents', 'PUT');
    expect(puts).toHaveLength(1);
    expect(puts[0].body?.enabled).toBe(true);
    expect(findRequests(requests, '/api/v1/acp/probe', 'POST')).toHaveLength(0);

    // Optimistic state was reverted, existing authorization survived the failure.
    expect(isChecked(testId(container, 'acp-enable-toggle-grok'))).toBe(false);
    expect(isChecked(testId(container, 'acp-tool-grok-sessions'))).toBe(true);
    expect(onFlash).toHaveBeenCalledTimes(1);
  });

  it('manual probe renders a probe error without touching the stored authorization', async () => {
    const { requests } = installFetch({
      agents: () => ({
        data: [
          {
            runner_id: 'run_a',
            agent_id: 'agy',
            enabled: true,
            tools: ['todo'],
            probe: OK_PROBE,
          },
        ],
      }),
      probe: () => ({
        data: {
          name: '',
          version: '',
          protocol_version: 0,
          auth_methods: [],
          image: false,
          audio: false,
          http: false,
          resume: false,
          load: false,
          models: [],
          efforts: [],
          error: 'spawn failed: exec: "agy": executable file not found in $PATH',
        },
      }),
    });
    const onFlash = vi.fn();
    const container = renderCard(onFlash);
    await flush();

    // An enabled agent with a healthy probe is never re-probed automatically.
    expect(findRequests(requests, '/api/v1/acp/probe', 'POST')).toHaveLength(0);
    expect(testId(container, 'acp-probe-version-agy').textContent).toBe('0.4.2');

    click(testId(container, 'acp-probe-btn-agy'));
    await flush();

    const probes = findRequests(requests, '/api/v1/acp/probe', 'POST');
    // An enabled agent whose probe failed is retried automatically, so only the lower bound is stable.
    expect(probes.length).toBeGreaterThanOrEqual(1);
    for (const req of probes) {
      expect(req.body).toEqual({ runner_id: 'run_a', agent_id: 'agy' });
    }

    expect(testId(container, 'acp-probe-error-agy').textContent).toContain('executable file not found');
    expect(testId(container, 'acp-probe-version-agy').textContent).toBe('-');
    expect(isChecked(testId(container, 'acp-enable-toggle-agy'))).toBe(true);
    expect(isChecked(testId(container, 'acp-tool-agy-todo'))).toBe(true);
    // Probing is read-only: it never writes an authorization back to the server.
    expect(findRequests(requests, '/api/v1/acp/agents', 'PUT')).toHaveLength(0);
    expect(onFlash.mock.calls.length).toBeGreaterThanOrEqual(1);
  });

  it('keeps tool authorization isolated per runner when the runner selection changes', async () => {
    const { requests } = installFetch({
      agents: () => ({
        data: [
          {
            runner_id: 'run_a',
            agent_id: 'grok',
            enabled: true,
            tools: ['sessions', 'memory'],
            probe: OK_PROBE,
          },
          { runner_id: 'run_b', agent_id: 'grok', enabled: false, tools: ['browser'], probe: null },
        ],
      }),
      put: (body) => ({ data: body }),
    });
    const onFlash = vi.fn();
    const container = renderCard(onFlash);
    await flush();

    const runnerSelect = testId(container, 'acp-runner-select') as HTMLSelectElement;
    expect(runnerSelect.value).toBe('run_a');
    expect(isChecked(testId(container, 'acp-enable-toggle-grok'))).toBe(true);
    expect(isChecked(testId(container, 'acp-tool-grok-sessions'))).toBe(true);
    expect(isChecked(testId(container, 'acp-tool-grok-memory'))).toBe(true);
    expect(isChecked(testId(container, 'acp-tool-grok-browser'))).toBe(false);

    // Switch to the second runner: nothing from run_a may leak into run_b.
    selectValue(runnerSelect, 'run_b');
    await flush();

    expect(runnerSelect.value).toBe('run_b');
    expect(isChecked(testId(container, 'acp-enable-toggle-grok'))).toBe(false);
    expect(isChecked(testId(container, 'acp-tool-grok-sessions'))).toBe(false);
    expect(isChecked(testId(container, 'acp-tool-grok-memory'))).toBe(false);
    expect(isChecked(testId(container, 'acp-tool-grok-browser'))).toBe(true);
    expect(findRequests(requests, '/api/v1/acp/probe', 'POST')).toHaveLength(0);

    // Authorize one more group on run_b only.
    click(testId(container, 'acp-tool-grok-memory'));
    await flush();

    const puts = findRequests(requests, '/api/v1/acp/agents', 'PUT');
    expect(puts).toHaveLength(1);
    expect(puts[0].body).toEqual({
      runner_id: 'run_b',
      agent_id: 'grok',
      enabled: false,
      tools: ['memory', 'browser'],
      probe: null,
    });

    // Switching back shows run_a untouched by the run_b write.
    selectValue(runnerSelect, 'run_a');
    await flush();

    expect(runnerSelect.value).toBe('run_a');
    expect(isChecked(testId(container, 'acp-enable-toggle-grok'))).toBe(true);
    expect(isChecked(testId(container, 'acp-tool-grok-sessions'))).toBe(true);
    expect(isChecked(testId(container, 'acp-tool-grok-memory'))).toBe(true);
    expect(isChecked(testId(container, 'acp-tool-grok-browser'))).toBe(false);

    // Revoking on run_a removes only that group from that runner.
    click(testId(container, 'acp-tool-grok-sessions'));
    await flush();

    const revoke = findRequests(requests, '/api/v1/acp/agents', 'PUT')[1];
    expect(revoke.body?.runner_id).toBe('run_a');
    expect(revoke.body?.agent_id).toBe('grok');
    expect(revoke.body?.enabled).toBe(true);
    // Only the revoked group is dropped; the rest of run_a's own authorization is preserved.
    expect(revoke.body?.tools).toEqual(['memory']);
    // The already-known probe snapshot is round-tripped so a tool toggle cannot wipe it.
    expect(revoke.body?.probe).toMatchObject({ version: '0.4.2', protocol_version: 1, error: '' });
    expect(isChecked(testId(container, 'acp-tool-grok-sessions'))).toBe(false);
    expect(isChecked(testId(container, 'acp-tool-grok-memory'))).toBe(true);
  });

  it('normalizes server payloads without widening the tool allowlist', () => {
    const cfg = normalizeACPAgentConfig({
      runnerId: 'run_a',
      agentId: 'grok',
      enabled: 'true',
      tools: ['memory', 'sessions', 'rm -rf', 'memory'],
      probe: { protocolVersion: 1, HTTP: true, authMethods: ['oauth'], models: [{ id: 'grok-4' }] },
    });
    expect(cfg).not.toBeNull();
    expect(cfg?.runner_id).toBe('run_a');
    expect(cfg?.agent_id).toBe('grok');
    // Only a real boolean enables an agent; unknown groups are dropped and order is canonical.
    expect(cfg?.enabled).toBe(false);
    expect(cfg?.tools).toEqual(['sessions', 'memory']);
    expect(cfg?.probe?.protocol_version).toBe(1);
    expect(cfg?.probe?.http).toBe(true);
    expect(cfg?.probe?.auth_methods).toEqual(['oauth']);
    expect(cfg?.probe?.models).toEqual([{ value: 'grok-4', name: '' }]);

    expect(normalizeACPAgentConfig({ agent_id: '' })).toBeNull();
    expect(normalizeACPProbeResult(null)).toMatchObject({
      version: '',
      protocol_version: 0,
      auth_methods: [],
      models: [],
      efforts: [],
      error: '',
      image: false,
      audio: false,
      http: false,
      resume: false,
      load: false,
    });
  });

  it('builds runner-scoped ACP catalog with default model fallback and blocks cross-backend/cross-runner switching', async () => {
    const configs = [
      {
        runner_id: 'run_a',
        agent_id: 'grok' as const,
        enabled: true,
        tools: [],
        probe: { ...OK_PROBE, models: [] },
      },
      {
        runner_id: 'run_b',
        agent_id: 'agy' as const,
        enabled: true,
        tools: [],
        probe: { ...OK_PROBE, name: 'agy', models: [{ value: 'gemini-3', name: 'Gemini 3' }] },
      },
    ];
    const catA = acpCatalog(configs, 'run_a');
    expect(catA.providers.map((p) => p.id)).toEqual(['acp:grok']);
    expect(catA.models.map((m) => m.id)).toEqual(['default']);

    const catB = acpCatalog(configs, 'run_b');
    expect(catB.providers.map((p) => p.id)).toEqual(['acp:agy']);
    expect(catB.models.map((m) => m.id)).toEqual(['gemini-3']);

    useNexStore.setState({
      runners: [makeRunner('run_a', 'online'), makeRunner('run_b', 'online')],
      providers: [
        {
          id: 'openai',
          name: 'OpenAI',
          driver: 'openai_responses',
          base_url: 'https://api.openai.com',
          api_key: '',
          proxy_mode: 'direct',
          enabled: true,
        },
      ],
      models: [
        {
          provider_id: 'openai',
          id: 'gpt-4.1',
          display_name: 'GPT-4.1',
          source: 'custom',
          context_window: 128000,
          max_output_tokens: 16384,
          supports_vision: true,
          supports_pdf: false,
          supports_tools: true,
          supports_caching: false,
          supports_reasoning: false,
          pricing: { input_per_1m: 0, output_per_1m: 0, cache_read_per_1m: 0, cache_write_per_1m: 0 },
        },
      ],
      acpAgents: configs,
      activeSessionId: 'sess_acp_1',
      sessions: [
        {
          id: 'sess_acp_1',
          runner_id: 'run_a',
          workspace_path: '/tmp/run_a',
          title: 'ACP test',
          provider_id: 'acp:grok',
          model_id: 'default',
          depth: 0,
          agent_profile_slug: '',
          permission_mode: 'interactive',
          latest_context_tokens: 0,
          context_window_limit: 0,
          status: 'idle',
          created_at: Date.now(),
          updated_at: Date.now(),
          last_active_at: Date.now(),
        },
      ],
      selectedRunnerId: 'run_a',
      selectedProviderId: 'acp:grok',
      selectedModelId: 'default',
    });

    // Cross-backend switch on active ACP session is blocked (even if selectedProviderId were transiently cleared).
    useNexStore.getState().setSelectedProvider('openai');
    expect(useNexStore.getState().selectedProviderId).toBe('acp:grok');

    useNexStore.setState({ selectedProviderId: '' });
    useNexStore.getState().setSelectedProvider('openai');
    expect(useNexStore.getState().selectedProviderId).toBe('');

    useNexStore.setState({ selectedProviderId: 'acp:grok' });
    useNexStore.getState().setSelectedModel('openai', 'gpt-4.1');
    expect(useNexStore.getState().selectedProviderId).toBe('acp:grok');

    // Cross-runner switch on active ACP session is blocked.
    useNexStore.getState().setSelectedRunner('run_b');
    expect(useNexStore.getState().selectedRunnerId).toBe('run_a');
    expect(useNexStore.getState().selectedProviderId).toBe('acp:grok');

    // Draft model fallback: after ACP probe replaces "default" with advertised models,
    // refreshInitialData resolves the stale "default" model to the first advertised model.
    useNexStore.setState({
      refreshInitialData: originalRefreshInitialData,
      activeSessionId: '',
      selectedRunnerId: 'run_b',
      selectedProviderId: 'acp:agy',
      selectedModelId: 'default',
      draftProviderId: 'acp:agy',
      draftModelId: 'default',
    });
    const refreshSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : (input as Request).url;
      if (url.includes('/api/v1/runners')) return jsonResponse([makeRunner('run_a', 'online'), makeRunner('run_b', 'online')]);
      if (url.includes('/api/v1/acp/agents')) return jsonResponse(configs);
      if (url.includes('/api/v1/preferences')) return jsonResponse({ theme: 'dark', locale: 'en-US' });
      if (url.includes('/api/v1/stats')) return jsonResponse(null);
      return jsonResponse([]);
    });
    await useNexStore.getState().refreshInitialData();
    const after = useNexStore.getState();
    expect(after.selectedRunnerId).toBe('run_b');
    expect(after.acpAgents).toEqual(configs);
    expect(after.draftModelId).toBe('gemini-3');
    expect(after.selectedProviderId).toBe('acp:agy');
    expect(after.selectedModelId).toBe('gemini-3');
    refreshSpy.mockRestore();
  });
});
