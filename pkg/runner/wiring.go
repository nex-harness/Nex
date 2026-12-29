package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/acp"
	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/extension"
	"github.com/nex-harness/nex/pkg/harness/browser"
	"github.com/nex-harness/nex/pkg/harness/codemode"
	"github.com/nex-harness/nex/pkg/harness/computer"
	"github.com/nex-harness/nex/pkg/harness/display"
	"github.com/nex-harness/nex/pkg/harness/pty"
	"github.com/nex-harness/nex/pkg/harness/scheduler"
	"github.com/nex-harness/nex/pkg/harness/subagent"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/harness/workspace"
	"github.com/nex-harness/nex/pkg/harness/worktree"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

// DefaultRuntimeWiring connects WorkspaceRPC, PTY, Browser, CodeMode MCP, TS/Go Extensions, Subagents, and Autonomous Cron onto a Node.
type DefaultRuntimeWiring struct {
	node         *Node
	mcpPool      *codemode.Pool
	mcpRetrieved *codemode.RetrievedTools
	subMgr       *subagent.Manager
	team         *teamCoordinator
	cronEng      *scheduler.Engine
	browserMgr   *browser.Manager
	computerMgr  *computer.Manager
	displayMgr   *display.Manager
	worktreeMgr  *worktree.Manager
}

// AttachDefaultSubsystems wires all M3, M4, M5, and Browser Use subsystems onto n.
func AttachDefaultSubsystems(n *Node) *DefaultRuntimeWiring {
	ctx := context.Background()
	if n.cfg.WorkspaceRPC == nil {
		n.cfg.WorkspaceRPC = workspace.NewService()
	}
	var worktreeMgr *worktree.Manager
	if n.cfg.Worktree == nil {
		wsSvc, _ := n.cfg.WorkspaceRPC.(*workspace.Service)
		worktreeMgr = worktree.NewManager(n.cfg.RunnerID, n.cfg.DataDir, wsSvc, func(ev protocol.WorktreeEventPayload) {
			if ev.Kind == "removed" && ev.WorktreeID != "" && n.store != nil {
				_, _ = n.store.UnbindWorktreeSessions(context.Background(), ev.WorktreeID, n.cfg.WorkspaceDefault)
			}
			env, err := protocol.NewEnvelope(protocol.TypeWorktreeEvent, ev)
			if err != nil {
				return
			}
			env.RunnerID = n.cfg.RunnerID
			_ = n.sendEnvelope(context.Background(), env)
		})
		if prefs, err := n.store.GetUserPreferences(ctx); err == nil {
			worktreeMgr.UpdateConfig(worktree.ConfigFromPrefs(n.cfg.DataDir, prefs))
		}
		worktreeMgr.SetActiveSessionCheck(func(wtID, wtPath string) bool {
			if ptyMgr, ok := n.cfg.PTY.(*pty.Manager); ok && ptyMgr != nil && ptyMgr.HasActiveInWorkDir(wtPath) {
				return true
			}
			n.mu.Lock()
			defer n.mu.Unlock()
			for sessID := range n.activeSessions {
				if sess, err := n.store.GetSession(context.Background(), sessID); err == nil && sess != nil {
					if (wtID != "" && sess.WorktreeID == wtID) || (wtPath != "" && sess.WorkspacePath == wtPath) {
						return true
					}
				}
			}
			return false
		})
		worktreeMgr.SetBeforeRemoveHook(func(wtPath string) {
			if ptyMgr, ok := n.cfg.PTY.(*pty.Manager); ok && ptyMgr != nil {
				ptyMgr.CloseByWorkDir(wtPath)
			}
		})
		worktreeMgr.StartGC(ctx)
		n.cfg.Worktree = worktreeMgr
	} else {
		worktreeMgr = n.cfg.Worktree
	}
	if n.cfg.PTY == nil {
		n.cfg.PTY = pty.NewManager(n.cfg.WorkspaceDefault)
	}
	var browserMgr *browser.Manager
	if n.cfg.Browser == nil {
		browserMgr = browser.NewManager(
			n.cfg.DataDir,
			n.cfg.RunnerID,
			n.hc,
			func(st browser.SessionStatePayload) {
				env, _ := protocol.NewEnvelope(protocol.TypeBrowserState, st)
				env.SessionID = st.SessionID
				env.RunnerID = n.cfg.RunnerID
				_ = n.sendEnvelope(context.Background(), env)
			},
			func(hst browser.HandoffState) {
				env, _ := protocol.NewEnvelope(protocol.TypeBrowserHandoff, hst)
				env.SessionID = hst.SessionID
				env.RunnerID = n.cfg.RunnerID
				_ = n.sendEnvelope(context.Background(), env)
			},
			n.sendBinaryFrame,
		)
		browserMgr.SetInstallProgressCallback(func(p browser.InstallProgress) {
			env, _ := protocol.NewEnvelope(protocol.TypeBrowserInstall, map[string]any{
				"runner_id": n.cfg.RunnerID,
				"phase":     p.Phase,
				"percent":   p.Percent,
				"message":   p.Message,
			})
			env.RunnerID = n.cfg.RunnerID
			_ = n.sendEnvelope(context.Background(), env)
		})
		if prefs, err := n.store.GetUserPreferences(ctx); err == nil {
			browserMgr.UpdateConfig(browserConfigFromPrefs(prefs))
		}
		n.cfg.Browser = browserMgr
	}
	var computerMgr *computer.Manager
	if n.cfg.Computer == nil {
		computerMgr = computer.NewManager(
			n.cfg.RunnerID,
			func(st computer.SessionStatePayload) {
				env, _ := protocol.NewEnvelope(protocol.TypeComputerState, st)
				env.SessionID = st.SessionID
				env.RunnerID = n.cfg.RunnerID
				_ = n.sendEnvelope(context.Background(), env)
			},
			func(hst computer.HandoffState) {
				env, _ := protocol.NewEnvelope(protocol.TypeComputerHandoff, hst)
				env.SessionID = hst.SessionID
				env.RunnerID = n.cfg.RunnerID
				_ = n.sendEnvelope(context.Background(), env)
			},
			func(frame []byte) error {
				n.sendBinaryFrame(frame)
				return nil
			},
		)
		if prefs, err := n.store.GetUserPreferences(ctx); err == nil {
			computerMgr.UpdateConfig(computerConfigFromPrefs(prefs))
		}
		n.cfg.Computer = computerMgr
	}
	var displayMgr *display.Manager
	if n.cfg.Display == nil {
		displayMgr = display.NewManager(
			n.cfg.RunnerID,
			func(st display.SessionStatePayload) {
				env, _ := protocol.NewEnvelope(protocol.TypeDisplayState, st)
				env.SessionID = st.SessionID
				env.RunnerID = n.cfg.RunnerID
				_ = n.sendEnvelope(context.Background(), env)
			},
			func(hst display.HandoffState) {
				env, _ := protocol.NewEnvelope(protocol.TypeDisplayHandoff, hst)
				env.SessionID = hst.SessionID
				env.RunnerID = n.cfg.RunnerID
				_ = n.sendEnvelope(context.Background(), env)
			},
			func(cand display.WebRTCICEPayload) {
				env, _ := protocol.NewEnvelope(protocol.TypeDisplayWebRTCICE, cand)
				env.SessionID = cand.SessionID
				env.RunnerID = n.cfg.RunnerID
				_ = n.sendEnvelope(context.Background(), env)
			},
			func(frame []byte) error {
				n.sendBinaryFrame(frame)
				return nil
			},
		)
		if prefs, err := n.store.GetUserPreferences(ctx); err == nil {
			displayMgr.UpdateConfig(displayConfigFromPrefs(prefs))
		}
		n.cfg.Display = displayMgr
		n.cfg.DisplayManager = displayMgr
	}

	w := &DefaultRuntimeWiring{
		node:         n,
		mcpRetrieved: codemode.NewRetrievedTools(),
		team:         newTeamCoordinator(n.cfg.DataDir),
		browserMgr:   browserMgr,
		computerMgr:  computerMgr,
		displayMgr:   displayMgr,
		worktreeMgr:  worktreeMgr,
	}
	w.mcpPool = codemode.NewPool(w)
	w.subMgr = subagent.NewManager(w, subagent.DefaultMaxDepth, subagent.DefaultMaxConcurrent)
	w.subMgr.SetRemoteExecutor(w)
	if worktreeMgr != nil {
		w.subMgr.SetWorktreeManager(worktreeMgr)
	}
	w.subMgr.SetOnStateChange(func(parentSessionID string) {
		w.node.emitBackgroundTasksSnapshot(parentSessionID)
	})
	w.cronEng = scheduler.NewEngine(n.store, w)

	// Load initial MCP servers, discovered-MCP visibility rules & Cron schedules from local SQLite snapshot (for immediate offline readiness!)
	if mcps, err := n.store.ListMCPServers(ctx); err == nil {
		w.mcpPool.SyncServers(mcps)
	}
	if mcpRules, err := n.store.GetMCPVisibilityRules(ctx); err == nil {
		w.mcpPool.SyncVisibilityRules(mcpRules)
	}
	_ = w.cronEng.Reload(ctx, n.cfg.RunnerID)

	n.cfg.Extensions = w
	return w
}

