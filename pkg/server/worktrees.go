package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/harness/worktree"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

func buildWorktreeConfigSync(prefs store.UserPreferences) *protocol.WorktreeConfigSync {
	baseRefMode := prefs.WorktreeDefaultBaseRefMode
	if baseRefMode != "local_head" && baseRefMode != "remote_head" {
		baseRefMode = "remote_head"
	}
	branchMode := prefs.WorktreeDefaultBranchMode
	if branchMode != "branch" && branchMode != "detached" {
		branchMode = "branch"
	}
	prefix := strings.TrimSpace(prefs.WorktreeBranchPrefix)
	if prefix == "" {
		prefix = "nex/"
	}
	setupTimeout := prefs.WorktreeSetupTimeoutSec
	if setupTimeout <= 0 {
		setupTimeout = 180
	}
	gcMax := prefs.WorktreeGCMaxCountPerRunner
	if gcMax <= 0 {
		gcMax = 25
	}
	gcIdle := prefs.WorktreeGCIdleHours
	if gcIdle <= 0 {
		gcIdle = 168
	}
	gcInterval := prefs.WorktreeGCIntervalHours
	if gcInterval <= 0 {
		gcInterval = 6
	}
	return &protocol.WorktreeConfigSync{
		Enabled:                prefs.WorktreeEnabled,
		BaseDir:                strings.TrimSpace(prefs.WorktreeBaseDir),
		DefaultBaseRefMode:     baseRefMode,
		DefaultBranchMode:      branchMode,
		BranchPrefix:           prefix,
		CopyIgnoredFiles:       prefs.WorktreeCopyIgnoredFiles,
		GlobalIncludePatterns:  append([]string(nil), prefs.WorktreeGlobalIncludes...),
		RunSetupHooks:          prefs.WorktreeRunSetupHooks,
		SetupTimeoutSec:        setupTimeout,
		AutoCleanupCleanOnExit: prefs.WorktreeAutoCleanupOnExit,
		AutoGCEnabled:          prefs.WorktreeAutoGCEnabled,
		GCMaxCountPerRunner:    gcMax,
		GCIdleHours:            gcIdle,
		GCIntervalHours:        gcInterval,
	}
}

func normalizeWorktreePreferences(prefs *store.UserPreferences) {
	prefs.WorktreeBaseDir = strings.TrimSpace(prefs.WorktreeBaseDir)
	switch strings.ToLower(strings.TrimSpace(prefs.WorktreeDefaultBaseRefMode)) {
	case "local_head":
		prefs.WorktreeDefaultBaseRefMode = "local_head"
	default:
		prefs.WorktreeDefaultBaseRefMode = "remote_head"
	}
	switch strings.ToLower(strings.TrimSpace(prefs.WorktreeDefaultBranchMode)) {
	case "detached":
		prefs.WorktreeDefaultBranchMode = "detached"
	default:
		prefs.WorktreeDefaultBranchMode = "branch"
	}
	prefs.WorktreeBranchPrefix = strings.TrimSpace(prefs.WorktreeBranchPrefix)
	if prefs.WorktreeBranchPrefix == "" {
		prefs.WorktreeBranchPrefix = "nex/"
	}
	if prefs.WorktreeSetupTimeoutSec <= 0 {
		prefs.WorktreeSetupTimeoutSec = 180
	} else if prefs.WorktreeSetupTimeoutSec < 10 {
		prefs.WorktreeSetupTimeoutSec = 10
	} else if prefs.WorktreeSetupTimeoutSec > 1800 {
		prefs.WorktreeSetupTimeoutSec = 1800
	}
	if prefs.WorktreeGCMaxCountPerRunner <= 0 {
		prefs.WorktreeGCMaxCountPerRunner = 25
	} else if prefs.WorktreeGCMaxCountPerRunner > 500 {
		prefs.WorktreeGCMaxCountPerRunner = 500
	}
	if prefs.WorktreeGCIdleHours <= 0 {
		prefs.WorktreeGCIdleHours = 168
	} else if prefs.WorktreeGCIdleHours > 8760 {
		prefs.WorktreeGCIdleHours = 8760
	}
	if prefs.WorktreeGCIntervalHours <= 0 {
		prefs.WorktreeGCIntervalHours = 6
	} else if prefs.WorktreeGCIntervalHours > 168 {
		prefs.WorktreeGCIntervalHours = 168
	}
}

