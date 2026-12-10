package server

import (
	"encoding/base64"
	"fmt"
	"strings"
)

// linuxRunnerServiceVars are the inputs of linuxRunnerServiceBody. Values are emitted as POSIX shell
// assignments, either literally quoted (SSH deploy) or as shell expressions (install.sh one-liner).
type linuxRunnerServiceVars struct {
	RunnerID   string // optional; empty lets the runner use its persisted/generated ID
	Name       string // optional
	Bin        string
	DataDir    string
	Workspace  string // optional; empty = runner default (cwd)
	InstallDir string // holds runner.env, start-runner.sh
	LogFile    string
	PidFile    string
	ServerWS   string // ignored when PairURI or ListenAddr is set
	Token      string // ignored when PairURI is set
	PairURI    string // single-use nex://pair URI; consumed once via `nex-runner pair`
	ListenAddr string // Server -> Runner reverse-dial listen address (e.g. "0.0.0.0:18090")
	ServerFP   string // Server Ed25519 SHA-256 fingerprint pinned in -listen mode
}

// linuxRunnerServiceBody keeps a Linux runner alive and starts it at boot.
//
// Preferred: a systemd *user* unit (Restart=always) plus `loginctl enable-linger`, so the user's
// service manager starts at boot without a login and survives SSH logout. Connection secrets live in a
// chmod-600 EnvironmentFile instead of the command line. Without a usable user manager or linger it
// falls back to nohup + a crontab @reboot entry and prints a warning with the one-time fix.
//
// Prints "AUTOSTART=<mode>" and "STARTED_PID=<pid>" lines for the caller's deploy log.
const linuxRunnerServiceBody = `
UNIT="nex-runner${RUNNER_ID:+-$RUNNER_ID}.service"
UNIT_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"
ENV_FILE="$INSTALL_DIR/runner.env"
LAUNCHER="$INSTALL_DIR/start-runner.sh"
CRON_TAG="# nex-runner:${RUNNER_ID:-default}"
LINGER_DIR="${LINGER_DIR:-/var/lib/systemd/linger}"
USER_NAME="$(id -un)"
if [ -z "${XDG_RUNTIME_DIR:-}" ]; then XDG_RUNTIME_DIR="/run/user/$(id -u)"; export XDG_RUNTIME_DIR; fi

# Quoting helpers: systemd unit values (specifiers % and $ escaped), systemd/sh env values, sh words.
sdq() { printf '"%s"' "$(printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e 's/%/%%/g' -e 's/\$/$$/g')"; }
sdp() { printf '%s' "$1" | sed -e 's/%/%%/g'; }
envq() { printf '"%s"' "$(printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e 's/\$/\\$/g' -e 's/` + "`" + `/\\` + "`" + `/g')"; }
shq() { printf "'%s'" "$(printf '%s' "$1" | sed "s/'/'\\\\''/g")"; }
has_systemd_user() { command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; }
remove_cron_entry() {
  if command -v crontab >/dev/null 2>&1 && crontab -l 2>/dev/null | grep -qF "$CRON_TAG"; then
    crontab -l 2>/dev/null | grep -vF "$CRON_TAG" | crontab - 2>/dev/null || true
  fi
}

mkdir -p "$INSTALL_DIR" "$DATA_DIR"
WORK_DIR="${WORKSPACE:-$HOME/NexWorkspace}"
mkdir -p "$WORK_DIR"

# 1. Stop previous instances of this runner (our unit, legacy units for the same ID, pid file, strays)
if has_systemd_user; then
  systemctl --user stop "$UNIT" >/dev/null 2>&1 || true
  if [ -n "$RUNNER_ID" ] && [ -d "$UNIT_DIR" ]; then
    for f in "$UNIT_DIR"/nex-runner*.service; do
      [ -f "$f" ] || continue
      b="$(basename "$f")"
      [ "$b" = "$UNIT" ] && continue
      if grep -Eq -- "-id[ =]\"?$RUNNER_ID\"?( |\$)" "$f"; then
        echo "Removing legacy unit $b (same runner id $RUNNER_ID)"
        systemctl --user disable --now "$b" >/dev/null 2>&1 || true
        rm -f "$f" "$UNIT_DIR/default.target.wants/$b"
      fi
    done
  fi
fi
if [ -f "$PID_FILE" ]; then kill "$(cat "$PID_FILE")" 2>/dev/null || true; rm -f "$PID_FILE"; fi
if [ -n "$RUNNER_ID" ]; then pkill -f -- "-id $RUNNER_ID( |\$)" 2>/dev/null || true; fi
sleep 0.5

# 2. One-time pairing (pair URIs are single-use; the daemon then reuses the saved pairing)
if [ -n "$PAIR_URI" ]; then
  if [ -n "$NAME" ]; then "$BIN" pair "$PAIR_URI" -data-dir "$DATA_DIR" -name "$NAME"; else "$BIN" pair "$PAIR_URI" -data-dir "$DATA_DIR"; fi
fi

# 3. Environment file (secrets stay out of argv / unit file) with the user's login PATH for tools & MCP
LOGIN_PATH=""
if [ -n "${SHELL:-}" ] && [ -x "$SHELL" ]; then
  if command -v timeout >/dev/null 2>&1; then T="timeout 5"; else T=""; fi
  LOGIN_PATH="$($T "$SHELL" -ilc 'printf "\n__NEX_PATH__=%s\n" "$PATH"' 2>/dev/null </dev/null | sed -n 's/^__NEX_PATH__=//p' | tail -n 1 || true)"
fi
RUN_PATH="$HOME/.local/bin:${LOGIN_PATH:+$LOGIN_PATH:}/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
old_umask="$(umask)"; umask 077
{
  echo "# nex-runner connection settings (managed by Nex deploy; chmod 600)"
  if [ -n "$RUNNER_ID" ]; then echo "NEX_RUNNER_ID=$(envq "$RUNNER_ID")"; fi
  if [ -n "$NAME" ]; then echo "NEX_RUNNER_NAME=$(envq "$NAME")"; fi
  if [ -n "$LISTEN_ADDR" ]; then
    echo "NEX_RUNNER_LISTEN=$(envq "$LISTEN_ADDR")"
    if [ -n "$SERVER_FP" ]; then echo "NEX_SERVER_FP=$(envq "$SERVER_FP")"; fi
    if [ -n "$TOKEN" ]; then echo "NEX_PAIRING_TOKEN=$(envq "$TOKEN")"; fi
  else
    if [ -z "$PAIR_URI" ] && [ -n "$SERVER_WS" ]; then echo "NEX_SERVER_WS=$(envq "$SERVER_WS")"; fi
    if [ -z "$PAIR_URI" ] && [ -n "$TOKEN" ]; then echo "NEX_PAIRING_TOKEN=$(envq "$TOKEN")"; fi
  fi
  echo "PATH=$(envq "$RUN_PATH")"
} > "$ENV_FILE"
chmod 600 "$ENV_FILE"
umask "$old_umask"

# 4a. systemd user service (+ linger so it starts at boot without login and survives logout)
if has_systemd_user; then
  if [ ! -e "$LINGER_DIR/$USER_NAME" ]; then
    loginctl enable-linger "$USER_NAME" >/dev/null 2>&1 || sudo -n loginctl enable-linger "$USER_NAME" >/dev/null 2>&1 || true
  fi
fi
if has_systemd_user && [ -e "$LINGER_DIR/$USER_NAME" ]; then
  EXEC="$(sdq "$BIN")"
  if [ -n "$RUNNER_ID" ]; then EXEC="$EXEC -id $(sdq "$RUNNER_ID")"; fi
  if [ -n "$NAME" ]; then EXEC="$EXEC -name $(sdq "$NAME")"; fi
  if [ -n "$WORKSPACE" ]; then EXEC="$EXEC -workspace $(sdq "$WORKSPACE")"; fi
  EXEC="$EXEC -data-dir $(sdq "$DATA_DIR")"
  mkdir -p "$UNIT_DIR"
  cat > "$UNIT_DIR/$UNIT" <<NEXUNIT
[Unit]
Description=Nex Runner${RUNNER_ID:+ ($RUNNER_ID)}
StartLimitIntervalSec=0

[Service]
Type=simple
EnvironmentFile=$(sdp "$ENV_FILE")
WorkingDirectory=$(sdp "$WORK_DIR")
ExecStart=$EXEC
Restart=always
RestartSec=5
TimeoutStopSec=20
StandardOutput=append:$(sdp "$LOG_FILE")
StandardError=append:$(sdp "$LOG_FILE")

[Install]
WantedBy=default.target
NEXUNIT
  remove_cron_entry
  systemctl --user daemon-reload
  systemctl --user enable "$UNIT" >/dev/null 2>&1 || echo "WARN: systemctl --user enable $UNIT failed"
  systemctl --user restart "$UNIT" || true
  sleep 1
  newpid="$(systemctl --user show -p MainPID --value "$UNIT" 2>/dev/null || true)"
  if [ -n "$newpid" ] && [ "$newpid" != "0" ]; then
    echo "$newpid" > "$PID_FILE"
    echo "AUTOSTART=systemd-user ($UNIT, linger enabled, Restart=always)"
    echo "STARTED_PID=$newpid"
    tail -n 10 "$LOG_FILE" 2>/dev/null || true
    exit 0
  fi
  echo "Runner failed to start under systemd:" >&2
  systemctl --user status "$UNIT" --no-pager -n 20 >&2 || true
  tail -n 20 "$LOG_FILE" >&2 2>/dev/null || true
  exit 1
fi

# 4b. Fallback: nohup now + crontab @reboot (no restart-on-crash; warn with the one-time fix)
if has_systemd_user; then
  systemctl --user disable --now "$UNIT" >/dev/null 2>&1 || true
  echo "WARN: could not enable systemd linger for $USER_NAME; the runner will not start at boot without a login session."
  echo "WARN: run once on the host: sudo loginctl enable-linger $USER_NAME   then redeploy for a supervised systemd service."
fi
{
  echo "#!/bin/sh"
  echo "# Generated by Nex deploy: starts nex-runner with $ENV_FILE"
  echo "set -a; . $(shq "$ENV_FILE"); set +a"
  printf 'exec %s' "$(shq "$BIN")"
  if [ -n "$RUNNER_ID" ]; then printf ' -id %s' "$(shq "$RUNNER_ID")"; fi
  if [ -n "$NAME" ]; then printf ' -name %s' "$(shq "$NAME")"; fi
  if [ -n "$WORKSPACE" ]; then printf ' -workspace %s' "$(shq "$WORKSPACE")"; fi
  printf ' -data-dir %s >> %s 2>&1\n' "$(shq "$DATA_DIR")" "$(shq "$LOG_FILE")"
} > "$LAUNCHER"
chmod 700 "$LAUNCHER"
autostart="nohup (no autostart)"
if command -v crontab >/dev/null 2>&1; then
  { crontab -l 2>/dev/null | grep -vF "$CRON_TAG"; echo "@reboot sleep 20; $(shq "$LAUNCHER") $CRON_TAG"; } | crontab - 2>/dev/null && autostart="nohup + crontab @reboot"
  if ! pgrep -x crond >/dev/null 2>&1 && ! pgrep -x cron >/dev/null 2>&1; then
    echo "WARN: cron daemon is not running; enable it (e.g. sudo systemctl enable --now cronie) for @reboot autostart."
  fi
else
  echo "WARN: neither systemd linger nor crontab is available; the runner will not start at boot."
fi
nohup "$LAUNCHER" >/dev/null 2>&1 </dev/null &
newpid=$!
echo "$newpid" > "$PID_FILE"
sleep 1
if kill -0 "$newpid" 2>/dev/null; then
  echo "AUTOSTART=$autostart"
  echo "STARTED_PID=$newpid"
  tail -n 10 "$LOG_FILE" 2>/dev/null || true
else
  echo "Runner exited immediately:" >&2
  tail -n 20 "$LOG_FILE" >&2 2>/dev/null || true
  exit 1
fi
`

