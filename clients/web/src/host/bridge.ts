import { isMyGo } from 'mygo-runtime';
import { installDesktopThemeColorSync } from './desktopTheme';
import {
  type ClipboardFileEntry,
  type DesktopRuntimeMetrics,
  events,
  type HostInfo,
  NexHost,
  type PairedHostProfile,
  type TransportStatus,
  type UpdateDownloadProgress,
} from './mygo.gen';

export type HostKind = 'browser' | 'mygo-desktop' | 'mygo-mobile';
export type HostPlatform = 'web' | 'darwin' | 'linux' | 'win32' | 'ios' | 'android';

export type { ClipboardFileEntry, DesktopRuntimeMetrics, HostInfo, PairedHostProfile, TransportStatus, UpdateDownloadProgress };

export interface ApprovalNotification {
  sessionId: string;
  runnerName: string;
  toolName: string;
}

export type NotificationPermissionState = 'granted' | 'denied' | 'default' | 'unsupported' | 'native';

export interface SystemNotificationPayload {
  title: string;
  body: string;
  sessionId?: string;
  tag?: string;
  onClick?: () => void;
}

export interface NotifyDeliveryResult {
  delivered: boolean;
  reason?: 'permission_required' | 'permission_denied' | 'unsupported' | 'error';
}

export interface HostBridge {
  readonly kind: HostKind;
  readonly platform: HostPlatform;
  getHostInfo(): Promise<HostInfo | null>;
  getRuntimeMetrics(): Promise<DesktopRuntimeMetrics | null>;
  triggerHostGC(): Promise<DesktopRuntimeMetrics | null>;
  setServerUrl(rawUrl: string): Promise<HostInfo>;
  switchConnectionMode(mode: 'local' | 'remote', serverUrl?: string): Promise<HostInfo>;
  pairWithURI(rawURI: string, deviceName?: string): Promise<HostInfo>;
  connectPairedHost(nodeID: string): Promise<HostInfo>;
  removePairedHost(nodeID: string): Promise<HostInfo>;
  remoteStatus(): Promise<TransportStatus | null>;
  reconnectRemote(): Promise<TransportStatus | null>;
  onRemoteStatus(cb: (st: TransportStatus) => void): () => void;
  onPairInvite(cb: (rawURI: string) => void): () => void;
  getAuthToken(serverUrl?: string): Promise<string | null>;
  setAuthToken(token: string, serverUrl?: string): Promise<void>;
  clearAuthToken(serverUrl?: string): Promise<void>;
  hasSavedPassword(serverUrl?: string): Promise<boolean>;
  setSavedPassword(password: string, serverUrl?: string): Promise<void>;
  unlockSavedPassword(serverUrl?: string, reason?: string): Promise<string | null>;
  clearSavedPassword(serverUrl?: string): Promise<void>;
  getNotificationPermission(): NotificationPermissionState;
  requestNotificationPermission(): Promise<NotificationPermissionState>;
  isWindowFocused(): boolean;
  notify(payload: SystemNotificationPayload): Promise<NotifyDeliveryResult>;
  notifyApprovalRequested(payload: ApprovalNotification): Promise<void>;
  haptic(style: 'selection' | 'light' | 'medium' | 'heavy' | 'success' | 'warning' | 'error'): void;
  pickDirectory(): Promise<string | null>;
  getClipboardFilePaths(): Promise<ClipboardFileEntry[]>;
  saveTextFile(defaultFilename: string, content: string): Promise<boolean>;
  exportBackupToFile(
    defaultFilename: string,
    password: string,
    includeBlobs: boolean,
  ): Promise<{ handled: boolean; path?: string; cancelled?: boolean }>;
  openExternal(rawUrl: string): Promise<void>;
  downloadUpdate(downloadUrl: string, assetName: string, version: string): Promise<UpdateDownloadProgress>;
  installUpdate(localPath: string): Promise<void>;
  onUpdateProgress(cb: (p: UpdateDownloadProgress) => void): () => void;
  shareText(text: string, rawUrl?: string): Promise<void>;
  onAppResume(cb: (ts: number) => void): () => void;
  onOpenSession(cb: (sessionId: string) => void): () => void;
  onOpenSettings(cb: (section: string) => void): () => void;
  onNewTask(cb: () => void): () => void;
  onCheckUpdates(cb: () => void): () => void;
  onServerChanged(cb: (info: HostInfo) => void): () => void;
  getDeviceFontScale(): number;
  setDeviceFontScale(px: number): void;
}

