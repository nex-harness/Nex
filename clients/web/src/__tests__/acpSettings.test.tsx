import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { useNexStore, type AppState } from '../core/store';
import { acpCatalog, acpCatalogAllRunners, acpModeTone, localizeACPMode, resolveACPMode, sortACPEffortOptions, sortACPModeOptions } from '../core/acp';
import { resolveEffortLevels } from '../core/effort';
import type { RunnerRecord } from '../core/types';
import {
  ACP_AGENT_IDS,
  ACP_AUTO_REFRESH_COOLDOWN_MS,
  ACP_TOOL_GROUPS,
  ACPAgentsSettingsCard,
  normalizeACPAgentConfig,
  normalizeACPProbeResult,
  normalizeACPUsageResult,
  resetACPAutoRefreshCooldown,
} from '../features/SettingsACP';

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

function makeRunner(
  id: string,
  status: 'online' | 'offline',
  opts?: { capabilities?: string[]; version?: string },
): RunnerRecord {
  return {
    id,
    name: id === 'run_a' ? 'Alpha' : 'Beta',
    hostname: `${id}.local`,
    os: 'linux',
    arch: 'amd64',
    shell: '/bin/bash',
    version: opts?.version ?? '0.11.0',
    tags: [],
    status,
    last_seen_at: Date.now(),
    synced_config_rev: 1,
    workspace_default: `/tmp/${id}`,
    capabilities: opts?.capabilities ?? ['self_update_v1', 'ask_user_v2', 'acp_v1'],
  };
}

const OK_PROBE = {
  name: 'grok',
  version: '0.4.2',
  protocol_version: 1,
  auth_methods: ['oauth'],
  authenticated: true,
  image: true,
  audio: false,
  http: true,
  resume: false,
  load: true,
  models: [
    { value: 'grok-4', name: 'Grok 4' },
    { value: 'grok-4-mini', name: 'Grok 4 Mini' },
  ],
  // Descending order like real grok CLI to verify ascending sort
  efforts: [
    { value: 'xhigh', name: 'Extra High' },
    { value: 'high', name: 'High' },
    { value: 'medium', name: 'Medium' },
    { value: 'low', name: 'Low' },
  ],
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
  del?: (url: string) => HandlerResult;
  toolsGet?: () => HandlerResult;
  toolsPut?: (body: Record<string, unknown>) => HandlerResult;
  probe?: (body: Record<string, unknown>) => HandlerResult;
  login?: (body: Record<string, unknown>) => HandlerResult;
  install?: (body: Record<string, unknown>) => HandlerResult;
  usage?: (body: Record<string, unknown>) => HandlerResult;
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

    if (url.includes('/api/v1/acp/tools') && method === 'PUT') {
      const res = handlers.toolsPut?.(body ?? {}) ?? { data: body };
      return jsonResponse(res.data ?? null, res.status ?? 200);
    }
    if (url.includes('/api/v1/acp/tools')) {
      const res = handlers.toolsGet?.() ?? { data: { tools: [] } };
      return jsonResponse(res.data ?? { tools: [] }, res.status ?? 200);
    }
    if (url.includes('/api/v1/acp/agents') && method === 'DELETE') {
      const res = handlers.del?.(url) ?? { data: { deleted: true } };
      return jsonResponse(res.data ?? null, res.status ?? 200);
    }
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
    if (url.includes('/api/v1/acp/login') && method === 'POST') {
      const res = handlers.login?.(body ?? {}) ?? {
        data: { started: true, url: 'https://accounts.example.com/device', code: 'ABCD-1234', message: 'Open URL' },
      };
      return jsonResponse(res.data ?? null, res.status ?? 200);
    }
    if (url.includes('/api/v1/acp/install') && method === 'POST') {
      const res = handlers.install?.(body ?? {}) ?? {
        data: { installed: true, command: 'npm install -g @agentclientprotocol/claude-agent-acp', output: 'added 1 package' },
      };
      return jsonResponse(res.data ?? null, res.status ?? 200);
    }
    if (url.includes('/api/v1/acp/usage') && (method === 'POST' || method === 'GET')) {
      const res = handlers.usage?.(body ?? {}) ?? {
        data: {
          supported: false,
          ok: false,
          groups: [],
          error: 'ACP: no usage command is configured for this agent',
        },
      };
      return jsonResponse(res.data ?? null, res.status ?? 200);
    }
    return jsonResponse([]);
  });
  return { fetchMock, requests };
}

function findRequests(requests: RecordedRequest[], path: string, method: string): RecordedRequest[] {
  return requests.filter((r) => r.url.includes(path) && r.method === method);
}

const mountedRoots: { root: Root; container: HTMLElement }[] = [];

