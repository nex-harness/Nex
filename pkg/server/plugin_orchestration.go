package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/appplugin"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

const maxPluginPromptQueueDepth = 16

type pluginPromptQueueState struct {
	mu           sync.Mutex
	queues       map[string][]appplugin.PluginSendPromptReq
	pendingBlock map[string]int // count of active ui_prompt / approval blockers per session
}

func (s *Server) ensurePluginOrchState() *pluginPromptQueueState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pluginOrch == nil {
		s.pluginOrch = &pluginPromptQueueState{
			queues:       make(map[string][]appplugin.PluginSendPromptReq),
			pendingBlock: make(map[string]int),
		}
	}
	return s.pluginOrch
}

func (s *Server) initPluginOrchestration(ctx context.Context) {
	if s.appPluginHost == nil {
		return
	}
	s.ensurePluginOrchState()
	s.appPluginHost.SetBridge(s)
	s.SubscribeSessionEvents("__plugin_orchestration__", s.handlePluginObservedSessionEvent)
	s.appPluginHost.SyncEventTriggers(ctx)
	s.appPluginHost.SyncCronTriggers(ctx)
}

func (s *Server) syncPluginOrchestrators(ctx context.Context) {
	if s.appPluginHost == nil {
		return
	}
	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		s.appPluginHost.SyncEventTriggers(bgCtx)
		s.appPluginHost.SyncCronTriggers(bgCtx)
	}()
	_ = ctx
}

