import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import {
  extractPathsFromUriList,
  formatPromptWithAttachedFiles,
  joinWorkspacePath,
  parseFileUriToPath,
  splitAttachedFilesFromUserText,
} from '../core/fileAttachments';
import { useNexStore } from '../core/store';
import { wsClient } from '../core/wsClient';
import { hostBridge } from '../host/bridge';
import { ConversationPane } from '../features/ConversationPane';
import { emptyStreamState } from '../core/reducer';

const BASE_RUNNER = {
  id: 'run_1',
  name: 'Local Mac',
  status: 'online' as const,
  workspace_default: '/Users/dev/workspace',
  capabilities: { tools: ['bash', 'read', 'edit', 'write'] },
};

const BASE_MODEL = {
  id: 'deepseek-chat',
  provider_id: 'mp',
  display_name: 'DeepSeek',
  supports_reasoning: true,
  context_window: 128000,
};

describe('fileAttachments helpers', () => {
  it('joins workspace and relative paths cleanly without double slashes', () => {
    expect(joinWorkspacePath('/Users/dev/repo/', 'spec.xmind')).toBe('/Users/dev/repo/spec.xmind');
    expect(joinWorkspacePath('/Users/dev/repo', '/already/abs.txt')).toBe('/already/abs.txt');
    expect(joinWorkspacePath('C:\\repo\\', 'a.txt')).toBe('C:\\repo\\a.txt');
    expect(joinWorkspacePath(undefined, 'a.txt')).toBe('a.txt');
  });

  it('formats and parses [Attached files] blocks with and without user text', () => {
    const files = [
      {
        id: 'f1',
        name: '测试用例.xmind',
        relPath: '测试用例.xmind',
        absPath: '/Users/dev/workspace/测试用例.xmind',
        size: 1024,
        status: 'done' as const,
      },
      {
        id: 'f2',
        name: 'pending.pdf',
        status: 'uploading' as const,
      },
    ];

    const withText = formatPromptWithAttachedFiles('帮我看下这个用例', files);
    expect(withText).toBe(
      '帮我看下这个用例\n\n[Attached files]\n- /Users/dev/workspace/测试用例.xmind',
    );
    expect(splitAttachedFilesFromUserText(withText)).toEqual({
      bodyText: '帮我看下这个用例',
      attachedFiles: [
        { path: '/Users/dev/workspace/测试用例.xmind', name: '测试用例.xmind' },
      ],
    });

    const filesOnly = formatPromptWithAttachedFiles('', files);
    expect(filesOnly).toBe('[Attached files]\n- /Users/dev/workspace/测试用例.xmind');
    expect(splitAttachedFilesFromUserText(filesOnly)).toEqual({
      bodyText: '',
      attachedFiles: [
        { path: '/Users/dev/workspace/测试用例.xmind', name: '测试用例.xmind' },
      ],
    });
  });

  it('decodes file:// URIs including spaces and CJK characters', () => {
    expect(parseFileUriToPath('file:///Users/dev/%E6%B5%8B%E8%AF%95%20dir')).toBe(
      '/Users/dev/测试 dir',
    );
    expect(extractPathsFromUriList('# comment\nfile:///Users/dev/a\nfile:///Users/dev/b\n')).toEqual([
      '/Users/dev/a',
      '/Users/dev/b',
    ]);
  });
});

