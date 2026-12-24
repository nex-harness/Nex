package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/memory"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

const localMemorySettingsKVKey = "local_memory_settings_v2"

// runnerMemoryStore wraps Node's local SQLite store so any memory mutation or utility feedback
// replicates immediately to nex-server when online, or queues into memory_sync_outbox when offline.
type runnerMemoryStore struct {
	node *Node
}

func (r *runnerMemoryStore) ListMemories(ctx context.Context, workspacePath string) ([]store.MemoryRecord, error) {
	return r.node.store.ListMemories(ctx, workspacePath)
}

func (r *runnerMemoryStore) GetMemory(ctx context.Context, id string) (*store.MemoryRecord, error) {
	return r.node.store.GetMemory(ctx, id)
}

func (r *runnerMemoryStore) SearchMemories(ctx context.Context, workspacePath, query string, limit int) ([]store.MemoryRecord, error) {
	ret := memory.NewFTSRetriever(r.node.store, r.node.vitalityConfig(ctx))
	hits, err := ret.Search(ctx, memory.QueryOptions{
		WorkspacePath:  workspacePath,
		Query:          query,
		IncludeDormant: true,
		Limit:          limit,
	})
	if err != nil {
		return nil, err
	}
	out := make([]store.MemoryRecord, 0, len(hits))
	for _, h := range hits {
		out = append(out, h.Record)
	}
	return out, nil
}

func (r *runnerMemoryStore) sendOrQueueSync(ctx context.Context, memoryID, action string, payload protocol.MemorySyncPayload) {
	if r.node.IsOnline() {
		if env, err := protocol.NewEnvelope(protocol.TypeMemorySync, payload); err == nil {
			env.RunnerID = r.node.cfg.RunnerID
			if r.node.sendEnvelope(context.Background(), env) == nil {
				return
			}
		}
	}
	if raw, err := json.Marshal(payload); err == nil {
		_, _ = r.node.store.EnqueueMemoryOutbox(ctx, memoryID, action, string(raw))
	}
}

func (r *runnerMemoryStore) UpsertMemory(ctx context.Context, rec store.MemoryRecord) (store.MemoryRecord, error) {
	saved, err := r.node.store.UpsertMemory(ctx, rec)
	if err != nil {
		return saved, err
	}
	cp := saved
	r.sendOrQueueSync(ctx, saved.ID, "upsert", protocol.MemorySyncPayload{
		Action: "upsert",
		Record: &cp,
	})
	return saved, nil
}

func (r *runnerMemoryStore) UpsertMemoryAndSupersede(ctx context.Context, rec store.MemoryRecord, supersededID, reason string) (store.MemoryRecord, *store.MemoryRecord, error) {
	saved, oldRec, err := r.node.store.UpsertMemoryAndSupersede(ctx, rec, supersededID, reason)
	if err != nil {
		return saved, oldRec, err
	}
	cp := saved
	r.sendOrQueueSync(ctx, saved.ID, "upsert", protocol.MemorySyncPayload{
		Action:       "upsert",
		Record:       &cp,
		SupersededID: strings.TrimSpace(supersededID),
	})
	return saved, oldRec, nil
}

func (r *runnerMemoryStore) DeleteMemory(ctx context.Context, id string) error {
	_, err := r.SoftDeleteMemory(ctx, id, true)
	return err
}

func (r *runnerMemoryStore) SoftDeleteMemory(ctx context.Context, id string, hardTombstone bool) (bool, error) {
	existed, err := r.node.store.SoftDeleteMemory(ctx, id, hardTombstone)
	if err != nil || !existed {
		return existed, err
	}
	r.sendOrQueueSync(ctx, id, "delete", protocol.MemorySyncPayload{
		Action:     "delete",
		MemoryID:   id,
		HardDelete: hardTombstone,
	})
	return true, nil
}

func (r *runnerMemoryStore) RecordMemoryHit(ctx context.Context, id string, now int64) (*store.MemoryRecord, bool, error) {
	rec, reheated, err := r.node.store.RecordMemoryHit(ctx, id, now)
	if err != nil || rec == nil {
		return rec, reheated, err
	}
	r.sendOrQueueSync(ctx, rec.ID, "feedback", protocol.MemorySyncPayload{
		Action:       "feedback",
		FeedbackKind: "hit",
		MemoryID:     rec.ID,
	})
	return rec, reheated, nil
}

