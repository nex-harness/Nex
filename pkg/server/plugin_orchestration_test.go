package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nex-harness/nex/pkg/appplugin"
	"github.com/nex-harness/nex/pkg/harness/scheduler"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

func installOrchPlugin(t *testing.T, srv *Server, manifest map[string]any, backendTS string) {
	t.Helper()
	dir := t.TempDir()
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "server.ts"), []byte(backendTS), 0o600); err != nil {
		t.Fatalf("write server.ts: %v", err)
	}
	if _, err := srv.appPluginHost.InstallFromDir(context.Background(), dir); err != nil {
		t.Fatalf("InstallFromDir: %v", err)
	}
}

func connectMockRunnerForPluginTest(t *testing.T, wsURL, runnerID, authToken string) (*websocket.Conn, protocol.ConfigSnapshot) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial runner ws: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(websocket.StatusNormalClosure, "") })

	hello, _ := protocol.NewEnvelope(protocol.TypeRunnerHello, protocol.RunnerHelloPayload{
		RunnerID:         runnerID,
		Name:             runnerID,
		OS:               "linux",
		Arch:             "amd64",
		WorkspaceDefault: "/work",
		AuthToken:        authToken,
	})
	b, _ := json.Marshal(hello)
	if err := conn.Write(ctx, websocket.MessageText, b); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	_, raw, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read welcome: %v", err)
	}
	var env protocol.Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("unmarshal welcome: %v", err)
	}
	var welcome protocol.RunnerWelcomePayload
	_ = json.Unmarshal(env.Payload, &welcome)
	if welcome.Snapshot == nil {
		return conn, protocol.ConfigSnapshot{}
	}
	return conn, *welcome.Snapshot
}

