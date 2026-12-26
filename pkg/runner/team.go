package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/acp"
	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/subagent"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/harness/workspacesync"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

type outboundTeamTask struct {
	taskID          string
	parentSessionID string
	targetRunnerID  string
	childSessionID  string
	onProgress      func(string)
	onDone          func(output string, err error)
}

type teamCoordinator struct {
	mu               sync.Mutex
	outbound         map[string]*outboundTeamTask
	inboundActive    map[string]bool
	sessionArtifacts map[string][]protocol.TeamArtifactRef
	slotPool         *workspacesync.SlotPool
}

func newTeamCoordinator(dataDir string) *teamCoordinator {
	var pool *workspacesync.SlotPool
	if strings.TrimSpace(dataDir) != "" {
		pool = workspacesync.NewSlotPool(filepath.Join(dataDir, "teamwork-slots"), workspacesync.DefaultMaxSlotsPerRepo)
	}
	return &teamCoordinator{
		outbound:         make(map[string]*outboundTeamTask),
		inboundActive:    make(map[string]bool),
		sessionArtifacts: make(map[string][]protocol.TeamArtifactRef),
		slotPool:         pool,
	}
}

func (tc *teamCoordinator) recordSessionArtifact(sessionID string, ref protocol.TeamArtifactRef) {
	if tc == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	tc.mu.Lock()
	tc.sessionArtifacts[sessionID] = append(tc.sessionArtifacts[sessionID], ref)
	tc.mu.Unlock()
}

func (tc *teamCoordinator) takeSessionArtifacts(sessionID string) []protocol.TeamArtifactRef {
	if tc == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	tc.mu.Lock()
	arts := tc.sessionArtifacts[sessionID]
	delete(tc.sessionArtifacts, sessionID)
	tc.mu.Unlock()
	return arts
}

func (w *DefaultRuntimeWiring) LocalRunnerID() string {
	if w == nil || w.node == nil {
		return ""
	}
	return w.node.cfg.RunnerID
}

// listRunnerInfos fetches every registered Runner with live status, delegation policy and
// environment hints from the Server.
func (w *DefaultRuntimeWiring) listRunnerInfos(ctx context.Context, workDir string) ([]protocol.TeamRunnerInfo, error) {
	if w == nil || w.node == nil || !w.node.IsOnline() {
		return nil, fmt.Errorf("runner is offline; cannot discover remote runners")
	}
	repoURL := ""
	if strings.TrimSpace(workDir) != "" && isGitDir(workDir) {
		raw, _ := runProbeCommand(ctx, workDir, "git", "config", "--get", "remote.origin.url")
		repoURL = SanitizeGitRemoteURL(raw)
	}
	env, err := protocol.NewEnvelope(protocol.TypeTeamRunnersList, protocol.TeamRunnersListPayload{
		RepoRemoteURL: repoURL,
	})
	if err != nil {
		return nil, err
	}
	resp, err := w.node.CallServerRPC(ctx, env, 10*time.Second)
	if err != nil {
		return nil, fmt.Errorf("list_runners RPC failed: %w", err)
	}
	var out protocol.TeamRunnersResultPayload
	if err := json.Unmarshal(resp.Payload, &out); err != nil {
		return nil, fmt.Errorf("invalid list_runners response: %w", err)
	}
	if out.Error != "" {
		return nil, fmt.Errorf("%s", out.Error)
	}
	return out.Runners, nil
}

