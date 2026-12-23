package subagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/harness/worktree"
)

const (
	DefaultMaxDepth      = 1
	DefaultMaxConcurrent = 6
)

// SpawnRequest models a Subagent invocation (local or cross-runner).
type SpawnRequest struct {
	ParentSessionID  string `json:"parent_session_id"`
	ParentDepth      int    `json:"parent_depth"`
	ParentToolCallID string `json:"parent_tool_call_id,omitempty"`
	TargetRunnerID   string `json:"target_runner_id,omitempty"`
	SyncMode         string `json:"sync_mode,omitempty"`
	PreserveCache    *bool  `json:"preserve_cache,omitempty"`
	TargetWorkDir    string `json:"target_work_dir,omitempty"`
	PermissionMode   string `json:"-"` // Snapshot from the executor, never model arguments.
	AgentType        string `json:"agent_type"`      // "explore" (read-only) | "worker" (read-write) | custom slug
	Model            string `json:"model,omitempty"` // Optional model override ("provider::model" or model_id); empty inherits main session model
	Prompt           string `json:"prompt"`
	Isolation        string `json:"isolation,omitempty"` // "shared" (default) | "worktree"
	RunInBackground  bool   `json:"run_in_background,omitempty"`
	WorkDir          string `json:"work_dir"`
	reports          *reports
}

// RemoteExecutor dispatches subagent discovery, spawn, steering, and cancellation across Runners via Server.
type RemoteExecutor interface {
	LocalRunnerID() string
	ListRunners(ctx context.Context, workDir string) (string, error)
	SpawnRemote(
		ctx context.Context,
		req SpawnRequest,
		onProgress func(msg string),
		onDone func(output string, err error),
	) (childSessionID string, steer func(msg string) error, cancel func(), err error)
}

// LocalExecutor runs a child Agent Loop session on the current Runner.
type LocalExecutor interface {
	RunChildSession(ctx context.Context, childSessionID string, req SpawnRequest, readOnly bool, effectiveWorkDir string) (summary string, steerFn func(msg string), err error)
	NotifyParentBackgroundDone(parentSessionID, subagentID, summary string)
}

// RunningSubagentSnapshot describes an active background subagent owned by a parent session.
type RunningSubagentSnapshot struct {
	SubagentID      string
	ParentSessionID string
	SessionID       string
	AgentType       string
	Prompt          string
	StartedAt       int64
}

type runningEntry struct {
	subagentID      string
	parentSessionID string
	parentDepth     int
	sessionID       string
	targetRunnerID  string
	agentType       string
	prompt          string
	workDir         string
	isWorktree      bool
	branchName      string
	isBackground    bool
	reports         *reports
	startedAt       int64
	stoppedBy       string
	done            bool
	summary         string
	steer           func(msg string)
	remoteSteer     func(msg string) error
	cancel          context.CancelFunc
}

// Manager coordinates local goroutine Subagents with max_depth=1 enforcement, concurrency semaphores, and git worktree isolation.
type Manager struct {
	maxDepth int
	sem      chan struct{}
	exec     LocalExecutor
	remote   RemoteExecutor

	mu            sync.Mutex
	entries       map[string]*runningEntry
	onStateChange func(parentSessionID string)
	wtMgr         *worktree.Manager
}

// SetRemoteExecutor registers an optional cross-runner delegation backend.
func (m *Manager) SetRemoteExecutor(r RemoteExecutor) {
	m.mu.Lock()
	m.remote = r
	m.mu.Unlock()
}

// SetOnStateChange registers a callback invoked outside m.mu whenever a background subagent starts or ends.
func (m *Manager) SetOnStateChange(fn func(parentSessionID string)) {
	m.mu.Lock()
	m.onStateChange = fn
	m.mu.Unlock()
}

// SetWorktreeManager attaches the unified external Worktree Manager for `isolation: "worktree"` subagents.
func (m *Manager) SetWorktreeManager(mgr *worktree.Manager) {
	m.mu.Lock()
	m.wtMgr = mgr
	m.mu.Unlock()
}

