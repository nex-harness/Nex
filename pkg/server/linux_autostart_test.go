package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// autostartSandbox runs the generated Linux autostart scripts against stub systemctl/loginctl/crontab
// binaries in a throwaway HOME, so both the systemd and fallback paths are exercised for real.
type autostartSandbox struct {
	t       *testing.T
	home    string
	stubBin string
	log     string
	cron    string
	linger  string
	install string
}

func newAutostartSandbox(t *testing.T, systemdUser, lingerAllowed bool) *autostartSandbox {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell required")
	}
	root := t.TempDir()
	sb := &autostartSandbox{
		t:       t,
		home:    filepath.Join(root, "home"),
		stubBin: filepath.Join(root, "stubs"),
		log:     filepath.Join(root, "calls.log"),
		cron:    filepath.Join(root, "crontab.txt"),
		linger:  filepath.Join(root, "linger"),
	}
	sb.install = filepath.Join(sb.home, ".nex-runner")
	for _, d := range []string{sb.home, sb.stubBin, sb.linger} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	sdUser := "1"
	if !systemdUser {
		sdUser = "0"
	}
	lingerOK := "1"
	if !lingerAllowed {
		lingerOK = "0"
	}
	stubs := map[string]string{
		"systemctl": `echo "systemctl $*" >> "$STUB_LOG"
case "$*" in
  *show-environment*) [ "` + sdUser + `" = 1 ] && exit 0 || exit 1 ;;
  *MainPID*) echo 4242 ;;
esac
exit 0`,
		"loginctl": `echo "loginctl $*" >> "$STUB_LOG"
if [ "` + lingerOK + `" = 1 ] && [ "$1" = enable-linger ]; then : > "$LINGER_DIR/$2"; exit 0; fi
exit 1`,
		"sudo":    `echo "sudo $*" >> "$STUB_LOG"; exit 1`,
		"pkill":   `echo "pkill $*" >> "$STUB_LOG"; exit 1`,
		"pgrep":   `exit 1`,
		"crontab": `if [ "$1" = "-l" ]; then cat "$STUB_CRON" 2>/dev/null; exit 0; fi; cat > "$STUB_CRON.tmp"; mv "$STUB_CRON.tmp" "$STUB_CRON"`,
		// Fake runner binary: records argv + connection env, then idles briefly.
		"fake-runner": `printf '%s\n' "$*" > "$HOME/runner.args"
printf 'WS=%s\nTOKEN=%s\nID=%s\n' "${NEX_SERVER_WS:-}" "${NEX_PAIRING_TOKEN:-}" "${NEX_RUNNER_ID:-}" > "$HOME/runner.env.seen"
sleep 3`,
		"login-shell": `printf '\n__NEX_PATH__=/opt/custom/bin:/usr/bin\n'`,
	}
	for name, body := range stubs {
		if err := os.WriteFile(filepath.Join(sb.stubBin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return sb
}

func (sb *autostartSandbox) run(script string) string {
	sb.t.Helper()
	cmd := exec.Command("/bin/sh", "-c", remotePOSIXScriptCommand(script))
	cmd.Env = []string{
		"HOME=" + sb.home,
		"PATH=" + sb.stubBin + ":/usr/bin:/bin:/usr/sbin:/sbin",
		"SHELL=" + filepath.Join(sb.stubBin, "login-shell"),
		"XDG_RUNTIME_DIR=" + filepath.Join(sb.home, "run"),
		"STUB_LOG=" + sb.log,
		"STUB_CRON=" + sb.cron,
		"LINGER_DIR=" + sb.linger,
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		sb.t.Fatalf("script failed: %v\n%s", err, out)
	}
	return string(out)
}

func (sb *autostartSandbox) read(p string) string {
	b, _ := os.ReadFile(p)
	return string(b)
}

func (sb *autostartSandbox) vars() linuxRunnerServiceVars {
	return linuxRunnerServiceVars{
		RunnerID:   "run_manjaro",
		Name:       "Man jaro 100%",
		Bin:        filepath.Join(sb.stubBin, "fake-runner"),
		DataDir:    filepath.Join(sb.install, "data"),
		Workspace:  sb.home,
		InstallDir: sb.install,
		LogFile:    filepath.Join(sb.install, "runner.log"),
		PidFile:    filepath.Join(sb.install, "runner.pid"),
		ServerWS:   "wss://nex.example.cn/ws/runner",
		Token:      `tok$en"x`,
	}
}

func TestLinuxAutostartInstallsSystemdUserServiceWithLinger(t *testing.T) {
	sb := newAutostartSandbox(t, true, true)
	unitDir := filepath.Join(sb.home, ".config", "systemd", "user")
	_ = os.MkdirAll(unitDir, 0o755)
	// Legacy unit for the same runner ID must be replaced; unrelated units must be kept.
	_ = os.WriteFile(filepath.Join(unitDir, "nex-runner.service"), []byte("ExecStart=/x/nex-runner -id run_manjaro -name M\n"), 0o644)
	_ = os.WriteFile(filepath.Join(unitDir, "nex-runner-other.service"), []byte("ExecStart=/x/nex-runner -id run_other\n"), 0o644)
	_ = os.WriteFile(sb.cron, []byte("0 * * * * backup\n@reboot old # nex-runner:run_manjaro\n"), 0o600)

	out := sb.run(buildLinuxRunnerServiceScript(sb.vars()))
	if !strings.Contains(out, "AUTOSTART=systemd-user") || !strings.Contains(out, "STARTED_PID=4242") {
		t.Fatalf("expected systemd-user autostart, got:\n%s", out)
	}

	unit := sb.read(filepath.Join(unitDir, "nex-runner-run_manjaro.service"))
	for _, want := range []string{
		"Restart=always",
		"WantedBy=default.target",
		"EnvironmentFile=" + filepath.Join(sb.install, "runner.env"),
		`-id "run_manjaro" -name "Man jaro 100%%"`,
		"-data-dir \"" + filepath.Join(sb.install, "data") + "\"",
	} {
		if !strings.Contains(unit, want) {
			t.Fatalf("unit missing %q:\n%s", want, unit)
		}
	}
	if strings.Contains(unit, "tok") || strings.Contains(unit, "wss://") {
		t.Fatalf("secrets must not be in the unit file:\n%s", unit)
	}

	envPath := filepath.Join(sb.install, "runner.env")
	if st, err := os.Stat(envPath); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("runner.env must be chmod 600: %v %v", st, err)
	}
	env := sb.read(envPath)
	for _, want := range []string{`NEX_PAIRING_TOKEN="tok\$en\"x"`, `NEX_SERVER_WS="wss://nex.example.cn/ws/runner"`, "/opt/custom/bin"} {
		if !strings.Contains(env, want) {
			t.Fatalf("runner.env missing %q:\n%s", want, env)
		}
	}

	calls := sb.read(sb.log)
	for _, want := range []string{
		"loginctl enable-linger",
		"systemctl --user disable --now nex-runner.service",
		"systemctl --user enable nex-runner-run_manjaro.service",
		"systemctl --user restart nex-runner-run_manjaro.service",
	} {
		if !strings.Contains(calls, want) {
			t.Fatalf("expected call %q, got:\n%s", want, calls)
		}
	}
	if _, err := os.Stat(filepath.Join(unitDir, "nex-runner.service")); !os.IsNotExist(err) {
		t.Fatalf("legacy unit for the same runner ID should be removed")
	}
	if _, err := os.Stat(filepath.Join(unitDir, "nex-runner-other.service")); err != nil {
		t.Fatalf("unrelated runner unit must be kept: %v", err)
	}
	if cron := sb.read(sb.cron); strings.Contains(cron, "nex-runner:run_manjaro") || !strings.Contains(cron, "backup") {
		t.Fatalf("stale @reboot entry should be removed and others kept:\n%s", cron)
	}

	// Stop disables autostart
	sb.run(buildLinuxRunnerStopScript("run_manjaro", filepath.Join(sb.install, "runner.pid")))
	if !strings.Contains(sb.read(sb.log), "systemctl --user disable --now nex-runner-run_manjaro.service") {
		t.Fatalf("stop must disable the unit:\n%s", sb.read(sb.log))
	}
}

func TestLinuxAutostartFallsBackToCronWithoutLinger(t *testing.T) {
	sb := newAutostartSandbox(t, true, false)
	out := sb.run(buildLinuxRunnerServiceScript(sb.vars()))
	if !strings.Contains(out, "AUTOSTART=nohup + crontab @reboot") || !strings.Contains(out, "sudo loginctl enable-linger") {
		t.Fatalf("expected cron fallback with linger hint, got:\n%s", out)
	}
	cron := sb.read(sb.cron)
	if !strings.Contains(cron, "@reboot sleep 20; '"+filepath.Join(sb.install, "start-runner.sh")+"' # nex-runner:run_manjaro") {
		t.Fatalf("missing @reboot entry:\n%s", cron)
	}
	// Re-running must not duplicate the cron entry
	sb.run(buildLinuxRunnerServiceScript(sb.vars()))
	if n := strings.Count(sb.read(sb.cron), "nex-runner:run_manjaro"); n != 1 {
		t.Fatalf("expected exactly one @reboot entry, got %d", n)
	}

	// The launcher must pass secrets via env (round-tripping special characters), not argv
	var seen string
	for i := 0; i < 40 && !strings.Contains(seen, "TOKEN="); i++ {
		time.Sleep(50 * time.Millisecond)
		seen = sb.read(filepath.Join(sb.home, "runner.env.seen"))
	}
	if !strings.Contains(seen, "TOKEN=tok$en\"x") || !strings.Contains(seen, "WS=wss://nex.example.cn/ws/runner") || !strings.Contains(seen, "ID=run_manjaro") {
		t.Fatalf("runner did not receive connection env correctly:\n%s", seen)
	}
	args := sb.read(filepath.Join(sb.home, "runner.args"))
	if strings.Contains(args, "tok") || !strings.Contains(args, "-id run_manjaro -name Man jaro 100%") {
		t.Fatalf("unexpected runner argv: %q", args)
	}
	sb.run(buildLinuxRunnerStopScript("run_manjaro", filepath.Join(sb.install, "runner.pid")))
	if strings.Contains(sb.read(sb.cron), "nex-runner:run_manjaro") {
		t.Fatalf("stop must remove the @reboot entry")
	}
}