func browserConfigFromPrefs(p store.UserPreferences) browser.Config {
	cfg := browser.DefaultConfig()
	cfg.Enabled = p.BrowserEnabled
	if p.BrowserMode != "" {
		cfg.Mode = browser.Mode(p.BrowserMode)
	}
	cfg.Headless = p.BrowserHeadless
	if p.BrowserProfileMode != "" {
		cfg.ProfileMode = browser.ProfileMode(p.BrowserProfileMode)
	}
	cfg.AttachURL = p.BrowserAttachURL
	cfg.ExecutablePath = p.BrowserExecutablePath
	cfg.DownloadMirror = p.BrowserDownloadMirror
	cfg.AllowedDomains = p.BrowserAllowedDomains
	cfg.BlockedDomains = p.BrowserBlockedDomains
	return cfg
}

func computerConfigFromPrefs(p store.UserPreferences) computer.Config {
	cfg := computer.DefaultConfig()
	cfg.Enabled = p.ComputerEnabled
	if p.ComputerMode != "" {
		cfg.Mode = computer.Mode(p.ComputerMode)
	}
	if p.ComputerMaxLongEdge > 0 {
		cfg.MaxLongEdge = p.ComputerMaxLongEdge
	}
	cfg.AutoScreenshot = p.ComputerAutoScreenshot
	if p.ComputerStreamFPS > 0 {
		cfg.StreamFPS = p.ComputerStreamFPS
	}
	if p.ComputerStreamQuality > 0 {
		cfg.StreamQuality = p.ComputerStreamQuality
	}
	return cfg.Normalized()
}