// NewManager creates a Subagent Manager enforcing maxDepth (default 1) and maxConcurrent (default 6).
func NewManager(exec LocalExecutor, maxDepth, maxConcurrent int) *Manager {
	if maxDepth <= 0 {
		maxDepth = DefaultMaxDepth
	}
	if maxConcurrent <= 0 {
		maxConcurrent = DefaultMaxConcurrent
	}
	return &Manager{
		maxDepth: maxDepth,
		sem:      make(chan struct{}, maxConcurrent),
		exec:     exec,
		entries:  make(map[string]*runningEntry),
	}
}

// ToolsForDepth returns [subagent, send_message] (and list_runners at depth 0 when RemoteExecutor is attached)
// ONLY when currentDepth < maxDepth! When depth >= 1 (default max_depth=1), subagent tools are physically omitted.
func (m *Manager) ToolsForDepth(parentSessionID string, currentDepth int, notifyProgress func(status string)) []tools.Tool {
	if currentDepth >= m.maxDepth {
		return nil
	}
	out := []tools.Tool{
		&subagentTool{mgr: m, parentSessionID: parentSessionID, parentDepth: currentDepth, onProgress: notifyProgress},
		&sendMessageTool{mgr: m, parentSessionID: parentSessionID},
	}
	m.mu.Lock()
	rem := m.remote
	m.mu.Unlock()
	if currentDepth == 0 && rem != nil {
		out = append(out, &listRunnersTool{mgr: m})
	}
	return out
}

