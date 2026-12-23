package worktree

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/harness/workspace"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

// DirtyWorktreeError is returned when removing a worktree that has uncommitted edits or unmerged commits without force.
type DirtyWorktreeError struct {
	WorktreeID   string
	DirtyFiles   int
	UnmergedCnt  int
	BranchName   string
}

func (e *DirtyWorktreeError) Error() string {
	return fmt.Sprintf("worktree %s has %d uncommitted file(s) and %d unmerged commit(s); pass force=true to delete anyway", e.WorktreeID, e.DirtyFiles, e.UnmergedCnt)
}

// Manager coordinates Runner-local Git worktrees, bootstrap hooks, landing operations, and safe GC.
type Manager struct {
	runnerID string
	dataDir  string
	wsSvc    *workspace.Service
	onEvent  EventFunc

	mu             sync.RWMutex
	cfg            Config
	records        map[string]*store.WorktreeRecord
	activeCheck    ActiveSessionCheckFunc
	onBeforeRemove BeforeRemoveFunc
	gcCancel       context.CancelFunc
}

// NewManager creates a new Runner-side Worktree Manager.
func NewManager(runnerID, dataDir string, wsSvc *workspace.Service, onEvent EventFunc) *Manager {
	if wsSvc == nil {
		wsSvc = workspace.NewService()
	}
	return &Manager{
		runnerID: runnerID,
		dataDir:  dataDir,
		wsSvc:    wsSvc,
		onEvent:  onEvent,
		cfg:      DefaultConfig(dataDir),
		records:  make(map[string]*store.WorktreeRecord),
	}
}

// SetActiveSessionCheck registers a callback used by GC to skip worktrees with running sessions/PTYs.
func (m *Manager) SetActiveSessionCheck(fn ActiveSessionCheckFunc) {
	m.mu.Lock()
	m.activeCheck = fn
	m.mu.Unlock()
}

// SetBeforeRemoveHook registers a callback executed right before deleting a worktree directory (e.g., to close PTYs).
func (m *Manager) SetBeforeRemoveHook(fn BeforeRemoveFunc) {
	m.mu.Lock()
	m.onBeforeRemove = fn
	m.mu.Unlock()
}

// UpdateConfig replaces the live Worktree Config (called on ConfigSnapshot sync).
func (m *Manager) UpdateConfig(cfg Config) {
	if strings.TrimSpace(cfg.BaseDir) == "" {
		cfg.BaseDir = defaultBaseDir(m.dataDir)
	}
	if cfg.DefaultBaseRefMode != "local_head" && cfg.DefaultBaseRefMode != "remote_head" {
		cfg.DefaultBaseRefMode = "remote_head"
	}
	if cfg.DefaultBranchMode != "branch" && cfg.DefaultBranchMode != "detached" {
		cfg.DefaultBranchMode = "branch"
	}
	if strings.TrimSpace(cfg.BranchPrefix) == "" {
		cfg.BranchPrefix = "nex/"
	}
	if cfg.SetupTimeoutSec <= 0 {
		cfg.SetupTimeoutSec = 180
	}
	if cfg.GCMaxCountPerRunner <= 0 {
		cfg.GCMaxCountPerRunner = 25
	}
	if cfg.GCIdleHours <= 0 {
		cfg.GCIdleHours = 168
	}
	if cfg.GCIntervalHours <= 0 {
		cfg.GCIntervalHours = 6
	}
	m.mu.Lock()
	m.cfg = cfg
	m.mu.Unlock()
}

// Config returns a copy of the current Worktree configuration.
func (m *Manager) Config() Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c := m.cfg
	c.GlobalIncludePatterns = append([]string(nil), c.GlobalIncludePatterns...)
	return c
}

