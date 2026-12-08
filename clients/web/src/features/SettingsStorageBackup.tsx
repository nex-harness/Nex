import {
  AlertTriangle,
  Database,
  Download,
  Folder,
  HardDrive,
  Lock,
  RefreshCw,
  Sparkles,
  Upload,
} from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { apiErrorCode } from '../core/passwordPolicy';
import { apiFetch, apiFetchBlob, apiUploadForm } from '../core/protocol';
import { useNexStore } from '../core/store';
import type { StorageUsageSummary } from '../core/types';
import { hostBridge } from '../host/bridge';
import { formatMsg, type LocaleCode, type MessageKey } from '../i18n/messages';
import {
  SectionHeading,
  SettingsGroupCard,
  SettingsRow,
  settingsInputClass,
  Toggle,
} from './SettingsPage';

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let idx = 0;
  let val = bytes;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx++;
  }
  const fixed = idx === 0 ? 0 : val >= 100 ? 0 : val >= 10 ? 1 : 2;
  return `${val.toFixed(fixed)} ${units[idx]}`;
}

const BACKUP_ERROR_KEYS: Record<string, MessageKey> = {
  backup_password_required: 'settings.storage.errPasswordRequired',
  backup_wrong_password: 'settings.storage.errWrongPassword',
  backup_invalid_archive: 'settings.storage.errInvalidArchive',
  backup_busy: 'settings.storage.errBusy',
};

function backupErrorMessage(locale: LocaleCode, err: unknown): string {
  const code = apiErrorCode(err);
  const key = BACKUP_ERROR_KEYS[code];
  if (key) return formatMsg(locale, key);
  return err instanceof Error ? err.message : String(err ?? '');
}

function defaultBackupFilename(): string {
  const d = new Date();
  const pad = (n: number) => String(n).padStart(2, '0');
  const stamp = `${d.getUTCFullYear()}${pad(d.getUTCMonth() + 1)}${pad(d.getUTCDate())}-${pad(d.getUTCHours())}${pad(d.getUTCMinutes())}${pad(d.getUTCSeconds())}`;
  return `nex-backup-${stamp}.tar.gz`;
}

interface StorageOptimizeResult {
  microcompact_events_compacted: number;
  microcompact_bytes_saved: number;
  telemetry_blobs_deduplicated: number;
  trace_blobs_sanitized: number;
  trace_bytes_saved: number;
  outbox_rows_deleted: number;
  orphan_blobs_deleted: number;
  orphan_blob_bytes_freed: number;
  total_bytes_before: number;
  total_bytes_after: number;
  reclaimed_bytes: number;
}

interface StorageOptimizeResponse {
  server: StorageOptimizeResult;
  runners?: Array<{
    runner_id: string;
    result?: StorageOptimizeResult;
    error?: string;
  }>;
  usage?: StorageUsageSummary;
}

