package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

const sessionTitleSystemPrompt = "Generate a concise conversation title (max 14 Chinese characters or 7 English words) matching the user's primary language. Return ONLY the plain title text without quotes, markdown, prefixes, or trailing punctuation."

var (
	systemReminderTagRe = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)
	thinkTagBlockRe     = regexp.MustCompile(`(?is)<think>.*?</think>`)
)

type aiRenameSessionResponse struct {
	SessionID  string `json:"session_id"`
	Title      string `json:"title"`
	ProviderID string `json:"provider_id,omitempty"`
	ModelID    string `json:"model_id,omitempty"`
}

func (s *Server) markSessionTitleFinalized(sessionID string) {
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return
	}
	s.mu.Lock()
	if s.titleFinalizedSess == nil {
		s.titleFinalizedSess = make(map[string]bool)
	}
	s.titleFinalizedSess[id] = true
	s.mu.Unlock()
}

func (s *Server) isSessionTitleFinalized(sessionID string) bool {
	s.mu.RLock()
	done := s.titleFinalizedSess[sessionID]
	s.mu.RUnlock()
	return done
}

func (s *Server) broadcastSessionTitleUpdated(ctx context.Context, sessionID, runnerID, title string) {
	payloadBytes, err := json.Marshal(map[string]any{
		"type":  "session_title_updated",
		"title": title,
	})
	if err != nil {
		return
	}
	ev := store.SessionEvent{
		SessionID: sessionID,
		EventType: "session_title_updated",
		Payload:   payloadBytes,
		CreatedAt: time.Now().UnixMilli(),
	}
	outEnv, err := protocol.NewEnvelope(protocol.TypeSessionEvent, ev)
	if err != nil {
		return
	}
	outEnv.SessionID = sessionID
	outEnv.RunnerID = runnerID
	s.broadcastToAllClients(ctx, outEnv)
}

// resolveTitleModel picks the dedicated lightweight API model for AI session title generation
// (never ACP, so generating a title never spawns an external CLI process or burns ACP quota).
func (s *Server) resolveTitleModel(ctx context.Context, reqProvID, reqModelID string) (ai.Provider, string, string, *ai.ModelMeta, error) {
	prefs, _ := s.store.GetUserPreferences(ctx)
	provID := strings.TrimSpace(reqProvID)
	modelID := strings.TrimSpace(reqModelID)
	if provID == "" {
		provID = strings.TrimSpace(prefs.TitleProviderID)
	}
	if modelID == "" {
		modelID = strings.TrimSpace(prefs.TitleModelID)
	}
	// Never route title generation through an ACP agent.
	if strings.HasPrefix(provID, "acp:") {
		provID = ""
		modelID = ""
	}

	provs, err := s.store.ListProviders(ctx)
	if err != nil {
		return nil, "", "", nil, err
	}
	enabledByID := make(map[string]*store.ProviderRecord, len(provs))
	for i := range provs {
		if provs[i].Enabled && !strings.HasPrefix(provs[i].ID, "acp:") {
			enabledByID[provs[i].ID] = &provs[i]
		}
	}

	var chosen *store.ProviderRecord
	if provID != "" {
		if p, ok := enabledByID[provID]; ok {
			chosen = p
		} else {
			// Configured provider no longer enabled; fall back cleanly.
			modelID = ""
		}
	}
	if chosen == nil {
		for _, orderedID := range prefs.ProviderOrder {
			if p, ok := enabledByID[strings.TrimSpace(orderedID)]; ok {
				chosen = p
				break
			}
		}
	}
	if chosen == nil {
		for i := range provs {
			if provs[i].Enabled && !strings.HasPrefix(provs[i].ID, "acp:") {
				if chosen == nil || (chosen.APIKey == "" && provs[i].APIKey != "") {
					chosen = &provs[i]
				}
			}
		}
	}
	if chosen == nil {
		return nil, "", "", nil, errors.New("no enabled API provider configured for AI title generation")
	}

	apiKey := chosen.APIKey
	if apiKey == "" {
		if chosen.Driver == ai.DriverAnthropic {
			apiKey = os.Getenv("ANTHROPIC_API_KEY")
		} else {
			apiKey = os.Getenv("OPENAI_API_KEY")
		}
	}

	mods, _ := s.store.ListModels(ctx, chosen.ID)
	if modelID == "" {
		if len(mods) > 0 {
			if orderedModels := prefs.ModelOrder[chosen.ID]; len(orderedModels) > 0 {
				modSet := make(map[string]bool, len(mods))
				for _, m := range mods {
					modSet[m.ID] = true
				}
				for _, om := range orderedModels {
					if modSet[om] {
						modelID = om
						break
					}
				}
			}
			if modelID == "" {
				modelID = mods[0].ID
			}
		} else if chosen.Driver == ai.DriverAnthropic {
			modelID = "claude-sonnet-4-5"
		} else {
			modelID = "gpt-5-mini"
		}
	}

	var matchedMeta *ai.ModelMeta
	for i := range mods {
		if mods[i].ID == modelID {
			m := mods[i]
			matchedMeta = &m
			break
		}
	}

	prov, err := ai.NewProviderWithOptions(ai.ProviderOptions{
		Driver:       chosen.Driver,
		BaseURL:      chosen.BaseURL,
		APIKey:       apiKey,
		HTTPClient:   s.client,
		ExtraHeaders: chosen.ExtraHeaders,
		ProxyURL:     chosen.ProxyURL,
	})
	if err != nil {
		return nil, "", "", nil, err
	}
	return prov, chosen.ID, modelID, matchedMeta, nil
}

