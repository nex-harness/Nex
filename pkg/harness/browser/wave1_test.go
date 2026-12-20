package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestManagerEnsureBackendSingleFlight(t *testing.T) {
	var versionCalls atomic.Int32
	var wsDials atomic.Int32

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/json/version" {
			versionCalls.Add(1)
			time.Sleep(40 * time.Millisecond)
			wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/devtools/browser/test"
			_ = json.NewEncoder(w).Encode(map[string]string{"webSocketDebuggerUrl": wsURL})
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		wsDials.Add(1)
		defer ws.Close(websocket.StatusNormalClosure, "")
		ctx := r.Context()
		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var req cdpRequest
			_ = json.Unmarshal(data, &req)
			resp, _ := json.Marshal(cdpEnvelope{ID: req.ID, SessionID: req.SessionID, Result: []byte(`{}`)})
			_ = ws.Write(ctx, websocket.MessageText, resp)
		}
	}))
	defer srv.Close()

	mgr := NewManager(t.TempDir(), "run_sf", nil, nil, nil, nil)
	defer mgr.Close()
	cfg := DefaultConfig()
	cfg.Mode = ModeAttachCDP
	cfg.AttachURL = srv.URL
	mgr.UpdateConfig(cfg)

	const workers = 8
	clients := make([]*CDPClient, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			c, _, err := mgr.ensureBackend(context.Background())
			clients[idx] = c
			errs[idx] = err
		}(i)
	}
	wg.Wait()

	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d ensureBackend failed: %v", i, errs[i])
		}
		if clients[i] == nil || clients[i] != clients[0] {
			t.Fatalf("expected all workers to share one CDPClient instance")
		}
	}
	if got := versionCalls.Load(); got != 1 {
		t.Fatalf("expected single /json/version probe, got %d", got)
	}
	if got := wsDials.Load(); got != 1 {
		t.Fatalf("expected single WebSocket dial, got %d", got)
	}
}

