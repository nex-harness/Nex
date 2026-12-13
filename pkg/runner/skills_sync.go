package runner

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"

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
