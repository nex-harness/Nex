import { LoaderCircle, Plus, Sparkles, X } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useNexStore } from '../core/store';
import type { ProviderRecord } from '../core/types';
import { formatMsg } from '../i18n/messages';

export interface MagpieDetectBannerProps {
  variant: 'workspace' | 'settings';
  onFlash?: (msg: string) => void;
  onAdded?: (provider: ProviderRecord) => void;
}

const PREVIEW_MODEL_LIMIT = 5;

export function MagpieDetectBanner({ variant, onFlash, onAdded }: MagpieDetectBannerProps) {
  const locale = useNexStore((s) => s.locale);
  const providers = useNexStore((s) => s.providers);
  const magpieDetect = useNexStore((s) => s.magpieDetect);
  const magpieBannerDismissed = useNexStore((s) => s.magpieBannerDismissed);
  const magpieSettingUp = useNexStore((s) => s.magpieSettingUp);
  const detectLocalMagpie = useNexStore((s) => s.detectLocalMagpie);
  const setupLocalMagpie = useNexStore((s) => s.setupLocalMagpie);
  const dismissMagpieBanner = useNexStore((s) => s.dismissMagpieBanner);
  const pushNotificationToast = useNexStore((s) => s.pushNotificationToast);
  const [errorMsg, setErrorMsg] = useState('');

  useEffect(() => {
    if (providers.length === 0 && !magpieDetect?.checked) {
      void detectLocalMagpie();
    }
  }, [providers.length, magpieDetect?.checked, detectLocalMagpie]);

  if (providers.length > 0) return null;
  if (!magpieDetect?.available || magpieDetect.model_count <= 0) return null;
  if (variant === 'workspace' && magpieBannerDismissed) return null;

  const previewModels = magpieDetect.models.slice(0, PREVIEW_MODEL_LIMIT);
  const extraCount = Math.max(0, magpieDetect.models.length - previewModels.length);

  const handleQuickAdd = async () => {
    setErrorMsg('');
    const res = await setupLocalMagpie();
    if (res.ok) {
      const msg = formatMsg(locale, 'magpie.addedSuccess', {
        added: res.addedCount,
        matched: res.matchedCount,
      });
      if (onFlash) {
        onFlash(msg);
      } else {
        pushNotificationToast({
          kind: 'task_completed',
          sessionId: '',
          title: formatMsg(locale, 'magpie.detectTitle'),
          body: msg,
        });
      }
      if (res.provider) {
        onAdded?.(res.provider);
      }
    } else if (res.error) {
      const errText = formatMsg(locale, 'magpie.addFailed', { error: res.error });
      setErrorMsg(errText);
      onFlash?.(errText);
    }
  };

  return (
    <div
      data-testid={`magpie-detect-banner-${variant}`}
      className={
        variant === 'workspace'
          ? 'mx-auto mb-3 w-full max-w-[780px] rounded-2xl border border-brand-blue/30 bg-card px-4 py-3.5 shadow-xs'
          : 'mt-4 rounded-2xl border border-brand-blue/30 bg-card px-4 py-3.5'
      }
    >
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex min-w-0 flex-1 items-start gap-2.5">
          <span className="mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-xl bg-brand-blue/12 text-brand-blue">
            <Sparkles className="size-4" />
          </span>
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-ui-sm font-semibold text-foreground">
                {formatMsg(locale, 'magpie.detectTitle')}
              </span>
              <span className="rounded-md border border-border bg-surface px-1.5 py-0.5 font-mono text-ui-xs text-foreground-subtle">
                {magpieDetect.base_url}
              </span>
            </div>
            <p className="mt-1 text-ui-xs leading-relaxed text-foreground-subtle">
              {formatMsg(locale, 'magpie.detectDesc', {
                count: magpieDetect.model_count,
                url: magpieDetect.base_url,
              })}
            </p>
            {previewModels.length > 0 && (
              <div className="mt-2 flex flex-wrap items-center gap-1.5">
                {previewModels.map((id) => (
                  <span
                    key={id}
                    className="rounded-md border border-border bg-surface px-1.5 py-0.5 font-mono text-ui-xs text-foreground-subtle"
                  >
                    {id}
                  </span>
                ))}
                {extraCount > 0 && (
                  <span className="text-ui-xs text-foreground-subtlest">
                    {formatMsg(locale, 'magpie.moreModels', { count: extraCount })}
                  </span>
                )}
              </div>
            )}
            {errorMsg && (
              <p className="mt-2 text-ui-xs text-destructive-surface-fg">{errorMsg}</p>
            )}
          </div>
        </div>

        <div className="flex shrink-0 items-center gap-1.5">
          <button
            type="button"
            data-testid="magpie-quick-add-btn"
            disabled={magpieSettingUp}
            onClick={() => void handleQuickAdd()}
            className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-primary px-3 text-ui-xs font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50"
          >
            {magpieSettingUp ? (
              <LoaderCircle className="size-3.5 animate-spin" />
            ) : (
              <Plus className="size-3.5" />
            )}
            <span>
              {magpieSettingUp
                ? formatMsg(locale, 'magpie.adding')
                : formatMsg(locale, 'magpie.addBtn', { count: magpieDetect.model_count })}
            </span>
          </button>
          {variant === 'workspace' && (
            <button
              type="button"
              data-testid="magpie-dismiss-btn"
              onClick={dismissMagpieBanner}
              aria-label={formatMsg(locale, 'magpie.dismiss')}
              title={formatMsg(locale, 'magpie.dismiss')}
              className="flex size-8 items-center justify-center rounded-lg text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground"
            >
              <X className="size-3.5" />
            </button>
          )}
        </div>
      </div>
    </div>
  );
}