func TestScreencastNonBlockingAndBackpressure(t *testing.T) {
	var acksMu sync.Mutex
	var ackedIDs []int64
	ackCh := make(chan int64, 8)
	wsReady := make(chan func(map[string]any), 1)

	mockCDP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close(websocket.StatusNormalClosure, "")
		ctx := r.Context()
		var wMu sync.Mutex
		sendJSON := func(v any) {
			b, _ := json.Marshal(v)
			wMu.Lock()
			_ = ws.Write(ctx, websocket.MessageText, b)
			wMu.Unlock()
		}
		select {
		case wsReady <- func(m map[string]any) { sendJSON(m) }:
		default:
		}
		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var req cdpRequest
			_ = json.Unmarshal(data, &req)
			switch req.Method {
			case "Page.screencastFrameAck":
				var p struct {
					SessionID int64 `json:"sessionId"`
				}
				rawP, _ := json.Marshal(req.Params)
				_ = json.Unmarshal(rawP, &p)
				acksMu.Lock()
				ackedIDs = append(ackedIDs, p.SessionID)
				acksMu.Unlock()
				ackCh <- p.SessionID
				sendJSON(cdpEnvelope{ID: req.ID, SessionID: req.SessionID, Result: []byte(`{}`)})
			case "Page.captureScreenshot":
				sendJSON(cdpEnvelope{ID: req.ID, SessionID: req.SessionID, Result: []byte(`{"data":"OKSHOT"}`)})
			default:
				sendJSON(cdpEnvelope{ID: req.ID, SessionID: req.SessionID, Result: []byte(`{}`)})
			}
		}
	}))
	defer mockCDP.Close()

	cdp, err := DialCDP(context.Background(), "ws"+strings.TrimPrefix(mockCDP.URL, "http"))
	if err != nil {
		t.Fatalf("DialCDP: %v", err)
	}
	defer cdp.Close()
	pushEvent := <-wsReady

	tab := newTabSession("bt_bp", "tgt_bp", "cdp_bp", "", "sess_bp", cdp)
	frame1Started := make(chan struct{})
	releaseFrame1 := make(chan struct{})
	var delivered atomic.Int32

	cdp.OnEvent("Page.screencastFrame", func(_ string, params json.RawMessage) {
		tab.HandleScreencastFrame(params, func(_ string, _ []byte) {
			n := delivered.Add(1)
			if n == 1 {
				close(frame1Started)
				<-releaseFrame1
			}
		})
	})

	if err := tab.StartScreencast(context.Background(), 70, 800, 600); err != nil {
		t.Fatalf("StartScreencast: %v", err)
	}

	// Send frame 1 (blocks in slow consumer).
	pushEvent(map[string]any{
		"method":    "Page.screencastFrame",
		"sessionId": "cdp_bp",
		"params":    map[string]any{"data": base64.StdEncoding.EncodeToString([]byte("FRAME1")), "sessionId": 1},
	})
	<-frame1Started

	// Send overlapping frame 2 while frame 1 is still in flight; it must be dropped and acked immediately.
	pushEvent(map[string]any{
		"method":    "Page.screencastFrame",
		"sessionId": "cdp_bp",
		"params":    map[string]any{"data": base64.StdEncoding.EncodeToString([]byte("FRAME2")), "sessionId": 2},
	})

	select {
	case id := <-ackCh:
		if id != 2 {
			t.Fatalf("expected dropped overlapping frame 2 to ack first, got %d", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for overlapping frame 2 ack")
	}

	// While frame 1 is STILL blocked, CDP control RPC must NOT be stalled.
	rpcCtx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()
	shot, _, err := tab.captureScreenshot(rpcCtx, false, false)
	if err != nil || shot != "OKSHOT" {
		t.Fatalf("CDP RPC stalled while screencast consumer was blocked: err=%v shot=%q", err, shot)
	}

	// Release frame 1 -> frame 1 acks now; total delivered frames should be exactly 1.
	close(releaseFrame1)
	select {
	case id := <-ackCh:
		if id != 1 {
			t.Fatalf("expected frame 1 ack after consumer released, got %d", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for frame 1 ack")
	}
	if got := delivered.Load(); got != 1 {
		t.Fatalf("expected exactly 1 frame delivered while overlapping frame dropped, got %d", got)
	}
}

func TestManagerCDPEventsLifecycleAndControl(t *testing.T) {
	var srv *httptest.Server
	var pushEvent func(map[string]any)
	var pushMu sync.Mutex
	var nextTarget atomic.Int32
	var closedTargets sync.Map
	var fillTextsMu sync.Mutex
	var fillTexts []string

	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/json/version" {
			wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/devtools/browser/ev"
			_ = json.NewEncoder(w).Encode(map[string]string{"webSocketDebuggerUrl": wsURL})
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close(websocket.StatusNormalClosure, "")
		ctx := r.Context()
		var wMu sync.Mutex
		sendJSON := func(v any) {
			b, _ := json.Marshal(v)
			wMu.Lock()
			_ = ws.Write(ctx, websocket.MessageText, b)
			wMu.Unlock()
		}
		pushMu.Lock()
		pushEvent = func(m map[string]any) { sendJSON(m) }
		pushMu.Unlock()

		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var req cdpRequest
			_ = json.Unmarshal(data, &req)
			var res any = map[string]any{}
			switch req.Method {
			case "Target.createTarget":
				n := nextTarget.Add(1)
				res = map[string]any{"targetId": fmt.Sprintf("tgt_%d", n)}
			case "Target.attachToTarget":
				rawP, _ := json.Marshal(req.Params)
				var p struct {
					TargetID string `json:"targetId"`
				}
				_ = json.Unmarshal(rawP, &p)
				res = map[string]any{"sessionId": "cdp_" + p.TargetID}
			case "Target.closeTarget":
				rawP, _ := json.Marshal(req.Params)
				var p struct {
					TargetID string `json:"targetId"`
				}
				_ = json.Unmarshal(rawP, &p)
				closedTargets.Store(p.TargetID, true)
			case "Page.getNavigationHistory":
				res = map[string]any{
					"currentIndex": 1,
					"entries":      []map[string]any{{"id": 1}, {"id": 2}, {"id": 3}},
				}
			case "Input.insertText":
				rawP, _ := json.Marshal(req.Params)
				var p struct {
					Text string `json:"text"`
				}
				_ = json.Unmarshal(rawP, &p)
				fillTextsMu.Lock()
				fillTexts = append(fillTexts, p.Text)
				fillTextsMu.Unlock()
			case "Runtime.evaluate":
				rawP, _ := json.Marshal(req.Params)
				var p struct {
					Expression string `json:"expression"`
				}
				_ = json.Unmarshal(rawP, &p)
				switch {
				case strings.Contains(p.Expression, "document.readyState"):
					res = map[string]any{"result": map[string]any{"type": "string", "value": "complete"}}
				case strings.Contains(p.Expression, "scroll_x"):
					res = map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{
						"url": "https://example.com/app", "title": "Example App",
						"scroll_x": 0, "scroll_y": 0, "inner_width": 1280, "inner_height": 720,
					}}}
				case strings.Contains(p.Expression, "ref_missing"):
					res = map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{
						"found": true, "disabled": false, "cx": 100, "cy": 50,
					}}}
				default:
					res = map[string]any{"result": map[string]any{"type": "string", "value": "ok"}}
				}
			}
			rawRes, _ := json.Marshal(res)
			sendJSON(cdpEnvelope{ID: req.ID, SessionID: req.SessionID, Result: rawRes})
		}
	}))
	defer srv.Close()

	mgr := NewManager(t.TempDir(), "run_ev", nil, nil, nil, nil)
	defer mgr.Close()
	cfg := DefaultConfig()
	cfg.Mode = ModeAttachCDP
	cfg.AttachURL = srv.URL
	mgr.UpdateConfig(cfg)

	ctx := context.Background()
	tool := mgr.SessionTool("sess_1", t.TempDir())

	// 1. Create & open tab -> ActiveCount == 1, CanGoBack & CanGoForward populated
	openRes, err := tool.Execute(ctx, "", json.RawMessage(`{"action":"open","url":"https://example.com/app"}`), nil)
	if err != nil || openRes.IsError {
		t.Fatalf("open failed: err=%v out=%s", err, openRes.Output)
	}
	if mgr.ActiveCount() != 1 {
		t.Fatalf("expected ActiveCount=1, got %d", mgr.ActiveCount())
	}
	tabs := mgr.listTabs("sess_1")
	if len(tabs) != 1 || !tabs[0].CanGoBack || !tabs[0].CanGoForward {
		t.Fatalf("expected CanGoBack=true and CanGoForward=true on TabInfo, got %+v", tabs)
	}

	// 2. fill accepts both "text" and legacy "value"
	if res, err := tool.Execute(ctx, "", json.RawMessage(`{"action":"fill","ref":"e1","text":"from-text"}`), nil); err != nil || res.IsError {
		t.Fatalf("fill(text) failed: err=%v out=%s", err, res.Output)
	}
	if res, err := tool.Execute(ctx, "", json.RawMessage(`{"action":"fill","ref":"e1","value":"from-value"}`), nil); err != nil || res.IsError {
		t.Fatalf("fill(value) failed: err=%v out=%s", err, res.Output)
	}
	fillTextsMu.Lock()
	gotFills := append([]string(nil), fillTexts...)
	fillTextsMu.Unlock()
	if len(gotFills) != 2 || gotFills[0] != "from-text" || gotFills[1] != "from-value" {
		t.Fatalf("unexpected fill texts: %+v", gotFills)
	}

	pushMu.Lock()
	emit := pushEvent
	pushMu.Unlock()

	// 3. Runtime.exceptionThrown recorded in console
	emit(map[string]any{
		"method":    "Runtime.exceptionThrown",
		"sessionId": "cdp_tgt_1",
		"params": map[string]any{
			"exceptionDetails": map[string]any{
				"text":      "Uncaught",
				"url":       "https://example.com/app.js",
				"exception": map[string]any{"description": "TypeError: cannot read properties of undefined"},
			},
		},
	})

	// 4. Network.requestWillBeSent + Network.loadingFailed preserves URL & Method
	emit(map[string]any{
		"method":    "Network.requestWillBeSent",
		"sessionId": "cdp_tgt_1",
		"params": map[string]any{
			"requestId": "req_1",
			"type":      "Fetch",
			"request":   map[string]any{"url": "https://example.com/api/orders", "method": "POST"},
		},
	})
	emit(map[string]any{
		"method":    "Network.loadingFailed",
		"sessionId": "cdp_tgt_1",
		"params": map[string]any{
			"requestId": "req_1",
			"type":      "Fetch",
			"errorText": "net::ERR_CONNECTION_REFUSED",
		},
	})

	// 5. Page.javascriptDialogOpening blocks eval immediately; Closed restores it
	emit(map[string]any{
		"method":    "Page.javascriptDialogOpening",
		"sessionId": "cdp_tgt_1",
		"params": map[string]any{
			"type":    "confirm",
			"message": "Delete record?",
		},
	})

	// Wait briefly for eventLoop to process events.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st := mgr.SessionState("sess_1")
		if len(st.Tabs) == 1 && st.Tabs[0].PendingDialog != nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	conRes, _ := tool.Execute(ctx, "", json.RawMessage(`{"action":"console","level":"error"}`), nil)
	if !strings.Contains(conRes.Output, "TypeError: cannot read properties of undefined") {
		t.Fatalf("expected uncaught exception in console output, got: %s", conRes.Output)
	}
	netRes, _ := tool.Execute(ctx, "", json.RawMessage(`{"action":"network","failed_only":true}`), nil)
	if !strings.Contains(netRes.Output, "https://example.com/api/orders") || !strings.Contains(netRes.Output, "POST") {
		t.Fatalf("expected URL and Method on failed network request, got: %s", netRes.Output)
	}
	evalBlocked, _ := tool.Execute(ctx, "", json.RawMessage(`{"action":"eval","expression":"1+1"}`), nil)
	if !evalBlocked.IsError || !strings.Contains(evalBlocked.Output, "handle_dialog") || !strings.Contains(evalBlocked.Output, "Delete record?") {
		t.Fatalf("expected eval to fail fast with handle_dialog hint, got: %s", evalBlocked.Output)
	}

	// Dismiss dialog via CDP event -> eval succeeds again.
	emit(map[string]any{
		"method":    "Page.javascriptDialogClosed",
		"sessionId": "cdp_tgt_1",
		"params":    map[string]any{"result": true},
	})
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st := mgr.SessionState("sess_1")
		if len(st.Tabs) == 1 && st.Tabs[0].PendingDialog == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	evalOK, _ := tool.Execute(ctx, "", json.RawMessage(`{"action":"eval","expression":"1+1"}`), nil)
	if evalOK.IsError {
		t.Fatalf("expected eval to succeed after dialog closed, got: %s", evalOK.Output)
	}

	// 6. Popup targetCreated auto-attaches to opener's session; targetDestroyed removes it
	emit(map[string]any{
		"method": "Target.targetCreated",
		"params": map[string]any{
			"targetInfo": map[string]any{
				"targetId": "tgt_popup_1",
				"type":     "page",
				"url":      "https://accounts.example.com/oauth",
				"title":    "OAuth Login",
				"openerId": "tgt_1",
			},
		},
	})
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(mgr.listTabs("sess_1")) == 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := mgr.listTabs("sess_1"); len(got) != 2 {
		t.Fatalf("expected popup to auto-attach into session, got %d tabs: %+v", len(got), got)
	}

	emit(map[string]any{
		"method": "Target.targetDestroyed",
		"params": map[string]any{"targetId": "tgt_popup_1"},
	})
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(mgr.listTabs("sess_1")) == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := mgr.listTabs("sess_1"); len(got) != 1 {
		t.Fatalf("expected destroyed popup to be removed, got %d tabs", len(got))
	}

	// 7. stream_stop without session_id (server WS disconnect cleanup) succeeds and clears streamActive
	tabID := mgr.listTabs("sess_1")[0].TabID
	if _, err := mgr.HandleControl(ctx, ControlRequest{SessionID: "sess_1", TabID: tabID, Action: "stream_start"}); err != nil {
		t.Fatalf("stream_start failed: %v", err)
	}
	mgr.mu.Lock()
	activeBefore := mgr.hasActiveStreamsOrHandoffLocked()
	mgr.mu.Unlock()
	if !activeBefore {
		t.Fatalf("expected active stream before stream_stop")
	}
	if _, err := mgr.HandleControl(ctx, ControlRequest{TabID: tabID, Action: "stream_stop"}); err != nil {
		t.Fatalf("stream_stop without session_id must succeed: %v", err)
	}
	mgr.mu.Lock()
	activeAfter := mgr.hasActiveStreamsOrHandoffLocked()
	mgr.mu.Unlock()
	if activeAfter {
		t.Fatalf("expected streamActive=false after session-less stream_stop")
	}

	// 8. CloseSession tears down tabs and drops ActiveCount to 0
	mgr.CloseSession(ctx, "sess_1")
	if mgr.ActiveCount() != 0 {
		t.Fatalf("expected ActiveCount=0 after CloseSession, got %d", mgr.ActiveCount())
	}
	if _, ok := closedTargets.Load("tgt_1"); !ok {
		t.Fatalf("expected Target.closeTarget to be called for tgt_1")
	}
}

