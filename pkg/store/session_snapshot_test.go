package store

import (
	"context"
	"encoding/json"
	"testing"
)

func TestImportSessionSnapshotReplacesEventsInsteadOfDuplicating(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	sess := SessionRecord{ID: "sess_snap", RunnerID: "run_1", Title: "Snapshot"}
	if _, err := s.CreateOrUpdateSession(ctx, sess); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := s.AppendSessionEvent(ctx, SessionEvent{
			SessionID: sess.ID,
			TurnIdx:   i,
			EventType: "message_end",
			Payload:   json.RawMessage(`{"type":"message_end"}`),
			CreatedAt: int64(1000 + i),
		}, true); err != nil {
			t.Fatal(err)
		}
	}

	snapshot := []SessionEvent{
		{Seq: 1, TurnIdx: 0, EventType: "message_end", Payload: json.RawMessage(`{"n":1}`), CreatedAt: 2000},
		{Seq: 2, TurnIdx: 0, EventType: "message_end", Payload: json.RawMessage(`{"n":2}`), CreatedAt: 2001},
	}
	if err := s.ImportSessionSnapshot(ctx, sess, snapshot); err != nil {
		t.Fatalf("ImportSessionSnapshot: %v", err)
	}

	events, err := s.ListSessionEventsAfter(ctx, sess.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("expected snapshot replacement to leave 2 events, got %d", len(events))
	}
	if events[0].Seq != 1 || events[1].Seq != 2 {
		t.Fatalf("expected preserved snapshot seqs 1,2, got %d,%d", events[0].Seq, events[1].Seq)
	}
	unacked, err := s.ListUnackedOutbox(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(unacked) != 0 {
		t.Fatalf("expected snapshot import to clear stale outbox rows, got %d", len(unacked))
	}

	// Subsequent local events continue after the snapshot instead of colliding.
	next, err := s.AppendSessionEvent(ctx, SessionEvent{
		SessionID: sess.ID,
		EventType: "message_end",
		Payload:   json.RawMessage(`{"n":3}`),
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if next.Seq != 3 {
		t.Fatalf("expected next local seq 3 after snapshot, got %d", next.Seq)
	}

	// Re-importing the same snapshot stays idempotent.
	if err := s.ImportSessionSnapshot(ctx, sess, snapshot); err != nil {
		t.Fatalf("second ImportSessionSnapshot: %v", err)
	}
	events, _ = s.ListSessionEventsAfter(ctx, sess.ID, 0)
	if len(events) != 2 {
		t.Fatalf("expected idempotent re-import to leave 2 events, got %d", len(events))
	}

	// An empty snapshot truncates the local history completely.
	if err := s.ImportSessionSnapshot(ctx, sess, nil); err != nil {
		t.Fatalf("empty ImportSessionSnapshot: %v", err)
	}
	events, _ = s.ListSessionEventsAfter(ctx, sess.ID, 0)
	if len(events) != 0 {
		t.Fatalf("expected empty snapshot to clear events, got %d", len(events))
	}
}

func TestAppendRunnerEventAssignsContiguousServerSeq(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if _, err := s.AppendSessionEvent(ctx, SessionEvent{
		SessionID: "sess_seq",
		EventType: "message_end",
		Payload:   json.RawMessage(`{}`),
	}, false); err != nil {
		t.Fatal(err)
	}
	// A Runner whose local seq jumped far ahead (e.g. after an old snapshot import)
	// must still land contiguously in the Server log.
	first, err := s.AppendRunnerEvent(ctx, SessionEvent{
		SessionID: "sess_seq",
		Seq:       13878,
		EventType: "turn_end",
		Payload:   json.RawMessage(`{}`),
	}, "run_1", 11)
	if err != nil {
		t.Fatal(err)
	}
	if first.Seq != 2 {
		t.Fatalf("expected contiguous server seq 2, got %d", first.Seq)
	}
	second, err := s.AppendRunnerEvent(ctx, SessionEvent{
		SessionID: "sess_seq",
		Seq:       13879,
		EventType: "turn_end",
		Payload:   json.RawMessage(`{}`),
	}, "run_1", 12)
	if err != nil {
		t.Fatal(err)
	}
	if second.Seq != 3 {
		t.Fatalf("expected contiguous server seq 3, got %d", second.Seq)
	}
}
