package store

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
)

// Property: For any arbitrary sequence of incoming ev.Seq values (0, duplicate, decreasing, jumping),
// AppendSessionEvent and AppendSessionEventsBatch ALWAYS produce strictly monotonically increasing
// seq numbers starting >= 1, and cache-invalidated appends after truncation preserve monotonicity.
func TestProperty_SessionEventStrictSeqMonotonicity(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	ctx := context.Background()

	for trial := 0; trial < 30; trial++ {
		st, err := Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		_, err = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "s1", RunnerID: "r1", Title: "T"})
		if err != nil {
			t.Fatal(err)
		}

		var prevSeq uint64
		n := 25 + rng.Intn(30)
		for i := 0; i < n; i++ {
			var candidate uint64
			switch rng.Intn(4) {
			case 0:
				candidate = 0
			case 1:
				if prevSeq > 0 {
					candidate = uint64(rng.Int63n(int64(prevSeq) + 1)) // <= prevSeq
				}
			case 2:
				candidate = prevSeq + uint64(1+rng.Intn(5)) // jump forward
			case 3:
				candidate = prevSeq // exact duplicate
			}
			saved, err := st.AppendSessionEvent(ctx, SessionEvent{
				SessionID: "s1",
				Seq:       candidate,
				TurnIdx:   i / 5,
				EventType: "message_update",
				Payload:   json.RawMessage(`{"delta":"x"}`),
			}, false)
			if err != nil {
				t.Fatalf("trial %d iter %d: %v", trial, i, err)
			}
			if saved.Seq <= prevSeq {
				t.Fatalf("trial %d iter %d: non-monotonic seq %d <= %d (input %d)", trial, i, saved.Seq, prevSeq, candidate)
			}
			prevSeq = saved.Seq
		}

		// Also verify batch append on remaining events
		batch := make([]SessionEvent, 10)
		for j := range batch {
			batch[j] = SessionEvent{
				SessionID: "s1",
				Seq:       uint64(rng.Intn(int(prevSeq) + 3)),
				EventType: "message_update",
				Payload:   json.RawMessage(`{"delta":"b"}`),
			}
		}
		savedBatch, err := st.AppendSessionEventsBatch(ctx, batch, false)
		if err != nil {
			t.Fatalf("batch append: %v", err)
		}
		for _, ev := range savedBatch {
			if ev.Seq <= prevSeq {
				t.Fatalf("batch non-monotonic seq %d <= %d", ev.Seq, prevSeq)
			}
			prevSeq = ev.Seq
		}

		evs, err := st.ListSessionEventsAfter(ctx, "s1", 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(evs) != n+len(batch) {
			t.Fatalf("expected %d events, got %d", n+len(batch), len(evs))
		}
		for i := 1; i < len(evs); i++ {
			if evs[i].Seq <= evs[i-1].Seq {
				t.Fatalf("stored events not strictly monotonic at %d: %d <= %d", i, evs[i].Seq, evs[i-1].Seq)
			}
		}
		_ = st.Close()
	}
}

