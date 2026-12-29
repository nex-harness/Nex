package channel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/appplugin"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

type mockBridge struct {
	mu              sync.Mutex
	onlineRunners   map[string]bool
	subs            map[string]func(sessionID string, ev store.SessionEvent)
	prompts         []protocol.PromptPayload
	aborted         []string
	approvals       []protocol.ApprovalResolvePayload
	uiResolves      []protocol.UIResolvePayload
	transcriptText  string
	onPrompt        func(p protocol.PromptPayload)
}

func newMockBridge() *mockBridge {
	return &mockBridge{
		onlineRunners: map[string]bool{"runner-1": true},
		subs:          make(map[string]func(sessionID string, ev store.SessionEvent)),
	}
}

func (b *mockBridge) DispatchSessionPrompt(ctx context.Context, p protocol.PromptPayload) (string, error) {
	b.mu.Lock()
	b.prompts = append(b.prompts, p)
	cb := b.onPrompt
	b.mu.Unlock()
	if cb != nil {
		go cb(p)
	}
	return p.SessionID, nil
}

func (b *mockBridge) AbortSessionHeadless(ctx context.Context, sessionID string) bool {
	b.mu.Lock()
	b.aborted = append(b.aborted, sessionID)
	b.mu.Unlock()
	return true
}

func (b *mockBridge) ResolveApprovalHeadless(ctx context.Context, sessionID string, payload protocol.ApprovalResolvePayload) error {
	b.mu.Lock()
	b.approvals = append(b.approvals, payload)
	b.mu.Unlock()
	return nil
}

func (b *mockBridge) ResolveUIPromptHeadless(ctx context.Context, sessionID string, payload protocol.UIResolvePayload) error {
	b.mu.Lock()
	b.uiResolves = append(b.uiResolves, payload)
	b.mu.Unlock()
	return nil
}

func (b *mockBridge) SubscribeSessionEvents(id string, fn func(sessionID string, ev store.SessionEvent)) {
	b.mu.Lock()
	b.subs[id] = fn
	b.mu.Unlock()
}

func (b *mockBridge) UnsubscribeSessionEvents(id string) {
	b.mu.Lock()
	delete(b.subs, id)
	b.mu.Unlock()
}

func (b *mockBridge) IsRunnerOnline(runnerID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.onlineRunners[runnerID]
}

func (b *mockBridge) TranscribeAudioBytes(ctx context.Context, filename string, data []byte) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.transcriptText, nil
}

func (b *mockBridge) emit(sessionID, evType string, payload any) {
	raw, _ := json.Marshal(payload)
	ev := store.SessionEvent{
		SessionID: sessionID,
		EventType: evType,
		Payload:   raw,
	}
	b.mu.Lock()
	subs := make([]func(string, store.SessionEvent), 0, len(b.subs))
	for _, fn := range b.subs {
		subs = append(subs, fn)
	}
	b.mu.Unlock()
	for _, fn := range subs {
		fn(sessionID, ev)
	}
}

type sentRecord struct {
	InstanceID string
	Op         string // "send" | "edit"
	MessageID  string
	Msg        OutboundMessage
}

