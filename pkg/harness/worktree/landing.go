package worktree

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/harness/workspace"
	"github.com/nex-harness/nex/pkg/protocol"
)

// DiffBase returns either working-tree diff or full branch-vs-base diff (reusing workspace.GitSummary).
func (m *Manager) DiffBase(ctx context.Context, req Request) (*DiffBaseResult, error) {
	rec, err := m.resolveWorktree(req.WorktreeID, req.WorktreePath, req.RepoPath)
	if err != nil {
		return nil, err
	}
	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = "branch_vs_base"
	}
	baseCommit := strings.TrimSpace(req.BaseCommit)
	if baseCommit == "" {
		baseCommit = strings.TrimSpace(rec.BaseCommit)
	}
	baseRef := strings.TrimSpace(req.BaseRef)
	if baseRef == "" {
		baseRef = strings.TrimSpace(rec.BaseRef)
	}
	compareTarget := baseCommit
	if compareTarget == "" {
		compareTarget = baseRef
	}

	stats := collectWorktreeStats(ctx, rec.WorktreePath, baseRef, baseCommit)

	if mode == "working" || compareTarget == "" {
		summary, err := m.wsSvc.GitSummary(ctx, rec.WorktreePath, true, req.RelPath)
		if err != nil {
			return nil, err
		}
		return &DiffBaseResult{
			Mode:        "working",
			BaseRef:     baseRef,
			BaseCommit:  baseCommit,
			AheadCount:  stats.AheadCount,
			BehindCount: stats.BehindCount,
			Summary:     summary,
		}, nil
	}

	// Build summary against compareTarget:
	// - "commits_only": git diff <compareTarget>...HEAD
	// - "branch_vs_base": git diff <compareTarget> (includes committed + staged + unstaged) + untracked files
	diffRange := compareTarget
	if mode == "commits_only" {
		diffRange = compareTarget + "...HEAD"
	}

	statusRaw, err := runGit(ctx, rec.WorktreePath, "diff", "--name-status", diffRange)
	if err != nil {
		return nil, err
	}
	numRaw, _ := runGit(ctx, rec.WorktreePath, "diff", "--numstat", diffRange)
	numMap := parseNumstatMap(numRaw)

	seen := make(map[string]bool)
	var files []workspace.GitFileChange
	totalAdds, totalDels := 0, 0

	for _, line := range strings.Split(strings.TrimSpace(statusRaw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 2 {
			continue
		}
		st := parts[0][:1]
		relP := filepath.ToSlash(parts[len(parts)-1])
		seen[relP] = true
		ns := numMap[relP]
		totalAdds += ns[0]
		totalDels += ns[1]

		fc := workspace.GitFileChange{
			RelPath:   relP,
			Status:    st,
			Additions: ns[0],
			Deletions: ns[1],
		}
		if req.RelPath == "" || req.RelPath == relP {
			isLock := strings.HasSuffix(relP, "-lock.json") || strings.HasSuffix(relP, ".lock") || strings.HasSuffix(relP, "go.sum")
			if req.RelPath == "" && (isLock || ns[0]+ns[1] > 2000) {
				fc.Folded = true
			} else {
				if dOut, dErr := runGit(ctx, rec.WorktreePath, "diff", diffRange, "--", relP); dErr == nil {
					fc.Diff = dOut
				}
			}
		}
		files = append(files, fc)
	}

	// Include untracked files in branch_vs_base mode so newly created uncommitted files show up.
	if mode == "branch_vs_base" {
		if untrackedRaw, uErr := runGit(ctx, rec.WorktreePath, "ls-files", "--others", "--exclude-standard"); uErr == nil {
			for _, line := range strings.Split(strings.TrimSpace(untrackedRaw), "\n") {
				relP := filepath.ToSlash(strings.TrimSpace(line))
				if relP == "" || seen[relP] {
					continue
				}
				seen[relP] = true
				adds, diffTxt := syntheticUntrackedDiff(rec.WorktreePath, relP)
				totalAdds += adds
				fc := workspace.GitFileChange{
					RelPath:   relP,
					Status:    "?",
					Unstaged:  true,
					Additions: adds,
				}
				if req.RelPath == "" || req.RelPath == relP {
					if req.RelPath == "" && adds > 2000 {
						fc.Folded = true
					} else {
						fc.Diff = diffTxt
					}
				}
				files = append(files, fc)
			}
		}
	}

	branchLabel := rec.BranchName
	if branchLabel == "" {
		branchLabel = "HEAD (detached)"
	}

	return &DiffBaseResult{
		Mode:        mode,
		BaseRef:     baseRef,
		BaseCommit:  baseCommit,
		AheadCount:  stats.AheadCount,
		BehindCount: stats.BehindCount,
		Summary: &workspace.GitSummary{
			IsGitRepo:    true,
			Branch:       branchLabel,
			ChangedFiles: len(files),
			Additions:    totalAdds,
			Deletions:    totalDels,
			Files:        files,
		},
	}, nil
}

