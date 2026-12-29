import { act, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useNexStore } from '../core/store';
import { InlinePlanApprovalCard } from '../features/ControlModals';
import { ConversationPane } from '../features/ConversationPane';

function seedPlanSession(planArgs: Record<string, unknown>, running = false) {
  useNexStore.setState({
    locale: 'zh-CN',
    mainView: 'workspace',
    activeSessionId: 'sess_plan_card',
    selectedRunnerId: 'run_1',
    selectedProviderId: 'openai',
    selectedModelId: 'gpt-5',
    permissionMode: 'plan',
    runners: [
      {
        id: 'run_1',
        name: 'Local Runner',
        hostname: 'localhost',
        status: 'online',
        os: 'darwin',
        arch: 'arm64',
        shell: '/bin/zsh',
        version: '0.15.2',
        tags: [],
        synced_config_rev: 1,
        workspace_default: '/tmp/ws',
        last_seen_at: Date.now(),
      },
    ],
    models: [
      {
        id: 'gpt-5',
        provider_id: 'openai',
        display_name: 'GPT-5',
        source: 'builtin',
        context_window: 200000,
        max_output_tokens: 16384,
        supports_vision: true,
        supports_pdf: true,
        supports_tools: true,
        supports_reasoning: true,
        supports_caching: true,
        pricing: {
          input_per_1m: 0,
          output_per_1m: 0,
          cache_read_per_1m: 0,
          cache_write_per_1m: 0,
        },
      },
    ],
    sessions: [
      {
        id: 'sess_plan_card',
        runner_id: 'run_1',
        depth: 0,
        title: 'Plan UI Session',
        workspace_path: '/tmp/ws',
        agent_profile_slug: 'main',
        model_id: 'gpt-5',
        provider_id: 'openai',
        thinking_effort: 'medium',
        permission_mode: 'plan',
        status: running ? 'running' : 'idle',
        latest_context_tokens: 1200,
        context_window_limit: 200000,
        created_at: Date.now(),
        updated_at: Date.now(),
        last_active_at: Date.now(),
      },
    ],
    streams: {
      sess_plan_card: {
        lastSeq: 2,
        running,
        items: [
          { id: 'u1', seq: 1, role: 'user', text: 'Plan the refactor', thinking: '', toolCalls: [] },
          {
            id: 'a2',
            seq: 2,
            role: 'assistant',
            text: '方案已整理好，请确认后开始实施。',
            thinking: '',
            toolCalls: [
              {
                id: 'tc_plan_1',
                name: 'exit_plan_mode',
                argsText: JSON.stringify(planArgs),
                status: 'completed',
                streamOutput: '',
                finalOutput: 'Plan submitted for user approval',
              },
            ],
          },
        ],
        latestTelemetry: null,
        turnTelemetries: [],
        uiBadges: {},
        pendingApproval: null,
        pendingUIPrompt: null,
        todos: [],
        goals: [],
      },
    },
  });
}

