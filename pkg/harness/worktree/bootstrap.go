package worktree

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

const (
	maxCopyFileBytes   = 50 * 1024 * 1024 // 50 MB safety cap per copied ignored file
	maxStoredSetupLog  = 32 * 1024        // 32 KB tail kept in WorktreeRecord.SetupLog
	teardownTimeoutSec = 60
)

type projectHooksConfig struct {
	Setup               []string `json:"setup"`
	SetupUnix           []string `json:"setup_unix"`
	SetupWindows        []string `json:"setup_windows"`
	Teardown            []string `json:"teardown"`
	CopyFiles           []string `json:"copy_files"`
	SymlinkDirs         []string `json:"symlink_dirs"`
	// Cursor `.cursor/worktrees.json` compatibility aliases
	CursorSetup        []string `json:"setup-worktree"`
	CursorSetupUnix    []string `json:"setup-worktree-unix"`
	CursorSetupWindows []string `json:"setup-worktree-windows"`
}

func loadProjectWorktreeHooks(repoRoot string) projectHooksConfig {
	var cfg projectHooksConfig
	candidates := []string{
		filepath.Join(repoRoot, ".nex", "worktrees.json"),
		filepath.Join(repoRoot, ".cursor", "worktrees.json"),
	}
	for _, p := range candidates {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if json.Unmarshal(raw, &cfg) == nil {
			return cfg
		}
	}
	return cfg
}

func resolveSetupCommands(cfg projectHooksConfig) []string {
	var cmds []string
	if runtime.GOOS == "windows" {
		cmds = append(cmds, cfg.SetupWindows...)
		cmds = append(cmds, cfg.CursorSetupWindows...)
	} else {
		cmds = append(cmds, cfg.SetupUnix...)
		cmds = append(cmds, cfg.CursorSetupUnix...)
	}
	cmds = append(cmds, cfg.Setup...)
	cmds = append(cmds, cfg.CursorSetup...)
	var clean []string
	for _, c := range cmds {
		if s := strings.TrimSpace(c); s != "" {
			clean = append(clean, s)
		}
	}
	return clean
}

// copyIncludedIgnoredFiles copies ignored/untracked files matching `.worktreeinclude`,
// `.nex/worktrees.json` `copy_files`, and global patterns from repoRoot into wtPath.
func copyIncludedIgnoredFiles(repoRoot, wtPath string, globalPatterns []string) (int, string) {
	var patterns []string
	if raw, err := os.ReadFile(filepath.Join(repoRoot, ".worktreeinclude")); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			patterns = append(patterns, trimmed)
		}
	}
	hookCfg := loadProjectWorktreeHooks(repoRoot)
	patterns = append(patterns, hookCfg.CopyFiles...)
	patterns = append(patterns, globalPatterns...)

	if len(patterns) == 0 {
		return 0, ""
	}

	realRepoRoot := normalizeRealPath(repoRoot)
	var logs []string
	copied := 0

	_ = filepath.WalkDir(repoRoot, func(fullPath string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, rErr := filepath.Rel(repoRoot, fullPath)
		if rErr != nil || rel == "." {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		// Never descend into .git or Nex's own legacy internal worktree folder.
		if d.IsDir() {
			base := d.Name()
			if base == ".git" {
				return filepath.SkipDir
			}
			// Skip heavy dependency/build directories unless explicitly referenced by a pattern.
			if (base == "node_modules" || base == ".venv" || base == "target" || base == "dist") && !patternExplicitlyMentions(patterns, slashRel) {
				return filepath.SkipDir
			}
			return nil
		}

		if !matchIncludePatterns(patterns, slashRel) {
			return nil
		}
		// Reject any path traversal.
		if strings.HasPrefix(slashRel, "../") || strings.Contains(slashRel, "/../") {
			return nil
		}
		// Ensure symlink does not escape repoRoot.
		if d.Type()&os.ModeSymlink != 0 {
			resolved, sErr := filepath.EvalSymlinks(fullPath)
			if sErr != nil {
				return nil
			}
			if !isSubpath(realRepoRoot, resolved) {
				logs = append(logs, fmt.Sprintf("[worktreeinclude] skipped escaping symlink: %s", slashRel))
				return nil
			}
		}

		info, iErr := os.Stat(fullPath)
		if iErr != nil || !info.Mode().IsRegular() {
			return nil
		}
		if info.Size() > maxCopyFileBytes {
			logs = append(logs, fmt.Sprintf("[worktreeinclude] skipped large file (>50MB): %s", slashRel))
			return nil
		}

		dst := filepath.Join(wtPath, filepath.FromSlash(slashRel))
		// Never overwrite git-tracked files already present in the fresh worktree.
		if _, existsErr := os.Stat(dst); existsErr == nil {
			return nil
		}
		if err := copyFilePreserveMode(fullPath, dst, info.Mode()); err != nil {
			logs = append(logs, fmt.Sprintf("[worktreeinclude] failed to copy %s: %v", slashRel, err))
			return nil
		}
		copied++
		return nil
	})

	if copied > 0 {
		logs = append([]string{fmt.Sprintf("[worktreeinclude] copied %d file(s)", copied)}, logs...)
	}
	return copied, strings.Join(logs, "\n")
}

