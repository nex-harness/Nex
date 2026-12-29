//go:build !ios && !android

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

type fakeDebugPage struct {
	mu           sync.Mutex
	url          string
	devtoolsOpen bool
	reloads      []bool
	evalCalls    []string
	evalFn       func(ctx context.Context, code string) (any, error)
}

func (f *fakeDebugPage) EvalContext(ctx context.Context, code string) (any, error) {
	f.mu.Lock()
	f.evalCalls = append(f.evalCalls, code)
	fn := f.evalFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, code)
	}
	return map[string]any{"echo": code}, nil
}

func (f *fakeDebugPage) URL() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.url
}

func (f *fakeDebugPage) Reload(ignoreCache bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reloads = append(f.reloads, ignoreCache)
}

func (f *fakeDebugPage) OpenDevTools() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.devtoolsOpen = true
}

func (f *fakeDebugPage) CloseDevTools() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.devtoolsOpen = false
}

func (f *fakeDebugPage) ToggleDevTools() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.devtoolsOpen = !f.devtoolsOpen
}

func (f *fakeDebugPage) IsDevToolsOpened() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.devtoolsOpen
}

func (f *fakeDebugPage) lastEval() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.evalCalls) == 0 {
		return ""
	}
	return f.evalCalls[len(f.evalCalls)-1]
}

