package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", msg)
}

func writeClientEnv(t *testing.T, ctx context.Context, ws *websocket.Conn, env protocol.Envelope) {
	t.Helper()
	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatalf("write client frame: %v", err)
	}
}

func readRunnerFrameOfType(t *testing.T, ctx context.Context, ws *websocket.Conn, wantType string) protocol.Envelope {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		readCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		_, raw, err := ws.Read(readCtx)
		cancel()
		if err != nil {
			continue
		}
		var env protocol.Envelope
		if json.Unmarshal(raw, &env) != nil {
			continue
		}
		if env.Type == wantType {
			return env
		}
	}
	t.Fatalf("runner did not receive %s frame", wantType)
	return protocol.Envelope{}
}

func TestPromptAutoConnectsReverseDialRunnerAndWaitsForHello(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	srv, ts, st := newTestServer(t, nil)
	t.Cleanup(func() { _ = srv.Close() })
	srv.runnerConnectTimeout = 2 * time.Second

	// Reverse-dial target linked to the offline runner; dial addr is unreachable on purpose,
	// the test simulates the runner completing its hello registration after prompt dispatch waits.
	if _, err := st.UpsertReverseDialTarget(ctx, store.ReverseDialTargetRecord{
		ID: "rdt_auto_prompt", RunnerID: "run_rev_auto", DialAddr: "127.0.0.1:1", Enabled: true,
	}); err != nil {
		t.Fatalf("upsert reverse target: %v", err)
	}
	gotTarget, err := st.GetReverseDialTargetByRunner(ctx, "run_rev_auto")
	if err != nil || gotTarget == nil || gotTarget.ID != "rdt_auto_prompt" {
		t.Fatalf("GetReverseDialTargetByRunner = %+v err=%v", gotTarget, err)
	}

	wsBase := "ws" + strings.TrimPrefix(ts.URL, "http")
	clientWS, _, err := websocket.Dial(ctx, wsBase+"/ws/client", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer clientWS.Close(websocket.StatusNormalClosure, "")

	promptEnv, _ := protocol.NewEnvelope(protocol.TypeSessionPrompt, protocol.PromptPayload{
		SessionID: "sess_auto_prompt",
		RunnerID:  "run_rev_auto",
		Text:      "hello after auto-connect",
	})
	writeClientEnv(t, ctx, clientWS, promptEnv)

	// Prompt dispatch must be parked waiting for the runner to come online.
	waitUntil(t, time.Second, func() bool {
		srv.mu.RLock()
		defer srv.mu.RUnlock()
		return srv.pendingPrompts["sess_auto_prompt"] != nil
	}, "pending prompt registration")

	// Simulate the runner completing its WebSocket hello after the tunnel becomes available.
	runnerWS, _ := dialTestRunnerHello(t, ctx, wsBase+"/ws/runner", protocol.RunnerHelloPayload{
		RunnerID: "run_rev_auto",
		Name:     "Reverse Auto Runner",
		OS:       "darwin",
		Arch:     "arm64",
		Version:  "0.2.0",
	})
	defer runnerWS.Close(websocket.StatusNormalClosure, "")

	got := readRunnerFrameOfType(t, ctx, runnerWS, protocol.TypeSessionPrompt)
	if got.SessionID != "sess_auto_prompt" {
		t.Fatalf("expected prompt for sess_auto_prompt, got session=%q", got.SessionID)
	}
	if !strings.Contains(string(got.Payload), "hello after auto-connect") {
		t.Fatalf("prompt payload mismatch: %s", string(got.Payload))
	}
	waitUntil(t, time.Second, func() bool {
		srv.mu.RLock()
		defer srv.mu.RUnlock()
		return srv.pendingPrompts["sess_auto_prompt"] == nil
	}, "pending prompt cleanup")
}

func TestPromptAutoConnectTimeoutFailsAndFinalizes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	srv, ts, st := newTestServer(t, nil)
	t.Cleanup(func() { _ = srv.Close() })
	srv.runnerConnectTimeout = 150 * time.Millisecond

	if _, err := st.UpsertReverseDialTarget(ctx, store.ReverseDialTargetRecord{
		ID: "rdt_auto_timeout", RunnerID: "run_rev_timeout", DialAddr: "127.0.0.1:1", Enabled: true,
	}); err != nil {
		t.Fatalf("upsert reverse target: %v", err)
	}

	wsBase := "ws" + strings.TrimPrefix(ts.URL, "http")
	clientWS, _, err := websocket.Dial(ctx, wsBase+"/ws/client", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer clientWS.Close(websocket.StatusNormalClosure, "")

	promptEnv, _ := protocol.NewEnvelope(protocol.TypeSessionPrompt, protocol.PromptPayload{
		SessionID: "sess_auto_timeout",
		RunnerID:  "run_rev_timeout",
		Text:      "will time out",
	})
	writeClientEnv(t, ctx, clientWS, promptEnv)

	// Expect agent_end error broadcast to the subscribed client.
	deadline := time.Now().Add(3 * time.Second)
	gotAgentEnd := false
	for time.Now().Before(deadline) && !gotAgentEnd {
		readCtx, readCancel := context.WithTimeout(ctx, 500*time.Millisecond)
		_, raw, rErr := clientWS.Read(readCtx)
		readCancel()
		if rErr != nil {
			continue
		}
		var env protocol.Envelope
		if json.Unmarshal(raw, &env) != nil || env.Type != protocol.TypeSessionEvent {
			continue
		}
		var se store.SessionEvent
		if json.Unmarshal(env.Payload, &se) == nil && se.EventType == "agent_end" && se.SessionID == "sess_auto_timeout" {
			if !strings.Contains(string(se.Payload), "error") || !strings.Contains(string(se.Payload), "come online") {
				t.Fatalf("unexpected timeout agent_end payload: %s", string(se.Payload))
			}
			gotAgentEnd = true
		}
	}
	if !gotAgentEnd {
		t.Fatal("expected timeout agent_end error event")
	}
	rec, _ := st.GetSession(ctx, "sess_auto_timeout")
	if rec == nil || rec.Status != "idle" {
		t.Fatalf("expected session idle after timeout, got %+v", rec)
	}
}

func TestAbortCancelsPendingPromptBeforeRunnerConnects(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	srv, ts, st := newTestServer(t, nil)
	t.Cleanup(func() { _ = srv.Close() })
	srv.runnerConnectTimeout = 2 * time.Second

	if _, err := st.UpsertReverseDialTarget(ctx, store.ReverseDialTargetRecord{
		ID: "rdt_auto_abort", RunnerID: "run_rev_abort", DialAddr: "127.0.0.1:1", Enabled: true,
	}); err != nil {
		t.Fatalf("upsert reverse target: %v", err)
	}

	wsBase := "ws" + strings.TrimPrefix(ts.URL, "http")
	clientWS, _, err := websocket.Dial(ctx, wsBase+"/ws/client", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer clientWS.Close(websocket.StatusNormalClosure, "")

	promptEnv, _ := protocol.NewEnvelope(protocol.TypeSessionPrompt, protocol.PromptPayload{
		SessionID: "sess_auto_abort",
		RunnerID:  "run_rev_abort",
		Text:      "abort me while waiting",
	})
	writeClientEnv(t, ctx, clientWS, promptEnv)

	waitUntil(t, time.Second, func() bool {
		srv.mu.RLock()
		defer srv.mu.RUnlock()
		return srv.pendingPrompts["sess_auto_abort"] != nil
	}, "pending prompt registration")

	abortEnv, _ := protocol.NewEnvelope(protocol.TypeSessionAbort, map[string]any{})
	abortEnv.SessionID = "sess_auto_abort"
	writeClientEnv(t, ctx, clientWS, abortEnv)

	// Client receives the aborted agent_end event and the session is finalized.
	deadline := time.Now().Add(3 * time.Second)
	gotAbortedEnd := false
	for time.Now().Before(deadline) && !gotAbortedEnd {
		readCtx, readCancel := context.WithTimeout(ctx, 500*time.Millisecond)
		_, raw, rErr := clientWS.Read(readCtx)
		readCancel()
		if rErr != nil {
			continue
		}
		var env protocol.Envelope
		if json.Unmarshal(raw, &env) != nil || env.Type != protocol.TypeSessionEvent {
			continue
		}
		var se store.SessionEvent
		if json.Unmarshal(env.Payload, &se) == nil && se.EventType == "agent_end" && se.SessionID == "sess_auto_abort" {
			if !strings.Contains(string(se.Payload), "aborted") {
				t.Fatalf("expected aborted agent_end, got %s", string(se.Payload))
			}
			gotAbortedEnd = true
		}
	}
	if !gotAbortedEnd {
		t.Fatal("expected aborted agent_end after canceling pending prompt")
	}
	rec, _ := st.GetSession(ctx, "sess_auto_abort")
	if rec == nil || rec.Status != "idle" {
		t.Fatalf("expected session idle after abort, got %+v", rec)
	}

	// Even if the runner now comes online, the canceled prompt must never be dispatched.
	runnerWS, _ := dialTestRunnerHello(t, ctx, wsBase+"/ws/runner", protocol.RunnerHelloPayload{
		RunnerID: "run_rev_abort",
		Name:     "Reverse Abort Runner",
		OS:       "darwin",
		Arch:     "arm64",
		Version:  "0.2.0",
	})
	defer runnerWS.Close(websocket.StatusNormalClosure, "")
	shortCtx, shortCancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer shortCancel()
	for {
		_, raw, rErr := runnerWS.Read(shortCtx)
		if rErr != nil {
			break
		}
		var env protocol.Envelope
		if json.Unmarshal(raw, &env) == nil && env.Type == protocol.TypeSessionPrompt {
			t.Fatalf("canceled prompt must not be dispatched, got %s", string(raw))
		}
	}
}

func TestSteerAutoConnectsReverseDialRunner(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	srv, ts, st := newTestServer(t, nil)
	t.Cleanup(func() { _ = srv.Close() })
	srv.runnerConnectTimeout = 2 * time.Second

	if _, err := st.UpsertReverseDialTarget(ctx, store.ReverseDialTargetRecord{
		ID: "rdt_auto_steer", RunnerID: "run_rev_steer", DialAddr: "127.0.0.1:1", Enabled: true,
	}); err != nil {
		t.Fatalf("upsert reverse target: %v", err)
	}
	if _, err := st.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID: "sess_auto_steer", RunnerID: "run_rev_steer", Title: "Steer Target", Status: "running",
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	wsBase := "ws" + strings.TrimPrefix(ts.URL, "http")
	clientWS, _, err := websocket.Dial(ctx, wsBase+"/ws/client", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer clientWS.Close(websocket.StatusNormalClosure, "")

	steerEnv, _ := protocol.NewEnvelope(protocol.TypeSessionSteer, map[string]any{
		"session_id": "sess_auto_steer",
		"text":       "pivot after reconnect",
	})
	steerEnv.SessionID = "sess_auto_steer"
	writeClientEnv(t, ctx, clientWS, steerEnv)
	time.Sleep(50 * time.Millisecond)

	runnerWS, _ := dialTestRunnerHello(t, ctx, wsBase+"/ws/runner", protocol.RunnerHelloPayload{
		RunnerID: "run_rev_steer",
		Name:     "Reverse Steer Runner",
		OS:       "darwin",
		Arch:     "arm64",
		Version:  "0.2.0",
	})
	defer runnerWS.Close(websocket.StatusNormalClosure, "")

	got := readRunnerFrameOfType(t, ctx, runnerWS, protocol.TypeSessionSteer)
	if got.SessionID != "sess_auto_steer" || !strings.Contains(string(got.Payload), "pivot after reconnect") {
		t.Fatalf("unexpected steer frame: session=%q payload=%s", got.SessionID, string(got.Payload))
	}
}

func TestWakeTargetSignalsExistingWorkerWithoutTearingDownTunnel(t *testing.T) {
	worker := &reverseDialWorker{
		targetID:    "rdt_wake",
		reconnectCh: make(chan struct{}, 1),
		done:        make(chan struct{}),
	}
	m := &reverseDialManager{
		workers: map[string]*reverseDialWorker{"rdt_wake": worker},
		states:  map[string]reverseDialRuntimeState{},
	}
	m.WakeTarget(store.ReverseDialTargetRecord{
		ID: "rdt_wake", DialAddr: "127.0.0.1:1", Enabled: true,
	})
	m.mu.Lock()
	got := m.workers["rdt_wake"]
	m.mu.Unlock()
	if got != worker {
		t.Fatal("WakeTarget must not replace a live worker")
	}
	select {
	case <-worker.reconnectCh:
	default:
		t.Fatal("expected WakeTarget to signal reconnectCh")
	}
}

func TestRESTSessionSteerAutoConnectsReverseDialRunner(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	srv, ts, st := newTestServer(t, nil)
	t.Cleanup(func() { _ = srv.Close() })
	srv.runnerConnectTimeout = 2 * time.Second

	if _, err := st.UpsertReverseDialTarget(ctx, store.ReverseDialTargetRecord{
		ID: "rdt_rest_steer", RunnerID: "run_rev_rest_steer", DialAddr: "127.0.0.1:1", Enabled: true,
	}); err != nil {
		t.Fatalf("upsert reverse target: %v", err)
	}
	if _, err := st.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID: "sess_rest_steer_auto", RunnerID: "run_rev_rest_steer", Title: "REST Steer Target", Status: "running",
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	respCh := make(chan *http.Response, 1)
	errCh := make(chan error, 1)
	go func() {
		resp, err := http.Post(
			ts.URL+"/api/v1/sessions/sess_rest_steer_auto/steer",
			"application/json",
			strings.NewReader(`{"text":"rest pivot after reconnect"}`),
		)
		if err != nil {
			errCh <- err
			return
		}
		respCh <- resp
	}()

	wsBase := "ws" + strings.TrimPrefix(ts.URL, "http")
	time.Sleep(60 * time.Millisecond)
	runnerWS, _ := dialTestRunnerHello(t, ctx, wsBase+"/ws/runner", protocol.RunnerHelloPayload{
		RunnerID: "run_rev_rest_steer",
		Name:     "Reverse REST Steer Runner",
		OS:       "darwin",
		Arch:     "arm64",
		Version:  "0.2.0",
	})
	defer runnerWS.Close(websocket.StatusNormalClosure, "")

	got := readRunnerFrameOfType(t, ctx, runnerWS, protocol.TypeSessionSteer)
	if got.SessionID != "sess_rest_steer_auto" || !strings.Contains(string(got.Payload), "rest pivot after reconnect") {
		t.Fatalf("unexpected REST steer frame: session=%q payload=%s", got.SessionID, string(got.Payload))
	}

	select {
	case resp := <-respCh:
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK from REST steer, got %d", resp.StatusCode)
		}
	case err := <-errCh:
		t.Fatalf("REST steer request failed: %v", err)
	case <-ctx.Done():
		t.Fatal("timed out waiting for REST steer response")
	}
}
