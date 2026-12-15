package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/harness/tools"
)

// approvalGrantSet remembers directories the user already allowed in a session so
// interactive mode stops re-prompting for every new file or subdirectory inside
// them. Grants are scoped to the session workspace: approving a path outside the
// workspace never widens access to its neighbours.
type approvalGrantSet struct {
	mu      sync.Mutex
	workDir string
	root    string
	dirs    []string
}

func newApprovalGrantSet(workDir string) *approvalGrantSet {
	g := &approvalGrantSet{workDir: workDir}
	if workDir != "" {
		g.root = canonicalApprovalPath(workDir)
	}
	return g
}

// AutoApproved reports whether the tool call targets a path inside a directory the
// user already approved. Only path-scoped file tools qualify: shell commands are
// never auto-approved by directory, since one command can touch anything.
func (g *approvalGrantSet) AutoApproved(req agent.ApprovalRequest) bool {
	if g == nil {
		return false
	}
	target := g.targetPath(req)
	if target == "" {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, dir := range g.dirs {
		if isWithinApprovalDir(target, dir) {
			return true
		}
	}
	return false
}

// ApprovalDirectory is computed on the Runner, never supplied by the client.
func (g *approvalGrantSet) ApprovalDirectory(req agent.ApprovalRequest) string {
	target := g.targetPath(req)
	if target == "" {
		return ""
	}
	dir := filepath.Dir(target)
	if !isWithinApprovalDir(dir, g.root) {
		return ""
	}
	return dir
}

func (g *approvalGrantSet) RecordApproval(req agent.ApprovalRequest) {
	dir := g.ApprovalDirectory(req)
	if dir == "" || dir != req.ApprovalDirectory {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, existing := range g.dirs {
		if existing == dir {
			return
		}
	}
	g.dirs = append(g.dirs, dir)
}

// targetPath resolves the absolute target file path for path-scoped file mutation
// tools, or "" when the call is not scoped to a single path (e.g. bash).
func (g *approvalGrantSet) targetPath(req agent.ApprovalRequest) string {
	switch req.ToolName {
	case "write", "edit":
	default:
		return ""
	}
	var payload struct {
		FilePath string `json:"file_path"`
	}
	if err := json.Unmarshal(req.Arguments, &payload); err != nil {
		return ""
	}
	if g.root == "" || strings.TrimSpace(payload.FilePath) == "" {
		return ""
	}
	return canonicalApprovalPath(tools.ResolvePath(g.workDir, payload.FilePath))
}

// canonicalApprovalPath resolves symlinks for the existing part of a path so
// comparisons hold for files that do not exist yet (typical for new subdirectories)
// and on macOS where /var, /tmp and friends are symlinks.
func canonicalApprovalPath(p string) string {
	cur, err := filepath.Abs(p)
	if err != nil {
		return ""
	}
	// Only append missing components. An existing but unresolvable link or
	// unreadable directory must never be treated as a new path inside a grant.
	var tail string
	for {
		if _, err := os.Lstat(cur); err == nil {
			resolved, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return ""
			}
			return filepath.Join(resolved, tail)
		} else if !os.IsNotExist(err) {
			return ""
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		tail = filepath.Join(filepath.Base(cur), tail)
		cur = parent
	}
}

// isWithinApprovalDir reports whether path is dir itself or nested under it.
func isWithinApprovalDir(path, dir string) bool {
	if path == "" || dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
