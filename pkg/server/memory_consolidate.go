package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/memory"
	"github.com/nex-harness/nex/pkg/store"
)

type memoryConsolidateRequest struct {
	ProviderID string `json:"provider_id,omitempty"`
	ModelID    string `json:"model_id,omitempty"`
	ScopeKey   string `json:"scope_key,omitempty"` // Optional: "global" or specific project_key; empty consolidates all eligible shards
}

type memoryConsolidateResponse struct {
	BeforeCount int                  `json:"before_count"`
	AfterCount  int                  `json:"after_count"`
	Summary     string               `json:"summary"`
	Memories    []store.MemoryRecord `json:"memories"`
	LogIDs      []string             `json:"log_ids,omitempty"`
	AppliedOps  int                  `json:"applied_ops"`
}

type dreamPatchResult struct {
	Category string   `json:"category,omitempty"`
	Title    string   `json:"title,omitempty"`
	Content  string   `json:"content,omitempty"`
	Anchors  []string `json:"anchors,omitempty"`
	TTLDays  int      `json:"ttl_days,omitempty"`
}

type dreamPatchOp struct {
	Op           string            `json:"op"` // "merge" | "supersede" | "archive" | "promote_hint"
	ID           string            `json:"id,omitempty"`
	OldID        string            `json:"old_id,omitempty"`
	SourceIDs    []string          `json:"source_ids,omitempty"`
	Reason       string            `json:"reason,omitempty"`
	Result       *dreamPatchResult `json:"result,omitempty"`
	CreatedID    string            `json:"created_id,omitempty"` // Recorded after execution for Undo
}

type llmConsolidatePayload struct {
	Summary  string               `json:"summary"`
	Ops      []dreamPatchOp       `json:"ops,omitempty"`
	Memories []store.MemoryRecord `json:"memories,omitempty"` // Legacy fallback
}

type dreamScopeState struct {
	LastDreamAt       int64 `json:"last_dream_at"`
	LastDreamRevision int64 `json:"last_dream_revision"`
}

var dreamRunMu sync.Mutex

func (s *Server) handleMemoryConsolidate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req memoryConsolidateRequest
	_ = json.NewDecoder(r.Body).Decode(&req)

	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()

	// Run zero-LLM aging sweep first so obviously expired/noisy memories are already handled.
	prefs, _ := s.store.GetUserPreferences(ctx)
	vCfg := memory.DefaultVitalityConfig()
	vCfg.ArchiveRetentionDays = prefs.MemoryArchiveRetentionDays
	if sweepRep, sErr := memory.RunSweep(ctx, s.store, time.Now(), vCfg); sErr == nil && len(sweepRep.ChangedRecords) > 0 {
		s.broadcastMemoryDelta(ctx, sweepRep.ChangedRecords)
	}

	existing, err := s.store.ListMemoriesFiltered(ctx, store.MemoryListFilter{
		Statuses: []string{store.MemoryStatusActive, store.MemoryStatusDormant},
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if len(existing) < 2 {
		writeJSON(w, http.StatusOK, memoryConsolidateResponse{
			BeforeCount: len(existing),
			AfterCount:  len(existing),
			Summary:     "At least 2 memories are needed before consolidation.",
			Memories:    existing,
		})
		return
	}

	prov, modelID, err := s.resolveMemoryModel(ctx, req.ProviderID, req.ModelID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	res, err := s.runShardedMemoryConsolidation(ctx, prov, modelID, existing, "manual", strings.TrimSpace(req.ScopeKey))
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleMemorySweep(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	prefs, _ := s.store.GetUserPreferences(ctx)
	vCfg := memory.DefaultVitalityConfig()
	vCfg.ArchiveRetentionDays = prefs.MemoryArchiveRetentionDays
	rep, err := memory.RunSweep(ctx, s.store, time.Now(), vCfg)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if len(rep.ChangedRecords) > 0 {
		s.broadcastMemoryDelta(ctx, rep.ChangedRecords)
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleMemoryConsolidationLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	logs, err := s.store.ListConsolidationLogs(r.Context(), 30)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, logs)
}

func (s *Server) handleMemoryConsolidationUndo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/memories/consolidations/")
	path = strings.TrimSuffix(path, "/undo")
	logID := strings.Trim(path, "/")
	if logID == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("consolidation log id is required"))
		return
	}
	restored, err := s.UndoMemoryConsolidation(r.Context(), logID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"reverted":       true,
		"log_id":         logID,
		"restored_count": len(restored),
	})
}

