package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/acp"
	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/appplugin"
	"github.com/nex-harness/nex/pkg/harness/computer"
	"github.com/nex-harness/nex/pkg/harness/prompts"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/harness/workflow"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/skills"
	"github.com/nex-harness/nex/pkg/store"
)

type runnerApprover struct {
	node      *Node
	sessionID string
	hasUI     bool
}

type pendingToolApproval struct {
	sessionID string
	reply     chan protocol.ApprovalResolvePayload
}

func (ra *runnerApprover) emit(ev agent.Event) {
	payload, _ := json.Marshal(ev)
	ra.node.recordAndEmitSessionEvent(context.Background(), ra.sessionID, ev.TurnIdx, string(ev.Type), payload, nil)
}

func (ra *runnerApprover) RequestApproval(ctx context.Context, req agent.ApprovalRequest) (bool, string, error) {
	return agent.RequestToolApproval(ctx, ra, req, 0, ra.emit)
}

func (ra *runnerApprover) RequestApprovalDecision(ctx context.Context, req agent.ApprovalRequest) (agent.ApprovalDecision, error) {
	return agent.RequestToolApprovalDecision(ctx, ra, req, 0, ra.emit)
}

func (ra *runnerApprover) RequestApprovalWhenReady(ctx context.Context, req agent.ApprovalRequest, publish func(bool)) (agent.ApprovalDecision, error) {
	if !ra.hasUI || !ra.node.IsOnline() {
		return agent.ApprovalDecision{Reason: "permission denied: runner is in headless/offline mode"}, nil
	}
	ch := make(chan protocol.ApprovalResolvePayload, 1)
	n := ra.node
	n.mu.Lock()
	run := n.activeSessions[ra.sessionID]
	n.pendingApproval[req.ApprovalID] = pendingToolApproval{sessionID: ra.sessionID, reply: ch}
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		delete(n.pendingApproval, req.ApprovalID)
		n.mu.Unlock()
	}()

	canSwitch := run != nil && run.loop != nil && run.loop.PermissionMode() == agent.PermissionInteractive
	if canSwitch {
		_, acp := run.loop.(*acpRun)
		canSwitch = !acp
	}
	publish(canSwitch)
	select {
	case res := <-ch:
		if err := ctx.Err(); err != nil {
			return agent.ApprovalDecision{Reason: "approval canceled"}, err
		}
		// Only the run consuming the matching reply may change its permissions.
		if res.Approved && res.SwitchToFullAccess && canSwitch {
			n.mu.Lock()
			active := n.activeSessions[ra.sessionID] == run && run.loop.PermissionMode() == agent.PermissionInteractive
			if active {
				run.loop.SetPermissionMode(agent.PermissionFullAccess)
			}
			n.mu.Unlock()
			if active {
				n.setStoredSessionPermissionMode(ra.sessionID, string(agent.PermissionFullAccess))
				ra.emit(agent.Event{Type: agent.EventPermissionModeChanged, ApprovalID: req.ApprovalID, PermissionMode: string(agent.PermissionFullAccess)})
			}
		}
		return agent.ApprovalDecision{
			Approved:         res.Approved,
			Reason:           res.Reason,
			ApproveDirectory: res.ApproveDirectory && !res.SwitchToFullAccess,
			ApproveScope:     res.ApproveScope && !res.SwitchToFullAccess && !res.ApproveDirectory,
		}, nil
	case <-ctx.Done():
		return agent.ApprovalDecision{Reason: "approval canceled"}, ctx.Err()
	}
}

// RequestUIPrompt sends a remote declarative ctx.ui prompt (select/confirm/input) to connected clients.
func (n *Node) RequestUIPrompt(ctx context.Context, sessionID string, req protocol.UIPromptRequestPayload) (protocol.UIResolvePayload, error) {
	if !n.IsOnline() {
		return protocol.UIResolvePayload{Canceled: true, Value: req.DefaultValue}, nil
	}
	if req.RequestID == "" {
		req.RequestID = "uip_" + uuid.NewString()
	}
	ch := make(chan protocol.UIResolvePayload, 1)
	n.mu.Lock()
	n.pendingUI[req.RequestID] = ch
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		delete(n.pendingUI, req.RequestID)
		n.mu.Unlock()
	}()

	payloadBytes, _ := json.Marshal(map[string]any{
		"type":      agent.EventUIPromptRequested,
		"ui_prompt": req,
	})
	n.recordAndEmitSessionEvent(ctx, sessionID, 0, string(agent.EventUIPromptRequested), payloadBytes, nil)

	select {
	case res := <-ch:
		resolvedBytes, _ := json.Marshal(map[string]any{
			"type":       agent.EventUIPromptResolved,
			"request_id": req.RequestID,
			"canceled":   res.Canceled,
		})
		if n.IsOnline() {
			n.recordAndEmitSessionEvent(ctx, sessionID, 0, string(agent.EventUIPromptResolved), resolvedBytes, nil)
		}
		return res, nil
	case <-ctx.Done():
		resolvedBytes, _ := json.Marshal(map[string]any{
			"type":       agent.EventUIPromptResolved,
			"request_id": req.RequestID,
			"canceled":   true,
		})
		if n.IsOnline() {
			n.recordAndEmitSessionEvent(context.Background(), sessionID, 0, string(agent.EventUIPromptResolved), resolvedBytes, nil)
		}
		return protocol.UIResolvePayload{Canceled: true}, ctx.Err()
	}
}

// EmitUIStatus publishes a plugin ctx.ui.setStatus or setWidget update to the session stream.
func (n *Node) EmitUIStatus(ctx context.Context, sessionID, key, badge string, widget any) {
	payloadBytes, _ := json.Marshal(map[string]any{
		"type":   agent.EventUIStatusUpdated,
		"key":    key,
		"badge":  badge,
		"widget": widget,
	})
	n.recordAndEmitSessionEvent(ctx, sessionID, 0, string(agent.EventUIStatusUpdated), payloadBytes, nil)
}

func (n *Node) recordAndEmitSessionEvent(ctx context.Context, sessionID string, turnIdx int, evType string, payload json.RawMessage, blobHashes []string) {
	// Persistence rule: transient streaming deltas are emitted live over WS only, never stored in SQLite/Outbox!
	if evType == string(agent.EventMessageUpdate) || evType == string(agent.EventToolExecutionUpdate) {
		if !n.IsOnline() {
			return
		}
		transient := store.SessionEvent{
			SessionID: sessionID,
			TurnIdx:   turnIdx,
			EventType: evType,
			Payload:   payload,
			CreatedAt: time.Now().UnixMilli(),
		}
		env, _ := protocol.NewEnvelope(protocol.TypeSessionEvent, transient)
		env.SessionID = sessionID
		env.RunnerID = n.cfg.RunnerID
		_ = n.sendEnvelope(ctx, env)
		return
	}

	n.outboxMu.Lock()
	defer n.outboxMu.Unlock()
	saved, err := n.store.AppendSessionEvent(ctx, store.SessionEvent{
		SessionID:  sessionID,
		TurnIdx:    turnIdx,
		EventType:  evType,
		Payload:    payload,
		BlobHashes: blobHashes,
	}, true)
	if err != nil || !n.IsOnline() {
		return
	}
	env, _ := protocol.NewEnvelope(protocol.TypeSessionEvent, saved)
	env.SessionID = saved.SessionID
	env.RunnerID = n.cfg.RunnerID
	env.OutboxID = saved.OutboxID
	env.Seq = saved.Seq
	_ = n.sendEnvelope(ctx, env) // retained until outbox.ack, including on write errors
}

