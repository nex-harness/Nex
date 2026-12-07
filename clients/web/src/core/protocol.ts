export const PTY_BINARY_STDIN = 0x01;
export const PTY_BINARY_STDOUT = 0x02;
export const BROWSER_BINARY_SCREENCAST = 0x10;
export const PTY_ID_HEADER_LEN = 36;

export interface Envelope<T = unknown> {
  v: number;
  id: string;
  reply_to?: string;
  type: string;
  ts: number;
  session_id?: string;
  runner_id?: string;
  seq?: number;
  payload?: T;
}

const textEncoder = new TextEncoder();
const textDecoder = new TextDecoder();

/**
 * Packs a zero-base64 binary WebSocket frame matching Go `protocol.EncodePTYBinaryFrame`:
 * [1 byte OpCode][36 bytes ASCII/UUID padded PTY ID][Raw UTF-8/ANSI Bytes]
 */
export function encodePTYBinaryFrame(op: number, ptyId: string, data: Uint8Array | string): Uint8Array {
  const payload = typeof data === 'string' ? textEncoder.encode(data) : data;
  const idBytes = textEncoder.encode(ptyId);
  const frame = new Uint8Array(1 + PTY_ID_HEADER_LEN + payload.length);
  frame[0] = op;
  frame.set(idBytes.subarray(0, PTY_ID_HEADER_LEN), 1);
  frame.set(payload, 1 + PTY_ID_HEADER_LEN);
  return frame;
}

/**
 * Unpacks a binary PTY WebSocket frame into { op, ptyId, data }.
 */
export function decodePTYBinaryFrame(raw: ArrayBuffer | Uint8Array): {
  op: number;
  ptyId: string;
  data: Uint8Array;
} | null {
  const bytes = raw instanceof Uint8Array ? raw : new Uint8Array(raw);
  if (bytes.length < 1 + PTY_ID_HEADER_LEN) {
    return null;
  }
  const op = bytes[0];
  let end = 1 + PTY_ID_HEADER_LEN;
  while (end > 1 && bytes[end - 1] === 0) {
    end--;
  }
  const ptyId = textDecoder.decode(bytes.subarray(1, end));
  const data = bytes.subarray(1 + PTY_ID_HEADER_LEN);
  return { op, ptyId, data };
}

export function formatCompactTokens(n: number): string {
  if (n >= 1_000_000) {
    const m = n / 1_000_000;
    return `${m % 1 === 0 ? m.toFixed(0) : m.toFixed(1)}M`;
  }
  if (n >= 1_000) {
    return `${(n / 1_000).toFixed(1)}K`;
  }
  return String(n);
}

const memoryStorageFallback = new Map<string, string>();

export function safeStorageGet(key: string): string | null {
  try {
    if (typeof localStorage !== 'undefined' && typeof localStorage.getItem === 'function') {
      return localStorage.getItem(key);
    }
  } catch {
    // ignore storage access errors
  }
  return memoryStorageFallback.has(key) ? memoryStorageFallback.get(key)! : null;
}

export function safeStorageSet(key: string, value: string): void {
  try {
    if (typeof localStorage !== 'undefined' && typeof localStorage.setItem === 'function') {
      localStorage.setItem(key, value);
      return;
    }
  } catch {
    // ignore storage quota/access errors
  }
  memoryStorageFallback.set(key, value);
}

export function safeStorageRemove(key: string): void {
  try {
    if (typeof localStorage !== 'undefined' && typeof localStorage.removeItem === 'function') {
      localStorage.removeItem(key);
      return;
    }
  } catch {
    // ignore storage access errors
  }
  memoryStorageFallback.delete(key);
}

let authRequiredHandler: (() => void) | null = null;
let runtimeServerUrl = '';
let runtimeAuthToken = '';

export function setAuthRequiredHandler(fn: (() => void) | null): void {
  authRequiredHandler = fn;
}

export function setRuntimeServerUrl(url: string): void {
  runtimeServerUrl = url ? url.trim().replace(/\/+$/, '') : '';
}

export function getRuntimeServerUrl(): string {
  return runtimeServerUrl;
}

export function setRuntimeAuthToken(token: string): void {
  runtimeAuthToken = token ? token.trim() : '';
}