func (s *Server) callWorktreeRPC(ctx context.Context, runnerID string, req worktree.Request, timeout time.Duration) (json.RawMessage, error) {
	if strings.TrimSpace(runnerID) == "" {
		return nil, errors.New("runner_id is required")
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	env, err := protocol.NewEnvelope(protocol.TypeWorktreeReq, req)
	if err != nil {
		return nil, err
	}
	env.RunnerID = runnerID
	resp, err := s.callRunnerRPC(ctx, runnerID, env, timeout)
	if err != nil {
		return nil, err
	}
	if resp.Type == protocol.TypeError {
		var errPayload struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(resp.Payload, &errPayload) == nil && errPayload.Error != "" {
			return nil, errors.New(errPayload.Error)
		}
		return nil, errors.New("worktree RPC returned error")
	}
	return resp.Payload, nil
}

func (s *Server) broadcastWorktreeEvent(ctx context.Context, ev protocol.WorktreeEventPayload) {
	env, err := protocol.NewEnvelope(protocol.TypeWorktreeEvent, ev)
	if err != nil {
		return
	}
	env.RunnerID = ev.RunnerID
	s.broadcastToAllClients(ctx, env)
}

func (s *Server) broadcastSessionUpdated(ctx context.Context, sess store.SessionRecord) {
	env, err := protocol.NewEnvelope(protocol.TypeSessionUpdated, protocol.SessionUpdatedPayload{
		SessionID:     sess.ID,
		RunnerID:      sess.RunnerID,
		WorkspacePath: sess.WorkspacePath,
		WorktreeID:    sess.WorktreeID,
		ProjectPath:   sess.ProjectPath,
	})
	if err != nil {
		return
	}
	env.SessionID = sess.ID
	env.RunnerID = sess.RunnerID
	s.broadcastToAllClients(ctx, env)
}

func (s *Server) finalizeWorktreeRemoved(ctx context.Context, wtID, runnerID, fallbackRepoRoot string) {
	if strings.TrimSpace(wtID) == "" {
		return
	}
	repoRoot := strings.TrimSpace(fallbackRepoRoot)
	if existing, err := s.store.GetWorktree(ctx, wtID); err == nil && existing != nil {
		if repoRoot == "" {
			repoRoot = existing.RepoRootPath
		}
		if runnerID == "" {
			runnerID = existing.RunnerID
		}
		_ = s.store.MarkWorktreeStatus(ctx, wtID, "removed")
	}
	if unbound, uErr := s.store.UnbindWorktreeSessions(ctx, wtID, repoRoot); uErr == nil {
		for _, sess := range unbound {
			s.broadcastSessionUpdated(ctx, sess)
		}
	}
	s.broadcastWorktreeEvent(ctx, protocol.WorktreeEventPayload{
		Kind:       "removed",
		WorktreeID: wtID,
		RunnerID:   runnerID,
	})
}

func (s *Server) handleWorktreeEventFromRunner(ctx context.Context, runnerID string, payload json.RawMessage) {
	var ev protocol.WorktreeEventPayload
	if err := json.Unmarshal(payload, &ev); err != nil {
		return
	}
	if ev.RunnerID == "" {
		ev.RunnerID = runnerID
	}
	switch ev.Kind {
	case "created", "updated":
		if ev.Worktree != nil {
			rec := *ev.Worktree
			if rec.RunnerID == "" {
				rec.RunnerID = runnerID
			}
			if saved, err := s.store.UpsertWorktree(ctx, rec); err == nil {
				ev.Worktree = &saved
			}
		}
		s.broadcastWorktreeEvent(ctx, ev)
	case "removed":
		fallbackRepo := ""
		if ev.Worktree != nil {
			fallbackRepo = ev.Worktree.RepoRootPath
		}
		s.finalizeWorktreeRemoved(ctx, ev.WorktreeID, ev.RunnerID, fallbackRepo)
	case "setup_log":
		// Transient streaming log chunk; final full log persisted on "updated".
		s.broadcastWorktreeEvent(ctx, ev)
	default:
		s.broadcastWorktreeEvent(ctx, ev)
	}
}

func (s *Server) handleSessionUpdatedFromRunner(ctx context.Context, runnerID string, payload json.RawMessage) {
	var p protocol.SessionUpdatedPayload
	if err := json.Unmarshal(payload, &p); err != nil || p.SessionID == "" {
		return
	}
	if p.RunnerID == "" {
		p.RunnerID = runnerID
	}
	updated, err := s.store.BindSessionWorktree(ctx, p.SessionID, p.WorktreeID, p.WorkspacePath, p.ProjectPath)
	if err == nil && updated != nil {
		if p.WorktreeID != "" {
			s.store.TouchWorktreeUsed(ctx, p.WorktreeID)
		}
		s.broadcastSessionUpdated(ctx, *updated)
	}
}

// GET/PUT /api/v1/settings/worktrees
func (s *Server) handleWorktreeSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		prefs, err := s.store.GetUserPreferences(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, buildWorktreeConfigSync(prefs))
	case http.MethodPut, http.MethodPost:
		prefs, err := s.store.GetUserPreferences(r.Context())
		if err != nil {
			prefs = store.DefaultUserPreferences()
		}
		var cfg protocol.WorktreeConfigSync
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		prefs.WorktreeEnabled = cfg.Enabled
		prefs.WorktreeBaseDir = cfg.BaseDir
		prefs.WorktreeDefaultBaseRefMode = cfg.DefaultBaseRefMode
		prefs.WorktreeDefaultBranchMode = cfg.DefaultBranchMode
		prefs.WorktreeBranchPrefix = cfg.BranchPrefix
		prefs.WorktreeCopyIgnoredFiles = cfg.CopyIgnoredFiles
		prefs.WorktreeGlobalIncludes = append([]string(nil), cfg.GlobalIncludePatterns...)
		prefs.WorktreeRunSetupHooks = cfg.RunSetupHooks
		prefs.WorktreeSetupTimeoutSec = cfg.SetupTimeoutSec
		prefs.WorktreeAutoCleanupOnExit = cfg.AutoCleanupCleanOnExit
		prefs.WorktreeAutoGCEnabled = cfg.AutoGCEnabled
		prefs.WorktreeGCMaxCountPerRunner = cfg.GCMaxCountPerRunner
		prefs.WorktreeGCIdleHours = cfg.GCIdleHours
		prefs.WorktreeGCIntervalHours = cfg.GCIntervalHours
		normalizeWorktreePreferences(&prefs)
		if err := s.store.SaveUserPreferences(r.Context(), prefs); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		go s.BroadcastConfigSync(context.Background())
		writeJSON(w, http.StatusOK, buildWorktreeConfigSync(prefs))
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// GET /api/v1/worktrees/refs?runner_id=...&repo_path=...
func (s *Server) handleWorktreeRefs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	runnerID := strings.TrimSpace(r.URL.Query().Get("runner_id"))
	repoPath := strings.TrimSpace(r.URL.Query().Get("repo_path"))
	if runnerID == "" {
		writeErr(w, http.StatusBadRequest, errors.New("runner_id is required"))
		return
	}
	raw, err := s.callWorktreeRPC(r.Context(), runnerID, worktree.Request{
		Action:   "refs",
		RepoPath: repoPath,
	}, 15*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

// GET /api/v1/worktrees | POST /api/v1/worktrees
func (s *Server) handleWorktrees(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		runnerID := strings.TrimSpace(r.URL.Query().Get("runner_id"))
		projectKey := strings.TrimSpace(r.URL.Query().Get("project_key"))
		repoRoot := strings.TrimSpace(r.URL.Query().Get("repo_root_path"))
		includeRemoved := r.URL.Query().Get("include_removed") == "1" || r.URL.Query().Get("include_removed") == "true"
		reconcile := r.URL.Query().Get("reconcile") == "1" || r.URL.Query().Get("reconcile") == "true"
		includeExternal := r.URL.Query().Get("include_external") == "1" || r.URL.Query().Get("include_external") == "true"

		stored, err := s.store.ListWorktrees(r.Context(), store.WorktreeFilter{
			RunnerID:       runnerID,
			ProjectKey:     projectKey,
			RepoRootPath:   repoRoot,
			IncludeRemoved: includeRemoved,
		})
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}

		if reconcile && runnerID != "" {
			raw, rpcErr := s.callWorktreeRPC(r.Context(), runnerID, worktree.Request{
				Action:          "list",
				RepoPath:        repoRoot,
				IncludeExternal: includeExternal,
				KnownWorktrees:  stored,
			}, 20*time.Second)
			if rpcErr == nil {
				var live []store.WorktreeRecord
				if json.Unmarshal(raw, &live) == nil {
					for i := range live {
						if live[i].RunnerID == "" {
							live[i].RunnerID = runnerID
						}
						if live[i].Origin == "external" {
							continue
						}
						if live[i].Status == "removed" {
							s.finalizeWorktreeRemoved(r.Context(), live[i].ID, live[i].RunnerID, live[i].RepoRootPath)
							continue
						}
						_, _ = s.store.UpsertWorktree(r.Context(), live[i])
					}
					// Reload from store to include accurate session_count, and append external entries.
					reloaded, _ := s.store.ListWorktrees(r.Context(), store.WorktreeFilter{
						RunnerID:       runnerID,
						ProjectKey:     projectKey,
						RepoRootPath:   repoRoot,
						IncludeRemoved: includeRemoved,
					})
					if includeExternal {
						for _, item := range live {
							if item.Origin == "external" {
								reloaded = append(reloaded, item)
							}
						}
					}
					writeJSON(w, http.StatusOK, reloaded)
					return
				}
			}
		}

		writeJSON(w, http.StatusOK, stored)

	case http.MethodPost:
		var body struct {
			RunnerID           string `json:"runner_id"`
			RepoPath           string `json:"repo_path"`
			Name               string `json:"name,omitempty"`
			BaseRef            string `json:"base_ref,omitempty"`
			BaseRefMode        string `json:"base_ref_mode,omitempty"`
			BranchMode         string `json:"branch_mode,omitempty"`
			CheckoutBranch     string `json:"checkout_branch,omitempty"`
			CarryDirty         bool   `json:"carry_dirty,omitempty"`
			Origin             string `json:"origin,omitempty"`
			CreatedBySessionID string `json:"created_by_session_id,omitempty"`
			AttachSessionID    string `json:"attach_session_id,omitempty"`
			WaitForSetup       bool   `json:"wait_for_setup,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if strings.TrimSpace(body.RunnerID) == "" {
			writeErr(w, http.StatusBadRequest, errors.New("runner_id is required"))
			return
		}
		if attachID := strings.TrimSpace(body.AttachSessionID); attachID != "" {
			if attachSess, sErr := s.store.GetSession(r.Context(), attachID); sErr == nil && attachSess != nil && strings.HasPrefix(attachSess.ProviderID, "acp:") {
				writeErr(w, http.StatusBadRequest, errors.New("ACP sessions cannot be attached to a worktree after creation; start a new session in the worktree instead"))
				return
			}
		}
		raw, err := s.callWorktreeRPC(r.Context(), body.RunnerID, worktree.Request{
			Action:             "create",
			RepoPath:           body.RepoPath,
			Name:               body.Name,
			BaseRef:            body.BaseRef,
			BaseRefMode:        body.BaseRefMode,
			BranchMode:         body.BranchMode,
			CheckoutBranch:     body.CheckoutBranch,
			CarryDirty:         body.CarryDirty,
			Origin:             body.Origin,
			CreatedBySessionID: body.CreatedBySessionID,
			WaitForSetup:       body.WaitForSetup,
		}, 90*time.Second)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		var created store.WorktreeRecord
		if err := json.Unmarshal(raw, &created); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if created.RunnerID == "" {
			created.RunnerID = body.RunnerID
		}
		saved, err := s.store.UpsertWorktree(r.Context(), created)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if strings.TrimSpace(body.AttachSessionID) != "" {
			if updatedSess, bErr := s.store.BindSessionWorktree(r.Context(), body.AttachSessionID, saved.ID, saved.WorktreePath, saved.RepoRootPath); bErr == nil && updatedSess != nil {
				s.broadcastSessionUpdated(r.Context(), *updatedSess)
			}
		}
		s.broadcastWorktreeEvent(r.Context(), protocol.WorktreeEventPayload{
			Kind:       "created",
			WorktreeID: saved.ID,
			RunnerID:   saved.RunnerID,
			Worktree:   &saved,
		})
		writeJSON(w, http.StatusCreated, saved)

	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// POST /api/v1/worktrees/prune
func (s *Server) handleWorktreesPrune(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		RunnerID string `json:"runner_id"`
		RepoPath string `json:"repo_path,omitempty"`
		Scope    string `json:"scope,omitempty"` // "orphaned" | "merged" | "clean_stale"
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(body.RunnerID) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("runner_id is required"))
		return
	}
	known, _ := s.store.ListWorktrees(r.Context(), store.WorktreeFilter{
		RunnerID:     body.RunnerID,
		RepoRootPath: body.RepoPath,
	})
	raw, err := s.callWorktreeRPC(r.Context(), body.RunnerID, worktree.Request{
		Action:         "prune",
		RepoPath:       body.RepoPath,
		Scope:          body.Scope,
		KnownWorktrees: known,
	}, 60*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	var res worktree.PruneResult
	if json.Unmarshal(raw, &res) == nil {
		for _, id := range res.RemovedIDs {
			if existing, gErr := s.store.GetWorktree(r.Context(), id); gErr == nil && existing != nil {
				_ = s.store.MarkWorktreeStatus(r.Context(), id, "removed")
				if unbound, uErr := s.store.UnbindWorktreeSessions(r.Context(), id, existing.RepoRootPath); uErr == nil {
					for _, sess := range unbound {
						s.broadcastSessionUpdated(r.Context(), sess)
					}
				}
			}
			s.broadcastWorktreeEvent(r.Context(), protocol.WorktreeEventPayload{
				Kind:       "removed",
				WorktreeID: id,
				RunnerID:   body.RunnerID,
			})
		}
	}
	writeJSON(w, http.StatusOK, res)
}

// /api/v1/worktrees/:id[/:action]
func (s *Server) handleWorktreeSubroutes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/worktrees/")
	wtID, action, _ := strings.Cut(rest, "/")
	if wtID == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	wt, err := s.store.GetWorktree(r.Context(), wtID)
	if err != nil {
		if store.IsWorktreeNotFound(err) {
			writeErr(w, http.StatusNotFound, fmt.Errorf("worktree %s not found", wtID))
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}

	switch action {
	case "":
		switch r.Method {
		case http.MethodGet:
			if r.URL.Query().Get("refresh") == "1" {
				if raw, rpcErr := s.callWorktreeRPC(r.Context(), wt.RunnerID, worktree.Request{
					Action:       "status",
					WorktreeID:   wt.ID,
					WorktreePath: wt.WorktreePath,
					RepoPath:     wt.RepoRootPath,
					BaseRef:      wt.BaseRef,
					BaseCommit:   wt.BaseCommit,
				}, 15*time.Second); rpcErr == nil {
					var updated store.WorktreeRecord
					if json.Unmarshal(raw, &updated) == nil {
						if updated.Status == "removed" {
							s.finalizeWorktreeRemoved(r.Context(), wt.ID, wt.RunnerID, wt.RepoRootPath)
							wt.Status = "removed"
							wt.ChangedFiles = 0
							wt.Additions = 0
							wt.Deletions = 0
							wt.AheadCount = 0
							wt.BehindCount = 0
						} else if saved, sErr := s.store.UpsertWorktree(r.Context(), updated); sErr == nil {
							wt = &saved
						}
					}
				}
			}
			writeJSON(w, http.StatusOK, wt)

		case http.MethodPatch, http.MethodPut:
			var patch struct {
				Name       *string `json:"name"`
				KeepPolicy *string `json:"keep_policy"`
			}
			if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			updated, err := s.store.UpdateWorktreeMeta(r.Context(), wtID, patch.Name, patch.KeepPolicy)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			s.broadcastWorktreeEvent(r.Context(), protocol.WorktreeEventPayload{
				Kind:       "updated",
				WorktreeID: updated.ID,
				RunnerID:   updated.RunnerID,
				Worktree:   updated,
			})
			writeJSON(w, http.StatusOK, updated)

		case http.MethodDelete:
			force := r.URL.Query().Get("force") == "1" || r.URL.Query().Get("force") == "true"
			deleteBranch := r.URL.Query().Get("delete_branch") != "0" && r.URL.Query().Get("delete_branch") != "false"
			_, rpcErr := s.callWorktreeRPC(r.Context(), wt.RunnerID, worktree.Request{
				Action:       "remove",
				WorktreeID:   wt.ID,
				WorktreePath: wt.WorktreePath,
				RepoPath:     wt.RepoRootPath,
				BranchName:   wt.BranchName,
				DeleteBranch: deleteBranch,
				Force:        force,
			}, 45*time.Second)
			if rpcErr != nil {
				// Return 409 Conflict for dirty/unmerged safety rejection so UI can offer Force Delete.
				if strings.Contains(rpcErr.Error(), "pass force=true") {
					writeErr(w, http.StatusConflict, rpcErr)
					return
				}
				if !force {
					writeErr(w, http.StatusBadGateway, rpcErr)
					return
				}
			}
			_ = s.store.MarkWorktreeStatus(r.Context(), wt.ID, "removed")
			if unbound, uErr := s.store.UnbindWorktreeSessions(r.Context(), wt.ID, wt.RepoRootPath); uErr == nil {
				for _, sess := range unbound {
					s.broadcastSessionUpdated(r.Context(), sess)
				}
			}
			s.broadcastWorktreeEvent(r.Context(), protocol.WorktreeEventPayload{
				Kind:       "removed",
				WorktreeID: wt.ID,
				RunnerID:   wt.RunnerID,
			})
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "worktree_id": wt.ID})

		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}

	case "retry-setup":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		raw, err := s.callWorktreeRPC(r.Context(), wt.RunnerID, worktree.Request{
			Action:       "retry_setup",
			WorktreeID:   wt.ID,
			WorktreePath: wt.WorktreePath,
			RepoPath:     wt.RepoRootPath,
		}, 3*time.Minute)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		var updated store.WorktreeRecord
		if json.Unmarshal(raw, &updated) == nil {
			if saved, sErr := s.store.UpsertWorktree(r.Context(), updated); sErr == nil {
				s.broadcastWorktreeEvent(r.Context(), protocol.WorktreeEventPayload{Kind: "updated", WorktreeID: saved.ID, RunnerID: saved.RunnerID, Worktree: &saved})
				writeJSON(w, http.StatusOK, saved)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(raw)

	case "branch":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			BranchName string `json:"branch_name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		raw, err := s.callWorktreeRPC(r.Context(), wt.RunnerID, worktree.Request{
			Action:       "materialize_branch",
			WorktreeID:   wt.ID,
			WorktreePath: wt.WorktreePath,
			RepoPath:     wt.RepoRootPath,
			BranchName:   body.BranchName,
		}, 20*time.Second)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		var updated store.WorktreeRecord
		if json.Unmarshal(raw, &updated) == nil {
			if saved, sErr := s.store.UpdateWorktreeBranch(r.Context(), wt.ID, updated.BranchMode, updated.BranchName); sErr == nil && saved != nil {
				s.broadcastWorktreeEvent(r.Context(), protocol.WorktreeEventPayload{Kind: "updated", WorktreeID: saved.ID, RunnerID: saved.RunnerID, Worktree: saved})
				writeJSON(w, http.StatusOK, saved)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(raw)

	case "diff":
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		mode := strings.TrimSpace(r.URL.Query().Get("mode"))
		relPath := strings.TrimSpace(r.URL.Query().Get("rel_path"))
		raw, err := s.callWorktreeRPC(r.Context(), wt.RunnerID, worktree.Request{
			Action:       "diff_base",
			WorktreeID:   wt.ID,
			WorktreePath: wt.WorktreePath,
			RepoPath:     wt.RepoRootPath,
			BaseRef:      wt.BaseRef,
			BaseCommit:   wt.BaseCommit,
			Mode:         mode,
			RelPath:      relPath,
		}, 30*time.Second)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(raw)

	case "apply":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Scope       string `json:"scope,omitempty"`
			RemoveAfter bool   `json:"remove_after,omitempty"`
			Force       bool   `json:"force,omitempty"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		raw, err := s.callWorktreeRPC(r.Context(), wt.RunnerID, worktree.Request{
			Action:       "apply",
			WorktreeID:   wt.ID,
			WorktreePath: wt.WorktreePath,
			RepoPath:     wt.RepoRootPath,
			BaseRef:      wt.BaseRef,
			BaseCommit:   wt.BaseCommit,
			Scope:        body.Scope,
			RemoveAfter:  body.RemoveAfter,
			Force:        body.Force,
		}, 45*time.Second)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		var res worktree.ApplyResult
		if json.Unmarshal(raw, &res) == nil && res.OK && res.Removed {
			_ = s.store.MarkWorktreeStatus(r.Context(), wt.ID, "removed")
			if unbound, uErr := s.store.UnbindWorktreeSessions(r.Context(), wt.ID, wt.RepoRootPath); uErr == nil {
				for _, sess := range unbound {
					s.broadcastSessionUpdated(r.Context(), sess)
				}
			}
			s.broadcastWorktreeEvent(r.Context(), protocol.WorktreeEventPayload{Kind: "removed", WorktreeID: wt.ID, RunnerID: wt.RunnerID})
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(raw)

	case "sync-base":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Strategy string `json:"strategy,omitempty"`
			BaseRef  string `json:"base_ref,omitempty"`
			Fetch    bool   `json:"fetch,omitempty"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		raw, err := s.callWorktreeRPC(r.Context(), wt.RunnerID, worktree.Request{
			Action:       "sync_base",
			WorktreeID:   wt.ID,
			WorktreePath: wt.WorktreePath,
			RepoPath:     wt.RepoRootPath,
			BaseRef:      firstNonEmpty(body.BaseRef, wt.BaseRef),
			Strategy:     body.Strategy,
			Fetch:        body.Fetch,
		}, 60*time.Second)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		var res worktree.SyncBaseResult
		if json.Unmarshal(raw, &res) == nil && res.Worktree != nil {
			if saved, sErr := s.store.UpsertWorktree(r.Context(), *res.Worktree); sErr == nil {
				res.Worktree = &saved
				s.broadcastWorktreeEvent(r.Context(), protocol.WorktreeEventPayload{Kind: "updated", WorktreeID: saved.ID, RunnerID: saved.RunnerID, Worktree: &saved})
			}
			writeJSON(w, http.StatusOK, res)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(raw)

	case "merge":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			TargetBranch  string `json:"target_branch,omitempty"`
			Strategy      string `json:"strategy,omitempty"`
			CommitMessage string `json:"commit_message,omitempty"`
			AutoCommit    bool   `json:"auto_commit,omitempty"`
			RemoveAfter   bool   `json:"remove_after,omitempty"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		raw, err := s.callWorktreeRPC(r.Context(), wt.RunnerID, worktree.Request{
			Action:        "merge",
			WorktreeID:    wt.ID,
			WorktreePath:  wt.WorktreePath,
			RepoPath:      wt.RepoRootPath,
			BaseRef:       wt.BaseRef,
			TargetBranch:  body.TargetBranch,
			Strategy:      body.Strategy,
			CommitMessage: body.CommitMessage,
			AutoCommit:    body.AutoCommit,
			RemoveAfter:   body.RemoveAfter,
		}, 60*time.Second)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		var res worktree.MergeResult
		if json.Unmarshal(raw, &res) == nil {
			if res.OK {
				if res.Removed {
					_ = s.store.MarkWorktreeStatus(r.Context(), wt.ID, "removed")
					if unbound, uErr := s.store.UnbindWorktreeSessions(r.Context(), wt.ID, wt.RepoRootPath); uErr == nil {
						for _, sess := range unbound {
							s.broadcastSessionUpdated(r.Context(), sess)
						}
					}
					s.broadcastWorktreeEvent(r.Context(), protocol.WorktreeEventPayload{Kind: "removed", WorktreeID: wt.ID, RunnerID: wt.RunnerID})
				} else if res.Worktree != nil {
					if saved, sErr := s.store.UpsertWorktree(r.Context(), *res.Worktree); sErr == nil {
						res.Worktree = &saved
						s.broadcastWorktreeEvent(r.Context(), protocol.WorktreeEventPayload{Kind: "updated", WorktreeID: saved.ID, RunnerID: saved.RunnerID, Worktree: &saved})
					}
				}
			}
			writeJSON(w, http.StatusOK, res)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(raw)

	case "push":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Remote         string `json:"remote,omitempty"`
			BranchName     string `json:"branch_name,omitempty"`
			SetUpstream    bool   `json:"set_upstream,omitempty"`
			ForceWithLease bool   `json:"force_with_lease,omitempty"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		raw, err := s.callWorktreeRPC(r.Context(), wt.RunnerID, worktree.Request{
			Action:         "push",
			WorktreeID:     wt.ID,
			WorktreePath:   wt.WorktreePath,
			RepoPath:       wt.RepoRootPath,
			BaseRef:        wt.BaseRef,
			Remote:         body.Remote,
			BranchName:     body.BranchName,
			SetUpstream:    body.SetUpstream,
			ForceWithLease: body.ForceWithLease,
		}, 60*time.Second)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		var res worktree.PushResult
		if json.Unmarshal(raw, &res) == nil && res.Worktree != nil {
			if saved, sErr := s.store.UpsertWorktree(r.Context(), *res.Worktree); sErr == nil {
				res.Worktree = &saved
				s.broadcastWorktreeEvent(r.Context(), protocol.WorktreeEventPayload{Kind: "updated", WorktreeID: saved.ID, RunnerID: saved.RunnerID, Worktree: &saved})
			}
			writeJSON(w, http.StatusOK, res)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(raw)

	case "pr":
		switch r.Method {
		case http.MethodGet:
			raw, err := s.callWorktreeRPC(r.Context(), wt.RunnerID, worktree.Request{
				Action:       "pr_status",
				WorktreeID:   wt.ID,
				WorktreePath: wt.WorktreePath,
				RepoPath:     wt.RepoRootPath,
				BranchName:   wt.BranchName,
			}, 30*time.Second)
			if err != nil {
				writeErr(w, http.StatusBadGateway, err)
				return
			}
			var res worktree.PRResult
			if json.Unmarshal(raw, &res) == nil && res.Worktree != nil {
				if saved, sErr := s.store.UpdateWorktreePR(r.Context(), wt.ID, res.PRURL, res.PRNumber, res.PRState, res.CIStatus, res.Worktree.Status); sErr == nil && saved != nil {
					res.Worktree = saved
					s.broadcastWorktreeEvent(r.Context(), protocol.WorktreeEventPayload{Kind: "updated", WorktreeID: saved.ID, RunnerID: saved.RunnerID, Worktree: saved})
				}
				writeJSON(w, http.StatusOK, res)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write(raw)

		case http.MethodPost:
			var body struct {
				Title      string `json:"title,omitempty"`
				Body       string `json:"body,omitempty"`
				BaseBranch string `json:"base_branch,omitempty"`
				Draft      bool   `json:"draft,omitempty"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			raw, err := s.callWorktreeRPC(r.Context(), wt.RunnerID, worktree.Request{
				Action:       "create_pr",
				WorktreeID:   wt.ID,
				WorktreePath: wt.WorktreePath,
				RepoPath:     wt.RepoRootPath,
				BaseRef:      firstNonEmpty(body.BaseBranch, wt.BaseRef),
				Title:        body.Title,
				Body:         body.Body,
				Draft:        body.Draft,
			}, 90*time.Second)
			if err != nil {
				writeErr(w, http.StatusBadGateway, err)
				return
			}
			var res worktree.PRResult
			if json.Unmarshal(raw, &res) == nil && res.Worktree != nil {
				if saved, sErr := s.store.UpdateWorktreePR(r.Context(), wt.ID, res.PRURL, res.PRNumber, res.PRState, res.CIStatus, res.Worktree.Status); sErr == nil && saved != nil {
					res.Worktree = saved
					s.broadcastWorktreeEvent(r.Context(), protocol.WorktreeEventPayload{Kind: "updated", WorktreeID: saved.ID, RunnerID: saved.RunnerID, Worktree: saved})
				}
				writeJSON(w, http.StatusOK, res)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write(raw)

		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}

	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// POST /api/v1/sessions/:id/handoff
func (s *Server) handleSessionHandoff(w http.ResponseWriter, r *http.Request, sessID string) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	sess, err := s.store.GetSession(r.Context(), sessID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	var body struct {
		Direction        string `json:"direction"` // "to_local" | "to_worktree"
		Name             string `json:"name,omitempty"`
		BaseRef          string `json:"base_ref,omitempty"`
		BranchMode       string `json:"branch_mode,omitempty"`
		CarryDirty       bool   `json:"carry_dirty,omitempty"`
		CleanSourceDirty bool   `json:"clean_source_dirty,omitempty"`
		RemoveAfter      bool   `json:"remove_after,omitempty"`
		Force            bool   `json:"force,omitempty"`
		PreserveSession  bool   `json:"preserve_session,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	isACPSession := strings.HasPrefix(sess.ProviderID, "acp:")
	if isACPSession && !body.PreserveSession {
		writeErr(w, http.StatusBadRequest, errors.New("ACP sessions cannot switch workspace in place; start a new session in the target workspace or pass preserve_session=true"))
		return
	}
	removeAfter := body.RemoveAfter && !body.PreserveSession
	repoPath := firstNonEmpty(sess.ProjectPath, sess.WorkspacePath)
	raw, err := s.callWorktreeRPC(r.Context(), sess.RunnerID, worktree.Request{
		Action:             "handoff",
		Direction:          body.Direction,
		WorktreeID:         sess.WorktreeID,
		WorktreePath:       sess.WorkspacePath,
		RepoPath:           repoPath,
		Name:               body.Name,
		BaseRef:            body.BaseRef,
		BranchMode:         body.BranchMode,
		CarryDirty:         body.CarryDirty,
		CleanSourceDirty:   body.CleanSourceDirty,
		RemoveAfter:        removeAfter,
		Force:              body.Force,
		CreatedBySessionID: sess.ID,
	}, 60*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	var res worktree.HandoffResult
	if err := json.Unmarshal(raw, &res); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if res.OK {
		if res.Worktree != nil {
			wt := *res.Worktree
			if wt.RunnerID == "" {
				wt.RunnerID = sess.RunnerID
			}
			if saved, sErr := s.store.UpsertWorktree(r.Context(), wt); sErr == nil {
				res.Worktree = &saved
				s.broadcastWorktreeEvent(r.Context(), protocol.WorktreeEventPayload{
					Kind:       "created",
					WorktreeID: saved.ID,
					RunnerID:   saved.RunnerID,
					Worktree:   &saved,
				})
			}
		}
		if body.PreserveSession {
			res.SessionPreserved = true
		} else {
			if res.Direction == "to_local" && removeAfter && sess.WorktreeID != "" {
				_ = s.store.MarkWorktreeStatus(r.Context(), sess.WorktreeID, "removed")
				s.broadcastWorktreeEvent(r.Context(), protocol.WorktreeEventPayload{
					Kind:       "removed",
					WorktreeID: sess.WorktreeID,
					RunnerID:   sess.RunnerID,
				})
			}
			if updatedSess, bErr := s.store.BindSessionWorktree(r.Context(), sess.ID, res.WorktreeID, res.WorkspacePath, res.ProjectPath); bErr == nil && updatedSess != nil {
				s.broadcastSessionUpdated(r.Context(), *updatedSess)
			}
		}
	}
	writeJSON(w, http.StatusOK, res)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