func parseNumstatMap(raw string) map[string][2]int {
	out := make(map[string][2]int)
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 3 {
			continue
		}
		a, _ := strconv.Atoi(parts[0])
		d, _ := strconv.Atoi(parts[1])
		p := filepath.ToSlash(parts[len(parts)-1])
		// Handle rename notation `a/{old => new}` by taking raw path if no brace.
		out[p] = [2]int{a, d}
	}
	return out
}

func syntheticUntrackedDiff(wtPath, relPath string) (int, string) {
	full := filepath.Join(wtPath, filepath.FromSlash(relPath))
	raw, err := os.ReadFile(full)
	if err != nil || len(raw) > 256*1024 {
		return 0, ""
	}
	lines := strings.Split(string(raw), "\n")
	var b strings.Builder
	b.WriteString(fmt.Sprintf("--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n", relPath, len(lines)))
	for _, l := range lines {
		b.WriteByte('+')
		b.WriteString(l)
		b.WriteByte('\n')
	}
	return len(lines), b.String()
}

// ApplyToMain applies worktree changes onto the main repository working directory with dry-run conflict checks.
func (m *Manager) ApplyToMain(ctx context.Context, req Request) (*ApplyResult, error) {
	rec, err := m.resolveWorktree(req.WorktreeID, req.WorktreePath, req.RepoPath)
	if err != nil {
		return nil, err
	}
	scope := strings.TrimSpace(req.Scope)
	if scope == "" {
		scope = "all"
	}

	var diffArgs []string
	switch scope {
	case "working":
		diffArgs = []string{"diff", "--binary", "HEAD"}
	case "committed":
		base := rec.BaseCommit
		if base == "" {
			base = rec.BaseRef
		}
		if base == "" {
			return nil, errors.New("cannot compute committed diff without base_commit or base_ref")
		}
		diffArgs = []string{"diff", "--binary", base + "...HEAD"}
	default: // "all"
		base := rec.BaseCommit
		if base == "" {
			base = rec.BaseRef
		}
		if base != "" {
			diffArgs = []string{"diff", "--binary", base}
		} else {
			diffArgs = []string{"diff", "--binary", "HEAD"}
		}
	}

	patchStr, err := runGit(ctx, rec.WorktreePath, diffArgs...)
	if err != nil {
		return nil, err
	}

	var untracked []string
	if scope != "committed" {
		if raw, uErr := runGit(ctx, rec.WorktreePath, "ls-files", "--others", "--exclude-standard"); uErr == nil {
			for _, l := range strings.Split(strings.TrimSpace(raw), "\n") {
				if p := strings.TrimSpace(l); p != "" {
					untracked = append(untracked, p)
				}
			}
		}
	}

	if strings.TrimSpace(patchStr) == "" && len(untracked) == 0 {
		return &ApplyResult{OK: true, AppliedFiles: 0, Message: "no changes to apply"}, nil
	}

	// Check untracked file collisions in main repo before mutating anything.
	var collisions []string
	for _, rel := range untracked {
		dst := filepath.Join(rec.RepoRootPath, filepath.FromSlash(rel))
		if _, statErr := os.Stat(dst); statErr == nil {
			collisions = append(collisions, rel)
		}
	}
	if len(collisions) > 0 && !req.Force {
		return &ApplyResult{
			OK:        false,
			Conflicts: collisions,
			Message:   fmt.Sprintf("main workspace already contains untracked target file(s): %s", strings.Join(collisions, ", ")),
		}, nil
	}

	appliedCount := 0
	if strings.TrimSpace(patchStr) != "" {
		// Pre-check patch cleanly against main checkout.
		if _, checkErr := runGitWithInput(ctx, rec.RepoRootPath, []byte(patchStr), "apply", "--check"); checkErr != nil {
			// Try 3-way check; if that fails too, report conflicts cleanly without leaving conflict markers.
			if _, threeWayCheckErr := runGitWithInput(ctx, rec.RepoRootPath, []byte(patchStr), "apply", "--3way", "--check"); threeWayCheckErr != nil {
				conflicts := extractPatchFiles(patchStr)
				return &ApplyResult{
					OK:        false,
					Conflicts: conflicts,
					Message:   fmt.Sprintf("patch conflict applying to main workspace: %v", checkErr),
				}, nil
			}
			if _, applyErr := runGitWithInput(ctx, rec.RepoRootPath, []byte(patchStr), "apply", "--3way"); applyErr != nil {
				return &ApplyResult{
					OK:        false,
					Conflicts: extractPatchFiles(patchStr),
					Message:   fmt.Sprintf("3-way apply failed: %v", applyErr),
				}, nil
			}
		} else {
			if _, applyErr := runGitWithInput(ctx, rec.RepoRootPath, []byte(patchStr), "apply"); applyErr != nil {
				return nil, applyErr
			}
		}
		appliedCount += len(extractPatchFiles(patchStr))
	}

	for _, rel := range untracked {
		src := filepath.Join(rec.WorktreePath, filepath.FromSlash(rel))
		dst := filepath.Join(rec.RepoRootPath, filepath.FromSlash(rel))
		info, iErr := os.Stat(src)
		if iErr != nil || !info.Mode().IsRegular() {
			continue
		}
		if err := copyFilePreserveMode(src, dst, info.Mode()); err != nil {
			return nil, fmt.Errorf("copy untracked file %s: %w", rel, err)
		}
		appliedCount++
	}

	removed := false
	if req.RemoveAfter {
		if rmErr := m.Remove(ctx, RemoveOptions{
			WorktreeID:   rec.ID,
			WorktreePath: rec.WorktreePath,
			RepoRootPath: rec.RepoRootPath,
			BranchName:   rec.BranchName,
			DeleteBranch: true,
			Force:        true,
		}); rmErr == nil {
			removed = true
		}
	}

	return &ApplyResult{
		OK:           true,
		AppliedFiles: appliedCount,
		Removed:      removed,
		Message:      fmt.Sprintf("applied %d file(s) to %s", appliedCount, rec.RepoRootPath),
	}, nil
}

