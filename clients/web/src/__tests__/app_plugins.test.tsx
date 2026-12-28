import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { applySessionEvent, applySessionEvents, emptyStreamState } from '@nex/shared/core/reducer';
import { App } from '../App';
import { readPersistedViewState, useNexStore } from '../core/store';
import { AppPluginRecord } from '../core/types';
import { ProjectSidebar } from '../features/ProjectSidebar';
import { ClassifierSettingsCard, ImageGenerationSettingsCard } from '../features/SettingsMultimodal';
import { SettingsPage } from '../features/SettingsPage';

function makeRunner(id: string, name: string) {
  return {
    id,
    name,
    hostname: `${id}.local`,
    os: 'linux',
    arch: 'amd64',
    shell: '/bin/bash',
    version: '0.9.1',
    tags: [],
    synced_config_rev: 0,
    status: 'online' as const,
    last_seen_at: Date.now(),
    workspace_default: `/tmp/${id}`,
    created_at: Date.now(),
  };
}

const NOTES_PLUGIN: AppPluginRecord = {
  id: 'notes',
  name: 'Notes',
  version: '0.1.0',
  description: 'Markdown Notes',
  icon: 'book-open',
  runtime: 'js',
  source_kind: 'dir',
  install_dir: '/tmp/nex-plugins/plugins/notes',
  enabled: true,
  config: {},
  has_secrets: {},
  last_run_at: 0,
  created_at: 1,
  updated_at: 1,
  manifest: {
    id: 'notes',
    name: 'Notes',
    version: '0.1.0',
    icon: 'book-open',
    runtime: 'js',
    ui: {
      entry: 'ui/index.html',
      slots: ['rail', 'workbench_tab'],
      title: 'Notes',
      description: 'Markdown Notes',
    },
    permissions: ['fs:scope:notes', 'capabilities:sync.provider', 'chat.insert'],
  },
};

const TELEGRAM_PLUGIN: AppPluginRecord = {
  id: 'telegram-notify',
  name: 'Telegram Bot',
  version: '0.1.0',
  description: 'Telegram Channel',
  runtime: 'js',
  source_kind: 'archive',
  install_dir: '/tmp/data/app_plugins/telegram-notify',
  enabled: true,
  config: { chat_id: '' },
  has_secrets: {},
  last_run_at: 0,
  created_at: 2,
  updated_at: 2,
  manifest: {
    id: 'telegram-notify',
    name: 'Telegram Bot',
    version: '0.1.0',
    runtime: 'js',
    backend: 'backend.js',
    provides: ['notify.channel'],
    permissions: ['http:*', 'secrets'],
    settings_schema: [
      { key: 'bot_token', label: 'Bot Token', type: 'password', required: true },
      { key: 'chat_id', label: 'Chat ID', type: 'text', required: true },
    ],
    actions: [{ id: 'test', label: 'Send Test Message' }],
  },
};

