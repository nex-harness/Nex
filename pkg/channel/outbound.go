package channel

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/appplugin"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

type sessionProjection struct {
	hub        *Hub
	instanceID string
	chatKey    string
	chatType   string
	chatID     string
	threadID   string
	replyMode  string

	mu sync.Mutex

	inst      store.ChannelInstanceRecord
	manifest  *appplugin.Manifest
	secrets   map[string]string
	sessionID string
	running   bool

	// Streaming message state (sealed immediately whenever a blocking interaction arrives)
	streamBuf       strings.Builder
	streamMsgID     string
	lastFlushedText string
	lastFlushAt     time.Time
	flushTimer      *time.Timer

	// Non-streaming turn accumulation
	turnFinalText string
	toolSummaries []string
	planNotified  bool

	// Active blocking interaction (approval / ui_prompt / plan_approval)
	pendingID    string
	pendingToken string
	pendingMsgID string
}

func projectionKey(instanceID, chatKey string) string {
	return instanceID + "\x00" + chatKey
}

func (h *Hub) getProjection(instanceID, chatKey string) *sessionProjection {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.projections[projectionKey(instanceID, chatKey)]
}

func (h *Hub) ensureProjection(inst store.ChannelInstanceRecord, b *store.ChannelBindingRecord, sessionID string) *sessionProjection {
	key := projectionKey(inst.ID, b.ChatKey)
	h.mu.Lock()
	defer h.mu.Unlock()
	proj := h.projections[key]
	if proj != nil && proj.sessionID != sessionID {
		if set := h.sessionIndex[proj.sessionID]; set != nil {
			delete(set, key)
			if len(set) == 0 {
				delete(h.sessionIndex, proj.sessionID)
			}
		}
	}
	if proj == nil {
		proj = &sessionProjection{
			hub:        h,
			instanceID: inst.ID,
			chatKey:    b.ChatKey,
			chatType:   b.ChatType,
			chatID:     b.ChatID,
			threadID:   b.ThreadID,
		}
		h.projections[key] = proj
	}
	proj.mu.Lock()
	proj.inst = inst
	proj.sessionID = sessionID
	proj.replyMode = b.ReplyMode
	if proj.replyMode == "" {
		proj.replyMode = inst.Policy.ReplyMode
	}
	proj.mu.Unlock()

	if h.sessionIndex[sessionID] == nil {
		h.sessionIndex[sessionID] = make(map[string]bool)
	}
	h.sessionIndex[sessionID][key] = true
	return proj
}

func (h *Hub) unbindProjection(instanceID, chatKey string) {
	key := projectionKey(instanceID, chatKey)
	h.mu.Lock()
	proj := h.projections[key]
	delete(h.projections, key)
	if proj != nil {
		if set := h.sessionIndex[proj.sessionID]; set != nil {
			delete(set, key)
			if len(set) == 0 {
				delete(h.sessionIndex, proj.sessionID)
			}
		}
	}
	h.mu.Unlock()
	if proj != nil {
		proj.stopTimers()
	}
}

func (p *sessionProjection) beginRun(m *appplugin.Manifest, secrets map[string]string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.manifest = m
	p.secrets = cloneStringMap(secrets)
	p.running = true
	p.streamBuf.Reset()
	p.streamMsgID = ""
	p.lastFlushedText = ""
	p.turnFinalText = ""
	p.toolSummaries = nil
	p.planNotified = false
	if p.flushTimer != nil {
		p.flushTimer.Stop()
		p.flushTimer = nil
	}
}

func (p *sessionProjection) isRunning() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.running
}

func (p *sessionProjection) markStopped() {
	p.mu.Lock()
	p.running = false
	if p.flushTimer != nil {
		p.flushTimer.Stop()
		p.flushTimer = nil
	}
	p.mu.Unlock()
}

func (p *sessionProjection) stopTimers() {
	p.mu.Lock()
	if p.flushTimer != nil {
		p.flushTimer.Stop()
		p.flushTimer = nil
	}
	p.mu.Unlock()
}

func (p *sessionProjection) hasPendingInteraction() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pendingToken != ""
}

func (p *sessionProjection) pendingInteractionToken() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pendingToken
}

func (p *sessionProjection) pendingInteractionMessageID() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pendingMsgID
}

