import { Check, Copy, Wifi, X } from 'lucide-react';
import { useCallback, useEffect, useState } from 'react';
import { apiErrorCode, checkPasswordPolicy } from '../core/passwordPolicy';
import { apiFetch } from '../core/protocol';
import { useNexStore } from '../core/store';
import { formatMsg, type LocaleCode, type MessageKey } from '../i18n/messages';
import { SectionHeading, SettingsGroupCard, SettingsRow, settingsInputClass, Toggle } from './SettingsPage';

export interface LANAccessStatus {
  supported: boolean;
  enabled: boolean;
  port: number;
  listening: boolean;
  urls: string[];
  error?: string;
  password_enabled: boolean;
  password_strong: boolean;
}

export function useLANAccessStatus() {
  const [status, setStatus] = useState<LANAccessStatus | null>(null);
  const reload = useCallback(async () => {
    try {
      setStatus(await apiFetch<LANAccessStatus>('/api/v1/lan-access'));
    } catch {
      setStatus(null);
    }
  }, []);
  useEffect(() => {
    void reload();
  }, [reload]);
  return { status, setStatus, reload };
}

const LAN_ERROR_KEYS: Record<string, MessageKey> = {
  lan_password_required: 'settings.lan.errPasswordRequired',
  weak_password: 'settings.lan.errWeakPassword',
  invalid_port: 'settings.lan.errInvalidPort',
  port_unavailable: 'settings.lan.errPortUnavailable',
};

export function lanErrorMessage(locale: LocaleCode, err: unknown): string {
  const key = LAN_ERROR_KEYS[apiErrorCode(err)];
  if (key) return formatMsg(locale, key);
  return err instanceof Error ? err.message : String(err ?? '');
}

const POLICY_RULES: { id: keyof ReturnType<typeof checkPasswordPolicy>; key: MessageKey }[] = [
  { id: 'length', key: 'settings.lan.ruleLength' },
  { id: 'upper', key: 'settings.lan.ruleUpper' },
  { id: 'lower', key: 'settings.lan.ruleLower' },
  { id: 'digit', key: 'settings.lan.ruleDigit' },
  { id: 'special', key: 'settings.lan.ruleSpecial' },
];

export function PasswordPolicyChecklist({ password }: { password: string }) {
  const { locale } = useNexStore();
  const checks = checkPasswordPolicy(password);
  return (
    <ul data-testid="password-policy-checklist" className="flex flex-wrap gap-x-4 gap-y-1 text-ui-xs">
      {POLICY_RULES.map((rule) => {
        const ok = checks[rule.id];
        const Icon = ok ? Check : X;
        return (
          <li
            key={rule.id}
            data-ok={ok ? 'true' : 'false'}
            className={`inline-flex items-center gap-1 ${ok ? 'text-success' : 'text-foreground-subtle'}`}
          >
            <Icon className="size-3" />
            {formatMsg(locale, rule.key)}
          </li>
        );
      })}
    </ul>
  );
}

