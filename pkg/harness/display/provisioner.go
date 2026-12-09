package display

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const defaultReleaseBase = "https://github.com/nex-harness/nex-display/releases/latest/download"

// Install downloads the prebuilt nex-display binary for Linux/Windows into ~/.nex-runner/display/
// (respecting an optional DownloadMirror base URL). On macOS it checks NexDisplay.app and returns guidance.
func (m *Manager) Install(ctx context.Context, mirrorOverride string) (ProbeResult, error) {
	if runtime.GOOS == "darwin" {
		res := m.Probe(ctx)
		if !res.Available {
			res.Message = platformInstallHint()
		}
		return res, nil
	}

	assetName := releaseAssetName(runtime.GOOS, runtime.GOARCH)
	if assetName == "" {
		return m.Probe(ctx), fmt.Errorf("unsupported display platform %s/%s", runtime.GOOS, runtime.GOARCH)
	}

	base := strings.TrimSpace(mirrorOverride)
	if base == "" {
		base = strings.TrimSpace(m.Config().DownloadMirror)
	}
	if base == "" {
		base = defaultReleaseBase
	}
	downloadURL := strings.TrimRight(base, "/") + "/" + assetName

	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return m.Probe(ctx), fmt.Errorf("cannot resolve user home directory: %w", err)
	}
	destDir := filepath.Join(home, ".nex-runner", "display")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return m.Probe(ctx), fmt.Errorf("create display dir: %w", err)
	}
	binName := "nex-display"
	if runtime.GOOS == "windows" {
		binName = "nex-display.exe"
	}
	destPath := filepath.Join(destDir, binName)
	tmpPath := destPath + ".download"

	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return m.Probe(ctx), err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return m.Probe(ctx), fmt.Errorf("download %s: %w", downloadURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return m.Probe(ctx), fmt.Errorf("download %s returned HTTP %d", downloadURL, resp.StatusCode)
	}

	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return m.Probe(ctx), fmt.Errorf("open temp binary: %w", err)
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return m.Probe(ctx), fmt.Errorf("write display binary: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return m.Probe(ctx), err
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(tmpPath, 0o755)
	} else {
		// On Windows, close any active IPC child holding nex-display.exe open and remove existing file before rename.
		if m.ipc != nil {
			m.ipc.Close()
		}
		_ = os.Remove(destPath)
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return m.Probe(ctx), fmt.Errorf("install display binary: %w", err)
	}

	// Reset IPC client so it picks up the newly installed binary immediately.
	m.SetSocketPath(m.ipc.SocketPath())
	return m.Probe(ctx), nil
}

func releaseAssetName(goos, goarch string) string {
	switch goos {
	case "windows":
		if goarch == "amd64" || goarch == "arm64" {
			return fmt.Sprintf("nex-display-windows-%s.exe", goarch)
		}
	case "linux":
		if goarch == "amd64" || goarch == "arm64" {
			return fmt.Sprintf("nex-display-linux-%s", goarch)
		}
	}
	return ""
}
