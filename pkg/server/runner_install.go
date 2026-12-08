package server

import (
	"crypto/subtle"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// resolvePublicOrigin derives the HTTP(S) origin and corresponding WS(S) runner URL
// from the incoming request (respecting X-Forwarded-Proto / X-Forwarded-Host).
func resolvePublicOrigin(r *http.Request) (httpBase string, wsURL string) {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if fp := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); fp != "" {
		scheme = strings.ToLower(strings.Split(fp, ",")[0])
	}
	host := r.Host
	if fh := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); fh != "" {
		host = strings.TrimSpace(strings.Split(fh, ",")[0])
	}
	httpBase = fmt.Sprintf("%s://%s", scheme, host)
	wsScheme := "ws"
	if scheme == "https" {
		wsScheme = "wss"
	}
	wsURL = fmt.Sprintf("%s://%s/ws/runner", wsScheme, host)
	return httpBase, wsURL
}

func (s *Server) authorizeInstallScript(r *http.Request) (token string, ok bool) {
	qTok := strings.TrimSpace(r.URL.Query().Get("token"))
	pairingSecret, requireAuth := s.effectiveRunnerPairingSecret(r.Context())
	if !requireAuth || pairingSecret == "" {
		return qTok, true
	}
	if qTok != "" && subtle.ConstantTimeCompare([]byte(qTok), []byte(pairingSecret)) == 1 {
		return qTok, true
	}
	// Also allow authenticated web sessions
	if enabled, authOK := s.isRequestAuthenticated(r.Context(), r); enabled && authOK {
		return pairingSecret, true
	}
	return "", false
}

// handleRunnerInstallPS1 serves a zero-SSH PowerShell one-liner installer for Windows runners:
//
//	irm "https://<server>/api/v1/runners/install.ps1?token=<TOKEN>" | iex
func (s *Server) handleRunnerInstallPS1(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	tok, ok := s.authorizeInstallScript(r)
	if !ok {
		http.Error(w, "# unauthorized: valid ?token=<pairing_secret> is required\n", http.StatusUnauthorized)
		return
	}
	httpBase, wsURL := resolvePublicOrigin(r)
	dlURL := httpBase + "/api/v1/runners/binary/windows/amd64"
	if tok != "" {
		dlURL += "?token=" + url.QueryEscape(tok)
	}
	escPS := func(v string) string {
		return strings.ReplaceAll(v, "'", "''")
	}
	pairURI := strings.TrimSpace(r.URL.Query().Get("pair"))
	wantAdmin := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("admin")), "1") ||
		strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("admin")), "true")
	adminLiteral := "$false"
	if wantAdmin {
		adminLiteral = "$true"
	}

	script := fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$InstallDir = Join-Path $env:LOCALAPPDATA 'Nex'
$BinPath = Join-Path $InstallDir 'nex-runner.exe'
$DataDir = Join-Path $env:USERPROFILE '.nex-runner'
$WorkspaceDir = Join-Path $env:USERPROFILE 'NexWorkspace'
$ServerWS = '%s'
$DownloadURL = '%s'
$RunnerToken = '%s'
$PairURI = '%s'
$WantAdmin = %s

Write-Host "==> Installing Nex Runner into $InstallDir ..." -ForegroundColor Cyan
New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
New-Item -ItemType Directory -Force -Path $DataDir | Out-Null
New-Item -ItemType Directory -Force -Path $WorkspaceDir | Out-Null

# Stop any existing nex-runner process before replacing binary
Get-Process -Name 'nex-runner' -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
Start-Sleep -Milliseconds 300

Write-Host "==> Downloading nex-runner.exe ..." -ForegroundColor Cyan
Invoke-WebRequest -Uri $DownloadURL -OutFile $BinPath -UseBasicParsing

if ($PairURI) {
    $RunnerArgs = '-pair "' + $PairURI + '" -data-dir "' + $DataDir + '" -workspace "' + $WorkspaceDir + '" -no-uac'
} else {
    $RunnerArgs = '-server "' + $ServerWS + '" -data-dir "' + $DataDir + '" -workspace "' + $WorkspaceDir + '" -no-uac'
    if ($RunnerToken) {
        $RunnerArgs += ' -token "' + $RunnerToken + '"'
    }
}