function renderCard(onFlash: (msg: string, isErr?: boolean) => void): HTMLElement {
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

function setInputValue(el: HTMLInputElement, value: string): void {
  act(() => {
    const nativeSetter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set;
    nativeSetter?.call(el, value);
    el.dispatchEvent(new Event('input', { bubbles: true }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
  });
}

const originalRefreshInitialData = useNexStore.getState().refreshInitialData;
let initialStateSnapshot: Partial<AppState>;

beforeAll(() => {
  const s = useNexStore.getState();
  initialStateSnapshot = {
    runners: s.runners,
    selectedRunnerId: s.selectedRunnerId,
    preferences: s.preferences,
    acpAgents: s.acpAgents,
    providers: s.providers,
    models: s.models,
    sessions: s.sessions,
    activeSessionId: s.activeSessionId,
    selectedProviderId: s.selectedProviderId,
    selectedModelId: s.selectedModelId,
    draftProviderId: s.draftProviderId,
    draftModelId: s.draftModelId,
  };
});

beforeEach(() => {
  resetACPAutoRefreshCooldown();
  useNexStore.setState({
    runners: [makeRunner('run_a', 'online'), makeRunner('run_b', 'offline')],
    selectedRunnerId: 'run_a',
    locale: 'en-US',
    refreshInitialData: vi.fn(async () => {}),
  });
});

afterEach(() => {
  while (mountedRoots.length > 0) {
    const entry = mountedRoots.pop()!;
    act(() => {
      entry.root.unmount();
    });
    entry.container.remove();
  }
  vi.restoreAllMocks();
});

afterAll(() => {
  useNexStore.setState({
    ...initialStateSnapshot,
    refreshInitialData: originalRefreshInitialData,
  });
});

describe('SettingsACP agents card', () => {
  it('starts with an empty agent list and adds agents via the + picker (4 built-ins + custom)', async () => {
    const { requests } = installFetch({
      agents: () => ({ data: [] }),
      toolsGet: () => ({ data: { tools: [] } }),
      toolsPut: (body) => ({ data: { tools: body.tools } }),
      put: (body) => ({ data: body }),
      probe: () => ({ data: OK_PROBE }),
    });
    const container = renderCard(vi.fn());
    await flush();

    // Default is empty: no built-in agents are listed before the user adds one.
    expect(ACP_AGENT_IDS).toEqual(['grok', 'agy', 'claude', 'codex']);
    for (const id of ACP_AGENT_IDS) {
      expect(queryTestId(container, `acp-agent-card-${id}`)).toBeNull();
    }
    expect(testId(container, 'acp-empty-agents')).toBeTruthy();

    // Tool switches are global (not per-agent) and default off.
    for (const group of ACP_TOOL_GROUPS) {
      expect(testId(container, `acp-global-tool-${group}`).getAttribute('aria-checked')).toBe('false');
    }

    // Click "Allow All" -> saves all 13 tool groups in one PUT /api/v1/acp/tools.
    click(testId(container, 'acp-tools-allow-all-btn'));
    await flush();

    const toolPuts = findRequests(requests, '/api/v1/acp/tools', 'PUT');
    expect(toolPuts).toHaveLength(1);
    expect(toolPuts[0].body).toEqual({ tools: [...ACP_TOOL_GROUPS] });
    for (const group of ACP_TOOL_GROUPS) {
      expect(testId(container, `acp-global-tool-${group}`).getAttribute('aria-checked')).toBe('true');
    }

    // Add dialog lists the 4 built-in agents plus the custom option.
    click(testId(container, 'acp-add-agent-btn'));
    await flush();
    expect(testId(container, 'acp-add-agent-dialog')).toBeTruthy();
    for (const id of ACP_AGENT_IDS) {
      expect(testId(container, `acp-add-option-${id}`)).toBeTruthy();
    }
    expect(testId(container, 'acp-add-option-custom')).toBeTruthy();

    // Add Grok Build -> PUT config, auto-probe, card appears with exactly one enable switch.
    click(testId(container, 'acp-add-option-grok'));
    await flush();
    const puts = findRequests(requests, '/api/v1/acp/agents', 'PUT');
    expect(puts).toHaveLength(1);
    expect(puts[0].body).toMatchObject({ runner_id: 'run_a', agent_id: 'grok', enabled: false });
    expect(findRequests(requests, '/api/v1/acp/probe', 'POST')).toHaveLength(1);
    expect(queryTestId(container, 'acp-add-agent-dialog')).toBeNull();
    const card = testId(container, 'acp-agent-card-grok');
    expect(card.querySelectorAll('[role="switch"]')).toHaveLength(1);
    expect(testId(container, 'acp-enable-toggle-grok').getAttribute('aria-checked')).toBe('false');

    // Re-opening the picker no longer offers already-added Grok Build.
    click(testId(container, 'acp-add-agent-btn'));
    await flush();
    expect(queryTestId(container, 'acp-add-option-grok')).toBeNull();
    expect(testId(container, 'acp-add-option-agy')).toBeTruthy();
  });

  it('auto-probes after adding, shows Signed in badge when authenticated, and triggers login when unauthenticated', async () => {
    const openSpy = vi.spyOn(window, 'open').mockImplementation(() => null);
    const { requests } = installFetch({
      agents: () => ({ data: [] }),
      put: (body) => ({ data: body }),
      probe: (body) =>
        body.agent_id === 'grok'
          ? { data: OK_PROBE }
          : { data: { protocol_version: 1, authenticated: false, error: 'ACP: sign in with the official CLI' } },
      login: () => ({
        data: {
          started: true,
          url: 'https://login.example.com/auth',
          code: 'WXYZ-9876',
          message: 'Visit https://login.example.com/auth and enter WXYZ-9876',
        },
      }),
    });

    const container = renderCard(vi.fn());
    await flush();

    // Add Grok -> auto-probe -> Signed in badge.
    click(testId(container, 'acp-add-agent-btn'));
    await flush();
    click(testId(container, 'acp-add-option-grok'));
    await flush();
    expect(testId(container, 'acp-login-status-grok').textContent).toContain('Signed in');
    expect(queryTestId(container, 'acp-login-btn-grok')).toBeNull();

    // Add Claude -> unauthenticated probe -> clickable Sign in button -> login flow.
    click(testId(container, 'acp-add-agent-btn'));
    await flush();
    click(testId(container, 'acp-add-option-claude'));
    await flush();
    expect(testId(container, 'acp-login-btn-claude')).toBeTruthy();

    click(testId(container, 'acp-login-btn-claude'));
    await flush();

    const loginReqs = findRequests(requests, '/api/v1/acp/login', 'POST');
    expect(loginReqs).toHaveLength(1);
    expect(loginReqs[0].body).toEqual({ runner_id: 'run_a', agent_id: 'claude' });
    expect(openSpy).toHaveBeenCalledWith('https://login.example.com/auth', '_blank', 'noopener,noreferrer');
    expect(testId(container, 'acp-login-info-claude').textContent).toContain('WXYZ-9876');
  });

  it('warns and disables probing when runner version does not advertise acp_v1', async () => {
    useNexStore.setState({
      runners: [
        makeRunner('run_old', 'online', { version: '0.9.5', capabilities: ['self_update_v1'] }),
      ],
      selectedRunnerId: 'run_old',
    });
    const { requests } = installFetch({
      agents: () => ({
        data: [{ runner_id: 'run_old', agent_id: 'grok', enabled: false, tools: [], probe: null }],
      }),
    });
    const container = renderCard(vi.fn());
    await flush();

    const banner = testId(container, 'acp-runner-outdated-banner');
    expect(banner.textContent).toContain('0.9.5');
    expect((testId(container, 'acp-probe-btn-grok') as HTMLButtonElement).disabled).toBe(true);
    expect((testId(container, 'acp-login-btn-grok') as HTMLButtonElement).disabled).toBe(true);
    expect(findRequests(requests, '/api/v1/acp/probe', 'POST')).toHaveLength(0);
  });

  it('allows adding a custom ACP agent with a custom startup command and removing configured agents', async () => {
    const { requests } = installFetch({
      agents: () => ({ data: [] }),
      put: (body) => ({ data: body }),
      probe: () => ({ data: OK_PROBE }),
    });
    const container = renderCard(vi.fn());
    await flush();

    click(testId(container, 'acp-add-agent-btn'));
    await flush();
    click(testId(container, 'acp-add-option-custom'));
    await flush();

    setInputValue(testId(container, 'acp-custom-id-input') as HTMLInputElement, 'my-agent');
    setInputValue(testId(container, 'acp-custom-name-input') as HTMLInputElement, 'My Custom CLI');
    setInputValue(testId(container, 'acp-custom-cmd-input') as HTMLInputElement, 'my-agent acp --stdio');

    act(() => {
      testId(container, 'acp-custom-form').dispatchEvent(
        new Event('submit', { bubbles: true, cancelable: true }),
      );
    });
    await flush();

    const puts = findRequests(requests, '/api/v1/acp/agents', 'PUT');
    expect(puts).toHaveLength(1);
    expect(puts[0].body).toMatchObject({
      runner_id: 'run_a',
      agent_id: 'my-agent',
      name: 'My Custom CLI',
      command: 'my-agent acp --stdio',
      enabled: false,
    });
    expect(testId(container, 'acp-agent-card-my-agent')).toBeTruthy();

    // Remove the added agent.
    click(testId(container, 'acp-delete-btn-my-agent'));
    await flush();

    const dels = findRequests(requests, '/api/v1/acp/agents', 'DELETE');
    expect(dels).toHaveLength(1);
    expect(queryTestId(container, 'acp-agent-card-my-agent')).toBeNull();
  });

  it('sorts ACP reasoning efforts ascending (low -> medium -> high -> xhigh) so slider matches label', () => {
    const sorted = sortACPEffortOptions([
      { value: 'xhigh', name: 'Extra High' },
      { value: 'high', name: 'High' },
      { value: 'medium', name: 'Medium' },
      { value: 'low', name: 'Low' },
    ]);
    expect(sorted.map((o) => o.value)).toEqual(['low', 'medium', 'high', 'xhigh']);

    const cat = acpCatalog(
      [
        {
          runner_id: 'run_a',
          agent_id: 'grok',
          enabled: true,
          tools: [],
          probe: OK_PROBE,
        },
      ],
      'run_a',
    );
    expect(cat.models[0].reasoning_levels).toEqual(['low', 'medium', 'high', 'xhigh']);

    // Even if a model arrives with descending reasoning_levels directly, resolveEffortLevels sorts ascending.
    const resolved = resolveEffortLevels({
      ...cat.models[0],
      reasoning_levels: ['xhigh', 'high', 'medium', 'low'],
    });
    expect(resolved.map((l) => l.value)).toEqual(['low', 'medium', 'high', 'xhigh']);
  });

  it('supports one-click install for missing ACP CLI and auto-probes after install', async () => {
    const { requests } = installFetch({
      agents: () => ({
        data: [
          {
            runner_id: 'run_a',
            agent_id: 'codex',
            enabled: false,
            tools: [],
            probe: {
              installed: false,
              error: 'ACP: install codex-acp (or Node.js/npx) on this runner',
              install_command: 'npm install -g @agentclientprotocol/codex-acp',
            },
          },
        ],
      }),
      install: () => ({
        data: {
          installed: true,
          command: 'npm install -g @agentclientprotocol/codex-acp',
          output: 'installed codex-acp',
        },
      }),
      probe: () => ({ data: { ...OK_PROBE, name: 'codex', version: '0.1.0' } }),
    });

    const container = renderCard(vi.fn());
    await flush();

    // Install button is shown and login button is hidden while binary is missing.
    expect(testId(container, 'acp-install-btn-codex')).toBeTruthy();
    expect(queryTestId(container, 'acp-login-btn-codex')).toBeNull();

    click(testId(container, 'acp-install-btn-codex'));
    await flush();

    const installReqs = findRequests(requests, '/api/v1/acp/install', 'POST');
    expect(installReqs).toHaveLength(1);
    expect(installReqs[0].body).toEqual({ runner_id: 'run_a', agent_id: 'codex' });
    expect(findRequests(requests, '/api/v1/acp/probe', 'POST')).toHaveLength(1);
    expect(testId(container, 'acp-install-output-codex').textContent).toContain('installed codex-acp');
  });

  it('switches runners via left sidebar, keeps configs isolated, and enforces cross-backend/cross-runner guards', async () => {
    installFetch({
      agents: () => ({
        data: [
          { runner_id: 'run_a', agent_id: 'grok', enabled: true, tools: ['sessions'], probe: OK_PROBE },
          { runner_id: 'run_b', agent_id: 'claude', enabled: false, tools: [], probe: null },
        ],
      }),
    });

    const container = renderCard(vi.fn());
    await flush();

    // Sidebar marks the active runner with the standard selected style.
    const sidebar = testId(container, 'acp-runner-sidebar');
    expect(sidebar).toBeTruthy();
    expect(testId(container, 'acp-runner-item-run_a').getAttribute('aria-pressed')).toBe('true');
    expect(testId(container, 'acp-runner-item-run_a').className).toContain('bg-selected');
    expect(testId(container, 'acp-runner-item-run_b').getAttribute('aria-pressed')).toBe('false');
    expect(testId(container, 'acp-enable-toggle-grok').getAttribute('aria-checked')).toBe('true');

    // Switching runners shows only that runner's configured agents (no implicit defaults).
    click(testId(container, 'acp-runner-item-run_b'));
    await flush();
    expect(testId(container, 'acp-runner-item-run_b').getAttribute('aria-pressed')).toBe('true');
    expect(testId(container, 'acp-runner-item-run_b').className).toContain('bg-selected');
    expect(queryTestId(container, 'acp-agent-card-grok')).toBeNull();
    expect(testId(container, 'acp-enable-toggle-claude').getAttribute('aria-checked')).toBe('false');
    expect((testId(container, 'acp-probe-btn-claude') as HTMLButtonElement).disabled).toBe(true);

    expect(normalizeACPAgentConfig({ agent_id: '' })).toBeNull();
    expect(normalizeACPProbeResult(null)).toMatchObject({
      version: '',
      protocol_version: 0,
      auth_methods: [],
      authenticated: false,
      models: [],
      efforts: [],
      error: '',
    });

    const configs = [
      {
        runner_id: 'run_a',
        agent_id: 'grok',
        enabled: true,
        tools: [],
        probe: { ...OK_PROBE, models: [] },
      },
      {
        runner_id: 'run_b',
        agent_id: 'my-custom',
        name: 'My Custom',
        command: 'my-cli acp',
        enabled: true,
        tools: [],
        probe: { ...OK_PROBE, name: 'my-custom', models: [{ value: 'custom-v1', name: 'Custom v1' }] },
      },
    ];
    expect(acpCatalog(configs, 'run_a').models.map((m) => m.id)).toEqual(['default']);
    expect(acpCatalog(configs, 'run_b').providers[0].name).toBe('My Custom');
    expect(acpCatalog(configs, 'run_b').models.map((m) => m.id)).toEqual(['custom-v1']);

    // acpCatalogAllRunners merges enabled ACP agents across all Runners for global settings
    // (e.g. Settings → Agents) so profiles enabled on another Runner stay selectable.
    const merged = acpCatalogAllRunners(
      [
        ...configs,
        {
          runner_id: 'run_b',
          agent_id: 'grok',
          enabled: true,
          tools: [],
          probe: { ...OK_PROBE, models: [{ value: 'grok-fast', name: 'Grok Fast' }] },
        },
      ],
      'run_b',
    );
    expect(merged.providers.map((p) => p.id)).toEqual(['acp:grok', 'acp:my-custom']);
    expect(merged.providers.find((p) => p.id === 'acp:grok')?.allowed_runner_ids).toEqual(['run_a', 'run_b']);
    expect(merged.models.filter((m) => m.provider_id === 'acp:grok').map((m) => m.id)).toEqual(['grok-fast']);
    expect(merged.models.filter((m) => m.provider_id === 'acp:my-custom').map((m) => m.id)).toEqual(['custom-v1']);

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

    useNexStore.getState().setSelectedProvider('openai');
    expect(useNexStore.getState().selectedProviderId).toBe('acp:grok');

    useNexStore.getState().setSelectedRunner('run_b');
    expect(useNexStore.getState().selectedRunnerId).toBe('run_a');
  });

  it('parses ACP permission modes and resolves the effective mode', () => {
    const probe = normalizeACPProbeResult({
      protocol_version: 1,
      authenticated: true,
      modes: [
        { id: 'default', name: 'Default', description: 'Ask first' },
        { id: 'accept-edits', name: 'Accept edits' },
        { id: 'plan', name: 'Plan' },
      ],
      current_mode: 'default',
    });
    expect(probe.modes?.map((m) => m.id)).toEqual(['default', 'accept-edits', 'plan']);
    expect(probe.modes?.[0].description).toBe('Ask first');
    expect(probe.current_mode).toBe('default');

    const modes = probe.modes;
    expect(resolveACPMode(modes, 'default', 'plan')).toBe('plan');
    expect(resolveACPMode(modes, 'default', 'not-offered')).toBe('default');
    expect(resolveACPMode(modes, 'unknown', '')).toBe('default');
    expect(resolveACPMode([], 'default', 'plan')).toBe('');
  });

  it('maps real agy/grok ACP modes onto Nex permission tones for consistent composer styling', () => {
    // agy: ACP session modes plus the CLI-only full-access mode appended by pkg/acp/modes.go.
    const agyModes = [
      { id: 'default', name: 'Default' },
      { id: 'accept-edits', name: 'Accept edits' },
      { id: 'auto', name: 'Auto' },
      { id: 'plan', name: 'Plan' },
      { id: 'full-access', name: 'Full access (Turbo)' },
    ];
    expect(agyModes.map(acpModeTone)).toEqual([
      'interactive',
      'interactive',
      'interactive',
      'plan',
      'full_access',
    ]);

    // grok: permission modes synthesized from its --permission-mode launch flag.
    const grokModes = [
      { id: 'default', name: 'Default' },
      { id: 'auto', name: 'Auto' },
      { id: 'bypassPermissions', name: 'Full access' },
      { id: 'plan', name: 'Plan' },
    ];
    expect(grokModes.map(acpModeTone)).toEqual(['interactive', 'interactive', 'full_access', 'plan']);

    // claude/codex style modes
    expect(acpModeTone({ id: 'bypassPermissions', name: 'Bypass permissions' })).toBe('full_access');
    expect(acpModeTone({ id: 'read-only', name: 'Read only' })).toBe('read_only');
    expect(acpModeTone(null)).toBe('interactive');

    // Canonical order matches API permission menu: Default -> Auto/Accept edits -> Full access -> Plan -> Read-only -> Custom
    expect(sortACPModeOptions(agyModes).map((m) => m.id)).toEqual([
      'default',
      'accept-edits',
      'auto',
      'full-access',
      'plan',
    ]);
    expect(sortACPModeOptions(grokModes).map((m) => m.id)).toEqual([
      'default',
      'auto',
      'bypassPermissions',
      'plan',
    ]);
    expect(
      sortACPModeOptions([
        { id: 'plan', name: 'Plan' },
        { id: 'custom-mode', name: 'Custom' },
        { id: 'read-only', name: 'Read only' },
        { id: 'bypassPermissions', name: 'Bypass permissions' },
        { id: 'default', name: 'Default' },
      ]).map((m) => m.id),
    ).toEqual(['default', 'bypassPermissions', 'plan', 'read-only', 'custom-mode']);
  });

  it('localizes known ACP permission modes for zh-CN/en-US and preserves unknown custom modes', () => {
    expect(
      localizeACPMode('zh-CN', {
        id: 'full-access',
        name: 'Full access (Turbo)',
        description: 'Auto-approve all tool permission requests without prompting (--dangerously-skip-permissions).',
      }),
    ).toEqual({
      label: '完全访问 (Turbo)',
      description: '自动批准所有工具权限请求，无需确认（--dangerously-skip-permissions）。',
    });

    expect(localizeACPMode('zh-CN', { id: 'full-access', name: 'Full access' }).label).toBe('完全访问');
    expect(localizeACPMode('zh-CN', { id: 'default', name: 'Default' }).label).toBe('默认');
    expect(localizeACPMode('zh-CN', { id: 'accept-edits', name: 'Accept edits' }).label).toBe('自动接受编辑');
    expect(localizeACPMode('zh-CN', { id: 'auto', name: 'Auto' }).label).toBe('自动');
    expect(localizeACPMode('zh-CN', { id: 'plan', name: 'Plan' }).label).toBe('计划模式');
    expect(localizeACPMode('zh-CN', { id: 'bypassPermissions', name: 'Bypass permissions' }).label).toBe('完全访问');
    expect(localizeACPMode('zh-CN', { id: 'read-only', name: 'Read only' }).label).toBe('只读浏览');
    expect(localizeACPMode('zh-CN', { id: 'dontAsk', name: "Don't ask" }).label).toBe('免确认');

    expect(localizeACPMode('en-US', { id: 'accept-edits', name: 'Accept edits' }).label).toBe('Accept edits');
    expect(
      localizeACPMode('zh-CN', { id: 'custom-architect', name: 'Architect', description: 'Custom design mode' }),
    ).toEqual({
      label: 'Architect',
      description: 'Custom design mode',
    });
  });

  it('stores ACP mode draft and patches active ACP session acp_mode', async () => {
    const { requests } = installFetch({});
    useNexStore.setState({
      activeSessionId: '',
      acpMode: '',
      sessions: [],
      refreshInitialData: vi.fn(async () => {}),
    });
    useNexStore.getState().setAcpMode('auto');
    expect(useNexStore.getState().acpMode).toBe('auto');

    useNexStore.setState({
      activeSessionId: 'sess_acp_mode',
      sessions: [
        {
          id: 'sess_acp_mode',
          runner_id: 'run_a',
          workspace_path: '/tmp/run_a',
          title: 'ACP mode',
          provider_id: 'acp:agy',
          model_id: 'default',
          permission_mode: 'interactive',
          acp_mode: '',
          depth: 0,
          agent_profile_slug: 'main',
          latest_context_tokens: 0,
          context_window_limit: 0,
          status: 'idle',
          created_at: Date.now(),
          updated_at: Date.now(),
          last_active_at: Date.now(),
        },
      ],
    });
    useNexStore.getState().setAcpMode('accept-edits');
    expect(useNexStore.getState().sessions[0].acp_mode).toBe('accept-edits');
    const patches = requests.filter(
      (r) => r.method === 'PATCH' && r.url.includes('/api/v1/sessions/sess_acp_mode'),
    );
    expect(patches).toHaveLength(1);
    expect(patches[0].body).toEqual({ acp_mode: 'accept-edits' });
    useNexStore.setState({ activeSessionId: '', sessions: [] });
  });

  it('renders runner list before global tools and displays refreshable account usage', async () => {
    const cachedUsage = {
      supported: true,
      ok: true,
      fetched_at: '2026-12-15T10:00:00Z',
      groups: [
        {
          name: 'Gemini Models',
          buckets: [
            {
              id: 'gemini-weekly',
              name: 'Weekly Limit Remaining',
              window: 'weekly',
              remaining_fraction: 0.75,
              remaining_percent: 75,
              reset_at: '2026-12-22T03:04:12Z',
            },
            {
              id: 'gemini-5h',
              name: 'Five Hour Limit Remaining',
              window: '5h',
              remaining_fraction: 0.4,
              remaining_percent: 40,
              reset_at: '2026-12-15T16:14:13Z',
            },
          ],
        },
      ],
    };
    const { requests } = installFetch({
      agents: () => ({
        data: [
          {
            runner_id: 'run_a',
            agent_id: 'agy',
            enabled: true,
            tools: [],
            probe: OK_PROBE,
            usage_command: 'agy usage --json',
            usage: cachedUsage,
          },
        ],
      }),
      usage: () => ({ data: { ...cachedUsage, fetched_at: '2026-12-15T11:00:00Z' } }),
    });

    const container = renderCard(vi.fn());
    await flush();

    // Device/runner list appears above the global tool authorization card.
    const sidebar = testId(container, 'acp-runner-sidebar');
    const toolsCard = testId(container, 'acp-global-tools-card');
    expect(
      Boolean(sidebar.compareDocumentPosition(toolsCard) & Node.DOCUMENT_POSITION_FOLLOWING),
    ).toBe(true);

    // Cached usage buckets show remaining percent.
    expect(testId(container, 'acp-usage-section-agy')).toBeTruthy();
    const weekly = testId(container, 'acp-usage-bucket-agy-gemini-weekly');
    expect(weekly.textContent).toContain('Weekly Limit Remaining');
    expect(weekly.textContent).toContain('75%');
    expect(testId(container, 'acp-usage-bucket-agy-gemini-5h').textContent).toContain('40%');

    // Manual refresh posts to /api/v1/acp/usage with the configured usage command.
    click(testId(container, 'acp-usage-refresh-agy'));
    await flush();
    const usageReqs = findRequests(requests, '/api/v1/acp/usage', 'POST');
    expect(usageReqs.length).toBeGreaterThanOrEqual(1);
    expect(usageReqs[usageReqs.length - 1].body).toMatchObject({
      runner_id: 'run_a',
      agent_id: 'agy',
      command: 'agy usage --json',
    });
  });

  it('shows unsupported usage hint and allows saving a custom usage command for unsupported agents', async () => {
    const { requests } = installFetch({
      agents: () => ({
        data: [
          {
            runner_id: 'run_a',
            agent_id: 'claude',
            enabled: false,
            tools: [],
            probe: OK_PROBE,
            usage: {
              supported: false,
              ok: false,
              groups: [],
              fetched_at: '2026-12-15T10:00:00Z',
              error: 'ACP: no usage command is configured for "claude"',
            },
          },
        ],
      }),
      put: (body) => ({ data: body }),
    });
    const container = renderCard(vi.fn());
    await flush();

    expect(testId(container, 'acp-usage-unsupported-claude')).toBeTruthy();

    setInputValue(
      testId(container, 'acp-usage-cmd-input-claude') as HTMLInputElement,
      'my-cli usage --json',
    );
    await flush();
    click(testId(container, 'acp-usage-cmd-save-claude'));
    await flush();

    const puts = findRequests(requests, '/api/v1/acp/agents', 'PUT');
    expect(puts).toHaveLength(1);
    expect(puts[0].body).toMatchObject({
      runner_id: 'run_a',
      agent_id: 'claude',
      usage_command: 'my-cli usage --json',
    });

    // normalizeACPUsageResult tolerates malformed payloads.
    const normalized = normalizeACPUsageResult({ groups: [{ name: 'G', buckets: [{ name: 'B', remaining_fraction: 1.5 }] }] });
    expect(normalized.supported).toBe(true);
    expect(normalized.groups[0].buckets[0].remaining_fraction).toBe(1);
    expect(normalized.groups[0].buckets[0].remaining_percent).toBe(100);
  });

  it('auto-refreshes configured agents on mount with loading indicators and displays account and plan', async () => {
    let resolveProbe!: (res: Response) => void;
    let resolveUsage!: (res: Response) => void;
    const probePending = new Promise<Response>((resolve) => {
      resolveProbe = resolve;
    });
    const usagePending = new Promise<Response>((resolve) => {
      resolveUsage = resolve;
    });

    const requests: RecordedRequest[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url =
        typeof input === 'string' ? input : input instanceof URL ? input.toString() : (input as Request).url;
      const method = (init?.method || 'GET').toUpperCase();
      const rawBody = typeof init?.body === 'string' ? init.body : '';
      const body = rawBody ? (JSON.parse(rawBody) as Record<string, unknown>) : null;
      requests.push({ url, method, body });

      if (url.includes('/api/v1/acp/tools')) {
        return jsonResponse({ tools: [] });
      }
      if (url.includes('/api/v1/acp/agents')) {
        return jsonResponse([
          {
            runner_id: 'run_a',
            agent_id: 'agy',
            enabled: true,
            tools: [],
            probe: { ...OK_PROBE, name: 'Antigravity', version: '1.5.31' },
            usage: {
              supported: true,
              ok: true,
              fetched_at: '2026-12-21T15:51:00Z',
              groups: [
                {
                  name: 'Gemini Models',
                  buckets: [
                    { id: 'gemini-weekly', name: 'Weekly Limit Remaining', window: 'weekly', remaining_fraction: 0.9 },
                  ],
                },
              ],
            },
          },
        ]);
      }
      if (url.includes('/api/v1/acp/probe') && method === 'POST') {
        return probePending;
      }
      if (url.includes('/api/v1/acp/usage') && method === 'POST') {
        return usagePending;
      }
      return jsonResponse([]);
    });

    const container = renderCard(vi.fn());
    await flush();

    // Auto-refresh triggers both probe and usage immediately on mount; action buttons
    // show busy state without spawning redundant duplicate spinners over cached cards.
    expect(findRequests(requests, '/api/v1/acp/probe', 'POST')).toHaveLength(1);
    expect(findRequests(requests, '/api/v1/acp/usage', 'POST')).toHaveLength(1);
    expect(queryTestId(container, 'acp-runner-refreshing-badge')).toBeNull();
    expect(queryTestId(container, 'acp-probe-loading-agy')).toBeNull();
    expect(queryTestId(container, 'acp-usage-loading-agy')).toBeNull();
    expect((testId(container, 'acp-refresh-all-btn') as HTMLButtonElement).disabled).toBe(true);
    expect((testId(container, 'acp-probe-btn-agy') as HTMLButtonElement).disabled).toBe(true);
    expect((testId(container, 'acp-usage-refresh-agy') as HTMLButtonElement).disabled).toBe(true);

    // Resolve live probe & usage responses containing account + plan + refreshed version/quota.
    resolveProbe(
      jsonResponse({
        ...OK_PROBE,
        name: 'Antigravity',
        version: '1.6.1',
        account: 'alice@example.com',
        plan: 'Google AI Ultra',
      }),
    );
    resolveUsage(
      jsonResponse({
        supported: true,
        ok: true,
        fetched_at: '2026-12-21T16:00:00Z',
        groups: [
          {
            name: 'Gemini Models',
            buckets: [
              { id: 'gemini-weekly', name: 'Weekly Limit Remaining', window: 'weekly', remaining_fraction: 0.82 },
            ],
          },
        ],
      }),
    );
    await flush();

    // Busy states clear and updated account, plan, version, and usage render without clobbering.
    expect((testId(container, 'acp-refresh-all-btn') as HTMLButtonElement).disabled).toBe(false);
    expect((testId(container, 'acp-probe-btn-agy') as HTMLButtonElement).disabled).toBe(false);
    expect((testId(container, 'acp-usage-refresh-agy') as HTMLButtonElement).disabled).toBe(false);
    expect(testId(container, 'acp-account-agy').textContent).toContain('alice@example.com');
    expect(testId(container, 'acp-plan-agy').textContent).toContain('Google AI Ultra');
    expect(testId(container, 'acp-agent-card-agy').textContent).toContain('1.6.1');
    expect(testId(container, 'acp-usage-bucket-agy-gemini-weekly').textContent).toContain('82%');
  });

  it('throttles auto-refresh to once per 60s per runner across remounts while keeping manual refresh unrestricted', async () => {
    let now = 1_700_000_000_000;
    vi.spyOn(Date, 'now').mockImplementation(() => now);
    const { requests } = installFetch({
      agents: () => ({
        data: [
          {
            runner_id: 'run_a',
            agent_id: 'agy',
            enabled: true,
            tools: [],
            probe: OK_PROBE,
          },
        ],
      }),
      probe: () => ({ data: OK_PROBE }),
      usage: () => ({
        data: { supported: true, ok: true, groups: [], fetched_at: '2026-12-21T16:00:00Z' },
      }),
    });

    // First mount triggers auto-refresh.
    renderCard(vi.fn());
    await flush();
    expect(findRequests(requests, '/api/v1/acp/probe', 'POST')).toHaveLength(1);
    expect(findRequests(requests, '/api/v1/acp/usage', 'POST')).toHaveLength(1);

    // Unmount and remount after 30s (within 60s cooldown) -> no second auto-refresh.
    const firstMount = mountedRoots.pop()!;
    act(() => {
      firstMount.root.unmount();
    });
    firstMount.container.remove();
    now += 30_000;

    const secondContainer = renderCard(vi.fn());
    await flush();
    expect(findRequests(requests, '/api/v1/acp/probe', 'POST')).toHaveLength(1);
    expect(findRequests(requests, '/api/v1/acp/usage', 'POST')).toHaveLength(1);

    // Manual Refresh button bypasses cooldown immediately.
    click(testId(secondContainer, 'acp-refresh-all-btn'));
    await flush();
    expect(findRequests(requests, '/api/v1/acp/probe', 'POST')).toHaveLength(2);
    expect(findRequests(requests, '/api/v1/acp/usage', 'POST')).toHaveLength(2);

    // Remount after full 60s cooldown -> triggers auto-refresh again.
    const secondMount = mountedRoots.pop()!;
    act(() => {
      secondMount.root.unmount();
    });
    secondMount.container.remove();
    now += ACP_AUTO_REFRESH_COOLDOWN_MS;

    renderCard(vi.fn());
    await flush();
    expect(findRequests(requests, '/api/v1/acp/probe', 'POST')).toHaveLength(3);
    expect(findRequests(requests, '/api/v1/acp/usage', 'POST')).toHaveLength(3);
  });
});