func (s *Server) handlePluginObservedSessionEvent(sessionID string, ev store.SessionEvent) {
	if s.appPluginHost == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	evType := ev.EventType
	switch evType {
	case "turn_end", "agent_end", "ui_prompt_requested", "ui_prompt_resolved", "approval_requested", "approval_resolved":
	default:
		return
	}

	st := s.ensurePluginOrchState()
	switch evType {
	case "ui_prompt_requested", "approval_requested":
		st.mu.Lock()
		st.pendingBlock[sessionID]++
		st.mu.Unlock()
	case "ui_prompt_resolved", "approval_resolved":
		st.mu.Lock()
		if st.pendingBlock[sessionID] > 0 {
			st.pendingBlock[sessionID]--
		}
		st.mu.Unlock()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := s.store.GetSession(ctx, sessionID)
	if err != nil || sess == nil || strings.TrimSpace(sess.SourcePluginID) == "" {
		return
	}

	var payloadMap map[string]any
	_ = json.Unmarshal(ev.Payload, &payloadMap)
	if payloadMap == nil {
		payloadMap = map[string]any{}
	}

	dispatchType := evType
	if evType == "agent_end" {
		if reason, _ := payloadMap["reason"].(string); reason == "error" {
			dispatchType = "session_error"
		}
	}

	if dispatchType != "agent_end" {
		s.appPluginHost.DispatchSessionEventAsync(sess.SourcePluginID, map[string]any{
			"event_type":       dispatchType,
			"session_id":       sess.ID,
			"external_key":     sess.ExternalKey,
			"runner_id":        sess.RunnerID,
			"workspace_path":   sess.WorkspacePath,
			"status":           sess.Status,
			"payload":          payloadMap,
			"seq":              ev.Seq,
			"created_at":       ev.CreatedAt,
		})
	}

	if evType == "agent_end" {
		st.mu.Lock()
		st.pendingBlock[sessionID] = 0
		queued := st.queues[sessionID]
		delete(st.queues, sessionID)
		st.mu.Unlock()

		if len(queued) > 0 {
			go s.drainPluginPromptQueue(sess.SourcePluginID, sess.ID, queued)
		}
	}
}

func (s *Server) drainPluginPromptQueue(pluginID, sessionID string, queued []appplugin.PluginSendPromptReq) {
	if len(queued) == 0 {
		return
	}
	// Coalesce consecutive queued batches into a single follow-up turn.
	merged := queued[len(queued)-1]
	if len(queued) > 1 {
		var parts []string
		var media []string
		for _, item := range queued {
			if t := strings.TrimSpace(item.Text); t != "" {
				parts = append(parts, t)
			}
			media = append(media, item.MediaIDs...)
		}
		merged.Text = strings.Join(parts, "\n\n")
		merged.MediaIDs = media
	}
	merged.BusyPolicy = "skip"
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, _ = s.SendPluginPrompt(ctx, pluginID, sessionID, merged)
}

func (s *Server) prependPendingExternalContext(ctx context.Context, sessionID, text string) (string, int64) {
	entries, err := s.store.ListPendingContext(ctx, sessionID)
	if err != nil || len(entries) == 0 {
		return text, 0
	}
	var sb strings.Builder
	sb.WriteString("<external_context_sync>\n")
	var maxID int64
	for _, e := range entries {
		if e.ID > maxID {
			maxID = e.ID
		}
		ts := time.UnixMilli(e.CreatedAt).Format(time.RFC3339)
		sender := strings.TrimSpace(e.Sender)
		if sender == "" {
			sender = "external"
		}
		fmt.Fprintf(&sb, "[%s] (%s): %s\n", ts, sender, strings.TrimSpace(e.Content))
	}
	sb.WriteString("</external_context_sync>\n\n")
	sb.WriteString(text)
	return sb.String(), maxID
}

// --- appplugin.HostBridge implementation on Server ---

func (s *Server) sessionRecordToMap(sess store.SessionRecord) map[string]any {
	st := s.ensurePluginOrchState()
	st.mu.Lock()
	qDepth := len(st.queues[sess.ID])
	blockers := st.pendingBlock[sess.ID]
	st.mu.Unlock()

	return map[string]any{
		"id":                 sess.ID,
		"runner_id":          sess.RunnerID,
		"title":              sess.Title,
		"workspace_path":     sess.WorkspacePath,
		"agent_profile_slug": sess.AgentProfileSlug,
		"provider_id":        sess.ProviderID,
		"model_id":           sess.ModelID,
		"thinking_effort":    sess.ThinkingEffort,
		"permission_mode":    sess.PermissionMode,
		"source_plugin_id":   sess.SourcePluginID,
		"external_key":       sess.ExternalKey,
		"sidebar_visibility": sess.SidebarVisibility,
		"status":             sess.Status,
		"queue_depth":        qDepth,
		"has_pending_prompt": blockers > 0,
		"created_at":         sess.CreatedAt,
		"updated_at":         sess.UpdatedAt,
		"last_active_at":     sess.LastActiveAt,
	}
}

func (s *Server) FindOrCreatePluginSession(ctx context.Context, pluginID string, req appplugin.PluginSessionCreateReq) (map[string]any, error) {
	extKey := strings.TrimSpace(req.ExternalKey)
	if extKey == "" {
		return nil, errors.New("external_key is required")
	}
	runnerID := strings.TrimSpace(req.RunnerID)
	if runnerID == "" {
		runners, _ := s.store.ListRunners(ctx)
		for _, r := range runners {
			if r.Status == "online" {
				runnerID = r.ID
				break
			}
		}
		if runnerID == "" && len(runners) > 0 {
			runnerID = runners[0].ID
		}
	}
	if runnerID == "" {
		return nil, errors.New("runner_id is required")
	}
	wsPath := strings.TrimSpace(req.WorkspacePath)
	if wsPath == "" {
		if r, err := s.store.GetRunner(ctx, runnerID); err == nil && r != nil {
			wsPath = r.WorkspaceDefault
		}
	}
	permMode := strings.TrimSpace(req.PermissionMode)
	if permMode == "" {
		permMode = "interactive"
	}
	if !validSessionMode(req.ProviderID, permMode) {
		return nil, fmt.Errorf("invalid permission_mode %q", permMode)
	}
	vis := strings.TrimSpace(req.SidebarVisibility)
	if vis == "" {
		vis = "attention_only"
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = extKey
	}
	sess, created, err := s.store.FindOrCreatePluginSession(ctx, store.SessionRecord{
		RunnerID:          runnerID,
		Title:             title,
		WorkspacePath:     wsPath,
		AgentProfileSlug:  strings.TrimSpace(req.AgentProfile),
		ProviderID:        strings.TrimSpace(req.ProviderID),
		ModelID:           strings.TrimSpace(req.ModelID),
		ThinkingEffort:    strings.TrimSpace(req.ThinkingEffort),
		PermissionMode:    permMode,
		SourcePluginID:    pluginID,
		ExternalKey:       extKey,
		SidebarVisibility: vis,
		Status:            "idle",
	})
	if err != nil {
		return nil, err
	}
	out := s.sessionRecordToMap(sess)
	out["created"] = created
	return out, nil
}

func (s *Server) requirePluginOwnedSession(ctx context.Context, pluginID, sessionID string) (*store.SessionRecord, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil, errors.New("session_id is required")
	}
	sess, err := s.store.GetSession(ctx, sid)
	if err != nil || sess == nil {
		return nil, fmt.Errorf("session %q not found", sid)
	}
	if sess.SourcePluginID != strings.TrimSpace(pluginID) {
		return nil, fmt.Errorf("plugin %q does not own session %q", pluginID, sid)
	}
	return sess, nil
}

