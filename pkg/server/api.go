package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/acp"
	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/appplugin"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/memory"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

func validSessionMode(providerID, mode string) bool {
	if strings.HasPrefix(providerID, "acp:") {
		return mode == string(agent.PermissionInteractive)
	}
	return agent.PermissionMode(mode).ClientSelectable()
}

// validACPModeToken validates an agent-defined ACP permission mode id (e.g.
// "default", "accept-edits", "auto", "plan"). The Runner additionally verifies
// the requested mode against the modes advertised by the agent and fails closed
// when it is not offered.
func validACPModeToken(mode string) bool {
	mode = strings.TrimSpace(mode)
	if len(mode) == 0 || len(mode) > 48 {
		return false
	}
	for i := 0; i < len(mode); i++ {
		c := mode[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isAlpha && !isDigit {
			return false
		}
		if !isAlpha && !isDigit && c != '-' && c != '_' && c != '.' {
			return false
		}
	}
	return true
}

// forwardSessionConfig synchronizes a composer setting for the next turn.
func (s *Server) forwardSessionConfig(ctx context.Context, runnerID, sessionID, permissionMode string) {
	if strings.TrimSpace(runnerID) == "" || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(permissionMode) == "" {
		return
	}
	env, err := protocol.NewEnvelope(protocol.TypeSessionConfig, protocol.SessionConfigPayload{
		SessionID:      sessionID,
		PermissionMode: permissionMode,
	})
	if err != nil {
		return
	}
	env.SessionID = sessionID
	env.RunnerID = runnerID
	s.mu.RLock()
	rc := s.runners[runnerID]
	s.mu.RUnlock()
	if rc != nil {
		if err := rc.waitReady(ctx); err == nil {
			_ = rc.sendJSON(ctx, env)
		}
		return
	}
	// Runner offline: wake Server -> Runner active dial and forward once it comes online.
	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := s.ensureRunnerOnline(bgCtx, runnerID); err != nil {
			return
		}
		s.mu.RLock()
		rc := s.runners[runnerID]
		s.mu.RUnlock()
		if rc != nil {
			if err := rc.waitReady(bgCtx); err == nil {
				_ = rc.sendJSON(bgCtx, env)
			}
		}
	}()
}

func (s *Server) registerRoutes() {
	// WebSocket endpoints
	s.mux.HandleFunc("/ws/runner", s.handleRunnerWS)
	s.mux.HandleFunc("/ws/client", s.handleClientWS)

	// Optional LLM Gateway Proxy for zero-key managed runners
	s.mux.HandleFunc("/llm-proxy/", s.handleLLMProxy)

	// REST API v1
	s.mux.HandleFunc("/api/v1/health", s.handleHealth)
	s.mux.HandleFunc("/api/v1/updates/check", s.handleUpdatesCheck)
	s.mux.HandleFunc("/api/v1/updates/apply-staged", s.handleUpdatesApplyStaged)
	s.mux.HandleFunc("/api/v1/updates/self-update", s.handleUpdatesSelfUpdate)
	s.mux.HandleFunc("/api/v1/auth/status", s.handleAuthStatus)
	s.mux.HandleFunc("/api/v1/auth/login", s.handleAuthLogin)
	s.mux.HandleFunc("/api/v1/auth/logout", s.handleAuthLogout)
	s.mux.HandleFunc("/api/v1/auth/password", s.handleAuthPassword)
	s.mux.HandleFunc("/api/v1/lan-access", s.handleLANAccess)
	s.mux.HandleFunc("/api/v1/preferences", s.handlePreferences)
	s.mux.HandleFunc("/api/v1/websearch/status", s.handleWebSearchStatus)
	s.mux.HandleFunc("/api/v1/instructions/global", s.handleGlobalInstructions)
	s.mux.HandleFunc("/api/v1/providers", s.handleProviders)
	s.mux.HandleFunc("/api/v1/providers/magpie/detect", s.handleMagpieDetect)
	s.mux.HandleFunc("/api/v1/providers/magpie/setup", s.handleMagpieSetup)
	s.mux.HandleFunc("/api/v1/providers/", s.handleProviderDelete)
	s.mux.HandleFunc("/api/v1/models", s.handleModels)
	s.mux.HandleFunc("/api/v1/models/", s.handleModelDelete)
	s.mux.HandleFunc("/api/v1/models/sync", s.handleModelsSync)
	s.mux.HandleFunc("/api/v1/models/fetch-remote", s.handleModelsFetchRemote)
	s.mux.HandleFunc("/api/v1/models/lookup", s.handleModelLookup)
	s.mux.HandleFunc("/api/v1/models/test", s.handleModelTest)
	s.mux.HandleFunc("/api/v1/image/test", s.handleImageTest)
	s.mux.HandleFunc("/api/v1/classifier/test", s.handleClassifierTest)
	s.mux.HandleFunc("/api/v1/audio/transcribe", s.handleAudioTranscribe)
	s.mux.HandleFunc("/api/v1/runners", s.handleRunners)
	s.mux.HandleFunc("/api/v1/runners/auth", s.handleRunnersAuth)
	s.mux.HandleFunc("/api/v1/runners/auth/rotate", s.handleRunnersAuthRotate)
	s.mux.HandleFunc("/api/v1/runners/identity", s.handleRunnersIdentity)
	s.mux.HandleFunc("/api/v1/runners/reverse-targets", s.handleReverseDialTargets)
	s.mux.HandleFunc("/api/v1/runners/reverse-targets/", s.handleReverseDialTargetSubroutes)
	s.mux.HandleFunc("/api/v1/runners/manifest", s.handleRunnersManifest)
	s.mux.HandleFunc("/api/v1/runners/install.ps1", s.handleRunnerInstallPS1)
	s.mux.HandleFunc("/api/v1/runners/install.sh", s.handleRunnerInstallSH)
	s.mux.HandleFunc("/api/v1/runners/binary/", s.handleRunnerBinaryDownload)
	s.mux.HandleFunc("/api/v1/runners/update-all", s.handleRunnersUpdateAll)
	s.mux.HandleFunc("/api/v1/runners/", s.handleRunnerSubroutes)
	s.mux.HandleFunc("/api/internal/teamwork/bundles", s.handleTeamBundles)
	s.mux.HandleFunc("/api/internal/teamwork/bundles/", s.handleTeamBundleByID)
	s.mux.HandleFunc("/api/internal/teamwork/artifacts", s.handleTeamArtifactsUpload)
	s.mux.HandleFunc("/api/artifacts/", s.handleArtifactDownload)
	s.mux.HandleFunc("/api/v1/sessions", s.handleSessions)
	s.mux.HandleFunc("/api/v1/sessions/search", s.handleSessionSearch)
	s.mux.HandleFunc("/api/v1/sessions/import", s.handleSessionImport)
	s.mux.HandleFunc("/api/v1/sessions/external/discover", s.handleExternalSessionsDiscover)
	s.mux.HandleFunc("/api/v1/sessions/import-external", s.handleExternalSessionImport)
	s.mux.HandleFunc("/api/v1/sessions/", s.handleSessionSubroutes)
	s.mux.HandleFunc("/api/v1/worktrees", s.handleWorktrees)
	s.mux.HandleFunc("/api/v1/worktrees/refs", s.handleWorktreeRefs)
	s.mux.HandleFunc("/api/v1/worktrees/prune", s.handleWorktreesPrune)
	s.mux.HandleFunc("/api/v1/worktrees/", s.handleWorktreeSubroutes)
	s.mux.HandleFunc("/api/v1/settings/worktrees", s.handleWorktreeSettings)
	s.mux.HandleFunc("/api/v1/archives", s.handleArchives)
	s.mux.HandleFunc("/api/v1/archives/", s.handleArchiveSubroutes)
	s.mux.HandleFunc("/api/v1/blobs/", s.handleBlobs)
	s.mux.HandleFunc("/api/v1/stats", s.handleStats)
	s.mux.HandleFunc("/api/v1/agents", s.handleAgentProfiles)
	s.mux.HandleFunc("/api/v1/agents/", s.handleAgentDelete)
	s.mux.HandleFunc("/api/v1/skills", s.handleSkills)
	s.mux.HandleFunc("/api/v1/skills/discover", s.handleSkillsDiscover)
	s.mux.HandleFunc("/api/v1/skills/external", s.handleSkillsExternalDiscover)
	s.mux.HandleFunc("/api/v1/skills/import", s.handleSkillsImport)
	s.mux.HandleFunc("/api/v1/skills/visibility", s.handleSkillVisibility)
	s.mux.HandleFunc("/api/v1/skills/", s.handleSkillDelete)
	s.mux.HandleFunc("/api/v1/plugins", s.handlePlugins)
	s.mux.HandleFunc("/api/v1/workflows", s.handleWorkflows)
	s.mux.HandleFunc("/api/v1/workflows/", s.handleWorkflowDelete)
	s.mux.HandleFunc("/api/v1/plugins/", s.handlePluginDelete)
	s.mux.HandleFunc("/api/v1/acp/agents", s.handleACPAgents)
	s.mux.HandleFunc("/api/v1/acp/tools", s.handleACPTools)
	s.mux.HandleFunc("/api/v1/acp/probe", s.handleACPProbe)
	s.mux.HandleFunc("/api/v1/acp/login", s.handleACPLogin)
	s.mux.HandleFunc("/api/v1/acp/install", s.handleACPInstall)
	s.mux.HandleFunc("/api/v1/acp/usage", s.handleACPUsage)
	s.mux.HandleFunc("/api/v1/mcp", s.handleMCPServers)
	s.mux.HandleFunc("/api/v1/mcp/discover", s.handleMCPDiscover)
	s.mux.HandleFunc("/api/v1/mcp/import", s.handleMCPImport)
	s.mux.HandleFunc("/api/v1/mcp/", s.handleMCPSubroutes)
	s.mux.HandleFunc("/api/v1/cron", s.handleCronJobs)
	s.mux.HandleFunc("/api/v1/cron/", s.handleCronDelete)
	s.mux.HandleFunc("/api/v1/credentials", s.handleCredentials)
	s.mux.HandleFunc("/api/v1/credentials/import-env", s.handleCredentialsImportEnv)
	s.mux.HandleFunc("/api/v1/credentials/", s.handleCredentialSubroutes)
	s.mux.HandleFunc("/api/v1/memories", s.handleMemories)
	s.mux.HandleFunc("/api/v1/memories/consolidate", s.handleMemoryConsolidate)
	s.mux.HandleFunc("/api/v1/memories/consolidations", s.handleMemoryConsolidationLogs)
	s.mux.HandleFunc("/api/v1/memories/consolidations/", s.handleMemoryConsolidationUndo)
	s.mux.HandleFunc("/api/v1/memories/sweep", s.handleMemorySweep)
	s.mux.HandleFunc("/api/v1/memories/", s.handleMemorySubroutes)
	s.mux.HandleFunc("/api/v1/ssh/config-hosts", s.handleSSHConfigHosts)
	s.mux.HandleFunc("/api/v1/ssh/targets", s.handleSSHTargets)
	s.mux.HandleFunc("/api/v1/ssh/targets/", s.handleSSHTargetSubroutes)
	s.mux.HandleFunc("/api/v1/ssh/binaries", s.handleSSHBinaries)
	s.mux.HandleFunc("/api/v1/ssh/binary", s.handleSSHBinaryDownload)
	s.mux.HandleFunc("/api/v1/remote/status", s.handleRemoteStatus)
	s.mux.HandleFunc("/api/v1/remote/config", s.handleRemoteConfig)
	s.mux.HandleFunc("/api/v1/remote/pair/start", s.handleRemotePairStart)
	s.mux.HandleFunc("/api/v1/remote/pair/complete", s.handleRemotePairComplete)
	s.mux.HandleFunc("/api/v1/remote/devices", s.handleRemoteDevices)
	s.mux.HandleFunc("/api/v1/remote/devices/", s.handleRemoteDeviceSubroutes)
	s.mux.HandleFunc("/api/v1/remote/tsnet/probe", s.handleRemoteTSNetProbe)
	s.mux.HandleFunc("/api/v1/remote/tsnet/install", s.handleRemoteTSNetInstall)
	s.mux.HandleFunc("/api/v1/remote/tsnet", s.handleRemoteTSNetUninstall)
	s.mux.HandleFunc("/api/v1/storage/usage", s.handleStorageUsage)
	s.mux.HandleFunc("/api/v1/storage/optimize", s.handleStorageOptimize)
	s.mux.HandleFunc("/api/v1/system/performance", s.handleSystemPerformance)
	s.mux.HandleFunc("/api/v1/system/performance/gc", s.handleSystemPerformanceGC)
	s.mux.HandleFunc("/api/v1/backup/export", s.handleBackupExport)
	s.mux.HandleFunc("/api/v1/backup/import", s.handleBackupImport)
	s.mux.HandleFunc("/api/v1/app-plugins", s.handleAppPlugins)
	s.mux.HandleFunc("/api/v1/app-plugins/catalog", s.handleAppPluginCatalog)
	s.mux.HandleFunc("/api/v1/app-plugins/catalog/sources", s.handleAppPluginCatalogSources)
	s.mux.HandleFunc("/api/v1/app-plugins/catalog/sources/", s.handleAppPluginCatalogSourceSubroutes)
	s.mux.HandleFunc("/api/v1/app-plugins/install-dir", s.handleAppPluginInstallDir)
	s.mux.HandleFunc("/api/v1/app-plugins/install-archive", s.handleAppPluginInstallArchive)
	s.mux.HandleFunc("/api/v1/app-plugins/install-url", s.handleAppPluginInstallURL)
	s.mux.HandleFunc("/api/v1/app-plugins/install-hook", s.handleAppPluginInstallHook)
	s.mux.HandleFunc("/api/v1/app-plugins/", s.handleAppPluginSubroutes)
	s.mux.HandleFunc("/api/v1/channels/drivers", s.handleChannelDrivers)
	s.mux.HandleFunc("/api/v1/channels/webhook/", s.handleChannelWebhook)
	s.mux.HandleFunc("/api/v1/channels", s.handleChannels)
	s.mux.HandleFunc("/api/v1/channels/", s.handleChannelSubroutes)

	if s.relay != nil {
		s.relay.Mount(s.mux)
	}

	// Embedded Web UI SPA fallback
	if s.cfg.StaticFS != nil {
		fileServer := http.FileServer(http.FS(s.cfg.StaticFS))
		s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			clean := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
			if clean == "" {
				clean = "index.html"
			}
			if f, err := s.cfg.StaticFS.Open(clean); err == nil {
				_ = f.Close()
				if strings.HasPrefix(clean, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				} else if clean == "index.html" {
					w.Header().Set("Cache-Control", "no-cache")
				}
				fileServer.ServeHTTP(w, r)
				return
			}
			// SPA fallback to index.html
			w.Header().Set("Cache-Control", "no-cache")
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/"
			fileServer.ServeHTTP(w, r2)
		})
	}
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	onlineRunners := len(s.runners)
	onlineClients := len(s.clients)
	s.mu.RUnlock()
	rev, _ := s.store.GetConfigRev(r.Context())
	ver := strings.TrimSpace(s.cfg.Version)
	if ver == "" {
		ver = "dev"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"online_runners": onlineRunners,
		"online_clients": onlineClients,
		"config_rev":     rev,
		"version":        ver,
		"build_sha":      strings.TrimSpace(s.cfg.BuildSHA),
		"is_dev":         protocol.IsDevVersion(ver),
	})
}

