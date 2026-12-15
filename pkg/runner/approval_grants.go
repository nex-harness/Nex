package runner

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"

	"github.com/nex-harness/nex/pkg/agent"
)

// approvalGrantSet remembers directories the user already allowed in a session so
// interactive mode stops re-prompting for every new file or subdirectory inside
// them. Grants are scoped to the session workspace: approving a path outside the
// workspace never widens access to its neighbours.
type approvalGrantSet struct {
	mu      sync.Mutex
	workDir string
	dirs    []string
}

func newApprovalGrantSet(workDir string) *approvalGrantSet {
	trimmed := strings.TrimSpace(workDir)
	if trimmed == "" {
		return &approvalGrantSet{}
	}
	return &approvalGrantSet{workDir: canonicalApprovalPath(trimmed)}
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

// RecordApproval remembers the directory of an approved file call.
func (g *approvalGrantSet) RecordApproval(req agent.ApprovalRequest) {
	if g == nil {
		return
	}
	target := g.targetPath(req)
	if target == "" {
		return
	}
	dir := canonicalApprovalPath(filepath.Dir(target))
	if g.workDir != "" && !isWithinApprovalDir(dir, g.workDir) {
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
	raw := strings.TrimSpace(payload.FilePath)
	if raw == "" {
		return ""
	}
	if !filepath.IsAbs(raw) {
		if g.workDir == "" {
			return ""
		}
		raw = filepath.Join(g.workDir, raw)
	}
	return canonicalApprovalPath(raw)
}

// canonicalApprovalPath resolves symlinks for the existing part of a path so
// comparisons hold for files that do not exist yet (typical for new subdirectories)
// and on macOS where /var, /tmp and friends are symlinks.
func canonicalApprovalPath(p string) string {
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved
	}
	// The path does not exist yet: resolve the deepest existing ancestor and re-append
	// the remaining segments, otherwise /var/folders/... would never match
	// /private/var/folders/... on macOS.
	var tail []string
	cur := clean
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(append([]string{resolved}, tail...)...)
		}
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
