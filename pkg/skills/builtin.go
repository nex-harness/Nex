package skills

import (
	"bytes"
	"embed"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

//go:embed all:builtin
var builtinSkillsFS embed.FS

// discoverBuiltinSkills reads embedded built-in skills and materializes their SKILL.md
// files into <dataDir>/builtin-skills/<name>/SKILL.md (when dataDir is set) so the agent's
// standard file-reading tools can read the referenced skill path on demand.
func discoverBuiltinSkills(dataDir string, includeContent bool) []DiscoveredSkill {
	entries, err := fs.ReadDir(builtinSkillsFS, "builtin")
	if err != nil {
		return nil
	}

	var out []DiscoveredSkill
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		embeddedPath := "builtin/" + entry.Name() + "/SKILL.md"
		raw, err := builtinSkillsFS.ReadFile(embeddedPath)
		if err != nil {
			continue
		}

		filePath := ""
		sourceDir := ""
		if strings.TrimSpace(dataDir) != "" {
			targetDir := filepath.Join(dataDir, "builtin-skills", entry.Name())
			targetFile := filepath.Join(targetDir, "SKILL.md")
			if materializeBuiltinFile(targetFile, raw) == nil {
				sourceDir = targetDir
				filePath = targetFile
			}
		}

		sk := parseSkillMarkdown(
			entry.Name(),
			string(raw),
			scanRoot{
				dir:        sourceDir,
				scope:      "builtin",
				sourceKind: "builtin",
			},
			sourceDir,
			filePath,
			includeContent,
		)
		out = append(out, sk)
	}
	return out
}

func materializeBuiltinFile(targetFile string, content []byte) error {
	if existing, err := os.ReadFile(targetFile); err == nil && bytes.Equal(existing, content) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(targetFile), 0o755); err != nil {
		return err
	}
	return os.WriteFile(targetFile, content, 0o644)
}
