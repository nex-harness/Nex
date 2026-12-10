import { formatMsg } from '../i18n/messages';
import type { LocaleCode } from '../i18n';
import {
  AlertTriangle,
  ArrowRight,
  ArrowUpCircle,
  Check,
  ChevronDown,
  ChevronRight,
  CloudDownload,
  Copy,
  ExternalLink,
  Eye,
  EyeOff,
  FileCode2,
  FolderOpen,
  Gauge,
  HardDrive,
  KeyRound,
  Link2,
  LoaderCircle,
  Pencil,
  Play,
  Plus,
  RefreshCw,
  Server,
  Settings,
  Shield,
  ShieldCheck,
  Square,
  Terminal,
  Trash2,
  Wifi,
  X,
} from 'lucide-react';
import { type ClipboardEvent, type FormEvent, useEffect, useRef, useState } from 'react';
import { apiFetch } from '../core/protocol';
import { RUNNER_TINT_PALETTE } from '../core/runnerColors';
import { useNexStore } from '../core/store';
import {
  type ReverseDialTargetRecord,
  type RunnerRecord,
  type SSHConfigHost,
  type SSHConnectionMode,
  type SSHTargetRecord,
} from '../core/types';
import {
  SectionHeading,
  SettingsGroupCard,
  settingsInputClass,
  settingsMonoInputClass,
  settingsSelectClass,
} from './SettingsPage';

interface SSHFormState {
  id: string;
  name: string;
  ssh_alias: string;
  host: string;
  port: string;
  username: string;
  auth_method: 'agent' | 'key' | 'password';
  key_path: string;
  password: string;
  has_password: boolean;
  workspace_path: string;
  install_dir: string;
  server_ws_url: string;
  use_relay: boolean;
  relay_url: string;
  connection_mode: SSHConnectionMode;
  runner_listen_port: string;
  dial_host_override: string;
  install_mode: 'scp' | 'remote_install';
  download_url: string;
}

const EMPTY_FORM: SSHFormState = {
  id: '',
  name: '',
  ssh_alias: '',
  host: '',
  port: '22',
  username: '',
  auth_method: 'key',
  key_path: '~/.ssh/id_ed25519',
  password: '',
  has_password: false,
  workspace_path: '',
  install_dir: '~/.nex-runner',
  server_ws_url: '',
  use_relay: false,
  relay_url: '',
  connection_mode: 'runner_to_server',
  runner_listen_port: '18090',
  dial_host_override: '',
  install_mode: 'scp',
  download_url: '',
};

/** Mirrors Go's `sshTargetRunnerID(name)` so renamed runners stay linked to their SSH target. */
export function sshTargetRunnerId(name: string): string {
  const slug = name
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9_-]/g, '_')
    .replace(/^_+|_+$/g, '');
  return `run_${slug || 'remote'}`;
}

/** Formats a runner or target version cleanly as `v0.4.0(49019b2)` when build metadata or SHA is present. */
export function formatRunnerVersion(version?: string, buildSha?: string): string {
  const rawVer = (version || '').trim();
  const rawSha = (buildSha || '').trim();
  const shortSha = rawSha && rawSha.toLowerCase() !== 'unknown' ? rawSha.slice(0, 7) : '';

  if (!rawVer) {
    return shortSha;
  }

  const plusIdx = rawVer.indexOf('+');
  if (plusIdx > 0) {
    const baseRaw = rawVer.slice(0, plusIdx).trim();
    const metaSha = rawVer.slice(plusIdx + 1).trim().slice(0, 7);
    const base = baseRaw.toLowerCase() === 'dev'
      ? 'dev'
      : baseRaw.startsWith('v') || baseRaw.startsWith('V')
        ? `v${baseRaw.slice(1)}`
        : `v${baseRaw}`;
    return metaSha ? `${base}(${metaSha})` : base;
  }

  if (rawVer.toLowerCase() === 'dev') {
    return shortSha ? `dev(${shortSha})` : 'dev';
  }

  if (/^[0-9a-f]{7,40}$/i.test(rawVer)) {
    return rawVer.slice(0, 7);
  }

  const base = rawVer.startsWith('v') || rawVer.startsWith('V') ? `v${rawVer.slice(1)}` : `v${rawVer}`;
  if (shortSha && !base.includes(shortSha)) {
    return `${base}(${shortSha})`;
  }
  return base;
}

/** Parses pasted SSH targets like `user@host`, `user@host:2222`, or `ssh user@host -p 2222`. */
export function parsePastedSSHTarget(raw: string): { host?: string; username?: string; port?: string } | null {
  const s = raw.trim();
  if (!s) return null;
  let rest = s;
  let port: string | undefined;

  if (/^ssh\s+/i.test(rest)) {
    rest = rest.replace(/^ssh\s+/i, '').trim();
    const pMatch = /(?:^|\s)-p\s+(\d{1,5})(?:\s|$)/.exec(rest);
    if (pMatch) {
      port = pMatch[1];
      rest = rest.replace(pMatch[0], ' ').trim();
    }
    // take first non-flag token
    const token = rest.split(/\s+/).find((tok) => tok && !tok.startsWith('-'));
    if (!token) return null;
    rest = token;
  }

  let username: string | undefined;
  let hostPart = rest;
  const atIdx = rest.lastIndexOf('@');
  if (atIdx > 0) {
    username = rest.slice(0, atIdx).trim();
    hostPart = rest.slice(atIdx + 1).trim();
  }

  const ipv6Port = /^\[([^\]]+)\]:(\d{1,5})$/.exec(hostPart);
  if (ipv6Port) {
    hostPart = ipv6Port[1];
    port = port || ipv6Port[2];
  } else if (hostPart.includes(':') && hostPart.indexOf(':') === hostPart.lastIndexOf(':')) {
    const [h, p] = hostPart.split(':');
    if (/^\d{1,5}$/.test(p)) {
      hostPart = h;
      port = port || p;
    }
  }

  if (!hostPart || (!username && !port && !/^ssh\s+/i.test(s))) {
    return null;
  }
  return { host: hostPart, username, port };
}

function formatRunnerUpdatePhase(locale: LocaleCode, phase?: string, progress?: number): string {
  if (!phase || phase === 'idle') return '';
  switch (phase) {
    case 'queued':
      return formatMsg(locale, 'runners.phase.queued');
    case 'draining':
      return formatMsg(locale, 'runners.phase.draining');
    case 'downloading':
      return formatMsg(locale, 'runners.phase.downloading', { pct: Math.round(progress ?? 0) });
    case 'verifying':
      return formatMsg(locale, 'runners.phase.verifying');
    case 'installing':
      return formatMsg(locale, 'runners.phase.installing');
    case 'restarting':
      return formatMsg(locale, 'runners.phase.restarting');
    case 'succeeded':
      return formatMsg(locale, 'runners.phase.succeeded');
    case 'failed':
      return formatMsg(locale, 'runners.phase.failed');
    case 'rolled_back':
      return formatMsg(locale, 'runners.phase.rolled_back');
    default:
      return phase;
  }
}