// Spawn validates depth/target constraints, prepares optional git worktree isolation, and runs synchronously or in background.
func (m *Manager) Spawn(ctx context.Context, req SpawnRequest) (string, error) {
	if req.ParentDepth+1 > m.maxDepth {
		return "", fmt.Errorf("subagent depth %d exceeds max_depth=%d (nested subagents are disabled)", req.ParentDepth+1, m.maxDepth)
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return "", errors.New("prompt is required")
	}

	// Capture before a detached worker can wait for a concurrency slot. The
	// parent may already be on a different turn by the time the worker starts.
	if source, ok := m.exec.(interface{ ParentPermissionMode(context.Context, string) string }); ok {
		req.PermissionMode = source.ParentPermissionMode(ctx, req.ParentSessionID)
	}

	m.mu.Lock()
	rem := m.remote
	m.mu.Unlock()

	targetID := strings.TrimSpace(req.TargetRunnerID)
	if targetID == "" && rem != nil {
		// ACP-backed roles (acp-<agent>) only exist on the Runners where that agent is
		// installed and logged in. When the caller did not name a Runner, let the Runner
		// pick: local first, otherwise the first online Runner that has it.
		if resolver, ok := m.exec.(interface {
			ResolveSubagentRunner(context.Context, string, string) string
		}); ok {
			targetID = strings.TrimSpace(resolver.ResolveSubagentRunner(ctx, req.AgentType, req.Model))
		}
	}
	if targetID != "" && (rem == nil || targetID != rem.LocalRunnerID()) {
		if rem == nil {
			return "", fmt.Errorf("cross-runner delegation to %q is not available on this runner", targetID)
		}
		req.TargetRunnerID = targetID
		return m.spawnRemote(ctx, rem, req)
	}

	agentType := strings.ToLower(strings.TrimSpace(req.AgentType))
	if agentType == "" {
		agentType = "worker"
	}
	readOnly := agentType == "explore" || agentType == "reviewer" || agentType == "researcher"

	subID := "sub_" + uuid.NewString()[:8]
	childSessID := "sess_" + subID

	effectiveDir := req.WorkDir
	var branchName string
	var worktreeID string
	isWorktree := false

	m.mu.Lock()
	wtMgr := m.wtMgr
	m.mu.Unlock()

	if !readOnly && req.Isolation == "worktree" && req.WorkDir != "" {
		if wtMgr != nil && wtMgr.Config().Enabled {
			wtRec, err := wtMgr.Create(ctx, worktree.CreateOptions{
				RepoPath:           req.WorkDir,
				Name:               subID,
				BaseRefMode:        "local_head",
				Origin:             "subagent",
				CreatedBySessionID: req.ParentSessionID,
				WaitForSetup:       true,
			})
			if err != nil {
				return "", fmt.Errorf("git worktree isolation failed: %w", err)
			}
			effectiveDir = wtRec.WorktreePath
			branchName = wtRec.BranchName
			worktreeID = wtRec.ID
			isWorktree = true
		} else {
			wtDir, br, err := createGitWorktree(ctx, req.WorkDir, subID)
			if err != nil {
				return "", fmt.Errorf("git worktree isolation failed: %w", err)
			}
			effectiveDir = wtDir
			branchName = br
			isWorktree = true
		}
	}

	if req.RunInBackground {
		ctx = context.WithoutCancel(ctx)
	}
	childCtx, cancel := context.WithCancel(ctx)
	entry := &runningEntry{
		subagentID:      subID,
		parentSessionID: req.ParentSessionID,
		parentDepth:     req.ParentDepth,
		sessionID:       childSessID,
		agentType:       agentType,
		prompt:          req.Prompt,
		workDir:         effectiveDir,
		isWorktree:      isWorktree,
		branchName:      branchName,
		isBackground:    req.RunInBackground,
		reports:         req.reports,
		startedAt:       time.Now().UnixMilli(),
		cancel:          cancel,
	}

	m.mu.Lock()
	entry.reports.start()
	m.entries[subID] = entry
	onChangeStart := m.onStateChange
	m.mu.Unlock()
	if req.RunInBackground && onChangeStart != nil {
		onChangeStart(req.ParentSessionID)
	}

	runFn := func(rCtx context.Context) (string, error) {
		select {
		case m.sem <- struct{}{}:
			defer func() { <-m.sem }()
		case <-rCtx.Done():
			return "", rCtx.Err()
		}

		summary, steerFn, err := m.exec.RunChildSession(rCtx, childSessID, req, readOnly, effectiveDir)
		if steerFn != nil {
			m.mu.Lock()
			entry.steer = steerFn
			m.mu.Unlock()
		}

		wtNote := ""
		if isWorktree {
			if wtMgr != nil && worktreeID != "" {
				if wtMgr.Config().AutoCleanupCleanOnExit {
					rmErr := wtMgr.Remove(context.Background(), worktree.RemoveOptions{
						WorktreeID:   worktreeID,
						WorktreePath: effectiveDir,
						RepoRootPath: req.WorkDir,
						BranchName:   branchName,
						DeleteBranch: true,
						Force:        false,
					})
					if rmErr != nil {
						wtNote = fmt.Sprintf("[Worktree isolation preserved changes at %s on branch %s (id: %s)]", effectiveDir, branchName, worktreeID)
					}
				} else {
					wtNote = fmt.Sprintf("[Worktree isolation preserved at %s on branch %s (id: %s)]", effectiveDir, branchName, worktreeID)
				}
			} else {
				wtNote = finalizeGitWorktree(req.WorkDir, effectiveDir, branchName)
			}
		}
		finalOut := summary
		if wtNote != "" {
			finalOut += "\n\n" + wtNote
		}

		m.mu.Lock()
		if !entry.done {
			note := finalOut
			if err != nil {
				note = strings.TrimSpace(note + "\nBackground subagent error: " + err.Error())
			}
			entry.finishReport(subID, note)
		}
		entry.done = true
		entry.summary = finalOut
		onChangeDone := m.onStateChange
		isBg := entry.isBackground
		parentID := entry.parentSessionID
		m.mu.Unlock()
		if isBg && onChangeDone != nil {
			onChangeDone(parentID)
		}
		return finalOut, err
	}

	if req.RunInBackground {
		go func() {
			defer cancel()
			out, err := runFn(childCtx)
			if childCtx.Err() != nil || req.reports != nil {
				return
			}
			if err != nil && out == "" {
				out = "Background subagent error: " + err.Error()
			}
			m.exec.NotifyParentBackgroundDone(req.ParentSessionID, subID, out)
		}()
		b, _ := json.Marshal(map[string]any{
			"agent_id":   subID,
			"session_id": childSessID,
			"status":     "running",
			"isolation":  req.Isolation,
		})
		return string(b), nil
	}

	defer cancel()
	return runFn(childCtx)
}

