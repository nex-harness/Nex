import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { useNexStore } from '../core/store';
import { SessionImportModal } from '../features/SessionImportModal';
import { SkillImportModal } from '../features/SkillImportModal';

describe('SessionImportModal & SkillImportModal', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    useNexStore.setState({
      locale: 'en-US',
      runners: [
        {
          id: 'runner_1',
          name: 'Local Mac',
          status: 'online',
          os: 'darwin',
          arch: 'arm64',
          hostname: 'mac.local',
          workspace_default: '/work/nex',
        } as any,
      ],
      sessions: [],
      recentWorkspaces: [{ runnerId: 'runner_1', path: '/work/nex' }],
      selectedRunnerId: 'runner_1',
      selectedWorkspacePath: '/work/nex',
    });
  });

  it('discovers external Claude/Codex/Pi sessions, filters, and imports selected items', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes('/api/v1/sessions/external/discover')) {
        return new Response(
          JSON.stringify({
            runner_id: 'runner_1',
            sessions: [
              {
                id: 'c1',
                source: 'claude',
                file_path: '/Users/dev/.claude/projects/p/c1.jsonl',
                title: 'Claude Refactor Session',
                workspace_path: '/work/nex',
                model: 'claude-sonnet-4-6',
                message_count: 8,
                created_at: Date.now() - 3600_000,
                updated_at: Date.now() - 120_000,
                file_size: 4096,
              },
              {
                id: 'p1',
                source: 'pi',
                file_path: '/Users/dev/.pi/agent/sessions/p/p1.jsonl',
                title: 'Pi Tool Debugging',
                workspace_path: '/work/other',
                model: 'gpt-5',
                message_count: 12,
                created_at: Date.now() - 7200_000,
                updated_at: Date.now() - 60_000,
                file_size: 8192,
              },
              {
                id: 'z1',
                source: 'zcode',
                file_path: '/Users/dev/.zcode/cli/db/db.sqlite#sess_z1',
                title: 'ZCode SQLite Conversation',
                workspace_path: '/work/zproj',
                model: 'GLM-5.3-Flash',
                message_count: 4,
                created_at: Date.now() - 5000_000,
                updated_at: Date.now() - 30_000,
                file_size: 16384,
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.includes('/api/v1/sessions/import-external') && init?.method === 'POST') {
        const body = JSON.parse(String(init.body || '{}'));
        expect(body.items).toEqual([
          { source: 'pi', file_path: '/Users/dev/.pi/agent/sessions/p/p1.jsonl' },
        ]);
        return new Response(
          JSON.stringify({
            ok: true,
            imported_count: 1,
            failed_count: 0,
            sessions: [{ id: 'sess_imported_pi' }],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({}), { status: 200 });
    });
    vi.stubGlobal('fetch', fetchMock);

    const onClose = vi.fn();
    const onImported = vi.fn();

    render(
      <SessionImportModal
        open={true}
        defaultRunnerId="runner_1"
        onClose={onClose}
        onImported={onImported}
      />,
    );

    await waitFor(() => {
      expect(screen.getByTestId('external-session-row-claude-c1')).toBeTruthy();
      expect(screen.getByTestId('external-session-row-pi-p1')).toBeTruthy();
    });

    // Filter down to Pi only
    fireEvent.click(screen.getByTestId('session-import-filter-pi'));
    expect(screen.queryByTestId('external-session-row-claude-c1')).toBeNull();
    expect(screen.getByTestId('external-session-row-pi-p1')).toBeTruthy();

    // Select Pi session and click batch import
    fireEvent.click(screen.getByTestId('external-session-row-pi-p1'));
    fireEvent.click(screen.getByTestId('session-import-submit-btn'));

    await waitFor(() => {
      expect(onImported).toHaveBeenCalledWith('sess_imported_pi');
      expect(onClose).toHaveBeenCalled();
    });
  });

  it('discovers external skills and copies selected skills into project or global Nex directory', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes('/api/v1/skills/external')) {
        return new Response(
          JSON.stringify({
            runner_id: 'runner_1',
            skills: [
              {
                name: 'deploy-helper',
                dir_name: 'deploy-helper',
                description: 'Deploy safely',
                agent: 'pi',
                source_scope: 'user',
                source_kind: '~/.pi/agent/skills',
                source_path: '/Users/dev/.pi/agent/skills/deploy-helper',
                file_path: '/Users/dev/.pi/agent/skills/deploy-helper/SKILL.md',
                is_dir: true,
                has_scripts: true,
                exists_in_global: false,
                exists_in_workspace: false,
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.includes('/api/v1/skills/import') && init?.method === 'POST') {
        const body = JSON.parse(String(init.body || '{}'));
        expect(body.target_scope).toBe('workspace');
        expect(body.workspace_path).toBe('/work/nex');
        expect(body.overwrite).toBe(true);
        expect(body.items).toEqual([
          {
            source_path: '/Users/dev/.pi/agent/skills/deploy-helper',
            target_name: 'deploy-helper',
          },
        ]);
        return new Response(
          JSON.stringify({
            ok: true,
            result: {
              target_scope: 'workspace',
              target_dir: '/work/nex/.nex/skills',
              imported_count: 1,
              skipped_count: 0,
              failed_count: 0,
              items: [],
            },
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({}), { status: 200 });
    });
    vi.stubGlobal('fetch', fetchMock);

    const onClose = vi.fn();
    const onImported = vi.fn();
    const onFlash = vi.fn();

    render(
      <SkillImportModal
        open={true}
        defaultRunnerId="runner_1"
        defaultWorkspacePath="/work/nex"
        onClose={onClose}
        onImported={onImported}
        onFlash={onFlash}
      />,
    );

    await waitFor(() => {
      expect(screen.getByTestId('external-skill-row-pi-deploy-helper')).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId('external-skill-row-pi-deploy-helper'));
    fireEvent.click(screen.getByTestId('skill-import-overwrite-checkbox'));
    fireEvent.click(screen.getByTestId('skill-import-submit-btn'));

    await waitFor(() => {
      expect(onImported).toHaveBeenCalled();
      expect(onFlash).toHaveBeenCalled();
      expect(onClose).toHaveBeenCalled();
    });
  });

  it('uses Runner pill bar and DirectoryBrowserModal workspace picker (zero native selects) in SessionImportModal', async () => {
    const browseRunnerDirs = vi.fn(async (runnerId: string, dirPath?: string) => ({
      runner_id: runnerId,
      current_path: dirPath || '/work/m4',
      parent_path: '/work',
      home_path: '/Users/dev',
      entries: [
        { name: 'Nex-v3', path: '/work/m4/Nex-v3', is_dir: true },
      ],
    }));

    useNexStore.setState({
      runners: [
        {
          id: 'runner_1',
          name: 'Corp',
          status: 'online',
          os: 'linux',
          arch: 'amd64',
          hostname: 'corp.local',
          workspace_default: '/work/corp',
        } as any,
        {
          id: 'runner_2',
          name: 'M4',
          status: 'online',
          os: 'darwin',
          arch: 'arm64',
          hostname: 'm4.local',
          workspace_default: '/work/m4',
        } as any,
      ],
      recentWorkspaces: [
        { runnerId: 'runner_1', path: '/work/corp' },
        { runnerId: 'runner_2', path: '/work/m4' },
      ],
      selectedRunnerId: 'runner_1',
      selectedWorkspacePath: '/work/corp',
      browseRunnerDirs: browseRunnerDirs as any,
    });

    let lastImportPayload: any = null;
    const discoverUrls: string[] = [];
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes('/api/v1/sessions/external/discover')) {
        discoverUrls.push(url);
        return new Response(
          JSON.stringify({
            runner_id: 'runner_2',
            sessions: [
              {
                id: 'p2',
                source: 'pi',
                file_path: '/Users/dev/.pi/agent/sessions/p/p2.jsonl',
                title: 'Remote Pi Session',
                workspace_path: '/work/original',
                model: 'gpt-5',
                message_count: 5,
                created_at: Date.now() - 3600_000,
                updated_at: Date.now() - 60_000,
                file_size: 2048,
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.includes('/api/v1/sessions/import-external') && init?.method === 'POST') {
        lastImportPayload = JSON.parse(String(init.body || '{}'));
        return new Response(
          JSON.stringify({
            ok: true,
            imported_count: 1,
            failed_count: 0,
            sessions: [{ id: 'sess_imported_dir' }],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({}), { status: 200 });
    });
    vi.stubGlobal('fetch', fetchMock);

    const onClose = vi.fn();
    const onImported = vi.fn();

    const { container } = render(
      <SessionImportModal
        open={true}
        defaultRunnerId="runner_1"
        onClose={onClose}
        onImported={onImported}
      />,
    );

    // No native <select> elements anywhere in the modal
    expect(container.querySelectorAll('select').length).toBe(0);

    await waitFor(() => {
      expect(discoverUrls.some((u) => u.includes('runner_id=runner_1'))).toBe(true);
    });

    // Switch runner via custom RunnerPillBar
    fireEvent.click(screen.getByTestId('session-import-runner-pill-runner_2'));
    await waitFor(() => {
      expect(discoverUrls.some((u) => u.includes('runner_id=runner_2'))).toBe(true);
    });

    // Open project popover and click "Choose folder…" to open DirectoryBrowserModal
    fireEvent.click(screen.getByTestId('session-import-workspace-trigger'));
    expect(screen.getByTestId('session-import-workspace-menu')).toBeTruthy();
    fireEvent.click(screen.getByTestId('session-import-workspace-choose-folder-btn'));

    await waitFor(() => {
      expect(screen.getByTestId('directory-browser-modal')).toBeTruthy();
      expect(screen.getByTestId('dir-pick-Nex-v3')).toBeTruthy();
    });

    // Pick Nex-v3 inside DirectoryBrowserModal
    fireEvent.click(screen.getByTestId('dir-pick-Nex-v3'));
    await waitFor(() => {
      expect(screen.queryByTestId('directory-browser-modal')).toBeNull();
    });

    // Import selected session and verify chosen runner & workspace path are sent
    fireEvent.click(screen.getByTestId('external-session-row-pi-p2'));
    fireEvent.click(screen.getByTestId('session-import-submit-btn'));

    await waitFor(() => {
      expect(lastImportPayload).toMatchObject({
        runner_id: 'runner_2',
        target_runner_id: 'runner_2',
        workspace_path: '/work/m4/Nex-v3',
      });
      expect(onImported).toHaveBeenCalledWith('sess_imported_dir');
    });
  });

  it('uses Runner pill bar and WorkspacePicker (zero native selects) in SkillImportModal', async () => {
    useNexStore.setState({
      runners: [
        {
          id: 'runner_1',
          name: 'Local',
          status: 'online',
          os: 'darwin',
          arch: 'arm64',
          hostname: 'local',
          workspace_default: '/work/local',
        } as any,
        {
          id: 'runner_2',
          name: 'M4',
          status: 'online',
          os: 'darwin',
          arch: 'arm64',
          hostname: 'm4',
          workspace_default: '/work/m4',
        } as any,
      ],
      recentWorkspaces: [
        { runnerId: 'runner_1', path: '/work/local' },
        { runnerId: 'runner_2', path: '/work/m4' },
      ],
      selectedRunnerId: 'runner_1',
      selectedWorkspacePath: '/work/local',
    });

    const fetchMock = vi.fn(async () =>
      new Response(JSON.stringify({ runner_id: 'runner_1', skills: [] }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    );
    vi.stubGlobal('fetch', fetchMock);

    const { container } = render(
      <SkillImportModal
        open={true}
        defaultRunnerId="runner_1"
        defaultWorkspacePath="/work/local"
        onClose={vi.fn()}
        onImported={vi.fn()}
        onFlash={vi.fn()}
      />,
    );

    expect(container.querySelectorAll('select').length).toBe(0);
    expect(screen.getByTestId('skill-import-runner-pill-runner_2')).toBeTruthy();
    expect(screen.getByTestId('skill-import-workspace-trigger')).toBeTruthy();
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalled();
    });
    fireEvent.click(screen.getByTestId('skill-import-runner-pill-runner_2'));
    await waitFor(() => expect(screen.getByText(/returned results from runner_1/)).toBeTruthy());
    expect(screen.getByTestId('skill-import-workspace-trigger').textContent).not.toContain('/work/local');
  });

  it('keeps failed files selected and retries only those after a partial import', async () => {
    const onClose = vi.fn();
    const batches: string[][] = [];
    vi.stubGlobal('fetch', vi.fn(async (_: string, init?: RequestInit) => {
      if (init?.method !== 'POST') return Response.json({
        runner_id: 'runner_1', sessions: ['a','b'].map(id => ({
          id, source: 'pi', file_path: `/${id}`, title: id, updated_at: Date.now(), message_count: 1,
        })),
      });
      batches.push(JSON.parse(String(init.body)).items.map((i: { file_path: string }) => i.file_path));
      return Response.json(batches.length === 1
        ? { imported_count: 1, failed_count: 1, errors: [{ file_path: '/b', error: 'read failed' }] }
        : { imported_count: 1, failed_count: 0 });
    }));
    render(<SessionImportModal open defaultRunnerId="runner_1" onClose={onClose} onImported={vi.fn()} />);
    fireEvent.click(await screen.findByTestId('external-session-row-pi-a'));
    fireEvent.click(screen.getByTestId('external-session-row-pi-b'));
    fireEvent.click(screen.getByTestId('session-import-submit-btn'));
    expect(await screen.findByText(/Failed: read failed/)).toBeTruthy();
    expect(screen.getByRole('status').textContent).toContain('1 failed');
    expect(onClose).not.toHaveBeenCalled();
    fireEvent.click(screen.getByTestId('session-import-submit-btn'));
    await waitFor(() => expect(onClose).toHaveBeenCalledOnce());
    expect(batches).toEqual([['/a', '/b'], ['/b']]);
  });
});