func extractPatchFiles(patch string) []string {
	seen := make(map[string]bool)
	var files []string
	for _, line := range strings.Split(patch, "\n") {
		if strings.HasPrefix(line, "diff --git ") {
			fields := strings.Fields(line)
			if len(fields) >= 4 {
				p := strings.TrimPrefix(fields[3], "b/")
				if !seen[p] {
					seen[p] = true
					files = append(files, p)
				}
			}
		}
	}
	return files
}

// carryDirtyChanges copies uncommitted tracked diffs and untracked files from srcDir into dstDir.
func carryDirtyChanges(ctx context.Context, srcDir, dstDir string) error {
	patchStr, err := runGit(ctx, srcDir, "diff", "--binary", "HEAD")
	if err == nil && strings.TrimSpace(patchStr) != "" {
		if _, aErr := runGitWithInput(ctx, dstDir, []byte(patchStr), "apply", "--3way"); aErr != nil {
			return aErr
		}
	}
	if raw, uErr := runGit(ctx, srcDir, "ls-files", "--others", "--exclude-standard"); uErr == nil {
		for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
			rel := strings.TrimSpace(line)
			if rel == "" {
				continue
			}
			src := filepath.Join(srcDir, filepath.FromSlash(rel))
			dst := filepath.Join(dstDir, filepath.FromSlash(rel))
			if info, iErr := os.Stat(src); iErr == nil && info.Mode().IsRegular() && info.Size() <= maxCopyFileBytes {
				_ = copyFilePreserveMode(src, dst, info.Mode())
			}
		}
	}
	return nil
}

