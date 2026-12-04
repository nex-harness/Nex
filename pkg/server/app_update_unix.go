//go:build !windows

package server

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// canSelfUpdateExecutable reports whether the current nex-server process has write
// permission to its own executable directory and can perform an atomic in-place swap.
func canSelfUpdateExecutable() (string, bool) {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return "", false
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		exe = resolved
	}
	dir := filepath.Dir(exe)
	probe, err := os.CreateTemp(dir, ".nex-update-probe-*")
	if err != nil {
		return exe, false
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	return exe, true
}

// swapAndRestartServer atomically replaces currentExe with stagedPath (backing up to
// currentExe.bak), closes the server cleanly, and re-execs in place via syscall.Exec
// so it works identically under direct launch (nohup/tmux/docker) and systemd.
func (s *Server) swapAndRestartServer(currentExe, stagedPath string) error {
	backupPath := currentExe + ".bak"
	if err := copyBinaryFile(currentExe, backupPath, 0o755); err != nil {
		return fmt.Errorf("backup current server binary: %w", err)
	}
	tmpSameDir := fmt.Sprintf("%s.tmp.%d", currentExe, os.Getpid())
	if err := copyBinaryFile(stagedPath, tmpSameDir, 0o755); err != nil {
		return fmt.Errorf("stage new server binary: %w", err)
	}
	if err := os.Rename(tmpSameDir, currentExe); err != nil {
		_ = os.Remove(tmpSameDir)
		return fmt.Errorf("atomic rename into %s: %w", currentExe, err)
	}
	_ = os.Remove(stagedPath)

	_ = s.Close()
	if os.Getenv("INVOCATION_ID") != "" {
		// Under systemd, exiting non-zero lets systemd cleanly track the restarted unit.
		os.Exit(1)
	}
	return syscall.Exec(currentExe, os.Args, os.Environ())
}
