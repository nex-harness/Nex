package display

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"
)

func TestFetchLatestVersion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ok/latest.json" {
			_, _ = w.Write([]byte(`{"version":"0.1.1","tag":"v0.1.1"}`))
			return
		}
		if r.URL.Path == "/tagonly/latest.json" {
			_, _ = w.Write([]byte(`{"tag":"v0.2.3"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	mgr := NewManager("run_test", nil, nil, nil, nil)
	defer mgr.Close()

	if got := mgr.FetchLatestVersion(context.Background(), srv.URL+"/ok"); got != "0.1.1" {
		t.Fatalf("FetchLatestVersion(ok) = %q, want 0.1.1", got)
	}
	if got := mgr.FetchLatestVersion(context.Background(), srv.URL+"/tagonly"); got != "0.2.3" {
		t.Fatalf("FetchLatestVersion(tagonly) = %q, want 0.2.3", got)
	}
	if got := mgr.FetchLatestVersion(context.Background(), srv.URL+"/missing"); got != "" {
		t.Fatalf("FetchLatestVersion(missing) = %q, want empty", got)
	}
}

func TestUpdateSessionSwitchesToMJPEGFallback(t *testing.T) {
	sockPath := fmt.Sprintf("/tmp/nex-disp-mjpeg-test-%d.sock", time.Now().UnixNano())
	t.Cleanup(func() { _ = os.Remove(sockPath) })

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer ln.Close()

	var mu sync.Mutex
	snapReqs := 0

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			f, err := ReadIPCFrame(conn)
			if err != nil {
				return
			}
			switch f.Type {
			case MsgInit:
				_ = WriteIPCJSON(conn, MsgReady, 0, map[string]any{
					"version": "0.1.1",
					"backend": "windows_gdi",
					"codecs": []CodecCapability{
						{Codec: "h264", Accel: "software", Encoder: "openh264"},
					},
					"displays": []DisplayInfo{
						{ID: "display-0", Name: "DISPLAY1", Width: 1920, Height: 1080, Primary: true},
					},
					"permissions": map[string]bool{
						"screen_capture":  true,
						"input_injection": true,
					},
				})
			case MsgSnapshotReq:
				var req struct {
					ReqID uint32 `json:"req_id"`
				}
				_ = json.Unmarshal(f.Payload, &req)
				mu.Lock()
				snapReqs++
				mu.Unlock()
				payload := EncodeSnapshotResp(req.ReqID, SnapshotResult{
					Format:        "png",
					Width:         1280,
					Height:        720,
					LogicalWidth:  1920,
					LogicalHeight: 1080,
					ScaleFactor:   1.0,
					Data:          []byte{0x89, 'P', 'N', 'G'},
				})
				_ = WriteIPCFrame(conn, MsgSnapshotResp, 0, payload)
			}
		}
	}()

	var framesMu sync.Mutex
	var frameCount int
	mgr := NewManager("run_test", nil, nil, nil, func(_ []byte) error {
		framesMu.Lock()
		frameCount++
		framesMu.Unlock()
		return nil
	})
	defer mgr.Close()
	mgr.SetSocketPath(sockPath)

	cfg := mgr.Config()
	cfg.FallbackStreamFPS = 20
	mgr.UpdateConfig(cfg)

	ctx := context.Background()
	st := mgr.StartSession(ctx, SessionStartRequest{SessionID: "sess_mjpeg", StreamID: "disp_sess_mjpeg"})
	if st.Transport != TransportWebRTC {
		t.Fatalf("expected initial webrtc transport, got %s", st.Transport)
	}

	upd, err := mgr.UpdateSession(ctx, SessionUpdateRequest{
		SessionID: "sess_mjpeg",
		StreamID:  "disp_sess_mjpeg",
		Transport: TransportMJPEGFallback,
	})
	if err != nil {
		t.Fatalf("UpdateSession fallback failed: %v", err)
	}
	if upd.Transport != TransportMJPEGFallback {
		t.Fatalf("expected mjpeg_fallback transport, got %s", upd.Transport)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		framesMu.Lock()
		fc := frameCount
		framesMu.Unlock()
		if fc > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	framesMu.Lock()
	fc := frameCount
	framesMu.Unlock()
	if fc == 0 {
		t.Fatalf("expected MJPEG binary frames emitted after switching transport to mjpeg_fallback")
	}
}
