import { describe, it, expect, beforeEach, vi } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { MCPManagerSection } from '../features/SettingsMCP';
import { useNexStore } from '../core/store';

describe('SettingsMCP auto-discovered .mcp.json controls', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    useNexStore.setState({
      locale: 'en-US',
      mcpServers: [],
      runners: [
        {
          id: 'run_1',
          name: 'MacBook',
          hostname: 'mac',
          os: 'darwin',
          arch: 'arm64',
          shell: 'zsh',
          version: '1.0.0',
          tags: [],
          status: 'online',
          last_seen_at: 1,
          synced_config_rev: 1,
          workspace_default: '/Users/dev/app',
          auto_update: false,
        },
      ],
      sessions: [],
      recentWorkspaces: [{ runnerId: 'run_1', path: '/Users/dev/app' }],
      selectedRunnerId: 'run_1',
      selectedWorkspacePath: '/Users/dev/app',
    });
  });

  it('allows changing exposure, toggling visibility, probing tools, and importing discovered .mcp.json servers', async () => {
    let currentExposure = 'codemode';
    let currentEnabled = true;
    const visibilityCalls: Array<Record<string, unknown>> = [];
    const probeCalls: Array<Record<string, unknown>> = [];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes('/api/v1/mcp/discover')) {
        return new Response(
          JSON.stringify({
            servers: [
              {
                name: 'easyeda-gateway',
                transport: 'http',
                host_mode: 'runner_local',
                url: 'http://127.0.0.1:49800/mcp',
                exposure: currentExposure,
                scope: 'global',
                enabled: currentEnabled,
                source: 'user',
                source_path: '/Users/dev/.nex/mcp.json',
                source_root: '~/.nex/mcp.json',
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.endsWith('/api/v1/mcp/easyeda-gateway/visibility') && init?.method === 'PUT') {
        const body = JSON.parse(String(init.body || '{}')) as { exposure?: string; enabled?: boolean };
        visibilityCalls.push(body);
        if (body.exposure) currentExposure = body.exposure;
        if (typeof body.enabled === 'boolean') currentEnabled = body.enabled;
        return new Response(JSON.stringify({ name: 'easyeda-gateway', discovered: true }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.endsWith('/api/v1/mcp/easyeda-gateway/test') && init?.method === 'POST') {
        const body = JSON.parse(String(init.body || '{}')) as Record<string, unknown>;
        probeCalls.push(body);
        return new Response(
          JSON.stringify({
            discovered: true,
            probe: {
              name: 'easyeda-gateway',
              status: 'connected',
              tool_count: 2,
              latency_ms: 15,
              tools: [
                { name: 'eda_project', full_name: 'easyeda-gateway.eda_project', description: 'Inspect project', read_only: true },
                { name: 'eda_pcb', full_name: 'easyeda-gateway.eda_pcb', description: 'Edit PCB', read_only: false },
              ],
            },
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response('[]', { status: 200, headers: { 'Content-Type': 'application/json' } });
    });

    const onFlash = vi.fn();
    render(<MCPManagerSection onFlash={onFlash} />);

    // 1. Wait for discovered server row and verify exposure select defaults to codemode
    const expSelect = (await screen.findByTestId('mcp-discovered-exposure-easyeda-gateway')) as HTMLSelectElement;
    expect(expSelect.value).toBe('codemode');

    // 2. Switch exposure to direct
    fireEvent.change(expSelect, { target: { value: 'direct' } });
    await waitFor(() => {
      expect(visibilityCalls).toHaveLength(1);
      expect(visibilityCalls[0]).toEqual({ exposure: 'direct' });
      expect((screen.getByTestId('mcp-discovered-exposure-easyeda-gateway') as HTMLSelectElement).value).toBe('direct');
    });

    // 3. Toggle global visibility off
    const toggle = screen.getByRole('switch', { name: 'easyeda-gateway visibility' });
    fireEvent.click(toggle);
    await waitFor(() => {
      expect(visibilityCalls).toHaveLength(2);
      expect(visibilityCalls[1]).toMatchObject({ scope_target: 'global', enabled: false });
    });

    // 4. Click Test -> probes discovered server, displays tool count, and turns status dot green even while global toggle is off
    fireEvent.click(screen.getByTestId('mcp-discovered-test-easyeda-gateway'));
    await waitFor(() => {
      expect(probeCalls).toHaveLength(1);
      const row = screen.getByTestId('mcp-discovered-easyeda-gateway');
      expect(row.textContent).toContain('2 tools');
      const dot = row.querySelector('span[title="Connected"]');
      expect(dot).toBeTruthy();
      expect(dot?.className).toContain('bg-emerald-500');
    });

    // 5. Click Import -> opens Install MCP modal pre-filled with server details
    fireEvent.click(screen.getByTestId('mcp-discovered-import-easyeda-gateway'));
    const modal = await screen.findByTestId('mcp-install-modal');
    expect(modal.textContent).toContain('Install MCP Server');
    expect((modal.querySelector('input[value="easyeda-gateway"]') as HTMLInputElement)?.value).toBe('easyeda-gateway');
  });
});
