import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useNexStore } from '../core/store';
import { ConversationPane } from '../features/ConversationPane';

const COMPOSER_HEIGHT_KEY = 'nex.composer.height.v1';

function makeFakeStorage() {
  const backing = new Map<string, string>();
  return {
    getItem: (k: string) => (backing.has(k) ? backing.get(k)! : null),
    setItem: (k: string, v: string) => {
      backing.set(k, String(v));
    },
    removeItem: (k: string) => {
      backing.delete(k);
    },
    clear: () => {
      backing.clear();
    },
  };
}

describe('Composer resize and half-screen expanded input', () => {
  const originalSend = useNexStore.getState().sendPromptOrSteer;
  const origStorageDesc = Object.getOwnPropertyDescriptor(window, 'localStorage');
  let storage: ReturnType<typeof makeFakeStorage>;

  beforeEach(() => {
    storage = makeFakeStorage();
    Object.defineProperty(window, 'localStorage', { configurable: true, value: storage });
    useNexStore.setState({
      locale: 'zh-CN',
      mainView: 'workspace',
      activeSessionId: '',
      composerText: '',
      sidebarVisible: false,
      sidePaneVisible: false,
      showBottomPanel: false,
      sessions: [],
      streams: {},
      runners: [
        {
          id: 'run_composer',
          name: 'Composer Runner',
          hostname: 'composer.local',
          os: 'linux',
          arch: 'amd64',
          shell: '/bin/bash',
          version: '0.12.1',
          tags: [],
          synced_config_rev: 0,
          status: 'online',
          last_seen_at: Date.now(),
          workspace_default: '/tmp/ws',
          created_at: Date.now(),
        } as never,
      ],
      selectedRunnerId: 'run_composer',
      selectedWorkspacePath: '/tmp/ws',
      selectedProviderId: 'p1',
      selectedModelId: 'm1',
      providers: [],
      models: [
        {
          provider_id: 'p1',
          id: 'm1',
          display_name: 'Test Model',
          source: 'custom',
          context_window: 200000,
          max_output_tokens: 8192,
          supports_vision: false,
          supports_pdf: false,
          supports_tools: true,
          supports_reasoning: false,
          supports_caching: true,
        } as never,
      ],
    });
  });

  afterEach(() => {
    cleanup();
    useNexStore.setState({ sendPromptOrSteer: originalSend });
    if (origStorageDesc) {
      Object.defineProperty(window, 'localStorage', origStorageDesc);
    }
  });

  it('drags to resize the composer height, persists it, and double-click restores auto height', () => {
    render(<ConversationPane />);
    const textarea = screen.getByTestId('composer-input') as HTMLTextAreaElement;
    const handle = screen.getByTestId('composer-resize-handle');

    const pointer = (target: EventTarget, type: string, clientY: number) => {
      act(() => {
        target.dispatchEvent(new MouseEvent(type, { bubbles: true, cancelable: true, clientY }));
      });
    };

    pointer(handle, 'pointerdown', 500);
    pointer(window, 'pointermove', 420);
    pointer(window, 'pointerup', 420);

    // Dragging up by 80px grows the textarea and persists the manual height.
    expect(textarea.style.height).toBe('80px');
    expect(storage.getItem(COMPOSER_HEIGHT_KEY)).toBe('80');

    // Dragging far down clamps to the minimum manual height.
    pointer(handle, 'pointerdown', 500);
    pointer(window, 'pointermove', 2000);
    pointer(window, 'pointerup', 2000);
    expect(textarea.style.height).toBe('64px');

    // Double-click clears the manual height back to auto-grow.
    fireEvent.doubleClick(handle);
    expect(storage.getItem(COMPOSER_HEIGHT_KEY)).toBeNull();
    expect(textarea.style.height).toBe('auto');
  });

  it('restores a persisted composer height on mount', () => {
    storage.setItem(COMPOSER_HEIGHT_KEY, '180');
    render(<ConversationPane />);
    const textarea = screen.getByTestId('composer-input') as HTMLTextAreaElement;
    expect(textarea.style.height).toBe('180px');
  });

  it('expands to half-screen height in-flow where Enter inserts a newline and Cmd/Ctrl+Enter sends, and Esc collapses', async () => {
    const sendSpy = vi.fn();
    useNexStore.setState({ sendPromptOrSteer: sendSpy as never, composerText: '批量多行文本' });

    render(<ConversationPane />);
    const expandBtn = screen.getByTestId('composer-expand-btn');
    const textarea = screen.getByTestId('composer-input') as HTMLTextAreaElement;
    const expectedExpandedHeight = Math.min(
      560,
      Math.max(140, Math.round(window.innerHeight * 0.5) - 118),
    );
    expect(textarea.className).toContain('transition-[height]');

    fireEvent.click(expandBtn);
    // No modal backdrop: the composer simply grows in flow.
    expect(screen.queryByTestId('composer-expand-backdrop')).toBeNull();
    expect(screen.getByTestId('composer-expanded-hint')).toBeTruthy();
    expect(expandBtn.getAttribute('aria-expanded')).toBe('true');
    expect(textarea.style.height).toBe(`${expectedExpandedHeight}px`);
    expect(textarea.style.overflowY).toBe('auto');

    // Plain Enter in expanded mode must not be intercepted (browser inserts a newline).
    const plainEnter = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true });
    act(() => {
      textarea.dispatchEvent(plainEnter);
    });
    expect(plainEnter.defaultPrevented).toBe(false);
    expect(sendSpy).not.toHaveBeenCalled();

    // Cmd/Ctrl+Enter sends and collapses the expanded composer.
    const modEnter = new KeyboardEvent('keydown', {
      key: 'Enter',
      metaKey: true,
      bubbles: true,
      cancelable: true,
    });
    act(() => {
      textarea.dispatchEvent(modEnter);
    });
    expect(modEnter.defaultPrevented).toBe(true);
    expect(sendSpy).toHaveBeenCalledWith(undefined, 'follow_up');
    await waitFor(() => expect(expandBtn.getAttribute('aria-expanded')).toBe('false'));
    expect(screen.queryByTestId('composer-expanded-hint')).toBeNull();

    // Re-open and collapse with Escape.
    fireEvent.click(expandBtn);
    expect(expandBtn.getAttribute('aria-expanded')).toBe('true');
    fireEvent.keyDown(window, { key: 'Escape' });
    await waitFor(() => expect(expandBtn.getAttribute('aria-expanded')).toBe('false'));
  });

  it('still sends on plain Enter in the normal composer mode', () => {
    const sendSpy = vi.fn();
    useNexStore.setState({ sendPromptOrSteer: sendSpy as never, composerText: 'hello' });

    render(<ConversationPane />);
    const textarea = screen.getByTestId('composer-input');
    const enter = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true });
    act(() => {
      textarea.dispatchEvent(enter);
    });
    expect(enter.defaultPrevented).toBe(true);
    expect(sendSpy).toHaveBeenCalledWith(undefined, 'follow_up');
  });

  it('syncs highlight backdrop scrollbar gutter and scrollTop with textarea to prevent caret drift', () => {
    useNexStore.setState({
      composerText: '\u2060#WMS基础服务日志查询异常分析\u2060 多行文本测试\n',
    });

    render(<ConversationPane />);
    const textarea = screen.getByTestId('composer-input') as HTMLTextAreaElement;
    const backdrop = screen.getByTestId('composer-backdrop') as HTMLDivElement;

    // Simulate a 6px custom webkit vertical scrollbar consuming textarea inner width.
    Object.defineProperty(textarea, 'offsetWidth', { configurable: true, value: 420 });
    Object.defineProperty(textarea, 'clientWidth', { configurable: true, value: 414 });
    Object.defineProperty(textarea, 'scrollTop', { configurable: true, value: 24, writable: true });

    fireEvent.scroll(textarea);
    expect(backdrop.style.paddingRight).toBe('6px');
    expect(backdrop.scrollTop).toBe(24);
    // Trailing newline uses a zero-width placeholder rather than an extra blank line.
    expect(backdrop.textContent?.endsWith('\n\u200b')).toBe(true);
    expect(backdrop.textContent?.endsWith('\n\n ')).toBe(false);

    // When the scrollbar disappears, backdrop paddingRight resets cleanly.
    Object.defineProperty(textarea, 'clientWidth', { configurable: true, value: 420 });
    fireEvent.scroll(textarea);
    expect(backdrop.style.paddingRight).toBe('');
  });
});
