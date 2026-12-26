package runner

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nex-harness/nex/pkg/acp"
	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

// A CLI owns its own conversation. Only bind the opaque ID locally, never
// replay the transcript from Nex into a new (possibly different) account.
type acpBinding struct {
	SessionID     string  `json:"session_id"`
	Provider      string  `json:"provider"`
	Workspace     string  `json:"workspace"`
	Turn          int     `json:"turn"`
	ContextWindow int     `json:"context_window,omitempty"`
	LastCostUSD   float64 `json:"last_cost_usd,omitempty"`
	ContextDigest string  `json:"context_digest,omitempty"`
}

type acpInput struct {
	msg    ai.Message
	taskID string
}

type acpRun struct {
	mu       sync.Mutex
	queue    []acpInput
	ready    chan struct{}
	events   *acpEvents
	id       string
	permMode agent.PermissionMode
	mcpLoop  *agent.Loop
	approver runnerApprover
	reports  interface {
		TakeReports() ([]ai.Message, <-chan struct{})
	}
}

func acpToolPermissionMode(launchCmd, requestedMode, reportedMode string) agent.PermissionMode {
	switch acp.ResolveModePermission(launchCmd, requestedMode, reportedMode) {
	case acp.ModePermissionFullAccess:
		return agent.PermissionFullAccess
	case acp.ModePermissionReadOnly:
		return agent.PermissionReadOnly
	default:
		return agent.PermissionInteractive
	}
}

// ACP owns its permission mode via session.acp_mode / launch flags; exposed Nex
// MCP tools and delegated children inherit the effective permission tier.
func (r *acpRun) PermissionMode() agent.PermissionMode {
	r.mu.Lock()
	mode := r.permMode
	r.mu.Unlock()
	if mode == "" {
		return agent.PermissionInteractive
	}
	return mode
}

func (*acpRun) SetPermissionMode(agent.PermissionMode) {}

func (r *acpRun) setEffectivePermissionMode(mode agent.PermissionMode) {
	if mode == "" {
		mode = agent.PermissionInteractive
	}
	r.mu.Lock()
	r.permMode = mode
	loop := r.mcpLoop
	r.mu.Unlock()
	if loop != nil {
		loop.SetPermissionMode(mode)
	}
}

func (r *acpRun) attachMCPLoop(loop *agent.Loop) {
	if loop == nil {
		return
	}
	r.mu.Lock()
	r.mcpLoop = loop
	mode := r.permMode
	r.mu.Unlock()
	if mode != "" {
		loop.SetPermissionMode(mode)
	}
}

func (r *acpRun) Steer(msg ai.Message)    { r.FollowUp(msg) }
func (r *acpRun) FollowUp(msg ai.Message) { r.EnqueueBackgroundNotification("", msg) }
func (r *acpRun) EnqueueBackgroundNotification(taskID string, msg ai.Message) {
	r.mu.Lock()
	r.queue = append(r.queue, acpInput{msg, taskID})
	r.mu.Unlock()
	select {
	case r.ready <- struct{}{}:
	default:
	}
}
func (r *acpRun) CancelBackgroundNotification(taskID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, pending := range r.queue {
		if taskID != "" && pending.taskID == taskID {
			r.queue = slices.Delete(r.queue, i, i+1)
			return true
		}
	}
	return false
}

// Wait only for children spawned by this run. A late completion after abort
// cannot wake an idle session or leak into a later user request.
func (r *acpRun) next(ctx context.Context) (ai.Message, bool) {
	for ctx.Err() == nil {
		r.mu.Lock()
		if len(r.queue) > 0 {
			msg := r.queue[0].msg
			r.queue = r.queue[1:]
			r.mu.Unlock()
			return msg, true
		}
		r.mu.Unlock()
		if r.reports == nil {
			break
		}
		msgs, done := r.reports.TakeReports()
		if len(msgs) > 0 {
			var lines []string
			for _, m := range msgs {
				lines = append(lines, m.PlainText())
			}
			return ai.NewUserTextMessage(strings.Join(lines, "\n")), true
		}
		if done == nil {
			break
		}
		select {
		case <-ctx.Done():
		case <-r.ready:
		case <-done:
		}
	}
	return ai.Message{}, false
}

