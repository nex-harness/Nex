// Nex Browser Bridge - MV3 Service Worker
// Maintains an authenticated, resilient WebSocket connection to the local Nex Runner Bridge server
// and exposes unified tab/DOM/CDP (chrome.debugger) control across the user's daily Chrome tabs.

const DEFAULT_BRIDGE_URL = 'ws://127.0.0.1:19222/ws/bridge';
let ws = null;
let reconnectTimer = null;
const attachedTabs = new Set();

chrome.debugger?.onDetach?.addListener((source) => {
  if (source && typeof source.tabId === 'number') {
    attachedTabs.delete(source.tabId);
  }
});

async function getBridgeURL() {
  let baseUrl = DEFAULT_BRIDGE_URL;
  let token = '';
  try {
    const stored = await chrome.storage.local.get(['bridgeUrl', 'bridgeToken']);
    if (stored && typeof stored.bridgeUrl === 'string' && stored.bridgeUrl.trim()) {
      baseUrl = stored.bridgeUrl.trim();
    }
    if (stored && typeof stored.bridgeToken === 'string' && stored.bridgeToken.trim()) {
      token = stored.bridgeToken.trim();
    }
  } catch {
    // ignore storage read error
  }
  if (token) {
    try {
      const u = new URL(baseUrl);
      if (!u.searchParams.has('token')) {
        u.searchParams.set('token', token);
      }
      return u.toString();
    } catch {
      return `${baseUrl}${baseUrl.includes('?') ? '&' : '?'}token=${encodeURIComponent(token)}`;
    }
  }
  return baseUrl;
}

function scheduleReconnect() {
  if (reconnectTimer) return;
  reconnectTimer = setTimeout(() => {
    reconnectTimer = null;
    void connect();
  }, 3000);
}

async function resolveTargetTab(tabId) {
  if (tabId) {
    const num = Number(tabId);
    if (!Number.isNaN(num)) {
      try {
        return await chrome.tabs.get(num);
      } catch {
        // fallback to active tab
      }
    }
  }
  const tabs = await chrome.tabs.query({ active: true, lastFocusedWindow: true });
  if (tabs.length > 0) return tabs[0];
  const all = await chrome.tabs.query({});
  return all[0] || null;
}

async function ensureDebugger(tabId) {
  if (attachedTabs.has(tabId)) return;
  await chrome.debugger.attach({ tabId }, '1.3');
  attachedTabs.add(tabId);
}

async function sendCDP(tabId, method, params = {}) {
  await ensureDebugger(tabId);
  return await chrome.debugger.sendCommand({ tabId }, method, params);
}

