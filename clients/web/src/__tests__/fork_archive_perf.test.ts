import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useNexStore } from '../core/store';
import type { SessionRecord } from '../core/types';

function makeSession(id: string, overrides?: Partial<SessionRecord>): SessionRecord {
  const now = Date.now();
  return {
    id,
    runner_id: 'run_1',
    parent_session_id: '',
    depth: 0,
    title: `Session ${id}`,
    workspace_path: '/tmp/repo',
    agent_profile_slug: 'main',
    model_id: 'default',
    provider_id: 'acp:claude',
    permission_mode: 'interactive',
    status: 'idle',
    latest_context_tokens: 0,
    context_window_limit: 200000,
    created_at: now,
    updated_at: now,
    last_active_at: now,
    ...overrides,
  };
}

describe('Fork and Archive fast paths', () => {
  const origState = useNexStore.getState();

  beforeEach(() => {
    useNexStore.setState({
      sessions: [makeSession('sess_a'), makeSession('sess_b')],
      childSessionsByParent: { sess_a: [makeSession('sess_child_1', { parent_session_id: 'sess_a', depth: 1 })] },
      archivedSessions: [],
      activeSessionId: 'sess_a',
      selectedRunnerId: 'run_1',
      selectedWorkspacePath: '/tmp/repo',
      forkingSessionId: '',
      archivingSessionIds: {},
      wsConnected: false,
    });
  });

  afterEach(() => {
    vi.restoreAllMocks();
    useNexStore.setState(origState, true);
  });

  it('archiveSession optimistically removes session immediately without calling refreshInitialData', async () => {
    const calledUrls: string[] = [];
    let resolveArchive!: (resp: Response) => void;
    const archivePromise = new Promise<Response>((resolve) => {
      resolveArchive = resolve;
    });

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      calledUrls.push(new URL(url, 'http://localhost').pathname);
      if (url.includes('/api/v1/sessions/sess_a/archive')) {
        return archivePromise;
      }
      return new Response(JSON.stringify([]), { status: 200 });
    });

    const pending = useNexStore.getState().archiveSession('sess_a');

    // Immediately removed from sidebar BEFORE the HTTP request even resolves!
    expect(useNexStore.getState().sessions.map((s) => s.id)).toEqual(['sess_b']);
    expect(useNexStore.getState().childSessionsByParent.sess_a).toBeUndefined();
    expect(useNexStore.getState().activeSessionId).toBe('');
    expect(useNexStore.getState().archivingSessionIds.sess_a).toBe(true);

    resolveArchive(
      new Response(
        JSON.stringify({
          archived: true,
          session_id: 'sess_a',
          session: { ...makeSession('sess_a'), status: 'archived', archived_at: 1700000000000 },
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      ),
    );
    await pending;

    expect(useNexStore.getState().archivingSessionIds.sess_a).toBeUndefined();
    expect(useNexStore.getState().archivedSessions.map((s) => s.id)).toEqual(['sess_a']);
    // Must NEVER trigger the 10-endpoint refreshInitialData waterfall.
    expect(calledUrls).toEqual(['/api/v1/sessions/sess_a/archive']);
  });

  it('archiveSession rolls back optimistic removal when the backend fails', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response(JSON.stringify({ error: 'db locked' }), { status: 500 }),
    );

    await expect(useNexStore.getState().archiveSession('sess_a')).rejects.toThrow();

    expect(useNexStore.getState().sessions.map((s) => s.id)).toEqual(['sess_a', 'sess_b']);
    expect(useNexStore.getState().childSessionsByParent.sess_a?.length).toBe(1);
    expect(useNexStore.getState().activeSessionId).toBe('sess_a');
    expect(useNexStore.getState().archivingSessionIds.sess_a).toBeUndefined();
  });

  it('forkSession avoids refreshInitialData and skips redundant fetches for empty and non-empty forks', async () => {
    const calledUrls: string[] = [];
    const forkedEmpty = makeSession('sess_fork_empty', { title: 'branch of empty' });
    const forkedWithEvents = makeSession('sess_fork_full', { title: 'branch of full' });

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      calledUrls.push(new URL(url, 'http://localhost').pathname);
      if (url.includes('/api/v1/sessions/sess_a/fork')) {
        return new Response(
          JSON.stringify({ session: forkedEmpty, copied_events: 0 }),
          { status: 201, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.includes('/api/v1/sessions/sess_b/fork')) {
        return new Response(
          JSON.stringify({ session: forkedWithEvents, copied_events: 2 }),
          { status: 201, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.includes('/api/v1/sessions/sess_fork_full/events')) {
        return new Response(JSON.stringify([]), { status: 200, headers: { 'Content-Type': 'application/json' } });
      }
      return new Response(JSON.stringify({}), { status: 200, headers: { 'Content-Type': 'application/json' } });
    });

    // 1) Empty fork (beforeSeq=1 -> copied_events=0): 0 extra /events or /telemetry requests!
    const id1 = await useNexStore.getState().forkSession('sess_a', { beforeSeq: 1, prefillText: 'retry' });
    expect(id1).toBe('sess_fork_empty');
    expect(useNexStore.getState().sessions[0].id).toBe('sess_fork_empty');
    expect(useNexStore.getState().forkingSessionId).toBe('');
    expect(calledUrls.filter((u) => u.includes('/api/v1/'))).toEqual(['/api/v1/sessions/sess_a/fork']);

    // 2) Non-empty fork: fetches ONLY /fork + /events (no /telemetry, no /runners, no /models, no /stats).
    calledUrls.length = 0;
    const id2 = await useNexStore.getState().forkSession('sess_b', { upToSeq: 2 });
    expect(id2).toBe('sess_fork_full');
    expect(useNexStore.getState().sessions[0].id).toBe('sess_fork_full');
    const apiCalls = calledUrls.filter((u) => u.includes('/api/v1/'));
    expect(apiCalls).toHaveLength(2);
    expect(apiCalls[0]).toBe('/api/v1/sessions/sess_b/fork');
    expect(apiCalls[1]).toContain('/api/v1/sessions/sess_fork_full/events');
    expect(apiCalls.some((u) => u.includes('/telemetry') || u.includes('/runners') || u.includes('/stats'))).toBe(false);
  });
});