func (s *Server) GetPluginSession(ctx context.Context, pluginID, sessionID string) (map[string]any, error) {
	sess, err := s.requirePluginOwnedSession(ctx, pluginID, sessionID)
	if err != nil {
		return nil, err
	}
	return s.sessionRecordToMap(*sess), nil
}

func (s *Server) ListPluginSessions(ctx context.Context, pluginID, extKeyPrefix, status string, limit int) ([]map[string]any, error) {
	list, err := s.store.ListSessionsByPlugin(ctx, pluginID, extKeyPrefix, status, limit)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list))
	for _, sess := range list {
		out = append(out, s.sessionRecordToMap(sess))
	}
	return out, nil
}

func (s *Server) UpdatePluginSession(ctx context.Context, pluginID, sessionID string, patch appplugin.PluginSessionUpdateReq) (map[string]any, error) {
	sess, err := s.requirePluginOwnedSession(ctx, pluginID, sessionID)
	if err != nil {
		return nil, err
	}
	if patch.Title != nil && strings.TrimSpace(*patch.Title) != "" {
		sess.Title = strings.TrimSpace(*patch.Title)
	}
	if patch.RunnerID != nil && strings.TrimSpace(*patch.RunnerID) != "" {
		sess.RunnerID = strings.TrimSpace(*patch.RunnerID)
	}
	if patch.WorkspacePath != nil {
		sess.WorkspacePath = strings.TrimSpace(*patch.WorkspacePath)
	}
	if patch.ProviderID != nil {
		sess.ProviderID = strings.TrimSpace(*patch.ProviderID)
	}
	if patch.ModelID != nil {
		sess.ModelID = strings.TrimSpace(*patch.ModelID)
	}
	if patch.ThinkingEffort != nil {
		sess.ThinkingEffort = strings.TrimSpace(*patch.ThinkingEffort)
	}
	if patch.AgentProfile != nil && strings.TrimSpace(*patch.AgentProfile) != "" {
		sess.AgentProfileSlug = strings.TrimSpace(*patch.AgentProfile)
	}
	if patch.PermissionMode != nil && strings.TrimSpace(*patch.PermissionMode) != "" {
		pm := strings.TrimSpace(*patch.PermissionMode)
		if !validSessionMode(sess.ProviderID, pm) {
			return nil, fmt.Errorf("invalid permission_mode %q", pm)
		}
		sess.PermissionMode = pm
	}
	if patch.SidebarVisibility != nil && strings.TrimSpace(*patch.SidebarVisibility) != "" {
		sess.SidebarVisibility = store.NormalizeSidebarVisibility(*patch.SidebarVisibility)
	}

	updated, err := s.store.UpdatePluginSession(ctx, *sess)
	if err != nil {
		return nil, err
	}
	updEnv, _ := protocol.NewEnvelope(protocol.TypeSessionUpdated, protocol.SessionUpdatedPayload{
		SessionID:     updated.ID,
		RunnerID:      updated.RunnerID,
		WorkspacePath: updated.WorkspacePath,
		WorktreeID:    updated.WorktreeID,
		ProjectPath:   updated.ProjectPath,
	})
	updEnv.SessionID = updated.ID
	updEnv.RunnerID = updated.RunnerID
	s.broadcastToAllClients(ctx, updEnv)
	return s.sessionRecordToMap(*updated), nil
}

