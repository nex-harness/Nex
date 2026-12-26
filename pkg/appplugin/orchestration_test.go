package appplugin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nex-harness/nex/pkg/store"
)

func openTestStoreAndHost(t *testing.T) (*store.Store, *Host) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h := NewHost(st, &http.Client{Timeout: 10 * time.Second})
	t.Cleanup(h.Close)
	return st, h
}

func writeTestPlugin(t *testing.T, manifest map[string]any, backendJS string) string {
	t.Helper()
	dir := t.TempDir()
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if backendJS != "" {
		name := "server.ts"
		if b, ok := manifest["backend"].(string); ok && b != "" {
			name = b
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(backendJS), 0o600); err != nil {
			t.Fatalf("write backend: %v", err)
		}
	}
	return dir
}

func TestManifestEventTriggerServerToolsAndCronValidation(t *testing.T) {
	validJSON := []byte(`{
		"id": "desk-copilot",
		"name": "Desk Copilot",
		"version": "1.0.0",
		"backend": "server.ts",
		"provides": ["trigger.event", "agent.tool", "trigger.cron"],
		"permissions": ["http:127.0.0.1:9000", "ws:127.0.0.1:9000", "sessions:drive", "cron:manage"],
		"event_trigger": {
			"transports": ["websocket", "sse", "webhook"],
			"default_mode": "websocket",
			"max_debounce_keys": 128
		},
		"server_tools": [
			{
				"name": "get_history",
				"description": "Read history",
				"read_only": true,
				"timeout_ms": 250000,
				"keywords": "messages thread"
			},
			{
				"name": "send-reply",
				"description": "Send reply",
				"read_only": false
			}
		],
		"cron_triggers": [
			{"key": "morning-check", "cron_expr": "0 9 * * 1-5", "timezone": "UTC"}
		]
	}`)
	m, err := ParseManifest(validJSON)
	if err != nil {
		t.Fatalf("ParseManifest valid failed: %v", err)
	}
	if !m.HasTarget(TargetServer) || !m.HasTarget(TargetRunner) {
		t.Fatalf("expected inferred targets [server, runner], got %v", m.Targets)
	}
	if m.ServerTools[0].TimeoutMS != 120000 {
		t.Fatalf("expected timeout clamped to 120000, got %d", m.ServerTools[0].TimeoutMS)
	}
	if got := CanonicalServerToolName(m.ID, m.ServerTools[1].Name); got != "plugin__desk_copilot__send_reply" {
		t.Fatalf("unexpected canonical tool name: %q", got)
	}

	// Reject unsupported transport
	if _, err := ParseManifest([]byte(`{"id":"bad-tr","event_trigger":{"transports":["grpc"]}}`)); err == nil {
		t.Fatalf("expected invalid transport to fail")
	}
	// Reject default_mode not in transports
	if _, err := ParseManifest([]byte(`{"id":"bad-def","event_trigger":{"transports":["sse"],"default_mode":"websocket"}}`)); err == nil {
		t.Fatalf("expected default_mode mismatch to fail")
	}
	// Reject duplicate server tool name
	if _, err := ParseManifest([]byte(`{"id":"dup-tool","server_tools":[{"name":"ping","description":"a"},{"name":"ping","description":"b"}]}`)); err == nil {
		t.Fatalf("expected duplicate server tool name to fail")
	}
	// Reject canonical name > 64 chars
	if _, err := ParseManifest([]byte(`{"id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","server_tools":[{"name":"bbbbbbbbbbbbbbbbbbbbbbbbbbbb","description":"too long"}]}`)); err == nil {
		t.Fatalf("expected >64 char canonical name to fail")
	}
	// Reject duplicate cron trigger key
	if _, err := ParseManifest([]byte(`{"id":"dup-cron","cron_triggers":[{"key":"k1","cron_expr":"* * * * *"},{"key":"k1","cron_expr":"0 * * * *"}]}`)); err == nil {
		t.Fatalf("expected duplicate cron trigger key to fail")
	}
}

