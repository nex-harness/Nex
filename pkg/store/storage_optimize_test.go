package store

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestOptimizeStorage_LosslessCleanupAndSearchPreserved(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	now := time.Now().UnixMilli()
	sid := "sess_opt_1"
	if _, err := st.CreateOrUpdateSession(ctx, SessionRecord{
		ID:            sid,
		RunnerID:      "run_1",
		Title:         "Optimization Test Session",
		WorkspacePath: "/repo/opt",
		CreatedAt:     now,
		UpdatedAt:     now,
		LastActiveAt:  now,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Original user message with unique searchable text + image.
	bigB64 := strings.Repeat("ABCD1234", 16*1024) // ~128KB
	msgPayload, _ := json.Marshal(map[string]any{
		"type": "message_end",
		"message": map[string]any{
			"role": "user",
			"content": []map[string]any{
				{"type": "text", "text": "find-me-unique-keyword-alpha screenshot check"},
				{"type": "image", "mime_type": "image/png", "data_b64": bigB64},
			},
		},
	})
	if _, err := st.AppendSessionEvent(ctx, SessionEvent{
		SessionID: sid,
		Seq:       1,
		EventType: "message_end",
		Payload:   msgPayload,
		CreatedAt: now,
	}, false); err != nil {
		t.Fatal(err)
	}

	// 2. Legacy bloated microcompact event containing full compacted_messages with big base64 image + pruned tool output.
	mcPayload, _ := json.Marshal(map[string]any{
		"type":          "compaction",
		"reason":        "microcompact",
		"tokens_before": 50000,
		"tokens_after":  40000,
		"compacted_messages": []map[string]any{
			{
				"role": "user",
				"content": []map[string]any{
					{"type": "image", "mime_type": "image/png", "data_b64": bigB64},
				},
			},
			{
				"role":         "tool",
				"tool_call_id": "tc_old_1",
				"content": []map[string]any{
					{"type": "text", "text": "[Compacted tool output from read (9000 bytes)]"},
				},
			},
		},
	})
	if _, err := st.AppendSessionEvent(ctx, SessionEvent{
		SessionID: sid,
		Seq:       2,
		EventType: "compaction",
		Payload:   mcPayload,
		CreatedAt: now + 10,
	}, false); err != nil {
		t.Fatal(err)
	}

	// 3. Telemetry with duplicated CatMessages blob + raw_trace blob embedding big base64 image.
	dupMsgBlobHash, _, err := st.PutBlob(ctx, []byte(`[{"role":"user","content":[{"type":"image","data_b64":"`+bigB64+`"}]}]`), "application/json", 1)
	if err != nil {
		t.Fatal(err)
	}
	rawTraceBytes, _ := json.Marshal(map[string]any{
		"model": "claude-test",
		"messages": []map[string]any{
			{
				"role": "user",
				"content": []map[string]any{
					{"type": "text", "text": "hello trace"},
					{"type": "image", "mime_type": "image/png", "data_b64": bigB64},
				},
			},
		},
	})
	rawTraceHash, _, err := st.PutBlob(ctx, rawTraceBytes, "application/json", 1)
	if err != nil {
		t.Fatal(err)
	}
	sysHash, _, err := st.PutBlob(ctx, []byte("system prompt text"), "text/plain", 1)
	if err != nil {
		t.Fatal(err)
	}
	// Plus an unreferenced orphan blob on disk.
	orphanHash, _, err := st.PutBlob(ctx, []byte(strings.Repeat("ORPHAN", 4096)), "application/octet-stream", 1)
	if err != nil {
		t.Fatal(err)
	}

	if err := st.RecordTurnTelemetry(ctx, TurnTelemetry{
		ID:                   "tel_opt_1",
		SessionID:            sid,
		TurnIdx:              1,
		ModelID:              "claude-test",
		ProviderID:           "prov_1",
		TotalContextTokens:   1000,
		SystemPromptBlobHash: sysHash,
		RawTraceBlobHash:     rawTraceHash,
		Breakdown: []ContextCategoryItem{
			{Category: "system_prompt", Tokens: 100, BlobHash: sysHash},
			{Category: "messages", Tokens: 900, BlobHash: dupMsgBlobHash},
		},
		RecordedAt: now / 1000,
	}); err != nil {
		t.Fatal(err)
	}

	turnEndPayload, _ := json.Marshal(map[string]any{
		"type":     "turn_end",
		"turn_idx": 1,
		"telemetry": map[string]any{
			"raw_trace_blob_hash": rawTraceHash,
			"breakdown": []map[string]any{
				{"category": "system_prompt", "blob_hash": sysHash},
				{"category": "messages", "blob_hash": dupMsgBlobHash},
			},
		},
	})
	if _, err := st.AppendSessionEvent(ctx, SessionEvent{
		SessionID:  sid,
		Seq:        3,
		EventType:  "turn_end",
		Payload:    turnEndPayload,
		BlobHashes: []string{sysHash, dupMsgBlobHash, rawTraceHash},
		CreatedAt:  now + 20,
	}, true); err != nil {
		t.Fatal(err)
	}

	// 4. Simulate a legacy acked outbox row left in table.
	if _, err := st.mainDB.ExecContext(ctx, `UPDATE outbox_events SET acked = 1`); err != nil {
		t.Fatal(err)
	}

	res, err := st.OptimizeStorage(ctx)
	if err != nil {
		t.Fatalf("OptimizeStorage: %v", err)
	}

	if res.MicrocompactEventsCompacted != 1 || res.MicrocompactBytesSaved <= 0 {
		t.Fatalf("expected 1 microcompact compacted, got %+v", res)
	}
	if res.TelemetryBlobsDeduplicated != 1 {
		t.Fatalf("expected 1 deduplicated telemetry messages blob, got %+v", res)
	}
	if res.TraceBlobsSanitized != 1 {
		t.Fatalf("expected 1 sanitized raw trace blob, got %+v", res)
	}
	if res.OutboxRowsDeleted != 1 {
		t.Fatalf("expected 1 acked outbox row deleted, got %+v", res)
	}
	// Orphan blob + old dupMsgBlobHash + old unsanitized rawTraceHash = 3 deleted blobs.
	if res.OrphanBlobsDeleted < 3 {
		t.Fatalf("expected >=3 orphaned blobs deleted (orphan + dup messages + old raw trace), got %+v", res)
	}

	// Verify orphan and dropped blobs are gone from disk.
	if _, err := os.Stat(st.blobFilePath(orphanHash)); !os.IsNotExist(err) {
		t.Fatalf("expected orphan blob to be deleted")
	}
	if _, err := os.Stat(st.blobFilePath(dupMsgBlobHash)); !os.IsNotExist(err) {
		t.Fatalf("expected redundant CatMessages blob to be deleted")
	}

	// Verify conversation events are intact:
	// - seq=1 original message still has full text & original image base64!
	// - seq=2 microcompact dropped compacted_messages and extracted pruned_tool_results!
	events, err := st.ListSessionEventsAfter(ctx, sid, 0)
	if err != nil || len(events) != 3 {
		t.Fatalf("ListSessionEventsAfter: len=%d err=%v", len(events), err)
	}
	if !strings.Contains(string(events[0].Payload), "find-me-unique-keyword-alpha") || !strings.Contains(string(events[0].Payload), bigB64[:64]) {
		t.Fatalf("original user message event was unexpectedly modified")
	}
	var mcAfter map[string]any
	if err := json.Unmarshal(events[1].Payload, &mcAfter); err != nil {
		t.Fatal(err)
	}
	if _, exists := mcAfter["compacted_messages"]; exists {
		t.Fatalf("expected compacted_messages to be removed from microcompact event")
	}
	pruned, _ := mcAfter["pruned_tool_results"].(map[string]any)
	if pruned["tc_old_1"] != "[Compacted tool output from read (9000 bytes)]" {
		t.Fatalf("expected pruned_tool_results delta to be extracted, got %#v", pruned)
	}

	// Verify sanitized raw_trace blob is readable, preserves text & mime, and omits base64.
	tels, err := st.ListSessionTelemetry(ctx, sid)
	if err != nil || len(tels) == 0 {
		t.Fatalf("ListSessionTelemetry: %+v err=%v", tels, err)
	}
	tel := &tels[len(tels)-1]
	if tel.RawTraceBlobHash == "" || tel.RawTraceBlobHash == rawTraceHash {
		t.Fatalf("expected new sanitized raw_trace_blob_hash, got %q", tel.RawTraceBlobHash)
	}
	traceData, _, err := st.GetBlob(ctx, tel.RawTraceBlobHash)
	if err != nil {
		t.Fatalf("GetBlob(sanitized raw trace): %v", err)
	}
	if !strings.Contains(string(traceData), "hello trace") || !strings.Contains(string(traceData), "image/png") || strings.Contains(string(traceData), bigB64[:64]) {
		t.Fatalf("sanitized raw trace blob mismatch: %s", string(traceData))
	}
	for _, it := range tel.Breakdown {
		if it.Category == "messages" && it.BlobHash != "" {
			t.Fatalf("expected CatMessages blob_hash cleared after dedup, got %q", it.BlobHash)
		}
	}

	// Verify full-text search still finds the conversation.
	hits, err := st.SearchSessions(ctx, "find-me-unique-keyword-alpha", 10)
	if err != nil || len(hits) == 0 || hits[0].Session.ID != sid {
		t.Fatalf("expected FTS search to still find %s, got %+v err=%v", sid, hits, err)
	}

	// Verify DeleteActiveSession properly cleans up telemetry & checkpoint blobs.
	if err := st.DeleteActiveSession(ctx, sid); err != nil {
		t.Fatalf("DeleteActiveSession: %v", err)
	}
	if _, err := os.Stat(st.blobFilePath(tel.RawTraceBlobHash)); !os.IsNotExist(err) {
		t.Fatalf("expected telemetry raw trace blob to be deleted when active session is deleted")
	}
	if _, err := os.Stat(st.blobFilePath(sysHash)); !os.IsNotExist(err) {
		t.Fatalf("expected system prompt blob to be deleted when active session is deleted")
	}
}
