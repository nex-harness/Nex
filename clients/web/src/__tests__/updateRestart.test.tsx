import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { useNexStore } from '../core/store';
import { ServerRestartOverlay, probeServerHealth } from '../features/ServerRestartOverlay';
import { UpdateBanner } from '../features/UpdateBanner';

afterEach(() => {
  cleanup();
  useNexStore.setState({
    appUpdate: null,
    updateBannerDismissed: false,
    serverRestarting: false,
    locale: 'zh-CN',
  });
});

describe('Server restart loading flow', () => {
  it('treats 502 responses as not ready and only accepts ok health JSON', async () => {
    const origFetch = globalThis.fetch;
    globalThis.fetch = vi
      .fn()
      .mockResolvedValueOnce(new Response('Bad Gateway', { status: 502 }))
      .mockResolvedValueOnce(new Response(JSON.stringify({ ok: false }), { status: 200 }))
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ ok: true, version: 'v0.11.0-local' }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        }),
      ) as typeof fetch;
    try {
      expect(await probeServerHealth()).toBe(false);
      expect(await probeServerHealth()).toBe(false);
      expect(await probeServerHealth()).toBe(true);
    } finally {
      globalThis.fetch = origFetch;
    }
  });

  it('shows a loading overlay, keeps polling while the server is down, then reloads once healthy', async () => {
    useNexStore.setState({ locale: 'zh-CN' });
    const probe = vi
      .fn<() => Promise<boolean>>()
      .mockResolvedValueOnce(false)
      .mockResolvedValueOnce(false)
      .mockResolvedValueOnce(true);
    const onReload = vi.fn();

    render(
      <ServerRestartOverlay
        probe={probe}
        onReload={onReload}
        initialDelayMs={5}
        pollIntervalMs={5}
        timeoutMs={500}
      />,
    );

    const overlay = screen.getByTestId('server-restart-overlay');
    expect(overlay.textContent).toContain('服务正在重启');
    expect(overlay.textContent).toContain('恢复后页面会自动刷新');

    await waitFor(() => expect(onReload).toHaveBeenCalledTimes(1));
    expect(probe).toHaveBeenCalledTimes(3);
  });

  it('shows timeout actions after waiting too long and supports retry recovery or manual reload', async () => {
    useNexStore.setState({ locale: 'zh-CN' });
    const probe = vi.fn<() => Promise<boolean>>().mockResolvedValue(false);
    const onReload = vi.fn();

    render(
      <ServerRestartOverlay
        probe={probe}
        onReload={onReload}
        initialDelayMs={5}
        pollIntervalMs={5}
        timeoutMs={30}
      />,
    );

    const retryBtn = await screen.findByTestId('server-restart-retry-btn');
    expect(screen.getByTestId('server-restart-overlay').textContent).toContain('服务重启时间超出预期');
    expect(onReload).not.toHaveBeenCalled();

    // Retry resumes polling and auto-reloads once the server answers healthy
    probe.mockResolvedValue(true);
    fireEvent.click(retryBtn);
    await waitFor(() => expect(onReload).toHaveBeenCalledTimes(1));
  });

  it('shows the restart overlay after applying a staged server build instead of reloading into a 502', async () => {
    const origFetch = globalThis.fetch;
    const calls: string[] = [];
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      calls.push(`${init?.method || 'GET'} ${url}`);
      if (url.includes('/api/v1/updates/apply-staged') && init?.method === 'POST') {
        return new Response(JSON.stringify({ ok: true, restarting: true }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.includes('/api/v1/health')) {
        return new Response('Bad Gateway', { status: 502 });
      }
      return new Response(JSON.stringify({}), { status: 200 });
    }) as typeof fetch;

    try {
      useNexStore.setState({
        locale: 'zh-CN',
        updateBannerDismissed: false,
        serverRestarting: false,
        appUpdate: {
          checked_at: Date.now(),
          release_url: '',
          latest_version: 'v0.11.0-local',
          server_version: 'v0.11.0-local',
          server_is_dev: true,
          server_has_update: false,
          staged_server_update: true,
          staged_version: 'v0.11.0-local',
          staged_build_sha: '4ae5470',
        },
      });

      render(<UpdateBanner />);
      expect(screen.getByTestId('staged-deploy-banner').textContent).toContain('4ae5470');

      await act(async () => {
        fireEvent.click(screen.getByTestId('apply-staged-deploy-btn'));
      });

      await waitFor(() => expect(screen.getByTestId('server-restart-overlay')).toBeTruthy());
      expect(useNexStore.getState().serverRestarting).toBe(true);
      expect(calls.some((c) => c.startsWith('POST ') && c.includes('/api/v1/updates/apply-staged'))).toBe(true);
      // The banner is replaced by the loading overlay, never a fixed-delay reload.
      expect(screen.queryByTestId('staged-deploy-banner')).toBeNull();
    } finally {
      globalThis.fetch = origFetch;
    }
  });

  it('shows the restart overlay after triggering server self-update', async () => {
    const origFetch = globalThis.fetch;
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/api/v1/updates/self-update') && init?.method === 'POST') {
        return new Response(JSON.stringify({ ok: true, restarting: true }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.includes('/api/v1/health')) {
        return new Response('Bad Gateway', { status: 502 });
      }
      return new Response(JSON.stringify({}), { status: 200 });
    }) as typeof fetch;

    try {
      useNexStore.setState({
        locale: 'zh-CN',
        updateBannerDismissed: false,
        serverRestarting: false,
        appUpdate: {
          checked_at: Date.now(),
          release_url: '',
          latest_version: 'v0.12.0',
          server_version: 'v0.11.0',
          server_is_dev: false,
          server_has_update: true,
          server_can_self_update: true,
          client_has_update: false,
        },
      });

      render(<UpdateBanner />);
      await act(async () => {
        fireEvent.click(screen.getByTestId('update-banner-server-self-update-btn'));
      });
      await waitFor(() => expect(screen.getByTestId('server-restart-overlay')).toBeTruthy());
      expect(useNexStore.getState().serverRestarting).toBe(true);
    } finally {
      globalThis.fetch = origFetch;
    }
  });
});
