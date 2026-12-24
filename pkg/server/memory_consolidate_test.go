package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/store"
)

type stubConsolidateProvider struct {
	text string
}

func (p *stubConsolidateProvider) Driver() ai.Driver { return ai.DriverOpenAIChat }
func (p *stubConsolidateProvider) Stream(_ context.Context, _ *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
	ch := make(chan ai.StreamEvent, 2)
	ch <- ai.StreamEvent{Type: ai.StreamEventTextDelta, TextDelta: p.text}
	ch <- ai.StreamEvent{Type: ai.StreamEventDone}
	close(ch)
	return ch, nil
}

func TestRunMemoryConsolidationLegacyCompat(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	srv, err := New(Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}

	m1, _ := st.UpsertMemory(ctx, store.MemoryRecord{
		ID:       "mem_a",
		Scope:    "global",
		Category: "preference",
		Title:    "No CGO",
		Content:  "Always build with CGO_ENABLED=0",
	})
	m2, _ := st.UpsertMemory(ctx, store.MemoryRecord{
		ID:       "mem_b",
		Scope:    "global",
		Category: "preference",
		Title:    "Pure Go builds",
		Content:  "Disable CGO when building Go binaries",
	})
	existing := []store.MemoryRecord{m1, m2}

	mockResp := `{
		"summary": "Merged 2 duplicate CGO build preferences into 1 entry.",
		"memories": [
			{"id":"mem_a","scope":"global","category":"preference","title":"Pure-Go static builds","content":"Always build Go binaries with CGO_ENABLED=0."}
		]
	}`

	res, err := srv.runMemoryConsolidation(ctx, &stubConsolidateProvider{text: mockResp}, "gpt-5", existing)
	if err != nil {
		t.Fatalf("runMemoryConsolidation failed: %v", err)
	}
	if res.BeforeCount != 2 || res.AfterCount != 1 || len(res.Memories) != 1 || res.Memories[0].ID != "mem_a" {
		t.Fatalf("unexpected consolidation result: %+v", res)
	}

	stored, err := st.ListMemories(ctx, "")
	if err != nil || len(stored) != 1 || stored[0].Title != "Pure-Go static builds" {
		t.Fatalf("unexpected stored memories after consolidation: %+v err=%v", stored, err)
	}
	// Superseded entry is preserved (not hard-wiped) for audit & undo.
	oldB, err := st.GetMemory(ctx, "mem_b")
	if err != nil || oldB.Status != store.MemoryStatusSuperseded || oldB.SupersededBy != "mem_a" {
		t.Fatalf("expected mem_b to be marked superseded by mem_a, got %+v err=%v", oldB, err)
	}

	// Safety guard: empty result aborts without wiping existing memories
	m3, _ := st.UpsertMemory(ctx, store.MemoryRecord{
		ID:       "mem_c",
		Scope:    "global",
		Category: "fact",
		Title:    "Keep me",
		Content:  "Important fact",
	})
	if _, err := srv.runMemoryConsolidation(ctx, &stubConsolidateProvider{text: `{"summary":"oops","memories":[]}`}, "gpt-5", []store.MemoryRecord{stored[0], m3}); err == nil {
		t.Fatalf("expected safety error when consolidation returns empty array")
	}
	stillThere, _ := st.ListMemories(ctx, "")
	if len(stillThere) != 2 {
		t.Fatalf("existing memories should remain intact after aborted consolidation, got %+v", stillThere)
	}
}