func displayConfigFromPrefs(p store.UserPreferences) display.Config {
	cfg := display.DefaultConfig()
	cfg.ComputerEnabled = p.ComputerEnabled
	cfg.BrowserWebRTCEnabled = p.DisplayBrowserWebRTC
	if p.DisplayCodec != "" {
		cfg.CodecPreference = p.DisplayCodec
	}
	if p.DisplayMaxFPS > 0 {
		cfg.MaxFPS = p.DisplayMaxFPS
	}
	if p.DisplayMaxBitrateKbps > 0 {
		cfg.MaxBitrateKbps = p.DisplayMaxBitrateKbps
	}
	cfg.AutoScreenshot = p.ComputerAutoScreenshot
	if p.ComputerMaxLongEdge > 0 {
		cfg.FallbackMaxLongEdge = p.ComputerMaxLongEdge
	}
	if p.ComputerStreamFPS > 0 {
		cfg.FallbackStreamFPS = p.ComputerStreamFPS
	}
	if p.ComputerStreamQuality > 0 {
		cfg.FallbackQuality = p.ComputerStreamQuality
	}
	if len(p.DisplayICEServers) > 0 {
		ice := make([]protocol.ICEServerConfig, 0, len(p.DisplayICEServers))
		for _, srv := range p.DisplayICEServers {
			if len(srv.URLs) > 0 {
				ice = append(ice, protocol.ICEServerConfig{
					URLs:       srv.URLs,
					Username:   srv.Username,
					Credential: srv.Credential,
				})
			}
		}
		cfg.ICEServers = ice
	}
	cfg.DownloadMirror = p.DisplayDownloadMirror
	return cfg.Normalized()
}

// Close releases background MCP subprocesses, managed browser runtime, and Cron timers.
func (w *DefaultRuntimeWiring) Close() {
	if w.cronEng != nil {
		w.cronEng.Stop()
	}
	if w.mcpPool != nil {
		w.mcpPool.Close()
	}
	if w.browserMgr != nil {
		w.browserMgr.Close()
	}
	if w.computerMgr != nil {
		w.computerMgr.Close()
	}
	if w.displayMgr != nil {
		w.displayMgr.Close()
	}
	if w.worktreeMgr != nil {
		w.worktreeMgr.Close()
	}
}

// --- codemode.RemoteCaller ---

func (w *DefaultRuntimeWiring) IsOnline() bool {
	return w.node.IsOnline()
}

func (w *DefaultRuntimeWiring) CallRemoteMCP(ctx context.Context, namespace, toolName string, args json.RawMessage) (json.RawMessage, error) {
	reqEnv, _ := protocol.NewEnvelope(protocol.TypeMCPRemoteCall, protocol.MCPRemoteCallPayload{
		Namespace: namespace,
		ToolName:  toolName,
		Arguments: args,
	})
	// Generous timeout: cross-runner relayed MCP calls may run long tools on the install runner.
	resp, err := w.node.CallServerRPC(ctx, reqEnv, 120*time.Second)
	if err != nil {
		return nil, err
	}
	var out protocol.MCPRemoteResultPayload
	if err := json.Unmarshal(resp.Payload, &out); err != nil {
		return nil, err
	}
	if out.Error != "" {
		return nil, fmt.Errorf("%s", out.Error)
	}
	return out.Result, nil
}

// LocalMCPNamespaces returns namespaces of MCP servers hosted locally on this runner.
func (w *DefaultRuntimeWiring) LocalMCPNamespaces() []string {
	if w == nil || w.mcpPool == nil {
		return nil
	}
	return w.mcpPool.LocalNamespaces()
}

// HasCodemodeExposureServers reports whether any enabled, workspace-visible MCP
// server is exposed through the `codemode` JS sandbox.
func (w *DefaultRuntimeWiring) HasCodemodeExposureServers(workspacePath string) bool {
	if w == nil || w.mcpPool == nil {
		return false
	}
	return w.mcpPool.HasExposureServers(workspacePath, "codemode")
}

// ExecuteRelayedMCPCall runs an MCP tool installed on this runner for another runner (Server relay).
// Only MCPs configured locally (not relay entries themselves) are eligible, which prevents relay loops.
func (w *DefaultRuntimeWiring) ExecuteRelayedMCPCall(ctx context.Context, namespace, toolName string, args json.RawMessage) (json.RawMessage, error) {
	if !w.mcpPool.IsLocallyInstalled(namespace) {
		return nil, fmt.Errorf("MCP %q is not installed on this runner", namespace)
	}
	res, err := w.mcpPool.Call(ctx, namespace, toolName, args)
	if err != nil {
		return nil, err
	}
	return json.Marshal(res)
}

// --- scheduler.JobExecutor ---

func (w *DefaultRuntimeWiring) ExecuteCronPrompt(ctx context.Context, job store.CronJobRecord) error {
	p := scheduler.BuildPromptForCron(job)
	_, err := w.node.ExecutePrompt(ctx, p, "cron", false)
	return err
}

func parseModelRef(ref string) (providerID, modelID string) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" || strings.EqualFold(trimmed, "inherit") || strings.EqualFold(trimmed, "default") {
		return "", ""
	}
	if prov, mod, ok := strings.Cut(trimmed, "::"); ok {
		return strings.TrimSpace(prov), strings.TrimSpace(mod)
	}
	return "", trimmed
}