// Handoff shifts a session and its working edits bidirectionally between Local and Worktree.
func (m *Manager) Handoff(ctx context.Context, req Request) (*HandoffResult, error) {
	dir := strings.ToLower(strings.TrimSpace(req.Direction))
	switch dir {
	case "to_local":
		rec, err := m.resolveWorktree(req.WorktreeID, req.WorktreePath, req.RepoPath)
		if err != nil {
			return nil, err
		}
		applyRes, err := m.ApplyToMain(ctx, Request{
			WorktreeID:   rec.ID,
			WorktreePath: rec.WorktreePath,
			RepoPath:     rec.RepoRootPath,
			Scope:        "all",
			Force:        req.Force,
			RemoveAfter:  req.RemoveAfter,
		})
		if err != nil {
			return nil, err
		}
		if !applyRes.OK {
			return &HandoffResult{
				OK:            false,
				Direction:     "to_local",
				WorkspacePath: rec.WorktreePath,
				ProjectPath:   rec.RepoRootPath,
				WorktreeID:    rec.ID,
				Conflicts:     applyRes.Conflicts,
				Message:       applyRes.Message,
			}, nil
		}
		return &HandoffResult{
			OK:            true,
			Direction:     "to_local",
			WorkspacePath: rec.RepoRootPath,
			ProjectPath:   rec.RepoRootPath,
			WorktreeID:    "",
			Message:       applyRes.Message,
		}, nil

	case "to_worktree":
		repoRoot, err := ResolveRepoRoot(ctx, req.RepoPath)
		if err != nil {
			return nil, err
		}
		wt, err := m.Create(ctx, CreateOptions{
			RepoPath:           repoRoot,
			Name:               req.Name,
			BaseRef:            req.BaseRef,
			BaseRefMode:        "local_head",
			BranchMode:         req.BranchMode,
			CarryDirty:         req.CarryDirty,
			SourceDir:          repoRoot,
			Origin:             "user",
			CreatedBySessionID: req.CreatedBySessionID,
		})
		if err != nil {
			return nil, err
		}
		if req.CarryDirty && req.CleanSourceDirty {
			_, _ = runGit(ctx, repoRoot, "checkout", "--", ".")
			_, _ = runGit(ctx, repoRoot, "clean", "-fd")
		}
		return &HandoffResult{
			OK:            true,
			Direction:     "to_worktree",
			WorkspacePath: wt.WorktreePath,
			ProjectPath:   wt.RepoRootPath,
			WorktreeID:    wt.ID,
			Worktree:      wt,
			Message:       fmt.Sprintf("moved session into worktree %s (%s)", wt.Name, wt.BranchName),
		}, nil

	default:
		return nil, fmt.Errorf("invalid handoff direction %q (expected to_local or to_worktree)", req.Direction)
	}
}

