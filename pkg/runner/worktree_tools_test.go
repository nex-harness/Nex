package runner

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nex-harness/nex/pkg/harness/subagent"
	"github.com/nex-harness/nex/pkg/harness/worktree"
	"github.com/nex-harness/nex/pkg/store"
)

func initTempGitRepo(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "wt-tools-repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		c := exec.Command("git", args...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.email", "test@nex.local")
	runGit("config", "user.name", "Test")
	_ = os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644)
	runGit("add", ".")
	runGit("commit", "-m", "initial")
	root, err := worktree.ResolveRepoRoot(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestEnterAndExitWorktreeTools(t *testing.T) {
	ctx := context.Background()
	repoDir := initTempGitRepo(t)
	dataDir := t.TempDir()
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	wtMgr := worktree.NewManager("run_local", dataDir, nil, nil)
	defer wtMgr.Close()

	node := &Node{
		cfg:   Config{RunnerID: "run_local", DataDir: dataDir, Worktree: wtMgr},
		store: st,
	}

	_, err = st.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID:            "sess_tool_wt",
		RunnerID:      "run_local",
		Title:         "Tool WT",
		WorkspacePath: repoDir,
		ProjectPath:   repoDir,
	})
	if err != nil {
		t.Fatal(err)
	}

	liveWorkDir := repoDir
	wtState := &sessionWorktreeState{
		node:        node,
		sessionID:   "sess_tool_wt",
		projectPath: repoDir,
	}
	wtState.bindLoopSetter(func(dir string) { liveWorkDir = dir })

	enterTool := newEnterWorktreeTool(wtState)
	exitTool := newExitWorktreeTool(wtState)

	// 1. enter_worktree switches liveWorkDir and binds session in SQLite
	res, err := enterTool.Execute(ctx, liveWorkDir, json.RawMessage(`{"name":"agent-iso"}`), nil)
	if err != nil || res.IsError {
		t.Fatalf("enter_worktree failed: err=%v res=%+v", err, res)
	}
	if liveWorkDir == repoDir || !strings.Contains(liveWorkDir, "worktrees") {
		t.Fatalf("expected liveWorkDir switched to external worktree, got %s", liveWorkDir)
	}
	sessAfterEnter, err := st.GetSession(ctx, "sess_tool_wt")
	if err != nil || sessAfterEnter.WorktreeID == "" || sessAfterEnter.WorkspacePath != liveWorkDir || sessAfterEnter.ProjectPath != repoDir {
		t.Fatalf("session not bound after enter_worktree: %+v err=%v", sessAfterEnter, err)
	}

	// 2. Write a file inside the isolated worktree; verify exit_worktree(remove) refuses without force
	_ = os.WriteFile(filepath.Join(liveWorkDir, "feature.txt"), []byte("isolated work\n"), 0o644)
	refused, err := exitTool.Execute(ctx, liveWorkDir, json.RawMessage(`{"action":"remove"}`), nil)
	if err != nil || !refused.IsError {
		t.Fatalf("expected exit_worktree(remove) on dirty worktree to be refused, got err=%v res=%+v", err, refused)
	}

	// 3. exit_worktree(apply_and_remove) applies feature.txt to main repo and returns liveWorkDir to repoDir
	applied, err := exitTool.Execute(ctx, liveWorkDir, json.RawMessage(`{"action":"apply_and_remove"}`), nil)
	if err != nil || applied.IsError {
		t.Fatalf("exit_worktree(apply_and_remove) failed: err=%v res=%+v", err, applied)
	}
	if liveWorkDir != repoDir {
		t.Fatalf("expected liveWorkDir restored to %s, got %s", repoDir, liveWorkDir)
	}
	if _, err := os.Stat(filepath.Join(repoDir, "feature.txt")); err != nil {
		t.Fatalf("expected feature.txt applied to main repo: %v", err)
	}
	sessAfterExit, _ := st.GetSession(ctx, "sess_tool_wt")
	if sessAfterExit.WorktreeID != "" || sessAfterExit.WorkspacePath != repoDir {
		t.Fatalf("expected session unbound after exit_worktree: %+v", sessAfterExit)
	}
}

type stubSubExec struct {
	onRun func(effectiveDir string)
}

func (s *stubSubExec) RunChildSession(_ context.Context, _ string, _ subagent.SpawnRequest, _ bool, effectiveDir string) (string, func(string), error) {
	if s.onRun != nil {
		s.onRun(effectiveDir)
	}
	return "done", nil, nil
}
func (s *stubSubExec) NotifyParentBackgroundDone(_, _, _ string) {}

func TestSubagentUnifiedExternalWorktree(t *testing.T) {
	ctx := context.Background()
	repoDir := initTempGitRepo(t)
	dataDir := t.TempDir()
	wtMgr := worktree.NewManager("run_sub", dataDir, nil, nil)
	defer wtMgr.Close()

	var usedDir string
	subMgr := subagent.NewManager(&stubSubExec{
		onRun: func(effectiveDir string) {
			usedDir = effectiveDir
			_ = os.WriteFile(filepath.Join(effectiveDir, "sub_change.txt"), []byte("from subagent\n"), 0o644)
		},
	}, 1, 2)
	subMgr.SetWorktreeManager(wtMgr)

	out, err := subMgr.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: "sess_parent",
		ParentDepth:     0,
		AgentType:       "worker",
		Prompt:          "do isolated work",
		Isolation:       "worktree",
		WorkDir:         repoDir,
	})
	if err != nil {
		t.Fatalf("subagent spawn failed: %v", err)
	}
	if !strings.Contains(usedDir, filepath.Join("worktrees")) {
		t.Fatalf("expected subagent to use external worktree dir, got %s", usedDir)
	}
	if !strings.Contains(out, "Worktree isolation preserved changes") {
		t.Fatalf("expected preserved worktree note in output, got %q", out)
	}
	// Main repo must stay untouched
	if _, err := os.Stat(filepath.Join(repoDir, "sub_change.txt")); err == nil {
		t.Fatalf("main repo should not contain subagent file")
	}
	// Unified worktree manager should list the preserved subagent worktree
	listed, err := wtMgr.ReconcileList(ctx, repoDir, nil, false)
	if err != nil || len(listed) != 1 || listed[0].Origin != "subagent" || listed[0].ChangedFiles != 1 {
		t.Fatalf("expected 1 preserved subagent worktree in manager, got %+v err=%v", listed, err)
	}
}
