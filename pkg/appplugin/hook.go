package appplugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/nex-harness/nex/pkg/store"
)

// HookScriptInput describes a user-authored or migrated agent.hook plugin script.
type HookScriptInput struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Description      string   `json:"description,omitempty"`
	SourceTS         string   `json:"source_ts"`
	Enabled          *bool    `json:"enabled,omitempty"`
	Scope            string   `json:"scope,omitempty"`
	AllowedRunnerIDs []string `json:"allowed_runner_ids,omitempty"`
}

// InstallHookScript compiles, stores, and registers a TypeScript/JavaScript agent.hook plugin
// into the unified AppPlugin runtime so it syncs to Runners via PluginBundleSync.RunnerJS.
func (h *Host) InstallHookScript(ctx context.Context, req HookScriptInput) (*store.AppPluginRecord, error) {
	rawID := strings.ToLower(strings.TrimSpace(req.ID))
	if rawID == "" {
		rawID = strings.ToLower(strings.TrimSpace(req.Name))
	}
	rawID = strings.ReplaceAll(rawID, " ", "-")
	if !validPluginIDRe.MatchString(rawID) {
		return nil, fmt.Errorf("appplugin: invalid hook plugin id %q", rawID)
	}
	if strings.TrimSpace(req.SourceTS) == "" {
		return nil, errors.New("appplugin: hook source_ts is required")
	}

	lk := h.getPluginMutex(rawID)
	lk.Lock()
	defer lk.Unlock()

	existing, err := h.store.GetAppPlugin(ctx, rawID)
	if err != nil {
		return nil, err
	}
	if existing != nil && existing.Builtin {
		return nil, fmt.Errorf("appplugin: cannot overwrite builtin plugin %q", rawID)
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		if existing != nil && existing.Name != "" {
			name = existing.Name
		} else {
			name = rawID
		}
	}
	desc := strings.TrimSpace(req.Description)
	if desc == "" && existing != nil && existing.Description != "" && req.Description == "" {
		desc = existing.Description
	}
	version := "1.0.0"
	if existing != nil && existing.Version != "" {
		version = existing.Version
	}

	m := &Manifest{
		ID:          rawID,
		Name:        name,
		Version:     version,
		Description: desc,
		Runtime:     RuntimeJS,
		Targets:     []string{TargetRunner},
		RunnerEntry: "hook.ts",
		Provides:    []string{"agent.hook"},
		Permissions: []string{"agent.hook"},
	}
	manifestBytes, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	// Validate via ParseManifest so targets/capabilities match installed plugins.
	parsedManifest, err := ParseManifest(manifestBytes)
	if err != nil {
		return nil, err
	}

	targetDir := filepath.Join(h.installRoot(), rawID)
	stageDir := targetDir + ".hook-staging"
	_ = os.RemoveAll(stageDir)
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		return nil, err
	}
	cleanupStage := func() { _ = os.RemoveAll(stageDir) }

	hookPath := filepath.Join(stageDir, "hook.ts")
	if err := os.WriteFile(hookPath, []byte(req.SourceTS), 0o600); err != nil {
		cleanupStage()
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(stageDir, "manifest.json"), manifestBytes, 0o600); err != nil {
		cleanupStage()
		return nil, err
	}
	// Verify TS compilation succeeds before promoting stageDir.
	if _, cErr := compilePluginScript(hookPath); cErr != nil {
		cleanupStage()
		return nil, cErr
	}

	_ = os.RemoveAll(targetDir)
	if err := os.Rename(stageDir, targetDir); err != nil {
		cleanupStage()
		return nil, err
	}

	enabled := true
	scope := "global"
	var allowedRunners []string
	var cfg map[string]any
	if existing != nil {
		enabled = existing.Enabled
		cfg = existing.Config
		if existing.Scope != "" {
			scope = existing.Scope
		}
		allowedRunners = existing.AllowedRunnerIDs
	}
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	if sc := strings.ToLower(strings.TrimSpace(req.Scope)); sc == "global" || sc == "runners" {
		scope = sc
	}
	if req.AllowedRunnerIDs != nil {
		allowedRunners = append([]string(nil), req.AllowedRunnerIDs...)
	}

	normalizedManifest, err := json.Marshal(parsedManifest)
	if err != nil {
		normalizedManifest = manifestBytes
	}

	rec := store.AppPluginRecord{
		ID:               parsedManifest.ID,
		Name:             parsedManifest.Name,
		Version:          parsedManifest.Version,
		Description:      parsedManifest.Description,
		Icon:             parsedManifest.Icon,
		Runtime:          parsedManifest.Runtime,
		Builtin:          false,
		Targets:          parsedManifest.Targets,
		Provides:         parsedManifest.Provides,
		Scope:            scope,
		AllowedRunnerIDs: allowedRunners,
		SourceKind:       "hook",
		SourcePath:       "hook.ts",
		InstallDir:       targetDir,
		ManifestJSON:     normalizedManifest,
		Enabled:          enabled,
		Config:           cfg,
	}
	if err := h.store.UpsertAppPlugin(ctx, rec, nil); err != nil {
		return nil, err
	}
	return h.store.GetAppPlugin(ctx, rawID)
}