// SyncBase updates a worktree with the latest commits from its base_ref via rebase or merge.
func (m *Manager) SyncBase(ctx context.Context, req Request) (*SyncBaseResult, error) {
	rec, err := m.resolveWorktree(req.WorktreeID, req.WorktreePath, req.RepoPath)
	if err != nil {
		return nil, err
	}
	baseRef := strings.TrimSpace(req.BaseRef)
	if baseRef == "" {
		baseRef = strings.TrimSpace(rec.BaseRef)
	}
	if baseRef == "" {
		return nil, errors.New("base_ref is required for sync_base")
	}
	strategy := strings.ToLower(strings.TrimSpace(req.Strategy))
	if strategy != "merge" {
		strategy = "rebase"
	}

	if stats := collectWorktreeStats(ctx, rec.WorktreePath, baseRef, rec.BaseCommit); stats.Dirty {
		return &SyncBaseResult{
			OK:       false,
			Strategy: strategy,
			Output:   "worktree has uncommitted changes; commit or stash before syncing base",
			Worktree: rec,
		}, nil
	}

	if req.Fetch && strings.Contains(baseRef, "/") {
		remote := strings.SplitN(baseRef, "/", 2)[0]
		_, _ = runGit(ctx, rec.WorktreePath, "fetch", remote)
	}

	var out string
	var syncErr error
	if strategy == "rebase" {
		out, syncErr = runGit(ctx, rec.WorktreePath, "rebase", baseRef)
		if syncErr != nil {
			conflicts := listUnmergedFiles(ctx, rec.WorktreePath)
			_, _ = runGit(ctx, rec.WorktreePath, "rebase", "--abort")
			return &SyncBaseResult{
				OK:        false,
				Strategy:  strategy,
				Conflicts: conflicts,
				Output:    syncErr.Error(),
				Worktree:  rec,
			}, nil
		}
	} else {
		out, syncErr = runGit(ctx, rec.WorktreePath, "merge", "--no-edit", baseRef)
		if syncErr != nil {
			conflicts := listUnmergedFiles(ctx, rec.WorktreePath)
			_, _ = runGit(ctx, rec.WorktreePath, "merge", "--abort")
			return &SyncBaseResult{
				OK:        false,
				Strategy:  strategy,
				Conflicts: conflicts,
				Output:    syncErr.Error(),
				Worktree:  rec,
			}, nil
		}
	}

	if newBaseSHA, err := runGit(ctx, rec.WorktreePath, "rev-parse", "--verify", baseRef+"^{commit}"); err == nil {
		rec.BaseCommit = strings.TrimSpace(newBaseSHA)
	}
	stats := collectWorktreeStats(ctx, rec.WorktreePath, baseRef, rec.BaseCommit)
	rec.ChangedFiles = stats.ChangedFiles
	rec.Additions = stats.Additions
	rec.Deletions = stats.Deletions
	rec.AheadCount = stats.AheadCount
	rec.BehindCount = stats.BehindCount
	rec.UpdatedAt = time.Now().UnixMilli()
	m.storeRecord(*rec)
	m.emit(protocol.WorktreeEventPayload{Kind: "updated", WorktreeID: rec.ID, Worktree: rec})

	return &SyncBaseResult{
		OK:       true,
		Strategy: strategy,
		Output:   strings.TrimSpace(out),
		Worktree: rec,
	}, nil
}