// resolveTitleThinkingEffort picks the lowest/off reasoning effort declared by the model so
// reasoning-capable models (e.g. DeepSeek, Qwen3, GPT-5, Gemini) do not burn tokens thinking.
func resolveTitleThinkingEffort(meta *ai.ModelMeta) ai.ThinkingEffort {
	if meta == nil {
		return ""
	}
	for k := range meta.ReasoningMap {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "off" || lk == "none" {
			return ai.ThinkingEffort("off")
		}
	}
	levels := ai.DefaultReasoningLevels(*meta)
	for _, want := range []string{"none", "off", "minimal", "low"} {
		for _, lvl := range levels {
			if strings.EqualFold(strings.TrimSpace(lvl), want) {
				return ai.ThinkingEffort(lvl)
			}
		}
	}
	return ""
}

type titleTurnSnippet struct {
	Role string
	Text string
}

func extractSessionTitleTranscript(events []store.SessionEvent, fallbackTitle string) (transcript string, firstUserRunes int) {
	var turns []titleTurnSnippet
	for _, ev := range events {
		if ev.EventType != "message_end" || len(ev.Payload) == 0 {
			continue
		}
		var payload struct {
			Message *struct {
				Role        string `json:"role"`
				DisplayText string `json:"display_text"`
				Content     []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(ev.Payload, &payload) != nil || payload.Message == nil {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(payload.Message.Role))
		if role != "user" && role != "assistant" {
			continue
		}
		var parts []string
		if role == "user" && strings.TrimSpace(payload.Message.DisplayText) != "" {
			parts = append(parts, payload.Message.DisplayText)
		} else {
			for _, b := range payload.Message.Content {
				if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
					parts = append(parts, b.Text)
				}
			}
		}
		joined := strings.TrimSpace(systemReminderTagRe.ReplaceAllString(strings.Join(parts, "\n"), ""))
		if joined == "" {
			continue
		}
		if role == "user" && strings.HasPrefix(joined, "[Background ") {
			continue
		}
		turns = append(turns, titleTurnSnippet{Role: role, Text: joined})
		if role == "user" && firstUserRunes == 0 {
			firstUserRunes = len([]rune(joined))
		}
	}

	if len(turns) == 0 {
		fb := strings.TrimSpace(fallbackTitle)
		if fb == "" {
			return "", 0
		}
		return "User: " + clipTitleRunes(fb, 300), len([]rune(fb))
	}

	// Select first exchange (up to 2 entries) + latest exchange (up to 2 entries) without duplicates.
	var selected []titleTurnSnippet
	if len(turns) <= 4 {
		selected = turns
	} else {
		selected = append(selected, turns[0], turns[1])
		selected = append(selected, turns[len(turns)-2], turns[len(turns)-1])
	}

	var sb strings.Builder
	for i, t := range selected {
		if i > 0 {
			sb.WriteByte('\n')
		}
		limit := 300
		label := "Assistant"
		if t.Role == "user" {
			limit = 450
			label = "User"
		}
		sb.WriteString(label)
		sb.WriteString(": ")
		sb.WriteString(clipTitleRunes(t.Text, limit))
	}
	return sb.String(), firstUserRunes
}

func clipTitleRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return strings.TrimSpace(string(runes[:maxRunes])) + "…"
}

