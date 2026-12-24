package skills

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/nex-harness/nex/pkg/store"
)

// ExternalSkill describes a skill discovered in another coding agent's skills directory
// that can be copied into Nex's global (~/.nex/skills) or project (<workspace>/.nex/skills) directory.
type ExternalSkill struct {
	Name              string `json:"name"`
	DirName           string `json:"dir_name"`
	Description       string `json:"description"`
	Agent             string `json:"agent"`        // "claude" | "codex" | "pi" | "agents" | "cursor" | "gemini" | "opencode"
	SourceScope       string `json:"source_scope"` // "user" | "workspace"
	SourceKind        string `json:"source_kind"`
	SourcePath        string `json:"source_path"`
	FilePath          string `json:"file_path"`
	IsDir             bool   `json:"is_dir"`
	HasScripts        bool   `json:"has_scripts,omitempty"`
	HasReferences     bool   `json:"has_references,omitempty"`
	HasAssets         bool   `json:"has_assets,omitempty"`
	ExistsInGlobal    bool   `json:"exists_in_global"`
	ExistsInWorkspace bool   `json:"exists_in_workspace"`
}

// DiscoverExternalOptions configures external agent skill scanning.
type DiscoverExternalOptions struct {
	HomeDir       string
	WorkspacePath string
}

// ImportSkillItem identifies one external skill to copy into Nex.
type ImportSkillItem struct {
	SourcePath string `json:"source_path"`
	TargetName string `json:"target_name,omitempty"`
}

// ImportSkillsOptions configures copying external agent skills into Nex.
type ImportSkillsOptions struct {
	HomeDir       string
	WorkspacePath string
	TargetScope   string // "global" | "workspace"
	Overwrite     bool
	Items         []ImportSkillItem
}

// ImportedSkillOutcome reports the result for a single imported skill item.
type ImportedSkillOutcome struct {
	Name       string `json:"name"`
	SourcePath string `json:"source_path"`
	TargetPath string `json:"target_path,omitempty"`
	Status     string `json:"status"` // "imported" | "skipped" | "error"
	Reason     string `json:"reason,omitempty"`
}

// ImportSkillsResult summarizes a batch external skill copy operation.
type ImportSkillsResult struct {
	TargetScope   string                 `json:"target_scope"`
	TargetDir     string                 `json:"target_dir"`
	ImportedCount int                    `json:"imported_count"`
	SkippedCount  int                    `json:"skipped_count"`
	FailedCount   int                    `json:"failed_count"`
	Items         []ImportedSkillOutcome `json:"items"`
}

type externalSkillRoot struct {
	agent      string
	scope      string
	sourceKind string
	dir        string
}

func externalSkillRoots(home, ws string) []externalSkillRoot {
	var roots []externalSkillRoot
	if home != "" {
		roots = append(roots,
			externalSkillRoot{agent: "claude", scope: "user", sourceKind: "~/.claude/skills", dir: filepath.Join(home, ".claude", "skills")},
			externalSkillRoot{agent: "codex", scope: "user", sourceKind: "~/.codex/skills", dir: filepath.Join(home, ".codex", "skills")},
			externalSkillRoot{agent: "pi", scope: "user", sourceKind: "~/.pi/agent/skills", dir: filepath.Join(home, ".pi", "agent", "skills")},
			externalSkillRoot{agent: "zcode", scope: "user", sourceKind: "~/.zcode/skills", dir: filepath.Join(home, ".zcode", "skills")},
			externalSkillRoot{agent: "agents", scope: "user", sourceKind: "~/.agents/skills", dir: filepath.Join(home, ".agents", "skills")},
			externalSkillRoot{agent: "cursor", scope: "user", sourceKind: "~/.cursor/skills", dir: filepath.Join(home, ".cursor", "skills")},
			externalSkillRoot{agent: "gemini", scope: "user", sourceKind: "~/.gemini/skills", dir: filepath.Join(home, ".gemini", "skills")},
			externalSkillRoot{agent: "opencode", scope: "user", sourceKind: "~/.config/opencode/skills", dir: filepath.Join(home, ".config", "opencode", "skills")},
		)
	}
	if ws != "" {
		roots = append(roots,
			externalSkillRoot{agent: "claude", scope: "workspace", sourceKind: ".claude/skills", dir: filepath.Join(ws, ".claude", "skills")},
			externalSkillRoot{agent: "codex", scope: "workspace", sourceKind: ".codex/skills", dir: filepath.Join(ws, ".codex", "skills")},
			externalSkillRoot{agent: "pi", scope: "workspace", sourceKind: ".pi/skills", dir: filepath.Join(ws, ".pi", "skills")},
			externalSkillRoot{agent: "zcode", scope: "workspace", sourceKind: ".zcode/skills", dir: filepath.Join(ws, ".zcode", "skills")},
			externalSkillRoot{agent: "agents", scope: "workspace", sourceKind: ".agents/skills", dir: filepath.Join(ws, ".agents", "skills")},
			externalSkillRoot{agent: "cursor", scope: "workspace", sourceKind: ".cursor/skills", dir: filepath.Join(ws, ".cursor", "skills")},
			externalSkillRoot{agent: "gemini", scope: "workspace", sourceKind: ".gemini/skills", dir: filepath.Join(ws, ".gemini", "skills")},
			externalSkillRoot{agent: "opencode", scope: "workspace", sourceKind: ".opencode/skills", dir: filepath.Join(ws, ".opencode", "skills")},
		)
	}
	return roots
}

