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

// approvalGrantSet remembers session-scoped permissions the user explicitly allowed
// in interactive mode so repeated prompts stop firing for:
//   - write/edit calls inside an approved directory (or the entire session workspace),
//   - workspace-bounded bash commands matching an approved command prefix (e.g. "go test",
//     "npm test", "npm run build", "git add") across any subdirectory of the workspace,
//   - approved tool scopes (e.g. browser interactions, computer, specific MCP tools).
//
// Grants are strictly scoped to the session workspace and never cover high-risk shell
// commands, shell metacharacters, or paths outside the workspace.
type approvalGrantSet struct {
	mu              sync.Mutex
	workDir         string
	root            string
	dirs            []string
	workspaceEdits  bool
	commandPrefixes map[string]bool
	toolScopes      map[string]bool
}

func newApprovalGrantSet(workDir string) *approvalGrantSet {
	g := &approvalGrantSet{
		workDir:         workDir,
		commandPrefixes: make(map[string]bool),
		toolScopes:      make(map[string]bool),
	}
	if workDir != "" {
		g.root = canonicalApprovalPath(workDir)
	}
	return g
}

// AutoApproved reports whether the tool call is covered by an earlier session grant.
func (g *approvalGrantSet) AutoApproved(req agent.ApprovalRequest) bool {
	if g == nil {
		return false
	}

	// 1. Path-scoped file mutations (write / edit)
	if target := g.targetPath(req); target != "" {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.workspaceEdits && isWithinApprovalDir(target, g.root) {
			return true
		}
		for _, dir := range g.dirs {
			if isWithinApprovalDir(target, dir) {
				return true
			}
		}
		return false
	}

	// 2. Workspace-bounded bash commands covered by approved command prefixes
	if req.ToolName == "bash" {
		var payload struct {
			Command         string `json:"command"`
			Cwd             string `json:"cwd"`
			RunInBackground bool   `json:"run_in_background"`
		}
		if err := json.Unmarshal(req.Arguments, &payload); err != nil || payload.RunInBackground {
			return false
		}
		assessment := tools.AssessBashCommand(payload.Command, payload.Cwd, g.workDir)
		if assessment.Risk != tools.BashRiskStandard || len(assessment.SegmentPrefixes) == 0 {
			return false
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		for _, prefix := range assessment.SegmentPrefixes {
			if !g.commandPrefixes[prefix] {
				return false
			}
		}
		return true
	}

	// 3. Tool-level session scopes (browser, computer, MCP tools, etc.)
	if key, _ := toolScopeKey(req); key != "" {
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.toolScopes[key]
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

// RecordApproval remembers an explicitly approved directory for write/edit tools.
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

// ApprovalScope computes the optional session-grant scope and/or high-risk warning
// for req on the Runner. Clients never supply scope keys directly.
func (g *approvalGrantSet) ApprovalScope(req agent.ApprovalRequest) agent.ApprovalScope {
	if g == nil {
		return agent.ApprovalScope{}
	}

	// 1. write/edit inside a subdirectory of workspace: offer workspace-wide edits grant
	//    (when already at workspace root, ApprovalDirectory already covers the whole workspace).
	if req.ToolName == "write" || req.ToolName == "edit" {
		dir := g.ApprovalDirectory(req)
		if dir != "" && g.root != "" && dir != g.root {
			return agent.ApprovalScope{
				Kind:  "workspace_edits",
				Value: g.root,
				Label: g.root,
			}
		}
		return agent.ApprovalScope{}
	}

	// 2. bash commands: surface high-risk warning OR workspace-bounded command-prefix scope.
	if req.ToolName == "bash" {
		var payload struct {
			Command         string `json:"command"`
			Cwd             string `json:"cwd"`
			RunInBackground bool   `json:"run_in_background"`
		}
		if err := json.Unmarshal(req.Arguments, &payload); err != nil {
			return agent.ApprovalScope{}
		}
		assessment := tools.AssessBashCommand(payload.Command, payload.Cwd, g.workDir)
		if assessment.Risk == tools.BashRiskHigh {
			return agent.ApprovalScope{
				Warning: assessment.Reason,
			}
		}
		if !payload.RunInBackground && assessment.GrantPrefix != "" {
			return agent.ApprovalScope{
				Kind:  "command_prefix",
				Value: assessment.GrantPrefix,
				Label: assessment.GrantPrefix,
			}
		}
		return agent.ApprovalScope{}
	}

	// 3. Non-file, non-bash tools (browser, computer, MCP tools, etc.)
	if key, label := toolScopeKey(req); key != "" {
		return agent.ApprovalScope{
			Kind:  "tool",
			Value: key,
			Label: label,
		}
	}
	return agent.ApprovalScope{}
}

// RecordScopeApproval persists a Runner-verified session scope grant.
func (g *approvalGrantSet) RecordScopeApproval(req agent.ApprovalRequest) {
	if g == nil || req.ApprovalScopeKind == "" || req.ApprovalScopeValue == "" {
		return
	}
	scope := g.ApprovalScope(req)
	if scope.Kind == "" || scope.Kind != req.ApprovalScopeKind || scope.Value != req.ApprovalScopeValue {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	switch scope.Kind {
	case "workspace_edits":
		g.workspaceEdits = true
	case "command_prefix":
		if g.commandPrefixes == nil {
			g.commandPrefixes = make(map[string]bool)
		}
		g.commandPrefixes[scope.Value] = true
	case "tool":
		if g.toolScopes == nil {
			g.toolScopes = make(map[string]bool)
		}
		g.toolScopes[scope.Value] = true
	}
}

func toolScopeKey(req agent.ApprovalRequest) (key, label string) {
	name := strings.TrimSpace(req.ToolName)
	switch name {
	case "", "write", "edit", "bash", "schedule_task", "exit_worktree":
		return "", ""
	case "browser":
		var payload struct {
			Action string `json:"action"`
		}
		_ = json.Unmarshal(req.Arguments, &payload)
		action := strings.ToLower(strings.TrimSpace(payload.Action))
		switch action {
		case "eval", "cdp", "upload":
			return "browser:" + action, "browser (" + action + ")"
		case "":
			return "browser:interact", "browser (interact)"
		default:
			return "browser:interact", "browser (interact)"
		}
	case "computer", "generate_image", "task_stop", "display":
		return "tool:" + name, name
	}

	// Normalize both direct MCP adapters (`mcp__<ns>__<tool>`) and codemode subcalls
	// (`codemode -> <ns>.<tool>`) onto the same canonical `<ns>.<tool>` key so a grant
	// works seamlessly across both surfaces.
	if strings.HasPrefix(name, "codemode -> ") {
		fullName := strings.TrimSpace(strings.TrimPrefix(name, "codemode -> "))
		if fullName != "" {
			return "mcp:" + fullName, fullName
		}
		return "", ""
	}
	if strings.HasPrefix(name, "mcp__") {
		rest := strings.TrimPrefix(name, "mcp__")
		if ns, tool, ok := strings.Cut(rest, "__"); ok && ns != "" && tool != "" {
			fullName := ns + "." + tool
			return "mcp:" + fullName, fullName
		}
	}

	return "tool:" + name, name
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