// resolveRunnerDefaultNativeModel picks this Runner's default enabled native
// provider and model (never an `acp:` provider), honoring AllowedRunnerIDs and
// synced ProviderOrder / ModelOrder preferences.
func (w *DefaultRuntimeWiring) resolveRunnerDefaultNativeModel(ctx context.Context) (providerID, modelID string) {
	if w == nil || w.node == nil || w.node.store == nil {
		return "", ""
	}
	runnerID := w.node.cfg.RunnerID
	providers, _ := w.node.store.ListProviders(ctx)
	allowedProvs := make([]store.ProviderRecord, 0, len(providers))
	allowedByID := make(map[string]store.ProviderRecord, len(providers))
	for _, pr := range providers {
		if !pr.Enabled || strings.HasPrefix(strings.TrimSpace(pr.ID), "acp:") || !providerAllowedOnRunner(pr, runnerID) {
			continue
		}
		allowedProvs = append(allowedProvs, pr)
		allowedByID[pr.ID] = pr
	}
	if len(allowedProvs) == 0 {
		return "", ""
	}

	models, _ := w.node.store.ListModels(ctx, "")
	modelsByProv := make(map[string][]ai.ModelMeta, len(allowedProvs))
	for _, m := range models {
		if _, ok := allowedByID[m.ProviderID]; ok {
			modelsByProv[m.ProviderID] = append(modelsByProv[m.ProviderID], m)
		}
	}

	prefs, _ := w.node.store.GetUserPreferences(ctx)
	pickModel := func(provID string) string {
		mods := modelsByProv[provID]
		if len(mods) == 0 {
			return ""
		}
		if ordered := prefs.ModelOrder[provID]; len(ordered) > 0 {
			modSet := make(map[string]bool, len(mods))
			for _, m := range mods {
				modSet[m.ID] = true
			}
			for _, om := range ordered {
				om = strings.TrimSpace(om)
				if modSet[om] {
					return om
				}
			}
		}
		return mods[0].ID
	}

	// 1. User-configured ProviderOrder (preferring providers that have models registered).
	for _, orderedID := range prefs.ProviderOrder {
		id := strings.TrimSpace(orderedID)
		if _, ok := allowedByID[id]; ok && len(modelsByProv[id]) > 0 {
			return id, pickModel(id)
		}
	}
	for _, orderedID := range prefs.ProviderOrder {
		id := strings.TrimSpace(orderedID)
		if _, ok := allowedByID[id]; ok {
			return id, ""
		}
	}

	// 2. Enabled providers allowed on this Runner: prefer providers with models & API key,
	// then any provider with models, then any allowed provider.
	for _, pr := range allowedProvs {
		if pr.APIKey != "" && len(modelsByProv[pr.ID]) > 0 {
			return pr.ID, pickModel(pr.ID)
		}
	}
	for _, pr := range allowedProvs {
		if len(modelsByProv[pr.ID]) > 0 {
			return pr.ID, pickModel(pr.ID)
		}
	}
	for _, pr := range allowedProvs {
		if pr.APIKey != "" {
			return pr.ID, ""
		}
	}
	return allowedProvs[0].ID, ""
}

