package runner

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

func TestOutboxRetainedUntilMatchingAck(t *testing.T) {
	n := newSessionTestRunner(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var batch []store.SessionEvent
	for i := 0; i < 102; i++ {
		batch = append(batch, store.SessionEvent{SessionID: "a", EventType: "agent_end", Payload: json.RawMessage(`{}`)})
	}
	if _, err := n.store.AppendSessionEventsBatch(ctx, batch, true); err != nil {
		t.Fatal(err)
	}
	peer := attachLocalSessionSocket(t, n)
	flushed := make(chan struct{})
	go func() { defer close(flushed); n.flushOutbox(ctx) }()
	var last protocol.Envelope
	for i := 1; i <= 102; i++ {
		_, data, err := peer.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var frame protocol.Envelope
		if err := json.Unmarshal(data, &frame); err != nil {
			t.Fatal(err)
		}
		if frame.OutboxID <= last.OutboxID || frame.Seq != uint64(i) {
			t.Fatalf("replay out of order: %+v", frame)
		}
		last = frame
	}
	select {
	case <-flushed:
	case <-ctx.Done():
		t.Fatal("unacknowledged page loop")
	}
	n.recordAndEmitSessionEvent(ctx, "b", 1, "agent_end", json.RawMessage(`{}`), nil)
	_, data, err := peer.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var online protocol.Envelope
	if err := json.Unmarshal(data, &online); err != nil || online.OutboxID == 0 {
		t.Fatalf("online delivery has no ID: %s", data)
	}
	assertCount := func(count int) {
		t.Helper()
		rows, err := n.store.ListUnackedOutbox(ctx, 200)
		if err != nil || len(rows) != count {
			t.Fatalf("pending=%d want=%d err=%v", len(rows), count, err)
		}
	}
	ack := func(id int64, sid string, seq uint64) {
		env, _ := protocol.NewEnvelope(protocol.TypeOutboxAck, protocol.OutboxAckPayload{SessionID: sid, AckSeq: seq, OutboxID: id})
		n.handleServerFrame(ctx, env)
	}
	assertCount(103)
	ack(online.OutboxID, "a", 1)
	assertCount(103)
	ack(online.OutboxID, "b", 1)
	assertCount(102)
	ack(last.OutboxID, "a", last.Seq)
	ack(last.OutboxID, "a", last.Seq)
	assertCount(101)
}
