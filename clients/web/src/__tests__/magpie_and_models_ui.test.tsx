import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { ModelMeta, ProviderRecord } from '../core/types';
import { useNexStore } from '../core/store';
import { MagpieDetectBanner } from '../features/MagpieDetectBanner';
import { SettingsPage } from '../features/SettingsPage';

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  useNexStore.setState({
    magpieDetect: null,
    magpieBannerDismissed: false,
    magpieSettingUp: false,
  });
});

function makeModel(providerId: string, id: string): ModelMeta {
  return {
    id,
    provider_id: providerId,
    display_name: id,
    source: 'models.dev',
    context_window: 128000,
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
  };
}

describe('Magpie detection, clear all models, toast layering, and metadata source typography', () => {
  it('detects local Magpie when no provider is configured and adds all models in one click', async () => {
    const origRefresh = useNexStore.getState().refreshInitialData;
    const magpieProvider: ProviderRecord = {
      id: 'magpie',
      name: 'Magpie',
      driver: 'openai_responses',
      base_url: 'http://127.0.0.1:3425/v1',
      api_key: 'magpie',
      proxy_mode: 'direct',
      enabled: true,
    };
    const magpieModels: ModelMeta[] = [
      makeModel('magpie', 'auto/deepseek-flash'),
      makeModel('magpie', 'gpt-5.2'),
    ];
    let serverProviders: ProviderRecord[] = [];
    let serverModels: ModelMeta[] = [];
    let setupCalls = 0;

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();
      if (url.endsWith('/api/v1/providers/magpie/detect') && method === 'GET') {
        return new Response(
          JSON.stringify({
            available: serverProviders.length === 0,
            has_providers: serverProviders.length > 0,
            base_url: 'http://127.0.0.1:3425/v1',
            name: 'Magpie',
            driver: 'openai_responses',
            models: ['auto/deepseek-flash', 'gpt-5.2'],
            model_count: 2,
          }),
          { status: 200 },
        );
      }
      if (url.endsWith('/api/v1/providers/magpie/setup') && method === 'POST') {
        setupCalls++;
        serverProviders = [magpieProvider];
        serverModels = [...magpieModels];
        return new Response(
          JSON.stringify({
            provider: magpieProvider,
            models: magpieModels,
            added_count: 2,
            matched_count: 2,
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify([]), { status: 200 });
    });

    try {
      useNexStore.setState({
        locale: 'en-US',
        mainView: 'settings',
        settingsSection: 'providers',
        providers: [],
        models: [],
        magpieDetect: null,
        magpieBannerDismissed: false,
        refreshInitialData: async () => {
          useNexStore.setState({
            providers: [...serverProviders],
            models: [...serverModels],
          });
        },
      });

      render(<SettingsPage />);

      // Magpie banner appears once local detection succeeds
      const banner = await screen.findByTestId('magpie-detect-banner-settings');
      expect(banner.textContent).toContain('http://127.0.0.1:3425/v1');
      expect(banner.textContent).toContain('auto/deepseek-flash');

      // One-click add creates Magpie provider and hides the banner
      fireEvent.click(screen.getByTestId('magpie-quick-add-btn'));

      await waitFor(() => {
        expect(setupCalls).toBe(1);
        expect(screen.queryByTestId('magpie-detect-banner-settings')).toBeNull();
        expect(screen.getByTestId('settings-provider-item-magpie')).toBeTruthy();
        expect(screen.getByTestId('settings-model-item-auto/deepseek-flash')).toBeTruthy();
      });
    } finally {
      useNexStore.setState({
        mainView: 'workspace',
        refreshInitialData: origRefresh,
      });
    }
  });

  it('shows dismissible workspace Magpie banner only when providers are empty', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.endsWith('/api/v1/providers/magpie/detect')) {
        return new Response(
          JSON.stringify({
            available: true,
            has_providers: false,
            base_url: 'http://127.0.0.1:3425/v1',
            name: 'Magpie',
            driver: 'openai_responses',
            models: ['auto/deepseek-flash'],
            model_count: 1,
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify([]), { status: 200 });
    });

    useNexStore.setState({
      locale: 'en-US',
      providers: [],
      magpieDetect: null,
      magpieBannerDismissed: false,
    });

    render(<MagpieDetectBanner variant="workspace" />);
    expect(await screen.findByTestId('magpie-detect-banner-workspace')).toBeTruthy();

    fireEvent.click(screen.getByTestId('magpie-dismiss-btn'));
    expect(screen.queryByTestId('magpie-detect-banner-workspace')).toBeNull();
  });

  it('clears all models for a provider after confirmation and raises flash toast above modal overlays', async () => {
    const provider: ProviderRecord = {
      id: 'mp',
      name: 'MP',
      driver: 'openai_responses',
      base_url: 'http://127.0.0.1:3425/v1',
      api_key: 'magpie',
      proxy_mode: 'direct',
      enabled: true,
    };
    let serverModels: ModelMeta[] = [
      makeModel('mp', 'auto/deepseek-flash'),
      makeModel('mp', 'gpt-5.2'),
    ];
    let bulkDeleteCalls = 0;
    const origRefresh = useNexStore.getState().refreshInitialData;

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();
      if (url.includes('/api/v1/models?provider_id=mp') && method === 'DELETE') {
        bulkDeleteCalls++;
        const deleted = serverModels.length;
        serverModels = [];
        return new Response(JSON.stringify({ deleted, provider_id: 'mp' }), { status: 200 });
      }
      if (url.endsWith('/api/v1/models/lookup') && method === 'POST') {
        return new Response(
          JSON.stringify({
            found: true,
            meta: {
              ...makeModel('deepseek', 'deepseek-flash'),
              display_name: 'DeepSeek Flash',
            },
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify([]), { status: 200 });
    });

    try {
      useNexStore.setState({
        locale: 'en-US',
        mainView: 'settings',
        settingsSection: 'providers',
        providers: [provider],
        models: [...serverModels],
        refreshInitialData: async () => {
          useNexStore.setState({ models: [...serverModels] });
        },
      });

      render(<SettingsPage />);

      // 1. Metadata source modal preset URLs use text-ui-xs (not undefined text-ui-2xs)
      fireEvent.click(screen.getByTestId('settings-models-dev-source-btn'));
      const presetBtn = screen.getByTestId('settings-models-dev-preset-official');
      expect(presetBtn.innerHTML).not.toContain('text-ui-2xs');
      expect(presetBtn.innerHTML).toContain('text-ui-xs');
      fireEvent.click(screen.getByText('Cancel'));

      // 2. Fetching model info inside the Edit Model modal renders the flash toast above z-50 overlays (z-[70])
      fireEvent.click(screen.getByTestId('edit-model-auto/deepseek-flash'));
      fireEvent.click(screen.getByText('Fetch model info'));
      const toast = await screen.findByTestId('settings-flash-toast');
      expect(toast.className).toContain('z-[70]');
      expect(toast.textContent).toContain('deepseek-flash');
      fireEvent.click(screen.getByText('Cancel'));

      // 3. Clear all models opens confirmation modal and deletes all models for the provider
      fireEvent.click(screen.getByTestId('clear-all-models-btn'));
      expect(screen.getByTestId('confirm-clear-models-modal')).toBeTruthy();
      fireEvent.click(screen.getByTestId('confirm-clear-models-btn'));

      await waitFor(() => {
        expect(bulkDeleteCalls).toBe(1);
        expect(screen.queryByTestId('settings-model-item-auto/deepseek-flash')).toBeNull();
        expect(screen.queryByTestId('settings-model-item-gpt-5.2')).toBeNull();
        expect(screen.queryByTestId('clear-all-models-btn')).toBeNull();
      });
    } finally {
      useNexStore.setState({
        mainView: 'workspace',
        refreshInitialData: origRefresh,
      });
    }
  });
});
