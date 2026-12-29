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

// acpForkMeta records an explicit user-initiated fork of an ACP session on the same
// runner, provider, and workspace until its first prompt either completes a native ACP
// `session/fork` or initializes a new ACP session seeded with the forked history.
type acpForkMeta struct {
	SourceSessionID string `json:"source_session_id"`
	Provider        string `json:"provider"`
	Workspace       string `json:"workspace"`
	AtTip           bool   `json:"at_tip,omitempty"`
	Empty           bool   `json:"empty,omitempty"`
	SourceTurn      int    `json:"source_turn,omitempty"`
	ForkMaxSeq      uint64 `json:"fork_max_seq,omitempty"`
	NativeTried     bool   `json:"native_tried,omitempty"`
}

const maxACPForkContextBytes = 32 * 1024

func acpForkKVKey(sessionID string) string {
	return "acp.fork." + sessionID
}

func (n *Node) waitPendingACPFork(ctx context.Context, sessionID string) error {
	n.mu.Lock()
	ch := n.pendingACPForks[sessionID]
	n.mu.Unlock()
	if ch == nil {
		return nil
	}
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// prepareACPForkState records local fork metadata for a newly synced ACP forked session
// and, for non-empty tip forks, proactively attempts a background native ACP `session/fork`
// so the forked session binds cleanly before the user's next turn (and before the source
// conversation can advance further).
func (n *Node) prepareACPForkState(ctx context.Context, forked store.SessionRecord, sourceSessionID string, atTip, isEmpty bool, forkMaxSeq uint64) {
	if forked.ID == "" || !strings.HasPrefix(forked.ProviderID, "acp:") {
		return
	}
	// Never overwrite an already-established ACP binding (idempotent re-sync).
	if raw, err := n.store.GetKVSetting(ctx, "acp.session."+forked.ID); err == nil && strings.TrimSpace(raw) != "" {
		return
	}
	cwd := forked.WorkspacePath
	if cwd != "" {
		if abs, err := filepath.Abs(cwd); err == nil {
			cwd = abs
		}
	}

	var srcBinding acpBinding
	srcValid := false
	if srcRaw, err := n.store.GetKVSetting(ctx, "acp.session."+sourceSessionID); err == nil && strings.TrimSpace(srcRaw) != "" {
		if json.Unmarshal([]byte(srcRaw), &srcBinding) == nil &&
			srcBinding.SessionID != "" &&
			srcBinding.Provider == forked.ProviderID &&
			sameNormalizedPath(srcBinding.Workspace, cwd) {
			srcValid = true
		}
	}

	meta := acpForkMeta{
		SourceSessionID: sourceSessionID,
		Provider:        forked.ProviderID,
		Workspace:       cwd,
		AtTip:           atTip && srcValid,
		Empty:           isEmpty,
		SourceTurn:      srcBinding.Turn,
		ForkMaxSeq:      forkMaxSeq,
	}
	if encoded, err := json.Marshal(meta); err == nil {
		_ = n.store.SetKVSetting(ctx, acpForkKVKey(forked.ID), string(encoded))
	}

	if isEmpty || !atTip || !srcValid || cwd == "" {
		return
	}

	n.mu.Lock()
	if n.pendingACPForks == nil {
		n.pendingACPForks = make(map[string]chan struct{})
	}
	if _, running := n.pendingACPForks[forked.ID]; running {
		n.mu.Unlock()
		return
	}
	// Don't compete with an active turn on the source session; executeACPPrompt will handle it safely.
	if n.activeSessions[sourceSessionID] != nil {
		n.mu.Unlock()
		return
	}
	done := make(chan struct{})
	n.pendingACPForks[forked.ID] = done
	n.mu.Unlock()

	go n.tryNativeACPForkBackground(forked, srcBinding, meta, cwd, done)
}

func (n *Node) tryNativeACPForkBackground(forked store.SessionRecord, srcBinding acpBinding, meta acpForkMeta, cwd string, done chan struct{}) {
	defer func() {
		n.mu.Lock()
		if n.pendingACPForks[forked.ID] == done {
			delete(n.pendingACPForks, forked.ID)
		}
		n.mu.Unlock()
		close(done)
	}()

	bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	markTried := func() {
		meta.NativeTried = true
		if encoded, err := json.Marshal(meta); err == nil {
			_ = n.store.SetKVSetting(context.Background(), acpForkKVKey(forked.ID), string(encoded))
		}
	}

	// Abort native fork if the source session already advanced past the fork turn.
	if curRaw, err := n.store.GetKVSetting(bgCtx, "acp.session."+meta.SourceSessionID); err != nil || strings.TrimSpace(curRaw) == "" {
		markTried()
		return
	} else {
		var curSrc acpBinding
		if json.Unmarshal([]byte(curRaw), &curSrc) != nil || curSrc.SessionID != srcBinding.SessionID || curSrc.Turn != meta.SourceTurn {
			markTried()
			return
		}
	}

	agentID := strings.TrimPrefix(forked.ProviderID, "acp:")
	cfg, ok := n.acpAgentConfig(bgCtx, agentID)
	if !ok {
		markTried()
		return
	}
	launchCmd, _ := acp.CommandForMode(agentID, cfg.Command, strings.TrimSpace(forked.AcpMode))
	var sessionEnv map[string]string
	if slices.Contains(cfg.Tools, "env") {
		sessionEnv, _ = n.store.ResolveEffectiveEnv(bgCtx, n.cfg.RunnerID, cwd, "chat", nil)
	}
	client, err := acp.StartWithOptions(bgCtx, agentID, launchCmd, cwd, sessionEnv, nil)
	if err != nil {
		markTried()
		return
	}
	defer client.Close()

	if !client.Capabilities().Fork {
		markTried()
		return
	}

	var forkRes struct {
		SessionID string `json:"sessionId"`
	}
	if err := client.Call(bgCtx, "session/fork", map[string]any{
		"sessionId":  srcBinding.SessionID,
		"cwd":        cwd,
		"mcpServers": []any{},
	}, &forkRes); err != nil || strings.TrimSpace(forkRes.SessionID) == "" {
		markTried()
		return
	}

	newBinding := acpBinding{
		SessionID:     strings.TrimSpace(forkRes.SessionID),
		Provider:      forked.ProviderID,
		Workspace:     cwd,
		Turn:          srcBinding.Turn,
		ContextWindow: srcBinding.ContextWindow,
		ContextDigest: srcBinding.ContextDigest,
	}
	if encoded, err := json.Marshal(newBinding); err == nil {
		if n.store.SetKVSetting(bgCtx, "acp.session."+forked.ID, string(encoded)) == nil {
			_ = n.store.SetKVSetting(bgCtx, acpForkKVKey(forked.ID), "")
		}
	}
}

// buildACPForkContextReminder reconstructs a bounded transcript up to maxSeq so a forked ACP
// session whose agent cannot natively fork at that point retains full conversational continuity
// on its first turn (strictly within the same runner, provider, and workspace).
func buildACPForkContextReminder(ctx context.Context, st *store.Store, sessionID string, maxSeq uint64) string {
	evs, err := st.ListSessionEventsAfter(ctx, sessionID, 0)
	if err != nil || len(evs) == 0 {
		return ""
	}
	type turnEntry struct {
		role string
		text string
	}
	var turns []turnEntry
	for _, ev := range evs {
		if maxSeq > 0 && ev.Seq > maxSeq {
			break
		}
		if ev.EventType != string(agent.EventMessageEnd) || len(ev.Payload) == 0 {
			continue
		}
		var env struct {
			Message *ai.Message `json:"message"`
		}
		if json.Unmarshal(ev.Payload, &env) != nil || env.Message == nil {
			continue
		}
		role := string(env.Message.Role)
		if role != string(ai.RoleUser) && role != string(ai.RoleAssistant) {
			continue
		}
		text := strings.TrimSpace(env.Message.PlainText())
		if text == "" {
			var toolNames []string
			for _, b := range env.Message.Content {
				if b.Type == ai.BlockToolCall && b.ToolName != "" {
					toolNames = append(toolNames, b.ToolName)
				}
			}
			if len(toolNames) > 0 {
				text = "[called tools: " + strings.Join(toolNames, ", ") + "]"
			}
		}
		if text == "" {
			continue
		}
		const maxPerTurn = 4096
		if len(text) > maxPerTurn {
			text = text[:maxPerTurn] + "\n...[truncated]"
		}
		label := "User"
		if role == string(ai.RoleAssistant) {
			label = "Assistant"
		}
		turns = append(turns, turnEntry{role: label, text: text})
	}
	if len(turns) == 0 {
		return ""
	}

	const header = "<forked-session-context>\nThis conversation was branched from an earlier session at a prior point in its history.\nBelow is the conversation transcript up to the fork point so you have continuity before responding to the user's next message:\n\n"
	const footer = "\n</forked-session-context>"
	budget := maxACPForkContextBytes - len(header) - len(footer)

	formatEntry := func(e turnEntry) string {
		return "[" + e.role + "]\n" + e.text
	}

	// Keep as many most-recent turns as fit; if older turns are dropped, try to preserve the first turn too.
	var tailParts []string
	used := 0
	firstKept := len(turns)
	for i := len(turns) - 1; i >= 0; i-- {
		part := formatEntry(turns[i])
		need := len(part) + 2
		if len(tailParts) > 0 && used+need > budget {
			break
		}
		if len(tailParts) == 0 && need > budget && budget > 64 {
			part = part[:budget-16] + "\n...[truncated]"
			need = len(part) + 2
		}
		tailParts = append(tailParts, part)
		used += need
		firstKept = i
	}
	slices.Reverse(tailParts)

	var bodyParts []string
	if firstKept > 0 {
		firstPart := formatEntry(turns[0])
		const omittedNote = "[... earlier turns omitted for brevity ...]"
		if firstKept > 1 && used+len(firstPart)+len(omittedNote)+6 <= budget {
			bodyParts = append(bodyParts, firstPart, omittedNote)
		} else {
			bodyParts = append(bodyParts, omittedNote)
		}
	}
	bodyParts = append(bodyParts, tailParts...)

	return header + strings.Join(bodyParts, "\n\n") + footer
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
	req, opts, err := acpApproval(params)
	if err != nil || opts.AllowOnce == "" {
		return acpDecision(opts.DenyOnce), nil
	}
	req.SessionID = r.approver.sessionID
	decision, err := r.approver.RequestApprovalDecision(ctx, req)
	if err != nil || ctx.Err() != nil {
		return acpDecision(""), nil
	}
	if decision.Approved {
		if decision.ApproveScope && opts.AllowAlways != "" {
			return acpDecision(opts.AllowAlways), nil
		}
		return acpDecision(opts.AllowOnce), nil
	}
	return acpDecision(opts.DenyOnce), nil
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
	if err := n.waitPendingACPFork(ctx, p.SessionID); err != nil {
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
	var pendingFork *acpForkMeta
	var forkContextReminder string
	if old != nil && binding.SessionID == "" && !reanchoredFromDeletedWT {
		// Subagent launchers (local RunChildSession and remote handleIncomingTeamSpawn)
		// pre-register the child session record (Depth > 0) before the first turn runs,
		// so a brand-new child with zero recorded events is allowed to start a new ACP session.
		// Explicitly forked sessions carry a same-runner/same-provider/same-workspace
		// `acp.fork.<id>` marker so they can perform native ACP `session/fork` or seed a
		// fresh ACP session with the truncated history up to the fork point.
		// Any other existing root session or session whose binding was lost still fails closed.
		allowFreshChild := false
		if old.Depth > 0 {
			if evs, evErr := n.store.ListSessionEventsAfter(ctx, p.SessionID, 0); evErr == nil && len(evs) == 0 {
				allowFreshChild = true
			}
		}
		if !allowFreshChild {
			if forkRaw, fErr := n.store.GetKVSetting(ctx, acpForkKVKey(p.SessionID)); fErr == nil && strings.TrimSpace(forkRaw) != "" {
				var fm acpForkMeta
				if json.Unmarshal([]byte(forkRaw), &fm) == nil && fm.SourceSessionID != "" {
					if fm.Provider != p.ProviderID || !sameNormalizedPath(fm.Workspace, cwd) {
						return nil, errors.New("ACP: start a new session to change execution backend, runner or workspace")
					}
					pendingFork = &fm
					if !fm.Empty {
						// Capture history BEFORE emitting the new user prompt event below.
						forkContextReminder = buildACPForkContextReminder(ctx, n.store, p.SessionID, fm.ForkMaxSeq)
					}
				}
			}
		}
		if !allowFreshChild && pendingFork == nil {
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
	usedNativeFork := false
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
	if binding.SessionID == "" && pendingFork != nil && pendingFork.AtTip && !pendingFork.Empty && !pendingFork.NativeTried && caps.Fork {
		if srcRaw, sErr := n.store.GetKVSetting(ctx, "acp.session."+pendingFork.SourceSessionID); sErr == nil && strings.TrimSpace(srcRaw) != "" {
			var srcBinding acpBinding
			if json.Unmarshal([]byte(srcRaw), &srcBinding) == nil &&
				srcBinding.SessionID != "" &&
				srcBinding.Provider == p.ProviderID &&
				sameNormalizedPath(srcBinding.Workspace, cwd) &&
				srcBinding.Turn == pendingFork.SourceTurn {
				forkParams := map[string]any{
					"sessionId":  srcBinding.SessionID,
					"cwd":        cwd,
					"mcpServers": servers,
				}
				var forkResult json.RawMessage
				if fErr := client.Call(setupCtx, "session/fork", forkParams, &forkResult); fErr == nil {
					var remote struct {
						SessionID string `json:"sessionId"`
					}
					if json.Unmarshal(forkResult, &remote) == nil && strings.TrimSpace(remote.SessionID) != "" {
						result = forkResult
						method = "session/fork"
						usedNativeFork = true
						binding = acpBinding{
							SessionID:     strings.TrimSpace(remote.SessionID),
							Provider:      p.ProviderID,
							Workspace:     cwd,
							Turn:          srcBinding.Turn + 1,
							ContextWindow: srcBinding.ContextWindow,
							ContextDigest: srcBinding.ContextDigest,
						}
						forkContextReminder = ""
					}
				}
			}
		}
	}
	if !usedNativeFork {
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
	}
	encoded, _ := json.Marshal(binding)
	if err = n.store.SetKVSetting(ctx, key, string(encoded)); err != nil {
		return nil, err
	}
	if pendingFork != nil {
		_ = n.store.SetKVSetting(ctx, acpForkKVKey(p.SessionID), "")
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
		if forkContextReminder != "" {
			txt := forkContextReminder
			if redactor != nil {
				txt = redactor.Redact(txt)
			}
			forkContextReminder = ""
			blocks = append([]map[string]any{{"type": "text", "text": txt}}, blocks...)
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
