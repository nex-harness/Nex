import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { useNexStore } from '../core/store';
import type { SystemPerformanceResponse } from '../core/types';
import { SettingsPage } from '../features/SettingsPage';
import { hostBridge } from '../host/bridge';

function makePerfPayload(overrides?: Partial<SystemPerformanceResponse>): SystemPerformanceResponse {
  return {
    sampled_at: Date.now(),
    server: {
      version: '0.16.0',
      build_sha: 'abc1234',
      deployment_mode: 'standalone',
      connected_clients: 2,
      online_runners: 2,
      total_runners: 3,
      running_sessions: 1,
      total_sessions: 5,
      active_ptys: 1,
      active_browsers: 0,
      active_computers: 0,
      metrics: {
        timestamp_ms: Date.now(),
        pid: 1001,
        hostname: 'nex-srv',
        os: 'linux',
        arch: 'amd64',
        go_version: 'go1.27.4',
        uptime_sec: 3665,
        cpu_cores: 8,
        process_cpu_pct: 4.2,
        process_rss_bytes: 120 * 1024 * 1024,
        open_fds: 48,
        go_heap_alloc_bytes: 42 * 1024 * 1024,
        go_heap_inuse_bytes: 54 * 1024 * 1024,
        go_heap_sys_bytes: 64 * 1024 * 1024,
        go_stack_inuse_bytes: 2 * 1024 * 1024,
        go_sys_bytes: 96 * 1024 * 1024,
        goroutines: 85,
        num_gc: 14,
        host_cpu_pct: 22.5,
        host_mem_total_bytes: 16 * 1024 * 1024 * 1024,
        host_mem_used_bytes: 6 * 1024 * 1024 * 1024,
        host_mem_avail_bytes: 10 * 1024 * 1024 * 1024,
        host_load_1: 1.25,
        host_load_5: 1.1,
        host_load_15: 0.95,
      },
    },
    runners: [
      {
        id: 'run_worker_1',
        name: 'Build Mac',
        hostname: 'mac-mini',
        os: 'darwin',
        arch: 'arm64',
        version: '0.16.0',
        status: 'online',
        latency_ms: 12,
        active_turns: 1,
        active_sessions: 2,
        active_ptys: 1,
        active_browsers: 0,
        metrics: {
          timestamp_ms: Date.now(),
          pid: 2002,
          hostname: 'mac-mini',
          os: 'darwin',
          arch: 'arm64',
          go_version: 'go1.27.4',
          uptime_sec: 7200,
          cpu_cores: 10,
          process_cpu_pct: 8.5,
          process_rss_bytes: 180 * 1024 * 1024,
          child_process_count: 2,
          child_rss_bytes: 240 * 1024 * 1024,
          child_cpu_pct: 5.5,
          top_children: [
            { pid: 2100, name: 'node', rss_bytes: 190 * 1024 * 1024, cpu_pct: 4.5 },
            { pid: 2101, name: 'zsh', rss_bytes: 50 * 1024 * 1024, cpu_pct: 1.0 },
          ],
          go_heap_alloc_bytes: 60 * 1024 * 1024,
          go_heap_inuse_bytes: 70 * 1024 * 1024,
          go_heap_sys_bytes: 80 * 1024 * 1024,
          go_stack_inuse_bytes: 2 * 1024 * 1024,
          go_sys_bytes: 110 * 1024 * 1024,
          goroutines: 112,
          num_gc: 28,
          host_cpu_pct: 31.0,
          host_mem_total_bytes: 32 * 1024 * 1024 * 1024,
          host_mem_used_bytes: 18 * 1024 * 1024 * 1024,
          host_mem_avail_bytes: 14 * 1024 * 1024 * 1024,
        },
      },
      {
        id: 'run_legacy',
        name: 'Legacy Box',
        hostname: 'legacy-host',
        os: 'linux',
        arch: 'amd64',
        version: '0.10.0',
        status: 'online',
        unsupported: true,
        active_turns: 0,
        active_sessions: 0,
        active_ptys: 0,
        active_browsers: 0,
      },
      {
        id: 'run_offline',
        name: 'Sleepy Laptop',
        hostname: 'laptop',
        os: 'darwin',
        arch: 'arm64',
        version: '0.16.0',
        status: 'offline',
        last_seen_at: Date.now() - 600_000,
        active_turns: 0,
        active_sessions: 0,
        active_ptys: 0,
        active_browsers: 0,
      },
    ],
    ...overrides,
  };
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('Settings Performance panel', () => {
  it('renders server, remote desktop host, and runners with child processes, filters, and GC actions', async () => {
    const perfPayload = makePerfPayload();
    const gcCalls: Array<{ target?: string; runner_id?: string }> = [];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes('/api/v1/system/performance/gc')) {
        const body = JSON.parse(String(init?.body || '{}'));
        gcCalls.push(body);
        return new Response(
          JSON.stringify({
            ok: true,
            metrics: { ...perfPayload.server.metrics, go_heap_alloc_bytes: 28 * 1024 * 1024 },
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.includes('/api/v1/system/performance')) {
        return new Response(JSON.stringify(perfPayload), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(JSON.stringify({}), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    });

    vi.spyOn(hostBridge, 'getRuntimeMetrics').mockResolvedValue({
      mode: 'remote',
      platform: 'darwin',
      form_factor: 'desktop',
      version: '0.16.0',
      metrics: {
        ...perfPayload.server.metrics,
        pid: 9009,
        hostname: 'macbook-pro',
        os: 'darwin',
        arch: 'arm64',
        process_rss_bytes: 150 * 1024 * 1024,
        go_mem_limit_bytes: 512 * 1024 * 1024,
      },
    });
    const hostGCSpy = vi.spyOn(hostBridge, 'triggerHostGC').mockResolvedValue({
      mode: 'remote',
      platform: 'darwin',
      form_factor: 'desktop',
      version: '0.16.0',
      metrics: {
        ...perfPayload.server.metrics,
        pid: 9009,
        go_heap_alloc_bytes: 20 * 1024 * 1024,
      },
    });

    useNexStore.setState({
      locale: 'zh-CN',
      mainView: 'settings',
      settingsSection: 'performance',
    });

    render(<SettingsPage />);

    expect(screen.getByTestId('settings-nav-performance')).toBeTruthy();

    await waitFor(() => {
      expect(screen.getByTestId('perf-server-card')).toBeTruthy();
      expect(screen.getByTestId('perf-desktop-card')).toBeTruthy();
      expect(screen.getByTestId('perf-runner-card-run_worker_1')).toBeTruthy();
      expect(screen.getByTestId('perf-runner-card-run_legacy')).toBeTruthy();
      expect(screen.getByTestId('perf-runner-card-run_offline')).toBeTruthy();
    });

    // Expand child processes on Build Mac runner
    fireEvent.click(screen.getByText(/2 个子进程/));
    expect(screen.getByText('node')).toBeTruthy();
    expect(screen.getByText('zsh')).toBeTruthy();

    // Filter to offline runners only
    fireEvent.click(screen.getByTestId('perf-filter-offline'));
    expect(screen.queryByTestId('perf-runner-card-run_worker_1')).toBeNull();
    expect(screen.getByTestId('perf-runner-card-run_offline')).toBeTruthy();

    // Restore all runners and trigger GC on Server, Desktop, and Runner
    fireEvent.click(screen.getByTestId('perf-filter-all'));
    fireEvent.click(screen.getByTestId('perf-gc-server-btn'));
    fireEvent.click(screen.getByTestId('perf-gc-desktop-btn'));
    fireEvent.click(screen.getByTestId('perf-gc-runner-run_worker_1'));

    await waitFor(() => {
      expect(gcCalls).toContainEqual({ target: 'server' });
      expect(gcCalls).toContainEqual({ target: 'runner', runner_id: 'run_worker_1' });
      expect(hostGCSpy).toHaveBeenCalledTimes(1);
    });
  });

  it('merges Desktop and Server into a single All-in-One card when embedded', async () => {
    const perfPayload = makePerfPayload({
      server: {
        ...makePerfPayload().server,
        deployment_mode: 'desktop_embedded',
      },
    });

    vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response(JSON.stringify(perfPayload), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    );
    vi.spyOn(hostBridge, 'getRuntimeMetrics').mockResolvedValue({
      mode: 'local',
      platform: 'darwin',
      form_factor: 'desktop',
      version: '0.16.0',
      metrics: perfPayload.server.metrics,
    });

    useNexStore.setState({
      locale: 'en-US',
      mainView: 'settings',
      settingsSection: 'performance',
    });

    render(<SettingsPage />);

    await waitFor(() => {
      expect(screen.getByTestId('perf-server-card')).toBeTruthy();
    });
    expect(screen.queryByTestId('perf-desktop-card')).toBeNull();
    expect(screen.getByText('Desktop & Embedded Server')).toBeTruthy();
  });
});
