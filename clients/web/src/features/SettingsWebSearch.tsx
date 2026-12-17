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

// DeepSeek's Search API only exists on the official OpenAI-compatible API endpoint
// (https://api.deepseek.com or https://api.deepseek.com/v1). Third-party relays, non-API
// hosts (e.g. chat.deepseek.com), and sub-paths such as /anthropic do not serve it.
export function isDeepSeekOfficialBaseURL(baseURL?: string): boolean {
  const raw = (baseURL || '').trim();
  if (!raw) return false;
  try {
    const parsed = new URL(raw);
    if (parsed.protocol !== 'https:') return false;
    if (parsed.hostname.toLowerCase() !== 'api.deepseek.com') return false;
    const path = parsed.pathname.replace(/\/+$/, '').toLowerCase();
    return path === '' || path === '/v1';
  } catch {
    return false;
  }
}

export function isDeepSeekSearchProviderUsable(p: ProviderRecord): boolean {
  if (!p.enabled || p.driver === 'anthropic') return false;
  if (!isDeepSeekOfficialBaseURL(p.base_url)) return false;
  if (p.proxy_mode === 'server_proxy') return true;
  return Boolean((p.api_key || '').trim());
}

export function WebSearchSettingsSection({ onFlash }: { onFlash: (msg: string) => void }) {
  const { locale, preferences, providers, refreshInitialData } = useNexStore();
  const [status, setStatus] = useState<WebSearchStatus | null>(null);
  const [searxDraft, setSearxDraft] = useState(preferences.web_search_searx_url || '');

  useEffect(() => {
    setSearxDraft(preferences.web_search_searx_url || '');
  }, [preferences.web_search_searx_url]);

  const backend = (preferences.web_search_backend || 'auto') as WebSearchBackend;
  const deepSeekProviders = useMemo(
    () => providers.filter(isDeepSeekSearchProviderUsable),
    [providers],
  );
  const boundProviderId = preferences.web_search_provider_id || '';
  const boundProvider = providers.find((p) => p.id === boundProviderId);
  const boundProviderUsable = Boolean(boundProvider && isDeepSeekSearchProviderUsable(boundProvider));

  const providersSig = useMemo(
    () =>
      providers
        .map(
          (p) =>
            `${p.id}:${p.enabled ? 1 : 0}:${p.driver}:${p.base_url}:${p.proxy_mode}:${(p.api_key || '').trim() ? 1 : 0}`,
        )
        .join(';'),
    [providers],
  );
  const statusKey = `${preferences.web_search_backend || ''}|${boundProviderId}|${preferences.web_search_searx_url || ''}|${providersSig}`;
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

  const commitSearxURL = () => {
    const saved = preferences.web_search_searx_url || '';
    if (searxDraft !== saved) {
      void savePrefs({ web_search_searx_url: searxDraft }, 'settings.webSearch.saved');
    }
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
              value={searxDraft}
              onChange={(e) => setSearxDraft(e.target.value)}
              onBlur={commitSearxURL}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  commitSearxURL();
                }
              }}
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

        {backend === 'deepseek' && boundProviderId && !boundProvider ? (
          <InfoRow testId="websearch-provider-warning">
            {formatMsg(locale, 'settings.webSearch.deepseekProviderMissing', {
              provider: boundProviderId,
            })}
          </InfoRow>
        ) : null}

        {backend === 'deepseek' && boundProvider && !boundProviderUsable ? (
          <InfoRow testId="websearch-provider-warning">
            {!isDeepSeekOfficialBaseURL(boundProvider.base_url)
              ? formatMsg(locale, 'settings.webSearch.deepseekProviderInvalid', {
                  provider: boundProvider.name || boundProvider.id,
                  base_url: boundProvider.base_url || '',
                })
              : formatMsg(locale, 'settings.webSearch.deepseekProviderUnavailable', {
                  provider: boundProvider.name || boundProvider.id,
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

function InfoRow({ children, testId }: { children: ReactNode; testId?: string }) {
  return (
    <div
      data-testid={testId}
      className="flex items-start gap-2 border-t border-border px-5 py-3 text-ui-xs leading-relaxed text-foreground-subtle"
    >
      <Globe className="mt-0.5 size-3.5 shrink-0" />
      <span>{children}</span>
    </div>
  );
}