func (n *Node) resolveProviderAndModel(ctx context.Context, provID, modelID string) (ai.Provider, string, string, ai.ModelMeta, error) {
	if n.cfg.ProviderOverride != nil {
		if provID == "" {
			provID = "anthropic"
		}
		if modelID == "" {
			modelID = "claude-sonnet-4-5"
		}
		m, err := n.store.GetModel(ctx, provID, modelID)
		meta := ai.ModelMeta{ID: modelID, ProviderID: provID, ContextWindow: 200000}
		if err == nil && m != nil {
			meta = *m
		}
		return n.cfg.ProviderOverride, provID, modelID, meta, nil
	}

	provs, _ := n.store.ListProviders(ctx)
	var chosenProv *store.ProviderRecord
	for i := range provs {
		if provID != "" && provs[i].ID == provID {
			chosenProv = &provs[i]
			break
		}
		if provID == "" && provs[i].Enabled {
			chosenProv = &provs[i]
			if provs[i].APIKey != "" {
				break
			}
		}
	}
	if chosenProv == nil {
		return nil, "", "", ai.ModelMeta{}, fmt.Errorf("runner: no enabled LLM provider found (requested %q)", provID)
	}

	apiKey := chosenProv.APIKey
	if apiKey == "" {
		if chosenProv.Driver == ai.DriverAnthropic {
			apiKey = os.Getenv("ANTHROPIC_API_KEY")
		} else {
			apiKey = os.Getenv("OPENAI_API_KEY")
		}
	}

	if modelID == "" {
		mods, _ := n.store.ListModels(ctx, chosenProv.ID)
		if len(mods) > 0 {
			modelID = mods[0].ID
		} else if chosenProv.Driver == ai.DriverAnthropic {
			modelID = "claude-sonnet-4-5"
		} else {
			modelID = "gpt-5-codex"
		}
	}

	var meta ai.ModelMeta
	if m, err := n.store.GetModel(ctx, chosenProv.ID, modelID); err == nil && m != nil {
		meta = *m
	} else {
		meta = ai.ModelMeta{ID: modelID, ProviderID: chosenProv.ID, ContextWindow: 200000, MaxOutputTokens: 16384}
	}
	if len(meta.ReasoningLevels) == 0 {
		meta.ReasoningLevels = ai.DefaultReasoningLevels(meta)
	}

	streamClient := n.streamHC
	if streamClient == nil {
		streamClient = n.hc
	}
	baseURL := resolveProviderBaseURL(*chosenProv, n.cfg.ServerWSURL)
	var extraHeaders map[string]string
	var proxyURL string
	if chosenProv.ProxyMode != "server_proxy" {
		extraHeaders = chosenProv.ExtraHeaders
		proxyURL = chosenProv.ProxyURL
	}
	p, err := ai.NewProviderWithOptions(ai.ProviderOptions{
		Driver:       chosenProv.Driver,
		BaseURL:      baseURL,
		APIKey:       apiKey,
		HTTPClient:   streamClient,
		ExtraHeaders: extraHeaders,
		ProxyURL:     proxyURL,
	})
	if err != nil {
		return nil, "", "", ai.ModelMeta{}, err
	}
	return p, chosenProv.ID, modelID, meta, nil
}

func (n *Node) resolveTurnLimits(ctx context.Context) protocol.TurnLimitsConfigSync {
	n.mu.Lock()
	synced := n.turnLimitsCfg
	n.mu.Unlock()
	if synced != nil {
		return *synced
	}
	if n.store != nil {
		if prefs, err := n.store.GetUserPreferences(ctx); err == nil {
			return protocol.TurnLimitsConfigSync{
				ChatMaxTurns:     prefs.ChatMaxTurns,
				SubagentMaxTurns: prefs.SubagentMaxTurns,
				CronMaxTurns:     prefs.CronMaxTurns,
			}
		}
	}
	def := store.DefaultUserPreferences()
	return protocol.TurnLimitsConfigSync{
		ChatMaxTurns:     def.ChatMaxTurns,
		SubagentMaxTurns: def.SubagentMaxTurns,
		CronMaxTurns:     def.CronMaxTurns,
	}
}

func (n *Node) resolveGoalConfig(ctx context.Context, fallbackProv ai.Provider, fallbackModel string) agent.GoalConfig {
	n.mu.Lock()
	synced := n.goalCfg
	n.mu.Unlock()

	if synced.MaxRounds == 0 && synced.MaxTurnsPerRound == 0 && synced.MaxConsecutiveNoProgress == 0 &&
		synced.VerifierProviderID == "" && synced.VerifierModelID == "" && n.store != nil {
		if prefs, err := n.store.GetUserPreferences(ctx); err == nil {
			synced = protocol.GoalConfigSync{
				MaxRounds:                prefs.GoalMaxRounds,
				MaxTurnsPerRound:         prefs.GoalMaxTurnsPerRound,
				MaxConsecutiveNoProgress: prefs.GoalMaxConsecutiveNoProgress,
				VerifierProviderID:       prefs.GoalVerifierProviderID,
				VerifierModelID:          prefs.GoalVerifierModelID,
			}
		}
	}

	cfg := agent.NormalizeGoalConfig(agent.GoalConfig{
		MaxRounds:                synced.MaxRounds,
		MaxTurnsPerRound:         synced.MaxTurnsPerRound,
		MaxConsecutiveNoProgress: synced.MaxConsecutiveNoProgress,
		VerifierProvider:         fallbackProv,
		VerifierModel:            fallbackModel,
	})

	if synced.VerifierProviderID != "" || synced.VerifierModelID != "" {
		if n.cfg.ProviderOverride == nil {
			if vp, _, vm, _, err := n.resolveProviderAndModel(ctx, synced.VerifierProviderID, synced.VerifierModelID); err == nil && vp != nil {
				cfg.VerifierProvider = vp
				cfg.VerifierModel = vm
			}
		} else if synced.VerifierModelID != "" {
			cfg.VerifierModel = synced.VerifierModelID
		}
	}
	return cfg
}

type slashCommandExecutor interface {
	HasCommand(name string) bool
	ExecuteCommand(ctx context.Context, name, args string) error
}

func parseSlashCommand(raw string) (name, args string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "/") || len(trimmed) < 2 {
		return "", "", false
	}
	rest := trimmed[1:]
	idx := strings.IndexAny(rest, " \t\n\r")
	if idx < 0 {
		return strings.TrimSpace(rest), "", true
	}
	return strings.TrimSpace(rest[:idx]), strings.TrimSpace(rest[idx+1:]), true
}