func (w *DefaultRuntimeWiring) ListRunners(ctx context.Context, workDir string) (string, error) {
	infos, err := w.listRunnerInfos(ctx, workDir)
	if err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(map[string]any{
		"self_runner_id": w.node.cfg.RunnerID,
		"runners":        infos,
	}, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// ResolveSubagentRunner picks the Runner an ACP-backed subagent should run on when the
// caller did not name one. ACP agents are installed and logged in per machine, so a
// role like `acp-grok` may only exist on some Runners: stay local when this Runner has
// it, otherwise use the first online Runner where it is enabled and cross-runner
// delegation is allowed. Returns "" to stay on this Runner.
func (w *DefaultRuntimeWiring) ResolveSubagentRunner(ctx context.Context, agentType, modelRef string) string {
	if w == nil || w.node == nil {
		return ""
	}
	agentID, ok := w.resolveACPAgentForSubagent(ctx, agentType, modelRef)
	if !ok {
		return ""
	}
	candidates := w.node.acpRunnersFor(ctx, agentID)
	if len(candidates) == 0 {
		return ""
	}
	for _, runnerID := range candidates {
		if runnerID == w.node.cfg.RunnerID {
			return ""
		}
	}
	infos, err := w.listRunnerInfos(ctx, "")
	if err != nil {
		return ""
	}
	return pickSubagentRunner(candidates, infos)
}

// resolveACPAgentForSubagent determines whether a subagent spawn is backed by an ACP agent.
// Explicit model overrides win; otherwise a matching AgentProfile's ModelRef is authoritative
// (so custom-named ACP profiles route properly and a user-owned native profile whose slug
// happens to start with "acp-" is never hijacked). Fall back to the derived "acp-<agent>"
// slug convention only when neither an explicit model nor a profile exists.
func (w *DefaultRuntimeWiring) resolveACPAgentForSubagent(ctx context.Context, agentType, modelRef string) (string, bool) {
	if trimmedModel := strings.TrimSpace(modelRef); trimmedModel != "" {
		return acp.AgentFromModelRef(trimmedModel)
	}
	trimmed := strings.TrimSpace(agentType)
	if trimmed == "" {
		return "", false
	}
	if w.node != nil && w.node.store != nil {
		if profiles, err := w.node.store.ListAgentProfiles(ctx); err == nil {
			for i := range profiles {
				if strings.EqualFold(strings.TrimSpace(profiles[i].Slug), trimmed) {
					return acp.AgentFromModelRef(profiles[i].ModelRef)
				}
			}
		}
	}
	return acp.AgentFromSubagentSlug(trimmed)
}

// pickSubagentRunner returns the first candidate that is online and allows delegation
// ("allow" policy only: "read_only" would reject a worker-shaped ACP child, "deny" is
// explicit). Candidates keep their deterministic order, so the choice is reproducible.
func pickSubagentRunner(candidates []string, infos []protocol.TeamRunnerInfo) string {
	usable := make(map[string]bool, len(infos))
	for _, info := range infos {
		if info.Status != "online" {
			continue
		}
		policy := strings.ToLower(strings.TrimSpace(info.DelegationPolicy))
		if policy == "" {
			policy = "allow"
		}
		if policy != "allow" {
			continue
		}
		usable[info.RunnerID] = true
	}
	for _, runnerID := range candidates {
		if usable[runnerID] {
			return runnerID
		}
	}
	return ""
}

func sanitizeRefSegment(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "task"
	}
	return out
}

func (w *DefaultRuntimeWiring) prepareTeamSyncSpec(ctx context.Context, taskID string, req subagent.SpawnRequest, repoURL string) (*protocol.TeamSyncSpec, string, error) {
	mode := strings.ToLower(strings.TrimSpace(req.SyncMode))
	if mode == "" || mode == "auto" {
		if strings.TrimSpace(req.TargetWorkDir) != "" {
			mode = "none"
		} else if strings.TrimSpace(req.WorkDir) != "" && isGitDir(req.WorkDir) {
			mode = "git_snapshot"
		} else if strings.TrimSpace(req.WorkDir) != "" {
			mode = "files_cas"
		} else {
			mode = "none"
		}
	}
	if mode == "none" {
		return nil, "none", nil
	}
	if strings.TrimSpace(req.WorkDir) == "" {
		return nil, "none", fmt.Errorf("sync_mode %q requires a non-empty local workspace path", mode)
	}

	preserveCache := true
	if req.PreserveCache != nil {
		preserveCache = *req.PreserveCache
	}
	repoHash := workspacesync.RepoHash(req.WorkDir, repoURL)

	switch mode {
	case "git_snapshot":
		if !isGitDir(req.WorkDir) {
			return nil, mode, fmt.Errorf("sync_mode 'git_snapshot' requires a git repository (use 'files_cas' for non-git directories)")
		}
		var slotHeads []string
		probeEnv, err := protocol.NewEnvelope(protocol.TypeTeamSyncProbe, protocol.TeamSyncProbePayload{
			TargetRunnerID: req.TargetRunnerID,
			RepoHash:       repoHash,
			RepoRemoteURL:  repoURL,
		})
		if err == nil {
			probeCtx, pCancel := context.WithTimeout(ctx, 5*time.Second)
			resp, pErr := w.node.CallServerRPC(probeCtx, probeEnv, 5*time.Second)
			pCancel()
			if pErr == nil {
				var pRes protocol.TeamSyncProbeResultPayload
				if json.Unmarshal(resp.Payload, &pRes) == nil && pRes.Error == "" {
					slotHeads = pRes.SlotHeads
				}
			}
		}

		commitSHA, err := workspacesync.CreateSnapshotCommit(ctx, req.WorkDir)
		if err != nil {
			return nil, mode, fmt.Errorf("create git snapshot failed: %w", err)
		}
		tmpFile, err := os.CreateTemp("", "nex-team-bnd-*.bundle")
		if err != nil {
			return nil, mode, err
		}
		bundlePath := tmpFile.Name()
		_ = tmpFile.Close()
		defer os.Remove(bundlePath)

		refName, baseSHA, err := workspacesync.CreateBundle(ctx, req.WorkDir, commitSHA, slotHeads, bundlePath)
		if err != nil {
			return nil, mode, fmt.Errorf("create git bundle failed: %w", err)
		}
		bundleID, _, sizeBytes, err := w.node.UploadTeamBundle(ctx, bundlePath, repoHash+".bundle", req.ParentSessionID)
		if err != nil {
			return nil, mode, err
		}
		return &protocol.TeamSyncSpec{
			Mode:          "git_snapshot",
			RepoHash:      repoHash,
			RepoRemoteURL: repoURL,
			BundleID:      bundleID,
			CommitSHA:     commitSHA,
			BaseSHA:       baseSHA,
			BranchRef:     refName,
			PreserveCache: preserveCache,
			SizeBytes:     sizeBytes,
		}, "git_snapshot", nil

	case "files_cas":
		tmpFile, err := os.CreateTemp("", "nex-team-cas-*.tar.gz")
		if err != nil {
			return nil, mode, err
		}
		archivePath := tmpFile.Name()
		_ = tmpFile.Close()
		defer os.Remove(archivePath)

		if err := workspacesync.PackFilesArchive(ctx, req.WorkDir, archivePath, 100<<20); err != nil {
			return nil, mode, fmt.Errorf("pack files_cas archive failed: %w", err)
		}
		bundleID, _, sizeBytes, err := w.node.UploadTeamBundle(ctx, archivePath, repoHash+".tar.gz", req.ParentSessionID)
		if err != nil {
			return nil, mode, err
		}
		return &protocol.TeamSyncSpec{
			Mode:          "files_cas",
			RepoHash:      repoHash,
			BundleID:      bundleID,
			PreserveCache: preserveCache,
			SizeBytes:     sizeBytes,
		}, "files_cas", nil

	case "git_branch":
		if !isGitDir(req.WorkDir) || repoURL == "" {
			return nil, mode, fmt.Errorf("sync_mode 'git_branch' requires a git repository with remote origin")
		}
		commitSHA, err := workspacesync.CreateSnapshotCommit(ctx, req.WorkDir)
		if err != nil {
			return nil, mode, fmt.Errorf("create git_branch snapshot failed: %w", err)
		}
		branchRef := fmt.Sprintf("refs/nex-team/%s/%s", sanitizeRefSegment(req.ParentSessionID), sanitizeRefSegment(taskID))
		pushCmd := exec.CommandContext(ctx, "git", "-C", req.WorkDir, "push", "--force", "origin", commitSHA+":"+branchRef)
		if out, err := pushCmd.CombinedOutput(); err != nil {
			return nil, mode, fmt.Errorf("git push %s failed: %v (%s)", branchRef, err, strings.TrimSpace(string(out)))
		}
		return &protocol.TeamSyncSpec{
			Mode:          "git_branch",
			RepoHash:      repoHash,
			RepoRemoteURL: repoURL,
			CommitSHA:     commitSHA,
			BranchRef:     branchRef,
			PreserveCache: preserveCache,
		}, "git_branch", nil

	default:
		return nil, mode, fmt.Errorf("unsupported sync_mode %q", req.SyncMode)
	}
}

func (w *DefaultRuntimeWiring) SpawnRemote(
	ctx context.Context,
	req subagent.SpawnRequest,
	onProgress func(msg string),
	onDone func(output string, err error),
) (string, func(string) error, func(), error) {
	if w == nil || w.node == nil || !w.node.IsOnline() {
		return "", nil, nil, fmt.Errorf("runner is offline; cannot spawn remote subagent")
	}
	if w.team == nil {
		w.team = newTeamCoordinator(w.node.cfg.DataDir)
	}

	taskID := "task_" + uuid.NewString()[:12]
	permMode := req.PermissionMode
	if permMode == "" {
		permMode = w.ParentPermissionMode(ctx, req.ParentSessionID)
	}
	repoURL := ""
	if strings.TrimSpace(req.WorkDir) != "" && isGitDir(req.WorkDir) {
		raw, _ := runProbeCommand(ctx, req.WorkDir, "git", "config", "--get", "remote.origin.url")
		repoURL = SanitizeGitRemoteURL(raw)
	}

	syncSpec, resolvedSyncMode, syncErr := w.prepareTeamSyncSpec(ctx, taskID, req, repoURL)
	if syncErr != nil {
		return "", nil, nil, syncErr
	}

	taskRec := &outboundTeamTask{
		taskID:          taskID,
		parentSessionID: req.ParentSessionID,
		targetRunnerID:  req.TargetRunnerID,
		onProgress:      onProgress,
		onDone:          onDone,
	}
	w.team.mu.Lock()
	w.team.outbound[taskID] = taskRec
	w.team.mu.Unlock()

	spawnEnv, err := protocol.NewEnvelope(protocol.TypeTeamSpawn, protocol.TeamSpawnPayload{
		TaskID:           taskID,
		ParentSessionID:  req.ParentSessionID,
		ParentToolCallID: req.ParentToolCallID,
		ParentDepth:      req.ParentDepth,
		SourceRunnerID:   w.node.cfg.RunnerID,
		TargetRunnerID:   req.TargetRunnerID,
		AgentType:        req.AgentType,
		Prompt:           req.Prompt,
		Model:            req.Model,
		SyncMode:         resolvedSyncMode,
		SyncSpec:         syncSpec,
		PreserveCache:    req.PreserveCache,
		TargetWorkDir:    req.TargetWorkDir,
		PermissionMode:   permMode,
		RunInBackground:  req.RunInBackground,
		RepoRemoteURL:    repoURL,
	})
	if err != nil {
		w.team.mu.Lock()
		delete(w.team.outbound, taskID)
		w.team.mu.Unlock()
		return "", nil, nil, err
	}

	ackEnv, err := w.node.CallServerRPC(ctx, spawnEnv, 30*time.Second)
	if err != nil {
		w.team.mu.Lock()
		delete(w.team.outbound, taskID)
		w.team.mu.Unlock()
		return "", nil, nil, fmt.Errorf("team.spawn failed: %w", err)
	}
	var ack protocol.TeamSpawnAckPayload
	if err := json.Unmarshal(ackEnv.Payload, &ack); err != nil {
		w.team.mu.Lock()
		delete(w.team.outbound, taskID)
		w.team.mu.Unlock()
		return "", nil, nil, fmt.Errorf("invalid team.spawn_ack: %w", err)
	}
	if ack.Error != "" || ack.Status == "rejected" {
		w.team.mu.Lock()
		delete(w.team.outbound, taskID)
		w.team.mu.Unlock()
		if ack.Error == "" {
			ack.Error = "remote spawn rejected"
		}
		return "", nil, nil, fmt.Errorf("%s", ack.Error)
	}

	w.team.mu.Lock()
	taskRec.childSessionID = ack.ChildSessionID
	w.team.mu.Unlock()

	steerFn := func(msg string) error {
		stEnv, err := protocol.NewEnvelope(protocol.TypeTeamSteer, protocol.TeamSteerPayload{
			TaskID:         taskID,
			ChildSessionID: ack.ChildSessionID,
			TargetRunnerID: req.TargetRunnerID,
			Message:        msg,
		})
		if err != nil {
			return err
		}
		return w.node.sendEnvelope(context.Background(), stEnv)
	}
	cancelFn := func() {
		if ack.ChildSessionID == "" {
			return
		}
		abEnv, _ := protocol.NewEnvelope(protocol.TypeSessionAbort, map[string]any{})
		abEnv.SessionID = ack.ChildSessionID
		abEnv.RunnerID = req.TargetRunnerID
		_ = w.node.sendEnvelope(context.Background(), abEnv)
	}

	return ack.ChildSessionID, steerFn, cancelFn, nil
}

// HandleTeamFrame handles incoming Spec 20 team.* frames delivered from Server to this Runner.
func (w *DefaultRuntimeWiring) HandleTeamFrame(ctx context.Context, env protocol.Envelope) bool {
	if w == nil || w.node == nil {
		return false
	}
	switch env.Type {
	case protocol.TypeTeamSyncProbe:
		go w.handleIncomingSyncProbe(context.Background(), env)
		return true
	case protocol.TypeTeamCacheClear:
		go w.handleIncomingCacheClear(context.Background(), env)
		return true
	case protocol.TypeTeamSpawn:
		go w.handleIncomingTeamSpawn(context.Background(), env)
		return true
	case protocol.TypeTeamSteer:
		w.handleIncomingTeamSteer(context.Background(), env)
		return true
	case protocol.TypeTeamProgress:
		w.handleIncomingTeamProgress(env)
		return true
	case protocol.TypeTeamResult:
		w.handleIncomingTeamResult(env)
		return true
	default:
		return false
	}
}

func (w *DefaultRuntimeWiring) handleIncomingSyncProbe(ctx context.Context, env protocol.Envelope) {
	var req protocol.TeamSyncProbePayload
	if err := json.Unmarshal(env.Payload, &req); err != nil {
		reply, _ := protocol.NewEnvelope(protocol.TypeTeamSyncProbeResult, protocol.TeamSyncProbeResultPayload{
			Error: err.Error(),
		})
		reply.ReplyTo = env.ID
		_ = w.node.sendEnvelope(ctx, reply)
		return
	}
	var heads []string
	if w.team != nil && w.team.slotPool != nil {
		heads = w.team.slotPool.ProbeSlotHeads(ctx, req.RepoHash)
	}
	reply, _ := protocol.NewEnvelope(protocol.TypeTeamSyncProbeResult, protocol.TeamSyncProbeResultPayload{
		RepoHash:  req.RepoHash,
		SlotHeads: heads,
	})
	reply.ReplyTo = env.ID
	_ = w.node.sendEnvelope(ctx, reply)
}

func (w *DefaultRuntimeWiring) handleIncomingCacheClear(ctx context.Context, env protocol.Envelope) {
	var out protocol.TeamCacheClearResultPayload
	if w.team == nil || w.team.slotPool == nil {
		out.OK = true
	} else {
		slots, reclaimed, err := w.team.slotPool.ClearAll()
		out.RemovedSlots = slots
		out.RemovedBytes = reclaimed
		if err != nil {
			out.Error = err.Error()
		} else {
			out.OK = true
		}
	}
	reply, _ := protocol.NewEnvelope(protocol.TypeTeamCacheClearReply, out)
	reply.ReplyTo = env.ID
	_ = w.node.sendEnvelope(ctx, reply)
}

func providerAllowedOnRunner(p store.ProviderRecord, runnerID string) bool {
	if len(p.AllowedRunnerIDs) == 0 || runnerID == "" {
		return true
	}
	for _, rid := range p.AllowedRunnerIDs {
		if rid == runnerID {
			return true
		}
	}
	return false
}

func (w *DefaultRuntimeWiring) resolveRemoteSubagentModel(
	ctx context.Context,
	agentType string,
	reqModelRef string,
) (providerID, modelID, thinkingEffort string) {
	if w == nil || w.node == nil || w.node.store == nil {
		return "", "", ""
	}
	runnerID := w.node.cfg.RunnerID

	var matchedProfile *store.AgentProfile
	if profiles, err := w.node.store.ListAgentProfiles(ctx); err == nil {
		for i := range profiles {
			if strings.EqualFold(strings.TrimSpace(profiles[i].Slug), strings.TrimSpace(agentType)) {
				matchedProfile = &profiles[i]
				break
			}
		}
	}

	rawRef := strings.TrimSpace(reqModelRef)
	if rawRef == "" && matchedProfile != nil {
		rawRef = strings.TrimSpace(matchedProfile.ModelRef)
	}
	if rawRef == "" && matchedProfile == nil {
		if agentID, ok := acp.AgentFromSubagentSlug(agentType); ok {
			rawRef = acp.SubagentModelRef(agentID)
		}
	}
	effort := ""
	if matchedProfile != nil {
		effort = strings.TrimSpace(matchedProfile.ThinkingEffort)
	}

	pID, mID := parseModelRef(rawRef)
	if pID == "" && strings.HasPrefix(mID, "acp:") {
		// Bare "acp:<agent>" shorthand for the synthetic ACP provider.
		pID, mID = mID, ""
	}
	if strings.HasPrefix(pID, "acp:") {
		// ACP agents are addressed as synthetic providers outside the model registry,
		// so bypass native provider/model lookup; executeACPPrompt verifies local enablement.
		if mID == "" {
			mID = "default"
		}
		return pID, mID, effort
	}

	providers, _ := w.node.store.ListProviders(ctx)
	allowedProvs := make([]store.ProviderRecord, 0, len(providers))
	allowedProvMap := make(map[string]bool, len(providers))
	for _, pr := range providers {
		if pr.Enabled && providerAllowedOnRunner(pr, runnerID) {
			allowedProvs = append(allowedProvs, pr)
			allowedProvMap[pr.ID] = true
		}
	}

	models, _ := w.node.store.ListModels(ctx, "")
	if pID != "" || mID != "" {
		for _, m := range models {
			if len(allowedProvs) > 0 && !allowedProvMap[m.ProviderID] {
				continue
			}
			if pID != "" && m.ProviderID == pID && m.ID == mID {
				return m.ProviderID, m.ID, effort
			}
			if pID == "" && m.ID == mID {
				return m.ProviderID, m.ID, effort
			}
		}
	}

	// AllowedRunnerIDs / model fallback on Target Runner: pick this Runner's default native model.
	defProv, defMod := w.resolveRunnerDefaultNativeModel(ctx)
	return defProv, defMod, effort
}

func (w *DefaultRuntimeWiring) resolveRemoteTargetWorkDir(ctx context.Context, req protocol.TeamSpawnPayload) string {
	if trimmed := strings.TrimSpace(req.TargetWorkDir); trimmed != "" {
		return trimmed
	}
	if reqNorm := NormalizeGitRemoteURL(req.RepoRemoteURL); reqNorm != "" {
		prof := w.node.probeOrCachedEnvironment(ctx)
		if prof != nil {
			for _, repo := range prof.KnownRepos {
				if NormalizeGitRemoteURL(repo.RemoteURL) == reqNorm && strings.TrimSpace(repo.Path) != "" {
					return repo.Path
				}
			}
		}
	}
	return w.node.cfg.WorkspaceDefault
}

func (w *DefaultRuntimeWiring) checkoutRemoteSyncSpec(ctx context.Context, spec *protocol.TeamSyncSpec) (slotDir string, release func(), err error) {
	if w.team == nil || w.team.slotPool == nil {
		return "", nil, fmt.Errorf("target runner slot pool is not initialized")
	}
	slotDir, release, err = w.team.slotPool.Acquire(spec.RepoHash)
	if err != nil {
		return "", nil, err
	}
	cleanupOnErr := true
	defer func() {
		if cleanupOnErr && release != nil {
			release()
		}
	}()

	switch spec.Mode {
	case "git_snapshot":
		tmpFile, err := os.CreateTemp("", "nex-dl-bnd-*.bundle")
		if err != nil {
			return "", nil, err
		}
		tmpPath := tmpFile.Name()
		_ = tmpFile.Close()
		defer os.Remove(tmpPath)

		if err := w.node.DownloadTeamBundle(ctx, spec.BundleID, tmpPath); err != nil {
			return "", nil, err
		}
		if err := w.team.slotPool.CheckoutGitBundle(ctx, slotDir, tmpPath, spec.CommitSHA, spec.BranchRef, spec.PreserveCache); err != nil {
			return "", nil, err
		}
		cleanupOnErr = false
		return slotDir, release, nil

	case "files_cas":
		tmpFile, err := os.CreateTemp("", "nex-dl-cas-*.tar.gz")
		if err != nil {
			return "", nil, err
		}
		tmpPath := tmpFile.Name()
		_ = tmpFile.Close()
		defer os.Remove(tmpPath)

		if err := w.node.DownloadTeamBundle(ctx, spec.BundleID, tmpPath); err != nil {
			return "", nil, err
		}
		if err := workspacesync.ExtractFilesArchive(ctx, tmpPath, slotDir, spec.PreserveCache); err != nil {
			return "", nil, err
		}
		cleanupOnErr = false
		return slotDir, release, nil

	case "git_branch":
		if _, err := os.Stat(filepath.Join(slotDir, ".git")); err != nil {
			if out, err := exec.CommandContext(ctx, "git", "init", "-q", slotDir).CombinedOutput(); err != nil {
				return "", nil, fmt.Errorf("git init slot: %v (%s)", err, strings.TrimSpace(string(out)))
			}
		}
		if out, err := exec.CommandContext(ctx, "git", "-C", slotDir, "fetch", "--force", spec.RepoRemoteURL, spec.BranchRef).CombinedOutput(); err != nil {
			return "", nil, fmt.Errorf("git fetch %s: %v (%s)", spec.BranchRef, err, strings.TrimSpace(string(out)))
		}
		if out, err := exec.CommandContext(ctx, "git", "-C", slotDir, "checkout", "--detach", "--force", "FETCH_HEAD").CombinedOutput(); err != nil {
			return "", nil, fmt.Errorf("git checkout FETCH_HEAD: %v (%s)", err, strings.TrimSpace(string(out)))
		}
		cleanupOnErr = false
		return slotDir, release, nil

	default:
		return "", nil, fmt.Errorf("unsupported sync_spec mode %q", spec.Mode)
	}
}

func (w *DefaultRuntimeWiring) killSessionProcessTree(sessionID string) {
	if w == nil || w.node == nil || sessionID == "" {
		return
	}
	w.node.mu.Lock()
	var bgMgr *tools.BackgroundTaskManager
	if w.node.sessionBgTasks != nil {
		bgMgr = w.node.sessionBgTasks[sessionID]
		delete(w.node.sessionBgTasks, sessionID)
	}
	w.node.mu.Unlock()
	if bgMgr != nil {
		bgMgr.StopAll()
	}
}

func (w *DefaultRuntimeWiring) handleIncomingTeamSpawn(ctx context.Context, env protocol.Envelope) {
	var req protocol.TeamSpawnPayload
	if err := json.Unmarshal(env.Payload, &req); err != nil {
		ack, _ := protocol.NewEnvelope(protocol.TypeTeamSpawnAck, protocol.TeamSpawnAckPayload{
			Status: "rejected",
			Error:  "invalid team.spawn payload: " + err.Error(),
		})
		ack.ReplyTo = env.ID
		_ = w.node.sendEnvelope(ctx, ack)
		return
	}
	if req.ParentDepth >= 1 {
		ack, _ := protocol.NewEnvelope(protocol.TypeTeamSpawnAck, protocol.TeamSpawnAckPayload{
			TaskID: req.TaskID,
			Status: "rejected",
			Error:  "cross-runner subagent nesting is disabled at depth >= 1",
		})
		ack.ReplyTo = env.ID
		_ = w.node.sendEnvelope(ctx, ack)
		return
	}

	agentType := strings.ToLower(strings.TrimSpace(req.AgentType))
	if agentType == "" {
		agentType = "worker"
	}
	readOnly := agentType == "explore" || agentType == "reviewer" || agentType == "researcher" || agentType == "plan" ||
		strings.EqualFold(strings.TrimSpace(req.PermissionMode), string(agent.PermissionReadOnly))

	permMode := agent.PermissionInteractive
	if readOnly {
		permMode = agent.PermissionReadOnly
	} else if trimmedPM := strings.TrimSpace(req.PermissionMode); trimmedPM != "" {
		permMode = agent.PermissionMode(trimmedPM)
	}

	effectiveDir := w.resolveRemoteTargetWorkDir(ctx, req)
	var slotRelease func()
	if req.SyncSpec != nil && req.SyncSpec.Mode != "" && req.SyncSpec.Mode != "none" {
		slotDir, rel, syncErr := w.checkoutRemoteSyncSpec(ctx, req.SyncSpec)
		if syncErr != nil {
			ack, _ := protocol.NewEnvelope(protocol.TypeTeamSpawnAck, protocol.TeamSpawnAckPayload{
				TaskID: req.TaskID,
				Status: "rejected",
				Error:  "workspace sync failed: " + syncErr.Error(),
			})
			ack.ReplyTo = env.ID
			_ = w.node.sendEnvelope(ctx, ack)
			return
		}
		effectiveDir = slotDir
		slotRelease = rel
	}
	if slotRelease != nil {
		defer slotRelease()
	}

	provID, modelID, effort := w.resolveRemoteSubagentModel(ctx, agentType, req.Model)
	childSessionID := "sess_rsub_" + uuid.NewString()[:8]

	_, _ = w.node.store.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID:               childSessionID,
		RunnerID:         w.node.cfg.RunnerID,
		ParentSessionID:  req.ParentSessionID,
		ParentToolCallID: req.ParentToolCallID,
		Depth:            req.ParentDepth + 1,
		Title:            fmt.Sprintf("[remote:%s] %s", agentType, truncateStr(req.Prompt, 36)),
		WorkspacePath:    effectiveDir,
		AgentProfileSlug: agentType,
		ProviderID:       provID,
		ModelID:          modelID,
		ThinkingEffort:   effort,
		PermissionMode:   string(permMode),
		Status:           "running",
	})

	if w.team != nil {
		w.team.mu.Lock()
		w.team.inboundActive[childSessionID] = true
		w.team.mu.Unlock()
		defer func() {
			w.team.mu.Lock()
			delete(w.team.inboundActive, childSessionID)
			w.team.mu.Unlock()
		}()
	}

	ack, _ := protocol.NewEnvelope(protocol.TypeTeamSpawnAck, protocol.TeamSpawnAckPayload{
		TaskID:           req.TaskID,
		ChildSessionID:   childSessionID,
		EffectiveWorkDir: effectiveDir,
		Status:           "accepted",
	})
	ack.ReplyTo = env.ID
	_ = w.node.sendEnvelope(ctx, ack)

	start := time.Now()
	msg, runErr := w.node.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID:        childSessionID,
		RunnerID:         w.node.cfg.RunnerID,
		WorkspacePath:    effectiveDir,
		AgentProfileSlug: agentType,
		ProviderID:       provID,
		ModelID:          modelID,
		ThinkingEffort:   ai.ThinkingEffort(effort),
		PermissionMode:   string(permMode),
		Text:             req.Prompt,
	}, "subagent", w.node.IsOnline())

	// Ensure no background subprocesses keep file handles open inside the persistent build slot.
	w.killSessionProcessTree(childSessionID)

	outText := ""
	if msg != nil {
		outText = msg.PlainText()
	}
	resPayload := protocol.TeamResultPayload{
		TaskID:          req.TaskID,
		ParentSessionID: req.ParentSessionID,
		ChildSessionID:  childSessionID,
		TargetRunnerID:  w.node.cfg.RunnerID,
		Status:          "completed",
		Output:          outText,
		Artifacts:       w.team.takeSessionArtifacts(childSessionID),
		DurationMS:      time.Since(start).Milliseconds(),
	}

	// Compute unified patch back to source if this write-capable git_snapshot task edited code.
	if runErr == nil && !readOnly && req.SyncSpec != nil && req.SyncSpec.Mode == "git_snapshot" {
		if diffText, fc, add, del, pErr := workspacesync.GeneratePatch(context.Background(), effectiveDir, req.SyncSpec.CommitSHA); pErr == nil && fc > 0 && diffText != "" {
			if patchTmp, tErr := os.CreateTemp("", "nex-team-patch-*.diff"); tErr == nil {
				pPath := patchTmp.Name()
				_, _ = patchTmp.WriteString(diffText)
				_ = patchTmp.Close()
				if patchID, _, _, uErr := w.node.UploadTeamBundle(context.Background(), pPath, childSessionID+".patch", childSessionID); uErr == nil {
					resPayload.PatchRef = &protocol.TeamPatchRef{
						PatchID:      patchID,
						FilesChanged: fc,
						Additions:    add,
						Deletions:    del,
						DiffPreview:  workspacesync.TruncateDiffPreview(diffText),
					}
				}
				_ = os.Remove(pPath)
			}
		}
	}

	if runErr != nil {
		resPayload.Error = runErr.Error()
		if ctx.Err() != nil || strings.Contains(strings.ToLower(runErr.Error()), "cancel") {
			resPayload.Status = "aborted"
		} else {
			resPayload.Status = "failed"
		}
	}
	resEnv, _ := protocol.NewEnvelope(protocol.TypeTeamResult, resPayload)
	_ = w.node.sendEnvelope(context.Background(), resEnv)
}