func TestDream2PatchOpsPinnedGuardAndOneClickUndo(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	srv, err := New(Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}

	m1, _ := st.UpsertMemory(ctx, store.MemoryRecord{
		ID:       "mem_1",
		Scope:    "global",
		Category: "preference",
		Title:    "Run tests before commit",
		Content:  "Run go test before git commit.",
	})
	m2, _ := st.UpsertMemory(ctx, store.MemoryRecord{
		ID:       "mem_2",
		Scope:    "global",
		Category: "preference",
		Title:    "Always test commits",
		Content:  "Run both Go and Web tests before committing.",
	})
	mPinned, _ := st.UpsertMemory(ctx, store.MemoryRecord{
		ID:       "mem_pin",
		Scope:    "global",
		Category: "convention",
		Title:    "Pinned rule",
		Content:  "Never force-push main.",
		Pinned:   true,
	})
	mNoise, _ := st.UpsertMemory(ctx, store.MemoryRecord{
		ID:       "mem_noise",
		Scope:    "global",
		Category: "fact",
		Title:    "Temp debug port",
		Content:  "Tested on port 9999 once.",
	})

	patchResp := `{
		"summary": "Merged duplicate test preferences and archived debug noise.",
		"ops": [
			{
				"op": "merge",
				"source_ids": ["mem_1", "mem_2"],
				"result": {
					"category": "preference",
					"title": "Run Go & Web tests before commit",
					"content": "Always run Go and Web test suites before committing changes."
				}
			},
			{
				"op": "archive",
				"id": "mem_noise",
				"reason": "one-off debugging noise"
			},
			{
				"op": "archive",
				"id": "mem_pin",
				"reason": "attempting to archive pinned should be blocked"
			}
		]
	}`

	res, err := srv.runShardedMemoryConsolidation(ctx, &stubConsolidateProvider{text: patchResp}, "gpt-5", []store.MemoryRecord{m1, m2, mPinned, mNoise}, "auto", "")
	if err != nil {
		t.Fatalf("Dream 2.0 failed: %v", err)
	}
	if len(res.LogIDs) != 1 || res.AppliedOps != 2 {
		t.Fatalf("expected 1 audit log & 2 applied ops (pinned archive blocked), got logs=%v ops=%d", res.LogIDs, res.AppliedOps)
	}

	gotPin, _ := st.GetMemory(ctx, "mem_pin")
	if gotPin.Status != store.MemoryStatusActive {
		t.Fatalf("pinned memory must never be archived by Dream, got status=%s", gotPin.Status)
	}
	gotNoise, _ := st.GetMemory(ctx, "mem_noise")
	if gotNoise.Status != store.MemoryStatusArchived {
		t.Fatalf("expected mem_noise archived, got %s", gotNoise.Status)
	}

	// Undo the consolidation batch and verify exact restoration!
	restored, err := srv.UndoMemoryConsolidation(ctx, res.LogIDs[0])
	if err != nil {
		t.Fatalf("UndoMemoryConsolidation failed: %v", err)
	}
	if len(restored) < 3 {
		t.Fatalf("expected >= 3 restored records, got %d", len(restored))
	}
	m1After, _ := st.GetMemory(ctx, "mem_1")
	m2After, _ := st.GetMemory(ctx, "mem_2")
	mNoiseAfter, _ := st.GetMemory(ctx, "mem_noise")
	if m1After.Title != "Run tests before commit" || m2After.Status != store.MemoryStatusActive || mNoiseAfter.Status != store.MemoryStatusActive {
		t.Fatalf("undo did not restore original state: m1=%+v m2=%+v noise=%+v", m1After, m2After, mNoiseAfter)
	}
}