// ExecutePrompt runs a full Agent Loop turn cycle for a chat prompt, subagent task, or autonomous cron job.
func (n *Node) ExecutePrompt(
	parentCtx context.Context,
	p protocol.PromptPayload,
	triggerSource string,
	hasUI bool,
) (*ai.Message, error) {
	if p.SessionID == "" {
		p.SessionID = "sess_" + uuid.NewString()
	}
	parentCtx, release, err := n.acquirePrompt(parentCtx, p.SessionID)
	if err != nil {
		return nil, err
	}
	defer release()
	workDir := p.WorkspacePath
	if workDir == "" {
		workDir = n.cfg.WorkspaceDefault
	}
	sessRec, lookupErr := n.store.GetSession(parentCtx, p.SessionID)

	// An explicit mode on the prompt always wins. When the prompt carries none (cron,
	// background wake-ups, legacy clients) keep the mode already stored on the session
	// instead of silently downgrading it to the interactive default.
	permMode := agent.PermissionMode(strings.TrimSpace(p.PermissionMode))
	if permMode == "" && sessRec != nil {
		permMode = agent.PermissionMode(strings.TrimSpace(sessRec.PermissionMode))
	}
	if permMode == "" {
		if hasUI {
			permMode = agent.PermissionInteractive
		} else {
			permMode = agent.PermissionAutonomous
		}
	}

	if strings.HasPrefix(p.ProviderID, "acp:") || (sessRec != nil && strings.HasPrefix(sessRec.ProviderID, "acp:")) {
		return n.executeACPPrompt(parentCtx, p, workDir, triggerSource, hasUI, sessRec, lookupErr)
	}

	// If a worktree bound to this session was deleted externally on disk before this turn,
	// gracefully fall back to the parent repository path and notify Server/UI.
	if workDir != "" {
		if _, statErr := os.Stat(workDir); os.IsNotExist(statErr) {
			effectiveWTID := strings.TrimSpace(p.WorktreeID)
			if effectiveWTID == "" && sessRec != nil {
				effectiveWTID = strings.TrimSpace(sessRec.WorktreeID)
			}
			fallbackProj := strings.TrimSpace(p.ProjectPath)
			if fallbackProj == "" && sessRec != nil {
				fallbackProj = strings.TrimSpace(sessRec.ProjectPath)
			}
			if effectiveWTID != "" && fallbackProj != "" {
				if info, pErr := os.Stat(fallbackProj); pErr == nil && info.IsDir() {
					if n.cfg.Worktree != nil {
						n.cfg.Worktree.SyncWorktree(parentCtx, effectiveWTID, workDir, fallbackProj)
					} else {
						n.emitWorktreeRemoved(effectiveWTID)
					}
					workDir = fallbackProj
					p.WorkspacePath = fallbackProj
					p.WorktreeID = ""
					p.ProjectPath = fallbackProj
					if sessRec != nil {
						if bound, bErr := n.store.BindSessionWorktree(parentCtx, sessRec.ID, "", fallbackProj, fallbackProj); bErr == nil && bound != nil {
							sessRec = bound
						} else {
							sessRec.WorktreeID = ""
							sessRec.WorkspacePath = fallbackProj
							sessRec.ProjectPath = fallbackProj
						}
					}
					n.emitSessionUpdated(p.SessionID, "", fallbackProj, fallbackProj)
				}
			}
		}
	}

	prov, provID, modelID, modelMeta, err := n.resolveProviderAndModel(parentCtx, p.ProviderID, p.ModelID)
	if err != nil {
		if p.SessionID != "" {
			var blocks []ai.ContentBlock
			if strings.TrimSpace(p.Text) != "" {
				blocks = append(blocks, ai.TextBlock(p.Text))
			}
			blocks = append(blocks, p.Images...)
			if len(blocks) > 0 {
				userMsg := ai.Message{
					Role:      ai.RoleUser,
					Content:   blocks,
					Timestamp: time.Now().UnixMilli(),
				}
				if rawUser, mErr := json.Marshal(map[string]any{
					"type":    string(agent.EventMessageEnd),
					"message": userMsg,
				}); mErr == nil {
					n.recordAndEmitSessionEvent(context.Background(), p.SessionID, 0, string(agent.EventMessageEnd), rawUser, nil)
				}
			}
			errPayload, _ := json.Marshal(map[string]any{
				"type":   string(agent.EventAgentEnd),
				"reason": "error",
				"error":  err.Error(),
			})
			n.recordAndEmitSessionEvent(context.Background(), p.SessionID, 0, string(agent.EventAgentEnd), errPayload, nil)
		}
		return nil, err
	}

	title, modelText := buildUserTurnText(p.Text)
	// displayText keeps the user-facing bubble compact (e.g. `/release`) when a prompt
	// workflow template is expanded into modelText for the model.
	displayText := ""

	if lookupErr != nil {
		created, cErr := n.store.CreateOrUpdateSession(parentCtx, store.SessionRecord{
			ID:                 p.SessionID,
			RunnerID:           n.cfg.RunnerID,
			Title:              title,
			WorkspacePath:      workDir,
			WorktreeID:         p.WorktreeID,
			ProjectPath:        p.ProjectPath,
			AgentProfileSlug:   p.AgentProfileSlug,
			ProviderID:         provID,
			ModelID:            modelID,
			ThinkingEffort:     string(p.ThinkingEffort),
			PermissionMode:     string(permMode),
			SourcePluginID:     strings.TrimSpace(p.SourcePluginID),
			ExternalKey:        strings.TrimSpace(p.ExternalKey),
			Status:             "running",
			ContextWindowLimit: modelMeta.ContextWindow,
		})
		if cErr != nil {
			if p.SessionID != "" && n.IsOnline() {
				errPayload, _ := json.Marshal(map[string]any{
					"type":   string(agent.EventAgentEnd),
					"reason": "error",
					"error":  cErr.Error(),
				})
				n.recordAndEmitSessionEvent(context.Background(), p.SessionID, 0, string(agent.EventAgentEnd), errPayload, nil)
			}
			return nil, cErr
		}
		sessRec = &created
	} else {
		sessRec.Status = "running"
		sessRec.ProviderID = provID
		sessRec.ModelID = modelID
		if modelMeta.ContextWindow > 0 {
			sessRec.ContextWindowLimit = modelMeta.ContextWindow
		}
		if p.ThinkingEffort != "" {
			sessRec.ThinkingEffort = string(p.ThinkingEffort)
		}
		if strings.TrimSpace(p.PermissionMode) != "" || strings.TrimSpace(sessRec.PermissionMode) == "" {
			sessRec.PermissionMode = string(permMode)
		}
		if sessRec.SourcePluginID == "" && strings.TrimSpace(p.SourcePluginID) != "" {
			sessRec.SourcePluginID = strings.TrimSpace(p.SourcePluginID)
		}
		if sessRec.ExternalKey == "" && strings.TrimSpace(p.ExternalKey) != "" {
			sessRec.ExternalKey = strings.TrimSpace(p.ExternalKey)
		}
		if strings.TrimSpace(p.WorkspacePath) != "" && (filepath.Clean(sessRec.WorkspacePath) != filepath.Clean(workDir) || sessRec.WorktreeID != strings.TrimSpace(p.WorktreeID)) {
			projPath := strings.TrimSpace(p.ProjectPath)
			if projPath == "" {
				projPath = sessRec.ProjectPath
			}
			if bound, bErr := n.store.BindSessionWorktree(parentCtx, sessRec.ID, strings.TrimSpace(p.WorktreeID), workDir, projPath); bErr == nil && bound != nil {
				sessRec.WorkspacePath = bound.WorkspacePath
				sessRec.WorktreeID = bound.WorktreeID
				sessRec.ProjectPath = bound.ProjectPath
			}
		}
		updated, updateErr := n.store.CreateOrUpdateSession(parentCtx, *sessRec)
		if updateErr != nil {
			return nil, updateErr
		}
		sessRec = &updated
	}

	restored, err := n.restorePrompt(parentCtx, sessRec.ID)
	if err != nil {
		sessRec.Status = "idle"
		_, _ = n.store.CreateOrUpdateSession(context.Background(), *sessRec)
		raw, _ := json.Marshal(agent.Event{Type: agent.EventAgentEnd, Reason: "error", Error: err.Error()})
		n.recordAndEmitSessionEvent(context.Background(), sessRec.ID, 0, string(agent.EventAgentEnd), raw, nil)
		return nil, fmt.Errorf("restore session history: %w", err)
	}
	history, lastObservedTokens := restored.messages, restored.tokens

	// Resolve scoped runtime CLI credentials & environment variables for this session / cron run
	sessionEnv, configuredEnvKeys := n.store.ResolveEffectiveEnv(parentCtx, n.cfg.RunnerID, workDir, triggerSource, p.CronCredentialIDs)

	isSubagent := sessRec.Depth > 0 || triggerSource == "subagent"
	subagentRole := ""
	if isSubagent {
		subagentRole = subagentRoleSlug(sessRec.AgentProfileSlug)
	}

	sessionLookup := &runnerSessionLookup{node: n}
	refReminder := tools.BuildReferencedSessionReminder(parentCtx, sessionLookup, p.Text)

	var candidateTools []tools.Tool
	if sessRec.Depth == 0 {
		bgMgr := n.getOrCreateSessionBgTasks(sessRec.ID)
		fileState := n.getOrCreateSessionFileState(sessRec.ID)
		candidateTools = tools.DefaultCodingToolsWithSessionState(bgMgr, fileState, func(taskID string) (bool, error) {
			return n.StopBackgroundTask(context.Background(), sessRec.ID, taskID, "model")
		})
	} else {
		var bgCleanup func()
		candidateTools, bgCleanup = tools.DefaultCodingToolsWithCleanup()
		defer bgCleanup()
	}
	for _, tl := range candidateTools {
		switch t := tl.(type) {
		case *tools.TodoWriteTool:
			t.Restore(restored.todos)
		case *tools.BashTool:
			t.SetExtraEnv(sessionEnv)
		case *tools.WebSearchTool:
			t.Configure(n.webSearchToolConfig(parentCtx))
		}
	}
	memStore := &runnerMemoryStore{node: n}
	candidateTools = append(candidateTools,
		tools.NewAskUserQuestionTool(&sessionUIBridge{
			node:      n,
			sessionID: sessRec.ID,
			hasUI:     hasUI,
		}),
		tools.NewReadSessionContextTool(sessionLookup, sessRec.ID),
		tools.NewListSessionsTool(sessionLookup, sessRec.ID, workDir),
		tools.NewSearchSessionsTool(sessionLookup, workDir),
		tools.NewMemorySaveTool(memStore, workDir),
		tools.NewMemoryListTool(memStore, workDir),
		tools.NewMemoryReadTool(memStore, workDir),
		tools.NewMemoryDeleteToolScoped(memStore, workDir),
	)
	var wtState *sessionWorktreeState
	if sessRec.Depth == 0 && n.cfg.Worktree != nil && n.cfg.Worktree.Config().Enabled {
		projPath := sessRec.ProjectPath
		if projPath == "" {
			projPath = workDir
		}
		wtState = &sessionWorktreeState{
			node:         n,
			sessionID:    sessRec.ID,
			worktreeID:   sessRec.WorktreeID,
			worktreePath: workDir,
			projectPath:  projPath,
		}
		candidateTools = append(candidateTools,
			newEnterWorktreeTool(wtState),
			newExitWorktreeTool(wtState),
		)
	}
	if _, _, imgErr := n.resolveImageProvider(parentCtx, ""); imgErr == nil {
		candidateTools = append(candidateTools, tools.NewGenerateImageToolWithModels(n.resolveImageProvider, n.listAvailableImageModels(parentCtx)))
	}
	if n.cfg.Browser != nil && n.cfg.Browser.Enabled() && n.IsBuiltinPluginEnabled(appplugin.BuiltinBrowserUseID, true) {
		candidateTools = append(candidateTools, n.cfg.Browser.SessionTool(sessRec.ID, workDir))
	}
	if n.IsBuiltinPluginEnabled(appplugin.BuiltinComputerUseID, true) {
		if n.cfg.DisplayManager != nil && n.cfg.DisplayManager.Enabled() && n.cfg.DisplayManager.Available() {
			candidateTools = append(candidateTools, computer.NewDisplayTool(n.cfg.DisplayManager, sessRec.ID, workDir))
		} else if n.cfg.Computer != nil && n.cfg.Computer.Enabled() {
			candidateTools = append(candidateTools, n.cfg.Computer.SessionTool(sessRec.ID, workDir))
		}
	}

	var hooks agent.Hooks
	var extCleanup func()
	var extMCPSummaryParts []string
	var extExtraSections []ai.SystemSection
	if n.cfg.Extensions != nil {
		extCtx := context.WithValue(parentCtx, sessionEnvKey{}, sessionEnv)
		extraTools, extraSecs, h, cleanupFn, extErr := n.cfg.Extensions.PrepareSession(extCtx, *sessRec, n, hasUI)
		if extErr == nil {
			candidateTools = append(candidateTools, extraTools...)
			for _, sec := range extraSecs {
				if sec.Category == agent.CatMCPTools {
					if trimmed := strings.TrimSpace(sec.Content); trimmed != "" {
						extMCPSummaryParts = append(extMCPSummaryParts, trimmed)
					}
					continue
				}
				extExtraSections = append(extExtraSections, sec)
			}
			hooks = h
			extCleanup = cleanupFn
		}
	}
	if extCleanup != nil {
		defer extCleanup()
	}

	if serverTools := n.buildServerPluginTools(parentCtx, sessRec, workDir); len(serverTools) > 0 {
		candidateTools = append(candidateTools, serverTools...)
	}
	candidateTools = n.filterToolsByAgentProfile(parentCtx, sessRec, candidateTools)

	hasCodemodeMCP := hasCodemodeExposureServers(parentCtx, n, workDir)
	sessionTools, toolSearch := partitionSessionTools(
		sessRec.ID,
		candidateTools,
		isSubagent,
		subagentRole,
		hasCodemodeMCP,
		n.deferredToolStore(),
	)

	// Build System Sections in canonical stability order (most stable -> most dynamic):
	// core -> instructions -> available_skills -> mcp_namespaces -> deferred_tools -> [extras] -> environment -> memories
	mcpSummary := strings.Join(extMCPSummaryParts, "\n\n")
	if mcpSummary == "" {
		mcpSummary = loadMCPNamespaceSummary(parentCtx, n, workDir)
	}
	deferredCatalog := ""
	if toolSearch != nil {
		deferredCatalog = toolSearch.CatalogPrompt()
	}
	sections, needsMemoryRecall := buildPromptSections(parentCtx, n, sessRec, workDir, triggerSource, configuredEnvKeys, mcpSummary, deferredCatalog, len(history) > 0)
	if needsMemoryRecall && toolSearch != nil {
		toolSearch.Promote("memory_read")
	}
	if workDir != "" && !isSubagent {
		n.checkWorkspaceAnchorsAsync(workDir)
	}
	if len(extExtraSections) > 0 {
		sections = insertSectionsBeforeVolatile(sections, extExtraSections)
	}

	runCtx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	// 30ms frame coalescer: first streaming delta flushes eagerly for snappy TTFT;
	// subsequent adjacent deltas coalesce within 30ms windows; any lifecycle/control event flushes pending first!
	var coalMu sync.Mutex
	var pendingEv *agent.Event
	var flushTimer *time.Timer
	firstDeltaSent := false

	emitRaw := func(ev agent.Event) {
		type enrichedEvent struct {
			agent.Event
			SessionMeta *store.SessionRecord `json:"session_meta,omitempty"`
		}
		var metaPtr *store.SessionRecord
		if ev.Type == agent.EventAgentStart {
			cp := *sessRec
			metaPtr = &cp
		}
		var hashes []string
		if ev.Telemetry != nil {
			if ev.Telemetry.SystemPromptBlobHash != "" {
				hashes = append(hashes, ev.Telemetry.SystemPromptBlobHash)
			}
			if ev.Telemetry.RawTraceBlobHash != "" {
				hashes = append(hashes, ev.Telemetry.RawTraceBlobHash)
			}
		}
		raw, _ := json.Marshal(enrichedEvent{Event: ev, SessionMeta: metaPtr})
		n.recordAndEmitSessionEvent(context.Background(), sessRec.ID, ev.TurnIdx, string(ev.Type), raw, hashes)
	}

	// Handle built-in `/compact [focus]` command immediately without emitting chat bubbles.
	if focus, isCompact := agent.ParseCompactCommand(p.Text); isCompact {
		defer func() {
			sessRec.Status = "idle"
			_, _ = n.store.CreateOrUpdateSession(context.Background(), *sessRec)
		}()
		emitRaw(agent.Event{Type: agent.EventAgentStart})

		toolDefs := make([]ai.ToolDefinition, 0, len(sessionTools))
		for _, tl := range sessionTools {
			toolDefs = append(toolDefs, tl.Definition())
		}

		if len(history) <= 2 {
			toks := agent.EstimateContextTokens(sections, "", toolDefs, history)
			emitRaw(agent.Event{
				Type:   agent.EventCompaction,
				Reason: "manual",
				Compaction: &agent.CompactionInfo{
					Status:         "skipped",
					Reason:         "manual",
					BeforeMessages: len(history),
					AfterMessages:  len(history),
					BeforeTokens:   toks,
					AfterTokens:    toks,
				},
			})
			emitRaw(agent.Event{Type: agent.EventAgentEnd})
			return nil, nil
		}

		beforeTokens := agent.EstimateContextTokens(sections, "", toolDefs, history)
		if lastObservedTokens > beforeTokens {
			beforeTokens = lastObservedTokens
		}
		emitRaw(agent.Event{
			Type:   agent.EventCompaction,
			Reason: "manual",
			Compaction: &agent.CompactionInfo{
				Status:         "compacting",
				Reason:         "manual",
				BeforeMessages: len(history),
				BeforeTokens:   beforeTokens,
			},
		})

		compacted, summary, cErr := agent.CompactMessages(runCtx, prov, modelID, history, focus, sessRec.ID)
		if cErr != nil {
			emitRaw(agent.Event{
				Type:   agent.EventCompaction,
				Reason: "manual",
				Error:  cErr.Error(),
				Compaction: &agent.CompactionInfo{
					Status:         "failed",
					Reason:         "manual",
					BeforeMessages: len(history),
					BeforeTokens:   beforeTokens,
					Error:          cErr.Error(),
				},
			})
			emitRaw(agent.Event{Type: agent.EventAgentEnd, Error: cErr.Error()})
			return nil, cErr
		}

		afterTokens := agent.EstimateContextTokens(sections, "", toolDefs, compacted)
		sessRec.LatestContextTokens = afterTokens
		n.clearSessionMemorySnapshot(sessRec.ID)
		var summaryMsg *ai.Message
		if len(compacted) > 0 {
			m := compacted[0]
			summaryMsg = &m
		}
		emitRaw(agent.Event{
			Type:              agent.EventCompaction,
			Reason:            "manual",
			Delta:             summary,
			Message:           summaryMsg,
			CompactedMessages: compacted,
			Compaction: &agent.CompactionInfo{
				Status:         "completed",
				Reason:         "manual",
				BeforeMessages: len(history),
				AfterMessages:  len(compacted),
				BeforeTokens:   beforeTokens,
				AfterTokens:    afterTokens,
				Summary:        summary,
			},
		})
		emitRaw(agent.Event{Type: agent.EventAgentEnd})
		return summaryMsg, nil
	}

	// Dispatch plugin-registered `/slash` commands (e.g., `/deploy-check`) or Nex Workflows
	// (built-in `/grill-me`, `/boost`, `/swarm`, or `.nex/workflows/*.{md,js,ts}`, or `/workflow <name> [args]`)
	expandedWorkflowName := ""
	if _, isGoalCmd := prompts.ParseGoalCommand(p.Text); !isGoalCmd && strings.TrimSpace(p.ResumeGoalID) == "" {
		if cmdName, cmdArgs, isSlash := parseSlashCommand(p.Text); isSlash {
			if cmdExec, ok := hooks.(slashCommandExecutor); ok && cmdExec.HasCommand(cmdName) {
				defer func() {
					sessRec.Status = "idle"
					_, _ = n.store.CreateOrUpdateSession(context.Background(), *sessRec)
				}()
				emitRaw(agent.Event{Type: agent.EventAgentStart})
				userMsg := ai.NewUserTextMessage(p.Text)
				emitRaw(agent.Event{Type: agent.EventMessageEnd, Message: &userMsg})

				cmdErr := cmdExec.ExecuteCommand(runCtx, cmdName, cmdArgs)
				replyText := fmt.Sprintf("Executed command `/%s`.", cmdName)
				if cmdErr != nil {
					replyText = fmt.Sprintf("Command `/%s` failed: %v", cmdName, cmdErr)
				}
				replyMsg := ai.Message{
					Role:      ai.RoleAssistant,
					Content:   []ai.ContentBlock{ai.TextBlock(replyText)},
					Timestamp: time.Now().UnixMilli(),
				}
				emitRaw(agent.Event{Type: agent.EventMessageEnd, Message: &replyMsg})
				emitRaw(agent.Event{Type: agent.EventAgentEnd})
				return &replyMsg, cmdErr
			}

			// Resolve `/workflow <name> [args]` or direct `/<workflow-name> [args]`
			wfName, wfArgs := cmdName, cmdArgs
			if strings.EqualFold(cmdName, "workflow") || strings.EqualFold(cmdName, "run-workflow") {
				parts := strings.SplitN(strings.TrimSpace(cmdArgs), " ", 2)
				wfName = strings.TrimSpace(parts[0])
				if len(parts) > 1 {
					wfArgs = strings.TrimSpace(parts[1])
				} else {
					wfArgs = ""
				}
			}
			var serverWfs []workflow.Definition
			if n.store != nil {
				if recs, err := n.store.ListWorkflows(runCtx); err == nil {
					for _, rec := range recs {
						if !rec.Enabled {
							continue
						}
						serverWfs = append(serverWfs, workflow.Definition{
							Name:           rec.Name,
							Title:          rec.Title,
							Description:    rec.Description,
							Kind:           workflow.Kind(rec.Kind),
							Source:         workflow.SourceServer,
							Body:           rec.Body,
							ThinkingEffort: rec.ThinkingEffort,
							PermissionMode: rec.PermissionMode,
						})
					}
				}
			}
			for _, b := range n.ListPluginBundles() {
				if !b.Enabled {
					continue
				}
				for _, wf := range b.Workflows {
					serverWfs = append(serverWfs, workflow.Definition{
						Name:           wf.Name,
						Title:          wf.Title,
						Description:    wf.Description,
						Kind:           workflow.Kind(wf.Kind),
						Source:         workflow.SourcePlugin,
						PluginID:       b.ID,
						Body:           wf.Body,
						ThinkingEffort: wf.ThinkingEffort,
						PermissionMode: wf.PermissionMode,
					})
				}
			}
			if wfDef, found := workflow.Find(workDir, serverWfs, wfName); found {
				if wfDef.Kind == workflow.KindCode {
					defer func() {
						sessRec.Status = "idle"
						_, _ = n.store.CreateOrUpdateSession(context.Background(), *sessRec)
					}()
					emitRaw(agent.Event{Type: agent.EventAgentStart})
					userMsg := ai.NewUserTextMessage(p.Text)
					emitRaw(agent.Event{Type: agent.EventMessageEnd, Message: &userMsg})

					// Keep workflow steps out of model history while reusing the normal
					// tool hooks, permissions and approval lifecycle.
					wfTools := agent.NewLoop(agent.LoopConfig{
						SessionID: sessRec.ID, WorkDir: workDir, PermissionMode: permMode,
						Tools: sessionTools, Hooks: hooks,
						Approver:       &runnerApprover{node: n, sessionID: sessRec.ID, hasUI: hasUI},
						ApprovalGrants: n.getOrCreateApprovalGrants(sessRec.ID, workDir),
						OnEvent: func(ev agent.Event) {
							if ev.Type == agent.EventApprovalRequested || ev.Type == agent.EventApprovalResolved {
								emitRaw(ev)
							}
						},
					}, nil)
					wfRes, wfErr := workflow.ExecuteCodeWorkflow(runCtx, wfDef, wfArgs, workflow.RuntimeCallbacks{
						RunBash: func(bCtx context.Context, command string) (string, error) {
							argJSON, _ := json.Marshal(map[string]any{"command": command})
							call := ai.ToolCallBlock("wf_"+uuid.NewString(), "bash", argJSON)
							res, err := wfTools.ExecuteTool(bCtx, 0, call)
							if err != nil {
								return res.Output, err
							}
							if res.IsError {
								return res.Output, fmt.Errorf("%s", res.Output)
							}
							return res.Output, nil
						},
						OnStep: func(stepEv workflow.StepEvent) {
							emitRaw(agent.Event{
								Type: agent.EventWorkflowStep,
								WorkflowStep: &agent.WorkflowStepInfo{
									WorkflowName: stepEv.WorkflowName,
									StepID:       stepEv.StepID,
									StepName:     stepEv.StepName,
									Status:       string(stepEv.Status),
									DurationMS:   stepEv.DurationMS,
									Output:       stepEv.Output,
									Error:        stepEv.Error,
								},
							})
						},
					})

					var sb strings.Builder
					if wfErr != nil {
						fmt.Fprintf(&sb, "Workflow `/%s` failed: %v", wfDef.Name, wfErr)
					} else {
						fmt.Fprintf(&sb, "Workflow `/%s` completed.", wfDef.Name)
						if wfRes != nil && strings.TrimSpace(wfRes.Output) != "" {
							fmt.Fprintf(&sb, "\n\n%s", wfRes.Output)
						}
					}
					if wfRes != nil && len(wfRes.Logs) > 0 {
						fmt.Fprintf(&sb, "\n\n**Logs:**\n```\n%s\n```", strings.Join(wfRes.Logs, "\n"))
					}
					replyMsg := ai.Message{
						Role:      ai.RoleAssistant,
						Content:   []ai.ContentBlock{ai.TextBlock(sb.String())},
						Timestamp: time.Now().UnixMilli(),
					}
					emitRaw(agent.Event{Type: agent.EventMessageEnd, Message: &replyMsg})
					emitRaw(agent.Event{Type: agent.EventAgentEnd})
					return &replyMsg, wfErr
				}

				// Prompt-based workflow: expand template and optionally override thinking_effort / permission_mode
				expandedWorkflowName = wfDef.Name
				modelText = workflow.RenderPrompt(wfDef, wfArgs)
				displayText = strings.TrimSpace(p.Text)
				if wfDef.ThinkingEffort != "" && p.ThinkingEffort == "" {
					p.ThinkingEffort = ai.ThinkingEffort(wfDef.ThinkingEffort)
				}
				if wfDef.PermissionMode != "" {
					permMode = agent.PermissionMode(wfDef.PermissionMode)
				}
			}
		}
	}

	flushPendingLocked := func() {
		if flushTimer != nil {
			flushTimer.Stop()
			flushTimer = nil
		}
		if pendingEv != nil {
			evToEmit := *pendingEv
			pendingEv = nil
			emitRaw(evToEmit)
		}
	}

	defer func() {
		coalMu.Lock()
		flushPendingLocked()
		coalMu.Unlock()
	}()

	goalObjective, isGoal := prompts.ParseGoalCommand(p.Text)
	isGoalResume := false
	if !isGoal && strings.TrimSpace(p.ResumeGoalID) != "" && strings.TrimSpace(p.ResumeObjective) != "" {
		isGoal = true
		isGoalResume = true
		goalObjective = strings.TrimSpace(p.ResumeObjective)
	}
	var goalCfg agent.GoalConfig
	if isGoal {
		goalCfg = n.resolveGoalConfig(parentCtx, prov, modelID)
		if isGoalResume {
			goalCfg.GoalID = strings.TrimSpace(p.ResumeGoalID)
			goalCfg.Resume = true
			// Resetting rounds on manual resume (default true unless caller opts out) starts a fresh round budget.
			goalCfg.StartRound = 1
			modelText = prompts.FormatGoalResumePrompt(goalObjective, p.Text)
		}
	}

	if refReminder != "" {
		if strings.TrimSpace(modelText) != "" {
			modelText = modelText + "\n\n" + refReminder
		} else {
			modelText = refReminder
		}
		if displayText == "" && strings.TrimSpace(p.Text) != "" {
			displayText = strings.TrimSpace(p.Text)
		}
	}

	// Contextually auto-promote deferred built-in tools when the active mode or
	// prompt unambiguously calls for them, avoiding an extra tool_search turn.
	if toolSearch != nil {
		if permMode == agent.PermissionPlan {
			toolSearch.Promote("exit_plan_mode")
		}
		if refReminder != "" {
			toolSearch.Promote("read_session_context")
		}
		if strings.EqualFold(expandedWorkflowName, "teamwork") {
			toolSearch.Promote("team_task_board", "team_mailbox", "publish_artifact")
		}
		if cmdName, _, isSlash := parseSlashCommand(p.Text); isSlash && strings.EqualFold(cmdName, "schedule") {
			toolSearch.Promote("schedule_task")
		}
	}

	loopCfg := agent.LoopConfig{
		SessionID:       sessRec.ID,
		RunnerID:        n.cfg.RunnerID,
		ProviderID:      provID,
		Model:           modelID,
		Provider:        prov,
		WorkDir:         workDir,
		SystemSections:  sections,
		ThinkingEffort:  p.ThinkingEffort,
		ReasoningLevels: modelMeta.ReasoningLevels,
		ReasoningMap:    modelMeta.ReasoningMap,
		MaxOutputTokens:            modelMeta.MaxOutputTokens,
		ContextWindow:              modelMeta.ContextWindow,
		AutoCompactThresholdPct:    modelMeta.AutoCompactThresholdPct,
		InitialObservedInputTokens: lastObservedTokens,
		Pricing:                    modelMeta.Pricing,
		PermissionMode:  permMode,
		TriggerSource:   triggerSource,
		Tools:           sessionTools,
		Approver:        &runnerApprover{node: n, sessionID: sessRec.ID, hasUI: hasUI && n.IsOnline()},
		ApprovalGrants:  n.getOrCreateApprovalGrants(sessRec.ID, workDir),
		Hooks:           hooks,
		Store:           n.store,
		OnEvent: func(ev agent.Event) {
			coalMu.Lock()
			defer coalMu.Unlock()

			isCoalescible := ev.Type == agent.EventMessageUpdate || ev.Type == agent.EventToolExecutionUpdate
			if !isCoalescible {
				flushPendingLocked()
				if ev.Type == agent.EventMessageStart {
					firstDeltaSent = false
				}
				emitRaw(ev)
				return
			}

			// Eager first delta for instant TTFT feel
			if !firstDeltaSent {
				firstDeltaSent = true
				emitRaw(ev)
				return
			}

			if pendingEv != nil &&
				pendingEv.Type == ev.Type &&
				pendingEv.TurnIdx == ev.TurnIdx &&
				pendingEv.DeltaKind == ev.DeltaKind &&
				pendingEv.ToolCallID == ev.ToolCallID &&
				len(pendingEv.Delta)+len(ev.Delta) <= 8192 {
				pendingEv.Delta += ev.Delta
				return
			}

			flushPendingLocked()
			evCopy := ev
			pendingEv = &evCopy
			flushTimer = time.AfterFunc(30*time.Millisecond, func() {
				coalMu.Lock()
				defer coalMu.Unlock()
				flushPendingLocked()
			})
		},
	}
	turnLimits := n.resolveTurnLimits(parentCtx)
	switch {
	case isGoal:
		loopCfg.MaxTurns = goalCfg.MaxTurnsPerRound
		loopCfg.SuppressAgentLifecycle = true
	case sessRec.Depth > 0 || triggerSource == "subagent":
		loopCfg.MaxTurns = turnLimits.SubagentMaxTurns
	case triggerSource == "cron":
		loopCfg.MaxTurns = turnLimits.CronMaxTurns
	default:
		loopCfg.MaxTurns = turnLimits.ChatMaxTurns
	}
	loop := agent.NewLoop(loopCfg, history)
	if wtState != nil {
		wtState.bindLoopSetter(loop.SetWorkDir)
	}

	n.suppressBackgroundWake(sessRec.ID, false)

	n.mu.Lock()
	n.activeSessions[sessRec.ID] = &activeSession{record: *sessRec, loop: loop, cancel: cancel}
	n.mu.Unlock()

	var runErr error
	defer func() {
		n.mu.Lock()
		delete(n.activeSessions, sessRec.ID)
		if runErr != nil {
			if n.bgWakeSuppressed == nil {
				n.bgWakeSuppressed = make(map[string]bool)
			}
			n.bgWakeSuppressed[sessRec.ID] = true
		}
		n.mu.Unlock()
		sessRec.Status = "idle"
		// A permission-mode switch made while the run was in flight must survive this
		// end-of-run write-back, which would otherwise restore the mode captured when
		// the run started.
		if cur, gErr := n.store.GetSession(context.Background(), sessRec.ID); gErr == nil && cur != nil {
			if mode := strings.TrimSpace(cur.PermissionMode); mode != "" {
				sessRec.PermissionMode = mode
			}
			// Preserve any mid-turn enter_worktree / exit_worktree / handoff binding.
			sessRec.WorktreeID = cur.WorktreeID
			if cur.WorkspacePath != "" {
				sessRec.WorkspacePath = cur.WorkspacePath
			}
			if cur.ProjectPath != "" {
				sessRec.ProjectPath = cur.ProjectPath
			}
		}
		_, _ = n.store.CreateOrUpdateSession(context.Background(), *sessRec)
		n.reconcileSessionWorktree(context.Background(), *sessRec)
	}()

	var blocks []ai.ContentBlock
	if modelText != "" {
		blocks = append(blocks, ai.TextBlock(modelText))
	}
	blocks = append(blocks, p.Images...)
	userMsg := ai.Message{Role: ai.RoleUser, Content: blocks, DisplayText: displayText}

	var reply *ai.Message
	if isGoal {
		reply, runErr = agent.RunGoal(runCtx, loop, goalObjective, userMsg, goalCfg)
	} else {
		reply, runErr = loop.Run(runCtx, &userMsg)
	}
	if runErr == nil && sessRec.Depth == 0 && triggerSource == "chat" && n.cfg.ProviderOverride == nil {
		assistantSummary := ""
		if reply != nil {
			assistantSummary = reply.PlainText()
		}
		// When online, the Central Server owns AI session title generation (honoring user
		// preferences, dedicated lightweight title model, and ACP sessions uniformly).
		if !n.IsOnline() && len(history) == 0 && len([]rune(strings.TrimSpace(p.Text))) > 16 {
			go n.generateSessionTitleAsync(sessRec.ID, prov, modelID, p.Text, assistantSummary)
		}
		go n.extractMemoriesAsync(sessRec.ID, workDir, p.Text, assistantSummary, provID, modelID)
	}
	return reply, runErr
}

