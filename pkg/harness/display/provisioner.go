package display

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const defaultReleaseBase = "https://github.com/nex-harness/nex-display/releases/latest/download"

var latestVersionCache = struct {
	mu        sync.Mutex
	base      string
	version   string
	fetchedAt time.Time
}{}

// FetchLatestVersion queries <base>/latest.json with a short timeout and 5-minute memory cache.
// Returns "" gracefully if offline or unavailable.
func (m *Manager) FetchLatestVersion(ctx context.Context, mirrorOverride string) string {
	base := strings.TrimSpace(mirrorOverride)
	if base == "" {
		base = strings.TrimSpace(m.Config().DownloadMirror)
	}
	if base == "" {
		base = defaultReleaseBase
	}
	base = strings.TrimRight(base, "/")

	latestVersionCache.mu.Lock()
	if latestVersionCache.base == base && latestVersionCache.version != "" && time.Since(latestVersionCache.fetchedAt) < 5*time.Minute {
		v := latestVersionCache.version
		latestVersionCache.mu.Unlock()
		return v
	}
	latestVersionCache.mu.Unlock()

	v := fetchLatestVersionFromURL(ctx, base+"/latest.json")
	if v != "" {
		latestVersionCache.mu.Lock()
		latestVersionCache.base = base
		latestVersionCache.version = v
		latestVersionCache.fetchedAt = time.Now()
		latestVersionCache.mu.Unlock()
	}
	return v
}

