package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

func TestRedeliveryAcknowledgesOriginalSequenceOnlyOnce(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := New(Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	const sid = "s"
	if _, err := st.CreateOrUpdateSession(ctx, store.SessionRecord{ID: sid, RunnerID: "r"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendSessionEvent(ctx, store.SessionEvent{SessionID: sid, EventType: "message_end", Payload: json.RawMessage(`{}`)}, false); err != nil {
		t.Fatal(err)
	}
	delivery, err := protocol.NewEnvelope(protocol.TypeSessionEvent, store.SessionEvent{SessionID: sid, Seq: 1, CreatedAt: 100, EventType: "agent_start", Payload: json.RawMessage(`{"session_meta":{"id":"s","runner_id":"r","status":"running"}}`)})
	if err != nil {
		t.Fatal(err)
	}
	delivery.OutboxID = 91
	for i := 0; i < 2; i++ {
		conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws/runner", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		hello, _ := protocol.NewEnvelope(protocol.TypeRunnerHello, protocol.RunnerHelloPayload{RunnerID: "r", Name: "local"})
		if err := wsjson.Write(ctx, conn, hello); err != nil {
			t.Fatal(err)
		}
		var welcome protocol.Envelope
		if err := wsjson.Read(ctx, conn, &welcome); err != nil || welcome.Type != protocol.TypeRunnerWelcome {
			t.Fatalf("welcome: %v %s", err, welcome.Type)
		}
		if err := wsjson.Write(ctx, conn, delivery); err != nil {
			t.Fatal(err)
		}
		for {
			var frame protocol.Envelope
			if err := wsjson.Read(ctx, conn, &frame); err != nil {
				t.Fatal(err)
			}
			if frame.Type != protocol.TypeOutboxAck {
				continue
			}
			var ack protocol.OutboxAckPayload
			if err := json.Unmarshal(frame.Payload, &ack); err != nil || ack.AckSeq != 1 || ack.SessionID != sid || ack.OutboxID != 91 {
				t.Fatalf("bad ack: %+v err=%v", ack, err)
			}
			break
		}
		_ = conn.Close(websocket.StatusNormalClosure, "reconnect")
		// Simulate losing the first ACK before deleting the local delivery.
		if i == 0 {
			if _, err := st.CreateOrUpdateSession(ctx, store.SessionRecord{ID: sid, RunnerID: "r", Status: "idle"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	events, err := st.ListSessionEventsAfter(ctx, sid, 0)
	if err != nil || len(events) != 2 || events[1].Seq != 2 {
		t.Fatalf("history %+v, err=%v", events, err)
	}
	session, err := st.GetSession(ctx, sid)
	if err != nil || session.Status != "idle" {
		t.Fatalf("duplicate reopened session: %+v, err=%v", session, err)
	}
}