func (p *sessionProjection) clearPendingInteraction(id string) {
	p.mu.Lock()
	if id == "" || p.pendingID == id {
		p.pendingID = ""
		p.pendingToken = ""
		p.pendingMsgID = ""
	}
	p.mu.Unlock()
}

// onSessionEvent receives every live session event from Server's internal EventBus.
func (h *Hub) onSessionEvent(sessionID string, ev store.SessionEvent) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}

	h.mu.RLock()
	keys := make([]string, 0, len(h.sessionIndex[sessionID]))
	for k := range h.sessionIndex[sessionID] {
		keys = append(keys, k)
	}
	projs := make([]*sessionProjection, 0, len(keys))
	for _, k := range keys {
		if p := h.projections[k]; p != nil {
			projs = append(projs, p)
		}
	}
	h.mu.RUnlock()

	// Lazy hydrate projections for sessions resumed from Web/Desktop that are bound in DB.
	if len(projs) == 0 && ev.EventType != "message_update" && ev.EventType != "tool_execution_update" {
		if bindings, err := h.store.ListChannelBindingsBySession(context.Background(), sessionID); err == nil && len(bindings) > 0 {
			for i := range bindings {
				b := bindings[i]
				inst, iErr := h.store.GetChannelInstance(context.Background(), b.InstanceID)
				if iErr != nil || inst == nil || !inst.Enabled {
					continue
				}
				rec, m, mErr := h.plugins.LoadPluginAndManifest(context.Background(), inst.PluginID)
				if mErr != nil || rec == nil || !rec.Enabled || m == nil {
					continue
				}
				secs, _ := h.store.DecryptChannelInstanceSecrets(context.Background(), inst.ID)
				p := h.ensureProjection(*inst, &b, sessionID)
				p.mu.Lock()
				if p.manifest == nil {
					p.manifest = m
					p.secrets = secs
				}
				p.mu.Unlock()
				projs = append(projs, p)
			}
		}
	}

	for _, p := range projs {
		p.handleEvent(ev)
	}
}

func (p *sessionProjection) handleEvent(ev store.SessionEvent) {
	var parsed agent.Event
	_ = json.Unmarshal(ev.Payload, &parsed)

	// Also parse ui_prompt payload if present (server stores UIPromptRequestPayload under "ui_prompt").
	var extra struct {
		UIPrompt *protocol.UIPromptRequestPayload `json:"ui_prompt,omitempty"`
		Reason   string                           `json:"reason,omitempty"`
	}
	_ = json.Unmarshal(ev.Payload, &extra)

	switch ev.EventType {
	case string(agent.EventAgentStart):
		p.mu.Lock()
		p.running = true
		p.planNotified = false
		p.mu.Unlock()

	case string(agent.EventMessageUpdate):
		if parsed.DeltaKind != "text" || parsed.Delta == "" {
			return
		}
		p.appendStreamingDelta(parsed.Delta)

	case string(agent.EventMessageEnd):
		if parsed.Message != nil && parsed.Message.Role == "assistant" {
			var txt strings.Builder
			for _, blk := range parsed.Message.Content {
				if blk.Type == "text" && blk.Text != "" {
					txt.WriteString(blk.Text)
				}
			}
			if s := strings.TrimSpace(txt.String()); s != "" {
				p.mu.Lock()
				p.turnFinalText = s
				p.mu.Unlock()
			}
		}

	case string(agent.EventToolExecutionStart):
		if parsed.ToolName != "" {
			p.mu.Lock()
			p.toolSummaries = append(p.toolSummaries, fmt.Sprintf("• `%s`", parsed.ToolName))
			p.mu.Unlock()
		}

	case string(agent.EventToolExecutionEnd):
		if parsed.ToolName == "exit_plan_mode" && (parsed.ToolResult == nil || !parsed.ToolResult.IsError) {
			p.handleExitPlanMode(parsed)
		}

	case string(agent.EventApprovalRequested):
		p.handleApprovalRequested(parsed)

	case string(agent.EventApprovalResolved):
		p.handleExternalInteractionResolved(parsed.ApprovalID, "✅ Approval resolved.")

	case string(agent.EventUIPromptRequested):
		if extra.UIPrompt != nil {
			p.handleUIPromptRequested(extra.UIPrompt)
		}

	case string(agent.EventUIPromptResolved):
		var uiRes struct {
			RequestID string `json:"request_id"`
		}
		_ = json.Unmarshal(ev.Payload, &uiRes)
		p.handleExternalInteractionResolved(uiRes.RequestID, "✅ Prompt resolved.")

	case string(agent.EventAgentEnd):
		p.handleAgentEnd(parsed.Error, extra.Reason)
	}
}

