import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useNexStore } from '../core/store';
import { ConversationPane } from '../features/ConversationPane';
import { AgentsSettingsSection } from '../features/SettingsCapabilities';

function seedTitleTestStore() {
  useNexStore.setState({
    locale: 'zh-CN',
    mainView: 'workspace',
    activeSessionId: 'sess_title_1',
    selectedRunnerId: 'run_1',
    selectedProviderId: 'acp:agy',
    selectedModelId: 'gemini-neon',
    runners: [
      {
        id: 'run_1',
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
        workspace_default: '/tmp/ws',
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
        id: 'qwen-7b',
        provider_id: 'local',
        display_name: 'Qwen 7B',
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
    sessions: [
      {
        id: 'sess_title_1',
        runner_id: 'run_1',
        depth: 0,
        title: '原始截断的长对话标题',
        workspace_path: '/tmp/ws',
        agent_profile_slug: 'main',
        model_id: 'gemini-neon',
        provider_id: 'acp:agy',
        thinking_effort: 'high',
        permission_mode: 'interactive',
        status: 'idle',
        latest_context_tokens: 0,
        context_window_limit: 200000,
        created_at: Date.now(),
        updated_at: Date.now(),
        last_active_at: Date.now(),
      },
    ],
    streams: {
      sess_title_1: {
        lastSeq: 2,
        running: false,
        items: [
          { id: 'u1', seq: 1, role: 'user', text: '帮我优化 Plan 审批 UI', thinking: '', toolCalls: [] },
          { id: 'a2', seq: 2, role: 'assistant', text: '已完成 Plan 审批底部卡片重构。', thinking: '', toolCalls: [] },
        ],
        latestTelemetry: null,
        turnTelemetries: [],
        uiBadges: {},
        pendingApproval: null,
        pendingUIPrompt: null,
        todos: [],
        goals: [],
      },
    },
    preferences: {
      ...useNexStore.getState().preferences,
      title_auto_rename: true,
      title_provider_id: '',
      title_model_id: '',
    },
    aiRenamingSessionIds: {},
  });
}

describe('AI Session Title (manual menu + dedicated Settings)', () => {
  const fetchMock = vi.fn();

  beforeEach(() => {
    fetchMock.mockReset();
    vi.stubGlobal('fetch', fetchMock);
    seedTitleTestStore();
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('triggers manual AI rename from the conversation header ... menu and updates session title', async () => {
    fetchMock.mockResolvedValueOnce({
      ok: true,
      status: 200,
      json: async () => ({
        session_id: 'sess_title_1',
        title: 'Plan 审批卡片优化',
        provider_id: 'mp',
        model_id: 'deepseek-chat',
      }),
    });

    render(<ConversationPane />);

    // Open the ... session menu next to the conversation title.
    fireEvent.click(screen.getByTestId('session-menu-btn'));
    const aiRenameBtn = screen.getByTestId('ai-rename-session-btn');
    expect(aiRenameBtn.textContent).toContain('AI 重命名');

    await act(async () => {
      fireEvent.click(aiRenameBtn);
    });

    await waitFor(() => {
      expect(useNexStore.getState().sessions[0].title).toBe('Plan 审批卡片优化');
    });

    expect(fetchMock).toHaveBeenCalledWith(
      expect.stringContaining('/api/v1/sessions/sess_title_1/ai-rename'),
      expect.objectContaining({ method: 'POST' }),
    );
  });

  it('configures auto-rename toggle and dedicated title model separately in Settings', async () => {
    const putBodies: Array<Record<string, unknown>> = [];
    fetchMock.mockImplementation(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes('/api/v1/preferences') && init?.method === 'PUT' && typeof init.body === 'string') {
        const parsed = JSON.parse(init.body) as Record<string, unknown>;
        putBodies.push(parsed);
        return { ok: true, status: 200, json: async () => parsed };
      }
      return { ok: true, status: 200, json: async () => ({}) };
    });

    const origRefresh = useNexStore.getState().refreshInitialData;
    useNexStore.setState({ refreshInitialData: vi.fn().mockResolvedValue(undefined) });

    try {
      render(<AgentsSettingsSection onFlash={vi.fn()} />);

      expect(screen.getByTestId('settings-session-title-section')).toBeTruthy();

      // Toggle auto-rename off.
      const toggle = screen.getByTestId('settings-title-auto-rename-toggle');
      await act(async () => {
        fireEvent.click(toggle);
      });
      expect(useNexStore.getState().preferences.title_auto_rename).toBe(false);
      expect(putBodies[putBodies.length - 1].title_auto_rename).toBe(false);

      // Select dedicated title model (MP / DeepSeek).
      const modelSelect = screen.getByTestId('settings-title-model-select') as HTMLSelectElement;
      await act(async () => {
        fireEvent.change(modelSelect, { target: { value: 'mp::deepseek-chat' } });
      });
      expect(useNexStore.getState().preferences.title_provider_id).toBe('mp');
      expect(useNexStore.getState().preferences.title_model_id).toBe('deepseek-chat');
      expect(putBodies[putBodies.length - 1]).toMatchObject({
        title_provider_id: 'mp',
        title_model_id: 'deepseek-chat',
      });
    } finally {
      useNexStore.setState({ refreshInitialData: origRefresh });
    }
  });
});
