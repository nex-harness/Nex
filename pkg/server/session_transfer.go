package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/sessionimport"
	"github.com/nex-harness/nex/pkg/store"
)

type sessionImportPayload struct {
	Format        string               `json:"format"`
	Session       store.SessionRecord  `json:"session"`
	Events        []store.SessionEvent `json:"events"`
	RawContent    string               `json:"raw_content,omitempty"`
	Filename      string               `json:"filename,omitempty"`
	TargetRunner  string               `json:"target_runner_id,omitempty"`
	WorkspacePath string               `json:"workspace_path,omitempty"`
}

// handleSessionImport imports either an exported `.nex.json` session bundle or a raw
// Claude / Codex / Pi JSONL transcript (`raw_content`), assigning a fresh session ID
// and optionally remapping runner_id / workspace_path.
func (s *Server) handleSessionImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req sessionImportPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid session import payload: %w", err))
		return
	}

	var (
		sess           store.SessionRecord
		events         []store.SessionEvent
		detectedSource = sessionimport.SourceNex
	)
	if strings.TrimSpace(req.RawContent) != "" {
		fallbackTitle := strings.TrimSuffix(filepath.Base(strings.TrimSpace(req.Filename)), filepath.Ext(strings.TrimSpace(req.Filename)))
		if strings.HasSuffix(strings.ToLower(fallbackTitle), ".nex") {
			fallbackTitle = strings.TrimSuffix(fallbackTitle, ".nex")
		}
		conv, err := sessionimport.Parse(sessionimport.Source(req.Format), []byte(req.RawContent), fallbackTitle)
		if err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("parse imported conversation: %w", err))
			return
		}
		sess = conv.Session
		events = conv.Events
		detectedSource = conv.Source
	} else {
		sess = req.Session
		events = req.Events
	}

	imported, err := s.persistImportedSession(r.Context(), sess, events, req.TargetRunner, req.WorkspacePath)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("import session: %w", err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"source":       detectedSource,
		"session":      imported,
		"events_count": len(events),
	})
}

func (s *Server) persistImportedSession(
	ctx context.Context,
	sess store.SessionRecord,
	events []store.SessionEvent,
	targetRunner string,
	workspaceOverride string,
) (store.SessionRecord, error) {
	sess.ID = "sess_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	if tr := strings.TrimSpace(targetRunner); tr != "" {
		sess.RunnerID = tr
	} else if strings.TrimSpace(sess.RunnerID) == "" {
		sess.RunnerID = s.firstOnlineRunnerID()
	}
	if ws := strings.TrimSpace(workspaceOverride); ws != "" {
		sess.WorkspacePath = ws
	}
	if strings.TrimSpace(sess.Title) == "" {
		sess.Title = "Imported session"
	}
	sess.Status = "idle"
	now := time.Now().UnixMilli()
	if sess.LastActiveAt == 0 {
		sess.LastActiveAt = now
	}
	if sess.CreatedAt == 0 {
		sess.CreatedAt = sess.LastActiveAt
	}
	// Ensure every event carries the newly allocated session ID.
	normalizedEvents := make([]store.SessionEvent, len(events))
	for i, ev := range events {
		ev.SessionID = sess.ID
		normalizedEvents[i] = ev
	}
	if err := s.store.ImportSessionSnapshot(ctx, sess, normalizedEvents); err != nil {
		return store.SessionRecord{}, err
	}
	// Best-effort sync to online Runner so continuing the imported session immediately has full context.
	if sess.RunnerID != "" && s.isRunnerOnline(sess.RunnerID) {
		_ = s.syncSessionHistoryToRunner(ctx, sess.RunnerID, sess.ID)
	}
	return sess, nil
}

// handleExternalSessionsDiscover scans the selected Runner (or local host fallback)
// for existing Claude Code, Codex, and Pi session transcripts.
func (s *Server) handleExternalSessionsDiscover(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	runnerID := strings.TrimSpace(r.URL.Query().Get("runner_id"))
	source := strings.TrimSpace(r.URL.Query().Get("source"))
	workspacePath := strings.TrimSpace(r.URL.Query().Get("workspace_path"))
	limit := 200
	if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
		if n, err := strconv.Atoi(rawLimit); err == nil && n > 0 && n <= 1000 {
			limit = n
		}
	}

	targetRunner := runnerID
	if targetRunner == "" {
		targetRunner = s.firstOnlineRunnerID()
	}

	var discovered []sessionimport.DiscoveredSession
	usedRunner := ""
	if targetRunner != "" && s.isRunnerOnline(targetRunner) {
		if env, eErr := protocol.NewEnvelope(protocol.TypeExternalSessionsDiscover, protocol.ExternalSessionsDiscoverPayload{
			Source:        source,
			WorkspacePath: workspacePath,
			Limit:         limit,
		}); eErr == nil {
			env.RunnerID = targetRunner
			if reply, rErr := s.callRunnerRPC(r.Context(), targetRunner, env, 15*time.Second); rErr == nil && reply.Type != protocol.TypeError {
				if json.Unmarshal(reply.Payload, &discovered) == nil {
					usedRunner = targetRunner
				}
			}
		}
	}

	if usedRunner == "" && runnerID != "" {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("cannot scan on runner %q: offline or discovery failed", runnerID))
		return
	}
	if usedRunner == "" {
		discovered = sessionimport.Discover(sessionimport.DiscoverOptions{
			Source:        sessionimport.Source(source),
			WorkspacePath: workspacePath,
			Limit:         limit,
		})
	}
	if discovered == nil {
		discovered = []sessionimport.DiscoveredSession{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"sessions":  discovered,
		"runner_id": usedRunner,
	})
}