// generateSessionTitleAsync runs a lightweight low-cost sidecar completion (thinking off, no tools)
// to replace the initial truncated prompt title with a concise session title.
func (n *Node) generateSessionTitleAsync(sessionID string, prov ai.Provider, modelID, userText, assistantText string) {
	if prov == nil || sessionID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	uClip := strings.TrimSpace(userText)
	if runes := []rune(uClip); len(runes) > 400 {
		uClip = string(runes[:400])
	}
	aClip := strings.TrimSpace(assistantText)
	if runes := []rune(aClip); len(runes) > 300 {
		aClip = string(runes[:300])
	}

	req := &ai.StreamRequest{
		Model:           modelID,
		SystemPrompt:    "Generate a concise conversation title (max 14 Chinese characters or 7 English words) matching the user's language. Return ONLY the plain title text without quotes, markdown, prefixes, or trailing punctuation.",
		Messages:        []ai.Message{ai.NewUserTextMessage(fmt.Sprintf("User: %s\nAssistant: %s", uClip, aClip))},
		MaxOutputTokens: 48,
		ThinkingEffort:  "",
		SessionID:       sessionID,
	}
	ch, err := prov.Stream(ctx, req)
	if err != nil {
		return
	}
	var sb strings.Builder
	for ev := range ch {
		if ev.Type == ai.StreamEventTextDelta {
			sb.WriteString(ev.TextDelta)
		} else if ev.Type == ai.StreamEventDone && ev.Message != nil && sb.Len() == 0 {
			sb.WriteString(ev.Message.PlainText())
		}
	}
	clean := cleanGeneratedTitle(sb.String())
	if clean == "" {
		return
	}
	if rec, gErr := n.store.GetSession(ctx, sessionID); gErr == nil && rec != nil {
		rec.Title = clean
		_, _ = n.store.CreateOrUpdateSession(ctx, *rec)
	}
	payloadBytes, _ := json.Marshal(map[string]any{
		"type":  "session_title_updated",
		"title": clean,
	})
	if n.IsOnline() {
		ev := store.SessionEvent{
			SessionID: sessionID,
			EventType: "session_title_updated",
			Payload:   payloadBytes,
			CreatedAt: time.Now().UnixMilli(),
		}
		env, _ := protocol.NewEnvelope(protocol.TypeSessionEvent, ev)
		env.SessionID = sessionID
		env.RunnerID = n.cfg.RunnerID
		_ = n.sendEnvelope(ctx, env)
	}
}

