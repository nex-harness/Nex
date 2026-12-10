package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/subagent"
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
	mu            sync.Mutex
	outbound      map[string]*outboundTeamTask
	inboundActive map[string]bool
}

func newTeamCoordinator() *teamCoordinator {
	return &teamCoordinator{
		outbound:      make(map[string]*outboundTeamTask),
		inboundActive: make(map[string]bool),
	}
}

func (w *DefaultRuntimeWiring) LocalRunnerID() string {
	if w == nil || w.node == nil {
		return ""
	}
	return w.node.cfg.RunnerID
}

func (w *DefaultRuntimeWiring) ListRunners(ctx context.Context, workDir string) (string, error) {
	if w == nil || w.node == nil || !w.node.IsOnline() {
		return "", fmt.Errorf("runner is offline; cannot discover remote runners")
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
		return "", err
	}
	resp, err := w.node.CallServerRPC(ctx, env, 10*time.Second)
	if err != nil {
		return "", fmt.Errorf("list_runners RPC failed: %w", err)
	}
	var out protocol.TeamRunnersResultPayload
	if err := json.Unmarshal(resp.Payload, &out); err != nil {
		return "", fmt.Errorf("invalid list_runners response: %w", err)
	}
	if out.Error != "" {
		return "", fmt.Errorf("%s", out.Error)
	}
	b, err := json.MarshalIndent(map[string]any{
		"self_runner_id": w.node.cfg.RunnerID,
		"runners":        out.Runners,
	}, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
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
		w.team = newTeamCoordinator()
	}

	taskID := "task_" + uuid.NewString()[:12]
	permMode := strings.TrimSpace(req.PermissionMode)
	if permMode == "" {
		if sess, err := w.node.store.GetSession(ctx, req.ParentSessionID); err == nil && sess != nil {
			permMode = sess.PermissionMode
		}
	}
	repoURL := ""
	if strings.TrimSpace(req.WorkDir) != "" && isGitDir(req.WorkDir) {
		raw, _ := runProbeCommand(ctx, req.WorkDir, "git", "config", "--get", "remote.origin.url")
		repoURL = SanitizeGitRemoteURL(raw)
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
		SyncMode:         req.SyncMode,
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

	ackEnv, err := w.node.CallServerRPC(ctx, spawnEnv, 15*time.Second)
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
	effort := ""
	if matchedProfile != nil {
		effort = strings.TrimSpace(matchedProfile.ThinkingEffort)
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
	pID, mID := parseModelRef(rawRef)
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

	// AllowedRunnerIDs / model fallback on Target Runner: pick first enabled provider/model available locally.
	for _, pr := range allowedProvs {
		for _, m := range models {
			if m.ProviderID == pr.ID {
				return pr.ID, m.ID, effort
			}
		}
		return pr.ID, "", effort
	}
	return "", "", effort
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
		DurationMS:      time.Since(start).Milliseconds(),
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
		task.onDone(res.Output, err)
	}
}
