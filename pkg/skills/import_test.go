package skills

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDiscoverExternalAndImportSkills(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(t.TempDir(), "myproj")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}

	// Populate Claude user dir skill with scripts + references
	claudeSkill := filepath.Join(home, ".claude", "skills", "pdf-helper")
	_ = os.MkdirAll(filepath.Join(claudeSkill, "scripts"), 0o755)
	_ = os.MkdirAll(filepath.Join(claudeSkill, "references"), 0o755)
	_ = os.WriteFile(filepath.Join(claudeSkill, "SKILL.md"), []byte("---\nname: pdf-helper\ndescription: Extract PDFs\n---\nBody"), 0o644)
	_ = os.WriteFile(filepath.Join(claudeSkill, "scripts", "run.sh"), []byte("#!/bin/sh\necho ok\n"), 0o755)
	_ = os.WriteFile(filepath.Join(claudeSkill, "references", "guide.md"), []byte("# Guide\n"), 0o644)

	// Populate Codex user dir skill + hidden .system dir (should be skipped)
	codexSkill := filepath.Join(home, ".codex", "skills", "codex-review")
	_ = os.MkdirAll(codexSkill, 0o755)
	_ = os.WriteFile(filepath.Join(codexSkill, "SKILL.md"), []byte("---\nname: codex-review\ndescription: Review diffs\n---\nBody"), 0o644)
	_ = os.MkdirAll(filepath.Join(home, ".codex", "skills", ".system", "internal"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".codex", "skills", ".system", "internal", "SKILL.md"), []byte("hidden"), 0o644)

	// Populate Pi user dir standalone .md skill
	piSkillsDir := filepath.Join(home, ".pi", "agent", "skills")
	_ = os.MkdirAll(piSkillsDir, 0o755)
	piSkillFile := filepath.Join(piSkillsDir, "quick-note.md")
	_ = os.WriteFile(piSkillFile, []byte("---\nname: quick-note\ndescription: Quick note skill\n---\nTake notes."), 0o644)

	found := DiscoverExternal(DiscoverExternalOptions{
		HomeDir:       home,
		WorkspacePath: ws,
	})
	if len(found) != 3 {
		t.Fatalf("expected 3 external skills, got %d: %+v", len(found), found)
	}
	if found[0].Agent != "claude" || !found[0].HasScripts || !found[0].HasReferences || found[0].ExistsInGlobal {
		t.Fatalf("unexpected claude skill metadata: %+v", found[0])
	}
	if found[1].Agent != "codex" || found[2].Agent != "pi" {
		t.Fatalf("unexpected agent ordering: %+v", found)
	}

	// 1. Copy Claude & Pi skills into Global (~/.nex/skills)
	resGlobal, err := ImportExternalSkills(ImportSkillsOptions{
		HomeDir:     home,
		TargetScope: "global",
		Overwrite:   false,
		Items: []ImportSkillItem{
			{SourcePath: claudeSkill, TargetName: "pdf-helper"},
			{SourcePath: piSkillFile, TargetName: "quick-note"},
		},
	})
	if err != nil {
		t.Fatalf("ImportExternalSkills global failed: %v", err)
	}
	if resGlobal.ImportedCount != 2 || resGlobal.SkippedCount != 0 || resGlobal.FailedCount != 0 {
		t.Fatalf("unexpected global import result: %+v", resGlobal)
	}
	// Verify bundled script & reference were copied, and standalone .md became SKILL.md
	if _, err := os.Stat(filepath.Join(home, ".nex", "skills", "pdf-helper", "scripts", "run.sh")); err != nil {
		t.Fatalf("expected scripts/run.sh copied: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".nex", "skills", "quick-note", "SKILL.md")); err != nil {
		t.Fatalf("expected quick-note/SKILL.md created: %v", err)
	}

	// Re-discover should now mark pdf-helper and quick-note as ExistsInGlobal=true
	foundAfter := DiscoverExternal(DiscoverExternalOptions{HomeDir: home, WorkspacePath: ws})
	for _, sk := range foundAfter {
		if sk.DirName == "pdf-helper" && !sk.ExistsInGlobal {
			t.Fatalf("expected pdf-helper ExistsInGlobal=true")
		}
		if sk.DirName == "codex-review" && sk.ExistsInGlobal {
			t.Fatalf("expected codex-review ExistsInGlobal=false")
		}
	}

	// 2. Duplicate copy with overwrite=false skips existing skill
	resSkip, err := ImportExternalSkills(ImportSkillsOptions{
		HomeDir:     home,
		TargetScope: "global",
		Overwrite:   false,
		Items:       []ImportSkillItem{{SourcePath: claudeSkill, TargetName: "pdf-helper"}},
	})
	if err != nil {
		t.Fatalf("unexpected error on skip: %v", err)
	}
	if resSkip.SkippedCount != 1 || resSkip.ImportedCount != 0 {
		t.Fatalf("expected skipped=1, got %+v", resSkip)
	}

	// 3. Copy Codex skill into Project (<ws>/.nex/skills)
	resProj, err := ImportExternalSkills(ImportSkillsOptions{
		HomeDir:       home,
		WorkspacePath: ws,
		TargetScope:   "workspace",
		Items:         []ImportSkillItem{{SourcePath: codexSkill, TargetName: "codex-review"}},
	})
	if err != nil {
		t.Fatalf("ImportExternalSkills workspace failed: %v", err)
	}
	if resProj.ImportedCount != 1 {
		t.Fatalf("expected imported=1, got %+v", resProj)
	}
	if _, err := os.Stat(filepath.Join(ws, ".nex", "skills", "codex-review", "SKILL.md")); err != nil {
		t.Fatalf("expected workspace skill copied: %v", err)
	}

	// 4. Reject arbitrary source outside external agent dirs and path traversal names
	outsideDir := filepath.Join(home, "outside-skill")
	_ = os.MkdirAll(outsideDir, 0o755)
	_ = os.WriteFile(filepath.Join(outsideDir, "SKILL.md"), []byte("bad"), 0o644)
	resBad, err := ImportExternalSkills(ImportSkillsOptions{
		HomeDir:     home,
		TargetScope: "global",
		Items: []ImportSkillItem{
			{SourcePath: outsideDir, TargetName: "outside-skill"},
			{SourcePath: claudeSkill, TargetName: "../escape"},
		},
	})
	if err != nil {
		t.Fatalf("unexpected top-level err: %v", err)
	}
	if resBad.FailedCount != 2 || resBad.ImportedCount != 0 {
		t.Fatalf("expected 2 failures for invalid source/name, got %+v", resBad)
	}
}
