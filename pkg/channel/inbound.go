package channel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/appplugin"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

// DefaultMenuCommands returns the canonical slash commands synchronized to platforms supporting command menus.
func DefaultMenuCommands() []CommandDescriptor {
	return []CommandDescriptor{
		{Name: "bind", Description: "Bind this chat using a code from Nex Settings"},
		{Name: "status", Description: "Show current runner, workspace, model, and session"},
		{Name: "new", Description: "Start a new conversation"},
		{Name: "sessions", Description: "Switch to a recent Nex session"},
		{Name: "runner", Description: "Select target Runner"},
		{Name: "workspace", Description: "Select or set workspace directory"},
		{Name: "model", Description: "Select AI provider and model"},
		{Name: "mode", Description: "Select permission mode"},
		{Name: "think", Description: "Select thinking effort"},
		{Name: "reply", Description: "Select reply detail mode"},
		{Name: "stop", Description: "Stop the running task"},
		{Name: "help", Description: "Show available commands"},
	}
}

func resolveChatKey(ev InboundEvent) (chatKey, chatType string) {
	ct := strings.ToLower(strings.TrimSpace(ev.ChatType))
	if ct == "" {
		ct = "private"
	}
	switch ct {
	case "private", "dm":
		uid := strings.TrimSpace(ev.UserID)
		if uid == "" {
			uid = strings.TrimSpace(ev.ChatID)
		}
		return "dm:" + uid, "private"
	case "thread":
		if strings.TrimSpace(ev.ThreadID) != "" {
			return "thread:" + strings.TrimSpace(ev.ChatID) + ":" + strings.TrimSpace(ev.ThreadID), "thread"
		}
		return "group:" + strings.TrimSpace(ev.ChatID), "group"
	default:
		if strings.TrimSpace(ev.ThreadID) != "" {
			return "thread:" + strings.TrimSpace(ev.ChatID) + ":" + strings.TrimSpace(ev.ThreadID), "thread"
		}
		return "group:" + strings.TrimSpace(ev.ChatID), "group"
	}
}

// HandleInbound is the single unified business entry point for all im.channel transports
// (http_poll, websocket, webhook). Returning a non-nil error leaves polling cursors uncommitted.
func (h *Hub) HandleInbound(
	ctx context.Context,
	inst store.ChannelInstanceRecord,
	m *appplugin.Manifest,
	secrets map[string]string,
	ev InboundEvent,
) error {
	if strings.TrimSpace(ev.ChatID) == "" && strings.TrimSpace(ev.UserID) == "" {
		return nil
	}
	if strings.TrimSpace(ev.ChatID) == "" {
		ev.ChatID = ev.UserID
	}
	if h.markEventSeen(inst.ID, ev.EventID) {
		return nil
	}

	// Reload fresh instance policy/config in case it changed while the transport was running.
	if fresh, err := h.store.GetChannelInstance(ctx, inst.ID); err == nil && fresh != nil {
		inst = *fresh
	}
	inst.Policy = store.NormalizeChannelInstancePolicy(inst.Policy)

	chatKey, chatType := resolveChatKey(ev)
	reply := func(text string, sel *SelectionPrompt) {
		_, _ = h.sendOutboundChunked(ctx, inst, m, secrets, OutboundMessage{
			ChatID:           ev.ChatID,
			ChatType:         chatType,
			ThreadID:         ev.ThreadID,
			ReplyToMessageID: ev.MessageID,
			Text:             text,
			Selection:        sel,
			Format:           "markdown",
		})
	}

	// Always acknowledge interactive callbacks quickly (bounded 2.5s deadline) so platforms
	// like Telegram/Discord never time out or show a stuck spinner.
	if ev.InteractionID != "" {
		h.ackInteractionBestEffort(ctx, inst, secrets, ev.InteractionID, "")
	}

	// 1. Handle interactive callback token (`nx:s:<tok>:<idx>` / `nx:c:<tok>`).
	if cb := strings.TrimSpace(ev.CallbackData); cb != "" {
		return h.handleCallbackToken(ctx, inst, m, secrets, ev, chatKey, chatType, cb, reply)
	}

	text := strings.TrimSpace(ev.Text)

	// 2. Check for `/bind <code>` (or Telegram `/start <code>`) before authorization gate.
	if cmd, arg := parseSlashCommand(text); cmd == "bind" || (cmd == "start" && arg != "") {
		if arg == "" {
			reply("Usage: `/bind <code>` — generate a one-time bind code in Nex Settings → Channels.", nil)
			return nil
		}
		if !h.consumeBindCode(inst.ID, arg) {
			reply("❌ Invalid or expired bind code. Generate a new code in Nex Settings → Channels.", nil)
			return nil
		}
		if chatType != "private" && !inst.Policy.AllowGroupThreads {
			reply("⚠️ Group/thread chats are disabled for this bot instance. Enable `Allow group threads` in Nex Settings → Channels.", nil)
			return nil
		}
		binding := h.newDefaultBinding(ctx, inst, chatKey, chatType, ev)
		if err := h.store.UpsertChannelBinding(ctx, binding); err != nil {
			return err
		}
		reply(fmt.Sprintf("✅ Bound successfully (%s).\n\n%s\n\nSend a message to start chatting, or `/help` to view commands.",
			bindingLabel(binding), h.formatStatusText(ctx, inst, &binding)), nil)
		return nil
	}

	// 3. Load binding & enforce authorization gate.
	binding, err := h.store.GetChannelBindingByChatKey(ctx, inst.ID, chatKey)
	if err != nil {
		return err
	}
	if binding == nil {
		if chatType == "private" {
			reply("🔒 This chat is not bound to Nex yet.\nGenerate a one-time code in **Nex Settings → Channels** and send `/bind <code>`.", nil)
			return nil
		}
		// Group / Thread auto-admission: allowed only when AllowGroupThreads is enabled,
		// the bot is explicitly mentioned, AND the sender already holds a valid binding on this instance.
		if !inst.Policy.AllowGroupThreads || !ev.MentionedBot {
			return nil
		}
		if !h.isAuthorizedUserOnInstance(ctx, inst.ID, ev.UserID) {
			reply("🔒 Only users bound to this bot can start group/thread sessions. Bind in a private chat first with `/bind <code>`.", nil)
			return nil
		}
		created := h.newDefaultBinding(ctx, inst, chatKey, chatType, ev)
		if err := h.store.UpsertChannelBinding(ctx, created); err != nil {
			return err
		}
		binding = &created
	} else if chatType != "private" {
		if !inst.Policy.AllowGroupThreads {
			return nil
		}
		// In ordinary groups (no dedicated thread), require @mention unless replying to a pending interaction or slash command.
		if chatType == "group" && !ev.MentionedBot && !strings.HasPrefix(text, "/") && !h.hasPendingInteraction(inst.ID, chatKey) {
			return nil
		}
		// Verify sender is authorized on this instance (either the binding owner or another bound user).
		if ev.UserID != "" && ev.UserID != binding.ProviderUserID && !h.isAuthorizedUserOnInstance(ctx, inst.ID, ev.UserID) {
			return nil
		}
	}

	// Update display name if newly observed.
	if ev.DisplayName != "" && ev.DisplayName != binding.DisplayName {
		binding.DisplayName = ev.DisplayName
		_ = h.store.UpsertChannelBinding(ctx, *binding)
	}

	// 4. Handle slash commands.
	if cmd, arg := parseSlashCommand(text); cmd != "" {
		return h.handleSlashCommand(ctx, inst, m, secrets, ev, binding, cmd, arg, reply)
	}

	// 5. Handle plain-text replies to a pending blocking interaction (approval / UI prompt / plan approval)
	//    or pending numbered menu selection (for platforms without inline buttons).
	if handled, hErr := h.tryHandlePendingTextReply(ctx, inst, m, secrets, binding, text, reply); handled || hErr != nil {
		return hErr
	}

	// 6. Ordinary prompt message -> enforce Zcode-aligned running-session guard!
	if h.isSessionRunning(ctx, binding.ActiveSessionID) {
		reply("⏳ A task is currently running in this session. Please wait for it to finish, send `/stop` to abort, or `/new` to start a fresh conversation.", nil)
		return nil
	}

	return h.dispatchUserPrompt(ctx, inst, m, secrets, ev, binding, text, reply)
}

