package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/harness/worktree"
	"github.com/nex-harness/nex/pkg/protocol"
)

type sessionWorktreeState struct {
	mu           sync.Mutex
	node         *Node
	sessionID    string
	worktreeID   string
	worktreePath string
	projectPath  string
	branchName   string
	setWorkDir   func(string)
}

func (s *sessionWorktreeState) bindLoopSetter(fn func(string)) {
	s.mu.Lock()
	s.setWorkDir = fn
	s.mu.Unlock()
}

func (s *sessionWorktreeState) persistAndNotify(ctx context.Context, wtID, wtPath, projPath string) {
	if s.node == nil {
		return
	}
	if s.node.store != nil {
		_, _ = s.node.store.BindSessionWorktree(ctx, s.sessionID, wtID, wtPath, projPath)
	}
	env, err := protocol.NewEnvelope(protocol.TypeSessionUpdated, protocol.SessionUpdatedPayload{
		SessionID:     s.sessionID,
		RunnerID:      s.node.cfg.RunnerID,
		WorkspacePath: wtPath,
		WorktreeID:    wtID,
		ProjectPath:   projPath,
	})
	if err == nil {
		env.SessionID = s.sessionID
		env.RunnerID = s.node.cfg.RunnerID
		_ = s.node.sendEnvelope(context.Background(), env)
	}
}

type enterWorktreeTool struct {
	state *sessionWorktreeState
}

func newEnterWorktreeTool(st *sessionWorktreeState) tools.Tool {
	return &enterWorktreeTool{state: st}
}

func (t *enterWorktreeTool) Name() string                      { return "enter_worktree" }
func (t *enterWorktreeTool) Category() string                  { return "system" }
func (t *enterWorktreeTool) IsReadOnly(_ json.RawMessage) bool { return true }

func (t *enterWorktreeTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{
		Name:        "enter_worktree",
		Category:    "system",
		Description: "Create an isolated Git worktree for the current session and switch the active working directory into it so edits do not disturb the main repository checkout. Subsequent file and bash tool calls run inside the new worktree.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"name": {"type": "string", "description": "Optional short slug for the worktree and branch (e.g. 'feat-auth')"},
				"base_ref": {"type": "string", "description": "Optional Git ref to branch from (defaults to current session HEAD)"},
				"branch_mode": {"type": "string", "enum": ["branch", "detached"], "description": "Optional branch creation mode (defaults to global setting)"},
				"carry_dirty": {"type": "boolean", "description": "Carry current uncommitted working tree edits into the new worktree"}
			}
		}`),
	}
}

func (t *enterWorktreeTool) Execute(ctx context.Context, workDir string, rawArgs json.RawMessage, _ tools.UpdateFunc) (tools.Result, error) {
	if t.state == nil || t.state.node == nil || t.state.node.cfg.Worktree == nil {
		return tools.Result{Output: "worktree manager is not enabled on this runner", IsError: true}, nil
	}
	var args struct {
		Name       string `json:"name"`
		BaseRef    string `json:"base_ref"`
		BranchMode string `json:"branch_mode"`
		CarryDirty bool   `json:"carry_dirty"`
	}
	if len(rawArgs) > 0 {
		_ = json.Unmarshal(rawArgs, &args)
	}

	t.state.mu.Lock()
	if t.state.worktreeID != "" {
		out, _ := json.Marshal(map[string]any{
			"already_in_worktree": true,
			"worktree_id":         t.state.worktreeID,
			"worktree_path":       t.state.worktreePath,
			"branch_name":         t.state.branchName,
			"project_path":        t.state.projectPath,
		})
		t.state.mu.Unlock()
		return tools.Result{Output: string(out)}, nil
	}
	t.state.mu.Unlock()

	basePath := strings.TrimSpace(workDir)
	if basePath == "" {
		basePath = t.state.projectPath
	}

	wtRec, err := t.state.node.cfg.Worktree.Create(ctx, worktree.CreateOptions{
		RepoPath:           basePath,
		Name:               args.Name,
		BaseRef:            args.BaseRef,
		BaseRefMode:        "local_head",
		BranchMode:         args.BranchMode,
		CarryDirty:         args.CarryDirty,
		SourceDir:          basePath,
		Origin:             "agent",
		CreatedBySessionID: t.state.sessionID,
		WaitForSetup:       true,
	})
	if err != nil {
		return tools.Result{Output: "enter_worktree failed: " + err.Error(), IsError: true}, nil
	}

	t.state.mu.Lock()
	t.state.worktreeID = wtRec.ID
	t.state.worktreePath = wtRec.WorktreePath
	t.state.projectPath = wtRec.RepoRootPath
	t.state.branchName = wtRec.BranchName
	setter := t.state.setWorkDir
	t.state.mu.Unlock()

	if setter != nil {
		setter(wtRec.WorktreePath)
	}
	t.state.persistAndNotify(ctx, wtRec.ID, wtRec.WorktreePath, wtRec.RepoRootPath)

	out, _ := json.Marshal(map[string]any{
		"ok":            true,
		"worktree_id":   wtRec.ID,
		"worktree_path": wtRec.WorktreePath,
		"project_path":  wtRec.RepoRootPath,
		"branch_mode":   wtRec.BranchMode,
		"branch_name":   wtRec.BranchName,
		"base_ref":      wtRec.BaseRef,
		"setup_status":  wtRec.SetupStatus,
	})
	return tools.Result{Output: string(out)}, nil
}

type exitWorktreeTool struct {
	state *sessionWorktreeState
}

func newExitWorktreeTool(st *sessionWorktreeState) tools.Tool {
	return &exitWorktreeTool{state: st}
}

func (t *exitWorktreeTool) Name() string     { return "exit_worktree" }
func (t *exitWorktreeTool) Category() string { return "system" }

func (t *exitWorktreeTool) IsReadOnly(rawArgs json.RawMessage) bool {
	var args struct {
		Action string `json:"action"`
		Force  bool   `json:"force"`
	}
	_ = json.Unmarshal(rawArgs, &args)
	act := strings.ToLower(strings.TrimSpace(args.Action))
	if act == "" || act == "keep" {
		return true
	}
	if act == "apply_and_remove" || args.Force {
		return false
	}
	return true
}

func (t *exitWorktreeTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{
		Name:        "exit_worktree",
		Category:    "system",
		Description: "Exit the current isolated Git worktree and return the session working directory to the main repository checkout. Use action='keep' to preserve the worktree/branch for review or PR, 'remove' to delete a clean worktree (refuses dirty/unmerged worktrees unless force=true), or 'apply_and_remove' to apply changes to the main checkout and clean up.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"action": {"type": "string", "enum": ["keep", "remove", "apply_and_remove"], "description": "What to do with the worktree on exit (default 'keep')"},
				"force": {"type": "boolean", "description": "Force removal even if uncommitted edits or unmerged commits exist"}
			}
		}`),
	}
}