// DiscoverExternal scans external coding agent skill directories (Claude, Codex, Pi, .agents,
// Cursor, Gemini, OpenCode) and annotates whether each skill already exists in Nex's global
// (~/.nex/skills) or workspace (<ws>/.nex/skills) directories.
func DiscoverExternal(opts DiscoverExternalOptions) []ExternalSkill {
	home := strings.TrimSpace(opts.HomeDir)
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	ws := store.NormalizeWorkspaceKey(opts.WorkspacePath)

	globalTargetDir := ""
	if home != "" {
		globalTargetDir = filepath.Join(home, ".nex", "skills")
	}
	wsTargetDir := ""
	if ws != "" {
		wsTargetDir = filepath.Join(ws, ".nex", "skills")
	}

	var out []ExternalSkill
	for _, root := range externalSkillRoots(home, ws) {
		entries, err := os.ReadDir(root.dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			fullPath := filepath.Join(root.dir, entry.Name())
			info, err := os.Stat(fullPath)
			if err != nil {
				continue
			}
			if info.IsDir() {
				skillFile := filepath.Join(fullPath, "SKILL.md")
				raw, err := os.ReadFile(skillFile)
				if err != nil {
					continue
				}
				dirName := entry.Name()
				parsed := parseSkillMarkdown(dirName, string(raw), scanRoot{
					dir:        root.dir,
					scope:      root.scope,
					sourceKind: root.sourceKind,
				}, fullPath, skillFile, false)
				out = append(out, ExternalSkill{
					Name:              parsed.Name,
					DirName:           dirName,
					Description:       parsed.Description,
					Agent:             root.agent,
					SourceScope:       root.scope,
					SourceKind:        root.sourceKind,
					SourcePath:        fullPath,
					FilePath:          skillFile,
					IsDir:             true,
					HasScripts:        dirExists(filepath.Join(fullPath, "scripts")),
					HasReferences:     dirExists(filepath.Join(fullPath, "references")),
					HasAssets:         dirExists(filepath.Join(fullPath, "assets")),
					ExistsInGlobal:    skillExistsInTarget(globalTargetDir, dirName),
					ExistsInWorkspace: skillExistsInTarget(wsTargetDir, dirName),
				})
			} else if strings.HasSuffix(strings.ToLower(entry.Name()), ".md") && strings.ToUpper(entry.Name()) != "README.MD" {
				raw, err := os.ReadFile(fullPath)
				if err != nil {
					continue
				}
				dirName := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
				parsed := parseSkillMarkdown(dirName, string(raw), scanRoot{
					dir:        root.dir,
					scope:      root.scope,
					sourceKind: root.sourceKind,
				}, root.dir, fullPath, false)
				out = append(out, ExternalSkill{
					Name:              parsed.Name,
					DirName:           dirName,
					Description:       parsed.Description,
					Agent:             root.agent,
					SourceScope:       root.scope,
					SourceKind:        root.sourceKind,
					SourcePath:        fullPath,
					FilePath:          fullPath,
					IsDir:             false,
					ExistsInGlobal:    skillExistsInTarget(globalTargetDir, dirName),
					ExistsInWorkspace: skillExistsInTarget(wsTargetDir, dirName),
				})
			}
		}
	}

	agentRank := map[string]int{
		"claude":   0,
		"codex":    1,
		"pi":       2,
		"zcode":    3,
		"agents":   4,
		"cursor":   5,
		"gemini":   6,
		"opencode": 7,
	}
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := agentRank[out[i].Agent], agentRank[out[j].Agent]
		if ri != rj {
			return ri < rj
		}
		if out[i].SourceScope != out[j].SourceScope {
			return out[i].SourceScope < out[j].SourceScope
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	if out == nil {
		return []ExternalSkill{}
	}
	return out
}

func skillExistsInTarget(targetRoot, dirName string) bool {
	if targetRoot == "" || dirName == "" {
		return false
	}
	if _, err := os.Stat(filepath.Join(targetRoot, dirName, "SKILL.md")); err == nil {
		return true
	}
	if _, err := os.Stat(filepath.Join(targetRoot, dirName+".md")); err == nil {
		return true
	}
	return false
}

// ImportExternalSkills copies selected skills from external agent skill directories into
// Nex's global (~/.nex/skills) or project (<workspace>/.nex/skills) directory.
func ImportExternalSkills(opts ImportSkillsOptions) (ImportSkillsResult, error) {
	home := strings.TrimSpace(opts.HomeDir)
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	ws := store.NormalizeWorkspaceKey(opts.WorkspacePath)

	scope := strings.ToLower(strings.TrimSpace(opts.TargetScope))
	if scope == "" || scope == "user" {
		scope = "global"
	}
	if scope == "project" {
		scope = "workspace"
	}

	var targetDir string
	switch scope {
	case "global":
		if home == "" {
			return ImportSkillsResult{}, errors.New("cannot determine home directory for global skills")
		}
		targetDir = filepath.Join(home, ".nex", "skills")
	case "workspace":
		if ws == "" {
			return ImportSkillsResult{}, errors.New("workspace_path is required when importing skills to a project")
		}
		st, err := os.Stat(ws)
		if err != nil || !st.IsDir() {
			return ImportSkillsResult{}, fmt.Errorf("workspace directory does not exist: %s", ws)
		}
		targetDir = filepath.Join(ws, ".nex", "skills")
	default:
		return ImportSkillsResult{}, fmt.Errorf("invalid target_scope %q (must be global or workspace)", opts.TargetScope)
	}

	if len(opts.Items) == 0 {
		return ImportSkillsResult{}, errors.New("no skills selected to import")
	}

	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return ImportSkillsResult{}, fmt.Errorf("create target skills directory: %w", err)
	}

	allowedRoots := externalSkillRoots(home, ws)
	res := ImportSkillsResult{
		TargetScope: scope,
		TargetDir:   targetDir,
		Items:       make([]ImportedSkillOutcome, 0, len(opts.Items)),
	}

	for _, item := range opts.Items {
		outcome := copySingleExternalSkill(item, allowedRoots, targetDir, opts.Overwrite)
		res.Items = append(res.Items, outcome)
		switch outcome.Status {
		case "imported":
			res.ImportedCount++
		case "skipped":
			res.SkippedCount++
		default:
			res.FailedCount++
		}
	}
	return res, nil
}