func (h *Hub) newDefaultBinding(_ context.Context, inst store.ChannelInstanceRecord, chatKey, chatType string, ev InboundEvent) store.ChannelBindingRecord {
	// Leave runner/workspace/model/mode/effort/reply empty on fresh bindings so they dynamically
	// inherit from inst.Policy.Default* whenever the user updates bot defaults in Settings UI.
	// Explicit slash commands (/runner, /workspace, /model, /mode, /think, /reply) store chat-level overrides.
	return store.ChannelBindingRecord{
		ID:             "bind_" + uuid.NewString(),
		InstanceID:     inst.ID,
		ChatKey:        chatKey,
		ChatType:       chatType,
		ChatID:         ev.ChatID,
		ThreadID:       ev.ThreadID,
		ProviderUserID: ev.UserID,
		DisplayName:    ev.DisplayName,
	}
}

func (h *Hub) effectiveRunnerID(ctx context.Context, inst store.ChannelInstanceRecord, b *store.ChannelBindingRecord) string {
	if b != nil && strings.TrimSpace(b.RunnerID) != "" {
		return strings.TrimSpace(b.RunnerID)
	}
	if def := strings.TrimSpace(inst.Policy.DefaultRunnerID); def != "" && isRunnerAllowed(inst.Policy, def) {
		return def
	}
	if runners := h.allowedRunnersForInstance(ctx, inst); len(runners) > 0 {
		for _, r := range runners {
			if h.bridge != nil && h.bridge.IsRunnerOnline(r.ID) {
				return r.ID
			}
		}
		return runners[0].ID
	}
	return ""
}

func (h *Hub) effectiveWorkspacePath(ctx context.Context, inst store.ChannelInstanceRecord, b *store.ChannelBindingRecord, runnerID string) string {
	if b != nil && strings.TrimSpace(b.WorkspacePath) != "" {
		return strings.TrimSpace(b.WorkspacePath)
	}
	if def := strings.TrimSpace(inst.Policy.DefaultWorkspacePath); def != "" {
		return def
	}
	if runnerID != "" {
		if r, err := h.store.GetRunner(ctx, runnerID); err == nil && r != nil {
			return strings.TrimSpace(r.WorkspaceDefault)
		}
	}
	return ""
}

func (h *Hub) effectiveProviderModel(ctx context.Context, inst store.ChannelInstanceRecord, b *store.ChannelBindingRecord) (providerID, modelID string) {
	if b != nil && strings.TrimSpace(b.ProviderID) != "" && strings.TrimSpace(b.ModelID) != "" {
		return strings.TrimSpace(b.ProviderID), strings.TrimSpace(b.ModelID)
	}
	if strings.TrimSpace(inst.Policy.DefaultProviderID) != "" && strings.TrimSpace(inst.Policy.DefaultModelID) != "" {
		return strings.TrimSpace(inst.Policy.DefaultProviderID), strings.TrimSpace(inst.Policy.DefaultModelID)
	}
	return h.firstEnabledModel(ctx)
}

func effectivePermissionMode(inst store.ChannelInstanceRecord, b *store.ChannelBindingRecord) string {
	mode := ""
	if b != nil {
		mode = strings.TrimSpace(b.PermissionMode)
	}
	if mode == "" {
		mode = inst.Policy.DefaultPermissionMode
	}
	if mode == "" {
		mode = "interactive"
	}
	if permRank(mode) > permRank(inst.Policy.MaxPermissionMode) {
		mode = inst.Policy.MaxPermissionMode
	}
	return mode
}

func effectiveThinkingEffort(inst store.ChannelInstanceRecord, b *store.ChannelBindingRecord) string {
	if b != nil && strings.TrimSpace(b.ThinkingEffort) != "" {
		return strings.TrimSpace(b.ThinkingEffort)
	}
	if strings.TrimSpace(inst.Policy.DefaultThinkingEffort) != "" {
		return strings.TrimSpace(inst.Policy.DefaultThinkingEffort)
	}
	return "off"
}

func effectiveReplyMode(inst store.ChannelInstanceRecord, b *store.ChannelBindingRecord) string {
	if b != nil && strings.TrimSpace(b.ReplyMode) != "" {
		return strings.TrimSpace(b.ReplyMode)
	}
	if strings.TrimSpace(inst.Policy.ReplyMode) != "" {
		return strings.TrimSpace(inst.Policy.ReplyMode)
	}
	return "standard"
}

func (h *Hub) isAuthorizedUserOnInstance(ctx context.Context, instanceID, userID string) bool {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return false
	}
	bindings, err := h.store.ListChannelBindings(ctx, instanceID)
	if err != nil {
		return false
	}
	for _, b := range bindings {
		if b.ProviderUserID == uid {
			return true
		}
	}
	return false
}

func (h *Hub) isSessionRunning(ctx context.Context, sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return false
	}
	if sess, err := h.store.GetSession(ctx, sid); err == nil && sess != nil && sess.Status == "running" {
		return true
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if keys := h.sessionIndex[sid]; len(keys) > 0 {
		for k := range keys {
			if proj := h.projections[k]; proj != nil && proj.isRunning() {
				return true
			}
		}
	}
	return false
}

func (h *Hub) hasPendingInteraction(instanceID, chatKey string) bool {
	proj := h.getProjection(instanceID, chatKey)
	return proj != nil && proj.hasPendingInteraction()
}