func TestDebounceTimersCoalesceAndCancel(t *testing.T) {
	_, h := openTestStoreAndHost(t)
	ctx := context.Background()

	dir := writeTestPlugin(t, map[string]any{
		"id":          "timer-demo",
		"name":        "Timer Demo",
		"backend":     "server.ts",
		"provides":    []string{"trigger.event"},
		"permissions": []string{"kv"},
	}, `
		export function onAction(action: string, payload: any) {
			if (action === "push") {
				const buf = nex.kv.get("buf:" + payload.key) || [];
				buf.push(payload.msg);
				nex.kv.set("buf:" + payload.key, buf);
				nex.timers.debounce(payload.key, 220, { count: buf.length });
				return { buffered: buf.length };
			}
			if (action === "cancel") {
				return { cancelled: nex.timers.cancel(payload.key) };
			}
			if (action === "fired") {
				return nex.kv.get("fired:" + payload.key) || null;
			}
			return { ok: true };
		}
		export function onTimer(key: string, payload: any) {
			const buf = nex.kv.get("buf:" + key) || [];
			const prev = nex.kv.get("fired:" + key) || { runs: 0, msgs: [] };
			prev.runs += 1;
			prev.msgs = prev.msgs.concat(buf);
			prev.lastPayload = payload;
			nex.kv.set("fired:" + key, prev);
			nex.kv.delete("buf:" + key);
		}
	`)
	if _, err := h.InstallFromDir(ctx, dir); err != nil {
		t.Fatalf("InstallFromDir: %v", err)
	}

	// Rapid burst should coalesce into a single onTimer call
	for i := 1; i <= 3; i++ {
		if _, err := h.InvokeAction(ctx, "timer-demo", "push", map[string]any{"key": "chat-1", "msg": fmt.Sprintf("m%d", i)}); err != nil {
			t.Fatalf("push %d: %v", i, err)
		}
		time.Sleep(40 * time.Millisecond)
	}
	// Schedule and immediately cancel chat-2
	if _, err := h.InvokeAction(ctx, "timer-demo", "push", map[string]any{"key": "chat-2", "msg": "drop"}); err != nil {
		t.Fatalf("push chat-2: %v", err)
	}
	if _, err := h.InvokeAction(ctx, "timer-demo", "cancel", map[string]any{"key": "chat-2"}); err != nil {
		t.Fatalf("cancel chat-2: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	var fired map[string]any
	for time.Now().Before(deadline) {
		raw, _ := h.InvokeAction(ctx, "timer-demo", "fired", map[string]any{"key": "chat-1"})
		if m, ok := raw.(map[string]any); ok && m["runs"] != nil {
			fired = m
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if fired == nil {
		t.Fatalf("expected coalesced onTimer fire for chat-1")
	}
	if fmt.Sprint(fired["runs"]) != "1" {
		t.Fatalf("expected exactly 1 coalesced fire, got %+v", fired)
	}
	msgs, _ := fired["msgs"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("expected 3 coalesced messages, got %+v", fired)
	}
	raw2, _ := h.InvokeAction(ctx, "timer-demo", "fired", map[string]any{"key": "chat-2"})
	if m2, ok := raw2.(map[string]any); ok && m2["runs"] != nil {
		t.Fatalf("cancelled chat-2 timer should not have fired: %+v", m2)
	}
}

func TestEventTriggerHubWebSocketSSEPollAndWebhook(t *testing.T) {
	_, h := openTestStoreAndHost(t)
	ctx := context.Background()

	// 1. Mock WebSocket server that pushes one inbound message upon connect.
	var wsGotReply atomic.Bool
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"id":"ev-ws-1","text":"hello-ws"}`))
		// Expect echo frame from onWSMessage
		if _, data, err := conn.Read(r.Context()); err == nil && strings.Contains(string(data), "ack:ev-ws-1") {
			wsGotReply.Store(true)
		}
		<-r.Context().Done()
	}))
	defer wsSrv.Close()
	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")

	wsHost := strings.TrimPrefix(wsSrv.URL, "http://")
	wsDir := writeTestPlugin(t, map[string]any{
		"id":          "ws-trigger",
		"name":        "WS Trigger",
		"backend":     "server.ts",
		"provides":    []string{"trigger.event"},
		"permissions": []string{"ws:" + wsHost, "kv"},
		"event_trigger": map[string]any{
			"transports":   []string{"websocket"},
			"default_mode": "websocket",
		},
	}, fmt.Sprintf(`
		export function getWSConfig() { return { url: %q }; }
		export function onWSMessage(frame: string) {
			const msg = JSON.parse(frame);
			nex.kv.set("last_ws", msg.text);
			return { send_frames: [JSON.stringify({ ack: "ack:" + msg.id })] };
		}
		export function onAction() { return { last: nex.kv.get("last_ws") }; }
	`, wsURL))

	// 2. Mock SSE server that streams one event and keeps connection open.
	sseSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		_, _ = fmt.Fprint(w, "id: sse-42\nevent: message\ndata: hello-sse\n\n")
		if fl != nil {
			fl.Flush()
		}
		<-r.Context().Done()
	}))
	defer sseSrv.Close()
	sseHost := strings.TrimPrefix(sseSrv.URL, "http://")
	sseDir := writeTestPlugin(t, map[string]any{
		"id":          "sse-trigger",
		"name":        "SSE Trigger",
		"backend":     "server.ts",
		"provides":    []string{"trigger.event"},
		"permissions": []string{"http:" + sseHost, "kv"},
		"event_trigger": map[string]any{
			"transports":   []string{"sse", "webhook"},
			"default_mode": "sse",
		},
	}, fmt.Sprintf(`
		export function getSSEConfig() { return { url: %q }; }
		export function onSSEEvent(ev: any) {
			nex.kv.set("last_sse", ev.id + ":" + ev.event + ":" + ev.data);
			return {};
		}
		export function onWebhook(req: any) {
			nex.kv.set("last_hook", req.body);
			return { status: 202, body: JSON.stringify({ accepted: true }) };
		}
		export function onAction() {
			return { sse: nex.kv.get("last_sse"), hook: nex.kv.get("last_hook") };
		}
	`, sseSrv.URL))

	// 3. Mock HTTP Poll server verifying cursor advancement.
	var pollMu sync.Mutex
	var pollCursors []string
	pollSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := r.URL.Query().Get("cursor")
		pollMu.Lock()
		pollCursors = append(pollCursors, c)
		pollMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if c == "" {
			_, _ = w.Write([]byte(`{"items":["p1"],"next":"c2"}`))
		} else {
			_, _ = w.Write([]byte(`{"items":[],"next":"c2"}`))
		}
	}))
	defer pollSrv.Close()
	pollHost := strings.TrimPrefix(pollSrv.URL, "http://")
	pollDir := writeTestPlugin(t, map[string]any{
		"id":          "poll-trigger",
		"name":        "Poll Trigger",
		"backend":     "server.ts",
		"provides":    []string{"trigger.event"},
		"permissions": []string{"http:" + pollHost, "kv"},
		"event_trigger": map[string]any{
			"transports":   []string{"http_poll"},
			"default_mode": "http_poll",
		},
	}, fmt.Sprintf(`
		export function buildPollRequest(cursor: any) {
			return { url: %q + "?cursor=" + (cursor || ""), delay_ms: 40 };
		}
		export function parsePollResponse(resp: any, cursor: any) {
			const body = JSON.parse(resp.body);
			if (body.items && body.items.length > 0) {
				nex.kv.set("poll_items", body.items);
			}
			return { next_cursor: body.next, retry_after_ms: 80 };
		}
		export function onAction() { return { items: nex.kv.get("poll_items") }; }
	`, pollSrv.URL))

	for _, d := range []string{wsDir, sseDir, pollDir} {
		if _, err := h.InstallFromDir(ctx, d); err != nil {
			t.Fatalf("InstallFromDir(%s): %v", d, err)
		}
	}
	defer func() {
		h.StopAllEventTriggers()
		wsSrv.CloseClientConnections()
		sseSrv.CloseClientConnections()
		pollSrv.CloseClientConnections()
	}()
	h.SyncEventTriggers(ctx)

	deadline := time.Now().Add(4 * time.Second)
	var wsOK, sseOK, pollOK bool
	for time.Now().Before(deadline) {
		if !wsOK {
			if res, err := h.InvokeAction(ctx, "ws-trigger", "check", nil); err == nil {
				if m, ok := res.(map[string]any); ok && m["last"] == "hello-ws" && wsGotReply.Load() {
					wsOK = true
				}
			}
		}
		if !sseOK {
			if res, err := h.InvokeAction(ctx, "sse-trigger", "check", nil); err == nil {
				if m, ok := res.(map[string]any); ok && m["sse"] == "sse-42:message:hello-sse" {
					sseOK = true
				}
			}
		}
		if !pollOK {
			pollMu.Lock()
			seenC2 := false
			for _, c := range pollCursors {
				if c == "c2" {
					seenC2 = true
					break
				}
			}
			pollMu.Unlock()
			if seenC2 {
				if res, err := h.InvokeAction(ctx, "poll-trigger", "check", nil); err == nil {
					if m, ok := res.(map[string]any); ok && m["items"] != nil {
						pollOK = true
					}
				}
			}
		}
		if wsOK && sseOK && pollOK {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !wsOK || !sseOK || !pollOK {
		t.Fatalf("expected all transports to complete: ws=%v sse=%v poll=%v", wsOK, sseOK, pollOK)
	}

	// Verify webhook delivery on sse-trigger (supports webhook) and rejection on ws-trigger (does not).
	whResp, err := h.HandleWebhook(ctx, "sse-trigger", PluginWebhookRequest{Method: "POST", Body: `{"x":1}`})
	if err != nil || whResp.Status != 202 {
		t.Fatalf("HandleWebhook failed: resp=%+v err=%v", whResp, err)
	}
	if _, err := h.HandleWebhook(ctx, "ws-trigger", PluginWebhookRequest{Method: "POST", Body: `{}`}); err == nil {
		t.Fatalf("expected HandleWebhook on plugin without webhook transport to fail")
	}
}

func TestInvokeServerToolContextTruncationAndPermissions(t *testing.T) {
	_, h := openTestStoreAndHost(t)
	ctx := context.Background()

	dir := writeTestPlugin(t, map[string]any{
		"id":          "tool-plugin",
		"name":        "Tool Plugin",
		"backend":     "server.ts",
		"provides":    []string{"agent.tool"},
		"permissions": []string{"kv"},
		"server_tools": []map[string]any{
			{"name": "echo_ctx", "description": "Echo call context", "read_only": true},
			{"name": "big_out", "description": "Large output", "read_only": true},
			{"name": "denied_sessions", "description": "Try sessions without perm", "read_only": true},
		},
	}, `
		export function onToolCall(toolName: string, args: any, callCtx: any) {
			if (toolName === "echo_ctx") {
				return {
					output: JSON.stringify({
						args,
						session_id: callCtx.session_id,
						external_key: callCtx.external_key,
						source_plugin_id: callCtx.source_plugin_id,
						runner_id: callCtx.runner_id,
					}),
					is_error: false,
				};
			}
			if (toolName === "big_out") {
				return "x".repeat(300000);
			}
			if (toolName === "denied_sessions") {
				return nex.sessions.list({});
			}
			return { output: "unknown", is_error: true };
		}
	`)
	if _, err := h.InstallFromDir(ctx, dir); err != nil {
		t.Fatalf("InstallFromDir: %v", err)
	}

	out, isErr, err := h.InvokeServerTool(ctx, "tool-plugin", "echo_ctx", json.RawMessage(`{"q":"hi"}`), ServerToolCallContext{
		SessionID:      "sess_1",
		SourcePluginID: "tool-plugin",
		ExternalKey:    "conv_99",
		RunnerID:       "run_remote",
	})
	if err != nil || isErr {
		t.Fatalf("InvokeServerTool echo_ctx failed: out=%q isErr=%v err=%v", out, isErr, err)
	}
	if !strings.Contains(out, `"external_key":"conv_99"`) || !strings.Contains(out, `"runner_id":"run_remote"`) {
		t.Fatalf("unexpected callCtx output: %s", out)
	}

	bigOut, isErr, err := h.InvokeServerTool(ctx, "tool-plugin", "big_out", json.RawMessage(`{}`), ServerToolCallContext{SessionID: "sess_1"})
	if err != nil || isErr || !strings.Contains(bigOut, "truncated at 256 KB") {
		t.Fatalf("expected truncated output, got len=%d isErr=%v err=%v", len(bigOut), isErr, err)
	}

	// Undeclared tool must fail
	if _, _, err := h.InvokeServerTool(ctx, "tool-plugin", "not_declared", json.RawMessage(`{}`), ServerToolCallContext{}); err == nil {
		t.Fatalf("expected undeclared tool to fail")
	}

	// Missing sessions:drive permission must surface error cleanly
	denOut, denIsErr, _ := h.InvokeServerTool(ctx, "tool-plugin", "denied_sessions", json.RawMessage(`{}`), ServerToolCallContext{})
	if !denIsErr || !strings.Contains(denOut, "lacks permission sessions:drive") {
		t.Fatalf("expected permission denial, got out=%q isErr=%v", denOut, denIsErr)
	}
}

func TestLocalCronUpsertAndPermissionGuard(t *testing.T) {
	_, h := openTestStoreAndHost(t)
	ctx := context.Background()

	dir := writeTestPlugin(t, map[string]any{
		"id":          "cron-local-demo",
		"name":        "Cron Local Demo",
		"backend":     "server.ts",
		"provides":    []string{"trigger.cron"},
		"permissions": []string{"cron:manage", "kv"},
	}, `
		export function onAction(action: string, payload: any) {
			if (action === "add") {
				return nex.cron.upsertLocal({ key: payload.key, cron_expr: payload.expr, enabled: true, payload: { tag: "v1" } });
			}
			if (action === "list") {
				return nex.cron.listLocal();
			}
			if (action === "del") {
				return { deleted: nex.cron.deleteLocal(payload.key) };
			}
			return {};
		}
		export function onCron(jobKey: string, payload: any) {
			nex.kv.set("cron:" + jobKey, payload);
		}
	`)
	if _, err := h.InstallFromDir(ctx, dir); err != nil {
		t.Fatalf("InstallFromDir: %v", err)
	}
	if _, err := h.InvokeAction(ctx, "cron-local-demo", "add", map[string]any{"key": "digest", "expr": "0 9 * * *"}); err != nil {
		t.Fatalf("add local cron: %v", err)
	}
	if _, err := h.InvokeAction(ctx, "cron-local-demo", "add", map[string]any{"key": "bad", "expr": "not a cron"}); err == nil {
		t.Fatalf("expected invalid cron_expr to fail")
	}
	rawList, err := h.InvokeAction(ctx, "cron-local-demo", "list", nil)
	if err != nil {
		t.Fatalf("list local cron: %v", err)
	}
	b, _ := json.Marshal(rawList)
	if !strings.Contains(string(b), `"digest"`) {
		t.Fatalf("expected digest in local cron list, got %s", string(b))
	}
	if _, err := h.InvokeAction(ctx, "cron-local-demo", "del", map[string]any{"key": "digest"}); err != nil {
		t.Fatalf("delete local cron: %v", err)
	}
}
