import { Globe } from 'lucide-react';
import { type ReactNode, useEffect, useMemo, useState } from 'react';
import { apiFetch } from '../core/protocol';
import { useNexStore } from '../core/store';
import type { ProviderRecord, UserPreferences } from '../core/types';
import { formatMsg, type MessageKey } from '../i18n/messages';
import {
  SettingsGroupCard,
  SettingsRow,
  settingsInputClass,
  settingsSelectClass,
} from './SettingsPage';

type WebSearchBackend = 'auto' | 'duckduckgo' | 'searxng' | 'deepseek';

// Mirrors GET /api/v1/websearch/status: the backend the Server will actually deliver to
// Runners after applying auto-discovery and fallbacks.
interface WebSearchStatus {
  configured_backend: string;
  backend: string;
  searx_url?: string;
  provider_id?: string;
  provider_name?: string;
}

// DeepSeek's web search capabilities only exist on the official API host; relays such as
// OpenRouter serve DeepSeek models but have no /v1/tools/search endpoint.
export function isDeepSeekOfficialBaseURL(baseURL?: string): boolean {
  const raw = (baseURL || '').trim();
  if (!raw) return false;
  try {
    const host = new URL(raw).hostname.toLowerCase();
    return host === 'api.deepseek.com' || host.endsWith('.deepseek.com');
  } catch {
    return false;
  }
}