func cleanGeneratedTitle(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	s = strings.Trim(s, "\"'`“”‘’《》【】[]#*-:： ")
	s = strings.TrimRight(s, ".。!！?？")
	s = strings.TrimSpace(s)
	if runes := []rune(s); len(runes) > 40 {
		s = string(runes[:40])
	}
	return s
}

// buildUserTurnText splits a raw prompt into a clean display/title label and the
// model-facing text. A leading `/goal ` is stripped for the title and the
// objective is wrapped in structured goal framing for the model.
func buildUserTurnText(raw string) (title, modelText string) {
	display := raw
	modelText = raw

	if objective, isGoal := prompts.ParseGoalCommand(raw); isGoal {
		display = prompts.GoalDisplaySummary(objective)
		modelText = prompts.FormatGoalTurnPrompt(objective)
	}
	if strings.TrimSpace(display) == "" {
		display = "Session"
	}

	title = display
	if runes := []rune(title); len(runes) > 48 {
		title = string(runes[:48]) + "..."
	}
	return title, modelText
}

// buildPromptSections assembles the ordered system sections for a session. Child
// sessions use the subagent prompt builder; everything else uses the main agent.
// Skills, MCP namespaces, deferred tool index, environment, and memories are
// emitted from most stable to most dynamic for maximum prompt-cache hit rates.
func buildPromptSections(
	ctx context.Context,
	n *Node,
	sessRec *store.SessionRecord,
	workDir, triggerSource string,
	configuredEnvKeys []string,
	mcpSummary string,
	deferredCatalog string,
	hasHistory bool,
) ([]ai.SystemSection, bool) {
	opts := prompts.SessionOptions{
		RunnerID:          n.cfg.RunnerID,
		WorkDir:           workDir,
		ConfiguredEnvKeys: configuredEnvKeys,
		MCPNamespaces:     mcpSummary,
		DeferredTools:     deferredCatalog,
	}

	isSubagent := sessRec.Depth > 0 || triggerSource == "subagent"
	if isSubagent {
		opts.SubagentType = subagentRoleSlug(sessRec.AgentProfileSlug)
	}
	opts.CustomPrompt = agentProfilePrompt(ctx, n, sessRec.AgentProfileSlug)
	if !isSubagent {
		opts.SubagentRoles = subagentRoleInfos(ctx, n)
	}

	opts.Skills = loadSkillInfosScoped(ctx, n, workDir, isSubagent && isReadOnlySubagentRole(opts.SubagentType))
	var needsMemoryRecall bool
	opts.Memories, needsMemoryRecall = n.loadSessionMemoryLines(ctx, sessRec.ID, workDir, hasHistory)

	return prompts.BuildSessionSections(opts), needsMemoryRecall
}