func TestDiscoverBrowserForModeSkipsHeadlessShellWhenHeaded(t *testing.T) {
	dataDir := t.TempDir()
	binName := "chrome-headless-shell"
	if runtime.GOOS == "windows" {
		binName = "chrome-headless-shell.exe"
	}
	hsDir := filepath.Join(dataDir, "browsers", "131.0.0.0", "shell")
	if err := os.MkdirAll(hsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hsPath := filepath.Join(hsDir, binName)
	if err := os.WriteFile(hsPath, []byte("#!/bin/sh\necho 131\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	gotHeadless, _ := DiscoverBrowserForMode(dataDir, "", true)
	if gotHeadless != hsPath {
		t.Fatalf("expected headless discovery to select installed chrome-headless-shell %q, got %q", hsPath, gotHeadless)
	}

	gotHeaded, _ := DiscoverBrowserForMode(dataDir, "", false)
	if strings.Contains(filepath.Base(gotHeaded), "chrome-headless-shell") {
		t.Fatalf("headed discovery must never select chrome-headless-shell, got %q", gotHeaded)
	}
}

func TestCleanStaleSingletonLock(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SingletonLock symlink cleanup is Unix-only")
	}
	profileDir := t.TempDir()

	// Dead PID symlink should be cleaned along with SingletonSocket / SingletonCookie.
	for _, f := range []string{"SingletonSocket", "SingletonCookie"} {
		if err := os.WriteFile(filepath.Join(profileDir, f), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("testhost-99999999", filepath.Join(profileDir, "SingletonLock")); err != nil {
		t.Fatal(err)
	}
	cleanStaleSingletonLock(profileDir)
	for _, f := range []string{"SingletonLock", "SingletonSocket", "SingletonCookie"} {
		if _, err := os.Lstat(filepath.Join(profileDir, f)); !os.IsNotExist(err) {
			t.Fatalf("expected stale %s to be removed, stat err=%v", f, err)
		}
	}

	// Live PID symlink must NOT be removed.
	liveTarget := fmt.Sprintf("testhost-%d", os.Getpid())
	if err := os.Symlink(liveTarget, filepath.Join(profileDir, "SingletonLock")); err != nil {
		t.Fatal(err)
	}
	cleanStaleSingletonLock(profileDir)
	if _, err := os.Lstat(filepath.Join(profileDir, "SingletonLock")); err != nil {
		t.Fatalf("expected live SingletonLock to be preserved, err=%v", err)
	}
}
