package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/nex-harness/nex/pkg/agent"
)

func approvalReq(tool string, args map[string]any) agent.ApprovalRequest {
	raw, _ := json.Marshal(args)
	return agent.ApprovalRequest{ToolName: tool, Arguments: raw}
}

func approveDirectory(g *approvalGrantSet, req agent.ApprovalRequest) {
	req.ApprovalDirectory = g.ApprovalDirectory(req)
	g.RecordApproval(req)
}

func TestApprovalGrantSetCoversSubdirectoriesAfterRootApproval(t *testing.T) {
	workDir := t.TempDir()
	grants := newApprovalGrantSet(workDir)

	// Explicitly grant the project root for a file in that directory.
	rootWrite := approvalReq("write", map[string]any{"file_path": "README.md", "content": "hi"})
	if grants.AutoApproved(rootWrite) {
		t.Fatal("nothing is granted before the first approval")
	}
	approveDirectory(grants, rootWrite)

	// Any new file or freshly created subdirectory inside the project is now covered.
	for _, rel := range []string{"src/a.ts", "src/new/dir/child.ts", "a/b/c/d/e.ts", "README.md"} {
		req := approvalReq("write", map[string]any{"file_path": rel, "content": "x"})
		if !grants.AutoApproved(req) {
			t.Fatalf("expected %q to be covered by the project root grant", rel)
		}
		editReq := approvalReq("edit", map[string]any{"file_path": rel})
		if !grants.AutoApproved(editReq) {
			t.Fatalf("expected edit of %q to be covered by the project root grant", rel)
		}
	}

	// Absolute paths inside the workspace are covered too.
	absReq := approvalReq("write", map[string]any{"file_path": filepath.Join(workDir, "deep", "nested", "f.ts")})
	if !grants.AutoApproved(absReq) {
		t.Fatal("expected absolute path inside the workspace to be covered")
	}
}

func TestApprovalGrantSetIsScopedToApprovedDirectory(t *testing.T) {
	workDir := t.TempDir()
	grants := newApprovalGrantSet(workDir)

	// Approving a file inside src/ grants only src/, not the whole workspace.
	approveDirectory(grants, approvalReq("write", map[string]any{"file_path": "src/a.ts"}))
	if !grants.AutoApproved(approvalReq("write", map[string]any{"file_path": "src/deep/b.ts"})) {
		t.Fatal("expected nested file under the approved directory to be covered")
	}
	if grants.AutoApproved(approvalReq("write", map[string]any{"file_path": "other/c.ts"})) {
		t.Fatal("sibling directory must still require approval")
	}
}

func TestApprovalGrantSetNeverAutoApprovesShellOrOutsidePaths(t *testing.T) {
	workDir := t.TempDir()
	grants := newApprovalGrantSet(workDir)
	approveDirectory(grants, approvalReq("write", map[string]any{"file_path": "README.md"}))

	if grants.AutoApproved(approvalReq("bash", map[string]any{"command": "rm -rf ."})) {
		t.Fatal("shell commands must never be auto-approved by directory grants")
	}
	if grants.AutoApproved(approvalReq("write", map[string]any{"file_path": "/etc/passwd"})) {
		t.Fatal("paths outside the workspace must never be auto-approved")
	}

	// Approving something outside the workspace must not widen access at all.
	outside := newApprovalGrantSet(workDir)
	approveDirectory(outside, approvalReq("write", map[string]any{"file_path": filepath.Join(string(filepath.Separator), "tmp", "outside.txt")}))
	if outside.AutoApproved(approvalReq("write", map[string]any{"file_path": filepath.Join(string(filepath.Separator), "tmp", "outside2.txt")})) {
		t.Fatal("out-of-workspace approvals must not create a grant")
	}
}

func TestApprovalGrantSetHandlesSymlinkedTempDirs(t *testing.T) {
	// macOS resolves /var -> /private/var, so a freshly created subdirectory has no
	// canonical path of its own yet. The grant must still match it.
	workDir := t.TempDir()
	grants := newApprovalGrantSet(workDir)
	approveDirectory(grants, approvalReq("write", map[string]any{"file_path": "README.md"}))

	nested := filepath.Join(workDir, "fresh", "brand", "new", "file.ts")
	if _, err := os.Stat(filepath.Dir(nested)); !os.IsNotExist(err) {
		t.Fatalf("expected the nested directory to not exist yet, stat err=%v", err)
	}
	if !grants.AutoApproved(approvalReq("write", map[string]any{"file_path": nested})) {
		t.Fatalf("expected non-existent nested path %q to be covered", nested)
	}
}

