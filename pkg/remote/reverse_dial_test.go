package remote

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestReverseDial_EndToEnd_HTTP_WS_LargePayload_AndSecurity(t *testing.T) {
	serverID, err := GenerateIdentity("test-server")
	if err != nil {
		t.Fatalf("gen server identity: %v", err)
	}
	runnerID, err := GenerateIdentity("test-runner")
	if err != nil {
		t.Fatalf("gen runner identity: %v", err)
	}
	evilID, err := GenerateIdentity("evil-host")
	if err != nil {
		t.Fatalf("gen evil identity: %v", err)
	}

	const sharedToken = "secret-pairing-token-21"

	// Runner-side loopback proxy + TLS listener
	proxy, err := NewReverseLoopbackProxy(runnerID, ReverseLoopbackOptions{
		RunnerID:         "run_isolated_1",
		ExpectedServerFP: serverID.Fingerprint,
		ExpectedToken:    sharedToken,
	})
	if err != nil {
		t.Fatalf("NewReverseLoopbackProxy: %v", err)
	}
	defer proxy.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	listenCtx, listenCancel := context.WithCancel(context.Background())
	defer listenCancel()
	go func() {
		_ = proxy.ServeListener(listenCtx, ln, nil)
	}()

	// Server-side HTTP + WebSocket handler verifying PeerInfo injection
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		peer, ok := PeerFromContext(r.Context())
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":        true,
			"has_peer":  ok,
			"transport": peer.Transport,
			"device_id": peer.DeviceID,
			"pubkey_fp": peer.PubKeyFP,
		})
	})
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	})
	mux.HandleFunc("/ws/runner", func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer ws.Close(websocket.StatusNormalClosure, "done")
		ws.SetReadLimit(8 * 1024 * 1024)
		for {
			mt, data, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			if err := ws.Write(r.Context(), mt, data); err != nil {
				return
			}
		}
	})

	// 1. Negative test: wrong server identity (fingerprint mismatch) is rejected at TLS handshake.
	err = DialReverseRunnerTunnel(context.Background(), ReverseDialOptions{
		DialAddr:         ln.Addr().String(),
		ExpectedRunnerFP: runnerID.Fingerprint,
		Token:            sharedToken,
		ServerIdentity:   evilID,
		Handler:          mux,
		TargetID:         "rdt_evil",
	})
	if err == nil {
		t.Fatalf("expected error when dialing with untrusted server certificate")
	}

	// 2. Negative test: wrong token is rejected at handshake.
	err = DialReverseRunnerTunnel(context.Background(), ReverseDialOptions{
		DialAddr:         ln.Addr().String(),
		ExpectedRunnerFP: runnerID.Fingerprint,
		Token:            "wrong-token",
		ServerIdentity:   serverID,
		Handler:          mux,
		TargetID:         "rdt_wrongtok",
	})
	if err == nil || !strings.Contains(err.Error(), "unauthorized") {
		t.Fatalf("expected unauthorized token error, got: %v", err)
	}

	// 3. Negative test: Server pins wrong expected runner fingerprint -> rejected at TLS handshake.
	err = DialReverseRunnerTunnel(context.Background(), ReverseDialOptions{
		DialAddr:         ln.Addr().String(),
		ExpectedRunnerFP: evilID.Fingerprint,
		Token:            sharedToken,
		ServerIdentity:   serverID,
		Handler:          mux,
		TargetID:         "rdt_wrongfp",
	})
	if err == nil || !strings.Contains(err.Error(), "fingerprint mismatch") {
		t.Fatalf("expected runner fingerprint mismatch error, got: %v", err)
	}

	// 4. Positive test: valid server identity + token establishes reverse tunnel.
	dialCtx, dialCancel := context.WithCancel(context.Background())
	defer dialCancel()
	connectedCh := make(chan ReverseTunnelMeta, 1)
	dialDone := make(chan error, 1)
	go func() {
		dialDone <- DialReverseRunnerTunnel(dialCtx, ReverseDialOptions{
			DialAddr:         ln.Addr().String(),
			ExpectedRunnerFP: runnerID.Fingerprint,
			Token:            sharedToken,
			ServerIdentity:   serverID,
			Handler:          mux,
			TargetID:         "rdt_1",
			OnConnected: func(meta ReverseTunnelMeta) {
				connectedCh <- meta
			},
		})
	}()

	select {
	case meta := <-connectedCh:
		if meta.RunnerID != "run_isolated_1" || meta.RunnerFP != runnerID.Fingerprint {
			t.Fatalf("unexpected tunnel meta: %+v", meta)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for reverse tunnel OnConnected")
	}

	select {
	case <-proxy.ReadySignal():
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for proxy ReadySignal")
	}

	// 4a. HTTP request through loopback proxy verifies PeerInfo injection.
	resp, err := http.Get(proxy.LocalURL() + "/api/v1/health")
	if err != nil {
		t.Fatalf("GET /api/v1/health through reverse proxy: %v", err)
	}
	var health map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&health)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || health["transport"] != "reverse_dial" || health["device_id"] != "rdt_1" || health["pubkey_fp"] != runnerID.Fingerprint {
		t.Fatalf("unexpected health response: status=%d body=%+v", resp.StatusCode, health)
	}

	// 4b. Concurrent HTTP large payloads + WebSocket binary frames (simulating 0x10/0x11 video frames).
	var wg sync.WaitGroup
	errCh := make(chan error, 8)

	// WebSocket binary echo (1 MiB frame)
	wg.Add(1)
	go func() {
		defer wg.Done()
		wsCtx, wsCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer wsCancel()
		ws, _, err := websocket.Dial(wsCtx, proxy.LocalWSURL(), nil)
		if err != nil {
			errCh <- err
			return
		}
		defer ws.Close(websocket.StatusNormalClosure, "done")
		ws.SetReadLimit(8 * 1024 * 1024)

		frame := make([]byte, 1024*1024)
		frame[0] = 0x11 // MJPEG fallback magic byte
		_, _ = rand.Read(frame[1:])
		if err := ws.Write(wsCtx, websocket.MessageBinary, frame); err != nil {
			errCh <- err
			return
		}
		mt, got, err := ws.Read(wsCtx)
		if err != nil {
			errCh <- err
			return
		}
		if mt != websocket.MessageBinary || !bytes.Equal(got, frame) {
			errCh <- io.ErrUnexpectedEOF
			return
		}
	}()

	// 4 concurrent 512 KiB HTTP echo streams
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			payload := make([]byte, 512*1024)
			_, _ = rand.Read(payload)
			r, err := http.Post(proxy.LocalURL()+"/echo", "application/octet-stream", bytes.NewReader(payload))
			if err != nil {
				errCh <- err
				return
			}
			got, _ := io.ReadAll(r.Body)
			_ = r.Body.Close()
			if r.StatusCode != http.StatusOK || !bytes.Equal(got, payload) {
				errCh <- io.ErrShortBuffer
			}
		}()
	}

	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent reverse tunnel error: %v", e)
	}

	dialCancel()
	select {
	case dErr := <-dialDone:
		if dErr != nil {
			t.Fatalf("DialReverseRunnerTunnel returned error on clean cancel: %v", dErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("DialReverseRunnerTunnel did not exit on context cancel")
	}
}