func installMockChannelPlugin(t *testing.T, host *appplugin.Host, mockBaseURL string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "mock-im-driver")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	manifest := `{
		"id": "mock-im-driver",
		"name": "Mock IM Driver",
		"version": "1.0.0",
		"runtime": "js",
		"backend": "backend.js",
		"provides": ["im.channel"],
		"permissions": ["im:channel", "http:*", "ws:*", "secrets", "kv"],
		"channel": {
			"transports": ["http_poll", "websocket", "webhook"],
			"multi_instance": true,
			"capabilities": {
				"edit_message": true,
				"inline_buttons": true,
				"threads": true,
				"typing": true,
				"attachments": true,
				"max_text_len": 3800,
				"callback_data_max_bytes": 64
			}
		}
	}`
	backend := `
function apiBase() {
  return String(nex.config.api_base_url || "` + mockBaseURL + `").replace(/\/+$/, "");
}
exports.probe = function() {
  return { ok: true, bot_name: "MockBot-" + nex.instanceId, username: "mock_" + nex.instanceId };
};
exports.buildPollRequest = function(cursor) {
  var c = cursor ? Number(cursor) : 0;
  return {
    method: "GET",
    url: apiBase() + "/poll?instance=" + encodeURIComponent(nex.instanceId) + "&token=" + encodeURIComponent(nex.secrets.get("bot_token") || "") + "&cursor=" + c,
    timeout_ms: 5000
  };
};
exports.parsePollResponse = function(resp, cursor) {
  var data = JSON.parse(resp.body || "{}");
  return { events: data.events || [], next_cursor: data.next_cursor };
};
exports.getWSConfig = function(state) {
  var wsUrl = String(nex.config.ws_url || "");
  return { url: wsUrl, heartbeat_interval_ms: 200 };
};
exports.onWSOpen = function(state) {
  return { send_frames: [JSON.stringify({ op: "hello", instance: nex.instanceId })] };
};
exports.onWSHeartbeat = function(state) {
  return { send_frames: [JSON.stringify({ op: "ping" })] };
};
exports.onWSMessage = function(frame, state) {
  var msg = JSON.parse(frame);
  if (msg.type === "inbound") {
    return { events: [msg.event], state_patch: { last_seq: msg.seq } };
  }
  return {};
};
exports.onWebhook = function(req) {
  var expected = nex.secrets.get("webhook_secret") || "";
  if (expected && (req.headers["x-secret"] || "") !== expected) {
    return { status: 401, body: JSON.stringify({ error: "unauthorized" }) };
  }
  var parsed = JSON.parse(req.body || "{}");
  return { status: 200, body: JSON.stringify({ ok: true }), events: parsed.events || [] };
};
exports.send = function(msg) {
  var resp = nex.http.fetch({
    method: "POST",
    url: apiBase() + "/send?instance=" + encodeURIComponent(nex.instanceId),
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(msg)
  });
  return JSON.parse(resp.body || "{}");
};
exports.edit = function(messageId, msg) {
  nex.http.fetch({
    method: "POST",
    url: apiBase() + "/edit?instance=" + encodeURIComponent(nex.instanceId) + "&message_id=" + encodeURIComponent(messageId),
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(msg)
  });
  return { ok: true };
};
`
	_ = os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "backend.js"), []byte(backend), 0o600)
	if _, err := host.InstallFromDir(context.Background(), dir); err != nil {
		t.Fatalf("install mock plugin: %v", err)
	}
}