// UndoMemoryConsolidation reverts a prior Dream consolidation batch using its stored snapshot_before.
func (s *Server) UndoMemoryConsolidation(ctx context.Context, logID string) ([]store.MemoryRecord, error) {
	logRec, err := s.store.GetConsolidationLog(ctx, logID)
	if err != nil {
		return nil, fmt.Errorf("consolidation log not found: %w", err)
	}
	if logRec.RevertedAt > 0 {
		return nil, fmt.Errorf("consolidation batch %s has already been reverted", logID)
	}
	var before []store.MemoryRecord
	if err := json.Unmarshal([]byte(logRec.SnapshotBefore), &before); err != nil {
		return nil, fmt.Errorf("corrupt snapshot_before: %w", err)
	}
	var ops []dreamPatchOp
	_ = json.Unmarshal([]byte(logRec.OpsJSON), &ops)
	var createdIDs []string
	for _, op := range ops {
		if strings.TrimSpace(op.CreatedID) != "" {
			createdIDs = append(createdIDs, op.CreatedID)
		}
	}

	changed, err := s.store.RestoreMemorySnapshots(ctx, before, createdIDs)
	if err != nil {
		return nil, err
	}
	if err := s.store.MarkConsolidationLogReverted(ctx, logID, time.Now().UnixMilli()); err != nil {
		return nil, err
	}
	if len(changed) > 0 {
		s.broadcastMemoryDelta(ctx, changed)
	}
	return changed, nil
}

// runMemoryMaintenanceTick is invoked periodically by the Server's 15-minute maintenance loop.
// 1. Always runs zero-LLM rule-based aging sweep (TTL, active->dormant, dormant->archived, tombstone GC).
// 2. When MemoryAutoDream is enabled, silently runs sharded Patch Dream for scopes that crossed activity/staleness thresholds.
func (s *Server) runMemoryMaintenanceTick(ctx context.Context, now time.Time) {
	if s == nil || s.store == nil {
		return
	}
	prefs, err := s.store.GetUserPreferences(ctx)
	if err != nil {
		return
	}
	vCfg := memory.DefaultVitalityConfig()
	vCfg.ArchiveRetentionDays = prefs.MemoryArchiveRetentionDays
	if rep, sErr := memory.RunSweep(ctx, s.store, now, vCfg); sErr == nil && len(rep.ChangedRecords) > 0 {
		s.broadcastMemoryDelta(ctx, rep.ChangedRecords)
	}

	if !prefs.MemoryAutoDream {
		return
	}
	if !dreamRunMu.TryLock() {
		return
	}
	defer dreamRunMu.Unlock()

	all, err := s.store.ListMemoriesFiltered(ctx, store.MemoryListFilter{
		Statuses: []string{store.MemoryStatusActive, store.MemoryStatusDormant},
	})
	if err != nil || len(all) < 4 {
		return
	}

	shards := shardMemoriesByScope(all)
	stateMap := s.loadDreamScopeStates(ctx)
	nowMs := now.UnixMilli()
	const cooldownMs = int64(24 * time.Hour / time.Millisecond)
	const weeklyMs = int64(7 * 24 * time.Hour / time.Millisecond)

	var eligibleScopes []string
	for scopeKey, shard := range shards {
		if len(shard) < 2 {
			continue
		}
		st := stateMap[scopeKey]
		if st.LastDreamAt > 0 && nowMs-st.LastDreamAt < cooldownMs {
			continue
		}
		changedSince := 0
		staleCount := 0
		activeCount := 0
		for _, m := range shard {
			if m.Status == store.MemoryStatusActive {
				activeCount++
			}
			if m.Revision > st.LastDreamRevision {
				changedSince++
			}
			if m.StaleReason != "" {
				staleCount++
			}
		}
		shouldRun := changedSince >= 8 || staleCount >= 3 || (activeCount >= 40 && (st.LastDreamAt == 0 || nowMs-st.LastDreamAt >= weeklyMs))
		if shouldRun {
			eligibleScopes = append(eligibleScopes, scopeKey)
		}
	}
	if len(eligibleScopes) == 0 {
		return
	}
	sort.Strings(eligibleScopes)

	prov, modelID, pErr := s.resolveMemoryModel(ctx, prefs.MemoryProviderID, prefs.MemoryModelID)
	if pErr != nil || prov == nil {
		return
	}
	// Cap silent runs to at most 2 scopes per 15-minute tick to bound background cost.
	if len(eligibleScopes) > 2 {
		eligibleScopes = eligibleScopes[:2]
	}
	for _, scopeKey := range eligibleScopes {
		runCtx, cancel := context.WithTimeout(ctx, 75*time.Second)
		_, _, _, _ = s.runShardDream(runCtx, prov, modelID, scopeKey, shards[scopeKey], "auto")
		cancel()
		maxRev, _ := s.store.GetMaxMemoryRevision(ctx)
		stateMap[scopeKey] = dreamScopeState{
			LastDreamAt:       nowMs,
			LastDreamRevision: maxRev,
		}
	}
	s.saveDreamScopeStates(ctx, stateMap)
}