// linuxRunnerStopBody stops and disables a runner installed by linuxRunnerServiceBody.
const linuxRunnerStopBody = `
UNIT="nex-runner${RUNNER_ID:+-$RUNNER_ID}.service"
CRON_TAG="# nex-runner:${RUNNER_ID:-default}"
if [ -z "${XDG_RUNTIME_DIR:-}" ]; then XDG_RUNTIME_DIR="/run/user/$(id -u)"; export XDG_RUNTIME_DIR; fi
if command -v systemctl >/dev/null 2>&1; then systemctl --user disable --now "$UNIT" >/dev/null 2>&1 || true; fi
if command -v crontab >/dev/null 2>&1 && crontab -l 2>/dev/null | grep -qF "$CRON_TAG"; then
  crontab -l 2>/dev/null | grep -vF "$CRON_TAG" | crontab - 2>/dev/null || true
fi
if [ -f "$PID_FILE" ]; then kill "$(cat "$PID_FILE")" 2>/dev/null || true; rm -f "$PID_FILE"; fi
if [ -n "$RUNNER_ID" ]; then pkill -f -- "-id $RUNNER_ID( |\$)" 2>/dev/null || true; fi
echo "Stopped runner (autostart disabled)."
`

func linuxServiceAssignments(v linuxRunnerServiceVars) string {
	var sb strings.Builder
	for _, kv := range [][2]string{
		{"RUNNER_ID", v.RunnerID}, {"NAME", v.Name}, {"BIN", v.Bin}, {"DATA_DIR", v.DataDir},
		{"WORKSPACE", v.Workspace}, {"INSTALL_DIR", v.InstallDir}, {"LOG_FILE", v.LogFile},
		{"PID_FILE", v.PidFile}, {"SERVER_WS", v.ServerWS}, {"TOKEN", v.Token}, {"PAIR_URI", v.PairURI},
		{"LISTEN_ADDR", v.ListenAddr}, {"SERVER_FP", v.ServerFP},
	} {
		fmt.Fprintf(&sb, "%s=%s\n", kv[0], shellQuote(kv[1]))
	}
	return sb.String()
}

// buildLinuxRunnerServiceScript renders the full start/autostart script with literal values.
func buildLinuxRunnerServiceScript(v linuxRunnerServiceVars) string {
	return "set -u\n" + linuxServiceAssignments(v) + linuxRunnerServiceBody
}

// buildLinuxRunnerStopScript renders the stop/disable script with literal values.
func buildLinuxRunnerStopScript(runnerID, pidFile string) string {
	return "set -u\n" + linuxServiceAssignments(linuxRunnerServiceVars{RunnerID: runnerID, PidFile: pidFile}) + linuxRunnerStopBody
}

// remotePOSIXScriptCommand wraps a POSIX sh script so it runs under /bin/sh regardless of the
// remote login shell (zsh/fish) and without any quoting pitfalls.
func remotePOSIXScriptCommand(script string) string {
	return fmt.Sprintf("printf '%%s' %s | base64 -d | sh", base64.StdEncoding.EncodeToString([]byte(script)))
}
