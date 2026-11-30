package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/store"
)

type sessionImportPayload struct {
	Format        string              `json:"format"`
	Session       store.SessionRecord `json:"session"`
	Events        []store.SessionEvent `json:"events"`
	TargetRunner  string              `json:"target_runner_id,omitempty"`
	WorkspacePath string              `json:"workspace_path,omitempty"`
}

// handleSessionImport imports an exported `.nex.json` session bundle into this server,
// assigning a fresh session ID and optionally remapping runner_id / workspace_path.
func (s *Server) handleSessionImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req sessionImportPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid session import payload: %w", err))
		return
	}
	sess := req.Session
	sess.ID = "sess_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	if strings.TrimSpace(req.TargetRunner) != "" {
		sess.RunnerID = strings.TrimSpace(req.TargetRunner)
	}
	if strings.TrimSpace(req.WorkspacePath) != "" {
		sess.WorkspacePath = strings.TrimSpace(req.WorkspacePath)
	}
	if strings.TrimSpace(sess.Title) == "" {
		sess.Title = "Imported session"
	}
	sess.Status = "idle"
	sess.LastActiveAt = time.Now().UnixMilli()
	if sess.CreatedAt == 0 {
		sess.CreatedAt = sess.LastActiveAt
	}

	if err := s.store.ImportSessionSnapshot(r.Context(), sess, req.Events); err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("import session: %w", err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"session":      sess,
		"events_count": len(req.Events),
	})
}
