package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/nex-harness/nex/pkg/channel"
	"github.com/nex-harness/nex/pkg/store"
)

func TestChannelsAPIMultiBotAndWebhookAuthBypass(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	// Mock outbound IM endpoint
	outSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"message_id": "m_1"})
	}))
	defer outSrv.Close()

	srv, err := New(Config{
		Store:      st,
		HTTPClient: outSrv.Client(),
	})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	defer srv.Close()

	// Install an im.channel driver plugin
	pluginDir := filepath.Join(t.TempDir(), "test-channel-driver")
	_ = os.MkdirAll(pluginDir, 0o700)
	_ = os.WriteFile(filepath.Join(pluginDir, "manifest.json"), []byte(`{
		"id": "test-channel-driver",
		"name": "Test IM Driver",
		"version": "1.0.0",
		"runtime": "js",
		"backend": "backend.js",
		"provides": ["im.channel"],
		"permissions": ["im:channel", "http:*", "secrets", "kv"],
		"channel": {
			"transports": ["webhook"],
			"multi_instance": true,
			"capabilities": { "edit_message": true, "inline_buttons": true }
		},
		"settings_schema": [
			{ "key": "webhook_secret", "label": "Webhook Secret", "type": "password" }
		]
	}`), 0o600)
	_ = os.WriteFile(filepath.Join(pluginDir, "backend.js"), []byte(`
exports.probe = function() {
  return { ok: true, bot_name: "Bot(" + nex.instanceId + ")" };
};
exports.onWebhook = function(req) {
  var sec = nex.secrets.get("webhook_secret") || "";
  if (sec && req.headers["x-webhook-secret"] !== sec) {
    return { status: 401, body: JSON.stringify({ error: "bad secret" }) };
  }
  var body = JSON.parse(req.body || "{}");
  return { status: 200, body: JSON.stringify({ ok: true }), events: body.events || [] };
};
exports.send = function(msg) {
  var r = nex.http.fetch({
    method: "POST",
    url: "`+outSrv.URL+`/send",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(msg)
  });
  return JSON.parse(r.body || "{}");
};
`), 0o600)

	if _, err := srv.appPluginHost.InstallFromDir(context.Background(), pluginDir); err != nil {
		t.Fatalf("install plugin: %v", err)
	}

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. List drivers
	resp, err := http.Get(ts.URL + "/api/v1/channels/drivers")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("list drivers failed: resp=%+v err=%v", resp, err)
	}
	var drivers []channel.DriverInfo
	_ = json.NewDecoder(resp.Body).Decode(&drivers)
	resp.Body.Close()
	if len(drivers) != 1 || drivers[0].ID != "test-channel-driver" {
		t.Fatalf("unexpected drivers: %+v", drivers)
	}

	// 2. Create TWO independent bot instances using the same channel driver!
	createBot := func(id, name, secret string) channel.InstanceView {
		payload, _ := json.Marshal(map[string]any{
			"id":        id,
			"plugin_id": "test-channel-driver",
			"name":      name,
			"enabled":   true,
			"secrets":   map[string]string{"webhook_secret": secret},
		})
		r, err := http.Post(ts.URL+"/api/v1/channels", "application/json", bytes.NewReader(payload))
		if err != nil || r.StatusCode != http.StatusCreated {
			t.Fatalf("create bot %s failed: status=%v err=%v", id, r, err)
		}
		defer r.Body.Close()
		var view channel.InstanceView
		_ = json.NewDecoder(r.Body).Decode(&view)
		return view
	}
	botA := createBot("bot_a", "Personal Bot", "secret-A")
	botB := createBot("bot_b", "Team Bot", "secret-B")
	if botA.ID != "bot_a" || botB.ID != "bot_b" || !botA.HasSecrets["webhook_secret"] || !botB.HasSecrets["webhook_secret"] {
		t.Fatalf("unexpected bot views: A=%+v B=%+v", botA, botB)
	}

	// 3. Probe bot A
	testResp, err := http.Post(ts.URL+"/api/v1/channels/bot_a/test", "application/json", nil)
	if err != nil || testResp.StatusCode != 200 {
		t.Fatalf("test bot failed: %v", err)
	}
	var probe channel.ProbeResult
	_ = json.NewDecoder(testResp.Body).Decode(&probe)
	testResp.Body.Close()
	if !probe.OK || probe.BotName != "Bot(bot_a)" {
		t.Fatalf("unexpected probe result: %+v", probe)
	}

	// 4. Generate bind code for bot A
	bcResp, err := http.Post(ts.URL+"/api/v1/channels/bot_a/bind-code", "application/json", nil)
	if err != nil || bcResp.StatusCode != 200 {
		t.Fatalf("bind-code failed: %v", err)
	}
	var bc channel.BindCodeResult
	_ = json.NewDecoder(bcResp.Body).Decode(&bc)
	bcResp.Body.Close()
	if len(bc.Code) != 6 {
		t.Fatalf("unexpected bind code: %+v", bc)
	}

	// 5. Enable Web Password auth and verify webhook bypasses Web Cookie auth while admin API stays protected!
	pwdHash, _ := hashWebPassword("super-secret-password")
	_ = srv.saveWebAuthConfig(context.Background(), webAuthConfig{PasswordHash: pwdHash})

	unauthAdmin, _ := http.Get(ts.URL + "/api/v1/channels")
	if unauthAdmin.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated /api/v1/channels, got %d", unauthAdmin.StatusCode)
	}
	unauthAdmin.Body.Close()

	// Wrong webhook secret -> 401 from plugin onWebhook
	whBody := `{"events":[{"event_id":"w1","chat_type":"private","chat_id":"chat1","user_id":"user1","display_name":"bob","text":"/bind ` + bc.Code + `"}]}`
	reqBad, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/channels/webhook/bot_a", bytes.NewBufferString(whBody))
	reqBad.Header.Set("X-Webhook-Secret", "wrong-secret")
	badRes, err := http.DefaultClient.Do(reqBad)
	if err != nil || badRes.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 from plugin webhook auth, got %v err=%v", badRes, err)
	}
	badRes.Body.Close()

	// Valid webhook secret -> 200 and binds user1 to bot_a!
	reqOK, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/channels/webhook/bot_a", bytes.NewBufferString(whBody))
	reqOK.Header.Set("X-Webhook-Secret", "secret-A")
	okRes, err := http.DefaultClient.Do(reqOK)
	if err != nil || okRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from valid webhook, got %v err=%v", okRes, err)
	}
	okRes.Body.Close()

	bindings, err := st.ListChannelBindings(context.Background(), "bot_a")
	if err != nil || len(bindings) != 1 || bindings[0].ProviderUserID != "user1" {
		t.Fatalf("expected user1 bound on bot_a, got %+v err=%v", bindings, err)
	}
	bindingsB, _ := st.ListChannelBindings(context.Background(), "bot_b")
	if len(bindingsB) != 0 {
		t.Fatalf("expected bot_b bindings unaffected, got %d", len(bindingsB))
	}
}