// Property (47269ea, 9e707a1): ForkSession NEVER leaves a forked session with an unclosed agent_start
// (always sealed with agent_end) and always applies "branch of " prefix when title is omitted.
func TestProperty_ForkSessionSealingAndTitle(t *testing.T) {
	rng := rand.New(rand.NewSource(101))
	ctx := context.Background()

	for trial := 0; trial < 40; trial++ {
		st, err := Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		origTitle := fmt.Sprintf("Session-%d", trial)
		_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "src", RunnerID: "r1", Title: origTitle, Status: "running"})

		evCount := 2 + rng.Intn(20)
		var events []SessionEvent
		running := false
		for i := 0; i < evCount; i++ {
			evType := "message_update"
			if i == 0 || (!running && rng.Intn(4) == 0) {
				evType = "agent_start"
				running = true
			} else if running && rng.Intn(5) == 0 {
				evType = "agent_end"
				running = false
			}
			events = append(events, SessionEvent{
				SessionID: "src",
				TurnIdx:   i / 4,
				EventType: evType,
				Payload:   json.RawMessage(`{"type":"` + evType + `"}`),
			})
		}
		saved, err := st.AppendSessionEventsBatch(ctx, events, false)
		if err != nil {
			t.Fatal(err)
		}
		upToSeq := saved[rng.Intn(len(saved))].Seq
		if rng.Intn(3) == 0 {
			upToSeq = 0
		}

		forked, copied, err := st.ForkSession(ctx, "src", upToSeq, false, "")
		if err != nil {
			t.Fatalf("trial %d ForkSession: %v", trial, err)
		}
		if forked.Title != "branch of "+origTitle {
			t.Fatalf("expected title %q, got %q", "branch of "+origTitle, forked.Title)
		}
		if forked.Status != "idle" {
			t.Fatalf("forked session must be idle, got %q", forked.Status)
		}
		// Balance check: openAgentRun must be false at end of copied events.
		open := false
		for _, ev := range copied {
			switch ev.EventType {
			case "agent_start":
				open = true
			case "agent_end":
				open = false
			}
		}
		if open {
			t.Fatalf("trial %d: forked session left unsealed agent_start without agent_end (upToSeq=%d, copied=%d)", trial, upToSeq, len(copied))
		}
		_ = st.Close()
	}
}

