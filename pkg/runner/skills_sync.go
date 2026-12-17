package runner

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/nex-harness/nex/pkg/harness/prompts"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

// Only registry records belong to the server. Never prune workspace/user
// skills or recursively delete directories containing local additions.
func (n *Node) syncSkills(ctx context.Context, skills []store.SkillRecord) {
	root, err := os.OpenRoot(n.cfg.DataDir)
	if err != nil {
		log.Printf("[runner] open skill cache: %v", err)
		return
	}
	defer root.Close()
	previous, err := n.store.ListSkills(ctx)
	if err != nil {
		log.Printf("[runner] list skill cache: %v", err)
		return
	}
	valid := func(name string) bool {
		return filepath.IsLocal(name) && name != "." && !strings.ContainsAny(name, `/\`) && strings.TrimSpace(name) == name
	}
	keep := make(map[string]bool, len(skills))
	for _, sk := range skills {
		if valid(sk.Name) {
			keep[sk.Name] = true
		}
	}
	for _, old := range previous {
		if keep[old.Name] {
			continue
		}
		if err := n.store.DeleteResourceByName(ctx, "skills_registry", "name", old.Name); err != nil {
			log.Printf("[runner] remove skill %q: %v", old.Name, err)
			continue
		}
		if !valid(old.Name) {
			continue
		}
		dir := filepath.Join("skills", old.Name)
		if info, err := root.Lstat(dir); err != nil || !info.IsDir() {
			continue
		}
		path := filepath.Join(dir, "SKILL.md")
		if content, err := root.ReadFile(path); err == nil && string(content) == old.ContentMD {
			if err := root.Remove(path); err == nil {
				_ = root.Remove(dir)
			}
		}
	}
	for _, sk := range skills {
		if !valid(sk.Name) {
			continue
		}
		dir := filepath.Join("skills", sk.Name)
		err := root.MkdirAll(dir, 0700)
		if err == nil {
			err = root.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(sk.ContentMD), 0600)
		}
		if err == nil {
			err = n.store.UpsertSkill(ctx, sk)
		}
		if err != nil {
			log.Printf("[runner] sync skill %q: %v", sk.Name, err)
		}
	}
}

func isValidSkillPathSegment(name string) bool {
	return name != "" && filepath.IsLocal(name) && name != "." && !strings.ContainsAny(name, `/\`) && strings.TrimSpace(name) == name
}

// syncPluginBundleSkills materializes enabled unified plugin bundle skills into
// <DataDir>/plugin-skills/<bundleID>/<skillName>/SKILL.md and prunes disabled or
// removed bundle skills so plugin skills use progressive disclosure instead of
// dumping full ContentMD into every turn's system prompt.
func (n *Node) syncPluginBundleSkills(bundles []protocol.PluginBundleSync) {
	if n == nil || strings.TrimSpace(n.cfg.DataDir) == "" {
		return
	}
	root, err := os.OpenRoot(n.cfg.DataDir)
	if err != nil {
		log.Printf("[runner] open plugin skill cache: %v", err)
		return
	}
	defer root.Close()

	// Track expected relative files under plugin-skills/<bundleID>/<skillName>/SKILL.md.
	expected := make(map[string]string) // relDir -> contentMD
	for _, b := range bundles {
		if !b.Enabled || !isValidSkillPathSegment(b.ID) {
			continue
		}
		for _, sk := range b.Skills {
			name := strings.TrimSpace(sk.Name)
			if !isValidSkillPathSegment(name) {
				continue
			}
			relDir := filepath.Join("plugin-skills", b.ID, name)
			expected[relDir] = strings.TrimSpace(sk.ContentMD)
		}
	}

	// Prune stale files/dirs from plugin-skills/ without touching anything outside it.
	if baseDir, openErr := os.ReadDir(filepath.Join(n.cfg.DataDir, "plugin-skills")); openErr == nil {
		for _, bEntry := range baseDir {
			if !bEntry.IsDir() || !isValidSkillPathSegment(bEntry.Name()) {
				continue
			}
			bundleRel := filepath.Join("plugin-skills", bEntry.Name())
			skEntries, _ := os.ReadDir(filepath.Join(n.cfg.DataDir, bundleRel))
			for _, sEntry := range skEntries {
				if !sEntry.IsDir() || !isValidSkillPathSegment(sEntry.Name()) {
					continue
				}
				relDir := filepath.Join(bundleRel, sEntry.Name())
				if _, keep := expected[relDir]; !keep {
					_ = root.Remove(filepath.Join(relDir, "SKILL.md"))
					_ = root.Remove(relDir)
				}
			}
			// Remove bundle directory if now empty.
			_ = root.Remove(bundleRel)
		}
	}

	for relDir, content := range expected {
		if err := root.MkdirAll(relDir, 0o700); err != nil {
			log.Printf("[runner] mkdir plugin skill %q: %v", relDir, err)
			continue
		}
		if err := root.WriteFile(filepath.Join(relDir, "SKILL.md"), []byte(content), 0o600); err != nil {
			log.Printf("[runner] write plugin skill %q: %v", relDir, err)
		}
	}
}

// pluginBundlePromptSkills returns compact SkillInfo descriptors for all enabled
// plugin bundles, pointing to their materialized SKILL.md files on disk.
func (n *Node) pluginBundlePromptSkills() []prompts.SkillInfo {
	if n == nil {
		return nil
	}
	bundles := n.ListPluginBundles()
	var out []prompts.SkillInfo
	for _, b := range bundles {
		if !b.Enabled || len(b.Skills) == 0 || !isValidSkillPathSegment(b.ID) {
			continue
		}
		for _, sk := range b.Skills {
			name := strings.TrimSpace(sk.Name)
			if !isValidSkillPathSegment(name) {
				continue
			}
			skillPath := ""
			if strings.TrimSpace(n.cfg.DataDir) != "" {
				skillPath = filepath.Join(n.cfg.DataDir, "plugin-skills", b.ID, name, "SKILL.md")
			}
			out = append(out, prompts.SkillInfo{
				Name:        name,
				Description: strings.TrimSpace(sk.Description),
				Path:        skillPath,
			})
		}
	}
	return out
}
