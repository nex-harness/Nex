import React, { useEffect, useState } from 'react';
import { Monitor, RefreshCw, CheckCircle2, AlertTriangle, Cpu, Download } from 'lucide-react';
import { useNexStore } from '../core/store';
import { apiFetch } from '../core/protocol';
import { formatMsg, type MessageKey } from '../i18n/messages';

export function SettingsComputerSection({ onFlash }: { onFlash?: (msg: string) => void }) {
  const locale = useNexStore((s) => s.locale);
  const t = (key: MessageKey) => formatMsg(locale, key);
  const prefs = useNexStore((s) => s.preferences);
  const refreshInitialData = useNexStore((s) => s.refreshInitialData);
  const runners = useNexStore((s) => s.runners);
  const computerProbes = useNexStore((s) => s.computerProbes);
  const probeRunnerComputer = useNexStore((s) => s.probeRunnerComputer);
  const installRunnerDisplay = useNexStore((s) => s.installRunnerDisplay);

  const [enabled, setEnabled] = useState(Boolean(prefs?.computer_enabled));
  const [browserWebRTC, setBrowserWebRTC] = useState(prefs?.display_browser_webrtc ?? true);
  const [codec, setCodec] = useState(prefs?.display_codec || 'auto');
  const [maxFPS, setMaxFPS] = useState(prefs?.display_max_fps || 30);
  const [maxBitrateKbps, setMaxBitrateKbps] = useState(prefs?.display_max_bitrate_kbps || 6000);
  const [autoScreenshot, setAutoScreenshot] = useState(prefs?.computer_auto_screenshot ?? true);
  const [iceURL, setIceURL] = useState(prefs?.display_ice_servers?.[0]?.urls?.[0] || 'stun:stun.l.google.com:19302');
  const [saving, setSaving] = useState(false);
  const [probingId, setProbingId] = useState<string | null>(null);
  const [installingId, setInstallingId] = useState<string | null>(null);

  useEffect(() => {
    if (!prefs) return;
    setEnabled(Boolean(prefs.computer_enabled));
    setBrowserWebRTC(prefs.display_browser_webrtc ?? true);
    setCodec(prefs.display_codec || 'auto');
    setMaxFPS(prefs.display_max_fps || 30);
    setMaxBitrateKbps(prefs.display_max_bitrate_kbps || 6000);
    setAutoScreenshot(prefs.computer_auto_screenshot ?? true);
    if (prefs.display_ice_servers?.[0]?.urls?.[0]) {
      setIceURL(prefs.display_ice_servers[0].urls[0]);
    }
  }, [prefs]);

  const onlineRunners = runners.filter((r) => r.status === 'online');

  useEffect(() => {
    for (const r of onlineRunners) {
      if (!computerProbes[r.id]) {
        void probeRunnerComputer(r.id);
      }
    }
  }, [onlineRunners.length]);

  const handleSave = async () => {
    setSaving(true);
    try {
      const trimmedIce = iceURL.trim();
      await apiFetch('/api/v1/preferences', {
        method: 'PUT',
        body: JSON.stringify({
          ...prefs,
          computer_enabled: enabled,
          computer_auto_screenshot: autoScreenshot,
          display_browser_webrtc: browserWebRTC,
          display_codec: codec,
          display_max_fps: Number(maxFPS) || 30,
          display_max_bitrate_kbps: Number(maxBitrateKbps) || 6000,
          display_ice_servers: trimmedIce ? [{ urls: [trimmedIce] }] : [],
        }),
      });
      await refreshInitialData();
      onFlash?.(t('settings.computer.saved'));
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="space-y-6">
      <div className="flex items-start justify-between gap-4">
        <div>
          <h2 className="text-base font-semibold flex items-center gap-2">
            <Monitor size={18} className="text-accent" />
            {t('settings.computer.title')}
          </h2>
          <p className="text-xs text-ink-muted mt-1">{t('settings.computer.desc')}</p>
        </div>
        <button
          type="button"
          onClick={() => void handleSave()}
          disabled={saving}
          className="px-3 py-1.5 rounded-lg bg-accent text-white text-xs font-medium disabled:opacity-50"
        >
          {saving ? '...' : t('common.save')}
        </button>
      </div>

      {/* Main settings card */}
      <div className="rounded-xl border border-border bg-surface-elevated p-4 space-y-4 text-xs">
        <label className="flex items-center justify-between gap-4 cursor-pointer">
          <div>
            <div className="font-medium text-ink">{t('settings.computer.enable')}</div>
            <div className="text-ink-muted">{t('settings.computer.enableDesc')}</div>
          </div>
          <input
            type="checkbox"
            checked={enabled}
            onChange={(e) => setEnabled(e.target.checked)}
            className="h-4 w-4 accent-accent"
          />
        </label>

        <label className="flex items-center justify-between gap-4 pt-2 border-t border-border cursor-pointer">
          <div>
            <div className="font-medium text-ink">{t('settings.computer.browserWebRTC')}</div>
            <div className="text-ink-muted">{t('settings.computer.browserWebRTCDesc')}</div>
          </div>
          <input
            type="checkbox"
            checked={browserWebRTC}
            onChange={(e) => setBrowserWebRTC(e.target.checked)}
            className="h-4 w-4 accent-accent"
          />
        </label>

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4 pt-2 border-t border-border">
          <label className="space-y-1">
            <span className="font-medium text-ink">{t('settings.computer.codec')}</span>
            <select
              value={codec}
              onChange={(e) => setCodec(e.target.value)}
              className="w-full rounded-lg border border-border bg-surface px-2.5 py-1.5 text-xs"
            >
              <option value="auto">{t('settings.computer.codecAuto')}</option>
              <option value="h264">H.264 (AVC)</option>
              <option value="h265">H.265 (HEVC)</option>
              <option value="av1">AV1</option>
            </select>
          </label>

          <label className="space-y-1">
            <span className="font-medium text-ink">{t('settings.computer.maxFps')}</span>
            <select
              value={maxFPS}
              onChange={(e) => setMaxFPS(Number(e.target.value))}
              className="w-full rounded-lg border border-border bg-surface px-2.5 py-1.5 text-xs"
            >
              <option value={30}>30 FPS</option>
              <option value={60}>60 FPS</option>
            </select>
          </label>

          <label className="space-y-1">
            <span className="font-medium text-ink">{t('settings.computer.maxBitrate')}</span>
            <input
              type="number"
              min={500}
              max={25000}
              step={500}
              value={maxBitrateKbps}
              onChange={(e) => setMaxBitrateKbps(Number(e.target.value))}
              className="w-full rounded-lg border border-border bg-surface px-2.5 py-1.5 text-xs"
            />
          </label>

          <label className="space-y-1">
            <span className="font-medium text-ink">{t('settings.computer.iceServer')}</span>
            <input
              type="text"
              value={iceURL}
              onChange={(e) => setIceURL(e.target.value)}
              placeholder="stun:stun.l.google.com:19302"
              className="w-full rounded-lg border border-border bg-surface px-2.5 py-1.5 text-xs font-mono"
            />
          </label>
        </div>

        <label className="flex items-center justify-between gap-4 pt-2 border-t border-border cursor-pointer">
          <div>
            <div className="font-medium text-ink">{t('settings.computer.autoScreenshot')}</div>
            <div className="text-ink-muted">{t('settings.computer.autoScreenshotDesc')}</div>
          </div>
          <input
            type="checkbox"
            checked={autoScreenshot}
            onChange={(e) => setAutoScreenshot(e.target.checked)}
            className="h-4 w-4 accent-accent"
          />
        </label>
      </div>

      {/* Runner Display / NexDisplay.app Probe Status */}
      <div className="rounded-xl border border-border bg-surface-elevated p-4 space-y-3 text-xs">
        <div className="font-medium text-ink">{t('settings.computer.runnerStatus')}</div>
        {onlineRunners.length === 0 ? (
          <div className="text-ink-muted">{t('settings.computer.noOnlineRunners')}</div>
        ) : (
          <div className="space-y-2">
            {onlineRunners.map((r) => {
              const probe = computerProbes[r.id];
              const runnerOS = (probe?.platform || r.os || '').toLowerCase();
              const isMacOS = runnerOS === 'darwin' || runnerOS === 'macos';
              const isReady = isMacOS
                ? Boolean(probe?.available && probe.permissions.screen_recording && probe.permissions.accessibility)
                : Boolean(probe?.available);
              return (
                <div
                  key={r.id}
                  className="flex items-center justify-between gap-3 rounded-lg border border-border bg-surface px-3 py-2"
                >
                  <div className="min-w-0 space-y-1">
                    <div className="font-medium flex items-center gap-2 flex-wrap">
                      <span>{r.name || r.id}</span>
                      {runnerOS && (
                        <span className="px-1.5 py-0.5 rounded bg-surface-elevated border border-border font-mono text-[10px] text-ink-muted">
                          {runnerOS}/{probe?.arch || r.arch || ''}
                        </span>
                      )}
                      {isReady ? (
                        <span className="inline-flex items-center gap-1 text-emerald-500 text-[11px]">
                          <CheckCircle2 size={12} /> {t('settings.computer.statusReady')}
                        </span>
                      ) : (
                        <span className="inline-flex items-center gap-1 text-amber-500 text-[11px]">
                          <AlertTriangle size={12} /> {probe?.message || t('settings.computer.statusNotReady')}
                        </span>
                      )}
                      {probe?.backend && (
                        <span className="px-1.5 py-0.5 rounded bg-surface-elevated border border-border font-mono text-[10px] text-ink-muted">
                          {probe.backend}
                        </span>
                      )}
                      {probe?.has_gpu && (
                        <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded bg-emerald-500/10 text-emerald-500 text-[10px]">
                          <Cpu size={10} /> GPU
                        </span>
                      )}
                    </div>
                    {probe && (
                      <div className="text-[11px] text-ink-muted flex flex-wrap gap-3">
                        {isMacOS && (
                          <>
                            <span>
                              {t('settings.computer.permScreen')}: {probe.permissions.screen_recording ? 'OK' : 'Missing'}
                            </span>
                            <span>
                              {t('settings.computer.permAccessibility')}: {probe.permissions.accessibility ? 'OK' : 'Missing'}
                            </span>
                          </>
                        )}
                        {probe.codecs && probe.codecs.length > 0 && (
                          <span>
                            Codecs: {probe.codecs.map((c) => `${c.codec.toUpperCase()}(${c.accel === 'hardware' ? 'HW' : 'SW'})`).join(', ')}
                          </span>
                        )}
                        {probe.displays && probe.displays.length > 0 && (
                          <span>
                            {t('settings.computer.displays')}: {probe.displays.length}
                          </span>
                        )}
                        {!isReady && probe.install_hint && (
                          <span className="w-full text-[11px] text-ink-muted/90 font-mono">
                            {probe.install_hint}
                          </span>
                        )}
                      </div>
                    )}
                  </div>
                  <div className="flex items-center gap-1.5 shrink-0">
                    {!isMacOS && !isReady && (
                      <button
                        type="button"
                        disabled={installingId === r.id}
                        onClick={async () => {
                          setInstallingId(r.id);
                          try {
                            await installRunnerDisplay(r.id, prefs?.display_download_mirror);
                          } finally {
                            setInstallingId(null);
                          }
                        }}
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md border border-accent/40 bg-accent/10 text-accent text-[11px] hover:bg-accent/20 disabled:opacity-50"
                      >
                        <Download size={12} className={installingId === r.id ? 'animate-pulse' : ''} />
                        {installingId === r.id ? t('settings.computer.installing') : t('settings.computer.install')}
                      </button>
                    )}
                    <button
                      type="button"
                      disabled={probingId === r.id}
                      onClick={async () => {
                        setProbingId(r.id);
                        try {
                          await probeRunnerComputer(r.id);
                        } finally {
                          setProbingId(null);
                        }
                      }}
                      className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md border border-border text-[11px] hover:bg-surface-elevated"
                    >
                      <RefreshCw size={12} className={probingId === r.id ? 'animate-spin' : ''} />
                      {t('settings.computer.probe')}
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
}