describe('InlinePlanApprovalCard', () => {
  const origSend = useNexStore.getState().sendPromptOrSteer;

  beforeEach(() => {
    useNexStore.setState({ locale: 'zh-CN', sendPromptOrSteer: origSend });
  });

  afterEach(() => {
    useNexStore.setState({ sendPromptOrSteer: origSend });
  });

  it('displays full plan markdown with height cap and expand/collapse toggle for large plans', () => {
    const longPlan = [
      '## 实施方案',
      ...Array.from({ length: 20 }, (_, i) => `- 步骤 ${i + 1}：修改 \`src/module_${i + 1}.ts\` 并补充单元测试`),
    ].join('\n');

    const onApprove = vi.fn();
    const onRevise = vi.fn();
    const onDismiss = vi.fn();

    render(
      <InlinePlanApprovalCard
        plan={{
          key: 'sess_1:tc_1',
          toolCallId: 'tc_1',
          title: '大型架构重构计划',
          markdown: longPlan,
        }}
        onApprove={onApprove}
        onRevise={onRevise}
        onDismiss={onDismiss}
      />,
    );

    expect(screen.getByTestId('plan-card-title').textContent).toContain('是否同意按此计划开始实施');
    expect(screen.getByTestId('plan-card-doc-title').textContent).toBe('大型架构重构计划');

    const contentEl = screen.getByTestId('plan-card-content');
    expect(contentEl.textContent).toContain('步骤 1：');
    expect(contentEl.textContent).toContain('步骤 20：');
    expect(contentEl.getAttribute('data-expanded')).toBe('false');
    expect(contentEl.className).toContain('max-h-[min(30vh,240px)]');
    expect(contentEl.className).toContain('overflow-y-auto');

    const expandBtn = screen.getByTestId('plan-card-expand-btn');
    fireEvent.click(expandBtn);
    expect(contentEl.getAttribute('data-expanded')).toBe('true');
    expect(contentEl.className).toContain('max-h-[min(52vh,460px)]');

    fireEvent.click(expandBtn);
    expect(contentEl.getAttribute('data-expanded')).toBe('false');
  });

  it('supports approving in full_access mode, submitting custom revision feedback, and dismissing with Escape', () => {
    const onApprove = vi.fn();
    const onRevise = vi.fn();
    const onDismiss = vi.fn();

    render(
      <InlinePlanApprovalCard
        plan={{
          key: 'sess_1:tc_2',
          toolCallId: 'tc_2',
          title: 'Plan B',
          markdown: '1. Update store\n2. Update UI',
        }}
        onApprove={onApprove}
        onRevise={onRevise}
        onDismiss={onDismiss}
      />,
    );

    // Clicking option 2 approves in full_access mode.
    fireEvent.click(screen.getByTestId('plan-option-full-access'));
    expect(onApprove).toHaveBeenCalledWith('full_access');

    // Typing revision feedback and pressing Enter submits revision.
    const input = screen.getByTestId('plan-custom-input');
    fireEvent.change(input, { target: { value: '请把第 2 步拆分成两个独立 PR' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    expect(onRevise).toHaveBeenCalledWith('请把第 2 步拆分成两个独立 PR');

    // Pressing Escape dismisses the card.
    fireEvent.keyDown(screen.getByTestId('inline-plan-approval-card'), { key: 'Escape' });
    expect(onDismiss).toHaveBeenCalledTimes(1);
  });

  it('mounts in ConversationPane bottom dock, supports dismiss/reopen, and transitions permissionMode on full_access approve', () => {
    seedPlanSession({
      title: '布局稳定与智能展开计划',
      plan_markdown: '### 目标\n1. 稳定正文和输入框位置\n2. 仅在有进行中任务时展开侧板',
    });

    render(<ConversationPane />);

    expect(screen.getByTestId('inline-plan-approval-card')).toBeTruthy();
    expect(screen.getByTestId('plan-card-doc-title').textContent).toBe('布局稳定与智能展开计划');
    expect(screen.getByTestId('plan-card-content').textContent).toContain('稳定正文和输入框位置');

    // Dismissing restores Composer and displays compact reopen bar.
    fireEvent.click(screen.getByTestId('plan-dismiss-btn'));
    expect(screen.queryByTestId('inline-plan-approval-card')).toBeNull();
    expect(screen.getByTestId('plan-approval-reopen-bar')).toBeTruthy();

    // Reopening brings back the plan approval card.
    fireEvent.click(screen.getByTestId('plan-reopen-btn'));
    expect(screen.getByTestId('inline-plan-approval-card')).toBeTruthy();

    // Approving with full access switches permissionMode to full_access and hides the card.
    act(() => {
      fireEvent.click(screen.getByTestId('plan-option-full-access'));
    });
    expect(useNexStore.getState().permissionMode).toBe('full_access');
    expect(screen.queryByTestId('inline-plan-approval-card')).toBeNull();
  });

  it('stays in plan mode when sending revision feedback from the plan approval card', () => {
    seedPlanSession({
      title: '数据库迁移方案',
      plan_markdown: '1. 添加新列\n2. 迁移旧数据',
    });
    const sendSpy = vi.fn();
    useNexStore.setState({ sendPromptOrSteer: sendSpy });

    render(<ConversationPane />);

    const input = screen.getByTestId('plan-custom-input');
    fireEvent.change(input, { target: { value: '请补充回滚方案' } });
    fireEvent.click(screen.getByTestId('plan-submit-btn'));

    expect(sendSpy).toHaveBeenCalledWith('请补充回滚方案', undefined);
    expect(useNexStore.getState().permissionMode).toBe('plan');
  });

  it('remembers full_access before entering plan mode and restores full_access as the default Submit action', () => {
    seedPlanSession({
      title: '恢复全权限计划',
      plan_markdown: '1. 修改代码\n2. 跑通测试',
    });
    // Simulate session starting in full_access before switching into plan mode.
    useNexStore.setState({
      permissionMode: 'full_access',
      defaultPermissionMode: 'interactive',
      prePlanPermissionModes: {},
      sessions: useNexStore.getState().sessions.map((s) => ({ ...s, permission_mode: 'full_access' })),
    });
    act(() => {
      useNexStore.getState().setPermissionMode('plan');
    });
    expect(useNexStore.getState().prePlanPermissionModes.sess_plan_card).toBe('full_access');

    render(<ConversationPane />);

    const card = screen.getByTestId('inline-plan-approval-card');
    expect(card.textContent).toContain('恢复「完全访问」模式执行');
    // Option 1 (pre-selected) should be full_access, so clicking Submit restores full_access!
    expect(screen.getByTestId('plan-option-full-access').getAttribute('aria-selected')).toBe('true');

    act(() => {
      fireEvent.click(screen.getByTestId('plan-submit-btn'));
    });
    expect(useNexStore.getState().permissionMode).toBe('full_access');
    expect(useNexStore.getState().prePlanPermissionModes.sess_plan_card).toBeUndefined();
  });
});