export function RunnersSettingsSection({ onFlash }: { onFlash: (msg: string) => void }) {
  const { locale, runners, sshTargets, reverseDialTargets, refreshInitialData, refreshRegistries, renameRunner, triggerRunnerUpdate, triggerAllRunnersUpdate } = useNexStore();

  const updateRunnerPolicy = async (
    runnerId: string,
    patch: {
      auto_update?: boolean;
      update_mode?: 'self_update' | 'scp';
      color?: string;
      description?: string;
      tags?: string[];
      delegation_policy?: 'allow' | 'read_only' | 'deny';
    },
  ) => {
    const updated = await apiFetch<RunnerRecord>(`/api/v1/runners/${encodeURIComponent(runnerId)}`, {
      method: 'PATCH',
      body: JSON.stringify(patch),
    });
    useNexStore.setState((prev) => ({
      runners: prev.runners.map((item) => (item.id === runnerId ? { ...item, ...patch, ...updated } : item)),
    }));
  };

  const clearRunnerTeamworkCache = async (r: RunnerRecord) => {
    setClearingCacheById((prev) => ({ ...prev, [r.id]: true }));
    try {
      const res = await apiFetch<{ ok?: boolean; removed_slots?: number; removed_bytes?: number }>(
        `/api/v1/runners/${encodeURIComponent(r.id)}/teamwork-cache/clear`,
        { method: 'POST' },
      );
      const bytes = res.removed_bytes || 0;
      const formattedSize =
        bytes >= 1024 * 1024
          ? `${(bytes / (1024 * 1024)).toFixed(1)} MB`
          : bytes >= 1024
            ? `${(bytes / 1024).toFixed(1)} KB`
            : `${bytes} B`;
      onFlash(
        formatMsg(locale, 'runners.clearTeamworkCacheDone', {
          slots: res.removed_slots ?? 0,
          size: formattedSize,
        }),
      );
    } catch (err) {
      onFlash(
        formatMsg(locale, 'runners.clearTeamworkCacheFailed', {
          error: err instanceof Error ? err.message : String(err),
        }),
      );
    } finally {
      setClearingCacheById((prev) => ({ ...prev, [r.id]: false }));
    }
  };

  const [copied, setCopied] = useState(false);
  const [manualModalOpen, setManualModalOpen] = useState(false);
  const [modalOpen, setModalOpen] = useState(false);
  const [sshModalMode, setSshModalMode] = useState<'ssh' | 'runner_only'>('ssh');
  const [editingRunner, setEditingRunner] = useState<RunnerRecord | null>(null);
  const [autoUpdateDraft, setAutoUpdateDraft] = useState(true);
  const [colorDraft, setColorDraft] = useState('');
  const [descriptionDraft, setDescriptionDraft] = useState('');
  const [tagsDraft, setTagsDraft] = useState('');
  const [delegationPolicyDraft, setDelegationPolicyDraft] = useState<'allow' | 'read_only' | 'deny'>('allow');
  const [form, setForm] = useState<SSHFormState>(EMPTY_FORM);
  const [showPwd, setShowPwd] = useState(false);
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [pasteNotice, setPasteNotice] = useState('');
  const [formError, setFormError] = useState('');
  const [deployLog, setDeployLog] = useState('');
  const [saving, setSaving] = useState(false);

  const [configHosts, setConfigHosts] = useState<SSHConfigHost[]>([]);
  const [configMenuOpen, setConfigMenuOpen] = useState(false);
  const [configLoading, setConfigLoading] = useState(false);

  const [busyById, setBusyById] = useState<Record<string, 'test' | 'deploy' | 'stop'>>({});
  const [clearingCacheById, setClearingCacheById] = useState<Record<string, boolean>>({});
  const [expandedLogs, setExpandedLogs] = useState<Record<string, boolean>>({});

  const [runnerAuth, setRunnerAuth] = useState<{
    pairing_secret: string;
    require_auth: boolean;
    env_managed: boolean;
    rotated_at?: number;
  } | null>(null);
  const [showPairingSecret, setShowPairingSecret] = useState(false);
  const [authBusy, setAuthBusy] = useState(false);
  const [relayPairCmd, setRelayPairCmd] = useState('');
  const [relayPairLoading, setRelayPairLoading] = useState(false);
  const [relayCopied, setRelayCopied] = useState(false);
  const [configuredRelays, setConfiguredRelays] = useState<Array<{ name?: string; url: string; connected?: boolean }>>([]);
  const [serverIdentity, setServerIdentity] = useState<{
    node_id: string;
    fingerprint: string;
    short_fingerprint: string;
    default_listen_port: number;
  } | null>(null);
  const [reverseFormName, setReverseFormName] = useState('');
  const [reverseFormAddr, setReverseFormAddr] = useState('');
  const [reverseFormFP, setReverseFormFP] = useState('');
  const [reverseFormBusy, setReverseFormBusy] = useState(false);
  const [reverseFormErr, setReverseFormErr] = useState('');
  const [reverseBusyById, setReverseBusyById] = useState<Record<string, 'reconnect' | 'delete'>>({});
  const [reverseListenCopied, setReverseListenCopied] = useState(false);
  const [fdaRunnerId, setFdaRunnerId] = useState<string | null>(null);
  const [fdaBusyAction, setFdaBusyAction] = useState<string | null>(null);
  const fdaRunner = fdaRunnerId ? runners.find((item) => item.id === fdaRunnerId) || null : null;
  const [speedtestingById, setSpeedtestingById] = useState<Record<string, boolean>>({});
  const [speedtestResults, setSpeedtestResults] = useState<
    Record<
      string,
      {
        rtt_ms: number;
        jitter_ms: number;
        download_mbps?: number;
        upload_mbps?: number;
        throughput_unsupported?: boolean;
        measured_at: number;
      }
    >
  >({});

  const runRunnerSpeedtest = async (runner: RunnerRecord) => {
    setSpeedtestingById((prev) => ({ ...prev, [runner.id]: true }));
    try {
      const res = await apiFetch<{
        runner_id: string;
        rtt_ms: number;
        jitter_ms: number;
        download_mbps?: number;
        upload_mbps?: number;
        throughput_unsupported?: boolean;
        measured_at: number;
      }>(`/api/v1/runners/${encodeURIComponent(runner.id)}/speedtest`, {
        method: 'POST',
      });
      if (mountedRef.current && res) {
        setSpeedtestResults((prev) => ({ ...prev, [runner.id]: res }));
        useNexStore.setState((prev) => ({
          runners: prev.runners.map((item) =>
            item.id === runner.id
              ? { ...item, latency_ms: res.rtt_ms, latency_updated_at: res.measured_at }
              : item,
          ),
        }));
      }
    } catch (err) {
      onFlash(err instanceof Error ? err.message : String(err));
    } finally {
      if (mountedRef.current) {
        setSpeedtestingById((prev) => {
          const next = { ...prev };
          delete next[runner.id];
          return next;
        });
      }
    }
  };

  const triggerRunnerPermission = async (
    runner: RunnerRecord,
    action: 'check' | 'open_settings' | 'reveal_app' | 'open_guide',
  ) => {
    setFdaBusyAction(action);
    try {
      const res = await apiFetch<{
        ok?: boolean;
        full_disk_access?: boolean;
        app_path?: string;
        error?: string;
      }>(`/api/v1/runners/${encodeURIComponent(runner.id)}/permissions`, {
        method: 'POST',
        body: JSON.stringify({ action }),
      });
      if (mountedRef.current && res) {
        useNexStore.setState((prev) => ({
          runners: prev.runners.map((item) =>
            item.id === runner.id
              ? {
                  ...item,
                  full_disk_access:
                    typeof res.full_disk_access === 'boolean' ? res.full_disk_access : item.full_disk_access,
                  app_path: res.app_path || item.app_path,
                }
              : item,
          ),
        }));
        if (res.error) {
          onFlash(formatMsg(locale, 'runners.fdaActionFailed', { error: res.error }));
        } else if (action === 'check') {
          if (res.full_disk_access) {
            onFlash(formatMsg(locale, 'runners.fdaGrantedToast', { name: runner.name }));
          } else {
            onFlash(formatMsg(locale, 'runners.fdaStillMissingToast', { name: runner.name }));
          }
        } else if (action === 'open_guide') {
          onFlash(formatMsg(locale, 'runners.fdaGuideOpened', { name: runner.name }));
        }
      }
    } catch (err) {
      if (mountedRef.current) {
        onFlash(formatMsg(locale, 'runners.fdaActionFailed', { error: err instanceof Error ? err.message : String(err) }));
      }
    } finally {
      if (mountedRef.current) setFdaBusyAction(null);
    }
  };

  const activeServerUrl = useNexStore((s) => s.activeServerUrl);
  const hostInfo = useNexStore((s) => s.hostInfo);
  const resolvedBaseUrl = (() => {
    const raw = (activeServerUrl || hostInfo?.server_url || '').trim().replace(/\/+$/, '');
    if (raw && /^https?:\/\//i.test(raw)) return raw;
    if (typeof window !== 'undefined' && window.location.origin && /^https?:\/\//i.test(window.location.origin)) {
      return window.location.origin;
    }
    return 'http://127.0.0.1:8080';
  })();
  const httpOrigin = resolvedBaseUrl;
  const parsedOrigin = (() => {
    try {
      return new URL(resolvedBaseUrl);
    } catch {
      return { protocol: 'http:', host: '127.0.0.1:8080' };
    }
  })();
  const wsProto = parsedOrigin.protocol === 'https:' ? 'wss' : 'ws';
  const wsHost = parsedOrigin.host || '127.0.0.1:8080';
  const tokenSnippet =
    runnerAuth?.require_auth && runnerAuth?.pairing_secret ? ` -token "${runnerAuth.pairing_secret}"` : '';
  const [winInstallAdmin, setWinInstallAdmin] = useState(false);
  const [oneLinerUseRelay, setOneLinerUseRelay] = useState(false);
  const [oneLinerPairURI, setOneLinerPairURI] = useState('');
  const [oneLinerRelayLoading, setOneLinerRelayLoading] = useState(false);

  const toggleOneLinerRelay = async (checked: boolean) => {
    setOneLinerUseRelay(checked);
    if (checked && !oneLinerPairURI) {
      setOneLinerRelayLoading(true);
      try {
        const res = await apiFetch<{ pair_uri?: string; uri?: string }>('/api/v1/remote/pair/start', { method: 'POST' });
        const uri = (res?.pair_uri || res?.uri || '').trim();
        if (mountedRef.current && uri) {
          setOneLinerPairURI(uri);
        }
      } catch {
        if (mountedRef.current) setOneLinerUseRelay(false);
      } finally {
        if (mountedRef.current) setOneLinerRelayLoading(false);
      }
    }
  };

  const joinCmd =
    oneLinerUseRelay && oneLinerPairURI
      ? `./nex-runner -name "My-Linux-Box" -pair "${oneLinerPairURI}"`
      : `./nex-runner -name "My-Linux-Box" -server ${wsProto}://${wsHost}/ws/runner${tokenSnippet}`;
  const winQueryParams = [
    runnerAuth?.require_auth && runnerAuth?.pairing_secret
      ? `token=${encodeURIComponent(runnerAuth.pairing_secret)}`
      : '',
    winInstallAdmin ? 'admin=1' : '',
    oneLinerUseRelay && oneLinerPairURI ? `pair=${encodeURIComponent(oneLinerPairURI)}` : '',
  ]
    .filter(Boolean)
    .join('&');
  const unixQueryParams = [
    runnerAuth?.require_auth && runnerAuth?.pairing_secret
      ? `token=${encodeURIComponent(runnerAuth.pairing_secret)}`
      : '',
    oneLinerUseRelay && oneLinerPairURI ? `pair=${encodeURIComponent(oneLinerPairURI)}` : '',
  ]
    .filter(Boolean)
    .join('&');
  const winInstallCmd = `irm "${httpOrigin}/api/v1/runners/install.ps1${winQueryParams ? `?${winQueryParams}` : ''}" | iex`;
  const unixInstallCmd = `curl -fsSL "${httpOrigin}/api/v1/runners/install.sh${unixQueryParams ? `?${unixQueryParams}` : ''}" | sh`;
  const [copiedKey, setCopiedKey] = useState<'win' | 'unix' | null>(null);

  const loadRunnerAuth = async () => {
    try {
      const data = await apiFetch<{
        pairing_secret: string;
        require_auth: boolean;
        env_managed: boolean;
        rotated_at?: number;
      }>('/api/v1/runners/auth');
      if (mountedRef.current && data && typeof data.pairing_secret === 'string') {
        setRunnerAuth(data);
      }
    } catch {
      // ignore
    }
  };

  const toggleRequireAuth = async (next: boolean) => {
    setAuthBusy(true);
    try {
      const data = await apiFetch<{
        pairing_secret: string;
        require_auth: boolean;
        env_managed: boolean;
        rotated_at?: number;
      }>('/api/v1/runners/auth', {
        method: 'PUT',
        body: JSON.stringify({ require_auth: next }),
      });
      if (mountedRef.current && data) setRunnerAuth(data);
    } catch (err) {
      onFlash(err instanceof Error ? err.message : String(err));
    } finally {
      if (mountedRef.current) setAuthBusy(false);
    }
  };

  const rotatePairingSecret = async () => {
    setAuthBusy(true);
    try {
      const data = await apiFetch<{
        pairing_secret: string;
        require_auth: boolean;
        env_managed: boolean;
        rotated_at?: number;
      }>('/api/v1/runners/auth/rotate', { method: 'POST' });
      if (mountedRef.current && data) {
        setRunnerAuth(data);
        onFlash(formatMsg(locale, 'runners.secretRotated'));
      }
    } catch (err) {
      onFlash(err instanceof Error ? err.message : String(err));
    } finally {
      if (mountedRef.current) setAuthBusy(false);
    }
  };

  const generateRelayPairCommand = async () => {
    setRelayPairLoading(true);
    try {
      const res = await apiFetch<{ uri?: string }>('/api/v1/remote/pair/invite', { method: 'POST' });
      if (mountedRef.current && res?.uri) {
        setRelayPairCmd(`./nex-runner -name "My-Remote-Box" -pair "${res.uri}"`);
      }
    } catch (err) {
      onFlash(err instanceof Error ? err.message : String(err));
    } finally {
      if (mountedRef.current) setRelayPairLoading(false);
    }
  };

  const loadServerIdentity = async () => {
    try {
      const id = await apiFetch<{
        node_id: string;
        fingerprint: string;
        short_fingerprint: string;
        default_listen_port: number;
      }>('/api/v1/runners/identity');
      if (mountedRef.current && id?.fingerprint) {
        setServerIdentity(id);
      }
    } catch {
      // ignore
    }
  };

  const reverseListenCmd = (() => {
    const port = serverIdentity?.default_listen_port || 18090;
    const fpFlag = serverIdentity?.fingerprint ? ` -server-fp "${serverIdentity.fingerprint}"` : '';
    const tokFlag = runnerAuth?.pairing_secret ? ` -token "${runnerAuth.pairing_secret}"` : '';
    return `./nex-runner -name "My-Isolated-Box" -listen "0.0.0.0:${port}"${fpFlag}${tokFlag}`;
  })();

  const handleAddReverseDialTarget = async (e: FormEvent) => {
    e.preventDefault();
    const dialAddr = reverseFormAddr.trim();
    if (!dialAddr) {
      setReverseFormErr(formatMsg(locale, 'runners.reverseDialAddrRequired'));
      return;
    }
    setReverseFormBusy(true);
    setReverseFormErr('');
    try {
      const saved = await apiFetch<ReverseDialTargetRecord>('/api/v1/runners/reverse-targets', {
        method: 'POST',
        body: JSON.stringify({
          name: reverseFormName.trim() || dialAddr,
          dial_addr: dialAddr,
          expected_fp: reverseFormFP.trim(),
          enabled: true,
        }),
      });
      setReverseFormName('');
      setReverseFormAddr('');
      setReverseFormFP('');
      await Promise.all([refreshRegistries(), refreshInitialData()]);
      onFlash(formatMsg(locale, 'runners.reverseAddedToast', { name: saved.name || saved.dial_addr }));
    } catch (err) {
      setReverseFormErr(err instanceof Error ? err.message : String(err));
    } finally {
      if (mountedRef.current) setReverseFormBusy(false);
    }
  };

  const handleReconnectReverseTarget = async (t: ReverseDialTargetRecord) => {
    setReverseBusyById((prev) => ({ ...prev, [t.id]: 'reconnect' }));
    try {
      await apiFetch(`/api/v1/runners/reverse-targets/${encodeURIComponent(t.id)}/reconnect`, { method: 'POST' });
      onFlash(formatMsg(locale, 'runners.reverseReconnectedToast', { name: t.name || t.dial_addr }));
      window.setTimeout(() => {
        void Promise.all([refreshRegistries(), refreshInitialData()]);
      }, 1000);
    } catch (err) {
      onFlash(err instanceof Error ? err.message : String(err));
    } finally {
      if (mountedRef.current) {
        setReverseBusyById((prev) => {
          const next = { ...prev };
          delete next[t.id];
          return next;
        });
      }
    }
  };

  const handleDeleteReverseTarget = async (t: ReverseDialTargetRecord) => {
    setReverseBusyById((prev) => ({ ...prev, [t.id]: 'delete' }));
    try {
      await apiFetch(`/api/v1/runners/reverse-targets/${encodeURIComponent(t.id)}`, { method: 'DELETE' });
      await Promise.all([refreshRegistries(), refreshInitialData()]);
      onFlash(formatMsg(locale, 'runners.reverseDeletedToast', { name: t.name || t.dial_addr }));
    } catch (err) {
      onFlash(err instanceof Error ? err.message : String(err));
    } finally {
      if (mountedRef.current) {
        setReverseBusyById((prev) => {
          const next = { ...prev };
          delete next[t.id];
          return next;
        });
      }
    }
  };

  const formatReverseStatusLabel = (st?: string) => {
    switch (st) {
      case 'connected':
        return formatMsg(locale, 'runners.reverseStatusConnected');
      case 'connecting':
        return formatMsg(locale, 'runners.reverseStatusConnecting');
      case 'error':
        return formatMsg(locale, 'runners.reverseStatusError');
      default:
        return formatMsg(locale, 'runners.reverseStatusIdle');
    }
  };

  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    void loadRunnerAuth();
    void loadServerIdentity();
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const loadConfiguredRelays = async () => {
    try {
      const stRes = await apiFetch<{
        status?: {
          relay_url?: string;
          relay_connected?: boolean;
          relays?: Array<{ name?: string; url: string; connected?: boolean }>;
          config?: { relay_url?: string; relays?: Array<{ name?: string; url: string }> };
        };
      }>('/api/v1/remote/status');
      const st = stRes?.status;
      if (!mountedRef.current || !st) return;
      const list: Array<{ name?: string; url: string; connected?: boolean }> = [];
      const seen = new Set<string>();
      for (const r of st.relays || []) {
        const u = (r.url || '').trim().replace(/\/+$/, '');
        if (u && !seen.has(u)) {
          seen.add(u);
          list.push({ name: r.name, url: u, connected: r.connected });
        }
      }
      for (const r of st.config?.relays || []) {
        const u = (r.url || '').trim().replace(/\/+$/, '');
        if (u && !seen.has(u)) {
          seen.add(u);
          list.push({ name: r.name, url: u });
        }
      }
      const primary = (st.relay_url || st.config?.relay_url || '').trim().replace(/\/+$/, '');
      if (primary && !seen.has(primary)) {
        list.push({ url: primary, connected: st.relay_connected });
      }
      setConfiguredRelays(list);
    } catch {
      // ignore
    }
  };

  const loadSSHConfigHosts = async () => {
    setConfigLoading(true);
    try {
      const hosts = await apiFetch<SSHConfigHost[]>('/api/v1/ssh/config-hosts');
      if (mountedRef.current) setConfigHosts(Array.isArray(hosts) ? hosts : []);
    } catch {
      if (mountedRef.current) setConfigHosts([]);
    } finally {
      if (mountedRef.current) setConfigLoading(false);
    }
  };

  const openCreateModal = () => {
    setSshModalMode('ssh');
    setEditingRunner(null);
    setAutoUpdateDraft(true);
    setColorDraft('');
    setDescriptionDraft('');
    setTagsDraft('');
    setDelegationPolicyDraft('allow');
    setForm(EMPTY_FORM);
    setFormError('');
    setDeployLog('');
    setPasteNotice('');
    setAdvancedOpen(false);
    setShowPwd(false);
    setConfigMenuOpen(false);
    setModalOpen(true);
    void loadSSHConfigHosts();
    void loadConfiguredRelays();
  };

  const openEditModal = (t: SSHTargetRecord, linkedRunner?: RunnerRecord) => {
    const matched =
      linkedRunner ||
      runners.find(
        (r) =>
          sshTargetRunnerId(t.name) === r.id ||
          t.name.toLowerCase() === r.name.toLowerCase() ||
          (Boolean(r.hostname) && t.host.toLowerCase() === r.hostname!.toLowerCase()),
      ) ||
      null;
    setSshModalMode('ssh');
    setEditingRunner(matched);
    setAutoUpdateDraft(matched ? matched.auto_update !== false : true);
    setColorDraft(matched?.color || '');
    setDescriptionDraft(matched?.description || '');
    setTagsDraft((matched?.tags || []).join(', '));
    setDelegationPolicyDraft(matched?.delegation_policy || 'allow');
    const resolvedMode: SSHConnectionMode =
      t.connection_mode === 'server_to_runner'
        ? 'server_to_runner'
        : t.connection_mode === 'relay' || t.use_relay || t.relay_url
          ? 'relay'
          : 'runner_to_server';
    setForm({
      id: t.id,
      name: t.name || '',
      ssh_alias: t.ssh_alias || '',
      host: t.host || '',
      port: String(t.port || 22),
      username: t.username || '',
      auth_method: t.auth_method || 'key',
      key_path: t.key_path || '',
      password: '',
      has_password: Boolean(t.has_password),
      workspace_path: t.workspace_path || '',
      install_dir: t.install_dir || '~/.nex-runner',
      server_ws_url: t.server_ws_url || '',
      use_relay: resolvedMode === 'relay',
      relay_url: t.relay_url || '',
      connection_mode: resolvedMode,
      runner_listen_port: String(t.runner_listen_port || 18090),
      dial_host_override: t.dial_host_override || '',
      install_mode: t.install_mode || 'scp',
      download_url: t.download_url || '',
    });
    setFormError('');
    setDeployLog('');
    setPasteNotice('');
    setAdvancedOpen(Boolean(
      t.workspace_path ||
      t.server_ws_url ||
      (t.install_dir && t.install_dir !== '~/.nex-runner') ||
      resolvedMode !== 'runner_to_server' ||
      t.dial_host_override,
    ));
    setShowPwd(false);
    setConfigMenuOpen(false);
    setModalOpen(true);
    void loadSSHConfigHosts();
    void loadConfiguredRelays();
  };

  const openRunnerSettingsModal = (r: RunnerRecord) => {
    setSshModalMode('runner_only');
    setEditingRunner(r);
    setAutoUpdateDraft(r.auto_update !== false);
    setColorDraft(r.color || '');
    setDescriptionDraft(r.description || '');
    setTagsDraft((r.tags || []).join(', '));
    setDelegationPolicyDraft(r.delegation_policy || 'allow');
    setForm({ ...EMPTY_FORM, name: r.name || r.id });
    setFormError('');
    setDeployLog('');
    setPasteNotice('');
    setAdvancedOpen(false);
    setShowPwd(false);
    setConfigMenuOpen(false);
    setModalOpen(true);
  };

  const applyConfigHost = (h: SSHConfigHost) => {
    setForm((prev) => ({
      ...prev,
      name: prev.name || h.alias,
      ssh_alias: h.alias,
      host: h.hostname || h.alias,
      port: String(h.port || 22),
      username: h.user || prev.username,
      auth_method: h.identity_file ? 'key' : prev.auth_method,
      key_path: h.identity_file || prev.key_path,
    }));
    setConfigMenuOpen(false);
    setPasteNotice('');
  };

  const handleHostPaste = (e: ClipboardEvent<HTMLInputElement>) => {
    const pasted = e.clipboardData?.getData('text') || '';
    const parsed = parsePastedSSHTarget(pasted);
    if (!parsed) return;
    e.preventDefault();
    setForm((prev) => ({
      ...prev,
      ssh_alias: '',
      host: parsed.host || prev.host,
      username: parsed.username || prev.username,
      port: parsed.port || prev.port,
      name: prev.name || parsed.host || '',
    }));
    setPasteNotice(
      formatMsg(locale, 'runners.parsed', { v: parsed.username ? `${parsed.username}@` : '', host: parsed.host || '', v2: parsed.port ? `:${parsed.port}` : '' }),
    );
  };

  const submitForm = async (e: FormEvent, deployAfterSave = false) => {
    e.preventDefault();
    if (sshModalMode === 'runner_only') {
      if (!editingRunner) return;
      setSaving(true);
      setFormError('');
      try {
        await updateRunnerPolicy(editingRunner.id, {
          auto_update: autoUpdateDraft,
          color: colorDraft,
          description: descriptionDraft.trim(),
          tags: tagsDraft.split(',').map((t) => t.trim()).filter(Boolean),
          delegation_policy: delegationPolicyDraft,
        });
        setModalOpen(false);
        onFlash(formatMsg(locale, 'runners.updatePolicySaved'));
      } catch (err) {
        setFormError(err instanceof Error ? err.message : String(err));
      } finally {
        setSaving(false);
      }
      return;
    }
    const host = form.host.trim();
    const portNum = Number(form.port.trim() || '22');
    if (!host) {
      setFormError(formatMsg(locale, 'runners.hostIsRequired'));
      return;
    }
    if (!Number.isInteger(portNum) || portNum < 1 || portNum > 65535) {
      setFormError(formatMsg(locale, 'runners.portMustBeBetween1'));
      return;
    }
    setSaving(true);
    setFormError('');
    setDeployLog('');
    try {
      const saved = await apiFetch<SSHTargetRecord>('/api/v1/ssh/targets', {
        method: 'POST',
        body: JSON.stringify({
          id: form.id || undefined,
          name: form.name.trim() || host,
          ssh_alias: form.ssh_alias.trim(),
          host,
          port: portNum,
          username: form.username.trim(),
          auth_method: form.auth_method,
          key_path: form.key_path.trim(),
          password: form.password,
          workspace_path: form.workspace_path.trim(),
          install_dir: form.install_dir.trim() || '~/.nex-runner',
          server_ws_url: form.server_ws_url.trim(),
          use_relay: form.connection_mode === 'relay',
          relay_url: form.connection_mode === 'relay' ? form.relay_url.trim() : '',
          connection_mode: form.connection_mode,
          runner_listen_port: (() => {
            const p = Number(form.runner_listen_port.trim() || '18090');
            return Number.isInteger(p) && p >= 1 && p <= 65535 ? p : 18090;
          })(),
          dial_host_override: form.dial_host_override.trim(),
          install_mode: form.install_mode,
          download_url: form.download_url.trim(),
        }),
      });
      if (saved?.id) {
        setForm((prev) => ({ ...prev, id: saved.id }));
      }
      const linkedRunnerId = editingRunner?.id || sshTargetRunnerId(saved?.name || form.name.trim() || host);
      if (linkedRunnerId && runners.some((item) => item.id === linkedRunnerId)) {
        try {
          await updateRunnerPolicy(linkedRunnerId, {
            auto_update: autoUpdateDraft,
            update_mode: form.install_mode === 'scp' ? 'scp' : 'self_update',
            color: colorDraft,
            description: descriptionDraft.trim(),
            tags: tagsDraft.split(',').map((t) => t.trim()).filter(Boolean),
            delegation_policy: delegationPolicyDraft,
          });
        } catch {
          // ignore if runner policy patch fails (SSH save succeeded)
        }
      }

      if (!deployAfterSave || !saved?.id) {
        await refreshRegistries();
        setModalOpen(false);
        onFlash(formatMsg(locale, 'runners.savedSshServer', { name: saved.name }));
        return;
      }

      const res = await apiFetch<{ ok?: boolean; error?: string; log?: string }>(
        `/api/v1/ssh/targets/${encodeURIComponent(saved.id)}/deploy`,
        { method: 'POST' },
      );
      if (res?.ok) {
        await Promise.all([refreshRegistries(), refreshInitialData()]);
        window.setTimeout(() => void refreshInitialData(), 1500);
        setModalOpen(false);
        onFlash(formatMsg(locale, 'runners.deployedStartedRunnerOn', { name: saved.name }));
      } else {
        setFormError(res?.error || formatMsg(locale, 'runners.unknownError'));
        setDeployLog(res?.log || '');
        void refreshRegistries();
      }
    } catch (err) {
      setFormError(err instanceof Error ? err.message : String(err));
    } finally {
      setSaving(false);
    }
  };

  const runTargetAction = async (target: SSHTargetRecord, action: 'test' | 'deploy' | 'stop') => {
    setBusyById((prev) => ({ ...prev, [target.id]: action }));
    try {
      const res = await apiFetch<{ ok?: boolean; error?: string; log?: string; os?: string; arch?: string }>(
        `/api/v1/ssh/targets/${encodeURIComponent(target.id)}/${action}`,
        { method: 'POST' },
      );
      await refreshRegistries();
      if (action === 'deploy' || action === 'stop') {
        window.setTimeout(() => void refreshInitialData(), 1500);
      }
      setExpandedLogs((prev) => ({ ...prev, [target.id]: true }));
      if (res?.ok) {
        if (action === 'test') {
          onFlash(
            formatMsg(locale, 'runners.sshOk', {
              name: target.name,
              os: res.os || '',
              arch: res.arch || '',
            }),
          );
        } else if (action === 'deploy') {
          onFlash(
            formatMsg(locale, 'runners.deployedStartedRunnerOn', { name: target.name }),
          );
        } else {
          onFlash(formatMsg(locale, 'runners.stoppedRunnerOn', { name: target.name }));
        }
      } else {
        onFlash(
          formatMsg(locale, 'runners.actionFailed', {
            action,
            error: res?.error || formatMsg(locale, 'runners.unknownError'),
          }),
        );
      }
    } catch (err) {
      onFlash(err instanceof Error ? err.message : String(err));
    } finally {
      setBusyById((prev) => {
        const next = { ...prev };
        delete next[target.id];
        return next;
      });
    }
  };

  const [removingRunnerIds, setRemovingRunnerIds] = useState<Record<string, boolean>>({});
  const [pendingDeleteRunner, setPendingDeleteRunner] = useState<{ id: string; name: string } | null>(null);
  const [pendingRestartRunner, setPendingRestartRunner] = useState<{ id: string; name: string } | null>(null);
  const [restartingRunnerId, setRestartingRunnerId] = useState<string | null>(null);

  const restartRunner = async (target: { id: string; name: string }) => {
    setRestartingRunnerId(target.id);
    try {
      await apiFetch(`/api/v1/runners/${encodeURIComponent(target.id)}/restart`, { method: 'POST' });
      onFlash(formatMsg(locale, 'runners.restartedToast', { name: target.name }));
      setTimeout(() => {
        void refreshInitialData();
      }, 800);
    } catch (err) {
      onFlash(
        formatMsg(locale, 'runners.restartFailedToast', {
          name: target.name,
          error: err instanceof Error ? err.message : String(err),
        }),
      );
    } finally {
      if (mountedRef.current) setRestartingRunnerId(null);
    }
  };
  const [upgradingRunnerIds, setUpgradingRunnerIds] = useState<Record<string, boolean>>({});
  const [upgradingAll, setUpgradingAll] = useState(false);
  const [renamingRunnerId, setRenamingRunnerId] = useState<string | null>(null);
  const [renameDraft, setRenameDraft] = useState('');
  const [renameBusyId, setRenameBusyId] = useState<string | null>(null);
  const [openMenuKey, setOpenMenuKey] = useState<string | null>(null);
  const [openMenuUpward, setOpenMenuUpward] = useState(false);
  const menuContainerRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (!openMenuKey) return;
    const onDown = (event: MouseEvent) => {
      if (menuContainerRef.current && !menuContainerRef.current.contains(event.target as Node)) {
        setOpenMenuKey(null);
      }
    };
    document.addEventListener('mousedown', onDown);
    return () => document.removeEventListener('mousedown', onDown);
  }, [openMenuKey]);

  const upgradableCount = runners.filter(
    (r) =>
      r.status === 'online' &&
      !r.is_dev &&
      (r.incompatible || r.update_status === 'update_required' || r.update_status === 'update_available'),
  ).length;

  const triggerSingleUpgrade = async (r: RunnerRecord, mode: 'when_idle' | 'immediate') => {
    const matched = matchSshTargetForRunner(r);
    const useScp = Boolean(matched && (r.update_mode ? r.update_mode === 'scp' : matched.install_mode === 'scp'));
    if (useScp && matched) {
      setUpgradingRunnerIds((prev) => ({ ...prev, [r.id]: true }));
      try {
        await runTargetAction(matched, 'deploy');
      } finally {
        setUpgradingRunnerIds((prev) => {
          const next = { ...prev };
          delete next[r.id];
          return next;
        });
      }
      return;
    }
    setUpgradingRunnerIds((prev) => ({ ...prev, [r.id]: true }));
    try {
      const res = await triggerRunnerUpdate(r.id, { mode, force: true });
      if (res.ok) {
        onFlash(formatMsg(locale, 'runners.updateTriggered', { name: r.name || r.id }));
      } else if (res.error) {
        onFlash(res.error);
      }
    } finally {
      setUpgradingRunnerIds((prev) => {
        const next = { ...prev };
        delete next[r.id];
        return next;
      });
    }
  };

  const triggerAllUpgrades = async () => {
    setUpgradingAll(true);
    try {
      const res = await triggerAllRunnersUpdate({ mode: 'when_idle', force: false });
      if (res.ok) {
        onFlash(
          formatMsg(locale, 'runners.updateAllTriggered', {
            triggered: res.triggered ?? 0,
            skipped: res.skipped ?? 0,
          }),
        );
      } else if (res.error) {
        onFlash(res.error);
      }
    } finally {
      setUpgradingAll(false);
    }
  };

  const submitRunnerRename = async (r: RunnerRecord) => {
    const trimmed = renameDraft.trim();
    if (!trimmed || trimmed === r.name) {
      setRenamingRunnerId(null);
      return;
    }
    setRenameBusyId(r.id);
    try {
      await renameRunner(r.id, trimmed);
      setRenamingRunnerId(null);
      onFlash(formatMsg(locale, 'runners.renamedSuccess', { name: trimmed }));
    } catch (err) {
      onFlash(
        formatMsg(locale, 'runners.renameFailed', {
          error: err instanceof Error ? err.message : String(err),
        }),
      );
    } finally {
      setRenameBusyId(null);
    }
  };

  const removeRunner = async (r: { id: string; name: string }) => {
    setRemovingRunnerIds((prev) => ({ ...prev, [r.id]: true }));
    try {
      await apiFetch(`/api/v1/runners/${encodeURIComponent(r.id)}`, { method: 'DELETE' });
      await refreshInitialData();
      onFlash(formatMsg(locale, 'runners.removedRunner', { name: r.name || r.id }));
    } catch (err) {
      onFlash(err instanceof Error ? err.message : String(err));
    } finally {
      setRemovingRunnerIds((prev) => {
        const next = { ...prev };
        delete next[r.id];
        return next;
      });
    }
  };

  const livePreview = `${form.username.trim() || 'user'}@${form.host.trim() || 'host'}:${form.port.trim() || '22'}`;

  // Map each connected runner to its matching SSH target (by deterministic runner ID, name, or hostname).
  const matchSshTargetForRunner = (r: (typeof runners)[number]): (typeof sshTargets)[number] | undefined =>
    sshTargets.find(
      (t) =>
        sshTargetRunnerId(t.name) === r.id ||
        t.name.toLowerCase() === r.name.toLowerCase() ||
        (Boolean(r.hostname) && t.host.toLowerCase() === r.hostname!.toLowerCase()),
    );

  const renderSshActionButtons = (t: (typeof sshTargets)[number], isOnline: boolean, linkedRunner: RunnerRecord) => {
    const busy = busyById[t.id];
    const logOpen = Boolean(expandedLogs[t.id]);
    const menuKey = `ssh-${t.id}`;
    const menuOpen = openMenuKey === menuKey;
    return (
      <>
        <div
          ref={menuOpen ? menuContainerRef : undefined}
          className="relative inline-flex"
        >
          <button
            type="button"
            data-testid={`ssh-menu-toggle-${t.id}`}
            disabled={Boolean(busy)}
            onClick={(e) => {
              if (menuOpen) {
                setOpenMenuKey(null);
                return;
              }
              const rect = e.currentTarget.getBoundingClientRect();
              const spaceBelow = typeof window !== 'undefined' ? window.innerHeight - rect.bottom : 999;
              setOpenMenuUpward(spaceBelow < 210);
              setOpenMenuKey(menuKey);
            }}
            className={`inline-flex h-7 items-center gap-1 rounded-md border px-2 text-ui-xs font-medium transition-colors disabled:opacity-50 ${
              menuOpen
                ? 'border-foreground/30 bg-selected text-foreground'
                : 'border-border bg-card text-foreground-subtle hover:bg-hover hover:text-foreground'
            }`}
          >
            {busy ? <LoaderCircle className="size-3 animate-spin" /> : <Terminal className="size-3" />}
            <span>SSH</span>
            <ChevronDown className={`size-3 transition-transform ${menuOpen ? 'rotate-180' : ''}`} />
          </button>
          {menuOpen && (
            <div
              data-testid={`ssh-menu-${t.id}`}
              className={`absolute right-0 z-30 w-44 rounded-lg border border-border bg-popover p-1 shadow-lg ${
                openMenuUpward ? 'bottom-full mb-1' : 'top-full mt-1'
              }`}
            >
              <button
                type="button"
                data-testid={`ssh-test-${t.id}`}
                disabled={Boolean(busy)}
                onClick={() => {
                  setOpenMenuKey(null);
                  void runTargetAction(t, 'test');
                }}
                className="flex w-full items-center gap-2 rounded-md px-2.5 py-1.5 text-left text-ui-xs text-foreground transition-colors hover:bg-hover disabled:opacity-50"
              >
                <Wifi className="size-3.5 text-foreground-subtle" />
                <span>{formatMsg(locale, 'runners.test')}</span>
              </button>
              <button
                type="button"
                data-testid={`ssh-deploy-${t.id}`}
                disabled={Boolean(busy)}
                onClick={() => {
                  setOpenMenuKey(null);
                  void runTargetAction(t, 'deploy');
                }}
                className="flex w-full items-center gap-2 rounded-md px-2.5 py-1.5 text-left text-ui-xs text-foreground transition-colors hover:bg-hover disabled:opacity-50"
              >
                {t.install_mode === 'remote_install' ? (
                  <CloudDownload className="size-3.5 text-foreground-subtle" />
                ) : (
                  <Play className="size-3.5 text-foreground-subtle" />
                )}
                <span>
                  {busy === 'deploy'
                    ? formatMsg(locale, 'runners.deploying')
                    : t.install_mode === 'remote_install'
                      ? formatMsg(locale, 'runners.remoteInstall')
                      : formatMsg(locale, 'runners.scpDeploy')}
                </span>
              </button>
              {isOnline && (
                <button
                  type="button"
                  disabled={Boolean(busy)}
                  onClick={() => {
                    setOpenMenuKey(null);
                    void runTargetAction(t, 'stop');
                  }}
                  className="flex w-full items-center gap-2 rounded-md px-2.5 py-1.5 text-left text-ui-xs text-foreground transition-colors hover:bg-hover disabled:opacity-50"
                >
                  <Square className="size-3.5 text-foreground-subtle" />
                  <span>{formatMsg(locale, 'runners.stopRemoteRunner')}</span>
                </button>
              )}
              {t.last_log && (
                <button
                  type="button"
                  onClick={() => {
                    setOpenMenuKey(null);
                    setExpandedLogs((p) => ({ ...p, [t.id]: !p[t.id] }));
                  }}
                  className={`flex w-full items-center gap-2 rounded-md px-2.5 py-1.5 text-left text-ui-xs transition-colors hover:bg-hover ${
                    logOpen ? 'bg-selected font-medium text-foreground' : 'text-foreground'
                  }`}
                >
                  <Terminal className="size-3.5 text-foreground-subtle" />
                  <span>{formatMsg(locale, 'runners.toggleLogs')}</span>
                </button>
              )}
            </div>
          )}
        </div>
        <button
          type="button"
          data-testid={`ssh-edit-${t.id}`}
          onClick={() => openEditModal(t, linkedRunner)}
          aria-label={formatMsg(locale, 'runners.editSshServer')}
          title={formatMsg(locale, 'runners.editSshServer')}
          className="flex size-7 items-center justify-center rounded-md text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground"
        >
          <Settings className="size-3.5" />
        </button>
      </>
    );
  };

  return (
    <div className="space-y-6">
      {/* Connected Runners + Unified Actions Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <SectionHeading
          title={formatMsg(locale, 'runners.connectedRunners', { length: runners.length })}
          description={
            formatMsg(locale, 'runners.liveReverseConnectedRunnersPlatform')
          }
        />
        <div className="flex flex-wrap items-center gap-2">
          {upgradableCount > 0 && (
            <button
              type="button"
              data-testid="update-all-runners-btn"
              disabled={upgradingAll}
              onClick={() => void triggerAllUpgrades()}
              className="inline-flex h-8 items-center gap-1 rounded-lg border border-brand-blue/30 bg-brand-blue/10 px-2.5 text-ui-xs font-medium text-brand-blue transition-colors hover:bg-brand-blue/20 disabled:opacity-50"
            >
              {upgradingAll ? <LoaderCircle className="size-3 animate-spin" /> : <ArrowUpCircle className="size-3" />}
              <span>
                {upgradingAll
                  ? formatMsg(locale, 'runners.updatingAll')
                  : formatMsg(locale, 'runners.updateAllBtn', { count: upgradableCount })}
              </span>
            </button>
          )}
          <button
            type="button"
            data-testid="add-ssh-server-btn"
            onClick={openCreateModal}
            className="inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg bg-foreground px-3 text-ui-xs font-medium text-background transition-opacity hover:opacity-90"
          >
            <Plus className="size-3.5" />
            <span>{formatMsg(locale, 'runners.connectViaSsh')}</span>
          </button>
          <button
            type="button"
            data-testid="manual-join-btn"
            onClick={() => setManualModalOpen(true)}
            className="inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg border border-border bg-card px-2.5 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover"
          >
            <Terminal className="size-3.5" />
            <span>{formatMsg(locale, 'runners.manualJoin')}</span>
          </button>
          <button
            type="button"
            onClick={() => void refreshInitialData()}
            className="inline-flex h-8 items-center gap-1 rounded-lg border border-border bg-card px-2.5 text-ui-xs text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
          >
            <RefreshCw className="size-3" />
            <span>{formatMsg(locale, 'common.refresh')}</span>
          </button>
        </div>
      </div>

      <SettingsGroupCard className="!overflow-visible">
        {runners.length === 0 ? (
          <div className="px-5 py-8 text-center text-ui-sm text-foreground-subtlest">
            {formatMsg(locale, 'runners.noRunnersConnectedYet')}
          </div>
        ) : (
          runners.map((r) => {
            const removing = Boolean(removingRunnerIds[r.id]);
            const upgrading = Boolean(upgradingRunnerIds[r.id]);
            const matchedSsh = matchSshTargetForRunner(r);
            const sshLogOpen = matchedSsh ? Boolean(expandedLogs[matchedSsh.id]) : false;
            const formattedVersion = formatRunnerVersion(r.version, r.build_sha);
            const isRequired = Boolean(r.incompatible || r.update_status === 'update_required');
            const isAvailable = !isRequired && r.update_status === 'update_available';
            const phaseLabel = formatRunnerUpdatePhase(locale, r.update_phase, r.update_progress);
            const activeUpgradePhase = Boolean(
              r.update_phase && !['idle', 'succeeded', 'failed', 'rolled_back'].includes(r.update_phase),
            );
            return (
              <div
                key={r.id}
                data-testid={`connected-runner-${r.id}`}
                className="px-5 py-4"
              >
                <div className="grid grid-cols-1 items-center gap-3 sm:grid-cols-[minmax(0,1fr)_auto]">
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <span
                      className={`size-2 shrink-0 rounded-full ${
                        r.status === 'online' ? 'bg-success' : 'bg-foreground-subtlest'
                      }`}
                    />
                    {renamingRunnerId === r.id ? (
                      <form
                        onSubmit={(e) => {
                          e.preventDefault();
                          void submitRunnerRename(r);
                        }}
                        className="inline-flex items-center gap-1"
                      >
                        <input
                          type="text"
                          autoFocus
                          data-testid={`rename-runner-input-${r.id}`}
                          value={renameDraft}
                          disabled={renameBusyId === r.id}
                          maxLength={80}
                          placeholder={formatMsg(locale, 'runners.renamePlaceholder')}
                          onChange={(e) => setRenameDraft(e.target.value)}
                          onKeyDown={(e) => {
                            if (e.key === 'Escape') {
                              e.preventDefault();
                              setRenamingRunnerId(null);
                            }
                          }}
                          className={`${settingsInputClass} h-7 w-44 px-2 text-ui-sm`}
                        />
                        <button
                          type="submit"
                          data-testid={`save-runner-name-${r.id}`}
                          disabled={renameBusyId === r.id || !renameDraft.trim()}
                          aria-label={formatMsg(locale, 'common.save')}
                          className="flex size-7 items-center justify-center rounded-md bg-foreground text-background transition-opacity hover:opacity-90 disabled:opacity-40"
                        >
                          {renameBusyId === r.id ? <LoaderCircle className="size-3.5 animate-spin" /> : <Check className="size-3.5" />}
                        </button>
                        <button
                          type="button"
                          onClick={() => setRenamingRunnerId(null)}
                          aria-label={formatMsg(locale, 'common.cancel')}
                          className="flex size-7 items-center justify-center rounded-md border border-border text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
                        >
                          <X className="size-3.5" />
                        </button>
                      </form>
                    ) : (
                      <>
                        <span className="truncate text-ui-base font-medium text-foreground">{r.name}</span>
                        <button
                          type="button"
                          data-testid={`rename-runner-${r.id}`}
                          title={formatMsg(locale, 'runners.rename')}
                          aria-label={formatMsg(locale, 'runners.rename')}
                          onClick={() => {
                            setRenamingRunnerId(r.id);
                            setRenameDraft(r.name);
                          }}
                          className="flex size-6 items-center justify-center rounded-md text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground"
                        >
                          <Pencil className="size-3" />
                        </button>
                      </>
                    )}
                    <span
                      className={`rounded-md px-1.5 py-0.5 text-ui-xs font-medium ${
                        r.status === 'online'
                          ? 'bg-success-surface text-success-surface-fg'
                          : 'bg-tag text-foreground-subtle'
                      }`}
                    >
                      {r.status}
                    </span>
                    {formattedVersion && (
                      <span
                        data-testid={`runner-version-${r.id}`}
                        className="rounded-md border border-border bg-surface px-1.5 py-0.5 font-mono text-ui-xs text-foreground-subtle"
                      >
                        {formattedVersion}
                      </span>
                    )}
                    {r.is_dev && (
                      <span
                        data-testid={`runner-dev-badge-${r.id}`}
                        title={formatMsg(locale, 'runners.devAutoUpdateDisabled')}
                        className="rounded-md border border-amber-500/30 bg-amber-500/10 px-1.5 py-0.5 font-mono text-ui-xs font-medium text-amber-600 dark:text-amber-400"
                      >
                        {formatMsg(locale, 'runners.devBadge')}
                      </span>
                    )}
                    {r.elevated && (
                      <span
                        data-testid={`runner-admin-badge-${r.id}`}
                        className="inline-flex items-center gap-1 rounded-md border border-brand-blue/30 bg-brand-blue/10 px-1.5 py-0.5 text-ui-xs font-medium text-brand-blue"
                      >
                        <Shield className="size-3" />
                        <span>{formatMsg(locale, 'runners.adminBadge')}</span>
                      </span>
                    )}
                    {r.status === 'online' && r.os === 'darwin' && r.full_disk_access === false && (
                      <button
                        type="button"
                        data-testid={`runner-fda-btn-${r.id}`}
                        onClick={() => setFdaRunnerId(r.id)}
                        className="inline-flex items-center gap-1 rounded-md border border-amber-500/40 bg-amber-500/15 px-1.5 py-0.5 text-ui-xs font-medium text-amber-700 transition-colors hover:bg-amber-500/25 dark:text-amber-300"
                      >
                        <HardDrive className="size-3" />
                        <span>{formatMsg(locale, 'runners.fdaNeeded')}</span>
                      </button>
                    )}
                    {r.status === 'online' && r.os === 'darwin' && r.full_disk_access === true && (
                      <button
                        type="button"
                        data-testid={`runner-fda-granted-${r.id}`}
                        onClick={() => setFdaRunnerId(r.id)}
                        className="inline-flex items-center gap-1 rounded-md border border-success/30 bg-success-surface px-1.5 py-0.5 text-ui-xs font-medium text-success-surface-fg transition-opacity hover:opacity-85"
                      >
                        <ShieldCheck className="size-3" />
                        <span>{formatMsg(locale, 'runners.fdaGranted')}</span>
                      </button>
                    )}
                    {matchedSsh?.ssh_alias && (
                      <span className="inline-flex items-center gap-1 rounded-md bg-brand-blue/10 px-1.5 py-0.5 font-mono text-[11px] text-brand-blue">
                        <Link2 className="size-3" />
                        {matchedSsh.ssh_alias}
                      </span>
                    )}
                    {(matchedSsh?.connection_mode === 'server_to_runner' ||
                      reverseDialTargets.some((rt) => rt.runner_id === r.id)) && (
                      <span
                        data-testid={`runner-reverse-dial-badge-${r.id}`}
                        className="inline-flex items-center gap-1 rounded-md border border-indigo-500/30 bg-indigo-500/10 px-1.5 py-0.5 text-ui-xs font-medium text-indigo-600 dark:text-indigo-300"
                      >
                        <ArrowRight className="size-3" />
                        <span>{formatMsg(locale, 'runners.reverseDialBadge')}</span>
                      </span>
                    )}
                    {r.status === 'online' && typeof r.latency_ms === 'number' && (
                      <span
                        data-testid={`runner-latency-${r.id}`}
                        title={formatMsg(locale, 'runners.latencyTooltip', { ms: r.latency_ms })}
                        className={`inline-flex items-center rounded-md px-1.5 py-0.5 font-mono text-[11px] font-medium tabular-nums ${
                          r.latency_ms < 50
                            ? 'bg-success-surface text-success-surface-fg'
                            : r.latency_ms < 150
                              ? 'border border-amber-500/30 bg-amber-500/10 text-amber-600 dark:text-amber-400'
                              : 'bg-destructive-surface text-destructive-surface-fg'
                        }`}
                      >
                        {r.latency_ms}ms
                      </span>
                    )}
                    {phaseLabel && (
                      <span
                        data-testid={`runner-update-phase-${r.id}`}
                        title={r.update_message || undefined}
                        className={`inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-ui-xs font-medium ${
                          r.update_phase === 'failed' || r.update_phase === 'rolled_back'
                            ? 'bg-destructive-surface text-destructive-surface-fg'
                            : r.update_phase === 'succeeded'
                              ? 'bg-success-surface text-success-surface-fg'
                              : 'bg-brand-blue/10 text-brand-blue'
                        }`}
                      >
                        {activeUpgradePhase && <LoaderCircle className="size-3 animate-spin" />}
                        <span>{phaseLabel}</span>
                      </span>
                    )}
                  </div>
                  <div className="mt-1 flex flex-wrap items-center gap-1.5 text-ui-xs text-foreground-subtle">
                    <span className="rounded bg-surface px-1.5 py-0.5 font-mono">{r.os}</span>
                    <span className="rounded bg-surface px-1.5 py-0.5 font-mono">{r.arch}</span>
                    <span className="rounded bg-surface px-1.5 py-0.5 font-mono">{r.shell || 'default'}</span>
                    {matchedSsh && (
                      <span className="rounded bg-surface px-1.5 py-0.5 font-mono text-[11px]">
                        {matchedSsh.username ? `${matchedSsh.username}@` : ''}
                        {matchedSsh.host}:{matchedSsh.port || 22}
                      </span>
                    )}
                    {r.hostname ? <span className="font-mono">{r.hostname}</span> : null}
                    {r.workspace_default ? <span className="truncate font-mono">{r.workspace_default}</span> : null}
                    {r.delegation_policy === 'read_only' && (
                      <span className="rounded bg-amber-500/15 px-1.5 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300">
                        {formatMsg(locale, 'runners.delegation.badgeReadOnly')}
                      </span>
                    )}
                    {r.delegation_policy === 'deny' && (
                      <span className="rounded bg-destructive-surface px-1.5 py-0.5 text-[11px] font-medium text-destructive-surface-fg">
                        {formatMsg(locale, 'runners.delegation.badgeDeny')}
                      </span>
                    )}
                  </div>
                  {(r.description || (r.tags && r.tags.length > 0)) && (
                    <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-ui-xs text-foreground-subtle">
                      {r.description && <span className="text-foreground-subtle">{r.description}</span>}
                      {(r.tags || []).map((tag) => (
                        <span
                          key={tag}
                          className="rounded-md border border-border bg-surface px-1.5 py-0.5 font-mono text-[11px] text-foreground-subtle"
                        >
                          #{tag}
                        </span>
                      ))}
                    </div>
                  )}
                  {r.environment && (
                    <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-[11px] text-foreground-subtlest">
                      {r.environment.cpu_cores > 0 && (
                        <span className="rounded bg-surface px-1.5 py-0.5 font-mono">
                          {r.environment.memory_gb && r.environment.memory_gb > 0
                            ? formatMsg(locale, 'runners.env.cpuRam', { cores: r.environment.cpu_cores, gb: r.environment.memory_gb })
                            : formatMsg(locale, 'runners.env.cpuOnly', { cores: r.environment.cpu_cores })}
                        </span>
                      )}
                      {r.environment.gpu && (
                        <span className="rounded bg-surface px-1.5 py-0.5 font-mono">{r.environment.gpu}</span>
                      )}
                      {r.environment.has_gui && (
                        <span className="rounded bg-surface px-1.5 py-0.5">{formatMsg(locale, 'runners.env.gui')}</span>
                      )}
                      {r.environment.browser_ready && (
                        <span className="rounded bg-surface px-1.5 py-0.5">{formatMsg(locale, 'runners.env.browser')}</span>
                      )}
                      {r.environment.toolchains &&
                        Object.entries(r.environment.toolchains).slice(0, 5).map(([toolName, ver]) => (
                          <span key={toolName} className="rounded bg-surface px-1.5 py-0.5 font-mono">
                            {toolName} {ver}
                          </span>
                        ))}
                      {r.environment.local_mcps && r.environment.local_mcps.length > 0 && (
                        <span className="rounded bg-surface px-1.5 py-0.5 font-mono">
                          {formatMsg(locale, 'runners.env.localMcps', { names: r.environment.local_mcps.join(', ') })}
                        </span>
                      )}
                    </div>
                  )}
                  {matchedSsh?.last_error && (
                    <p className="mt-1 truncate text-ui-xs text-destructive">{matchedSsh.last_error}</p>
                  )}
                  {r.status === 'online' && isRequired && (
                    <div
                      data-testid={`runner-update-required-${r.id}`}
                      className="mt-2 flex flex-wrap items-center justify-between gap-2 rounded-lg border border-destructive/30 bg-destructive-surface/60 px-3 py-2 text-ui-xs text-destructive-surface-fg"
                    >
                      <div className="flex min-w-0 items-center gap-1.5">
                        <AlertTriangle className="size-3.5 shrink-0" />
                        <span className="font-medium">
                          {formatMsg(locale, 'runners.updateRequired', {
                            version: formatRunnerVersion(r.target_version, r.target_build_sha) || 'latest',
                          })}
                        </span>
                        {r.update_reason && <span className="truncate opacity-85">— {r.update_reason}</span>}
                      </div>
                      <button
                        type="button"
                        data-testid={`upgrade-runner-${r.id}`}
                        disabled={upgrading || activeUpgradePhase}
                        onClick={() => void triggerSingleUpgrade(r, 'immediate')}
                        className="inline-flex h-6 shrink-0 items-center gap-1 rounded-md bg-destructive px-2 text-ui-xs font-medium text-white transition-opacity hover:opacity-90 disabled:opacity-50"
                      >
                        {upgrading ? <LoaderCircle className="size-3 animate-spin" /> : <ArrowUpCircle className="size-3" />}
                        <span>
                          {Boolean(matchedSsh && (r.update_mode ? r.update_mode === 'scp' : matchedSsh.install_mode === 'scp'))
                            ? formatMsg(locale, 'runners.updateViaScpBtn')
                            : formatMsg(locale, 'runners.updateNowBtn')}
                        </span>
                      </button>
                    </div>
                  )}
                  {r.status === 'online' && isAvailable && (
                    <div
                      data-testid={`runner-update-available-${r.id}`}
                      className="mt-2 flex flex-wrap items-center justify-between gap-2 rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-1.5 text-ui-xs text-amber-700 dark:text-amber-300"
                    >
                      <div className="flex min-w-0 items-center gap-1.5">
                        <ArrowUpCircle className="size-3.5 shrink-0" />
                        <span className="font-medium">
                          {formatMsg(locale, 'runners.updateAvailable', {
                            version: formatRunnerVersion(r.target_version, r.target_build_sha) || 'latest',
                          })}
                        </span>
                        {r.is_dev && (
                          <span className="truncate opacity-80">({formatMsg(locale, 'runners.devAutoUpdateDisabled')})</span>
                        )}
                      </div>
                      <button
                        type="button"
                        data-testid={`upgrade-runner-${r.id}`}
                        disabled={upgrading || activeUpgradePhase}
                        onClick={() => void triggerSingleUpgrade(r, 'when_idle')}
                        className="inline-flex h-6 shrink-0 items-center gap-1 rounded-md border border-amber-500/40 bg-card px-2 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
                      >
                        {upgrading ? <LoaderCircle className="size-3 animate-spin" /> : <ArrowUpCircle className="size-3" />}
                        <span>
                          {Boolean(matchedSsh && (r.update_mode ? r.update_mode === 'scp' : matchedSsh.install_mode === 'scp'))
                            ? formatMsg(locale, 'runners.updateViaScpBtn')
                            : formatMsg(locale, 'runners.updateBtn')}
                        </span>
                      </button>
                    </div>
                  )}
                  {r.status !== 'online' && (isRequired || isAvailable) && (
                    <div
                      data-testid={`runner-update-offline-${r.id}`}
                      className="mt-2 flex flex-wrap items-center justify-between gap-2 rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-1.5 text-ui-xs text-amber-700 dark:text-amber-300"
                    >
                      <div className="flex min-w-0 items-center gap-1.5">
                        <AlertTriangle className="size-3.5 shrink-0" />
                        <span className="truncate font-medium">
                          {formatMsg(locale, 'runners.offlineOutdatedHint', { version: r.target_version || 'latest' })}
                        </span>
                      </div>
                      <button
                        type="button"
                        onClick={() => {
                          setManualModalOpen(true);
                          void navigator.clipboard?.writeText(joinCmd);
                          onFlash(formatMsg(locale, 'common.copied'));
                        }}
                        className="inline-flex h-6 shrink-0 items-center gap-1 rounded-md border border-amber-500/40 bg-card px-2 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover"
                      >
                        <Copy className="size-3" />
                        <span>{formatMsg(locale, 'runners.copyJoinCommandBtn')}</span>
                      </button>
                    </div>
                  )}
                  {r.status === 'online' && r.update_phase === 'draining' && (
                    <div
                      data-testid={`runner-draining-hint-${r.id}`}
                      className="mt-2 flex flex-wrap items-center justify-between gap-2 rounded-lg border border-brand-blue/30 bg-brand-blue/10 px-3 py-1.5 text-ui-xs text-brand-blue"
                    >
                      <div className="flex min-w-0 items-center gap-1.5">
                        <LoaderCircle className="size-3.5 shrink-0 animate-spin" />
                        <span className="truncate font-medium">
                          {r.update_message || formatMsg(locale, 'runners.phase.draining')}
                        </span>
                      </div>
                      <button
                        type="button"
                        data-testid={`force-upgrade-runner-${r.id}`}
                        disabled={upgrading}
                        onClick={() => void triggerSingleUpgrade(r, 'immediate')}
                        className="inline-flex h-6 shrink-0 items-center gap-1 rounded-md border border-brand-blue/40 bg-card px-2 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
                      >
                        <ArrowUpCircle className="size-3" />
                        <span>{formatMsg(locale, 'runners.updateNowBtn')}</span>
                      </button>
                    </div>
                  )}
                  {r.update_error && (
                    <p className="mt-1 truncate text-ui-xs text-destructive">{r.update_error}</p>
                  )}
                  {speedtestResults[r.id] && (
                    <p
                      data-testid={`runner-speedtest-result-${r.id}`}
                      className="mt-1.5 inline-flex items-center gap-1.5 rounded-md border border-border bg-surface px-2 py-0.5 font-mono text-[11px] text-foreground-subtle"
                    >
                      <Gauge className="size-3 shrink-0 text-brand-blue" />
                      <span>
                        {speedtestResults[r.id].throughput_unsupported ||
                        typeof speedtestResults[r.id].download_mbps !== 'number'
                          ? formatMsg(locale, 'runners.speedtestRttOnly', {
                              rtt: speedtestResults[r.id].rtt_ms,
                              jitter: speedtestResults[r.id].jitter_ms,
                            })
                          : formatMsg(locale, 'runners.speedtestResult', {
                              rtt: speedtestResults[r.id].rtt_ms,
                              jitter: speedtestResults[r.id].jitter_ms,
                              down: speedtestResults[r.id].download_mbps!.toFixed(1),
                              up: (speedtestResults[r.id].upload_mbps ?? 0).toFixed(1),
                            })}
                      </span>
                    </p>
                  )}
                </div>
                <div className="flex flex-wrap items-center justify-end gap-1.5">
                  {r.status === 'online' && (
                    <button
                      type="button"
                      data-testid={`speedtest-runner-${r.id}`}
                      disabled={Boolean(speedtestingById[r.id])}
                      title={formatMsg(locale, 'runners.speedtest')}
                      aria-label={formatMsg(locale, 'runners.speedtest')}
                      onClick={() => void runRunnerSpeedtest(r)}
                      className="inline-flex h-7 items-center gap-1 rounded-md border border-border bg-card px-2 text-ui-xs font-medium text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground disabled:opacity-50"
                    >
                      {speedtestingById[r.id] ? (
                        <LoaderCircle className="size-3 animate-spin" />
                      ) : (
                        <Gauge className="size-3" />
                      )}
                      <span>
                        {speedtestingById[r.id]
                          ? formatMsg(locale, 'runners.speedtesting')
                          : formatMsg(locale, 'runners.speedtest')}
                      </span>
                    </button>
                  )}
                  {matchedSsh ? (
                    renderSshActionButtons(matchedSsh, r.status === 'online', r)
                  ) : (
                    <button
                      type="button"
                      data-testid={`edit-runner-settings-${r.id}`}
                      onClick={() => openRunnerSettingsModal(r)}
                      aria-label={formatMsg(locale, 'runners.editRunnerSettings')}
                      title={formatMsg(locale, 'runners.editRunnerSettings')}
                      className="flex size-7 items-center justify-center rounded-md text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground"
                    >
                      <Settings className="size-3.5" />
                    </button>
                  )}
                  {(r.id === 'run_desktop_embedded' || r.status === 'online') && (
                    <button
                      type="button"
                      data-testid={`restart-runner-${r.id}`}
                      disabled={restartingRunnerId === r.id}
                      title={formatMsg(locale, 'runners.restartRunner')}
                      aria-label={formatMsg(locale, 'runners.restartRunner')}
                      onClick={() => setPendingRestartRunner({ id: r.id, name: r.name || r.id })}
                      className="flex size-7 items-center justify-center rounded-md text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground disabled:opacity-50"
                    >
                      {restartingRunnerId === r.id ? (
                        <LoaderCircle className="size-3.5 animate-spin" />
                      ) : (
                        <RefreshCw className="size-3.5" />
                      )}
                    </button>
                  )}
                  {r.id !== 'run_desktop_embedded' && (
                    <button
                      type="button"
                      data-testid={`remove-runner-${r.id}`}
                      disabled={removing}
                      title={formatMsg(locale, 'runners.removeRunner')}
                      aria-label={formatMsg(locale, 'runners.removeRunner')}
                      onClick={() => setPendingDeleteRunner({ id: r.id, name: r.name || r.id })}
                      className="flex size-7 items-center justify-center rounded-md text-foreground-subtlest transition-colors hover:bg-destructive-surface hover:text-destructive-surface-fg disabled:opacity-50"
                    >
                      {removing ? (
                        <LoaderCircle className="size-3.5 animate-spin" />
                      ) : (
                        <Trash2 className="size-3.5" />
                      )}
                    </button>
                  )}
                </div>
                </div>
                {matchedSsh && sshLogOpen && matchedSsh.last_log && (
                  <pre className="mt-3 max-h-56 overflow-auto rounded-lg border border-border bg-surface p-3 font-mono text-[11px] leading-relaxed text-foreground-subtle whitespace-pre-wrap">
                    {matchedSsh.last_log}
                  </pre>
                )}
              </div>
            );
          })
        )}
      </SettingsGroupCard>

      {/* Server -> Runner Active Dial Targets */}
      {reverseDialTargets.length > 0 && (
        <div className="space-y-3" data-testid="reverse-dial-targets-section">
          <SectionHeading
            title={formatMsg(locale, 'runners.reverseTargetsTitle', { count: reverseDialTargets.length })}
            description={formatMsg(locale, 'runners.reverseTargetsDesc')}
          />
          <SettingsGroupCard>
            {reverseDialTargets.map((rt) => {
              const busyAction = reverseBusyById[rt.id];
              const statusTone =
                rt.last_status === 'connected'
                  ? 'bg-success-surface text-success-surface-fg'
                  : rt.last_status === 'error'
                    ? 'bg-destructive-surface text-destructive-surface-fg'
                    : 'bg-tag text-foreground-subtle';
              return (
                <div
                  key={rt.id}
                  data-testid={`reverse-dial-target-${rt.id}`}
                  className="flex flex-wrap items-center justify-between gap-3 px-5 py-3.5"
                >
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span
                        className={`size-2 shrink-0 rounded-full ${
                          rt.last_status === 'connected'
                            ? 'bg-success'
                            : rt.last_status === 'error'
                              ? 'bg-destructive'
                              : 'bg-amber-500'
                        }`}
                      />
                      <span className="truncate text-ui-sm font-medium text-foreground">
                        {rt.name || rt.dial_addr}
                      </span>
                      <span className={`rounded-md px-1.5 py-0.5 text-ui-xs font-medium ${statusTone}`}>
                        {formatReverseStatusLabel(rt.last_status)}
                      </span>
                      <code className="rounded-md border border-border bg-surface px-1.5 py-0.5 font-mono text-[11px] text-foreground-subtle">
                        {rt.dial_addr}
                      </code>
                      {rt.expected_fp && (
                        <span
                          title={rt.expected_fp}
                          className="rounded-md border border-border bg-surface px-1.5 py-0.5 font-mono text-[11px] text-foreground-subtlest"
                        >
                          {formatMsg(locale, 'runners.reversePinnedFpLabel')}: {rt.expected_fp.slice(0, 12)}…
                        </span>
                      )}
                    </div>
                    {rt.last_error && (
                      <div className="mt-1 truncate text-ui-xs text-destructive-surface-fg">
                        {rt.last_error}
                      </div>
                    )}
                  </div>
                  <div className="flex items-center gap-1.5">
                    <button
                      type="button"
                      data-testid={`reverse-reconnect-${rt.id}`}
                      disabled={Boolean(busyAction)}
                      onClick={() => void handleReconnectReverseTarget(rt)}
                      className="inline-flex h-7 items-center gap-1 rounded-md border border-border bg-card px-2.5 text-ui-xs font-medium text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground disabled:opacity-50"
                    >
                      {busyAction === 'reconnect' ? (
                        <LoaderCircle className="size-3 animate-spin" />
                      ) : (
                        <RefreshCw className="size-3" />
                      )}
                      <span>
                        {busyAction === 'reconnect'
                          ? formatMsg(locale, 'runners.reverseReconnecting')
                          : formatMsg(locale, 'runners.reverseReconnect')}
                      </span>
                    </button>
                    <button
                      type="button"
                      data-testid={`reverse-delete-${rt.id}`}
                      disabled={Boolean(busyAction)}
                      onClick={() => void handleDeleteReverseTarget(rt)}
                      aria-label={formatMsg(locale, 'runners.removeRunner')}
                      className="flex size-7 items-center justify-center rounded-md text-foreground-subtlest transition-colors hover:bg-destructive-surface hover:text-destructive-surface-fg disabled:opacity-50"
                    >
                      {busyAction === 'delete' ? (
                        <LoaderCircle className="size-3.5 animate-spin" />
                      ) : (
                        <Trash2 className="size-3.5" />
                      )}
                    </button>
                  </div>
                </div>
              );
            })}
          </SettingsGroupCard>
        </div>
      )}

      {/* Manual Join Steps Modal */}
      {manualModalOpen && (
        <div
          data-testid="manual-join-modal-backdrop"
          onMouseDown={(e) => {
            if (e.target === e.currentTarget) setManualModalOpen(false);
          }}
          className="fixed inset-0 z-50 flex items-start justify-center overflow-y-auto bg-black/40 px-4 pt-[8vh] pb-8 backdrop-blur-[2px]"
        >
          <div
            data-testid="manual-join-modal"
            className="w-full max-w-[600px] overflow-hidden rounded-2xl border border-border bg-popover text-foreground shadow-2xl"
          >
            <div className="flex items-start justify-between gap-3 border-b border-border px-5 py-4">
              <div className="min-w-0">
                <h2 className="text-ui-lg font-semibold text-foreground">
                  {formatMsg(locale, 'runners.manualRunnerJoinCommand')}
                </h2>
                <p className="mt-0.5 text-ui-xs text-foreground-subtlest">
                  {formatMsg(locale, 'runners.forNatFirewalledHosts')}
                </p>
              </div>
              <button
                type="button"
                onClick={() => setManualModalOpen(false)}
                className="flex size-7 items-center justify-center rounded-lg text-foreground-subtlest hover:bg-hover hover:text-foreground"
              >
                <X className="size-4" />
              </button>
            </div>

            <div className="max-h-[75vh] space-y-4 overflow-y-auto px-5 py-4">
              {runnerAuth && (
                <div
                  data-testid="runner-auth-panel"
                  className="space-y-2.5 rounded-lg border border-border bg-surface/60 p-3.5"
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div>
                      <div className="text-ui-xs font-medium text-foreground">
                        {formatMsg(locale, 'runners.authSectionTitle')}
                      </div>
                      <div className="text-ui-xs text-foreground-subtlest">
                        {runnerAuth.env_managed
                          ? formatMsg(locale, 'runners.requireAuthEnvManaged')
                          : formatMsg(locale, 'runners.authSectionDesc')}
                      </div>
                    </div>
                    <label className="inline-flex items-center gap-2 text-ui-xs text-foreground">
                      <input
                        type="checkbox"
                        data-testid="runner-require-auth-toggle"
                        checked={runnerAuth.require_auth}
                        disabled={authBusy || runnerAuth.env_managed}
                        onChange={(e) => void toggleRequireAuth(e.target.checked)}
                        className="accent-brand-blue"
                      />
                      <span>{formatMsg(locale, 'runners.requireAuthLabel')}</span>
                    </label>
                  </div>
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="text-ui-xs text-foreground-subtle">
                      {formatMsg(locale, 'runners.pairingSecretLabel')}:
                    </span>
                    <code
                      data-testid="runner-pairing-secret-val"
                      className="flex-1 truncate rounded border border-border bg-card px-2 py-1 font-mono text-ui-xs text-foreground"
                    >
                      {showPairingSecret
                        ? runnerAuth.pairing_secret
                        : `${runnerAuth.pairing_secret.slice(0, 6)}••••••••${runnerAuth.pairing_secret.slice(-4)}`}
                    </code>
                    <button
                      type="button"
                      onClick={() => setShowPairingSecret((v) => !v)}
                      className="flex h-7 items-center gap-1 rounded-md border border-border bg-card px-2 text-ui-xs text-foreground-subtle hover:bg-hover hover:text-foreground"
                    >
                      {showPairingSecret ? <EyeOff className="size-3" /> : <Eye className="size-3" />}
                    </button>
                    {!runnerAuth.env_managed && (
                      <button
                        type="button"
                        data-testid="runner-rotate-secret-btn"
                        disabled={authBusy}
                        onClick={() => void rotatePairingSecret()}
                        className="flex h-7 items-center gap-1 rounded-md border border-border bg-card px-2.5 text-ui-xs text-foreground transition-colors hover:bg-hover disabled:opacity-50"
                      >
                        <KeyRound className="size-3" />
                        <span>{formatMsg(locale, 'runners.rotateSecretBtn')}</span>
                      </button>
                    )}
                  </div>
                </div>
              )}

              {/* Zero-SSH One-Liner Installers (Windows PowerShell & Linux/macOS) */}
              <div className="space-y-2.5 rounded-lg border border-border bg-surface/40 p-3.5">
                <div className="flex flex-wrap items-start justify-between gap-2">
                  <div>
                    <div className="text-ui-xs font-medium text-foreground">
                      {formatMsg(locale, 'runners.oneLinerTitle')}
                    </div>
                    <div className="text-ui-xs text-foreground-subtlest">
                      {formatMsg(locale, 'runners.oneLinerDesc')}
                    </div>
                  </div>
                  <label className="inline-flex cursor-pointer items-center gap-1.5 text-ui-xs text-foreground-subtle select-none">
                    <input
                      type="checkbox"
                      data-testid="runner-oneliner-relay-toggle"
                      disabled={oneLinerRelayLoading}
                      checked={oneLinerUseRelay}
                      onChange={(e) => void toggleOneLinerRelay(e.target.checked)}
                      className="size-3.5 accent-brand-blue"
                    />
                    <span>{formatMsg(locale, 'runners.useRelayTunnel')}</span>
                  </label>
                </div>

                <div className="space-y-1">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="text-ui-xs text-foreground-subtle">
                      {formatMsg(locale, 'runners.oneLinerWindows')}
                    </div>
                    <label className="inline-flex cursor-pointer items-center gap-1.5 text-ui-xs text-foreground-subtle select-none">
                      <input
                        type="checkbox"
                        data-testid="runner-win-install-admin-toggle"
                        checked={winInstallAdmin}
                        onChange={(e) => setWinInstallAdmin(e.target.checked)}
                        className="size-3.5 accent-brand-blue"
                      />
                      <span>{formatMsg(locale, 'runners.winInstallAsAdmin')}</span>
                    </label>
                  </div>
                  <div className="flex items-center justify-between gap-2 rounded-lg border border-border bg-surface px-3 py-2">
                    <code data-testid="runner-win-install-cmd" className="truncate font-mono text-ui-xs text-foreground">
                      {winInstallCmd}
                    </code>
                    <button
                      type="button"
                      onClick={() => {
                        void navigator.clipboard?.writeText(winInstallCmd);
                        setCopiedKey('win');
                        setTimeout(() => setCopiedKey((cur) => (cur === 'win' ? null : cur)), 1500);
                      }}
                      className="flex shrink-0 items-center gap-1 rounded-md border border-border bg-card px-2.5 py-1 text-ui-xs text-foreground transition-colors hover:bg-hover"
                    >
                      {copiedKey === 'win' ? <Check className="size-3 text-success" /> : <Copy className="size-3" />}
                      <span>{copiedKey === 'win' ? formatMsg(locale, 'common.copied') : formatMsg(locale, 'runners.copyCommand')}</span>
                    </button>
                  </div>
                </div>

                <div className="space-y-1">
                  <div className="text-ui-xs text-foreground-subtle">
                    {formatMsg(locale, 'runners.oneLinerUnix')}
                  </div>
                  <div className="flex items-center justify-between gap-2 rounded-lg border border-border bg-surface px-3 py-2">
                    <code data-testid="runner-unix-install-cmd" className="truncate font-mono text-ui-xs text-foreground">
                      {unixInstallCmd}
                    </code>
                    <button
                      type="button"
                      onClick={() => {
                        void navigator.clipboard?.writeText(unixInstallCmd);
                        setCopiedKey('unix');
                        setTimeout(() => setCopiedKey((cur) => (cur === 'unix' ? null : cur)), 1500);
                      }}
                      className="flex shrink-0 items-center gap-1 rounded-md border border-border bg-card px-2.5 py-1 text-ui-xs text-foreground transition-colors hover:bg-hover"
                    >
                      {copiedKey === 'unix' ? <Check className="size-3 text-success" /> : <Copy className="size-3" />}
                      <span>{copiedKey === 'unix' ? formatMsg(locale, 'common.copied') : formatMsg(locale, 'runners.copyCommand')}</span>
                    </button>
                  </div>
                </div>
              </div>

              <div className="flex items-center justify-between gap-2 rounded-lg border border-border bg-surface px-3 py-2">
                <code data-testid="runner-manual-join-cmd" className="truncate font-mono text-ui-sm text-foreground">
                  {joinCmd}
                </code>
                <button
                  type="button"
                  onClick={() => {
                    void navigator.clipboard?.writeText(joinCmd);
                    setCopied(true);
                    setTimeout(() => setCopied(false), 1500);
                  }}
                  className="flex shrink-0 items-center gap-1 rounded-md border border-border bg-card px-2.5 py-1 text-ui-xs text-foreground transition-colors hover:bg-hover"
                >
                  {copied ? <Check className="size-3 text-success" /> : <Copy className="size-3" />}
                  <span>{copied ? (formatMsg(locale, 'common.copied')) : formatMsg(locale, 'runners.copyCommand')}</span>
                </button>
              </div>

              <div className="space-y-2 rounded-lg border border-border bg-surface/40 p-3.5">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <div className="text-ui-xs font-medium text-foreground">
                      {formatMsg(locale, 'runners.relayPairTitle')}
                    </div>
                    <div className="text-ui-xs text-foreground-subtlest">
                      {formatMsg(locale, 'runners.relayPairDesc')}
                    </div>
                  </div>
                  <button
                    type="button"
                    data-testid="generate-relay-pair-cmd-btn"
                    disabled={relayPairLoading}
                    onClick={() => void generateRelayPairCommand()}
                    className="inline-flex h-7 items-center gap-1 rounded-md border border-border bg-card px-2.5 text-ui-xs text-foreground transition-colors hover:bg-hover disabled:opacity-50"
                  >
                    {relayPairLoading ? <LoaderCircle className="size-3 animate-spin" /> : <Link2 className="size-3" />}
                    <span>
                      {relayPairLoading
                        ? formatMsg(locale, 'runners.generatingRelayPair')
                        : formatMsg(locale, 'runners.generateRelayPairBtn')}
                    </span>
                  </button>
                </div>
                {relayPairCmd && (
                  <div className="flex items-center justify-between gap-2 rounded-lg border border-border bg-card px-3 py-2">
                    <code data-testid="runner-relay-pair-cmd" className="truncate font-mono text-ui-xs text-foreground">
                      {relayPairCmd}
                    </code>
                    <button
                      type="button"
                      onClick={() => {
                        void navigator.clipboard?.writeText(relayPairCmd);
                        setRelayCopied(true);
                        setTimeout(() => setRelayCopied(false), 1500);
                      }}
                      className="flex shrink-0 items-center gap-1 rounded-md border border-border bg-surface px-2.5 py-1 text-ui-xs text-foreground transition-colors hover:bg-hover"
                    >
                      {relayCopied ? <Check className="size-3 text-success" /> : <Copy className="size-3" />}
                      <span>{relayCopied ? formatMsg(locale, 'common.copied') : formatMsg(locale, 'runners.copyCommand')}</span>
                    </button>
                  </div>
                )}
              </div>

              {/* Server -> Runner Active Dial (One-Way Firewall / Air-Gapped) */}
              <div
                data-testid="manual-reverse-dial-section"
                className="space-y-2.5 rounded-lg border border-border bg-surface/40 p-3.5"
              >
                <div>
                  <div className="text-ui-xs font-medium text-foreground">
                    {formatMsg(locale, 'runners.reverseSectionTitle')}
                  </div>
                  <div className="text-ui-xs text-foreground-subtlest">
                    {formatMsg(locale, 'runners.reverseSectionDesc')}
                  </div>
                  {serverIdentity?.short_fingerprint && (
                    <div className="mt-1 font-mono text-[11px] text-foreground-subtle">
                      {formatMsg(locale, 'runners.reverseServerFpLabel')}: {serverIdentity.short_fingerprint}
                    </div>
                  )}
                </div>

                <div className="space-y-1">
                  <div className="text-ui-xs text-foreground-subtle">
                    {formatMsg(locale, 'runners.reverseListenCmdLabel')}
                  </div>
                  <div className="flex items-center justify-between gap-2 rounded-lg border border-border bg-surface px-3 py-2">
                    <code data-testid="runner-reverse-listen-cmd" className="truncate font-mono text-ui-xs text-foreground">
                      {reverseListenCmd}
                    </code>
                    <button
                      type="button"
                      onClick={() => {
                        void navigator.clipboard?.writeText(reverseListenCmd);
                        setReverseListenCopied(true);
                        setTimeout(() => setReverseListenCopied(false), 1500);
                      }}
                      className="flex shrink-0 items-center gap-1 rounded-md border border-border bg-card px-2.5 py-1 text-ui-xs text-foreground transition-colors hover:bg-hover"
                    >
                      {reverseListenCopied ? <Check className="size-3 text-success" /> : <Copy className="size-3" />}
                      <span>{reverseListenCopied ? formatMsg(locale, 'common.copied') : formatMsg(locale, 'runners.copyCommand')}</span>
                    </button>
                  </div>
                </div>

                <form onSubmit={(e) => void handleAddReverseDialTarget(e)} className="space-y-2">
                  <div className="text-ui-xs text-foreground-subtle">
                    {formatMsg(locale, 'runners.reverseAddTargetLabel')}
                  </div>
                  {reverseFormErr && (
                    <div className="rounded-md border border-destructive/30 bg-destructive-surface px-2.5 py-1.5 text-ui-xs text-destructive-surface-fg">
                      {reverseFormErr}
                    </div>
                  )}
                  <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                    <input
                      data-testid="reverse-target-name-input"
                      value={reverseFormName}
                      onChange={(e) => setReverseFormName(e.target.value)}
                      placeholder={formatMsg(locale, 'runners.reverseTargetNamePlaceholder')}
                      className={settingsInputClass}
                    />
                    <input
                      data-testid="reverse-target-addr-input"
                      value={reverseFormAddr}
                      onChange={(e) => setReverseFormAddr(e.target.value)}
                      placeholder={formatMsg(locale, 'runners.reverseDialAddrPlaceholder')}
                      className={settingsMonoInputClass}
                    />
                  </div>
                  <div className="flex flex-wrap items-center gap-2">
                    <input
                      data-testid="reverse-target-fp-input"
                      value={reverseFormFP}
                      onChange={(e) => setReverseFormFP(e.target.value)}
                      placeholder={formatMsg(locale, 'runners.reverseExpectedFpPlaceholder')}
                      className={`${settingsMonoInputClass} flex-1`}
                    />
                    <button
                      type="submit"
                      data-testid="reverse-target-add-btn"
                      disabled={reverseFormBusy}
                      className="inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg bg-foreground px-3 text-ui-xs font-medium text-background transition-opacity hover:opacity-90 disabled:opacity-50"
                    >
                      {reverseFormBusy ? <LoaderCircle className="size-3 animate-spin" /> : <Plus className="size-3.5" />}
                      <span>
                        {reverseFormBusy
                          ? formatMsg(locale, 'runners.reverseAddingTarget')
                          : formatMsg(locale, 'runners.reverseAddTargetBtn')}
                      </span>
                    </button>
                  </div>
                </form>
              </div>
            </div>
          </div>
        </div>
      )}

      {/* Nex-Aligned New / Edit SSH Connection Modal */}
      {modalOpen && (
        <div
          data-testid="ssh-server-modal-backdrop"
          onMouseDown={(e) => {
            if (e.target === e.currentTarget && !saving) setModalOpen(false);
          }}
          className="fixed inset-0 z-50 flex items-start justify-center overflow-y-auto bg-black/40 px-4 pt-[8vh] pb-8 backdrop-blur-[2px]"
        >
          <form
            data-testid="ssh-server-modal"
            onSubmit={(e) => void submitForm(e, !form.id)}
            className="w-full max-w-[540px] overflow-hidden rounded-2xl border border-border bg-popover text-foreground shadow-2xl"
          >
            {/* Header + Live Target Preview */}
            <div className="flex items-start justify-between gap-3 border-b border-border px-5 py-4">
              <div className="min-w-0">
                <h2 className="text-ui-lg font-semibold text-foreground">
                  {sshModalMode === 'runner_only'
                    ? formatMsg(locale, 'runners.runnerSettingsTitle')
                    : form.id
                      ? formatMsg(locale, 'runners.editSshConnection')
                      : formatMsg(locale, 'runners.newSshConnection')}
                </h2>
                <div className="mt-0.5 truncate font-mono text-ui-xs text-foreground-subtlest">
                  {sshModalMode === 'runner_only' ? editingRunner?.name || editingRunner?.id : livePreview}
                </div>
              </div>
              <button
                type="button"
                disabled={saving}
                onClick={() => setModalOpen(false)}
                className="flex size-7 items-center justify-center rounded-lg text-foreground-subtlest hover:bg-hover hover:text-foreground disabled:opacity-50"
              >
                <X className="size-4" />
              </button>
            </div>

            <div className="max-h-[70vh] space-y-4 overflow-y-auto px-5 py-4">
              {sshModalMode === 'ssh' && (
                <>
              {/* Top row: Import from ~/.ssh/config (Nex pattern) */}
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <span className="inline-flex items-center gap-1.5 rounded-lg border border-brand-blue/30 bg-brand-blue/10 px-2.5 py-1 text-ui-xs font-medium text-brand-blue">
                    <Server className="size-3.5" />
                    SSH
                  </span>
                  {form.ssh_alias && (
                    <span className="inline-flex items-center gap-1 rounded-lg border border-brand-blue/25 bg-brand-blue/8 px-2 py-1 font-mono text-ui-xs text-brand-blue">
                      <Link2 className="size-3" />
                      <span>
                        {formatMsg(locale, 'runners.linked', { ssh_alias: form.ssh_alias })}
                      </span>
                      <button
                        type="button"
                        onClick={() => setForm((p) => ({ ...p, ssh_alias: '' }))}
                        className="ml-0.5 rounded hover:bg-brand-blue/20"
                      >
                        <X className="size-3" />
                      </button>
                    </span>
                  )}
                </div>

                <div className="relative">
                  <button
                    type="button"
                    data-testid="ssh-import-config-btn"
                    onClick={() => {
                      setConfigMenuOpen((v) => !v);
                      if (configHosts.length === 0) void loadSSHConfigHosts();
                    }}
                    className="inline-flex h-7 items-center gap-1 rounded-lg border border-border bg-surface px-2.5 text-ui-xs font-medium text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
                  >
                    <FileCode2 className="size-3.5" />
                    <span>{formatMsg(locale, 'runners.importFromSshConfig')}</span>
                    <ChevronDown className="size-3" />
                  </button>

                  {configMenuOpen && (
                    <div
                      data-testid="ssh-config-dropdown"
                      className="absolute right-0 top-8 z-50 max-h-56 w-64 overflow-y-auto rounded-xl border border-border bg-popover p-1 shadow-xl"
                    >
                      {configLoading ? (
                        <div className="flex items-center gap-2 px-3 py-2 text-ui-xs text-foreground-subtlest">
                          <LoaderCircle className="size-3.5 animate-spin" />
                          <span>{formatMsg(locale, 'runners.readingSshConfig')}</span>
                        </div>
                      ) : configHosts.length === 0 ? (
                        <div className="px-3 py-2 text-ui-xs text-foreground-subtlest">
                          {formatMsg(locale, 'runners.noConcreteHostEntriesFound')}
                        </div>
                      ) : (
                        configHosts.map((h) => (
                          <button
                            key={h.alias}
                            type="button"
                            data-testid={`ssh-config-host-${h.alias}`}
                            onClick={() => applyConfigHost(h)}
                            className="flex w-full flex-col rounded-lg px-2.5 py-1.5 text-left transition-colors hover:bg-menu-hover"
                          >
                            <span className="text-ui-sm font-medium text-foreground">{h.alias}</span>
                            <span className="truncate font-mono text-[11px] text-foreground-subtlest">
                              {h.user ? `${h.user}@` : ''}
                              {h.hostname}:{h.port}
                            </span>
                          </button>
                        ))
                      )}
                    </div>
                  )}
                </div>
              </div>

              {(formError || deployLog) && (
                <div
                  data-testid="ssh-modal-error"
                  className="space-y-2 rounded-lg border border-destructive/30 bg-destructive-surface px-3 py-2 text-ui-xs text-destructive-surface-fg"
                >
                  {formError && <div className="font-medium break-words">{formError}</div>}
                  {deployLog && (
                    <pre className="max-h-40 overflow-auto rounded border border-destructive/20 bg-background/60 p-2 font-mono text-[11px] leading-relaxed text-foreground-subtle whitespace-pre-wrap">
                      {deployLog}
                    </pre>
                  )}
                </div>
              )}

              {/* Host + Port side-by-side (Nex RDUX-27 layout) */}
              <div className="grid grid-cols-[minmax(0,1fr)_6rem] gap-3">
                <label className="block space-y-1">
                  <span className="text-ui-sm text-foreground-subtle">{formatMsg(locale, 'runners.host')}</span>
                  <input
                    autoFocus
                    data-testid="ssh-host-input"
                    value={form.host}
                    onPaste={handleHostPaste}
                    onChange={(e) => setForm((p) => ({ ...p, host: e.target.value, ssh_alias: '' }))}
                    placeholder={formatMsg(locale, 'runners.192168110Or')}
                    className={settingsMonoInputClass}
                  />
                  {pasteNotice && <p className="text-ui-xs text-success">{pasteNotice}</p>}
                </label>
                <label className="block space-y-1">
                  <span className="text-ui-sm text-foreground-subtle">{formatMsg(locale, 'runners.port')}</span>
                  <input
                    data-testid="ssh-port-input"
                    value={form.port}
                    onChange={(e) => setForm((p) => ({ ...p, port: e.target.value }))}
                    className={settingsMonoInputClass}
                  />
                </label>
              </div>

              {/* Name + Username */}
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <label className="block space-y-1">
                  <span className="text-ui-sm text-foreground-subtle">{formatMsg(locale, 'runners.username')}</span>
                  <input
                    data-testid="ssh-username-input"
                    value={form.username}
                    onChange={(e) => setForm((p) => ({ ...p, username: e.target.value }))}
                    placeholder="root"
                    className={settingsMonoInputClass}
                  />
                </label>
                <label className="block space-y-1">
                  <span className="text-ui-sm text-foreground-subtle">{formatMsg(locale, 'runners.displayName')}</span>
                  <input
                    data-testid="ssh-name-input"
                    value={form.name}
                    onChange={(e) => setForm((p) => ({ ...p, name: e.target.value }))}
                    placeholder={formatMsg(locale, 'runners.eGBuildServer')}
                    className={settingsInputClass}
                  />
                </label>
              </div>

              {/* Auth method segmented control */}
              <div className="space-y-2">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-ui-sm text-foreground-subtle">{formatMsg(locale, 'runners.authentication')}</span>
                  <div className="inline-flex rounded-lg border border-border bg-surface p-0.5 text-ui-xs">
                    {(
                      [
                        { id: 'key', labelKey: 'runners.auth.key' },
                        { id: 'agent', labelKey: 'runners.auth.agent' },
                        { id: 'password', labelKey: 'runners.auth.password' },
                      ] as const
                    ).map((opt) => (
                      <button
                        key={opt.id}
                        type="button"
                        onClick={() => setForm((p) => ({ ...p, auth_method: opt.id }))}
                        className={`rounded-md px-2.5 py-1 font-medium transition-colors ${
                          form.auth_method === opt.id
                            ? 'bg-popover text-foreground shadow-xs'
                            : 'text-foreground-subtle hover:text-foreground'
                        }`}
                      >
                        {formatMsg(locale, opt.labelKey)}
                      </button>
                    ))}
                  </div>
                </div>

                {form.auth_method === 'key' && (
                  <div className="relative">
                    <KeyRound className="pointer-events-none absolute left-3 top-1/2 size-3.5 -translate-y-1/2 text-foreground-subtlest" />
                    <input
                      value={form.key_path}
                      onChange={(e) => setForm((p) => ({ ...p, key_path: e.target.value }))}
                      placeholder="~/.ssh/id_ed25519"
                      className={`${settingsMonoInputClass} pl-8`}
                    />
                  </div>
                )}

                {form.auth_method === 'password' && (
                  <div className="relative">
                    <input
                      type={showPwd ? 'text' : 'password'}
                      value={form.password}
                      onChange={(e) => setForm((p) => ({ ...p, password: e.target.value }))}
                      placeholder={
                        form.has_password
                          ? formatMsg(locale, 'runners.leaveBlankToKeepSaved')
                          : formatMsg(locale, 'runners.enterSshPassword')
                      }
                      className={`${settingsInputClass} pr-9`}
                    />
                    <button
                      type="button"
                      onClick={() => setShowPwd((v) => !v)}
                      className="absolute right-2 top-1/2 flex size-6 -translate-y-1/2 items-center justify-center rounded text-foreground-subtlest hover:text-foreground"
                    >
                      {showPwd ? <EyeOff className="size-3.5" /> : <Eye className="size-3.5" />}
                    </button>
                  </div>
                )}
              </div>

              {/* Deployment Mode: SCP Upload vs Remote Install */}
              <div className="space-y-2.5 rounded-xl border border-border bg-surface/50 p-3.5">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-ui-sm font-medium text-foreground">
                    {formatMsg(locale, 'runners.runnerDeploymentMode')}
                  </span>
                  <div className="inline-flex rounded-lg border border-border bg-card p-0.5 text-ui-xs">
                    {(
                      [
                        { id: 'scp', labelKey: 'runners.deployMode.scp' },
                        { id: 'remote_install', labelKey: 'runners.deployMode.remoteInstall' },
                      ] as const
                    ).map((m) => (
                      <button
                        key={m.id}
                        type="button"
                        data-testid={`ssh-mode-${m.id}`}
                        onClick={() => setForm((p) => ({ ...p, install_mode: m.id }))}
                        className={`rounded-md px-2.5 py-1 font-medium transition-colors ${
                          form.install_mode === m.id
                            ? 'bg-selected text-foreground shadow-xs'
                            : 'text-foreground-subtle hover:text-foreground'
                        }`}
                      >
                        {formatMsg(locale, m.labelKey)}
                      </button>
                    ))}
                  </div>
                </div>

                <p className="text-ui-xs leading-relaxed text-foreground-subtle">
                  {formatMsg(
                    locale,
                    form.install_mode === 'scp' ? 'runners.probesRemoteOsArchAuto' : 'runners.runsCurlWgetOnThe',
                  )}
                </p>

                <div className="flex items-center justify-between gap-3 border-t border-border/70 pt-2.5">
                  <div className="min-w-0">
                    <div className="text-ui-xs font-medium text-foreground">
                      {formatMsg(locale, 'runners.autoUpdateLabel')}
                    </div>
                    <p className="mt-0.5 text-[11px] leading-relaxed text-foreground-subtlest">
                      {formatMsg(locale, 'runners.autoUpdateDesc')}
                    </p>
                  </div>
                  <input
                    type="checkbox"
                    data-testid="modal-runner-auto-update-toggle"
                    checked={autoUpdateDraft}
                    onChange={(e) => setAutoUpdateDraft(e.target.checked)}
                    className="size-4 shrink-0 accent-brand-blue"
                  />
                </div>
                <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border/70 pt-2.5">
                  <span className="text-ui-xs font-medium text-foreground">
                    {formatMsg(locale, 'runners.badgeColorLabel')}
                  </span>
                  <div data-testid="modal-runner-color-picker" className="flex flex-wrap items-center gap-1.5">
                    <button
                      type="button"
                      data-testid="modal-runner-color-auto"
                      onClick={() => setColorDraft('')}
                      className={`rounded-md px-2 py-0.5 text-[11px] transition-colors ${
                        colorDraft === ''
                          ? 'bg-foreground font-medium text-background'
                          : 'border border-border bg-card text-foreground-subtle hover:bg-hover hover:text-foreground'
                      }`}
                    >
                      {formatMsg(locale, 'runners.badgeColorAuto')}
                    </button>
                    {RUNNER_TINT_PALETTE.map((t) => (
                      <button
                        key={t.key}
                        type="button"
                        data-testid={`modal-runner-color-${t.key}`}
                        title={t.key}
                        onClick={() => setColorDraft(t.key)}
                        className={`flex size-5 items-center justify-center rounded-full border transition-transform ${
                          colorDraft === t.key
                            ? 'scale-110 border-foreground ring-2 ring-foreground/20'
                            : 'border-border hover:scale-105'
                        }`}
                      >
                        <span className={`size-3.5 rounded-full ${t.swatch}`} />
                      </button>
                    ))}
                  </div>
                </div>
                {editingRunner && (
                  <div className="space-y-2.5 border-t border-border/70 pt-2.5">
                    <label className="block space-y-1">
                      <span className="text-ui-xs font-medium text-foreground">
                        {formatMsg(locale, 'runners.delegation.descriptionLabel')}
                      </span>
                      <input
                        data-testid="modal-runner-description-input"
                        value={descriptionDraft}
                        onChange={(e) => setDescriptionDraft(e.target.value)}
                        placeholder={formatMsg(locale, 'runners.delegation.descriptionPlaceholder')}
                        className={settingsInputClass}
                      />
                    </label>
                    <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                      <label className="block space-y-1">
                        <span className="text-ui-xs font-medium text-foreground">
                          {formatMsg(locale, 'runners.delegation.tagsLabel')}
                        </span>
                        <input
                          data-testid="modal-runner-tags-input"
                          value={tagsDraft}
                          onChange={(e) => setTagsDraft(e.target.value)}
                          placeholder={formatMsg(locale, 'runners.delegation.tagsPlaceholder')}
                          className={settingsMonoInputClass}
                        />
                      </label>
                      <label className="block space-y-1">
                        <span className="text-ui-xs font-medium text-foreground">
                          {formatMsg(locale, 'runners.delegation.policyLabel')}
                        </span>
                        <select
                          data-testid="modal-runner-delegation-policy-select"
                          value={delegationPolicyDraft}
                          onChange={(e) => setDelegationPolicyDraft(e.target.value as 'allow' | 'read_only' | 'deny')}
                          className={settingsSelectClass}
                        >
                          <option value="allow">{formatMsg(locale, 'runners.delegation.policyAllow')}</option>
                          <option value="read_only">{formatMsg(locale, 'runners.delegation.policyReadOnly')}</option>
                          <option value="deny">{formatMsg(locale, 'runners.delegation.policyDeny')}</option>
                        </select>
                      </label>
                    </div>
                    {editingRunner.status === 'online' && (
                      <div className="flex items-center justify-end pt-1">
                        <button
                          type="button"
                          data-testid="modal-runner-clear-teamwork-cache-btn"
                          disabled={Boolean(clearingCacheById[editingRunner.id])}
                          onClick={() => void clearRunnerTeamworkCache(editingRunner)}
                          className="inline-flex h-7 items-center gap-1.5 rounded-md border border-border bg-card px-2.5 text-ui-xs font-medium text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground disabled:opacity-50"
                        >
                          {clearingCacheById[editingRunner.id] ? (
                            <LoaderCircle className="size-3 animate-spin" />
                          ) : (
                            <Trash2 className="size-3" />
                          )}
                          <span>{formatMsg(locale, 'runners.clearTeamworkCache')}</span>
                        </button>
                      </div>
                    )}
                  </div>
                )}
              </div>

              {/* Collapsible Advanced Options */}
              <div>
                <button
                  type="button"
                  data-testid="ssh-advanced-toggle"
                  onClick={() => setAdvancedOpen((v) => !v)}
                  className="inline-flex items-center gap-1 text-ui-xs font-medium text-foreground-subtle transition-colors hover:text-foreground"
                >
                  {advancedOpen ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
                  <span>{formatMsg(locale, 'runners.advancedOptions')}</span>
                </button>
                {advancedOpen && (
                  <div className="mt-2.5 grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <label className="block space-y-1">
                      <span className="text-ui-xs text-foreground-subtle">
                        {formatMsg(locale, 'runners.defaultRemoteWorkspace')}
                      </span>
                      <input
                        data-testid="ssh-workspace-input"
                        value={form.workspace_path}
                        onChange={(e) => setForm((p) => ({ ...p, workspace_path: e.target.value }))}
                        placeholder="$HOME/NexWorkspace"
                        className={settingsMonoInputClass}
                      />
                      <span className="block text-[11px] text-foreground-subtlest">
                        {formatMsg(locale, 'runners.defaultWorkspaceHint')}
                      </span>
                    </label>
                    <label className="block space-y-1">
                      <span className="text-ui-xs text-foreground-subtle">
                        {formatMsg(locale, 'runners.remoteInstallDirectory')}
                      </span>
                      <input
                        value={form.install_dir}
                        onChange={(e) => setForm((p) => ({ ...p, install_dir: e.target.value }))}
                        placeholder="~/.nex-runner"
                        className={settingsMonoInputClass}
                      />
                    </label>
                    <label className="block space-y-1 sm:col-span-2">
                      <span className="text-ui-xs text-foreground-subtle">
                        {formatMsg(locale, 'runners.connectionModeLabel')}
                      </span>
                      <select
                        data-testid="ssh-target-connection-mode-select"
                        value={form.connection_mode}
                        onChange={(e) => {
                          const mode = e.target.value as SSHConnectionMode;
                          setForm((p) => ({
                            ...p,
                            connection_mode: mode,
                            use_relay: mode === 'relay',
                            relay_url: mode === 'relay' ? p.relay_url : '',
                          }));
                        }}
                        className={settingsSelectClass}
                      >
                        <option value="runner_to_server">{formatMsg(locale, 'runners.connectionModeRunnerToServer')}</option>
                        <option value="relay">{formatMsg(locale, 'runners.connectionModeRelay')}</option>
                        <option value="server_to_runner">{formatMsg(locale, 'runners.connectionModeServerToRunner')}</option>
                      </select>
                    </label>
                    {form.connection_mode === 'runner_to_server' && (
                      <label className="block space-y-1 sm:col-span-2">
                        <span className="text-ui-xs text-foreground-subtle">
                          {formatMsg(locale, 'runners.serverWebsocketUrlOverride')}
                        </span>
                        <input
                          value={form.server_ws_url}
                          onChange={(e) => setForm((p) => ({ ...p, server_ws_url: e.target.value }))}
                          placeholder={`${wsProto}://${wsHost}/ws/runner`}
                          className={settingsMonoInputClass}
                        />
                      </label>
                    )}
                    {form.connection_mode === 'relay' && (
                      <label className="block space-y-1 sm:col-span-2">
                        <span className="text-ui-xs text-foreground-subtle">
                          {formatMsg(locale, 'runners.relayServerLabel')}
                        </span>
                        <select
                          data-testid="ssh-target-relay-select"
                          value={form.relay_url || '__primary__'}
                          onChange={(e) => {
                            const val = e.target.value;
                            setForm((p) => ({
                              ...p,
                              use_relay: true,
                              relay_url: val === '__primary__' ? '' : val,
                            }));
                          }}
                          className={settingsSelectClass}
                        >
                          {configuredRelays.map((r) => (
                            <option key={r.url} value={r.url}>
                              {r.name ? `${r.name} (${r.url})` : r.url}
                            </option>
                          ))}
                          {configuredRelays.length === 0 && (
                            <option value="__primary__">{formatMsg(locale, 'runners.useRelayTunnel')}</option>
                          )}
                        </select>
                      </label>
                    )}
                    {form.connection_mode === 'server_to_runner' && (
                      <>
                        <div className="rounded-lg border border-indigo-500/25 bg-indigo-500/5 px-3 py-2 text-ui-xs leading-relaxed text-foreground-subtle sm:col-span-2">
                          {formatMsg(locale, 'runners.connectionModeServerToRunnerHint')}
                        </div>
                        <label className="block space-y-1">
                          <span className="text-ui-xs text-foreground-subtle">
                            {formatMsg(locale, 'runners.runnerListenPortLabel')}
                          </span>
                          <input
                            data-testid="ssh-target-listen-port-input"
                            type="number"
                            min={1}
                            max={65535}
                            value={form.runner_listen_port}
                            onChange={(e) => setForm((p) => ({ ...p, runner_listen_port: e.target.value }))}
                            placeholder="18090"
                            className={settingsMonoInputClass}
                          />
                        </label>
                        <label className="block space-y-1">
                          <span className="text-ui-xs text-foreground-subtle">
                            {formatMsg(locale, 'runners.dialHostOverrideLabel')}
                          </span>
                          <input
                            data-testid="ssh-target-dial-host-input"
                            value={form.dial_host_override}
                            onChange={(e) => setForm((p) => ({ ...p, dial_host_override: e.target.value }))}
                            placeholder={formatMsg(locale, 'runners.dialHostOverridePlaceholder')}
                            className={settingsMonoInputClass}
                          />
                        </label>
                      </>
                    )}
                  </div>
                )}
              </div>
                </>
              )}

              {sshModalMode === 'runner_only' && (
                <>
                  {formError && (
                    <div
                      data-testid="ssh-modal-error"
                      className="rounded-lg border border-destructive/30 bg-destructive-surface px-3 py-2 text-ui-xs text-destructive-surface-fg"
                    >
                      <div className="font-medium break-words">{formError}</div>
                    </div>
                  )}
                  <div className="flex items-center justify-between gap-3 rounded-xl border border-border bg-surface/50 p-3.5">
                    <div className="min-w-0">
                      <div className="text-ui-sm font-medium text-foreground">
                        {formatMsg(locale, 'runners.autoUpdateLabel')}
                      </div>
                      <p className="mt-0.5 text-ui-xs leading-relaxed text-foreground-subtlest">
                        {formatMsg(locale, 'runners.autoUpdateDesc')}
                      </p>
                    </div>
                    <input
                      type="checkbox"
                      data-testid="modal-runner-auto-update-toggle"
                      checked={autoUpdateDraft}
                      onChange={(e) => setAutoUpdateDraft(e.target.checked)}
                      className="size-4 shrink-0 accent-brand-blue"
                    />
                  </div>
                  <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-border bg-surface/50 p-3.5">
                    <span className="text-ui-sm font-medium text-foreground">
                      {formatMsg(locale, 'runners.badgeColorLabel')}
                    </span>
                    <div data-testid="modal-runner-color-picker" className="flex flex-wrap items-center gap-1.5">
                      <button
                        type="button"
                        data-testid="modal-runner-color-auto"
                        onClick={() => setColorDraft('')}
                        className={`rounded-md px-2 py-1 text-ui-xs transition-colors ${
                          colorDraft === ''
                            ? 'bg-foreground font-medium text-background'
                            : 'border border-border bg-card text-foreground-subtle hover:bg-hover hover:text-foreground'
                        }`}
                      >
                        {formatMsg(locale, 'runners.badgeColorAuto')}
                      </button>
                      {RUNNER_TINT_PALETTE.map((t) => (
                        <button
                          key={t.key}
                          type="button"
                          data-testid={`modal-runner-color-${t.key}`}
                          title={t.key}
                          onClick={() => setColorDraft(t.key)}
                          className={`flex size-6 items-center justify-center rounded-full border transition-transform ${
                            colorDraft === t.key
                              ? 'scale-110 border-foreground ring-2 ring-foreground/20'
                              : 'border-border hover:scale-105'
                          }`}
                        >
                          <span className={`size-4 rounded-full ${t.swatch}`} />
                        </button>
                      ))}
                    </div>
                  </div>
                  <div className="space-y-3 rounded-xl border border-border bg-surface/50 p-3.5">
                    <label className="block space-y-1">
                      <span className="text-ui-sm font-medium text-foreground">
                        {formatMsg(locale, 'runners.delegation.descriptionLabel')}
                      </span>
                      <input
                        data-testid="modal-runner-description-input"
                        value={descriptionDraft}
                        onChange={(e) => setDescriptionDraft(e.target.value)}
                        placeholder={formatMsg(locale, 'runners.delegation.descriptionPlaceholder')}
                        className={settingsInputClass}
                      />
                    </label>
                    <label className="block space-y-1">
                      <span className="text-ui-sm font-medium text-foreground">
                        {formatMsg(locale, 'runners.delegation.tagsLabel')}
                      </span>
                      <input
                        data-testid="modal-runner-tags-input"
                        value={tagsDraft}
                        onChange={(e) => setTagsDraft(e.target.value)}
                        placeholder={formatMsg(locale, 'runners.delegation.tagsPlaceholder')}
                        className={settingsMonoInputClass}
                      />
                    </label>
                    <label className="block space-y-1">
                      <span className="text-ui-sm font-medium text-foreground">
                        {formatMsg(locale, 'runners.delegation.policyLabel')}
                      </span>
                      <select
                        data-testid="modal-runner-delegation-policy-select"
                        value={delegationPolicyDraft}
                        onChange={(e) => setDelegationPolicyDraft(e.target.value as 'allow' | 'read_only' | 'deny')}
                        className={settingsSelectClass}
                      >
                        <option value="allow">{formatMsg(locale, 'runners.delegation.policyAllow')}</option>
                        <option value="read_only">{formatMsg(locale, 'runners.delegation.policyReadOnly')}</option>
                        <option value="deny">{formatMsg(locale, 'runners.delegation.policyDeny')}</option>
                      </select>
                    </label>
                    {editingRunner?.status === 'online' && (
                      <div className="flex items-center justify-end border-t border-border/60 pt-2">
                        <button
                          type="button"
                          data-testid="modal-runner-clear-teamwork-cache-btn"
                          disabled={Boolean(clearingCacheById[editingRunner.id])}
                          onClick={() => void clearRunnerTeamworkCache(editingRunner)}
                          className="inline-flex h-7 items-center gap-1.5 rounded-md border border-border bg-card px-2.5 text-ui-xs font-medium text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground disabled:opacity-50"
                        >
                          {clearingCacheById[editingRunner.id] ? (
                            <LoaderCircle className="size-3 animate-spin" />
                          ) : (
                            <Trash2 className="size-3" />
                          )}
                          <span>{formatMsg(locale, 'runners.clearTeamworkCache')}</span>
                        </button>
                      </div>
                    )}
                  </div>
                </>
              )}
            </div>

            {/* Footer */}
            <div className="flex items-center justify-end gap-2 border-t border-border bg-surface/40 px-5 py-3.5">
              <button
                type="button"
                disabled={saving}
                onClick={() => setModalOpen(false)}
                className="h-8 rounded-lg border border-border bg-card px-3 text-ui-sm text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground disabled:opacity-50"
              >
                {formatMsg(locale, 'common.cancel')}
              </button>
              {sshModalMode === 'runner_only' ? (
                <button
                  type="submit"
                  data-testid="runner-settings-save-btn"
                  disabled={saving}
                  className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-foreground px-3.5 text-ui-sm font-medium text-background transition-opacity hover:opacity-90 disabled:opacity-50"
                >
                  {saving && <LoaderCircle className="size-3.5 animate-spin" />}
                  <span>{formatMsg(locale, 'common.save2')}</span>
                </button>
              ) : (
                <>
                  {form.id && (
                    <button
                      type="submit"
                      data-testid="ssh-save-btn"
                      disabled={saving}
                      className="h-8 rounded-lg border border-border bg-card px-3 text-ui-sm font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
                    >
                      {formatMsg(locale, 'common.save2')}
                    </button>
                  )}
                  <button
                    type="button"
                    data-testid="ssh-save-deploy-btn"
                    disabled={saving}
                    onClick={(e) => void submitForm(e, true)}
                    className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-foreground px-3.5 text-ui-sm font-medium text-background transition-opacity hover:opacity-90 disabled:opacity-50"
                  >
                    {saving && <LoaderCircle className="size-3.5 animate-spin" />}
                    <span>
                      {saving
                        ? formatMsg(locale, 'runners.connectingAndDeploying')
                        : form.id
                          ? formatMsg(locale, 'runners.saveDeploy')
                          : formatMsg(locale, 'runners.connectAndJoin')}
                    </span>
                  </button>
                </>
              )}
            </div>
          </form>
        </div>
      )}

      {pendingRestartRunner && (
        <div
          data-testid="confirm-restart-runner-modal"
          onMouseDown={(e) => {
            if (e.target === e.currentTarget) setPendingRestartRunner(null);
          }}
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/45 p-4 backdrop-blur-[2px]"
        >
          <div className="w-full max-w-sm rounded-2xl border border-border bg-popover p-5 text-foreground shadow-2xl">
            <h3 className="text-ui-lg font-semibold text-foreground">
              {formatMsg(locale, 'runners.confirmRestartTitle')}
            </h3>
            <p className="mt-2 text-ui-sm leading-relaxed text-foreground-subtle">
              {formatMsg(locale, 'runners.confirmRestartDesc', { name: pendingRestartRunner.name })}
            </p>
            <div className="mt-5 flex items-center justify-end gap-2">
              <button
                type="button"
                onClick={() => setPendingRestartRunner(null)}
                className="h-8 rounded-lg border border-border bg-card px-3 text-ui-sm text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
              >
                {formatMsg(locale, 'common.cancel')}
              </button>
              <button
                type="button"
                data-testid="confirm-restart-runner-btn"
                onClick={() => {
                  const target = pendingRestartRunner;
                  setPendingRestartRunner(null);
                  if (target) void restartRunner(target);
                }}
                className="h-8 rounded-lg bg-destructive px-3.5 text-ui-sm font-medium text-white transition-opacity hover:opacity-90"
              >
                {formatMsg(locale, 'runners.restartRunner')}
              </button>
            </div>
          </div>
        </div>
      )}

      {pendingDeleteRunner && (
        <div
          data-testid="confirm-delete-runner-modal"
          onMouseDown={(e) => {
            if (e.target === e.currentTarget) setPendingDeleteRunner(null);
          }}
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/45 p-4 backdrop-blur-[2px]"
        >
          <div className="w-full max-w-sm rounded-2xl border border-border bg-popover p-5 text-foreground shadow-2xl">
            <h3 className="text-ui-lg font-semibold text-foreground">
              {formatMsg(locale, 'runners.confirmRemoveTitle')}
            </h3>
            <p className="mt-2 text-ui-sm leading-relaxed text-foreground-subtle">
              {formatMsg(locale, 'runners.confirmRemoveDesc', { name: pendingDeleteRunner.name })}
            </p>
            <div className="mt-5 flex items-center justify-end gap-2">
              <button
                type="button"
                onClick={() => setPendingDeleteRunner(null)}
                className="h-8 rounded-lg border border-border bg-card px-3 text-ui-sm text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
              >
                {formatMsg(locale, 'common.cancel')}
              </button>
              <button
                type="button"
                data-testid="confirm-delete-runner-btn"
                onClick={() => {
                  const target = pendingDeleteRunner;
                  setPendingDeleteRunner(null);
                  if (target) void removeRunner(target);
                }}
                className="h-8 rounded-lg bg-destructive px-3.5 text-ui-sm font-medium text-white transition-opacity hover:opacity-90"
              >
                {formatMsg(locale, 'runners.removeRunner')}
              </button>
            </div>
          </div>
        </div>
      )}

      {fdaRunner && (() => {
        const displayPath = fdaRunner.app_path || '~/.nex-runner/NexRunner.app';
        const appName = displayPath.split('/').filter(Boolean).pop() || 'NexRunner.app';
        const granted = fdaRunner.full_disk_access === true;
        return (
          <div
            data-testid="runner-fda-modal"
            onMouseDown={(e) => {
              if (e.target === e.currentTarget) setFdaRunnerId(null);
            }}
            className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4 backdrop-blur-[2px]"
          >
            <div className="flex w-full max-w-lg flex-col overflow-hidden rounded-2xl border border-border bg-popover text-foreground shadow-2xl">
              {/* Header */}
              <div className="flex items-start justify-between gap-3 border-b border-border px-5 py-4">
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <HardDrive className="size-4 shrink-0 text-amber-500" />
                    <h3 className="text-ui-lg font-semibold text-foreground">
                      {formatMsg(locale, 'runners.fdaModalTitle')}
                    </h3>
                  </div>
                  <p className="mt-1 text-ui-xs leading-relaxed text-foreground-subtle">
                    {formatMsg(locale, 'runners.fdaModalSubtitle', { name: fdaRunner.name })}
                  </p>
                </div>
                <button
                  type="button"
                  onClick={() => setFdaRunnerId(null)}
                  className="flex size-7 shrink-0 items-center justify-center rounded-lg text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
                >
                  <X className="size-4" />
                </button>
              </div>

              {/* Body */}
              <div className="space-y-4 px-5 py-4">
                {/* Live status bar */}
                <div
                  data-testid="fda-status-pill"
                  className={`flex items-center justify-between gap-2 rounded-xl border px-3 py-2 text-ui-xs font-medium ${
                    granted
                      ? 'border-success/30 bg-success-surface text-success-surface-fg'
                      : 'border-amber-500/35 bg-amber-500/10 text-amber-700 dark:text-amber-300'
                  }`}
                >
                  <span className="inline-flex items-center gap-1.5">
                    {granted ? <ShieldCheck className="size-3.5" /> : <AlertTriangle className="size-3.5" />}
                    <span>
                      {granted
                        ? formatMsg(locale, 'runners.fdaStatusGranted')
                        : formatMsg(locale, 'runners.fdaStatusMissing')}
                    </span>
                  </span>
                  <button
                    type="button"
                    data-testid="fda-recheck-btn"
                    disabled={fdaBusyAction !== null}
                    onClick={() => void triggerRunnerPermission(fdaRunner, 'check')}
                    className="inline-flex h-6 items-center gap-1 rounded-md border border-current/25 bg-card/80 px-2 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
                  >
                    {fdaBusyAction === 'check' ? (
                      <LoaderCircle className="size-3 animate-spin" />
                    ) : (
                      <RefreshCw className="size-3" />
                    )}
                    <span>{formatMsg(locale, 'runners.fdaRecheckBtn')}</span>
                  </button>
                </div>

                {/* Visual drag-to-grant illustration */}
                <div className="grid grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)] items-center gap-2 rounded-xl border border-dashed border-border bg-surface/60 p-3.5">
                  <div className="flex flex-col items-center gap-1.5 rounded-lg border border-border bg-card px-2.5 py-3 text-center shadow-sm">
                    <FolderOpen className="size-5 text-brand-blue" />
                    <span className="text-[11px] text-foreground-subtlest">
                      {formatMsg(locale, 'runners.fdaDragVisualApp')}
                    </span>
                    <span className="max-w-full truncate rounded bg-surface px-1.5 py-0.5 font-mono text-[11px] font-medium text-foreground">
                      {appName}
                    </span>
                  </div>
                  <div className="flex flex-col items-center gap-1 px-1 text-foreground-subtlest">
                    <ArrowRight className="size-4 animate-pulse text-brand-blue" />
                    <span className="whitespace-nowrap text-[10px] font-medium text-brand-blue">
                      {formatMsg(locale, 'runners.fdaDragVisualArrow')}
                    </span>
                  </div>
                  <div className="flex flex-col items-center gap-1.5 rounded-lg border border-border bg-card px-2.5 py-3 text-center shadow-sm">
                    <ShieldCheck className="size-5 text-success" />
                    <span className="text-[11px] font-medium leading-tight text-foreground">
                      {formatMsg(locale, 'runners.fdaDragVisualSettings')}
                    </span>
                  </div>
                </div>

                {/* Numbered steps */}
                <ol className="space-y-2 text-ui-xs leading-relaxed text-foreground-subtle">
                  <li className="flex gap-2">
                    <span className="flex size-4 shrink-0 items-center justify-center rounded-full bg-surface font-mono text-[10px] font-semibold text-foreground">
                      1
                    </span>
                    <span>{formatMsg(locale, 'runners.fdaStep1')}</span>
                  </li>
                  <li className="flex gap-2">
                    <span className="flex size-4 shrink-0 items-center justify-center rounded-full bg-surface font-mono text-[10px] font-semibold text-foreground">
                      2
                    </span>
                    <span>{formatMsg(locale, 'runners.fdaStep2', { appName })}</span>
                  </li>
                  <li className="flex gap-2">
                    <span className="flex size-4 shrink-0 items-center justify-center rounded-full bg-surface font-mono text-[10px] font-semibold text-foreground">
                      3
                    </span>
                    <span>{formatMsg(locale, 'runners.fdaStep3')}</span>
                  </li>
                </ol>

                {/* Copyable app bundle path */}
                <div className="space-y-1">
                  <div className="text-[11px] font-medium text-foreground-subtle">
                    {formatMsg(locale, 'runners.fdaAppPathLabel')}
                  </div>
                  <div className="flex items-center gap-2 rounded-lg border border-border bg-surface px-2.5 py-1.5">
                    <code className="min-w-0 flex-1 truncate font-mono text-[11px] text-foreground">
                      {displayPath}
                    </code>
                    <button
                      type="button"
                      onClick={() => {
                        void navigator.clipboard?.writeText(displayPath);
                        onFlash(formatMsg(locale, 'common.copied'));
                      }}
                      className="inline-flex h-6 shrink-0 items-center gap-1 rounded border border-border bg-card px-2 text-[11px] text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
                    >
                      <Copy className="size-3" />
                      <span>{formatMsg(locale, 'common.copy')}</span>
                    </button>
                  </div>
                </div>

                <p className="text-[11px] leading-relaxed text-foreground-subtlest">
                  {formatMsg(locale, 'runners.fdaSignNote')}
                </p>
              </div>

              {/* Footer */}
              <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border bg-surface/40 px-5 py-3.5">
                <div className="flex items-center gap-1.5">
                  <button
                    type="button"
                    disabled={fdaBusyAction !== null}
                    onClick={() => void triggerRunnerPermission(fdaRunner, 'open_settings')}
                    className="inline-flex h-8 items-center gap-1 rounded-lg border border-border bg-card px-2.5 text-ui-xs text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground disabled:opacity-50"
                  >
                    <ExternalLink className="size-3" />
                    <span>{formatMsg(locale, 'runners.fdaOpenSettingsBtn')}</span>
                  </button>
                  <button
                    type="button"
                    disabled={fdaBusyAction !== null}
                    onClick={() => void triggerRunnerPermission(fdaRunner, 'reveal_app')}
                    className="inline-flex h-8 items-center gap-1 rounded-lg border border-border bg-card px-2.5 text-ui-xs text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground disabled:opacity-50"
                  >
                    <FolderOpen className="size-3" />
                    <span>{formatMsg(locale, 'runners.fdaRevealAppBtn')}</span>
                  </button>
                </div>
                <button
                  type="button"
                  data-testid="fda-open-guide-btn"
                  disabled={fdaBusyAction !== null}
                  onClick={() => void triggerRunnerPermission(fdaRunner, 'open_guide')}
                  className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-foreground px-3.5 text-ui-xs font-medium text-background transition-opacity hover:opacity-90 disabled:opacity-50"
                >
                  {fdaBusyAction === 'open_guide' ? (
                    <LoaderCircle className="size-3.5 animate-spin" />
                  ) : (
                    <HardDrive className="size-3.5" />
                  )}
                  <span>{formatMsg(locale, 'runners.fdaOpenGuideBtn')}</span>
                </button>
              </div>
            </div>
          </div>
        );
      })()}
    </div>
  );
}