// insertSectionsBeforeVolatile inserts plugin-provided extra sections before
// the trailing `environment` and `memories` sections so stability order holds.
func insertSectionsBeforeVolatile(sections, extra []ai.SystemSection) []ai.SystemSection {
	if len(extra) == 0 {
		return sections
	}
	insertAt := len(sections)
	for i, s := range sections {
		if s.Name == "environment" || s.Name == "memories" {
			insertAt = i
			break
		}
	}
	out := make([]ai.SystemSection, 0, len(sections)+len(extra))
	out = append(out, sections[:insertAt]...)
	out = append(out, extra...)
	out = append(out, sections[insertAt:]...)
	return out
}

func hasCodemodeExposureServers(ctx context.Context, n *Node, workDir string) bool {
	type codemodeChecker interface {
		HasCodemodeExposureServers(workspacePath string) bool
	}
	if chk, ok := n.cfg.Extensions.(codemodeChecker); ok {
		return chk.HasCodemodeExposureServers(workDir)
	}
	if n.store == nil {
		return false
	}
	servers, err := n.store.ListMCPServers(ctx)
	if err != nil {
		return false
	}
	for _, srv := range servers {
		if !srv.Enabled || store.NormalizeMCPExposure(srv.Exposure) != "codemode" {
			continue
		}
		if vis, _ := store.IsMCPVisibleInWorkspace(srv, workDir); vis {
			return true
		}
	}
	return false
}

