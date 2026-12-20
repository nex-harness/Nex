package browser

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nex-harness/nex/pkg/ai"
)

func TestHumanControlBlocksAgentUntilHandback(t *testing.T) {
	var srv *httptest.Server
	var stopLoadingCalls atomic.Int32
	var lastDPR atomic.Int32
	var insertedTextsMu sync.Mutex
	var insertedTexts []string
	var lastMouseButtons atomic.Int32

	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/json/version" {
			wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/devtools/browser/w3"
			_ = json.NewEncoder(w).Encode(map[string]string{"webSocketDebuggerUrl": wsURL})
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close(websocket.StatusNormalClosure, "")
		ctx := r.Context()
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
				res = map[string]any{"targetId": "tgt_w3"}
			case "Target.attachToTarget":
				res = map[string]any{"sessionId": "cdp_w3"}
			case "Page.stopLoading":
				stopLoadingCalls.Add(1)
			case "Emulation.setDeviceMetricsOverride":
				rawP, _ := json.Marshal(req.Params)
				var p struct {
					DeviceScaleFactor float64 `json:"deviceScaleFactor"`
				}
				_ = json.Unmarshal(rawP, &p)
				lastDPR.Store(int32(p.DeviceScaleFactor))
			case "Input.insertText":
				rawP, _ := json.Marshal(req.Params)
				var p struct {
					Text string `json:"text"`
				}
				_ = json.Unmarshal(rawP, &p)
				insertedTextsMu.Lock()
				insertedTexts = append(insertedTexts, p.Text)
				insertedTextsMu.Unlock()
			case "Input.dispatchMouseEvent":
				rawP, _ := json.Marshal(req.Params)
				var p struct {
					Buttons int `json:"buttons"`
				}
				_ = json.Unmarshal(rawP, &p)
				if p.Buttons > 0 {
					lastMouseButtons.Store(int32(p.Buttons))
				}
			case "Runtime.evaluate":
				rawP, _ := json.Marshal(req.Params)
				var p struct {
					Expression string `json:"expression"`
				}
				_ = json.Unmarshal(rawP, &p)
				if strings.Contains(p.Expression, "document.readyState") {
					res = map[string]any{"result": map[string]any{"type": "string", "value": "complete"}}
				} else if strings.Contains(p.Expression, "scroll_x") {
					res = map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{
						"url": "https://example.com/", "title": "Example",
						"scroll_x": 0, "scroll_y": 0, "inner_width": 1280, "inner_height": 720,
					}}}
				} else {
					res = map[string]any{"result": map[string]any{"type": "string", "value": "eval-ok"}}
				}
			}
			rawRes, _ := json.Marshal(res)
			resp, _ := json.Marshal(cdpEnvelope{ID: req.ID, SessionID: req.SessionID, Result: rawRes})
			_ = ws.Write(ctx, websocket.MessageText, resp)
		}
	}))
	defer srv.Close()

	mgr := NewManager(t.TempDir(), "run_w3", nil, nil, nil, nil)
	defer mgr.Close()
	cfg := DefaultConfig()
	cfg.Mode = ModeAttachCDP
	cfg.AttachURL = srv.URL
	mgr.UpdateConfig(cfg)

	ctx := context.Background()
	tool := mgr.SessionTool("sess_w3", t.TempDir())
	if res, err := tool.Execute(ctx, "", json.RawMessage(`{"action":"open","url":"https://example.com/"}`), nil); err != nil || res.IsError {
		t.Fatalf("open failed: err=%v out=%s", err, res.Output)
	}
	tabID := mgr.listTabs("sess_w3")[0].TabID

	// 1. Takeover pauses Agent actions until Handback.
	if _, err := mgr.HandleControl(ctx, ControlRequest{SessionID: "sess_w3", TabID: tabID, Action: "takeover"}); err != nil {
		t.Fatalf("takeover failed: %v", err)
	}

	agentDone := make(chan bool, 1)
	go func() {
		res, err := tool.Execute(ctx, "", json.RawMessage(`{"action":"eval","expression":"1+1"}`), nil)
		agentDone <- (err == nil && !res.IsError && strings.Contains(res.Output, "eval-ok"))
	}()

	select {
	case <-agentDone:
		t.Fatalf("Agent eval should have blocked while humanControl is active")
	case <-time.After(120 * time.Millisecond):
		// Expected: blocked while human is in control.
	}

	if _, err := mgr.HandleControl(ctx, ControlRequest{SessionID: "sess_w3", TabID: tabID, Action: "handback"}); err != nil {
		t.Fatalf("handback failed: %v", err)
	}
	select {
	case ok := <-agentDone:
		if !ok {
			t.Fatalf("Agent eval failed after handback")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("Agent eval did not resume after handback")
	}

	// 2. Viewport DPR=2, Stop loading, Diagnostics, IME text input & drag buttons bitmask
	if _, err := mgr.HandleControl(ctx, ControlRequest{
		SessionID: "sess_w3", TabID: tabID, Action: "set_viewport", Width: 1440, Height: 900, DeviceScale: 2,
	}); err != nil {
		t.Fatalf("set_viewport with DPR=2 failed: %v", err)
	}
	if lastDPR.Load() != 2 {
		t.Fatalf("expected deviceScaleFactor=2, got %d", lastDPR.Load())
	}

	if _, err := mgr.HandleControl(ctx, ControlRequest{SessionID: "sess_w3", TabID: tabID, Action: "stop"}); err != nil {
		t.Fatalf("stop failed: %v", err)
	}
	if stopLoadingCalls.Load() != 1 {
		t.Fatalf("expected Page.stopLoading call, got %d", stopLoadingCalls.Load())
	}

	diagSt, err := mgr.HandleControl(ctx, ControlRequest{SessionID: "sess_w3", TabID: tabID, Action: "get_diagnostics"})
	if err != nil || diagSt.Diagnostics == nil || diagSt.Diagnostics.TabID != tabID {
		t.Fatalf("expected diagnostics payload for tab %s, got err=%v diag=%+v", tabID, err, diagSt.Diagnostics)
	}

	if err := mgr.HandleInput(ctx, InputEvent{SessionID: "sess_w3", TabID: tabID, Kind: "text", Text: "你好世界"}); err != nil {
		t.Fatalf("IME text input failed: %v", err)
	}
	if err := mgr.HandleInput(ctx, InputEvent{SessionID: "sess_w3", TabID: tabID, Kind: "mouse", Type: "mouseMoved", X: 50, Y: 60, Button: "left", Buttons: 1}); err != nil {
		t.Fatalf("drag mouseMoved input failed: %v", err)
	}
	insertedTextsMu.Lock()
	gotTexts := append([]string(nil), insertedTexts...)
	insertedTextsMu.Unlock()
	if len(gotTexts) != 1 || gotTexts[0] != "你好世界" {
		t.Fatalf("expected IME text to reach Input.insertText, got %v", gotTexts)
	}
	if lastMouseButtons.Load() != 1 {
		t.Fatalf("expected mouseMoved buttons=1, got %d", lastMouseButtons.Load())
	}
}