func copySingleExternalSkill(item ImportSkillItem, allowedRoots []externalSkillRoot, targetDir string, overwrite bool) ImportedSkillOutcome {
	rawSource := strings.TrimSpace(item.SourcePath)
	if rawSource == "" || !filepath.IsAbs(rawSource) {
		return ImportedSkillOutcome{
			Name:       item.TargetName,
			SourcePath: rawSource,
			Status:     "error",
			Reason:     "source_path must be an absolute path",
		}
	}

	resolvedSource, err := validateExternalSkillSource(rawSource, allowedRoots)
	if err != nil {
		return ImportedSkillOutcome{
			Name:       item.TargetName,
			SourcePath: rawSource,
			Status:     "error",
			Reason:     err.Error(),
		}
	}

	st, err := os.Stat(resolvedSource)
	if err != nil {
		return ImportedSkillOutcome{
			Name:       item.TargetName,
			SourcePath: rawSource,
			Status:     "error",
			Reason:     err.Error(),
		}
	}

	targetName := strings.TrimSpace(item.TargetName)
	if targetName == "" {
		base := filepath.Base(rawSource)
		if !st.IsDir() {
			base = strings.TrimSuffix(base, filepath.Ext(base))
		}
		targetName = base
	}
	if !isSafeSkillDirName(targetName) {
		return ImportedSkillOutcome{
			Name:       targetName,
			SourcePath: rawSource,
			Status:     "error",
			Reason:     fmt.Sprintf("invalid skill name %q", targetName),
		}
	}

	destDir := filepath.Join(targetDir, targetName)
	if _, statErr := os.Stat(destDir); statErr == nil {
		if !overwrite {
			return ImportedSkillOutcome{
				Name:       targetName,
				SourcePath: rawSource,
				TargetPath: destDir,
				Status:     "skipped",
				Reason:     "already_exists",
			}
		}
		if rmErr := os.RemoveAll(destDir); rmErr != nil {
			return ImportedSkillOutcome{
				Name:       targetName,
				SourcePath: rawSource,
				TargetPath: destDir,
				Status:     "error",
				Reason:     fmt.Sprintf("remove existing target: %v", rmErr),
			}
		}
	}

	if st.IsDir() {
		if _, err := os.Stat(filepath.Join(resolvedSource, "SKILL.md")); err != nil {
			return ImportedSkillOutcome{
				Name:       targetName,
				SourcePath: rawSource,
				Status:     "error",
				Reason:     "source directory does not contain SKILL.md",
			}
		}
		if err := copySkillDirSafe(resolvedSource, destDir); err != nil {
			_ = os.RemoveAll(destDir)
			return ImportedSkillOutcome{
				Name:       targetName,
				SourcePath: rawSource,
				TargetPath: destDir,
				Status:     "error",
				Reason:     err.Error(),
			}
		}
	} else {
		if !strings.HasSuffix(strings.ToLower(resolvedSource), ".md") {
			return ImportedSkillOutcome{
				Name:       targetName,
				SourcePath: rawSource,
				Status:     "error",
				Reason:     "source file must be a markdown (.md) skill file",
			}
		}
		if err := os.MkdirAll(destDir, 0o755); err != nil {
			return ImportedSkillOutcome{
				Name:       targetName,
				SourcePath: rawSource,
				TargetPath: destDir,
				Status:     "error",
				Reason:     err.Error(),
			}
		}
		if err := copyFileContents(resolvedSource, filepath.Join(destDir, "SKILL.md"), 0o644); err != nil {
			_ = os.RemoveAll(destDir)
			return ImportedSkillOutcome{
				Name:       targetName,
				SourcePath: rawSource,
				TargetPath: destDir,
				Status:     "error",
				Reason:     err.Error(),
			}
		}
	}

	return ImportedSkillOutcome{
		Name:       targetName,
		SourcePath: rawSource,
		TargetPath: destDir,
		Status:     "imported",
	}
}

