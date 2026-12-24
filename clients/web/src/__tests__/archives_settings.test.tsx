import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { SessionRecord } from '../core/types';
import { useNexStore } from '../core/store';
import { ArchivesSettingsSection } from '../features/SettingsAnalyticsArchive';

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

function makeArchivedSession(id: string, title: string, lastActiveAt: number, archivedAt: number): SessionRecord {
  return {
    id,
    runner_id: 'run_macm4',
    workspace_path: '/tmp/ws',
    title,
    provider_id: 'magpie',
    model_id: 'gpt-5.2',
    depth: 0,
    agent_profile_slug: 'main',
    permission_mode: 'interactive',
    latest_context_tokens: 0,
    context_window_limit: 128000,
    status: 'archived',
    created_at: lastActiveAt - 60_000,
    updated_at: lastActiveAt,
    last_active_at: lastActiveAt,
    archived_at: archivedAt,
  };
}

describe('ArchivesSettingsSection', () => {
  it('renders scrollable list with timestamps, previews archived messages, and deletes all with confirmation', async () => {
    const origRefresh = useNexStore.getState().refreshInitialData;
    const origArchived = useNexStore.getState().archivedSessions;
    const onFlash = vi.fn();

    let serverArchived: SessionRecord[] = [
      makeArchivedSession(
        'sess_arch_1',
        'First archived thread',
        Date.UTC(2026, 11, 20, 10, 15),
        Date.UTC(2026, 11, 24, 14, 30),
      ),
      makeArchivedSession(
        'sess_arch_2',
        'Second archived thread',
        Date.UTC(2026, 11, 22, 8, 0),
        Date.UTC(2026, 11, 24, 15, 0),
      ),
    ];
    let deleteAllCalls = 0;

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();
      if (url.endsWith('/api/v1/archives/sess_arch_1/events') && method === 'GET') {
        return new Response(
          JSON.stringify([
            {
              seq: 1,
              event_type: 'message_end',
              payload: {
                message: {
                  role: 'user',
                  content: [{ type: 'text', text: 'Can you summarize the release?' }],
                },
              },
              created_at: Date.UTC(2026, 11, 20, 10, 14),
            },
            {
              seq: 2,
              event_type: 'message_update',
              payload: {
                delta_kind: 'text',
                delta: 'Here is the release summary.',
              },
              created_at: Date.UTC(2026, 11, 20, 10, 15),
            },
            {
              seq: 3,
              event_type: 'agent_end',
              payload: {},
              created_at: Date.UTC(2026, 11, 20, 10, 15),
            },
          ]),
          { status: 200 },
        );
      }
      if (url.endsWith('/api/v1/archives') && method === 'DELETE') {
        deleteAllCalls++;
        const deleted = serverArchived.length;
        serverArchived = [];
        return new Response(JSON.stringify({ deleted }), { status: 200 });
      }
      return new Response(JSON.stringify([]), { status: 200 });
    });

    try {
      useNexStore.setState({
        locale: 'en-US',
        archivedSessions: [...serverArchived],
        refreshInitialData: async () => {
          useNexStore.setState({ archivedSessions: [...serverArchived] });
        },
      });

      render(<ArchivesSettingsSection onFlash={onFlash} />);

      // 1. Scrollable container
      const listEl = screen.getByTestId('archived-sessions-list');
      expect(listEl.className).toContain('overflow-y-auto');
      expect(listEl.className).toContain('max-h-');

      // 2. Last active & archived timestamps visible
      const metaTimes = screen.getByTestId('archive-meta-times-sess_arch_1');
      expect(metaTimes.textContent).toContain('Last active:');
      expect(metaTimes.textContent).toContain('Archived:');

      // 3. Preview modal loads and displays archived turns
      fireEvent.click(screen.getByTestId('archive-preview-btn-sess_arch_1'));
      expect(screen.getByTestId('archive-preview-modal')).toBeTruthy();
      await waitFor(() => {
        expect(screen.getByTestId('archive-preview-turn-user').textContent).toContain(
          'Can you summarize the release?',
        );
        expect(screen.getByTestId('archive-preview-turn-assistant').textContent).toContain(
          'Here is the release summary.',
        );
      });
      fireEvent.click(screen.getByTestId('archive-preview-close-btn'));
      expect(screen.queryByTestId('archive-preview-modal')).toBeNull();

      // 4. Delete all requires confirmation and clears the list
      fireEvent.click(screen.getByTestId('archives-delete-all-btn'));
      expect(screen.getByTestId('confirm-delete-all-archives-modal')).toBeTruthy();
      fireEvent.click(screen.getByTestId('confirm-delete-all-archives-btn'));

      await waitFor(() => {
        expect(deleteAllCalls).toBe(1);
        expect(screen.queryByTestId('archived-sessions-list')).toBeNull();
        expect(screen.queryByTestId('archives-delete-all-btn')).toBeNull();
      });
      expect(onFlash).toHaveBeenCalledWith('Permanently deleted 2 archived sessions');
    } finally {
      useNexStore.setState({
        archivedSessions: origArchived,
        refreshInitialData: origRefresh,
      });
    }
  });
});