func (w *DefaultRuntimeWiring) resolveSubagentModel(
	ctx context.Context,
	parentSess *store.SessionRecord,
	agentType string,
	reqModelRef string,
) (providerID, modelID, thinkingEffort string) {
	parentIsACP := parentSess != nil && strings.HasPrefix(strings.TrimSpace(parentSess.ProviderID), "acp:")
	if parentSess != nil && !parentIsACP {
		providerID = parentSess.ProviderID
		modelID = parentSess.ModelID
	}
	if w == nil || w.node == nil || w.node.store == nil {
		return providerID, modelID, ""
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
	if effort == "" && parentSess != nil && !parentIsACP {
		// Default: inherit the main conversation's reasoning effort identically for native sessions.
		effort = strings.TrimSpace(parentSess.ThinkingEffort)
	}

	fallbackNative := func(fallbackEffort string) (string, string, string) {
		if parentSess != nil && !parentIsACP && (providerID != "" || modelID != "") {
			return providerID, modelID, fallbackEffort
		}
		defProv, defMod := w.resolveRunnerDefaultNativeModel(ctx)
		return defProv, defMod, fallbackEffort
	}

	pID, mID := parseModelRef(rawRef)
	if pID == "" && mID == "" {
		// Default: native parents inherit their provider/model; ACP parents must not leak
		// synthetic ACP providers/models into Nex native subagents and instead fall back to
		// this Runner's default native model.
		return fallbackNative(effort)
	}
	if pID == "" && strings.HasPrefix(mID, "acp:") {
		// Bare "acp:<agent>" shorthand for the synthetic ACP provider.
		pID, mID = mID, ""
	}
	if strings.HasPrefix(pID, "acp:") {
		// ACP agents are addressed as synthetic providers that are not part of the model
		// registry, so they bypass the model-table validation below. The Runner checks that
		// the agent is enabled for this Runner when the child session starts.
		if mID == "" {
			mID = "default"
		}
		return pID, mID, effort
	}

	providers, _ := w.node.store.ListProviders(ctx)
	enabledProv := map[string]bool{}
	for _, pr := range providers {
		if pr.Enabled && providerAllowedOnRunner(pr, runnerID) {
			enabledProv[pr.ID] = true
		}
	}
	models, _ := w.node.store.ListModels(ctx, "")
	if len(models) > 0 {
		for _, m := range models {
			if len(providers) > 0 && !enabledProv[m.ProviderID] {
				continue
			}
			if pID != "" && m.ProviderID == pID && m.ID == mID {
				return m.ProviderID, m.ID, effort
			}
			if pID == "" && m.ID == mID {
				return m.ProviderID, m.ID, effort
			}
		}
		if pID == "" && strings.Contains(mID, "/") {
			if slashProv, slashMod, ok := strings.Cut(mID, "/"); ok {
				for _, m := range models {
					if (len(providers) == 0 || enabledProv[m.ProviderID]) && m.ProviderID == slashProv && m.ID == slashMod {
						return m.ProviderID, m.ID, effort
					}
				}
			}
		}
		// Override model no longer exists or provider disabled/disallowed: safely fall back.
		return fallbackNative("")
	}

	if pID != "" {
		return pID, mID, effort
	}
	if parentSess != nil && !parentIsACP {
		return providerID, mID, effort
	}
	defProv, defMod := w.resolveRunnerDefaultNativeModel(ctx)
	if mID != "" {
		return defProv, mID, effort
	}
	return defProv, defMod, effort
}

// --- subagent.LocalExecutor ---

// liveSessionPermissionMode returns the permission mode of the loop currently
// running for sessionID, or "" when no loop is in flight. Callers must fall back
// to the stored record (the NEXT-turn mode) when it returns "".
func (n *Node) liveSessionPermissionMode(sessionID string) agent.PermissionMode {
	if n == nil || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	n.mu.Lock()
	as := n.activeSessions[sessionID]
	n.mu.Unlock()
	if as == nil || as.loop == nil {
		return ""
	}
	return as.loop.PermissionMode()
}

// ParentPermissionMode captures the current turn's mode before a child is queued.
func (w *DefaultRuntimeWiring) ParentPermissionMode(ctx context.Context, sessionID string) string {
	if mode := w.node.liveSessionPermissionMode(sessionID); mode != "" {
		return string(mode)
	}
	if sess, err := w.node.store.GetSession(ctx, sessionID); err == nil && sess != nil && sess.PermissionMode != "" {
		return sess.PermissionMode
	}
	return string(agent.PermissionInteractive)
}

func (w *DefaultRuntimeWiring) RunChildSession(
	ctx context.Context,
	childSessionID string,
	req subagent.SpawnRequest,
	readOnly bool,
	effectiveWorkDir string,
) (string, func(string), error) {
	parentSess, parentErr := w.node.store.GetSession(ctx, req.ParentSessionID)
	permMode := agent.PermissionMode(req.PermissionMode)
	if readOnly {
		permMode = agent.PermissionReadOnly
	} else if permMode == "" { // Resuming an existing child without a queued spawn.
		permMode = agent.PermissionMode(w.ParentPermissionMode(ctx, req.ParentSessionID))
	}

	var parentPtr *store.SessionRecord
	if parentErr == nil {
		parentPtr = parentSess
	}
	childProvID, childModelID, childEffort := w.resolveSubagentModel(ctx, parentPtr, req.AgentType, req.Model)

	// Persist child session with depth = ParentDepth + 1
	_, _ = w.node.store.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID:               childSessionID,
		RunnerID:         w.node.cfg.RunnerID,
		ParentSessionID:  req.ParentSessionID,
		ParentToolCallID: req.ParentToolCallID,
		Depth:            req.ParentDepth + 1,
		Title:            fmt.Sprintf("[%s] %s", req.AgentType, truncateStr(req.Prompt, 40)),
		WorkspacePath:    effectiveWorkDir,
		AgentProfileSlug: req.AgentType,
		ProviderID:       childProvID,
		ModelID:          childModelID,
		ThinkingEffort:   childEffort,
		PermissionMode:   string(permMode),
		Status:           "running",
	})

	msg, err := w.node.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID:        childSessionID,
		RunnerID:         w.node.cfg.RunnerID,
		WorkspacePath:    effectiveWorkDir,
		AgentProfileSlug: req.AgentType,
		ProviderID:       childProvID,
		ModelID:          childModelID,
		ThinkingEffort:   ai.ThinkingEffort(childEffort),
		PermissionMode:   string(permMode),
		Text:             req.Prompt,
	}, "subagent", w.node.IsOnline())

	if err != nil || msg == nil {
		return "", nil, err
	}
	return msg.PlainText(), nil, nil
}

func (w *DefaultRuntimeWiring) SteerChildSession(id, text string) bool {
	w.node.mu.Lock()
	as := w.node.activeSessions[id]
	w.node.mu.Unlock()
	if as == nil || as.loop == nil {
		return false
	}
	as.loop.Steer(ai.NewUserTextMessage(text))
	return true
}

func (w *DefaultRuntimeWiring) NotifyParentBackgroundDone(parentSessionID, subagentID, summary string) {
	if parentSessionID == "" {
		return
	}
	noteText := fmt.Sprintf("[Background subagent %s completed]\n%s", subagentID, summary)
	// Programmatic spawns have no run-scoped report queue. Never restart an
	// idle conversation to deliver a late child result.
	w.node.mu.Lock()
	parent := w.node.activeSessions[parentSessionID]
	w.node.mu.Unlock()
	if parent != nil && parent.loop != nil {
		parent.loop.EnqueueBackgroundNotification(subagentID, ai.NewUserTextMessage(noteText))
	}
}