// Merge integrates a worktree branch into target_branch in the main repository.
func (m *Manager) Merge(ctx context.Context, req Request) (*MergeResult, error) {
	rec, err := m.resolveWorktree(req.WorktreeID, req.WorktreePath, req.RepoPath)
	if err != nil {
		return nil, err
	}
	strategy := strings.ToLower(strings.TrimSpace(req.Strategy))
	if strategy != "squash" && strategy != "ff" {
		strategy = "merge"
	}

	// Ensure uncommitted edits in worktree are handled.
	stats := collectWorktreeStats(ctx, rec.WorktreePath, rec.BaseRef, rec.BaseCommit)
	if stats.Dirty {
		if !req.AutoCommit {
			return &MergeResult{
				OK:       false,
				Strategy: strategy,
				Output:   "worktree has uncommitted changes; commit them first or pass auto_commit=true",
				Worktree: rec,
			}, nil
		}
		msg := strings.TrimSpace(req.CommitMessage)
		if msg == "" {
			msg = fmt.Sprintf("chore(worktree): commit %s before merge", rec.Name)
		}
		if _, err := runGit(ctx, rec.WorktreePath, "add", "-A"); err != nil {
			return nil, err
		}
		if _, err := runGit(ctx, rec.WorktreePath, "commit", "-m", msg); err != nil {
			return nil, err
		}
	}

	// Materialize detached HEAD into a branch before merging.
	if rec.BranchName == "" {
		mat, err := m.MaterializeBranch(ctx, rec.ID, rec.WorktreePath, "")
		if err != nil {
			return nil, err
		}
		rec = mat
	}

	target := strings.TrimSpace(req.TargetBranch)
	if target == "" {
		target = deriveLocalTargetBranch(ctx, rec.RepoRootPath, rec.BaseRef)
	}
	if target == "" {
		return nil, errors.New("target_branch could not be determined")
	}

	// Main checkout must be clean before merging into target branch.
	mainStats := collectWorktreeStats(ctx, rec.RepoRootPath, "", "")
	if mainStats.Dirty {
		return &MergeResult{
			OK:           false,
			Strategy:     strategy,
			TargetBranch: target,
			Output:       "main repository checkout has uncommitted changes; commit or stash them before merging",
			Worktree:     rec,
		}, nil
	}

	origBranch := mainStats.BranchName
	if origBranch != target {
		if _, err := runGit(ctx, rec.RepoRootPath, "checkout", target); err != nil {
			return nil, fmt.Errorf("checkout target branch %s: %w", target, err)
		}
		defer func() {
			if origBranch != "" && origBranch != target {
				_, _ = runGit(context.Background(), rec.RepoRootPath, "checkout", origBranch)
			}
		}()
	}

	var out string
	var mergeErr error
	switch strategy {
	case "ff":
		out, mergeErr = runGit(ctx, rec.RepoRootPath, "merge", "--ff-only", rec.BranchName)
	case "squash":
		out, mergeErr = runGit(ctx, rec.RepoRootPath, "merge", "--squash", rec.BranchName)
		if mergeErr == nil {
			msg := strings.TrimSpace(req.CommitMessage)
			if msg == "" {
				msg = fmt.Sprintf("feat: merge %s", rec.BranchName)
			}
			cOut, cErr := runGit(ctx, rec.RepoRootPath, "commit", "-m", msg)
			if cErr != nil {
				mergeErr = cErr
			} else {
				out = out + "\n" + cOut
			}
		}
	default: // "merge"
		msg := strings.TrimSpace(req.CommitMessage)
		if msg != "" {
			out, mergeErr = runGit(ctx, rec.RepoRootPath, "merge", "--no-ff", "-m", msg, rec.BranchName)
		} else {
			out, mergeErr = runGit(ctx, rec.RepoRootPath, "merge", "--no-ff", "--no-edit", rec.BranchName)
		}
	}

	if mergeErr != nil {
		conflicts := listUnmergedFiles(ctx, rec.RepoRootPath)
		if strategy == "squash" {
			_, _ = runGit(ctx, rec.RepoRootPath, "reset", "--hard", "HEAD")
		} else {
			_, _ = runGit(ctx, rec.RepoRootPath, "merge", "--abort")
		}
		return &MergeResult{
			OK:           false,
			Strategy:     strategy,
			TargetBranch: target,
			Conflicts:    conflicts,
			Output:       mergeErr.Error(),
			Worktree:     rec,
		}, nil
	}

	mergeSHA, _ := runGit(ctx, rec.RepoRootPath, "rev-parse", "--short", "HEAD")
	rec.Status = "merged"
	rec.AheadCount = 0
	rec.UpdatedAt = time.Now().UnixMilli()
	m.storeRecord(*rec)
	m.emit(protocol.WorktreeEventPayload{Kind: "updated", WorktreeID: rec.ID, Worktree: rec})

	removed := false
	if req.RemoveAfter {
		if rmErr := m.Remove(ctx, RemoveOptions{
			WorktreeID:   rec.ID,
			WorktreePath: rec.WorktreePath,
			RepoRootPath: rec.RepoRootPath,
			BranchName:   rec.BranchName,
			DeleteBranch: true,
			Force:        true,
		}); rmErr == nil {
			removed = true
		}
	}

	return &MergeResult{
		OK:           true,
		Strategy:     strategy,
		TargetBranch: target,
		MergeCommit:  strings.TrimSpace(mergeSHA),
		Removed:      removed,
		Output:       strings.TrimSpace(out),
		Worktree:     rec,
	}, nil
}

func deriveLocalTargetBranch(ctx context.Context, repoRoot, baseRef string) string {
	ref := strings.TrimSpace(baseRef)
	if strings.HasPrefix(ref, "origin/") {
		cand := strings.TrimPrefix(ref, "origin/")
		if branchExists(ctx, repoRoot, cand) {
			return cand
		}
	}
	if ref != "" && ref != "HEAD" && branchExists(ctx, repoRoot, ref) {
		return ref
	}
	for _, cand := range []string{"main", "master"} {
		if branchExists(ctx, repoRoot, cand) {
			return cand
		}
	}
	if cur, err := runGit(ctx, repoRoot, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		b := strings.TrimSpace(cur)
		if b != "" && b != "HEAD" {
			return b
		}
	}
	return ""
}