$IsAdmin = ([Security.Principal.WindowsPrincipal] [Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
if ($WantAdmin -and -not $IsAdmin) {
    Write-Host "==> Elevating to Administrator (UAC) to register elevated tray auto-start ..." -ForegroundColor Cyan
    $TaskLines = @(
        '$ErrorActionPreference = ''Stop''',
        '$TaskName = ''NexRunner''',
        ('$Action = New-ScheduledTaskAction -Execute ''' + $BinPath.Replace('''', '''''') + ''' -Argument ''' + $RunnerArgs.Replace('''', '''''') + ''''),
        ('$Trigger = New-ScheduledTaskTrigger -AtLogOn -User ''' + $env:USERNAME.Replace('''', '''''') + ''''),
        ('$Principal = New-ScheduledTaskPrincipal -UserId ''' + $env:USERNAME.Replace('''', '''''') + ''' -LogonType Interactive -RunLevel Highest'),
        '$Settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit (New-TimeSpan -Days 3650) -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1)',
        'Register-ScheduledTask -TaskName $TaskName -Action $Action -Trigger $Trigger -Principal $Principal -Settings $Settings -Force | Out-Null',
        'Start-ScheduledTask -TaskName $TaskName'
    )
    $TmpPs1 = Join-Path $env:TEMP 'nex-runner-elevate.ps1'
    Set-Content -Path $TmpPs1 -Value ($TaskLines -join [Environment]::NewLine) -Encoding UTF8
    Start-Process -FilePath 'powershell.exe' -Verb RunAs -Wait -ArgumentList @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $TmpPs1)
    Remove-Item -Path $TmpPs1 -Force -ErrorAction SilentlyContinue
} elseif ($IsAdmin) {
    Write-Host "==> Registering Elevated Scheduled Task (Tray + Admin, auto-restart) ..." -ForegroundColor Cyan
    $TaskName = 'NexRunner'
    $Action = New-ScheduledTaskAction -Execute $BinPath -Argument $RunnerArgs
    $Trigger = New-ScheduledTaskTrigger -AtLogOn -User $env:USERNAME
    $Principal = New-ScheduledTaskPrincipal -UserId $env:USERNAME -LogonType Interactive -RunLevel Highest
    $Settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit (New-TimeSpan -Days 3650) -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1)
    Register-ScheduledTask -TaskName $TaskName -Action $Action -Trigger $Trigger -Principal $Principal -Settings $Settings -Force | Out-Null
    Start-ScheduledTask -TaskName $TaskName
} else {
    Write-Host "==> Registering Scheduled Task (Current User Logon, tray-only, auto-restart) ..." -ForegroundColor Cyan
    $TaskName = 'NexRunner'
    $Action = New-ScheduledTaskAction -Execute $BinPath -Argument $RunnerArgs
    $Trigger = New-ScheduledTaskTrigger -AtLogOn -User $env:USERNAME
    $Settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit (New-TimeSpan -Days 3650) -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1)
    Register-ScheduledTask -TaskName $TaskName -Action $Action -Trigger $Trigger -Settings $Settings -Force | Out-Null
    Start-ScheduledTask -TaskName $TaskName
}

# Create Start Menu shortcut so "Nex Runner" appears in Windows All Apps & Search
try {
    $StartMenuDir = [Environment]::GetFolderPath('Programs')
    $ShortcutPath = Join-Path $StartMenuDir 'Nex Runner.lnk'
    $WshShell = New-Object -ComObject WScript.Shell
    $Shortcut = $WshShell.CreateShortcut($ShortcutPath)
    $Shortcut.TargetPath = 'schtasks.exe'
    $Shortcut.Arguments = '/Run /TN NexRunner'
    $Shortcut.WorkingDirectory = $InstallDir
    $Shortcut.Description = 'Start Nex Runner in system tray'
    $Shortcut.WindowStyle = 7
    $Shortcut.IconLocation = "$BinPath,0"
    $Shortcut.Save()
    Write-Host "==> Added Start Menu shortcut: $ShortcutPath" -ForegroundColor Cyan
} catch {
    Write-Warning "Failed to create Start Menu shortcut: $_"
}

Write-Host "==> Nex Runner installed and started in system tray! Check Settings -> Runners in Nex." -ForegroundColor Green
`, escPS(wsURL), escPS(dlURL), escPS(tok), escPS(pairURI), adminLiteral)

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(script))
}

// handleRunnerInstallSH serves a zero-SSH POSIX shell one-liner installer for Linux/macOS runners:
//
//	curl -fsSL "https://<server>/api/v1/runners/install.sh?token=<TOKEN>" | sh
func (s *Server) handleRunnerInstallSH(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	tok, ok := s.authorizeInstallScript(r)
	if !ok {
		http.Error(w, "# unauthorized: valid ?token=<pairing_secret> is required\n", http.StatusUnauthorized)
		return
	}
	httpBase, wsURL := resolvePublicOrigin(r)
	pairURI := strings.TrimSpace(r.URL.Query().Get("pair"))
	tokQuery := ""
	runFlags := fmt.Sprintf("-server '%s'", strings.ReplaceAll(wsURL, "'", "'\"'\"'"))
	if tok != "" {
		tokQuery = "?token=" + url.QueryEscape(tok)
		runFlags += fmt.Sprintf(" -token '%s'", strings.ReplaceAll(tok, "'", "'\"'\"'"))
	}
	if pairURI != "" {
		runFlags = fmt.Sprintf("-pair '%s'", strings.ReplaceAll(pairURI, "'", "'\"'\"'"))
	}

	script := fmt.Sprintf(`#!/usr/bin/env sh
set -eu

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *) echo "Unsupported architecture: $ARCH" >&2; exit 1 ;;
esac

INSTALL_DIR="${HOME}/.local/bin"
DATA_DIR="${HOME}/.nex-runner"
WORKSPACE_DIR="${HOME}/NexWorkspace"
BIN_PATH="${INSTALL_DIR}/nex-runner"
DOWNLOAD_URL='%s/api/v1/runners/binary/'"${OS}"'/'"${ARCH}"'%s'

mkdir -p "$INSTALL_DIR" "$DATA_DIR" "$WORKSPACE_DIR"
echo "==> Downloading nex-runner (${OS}/${ARCH}) ..."
curl -fsSL "$DOWNLOAD_URL" -o "${BIN_PATH}.tmp"
chmod +x "${BIN_PATH}.tmp"
mv "${BIN_PATH}.tmp" "$BIN_PATH"

pkill -f "nex-runner.*-(server|pair)" 2>/dev/null || true
if [ "$OS" = "linux" ]; then
  # Supervised systemd user service + linger (fallback crontab @reboot) so it survives reboots.
  RUNNER_ID=''
  NAME=''
  BIN="$BIN_PATH"
  WORKSPACE="$WORKSPACE_DIR"
  INSTALL_DIR="$DATA_DIR"
  LOG_FILE="${DATA_DIR}/runner.log"
  PID_FILE="${DATA_DIR}/runner.pid"
  SERVER_WS=%s
  TOKEN=%s
  PAIR_URI=%s
  # Run in a subshell so the shared script's exit does not end this installer early.
  ( %s )
  echo "==> Nex Runner installed as a background service (log: ${DATA_DIR}/runner.log)"
else
  nohup "$BIN_PATH" %s -workspace "$WORKSPACE_DIR" -data-dir "$DATA_DIR" > "${DATA_DIR}/runner.log" 2>&1 &
  echo "==> Nex Runner started in background (log: ${DATA_DIR}/runner.log)"
fi
`, strings.ReplaceAll(httpBase, "'", "'\"'\"'"), tokQuery,
		shellQuote(wsURL), shellQuote(tok), shellQuote(pairURI), linuxRunnerServiceBody, runFlags)

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(script))
}
