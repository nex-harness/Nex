package appplugin

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nex-harness/nex/pkg/store"
)

// Host manages installed Nex App Plugins, lifecycle, sandboxed primitives, and JS execution.
type Host struct {
	store      *store.Store
	httpClient *http.Client

	mu       sync.Mutex
	pluginMu map[string]*sync.Mutex
}

// NewHost constructs a Plugin Host backed by store and httpClient.
func NewHost(st *store.Store, hc *http.Client) *Host {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &Host{
		store:      st,
		httpClient: hc,
		pluginMu:   make(map[string]*sync.Mutex),
	}
}

func (h *Host) getPluginMutex(pluginID string) *sync.Mutex {
	h.mu.Lock()
	defer h.mu.Unlock()
	lk, ok := h.pluginMu[pluginID]
	if !ok {
		lk = &sync.Mutex{}
		h.pluginMu[pluginID] = lk
	}
	return lk
}

func (h *Host) installRoot() string {
	return filepath.Join(h.store.DataDir(), "app_plugins")
}

func expandUserHome(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "~" || strings.HasPrefix(trimmed, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if trimmed == "~" {
				return home
			}
			return filepath.Join(home, trimmed[2:])
		}
	}
	return trimmed
}

func validateInstalledFiles(dir string, m *Manifest) error {
	if m.Backend != "" {
		p := filepath.Join(dir, filepath.FromSlash(m.Backend))
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			return fmt.Errorf("appplugin: declared backend file %q not found", m.Backend)
		}
	}
	if m.UI != nil && m.UI.Entry != "" {
		p := filepath.Join(dir, filepath.FromSlash(m.UI.Entry))
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			return fmt.Errorf("appplugin: declared ui entry %q not found", m.UI.Entry)
		}
	}
	return nil
}