func (w *DefaultRuntimeWiring) ListBackgroundSubagents(parentSessionID string) []protocol.BackgroundTaskInfo {
	if w.subMgr == nil {
		return nil
	}
	snaps := w.subMgr.ListRunningByParent(parentSessionID)
	out := make([]protocol.BackgroundTaskInfo, 0, len(snaps))
	for _, s := range snaps {
		title := strings.Join(strings.Fields(s.Prompt), " ")
		if runes := []rune(title); len(runes) > 80 {
			title = string(runes[:80]) + "..."
		}
		if title == "" {
			title = s.AgentType
		}
		out = append(out, protocol.BackgroundTaskInfo{
			TaskID:    s.SubagentID,
			Kind:      "local_agent",
			Title:     title,
			Status:    "running",
			StartedAt: s.StartedAt,
		})
	}
	return out
}

func (w *DefaultRuntimeWiring) CancelBackgroundSubagent(taskID, initiator string) (string, bool) {
	if w.subMgr == nil {
		return "", false
	}
	return w.subMgr.CancelByID(taskID, initiator)
}

func (w *DefaultRuntimeWiring) IsBackgroundSession(sessionID string) bool {
	if w.subMgr == nil {
		return false
	}
	return w.subMgr.IsBackgroundSession(sessionID)
}

func (w *DefaultRuntimeWiring) CancelAllBackgroundSubagents() {
	if w.subMgr != nil {
		w.subMgr.CancelAll()
	}
}

// --- SessionExtensionBuilder ---

type sessionUIBridge struct {
	node      *Node
	sessionID string
	hasUI     bool
}

func (b *sessionUIBridge) HasUI() bool { return b.hasUI && b.node.IsOnline() }

func (b *sessionUIBridge) Prompt(ctx context.Context, req protocol.UIPromptRequestPayload) (protocol.UIResolvePayload, error) {
	return b.node.RequestUIPrompt(ctx, b.sessionID, req)
}

func (b *sessionUIBridge) SetStatus(ctx context.Context, key, badge string, widget any) {
	b.node.EmitUIStatus(ctx, b.sessionID, key, badge, widget)
}

func (b *sessionUIBridge) SendUserMessage(text string) {
	go func() {
		_, _ = b.node.ExecutePrompt(context.Background(), protocol.PromptPayload{
			SessionID: b.sessionID,
			Text:      text,
		}, "chat", b.hasUI)
	}()
}

type sessionEnvKey struct{}

