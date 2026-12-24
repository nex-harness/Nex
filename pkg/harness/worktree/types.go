package worktree

import (
	"encoding/json"

	"github.com/nex-harness/nex/pkg/harness/workspace"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

// Config controls Runner-side Git Worktree behavior.
type Config struct {
	Enabled                bool
	BaseDir                string // default: <runner_data_dir>/worktrees
	DefaultBaseRefMode     string // "remote_head" | "local_head"
	DefaultBranchMode      string // "branch" | "detached"
	BranchPrefix           string // default: "nex/"
	CopyIgnoredFiles       bool
	GlobalIncludePatterns  []string
	RunSetupHooks          bool
	SetupTimeoutSec        int
	AutoCleanupCleanOnExit bool
	AutoGCEnabled          bool
	GCMaxCountPerRunner    int
	GCIdleHours            int
	GCIntervalHours        int
}

// DefaultConfig returns the spec-aligned defaults (branch + remote_head).
func DefaultConfig(dataDir string) Config {
	return Config{
		Enabled:                true,
		BaseDir:                defaultBaseDir(dataDir),
		DefaultBaseRefMode:     "remote_head",
		DefaultBranchMode:      "branch",
		BranchPrefix:           "nex/",
		CopyIgnoredFiles:       true,
		RunSetupHooks:          true,
		SetupTimeoutSec:        180,
		AutoCleanupCleanOnExit: true,
		AutoGCEnabled:          true,
		GCMaxCountPerRunner:    25,
		GCIdleHours:            168,
		GCIntervalHours:        6,
	}
}

// ConfigFromSync converts a Server-pushed WorktreeConfigSync into Runner Config.
func ConfigFromSync(dataDir string, s protocol.WorktreeConfigSync) Config {
	cfg := DefaultConfig(dataDir)
	cfg.Enabled = s.Enabled
	if s.BaseDir != "" {
		cfg.BaseDir = s.BaseDir
	}
	if s.DefaultBaseRefMode == "local_head" || s.DefaultBaseRefMode == "remote_head" {
		cfg.DefaultBaseRefMode = s.DefaultBaseRefMode
	}
	if s.DefaultBranchMode == "branch" || s.DefaultBranchMode == "detached" {
		cfg.DefaultBranchMode = s.DefaultBranchMode
	}
	if s.BranchPrefix != "" {
		cfg.BranchPrefix = s.BranchPrefix
	}
	cfg.CopyIgnoredFiles = s.CopyIgnoredFiles
	cfg.GlobalIncludePatterns = append([]string(nil), s.GlobalIncludePatterns...)
	cfg.RunSetupHooks = s.RunSetupHooks
	if s.SetupTimeoutSec > 0 {
		cfg.SetupTimeoutSec = s.SetupTimeoutSec
	}
	cfg.AutoCleanupCleanOnExit = s.AutoCleanupCleanOnExit
	cfg.AutoGCEnabled = s.AutoGCEnabled
	if s.GCMaxCountPerRunner > 0 {
		cfg.GCMaxCountPerRunner = s.GCMaxCountPerRunner
	}
	if s.GCIdleHours > 0 {
		cfg.GCIdleHours = s.GCIdleHours
	}
	if s.GCIntervalHours > 0 {
		cfg.GCIntervalHours = s.GCIntervalHours
	}
	return cfg
}

// ConfigFromPrefs builds Config from stored UserPreferences.
func ConfigFromPrefs(dataDir string, prefs store.UserPreferences) Config {
	return ConfigFromSync(dataDir, protocol.WorktreeConfigSync{
		Enabled:                prefs.WorktreeEnabled,
		BaseDir:                prefs.WorktreeBaseDir,
		DefaultBaseRefMode:     prefs.WorktreeDefaultBaseRefMode,
		DefaultBranchMode:      prefs.WorktreeDefaultBranchMode,
		BranchPrefix:           prefs.WorktreeBranchPrefix,
		CopyIgnoredFiles:       prefs.WorktreeCopyIgnoredFiles,
		GlobalIncludePatterns:  prefs.WorktreeGlobalIncludes,
		RunSetupHooks:          prefs.WorktreeRunSetupHooks,
		SetupTimeoutSec:        prefs.WorktreeSetupTimeoutSec,
		AutoCleanupCleanOnExit: prefs.WorktreeAutoCleanupOnExit,
		AutoGCEnabled:          prefs.WorktreeAutoGCEnabled,
		GCMaxCountPerRunner:    prefs.WorktreeGCMaxCountPerRunner,
		GCIdleHours:            prefs.WorktreeGCIdleHours,
		GCIntervalHours:        prefs.WorktreeGCIntervalHours,
	})
}

// CreateOptions configures worktree creation.
type CreateOptions struct {
	RepoPath           string `json:"repo_path"`
	Name               string `json:"name,omitempty"`
	BaseRef            string `json:"base_ref,omitempty"`
	BaseRefMode        string `json:"base_ref_mode,omitempty"` // optional override: "remote_head" | "local_head"
	BranchMode         string `json:"branch_mode,omitempty"`   // "branch" | "detached"
	CheckoutBranch     string `json:"checkout_branch,omitempty"`
	CarryDirty         bool   `json:"carry_dirty,omitempty"`
	SourceDir          string `json:"source_dir,omitempty"` // defaults to RepoPath when CarryDirty is true
	Origin             string `json:"origin,omitempty"`     // "user" | "agent" | "subagent"
	CreatedBySessionID string `json:"created_by_session_id,omitempty"`
	WaitForSetup       bool   `json:"wait_for_setup,omitempty"` // wait for setup hook before returning
}

// RemoveOptions configures worktree deletion.
type RemoveOptions struct {
	WorktreeID   string `json:"worktree_id,omitempty"`
	WorktreePath string `json:"worktree_path,omitempty"`
	RepoRootPath string `json:"repo_root_path,omitempty"`
	BranchName   string `json:"branch_name,omitempty"`
	DeleteBranch bool   `json:"delete_branch,omitempty"`
	Force        bool   `json:"force,omitempty"`
}

// Request is the JSON payload for `worktree.req` RPCs dispatched from Server to Runner.
type Request struct {
	Action             string          `json:"action"` // "create" | "list" | "status" | "refs" | "retry_setup" | "materialize_branch" | "diff_base" | "apply" | "handoff" | "sync_base" | "merge" | "push" | "create_pr" | "pr_status" | "remove" | "prune"
	WorktreeID         string          `json:"worktree_id,omitempty"`
	RepoPath           string          `json:"repo_path,omitempty"`
	WorktreePath       string          `json:"worktree_path,omitempty"`
	Name               string          `json:"name,omitempty"`
	BaseRef            string          `json:"base_ref,omitempty"`
	BaseCommit         string          `json:"base_commit,omitempty"`
	BaseRefMode        string          `json:"base_ref_mode,omitempty"`
	BranchMode         string          `json:"branch_mode,omitempty"`
	BranchName         string          `json:"branch_name,omitempty"`
	CheckoutBranch     string          `json:"checkout_branch,omitempty"`
	CarryDirty         bool            `json:"carry_dirty,omitempty"`
	CleanSourceDirty   bool            `json:"clean_source_dirty,omitempty"`
	SourceDir          string          `json:"source_dir,omitempty"`
	Origin             string          `json:"origin,omitempty"`
	CreatedBySessionID string          `json:"created_by_session_id,omitempty"`
	WaitForSetup       bool            `json:"wait_for_setup,omitempty"`
	IncludeExternal    bool            `json:"include_external,omitempty"`
	KnownWorktrees     []store.WorktreeRecord `json:"known_worktrees,omitempty"`
	// Diff / Apply / Sync / Merge / Push / PR / Remove / Prune
	Mode          string `json:"mode,omitempty"`          // diff_base: "working" | "branch_vs_base" | "commits_only"
	RelPath       string `json:"rel_path,omitempty"`      // single-file diff unfold
	Scope         string `json:"scope,omitempty"`         // apply: "all" | "committed" | "working"; prune: "orphaned" | "merged" | "clean_stale"
	Direction     string `json:"direction,omitempty"`     // handoff: "to_local" | "to_worktree"
	Strategy      string `json:"strategy,omitempty"`      // sync_base: "rebase" | "merge"; merge: "squash" | "merge" | "ff"
	TargetBranch  string `json:"target_branch,omitempty"` // merge target branch
	CommitMessage string `json:"commit_message,omitempty"`
	AutoCommit    bool   `json:"auto_commit,omitempty"`
	Fetch         bool   `json:"fetch,omitempty"`
	Remote        string `json:"remote,omitempty"`
	SetUpstream   bool   `json:"set_upstream,omitempty"`
	ForceWithLease bool  `json:"force_with_lease,omitempty"`
	Title         string `json:"title,omitempty"`
	Body          string `json:"body,omitempty"`
	Draft         bool   `json:"draft,omitempty"`
	RemoveAfter   bool   `json:"remove_after,omitempty"`
	DeleteBranch  bool   `json:"delete_branch,omitempty"`
	Force         bool   `json:"force,omitempty"`
	RawExtra      json.RawMessage `json:"extra,omitempty"`
}

// RepoRefsInfo describes available base refs for creating a worktree in a Git repository.
type RepoRefsInfo struct {
	IsGitRepo        bool     `json:"is_git_repo"`
	RepoRootPath     string   `json:"repo_root_path,omitempty"`
	ProjectKey       string   `json:"project_key,omitempty"`
	CurrentBranch    string   `json:"current_branch,omitempty"`
	DefaultRemoteRef string   `json:"default_remote_ref,omitempty"`
	RecommendedBase  string   `json:"recommended_base,omitempty"`
	LocalBranches    []string `json:"local_branches,omitempty"`
	RemoteBranches   []string `json:"remote_branches,omitempty"`
}

// DiffBaseResult extends workspace.GitSummary with base comparison metadata.
type DiffBaseResult struct {
	Mode        string               `json:"mode"` // "working" | "branch_vs_base" | "commits_only"
	BaseRef     string               `json:"base_ref,omitempty"`
	BaseCommit  string               `json:"base_commit,omitempty"`
	AheadCount  int                  `json:"ahead_count"`
	BehindCount int                  `json:"behind_count"`
	Summary     *workspace.GitSummary `json:"summary"`
}

// ApplyResult reports the outcome of applying worktree changes to the main repository.
type ApplyResult struct {
	OK           bool     `json:"ok"`
	AppliedFiles int      `json:"applied_files"`
	Conflicts    []string `json:"conflicts,omitempty"`
	Removed      bool     `json:"removed,omitempty"`
	Message      string   `json:"message,omitempty"`
}

// SyncBaseResult reports the outcome of rebasing or merging base_ref into a worktree.
type SyncBaseResult struct {
	OK        bool                  `json:"ok"`
	Strategy  string                `json:"strategy"`
	Conflicts []string              `json:"conflicts,omitempty"`
	Output    string                `json:"output,omitempty"`
	Worktree  *store.WorktreeRecord `json:"worktree,omitempty"`
}

// MergeResult reports the outcome of merging a worktree branch back to its target branch.
type MergeResult struct {
	OK           bool                  `json:"ok"`
	Strategy     string                `json:"strategy"`
	TargetBranch string                `json:"target_branch"`
	MergeCommit  string                `json:"merge_commit,omitempty"`
	Conflicts    []string              `json:"conflicts,omitempty"`
	Removed      bool                  `json:"removed,omitempty"`
	Output       string                `json:"output,omitempty"`
	Worktree     *store.WorktreeRecord `json:"worktree,omitempty"`
}

// PushResult reports the outcome of pushing a worktree branch.
type PushResult struct {
	OK         bool                  `json:"ok"`
	Remote     string                `json:"remote"`
	BranchName string                `json:"branch_name"`
	Output     string                `json:"output,omitempty"`
	CompareURL string                `json:"compare_url,omitempty"`
	Worktree   *store.WorktreeRecord `json:"worktree,omitempty"`
}

// PRResult reports Pull Request creation or status refresh.
type PRResult struct {
	OK         bool                  `json:"ok"`
	Provider   string                `json:"provider,omitempty"` // "gh" | "glab" | "link_only"
	PRURL      string                `json:"pr_url,omitempty"`
	PRNumber   int                   `json:"pr_number,omitempty"`
	PRState    string                `json:"pr_state,omitempty"`
	CIStatus   string                `json:"ci_status,omitempty"`
	CompareURL string                `json:"compare_url,omitempty"`
	Message    string                `json:"message,omitempty"`
	Worktree   *store.WorktreeRecord `json:"worktree,omitempty"`
}

// HandoffResult reports bidirectional Local <-> Worktree handoff.
type HandoffResult struct {
	OK               bool                  `json:"ok"`
	Direction        string                `json:"direction"`
	WorkspacePath    string                `json:"workspace_path"`
	ProjectPath      string                `json:"project_path"`
	WorktreeID       string                `json:"worktree_id,omitempty"`
	Worktree         *store.WorktreeRecord `json:"worktree,omitempty"`
	Conflicts        []string              `json:"conflicts,omitempty"`
	Message          string                `json:"message,omitempty"`
	SessionPreserved bool                  `json:"session_preserved,omitempty"`
}

// PruneResult summarizes removed worktrees during prune/GC.
type PruneResult struct {
	RemovedIDs   []string `json:"removed_ids"`
	RemovedPaths []string `json:"removed_paths"`
	Skipped      []string `json:"skipped,omitempty"`
}

// EventFunc emits worktree lifecycle or setup log events to the Runner / Server.
type EventFunc func(ev protocol.WorktreeEventPayload)

// ActiveSessionCheckFunc returns true if the given worktree ID or path has active running sessions or PTYs.
type ActiveSessionCheckFunc func(worktreeID, worktreePath string) bool

// BeforeRemoveFunc is invoked right before deleting a worktree directory (e.g. to close PTYs rooted there).
type BeforeRemoveFunc func(worktreePath string)