func (h *Hub) handleSlashCommand(
	ctx context.Context,
	inst store.ChannelInstanceRecord,
	m *appplugin.Manifest,
	secrets map[string]string,
	ev InboundEvent,
	binding *store.ChannelBindingRecord,
	cmd, arg string,
	reply func(string, *SelectionPrompt),
) error {
	// Normalize common aliases.
	switch cmd {
	case "start", "help":
		reply(h.formatHelpText(), nil)
		return nil

	case "status":
		reply(h.formatStatusText(ctx, inst, binding), nil)
		return nil

	case "stop":
		if binding.ActiveSessionID == "" {
			reply("No active session to stop.", nil)
			return nil
		}
		if h.bridge != nil && h.bridge.AbortSessionHeadless(ctx, binding.ActiveSessionID) {
			if proj := h.getProjection(inst.ID, binding.ChatKey); proj != nil {
				proj.markStopped()
			}
			reply("🛑 Stop signal sent to the active session.", nil)
		} else {
			reply("No running task was found in the active session.", nil)
		}
		return nil

	case "new", "clear":
		if h.isSessionRunning(ctx, binding.ActiveSessionID) {
			reply("⏳ A task is currently running. Send `/stop` first before starting a new session.", nil)
			return nil
		}
		h.unbindProjection(inst.ID, binding.ChatKey)
		binding.ActiveSessionID = ""
		if err := h.store.UpsertChannelBinding(ctx, *binding); err != nil {
			return err
		}
		reply("✨ Started a fresh draft. Send your next message to create a new Nex session.", nil)
		return nil

	case "cancel":
		if proj := h.getProjection(inst.ID, binding.ChatKey); proj != nil {
			if resolved := h.cancelPendingInteraction(ctx, inst, m, secrets, binding, proj); resolved {
				reply("Canceled pending interaction.", nil)
				return nil
			}
		}
		reply("Canceled.", nil)
		return nil

	case "runner":
		return h.handleRunnerCommand(ctx, inst, binding, arg, reply)

	case "workspace", "project":
		return h.handleWorkspaceCommand(ctx, inst, binding, arg, reply)

	case "sessions", "session":
		return h.handleSessionsCommand(ctx, inst, binding, arg, reply)

	case "model":
		return h.handleModelCommand(ctx, inst, binding, arg, reply)

	case "mode":
		return h.handleModeCommand(ctx, inst, binding, arg, reply)

	case "think", "thoughtlevel":
		return h.handleThinkCommand(ctx, inst, binding, arg, reply)

	case "reply":
		return h.handleReplyCommand(ctx, inst, m, binding, arg, reply)

	default:
		// Any unrecognized slash command (such as `/pr-review` workflow) is forwarded as a user prompt
		// when the session is not currently running!
		if h.isSessionRunning(ctx, binding.ActiveSessionID) {
			reply("⏳ A task is currently running. Wait for it to finish, send `/stop`, or `/new`.", nil)
			return nil
		}
		return h.dispatchUserPrompt(ctx, inst, m, secrets, ev, binding, strings.TrimSpace(ev.Text), reply)
	}
}

func (h *Hub) handleRunnerCommand(ctx context.Context, inst store.ChannelInstanceRecord, binding *store.ChannelBindingRecord, arg string, reply func(string, *SelectionPrompt)) error {
	runners := h.allowedRunnersForInstance(ctx, inst)
	if len(runners) == 0 {
		reply("No Runners are registered or allowed for this bot instance.", nil)
		return nil
	}
	if arg != "" {
		for _, r := range runners {
			if r.ID == arg || strings.EqualFold(r.Name, arg) {
				binding.RunnerID = r.ID
				if r.WorkspaceDefault != "" && (binding.WorkspacePath == "" || !isWorkspaceAllowed(inst.Policy, binding.WorkspacePath)) {
					binding.WorkspacePath = r.WorkspaceDefault
				}
				binding.ActiveSessionID = ""
				_ = h.store.UpsertChannelBinding(ctx, *binding)
				state := "offline"
				if h.bridge != nil && h.bridge.IsRunnerOnline(r.ID) {
					state = "online"
				}
				reply(fmt.Sprintf("✅ Runner switched to **%s** (`%s`, %s). Draft reset for new session.", r.Name, r.ID, state), nil)
				return nil
			}
		}
		reply(fmt.Sprintf("❌ Runner %q not found or not allowed.", arg), nil)
		return nil
	}

	values := make([]string, 0, len(runners))
	opts := make([]SelectionOption, 0, len(runners))
	for _, r := range runners {
		values = append(values, r.ID)
	}
	tok := h.registerSelectionToken(inst.ID, binding.ChatKey, "runner", values, nil)
	currentRunner := h.effectiveRunnerID(ctx, inst, binding)
	for i, r := range runners {
		dot := "⚪"
		if h.bridge != nil && h.bridge.IsRunnerOnline(r.ID) {
			dot = "🟢"
		}
		cur := ""
		if r.ID == currentRunner {
			cur = " ✓"
		}
		opts = append(opts, SelectionOption{
			ID:           r.ID,
			Label:        fmt.Sprintf("%s %s%s", dot, r.Name, cur),
			Description:  r.WorkspaceDefault,
			CallbackData: fmt.Sprintf("nx:s:%s:%d", tok, i),
		})
	}
	reply("Select target **Runner**:", &SelectionPrompt{
		Token:              tok,
		Title:              "Select Runner",
		Action:             "runner",
		Options:            opts,
		ShowCancel:         true,
		CancelLabel:        "Cancel",
		CancelCallbackData: "nx:c:" + tok,
	})
	return nil
}

func (h *Hub) handleWorkspaceCommand(ctx context.Context, inst store.ChannelInstanceRecord, binding *store.ChannelBindingRecord, arg string, reply func(string, *SelectionPrompt)) error {
	if arg != "" {
		if !isWorkspaceAllowed(inst.Policy, arg) {
			reply(fmt.Sprintf("🔒 Workspace `%s` is not allowed by this bot instance policy.", arg), nil)
			return nil
		}
		binding.WorkspacePath = arg
		binding.ActiveSessionID = ""
		_ = h.store.UpsertChannelBinding(ctx, *binding)
		reply(fmt.Sprintf("✅ Workspace set to `%s` (draft reset).", arg), nil)
		return nil
	}

	currentRunner := h.effectiveRunnerID(ctx, inst, binding)
	currentWS := h.effectiveWorkspacePath(ctx, inst, binding, currentRunner)
	candidates := h.collectWorkspaceCandidates(ctx, inst, currentRunner)
	if len(candidates) == 0 {
		reply(fmt.Sprintf("Current workspace: `%s`\nSend `/workspace /path/to/dir` to set it.", currentWS), nil)
		return nil
	}
	tok := h.registerSelectionToken(inst.ID, binding.ChatKey, "workspace", candidates, nil)
	opts := make([]SelectionOption, 0, len(candidates))
	for i, ws := range candidates {
		cur := ""
		if ws == currentWS {
			cur = " ✓"
		}
		opts = append(opts, SelectionOption{
			ID:           ws,
			Label:        ws + cur,
			CallbackData: fmt.Sprintf("nx:s:%s:%d", tok, i),
		})
	}
	reply("Select **Workspace** (or send `/workspace <path>`):", &SelectionPrompt{
		Token:              tok,
		Title:              "Select Workspace",
		Action:             "workspace",
		Options:            opts,
		ShowCancel:         true,
		CancelLabel:        "Cancel",
		CancelCallbackData: "nx:c:" + tok,
	})
	return nil
}