// handleExternalSessionImport reads one or more discovered external agent sessions from a Runner
// (or local host fallback), converts them to Nex sessions, and persists them into the Server store.
func (s *Server) handleExternalSessionImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		RunnerID      string `json:"runner_id"`
		TargetRunner  string `json:"target_runner_id"`
		WorkspacePath string `json:"workspace_path"`
		Items         []struct {
			Source   string `json:"source"`
			FilePath string `json:"file_path"`
		} `json:"items"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid request: %w", err))
		return
	}
	if len(req.Items) == 0 {
		writeErr(w, http.StatusBadRequest, errors.New("at least one external session item is required"))
		return
	}
	if len(req.Items) > 50 {
		writeErr(w, http.StatusBadRequest, errors.New("cannot import more than 50 sessions in one batch"))
		return
	}

	sourceRunner := strings.TrimSpace(req.RunnerID)
	if sourceRunner == "" {
		sourceRunner = s.firstOnlineRunnerID()
	} else if !s.isRunnerOnline(sourceRunner) {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("runner %q is offline", sourceRunner))
		return
	}
	targetRunner := strings.TrimSpace(req.TargetRunner)
	if targetRunner == "" {
		targetRunner = sourceRunner
	} else if !s.isRunnerOnline(targetRunner) {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("runner %q is offline", targetRunner))
		return
	}

	type importErrItem struct {
		FilePath string `json:"file_path"`
		Error    string `json:"error"`
	}

	importedSessions := make([]store.SessionRecord, 0, len(req.Items))
	var importErrors []importErrItem

	for _, item := range req.Items {
		conv, err := s.readExternalSession(r.Context(), sourceRunner, item.Source, item.FilePath)
		if err != nil {
			importErrors = append(importErrors, importErrItem{
				FilePath: item.FilePath,
				Error:    err.Error(),
			})
			continue
		}
		sess, err := s.persistImportedSession(r.Context(), conv.Session, conv.Events, targetRunner, req.WorkspacePath)
		if err != nil {
			importErrors = append(importErrors, importErrItem{
				FilePath: item.FilePath,
				Error:    err.Error(),
			})
			continue
		}
		importedSessions = append(importedSessions, sess)
	}

	if len(importedSessions) == 0 && len(importErrors) > 0 {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("failed to import sessions: %s", importErrors[0].Error))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"imported_count": len(importedSessions),
		"failed_count":   len(importErrors),
		"sessions":       importedSessions,
		"errors":         importErrors,
	})
}

func (s *Server) readExternalSession(ctx context.Context, runnerID, source, filePath string) (*sessionimport.ConvertedSession, error) {
	if runnerID != "" {
		if !s.isRunnerOnline(runnerID) {
			return nil, fmt.Errorf("runner %q is offline", runnerID)
		}
		env, err := protocol.NewEnvelope(protocol.TypeExternalSessionRead, protocol.ExternalSessionReadPayload{
			Source:   source,
			FilePath: filePath,
		})
		if err != nil {
			return nil, err
		}
		env.RunnerID = runnerID
		reply, err := s.callRunnerRPC(ctx, runnerID, env, 20*time.Second)
		if err != nil {
			return nil, err
		}
		if reply.Type == protocol.TypeError {
			var errPayload struct {
				Error string `json:"error"`
			}
			_ = json.Unmarshal(reply.Payload, &errPayload)
			if strings.TrimSpace(errPayload.Error) != "" {
				return nil, errors.New(errPayload.Error)
			}
			return nil, errors.New("runner failed to read external session")
		}
		var conv sessionimport.ConvertedSession
		if err := json.Unmarshal(reply.Payload, &conv); err != nil {
			return nil, fmt.Errorf("decode runner external session: %w", err)
		}
		return &conv, nil
	}
	return sessionimport.ReadExternalSession("", sessionimport.Source(source), filePath)
}