func TestValidateLoopbackAddr(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"", "127.0.0.1:0"},
		{"   ", "127.0.0.1:0"},
		{"127.0.0.1:0", "127.0.0.1:0"},
		{"127.0.0.1:19876", "127.0.0.1:19876"},
		{"localhost:19876", "localhost:19876"},
		{"[::1]:0", "[::1]:0"},
	}
	for _, tc := range valid {
		got, err := validateLoopbackAddr(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("validateLoopbackAddr(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}

	invalid := []string{
		"0.0.0.0:19876",
		"192.168.1.10:19876",
		":19876",
		"example.com:19876",
		"not-a-host-port",
	}
	for _, in := range invalid {
		if got, err := validateLoopbackAddr(in); err == nil {
			t.Fatalf("validateLoopbackAddr(%q) succeeded with %q, expected error", in, got)
		}
	}
}

func TestHostLogRingBoundedAndSince(t *testing.T) {
	r := newHostLogRing(3)
	r.Append("info", "one")
	r.Append("warn", "two")
	r.Append("error", "three")
	r.Append("info", "four")

	if r.Count() != 3 {
		t.Fatalf("expected ring count 3, got %d", r.Count())
	}
	all := r.ListSince(0, 10)
	if len(all) != 3 || all[0].Message != "two" || all[2].Message != "four" {
		t.Fatalf("unexpected ring contents: %+v", all)
	}
	since := r.ListSince(all[0].Seq, 10)
	if len(since) != 2 || since[0].Message != "three" || since[1].Message != "four" {
		t.Fatalf("unexpected ListSince contents: %+v", since)
	}
	limited := r.ListSince(0, 1)
	if len(limited) != 1 || limited[0].Message != "four" {
		t.Fatalf("unexpected limited contents: %+v", limited)
	}
}

func TestHostServiceDebugModePersistence(t *testing.T) {
	cfgDir := t.TempDir()
	secrets := &fileSecretStore{path: filepath.Join(cfgDir, "secrets.json")}

	svc := NewHostService(HostServiceOptions{
		ConfigDir: cfgDir,
		Secrets:   secrets,
	})
	defer svc.closeHost()

	if svc.debugModeEnabled() {
		t.Fatalf("expected debug mode to default to false")
	}
	if err := svc.setDebugMode(true); err != nil {
		t.Fatalf("setDebugMode(true): %v", err)
	}

	reopened := NewHostService(HostServiceOptions{
		ConfigDir: cfgDir,
		Secrets:   secrets,
	})
	defer reopened.closeHost()
	if !reopened.debugModeEnabled() {
		t.Fatalf("expected debug_mode=true to persist across restarts")
	}

	if err := reopened.setDebugMode(false); err != nil {
		t.Fatalf("setDebugMode(false): %v", err)
	}
	reopened2 := NewHostService(HostServiceOptions{
		ConfigDir: cfgDir,
		Secrets:   secrets,
	})
	defer reopened2.closeHost()
	if reopened2.debugModeEnabled() {
		t.Fatalf("expected debug_mode=false to persist across restarts")
	}
}

func TestDesktopDebugBridgeEndpointsAndSecurity(t *testing.T) {
	dataDir := t.TempDir()
	secrets := &fileSecretStore{path: filepath.Join(dataDir, "secrets.json")}
	hostSvc := NewHostService(HostServiceOptions{
		ConfigDir: dataDir,
		Secrets:   secrets,
	})
	defer hostSvc.closeHost()
	if _, err := hostSvc.SetServerURL("https://nex.example.com"); err != nil {
		t.Fatal(err)
	}

	page := &fakeDebugPage{
		url: "http://127.0.0.1:45678/",
		evalFn: func(_ context.Context, code string) (any, error) {
			switch {
			case strings.Contains(code, "getLogs("):
				return []map[string]any{
					{
						"seq":       1,
						"ts":        1700000000000,
						"source":    "iframe",
						"level":     "error",
						"message":   "boom",
						"frame_url": "https://nex.example.com/app-plugins/demo/ui/index.html",
					},
				}, nil
			case strings.Contains(code, "invokeFrame("):
				return map[string]any{"routed": true, "code": code}, nil
			case strings.Contains(code, "snapshot("):
				return map[string]any{"url": "http://127.0.0.1:45678/", "elements": []any{}}, nil
			case strings.Contains(code, "click("):
				return map[string]any{"clicked": true}, nil
			case strings.Contains(code, "fill("):
				return map[string]any{"filled": true}, nil
			default:
				return map[string]any{"evaluated": code}, nil
			}
		},
	}

	bridge := NewDesktopDebugBridge(dataDir, hostSvc, func() debugPageDriver {
		return page
	})

	info, err := bridge.Start("127.0.0.1:0")
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer bridge.Stop()

	if !bridge.IsRunning() {
		t.Fatalf("expected bridge.IsRunning() == true")
	}
	if info.Token == "" || !strings.HasPrefix(info.URL, "http://127.0.0.1:") {
		t.Fatalf("unexpected DebugBridgeInfo: %+v", info)
	}

	// Verify debug.json file and permissions.
	st, err := os.Stat(info.InfoFile)
	if err != nil {
		t.Fatalf("expected debug.json to exist: %v", err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("expected debug.json mode 0600, got %o", st.Mode().Perm())
	}
	rawInfo, err := os.ReadFile(info.InfoFile)
	if err != nil {
		t.Fatal(err)
	}
	var diskInfo DebugBridgeInfo
	if err := json.Unmarshal(rawInfo, &diskInfo); err != nil {
		t.Fatalf("unmarshal debug.json: %v", err)
	}
	if diskInfo.Token != info.Token || diskInfo.URL != info.URL {
		t.Fatalf("debug.json mismatch: disk=%+v mem=%+v", diskInfo, info)
	}

	// Verify preload script embeds the generated nonce and iframe plumbing.
	preload := bridge.PreloadScript()
	if !strings.Contains(preload, "window.__nexDebug") || !strings.Contains(preload, "nex.debug.cmd") {
		t.Fatalf("preload script missing expected debug hooks")
	}

	doReq := func(method, path string, body any, headers map[string]string) (*http.Response, map[string]any) {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			r = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, info.URL+path, r)
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", method, path, err)
		}
		defer resp.Body.Close()
		var parsed map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&parsed)
		return resp, parsed
	}
	authHdr := map[string]string{"Authorization": "Bearer " + info.Token}

	// 1. Security checks: missing token (401), bad token (401), cross-origin (403).
	if resp, _ := doReq(http.MethodGet, "/debug/info", nil, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing auth: expected 401, got %d", resp.StatusCode)
	}
	if resp, _ := doReq(http.MethodGet, "/debug/info", nil, map[string]string{"Authorization": "Bearer wrong"}); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong auth: expected 401, got %d", resp.StatusCode)
	}
	if resp, _ := doReq(http.MethodGet, "/debug/info", nil, map[string]string{
		"Authorization": "Bearer " + info.Token,
		"Origin":        "https://evil.example",
	}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("Origin header: expected 403, got %d", resp.StatusCode)
	}

	// 2. GET /debug/info
	resp, data := doReq(http.MethodGet, "/debug/info", nil, authHdr)
	if resp.StatusCode != http.StatusOK || data["ok"] != true {
		t.Fatalf("GET /debug/info failed: status=%d data=%+v", resp.StatusCode, data)
	}
	if data["server_url"] != "https://nex.example.com" || data["page_url"] != "http://127.0.0.1:45678/" {
		t.Fatalf("unexpected /debug/info payload: %+v", data)
	}

	// 3. GET /debug/logs merges Go host logs + web logs
	log.Printf("host-log-sentinel-123")
	resp, data = doReq(http.MethodGet, "/debug/logs?since=0&source=all", nil, authHdr)
	if resp.StatusCode != http.StatusOK || data["ok"] != true {
		t.Fatalf("GET /debug/logs failed: status=%d data=%+v", resp.StatusCode, data)
	}
	hostLogs, _ := data["host_logs"].([]any)
	foundSentinel := false
	for _, item := range hostLogs {
		if m, ok := item.(map[string]any); ok && strings.Contains(m["message"].(string), "host-log-sentinel-123") {
			foundSentinel = true
		}
	}
	if !foundSentinel {
		t.Fatalf("expected host_logs to include sentinel log, got %+v", hostLogs)
	}
	webLogs, _ := data["web_logs"].([]any)
	if len(webLogs) != 1 {
		t.Fatalf("expected 1 web log entry, got %+v", webLogs)
	}

	// 4. GET /debug/snapshot (main + iframe)
	resp, data = doReq(http.MethodGet, "/debug/snapshot?max=50", nil, authHdr)
	if resp.StatusCode != http.StatusOK || data["ok"] != true {
		t.Fatalf("GET /debug/snapshot failed: %d %+v", resp.StatusCode, data)
	}
	resp, data = doReq(http.MethodGet, "/debug/snapshot?frame=plugin:demo&max=25", nil, authHdr)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page.lastEval(), `invokeFrame("plugin:demo", "snapshot"`) {
		t.Fatalf("iframe snapshot routing failed: %d eval=%q", resp.StatusCode, page.lastEval())
	}

	// 5. POST /debug/click and /debug/fill (main + iframe)
	resp, _ = doReq(http.MethodPost, "/debug/click", map[string]any{"testid": "send-btn"}, authHdr)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page.lastEval(), `window.__nexDebug.click(`) {
		t.Fatalf("main click failed: %d eval=%q", resp.StatusCode, page.lastEval())
	}
	resp, _ = doReq(http.MethodPost, "/debug/click", map[string]any{"text": "Open", "frame": "active"}, authHdr)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page.lastEval(), `invokeFrame("active", "click"`) {
		t.Fatalf("iframe click failed: %d eval=%q", resp.StatusCode, page.lastEval())
	}
	resp, _ = doReq(http.MethodPost, "/debug/fill", map[string]any{"selector": "textarea", "value": "hello", "frame": "plugin:demo"}, authHdr)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page.lastEval(), `invokeFrame("plugin:demo", "fill"`) {
		t.Fatalf("iframe fill failed: %d eval=%q", resp.StatusCode, page.lastEval())
	}

	// 6. POST /debug/eval
	resp, _ = doReq(http.MethodPost, "/debug/eval", map[string]any{"code": "   "}, authHdr)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty eval code: expected 400, got %d", resp.StatusCode)
	}
	resp, _ = doReq(http.MethodPost, "/debug/eval", map[string]any{"code": "document.title"}, authHdr)
	if resp.StatusCode != http.StatusOK || page.lastEval() != "document.title" {
		t.Fatalf("main eval failed: %d eval=%q", resp.StatusCode, page.lastEval())
	}
	resp, _ = doReq(http.MethodPost, "/debug/eval", map[string]any{"code": "1 + 1", "frame": "plugin:demo"}, authHdr)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page.lastEval(), `invokeFrame("plugin:demo", "eval"`) {
		t.Fatalf("iframe eval failed: %d eval=%q", resp.StatusCode, page.lastEval())
	}

	// 7. POST /debug/reload
	resp, _ = doReq(http.MethodPost, "/debug/reload", map[string]any{}, authHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reload default failed: %d", resp.StatusCode)
	}
	resp, _ = doReq(http.MethodPost, "/debug/reload", map[string]any{"ignore_cache": false}, authHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reload ignore_cache=false failed: %d", resp.StatusCode)
	}
	if len(page.reloads) != 2 || !page.reloads[0] || page.reloads[1] {
		t.Fatalf("unexpected reload calls: %+v", page.reloads)
	}

	// 8. POST /debug/devtools
	resp, data = doReq(http.MethodPost, "/debug/devtools", map[string]any{"action": "open"}, authHdr)
	if resp.StatusCode != http.StatusOK || data["devtools_open"] != true {
		t.Fatalf("devtools open failed: %d %+v", resp.StatusCode, data)
	}
	resp, data = doReq(http.MethodPost, "/debug/devtools", map[string]any{"action": "toggle"}, authHdr)
	if resp.StatusCode != http.StatusOK || data["devtools_open"] != false {
		t.Fatalf("devtools toggle failed: %d %+v", resp.StatusCode, data)
	}
	resp, data = doReq(http.MethodPost, "/debug/devtools", map[string]any{"action": "toggle"}, authHdr)
	if resp.StatusCode != http.StatusOK || data["devtools_open"] != true {
		t.Fatalf("devtools toggle 2 failed: %d %+v", resp.StatusCode, data)
	}
	resp, data = doReq(http.MethodPost, "/debug/devtools", map[string]any{"action": "close"}, authHdr)
	if resp.StatusCode != http.StatusOK || data["devtools_open"] != false {
		t.Fatalf("devtools close failed: %d %+v", resp.StatusCode, data)
	}

	// 9. Stop removes debug.json and stops serving.
	bridge.Stop()
	if bridge.IsRunning() {
		t.Fatalf("expected bridge.IsRunning() == false after Stop")
	}
	if _, err := os.Stat(info.InfoFile); !os.IsNotExist(err) {
		t.Fatalf("expected debug.json to be removed after Stop, got err=%v", err)
	}
}