func TestBridgeServerAuthOriginAndExtensionToolEnforcement(t *testing.T) {
	const token = "nex-bridge-test-token-abcdef123456"
	srv, err := NewBridgeServerWithToken("127.0.0.1:0", token)
	if err != nil {
		t.Fatalf("NewBridgeServerWithToken: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Rejects arbitrary webpage Origin even with valid token (prevents drive-by localhost hijacking).
	_, resp, err := websocket.Dial(ctx, "ws://"+srv.Addr()+"/ws/bridge?token="+token, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": []string{"https://evil.example.com"}},
	})
	if err == nil || (resp != nil && resp.StatusCode != http.StatusForbidden) {
		t.Fatalf("expected 403 Forbidden for webpage Origin, got err=%v resp=%v", err, resp)
	}

	// 2. Rejects extension Origin with wrong token.
	_, resp, err = websocket.Dial(ctx, "ws://"+srv.Addr()+"/ws/bridge?token=wrong", &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": []string{"chrome-extension://abcdefghijklmnop"}},
	})
	if err == nil || (resp != nil && resp.StatusCode != http.StatusUnauthorized) {
		t.Fatalf("expected 401 Unauthorized for wrong token, got err=%v resp=%v", err, resp)
	}

	// 3. Accepts extension Origin with valid token.
	conn, _, err := websocket.Dial(ctx, "ws://"+srv.Addr()+"/ws/bridge?token="+token, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": []string{"chrome-extension://abcdefghijklmnop"}},
	})
	if err != nil {
		t.Fatalf("expected valid extension dial to succeed: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"hello"}`))

	deadline := time.Now().Add(2 * time.Second)
	for !srv.Connected() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	go func() {
		for {
			_, data, rErr := conn.Read(ctx)
			if rErr != nil {
				return
			}
			var req bridgeRequest
			if json.Unmarshal(data, &req) != nil {
				continue
			}
			var payload json.RawMessage
			switch req.Action {
			case "screenshot":
				payload = json.RawMessage(`{"data_url":"data:image/png;base64,iVBORw0KGgo=","url":"https://app.example.com"}`)
			case "snapshot":
				payload = json.RawMessage(`{"title":"App","elements":[]}`)
			default:
				payload = json.RawMessage(`{"ok":true}`)
			}
			raw, _ := json.Marshal(bridgeResponse{ID: req.ID, OK: true, Data: payload})
			_ = conn.Write(ctx, websocket.MessageText, raw)
		}
	}()

	mgr := NewManager(t.TempDir(), "run_ext", nil, nil, nil, nil)
	defer mgr.Close()
	cfg := DefaultConfig()
	cfg.Mode = ModeExtensionBridge
	cfg.BlockedDomains = []string{"blocked.example.com"}
	mgr.UpdateConfig(cfg)
	mgr.mu.Lock()
	mgr.bridge = srv
	mgr.mu.Unlock()

	if p := mgr.Probe(ctx); p.Status != "ready" {
		t.Fatalf("expected extension_bridge Probe status=ready, got %+v", p)
	}

	tool := mgr.SessionTool("sess_ext", t.TempDir())

	// Blocked domain must NOT bypass ValidateNavigationURL in extension_bridge mode.
	badNav, _ := tool.Execute(ctx, "", json.RawMessage(`{"action":"open","url":"https://blocked.example.com/"}`), nil)
	if !badNav.IsError || !strings.Contains(badNav.Output, "navigation_blocked") {
		t.Fatalf("expected navigation_blocked in extension_bridge mode, got: %s", badNav.Output)
	}

	// Screenshot must emit ExtraBlocks BlockImage rather than raw base64 in Output.
	shotRes, err := tool.Execute(ctx, "", json.RawMessage(`{"action":"screenshot"}`), nil)
	if err != nil || shotRes.IsError || len(shotRes.ExtraBlocks) != 1 || shotRes.ExtraBlocks[0].Type != ai.BlockImage {
		t.Fatalf("expected screenshot ExtraBlocks BlockImage, got err=%v res=%+v", err, shotRes)
	}
	if strings.Contains(shotRes.Output, "iVBORw0KGgo=") {
		t.Fatalf("base64 screenshot must not be dumped into text output: %s", shotRes.Output)
	}

	// Snapshot must be wrapped in UNTRUSTED_PAGE_CONTENT.
	snapRes, err := tool.Execute(ctx, "", json.RawMessage(`{"action":"snapshot"}`), nil)
	if err != nil || snapRes.IsError || !strings.Contains(snapRes.Output, "[UNTRUSTED_PAGE_CONTENT") {
		t.Fatalf("expected snapshot to be untrusted-wrapped, got: %s", snapRes.Output)
	}
}

func TestWebMCPToolsInCompactSnapshot(t *testing.T) {
	snap := Snapshot{
		URL:         "https://shop.example.com",
		Title:       "Shop",
		Viewport:    Viewport{Width: 1280, Height: 720},
		WebMCPTools: []string{"search_products", "add_to_cart"},
	}
	out := FormatCompactSnapshot(snap)
	if !strings.Contains(out, "WebMCP tools: search_products, add_to_cart") {
		t.Fatalf("expected WebMCP tools line in compact snapshot, got:\n%s", out)
	}
}