func (h *Hub) handleSessionsCommand(ctx context.Context, inst store.ChannelInstanceRecord, binding *store.ChannelBindingRecord, arg string, reply func(string, *SelectionPrompt)) error {
	if arg != "" {
		sess, err := h.store.GetSession(ctx, arg)
		if err != nil || sess == nil {
			reply(fmt.Sprintf("❌ Session `%s` not found.", arg), nil)
			return nil
		}
		if !isRunnerAllowed(inst.Policy, sess.RunnerID) {
			reply("🔒 That session belongs to a Runner not allowed for this bot.", nil)
			return nil
		}
		binding.ActiveSessionID = sess.ID
		binding.RunnerID = sess.RunnerID
		if sess.WorkspacePath != "" {
			binding.WorkspacePath = sess.WorkspacePath
		}
		_ = h.store.UpsertChannelBinding(ctx, *binding)
		h.ensureProjection(inst, binding, sess.ID)
		reply(fmt.Sprintf("✅ Switched to session **%s** (`%s`, status: %s).", sess.Title, sess.ID, sess.Status), nil)
		return nil
	}

	sessions, err := h.store.ListSessions(ctx, "", false)
	if err != nil {
		return err
	}
	filtered := make([]store.SessionRecord, 0, 8)
	for _, s := range sessions {
		if !isRunnerAllowed(inst.Policy, s.RunnerID) {
			continue
		}
		filtered = append(filtered, s)
		if len(filtered) >= 8 {
			break
		}
	}
	if len(filtered) == 0 {
		reply("No recent sessions found. Send a message to start a new conversation.", nil)
		return nil
	}
	values := make([]string, 0, len(filtered))
	for _, s := range filtered {
		values = append(values, s.ID)
	}
	tok := h.registerSelectionToken(inst.ID, binding.ChatKey, "session", values, nil)
	opts := make([]SelectionOption, 0, len(filtered))
	for i, s := range filtered {
		cur := ""
		if s.ID == binding.ActiveSessionID {
			cur = " ✓"
		}
		title := strings.TrimSpace(s.Title)
		if title == "" {
			title = s.ID
		}
		if runes := []rune(title); len(runes) > 36 {
			title = string(runes[:36]) + "…"
		}
		opts = append(opts, SelectionOption{
			ID:           s.ID,
			Label:        fmt.Sprintf("%s%s", title, cur),
			Description:  s.Status,
			CallbackData: fmt.Sprintf("nx:s:%s:%d", tok, i),
		})
	}
	reply("Select a recent **Nex Session** to continue:", &SelectionPrompt{
		Token:              tok,
		Title:              "Recent Sessions",
		Action:             "session",
		Options:            opts,
		ShowCancel:         true,
		CancelLabel:        "Cancel",
		CancelCallbackData: "nx:c:" + tok,
	})
	return nil
}

func (h *Hub) handleModelCommand(ctx context.Context, inst store.ChannelInstanceRecord, binding *store.ChannelBindingRecord, arg string, reply func(string, *SelectionPrompt)) error {
	if strings.Contains(arg, "/") {
		parts := strings.SplitN(arg, "/", 2)
		provID := strings.TrimSpace(parts[0])
		modID := strings.TrimSpace(parts[1])
		if provID != "" && modID != "" {
			binding.ProviderID = provID
			binding.ModelID = modID
			_ = h.store.UpsertChannelBinding(ctx, *binding)
			reply(fmt.Sprintf("✅ Model set to `%s/%s`.", provID, modID), nil)
			return nil
		}
	}

	providers, err := h.store.ListProviders(ctx)
	if err != nil {
		return err
	}
	enabledProviders := make([]store.ProviderRecord, 0, len(providers))
	for _, p := range providers {
		if p.Enabled {
			enabledProviders = append(enabledProviders, p)
		}
	}
	if len(enabledProviders) == 0 {
		reply("No enabled AI Providers configured in Nex.", nil)
		return nil
	}

	// If a specific provider was passed as arg, jump straight to its models.
	if arg != "" {
		for _, p := range enabledProviders {
			if p.ID == arg || strings.EqualFold(p.Name, arg) {
				return h.sendModelSelectionForProvider(ctx, inst, binding, p, reply)
			}
		}
	}

	values := make([]string, 0, len(enabledProviders))
	for _, p := range enabledProviders {
		values = append(values, p.ID)
	}
	tok := h.registerSelectionToken(inst.ID, binding.ChatKey, "model_provider", values, nil)
	curProv, _ := h.effectiveProviderModel(ctx, inst, binding)
	opts := make([]SelectionOption, 0, len(enabledProviders))
	for i, p := range enabledProviders {
		cur := ""
		if p.ID == curProv {
			cur = " ✓"
		}
		opts = append(opts, SelectionOption{
			ID:           p.ID,
			Label:        p.Name + cur,
			CallbackData: fmt.Sprintf("nx:s:%s:%d", tok, i),
		})
	}
	reply("Select **AI Provider** (step 1/2):", &SelectionPrompt{
		Token:              tok,
		Title:              "Select Provider",
		Action:             "model_provider",
		Options:            opts,
		ShowCancel:         true,
		CancelLabel:        "Cancel",
		CancelCallbackData: "nx:c:" + tok,
	})
	return nil
}

func (h *Hub) sendModelSelectionForProvider(ctx context.Context, inst store.ChannelInstanceRecord, binding *store.ChannelBindingRecord, prov store.ProviderRecord, reply func(string, *SelectionPrompt)) error {
	models, err := h.store.ListModels(ctx, prov.ID)
	if err != nil {
		return err
	}
	enabledModels := models
	if len(enabledModels) == 0 {
		reply(fmt.Sprintf("Provider **%s** has no enabled models.", prov.Name), nil)
		return nil
	}
	if len(enabledModels) > 15 {
		enabledModels = enabledModels[:15]
	}
	values := make([]string, 0, len(enabledModels))
	for _, mod := range enabledModels {
		values = append(values, prov.ID+"/"+mod.ID)
	}
	tok := h.registerSelectionToken(inst.ID, binding.ChatKey, "model", values, nil)
	curProv, curModel := h.effectiveProviderModel(ctx, inst, binding)
	opts := make([]SelectionOption, 0, len(enabledModels))
	for i, mod := range enabledModels {
		cur := ""
		if prov.ID == curProv && mod.ID == curModel {
			cur = " ✓"
		}
		label := mod.DisplayName
		if label == "" {
			label = mod.ID
		}
		opts = append(opts, SelectionOption{
			ID:           mod.ID,
			Label:        label + cur,
			CallbackData: fmt.Sprintf("nx:s:%s:%d", tok, i),
		})
	}
	reply(fmt.Sprintf("Select **Model** under **%s** (step 2/2):", prov.Name), &SelectionPrompt{
		Token:              tok,
		Title:              "Select Model",
		Action:             "model",
		Options:            opts,
		ShowCancel:         true,
		CancelLabel:        "Cancel",
		CancelCallbackData: "nx:c:" + tok,
	})
	return nil
}

func (h *Hub) handleModeCommand(ctx context.Context, inst store.ChannelInstanceRecord, binding *store.ChannelBindingRecord, arg string, reply func(string, *SelectionPrompt)) error {
	allModes := []string{"read_only", "plan", "interactive", "full_access"}
	allowed := make([]string, 0, len(allModes))
	maxRank := permRank(inst.Policy.MaxPermissionMode)
	for _, mode := range allModes {
		if permRank(mode) <= maxRank {
			allowed = append(allowed, mode)
		}
	}
	if arg != "" {
		want := strings.ToLower(strings.TrimSpace(arg))
		for _, mode := range allowed {
			if mode == want {
				binding.PermissionMode = mode
				_ = h.store.UpsertChannelBinding(ctx, *binding)
				reply(fmt.Sprintf("✅ Permission mode set to `%s`.", mode), nil)
				return nil
			}
		}
		reply(fmt.Sprintf("🔒 Mode `%s` is not allowed (max allowed: `%s`).", arg, inst.Policy.MaxPermissionMode), nil)
		return nil
	}
	tok := h.registerSelectionToken(inst.ID, binding.ChatKey, "mode", allowed, nil)
	curMode := effectivePermissionMode(inst, binding)
	opts := make([]SelectionOption, 0, len(allowed))
	for i, mode := range allowed {
		cur := ""
		if mode == curMode {
			cur = " ✓"
		}
		opts = append(opts, SelectionOption{
			ID:           mode,
			Label:        mode + cur,
			CallbackData: fmt.Sprintf("nx:s:%s:%d", tok, i),
		})
	}
	reply(fmt.Sprintf("Select **Permission Mode** (max: `%s`):", inst.Policy.MaxPermissionMode), &SelectionPrompt{
		Token:              tok,
		Title:              "Permission Mode",
		Action:             "mode",
		Options:            opts,
		ShowCancel:         true,
		CancelLabel:        "Cancel",
		CancelCallbackData: "nx:c:" + tok,
	})
	return nil
}

