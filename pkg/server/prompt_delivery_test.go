package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nex-harness/nex/pkg/protocol"
)

func readRunnerEnvelope(t *testing.T, ctx context.Context, ws *websocket.Conn, timeout time.Duration) (protocol.Envelope, bool) {
	t.Helper()
	readCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	_, raw, err := ws.Read(readCtx)
	if err != nil {
		return protocol.Envelope{}, false
	}
	var env protocol.Envelope
	if json.Unmarshal(raw, &env) != nil {
		return protocol.Envelope{}, false
	}
	return env, true
}

func TestPromptAckTimeoutPersistsMessageAndSyncsHistoryBeforeNextPrompt(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	srv, ts, st := newTestServer(t, nil)
	t.Cleanup(func() { _ = srv.Close() })
	srv.promptAckTimeout = 200 * time.Millisecond

	wsBase := "ws" + strings.TrimPrefix(ts.URL, "http")
	clientWS, _, err := websocket.Dial(ctx, wsBase+"/ws/client", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer clientWS.Close(websocket.StatusNormalClosure, "")

	hello := protocol.RunnerHelloPayload{
		RunnerID: "run_ack",
		Name:     "Ack Runner",
		OS:       "darwin",
		Arch:     "arm64",
		Version:  "0.13.0",
	}
	runnerWS, _ := dialTestRunnerHello(t, ctx, wsBase+"/ws/runner", hello)
	defer runnerWS.Close(websocket.StatusNormalClosure, "")

	firstPrompt, _ := protocol.NewEnvelope(protocol.TypeSessionPrompt, protocol.PromptPayload{
		SessionID: "sess_ack",
		RunnerID:  "run_ack",
		PromptID:  "p1",
		Text:      "first message lost",
	})
	writeClientEnv(t, ctx, clientWS, firstPrompt)

	// Runner receives the prompt but never acknowledges (half-open connection).
	got := readRunnerFrameOfType(t, ctx, runnerWS, protocol.TypeSessionPrompt)
	if got.SessionID != "sess_ack" || !strings.Contains(string(got.Payload), "first message lost") {
		t.Fatalf("unexpected prompt frame: %s", string(got.Payload))
	}

	waitUntil(t, 3*time.Second, func() bool {
		evs, err := st.ListSessionEventsAfter(ctx, "sess_ack", 0)
		if err != nil || len(evs) < 2 {
			return false
		}
		last := evs[len(evs)-1]
		if last.EventType != "agent_end" || !strings.Contains(string(last.Payload), "did not acknowledge") {
			return false
		}
		srv.mu.RLock()
		dirty := srv.pendingHistorySync["sess_ack"]
		srv.mu.RUnlock()
		return dirty
	}, "dispatch failure persistence and history sync marker")

	evs, err := st.ListSessionEventsAfter(ctx, "sess_ack", 0)
	if err != nil {
		t.Fatal(err)
	}
	if evs[0].EventType != "message_end" || !strings.Contains(string(evs[0].Payload), "first message lost") {
		t.Fatalf("expected persisted user message event, got %s", string(evs[0].Payload))
	}
	rec, err := st.GetSession(ctx, "sess_ack")
	if err != nil || rec == nil || rec.Status != "idle" {
		t.Fatalf("expected session idle after dispatch failure, got %+v err=%v", rec, err)
	}

	// The dead runner connection was evicted so a fresh connection can register.
	waitUntil(t, 2*time.Second, func() bool {
		srv.mu.RLock()
		defer srv.mu.RUnlock()
		return srv.runners["run_ack"] == nil
	}, "dead runner eviction")

	runnerWS2, _ := dialTestRunnerHello(t, ctx, wsBase+"/ws/runner", hello)
	defer runnerWS2.Close(websocket.StatusNormalClosure, "")

	secondPrompt, _ := protocol.NewEnvelope(protocol.TypeSessionPrompt, protocol.PromptPayload{
		SessionID: "sess_ack",
		RunnerID:  "run_ack",
		PromptID:  "p2",
		Text:      "继续",
	})
	writeClientEnv(t, ctx, clientWS, secondPrompt)

	// Before dispatching the next prompt the Server resyncs the authoritative history,
	// so the Runner's restored context includes the previously failed user message.
	var sawSync, sawPrompt bool
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !(sawSync && sawPrompt) {
		env, ok := readRunnerEnvelope(t, ctx, runnerWS2, 300*time.Millisecond)
		if !ok {
			continue
		}
		switch env.Type {
		case protocol.TypeSessionForkSync:
			var payload protocol.SessionForkSyncPayload
			if err := json.Unmarshal(env.Payload, &payload); err != nil {
				t.Fatalf("decode fork sync: %v", err)
			}
			if len(payload.Events) == 0 || !strings.Contains(string(payload.Events[0].Payload), "first message lost") {
				t.Fatalf("expected history sync to include the failed user message, got %+v", payload.Events)
			}
			sawSync = true
			reply, _ := protocol.NewEnvelope(protocol.TypeSessionForkSync, map[string]any{"ok": true, "session_id": "sess_ack"})
			reply.ReplyTo = env.ID
			rawReply, _ := json.Marshal(reply)
			if err := runnerWS2.Write(ctx, websocket.MessageText, rawReply); err != nil {
				t.Fatal(err)
			}
		case protocol.TypeSessionPrompt:
			if !strings.Contains(string(env.Payload), "继续") {
				t.Fatalf("unexpected prompt payload: %s", string(env.Payload))
			}
			sawPrompt = true
			ack, _ := protocol.NewEnvelope(protocol.TypeSessionPromptAck, protocol.PromptAckPayload{SessionID: "sess_ack"})
			ack.ReplyTo = env.ID
			ack.SessionID = "sess_ack"
			ack.RunnerID = "run_ack"
			rawAck, _ := json.Marshal(ack)
			if err := runnerWS2.Write(ctx, websocket.MessageText, rawAck); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !sawSync {
		t.Fatal("runner did not receive session history sync before next prompt")
	}
	if !sawPrompt {
		t.Fatal("runner did not receive the next prompt")
	}

	// The acknowledged prompt must not be failed by the ack timer.
	time.Sleep(3 * srv.promptAckTimeout)
	evs, _ = st.ListSessionEventsAfter(ctx, "sess_ack", 0)
	if len(evs) != 2 {
		t.Fatalf("acknowledged prompt should not append failure events, got %d events", len(evs))
	}
}

func TestPromptDuplicateIDIsIgnored(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	srv, ts, _ := newTestServer(t, nil)
	t.Cleanup(func() { _ = srv.Close() })
	srv.promptAckTimeout = 2 * time.Second

	wsBase := "ws" + strings.TrimPrefix(ts.URL, "http")
	clientWS, _, err := websocket.Dial(ctx, wsBase+"/ws/client", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer clientWS.Close(websocket.StatusNormalClosure, "")

	runnerWS, _ := dialTestRunnerHello(t, ctx, wsBase+"/ws/runner", protocol.RunnerHelloPayload{
		RunnerID: "run_dup",
		Name:     "Dup Runner",
		OS:       "darwin",
		Arch:     "arm64",
		Version:  "0.13.0",
	})
	defer runnerWS.Close(websocket.StatusNormalClosure, "")

	payload := protocol.PromptPayload{
		SessionID: "sess_dup",
		RunnerID:  "run_dup",
		PromptID:  "dup-prompt-1",
		Text:      "hello once",
	}
	first, _ := protocol.NewEnvelope(protocol.TypeSessionPrompt, payload)
	writeClientEnv(t, ctx, clientWS, first)
	got := readRunnerFrameOfType(t, ctx, runnerWS, protocol.TypeSessionPrompt)
	ack, _ := protocol.NewEnvelope(protocol.TypeSessionPromptAck, protocol.PromptAckPayload{SessionID: "sess_dup"})
	ack.ReplyTo = got.ID
	rawAck, _ := json.Marshal(ack)
	if err := runnerWS.Write(ctx, websocket.MessageText, rawAck); err != nil {
		t.Fatal(err)
	}

	// Reconnect retry reuses the same prompt_id and must not execute again.
	retry, _ := protocol.NewEnvelope(protocol.TypeSessionPrompt, payload)
	writeClientEnv(t, ctx, clientWS, retry)

	deadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) {
		env, ok := readRunnerEnvelope(t, ctx, runnerWS, 100*time.Millisecond)
		if !ok {
			continue
		}
		if env.Type == protocol.TypeSessionPrompt {
			t.Fatalf("duplicate prompt_id was dispatched twice: %s", string(env.Payload))
		}
	}
}