func (s *Server) SendPluginPrompt(ctx context.Context, pluginID, sessionID string, req appplugin.PluginSendPromptReq) (map[string]any, error) {
	sess, err := s.requirePluginOwnedSession(ctx, pluginID, sessionID)
	if err != nil {
		return nil, err
	}
	text := strings.TrimSpace(req.Text)
	if text == "" && len(req.MediaIDs) == 0 {
		return nil, errors.New("prompt text or media_ids is required")
	}

	policy := strings.ToLower(strings.TrimSpace(req.BusyPolicy))
	if policy == "" {
		policy = "queue"
	}

	st := s.ensurePluginOrchState()
	st.mu.Lock()
	hasBlocker := st.pendingBlock[sess.ID] > 0
	isBusy := sess.Status == "running" || hasBlocker
	if isBusy {
		switch policy {
		case "skip":
			st.mu.Unlock()
			return map[string]any{"ok": true, "status": "skipped", "busy": true, "session_id": sess.ID}, nil
		case "queue":
			if len(st.queues[sess.ID]) >= maxPluginPromptQueueDepth {
				st.mu.Unlock()
				return nil, fmt.Errorf("session %q prompt queue is full (%d)", sess.ID, maxPluginPromptQueueDepth)
			}
			st.queues[sess.ID] = append(st.queues[sess.ID], req)
			depth := len(st.queues[sess.ID])
			st.mu.Unlock()
			return map[string]any{"ok": true, "status": "queued", "queue_depth": depth, "session_id": sess.ID}, nil
		case "steer":
			st.mu.Unlock()
			steerEnv, _ := protocol.NewEnvelope(protocol.TypeSessionSteer, map[string]any{
				"session_id": sess.ID,
				"text":       text,
			})
			steerEnv.SessionID = sess.ID
			steerEnv.RunnerID = sess.RunnerID
			s.mu.RLock()
			rc := s.runners[sess.RunnerID]
			s.mu.RUnlock()
			if rc == nil {
				return nil, fmt.Errorf("runner %q is offline; cannot steer", sess.RunnerID)
			}
			if sErr := rc.sendJSON(ctx, steerEnv); sErr != nil {
				return nil, sErr
			}
			return map[string]any{"ok": true, "status": "steered", "session_id": sess.ID}, nil
		default:
			st.mu.Unlock()
			return nil, fmt.Errorf("unsupported busy_policy %q", req.BusyPolicy)
		}
	}
	st.mu.Unlock()

	var images []ai.ContentBlock
	for _, mid := range req.MediaIDs {
		data, info, mErr := s.appPluginHost.ReadChannelMedia(mid)
		if mErr != nil || info == nil || !strings.HasPrefix(strings.ToLower(info.MimeType), "image/") {
			continue
		}
		images = append(images, ai.ContentBlock{
			Type:     ai.BlockImage,
			MimeType: info.MimeType,
			DataB64:  base64.StdEncoding.EncodeToString(data),
		})
	}

	runnerID := strings.TrimSpace(req.RunnerID)
	if runnerID == "" {
		runnerID = sess.RunnerID
	}
	wsPath := strings.TrimSpace(req.WorkspacePath)
	if wsPath == "" {
		wsPath = sess.WorkspacePath
	}
	provID := strings.TrimSpace(req.ProviderID)
	if provID == "" {
		provID = sess.ProviderID
	}
	modelID := strings.TrimSpace(req.ModelID)
	if modelID == "" {
		modelID = sess.ModelID
	}
	effort := strings.TrimSpace(req.ThinkingEffort)
	if effort == "" {
		effort = sess.ThinkingEffort
	}
	permMode := strings.TrimSpace(req.PermissionMode)
	if permMode == "" {
		permMode = sess.PermissionMode
	}
	profile := strings.TrimSpace(req.AgentProfile)
	if profile == "" {
		profile = sess.AgentProfileSlug
	}

	sid, err := s.DispatchSessionPrompt(ctx, protocol.PromptPayload{
		SessionID:        sess.ID,
		RunnerID:         runnerID,
		PromptID:         "plug_" + uuid.NewString(),
		WorkspacePath:    wsPath,
		AgentProfileSlug: profile,
		ProviderID:       provID,
		ModelID:          modelID,
		ThinkingEffort:   ai.ThinkingEffort(effort),
		PermissionMode:   permMode,
		Text:             text,
		Images:           images,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "status": "dispatched", "session_id": sid}, nil
}

func (s *Server) AppendPluginContext(ctx context.Context, pluginID, sessionID string, req appplugin.PluginAppendContextReq) (map[string]any, error) {
	sess, err := s.requirePluginOwnedSession(ctx, pluginID, sessionID)
	if err != nil {
		return nil, err
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return nil, errors.New("context text is required")
	}
	ts := req.Timestamp
	if ts <= 0 {
		ts = time.Now().UnixMilli()
	}
	sender := strings.TrimSpace(req.Sender)
	if sender == "" {
		sender = "owner_external"
	}

	// Track 1: persist visible timeline event on Server (does not wake LLM).
	rawPayload, _ := json.Marshal(map[string]any{
		"type":             "external_context_sync",
		"source_plugin_id": pluginID,
		"external_key":     sess.ExternalKey,
		"sender":           sender,
		"text":             text,
		"timestamp":        ts,
	})
	savedEv, evErr := s.store.AppendSessionEvent(ctx, store.SessionEvent{
		SessionID: sess.ID,
		TurnIdx:   0,
		EventType: "external_context_sync",
		Payload:   rawPayload,
		CreatedAt: ts,
	}, false)
	if evErr != nil {
		return nil, evErr
	}
	outEnv, _ := protocol.NewEnvelope(protocol.TypeSessionEvent, savedEv)
	outEnv.SessionID = savedEv.SessionID
	outEnv.RunnerID = sess.RunnerID
	outEnv.Seq = savedEv.Seq
	s.broadcastSessionEvent(ctx, savedEv.SessionID, outEnv)

	// Track 2: enqueue for guaranteed injection on next prompt turn (any Runner or ACP agent).
	queued, qErr := s.store.AppendPendingContext(ctx, store.PendingContextEntry{
		SessionID:      sess.ID,
		SourcePluginID: pluginID,
		Sender:         sender,
		Content:        text,
		CreatedAt:      ts,
	})
	if qErr != nil {
		return nil, qErr
	}
	return map[string]any{
		"ok":         true,
		"session_id": sess.ID,
		"event_seq":  savedEv.Seq,
		"pending_id": queued.ID,
	}, nil
}

func (s *Server) AbortPluginSession(ctx context.Context, pluginID, sessionID string, clearQueue bool) (bool, error) {
	sess, err := s.requirePluginOwnedSession(ctx, pluginID, sessionID)
	if err != nil {
		return false, err
	}
	if clearQueue {
		st := s.ensurePluginOrchState()
		st.mu.Lock()
		delete(st.queues, sess.ID)
		st.mu.Unlock()
	}
	return s.AbortSessionHeadless(ctx, sess.ID), nil
}

// --- Plugin-Owned Native Cron Management ---

func (s *Server) ListPluginCronJobs(ctx context.Context, pluginID string) ([]store.CronJobRecord, error) {
	return s.store.ListCronJobsByPlugin(ctx, pluginID)
}

func (s *Server) UpsertPluginCronJob(ctx context.Context, pluginID string, job store.CronJobRecord) (store.CronJobRecord, error) {
	pid := strings.TrimSpace(pluginID)
	if strings.TrimSpace(job.CronExpr) == "" || strings.TrimSpace(job.Prompt) == "" {
		return store.CronJobRecord{}, errors.New("cron_expr and prompt are required")
	}
	if job.ID != "" {
		if existing, err := s.store.GetCronJob(ctx, job.ID); err == nil && existing != nil {
			if existing.SourcePluginID != pid {
				return store.CronJobRecord{}, fmt.Errorf("plugin %q cannot modify cron job %q", pid, job.ID)
			}
		}
	}
	if strings.TrimSpace(job.TargetSessionID) != "" {
		targetSess, err := s.requirePluginOwnedSession(ctx, pid, job.TargetSessionID)
		if err != nil {
			return store.CronJobRecord{}, err
		}
		if strings.TrimSpace(job.RunnerID) == "" {
			job.RunnerID = targetSess.RunnerID
		}
		if strings.TrimSpace(job.WorkspacePath) == "" {
			job.WorkspacePath = targetSess.WorkspacePath
		}
		if strings.TrimSpace(job.ProviderID) == "" {
			job.ProviderID = targetSess.ProviderID
		}
		if strings.TrimSpace(job.ModelID) == "" {
			job.ModelID = targetSess.ModelID
		}
		if strings.TrimSpace(job.ThinkingEffort) == "" {
			job.ThinkingEffort = targetSess.ThinkingEffort
		}
		if strings.TrimSpace(job.AgentProfileSlug) == "" {
			job.AgentProfileSlug = targetSess.AgentProfileSlug
		}
	}
	if strings.TrimSpace(job.RunnerID) == "" {
		return store.CronJobRecord{}, errors.New("runner_id is required")
	}
	if strings.TrimSpace(job.Title) == "" {
		job.Title = job.Prompt
		if len(job.Title) > 48 {
			job.Title = job.Title[:48]
		}
	}
	job.SourcePluginID = pid
	saved, err := s.store.UpsertCronJob(ctx, job)
	if err != nil {
		return store.CronJobRecord{}, err
	}
	s.BroadcastConfigSync(ctx)
	return saved, nil
}

func (s *Server) DeletePluginCronJob(ctx context.Context, pluginID, jobID string) error {
	existing, err := s.store.GetCronJob(ctx, strings.TrimSpace(jobID))
	if err != nil || existing == nil {
		return fmt.Errorf("cron job %q not found", jobID)
	}
	if existing.SourcePluginID != strings.TrimSpace(pluginID) {
		return fmt.Errorf("plugin %q cannot delete cron job %q", pluginID, jobID)
	}
	if err := s.store.DeleteCronJob(ctx, existing.ID); err != nil {
		return err
	}
	s.BroadcastConfigSync(ctx)
	return nil
}

func (s *Server) RunPluginCronJobNow(ctx context.Context, pluginID, jobID string) error {
	existing, err := s.store.GetCronJob(ctx, strings.TrimSpace(jobID))
	if err != nil || existing == nil {
		return fmt.Errorf("cron job %q not found", jobID)
	}
	if existing.SourcePluginID != strings.TrimSpace(pluginID) {
		return fmt.Errorf("plugin %q cannot run cron job %q", pluginID, jobID)
	}
	s.mu.RLock()
	rc := s.runners[existing.RunnerID]
	s.mu.RUnlock()
	if rc == nil {
		return fmt.Errorf("runner %q is offline", existing.RunnerID)
	}
	runEnv, err := protocol.NewEnvelope(protocol.TypeCronRunNow, protocol.CronRunNowPayload{Job: *existing})
	if err != nil {
		return err
	}
	runEnv.RunnerID = existing.RunnerID
	return rc.sendJSON(ctx, runEnv)
}

// --- Read-Only Host Metadata APIs ---

func (s *Server) ListHostRunners(ctx context.Context) ([]map[string]any, error) {
	runners, err := s.store.ListRunners(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(runners))
	for _, r := range runners {
		item := map[string]any{
			"id":                r.ID,
			"name":              r.Name,
			"hostname":          r.Hostname,
			"status":            r.Status,
			"os":                r.OS,
			"arch":              r.Arch,
			"workspace_default": r.WorkspaceDefault,
			"delegation_policy": r.DelegationPolicy,
		}
		if len(r.Environment) > 0 {
			var envMeta struct {
				KnownRepos any `json:"known_repos,omitempty"`
			}
			if json.Unmarshal(r.Environment, &envMeta) == nil && envMeta.KnownRepos != nil {
				item["known_repos"] = envMeta.KnownRepos
			}
		}
		out = append(out, item)
	}
	return out, nil
}

func (s *Server) ListHostModels(ctx context.Context) (map[string]any, error) {
	providers, err := s.store.ListProviders(ctx)
	if err != nil {
		return nil, err
	}
	models, err := s.store.ListModels(ctx, "")
	if err != nil {
		return nil, err
	}
	safeProviders := make([]map[string]any, 0, len(providers))
	enabledProv := make(map[string]bool, len(providers))
	for _, p := range providers {
		if !p.Enabled {
			continue
		}
		enabledProv[p.ID] = true
		safeProviders = append(safeProviders, map[string]any{
			"id":                 p.ID,
			"name":               p.Name,
			"driver":             p.Driver,
			"allowed_runner_ids": p.AllowedRunnerIDs,
		})
	}
	safeModels := make([]map[string]any, 0, len(models))
	for _, m := range models {
		if !enabledProv[m.ProviderID] {
			continue
		}
		safeModels = append(safeModels, map[string]any{
			"id":                 m.ID,
			"provider_id":        m.ProviderID,
			"display_name":       m.DisplayName,
			"context_window":     m.ContextWindow,
			"supports_vision":    m.SupportsVision,
			"supports_tools":     m.SupportsTools,
			"supports_reasoning": m.SupportsReasoning,
		})
	}
	acpAgents := make([]map[string]any, 0)
	if cfgs, err := s.loadACPConfigs(ctx); err == nil {
		for _, c := range cfgs {
			if !c.Enabled {
				continue
			}
			acpAgents = append(acpAgents, map[string]any{
				"agent_id":    c.AgentID,
				"provider_id": "acp:" + c.AgentID,
				"runner_id":   c.RunnerID,
			})
		}
	}
	return map[string]any{
		"providers":  safeProviders,
		"models":     safeModels,
		"acp_agents": acpAgents,
	}, nil
}

func (s *Server) ListHostProfiles(ctx context.Context) ([]map[string]any, error) {
	profiles, err := s.store.ListAgentProfiles(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(profiles))
	for _, p := range profiles {
		out = append(out, map[string]any{
			"slug":            p.Slug,
			"display_name":    p.DisplayName,
			"description":     p.Description,
			"model_ref":       p.ModelRef,
			"thinking_effort": p.ThinkingEffort,
			"tools_allow":     p.ToolsAllow,
		})
	}
	return out, nil
}

func (s *Server) BrowseHostDirs(ctx context.Context, runnerID, dirPath string, includeHidden bool) (map[string]any, error) {
	rid := strings.TrimSpace(runnerID)
	if rid == "" {
		return nil, errors.New("runner_id is required")
	}
	env, err := protocol.NewEnvelope(protocol.TypeWorkspaceReq, map[string]any{
		"action":         "fs_browse_dirs",
		"workspace_path": strings.TrimSpace(dirPath),
		"include_hidden": includeHidden,
	})
	if err != nil {
		return nil, err
	}
	env.RunnerID = rid
	resp, err := s.callRunnerRPC(ctx, rid, env, 15*time.Second)
	if err != nil {
		return nil, err
	}
	if resp.Type == protocol.TypeError {
		return nil, fmt.Errorf("browseDirs error: %s", string(resp.Payload))
	}
	var parsed map[string]any
	if err := json.Unmarshal(resp.Payload, &parsed); err != nil {
		return nil, err
	}
	return parsed, nil
}

// --- Runner -> Server Plugin Tool Execution RPC ---

func (s *Server) handleRunnerPluginToolExec(ctx context.Context, rc *runnerConn, env protocol.Envelope) {
	reply := func(output string, isErr bool) {
		outEnv, _ := protocol.NewEnvelope(protocol.TypePluginToolResult, protocol.PluginToolResultPayload{
			Output:  output,
			IsError: isErr,
		})
		outEnv.ReplyTo = env.ID
		outEnv.SessionID = env.SessionID
		_ = rc.sendJSON(ctx, outEnv)
	}

	if s.appPluginHost == nil {
		reply("app plugin host is unavailable", true)
		return
	}
	var req protocol.PluginToolExecPayload
	if err := json.Unmarshal(env.Payload, &req); err != nil {
		reply("invalid plugin.tool_exec payload: "+err.Error(), true)
		return
	}

	// Always hydrate SourcePluginID & ExternalKey from Server's authoritative session record.
	callCtx := appplugin.ServerToolCallContext{
		SessionID:     strings.TrimSpace(req.SessionID),
		RunnerID:      rc.id,
		WorkspacePath: strings.TrimSpace(req.WorkspacePath),
	}
	if callCtx.SessionID != "" {
		if sess, err := s.store.GetSession(ctx, callCtx.SessionID); err == nil && sess != nil {
			callCtx.SourcePluginID = sess.SourcePluginID
			callCtx.ExternalKey = sess.ExternalKey
			if callCtx.WorkspacePath == "" {
				callCtx.WorkspacePath = sess.WorkspacePath
			}
		}
	}

	out, isErr, err := s.appPluginHost.InvokeServerTool(ctx, req.PluginID, req.ToolName, req.Arguments, callCtx)
	if err != nil {
		reply(err.Error(), true)
		return
	}
	reply(out, isErr)
}

// --- Inbound Plugin Webhook HTTP Handler ---

func (s *Server) handleAppPluginWebhook(w http.ResponseWriter, r *http.Request, pluginID string) {
	if s.appPluginHost == nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("app plugin host unavailable"))
		return
	}
	bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	query := make(map[string]string, len(r.URL.Query()))
	for k, vals := range r.URL.Query() {
		if len(vals) > 0 {
			query[k] = vals[0]
		}
	}
	headers := make(map[string]string, len(r.Header))
	for k, vals := range r.Header {
		if len(vals) > 0 {
			headers[strings.ToLower(k)] = vals[0]
		}
	}
	resp, err := s.appPluginHost.HandleWebhook(r.Context(), pluginID, appplugin.PluginWebhookRequest{
		Method:  r.Method,
		Path:    r.URL.Path,
		Query:   query,
		Headers: headers,
		Body:    string(bodyBytes),
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	for k, v := range resp.Headers {
		w.Header().Set(k, v)
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	}
	status := resp.Status
	if status <= 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	if resp.Body != "" {
		_, _ = w.Write([]byte(resp.Body))
	} else {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}
}
