package appplugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
)

var validPluginIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// UIManifest declares optional iframe micro-app slots for a plugin.
type UIManifest struct {
	Entry       string   `json:"entry"`
	Slots       []string `json:"slots,omitempty"` // "rail" | "workbench_tab"
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
}

// SettingOption defines an option for select / multiselect settings fields.
type SettingOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// SettingField declares a declarative settings form field rendered by Nex Settings UI.
type SettingField struct {
	Key         string          `json:"key"`
	Label       string          `json:"label"`
	Type        string          `json:"type"` // "text" | "password" | "number" | "boolean" | "select" | "multiselect"
	Required    bool            `json:"required,omitempty"`
	Placeholder string          `json:"placeholder,omitempty"`
	Default     any             `json:"default,omitempty"`
	Description string          `json:"description,omitempty"`
	Options     []SettingOption `json:"options,omitempty"`
}

// PluginAction declares a user-invocable or cross-plugin action on the plugin backend.
type PluginAction struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// Manifest defines the metadata, runtime, permissions, settings schema, and UI slots of a .nexapp plugin.
type Manifest struct {
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	Version        string         `json:"version"`
	Description    string         `json:"description,omitempty"`
	Icon           string         `json:"icon,omitempty"`
	Runtime        string         `json:"runtime,omitempty"` // "js" (default) | "wasm" (reserved)
	Backend        string         `json:"backend,omitempty"`
	UI             *UIManifest    `json:"ui,omitempty"`
	Provides       []string       `json:"provides,omitempty"`    // e.g. "notify.channel", "sync.provider"
	Permissions    []string       `json:"permissions,omitempty"` // e.g. "http:*", "fs:scope:notes", "secrets", "kv", "scheduler"
	SettingsSchema []SettingField `json:"settings_schema,omitempty"`
	Actions        []PluginAction `json:"actions,omitempty"`
}

// ParseManifest parses and validates manifest.json bytes.
func ParseManifest(raw []byte) (*Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("appplugin: invalid manifest json: %w", err)
	}
	m.ID = strings.TrimSpace(m.ID)
	m.Name = strings.TrimSpace(m.Name)
	m.Version = strings.TrimSpace(m.Version)
	m.Runtime = strings.ToLower(strings.TrimSpace(m.Runtime))
	if m.Runtime == "" {
		m.Runtime = "js"
	}
	if !validPluginIDRe.MatchString(m.ID) {
		return nil, fmt.Errorf("appplugin: invalid plugin id %q", m.ID)
	}
	if m.Name == "" {
		m.Name = m.ID
	}
	if m.Version == "" {
		m.Version = "0.1.0"
	}
	if m.Runtime != "js" && m.Runtime != "wasm" {
		return nil, fmt.Errorf("appplugin: unsupported runtime %q", m.Runtime)
	}
	if m.Backend != "" {
		clean, err := cleanSafeAssetPath(m.Backend)
		if err != nil {
			return nil, fmt.Errorf("appplugin: invalid backend path: %w", err)
		}
		m.Backend = clean
	}
	if m.UI != nil {
		if strings.TrimSpace(m.UI.Entry) == "" {
			return nil, errors.New("appplugin: ui.entry is required when ui is declared")
		}
		clean, err := cleanSafeAssetPath(m.UI.Entry)
		if err != nil {
			return nil, fmt.Errorf("appplugin: invalid ui.entry path: %w", err)
		}
		m.UI.Entry = clean
	}
	return &m, nil
}

func cleanSafeAssetPath(rel string) (string, error) {
	if strings.ContainsRune(rel, 0) {
		return "", errors.New("null byte in path")
	}
	s := strings.ReplaceAll(strings.TrimSpace(rel), `\`, "/")
	s = strings.TrimLeft(s, "/")
	if s == "" {
		return "", errors.New("empty path")
	}
	cleaned := path.Clean(s)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || path.IsAbs(cleaned) {
		return "", fmt.Errorf("unsafe relative path %q", rel)
	}
	return cleaned, nil
}

func (m *Manifest) HasPermission(perm string) bool {
	if m == nil {
		return false
	}
	target := strings.TrimSpace(perm)
	for _, p := range m.Permissions {
		cand := strings.TrimSpace(p)
		if cand == target {
			return true
		}
		if strings.HasSuffix(cand, ":*") {
			prefix := strings.TrimSuffix(cand, "*")
			if strings.HasPrefix(target, prefix) {
				return true
			}
		}
	}
	return false
}

func (m *Manifest) ProvidesCapability(capName string) bool {
	if m == nil {
		return false
	}
	for _, p := range m.Provides {
		if strings.EqualFold(strings.TrimSpace(p), strings.TrimSpace(capName)) {
			return true
		}
	}
	return false
}

// ApplyConfigDefaults populates missing config keys using defaults declared in SettingsSchema.
func ApplyConfigDefaults(m *Manifest, cfg map[string]any) map[string]any {
	out := make(map[string]any, len(cfg))
	for k, v := range cfg {
		out[k] = v
	}
	if m == nil {
		return out
	}
	for _, f := range m.SettingsSchema {
		if f.Type == "password" {
			continue
		}
		if _, exists := out[f.Key]; !exists && f.Default != nil {
			out[f.Key] = f.Default
		}
	}
	return out
}
