import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { useNexStore } from '../core/store';
import { RunnersSettingsSection } from '../features/SettingsRunners';

describe('SettingsRunners Server -> Runner Reverse Dial UI', () => {
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it('supports server_to_runner connection mode in SSH modal and manual reverse-dial target CRUD', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      const method = (init?.method || 'GET').toUpperCase();
      const okJson = (data: unknown) =>
        new Response(JSON.stringify(data), { status: 200, headers: { 'Content-Type': 'application/json' } });

      if (url.includes('/api/v1/runners/auth')) {
        return okJson({ pairing_secret: 'tok-spec21-abc', require_auth: true, env_managed: false });
      }
      if (url.includes('/api/v1/runners/identity')) {
        return okJson({
          node_id: 'srv_node_21',
          fingerprint: 'aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899',
          short_fingerprint: 'aabb:ccdd:eeff:0011',
          default_listen_port: 18090,
        });
      }
      if (url.includes('/api/v1/runners/reverse-targets') && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}')) as { name?: string; dial_addr?: string; expected_fp?: string };
        return okJson({
          id: 'rdt_manual_1',
          name: body.name || 'corp-gpu-1',
          dial_addr: body.dial_addr || '10.10.2.88:18090',
          expected_fp: body.expected_fp || '',
          enabled: true,
          last_status: 'connecting',
        });
      }
      if (url.includes('/api/v1/ssh/config-hosts')) return okJson([]);
      if (url.includes('/api/v1/remote/status')) return okJson({ status: { relays: [] } });
      if (url.includes('/api/v1/runners/reverse-targets')) return okJson([]);
      if (url.includes('/api/v1/ssh/targets')) return okJson([]);
      if (url.includes('/api/v1/runners')) return okJson([]);
      return okJson([]);
    });

    useNexStore.setState({
      locale: 'zh-CN',
      runners: [
        {
          id: 'run_airgap',
          name: 'Airgap-GPU',
          hostname: 'airgap-gpu',
          status: 'online',
          os: 'linux',
          arch: 'amd64',
          shell: '/bin/bash',
          version: '0.8.0',
          tags: [],
          workspace_default: '/home/ops/NexWorkspace',
          synced_config_rev: 1,
          last_seen_at: Date.now(),
        },
      ],
      sshTargets: [],
      reverseDialTargets: [
        {
          id: 'rdt_existing',
          name: 'Airgap-GPU',
          runner_id: 'run_airgap',
          dial_addr: '10.10.2.88:18090',
          expected_fp: '11223344556677889900',
          enabled: true,
          last_status: 'connected',
        },
      ],
    });

    const onFlash = vi.fn();
    render(<RunnersSettingsSection onFlash={onFlash} />);

    // 1. Runner badge + reverse dial target card rendered
    expect(screen.getByTestId('runner-reverse-dial-badge-run_airgap')).toBeTruthy();
    expect(screen.getByTestId('reverse-dial-targets-section')).toBeTruthy();
    expect(screen.getByTestId('reverse-dial-target-rdt_existing')).toBeTruthy();

    // 2. Open SSH modal -> open Advanced -> select server_to_runner -> verify port & dial_host_override inputs
    fireEvent.click(screen.getByTestId('add-ssh-server-btn'));
    expect(screen.getByTestId('ssh-server-modal')).toBeTruthy();
    fireEvent.click(screen.getByTestId('ssh-advanced-toggle'));

    const modeSelect = screen.getByTestId('ssh-target-connection-mode-select') as HTMLSelectElement;
    fireEvent.change(modeSelect, { target: { value: 'server_to_runner' } });
    expect(screen.getByTestId('ssh-target-listen-port-input')).toBeTruthy();
    expect(screen.getByTestId('ssh-target-dial-host-input')).toBeTruthy();

    // Close SSH modal
    fireEvent.mouseDown(screen.getByTestId('ssh-server-modal-backdrop'));

    // 3. Open Manual Join modal -> verify reverse listen command & add reverse dial target form
    fireEvent.click(screen.getByTestId('manual-join-btn'));
    await waitFor(() => {
      const cmd = screen.getByTestId('runner-reverse-listen-cmd').textContent || '';
      expect(cmd).toContain('-listen "0.0.0.0:18090"');
      expect(cmd).toContain('-server-fp "aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899"');
      expect(cmd).toContain('-token "tok-spec21-abc"');
    });

    fireEvent.change(screen.getByTestId('reverse-target-name-input'), { target: { value: 'corp-gpu-2' } });
    fireEvent.change(screen.getByTestId('reverse-target-addr-input'), { target: { value: '10.10.2.89:18090' } });
    fireEvent.click(screen.getByTestId('reverse-target-add-btn'));

    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        expect.stringContaining('/api/v1/runners/reverse-targets'),
        expect.objectContaining({ method: 'POST' }),
      );
    });
  });
});
