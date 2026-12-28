package server

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dop251/goja"
	"github.com/nex-harness/nex/pkg/appplugin"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

type davMemFile struct {
	data []byte
	etag string
}

type davMockServer struct {
	mu    sync.Mutex
	user  string
	pass  string
	files map[string]davMemFile
	dirs  map[string]bool
	seq   int
}

func newDAVMock(user, pass string) *davMockServer {
	return &davMockServer{
		user:  user,
		pass:  pass,
		files: make(map[string]davMemFile),
		dirs:  map[string]bool{"": true},
	}
}

func (s *davMockServer) setFile(rel string, data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	parts := strings.Split(rel, "/")
	cur := ""
	for i := 0; i < len(parts)-1; i++ {
		if cur == "" {
			cur = parts[i]
		} else {
			cur += "/" + parts[i]
		}
		s.dirs[cur] = true
	}
	sum := sha256.Sum256(data)
	s.files[rel] = davMemFile{
		data: append([]byte(nil), data...),
		etag: fmt.Sprintf(`"%d-%s"`, s.seq, hex.EncodeToString(sum[:4])),
	}
}

func davParentDir(p string) string {
	idx := strings.LastIndex(p, "/")
	if idx < 0 {
		return ""
	}
	return p[:idx]
}

func (s *davMockServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u, p, ok := r.BasicAuth()
	if !ok || u != s.user || p != s.pass {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	const prefix = "/dav"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, prefix), "/")

	s.mu.Lock()
	defer s.mu.Unlock()

	switch r.Method {
	case "PROPFIND":
		depth := r.Header.Get("Depth")
		var b strings.Builder
		b.WriteString(`<?xml version="1.0" encoding="utf-8"?><D:multistatus xmlns:D="DAV:">`)
		writeResp := func(href string, isDir bool, etag string) {
			b.WriteString("<D:response><D:href>")
			b.WriteString(href)
			b.WriteString("</D:href><D:propstat><D:prop>")
			if isDir {
				b.WriteString("<D:resourcetype><D:collection/></D:resourcetype>")
			} else {
				b.WriteString("<D:resourcetype/>")
				b.WriteString("<D:getetag>")
				b.WriteString(etag)
				b.WriteString("</D:getetag>")
			}
			b.WriteString("</D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>")
		}
		curHref := prefix + "/"
		if rel != "" {
			curHref = prefix + "/" + rel + "/"
		}
		writeResp(curHref, true, "")
		if depth == "1" {
			for d := range s.dirs {
				if d != "" && d != rel && davParentDir(d) == rel {
					writeResp(prefix+"/"+d+"/", true, "")
				}
			}
			for fPath, fVal := range s.files {
				if davParentDir(fPath) == rel {
					writeResp(prefix+"/"+fPath, false, fVal.etag)
				}
			}
		}
		b.WriteString(`</D:multistatus>`)
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, b.String())

	case "MKCOL":
		if rel != "" {
			s.dirs[rel] = true
		}
		w.WriteHeader(http.StatusCreated)

	case http.MethodGet:
		f, exists := s.files[rel]
		if !exists {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("ETag", f.etag)
		_, _ = w.Write(f.data)

	case http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		s.seq++
		sum := sha256.Sum256(body)
		etag := fmt.Sprintf(`"%d-%s"`, s.seq, hex.EncodeToString(sum[:4]))
		s.files[rel] = davMemFile{data: body, etag: etag}
		w.Header().Set("ETag", etag)
		w.WriteHeader(http.StatusCreated)

	case http.MethodDelete:
		delete(s.files, rel)
		delete(s.dirs, rel)
		w.WriteHeader(http.StatusNoContent)

	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func TestExternalNexappPluginsEndToEnd(t *testing.T) {
	t.Parallel()
	pluginsRepoRoot := "/Users/tylinux/Developer/Projects/nex-plugins"
	if _, err := os.Stat(filepath.Join(pluginsRepoRoot, "plugins", "nex-plugin-notes", "manifest.json")); err != nil {
		t.Skip("standalone nex-plugins repository not present")
	}

	var tgMu sync.Mutex
	var tgPayloads []string
	tgMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		tgMu.Lock()
		tgPayloads = append(tgPayloads, string(raw))
		tgMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":10}}`)
	}))
	defer tgMock.Close()

	dav := newDAVMock("alice", "davpass")
	dav.setFile("remote.md", []byte("# Remote Note\n"))
	davMock := httptest.NewServer(dav)
	defer davMock.Close()

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	srv, err := New(Config{Store: st, HTTPClient: tgMock.Client()})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	defer srv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Helper to install plugin via multipart .nexapp archive upload
	installArchive := func(archivePath string) {
		raw, rErr := os.ReadFile(archivePath)
		if rErr != nil {
			t.Fatalf("read %s: %v", archivePath, rErr)
		}
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		fw, _ := mw.CreateFormFile("file", filepath.Base(archivePath))
		_, _ = fw.Write(raw)
		_ = mw.Close()
		resp, err := http.Post(ts.URL+"/api/v1/app-plugins/install-archive", mw.FormDataContentType(), &buf)
		if err != nil || resp.StatusCode != http.StatusCreated {
			bodyBytes, _ := io.ReadAll(resp.Body)
			t.Fatalf("install archive %s: resp=%v body=%s err=%v", archivePath, resp, string(bodyBytes), err)
		}
		resp.Body.Close()
	}

	// 1. Install nex-plugin-telegram-notify & nex-plugin-webdav-sync as .nexapp archives, and nex-plugin-notes from local directory
	installArchive(filepath.Join(pluginsRepoRoot, "dist", "nex-plugin-telegram-notify.nexapp"))
	installArchive(filepath.Join(pluginsRepoRoot, "dist", "nex-plugin-webdav-sync.nexapp"))

	dirBody, _ := json.Marshal(map[string]string{"path": filepath.Join(pluginsRepoRoot, "plugins", "nex-plugin-notes")})
	dirResp, err := http.Post(ts.URL+"/api/v1/app-plugins/install-dir", "application/json", bytes.NewReader(dirBody))
	if err != nil || dirResp.StatusCode != http.StatusCreated {
		t.Fatalf("install notes dir: resp=%v err=%v", dirResp, err)
	}
	dirResp.Body.Close()

	// 2. Configure telegram-notify & verify secret masking
	tgCfgBody, _ := json.Marshal(map[string]any{
		"enabled": true,
		"config": map[string]any{
			"chat_id":      "-100777",
			"api_base_url": tgMock.URL,
			"events":       []string{"task_completed"},
		},
		"secrets": map[string]string{"bot_token": "secret-tg-tok"},
	})
	reqTG, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/app-plugins/nex-plugin-telegram-notify", bytes.NewReader(tgCfgBody))
	respTG, _ := http.DefaultClient.Do(reqTG)
	respTG.Body.Close()

	listResp, _ := http.Get(ts.URL + "/api/v1/app-plugins")
	listBytes, _ := io.ReadAll(listResp.Body)
	listResp.Body.Close()
	if strings.Contains(string(listBytes), "secret-tg-tok") {
		t.Fatalf("secret leaked in GET /api/v1/app-plugins: %s", string(listBytes))
	}

	// Invoke telegram test action
	invTG, _ := json.Marshal(map[string]any{"action": "test"})
	invTGResp, err := http.Post(ts.URL+"/api/v1/app-plugins/nex-plugin-telegram-notify/invoke", "application/json", bytes.NewReader(invTG))
	if err != nil || invTGResp.StatusCode != http.StatusOK {
		t.Fatalf("telegram invoke test failed: resp=%v err=%v", invTGResp, err)
	}
	invTGResp.Body.Close()

	// Emit real server notification -> triggers telegram-notify asynchronously
	srv.emitClientNotification(context.Background(), protocol.ClientNotificationPayload{
		SessionID:    "sess_plug_1",
		Kind:         "task_completed",
		SessionTitle: "Plugin Host Build",
		Body:         "Everything runs as .nexapp!",
	})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tgMu.Lock()
		n := len(tgPayloads)
		tgMu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	tgMu.Lock()
	if len(tgPayloads) < 2 || !strings.Contains(tgPayloads[1], "Plugin Host Build") {
		tgMu.Unlock()
		t.Fatalf("expected 2 telegram deliveries including session notification, got %+v", tgPayloads)
	}
	tgMu.Unlock()

	// 3. Configure webdav-sync and test WebDAV probe
	wdCfgBody, _ := json.Marshal(map[string]any{
		"enabled": true,
		"config": map[string]any{
			"webdav_url":        davMock.URL + "/dav",
			"webdav_username":   "alice",
			"sync_interval_sec": 300,
			"scope":             "notes",
		},
		"secrets": map[string]string{"webdav_password": "davpass"},
	})
	reqWD, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/app-plugins/nex-plugin-webdav-sync", bytes.NewReader(wdCfgBody))
	respWD, _ := http.DefaultClient.Do(reqWD)
	respWD.Body.Close()

	// 4. Serve Notes iframe HTML asset
	assetResp, err := http.Get(ts.URL + "/api/v1/app-plugins/nex-plugin-notes/assets/ui/index.html")
	if err != nil || assetResp.StatusCode != http.StatusOK {
		t.Fatalf("fetch notes ui/index.html: resp=%v err=%v", assetResp, err)
	}
	assetBytes, _ := io.ReadAll(assetResp.Body)
	assetResp.Body.Close()
	if !strings.Contains(string(assetBytes), "Nex Notes") {
		t.Fatalf("unexpected notes html: %s", string(assetBytes))
	}

	// 5. Notes UI RPC writes local/idea.md, discovers sync.provider (webdav-sync), and triggers bidirectional sync!
	rpcCall := func(method string, params map[string]any) map[string]any {
		body, _ := json.Marshal(map[string]any{"method": method, "params": params})
		r, rErr := http.Post(ts.URL+"/api/v1/app-plugins/nex-plugin-notes/rpc", "application/json", bytes.NewReader(body))
		if rErr != nil {
			t.Fatalf("rpc %s: %v", method, rErr)
		}
		defer r.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(r.Body).Decode(&out)
		if out["ok"] != true {
			t.Fatalf("rpc %s not ok: %+v", method, out)
		}
		return out
	}

	rpcCall("fs.writeFile", map[string]any{
		"scope":   "notes",
		"path":    "local/idea.md",
		"content": "# Local Idea\nLink [[remote]]",
	})

	caps := rpcCall("capabilities.list", map[string]any{"capability": "sync.provider"})
	providers, _ := caps["data"].([]any)
	if len(providers) != 1 || providers[0].(map[string]any)["id"] != "nex-plugin-webdav-sync" {
		t.Fatalf("expected nex-plugin-webdav-sync in sync.provider list, got %+v", caps)
	}

	syncOut := rpcCall("capabilities.invoke", map[string]any{
		"plugin_id": "nex-plugin-webdav-sync",
		"action":    "sync",
		"payload":   map[string]any{"scope": "notes"},
	})
	syncData := syncOut["data"].(map[string]any)
	if syncData["pulled"] != float64(1) || syncData["pushed"] != float64(1) {
		t.Fatalf("expected pulled=1 pushed=1 from webdav-sync plugin, got %+v", syncData)
	}

	// Verify pulled remote.md is readable from notes RPC
	readRemote := rpcCall("fs.readFile", map[string]any{"scope": "notes", "path": "remote.md"})
	if !strings.Contains(readRemote["data"].(map[string]any)["content"].(string), "Remote Note") {
		t.Fatalf("expected remote.md content via notes RPC, got %+v", readRemote)
	}

	// Verify pushed local/idea.md landed in mock WebDAV server
	dav.mu.Lock()
	pushedFile, hasPushed := dav.files["local/idea.md"]
	dav.mu.Unlock()
	if !hasPushed || !strings.Contains(string(pushedFile.data), "# Local Idea") {
		t.Fatalf("expected local/idea.md pushed to WebDAV, got has=%v data=%q", hasPushed, string(pushedFile.data))
	}
}

