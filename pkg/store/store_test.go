package store

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nex-harness/nex/pkg/ai"
)

func TestStoreBlobsRegistriesArchiveAndStats(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	defer st.Close()

	// 1. Preferences & Config Revision
	prefs := DefaultUserPreferences()
	if prefs.GoalMaxRounds != 8 || prefs.GoalMaxTurnsPerRound != 40 || prefs.GoalMaxConsecutiveNoProgress != 2 || prefs.ShowLiveProcess {
		t.Fatalf("unexpected default goal/display preferences: %+v", prefs)
	}
	if !prefs.MemoryAutoExtract || !prefs.MemoryAutoDream {
		t.Fatalf("expected memory auto-extract and auto-dream enabled by default: %+v", prefs)
	}
	prefs.AutoArchiveAfterDays = 14
	prefs.Theme = "light"
	prefs.ShowLiveProcess = true
	prefs.GoalMaxRounds = 12
	prefs.GoalMaxTurnsPerRound = 50
	prefs.GoalMaxConsecutiveNoProgress = 3
	prefs.GoalVerifierProviderID = "anthropic"
	prefs.GoalVerifierModelID = "claude-sonnet-4-5"
	prefs.ProviderOrder = []string{"openai", "anthropic"}
	prefs.ModelOrder = map[string][]string{"anthropic": {"claude-opus-4", "claude-sonnet-4-5"}}
	prefs.ModelEfforts = map[string]string{
		"anthropic::claude-opus-4": "max",
		"acp:agy::gemini-neon":     "high",
		"openai::gpt-5-mini":       "off",
	}
	prefs.DraftModelsByScope = map[string]string{
		"ws::run_mac::/Users/dev/app": "acp:agy::gemini-neon",
		"runner::run_linux":           "openai::gpt-5-codex",
	}
	prefs.RecentModels = []RecentModelEntry{
		{ProviderID: "mp", ModelID: "deepseek-chat", LastUsedAt: 2000, Pinned: true},
		{ProviderID: "acp:agy", ModelID: "gemini-neon", LastUsedAt: 3000},
	}
	prefs.TitleAutoRename = false
	prefs.TitleProviderID = "mp"
	prefs.TitleModelID = "deepseek-chat"
	if err := st.SaveUserPreferences(ctx, prefs); err != nil {
		t.Fatal(err)
	}
	gotPrefs, err := st.GetUserPreferences(ctx)
	if err != nil || gotPrefs.AutoArchiveAfterDays != 14 || gotPrefs.Theme != "light" || !gotPrefs.ShowLiveProcess ||
		gotPrefs.GoalMaxRounds != 12 || gotPrefs.GoalMaxTurnsPerRound != 50 ||
		gotPrefs.GoalMaxConsecutiveNoProgress != 3 ||
		gotPrefs.GoalVerifierProviderID != "anthropic" || gotPrefs.GoalVerifierModelID != "claude-sonnet-4-5" ||
		len(gotPrefs.ProviderOrder) != 2 || gotPrefs.ProviderOrder[0] != "openai" ||
		len(gotPrefs.ModelOrder["anthropic"]) != 2 || gotPrefs.ModelOrder["anthropic"][0] != "claude-opus-4" ||
		gotPrefs.ModelEfforts["anthropic::claude-opus-4"] != "max" ||
		gotPrefs.ModelEfforts["acp:agy::gemini-neon"] != "high" ||
		gotPrefs.ModelEfforts["openai::gpt-5-mini"] != "off" ||
		gotPrefs.DraftModelsByScope["ws::run_mac::/Users/dev/app"] != "acp:agy::gemini-neon" ||
		gotPrefs.DraftModelsByScope["runner::run_linux"] != "openai::gpt-5-codex" ||
		len(gotPrefs.RecentModels) != 2 ||
		gotPrefs.RecentModels[0].ProviderID != "mp" || gotPrefs.RecentModels[0].ModelID != "deepseek-chat" || !gotPrefs.RecentModels[0].Pinned ||
		gotPrefs.RecentModels[1].ProviderID != "acp:agy" || gotPrefs.RecentModels[1].ModelID != "gemini-neon" ||
		gotPrefs.TitleAutoRename != false || gotPrefs.TitleProviderID != "mp" || gotPrefs.TitleModelID != "deepseek-chat" {
		t.Fatalf("prefs mismatch: %+v err=%v", gotPrefs, err)
	}

	// 2. Providers & Models (verifying custom override survives models.dev batch sync)
	if err := st.UpsertProvider(ctx, ProviderRecord{
		ID: "anthropic", Name: "Anthropic", Driver: ai.DriverAnthropic, BaseURL: "https://api.anthropic.com/v1", APIKey: "sk-plain", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertModelsBatch(ctx, []ai.ModelMeta{
		{ID: "claude-sonnet-4-5", ProviderID: "anthropic", DisplayName: "My Custom Price", Source: "custom", ContextWindow: 200000, Pricing: ai.ModelPricing{InputPer1M: 9.9}},
	}, true); err != nil {
		t.Fatal(err)
	}
	// Sync models.dev with overwriteCustom=false -> custom model must keep 9.9!
	seed, _ := ai.EmbeddedModelsCatalog()
	var antSeed []ai.ModelMeta
	for _, m := range seed {
		if m.ProviderID == "anthropic" {
			antSeed = append(antSeed, m)
		}
	}
	if err := st.UpsertModelsBatch(ctx, antSeed, false); err != nil {
		t.Fatal(err)
	}
	customMod, err := st.GetModel(ctx, "anthropic", "claude-sonnet-4-5")
	if err != nil || customMod.Pricing.InputPer1M != 9.9 {
		t.Fatalf("custom model override was clobbered: %+v err=%v", customMod, err)
	}

	// 3. Runners & Resource Registries
	_ = st.UpsertRunner(ctx, RunnerRecord{ID: "run_mac", Name: "MacBook Pro", OS: "darwin", Arch: "arm64", Status: "online", Tags: []string{"dev"}})
	_ = st.UpsertAgentProfile(ctx, AgentProfile{Slug: "explore", DisplayName: "Explore", ToolsAllow: []string{"read", "grep"}})
	_ = st.UpsertSkill(ctx, SkillRecord{Name: "browser", Description: "Control browser", ContentMD: "# Skill", Enabled: true})
	_ = st.UpsertPlugin(ctx, PluginRecord{Name: "gofmt", SourceTS: "export default ()=>{};", Enabled: true})
	_ = st.UpsertMCPServer(ctx, MCPServerRecord{Name: "github", HostMode: "server_hosted", Transport: "http", Enabled: true})
	_, _ = st.UpsertCronJob(ctx, CronJobRecord{RunnerID: "run_mac", Title: "每20分钟巡检", CronExpr: "*/20 * * * *", Prompt: "check", Enabled: true, Recurring: true})

	rev, _ := st.GetConfigRev(ctx)
	if rev < 5 {
		t.Fatalf("expected config_rev >= 5, got %d", rev)
	}

	// 4. CAS Zstd Blob deduplication
	largePrompt := []byte(strings.Repeat("System instructions block.\n", 1000))
	sysHash, _, err := st.PutBlob(ctx, largePrompt, "text/plain", 0)
	if err != nil {
		t.Fatal(err)
	}
	rawTraceHash, _, err := st.PutBlob(ctx, []byte(`{"raw":"trace_payload"}`), "application/json", 0)
	if err != nil {
		t.Fatal(err)
	}
	readBack, _, err := st.GetBlob(ctx, sysHash)
	if err != nil || string(readBack) != string(largePrompt) {
		t.Fatalf("CAS GetBlob round-trip failed: err=%v", err)
	}

	// 5. Concurrent Session Events + Outbox + Subagent child session
	rootSess, err := st.CreateOrUpdateSession(ctx, SessionRecord{
		ID: "sess_root", RunnerID: "run_mac", Title: "Build Nex", WorkspacePath: "/tmp/ws",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.CreateOrUpdateSession(ctx, SessionRecord{
		ID: "sess_child_sub", RunnerID: "run_mac", ParentSessionID: rootSess.ID, Depth: 1, Title: "Explore subagent",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 5b. Placeholder session row created before agent_start (e.g. from ui_status_updated)
	// must be backfilled with parent_session_id, depth, workspace_path, and agent_profile_slug
	// when the authoritative SessionMeta arrives.
	if _, err := st.CreateOrUpdateSession(ctx, SessionRecord{
		ID:       "sess_rsub_placeholder",
		RunnerID: "run_mac",
		Title:    "Runner Session",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateOrUpdateSession(ctx, SessionRecord{
		ID:               "sess_rsub_placeholder",
		RunnerID:         "run_mac",
		ParentSessionID:  rootSess.ID,
		ParentToolCallID: "tc_42",
		Depth:            1,
		Title:            "[remote:worker] Check memory",
		WorkspacePath:    "/root",
		AgentProfileSlug: "worker",
		Status:           "running",
	}); err != nil {
		t.Fatal(err)
	}
	hydrated, err := st.GetSession(ctx, "sess_rsub_placeholder")
	if err != nil {
		t.Fatal(err)
	}
	if hydrated.ParentSessionID != rootSess.ID || hydrated.ParentToolCallID != "tc_42" || hydrated.Depth != 1 || hydrated.WorkspacePath != "/root" || hydrated.AgentProfileSlug != "worker" {
		t.Fatalf("expected placeholder session to be backfilled, got %+v", hydrated)
	}

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := st.AppendSessionEvent(ctx, SessionEvent{
				SessionID: rootSess.ID,
				TurnIdx:   1,
				EventType: "message_update",
				Payload:   json.RawMessage(`{"delta":"hi"}`),
			}, true)
			if err != nil {
				t.Errorf("AppendSessionEvent: %v", err)
			}
		}()
	}
	wg.Wait()

	outbox, err := st.ListUnackedOutbox(ctx, 50)
	if err != nil || len(outbox) != 10 {
		t.Fatalf("expected 10 outbox entries, got %d err=%v", len(outbox), err)
	}
	if err := st.AckOutboxUpTo(ctx, outbox[len(outbox)-1].ID); err != nil {
		t.Fatal(err)
	}
	remOutbox, _ := st.ListUnackedOutbox(ctx, 50)
	if len(remOutbox) != 0 {
		t.Fatalf("expected 0 unacked outbox after ack, got %d", len(remOutbox))
	}

	// 6. RecordTurnTelemetry + Hourly Rollups + Timezone-aware Today/7D/30D stats
	shanghai, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Date(2026, 11, 18, 15, 30, 0, 0, shanghai)
	fiveDaysAgo := now.AddDate(0, 0, -5)

	if err := st.RecordTurnTelemetry(ctx, TurnTelemetry{
		SessionID:            rootSess.ID,
		TurnIdx:              1,
		RunnerID:             "run_mac",
		ProviderID:           "anthropic",
		ModelID:              "claude-sonnet-4-5",
		TriggerSource:        "chat",
		ContextWindow:        200000,
		TotalContextTokens:   50000,
		WindowUtilizationPct: 25.0,
		InputTokens:          10000,
		OutputTokens:         2000,
		CacheReadTokens:      40000,
		CacheHitRatePct:      80.0,
		EstimatedCostUSD:     0.072,
		CacheSavedUSD:        0.108,
		Breakdown: []ContextCategoryItem{
			{Category: "system_prompt", Tokens: 4000, Pct: 8.0, BlobHash: sysHash},
			{Category: "messages", Tokens: 46000, Pct: 92.0},
		},
		SystemPromptBlobHash: sysHash,
		RawTraceBlobHash:     rawTraceHash,
		RecordedAt:           now.Unix(),
	}); err != nil {
		t.Fatalf("RecordTurnTelemetry today: %v", err)
	}

	if err := st.RecordTurnTelemetry(ctx, TurnTelemetry{
		SessionID:          "sess_child_sub",
		TurnIdx:            1,
		RunnerID:           "run_mac",
		ProviderID:         "openai",
		ModelID:            "gpt-5-codex",
		TriggerSource:      "subagent",
		ContextWindow:      400000,
		TotalContextTokens: 20000,
		InputTokens:        20000,
		OutputTokens:       1000,
		EstimatedCostUSD:   0.035,
		Breakdown:          []ContextCategoryItem{{Category: "messages", Tokens: 20000, Pct: 100.0}},
		RecordedAt:         fiveDaysAgo.Unix(),
	}); err != nil {
		t.Fatalf("RecordTurnTelemetry 5d ago: %v", err)
	}

	todayStats, err := st.QueryUsageSummary(ctx, "run_mac", WindowToday, now, shanghai)
	if err != nil || todayStats.TurnCount != 1 || math.Abs(todayStats.EstimatedCostUSD-0.072) > 1e-6 {
		t.Fatalf("today stats mismatch: %+v err=%v", todayStats, err)
	}
	if len(todayStats.Series) != 24 {
		t.Fatalf("expected 24 hourly series points for WindowToday, got %d", len(todayStats.Series))
	}
	seriesTodayTok := 0
	for _, pt := range todayStats.Series {
		seriesTodayTok += pt.TotalTokens
	}
	if seriesTodayTok != todayStats.TotalTokens {
		t.Fatalf("today series total tokens %d != summary %d", seriesTodayTok, todayStats.TotalTokens)
	}

	weekStats, err := st.QueryUsageSummary(ctx, "run_mac", Window7D, now, shanghai)
	if err != nil || weekStats.TurnCount != 2 || len(weekStats.Models) != 2 {
		t.Fatalf("7d stats mismatch: %+v err=%v", weekStats, err)
	}
	if len(weekStats.Series) != 7 {
		t.Fatalf("expected 7 daily series points for Window7D, got %d", len(weekStats.Series))
	}
	seriesWeekTok := 0
	for _, pt := range weekStats.Series {
		seriesWeekTok += pt.TotalTokens
	}
	if seriesWeekTok != weekStats.TotalTokens {
		t.Fatalf("7d series total tokens %d != summary %d", seriesWeekTok, weekStats.TotalTokens)
	}

	// 7. Cold/Hot Physical Archive -> Unarchive -> Permanent Delete with CAS Blob GC!
	if err := st.ArchiveSession(ctx, rootSess.ID); err != nil {
		t.Fatalf("ArchiveSession failed: %v", err)
	}
	// Must be gone from main.db
	if _, err := st.GetSession(ctx, rootSess.ID); err == nil {
		t.Fatalf("archived session still present in main.db!")
	}
	// Must be present in archive.db AND usage_rollups_hourly in main.db must remain intact!
	archivedList, err := st.ListArchivedSessions(ctx, 20, 0)
	if err != nil || len(archivedList) != 1 || archivedList[0].ID != rootSess.ID {
		t.Fatalf("expected 1 archived session, got %+v err=%v", archivedList, err)
	}
	weekAfterArchive, _ := st.QueryUsageSummary(ctx, "run_mac", Window7D, now, shanghai)
	if weekAfterArchive.TurnCount != 2 {
		t.Fatalf("archiving session corrupted usage_rollups_hourly!")
	}

	// Unarchive back to main.db
	if err := st.UnarchiveSession(ctx, rootSess.ID); err != nil {
		t.Fatalf("UnarchiveSession failed: %v", err)
	}
	restored, err := st.GetSession(ctx, rootSess.ID)
	if err != nil || restored.Title != "Build Nex" {
		t.Fatalf("Unarchive did not restore session: %+v err=%v", restored, err)
	}

	// Archive again and Permanently Delete -> verify orphaned CAS blobs are physically deleted!
	if err := st.ArchiveSession(ctx, rootSess.ID); err != nil {
		t.Fatal(err)
	}
	if !st.HasBlob(ctx, rawTraceHash) {
		t.Fatalf("expected rawTraceHash blob to exist before permanent delete")
	}
	if err := st.DeleteArchivedSessionPermanently(ctx, rootSess.ID); err != nil {
		t.Fatalf("DeleteArchivedSessionPermanently failed: %v", err)
	}
	if st.HasBlob(ctx, rawTraceHash) || st.HasBlob(ctx, sysHash) {
		t.Fatalf("expected orphaned CAS .zst blobs to be reclaimed after permanent delete!")
	}
}

func TestFileCheckpointRewindSearchAndExport(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	defer st.Close()

	workDir := t.TempDir()
	existingFile := filepath.Join(workDir, "app.go")
	createdFile := filepath.Join(workDir, "new_feature.go")
	if err := os.WriteFile(existingFile, []byte("v1 original\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sess, err := st.CreateOrUpdateSession(ctx, SessionRecord{
		ID:            "sess_cp_1",
		RunnerID:      "run_local",
		Title:         "Refactor Auth Middleware",
		WorkspacePath: workDir,
		ModelID:       "claude-sonnet-4-5",
		ProviderID:    "anthropic",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Turn 1 (seq 10): edit existingFile from v1 -> v2
	if err := st.RecordFileCheckpoint(ctx, sess.ID, 10, "tc_1", existingFile); err != nil {
		t.Fatalf("RecordFileCheckpoint seq 10: %v", err)
	}
	if err := os.WriteFile(existingFile, []byte("v2 after turn 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Turn 2 (seq 20): edit existingFile v2 -> v3 AND create createdFile
	if err := st.RecordFileCheckpoint(ctx, sess.ID, 20, "tc_2", existingFile); err != nil {
		t.Fatalf("RecordFileCheckpoint seq 20 existing: %v", err)
	}
	if err := st.RecordFileCheckpoint(ctx, sess.ID, 20, "tc_3", createdFile); err != nil {
		t.Fatalf("RecordFileCheckpoint seq 20 created: %v", err)
	}
	if err := os.WriteFile(existingFile, []byte("v3 after turn 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(createdFile, []byte("brand new file\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Rewind Turn 2 (beforeSeq=20): existingFile -> v2, createdFile -> deleted
	rw2, err := st.RewindSessionFiles(ctx, sess.ID, 20)
	if err != nil {
		t.Fatalf("RewindSessionFiles(20): %v", err)
	}
	if len(rw2.RestoredFiles) != 1 || rw2.RestoredFiles[0] != existingFile {
		t.Fatalf("expected existingFile restored, got %+v", rw2)
	}
	if len(rw2.DeletedFiles) != 1 || rw2.DeletedFiles[0] != createdFile {
		t.Fatalf("expected createdFile deleted, got %+v", rw2)
	}
	got, _ := os.ReadFile(existingFile)
	if string(got) != "v2 after turn 1\n" {
		t.Fatalf("expected v2 content after rewinding turn 2, got %q", string(got))
	}
	if _, statErr := os.Stat(createdFile); !os.IsNotExist(statErr) {
		t.Fatalf("expected createdFile to be deleted after rewind")
	}

	// Rewind Turn 1 (beforeSeq=10): existingFile -> v1 original
	rw1, err := st.RewindSessionFiles(ctx, sess.ID, 10)
	if err != nil {
		t.Fatalf("RewindSessionFiles(10): %v", err)
	}
	if len(rw1.RestoredFiles) != 1 {
		t.Fatalf("expected 1 restored file on turn 1 rewind, got %+v", rw1)
	}
	got, _ = os.ReadFile(existingFile)
	if string(got) != "v1 original\n" {
		t.Fatalf("expected v1 original content after rewinding turn 1, got %q", string(got))
	}

	// Append conversation events and verify Full-Text Search & Markdown Export
	_, _ = st.AppendSessionEvent(ctx, SessionEvent{
		SessionID: sess.ID,
		TurnIdx:   1,
		EventType: "message_end",
		Payload:   json.RawMessage(`{"type":"message_end","message":{"role":"user","content":[{"type":"text","text":"Please fix the JWT clock skew validation bug in middleware"}]}}`),
	}, false)
	_, _ = st.AppendSessionEvent(ctx, SessionEvent{
		SessionID: sess.ID,
		TurnIdx:   1,
		EventType: "message_end",
		Payload:   json.RawMessage(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"thinking","thinking":"Checking leeway setting"},{"type":"text","text":"Updated leeway to 30 seconds in auth.go."}]}}`),
	}, false)

	hits, err := st.SearchSessions(ctx, "clock skew", 10)
	if err != nil {
		t.Fatalf("SearchSessions: %v", err)
	}
	if len(hits) != 1 || hits[0].Session.ID != sess.ID || hits[0].MatchType != "message" || !strings.Contains(hits[0].Snippet, "clock skew") {
		t.Fatalf("unexpected search hits: %+v", hits)
	}

	md, filename, err := st.ExportSessionMarkdown(ctx, sess.ID)
	if err != nil {
		t.Fatalf("ExportSessionMarkdown: %v", err)
	}
	if filename != "Refactor-Auth-Middleware.md" {
		t.Fatalf("unexpected filename: %q", filename)
	}
	if !strings.Contains(md, "# Refactor Auth Middleware") ||
		!strings.Contains(md, "## User") ||
		!strings.Contains(md, "JWT clock skew") ||
		!strings.Contains(md, "<summary>Thinking</summary>") ||
		!strings.Contains(md, "Updated leeway to 30 seconds") {
		t.Fatalf("unexpected markdown export:\n%s", md)
	}
}

func TestSessionThinkingEffortPersistenceAndArchive(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	defer st.Close()

	_, err = st.CreateOrUpdateSession(ctx, SessionRecord{
		ID:             "sess_eff_1",
		RunnerID:       "run_local",
		Title:          "Effort Isolation",
		ModelID:        "claude-opus-4-5",
		ProviderID:     "anthropic",
		ThinkingEffort: "low",
	})
	if err != nil {
		t.Fatalf("CreateOrUpdateSession: %v", err)
	}

	got, err := st.GetSession(ctx, "sess_eff_1")
	if err != nil || got.ThinkingEffort != "low" {
		t.Fatalf("expected ThinkingEffort=low from GetSession, got %+v err=%v", got, err)
	}

	listed, err := st.ListSessions(ctx, "", false)
	if err != nil || len(listed) != 1 || listed[0].ThinkingEffort != "low" {
		t.Fatalf("expected ThinkingEffort=low in ListSessions, got %+v err=%v", listed, err)
	}

	if err := st.ArchiveSession(ctx, "sess_eff_1"); err != nil {
		t.Fatalf("ArchiveSession: %v", err)
	}
	archived, err := st.ListArchivedSessions(ctx, 10, 0)
	if err != nil || len(archived) != 1 || archived[0].ThinkingEffort != "low" {
		t.Fatalf("expected ThinkingEffort=low in ListArchivedSessions, got %+v err=%v", archived, err)
	}
	if err := st.UnarchiveSession(ctx, "sess_eff_1"); err != nil {
		t.Fatalf("UnarchiveSession: %v", err)
	}
	restored, err := st.GetSession(ctx, "sess_eff_1")
	if err != nil || restored.ThinkingEffort != "low" {
		t.Fatalf("expected ThinkingEffort=low after UnarchiveSession, got %+v err=%v", restored, err)
	}
}

func TestListSessionTelemetryOrdersChronologicallyAcrossTurns(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	_, err = st.CreateOrUpdateSession(ctx, SessionRecord{
		ID:         "sess_tel_order",
		RunnerID:   "run_local",
		Title:      "Telemetry Order",
		ModelID:    "auto/gemini-4-neon",
		ProviderID: "openai",
	})
	if err != nil {
		t.Fatalf("CreateOrUpdateSession: %v", err)
	}

	if err := st.RecordTurnTelemetry(ctx, TurnTelemetry{
		SessionID:          "sess_tel_order",
		TurnIdx:            40,
		RunnerID:           "run_local",
		ProviderID:         "openai",
		ModelID:            "auto/gemini-4-neon",
		TotalContextTokens: 90434,
		RecordedAt:         1000,
	}); err != nil {
		t.Fatalf("RecordTurnTelemetry 1: %v", err)
	}
	if err := st.RecordTurnTelemetry(ctx, TurnTelemetry{
		SessionID:          "sess_tel_order",
		TurnIdx:            3,
		RunnerID:           "run_local",
		ProviderID:         "openai",
		ModelID:            "auto/gemini-4-neon",
		TotalContextTokens: 607707,
		RecordedAt:         2000,
	}); err != nil {
		t.Fatalf("RecordTurnTelemetry 2: %v", err)
	}

	got, err := st.ListSessionTelemetry(ctx, "sess_tel_order")
	if err != nil {
		t.Fatalf("ListSessionTelemetry: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 telemetry rows, got %d", len(got))
	}
	if got[0].TotalContextTokens != 90434 || got[1].TotalContextTokens != 607707 {
		t.Fatalf("unexpected telemetry order: [0]=%d (turn=%d) [1]=%d (turn=%d)",
			got[0].TotalContextTokens, got[0].TurnIdx, got[1].TotalContextTokens, got[1].TurnIdx)
	}
}

func TestTruncateSessionEventsAlsoTruncatesTelemetry(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	_, err = st.CreateOrUpdateSession(ctx, SessionRecord{
		ID:         "sess_trunc_tel",
		RunnerID:   "run_local",
		Title:      "Truncate Telemetry",
		ModelID:    "auto/gemini-4-neon",
		ProviderID: "openai",
	})
	if err != nil {
		t.Fatal(err)
	}

	ev1, err := st.AppendSessionEvent(ctx, SessionEvent{
		SessionID: "sess_trunc_tel",
		TurnIdx:   1,
		EventType: "message_end",
		Payload:   []byte(`{"message":{"role":"user","content":[{"type":"text","text":"turn 1"}]}}`),
		CreatedAt: 1000_000,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RecordTurnTelemetry(ctx, TurnTelemetry{
		SessionID:          "sess_trunc_tel",
		TurnIdx:            1,
		RunnerID:           "run_local",
		ProviderID:         "openai",
		ModelID:            "auto/gemini-4-neon",
		TotalContextTokens: 12000,
		RecordedAt:         1000,
	}); err != nil {
		t.Fatal(err)
	}

	ev2, err := st.AppendSessionEvent(ctx, SessionEvent{
		SessionID: "sess_trunc_tel",
		TurnIdx:   2,
		EventType: "message_end",
		Payload:   []byte(`{"message":{"role":"user","content":[{"type":"text","text":"turn 2"}]}}`),
		CreatedAt: 2000_000,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RecordTurnTelemetry(ctx, TurnTelemetry{
		SessionID:          "sess_trunc_tel",
		TurnIdx:            2,
		RunnerID:           "run_local",
		ProviderID:         "openai",
		ModelID:            "auto/gemini-4-neon",
		TotalContextTokens: 45000,
		RecordedAt:         2000,
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := st.TruncateSessionEventsFrom(ctx, "sess_trunc_tel", ev2.Seq); err != nil {
		t.Fatalf("TruncateSessionEventsFrom: %v", err)
	}

	evs, err := st.ListSessionEventsAfter(ctx, "sess_trunc_tel", 0)
	if err != nil || len(evs) != 1 || evs[0].Seq != ev1.Seq {
		t.Fatalf("expected only ev1 remaining, got %+v err=%v", evs, err)
	}
	tels, err := st.ListSessionTelemetry(ctx, "sess_trunc_tel")
	if err != nil || len(tels) != 1 || tels[0].TotalContextTokens != 12000 {
		t.Fatalf("expected only turn 1 telemetry (12000) remaining, got %+v err=%v", tels, err)
	}
	sess, err := st.GetSession(ctx, "sess_trunc_tel")
	if err != nil || sess.LatestContextTokens != 12000 {
		t.Fatalf("expected session LatestContextTokens restored to 12000, got %+v err=%v", sess, err)
	}
}

func TestEnqueueOutboxEventDoesNotDuplicateSessionEvent(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{
		ID:       "sess_outbox_nodup",
		RunnerID: "run_1",
		Title:    "Outbox Test",
	})
	saved, err := st.AppendSessionEvent(ctx, SessionEvent{
		SessionID: "sess_outbox_nodup",
		TurnIdx:   1,
		EventType: "message_end",
		Payload:   json.RawMessage(`{"type":"message_end","message":{"role":"user","content":[{"type":"text","text":"hello"}]}}`),
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.EnqueueOutboxEvent(ctx, saved); err != nil {
		t.Fatalf("EnqueueOutboxEvent failed: %v", err)
	}

	evs, err := st.ListSessionEventsAfter(ctx, "sess_outbox_nodup", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Seq != saved.Seq {
		t.Fatalf("expected exactly 1 session_events row (seq=%d), got %+v", saved.Seq, evs)
	}
	outbox, err := st.ListUnackedOutbox(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(outbox) != 1 || outbox[0].SessionID != "sess_outbox_nodup" || outbox[0].Seq != saved.Seq {
		t.Fatalf("expected 1 unacked outbox row for seq=%d, got %+v", saved.Seq, outbox)
	}
}

func TestListSessionsExcludesOrphanSubagentSessions(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "sess_root", RunnerID: "run_1", Title: "Root"})
	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "sess_sub_normal", RunnerID: "run_1", ParentSessionID: "sess_root", Depth: 1, Title: "Child"})
	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "sess_sub_orphan", RunnerID: "run_1", Depth: 1, Title: "Orphan Subagent"})
	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "sess_depth_only", RunnerID: "run_1", Depth: 1, Title: "Depth Child"})

	roots, err := st.ListSessions(ctx, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 1 || roots[0].ID != "sess_root" {
		t.Fatalf("expected only sess_root when includeChildren=false, got %+v", roots)
	}

	all, err := st.ListSessions(ctx, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 4 {
		t.Fatalf("expected all 4 sessions when includeChildren=true, got %d", len(all))
	}
}

func TestForkSessionMetaPreservesMetadataAndIsAtTip(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	blobHash, _, err := st.PutBlob(ctx, []byte("large-payload-blob"), "text/plain", 1)
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.CreateOrUpdateSession(ctx, SessionRecord{
		ID:                 "sess_acp_src",
		RunnerID:           "run_mac",
		Title:              "ACP Source",
		WorkspacePath:      "/repo/wt1",
		WorktreeID:         "wt_1",
		ProjectPath:        "/repo",
		AgentProfileSlug:   "coder",
		ProviderID:         "acp:claude",
		ModelID:            "claude-opus",
		ThinkingEffort:     "high",
		PermissionMode:     "interactive",
		AcpMode:            "accept-edits",
		ContextWindowLimit: 200000,
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		_, _ = st.AppendSessionEvent(ctx, SessionEvent{SessionID: "sess_acp_src", TurnIdx: i, EventType: "agent_start", Payload: json.RawMessage(`{"type":"agent_start"}`)}, false)
		var hashes []string
		if i == 1 {
			hashes = []string{blobHash, blobHash}
		}
		_, _ = st.AppendSessionEvent(ctx, SessionEvent{SessionID: "sess_acp_src", TurnIdx: i, EventType: "message_end", Payload: json.RawMessage(fmt.Sprintf(`{"message":{"role":"user","content":[{"type":"text","text":"turn %d"}]}}`, i)), BlobHashes: hashes}, false)
		_, _ = st.AppendSessionEvent(ctx, SessionEvent{SessionID: "sess_acp_src", TurnIdx: i, EventType: "turn_end", Payload: json.RawMessage(`{"type":"turn_end"}`)}, false)
		_, _ = st.AppendSessionEvent(ctx, SessionEvent{SessionID: "sess_acp_src", TurnIdx: i, EventType: "agent_end", Payload: json.RawMessage(`{"type":"agent_end"}`)}, false)
	}

	// Mid-conversation fork after turn 1 message_end (seq=2) should include closing turn_end/agent_end (4 events) and IsAtTip=false.
	midRes, err := st.ForkSessionMeta(ctx, "sess_acp_src", 2, false, "Mid Fork")
	if err != nil {
		t.Fatalf("ForkSessionMeta mid: %v", err)
	}
	if midRes.IsAtTip {
		t.Fatalf("expected mid-conversation fork IsAtTip=false")
	}
	if midRes.CopiedEvents != 4 {
		t.Fatalf("expected 4 copied events for turn 1, got %d", midRes.CopiedEvents)
	}
	if midRes.Session.WorktreeID != "wt_1" || midRes.Session.ProjectPath != "/repo" ||
		midRes.Session.ThinkingEffort != "high" || midRes.Session.AcpMode != "accept-edits" ||
		midRes.Session.ProviderID != "acp:claude" || midRes.Session.AgentProfileSlug != "coder" {
		t.Fatalf("ForkSessionMeta dropped session metadata: %+v", midRes.Session)
	}

	// Tip fork after turn 2 message_end (seq=6) consumes trailing turn_end+agent_end (seq 7,8) -> IsAtTip=true!
	tipRes, err := st.ForkSessionMeta(ctx, "sess_acp_src", 6, false, "Tip Fork")
	if err != nil {
		t.Fatalf("ForkSessionMeta tip: %v", err)
	}
	if !tipRes.IsAtTip {
		t.Fatalf("expected tip fork IsAtTip=true")
	}
	if tipRes.CopiedEvents != 8 {
		t.Fatalf("expected 8 copied events for tip fork, got %d", tipRes.CopiedEvents)
	}

	// Empty fork (excludeAll=true) -> 0 copied events, IsAtTip=false.
	emptyRes, err := st.ForkSessionMeta(ctx, "sess_acp_src", 0, true, "Empty Fork")
	if err != nil {
		t.Fatalf("ForkSessionMeta empty: %v", err)
	}
	if emptyRes.CopiedEvents != 0 || emptyRes.IsAtTip {
		t.Fatalf("unexpected empty fork result: %+v", emptyRes)
	}

	// Verify blob ref_count incremented cleanly across both non-empty forks (1 initial + 2 on src + 2 on mid + 2 on tip = 7).
	var refCount int
	if err := st.mainDB.QueryRowContext(ctx, `SELECT ref_count FROM blob_refs WHERE hash = ?`, blobHash).Scan(&refCount); err != nil {
		t.Fatalf("query blob ref_count: %v", err)
	}
	if refCount != 7 {
		t.Fatalf("expected blob ref_count=7, got %d", refCount)
	}
}

func TestArchiveSessionWithRecordAndChunkedImport(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "sess_keep", RunnerID: "run_1", Title: "Keep"})
	_, _ = st.AppendSessionEvent(ctx, SessionEvent{SessionID: "sess_keep", TurnIdx: 1, EventType: "message_end", Payload: json.RawMessage(`{"k":1}`)}, false)

	// Test multi-chunk snapshot import (chunk 0 replaces, chunk 1 appends).
	sessChunk := SessionRecord{ID: "sess_chunked", RunnerID: "run_1", Title: "Chunked"}
	if err := st.ImportSessionSnapshot(ctx, sessChunk, []SessionEvent{
		{SessionID: "sess_chunked", Seq: 1, TurnIdx: 1, EventType: "message_end", Payload: json.RawMessage(`{"n":1}`)},
		{SessionID: "sess_chunked", Seq: 2, TurnIdx: 1, EventType: "agent_end", Payload: json.RawMessage(`{"n":2}`)},
	}); err != nil {
		t.Fatalf("ImportSessionSnapshot chunk 0: %v", err)
	}
	if err := st.AppendImportedSessionSnapshotChunk(ctx, "sess_chunked", []SessionEvent{
		{SessionID: "sess_chunked", Seq: 3, TurnIdx: 2, EventType: "message_end", Payload: json.RawMessage(`{"n":3}`)},
	}); err != nil {
		t.Fatalf("AppendImportedSessionSnapshotChunk chunk 1: %v", err)
	}
	evs, err := st.ListSessionEventsAfter(ctx, "sess_chunked", 0)
	if err != nil || len(evs) != 3 || evs[2].Seq != 3 {
		t.Fatalf("expected 3 chunked events ending at seq 3, got %+v err=%v", evs, err)
	}

	// Archive sess_chunked and verify returned ArchivedSessionRecord + preserved unrelated sessionMaxSeq + archive telemetry index.
	archRec, err := st.ArchiveSessionWithRecord(ctx, "sess_chunked")
	if err != nil {
		t.Fatalf("ArchiveSessionWithRecord: %v", err)
	}
	if archRec == nil || archRec.ID != "sess_chunked" || archRec.Status != "archived" || archRec.ArchivedAt <= 0 {
		t.Fatalf("unexpected archived record: %+v", archRec)
	}
	if _, ok := st.sessionMaxSeq["sess_keep"]; !ok {
		t.Fatalf("expected unrelated active sessionMaxSeq entry for sess_keep to remain cached")
	}
	if _, ok := st.sessionMaxSeq["sess_chunked"]; ok {
		t.Fatalf("expected archived sessionMaxSeq entry for sess_chunked to be evicted")
	}

	var idxName string
	if err := st.archiveDB.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='index' AND name='idx_arch_telemetry_session'`).Scan(&idxName); err != nil {
		t.Fatalf("expected idx_arch_telemetry_session index on archive.db: %v", err)
	}
}