declare global {
  interface Window {
    __MYGO_IPC__?: {
      platform?: 'desktop' | 'mobile';
      getAuthToken?: () => Promise<string>;
      setAuthToken?: (token: string) => Promise<void>;
      notify?: (title: string, body: string) => Promise<void>;
      haptic?: (style: string) => void;
    };
  }
}

const TOKEN_KEY = 'nex.auth.token';
const SERVER_KEY = 'nex.server.url';
const FONT_SCALE_KEY = 'nex.device.font_px';

function detectPlatform(): HostPlatform {
  if (typeof window === 'undefined') return 'web';
  const mygoRt = (globalThis as { mygo?: { platform?: string } }).mygo;
  if (mygoRt?.platform) {
    const p = String(mygoRt.platform).toLowerCase();
    if (p === 'darwin' || p === 'linux' || p === 'win32' || p === 'ios' || p === 'android') {
      return p;
    }
  }
  if (window.__MYGO_IPC__?.platform === 'mobile') {
    return 'ios';
  }
  if (window.__MYGO_IPC__?.platform === 'desktop') {
    return 'darwin';
  }
  return 'web';
}

export function createHostBridge(): HostBridge {
  const platform = detectPlatform();
  const hasNativeMyGo = isMyGo();
  const legacyIpc = typeof window !== 'undefined' ? window.__MYGO_IPC__ : undefined;

  const kind: HostKind = hasNativeMyGo
    ? platform === 'ios' || platform === 'android'
      ? 'mygo-mobile'
      : 'mygo-desktop'
    : legacyIpc
      ? legacyIpc.platform === 'mobile'
        ? 'mygo-mobile'
        : 'mygo-desktop'
      : 'browser';

  if (hasNativeMyGo) {
    // Keep the native desktop window background/titlebar in sync with the web theme.
    installDesktopThemeColorSync();
  }

  const tokenStorageKey = (serverUrl?: string) =>
    serverUrl ? `${TOKEN_KEY}.${serverUrl}` : TOKEN_KEY;

  return {
    kind,
    platform,

    async getHostInfo(): Promise<HostInfo | null> {
      if (hasNativeMyGo) {
        try {
          return await NexHost.info();
        } catch {
          return null;
        }
      }
      return null;
    },

    async getRuntimeMetrics(): Promise<DesktopRuntimeMetrics | null> {
      if (hasNativeMyGo) {
        try {
          return await NexHost.runtimeMetrics();
        } catch {
          return null;
        }
      }
      return null;
    },

    async triggerHostGC(): Promise<DesktopRuntimeMetrics | null> {
      if (hasNativeMyGo) {
        try {
          return await NexHost.triggerGC();
        } catch {
          return null;
        }
      }
      return null;
    },

    async setServerUrl(rawUrl: string): Promise<HostInfo> {
      if (hasNativeMyGo) {
        return await NexHost.setServerURL(rawUrl);
      }
      const normalized = rawUrl.trim().replace(/\/+$/, '');
      try {
        localStorage.setItem(SERVER_KEY, normalized);
      } catch {
        // ignore storage errors
      }
      return {
        platform,
        form_factor: kind === 'mygo-mobile' ? 'mobile' : 'desktop',
        version: '0.3.0',
        connection_mode: normalized ? 'remote' : 'unconfigured',
        server_url: normalized,
        paired_hosts: [],
        supports_local_mode: false,
        notifications_supported: false,
        recent_servers: normalized ? [normalized] : [],
      };
    },

    async switchConnectionMode(mode: 'local' | 'remote', serverUrl = ''): Promise<HostInfo> {
      if (hasNativeMyGo) {
        return await NexHost.switchMode(mode, serverUrl);
      }
      if (mode === 'remote' && serverUrl) {
        return this.setServerUrl(serverUrl);
      }
      return {
        platform,
        form_factor: kind === 'mygo-mobile' ? 'mobile' : 'desktop',
        version: '0.3.0',
        connection_mode: 'unconfigured',
        server_url: '',
        paired_hosts: [],
        supports_local_mode: false,
        notifications_supported: false,
        recent_servers: [],
      };
    },

    async pairWithURI(rawURI: string, deviceName = ''): Promise<HostInfo> {
      if (!hasNativeMyGo) {
        throw new Error('Paired remote tunnels require the Nex desktop or mobile app.');
      }
      return await NexHost.pairWithURI(rawURI, deviceName);
    },

    async connectPairedHost(nodeID: string): Promise<HostInfo> {
      if (!hasNativeMyGo) {
        throw new Error('Paired remote tunnels require the Nex desktop or mobile app.');
      }
      return await NexHost.connectPairedHost(nodeID);
    },

    async removePairedHost(nodeID: string): Promise<HostInfo> {
      if (!hasNativeMyGo) {
        throw new Error('Paired remote tunnels require the Nex desktop or mobile app.');
      }
      return await NexHost.removePairedHost(nodeID);
    },

    async remoteStatus(): Promise<TransportStatus | null> {
      if (!hasNativeMyGo) return null;
      try {
        return await NexHost.remoteStatus();
      } catch {
        return null;
      }
    },

    async reconnectRemote(): Promise<TransportStatus | null> {
      if (!hasNativeMyGo) return null;
      try {
        return await NexHost.reconnectRemote();
      } catch {
        return null;
      }
    },

    async getAuthToken(serverUrl?: string): Promise<string | null> {
      if (hasNativeMyGo) {
        try {
          return (await NexHost.getAuthToken(serverUrl || '')) || null;
        } catch {
          // fall through to storage fallback
        }
      }
      if (legacyIpc?.getAuthToken) {
        return (await legacyIpc.getAuthToken()) || null;
      }
      try {
        return localStorage.getItem(tokenStorageKey(serverUrl)) || localStorage.getItem(TOKEN_KEY);
      } catch {
        return null;
      }
    },

    async setAuthToken(token: string, serverUrl?: string): Promise<void> {
      if (hasNativeMyGo) {
        await NexHost.setAuthToken(serverUrl || '', token);
      }
      if (legacyIpc?.setAuthToken) {
        await legacyIpc.setAuthToken(token);
      }
      try {
        localStorage.setItem(tokenStorageKey(serverUrl), token);
        localStorage.setItem(TOKEN_KEY, token);
      } catch {
        // ignore storage quota errors
      }
    },

    async clearAuthToken(serverUrl?: string): Promise<void> {
      if (hasNativeMyGo) {
        await NexHost.clearAuthToken(serverUrl || '');
      }
      try {
        localStorage.removeItem(tokenStorageKey(serverUrl));
        localStorage.removeItem(TOKEN_KEY);
      } catch {
        // ignore storage errors
      }
    },

    async hasSavedPassword(serverUrl?: string): Promise<boolean> {
      if (!hasNativeMyGo) return false;
      try {
        return Boolean(await NexHost.hasSavedPassword(serverUrl || ''));
      } catch {
        return false;
      }
    },

    async setSavedPassword(password: string, serverUrl?: string): Promise<void> {
      if (!hasNativeMyGo) return;
      await NexHost.setSavedPassword(serverUrl || '', password);
    },

    async unlockSavedPassword(serverUrl?: string, reason = ''): Promise<string | null> {
      if (!hasNativeMyGo) return null;
      const pwd = await NexHost.unlockSavedPassword(serverUrl || '', reason);
      return pwd || null;
    },

    async clearSavedPassword(serverUrl?: string): Promise<void> {
      if (!hasNativeMyGo) return;
      try {
        await NexHost.clearSavedPassword(serverUrl || '');
      } catch {
        // ignore
      }
    },

    getNotificationPermission(): NotificationPermissionState {
      if (hasNativeMyGo || legacyIpc) {
        return 'native';
      }
      if (typeof Notification === 'undefined') {
        return 'unsupported';
      }
      return Notification.permission;
    },

    async requestNotificationPermission(): Promise<NotificationPermissionState> {
      if (hasNativeMyGo || legacyIpc) {
        return 'native';
      }
      if (typeof Notification === 'undefined' || typeof Notification.requestPermission !== 'function') {
        return 'unsupported';
      }
      try {
        return await Notification.requestPermission();
      } catch {
        return Notification.permission;
      }
    },

    isWindowFocused(): boolean {
      if (typeof document !== 'undefined' && document.visibilityState === 'hidden') {
        return false;
      }
      if (hasNativeMyGo) {
        const mygoRt = (globalThis as { mygo?: { windowActive?: boolean } }).mygo;
        if (typeof mygoRt?.windowActive === 'boolean') {
          return mygoRt.windowActive;
        }
      }
      if (typeof document !== 'undefined' && typeof document.hasFocus === 'function') {
        return document.hasFocus();
      }
      return true;
    },

    async notify(payload: SystemNotificationPayload): Promise<NotifyDeliveryResult> {
      if (hasNativeMyGo) {
        try {
          await NexHost.notify(payload.title, payload.body, payload.sessionId || '');
          return { delivered: true };
        } catch (err) {
          const msg = err instanceof Error ? err.message.toLowerCase() : String(err).toLowerCase();
          if (msg.includes('denied')) {
            return { delivered: false, reason: 'permission_denied' };
          }
          if (msg.includes('unsupported')) {
            return { delivered: false, reason: 'unsupported' };
          }
          return { delivered: false, reason: 'error' };
        }
      }
      if (legacyIpc?.notify) {
        try {
          await legacyIpc.notify(payload.title, payload.body);
          return { delivered: true };
        } catch {
          return { delivered: false, reason: 'error' };
        }
      }
      if (typeof Notification === 'undefined') {
        return { delivered: false, reason: 'unsupported' };
      }
      if (Notification.permission === 'denied') {
        return { delivered: false, reason: 'permission_denied' };
      }
      if (Notification.permission !== 'granted') {
        return { delivered: false, reason: 'permission_required' };
      }
      try {
        const n = new Notification(payload.title, {
          body: payload.body,
          tag: payload.tag || payload.sessionId || undefined,
        });
        n.onclick = () => {
          try {
            window.focus();
            n.close();
          } catch {
            // ignore focus/close errors in synthetic environments
          }
          payload.onClick?.();
        };
        return { delivered: true };
      } catch {
        return { delivered: false, reason: 'error' };
      }
    },

    async notifyApprovalRequested(payload: ApprovalNotification): Promise<void> {
      await this.notify({
        sessionId: payload.sessionId,
        title: `Approval required on ${payload.runnerName}`,
        body: `Tool "${payload.toolName}" is waiting for authorization.`,
      });
    },

    haptic(style): void {
      if (hasNativeMyGo) {
        void NexHost.haptic(style).catch(() => {});
        return;
      }
      if (legacyIpc?.haptic) {
        legacyIpc.haptic(style);
      } else if (typeof navigator !== 'undefined' && 'vibrate' in navigator) {
        navigator.vibrate(style === 'error' ? [30, 40, 30] : 10);
      }
    },

    async pickDirectory(): Promise<string | null> {
      if (!hasNativeMyGo) return null;
      try {
        const picked = await NexHost.pickDirectory();
        return picked || null;
      } catch {
        return null;
      }
    },

    async getClipboardFilePaths(): Promise<ClipboardFileEntry[]> {
      if (!hasNativeMyGo) return [];
      try {
        const entries = await NexHost.clipboardFilePaths();
        return Array.isArray(entries) ? entries : [];
      } catch {
        return [];
      }
    },

    async saveTextFile(defaultFilename: string, content: string): Promise<boolean> {
      if (!hasNativeMyGo) return false;
      try {
        await NexHost.saveTextFile(defaultFilename, content);
        return true;
      } catch {
        return false;
      }
    },

    async exportBackupToFile(
      defaultFilename: string,
      password: string,
      includeBlobs: boolean,
    ): Promise<{ handled: boolean; path?: string; cancelled?: boolean }> {
      if (!hasNativeMyGo || kind !== 'mygo-desktop') {
        return { handled: false };
      }
      const savedPath = await NexHost.exportBackupToFile(defaultFilename, password, includeBlobs);
      if (!savedPath) {
        return { handled: true, cancelled: true };
      }
      return { handled: true, path: savedPath };
    },

    async openExternal(rawUrl: string): Promise<void> {
      if (hasNativeMyGo) {
        await NexHost.openExternal(rawUrl);
        return;
      }
      if (typeof window !== 'undefined') {
        window.open(rawUrl, '_blank', 'noopener,noreferrer');
      }
    },

    async shareText(text: string, rawUrl = ''): Promise<void> {
      if (hasNativeMyGo) {
        await NexHost.shareText(text, rawUrl);
        return;
      }
      if (typeof navigator !== 'undefined' && typeof navigator.share === 'function') {
        await navigator.share({ text, url: rawUrl || undefined });
      }
    },

    onAppResume(cb) {
      if (!hasNativeMyGo) return () => {};
      return events.nexAppResume.on(cb);
    },

    onOpenSession(cb) {
      if (!hasNativeMyGo) return () => {};
      return events.nexOpenSession.on(cb);
    },

    onOpenSettings(cb) {
      if (!hasNativeMyGo) return () => {};
      return events.nexOpenSettings.on(cb);
    },

    onNewTask(cb) {
      if (!hasNativeMyGo) return () => {};
      return events.nexNewTask.on(() => cb());
    },

    onCheckUpdates(cb) {
      if (!hasNativeMyGo) return () => {};
      return events.nexCheckUpdates.on(() => cb());
    },

    onServerChanged(cb) {
      if (!hasNativeMyGo) return () => {};
      return events.nexServerChanged.on(cb);
    },

    onRemoteStatus(cb) {
      if (!hasNativeMyGo) return () => {};
      return events.nexRemoteStatus.on(cb);
    },

    onPairInvite(cb) {
      if (!hasNativeMyGo) return () => {};
      return events.nexPairInvite.on(cb);
    },

    async downloadUpdate(downloadUrl: string, assetName: string, version: string): Promise<UpdateDownloadProgress> {
      if (hasNativeMyGo) {
        return await NexHost.downloadUpdate(downloadUrl, assetName, version);
      }
      if (typeof window !== 'undefined') {
        window.open(downloadUrl, '_blank', 'noopener,noreferrer');
      }
      return {
        version,
        asset_name: assetName,
        downloaded_bytes: 0,
        total_bytes: 0,
        percent: 100,
        status: 'ready',
      };
    },

    async installUpdate(localPath: string): Promise<void> {
      if (hasNativeMyGo) {
        await NexHost.installUpdate(localPath);
      }
    },

    onUpdateProgress(cb) {
      if (!hasNativeMyGo) return () => {};
      return events.nexUpdateProgress.on(cb);
    },

    getDeviceFontScale(): number {
      try {
        const raw = localStorage.getItem(FONT_SCALE_KEY);
        const parsed = raw ? Number(raw) : 14;
        return Number.isFinite(parsed) && parsed >= 11 && parsed <= 22 ? parsed : 14;
      } catch {
        return 14;
      }
    },

    setDeviceFontScale(px: number): void {
      const clamped = Math.max(11, Math.min(22, Math.round(px)));
      try {
        localStorage.setItem(FONT_SCALE_KEY, String(clamped));
      } catch {
        // ignore
      }
      if (typeof document !== 'undefined') {
        document.documentElement.style.setProperty('--ui-font-size', `${clamped}px`);
      }
    },
  };
}

export const hostBridge = createHostBridge();
