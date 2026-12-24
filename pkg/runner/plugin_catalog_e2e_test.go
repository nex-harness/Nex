package runner

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nex-harness/nex/pkg/server"
	"github.com/nex-harness/nex/pkg/store"
)

func TestRunnerHostedPluginCatalogSourceAndInstallOverWS(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 1. Prepare a nex-plugins build repo on the Runner's machine:
	//    <repo>/dist/catalog.json + <repo>/dist/nex-plugin-remote-dev.nexapp
	repoRoot := t.TempDir()
	distDir := filepath.Join(repoRoot, "dist")
	if err := os.MkdirAll(distDir, 0o755); err != nil {
		t.Fatalf("mkdir dist: %v", err)
	}

	makeArchive := func(version string) ([]byte, string) {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		mf, _ := zw.Create("manifest.json")
		_, _ = mf.Write([]byte(fmt.Sprintf(`{
			"id": "nex-plugin-remote-dev",
			"name": "Remote Dev Provider",
			"version": %q,
			"description": "Built on dev runner without CI",
			"runtime": "declarative",
			"targets": ["server", "ui"],
			"provides": ["ai.provider"],
			"permissions": ["ai:provider", "secrets"],
			"provider": {
				"driver": "openai_chat",
				"base_url": "https://api.example.com/v1",
				"auth_mode": "api_key",
				"models": [{"id": "dev-model", "display_name": "Dev Model"}]
			}
		}`, version)))
		_ = zw.Close()
		b := buf.Bytes()
		sum := sha256.Sum256(b)
		return b, hex.EncodeToString(sum[:])
	}

	archiveV1, shaV1 := makeArchive("0.1.0")
	archivePath := filepath.Join(distDir, "nex-plugin-remote-dev.nexapp")
	if err := os.WriteFile(archivePath, archiveV1, 0o600); err != nil {
		t.Fatalf("write nexapp: %v", err)
	}

	writeCatalog := func(version, sha string) {
		payload := map[string]any{
			"version":      1,
			"generated_at": time.Now().Unix(),
			"plugins": []map[string]any{
				{
					"id":          "nex-plugin-remote-dev",
					"name":        "Remote Dev Provider",
					"version":     version,
					"description": "Built on dev runner without CI",
					"runtime":     "declarative",
					"targets":     []string{"server", "ui"},
					"provides":    []string{"ai.provider"},
					"permissions": []string{"ai:provider", "secrets"},
					"filename":    "nex-plugin-remote-dev.nexapp",
					"sha256":      sha,
					"official":    true,
					"author":      "Dev",
				},
			},
		}
		raw, _ := json.MarshalIndent(payload, "", "  ")
		if err := os.WriteFile(filepath.Join(distDir, "catalog.json"), raw, 0o600); err != nil {
			t.Fatalf("write catalog.json: %v", err)
		}
	}
	writeCatalog("0.1.0", shaV1)

	// Also create a raw unpacked plugin folder (no catalog.json) on the Runner for dir-scan + on-the-fly zip test.
	rawPluginsDir := t.TempDir()
	rawSub := filepath.Join(rawPluginsDir, "runner-dir-plugin")
	if err := os.MkdirAll(rawSub, 0o755); err != nil {
		t.Fatalf("mkdir rawSub: %v", err)
	}
	if err := os.WriteFile(filepath.Join(rawSub, "manifest.json"), []byte(`{
		"id": "runner-dir-plugin",
		"name": "Runner Dir Plugin",
		"version": "0.3.0",
		"description": "Zipped on the fly by Runner",
		"runtime": "declarative",
		"provides": ["agent.tool"]
	}`), 0o600); err != nil {
		t.Fatalf("write raw manifest: %v", err)
	}

	// File outside configured runner sources (must be rejected with 403).
	outsideFile := filepath.Join(t.TempDir(), "escape.nexapp")
	_ = os.WriteFile(outsideFile, archiveV1, 0o600)

	// 2. Start Control Plane Server (with empty default HTTP catalog)
	remoteEmpty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"official":[],"community":[],"updated_at":1}`))
	}))
	defer remoteEmpty.Close()

	srvStore, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer srvStore.Close()

	cpServer, err := server.New(server.Config{
		Store:            srvStore,
		PairingSecret:    "pair-secret-plugin",
		PluginCatalogURL: remoteEmpty.URL + "/v1/plugins",
		HTTPClient:       remoteEmpty.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cpServer.Close()

	httpSrv := httptest.NewServer(cpServer.Handler())
	defer httpSrv.Close()
	wsBase := "ws" + strings.TrimPrefix(httpSrv.URL, "http")

	// 3. Connect dev Runner node to Server over WebSocket
	node, err := NewNode(Config{
		RunnerID:         "dev_mac_1",
		Name:             "Dev MacBook",
		AuthToken:        "pair-secret-plugin",
		ServerWSURL:      wsBase + "/ws/runner",
		DataDir:          t.TempDir(),
		WorkspaceDefault: t.TempDir(),
		ProviderOverride: &mockE2EProvider{},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()

	connectDone := make(chan struct{})
	go func() {
		defer close(connectDone)
		node.StartConnectLoop(ctx)
	}()
	defer func() {
		cancel()
		httpSrv.Close()
		<-connectDone
	}()

	// Wait until Runner registers online with Server.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rec, rErr := srvStore.GetRunner(ctx, "dev_mac_1")
		if rErr == nil && rec != nil && rec.Status == "online" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}

	// 4. Add runner://dev_mac_1/<repoRoot> and runner://dev_mac_1/<rawPluginsDir> as catalog sources.
	toRunnerURL := func(rid, p string) string {
		s := filepath.ToSlash(p)
		if strings.HasPrefix(s, "/") {
			return "runner://" + rid + s
		}
		return "runner://" + rid + "/" + s
	}

	for _, srcURL := range []string{toRunnerURL("dev_mac_1", repoRoot), toRunnerURL("dev_mac_1", rawPluginsDir)} {
		body, _ := json.Marshal(map[string]any{"url": srcURL})
		resp, err := http.Post(httpSrv.URL+"/api/v1/app-plugins/catalog/sources", "application/json", bytes.NewReader(body))
		if err != nil || resp.StatusCode != http.StatusCreated {
			t.Fatalf("POST runner catalog source %s failed: resp=%v err=%v", srcURL, resp, err)
		}
		resp.Body.Close()
	}

	// 5. Fetch merged catalog -> contains both official dist plugin and auto-scanned dir plugin with runner:// download_url!
	type catItem struct {
		ID              string `json:"id"`
		Version         string `json:"version"`
		DownloadURL     string `json:"download_url"`
		SHA256          string `json:"sha256"`
		Installed       bool   `json:"installed"`
		UpdateAvailable bool   `json:"update_available"`
	}
	type catResp struct {
		Official   []catItem `json:"official"`
		Community  []catItem `json:"community"`
		HasUpdates bool      `json:"has_updates"`
	}

	getCatalog := func(refresh bool) catResp {
		u := httpSrv.URL + "/api/v1/app-plugins/catalog"
		if refresh {
			u += "?refresh=1"
		}
		r, err := http.Get(u)
		if err != nil || r.StatusCode != http.StatusOK {
			t.Fatalf("GET %s failed: resp=%v err=%v", u, r, err)
		}
		defer r.Body.Close()
		var out catResp
		if err := json.NewDecoder(r.Body).Decode(&out); err != nil {
			t.Fatalf("decode catalog: %v", err)
		}
		return out
	}

	cat1 := getCatalog(false)
	if len(cat1.Official) != 1 || cat1.Official[0].ID != "nex-plugin-remote-dev" || !strings.HasPrefix(cat1.Official[0].DownloadURL, "runner://dev_mac_1/") {
		t.Fatalf("expected runner:// official plugin, got %+v", cat1.Official)
	}
	if len(cat1.Community) != 1 || cat1.Community[0].ID != "runner-dir-plugin" || !strings.HasPrefix(cat1.Community[0].DownloadURL, "runner://dev_mac_1/") {
		t.Fatalf("expected runner:// scanned dir plugin, got %+v", cat1.Community)
	}

	// 6. Attempt to install a path OUTSIDE configured runner sources -> rejected with 403!
	badBody, _ := json.Marshal(map[string]string{
		"url": toRunnerURL("dev_mac_1", outsideFile),
	})
	badResp, err := http.Post(httpSrv.URL+"/api/v1/app-plugins/install-url", "application/json", bytes.NewReader(badBody))
	if err != nil || badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for outside runner path, got resp=%v err=%v", badResp, err)
	}
	badResp.Body.Close()

	// 7. Install built .nexapp over WebSocket from Runner -> installs & materializes provider on Server!
	inst1Body, _ := json.Marshal(map[string]string{
		"url":    cat1.Official[0].DownloadURL,
		"sha256": cat1.Official[0].SHA256,
	})
	inst1Resp, err := http.Post(httpSrv.URL+"/api/v1/app-plugins/install-url", "application/json", bytes.NewReader(inst1Body))
	if err != nil || inst1Resp.StatusCode != http.StatusCreated {
		t.Fatalf("install runner .nexapp failed: resp=%v err=%v", inst1Resp, err)
	}
	inst1Resp.Body.Close()
	if prov, pErr := srvStore.GetProvider(ctx, "plugin:nex-plugin-remote-dev"); pErr != nil || prov == nil {
		t.Fatalf("expected provider materialized from runner bundle, got prov=%+v err=%v", prov, pErr)
	}

	// 8. Install unpacked directory plugin over WebSocket (Runner zips it on the fly!)
	inst2Body, _ := json.Marshal(map[string]string{
		"url": cat1.Community[0].DownloadURL,
	})
	inst2Resp, err := http.Post(httpSrv.URL+"/api/v1/app-plugins/install-url", "application/json", bytes.NewReader(inst2Body))
	if err != nil || inst2Resp.StatusCode != http.StatusCreated {
		t.Fatalf("install runner dir plugin failed: resp=%v err=%v", inst2Resp, err)
	}
	inst2Resp.Body.Close()
	if rec, rErr := srvStore.GetAppPlugin(ctx, "runner-dir-plugin"); rErr != nil || rec == nil {
		t.Fatalf("expected runner-dir-plugin installed on server, got rec=%+v err=%v", rec, rErr)
	}

	// 9. Conditional refresh over WS: unchanged -> NotModified (has_updates=false); rebuilt v0.2.0 -> has_updates=true!
	catUnchanged := getCatalog(true)
	if catUnchanged.HasUpdates {
		t.Fatalf("expected has_updates=false on unchanged runner catalog")
	}

	archiveV2, shaV2 := makeArchive("0.2.0")
	_ = os.WriteFile(archivePath, archiveV2, 0o600)
	writeCatalog("0.2.0", shaV2)

	catUpdated := getCatalog(true)
	if !catUpdated.HasUpdates || len(catUpdated.Official) != 1 || catUpdated.Official[0].Version != "0.2.0" || !catUpdated.Official[0].UpdateAvailable {
		t.Fatalf("expected rebuilt v0.2.0 detected over WS with update_available=true, got %+v", catUpdated)
	}
}
