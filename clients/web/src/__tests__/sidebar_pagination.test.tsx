import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it } from 'vitest';
import { useNexStore } from '../core/store';
import type { SessionRecord } from '../core/types';
import { ProjectSidebar } from '../features/ProjectSidebar';

afterEach(() => {
  cleanup();
  useNexStore.setState({
    sessions: [],
    runners: [],
    activeSessionId: '',
    pinnedSessionIds: {},
  });
});

function makeSession(idx: number, workspacePath = '/tmp/ZCodeProject', runnerId = 'run_m4'): SessionRecord {
  const now = Date.now() - idx * 60_000;
  return {
    id: `sess_pg_${idx}`,
    runner_id: runnerId,
    depth: 0,
    title: `Task Item #${idx}`,
    workspace_path: workspacePath,
    agent_profile_slug: 'main',
    model_id: 'm1',
    provider_id: 'p1',
    thinking_effort: '',
    permission_mode: 'interactive',
    status: 'idle',
    latest_context_tokens: 0,
    context_window_limit: 200000,
    created_at: now,
    updated_at: now,
    last_active_at: now,
  };
}

describe('ProjectSidebar workspace pagination and count badge', () => {
  it('loads 10 more per click, resets on collapse/re-expand, and displays count on expanded workspaces', () => {
    const groupKey = 'run_m4::/tmp/ZCodeProject';
    const sessions = Array.from({ length: 18 }, (_, i) => makeSession(i + 1));

    useNexStore.setState({
      locale: 'zh-CN',
      activeSessionId: '',
      pinnedSessionIds: {},
      runners: [
        {
          id: 'run_m4',
          name: 'M4',
          hostname: 'm4',
          os: 'darwin',
          arch: 'arm64',
          shell: '/bin/zsh',
          tags: [],
          synced_config_rev: 1,
          status: 'online',
          workspace_default: '/tmp/ZCodeProject',
          version: '0.13.5',
          last_seen_at: Date.now(),
        },
      ],
      sessions,
    });

    render(<ProjectSidebar />);

    // Expanded workspace header shows total count (18)
    const groupHeader = screen.getByTestId(`project-group-${groupKey}`);
    expect(groupHeader.getAttribute('data-collapsed')).toBe('false');
    const countBadge = screen.getByTestId(`project-group-count-${groupKey}`);
    expect(countBadge.textContent).toBe('18');

    // Initially renders 4 sessions and a "加载更多" button
    expect(screen.getByText('Task Item #4')).toBeTruthy();
    expect(screen.queryByText('Task Item #5')).toBeNull();
    const loadMoreBtn1 = screen.getByTestId(`project-load-more-${groupKey}`);
    expect(loadMoreBtn1.textContent).toContain('再加载 10 条');

    // First click loads +10 (4 -> 14), 4 still remaining -> "加载更多" stays visible
    fireEvent.click(loadMoreBtn1);
    expect(screen.getByText('Task Item #14')).toBeTruthy();
    expect(screen.queryByText('Task Item #15')).toBeNull();
    const loadMoreBtn2 = screen.getByTestId(`project-load-more-${groupKey}`);
    expect(loadMoreBtn2.textContent).toBe('再加载 4 条');

    // Second click loads remaining (14 -> 18) -> "加载更多" gone, "收起" visible
    fireEvent.click(loadMoreBtn2);
    expect(screen.getByText('Task Item #18')).toBeTruthy();
    expect(screen.queryByTestId(`project-load-more-${groupKey}`)).toBeNull();
    expect(screen.getByTestId(`project-show-less-${groupKey}`).textContent).toBe('收起');

    // Collapse workspace and re-expand -> resets to initial 4 items
    fireEvent.click(groupHeader);
    expect(groupHeader.getAttribute('data-collapsed')).toBe('true');
    expect(screen.getByTestId(`project-group-count-${groupKey}`).textContent).toBe('18');

    fireEvent.click(groupHeader);
    expect(groupHeader.getAttribute('data-collapsed')).toBe('false');
    expect(screen.getByText('Task Item #4')).toBeTruthy();
    expect(screen.queryByText('Task Item #5')).toBeNull();
    expect(screen.getByTestId(`project-load-more-${groupKey}`).textContent).toContain('再加载 10 条');

    // Load more once, then click "收起" -> resets back to initial 4 items
    fireEvent.click(screen.getByTestId(`project-load-more-${groupKey}`));
    expect(screen.getByText('Task Item #14')).toBeTruthy();
    fireEvent.click(screen.getByTestId(`project-show-less-${groupKey}`));
    expect(screen.getByText('Task Item #4')).toBeTruthy();
    expect(screen.queryByText('Task Item #5')).toBeNull();
  });
});
