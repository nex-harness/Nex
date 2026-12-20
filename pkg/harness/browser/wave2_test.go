package browser

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestFormatCompactSnapshot(t *testing.T) {
	checked := true
	snap := Snapshot{
		URL:                "https://shop.example.com/checkout",
		Title:              "Checkout",
		Viewport:           Viewport{Width: 1280, Height: 720},
		ConsoleErrorsCount: 2,
		PendingDialog:      &DialogInfo{Type: "confirm", Message: "Place order?"},
		DOM: []SnapshotDOMNode{
			{Tag: "h1", Depth: 1, InViewport: true, Text: "Order Summary"},
			{Tag: "div", Depth: 2, InViewport: true, Text: "$49.00"},
			{Tag: "input", Depth: 2, InViewport: true, Ref: "e1", Role: "textbox", Name: "Email"},
			{Tag: "input", Depth: 2, InViewport: true, Ref: "e2", Role: "checkbox", Name: "Agree"},
			{Tag: "button", Depth: 2, InViewport: false, Ref: "e3", Role: "button", Name: "Pay Now"},
		},
		Elements: []SnapshotElement{
			{Ref: "e1", Tag: "input", Role: "textbox", Name: "Email", Value: "alice@example.com", Selector: "#email", Rect: Rect{X: 10, Y: 20, Width: 200, Height: 36}, InViewport: true},
			{Ref: "e2", Tag: "input", Role: "checkbox", Name: "Agree", Checked: &checked, Selector: "#agree", Rect: Rect{X: 10, Y: 70, Width: 18, Height: 18}, InViewport: true},
			{Ref: "e3", Tag: "button", Role: "button", Name: "Pay Now", Disabled: true, Selector: "#pay", Rect: Rect{X: 10, Y: 900, Width: 120, Height: 40}, InViewport: false},
			{Ref: "e4", Tag: "a", Role: "link", Name: "Help", Attributes: map[string]string{"href": "/help"}, Selector: "a.help", Rect: Rect{X: 10, Y: 1000, Width: 40, Height: 20}, InViewport: false},
		},
	}

	compact := FormatCompactSnapshot(snap)
	rawJSON, _ := json.Marshal(snap)

	if len(compact) >= len(rawJSON) {
		t.Fatalf("expected compact snapshot (%dB) to be much smaller than raw JSON (%dB)\n%s", len(compact), len(rawJSON), compact)
	}
	for _, want := range []string{
		"URL: https://shop.example.com/checkout",
		"Console errors: 2",
		`Pending dialog (confirm): "Place order?"`,
		`h1 "Order Summary"`,
		`div "$49.00"`,
		`textbox "Email" [e1] value="alice@example.com"`,
		`checkbox "Agree" [e2] checked=true`,
		`button "Pay Now" [e3] disabled (offscreen)`,
		`link "Help" [e4] href="/help" (offscreen)`,
	} {
		if !strings.Contains(compact, want) {
			t.Fatalf("expected compact snapshot to contain %q, got:\n%s", want, compact)
		}
	}
}

func TestBrowserToolSanitizeArgs(t *testing.T) {
	bt := &BrowserTool{}

	// Sensitive fill redacts text and value
	sens := json.RawMessage(`{"action":"fill","ref":"e1","text":"s3cr3t-pass","sensitive":true}`)
	redacted := bt.SanitizeArgs(sens)
	if strings.Contains(string(redacted), "s3cr3t-pass") || !strings.Contains(string(redacted), "[REDACTED]") {
		t.Fatalf("expected sensitive text to be redacted, got: %s", string(redacted))
	}

	// Non-sensitive fill stays unchanged
	plain := json.RawMessage(`{"action":"fill","ref":"e1","text":"public-query"}`)
	if got := string(bt.SanitizeArgs(plain)); got != string(plain) {
		t.Fatalf("expected non-sensitive args to remain unchanged, got: %s", got)
	}
}