func listUnmergedFiles(ctx context.Context, dir string) []string {
	raw, err := runGit(ctx, dir, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil
	}
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(raw), "\n") {
		if f := strings.TrimSpace(l); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// Push pushes the worktree branch to remote (materializing a branch first if detached).
func (m *Manager) Push(ctx context.Context, req Request) (*PushResult, error) {
	rec, err := m.resolveWorktree(req.WorktreeID, req.WorktreePath, req.RepoPath)
	if err != nil {
		return nil, err
	}
	if rec.BranchName == "" {
		mat, err := m.MaterializeBranch(ctx, rec.ID, rec.WorktreePath, req.BranchName)
		if err != nil {
			return nil, err
		}
		rec = mat
	}
	remote := strings.TrimSpace(req.Remote)
	if remote == "" {
		remote = "origin"
	}
	args := []string{"push"}
	if req.SetUpstream || true {
		args = append(args, "-u")
	}
	if req.ForceWithLease {
		args = append(args, "--force-with-lease")
	}
	args = append(args, remote, rec.BranchName)

	out, err := runGit(ctx, rec.WorktreePath, args...)
	if err != nil {
		return nil, err
	}
	compareURL := buildCompareURL(ctx, rec.WorktreePath, remote, deriveLocalTargetBranch(ctx, rec.RepoRootPath, rec.BaseRef), rec.BranchName)
	return &PushResult{
		OK:         true,
		Remote:     remote,
		BranchName: rec.BranchName,
		Output:     strings.TrimSpace(out),
		CompareURL: compareURL,
		Worktree:   rec,
	}, nil
}

var prNumberRe = regexp.MustCompile(`/(?:pull|pulls|merge_requests)/(\d+)`)

// CreatePR pushes the worktree branch and opens a Pull Request using `gh` / `glab` if available,
// or falls back gracefully to a prefilled compare URL.
func (m *Manager) CreatePR(ctx context.Context, req Request) (*PRResult, error) {
	pushRes, err := m.Push(ctx, req)
	if err != nil {
		return nil, err
	}
	rec := pushRes.Worktree
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = rec.Name
		if title == "" {
			title = rec.BranchName
		}
	}
	body := strings.TrimSpace(req.Body)
	baseBranch := strings.TrimSpace(req.BaseRef)
	if baseBranch == "" {
		baseBranch = deriveLocalTargetBranch(ctx, rec.RepoRootPath, rec.BaseRef)
	}
	baseBranch = strings.TrimPrefix(baseBranch, "origin/")

	if ghPath, err := exec.LookPath("gh"); err == nil && ghPath != "" {
		args := []string{"pr", "create", "--title", title, "--body", body, "--head", rec.BranchName}
		if baseBranch != "" {
			args = append(args, "--base", baseBranch)
		}
		if req.Draft {
			args = append(args, "--draft")
		}
		cmd := exec.CommandContext(ctx, ghPath, args...)
		cmd.Dir = rec.WorktreePath
		outBytes, ghErr := cmd.CombinedOutput()
		outStr := strings.TrimSpace(string(outBytes))
		if ghErr == nil {
			prURL := extractFirstURL(outStr)
			prNum := extractPRNumber(prURL)
			prState := "open"
			if req.Draft {
				prState = "draft"
			}
			rec.PRURL = prURL
			rec.PRNumber = prNum
			rec.PRState = prState
			rec.Status = "pr_open"
			rec.UpdatedAt = time.Now().UnixMilli()
			m.storeRecord(*rec)
			m.emit(protocol.WorktreeEventPayload{Kind: "updated", WorktreeID: rec.ID, Worktree: rec})
			return &PRResult{
				OK:         true,
				Provider:   "gh",
				PRURL:      prURL,
				PRNumber:   prNum,
				PRState:    prState,
				CompareURL: pushRes.CompareURL,
				Worktree:   rec,
			}, nil
		}
		// Fallback to compare link while surfacing gh error message.
		return &PRResult{
			OK:         true,
			Provider:   "link_only",
			CompareURL: pushRes.CompareURL,
			Message:    fmt.Sprintf("branch pushed; gh pr create returned: %s", outStr),
			Worktree:   rec,
		}, nil
	}

	return &PRResult{
		OK:         true,
		Provider:   "link_only",
		CompareURL: pushRes.CompareURL,
		Message:    "branch pushed; open compare URL to create Pull Request (gh CLI not installed on runner)",
		Worktree:   rec,
	}, nil
}