// builtinSubagentRoles are always delegate-able, independently of any agent profile.
var builtinSubagentRoles = []prompts.SubagentRoleInfo{
	{Slug: prompts.SubagentExplore, Summary: "read-only code search and Q&A in this workspace"},
	{Slug: prompts.SubagentWorker, Summary: "implement and verify a scoped task (`isolation: \"worktree\"` for parallel edits)"},
	{Slug: prompts.SubagentBrowser, Summary: "drive the browser: navigate, click, read pages, screenshot"},
	{Slug: prompts.SubagentComputer, Summary: "control the desktop: screenshot, mouse, keyboard"},
}

// acpSubagentCapability summarizes what an external ACP agent can do beyond the shared
// workspace, so the main agent can pick the right role for a task.
func acpSubagentCapability(agentID string) string {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "grok":
		return "external Grok Build agent (own login): searches X/Twitter and the web with its own tools"
	case "agy":
		return "external Antigravity agent (own login): runs with its own tools and model"
	case "claude":
		return "external Claude Code agent (own login): runs with its own tools and model"
	case "codex":
		return "external Codex agent (own login): runs with its own tools and model"
	default:
		return "external " + agentID + " ACP agent (own login): runs with its own tools and model"
	}
}

// localFirstRunnerIDs puts this Runner at the head of the list so the prompt reads
// "run here first, then these others" — matching the actual delegation order.
func localFirstRunnerIDs(localID string, runnerIDs []string) []string {
	localID = strings.TrimSpace(localID)
	if localID == "" || len(runnerIDs) < 2 {
		return runnerIDs
	}
	out := make([]string, 0, len(runnerIDs))
	hasLocal := false
	for _, id := range runnerIDs {
		if id == localID {
			hasLocal = true
			continue
		}
		out = append(out, id)
	}
	if !hasLocal {
		return runnerIDs
	}
	return append([]string{localID}, out...)
}

// isBuiltinSubagentSlug reports whether a profile slug is one of the four canonical
// built-in roles that are always listed above (legacy aliases like "reviewer" stay
// custom so their own profile description and prompt are still advertised).
func isBuiltinSubagentSlug(slug string) bool {
	switch strings.ToLower(strings.TrimSpace(slug)) {
	case prompts.SubagentExplore, prompts.SubagentWorker, prompts.SubagentBrowser, prompts.SubagentComputer:
		return true
	}
	return false
}

// subagentRoleInfos lists the values `subagent(agent_type=...)` accepts on this Runner,
// including custom profiles and ACP agents (with the Runners they are enabled on).
func subagentRoleInfos(ctx context.Context, n *Node) []prompts.SubagentRoleInfo {
	out := append([]prompts.SubagentRoleInfo(nil), builtinSubagentRoles...)
	profiles, err := n.store.ListAgentProfiles(ctx)
	if err != nil {
		return out
	}
	for _, p := range profiles {
		slug := strings.TrimSpace(p.Slug)
		if slug == "" || isBuiltinSubagentSlug(slug) {
			continue
		}
		info := prompts.SubagentRoleInfo{Slug: slug}
		if agentID, ok := acp.AgentFromModelRef(p.ModelRef); ok {
			desc := strings.TrimSpace(p.Description)
			// Respect user-edited descriptions; fall back to the richer capability summary
			// when empty or still set to the auto-seeded generic boilerplate.
			if desc == "" || (strings.HasPrefix(desc, "Delegates the task to the ") && strings.HasSuffix(desc, " ACP agent, which runs it with its own tools and model.")) {
				info.Summary = acpSubagentCapability(agentID)
			} else {
				info.Summary = desc
			}
			info.Runners = localFirstRunnerIDs(n.cfg.RunnerID, n.acpRunnersFor(ctx, agentID))
		} else {
			info.Summary = strings.TrimSpace(p.Description)
			if info.Summary == "" {
				info.Summary = strings.TrimSpace(p.DisplayName)
			}
		}
		out = append(out, info)
	}
	return out
}