func TestGrantsBoundToWorkspaceAndActualToolPath(t *testing.T) {
	n := &Node{}
	a, b := t.TempDir(), t.TempDir()
	g := n.getOrCreateApprovalGrants("s", a)
	file := func(name string) agent.ApprovalRequest {
		return approvalReq("write", map[string]any{"file_path": name})
	}
	approveDirectory(g, file("src/a.txt"))
	if !n.getOrCreateApprovalGrants("s", a).AutoApproved(file("src/b.txt")) || g.AutoApproved(file(" src/b.txt")) {
		t.Fatal("approval path must match the exact relative path used by write")
	}
	if err := os.Symlink(b, filepath.Join(a, "outside")); err != nil {
		t.Skip(err)
	}
	approveDirectory(g, file("README.md"))
	if g.AutoApproved(file("outside/new.txt")) || g.ApprovalDirectory(file("outside/new.txt")) != "" {
		t.Fatal("workspace symlinks must not grant access to outside directories")
	}
	other := n.getOrCreateApprovalGrants("s", b)
	if other.AutoApproved(file("src/b.txt")) || other.AutoApproved(file(filepath.Join(a, "src/b.txt"))) {
		t.Fatal("workspace switch retained access")
	}
	approveDirectory(other, file("src/c.txt"))
	if !other.AutoApproved(file("src/d.txt")) {
		t.Fatal("new workspace cannot inherit grants")
	}
}

func approveScope(g *approvalGrantSet, req agent.ApprovalRequest) agent.ApprovalScope {
	scope := g.ApprovalScope(req)
	req.ApprovalScopeKind = scope.Kind
	req.ApprovalScopeValue = scope.Value
	req.ApprovalScopeLabel = scope.Label
	g.RecordScopeApproval(req)
	return scope
}