func (m *Manager) spawnRemote(ctx context.Context, rem RemoteExecutor, req SpawnRequest) (string, error) {
	syncMode := strings.ToLower(strings.TrimSpace(req.SyncMode))
	if syncMode == "" {
		syncMode = "auto"
	}
	switch syncMode {
	case "auto", "git_snapshot", "files_cas", "git_branch", "none":
	default:
		return "", fmt.Errorf("unsupported sync_mode %q (expected auto, git_snapshot, files_cas, git_branch, or none)", req.SyncMode)
	}
	req.SyncMode = syncMode

	agentType := strings.ToLower(strings.TrimSpace(req.AgentType))
	if agentType == "" {
		agentType = "worker"
	}
	req.AgentType = agentType

	subID := "sub_" + uuid.NewString()[:8]
	doneCh := make(chan struct{})
	var (
		muOnce sync.Mutex
		outRes string
		errRes error
		closed bool
	)

	entry := &runningEntry{
		subagentID:      subID,
		parentSessionID: req.ParentSessionID,
		parentDepth:     req.ParentDepth,
		targetRunnerID:  req.TargetRunnerID,
		agentType:       agentType,
		prompt:          req.Prompt,
		workDir:         req.TargetWorkDir,
		isBackground:    req.RunInBackground,
		reports:         req.reports,
		startedAt:       time.Now().UnixMilli(),
	}

	var remoteCancel func()
	var remoteCtx context.Context
	var remoteCtxCancel context.CancelFunc
	if req.RunInBackground {
		remoteCtx, remoteCtxCancel = context.WithCancel(context.Background())
	} else {
		remoteCtx, remoteCtxCancel = context.WithCancel(ctx)
	}
	entry.cancel = func() {
		remoteCtxCancel()
		m.mu.Lock()
		fn := remoteCancel
		m.mu.Unlock()
		if fn != nil {
			fn()
		}
	}

	m.mu.Lock()
	entry.reports.start()
	m.entries[subID] = entry
	m.mu.Unlock()

	// A result may arrive on the RPC reader before the spawn ACK. Completion
	// only needs entry, which was registered above. Never block that reader.
	childSessID, steerFn, cancelFn, err := rem.SpawnRemote(
		ctx,
		req,
		func(_ string) {},
		func(output string, rErr error) {
			muOnce.Lock()
			if closed {
				muOnce.Unlock()
				return
			}
			outRes, errRes, closed = output, rErr, true
			close(doneCh)
			muOnce.Unlock()
			defer remoteCtxCancel()
			note := output
			if rErr != nil {
				note = strings.TrimSpace(note + "\nRemote background subagent error: " + rErr.Error())
			}
			m.mu.Lock()
			wasCancelled := remoteCtx.Err() != nil || entry.done
			if !wasCancelled {
				entry.finishReport(subID, note)
			}
			entry.done = true
			entry.summary = output
			onChangeDone := m.onStateChange
			isBg := entry.isBackground
			parentID := entry.parentSessionID
			m.mu.Unlock()

			if isBg && onChangeDone != nil {
				onChangeDone(parentID)
			}
			if isBg && !wasCancelled && m.exec != nil && req.reports == nil {
				m.exec.NotifyParentBackgroundDone(parentID, subID, note)
			}
		},
	)
	if err != nil {
		remoteCtxCancel()
		m.mu.Lock()
		entry.finishReport("", "")
		delete(m.entries, subID)
		m.mu.Unlock()
		return "", err
	}

	m.mu.Lock()
	entry.sessionID = childSessID
	entry.remoteSteer = steerFn
	remoteCancel = cancelFn
	onChangeStart := m.onStateChange
	finished := entry.done
	stopped := entry.stoppedBy != ""
	m.mu.Unlock()
	if stopped && cancelFn != nil {
		cancelFn()
	}

	if req.RunInBackground {
		if !finished && onChangeStart != nil {
			onChangeStart(req.ParentSessionID)
		}
		b, _ := json.Marshal(map[string]any{
			"agent_id":         subID,
			"session_id":       childSessID,
			"target_runner_id": req.TargetRunnerID,
			"status":           "running",
			"sync_mode":        syncMode,
		})
		return string(b), nil
	}

	defer remoteCtxCancel()
	select {
	case <-doneCh:
		return outRes, errRes
	case <-ctx.Done():
		entry.cancel()
		return "", ctx.Err()
	}
}

