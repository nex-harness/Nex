package appplugin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/nex-harness/nex/pkg/store"
)

func TestChannelManifestAndMultiInstanceIsolation(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	// Mock media download server
	mediaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("fake-png-bytes"))
	}))
	defer mediaSrv.Close()

	pluginDir := filepath.Join(t.TempDir(), "mock-channel")
	if err := os.MkdirAll(pluginDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	manifest := `{
		"id": "mock-channel",
		"name": "Mock Channel",
		"version": "1.0.0",
		"runtime": "js",
		"backend": "backend.js",
		"provides": ["im.channel"],
		"permissions": ["im:channel", "http:*", "ws:gateway.example.com", "secrets", "kv"],
		"channel": {
			"transports": ["http_poll", "websocket"],
			"capabilities": {
				"edit_message": true,
				"inline_buttons": true
			}
		}
	}`
	backend := `
exports.probe = function() {
  var prev = nex.kv.get("counter") || 0;
  nex.kv.set("counter", prev + 1);
  return {
    ok: true,
    instance_id: nex.instanceId,
    token: nex.secrets.get("bot_token"),
    tag: nex.config.tag || "",
    counter: prev + 1
  };
};
exports.download = function(url) {
  return nex.media.downloadToTemp({ method: "GET", url: url }, { filename: "pic.png", mime_type: "image/png" });
};
`
	_ = os.WriteFile(filepath.Join(pluginDir, "manifest.json"), []byte(manifest), 0o600)
	_ = os.WriteFile(filepath.Join(pluginDir, "backend.js"), []byte(backend), 0o600)

	host := NewHost(st, mediaSrv.Client())
	ctx := context.Background()
	if _, err := host.InstallFromDir(ctx, pluginDir); err != nil {
		t.Fatalf("install plugin: %v", err)
	}

	_, m, err := host.LoadPluginAndManifest(ctx, "mock-channel")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	if m.Channel == nil || !m.Channel.SupportsTransport("http_poll") || !m.Channel.SupportsTransport("websocket") {
		t.Fatalf("unexpected channel manifest: %+v", m.Channel)
	}
	if err := CheckWSPermission(m, "wss://gateway.example.com/v10"); err != nil {
		t.Fatalf("expected ws permission allowed: %v", err)
	}
	if err := CheckWSPermission(m, "wss://evil.example.com/v10"); err == nil {
		t.Fatalf("expected ws permission denied for evil host")
	}

	// Execute same plugin across two independent bot instances
	resA, err := host.ExecChannelFn(ctx, "mock-channel", "bot_a", map[string]any{"tag": "A"}, map[string]string{"bot_token": "tok-A"}, "probe")
	if err != nil {
		t.Fatalf("exec bot_a: %v", err)
	}
	resB, err := host.ExecChannelFn(ctx, "mock-channel", "bot_b", map[string]any{"tag": "B"}, map[string]string{"bot_token": "tok-B"}, "probe")
	if err != nil {
		t.Fatalf("exec bot_b: %v", err)
	}
	resA2, err := host.ExecChannelFn(ctx, "mock-channel", "bot_a", map[string]any{"tag": "A"}, map[string]string{"bot_token": "tok-A"}, "probe")
	if err != nil {
		t.Fatalf("exec bot_a #2: %v", err)
	}

	mA := toMap(resA)
	mB := toMap(resB)
	mA2 := toMap(resA2)
	if mA["token"] != "tok-A" || mB["token"] != "tok-B" {
		t.Fatalf("secrets leaked across instances: A=%+v B=%+v", mA, mB)
	}
	if mA["counter"] != float64(1) || mB["counter"] != float64(1) || mA2["counter"] != float64(2) {
		t.Fatalf("kv not isolated across instances: A=%+v B=%+v A2=%+v", mA, mB, mA2)
	}

	// Media download primitive
	dlRes, err := host.ExecChannelFn(ctx, "mock-channel", "bot_a", nil, nil, "download", mediaSrv.URL+"/pic.png")
	if err != nil {
		t.Fatalf("exec download: %v", err)
	}
	dlMap := toMap(dlRes)
	mediaID, _ := dlMap["media_id"].(string)
	if mediaID == "" {
		t.Fatalf("expected media_id, got %+v", dlMap)
	}
	raw, info, err := host.ReadChannelMedia(mediaID)
	if err != nil || string(raw) != "fake-png-bytes" || info.MimeType != "image/png" {
		t.Fatalf("read channel media failed: raw=%q info=%+v err=%v", string(raw), info, err)
	}
	host.RemoveChannelMedia(mediaID)
}