func TestAppPluginAssetAuthBoundary(t *testing.T) {
	t.Parallel()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	pluginDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(pluginDir, "ui"), 0o700)
	_ = os.WriteFile(filepath.Join(pluginDir, "manifest.json"), []byte(`{
		"id": "nex-plugin-demo",
		"name": "Demo",
		"ui": { "entry": "ui/index.html", "slots": ["rail"] }
	}`), 0o600)
	_ = os.WriteFile(filepath.Join(pluginDir, "ui", "index.html"), []byte(`<link rel="stylesheet" href="./styles.css">`), 0o600)
	_ = os.WriteFile(filepath.Join(pluginDir, "ui", "styles.css"), []byte(`body { color: red; }`), 0o600)

	srv, err := New(Config{Store: st})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	defer srv.Close()

	if _, err := srv.appPluginHost.InstallFromDir(context.Background(), pluginDir); err != nil {
		t.Fatalf("install plugin: %v", err)
	}
	// Enable Web Password Auth
	if err := srv.saveWebAuthConfig(context.Background(), webAuthConfig{PasswordHash: "fake-bcrypt-hash"}); err != nil {
		t.Fatalf("enable web auth: %v", err)
	}

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Unauthenticated GET to sandboxed iframe subresource assets succeeds (200)
	cssResp, err := http.Get(ts.URL + "/api/v1/app-plugins/nex-plugin-demo/assets/ui/styles.css")
	if err != nil || cssResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for plugin asset without auth, got resp=%v err=%v", cssResp, err)
	}
	cssResp.Body.Close()

	// Unauthenticated requests to plugin RPC or list endpoints MUST still return 401 Unauthorized
	rpcResp, err := http.Post(ts.URL+"/api/v1/app-plugins/nex-plugin-demo/rpc", "application/json", strings.NewReader(`{"method":"plugin.info"}`))
	if err != nil || rpcResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated RPC, got resp=%v err=%v", rpcResp, err)
	}
	rpcResp.Body.Close()
}

func TestAppPluginFilteringScopeSnapshotAndBuiltinProtection(t *testing.T) {
	t.Parallel()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	srv, err := New(Config{Store: st})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	defer srv.Close()

	ctx := context.Background()
	// New(...) auto-seeds browser-use and computer-use builtin plugins.
	if bRec, err := st.GetAppPlugin(ctx, appplugin.BuiltinBrowserUseID); err != nil || bRec == nil || !bRec.Builtin {
		t.Fatalf("expected auto-seeded browser-use builtin, got rec=%+v err=%v", bRec, err)
	}
	if cRec, err := st.GetAppPlugin(ctx, appplugin.BuiltinComputerUseID); err != nil || cRec == nil || !cRec.Builtin {
		t.Fatalf("expected auto-seeded computer-use builtin, got rec=%+v err=%v", cRec, err)
	}

	provDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(provDir, "manifest.json"), []byte(`{
		"id": "deepseek-preset",
		"name": "DeepSeek",
		"version": "1.0.0",
		"runtime": "declarative",
		"provides": ["ai.provider"],
		"provider": {"driver": "openai_chat", "base_url": "https://api.deepseek.com/v1"}
	}`), 0o600)
	if _, err := srv.appPluginHost.InstallFromDir(ctx, provDir); err != nil {
		t.Fatalf("install provider plugin: %v", err)
	}

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Filter by provide=ai.provider
	resp, err := http.Get(ts.URL + "/api/v1/app-plugins?provide=ai.provider")
	if err != nil {
		t.Fatalf("list filtered by provide: %v", err)
	}
	var filtered []store.AppPluginRecord
	_ = json.NewDecoder(resp.Body).Decode(&filtered)
	resp.Body.Close()
	if len(filtered) != 1 || filtered[0].ID != "deepseek-preset" {
		t.Fatalf("expected only deepseek-preset for provide=ai.provider, got %+v", filtered)
	}

	// Filter by target=runner returns both seeded builtins
	resp2, err := http.Get(ts.URL + "/api/v1/app-plugins?target=runner")
	if err != nil {
		t.Fatalf("list filtered by target: %v", err)
	}
	var runnerList []store.AppPluginRecord
	_ = json.NewDecoder(resp2.Body).Decode(&runnerList)
	resp2.Body.Close()
	if len(runnerList) != 2 {
		t.Fatalf("expected 2 builtin runner plugins, got %+v", runnerList)
	}

	// Update scope & allowed_runner_ids on browser-use
	putBody := []byte(`{"enabled":false,"scope":"runners","allowed_runner_ids":["run_a"]}`)
	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/app-plugins/browser-use", bytes.NewReader(putBody))
	putResp, err := http.DefaultClient.Do(req)
	if err != nil || putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT browser-use failed: resp=%v err=%v", putResp, err)
	}
	putResp.Body.Close()

	snapA, err := srv.buildConfigSnapshot(ctx, "run_a")
	if err != nil {
		t.Fatalf("snapshot run_a: %v", err)
	}
	if !snapA.PluginBundlesSynced || len(snapA.PluginBundles) != 2 {
		t.Fatalf("unexpected snapshot PluginBundles for run_a: synced=%v bundles=%+v", snapA.PluginBundlesSynced, snapA.PluginBundles)
	}
	var foundBrowserA bool
	for _, b := range snapA.PluginBundles {
		if b.ID == appplugin.BuiltinBrowserUseID {
			foundBrowserA = true
			if b.Enabled {
				t.Fatalf("expected browser-use disabled in run_a snapshot, got %+v", b)
			}
		}
	}
	if !foundBrowserA {
		t.Fatalf("expected browser-use bundle in run_a snapshot, got %+v", snapA.PluginBundles)
	}

	snapB, err := srv.buildConfigSnapshot(ctx, "run_b")
	if err != nil {
		t.Fatalf("snapshot run_b: %v", err)
	}
	for _, b := range snapB.PluginBundles {
		if b.ID == appplugin.BuiltinBrowserUseID {
			t.Fatalf("expected browser-use excluded from run_b by scope=runners, got %+v", snapB.PluginBundles)
		}
	}

	// Builtin uninstall returns 400 Bad Request
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/app-plugins/browser-use", nil)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil || delResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 deleting builtin plugin, got resp=%v err=%v", delResp, err)
	}
	delResp.Body.Close()
}