func patternExplicitlyMentions(patterns []string, dirSlash string) bool {
	prefix := dirSlash + "/"
	for _, p := range patterns {
		clean := strings.TrimPrefix(strings.TrimPrefix(p, "!"), "/")
		if clean == dirSlash || strings.HasPrefix(clean, prefix) {
			return true
		}
	}
	return false
}

func matchIncludePatterns(patterns []string, relSlash string) bool {
	matched := false
	for _, raw := range patterns {
		p := strings.TrimSpace(raw)
		if p == "" || strings.HasPrefix(p, "#") {
			continue
		}
		negate := false
		if strings.HasPrefix(p, "!") {
			negate = true
			p = strings.TrimPrefix(p, "!")
		}
		p = strings.TrimPrefix(p, "./")
		p = strings.TrimPrefix(p, "/")
		if p == "" {
			continue
		}
		if globMatchPath(p, relSlash) {
			matched = !negate
		}
	}
	return matched
}

// globMatchPath supports exact paths, directory prefixes (`dir/`), single `*` globs, and `**` recursive globs.
func globMatchPath(pattern, relSlash string) bool {
	if strings.HasSuffix(pattern, "/") {
		return strings.HasPrefix(relSlash, pattern)
	}
	if strings.Contains(pattern, "**") {
		parts := strings.Split(pattern, "**")
		if len(parts) == 2 {
			prefix := parts[0]
			suffix := strings.TrimPrefix(parts[1], "/")
			if prefix != "" && !strings.HasPrefix(relSlash, prefix) {
				return false
			}
			rest := strings.TrimPrefix(relSlash, prefix)
			if suffix == "" {
				return true
			}
			if ok, _ := filepath.Match(suffix, rest); ok {
				return true
			}
			if ok, _ := filepath.Match(suffix, filepath.Base(rest)); ok {
				return true
			}
			// Also check tail path segments.
			segs := strings.Split(rest, "/")
			for i := range segs {
				tail := strings.Join(segs[i:], "/")
				if ok, _ := filepath.Match(suffix, tail); ok {
					return true
				}
			}
			return false
		}
	}
	if !strings.Contains(pattern, "/") {
		// Basename match (e.g. `.env.local`, `*.pem`)
		if ok, _ := filepath.Match(pattern, filepath.Base(relSlash)); ok {
			return true
		}
	}
	if ok, _ := filepath.Match(pattern, relSlash); ok {
		return true
	}
	return pattern == relSlash
}

