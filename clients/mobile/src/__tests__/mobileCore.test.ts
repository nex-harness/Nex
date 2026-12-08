import {
  applySessionEvent,
  buildComposerSlashCommands,
  buildTurnTimeline,
  detectComposerAutocomplete,
  emptyStreamState,
  formatMsg,
  partitionTurnTimeline,
  safeStorageGet,
  safeStorageRemove,
  safeStorageSet,
  setPlatformStorage,
  wsClient,
} from '@nex/shared';
import { computeResponsiveLayout } from '@/theme/useResponsiveLayout';

function parsePairingQRForTest(raw: string): { url: string; token?: string; name?: string } | null {
  const s = raw.trim();
  if (!s) return null;
  try {
    if (/^nex:\/\//i.test(s)) {
      const normalized = s.replace(/^nex:\/\//i, 'https://nex.local/');
      const u = new URL(normalized);
      const target = u.searchParams.get('url') || u.searchParams.get('server') || '';
      const token = u.searchParams.get('token') || undefined;
      const name = u.searchParams.get('name') || undefined;
      if (target) return { url: target.replace(/\/+$/, ''), token, name };
    }
    if (/^https?:\/\//i.test(s)) {
      const u = new URL(s);
      const token = u.searchParams.get('token') || undefined;
      const base = `${u.protocol}//${u.host}${u.pathname === '/' ? '' : u.pathname}`.replace(/\/+$/, '');
      return { url: base, token };
    }
  } catch {
    return null;
  }
  return null;
}

describe('@nex/shared integration in React Native runtime', () => {
  it('routes storage calls through injected PlatformStorage adapter', () => {
    const backing = new Map<string, string>();
    setPlatformStorage({
      getItem: (k) => (backing.has(k) ? backing.get(k)! : null),
      setItem: (k, v) => {
        backing.set(k, v);
      },
      removeItem: (k) => {
        backing.delete(k);
      },
    });
    safeStorageSet('nex.server.url', 'https://nex.tylinux.cn');
    expect(safeStorageGet('nex.server.url')).toBe('https://nex.tylinux.cn');
    safeStorageRemove('nex.server.url');
    expect(safeStorageGet('nex.server.url')).toBeNull();
  });

  it('builds chronological timeline nodes (prose surfaced, explore & browser grouped)', () => {
    const sid = 'sess_mobile_1';
    let s = applySessionEvent(emptyStreamState(), 'run_mac', {
      session_id: sid,
      seq: 1,
      turn_idx: 0,
      event_type: 'message_end',
      payload: {
        message: {
          role: 'assistant',
          content: [
            { type: 'thinking', thinking: 'Checking auth handler' },
            { type: 'text', text: 'Let me inspect auth.go first.' },
            { type: 'tool_call', tool_call_id: 't1', tool_name: 'read', arguments: { file_path: 'auth.go' } },
            { type: 'tool_call', tool_call_id: 't2', tool_name: 'grep', arguments: { pattern: '401' } },
            { type: 'tool_call', tool_call_id: 't3', tool_name: 'bash', arguments: { command: 'go test ./...' } },
            { type: 'tool_call', tool_call_id: 't4', tool_name: 'browser', arguments: { action: 'open', url: 'http://localhost:8080' } },
            { type: 'tool_call', tool_call_id: 't5', tool_name: 'browser', arguments: { action: 'screenshot' } },
          ],
        },
      },
    });
    s = applySessionEvent(s, 'run_mac', {
      session_id: sid,
      seq: 2,
      turn_idx: 0,
      event_type: 'tool_execution_end',
      payload: { tool_call_id: 't1', tool_name: 'read', tool_result: { output: 'ok', is_error: false } },
    });
    s = applySessionEvent(s, 'run_mac', {
      session_id: sid,
      seq: 3,
      turn_idx: 0,
      event_type: 'tool_execution_end',
      payload: { tool_call_id: 't2', tool_name: 'grep', tool_result: { output: 'ok', is_error: false } },
    });

    const nodes = buildTurnTimeline(s.items[0]!);
    expect(nodes.map((n) => n.kind)).toEqual([
      'thinking',
      'text',
      'explore_group',
      'tool',
      'browser_group',
    ]);
  });

  it('provides localized zh-CN and en-US copy for mobile sessions, pickers, and server switching', () => {
    expect(formatMsg('zh-CN', 'mobile.sessions.tabRecent')).toBe('最近');
    expect(formatMsg('zh-CN', 'mobile.sessions.tabByRunner')).toBe('按设备');
    expect(formatMsg('en-US', 'mobile.sessions.tabByRunner')).toBe('By Runner');
    expect(formatMsg('zh-CN', 'mobile.picker.runnerTitle')).toBe('选择设备与工作区');
    expect(formatMsg('zh-CN', 'mobile.picker.modelTitle')).toBe('模型与思考强度');
    expect(formatMsg('zh-CN', 'mobile.settings.switchServer')).toBe('切换');
    expect(formatMsg('en-US', 'mobile.chat.approvalRequired', { tool: 'bash' })).toContain('bash');
  });

  it('parses nex:// and https:// pairing QR strings', () => {
    expect(parsePairingQRForTest('nex://connect?url=https://nex.tylinux.cn&token=abc&name=Home')).toEqual({
      url: 'https://nex.tylinux.cn',
      token: 'abc',
      name: 'Home',
    });
    expect(parsePairingQRForTest('https://nex.tylinux.cn/?token=xyz')).toEqual({
      url: 'https://nex.tylinux.cn',
      token: 'xyz',
    });
    expect(parsePairingQRForTest('not a url')).toBeNull();
  });

  it('adapts layout cleanly for iPhone portrait, iPad portrait, and iPad landscape split view', () => {
    const iphone = computeResponsiveLayout(393, 852);
    expect(iphone.isTablet).toBe(false);
    expect(iphone.useSplitView).toBe(false);

    const ipadPortrait = computeResponsiveLayout(768, 1024);
    expect(ipadPortrait.isTablet).toBe(true);
    expect(ipadPortrait.useSplitView).toBe(false);

    const ipadLandscape = computeResponsiveLayout(1366, 1024);
    expect(ipadLandscape.isTablet).toBe(true);
    expect(ipadLandscape.isLandscape).toBe(true);
    expect(ipadLandscape.useSplitView).toBe(true);
    expect(ipadLandscape.sidebarWidth).toBe(320);

    const ipadMiniLandscape = computeResponsiveLayout(1024, 768);
    expect(ipadMiniLandscape.useSplitView).toBe(true);
    expect(ipadMiniLandscape.sidebarWidth).toBe(288);
  });

  it('partitions turn timeline into process summary and final prose cleanly', () => {
    const sid = 'sess_mobile_partition';
    let s = applySessionEvent(emptyStreamState(), 'run_mac', {
      session_id: sid,
      seq: 1,
      turn_idx: 0,
      event_type: 'message_end',
      created_at: 1000,
      payload: {
        message: {
          role: 'assistant',
          content: [
            { type: 'thinking', thinking: 'Planning edits' },
            { type: 'text', text: 'Interim narration before editing.' },
            { type: 'tool_call', tool_call_id: 'tc1', tool_name: 'edit', arguments: { file_path: 'app/chat.tsx' } },
          ],
        },
      },
    });
    s = applySessionEvent(s, 'run_mac', {
      session_id: sid,
      seq: 2,
      turn_idx: 0,
      event_type: 'tool_execution_end',
      created_at: 1006,
      payload: {
        tool_call_id: 'tc1',
        tool_name: 'edit',
        tool_result: {
          output: 'ok',
          is_error: false,
          additions: 24,
          deletions: 6,
        },
      },
    });
    s = applySessionEvent(s, 'run_mac', {
      session_id: sid,
      seq: 3,
      turn_idx: 0,
      event_type: 'message_end',
      created_at: 1008,
      payload: {
        message: {
          role: 'assistant',
          content: [{ type: 'text', text: 'Final polished summary for user.' }],
        },
      },
    });
    s = applySessionEvent(s, 'run_mac', {
      session_id: sid,
      seq: 4,
      turn_idx: 0,
      event_type: 'agent_end',
      payload: {},
    });

    const nodes = buildTurnTimeline(s.items[0]!);
    const part = partitionTurnTimeline(nodes, { streaming: false });
    expect(part.canCollapseProcess).toBe(true);
    expect(part.finalNodes).toHaveLength(1);
    expect(part.finalNodes[0]?.kind).toBe('text');
    expect(part.summary.toolCount).toBe(1);
    expect(part.summary.thinkingCount).toBe(1);
    expect(part.summary.stepCount).toBe(2);
    expect(part.summary.editedFiles).toBe(1);
    expect(part.summary.additions).toBe(24);
    expect(part.summary.deletions).toBe(6);

    // Drawer & process i18n keys present in both locales
    expect(formatMsg('zh-CN', 'mobile.drawer.chats')).toBe('对话');
    expect(formatMsg('en-US', 'mobile.drawer.runners')).toBe('Runners & Workspaces');
    expect(formatMsg('zh-CN', 'chat.process.completedSteps', { count: 5 })).toBe('已完成 5 步');
  });

  it('sends WS envelopes safely even when crypto.randomUUID is unavailable (Hermes runtime)', () => {
    const origCrypto = globalThis.crypto;
    try {
      Object.defineProperty(globalThis, 'crypto', {
        value: {},
        configurable: true,
        writable: true,
      });
      const id = wsClient.sendEnvelope('client.subscribe', { session_id: 'sess_hermes', last_seen_seq: 0 });
      expect(id.startsWith('cli_')).toBe(true);
      expect(id.length).toBeGreaterThan(20);
    } finally {
      Object.defineProperty(globalThis, 'crypto', {
        value: origCrypto,
        configurable: true,
        writable: true,
      });
    }
  });

  it('detects /commands, @file mentions, and #session references and builds slash command catalog', () => {
    expect(detectComposerAutocomplete('/pl', 3)).toEqual({
      kind: 'slash',
      query: 'pl',
      replaceStart: 0,
      replaceEnd: 3,
    });
    expect(detectComposerAutocomplete('check @app/chat', 15)).toEqual({
      kind: 'mention',
      query: 'app/chat',
      replaceStart: 6,
      replaceEnd: 15,
    });
    expect(detectComposerAutocomplete('see #sess_1', 11)).toEqual({
      kind: 'session',
      query: 'sess_1',
      replaceStart: 4,
      replaceEnd: 11,
    });
    expect(detectComposerAutocomplete('hello /not-start', 16)).toBeNull();

    const commands = buildComposerSlashCommands({
      locale: 'zh-CN',
      workflows: [
        {
          id: 'wf1',
          name: 'release',
          title: 'Release',
          description: 'Ship release',
          kind: 'prompt',
          body: '',
          enabled: true,
        },
      ],
      skills: [
        {
          id: 'sk1',
          name: 'swiftui',
          description: 'SwiftUI helper',
          body: '',
          enabled: true,
          scope: 'global',
        } as never,
      ],
    });
    expect(commands.some((c) => c.command === '/plan')).toBe(true);
    expect(commands.some((c) => c.command === '/release')).toBe(true);
    expect(commands.some((c) => c.command === '/swiftui')).toBe(true);
    expect(formatMsg('zh-CN', 'mobile.picker.modeShortFullAccess')).toBe('完全');
    expect(formatMsg('zh-CN', 'mobile.picker.modeShortInteractive')).toBe('询问');
  });
});