func TestPluginSessionOrchestrationAppendContextQueueIsolationAndArchive(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	srv, err := New(Config{Store: st})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	defer srv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/runner"
	runnerWS, _ := connectMockRunnerForPluginTest(t, wsURL, "run_target", "")

	installOrchPlugin(t, srv, map[string]any{
		"id":          "chat-delegate",
		"name":        "Chat Delegate",
		"backend":     "server.ts",
		"provides":    []string{"trigger.event", "agent.tool"},
		"permissions": []string{"sessions:drive", "cron:manage", "host:metadata", "kv"},
	}, `
		export function onAction(action: string, p: any) {
			if (action === "open") {
				return nex.sessions.findOrCreate({
					external_key: p.ext,
					title: p.title,
					runner_id: "run_target",
					workspace_path: "/work/proj",
					permission_mode: "interactive",
					agent_profile: "delegate-safe",
				});
			}
			if (action === "append") {
				return nex.sessions.appendContext(p.sid, { sender: p.sender, text: p.text });
			}
			if (action === "send") {
				return nex.sessions.sendPrompt(p.sid, { text: p.text, busy_policy: p.busy_policy || "queue" });
			}
			if (action === "update") {
				return nex.sessions.update(p.sid, p.patch);
			}
			if (action === "cron_upsert") {
				return nex.cron.upsert({
					title: "Follow up",
					cron_expr: "0 9 * * *",
					prompt: "Check history",
					target_session_id: p.sid,
					recurring: true,
					enabled: true,
				});
			}
			if (action === "host_meta") {
				return {
					runners: nex.host.listRunners(),
					models: nex.host.listModels(),
					profiles: nex.host.listProfiles(),
				};
			}
			return {};
		}
	`)

	// Second plugin to verify strict cross-plugin ownership isolation.
	installOrchPlugin(t, srv, map[string]any{
		"id":          "other-plugin",
		"name":        "Other Plugin",
		"backend":     "server.ts",
		"permissions": []string{"sessions:drive", "cron:manage"},
	}, `
		export function onAction(action: string, p: any) {
			if (action === "steal_session") {
				return nex.sessions.get(p.sid);
			}
			if (action === "delete_cron") {
				return nex.cron.delete(p.job_id);
			}
			return {};
		}
	`)

	ctx := context.Background()

	// Seed a provider with an API key to confirm host.listModels never leaks credentials.
	_ = st.UpsertProvider(ctx, store.ProviderRecord{
		ID:      "prov_secret",
		Name:    "Secret Prov",
		Driver:  "openai_chat",
		BaseURL: "https://api.example.com/v1",
		APIKey:  "sk-super-secret-value-12345",
		Enabled: true,
	})

	// 1. Idempotent 1:1 findOrCreate with default sidebar_visibility = attention_only
	res1, err := srv.appPluginHost.InvokeAction(ctx, "chat-delegate", "open", map[string]any{"ext": "conv-42", "title": "Conv 42"})
	if err != nil {
		t.Fatalf("open 1: %v", err)
	}
	m1 := res1.(map[string]any)
	sid := m1["id"].(string)
	if m1["created"] != true || m1["sidebar_visibility"] != "attention_only" {
		t.Fatalf("unexpected created session: %+v", m1)
	}
	res2, err := srv.appPluginHost.InvokeAction(ctx, "chat-delegate", "open", map[string]any{"ext": "conv-42", "title": "Duplicate"})
	if err != nil {
		t.Fatalf("open 2: %v", err)
	}
	m2 := res2.(map[string]any)
	if m2["id"].(string) != sid || m2["created"] != false {
		t.Fatalf("expected idempotent findOrCreate returning same id, got %+v", m2)
	}

	// 2. Cross-plugin session access must be denied
	if _, err := srv.appPluginHost.InvokeAction(ctx, "other-plugin", "steal_session", map[string]any{"sid": sid}); err == nil {
		t.Fatalf("expected cross-plugin session access to fail")
	}

	// 3. Silent appendContext writes visible timeline event AND queues pending context for next prompt
	if _, err := srv.appPluginHost.InvokeAction(ctx, "chat-delegate", "append", map[string]any{
		"sid":    sid,
		"sender": "owner_external",
		"text":   "I will check this on Friday.",
	}); err != nil {
		t.Fatalf("appendContext: %v", err)
	}
	evs, err := st.ListSessionEventsAfter(ctx, sid, 0)
	if err != nil || len(evs) != 1 || evs[0].EventType != "external_context_sync" {
		t.Fatalf("expected external_context_sync event, got %+v err=%v", evs, err)
	}

	// 4. First sendPrompt dispatches to Runner with prepended <external_context_sync> and marks consumed
	sendRes, err := srv.appPluginHost.InvokeAction(ctx, "chat-delegate", "send", map[string]any{
		"sid":  sid,
		"text": "Any update on Friday?",
	})
	if err != nil {
		t.Fatalf("sendPrompt 1: %v", err)
	}
	if sendRes.(map[string]any)["status"] != "dispatched" {
		t.Fatalf("expected dispatched status, got %+v", sendRes)
	}

	readPrompt := func() protocol.PromptPayload {
		t.Helper()
		rCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		for {
			_, raw, rErr := runnerWS.Read(rCtx)
			if rErr != nil {
				t.Fatalf("runner read prompt: %v", rErr)
			}
			var env protocol.Envelope
			_ = json.Unmarshal(raw, &env)
			if env.Type == protocol.TypeSessionPrompt {
				var p protocol.PromptPayload
				_ = json.Unmarshal(env.Payload, &p)
				// Ack prompt
				ack, _ := protocol.NewEnvelope(protocol.TypeSessionPromptAck, protocol.PromptAckPayload{SessionID: p.SessionID})
				ack.ReplyTo = env.ID
				ack.SessionID = p.SessionID
				ab, _ := json.Marshal(ack)
				_ = runnerWS.Write(rCtx, websocket.MessageText, ab)
				return p
			}
		}
	}

	p1 := readPrompt()
	if !strings.Contains(p1.Text, "<external_context_sync>") || !strings.Contains(p1.Text, "I will check this on Friday.") || !strings.Contains(p1.Text, "Any update on Friday?") {
		t.Fatalf("expected prepended external context in dispatched prompt, got: %q", p1.Text)
	}
	if p1.SourcePluginID != "chat-delegate" || p1.ExternalKey != "conv-42" {
		t.Fatalf("expected source_plugin_id and external_key on PromptPayload, got %+v", p1)
	}

	// Pending context must now be marked consumed
	rem, _ := st.ListPendingContext(ctx, sid)
	if len(rem) != 0 {
		t.Fatalf("expected pending context consumed after dispatch, got %+v", rem)
	}

	// 5. While running, sendPrompt with busy_policy="queue" queues rather than colliding;
	//    and once Runner emits agent_end, Server drains and dispatches the queued batch!
	qRes, err := srv.appPluginHost.InvokeAction(ctx, "chat-delegate", "send", map[string]any{
		"sid":         sid,
		"text":        "Follow-up bubble 1",
		"busy_policy": "queue",
	})
	if err != nil || qRes.(map[string]any)["status"] != "queued" {
		t.Fatalf("expected queued status while running, got res=%+v err=%v", qRes, err)
	}
	skipRes, err := srv.appPluginHost.InvokeAction(ctx, "chat-delegate", "send", map[string]any{
		"sid":         sid,
		"text":        "Skip me",
		"busy_policy": "skip",
	})
	if err != nil || skipRes.(map[string]any)["status"] != "skipped" {
		t.Fatalf("expected skipped status, got res=%+v err=%v", skipRes, err)
	}

	// Runner signals agent_end for turn 1 -> Server should auto-drain queued prompt!
	endEv, _ := protocol.NewEnvelope(protocol.TypeSessionEvent, store.SessionEvent{
		SessionID: sid,
		Seq:       2,
		EventType: "agent_end",
		Payload:   json.RawMessage(`{"type":"agent_end","reason":"completed"}`),
	})
	endEv.SessionID = sid
	endBytes, _ := json.Marshal(endEv)
	if err := runnerWS.Write(ctx, websocket.MessageText, endBytes); err != nil {
		t.Fatalf("write agent_end: %v", err)
	}
	p2 := readPrompt()
	if strings.Contains(p2.Text, "<external_context_sync>") {
		t.Fatalf("consumed external context should not repeat on turn 2: %q", p2.Text)
	}
	if p2.Text != "Follow-up bubble 1" {
		t.Fatalf("expected drained queued prompt text, got %q", p2.Text)
	}

	// 6. Native Cron targeting existing 1:1 session inherits runner/workspace/profile & isolates by plugin
	cronRaw, err := srv.appPluginHost.InvokeAction(ctx, "chat-delegate", "cron_upsert", map[string]any{"sid": sid})
	if err != nil {
		t.Fatalf("cron_upsert: %v", err)
	}
	cb, _ := json.Marshal(cronRaw)
	var savedJob store.CronJobRecord
	_ = json.Unmarshal(cb, &savedJob)
	if savedJob.SourcePluginID != "chat-delegate" || savedJob.TargetSessionID != sid || savedJob.RunnerID != "run_target" || savedJob.WorkspacePath != "/work/proj" {
		t.Fatalf("unexpected targeted cron job: %+v", savedJob)
	}
	cronPrompt := scheduler.BuildPromptForCron(savedJob)
	if cronPrompt.SessionID != sid || cronPrompt.SourcePluginID != "chat-delegate" || cronPrompt.AgentProfileSlug != "delegate-safe" {
		t.Fatalf("BuildPromptForCron did not target existing 1:1 session: %+v", cronPrompt)
	}
	if _, err := srv.appPluginHost.InvokeAction(ctx, "other-plugin", "delete_cron", map[string]any{"job_id": savedJob.ID}); err == nil {
		t.Fatalf("expected cross-plugin cron delete to fail")
	}

	// 7. Host metadata never leaks API keys
	metaRaw, err := srv.appPluginHost.InvokeAction(ctx, "chat-delegate", "host_meta", nil)
	if err != nil {
		t.Fatalf("host_meta: %v", err)
	}
	metaJSON, _ := json.Marshal(metaRaw)
	if strings.Contains(string(metaJSON), "sk-super-secret-value-12345") {
		t.Fatalf("host.listModels leaked provider API key: %s", string(metaJSON))
	}
	if !strings.Contains(string(metaJSON), `"run_target"`) {
		t.Fatalf("expected run_target in host.listRunners: %s", string(metaJSON))
	}

	// 8. Archive & unarchive preserve source_plugin_id, external_key, sidebar_visibility
	if err := st.ArchiveSession(ctx, sid); err != nil {
		t.Fatalf("ArchiveSession: %v", err)
	}
	archived, err := st.ListArchivedSessions(ctx, 10, 0)
	if err != nil || len(archived) != 1 || archived[0].SourcePluginID != "chat-delegate" || archived[0].ExternalKey != "conv-42" || archived[0].SidebarVisibility != "attention_only" {
		t.Fatalf("archive did not preserve plugin session fields: %+v err=%v", archived, err)
	}
	if err := st.UnarchiveSession(ctx, sid); err != nil {
		t.Fatalf("UnarchiveSession: %v", err)
	}
	restored, err := st.GetSession(ctx, sid)
	if err != nil || restored.SourcePluginID != "chat-delegate" || restored.ExternalKey != "conv-42" || restored.SidebarVisibility != "attention_only" {
		t.Fatalf("unarchive did not preserve plugin session fields: %+v err=%v", restored, err)
	}
}

