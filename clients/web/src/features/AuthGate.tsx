import { formatMsg } from '../i18n/messages';
import { Eye, EyeOff, Fingerprint, LoaderCircle, Lock } from 'lucide-react';
import { type FormEvent, useEffect, useState } from 'react';
import { useNexStore } from '../core/store';
import { hostBridge } from '../host/bridge';

export function AuthGate() {
  const locale = useNexStore((s) => s.locale);
  const loginWithPassword = useNexStore((s) => s.loginWithPassword);
  const activeServerUrl = useNexStore((s) => s.activeServerUrl);
  const hostInfo = useNexStore((s) => s.hostInfo);
  const openServerConnect = useNexStore((s) => s.openServerConnect);

  const isNativeHost = hostBridge.kind !== 'browser' || Boolean(hostInfo);

  const [password, setPassword] = useState('');
  const [showPwd, setShowPwd] = useState(false);
  const [rememberPwd, setRememberPwd] = useState(true);
  const [hasSavedPwd, setHasSavedPwd] = useState(false);
  const [unlockingSaved, setUnlockingSaved] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    if (!isNativeHost) {
      setHasSavedPwd(false);
      return;
    }
    let cancelled = false;
    void hostBridge.hasSavedPassword(activeServerUrl || undefined).then((has) => {
      if (!cancelled) setHasSavedPwd(Boolean(has));
    });
    return () => {
      cancelled = true;
    };
  }, [isNativeHost, activeServerUrl]);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (!password || submitting || unlockingSaved) return;
    setSubmitting(true);
    setError('');
    const res =
      isNativeHost && rememberPwd
        ? await loginWithPassword(password, { rememberPassword: true })
        : await loginWithPassword(password);
    setSubmitting(false);
    if (!res.ok) {
      setError(formatMsg(locale, 'auth.incorrectPasswordPleaseTryAgain'));
    }
  };

  const handleUnlockSaved = async () => {
    if (submitting || unlockingSaved) return;
    setUnlockingSaved(true);
    setError('');
    try {
      const saved = await hostBridge.unlockSavedPassword(
        activeServerUrl || undefined,
        formatMsg(locale, 'auth.biometricReason'),
      );
      if (!saved) {
        setError(formatMsg(locale, 'auth.biometricCancelled'));
        return;
      }
      const res = await loginWithPassword(saved, { rememberPassword: true });
      if (!res.ok) {
        setError(formatMsg(locale, 'auth.incorrectPasswordPleaseTryAgain'));
      }
    } catch {
      setError(formatMsg(locale, 'auth.biometricCancelled'));
    } finally {
      setUnlockingSaved(false);
    }
  };

  const handleForgetSaved = async () => {
    await hostBridge.clearSavedPassword(activeServerUrl || undefined);
    setHasSavedPwd(false);
    if (error) setError('');
  };

  return (
    <div
      data-testid="auth-gate"
      className="flex h-dvh w-screen items-center justify-center bg-background px-4 text-foreground"
    >
      <div className="nex-drag-region fixed inset-x-0 top-0 h-10" />
      <div className="w-full max-w-[380px] rounded-2xl border border-border bg-card p-6 shadow-xl">
        <div className="flex flex-col items-center text-center">
          <div className="flex size-11 items-center justify-center rounded-2xl border border-border bg-surface text-foreground shadow-xs">
            <Lock className="size-5" />
          </div>
          <h1 className="mt-4 text-xl font-semibold tracking-tight text-foreground">
            {formatMsg(locale, 'auth.nexAccessProtected')}
          </h1>
          <p className="mt-1.5 text-ui-sm text-foreground-subtle">
            {formatMsg(locale, 'auth.enterYourAccessPasswordTo')}
          </p>
          {isNativeHost && activeServerUrl && (
            <p className="mt-1 max-w-full truncate font-mono text-ui-xs text-foreground-subtlest">
              {formatMsg(locale, 'auth.connectingTo', { url: activeServerUrl })}
            </p>
          )}
        </div>

        {isNativeHost && hasSavedPwd && (
          <div className="mt-5 space-y-2 border-b border-border pb-4">
            <button
              type="button"
              data-testid="auth-unlock-saved-btn"
              disabled={unlockingSaved || submitting}
              onClick={() => void handleUnlockSaved()}
              className="flex h-10 w-full items-center justify-center gap-2 rounded-xl border border-border bg-surface text-ui-base font-medium text-foreground transition-colors hover:bg-hover disabled:cursor-not-allowed disabled:opacity-45"
            >
              {unlockingSaved ? (
                <LoaderCircle className="size-4 animate-spin" />
              ) : (
                <Fingerprint className="size-4 text-brand-blue" />
              )}
              <span>
                {hostInfo?.biometrics_available
                  ? formatMsg(locale, 'auth.unlockWithTouchID')
                  : formatMsg(locale, 'auth.unlockWithSavedPassword')}
              </span>
            </button>
            <div className="flex justify-center">
              <button
                type="button"
                data-testid="auth-forget-saved-btn"
                onClick={() => void handleForgetSaved()}
                className="text-ui-xs text-foreground-subtlest transition-colors hover:text-foreground-subtle"
              >
                {formatMsg(locale, 'auth.forgetSavedPassword')}
              </button>
            </div>
          </div>
        )}

        <form onSubmit={(e) => void handleSubmit(e)} className={`${isNativeHost && hasSavedPwd ? 'mt-4' : 'mt-6'} space-y-3.5`}>
          <div className="relative">
            <input
              autoFocus={!hasSavedPwd}
              data-testid="auth-password-input"
              type={showPwd ? 'text' : 'password'}
              value={password}
              onChange={(e) => {
                setPassword(e.target.value);
                if (error) setError('');
              }}
              placeholder={formatMsg(locale, 'auth.enterPassword')}
              className="h-10 w-full rounded-xl border border-border bg-input pl-3.5 pr-10 text-ui-base text-foreground placeholder-foreground-subtlest outline-none transition-colors focus:border-brand-blue"
            />
            <button
              type="button"
              onClick={() => setShowPwd((v) => !v)}
              aria-label={showPwd ? 'Hide password' : 'Show password'}
              className="absolute right-2 top-1/2 flex size-7 -translate-y-1/2 items-center justify-center rounded-md text-foreground-subtlest hover:bg-hover hover:text-foreground"
            >
              {showPwd ? <EyeOff className="size-4" /> : <Eye className="size-4" />}
            </button>
          </div>

          {isNativeHost && (
            <label className="flex cursor-pointer items-center gap-2 text-ui-xs text-foreground-subtle select-none">
              <input
                type="checkbox"
                data-testid="auth-remember-password"
                checked={rememberPwd}
                onChange={(e) => setRememberPwd(e.target.checked)}
                className="size-3.5 rounded border-border accent-brand-blue"
              />
              <span>{formatMsg(locale, 'auth.rememberPassword')}</span>
            </label>
          )}

          {error && (
            <div
              data-testid="auth-error"
              className="rounded-lg border border-destructive/30 bg-destructive-surface px-3 py-2 text-ui-xs text-destructive-surface-fg"
            >
              {error}
            </div>
          )}

          <button
            type="submit"
            data-testid="auth-submit-btn"
            disabled={!password || submitting || unlockingSaved}
            className="flex h-10 w-full items-center justify-center gap-2 rounded-xl bg-foreground text-ui-base font-medium text-background transition-opacity hover:opacity-90 disabled:cursor-not-allowed disabled:opacity-45"
          >
            {submitting && <LoaderCircle className="size-4 animate-spin" />}
            <span>{submitting ? (formatMsg(locale, 'auth.verifying')) : formatMsg(locale, 'auth.unlock')}</span>
          </button>
        </form>

        {isNativeHost && (
          <div className="mt-4 flex justify-center border-t border-border pt-3">
            <button
              type="button"
              data-testid="auth-switch-server-btn"
              onClick={openServerConnect}
              className="text-ui-xs text-foreground-subtle transition-colors hover:text-foreground"
            >
              {formatMsg(locale, 'auth.switchServer')}
            </button>
          </div>
        )}
      </div>
    </div>
  );
}