func (n *Node) vitalityConfig(ctx context.Context) memory.VitalityConfig {
	cfg := memory.DefaultVitalityConfig()
	mc := n.resolveMemoryConfig(ctx)
	if mc.ArchiveRetentionDays > 0 {
		cfg.ArchiveRetentionDays = mc.ArchiveRetentionDays
	}
	return cfg
}

// flushMemoryOutbox replays offline memory mutations queued while disconnected, then pulls newer Server deltas.
func (n *Node) flushMemoryOutbox(ctx context.Context) {
	items, err := n.store.ListMemoryOutbox(ctx, 200)
	if err == nil {
		for _, it := range items {
			var payload protocol.MemorySyncPayload
			if json.Unmarshal([]byte(it.Payload), &payload) != nil {
				_ = n.store.DeleteMemoryOutboxByID(ctx, it.ID)
				continue
			}
			env, eErr := protocol.NewEnvelope(protocol.TypeMemorySync, payload)
			if eErr != nil {
				continue
			}
			env.RunnerID = n.cfg.RunnerID
			if sendErr := n.sendEnvelope(ctx, env); sendErr != nil {
				return
			}
			_ = n.store.DeleteMemoryOutboxByID(ctx, it.ID)
		}
	}
	// Request any Server-side deltas newer than our local revision.
	maxRev, _ := n.store.GetMaxMemoryRevision(ctx)
	if env, err := protocol.NewEnvelope(protocol.TypeMemorySync, protocol.MemorySyncPayload{
		Action:        "pull_delta",
		SinceRevision: maxRev,
	}); err == nil {
		env.RunnerID = n.cfg.RunnerID
		_ = n.sendEnvelope(ctx, env)
	}
}

// formatMemoryPromptLines preserves compact progressive-disclosure behavior for direct callers and tests:
//   - Small memory banks (<= 6 items & <= 1500 content bytes): inline `[id] (scope/category) Title: Content`
//   - Larger memory banks: compact index `[id] (scope/category) Title`
func formatMemoryPromptLines(mems []store.MemoryRecord) []string {
	if len(mems) == 0 {
		return nil
	}
	totalContentBytes := 0
	for _, m := range mems {
		totalContentBytes += len(m.Content)
	}
	inlineMode := len(mems) <= 6 && totalContentBytes <= 1500

	out := make([]string, 0, len(mems))
	for _, m := range mems {
		if inlineMode {
			out = append(out, fmt.Sprintf("[%s] (%s/%s) %s: %s", m.ID, m.Scope, m.Category, m.Title, m.Content))
		} else {
			out = append(out, fmt.Sprintf("[%s] (%s/%s) %s", m.ID, m.Scope, m.Category, m.Title))
		}
	}
	return out
}

