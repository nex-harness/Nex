package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

// SubscribeSessionEvents registers an in-process listener for live session events (both streaming deltas and persisted events).
func (s *Server) SubscribeSessionEvents(id string, fn func(sessionID string, ev store.SessionEvent)) {
	if strings.TrimSpace(id) == "" || fn == nil {
		return
	}
	s.sessionSubMu.Lock()
	if s.sessionSubs == nil {
		s.sessionSubs = make(map[string]func(sessionID string, ev store.SessionEvent))
	}
	s.sessionSubs[id] = fn
	s.sessionSubMu.Unlock()
}

// UnsubscribeSessionEvents removes an in-process session event listener.
func (s *Server) UnsubscribeSessionEvents(id string) {
	s.sessionSubMu.Lock()
	delete(s.sessionSubs, id)
	s.sessionSubMu.Unlock()
}

func (s *Server) notifySessionEventSubscribers(sessionID string, ev store.SessionEvent) {
	s.sessionSubMu.RLock()
	if len(s.sessionSubs) == 0 {
		s.sessionSubMu.RUnlock()
		return
	}
	listeners := make([]func(sessionID string, ev store.SessionEvent), 0, len(s.sessionSubs))
	for _, fn := range s.sessionSubs {
		listeners = append(listeners, fn)
	}
	s.sessionSubMu.RUnlock()
	for _, fn := range listeners {
		fn(sessionID, ev)
	}
}

// DispatchSessionPrompt starts or continues a conversation headlessly (e.g. from an IM Channel bot)
// through the exact same Server -> Runner pipeline used by Web/Desktop/Mobile clients.
func (s *Server) DispatchSessionPrompt(ctx context.Context, p protocol.PromptPayload) (string, error) {
	if p.PermissionMode != "" && !validSessionMode(p.ProviderID, p.PermissionMode) {
		return "", fmt.Errorf("invalid permission_mode %q", p.PermissionMode)
	}
	if p.ACPMode != "" && !validACPModeToken(p.ACPMode) {
		return "", fmt.Errorf("invalid acp_mode %q", p.ACPMode)
	}
	if strings.TrimSpace(p.RunnerID) == "" {
		if strings.TrimSpace(p.SessionID) != "" {
			if sess, err := s.store.GetSession(ctx, p.SessionID); err == nil && sess != nil {
				p.RunnerID = sess.RunnerID
			}
		}
	}
	if strings.TrimSpace(p.RunnerID) == "" {
		return "", errors.New("runner_id is required")
	}
	return s.dispatchPromptInternal(ctx, nil, "", p)
}

// AbortSessionHeadless stops a running session (or pending prompt waiting for runner connect).
func (s *Server) AbortSessionHeadless(ctx context.Context, sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return false
	}
	if pp := s.cancelPendingPrompt(sid); pp != nil {
		s.finalizeCanceledPendingPrompt(ctx, sid, pp)
		return true
	}
	runnerID := ""
	if sess, err := s.store.GetSession(ctx, sid); err == nil && sess != nil {
		runnerID = sess.RunnerID
	}
	abortEnv, _ := protocol.NewEnvelope(protocol.TypeSessionAbort, map[string]string{"session_id": sid})
	abortEnv.SessionID = sid
	abortEnv.RunnerID = runnerID
	return s.abortSession(ctx, sid, runnerID, &abortEnv)
}

// ResolveApprovalHeadless delivers a tool approval resolution from an in-process controller (e.g. IM channel).
func (s *Server) ResolveApprovalHeadless(ctx context.Context, sessionID string, payload protocol.ApprovalResolvePayload) error {
	env, err := protocol.NewEnvelope(protocol.TypeApprovalResolve, payload)
	if err != nil {
		return err
	}
	env.SessionID = strings.TrimSpace(sessionID)
	return s.forwardControlHeadless(ctx, env)
}

// ResolveUIPromptHeadless delivers a UI prompt / AskUserQuestion resolution from an in-process controller.
func (s *Server) ResolveUIPromptHeadless(ctx context.Context, sessionID string, payload protocol.UIResolvePayload) error {
	env, err := protocol.NewEnvelope(protocol.TypeUIResolve, payload)
	if err != nil {
		return err
	}
	env.SessionID = strings.TrimSpace(sessionID)
	return s.forwardControlHeadless(ctx, env)
}