export function SettingsLANAccessCard({
  status,
  onStatus,
  onFlash,
}: {
  status: LANAccessStatus;
  onStatus: (next: LANAccessStatus) => void;
  onFlash: (msg: string) => void;
}) {
  const { locale } = useNexStore();
  const [port, setPort] = useState(String(status.port || ''));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    setPort(String(status.port || ''));
  }, [status.port]);

  const apply = async (enabled: boolean) => {
    setError('');
    const portNum = Number.parseInt(port, 10);
    if (!Number.isFinite(portNum) || portNum < 1024 || portNum > 65535) {
      setError(formatMsg(locale, 'settings.lan.errInvalidPort'));
      return;
    }
    setBusy(true);
    try {
      const next = await apiFetch<LANAccessStatus>('/api/v1/lan-access', {
        method: 'PUT',
        body: JSON.stringify({ enabled, port: portNum }),
      });
      onStatus(next);
      onFlash(formatMsg(locale, enabled ? 'settings.lan.enabledFlash' : 'settings.lan.disabledFlash'));
    } catch (err) {
      setError(lanErrorMessage(locale, err));
    } finally {
      setBusy(false);
    }
  };

  const copy = async (url: string) => {
    try {
      await navigator.clipboard.writeText(url);
      onFlash(formatMsg(locale, 'settings.lan.copied'));
    } catch {
      // ignore clipboard errors
    }
  };

  const portDirty = String(status.port) !== port.trim();
  const canEnable = status.password_strong;

  return (
    <>
      <SectionHeading
        title={formatMsg(locale, 'settings.lan.title')}
        description={formatMsg(locale, 'settings.lan.description')}
      />
      <SettingsGroupCard>
        <SettingsRow
          label={
            <span className="inline-flex items-center gap-2">
              <Wifi className="size-4 text-foreground-subtle" />
              {formatMsg(locale, 'settings.lan.allow')}
            </span>
          }
          description={formatMsg(locale, 'settings.lan.allowDesc')}
        >
          <Toggle
            checked={status.enabled}
            disabled={busy || (!status.enabled && !canEnable)}
            label={formatMsg(locale, 'settings.lan.allow')}
            testId="lan-access-toggle"
            onChange={(v) => void apply(v)}
          />
        </SettingsRow>
        <SettingsRow
          label={formatMsg(locale, 'settings.lan.port')}
          description={formatMsg(locale, 'settings.lan.portDesc')}
        >
          <input
            type="number"
            min={1024}
            max={65535}
            data-testid="lan-access-port"
            value={port}
            onChange={(e) => setPort(e.target.value)}
            className={`${settingsInputClass} w-28`}
          />
          {status.enabled && portDirty && (
            <button
              type="button"
              data-testid="lan-access-apply-port"
              disabled={busy}
              onClick={() => void apply(true)}
              className="h-8 rounded-lg bg-foreground px-3 text-ui-xs font-medium text-background transition-opacity hover:opacity-90 disabled:opacity-45"
            >
              {formatMsg(locale, 'settings.lan.applyPort')}
            </button>
          )}
        </SettingsRow>

        <div className="space-y-2 px-5 py-4 text-ui-sm">
          {!canEnable && (
            <p data-testid="lan-access-password-hint" className="text-warning">
              {formatMsg(
                locale,
                status.password_enabled ? 'settings.lan.needStrongPassword' : 'settings.lan.needPassword',
              )}
            </p>
          )}
          {status.listening && status.urls.length > 0 && (
            <div className="space-y-1.5" data-testid="lan-access-urls">
              <p className="text-foreground-subtle">{formatMsg(locale, 'settings.lan.reachableAt')}</p>
              {status.urls.map((u) => (
                <div key={u} className="flex items-center gap-2">
                  <code className="rounded-md bg-surface px-2 py-0.5 font-mono text-ui-xs text-foreground">{u}</code>
                  <button
                    type="button"
                    aria-label={formatMsg(locale, 'settings.lan.copy')}
                    onClick={() => void copy(u)}
                    className="inline-flex size-6 items-center justify-center rounded-md text-foreground-subtle hover:bg-hover"
                  >
                    <Copy className="size-3.5" />
                  </button>
                </div>
              ))}
            </div>
          )}
          {status.listening && status.urls.length === 0 && (
            <p className="text-foreground-subtle">{formatMsg(locale, 'settings.lan.noInterfaces', { port: status.port })}</p>
          )}
          {status.enabled && !status.listening && (
            <p className="text-destructive">
              {formatMsg(locale, 'settings.lan.notListening', { error: status.error || '-' })}
            </p>
          )}
          {error && <p data-testid="lan-access-error" className="text-destructive">{error}</p>}
          <p className="text-ui-xs text-foreground-subtle">{formatMsg(locale, 'settings.lan.securityNote')}</p>
        </div>
      </SettingsGroupCard>
    </>
  );
}
