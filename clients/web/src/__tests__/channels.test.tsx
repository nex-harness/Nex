import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { useNexStore } from '../core/store';
import { SettingsPage } from '../features/SettingsPage';

describe('IM Channels settings', () => {
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it('lists drivers, creates a bot instance, generates a bind code, and shows bound chats', async () => {
    const instances: Array<Record<string, unknown>> = [
      {
        id: 'ch_tg_1',
        plugin_id: 'nex-channel-telegram',
        driver_name: 'Telegram Channel',
        name: 'Personal Telegram Bot',
        enabled: true,
        config: { transport: 'http_poll' },
        has_secrets: { bot_token: true },
        policy: {
          allowed_runners: ['*'],
          max_permission_mode: 'interactive',
          reply_mode: 'streaming',
          allow_group_threads: false,
        },
        transports: ['http_poll', 'webhook'],
        capabilities: { edit_message: true, inline_buttons: true },
        binding_count: 1,
        live_status: 'polling',
        last_event_at: 0,
        created_at: 1,
        updated_at: 1,
      },
    ];
    let createdPayload: Record<string, unknown> | null = null;

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      const method = (init?.method || 'GET').toUpperCase();
      const okJson = (data: unknown, status = 200) =>
        new Response(JSON.stringify(data), { status, headers: { 'Content-Type': 'application/json' } });

      if (url.endsWith('/api/v1/channels/drivers')) {
        return okJson([
          {
            id: 'nex-channel-telegram',
            name: 'Telegram Channel',
            version: '0.1.0',
            description: 'Bidirectional Telegram bot driver',
            enabled: true,
            channel: {
              transports: ['http_poll', 'webhook'],
              multi_instance: true,
              capabilities: { edit_message: true, inline_buttons: true },
            },
            settings_schema: [
              { key: 'bot_token', label: 'Bot Token', type: 'password', required: true },
            ],
          },
        ]);
      }
      if (url.endsWith('/api/v1/channels') && method === 'GET') {
        return okJson(instances);
      }
      if (url.endsWith('/api/v1/channels') && method === 'POST') {
        createdPayload = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        const created = {
          id: 'ch_tg_2',
          plugin_id: createdPayload.plugin_id,
          driver_name: 'Telegram Channel',
          name: createdPayload.name,
          enabled: true,
          config: createdPayload.config || {},
          has_secrets: { bot_token: true },
          policy: createdPayload.policy || {},
          transports: ['http_poll', 'webhook'],
          binding_count: 0,
          live_status: 'polling',
          last_event_at: 0,
          created_at: 2,
          updated_at: 2,
        };
        instances.push(created);
        return okJson(created, 201);
      }
      if (url.includes('/api/v1/channels/ch_tg_1/bind-code') && method === 'POST') {
        return okJson({ instance_id: 'ch_tg_1', code: 'ABC123', expires_at: Date.now() + 120_000 });
      }
      if (url.includes('/api/v1/channels/ch_tg_1/bindings') && method === 'GET') {
        return okJson([
          {
            id: 'bind_1',
            instance_id: 'ch_tg_1',
            chat_key: 'dm:42',
            chat_type: 'private',
            chat_id: '42',
            provider_user_id: '42',
            display_name: 'alice',
            active_session_id: 'sess_1',
            created_at: 1,
            updated_at: 1,
          },
        ]);
      }
      return okJson([]);
    });

    const browseSpy = vi.fn().mockResolvedValue({
      current_path: '/repo/work',
      parent_path: '/repo',
      home_path: '/repo',
      entries: [],
    });

    useNexStore.setState({
      locale: 'en-US',
      mainView: 'settings',
      settingsSection: 'general',
      browseRunnerDirs: browseSpy,
      providers: [
        {
          id: 'openai',
          name: 'OpenAI',
          driver: 'openai_responses',
          base_url: 'https://api.openai.com/v1',
          api_key: 'sk-test',
          proxy_mode: 'direct',
          enabled: true,
        },
      ],
      models: [
        {
          id: 'gpt-5',
          provider_id: 'openai',
          display_name: 'GPT-5',
          source: 'manual',
          context_window: 200000,
          max_output_tokens: 16384,
          supports_vision: true,
          supports_pdf: false,
          supports_tools: true,
          supports_reasoning: true,
          supports_caching: true,
          pricing: {
            input_per_1m: 0,
            output_per_1m: 0,
            cache_read_per_1m: 0,
            cache_write_per_1m: 0,
          },
        },
      ],
      runners: [
        {
          id: 'runner-1',
          name: 'Local Mac',
          hostname: 'mac',
          os: 'darwin',
          arch: 'arm64',
          shell: 'zsh',
          version: '1.0.0',
          tags: [],
          status: 'online',
          last_seen_at: Date.now(),
          synced_config_rev: 1,
          workspace_default: '/repo',
        },
      ],
    });

    render(<SettingsPage />);

    // Click the IM Channels item in the Settings sidebar to exercise openSettings('channels') & VALID_SETTINGS_SECTIONS.
    fireEvent.click(screen.getByText('IM Channels'));

    await waitFor(() => {
      expect(useNexStore.getState().settingsSection).toBe('channels');
      expect(screen.getByTestId('settings-channels-section')).toBeTruthy();
      expect(screen.getByText('Personal Telegram Bot')).toBeTruthy();
    });

    // Generate bind code
    fireEvent.click(screen.getByText('Bind Code'));
    await waitFor(() => {
      expect(screen.getByText(/\/bind ABC123/)).toBeTruthy();
    });

    // Expand bound chats
    fireEvent.click(screen.getByText('Bound Chats (1)'));
    await waitFor(() => {
      expect(screen.getByText(/alice/)).toBeTruthy();
    });

    // Open Add Bot modal & create a second bot from the same Telegram driver with default workspace (via DirectoryBrowserModal), model, and thinking effort
    fireEvent.click(screen.getByTestId('channels-add-bot-btn'));
    const nameInput = screen.getByPlaceholderText('e.g. Personal Dev Bot');
    fireEvent.change(nameInput, { target: { value: 'Work Telegram Bot' } });
    fireEvent.click(screen.getByTestId('channels-choose-workspace-btn'));
    await waitFor(() => {
      expect(screen.getByTestId('directory-browser-modal')).toBeTruthy();
      expect(browseSpy).toHaveBeenCalled();
    });
    fireEvent.click(screen.getByTestId('dir-browser-confirm'));
    await waitFor(() => {
      expect(screen.getByTestId('channels-default-workspace-value').textContent).toBe('/repo/work');
    });
    fireEvent.change(screen.getByTestId('channels-default-provider-select'), { target: { value: 'openai' } });
    fireEvent.change(screen.getByTestId('channels-default-thinking-select'), { target: { value: 'high' } });
    fireEvent.click(screen.getByText('Save Bot'));

    await waitFor(() => {
      expect(createdPayload).not.toBeNull();
      expect(createdPayload?.name).toBe('Work Telegram Bot');
      const policy = createdPayload?.policy as Record<string, unknown>;
      expect(policy?.default_runner_id).toBe('runner-1');
      expect(policy?.default_workspace_path).toBe('/repo/work');
      expect(policy?.default_provider_id).toBe('openai');
      expect(policy?.default_model_id).toBe('gpt-5');
      expect(policy?.default_thinking_effort).toBe('high');
      expect(screen.getByText('Work Telegram Bot')).toBeTruthy();
    });
  });
});
