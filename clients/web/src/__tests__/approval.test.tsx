import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApprovalModal } from '../features/ControlModals';
import { applySessionEvent, applySessionEvents, emptyStreamState } from '../core/reducer';
import { useNexStore } from '../core/store';
import { wsClient } from '../core/wsClient';
import type { PendingApproval } from '../core/types';

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

function approvalEvent(seq: number, payload: Record<string, unknown>) {
  return {
    session_id: 'sess_appr',
    seq,
    turn_idx: 1,
    event_type: 'approval_requested',
    payload: { approval_id: 'apr_1', tool_call_id: 'tc_1', tool_name: 'write', tool_args: {}, ...payload },
  };
}

describe('approval payload reduction (shared reducer, both paths)', () => {
  it('keeps approval_directory, scope, warning, and can_switch_to_full_access on the single-event path', () => {
    const st = applySessionEvent(
      emptyStreamState(),
      'run_1',
      approvalEvent(1, {
        approval_directory: '/ws/src',
        approval_scope_kind: 'command_prefix',
        approval_scope_label: 'go test',
        approval_warning: 'Destructive git reset',
        can_switch_to_full_access: true,
      }),
    );
    expect(st.pendingApproval?.approvalDirectory).toBe('/ws/src');
    expect(st.pendingApproval?.approvalScopeKind).toBe('command_prefix');
    expect(st.pendingApproval?.approvalScopeLabel).toBe('go test');
    expect(st.pendingApproval?.approvalWarning).toBe('Destructive git reset');
    expect(st.pendingApproval?.canSwitchToFullAccess).toBe(true);
  });

  it('keeps approval_directory, scope, warning, and can_switch_to_full_access on the batch path', () => {
    const st = applySessionEvents(emptyStreamState(), 'run_1', [
      approvalEvent(1, {
        approval_directory: '/ws/src',
        approval_scope_kind: 'workspace_edits',
        approval_scope_label: '/ws',
        approval_warning: 'High risk',
        can_switch_to_full_access: true,
      }),
    ]);
    expect(st.pendingApproval?.approvalDirectory).toBe('/ws/src');
    expect(st.pendingApproval?.approvalScopeKind).toBe('workspace_edits');
    expect(st.pendingApproval?.approvalScopeLabel).toBe('/ws');
    expect(st.pendingApproval?.approvalWarning).toBe('High risk');
    expect(st.pendingApproval?.canSwitchToFullAccess).toBe(true);
  });

  it('treats blank directory, invalid scope, and non-true switch flag as absent on both paths', () => {
    const payload = {
      approval_directory: '   ',
      approval_scope_kind: 'bogus',
      approval_scope_label: 'go test',
      approval_warning: '   ',
      can_switch_to_full_access: false,
    };
    const single = applySessionEvent(emptyStreamState(), 'run_1', approvalEvent(1, payload));
    const batch = applySessionEvents(emptyStreamState(), 'run_1', [approvalEvent(1, payload)]);
    for (const st of [single, batch]) {
      expect(st.pendingApproval?.approvalDirectory).toBeUndefined();
      expect(st.pendingApproval?.approvalScopeKind).toBeUndefined();
      expect(st.pendingApproval?.approvalScopeLabel).toBeUndefined();
      expect(st.pendingApproval?.approvalWarning).toBeUndefined();
      expect(st.pendingApproval?.canSwitchToFullAccess).toBeUndefined();
    }
  });

  it('omits both fields for legacy / ACP payloads that never send them', () => {
    const single = applySessionEvent(emptyStreamState(), 'run_1', approvalEvent(1, {}));
    const batch = applySessionEvents(emptyStreamState(), 'run_1', [approvalEvent(1, {})]);
    for (const st of [single, batch]) {
      expect(st.pendingApproval?.approvalDirectory).toBeUndefined();
      expect(st.pendingApproval?.canSwitchToFullAccess).toBeUndefined();
    }
  });
});

function baseApproval(overrides: Partial<PendingApproval> = {}): PendingApproval {
  return {
    approvalId: 'apr_1',
    sessionId: 'sess_appr',
    runnerId: 'run_1',
    toolCallId: 'tc_1',
    toolName: 'write',
    argsJson: '{"file_path":"src/a.ts"}',
    ...overrides,
  };
}

function renderModal(approval: PendingApproval) {
  useNexStore.setState({ locale: 'en-US', activeSessionId: 'sess_appr' });
  return render(<ApprovalModal approval={approval} />);
}

