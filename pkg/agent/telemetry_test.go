package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/store"
)

func TestBuildTurnTelemetryExcludesBase64ImagePayloads(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	largeB64 := strings.Repeat("A", 3*1024*1024)
	req := &ai.StreamRequest{
		Model: "claude-sonnet-4-5",
		SystemSections: []ai.SystemSection{
			{Category: CatSystemPrompt, Content: strings.Repeat("S", 2000)},
		},
		Tools: []ai.ToolDefinition{
			{Name: "read_file", Description: strings.Repeat("D", 1500), InputSchema: json.RawMessage(`{"type":"object"}`), Category: "system"},
		},
		Messages: []ai.Message{
			{
				Role: ai.RoleUser,
				Content: []ai.ContentBlock{
					ai.TextBlock("inspect this screenshot"),
					ai.ImageBase64Block("image/png", largeB64),
				},
			},
		},
	}

	tel := BuildTurnTelemetry(ctx, st, TurnMeta{
		SessionID:     "sess_img_zero",
		TurnIdx:       1,
		RunnerID:      "run_local",
		ProviderID:    "anthropic",
		TriggerSource: "chat",
		ContextWindow: 200000,
	}, req, &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("ok")}}, ai.Usage{}, 10, 20)

	if tel.TotalContextTokens <= 0 || tel.TotalContextTokens >= 5000 {
		t.Fatalf("expected realistic fallback TotalContextTokens (< 5000), got %d", tel.TotalContextTokens)
	}

	var msgItem, sysToolsItem *store.ContextCategoryItem
	for i := range tel.Breakdown {
		item := &tel.Breakdown[i]
		if item.Category == CatMessages {
			msgItem = item
		} else if item.Category == CatSystemTools {
			sysToolsItem = item
		}
	}
	if msgItem == nil || msgItem.Bytes >= 10000 {
		t.Fatalf("expected CatMessages estimated bytes < 10000, got %+v", msgItem)
	}
	if sysToolsItem == nil || sysToolsItem.Pct < 10.0 {
		t.Fatalf("expected CatSystemTools pct >= 10%% (not diluted by base64 image), got %+v", sysToolsItem)
	}
	if msgItem.BlobHash != "" {
		t.Fatalf("expected CatMessages not to duplicate a separate blob when raw_trace_blob_hash holds messages, got %q", msgItem.BlobHash)
	}
	if tel.RawTraceBlobHash == "" {
		t.Fatalf("expected raw_trace_blob_hash to be stored in CAS")
	}
	rawTraceBlob, _, err := st.GetBlob(ctx, tel.RawTraceBlobHash)
	if err != nil {
		t.Fatalf("GetBlob(rawTrace): %v", err)
	}
	if len(rawTraceBlob) >= 64*1024 {
		t.Fatalf("expected sanitized raw trace blob to strip base64 image payload (< 64KB), got %d bytes", len(rawTraceBlob))
	}
	if !strings.Contains(string(rawTraceBlob), "inspect this screenshot") || !strings.Contains(string(rawTraceBlob), "image/png") {
		t.Fatalf("expected sanitized raw trace blob to retain text and image mime metadata, got %s", string(rawTraceBlob))
	}
	if strings.Contains(string(rawTraceBlob), largeB64[:128]) {
		t.Fatalf("expected sanitized raw trace blob to strip raw base64 image bytes")
	}
	// Original req.Messages must remain untouched so the LLM request still carries the image.
	if req.Messages[0].Content[1].DataB64 != largeB64 {
		t.Fatalf("expected original req.Messages base64 payload to remain unmodified")
	}
}

func TestBuildTurnTelemetryBreakdownWithRealUsageAndImages(t *testing.T) {
	largeB64 := strings.Repeat("B", 3*1024*1024)
	req := &ai.StreamRequest{
		Model: "claude-sonnet-4-5",
		Tools: []ai.ToolDefinition{
			{Name: "exec_cmd", Description: strings.Repeat("T", 4000), InputSchema: json.RawMessage(`{"type":"object"}`), Category: "system"},
		},
		Messages: []ai.Message{
			{
				Role: ai.RoleUser,
				Content: []ai.ContentBlock{
					ai.TextBlock("hello"),
					ai.ImageBase64Block("image/jpeg", largeB64),
				},
			},
		},
	}

	tel := BuildTurnTelemetry(context.Background(), nil, TurnMeta{
		SessionID:     "sess_img_real",
		TurnIdx:       1,
		RunnerID:      "run_local",
		ProviderID:    "anthropic",
		TriggerSource: "chat",
		ContextWindow: 200000,
	}, req, &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("done")}}, ai.Usage{
		InputTokens: 20000,
	}, 10, 20)

	if tel.TotalContextTokens != 20000 {
		t.Fatalf("expected TotalContextTokens == 20000, got %d", tel.TotalContextTokens)
	}

	var sysToolsItem *store.ContextCategoryItem
	for i := range tel.Breakdown {
		if tel.Breakdown[i].Category == CatSystemTools {
			sysToolsItem = &tel.Breakdown[i]
			break
		}
	}
	if sysToolsItem == nil || sysToolsItem.Tokens < 8000 || sysToolsItem.Pct < 40.0 {
		t.Fatalf("expected CatSystemTools to receive realistic token share, got %+v", sysToolsItem)
	}
}

