import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { useNexStore } from '../core/store';
import { SettingsPage } from '../features/SettingsPage';

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('SettingsPage models.dev metadata source modal', () => {
  it('hides the metadata URL input behind a modal with CDN presets and manual sync', async () => {
    const origRefresh = useNexStore.getState().refreshInitialData;
    const origPrefs = useNexStore.getState().preferences;
    const savedBodies: Array<Record<string, unknown>> = [];
    let syncCalls = 0;

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();
      if (url.endsWith('/api/v1/preferences') && method === 'PUT') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        savedBodies.push(body);
        return new Response(JSON.stringify(body), { status: 200 });
      }
      if (url.endsWith('/api/v1/models/sync') && method === 'POST') {
        syncCalls++;
        return new Response(
          JSON.stringify({
            synced: 2,
            synced_count: 2,
            total_catalog: 10781,
            fallback: false,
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
        preferences: { ...origPrefs, models_dev_url: '' },
        refreshInitialData: async () => {},
      });

      render(<SettingsPage />);

      // Inline URL bar is gone; only the button is shown
      expect(screen.queryByTestId('settings-models-dev-url')).toBeNull();
      expect(screen.queryByTestId('settings-models-dev-modal')).toBeNull();

      // Open modal
      fireEvent.click(screen.getByTestId('settings-models-dev-source-btn'));
      expect(screen.getByTestId('settings-models-dev-modal')).toBeTruthy();

      // Switch to Fastly CDN preset and save
      fireEvent.click(screen.getByTestId('settings-models-dev-preset-jsdelivr-fastly'));
      fireEvent.click(screen.getByTestId('settings-models-dev-save-btn'));

      await waitFor(() => {
        expect(screen.queryByTestId('settings-models-dev-modal')).toBeNull();
      });
      expect(savedBodies).toHaveLength(1);
      expect(savedBodies[0].models_dev_url).toBe(
        'https://fastly.jsdelivr.net/gh/symfony/models-dev@main/models-dev.json',
      );

      // Re-open, switch to Custom URL, enter mirror, and click Sync now
      fireEvent.click(screen.getByTestId('settings-models-dev-source-btn'));
      fireEvent.click(screen.getByTestId('settings-models-dev-preset-custom'));
      const urlInput = screen.getByTestId('settings-models-dev-url') as HTMLInputElement;
      fireEvent.change(urlInput, { target: { value: 'https://mirror.example.com/api.json' } });
      fireEvent.click(screen.getByTestId('settings-models-dev-sync-btn'));

      await waitFor(() => {
        expect(screen.getByTestId('settings-models-dev-sync-status').textContent).toContain('10781');
      });
      expect(syncCalls).toBe(1);
      expect(savedBodies[savedBodies.length - 1].models_dev_url).toBe(
        'https://mirror.example.com/api.json',
      );
    } finally {
      useNexStore.setState({
        mainView: 'workspace',
        preferences: origPrefs,
        refreshInitialData: origRefresh,
      });
    }
  });
});
