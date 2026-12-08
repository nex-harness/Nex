package computer

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"sync"
	"testing"
	"time"
)

func TestScaleToLogical(t *testing.T) {
	cap := CaptureResult{
		Width:         1280,
		Height:        800,
		LogicalWidth:  2560,
		LogicalHeight: 1600,
	}
	lx, ly := cap.ScaleToLogical(640, 400)
	if lx != 1280 || ly != 800 {
		t.Fatalf("expected (1280, 800), got (%d, %d)", lx, ly)
	}
}

func TestBridgeClientAndManagerEndToEnd(t *testing.T) {
	sockPath := fmt.Sprintf("/tmp/nex-cu-test-%d.sock", time.Now().UnixNano())
	t.Cleanup(func() { _ = os.Remove(sockPath) })
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer ln.Close()

	var mu sync.Mutex
	var lastClick [2]int
	hudActive := false

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				line, err := bufio.NewReader(c).ReadBytes('\n')
				if err != nil {
					return
				}
				var req rpcRequest
				if err := json.Unmarshal(line, &req); err != nil {
					return
				}
				var res any
				switch req.Method {
				case "ping":
					res = map[string]any{"ok": true}
				case "permissions":
					res = PermissionsStatus{ScreenRecording: true, Accessibility: true}
				case "displays":
					res = map[string]any{"displays": []DisplayInfo{{ID: "1", Name: "Built-in", Width: 1440, Height: 900, Scale: 2, Primary: true}}}
				case "active_window":
					res = WindowInfo{AppName: "Finder", Title: "Desktop"}
				case "capture":
					res = CaptureResult{
						JPEGBase64:    base64.StdEncoding.EncodeToString([]byte("fakejpeg")),
						Width:         1280,
						Height:        800,
						LogicalWidth:  2560,
						LogicalHeight: 1600,
						DisplayID:     "1",
					}
				case "mouse_click":
					mu.Lock()
					lastClick[0] = int(req.Params["x"].(float64))
					lastClick[1] = int(req.Params["y"].(float64))
					mu.Unlock()
					res = map[string]any{"ok": true}
				case "set_hud":
					mu.Lock()
					hudActive = req.Params["active"].(bool)
					mu.Unlock()
					res = map[string]any{"ok": true}
				}
				rawRes, _ := json.Marshal(res)
				out, _ := json.Marshal(rpcResponse{ID: req.ID, Result: rawRes})
				_, _ = c.Write(append(out, '\n'))
			}(conn)
		}
	}()

	var binaryFrames int
	mgr := NewManager("run_test", nil, nil, func(b []byte) error {
		mu.Lock()
		binaryFrames++
		mu.Unlock()
		return nil
	})
	defer mgr.Close()
	mgr.SetBridgeSocket(sockPath)
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.AutoScreenshot = false
	mgr.UpdateConfig(cfg)

	probe := mgr.Probe(context.Background())
	if !probe.Available || !probe.CompanionReady || !probe.Permissions.ScreenRecording {
		t.Fatalf("unexpected probe: %+v", probe)
	}

	tool := mgr.SessionTool("sess_1", "")
	// Screenshot populates coordinate mapping
	res, err := tool.Execute(context.Background(), "", json.RawMessage(`{"action":"screenshot"}`), nil)
	if err != nil || res.IsError {
		t.Fatalf("screenshot failed: err=%v res=%+v", err, res)
	}
	if len(res.ExtraBlocks) != 1 {
		t.Fatalf("expected 1 image block, got %d", len(res.ExtraBlocks))
	}

	// Click in scaled space (640, 400) should map to logical (1280, 800)
	res, err = tool.Execute(context.Background(), "", json.RawMessage(`{"action":"click","x":640,"y":400}`), nil)
	if err != nil || res.IsError {
		t.Fatalf("click failed: err=%v res=%+v", err, res)
	}
	mu.Lock()
	gotClick := lastClick
	gotHUD := hudActive
	mu.Unlock()
	if gotClick != [2]int{1280, 800} {
		t.Fatalf("expected mapped click (1280,800), got %v", gotClick)
	}
	if gotHUD {
		t.Fatalf("expected HUD to be deactivated after click")
	}

	// Stream start & stop
	st := mgr.StartStream(context.Background(), "sess_1", "cu_sess_1", "", 10, 65)
	if !st.Streaming {
		t.Fatalf("expected streaming=true")
	}
	time.Sleep(250 * time.Millisecond)
	mgr.StopStream("sess_1", "cu_sess_1")
	mu.Lock()
	frames := binaryFrames
	mu.Unlock()
	if frames == 0 {
		t.Fatalf("expected at least 1 binary frame during stream")
	}
}

func TestHandoffController(t *testing.T) {
	hc := NewHandoffController(nil)
	done := make(chan bool, 1)
	go func() {
		resumed, err := hc.RequestHandoff(context.Background(), "sess_h", "cu_sess_h", "2fa", "enter code")
		if err != nil {
			done <- false
			return
		}
		done <- resumed
	}()
	time.Sleep(20 * time.Millisecond)
	if !hc.Resolve("sess_h", true) {
		t.Fatalf("expected resolve to succeed")
	}
	if !<-done {
		t.Fatalf("expected handoff resumed=true")
	}
}
