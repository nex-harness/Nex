import React, { useEffect, useState } from 'react';
import { Monitor, RefreshCw, CheckCircle2, AlertTriangle } from 'lucide-react';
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

  const [enabled, setEnabled] = useState(Boolean(prefs?.computer_enabled));
  const [mode, setMode] = useState(prefs?.computer_mode || 'companion');
  const [maxLongEdge, setMaxLongEdge] = useState(prefs?.computer_max_long_edge || 1280);
  const [autoScreenshot, setAutoScreenshot] = useState(prefs?.computer_auto_screenshot ?? true);
  const [streamFPS, setStreamFPS] = useState(prefs?.computer_stream_fps || 4);
  const [streamQuality, setStreamQuality] = useState(prefs?.computer_stream_quality || 65);
  const [saving, setSaving] = useState(false);
  const [probingId, setProbingId] = useState<string | null>(null);

  useEffect(() => {
    if (!prefs) return;
    setEnabled(Boolean(prefs.computer_enabled));
    setMode(prefs.computer_mode || 'companion');
    setMaxLongEdge(prefs.computer_max_long_edge || 1280);
    setAutoScreenshot(prefs.computer_auto_screenshot ?? true);
    setStreamFPS(prefs.computer_stream_fps || 4);
    setStreamQuality(prefs.computer_stream_quality || 65);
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
      await apiFetch('/api/v1/preferences', {
        method: 'PUT',
        body: JSON.stringify({
          ...prefs,
          computer_enabled: enabled,
          computer_mode: mode,
          computer_max_long_edge: Number(maxLongEdge) || 1280,
          computer_auto_screenshot: autoScreenshot,
          computer_stream_fps: Number(streamFPS) || 4,
          computer_stream_quality: Number(streamQuality) || 65,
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

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4 pt-2 border-t border-border">
          <label className="space-y-1">
            <span className="font-medium text-ink">{t('settings.computer.mode')}</span>
            <select
              value={mode}
              onChange={(e) => setMode(e.target.value)}
              className="w-full rounded-lg border border-border bg-surface px-2.5 py-1.5 text-xs"
            >
              <option value="companion">{t('settings.computer.modeCompanion')}</option>
              <option value="host">{t('settings.computer.modeHost')}</option>
              <option value="sandbox">{t('settings.computer.modeSandbox')}</option>
            </select>
          </label>

          <label className="space-y-1">
            <span className="font-medium text-ink">{t('settings.computer.maxLongEdge')}</span>
            <input
              type="number"
              min={320}
              max={3840}
              value={maxLongEdge}
              onChange={(e) => setMaxLongEdge(Number(e.target.value))}
              className="w-full rounded-lg border border-border bg-surface px-2.5 py-1.5 text-xs"
            />
          </label>

          <label className="space-y-1">
            <span className="font-medium text-ink">{t('settings.computer.streamFps')}</span>
            <input
              type="number"
              min={1}
              max={15}
              value={streamFPS}
              onChange={(e) => setStreamFPS(Number(e.target.value))}
              className="w-full rounded-lg border border-border bg-surface px-2.5 py-1.5 text-xs"
            />
          </label>

          <label className="space-y-1">
            <span className="font-medium text-ink">{t('settings.computer.streamQuality')}</span>
            <input
              type="number"
              min={20}
              max={100}
              value={streamQuality}
              onChange={(e) => setStreamQuality(Number(e.target.value))}
              className="w-full rounded-lg border border-border bg-surface px-2.5 py-1.5 text-xs"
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

      {/* Runner Probe Status */}
      <div className="rounded-xl border border-border bg-surface-elevated p-4 space-y-3 text-xs">
        <div className="font-medium text-ink">{t('settings.computer.runnerStatus')}</div>
        {onlineRunners.length === 0 ? (
          <div className="text-ink-muted">{t('settings.computer.noOnlineRunners')}</div>
        ) : (
          <div className="space-y-2">
            {onlineRunners.map((r) => {
              const probe = computerProbes[r.id];
              return (
                <div
                  key={r.id}
                  className="flex items-center justify-between gap-3 rounded-lg border border-border bg-surface px-3 py-2"
                >
                  <div className="min-w-0 space-y-0.5">
                    <div className="font-medium flex items-center gap-2">
                      <span>{r.name || r.id}</span>
                      {probe?.companion_ready && probe.permissions.screen_recording && probe.permissions.accessibility ? (
                        <span className="inline-flex items-center gap-1 text-emerald-500 text-[11px]">
                          <CheckCircle2 size={12} /> {t('settings.computer.statusReady')}
                        </span>
                      ) : (
                        <span className="inline-flex items-center gap-1 text-amber-500 text-[11px]">
                          <AlertTriangle size={12} /> {probe?.message || t('settings.computer.statusNotReady')}
                        </span>
                      )}
                    </div>
                    {probe && (
                      <div className="text-[11px] text-ink-muted flex flex-wrap gap-3">
                        <span>
                          {t('settings.computer.permScreen')}: {probe.permissions.screen_recording ? 'OK' : 'Missing'}
                        </span>
                        <span>
                          {t('settings.computer.permAccessibility')}: {probe.permissions.accessibility ? 'OK' : 'Missing'}
                        </span>
                        {probe.displays && probe.displays.length > 0 && (
                          <span>
                            {t('settings.computer.displays')}: {probe.displays.length}
                          </span>
                        )}
                      </div>
                    )}
                  </div>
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
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
}