func (p *sessionProjection) appendStreamingDelta(delta string) {
	p.mu.Lock()
	p.streamBuf.WriteString(delta)
	mode := p.replyMode
	canEdit := p.manifest != nil && p.manifest.Channel != nil && p.manifest.Channel.Capabilities.EditMessage
	if mode != "streaming" || !canEdit {
		p.mu.Unlock()
		return
	}
	interval := p.hub.streamFlushInterval
	if interval <= 0 {
		interval = defaultStreamTick
	}
	elapsed := time.Since(p.lastFlushAt)
	if p.lastFlushAt.IsZero() || elapsed >= interval {
		if p.flushTimer != nil {
			p.flushTimer.Stop()
			p.flushTimer = nil
		}
		p.mu.Unlock()
		p.flushStreamingMessage(false)
		return
	}
	if p.flushTimer == nil {
		wait := interval - elapsed
		p.flushTimer = time.AfterFunc(wait, func() {
			p.flushStreamingMessage(false)
		})
	}
	p.mu.Unlock()
}

// sealStreamingMessage freezes the active streaming message in place so subsequent
// blocking interactions render as separate messages and later agent output starts fresh.
func (p *sessionProjection) sealStreamingMessage() {
	p.flushStreamingMessage(true)
	p.mu.Lock()
	if p.flushTimer != nil {
		p.flushTimer.Stop()
		p.flushTimer = nil
	}
	p.streamBuf.Reset()
	p.streamMsgID = ""
	p.lastFlushedText = ""
	p.mu.Unlock()
}

func (p *sessionProjection) flushStreamingMessage(final bool) {
	p.mu.Lock()
	if p.manifest == nil {
		p.mu.Unlock()
		return
	}
	text := strings.TrimSpace(p.streamBuf.String())
	if text == "" || text == p.lastFlushedText {
		p.mu.Unlock()
		return
	}
	maxLen := maxTextLenForManifest(p.manifest)
	// When approaching the platform limit mid-stream, seal the current message and roll over.
	if len([]rune(text)) > maxLen-120 && p.streamMsgID != "" && !final {
		cut := maxLen - 120
		runes := []rune(text)
		sealedPart := string(runes[:cut])
		remainder := string(runes[cut:])
		inst, m, secs, msgID := p.inst, p.manifest, cloneStringMap(p.secrets), p.streamMsgID
		p.streamBuf.Reset()
		p.streamBuf.WriteString(remainder)
		p.streamMsgID = ""
		p.lastFlushedText = ""
		p.lastFlushAt = time.Now()
		p.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = p.hub.editMessageBestEffort(ctx, inst, m, secs, msgID, OutboundMessage{
			ChatID:   p.chatID,
			ChatType: p.chatType,
			ThreadID: p.threadID,
			Text:     sealedPart,
			Format:   "markdown",
		})
		return
	}

	displayText := text
	if !final {
		displayText = text + " ▌"
	}
	inst, m, secs, msgID := p.inst, p.manifest, cloneStringMap(p.secrets), p.streamMsgID
	p.lastFlushedText = text
	p.lastFlushAt = time.Now()
	p.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out := OutboundMessage{
		ChatID:   p.chatID,
		ChatType: p.chatType,
		ThreadID: p.threadID,
		Text:     displayText,
		Format:   "markdown",
	}
	if msgID == "" {
		res, err := p.hub.sendOutboundChunked(ctx, inst, m, secs, out)
		if err == nil && res != nil && res.MessageID != "" {
			p.mu.Lock()
			if p.streamMsgID == "" {
				p.streamMsgID = res.MessageID
			}
			p.mu.Unlock()
		}
	} else {
		_ = p.hub.editMessageBestEffort(ctx, inst, m, secs, msgID, out)
	}
}