func TestBuiltinPluginsBidirectionalPrefsSync(t *testing.T) {
	t.Parallel()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	srv, err := New(Config{Store: st})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	defer srv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Plugin PUT -> Preferences
	putBody := []byte(`{"enabled":false,"config":{"mode":"attach_cdp","headless":false,"profile_mode":"ephemeral"}}`)
	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/app-plugins/browser-use", bytes.NewReader(putBody))
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT browser-use: resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	prefResp, err := http.Get(ts.URL + "/api/v1/preferences")
	if err != nil {
		t.Fatalf("GET preferences: %v", err)
	}
	var prefs store.UserPreferences
	_ = json.NewDecoder(prefResp.Body).Decode(&prefs)
	prefResp.Body.Close()
	if prefs.BrowserEnabled || prefs.BrowserHeadless || prefs.BrowserMode != "attach_cdp" || prefs.BrowserProfileMode != "ephemeral" {
		t.Fatalf("expected browser prefs synced from plugin PUT, got %+v", prefs)
	}

	// 2. Preferences PUT -> Plugin
	prefs.ComputerEnabled = false
	prefs.ComputerMaxLongEdge = 1600
	prefs.DisplayCodec = "av1"
	prefBytes, _ := json.Marshal(prefs)
	prefReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/preferences", bytes.NewReader(prefBytes))
	prefPutResp, err := http.DefaultClient.Do(prefReq)
	if err != nil || prefPutResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT preferences: resp=%v err=%v", prefPutResp, err)
	}
	prefPutResp.Body.Close()

	plugResp, err := http.Get(ts.URL + "/api/v1/app-plugins/computer-use")
	if err != nil {
		t.Fatalf("GET computer-use: %v", err)
	}
	var compRec store.AppPluginRecord
	_ = json.NewDecoder(plugResp.Body).Decode(&compRec)
	plugResp.Body.Close()
	if compRec.Enabled || compRec.Config["max_long_edge"] != float64(1600) || compRec.Config["display_codec"] != "av1" {
		t.Fatalf("expected computer-use plugin synced from preferences PUT, got %+v", compRec)
	}
}

func TestAIProviderPluginMaterializationOAuthSyncAndProxy(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var gotAuth, gotCustomHeader string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuth = r.Header.Get("Authorization")
		gotCustomHeader = r.Header.Get("X-Provider-Tag")
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	srv, err := New(Config{Store: st})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	defer srv.Close()

	pluginDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(pluginDir, "manifest.json"), []byte(fmt.Sprintf(`{
		"id": "custom-gw",
		"name": "Custom GW",
		"version": "1.0.0",
		"runtime": "js",
		"backend": "backend.js",
		"provides": ["ai.provider"],
		"permissions": ["ai:provider", "secrets", "kv"],
		"provider": {
			"driver": "openai_chat",
			"base_url": %q,
			"proxy_mode": "server_proxy",
			"auth_mode": "oauth",
			"models": [{"id": "gw-seed", "display_name": "GW Seed", "context_window": 128000}]
		}
	}`, upstream.URL)), 0o600)
	_ = os.WriteFile(filepath.Join(pluginDir, "backend.js"), []byte(`
		exports.oauthStart = function() {
			return { auth_url: "https://oauth.example.local/auth?state=s1", state: "s1" };
		};
		exports.oauthCallback = function(params) {
			nex.secrets.set("access_token", "oauth-tok-" + params.code);
			return { ok: true };
		};
		exports.resolveRequest = function() {
			var tok = nex.secrets.get("access_token") || "seed-tok";
			return { api_key: tok, headers: { "X-Provider-Tag": "from-js-" + tok } };
		};
		exports.listModels = function() {
			return [{ id: "gw-live-1", display_name: "GW Live 1", context_window: 200000, supports_tools: true }];
		};
	`), 0o600)

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Install via API
	bodyBytes, _ := json.Marshal(map[string]string{"path": pluginDir})
	instResp, err := http.Post(ts.URL+"/api/v1/app-plugins/install-dir", "application/json", bytes.NewReader(bodyBytes))
	if err != nil || instResp.StatusCode != http.StatusCreated {
		t.Fatalf("install provider plugin: resp=%v err=%v", instResp, err)
	}
	instResp.Body.Close()

	// Verify materialized provider exists in /api/v1/providers
	provResp, err := http.Get(ts.URL + "/api/v1/providers")
	if err != nil {
		t.Fatalf("list providers: %v", err)
	}
	var providers []store.ProviderRecord
	_ = json.NewDecoder(provResp.Body).Decode(&providers)
	provResp.Body.Close()
	var found bool
	for _, p := range providers {
		if p.ID == "plugin:custom-gw" && p.PluginID == "custom-gw" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected materialized provider plugin:custom-gw in %+v", providers)
	}

	// OAuth start + callback updates token used by llm-proxy
	startResp, err := http.Post(ts.URL+"/api/v1/app-plugins/custom-gw/oauth/start", "application/json", strings.NewReader(`{}`))
	if err != nil || startResp.StatusCode != http.StatusOK {
		t.Fatalf("oauth/start: resp=%v err=%v", startResp, err)
	}
	startResp.Body.Close()

	cbResp, err := http.Get(ts.URL + "/api/v1/app-plugins/custom-gw/oauth/callback?code=xyz")
	if err != nil || cbResp.StatusCode != http.StatusOK {
		t.Fatalf("oauth/callback: resp=%v err=%v", cbResp, err)
	}
	cbResp.Body.Close()

	// Sync models dynamically
	syncResp, err := http.Post(ts.URL+"/api/v1/app-plugins/custom-gw/sync-models", "application/json", strings.NewReader(`{}`))
	if err != nil || syncResp.StatusCode != http.StatusOK {
		t.Fatalf("sync-models: resp=%v err=%v", syncResp, err)
	}
	var syncOut struct {
		OK     bool `json:"ok"`
		Models []struct {
			ID string `json:"id"`
		} `json:"models"`
	}
	_ = json.NewDecoder(syncResp.Body).Decode(&syncOut)
	syncResp.Body.Close()
	if !syncOut.OK || len(syncOut.Models) != 1 || syncOut.Models[0].ID != "gw-live-1" {
		t.Fatalf("unexpected sync-models response: %+v", syncOut)
	}

	// Proxy forwards dynamic OAuth token & custom header
	proxyResp, err := http.Post(ts.URL+"/llm-proxy/plugin:custom-gw/chat/completions", "application/json", strings.NewReader(`{}`))
	if err != nil || proxyResp.StatusCode != http.StatusOK {
		t.Fatalf("llm-proxy failed: resp=%v err=%v", proxyResp, err)
	}
	proxyResp.Body.Close()

	mu.Lock()
	if gotAuth != "Bearer oauth-tok-xyz" || gotCustomHeader != "from-js-oauth-tok-xyz" {
		mu.Unlock()
		t.Fatalf("unexpected upstream headers: auth=%q tag=%q", gotAuth, gotCustomHeader)
	}
	mu.Unlock()

	// Uninstall removes materialized provider
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/app-plugins/custom-gw", nil)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil || delResp.StatusCode != http.StatusOK {
		t.Fatalf("delete provider plugin: resp=%v err=%v", delResp, err)
	}
	delResp.Body.Close()
	if _, err := st.GetProvider(context.Background(), "plugin:custom-gw"); err == nil {
		t.Fatalf("expected plugin:custom-gw provider deleted after uninstall")
	}
}