func TestServerToolsCrossRunnerRPCAndWebhookAuthBypass(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	srv, err := New(Config{Store: st, PairingSecret: "runner-tok-123"})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	defer srv.Close()

	// Enable Web Password auth to verify /api/v1/app-plugins/{id}/webhook remains accessible.
	_ = srv.saveWebAuthConfig(context.Background(), webAuthConfig{PasswordHash: "dummy-hash-enabled"})

	installOrchPlugin(t, srv, map[string]any{
		"id":          "bridge-tools",
		"name":        "Bridge Tools",
		"backend":     "server.ts",
		"targets":     []string{"server", "ui"},
		"provides":    []string{"trigger.event", "agent.tool"},
		"permissions": []string{"sessions:drive", "kv"},
		"event_trigger": map[string]any{
			"transports": []string{"webhook"},
		},
		"server_tools": []map[string]any{
			{"name": "set_draft", "description": "Save draft", "read_only": true, "keywords": "draft"},
		},
	}, `
		export function onToolCall(toolName: string, args: any, callCtx: any) {
			return {
				output: "draft:" + callCtx.external_key + ":" + args.text,
				is_error: false,
			};
		}
		export function onWebhook(req: any) {
			return { status: 201, body: JSON.stringify({ got: req.body }) };
		}
	`)

	// Create a plugin-owned session so Server hydrates trusted ExternalKey on RPC!
	sess, _, err := st.FindOrCreatePluginSession(context.Background(), store.SessionRecord{
		RunnerID:       "run_remote_b",
		Title:          "Remote Delegated Chat",
		SourcePluginID: "bridge-tools",
		ExternalKey:    "ext_room_77",
	})
	if err != nil {
		t.Fatalf("FindOrCreatePluginSession: %v", err)
	}

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Webhook bypasses Web Auth cookie check
	resp, err := http.Post(ts.URL+"/api/v1/app-plugins/bridge-tools/webhook", "application/json", bytes.NewBufferString(`{"hello":"world"}`))
	if err != nil {
		t.Fatalf("POST webhook: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 from plugin webhook under web auth, got %d", resp.StatusCode)
	}

	// 2. Connect remote Runner -> ConfigSnapshot includes ServerTools even for targets:["server","ui"]!
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/runner"
	runnerWS, snap := connectMockRunnerForPluginTest(t, wsURL, "run_remote_b", "runner-tok-123")
	foundTool := false
	for _, b := range snap.PluginBundles {
		if b.ID == "bridge-tools" {
			for _, st := range b.ServerTools {
				if st.CanonicalName == appplugin.CanonicalServerToolName("bridge-tools", "set_draft") && st.ReadOnly {
					foundTool = true
				}
			}
		}
	}
	if !foundTool {
		t.Fatalf("expected ConfigSnapshot.PluginBundles to carry bridge-tools server_tools, got %+v", snap.PluginBundles)
	}

	// 3. Runner invokes plugin.tool_exec RPC -> Server hydrates authoritative external_key and replies!
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	execEnv, _ := protocol.NewEnvelope(protocol.TypePluginToolExec, protocol.PluginToolExecPayload{
		PluginID:  "bridge-tools",
		ToolName:  "set_draft",
		SessionID: sess.ID,
		// Deliberately pass spoofed external_key from Runner to verify Server overrides from store!
		ExternalKey: "spoofed_key",
		RunnerID:    "run_remote_b",
		Arguments:   json.RawMessage(`{"text":"hello draft"}`),
	})
	execEnv.SessionID = sess.ID
	eb, _ := json.Marshal(execEnv)
	if err := runnerWS.Write(ctx, websocket.MessageText, eb); err != nil {
		t.Fatalf("write plugin.tool_exec: %v", err)
	}
	for {
		_, raw, rErr := runnerWS.Read(ctx)
		if rErr != nil {
			t.Fatalf("read plugin.tool_result: %v", rErr)
		}
		var reply protocol.Envelope
		_ = json.Unmarshal(raw, &reply)
		if reply.Type == protocol.TypePluginToolResult && reply.ReplyTo == execEnv.ID {
			var out protocol.PluginToolResultPayload
			_ = json.Unmarshal(reply.Payload, &out)
			if out.IsError || out.Output != "draft:ext_room_77:hello draft" {
				t.Fatalf("expected authoritative server tool reply, got %+v", out)
			}
			break
		}
	}
}