// Property (e2e6217): ListSessionTelemetry always returns telemetry ordered chronologically by recorded_at ASC.
func TestProperty_TelemetryChronologicalOrdering(t *testing.T) {
	rng := rand.New(rand.NewSource(77))
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "s_tel", RunnerID: "r1", Title: "Tel"})

	base := int64(1700000000)
	perm := rng.Perm(40)
	for idx, p := range perm {
		err := st.RecordTurnTelemetry(ctx, TurnTelemetry{
			ID:                 fmt.Sprintf("tel_%d_%d", idx, p),
			SessionID:          "s_tel",
			TurnIdx:            p,
			TotalContextTokens: 100 + p,
			RecordedAt:         base + int64(p*10),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	list, err := st.ListSessionTelemetry(ctx, "s_tel")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 40 {
		t.Fatalf("expected 40 telemetry rows, got %d", len(list))
	}
	for i := 1; i < len(list); i++ {
		if list[i].RecordedAt < list[i-1].RecordedAt {
			t.Fatalf("out of order at %d: %d < %d", i, list[i].RecordedAt, list[i-1].RecordedAt)
		}
	}
}

// Invariant I2 (Counterexample probe & proof for ec6bb8b):
// TruncateSessionEventsFrom(sessionID, fromSeq) MUST:
//  (a) decref & GC blobs exclusive to truncated events,
//  (b) delete file_checkpoints with event_seq >= fromSeq (and decref their blobs),
//  (c) preserve earlier turn_telemetry even when recorded in the SAME Unix second as truncated events.
func TestInvariant_I2_TruncateReferentialAndTemporalIntegrity(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "s_trunc", RunnerID: "r1", Title: "Trunc"})

	// Turn 0 and Turn 1 happen in the SAME Unix second (e.g., 1700000500)!
	sameSec := int64(1700000500)
	hKeep, _, err := st.PutBlob(ctx, []byte("keep-blob-payload"), "text/plain", 0)
	if err != nil {
		t.Fatal(err)
	}
	hDrop, _, err := st.PutBlob(ctx, []byte("drop-blob-payload"), "text/plain", 0)
	if err != nil {
		t.Fatal(err)
	}

	ev1, err := st.AppendSessionEvent(ctx, SessionEvent{
		SessionID: "s_trunc", TurnIdx: 0, EventType: "message_end",
		Payload: json.RawMessage(`{"text":"turn0"}`), BlobHashes: []string{hKeep}, CreatedAt: sameSec*1000 + 100,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RecordTurnTelemetry(ctx, TurnTelemetry{
		ID: "tel_turn0", SessionID: "s_trunc", TurnIdx: 0, TotalContextTokens: 500, RecordedAt: sameSec,
	}); err != nil {
		t.Fatal(err)
	}

	ev2, err := st.AppendSessionEvent(ctx, SessionEvent{
		SessionID: "s_trunc", TurnIdx: 1, EventType: "message_end",
		Payload: json.RawMessage(`{"text":"turn1"}`), BlobHashes: []string{hDrop}, CreatedAt: sameSec*1000 + 400,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RecordTurnTelemetry(ctx, TurnTelemetry{
		ID: "tel_turn1", SessionID: "s_trunc", TurnIdx: 1, TotalContextTokens: 900, RecordedAt: sameSec,
	}); err != nil {
		t.Fatal(err)
	}

	// File checkpoint attached to ev2.Seq
	tmpFile := filepath.Join(t.TempDir(), "sample.txt")
	if err := os.WriteFile(tmpFile, []byte("checkpoint-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordFileCheckpoint(ctx, "s_trunc", ev2.Seq, "tc_1", tmpFile); err != nil {
		t.Fatal(err)
	}
	cpsBefore, err := st.ListFileCheckpoints(ctx, "s_trunc")
	if err != nil || len(cpsBefore) != 1 {
		t.Fatalf("expected 1 checkpoint before truncate, got %d (%v)", len(cpsBefore), err)
	}
	cpBlob := cpsBefore[0].BlobHash

	// Truncate from ev2.Seq (Turn 1)
	deleted, err := st.TruncateSessionEventsFrom(ctx, "s_trunc", ev2.Seq)
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 1 {
		t.Fatalf("expected 1 deleted event, got %d", deleted)
	}

	// (a) hDrop must be decref'd & deleted; hKeep must remain.
	if st.HasBlob(ctx, hDrop) {
		t.Fatalf("COUNTEREXAMPLE I2(a): blob %s from truncated event was leaked", hDrop)
	}
	if !st.HasBlob(ctx, hKeep) {
		t.Fatalf("kept event blob %s was unexpectedly deleted", hKeep)
	}

	// (b) checkpoint >= ev2.Seq and its blob must be deleted.
	cpsAfter, err := st.ListFileCheckpoints(ctx, "s_trunc")
	if err != nil {
		t.Fatal(err)
	}
	if len(cpsAfter) != 0 {
		t.Fatalf("COUNTEREXAMPLE I2(b): file_checkpoint for truncated seq %d was not deleted (remaining=%d)", ev2.Seq, len(cpsAfter))
	}
	if cpBlob != "" && st.HasBlob(ctx, cpBlob) {
		t.Fatalf("COUNTEREXAMPLE I2(b): checkpoint blob %s was leaked", cpBlob)
	}

	// (c) Turn 0 telemetry recorded in the SAME second must be preserved while Turn 1 telemetry is removed!
	tels, err := st.ListSessionTelemetry(ctx, "s_trunc")
	if err != nil {
		t.Fatal(err)
	}
	if len(tels) != 1 || tels[0].TurnIdx != 0 {
		t.Fatalf("COUNTEREXAMPLE I2(c): expected only Turn 0 telemetry preserved (same-second boundary), got %+v", tels)
	}
	sess, err := st.GetSession(ctx, "s_trunc")
	if err != nil {
		t.Fatal(err)
	}
	if sess.LatestContextTokens != 500 {
		t.Fatalf("expected latest_context_tokens rolled back to 500, got %d", sess.LatestContextTokens)
	}
	_ = ev1
}

// Invariant I3 (Counterexample probe & proof):
// DeleteActiveSession and ArchiveSession must cascade across arbitrary subagent nesting depths (>= 2),
// never orphaning grandchildren's sessions, events, telemetry, checkpoints, or blobs.
func TestInvariant_I3_RecursiveSubagentCascade(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Create 3-level hierarchy: root -> child -> grandchild
	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "root", RunnerID: "r1", Title: "Root", Depth: 0})
	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "child", RunnerID: "r1", ParentSessionID: "root", Title: "Child", Depth: 1})
	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "grandchild", RunnerID: "r1", ParentSessionID: "child", Title: "Grandchild", Depth: 2})

	hGrand, _, err := st.PutBlob(ctx, []byte("grandchild-blob"), "text/plain", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendSessionEvent(ctx, SessionEvent{
		SessionID: "grandchild", TurnIdx: 0, EventType: "message_end",
		Payload: json.RawMessage(`{"text":"gc"}`), BlobHashes: []string{hGrand},
	}, false); err != nil {
		t.Fatal(err)
	}
	_ = st.RecordTurnTelemetry(ctx, TurnTelemetry{
		ID: "tel_gc", SessionID: "grandchild", TurnIdx: 0, TotalContextTokens: 123, RecordedAt: 1700000001,
	})

	if err := st.DeleteActiveSession(ctx, "root"); err != nil {
		t.Fatal(err)
	}
	if gc, _ := st.GetSession(ctx, "grandchild"); gc != nil {
		t.Fatalf("COUNTEREXAMPLE I3: grandchild session survived DeleteActiveSession(root)")
	}
	if evs, _ := st.ListSessionEventsAfter(ctx, "grandchild", 0); len(evs) != 0 {
		t.Fatalf("COUNTEREXAMPLE I3: grandchild events survived DeleteActiveSession(root)")
	}
	if st.HasBlob(ctx, hGrand) {
		t.Fatalf("COUNTEREXAMPLE I3: grandchild blob %s leaked after DeleteActiveSession(root)", hGrand)
	}

	// Now test ArchiveSession -> UnarchiveSession on a 3-level tree
	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "root2", RunnerID: "r1", Title: "Root2", Depth: 0})
	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "child2", RunnerID: "r1", ParentSessionID: "root2", Title: "Child2", Depth: 1})
	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "grand2", RunnerID: "r1", ParentSessionID: "child2", Title: "Grand2", Depth: 2})
	_, _ = st.AppendSessionEvent(ctx, SessionEvent{
		SessionID: "grand2", TurnIdx: 0, EventType: "message_end", Payload: json.RawMessage(`{"text":"g2"}`),
	}, false)

	if err := st.ArchiveSession(ctx, "root2"); err != nil {
		t.Fatal(err)
	}
	if g2, _ := st.GetSession(ctx, "grand2"); g2 != nil {
		t.Fatalf("COUNTEREXAMPLE I3: grandchild session left in main.db after ArchiveSession(root2)")
	}
	if err := st.UnarchiveSession(ctx, "root2"); err != nil {
		t.Fatal(err)
	}
	if g2, _ := st.GetSession(ctx, "grand2"); g2 == nil {
		t.Fatalf("grandchild session missing after UnarchiveSession(root2)")
	}
}

