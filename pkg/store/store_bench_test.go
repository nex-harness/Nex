package store

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
)

func BenchmarkAppendSessionEvent(b *testing.B) {
	st, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if _, err := st.CreateOrUpdateSession(ctx, SessionRecord{
		ID:       "sess_bench",
		RunnerID: "run_bench",
		Title:    "Bench",
		Status:   "idle",
	}); err != nil {
		b.Fatal(err)
	}
	payload := json.RawMessage(`{"delta_kind":"text","delta":"hello world chunk"}`)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := st.AppendSessionEvent(ctx, SessionEvent{
			SessionID: "sess_bench",
			TurnIdx:   i / 50,
			EventType: "message_update",
			Payload:   payload,
		}, false)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAppendSessionEvents_1000(b *testing.B) {
	payload := json.RawMessage(`{"delta_kind":"text","delta":"hello world chunk"}`)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		st, err := Open(b.TempDir())
		if err != nil {
			b.Fatal(err)
		}
		if _, err := st.CreateOrUpdateSession(ctx, SessionRecord{
			ID:       "sess_bench",
			RunnerID: "run_bench",
			Title:    "Bench",
			Status:   "idle",
		}); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		for j := 0; j < 1000; j++ {
			if _, err := st.AppendSessionEvent(ctx, SessionEvent{
				SessionID: "sess_bench",
				TurnIdx:   j / 50,
				EventType: "message_update",
				Payload:   payload,
			}, false); err != nil {
				b.Fatal(err)
			}
		}
		b.StopTimer()
		_ = st.Close()
	}
}

func BenchmarkAppendSessionEventsBatch_1000(b *testing.B) {
	payload := json.RawMessage(`{"delta_kind":"text","delta":"hello world chunk"}`)
	ctx := context.Background()
	batch := make([]SessionEvent, 1000)
	for j := 0; j < 1000; j++ {
		batch[j] = SessionEvent{
			SessionID: "sess_bench",
			TurnIdx:   j / 50,
			EventType: "message_update",
			Payload:   payload,
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		st, err := Open(b.TempDir())
		if err != nil {
			b.Fatal(err)
		}
		if _, err := st.CreateOrUpdateSession(ctx, SessionRecord{
			ID:       "sess_bench",
			RunnerID: "run_bench",
			Title:    "Bench",
			Status:   "idle",
		}); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if _, err := st.AppendSessionEventsBatch(ctx, batch, false); err != nil {
			b.Fatal(err)
		}
		b.StopTimer()
		_ = st.Close()
	}
}

func BenchmarkListSessionEventsPage(b *testing.B) {
	st, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if _, err := st.CreateOrUpdateSession(ctx, SessionRecord{
		ID:       "sess_page",
		RunnerID: "run_bench",
		Title:    "Bench",
		Status:   "idle",
	}); err != nil {
		b.Fatal(err)
	}
	payload := json.RawMessage(`{"delta":"chunk"}`)
	for j := 0; j < 1000; j++ {
		if _, err := st.AppendSessionEvent(ctx, SessionEvent{
			SessionID: "sess_page",
			TurnIdx:   j / 20,
			EventType: "message_update",
			Payload:   payload,
		}, false); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		evs, _, err := st.ListSessionEventsPage(ctx, "sess_page", 0, 100)
		if err != nil || len(evs) != 100 {
			b.Fatalf("unexpected page result len=%d err=%v", len(evs), err)
		}
	}
}

func BenchmarkTruncateSessionEventsFrom(b *testing.B) {
	st, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "s1", RunnerID: "r1", Title: "T", Status: "idle"})
	payload := json.RawMessage(`{"delta":"chunk"}`)
	setupBatch := make([]SessionEvent, 50)
	for e := 0; e < 50; e++ {
		setupBatch[e] = SessionEvent{
			SessionID: "s1", TurnIdx: 9, EventType: "message_update", Payload: payload, CreatedAt: int64(1700000009) * 1000,
		}
	}
	for t := 0; t < 10; t++ {
		_ = st.RecordTurnTelemetry(ctx, TurnTelemetry{
			ID: fmt.Sprintf("tel_%d", t), SessionID: "s1", TurnIdx: t, TotalContextTokens: 1000 + t, RecordedAt: int64(1700000000 + t),
		})
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		if _, err := st.AppendSessionEventsBatch(ctx, setupBatch, false); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if _, err := st.TruncateSessionEventsFrom(ctx, "s1", 1); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPutGetBlob(b *testing.B) {
	st, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	data := []byte(fmt.Sprintf(`{"trace":%q}`, string(make([]byte, 4096))))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h, _, err := st.PutBlob(ctx, data, "application/json", 1)
		if err != nil {
			b.Fatal(err)
		}
		if _, _, err := st.GetBlob(ctx, h); err != nil {
			b.Fatal(err)
		}
	}
}