func (p *sessionProjection) handleApprovalRequested(parsed agent.Event) {
	// Zcode invariant: seal active streaming message BEFORE emitting any blocking interaction!
	p.sealStreamingMessage()

	p.mu.Lock()
	inst, m, secs, sessID := p.inst, p.manifest, cloneStringMap(p.secrets), p.sessionID
	p.mu.Unlock()
	if m == nil {
		return
	}

	values := []string{"approve"}
	labels := []string{"✅ Approve once"}
	if parsed.ApprovalDirectory != "" {
		values = append(values, "approve_dir")
		labels = append(labels, "📁 Approve directory")
	}
	if parsed.ApprovalScopeKind != "" && parsed.ApprovalScopeLabel != "" {
		values = append(values, "approve_scope")
		switch parsed.ApprovalScopeKind {
		case "command_prefix":
			labels = append(labels, fmt.Sprintf("⚡ Allow `%s` (session)", parsed.ApprovalScopeLabel))
		case "workspace_edits":
			labels = append(labels, "🗂️ Allow workspace edits")
		case "acp_always":
			labels = append(labels, "✅ "+parsed.ApprovalScopeLabel)
		default:
			labels = append(labels, fmt.Sprintf("🔧 Allow %s (session)", parsed.ApprovalScopeLabel))
		}
	}
	if parsed.CanSwitchToFullAccess && permRank("full_access") <= permRank(inst.Policy.MaxPermissionMode) {
		values = append(values, "approve_full")
		labels = append(labels, "⚡ Approve & Full Access")
	}
	values = append(values, "deny")
	labels = append(labels, "❌ Deny")

	tok := p.hub.registerSelectionToken(p.instanceID, p.chatKey, "approval", values, map[string]any{
		"approval_id": parsed.ApprovalID,
		"session_id":  sessID,
		"tool_name":   parsed.ToolName,
		"scope_label": parsed.ApprovalScopeLabel,
	})
	opts := make([]SelectionOption, 0, len(values))
	for i, val := range values {
		opts = append(opts, SelectionOption{
			ID:           val,
			Label:        labels[i],
			CallbackData: fmt.Sprintf("nx:s:%s:%d", tok, i),
		})
	}

	argsPreview := strings.TrimSpace(string(parsed.ToolArgs))
	if len(argsPreview) > 500 {
		argsPreview = argsPreview[:500] + "…"
	}
	body := fmt.Sprintf("🔐 **Approval Required**\nTool: `%s`", parsed.ToolName)
	if parsed.ApprovalWarning != "" {
		body += fmt.Sprintf("\n⚠️ **High-risk:** %s", parsed.ApprovalWarning)
	}
	if parsed.ApprovalDirectory != "" {
		body += fmt.Sprintf("\nDirectory: `%s`", parsed.ApprovalDirectory)
	}
	if argsPreview != "" && argsPreview != "{}" && argsPreview != "null" {
		body += fmt.Sprintf("\n```\n%s\n```", argsPreview)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, _ := p.hub.sendOutboundChunked(ctx, inst, m, secs, OutboundMessage{
		ChatID:   p.chatID,
		ChatType: p.chatType,
		ThreadID: p.threadID,
		Text:     body,
		Format:   "markdown",
		Selection: &SelectionPrompt{
			Token:              tok,
			Title:              "Approval Required",
			Action:             "approval",
			Options:            opts,
			ShowCancel:         false,
		},
	})

	p.mu.Lock()
	p.pendingID = parsed.ApprovalID
	p.pendingToken = tok
	if res != nil {
		p.pendingMsgID = res.MessageID
	}
	p.mu.Unlock()
}

func (p *sessionProjection) handleUIPromptRequested(req *protocol.UIPromptRequestPayload) {
	p.sealStreamingMessage()

	p.mu.Lock()
	inst, m, secs, sessID := p.inst, p.manifest, cloneStringMap(p.secrets), p.sessionID
	p.mu.Unlock()
	if m == nil {
		return
	}

	var values []string
	var opts []SelectionOption
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = "Input Needed"
	}
	var body strings.Builder
	body.WriteString("❓ **" + title + "**")
	if strings.TrimSpace(req.Message) != "" {
		body.WriteString("\n" + strings.TrimSpace(req.Message))
	}

	// Build options from confirm / option_items / options / first question.
	switch strings.ToLower(strings.TrimSpace(req.Kind)) {
	case "confirm":
		values = []string{"yes", "no"}
	default:
		if len(req.OptionItems) > 0 {
			for _, item := range req.OptionItems {
				values = append(values, item.Label)
			}
		} else if len(req.Options) > 0 {
			values = append(values, req.Options...)
		} else if len(req.Questions) > 0 {
			q0 := req.Questions[0]
			if q0.Question != "" && !strings.Contains(body.String(), q0.Question) {
				body.WriteString("\n" + q0.Question)
			}
			for _, o := range q0.Options {
				values = append(values, o.Label)
			}
		}
	}

	tok := p.hub.registerSelectionToken(p.instanceID, p.chatKey, "ui_prompt", values, map[string]any{
		"request_id": req.RequestID,
		"session_id": sessID,
		"kind":       req.Kind,
	})
	for i, v := range values {
		opts = append(opts, SelectionOption{
			ID:           v,
			Label:        v,
			CallbackData: fmt.Sprintf("nx:s:%s:%d", tok, i),
		})
	}
	var sel *SelectionPrompt
	if len(opts) > 0 {
		sel = &SelectionPrompt{
			Token:              tok,
			Title:              title,
			Action:             "ui_prompt",
			Options:            opts,
			ShowCancel:         true,
			CancelLabel:        "Cancel",
			CancelCallbackData: "nx:c:" + tok,
		}
	} else {
		body.WriteString("\n\n_Reply directly with your answer, or send `/cancel`._")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, _ := p.hub.sendOutboundChunked(ctx, inst, m, secs, OutboundMessage{
		ChatID:    p.chatID,
		ChatType:  p.chatType,
		ThreadID:  p.threadID,
		Text:      body.String(),
		Format:    "markdown",
		Selection: sel,
	})

	p.mu.Lock()
	p.pendingID = req.RequestID
	p.pendingToken = tok
	if res != nil {
		p.pendingMsgID = res.MessageID
	}
	p.mu.Unlock()
}

func (p *sessionProjection) handleExitPlanMode(parsed agent.Event) {
	p.sealStreamingMessage()

	p.mu.Lock()
	p.planNotified = true
	inst, m, secs, sessID := p.inst, p.manifest, cloneStringMap(p.secrets), p.sessionID
	p.mu.Unlock()
	if m == nil {
		return
	}

	var planArgs struct {
		PlanMarkdown string `json:"plan_markdown"`
	}
	_ = json.Unmarshal(parsed.ToolArgs, &planArgs)
	planText := strings.TrimSpace(planArgs.PlanMarkdown)
	if planText == "" && parsed.ToolResult != nil {
		planText = strings.TrimSpace(parsed.ToolResult.Output)
	}
	if planText == "" {
		planText = "Plan is ready for review."
	}

	values := []string{"approve"}
	labels := []string{"✅ Approve Plan"}
	if permRank("full_access") <= permRank(inst.Policy.MaxPermissionMode) {
		values = append(values, "approve_full")
		labels = append(labels, "⚡ Approve (Full Access)")
	}
	values = append(values, "reject")
	labels = append(labels, "✏️ Request Revisions")

	tok := p.hub.registerSelectionToken(p.instanceID, p.chatKey, "plan_approval", values, map[string]any{
		"session_id": sessID,
	})
	opts := make([]SelectionOption, 0, len(values))
	for i, val := range values {
		opts = append(opts, SelectionOption{
			ID:           val,
			Label:        labels[i],
			CallbackData: fmt.Sprintf("nx:s:%s:%d", tok, i),
		})
	}

	fullText := fmt.Sprintf("📋 **Implementation Plan**\n\n%s\n\n---\nReview this implementation plan:", planText)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, _ := p.hub.sendOutboundChunked(ctx, inst, m, secs, OutboundMessage{
		ChatID:   p.chatID,
		ChatType: p.chatType,
		ThreadID: p.threadID,
		Text:     fullText,
		Format:   "markdown",
		Selection: &SelectionPrompt{
			Token:   tok,
			Title:   "Plan Approval",
			Action:  "plan_approval",
			Options: opts,
		},
	})

	p.mu.Lock()
	p.pendingID = "plan"
	p.pendingToken = tok
	if res != nil {
		p.pendingMsgID = res.MessageID
	}
	p.mu.Unlock()
}

func (p *sessionProjection) handleExternalInteractionResolved(id, resolvedText string) {
	p.mu.Lock()
	if id == "" || p.pendingID != id {
		p.mu.Unlock()
		return
	}
	inst, m, secs, msgID, tok := p.inst, p.manifest, cloneStringMap(p.secrets), p.pendingMsgID, p.pendingToken
	p.pendingID = ""
	p.pendingToken = ""
	p.pendingMsgID = ""
	p.mu.Unlock()

	if tok != "" {
		if entry := p.hub.lookupSelectionToken(tok); entry != nil {
			entry.used = true
		}
	}
	if msgID != "" && m != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = p.hub.clearButtonMessageBestEffort(ctx, inst, m, secs, p.chatID, p.threadID, msgID, resolvedText+" (handled)")
	}
}

