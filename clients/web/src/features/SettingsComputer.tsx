import { AlertTriangle, CheckCircle2, Cpu, Download, ExternalLink, LoaderCircle, Monitor, RefreshCw } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { apiFetch } from '../core/protocol';
import { useNexStore } from '../core/store';
import { UserPreferences } from '../core/types';
import { formatMsg } from '../i18n/messages';
import {
  SectionHeading,
  SettingsGroupCard,
  SettingsRow,
  settingsInputClass,
  settingsMonoInputClass,
  settingsSelectClass,
  Toggle,
} from './SettingsPage';

const DEFAULT_ICE_URL = 'stun:stun.l.google.com:19302';
const DEFAULT_DISPLAY_RELEASE_BASE = 'https://github.com/nex-harness/nex-display/releases/latest/download';

function normalizeVersion(v?: string): string {
  return (v || '').trim().replace(/^v/i, '');
}

export function SettingsComputerSection({ onFlash }: { onFlash?: (msg: string) => void }) {
  const locale = useNexStore((s) => s.locale);
  const preferences = useNexStore((s) => s.preferences);
  const refreshInitialData = useNexStore((s) => s.refreshInitialData);
  const runners = useNexStore((s) => s.runners);
  const computerProbes = useNexStore((s) => s.computerProbes);
  const probeRunnerComputer = useNexStore((s) => s.probeRunnerComputer);
  const installRunnerDisplay = useNexStore((s) => s.installRunnerDisplay);

  const [prefs, setPrefs] = useState<UserPreferences>(() => ({
    ...preferences,
    computer_enabled: preferences?.computer_enabled ?? false,
    computer_auto_screenshot: preferences?.computer_auto_screenshot ?? true,
    display_browser_webrtc: preferences?.display_browser_webrtc ?? true,
    display_codec: preferences?.display_codec || 'auto',
    display_max_fps: preferences?.display_max_fps || 30,
    display_max_bitrate_kbps: preferences?.display_max_bitrate_kbps || 6000,
    display_download_mirror: preferences?.display_download_mirror || '',
  }));
  const [iceURL, setIceURL] = useState(
    preferences?.display_ice_servers !== undefined
      ? (preferences.display_ice_servers[0]?.urls?.[0] || '')
      : DEFAULT_ICE_URL,
  );
  const [probingRunners, setProbingRunners] = useState<Record<string, boolean>>({});
  const [installingRunners, setInstallingRunners] = useState<Record<string, boolean>>({});
  const autoProbedRef = useRef<Set<string>>(new Set());

  useEffect(() => {
    if (!preferences) return;
    setPrefs((prev) => ({
      ...prev,
      ...preferences,
      computer_enabled: preferences.computer_enabled ?? false,
      computer_auto_screenshot: preferences.computer_auto_screenshot ?? true,
      display_browser_webrtc: preferences.display_browser_webrtc ?? true,
      display_codec: preferences.display_codec || 'auto',
      display_max_fps: preferences.display_max_fps || 30,
      display_max_bitrate_kbps: preferences.display_max_bitrate_kbps || 6000,
      display_download_mirror: preferences.display_download_mirror || '',
    }));
    setIceURL(
      preferences.display_ice_servers !== undefined
        ? (preferences.display_ice_servers[0]?.urls?.[0] || '')
        : DEFAULT_ICE_URL,
    );
  }, [preferences]);

  const onlineRunners = runners.filter((r) => r.status === 'online');
  const onlineRunnerIdsKey = onlineRunners.map((r) => r.id).join(',');

  const runProbe = useCallback(
    async (runnerId: string) => {
      setProbingRunners((prev) => ({ ...prev, [runnerId]: true }));
      try {
        await probeRunnerComputer(runnerId);
      } finally {
        setProbingRunners((prev) => ({ ...prev, [runnerId]: false }));
      }
    },
    [probeRunnerComputer],
  );

  useEffect(() => {
    for (const r of onlineRunners) {
      if (!computerProbes[r.id] && !autoProbedRef.current.has(r.id)) {
        autoProbedRef.current.add(r.id);
        void runProbe(r.id);
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [onlineRunnerIdsKey, runProbe]);

  const savePrefs = async (next: UserPreferences, nextIce = iceURL) => {
    const trimmedIce = nextIce.trim();
    const payload: UserPreferences = {
      ...next,
      display_max_fps: Number(next.display_max_fps) || 30,
      display_max_bitrate_kbps: Number(next.display_max_bitrate_kbps) || 6000,
      display_ice_servers: trimmedIce ? [{ urls: [trimmedIce] }] : [],
    };
    setPrefs(payload);
    await apiFetch('/api/v1/preferences', {
      method: 'PUT',
      body: JSON.stringify(payload),
    });
    await refreshInitialData();
    onFlash?.(formatMsg(locale, 'settings.computer.saved'));
  };

  return (
    <div data-testid="settings-computer-section" className="space-y-6">
      <SettingsGroupCard>
        <SettingsRow
          label={formatMsg(locale, 'settings.computer.enable')}
          description={formatMsg(locale, 'settings.computer.enableDesc')}
        >
          <div data-testid="computer-enabled-toggle">
            <Toggle
              checked={Boolean(prefs.computer_enabled)}
              label={formatMsg(locale, 'settings.computer.enable')}
              onChange={(checked) => void savePrefs({ ...prefs, computer_enabled: checked })}
            />
          </div>
        </SettingsRow>

        <SettingsRow
          label={formatMsg(locale, 'settings.computer.browserWebRTC')}
          description={formatMsg(locale, 'settings.computer.browserWebRTCDesc')}
        >
          <Toggle
            checked={prefs.display_browser_webrtc ?? true}
            label={formatMsg(locale, 'settings.computer.browserWebRTC')}
            onChange={(checked) => void savePrefs({ ...prefs, display_browser_webrtc: checked })}
          />
        </SettingsRow>

        <SettingsRow label={formatMsg(locale, 'settings.computer.codec')}>
          <select
            value={prefs.display_codec || 'auto'}
            onChange={(e) => void savePrefs({ ...prefs, display_codec: e.target.value })}
            className={settingsSelectClass}
          >
            <option value="auto">{formatMsg(locale, 'settings.computer.codecAuto')}</option>
            <option value="h264">H.264 (AVC)</option>
            <option value="h265">H.265 (HEVC)</option>
            <option value="av1">AV1</option>
          </select>
        </SettingsRow>

        <SettingsRow label={formatMsg(locale, 'settings.computer.maxFps')}>
          <select
            value={prefs.display_max_fps || 30}
            onChange={(e) => void savePrefs({ ...prefs, display_max_fps: Number(e.target.value) })}
            className={settingsSelectClass}
          >
            <option value={30}>30 FPS</option>
            <option value={60}>60 FPS</option>
          </select>
        </SettingsRow>

        <SettingsRow label={formatMsg(locale, 'settings.computer.maxBitrate')}>
          <input
            type="number"
            min={500}
            max={25000}
            step={500}
            value={prefs.display_max_bitrate_kbps || 6000}
            onChange={(e) => setPrefs({ ...prefs, display_max_bitrate_kbps: Number(e.target.value) })}
            onBlur={() => void savePrefs(prefs)}
            className={settingsInputClass}
          />
        </SettingsRow>

        <SettingsRow label={formatMsg(locale, 'settings.computer.iceServer')}>
          <input
            type="text"
            value={iceURL}
            onChange={(e) => setIceURL(e.target.value)}
            onBlur={() => void savePrefs(prefs, iceURL)}
            placeholder={DEFAULT_ICE_URL}
            className={settingsMonoInputClass}
          />
        </SettingsRow>

        <SettingsRow
          label={formatMsg(locale, 'settings.computer.downloadMirror')}
          description={formatMsg(locale, 'settings.computer.downloadMirrorDesc')}
        >
          <input
            type="text"
            value={prefs.display_download_mirror || ''}
            onChange={(e) => setPrefs({ ...prefs, display_download_mirror: e.target.value })}
            onBlur={() => void savePrefs(prefs)}
            placeholder={DEFAULT_DISPLAY_RELEASE_BASE}
            className={settingsMonoInputClass}
          />
        </SettingsRow>

        <SettingsRow
          label={formatMsg(locale, 'settings.computer.autoScreenshot')}
          description={formatMsg(locale, 'settings.computer.autoScreenshotDesc')}
        >
          <Toggle
            checked={prefs.computer_auto_screenshot ?? true}
            label={formatMsg(locale, 'settings.computer.autoScreenshot')}
            onChange={(checked) => void savePrefs({ ...prefs, computer_auto_screenshot: checked })}
          />
        </SettingsRow>
      </SettingsGroupCard>

      <SectionHeading
        title={formatMsg(locale, 'settings.computer.runnerStatus')}
        description={formatMsg(locale, 'settings.computer.runnersDesc')}
      />

      <SettingsGroupCard>
        {onlineRunners.length === 0 ? (
          <div className="px-5 py-8 text-center text-ui-sm text-foreground-subtlest">
            {formatMsg(locale, 'settings.computer.noOnlineRunners')}
          </div>
        ) : (
          onlineRunners.map((r) => {
            const probe = computerProbes[r.id];
            const probing = Boolean(probingRunners[r.id]);
            const installing = Boolean(installingRunners[r.id]);
            const runnerOS = (probe?.platform || r.os || '').toLowerCase();
            const isMacOS = runnerOS === 'darwin' || runnerOS === 'macos';
            const isReady = isMacOS
              ? Boolean(probe?.available && probe.permissions.screen_recording && probe.permissions.accessibility)
              : Boolean(probe?.available);
            const showPrimaryInstall = !probe?.installed || !isReady;
            const installedVer = normalizeVersion(probe?.version);
            const latestVer = normalizeVersion(probe?.latest_version);
            const hasUpdate = Boolean(
              probe?.installed && latestVer && (!installedVer || installedVer !== latestVer),
            );
            const isUpToDate = Boolean(
              probe?.installed && installedVer && latestVer && installedVer === latestVer,
            );

            return (
              <div key={r.id} className="space-y-2 px-5 py-4">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex min-w-0 flex-wrap items-center gap-2">
                    <Monitor className="size-4 shrink-0 text-foreground-subtle" />
                    <span className="truncate text-ui-base font-medium text-foreground">{r.name || r.id}</span>
                    <span className="rounded bg-surface px-1.5 py-0.5 font-mono text-ui-xs text-foreground-subtlest">
                      {runnerOS || r.os}/{probe?.arch || r.arch}
                    </span>
                    {probing && !probe ? (
                      <span className="inline-flex items-center gap-1 rounded-md bg-surface px-2 py-0.5 text-ui-xs font-medium text-foreground-subtle">
                        <LoaderCircle className="size-3 animate-spin" />
                        {formatMsg(locale, 'settings.computer.statusProbing')}
                      </span>
                    ) : probe ? (
                      isReady ? (
                        <span className="inline-flex items-center gap-1 rounded-md bg-emerald-500/12 px-2 py-0.5 text-ui-xs font-medium text-emerald-700 dark:text-emerald-300">
                          <CheckCircle2 className="size-3" />
                          {formatMsg(locale, 'settings.computer.statusReady')}
                        </span>
                      ) : (
                        <span className="inline-flex items-center gap-1 rounded-md bg-amber-500/12 px-2 py-0.5 text-ui-xs font-medium text-amber-700 dark:text-amber-300">
                          <AlertTriangle className="size-3" />
                          {probe.message || formatMsg(locale, 'settings.computer.statusNotReady')}
                        </span>
                      )
                    ) : null}
                    {probe?.backend && (
                      <span className="rounded bg-surface px-1.5 py-0.5 font-mono text-ui-xs text-foreground-subtlest">
                        {probe.backend}
                      </span>
                    )}
                    {installedVer && (
                      <span className="rounded bg-surface px-1.5 py-0.5 font-mono text-ui-xs text-foreground-subtlest">
                        v{installedVer}
                      </span>
                    )}
                    {hasUpdate && (
                      <span className="rounded-md bg-amber-500/12 px-1.5 py-0.5 font-mono text-ui-xs font-medium text-amber-700 dark:text-amber-300">
                        → v{latestVer}
                      </span>
                    )}
                    {isUpToDate && (
                      <span className="rounded-md bg-emerald-500/12 px-1.5 py-0.5 font-mono text-ui-xs font-medium text-emerald-700 dark:text-emerald-300">
                        {formatMsg(locale, 'settings.computer.latestVersionBadge', { version: latestVer })}
                      </span>
                    )}
                    {probe?.has_gpu && (
                      <span className="inline-flex items-center gap-1 rounded-md bg-emerald-500/12 px-2 py-0.5 text-ui-xs font-medium text-emerald-700 dark:text-emerald-300">
                        <Cpu className="size-3" />
                        GPU
                      </span>
                    )}
                  </div>

                  <div className="flex flex-wrap items-center gap-1.5">
                    {isReady && (
                      <button
                        type="button"
                        data-testid={`computer-runner-open-${r.id}`}
                        onClick={() => {
                          const url = new URL(window.location.href);
                          url.search = '';
                          url.hash = '';
                          url.searchParams.set('view', 'remote-desktop');
                          url.searchParams.set('runner', r.id);
                          window.open(url.toString(), '_blank', 'noopener,noreferrer');
                        }}
                        className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-primary px-3 text-ui-xs font-medium text-primary-foreground transition-opacity hover:opacity-90"
                      >
                        <ExternalLink className="size-3.5" />
                        <span>{formatMsg(locale, 'settings.computer.openRemote')}</span>
                      </button>
                    )}
                    <button
                      type="button"
                      data-testid={`computer-runner-probe-${r.id}`}
                      disabled={probing}
                      onClick={() => void runProbe(r.id)}
                      className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-ui-xs font-medium text-foreground hover:bg-hover disabled:opacity-50"
                    >
                      <RefreshCw className={`size-3.5 ${probing ? 'animate-spin' : ''}`} />
                      <span>{formatMsg(locale, 'settings.computer.probe')}</span>
                    </button>
                    <button
                      type="button"
                      data-testid={`computer-runner-install-${r.id}`}
                      disabled={installing}
                      onClick={async () => {
                        if (isUpToDate) {
                          const ok = window.confirm(
                            formatMsg(locale, 'settings.computer.confirmReinstall', {
                              runner: r.name || r.id,
                              version: installedVer,
                            }),
                          );
                          if (!ok) return;
                        }
                        setInstallingRunners((prev) => ({ ...prev, [r.id]: true }));
                        try {
                          const res = await installRunnerDisplay(r.id, prefs.display_download_mirror);
                          if (res?.installed || res?.available) {
                            onFlash?.(
                              formatMsg(locale, 'settings.computer.installSuccess', {
                                runner: r.name || r.id,
                              }),
                            );
                          }
                        } finally {
                          setInstallingRunners((prev) => ({ ...prev, [r.id]: false }));
                        }
                      }}
                      className={
                        showPrimaryInstall || hasUpdate
                          ? 'inline-flex h-8 items-center gap-1.5 rounded-lg bg-primary px-3 text-ui-xs font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50'
                          : 'inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-ui-xs font-medium text-foreground hover:bg-hover disabled:opacity-50'
                      }
                    >
                      {installing ? (
                        <LoaderCircle className="size-3.5 animate-spin" />
                      ) : (
                        <Download className="size-3.5" />
                      )}
                      <span>
                        {installing
                          ? formatMsg(locale, 'settings.computer.installing')
                          : !probe?.installed
                            ? formatMsg(locale, 'settings.computer.install')
                            : hasUpdate
                              ? formatMsg(locale, 'settings.computer.updateTo', { version: latestVer })
                              : formatMsg(locale, 'settings.computer.reinstall')}
                      </span>
                    </button>
                  </div>
                </div>

                {probe && (
                  <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-ui-xs text-foreground-subtlest">
                    {isMacOS && (
                      <>
                        <span>
                          {formatMsg(locale, 'settings.computer.permScreen')}:{' '}
                          <span className={probe.permissions.screen_recording ? 'text-emerald-600 dark:text-emerald-400' : 'text-amber-600 dark:text-amber-400'}>
                            {formatMsg(
                              locale,
                              probe.permissions.screen_recording
                                ? 'settings.computer.permGranted'
                                : 'settings.computer.permMissing',
                            )}
                          </span>
                        </span>
                        <span>
                          {formatMsg(locale, 'settings.computer.permAccessibility')}:{' '}
                          <span className={probe.permissions.accessibility ? 'text-emerald-600 dark:text-emerald-400' : 'text-amber-600 dark:text-amber-400'}>
                            {formatMsg(
                              locale,
                              probe.permissions.accessibility
                                ? 'settings.computer.permGranted'
                                : 'settings.computer.permMissing',
                            )}
                          </span>
                        </span>
                      </>
                    )}
                    {probe.codecs && probe.codecs.length > 0 && (
                      <span>
                        Codecs:{' '}
                        {probe.codecs
                          .map((c) => `${c.codec.toUpperCase()}(${c.accel === 'hardware' ? 'HW' : 'SW'})`)
                          .join(', ')}
                      </span>
                    )}
                    {probe.displays && probe.displays.length > 0 && (
                      <span>
                        {formatMsg(locale, 'settings.computer.displays')}: {probe.displays.length}
                      </span>
                    )}
                  </div>
                )}

                {!isReady && probe?.install_hint ? (
                  <pre className="overflow-x-auto rounded-lg border border-border bg-surface px-3 py-2 font-mono text-ui-xs text-foreground-subtle">
                    {probe.install_hint}
                  </pre>
                ) : null}
              </div>
            );
          })
        )}
      </SettingsGroupCard>
    </div>
  );
}