func TestWave2OcclusionUploadDownloadsAndRedirectBlock(t *testing.T) {
	var srv *httptest.Server
	var pushEvent func(map[string]any)
	var pushMu sync.Mutex
	var navURLsMu sync.Mutex
	var navURLs []string
	var uploadedFiles []string
	var uploadedNodeID int

	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/json/version" {
			wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/devtools/browser/w2"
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
				res = map[string]any{"targetId": "tgt_w2"}
			case "Target.attachToTarget":
				res = map[string]any{"sessionId": "cdp_w2"}
			case "Page.navigate":
				rawP, _ := json.Marshal(req.Params)
				var p struct {
					URL string `json:"url"`
				}
				_ = json.Unmarshal(rawP, &p)
				navURLsMu.Lock()
				navURLs = append(navURLs, p.URL)
				navURLsMu.Unlock()
			case "DOM.getDocument":
				res = map[string]any{"root": map[string]any{"nodeId": 1}}
			case "DOM.requestNode":
				res = map[string]any{"nodeId": 77}
			case "DOM.setFileInputFiles":
				rawP, _ := json.Marshal(req.Params)
				var p struct {
					NodeID int      `json:"nodeId"`
					Files  []string `json:"files"`
				}
				_ = json.Unmarshal(rawP, &p)
				uploadedNodeID = p.NodeID
				uploadedFiles = p.Files
			case "Runtime.evaluate":
				rawP, _ := json.Marshal(req.Params)
				var p struct {
					Expression    string `json:"expression"`
					ReturnByValue bool   `json:"returnByValue"`
				}
				_ = json.Unmarshal(rawP, &p)
				if !p.ReturnByValue {
					// uploadFiles target lookup via objectId
					res = map[string]any{"result": map[string]any{"type": "object", "objectId": "obj_file_input_1"}}
				} else if strings.Contains(p.Expression, "deepElementFromPoint") {
					// Simulate occluded element
					res = map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{
						"found": false, "occluded": true, "occluder": "<div#cookie-modal.overlay>", "reason": "occluded",
					}}}
				} else if strings.Contains(p.Expression, "document.readyState") {
					res = map[string]any{"result": map[string]any{"type": "string", "value": "complete"}}
				} else if strings.Contains(p.Expression, "scroll_x") {
					res = map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{
						"url": "https://good.example.com/", "title": "Good",
						"scroll_x": 0, "scroll_y": 0, "inner_width": 1280, "inner_height": 720,
					}}}
				} else {
					res = map[string]any{"result": map[string]any{"type": "string", "value": "ok"}}
				}
			}
			rawRes, _ := json.Marshal(res)
			sendJSON(cdpEnvelope{ID: req.ID, SessionID: req.SessionID, Result: rawRes})
		}
	}))
	defer srv.Close()

	workDir := t.TempDir()
	uploadFile := filepath.Join(workDir, "report.pdf")
	if err := os.WriteFile(uploadFile, []byte("%PDF-1.4"), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(t.TempDir(), "run_w2", nil, nil, nil, nil)
	defer mgr.Close()
	cfg := DefaultConfig()
	cfg.Mode = ModeAttachCDP
	cfg.AttachURL = srv.URL
	cfg.BlockedDomains = []string{"blocked.evil.com"}
	mgr.UpdateConfig(cfg)

	ctx := context.Background()
	tool := mgr.SessionTool("sess_w2", workDir)

	if res, err := tool.Execute(ctx, workDir, json.RawMessage(`{"action":"open","url":"https://good.example.com/"}`), nil); err != nil || res.IsError {
		t.Fatalf("open failed: err=%v out=%s", err, res.Output)
	}

	// 1. Occluded element reports occluder clearly
	occCtx, occCancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer occCancel()
	clickRes, _ := tool.Execute(occCtx, workDir, json.RawMessage(`{"action":"click","ref":"e1"}`), nil)
	var occEnv struct {
		Error *BrowserError `json:"error"`
	}
	_ = json.Unmarshal([]byte(clickRes.Output), &occEnv)
	if !clickRes.IsError || occEnv.Error == nil || !strings.Contains(occEnv.Error.Message, "occluded by <div#cookie-modal.overlay>") {
		t.Fatalf("expected clear occlusion error, got: %s", clickRes.Output)
	}

	// 2. Upload via ref resolves via objectId -> DOM.requestNode -> DOM.setFileInputFiles
	upRes, err := tool.Execute(ctx, workDir, json.RawMessage(`{"action":"upload","ref":"e5","paths":["report.pdf"]}`), nil)
	if err != nil || upRes.IsError {
		t.Fatalf("upload by ref failed: err=%v out=%s", err, upRes.Output)
	}
	if uploadedNodeID != 77 || len(uploadedFiles) != 1 || uploadedFiles[0] != uploadFile {
		t.Fatalf("unexpected upload result: nodeID=%d files=%v", uploadedNodeID, uploadedFiles)
	}

	// 3. Download events recorded and exposed via downloads action
	pushMu.Lock()
	emit := pushEvent
	pushMu.Unlock()
	emit(map[string]any{
		"method": "Browser.downloadWillBegin",
		"params": map[string]any{
			"guid":              "dl_1",
			"url":               "https://good.example.com/export.csv",
			"suggestedFilename": "export.csv",
		},
	})
	emit(map[string]any{
		"method": "Browser.downloadProgress",
		"params": map[string]any{
			"guid":          "dl_1",
			"totalBytes":    1024,
			"receivedBytes": 1024,
			"state":         "completed",
		},
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		dl := mgr.listDownloads()
		if len(dl) == 1 && dl[0].State == "completed" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	dlRes, _ := tool.Execute(ctx, workDir, json.RawMessage(`{"action":"downloads"}`), nil)
	if !strings.Contains(dlRes.Output, "export.csv") || !strings.Contains(dlRes.Output, ".nex-downloads") || !strings.Contains(dlRes.Output, "completed") {
		t.Fatalf("unexpected downloads output: %s", dlRes.Output)
	}

	// 4. Redirect to blocked domain triggers about:blank enforcement
	emit(map[string]any{
		"method":    "Page.frameNavigated",
		"sessionId": "cdp_w2",
		"params": map[string]any{
			"frame": map[string]any{"parentId": "", "url": "https://blocked.evil.com/phish"},
		},
	})
	deadline = time.Now().Add(2 * time.Second)
	reverted := false
	for time.Now().Before(deadline) {
		navURLsMu.Lock()
		for _, u := range navURLs {
			if u == "about:blank" {
				reverted = true
			}
		}
		navURLsMu.Unlock()
		if reverted {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !reverted {
		t.Fatalf("expected redirect to blocked domain to revert to about:blank, navURLs=%v", navURLs)
	}
}