func cleanGeneratedSessionTitle(raw string) string {
	s := strings.TrimSpace(thinkTagBlockRe.ReplaceAllString(raw, ""))
	if s == "" {
		return ""
	}
	for _, line := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			s = trimmed
			break
		}
	}
	for _, prefix := range []string{"Title:", "title:", "标题：", "标题:"} {
		if strings.HasPrefix(s, prefix) {
			s = strings.TrimSpace(strings.TrimPrefix(s, prefix))
		}
	}
	s = strings.Trim(s, "\"'`“”‘’《》【】「」[]#*-:： ")
	s = strings.TrimRight(s, ".。!！?？")
	s = strings.TrimSpace(s)
	if runes := []rune(s); len(runes) > 40 {
		s = string(runes[:40])
	}
	return s
}

func (s *Server) generateSessionTitle(ctx context.Context, sessionID, transcript, reqProvID, reqModelID string) (title, provID, modelID string, err error) {
	if strings.TrimSpace(transcript) == "" {
		return "", "", "", errors.New("conversation has no text content to summarize")
	}
	var prov ai.Provider
	var modelMeta *ai.ModelMeta
	if s.titleProviderOverride != nil {
		prov, provID, modelID, err = s.titleProviderOverride(ctx, reqProvID, reqModelID)
	} else {
		prov, provID, modelID, modelMeta, err = s.resolveTitleModel(ctx, reqProvID, reqModelID)
	}
	if err != nil {
		return "", "", "", err
	}

	// Keep MaxOutputTokens generous (2048) so reasoning/thinking models that cannot disable
	// internal reasoning still have budget left to emit the short title text instead of
	// exhausting a tiny cap on reasoning_content alone. Non-thinking models still stop
	// immediately after ~15-25 output tokens at EndTurn.
	req := &ai.StreamRequest{
		Model:           modelID,
		SystemPrompt:    sessionTitleSystemPrompt,
		Messages:        []ai.Message{ai.NewUserTextMessage(transcript)},
		MaxOutputTokens: 2048,
		ThinkingEffort:  resolveTitleThinkingEffort(modelMeta),
		SessionID:       sessionID,
	}
	if modelMeta != nil {
		req.ReasoningLevels = ai.DefaultReasoningLevels(*modelMeta)
		req.ReasoningMap = modelMeta.ReasoningMap
	}
	ch, err := prov.Stream(ctx, req)
	if err != nil {
		return "", provID, modelID, err
	}
	var sb strings.Builder
	var thinkingLen int
	var stopReason ai.StopReason
	for ev := range ch {
		switch ev.Type {
		case ai.StreamEventTextDelta:
			sb.WriteString(ev.TextDelta)
		case ai.StreamEventThinkingDelta:
			thinkingLen += len(ev.ThinkingDelta)
		case ai.StreamEventDone:
			stopReason = ev.StopReason
			if ev.Message != nil && sb.Len() == 0 {
				sb.WriteString(ev.Message.PlainText())
			}
		case ai.StreamEventError:
			if ev.Err != nil {
				return "", provID, modelID, ev.Err
			}
		}
	}
	clean := cleanGeneratedSessionTitle(sb.String())
	if clean == "" {
		log.Printf("[session_title] empty title from %s/%s (stop=%s thinking_bytes=%d)", provID, modelID, stopReason, thinkingLen)
		return "", provID, modelID, errors.New("model returned an empty title")
	}
	return clean, provID, modelID, nil
}

