import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useNexStore } from '../core/store';
import { AgentsSettingsSection } from '../features/SettingsCapabilities';

describe('AgentsSettingsSection modal editing UX', () => {
  const origState = useNexStore.getState();

  beforeEach(() => {
    useNexStore.setState({
      locale: 'en-US',
      providers: [],
      models: [],
      acpAgents: [],
      selectedRunnerId: '',
      agentProfiles: [
        {
          slug: 'sec-auditor',
          display_name: 'Security Auditor',
          description: 'Security Auditor',
          system_prompt: 'Review auth boundaries carefully.',
          model_ref: '',
          thinking_effort: '',
          tools_allow: ['read', 'grep'],
          max_turns: 25,
          isolation_mode: 'shared',
        },
      ],
      defaultPermissionMode: 'interactive',
      preferences: {
        ...origState.preferences,
        goal_max_rounds: 8,
        goal_max_turns_per_round: 40,
        goal_max_consecutive_no_progress: 2,
      },
      refreshRegistries: vi.fn().mockResolvedValue(undefined),
      refreshInitialData: vi.fn().mockResolvedValue(undefined),
    });
  });

  afterEach(() => {
    cleanup();
    useNexStore.setState({
      locale: origState.locale,
      agentProfiles: origState.agentProfiles,
      refreshRegistries: origState.refreshRegistries,
      refreshInitialData: origState.refreshInitialData,
    });
    vi.restoreAllMocks();
  });

  it('keeps large editors out of the main page and edits global instructions and subagent profiles in modals', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      const method = (init?.method || 'GET').toUpperCase();
      if (url.includes('/api/v1/instructions/global') && method === 'GET') {
        return new Response(
          JSON.stringify({ content: 'Always prefer small diffs.', path: '~/.nex/AGENTS.md' }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.includes('/api/v1/instructions/global') && method === 'PUT') {
        const body = JSON.parse(String(init?.body || '{}'));
        return new Response(
          JSON.stringify({ content: body.content, path: '~/.nex/AGENTS.md' }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.includes('/api/v1/agents') && method === 'POST') {
        return new Response(JSON.stringify({ ok: true }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(JSON.stringify({}), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    });

    const onFlash = vi.fn();
    render(<AgentsSettingsSection onFlash={onFlash} />);

    // Compact page: no inline global instructions textarea or subagent modal open initially.
    await waitFor(() => {
      expect((screen.getByTestId('edit-global-instructions-btn') as HTMLButtonElement).disabled).toBe(false);
    });
    expect(screen.queryByTestId('global-instructions-modal')).toBeNull();
    expect(screen.queryByTestId('subagent-editor-modal')).toBeNull();
    expect(screen.getByTestId('settings-global-instructions').textContent).toContain('Always prefer small diffs.');

    // 1. Edit global instructions via modal
    fireEvent.click(screen.getByTestId('edit-global-instructions-btn'));
    const textarea = screen.getByTestId('global-instructions-textarea') as HTMLTextAreaElement;
    expect(textarea.value).toBe('Always prefer small diffs.');
    fireEvent.change(textarea, { target: { value: 'Always answer concisely.' } });
    fireEvent.click(screen.getByTestId('save-global-instructions-btn'));

    await waitFor(() => {
      expect(screen.queryByTestId('global-instructions-modal')).toBeNull();
    });
    expect(screen.getByTestId('settings-global-instructions').textContent).toContain('Always answer concisely.');
    expect(fetchMock).toHaveBeenCalledWith(
      expect.stringContaining('/api/v1/instructions/global'),
      expect.objectContaining({
        method: 'PUT',
        body: JSON.stringify({ content: 'Always answer concisely.' }),
      }),
    );

    // 2. Edit existing custom subagent profile via modal
    fireEvent.click(screen.getByTestId('edit-subagent-sec-auditor'));
    expect(screen.getByTestId('subagent-editor-modal')).toBeTruthy();
    const slugInput = screen.getByTestId('subagent-modal-slug') as HTMLInputElement;
    expect(slugInput.value).toBe('sec-auditor');
    expect(slugInput.disabled).toBe(true);
    const nameInput = screen.getByTestId('subagent-modal-name') as HTMLInputElement;
    fireEvent.change(nameInput, { target: { value: 'Strict Security Auditor' } });
    fireEvent.click(screen.getByTestId('subagent-modal-save-btn'));

    await waitFor(() => {
      expect(screen.queryByTestId('subagent-editor-modal')).toBeNull();
    });
    const postCalls = fetchMock.mock.calls.filter(
      ([u, init]) => String(u).includes('/api/v1/agents') && (init?.method || '').toUpperCase() === 'POST',
    );
    expect(postCalls.length).toBe(1);
    const editedPayload = JSON.parse(String(postCalls[0][1]?.body || '{}'));
    expect(editedPayload.slug).toBe('sec-auditor');
    expect(editedPayload.display_name).toBe('Strict Security Auditor');
    expect(editedPayload.tools_allow).toEqual(['read', 'grep']);

    // 3. Create new custom subagent profile via modal
    fireEvent.click(screen.getByTestId('new-subagent-btn'));
    const newSlugInput = screen.getByTestId('subagent-modal-slug') as HTMLInputElement;
    expect(newSlugInput.disabled).toBe(false);
    fireEvent.change(newSlugInput, { target: { value: 'docs-writer' } });
    fireEvent.change(screen.getByTestId('subagent-modal-name'), { target: { value: 'Docs Writer' } });
    fireEvent.click(screen.getByTestId('subagent-modal-save-btn'));

    await waitFor(() => {
      expect(screen.queryByTestId('subagent-editor-modal')).toBeNull();
    });
    const allPostCalls = fetchMock.mock.calls.filter(
      ([u, init]) => String(u).includes('/api/v1/agents') && (init?.method || '').toUpperCase() === 'POST',
    );
    expect(allPostCalls.length).toBe(2);
    const createdPayload = JSON.parse(String(allPostCalls[1][1]?.body || '{}'));
    expect(createdPayload.slug).toBe('docs-writer');
    expect(createdPayload.display_name).toBe('Docs Writer');
  });
});