func createSafeSymlinkDirs(repoRoot, wtPath string, dirs []string) string {
	realRepoRoot := normalizeRealPath(repoRoot)
	var logs []string
	for _, raw := range dirs {
		rel := filepath.ToSlash(filepath.Clean(strings.TrimSpace(raw)))
		if rel == "" || rel == "." || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "..") {
			continue
		}
		src := filepath.Join(repoRoot, filepath.FromSlash(rel))
		info, err := os.Stat(src)
		if err != nil || !info.IsDir() {
			continue
		}
		if !isSubpath(realRepoRoot, normalizeRealPath(src)) {
			logs = append(logs, fmt.Sprintf("[symlink_dirs] skipped escaping dir: %s", rel))
			continue
		}
		dst := filepath.Join(wtPath, filepath.FromSlash(rel))
		if _, err := os.Lstat(dst); err == nil {
			continue // don't clobber existing
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			continue
		}
		if err := os.Symlink(src, dst); err != nil {
			logs = append(logs, fmt.Sprintf("[symlink_dirs] failed %s: %v", rel, err))
		} else {
			logs = append(logs, fmt.Sprintf("[symlink_dirs] linked %s", rel))
		}
	}
	return strings.Join(logs, "\n")
}

func copyFilePreserveMode(src, dst string, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode.Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func isSubpath(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func worktreeHookEnv(rec *store.WorktreeRecord, wtPath, repoRoot, branch string) []string {
	wtID := ""
	wtName := ""
	baseRef := ""
	if rec != nil {
		wtID = rec.ID
		wtName = rec.Name
		baseRef = rec.BaseRef
		if branch == "" {
			branch = rec.BranchName
		}
	}
	env := append([]string(nil), os.Environ()...)
	env = append(env,
		"NEX_ROOT_WORKTREE_PATH="+repoRoot,
		"ROOT_WORKTREE_PATH="+repoRoot,
		"NEX_WORKTREE_PATH="+wtPath,
		"NEX_WORKTREE_ID="+wtID,
		"NEX_WORKTREE_NAME="+wtName,
		"NEX_WORKTREE_BRANCH="+branch,
		"NEX_WORKTREE_BASE_REF="+baseRef,
	)
	return env
}

func shellCommand(ctx context.Context, script string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		return exec.CommandContext(ctx, "cmd", "/C", script)
	}
	return exec.CommandContext(ctx, "sh", "-c", script)
}

// runSetupHooks executes project setup commands sequentially with streaming log events.
func (m *Manager) runSetupHooks(parentCtx context.Context, wtID string, hookCfg projectHooksConfig) {
	rec, ok := m.getRecord(wtID)
	if !ok {
		return
	}
	cmds := resolveSetupCommands(hookCfg)
	if len(cmds) == 0 {
		return
	}

	cfg := m.Config()
	timeout := time.Duration(cfg.SetupTimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 180 * time.Second
	}
	ctx, cancel := context.WithTimeout(parentCtx, timeout)
	defer cancel()

	var logMu sync.Mutex
	logBuf := rec.SetupLog
	appendChunk := func(chunk string) {
		logMu.Lock()
		if logBuf != "" && !strings.HasSuffix(logBuf, "\n") {
			logBuf += "\n"
		}
		logBuf += chunk
		if len(logBuf) > maxStoredSetupLog {
			logBuf = logBuf[len(logBuf)-maxStoredSetupLog:]
		}
		logMu.Unlock()
		m.emit(protocol.WorktreeEventPayload{
			Kind:       "setup_log",
			WorktreeID: wtID,
			Chunk:      chunk,
			SetupState: "running",
		})
	}

	env := worktreeHookEnv(rec, rec.WorktreePath, rec.RepoRootPath, rec.BranchName)
	failed := false
	for _, script := range cmds {
		appendChunk("$ " + script + "\n")
		cmd := shellCommand(ctx, script)
		cmd.Dir = rec.WorktreePath
		cmd.Env = env

		pr, pw := io.Pipe()
		cmd.Stdout = pw
		cmd.Stderr = pw

		if err := cmd.Start(); err != nil {
			_ = pw.Close()
			_ = pr.Close()
			appendChunk(fmt.Sprintf("[error] start failed: %v\n", err))
			failed = true
			break
		}

		doneRead := make(chan struct{})
		go func() {
			defer close(doneRead)
			scanner := bufio.NewScanner(pr)
			scanner.Buffer(make([]byte, 0, 64*1024), 512*1024)
			for scanner.Scan() {
				appendChunk(scanner.Text() + "\n")
			}
		}()

		waitErr := cmd.Wait()
		_ = pw.Close()
		<-doneRead
		_ = pr.Close()

		if waitErr != nil {
			appendChunk(fmt.Sprintf("[error] command exited with error: %v\n", waitErr))
			failed = true
			break
		}
	}

	if latest, exists := m.getRecord(wtID); exists {
		rec = latest
	}
	logMu.Lock()
	rec.SetupLog = strings.TrimSpace(logBuf)
	logMu.Unlock()
	if failed {
		rec.SetupStatus = "failed"
		rec.Status = "setup_failed"
	} else {
		rec.SetupStatus = "ok"
		if rec.Status == "creating" || rec.Status == "setup_failed" {
			rec.Status = "ready"
		}
	}
	rec.UpdatedAt = time.Now().UnixMilli()
	m.storeRecord(*rec)
	m.emit(protocol.WorktreeEventPayload{
		Kind:       "updated",
		WorktreeID: wtID,
		Worktree:   rec,
		SetupState: rec.SetupStatus,
	})
}

// RetrySetup re-runs `.worktreeinclude` copy and project setup hooks for an existing worktree.
func (m *Manager) RetrySetup(ctx context.Context, wtID, wtPath, repoRoot string) (*store.WorktreeRecord, error) {
	rec, err := m.resolveWorktree(wtID, wtPath, repoRoot)
	if err != nil {
		return nil, err
	}
	cfg := m.Config()
	rec.SetupLog = ""
	if cfg.CopyIgnoredFiles {
		_, copyLog := copyIncludedIgnoredFiles(rec.RepoRootPath, rec.WorktreePath, cfg.GlobalIncludePatterns)
		if copyLog != "" {
			rec.SetupLog = copyLog
		}
	}
	hookCfg := loadProjectWorktreeHooks(rec.RepoRootPath)
	if len(hookCfg.SymlinkDirs) > 0 {
		if symLog := createSafeSymlinkDirs(rec.RepoRootPath, rec.WorktreePath, hookCfg.SymlinkDirs); symLog != "" {
			rec.SetupLog = appendLog(rec.SetupLog, symLog)
		}
	}
	cmds := resolveSetupCommands(hookCfg)
	if len(cmds) == 0 {
		rec.SetupStatus = "ok"
		if rec.Status == "setup_failed" {
			rec.Status = "ready"
		}
		rec.UpdatedAt = time.Now().UnixMilli()
		m.storeRecord(*rec)
		m.emit(protocol.WorktreeEventPayload{Kind: "updated", WorktreeID: rec.ID, Worktree: rec, SetupState: "ok"})
		return rec, nil
	}
	rec.SetupStatus = "running"
	rec.UpdatedAt = time.Now().UnixMilli()
	m.storeRecord(*rec)
	m.emit(protocol.WorktreeEventPayload{Kind: "updated", WorktreeID: rec.ID, Worktree: rec, SetupState: "running"})
	m.runSetupHooks(ctx, rec.ID, hookCfg)
	if updated, ok := m.getRecord(rec.ID); ok {
		return updated, nil
	}
	return rec, nil
}

func (m *Manager) runTeardownHooks(parentCtx context.Context, rec *store.WorktreeRecord, wtPath, repoRoot, branch string, hookCfg projectHooksConfig) {
	if len(hookCfg.Teardown) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(parentCtx, teardownTimeoutSec*time.Second)
	defer cancel()
	env := worktreeHookEnv(rec, wtPath, repoRoot, branch)
	for _, script := range hookCfg.Teardown {
		s := strings.TrimSpace(script)
		if s == "" {
			continue
		}
		cmd := shellCommand(ctx, s)
		if info, err := os.Stat(wtPath); err == nil && info.IsDir() {
			cmd.Dir = wtPath
		} else {
			cmd.Dir = repoRoot
		}
		cmd.Env = env
		_ = cmd.Run()
	}
}

// StartGC starts the periodic background safe garbage collector on the Runner.
func (m *Manager) StartGC(parentCtx context.Context) {
	m.mu.Lock()
	if m.gcCancel != nil {
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parentCtx)
	m.gcCancel = cancel
	m.mu.Unlock()

	go func() {
		for {
			cfg := m.Config()
			interval := time.Duration(cfg.GCIntervalHours) * time.Hour
			if interval < time.Minute {
				interval = 6 * time.Hour
			}
			timer := time.NewTimer(interval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
				if m.Config().AutoGCEnabled {
					_, _ = m.RunGC(ctx, nil)
				}
			}
		}
	}()
}

// RunGC performs one safe GC pass respecting keep_policy="pinned", active sessions/PTYs,
// dirty/unmerged safety, idle threshold, and GCMaxCountPerRunner.
func (m *Manager) RunGC(ctx context.Context, known []store.WorktreeRecord) (*PruneResult, error) {
	cfg := m.Config()
	res := &PruneResult{
		RemovedIDs:   []string{},
		RemovedPaths: []string{},
	}
	reconciled, err := m.ReconcileList(ctx, "", known, false)
	if err != nil {
		return res, err
	}

	now := time.Now().UnixMilli()
	idleCutoff := now - int64(cfg.GCIdleHours)*int64(time.Hour/time.Millisecond)

	m.mu.RLock()
	activeCheck := m.activeCheck
	m.mu.RUnlock()

	var remainingClean []store.WorktreeRecord
	managedCount := 0

	for _, wt := range reconciled {
		if wt.Origin == "external" {
			continue
		}
		managedCount++
		if wt.KeepPolicy == "pinned" {
			res.Skipped = append(res.Skipped, wt.ID+":pinned")
			continue
		}
		if activeCheck != nil && activeCheck(wt.ID, wt.WorktreePath) {
			res.Skipped = append(res.Skipped, wt.ID+":active")
			continue
		}

		isOrphan := wt.Status == "orphaned"
		isMergedClean := (wt.Status == "merged" || wt.PRState == "merged") && wt.ChangedFiles == 0
		isClean := wt.ChangedFiles == 0 && wt.AheadCount == 0

		if isOrphan || isMergedClean || (isClean && wt.LastUsedAt < idleCutoff) {
			if err := m.Remove(ctx, RemoveOptions{
				WorktreeID:   wt.ID,
				WorktreePath: wt.WorktreePath,
				RepoRootPath: wt.RepoRootPath,
				BranchName:   wt.BranchName,
				DeleteBranch: true,
				Force:        isOrphan,
			}); err == nil {
				res.RemovedIDs = append(res.RemovedIDs, wt.ID)
				res.RemovedPaths = append(res.RemovedPaths, wt.WorktreePath)
				managedCount--
			}
			continue
		}
		if isClean {
			remainingClean = append(remainingClean, wt)
		}
	}

	// Enforce GCMaxCountPerRunner by evicting oldest clean unpinned worktrees only.
	if cfg.GCMaxCountPerRunner > 0 && managedCount > cfg.GCMaxCountPerRunner && len(remainingClean) > 0 {
		sort.Slice(remainingClean, func(i, j int) bool {
			return remainingClean[i].LastUsedAt < remainingClean[j].LastUsedAt
		})
		excess := managedCount - cfg.GCMaxCountPerRunner
		for i := 0; i < len(remainingClean) && i < excess; i++ {
			wt := remainingClean[i]
			if err := m.Remove(ctx, RemoveOptions{
				WorktreeID:   wt.ID,
				WorktreePath: wt.WorktreePath,
				RepoRootPath: wt.RepoRootPath,
				BranchName:   wt.BranchName,
				DeleteBranch: true,
			}); err == nil {
				res.RemovedIDs = append(res.RemovedIDs, wt.ID)
				res.RemovedPaths = append(res.RemovedPaths, wt.WorktreePath)
			}
		}
	}
	return res, nil
}