func (h *Hub) handleThinkCommand(ctx context.Context, inst store.ChannelInstanceRecord, binding *store.ChannelBindingRecord, arg string, reply func(string, *SelectionPrompt)) error {
	levels := []string{"off", "low", "medium", "high", "xhigh"}
	if arg != "" {
		want := strings.ToLower(strings.TrimSpace(arg))
		for _, lv := range levels {
			if lv == want {
				binding.ThinkingEffort = lv
				_ = h.store.UpsertChannelBinding(ctx, *binding)
				reply(fmt.Sprintf("✅ Thinking effort set to `%s`.", lv), nil)
				return nil
			}
		}
		reply("❌ Invalid thinking effort. Use: off, low, medium, high, xhigh.", nil)
		return nil
	}
	tok := h.registerSelectionToken(inst.ID, binding.ChatKey, "think", levels, nil)
	curEffort := effectiveThinkingEffort(inst, binding)
	opts := make([]SelectionOption, 0, len(levels))
	for i, lv := range levels {
		cur := ""
		if lv == curEffort {
			cur = " ✓"
		}
		opts = append(opts, SelectionOption{
			ID:           lv,
			Label:        lv + cur,
			CallbackData: fmt.Sprintf("nx:s:%s:%d", tok, i),
		})
	}
	reply("Select **Thinking Effort**:", &SelectionPrompt{
		Token:              tok,
		Title:              "Thinking Effort",
		Action:             "think",
		Options:            opts,
		ShowCancel:         true,
		CancelLabel:        "Cancel",
		CancelCallbackData: "nx:c:" + tok,
	})
	return nil
}

func (h *Hub) handleReplyCommand(ctx context.Context, inst store.ChannelInstanceRecord, m *appplugin.Manifest, binding *store.ChannelBindingRecord, arg string, reply func(string, *SelectionPrompt)) error {
	modes := []string{"summary", "standard", "verbose"}
	if m != nil && m.Channel != nil && m.Channel.Capabilities.EditMessage {
		modes = append(modes, "streaming")
	}
	if arg != "" {
		want := strings.ToLower(strings.TrimSpace(arg))
		for _, rm := range modes {
			if rm == want {
				binding.ReplyMode = rm
				_ = h.store.UpsertChannelBinding(ctx, *binding)
				reply(fmt.Sprintf("✅ Reply mode set to `%s`.", rm), nil)
				return nil
			}
		}
		reply("❌ Unsupported reply mode for this channel.", nil)
		return nil
	}
	tok := h.registerSelectionToken(inst.ID, binding.ChatKey, "reply", modes, nil)
	curReply := effectiveReplyMode(inst, binding)
	opts := make([]SelectionOption, 0, len(modes))
	for i, rm := range modes {
		cur := ""
		if rm == curReply {
			cur = " ✓"
		}
		opts = append(opts, SelectionOption{
			ID:           rm,
			Label:        rm + cur,
			CallbackData: fmt.Sprintf("nx:s:%s:%d", tok, i),
		})
	}
	reply("Select **Reply Mode**:", &SelectionPrompt{
		Token:              tok,
		Title:              "Reply Mode",
		Action:             "reply",
		Options:            opts,
		ShowCancel:         true,
		CancelLabel:        "Cancel",
		CancelCallbackData: "nx:c:" + tok,
	})
	return nil
}

func (h *Hub) handleCallbackToken(
	ctx context.Context,
	inst store.ChannelInstanceRecord,
	m *appplugin.Manifest,
	secrets map[string]string,
	ev InboundEvent,
	chatKey, chatType, cb string,
	reply func(string, *SelectionPrompt),
) error {
	binding, err := h.store.GetChannelBindingByChatKey(ctx, inst.ID, chatKey)
	if err != nil {
		return err
	}
	if binding == nil {
		reply("🔒 This chat is not bound to Nex.", nil)
		return nil
	}
	if chatType != "private" && ev.UserID != "" && ev.UserID != binding.ProviderUserID && !h.isAuthorizedUserOnInstance(ctx, inst.ID, ev.UserID) {
		return nil
	}

	if strings.HasPrefix(cb, "nx:c:") {
		tok := strings.TrimPrefix(cb, "nx:c:")
		entry := h.lookupSelectionToken(tok)
		if entry != nil {
			entry.used = true
			if entry.action == "approval" || entry.action == "ui_prompt" || entry.action == "plan_approval" {
				if proj := h.getProjection(inst.ID, chatKey); proj != nil {
					h.cancelPendingInteraction(ctx, inst, m, secrets, binding, proj)
				}
			}
		}
		h.clearButtonMessageBestEffort(ctx, inst, m, secrets, ev.ChatID, ev.ThreadID, ev.MessageID, "Canceled.")
		return nil
	}

	if !strings.HasPrefix(cb, "nx:s:") {
		return nil
	}
	parts := strings.Split(cb, ":")
	if len(parts) != 4 {
		return nil
	}
	tok := parts[2]
	idx, pErr := strconv.Atoi(parts[3])
	entry := h.lookupSelectionToken(tok)
	if pErr != nil || entry == nil || entry.used || entry.instanceID != inst.ID || entry.chatKey != chatKey || idx < 0 || idx >= len(entry.values) {
		reply("⚠️ This menu or prompt has expired. Please reopen it.", nil)
		return nil
	}
	selectedVal := entry.values[idx]

	switch entry.action {
	case "runner":
		entry.used = true
		return h.handleRunnerCommand(ctx, inst, binding, selectedVal, reply)
	case "workspace":
		entry.used = true
		return h.handleWorkspaceCommand(ctx, inst, binding, selectedVal, reply)
	case "session":
		entry.used = true
		return h.handleSessionsCommand(ctx, inst, binding, selectedVal, reply)
	case "model_provider":
		entry.used = true
		return h.handleModelCommand(ctx, inst, binding, selectedVal, reply)
	case "model":
		entry.used = true
		return h.handleModelCommand(ctx, inst, binding, selectedVal, reply)
	case "mode":
		entry.used = true
		return h.handleModeCommand(ctx, inst, binding, selectedVal, reply)
	case "think":
		entry.used = true
		return h.handleThinkCommand(ctx, inst, binding, selectedVal, reply)
	case "reply":
		entry.used = true
		return h.handleReplyCommand(ctx, inst, m, binding, selectedVal, reply)
	case "approval":
		return h.resolveApprovalChoice(ctx, inst, m, secrets, binding, entry, selectedVal, ev.MessageID, reply)
	case "ui_prompt":
		return h.resolveUIPromptChoice(ctx, inst, m, secrets, binding, entry, selectedVal, ev.MessageID, reply)
	case "plan_approval":
		return h.resolvePlanApprovalChoice(ctx, inst, m, secrets, binding, entry, selectedVal, ev.MessageID, reply)
	}
	return nil
}

