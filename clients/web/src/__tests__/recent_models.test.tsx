import { act, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useNexStore } from '../core/store';
import { ConversationPane } from '../features/ConversationPane';

function seedProvidersAndModels(opts?: { activeSessionId?: string; providerId?: string; modelId?: string }) {
  const activeSessionId = opts?.activeSessionId ?? '';
  const selectedProviderId = opts?.providerId ?? 'acp:agy';
  const selectedModelId = opts?.modelId ?? 'gemini-neon';

  useNexStore.setState({
    locale: 'zh-CN',
    mainView: 'workspace',
    activeSessionId,
    selectedRunnerId: 'run_mac',
    selectedWorkspacePath: '/Users/dev/app',
    selectedProviderId,
    selectedModelId,
    draftProviderId: selectedProviderId,
    draftModelId: selectedModelId,
    thinkingEffort: 'high',
    acpMode: '',
    hiddenModelKeys: {},
    runners: [
      {
        id: 'run_mac',
        name: 'MacBook',
        hostname: 'macbook.local',
        status: 'online',
        os: 'darwin',
        arch: 'arm64',
        shell: '/bin/zsh',
        version: '0.15.2',
        tags: [],
        capabilities: ['acp_v1'],
        synced_config_rev: 1,
        workspace_default: '/Users/dev/app',
        last_seen_at: Date.now(),
      },
    ],
    providers: [
      {
        id: 'mp',
        name: 'MP',
        driver: 'openai_chat',
        base_url: 'https://mp.example.com/v1',
        api_key: '',
        proxy_mode: 'direct',
        enabled: true,
      },
      {
        id: 'local',
        name: 'Local',
        driver: 'openai_chat',
        base_url: 'http://localhost:11434/v1',
        api_key: '',
        proxy_mode: 'direct',
        enabled: true,
      },
    ],
    models: [
      {
        id: 'deepseek-chat',
        provider_id: 'mp',
        display_name: 'DeepSeek',
        source: 'custom',
        context_window: 128000,
        max_output_tokens: 8192,
        supports_vision: false,
        supports_pdf: false,
        supports_tools: true,
        supports_reasoning: true,
        supports_caching: true,
        pricing: { input_per_1m: 0.27, output_per_1m: 1.1, cache_read_per_1m: 0.07, cache_write_per_1m: 0.27 },
      },
      {
        id: 'qwen-32b',
        provider_id: 'local',
        display_name: 'Qwen 32B',
        source: 'custom',
        context_window: 32000,
        max_output_tokens: 4096,
        supports_vision: false,
        supports_pdf: false,
        supports_tools: true,
        supports_reasoning: false,
        supports_caching: false,
        pricing: { input_per_1m: 0, output_per_1m: 0, cache_read_per_1m: 0, cache_write_per_1m: 0 },
      },
    ],
    acpAgents: [
      {
        runner_id: 'run_mac',
        agent_id: 'agy',
        name: 'Antigravity',
        enabled: true,
        tools: ['sessions', 'questions'],
        probe: {
          name: 'Antigravity',
          version: '1.0',
          protocol_version: 1,
          auth_methods: null,
          image: true,
          audio: false,
          http: false,
          load: false,
          resume: true,
          models: [
            { value: 'gemini-neon', name: 'Gemini Neon' },
            { value: 'gemini-carbon', name: 'Gemini Carbon' },
          ],
          efforts: [
            { value: 'low', name: 'Low' },
            { value: 'high', name: 'High' },
          ],
          modes: [{ id: 'default', name: 'Default' }],
          current_mode: 'default',
        },
      },
    ],
    sessions: activeSessionId
      ? [
          {
            id: activeSessionId,
            runner_id: 'run_mac',
            depth: 0,
            title: 'Active ACP Chat',
            workspace_path: '/Users/dev/app',
            agent_profile_slug: 'main',
            model_id: selectedModelId,
            provider_id: selectedProviderId,
            thinking_effort: 'high',
            permission_mode: 'interactive',
            status: 'idle',
            latest_context_tokens: 0,
            context_window_limit: 200000,
            created_at: Date.now(),
            updated_at: Date.now(),
            last_active_at: Date.now(),
          },
        ]
      : [],
    streams: activeSessionId
      ? {
          [activeSessionId]: {
            lastSeq: 1,
            running: false,
            items: [{ id: 'u1', seq: 1, role: 'user', text: 'Hi', thinking: '', toolCalls: [] }],
            latestTelemetry: null,
            turnTelemetries: [],
            uiBadges: {},
            pendingApproval: null,
            pendingUIPrompt: null,
            todos: [],
            goals: [],
          },
        }
      : {},
    recentModels: [
      { provider_id: 'acp:agy', model_id: 'gemini-neon', last_used_at: 3000 },
      { provider_id: 'mp', model_id: 'deepseek-chat', last_used_at: 2000 },
      { provider_id: 'local', model_id: 'qwen-32b', last_used_at: 1000 },
    ],
  });
}