func TestMemoryAPISecretGuardPinAndRestore(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := New(Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Secret material must be rejected via HTTP API.
	secretBody := `{"scope":"global","category":"fact","title":"Key","content":"sk-proj-1234567890abcdefghijklmno"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/memories", bytes.NewBufferString(secretBody))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when saving secret via API, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Create, pin, soft-delete (archive), and restore via HTTP API.
	createBody := `{"scope":"global","category":"preference","title":"Format","content":"Keep code concise"}`
	req = httptest.NewRequest(http.MethodPost, "/api/v1/memories", bytes.NewBufferString(createBody))
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("create failed: %d %s", rec.Code, rec.Body.String())
	}
	var created store.MemoryRecord
	_ = json.Unmarshal(rec.Body.Bytes(), &created)

	// Pin
	req = httptest.NewRequest(http.MethodPost, "/api/v1/memories/"+created.ID+"/pin", bytes.NewBufferString(`{"pinned":true}`))
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("pin failed: %d %s", rec.Code, rec.Body.String())
	}

	// Soft-delete -> archived
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/memories/"+created.ID, nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete failed: %d %s", rec.Code, rec.Body.String())
	}

	// Restore -> active
	req = httptest.NewRequest(http.MethodPost, "/api/v1/memories/"+created.ID+"/restore", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("restore failed: %d %s", rec.Code, rec.Body.String())
	}
	got, _ := st.GetMemory(context.Background(), created.ID)
	if got == nil || got.Status != store.MemoryStatusActive || !got.Pinned {
		t.Fatalf("expected restored pinned active memory, got %+v", got)
	}
}

func TestResolveMemoryModelFallbackOrder(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := New(Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}

	_ = st.UpsertProvider(ctx, store.ProviderRecord{
		ID: "openai", Name: "OpenAI", Driver: ai.DriverOpenAIChat, BaseURL: "https://api.openai.com/v1", APIKey: "sk-oai", Enabled: true,
	})
	_ = st.UpsertProvider(ctx, store.ProviderRecord{
		ID: "anthropic", Name: "Anthropic", Driver: ai.DriverAnthropic, BaseURL: "https://api.anthropic.com/v1", APIKey: "sk-ant", Enabled: true,
	})
	_ = st.UpsertModelsBatch(ctx, []ai.ModelMeta{
		{ID: "gpt-4.1-mini", ProviderID: "openai", DisplayName: "GPT-4.1 Mini"},
		{ID: "gpt-5", ProviderID: "openai", DisplayName: "GPT-5"},
		{ID: "claude-haiku-4-5", ProviderID: "anthropic", DisplayName: "Claude Haiku"},
		{ID: "claude-sonnet-4-5", ProviderID: "anthropic", DisplayName: "Claude Sonnet"},
	}, true)

	// 1. Respects ProviderOrder + ModelOrder when no sessions or explicit memory model exist.
	prefs := store.DefaultUserPreferences()
	prefs.ProviderOrder = []string{"anthropic", "openai"}
	prefs.ModelOrder = map[string][]string{"anthropic": {"claude-sonnet-4-5", "claude-haiku-4-5"}}
	_ = st.SaveUserPreferences(ctx, prefs)

	prov, mod, err := srv.resolveMemoryModel(ctx, "", "")
	if err != nil || prov.Driver() != ai.DriverAnthropic || mod != "claude-sonnet-4-5" {
		t.Fatalf("expected ordered provider/model anthropic/claude-sonnet-4-5, got driver=%v mod=%q err=%v", prov, mod, err)
	}

	// 2. Prefers most recently active non-ACP session's model over ProviderOrder fallback.
	_, _ = st.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID: "sess_recent_real", RunnerID: "run_1", Title: "Recent Real", ProviderID: "openai", ModelID: "gpt-4.1-mini", LastActiveAt: 2000,
	})
	_, _ = st.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID: "sess_recent_acp", RunnerID: "run_1", Title: "Recent ACP", ProviderID: "acp:codex", ModelID: "default", LastActiveAt: 3000,
	})
	prov, mod, err = srv.resolveMemoryModel(ctx, "", "")
	if err != nil || prov.Driver() != ai.DriverOpenAIChat || mod != "gpt-4.1-mini" {
		t.Fatalf("expected recent non-ACP session model openai/gpt-4.1-mini, got driver=%v mod=%q err=%v", prov, mod, err)
	}

	// 3. Explicit dedicated memory model in preferences wins over recent session.
	prefs.MemoryProviderID = "anthropic"
	prefs.MemoryModelID = "claude-haiku-4-5"
	_ = st.SaveUserPreferences(ctx, prefs)
	prov, mod, err = srv.resolveMemoryModel(ctx, "", "")
	if err != nil || prov.Driver() != ai.DriverAnthropic || mod != "claude-haiku-4-5" {
		t.Fatalf("expected dedicated memory model anthropic/claude-haiku-4-5, got driver=%v mod=%q err=%v", prov, mod, err)
	}
}
