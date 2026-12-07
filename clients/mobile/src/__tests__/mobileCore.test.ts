import {
  applySessionEvent,
  buildTurnTimeline,
  emptyStreamState,
  formatMsg,
  safeStorageGet,
  safeStorageRemove,
  safeStorageSet,
  setPlatformStorage,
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
});
