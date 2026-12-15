package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

func TestChildSessionMetaBubblesToParentSubscribers(t *testing.T) {
	srv, ts, st := newTestServer(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	parent, err := st.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID: "sess_parent_bubble", RunnerID: "run_1", Title: "Parent",
	})
	if err != nil {
		t.Fatalf("create parent session: %v", err)
	}
	child, err := st.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID:               "sess_child_bubble",
		RunnerID:         "run_1",
		ParentSessionID:  parent.ID,
		ParentToolCallID: "tc_sub_bubble",
		Depth:            1,
		Title:            "[explore] scan repo",
		AgentProfileSlug: "explore",
		ProviderID:       "prov_1",
		ModelID:          "model_1",
		ThinkingEffort:   "high",
		Status:           "running",
	})
	if err != nil {
		t.Fatalf("create child session: %v", err)
	}

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/client"
	cws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial client ws: %v", err)
	}
	defer cws.Close(websocket.StatusNormalClosure, "")

	subEnv, _ := protocol.NewEnvelope(protocol.TypeClientSubscribe, protocol.ClientSubscribePayload{SessionID: parent.ID})
	subRaw, _ := json.Marshal(subEnv)
	if err := cws.Write(ctx, websocket.MessageText, subRaw); err != nil {
		t.Fatalf("subscribe: %v", err)
	}

	srv.bubbleChildSessionMeta(ctx, &child)

	_, rawMsg, err := cws.Read(ctx)
	if err != nil {
		t.Fatalf("read bubbled event: %v", err)
	}
	var env protocol.Envelope
	if err := json.Unmarshal(rawMsg, &env); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	if env.Type != protocol.TypeSessionEvent || env.SessionID != parent.ID {
		t.Fatalf("unexpected envelope type=%q session=%q", env.Type, env.SessionID)
	}
	var ev store.SessionEvent
	if err := json.Unmarshal(env.Payload, &ev); err != nil {
		t.Fatalf("decode session event: %v", err)
	}
	if ev.EventType != "subagent_session" {
		t.Fatalf("expected subagent_session event, got %q", ev.EventType)
	}
	var payload struct {
		SubagentSession *store.SessionRecord `json:"subagent_session"`
	}
	if err := json.Unmarshal(ev.Payload, &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if payload.SubagentSession == nil {
		t.Fatal("missing subagent_session in payload")
	}
	got := payload.SubagentSession
	if got.ID != child.ID || got.ParentToolCallID != "tc_sub_bubble" || got.ThinkingEffort != "high" || got.ModelID != "model_1" || got.RunnerID != "run_1" {
		t.Fatalf("unexpected bubbled child session: %+v", got)
	}

	// Child session deltas are only delivered to explicitly subscribed clients;
	// unsubscribing must stop further delivery on this connection.
	// Persist one child event first so the subscription replay is deterministic (no read race).
	if _, err := st.AppendSessionEvent(ctx, store.SessionEvent{
		SessionID: child.ID,
		EventType: "message_update",
		Payload:   json.RawMessage(`{"delta":"chunk"}`),
	}, false); err != nil {
		t.Fatalf("append child event: %v", err)
	}
	childSubEnv, _ := protocol.NewEnvelope(protocol.TypeClientSubscribe, protocol.ClientSubscribePayload{SessionID: child.ID})
	childSubRaw, _ := json.Marshal(childSubEnv)
	if err := cws.Write(ctx, websocket.MessageText, childSubRaw); err != nil {
		t.Fatalf("subscribe child: %v", err)
	}
	_, childRaw, err := cws.Read(ctx)
	if err != nil {
		t.Fatalf("read child event: %v", err)
	}
	var childGot protocol.Envelope
	if err := json.Unmarshal(childRaw, &childGot); err != nil {
		t.Fatalf("decode child envelope: %v", err)
	}
	if childGot.SessionID != child.ID {
		t.Fatalf("expected child event for %s, got %s", child.ID, childGot.SessionID)
	}

	childEv := store.SessionEvent{
		SessionID: child.ID,
		EventType: "message_update",
		Payload:   json.RawMessage(`{"delta":"chunk"}`),
		CreatedAt: time.Now().UnixMilli(),
	}
	childEnv, _ := protocol.NewEnvelope(protocol.TypeSessionEvent, childEv)
	childEnv.SessionID = child.ID
	childEnv.RunnerID = child.RunnerID
	unsubEnv, _ := protocol.NewEnvelope(protocol.TypeClientUnsubscribe, protocol.ClientUnsubscribePayload{SessionID: child.ID})
	unsubRaw, _ := json.Marshal(unsubEnv)
	if err := cws.Write(ctx, websocket.MessageText, unsubRaw); err != nil {
		t.Fatalf("unsubscribe: %v", err)
	}
	// Wait for the server read loop to process the unsubscribe frame.
	time.Sleep(80 * time.Millisecond)
	srv.broadcastSessionEvent(ctx, child.ID, childEnv)

	readCtx, readCancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer readCancel()
	if _, _, err := cws.Read(readCtx); err == nil {
		t.Fatal("expected no child event after client.unsubscribe")
	}
}