describe('Recent Models quick switcher', () => {
  const fetchMock = vi.fn().mockResolvedValue({ ok: true, status: 200, json: async () => ({}) });

  beforeEach(() => {
    vi.stubGlobal('fetch', fetchMock);
    fetchMock.mockClear();
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('switches cross-provider (ACP <-> API) in 1 click from Recent section in draft mode and persists pin state', () => {
    seedProvidersAndModels({ activeSessionId: '', providerId: 'acp:agy', modelId: 'gemini-neon' });

    render(<ConversationPane />);

    fireEvent.click(screen.getByTestId('model-effort-btn'));
    expect(screen.getByTestId('composer-recent-models')).toBeTruthy();

    // Pin DeepSeek (MP) to the top of Recent.
    fireEvent.click(screen.getByTestId('recent-model-pin-mp::deepseek-chat'));
    const pinnedState = useNexStore.getState().recentModels;
    expect(pinnedState[0]).toMatchObject({ provider_id: 'mp', model_id: 'deepseek-chat', pinned: true });

    // One-click switch from Antigravity ACP to MP DeepSeek API in draft mode.
    fireEvent.click(screen.getByTestId('recent-model-option-mp::deepseek-chat'));
    expect(useNexStore.getState().selectedProviderId).toBe('mp');
    expect(useNexStore.getState().selectedModelId).toBe('deepseek-chat');

    // Alt+M quick-toggles back to the most recent other model (Antigravity Gemini Neon).
    act(() => {
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'µ', code: 'KeyM', altKey: true }));
    });
    expect(useNexStore.getState().selectedProviderId).toBe('acp:agy');
    expect(useNexStore.getState().selectedModelId).toBe('gemini-neon');
  });

  it('starts a new conversation pre-selected to a cross-runtime Recent model when clicked inside an active session', () => {
    seedProvidersAndModels({ activeSessionId: 'sess_acp_1', providerId: 'acp:agy', modelId: 'gemini-neon' });

    render(<ConversationPane />);

    fireEvent.click(screen.getByTestId('model-effort-btn'));
    // Cross-runtime entry displays the new-chat affordance icon.
    expect(screen.getByTestId('recent-model-new-chat-mp::deepseek-chat')).toBeTruthy();

    // Clicking it starts a fresh draft chat directly on MP / DeepSeek.
    fireEvent.click(screen.getByTestId('recent-model-option-mp::deepseek-chat'));
    const st = useNexStore.getState();
    expect(st.activeSessionId).toBe('');
    expect(st.selectedProviderId).toBe('mp');
    expect(st.selectedModelId).toBe('deepseek-chat');
  });

  it('switches same-runtime models in-place inside an active API session without starting a new session', () => {
    seedProvidersAndModels({ activeSessionId: 'sess_api_1', providerId: 'mp', modelId: 'deepseek-chat' });

    render(<ConversationPane />);

    fireEvent.click(screen.getByTestId('model-effort-btn'));
    expect(screen.queryByTestId('recent-model-new-chat-local::qwen-32b')).toBeNull();

    fireEvent.click(screen.getByTestId('recent-model-option-local::qwen-32b'));
    const st = useNexStore.getState();
    expect(st.activeSessionId).toBe('sess_api_1');
    expect(st.selectedProviderId).toBe('local');
    expect(st.selectedModelId).toBe('qwen-32b');
  });

  it('hides the Recent section when there is only a single unpinned model', () => {
    seedProvidersAndModels({ activeSessionId: '', providerId: 'acp:agy', modelId: 'gemini-neon' });
    useNexStore.setState({
      recentModels: [{ provider_id: 'acp:agy', model_id: 'gemini-neon', last_used_at: 3000 }],
    });

    render(<ConversationPane />);
    fireEvent.click(screen.getByTestId('model-effort-btn'));
    expect(screen.queryByTestId('composer-recent-models')).toBeNull();
  });
});
