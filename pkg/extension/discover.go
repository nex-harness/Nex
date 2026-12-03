package extension

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// LocalPlugin represents a JS/TS plugin file discovered on disk under
// <workspace>/.nex/plugins or ~/.nex/plugins.
type LocalPlugin struct {
	Name       string `json:"name"`
	Scope      string `json:"scope"`       // "workspace" | "user"
	SourceKind string `json:"source_kind"` // ".nex/plugins" | "~/.nex/plugins"
	FilePath   string `json:"file_path"`
	SourceTS   string `json:"source_ts"`
}

type pluginScanRoot struct {
	dir        string
	scope      string
	sourceKind string
}

// DiscoverLocalPlugins scans workspace (<workspace>/.nex/plugins) and user (~/.nex/plugins)
// directories for .ts/.js plugin files and directory entrypoints (index.ts/index.js).
// Workspace plugins shadow user plugins with the same name.
func DiscoverLocalPlugins(workspacePath, homeDir string) []LocalPlugin {
	home := strings.TrimSpace(homeDir)
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	ws := strings.TrimSpace(workspacePath)

	var roots []pluginScanRoot
	if ws != "" {
		roots = append(roots, pluginScanRoot{
			dir:        filepath.Join(ws, ".nex", "plugins"),
			scope:      "workspace",
			sourceKind: ".nex/plugins",
		})
	}
	if home != "" {
		roots = append(roots, pluginScanRoot{
			dir:        filepath.Join(home, ".nex", "plugins"),
			scope:      "user",
			sourceKind: "~/.nex/plugins",
		})
	}

	var out []LocalPlugin
	seen := make(map[string]bool)

	for _, root := range roots {
		found := scanPluginsDir(root)
		for _, pl := range found {
			if seen[pl.Name] {
				continue
			}
			seen[pl.Name] = true
			out = append(out, pl)
		}
	}
	return out
}

func scanPluginsDir(root pluginScanRoot) []LocalPlugin {
	entries, err := os.ReadDir(root.dir)
	if err != nil {
		return nil
	}

	var out []LocalPlugin
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
			continue
		}
		fullPath := filepath.Join(root.dir, name)
		info, err := os.Stat(fullPath)
		if err != nil {
			continue
		}

		if info.IsDir() {
			for _, candidate := range []string{"index.ts", "index.js"} {
				idxPath := filepath.Join(fullPath, candidate)
				raw, rErr := os.ReadFile(idxPath)
				if rErr != nil {
					continue
				}
				out = append(out, LocalPlugin{
					Name:       name,
					Scope:      root.scope,
					SourceKind: root.sourceKind,
					FilePath:   idxPath,
					SourceTS:   string(raw),
				})
				break
			}
			continue
		}

		lower := strings.ToLower(name)
		if strings.HasSuffix(lower, ".d.ts") ||
			strings.HasSuffix(lower, ".test.ts") ||
			strings.HasSuffix(lower, ".spec.ts") ||
			strings.HasSuffix(lower, ".test.js") ||
			strings.HasSuffix(lower, ".spec.js") {
			continue
		}

		var pluginName string
		switch {
		case strings.HasSuffix(lower, ".ts"):
			pluginName = name[:len(name)-3]
		case strings.HasSuffix(lower, ".js"):
			pluginName = name[:len(name)-3]
		default:
			continue
		}
		if pluginName == "" {
			continue
		}
		raw, rErr := os.ReadFile(fullPath)
		if rErr != nil {
			continue
		}
		out = append(out, LocalPlugin{
			Name:       pluginName,
			Scope:      root.scope,
			SourceKind: root.sourceKind,
			FilePath:   fullPath,
			SourceTS:   string(raw),
		})
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}