// handleSessionAIRename handles POST /api/v1/sessions/:id/ai-rename for manual AI renaming.
func (s *Server) handleSessionAIRename(w http.ResponseWriter, r *http.Request, sessID string) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	sess, err := s.store.GetSession(r.Context(), sessID)
	if err != nil || sess == nil {
		writeErr(w, http.StatusNotFound, errors.New("session not found"))
		return
	}
	var reqBody struct {
		ProviderID string `json:"provider_id"`
		ModelID    string `json:"model_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&reqBody)

	events, err := s.store.ListSessionEventsAfter(r.Context(), sessID, 0)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	transcript, _ := extractSessionTitleTranscript(events, sess.Title)
	if transcript == "" {
		writeErr(w, http.StatusBadRequest, errors.New("conversation has no content to rename"))
		return
	}

	genCtx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	cleanTitle, provID, modelID, err := s.generateSessionTitle(genCtx, sessID, transcript, reqBody.ProviderID, reqBody.ModelID)
	if err != nil {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("ai rename failed: %w", err))
		return
	}

	latest, gErr := s.store.GetSession(r.Context(), sessID)
	if gErr != nil || latest == nil {
		latest = sess
	}
	latest.Title = cleanTitle
	if _, err := s.store.CreateOrUpdateSession(r.Context(), *latest); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.markSessionTitleFinalized(sessID)
	s.broadcastSessionTitleUpdated(r.Context(), sessID, latest.RunnerID, cleanTitle)

	writeJSON(w, http.StatusOK, aiRenameSessionResponse{
		SessionID:  sessID,
		Title:      cleanTitle,
		ProviderID: provID,
		ModelID:    modelID,
	})
}

// maybeAutoRenameSessionAsync schedules a single low-cost background title generation after the
// first completed turn of a root chat session (works for both API and ACP sessions).
func (s *Server) maybeAutoRenameSessionAsync(sessionID, runnerID string) {
	if strings.TrimSpace(sessionID) == "" || strings.HasPrefix(sessionID, "sess_cron_") {
		return
	}
	prefs, err := s.store.GetUserPreferences(context.Background())
	if err != nil || !prefs.TitleAutoRename {
		return
	}

	s.mu.Lock()
	if s.titleFinalizedSess[sessionID] || s.titleInFlight[sessionID] {
		s.mu.Unlock()
		return
	}
	if s.titleInFlight == nil {
		s.titleInFlight = make(map[string]bool)
	}
	s.titleInFlight[sessionID] = true
	s.mu.Unlock()

	go func() {
		defer func() {
			s.mu.Lock()
			delete(s.titleInFlight, sessionID)
			s.mu.Unlock()
		}()

		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()

		sess, err := s.store.GetSession(ctx, sessionID)
		if err != nil || sess == nil || sess.Depth > 0 || strings.TrimSpace(sess.ParentSessionID) != "" {
			s.markSessionTitleFinalized(sessionID)
			return
		}
		initialTitle := sess.Title

		events, err := s.store.ListSessionEventsAfter(ctx, sessionID, 0)
		if err != nil {
			return
		}
		agentEndCount := 0
		for _, ev := range events {
			if ev.EventType == "agent_end" {
				agentEndCount++
			}
		}
		// Only auto-rename on the first completed turn so later turns never override or re-spend tokens.
		if agentEndCount > 1 {
			s.markSessionTitleFinalized(sessionID)
			return
		}

		transcript, firstUserRunes := extractSessionTitleTranscript(events, "")
		if firstUserRunes < 4 || transcript == "" {
			return
		}

		cleanTitle, _, _, err := s.generateSessionTitle(ctx, sessionID, transcript, "", "")
		if err != nil || cleanTitle == "" {
			return
		}

		// Optimistic guard: never overwrite if the user manually renamed while we were generating.
		if s.isSessionTitleFinalized(sessionID) {
			return
		}
		latest, err := s.store.GetSession(ctx, sessionID)
		if err != nil || latest == nil || latest.Title != initialTitle {
			s.markSessionTitleFinalized(sessionID)
			return
		}
		latest.Title = cleanTitle
		if _, err := s.store.CreateOrUpdateSession(ctx, *latest); err != nil {
			return
		}
		s.markSessionTitleFinalized(sessionID)
		if runnerID == "" {
			runnerID = latest.RunnerID
		}
		s.broadcastSessionTitleUpdated(ctx, sessionID, runnerID, cleanTitle)
	}()
}
