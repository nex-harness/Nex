//go:build windows

package browser

import "os/exec"

func setProcessGroup(_ *exec.Cmd) {}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func isProcessAlive(_ int) bool {
	return true
}

func runningAsRoot() bool {
	return false
}