describe('ApprovalModal button behaviour', () => {
  it('always offers deny and one-time allow, and hides directory + full access by default', () => {
    renderModal(baseApproval());
    expect(screen.getByTestId('approval-deny-btn')).toBeTruthy();
    expect(screen.getByTestId('approval-approve-once-btn')).toBeTruthy();
    expect(screen.queryByTestId('approval-directory-btn')).toBeNull();
    expect(screen.queryByTestId('approval-directory-scope')).toBeNull();
    expect(screen.queryByTestId('approval-full-access-btn')).toBeNull();
  });

  it('shows the real directory with session-scope copy and an explicit directory grant button', () => {
    renderModal(baseApproval({ approvalDirectory: '/ws/src' }));
    expect(screen.getByTestId('approval-directory-scope').textContent).toContain('/ws/src');
    expect(screen.getByTestId('approval-directory-btn')).toBeTruthy();
  });

  it('shows the full-access switch only when the Runner allows it', () => {
    renderModal(baseApproval({ canSwitchToFullAccess: true }));
    expect(screen.getByTestId('approval-full-access-btn')).toBeTruthy();
  });

  it('sends approved:true for one-time allow, approve_directory for directory grant, switch flag for full access, and approved:false for deny', () => {
    const sendSpy = vi.spyOn(wsClient, 'sendEnvelope').mockImplementation(() => 'env_appr');
    const setPermissionModeSpy = vi.spyOn(useNexStore.getState(), 'setPermissionMode');

    renderModal(
      baseApproval({ approvalDirectory: '/ws/src', canSwitchToFullAccess: true }),
    );

    const resolvePayload = (idx: number) => sendSpy.mock.calls[idx][1] as Record<string, unknown>;

    fireEvent.click(screen.getByTestId('approval-approve-once-btn'));
    expect(resolvePayload(0)).toMatchObject({ approval_id: 'apr_1', approved: true });
    expect(resolvePayload(0)).not.toHaveProperty('approve_directory');
    expect(resolvePayload(0)).not.toHaveProperty('switch_to_full_access');

    fireEvent.click(screen.getByTestId('approval-directory-btn'));
    expect(resolvePayload(1)).toMatchObject({
      approval_id: 'apr_1',
      approved: true,
      approve_directory: true,
    });
    expect(resolvePayload(1)).not.toHaveProperty('switch_to_full_access');

    fireEvent.click(screen.getByTestId('approval-full-access-btn'));
    expect(resolvePayload(2)).toMatchObject({
      approval_id: 'apr_1',
      approved: true,
      switch_to_full_access: true,
    });
    expect(resolvePayload(2)).not.toHaveProperty('approve_directory');
    // The client must not PATCH the parent session's mode; it waits for permission_mode_changed.
    expect(setPermissionModeSpy).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId('approval-deny-btn'));
    expect(resolvePayload(3)).toMatchObject({ approval_id: 'apr_1', approved: false });
    expect(resolvePayload(3)).not.toHaveProperty('approve_directory');
    expect(resolvePayload(3)).not.toHaveProperty('approve_scope');
    expect(resolvePayload(3)).not.toHaveProperty('switch_to_full_access');
  });

  it('renders command-prefix scope button, high-risk warning, and sends approve_scope', () => {
    const sendSpy = vi.spyOn(wsClient, 'sendEnvelope').mockImplementation(() => 'env_scope');
    renderModal(
      baseApproval({
        toolName: 'bash',
        argsJson: JSON.stringify({ command: 'npm --prefix clients/web test', cwd: 'clients/web' }),
        approvalScopeKind: 'command_prefix',
        approvalScopeLabel: 'npm test',
        approvalWarning: 'Example warning',
        canSwitchToFullAccess: true,
      }),
    );

    expect(screen.getByTestId('approval-warning').textContent).toContain('Example warning');
    expect(screen.getByTestId('approval-scope-hint').textContent).toContain('npm test');
    expect(screen.getByTestId('approval-scope-btn').textContent).toContain('npm test');

    fireEvent.click(screen.getByTestId('approval-scope-btn'));
    const payload = sendSpy.mock.calls[0][1] as Record<string, unknown>;
    expect(payload).toMatchObject({
      approval_id: 'apr_1',
      approved: true,
      approve_scope: true,
    });
    expect(payload).not.toHaveProperty('approve_directory');
    expect(payload).not.toHaveProperty('switch_to_full_access');
  });
});