// CancelByParent cancels all non-completed subagents spawned by parentSessionID and returns how many were cancelled.
func (m *Manager) CancelByParent(parentSessionID string) int {
	if parentSessionID == "" {
		return 0
	}
	m.mu.Lock()
	var cancels []context.CancelFunc
	for _, entry := range m.entries {
		if entry != nil && entry.parentSessionID == parentSessionID && !entry.done {
			entry.done = true
			entry.stoppedBy = "parent"
			entry.finishReport(entry.subagentID, "Cancelled")
			if entry.cancel != nil {
				cancels = append(cancels, entry.cancel)
			}
		}
	}
	m.mu.Unlock()

	for _, c := range cancels {
		c()
	}
	return len(cancels)
}

// ListRunningByParent returns active background subagents spawned by parentSessionID.
func (m *Manager) ListRunningByParent(parentSessionID string) []RunningSubagentSnapshot {
	if parentSessionID == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []RunningSubagentSnapshot
	for _, entry := range m.entries {
		if entry != nil && entry.isBackground && !entry.done && entry.parentSessionID == parentSessionID {
			out = append(out, RunningSubagentSnapshot{
				SubagentID:      entry.subagentID,
				ParentSessionID: entry.parentSessionID,
				SessionID:       entry.sessionID,
				AgentType:       entry.agentType,
				Prompt:          entry.prompt,
				StartedAt:       entry.startedAt,
			})
		}
	}
	return out
}

// IsBackgroundSession reports whether sessionID belongs to an active detached background subagent.
func (m *Manager) IsBackgroundSession(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, entry := range m.entries {
		if entry != nil && entry.isBackground && !entry.done && entry.sessionID == sessionID {
			return true
		}
	}
	return false
}

// CancelByID terminates a single running subagent matching subagentID or child sessionID.
func (m *Manager) CancelByID(idOrSessionID, initiator string) (parentSessionID string, ok bool) {
	if idOrSessionID == "" {
		return "", false
	}
	m.mu.Lock()
	var cancel context.CancelFunc
	var onChange func(string)
	for _, entry := range m.entries {
		if entry != nil && !entry.done && (entry.subagentID == idOrSessionID || entry.sessionID == idOrSessionID) {
			entry.done = true
			entry.finishReport(entry.subagentID, "Cancelled")
			entry.stoppedBy = initiator
			parentSessionID = entry.parentSessionID
			cancel = entry.cancel
			onChange = m.onStateChange
			ok = true
			break
		}
	}
	m.mu.Unlock()
	if !ok {
		return "", false
	}
	if cancel != nil {
		cancel()
	}
	if onChange != nil && parentSessionID != "" {
		onChange(parentSessionID)
	}
	return parentSessionID, true
}

// CancelAll terminates all running subagents (called during Node shutdown).
func (m *Manager) CancelAll() {
	m.mu.Lock()
	var cancels []context.CancelFunc
	for _, entry := range m.entries {
		if entry != nil && !entry.done {
			entry.done = true
			entry.finishReport(entry.subagentID, "Cancelled")
			entry.stoppedBy = "system"
			if entry.cancel != nil {
				cancels = append(cancels, entry.cancel)
			}
		}
	}
	m.mu.Unlock()
	for _, c := range cancels {
		c()
	}
}

// SendMessage steers a running subagent or resumes a completed subagent session in place.
func (m *Manager) SendMessage(ctx context.Context, subagentID, message string) (string, error) {
	m.mu.Lock()
	current := m.entries[subagentID]
	if current == nil {
		m.mu.Unlock()
		return "", fmt.Errorf("subagent %q not found", subagentID)
	}
	entry := *current
	m.mu.Unlock()

	if entry.remoteSteer != nil {
		if err := entry.remoteSteer(message); err != nil {
			return "", err
		}
		return fmt.Sprintf("Delivered steering message to remote subagent %s on %s", subagentID, entry.targetRunnerID), nil
	}

	if !entry.done {
		if entry.steer != nil {
			entry.steer(message)
		} else if local, ok := m.exec.(interface{ SteerChildSession(string, string) bool }); !ok || entry.sessionID == "" || !local.SteerChildSession(entry.sessionID, message) {
			return "", fmt.Errorf("subagent %s is starting or finishing, retry shortly", subagentID)
		}
		return fmt.Sprintf("Delivered steering message to running subagent %s", subagentID), nil
	}

	// Resume existing child session in place (preserving full SQLite history!)
	readOnly := entry.agentType == "explore" || entry.agentType == "reviewer" || entry.agentType == "researcher"
	out, _, err := m.exec.RunChildSession(ctx, entry.sessionID, SpawnRequest{
		Prompt:          message,
		WorkDir:         entry.workDir,
		ParentSessionID: entry.parentSessionID,
		ParentDepth:     entry.parentDepth,
		AgentType:       entry.agentType,
	}, readOnly, entry.workDir)
	return out, err
}

