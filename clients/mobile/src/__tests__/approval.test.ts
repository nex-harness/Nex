import {
  applySessionEvent,
  applySessionEvents,
  emptyStreamState,
  safeStorageGet,
  setPlatformStorage,
  wsClient,
} from '@nex/shared';
import { useMobileStore } from '@/store/useMobileStore';

jest.mock('@/platform/storage', () => ({
  hydrateNativeStorage: jest.fn().mockResolvedValue(undefined),
}));

const DRAFT_PERM_STORAGE_KEY = 'nex.mobile.draftPermissionMode';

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
  it('keeps approval_directory and can_switch_to_full_access on single and batch paths', () => {
    const payload = { approval_directory: '/ws/src', can_switch_to_full_access: true };
    const single = applySessionEvent(emptyStreamState(), 'run_1', approvalEvent(1, payload));
    const batch = applySessionEvents(emptyStreamState(), 'run_1', [approvalEvent(1, payload)]);
    for (const st of [single, batch]) {
      expect(st.pendingApproval?.approvalDirectory).toBe('/ws/src');
      expect(st.pendingApproval?.canSwitchToFullAccess).toBe(true);
    }
  });

  it('treats blank directory and non-true switch flag as absent on both paths', () => {
    const payload = { approval_directory: '  ', can_switch_to_full_access: false };
    const single = applySessionEvent(emptyStreamState(), 'run_1', approvalEvent(1, payload));
    const batch = applySessionEvents(emptyStreamState(), 'run_1', [approvalEvent(1, payload)]);
    for (const st of [single, batch]) {
      expect(st.pendingApproval?.approvalDirectory).toBeUndefined();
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

describe('mobile store approval + permission-mode defaults', () => {
  const backing = new Map<string, string>();

  beforeEach(() => {
    backing.clear();
    setPlatformStorage({
      getItem: (k) => (backing.has(k) ? backing.get(k)! : null),
      setItem: (k, v) => {
        backing.set(k, v);
      },
      removeItem: (k) => {
        backing.delete(k);
      },
    });
  });

  it('persists the draft permission-mode default only while no session is active', () => {
    useMobileStore.setState({ activeSessionId: '' });
    useMobileStore.getState().setPermissionMode('full_access');
    expect(safeStorageGet(DRAFT_PERM_STORAGE_KEY)).toBe('full_access');
    expect(useMobileStore.getState().permissionMode).toBe('full_access');

    // With an active session the stored default must stay untouched; the session mode is
    // driven by permission_mode_changed events instead.
    backing.set(DRAFT_PERM_STORAGE_KEY, 'interactive');
    useMobileStore.setState({
      activeSessionId: 'sess_appr',
      sessions: [{ id: 'sess_appr', permission_mode: 'interactive' } as never],
    });
    useMobileStore.getState().setPermissionMode('full_access');
    expect(safeStorageGet(DRAFT_PERM_STORAGE_KEY)).toBe('interactive');
    expect(useMobileStore.getState().permissionMode).toBe('full_access');
    expect(useMobileStore.getState().sessions[0].permission_mode).toBe('full_access');
  });

  it('sends approve_directory and switch_to_full_access only for the matching buttons', () => {
    const sendSpy = jest.spyOn(wsClient, 'sendEnvelope').mockReturnValue('env_appr');

    useMobileStore.setState({
      activeSessionId: 'sess_appr',
      sessions: [{ id: 'sess_appr', runner_id: 'run_1', permission_mode: 'interactive' } as never],
    });

    useMobileStore.getState().resolveApproval('apr_1', true);
    expect(sendSpy.mock.calls[0][1]).toEqual({ approval_id: 'apr_1', approved: true });

    useMobileStore.getState().resolveApproval('apr_1', true, { approveDirectory: true });
    expect(sendSpy.mock.calls[1][1]).toEqual({
      approval_id: 'apr_1',
      approved: true,
      approve_directory: true,
    });

    useMobileStore.getState().resolveApproval('apr_1', true, { approveScope: true });
    expect(sendSpy.mock.calls[2][1]).toEqual({
      approval_id: 'apr_1',
      approved: true,
      approve_scope: true,
    });

    useMobileStore.getState().resolveApproval('apr_1', true, { switchToFullAccess: true });
    expect(sendSpy.mock.calls[3][1]).toEqual({
      approval_id: 'apr_1',
      approved: true,
      switch_to_full_access: true,
    });

    useMobileStore.getState().resolveApproval('apr_1', false, { approveDirectory: true, approveScope: true });
    expect(sendSpy.mock.calls[4][1]).toEqual({ approval_id: 'apr_1', approved: false });
  });
});