func validateExternalSkillSource(rawPath string, allowedRoots []externalSkillRoot) (string, error) {
	clean := filepath.Clean(rawPath)
	// First verify the syntactic path is directly under an allowed root (depth 1) so symlinks
	// inside e.g. ~/.claude/skills/foo -> /opt/shared-skill are still allowed when the link entry itself
	// lives inside the external skills directory, while arbitrary paths outside are rejected.
	underRoot := false
	for _, r := range allowedRoots {
		rootClean := filepath.Clean(r.dir)
		rel, err := filepath.Rel(rootClean, clean)
		if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !strings.ContainsRune(rel, filepath.Separator) {
			underRoot = true
			break
		}
	}
	if !underRoot {
		return "", errors.New("source_path is outside allowed external agent skill directories")
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", fmt.Errorf("source skill not accessible: %w", err)
	}
	return resolved, nil
}

func isSafeSkillDirName(name string) bool {
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return false
	}
	if strings.ContainsAny(name, `/\`) || strings.TrimSpace(name) != name {
		return false
	}
	return filepath.IsLocal(name)
}

func copySkillDirSafe(srcRoot, dstRoot string) error {
	resolvedSrcRoot, err := filepath.EvalSymlinks(srcRoot)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dstRoot, 0o755); err != nil {
		return err
	}
	return filepath.WalkDir(resolvedSrcRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		name := d.Name()
		if p != resolvedSrcRoot {
			if name == ".DS_Store" || name == "Thumbs.db" {
				return nil
			}
			if d.IsDir() && name == ".git" {
				return filepath.SkipDir
			}
		}
		rel, err := filepath.Rel(resolvedSrcRoot, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		dstPath := filepath.Join(dstRoot, rel)

		// Guard against escaping symlinks inside the skill tree.
		if d.Type()&os.ModeSymlink != 0 {
			target, err := filepath.EvalSymlinks(p)
			if err != nil {
				return nil // skip broken symlinks
			}
			checkRel, err := filepath.Rel(resolvedSrcRoot, target)
			if err != nil || checkRel == ".." || strings.HasPrefix(checkRel, ".."+string(filepath.Separator)) {
				return nil // refuse to follow symlinks escaping the skill directory
			}
			targetInfo, err := os.Stat(target)
			if err != nil {
				return nil
			}
			if targetInfo.IsDir() {
				return os.MkdirAll(dstPath, 0o755)
			}
			return copyFileContents(target, dstPath, targetInfo.Mode().Perm())
		}

		if d.IsDir() {
			return os.MkdirAll(dstPath, 0o755)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := info.Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		return copyFileContents(p, dstPath, mode)
	})
}

func copyFileContents(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