async function handleCommand(cmd) {
  const { id, action, args = {} } = cmd;
  const reply = (ok, data, error) => {
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify({ id, ok, data, error }));
    }
  };

  try {
    if (action === 'list_tabs') {
      const tabs = await chrome.tabs.query({});
      reply(true, {
        tabs: tabs.map((t) => ({
          tab_id: String(t.id),
          url: t.url || '',
          title: t.title || '',
          active: Boolean(t.active),
        })),
      });
      return;
    }

    if (action === 'open' || action === 'new_tab') {
      const url = String(args.url || 'about:blank');
      if (action === 'open' && !args.new_tab) {
        const target = await resolveTargetTab(args.tab_id);
        if (target && target.id) {
          const updated = await chrome.tabs.update(target.id, { url, active: true });
          reply(true, { tab_id: String(updated.id), url: updated.url || url });
          return;
        }
      }
      const created = await chrome.tabs.create({ url, active: true });
      reply(true, { tab_id: String(created.id), url: created.url || url });
      return;
    }

    if (action === 'switch_tab') {
      const num = Number(args.tab_id);
      const updated = await chrome.tabs.update(num, { active: true });
      reply(true, { tab_id: String(updated.id), url: updated.url || '' });
      return;
    }

    if (action === 'close_tab') {
      const target = await resolveTargetTab(args.tab_id);
      if (target && target.id) {
        attachedTabs.delete(target.id);
        await chrome.tabs.remove(target.id);
      }
      reply(true, { closed: true });
      return;
    }

    const target = await resolveTargetTab(args.tab_id);
    if (!target || !target.id) {
      reply(false, null, 'no active tab available');
      return;
    }
    const tabId = target.id;

    if (action === 'back') {
      await chrome.tabs.goBack(tabId);
      const updated = await chrome.tabs.get(tabId);
      reply(true, { tab_id: String(tabId), url: updated.url || '', title: updated.title || '' });
      return;
    }

    if (action === 'forward') {
      await chrome.tabs.goForward(tabId);
      const updated = await chrome.tabs.get(tabId);
      reply(true, { tab_id: String(tabId), url: updated.url || '', title: updated.title || '' });
      return;
    }

    if (action === 'reload') {
      await chrome.tabs.reload(tabId);
      const updated = await chrome.tabs.get(tabId);
      reply(true, { tab_id: String(tabId), url: updated.url || '', title: updated.title || '' });
      return;
    }

    if (action === 'get_state') {
      const updated = await chrome.tabs.get(tabId);
      reply(true, {
        tab_id: String(tabId),
        url: updated.url || '',
        title: updated.title || '',
        viewport: { width: updated.width || 1280, height: updated.height || 720 },
      });
      return;
    }

    if (action === 'cdp') {
      const method = String(args.method || '').trim();
      if (!method) {
        reply(false, null, 'method is required for cdp');
        return;
      }
      const res = await sendCDP(tabId, method, args.params || {});
      reply(true, res || {});
      return;
    }

    if (action === 'set_viewport') {
      const width = Number(args.width) || 1280;
      const height = Number(args.height) || 720;
      await sendCDP(tabId, 'Emulation.setDeviceMetricsOverride', {
        width,
        height,
        deviceScaleFactor: 1,
        mobile: width <= 500,
      });
      reply(true, { width, height });
      return;
    }

    if (action === 'type') {
      const text = String(args.text ?? args.value ?? '');
      await sendCDP(tabId, 'Input.insertText', { text });
      reply(true, { typed: text.length });
      return;
    }

    if (action === 'press') {
      const key = String(args.key || '');
      await sendCDP(tabId, 'Input.dispatchKeyEvent', { type: 'rawKeyDown', key });
      if (key === 'Enter') {
        await sendCDP(tabId, 'Input.dispatchKeyEvent', { type: 'char', text: '\r' });
      } else if (key.length === 1) {
        await sendCDP(tabId, 'Input.dispatchKeyEvent', { type: 'char', text: key });
      }
      await sendCDP(tabId, 'Input.dispatchKeyEvent', { type: 'keyUp', key });
      reply(true, { pressed: key });
      return;
    }

    if (action === 'handle_dialog') {
      await sendCDP(tabId, 'Page.handleJavaScriptDialog', {
        accept: args.accept !== false,
        promptText: args.prompt_text || undefined,
      });
      reply(true, { handled: true });
      return;
    }

    if (action === 'wait') {
      const ms = Math.min(Math.max(Number(args.timeout_ms) || 1000, 50), 5000);
      await new Promise((r) => setTimeout(r, ms));
      reply(true, { waited_ms: ms });
      return;
    }

    if (action === 'eval') {
      const expr = String(args.expression || '');
      const results = await chrome.scripting.executeScript({
        target: { tabId },
        world: 'MAIN',
        func: (code) => {
          // eslint-disable-next-line no-eval
          return (0, eval)(code);
        },
        args: [expr],
      });
      reply(true, { value: results?.[0]?.result ?? null });
      return;
    }

    if (action === 'screenshot') {
      try {
        const res = await sendCDP(tabId, 'Page.captureScreenshot', {
          format: 'jpeg',
          quality: 82,
          captureBeyondViewport: Boolean(args.full_page),
        });
        if (res && res.data) {
          reply(true, { data: res.data, mime: 'image/jpeg', url: target.url || '' });
          return;
        }
      } catch {
        // Fallback to captureVisibleTab when debugger attach is declined
      }
      const dataUrl = await chrome.tabs.captureVisibleTab(target.windowId, { format: 'jpeg', quality: 82 });
      reply(true, { data_url: dataUrl, url: target.url || '' });
      return;
    }

    // Forward DOM actions (snapshot, click, fill, scroll) to content script
    const resp = await chrome.tabs.sendMessage(tabId, {
      source: 'nex-bridge',
      action,
      args,
    });
    if (resp && resp.ok) {
      reply(true, resp.data);
    } else {
      reply(false, null, resp?.error || 'content script returned no response');
    }
  } catch (err) {
    reply(false, null, err instanceof Error ? err.message : String(err));
  }
}

async function connect() {
  if (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING)) {
    return;
  }
  const url = await getBridgeURL();
  try {
    ws = new WebSocket(url);
    ws.onopen = () => {
      ws.send(JSON.stringify({ type: 'hello', client: 'nex-browser-ext', version: '0.2.0' }));
    };
    ws.onmessage = (ev) => {
      try {
        const msg = JSON.parse(ev.data);
        if (msg && msg.id && msg.action) {
          void handleCommand(msg);
        }
      } catch {
        // ignore malformed frames
      }
    };
    ws.onclose = () => {
      ws = null;
      scheduleReconnect();
    };
    ws.onerror = () => {
      try {
        ws?.close();
      } catch {
        // ignore
      }
    };
  } catch {
    ws = null;
    scheduleReconnect();
  }
}

chrome.alarms.create('nex-bridge-keepalive', { periodInMinutes: 1 });
chrome.alarms.onAlarm.addListener((alarm) => {
  if (alarm.name === 'nex-bridge-keepalive') {
    void connect();
  }
});

void connect();
