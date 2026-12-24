package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nex-harness/nex/pkg/acp"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

func TestHandleImageTestDispatchesACPImageGenRPC(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	srv, ts, st := newTestServer(t, http.DefaultClient)
	if err := st.UpsertRunner(ctx, store.RunnerRecord{ID: "run_img_1", Name: "Mac Studio", Status: "offline"}); err != nil {
		t.Fatal(err)
	}

	// Persist enabled ACP agy config for run_img_1.
	if err := srv.saveACPConfigs(ctx, []acp.Config{
		{RunnerID: "run_img_1", AgentID: "agy", Enabled: true},
	}); err != nil {
		t.Fatalf("saveACPConfigs: %v", err)
	}

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/runner"
	rws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	defer rws.Close(websocket.StatusNormalClosure, "")

	hello, _ := protocol.NewEnvelope(protocol.TypeRunnerHello, protocol.RunnerHelloPayload{
		RunnerID:     "run_img_1",
		Name:         "Mac Studio",
		OS:           "darwin",
		Arch:         "arm64",
		Version:      "0.14.2",
		Capabilities: append([]string(nil), protocol.DefaultRunnerCapabilities...),
	})
	hb, _ := json.Marshal(hello)
	if err := rws.Write(ctx, websocket.MessageText, hb); err != nil {
		t.Fatal(err)
	}
	if _, _, err := rws.Read(ctx); err != nil { // runner.welcome
		t.Fatal(err)
	}

	gotReq := make(chan protocol.ACPImageGenPayload, 1)
	go func() {
		for {
			_, data, err := rws.Read(ctx)
			if err != nil {
				return
			}
			var env protocol.Envelope
			if json.Unmarshal(data, &env) != nil || env.Type != protocol.TypeACPImageGen {
				continue
			}
			var payload protocol.ACPImageGenPayload
			_ = json.Unmarshal(env.Payload, &payload)
			select {
			case gotReq <- payload:
			default:
			}
			resp, _ := protocol.NewEnvelope(protocol.TypeACPImageGen, protocol.ACPImageGenResult{
				Images: []protocol.ACPImageData{
					{
						MimeType: "image/png",
						DataB64:  base64.StdEncoding.EncodeToString([]byte("fake-png")),
					},
				},
			})
			resp.ReplyTo = env.ID
			rb, _ := json.Marshal(resp)
			_ = rws.Write(ctx, websocket.MessageText, rb)
		}
	}()

	body := strings.NewReader(`{"driver":"acp_image","model_id":"acp:agy"}`)
	resp, err := http.Post(ts.URL+"/api/v1/image/test", "application/json", body)
	if err != nil {
		t.Fatalf("POST /api/v1/image/test: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var out struct {
		OK       bool   `json:"ok"`
		Images   int    `json:"images"`
		Model    string `json:"model"`
		RunnerID string `json:"runner_id"`
		Error    string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !out.OK || out.Images != 1 || out.Model != "acp:agy" || out.RunnerID != "run_img_1" {
		t.Fatalf("unexpected test response: %+v", out)
	}
	select {
	case req := <-gotReq:
		if req.AgentID != "agy" || req.Prompt == "" {
			t.Fatalf("unexpected RPC payload: %+v", req)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for TypeACPImageGen RPC")
	}

	// Verify ConfigSnapshot propagates ImageACPAgents.
	prefs := store.DefaultUserPreferences()
	prefs.ImageACPAgents = map[string]bool{"agy": true, "grok": false}
	if err := srv.store.SaveUserPreferences(ctx, prefs); err != nil {
		t.Fatal(err)
	}
	snap, err := srv.buildConfigSnapshot(ctx, "run_img_1")
	if err != nil {
		t.Fatal(err)
	}
	if snap.MultimodalSettings == nil || !snap.MultimodalSettings.ImageACPAgents["agy"] || snap.MultimodalSettings.ImageACPAgents["grok"] {
		t.Fatalf("expected ImageACPAgents in ConfigSnapshot, got %+v", snap.MultimodalSettings)
	}
}