func (h *Hub) tryHandlePendingTextReply(
	ctx context.Context,
	inst store.ChannelInstanceRecord,
	m *appplugin.Manifest,
	secrets map[string]string,
	binding *store.ChannelBindingRecord,
	text string,
	reply func(string, *SelectionPrompt),
) (bool, error) {
	proj := h.getProjection(inst.ID, binding.ChatKey)
	if proj == nil {
		return false, nil
	}
	pendingTok := proj.pendingInteractionToken()
	if pendingTok == "" {
		return false, nil
	}
	entry := h.lookupSelectionToken(pendingTok)
	if entry == nil || entry.used {
		return false, nil
	}

	// Numbered text selection (`1`, `2`, ...) or `0` to cancel.
	if n, err := strconv.Atoi(strings.TrimSpace(text)); err == nil {
		if n == 0 {
			entry.used = true
			h.cancelPendingInteraction(ctx, inst, m, secrets, binding, proj)
			reply("Canceled.", nil)
			return true, nil
		}
		if n >= 1 && n <= len(entry.values) {
			val := entry.values[n-1]
			switch entry.action {
			case "approval":
				return true, h.resolveApprovalChoice(ctx, inst, m, secrets, binding, entry, val, proj.pendingInteractionMessageID(), reply)
			case "ui_prompt":
				return true, h.resolveUIPromptChoice(ctx, inst, m, secrets, binding, entry, val, proj.pendingInteractionMessageID(), reply)
			case "plan_approval":
				return true, h.resolvePlanApprovalChoice(ctx, inst, m, secrets, binding, entry, val, proj.pendingInteractionMessageID(), reply)
			}
		}
	}

	// Free-text custom answer for pending ui_prompt (e.g. kind="input" or allow_custom=true).
	if entry.action == "ui_prompt" && strings.TrimSpace(text) != "" {
		return true, h.resolveUIPromptChoice(ctx, inst, m, secrets, binding, entry, "__custom__:"+text, proj.pendingInteractionMessageID(), reply)
	}
	return false, nil
}

func (h *Hub) resolveApprovalChoice(
	ctx context.Context,
	inst store.ChannelInstanceRecord,
	m *appplugin.Manifest,
	secrets map[string]string,
	binding *store.ChannelBindingRecord,
	entry *selectionTokenEntry,
	choice string,
	msgID string,
	reply func(string, *SelectionPrompt),
) error {
	approvalID, _ := entry.meta["approval_id"].(string)
	sessionID, _ := entry.meta["session_id"].(string)
	toolName, _ := entry.meta["tool_name"].(string)
	if approvalID == "" || sessionID == "" {
		return nil
	}

	payload := protocol.ApprovalResolvePayload{ApprovalID: approvalID}
	statusText := ""
	switch choice {
	case "approve":
		payload.Approved = true
		statusText = fmt.Sprintf("✅ Approved `%s`.", toolName)
	case "approve_dir":
		payload.Approved = true
		payload.ApproveDirectory = true
		statusText = fmt.Sprintf("✅ Approved `%s` (directory granted).", toolName)
	case "approve_scope":
		payload.Approved = true
		payload.ApproveScope = true
		scopeLabel, _ := entry.meta["scope_label"].(string)
		if scopeLabel != "" {
			statusText = fmt.Sprintf("✅ Approved `%s` (session scope `%s` granted).", toolName, scopeLabel)
		} else {
			statusText = fmt.Sprintf("✅ Approved `%s` (session scope granted).", toolName)
		}
	case "approve_full":
		if permRank("full_access") > permRank(inst.Policy.MaxPermissionMode) {
			reply("🔒 Full access mode is disabled by this bot instance policy.", nil)
			return nil
		}
		payload.Approved = true
		payload.SwitchToFullAccess = true
		statusText = fmt.Sprintf("✅ Approved `%s` and switched to full access.", toolName)
	default:
		payload.Approved = false
		payload.Reason = "denied via IM channel"
		statusText = fmt.Sprintf("❌ Denied `%s`.", toolName)
	}

	// Business commit point: only mark handled AFTER ResolveApprovalHeadless succeeds!
	if err := h.bridge.ResolveApprovalHeadless(ctx, sessionID, payload); err != nil {
		reply("⚠️ Failed to submit approval: "+err.Error(), nil)
		return nil
	}
	entry.used = true
	if proj := h.getProjection(inst.ID, binding.ChatKey); proj != nil {
		proj.clearPendingInteraction(approvalID)
	}
	if !h.clearButtonMessageBestEffort(ctx, inst, m, secrets, binding.ChatID, binding.ThreadID, msgID, statusText) {
		reply(statusText, nil)
	}
	return nil
}

func (h *Hub) resolveUIPromptChoice(
	ctx context.Context,
	inst store.ChannelInstanceRecord,
	m *appplugin.Manifest,
	secrets map[string]string,
	binding *store.ChannelBindingRecord,
	entry *selectionTokenEntry,
	choice string,
	msgID string,
	reply func(string, *SelectionPrompt),
) error {
	requestID, _ := entry.meta["request_id"].(string)
	sessionID, _ := entry.meta["session_id"].(string)
	kind, _ := entry.meta["kind"].(string)
	if requestID == "" || sessionID == "" {
		return nil
	}

	payload := protocol.UIResolvePayload{RequestID: requestID}
	displayAnswer := choice
	if strings.HasPrefix(choice, "__custom__:") {
		val := strings.TrimPrefix(choice, "__custom__:")
		payload.Value = val
		payload.Confirmed = true
		displayAnswer = val
	} else if kind == "confirm" {
		payload.Confirmed = choice == "yes" || choice == "confirm"
		payload.Value = choice
	} else {
		payload.Value = choice
		payload.Confirmed = true
	}

	if err := h.bridge.ResolveUIPromptHeadless(ctx, sessionID, payload); err != nil {
		reply("⚠️ Failed to submit response: "+err.Error(), nil)
		return nil
	}
	entry.used = true
	if proj := h.getProjection(inst.ID, binding.ChatKey); proj != nil {
		proj.clearPendingInteraction(requestID)
	}
	statusText := fmt.Sprintf("✅ Submitted: %s", displayAnswer)
	if !h.clearButtonMessageBestEffort(ctx, inst, m, secrets, binding.ChatID, binding.ThreadID, msgID, statusText) {
		reply(statusText, nil)
	}
	return nil
}

func (h *Hub) resolvePlanApprovalChoice(
	ctx context.Context,
	inst store.ChannelInstanceRecord,
	m *appplugin.Manifest,
	secrets map[string]string,
	binding *store.ChannelBindingRecord,
	entry *selectionTokenEntry,
	choice string,
	msgID string,
	reply func(string, *SelectionPrompt),
) error {
	sessionID, _ := entry.meta["session_id"].(string)
	if sessionID == "" {
		sessionID = binding.ActiveSessionID
	}
	entry.used = true
	if proj := h.getProjection(inst.ID, binding.ChatKey); proj != nil {
		proj.clearPendingInteraction("plan")
	}

	if choice == "reject" {
		if !h.clearButtonMessageBestEffort(ctx, inst, m, secrets, binding.ChatID, binding.ThreadID, msgID, "📋 Plan review paused. Send feedback to revise the plan.") {
			reply("📋 Plan review paused. Send feedback to revise the plan.", nil)
		}
		return nil
	}

	nextMode := "interactive"
	if choice == "approve_full" && permRank("full_access") <= permRank(inst.Policy.MaxPermissionMode) {
		nextMode = "full_access"
	} else if permRank(nextMode) > permRank(inst.Policy.MaxPermissionMode) {
		nextMode = inst.Policy.MaxPermissionMode
	}
	binding.PermissionMode = nextMode
	_ = h.store.UpsertChannelBinding(ctx, *binding)

	statusText := fmt.Sprintf("✅ Plan approved (mode: `%s`). Starting implementation…", nextMode)
	if !h.clearButtonMessageBestEffort(ctx, inst, m, secrets, binding.ChatID, binding.ThreadID, msgID, statusText) {
		reply(statusText, nil)
	}

	return h.dispatchUserPrompt(ctx, inst, m, secrets, InboundEvent{
		ChatID:   binding.ChatID,
		ChatType: binding.ChatType,
		ThreadID: binding.ThreadID,
		UserID:   binding.ProviderUserID,
		Text:     "Plan approved. Proceed with implementation.",
	}, binding, "Plan approved. Proceed with implementation.", reply)
}