func TestApprovalGrantSetBashCommandPrefixAcrossSubdirectories(t *testing.T) {
	workDir := t.TempDir()
	subA := filepath.Join(workDir, "clients", "web")
	subB := filepath.Join(workDir, "clients", "mobile")
	if err := os.MkdirAll(subA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(subB, 0o755); err != nil {
		t.Fatal(err)
	}
	grants := newApprovalGrantSet(workDir)

	first := approvalReq("bash", map[string]any{"command": "npm --prefix clients/web test"})
	scope := approveScope(grants, first)
	if scope.Kind != "command_prefix" || scope.Value != "npm test" || scope.Label != "npm test" {
		t.Fatalf("unexpected scope: %+v", scope)
	}

	// Same command prefix across different subdirectories, cwd, cd chains, and safe redirections
	covered := []agent.ApprovalRequest{
		approvalReq("bash", map[string]any{"command": "npm --prefix clients/mobile test"}),
		approvalReq("bash", map[string]any{"command": "cd clients/web && npm test"}),
		approvalReq("bash", map[string]any{"command": "cd clients/mobile && npm test 2>&1 | tail -n 10"}),
		approvalReq("bash", map[string]any{"command": "npm test", "cwd": "clients/web"}),
		approvalReq("bash", map[string]any{"command": "npm test", "cwd": subB}),
		approvalReq("bash", map[string]any{"command": "git status && npm --prefix clients/web test"}),
	}
	for _, req := range covered {
		if !grants.AutoApproved(req) {
			t.Fatalf("expected %s to be auto-approved by 'npm test' grant", string(req.Arguments))
		}
	}

	// Different command, outside workspace, unsafe redirection, high-risk, or background must NOT be covered
	notCovered := []agent.ApprovalRequest{
		approvalReq("bash", map[string]any{"command": "npm --prefix clients/web run build"}),
		approvalReq("bash", map[string]any{"command": "npm test", "cwd": "/tmp"}),
		approvalReq("bash", map[string]any{"command": "cd /tmp && npm test"}),
		approvalReq("bash", map[string]any{"command": "npm test > /tmp/out.txt"}),
		approvalReq("bash", map[string]any{"command": "npm test && rm -rf ."}),
		approvalReq("bash", map[string]any{"command": "npm test", "run_in_background": true}),
	}
	for _, req := range notCovered {
		if grants.AutoApproved(req) {
			t.Fatalf("expected %s NOT to be auto-approved", string(req.Arguments))
		}
	}

	// Chained commands require EVERY non-read-only prefix in the chain to be approved
	approveScope(grants, approvalReq("bash", map[string]any{"command": "go build ./..."}))
	if grants.AutoApproved(approvalReq("bash", map[string]any{"command": "go build ./... && go test ./..."})) {
		t.Fatal("chain with unapproved 'go test' must not be auto-approved")
	}
	approveScope(grants, approvalReq("bash", map[string]any{"command": "go test ./pkg/agent"}))
	if !grants.AutoApproved(approvalReq("bash", map[string]any{"command": "go build ./... && go test ./..."})) {
		t.Fatal("chain where all prefixes are approved should be auto-approved")
	}
}

func TestApprovalGrantSetWorkspaceEditsAndToolScopes(t *testing.T) {
	workDir := t.TempDir()
	grants := newApprovalGrantSet(workDir)

	// Root file does not offer redundant workspace_edits scope (ApprovalDirectory already covers root)
	rootScope := grants.ApprovalScope(approvalReq("write", map[string]any{"file_path": "README.md"}))
	if rootScope.Kind != "" {
		t.Fatalf("expected no redundant workspace_edits scope at root, got %+v", rootScope)
	}

	// Subdirectory edit offers workspace_edits scope and covers sibling folders once granted
	subEdit := approvalReq("edit", map[string]any{"file_path": "pkg/runner/a.go"})
	wsScope := approveScope(grants, subEdit)
	if wsScope.Kind != "workspace_edits" {
		t.Fatalf("expected workspace_edits scope, got %+v", wsScope)
	}
	if !grants.AutoApproved(approvalReq("write", map[string]any{"file_path": "clients/web/src/b.tsx"})) {
		t.Fatal("expected sibling directory write to be covered by workspace_edits")
	}
	if grants.AutoApproved(approvalReq("write", map[string]any{"file_path": "/etc/passwd"})) {
		t.Fatal("outside workspace write must never be covered")
	}
	if grants.AutoApproved(approvalReq("bash", map[string]any{"command": "go test ./..."})) {
		t.Fatal("workspace_edits must never cover bash commands")
	}

	// Browser interact vs eval/cdp isolation
	clickScope := approveScope(grants, approvalReq("browser", map[string]any{"action": "click", "ref": "e1"}))
	if clickScope.Kind != "tool" || clickScope.Value != "browser:interact" {
		t.Fatalf("unexpected browser click scope: %+v", clickScope)
	}
	if !grants.AutoApproved(approvalReq("browser", map[string]any{"action": "fill", "ref": "e2", "text": "hi"})) {
		t.Fatal("browser:interact should cover fill")
	}
	if grants.AutoApproved(approvalReq("browser", map[string]any{"action": "eval", "expression": "1+1"})) {
		t.Fatal("browser:interact must not cover eval")
	}

	// Codemode MCP subcall and direct MCP adapter share the same grant key
	mcpScope := approveScope(grants, approvalReq("codemode -> github.create_issue", map[string]any{"title": "bug"}))
	if mcpScope.Kind != "tool" || mcpScope.Value != "mcp:github.create_issue" {
		t.Fatalf("unexpected MCP scope: %+v", mcpScope)
	}
	if !grants.AutoApproved(approvalReq("mcp__github__create_issue", map[string]any{"title": "bug 2"})) {
		t.Fatal("expected direct MCP tool to share codemode session grant")
	}
	if grants.AutoApproved(approvalReq("mcp__github__delete_repo", map[string]any{"repo": "x"})) {
		t.Fatal("MCP grant must be per-tool, not server-wide")
	}

	// Sensitive tools stay one-shot (no scope offered)
	for _, oneShot := range []string{"schedule_task", "exit_worktree"} {
		if sc := grants.ApprovalScope(approvalReq(oneShot, map[string]any{})); sc.Kind != "" {
			t.Fatalf("expected %s to remain one-shot, got %+v", oneShot, sc)
		}
	}

	// High-risk bash surfaces warning and no scope
	hrScope := grants.ApprovalScope(approvalReq("bash", map[string]any{"command": "git reset --hard"}))
	if hrScope.Kind != "" || hrScope.Warning == "" {
		t.Fatalf("expected high-risk warning without grant scope, got %+v", hrScope)
	}

	// Spoofed scope value is rejected
	spoofed := approvalReq("bash", map[string]any{"command": "rm -rf dist"})
	spoofed.ApprovalScopeKind = "command_prefix"
	spoofed.ApprovalScopeValue = "rm"
	grants.RecordScopeApproval(spoofed)
	if grants.AutoApproved(spoofed) {
		t.Fatal("spoofed scope value must be ignored")
	}
}