func TestWorkflowBundlePluginSnapshotSync(t *testing.T) {
	t.Parallel()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	srv, err := New(Config{Store: st})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	defer srv.Close()

	pluginDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(pluginDir, "workflows"), 0o700)
	_ = os.MkdirAll(filepath.Join(pluginDir, "skills"), 0o700)
	_ = os.WriteFile(filepath.Join(pluginDir, "workflows", "pr-review.md"), []byte("Review PR carefully: {{args}}"), 0o600)
	_ = os.WriteFile(filepath.Join(pluginDir, "skills", "review-checklist.md"), []byte("# Checklist\n- Check error handling"), 0o600)
	_ = os.WriteFile(filepath.Join(pluginDir, "runner.ts"), []byte(`
export default function(nex: any) {
  nex.registerTool("pr_lint_hint", {
    description: "Return lint hint",
    inputSchema: { type: "object", properties: {} },
    execute() { return "no lint issues"; }
  });
}
`), 0o600)
	_ = os.WriteFile(filepath.Join(pluginDir, "manifest.json"), []byte(`{
		"id": "pr-bundle",
		"name": "PR Review Bundle",
		"version": "1.0.0",
		"runtime": "js",
		"runner_entry": "runner.ts",
		"provides": ["workflow", "agent.skill", "agent.tool"],
		"permissions": ["workflow:run", "tool:register"],
		"workflows": [
			{
				"name": "pr-review",
				"title": "PR Review",
				"description": "Structured PR review",
				"kind": "prompt",
				"entry": "workflows/pr-review.md"
			}
		],
		"skills": [
			{
				"name": "review-checklist",
				"description": "PR checklist",
				"entry": "skills/review-checklist.md"
			}
		]
	}`), 0o600)

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	bodyBytes, _ := json.Marshal(map[string]string{"path": pluginDir})
	instResp, err := http.Post(ts.URL+"/api/v1/app-plugins/install-dir", "application/json", bytes.NewReader(bodyBytes))
	if err != nil || instResp.StatusCode != http.StatusCreated {
		t.Fatalf("install workflow bundle: resp=%v err=%v", instResp, err)
	}
	instResp.Body.Close()

	snap, err := srv.buildConfigSnapshot(context.Background(), "run_1")
	if err != nil {
		t.Fatalf("buildConfigSnapshot: %v", err)
	}
	var found *protocol.PluginBundleSync
	for i := range snap.PluginBundles {
		if snap.PluginBundles[i].ID == "pr-bundle" {
			found = &snap.PluginBundles[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("expected pr-bundle in PluginBundles, got %+v", snap.PluginBundles)
	}
	if found.RunnerJS == "" || found.RunnerJSHash == "" {
		t.Fatalf("expected compiled RunnerJS and hash in bundle, got %+v", found)
	}
	if len(found.Workflows) != 1 || found.Workflows[0].Name != "pr-review" || !strings.Contains(found.Workflows[0].Body, "Review PR carefully") {
		t.Fatalf("unexpected bundled workflows: %+v", found.Workflows)
	}
	if len(found.Skills) != 1 || found.Skills[0].Name != "review-checklist" || !strings.Contains(found.Skills[0].ContentMD, "Check error handling") {
		t.Fatalf("unexpected bundled skills: %+v", found.Skills)
	}
}

func TestAppPluginMarketplaceCatalogAndInstallURL(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	fw, _ := zw.Create("manifest.json")
	_, _ = fw.Write([]byte(`{
		"id": "nex-plugin-deepseek",
		"name": "DeepSeek",
		"version": "0.2.0",
		"description": "DeepSeek provider preset",
		"runtime": "declarative",
		"provides": ["ai.provider"],
		"permissions": ["ai:provider", "secrets"],
		"provider": {"driver": "openai_chat", "base_url": "https://api.deepseek.com/v1"}
	}`))
	_ = zw.Close()
	archiveBytes := buf.Bytes()
	sum := sha256.Sum256(archiveBytes)
	archiveSHA := hex.EncodeToString(sum[:])

	var mockCloudURL string
	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/plugins":
			writeJSON(w, http.StatusOK, map[string]any{
				"official": []map[string]any{
					{
						"id":           "nex-plugin-deepseek",
						"name":         "DeepSeek",
						"version":      "0.2.0",
						"description":  "DeepSeek provider preset",
						"runtime":      "declarative",
						"provides":     []string{"ai.provider"},
						"permissions":  []string{"ai:provider", "secrets"},
						"download_url": mockCloudURL + "/files/nex-plugin-deepseek.nexapp",
						"sha256":       archiveSHA,
						"official":     true,
						"author":       "Nex Official",
					},
				},
				"community":  []any{},
				"updated_at": 1797340000,
			})
		case "/files/nex-plugin-deepseek.nexapp":
			_, _ = w.Write(archiveBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()
	mockCloudURL = mockCloud.URL

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	srv, err := New(Config{
		Store:            st,
		PluginCatalogURL: mockCloud.URL + "/v1/plugins",
		HTTPClient:       mockCloud.Client(),
	})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	defer srv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Before install: catalog reports installed=false, community=[]
	catResp1, err := http.Get(ts.URL + "/api/v1/app-plugins/catalog")
	if err != nil || catResp1.StatusCode != http.StatusOK {
		t.Fatalf("GET catalog: resp=%v err=%v", catResp1, err)
	}
	var cat1 pluginCatalogResponse
	_ = json.NewDecoder(catResp1.Body).Decode(&cat1)
	catResp1.Body.Close()
	if len(cat1.Official) != 1 || cat1.Official[0].ID != "nex-plugin-deepseek" || cat1.Official[0].Installed || len(cat1.Community) != 0 {
		t.Fatalf("unexpected catalog before install: %+v", cat1)
	}

	// 2. Mismatched SHA256 is rejected with 400
	badReq, _ := json.Marshal(map[string]string{
		"url":    mockCloud.URL + "/files/nex-plugin-deepseek.nexapp",
		"sha256": "0000000000000000000000000000000000000000000000000000000000000000",
	})
	badResp, err := http.Post(ts.URL+"/api/v1/app-plugins/install-url", "application/json", bytes.NewReader(badReq))
	if err != nil || badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on sha256 mismatch, got resp=%v err=%v", badResp, err)
	}
	badResp.Body.Close()

	// 3. Valid install-url installs archive and reconciles provider plugin
	okReq, _ := json.Marshal(map[string]string{
		"url":    mockCloud.URL + "/files/nex-plugin-deepseek.nexapp",
		"sha256": archiveSHA,
	})
	okResp, err := http.Post(ts.URL+"/api/v1/app-plugins/install-url", "application/json", bytes.NewReader(okReq))
	if err != nil || okResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 from install-url, got resp=%v err=%v", okResp, err)
	}
	okResp.Body.Close()

	if prov, pErr := st.GetProvider(context.Background(), "plugin:nex-plugin-deepseek"); pErr != nil || prov == nil {
		t.Fatalf("expected materialized provider plugin:nex-plugin-deepseek, got prov=%+v err=%v", prov, pErr)
	}

	// 4. Catalog now annotates installed=true
	catResp2, err := http.Get(ts.URL + "/api/v1/app-plugins/catalog")
	if err != nil {
		t.Fatalf("GET catalog 2: %v", err)
	}
	var cat2 pluginCatalogResponse
	_ = json.NewDecoder(catResp2.Body).Decode(&cat2)
	catResp2.Body.Close()
	if len(cat2.Official) != 1 || !cat2.Official[0].Installed || cat2.Official[0].InstalledVersion != "0.2.0" {
		t.Fatalf("expected installed=true in catalog after install-url, got %+v", cat2)
	}
}