// subagentRoleSlug maps a profile slug to a built-in role. Custom slugs are not
// built-in roles, so they fall back to the generic worker prompt; the profile's
// own instructions are still appended via the CustomPrompt option.
func subagentRoleSlug(slug string) string {
	if prompts.IsSubagentRole(slug) {
		return slug
	}
	return prompts.SubagentWorker
}

func agentProfilePrompt(ctx context.Context, n *Node, slug string) string {
	if slug == "" {
		return ""
	}
	profiles, err := n.store.ListAgentProfiles(ctx)
	if err != nil {
		return ""
	}
	for _, ap := range profiles {
		if ap.Slug == slug {
			return ap.SystemPrompt
		}
	}
	return ""
}

func loadSkillInfos(ctx context.Context, n *Node, workDir string) []prompts.SkillInfo {
	return loadSkillInfosScoped(ctx, n, workDir, false)
}

func loadSkillInfosScoped(ctx context.Context, n *Node, workDir string, workspaceOnly bool) []prompts.SkillInfo {
	regSkills, _ := n.store.ListSkills(ctx)
	rules, _ := n.store.GetSkillVisibilityRules(ctx)
	opts := skills.DiscoverOptions{
		WorkspacePath:  workDir,
		DataDir:        n.cfg.DataDir,
		RegistrySkills: regSkills,
		Rules:          rules,
	}
	var out []prompts.SkillInfo
	if workspaceOnly {
		out = skills.VisibleWorkspacePromptSkills(opts)
	} else {
		out = skills.VisiblePromptSkills(opts)
	}
	if workspaceOnly {
		return out
	}
	// Merge materialized unified plugin bundle skills (progressive disclosure),
	// preserving precedence for workspace/user/registry skills of the same name.
	seen := make(map[string]bool, len(out))
	for _, sk := range out {
		seen[sk.Name] = true
	}
	for _, psk := range n.pluginBundlePromptSkills() {
		if seen[psk.Name] {
			continue
		}
		seen[psk.Name] = true
		out = append(out, psk)
	}
	return out
}

func loadMemoryLinesTiered(ctx context.Context, n *Node, workDir string) ([]string, []string, bool) {
	active, err := n.store.ListMemories(ctx, workDir)
	if err != nil {
		return nil, nil, false
	}
	dormant, _ := n.store.ListMemoriesFiltered(ctx, store.MemoryListFilter{
		WorkspacePath: workDir,
		Statuses:      []string{store.MemoryStatusDormant},
	})
	return formatMemoryPromptLinesTiered(active, len(dormant), time.Now(), n.vitalityConfig(ctx))
}

// loadMCPNamespaceSummary asks the extension builder for its live MCP namespace
// summary when it exposes one. When extensions are attached but expose no
// summary, it returns nothing because PrepareSession already injects the
// mcp_tools section itself; only standalone runners fall back to the store.
type runnerSessionLookup struct {
	node *Node
}

func serverHTTPOrigin(serverWSURL string) string {
	wsURL := strings.TrimSpace(serverWSURL)
	if wsURL == "" {
		return ""
	}
	u, err := url.Parse(wsURL)
	if err != nil || u.Host == "" {
		return ""
	}
	scheme := "http"
	if u.Scheme == "wss" || u.Scheme == "https" {
		scheme = "https"
	}
	return scheme + "://" + u.Host
}

// resolveProviderBaseURL rewrites server_proxy providers to use the Runner's own active
// Server origin (/llm-proxy/{id}), so LAN runners go direct and Relay-paired runners
// automatically reuse their local encrypted tunnel proxy without detouring.
func resolveProviderBaseURL(prov store.ProviderRecord, serverWSURL string) string {
	if prov.ProxyMode == "server_proxy" && strings.TrimSpace(prov.ID) != "" {
		if origin := serverHTTPOrigin(serverWSURL); origin != "" {
			return origin + "/llm-proxy/" + url.PathEscape(prov.ID)
		}
	}
	return prov.BaseURL
}

func (l *runnerSessionLookup) serverHTTPBase() string {
	return serverHTTPOrigin(l.node.cfg.ServerWSURL)
}

func (l *runnerSessionLookup) GetSession(ctx context.Context, id string) (*store.SessionRecord, error) {
	if rec, err := l.node.store.GetSession(ctx, id); err == nil && rec != nil {
		return rec, nil
	}
	base := l.serverHTTPBase()
	if base == "" {
		return nil, fmt.Errorf("session %q not found", id)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/sessions", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", ai.DefaultUserAgent)
	if l.node.cfg.AuthToken != "" {
		req.Header.Set("Authorization", "Bearer "+l.node.cfg.AuthToken)
	}
	resp, err := l.node.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("server session lookup HTTP %d", resp.StatusCode)
	}
	var list []store.SessionRecord
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == id {
			return &list[i], nil
		}
	}
	return nil, fmt.Errorf("session %q not found", id)
}

func (l *runnerSessionLookup) ListSessionEventsAfter(ctx context.Context, sessionID string, afterSeq uint64) ([]store.SessionEvent, error) {
	if evs, err := l.node.store.ListSessionEventsAfter(ctx, sessionID, afterSeq); err == nil && len(evs) > 0 {
		return evs, nil
	}
	base := l.serverHTTPBase()
	if base == "" {
		return nil, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/v1/sessions/%s/events?after_seq=%d", base, url.PathEscape(sessionID), afterSeq), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", ai.DefaultUserAgent)
	if l.node.cfg.AuthToken != "" {
		req.Header.Set("Authorization", "Bearer "+l.node.cfg.AuthToken)
	}
	resp, err := l.node.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("server events lookup HTTP %d", resp.StatusCode)
	}
	var evs []store.SessionEvent
	if err := json.NewDecoder(resp.Body).Decode(&evs); err != nil {
		return nil, err
	}
	return evs, nil
}

func (l *runnerSessionLookup) ListSessions(ctx context.Context, workspacePath string, limit int) ([]store.SessionRecord, error) {
	all, err := l.node.store.ListSessions(ctx, "", false)
	if err != nil {
		return nil, err
	}
	wsNorm := strings.TrimRight(strings.TrimSpace(workspacePath), "/")
	out := make([]store.SessionRecord, 0, len(all))
	for _, s := range all {
		if wsNorm != "" && strings.TrimRight(strings.TrimSpace(s.WorkspacePath), "/") != wsNorm {
			continue
		}
		out = append(out, s)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (l *runnerSessionLookup) SearchSessions(ctx context.Context, query string, workspacePath string, limit int) ([]store.SessionSearchHit, error) {
	fetchLimit := limit
	if workspacePath != "" && fetchLimit > 0 {
		fetchLimit *= 3
	}
	hits, err := l.node.store.SearchSessions(ctx, query, fetchLimit)
	if err != nil {
		return nil, err
	}
	wsNorm := strings.TrimRight(strings.TrimSpace(workspacePath), "/")
	out := make([]store.SessionSearchHit, 0, len(hits))
	for _, h := range hits {
		if wsNorm != "" && strings.TrimRight(strings.TrimSpace(h.Session.WorkspacePath), "/") != wsNorm {
			continue
		}
		out = append(out, h)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func loadMCPNamespaceSummary(ctx context.Context, n *Node, workDir string) string {
	type namespaceSummarizer interface {
		MCPNamespaceSummary() string
	}
	if s, ok := n.cfg.Extensions.(namespaceSummarizer); ok {
		return strings.TrimSpace(s.MCPNamespaceSummary())
	}
	if n.cfg.Extensions != nil {
		return ""
	}

	servers, err := n.store.ListMCPServers(ctx)
	if err != nil || len(servers) == 0 {
		return ""
	}
	var sb strings.Builder
	count := 0
	for _, srv := range servers {
		if store.NormalizeMCPExposure(srv.Exposure) == "hidden" {
			continue
		}
		if vis, _ := store.IsMCPVisibleInWorkspace(srv, workDir); !vis {
			continue
		}
		if count == 0 {
			sb.WriteString("Enabled MCP namespaces are reachable lazily through the `codemode` tool via `searchTools`, `describeTool`, and `tools.<namespace>.<tool>`:\n")
		}
		count++
		mode := srv.HostMode
		if mode == "" {
			mode = "local"
		}
		if srv.Description != "" {
			fmt.Fprintf(&sb, "- %s (%s, %s): %s\n", srv.Name, mode, store.NormalizeMCPExposure(srv.Exposure), srv.Description)
		} else {
			fmt.Fprintf(&sb, "- %s (%s, %s)\n", srv.Name, mode, store.NormalizeMCPExposure(srv.Exposure))
		}
	}
	return strings.TrimSpace(sb.String())
}