// formatMemoryPromptLinesTiered builds vitality-ranked tiered prompt lines:
//   - Tier 1 (up to 8 entries & <= 1500 content bytes): pinned & highest-vitality entries inlined for zero-turn recall.
//   - Tier 2 (up to 24 additional active entries): compact index `[id] (scope/category) Title` with `[verify:...]` stale badges.
//   - Explicit summary line if active entries overflowed or dormant memories exist (never silently dropped).
func formatMemoryPromptLinesTiered(active []store.MemoryRecord, dormantCount int, now time.Time, cfg memory.VitalityConfig) (lines []string, exposedIDs []string, needsRecallTool bool) {
	if len(active) == 0 && dormantCount == 0 {
		return nil, nil, false
	}
	if len(active) == 0 && dormantCount > 0 {
		return []string{fmt.Sprintf("%d dormant memories available via `memory_read(query=...)`.", dormantCount)}, nil, true
	}

	type ranked struct {
		rec      store.MemoryRecord
		vitality float64
	}
	list := make([]ranked, 0, len(active))
	for _, m := range active {
		list = append(list, ranked{rec: m, vitality: memory.ComputeVitality(m, now, cfg)})
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].rec.Pinned != list[j].rec.Pinned {
			return list[i].rec.Pinned
		}
		if list[i].vitality != list[j].vitality {
			return list[i].vitality > list[j].vitality
		}
		return list[i].rec.UpdatedAt > list[j].rec.UpdatedAt
	})

	const (
		maxInlineItems = 8
		maxInlineBytes = 1500
		maxIndexItems  = 24
	)

	inlineCount := 0
	inlineBytes := 0
	indexCount := 0
	omittedActive := 0

	for _, item := range list {
		m := item.rec
		badge := ""
		if m.Pinned {
			badge += " [pinned]"
		}
		if m.StaleReason != "" {
			badge += " [verify:" + m.StaleReason + "]"
		}
		if inlineCount < maxInlineItems && inlineBytes+len(m.Content) <= maxInlineBytes {
			lines = append(lines, fmt.Sprintf("[%s] (%s/%s)%s %s: %s", m.ID, m.Scope, m.Category, badge, m.Title, m.Content))
			exposedIDs = append(exposedIDs, m.ID)
			inlineCount++
			inlineBytes += len(m.Content)
		} else if indexCount < maxIndexItems {
			lines = append(lines, fmt.Sprintf("[%s] (%s/%s)%s %s", m.ID, m.Scope, m.Category, badge, m.Title))
			exposedIDs = append(exposedIDs, m.ID)
			indexCount++
			needsRecallTool = true
		} else {
			omittedActive++
			needsRecallTool = true
		}
	}

	if omittedActive > 0 || dormantCount > 0 {
		needsRecallTool = true
		var parts []string
		if omittedActive > 0 {
			parts = append(parts, fmt.Sprintf("+%d more active", omittedActive))
		}
		if dormantCount > 0 {
			parts = append(parts, fmt.Sprintf("+%d dormant", dormantCount))
		}
		lines = append(lines, fmt.Sprintf("... (%s memories searchable via `memory_read(query=...)`)", strings.Join(parts, ", ")))
	}
	return lines, exposedIDs, needsRecallTool
}

func (n *Node) resolveMemoryConfig(ctx context.Context) protocol.MemoryConfigSync {
	n.mu.Lock()
	cfg := n.memoryCfg
	synced := n.memoryCfgSynced
	n.mu.Unlock()
	if synced {
		return cfg
	}
	if raw, err := n.store.GetKVSetting(ctx, localMemorySettingsKVKey); err == nil && strings.TrimSpace(raw) != "" {
		var saved protocol.MemoryConfigSync
		if json.Unmarshal([]byte(raw), &saved) == nil {
			n.mu.Lock()
			n.memoryCfg = saved
			n.memoryCfgSynced = true
			n.mu.Unlock()
			return saved
		}
	}
	if prefs, err := n.store.GetUserPreferences(ctx); err == nil {
		return protocol.MemoryConfigSync{
			AutoExtract:          prefs.MemoryAutoExtract,
			AutoDream:            prefs.MemoryAutoDream,
			ArchiveRetentionDays: prefs.MemoryArchiveRetentionDays,
			ProviderID:           prefs.MemoryProviderID,
			ModelID:              prefs.MemoryModelID,
		}
	}
	return cfg
}

// checkWorkspaceAnchorsAsync periodically verifies anchored file paths in workDir (zero LLM cost).
func (n *Node) checkWorkspaceAnchorsAsync(workDir string) {
	ws := strings.TrimSpace(workDir)
	if ws == "" {
		return
	}
	n.mu.Lock()
	if n.anchorCheckAt == nil {
		n.anchorCheckAt = make(map[string]time.Time)
	}
	if last, ok := n.anchorCheckAt[ws]; ok && time.Since(last) < 6*time.Hour {
		n.mu.Unlock()
		return
	}
	n.anchorCheckAt[ws] = time.Now()
	n.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		mems, err := n.store.ListMemoriesFiltered(ctx, store.MemoryListFilter{
			WorkspacePath: ws,
			Scope:         "project",
			Statuses:      []string{store.MemoryStatusActive, store.MemoryStatusDormant},
		})
		if err != nil || len(mems) == 0 {
			return
		}
		alerts := memory.CheckWorkspaceAnchors(ws, mems)
		if len(alerts) == 0 {
			return
		}
		memStore := &runnerMemoryStore{node: n}
		for _, a := range alerts {
			if _, err := n.store.MarkMemoryStale(ctx, a.MemoryID, a.StaleReason); err == nil {
				memStore.sendOrQueueSync(ctx, a.MemoryID, "feedback", protocol.MemorySyncPayload{
					Action:       "feedback",
					FeedbackKind: "anchor_stale",
					MemoryID:     a.MemoryID,
					StaleReason:  a.StaleReason,
				})
			}
		}
	}()
}