func TestLoopSkipsTelemetryOnEmptyZeroUsageTurn(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	sess, err := st.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID: "sess_empty_zero_usage", RunnerID: "run_local", Title: "Empty Zero Usage Test",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Seed prior valid turn telemetry so LatestContextTokens is 50000.
	if err := st.RecordTurnTelemetry(ctx, store.TurnTelemetry{
		SessionID:          sess.ID,
		TurnIdx:            1,
		RunnerID:           "run_local",
		ProviderID:         "anthropic",
		ModelID:            "claude-sonnet-4-5",
		TriggerSource:      "chat",
		ContextWindow:      200000,
		TotalContextTokens: 50000,
		InputTokens:        50000,
		RecordedAt:         1000,
	}); err != nil {
		t.Fatal(err)
	}

	prov := &scriptedProvider{
		turns: []func(req *ai.StreamRequest) []ai.StreamEvent{
			func(_ *ai.StreamRequest) []ai.StreamEvent {
				// Simulate stream ending cleanly with empty assistant message and zero usage.
				return []ai.StreamEvent{
					{
						Type:    ai.StreamEventDone,
						Message: &ai.Message{Role: ai.RoleAssistant},
						Usage:   ai.Usage{},
					},
				}
			},
		},
	}

	var turnEndEvents []Event
	loop := NewLoop(LoopConfig{
		SessionID:     sess.ID,
		RunnerID:      "run_local",
		ProviderID:    "anthropic",
		Model:         "claude-sonnet-4-5",
		Provider:      prov,
		WorkDir:       t.TempDir(),
		ContextWindow: 200000,
		Store:         st,
		OnEvent: func(ev Event) {
			if ev.Type == EventTurnEnd {
				turnEndEvents = append(turnEndEvents, ev)
			}
		},
	}, nil)

	prompt := ai.NewUserTextMessage("Are you still there?")
	if _, err := loop.Run(ctx, &prompt); err != nil {
		t.Fatalf("Loop.Run failed: %v", err)
	}

	if len(turnEndEvents) != 1 {
		t.Fatalf("expected 1 EventTurnEnd, got %d", len(turnEndEvents))
	}
	if turnEndEvents[0].Telemetry != nil {
		t.Fatalf("expected EventTurnEnd.Telemetry to be nil on empty zero-usage turn, got %+v", turnEndEvents[0].Telemetry)
	}

	gotSess, err := st.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotSess.LatestContextTokens != 50000 {
		t.Fatalf("expected LatestContextTokens preserved at 50000, got %d", gotSess.LatestContextTokens)
	}
}

func TestLoopSkipsTelemetryOnThinkingOnlyZeroUsageTurn(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	sess, err := st.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID: "sess_thinking_zero_usage", RunnerID: "run_local", Title: "Thinking Zero Usage Test",
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := st.RecordTurnTelemetry(ctx, store.TurnTelemetry{
		SessionID:          sess.ID,
		TurnIdx:            1,
		RunnerID:           "run_local",
		ProviderID:         "openai",
		ModelID:            "gpt-5-codex",
		TriggerSource:      "chat",
		ContextWindow:      200000,
		TotalContextTokens: 60000,
		InputTokens:        60000,
		RecordedAt:         1000,
	}); err != nil {
		t.Fatal(err)
	}

	prov := &scriptedProvider{
		turns: []func(req *ai.StreamRequest) []ai.StreamEvent{
			func(_ *ai.StreamRequest) []ai.StreamEvent {
				return []ai.StreamEvent{
					{
						Type: ai.StreamEventDone,
						Message: &ai.Message{
							Role: ai.RoleAssistant,
							Content: []ai.ContentBlock{
								{Type: ai.BlockThinking, ReasoningItemID: "rs_1", EncryptedContent: "enc_only"},
							},
						},
						Usage: ai.Usage{},
					},
				}
			},
		},
	}

	var turnEndEvents []Event
	loop := NewLoop(LoopConfig{
		SessionID:     sess.ID,
		RunnerID:      "run_local",
		ProviderID:    "openai",
		Model:         "gpt-5-codex",
		Provider:      prov,
		WorkDir:       t.TempDir(),
		ContextWindow: 200000,
		MaxRetries:    -1, // disable retries so we observe the final turn telemetry behavior
		Store:         st,
		OnEvent: func(ev Event) {
			if ev.Type == EventTurnEnd {
				turnEndEvents = append(turnEndEvents, ev)
			}
		},
	}, nil)

	prompt := ai.NewUserTextMessage("Are you still there?")
	if _, err := loop.Run(ctx, &prompt); err != nil {
		t.Fatalf("Loop.Run failed: %v", err)
	}

	if len(turnEndEvents) != 1 || turnEndEvents[0].Telemetry != nil {
		t.Fatalf("expected EventTurnEnd.Telemetry to be nil on thinking-only zero-usage turn, got %+v", turnEndEvents)
	}
	gotSess, err := st.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotSess.LatestContextTokens != 60000 {
		t.Fatalf("expected LatestContextTokens preserved at 60000, got %d", gotSess.LatestContextTokens)
	}
}