func (s *Server) forwardControlHeadless(ctx context.Context, env protocol.Envelope) error {
	runnerID := env.RunnerID
	if env.Type == protocol.TypeApprovalResolve {
		var p protocol.ApprovalResolvePayload
		if json.Unmarshal(env.Payload, &p) == nil {
			if p.ApprovalID != "" {
				s.mu.Lock()
				route, ok := s.approvalRoutes[p.ApprovalID]
				if ok {
					delete(s.approvalRoutes, p.ApprovalID)
				}
				s.mu.Unlock()
				if ok {
					runnerID = route.TargetRunnerID
					env.RunnerID = route.TargetRunnerID
					if route.ChildSessionID != "" {
						env.SessionID = route.ChildSessionID
					}
				}
			}
			if p.TargetRunnerID != "" {
				runnerID = p.TargetRunnerID
				env.RunnerID = p.TargetRunnerID
			}
			if p.ChildSessionID != "" {
				env.SessionID = p.ChildSessionID
			}
		}
	} else if env.Type == protocol.TypeUIResolve {
		var p protocol.UIResolvePayload
		if json.Unmarshal(env.Payload, &p) == nil {
			if p.RequestID != "" {
				s.mu.Lock()
				route, ok := s.uiPromptRoutes[p.RequestID]
				if ok {
					delete(s.uiPromptRoutes, p.RequestID)
				}
				s.mu.Unlock()
				if ok {
					runnerID = route.TargetRunnerID
					env.RunnerID = route.TargetRunnerID
					if route.ChildSessionID != "" {
						env.SessionID = route.ChildSessionID
					}
				}
			}
			if p.TargetRunnerID != "" {
				runnerID = p.TargetRunnerID
				env.RunnerID = p.TargetRunnerID
			}
			if p.ChildSessionID != "" {
				env.SessionID = p.ChildSessionID
			}
		}
	}

	if env.SessionID != "" {
		if sess, err := s.store.GetSession(ctx, env.SessionID); err == nil && sess != nil && sess.RunnerID != "" {
			runnerID = sess.RunnerID
		}
	}
	s.mu.RLock()
	rc := s.runners[runnerID]
	s.mu.RUnlock()
	if rc == nil {
		return fmt.Errorf("runner %q is offline", runnerID)
	}
	if err := rc.waitReady(ctx); err != nil {
		return fmt.Errorf("runner connection not ready: %w", err)
	}
	return rc.sendJSON(ctx, env)
}

// IsRunnerOnline reports whether runnerID currently holds an active WebSocket connection.
func (s *Server) IsRunnerOnline(runnerID string) bool {
	return s.isRunnerOnline(runnerID)
}

// TranscribeAudioBytes transcribes an audio clip using the user's configured Speech-to-Text endpoint.
func (s *Server) TranscribeAudioBytes(ctx context.Context, filename string, data []byte) (string, error) {
	prefs, err := s.store.GetUserPreferences(ctx)
	if err != nil {
		return "", fmt.Errorf("load preferences: %w", err)
	}
	baseURL := strings.TrimRight(strings.TrimSpace(prefs.STTBaseURL), "/")
	if baseURL == "" {
		return "", errors.New("speech-to-text API base URL is not configured")
	}
	apiKey := strings.TrimSpace(prefs.STTAPIKey)
	model := strings.TrimSpace(prefs.STTModel)
	if model == "" {
		model = "gpt-4o-mini-transcribe"
	}
	language := strings.TrimSpace(prefs.STTLanguage)
	if strings.TrimSpace(filename) == "" {
		filename = "voice.ogg"
	}
	filename = filepath.Base(filename)

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return "", err
	}
	if _, err := fw.Write(data); err != nil {
		return "", err
	}
	if err := mw.WriteField("model", model); err != nil {
		return "", err
	}
	if language != "" && language != "auto" {
		if err := mw.WriteField("language", language); err != nil {
			return "", err
		}
	}
	if err := mw.Close(); err != nil {
		return "", err
	}

	endpoint := baseURL + "/audio/transcriptions"
	if strings.HasSuffix(baseURL, "/audio/transcriptions") {
		endpoint = baseURL
	}
	upReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return "", err
	}
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	if apiKey != "" {
		upReq.Header.Set("Authorization", "Bearer "+apiKey)
	}
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(upReq)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(respBytes))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return "", fmt.Errorf("STT provider error (%d): %s", resp.StatusCode, msg)
	}
	var parsed struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return strings.TrimSpace(string(respBytes)), nil
	}
	return strings.TrimSpace(parsed.Text), nil
}
