//go:build windows

package server

import "fmt"

func canSelfUpdateExecutable() (string, bool) {
	return "", false
}

func (s *Server) swapAndRestartServer(currentExe, stagedPath string) error {
	return fmt.Errorf("in-place server self-update is not supported on Windows")
}