// InstallFromDir mounts and registers a plugin from a local directory containing manifest.json.
func (h *Host) InstallFromDir(ctx context.Context, rawDir string) (*store.AppPluginRecord, error) {
	absDir, err := filepath.Abs(expandUserHome(rawDir))
	if err != nil {
		return nil, err
	}
	manifestBytes, err := os.ReadFile(filepath.Join(absDir, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("appplugin: read manifest.json: %w", err)
	}
	m, err := ParseManifest(manifestBytes)
	if err != nil {
		return nil, err
	}
	if err := validateInstalledFiles(absDir, m); err != nil {
		return nil, err
	}
	return h.saveInstalledPlugin(ctx, m, manifestBytes, "dir", absDir, absDir)
}

// InstallFromArchive unpacks a .nexapp (zip) package into $DATA_DIR/app_plugins/<id> and registers it.
func (h *Host) InstallFromArchive(ctx context.Context, archiveBytes []byte, sourceLabel string) (*store.AppPluginRecord, error) {
	zr, err := zip.NewReader(bytes.NewReader(archiveBytes), int64(len(archiveBytes)))
	if err != nil {
		return nil, fmt.Errorf("appplugin: invalid .nexapp archive: %w", err)
	}

	// Detect optional single root folder prefix if manifest.json lives one level down.
	stripPrefix := ""
	var manifestBytes []byte
	for _, f := range zr.File {
		name := strings.ReplaceAll(strings.TrimLeft(f.Name, "/"), `\`, "/")
		if name == "manifest.json" {
			stripPrefix = ""
			manifestBytes, err = readZipFile(f, 2*1024*1024)
			if err != nil {
				return nil, err
			}
			break
		}
	}
	if len(manifestBytes) == 0 {
		for _, f := range zr.File {
			name := strings.ReplaceAll(strings.TrimLeft(f.Name, "/"), `\`, "/")
			parts := strings.Split(name, "/")
			if len(parts) == 2 && parts[1] == "manifest.json" {
				stripPrefix = parts[0] + "/"
				manifestBytes, err = readZipFile(f, 2*1024*1024)
				if err != nil {
					return nil, err
				}
				break
			}
		}
	}
	if len(manifestBytes) == 0 {
		return nil, errors.New("appplugin: archive does not contain manifest.json")
	}

	m, err := ParseManifest(manifestBytes)
	if err != nil {
		return nil, err
	}

	targetDir := filepath.Join(h.installRoot(), m.ID)
	stageDir := targetDir + ".staging"
	_ = os.RemoveAll(stageDir)
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		return nil, err
	}
	cleanupStage := func() { _ = os.RemoveAll(stageDir) }

	for _, f := range zr.File {
		if f.FileInfo().IsDir() || f.Mode()&os.ModeSymlink != 0 {
			continue
		}
		rawName := strings.ReplaceAll(strings.TrimLeft(f.Name, "/"), `\`, "/")
		if stripPrefix != "" && strings.HasPrefix(rawName, stripPrefix) {
			rawName = strings.TrimPrefix(rawName, stripPrefix)
		}
		cleanRel, cErr := cleanSafeAssetPath(rawName)
		if cErr != nil {
			cleanupStage()
			return nil, cErr
		}
		destAbs := filepath.Join(stageDir, filepath.FromSlash(cleanRel))
		if err := os.MkdirAll(filepath.Dir(destAbs), 0o700); err != nil {
			cleanupStage()
			return nil, err
		}
		data, rErr := readZipFile(f, 32*1024*1024)
		if rErr != nil {
			cleanupStage()
			return nil, rErr
		}
		if wErr := os.WriteFile(destAbs, data, 0o600); wErr != nil {
			cleanupStage()
			return nil, wErr
		}
	}

	if err := validateInstalledFiles(stageDir, m); err != nil {
		cleanupStage()
		return nil, err
	}
	_ = os.RemoveAll(targetDir)
	if err := os.Rename(stageDir, targetDir); err != nil {
		cleanupStage()
		return nil, err
	}
	return h.saveInstalledPlugin(ctx, m, manifestBytes, "archive", sourceLabel, targetDir)
}

func readZipFile(f *zip.File, maxBytes int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, maxBytes))
}

func (h *Host) saveInstalledPlugin(
	ctx context.Context,
	m *Manifest,
	manifestBytes []byte,
	sourceKind, sourcePath, installDir string,
) (*store.AppPluginRecord, error) {
	existing, err := h.store.GetAppPlugin(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	enabled := true
	cfg := map[string]any{}
	if existing != nil {
		enabled = existing.Enabled
		cfg = existing.Config
	}
	cfg = ApplyConfigDefaults(m, cfg)

	normalizedManifest, err := json.Marshal(m)
	if err != nil {
		normalizedManifest = manifestBytes
	}

	rec := store.AppPluginRecord{
		ID:           m.ID,
		Name:         m.Name,
		Version:      m.Version,
		Description:  m.Description,
		Icon:         m.Icon,
		Runtime:      m.Runtime,
		SourceKind:   sourceKind,
		SourcePath:   sourcePath,
		InstallDir:   installDir,
		ManifestJSON: normalizedManifest,
		Enabled:      enabled,
		Config:       cfg,
	}
	if err := h.store.UpsertAppPlugin(ctx, rec, nil); err != nil {
		return nil, err
	}
	return h.store.GetAppPlugin(ctx, m.ID)
}

// RefreshDirManifest reloads manifest.json from disk for directory-mounted plugins so UI/actions stay up-to-date.
func (h *Host) LoadPluginAndManifest(ctx context.Context, pluginID string) (*store.AppPluginRecord, *Manifest, error) {
	rec, err := h.store.GetAppPlugin(ctx, pluginID)
	if err != nil {
		return nil, nil, err
	}
	if rec == nil {
		return nil, nil, fmt.Errorf("appplugin: plugin %q not found", pluginID)
	}
	var m *Manifest
	if rec.SourceKind == "dir" && rec.InstallDir != "" {
		if raw, rErr := os.ReadFile(filepath.Join(rec.InstallDir, "manifest.json")); rErr == nil {
			if parsed, pErr := ParseManifest(raw); pErr == nil && parsed.ID == rec.ID {
				m = parsed
			}
		}
	}
	if m == nil {
		parsed, pErr := ParseManifest(rec.ManifestJSON)
		if pErr != nil {
			return nil, nil, pErr
		}
		m = parsed
	}
	return rec, m, nil
}

// Uninstall removes a plugin from store and cleans up extracted archive files (never deletes user dev directories).
func (h *Host) Uninstall(ctx context.Context, pluginID string) error {
	rec, err := h.store.GetAppPlugin(ctx, pluginID)
	if err != nil {
		return err
	}
	if rec == nil {
		return nil
	}
	if err := h.store.DeleteAppPlugin(ctx, pluginID); err != nil {
		return err
	}
	if rec.SourceKind == "archive" && rec.InstallDir != "" {
		rootAbs, _ := filepath.Abs(h.installRoot())
		instAbs, _ := filepath.Abs(rec.InstallDir)
		if rootAbs != "" && strings.HasPrefix(instAbs, rootAbs+string(filepath.Separator)) {
			_ = os.RemoveAll(instAbs)
		}
	}
	return nil
}

// ResolveAssetPath resolves a static UI asset path safely inside the plugin's install directory.
func (h *Host) ResolveAssetPath(ctx context.Context, pluginID, relAsset string) (string, error) {
	rec, _, err := h.LoadPluginAndManifest(ctx, pluginID)
	if err != nil {
		return "", err
	}
	cleanRel, err := cleanSafeAssetPath(relAsset)
	if err != nil {
		return "", err
	}
	baseAbs, err := filepath.Abs(rec.InstallDir)
	if err != nil {
		return "", err
	}
	targetAbs := filepath.Join(baseAbs, filepath.FromSlash(cleanRel))
	relCheck, err := filepath.Rel(baseAbs, targetAbs)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", errors.New("appplugin: asset path escapes plugin directory")
	}
	info, err := os.Stat(targetAbs)
	if err != nil || info.IsDir() {
		return "", fmt.Errorf("appplugin: asset %q not found", cleanRel)
	}
	return targetAbs, nil
}
