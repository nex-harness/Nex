package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/remote"
	"github.com/nex-harness/nex/pkg/runner"
	"github.com/nex-harness/nex/pkg/store"
)

func TestReverseDial_ServerToRunner_EndToEnd_Reconnect_Proxy_And_BinaryDownload(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Upstream mock LLM provider to verify /llm-proxy/* works through the reverse tunnel.
	var gotUpstreamAuth string
	upstreamLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUpstreamAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"via":"llm-proxy"}`))
	}))
	defer upstreamLLM.Close()

	// Stage a dummy runner binary on the Server so /api/v1/runners/binary/linux/amd64 serves it.
	serverDir := t.TempDir()
	stagedDir := filepath.Join(serverDir, "runner-binaries")
	if err := os.MkdirAll(stagedDir, 0o700); err != nil {
		t.Fatalf("mkdir stagedDir: %v", err)
	}
	wantBinPayload := []byte("ELF-DUMMY-RUNNER-BINARY-SPEC21")
	if err := os.WriteFile(filepath.Join(stagedDir, "nex-runner-linux-amd64"), wantBinPayload, 0o755); err != nil {
		t.Fatalf("write dummy runner binary: %v", err)
	}

	st, err := store.Open(serverDir)
	if err != nil {
		t.Fatalf("open server store: %v", err)
	}
	defer st.Close()

	// Configure a server_proxy provider + enable Web Auth to ensure reverse_dial tunnel
	// allows runner endpoints (/ws/runner, /llm-proxy/*, /api/v1/runners/binary/*, GET /api/v1/sessions)
	// while still blocking admin mutations over the tunnel.
	if err := st.UpsertProvider(ctx, store.ProviderRecord{
		ID:        "corp_llm",
		Name:      "Corp LLM",
		Driver:    ai.DriverOpenAIChat,
		BaseURL:   upstreamLLM.URL,
		APIKey:    "sk-corp-secret-key",
		ProxyMode: "server_proxy",
		Enabled:   true,
	}); err != nil {
		t.Fatalf("UpsertProvider: %v", err)
	}

	srv, err := New(Config{
		Store:         st,
		PairingSecret: "spec21-pairing-secret",
		PublicBaseURL: "https://unreachable-from-runner.internal",
		Version:       "0.9.0",
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	defer srv.Close()

	// Enable web password auth so we can verify auth boundary inside reverse_dial tunnel.
	pwHash, err := hashWebPassword("AdminPass123!@#")
	if err != nil {
		t.Fatalf("hashWebPassword: %v", err)
	}
	if err := srv.saveWebAuthConfig(ctx, webAuthConfig{PasswordHash: pwHash, PasswordStrong: true}); err != nil {
		t.Fatalf("saveWebAuthConfig: %v", err)
	}

	serverID := srv.RemoteManager().Identity()
	if serverID == nil {
		t.Fatalf("expected non-nil server identity")
	}

	// Start Runner in reverse-listen mode (no ServerWSURL pointing to server — only loopback proxy!).
	runnerDir := t.TempDir()
	runnerIdentity, err := remote.LoadOrCreateIdentity(filepath.Join(runnerDir, "remote_identity.json"), "run_airgap_1")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}

	proxy, err := remote.NewReverseLoopbackProxy(runnerIdentity, remote.ReverseLoopbackOptions{
		RunnerID:         "run_airgap_1",
		ExpectedServerFP: serverID.Fingerprint,
		ExpectedToken:    "spec21-pairing-secret",
	})
	if err != nil {
		t.Fatalf("NewReverseLoopbackProxy: %v", err)
	}
	defer proxy.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	listenAddr := ln.Addr().String()

	listenCtx, listenCancel := context.WithCancel(ctx)
	defer listenCancel()
	go func() {
		_ = proxy.ServeListener(listenCtx, ln, nil)
	}()

	node, err := runner.NewNode(runner.Config{
		RunnerID:          "run_airgap_1",
		Name:              "Airgapped Runner",
		AuthToken:         "spec21-pairing-secret",
		ServerWSURL:       proxy.LocalWSURL(),
		DataDir:           runnerDir,
		WorkspaceDefault:  runnerDir,
		Version:           "0.9.0",
		TunnelReadyCheck:  proxy.HasActiveSession,
		TunnelReadySignal: proxy.ReadySignal(),
	})
	if err != nil {
		t.Fatalf("runner.NewNode: %v", err)
	}
	defer node.Close()

	nodeCtx, nodeCancel := context.WithCancel(ctx)
	defer nodeCancel()
	go node.StartConnectLoop(nodeCtx)

	// Register reverse dial target via store + sync into ReverseDialManager (without ExpectedFP -> verifies TOFU pin).
	savedTarget, err := st.UpsertReverseDialTarget(ctx, store.ReverseDialTargetRecord{
		Name:     "Airgapped Runner",
		RunnerID: "run_airgap_1",
		DialAddr: listenAddr,
		Enabled:  true,
	})
	if err != nil {
		t.Fatalf("UpsertReverseDialTarget: %v", err)
	}
	srv.reverseDial.SyncTarget(savedTarget)

	// Wait for runner to register online via Server -> Runner dial.
	waitForRunnerOnline := func(timeout time.Duration) {
		t.Helper()
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			if srv.isRunnerOnline("run_airgap_1") {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("runner run_airgap_1 did not become online within %s", timeout)
	}
	waitForRunnerOnline(6 * time.Second)

	// Verify TOFU pinned runner Ed25519 fingerprint in SQLite.
	pinned, err := st.GetReverseDialTarget(ctx, savedTarget.ID)
	if err != nil {
		t.Fatalf("GetReverseDialTarget: %v", err)
	}
	if pinned.ExpectedFP != runnerIdentity.Fingerprint {
		t.Fatalf("expected TOFU pinned fp=%s, got %q", runnerIdentity.Fingerprint, pinned.ExpectedFP)
	}
	if pinned.LastStatus != "connected" {
		t.Fatalf("expected status=connected, got %q (err=%q)", pinned.LastStatus, pinned.LastError)
	}

	// Verify /llm-proxy/* works through Runner's loopback proxy and injects server API key.
	llmResp, err := http.Post(proxy.LocalURL()+"/llm-proxy/corp_llm/v1/chat/completions", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST /llm-proxy through reverse tunnel: %v", err)
	}
	llmBody, _ := io.ReadAll(llmResp.Body)
	_ = llmResp.Body.Close()
	if llmResp.StatusCode != http.StatusOK || !strings.Contains(string(llmBody), "llm-proxy") || gotUpstreamAuth != "Bearer sk-corp-secret-key" {
		t.Fatalf("unexpected llm-proxy response: status=%d body=%s auth=%q", llmResp.StatusCode, string(llmBody), gotUpstreamAuth)
	}

	// Verify /api/v1/runners/binary/linux/amd64 downloads cleanly through the reverse tunnel.
	binResp, err := http.Get(proxy.LocalURL() + "/api/v1/runners/binary/linux/amd64")
	if err != nil {
		t.Fatalf("GET runner binary through reverse tunnel: %v", err)
	}
	gotBin, _ := io.ReadAll(binResp.Body)
	_ = binResp.Body.Close()
	if binResp.StatusCode != http.StatusOK || !bytes.Equal(gotBin, wantBinPayload) {
		t.Fatalf("unexpected binary download: status=%d len=%d", binResp.StatusCode, len(gotBin))
	}

	// Verify GET /api/v1/sessions is permitted, whereas admin endpoint PUT /api/v1/preferences is blocked (401) under web auth!
	sessResp, err := http.Get(proxy.LocalURL() + "/api/v1/sessions")
	if err != nil {
		t.Fatalf("GET /api/v1/sessions: %v", err)
	}
	_ = sessResp.Body.Close()
	if sessResp.StatusCode != http.StatusOK {
		t.Fatalf("expected GET /api/v1/sessions 200 through reverse tunnel, got %d", sessResp.StatusCode)
	}

	adminReq, _ := http.NewRequest(http.MethodPut, proxy.LocalURL()+"/api/v1/preferences", strings.NewReader(`{}`))
	adminResp, err := http.DefaultClient.Do(adminReq)
	if err != nil {
		t.Fatalf("PUT /api/v1/preferences: %v", err)
	}
	_ = adminResp.Body.Close()
	if adminResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected PUT /api/v1/preferences to be blocked (401) over reverse tunnel, got %d", adminResp.StatusCode)
	}

	// Verify reconnect recovery: force Server reconnect and confirm Runner comes back online automatically.
	if err := srv.reverseDial.ReconnectNow(ctx, savedTarget.ID); err != nil {
		t.Fatalf("ReconnectNow: %v", err)
	}
	time.Sleep(150 * time.Millisecond)
	waitForRunnerOnline(6 * time.Second)
}

func TestReverseDial_RESTAPI_And_DeployScripts(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	srv, err := New(Config{
		Store:         st,
		PairingSecret: "api-secret",
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	defer srv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. GET /api/v1/runners/identity
	idResp, err := http.Get(ts.URL + "/api/v1/runners/identity")
	if err != nil {
		t.Fatalf("GET identity: %v", err)
	}
	var idBody map[string]any
	_ = json.NewDecoder(idResp.Body).Decode(&idBody)
	_ = idResp.Body.Close()
	if idResp.StatusCode != http.StatusOK || idBody["fingerprint"] == "" || idBody["node_id"] == "" {
		t.Fatalf("unexpected identity response: status=%d body=%+v", idResp.StatusCode, idBody)
	}

	// 2. POST /api/v1/runners/reverse-targets (bare host defaults port to 18090)
	createResp, err := http.Post(ts.URL+"/api/v1/runners/reverse-targets", "application/json", strings.NewReader(`{
		"name": "manual-node",
		"dial_addr": "127.0.0.1",
		"enabled": false
	}`))
	if err != nil {
		t.Fatalf("POST reverse-targets: %v", err)
	}
	var created store.ReverseDialTargetRecord
	_ = json.NewDecoder(createResp.Body).Decode(&created)
	_ = createResp.Body.Close()
	if createResp.StatusCode != http.StatusOK || created.DialAddr != "127.0.0.1:18090" || created.ID == "" {
		t.Fatalf("unexpected created target: status=%d body=%+v", createResp.StatusCode, created)
	}

	// 3. GET /api/v1/runners/reverse-targets
	listResp, err := http.Get(ts.URL + "/api/v1/runners/reverse-targets")
	if err != nil {
		t.Fatalf("GET reverse-targets: %v", err)
	}
	var list []store.ReverseDialTargetRecord
	_ = json.NewDecoder(listResp.Body).Decode(&list)
	_ = listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK || len(list) != 1 || list[0].ID != created.ID {
		t.Fatalf("unexpected list response: status=%d list=%+v", listResp.StatusCode, list)
	}

	// 4. DELETE /api/v1/runners/reverse-targets/{id}
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/runners/reverse-targets/"+created.ID, nil)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatalf("DELETE reverse-targets: %v", err)
	}
	_ = delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on delete, got %d", delResp.StatusCode)
	}

	// 5. Verify Linux systemd script, macOS LaunchAgent plist, and Windows PS args in server_to_runner mode.
	linuxScript := buildLinuxRunnerServiceScript(linuxRunnerServiceVars{
		RunnerID:   "run_airgap",
		Name:       "Airgap Box",
		Bin:        "/home/ops/.nex-runner/bin/nex-runner",
		DataDir:    "/home/ops/.nex-runner/data",
		Workspace:  "/home/ops/NexWorkspace",
		InstallDir: "/home/ops/.nex-runner",
		LogFile:    "/home/ops/.nex-runner/runner.log",
		PidFile:    "/home/ops/.nex-runner/runner.pid",
		ServerWS:   "ws://ignored:8080/ws/runner",
		Token:      "tok-123",
		ListenAddr: "0.0.0.0:18090",
		ServerFP:   "deadbeef",
	})
	for _, want := range []string{
		"LISTEN_ADDR='0.0.0.0:18090'",
		"SERVER_FP='deadbeef'",
		"NEX_RUNNER_LISTEN=",
		"NEX_SERVER_FP=",
		"NEX_PAIRING_TOKEN=",
	} {
		if !strings.Contains(linuxScript, want) {
			t.Fatalf("linux script missing %q", want)
		}
	}

	plist := buildDarwinLaunchAgentPlist(
		"com.nex.runner.run_airgap",
		"/Users/ops/.nex-runner/NexRunner.app/Contents/MacOS/nex-runner",
		"run_airgap",
		"Airgap Mac",
		"ws://ignored:8080/ws/runner",
		"",
		"0.0.0.0:18090",
		"deadbeef",
		"/Users/ops/NexWorkspace",
		"/Users/ops/.nex-runner/data",
		"tok-123",
		"/Users/ops",
		"/Users/ops/.nex-runner/runner.log",
	)
	for _, want := range []string{
		"<string>-listen</string>",
		"<string>0.0.0.0:18090</string>",
		"<string>-server-fp</string>",
		"<string>deadbeef</string>",
		"<string>-token</string>",
		"<string>tok-123</string>",
	} {
		if !strings.Contains(plist, want) {
			t.Fatalf("macOS plist missing %q:\n%s", want, plist)
		}
	}
	if strings.Contains(plist, "<string>-server</string>") {
		t.Fatalf("macOS plist must not include -server in server_to_runner mode:\n%s", plist)
	}

	psArgs := buildWindowsRunnerPSArgs(
		"run_airgap",
		"Airgap Win",
		"ws://ignored:8080/ws/runner",
		"",
		"0.0.0.0:18090",
		"deadbeef",
		`C:\Users\ops\NexWorkspace`,
		`C:\Users\ops\.nex-runner\data`,
		"tok-123",
	)
	for _, want := range []string{
		"'-listen','0.0.0.0:18090'",
		"'-server-fp','deadbeef'",
		"'-token','tok-123'",
	} {
		if !strings.Contains(psArgs, want) {
			t.Fatalf("windows psArgs missing %q: %s", want, psArgs)
		}
	}
	if strings.Contains(psArgs, "'-server'") {
		t.Fatalf("windows psArgs must not include -server in server_to_runner mode: %s", psArgs)
	}

	_ = ctx
}

func TestReverseDial_RecyclesConnectedTunnelWhenRunnerRemainsOffline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	srv, err := New(Config{
		Store:         st,
		PairingSecret: "watchdog-secret",
		Version:       "0.13.5",
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	defer srv.Close()

	srv.reverseDial.runnerWatchdogInterval = 30 * time.Millisecond
	srv.reverseDial.runnerOfflineGrace = 100 * time.Millisecond
	srv.reverseDial.wakeMinSessionAge = 50 * time.Millisecond

	serverID := srv.RemoteManager().Identity()
	runnerDir := t.TempDir()
	runnerIdentity, err := remote.LoadOrCreateIdentity(filepath.Join(runnerDir, "remote_identity.json"), "run_watchdog_1")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}

	var sessionCount atomic.Int32
	proxy, err := remote.NewReverseLoopbackProxy(runnerIdentity, remote.ReverseLoopbackOptions{
		RunnerID:         "run_watchdog_1",
		ExpectedServerFP: serverID.Fingerprint,
		ExpectedToken:    "watchdog-secret",
		OnSessionReady: func(remote.ReverseTunnelMeta) {
			sessionCount.Add(1)
		},
	})
	if err != nil {
		t.Fatalf("NewReverseLoopbackProxy: %v", err)
	}
	defer proxy.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	listenCtx, listenCancel := context.WithCancel(ctx)
	defer listenCancel()
	go func() {
		_ = proxy.ServeListener(listenCtx, ln, nil)
	}()

	savedTarget, err := st.UpsertReverseDialTarget(ctx, store.ReverseDialTargetRecord{
		Name:     "Watchdog Runner",
		RunnerID: "run_watchdog_1",
		DialAddr: ln.Addr().String(),
		Enabled:  true,
	})
	if err != nil {
		t.Fatalf("UpsertReverseDialTarget: %v", err)
	}
	srv.reverseDial.SyncTarget(savedTarget)

	// 1. Tunnel connects first (without any runner WebSocket yet). Because the runner stays
	// offline past runnerOfflineGrace, the watchdog must automatically recycle the tunnel.
	waitUntil(t, 4*time.Second, func() bool {
		return sessionCount.Load() >= 2
	}, "reverse-dial watchdog to recycle wedged connected tunnel")

	// 2. Once the runner connects over the tunnel, NotifyTunnelUnhealthy with an older
	// wsConnectedAt must be ignored, while a matching wsConnectedAt recycles the tunnel.
	node, err := runner.NewNode(runner.Config{
		RunnerID:          "run_watchdog_1",
		Name:              "Watchdog Runner",
		AuthToken:         "watchdog-secret",
		ServerWSURL:       proxy.LocalWSURL(),
		DataDir:           runnerDir,
		WorkspaceDefault:  runnerDir,
		Version:           "0.13.5",
		TunnelReadyCheck:  proxy.HasActiveSession,
		TunnelReadySignal: proxy.ReadySignal(),
	})
	if err != nil {
		t.Fatalf("runner.NewNode: %v", err)
	}
	defer node.Close()

	nodeCtx, nodeCancel := context.WithCancel(ctx)
	defer nodeCancel()
	go node.StartConnectLoop(nodeCtx)

	waitUntil(t, 5*time.Second, func() bool {
		return srv.isRunnerOnline("run_watchdog_1")
	}, "runner to register online")

	countBeforeStale := sessionCount.Load()
	srv.reverseDial.NotifyTunnelUnhealthy(savedTarget.ID, time.Now().Add(-10*time.Minute))
	time.Sleep(120 * time.Millisecond)
	if sessionCount.Load() != countBeforeStale {
		t.Fatalf("stale NotifyTunnelUnhealthy unexpectedly recycled newer tunnel: before=%d after=%d", countBeforeStale, sessionCount.Load())
	}

	srv.reverseDial.NotifyTunnelUnhealthy(savedTarget.ID, time.Now())
	waitUntil(t, 4*time.Second, func() bool {
		return sessionCount.Load() > countBeforeStale && srv.isRunnerOnline("run_watchdog_1")
	}, "NotifyTunnelUnhealthy to recycle tunnel and bring runner back online")
}

func TestHandleRunnerWS_SupersededConnectionDoesNotMarkRunnerOffline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	srv, ts, st := newTestServer(t, nil)
	t.Cleanup(func() { _ = srv.Close() })

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/runner"
	hello := protocol.RunnerHelloPayload{
		RunnerID: "run_replace_1",
		Name:     "Replaceable Runner",
		OS:       "linux",
		Arch:     "amd64",
		Version:  "0.13.5",
	}

	ws1, _ := dialTestRunnerHello(t, ctx, wsURL, hello)
	waitUntil(t, 2*time.Second, func() bool { return srv.isRunnerOnline("run_replace_1") }, "first runner online")

	// Connect a replacement WS for the same runner BEFORE closing ws1.
	ws2, _ := dialTestRunnerHello(t, ctx, wsURL, hello)
	defer ws2.Close(websocket.StatusNormalClosure, "")

	// ws1 must be evicted/closed by the server without marking run_replace_1 offline.
	readCtx, readCancel := context.WithTimeout(ctx, 2*time.Second)
	_, _, err := ws1.Read(readCtx)
	readCancel()
	if err == nil {
		t.Fatalf("expected superseded ws1 to be closed by server")
	}

	// Give ws1's defer goroutine a moment to settle, then verify run_replace_1 stays online
	// in both live map and SQLite store.
	time.Sleep(80 * time.Millisecond)
	if !srv.isRunnerOnline("run_replace_1") {
		t.Fatalf("expected run_replace_1 to remain online after superseded ws1 closed")
	}
	rec, err := st.GetRunner(ctx, "run_replace_1")
	if err != nil || rec == nil || rec.Status != "online" {
		t.Fatalf("expected SQLite runner status=online, got rec=%+v err=%v", rec, err)
	}
}