func TestAppPluginHookInstallSourceAndStartupMigration(t *testing.T) {
	t.Parallel()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	// Seed a legacy TS plugin before starting Server to verify automatic migration on startup.
	if err := st.UpsertPlugin(context.Background(), store.PluginRecord{
		Name:     "legacy-guard",
		SourceTS: `export default function (nex: any) { nex.on("tool_call", () => {}); }`,
		Enabled:  true,
	}); err != nil {
		t.Fatalf("UpsertPlugin: %v", err)
	}

	srv, err := New(Config{Store: st})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	defer srv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Migrated hook should appear in app_plugins and legacy table should be empty.
	migRec, err := st.GetAppPlugin(context.Background(), "legacy-guard")
	if err != nil || migRec == nil || migRec.SourceKind != "hook" {
		t.Fatalf("expected migrated legacy-guard hook plugin, got %+v err=%v", migRec, err)
	}
	if left, _ := st.ListPlugins(context.Background()); len(left) != 0 {
		t.Fatalf("expected legacy plugins_registry empty after startup migration, got %+v", left)
	}

	// Install new hook via HTTP
	createBody, _ := json.Marshal(map[string]any{
		"id":          "custom-hook",
		"name":        "Custom Hook",
		"description": "Blocks rm -rf",
		"source_ts":   `export default function (nex: any) { nex.on("tool_call", () => ({ block: false })); }`,
	})
	resp, err := http.Post(ts.URL+"/api/v1/app-plugins/install-hook", "application/json", bytes.NewReader(createBody))
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/v1/app-plugins/install-hook failed: resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	// GET source
	getResp, err := http.Get(ts.URL + "/api/v1/app-plugins/custom-hook/source")
	if err != nil || getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /source failed: resp=%v err=%v", getResp, err)
	}
	var srcOut struct {
		SourceTS string `json:"source_ts"`
	}
	_ = json.NewDecoder(getResp.Body).Decode(&srcOut)
	getResp.Body.Close()
	if !strings.Contains(srcOut.SourceTS, "tool_call") {
		t.Fatalf("unexpected source_ts: %q", srcOut.SourceTS)
	}

	// PUT source
	putBody, _ := json.Marshal(map[string]string{
		"source_ts": `export default function (nex: any) { nex.on("turn_end", () => {}); }`,
	})
	putReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/app-plugins/custom-hook/source", bytes.NewReader(putBody))
	putReq.Header.Set("Content-Type", "application/json")
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil || putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /source failed: resp=%v err=%v", putResp, err)
	}
	putResp.Body.Close()

	getResp2, err := http.Get(ts.URL + "/api/v1/app-plugins/custom-hook/source")
	if err != nil || getResp2.StatusCode != http.StatusOK {
		t.Fatalf("GET /source after PUT failed: resp=%v err=%v", getResp2, err)
	}
	var srcOut2 struct {
		SourceTS string `json:"source_ts"`
	}
	_ = json.NewDecoder(getResp2.Body).Decode(&srcOut2)
	getResp2.Body.Close()
	if !strings.Contains(srcOut2.SourceTS, "turn_end") {
		t.Fatalf("expected updated source_ts with turn_end, got %q", srcOut2.SourceTS)
	}
}

