//go:build !windows

package pty

import (
	"os"
	"os/exec"
	"syscall"

	creackpty "github.com/creack/pty"
)

type unixPTY struct {
	ptmx *os.File
	cmd  *exec.Cmd
}

// resolveShell turns a requested shell name into an executable path, falling back to the
// Runner default ($SHELL, then zsh/bash/sh) when the requested shell is not installed.
func resolveShell(requested string) string {
	if requested != "" {
		if p, err := exec.LookPath(requested); err == nil && p != "" {
			return p
		}
	}
	if shell := os.Getenv("SHELL"); shell != "" {
		return shell
	}
	for _, cand := range []string{"zsh", "bash"} {
		if p, err := exec.LookPath(cand); err == nil && p != "" {
			return p
		}
	}
	return "/bin/sh"
}

func startPlatformPTY(cwd, shell string, cols, rows uint16) (platformPTY, string, error) {
	shell = resolveShell(shell)

	cmd := exec.Command(shell)
	if cwd != "" {
		cmd.Dir = cwd
	}
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")

	ptmx, err := creackpty.StartWithSize(cmd, &creackpty.Winsize{
		Cols: cols,
		Rows: rows,
	})
	if err != nil {
		return nil, "", err
	}
	return &unixPTY{ptmx: ptmx, cmd: cmd}, shell, nil
}

func (u *unixPTY) Read(p []byte) (int, error)  { return u.ptmx.Read(p) }
func (u *unixPTY) Write(p []byte) (int, error) { return u.ptmx.Write(p) }

func (u *unixPTY) Resize(cols, rows uint16) error {
	return creackpty.Setsize(u.ptmx, &creackpty.Winsize{Cols: cols, Rows: rows})
}

func (u *unixPTY) Close() error {
	if u.cmd.Process != nil {
		_ = syscall.Kill(-u.cmd.Process.Pid, syscall.SIGHUP)
		_ = u.cmd.Process.Kill()
	}
	return u.ptmx.Close()
}

func (u *unixPTY) Wait() error {
	return u.cmd.Wait()
}