export function SettingsStorageBackupSection({ onFlash }: { onFlash: (msg: string) => void }) {
  const { locale, refreshInitialData, checkAuthStatus } = useNexStore();

  const [usage, setUsage] = useState<StorageUsageSummary | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadErr, setLoadErr] = useState('');

  // Optimize state
  const [includeRunnersOptimize, setIncludeRunnersOptimize] = useState(true);
  const [optimizing, setOptimizing] = useState(false);
  const [optimizeErr, setOptimizeErr] = useState('');
  const [optimizeReport, setOptimizeReport] = useState<StorageOptimizeResponse | null>(null);

  // Export state
  const [includeBlobs, setIncludeBlobs] = useState(true);
  const [exportPassword, setExportPassword] = useState('');
  const [exportPasswordConfirm, setExportPasswordConfirm] = useState('');
  const [exporting, setExporting] = useState(false);
  const [exportErr, setExportErr] = useState('');

  // Import state
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const [selectedFile, setSelectedFile] = useState<File | null>(null);
  const [importPassword, setImportPassword] = useState('');
  const [importing, setImporting] = useState(false);
  const [importErr, setImportErr] = useState('');
  const [confirmOpen, setConfirmOpen] = useState(false);

  const loadUsage = useCallback(async () => {
    setLoading(true);
    setLoadErr('');
    try {
      const res = await apiFetch<StorageUsageSummary>('/api/v1/storage/usage');
      setUsage(res);
    } catch (err) {
      setLoadErr(err instanceof Error ? err.message : String(err ?? ''));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadUsage();
  }, [loadUsage]);

  const handleOptimize = async () => {
    setOptimizeErr('');
    setOptimizing(true);
    try {
      const res = await apiFetch<StorageOptimizeResponse>('/api/v1/storage/optimize', {
        method: 'POST',
        body: JSON.stringify({ include_runners: includeRunnersOptimize }),
      });
      setOptimizeReport(res);
      if (res.usage) {
        setUsage(res.usage);
      } else {
        await loadUsage();
      }
      const runners = res.runners || [];
      const runnerSaved = runners.reduce((sum, r) => sum + (r.result?.reclaimed_bytes ?? 0), 0);
      if (runners.length > 0) {
        onFlash(
          formatMsg(locale, 'settings.storage.optimizeDoneWithRunners', {
            saved: formatBytes(res.server.reclaimed_bytes),
            runnerSaved: formatBytes(runnerSaved),
            runnerCount: runners.length,
          }),
        );
      } else {
        onFlash(
          formatMsg(locale, 'settings.storage.optimizeDone', {
            saved: formatBytes(res.server.reclaimed_bytes),
          }),
        );
      }
    } catch (err) {
      setOptimizeErr(backupErrorMessage(locale, err));
    } finally {
      setOptimizing(false);
    }
  };

  const handleExport = async () => {
    setExportErr('');
    if (exportPassword && exportPassword !== exportPasswordConfirm) {
      setExportErr(formatMsg(locale, 'settings.storage.exportPasswordsMismatch'));
      return;
    }
    setExporting(true);
    try {
      const fallbackName = defaultBackupFilename();
      const nativeResult = await hostBridge.exportBackupToFile(
        fallbackName,
        exportPassword,
        includeBlobs,
      );
      if (nativeResult.handled) {
        if (!nativeResult.cancelled) {
          onFlash(formatMsg(locale, 'settings.storage.exportDone'));
          setExportPassword('');
          setExportPasswordConfirm('');
        }
        return;
      }

      const { blob, filename } = await apiFetchBlob('/api/v1/backup/export', {
        method: 'POST',
        body: JSON.stringify({
          password: exportPassword,
          include_blobs: includeBlobs,
        }),
      });
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = filename || fallbackName;
      document.body.appendChild(a);
      a.click();
      a.remove();
      URL.revokeObjectURL(url);

      onFlash(formatMsg(locale, 'settings.storage.exportDone'));
      setExportPassword('');
      setExportPasswordConfirm('');
    } catch (err) {
      setExportErr(backupErrorMessage(locale, err));
    } finally {
      setExporting(false);
    }
  };

  const handleImportConfirm = async () => {
    if (!selectedFile) return;
    setImportErr('');
    setImporting(true);
    try {
      const form = new FormData();
      form.append('file', selectedFile, selectedFile.name);
      if (importPassword) {
        form.append('password', importPassword);
      }
      const res = await apiUploadForm<{
        ok: boolean;
        encrypted?: boolean;
        reauth_required?: boolean;
        storage?: StorageUsageSummary;
      }>('/api/v1/backup/import', form);

      setConfirmOpen(false);
      setSelectedFile(null);
      setImportPassword('');
      if (fileInputRef.current) {
        fileInputRef.current.value = '';
      }
      if (res.storage) {
        setUsage(res.storage);
      } else {
        void loadUsage();
      }

      if (res.reauth_required) {
        onFlash(formatMsg(locale, 'settings.storage.importDoneReauth'));
        await checkAuthStatus();
      } else {
        onFlash(formatMsg(locale, 'settings.storage.importDone'));
        await refreshInitialData();
      }
    } catch (err) {
      setImportErr(backupErrorMessage(locale, err));
      setConfirmOpen(false);
    } finally {
      setImporting(false);
    }
  };

  const totalBytes = usage?.total_bytes ?? 0;
  const maxWorkspaceBytes = Math.max(
    1,
    ...(usage?.workspaces || []).map((w) => w.total_bytes),
  );

  const overallSegments = usage
    ? [
        {
          id: 'main',
          label: formatMsg(locale, 'settings.storage.mainDb'),
          bytes: usage.main_db_bytes,
          barClass: 'bg-primary',
          dotClass: 'bg-primary',
        },
        {
          id: 'archive',
          label: formatMsg(locale, 'settings.storage.archiveDb'),
          bytes: usage.archive_db_bytes,
          barClass: 'bg-brand-blue',
          dotClass: 'bg-brand-blue',
        },
        {
          id: 'blobs',
          label: formatMsg(locale, 'settings.storage.blobs', { count: usage.blobs_count }),
          bytes: usage.blobs_bytes,
          barClass: 'bg-success',
          dotClass: 'bg-success',
        },
        {
          id: 'other',
          label: formatMsg(locale, 'settings.storage.otherFiles'),
          bytes: usage.other_bytes,
          barClass: 'bg-foreground-subtlest',
          dotClass: 'bg-foreground-subtlest',
        },
      ]
    : [];

  return (
    <div data-testid="settings-storage-backup" className="space-y-6">
      {/* Overall storage usage */}
      <div className="flex items-center justify-between gap-3">
        <SectionHeading
          title={formatMsg(locale, 'settings.storage.overviewHeading')}
          description={formatMsg(locale, 'settings.storage.overviewDesc')}
        />
        <button
          type="button"
          data-testid="storage-refresh-btn"
          disabled={loading}
          onClick={() => void loadUsage()}
          className="inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-ui-xs font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
        >
          <RefreshCw className={`size-3.5 ${loading ? 'animate-spin' : ''}`} />
          <span>{formatMsg(locale, 'settings.storage.refresh')}</span>
        </button>
      </div>

      {loadErr && (
        <div className="rounded-xl border border-destructive/30 bg-destructive-surface px-4 py-3 text-ui-sm text-destructive-surface-fg">
          {loadErr}
        </div>
      )}

      <SettingsGroupCard>
        <div className="space-y-4 px-5 py-4">
          <div className="flex flex-wrap items-baseline justify-between gap-2">
            <div className="flex items-center gap-2">
              <HardDrive className="size-4 text-foreground-subtle" />
              <span className="text-ui-sm font-medium text-foreground-subtle">
                {formatMsg(locale, 'settings.storage.totalUsed')}
              </span>
            </div>
            <div
              data-testid="storage-total-bytes"
              className="font-mono text-2xl font-semibold tabular-nums text-foreground"
            >
              {usage ? formatBytes(usage.total_bytes) : '—'}
            </div>
          </div>

          {/* Stacked breakdown bar */}
          <div className="flex h-2.5 w-full overflow-hidden rounded-full bg-surface">
            {totalBytes > 0 &&
              overallSegments.map((seg) => {
                const pct = (seg.bytes / totalBytes) * 100;
                if (pct <= 0) return null;
                return (
                  <div
                    key={seg.id}
                    style={{ width: `${Math.max(pct, 1.5)}%` }}
                    title={`${seg.label}: ${formatBytes(seg.bytes)}`}
                    className={`${seg.barClass} h-full transition-all`}
                  />
                );
              })}
          </div>

          {/* 4 breakdown tiles */}
          <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
            {overallSegments.map((seg) => (
              <div
                key={seg.id}
                data-testid={`storage-segment-${seg.id}`}
                className="rounded-xl border border-border bg-surface/60 px-3 py-2.5"
              >
                <div className="flex items-center gap-1.5 text-ui-xs text-foreground-subtle">
                  <span className={`inline-block size-2 rounded-full ${seg.dotClass}`} />
                  <span className="truncate">{seg.label}</span>
                </div>
                <div className="mt-1 font-mono text-ui-base font-semibold tabular-nums text-foreground">
                  {formatBytes(seg.bytes)}
                </div>
              </div>
            ))}
          </div>

          {usage && (
            <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border pt-3 text-ui-xs text-foreground-subtlest">
              <span>
                {formatMsg(locale, 'settings.storage.sessionCounts', {
                  active: usage.active_session_count,
                  archived: usage.archive_session_count,
                })}
              </span>
              <span className="truncate font-mono" title={usage.data_dir}>
                {usage.data_dir}
              </span>
            </div>
          )}
        </div>
      </SettingsGroupCard>

      {/* Per-workspace storage breakdown */}
      <SectionHeading
        title={formatMsg(locale, 'settings.storage.workspacesHeading')}
        description={formatMsg(locale, 'settings.storage.workspacesDesc')}
      />

      <SettingsGroupCard>
        <div data-testid="storage-workspace-list" className="divide-y divide-border">
          {!usage || usage.workspaces.length === 0 ? (
            <div className="px-5 py-8 text-center text-ui-sm text-foreground-subtlest">
              {loading
                ? formatMsg(locale, 'settings.storage.loading')
                : formatMsg(locale, 'settings.storage.noWorkspaces')}
            </div>
          ) : (
            usage.workspaces.map((ws) => {
              const pct = Math.max(2, Math.round((ws.total_bytes / maxWorkspaceBytes) * 100));
              const displayName =
                ws.workspace_path || formatMsg(locale, 'settings.storage.unassignedWorkspace');
              return (
                <div
                  key={ws.workspace_path || '__none__'}
                  data-testid="storage-workspace-row"
                  className="space-y-2 px-5 py-3.5"
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex min-w-0 items-center gap-2">
                      <Folder className="size-4 shrink-0 text-foreground-subtle" />
                      <span
                        className="truncate font-mono text-ui-sm font-medium text-foreground"
                        title={displayName}
                      >
                        {displayName}
                      </span>
                    </div>
                    <span className="shrink-0 font-mono text-ui-sm font-semibold tabular-nums text-foreground">
                      {formatBytes(ws.total_bytes)}
                    </span>
                  </div>
                  <div className="h-1.5 w-full overflow-hidden rounded-full bg-surface">
                    <div
                      className="h-full rounded-full bg-primary/80 transition-all"
                      style={{ width: `${pct}%` }}
                    />
                  </div>
                  <div className="flex flex-wrap gap-x-4 gap-y-1 text-ui-xs text-foreground-subtle">
                    <span>
                      {formatMsg(locale, 'settings.storage.wsSessions', {
                        active: ws.active_session_count,
                        archived: ws.archive_session_count,
                      })}
                    </span>
                    <span>
                      {formatMsg(locale, 'settings.storage.wsEvents', { count: ws.event_count })}
                    </span>
                    <span>
                      {formatMsg(locale, 'settings.storage.wsHot', {
                        size: formatBytes(ws.active_data_bytes),
                      })}
                    </span>
                    {ws.archive_data_bytes > 0 && (
                      <span>
                        {formatMsg(locale, 'settings.storage.wsArchive', {
                          size: formatBytes(ws.archive_data_bytes),
                        })}
                      </span>
                    )}
                    {ws.blob_bytes > 0 && (
                      <span>
                        {formatMsg(locale, 'settings.storage.wsBlobs', {
                          size: formatBytes(ws.blob_bytes),
                          count: ws.blob_count,
                        })}
                      </span>
                    )}
                  </div>
                </div>
              );
            })
          )}
        </div>
      </SettingsGroupCard>

      {/* Lossless storage optimization */}
      <SectionHeading
        title={formatMsg(locale, 'settings.storage.optimizeHeading')}
        description={formatMsg(locale, 'settings.storage.optimizeDesc')}
      />

      <SettingsGroupCard>
        <SettingsRow
          label={formatMsg(locale, 'settings.storage.optimizeIncludeRunners')}
          description={formatMsg(locale, 'settings.storage.optimizeIncludeRunnersDesc')}
        >
          <Toggle
            checked={includeRunnersOptimize}
            onChange={setIncludeRunnersOptimize}
            testId="storage-optimize-include-runners"
          />
        </SettingsRow>
        <div className="space-y-3 border-t border-border px-5 py-3.5">
          {optimizeErr && (
            <div className="rounded-lg border border-destructive/30 bg-destructive-surface px-3 py-2 text-ui-xs text-destructive-surface-fg">
              {optimizeErr}
            </div>
          )}
          {optimizeReport && (
            <div
              data-testid="storage-optimize-report"
              className="space-y-1.5 rounded-lg border border-border bg-surface/60 px-3.5 py-2.5 text-ui-xs text-foreground-subtle"
            >
              <div className="font-medium text-foreground">
                {formatMsg(locale, 'settings.storage.optimizeSummary', {
                  saved: formatBytes(optimizeReport.server.reclaimed_bytes),
                  before: formatBytes(optimizeReport.server.total_bytes_before),
                  after: formatBytes(optimizeReport.server.total_bytes_after),
                  microcompacts: optimizeReport.server.microcompact_events_compacted,
                  traces: optimizeReport.server.trace_blobs_sanitized,
                  orphans: optimizeReport.server.orphan_blobs_deleted,
                })}
              </div>
              {optimizeReport.runners && optimizeReport.runners.length > 0 && (
                <div className="space-y-0.5 pt-0.5 font-mono text-ui-xs text-foreground-subtlest">
                  {optimizeReport.runners.map((r) => (
                    <div key={r.runner_id}>
                      {r.error
                        ? formatMsg(locale, 'settings.storage.optimizeRunnerError', {
                            runnerId: r.runner_id,
                            error: r.error,
                          })
                        : formatMsg(locale, 'settings.storage.optimizeRunnerRow', {
                            runnerId: r.runner_id,
                            saved: formatBytes(r.result?.reclaimed_bytes ?? 0),
                            orphans: r.result?.orphan_blobs_deleted ?? 0,
                          })}
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}
          <div className="flex items-center justify-end">
            <button
              type="button"
              data-testid="storage-optimize-btn"
              disabled={optimizing}
              onClick={() => void handleOptimize()}
              className="inline-flex h-9 items-center gap-2 rounded-lg border border-border bg-card px-4 text-ui-sm font-medium text-foreground transition-colors hover:bg-hover disabled:opacity-50"
            >
              <Sparkles className={`size-4 ${optimizing ? 'animate-pulse' : ''}`} />
              <span>
                {optimizing
                  ? formatMsg(locale, 'settings.storage.optimizing')
                  : formatMsg(locale, 'settings.storage.optimizeBtn')}
              </span>
            </button>
          </div>
        </div>
      </SettingsGroupCard>

      {/* Backup export */}
      <SectionHeading
        title={formatMsg(locale, 'settings.storage.exportHeading')}
        description={formatMsg(locale, 'settings.storage.exportDesc')}
      />

      <SettingsGroupCard>
        <SettingsRow
          label={formatMsg(locale, 'settings.storage.includeBlobs')}
          description={formatMsg(locale, 'settings.storage.includeBlobsDesc')}
        >
          <Toggle
            testId="backup-include-blobs-toggle"
            checked={includeBlobs}
            onChange={setIncludeBlobs}
            label={formatMsg(locale, 'settings.storage.includeBlobs')}
          />
        </SettingsRow>

        <div className="space-y-3 px-5 py-4">
          <div className="flex items-center gap-2 text-ui-sm font-medium text-foreground">
            <Lock className="size-4 text-foreground-subtle" />
            <span>{formatMsg(locale, 'settings.storage.exportPasswordTitle')}</span>
          </div>
          <p className="text-ui-xs leading-relaxed text-foreground-subtle">
            {formatMsg(locale, 'settings.storage.exportPasswordDesc')}
          </p>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <label className="block space-y-1">
              <span className="text-ui-xs text-foreground-subtle">
                {formatMsg(locale, 'settings.storage.passwordOptional')}
              </span>
              <input
                type="password"
                data-testid="backup-export-password"
                value={exportPassword}
                onChange={(e) => setExportPassword(e.target.value)}
                placeholder={formatMsg(locale, 'settings.storage.passwordPlaceholder')}
                className={settingsInputClass}
              />
            </label>
            <label className="block space-y-1">
              <span className="text-ui-xs text-foreground-subtle">
                {formatMsg(locale, 'settings.storage.confirmPassword')}
              </span>
              <input
                type="password"
                data-testid="backup-export-password-confirm"
                value={exportPasswordConfirm}
                onChange={(e) => setExportPasswordConfirm(e.target.value)}
                placeholder={formatMsg(locale, 'settings.storage.confirmPasswordPlaceholder')}
                disabled={!exportPassword}
                className={settingsInputClass}
              />
            </label>
          </div>
          {exportErr && (
            <p data-testid="backup-export-error" className="text-ui-xs text-destructive">
              {exportErr}
            </p>
          )}
          <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
            <span className="text-ui-xs text-foreground-subtlest">
              {exportPassword
                ? formatMsg(locale, 'settings.storage.willEncrypt')
                : formatMsg(locale, 'settings.storage.willExportPlain')}
            </span>
            <button
              type="button"
              data-testid="backup-export-btn"
              disabled={exporting}
              onClick={() => void handleExport()}
              className="inline-flex h-9 items-center gap-1.5 rounded-lg bg-foreground px-4 text-ui-sm font-medium text-background transition-opacity hover:opacity-90 disabled:opacity-45"
            >
              <Download className="size-4" />
              <span>
                {exporting
                  ? formatMsg(locale, 'settings.storage.exporting')
                  : formatMsg(locale, 'settings.storage.exportBtn')}
              </span>
            </button>
          </div>
        </div>
      </SettingsGroupCard>

      {/* Backup import */}
      <SectionHeading
        title={formatMsg(locale, 'settings.storage.importHeading')}
        description={formatMsg(locale, 'settings.storage.importDesc')}
      />

      <SettingsGroupCard>
        <div className="space-y-4 px-5 py-4">
          <div className="flex items-start gap-2.5 rounded-xl border border-warning/30 bg-warning/10 px-3.5 py-2.5 text-ui-xs text-foreground">
            <AlertTriangle className="mt-0.5 size-4 shrink-0 text-warning" />
            <span>{formatMsg(locale, 'settings.storage.importWarning')}</span>
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <label className="block space-y-1">
              <span className="text-ui-xs text-foreground-subtle">
                {formatMsg(locale, 'settings.storage.selectArchive')}
              </span>
              <input
                ref={fileInputRef}
                type="file"
                accept=".tar.gz,.tgz,application/gzip,application/x-gzip"
                data-testid="backup-import-file"
                onChange={(e) => {
                  setImportErr('');
                  setConfirmOpen(false);
                  setSelectedFile(e.target.files?.[0] ?? null);
                }}
                className="block w-full rounded-lg border border-border bg-input px-3 py-1.5 text-ui-xs text-foreground file:mr-3 file:rounded-md file:border-0 file:bg-surface file:px-2.5 file:py-1 file:text-ui-xs file:font-medium file:text-foreground hover:file:bg-hover"
              />
            </label>
            <label className="block space-y-1">
              <span className="text-ui-xs text-foreground-subtle">
                {formatMsg(locale, 'settings.storage.importPassword')}
              </span>
              <input
                type="password"
                data-testid="backup-import-password"
                value={importPassword}
                onChange={(e) => setImportPassword(e.target.value)}
                placeholder={formatMsg(locale, 'settings.storage.importPasswordPlaceholder')}
                className={settingsInputClass}
              />
            </label>
          </div>

          {selectedFile && (
            <div className="flex items-center gap-2 text-ui-xs text-foreground-subtle">
              <Database className="size-3.5" />
              <span className="truncate font-mono">{selectedFile.name}</span>
              <span>({formatBytes(selectedFile.size)})</span>
            </div>
          )}

          {importErr && (
            <p data-testid="backup-import-error" className="text-ui-xs text-destructive">
              {importErr}
            </p>
          )}

          <div className="flex flex-wrap items-center justify-end gap-2">
            {!confirmOpen ? (
              <button
                type="button"
                data-testid="backup-import-btn"
                disabled={!selectedFile || importing}
                onClick={() => {
                  setImportErr('');
                  setConfirmOpen(true);
                }}
                className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-destructive/40 bg-destructive-surface px-4 text-ui-sm font-medium text-destructive-surface-fg transition-opacity hover:opacity-90 disabled:opacity-45"
              >
                <Upload className="size-4" />
                <span>{formatMsg(locale, 'settings.storage.importBtn')}</span>
              </button>
            ) : (
              <>
                <span className="mr-auto text-ui-xs font-medium text-destructive">
                  {formatMsg(locale, 'settings.storage.confirmPrompt')}
                </span>
                <button
                  type="button"
                  disabled={importing}
                  onClick={() => setConfirmOpen(false)}
                  className="h-9 rounded-lg border border-border bg-card px-3 text-ui-sm text-foreground hover:bg-hover disabled:opacity-50"
                >
                  {formatMsg(locale, 'common.cancel')}
                </button>
                <button
                  type="button"
                  data-testid="backup-import-confirm-btn"
                  disabled={importing}
                  onClick={() => void handleImportConfirm()}
                  className="inline-flex h-9 items-center gap-1.5 rounded-lg bg-destructive px-4 text-ui-sm font-medium text-white transition-opacity hover:opacity-90 disabled:opacity-50"
                >
                  <Upload className="size-4" />
                  <span>
                    {importing
                      ? formatMsg(locale, 'settings.storage.importing')
                      : formatMsg(locale, 'settings.storage.confirmImportBtn')}
                  </span>
                </button>
              </>
            )}
          </div>
        </div>
      </SettingsGroupCard>
    </div>
  );
}
