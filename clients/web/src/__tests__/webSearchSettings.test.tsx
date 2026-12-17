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

  it('only treats DeepSeek official OpenAI-compatible hosts as Search API capable', () => {
    expect(isDeepSeekOfficialBaseURL('https://api.deepseek.com')).toBe(true);
    expect(isDeepSeekOfficialBaseURL('https://api.deepseek.com/v1')).toBe(true);
    expect(isDeepSeekOfficialBaseURL('https://api.deepseek.com/v1/')).toBe(true);
    expect(isDeepSeekOfficialBaseURL('http://api.deepseek.com/v1')).toBe(false);
    expect(isDeepSeekOfficialBaseURL('https://chat.deepseek.com')).toBe(false);
    expect(isDeepSeekOfficialBaseURL('https://api.deepseek.com/anthropic')).toBe(false);
    expect(isDeepSeekOfficialBaseURL('https://api.deepseek.com/beta')).toBe(false);
    expect(isDeepSeekOfficialBaseURL('https://OpenRouter.ai/api/v1')).toBe(false);
    expect(isDeepSeekOfficialBaseURL('https://deepseek-proxy.example.com/v1')).toBe(false);
    expect(isDeepSeekOfficialBaseURL('')).toBe(false);
  });

  it('persists the backend selection, filters unusable providers, and avoids keystroke status spam', async () => {
    const putBodies: Array<Record<string, unknown>> = [];
    let statusCalls = 0;
    const basePrefs = useNexStore.getState().preferences;
    let currentPrefs: Record<string, unknown> = { ...basePrefs, web_search_backend: 'auto', web_search_provider_id: '' };
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      const method = (init?.method || 'GET').toUpperCase();
      const okJson = (data: unknown) =>
        new Response(JSON.stringify(data), { status: 200, headers: { 'Content-Type': 'application/json' } });
      if (url.includes('/api/v1/preferences') && method === 'PUT') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        putBodies.push(body);
        currentPrefs = { ...currentPrefs, ...body };
        return okJson(currentPrefs);
      }
      if (url.includes('/api/v1/preferences')) {
        return okJson(currentPrefs);
      }
      if (url.includes('/api/v1/websearch/status')) {
        statusCalls++;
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
          api_key: 'sk-ds',
          proxy_mode: 'direct',
          enabled: true,
        },
        {
          id: 'ds_proxy',
          name: 'DeepSeek Proxy',
          driver: 'openai_chat',
          base_url: 'https://api.deepseek.com',
          api_key: '',
          proxy_mode: 'server_proxy',
          enabled: true,
        },
        {
          id: 'ds_nokey',
          name: 'DeepSeek Keyless',
          driver: 'openai_chat',
          base_url: 'https://api.deepseek.com/v1',
          api_key: '',
          proxy_mode: 'direct',
          enabled: true,
        },
        {
          id: 'ds_anthropic',
          name: 'DeepSeek Anthropic',
          driver: 'anthropic',
          base_url: 'https://api.deepseek.com/v1',
          api_key: 'sk-ds',
          proxy_mode: 'direct',
          enabled: true,
        },
        {
          id: 'or',
          name: 'OpenRouter',
          driver: 'openai_chat',
          base_url: 'https://openrouter.ai/api/v1',
          api_key: 'sk-or',
          proxy_mode: 'direct',
          enabled: true,
        },
      ],
    });

    render(<SettingsPage />);

    // The effective-backend row comes from the Server, so auto-discovery is visible.
    await waitFor(() => expect(screen.getByTestId('websearch-effective')).toBeTruthy());
    expect(screen.getByTestId('websearch-effective').textContent).toContain('DeepSeek official search (DeepSeek)');

    // Only usable DeepSeek official providers (keyed direct or server_proxy, non-anthropic) appear.
    fireEvent.change(screen.getByTestId('websearch-backend-select'), { target: { value: 'deepseek' } });
    expect(putBodies.some((b) => b.web_search_backend === 'deepseek')).toBe(true);

    const providerSelect = screen.getByTestId('websearch-provider-select') as HTMLSelectElement;
    const optionValues = Array.from(providerSelect.options).map((o) => o.value);
    expect(optionValues).toEqual(['', 'ds', 'ds_proxy']);

    fireEvent.change(providerSelect, { target: { value: 'ds' } });
    expect(putBodies.some((b) => b.web_search_provider_id === 'ds')).toBe(true);

    // Typing in SearXNG URL must not fire /api/v1/websearch/status on every keystroke before blur.
    fireEvent.change(screen.getByTestId('websearch-backend-select'), { target: { value: 'searxng' } });
    await waitFor(() => expect(screen.getByTestId('websearch-searx-url-input')).toBeTruthy());
    const callsBeforeType = statusCalls;
    const input = screen.getByTestId('websearch-searx-url-input') as HTMLInputElement;
    fireEvent.change(input, { target: { value: 'http://127.0.0.1:8080/search' } });
    expect(statusCalls).toBe(callsBeforeType);
    fireEvent.blur(input);
    await waitFor(() => expect(putBodies.some((b) => b.web_search_searx_url === 'http://127.0.0.1:8080/search')).toBe(true));
  });

  it('warns when a bound DeepSeek provider was deleted', async () => {
    const basePrefs = useNexStore.getState().preferences;
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      const okJson = (data: unknown) =>
        new Response(JSON.stringify(data), { status: 200, headers: { 'Content-Type': 'application/json' } });
      if (url.includes('/api/v1/websearch/status')) {
        return okJson({ configured_backend: 'deepseek', backend: 'auto' });
      }
      return okJson([]);
    });

    useNexStore.setState({
      locale: 'en-US',
      mainView: 'settings',
      settingsSection: 'websearch',
      preferences: { ...basePrefs, web_search_backend: 'deepseek', web_search_provider_id: 'deleted_ds' },
      providers: [],
    });

    render(<SettingsPage />);
    await waitFor(() => expect(screen.getByTestId('websearch-provider-warning')).toBeTruthy());
    expect(screen.getByTestId('websearch-provider-warning').textContent).toContain('deleted_ds');
  });
});