func createGitWorktree(ctx context.Context, repoDir, subID string) (string, string, error) {
	wtRoot := filepath.Join(repoDir, ".nex", "worktrees", subID)
	if err := os.MkdirAll(filepath.Dir(wtRoot), 0o755); err != nil {
		return "", "", err
	}
	branch := "nex/" + subID
	cmd := exec.CommandContext(ctx, "git", "worktree", "add", "-b", branch, wtRoot, "HEAD")
	cmd.Dir = repoDir
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", "", fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return wtRoot, branch, nil
}

func finalizeGitWorktree(repoDir, wtDir, branch string) string {
	stCmd := exec.Command("git", "status", "--porcelain")
	stCmd.Dir = wtDir
	stOut, err := stCmd.Output()
	if err == nil && strings.TrimSpace(string(stOut)) == "" {
		// Clean worktree with zero changes: remove automatically!
		rmCmd := exec.Command("git", "worktree", "remove", "--force", wtDir)
		rmCmd.Dir = repoDir
		_ = rmCmd.Run()
		brCmd := exec.Command("git", "branch", "-D", branch)
		brCmd.Dir = repoDir
		_ = brCmd.Run()
		return ""
	}
	return fmt.Sprintf("[Worktree isolation preserved changes at %s on branch %s]", wtDir, branch)
}

// --- LLM Tools (`subagent` & `send_message`) ---

type subagentTool struct {
	reports         reports
	mgr             *Manager
	parentSessionID string
	parentDepth     int
	onProgress      func(status string)
}

func (t *subagentTool) Name() string                      { return "subagent" }
func (t *subagentTool) Category() string                  { return "system" }
func (t *subagentTool) IsReadOnly(_ json.RawMessage) bool { return true }

