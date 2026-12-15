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

func TestApprovalGrantSetCoversSubdirectoriesAfterRootApproval(t *testing.T) {
	workDir := t.TempDir()
	grants := newApprovalGrantSet(workDir)

	// Approving a file at the project root grants the project root itself.
	rootWrite := approvalReq("write", map[string]any{"file_path": "README.md", "content": "hi"})
	if grants.AutoApproved(rootWrite) {
		t.Fatal("nothing is granted before the first approval")
	}
	grants.RecordApproval(rootWrite)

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
	grants.RecordApproval(approvalReq("write", map[string]any{"file_path": "src/a.ts"}))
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
	grants.RecordApproval(approvalReq("write", map[string]any{"file_path": "README.md"}))

	if grants.AutoApproved(approvalReq("bash", map[string]any{"command": "rm -rf ."})) {
		t.Fatal("shell commands must never be auto-approved by directory grants")
	}
	if grants.AutoApproved(approvalReq("write", map[string]any{"file_path": "/etc/passwd"})) {
		t.Fatal("paths outside the workspace must never be auto-approved")
	}

	// Approving something outside the workspace must not widen access at all.
	outside := newApprovalGrantSet(workDir)
	outside.RecordApproval(approvalReq("write", map[string]any{"file_path": filepath.Join(string(filepath.Separator), "tmp", "outside.txt")}))
	if outside.AutoApproved(approvalReq("write", map[string]any{"file_path": filepath.Join(string(filepath.Separator), "tmp", "outside2.txt")})) {
		t.Fatal("out-of-workspace approvals must not create a grant")
	}
}

func TestApprovalGrantSetHandlesSymlinkedTempDirs(t *testing.T) {
	// macOS resolves /var -> /private/var, so a freshly created subdirectory has no
	// canonical path of its own yet. The grant must still match it.
	workDir := t.TempDir()
	grants := newApprovalGrantSet(workDir)
	grants.RecordApproval(approvalReq("write", map[string]any{"file_path": "README.md"}))

	nested := filepath.Join(workDir, "fresh", "brand", "new", "file.ts")
	if _, err := os.Stat(filepath.Dir(nested)); !os.IsNotExist(err) {
		t.Fatalf("expected the nested directory to not exist yet, stat err=%v", err)
	}
	if !grants.AutoApproved(approvalReq("write", map[string]any{"file_path": nested})) {
		t.Fatalf("expected non-existent nested path %q to be covered", nested)
	}
}