func (h *Hub) cancelPendingInteraction(
	ctx context.Context,
	inst store.ChannelInstanceRecord,
	m *appplugin.Manifest,
	secrets map[string]string,
	binding *store.ChannelBindingRecord,
	proj *sessionProjection,
) bool {
	tok := proj.pendingInteractionToken()
	if tok == "" {
		return false
	}
	entry := h.lookupSelectionToken(tok)
	if entry == nil || entry.used {
		return false
	}
	sessionID, _ := entry.meta["session_id"].(string)
	switch entry.action {
	case "approval":
		if approvalID, _ := entry.meta["approval_id"].(string); approvalID != "" && sessionID != "" {
			_ = h.bridge.ResolveApprovalHeadless(ctx, sessionID, protocol.ApprovalResolvePayload{
				ApprovalID: approvalID,
				Approved:   false,
				Reason:     "canceled via IM channel",
			})
			proj.clearPendingInteraction(approvalID)
		}
	case "ui_prompt":
		if requestID, _ := entry.meta["request_id"].(string); requestID != "" && sessionID != "" {
			_ = h.bridge.ResolveUIPromptHeadless(ctx, sessionID, protocol.UIResolvePayload{
				RequestID: requestID,
				Canceled:  true,
			})
			proj.clearPendingInteraction(requestID)
		}
	case "plan_approval":
		proj.clearPendingInteraction("plan")
	}
	entry.used = true
	return true
}

func (h *Hub) dispatchUserPrompt(
	ctx context.Context,
	inst store.ChannelInstanceRecord,
	m *appplugin.Manifest,
	secrets map[string]string,
	ev InboundEvent,
	binding *store.ChannelBindingRecord,
	text string,
	reply func(string, *SelectionPrompt),
) error {
	// Resolve runner strictly without silently falling back to another runner if offline.
	runnerID := h.effectiveRunnerID(ctx, inst, binding)
	if runnerID == "" {
		reply("❌ No Runner is selected or available. Use `/runner` to choose one.", nil)
		return nil
	}
	if !isRunnerAllowed(inst.Policy, runnerID) {
		reply("🔒 Selected Runner is no longer allowed by this bot instance policy. Use `/runner` to switch.", nil)
		return nil
	}
	if h.bridge == nil || !h.bridge.IsRunnerOnline(runnerID) {
		reply(fmt.Sprintf("⚠️ Target Runner `%s` is currently offline. Bring it online or switch with `/runner`.", runnerID), nil)
		return nil
	}

	workspacePath := h.effectiveWorkspacePath(ctx, inst, binding, runnerID)
	providerID, modelID := h.effectiveProviderModel(ctx, inst, binding)

	// Process attachments (images -> multimodal blocks, audio -> STT transcription, files -> context note).
	promptText, images, attNotes := h.processInboundAttachments(ctx, inst, m, secrets, ev.Attachments, text)
	if len(attNotes) > 0 {
		if promptText != "" {
			promptText += "\n\n"
		}
		promptText += strings.Join(attNotes, "\n")
	}
	if strings.TrimSpace(promptText) == "" && len(images) == 0 {
		return nil
	}
	if strings.TrimSpace(promptText) == "" && len(images) > 0 {
		promptText = "Please inspect the attached image(s) and help me accordingly."
	}

	// Verify active session still exists (if deleted externally, transparently create a replacement).
	sessionID := strings.TrimSpace(binding.ActiveSessionID)
	if sessionID != "" {
		if sess, err := h.store.GetSession(ctx, sessionID); err != nil || sess == nil {
			sessionID = ""
			binding.ActiveSessionID = ""
		}
	}
	if sessionID == "" {
		sessionID = "sess_" + uuid.NewString()
		binding.ActiveSessionID = sessionID
	}

	permMode := effectivePermissionMode(inst, binding)
	effort := effectiveThinkingEffort(inst, binding)

	if err := h.store.UpsertChannelBinding(ctx, *binding); err != nil {
		return err
	}

	// Register projection BEFORE dispatching prompt so fast events cannot beat the listener!
	proj := h.ensureProjection(inst, binding, sessionID)
	proj.beginRun(m, secrets)

	// Start periodic typing indicator if supported.
	if m != nil && m.Channel != nil && m.Channel.Capabilities.Typing {
		go h.sendTypingBestEffort(inst, secrets, TypingTarget{
			ChatID:    binding.ChatID,
			ThreadID:  binding.ThreadID,
			MessageID: ev.MessageID,
		})
	}

	_, err := h.bridge.DispatchSessionPrompt(ctx, protocol.PromptPayload{
		SessionID:      sessionID,
		RunnerID:       runnerID,
		PromptID:       "ch_" + uuid.NewString(),
		WorkspacePath:  workspacePath,
		ProviderID:     providerID,
		ModelID:        modelID,
		ThinkingEffort: ai.ThinkingEffort(effort),
		PermissionMode: permMode,
		Text:           promptText,
		Images:         images,
	})
	if err != nil {
		proj.markStopped()
		reply("⚠️ Failed to start task: "+err.Error(), nil)
		return nil
	}
	return nil
}

