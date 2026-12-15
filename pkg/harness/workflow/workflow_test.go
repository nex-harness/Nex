package workflow

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiscoverBuiltinsAndWorkspaceFiles(t *testing.T) {
	tmp := t.TempDir()
	wfDir := filepath.Join(tmp, ".nex", "workflows")
	if err := os.MkdirAll(wfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mdContent := `---
title: Release Check
description: Verify git status and run tests
thinking_effort: medium
---
Check release readiness for {{args}}`
	if err := os.WriteFile(filepath.Join(wfDir, "release-check.md"), []byte(mdContent), 0o644); err != nil {
		t.Fatal(err)
	}
	tsContent := `// Build and test pipeline
const out: string = wf.step("echo", () => wf.bash("echo hi"));
return out;`
	if err := os.WriteFile(filepath.Join(wfDir, "ci-check.ts"), []byte(tsContent), 0o644); err != nil {
		t.Fatal(err)
	}

	defs := Discover(tmp, nil)
	if len(defs) < 5 {
		t.Fatalf("expected at least 5 workflows (3 builtins + 2 workspace), got %d", len(defs))
	}

	rel, ok := Find(tmp, nil, "/release-check")
	if !ok {
		t.Fatalf("expected to find release-check workflow")
	}
	if rel.Kind != KindPrompt || rel.ThinkingEffort != "medium" {
		t.Fatalf("unexpected release-check metadata: %+v", rel)
	}
	rendered := RenderPrompt(rel, "v0.7.0")
	if !strings.Contains(rendered, "v0.7.0") {
		t.Fatalf("expected rendered prompt to contain args, got %q", rendered)
	}

	ci, ok := Find(tmp, nil, "ci-check")
	if !ok || ci.Kind != KindCode || ci.Description != "Build and test pipeline" {
		t.Fatalf("unexpected ci-check definition: %+v (ok=%v)", ci, ok)
	}
}

func TestExecuteCodeWorkflow(t *testing.T) {
	def := Definition{
		Name: "demo-ci",
		Kind: KindCode,
		Body: `
const msg: string = wf.step("run-tests", () => {
  const res = wf.bash("go test ./...");
  wf.state.set("last", res);
  return res;
});
wf.log("done:", wf.args);
return "OK:" + wf.state.get("last") + ":" + msg;
`,
	}

	var steps []StepEvent
	res, err := ExecuteCodeWorkflow(context.Background(), def, "pkg/agent", RuntimeCallbacks{
		RunBash: func(ctx context.Context, command string) (string, error) {
			return "PASS", nil
		},
		OnStep: func(ev StepEvent) {
			steps = append(steps, ev)
		},
	})
	if err != nil {
		t.Fatalf("ExecuteCodeWorkflow failed: %v", err)
	}
	if res.Output != "OK:PASS:PASS" {
		t.Fatalf("unexpected output: %q", res.Output)
	}
	if len(steps) != 2 || steps[0].Status != StepRunning || steps[1].Status != StepCompleted {
		t.Fatalf("unexpected step events: %+v", steps)
	}
	if len(res.Logs) != 1 || res.Logs[0] != "done: pkg/agent" {
		t.Fatalf("unexpected logs: %+v", res.Logs)
	}
}

func TestDiscoverPluginWorkflowsPrecedenceAndConflictAliases(t *testing.T) {
	workDir := t.TempDir()
	wfDir := filepath.Join(workDir, ".nex", "workflows")
	if err := os.MkdirAll(wfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wfDir, "review.md"), []byte("Workspace review {{args}}"), 0o644); err != nil {
		t.Fatal(err)
	}

	extra := []Definition{
		{Name: "review", Kind: KindPrompt, Source: SourcePlugin, PluginID: "plugin-a", Body: "Plugin A review {{args}}"},
		{Name: "review", Kind: KindPrompt, Source: SourcePlugin, PluginID: "plugin-b", Body: "Plugin B review {{args}}"},
		{Name: "deploy", Kind: KindPrompt, Source: SourcePlugin, PluginID: "plugin-a", Body: "Plugin A deploy {{args}}"},
		{Name: "boost", Kind: KindPrompt, Source: SourcePlugin, PluginID: "plugin-a", Body: "Plugin A boost {{args}}"},
		{Name: "deploy", Kind: KindPrompt, Source: SourceServer, Body: "Server deploy {{args}}"},
	}

	// Workspace overrides plugin on /review, while preserving plugin-a:review and plugin-b:review aliases.
	rev, ok := Find(workDir, extra, "/review")
	if !ok || rev.Source != SourceWorkspace || !strings.Contains(rev.Body, "Workspace review") {
		t.Fatalf("expected workspace to override plugin on /review, got %+v (ok=%v)", rev, ok)
	}
	revA, ok := Find(workDir, extra, "/plugin-a:review")
	if !ok || revA.PluginID != "plugin-a" || !strings.Contains(revA.Body, "Plugin A review") {
		t.Fatalf("expected /plugin-a:review alias preserved, got %+v (ok=%v)", revA, ok)
	}
	revB, ok := Find(workDir, extra, "plugin-b:review")
	if !ok || revB.PluginID != "plugin-b" || !strings.Contains(revB.Body, "Plugin B review") {
		t.Fatalf("expected plugin-b:review alias preserved, got %+v (ok=%v)", revB, ok)
	}

	// Server overrides plugin on /deploy, while preserving plugin-a:deploy alias.
	dep, ok := Find(workDir, extra, "deploy")
	if !ok || dep.Source != SourceServer {
		t.Fatalf("expected server to override plugin on deploy, got %+v (ok=%v)", dep, ok)
	}
	depA, ok := Find(workDir, extra, "plugin-a:deploy")
	if !ok || depA.Source != SourcePlugin || !strings.Contains(depA.Body, "Plugin A deploy") {
		t.Fatalf("expected plugin-a:deploy alias preserved, got %+v (ok=%v)", depA, ok)
	}

	// Plugin overrides builtin (/boost).
	boost, ok := Find(workDir, extra, "boost")
	if !ok || boost.Source != SourcePlugin || !strings.Contains(boost.Body, "Plugin A boost") {
		t.Fatalf("expected plugin to override builtin /boost, got %+v (ok=%v)", boost, ok)
	}
}
