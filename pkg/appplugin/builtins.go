package appplugin

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/nex-harness/nex/pkg/store"
)

// BuiltinDefinition describes a compiled-in Nex plugin registered at startup.
type BuiltinDefinition struct {
	Manifest       Manifest
	DefaultEnabled bool
	DefaultConfig  map[string]any
}

// SeedBuiltins ensures all declared builtin plugins exist in the store while preserving
// user-configured enabled flags, config overrides, and runner scope rules.
func (h *Host) SeedBuiltins(ctx context.Context, defs []BuiltinDefinition) error {
	for _, def := range defs {
		m := def.Manifest
		m.Runtime = RuntimeBuiltin
		raw, err := json.Marshal(m)
		if err != nil {
			return fmt.Errorf("appplugin: marshal builtin %q: %w", m.ID, err)
		}
		parsed, err := ParseManifest(raw)
		if err != nil {
			return fmt.Errorf("appplugin: validate builtin %q: %w", m.ID, err)
		}
		normalizedJSON, err := json.Marshal(parsed)
		if err != nil {
			normalizedJSON = raw
		}

		existing, err := h.store.GetAppPlugin(ctx, parsed.ID)
		if err != nil {
			return err
		}

		enabled := def.DefaultEnabled
		scope := "global"
		var allowedRunners []string
		cfg := make(map[string]any, len(def.DefaultConfig))
		for k, v := range def.DefaultConfig {
			cfg[k] = v
		}
		if existing != nil {
			enabled = existing.Enabled
			if existing.Scope != "" {
				scope = existing.Scope
			}
			allowedRunners = existing.AllowedRunnerIDs
			for k, v := range existing.Config {
				cfg[k] = v
			}
		}
		cfg = ApplyConfigDefaults(parsed, cfg)

		rec := store.AppPluginRecord{
			ID:               parsed.ID,
			Name:             parsed.Name,
			Version:          parsed.Version,
			Description:      parsed.Description,
			Icon:             parsed.Icon,
			Runtime:          RuntimeBuiltin,
			Builtin:          true,
			Targets:          parsed.Targets,
			Provides:         parsed.Provides,
			Scope:            scope,
			AllowedRunnerIDs: allowedRunners,
			SourceKind:       "builtin",
			ManifestJSON:     normalizedJSON,
			Enabled:          enabled,
			Config:           cfg,
		}
		if err := h.store.UpsertAppPlugin(ctx, rec, nil); err != nil {
			return err
		}
	}
	return nil
}