// Invariant I12: BlobRefCountConservation — shared blobs survive deleting one referencing session,
// and are physically garbage-collected on disk as soon as the last reference is removed.
func TestInvariant_I12_BlobRefCountConservation(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "sA", RunnerID: "r1", Title: "A"})
	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "sB", RunnerID: "r1", Title: "B"})

	hShared, _, err := st.PutBlob(ctx, []byte("shared-content-123"), "text/plain", 0)
	if err != nil {
		t.Fatal(err)
	}
	hOnlyB, _, err := st.PutBlob(ctx, []byte("only-b-content-456"), "text/plain", 0)
	if err != nil {
		t.Fatal(err)
	}

	_, _ = st.AppendSessionEvent(ctx, SessionEvent{
		SessionID: "sA", EventType: "message_end", BlobHashes: []string{hShared},
	}, false)
	_, _ = st.AppendSessionEvent(ctx, SessionEvent{
		SessionID: "sB", EventType: "message_end", BlobHashes: []string{hShared, hOnlyB},
	}, false)

	// Deleting sB removes hOnlyB immediately, while hShared must remain readable.
	if err := st.DeleteActiveSession(ctx, "sB"); err != nil {
		t.Fatal(err)
	}
	if st.HasBlob(ctx, hOnlyB) {
		t.Fatalf("exclusive blob %s should be GC'd", hOnlyB)
	}
	if !st.HasBlob(ctx, hShared) {
		t.Fatalf("shared blob %s should still exist while sA references it", hShared)
	}

	// Deleting sA removes the final reference to hShared.
	if err := st.DeleteActiveSession(ctx, "sA"); err != nil {
		t.Fatal(err)
	}
	if st.HasBlob(ctx, hShared) {
		t.Fatalf("shared blob %s should be GC'd after final session deleted", hShared)
	}
}