describe('Option A Rail, Adaptive Runner Filter & External App Plugin Host', () => {
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    useNexStore.setState({
      mainView: 'workspace',
      activePluginId: '',
      settingsSection: 'general',
      appPlugins: [],
      runners: [],
      sessions: [],
      sidebarVisible: true,
    });
  });

  it('dynamically renders UI plugin rail button and hosts sandboxed PluginHostFrame', async () => {
    useNexStore.setState({
      serverConnectRequired: false,
      authEnabled: false,
      authenticated: true,
      mainView: 'workspace',
      bootstrap: async () => {},
      runners: [makeRunner('r1', 'Local'), makeRunner('r2', 'Cloud')],
      appPlugins: [NOTES_PLUGIN],
    });

    render(<App />);
    expect(screen.getByTestId('rail-mode-chat')).toBeTruthy();
    expect(screen.getByTestId('rail-active-indicator')).toBeTruthy();
    expect(screen.getByTestId('workspace-stage').getAttribute('data-active')).toBe('true');
    const notesBtn = screen.getByTestId('rail-plugin-notes');
    expect(notesBtn).toBeTruthy();

    fireEvent.click(notesBtn);
    await waitFor(() => {
      const frame = screen.getByTestId('plugin-host-frame') as HTMLIFrameElement;
      expect(frame).toBeTruthy();
      expect(frame.getAttribute('src')).toContain('/api/v1/app-plugins/notes/assets/ui/index.html');
      expect(frame.getAttribute('src')).toContain('theme=');
      expect(screen.getByTestId('plugin-stage-notes').getAttribute('data-active')).toBe('true');
      expect(screen.getByTestId('workspace-stage').getAttribute('data-active')).toBe('false');
      expect(screen.getByTestId('sidebar-panel').getAttribute('data-rail-only')).toBe('true');
      expect(window.location.search).toContain('view=plugin');
      expect(window.location.search).toContain('plugin=notes');
      expect(readPersistedViewState()).toMatchObject({ mainView: 'plugin', activePluginId: 'notes' });
    });

    const original = screen.getByTestId('plugin-host-frame');
    fireEvent.click(screen.getByTestId('sidebar-settings-btn'));
    expect(screen.getByTestId('settings-page')).toBeTruthy();
    expect(screen.getByTestId('plugin-host-frame-bg-notes')).toBe(original);
    fireEvent.click(screen.getByTestId('settings-back-btn'));
    fireEvent.click(screen.getByTestId('rail-plugin-notes'));
    expect(screen.getByTestId('plugin-host-frame')).toBe(original);

    fireEvent.click(screen.getByTestId('rail-mode-chat'));
    await waitFor(() => {
      expect(screen.getByTestId('project-sidebar')).toBeTruthy();
      expect(screen.getByTestId('workspace-stage').getAttribute('data-active')).toBe('true');
      expect(screen.getByTestId('plugin-stage-notes').getAttribute('data-active')).toBe('false');
      expect(screen.getByTestId('sidebar-panel').getAttribute('data-rail-only')).toBe('false');
      expect(window.location.search).not.toContain('view=plugin');
      expect(window.location.search).not.toContain('plugin=notes');
    });
  });

  it('renders adaptive Runner filter (<=3 flat vs >3 pinned + More popover)', async () => {
    const putBodies: string[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes('/api/v1/preferences') && (init?.method || '').toUpperCase() === 'PUT') {
        putBodies.push(String(init?.body || ''));
      }
      return new Response(JSON.stringify({ ok: true }), { status: 200, headers: { 'Content-Type': 'application/json' } });
    });

    useNexStore.setState({
      runners: [makeRunner('r1', 'Alpha'), makeRunner('r2', 'Beta'), makeRunner('r3', 'Gamma')],
      preferences: { ...useNexStore.getState().preferences, pinned_runner_ids: [] },
    });
    const { rerender } = render(<ProjectSidebar />);
    expect(screen.getByTestId('sidebar-runner-pill-r1')).toBeTruthy();
    expect(screen.getByTestId('sidebar-runner-pill-r2')).toBeTruthy();
    expect(screen.getByTestId('sidebar-runner-pill-r3')).toBeTruthy();
    expect(screen.queryByTestId('sidebar-runner-more-btn')).toBeNull();

    useNexStore.setState({
      runners: [
        makeRunner('r1', 'Alpha'),
        makeRunner('r2', 'Beta'),
        makeRunner('r3', 'Gamma'),
        makeRunner('r4', 'Delta'),
      ],
    });
    rerender(<ProjectSidebar />);
    expect(screen.getByTestId('sidebar-runner-more-btn')).toBeTruthy();
    expect(screen.queryByTestId('sidebar-runner-pill-r1')).toBeNull();
    expect(screen.queryByTestId('sidebar-runner-pill-r4')).toBeNull();

    // Verify order: Active -> All -> Pinned -> Selected (non-pinned) -> More
    fireEvent.click(screen.getByTestId('sidebar-runner-more-btn'));
    expect(screen.getByTestId('sidebar-runner-more-popover')).toBeTruthy();

    fireEvent.change(screen.getByTestId('sidebar-runner-search'), { target: { value: 'Delta' } });
    fireEvent.click(screen.getByTestId('sidebar-runner-pin-r4'));

    await waitFor(() => {
      expect(useNexStore.getState().preferences.pinned_runner_ids).toContain('r4');
      expect(putBodies.some((b) => b.includes('"r4"'))).toBe(true);
    });

    // Select an unpinned runner (Alpha) from More popover
    fireEvent.change(screen.getByTestId('sidebar-runner-search'), { target: { value: 'Alpha' } });
    fireEvent.click(screen.getByText('Alpha'));

    await waitFor(() => {
      const filterBar = screen.getByTestId('sidebar-runner-filter');
      const ids = Array.from(filterBar.querySelectorAll(':scope > button')).map((el) =>
        el.getAttribute('data-testid'),
      );
      expect(ids).toEqual([
        'sidebar-runner-pill-active',
        'sidebar-runner-pill-all',
        'sidebar-runner-pill-r4',
        'sidebar-runner-pill-r1',
        'sidebar-runner-more-btn',
      ]);
    });
  });

  it('mounts local plugin directory, renders settings_schema form, saves config, and invokes actions', async () => {
    let installedPlugins: AppPluginRecord[] = [];
    const putPayloads: string[] = [];
    const invokeCalls: string[] = [];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      const method = (init?.method || 'GET').toUpperCase();
      const okJson = (d: unknown, status = 200) =>
        new Response(JSON.stringify(d), { status, headers: { 'Content-Type': 'application/json' } });

      if (url.endsWith('/api/v1/app-plugins') && method === 'GET') {
        return okJson(installedPlugins);
      }
      if (url.includes('/api/v1/app-plugins/install-dir') && method === 'POST') {
        installedPlugins = [TELEGRAM_PLUGIN];
        return okJson(TELEGRAM_PLUGIN, 201);
      }
      if (url.includes('/api/v1/app-plugins/telegram-notify/invoke') && method === 'POST') {
        invokeCalls.push(String(init?.body || ''));
        return okJson({ ok: true, result: { ok: true } });
      }
      if (url.includes('/api/v1/app-plugins/telegram-notify') && method === 'PUT') {
        putPayloads.push(String(init?.body || ''));
        return okJson({ ...TELEGRAM_PLUGIN, has_secrets: { bot_token: true }, config: { chat_id: '-100888' } });
      }
      return okJson([]);
    });

    useNexStore.setState({ mainView: 'settings', settingsSection: 'plugins', appPlugins: [] });
    render(<SettingsPage />);

    await waitFor(() => {
      expect(screen.getByTestId('settings-app-plugins')).toBeTruthy();
    });

    fireEvent.change(screen.getByTestId('app-plugins-install-dir-input'), {
      target: { value: '/tmp/nex-plugins/plugins/telegram-notify' },
    });
    fireEvent.click(screen.getByTestId('app-plugins-mount-btn'));

    await waitFor(() => {
      expect(screen.getByTestId('app-plugin-card-telegram-notify')).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId('app-plugin-settings-telegram-notify'));
    expect(screen.getByTestId('app-plugin-settings-modal')).toBeTruthy();

    fireEvent.change(screen.getByTestId('app-plugin-field-telegram-notify-bot_token'), {
      target: { value: 'tg-tok-123' },
    });
    fireEvent.change(screen.getByTestId('app-plugin-field-telegram-notify-chat_id'), {
      target: { value: '-100888' },
    });
    fireEvent.click(screen.getByTestId('app-plugin-action-telegram-notify-test'));

    await waitFor(() => {
      expect(putPayloads.some((p) => p.includes('tg-tok-123') && p.includes('-100888'))).toBe(true);
      expect(invokeCalls.some((c) => c.includes('"test"'))).toBe(true);
      expect(screen.getByTestId('app-plugin-feedback-telegram-notify')).toBeTruthy();
    });
  });

  it('defaults sidebar width to 280px and persists user resize across reloads', () => {
    const backing = new Map<string, string>();
    const fakeStorage = {
      getItem: (k: string) => (backing.has(k) ? backing.get(k)! : null),
      setItem: (k: string, v: string) => {
        backing.set(k, String(v));
      },
      removeItem: (k: string) => {
        backing.delete(k);
      },
    };
    const origDesc = Object.getOwnPropertyDescriptor(window, 'localStorage');
    Object.defineProperty(window, 'localStorage', { configurable: true, value: fakeStorage });
    try {
      vi.spyOn(useNexStore.getState(), 'bootstrap').mockResolvedValue();
      useNexStore.setState({
        serverConnectRequired: false,
        authEnabled: false,
        authenticated: true,
        sidebarVisible: true,
        mainView: 'workspace',
      });

      const { unmount } = render(<App />);
      const panel = screen.getByTestId('sidebar-panel') as HTMLDivElement;
      expect(panel.style.width).toBe('308px');

      const handle = screen.getByRole('separator', { name: 'Resize sidebar' });
      const mkPtr = (type: string, clientX: number) => {
        const ev = new MouseEvent(type, { bubbles: true, cancelable: true, clientX });
        return ev;
      };
      fireEvent(handle, mkPtr('pointerdown', 308));
      fireEvent(window, mkPtr('pointermove', 363));
      fireEvent(window, mkPtr('pointerup', 363));

      expect(panel.style.width).toBe('363px');
      expect(backing.get('nex.sidebar.width.v1')).toBe('363');

      unmount();
      render(<App />);
      expect((screen.getByTestId('sidebar-panel') as HTMLDivElement).style.width).toBe('363px');
    } finally {
      if (origDesc) {
        Object.defineProperty(window, 'localStorage', origDesc);
      }
    }
  });

  it('renders background command and subagent completion notices as compact collapsible dividers instead of user bubbles', () => {
    const sid = 'sess_bg_notice_ui';
    const cmdText = '[Background command bg_123 completed (exit_code=0)]\nCommand: go test ./...\nOutput:\nok pkg/store';
    const subText = '[Background subagent sub_abc completed]\nFound 3 matching files.';

    const single = applySessionEvent(emptyStreamState(), 'run_mac', {
      session_id: sid,
      seq: 1,
      turn_idx: 1,
      event_type: 'message_end',
      payload: { message: { role: 'user', content: [{ type: 'text', text: cmdText }] } },
    });
    expect(single.items).toHaveLength(1);
    expect(single.items[0].role).toBe('background');
    expect(single.items[0].backgroundNotice).toEqual({
      kind: 'command',
      taskId: 'bg_123',
      status: 'completed',
      exitCode: 0,
      command: 'go test ./...',
      output: 'ok pkg/store',
    });

    const batched = applySessionEvents(single, 'run_mac', [
      {
        session_id: sid,
        seq: 2,
        turn_idx: 2,
        event_type: 'message_end',
        payload: { message: { role: 'user', content: [{ type: 'text', text: subText }] } },
      },
    ]);
    expect(batched.items).toHaveLength(2);
    expect(batched.items[1].role).toBe('background');
    expect(batched.items[1].backgroundNotice).toEqual({
      kind: 'subagent',
      taskId: 'sub_abc',
      status: 'completed',
      output: 'Found 3 matching files.',
    });
    expect(batched.items.some((it) => it.role === 'user')).toBe(false);

    vi.spyOn(useNexStore.getState(), 'bootstrap').mockResolvedValue();
    useNexStore.setState({
      serverConnectRequired: false,
      authEnabled: false,
      authenticated: true,
      locale: 'zh-CN',
      mainView: 'workspace',
      activeSessionId: sid,
      selectedRunnerId: 'run_mac',
      sessions: [
        {
          id: sid,
          runner_id: 'run_mac',
          title: 'BG Test',
          workspace_path: '/tmp/ws',
          status: 'idle',
          created_at: 1000,
          updated_at: 2000,
        } as never,
      ],
      streams: { [sid]: batched },
    });

    render(<App />);
    const dividers = screen.getAllByTestId('background-notice-divider');
    expect(dividers).toHaveLength(2);
    expect(screen.queryByTestId('background-notice-details')).toBeNull();

    const toggles = screen.getAllByTestId('background-notice-toggle');
    fireEvent.click(toggles[0]);
    expect(screen.getByTestId('background-notice-details').textContent).toContain('ok pkg/store');
  });

  it('supports drag-reordering chat providers and models with preference persistence', async () => {
    const putPayloads: Array<Record<string, unknown>> = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/api/v1/preferences') && init?.method === 'PUT') {
        putPayloads.push(JSON.parse(String(init.body || '{}')) as Record<string, unknown>);
        return new Response(String(init.body || '{}'), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('[]', { status: 200, headers: { 'Content-Type': 'application/json' } });
    });

    useNexStore.setState({
      locale: 'zh-CN',
      settingsSection: 'providers',
      providerOrder: [],
      modelOrder: {},
      providers: [
        {
          id: 'p_alpha',
          name: 'Alpha',
          driver: 'openai_responses',
          base_url: 'https://a.test/v1',
          api_key: '',
          proxy_mode: 'direct',
          enabled: true,
        },
        {
          id: 'p_beta',
          name: 'Beta',
          driver: 'openai_responses',
          base_url: 'https://b.test/v1',
          api_key: '',
          proxy_mode: 'direct',
          enabled: true,
        },
      ],
      models: [
        {
          id: 'm1',
          provider_id: 'p_alpha',
          display_name: 'Model One',
          source: 'custom',
          context_window: 128000,
          max_output_tokens: 8192,
          supports_vision: true,
          supports_pdf: false,
          supports_tools: true,
          supports_reasoning: false,
          supports_caching: false,
          pricing: { input_per_1m: 1, output_per_1m: 2, cache_read_per_1m: 0, cache_write_per_1m: 0 },
        },
        {
          id: 'm2',
          provider_id: 'p_alpha',
          display_name: 'Model Two',
          source: 'custom',
          context_window: 128000,
          max_output_tokens: 8192,
          supports_vision: true,
          supports_pdf: false,
          supports_tools: true,
          supports_reasoning: false,
          supports_caching: false,
          pricing: { input_per_1m: 1, output_per_1m: 2, cache_read_per_1m: 0, cache_write_per_1m: 0 },
        },
      ],
    });

    render(<SettingsPage />);

    // Drag Beta provider onto Alpha provider
    const alphaProv = screen.getByTestId('settings-provider-item-p_alpha');
    const betaProv = screen.getByTestId('settings-provider-item-p_beta');
    fireEvent.dragStart(betaProv, { dataTransfer: { effectAllowed: 'move', setData: () => {}, getData: () => 'p_beta' } });
    fireEvent.dragOver(alphaProv, { dataTransfer: { dropEffect: 'move' } });
    fireEvent.drop(alphaProv, { dataTransfer: { getData: () => 'p_beta' } });

    await waitFor(() => {
      expect(useNexStore.getState().providerOrder).toEqual(['p_beta', 'p_alpha']);
      expect(putPayloads.some((p) => JSON.stringify(p.provider_order) === JSON.stringify(['p_beta', 'p_alpha']))).toBe(
        true,
      );
    });

    // Drag m2 onto m1 under p_alpha
    const m1Row = screen.getByTestId('settings-model-item-m1');
    const m2Row = screen.getByTestId('settings-model-item-m2');
    fireEvent.dragStart(m2Row, { dataTransfer: { effectAllowed: 'move', setData: () => {}, getData: () => 'm2' } });
    fireEvent.dragOver(m1Row, { dataTransfer: { dropEffect: 'move' } });
    fireEvent.drop(m1Row, { dataTransfer: { getData: () => 'm2' } });

    await waitFor(() => {
      expect(useNexStore.getState().modelOrder.p_alpha).toEqual(['m2', 'm1']);
      expect(
        putPayloads.some(
          (p) => JSON.stringify((p.model_order as Record<string, string[]> | undefined)?.p_alpha) === JSON.stringify(['m2', 'm1']),
        ),
      ).toBe(true);
    });
  });

  it('supports renaming, drag-reordering, and clearing previous test result on re-test for image and classifier models', async () => {
    let resolveSecondTest: ((r: Response) => void) | null = null;
    let testCalls = 0;
    const putPayloads: Array<Record<string, unknown>> = [];

    vi.spyOn(globalThis, 'fetch').mockImplementation((input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/api/v1/image/test') && init?.method === 'POST') {
        testCalls += 1;
        if (testCalls === 1) {
          return Promise.resolve(
            new Response(JSON.stringify({ ok: false, error: 'HTTP 400 first error' }), {
              status: 200,
              headers: { 'Content-Type': 'application/json' },
            }),
          );
        }
        return new Promise<Response>((resolve) => {
          resolveSecondTest = resolve;
        });
      }
      if (url.includes('/api/v1/preferences') && init?.method === 'PUT') {
        putPayloads.push(JSON.parse(String(init.body || '{}')) as Record<string, unknown>);
        return Promise.resolve(
          new Response(String(init.body || '{}'), {
            status: 200,
            headers: { 'Content-Type': 'application/json' },
          }),
        );
      }
      return Promise.resolve(new Response('[]', { status: 200, headers: { 'Content-Type': 'application/json' } }));
    });
    vi.spyOn(useNexStore.getState(), 'refreshInitialData').mockResolvedValue();

    useNexStore.setState({
      locale: 'zh-CN',
      preferences: {
        ...useNexStore.getState().preferences,
        image_providers: [
          {
            id: 'img_p1',
            name: 'MP',
            driver: 'openai_images',
            base_url: 'https://img.test/v1',
            api_key: 'sk-test',
            models: ['grok-imagine-image-2.0', 'codex/gpt-image-2'],
          },
          {
            id: 'img_p2',
            name: 'Backup',
            driver: 'openai_images',
            base_url: 'https://img2.test/v1',
            api_key: 'sk-test-2',
            models: ['gpt-image-1'],
          },
        ],
        active_image_provider_id: 'img_p1',
        active_image_model_id: 'grok-imagine-image-2.0',
        classifier_providers: [
          {
            id: 'cls_p1',
            name: 'SystemOne',
            driver: 'typesafe_system_one',
            base_url: 'https://api.typesafe.ai/v1',
            api_key: 'ts-test',
            models: ['jev-latest'],
          },
        ],
        active_classifier_provider_id: 'cls_p1',
        active_classifier_model_id: 'jev-latest',
      },
    });

    const onFlash = vi.fn();
    render(
      <div>
        <ImageGenerationSettingsCard onFlash={onFlash} />
        <ClassifierSettingsCard onFlash={onFlash} />
      </div>,
    );

    // 1. First image test fails and shows error
    fireEvent.click(screen.getByTestId('multimodal-image-test-btn-codex/gpt-image-2'));
    await waitFor(() => {
      expect(screen.getByTestId('multimodal-image-test-result-codex/gpt-image-2').textContent).toContain(
        'HTTP 400 first error',
      );
    });

    // 2. Clicking test again clears old test result immediately while request is in-flight
    fireEvent.click(screen.getByTestId('multimodal-image-test-btn-codex/gpt-image-2'));
    expect(screen.queryByTestId('multimodal-image-test-result-codex/gpt-image-2')).toBeNull();

    // Resolve second test with success
    resolveSecondTest!(
      new Response(JSON.stringify({ ok: true, latency_ms: 123 }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    );
    await waitFor(() => {
      expect(screen.getByTestId('multimodal-image-test-result-codex/gpt-image-2').textContent).toContain('123ms');
    });

    // 3. Rename image model (and active model id updates if active)
    fireEvent.click(screen.getByTestId('multimodal-image-rename-btn-grok-imagine-image-2.0'));
    const imgRenameInput = screen.getByTestId('multimodal-image-rename-input') as HTMLInputElement;
    fireEvent.change(imgRenameInput, { target: { value: 'grok-imagine-image-2.5' } });
    fireEvent.click(screen.getByTestId('multimodal-image-rename-save'));

    await waitFor(() => {
      expect(screen.getByTestId('multimodal-image-model-grok-imagine-image-2.5')).toBeTruthy();
      expect(
        putPayloads.some(
          (p) =>
            p.active_image_model_id === 'grok-imagine-image-2.5' &&
            Array.isArray(p.image_providers) &&
            (p.image_providers as Array<{ models: string[] }>)[0].models[0] === 'grok-imagine-image-2.5',
        ),
      ).toBe(true);
    });

    // 4. Rename classifier (System One) model
    fireEvent.click(screen.getByTestId('multimodal-classifier-rename-btn-jev-latest'));
    const clsRenameInput = screen.getByTestId('multimodal-classifier-rename-input') as HTMLInputElement;
    fireEvent.change(clsRenameInput, { target: { value: 'typesafe/jev-1.15' } });
    fireEvent.keyDown(clsRenameInput, { key: 'Enter' });

    await waitFor(() => {
      expect(screen.getByTestId('multimodal-classifier-model-typesafe/jev-1.15')).toBeTruthy();
      expect(putPayloads.some((p) => p.active_classifier_model_id === 'typesafe/jev-1.15')).toBe(true);
    });

    // 5. Drag-reorder image providers and models
    const p1 = screen.getByTestId('multimodal-image-provider-img_p1');
    const p2 = screen.getByTestId('multimodal-image-provider-img_p2');
    fireEvent.dragStart(p2, { dataTransfer: { effectAllowed: 'move', setData: () => {}, getData: () => 'img_p2' } });
    fireEvent.dragOver(p1, { dataTransfer: { dropEffect: 'move' } });
    fireEvent.drop(p1, { dataTransfer: { getData: () => 'img_p2' } });

    await waitFor(() => {
      const last = putPayloads[putPayloads.length - 1];
      const ids = ((last.image_providers as Array<{ id: string }>) || []).map((x) => x.id);
      expect(ids).toEqual(['img_p2', 'img_p1']);
    });
  });

  it('exposes enabled ACP agents as virtual image models with toggle, test, and set-default', async () => {
    const putPayloads: Array<Record<string, unknown>> = [];
    const testPayloads: Array<Record<string, unknown>> = [];

    vi.spyOn(globalThis, 'fetch').mockImplementation((input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes('/api/v1/image/test')) {
        testPayloads.push(JSON.parse(String(init?.body || '{}')) as Record<string, unknown>);
        return Promise.resolve(
          new Response(JSON.stringify({ ok: true, latency_ms: 456, images: 1, model: 'acp:agy' }), {
            status: 200,
            headers: { 'Content-Type': 'application/json' },
          }),
        );
      }
      if (url.includes('/api/v1/preferences') && init?.method === 'PUT') {
        putPayloads.push(JSON.parse(String(init.body || '{}')) as Record<string, unknown>);
        return Promise.resolve(
          new Response(String(init.body || '{}'), {
            status: 200,
            headers: { 'Content-Type': 'application/json' },
          }),
        );
      }
      return Promise.resolve(new Response('[]', { status: 200, headers: { 'Content-Type': 'application/json' } }));
    });
    vi.spyOn(useNexStore.getState(), 'refreshInitialData').mockResolvedValue();

    useNexStore.setState({
      locale: 'zh-CN',
      selectedRunnerId: 'run_m4',
      runners: [
        { id: 'run_m4', name: 'Mac M4', status: 'online', os: 'darwin', arch: 'arm64' } as never,
      ],
      acpAgents: [
        { runner_id: 'run_m4', agent_id: 'agy', enabled: true, tools: [] },
        { runner_id: 'run_m4', agent_id: 'grok', enabled: true, tools: [] },
        { runner_id: 'run_m4', agent_id: 'claude', enabled: true, tools: [] },
      ],
      preferences: {
        ...useNexStore.getState().preferences,
        image_providers: [
          {
            id: 'img_p1',
            name: 'OpenRouter',
            driver: 'openrouter_images',
            base_url: 'https://openrouter.ai/api/v1',
            api_key: 'sk-test',
            models: ['google/gemini-2.5-flash-image'],
          },
        ],
        active_image_provider_id: 'img_p1',
        active_image_model_id: 'google/gemini-2.5-flash-image',
        image_acp_agents: undefined,
      },
    });

    const onFlash = vi.fn();
    render(<ImageGenerationSettingsCard onFlash={onFlash} />);

    // Renders virtual model IDs for enabled ACP agents
    expect(screen.getByTestId('multimodal-image-acp-agy').textContent).toContain('acp:agy');
    expect(screen.getByTestId('multimodal-image-acp-grok').textContent).toContain('acp:grok');
    expect(screen.getByTestId('multimodal-image-acp-claude').textContent).toContain('acp:claude');

    // claude defaults to OFF so its set-default button is disabled
    expect((screen.getByTestId('multimodal-image-acp-default-btn-claude') as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByTestId('multimodal-image-acp-default-btn-agy') as HTMLButtonElement).disabled).toBe(false);

    // Clicking Set Default on agy persists active_image_provider_id & active_image_model_id = 'acp:agy'
    fireEvent.click(screen.getByTestId('multimodal-image-acp-default-btn-agy'));
    await waitFor(() => {
      expect(
        putPayloads.some(
          (p) => p.active_image_provider_id === 'acp:agy' && p.active_image_model_id === 'acp:agy',
        ),
      ).toBe(true);
    });

    // Clicking Test on agy calls POST /api/v1/image/test with driver=acp_image and model_id=acp:agy
    fireEvent.click(screen.getByTestId('multimodal-image-acp-test-btn-agy'));
    await waitFor(() => {
      expect(testPayloads.some((p) => p.driver === 'acp_image' && p.model_id === 'acp:agy')).toBe(true);
      expect(screen.getByTestId('multimodal-image-acp-test-result-agy').textContent).toContain('456ms');
    });
  });

  it('auto-collapses latest finished turn including process thumbnails, strips markdown from thinking preview, and auto-collapses finished Progress without strikethrough', () => {
    const sid = 'sess_finish_collapse';
    let st = emptyStreamState();
    st = applySessionEvents(st, 'run_mac', [
      {
        session_id: sid,
        seq: 1,
        turn_idx: 1,
        event_type: 'message_end',
        payload: { message: { role: 'user', content: [{ type: 'text', text: 'Check UI' }] } },
      },
      {
        session_id: sid,
        seq: 2,
        turn_idx: 1,
        event_type: 'message_end',
        payload: {
          message: {
            role: 'assistant',
            content: [
              { type: 'thinking', thinking: '**Checking `ProjectSidebar.tsx` layout**' },
              { type: 'tool_call', tool_call_id: 'tc_shot', tool_name: 'browser', arguments: { action: 'screenshot' } },
            ],
          },
        },
      },
      {
        session_id: sid,
        seq: 3,
        turn_idx: 1,
        event_type: 'tool_execution_end',
        payload: {
          tool_call_id: 'tc_shot',
          tool_name: 'browser',
          tool_result: {
            output: '{"ok":true}',
            extra_blocks: [{ type: 'image', mime_type: 'image/png', data_b64: 'iVBORw0KGgo=' }],
          },
        },
      },
      {
        session_id: sid,
        seq: 4,
        turn_idx: 1,
        event_type: 'message_end',
        payload: {
          message: {
            role: 'assistant',
            content: [{ type: 'text', text: 'UI inspection complete.' }],
          },
        },
      },
    ]);
    st = {
      ...st,
      running: false,
      todos: [
        { content: 'Inspect sidebar', status: 'completed', priority: 'high' },
        { content: 'Verify screenshot', status: 'completed', priority: 'medium' },
      ],
    };

    vi.spyOn(useNexStore.getState(), 'bootstrap').mockResolvedValue();
    useNexStore.setState({
      serverConnectRequired: false,
      authEnabled: false,
      authenticated: true,
      locale: 'zh-CN',
      mainView: 'workspace',
      activeSessionId: sid,
      selectedRunnerId: 'run_mac',
      gitSummary: null,
      bottomTerminals: [],
      rightTabs: [],
      sessions: [
        {
          id: sid,
          runner_id: 'run_mac',
          title: 'Check UI',
          workspace_path: '/tmp/ws',
          status: 'idle',
          created_at: 1000,
          updated_at: 2000,
        } as never,
      ],
      streams: { [sid]: st },
    });

    render(<App />);

    // 1. Latest completed turn collapses process AND hides unclickable process thumbnail outside pill
    expect(screen.getByTestId('turn-process-toggle')).toBeTruthy();
    expect(screen.getByText('UI inspection complete.')).toBeTruthy();
    expect(screen.queryByRole('img', { name: 'browser' })).toBeNull();
    expect(screen.queryByTestId('tool-image-0')).toBeNull();

    // 2. Expanding process reveals clickable thumbnail and thinking preview with markdown stripped
    fireEvent.click(screen.getByTestId('turn-process-toggle'));
    expect(screen.getByTestId('tool-image-0')).toBeTruthy();
    const thinkingBtn = screen.getByTestId('thinking-disclosure');
    expect(thinkingBtn.textContent).toContain('Checking ProjectSidebar.tsx layout');
    expect(thinkingBtn.textContent).not.toContain('**');
    expect(thinkingBtn.textContent).not.toContain('`');

    // 3. StatusPanel auto-collapses to mini capsule when all todos completed and no active workload
    const statusPanel = screen.getByTestId('conversation-status-panel');
    expect(statusPanel.getAttribute('data-state')).toBe('collapsed');

    // Expanding it manually shows completed todos without line-through strikethrough
    fireEvent.click(screen.getByTestId('status-panel-mini'));
    expect(statusPanel.getAttribute('data-state')).toBe('expanded');
    const todoItem = screen.getByText('Inspect sidebar');
    expect(todoItem.className).not.toContain('line-through');
  });

  it('previews image, HTML, and PDF artifacts in-page from both artifact cards and Markdown links', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/api/artifacts/art_html')) {
        return new Response('<html><body><h1>Sandboxed Preview</h1></body></html>', {
          status: 200,
          headers: { 'Content-Type': 'text/html' },
        });
      }
      if (url.includes('/api/artifacts/art_pdf')) {
        return new Response(new Uint8Array([0x25, 0x50, 0x44, 0x46]), {
          status: 200,
          headers: { 'Content-Type': 'application/pdf' },
        });
      }
      return new Response('[]', { status: 200, headers: { 'Content-Type': 'application/json' } });
    });

    const origCreateObjectURL = URL.createObjectURL;
    const origRevokeObjectURL = URL.revokeObjectURL;
    URL.createObjectURL = vi.fn(() => 'blob:mock-pdf');
    URL.revokeObjectURL = vi.fn();

    try {
      const sid = 'sess_art_preview';
      let st = emptyStreamState();
      st = applySessionEvents(st, 'run_mac', [
        {
          session_id: sid,
          seq: 1,
          turn_idx: 1,
          event_type: 'message_end',
          payload: { message: { role: 'user', content: [{ type: 'text', text: 'Generate comparison files' }] } },
        },
        {
          session_id: sid,
          seq: 2,
          turn_idx: 1,
          event_type: 'message_end',
          payload: {
            message: {
              role: 'assistant',
              content: [
                { type: 'tool_call', tool_call_id: 'tc_a1', tool_name: 'publish_artifact', arguments: { path: 'a.png' } },
                { type: 'tool_call', tool_call_id: 'tc_a2', tool_name: 'publish_artifact', arguments: { path: 'b.html' } },
              ],
            },
          },
        },
        {
          session_id: sid,
          seq: 3,
          turn_idx: 1,
          event_type: 'tool_execution_end',
          payload: {
            tool_call_id: 'tc_a1',
            tool_name: 'publish_artifact',
            tool_result: {
              output: JSON.stringify({
                artifact_id: 'art_png',
                name: 'comparison.png',
                kind: 'screenshot',
                mime_type: 'image/png',
                size_bytes: 1200,
                download_url: '/api/artifacts/art_png',
              }),
            },
          },
        },
        {
          session_id: sid,
          seq: 4,
          turn_idx: 1,
          event_type: 'tool_execution_end',
          payload: {
            tool_call_id: 'tc_a2',
            tool_name: 'publish_artifact',
            tool_result: {
              output: JSON.stringify({
                artifact_id: 'art_html',
                name: 'preview.html',
                kind: 'other',
                mime_type: 'text/html',
                size_bytes: 3400,
                download_url: '/api/artifacts/art_html',
              }),
            },
          },
        },
        {
          session_id: sid,
          seq: 5,
          turn_idx: 1,
          event_type: 'message_end',
          payload: {
            message: {
              role: 'assistant',
              content: [
                {
                  type: 'text',
                  text: '已生成：[preview.html](/api/artifacts/art_html) 和 [report.pdf](/api/artifacts/art_pdf)',
                },
              ],
            },
          },
        },
      ]);

      vi.spyOn(useNexStore.getState(), 'bootstrap').mockResolvedValue();
      useNexStore.setState({
        serverConnectRequired: false,
        authEnabled: false,
        authenticated: true,
        locale: 'zh-CN',
        mainView: 'workspace',
        activeSessionId: sid,
        selectedRunnerId: 'run_mac',
        previewImage: null,
        sessions: [
          {
            id: sid,
            runner_id: 'run_mac',
            title: 'Artifact Preview Test',
            workspace_path: '/tmp/ws',
            status: 'idle',
            created_at: 1000,
            updated_at: 2000,
          } as never,
        ],
        streams: { [sid]: st },
      });

      render(<App />);

      // 1. Markdown artifact link opens HTML in-page sandboxed iframe instead of target="_blank"
      const htmlLinkBtn = screen.getByRole('button', { name: 'preview.html' });
      fireEvent.click(htmlLinkBtn);
      await waitFor(() => {
        const iframe = screen.getByTestId('html-preview-iframe') as HTMLIFrameElement;
        expect(iframe.getAttribute('sandbox')).toContain('allow-scripts');
        expect(iframe.getAttribute('sandbox')).not.toContain('allow-same-origin');
        expect(iframe.getAttribute('srcdoc')).toContain('Sandboxed Preview');
      });
      fireEvent.click(screen.getByTestId('image-preview-close'));

      // 2. Markdown PDF link opens PDF in-page iframe
      const pdfLinkBtn = screen.getByRole('button', { name: 'report.pdf' });
      fireEvent.click(pdfLinkBtn);
      await waitFor(() => {
        const iframe = screen.getByTestId('pdf-preview-iframe') as HTMLIFrameElement;
        expect(iframe.getAttribute('src')).toBe('blob:mock-pdf');
      });
      fireEvent.click(screen.getByTestId('image-preview-close'));

      // 3. Expanding process reveals artifact cards where thumbnail & Preview button open in-page modal
      fireEvent.click(screen.getByTestId('turn-process-toggle'));
      fireEvent.click(screen.getByTestId('artifact-thumb-art_png'));
      expect(screen.getByTestId('image-preview-img').getAttribute('src')).toBe('/api/artifacts/art_png');
      fireEvent.click(screen.getByTestId('image-preview-close'));

      fireEvent.click(screen.getByTestId('artifact-preview-art_html'));
      await waitFor(() => {
        expect(screen.getByTestId('html-preview-iframe')).toBeTruthy();
      });
    } finally {
      URL.createObjectURL = origCreateObjectURL;
      URL.revokeObjectURL = origRevokeObjectURL;
    }
  });

  it('deduplicates optimistic /goal bubble, clears auto-continue badges on agent_start, hides finished bg bash from StatusPanel, and supports resuming interrupted goals with reset rounds', () => {
    const sid = 'sess_goal_fixes';
    // 1. Optimistic `/goal` message reconciles with runner's `<untrusted_objective>` prompt (no duplicate bubble)
    let st = emptyStreamState();
    st = {
      ...st,
      items: [
        {
          id: 'opt_1',
          role: 'user',
          text: '/goal Fix all four bugs',
          thinking: '',
          toolCalls: [],
          optimistic: true,
        },
      ],
      uiBadges: { 'auto-continue': 'limit reached', hook_continue: '#5' },
    };

    st = applySessionEvents(st, 'run_mac', [
      {
        session_id: sid,
        seq: 1,
        turn_idx: 0,
        event_type: 'agent_start',
        payload: {},
      },
      {
        session_id: sid,
        seq: 2,
        turn_idx: 1,
        event_type: 'goal_lifecycle',
        payload: { goal: { goal_id: 'goal_1', phase: 'started', objective: 'Fix all four bugs', round: 0, max_rounds: 8 } },
      },
      {
        session_id: sid,
        seq: 3,
        turn_idx: 1,
        event_type: 'goal_lifecycle',
        payload: { goal: { goal_id: 'goal_1', phase: 'round_start', objective: 'Fix all four bugs', round: 1, max_rounds: 8 } },
      },
      {
        session_id: sid,
        seq: 4,
        turn_idx: 1,
        event_type: 'message_end',
        payload: {
          message: {
            role: 'user',
            content: [
              {
                type: 'text',
                text: '<system-reminder>\nThe user invoked `/goal`...\n<untrusted_objective>\nFix all four bugs\n</untrusted_objective>\n</system-reminder>',
              },
            ],
          },
        },
      },
      // Background bash started and then completed via completion notice
      {
        session_id: sid,
        seq: 5,
        turn_idx: 1,
        event_type: 'message_end',
        payload: {
          message: {
            role: 'assistant',
            content: [
              {
                type: 'tool_call',
                tool_call_id: 'tc_bg',
                tool_name: 'bash',
                arguments: { command: 'blender -b render.py', description: 'Render model', run_in_background: true },
              },
            ],
          },
        },
      },
      {
        session_id: sid,
        seq: 6,
        turn_idx: 1,
        event_type: 'tool_execution_end',
        payload: {
          tool_call_id: 'tc_bg',
          tool_name: 'bash',
          tool_result: { output: 'Started background task bg_render1.' },
        },
      },
      {
        session_id: sid,
        seq: 7,
        turn_idx: 2,
        event_type: 'message_end',
        payload: {
          message: {
            role: 'user',
            content: [
              {
                type: 'text',
                text: '[Background command bg_render1 completed (exit_code=0)]\nCommand: blender -b render.py\nOutput:\nRendered OK',
              },
            ],
          },
        },
      },
      // Goal hits round limit
      {
        session_id: sid,
        seq: 8,
        turn_idx: 8,
        event_type: 'goal_lifecycle',
        payload: { goal: { goal_id: 'goal_1', phase: 'max_rounds', objective: 'Fix all four bugs', round: 8, max_rounds: 8 } },
      },
      {
        session_id: sid,
        seq: 9,
        turn_idx: 8,
        event_type: 'agent_end',
        payload: { reason: 'max_rounds' },
      },
    ]);

    // Check 3a: only 1 user message (optimistic bubble replaced, not duplicated)
    expect(st.items.filter((it) => it.role === 'user')).toHaveLength(1);
    // Check 3c: stale auto-continue & hook_continue badges cleared on agent_start
    expect(st.uiBadges['auto-continue']).toBeUndefined();
    expect(st.uiBadges['hook_continue']).toBeUndefined();

    const sentEnvelopes: Array<{ type: string; payload: Record<string, unknown> }> = [];
    vi.spyOn(useNexStore.getState(), 'bootstrap').mockResolvedValue();
    useNexStore.setState({
      serverConnectRequired: false,
      authEnabled: false,
      authenticated: true,
      locale: 'zh-CN',
      mainView: 'workspace',
      activeSessionId: sid,
      selectedRunnerId: 'run_mac',
      selectedProviderId: 'p1',
      selectedModelId: 'm1',
      models: [
        {
          id: 'm1',
          provider_id: 'p1',
          display_name: 'M1',
          source: 'custom',
          context_window: 128000,
          max_output_tokens: 8192,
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
          id: sid,
          runner_id: 'run_mac',
          title: 'Goal Fixes',
          workspace_path: '/tmp/ws',
          status: 'idle',
          created_at: 1000,
          updated_at: 2000,
        } as never,
      ],
      streams: { [sid]: st },
    });

    // Spy on resumeGoal invocation
    const origResume = useNexStore.getState().resumeGoal;
    const resumeSpy = vi.fn((gid: string, obj: string) => {
      sentEnvelopes.push({ type: 'resumeGoal', payload: { gid, obj } });
    });
    useNexStore.setState({ resumeGoal: resumeSpy });

    try {
      render(<App />);

      // Check 1: Completed bg_render1 is NOT shown as ghost running terminal in StatusPanel
      expect(screen.queryByText('Render model')).toBeNull();

      // Check 3d: Goal divider shows "目标 · 第 1 轮" (no "/8") and max_rounds shows cap message
      const dividers = screen.getAllByTestId('goal-divider');
      expect(dividers[0].textContent).toContain('目标 · 第 1 轮');
      expect(dividers[0].textContent).not.toContain('1/8');
      expect(dividers[1].textContent).toContain('已触发轮次上限（8 轮）');

      // Check 3b: StatusPanel Goal card shows Resume button when paused/capped, and clicking calls resumeGoal
      const resumeBtn = screen.getByTestId('status-panel-goal-resume');
      expect(resumeBtn).toBeTruthy();
      fireEvent.click(resumeBtn);
      expect(resumeSpy).toHaveBeenCalledWith('goal_1', 'Fix all four bugs');
      expect(sentEnvelopes).toHaveLength(1);
    } finally {
      useNexStore.setState({ resumeGoal: origResume });
    }
  });

  it('bootstrap filters out orphan subagent sessions lacking parent_session_id', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      let body: unknown = [];
      if (url.includes('/api/v1/preferences')) {
        body = { locale: 'en-US', theme: 'dark' };
      } else if (url.includes('/api/v1/sessions')) {
        body = [
          {
            id: 'sess_root',
            runner_id: 'run_mac',
            title: 'Root Session',
            depth: 0,
            status: 'idle',
            created_at: 1000,
            updated_at: 2000,
            last_active_at: 2000,
          },
          {
            id: 'sess_sub_child',
            runner_id: 'run_mac',
            parent_session_id: 'sess_root',
            title: '[worker] Child',
            depth: 1,
            status: 'idle',
            created_at: 1100,
            updated_at: 2100,
            last_active_at: 2100,
          },
          {
            id: 'sess_sub_dd04cb79',
            runner_id: 'run_mac',
            parent_session_id: '',
            title: '[worker] Orphan Subagent',
            depth: 1,
            status: 'idle',
            created_at: 1200,
            updated_at: 2200,
            last_active_at: 2200,
          },
        ];
      } else if (url.includes('/api/v1/stats')) {
        body = null;
      }
      return new Response(JSON.stringify(body), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    });

    try {
      await useNexStore.getState().refreshInitialData();
      const state = useNexStore.getState();
      expect(state.sessions.map((s) => s.id)).toEqual(['sess_root']);
      expect(state.childSessionsByParent.sess_root?.map((s) => s.id)).toEqual(['sess_sub_child']);
    } finally {
      fetchMock.mockRestore();
    }
  });

  it('supports category filtering, builtin badge protection, and runner scope saving in SettingsAppPlugins', async () => {
    const putBodies: string[] = [];
    const builtinPlugin: AppPluginRecord = {
      id: 'browser-use',
      name: 'Browser Use',
      version: '1.0.0',
      description: 'Builtin Chromium control',
      runtime: 'builtin',
      builtin: true,
      targets: ['server', 'runner', 'ui'],
      provides: ['agent.tool', 'ui.stream'],
      scope: 'global',
      allowed_runner_ids: [],
      source_kind: 'builtin',
      install_dir: '',
      enabled: true,
      config: {},
      has_secrets: {},
      last_run_at: 0,
      created_at: 1,
      updated_at: 1,
      manifest: {
        id: 'browser-use',
        name: 'Browser Use',
        version: '1.0.0',
        runtime: 'builtin',
        targets: ['server', 'runner', 'ui'],
        provides: ['agent.tool', 'ui.stream'],
        permissions: ['os:browser'],
      },
    };
    const providerPlugin: AppPluginRecord = {
      id: 'openrouter-preset',
      name: 'OpenRouter',
      version: '1.0.0',
      description: 'OpenRouter models',
      runtime: 'declarative',
      builtin: false,
      targets: ['server', 'ui'],
      provides: ['ai.provider'],
      scope: 'global',
      allowed_runner_ids: [],
      source_kind: 'dir',
      install_dir: '/tmp/openrouter',
      enabled: true,
      config: {},
      has_secrets: {},
      last_run_at: 0,
      created_at: 2,
      updated_at: 2,
      manifest: {
        id: 'openrouter-preset',
        name: 'OpenRouter',
        version: '1.0.0',
        runtime: 'declarative',
        provides: ['ai.provider'],
        permissions: ['ai:provider'],
      },
    };

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      const method = (init?.method || 'GET').toUpperCase();
      const okJson = (d: unknown) =>
        new Response(JSON.stringify(d), { status: 200, headers: { 'Content-Type': 'application/json' } });
      if (url.endsWith('/api/v1/app-plugins') && method === 'GET') {
        return okJson([builtinPlugin, providerPlugin]);
      }
      if (url.includes('/api/v1/app-plugins/browser-use') && method === 'PUT') {
        const body = String(init?.body || '');
        putBodies.push(body);
        return okJson({ ...builtinPlugin, scope: 'runners', allowed_runner_ids: ['r1'] });
      }
      return okJson([]);
    });

    useNexStore.setState({
      mainView: 'settings',
      settingsSection: 'plugins',
      runners: [makeRunner('r1', 'M4 Studio'), makeRunner('r2', 'Linux Box')],
      appPlugins: [builtinPlugin, providerPlugin],
    });
    render(<SettingsPage />);

    await waitFor(() => {
      expect(screen.getByTestId('app-plugin-card-browser-use')).toBeTruthy();
      expect(screen.getByTestId('app-plugin-card-openrouter-preset')).toBeTruthy();
    });

    // Builtin plugin shows builtin badge and hides uninstall button.
    expect(screen.getByTestId('app-plugin-builtin-badge-browser-use')).toBeTruthy();
    expect(screen.queryByTestId('app-plugin-uninstall-browser-use')).toBeNull();
    expect(screen.getByTestId('app-plugin-uninstall-openrouter-preset')).toBeTruthy();

    // Category filter: providers shows only openrouter-preset.
    fireEvent.click(screen.getByTestId('app-plugins-filter-providers'));
    expect(screen.queryByTestId('app-plugin-card-browser-use')).toBeNull();
    expect(screen.getByTestId('app-plugin-card-openrouter-preset')).toBeTruthy();

    // Switch to builtin filter and update runner scope inside Settings modal.
    fireEvent.click(screen.getByTestId('app-plugins-filter-builtin'));
    expect(screen.getByTestId('app-plugin-card-browser-use')).toBeTruthy();
    expect(screen.queryByTestId('app-plugin-card-openrouter-preset')).toBeNull();

    fireEvent.click(screen.getByTestId('app-plugin-settings-browser-use'));
    expect(screen.getByTestId('app-plugin-settings-modal')).toBeTruthy();
    fireEvent.change(screen.getByTestId('app-plugin-scope-select-browser-use'), { target: { value: 'runners' } });
    fireEvent.click(screen.getByTestId('app-plugin-runner-browser-use-r1'));
    fireEvent.click(screen.getByTestId('app-plugin-save-browser-use'));

    await waitFor(() => {
      expect(putBodies.some((b) => b.includes('"scope":"runners"') && b.includes('"r1"'))).toBe(true);
    });
  });

  it('renders Sync Models and Connect OAuth actions for ai.provider plugins', async () => {
    const syncCalls: string[] = [];
    const oauthCalls: string[] = [];
    const openSpy = vi.spyOn(window, 'open').mockImplementation(() => null);

    const providerPlugin: AppPluginRecord = {
      id: 'oauth-gw',
      name: 'OAuth GW',
      version: '1.0.0',
      description: 'OAuth AI provider',
      runtime: 'js',
      builtin: false,
      targets: ['server', 'ui'],
      provides: ['ai.provider'],
      scope: 'global',
      allowed_runner_ids: [],
      source_kind: 'dir',
      install_dir: '/tmp/oauth-gw',
      enabled: true,
      config: {},
      has_secrets: {},
      last_run_at: 0,
      created_at: 1,
      updated_at: 1,
      manifest: {
        id: 'oauth-gw',
        name: 'OAuth GW',
        version: '1.0.0',
        runtime: 'js',
        provides: ['ai.provider'],
        permissions: ['ai:provider', 'secrets'],
        provider: {
          driver: 'anthropic',
          auth_mode: 'oauth',
        },
      },
    };

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      const method = (init?.method || 'GET').toUpperCase();
      const okJson = (d: unknown) =>
        new Response(JSON.stringify(d), { status: 200, headers: { 'Content-Type': 'application/json' } });
      if (url.endsWith('/api/v1/app-plugins') && method === 'GET') {
        return okJson([providerPlugin]);
      }
      if (url.endsWith('/api/v1/app-plugins/oauth-gw/sync-models') && method === 'POST') {
        syncCalls.push(url);
        return okJson({ ok: true, models: [{ id: 'm1' }, { id: 'm2' }] });
      }
      if (url.endsWith('/api/v1/app-plugins/oauth-gw/oauth/start') && method === 'POST') {
        oauthCalls.push(url);
        return okJson({ ok: true, data: { auth_url: 'https://auth.example.local/login', user_code: 'ABCD-1234' } });
      }
      return okJson([]);
    });

    useNexStore.setState({
      mainView: 'settings',
      settingsSection: 'plugins',
      appPlugins: [providerPlugin],
    });
    render(<SettingsPage />);

    await waitFor(() => {
      expect(screen.getByTestId('app-plugin-settings-oauth-gw')).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId('app-plugin-settings-oauth-gw'));
    expect(screen.getByTestId('app-plugin-provider-driver-oauth-gw')).toBeTruthy();
    fireEvent.click(screen.getByTestId('app-plugin-sync-models-oauth-gw'));
    await waitFor(() => {
      expect(syncCalls.length).toBe(1);
      expect(screen.getByTestId('app-plugin-feedback-oauth-gw').textContent).toContain('2');
    });

    fireEvent.click(screen.getByTestId('app-plugin-oauth-start-oauth-gw'));
    await waitFor(() => {
      expect(oauthCalls.length).toBe(1);
      expect(openSpy).toHaveBeenCalledWith('https://auth.example.local/login', '_blank', 'noopener,noreferrer');
      expect(screen.getByTestId('app-plugin-feedback-oauth-gw').textContent).toContain('ABCD-1234');
    });
  });

  it('displays bundled workflows and skills metadata on workflow bundle plugin cards', async () => {
    const wfBundlePlugin: AppPluginRecord = {
      id: 'pr-bundle',
      name: 'PR Bundle',
      version: '1.0.0',
      description: 'PR review workflows and skills',
      runtime: 'js',
      builtin: false,
      targets: ['runner', 'ui'],
      provides: ['workflow', 'agent.skill'],
      scope: 'global',
      allowed_runner_ids: [],
      source_kind: 'dir',
      install_dir: '/tmp/pr-bundle',
      enabled: true,
      config: {},
      has_secrets: {},
      last_run_at: 0,
      created_at: 1,
      updated_at: 1,
      manifest: {
        id: 'pr-bundle',
        name: 'PR Bundle',
        version: '1.0.0',
        runtime: 'js',
        provides: ['workflow', 'agent.skill'],
        workflows: [{ name: 'pr-review', kind: 'prompt' }],
        skills: [{ name: 'review-checklist', entry: 'skills/checklist.md' }],
      },
    };

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      if (url.endsWith('/api/v1/app-plugins')) {
        return new Response(JSON.stringify([wfBundlePlugin]), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(JSON.stringify([]), { status: 200, headers: { 'Content-Type': 'application/json' } });
    });

    useNexStore.setState({
      mainView: 'settings',
      settingsSection: 'plugins',
      appPlugins: [wfBundlePlugin],
    });
    render(<SettingsPage />);

    await waitFor(() => {
      expect(screen.getByTestId('app-plugin-settings-pr-bundle')).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId('app-plugin-settings-pr-bundle'));
    expect(screen.getByTestId('app-plugin-workflows-pr-bundle').textContent).toContain('/pr-review');
    expect(screen.getByTestId('app-plugin-skills-pr-bundle').textContent).toContain('1');
  });

  it('renders Marketplace Official/Community tabs, opens detail modal, and installs from catalog', async () => {
    const installUrlPayloads: string[] = [];
    let installedPlugins: AppPluginRecord[] = [];
    const catalogItem = {
      id: 'nex-plugin-openrouter',
      name: 'OpenRouter',
      version: '0.1.0',
      description: 'Preconfigured OpenRouter provider preset.',
      runtime: 'declarative',
      targets: ['server', 'ui'],
      provides: ['ai.provider'],
      permissions: ['ai:provider', 'secrets'],
      provider: {
        driver: 'openai_chat',
        models: [{ id: 'anthropic/claude-sonnet-4', display_name: 'Claude Sonnet 4' }],
      },
      download_url: 'https://api.nex.xnure.com/downloads/nex-plugin-openrouter.nexapp',
      sha256: 'deadbeef',
      official: true,
      author: 'Nex Official',
    };

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      const method = (init?.method || 'GET').toUpperCase();
      const okJson = (d: unknown, status = 200) =>
        new Response(JSON.stringify(d), { status, headers: { 'Content-Type': 'application/json' } });

      if (url.endsWith('/api/v1/app-plugins/catalog')) {
        return okJson({
          official: [catalogItem],
          community: [],
          updated_at: 1797340000,
          source_url: 'https://api.nex.xnure.com/v1/plugins',
        });
      }
      if (url.endsWith('/api/v1/app-plugins') && method === 'GET') {
        return okJson(installedPlugins);
      }
      if (url.endsWith('/api/v1/app-plugins/install-url') && method === 'POST') {
        installUrlPayloads.push(String(init?.body || ''));
        const rec: AppPluginRecord = {
          id: 'nex-plugin-openrouter',
          name: 'OpenRouter',
          version: '0.1.0',
          description: catalogItem.description,
          runtime: 'declarative',
          builtin: false,
          targets: ['server', 'ui'],
          provides: ['ai.provider'],
          scope: 'global',
          allowed_runner_ids: [],
          source_kind: 'archive',
          install_dir: '/tmp/app_plugins/nex-plugin-openrouter',
          enabled: true,
          config: {},
          has_secrets: {},
          last_run_at: 0,
          created_at: 1,
          updated_at: 1,
          manifest: {
            id: 'nex-plugin-openrouter',
            name: 'OpenRouter',
            version: '0.1.0',
            runtime: 'declarative',
            provides: ['ai.provider'],
          },
        };
        installedPlugins = [rec];
        return okJson(rec, 201);
      }
      return okJson([]);
    });

    useNexStore.setState({
      mainView: 'settings',
      settingsSection: 'plugins',
      appPlugins: [],
      runners: [
        {
          id: 'dev-mac',
          name: 'Dev MacBook',
          hostname: 'dev-mac.local',
          os: 'darwin',
          arch: 'arm64',
          shell: '/bin/zsh',
          version: '0.14.0',
          tags: [],
          status: 'online',
          last_seen_at: Date.now(),
          synced_config_rev: 1,
          workspace_default: '/Users/dev',
        },
      ],
    });
    render(<SettingsPage />);

    await waitFor(() => {
      expect(screen.getByTestId('app-plugins-catalog-card-nex-plugin-openrouter')).toBeTruthy();
    });

    // Switch to Community tab -> shows empty community placeholder
    fireEvent.click(screen.getByTestId('app-plugins-market-tab-community'));
    expect(screen.getByTestId('app-plugins-community-empty')).toBeTruthy();

    // Switch back to Official tab -> open detail modal -> click Install
    fireEvent.click(screen.getByTestId('app-plugins-market-tab-official'));
    fireEvent.click(screen.getByTestId('app-plugins-catalog-card-nex-plugin-openrouter'));
    expect(screen.getByTestId('app-plugin-detail-modal')).toBeTruthy();

    fireEvent.click(screen.getByTestId('app-plugin-detail-install'));
    await waitFor(() => {
      expect(installUrlPayloads.some((b) => b.includes('nex-plugin-openrouter.nexapp') && b.includes('deadbeef'))).toBe(true);
      expect(screen.getByTestId('app-plugin-card-nex-plugin-openrouter')).toBeTruthy();
    });
  });

  it('opens Browser/Computer full settings inside Settings modal and manages agent.hook scripts', async () => {
    const builtinBrowser: AppPluginRecord = {
      id: 'browser-use',
      name: 'Browser Use',
      version: '1.0.0',
      description: 'Builtin browser automation tool',
      runtime: 'builtin',
      builtin: true,
      targets: ['runner', 'ui'],
      provides: ['agent.tool'],
      scope: 'global',
      allowed_runner_ids: [],
      source_kind: 'builtin',
      install_dir: '',
      enabled: true,
      config: {},
      has_secrets: {},
      last_run_at: 0,
      created_at: 1,
      updated_at: 1,
      manifest: {
        id: 'browser-use',
        name: 'Browser Use',
        version: '1.0.0',
        runtime: 'builtin',
        provides: ['agent.tool'],
      },
    };
    const builtinComputer: AppPluginRecord = {
      id: 'computer-use',
      name: 'Computer Use',
      version: '1.0.0',
      description: 'Builtin desktop control and WebRTC display',
      runtime: 'builtin',
      builtin: true,
      targets: ['runner', 'ui'],
      provides: ['agent.tool', 'ui.stream'],
      scope: 'global',
      allowed_runner_ids: [],
      source_kind: 'builtin',
      install_dir: '',
      enabled: true,
      config: {},
      has_secrets: {},
      last_run_at: 0,
      created_at: 1,
      updated_at: 1,
      manifest: {
        id: 'computer-use',
        name: 'Computer Use',
        version: '1.0.0',
        runtime: 'builtin',
        provides: ['agent.tool', 'ui.stream'],
      },
    };

    let hookSource = 'export default function (nex: any) { nex.on("tool_call", () => {}); }';
    let listPlugins: AppPluginRecord[] = [builtinBrowser, builtinComputer];
    const hookPosts: string[] = [];
    const hookPuts: string[] = [];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      const method = (init?.method || 'GET').toUpperCase();
      const okJson = (d: unknown, status = 200) =>
        new Response(JSON.stringify(d), { status, headers: { 'Content-Type': 'application/json' } });

      if (url.endsWith('/api/v1/app-plugins') && method === 'GET') {
        return okJson(listPlugins);
      }
      if (url.endsWith('/api/v1/app-plugins/install-hook') && method === 'POST') {
        hookPosts.push(String(init?.body || ''));
        const rec: AppPluginRecord = {
          id: 'safety-guard',
          name: 'Safety Guard',
          version: '1.0.0',
          description: 'Block destructive shell commands',
          runtime: 'js',
          builtin: false,
          targets: ['runner'],
          provides: ['agent.hook'],
          scope: 'global',
          allowed_runner_ids: [],
          source_kind: 'hook',
          install_dir: '/tmp/app_plugins/safety-guard',
          enabled: true,
          config: {},
          has_secrets: {},
          last_run_at: 0,
          created_at: 2,
          updated_at: 2,
          manifest: {
            id: 'safety-guard',
            name: 'Safety Guard',
            version: '1.0.0',
            runtime: 'js',
            provides: ['agent.hook'],
            runner_entry: 'hook.ts',
          },
        };
        listPlugins = [...listPlugins, rec];
        return okJson(rec, 201);
      }
      if (url.endsWith('/api/v1/app-plugins/safety-guard/source') && method === 'GET') {
        return okJson({ source_ts: hookSource });
      }
      if (url.endsWith('/api/v1/app-plugins/safety-guard/source') && method === 'PUT') {
        hookPuts.push(String(init?.body || ''));
        hookSource = JSON.parse(String(init?.body || '{}')).source_ts || hookSource;
        return okJson(listPlugins.find((p) => p.id === 'safety-guard'));
      }
      return okJson([]);
    });

    useNexStore.setState({
      mainView: 'settings',
      settingsSection: 'plugins',
      appPlugins: listPlugins,
    });
    render(<SettingsPage />);

    // Browser Use & Computer Use no longer clutter left nav
    expect(screen.queryByTestId('settings-nav-browser')).toBeNull();
    expect(screen.queryByTestId('settings-nav-computer')).toBeNull();

    await waitFor(() => {
      expect(screen.getByTestId('app-plugin-settings-browser-use')).toBeTruthy();
      expect(screen.getByTestId('app-plugin-settings-computer-use')).toBeTruthy();
    });

    // Open Browser Use settings modal
    fireEvent.click(screen.getByTestId('app-plugin-settings-browser-use'));
    expect(screen.getByTestId('settings-browser-section')).toBeTruthy();

    // Switch to Computer Use settings modal
    fireEvent.click(screen.getByTestId('app-plugin-settings-computer-use'));
    expect(screen.getByTestId('settings-computer-section')).toBeTruthy();

    // Open New Hook modal and submit
    fireEvent.click(screen.getByTestId('app-plugins-new-hook-btn'));
    expect(screen.getByTestId('app-plugins-hook-modal')).toBeTruthy();
    fireEvent.click(screen.getByTestId('app-plugins-hook-submit-btn'));

    await waitFor(() => {
      expect(hookPosts.length).toBe(1);
      expect(screen.getByTestId('app-plugin-card-safety-guard')).toBeTruthy();
    });

    // Open Settings modal for newly created safety-guard hook and save edited script
    fireEvent.click(screen.getByTestId('app-plugin-settings-safety-guard'));
    await waitFor(() => {
      expect(screen.getByTestId('app-plugin-hook-save-safety-guard')).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId('app-plugin-hook-save-safety-guard'));
    await waitFor(() => {
      expect(hookPuts.length).toBe(1);
    });
  });

  it('shows compact 4-card marketplace preview, opens full modal on view-more, and manages multiple catalog sources', async () => {
    const refreshCalls: string[] = [];
    const addedSources: Array<{ name?: string; url: string }> = [];
    const deletedSourceIds: string[] = [];

    let sources = [
      {
        id: 'official',
        name: 'Nex Official',
        url: 'https://api.nex.xnure.com/v1/plugins',
        enabled: true,
        builtin: true,
        cached: true,
        item_count: 5,
        last_checked_at: Date.now() - 60_000,
        last_changed_at: Date.now() - 120_000,
      },
      {
        id: 'src-mirror',
        name: 'Team Mirror',
        url: 'https://mirror.example.com/v1/plugins',
        enabled: true,
        builtin: false,
        cached: true,
        item_count: 1,
        last_checked_at: Date.now() - 60_000,
        last_changed_at: Date.now() - 120_000,
      },
    ];

    const makeItem = (idx: number, sourceId = 'official', sourceName = 'Nex Official') => ({
      id: `plugin-${idx}`,
      name: `Plugin ${idx}`,
      version: '1.0.0',
      description: `Description for plugin ${idx}`,
      runtime: 'declarative',
      provides: ['ai.provider'],
      download_url: `https://example.com/plugin-${idx}.nexapp`,
      official: true,
      author: 'Nex',
      source_id: sourceId,
      source_name: sourceName,
    });

    const sixItems = [
      makeItem(1),
      makeItem(2),
      makeItem(3),
      makeItem(4),
      makeItem(5),
      makeItem(6, 'src-mirror', 'Team Mirror'),
    ];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      const method = (init?.method || 'GET').toUpperCase();
      const okJson = (d: unknown, status = 200) =>
        new Response(JSON.stringify(d), { status, headers: { 'Content-Type': 'application/json' } });

      if (url.includes('/api/v1/app-plugins/catalog/sources') && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}'));
        addedSources.push(body);
        const created = {
          id: 'src-custom-1',
          name: body.name || 'Custom',
          url: body.url,
          enabled: true,
          builtin: false,
          cached: true,
          item_count: 0,
          last_checked_at: Date.now(),
          last_changed_at: Date.now(),
        };
        sources = [...sources, created];
        return okJson({ source: created, sources }, 201);
      }
      if (url.includes('/api/v1/app-plugins/catalog/sources/') && method === 'DELETE') {
        const id = url.split('/').pop() || '';
        deletedSourceIds.push(id);
        sources = sources.filter((s) => s.id !== id);
        return okJson({ ok: true, sources });
      }
      if (url.includes('/api/v1/app-plugins/catalog')) {
        refreshCalls.push(url);
        return okJson({
          official: sixItems,
          community: [],
          updated_at: 1797340000,
          source_url: sources[0]?.url,
          sources,
          from_cache: !url.includes('refresh=1'),
          has_updates: false,
        });
      }
      if (url.endsWith('/api/v1/app-plugins') && method === 'GET') {
        return okJson([]);
      }
      return okJson([]);
    });

    useNexStore.setState({
      mainView: 'settings',
      settingsSection: 'plugins',
      appPlugins: [],
      runners: [
        {
          id: 'dev-mac',
          name: 'Dev MacBook',
          hostname: 'dev-mac.local',
          os: 'darwin',
          arch: 'arm64',
          shell: '/bin/zsh',
          version: '0.14.0',
          tags: [],
          status: 'online',
          last_seen_at: Date.now(),
          synced_config_rev: 1,
          workspace_default: '/Users/dev',
        },
      ],
    });
    render(<SettingsPage />);

    // Preview shows only 4 cards inline, hiding plugin-5 and plugin-6 behind "View more"
    await waitFor(() => {
      expect(screen.getByTestId('app-plugins-catalog-card-plugin-1')).toBeTruthy();
      expect(screen.getByTestId('app-plugins-catalog-card-plugin-4')).toBeTruthy();
    });
    expect(screen.queryByTestId('app-plugins-catalog-card-plugin-5')).toBeNull();
    expect(screen.queryByTestId('app-plugins-catalog-card-plugin-6')).toBeNull();
    expect(screen.getByTestId('app-plugins-market-view-more')).toBeTruthy();

    // Clicking View more opens the full Marketplace Modal showing all 6 plugins
    fireEvent.click(screen.getByTestId('app-plugins-market-view-more'));
    expect(screen.getByTestId('app-plugins-market-modal')).toBeTruthy();
    expect(screen.getByTestId('app-plugins-modal-catalog-card-plugin-5')).toBeTruthy();
    expect(screen.getByTestId('app-plugins-modal-catalog-card-plugin-6')).toBeTruthy();

    // Filter by source inside Marketplace Modal
    fireEvent.change(screen.getByTestId('app-plugins-market-source-filter'), {
      target: { value: 'src-mirror' },
    });
    expect(screen.queryByTestId('app-plugins-modal-catalog-card-plugin-1')).toBeNull();
    expect(screen.getByTestId('app-plugins-modal-catalog-card-plugin-6')).toBeTruthy();

    // Clicking Refresh sends ?refresh=1
    fireEvent.click(screen.getByTestId('app-plugins-market-modal-refresh'));
    await waitFor(() => {
      expect(refreshCalls.some((u) => u.includes('/api/v1/app-plugins/catalog?refresh=1'))).toBe(true);
    });

    // Open Sources manager modal, add a new URL source, and delete an existing custom source
    fireEvent.click(screen.getByTestId('app-plugins-market-modal-sources-btn'));
    expect(screen.getByTestId('app-plugins-sources-modal')).toBeTruthy();
    expect(screen.getByTestId('app-plugins-source-row-official')).toBeTruthy();
    expect(screen.getByTestId('app-plugins-source-row-src-mirror')).toBeTruthy();

    fireEvent.change(screen.getByTestId('app-plugins-source-name-input'), {
      target: { value: 'Community Feed' },
    });
    fireEvent.change(screen.getByTestId('app-plugins-source-url-input'), {
      target: { value: 'https://community.example.com/plugins.json' },
    });
    fireEvent.click(screen.getByTestId('app-plugins-source-add-btn'));

    await waitFor(() => {
      expect(addedSources.length).toBe(1);
      expect(addedSources[0].url).toBe('https://community.example.com/plugins.json');
      expect(screen.getByTestId('app-plugins-source-row-src-custom-1')).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId('app-plugins-source-delete-src-mirror'));
    await waitFor(() => {
      expect(deletedSourceIds).toContain('src-mirror');
    });

    // Switch to Runner Path mode, verify custom Runner pill picker & DirectoryBrowserModal trigger, and add a runner:// source
    fireEvent.click(screen.getByTestId('app-plugins-source-mode-runner'));
    expect(screen.getByTestId('app-plugins-source-runner-picker')).toBeTruthy();
    expect(screen.getByTestId('app-plugins-source-runner-pill-dev-mac')).toBeTruthy();
    expect(screen.getByTestId('app-plugins-source-browse-dir-btn')).toBeTruthy();
    fireEvent.click(screen.getByTestId('app-plugins-source-runner-pill-dev-mac'));
    fireEvent.change(screen.getByTestId('app-plugins-source-runner-path-input'), {
      target: { value: '~/Developer/Projects/nex-plugins' },
    });
    fireEvent.click(screen.getByTestId('app-plugins-source-add-btn'));

    await waitFor(() => {
      expect(addedSources.some((s) => s.url === 'runner://dev-mac/~/Developer/Projects/nex-plugins')).toBe(true);
    });
  });
});