describe('Composer file attachments and directory paste/drop', () => {
  const origUpload = useNexStore.getState().uploadWorkspaceFile;
  const origSendEnvelope = wsClient.sendEnvelope.bind(wsClient);
  const origGetClipboardFilePaths = hostBridge.getClipboardFilePaths.bind(hostBridge);

  beforeEach(() => {
    useNexStore.setState({
      locale: 'zh-CN',
      activeSessionId: 'sess_files_1',
      selectedRunnerId: BASE_RUNNER.id,
      selectedWorkspacePath: BASE_RUNNER.workspace_default,
      selectedProviderId: BASE_MODEL.provider_id,
      selectedModelId: BASE_MODEL.id,
      runners: [BASE_RUNNER as never],
      providers: [{ id: 'mp', name: 'MP', kind: 'openai_compat', enabled: true } as never],
      models: [BASE_MODEL as never],
      sessions: [
        {
          id: 'sess_files_1',
          runner_id: BASE_RUNNER.id,
          depth: 0,
          title: 'Files test',
          workspace_path: BASE_RUNNER.workspace_default,
          agent_profile_slug: 'main',
          model_id: BASE_MODEL.id,
          provider_id: BASE_MODEL.provider_id,
          permission_mode: 'full_access',
          status: 'idle',
          latest_context_tokens: 0,
          context_window_limit: 128000,
          created_at: 1,
          updated_at: 1,
          last_active_at: 1,
        },
      ],
      streams: {
        sess_files_1: emptyStreamState(),
      },
      composerText: '',
      composerSessionRefs: {},
      composerAttachments: [],
      composerAttachmentsBySession: {},
      composerFileAttachments: [],
      composerFileAttachmentsBySession: {},
      followUpQueues: {},
    });
  });

  afterEach(() => {
    cleanup();
    wsClient.sendEnvelope = origSendEnvelope;
    hostBridge.getClipboardFilePaths = origGetClipboardFilePaths;
    useNexStore.setState({
      uploadWorkspaceFile: origUpload,
      composerText: '',
      composerAttachments: [],
      composerAttachmentsBySession: {},
      composerFileAttachments: [],
      composerFileAttachmentsBySession: {},
    });
    vi.restoreAllMocks();
  });

  it('keeps uploaded files pinned above the composer, sends exact absPath to AI, and renders file chips in UserBubble', async () => {
    const uploadSpy = vi.fn(async () => ({
      relPath: 'keemart金桥V1.0履约_测试用例-20261230.xmind',
      absPath: '/Users/dev/workspace/keemart金桥V1.0履约_测试用例-20261230.xmind',
      name: 'keemart金桥V1.0履约_测试用例-20261230.xmind',
      size: 20480,
    }));
    const sendEnvelopeSpy = vi.fn();
    wsClient.sendEnvelope = sendEnvelopeSpy as never;
    useNexStore.setState({ uploadWorkspaceFile: uploadSpy });

    render(<ConversationPane />);
    const input = screen.getByTestId('composer-input') as HTMLTextAreaElement;

    const xmind = new File(['xmind-data'], 'keemart金桥V1.0履约_测试用例-20261230.xmind', {
      type: 'application/octet-stream',
    });
    fireEvent.paste(input, {
      clipboardData: {
        getData: () => '',
        items: [{ kind: 'file', type: xmind.type, getAsFile: () => xmind }],
      },
    });

    await waitFor(() => expect(uploadSpy).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(screen.getByTestId('composer-file-upload-done')).toBeTruthy());

    // Textarea remains clean (no `@filename` dumped into it) and file chip stays pinned with remove button
    expect(useNexStore.getState().composerText).toBe('');
    const chip = screen.getByTestId('composer-file-upload-done');
    expect(chip.textContent).toContain('keemart金桥V1.0履约_测试用例-20261230.xmind');
    expect(chip.getAttribute('title')).toBe(
      '/Users/dev/workspace/keemart金桥V1.0履约_测试用例-20261230.xmind',
    );
    expect(screen.getByRole('button', { name: '移除文件' })).toBeTruthy();

    // Send prompt with user text + attached file
    fireEvent.change(input, { target: { value: '帮我分析这个测试用例' } });
    fireEvent.click(screen.getByTestId('send-btn'));

    // Prompt sent to runner includes the exact absolute path
    expect(sendEnvelopeSpy).toHaveBeenCalledWith(
      'session.prompt',
      expect.objectContaining({
        text: '帮我分析这个测试用例\n\n[Attached files]\n- /Users/dev/workspace/keemart金桥V1.0履约_测试用例-20261230.xmind',
      }),
      expect.objectContaining({ session_id: 'sess_files_1' }),
    );

    // Composer file strip is cleared after send
    expect(useNexStore.getState().composerFileAttachments).toEqual([]);
    expect(screen.queryByTestId('composer-file-uploads')).toBeNull();

    // UserBubble displays the attached file as a clean chip above the text bubble
    await waitFor(() => expect(screen.getByTestId('user-attached-files')).toBeTruthy());
    const userChip = screen.getByTestId('user-attached-file-0');
    expect(userChip.textContent).toContain('keemart金桥V1.0履约_测试用例-20261230.xmind');
    expect(userChip.getAttribute('title')).toBe(
      '/Users/dev/workspace/keemart金桥V1.0履约_测试用例-20261230.xmind',
    );
  });

  it('inserts full directory path instead of uploading an empty file when pasting a folder', async () => {
    const uploadSpy = vi.fn();
    useNexStore.setState({ uploadWorkspaceFile: uploadSpy });
    hostBridge.getClipboardFilePaths = vi.fn(async () => [
      { path: '/Users/dev/Projects/my-folder', is_dir: true },
    ]);

    render(<ConversationPane />);
    const input = screen.getByTestId('composer-input') as HTMLTextAreaElement;

    const dirPlaceholder = new File([], 'my-folder', { type: '' });
    fireEvent.paste(input, {
      clipboardData: {
        getData: (fmt: string) => (fmt === 'text/plain' ? 'my-folder' : ''),
        items: [
          {
            kind: 'file',
            type: '',
            getAsFile: () => dirPlaceholder,
            webkitGetAsEntry: () => ({
              isDirectory: true,
              fullPath: '/my-folder',
              name: 'my-folder',
            }),
          },
        ],
      },
    });

    await waitFor(() =>
      expect(useNexStore.getState().composerText).toBe('/Users/dev/Projects/my-folder '),
    );
    expect(uploadSpy).not.toHaveBeenCalled();
    expect(screen.queryByTestId('composer-file-uploads')).toBeNull();
  });

  it('inserts directory path from file:// URI on drop and detects unreadable 0-byte directory handles', async () => {
    const uploadSpy = vi.fn();
    useNexStore.setState({ uploadWorkspaceFile: uploadSpy });
    hostBridge.getClipboardFilePaths = vi.fn(async () => []);

    render(<ConversationPane />);
    const input = screen.getByTestId('composer-input') as HTMLTextAreaElement;

    // Simulate a directory drop with an unreadable 0-byte File and text/uri-list (no webkitGetAsEntry)
    const unreadableDirFile = new File([], 'dropped-dir', { type: '' });
    Object.defineProperty(unreadableDirFile, 'slice', {
      value: () => ({
        arrayBuffer: () => Promise.reject(new DOMException('Directory is not readable', 'NotReadableError')),
      }),
    });

    fireEvent.drop(input, {
      dataTransfer: {
        types: ['Files', 'text/uri-list'],
        getData: (fmt: string) =>
          fmt === 'text/uri-list' ? 'file:///Users/dev/Projects/dropped-dir' : '',
        items: [{ kind: 'file', type: '', getAsFile: () => unreadableDirFile }],
        files: [unreadableDirFile],
      },
    });

    await waitFor(() =>
      expect(useNexStore.getState().composerText).toBe('/Users/dev/Projects/dropped-dir '),
    );
    expect(uploadSpy).not.toHaveBeenCalled();
    expect(screen.queryByTestId('composer-file-uploads')).toBeNull();
  });
});
