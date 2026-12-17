package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nex-harness/nex/pkg/protocol"
)

// fakeIdleServer performs the runner handshake, optionally pings once, then keeps
// the socket open without sending anything (simulating a black-holed connection
// that never delivers EOF/RST).
func fakeIdleServer(t *testing.T, ctx context.Context, pingOnce bool) (*httptest.Server, chan struct{}) {
	t.Helper()
	conns := make(chan struct{}, 8)
	upgrader := websocket.AcceptOptions{InsecureSkipVerify: true}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &upgrader)
		if err != nil {
			return
		}
		defer ws.Close(websocket.StatusNormalClosure, "")
		if _, _, err := ws.Read(ctx); err != nil { // runner.hello
			return
		}
		select {
		case conns <- struct{}{}:
		default:
		}
		welcome, _ := protocol.NewEnvelope(protocol.TypeRunnerWelcome, protocol.RunnerWelcomePayload{
			RunnerID:      "run_liveness_unit",
			ServerVersion: "0.13.0",
		})
		rawWelcome, _ := json.Marshal(welcome)
		if err := ws.Write(ctx, websocket.MessageText, rawWelcome); err != nil {
			return
		}
		if pingOnce {
			// Ping must run concurrently with a Reader to observe the pong.
			go func() { _ = ws.Ping(ctx) }()
		}
		for {
			if _, _, err := ws.Read(ctx); err != nil {
				return
			}
		}
	}))
	return ts, conns
}

func TestRunnerReconnectsWhenServerPingsStop(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ts, conns := fakeIdleServer(t, ctx, true)
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/runner"
	node, err := NewNode(Config{
		RunnerID:         "run_liveness_unit",
		Name:             "Liveness Unit Runner",
		ServerWSURL:      wsURL,
		DataDir:          t.TempDir(),
		WorkspaceDefault: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	node.serverPingSilenceLimit = 300 * time.Millisecond
	node.serverLivenessInterval = 50 * time.Millisecond
	defer node.Close()
	go node.StartConnectLoop(ctx)

	select {
	case <-conns:
	case <-ctx.Done():
		t.Fatal("runner did not connect")
	}
	// The server pinged once and then went silent; the watchdog must close the
	// half-open connection so the runner dials again.
	select {
	case <-conns:
	case <-ctx.Done():
		t.Fatal("runner did not reconnect after server pings stopped")
	}
}

func TestRunnerStaysConnectedWithoutServerPings(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ts, conns := fakeIdleServer(t, ctx, false)
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/runner"
	node, err := NewNode(Config{
		RunnerID:         "run_liveness_unit",
		Name:             "Liveness Unit Runner",
		ServerWSURL:      wsURL,
		DataDir:          t.TempDir(),
		WorkspaceDefault: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	node.serverPingSilenceLimit = 150 * time.Millisecond
	node.serverLivenessInterval = 50 * time.Millisecond
	defer node.Close()
	go node.StartConnectLoop(ctx)

	select {
	case <-conns:
	case <-ctx.Done():
		t.Fatal("runner did not connect")
	}
	// Legacy servers never ping: the watchdog must stay disarmed instead of
	// reconnect-looping an idle healthy connection.
	select {
	case <-conns:
		t.Fatal("runner reconnected even though the server never pinged")
	case <-time.After(600 * time.Millisecond):
	}
}