func (r *acpRun) handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	var scope struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(params, &scope); err != nil {
		return nil, err
	}
	r.mu.Lock()
	active := r.id != "" && r.id == scope.SessionID && r.events != nil
	if method == "session/update" {
		// load may replay the entire history before setup returns.
		if active {
			r.events.update(params)
		}
		r.mu.Unlock()
		return nil, nil
	}
	r.mu.Unlock()
	if method != "session/request_permission" {
		return nil, fmt.Errorf("unsupported ACP method %q", method)
	}
	if !active {
		return acpDecision(""), nil
	}
	req, allow, deny, err := acpApproval(params)
	if err != nil || allow == "" {
		return acpDecision(deny), nil
	}
	req.SessionID = r.approver.sessionID
	ok, _, err := r.approver.RequestApproval(ctx, req)
	if err != nil || ctx.Err() != nil {
		return acpDecision(""), nil
	}
	if ok {
		return acpDecision(allow), nil
	}
	return acpDecision(deny), nil
}

func (n *Node) executeACPPrompt(ctx context.Context, p protocol.PromptPayload, dir, triggerSource string, hasUI bool, old *store.SessionRecord, lookupErr error) (reply *ai.Message, runErr error) {
	var sess store.SessionRecord
	var binding acpBinding
	var started bool
	var redactor *tools.SecretRedactor
	parent := ctx
	persist := context.WithoutCancel(ctx)
	emit := func(ev agent.Event) {
		var meta *store.SessionRecord
		if ev.Type == agent.EventAgentStart {
			meta = &sess
		}
		ev.TurnIdx = binding.Turn
		data, _ := json.Marshal(struct {
			agent.Event
			Meta *store.SessionRecord `json:"session_meta,omitempty"`
		}{ev, meta})
		n.recordAndEmitSessionEvent(persist, p.SessionID, ev.TurnIdx, string(ev.Type), data, nil)
	}
	defer func() {
		end := agent.Event{Type: agent.EventAgentEnd, Reason: "completed"}
		if runErr != nil {
			errText := runErr.Error()
			if redactor != nil {
				errText = redactor.Redact(errText)
			}
			end.Reason, end.Error = "error", errText
		}
		if parent.Err() != nil || errors.Is(runErr, context.Canceled) {
			end.Reason, end.Error = "aborted", ""
		}
		if started {
			n.mu.Lock()
			delete(n.activeSessions, p.SessionID)
			n.mu.Unlock()
			sess.Status = "idle"
			_, _ = n.store.CreateOrUpdateSession(persist, sess)
			n.reconcileSessionWorktree(persist, sess)
		}
		emit(end)
	}()
	if lookupErr != nil && !errors.Is(lookupErr, sql.ErrNoRows) {
		return nil, lookupErr
	}
	reanchoredFromDeletedWT := false
	if old != nil {
		sess = *old
		if p.ProviderID == "" {
			p.ProviderID = sess.ProviderID
		}
		if p.ModelID == "" {
			p.ModelID = sess.ModelID
		}
		if p.WorkspacePath == "" && sess.WorkspacePath != "" {
			dir = sess.WorkspacePath
		}
		if sess.RunnerID != n.cfg.RunnerID || sess.ProviderID != p.ProviderID {
			return nil, errors.New("ACP: start a new session to change execution backend, runner or workspace")
		}
		projPath := strings.TrimSpace(p.ProjectPath)
		if projPath == "" {
			projPath = strings.TrimSpace(sess.ProjectPath)
		}
		effectiveWTID := strings.TrimSpace(p.WorktreeID)
		if effectiveWTID == "" {
			effectiveWTID = strings.TrimSpace(sess.WorktreeID)
		}
		// Case 1: The target worktree directory itself was deleted on disk before this turn.
		if effectiveWTID != "" && dir != "" && projPath != "" {
			if _, statErr := os.Stat(dir); os.IsNotExist(statErr) {
				if info, pErr := os.Stat(projPath); pErr == nil && info.IsDir() {
					if n.cfg.Worktree != nil {
						n.cfg.Worktree.SyncWorktree(ctx, effectiveWTID, dir, projPath)
					} else {
						n.emitWorktreeRemoved(effectiveWTID)
					}
					dir = projPath
					sess.WorktreeID = ""
					sess.ProjectPath = projPath
					reanchoredFromDeletedWT = true
					n.emitSessionUpdated(p.SessionID, "", projPath, projPath)
				}
			}
		}
		// Case 2: Server/UI already unbound the deleted worktree back to ProjectPath while Runner's local record still points at the missing worktree.
		if !reanchoredFromDeletedWT && !sameNormalizedPath(sess.WorkspacePath, dir) {
			if sess.WorktreeID != "" && projPath != "" && sameNormalizedPath(dir, projPath) {
				if _, statErr := os.Stat(sess.WorkspacePath); os.IsNotExist(statErr) {
					if info, pErr := os.Stat(projPath); pErr == nil && info.IsDir() {
						sess.WorktreeID = ""
						sess.ProjectPath = projPath
						reanchoredFromDeletedWT = true
					}
				}
			}
		}
		if !reanchoredFromDeletedWT && !sameNormalizedPath(sess.WorkspacePath, dir) {
			return nil, errors.New("ACP: start a new session to change execution backend, runner or workspace")
		}
		if !reanchoredFromDeletedWT && sess.WorktreeID == "" && strings.TrimSpace(p.WorktreeID) != "" {
			sess.WorktreeID = strings.TrimSpace(p.WorktreeID)
		}
		if sess.ProjectPath == "" && projPath != "" {
			sess.ProjectPath = projPath
		}
		if sess.SourcePluginID == "" && strings.TrimSpace(p.SourcePluginID) != "" {
			sess.SourcePluginID = strings.TrimSpace(p.SourcePluginID)
		}
		if sess.ExternalKey == "" && strings.TrimSpace(p.ExternalKey) != "" {
			sess.ExternalKey = strings.TrimSpace(p.ExternalKey)
		}
	} else {
		title, _ := buildUserTurnText(p.Text)
		wtID := strings.TrimSpace(p.WorktreeID)
		projPath := strings.TrimSpace(p.ProjectPath)
		if wtID != "" && dir != "" && projPath != "" {
			if _, statErr := os.Stat(dir); os.IsNotExist(statErr) {
				if info, pErr := os.Stat(projPath); pErr == nil && info.IsDir() {
					if n.cfg.Worktree != nil {
						n.cfg.Worktree.SyncWorktree(ctx, wtID, dir, projPath)
					} else {
						n.emitWorktreeRemoved(wtID)
					}
					dir = projPath
					wtID = ""
					n.emitSessionUpdated(p.SessionID, "", projPath, projPath)
				}
			}
		}
		sess = store.SessionRecord{
			ID:               p.SessionID,
			RunnerID:         n.cfg.RunnerID,
			Title:            title,
			WorktreeID:       wtID,
			ProjectPath:      projPath,
			AgentProfileSlug: p.AgentProfileSlug,
			SourcePluginID:   strings.TrimSpace(p.SourcePluginID),
			ExternalKey:      strings.TrimSpace(p.ExternalKey),
		}
	}
	if p.PermissionMode == string(agent.PermissionReadOnly) || p.PermissionMode == string(agent.PermissionPlan) {
		return nil, errors.New("ACP: this backend cannot guarantee Nex read-only or plan mode")
	}
	trimmedPrompt := strings.TrimSpace(p.Text)
	if trimmedPrompt == "/compact" || strings.HasPrefix(trimmedPrompt, "/compact ") || trimmedPrompt == "/goal" || strings.HasPrefix(trimmedPrompt, "/goal ") {
		return nil, errors.New("ACP: /goal and /compact are native Nex commands and unavailable in ACP sessions")
	}
	agentID := strings.TrimPrefix(p.ProviderID, "acp:")
	cfg, ok := n.acpAgentConfig(ctx, agentID)
	if !ok {
		return nil, fmt.Errorf("ACP: %q is not enabled on this runner", agentID)
	}
	cwd, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	key := "acp.session." + p.SessionID
	raw, err := n.store.GetKVSetting(ctx, key)
	if err != nil {
		return nil, err
	}
	if raw != "" {
		if json.Unmarshal([]byte(raw), &binding) != nil || old == nil || binding.Provider != p.ProviderID || binding.SessionID == "" {
			return nil, errors.New("ACP: invalid session binding, start a new conversation")
		}
		if !sameNormalizedPath(binding.Workspace, cwd) {
			// When the previous worktree bound to this ACP session no longer exists on disk
			// and the session has fallen back to its parent ProjectPath, start a fresh ACP
			// backend session anchored in cwd instead of failing on a dead directory.
			canReanchor := binding.Workspace != "" &&
				(reanchoredFromDeletedWT || (sess.ProjectPath != "" && sameNormalizedPath(cwd, sess.ProjectPath)))
			if canReanchor {
				if _, statErr := os.Stat(binding.Workspace); os.IsNotExist(statErr) {
					reanchoredFromDeletedWT = true
					binding.SessionID = ""
					binding.Workspace = cwd
					sess.WorktreeID = ""
				}
			}
			if !reanchoredFromDeletedWT {
				return nil, errors.New("ACP: invalid session binding, start a new conversation")
			}
		}
	}
	if old != nil && binding.SessionID == "" && !reanchoredFromDeletedWT {
		// Subagent launchers (local RunChildSession and remote handleIncomingTeamSpawn)
		// pre-register the child session record (Depth > 0) before the first turn runs,
		// so a brand-new child with zero recorded events is allowed to start a new ACP session.
		// Any existing root session or session that already has transcript events must still
		// fail closed if its external ACP binding was lost.
		allowFreshChild := false
		if old.Depth > 0 {
			if evs, evErr := n.store.ListSessionEventsAfter(ctx, p.SessionID, 0); evErr == nil && len(evs) == 0 {
				allowFreshChild = true
			}
		}
		if !allowFreshChild {
			return nil, errors.New("ACP: missing session binding for existing conversation, start a new session")
		}
	}
	if p.ModelID == "" {
		p.ModelID = "default"
	}
	wantACPMode := strings.TrimSpace(p.ACPMode)
	if wantACPMode == "" && old != nil {
		wantACPMode = strings.TrimSpace(sess.AcpMode)
	}
	sess.WorkspacePath, sess.ProviderID, sess.ModelID = cwd, p.ProviderID, p.ModelID
	sess.Status, sess.ThinkingEffort, sess.PermissionMode = "running", string(p.ThinkingEffort), string(agent.PermissionInteractive)
	sess.AcpMode = wantACPMode
	sess, err = n.store.CreateOrUpdateSession(ctx, sess)
	if err != nil {
		return nil, err
	}
	if reanchoredFromDeletedWT {
		if bound, bErr := n.store.BindSessionWorktree(ctx, sess.ID, "", cwd, sess.ProjectPath); bErr == nil && bound != nil {
			sess = *bound
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	launchCmd, effectiveACPMode := acp.CommandForMode(agentID, cfg.Command, wantACPMode)
	r := &acpRun{
		ready:    make(chan struct{}, 1),
		permMode: acpToolPermissionMode(launchCmd, wantACPMode, ""),
		approver: runnerApprover{node: n, sessionID: p.SessionID, hasUI: hasUI},
	}
	n.mu.Lock()
	n.activeSessions[p.SessionID] = &activeSession{record: sess, loop: r, cancel: cancel}
	n.mu.Unlock()
	started = true
	binding.Turn++
	emit(agent.Event{Type: agent.EventAgentStart})
	msg := ai.NewUserTextMessage(p.Text)
	msg.Content = append(msg.Content, p.Images...)
	emit(agent.Event{Type: agent.EventMessageEnd, Message: &msg})
	var sessionEnv map[string]string
	var configuredEnvKeys []string
	if slices.Contains(cfg.Tools, "env") {
		sessionEnv, configuredEnvKeys = n.store.ResolveEffectiveEnv(ctx, n.cfg.RunnerID, cwd, triggerSource, p.CronCredentialIDs)
		redactor = tools.NewSecretRedactor(sessionEnv)
	}
	client, err := acp.StartWithOptions(ctx, agentID, launchCmd, cwd, sessionEnv, r.handle)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	caps := client.Capabilities()
	if acpHasMCPToolGroups(cfg.Tools) && !caps.HTTP {
		return nil, errors.New("ACP: agent has no HTTP MCP support for the requested Nex tools")
	}
	mcpCtx := context.WithValue(ctx, acpRunKey{}, r)
	if len(sessionEnv) > 0 {
		mcpCtx = context.WithValue(mcpCtx, sessionEnvKey{}, sessionEnv)
	}
	servers, cleanup, err := n.startACPMCP(mcpCtx, sess, cfg, hasUI)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	if servers == nil {
		servers = []map[string]any{}
	}
	params := map[string]any{"cwd": cwd, "mcpServers": servers}
	method := "session/new"
	if binding.SessionID != "" {
		params["sessionId"] = binding.SessionID
		switch {
		case caps.Resume:
			method = "session/resume"
		case caps.Load:
			method = "session/load"
		default:
			return nil, errors.New("ACP: agent cannot resume this session")
		}
	}
	setupCtx, done := context.WithTimeout(ctx, 60*time.Second)
	defer done()
	var result json.RawMessage
	if err = client.Call(setupCtx, method, params, &result); err != nil {
		return nil, fmt.Errorf("ACP %s: %w", method, err)
	}
	if method == "session/new" {
		var remote struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(result, &remote) != nil || remote.SessionID == "" {
			return nil, errors.New("ACP: missing session ID")
		}
		binding.SessionID, binding.Provider, binding.Workspace = remote.SessionID, p.ProviderID, cwd
	}
	encoded, _ := json.Marshal(binding)
	if err = n.store.SetKVSetting(ctx, key, string(encoded)); err != nil {
		return nil, err
	}
	if err = configureACPSession(setupCtx, client, binding.SessionID, result, p.ModelID, string(p.ThinkingEffort), effectiveACPMode); err != nil {
		return nil, err
	}
	if w := acpReportedContextWindow(result, p.ModelID); w > 0 && binding.ContextWindow != w {
		binding.ContextWindow = w
		if encoded, mErr := json.Marshal(binding); mErr == nil {
			_ = n.store.SetKVSetting(ctx, key, string(encoded))
		}
	}
	r.setEffectivePermissionMode(acpToolPermissionMode(launchCmd, wantACPMode, acpReportedMode(result)))
	done()
	reanchorNotified := false
	contextReminder, contextDigest := buildACPContextReminder(ctx, n, cfg, cwd, configuredEnvKeys)
	shouldSendContext := contextReminder != "" && (method == "session/new" || binding.ContextDigest != contextDigest)
	for {
		blocks, err := acpContent(msg, caps.Image)
		if err != nil {
			return nil, err
		}
		if reanchoredFromDeletedWT && !reanchorNotified {
			reanchorNotified = true
			blocks = append(blocks, map[string]any{
				"type": "text",
				"text": fmt.Sprintf("<system-reminder>\nThe previous isolated Git worktree for this conversation was deleted on disk. This ACP session has been re-anchored to the main repository workspace (%s).\n</system-reminder>", cwd),
			})
		}
		if shouldSendContext {
			shouldSendContext = false
			blocks = append(blocks, map[string]any{"type": "text", "text": contextReminder})
			if binding.ContextDigest != contextDigest {
				binding.ContextDigest = contextDigest
				if encoded, mErr := json.Marshal(binding); mErr == nil {
					_ = n.store.SetKVSetting(persist, key, string(encoded))
				}
			}
		}
		if slices.Contains(cfg.Tools, "sessions") {
			if reminder := tools.BuildReferencedSessionReminder(ctx, &runnerSessionLookup{node: n}, msg.PlainText()); reminder != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": reminder})
			}
		}
		if reminder := buildACPMCPPromptReminder(cfg, hasUI); reminder != "" {
			blocks = append(blocks, map[string]any{"type": "text", "text": reminder})
		}
		emit(agent.Event{Type: agent.EventTurnStart})
		turnStart := time.Now()
		r.mu.Lock()
		r.id, r.events = binding.SessionID, newACPEventsWithRedactor(emit, redactor)
		r.mu.Unlock()
		var response struct {
			StopReason string         `json:"stopReason"`
			Usage      *acpTokenUsage `json:"usage,omitempty"`
			Cost       *acpCost       `json:"cost,omitempty"`
			Meta       *acpPromptMeta `json:"_meta,omitempty"`
		}
		err = client.Call(ctx, "session/prompt", map[string]any{"sessionId": binding.SessionID, "prompt": blocks}, &response)
		if ctx.Err() != nil {
			_ = client.Notify("session/cancel", map[string]any{"sessionId": binding.SessionID})
			err = ctx.Err()
		}
		r.mu.Lock()
		usageSnap := r.events.usageSnapshot()
		reply = r.events.finishWithError(err != nil || response.StopReason == "cancelled")
		r.events = nil
		r.mu.Unlock()
		respUsage := response.Usage
		if respUsage == nil && response.Meta != nil {
			respUsage = response.Meta.resolveUsage()
		}
		respCost := response.Cost
		if respCost == nil && response.Meta != nil {
			respCost = response.Meta.Cost
		}
		tel, nextWindow, nextLastCost := buildACPTurnTelemetry(
			sess,
			binding.Turn,
			triggerSource,
			usageSnap,
			respUsage,
			respCost,
			binding.ContextWindow,
			binding.LastCostUSD,
			turnStart,
		)
		if tel != nil {
			if nextWindow != binding.ContextWindow || nextLastCost != binding.LastCostUSD {
				binding.ContextWindow = nextWindow
				binding.LastCostUSD = nextLastCost
				if encoded, mErr := json.Marshal(binding); mErr == nil {
					_ = n.store.SetKVSetting(persist, key, string(encoded))
				}
			}
			if tel.TotalContextTokens > 0 {
				sess.LatestContextTokens = tel.TotalContextTokens
			}
			if tel.ContextWindow > 0 {
				sess.ContextWindowLimit = tel.ContextWindow
			}
			_ = n.store.RecordTurnTelemetry(persist, *tel)
		}
		emit(agent.Event{Type: agent.EventTurnEnd, Reason: response.StopReason, Telemetry: tel})
		if err != nil {
			return reply, err
		}
		switch response.StopReason {
		case "cancelled":
			return reply, context.Canceled
		case "end_turn":
		default:
			return reply, fmt.Errorf("ACP: agent stopped (%s)", response.StopReason)
		}
		msg, ok = r.next(ctx)
		if !ok {
			return reply, ctx.Err()
		}
		binding.Turn++
		if encoded, mErr := json.Marshal(binding); mErr == nil {
			_ = n.store.SetKVSetting(persist, key, string(encoded))
		}
		emit(agent.Event{Type: agent.EventMessageEnd, Message: &msg})
	}
}

type acpRunKey struct{}

func bindACPReports(ctx context.Context, tl tools.Tool) {
	if r, _ := ctx.Value(acpRunKey{}).(*acpRun); r != nil {
		r.reports, _ = tl.(interface {
			TakeReports() ([]ai.Message, <-chan struct{})
		})
	}
}