func (s *Server) handlePreferences(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		prefs, err := s.store.GetUserPreferences(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, prefs)
	case http.MethodPut, http.MethodPost:
		prefs, err := s.store.GetUserPreferences(r.Context())
		if err != nil {
			prefs = store.DefaultUserPreferences()
		}
		prevModelsDevURL := strings.TrimSpace(prefs.ModelsDevURL)
		if err := json.NewDecoder(r.Body).Decode(&prefs); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		prefs.ModelsDevURL = strings.TrimSpace(prefs.ModelsDevURL)
		if prefs.ChatMaxTurns < 0 {
			prefs.ChatMaxTurns = 0
		} else if prefs.ChatMaxTurns > 500 {
			prefs.ChatMaxTurns = 500
		}
		if prefs.SubagentMaxTurns < 0 {
			prefs.SubagentMaxTurns = 0
		} else if prefs.SubagentMaxTurns > 500 {
			prefs.SubagentMaxTurns = 500
		}
		if prefs.CronMaxTurns < 0 {
			prefs.CronMaxTurns = 0
		} else if prefs.CronMaxTurns > 500 {
			prefs.CronMaxTurns = 500
		}
		if prefs.GoalMaxRounds <= 0 {
			prefs.GoalMaxRounds = 8
		} else if prefs.GoalMaxRounds > 30 {
			prefs.GoalMaxRounds = 30
		}
		if prefs.GoalMaxTurnsPerRound <= 0 {
			prefs.GoalMaxTurnsPerRound = 40
		} else if prefs.GoalMaxTurnsPerRound < 10 {
			prefs.GoalMaxTurnsPerRound = 10
		} else if prefs.GoalMaxTurnsPerRound > 100 {
			prefs.GoalMaxTurnsPerRound = 100
		}
		if prefs.GoalMaxConsecutiveNoProgress <= 0 {
			prefs.GoalMaxConsecutiveNoProgress = 2
		} else if prefs.GoalMaxConsecutiveNoProgress > 5 {
			prefs.GoalMaxConsecutiveNoProgress = 5
		}
		prefs.AccentColor = strings.ToLower(strings.TrimSpace(prefs.AccentColor))
		switch prefs.AccentColor {
		case "", "theme", "cobalt", "indigo", "emerald", "amber", "rose", "graphite":
		default:
			prefs.AccentColor = "cobalt"
		}
		prefs.TerminalTheme = strings.TrimSpace(prefs.TerminalTheme)
		if prefs.TerminalFontSize <= 0 {
			prefs.TerminalFontSize = 13
		} else if prefs.TerminalFontSize < 10 {
			prefs.TerminalFontSize = 10
		} else if prefs.TerminalFontSize > 24 {
			prefs.TerminalFontSize = 24
		}
		prefs.TerminalCursorStyle = strings.ToLower(strings.TrimSpace(prefs.TerminalCursorStyle))
		switch prefs.TerminalCursorStyle {
		case "block", "bar", "underline":
		default:
			prefs.TerminalCursorStyle = "block"
		}
		if prefs.TerminalScrollback <= 0 {
			prefs.TerminalScrollback = 10000
		} else if prefs.TerminalScrollback < 1000 {
			prefs.TerminalScrollback = 1000
		} else if prefs.TerminalScrollback > 100000 {
			prefs.TerminalScrollback = 100000
		}
		prefs.TerminalShell = strings.ToLower(strings.TrimSpace(prefs.TerminalShell))
		switch prefs.TerminalShell {
		case "bash", "zsh":
		default:
			prefs.TerminalShell = "auto"
		}
		prefs.GoalVerifierProviderID = strings.TrimSpace(prefs.GoalVerifierProviderID)
		prefs.GoalVerifierModelID = strings.TrimSpace(prefs.GoalVerifierModelID)
		prefs.TitleProviderID = strings.TrimSpace(prefs.TitleProviderID)
		prefs.TitleModelID = strings.TrimSpace(prefs.TitleModelID)
		prefs.WebSearchBackend = normalizeWebSearchBackend(prefs.WebSearchBackend)
		prefs.WebSearchSearxURL = strings.TrimSpace(prefs.WebSearchSearxURL)
		prefs.WebSearchProviderID = strings.TrimSpace(prefs.WebSearchProviderID)
		if len(prefs.ImageACPAgents) > 0 {
			cleanACPImg := make(map[string]bool, len(prefs.ImageACPAgents))
			for k, v := range prefs.ImageACPAgents {
				id := strings.ToLower(strings.TrimSpace(k))
				if acp.ValidAgent(id) {
					cleanACPImg[id] = v
				}
			}
			prefs.ImageACPAgents = cleanACPImg
		}
		normalizeWorktreePreferences(&prefs)
		if len(prefs.RecentModels) > 0 {
			seen := make(map[string]bool, len(prefs.RecentModels))
			cleanRecent := make([]store.RecentModelEntry, 0, len(prefs.RecentModels))
			for _, entry := range prefs.RecentModels {
				pid := strings.TrimSpace(entry.ProviderID)
				mid := strings.TrimSpace(entry.ModelID)
				if pid == "" || mid == "" {
					continue
				}
				key := pid + "::" + mid
				if seen[key] {
					continue
				}
				seen[key] = true
				cleanRecent = append(cleanRecent, store.RecentModelEntry{
					ProviderID: pid,
					ModelID:    mid,
					LastUsedAt: entry.LastUsedAt,
					Pinned:     entry.Pinned,
				})
				if len(cleanRecent) >= 16 {
					break
				}
			}
			prefs.RecentModels = cleanRecent
		}
		if err := s.store.SaveUserPreferences(r.Context(), prefs); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if prefs.ModelsDevURL != prevModelsDevURL {
			s.invalidateModelsCatalogCache()
		}
		s.syncBuiltinsFromPrefs(r.Context(), prefs)
		if prefs.AutoArchiveAfterDays > 0 {
			_, _ = s.store.ArchiveIdleSessions(r.Context(), time.Duration(prefs.AutoArchiveAfterDays)*24*time.Hour, time.Now())
		}
		if prefs.CronAutoArchiveAfterDays > 0 {
			_, _ = s.store.ArchiveIdleCronSessions(r.Context(), time.Duration(prefs.CronAutoArchiveAfterDays)*24*time.Hour, time.Now())
		}
		s.BroadcastConfigSync(r.Context())
		writeJSON(w, http.StatusOK, prefs)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// handleGlobalInstructions serves the user-global AGENTS.md (~/.nex/AGENTS.md).
// The content is persisted in SQLite and mirrored to disk so that local sessions
// and Runners pick it up through prompts.BuildSystemSections.
// handleWebSearchStatus reports which backend the websearch tool will actually use,
// so the settings UI mirrors exactly what the ConfigSnapshot delivers to Runners.
func (s *Server) handleWebSearchStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	prefs, err := s.store.GetUserPreferences(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	providers, _ := s.store.ListProviders(r.Context())
	cfg := buildWebSearchConfigSync(prefs, providers)
	out := map[string]any{
		"configured_backend": normalizeWebSearchBackend(prefs.WebSearchBackend),
		"backend":            cfg.Backend,
		"searx_url":          cfg.SearxURL,
		"provider_id":        cfg.DeepSeekProviderID,
	}
	if cfg.DeepSeekProviderID != "" {
		for _, p := range providers {
			if p.ID == cfg.DeepSeekProviderID {
				out["provider_name"] = p.Name
				break
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGlobalInstructions(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		prefs, err := s.store.GetUserPreferences(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		content := prefs.GlobalInstructions
		if content == "" {
			if b, readErr := os.ReadFile(globalInstructionsPath()); readErr == nil {
				content = string(b)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"content": content,
			"path":    globalInstructionsDisplayPath,
		})
	case http.MethodPut, http.MethodPost:
		var body struct {
			Content string `json:"content"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		prefs, err := s.store.GetUserPreferences(r.Context())
		if err != nil {
			prefs = store.DefaultUserPreferences()
		}
		prefs.GlobalInstructions = body.Content
		if err := s.store.SaveUserPreferences(r.Context(), prefs); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		s.syncBuiltinsFromPrefs(r.Context(), prefs)
		// Best-effort disk mirror: ~/.nex/AGENTS.md keeps local sessions and
		// any non-synced runner reading the same content.
		path := globalInstructionsPath()
		if mkErr := os.MkdirAll(filepath.Dir(path), 0o700); mkErr == nil {
			_ = os.WriteFile(path, []byte(body.Content), 0o600)
		}
		s.BroadcastConfigSync(r.Context())
		writeJSON(w, http.StatusOK, map[string]any{
			"content": body.Content,
			"path":    globalInstructionsDisplayPath,
		})
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) syncBuiltinsFromPrefs(ctx context.Context, prefs store.UserPreferences) {
	if s.appPluginHost == nil {
		return
	}
	for _, id := range []string{appplugin.BuiltinBrowserUseID, appplugin.BuiltinComputerUseID} {
		enabled, cfg, ok := appplugin.BuiltinConfigFromPrefs(id, prefs)
		if !ok {
			continue
		}
		rec, err := s.store.GetAppPlugin(ctx, id)
		if err != nil {
			continue
		}
		if rec == nil {
			_ = s.appPluginHost.SeedBuiltins(ctx, appplugin.DefaultBuiltins(prefs))
			continue
		}
		rec.Enabled = enabled
		if rec.Config == nil {
			rec.Config = map[string]any{}
		}
		for k, v := range cfg {
			rec.Config[k] = v
		}
		_ = s.store.UpsertAppPlugin(ctx, *rec, nil)
	}
}

// globalInstructionsDisplayPath is the user-facing location of the global AGENTS.md.
const globalInstructionsDisplayPath = "~/.nex/AGENTS.md"

// globalInstructionsPath resolves the on-disk global AGENTS.md path, falling
// back to a relative path when the home directory cannot be determined.
func globalInstructionsPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(".nex", "AGENTS.md")
	}
	return filepath.Join(home, ".nex", "AGENTS.md")
}

func (s *Server) handleProviders(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := s.store.ListProviders(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
	case http.MethodPost, http.MethodPut:
		var p store.ProviderRecord
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if err := s.store.UpsertProvider(r.Context(), p); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		s.BroadcastConfigSync(r.Context())
		writeJSON(w, http.StatusOK, p)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		provID := r.URL.Query().Get("provider_id")
		list, err := s.store.ListModels(r.Context(), provID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
	case http.MethodPost, http.MethodPut:
		var body json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		trimmed := strings.TrimSpace(string(body))
		var batch []ai.ModelMeta
		if strings.HasPrefix(trimmed, "[") {
			if err := json.Unmarshal(body, &batch); err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
		} else {
			var m ai.ModelMeta
			if err := json.Unmarshal(body, &m); err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			batch = []ai.ModelMeta{m}
		}
		for i := range batch {
			if batch[i].Source == "" {
				batch[i].Source = "custom"
			}
			if batch[i].AutoCompactThresholdPct <= 0 {
				batch[i].AutoCompactThresholdPct = 0
			} else {
				batch[i].AutoCompactThresholdPct = agent.EffectiveAutoCompactThresholdPct(batch[i].AutoCompactThresholdPct)
			}
		}
		if err := s.store.UpsertModelsBatch(r.Context(), batch, true); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		s.BroadcastConfigSync(r.Context())
		if len(batch) == 1 && !strings.HasPrefix(trimmed, "[") {
			writeJSON(w, http.StatusOK, batch[0])
		} else {
			writeJSON(w, http.StatusOK, map[string]any{"saved": len(batch)})
		}
	case http.MethodDelete:
		provID := strings.TrimSpace(r.URL.Query().Get("provider_id"))
		if provID == "" {
			writeErr(w, http.StatusBadRequest, errors.New("provider_id is required"))
			return
		}
		deleted, err := s.store.DeleteModelsByProvider(r.Context(), provID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		s.BroadcastConfigSync(r.Context())
		writeJSON(w, http.StatusOK, map[string]any{
			"deleted":     deleted,
			"provider_id": provID,
		})
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

const (
	DefaultMagpieBaseURL = "http://127.0.0.1:3425/v1"
	DefaultMagpieID      = "magpie"
	DefaultMagpieName    = "Magpie"
	DefaultMagpieAPIKey  = "magpie"
	magpieProbeTimeout   = 2 * time.Second
)

func (s *Server) magpieBaseURL() string {
	if u := strings.TrimRight(strings.TrimSpace(s.cfg.MagpieBaseURL), "/"); u != "" {
		return u
	}
	return DefaultMagpieBaseURL
}

func (s *Server) probeMagpieModels(ctx context.Context) ([]string, error) {
	base := s.magpieBaseURL()
	endpoint := base + "/models"
	if !strings.HasSuffix(base, "/v1") {
		endpoint = base + "/v1/models"
	}
	probeCtx, cancel := context.WithTimeout(ctx, magpieProbeTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", ai.DefaultUserAgent)
	req.Header.Set("Authorization", "Bearer "+DefaultMagpieAPIKey)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("magpie /v1/models returned HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(payload.Data))
	ids := make([]string, 0, len(payload.Data))
	for _, item := range payload.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	return ids, nil
}

func (s *Server) handleMagpieDetect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	baseURL := s.magpieBaseURL()
	provs, err := s.store.ListProviders(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	hasProviders := len(provs) > 0
	force := r.URL.Query().Get("force") == "1" || strings.EqualFold(r.URL.Query().Get("force"), "true")
	if hasProviders && !force {
		writeJSON(w, http.StatusOK, map[string]any{
			"available":     false,
			"has_providers": true,
			"base_url":      baseURL,
			"name":          DefaultMagpieName,
			"driver":        string(ai.DriverOpenAIResponses),
			"models":        []string{},
			"model_count":   0,
		})
		return
	}
	ids, probeErr := s.probeMagpieModels(r.Context())
	available := probeErr == nil && len(ids) > 0
	if ids == nil {
		ids = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"available":     available,
		"has_providers": hasProviders,
		"base_url":      baseURL,
		"name":          DefaultMagpieName,
		"driver":        string(ai.DriverOpenAIResponses),
		"models":        ids,
		"model_count":   len(ids),
	})
}

func (s *Server) handleMagpieSetup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	baseURL := s.magpieBaseURL()
	ids, err := s.probeMagpieModels(r.Context())
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	if len(ids) == 0 {
		writeErr(w, http.StatusBadGateway, errors.New("no models returned by local Magpie service"))
		return
	}

	prov := store.ProviderRecord{
		ID:        DefaultMagpieID,
		Name:      DefaultMagpieName,
		Driver:    ai.DriverOpenAIResponses,
		BaseURL:   baseURL,
		APIKey:    DefaultMagpieAPIKey,
		ProxyMode: "direct",
		Enabled:   true,
	}
	if err := s.store.UpsertProvider(r.Context(), prov); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}

	catalog := s.getModelsDevCatalog(r.Context())
	batch := make([]ai.ModelMeta, 0, len(ids))
	matchedCount := 0
	for _, id := range ids {
		meta, ok := ai.LookupModelMetaForProvider(catalog, id, "")
		if ok {
			matchedCount++
			m := meta
			m.ID = id
			m.ProviderID = prov.ID
			if strings.TrimSpace(m.DisplayName) == "" {
				m.DisplayName = id
			}
			m.Source = "models.dev"
			if m.ContextWindow <= 0 {
				m.ContextWindow = 128000
			}
			if m.MaxOutputTokens <= 0 {
				m.MaxOutputTokens = 16384
			}
			if m.AutoCompactThresholdPct <= 0 {
				m.AutoCompactThresholdPct = ai.RecommendedAutoCompactThresholdPct(m.ContextWindow, m.Pricing)
			} else {
				m.AutoCompactThresholdPct = agent.EffectiveAutoCompactThresholdPct(m.AutoCompactThresholdPct)
			}
			m.ReasoningLevels = ai.DefaultReasoningLevels(m)
			batch = append(batch, m)
		} else {
			m := ai.ModelMeta{
				ID:              id,
				ProviderID:      prov.ID,
				DisplayName:     id,
				Source:          "custom",
				ContextWindow:   128000,
				MaxOutputTokens: 16384,
				SupportsTools:   true,
			}
			batch = append(batch, m)
		}
	}

	if err := s.store.UpsertModelsBatch(r.Context(), batch, true); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.BroadcastConfigSync(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"provider":      prov,
		"models":        batch,
		"added_count":   len(batch),
		"matched_count": matchedCount,
	})
}

func (s *Server) handleModelsSync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		URL string `json:"url"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	reqURL := strings.TrimSpace(body.URL)
	catalog, err := s.refreshModelsCatalog(r.Context(), reqURL, reqURL == "")
	fallback := false
	fallbackReason := ""
	if err != nil {
		if reqURL != "" {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		// Fall back gracefully to disk cache or embedded seed when upstream models.dev is unreachable.
		s.ensureDiskModelsCatalogLoaded()
		s.modelsCache.mu.RLock()
		cached := s.modelsCache.catalog
		s.modelsCache.mu.RUnlock()
		if len(cached) > 0 {
			catalog = cached
		} else if seed, seedErr := ai.EmbeddedModelsCatalog(); seedErr == nil && len(seed) > 0 {
			catalog = seed
		} else {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		fallback = true
		fallbackReason = err.Error()
	}
	// Filter to registered providers in store so foreign key constraints are satisfied
	provs, _ := s.store.ListProviders(r.Context())
	knownProv := make(map[string]bool, len(provs))
	for _, p := range provs {
		knownProv[p.ID] = true
	}
	var filtered []ai.ModelMeta
	for _, m := range catalog {
		if knownProv[m.ProviderID] {
			filtered = append(filtered, m)
		}
	}
	if err := s.store.UpsertModelsBatch(r.Context(), filtered, false); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	backfilled, _ := s.backfillExistingModelPricingAndCompact(r.Context(), catalog)
	totalSynced := len(filtered) + backfilled
	s.BroadcastConfigSync(r.Context())
	resolvedSourceURL := reqURL
	if resolvedSourceURL == "" {
		resolvedSourceURL = s.configuredModelsDevURL(r.Context())
	}
	if resolvedSourceURL == "" {
		resolvedSourceURL = ai.DefaultModelsDevURL
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"synced":          totalSynced,
		"synced_count":    totalSynced,
		"total_catalog":   len(catalog),
		"source_url":      resolvedSourceURL,
		"fallback":        fallback,
		"fallback_reason": fallbackReason,
	})
}

func (s *Server) handleModelsFetchRemote(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		BaseURL    string `json:"base_url"`
		APIKey     string `json:"api_key"`
		ProviderID string `json:"provider_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	base := strings.TrimRight(strings.TrimSpace(body.BaseURL), "/")
	if base == "" {
		writeErr(w, http.StatusBadRequest, errors.New("base_url is required"))
		return
	}
	endpoint := base + "/models"
	if !strings.HasSuffix(base, "/v1") {
		endpoint = base + "/v1/models"
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, endpoint, nil)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	req.Header.Set("User-Agent", ai.DefaultUserAgent)
	if strings.TrimSpace(body.APIKey) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(body.APIKey))
	}
	resp, err := s.client.Do(req)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "upstream /v1/models returned HTTP " + strconv.Itoa(resp.StatusCode)})
		return
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	ids := make([]string, 0, len(payload.Data))
	for _, item := range payload.Data {
		if strings.TrimSpace(item.ID) != "" {
			ids = append(ids, item.ID)
		}
	}
	// Resolve metadata from the cached models.dev catalog in one pass so batch-add needs zero extra lookups.
	catalog := s.getModelsDevCatalog(r.Context())
	matchedMeta := make(map[string]ai.ModelMeta, len(ids))
	for _, id := range ids {
		if meta, ok := ai.LookupModelMetaForProvider(catalog, id, body.ProviderID); ok {
			matchedMeta[id] = meta
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"models":       ids,
		"matched_meta": matchedMeta,
	})
}

func (s *Server) handleModelLookup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	modelID := strings.TrimSpace(r.URL.Query().Get("model_id"))
	providerID := strings.TrimSpace(r.URL.Query().Get("provider_id"))
	var modelIDs []string
	if r.Method == http.MethodPost {
		var body struct {
			ModelID    string   `json:"model_id"`
			ModelIDs   []string `json:"model_ids"`
			ProviderID string   `json:"provider_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if modelID == "" {
			modelID = strings.TrimSpace(body.ModelID)
		}
		if providerID == "" {
			providerID = strings.TrimSpace(body.ProviderID)
		}
		modelIDs = body.ModelIDs
	}

	catalog := s.getModelsDevCatalog(r.Context())

	if len(modelIDs) > 0 {
		results := make(map[string]ai.ModelMeta, len(modelIDs))
		for _, rawID := range modelIDs {
			clean := strings.TrimSpace(rawID)
			if clean == "" {
				continue
			}
			if meta, ok := ai.LookupModelMetaForProvider(catalog, clean, providerID); ok {
				results[clean] = meta
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"results": results})
		return
	}

	if modelID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "model_id is required"})
		return
	}
	if meta, ok := ai.LookupModelMetaForProvider(catalog, modelID, providerID); ok {
		writeJSON(w, http.StatusOK, map[string]any{"found": true, "meta": meta})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"found": false})
}

func (s *Server) handleModelTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Driver  string `json:"driver"`
		BaseURL string `json:"base_url"`
		APIKey  string `json:"api_key"`
		ModelID string `json:"model_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	prov, err := ai.NewProvider(ai.Driver(body.Driver), body.BaseURL, body.APIKey, s.client)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	start := time.Now()
	ch, err := prov.Stream(r.Context(), &ai.StreamRequest{
		Model:        body.ModelID,
		SystemPrompt: "Reply with OK.",
		Messages: []ai.Message{
			{Role: ai.RoleUser, Content: []ai.ContentBlock{{Type: ai.BlockText, Text: "ping"}}},
		},
		MaxOutputTokens: 16,
		SessionID:       "model-test-" + uuid.NewString(),
	})
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error(), "latency_ms": time.Since(start).Milliseconds()})
		return
	}
	var out strings.Builder
	var streamErr string
	for ev := range ch {
		if ev.Type == ai.StreamEventTextDelta {
			out.WriteString(ev.TextDelta)
		} else if ev.Type == ai.StreamEventError && ev.Err != nil {
			streamErr = ev.Err.Error()
		}
	}
	if streamErr != "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": streamErr, "latency_ms": time.Since(start).Milliseconds()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "reply": strings.TrimSpace(out.String()), "latency_ms": time.Since(start).Milliseconds()})
}

func (s *Server) handleRunners(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListRunners(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	// Mask auth tokens, reconcile live WS online state, and enrich runner update/compatibility metadata
	s.mu.RLock()
	onlineIDs := make(map[string]bool, len(s.runners))
	for id := range s.runners {
		onlineIDs[id] = true
	}
	s.mu.RUnlock()
	for i := range list {
		list[i].AuthToken = ""
		if onlineIDs[list[i].ID] {
			list[i].Status = "online"
		} else {
			list[i].Status = "offline"
		}
		s.enrichRunnerRecord(r.Context(), &list[i])
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleRunnerSubroutes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/runners/")
	runnerID, action, _ := strings.Cut(rest, "/")
	if runnerID == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if action == "" && (r.Method == http.MethodPatch || r.Method == http.MethodPut) {
		var body struct {
			Name             *string   `json:"name"`
			AutoUpdate       *bool     `json:"auto_update"`
			UpdateMode       *string   `json:"update_mode"`
			Color            *string   `json:"color"`
			Description      *string   `json:"description"`
			Tags             *[]string `json:"tags"`
			DelegationPolicy *string   `json:"delegation_policy"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if body.Name == nil && body.AutoUpdate == nil && body.UpdateMode == nil && body.Color == nil &&
			body.Description == nil && body.Tags == nil && body.DelegationPolicy == nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("at least one field (name, auto_update, update_mode, color, description, tags, delegation_policy) is required"))
			return
		}
		if body.Name != nil {
			trimmed := strings.TrimSpace(*body.Name)
			if trimmed == "" {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("name is required"))
				return
			}
			if utf8.RuneCountInString(trimmed) > 80 {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("name must be 80 characters or fewer"))
				return
			}
			if err := s.store.RenameRunner(r.Context(), runnerID, trimmed); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					writeErr(w, http.StatusNotFound, fmt.Errorf("runner not found"))
					return
				}
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
		}
		if body.AutoUpdate != nil || body.UpdateMode != nil {
			if body.UpdateMode != nil {
				m := strings.ToLower(strings.TrimSpace(*body.UpdateMode))
				if m != "self_update" && m != "scp" {
					writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid update_mode %q (expected self_update or scp)", *body.UpdateMode))
					return
				}
			}
			if err := s.store.UpdateRunnerPolicy(r.Context(), runnerID, body.AutoUpdate, body.UpdateMode); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					writeErr(w, http.StatusNotFound, fmt.Errorf("runner not found"))
					return
				}
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			// If auto_update was just enabled for an online runner that already has an update available,
			// dispatch a when_idle update immediately instead of waiting for the next reconnect.
			if body.AutoUpdate != nil && *body.AutoUpdate {
				go func(rid string) {
					bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
					defer cancel()
					meta := s.getRunnerRuntimeMetaCopy(rid)
					if meta == nil {
						return
					}
					s.evaluateRunnerUpdate(bgCtx, meta)
					if meta.UpdateStatus == "update_available" || meta.UpdateStatus == "update_required" {
						_, _ = s.dispatchRunnerUpdate(bgCtx, rid, "when_idle", false)
					}
				}(runnerID)
			}
		}
		if body.Color != nil {
			color := strings.TrimSpace(*body.Color)
			if err := s.store.UpdateRunnerColor(r.Context(), runnerID, color); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					writeErr(w, http.StatusNotFound, fmt.Errorf("runner not found"))
					return
				}
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
		}
		if body.Description != nil || body.Tags != nil || body.DelegationPolicy != nil {
			if body.DelegationPolicy != nil {
				if _, err := store.NormalizeDelegationPolicy(*body.DelegationPolicy); err != nil {
					writeErr(w, http.StatusBadRequest, err)
					return
				}
			}
			if err := s.store.UpdateRunnerDelegation(r.Context(), runnerID, body.Description, body.Tags, body.DelegationPolicy); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					writeErr(w, http.StatusNotFound, fmt.Errorf("runner not found"))
					return
				}
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
		}
		rec, err := s.store.GetRunner(r.Context(), runnerID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		rec.AuthToken = ""
		s.mu.RLock()
		_, isOnline := s.runners[runnerID]
		s.mu.RUnlock()
		if isOnline {
			rec.Status = "online"
		} else {
			rec.Status = "offline"
		}
		s.enrichRunnerRecord(r.Context(), rec)
		s.broadcastRunnerStatus(r.Context(), runnerID, rec.Status)
		writeJSON(w, http.StatusOK, rec)
		return
	}
	if action == "restart" && r.Method == http.MethodPost {
		if runnerID == embeddedRunnerID {
			if s.cfg.OnRestartLocalRunner == nil {
				writeErr(w, http.StatusNotImplemented, fmt.Errorf("embedded runner restart hook is not registered"))
				return
			}
			if err := s.cfg.OnRestartLocalRunner(r.Context()); err != nil {
				writeErr(w, http.StatusInternalServerError, fmt.Errorf("restart embedded runner: %w", err))
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "runner_id": runnerID, "mode": "embedded_hot_restart"})
			return
		}
		env, err := protocol.NewEnvelope(protocol.TypeRunnerRestart, map[string]any{"runner_id": runnerID})
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if _, err := s.callRunnerRPC(r.Context(), runnerID, env, 5*time.Second); err != nil {
			writeErr(w, http.StatusBadGateway, fmt.Errorf("runner is offline or did not acknowledge restart: %w", err))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "runner_id": runnerID, "mode": "remote_restart"})
		return
	}
	if action == "teamwork-cache/clear" && r.Method == http.MethodPost {
		env, err := protocol.NewEnvelope(protocol.TypeTeamCacheClear, map[string]any{"runner_id": runnerID})
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		resp, err := s.callRunnerRPC(r.Context(), runnerID, env, 15*time.Second)
		if err != nil {
			writeErr(w, http.StatusBadGateway, fmt.Errorf("runner is offline or failed to clear teamwork cache: %w", err))
			return
		}
		var out protocol.TeamCacheClearResultPayload
		if err := json.Unmarshal(resp.Payload, &out); err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		if out.Error != "" {
			writeErr(w, http.StatusInternalServerError, errors.New(out.Error))
			return
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	if action == "" && r.Method == http.MethodDelete {
		if runnerID == embeddedRunnerID {
			writeErr(w, http.StatusForbidden, fmt.Errorf("cannot delete embedded local runner"))
			return
		}
		s.mu.Lock()
		rc := s.runners[runnerID]
		if rc != nil {
			rc.evicted = true
			delete(s.runners, runnerID)
		}
		s.mu.Unlock()
		if rc != nil {
			_ = rc.ws.Close(1000, "runner removed")
		}
		if err := s.store.DeleteResourceByName(r.Context(), "runners", "id", runnerID); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		s.broadcastRunnerStatus(r.Context(), runnerID, "deleted")
		writeJSON(w, http.StatusOK, map[string]any{"deleted": runnerID})
		return
	}
	if action == "update" {
		s.handleRunnerUpdateTrigger(w, r, runnerID)
		return
	}
	if action == "permissions" {
		s.handleRunnerPermissions(w, r, runnerID)
		return
	}
	if action == "speedtest" {
		s.handleRunnerSpeedtest(w, r, runnerID)
		return
	}
	if action != "dirs" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	reqPath := strings.TrimSpace(r.URL.Query().Get("path"))
	includeHidden := r.URL.Query().Get("include_hidden") == "1" || r.URL.Query().Get("include_hidden") == "true"

	env, err := protocol.NewEnvelope(protocol.TypeWorkspaceReq, map[string]any{
		"action":         "fs_browse_dirs",
		"workspace_path": reqPath,
		"include_hidden": includeHidden,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	env.RunnerID = runnerID
	resp, err := s.callRunnerRPC(r.Context(), runnerID, env, 15*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	if resp.Type == protocol.TypeError {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(resp.Payload)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(resp.Payload)
}

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		runnerID := r.URL.Query().Get("runner_id")
		incChildren := r.URL.Query().Get("include_children") == "1"
		list, err := s.store.ListSessions(r.Context(), runnerID, incChildren)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
	case http.MethodPost:
		var sess store.SessionRecord
		if err := json.NewDecoder(r.Body).Decode(&sess); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		created, err := s.store.CreateOrUpdateSession(r.Context(), sess)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusCreated, created)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleSessionSubroutes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/sessions/")
	sessID, action, _ := strings.Cut(rest, "/")
	if sessID == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	switch action {
	case "handoff":
		s.handleSessionHandoff(w, r, sessID)
		return
	case "ai-rename":
		s.handleSessionAIRename(w, r, sessID)
		return
	case "export-bundle":
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		sess, err := s.store.GetSession(r.Context(), sessID)
		if err != nil {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		events, err := s.store.ListSessionEventsAfter(r.Context(), sessID, 0)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		bundle := map[string]any{
			"format":      "nex.session.v1",
			"exported_at": time.Now().UnixMilli(),
			"session":     sess,
			"events":      events,
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", sessID+".nex.json"))
		writeJSON(w, http.StatusOK, bundle)
		return
	case "":
		switch r.Method {
		case http.MethodGet:
			sess, err := s.store.GetSession(r.Context(), sessID)
			if err != nil {
				writeErr(w, http.StatusNotFound, err)
				return
			}
			writeJSON(w, http.StatusOK, sess)
		case http.MethodPatch, http.MethodPut:
			sess, err := s.store.GetSession(r.Context(), sessID)
			if err != nil {
				writeErr(w, http.StatusNotFound, err)
				return
			}
			var patch struct {
				Title          *string `json:"title"`
				PermissionMode *string `json:"permission_mode"`
				AcpMode        *string `json:"acp_mode"`
				ProviderID     *string `json:"provider_id"`
				ModelID        *string `json:"model_id"`
				ThinkingEffort *string `json:"thinking_effort"`
			}
			if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			if patch.Title != nil && strings.TrimSpace(*patch.Title) != "" {
				sess.Title = strings.TrimSpace(*patch.Title)
				s.markSessionTitleFinalized(sessID)
			}
			if patch.PermissionMode != nil {
				mode := strings.TrimSpace(*patch.PermissionMode)
				if mode != "" {
					if !validSessionMode(sess.ProviderID, mode) {
						writeErr(w, http.StatusBadRequest, fmt.Errorf("unsupported permission_mode %q", mode))
						return
					}
					sess.PermissionMode = mode
				}
			}
			if patch.AcpMode != nil {
				mode := strings.TrimSpace(*patch.AcpMode)
				if mode != "" {
					if !strings.HasPrefix(sess.ProviderID, "acp:") {
						writeErr(w, http.StatusBadRequest, fmt.Errorf("acp_mode is only supported for ACP sessions"))
						return
					}
					if !validACPModeToken(mode) {
						writeErr(w, http.StatusBadRequest, fmt.Errorf("unsupported acp_mode %q", mode))
						return
					}
				}
				sess.AcpMode = mode
			}
			if patch.ProviderID != nil && *patch.ProviderID != "" {
				sess.ProviderID = *patch.ProviderID
			}
			if patch.ModelID != nil && *patch.ModelID != "" {
				sess.ModelID = *patch.ModelID
			}
			if patch.ThinkingEffort != nil && strings.TrimSpace(*patch.ThinkingEffort) != "" {
				sess.ThinkingEffort = strings.TrimSpace(*patch.ThinkingEffort)
			}
			updated, err := s.store.CreateOrUpdateSession(r.Context(), *sess)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			if patch.PermissionMode != nil && strings.TrimSpace(*patch.PermissionMode) != "" {
				s.forwardSessionConfig(r.Context(), updated.RunnerID, updated.ID, updated.PermissionMode)
			}
			writeJSON(w, http.StatusOK, updated)
		case http.MethodDelete:
			if err := s.store.DeleteActiveSession(r.Context(), sessID); err != nil {
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "session_id": sessID})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}

	case "events":
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		beforeSeq, _ := strconv.ParseUint(r.URL.Query().Get("before_seq"), 10, 64)
		var (
			evs     []store.SessionEvent
			hasMore bool
			err     error
		)
		if limit > 0 || beforeSeq > 0 {
			if limit <= 0 {
				limit = 300
			}
			if limit > 2000 {
				limit = 2000
			}
			evs, hasMore, err = s.store.ListSessionEventsPage(r.Context(), sessID, beforeSeq, limit)
		} else {
			after, _ := strconv.ParseUint(r.URL.Query().Get("after_seq"), 10, 64)
			evs, err = s.store.ListSessionEventsAfter(r.Context(), sessID, after)
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		stripClientUnusedEventPayloads(evs)
		if hasMore {
			w.Header().Set("X-Nex-Has-More", "true")
		}
		writeJSON(w, http.StatusOK, evs)

	case "telemetry":
		tels, err := s.store.ListSessionTelemetry(r.Context(), sessID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, tels)

	case "teamwork":
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		children, err := s.store.ListChildSessions(r.Context(), sessID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if children == nil {
			children = []store.SessionRecord{}
		}
		tasks, err := s.store.ListTeamTasks(r.Context(), sessID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		msgs, err := s.store.ListTeamMail(r.Context(), sessID, "", "", false)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"children": children,
			"tasks":    tasks,
			"messages": msgs,
		})

	case "detach":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		detached, err := s.store.DetachSession(r.Context(), sessID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeErr(w, http.StatusNotFound, errors.New("session not found"))
				return
			}
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "session": detached})

	case "archive":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		archivedRec, err := s.store.ArchiveSessionWithRecord(r.Context(), sessID)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"archived":   true,
			"session_id": sessID,
			"session":    archivedRec,
		})

	case "abort":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if _, err := s.store.GetSession(r.Context(), sessID); err != nil {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		finalized := s.abortSession(r.Context(), sessID, "", nil)
		writeJSON(w, http.StatusOK, map[string]any{"aborted": sessID, "finalized": finalized})

	case "steer":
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
			Text           string            `json:"text"`
			Images         []ai.ContentBlock `json:"images,omitempty"`
			ProviderID     string            `json:"provider_id,omitempty"`
			ModelID        string            `json:"model_id,omitempty"`
			ThinkingEffort ai.ThinkingEffort `json:"thinking_effort,omitempty"`
			PermissionMode string            `json:"permission_mode,omitempty"`
			ACPMode        string            `json:"acp_mode,omitempty"`
			WorkspacePath  string            `json:"workspace_path,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || (strings.TrimSpace(body.Text) == "" && len(body.Images) == 0) {
			writeErr(w, http.StatusBadRequest, errors.New("text or images is required"))
			return
		}
		if body.PermissionMode != "" && !validSessionMode(sess.ProviderID, body.PermissionMode) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("unsupported permission_mode %q", body.PermissionMode))
			return
		}
		if body.ACPMode != "" {
			if !strings.HasPrefix(sess.ProviderID, "acp:") {
				writeErr(w, http.StatusBadRequest, errors.New("acp_mode is only supported for ACP sessions"))
				return
			}
			if !validACPModeToken(body.ACPMode) {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("unsupported acp_mode %q", body.ACPMode))
				return
			}
			sess.AcpMode = body.ACPMode
			_, _ = s.store.CreateOrUpdateSession(r.Context(), *sess)
		} else if sess.AcpMode != "" {
			body.ACPMode = sess.AcpMode
		}
		runnerID := sess.RunnerID
		s.mu.RLock()
		rc := s.runners[runnerID]
		s.mu.RUnlock()
		if rc == nil {
			if err := s.ensureRunnerOnline(r.Context(), runnerID); err != nil {
				writeErr(w, http.StatusServiceUnavailable, errors.New(err.Error()))
				return
			}
			s.mu.RLock()
			rc = s.runners[runnerID]
			s.mu.RUnlock()
		}
		if rc == nil {
			writeErr(w, http.StatusServiceUnavailable, errors.New("target runner is offline: "+runnerID))
			return
		}
		if err := rc.waitReady(r.Context()); err != nil {
			writeErr(w, http.StatusServiceUnavailable, errors.New("target runner connection not ready"))
			return
		}
		env, _ := protocol.NewEnvelope(protocol.TypeSessionSteer, body)
		env.SessionID = sessID
		env.RunnerID = runnerID
		if sendErr := rc.sendJSON(r.Context(), env); sendErr != nil {
			writeErr(w, http.StatusBadGateway, sendErr)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"steered": sessID})

	case "fork":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			UpToSeq    uint64 `json:"up_to_seq"`
			BeforeSeq  uint64 `json:"before_seq"`
			Title      string `json:"title"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		upTo := body.UpToSeq
		excludeAll := false
		if body.BeforeSeq > 0 {
			if body.BeforeSeq <= 1 {
				excludeAll = true
			} else {
				upTo = body.BeforeSeq - 1
			}
		}
		res, err := s.store.ForkSessionMeta(r.Context(), sessID, upTo, excludeAll, strings.TrimSpace(body.Title))
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		forked := res.Session
		// Persist fork metadata & push history asynchronously to the target Runner so HTTP /fork
		// returns immediately; if a prompt arrives before background sync completes (or while the
		// Runner is offline), routeClientPrompt awaits/performs the sync before dispatching.
		if forked.RunnerID != "" {
			s.saveSessionForkMeta(r.Context(), forked.ID, sessionForkMeta{
				SourceSessionID: sessID,
				ForkAtTip:       res.IsAtTip,
			})
			s.triggerAsyncHistorySync(forked.RunnerID, forked.ID)
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"session":       forked,
			"copied_events": res.CopiedEvents,
		})

	case "export":
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		md, filename, err := s.store.ExportSessionMarkdown(r.Context(), sessID)
		if err != nil {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		if r.URL.Query().Get("format") == "json" {
			writeJSON(w, http.StatusOK, map[string]string{
				"filename": filename,
				"markdown": md,
			})
			return
		}
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		if r.URL.Query().Get("download") == "1" {
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(md))

	case "checkpoints":
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		sess, err := s.store.GetSession(r.Context(), sessID)
		if err != nil {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		if sess.RunnerID != "" {
			if env, eErr := protocol.NewEnvelope(protocol.TypeSessionRewind, protocol.SessionRewindPayload{
				Action:    "list",
				SessionID: sessID,
			}); eErr == nil {
				env.RunnerID = sess.RunnerID
				env.SessionID = sessID
				if reply, rErr := s.callRunnerRPC(r.Context(), sess.RunnerID, env, 8*time.Second); rErr == nil && reply.Type != protocol.TypeError {
					w.Header().Set("Content-Type", "application/json; charset=utf-8")
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(reply.Payload)
					return
				}
			}
		}
		cps, err := s.store.ListFileCheckpoints(r.Context(), sessID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if cps == nil {
			cps = []store.FileCheckpoint{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"checkpoints": cps})

	case "truncate":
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
			FromSeq uint64 `json:"from_seq"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.FromSeq == 0 {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("from_seq > 0 is required"))
			return
		}
		removed, err := s.store.TruncateSessionEventsFrom(r.Context(), sessID, body.FromSeq)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		// Mirror truncated history to the target Runner asynchronously (and lazily on next prompt if offline).
		if sess.RunnerID != "" {
			s.triggerAsyncHistorySync(sess.RunnerID, sessID)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"removed":  removed,
			"from_seq": body.FromSeq,
		})

	case "rewind":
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
			BeforeSeq uint64 `json:"before_seq"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if sess.RunnerID != "" {
			if env, eErr := protocol.NewEnvelope(protocol.TypeSessionRewind, protocol.SessionRewindPayload{
				Action:    "rewind",
				SessionID: sessID,
				BeforeSeq: body.BeforeSeq,
			}); eErr == nil {
				env.RunnerID = sess.RunnerID
				env.SessionID = sessID
				if reply, rErr := s.callRunnerRPC(r.Context(), sess.RunnerID, env, 15*time.Second); rErr == nil {
					if reply.Type == protocol.TypeError {
						w.Header().Set("Content-Type", "application/json; charset=utf-8")
						w.WriteHeader(http.StatusBadRequest)
						_, _ = w.Write(reply.Payload)
						return
					}
					w.Header().Set("Content-Type", "application/json; charset=utf-8")
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(reply.Payload)
					return
				}
			}
		}
		res, err := s.store.RewindSessionFiles(r.Context(), sessID, body.BeforeSeq)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, res)

	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *Server) handleSessionSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query().Get("q")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	hits, err := s.store.SearchSessions(r.Context(), q, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if hits == nil {
		hits = []store.SessionSearchHit{}
	}
	writeJSON(w, http.StatusOK, hits)
}

func (s *Server) handleArchives(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		list, err := s.store.ListArchivedSessions(r.Context(), limit, offset)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
	case http.MethodDelete:
		deleted, err := s.store.DeleteAllArchivedSessionsPermanently(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": deleted})
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleArchiveSubroutes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/archives/")
	sessID, action, _ := strings.Cut(rest, "/")
	if sessID == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	switch {
	case action == "events" && r.Method == http.MethodGet:
		evs, err := s.store.GetArchivedSessionEvents(r.Context(), sessID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, evs)

	case action == "unarchive" && r.Method == http.MethodPost:
		if err := s.store.UnarchiveSession(r.Context(), sessID); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"unarchived": true, "session_id": sessID})

	case action == "" && r.Method == http.MethodDelete:
		if err := s.store.DeleteArchivedSessionPermanently(r.Context(), sessID); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "session_id": sessID})

	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *Server) handleBlobs(w http.ResponseWriter, r *http.Request) {
	hash := strings.TrimPrefix(r.URL.Path, "/api/v1/blobs/")
	hash = strings.TrimPrefix(hash, "sha256:")
	if hash == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	data, mime, err := s.store.GetBlob(r.Context(), hash)
	if err != nil {
		// On-demand pull from online Runner if blob originated on Runner!
		data, mime, err = s.FetchBlobFromAnyRunner(r.Context(), hash)
		if err != nil {
			writeErr(w, http.StatusNotFound, err)
			return
		}
	}
	if mime == "" {
		mime = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", mime)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	runnerID := r.URL.Query().Get("runner_id")
	winStr := r.URL.Query().Get("window")
	if winStr == "" {
		winStr = string(store.WindowToday)
	}
	tzName := r.URL.Query().Get("tz")
	loc := time.Local
	if tzName != "" {
		if parsedLoc, err := time.LoadLocation(tzName); err == nil {
			loc = parsedLoc
		}
	}
	sum, err := s.store.QueryUsageSummary(r.Context(), runnerID, store.UsageWindow(winStr), time.Now(), loc)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, sum)
}

func (s *Server) handleAgentProfiles(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := s.store.ListAgentProfiles(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
	case http.MethodPost, http.MethodPut:
		var p store.AgentProfile
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if err := s.store.UpsertAgentProfile(r.Context(), p); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		s.BroadcastConfigSync(r.Context())
		writeJSON(w, http.StatusOK, p)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleSkills(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := s.store.ListSkills(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
	case http.MethodPost, http.MethodPut:
		var sk store.SkillRecord
		if err := json.NewDecoder(r.Body).Decode(&sk); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if err := s.store.UpsertSkill(r.Context(), sk); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		s.BroadcastConfigSync(r.Context())
		writeJSON(w, http.StatusOK, sk)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) handlePlugins(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := s.store.ListPlugins(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
	case http.MethodPost, http.MethodPut:
		var pl store.PluginRecord
		if err := json.NewDecoder(r.Body).Decode(&pl); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if pl.SourceTS != "" {
			js, hash, err := TranspilePluginTS(pl.SourceTS)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			pl.CompiledJS = js
			pl.CompiledJSHash = hash
		}
		if err := s.store.UpsertPlugin(r.Context(), pl); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		s.BroadcastConfigSync(r.Context())
		writeJSON(w, http.StatusOK, pl)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleMCPServers(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := s.store.ListMCPServers(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
	case http.MethodPost, http.MethodPut:
		var m store.MCPServerRecord
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if err := s.store.UpsertMCPServer(r.Context(), m); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		s.BroadcastConfigSync(r.Context())
		writeJSON(w, http.StatusOK, m)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleCronJobs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		runnerID := r.URL.Query().Get("runner_id")
		list, err := s.store.ListCronJobs(r.Context(), runnerID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
	case http.MethodPost, http.MethodPut:
		var j store.CronJobRecord
		if err := json.NewDecoder(r.Body).Decode(&j); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if strings.TrimSpace(j.RunnerID) == "" {
			j.RunnerID = s.firstOnlineRunnerID()
		}
		saved, err := s.store.UpsertCronJob(r.Context(), j)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		s.BroadcastConfigSync(r.Context())
		writeJSON(w, http.StatusOK, saved)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleCronDelete(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/cron/")
	rest = strings.Trim(rest, "/")
	if rest == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	parts := strings.Split(rest, "/")
	id := parts[0]
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}

	if action == "run" && r.Method == http.MethodPost {
		jobs, err := s.store.ListCronJobs(r.Context(), "")
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		var found *store.CronJobRecord
		for i := range jobs {
			if jobs[i].ID == id {
				found = &jobs[i]
				break
			}
		}
		if found == nil {
			writeErr(w, http.StatusNotFound, fmt.Errorf("cron job %q not found", id))
			return
		}
		targetRunner := strings.TrimSpace(found.RunnerID)
		if targetRunner == "" {
			targetRunner = s.firstOnlineRunnerID()
		}
		if targetRunner == "" || !s.isRunnerOnline(targetRunner) {
			writeErr(w, http.StatusBadGateway, fmt.Errorf("runner %q is offline", targetRunner))
			return
		}
		env, err := protocol.NewEnvelope(protocol.TypeCronRunNow, protocol.CronRunNowPayload{Job: *found})
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		env.RunnerID = targetRunner
		if _, err := s.callRunnerRPC(r.Context(), targetRunner, env, 15*time.Second); err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "job_id": id, "runner_id": targetRunner})
		return
	}

	if action == "" && r.Method == http.MethodDelete {
		if err := s.store.DeleteCronJob(r.Context(), id); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		s.BroadcastConfigSync(r.Context())
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
		return
	}
	w.WriteHeader(http.StatusMethodNotAllowed)
}

func (s *Server) deleteRegistryHandler(w http.ResponseWriter, r *http.Request, prefix, table, col string) {
	if r.Method != http.MethodDelete {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	key := strings.TrimPrefix(r.URL.Path, prefix)
	if err := s.store.DeleteResourceByName(r.Context(), table, col, key); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.BroadcastConfigSync(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleProviderDelete(w http.ResponseWriter, r *http.Request) {
	s.deleteRegistryHandler(w, r, "/api/v1/providers/", "providers", "id")
}
func (s *Server) handleModelDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/models/")
	if id == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	provID := r.URL.Query().Get("provider_id")
	if err := s.store.DeleteModel(r.Context(), provID, id); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.BroadcastConfigSync(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}
func (s *Server) handleAgentDelete(w http.ResponseWriter, r *http.Request) {
	s.deleteRegistryHandler(w, r, "/api/v1/agents/", "agent_profiles", "slug")
}
func (s *Server) handleSkillDelete(w http.ResponseWriter, r *http.Request) {
	s.deleteRegistryHandler(w, r, "/api/v1/skills/", "skills_registry", "name")
}
func (s *Server) handlePluginDelete(w http.ResponseWriter, r *http.Request) {
	s.deleteRegistryHandler(w, r, "/api/v1/plugins/", "plugins_registry", "name")
}
func (s *Server) handleMCPDelete(w http.ResponseWriter, r *http.Request) {
	s.deleteRegistryHandler(w, r, "/api/v1/mcp/", "mcp_servers", "name")
}

type memoryRecordWithVitality struct {
	store.MemoryRecord
	Vitality float64 `json:"vitality"`
}

func (s *Server) handleMemories(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		ws := strings.TrimSpace(r.URL.Query().Get("workspace_path"))
		pk := strings.TrimSpace(r.URL.Query().Get("project_key"))
		statusParam := strings.TrimSpace(r.URL.Query().Get("status"))
		query := strings.TrimSpace(r.URL.Query().Get("q"))
		scope := strings.TrimSpace(r.URL.Query().Get("scope"))

		prefs, _ := s.store.GetUserPreferences(r.Context())
		vCfg := memory.DefaultVitalityConfig()
		vCfg.ArchiveRetentionDays = prefs.MemoryArchiveRetentionDays
		now := time.Now()

		var list []store.MemoryRecord
		var err error
		if query != "" {
			ret := memory.NewFTSRetriever(s.store, vCfg)
			includeDormant := statusParam == "" || statusParam == "all" || statusParam == store.MemoryStatusDormant
			includeArchived := statusParam == "all" || statusParam == store.MemoryStatusArchived || statusParam == store.MemoryStatusSuperseded
			hits, sErr := ret.Search(r.Context(), memory.QueryOptions{
				WorkspacePath:   ws,
				ProjectKey:      pk,
				Query:           query,
				IncludeDormant:  includeDormant,
				IncludeArchived: includeArchived,
				Limit:           100,
			})
			err = sErr
			for _, h := range hits {
				if scope != "" && h.Record.Scope != scope {
					continue
				}
				if statusParam != "" && statusParam != "all" && h.Record.Status != statusParam {
					continue
				}
				list = append(list, h.Record)
			}
		} else {
			filter := store.MemoryListFilter{
				WorkspacePath: ws,
				ProjectKey:    pk,
				Scope:         scope,
			}
			switch statusParam {
			case "", "all":
				filter.IncludeAll = true
			case store.MemoryStatusArchived:
				filter.Statuses = []string{store.MemoryStatusArchived, store.MemoryStatusSuperseded}
			default:
				filter.Statuses = []string{statusParam}
			}
			list, err = s.store.ListMemoriesFiltered(r.Context(), filter)
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		out := make([]memoryRecordWithVitality, 0, len(list))
		for _, m := range list {
			out = append(out, memoryRecordWithVitality{
				MemoryRecord: m,
				Vitality:     memory.ComputeVitality(m, now, vCfg),
			})
		}
		writeJSON(w, http.StatusOK, out)

	case http.MethodPost, http.MethodPut:
		var req struct {
			store.MemoryRecord
			SupersedeID string `json:"supersede_id,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if strings.TrimSpace(req.Title) == "" || strings.TrimSpace(req.Content) == "" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("title and content are required"))
			return
		}
		if tools.ContainsSecretLikeMaterial(req.Title) || tools.ContainsSecretLikeMaterial(req.Content) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("refused to save memory: content appears to contain a secret, API key, or private key"))
			return
		}
		var (
			saved store.MemoryRecord
			delta []store.MemoryRecord
			err   error
		)
		if strings.TrimSpace(req.SupersedeID) != "" {
			var oldRec *store.MemoryRecord
			saved, oldRec, err = s.store.UpsertMemoryAndSupersede(r.Context(), req.MemoryRecord, req.SupersedeID, "contradicted")
			if err == nil {
				delta = append(delta, saved)
				if oldRec != nil {
					delta = append(delta, *oldRec)
				}
			}
		} else {
			saved, err = s.store.UpsertMemory(r.Context(), req.MemoryRecord)
			if err == nil {
				delta = append(delta, saved)
			}
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		s.broadcastMemoryDelta(r.Context(), delta)
		writeJSON(w, http.StatusOK, saved)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleWorkflows(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := s.store.ListWorkflows(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
	case http.MethodPost, http.MethodPut:
		var rec store.WorkflowRecord
		if err := json.NewDecoder(r.Body).Decode(&rec); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if strings.TrimSpace(rec.Name) == "" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("workflow name is required"))
			return
		}
		saved, err := s.store.UpsertWorkflow(r.Context(), rec)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		s.BroadcastConfigSync(r.Context())
		writeJSON(w, http.StatusOK, saved)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleWorkflowDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/workflows/")
	id = strings.Trim(id, "/")
	if id == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("workflow id is required"))
		return
	}
	if err := s.store.DeleteWorkflow(r.Context(), id); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.BroadcastConfigSync(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

func (s *Server) handleMemorySubroutes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/memories/")
	rest = strings.Trim(rest, "/")
	if rest == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	parts := strings.Split(rest, "/")
	id := parts[0]
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}

	switch {
	case action == "restore" && r.Method == http.MethodPost:
		restored, err := s.store.RestoreMemory(r.Context(), id)
		if err != nil {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		s.broadcastMemoryDelta(r.Context(), []store.MemoryRecord{*restored})
		writeJSON(w, http.StatusOK, restored)

	case action == "pin" && r.Method == http.MethodPost:
		var body struct {
			Pinned *bool `json:"pinned"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		cur, err := s.store.GetMemory(r.Context(), id)
		if err != nil {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		nextPinned := !cur.Pinned
		if body.Pinned != nil {
			nextPinned = *body.Pinned
		}
		updated, err := s.store.SetMemoryPinned(r.Context(), id, nextPinned)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		s.broadcastMemoryDelta(r.Context(), []store.MemoryRecord{*updated})
		writeJSON(w, http.StatusOK, updated)

	case action == "" && r.Method == http.MethodDelete:
		hard := r.URL.Query().Get("hard") == "true" || r.URL.Query().Get("hard") == "1"
		existed, err := s.store.SoftDeleteMemory(r.Context(), id, hard)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if !existed {
			writeErr(w, http.StatusNotFound, fmt.Errorf("memory %s not found", id))
			return
		}
		if rec, gErr := s.store.GetMemoryRaw(r.Context(), id); gErr == nil && rec != nil {
			s.broadcastMemoryDelta(r.Context(), []store.MemoryRecord{*rec})
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": id, "hard": hard})

	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}