func (s *Server) loadDreamScopeStates(ctx context.Context) map[string]dreamScopeState {
	out := make(map[string]dreamScopeState)
	if raw, err := s.store.GetKVSetting(ctx, "memory_dream_scope_states"); err == nil && strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func (s *Server) saveDreamScopeStates(ctx context.Context, m map[string]dreamScopeState) {
	if b, err := json.Marshal(m); err == nil {
		_ = s.store.SetKVSetting(ctx, "memory_dream_scope_states", string(b))
	}
}

func shardMemoriesByScope(records []store.MemoryRecord) map[string][]store.MemoryRecord {
	shards := make(map[string][]store.MemoryRecord)
	for _, m := range records {
		key := "global"
		if m.Scope == "project" {
			key = strings.TrimSpace(m.ProjectKey)
			if key == "" {
				key = store.NormalizePathProjectKey(m.WorkspacePath)
			}
			if key == "" {
				key = "project:default"
			}
		}
		shards[key] = append(shards[key], m)
	}
	return shards
}

func (s *Server) resolveMemoryModel(ctx context.Context, reqProvID, reqModelID string) (ai.Provider, string, error) {
	prefs, _ := s.store.GetUserPreferences(ctx)
	provID := strings.TrimSpace(reqProvID)
	modelID := strings.TrimSpace(reqModelID)
	if provID == "" {
		provID = strings.TrimSpace(prefs.MemoryProviderID)
	}
	if modelID == "" {
		modelID = strings.TrimSpace(prefs.MemoryModelID)
	}

	provs, err := s.store.ListProviders(ctx)
	if err != nil {
		return nil, "", err
	}
	enabledByID := make(map[string]*store.ProviderRecord, len(provs))
	for i := range provs {
		if provs[i].Enabled {
			enabledByID[provs[i].ID] = &provs[i]
		}
	}

	// When no dedicated memory model is configured, prefer the most recently active non-ACP session's
	// provider/model (if still enabled), so background consolidation tracks the user's primary model.
	if provID == "" && modelID == "" {
		if sessions, sErr := s.store.ListSessions(ctx, "", false); sErr == nil {
			for _, sess := range sessions {
				sp := strings.TrimSpace(sess.ProviderID)
				sm := strings.TrimSpace(sess.ModelID)
				if sp == "" || sm == "" || strings.HasPrefix(sp, "acp:") {
					continue
				}
				if _, ok := enabledByID[sp]; ok {
					provID = sp
					modelID = sm
					break
				}
			}
		}
	}

	var chosen *store.ProviderRecord
	if provID != "" {
		for i := range provs {
			if provs[i].ID == provID {
				chosen = &provs[i]
				break
			}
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
			if provs[i].Enabled {
				if chosen == nil || (chosen.APIKey == "" && provs[i].APIKey != "") {
					chosen = &provs[i]
				}
			}
		}
	}
	if chosen == nil {
		return nil, "", fmt.Errorf("no enabled LLM provider configured for memory consolidation")
	}

	apiKey := chosen.APIKey
	if apiKey == "" {
		if chosen.Driver == ai.DriverAnthropic {
			apiKey = os.Getenv("ANTHROPIC_API_KEY")
		} else {
			apiKey = os.Getenv("OPENAI_API_KEY")
		}
	}

	if modelID == "" {
		mods, _ := s.store.ListModels(ctx, chosen.ID)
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
			modelID = "gpt-5-codex"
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
		return nil, "", err
	}
	return prov, modelID, nil
}

// runMemoryConsolidation preserves backward compatibility for callers/tests while using sharded Patch Dream 2.0.
func (s *Server) runMemoryConsolidation(ctx context.Context, prov ai.Provider, modelID string, existing []store.MemoryRecord) (memoryConsolidateResponse, error) {
	return s.runShardedMemoryConsolidation(ctx, prov, modelID, existing, "manual", "")
}

func (s *Server) runShardedMemoryConsolidation(ctx context.Context, prov ai.Provider, modelID string, existing []store.MemoryRecord, triggerSource, onlyScopeKey string) (memoryConsolidateResponse, error) {
	shards := shardMemoriesByScope(existing)
	keys := make([]string, 0, len(shards))
	for k := range shards {
		if onlyScopeKey != "" && k != onlyScopeKey {
			continue
		}
		if len(shards[k]) >= 2 {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)

	if len(keys) == 0 {
		return memoryConsolidateResponse{
			BeforeCount: len(existing),
			AfterCount:  len(existing),
			Summary:     "No memory scope has at least 2 entries to consolidate.",
			Memories:    existing,
		}, nil
	}

	var (
		summaries  []string
		logIDs     []string
		totalOps   int
		firstErr   error
	)
	for _, k := range keys {
		shardSummary, logID, opsApplied, err := s.runShardDream(ctx, prov, modelID, k, shards[k], triggerSource)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		totalOps += opsApplied
		if shardSummary != "" {
			summaries = append(summaries, shardSummary)
		}
		if logID != "" {
			logIDs = append(logIDs, logID)
		}
	}
	if firstErr != nil && totalOps == 0 && len(summaries) == 0 {
		return memoryConsolidateResponse{}, firstErr
	}

	afterActive, _ := s.store.ListMemories(ctx, "")
	summary := strings.Join(summaries, " ")
	if strings.TrimSpace(summary) == "" {
		summary = fmt.Sprintf("Consolidated %d -> %d active memories (%d ops).", len(existing), len(afterActive), totalOps)
	}
	return memoryConsolidateResponse{
		BeforeCount: len(existing),
		AfterCount:  len(afterActive),
		Summary:     summary,
		Memories:    afterActive,
		LogIDs:      logIDs,
		AppliedOps:  totalOps,
	}, nil
}

func (s *Server) runShardDream(ctx context.Context, prov ai.Provider, modelID, scopeKey string, shard []store.MemoryRecord, triggerSource string) (summary string, logID string, appliedOps int, err error) {
	// Limit each shard LLM payload to at most 50 entries (active first, then recent dormant).
	sorted := make([]store.MemoryRecord, len(shard))
	copy(sorted, shard)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Status != sorted[j].Status {
			return sorted[i].Status == store.MemoryStatusActive
		}
		return sorted[i].UpdatedAt > sorted[j].UpdatedAt
	})
	if len(sorted) > 50 {
		sorted = sorted[:50]
	}

	// Build compact, informative input for LLM including vitality & usage signals.
	type dreamInputItem struct {
		ID             string   `json:"id"`
		Category       string   `json:"category"`
		Title          string   `json:"title"`
		Content        string   `json:"content"`
		Status         string   `json:"status"`
		Pinned         bool     `json:"pinned,omitempty"`
		Anchors        []string `json:"anchors,omitempty"`
		ExposureCount  int      `json:"exposure_count,omitempty"`
		HitCount       int      `json:"hit_count,omitempty"`
		ReinforceCount int      `json:"reinforce_count,omitempty"`
		StaleReason    string   `json:"stale_reason,omitempty"`
		UpdatedAt      int64    `json:"updated_at"`
	}
	items := make([]dreamInputItem, 0, len(sorted))
	byID := make(map[string]store.MemoryRecord, len(sorted))
	for _, m := range sorted {
		byID[m.ID] = m
		items = append(items, dreamInputItem{
			ID:             m.ID,
			Category:       m.Category,
			Title:          m.Title,
			Content:        m.Content,
			Status:         m.Status,
			Pinned:         m.Pinned,
			Anchors:        m.Anchors,
			ExposureCount:  m.ExposureCount,
			HitCount:       m.HitCount,
			ReinforceCount: m.ReinforceCount,
			StaleReason:    m.StaleReason,
			UpdatedAt:      m.UpdatedAt,
		})
	}
	inputJSON, _ := json.MarshalIndent(items, "", "  ")

	sysPrompt := "You are the Memory Consolidation (Dream 2.0) engine for a software engineering agent.\n" +
		"You are given memories from a SINGLE scope (" + scopeKey + ") along with usage/freshness metadata (`exposure_count`, `hit_count`, `reinforce_count`, `stale_reason`, `pinned`).\n" +
		"Output ONLY incremental patch operations (`ops`) — NEVER rewrite untouched memories.\n" +
		"Rules:\n" +
		"1. `merge`: Combine 2+ duplicate or overlapping memories into one concise self-contained memory. Reuse the most relevant/newest content, merge anchors, and keep language consistent.\n" +
		"2. `supersede`: When a newer memory contradicts an older one, replace `old_id` with a clean consolidated `result`.\n" +
		"3. `archive`: Archive low-value noise or obsolete entries, including: one-off debugging/grep/bundle investigation notes, ephemeral runtime/env-var/config snapshots (e.g. 'env var X is unset', local config JSON contents, or transient UI provider/model settings), generated internal provider/resource IDs, code trivia easily verified from the repo, expired facts, or secrets/credentials. NEVER archive `pinned: true` memories.\n" +
		"4. `promote_hint`: Flag highly reinforced, stable project conventions that belong in AGENTS.md.\n" +
		"5. If nothing needs changing, return `{\"summary\":\"No changes needed.\",\"ops\":[]}`.\n" +
		"Return ONLY valid JSON:\n" +
		`{"summary":"one-sentence summary","ops":[{"op":"merge","source_ids":["id1","id2"],"result":{"category":"preference|architecture|convention|fact","title":"...","content":"...","anchors":[]}},{"op":"supersede","old_id":"id1","reason":"...","result":{"category":"...","title":"...","content":"..."}},{"op":"archive","id":"id3","reason":"..."}]}`

	stream, err := prov.Stream(ctx, &ai.StreamRequest{
		Model:           modelID,
		SystemPrompt:    sysPrompt,
		Messages:        []ai.Message{ai.NewUserTextMessage("Analyze and produce patch ops for these memories:\n" + string(inputJSON))},
		MaxOutputTokens: 4096,
		ThinkingEffort:  "",
		SessionID:       "memory-dream-" + uuid.NewString(),
	})
	if err != nil {
		return "", "", 0, err
	}

	var raw strings.Builder
	for ev := range stream {
		if ev.Type == ai.StreamEventTextDelta {
			raw.WriteString(ev.TextDelta)
		} else if ev.Type == ai.StreamEventDone && ev.Message != nil && raw.Len() == 0 {
			raw.WriteString(ev.Message.PlainText())
		}
	}

	parsed, err := parseConsolidateJSON(raw.String())
	if err != nil {
		return "", "", 0, fmt.Errorf("failed to parse consolidation output: %w", err)
	}

	// Backward compatibility: if a legacy provider/test returned `memories` without `ops`, convert safely into patch ops.
	ops := parsed.Ops
	if len(ops) == 0 && parsed.Memories != nil {
		convOps, convErr := convertLegacyMemoriesToPatchOps(sorted, parsed.Memories)
		if convErr != nil {
			return "", "", 0, convErr
		}
		ops = convOps
	}
	if len(ops) == 0 {
		return strings.TrimSpace(parsed.Summary), "", 0, nil
	}

	// Safety guard: reject aggressive archive batches (> 40% of active non-pinned shard memories when >= 4 active).
	activeCount := 0
	for _, m := range sorted {
		if m.Status == store.MemoryStatusActive {
			activeCount++
		}
	}
	archiveOpCount := 0
	for _, op := range ops {
		if strings.ToLower(strings.TrimSpace(op.Op)) == "archive" {
			if orig, ok := byID[strings.TrimSpace(op.ID)]; ok && !orig.Pinned && orig.Status == store.MemoryStatusActive {
				archiveOpCount++
			}
		}
	}
	if triggerSource == "auto" && activeCount >= 4 && float64(archiveOpCount)/float64(activeCount) > 0.40 {
		return "", "", 0, fmt.Errorf("auto-dream aborted: archive ratio (%d/%d) exceeded 40%% safety threshold", archiveOpCount, activeCount)
	}

	// Apply ops with optimistic revision checks and record before-snapshots for one-click Undo.
	nowMs := time.Now().UnixMilli()
	var (
		beforeSnaps []store.MemoryRecord
		snappedIDs  = make(map[string]bool)
		executedOps []dreamPatchOp
		deltaRecs   []store.MemoryRecord
	)
	recordBefore := func(m store.MemoryRecord) {
		if !snappedIDs[m.ID] {
			snappedIDs[m.ID] = true
			beforeSnaps = append(beforeSnaps, m)
		}
	}

	for _, op := range ops {
		kind := strings.ToLower(strings.TrimSpace(op.Op))
		switch kind {
		case "merge":
			if op.Result == nil || len(op.SourceIDs) < 2 {
				continue
			}
			title := strings.TrimSpace(op.Result.Title)
			content := strings.TrimSpace(op.Result.Content)
			if title == "" || content == "" || tools.ContainsSecretLikeMaterial(title) || tools.ContainsSecretLikeMaterial(content) {
				continue
			}
			// Verify all sources exist and none changed concurrently (optimistic revision guard).
			var sources []store.MemoryRecord
			conflict := false
			for _, sid := range op.SourceIDs {
				orig, ok := byID[strings.TrimSpace(sid)]
				if !ok {
					conflict = true
					break
				}
				cur, gErr := s.store.GetMemory(ctx, orig.ID)
				if gErr != nil || cur == nil || cur.Revision != orig.Revision {
					conflict = true
					break
				}
				sources = append(sources, *cur)
			}
			if conflict || len(sources) < 2 {
				continue
			}

			// Pick surviving ID (prefer pinned or first source), aggregate counters and anchors, keep earliest CreatedAt.
			survivor := sources[0]
			for _, src := range sources[1:] {
				if src.Pinned && !survivor.Pinned {
					survivor = src
				}
			}
			merged := survivor
			merged.Title = title
			merged.Content = content
			if cat := strings.TrimSpace(op.Result.Category); cat != "" {
				merged.Category = cat
			}
			merged.Status = store.MemoryStatusActive
			merged.StaleReason = ""
			merged.Source = "dream"
			merged.LastVerifiedAt = nowMs
			var mergedAnchors []string
			mergedAnchors = append(mergedAnchors, op.Result.Anchors...)
			for _, src := range sources {
				recordBefore(src)
				if src.ID != survivor.ID {
					merged.HitCount += src.HitCount
					merged.ReinforceCount += src.ReinforceCount
					if src.CreatedAt > 0 && (merged.CreatedAt == 0 || src.CreatedAt < merged.CreatedAt) {
						merged.CreatedAt = src.CreatedAt
					}
					if src.LastHitAt > merged.LastHitAt {
						merged.LastHitAt = src.LastHitAt
					}
					if src.LastReinforcedAt > merged.LastReinforcedAt {
						merged.LastReinforcedAt = src.LastReinforcedAt
					}
					if src.Pinned {
						merged.Pinned = true
					}
				}
				mergedAnchors = append(mergedAnchors, src.Anchors...)
			}
			merged.Anchors = mergedAnchors
			if op.Result.TTLDays > 0 {
				merged.TTLExpiresAt = nowMs + int64(op.Result.TTLDays)*int64(24*time.Hour/time.Millisecond)
			}

			saved, uErr := s.store.UpsertMemory(ctx, merged)
			if uErr != nil {
				continue
			}
			deltaRecs = append(deltaRecs, saved)
			byID[saved.ID] = saved

			for _, src := range sources {
				if src.ID == survivor.ID {
					continue
				}
				src.Status = store.MemoryStatusSuperseded
				src.SupersededBy = saved.ID
				src.StaleReason = "merged"
				supSaved, sErr := s.store.UpsertMemory(ctx, src)
				if sErr == nil {
					deltaRecs = append(deltaRecs, supSaved)
					byID[supSaved.ID] = supSaved
				}
			}
			executedOps = append(executedOps, op)

		case "supersede":
			oldID := strings.TrimSpace(op.OldID)
			if oldID == "" {
				oldID = strings.TrimSpace(op.ID)
			}
			orig, ok := byID[oldID]
			if !ok || orig.Pinned || op.Result == nil {
				continue
			}
			title := strings.TrimSpace(op.Result.Title)
			content := strings.TrimSpace(op.Result.Content)
			if title == "" || content == "" || tools.ContainsSecretLikeMaterial(title) || tools.ContainsSecretLikeMaterial(content) {
				continue
			}
			cur, gErr := s.store.GetMemory(ctx, orig.ID)
			if gErr != nil || cur == nil || cur.Revision != orig.Revision {
				continue
			}
			recordBefore(*cur)
			newRec := store.MemoryRecord{
				Scope:          cur.Scope,
				WorkspacePath:  cur.WorkspacePath,
				ProjectKey:     cur.ProjectKey,
				Category:       cur.Category,
				Title:          title,
				Content:        content,
				Status:         store.MemoryStatusActive,
				Source:         "dream",
				Anchors:        op.Result.Anchors,
				LastVerifiedAt: nowMs,
			}
			if cat := strings.TrimSpace(op.Result.Category); cat != "" {
				newRec.Category = cat
			}
			if op.Result.TTLDays > 0 {
				newRec.TTLExpiresAt = nowMs + int64(op.Result.TTLDays)*int64(24*time.Hour/time.Millisecond)
			}
			savedNew, savedOld, uErr := s.store.UpsertMemoryAndSupersede(ctx, newRec, cur.ID, op.Reason)
			if uErr != nil {
				continue
			}
			deltaRecs = append(deltaRecs, savedNew)
			if savedOld != nil {
				deltaRecs = append(deltaRecs, *savedOld)
				byID[savedOld.ID] = *savedOld
			}
			op.CreatedID = savedNew.ID
			executedOps = append(executedOps, op)

		case "archive":
			targetID := strings.TrimSpace(op.ID)
			orig, ok := byID[targetID]
			if !ok || orig.Pinned {
				continue
			}
			cur, gErr := s.store.GetMemory(ctx, orig.ID)
			if gErr != nil || cur == nil || cur.Revision != orig.Revision {
				continue
			}
			recordBefore(*cur)
			reason := strings.TrimSpace(op.Reason)
			if reason == "" {
				reason = "dream_archived"
			}
			updated, okUpd, uErr := s.store.UpdateMemoryLifecycleStatus(ctx, cur.ID, store.MemoryStatusArchived, reason, cur.Revision, nowMs)
			if uErr != nil || !okUpd || updated == nil {
				continue
			}
			deltaRecs = append(deltaRecs, *updated)
			byID[updated.ID] = *updated
			executedOps = append(executedOps, op)

		case "promote_hint":
			// Non-destructive hint recorded in consolidation audit log for UI visibility.
			targetID := strings.TrimSpace(op.ID)
			if _, ok := byID[targetID]; ok {
				executedOps = append(executedOps, op)
			}
		}
	}

	if len(executedOps) == 0 {
		return strings.TrimSpace(parsed.Summary), "", 0, nil
	}

	opsBytes, _ := json.Marshal(executedOps)
	snapBytes, _ := json.Marshal(beforeSnaps)
	sum := strings.TrimSpace(parsed.Summary)
	if sum == "" {
		sum = fmt.Sprintf("Applied %d consolidation ops on %s.", len(executedOps), scopeKey)
	}
	logRec, _ := s.store.InsertConsolidationLog(ctx, store.MemoryConsolidationLog{
		ScopeKey:       scopeKey,
		TriggerSource:  triggerSource,
		Summary:        sum,
		OpsJSON:        string(opsBytes),
		SnapshotBefore: string(snapBytes),
		CreatedAt:      nowMs,
	})
	if len(deltaRecs) > 0 {
		s.broadcastMemoryDelta(ctx, deltaRecs)
	}
	return sum, logRec.ID, len(executedOps), nil
}

