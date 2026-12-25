import '@testing-library/jest-dom/vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { acpSupportsUsage, type ACPConfig } from '../core/acp';
import { useNexStore } from '../core/store';
import { formatACPBucketLabel, formatACPResetCountdown } from '../features/ACPUsagePanel';
import { ConversationPane } from '../features/ConversationPane';

function jsonResponse(data: unknown, status = 200): Response {
  return new Response(JSON.stringify(data), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function makeRunner(status: 'online' | 'offline' = 'online') {
  return {
    id: 'run_acp_1',
    name: 'M4',
    hostname: 'm4.local',
    os: 'darwin',
    arch: 'arm64',
    shell: '/bin/zsh',
    version: '0.13.1',
    tags: [],
    capabilities: ['acp_v1'],
    synced_config_rev: 0,
    status,
    last_seen_at: Date.now(),
    workspace_default: '/tmp/ws',
    created_at: Date.now(),
  };
}

function makeAgyAgent(overrides?: Partial<ACPConfig>): ACPConfig {
  return {
    runner_id: 'run_acp_1',
    agent_id: 'agy',
    name: 'Antigravity',
    enabled: true,
    tools: [],
    probe: {
      name: 'Antigravity',
      version: '1.0.0',
      protocol_version: 1,
      auth_methods: ['oauth'],
      installed: true,
      authenticated: true,
      image: true,
      audio: false,
      http: true,
      load: true,
      resume: true,
      models: [
        { value: 'gemini-4-neon', name: 'Gemini 4 Neon' },
        { value: 'gemini-4-hydrogen', name: 'Gemini 4 Hydrogen' },
      ],
      efforts: [
        { value: 'medium', name: 'Medium' },
        { value: 'high', name: 'High' },
      ],
      modes: [],
    },
    ...overrides,
  };
}

describe('ACP usage helpers', () => {
  it('detects whether an ACP agent supports usage queries', () => {
    expect(acpSupportsUsage({ agent_id: 'agy' })).toBe(true);
    expect(acpSupportsUsage({ agent_id: 'grok' })).toBe(true);
    expect(acpSupportsUsage({ agent_id: 'claude' })).toBe(false);
    expect(acpSupportsUsage({ agent_id: 'claude', usage_command: 'claude-usage --json' })).toBe(true);
    expect(acpSupportsUsage({ agent_id: 'custom-bot' })).toBe(false);
    expect(
      acpSupportsUsage({
        agent_id: 'custom-bot',
        usage: { supported: true, ok: true, groups: [] },
      }),
    ).toBe(true);
  });

  it('formats bucket window labels and relative reset countdowns in en-US and zh-CN', () => {
    expect(formatACPBucketLabel({ name: 'Weekly Limit Remaining', window: 'weekly', remaining_fraction: 0.9 }, 'en-US')).toBe(
      'Weekly limit',
    );
    expect(formatACPBucketLabel({ name: 'Five Hour Limit Remaining', window: '5h', remaining_fraction: 0.77 }, 'zh-CN')).toBe(
      '5 小时额度',
    );
    expect(formatACPBucketLabel({ name: 'Custom Quota', remaining_fraction: 0.5 }, 'en-US')).toBe('Custom Quota');

    const now = Date.parse('2026-12-17T10:00:00Z');
    const in5d21h = new Date(now + (5 * 86400 + 21 * 3600) * 1000).toISOString();
    expect(formatACPResetCountdown({ reset_at: in5d21h }, 'en-US', now)).toBe('Resets in 5d 21h');
    expect(formatACPResetCountdown({ reset_at: in5d21h }, 'zh-CN', now)).toBe('5 天 21 小时后重置');

    const in1h53m = new Date(now + (1 * 3600 + 53 * 60) * 1000).toISOString();
    expect(formatACPResetCountdown({ reset_at: in1h53m }, 'en-US', now)).toBe('Resets in 1h 53m');

    const in45s = new Date(now + 45 * 1000).toISOString();
    expect(formatACPResetCountdown({ reset_at: in45s }, 'en-US', now)).toBe('Resets in <1m');

    const past = new Date(now - 60_000).toISOString();
    expect(formatACPResetCountdown({ reset_at: past }, 'en-US', now)).toBe('');
    expect(formatACPResetCountdown({ reset_after_seconds: 1800 }, 'en-US', now)).toBe('Resets in 30m');
  });
});

describe('Composer model popover ACP Usage panel', () => {
  const origFetch = globalThis.fetch;

  beforeEach(() => {
    useNexStore.setState({
      locale: 'en-US',
      mainView: 'workspace',
      activeSessionId: '',
      composerText: '',
      sidebarVisible: false,
      sidePaneVisible: false,
      showBottomPanel: false,
      sessions: [],
      streams: {},
      runners: [makeRunner('online') as never],
      selectedRunnerId: 'run_acp_1',
      selectedWorkspacePath: '/tmp/ws',
      selectedProviderId: 'acp:agy',
      selectedModelId: 'gemini-4-neon',
      providers: [
        {
          id: 'p_api',
          name: 'OpenAI',
          type: 'openai',
          base_url: 'https://api.openai.com/v1',
          enabled: true,
        } as never,
      ],
      models: [
        {
          provider_id: 'p_api',
          id: 'gpt-5',
          display_name: 'GPT-5',
          source: 'custom',
          context_window: 200000,
          max_output_tokens: 8192,
          supports_vision: false,
          supports_pdf: false,
          supports_tools: true,
          supports_reasoning: false,
          supports_caching: true,
        } as never,
      ],
      acpAgents: [makeAgyAgent()],
      acpUsageLoading: {},
      acpUsageErrors: {},
    });
  });

  afterEach(() => {
    cleanup();
    globalThis.fetch = origFetch;
    vi.restoreAllMocks();
  });

  it('hides View Usage for API providers and ACP agents without a usage command', () => {
    useNexStore.setState({
      selectedProviderId: 'p_api',
      selectedModelId: 'gpt-5',
    });
    const { rerender } = render(<ConversationPane />);
    fireEvent.click(screen.getByTestId('model-effort-btn'));
    expect(screen.queryByTestId('composer-acp-usage-trigger')).toBeNull();

    // Switch to an ACP agent with no built-in or custom usage command (claude).
    useNexStore.setState({
      acpAgents: [
        makeAgyAgent({
          agent_id: 'claude',
          name: 'Claude Code',
          usage_command: '',
          probe: {
            ...makeAgyAgent().probe!,
            name: 'Claude Code',
            models: [{ value: 'claude-sonnet', name: 'Claude Sonnet' }],
          },
        }),
      ],
      selectedProviderId: 'acp:claude',
      selectedModelId: 'claude-sonnet',
    });
    rerender(<ConversationPane />);
    expect(screen.queryByTestId('composer-acp-usage-trigger')).toBeNull();
  });

  it('shows View Usage and refreshes every time the Usage panel is displayed', async () => {
    let callCount = 0;
    const futureReset = new Date(Date.now() + 2 * 3600 * 1000).toISOString();
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes('/api/v1/acp/usage')) {
        callCount += 1;
        const fraction = callCount === 1 ? 0.9 : 0.77;
        return jsonResponse({
          agent_id: 'agy',
          supported: true,
          ok: true,
          fetched_at: new Date().toISOString(),
          groups: [
            {
              name: 'Gemini Models',
              buckets: [
                {
                  id: 'gemini-weekly',
                  name: 'Weekly Limit Remaining',
                  window: 'weekly',
                  remaining_fraction: fraction,
                  reset_at: futureReset,
                },
              ],
            },
            {
              name: 'Claude and GPT models',
              buckets: [
                {
                  id: '3p-weekly',
                  name: 'Weekly Limit Remaining',
                  window: 'weekly',
                  remaining_fraction: 1,
                },
              ],
            },
          ],
        });
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(<ConversationPane />);
    fireEvent.click(screen.getByTestId('model-effort-btn'));

    const trigger = screen.getByTestId('composer-acp-usage-trigger');
    expect(trigger).toHaveTextContent('View Usage');

    // First display -> fetches usage (90% left)
    fireEvent.click(trigger);
    await waitFor(() => {
      expect(screen.getByTestId('composer-acp-usage-bucket-gemini-weekly')).toHaveTextContent('90% left');
    });
    expect(screen.getByTestId('composer-acp-usage-group-Gemini Models')).toBeInTheDocument();
    expect(screen.getByTestId('composer-acp-usage-group-Claude and GPT models')).toHaveTextContent('100% left');
    expect(callCount).toBe(1);

    // Pressing Escape closes only the usage submenu first, keeping the model popover open.
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(screen.queryByTestId('composer-acp-usage-submenu')).toBeNull();
    expect(screen.getByTestId('composer-acp-usage-trigger')).toBeInTheDocument();

    // Opening View Usage a second time -> refreshes again (77% left)
    fireEvent.click(screen.getByTestId('composer-acp-usage-trigger'));
    await waitFor(() => {
      expect(screen.getByTestId('composer-acp-usage-bucket-gemini-weekly')).toHaveTextContent('77% left');
    });
    expect(callCount).toBe(2);
  });

  it('keeps cached usage visible and displays an error when refresh fails', async () => {
    useNexStore.setState({
      acpAgents: [
        makeAgyAgent({
          usage: {
            agent_id: 'agy',
            supported: true,
            ok: true,
            fetched_at: new Date().toISOString(),
            groups: [
              {
                name: 'Gemini Models',
                buckets: [
                  {
                    id: 'gemini-5h',
                    name: 'Five Hour Limit Remaining',
                    window: '5h',
                    remaining_fraction: 0.65,
                  },
                ],
              },
            ],
          },
        }),
      ],
    });

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      if (String(input).includes('/api/v1/acp/usage')) {
        return jsonResponse({
          agent_id: 'agy',
          supported: true,
          ok: false,
          groups: [],
          error: 'network timeout',
        });
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(<ConversationPane />);
    fireEvent.click(screen.getByTestId('model-effort-btn'));
    fireEvent.click(screen.getByTestId('composer-acp-usage-trigger'));

    // Cached bucket remains visible immediately
    expect(screen.getByTestId('composer-acp-usage-bucket-gemini-5h')).toHaveTextContent('65% left');

    // Error surfaces alongside cached data once the failed refresh completes
    await waitFor(() => {
      expect(screen.getByTestId('composer-acp-usage-error')).toHaveTextContent('network timeout');
    });
    expect(screen.getByTestId('composer-acp-usage-bucket-gemini-5h')).toHaveTextContent('65% left');
  });

  it('does not query usage when the runner is offline and renders raw text fallback when provided', () => {
    const fetchSpy = vi.fn();
    globalThis.fetch = fetchSpy as typeof fetch;

    useNexStore.setState({
      runners: [makeRunner('offline') as never],
      acpAgents: [
        makeAgyAgent({
          agent_id: 'claude',
          name: 'Claude Code',
          usage_command: 'claude-usage',
          probe: {
            ...makeAgyAgent().probe!,
            name: 'Claude Code',
            models: [{ value: 'claude-sonnet', name: 'Claude Sonnet' }],
          },
          usage: {
            agent_id: 'claude',
            supported: true,
            ok: true,
            groups: [],
            raw_text: 'Remaining: 80% (resets tomorrow)',
          },
        }),
      ],
      selectedProviderId: 'acp:claude',
      selectedModelId: 'claude-sonnet',
    });

    render(<ConversationPane />);
    fireEvent.click(screen.getByTestId('model-effort-btn'));
    fireEvent.click(screen.getByTestId('composer-acp-usage-trigger'));

    expect(screen.getByTestId('composer-acp-usage-raw')).toHaveTextContent('Remaining: 80%');
    expect(screen.getByTestId('composer-acp-usage-offline')).toBeInTheDocument();
    expect(fetchSpy).not.toHaveBeenCalled();
  });

  it('styles the ACP mode trigger like the built-in permission mode trigger', () => {
    useNexStore.setState({
      acpMode: '',
      activeSessionId: '',
      acpAgents: [
        makeAgyAgent({
          probe: {
            ...makeAgyAgent().probe!,
            modes: [
              { id: 'default', name: 'Default', description: 'Ask first' },
              { id: 'bypassPermissions', name: 'Bypass permissions' },
              { id: 'plan', name: 'Plan mode' },
              { id: 'read-only', name: 'Read only' },
            ],
            current_mode: 'bypassPermissions',
          },
        }),
      ],
    });

    const { rerender } = render(<ConversationPane />);
    const acpBtn = screen.getByTestId('acp-mode-btn');
    const acpBtnClass = acpBtn.className;
    const acpIconClass = acpBtn.querySelector('svg')?.getAttribute('class') || '';
    expect(acpIconClass).toContain('text-amber-600');

    fireEvent.click(acpBtn);
    expect(screen.getByTestId('acp-mode-menu')).toBeInTheDocument();
    expect(screen.getByTestId('acp-mode-option-bypassPermissions')).toHaveClass('bg-selected');

    useNexStore.setState({
      selectedProviderId: 'p_api',
      selectedModelId: 'gpt-5',
      permissionMode: 'full_access',
    });
    rerender(<ConversationPane />);
    const permissionBtn = screen.getByTestId('permission-mode-btn');
    expect(permissionBtn.className).toBe(acpBtnClass);
    expect(permissionBtn.querySelector('svg')?.getAttribute('class') || '').toBe(acpIconClass);
  });

  it('localizes ACP permission mode labels/descriptions in zh-CN and uses ellipsis truncation', () => {
    useNexStore.setState({
      locale: 'zh-CN',
      acpMode: '',
      activeSessionId: '',
      acpAgents: [
        makeAgyAgent({
          probe: {
            ...makeAgyAgent().probe!,
            modes: [
              { id: 'default', name: 'Default', description: 'Ask before edits' },
              { id: 'accept-edits', name: 'Accept edits', description: 'Auto accept edits' },
              { id: 'plan', name: 'Plan', description: 'Plan only' },
              {
                id: 'full-access',
                name: 'Full access (Turbo)',
                description: 'Auto-approve all tool permission requests without prompting (--dangerously-skip-permissions).',
              },
              { id: 'custom-mode', name: 'Custom Mode', description: 'Agent specific mode' },
            ],
            current_mode: 'full-access',
          },
        }),
      ],
    });

    render(<ConversationPane />);
    const acpBtn = screen.getByTestId('acp-mode-btn');
    expect(acpBtn).toHaveTextContent('完全访问 (Turbo)');
    expect(acpBtn.getAttribute('title')).toContain('完全访问 (Turbo)');

    const rollingInner = acpBtn.querySelector('.nex-label-roll');
    expect(rollingInner?.className).toContain('truncate');
    expect(rollingInner?.parentElement?.className).not.toContain('max-w-[92px]');

    fireEvent.click(acpBtn);
    expect(screen.getByTestId('acp-mode-option-default')).toHaveTextContent('默认');
    expect(screen.getByTestId('acp-mode-option-accept-edits')).toHaveTextContent('自动接受编辑');
    expect(screen.getByTestId('acp-mode-option-plan')).toHaveTextContent('计划模式');
    expect(screen.getByTestId('acp-mode-option-full-access')).toHaveTextContent('完全访问 (Turbo)');
    expect(screen.getByTestId('acp-mode-option-custom-mode')).toHaveTextContent('Custom Mode');
  });
});