func TestAppPluginCatalogMultiSourceAndConditionalCache(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	src1Hits := 0
	src1Version := "1.0.0"
	src1ETag := `"v1"`
	src1Fail := false

	src1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		src1Hits++
		fail := src1Fail
		etag := src1ETag
		ver := src1Version
		mu.Unlock()

		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if etag != "" && r.Header.Get("If-None-Match") == etag {
			w.Header().Set("ETag", etag)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if etag != "" {
			w.Header().Set("ETag", etag)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"official": []map[string]any{
				{
					"id":           "plugin-alpha",
					"name":         "Alpha",
					"version":      ver,
					"description":  "Alpha from primary",
					"runtime":      "declarative",
					"download_url": "https://example.com/alpha.nexapp",
					"official":     true,
				},
				{
					"id":           "plugin-shared",
					"name":         "Shared",
					"version":      "1.0.0",
					"description":  "Shared v1",
					"runtime":      "declarative",
					"download_url": "https://example.com/shared-v1.nexapp",
					"official":     true,
				},
			},
			"community":  []any{},
			"updated_at": 1797340001,
		})
	}))
	defer src1.Close()

	src2Hits := 0
	src2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		src2Hits++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		// No ETag: tests SHA-256 body-diff caching.
		_ = json.NewEncoder(w).Encode(map[string]any{
			"official": []map[string]any{
				{
					"id":           "plugin-shared",
					"name":         "Shared Newer",
					"version":      "1.2.0",
					"description":  "Newer shared plugin from mirror",
					"runtime":      "declarative",
					"download_url": "https://mirror.example.com/shared-v1.2.nexapp",
					"official":     true,
				},
			},
			"community": []map[string]any{
				{
					"id":           "plugin-beta",
					"name":         "Beta",
					"version":      "0.3.0",
					"description":  "Beta community plugin",
					"runtime":      "js",
					"download_url": "https://mirror.example.com/beta.nexapp",
					"official":     false,
				},
			},
			"updated_at": 1797340002,
		})
	}))
	defer src2.Close()

	dataDir := t.TempDir()
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	srv, err := New(Config{
		Store:            st,
		PluginCatalogURL: src1.URL + "/v1/plugins",
		HTTPClient:       src1.Client(),
	})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	defer srv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Cold fetch populates cache from src1.
	r1, err := http.Get(ts.URL + "/api/v1/app-plugins/catalog")
	if err != nil || r1.StatusCode != http.StatusOK {
		t.Fatalf("GET catalog 1: resp=%v err=%v", r1, err)
	}
	var cat1 pluginCatalogResponse
	_ = json.NewDecoder(r1.Body).Decode(&cat1)
	r1.Body.Close()
	if len(cat1.Official) != 2 || !cat1.HasUpdates || len(cat1.Sources) != 1 || !cat1.Sources[0].Cached {
		t.Fatalf("unexpected cold catalog: %+v", cat1)
	}

	// 2. Subsequent normal GET serves from cache without hitting upstream again.
	r2, err := http.Get(ts.URL + "/api/v1/app-plugins/catalog")
	if err != nil || r2.StatusCode != http.StatusOK {
		t.Fatalf("GET catalog 2: resp=%v err=%v", r2, err)
	}
	var cat2 pluginCatalogResponse
	_ = json.NewDecoder(r2.Body).Decode(&cat2)
	r2.Body.Close()
	mu.Lock()
	hitsAfterCache := src1Hits
	mu.Unlock()
	if hitsAfterCache != 1 || !cat2.FromCache || cat2.HasUpdates {
		t.Fatalf("expected cache hit with 1 upstream request, got hits=%d from_cache=%v has_updates=%v", hitsAfterCache, cat2.FromCache, cat2.HasUpdates)
	}

	// 3. Add a second custom source via POST /catalog/sources.
	addBody, _ := json.Marshal(map[string]any{
		"name": "Mirror Registry",
		"url":  src2.URL + "/v1/plugins",
	})
	addResp, err := http.Post(ts.URL+"/api/v1/app-plugins/catalog/sources", "application/json", bytes.NewReader(addBody))
	if err != nil || addResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST catalog source: resp=%v err=%v", addResp, err)
	}
	var addOut struct {
		Source  pluginCatalogSourceStatus   `json:"source"`
		Sources []pluginCatalogSourceStatus `json:"sources"`
	}
	_ = json.NewDecoder(addResp.Body).Decode(&addOut)
	addResp.Body.Close()
	if addOut.Source.ID == "" || len(addOut.Sources) != 2 || !addOut.Source.Cached {
		t.Fatalf("unexpected add source response: %+v", addOut)
	}

	// Duplicate URL is rejected with 409.
	dupResp, err := http.Post(ts.URL+"/api/v1/app-plugins/catalog/sources", "application/json", bytes.NewReader(addBody))
	if err != nil || dupResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate source url, got resp=%v err=%v", dupResp, err)
	}
	dupResp.Body.Close()

	// 4. Merged catalog contains both sources and keeps newer version (1.2.0) of plugin-shared.
	r3, err := http.Get(ts.URL + "/api/v1/app-plugins/catalog")
	if err != nil || r3.StatusCode != http.StatusOK {
		t.Fatalf("GET merged catalog: resp=%v err=%v", r3, err)
	}
	var cat3 pluginCatalogResponse
	_ = json.NewDecoder(r3.Body).Decode(&cat3)
	r3.Body.Close()
	if len(cat3.Official) != 2 || len(cat3.Community) != 1 || cat3.Community[0].ID != "plugin-beta" {
		t.Fatalf("unexpected merged catalog: official=%+v community=%+v", cat3.Official, cat3.Community)
	}
	for _, it := range cat3.Official {
		if it.ID == "plugin-shared" && it.Version != "1.2.0" {
			t.Fatalf("expected plugin-shared to resolve to newer v1.2.0, got %s", it.Version)
		}
	}

	// 5. Refresh when unchanged: src1 returns 304 (ETag), src2 returns same body (SHA-256 match) -> has_updates=false!
	r4, err := http.Get(ts.URL + "/api/v1/app-plugins/catalog?refresh=1")
	if err != nil || r4.StatusCode != http.StatusOK {
		t.Fatalf("GET catalog refresh unchanged: resp=%v err=%v", r4, err)
	}
	var cat4 pluginCatalogResponse
	_ = json.NewDecoder(r4.Body).Decode(&cat4)
	r4.Body.Close()
	if cat4.HasUpdates {
		t.Fatalf("expected has_updates=false when upstream unchanged, got %+v", cat4)
	}

	// 6. Upstream publishes new version on src1 -> refresh detects change and updates cache!
	mu.Lock()
	src1Version = "1.1.0"
	src1ETag = `"v2"`
	mu.Unlock()

	r5, err := http.Get(ts.URL + "/api/v1/app-plugins/catalog?refresh=1")
	if err != nil || r5.StatusCode != http.StatusOK {
		t.Fatalf("GET catalog refresh updated: resp=%v err=%v", r5, err)
	}
	var cat5 pluginCatalogResponse
	_ = json.NewDecoder(r5.Body).Decode(&cat5)
	r5.Body.Close()
	if !cat5.HasUpdates {
		t.Fatalf("expected has_updates=true when upstream published new version")
	}
	foundAlpha11 := false
	for _, it := range cat5.Official {
		if it.ID == "plugin-alpha" && it.Version == "1.1.0" {
			foundAlpha11 = true
		}
	}
	if !foundAlpha11 {
		t.Fatalf("expected plugin-alpha updated to v1.1.0, got %+v", cat5.Official)
	}

	// 7. When src1 fails on refresh, cached items are still preserved!
	mu.Lock()
	src1Fail = true
	mu.Unlock()
	r6, err := http.Get(ts.URL + "/api/v1/app-plugins/catalog?refresh=1")
	if err != nil || r6.StatusCode != http.StatusOK {
		t.Fatalf("GET catalog refresh on failure: resp=%v err=%v", r6, err)
	}
	var cat6 pluginCatalogResponse
	_ = json.NewDecoder(r6.Body).Decode(&cat6)
	r6.Body.Close()
	if len(cat6.Official) != 2 || cat6.Error == "" {
		t.Fatalf("expected cached official items preserved alongside error, got official=%d err=%q", len(cat6.Official), cat6.Error)
	}

	// 8. Disk cache & sources survive Server restart without re-fetching upstream.
	mu.Lock()
	hitsBeforeRestart1 := src1Hits
	hitsBeforeRestart2 := src2Hits
	mu.Unlock()

	srv2, err := New(Config{
		Store:            st,
		PluginCatalogURL: src1.URL + "/v1/plugins",
		HTTPClient:       src1.Client(),
	})
	if err != nil {
		t.Fatalf("new server 2: %v", err)
	}
	defer srv2.Close()
	ts2 := httptest.NewServer(srv2.Handler())
	defer ts2.Close()

	r7, err := http.Get(ts2.URL + "/api/v1/app-plugins/catalog")
	if err != nil || r7.StatusCode != http.StatusOK {
		t.Fatalf("GET catalog after restart: resp=%v err=%v", r7, err)
	}
	var cat7 pluginCatalogResponse
	_ = json.NewDecoder(r7.Body).Decode(&cat7)
	r7.Body.Close()
	mu.Lock()
	hitsAfterRestart1 := src1Hits
	hitsAfterRestart2 := src2Hits
	mu.Unlock()
	if hitsAfterRestart1 != hitsBeforeRestart1 || hitsAfterRestart2 != hitsBeforeRestart2 {
		t.Fatalf("expected restart to serve persisted disk cache with zero upstream hits")
	}
	if len(cat7.Official) != 2 || len(cat7.Community) != 1 || len(cat7.Sources) != 2 {
		t.Fatalf("expected persisted sources and cached items after restart, got %+v", cat7)
	}

	// 9. Disabling and deleting custom source works; deleting builtin source returns 400.
	disableBody, _ := json.Marshal(map[string]any{"enabled": false})
	putReq, _ := http.NewRequest(http.MethodPut, ts2.URL+"/api/v1/app-plugins/catalog/sources/"+addOut.Source.ID, bytes.NewReader(disableBody))
	putReq.Header.Set("Content-Type", "application/json")
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil || putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT disable source: resp=%v err=%v", putResp, err)
	}
	putResp.Body.Close()

	r8, _ := http.Get(ts2.URL + "/api/v1/app-plugins/catalog")
	var cat8 pluginCatalogResponse
	_ = json.NewDecoder(r8.Body).Decode(&cat8)
	r8.Body.Close()
	if len(cat8.Community) != 0 {
		t.Fatalf("expected disabled source items excluded, got community=%+v", cat8.Community)
	}

	delBuiltinReq, _ := http.NewRequest(http.MethodDelete, ts2.URL+"/api/v1/app-plugins/catalog/sources/official", nil)
	delBuiltinResp, err := http.DefaultClient.Do(delBuiltinReq)
	if err != nil || delBuiltinResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 when deleting builtin source, got resp=%v err=%v", delBuiltinResp, err)
	}
	delBuiltinResp.Body.Close()

	delCustomReq, _ := http.NewRequest(http.MethodDelete, ts2.URL+"/api/v1/app-plugins/catalog/sources/"+addOut.Source.ID, nil)
	delCustomResp, err := http.DefaultClient.Do(delCustomReq)
	if err != nil || delCustomResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE custom source failed: resp=%v err=%v", delCustomResp, err)
	}
	delCustomResp.Body.Close()
}