// RefreshPRStatus polls PR state and CI checks via `gh pr view` when available.
func (m *Manager) RefreshPRStatus(ctx context.Context, req Request) (*PRResult, error) {
	rec, err := m.resolveWorktree(req.WorktreeID, req.WorktreePath, req.RepoPath)
	if err != nil {
		return nil, err
	}
	if rec.BranchName == "" {
		return &PRResult{OK: true, Worktree: rec, Message: "no branch associated"}, nil
	}
	ghPath, err := exec.LookPath("gh")
	if err != nil || ghPath == "" {
		return &PRResult{
			OK:       true,
			Provider: "link_only",
			PRURL:    rec.PRURL,
			PRNumber: rec.PRNumber,
			PRState:  rec.PRState,
			CIStatus: rec.CIStatus,
			Worktree: rec,
		}, nil
	}

	cmd := exec.CommandContext(ctx, ghPath, "pr", "view", rec.BranchName, "--json", "url,number,state,isDraft,statusCheckRollup")
	cmd.Dir = rec.WorktreePath
	out, ghErr := cmd.Output()
	if ghErr != nil {
		return &PRResult{OK: true, Provider: "gh", Worktree: rec, Message: "no PR found for branch"}, nil
	}
	var parsed struct {
		URL     string `json:"url"`
		Number  int    `json:"number"`
		State   string `json:"state"`
		IsDraft bool   `json:"isDraft"`
		Checks  []struct {
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
		} `json:"statusCheckRollup"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return nil, err
	}
	prState := strings.ToLower(parsed.State)
	if prState == "open" && parsed.IsDraft {
		prState = "draft"
	}
	ci := summarizeCIChecks(parsed.Checks)
	rec.PRURL = parsed.URL
	rec.PRNumber = parsed.Number
	rec.PRState = prState
	rec.CIStatus = ci
	if prState == "merged" {
		rec.Status = "merged"
	} else if prState == "open" || prState == "draft" {
		rec.Status = "pr_open"
	}
	rec.UpdatedAt = time.Now().UnixMilli()
	m.storeRecord(*rec)
	m.emit(protocol.WorktreeEventPayload{Kind: "updated", WorktreeID: rec.ID, Worktree: rec})

	return &PRResult{
		OK:       true,
		Provider: "gh",
		PRURL:    rec.PRURL,
		PRNumber: rec.PRNumber,
		PRState:  rec.PRState,
		CIStatus: rec.CIStatus,
		Worktree: rec,
	}, nil
}

func summarizeCIChecks(checks []struct {
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
}) string {
	if len(checks) == 0 {
		return ""
	}
	pending := false
	for _, c := range checks {
		conc := strings.ToUpper(c.Conclusion)
		st := strings.ToUpper(c.Status)
		if conc == "FAILURE" || conc == "TIMED_OUT" || conc == "ACTION_REQUIRED" || conc == "CANCELLED" {
			return "failure"
		}
		if st != "COMPLETED" && conc == "" {
			pending = true
		}
	}
	if pending {
		return "pending"
	}
	return "success"
}

func buildCompareURL(ctx context.Context, dir, remote, baseBranch, headBranch string) string {
	raw, err := runGit(ctx, dir, "remote", "get-url", remote)
	if err != nil {
		return ""
	}
	remoteURL := strings.TrimSpace(raw)
	if remoteURL == "" {
		return ""
	}
	var hostPath string
	if strings.HasPrefix(remoteURL, "git@") {
		rest := strings.TrimPrefix(remoteURL, "git@")
		hostPath = strings.Replace(rest, ":", "/", 1)
	} else if u, err := url.Parse(remoteURL); err == nil && u.Host != "" {
		hostPath = u.Host + u.Path
	} else {
		return ""
	}
	hostPath = strings.TrimSuffix(hostPath, ".git")
	if baseBranch == "" {
		baseBranch = "main"
	}
	return fmt.Sprintf("https://%s/compare/%s...%s", hostPath, url.PathEscape(baseBranch), url.PathEscape(headBranch))
}

func extractFirstURL(s string) string {
	for _, field := range strings.Fields(s) {
		if strings.HasPrefix(field, "http://") || strings.HasPrefix(field, "https://") {
			return strings.TrimRight(field, ".,;)")
		}
	}
	return ""
}

func extractPRNumber(u string) int {
	if m := prNumberRe.FindStringSubmatch(u); len(m) == 2 {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}