// convertLegacyMemoriesToPatchOps converts a legacy full-list response into safe incremental patch ops.
func convertLegacyMemoriesToPatchOps(existing, proposed []store.MemoryRecord) ([]dreamPatchOp, error) {
	cleaned := make([]store.MemoryRecord, 0, len(proposed))
	for _, m := range proposed {
		m.Title = strings.TrimSpace(m.Title)
		m.Content = strings.TrimSpace(m.Content)
		if m.Title == "" || m.Content == "" {
			continue
		}
		if tools.ContainsSecretLikeMaterial(m.Title) || tools.ContainsSecretLikeMaterial(m.Content) {
			continue
		}
		cleaned = append(cleaned, m)
	}
	if len(cleaned) == 0 && len(existing) > 0 {
		return nil, fmt.Errorf("consolidation produced 0 memories; aborted to protect existing records")
	}

	var ops []dreamPatchOp
	// If multiple existing memories collapsed into a single surviving ID, emit a merge op.
	if len(cleaned) == 1 && len(existing) >= 2 {
		c := cleaned[0]
		sourceIDs := make([]string, 0, len(existing))
		if strings.TrimSpace(c.ID) != "" {
			sourceIDs = append(sourceIDs, strings.TrimSpace(c.ID))
		}
		for _, ex := range existing {
			if ex.ID != strings.TrimSpace(c.ID) {
				sourceIDs = append(sourceIDs, ex.ID)
			}
		}
		ops = append(ops, dreamPatchOp{
			Op:        "merge",
			SourceIDs: sourceIDs,
			Result: &dreamPatchResult{
				Category: c.Category,
				Title:    c.Title,
				Content:  c.Content,
				Anchors:  c.Anchors,
			},
		})
		return ops, nil
	}

	proposedByID := make(map[string]store.MemoryRecord, len(cleaned))
	for _, c := range cleaned {
		if c.ID != "" {
			proposedByID[c.ID] = c
		}
	}
	for _, ex := range existing {
		if _, kept := proposedByID[ex.ID]; !kept && !ex.Pinned {
			ops = append(ops, dreamPatchOp{
				Op:     "archive",
				ID:     ex.ID,
				Reason: "consolidated_away",
			})
		}
	}
	return ops, nil
}

func parseConsolidateJSON(raw string) (*llmConsolidatePayload, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	s = strings.TrimSpace(s)

	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start < 0 || end <= start {
		return nil, fmt.Errorf("no JSON object found in response")
	}
	var out llmConsolidatePayload
	if err := json.Unmarshal([]byte(s[start:end+1]), &out); err != nil {
		return nil, err
	}
	return &out, nil
}
