package appplugin

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nex-harness/nex/pkg/store"
)

func buildTestZip(files map[string]string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		fw, _ := zw.Create(name)
		_, _ = fw.Write([]byte(content))
	}
	_ = zw.Close()
	return buf.Bytes()
}

func TestAppPluginArchiveInstallPermissionsAndPrimitives(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var lastReqMethod, lastReqPath, lastReqBody string
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := make([]byte, 4096)
		n, _ := r.Body.Read(raw)
		mu.Lock()
		lastReqMethod = r.Method
		lastReqPath = r.URL.Path
		lastReqBody = string(raw[:n])
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"remote":"hello"}`))
	}))
	defer mockSrv.Close()

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	host := NewHost(st, mockSrv.Client())
	ctx := context.Background()

	// 1. Install .nexapp archive (with single root folder)
	archive := buildTestZip(map[string]string{
		"demo/manifest.json": `{
			"id": "demo-sync",
			"name": "Demo Sync",
			"version": "1.0.0",
			"runtime": "js",
			"backend": "backend.js",
			"provides": ["sync.provider"],
			"permissions": ["http:*", "fs:scope:notes", "kv", "secrets"],
			"settings_schema": [{"key":"endpoint","label":"Endpoint","type":"text","default":""}]
		}`,
		"demo/backend.js": `
			exports.onAction = function(action, payload) {
				if (action === "push") {
					nex.fs.writeFile("notes", "a.md", "# From JS");
					var up = nex.http.uploadFromFS("notes", "a.md", { method: "PUT", url: nex.config.endpoint + "/a.md" });
					nex.kv.set("last_status", up.status);
					return { status: up.status, kv: nex.kv.get("last_status") };
				}
				return { ok: true, secret: nex.secrets.get("api_token") };
			};
		`,
	})
	rec, err := host.InstallFromArchive(ctx, archive, "demo.nexapp")
	if err != nil {
		t.Fatalf("install archive: %v", err)
	}
	rec.Config["endpoint"] = mockSrv.URL
	if err := st.UpsertAppPlugin(ctx, *rec, map[string]string{"api_token": "sec-99"}); err != nil {
		t.Fatalf("update plugin config: %v", err)
	}

	res, err := host.InvokeAction(ctx, "demo-sync", "push", nil)
	if err != nil {
		t.Fatalf("invoke push: %v", err)
	}
	resMap := toMap(res)
	if resMap["status"] != float64(200) || resMap["kv"] != float64(200) {
		t.Fatalf("unexpected invoke result: %+v", resMap)
	}
	mu.Lock()
	if lastReqMethod != "PUT" || lastReqPath != "/a.md" || lastReqBody != "# From JS" {
		t.Fatalf("unexpected HTTP upload: method=%s path=%s body=%q", lastReqMethod, lastReqPath, lastReqBody)
	}
	mu.Unlock()

	// 2. Permission enforcement: another UI plugin without capabilities:sync.provider cannot invoke demo-sync
	badDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(badDir, "manifest.json"), []byte(`{
		"id": "untrusted-ui",
		"name": "Untrusted",
		"ui": { "entry": "index.html", "slots": ["rail"] },
		"permissions": ["fs:scope:notes"]
	}`), 0o600)
	_ = os.WriteFile(filepath.Join(badDir, "index.html"), []byte("<html></html>"), 0o600)
	if _, err := host.InstallFromDir(ctx, badDir); err != nil {
		t.Fatalf("install untrusted-ui: %v", err)
	}
	if _, err := host.HandleUIRPC(ctx, "untrusted-ui", "capabilities.invoke", map[string]any{
		"plugin_id": "demo-sync",
		"action":    "push",
	}); err == nil || !strings.Contains(err.Error(), "lacks capability permission") {
		t.Fatalf("expected capability permission error, got %v", err)
	}

	// Uninstall cleans archive files on disk
	instDir := rec.InstallDir
	if err := host.Uninstall(ctx, "demo-sync"); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if _, statErr := os.Stat(instDir); !os.IsNotExist(statErr) {
		t.Fatalf("expected archive install dir removed: %s", instDir)
	}
}

func TestUnifiedManifestValidationAndSeedBuiltins(t *testing.T) {
	t.Parallel()

	// Declarative provider preset infers server + ui targets and validates driver/proxy_mode.
	provManifest, err := ParseManifest([]byte(`{
		"id": "openrouter-preset",
		"name": "OpenRouter",
		"runtime": "declarative",
		"provides": ["ai.provider"],
		"provider": {
			"driver": "openai_chat",
			"base_url": "https://openrouter.ai/api/v1",
			"proxy_mode": "direct"
		},
		"settings_schema": [{"key": "api_key", "label": "API Key", "type": "password"}]
	}`))
	if err != nil {
		t.Fatalf("parse declarative provider manifest: %v", err)
	}
	if provManifest.Runtime != RuntimeDeclarative {
		t.Fatalf("expected declarative runtime, got %q", provManifest.Runtime)
	}
	if !provManifest.HasTarget(TargetServer) || !provManifest.HasTarget(TargetUI) || provManifest.HasTarget(TargetRunner) {
		t.Fatalf("unexpected inferred targets: %+v", provManifest.Targets)
	}

	// Sidecar + workflow manifest infers runner target.
	wfManifest, err := ParseManifest([]byte(`{
		"id": "code-review-wf",
		"name": "Code Review",
		"runtime": "sidecar",
		"provides": ["workflow"],
		"workflows": [{"name": "review", "kind": "prompt", "body": "Review {{args}}"}],
		"sidecar": {"command": "review-sidecar", "transport": "stdio"}
	}`))
	if err != nil {
		t.Fatalf("parse sidecar workflow manifest: %v", err)
	}
	if wfManifest.Runtime != RuntimeSidecar || !wfManifest.HasTarget(TargetRunner) {
		t.Fatalf("unexpected sidecar manifest: %+v", wfManifest)
	}

	// Invalid provider driver fails validation.
	if _, err := ParseManifest([]byte(`{
		"id": "bad-prov",
		"name": "Bad",
		"runtime": "declarative",
		"provider": {"driver": "unknown_wire"}
	}`)); err == nil {
		t.Fatalf("expected error for unsupported provider driver")
	}

	// SeedBuiltins is idempotent, preserves user state, and protects against uninstall.
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	host := NewHost(st, nil)
	ctx := context.Background()

	defs := []BuiltinDefinition{
		{
			Manifest: Manifest{
				ID:          "browser-use",
				Name:        "Browser Use",
				Version:     "1.0.0",
				Description: "Automate Chromium",
				Targets:     []string{TargetServer, TargetRunner, TargetUI},
				Provides:    []string{"agent.tool", "ui.stream"},
				Permissions: []string{"os:browser"},
				SettingsSchema: []SettingField{
					{Key: "headless", Label: "Headless", Type: "boolean", Default: true},
				},
			},
			DefaultEnabled: true,
			DefaultConfig:  map[string]any{"headless": true},
		},
	}
	if err := host.SeedBuiltins(ctx, defs); err != nil {
		t.Fatalf("first SeedBuiltins: %v", err)
	}
	rec, err := st.GetAppPlugin(ctx, "browser-use")
	if err != nil || rec == nil {
		t.Fatalf("get seeded builtin: rec=%v err=%v", rec, err)
	}
	if !rec.Builtin || !rec.Enabled || rec.Runtime != RuntimeBuiltin || rec.Config["headless"] != true {
		t.Fatalf("unexpected seeded builtin record: %+v", rec)
	}

	// User disables plugin and overrides config + scope.
	rec.Enabled = false
	rec.Config["headless"] = false
	rec.Scope = "runners"
	rec.AllowedRunnerIDs = []string{"run_1"}
	if err := st.UpsertAppPlugin(ctx, *rec, nil); err != nil {
		t.Fatalf("update builtin user state: %v", err)
	}

	// Re-seeding updates metadata version while preserving user Enabled/Config/Scope.
	defs[0].Manifest.Version = "1.1.0"
	if err := host.SeedBuiltins(ctx, defs); err != nil {
		t.Fatalf("second SeedBuiltins: %v", err)
	}
	after, err := st.GetAppPlugin(ctx, "browser-use")
	if err != nil || after == nil {
		t.Fatalf("get re-seeded builtin: %v", err)
	}
	if after.Version != "1.1.0" || after.Enabled || after.Config["headless"] != false || after.Scope != "runners" || len(after.AllowedRunnerIDs) != 1 || after.AllowedRunnerIDs[0] != "run_1" {
		t.Fatalf("expected user state preserved after SeedBuiltins, got %+v", after)
	}

	// Builtin cannot be uninstalled.
	if err := host.Uninstall(ctx, "browser-use"); err != ErrBuiltinUninstall {
		t.Fatalf("expected ErrBuiltinUninstall, got %v", err)
	}
}

func TestDefaultBuiltinsAndPrefsRoundTrip(t *testing.T) {
	t.Parallel()
	prefs := store.DefaultUserPreferences()
	prefs.BrowserEnabled = false
	prefs.BrowserMode = "attach_cdp"
	prefs.BrowserHeadless = false
	prefs.BrowserAttachURL = "http://127.0.0.1:9222"
	prefs.ComputerEnabled = true
	prefs.ComputerMaxLongEdge = 1600
	prefs.DisplayCodec = "h265"

	defs := DefaultBuiltins(prefs)
	if len(defs) != 2 {
		t.Fatalf("expected 2 default builtins, got %d", len(defs))
	}

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	host := NewHost(st, nil)
	ctx := context.Background()
	if err := host.SeedBuiltins(ctx, defs); err != nil {
		t.Fatalf("seed defaults: %v", err)
	}

	bRec, err := st.GetAppPlugin(ctx, BuiltinBrowserUseID)
	if err != nil || bRec == nil {
		t.Fatalf("get browser-use: rec=%v err=%v", bRec, err)
	}
	if bRec.Enabled || bRec.Config["mode"] != "attach_cdp" || bRec.Config["headless"] != false {
		t.Fatalf("unexpected browser-use config from prefs: enabled=%v cfg=%+v", bRec.Enabled, bRec.Config)
	}

	cRec, err := st.GetAppPlugin(ctx, BuiltinComputerUseID)
	if err != nil || cRec == nil {
		t.Fatalf("get computer-use: rec=%v err=%v", cRec, err)
	}
	if !cRec.Enabled || cRec.Config["display_codec"] != "h265" {
		t.Fatalf("unexpected computer-use config from prefs: enabled=%v cfg=%+v", cRec.Enabled, cRec.Config)
	}

	// Apply plugin updates back to UserPreferences.
	updated := store.DefaultUserPreferences()
	if !ApplyBuiltinPluginToPrefs(BuiltinBrowserUseID, true, map[string]any{
		"mode":         "managed_cdp",
		"headless":     false,
		"profile_mode": "ephemeral",
	}, &updated) {
		t.Fatalf("expected ApplyBuiltinPluginToPrefs true for browser-use")
	}
	if !updated.BrowserEnabled || updated.BrowserHeadless || updated.BrowserProfileMode != "ephemeral" {
		t.Fatalf("unexpected browser prefs after apply: %+v", updated)
	}

	if !ApplyBuiltinPluginToPrefs(BuiltinComputerUseID, false, map[string]any{
		"max_long_edge": float64(1920),
		"stream_fps":    "8",
		"display_codec": "av1",
	}, &updated) {
		t.Fatalf("expected ApplyBuiltinPluginToPrefs true for computer-use")
	}
	if updated.ComputerEnabled || updated.ComputerMaxLongEdge != 1920 || updated.ComputerStreamFPS != 8 || updated.DisplayCodec != "av1" {
		t.Fatalf("unexpected computer prefs after apply: %+v", updated)
	}
}

func TestProviderPluginsDeclarativeAndDynamicJS(t *testing.T) {
	t.Parallel()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	host := NewHost(st, nil)
	ctx := context.Background()

	// 1. Declarative provider preset
	declDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(declDir, "manifest.json"), []byte(`{
		"id": "openrouter-preset",
		"name": "OpenRouter",
		"version": "1.0.0",
		"runtime": "declarative",
		"provides": ["ai.provider"],
		"permissions": ["ai:provider", "secrets"],
		"provider": {
			"driver": "openai_chat",
			"base_url": "https://openrouter.ai/api/v1",
			"proxy_url": "http://127.0.0.1:7890",
			"default_headers": {"HTTP-Referer": "https://nex.local"},
			"models": [
				{"id": "anthropic/claude-sonnet-4", "display_name": "Claude Sonnet 4", "context_window": 200000, "supports_tools": true}
			]
		},
		"settings_schema": [
			{"key": "api_key", "label": "API Key", "type": "password"},
			{"key": "proxy_url", "label": "Proxy URL", "type": "text"}
		]
	}`), 0o600)
	rec, err := host.InstallFromDir(ctx, declDir)
	if err != nil {
		t.Fatalf("install declarative provider: %v", err)
	}
	rec.Config["proxy_url"] = "http://127.0.0.1:8888"
	if err := st.UpsertAppPlugin(ctx, *rec, map[string]string{"api_key": "or-secret-1"}); err != nil {
		t.Fatalf("save secret/config: %v", err)
	}
	provRec, models, err := host.MaterializeProvider(ctx, "openrouter-preset")
	if err != nil {
		t.Fatalf("MaterializeProvider declarative: %v", err)
	}
	if provRec.ID != "plugin:openrouter-preset" || provRec.APIKey != "or-secret-1" || provRec.ProxyURL != "http://127.0.0.1:8888" || provRec.ExtraHeaders["HTTP-Referer"] != "https://nex.local" {
		t.Fatalf("unexpected declarative ProviderRecord: %+v", provRec)
	}
	if len(models) != 1 || models[0].ProviderID != "plugin:openrouter-preset" || models[0].Source != "plugin:openrouter-preset" {
		t.Fatalf("unexpected declarative models: %+v", models)
	}

	// 2. Dynamic JS provider with resolveRequest, listModels, oauthStart, oauthCallback
	jsDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(jsDir, "manifest.json"), []byte(`{
		"id": "oauth-gw",
		"name": "OAuth Gateway",
		"version": "1.0.0",
		"runtime": "js",
		"backend": "backend.js",
		"provides": ["ai.provider"],
		"permissions": ["ai:provider", "secrets", "kv"],
		"provider": {
			"driver": "anthropic",
			"base_url": "https://gw.example.com/v1",
			"proxy_mode": "server_proxy",
			"auth_mode": "oauth"
		}
	}`), 0o600)
	_ = os.WriteFile(filepath.Join(jsDir, "backend.js"), []byte(`
		exports.oauthStart = function() {
			nex.kv.set("oauth_state", "st_123");
			return { auth_url: "https://auth.example.com/authorize?state=st_123", state: "st_123" };
		};
		exports.oauthCallback = function(params) {
			if (params.state !== nex.kv.get("oauth_state")) throw new Error("bad state");
			nex.secrets.set("access_token", "tok_" + params.code);
			return { ok: true, access_token: "tok_" + params.code };
		};
		exports.resolveRequest = function(req) {
			return {
				headers: { "X-Dynamic-Auth": "dyn-" + nex.secrets.get("access_token") },
				api_key: nex.secrets.get("access_token")
			};
		};
		exports.listModels = function() {
			return [{ id: "gw-claude-4", display_name: "GW Claude 4", context_window: 200000, supports_tools: true }];
		};
	`), 0o600)
	if _, err := host.InstallFromDir(ctx, jsDir); err != nil {
		t.Fatalf("install js provider: %v", err)
	}
	startRes, err := host.OAuthStart(ctx, "oauth-gw")
	if err != nil || startRes["state"] != "st_123" {
		t.Fatalf("OAuthStart: res=%+v err=%v", startRes, err)
	}
	cbRes, err := host.OAuthCallback(ctx, "oauth-gw", map[string]string{"state": "st_123", "code": "abc"})
	if err != nil || cbRes["ok"] != true {
		t.Fatalf("OAuthCallback: res=%+v err=%v", cbRes, err)
	}
	jsProv, _, err := host.MaterializeProvider(ctx, "oauth-gw")
	if err != nil {
		t.Fatalf("MaterializeProvider js: %v", err)
	}
	if jsProv.APIKey != "tok_abc" || jsProv.ExtraHeaders["X-Dynamic-Auth"] != "dyn-tok_abc" {
		t.Fatalf("unexpected dynamic provider: %+v", jsProv)
	}
	if err := st.UpsertProvider(ctx, *jsProv); err != nil {
		t.Fatalf("upsert js provider before SyncProviderModels: %v", err)
	}
	syncedModels, err := host.SyncProviderModels(ctx, "oauth-gw")
	if err != nil || len(syncedModels) != 1 || syncedModels[0].ID != "gw-claude-4" {
		t.Fatalf("SyncProviderModels: models=%+v err=%v", syncedModels, err)
	}
}