func (w *DefaultRuntimeWiring) handleIncomingTeamSteer(ctx context.Context, env protocol.Envelope) {
	var steer protocol.TeamSteerPayload
	if err := json.Unmarshal(env.Payload, &steer); err != nil || strings.TrimSpace(steer.Message) == "" {
		return
	}
	sid := strings.TrimSpace(steer.ChildSessionID)
	if sid == "" {
		sid = env.SessionID
	}
	if sid == "" {
		return
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		w.node.mu.Lock()
		as := w.node.activeSessions[sid]
		w.node.mu.Unlock()
		if as != nil && as.loop != nil {
			as.loop.Steer(ai.NewUserTextMessage(steer.Message))
			return
		}
		stillStarting := false
		if w.team != nil {
			w.team.mu.Lock()
			stillStarting = w.team.inboundActive[sid]
			w.team.mu.Unlock()
		}
		if !stillStarting || time.Now().After(deadline) || ctx.Err() != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Fallback if remote child finished before steer arrived: continue session and send fresh result.
	if sess, err := w.node.store.GetSession(ctx, sid); err == nil && sess != nil && !w.node.IsDraining() {
		go func(rec store.SessionRecord) {
			start := time.Now()
			msg, runErr := w.node.ExecutePrompt(context.Background(), protocol.PromptPayload{
				SessionID:        rec.ID,
				RunnerID:         w.node.cfg.RunnerID,
				WorkspacePath:    rec.WorkspacePath,
				AgentProfileSlug: rec.AgentProfileSlug,
				ProviderID:       rec.ProviderID,
				ModelID:          rec.ModelID,
				ThinkingEffort:   ai.ThinkingEffort(rec.ThinkingEffort),
				PermissionMode:   rec.PermissionMode,
				Text:             steer.Message,
			}, "subagent", w.node.IsOnline())
			w.killSessionProcessTree(rec.ID)
			outText := ""
			if msg != nil {
				outText = msg.PlainText()
			}
			res := protocol.TeamResultPayload{
				TaskID:          steer.TaskID,
				ParentSessionID: rec.ParentSessionID,
				ChildSessionID:  rec.ID,
				TargetRunnerID:  w.node.cfg.RunnerID,
				Status:          "completed",
				Output:          outText,
				Artifacts:       w.team.takeSessionArtifacts(rec.ID),
				DurationMS:      time.Since(start).Milliseconds(),
			}
			if runErr != nil {
				res.Status = "failed"
				res.Error = runErr.Error()
			}
			resEnv, _ := protocol.NewEnvelope(protocol.TypeTeamResult, res)
			_ = w.node.sendEnvelope(context.Background(), resEnv)
		}(*sess)
	}
}

func (w *DefaultRuntimeWiring) handleIncomingTeamProgress(env protocol.Envelope) {
	var prog protocol.TeamProgressPayload
	if json.Unmarshal(env.Payload, &prog) != nil || w.team == nil {
		return
	}
	w.team.mu.Lock()
	task := w.team.outbound[prog.TaskID]
	w.team.mu.Unlock()
	if task != nil && task.onProgress != nil {
		task.onProgress(prog.Message)
	}
}

func (w *DefaultRuntimeWiring) handleIncomingTeamResult(env protocol.Envelope) {
	var res protocol.TeamResultPayload
	if json.Unmarshal(env.Payload, &res) != nil || w.team == nil {
		return
	}
	w.team.mu.Lock()
	task := w.team.outbound[res.TaskID]
	delete(w.team.outbound, res.TaskID)
	w.team.mu.Unlock()
	if task != nil && task.onDone != nil {
		var err error
		if res.Error != "" {
			err = fmt.Errorf("%s", res.Error)
		} else if res.Status == "failed" || res.Status == "aborted" {
			err = fmt.Errorf("remote subagent %s", res.Status)
		}
		finalOut := formatRemoteTeamOutput(res)
		task.onDone(finalOut, err)
	}
}

func formatRemoteTeamOutput(res protocol.TeamResultPayload) string {
	var sb strings.Builder
	sb.WriteString(res.Output)
	if len(res.Artifacts) > 0 {
		if sb.Len() > 0 && !strings.HasSuffix(sb.String(), "\n") {
			sb.WriteString("\n")
		}
		sb.WriteString("\n[Remote Artifacts]\n")
		b, _ := json.MarshalIndent(res.Artifacts, "", "  ")
		sb.Write(b)
		sb.WriteString("\n")
	}
	if res.PatchRef != nil {
		if sb.Len() > 0 && !strings.HasSuffix(sb.String(), "\n") {
			sb.WriteString("\n")
		}
		fmt.Fprintf(&sb, "\n[Remote Patch %s: %d file(s), +%d/-%d]\n",
			res.PatchRef.PatchID, res.PatchRef.FilesChanged, res.PatchRef.Additions, res.PatchRef.Deletions)
		if strings.TrimSpace(res.PatchRef.DiffPreview) != "" {
			sb.WriteString("```diff\n")
			sb.WriteString(res.PatchRef.DiffPreview)
			if !strings.HasSuffix(res.PatchRef.DiffPreview, "\n") {
				sb.WriteString("\n")
			}
			sb.WriteString("```\n")
		}
	}
	return sb.String()
}