export function getRuntimeAuthToken(): string {
  return runtimeAuthToken;
}

export function isEmbeddedMyGoHost(): boolean {
  if (typeof window === 'undefined') return false;
  const proto = window.location?.protocol || '';
  const host = (window.location?.hostname || '').toLowerCase();
  return proto === 'mygo:' || host === 'mygo.localhost' || host.endsWith('.mygo.localhost');
}

export function resolveApiBase(): string {
  if (typeof window === 'undefined') return 'http://127.0.0.1:8080';
  if (runtimeServerUrl) return runtimeServerUrl;
  const override = safeStorageGet('nex.server.url');
  if (override) return override.replace(/\/+$/, '');
  if (isEmbeddedMyGoHost()) return '';
  return window.location.origin;
}

export function resolveWsUrl(): string {
  const base = resolveApiBase();
  const token = runtimeAuthToken || safeStorageGet('nex.auth.token');
  const query = token ? `?token=${encodeURIComponent(token)}` : '';
  if (base.startsWith('https://')) {
    return 'wss://' + base.slice('https://'.length) + '/ws/client' + query;
  }
  if (base.startsWith('http://')) {
    return 'ws://' + base.slice('http://'.length) + '/ws/client' + query;
  }
  return `ws://127.0.0.1:8080/ws/client${query}`;
}

function buildAuthHeaders(extra?: HeadersInit, includeJsonContentType = true): Record<string, string> {
  const headers: Record<string, string> = includeJsonContentType ? { 'Content-Type': 'application/json' } : {};
  const token = runtimeAuthToken || safeStorageGet('nex.auth.token');
  if (token) {
    headers.Authorization = `Bearer ${token}`;
  }
  if (extra) {
    if (extra instanceof Headers) {
      extra.forEach((v, k) => {
        headers[k] = v;
      });
    } else if (Array.isArray(extra)) {
      for (const [k, v] of extra) headers[k] = v;
    } else {
      Object.assign(headers, extra);
    }
  }
  return headers;
}

export async function apiFetch<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(`${resolveApiBase()}${path}`, {
    credentials: 'same-origin',
    ...init,
    headers: buildAuthHeaders(init?.headers, true),
  });
  if (res.status === 401 && !path.startsWith('/api/v1/auth/')) {
    authRequiredHandler?.();
  }
  if (!res.ok) {
    const errText = await res.text();
    throw new Error(`API ${res.status}: ${errText}`);
  }
  return (await res.json()) as T;
}

export async function apiFetchText(path: string): Promise<string> {
  const res = await fetch(`${resolveApiBase()}${path}`, {
    credentials: 'same-origin',
    headers: buildAuthHeaders(undefined, false),
  });
  if (res.status === 401) {
    authRequiredHandler?.();
  }
  if (!res.ok) {
    throw new Error(`Blob fetch ${res.status}`);
  }
  return await res.text();
}

export async function apiFetchBlob(
  path: string,
  init?: RequestInit,
): Promise<{ blob: Blob; filename: string }> {
  const isJsonBody = typeof init?.body === 'string';
  const res = await fetch(`${resolveApiBase()}${path}`, {
    credentials: 'same-origin',
    ...init,
    headers: buildAuthHeaders(init?.headers, isJsonBody),
  });
  if (res.status === 401 && !path.startsWith('/api/v1/auth/')) {
    authRequiredHandler?.();
  }
  if (!res.ok) {
    const errText = await res.text();
    throw new Error(`API ${res.status}: ${errText}`);
  }
  const cd = res.headers.get('Content-Disposition') || '';
  const match = /filename="?([^";\r\n]+)"?/i.exec(cd);
  const filename = match?.[1] || '';
  return { blob: await res.blob(), filename };
}

export async function apiUploadForm<T>(path: string, formData: FormData): Promise<T> {
  const res = await fetch(`${resolveApiBase()}${path}`, {
    method: 'POST',
    credentials: 'same-origin',
    headers: buildAuthHeaders(undefined, false),
    body: formData,
  });
  if (res.status === 401 && !path.startsWith('/api/v1/auth/')) {
    authRequiredHandler?.();
  }
  if (!res.ok) {
    const errText = await res.text();
    throw new Error(`API ${res.status}: ${errText}`);
  }
  return (await res.json()) as T;
}
