import { Check, Copy, Lock, LogOut, Wifi, X } from 'lucide-react';
import { useCallback, useEffect, useState } from 'react';
import { apiErrorCode, checkPasswordPolicy, isStrongPassword } from '../core/passwordPolicy';
import { apiFetch } from '../core/protocol';
import { useNexStore } from '../core/store';
import type { LANAddress } from '../core/types';
import { formatMsg, type LocaleCode, type MessageKey } from '../i18n/messages';
import { SectionHeading, SettingsGroupCard, SettingsRow, settingsInputClass, Toggle } from './SettingsPage';

export interface LANAccessStatus {
  supported: boolean;
  enabled: boolean;
  port: number;
  listening: boolean;
  urls: string[];
  addresses?: LANAddress[];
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
              {(status.addresses?.length
                ? status.addresses
                : status.urls.map((u) => ({ url: u, ip: '', interface: '', private: true }))
              ).map(({ url: u, interface: ifName }) => (
                <div key={u} className="flex items-center gap-2">
                  <code className="rounded-md bg-surface px-2 py-0.5 font-mono text-ui-xs text-foreground">{u}</code>
                  {ifName && <span className="text-ui-xs text-foreground-subtlest">{ifName}</span>}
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

/** Web access password + desktop LAN access, shown at the top of Settings → Remote Access. */
export function SettingsWebAccessSection({
  onFlash,
  onLanChanged,
}: {
  onFlash: (msg: string) => void;
  onLanChanged?: () => void;
}) {
  const { locale, authEnabled, updateWebPassword, logoutWeb } = useNexStore();
  const [currentPwd, setCurrentPwd] = useState('');
  const [newPwd, setNewPwd] = useState('');
  const [confirmPwd, setConfirmPwd] = useState('');
  const [pwdError, setPwdError] = useState('');
  const [pwdBusy, setPwdBusy] = useState(false);
  const { status: lanStatus, setStatus: setLanStatus, reload: reloadLanStatus } = useLANAccessStatus();
  const lanEnabled = Boolean(lanStatus?.supported && lanStatus.enabled);

  const handleSavePassword = async () => {
    setPwdError('');
    if (newPwd.length < 4) {
      setPwdError(formatMsg(locale, 'settings.passwordMustBeAtLeast'));
      return;
    }
    if (lanEnabled && !isStrongPassword(newPwd)) {
      setPwdError(formatMsg(locale, 'settings.lan.errWeakPassword'));
      return;
    }
    if (newPwd !== confirmPwd) {
      setPwdError(formatMsg(locale, 'settings.passwordsDoNotMatch'));
      return;
    }
    setPwdBusy(true);
    const res = await updateWebPassword(currentPwd, newPwd);
    setPwdBusy(false);
    void reloadLanStatus();
    onLanChanged?.();
    if (!res.ok) {
      setPwdError(
        res.error ? lanErrorMessage(locale, new Error(res.error)) : formatMsg(locale, 'settings.failedToSavePassword'),
      );
      return;
    }
    setCurrentPwd('');
    setNewPwd('');
    setConfirmPwd('');
    onFlash(formatMsg(locale, 'settings.webAccessPasswordUpdated'));
  };

  const handleClearPassword = async () => {
    setPwdError('');
    if (!currentPwd) {
      setPwdError(formatMsg(locale, 'settings.enterCurrentPasswordToDisable'));
      return;
    }
    setPwdBusy(true);
    const res = await updateWebPassword(currentPwd, '');
    setPwdBusy(false);
    void reloadLanStatus();
    onLanChanged?.();
    if (!res.ok) {
      setPwdError(
        res.error ? lanErrorMessage(locale, new Error(res.error)) : formatMsg(locale, 'settings.failedToRemovePassword'),
      );
      return;
    }
    setCurrentPwd('');
    setNewPwd('');
    setConfirmPwd('');
    onFlash(formatMsg(locale, 'settings.webAccessPasswordDisabled'));
  };

  return (
    <>
      <SectionHeading
        title={formatMsg(locale, 'settings.webAccessPassword')}
        description={
          formatMsg(locale, 'settings.requireAPasswordWhenOpening')
        }
      />

      <SettingsGroupCard>
        <div className="flex flex-wrap items-center justify-between gap-3 px-5 py-4">
          <div className="flex items-center gap-2.5">
            <Lock className="size-4 text-foreground-subtle" />
            <span className="text-ui-base font-medium text-foreground">
              {formatMsg(locale, 'settings.passwordProtection')}
            </span>
            <span
              data-testid="web-auth-status-badge"
              className={`rounded-md px-2 py-0.5 text-ui-xs font-medium ${
                authEnabled
                  ? 'bg-success-surface text-success-surface-fg'
                  : 'bg-surface text-foreground-subtle'
              }`}
            >
              {authEnabled
                ? formatMsg(locale, 'common.enabled2')
                : formatMsg(locale, 'common.disabled2')}
            </span>
          </div>
          {authEnabled && (
            <button
              type="button"
              data-testid="web-logout-btn"
              onClick={() => void logoutWeb()}
              className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-surface px-3 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover"
            >
              <LogOut className="size-3.5" />
              <span>{formatMsg(locale, 'settings.lockLogOut')}</span>
            </button>
          )}
        </div>

        <div className="space-y-3 border-t border-border px-5 py-4">
          <div className={`grid grid-cols-1 gap-3 ${authEnabled ? 'sm:grid-cols-3' : 'sm:grid-cols-2'}`}>
            {authEnabled && (
              <label className="block space-y-1">
                <span className="text-ui-xs text-foreground-subtle">
                  {formatMsg(locale, 'settings.currentPassword')}
                </span>
                <input
                  type="password"
                  data-testid="web-password-current"
                  value={currentPwd}
                  onChange={(e) => setCurrentPwd(e.target.value)}
                  placeholder={formatMsg(locale, 'settings.requiredToChangeRemove')}
                  className={settingsInputClass}
                />
              </label>
            )}
            <label className="block space-y-1">
              <span className="text-ui-xs text-foreground-subtle">
                {authEnabled
                  ? formatMsg(locale, 'settings.newPassword')
                  : formatMsg(locale, 'settings.setPassword')}
              </span>
              <input
                type="password"
                data-testid="web-password-new"
                value={newPwd}
                onChange={(e) => setNewPwd(e.target.value)}
                placeholder={formatMsg(
                  locale,
                  lanEnabled ? 'settings.lan.strongPasswordPlaceholder' : 'settings.atLeast4Characters',
                )}
                className={settingsInputClass}
              />
            </label>
            <label className="block space-y-1">
              <span className="text-ui-xs text-foreground-subtle">
                {formatMsg(locale, 'settings.confirmPassword')}
              </span>
              <input
                type="password"
                data-testid="web-password-confirm"
                value={confirmPwd}
                onChange={(e) => setConfirmPwd(e.target.value)}
                placeholder={formatMsg(locale, 'settings.repeatNewPassword')}
                className={settingsInputClass}
              />
            </label>
          </div>

          {lanStatus?.supported && newPwd && <PasswordPolicyChecklist password={newPwd} />}

          {pwdError && (
            <p className="text-ui-xs text-destructive">{pwdError}</p>
          )}

          <div className="flex flex-wrap items-center justify-end gap-2">
            {authEnabled && (
              <button
                type="button"
                data-testid="web-password-clear-btn"
                disabled={pwdBusy || lanEnabled}
                title={lanEnabled ? formatMsg(locale, 'settings.lan.disableBeforeRemovingPassword') : undefined}
                onClick={() => void handleClearPassword()}
                className="h-8 rounded-lg border border-destructive/30 px-3 text-ui-xs font-medium text-destructive transition-colors hover:bg-destructive-surface disabled:opacity-50"
              >
                {formatMsg(locale, 'settings.disablePassword')}
              </button>
            )}
            <button
              type="button"
              data-testid="web-password-save-btn"
              disabled={pwdBusy || !newPwd}
              onClick={() => void handleSavePassword()}
              className="h-8 rounded-lg bg-foreground px-3.5 text-ui-xs font-medium text-background transition-opacity hover:opacity-90 disabled:opacity-45"
            >
              {authEnabled
                ? formatMsg(locale, 'settings.updatePassword')
                : formatMsg(locale, 'settings.enablePassword')}
            </button>
          </div>
        </div>
      </SettingsGroupCard>

      {lanStatus?.supported && (
        <SettingsLANAccessCard
          status={lanStatus}
          onStatus={(next) => {
            setLanStatus(next);
            onLanChanged?.();
          }}
          onFlash={onFlash}
        />
      )}
    </>
  );
}
