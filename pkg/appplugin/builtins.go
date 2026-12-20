package appplugin

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/nex-harness/nex/pkg/store"
)

const (
	BuiltinBrowserUseID  = "browser-use"
	BuiltinComputerUseID = "computer-use"
)

// BuiltinDefinition describes a compiled-in Nex plugin registered at startup.
type BuiltinDefinition struct {
	Manifest       Manifest
	DefaultEnabled bool
	DefaultConfig  map[string]any
}

// DefaultBuiltins returns the compiled-in official Nex plugins seeded from UserPreferences.
func DefaultBuiltins(prefs store.UserPreferences) []BuiltinDefinition {
	_, browserCfg, _ := BuiltinConfigFromPrefs(BuiltinBrowserUseID, prefs)
	_, computerCfg, _ := BuiltinConfigFromPrefs(BuiltinComputerUseID, prefs)

	return []BuiltinDefinition{
		{
			Manifest: Manifest{
				ID:          BuiltinBrowserUseID,
				Name:        "Browser Use",
				Version:     "1.0.0",
				Description: "Headless or attached Chromium CDP browser automation, screenshots, and live screencast handoff.",
				Icon:        "globe",
				Runtime:     RuntimeBuiltin,
				Targets:     []string{TargetServer, TargetRunner, TargetUI},
				Provides:    []string{"agent.tool", "ui.stream"},
				Permissions: []string{"os:browser"},
				Stream: &StreamManifest{
					Kind:            "screencast",
					SupportsHandoff: true,
					ToolPrefix:      "browser",
				},
				SettingsSchema: []SettingField{
					{
						Key:     "mode",
						Label:   "Browser Mode",
						Type:    "select",
						Default: "managed_cdp",
						Options: []SettingOption{
							{Value: "managed_cdp", Label: "Managed Chromium (CDP)"},
							{Value: "attach_cdp", Label: "Attach External CDP"},
							{Value: "extension_bridge", Label: "Chrome Extension Bridge"},
						},
					},
					{
						Key:     "headless",
						Label:   "Headless Mode",
						Type:    "boolean",
						Default: true,
					},
					{
						Key:     "profile_mode",
						Label:   "Profile Mode",
						Type:    "select",
						Default: "persistent",
						Options: []SettingOption{
							{Value: "persistent", Label: "Persistent"},
							{Value: "ephemeral", Label: "Ephemeral"},
						},
					},
					{
						Key:         "attach_url",
						Label:       "Attach CDP URL",
						Type:        "text",
						Placeholder: "http://127.0.0.1:9222",
					},
					{
						Key:   "executable_path",
						Label: "Browser Executable Path",
						Type:  "text",
					},
					{
						Key:   "download_mirror",
						Label: "Download Mirror URL",
						Type:  "text",
					},
				},
			},
			DefaultEnabled: prefs.BrowserEnabled,
			DefaultConfig:  browserCfg,
		},
		{
			Manifest: Manifest{
				ID:          BuiltinComputerUseID,
				Name:        "Computer Use",
				Version:     "1.0.0",
				Description: "OS desktop observation, keyboard/mouse control, WebRTC display streaming, and interactive handoff.",
				Icon:        "monitor",
				Runtime:     RuntimeBuiltin,
				Targets:     []string{TargetServer, TargetRunner, TargetUI},
				Provides:    []string{"agent.tool", "ui.stream"},
				Permissions: []string{"os:computer", "os:screen", "os:accessibility"},
				Stream: &StreamManifest{
					Kind:            "webrtc",
					SupportsHandoff: true,
					ToolPrefix:      "computer",
				},
				SettingsSchema: []SettingField{
					{
						Key:     "mode",
						Label:   "Control Mode",
						Type:    "select",
						Default: "companion",
						Options: []SettingOption{
							{Value: "companion", Label: "Companion Display"},
							{Value: "host", Label: "Host Desktop"},
							{Value: "sandbox", Label: "Sandbox"},
						},
					},
					{
						Key:     "auto_screenshot",
						Label:   "Auto Screenshot",
						Type:    "boolean",
						Default: true,
					},
					{
						Key:     "max_long_edge",
						Label:   "Max Long Edge (px)",
						Type:    "number",
						Default: 1280,
					},
					{
						Key:     "stream_fps",
						Label:   "Fallback Stream FPS",
						Type:    "number",
						Default: 4,
					},
					{
						Key:     "stream_quality",
						Label:   "Fallback Stream Quality",
						Type:    "number",
						Default: 65,
					},
					{
						Key:     "display_browser_webrtc",
						Label:   "Browser WebRTC Streaming",
						Type:    "boolean",
						Default: true,
					},
					{
						Key:     "display_codec",
						Label:   "Video Codec",
						Type:    "select",
						Default: "auto",
						Options: []SettingOption{
							{Value: "auto", Label: "Auto"},
							{Value: "h264", Label: "H.264"},
							{Value: "h265", Label: "H.265"},
							{Value: "av1", Label: "AV1"},
						},
					},
					{
						Key:     "display_max_fps",
						Label:   "Display Max FPS",
						Type:    "number",
						Default: 30,
					},
					{
						Key:     "display_max_bitrate_kbps",
						Label:   "Display Max Bitrate (kbps)",
						Type:    "number",
						Default: 6000,
					},
					{
						Key:   "display_download_mirror",
						Label: "Display Mirror URL",
						Type:  "text",
					},
				},
			},
			DefaultEnabled: prefs.ComputerEnabled,
			DefaultConfig:  computerCfg,
		},
	}
}