func (h *Hub) processInboundAttachments(
	ctx context.Context,
	inst store.ChannelInstanceRecord,
	m *appplugin.Manifest,
	secrets map[string]string,
	atts []InboundAttachment,
	baseText string,
) (string, []ai.ContentBlock, []string) {
	if len(atts) == 0 || m == nil || m.Channel == nil || !m.Channel.Capabilities.Attachments {
		return baseText, nil, nil
	}
	const maxAtts = 4
	if len(atts) > maxAtts {
		atts = atts[:maxAtts]
	}

	var images []ai.ContentBlock
	var notes []string
	text := baseText

	for _, att := range atts {
		found, rawRes, err := h.plugins.ExecChannelFnOptional(ctx, inst.PluginID, inst.ID, inst.Config, secrets, "downloadAttachment", att)
		if err != nil || !found || rawRes == nil {
			continue
		}
		var dl appplugin.ChannelMediaInfo
		if b, mErr := json.Marshal(rawRes); mErr == nil {
			_ = json.Unmarshal(b, &dl)
		}
		if dl.MediaID == "" {
			continue
		}
		data, info, rErr := h.plugins.ReadChannelMedia(dl.MediaID)
		if rErr != nil {
			continue
		}
		mimeType := info.MimeType
		if att.MimeType != "" && mimeType == "application/octet-stream" {
			mimeType = att.MimeType
		}
		filename := info.Filename
		if att.Filename != "" {
			filename = att.Filename
		}

		switch strings.ToLower(att.Kind) {
		case "image":
			images = append(images, ai.ImageBase64Block(mimeType, base64.StdEncoding.EncodeToString(data)))
			h.plugins.RemoveChannelMedia(dl.MediaID)
		case "audio":
			if h.bridge != nil {
				if transcript, tErr := h.bridge.TranscribeAudioBytes(ctx, filename, data); tErr == nil && strings.TrimSpace(transcript) != "" {
					if text != "" {
						text += "\n"
					}
					text += "[Voice transcript]: " + strings.TrimSpace(transcript)
					h.plugins.RemoveChannelMedia(dl.MediaID)
					continue
				}
			}
			notes = append(notes, fmt.Sprintf("[Attached audio: %s (%s, %d bytes, local_path=%s)]", filename, mimeType, len(data), h.plugins.ChannelMediaPath(dl.MediaID)))
		default:
			notes = append(notes, fmt.Sprintf("[Attached file: %s (%s, %d bytes, local_path=%s)]", filename, mimeType, len(data), h.plugins.ChannelMediaPath(dl.MediaID)))
		}
	}
	return text, images, notes
}

func (h *Hub) allowedRunnersForInstance(ctx context.Context, inst store.ChannelInstanceRecord) []store.RunnerRecord {
	runners, err := h.store.ListRunners(ctx)
	if err != nil {
		return nil
	}
	out := make([]store.RunnerRecord, 0, len(runners))
	for _, r := range runners {
		if isRunnerAllowed(inst.Policy, r.ID) {
			out = append(out, r)
		}
	}
	return out
}

func (h *Hub) collectWorkspaceCandidates(ctx context.Context, inst store.ChannelInstanceRecord, runnerID string) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(ws string) {
		ws = strings.TrimSpace(ws)
		if ws == "" || seen[ws] || !isWorkspaceAllowed(inst.Policy, ws) {
			return
		}
		seen[ws] = true
		out = append(out, ws)
	}
	if runnerID != "" {
		if r, err := h.store.GetRunner(ctx, runnerID); err == nil && r != nil {
			add(r.WorkspaceDefault)
		}
		if sessions, err := h.store.ListSessions(ctx, runnerID, false); err == nil {
			for _, s := range sessions {
				add(s.WorkspacePath)
				if len(out) >= 10 {
					break
				}
			}
		}
	}
	add(inst.Policy.DefaultWorkspacePath)
	for _, ws := range inst.Policy.AllowedWorkspaces {
		if ws != "*" {
			add(ws)
		}
	}
	sort.Strings(out)
	return out
}

func (h *Hub) firstEnabledModel(ctx context.Context) (providerID, modelID string) {
	providers, err := h.store.ListProviders(ctx)
	if err != nil {
		return "", ""
	}
	for _, p := range providers {
		if !p.Enabled {
			continue
		}
		models, err := h.store.ListModels(ctx, p.ID)
		if err != nil {
			continue
		}
		for _, m := range models {
			return p.ID, m.ID
		}
	}
	return "", ""
}

func (h *Hub) formatHelpText() string {
	return strings.Join([]string{
		"**Nex Bot Commands**",
		"• `/status` — Show runner, workspace, model, mode, and active session",
		"• `/new` — Start a fresh conversation",
		"• `/sessions` — Switch to a recent Nex session",
		"• `/runner` — Select target Runner",
		"• `/workspace` — Select or set workspace path",
		"• `/model` — Select AI provider & model",
		"• `/mode` — Switch permission mode",
		"• `/think` — Set thinking effort",
		"• `/reply` — Set reply detail mode",
		"• `/stop` — Stop the active running task",
		"• `/bind <code>` — Bind chat using a one-time code from Settings",
	}, "\n")
}

func (h *Hub) formatStatusText(ctx context.Context, inst store.ChannelInstanceRecord, b *store.ChannelBindingRecord) string {
	runnerID := h.effectiveRunnerID(ctx, inst, b)
	runnerDesc := "(none)"
	if runnerID != "" {
		name := runnerID
		if r, err := h.store.GetRunner(ctx, runnerID); err == nil && r != nil && r.Name != "" {
			name = r.Name
		}
		status := "offline"
		if h.bridge != nil && h.bridge.IsRunnerOnline(runnerID) {
			status = "online"
		}
		runnerDesc = fmt.Sprintf("%s (%s)", name, status)
	}
	provID, modID := h.effectiveProviderModel(ctx, inst, b)
	modelDesc := "(default)"
	if provID != "" || modID != "" {
		modelDesc = strings.Trim(provID+"/"+modID, "/")
	}
	sessDesc := "draft (next message creates a new session)"
	if b.ActiveSessionID != "" {
		st := "idle"
		title := b.ActiveSessionID
		if s, err := h.store.GetSession(ctx, b.ActiveSessionID); err == nil && s != nil {
			st = s.Status
			if s.Title != "" {
				title = s.Title
			}
		}
		sessDesc = fmt.Sprintf("%s (`%s`, %s)", title, b.ActiveSessionID, st)
	}
	ws := h.effectiveWorkspacePath(ctx, inst, b, runnerID)
	if ws == "" {
		ws = "(default)"
	}
	mode := effectivePermissionMode(inst, b)
	effort := effectiveThinkingEffort(inst, b)
	rm := effectiveReplyMode(inst, b)
	return fmt.Sprintf(
		"**Nex Channel Status** (%s)\n• Runner: %s\n• Workspace: `%s`\n• Model: `%s`\n• Mode: `%s` | Think: `%s` | Reply: `%s`\n• Session: %s",
		inst.Name, runnerDesc, ws, modelDesc, mode, effort, rm, sessDesc,
	)
}

func bindingLabel(b store.ChannelBindingRecord) string {
	if b.DisplayName != "" {
		return b.DisplayName
	}
	return b.ChatKey
}

func parseSlashCommand(text string) (cmd, arg string) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "/") {
		return "", ""
	}
	fields := strings.SplitN(trimmed[1:], " ", 2)
	rawCmd := strings.TrimSpace(fields[0])
	// Strip Telegram `/cmd@botusername` suffix.
	if at := strings.IndexByte(rawCmd, '@'); at > 0 {
		rawCmd = rawCmd[:at]
	}
	cmd = strings.ToLower(rawCmd)
	if len(fields) == 2 {
		arg = strings.TrimSpace(fields[1])
	}
	return cmd, arg
}

func isRunnerAllowed(p store.ChannelInstancePolicy, runnerID string) bool {
	if len(p.AllowedRunners) == 0 {
		return true
	}
	for _, item := range p.AllowedRunners {
		if item == "*" || item == runnerID {
			return true
		}
	}
	return false
}

func isWorkspaceAllowed(p store.ChannelInstancePolicy, ws string) bool {
	if len(p.AllowedWorkspaces) == 0 {
		return true
	}
	for _, item := range p.AllowedWorkspaces {
		if item == "*" || item == ws || (item != "" && strings.HasPrefix(ws, strings.TrimRight(item, "/")+"/")) {
			return true
		}
	}
	return false
}

func permRank(mode string) int {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "read_only":
		return 1
	case "plan":
		return 2
	case "interactive":
		return 3
	case "full_access":
		return 4
	default:
		return 3
	}
}