func TestAppPluginCatalogLocalNexPluginsSource(t *testing.T) {
	t.Parallel()

	// Build a local nex-plugins repo layout: <repo>/dist/catalog.json + <repo>/dist/*.nexapp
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
			"id": "nex-plugin-local-demo",
			"name": "Local Demo",
			"version": %q,
			"description": "Built locally from nex-plugins",
			"runtime": "declarative",
			"targets": ["server", "ui"],
			"provides": ["ai.provider"],
			"permissions": ["ai:provider", "secrets"],
			"provider": {
				"driver": "openai_chat",
				"base_url": "https://api.example.com/v1",
				"auth_mode": "api_key",
				"models": [{"id": "demo-chat", "display_name": "Demo Chat"}]
			}
		}`, version)))
		_ = zw.Close()
		b := buf.Bytes()
		sum := sha256.Sum256(b)
		return b, hex.EncodeToString(sum[:])
	}

	archiveV1, shaV1 := makeArchive("0.1.0")
	archivePath := filepath.Join(distDir, "nex-plugin-local-demo.nexapp")
	if err := os.WriteFile(archivePath, archiveV1, 0o600); err != nil {
		t.Fatalf("write nexapp: %v", err)
	}

	writeCatalog := func(version, sha string) {
		payload := map[string]any{
			"version":      1,
			"generated_at": time.Now().Unix(),
			"plugins": []map[string]any{
				{
					"id":          "nex-plugin-local-demo",
					"name":        "Local Demo",
					"version":     version,
					"description": "Built locally from nex-plugins",
					"runtime":     "declarative",
					"targets":     []string{"server", "ui"},
					"provides":    []string{"ai.provider"},
					"permissions": []string{"ai:provider", "secrets"},
					"filename":    "nex-plugin-local-demo.nexapp",
					"sha256":      sha,
					"official":    true,
					"author":      "Nex Official",
				},
			},
		}
		raw, _ := json.MarshalIndent(payload, "", "  ")
		if err := os.WriteFile(filepath.Join(distDir, "catalog.json"), raw, 0o600); err != nil {
			t.Fatalf("write catalog.json: %v", err)
		}
	}
	writeCatalog("0.1.0", shaV1)

	// Also prepare an unpacked raw plugins directory (no catalog.json) for auto-scan test.
	rawPluginsDir := t.TempDir()
	rawPluginSub := filepath.Join(rawPluginsDir, "my-raw-plugin")
	if err := os.MkdirAll(rawPluginSub, 0o755); err != nil {
		t.Fatalf("mkdir raw plugin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(rawPluginSub, "manifest.json"), []byte(`{
		"id": "my-raw-plugin",
		"name": "Raw Dir Plugin",
		"version": "0.2.0",
		"description": "Scanned directly from folder",
		"runtime": "declarative",
		"provides": ["agent.tool"]
	}`), 0o600); err != nil {
		t.Fatalf("write raw manifest: %v", err)
	}

	// Unrelated secret file outside any configured local source (must be blocked by install-url).
	outsideFile := filepath.Join(t.TempDir(), "outside.nexapp")
	_ = os.WriteFile(outsideFile, archiveV1, 0o600)

	// Remote mock source returning empty list so only local sources provide items.
	remoteEmpty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"official":[],"community":[],"updated_at":1}`))
	}))
	defer remoteEmpty.Close()

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	srv, err := New(Config{
		Store:            st,
		PluginCatalogURL: remoteEmpty.URL + "/v1/plugins",
		HTTPClient:       remoteEmpty.Client(),
	})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	defer srv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Add local nex-plugins repo root by bare filesystem path.
	addBody, _ := json.Marshal(map[string]any{
		"name": "Local nex-plugins",
		"url":  repoRoot,
	})
	addResp, err := http.Post(ts.URL+"/api/v1/app-plugins/catalog/sources", "application/json", bytes.NewReader(addBody))
	if err != nil || addResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST local repo source: resp=%v err=%v", addResp, err)
	}
	addResp.Body.Close()

	// 2. Add raw directory source (auto-scans manifest.json without catalog.json).
	addRawBody, _ := json.Marshal(map[string]any{
		"url": rawPluginsDir,
	})
	addRawResp, err := http.Post(ts.URL+"/api/v1/app-plugins/catalog/sources", "application/json", bytes.NewReader(addRawBody))
	if err != nil || addRawResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST raw dir source: resp=%v err=%v", addRawResp, err)
	}
	addRawResp.Body.Close()

	// 3. Catalog resolves filename -> file://.../dist/nex-plugin-local-demo.nexapp and scans my-raw-plugin.
	catResp, err := http.Get(ts.URL + "/api/v1/app-plugins/catalog")
	if err != nil || catResp.StatusCode != http.StatusOK {
		t.Fatalf("GET catalog: resp=%v err=%v", catResp, err)
	}
	var cat pluginCatalogResponse
	_ = json.NewDecoder(catResp.Body).Decode(&cat)
	catResp.Body.Close()

	if len(cat.Official) != 1 || cat.Official[0].ID != "nex-plugin-local-demo" || !strings.HasPrefix(cat.Official[0].DownloadURL, "file://") {
		t.Fatalf("expected resolved local official plugin with file:// download_url, got %+v", cat.Official)
	}
	if len(cat.Community) != 1 || cat.Community[0].ID != "my-raw-plugin" || !strings.HasPrefix(cat.Community[0].DownloadURL, "file://") {
		t.Fatalf("expected auto-scanned raw dir plugin in community, got %+v", cat.Community)
	}

	// 4. Installing a file:// path OUTSIDE configured local sources is rejected with 403.
	outsideReq, _ := json.Marshal(map[string]string{
		"url": fileURLForLocalPath(outsideFile),
	})
	outsideResp, err := http.Post(ts.URL+"/api/v1/app-plugins/install-url", "application/json", bytes.NewReader(outsideReq))
	if err != nil || outsideResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for outside file:// path, got resp=%v err=%v", outsideResp, err)
	}
	outsideResp.Body.Close()

	// 5. Installing local .nexapp from dist/ via install-url succeeds and materializes provider!
	instBody, _ := json.Marshal(map[string]string{
		"url":    cat.Official[0].DownloadURL,
		"sha256": cat.Official[0].SHA256,
	})
	instResp, err := http.Post(ts.URL+"/api/v1/app-plugins/install-url", "application/json", bytes.NewReader(instBody))
	if err != nil || instResp.StatusCode != http.StatusCreated {
		t.Fatalf("install local nexapp failed: resp=%v err=%v", instResp, err)
	}
	instResp.Body.Close()
	if prov, pErr := st.GetProvider(context.Background(), "plugin:nex-plugin-local-demo"); pErr != nil || prov == nil {
		t.Fatalf("expected provider plugin:nex-plugin-local-demo materialized, got prov=%+v err=%v", prov, pErr)
	}

	// 6. Installing auto-scanned local directory plugin via install-url succeeds!
	instDirBody, _ := json.Marshal(map[string]string{
		"url": cat.Community[0].DownloadURL,
	})
	instDirResp, err := http.Post(ts.URL+"/api/v1/app-plugins/install-url", "application/json", bytes.NewReader(instDirBody))
	if err != nil || instDirResp.StatusCode != http.StatusCreated {
		t.Fatalf("install local dir plugin failed: resp=%v err=%v", instDirResp, err)
	}
	instDirResp.Body.Close()

	// 7. Refresh unchanged -> has_updates=false; rebuild dist/ with v0.2.0 -> refresh returns has_updates=true!
	ref1, _ := http.Get(ts.URL + "/api/v1/app-plugins/catalog?refresh=1")
	var catRef1 pluginCatalogResponse
	_ = json.NewDecoder(ref1.Body).Decode(&catRef1)
	ref1.Body.Close()
	if catRef1.HasUpdates {
		t.Fatalf("expected has_updates=false when local dist unchanged")
	}

	archiveV2, shaV2 := makeArchive("0.2.0")
	_ = os.WriteFile(archivePath, archiveV2, 0o600)
	writeCatalog("0.2.0", shaV2)

	ref2, _ := http.Get(ts.URL + "/api/v1/app-plugins/catalog?refresh=1")
	var catRef2 pluginCatalogResponse
	_ = json.NewDecoder(ref2.Body).Decode(&catRef2)
	ref2.Body.Close()
	if !catRef2.HasUpdates || len(catRef2.Official) != 1 || catRef2.Official[0].Version != "0.2.0" || !catRef2.Official[0].UpdateAvailable {
		t.Fatalf("expected rebuilt v0.2.0 detected with update_available=true, got %+v", catRef2)
	}
}

func TestInjectPluginHTMLBootThemeDarkPreventsWhiteFlash(t *testing.T) {
	t.Parallel()
	in := []byte(`<!doctype html><html lang="zh-CN"><head><title>Notes</title></head><body><div id="app"></div></body></html>`)
	out := string(injectPluginHTMLBootTheme(in, "dark"))
	if !strings.Contains(out, `<html lang="zh-CN" class="theme-dark dark" data-theme="dark">`) {
		t.Fatalf("expected dark classes on <html>, got: %s", out)
	}
	if !strings.Contains(out, `<body class="theme-dark dark" data-theme="dark">`) {
		t.Fatalf("expected dark classes on <body>, got: %s", out)
	}
	if !strings.Contains(out, `<meta name="color-scheme" content="dark">`) || !strings.Contains(out, `#17181c`) {
		t.Fatalf("expected dark color-scheme and background boot style, got: %s", out)
	}

	// Existing class attribute on body should be preserved and merged.
	inWithClass := []byte(`<html><head></head><body class="kanban-body"></body></html>`)
	outWithClass := string(injectPluginHTMLBootTheme(inWithClass, "dark"))
	if !strings.Contains(outWithClass, `class="kanban-body theme-dark dark"`) {
		t.Fatalf("expected merged dark classes on <body>, got: %s", outWithClass)
	}
}