// BuiltinConfigFromPrefs maps UserPreferences fields into the corresponding builtin plugin enabled flag and config map.
func BuiltinConfigFromPrefs(pluginID string, prefs store.UserPreferences) (enabled bool, cfg map[string]any, ok bool) {
	switch pluginID {
	case BuiltinBrowserUseID:
		mode := strings.TrimSpace(prefs.BrowserMode)
		if mode == "" {
			mode = "managed_cdp"
		}
		profileMode := strings.TrimSpace(prefs.BrowserProfileMode)
		if profileMode == "" {
			profileMode = "persistent"
		}
		return prefs.BrowserEnabled, map[string]any{
			"mode":            mode,
			"headless":        prefs.BrowserHeadless,
			"profile_mode":    profileMode,
			"attach_url":      prefs.BrowserAttachURL,
			"executable_path": prefs.BrowserExecutablePath,
			"download_mirror": prefs.BrowserDownloadMirror,
			"allowed_domains": prefs.BrowserAllowedDomains,
			"blocked_domains": prefs.BrowserBlockedDomains,
		}, true
	case BuiltinComputerUseID:
		mode := strings.TrimSpace(prefs.ComputerMode)
		if mode == "" {
			mode = "companion"
		}
		codec := strings.TrimSpace(prefs.DisplayCodec)
		if codec == "" {
			codec = "auto"
		}
		maxLongEdge := prefs.ComputerMaxLongEdge
		if maxLongEdge <= 0 {
			maxLongEdge = 1280
		}
		streamFPS := prefs.ComputerStreamFPS
		if streamFPS <= 0 {
			streamFPS = 4
		}
		streamQuality := prefs.ComputerStreamQuality
		if streamQuality <= 0 {
			streamQuality = 65
		}
		displayFPS := prefs.DisplayMaxFPS
		if displayFPS <= 0 {
			displayFPS = 30
		}
		displayBitrate := prefs.DisplayMaxBitrateKbps
		if displayBitrate <= 0 {
			displayBitrate = 6000
		}
		return prefs.ComputerEnabled, map[string]any{
			"mode":                     mode,
			"auto_screenshot":          prefs.ComputerAutoScreenshot,
			"max_long_edge":            maxLongEdge,
			"stream_fps":               streamFPS,
			"stream_quality":           streamQuality,
			"display_browser_webrtc":   prefs.DisplayBrowserWebRTC,
			"display_codec":            codec,
			"display_max_fps":          displayFPS,
			"display_max_bitrate_kbps": displayBitrate,
			"display_download_mirror":  prefs.DisplayDownloadMirror,
		}, true
	default:
		return false, nil, false
	}
}