func TestChannelBindStreamingSealApprovalAndRunningGuard(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	_ = st.UpsertRunner(ctx, store.RunnerRecord{
		ID:               "runner-1",
		Name:             "Local Dev",
		Status:           "online",
		WorkspaceDefault: "/repo/demo",
	})

	var sentMu sync.Mutex
	var sent []sentRecord
	msgSeq := 0
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg OutboundMessage
		_ = json.NewDecoder(r.Body).Decode(&msg)
		sentMu.Lock()
		defer sentMu.Unlock()
		if r.URL.Path == "/send" {
			msgSeq++
			id := "m_" + string(rune('0'+msgSeq))
			sent = append(sent, sentRecord{InstanceID: r.URL.Query().Get("instance"), Op: "send", MessageID: id, Msg: msg})
			_ = json.NewEncoder(w).Encode(map[string]string{"message_id": id})
			return
		}
		if r.URL.Path == "/edit" {
			sent = append(sent, sentRecord{InstanceID: r.URL.Query().Get("instance"), Op: "edit", MessageID: r.URL.Query().Get("message_id"), Msg: msg})
			_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
			return
		}
	}))
	defer mockSrv.Close()

	pluginHost := appplugin.NewHost(st, mockSrv.Client())
	installMockChannelPlugin(t, pluginHost, mockSrv.URL)

	bridge := newMockBridge()
	hub := NewHub(st, pluginHost, bridge, mockSrv.Client())
	hub.SetStreamFlushInterval(20 * time.Millisecond)
	defer hub.Close()

	inst := store.ChannelInstanceRecord{
		ID:       "bot_1",
		PluginID: "mock-im-driver",
		Name:     "Bot One",
		Enabled:  true,
		Config:   map[string]any{"transport": "webhook", "api_base_url": mockSrv.URL},
		Policy: store.ChannelInstancePolicy{
			AllowedRunners:        []string{"runner-1"},
			MaxPermissionMode:     "interactive",
			DefaultPermissionMode: "interactive",
			ReplyMode:             "streaming",
		},
	}
	if err := st.UpsertChannelInstance(ctx, inst, map[string]string{"bot_token": "tok1", "webhook_secret": "sec1"}); err != nil {
		t.Fatalf("upsert instance: %v", err)
	}
	_, m, _ := pluginHost.LoadPluginAndManifest(ctx, "mock-im-driver")
	secs := map[string]string{"bot_token": "tok1", "webhook_secret": "sec1"}

	// 1. Unbound user message must be rejected with bind guidance and NOT dispatch any prompt.
	if err := hub.HandleInbound(ctx, inst, m, secs, InboundEvent{
		EventID: "ev1", ChatType: "private", ChatID: "u1", UserID: "u1", Text: "hello",
	}); err != nil {
		t.Fatalf("unbound inbound: %v", err)
	}
	if len(bridge.prompts) != 0 {
		t.Fatalf("expected 0 prompts for unbound user")
	}

	// 2. Bind using one-time code.
	bc, err := hub.CreateBindCode(ctx, "bot_1")
	if err != nil {
		t.Fatalf("create bind code: %v", err)
	}
	if err := hub.HandleInbound(ctx, inst, m, secs, InboundEvent{
		EventID: "ev2", ChatType: "private", ChatID: "u1", UserID: "u1", DisplayName: "alice", Text: "/bind " + bc.Code,
	}); err != nil {
		t.Fatalf("bind inbound: %v", err)
	}

	// 3. Send prompt -> verify streaming -> approval seal -> running-session guard -> button resolve -> final answer!
	if err := hub.HandleInbound(ctx, inst, m, secs, InboundEvent{
		EventID: "ev3", ChatType: "private", ChatID: "u1", UserID: "u1", Text: "fix tests",
	}); err != nil {
		t.Fatalf("prompt inbound: %v", err)
	}
	if len(bridge.prompts) != 1 {
		t.Fatalf("expected 1 prompt dispatched, got %d", len(bridge.prompts))
	}
	sessID := bridge.prompts[0].SessionID

	// Emit streaming delta before approval.
	bridge.emit(sessID, string(agent.EventAgentStart), agent.Event{Type: agent.EventAgentStart})
	bridge.emit(sessID, string(agent.EventMessageUpdate), agent.Event{
		Type: agent.EventMessageUpdate, DeltaKind: "text", Delta: "Checking files...",
	})

	// Zcode-aligned running-session guard: sending another plain message while running must be rejected!
	if err := hub.HandleInbound(ctx, inst, m, secs, InboundEvent{
		EventID: "ev4", ChatType: "private", ChatID: "u1", UserID: "u1", Text: "second msg while running",
	}); err != nil {
		t.Fatalf("running msg inbound: %v", err)
	}
	if len(bridge.prompts) != 1 {
		t.Fatalf("expected running-session guard to block second prompt, got %d", len(bridge.prompts))
	}

	// Emit approval_requested -> must seal the streaming message and send a separate approval message with buttons!
	bridge.emit(sessID, string(agent.EventApprovalRequested), agent.Event{
		Type:       agent.EventApprovalRequested,
		ApprovalID: "apr_1",
		ToolName:   "bash",
		ToolArgs:   json.RawMessage(`{"command":"go test ./..."}`),
	})

	sentMu.Lock()
	var approvalCB string
	var approvalMsgID string
	for _, s := range sent {
		if s.Op == "send" && s.Msg.Selection != nil && s.Msg.Selection.Action == "approval" {
			approvalCB = s.Msg.Selection.Options[0].CallbackData
			approvalMsgID = s.MessageID
		}
	}
	sentMu.Unlock()
	if approvalCB == "" {
		t.Fatalf("expected approval message with inline buttons, sent=%+v", sent)
	}

	// Click Approve button callback -> resolves approval via bridge.
	if err := hub.HandleInbound(ctx, inst, m, secs, InboundEvent{
		EventID: "ev5", Kind: "callback", ChatType: "private", ChatID: "u1", UserID: "u1",
		MessageID: approvalMsgID, CallbackData: approvalCB,
	}); err != nil {
		t.Fatalf("approval callback: %v", err)
	}
	if len(bridge.approvals) != 1 || !bridge.approvals[0].Approved || bridge.approvals[0].ApprovalID != "apr_1" {
		t.Fatalf("expected approval resolved via bridge, got %+v", bridge.approvals)
	}

	// Emit post-approval text + agent_end -> must create a NEW message (not overwrite sealed streaming message)!
	bridge.emit(sessID, string(agent.EventMessageUpdate), agent.Event{
		Type: agent.EventMessageUpdate, DeltaKind: "text", Delta: "All tests passed!",
	})
	bridge.emit(sessID, string(agent.EventMessageEnd), agent.Event{
		Type: agent.EventMessageEnd,
		Message: &ai.Message{
			Role:    "assistant",
			Content: []ai.ContentBlock{{Type: "text", Text: "All tests passed!"}},
		},
	})
	bridge.emit(sessID, string(agent.EventAgentEnd), agent.Event{Type: agent.EventAgentEnd})

	sentMu.Lock()
	foundFinal := false
	for _, s := range sent {
		if strings.Contains(s.Msg.Text, "All tests passed!") {
			foundFinal = true
		}
	}
	sentMu.Unlock()
	if !foundFinal {
		t.Fatalf("expected final response message delivered")
	}

	// 4. Test Webhook secret enforcement.
	badResp, err := hub.HandleWebhook(ctx, "bot_1", WebhookRequest{
		Method: "POST", Headers: map[string]string{"x-secret": "wrong"}, Body: `{"events":[]}`,
	})
	if err != nil || badResp.Status != 401 {
		t.Fatalf("expected 401 on wrong webhook secret, got resp=%+v err=%v", badResp, err)
	}
	okResp, err := hub.HandleWebhook(ctx, "bot_1", WebhookRequest{
		Method: "POST", Headers: map[string]string{"x-secret": "sec1"}, Body: `{"events":[{"event_id":"wh1","chat_type":"private","chat_id":"u1","user_id":"u1","text":"/status"}]}`,
	})
	if err != nil || okResp.Status != 200 {
		t.Fatalf("expected 200 on valid webhook secret, got resp=%+v err=%v", okResp, err)
	}
}

