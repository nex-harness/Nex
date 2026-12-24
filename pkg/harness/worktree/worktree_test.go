package worktree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nex-harness/nex/pkg/protocol"
)

func initTestRepoWithOrigin(t *testing.T) (repoDir string, originDir string) {
	t.Helper()
	ctx := context.Background()
	originDir = filepath.Join(t.TempDir(), "origin.git")
	if err := os.MkdirAll(originDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, originDir, "init", "--bare", "-b", "main")

	repoDir = filepath.Join(t.TempDir(), "my-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repoDir, "init", "-b", "main")
	mustGit(t, repoDir, "config", "user.email", "test@nex.local")
	mustGit(t, repoDir, "config", "user.name", "Nex Test")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".gitignore"), []byte(".env\n.env.local\nsecrets/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repoDir, "add", ".")
	mustGit(t, repoDir, "commit", "-m", "initial commit")
	mustGit(t, repoDir, "remote", "add", "origin", originDir)
	mustGit(t, repoDir, "push", "-u", "origin", "main")
	mustGit(t, repoDir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")

	// Resolve symlinks on macOS (/var -> /private/var)
	if r, err := ResolveRepoRoot(ctx, repoDir); err == nil {
		repoDir = r
	}
	return repoDir, originDir
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s failed: %v\n%s", strings.Join(args, " "), dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestWorktreeM1CreateExternalBranchDetachedReconcileAndSafeRemove(t *testing.T) {
	ctx := context.Background()
	repoDir, _ := initTestRepoWithOrigin(t)
	dataDir := t.TempDir()

	// Create a local unpushed commit on a feature branch to verify remote_head vs local_head.
	mustGit(t, repoDir, "checkout", "-b", "local-wip")
	_ = os.WriteFile(filepath.Join(repoDir, "wip.txt"), []byte("wip\n"), 0o644)
	mustGit(t, repoDir, "add", "wip.txt")
	mustGit(t, repoDir, "commit", "-m", "local wip")

	var events []protocol.WorktreeEventPayload
	var mu sync.Mutex
	mgr := NewManager("run_test", dataDir, nil, func(ev protocol.WorktreeEventPayload) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	defer mgr.Close()

	// 1. Default user create: branch mode + remote_head (origin/main, should NOT contain wip.txt)
	wt, err := mgr.Create(ctx, CreateOptions{
		RepoPath: repoDir,
		Name:     "feat-auth",
		Origin:   "user",
	})
	if err != nil {
		t.Fatalf("create worktree: %v", err)
	}
	if !strings.HasPrefix(wt.WorktreePath, filepath.Join(normalizeRealPath(dataDir), "worktrees")) {
		t.Fatalf("expected external worktree path under dataDir/worktrees, got %s", wt.WorktreePath)
	}
	if wt.BranchMode != "branch" || wt.BranchName != "nex/feat-auth" {
		t.Fatalf("expected branch nex/feat-auth, got mode=%s name=%s", wt.BranchMode, wt.BranchName)
	}
	if wt.BaseRef != "origin/main" {
		t.Fatalf("expected remote_head base_ref=origin/main, got %q", wt.BaseRef)
	}
	if _, err := os.Stat(filepath.Join(wt.WorktreePath, "wip.txt")); err == nil {
		t.Fatalf("remote_head worktree should not include unpushed local-wip commit")
	}

	// 2. Detached HEAD mode + local_head (e.g. agent/subagent) + MaterializeBranch
	wtDet, err := mgr.Create(ctx, CreateOptions{
		RepoPath:   repoDir,
		Name:       "exp-cache",
		BranchMode: "detached",
		Origin:     "subagent",
	})
	if err != nil {
		t.Fatalf("create detached worktree: %v", err)
	}
	if wtDet.BranchMode != "detached" || wtDet.BranchName != "" {
		t.Fatalf("expected detached mode, got %+v", wtDet)
	}
	if _, err := os.Stat(filepath.Join(wtDet.WorktreePath, "wip.txt")); err != nil {
		t.Fatalf("subagent worktree should inherit current local_head (wip.txt missing)")
	}
	mat, err := mgr.MaterializeBranch(ctx, wtDet.ID, wtDet.WorktreePath, "nex/exp-cache-real")
	if err != nil || mat.BranchMode != "branch" || mat.BranchName != "nex/exp-cache-real" {
		t.Fatalf("materialize branch failed: %+v err=%v", mat, err)
	}

	// 3. ReconcileList detects external worktrees and dirty counts
	_ = os.WriteFile(filepath.Join(wt.WorktreePath, "auth.go"), []byte("package auth\n"), 0o644)
	extPath := filepath.Join(t.TempDir(), "manual-ext-wt")
	mustGit(t, repoDir, "worktree", "add", "--detach", extPath, "origin/main")
	defer func() { _ = exec.Command("git", "-C", repoDir, "worktree", "remove", "--force", extPath).Run() }()

	listed, err := mgr.ReconcileList(ctx, repoDir, nil, true)
	if err != nil {
		t.Fatalf("reconcile list: %v", err)
	}
	foundWT, foundExt := false, false
	for _, r := range listed {
		if r.ID == wt.ID {
			foundWT = true
			if r.ChangedFiles != 1 {
				t.Fatalf("expected changed_files=1 for wt, got %d", r.ChangedFiles)
			}
		}
		if r.Origin == "external" && normalizeRealPath(r.WorktreePath) == normalizeRealPath(extPath) {
			foundExt = true
		}
	}
	if !foundWT || !foundExt {
		t.Fatalf("reconcile missing entries: foundWT=%v foundExt=%v list=%+v", foundWT, foundExt, listed)
	}

	// 4. Dirty guard on Remove without force, then force remove
	err = mgr.Remove(ctx, RemoveOptions{WorktreeID: wt.ID, DeleteBranch: true, Force: false})
	var dirtyErr *DirtyWorktreeError
	if !errors.As(err, &dirtyErr) {
		t.Fatalf("expected DirtyWorktreeError on dirty remove without force, got %v", err)
	}
	if err := mgr.Remove(ctx, RemoveOptions{WorktreeID: wt.ID, DeleteBranch: true, Force: true}); err != nil {
		t.Fatalf("force remove failed: %v", err)
	}
	if _, err := os.Stat(wt.WorktreePath); !os.IsNotExist(err) {
		t.Fatalf("expected removed worktree dir to be gone")
	}
	if branchExists(ctx, repoDir, "nex/feat-auth") {
		t.Fatalf("expected temp branch nex/feat-auth to be deleted")
	}

	// Clean remove of wtDet succeeds without force
	if err := mgr.Remove(ctx, RemoveOptions{WorktreeID: wtDet.ID, DeleteBranch: true}); err != nil {
		t.Fatalf("clean remove failed: %v", err)
	}
}

func TestWorktreeM2IncludeCopyHooksAndSafeGC(t *testing.T) {
	ctx := context.Background()
	repoDir, _ := initTestRepoWithOrigin(t)
	dataDir := t.TempDir()

	// Create .worktreeinclude, ignored .env + secrets, and .nex/worktrees.json setup & teardown hooks
	_ = os.WriteFile(filepath.Join(repoDir, ".worktreeinclude"), []byte(".env\nsecrets/**\n!secrets/*.bak\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repoDir, ".env"), []byte("API_KEY=secret123\n"), 0o600)
	_ = os.MkdirAll(filepath.Join(repoDir, "secrets"), 0o755)
	_ = os.WriteFile(filepath.Join(repoDir, "secrets", "cert.pem"), []byte("CERT\n"), 0o600)
	_ = os.WriteFile(filepath.Join(repoDir, "secrets", "old.bak"), []byte("OLD\n"), 0o600)

	markerFile := filepath.Join(t.TempDir(), "teardown-marker.txt")
	_ = os.MkdirAll(filepath.Join(repoDir, ".nex"), 0o755)
	hookJSON := `{
		"setup": ["echo \"ROOT=$NEX_ROOT_WORKTREE_PATH WT=$NEX_WORKTREE_ID\" > .setup_ran"],
		"teardown": ["echo \"torn=$NEX_WORKTREE_ID\" > \"` + filepath.ToSlash(markerFile) + `\""]
	}`
	_ = os.WriteFile(filepath.Join(repoDir, ".nex", "worktrees.json"), []byte(hookJSON), 0o644)

	var setupLogs []string
	var mu sync.Mutex
	mgr := NewManager("run_test", dataDir, nil, func(ev protocol.WorktreeEventPayload) {
		if ev.Kind == "setup_log" {
			mu.Lock()
			setupLogs = append(setupLogs, ev.Chunk)
			mu.Unlock()
		}
	})
	defer mgr.Close()

	wt, err := mgr.Create(ctx, CreateOptions{
		RepoPath:     repoDir,
		Name:         "hook-test",
		WaitForSetup: true,
	})
	if err != nil {
		t.Fatalf("create with hooks: %v", err)
	}
	if wt.SetupStatus != "ok" {
		t.Fatalf("expected setup_status=ok, got %q log=%s", wt.SetupStatus, wt.SetupLog)
	}
	envRaw, err := os.ReadFile(filepath.Join(wt.WorktreePath, ".env"))
	if err != nil || string(envRaw) != "API_KEY=secret123\n" {
		t.Fatalf(".env not copied via .worktreeinclude: err=%v content=%q", err, string(envRaw))
	}
	if _, err := os.Stat(filepath.Join(wt.WorktreePath, "secrets", "cert.pem")); err != nil {
		t.Fatalf("secrets/cert.pem not copied: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wt.WorktreePath, "secrets", "old.bak")); err == nil {
		t.Fatalf("negated pattern secrets/*.bak should not have been copied")
	}
	setupOut, err := os.ReadFile(filepath.Join(wt.WorktreePath, ".setup_ran"))
	if err != nil || !strings.Contains(string(setupOut), "WT="+wt.ID) {
		t.Fatalf("setup hook did not receive env vars: err=%v out=%q", err, string(setupOut))
	}

	// Safe GC: create 3 worktrees: 1 pinned clean, 1 dirty, 1 old clean idle
	wtPinned, err := mgr.Create(ctx, CreateOptions{RepoPath: repoDir, Name: "pinned-wt"})
	if err != nil {
		t.Fatal(err)
	}
	wtPinned.KeepPolicy = "pinned"
	wtPinned.LastUsedAt = time.Now().Add(-400 * time.Hour).UnixMilli()
	mgr.storeRecord(*wtPinned)

	wtDirty, err := mgr.Create(ctx, CreateOptions{RepoPath: repoDir, Name: "dirty-wt"})
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(wtDirty.WorktreePath, "unsaved.txt"), []byte("keep me\n"), 0o644)
	wtDirty.LastUsedAt = time.Now().Add(-400 * time.Hour).UnixMilli()
	mgr.storeRecord(*wtDirty)

	wtIdle, err := mgr.Create(ctx, CreateOptions{RepoPath: repoDir, Name: "idle-wt", WaitForSetup: true})
	if err != nil {
		t.Fatal(err)
	}
	// Remove .setup_ran so wtIdle is clean (since .setup_ran is untracked)
	_ = os.Remove(filepath.Join(wtIdle.WorktreePath, ".setup_ran"))
	wtIdle.LastUsedAt = time.Now().Add(-400 * time.Hour).UnixMilli()
	mgr.storeRecord(*wtIdle)

	gcRes, err := mgr.RunGC(ctx, nil)
	if err != nil {
		t.Fatalf("run gc: %v", err)
	}
	if len(gcRes.RemovedIDs) != 1 || gcRes.RemovedIDs[0] != wtIdle.ID {
		t.Fatalf("expected only idle-wt removed by GC, got removed=%v skipped=%v", gcRes.RemovedIDs, gcRes.Skipped)
	}
	if _, err := os.Stat(wtPinned.WorktreePath); err != nil {
		t.Fatalf("pinned worktree was wrongly removed")
	}
	if _, err := os.Stat(wtDirty.WorktreePath); err != nil {
		t.Fatalf("dirty worktree was wrongly removed")
	}

	// Verify teardown hook ran during wtIdle removal
	markerRaw, err := os.ReadFile(markerFile)
	if err != nil || !strings.Contains(string(markerRaw), "torn="+wtIdle.ID) {
		t.Fatalf("teardown hook did not run: err=%v raw=%q", err, string(markerRaw))
	}
}

func TestWorktreeM3DiffBaseApplyHandoffSyncMergeAndPush(t *testing.T) {
	ctx := context.Background()
	repoDir, _ := initTestRepoWithOrigin(t)
	dataDir := t.TempDir()
	mgr := NewManager("run_test", dataDir, nil, nil)
	defer mgr.Close()

	// 1. Create worktree, make 1 committed change + 1 untracked file, verify DiffBase("branch_vs_base")
	wt, err := mgr.Create(ctx, CreateOptions{RepoPath: repoDir, Name: "landing-feat"})
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(wt.WorktreePath, "README.md"), []byte("hello\nworld\n"), 0o644)
	mustGit(t, wt.WorktreePath, "add", "README.md")
	mustGit(t, wt.WorktreePath, "commit", "-m", "update readme")
	_ = os.WriteFile(filepath.Join(wt.WorktreePath, "newfile.txt"), []byte("line1\nline2\n"), 0o644)

	diffRes, err := mgr.DiffBase(ctx, Request{WorktreeID: wt.ID, Mode: "branch_vs_base"})
	if err != nil {
		t.Fatalf("diff_base: %v", err)
	}
	if diffRes.AheadCount != 1 || diffRes.Summary.ChangedFiles != 2 {
		t.Fatalf("expected ahead=1 changed_files=2, got ahead=%d files=%d", diffRes.AheadCount, diffRes.Summary.ChangedFiles)
	}

	// 2. ApplyToMain applies both committed and untracked edits to main repo
	applyRes, err := mgr.ApplyToMain(ctx, Request{WorktreeID: wt.ID, Scope: "all"})
	if err != nil || !applyRes.OK || applyRes.AppliedFiles != 2 {
		t.Fatalf("apply to main failed: %+v err=%v", applyRes, err)
	}
	mainReadme, _ := os.ReadFile(filepath.Join(repoDir, "README.md"))
	if !strings.Contains(string(mainReadme), "world") {
		t.Fatalf("README.md change not applied to main: %q", string(mainReadme))
	}
	if _, err := os.Stat(filepath.Join(repoDir, "newfile.txt")); err != nil {
		t.Fatalf("untracked newfile.txt not applied to main")
	}

	// Clean main checkout so we can test Merge + Push cleanly
	mustGit(t, repoDir, "checkout", "--", "README.md")
	_ = os.Remove(filepath.Join(repoDir, "newfile.txt"))

	// 3. Push worktree branch to bare origin
	pushRes, err := mgr.Push(ctx, Request{WorktreeID: wt.ID, Remote: "origin", SetUpstream: true})
	if err != nil || !pushRes.OK {
		t.Fatalf("push failed: %+v err=%v", pushRes, err)
	}

	// 4. Advance main on origin & local, then test SyncBase (rebase) on wt
	_ = os.WriteFile(filepath.Join(repoDir, "upstream.txt"), []byte("from main\n"), 0o644)
	mustGit(t, repoDir, "add", "upstream.txt")
	mustGit(t, repoDir, "commit", "-m", "main advance")
	mustGit(t, repoDir, "push", "origin", "main")

	// Commit newfile.txt in wt so SyncBase sees a clean worktree
	mustGit(t, wt.WorktreePath, "add", "newfile.txt")
	mustGit(t, wt.WorktreePath, "commit", "-m", "add newfile")

	syncRes, err := mgr.SyncBase(ctx, Request{WorktreeID: wt.ID, Strategy: "rebase", Fetch: true})
	if err != nil || !syncRes.OK {
		t.Fatalf("sync_base rebase failed: %+v err=%v", syncRes, err)
	}
	if _, err := os.Stat(filepath.Join(wt.WorktreePath, "upstream.txt")); err != nil {
		t.Fatalf("expected upstream.txt after rebase")
	}

	// 5. Merge squash into main and auto-remove worktree
	mergeRes, err := mgr.Merge(ctx, Request{
		WorktreeID:    wt.ID,
		TargetBranch:  "main",
		Strategy:      "squash",
		CommitMessage: "feat: landing squash",
		RemoveAfter:   true,
	})
	if err != nil || !mergeRes.OK || !mergeRes.Removed {
		t.Fatalf("merge squash failed: %+v err=%v", mergeRes, err)
	}
	if _, err := os.Stat(filepath.Join(repoDir, "newfile.txt")); err != nil {
		t.Fatalf("expected newfile.txt in main after squash merge")
	}

	// 6. Handoff Local -> Worktree carrying dirty changes, then Handoff Worktree -> Local
	_ = os.WriteFile(filepath.Join(repoDir, "handoff.txt"), []byte("carried\n"), 0o644)
	hoToWT, err := mgr.Handoff(ctx, Request{
		Direction:        "to_worktree",
		RepoPath:         repoDir,
		Name:             "ho-test",
		CarryDirty:       true,
		CleanSourceDirty: true,
	})
	if err != nil || !hoToWT.OK || hoToWT.WorktreeID == "" {
		t.Fatalf("handoff to_worktree failed: %+v err=%v", hoToWT, err)
	}
	if _, err := os.Stat(filepath.Join(repoDir, "handoff.txt")); err == nil {
		t.Fatalf("expected clean_source_dirty to remove handoff.txt from main")
	}
	if _, err := os.Stat(filepath.Join(hoToWT.WorkspacePath, "handoff.txt")); err != nil {
		t.Fatalf("expected handoff.txt inside new worktree")
	}

	hoToLocal, err := mgr.Handoff(ctx, Request{
		Direction:   "to_local",
		WorktreeID:  hoToWT.WorktreeID,
		RemoveAfter: true,
	})
	if err != nil || !hoToLocal.OK || hoToLocal.WorktreeID != "" {
		t.Fatalf("handoff to_local failed: %+v err=%v", hoToLocal, err)
	}
	if _, err := os.Stat(filepath.Join(repoDir, "handoff.txt")); err != nil {
		t.Fatalf("expected handoff.txt back in main after to_local")
	}
}

func TestWorktreeReconcileAndSyncExternalDeleteAndGitMerge(t *testing.T) {
	ctx := context.Background()
	repoDir, _ := initTestRepoWithOrigin(t)
	dataDir := t.TempDir()

	var events []protocol.WorktreeEventPayload
	var mu sync.Mutex
	mgr := NewManager("run_test", dataDir, nil, func(ev protocol.WorktreeEventPayload) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	defer mgr.Close()

	// 1. Create a worktree, make uncommitted edits so stale stats (+adds/-dels) are non-zero, then delete externally via `git worktree remove`.
	wtDel, err := mgr.Create(ctx, CreateOptions{RepoPath: repoDir, Name: "ext-del"})
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(wtDel.WorktreePath, "README.md"), []byte("hello\nextra line\n"), 0o644)
	reconciledBefore, err := mgr.ReconcileList(ctx, repoDir, nil, false)
	if err != nil || len(reconciledBefore) != 1 || reconciledBefore[0].Additions == 0 {
		t.Fatalf("expected dirty stats before delete, got %+v err=%v", reconciledBefore, err)
	}
	// Simulate an agent deleting the worktree via shell `git worktree remove --force`.
	mustGit(t, repoDir, "worktree", "remove", "--force", wtDel.WorktreePath)
	mustGit(t, repoDir, "branch", "-D", wtDel.BranchName)

	reconciledAfter, err := mgr.ReconcileList(ctx, repoDir, reconciledBefore, false)
	if err != nil || len(reconciledAfter) != 1 {
		t.Fatalf("expected 1 reconciled entry, got %+v err=%v", reconciledAfter, err)
	}
	if reconciledAfter[0].Status != "removed" || reconciledAfter[0].Additions != 0 || reconciledAfter[0].ChangedFiles != 0 {
		t.Fatalf("expected externally deleted worktree marked removed with cleared stats, got %+v", reconciledAfter[0])
	}

	// 2. External `rm -rf` (prunable worktree) is also detected as removed on ReconcileList & SyncWorktree.
	wtPrunable, err := mgr.Create(ctx, CreateOptions{RepoPath: repoDir, Name: "ext-rmrf"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(wtPrunable.WorktreePath); err != nil {
		t.Fatal(err)
	}
	removed, _ := mgr.SyncWorktree(ctx, wtPrunable.ID, wtPrunable.WorktreePath, repoDir)
	if !removed {
		t.Fatalf("expected SyncWorktree to detect rm -rf deletion")
	}

	// 3. Chat-style local `git merge` into main (without pushing to origin/main) clears diff stats and marks status=merged.
	wtMerge, err := mgr.Create(ctx, CreateOptions{RepoPath: repoDir, Name: "chat-merge"})
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(wtMerge.WorktreePath, "README.md"), []byte("hello\nmerged from chat\n"), 0o644)
	_, dirtyRec := mgr.SyncWorktree(ctx, wtMerge.ID, wtMerge.WorktreePath, repoDir)
	if dirtyRec == nil || dirtyRec.Additions == 0 || dirtyRec.Status != "ready" {
		t.Fatalf("expected dirty ready state before merge, got %+v", dirtyRec)
	}
	mustGit(t, wtMerge.WorktreePath, "add", "README.md")
	mustGit(t, wtMerge.WorktreePath, "commit", "-m", "feat: chat commit")
	mustGit(t, repoDir, "merge", "--no-ff", "--no-edit", wtMerge.BranchName)

	removed, mergedRec := mgr.SyncWorktree(ctx, wtMerge.ID, wtMerge.WorktreePath, repoDir)
	if removed || mergedRec == nil {
		t.Fatalf("expected live merged record, removed=%v rec=%+v", removed, mergedRec)
	}
	if mergedRec.Status != "merged" || mergedRec.ChangedFiles != 0 || mergedRec.Additions != 0 || mergedRec.Deletions != 0 || mergedRec.AheadCount != 0 {
		t.Fatalf("expected clean merged status with zeroed stats, got %+v", mergedRec)
	}

	// Subsequent new edit on the merged worktree flips it back to ready with live diff counts.
	_ = os.WriteFile(filepath.Join(wtMerge.WorktreePath, "README.md"), []byte("hello\nmerged from chat\nnew edit\n"), 0o644)
	_, reEdited := mgr.SyncWorktree(ctx, wtMerge.ID, wtMerge.WorktreePath, repoDir)
	if reEdited == nil || reEdited.Status != "ready" || reEdited.ChangedFiles == 0 || reEdited.Additions == 0 {
		t.Fatalf("expected merged worktree to flip back to ready after new edits, got %+v", reEdited)
	}

	// 4. UI-style Merge(..., AutoCommit: true, RemoveAfter: false) clears stale pre-merge Additions/Deletions.
	mergeRes, err := mgr.Merge(ctx, Request{
		WorktreeID:    wtMerge.ID,
		TargetBranch:  "main",
		Strategy:      "squash",
		CommitMessage: "feat: squash re-edit",
		AutoCommit:    true,
		RemoveAfter:   false,
	})
	if err != nil || !mergeRes.OK || mergeRes.Worktree == nil {
		t.Fatalf("merge with auto_commit failed: %+v err=%v", mergeRes, err)
	}
	if mergeRes.Worktree.Status != "merged" || mergeRes.Worktree.ChangedFiles != 0 || mergeRes.Worktree.Additions != 0 || mergeRes.Worktree.Deletions != 0 {
		t.Fatalf("expected Merge to clear stale diff stats, got %+v", mergeRes.Worktree)
	}
}