export function WebSearchSettingsSection({ onFlash }: { onFlash: (msg: string) => void }) {
  const { locale, preferences, providers, refreshInitialData } = useNexStore();
  const [status, setStatus] = useState<WebSearchStatus | null>(null);

  const backend = (preferences.web_search_backend || 'auto') as WebSearchBackend;
  const deepSeekProviders = useMemo(
    () => providers.filter((p) => p.enabled && isDeepSeekOfficialBaseURL(p.base_url)),
    [providers],
  );
  const boundProviderId = preferences.web_search_provider_id || '';
  const boundProvider = providers.find((p) => p.id === boundProviderId);
  const boundProviderUsable = Boolean(boundProvider && boundProvider.enabled && isDeepSeekOfficialBaseURL(boundProvider.base_url));

  const statusKey = `${preferences.web_search_backend || ''}|${boundProviderId}|${preferences.web_search_searx_url || ''}|${providers.length}`;
  useEffect(() => {
    let cancelled = false;
    apiFetch<WebSearchStatus>('/api/v1/websearch/status')
      .then((res) => {
        if (!cancelled && res && typeof res === 'object') setStatus(res);
      })
      .catch(() => {
        if (!cancelled) setStatus(null);
      });
    return () => {
      cancelled = true;
    };
  }, [statusKey]);

  const effectiveLabel = (s: WebSearchStatus): string => {
    switch (s.backend) {
      case 'deepseek':
        return formatMsg(locale, 'settings.webSearch.effectiveDeepSeek', {
          provider: s.provider_name || s.provider_id || '',
        });
      case 'searxng':
        return formatMsg(locale, 'settings.webSearch.effectiveSearx', { url: s.searx_url || '' });
      default:
        return formatMsg(locale, 'settings.webSearch.effectiveDuckDuckGo');
    }
  };

  const savePrefs = async (patch: Partial<UserPreferences>, flashKey: MessageKey) => {
    const next = { ...preferences, ...patch };
    useNexStore.setState({ preferences: next });
    await apiFetch('/api/v1/preferences', {
      method: 'PUT',
      body: JSON.stringify(next),
    });
    await refreshInitialData();
    onFlash(formatMsg(locale, flashKey));
  };

  const renderProviderOption = (p: ProviderRecord) => (
    <option key={p.id} value={p.id}>
      {p.name || p.id} ({p.base_url})
    </option>
  );

  return (
    <div className="space-y-6">
      <SettingsGroupCard>
        <SettingsRow
          label={formatMsg(locale, 'settings.webSearch.backend')}
          description={formatMsg(locale, 'settings.webSearch.backendDesc')}
        >
          <select
            data-testid="websearch-backend-select"
            value={backend}
            onChange={(e) => void savePrefs({ web_search_backend: e.target.value }, 'settings.webSearch.saved')}
            className={settingsSelectClass}
          >
            <option value="auto">{formatMsg(locale, 'settings.webSearch.backendAuto')}</option>
            <option value="duckduckgo">{formatMsg(locale, 'settings.webSearch.backendDuckDuckGo')}</option>
            <option value="searxng">{formatMsg(locale, 'settings.webSearch.backendSearxng')}</option>
            <option value="deepseek">{formatMsg(locale, 'settings.webSearch.backendDeepSeek')}</option>
          </select>
        </SettingsRow>

        {backend === 'searxng' ? (
          <SettingsRow
            label={formatMsg(locale, 'settings.webSearch.searxUrl')}
            description={formatMsg(locale, 'settings.webSearch.searxUrlDesc')}
          >
            <input
              data-testid="websearch-searx-url-input"
              value={preferences.web_search_searx_url || ''}
              onChange={(e) => useNexStore.setState({ preferences: { ...preferences, web_search_searx_url: e.target.value } })}
              onBlur={(e) => void savePrefs({ web_search_searx_url: e.target.value }, 'settings.webSearch.saved')}
              placeholder="http://127.0.0.1:8080/search"
              className={settingsInputClass}
            />
          </SettingsRow>
        ) : null}

        {backend === 'deepseek' ? (
          <SettingsRow
            label={formatMsg(locale, 'settings.webSearch.deepseekProvider')}
            description={
              deepSeekProviders.length === 0
                ? formatMsg(locale, 'settings.webSearch.deepseekProviderNone')
                : formatMsg(locale, 'settings.webSearch.deepseekProviderDesc')
            }
          >
            <select
              data-testid="websearch-provider-select"
              value={boundProviderUsable ? boundProviderId : ''}
              disabled={deepSeekProviders.length === 0}
              onChange={(e) => void savePrefs({ web_search_provider_id: e.target.value }, 'settings.webSearch.saved')}
              className={settingsSelectClass}
            >
              <option value="">{formatMsg(locale, 'settings.webSearch.deepseekProviderAuto')}</option>
              {deepSeekProviders.map(renderProviderOption)}
            </select>
          </SettingsRow>
        ) : null}

        {status ? (
          <div
            data-testid="websearch-effective"
            className="flex items-start gap-2 border-t border-border px-5 py-3 text-ui-xs leading-relaxed text-foreground-subtle"
          >
            <Globe className="mt-0.5 size-3.5 shrink-0" />
            <span>{formatMsg(locale, 'settings.webSearch.effectiveNow', { backend: effectiveLabel(status) })}</span>
          </div>
        ) : null}

        {backend === 'deepseek' && boundProvider && !boundProviderUsable ? (
          <InfoRow>
            {formatMsg(locale, 'settings.webSearch.deepseekProviderInvalid', {
              provider: boundProvider.name || boundProvider.id,
              base_url: boundProvider.base_url || '',
            })}
          </InfoRow>
        ) : null}
      </SettingsGroupCard>

      {status?.backend === 'deepseek' ? (
        <div className="rounded-xl border border-border bg-surface px-4 py-3 text-ui-xs leading-relaxed text-foreground-subtle">
          {formatMsg(locale, 'settings.webSearch.deepseekNote')}
        </div>
      ) : null}
    </div>
  );
}

function InfoRow({ children }: { children: ReactNode }) {
  return (
    <div className="flex items-start gap-2 border-t border-border px-5 py-3 text-ui-xs leading-relaxed text-foreground-subtle">
      <Globe className="mt-0.5 size-3.5 shrink-0" />
      <span>{children}</span>
    </div>
  );
}