func TestChannelPollAndWebSocketTransports(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	var mu sync.Mutex
	pollCalls := 0
	var sentToPollBot []OutboundMessage
	var sentToWSBot []OutboundMessage
	wsHeartbeats := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/poll":
			mu.Lock()
			pollCalls++
			callNum := pollCalls
			mu.Unlock()
			if callNum == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"next_cursor": 101,
					"events": []InboundEvent{{
						EventID: "p1", ChatType: "private", ChatID: "u_poll", UserID: "u_poll", Text: "hi",
					}},
				})
				return
			}
			// Idle long-poll response on subsequent iterations
			time.Sleep(50 * time.Millisecond)
			_ = json.NewEncoder(w).Encode(map[string]any{"next_cursor": 101, "events": []InboundEvent{}})

		case "/ws":
			ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			defer ws.Close(websocket.StatusNormalClosure, "done")
			// Send one inbound event immediately
			inboundFrame, _ := json.Marshal(map[string]any{
				"type": "inbound",
				"seq":  7,
				"event": InboundEvent{
					EventID: "ws1", ChatType: "private", ChatID: "u_ws", UserID: "u_ws", Text: "hello ws",
				},
			})
			_ = ws.Write(r.Context(), websocket.MessageText, inboundFrame)
			for {
				_, data, err := ws.Read(r.Context())
				if err != nil {
					return
				}
				if strings.Contains(string(data), `"ping"`) {
					mu.Lock()
					wsHeartbeats++
					mu.Unlock()
				}
			}

		case "/send":
			var msg OutboundMessage
			_ = json.NewDecoder(r.Body).Decode(&msg)
			mu.Lock()
			if r.URL.Query().Get("instance") == "bot_poll" {
				sentToPollBot = append(sentToPollBot, msg)
			} else {
				sentToWSBot = append(sentToWSBot, msg)
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]string{"message_id": "m1"})
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"

	pluginHost := appplugin.NewHost(st, srv.Client())
	installMockChannelPlugin(t, pluginHost, srv.URL)
	bridge := newMockBridge()
	hub := NewHub(st, pluginHost, bridge, srv.Client())
	defer hub.Close()

	// Two independent bot instances backed by the same im.channel plugin: one using http_poll, one using websocket!
	_ = st.UpsertChannelInstance(ctx, store.ChannelInstanceRecord{
		ID: "bot_poll", PluginID: "mock-im-driver", Name: "Poll Bot", Enabled: true,
		Config: map[string]any{"transport": "http_poll", "api_base_url": srv.URL},
	}, map[string]string{"bot_token": "tok_poll"})
	_ = st.UpsertChannelInstance(ctx, store.ChannelInstanceRecord{
		ID: "bot_ws", PluginID: "mock-im-driver", Name: "WS Bot", Enabled: true,
		Config: map[string]any{"transport": "websocket", "api_base_url": srv.URL, "ws_url": wsURL},
	}, map[string]string{"bot_token": "tok_ws"})

	if err := hub.Start(ctx); err != nil {
		t.Fatalf("hub start: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		ok := len(sentToPollBot) > 0 && len(sentToWSBot) > 0 && wsHeartbeats > 0
		mu.Unlock()
		if ok {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(sentToPollBot) == 0 {
		t.Fatalf("expected http_poll bot to receive and reply to inbound message")
	}
	if len(sentToWSBot) == 0 {
		t.Fatalf("expected websocket bot to receive and reply to inbound message")
	}
	if wsHeartbeats == 0 {
		t.Fatalf("expected websocket heartbeat frame to be sent")
	}

	// Verify poll cursor was persisted after successful handling
	pollInst, _ := st.GetChannelInstance(ctx, "bot_poll")
	if pollInst == nil || pollInst.TransportState["poll_cursor"] != float64(101) {
		t.Fatalf("expected persisted poll_cursor=101, got %+v", pollInst)
	}
	wsInst, _ := st.GetChannelInstance(ctx, "bot_ws")
	if wsInst == nil || wsInst.TransportState["last_seq"] != float64(7) {
		t.Fatalf("expected persisted ws last_seq=7, got %+v", wsInst)
	}
}

func TestChannelDynamicPolicyDefaultInheritanceAndChatOverrides(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	_ = st.UpsertRunner(ctx, store.RunnerRecord{
		ID: "runner-1", Name: "Dev Mac", Status: "online", WorkspaceDefault: "/ws/runner-default",
	})

	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"message_id": "m_1"})
	}))
	defer mockSrv.Close()

	pluginHost := appplugin.NewHost(st, mockSrv.Client())
	installMockChannelPlugin(t, pluginHost, mockSrv.URL)

	bridge := newMockBridge()
	hub := NewHub(st, pluginHost, bridge, mockSrv.Client())
	defer hub.Close()

	inst := store.ChannelInstanceRecord{
		ID: "bot_defaults", PluginID: "mock-im-driver", Name: "Dev Bot", Enabled: true,
		Config: map[string]any{"transport": "webhook", "api_base_url": mockSrv.URL},
		Policy: store.ChannelInstancePolicy{
			AllowedRunners:        []string{"runner-1"},
			DefaultRunnerID:       "runner-1",
			DefaultWorkspacePath:  "/ws/alpha",
			DefaultProviderID:     "prov_a",
			DefaultModelID:        "model_a",
			DefaultThinkingEffort: "high",
			MaxPermissionMode:     "interactive",
			DefaultPermissionMode: "interactive",
			ReplyMode:             "standard",
		},
	}
	if err := st.UpsertChannelInstance(ctx, inst, nil); err != nil {
		t.Fatalf("upsert instance: %v", err)
	}
	_, m, _ := pluginHost.LoadPluginAndManifest(ctx, "mock-im-driver")

	bc, _ := hub.CreateBindCode(ctx, "bot_defaults")
	_ = hub.HandleInbound(ctx, inst, m, nil, InboundEvent{
		EventID: "b1", ChatType: "private", ChatID: "u1", UserID: "u1", Text: "/bind " + bc.Code,
	})

	// 1. Prompt inherits initial bot defaults.
	_ = hub.HandleInbound(ctx, inst, m, nil, InboundEvent{
		EventID: "p1", ChatType: "private", ChatID: "u1", UserID: "u1", Text: "first task",
	})
	if len(bridge.prompts) != 1 {
		t.Fatalf("expected 1 prompt, got %d", len(bridge.prompts))
	}
	p1 := bridge.prompts[0]
	if p1.WorkspacePath != "/ws/alpha" || p1.ProviderID != "prov_a" || p1.ModelID != "model_a" || p1.ThinkingEffort != "high" {
		t.Fatalf("prompt 1 did not inherit bot defaults: %+v", p1)
	}
	bridge.emit(p1.SessionID, string(agent.EventAgentEnd), agent.Event{Type: agent.EventAgentEnd})

	// 2. Update bot defaults in store -> already-bound chat dynamically inherits new defaults!
	inst.Policy.DefaultWorkspacePath = "/ws/beta"
	inst.Policy.DefaultProviderID = "prov_b"
	inst.Policy.DefaultModelID = "model_b"
	inst.Policy.DefaultThinkingEffort = "medium"
	if err := st.UpsertChannelInstance(ctx, inst, nil); err != nil {
		t.Fatalf("update instance defaults: %v", err)
	}
	_ = hub.HandleInbound(ctx, inst, m, nil, InboundEvent{
		EventID: "p2", ChatType: "private", ChatID: "u1", UserID: "u1", Text: "second task",
	})
	if len(bridge.prompts) != 2 {
		t.Fatalf("expected 2 prompts, got %d", len(bridge.prompts))
	}
	p2 := bridge.prompts[1]
	if p2.WorkspacePath != "/ws/beta" || p2.ProviderID != "prov_b" || p2.ModelID != "model_b" || p2.ThinkingEffort != "medium" {
		t.Fatalf("prompt 2 did not dynamically inherit updated bot defaults: %+v", p2)
	}
	bridge.emit(p2.SessionID, string(agent.EventAgentEnd), agent.Event{Type: agent.EventAgentEnd})

	// 3. Explicit chat override via /model & /think takes precedence over bot defaults,
	//    while workspace still inherits from bot defaults!
	_ = hub.HandleInbound(ctx, inst, m, nil, InboundEvent{
		EventID: "c1", ChatType: "private", ChatID: "u1", UserID: "u1", Text: "/model prov_custom/model_custom",
	})
	_ = hub.HandleInbound(ctx, inst, m, nil, InboundEvent{
		EventID: "c2", ChatType: "private", ChatID: "u1", UserID: "u1", Text: "/think xhigh",
	})
	inst.Policy.DefaultWorkspacePath = "/ws/gamma"
	inst.Policy.DefaultModelID = "model_ignored"
	_ = st.UpsertChannelInstance(ctx, inst, nil)

	_ = hub.HandleInbound(ctx, inst, m, nil, InboundEvent{
		EventID: "p3", ChatType: "private", ChatID: "u1", UserID: "u1", Text: "third task",
	})
	if len(bridge.prompts) != 3 {
		t.Fatalf("expected 3 prompts, got %d", len(bridge.prompts))
	}
	p3 := bridge.prompts[2]
	if p3.WorkspacePath != "/ws/gamma" || p3.ProviderID != "prov_custom" || p3.ModelID != "model_custom" || p3.ThinkingEffort != "xhigh" {
		t.Fatalf("prompt 3 override/inherit mismatch: %+v", p3)
	}
}