// truncateUTF8Safe slices s to at most maxBytes without splitting multi-byte UTF-8 runes.
func truncateUTF8Safe(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

type extractedMemoryCandidate struct {
	ID          string   `json:"id,omitempty"`
	SupersedeID string   `json:"supersede_id,omitempty"`
	Scope       string   `json:"scope"`
	Category    string   `json:"category"`
	Title       string   `json:"title"`
	Content     string   `json:"content"`
	Anchors     []string `json:"anchors,omitempty"`
	TTLDays     int      `json:"ttl_days,omitempty"`
}

func (n *Node) extractMemoriesAsync(sessionID, workDir, userText, assistantText, fallbackProvID, fallbackModelID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()

	cfg := n.resolveMemoryConfig(ctx)
	if !cfg.AutoExtract {
		return
	}
	uTrim := strings.TrimSpace(userText)
	aTrim := strings.TrimSpace(assistantText)
	if len([]rune(uTrim)) < 8 || strings.HasPrefix(uTrim, "/compact") || aTrim == "" {
		return
	}

	targetProvID := strings.TrimSpace(cfg.ProviderID)
	targetModelID := strings.TrimSpace(cfg.ModelID)
	if targetProvID == "" || targetModelID == "" {
		targetProvID = fallbackProvID
		targetModelID = fallbackModelID
	}
	prov, _, modelID, _, err := n.resolveProviderAndModel(ctx, targetProvID, targetModelID)
	if err != nil || prov == nil {
		return
	}

	// Recall top relevant existing memories WITH full content via FTS5 so the extractor accurately deduplicates or supersedes.
	ret := memory.NewFTSRetriever(n.store, n.vitalityConfig(ctx))
	related, _ := ret.Search(ctx, memory.QueryOptions{
		WorkspacePath:  workDir,
		Query:          uTrim,
		IncludeDormant: true,
		Limit:          8,
	})
	var existingIdx strings.Builder
	for _, h := range related {
		m := h.Record
		fmt.Fprintf(&existingIdx, "- [%s] (%s/%s, status=%s) %s: %s\n", m.ID, m.Scope, m.Category, m.Status, m.Title, truncateUTF8Safe(m.Content, 240))
	}

	uTrim = truncateUTF8Safe(uTrim, 1800)
	aTrim = truncateUTF8Safe(aTrim, 2200)

	sysPrompt := "You are a strict background memory extractor for a coding assistant. " +
		"Most turns contain NOTHING worth saving — default to [] unless there is a clear, durable cross-session signal. " +
		"EXTRACT ONLY: " +
		"(1) explicit user preferences, workflow habits, or corrections ('don't do X, always do Y'), " +
		"(2) stable project conventions or external deployment/environment constraints that cannot be trivially inferred by reading code, " +
		"(3) explicit time-bounded rules (with `ttl_days`, e.g. 'freeze deploys this week'). " +
		"NEVER EXTRACT: " +
		"- ephemeral runtime/machine state or config snapshots (e.g. an env var currently unset, local config JSON contents, or which provider/model is currently selected in app settings); " +
		"- generated internal resource/provider/session IDs (e.g. `image-openai-xxxx`, `new-provider`); " +
		"- one-off debugging steps, grep/bundle inspection findings, error traces, or transient task status; " +
		"- code implementation details easily verified by reading the repository; " +
		"- assistant-only analysis/speculation not confirmed as a durable rule by the user; " +
		"- secrets, API keys, tokens, or passwords. " +
		"If nothing meets this high bar, output exactly []. " +
		"If an existing memory should be updated in place, reuse its exact `id`. " +
		"If the user explicitly corrected or replaced an older memory, set `supersede_id` to the replaced ID. " +
		"For project facts tied to specific files, include relative paths in `anchors`. " +
		"Output ONLY a valid JSON array (at most 3 items) with schema: " +
		`[{"id":"optional","supersede_id":"optional","scope":"global|project","category":"preference|architecture|convention|fact","title":"short title","content":"concise self-contained fact","anchors":["optional/file"],"ttl_days":0}].`

	var promptBuf strings.Builder
	if existingIdx.Len() > 0 {
		promptBuf.WriteString("Relevant existing memories:\n")
		promptBuf.WriteString(existingIdx.String())
		promptBuf.WriteString("\n")
	}
	fmt.Fprintf(&promptBuf, "User message:\n%s\n\nAssistant reply:\n%s\n\nJSON array:", uTrim, aTrim)

	stream, err := prov.Stream(ctx, &ai.StreamRequest{
		Model:           modelID,
		SystemPrompt:    sysPrompt,
		Messages:        []ai.Message{ai.NewUserTextMessage(promptBuf.String())},
		MaxOutputTokens: 700,
		SessionID:       sessionID,
	})
	if err != nil {
		return
	}

	var raw strings.Builder
	for ev := range stream {
		if ev.Type == ai.StreamEventTextDelta {
			raw.WriteString(ev.TextDelta)
		} else if ev.Type == ai.StreamEventDone && ev.Message != nil && raw.Len() == 0 {
			raw.WriteString(ev.Message.PlainText())
		}
	}

	candidates := parseExtractedMemoriesJSON(raw.String())
	if len(candidates) == 0 {
		return
	}

	memStore := &runnerMemoryStore{node: n}
	nowMs := time.Now().UnixMilli()
	pk := store.ResolveProjectKey(workDir)
	savedCount := 0
	for _, c := range candidates {
		if savedCount >= 3 {
			break
		}
		title := strings.TrimSpace(c.Title)
		content := strings.TrimSpace(c.Content)
		if title == "" || content == "" {
			continue
		}
		if tools.ContainsSecretLikeMaterial(title) || tools.ContainsSecretLikeMaterial(content) {
			continue
		}
		scope := strings.TrimSpace(c.Scope)
		if scope != "global" && scope != "project" {
			scope = "project"
		}
		ws := ""
		recPK := ""
		if scope == "project" {
			ws = workDir
			recPK = pk
		}
		cat := strings.TrimSpace(c.Category)
		if cat == "" {
			cat = "fact"
		}
		var ttlExp int64
		if c.TTLDays > 0 {
			ttlExp = nowMs + int64(c.TTLDays)*int64(24*time.Hour/time.Millisecond)
		}
		rec := store.MemoryRecord{
			ID:               strings.TrimSpace(c.ID),
			Scope:            scope,
			WorkspacePath:    ws,
			ProjectKey:       recPK,
			Category:         cat,
			Title:            title,
			Content:          content,
			Status:           store.MemoryStatusActive,
			Source:           "auto",
			SourceSessionID:  sessionID,
			Anchors:          c.Anchors,
			TTLExpiresAt:     ttlExp,
			LastReinforcedAt: nowMs,
			LastVerifiedAt:   nowMs,
		}
		var uErr error
		if supID := strings.TrimSpace(c.SupersedeID); supID != "" {
			_, _, uErr = memStore.UpsertMemoryAndSupersede(ctx, rec, supID, "contradicted")
		} else {
			_, uErr = memStore.UpsertMemory(ctx, rec)
		}
		if uErr == nil {
			savedCount++
		}
	}
}

func parseExtractedMemoriesJSON(raw string) []extractedMemoryCandidate {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	s = strings.TrimSpace(s)

	start := strings.IndexByte(s, '[')
	end := strings.LastIndexByte(s, ']')
	if start < 0 || end <= start {
		return nil
	}
	var out []extractedMemoryCandidate
	if err := json.Unmarshal([]byte(s[start:end+1]), &out); err != nil {
		return nil
	}
	return out
}
