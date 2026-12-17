package prompts

import (
	"strings"
	"testing"
)

func TestBuildSubagentRolesSection(t *testing.T) {
	if got := buildSubagentRolesSection(nil); got != "" {
		t.Fatalf("expected empty section without roles, got %q", got)
	}
	if got := buildSubagentRolesSection([]SubagentRoleInfo{{Slug: "  "}}); got != "" {
		t.Fatalf("expected empty section for blank slugs, got %q", got)
	}

	got := buildSubagentRolesSection([]SubagentRoleInfo{
		{Slug: "explore", Summary: "read-only code search"},
		{Slug: "acp-grok", Summary: "Grok Build\nsearches X", Runners: []string{"run_b", "run_a", "run_a", " "}},
		{Slug: "reviewer"},
	})
	for _, want := range []string{
		"# Subagent roles",
		"- `explore` — read-only code search",
		"- `acp-grok` — Grok Build searches X [runners: run_a, run_b]",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in section:\n%s", want, got)
		}
	}
	if !strings.HasSuffix(got, "- `reviewer`") {
		t.Fatalf("expected trailing role without summary, got:\n%s", got)
	}
}

func TestBuildSystemSectionsIncludesSubagentRoles(t *testing.T) {
	sections := BuildSystemSections(SessionOptions{
		SubagentRoles: []SubagentRoleInfo{{Slug: "acp-grok", Summary: "searches X", Runners: []string{"run_a"}}},
	})
	found := ""
	for _, s := range sections {
		if s.Name == "subagent_roles" {
			found = s.Content
		}
	}
	if found == "" || !strings.Contains(found, "acp-grok") || !strings.Contains(found, "run_a") {
		t.Fatalf("expected subagent_roles section, got %q", found)
	}

	// Subagents do not receive the section (they get their role prompt instead).
	for _, s := range BuildSubagentSections(SessionOptions{
		SubagentType:  SubagentWorker,
		SubagentRoles: []SubagentRoleInfo{{Slug: "explore"}},
	}) {
		if s.Name == "subagent_roles" {
			t.Fatalf("subagent sessions must not receive subagent_roles")
		}
	}
}