func TestChannelApprovalScopeAndWarning(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	_ = st.UpsertRunner(ctx, store.RunnerRecord{
		ID:               "runner-1",
		Name:             "Local Dev",
		Status:           "online",
		WorkspaceDefault: "/repo/demo",
	})

	var sentMu sync.Mutex
	var sent []OutboundMessage
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg OutboundMessage
		_ = json.NewDecoder(r.Body).Decode(&msg)
		sentMu.Lock()
		sent = append(sent, msg)
		sentMu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"message_id": "m_scope"})
	}))
	defer mockSrv.Close()

	pluginHost := appplugin.NewHost(st, mockSrv.Client())
	installMockChannelPlugin(t, pluginHost, mockSrv.URL)

	bridge := newMockBridge()
	hub := NewHub(st, pluginHost, bridge, mockSrv.Client())
	defer hub.Close()

	inst := store.ChannelInstanceRecord{
		ID:       "bot_scope",
		PluginID: "mock-im-driver",
		Name:     "Scope Bot",
		Enabled:  true,
		Config:   map[string]any{"transport": "webhook", "api_base_url": mockSrv.URL},
		Policy: store.ChannelInstancePolicy{
			AllowedRunners:        []string{"runner-1"},
			MaxPermissionMode:     "interactive",
			DefaultPermissionMode: "interactive",
			ReplyMode:             "streaming",
		},
	}
	secs := map[string]string{"bot_token": "tok1", "webhook_secret": "sec1"}
	if err := st.UpsertChannelInstance(ctx, inst, secs); err != nil {
		t.Fatalf("upsert instance: %v", err)
	}
	_, m, _ := pluginHost.LoadPluginAndManifest(ctx, "mock-im-driver")

	bc, err := hub.CreateBindCode(ctx, "bot_scope")
	if err != nil {
		t.Fatalf("create bind code: %v", err)
	}
	if err := hub.HandleInbound(ctx, inst, m, secs, InboundEvent{
		EventID: "ev0", ChatType: "private", ChatID: "u1", UserID: "u1", DisplayName: "alice", Text: "/bind " + bc.Code,
	}); err != nil {
		t.Fatalf("bind inbound: %v", err)
	}

	if err := hub.HandleInbound(ctx, inst, m, secs, InboundEvent{
		EventID: "ev1", Kind: "message", ChatType: "private", ChatID: "u1", UserID: "u1", Text: "run tests",
	}); err != nil {
		t.Fatalf("inbound: %v", err)
	}
	sessID := bridge.prompts[0].SessionID

	bridge.emit(sessID, string(agent.EventApprovalRequested), agent.Event{
		Type:               agent.EventApprovalRequested,
		ApprovalID:         "apr_scope_1",
		ToolName:           "bash",
		ToolArgs:           json.RawMessage(`{"command":"go test ./..."}`),
		ApprovalScopeKind:  "command_prefix",
		ApprovalScopeLabel: "go test",
		ApprovalWarning:    "Example risk note",
	})

	sentMu.Lock()
	var scopeCB string
	var bodyText string
	for _, msg := range sent {
		if msg.Selection != nil && msg.Selection.Action == "approval" {
			bodyText = msg.Text
			for _, opt := range msg.Selection.Options {
				if opt.ID == "approve_scope" {
					scopeCB = opt.CallbackData
				}
			}
		}
	}
	sentMu.Unlock()
	if scopeCB == "" {
		t.Fatalf("expected approve_scope inline button, sent=%+v", sent)
	}
	if !strings.Contains(bodyText, "Example risk note") {
		t.Fatalf("expected warning in channel body, got %q", bodyText)
	}

	if err := hub.HandleInbound(ctx, inst, m, secs, InboundEvent{
		EventID: "ev2", Kind: "callback", ChatType: "private", ChatID: "u1", UserID: "u1",
		MessageID: "m_scope", CallbackData: scopeCB,
	}); err != nil {
		t.Fatalf("callback: %v", err)
	}
	if len(bridge.approvals) != 1 || !bridge.approvals[0].Approved || !bridge.approvals[0].ApproveScope || bridge.approvals[0].ApproveDirectory {
		t.Fatalf("expected ApproveScope=true, got %+v", bridge.approvals)
	}
}