func (t *exitWorktreeTool) Execute(ctx context.Context, _ string, rawArgs json.RawMessage, _ tools.UpdateFunc) (tools.Result, error) {
	if t.state == nil || t.state.node == nil || t.state.node.cfg.Worktree == nil {
		return tools.Result{Output: "worktree manager is not enabled on this runner", IsError: true}, nil
	}
	var args struct {
		Action string `json:"action"`
		Force  bool   `json:"force"`
	}
	if len(rawArgs) > 0 {
		_ = json.Unmarshal(rawArgs, &args)
	}
	action := strings.ToLower(strings.TrimSpace(args.Action))
	if action == "" {
		action = "keep"
	}

	t.state.mu.Lock()
	wtID := t.state.worktreeID
	wtPath := t.state.worktreePath
	projPath := t.state.projectPath
	branch := t.state.branchName
	setter := t.state.setWorkDir
	t.state.mu.Unlock()

	if wtID == "" {
		return tools.Result{Output: "session is not currently in an isolated worktree", IsError: true}, nil
	}

	switch action {
	case "keep":
		// Preserve worktree & branch on disk; switch session back to main repo root.

	case "remove":
		err := t.state.node.cfg.Worktree.Remove(ctx, worktree.RemoveOptions{
			WorktreeID:   wtID,
			WorktreePath: wtPath,
			RepoRootPath: projPath,
			BranchName:   branch,
			DeleteBranch: true,
			Force:        args.Force,
		})
		if err != nil {
			var dirtyErr *worktree.DirtyWorktreeError
			if errors.As(err, &dirtyErr) {
				return tools.Result{
					Output:  fmt.Sprintf("refused to remove dirty/unmerged worktree (%s): use action='keep', action='apply_and_remove', or ask the user before passing force=true", dirtyErr.Error()),
					IsError: true,
				}, nil
			}
			return tools.Result{Output: "exit_worktree remove failed: " + err.Error(), IsError: true}, nil
		}

	case "apply_and_remove":
		res, err := t.state.node.cfg.Worktree.ApplyToMain(ctx, worktree.Request{
			WorktreeID:   wtID,
			WorktreePath: wtPath,
			RepoPath:     projPath,
			Scope:        "all",
			Force:        args.Force,
			RemoveAfter:  true,
		})
		if err != nil {
			return tools.Result{Output: "apply_and_remove failed: " + err.Error(), IsError: true}, nil
		}
		if !res.OK {
			return tools.Result{
				Output:  fmt.Sprintf("apply_and_remove blocked by conflicts (%v): %s. Staying in worktree %s.", res.Conflicts, res.Message, wtID),
				IsError: true,
			}, nil
		}

	default:
		return tools.Result{Output: fmt.Sprintf("unsupported exit_worktree action %q", action), IsError: true}, nil
	}

	t.state.mu.Lock()
	t.state.worktreeID = ""
	t.state.worktreePath = ""
	t.state.branchName = ""
	t.state.mu.Unlock()

	if setter != nil && projPath != "" {
		setter(projPath)
	}
	t.state.persistAndNotify(ctx, "", projPath, projPath)

	out, _ := json.Marshal(map[string]any{
		"ok":                 true,
		"action":             action,
		"exited_worktree_id": wtID,
		"workspace_path":     projPath,
	})
	return tools.Result{Output: string(out)}, nil
}