// ApplyBuiltinPluginToPrefs writes a builtin plugin's enabled state and config back to UserPreferences.
func ApplyBuiltinPluginToPrefs(pluginID string, enabled bool, cfg map[string]any, prefs *store.UserPreferences) bool {
	if prefs == nil {
		return false
	}
	switch pluginID {
	case BuiltinBrowserUseID:
		prefs.BrowserEnabled = enabled
		if v, ok := cfgString(cfg, "mode"); ok && v != "" {
			prefs.BrowserMode = v
		}
		if v, ok := cfgBool(cfg, "headless"); ok {
			prefs.BrowserHeadless = v
		}
		if v, ok := cfgString(cfg, "profile_mode"); ok && v != "" {
			prefs.BrowserProfileMode = v
		}
		if v, ok := cfgString(cfg, "attach_url"); ok {
			prefs.BrowserAttachURL = v
		}
		if v, ok := cfgString(cfg, "executable_path"); ok {
			prefs.BrowserExecutablePath = v
		}
		if v, ok := cfgString(cfg, "download_mirror"); ok {
			prefs.BrowserDownloadMirror = v
		}
		if v, ok := cfgStringSlice(cfg, "allowed_domains"); ok {
			prefs.BrowserAllowedDomains = v
		}
		if v, ok := cfgStringSlice(cfg, "blocked_domains"); ok {
			prefs.BrowserBlockedDomains = v
		}
		return true
	case BuiltinComputerUseID:
		prefs.ComputerEnabled = enabled
		if v, ok := cfgString(cfg, "mode"); ok && v != "" {
			prefs.ComputerMode = v
		}
		if v, ok := cfgBool(cfg, "auto_screenshot"); ok {
			prefs.ComputerAutoScreenshot = v
		}
		if v, ok := cfgInt(cfg, "max_long_edge"); ok && v > 0 {
			prefs.ComputerMaxLongEdge = v
		}
		if v, ok := cfgInt(cfg, "stream_fps"); ok && v > 0 {
			prefs.ComputerStreamFPS = v
		}
		if v, ok := cfgInt(cfg, "stream_quality"); ok && v > 0 {
			prefs.ComputerStreamQuality = v
		}
		if v, ok := cfgBool(cfg, "display_browser_webrtc"); ok {
			prefs.DisplayBrowserWebRTC = v
		}
		if v, ok := cfgString(cfg, "display_codec"); ok && v != "" {
			prefs.DisplayCodec = v
		}
		if v, ok := cfgInt(cfg, "display_max_fps"); ok && v > 0 {
			prefs.DisplayMaxFPS = v
		}
		if v, ok := cfgInt(cfg, "display_max_bitrate_kbps"); ok && v > 0 {
			prefs.DisplayMaxBitrateKbps = v
		}
		if v, ok := cfgString(cfg, "display_download_mirror"); ok {
			prefs.DisplayDownloadMirror = v
		}
		return true
	default:
		return false
	}
}

func cfgString(cfg map[string]any, key string) (string, bool) {
	if cfg == nil {
		return "", false
	}
	raw, exists := cfg[key]
	if !exists || raw == nil {
		return "", false
	}
	s, ok := raw.(string)
	if !ok {
		return fmt.Sprint(raw), true
	}
	return s, true
}

func cfgStringSlice(cfg map[string]any, key string) ([]string, bool) {
	if cfg == nil {
		return nil, false
	}
	raw, exists := cfg[key]
	if !exists || raw == nil {
		return nil, false
	}
	switch v := raw.(type) {
	case []string:
		return append([]string(nil), v...), true
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s := strings.TrimSpace(fmt.Sprint(item)); s != "" {
				out = append(out, s)
			}
		}
		return out, true
	case string:
		var out []string
		for _, part := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '\n' || r == ';' }) {
			if s := strings.TrimSpace(part); s != "" {
				out = append(out, s)
			}
		}
		return out, true
	default:
		return nil, false
	}
}

func cfgBool(cfg map[string]any, key string) (bool, bool) {
	if cfg == nil {
		return false, false
	}
	raw, exists := cfg[key]
	if !exists || raw == nil {
		return false, false
	}
	switch v := raw.(type) {
	case bool:
		return v, true
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		return b, err == nil
	default:
		return false, false
	}
}

func cfgInt(cfg map[string]any, key string) (int, bool) {
	if cfg == nil {
		return 0, false
	}
	raw, exists := cfg[key]
	if !exists || raw == nil {
		return 0, false
	}
	switch v := raw.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	case json.Number:
		i, err := v.Int64()
		return int(i), err == nil
	case string:
		i, err := strconv.Atoi(strings.TrimSpace(v))
		return i, err == nil
	default:
		return 0, false
	}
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
