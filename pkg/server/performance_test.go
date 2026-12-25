package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
	"github.com/nex-harness/nex/pkg/sysmetrics"
)

func TestSystemPerformanceAndGCEndpoints(t *testing.T) {
	srv, ts, st := newTestServer(t, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Seed an offline runner in the DB.
	if err := st.UpsertRunner(ctx, store.RunnerRecord{
		ID:       "run_offline_node",
		Name:     "Offline Worker",
		Hostname: "offline-box",
		OS:       "linux",
		Arch:     "amd64",
		Version:  "0.16.0",
		Status:   "offline",
	}); err != nil {
		t.Fatalf("seed offline runner: %v", err)
	}

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/runner"

	// Connect an online runner supporting metrics_v1.
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial runner ws: %v", err)
	}
	defer ws.CloseNow()

	hello, _ := protocol.NewEnvelope(protocol.TypeRunnerHello, protocol.RunnerHelloPayload{
		RunnerID:     "run_perf_online",
		Name:         "Online Worker",
		Hostname:     "worker-01",
		OS:           "linux",
		Arch:         "arm64",
		Version:      "v1.2.3",
		Capabilities: append([]string(nil), protocol.DefaultRunnerCapabilities...),
	})
	hb, _ := json.Marshal(hello)
	if err := ws.Write(ctx, websocket.MessageText, hb); err != nil {
		t.Fatalf("write hello: %v", err)
	}

	// Connect a legacy online runner without metrics_v1 capability.
	legacyWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial legacy runner ws: %v", err)
	}
	defer legacyWS.CloseNow()

	legacyHello, _ := protocol.NewEnvelope(protocol.TypeRunnerHello, protocol.RunnerHelloPayload{
		RunnerID:     "run_perf_legacy",
		Name:         "Legacy Worker",
		Hostname:     "legacy-01",
		OS:           "linux",
		Arch:         "amd64",
		Version:      "v0.9.0",
		Capabilities: []string{"self_update_v1"},
	})
	lhb, _ := json.Marshal(legacyHello)
	if err := legacyWS.Write(ctx, websocket.MessageText, lhb); err != nil {
		t.Fatalf("write legacy hello: %v", err)
	}

	sampler := sysmetrics.NewSampler()
	gcCount := 0
	go func() {
		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var env protocol.Envelope
			if json.Unmarshal(data, &env) != nil {
				continue
			}
			if env.Type == protocol.TypeRunnerMetrics {
				var req protocol.RunnerMetricsPayload
				_ = json.Unmarshal(env.Payload, &req)
				var snap *sysmetrics.Snapshot
				if req.Action == "gc" {
					gcCount++
					snap = sampler.TriggerGC(ctx)
				} else {
					snap = sampler.Sample(ctx)
				}
				snap.PID = 424242 // distinct PID from server
				res := protocol.RunnerMetricsResultPayload{
					Metrics:        snap,
					ActiveTurns:    1,
					ActiveSessions: 2,
					ActivePTYs:     1,
					ActiveBrowsers: 0,
				}
				reply, _ := protocol.NewEnvelope(protocol.TypeRunnerMetricsResult, res)
				reply.ReplyTo = env.ID
				rb, _ := json.Marshal(reply)
				_ = ws.Write(ctx, websocket.MessageText, rb)
			}
		}
	}()

	// Wait until both runners register.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		srv.mu.RLock()
		_, ok1 := srv.runners["run_perf_online"]
		_, ok2 := srv.runners["run_perf_legacy"]
		srv.mu.RUnlock()
		if ok1 && ok2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 1. GET /api/v1/system/performance
	resp, err := http.Get(ts.URL + "/api/v1/system/performance")
	if err != nil {
		t.Fatalf("GET /api/v1/system/performance: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var perf SystemPerformanceResponse
	if err := json.NewDecoder(resp.Body).Decode(&perf); err != nil {
		t.Fatalf("decode perf response: %v", err)
	}
	if perf.Server.Metrics == nil || perf.Server.Metrics.PID <= 0 {
		t.Fatalf("expected valid server metrics, got %+v", perf.Server.Metrics)
	}
	if perf.Server.OnlineRunners != 2 || perf.Server.TotalRunners != 3 {
		t.Fatalf("expected 2/3 runners, got %d/%d", perf.Server.OnlineRunners, perf.Server.TotalRunners)
	}

	byID := map[string]RunnerPerformanceInfo{}
	for _, r := range perf.Runners {
		byID[r.ID] = r
	}
	onlineR, ok := byID["run_perf_online"]
	if !ok || onlineR.Status != "online" || onlineR.Metrics == nil || onlineR.ActiveSessions != 2 || onlineR.ActivePTYs != 1 {
		t.Fatalf("unexpected online runner metrics: %+v", onlineR)
	}
	legacyR, ok := byID["run_perf_legacy"]
	if !ok || legacyR.Status != "online" || !legacyR.Unsupported {
		t.Fatalf("expected legacy runner marked unsupported, got: %+v", legacyR)
	}
	offlineR, ok := byID["run_offline_node"]
	if !ok || offlineR.Status != "offline" || offlineR.Metrics != nil {
		t.Fatalf("expected offline runner without live metrics, got: %+v", offlineR)
	}

	// 2. POST /api/v1/system/performance/gc for server
	gcResp, err := http.Post(ts.URL+"/api/v1/system/performance/gc", "application/json", bytes.NewBufferString(`{"target":"server"}`))
	if err != nil {
		t.Fatalf("POST server gc: %v", err)
	}
	defer gcResp.Body.Close()
	if gcResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from server gc, got %d", gcResp.StatusCode)
	}

	// 3. POST /api/v1/system/performance/gc for online runner
	rGCResp, err := http.Post(ts.URL+"/api/v1/system/performance/gc", "application/json", bytes.NewBufferString(`{"target":"runner","runner_id":"run_perf_online"}`))
	if err != nil {
		t.Fatalf("POST runner gc: %v", err)
	}
	defer rGCResp.Body.Close()
	if rGCResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from runner gc, got %d", rGCResp.StatusCode)
	}
	if gcCount != 1 {
		t.Fatalf("expected runner gcCount=1, got %d", gcCount)
	}
}