func (t *subagentTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{
		Name:        "subagent",
		Category:    "system",
		Description: "Delegate a self-contained task to a concurrent subagent in its own session (for broad exploration, isolated browser/desktop automation, or parallel work; skip for quick single-file lookups).\n\n- Roles: `explore` (read-only search), `worker` (edits; use `isolation: \"worktree\"` for parallel edits), `browser`, `computer`, or any agent profile slug (ACP agents appear as `acp-<agent>`, e.g. `acp-grok` — they run the task on that external ACP agent with its own tools and model).\n- Prompt must be self-contained (subagents do not see this conversation). Relay key findings to the user; use `send_message` to steer/continue. Never fabricate pending background results.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"agent_type": {"type": "string", "description": "'explore' (read-only), 'worker' (edits), 'browser', 'computer', or an agent profile slug (e.g. 'acp-grok')"},
				"prompt": {"type": "string", "description": "Self-contained task instructions"},
				"isolation": {"type": "string", "enum": ["shared", "worktree"], "description": "'worktree' for conflict-free parallel edits"},
				"run_in_background": {"type": "boolean", "description": "Run async and return agent_id (default true for remote runners)"},
				"target_runner_id": {"type": "string", "description": "Remote runner_id from list_runners"},
				"sync_mode": {"type": "string", "enum": ["auto", "git_snapshot", "files_cas", "git_branch", "none"], "description": "Cross-runner workspace sync mode (default 'auto')"},
				"preserve_cache": {"type": "boolean", "description": "Reuse target runner build cache slot (default true)"},
				"target_work_dir": {"type": "string", "description": "Explicit target runner workspace path (implies sync_mode='none')"}
			},
			"required": ["prompt"]
		}`),
	}
}

func (t *subagentTool) Execute(ctx context.Context, workDir string, rawArgs json.RawMessage, onUpdate tools.UpdateFunc) (tools.Result, error) {
	var raw struct {
		SpawnRequest
		RunInBackgroundPtr *bool  `json:"run_in_background"`
		TargetWorkdirAlias string `json:"target_workdir"`
	}
	if err := json.Unmarshal(rawArgs, &raw); err != nil {
		return tools.Result{Output: "invalid subagent arguments: " + err.Error(), IsError: true}, nil
	}
	req := raw.SpawnRequest
	if req.TargetWorkDir == "" && raw.TargetWorkdirAlias != "" {
		req.TargetWorkDir = raw.TargetWorkdirAlias
	}
	req.ParentSessionID = t.parentSessionID
	req.ParentDepth = t.parentDepth
	req.WorkDir = workDir
	if toolCallID := tools.ToolCallIDFromContext(ctx); toolCallID != "" {
		req.ParentToolCallID = toolCallID
	}
	if raw.RunInBackgroundPtr != nil {
		req.RunInBackground = *raw.RunInBackgroundPtr
	} else if strings.TrimSpace(req.TargetRunnerID) != "" {
		// Default cross-runner delegation to background execution so long remote turns don't block foreground.
		req.RunInBackground = true
	}

	if req.RunInBackground {
		req.reports = &t.reports
	}
	if t.onProgress != nil {
		t.onProgress(fmt.Sprintf("subagent (%s) started", req.AgentType))
	}
	if onUpdate != nil {
		onUpdate(fmt.Sprintf("[subagent %s running...]\n", req.AgentType))
	}

	out, err := t.mgr.Spawn(ctx, req)
	if err != nil {
		return tools.Result{Output: err.Error(), IsError: true}, nil
	}
	return tools.Result{Output: out}, nil
}

type sendMessageTool struct {
	mgr             *Manager
	parentSessionID string
}

func (t *sendMessageTool) Name() string                      { return "send_message" }
func (t *sendMessageTool) Category() string                  { return "system" }
func (t *sendMessageTool) IsReadOnly(_ json.RawMessage) bool { return true }

func (t *sendMessageTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{
		Name:        "send_message",
		Category:    "system",
		Description: "Steer a running subagent or resume a finished one with its full history by `agent_id`. Relay key findings to the user yourself.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"to": {"type": "string", "description": "Subagent agent_id (e.g. sub_...)"},
				"message": {"type": "string", "description": "Follow-up or steering instruction"}
			},
			"required": ["to", "message"]
		}`),
	}
}

func (t *sendMessageTool) Execute(ctx context.Context, _ string, rawArgs json.RawMessage, _ tools.UpdateFunc) (tools.Result, error) {
	var args struct {
		To      string `json:"to"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return tools.Result{Output: err.Error(), IsError: true}, nil
	}
	out, err := t.mgr.SendMessage(ctx, args.To, args.Message)
	if err != nil {
		return tools.Result{Output: err.Error(), IsError: true}, nil
	}
	return tools.Result{Output: out}, nil
}

type listRunnersTool struct {
	mgr *Manager
}

func (t *listRunnersTool) Name() string                      { return "list_runners" }
func (t *listRunnersTool) Category() string                  { return "system" }
func (t *listRunnersTool) IsReadOnly(_ json.RawMessage) bool { return true }

func (t *listRunnersTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{
		Name:        "list_runners",
		Category:    "system",
		Description: "List connected Nex Runners (OS, CPU/RAM/GPU, toolchains, browser/GUI, local MCPs, delegation policy, matched git repos) for `subagent(target_runner_id=...)`.",
		InputSchema: json.RawMessage(`{"type": "object", "properties": {}}`),
	}
}

func (t *listRunnersTool) Execute(ctx context.Context, workDir string, _ json.RawMessage, _ tools.UpdateFunc) (tools.Result, error) {
	t.mgr.mu.Lock()
	rem := t.mgr.remote
	t.mgr.mu.Unlock()
	if rem == nil {
		return tools.Result{Output: "cross-runner discovery is not available on this runner", IsError: true}, nil
	}
	out, err := rem.ListRunners(ctx, workDir)
	if err != nil {
		return tools.Result{Output: err.Error(), IsError: true}, nil
	}
	return tools.Result{Output: out}, nil
}