func fetchLatestVersionFromURL(ctx context.Context, latestURL string) string {
	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, latestURL, nil)
	if err != nil {
		return ""
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
	if err != nil {
		return ""
	}
	var payload struct {
		Version string `json:"version"`
		Tag     string `json:"tag"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	ver := strings.TrimSpace(payload.Version)
	if ver == "" {
		ver = strings.TrimSpace(payload.Tag)
	}
	ver = strings.TrimPrefix(strings.TrimPrefix(ver, "v"), "V")
	return ver
}

// Install downloads the prebuilt nex-display release artifact from GitHub Releases (or DownloadMirror):
//   - On macOS: downloads signed/notarized NexDisplay-darwin-universal.app.zip, installs to /Applications (or ~/Applications), and launches it.
//   - On Linux/Windows: installs nex-display / nex-display.exe into ~/.nex-runner/display/.
func (m *Manager) Install(ctx context.Context, mirrorOverride string) (ProbeResult, error) {
	base := strings.TrimSpace(mirrorOverride)
	if base == "" {
		base = strings.TrimSpace(m.Config().DownloadMirror)
	}
	if base == "" {
		base = defaultReleaseBase
	}

	if runtime.GOOS == "darwin" {
		return m.installDarwin(ctx, base)
	}

	assetName := releaseAssetName(runtime.GOOS, runtime.GOARCH)
	if assetName == "" {
		return m.Probe(ctx), fmt.Errorf("unsupported display platform %s/%s", runtime.GOOS, runtime.GOARCH)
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

	if err := downloadToFile(ctx, downloadURL, tmpPath, 0o755); err != nil {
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

func (m *Manager) installDarwin(ctx context.Context, base string) (ProbeResult, error) {
	assetName := releaseAssetName("darwin", runtime.GOARCH)
	if assetName == "" {
		return m.Probe(ctx), fmt.Errorf("unsupported macOS arch %s", runtime.GOARCH)
	}
	downloadURL := strings.TrimRight(base, "/") + "/" + assetName

	tmpZipFile, err := os.CreateTemp("", "nex-display-*.app.zip")
	if err != nil {
		return m.Probe(ctx), fmt.Errorf("create temp archive: %w", err)
	}
	tmpZip := tmpZipFile.Name()
	_ = tmpZipFile.Close()
	defer os.Remove(tmpZip)

	if err := downloadToFile(ctx, downloadURL, tmpZip, 0o644); err != nil {
		return m.Probe(ctx), err
	}

	extractDir, err := os.MkdirTemp("", "nex-display-extract-*")
	if err != nil {
		return m.Probe(ctx), fmt.Errorf("create extract dir: %w", err)
	}
	defer os.RemoveAll(extractDir)

	// Use ditto to preserve macOS code signatures, symlinks, and notarization tickets.
	if out, err := exec.CommandContext(ctx, "ditto", "-x", "-k", tmpZip, extractDir).CombinedOutput(); err != nil {
		return m.Probe(ctx), fmt.Errorf("extract NexDisplay.app failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}

	extractedApp := filepath.Join(extractDir, "NexDisplay.app")
	if st, err := os.Stat(extractedApp); err != nil || !st.IsDir() {
		// Check 1 level down in case the zip contains a parent directory.
		entries, _ := os.ReadDir(extractDir)
		for _, e := range entries {
			if e.IsDir() {
				cand := filepath.Join(extractDir, e.Name(), "NexDisplay.app")
				if cst, cerr := os.Stat(cand); cerr == nil && cst.IsDir() {
					extractedApp = cand
					break
				}
			}
		}
		if st, err := os.Stat(extractedApp); err != nil || !st.IsDir() {
			return m.Probe(ctx), fmt.Errorf("NexDisplay.app not found in %s", assetName)
		}
	}

	targetDir := resolveMacOSApplicationsDir()
	if targetDir == "" {
		return m.Probe(ctx), fmt.Errorf("cannot resolve writable Applications directory")
	}
	targetApp := filepath.Join(targetDir, "NexDisplay.app")

	if m.ipc != nil {
		m.ipc.Close()
	}
	_ = exec.Command("pkill", "-x", "NexDisplay").Run()
	time.Sleep(250 * time.Millisecond)

	if err := os.RemoveAll(targetApp); err != nil {
		return m.Probe(ctx), fmt.Errorf("remove previous %s: %w", targetApp, err)
	}
	if err := os.Rename(extractedApp, targetApp); err != nil {
		// Fallback to ditto when crossing filesystem boundaries (e.g. /tmp -> /Applications).
		if out, derr := exec.CommandContext(ctx, "ditto", extractedApp, targetApp).CombinedOutput(); derr != nil {
			return m.Probe(ctx), fmt.Errorf("install %s failed: %w (%s)", targetApp, derr, strings.TrimSpace(string(out)))
		}
	}
	_ = exec.Command("xattr", "-dr", "com.apple.quarantine", targetApp).Run()

	if out, err := exec.CommandContext(ctx, "open", "-a", targetApp).CombinedOutput(); err != nil {
		return m.Probe(ctx), fmt.Errorf("launch %s failed: %w (%s)", targetApp, err, strings.TrimSpace(string(out)))
	}

	sockPath := m.ipc.SocketPath()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if socketExists(sockPath) {
			break
		}
		select {
		case <-ctx.Done():
			break
		case <-time.After(200 * time.Millisecond):
		}
	}

	m.SetSocketPath(sockPath)
	return m.Probe(ctx), nil
}

func resolveMacOSApplicationsDir() string {
	if isDirWritable("/Applications") {
		return "/Applications"
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		userApps := filepath.Join(home, "Applications")
		if err := os.MkdirAll(userApps, 0o755); err == nil && isDirWritable(userApps) {
			return userApps
		}
	}
	return ""
}

func isDirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".nex-write-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func downloadToFile(ctx context.Context, downloadURL, destPath string, perm os.FileMode) error {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", downloadURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("download %s returned HTTP %d", downloadURL, resp.StatusCode)
	}

	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return fmt.Errorf("open temp file: %w", err)
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		_ = f.Close()
		return fmt.Errorf("write download: %w", err)
	}
	return f.Close()
}

func releaseAssetName(goos, goarch string) string {
	switch goos {
	case "darwin":
		if goarch == "amd64" || goarch == "arm64" {
			return "NexDisplay-darwin-universal.app.zip"
		}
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
