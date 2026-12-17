import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { useNexStore } from '../core/store';
import { SettingsPage } from '../features/SettingsPage';
import { isDeepSeekOfficialBaseURL } from '../features/SettingsWebSearch';

describe('web search settings', () => {
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it('only treats DeepSeek official hosts as Search API capable', () => {
    expect(isDeepSeekOfficialBaseURL('https://api.deepseek.com')).toBe(true);
    expect(isDeepSeekOfficialBaseURL('https://api.deepseek.com/v1')).toBe(true);
    expect(isDeepSeekOfficialBaseURL('https://OpenRouter.ai/api/v1')).toBe(false);
    expect(isDeepSeekOfficialBaseURL('https://deepseek-proxy.example.com/v1')).toBe(false);
    expect(isDeepSeekOfficialBaseURL('')).toBe(false);
  });

  it('persists the backend selection and binds a DeepSeek official provider', async () => {
    const putBodies: Array<Record<string, unknown>> = [];
    const basePrefs = useNexStore.getState().preferences;
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      const method = (init?.method || 'GET').toUpperCase();
      const okJson = (data: unknown) =>
        new Response(JSON.stringify(data), { status: 200, headers: { 'Content-Type': 'application/json' } });
      if (url.includes('/api/v1/preferences') && method === 'PUT') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        putBodies.push(body);
        return okJson(body);
      }
      if (url.includes('/api/v1/preferences')) {
        return okJson(basePrefs);
      }
      if (url.includes('/api/v1/websearch/status')) {
        return okJson({ configured_backend: 'auto', backend: 'deepseek', provider_id: 'ds', provider_name: 'DeepSeek' });
      }
      return okJson([]);
    });

    useNexStore.setState({
      locale: 'en-US',
      mainView: 'settings',
      settingsSection: 'websearch',
      preferences: { ...basePrefs, web_search_backend: 'auto', web_search_provider_id: '' },
      providers: [
        {
          id: 'ds',
          name: 'DeepSeek',
          driver: 'openai_chat',
          base_url: 'https://api.deepseek.com/v1',
          api_key: '',
          proxy_mode: 'direct',
          enabled: true,
        },
        {
          id: 'or',
          name: 'OpenRouter',
          driver: 'openai_chat',
          base_url: 'https://openrouter.ai/api/v1',
          api_key: '',
          proxy_mode: 'direct',
          enabled: true,
        },
      ],
    });

    render(<SettingsPage />);

    // The effective-backend row comes from the Server, so auto-discovery is visible.
    await waitFor(() => expect(screen.getByTestId('websearch-effective')).toBeTruthy());
    expect(screen.getByTestId('websearch-effective').textContent).toContain('DeepSeek official search (DeepSeek)');

    // Only the DeepSeek official provider is selectable once the deepseek backend is active.
    fireEvent.change(screen.getByTestId('websearch-backend-select'), { target: { value: 'deepseek' } });
    expect(putBodies.some((b) => b.web_search_backend === 'deepseek')).toBe(true);

    const providerSelect = screen.getByTestId('websearch-provider-select') as HTMLSelectElement;
    const optionValues = Array.from(providerSelect.options).map((o) => o.value);
    expect(optionValues).toEqual(['', 'ds']);

    fireEvent.change(providerSelect, { target: { value: 'ds' } });
    expect(putBodies.some((b) => b.web_search_provider_id === 'ds')).toBe(true);
  });
});