// Close stops background GC goroutines.
func (m *Manager) Close() {
	m.mu.Lock()
	cancel := m.gcCancel
	m.gcCancel = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (m *Manager) emit(ev protocol.WorktreeEventPayload) {
	if m.onEvent == nil {
		return
	}
	if ev.RunnerID == "" {
		ev.RunnerID = m.runnerID
	}
	m.onEvent(ev)
}

func (m *Manager) storeRecord(rec store.WorktreeRecord) {
	cp := rec
	m.mu.Lock()
	m.records[rec.ID] = &cp
	m.mu.Unlock()
}

func (m *Manager) getRecord(id string) (*store.WorktreeRecord, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, ok := m.records[id]
	if !ok || r == nil {
		return nil, false
	}
	cp := *r
	return &cp, true
}

func (m *Manager) findRecordByPath(wtPath string) (*store.WorktreeRecord, bool) {
	clean := filepath.Clean(wtPath)
	if real, err := filepath.EvalSymlinks(clean); err == nil {
		clean = real
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, r := range m.records {
		if r == nil {
			continue
		}
		rp := filepath.Clean(r.WorktreePath)
		if real, err := filepath.EvalSymlinks(rp); err == nil {
			rp = real
		}
		if rp == clean {
			cp := *r
			return &cp, true
		}
	}
	return nil, false
}

// Create provisions a new isolated Git worktree in external unified storage, copies ignored files,
// and triggers any project setup hooks.
func (m *Manager) Create(ctx context.Context, opts CreateOptions) (*store.WorktreeRecord, error) {
	cfg := m.Config()
	if !cfg.Enabled {
		return nil, errors.New("worktree management is disabled in settings")
	}

	repoRoot, err := ResolveRepoRoot(ctx, opts.RepoPath)
	if err != nil {
		return nil, err
	}

	baseRefMode := strings.TrimSpace(opts.BaseRefMode)
	if baseRefMode == "" {
		if opts.Origin == "subagent" || opts.Origin == "agent" {
			baseRefMode = "local_head"
		} else {
			baseRefMode = cfg.DefaultBaseRefMode
		}
	}

	baseRef, baseCommit, err := ResolveBaseRef(ctx, repoRoot, opts.BaseRef, baseRefMode)
	if err != nil {
		return nil, err
	}

	wtID := "wt_" + uuid.NewString()[:8]
	slug := SanitizeSlug(opts.Name, wtID)
	wtPath := ExternalWorktreePath(cfg.BaseDir, repoRoot, wtID)
	if err := os.MkdirAll(filepath.Dir(wtPath), 0o755); err != nil {
		return nil, fmt.Errorf("create worktree parent dir: %w", err)
	}

	branchMode := strings.TrimSpace(opts.BranchMode)
	if branchMode == "" {
		branchMode = cfg.DefaultBranchMode
	}
	if branchMode != "branch" && branchMode != "detached" {
		branchMode = "branch"
	}

	var branchName string
	var addArgs []string
	if checkoutBr := strings.TrimSpace(opts.CheckoutBranch); checkoutBr != "" {
		branchMode = "branch"
		branchName = checkoutBr
		addArgs = []string{"worktree", "add", wtPath, checkoutBr}
	} else if branchMode == "detached" {
		addArgs = []string{"worktree", "add", "--detach", wtPath, baseCommit}
	} else {
		prefix := cfg.BranchPrefix
		cand := prefix + slug
		if strings.HasPrefix(slug, prefix) {
			cand = slug
		}
		if branchExists(ctx, repoRoot, cand) {
			cand = fmt.Sprintf("%s-%s", cand, wtID[len(wtID)-4:])
		}
		branchName = cand
		addArgs = []string{"worktree", "add", "-b", branchName, wtPath, baseCommit}
	}

	if _, err := runGit(ctx, repoRoot, addArgs...); err != nil {
		return nil, fmt.Errorf("git worktree add failed: %w", err)
	}
	if realPath, rErr := filepath.EvalSymlinks(wtPath); rErr == nil {
		wtPath = realPath
	}

	origin := strings.TrimSpace(opts.Origin)
	if origin == "" {
		origin = "user"
	}
	now := time.Now().UnixMilli()
	rec := store.WorktreeRecord{
		ID:                 wtID,
		RunnerID:           m.runnerID,
		ProjectKey:         store.ResolveProjectKey(repoRoot),
		RepoRootPath:       repoRoot,
		WorktreePath:       wtPath,
		Name:               slug,
		BranchMode:         branchMode,
		BranchName:         branchName,
		BaseRef:            baseRef,
		BaseCommit:         baseCommit,
		Origin:             origin,
		Status:             "ready",
		KeepPolicy:         "auto",
		SetupStatus:        "none",
		CreatedBySessionID: opts.CreatedBySessionID,
		CreatedAt:          now,
		UpdatedAt:          now,
		LastUsedAt:         now,
	}

	// Copy .worktreeinclude + global ignored files synchronously (fast file copy).
	if cfg.CopyIgnoredFiles {
		copied, copyLog := copyIncludedIgnoredFiles(repoRoot, wtPath, cfg.GlobalIncludePatterns)
		if copyLog != "" {
			rec.SetupLog = copyLog
		}
		_ = copied
	}

	// Optional: carry uncommitted changes from source checkout (e.g. Local -> Worktree handoff).
	if opts.CarryDirty {
		srcDir := strings.TrimSpace(opts.SourceDir)
		if srcDir == "" {
			srcDir = repoRoot
		}
		if err := carryDirtyChanges(ctx, srcDir, wtPath); err != nil {
			// Clean up newly created worktree if carrying dirty edits failed cleanly? Better: keep & surface warning in setup log.
			rec.SetupLog = appendLog(rec.SetupLog, fmt.Sprintf("[carry_dirty warning] %v", err))
		}
	}

	// Check if project has setup hooks to run.
	hookCfg := loadProjectWorktreeHooks(repoRoot)
	hasSetup := cfg.RunSetupHooks && len(resolveSetupCommands(hookCfg)) > 0
	if len(hookCfg.SymlinkDirs) > 0 {
		if symLog := createSafeSymlinkDirs(repoRoot, wtPath, hookCfg.SymlinkDirs); symLog != "" {
			rec.SetupLog = appendLog(rec.SetupLog, symLog)
		}
	}
	if hasSetup {
		rec.SetupStatus = "running"
	}

	stats := collectWorktreeStats(ctx, wtPath, rec.BaseRef, rec.BaseCommit)
	rec.ChangedFiles = stats.ChangedFiles
	rec.Additions = stats.Additions
	rec.Deletions = stats.Deletions
	rec.AheadCount = stats.AheadCount
	rec.BehindCount = stats.BehindCount

	m.storeRecord(rec)
	m.emit(protocol.WorktreeEventPayload{
		Kind:       "created",
		WorktreeID: rec.ID,
		Worktree:   &rec,
	})

	if hasSetup {
		if opts.WaitForSetup {
			m.runSetupHooks(ctx, rec.ID, hookCfg)
			if updated, ok := m.getRecord(rec.ID); ok {
				rec = *updated
			}
		} else {
			go m.runSetupHooks(context.Background(), rec.ID, hookCfg)
		}
	}

	return &rec, nil
}

// ReconcileList reconciles known WorktreeRecords against live `git worktree list --porcelain`
// on disk, refreshes Git stats, marks missing directories as `orphaned`, and optionally adds external worktrees.
func (m *Manager) ReconcileList(ctx context.Context, repoPath string, known []store.WorktreeRecord, includeExternal bool) ([]store.WorktreeRecord, error) {
	// Seed/refresh in-memory map with known records from Server.
	byID := make(map[string]store.WorktreeRecord, len(known))
	byPath := make(map[string]string, len(known))
	repos := make(map[string]struct{})

	for _, k := range known {
		if k.Status == "removed" {
			continue
		}
		byID[k.ID] = k
		p := normalizeRealPath(k.WorktreePath)
		byPath[p] = k.ID
		if k.RepoRootPath != "" {
			repos[normalizeRealPath(k.RepoRootPath)] = struct{}{}
		}
		m.storeRecord(k)
	}

	if strings.TrimSpace(repoPath) != "" {
		if root, err := ResolveRepoRoot(ctx, repoPath); err == nil {
			repos[normalizeRealPath(root)] = struct{}{}
		}
	}

	// Merge any Runner-local records not yet in known.
	m.mu.RLock()
	for _, r := range m.records {
		if r == nil || r.Status == "removed" {
			continue
		}
		if _, exists := byID[r.ID]; !exists {
			if strings.TrimSpace(repoPath) == "" || normalizeRealPath(r.RepoRootPath) == normalizeRealPath(repoPath) {
				byID[r.ID] = *r
				byPath[normalizeRealPath(r.WorktreePath)] = r.ID
				if r.RepoRootPath != "" {
					repos[normalizeRealPath(r.RepoRootPath)] = struct{}{}
				}
			}
		}
	}
	m.mu.RUnlock()

	livePaths := make(map[string]gitWorktreePorcelainEntry)
	for repoRoot := range repos {
		entries, err := listGitWorktreesPorcelain(ctx, repoRoot)
		if err != nil {
			continue
		}
		normMain := normalizeRealPath(repoRoot)
		for _, e := range entries {
			np := normalizeRealPath(e.Path)
			if np == normMain || e.Bare {
				continue // skip main checkout
			}
			livePaths[np] = e
			if id, ok := byPath[np]; ok {
				rec := byID[id]
				if e.Detached {
					rec.BranchMode = "detached"
					rec.BranchName = ""
				} else if e.Branch != "" {
					rec.BranchMode = "branch"
					rec.BranchName = e.Branch
				}
				if rec.Status == "orphaned" {
					rec.Status = "ready"
				}
				stats := collectWorktreeStats(ctx, e.Path, rec.BaseRef, rec.BaseCommit)
				rec.ChangedFiles = stats.ChangedFiles
				rec.Additions = stats.Additions
				rec.Deletions = stats.Deletions
				rec.AheadCount = stats.AheadCount
				rec.BehindCount = stats.BehindCount
				byID[id] = rec
				m.storeRecord(rec)
			} else if includeExternal {
				now := time.Now().UnixMilli()
				extID := "wt_ext_" + shortHash(np)
				name := SanitizeSlug(filepath.Base(e.Path), extID)
				brMode := "branch"
				if e.Detached {
					brMode = "detached"
				}
				stats := collectWorktreeStats(ctx, e.Path, "", "")
				extRec := store.WorktreeRecord{
					ID:           extID,
					RunnerID:     m.runnerID,
					ProjectKey:   store.ResolveProjectKey(repoRoot),
					RepoRootPath: repoRoot,
					WorktreePath: e.Path,
					Name:         name,
					BranchMode:   brMode,
					BranchName:   e.Branch,
					Origin:       "external",
					Status:       "ready",
					KeepPolicy:   "pinned", // Never auto-GC external user-created worktrees
					SetupStatus:  "none",
					ChangedFiles: stats.ChangedFiles,
					Additions:    stats.Additions,
					Deletions:    stats.Deletions,
					CreatedAt:    now,
					UpdatedAt:    now,
					LastUsedAt:   now,
				}
				byID[extID] = extRec
			}
		}
	}

	// Mark missing worktrees as orphaned.
	out := make([]store.WorktreeRecord, 0, len(byID))
	for _, rec := range byID {
		np := normalizeRealPath(rec.WorktreePath)
		if _, alive := livePaths[np]; !alive {
			if _, statErr := os.Stat(rec.WorktreePath); statErr != nil {
				rec.Status = "orphaned"
				m.storeRecord(rec)
			}
		}
		out = append(out, rec)
	}
	return out, nil
}

// MaterializeBranch creates and checks out a named branch on a detached-HEAD worktree.
func (m *Manager) MaterializeBranch(ctx context.Context, wtID, wtPath, branchName string) (*store.WorktreeRecord, error) {
	rec, err := m.resolveWorktree(wtID, wtPath, "")
	if err != nil {
		return nil, err
	}
	br := strings.TrimSpace(branchName)
	if br == "" {
		cfg := m.Config()
		br = cfg.BranchPrefix + SanitizeSlug(rec.Name, rec.ID)
	}
	if strings.HasPrefix(br, "-") {
		return nil, errors.New("invalid branch name")
	}
	if branchExists(ctx, rec.RepoRootPath, br) {
		br = fmt.Sprintf("%s-%s", br, uuid.NewString()[:4])
	}
	if _, err := runGit(ctx, rec.WorktreePath, "checkout", "-b", br); err != nil {
		return nil, err
	}
	rec.BranchMode = "branch"
	rec.BranchName = br
	rec.UpdatedAt = time.Now().UnixMilli()
	m.storeRecord(*rec)
	m.emit(protocol.WorktreeEventPayload{Kind: "updated", WorktreeID: rec.ID, Worktree: rec})
	return rec, nil
}

// Remove safely tears down and deletes a worktree directory (and optionally its temporary branch).
func (m *Manager) Remove(ctx context.Context, opts RemoveOptions) error {
	rec, _ := m.resolveWorktree(opts.WorktreeID, opts.WorktreePath, opts.RepoRootPath)
	wtPath := opts.WorktreePath
	repoRoot := opts.RepoRootPath
	branchName := opts.BranchName
	baseRef := ""
	baseCommit := ""
	wtID := opts.WorktreeID
	if rec != nil {
		if wtPath == "" {
			wtPath = rec.WorktreePath
		}
		if repoRoot == "" {
			repoRoot = rec.RepoRootPath
		}
		if branchName == "" {
			branchName = rec.BranchName
		}
		baseRef = rec.BaseRef
		baseCommit = rec.BaseCommit
		if wtID == "" {
			wtID = rec.ID
		}
	}
	if wtPath == "" {
		return errors.New("worktree_path or worktree_id is required")
	}
	if repoRoot == "" {
		if resolved, err := ResolveRepoRoot(ctx, wtPath); err == nil {
			repoRoot = resolved
		}
	}

	// Safety check before destructive removal when directory still exists.
	if !opts.Force {
		if info, err := os.Stat(wtPath); err == nil && info.IsDir() {
			stats := collectWorktreeStats(ctx, wtPath, baseRef, baseCommit)
			// Allow clean removal if status is already merged and no dirty files.
			isMerged := rec != nil && rec.Status == "merged"
			if stats.Dirty || (!isMerged && stats.AheadCount > 0) {
				return &DirtyWorktreeError{
					WorktreeID:  wtID,
					DirtyFiles:  stats.ChangedFiles,
					UnmergedCnt: stats.AheadCount,
					BranchName:  branchName,
				}
			}
		}
	}

	// Run teardown hook (best-effort, bounded timeout) and close PTYs rooted in wtPath.
	if repoRoot != "" {
		hookCfg := loadProjectWorktreeHooks(repoRoot)
		if len(hookCfg.Teardown) > 0 {
			m.runTeardownHooks(ctx, rec, wtPath, repoRoot, branchName, hookCfg)
		}
	}

	m.mu.RLock()
	beforeRemove := m.onBeforeRemove
	m.mu.RUnlock()
	if beforeRemove != nil {
		beforeRemove(wtPath)
	}

	if repoRoot != "" {
		args := []string{"worktree", "remove"}
		if opts.Force {
			args = append(args, "--force")
		}
		args = append(args, wtPath)
		if _, err := runGit(ctx, repoRoot, args...); err != nil {
			// Directory may already be gone or untracked; force fallback if requested or missing.
			if _, statErr := os.Stat(wtPath); os.IsNotExist(statErr) || opts.Force {
				_ = os.RemoveAll(wtPath)
			} else {
				return err
			}
		}
		_, _ = runGit(ctx, repoRoot, "worktree", "prune")

		if opts.DeleteBranch && branchName != "" && !isProtectedBranch(branchName) {
			delFlag := "-d"
			if opts.Force {
				delFlag = "-D"
			}
			_, _ = runGit(ctx, repoRoot, "branch", delFlag, branchName)
		}
	} else {
		_ = os.RemoveAll(wtPath)
	}

	if wtID != "" {
		m.mu.Lock()
		delete(m.records, wtID)
		m.mu.Unlock()
		m.emit(protocol.WorktreeEventPayload{
			Kind:       "removed",
			WorktreeID: wtID,
		})
	}
	return nil
}

// Prune cleans up orphaned, merged, or clean stale worktrees.
func (m *Manager) Prune(ctx context.Context, repoPath, scope string, known []store.WorktreeRecord) (*PruneResult, error) {
	if scope == "" {
		scope = "merged"
	}
	reconciled, err := m.ReconcileList(ctx, repoPath, known, false)
	if err != nil {
		return nil, err
	}
	res := &PruneResult{
		RemovedIDs:   []string{},
		RemovedPaths: []string{},
	}
	cfg := m.Config()
	now := time.Now().UnixMilli()
	idleCutoff := now - int64(cfg.GCIdleHours)*int64(time.Hour/time.Millisecond)

	m.mu.RLock()
	activeCheck := m.activeCheck
	m.mu.RUnlock()

	for _, wt := range reconciled {
		if wt.Origin == "external" || wt.KeepPolicy == "pinned" {
			res.Skipped = append(res.Skipped, wt.ID+":pinned_or_external")
			continue
		}
		if activeCheck != nil && activeCheck(wt.ID, wt.WorktreePath) {
			res.Skipped = append(res.Skipped, wt.ID+":active")
			continue
		}
		shouldRemove := false
		switch scope {
		case "orphaned":
			shouldRemove = wt.Status == "orphaned"
		case "merged":
			shouldRemove = wt.Status == "orphaned" || (wt.Status == "merged" && wt.ChangedFiles == 0) || (wt.PRState == "merged" && wt.ChangedFiles == 0)
		case "clean_stale", "all":
			isClean := wt.ChangedFiles == 0 && wt.AheadCount == 0
			isMergedClean := (wt.Status == "merged" || wt.PRState == "merged") && wt.ChangedFiles == 0
			shouldRemove = wt.Status == "orphaned" || isMergedClean || (isClean && (scope == "all" || wt.LastUsedAt < idleCutoff))
		}
		if !shouldRemove {
			continue
		}
		if err := m.Remove(ctx, RemoveOptions{
			WorktreeID:   wt.ID,
			WorktreePath: wt.WorktreePath,
			RepoRootPath: wt.RepoRootPath,
			BranchName:   wt.BranchName,
			DeleteBranch: true,
			Force:        wt.Status == "orphaned",
		}); err == nil {
			res.RemovedIDs = append(res.RemovedIDs, wt.ID)
			res.RemovedPaths = append(res.RemovedPaths, wt.WorktreePath)
		} else {
			res.Skipped = append(res.Skipped, wt.ID+":"+err.Error())
		}
	}
	return res, nil
}

// HandleRequest dispatches JSON-encoded `worktree.req` payloads received from Nex Server.
func (m *Manager) HandleRequest(ctx context.Context, defaultWorkspace string, raw json.RawMessage) (json.RawMessage, error) {
	var req Request
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, fmt.Errorf("invalid worktree request: %w", err)
	}
	if strings.TrimSpace(req.RepoPath) == "" && strings.TrimSpace(req.WorktreePath) == "" {
		req.RepoPath = defaultWorkspace
	}

	var result any
	var err error

	switch req.Action {
	case "refs":
		cfg := m.Config()
		info, rErr := listRepoRefs(ctx, req.RepoPath, cfg.DefaultBaseRefMode)
		if rErr == nil && info != nil && info.IsGitRepo {
			info.ProjectKey = store.ResolveProjectKey(info.RepoRootPath)
		}
		result, err = info, rErr

	case "create":
		result, err = m.Create(ctx, CreateOptions{
			RepoPath:           req.RepoPath,
			Name:               req.Name,
			BaseRef:            req.BaseRef,
			BaseRefMode:        req.BaseRefMode,
			BranchMode:         req.BranchMode,
			CheckoutBranch:     req.CheckoutBranch,
			CarryDirty:         req.CarryDirty,
			SourceDir:          req.SourceDir,
			Origin:             req.Origin,
			CreatedBySessionID: req.CreatedBySessionID,
			WaitForSetup:       req.WaitForSetup,
		})

	case "list":
		result, err = m.ReconcileList(ctx, req.RepoPath, req.KnownWorktrees, req.IncludeExternal)

	case "status":
		rec, rErr := m.resolveWorktree(req.WorktreeID, req.WorktreePath, req.RepoPath)
		if rErr != nil {
			return nil, rErr
		}
		stats := collectWorktreeStats(ctx, rec.WorktreePath, rec.BaseRef, rec.BaseCommit)
		rec.ChangedFiles = stats.ChangedFiles
		rec.Additions = stats.Additions
		rec.Deletions = stats.Deletions
		rec.AheadCount = stats.AheadCount
		rec.BehindCount = stats.BehindCount
		if stats.Detached {
			rec.BranchMode = "detached"
			rec.BranchName = ""
		} else if stats.BranchName != "" {
			rec.BranchMode = "branch"
			rec.BranchName = stats.BranchName
		}
		m.storeRecord(*rec)
		result = rec

	case "retry_setup":
		result, err = m.RetrySetup(ctx, req.WorktreeID, req.WorktreePath, req.RepoPath)

	case "materialize_branch":
		result, err = m.MaterializeBranch(ctx, req.WorktreeID, req.WorktreePath, req.BranchName)

	case "diff_base":
		result, err = m.DiffBase(ctx, req)

	case "apply":
		result, err = m.ApplyToMain(ctx, req)

	case "handoff":
		result, err = m.Handoff(ctx, req)

	case "sync_base":
		result, err = m.SyncBase(ctx, req)

	case "merge":
		result, err = m.Merge(ctx, req)

	case "push":
		result, err = m.Push(ctx, req)

	case "create_pr":
		result, err = m.CreatePR(ctx, req)

	case "pr_status":
		result, err = m.RefreshPRStatus(ctx, req)

	case "remove":
		err = m.Remove(ctx, RemoveOptions{
			WorktreeID:   req.WorktreeID,
			WorktreePath: req.WorktreePath,
			RepoRootPath: req.RepoPath,
			BranchName:   req.BranchName,
			DeleteBranch: req.DeleteBranch,
			Force:        req.Force,
		})
		if err == nil {
			result = map[string]any{"ok": true, "worktree_id": req.WorktreeID}
		}

	case "prune":
		result, err = m.Prune(ctx, req.RepoPath, req.Scope, req.KnownWorktrees)

	default:
		return nil, fmt.Errorf("unsupported worktree action: %s", req.Action)
	}

	if err != nil {
		return nil, err
	}
	return json.Marshal(result)
}

func (m *Manager) resolveWorktree(wtID, wtPath, repoRoot string) (*store.WorktreeRecord, error) {
	if wtID != "" {
		if rec, ok := m.getRecord(wtID); ok {
			return rec, nil
		}
	}
	if wtPath != "" {
		if rec, ok := m.findRecordByPath(wtPath); ok {
			return rec, nil
		}
		// Synthesize ephemeral record when called with explicit path (e.g. after Runner restart before Reconcile).
		root := repoRoot
		if root == "" {
			if r, err := ResolveRepoRoot(context.Background(), wtPath); err == nil {
				root = r
			}
		}
		if root != "" {
			rec := &store.WorktreeRecord{
				ID:           wtID,
				RunnerID:     m.runnerID,
				ProjectKey:   store.ResolveProjectKey(root),
				RepoRootPath: root,
				WorktreePath: wtPath,
				Name:         SanitizeSlug(filepath.Base(wtPath), wtID),
				Status:       "ready",
			}
			return rec, nil
		}
	}
	return nil, fmt.Errorf("worktree %q not found on runner", wtID)
}

func normalizeRealPath(p string) string {
	clean := filepath.Clean(strings.TrimSpace(p))
	if clean == "" || clean == "." {
		return clean
	}
	if real, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(real)
	}
	return clean
}

func isProtectedBranch(br string) bool {
	switch strings.ToLower(strings.TrimSpace(br)) {
	case "main", "master", "develop", "dev", "release", "production":
		return true
	default:
		return false
	}
}

func shortHash(s string) string {
	sum := filepath.ToSlash(s)
	h := 0
	for i := 0; i < len(sum); i++ {
		h = h*31 + int(sum[i])
	}
	if h < 0 {
		h = -h
	}
	return fmt.Sprintf("%08x", h)
}

func appendLog(prev, line string) string {
	if strings.TrimSpace(line) == "" {
		return prev
	}
	if prev == "" {
		return line
	}
	return prev + "\n" + line
}