func (p *sessionProjection) handleAgentEnd(errMsg, reason string) {
	p.mu.Lock()
	if p.flushTimer != nil {
		p.flushTimer.Stop()
		p.flushTimer = nil
	}
	wasRunning := p.running
	p.running = false
	mode := p.replyMode
	inst, m, secs := p.inst, p.manifest, cloneStringMap(p.secrets)
	streamed := strings.TrimSpace(p.streamBuf.String())
	streamMsgID := p.streamMsgID
	finalText := strings.TrimSpace(p.turnFinalText)
	if finalText == "" {
		finalText = streamed
	}
	toolsList := append([]string(nil), p.toolSummaries...)
	planNotified := p.planNotified
	p.mu.Unlock()

	if m == nil || !wasRunning {
		return
	}

	// Streaming mode with edit support: finalize the streaming message cleanly (removing cursor).
	if mode == "streaming" && m.Channel != nil && m.Channel.Capabilities.EditMessage && streamMsgID != "" {
		p.flushStreamingMessage(true)
		if errMsg != "" && !strings.Contains(strings.ToLower(errMsg), "cancel") {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_, _ = p.hub.sendOutboundChunked(ctx, inst, m, secs, OutboundMessage{
				ChatID:   p.chatID,
				ChatType: p.chatType,
				ThreadID: p.threadID,
				Text:     "⚠️ Task ended with error: " + errMsg,
				Format:   "markdown",
			})
		}
		return
	}

	if planNotified && errMsg == "" {
		return
	}

	var out strings.Builder
	if mode == "verbose" && len(toolsList) > 0 {
		out.WriteString("🛠️ **Tools used**\n")
		if len(toolsList) > 15 {
			toolsList = append(toolsList[:15], fmt.Sprintf("• … and %d more", len(toolsList)-15))
		}
		out.WriteString(strings.Join(toolsList, "\n"))
		if finalText != "" {
			out.WriteString("\n\n")
		}
	}
	if finalText != "" {
		out.WriteString(finalText)
	}
	if errMsg != "" {
		if strings.Contains(strings.ToLower(errMsg), "cancel") {
			if out.Len() == 0 {
				out.WriteString("🛑 Task stopped.")
			}
		} else {
			if out.Len() > 0 {
				out.WriteString("\n\n")
			}
			out.WriteString("⚠️ Error: " + errMsg)
		}
	} else if out.Len() == 0 {
		if reason == "error" {
			out.WriteString("⚠️ Task ended with an error.")
		} else {
			out.WriteString("✅ Task completed.")
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, _ = p.hub.sendOutboundChunked(ctx, inst, m, secs, OutboundMessage{
		ChatID:   p.chatID,
		ChatType: p.chatType,
		ThreadID: p.threadID,
		Text:     out.String(),
		Format:   "markdown",
	})
}

func (h *Hub) sendOutboundChunked(
	ctx context.Context,
	inst store.ChannelInstanceRecord,
	m *appplugin.Manifest,
	secrets map[string]string,
	msg OutboundMessage,
) (*SendResult, error) {
	text := msg.Text
	sel := msg.Selection

	// Automatic numbered plain-text fallback for platforms without inline buttons.
	hasButtons := m != nil && m.Channel != nil && m.Channel.Capabilities.InlineButtons
	if sel != nil && !hasButtons && len(sel.Options) > 0 {
		var lines []string
		for i, o := range sel.Options {
			line := fmt.Sprintf("%d. %s", i+1, o.Label)
			if o.Description != "" {
				line += " — " + o.Description
			}
			lines = append(lines, line)
		}
		if sel.ShowCancel {
			lines = append(lines, "0. Cancel")
		}
		text = strings.TrimRight(text, "\n") + "\n\n" + strings.Join(lines, "\n") + "\n\n_Reply with a number to select._"
		sel = nil
	}

	maxLen := maxTextLenForManifest(m)
	chunks := splitOutboundText(text, maxLen)
	var lastRes *SendResult
	for i, chunk := range chunks {
		part := msg
		part.Text = chunk
		// Zcode invariant: when splitting long messages (e.g. plans), attach interactive buttons ONLY to the final chunk!
		if i == len(chunks)-1 {
			part.Selection = sel
		} else {
			part.Selection = nil
		}
		raw, err := h.plugins.ExecChannelFn(ctx, inst.PluginID, inst.ID, inst.Config, secrets, "send", part)
		if err != nil {
			return lastRes, err
		}
		var res SendResult
		if raw != nil {
			if b, mErr := json.Marshal(raw); mErr == nil {
				_ = json.Unmarshal(b, &res)
			}
		}
		lastRes = &res
	}
	return lastRes, nil
}

func (h *Hub) editMessageBestEffort(
	ctx context.Context,
	inst store.ChannelInstanceRecord,
	m *appplugin.Manifest,
	secrets map[string]string,
	messageID string,
	msg OutboundMessage,
) error {
	if messageID == "" || m == nil || m.Channel == nil || !m.Channel.Capabilities.EditMessage {
		return nil
	}
	_, _, err := h.plugins.ExecChannelFnOptional(ctx, inst.PluginID, inst.ID, inst.Config, secrets, "edit", messageID, msg)
	return err
}

func (h *Hub) clearButtonMessageBestEffort(
	ctx context.Context,
	inst store.ChannelInstanceRecord,
	m *appplugin.Manifest,
	secrets map[string]string,
	chatID, threadID, messageID, text string,
) bool {
	if messageID == "" || m == nil || m.Channel == nil || !m.Channel.Capabilities.EditMessage {
		return false
	}
	found, _, err := h.plugins.ExecChannelFnOptional(ctx, inst.PluginID, inst.ID, inst.Config, secrets, "edit", messageID, OutboundMessage{
		ChatID:         chatID,
		ThreadID:       threadID,
		Text:           text,
		ClearSelection: true,
		Format:         "markdown",
	})
	return found && err == nil
}

func (h *Hub) ackInteractionBestEffort(ctx context.Context, inst store.ChannelInstanceRecord, secrets map[string]string, interactionID, toast string) {
	ackCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	_, _, _ = h.plugins.ExecChannelFnOptional(ackCtx, inst.PluginID, inst.ID, inst.Config, secrets, "ackInteraction", interactionID, toast)
}

func (h *Hub) sendTypingBestEffort(inst store.ChannelInstanceRecord, secrets map[string]string, target TypingTarget) {
	tCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, _ = h.plugins.ExecChannelFnOptional(tCtx, inst.PluginID, inst.ID, inst.Config, secrets, "sendTyping", target)
}

func maxTextLenForManifest(m *appplugin.Manifest) int {
	if m != nil && m.Channel != nil && m.Channel.Capabilities.MaxTextLen > 200 {
		return m.Channel.Capabilities.MaxTextLen
	}
	return 3800
}

func splitOutboundText(text string, maxRunes int) []string {
	if maxRunes <= 0 {
		maxRunes = 3800
	}
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return []string{text}
	}
	var chunks []string
	for len(runes) > 0 {
		if len(runes) <= maxRunes {
			chunks = append(chunks, string(runes))
			break
		}
		cut := maxRunes
		// Prefer splitting cleanly on a newline near the end of the chunk.
		for i := maxRunes; i > maxRunes-400 && i > 0; i-- {
			if runes[i-1] == '\n' {
				cut = i
				break
			}
		}
		chunks = append(chunks, strings.TrimRight(string(runes[:cut]), "\n"))
		runes = runes[cut:]
	}
	return chunks
}