// ReadHookSource reads the Runner-side script source for a hook/runner_entry plugin.
func (h *Host) ReadHookSource(ctx context.Context, pluginID string) (string, error) {
	rec, m, err := h.LoadPluginAndManifest(ctx, pluginID)
	if err != nil {
		return "", err
	}
	if m.RunnerEntry == "" {
		return "", fmt.Errorf("appplugin: plugin %q has no runner_entry source", pluginID)
	}
	if rec.InstallDir == "" {
		return "", fmt.Errorf("appplugin: plugin %q has no install directory", pluginID)
	}
	cleanRel, err := cleanSafeAssetPath(m.RunnerEntry)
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
		return "", errors.New("appplugin: runner_entry path escapes plugin directory")
	}
	raw, err := os.ReadFile(targetAbs)
	if err != nil {
		return "", fmt.Errorf("appplugin: read runner_entry: %w", err)
	}
	return string(raw), nil
}

// MigrateLegacyPlugins converts rows from the legacy plugins_registry table into
// unified agent.hook app_plugins entries once and removes the migrated legacy rows.
func (h *Host) MigrateLegacyPlugins(ctx context.Context) (int, error) {
	legacyList, err := h.store.ListPlugins(ctx)
	if err != nil || len(legacyList) == 0 {
		return 0, err
	}
	migrated := 0
	for _, pl := range legacyList {
		id := strings.ToLower(strings.TrimSpace(pl.Name))
		if id == "" || strings.TrimSpace(pl.SourceTS) == "" {
			continue
		}
		existing, gErr := h.store.GetAppPlugin(ctx, id)
		if gErr != nil {
			continue
		}
		if existing != nil {
			if existing.SourceKind == "hook" {
				_ = h.store.DeleteResourceByName(ctx, "plugins_registry", "name", pl.Name)
			}
			continue
		}
		en := pl.Enabled
		scope := "global"
		if strings.EqualFold(pl.Scope, "runners") || strings.EqualFold(pl.Scope, "runner") || len(pl.TargetRunners) > 0 {
			scope = "runners"
		}
		if _, iErr := h.InstallHookScript(ctx, HookScriptInput{
			ID:               id,
			Name:             pl.Name,
			SourceTS:         pl.SourceTS,
			Enabled:          &en,
			Scope:            scope,
			AllowedRunnerIDs: pl.TargetRunners,
		}); iErr != nil {
			log.Printf("[appplugin] skip migrating legacy TS plugin %q: %v", pl.Name, iErr)
			continue
		}
		_ = h.store.DeleteResourceByName(ctx, "plugins_registry", "name", pl.Name)
		migrated++
	}
	return migrated, nil
}
