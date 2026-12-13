package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

func TestConfigSyncLastSkillRuleReset(t *testing.T) {
	ctx := context.Background()
	n := newSessionTestRunner(t, nil)
	ws := n.cfg.WorkspaceDefault
	source, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	skill := store.SkillRecord{Name: "review-reset", Enabled: true, Description: "reset", ContentMD: "body"}
	sync := func(enabled *bool) {
		rules, err := source.SetSkillVisibility(ctx, skill.Name, "workspace", ws, enabled)
		if err != nil {
			t.Fatal(err)
		}
		payload, err := json.Marshal(protocol.ConfigSnapshot{Skills: []store.SkillRecord{skill}, SkillVisibilityRules: rules})
		if err != nil {
			t.Fatal(err)
		}
		var snap protocol.ConfigSnapshot
		if err := json.Unmarshal(payload, &snap); err != nil {
			t.Fatal(err)
		}
		n.ApplyConfigSnapshot(ctx, &snap)
	}
	visible := func() bool {
		for _, s := range loadSkillInfos(ctx, n, ws) {
			if s.Name == skill.Name {
				return true
			}
		}
		return false
	}
	off := false
	sync(&off)
	if visible() {
		t.Fatal("fixture did not disable skill")
	}
	sync(nil)
	serverRules, _ := source.GetSkillVisibilityRules(ctx)
	runnerRules, _ := n.store.GetSkillVisibilityRules(ctx)
	if !visible() {
		t.Fatalf("after reset, server rules=%d runner rules=%d, skill missing from prompt", len(serverRules), len(runnerRules))
	}
}

func TestConfigSyncRemovedSkill(t *testing.T) {
	n := newSessionTestRunner(t, nil)
	ctx := context.Background()
	a := store.SkillRecord{Name: "review-old", Description: "old", ContentMD: "old", Enabled: true}
	b := store.SkillRecord{Name: "review-keep", Description: "keep", ContentMD: "keep", Enabled: true}
	n.ApplyConfigSnapshot(ctx, &protocol.ConfigSnapshot{Skills: []store.SkillRecord{a, b}})
	n.ApplyConfigSnapshot(ctx, &protocol.ConfigSnapshot{Skills: []store.SkillRecord{b}})
	_, diskErr := os.Stat(filepath.Join(n.cfg.DataDir, "skills", a.Name, "SKILL.md"))
	rows, err := n.store.ListSkills(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, sk := range loadSkillInfos(ctx, n, n.cfg.WorkspaceDefault) {
		if sk.Name == a.Name {
			t.Fatalf("withdrawn skill still advertised, registry rows=%d, old SKILL.md exists=%v", len(rows), diskErr == nil)
		}
	}
}

func TestConfigSyncEmptySkillsPreservesUnmanagedFiles(t *testing.T) {
	n := newSessionTestRunner(t, nil)
	ctx := context.Background()
	n.ApplyConfigSnapshot(ctx, &protocol.ConfigSnapshot{Skills: []store.SkillRecord{{Name: "retired", ContentMD: "server data", Enabled: true}}})
	dir := filepath.Join(n.cfg.DataDir, "skills", "retired")
	extra := filepath.Join(dir, "other.md")
	if err := os.WriteFile(extra, []byte("mine"), 0600); err != nil {
		t.Fatal(err)
	}
	n.ApplyConfigSnapshot(ctx, &protocol.ConfigSnapshot{})
	if items, _ := n.store.ListSkills(ctx); len(items) != 1 {
		t.Fatal("partial snapshot cleared skills")
	}
	n.ApplyConfigSnapshot(ctx, &protocol.ConfigSnapshot{SkillsSynced: true})
	if items, _ := n.store.ListSkills(ctx); len(items) != 0 {
		t.Fatal("full empty snapshot kept skills")
	}
	if _, err := os.Stat(filepath.Join(dir, "SKILL.md")); !os.IsNotExist(err) {
		t.Fatal("withdrawn cache file still present")
	}
	if data, err := os.ReadFile(extra); err != nil || string(data) != "mine" {
		t.Fatal("removed unmanaged data")
	}
}