func (w *DefaultRuntimeWiring) PrepareSession(
	ctx context.Context,
	sess store.SessionRecord,
	node *Node,
	hasUI bool,
) ([]tools.Tool, []ai.SystemSection, agent.Hooks, func(), error) {
	uiBridge := &sessionUIBridge{node: node, sessionID: sess.ID, hasUI: hasUI}
	reg := extension.NewRegistry(sess.WorkspacePath, uiBridge)

	// Load local disk plugins (.nex/plugins > ~/.nex/plugins) first, then enabled TS/JS dynamic plugins from local SQLite snapshot
	seenPlugins := make(map[string]bool)
	var loadedPluginNames []string
	var failedPluginNames []string
	for _, pl := range extension.DiscoverLocalPlugins(sess.WorkspacePath, "") {
		seenPlugins[pl.Name] = true
		if err := reg.LoadTSPlugin(pl.Name, pl.SourceTS, ""); err != nil {
			log.Printf("[runner] failed to load local plugin %s (%s): %v", pl.Name, pl.FilePath, err)
			failedPluginNames = append(failedPluginNames, pl.Name)
		} else {
			loadedPluginNames = append(loadedPluginNames, pl.Name)
		}
	}
	if plugins, err := node.store.ListPlugins(ctx); err == nil {
		for _, pl := range plugins {
			if !pl.Enabled || seenPlugins[pl.Name] {
				continue
			}
			seenPlugins[pl.Name] = true
			if err := reg.LoadTSPlugin(pl.Name, pl.SourceTS, pl.CompiledJS); err != nil {
				log.Printf("[runner] failed to load registry plugin %s: %v", pl.Name, err)
				failedPluginNames = append(failedPluginNames, pl.Name)
			} else {
				loadedPluginNames = append(loadedPluginNames, pl.Name)
			}
		}
	}
	if node != nil {
		for _, b := range node.ListPluginBundles() {
			if !b.Enabled || b.RunnerJS == "" {
				continue
			}
			key := "bundle:" + b.ID
			if seenPlugins[key] {
				continue
			}
			seenPlugins[key] = true
			if err := reg.LoadTSPlugin(key, "", b.RunnerJS); err != nil {
				log.Printf("[runner] failed to load plugin bundle %s: %v", b.ID, err)
				failedPluginNames = append(failedPluginNames, key)
			} else {
				loadedPluginNames = append(loadedPluginNames, key)
			}
		}
	}
	for _, failName := range failedPluginNames {
		uiBridge.SetStatus(ctx, "plugin:"+failName, "load error", nil)
	}

	var extraTools []tools.Tool
	var extraSections []ai.SystemSection

	// Plugin bundle skills are materialized into <DataDir>/plugin-skills/ by
	// syncPluginBundleSkills and advertised in `available_skills` for progressive
	// disclosure instead of dumping full ContentMD into every turn's prompt.

	// 0. Hot-discover workspace/user .mcp.json servers & inject effective Vault credentials into MCP processes
	credEnv, ok := ctx.Value(sessionEnvKey{}).(map[string]string)
	if !ok {
		credEnv, _ = node.store.ResolveEffectiveEnv(ctx, node.cfg.RunnerID, sess.WorkspacePath, "chat", nil)
	}
	pool, releasePool := w.mcpPool.BindWorkspace(sess.WorkspacePath, codemode.DiscoverLocalMCPServers(sess.WorkspacePath, ""), credEnv)

	// 1. Mount MCP `codemode` sandbox tool (enforcing plugin hooks + interactive approvals on every inner call!)
	approver := &runnerApprover{node: node, sessionID: sess.ID, hasUI: hasUI}
	grants := node.getOrCreateApprovalGrants(sess.ID, sess.WorkspacePath)
	cmTool := codemode.NewTool(pool, codemode.NewSessionKV(), func(callCtx context.Context, fullName string, readOnly bool, args json.RawMessage) error {
		if ns, _, ok := strings.Cut(fullName, "."); ok && ns != "" {
			if !pool.IsNamespaceVisibleInWorkspace(ns, sess.WorkspacePath) {
				return fmt.Errorf("MCP server %q is hidden or disabled in workspace %s", ns, sess.WorkspacePath)
			}
		}
		dec, err := reg.OnToolCall(callCtx, fullName, args)
		if err != nil {
			return err
		}
		if dec.Block {
			return fmt.Errorf("blocked by plugin: %s", dec.Reason)
		}
		if readOnly {
			return nil
		}
		permMode := node.liveSessionPermissionMode(sess.ID)
		if permMode == "" {
			permMode = agent.PermissionMode(sess.PermissionMode)
		}
		switch {
		case permMode.AllowsUnattendedWrites():
			return nil
		case permMode == agent.PermissionInteractive:
			aprID := "apr_" + uuid.NewString()
			req := agent.ApprovalRequest{
				ApprovalID: aprID,
				SessionID:  sess.ID,
				ToolCallID: "cm_" + aprID,
				ToolName:   "codemode -> " + fullName,
				Arguments:  args,
			}
			if grants != nil {
				if grants.AutoApproved(req) {
					return nil
				}
				scope := grants.ApprovalScope(req)
				req.ApprovalScopeKind = scope.Kind
				req.ApprovalScopeValue = scope.Value
				req.ApprovalScopeLabel = scope.Label
				req.ApprovalWarning = scope.Warning
			}
			decision, err := approver.RequestApprovalDecision(callCtx, req)
			if err != nil {
				return err
			}
			if !decision.Approved {
				return fmt.Errorf("permission denied for %s: %s", fullName, decision.Reason)
			}
			if decision.ApproveScope && grants != nil {
				grants.RecordScopeApproval(req)
			}
			return nil
		default:
			return fmt.Errorf("permission denied: mode %q cannot call write MCP tool %s", permMode, fullName)
		}
	})
	cmTool.SetWorkspacePath(sess.WorkspacePath)
	cmTool.SetModelBridge(&codemode.ModelBridge{
		ResolveClassifier: node.resolveClassifierProvider,
		ResolveImage:      node.resolveImageProvider,
	})
	if node.cfg.Browser != nil && node.cfg.Browser.Enabled() {
		bTool := node.cfg.Browser.SessionTool(sess.ID, sess.WorkspacePath)
		cmTool.SetBrowserCaller(func(callCtx context.Context, action string, args map[string]any) (string, error) {
			payload := make(map[string]any, len(args)+1)
			for k, v := range args {
				payload[k] = v
			}
			payload["action"] = action
			rawArgs, err := json.Marshal(payload)
			if err != nil {
				return "", err
			}
			dec, err := reg.OnToolCall(callCtx, "browser", rawArgs)
			if err != nil {
				return "", err
			}
			if dec.Block {
				reason := dec.Reason
				if reason == "" {
					reason = "blocked by extension policy"
				}
				return "", fmt.Errorf("blocked by plugin: %s", reason)
			}
			if len(dec.UpdatedArgs) > 0 {
				rawArgs = dec.UpdatedArgs
			}
			if !bTool.IsReadOnly(rawArgs) {
				permMode := node.liveSessionPermissionMode(sess.ID)
				if permMode == "" {
					permMode = agent.PermissionMode(sess.PermissionMode)
				}
				switch {
				case permMode == agent.PermissionReadOnly:
					return "", fmt.Errorf("permission denied: session is in read-only mode")
				case permMode == agent.PermissionPlan:
					return "", fmt.Errorf("permission denied: session is in plan mode")
				case permMode.AllowsUnattendedWrites():
					// authorized
				case permMode == agent.PermissionInteractive:
					safeArgs := rawArgs
					if san, ok := bTool.(tools.ArgSanitizer); ok {
						safeArgs = san.SanitizeArgs(rawArgs)
					}
					aprID := "apr_" + uuid.NewString()
					req := agent.ApprovalRequest{
						ApprovalID: aprID,
						SessionID:  sess.ID,
						ToolCallID: "cm_browser_" + aprID,
						ToolName:   "browser",
						Arguments:  safeArgs,
					}
					if grants != nil && grants.AutoApproved(req) {
						break
					}
					if grants != nil {
						scope := grants.ApprovalScope(req)
						req.ApprovalScopeKind = scope.Kind
						req.ApprovalScopeValue = scope.Value
						req.ApprovalScopeLabel = scope.Label
						req.ApprovalWarning = scope.Warning
					}
					decision, err := approver.RequestApprovalDecision(callCtx, req)
					if err != nil {
						return "", err
					}
					if !decision.Approved {
						reason := decision.Reason
						if reason == "" {
							reason = "user rejected tool execution"
						}
						return "", fmt.Errorf("permission denied for browser.%s: %s", action, reason)
					}
					if decision.ApproveScope && grants != nil {
						grants.RecordScopeApproval(req)
					}
				default:
					return "", fmt.Errorf("permission denied: unsupported permission mode %q", permMode)
				}
			}
			res, err := bTool.Execute(callCtx, sess.WorkspacePath, rawArgs, nil)
			if err != nil {
				return "", err
			}
			if res.IsError {
				return "", fmt.Errorf("%s", res.Output)
			}
			return res.Output, nil
		})
	}
	extraTools = append(extraTools, cmTool)

	// 1b. Top-level MCP exposure, one discovery surface per server:
	//     - "deferred": Anthropic Tool Search — a single `tool_search` tool
	//       discovers tools on demand, and matched tools become first-class
	//       (mcp__<ns>__<tool>) for the rest of the session.
	//     - "direct": every tool is mounted upfront as a first-class top-level tool.
	//     The guard enforces workspace visibility; plugin OnToolCall hooks and
	//     interactive approval are handled by the agent loop (the adapter exposes
	//     HookToolName so policies still match "<ns>.<tool>").
	mcpVisibilityGuard := func(callCtx context.Context, fullName string, _ json.RawMessage) error {
		if ns, _, ok := strings.Cut(fullName, "."); ok && ns != "" {
			if !pool.IsNamespaceVisibleInWorkspace(ns, sess.WorkspacePath) {
				return fmt.Errorf("MCP server %q is hidden or disabled in workspace %s", ns, sess.WorkspacePath)
			}
		}
		return nil
	}
	if pool.HasDeferredExposureServers(sess.WorkspacePath) {
		extraTools = append(extraTools, codemode.NewToolSearchTool(pool, sess.WorkspacePath, sess.ID, mcpVisibilityGuard, w.mcpRetrieved))
	}
	if pool.HasDirectExposureServers(sess.WorkspacePath) {
		pool.HydrateLocalExposure(ctx, sess.WorkspacePath, "direct")
		for _, e := range pool.DirectToolEntries(sess.WorkspacePath) {
			extraTools = append(extraTools, codemode.NewMCPToolAdapter(pool, e, sess.WorkspacePath, mcpVisibilityGuard))
		}
	}

	if mcpSummary := pool.NamespaceSummaryPromptForWorkspace(sess.WorkspacePath); mcpSummary != "" {
		extraSections = append(extraSections, ai.SystemSection{
			Category: agent.CatMCPTools,
			Content:  mcpSummary,
		})
	}

	// 2. Mount concurrent Subagent tools ONLY if sess.Depth < max_depth (physical stripping at depth >= 1!)
	subTools := w.subMgr.ToolsForDepth(sess.ID, sess.Depth, func(status string) {
		raw, _ := json.Marshal(agent.Event{
			Type:   agent.EventSubagentProgress,
			Reason: status,
		})
		node.recordAndEmitSessionEvent(ctx, sess.ID, 0, string(agent.EventSubagentProgress), raw, nil)
	})
	extraTools = append(extraTools, subTools...)

	// 3. Mount plugin-registered custom tools + publish_artifact + teamwork tools + schedule_task
	extraTools = append(extraTools, reg.Tools()...)
	if node != nil && node.IsOnline() {
		rootSID := sess.ParentSessionID
		if strings.TrimSpace(rootSID) == "" {
			rootSID = sess.ID
		}
		extraTools = append(extraTools,
			&publishArtifactTool{wiring: w, sessionID: sess.ID},
			&teamTaskBoardTool{wiring: w, rootSessionID: rootSID, sessionID: sess.ID},
			&teamMailboxTool{wiring: w, rootSessionID: rootSID, sessionID: sess.ID},
		)
	}
	if sess.Depth == 0 {
		extraTools = append(extraTools, &scheduleTaskTool{
			node:           node,
			workspacePath:  sess.WorkspacePath,
			providerID:     sess.ProviderID,
			modelID:        sess.ModelID,
			thinkingEffort: sess.ThinkingEffort,
		})
	}

	return extraTools, extraSections, reg, releasePool, nil
}

func (w *DefaultRuntimeWiring) OnSnapshotApplied(ctx context.Context, snap *protocol.ConfigSnapshot) {
	if snap == nil {
		return
	}
	w.mcpPool.SyncServers(snap.MCPServers)
	if snap.MCPVisibilitySynced || snap.MCPVisibilityRules != nil {
		w.mcpPool.SyncVisibilityRules(snap.MCPVisibilityRules)
	}
	_ = w.cronEng.Reload(ctx, w.node.cfg.RunnerID)
}

func truncateStr(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "..."
}
