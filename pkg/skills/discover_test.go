package skills

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nex-harness/nex/pkg/store"
)

func writeSkillFile(t *testing.T, baseDir, skillDir, content string) {
	t.Helper()
	dir := filepath.Join(baseDir, skillDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverPrecedenceAndWorkspaceVisibility(t *testing.T) {
	tmp := t.TempDir()
	homeDir := filepath.Join(tmp, "home")
	wsA := filepath.Join(tmp, "repo-a")
	wsB := filepath.Join(tmp, "repo-b")

	// User skill: shared-review & user-only
	writeSkillFile(t, filepath.Join(homeDir, ".agents", "skills"), "shared-review", `---
name: shared-review
description: User-level code review checklist
---
# User review
`)
	writeSkillFile(t, filepath.Join(homeDir, ".claude", "skills"), "user-only", `---
name: user-only
description: Personal formatting helper
---
# Format helper
`)
	// Workspace A overrides shared-review and adds ws-deploy with scripts/
	writeSkillFile(t, filepath.Join(wsA, ".agents", "skills"), "shared-review", `---
name: shared-review
description: Repo A specific code review rules
---
# Repo A review
`)
	writeSkillFile(t, filepath.Join(wsA, ".agents", "skills"), "ws-deploy", `---
name: ws-deploy
description: Deploy Repo A safely
---
# Deploy
`)
	if err := os.MkdirAll(filepath.Join(wsA, ".agents", "skills", "ws-deploy", "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}

	falseVal := false
	rules := map[string]store.SkillVisibilityRule{
		"user-only": {
			WorkspaceOverrides: map[string]bool{
				store.NormalizeWorkspaceKey(wsA): false,
			},
		},
		"ws-deploy": {
			GlobalEnabled: &falseVal,
			WorkspaceOverrides: map[string]bool{
				store.NormalizeWorkspaceKey(wsA): true,
			},
		},
	}

	// Discover in Workspace A
	foundA := Discover(DiscoverOptions{
		WorkspacePath:  wsA,
		HomeDir:        homeDir,
		Rules:          rules,
		IncludeContent: true,
		DisableBuiltin: true,
	})
	if len(foundA) != 4 {
		t.Fatalf("expected 4 discovered entries (including shadowed user shared-review), got %d: %+v", len(foundA), foundA)
	}

	// Verify workspace skill shadows user skill of same name
	var wsShared, userShared, wsDeploy *DiscoveredSkill
	for i := range foundA {
		s := &foundA[i]
		if s.Name == "shared-review" && s.Scope == "workspace" {
			wsShared = s
		}
		if s.Name == "shared-review" && s.Scope == "user" {
			userShared = s
		}
		if s.Name == "ws-deploy" {
			wsDeploy = s
		}
	}
	if wsShared == nil || wsShared.ShadowedBy != "" {
		t.Fatalf("expected workspace shared-review to win precedence, got %+v", wsShared)
	}
	if userShared == nil || userShared.ShadowedBy != "workspace" {
		t.Fatalf("expected user shared-review to be shadowed by workspace, got %+v", userShared)
	}
	if wsDeploy == nil || !wsDeploy.HasScripts || !wsDeploy.WorkspaceEnabled || !wsDeploy.WorkspaceOverridden {
		t.Fatalf("expected ws-deploy to have scripts and be enabled via workspace override, got %+v", wsDeploy)
	}

	// Prompt skills in Workspace A: shared-review (workspace) + ws-deploy (override true); user-only hidden!
	promptA := VisiblePromptSkills(DiscoverOptions{
		WorkspacePath:  wsA,
		HomeDir:        homeDir,
		Rules:          rules,
		DisableBuiltin: true,
	})
	if len(promptA) != 2 {
		t.Fatalf("expected 2 visible prompt skills in wsA, got %d: %+v", len(promptA), promptA)
	}

	// Prompt skills in Workspace B: shared-review (user) + user-only (visible in wsB!)
	promptB := VisiblePromptSkills(DiscoverOptions{
		WorkspacePath:  wsB,
		HomeDir:        homeDir,
		Rules:          rules,
		DisableBuiltin: true,
	})
	if len(promptB) != 2 {
		t.Fatalf("expected 2 visible prompt skills in wsB, got %d: %+v", len(promptB), promptB)
	}
}

func TestSplitFrontmatterYAMLBlockScalars(t *testing.T) {
	rawLiteral := "---\nname: kimi-webbridge\ndescription: |\n  First line of literal description.\n  Second line of literal description.\nlicense: MIT\n---\n# Body\n"
	meta, _ := splitFrontmatter(rawLiteral)
	wantLiteral := "First line of literal description.\nSecond line of literal description."
	if meta["description"] != wantLiteral {
		t.Fatalf("literal block mismatch: got %q, want %q", meta["description"], wantLiteral)
	}
	if meta["license"] != "MIT" {
		t.Fatalf("expected license MIT after block scalar, got %q", meta["license"])
	}

	rawFolded := "---\nname: home-assistant\ndescription: >\n  Control smart home devices\n  via Home Assistant REST API.\n---\n# Body\n"
	meta2, _ := splitFrontmatter(rawFolded)
	wantFolded := "Control smart home devices via Home Assistant REST API."
	if meta2["description"] != wantFolded {
		t.Fatalf("folded block mismatch: got %q, want %q", meta2["description"], wantFolded)
	}
}

func TestDiscoverBuiltinHookCreatorSkill(t *testing.T) {
	tmp := t.TempDir()
	homeDir := filepath.Join(tmp, "home")
	dataDir := filepath.Join(tmp, "data")
	ws := filepath.Join(tmp, "ws")

	found := Discover(DiscoverOptions{
		WorkspacePath:  ws,
		HomeDir:        homeDir,
		DataDir:        dataDir,
		IncludeContent: true,
	})

	var hc, pc *DiscoveredSkill
	for i := range found {
		switch found[i].Name {
		case "hook-creator":
			hc = &found[i]
		case "plugin-creator":
			pc = &found[i]
		}
	}
	if hc == nil {
		t.Fatalf("expected built-in hook-creator skill to be discovered, got %+v", found)
	}
	if pc == nil {
		t.Fatalf("expected built-in plugin-creator skill to be discovered, got %+v", found)
	}
	if pc.Scope != "builtin" || pc.SourceKind != "builtin" || !pc.WorkspaceEnabled || !pc.GlobalEnabled {
		t.Fatalf("unexpected builtin plugin-creator skill metadata: %+v", pc)
	}
	wantPluginPath := filepath.Join(dataDir, "builtin-skills", "plugin-creator", "SKILL.md")
	if pc.FilePath != wantPluginPath {
		t.Fatalf("expected plugin-creator materialized path %q, got %q", wantPluginPath, pc.FilePath)
	}
	if rawPC, rErr := os.ReadFile(wantPluginPath); rErr != nil || len(rawPC) == 0 {
		t.Fatalf("expected plugin-creator SKILL.md to be readable, err=%v len=%d", rErr, len(rawPC))
	}
	if hc.Scope != "builtin" || hc.SourceKind != "builtin" {
		t.Fatalf("unexpected builtin scope/sourceKind: %+v", hc)
	}
	if !hc.WorkspaceEnabled || !hc.GlobalEnabled {
		t.Fatalf("expected built-in hook-creator skill to be enabled by default, got %+v", hc)
	}
	wantPath := filepath.Join(dataDir, "builtin-skills", "hook-creator", "SKILL.md")
	if hc.FilePath != wantPath {
		t.Fatalf("expected materialized path %q, got %q", wantPath, hc.FilePath)
	}
	raw, err := os.ReadFile(wantPath)
	if err != nil || len(raw) == 0 {
		t.Fatalf("expected materialized SKILL.md to be readable, err=%v len=%d", err, len(raw))
	}

	// Workspace override shadows built-in hook-creator
	writeSkillFile(t, filepath.Join(ws, ".nex", "skills"), "hook-creator", "---\nname: hook-creator\ndescription: Custom override\n---\n# Custom\n")
	overridden := Discover(DiscoverOptions{
		WorkspacePath: ws,
		HomeDir:       homeDir,
		DataDir:       dataDir,
	})
	var wsEntry, builtinEntry *DiscoveredSkill
	for i := range overridden {
		if overridden[i].Name == "hook-creator" && overridden[i].Scope == "workspace" {
			wsEntry = &overridden[i]
		}
		if overridden[i].Name == "hook-creator" && overridden[i].Scope == "builtin" {
			builtinEntry = &overridden[i]
		}
	}
	if wsEntry == nil || wsEntry.ShadowedBy != "" {
		t.Fatalf("expected workspace hook-creator to win, got %+v", wsEntry)
	}
	if builtinEntry == nil || builtinEntry.ShadowedBy != "workspace" {
		t.Fatalf("expected builtin hook-creator to be shadowed by workspace, got %+v", builtinEntry)
	}

	// Visibility rule can hide built-in skill
	falseVal := false
	promptSkills := VisiblePromptSkills(DiscoverOptions{
		WorkspacePath: ws,
		HomeDir:       homeDir,
		DataDir:       dataDir,
		Rules: map[string]store.SkillVisibilityRule{
			"hook-creator": {GlobalEnabled: &falseVal},
		},
	})
	for _, ps := range promptSkills {
		if ps.Name == "hook-creator" {
			t.Fatalf("expected hidden hook-creator to be excluded from VisiblePromptSkills")
		}
	}
}
