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
});
