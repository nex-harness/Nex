package display

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestSelectCodecPriority(t *testing.T) {
	caps := []CodecCapability{
		{Codec: "h264", Accel: "hardware", Encoder: "videotoolbox"},
		{Codec: "h265", Accel: "hardware", Encoder: "videotoolbox"},
		{Codec: "av1", Accel: "software", Encoder: "svt-av1"},
	}
	if got := SelectCodec(caps, "auto", "a=rtpmap:96 H265/90000\na=rtpmap:102 H264/90000"); got != "h265" {
		t.Fatalf("expected hardware h265, got %s", got)
	}
	if got := SelectCodec(caps, "auto", "a=rtpmap:102 H264/90000"); got != "h264" {
		t.Fatalf("expected h264 fallback when client lacks h265, got %s", got)
	}
	if got := SelectCodec(caps, "av1", "a=rtpmap:45 AV1/90000"); got != "av1" {
		t.Fatalf("expected explicit preference av1, got %s", got)
	}
}

func TestCanonicalIPCProtocolAndWebRTCNegotiation(t *testing.T) {
	sockPath := fmt.Sprintf("/tmp/nex-disp-test-%d.sock", time.Now().UnixNano())
	t.Cleanup(func() { _ = os.Remove(sockPath) })

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer ln.Close()

	var mu sync.Mutex
	gotForceIDR := false
	var lastMouse MousePacket
	var lastInit InitParams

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
				var p InitParams
				_ = json.Unmarshal(f.Payload, &p)
				mu.Lock()
				lastInit = p
				mu.Unlock()
				_ = WriteIPCJSON(conn, MsgReady, 0, map[string]any{
					"version":        "0.1.0",
					"backend":        "macos_sck",
					"has_gpu":        true,
					"codec":          "h264",
					"codec_tier":     "hardware",
					"encoder_name":   "videotoolbox_h264",
					"logical_width":  1512,
					"logical_height": 982,
					"scale_factor":   2.0,
					"codecs": []CodecCapability{
						{Codec: "h264", Accel: "hardware", Encoder: "videotoolbox"},
						{Codec: "h265", Accel: "hardware", Encoder: "videotoolbox"},
					},
					"displays": []DisplayInfo{
						{ID: "1", Name: "Built-in", Width: 1512, Height: 982, ScaleFactor: 2.0, Primary: true},
						{ID: "2", Name: "Studio Display", Width: 2560, Height: 1440, ScaleFactor: 2.0, Primary: false},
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
				payload := EncodeSnapshotResp(req.ReqID, SnapshotResult{
					Format:        "png",
					Width:         1512,
					Height:        982,
					LogicalWidth:  1512,
					LogicalHeight: 982,
					ScaleFactor:   2.0,
					Data:          []byte{0x89, 'P', 'N', 'G'},
				})
				_ = WriteIPCFrame(conn, MsgSnapshotResp, 0, payload)
			case MsgInputMouse:
				mp, decErr := DecodeMousePacket(f.Payload)
				if decErr == nil {
					mu.Lock()
					lastMouse = mp
					mu.Unlock()
				}
			case MsgForceIDR:
				mu.Lock()
				gotForceIDR = true
				mu.Unlock()
			}
		}
	}()

	mgr := NewManager("run_test", nil, nil, nil, nil)
	defer mgr.Close()
	mgr.SetSocketPath(sockPath)

	ctx := context.Background()
	probe := mgr.Probe(ctx)
	if !probe.Installed || !probe.HasGPU || probe.Backend != "macos_sck" || len(probe.Codecs) != 2 {
		t.Fatalf("unexpected probe result: %+v", probe)
	}

	snap, err := mgr.Snapshot(ctx, "sess_1", "1", "png")
	if err != nil || snap.Format != "png" || snap.LogicalWidth != 1512 || snap.ScaleFactor != 2.0 {
		t.Fatalf("unexpected snapshot: err=%v snap=%+v", err, snap)
	}

	// Normalized input mapping (20-byte packed INPUT_MOUSE)
	if err := mgr.HandleInput(ctx, InputEvent{
		SessionID:  "sess_1",
		Kind:       "mouse",
		Type:       "move",
		NormX:      0.5,
		NormY:      0.25,
		Normalized: true,
	}); err != nil {
		t.Fatalf("handle input: %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	gotMouse := lastMouse
	mu.Unlock()
	if gotMouse.EventType != MouseMove || gotMouse.XNorm != 0.5 || gotMouse.YNorm != 0.25 {
		t.Fatalf("unexpected packed mouse packet: %+v", gotMouse)
	}

	// WebRTC offer/answer handshake using real pion client PeerConnection
	clientPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("client pc: %v", err)
	}
	defer clientPC.Close()
	if _, err := clientPC.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatalf("add transceiver: %v", err)
	}
	if _, err := clientPC.CreateDataChannel("nex-input", nil); err != nil {
		t.Fatalf("create dc: %v", err)
	}
	offer, err := clientPC.CreateOffer(nil)
	if err != nil {
		t.Fatalf("create offer: %v", err)
	}
	_ = clientPC.SetLocalDescription(offer)

	st := mgr.StartSession(ctx, SessionStartRequest{SessionID: "sess_1", StreamID: "disp_sess_1", TargetKind: TargetDesktop})
	if st.Transport != TransportWebRTC {
		t.Fatalf("expected webrtc transport, got %s", st.Transport)
	}
	ans, err := mgr.HandleWebRTCOffer(ctx, WebRTCOfferPayload{
		SessionID: "sess_1",
		StreamID:  "disp_sess_1",
		SDP:       offer.SDP,
	})
	if err != nil || ans.SDP == "" {
		t.Fatalf("handle offer failed: err=%v ans=%+v", err, ans)
	}
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	idr := gotForceIDR
	mu.Unlock()
	if !idr {
		t.Fatalf("expected MsgForceIDR sent to nex-display")
	}

	// Dynamic monitor, resolution, and FPS switch via UpdateSession
	upd, err := mgr.UpdateSession(ctx, SessionUpdateRequest{
		SessionID: "sess_1",
		StreamID:  "disp_sess_1",
		DisplayID: "2",
		Width:     1920,
		Height:    1080,
		MaxFPS:    60,
	})
	if err != nil {
		t.Fatalf("update session failed: %v", err)
	}
	if upd.DisplayID != "2" || upd.Width != 1920 || upd.Height != 1080 || upd.FPS != 60 || len(upd.Displays) != 2 {
		t.Fatalf("unexpected updated session state: %+v", upd)
	}
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	gotInit := lastInit
	mu.Unlock()
	if gotInit.DisplayID != "2" || gotInit.Width != 1920 || gotInit.Height != 1080 || gotInit.MaxFPS != 60 {
		t.Fatalf("expected updated INIT sent to nex-display, got %+v", gotInit)
	}
}

func TestReleaseAssetName(t *testing.T) {
	cases := []struct {
		goos, goarch, want string
	}{
		{"darwin", "arm64", "NexDisplay-darwin-universal.app.zip"},
		{"darwin", "amd64", "NexDisplay-darwin-universal.app.zip"},
		{"linux", "amd64", "nex-display-linux-amd64"},
		{"linux", "arm64", "nex-display-linux-arm64"},
		{"windows", "amd64", "nex-display-windows-amd64.exe"},
		{"freebsd", "amd64", ""},
	}
	for _, tc := range cases {
		if got := releaseAssetName(tc.goos, tc.goarch); got != tc.want {
			t.Fatalf("releaseAssetName(%q, %q) = %q, want %q", tc.goos, tc.goarch, got, tc.want)
		}
	}
}
