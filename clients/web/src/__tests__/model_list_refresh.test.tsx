import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { ModelMeta, ProviderRecord } from '../core/types';
import { useNexStore } from '../core/store';
import { SettingsPage } from '../features/SettingsPage';

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

function makeModel(providerId: string, id: string): ModelMeta {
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
    supports_reasoning: false,
    supports_caching: false,
    pricing: {
      input_per_1m: 0,
      output_per_1m: 0,
      cache_read_per_1m: 0,
      cache_write_per_1m: 0,
    },
  };
}

describe('SettingsPage provider model list refresh', () => {
  it('immediately shows a model again after deleting it and re-adding it via fetch remote', async () => {
    const provider: ProviderRecord = {
      id: 'p1',
      name: 'OpenAI Proxy',
      driver: 'openai_responses',
      base_url: 'https://api.example.com/v1',
      api_key: 'sk-test',
      proxy_mode: 'direct',
      enabled: true,
    };
    let serverModels: ModelMeta[] = [makeModel('p1', 'gpt-5'), makeModel('p1', 'gpt-4o')];
    const origRefresh = useNexStore.getState().refreshInitialData;

    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();
      if (url.includes('/api/v1/models/gpt-5') && method === 'DELETE') {
        serverModels = serverModels.filter((m) => !(m.provider_id === 'p1' && m.id === 'gpt-5'));
        return new Response(JSON.stringify({ deleted: 'gpt-5' }), { status: 200 });
      }
      if (url.endsWith('/api/v1/models/fetch-remote') && method === 'POST') {
        return new Response(
          JSON.stringify({
            models: ['gpt-5', 'gpt-4o'],
            matched_meta: {
              'gpt-5': makeModel('p1', 'gpt-5'),
            },
          }),
          { status: 200 },
        );
      }
      if (url.endsWith('/api/v1/models') && method === 'POST') {
        const body = JSON.parse(String(init?.body || '[]')) as ModelMeta | ModelMeta[];
        const batch = Array.isArray(body) ? body : [body];
        for (const item of batch) {
          serverModels = [
            ...serverModels.filter((m) => !(m.provider_id === item.provider_id && m.id === item.id)),
            {
              ...makeModel(item.provider_id, item.id),
              ...item,
              pricing: item.pricing || makeModel(item.provider_id, item.id).pricing,
            },
          ];
        }
        return new Response(JSON.stringify({ saved: batch.length }), { status: 200 });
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

      // Initially both models are visible
      expect(screen.getByTestId('settings-model-item-gpt-5')).toBeTruthy();
      expect(screen.getByTestId('settings-model-item-gpt-4o')).toBeTruthy();

      // Delete gpt-5
      const gpt5Row = screen.getByTestId('settings-model-item-gpt-5');
      const deleteBtn = gpt5Row.querySelector('button[aria-label="Delete model"]') as HTMLButtonElement;
      expect(deleteBtn).toBeTruthy();
      fireEvent.click(deleteBtn);

      await waitFor(() => {
        expect(screen.queryByTestId('settings-model-item-gpt-5')).toBeNull();
      });

      // Fetch from /v1/models and add gpt-5 back
      fireEvent.click(screen.getByText('Fetch from /v1/models'));
      const remoteCheckbox = await screen.findByLabelText('gpt-5');
      fireEvent.click(remoteCheckbox);
      fireEvent.click(screen.getByText('Add selected models'));

      // gpt-5 must immediately reappear in the list without a page reload
      await waitFor(() => {
        expect(screen.getByTestId('settings-model-item-gpt-5')).toBeTruthy();
      });
      expect(fetchSpy).toHaveBeenCalledWith(
        expect.stringContaining('/api/v1/models'),
        expect.objectContaining({ method: 'POST' }),
      );
    } finally {
      useNexStore.setState({
        mainView: 'workspace',
        providers: [],
        models: [],
        refreshInitialData: origRefresh,
      });
    }
  });
});