func TestInjectPluginHTMLBootThemeTokensSkinAndSDK(t *testing.T) {
	t.Parallel()
	in := []byte(`<!doctype html><html><head><title>Notes</title></head><body><div id="app"></div></body></html>`)
	out := string(injectPluginHTMLBootThemeWithOptions(in, pluginHTMLBootThemeOptions{
		Theme: "dark",
		Skin:  "midnight",
		Tokens: map[string]string{
			"background": "#101114",
			"foreground": "rgb(240, 242, 248)",
			"card":       "rgba(30, 32, 40, 0.9)",
			"sidebar":    "#0c0d10",
			"border":     "rgba(255, 255, 255, 0.12)",
			"accent":     "#ff7a45",
			"accentSoft": "rgba(255, 122, 69, 0.18)",
		},
	}))
	for _, want := range []string{
		`--color-background:#101114;`,
		`--color-foreground:rgb(240, 242, 248);`,
		`--color-card:rgba(30, 32, 40, 0.9);`,
		`--color-sidebar:#0c0d10;`,
		`--color-border:rgba(255, 255, 255, 0.12);`,
		`--color-accent:#ff7a45;`,
		`--color-accent-soft:rgba(255, 122, 69, 0.18);`,
		`"skin":"midnight"`,
		`id="nex-host-theme-sdk"`,
		`window.NexPlugin`,
		`nex-theme-change`,
		`nex.theme.change`,
		`onThemeChange`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected injected html to contain %q, got: %s", want, out)
		}
	}

	// Malicious / invalid values must be rejected and fall back to the light defaults.
	bad := string(injectPluginHTMLBootThemeWithOptions(in, pluginHTMLBootThemeOptions{
		Theme: "light",
		Skin:  `x" onload="alert(1)`,
		Tokens: map[string]string{
			"background": `red;}</style><script>alert(1)</script>`,
			"accent":     `url(javascript:alert(1))`,
			"border":     `#abc`,
		},
	}))
	if strings.Contains(bad, "alert(1)") || strings.Contains(bad, "onload=") || strings.Contains(bad, "url(javascript") {
		t.Fatalf("unsafe theme values leaked into injected html: %s", bad)
	}
	if !strings.Contains(bad, `"skin":"default"`) {
		t.Fatalf("expected invalid skin to fall back to default, got: %s", bad)
	}
	if !strings.Contains(bad, `--color-background:#ffffff;`) || !strings.Contains(bad, `--color-border:#abc;`) {
		t.Fatalf("expected rejected tokens to fall back to defaults while valid tokens apply, got: %s", bad)
	}

	// Unknown token keys are ignored.
	unknown := string(injectPluginHTMLBootThemeWithOptions(in, pluginHTMLBootThemeOptions{
		Theme:  "light",
		Tokens: map[string]string{"--color-background": "#123456", "background": "#654321"},
	}))
	if strings.Contains(unknown, "#123456") {
		t.Fatalf("unknown token key leaked into injected html: %s", unknown)
	}
	if !strings.Contains(unknown, `--color-background:#654321;`) {
		t.Fatalf("valid fixed token override missing: %s", unknown)
	}
}

func TestPluginThemeSDKLiveUpdates(t *testing.T) {
	t.Parallel()
	html := string(injectPluginHTMLBootTheme([]byte(`<html><head></head><body></body></html>`), "light"))
	_, script, found := strings.Cut(html, `<script id="nex-host-theme-sdk">`)
	if !found {
		t.Fatal("missing theme SDK")
	}
	script, _, _ = strings.Cut(script, `</script>`)
	vm := goja.New()
	_, err := vm.RunString(`
		function element() { return { dataset:{}, classList:{toggle(){}}, style:{setProperty(k,v){this[k]=v}} }; }
		var root=element(), document={documentElement:root,addEventListener(k,fn){this[k]=fn}};
		var window={parent:{}, addEventListener(k,fn){this[k]=fn}, dispatchEvent(){}};
	` + script + `
		var changes=0, api=window.NexPlugin.theme, off=api.onChange(()=>changes++);
		var msg={type:'nex.theme.change',theme:'dark',skin:'custom-demo',tokens:{background:'#123456',accent:'red;display:none'}};
		window.message({source:{},data:msg});
		if(changes || api.get().theme!=='light') throw Error('accepted unrelated message');
		window.message({source:window.parent,data:msg});
		document.body=element(); document.DOMContentLoaded();
		window.message({source:window.parent,data:msg});
		if(changes!==1 || root.style['--color-background']!=='#123456' || root.style['--color-accent']!=='#2563eb' ||
			document.body.dataset.nexTheme!=='custom-demo' || document.body.dataset.theme!=='dark') throw Error('incorrect sync');
		off(); msg.tokens.accent='#123abc'; window.message({source:window.parent,data:msg});
		if(changes!==1 || api.tokens().accent!=='#123abc') throw Error('incorrect unsubscribe or accent update');
	`)
	if err != nil {
		t.Fatal(err)
	}
}

func TestLegacyPluginThemeAliases(t *testing.T) {
	for id, want := range map[string]string{
		"nex-plugin-notes":   "--sidebar-bg:var(--color-sidebar)",
		"nex-plugin-kanban":  "--card-bg:var(--color-card)",
		"nex-plugin-im-host": "--panel:var(--color-card)",
	} {
		out := string(injectPluginHTMLBootThemeWithOptions([]byte(`<html><head></head></html>`), pluginHTMLBootThemeOptions{PluginID: id}))
		if !strings.Contains(out, want) || !strings.Contains(out, "--bg:var(--color-background)") {
			t.Errorf("missing legacy aliases for %s", id)
		}
	}
	if legacyPluginThemeCSS("other-plugin") != "" {
		t.Fatal("private aliases leaked to third-party plugin")
	}
}

func TestAppPluginHTMLAssetInjectsFixedThemeTokens(t *testing.T) {
	t.Parallel()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	pluginDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(pluginDir, "ui"), 0o700)
	_ = os.WriteFile(filepath.Join(pluginDir, "manifest.json"), []byte(`{
		"id": "nex-plugin-themed",
		"name": "Themed",
		"ui": { "entry": "ui/index.html", "slots": ["rail"] }
	}`), 0o600)
	_ = os.WriteFile(filepath.Join(pluginDir, "ui", "index.html"), []byte(`<!doctype html><html><head><title>Themed</title></head><body></body></html>`), 0o600)

	srv, err := New(Config{Store: st})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	defer srv.Close()
	if _, err := srv.appPluginHost.InstallFromDir(context.Background(), pluginDir); err != nil {
		t.Fatalf("install plugin: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	assetURL := ts.URL + "/api/v1/app-plugins/nex-plugin-themed/assets/ui/index.html" +
		"?theme=dark&skin=ocean&t_background=%23101318&t_accent=%23ff8800&t_border=" +
		url.QueryEscape("red; } body{display:none}")
	resp, err := http.Get(assetURL)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("fetch themed html: resp=%v err=%v", resp, err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	body := string(bodyBytes)
	for _, want := range []string{
		`--color-background:#101318;`,
		`--color-accent:#ff8800;`,
		`--color-border:rgba(255, 255, 255, 0.095);`,
		`"skin":"ocean"`,
		`"theme":"dark"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected asset html to contain %q, got: %s", want, body)
		}
	}
	if strings.Contains(body, "display:none") {
		t.Fatalf("unsafe query token leaked into served plugin html: %s", body)
	}

	// Without theme query param the raw asset is still served unchanged.
	rawResp, err := http.Get(ts.URL + "/api/v1/app-plugins/nex-plugin-themed/assets/ui/index.html")
	if err != nil || rawResp.StatusCode != http.StatusOK {
		t.Fatalf("fetch raw html: resp=%v err=%v", rawResp, err)
	}
	rawBytes, _ := io.ReadAll(rawResp.Body)
	rawResp.Body.Close()
	if strings.Contains(string(rawBytes), "nex-host-boot-theme") {
		t.Fatalf("expected raw asset without theme param to stay uninjected: %s", string(rawBytes))
	}
}
