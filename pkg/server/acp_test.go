package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nex-harness/nex/pkg/acp"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

func putACPJSON(t *testing.T, url string, body any) (int, []byte) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPut, url, strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT %s: %v", url, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func TestACPAgentsPutGetValidation(t *testing.T) {
	ctx := context.Background()
	_, ts, st := newTestServer(t, http.DefaultClient)

	if err := st.UpsertRunner(ctx, store.RunnerRecord{ID: "run_acp_1", Name: "node-1", Status: "offline"}); err != nil {
		t.Fatal(err)
	}

	// GET on an empty store returns an empty array.
	resp, err := http.Get(ts.URL + "/api/v1/acp/agents")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET acp/agents failed: %v %v", resp, err)
	}
	var list []acp.Config
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if len(list) != 0 {
		t.Fatalf("expected empty list, got %+v", list)
	}

	// Unknown agent id is rejected.
	if code, _ := putACPJSON(t, ts.URL+"/api/v1/acp/agents", map[string]any{
		"runner_id": "run_acp_1", "agent_id": "evil", "enabled": true,
	}); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown agent, got %d", code)
	}

	// Unknown tool group is rejected.
	if code, _ := putACPJSON(t, ts.URL+"/api/v1/acp/agents", map[string]any{
		"runner_id": "run_acp_1", "agent_id": "grok", "enabled": true, "tools": []string{"shell"},
	}); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown tool group, got %d", code)
	}

	// Unknown runner is rejected.
	if code, _ := putACPJSON(t, ts.URL+"/api/v1/acp/agents", map[string]any{
		"runner_id": "run_missing", "agent_id": "grok", "enabled": true,
	}); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown runner, got %d", code)
	}

	// Valid upsert returns the stored Config.
	code, raw := putACPJSON(t, ts.URL+"/api/v1/acp/agents", map[string]any{
		"runner_id": "run_acp_1", "agent_id": "grok", "enabled": true,
		"tools": []string{"sessions", "delegate", "sessions"},
	})
	if code != http.StatusOK {
		t.Fatalf("PUT acp/agents status %d: %s", code, raw)
	}
	var saved acp.Config
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.RunnerID != "run_acp_1" || saved.AgentID != "grok" || !saved.Enabled {
		t.Fatalf("unexpected saved config: %+v", saved)
	}
	if len(saved.Tools) != 2 || saved.Tools[0] != "delegate" || saved.Tools[1] != "sessions" {
		t.Fatalf("expected deduped sorted tools, got %+v", saved.Tools)
	}

	// Upsert the same runner_id + agent_id merges instead of appending. An omitted
	// tools array means "no tool groups authorized", which is the safe default.
	if code, _ := putACPJSON(t, ts.URL+"/api/v1/acp/agents", map[string]any{
		"runner_id": "run_acp_1", "agent_id": "grok", "enabled": false,
	}); code != http.StatusOK {
		t.Fatalf("second PUT failed with %d", code)
	}
	if code, _ := putACPJSON(t, ts.URL+"/api/v1/acp/agents", map[string]any{
		"runner_id": "run_acp_1", "agent_id": "agy", "enabled": true, "tools": []string{"runners"},
	}); code != http.StatusOK {
		t.Fatalf("agy PUT failed with %d", code)
	}

	all := map[string]acp.Config{}
	resp2, err := http.Get(ts.URL + "/api/v1/acp/agents")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewDecoder(resp2.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	_ = resp2.Body.Close()
	for _, c := range list {
		all[c.RunnerID+"/"+c.AgentID] = c
	}
	if len(all) != 2 {
		t.Fatalf("expected 2 merged entries, got %+v", list)
	}
	if all["run_acp_1/grok"].Enabled {
		t.Fatalf("grok should have been disabled by upsert: %+v", all["run_acp_1/grok"])
	}
	if len(all["run_acp_1/grok"].Tools) != 0 {
		t.Fatalf("omitted tools must clear authorization, got %+v", all["run_acp_1/grok"].Tools)
	}
	if !all["run_acp_1/agy"].Enabled || len(all["run_acp_1/agy"].Tools) != 1 {
		t.Fatalf("unexpected agy config: %+v", all["run_acp_1/agy"])
	}
}

func TestACPConfigsFiltersByRunner(t *testing.T) {
	ctx := context.Background()
	_, _, st := newTestServer(t, http.DefaultClient)
	for _, id := range []string{"run_a", "run_b"} {
		if err := st.UpsertRunner(ctx, store.RunnerRecord{ID: id, Status: "offline"}); err != nil {
			t.Fatal(err)
		}
	}
	srv := newACPTestServer(t, st)
	if err := srv.saveACPConfigs(ctx, []acp.Config{
		{RunnerID: "run_a", AgentID: "grok", Enabled: true, Tools: []string{"sessions"}},
		{RunnerID: "run_b", AgentID: "agy", Enabled: true, Tools: []string{"team"}},
		{RunnerID: "run_b", AgentID: "BAD:ID", Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}

	if got := srv.acpConfigs(ctx, "run_a"); len(got) != 1 || got[0].AgentID != "grok" {
		t.Fatalf("expected only run_a/grok, got %+v", got)
	}
	if got := srv.acpConfigs(ctx, "run_b"); len(got) != 1 || got[0].AgentID != "agy" {
		t.Fatalf("expected only run_b/agy (invalid agent filtered), got %+v", got)
	}
	if got := srv.acpConfigs(ctx, ""); len(got) != 2 {
		t.Fatalf("empty runnerID should return all valid configs, got %+v", got)
	}
	if got := srv.acpConfigs(ctx, "run_unknown"); got != nil {
		t.Fatalf("unknown runner should return nil, got %+v", got)
	}
}

func newACPTestServer(t *testing.T, st *store.Store) *Server {
	t.Helper()
	srv, err := New(Config{Store: st, PublicBaseURL: "http://localhost:8080", HTTPClient: http.DefaultClient})
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

func TestACPProbeUsesRunnerRPCAndPersists(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	_, ts, st := newTestServer(t, http.DefaultClient)
	if err := st.UpsertRunner(ctx, store.RunnerRecord{ID: "run_acp_probe", Name: "node", Status: "offline"}); err != nil {
		t.Fatal(err)
	}
	srv := newACPTestServer(t, st)
	if err := srv.saveACPConfigs(ctx, []acp.Config{
		{RunnerID: "run_acp_probe", AgentID: "grok", Enabled: true, Tools: []string{"sessions"}},
	}); err != nil {
		t.Fatal(err)
	}

	wsBase := "ws" + strings.TrimPrefix(ts.URL, "http")
	rws, _, err := websocket.Dial(ctx, wsBase+"/ws/runner", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rws.Close(websocket.StatusNormalClosure, "")

	hello, _ := protocol.NewEnvelope(protocol.TypeRunnerHello, protocol.RunnerHelloPayload{
		RunnerID:     "run_acp_probe",
		Name:         "node",
		OS:           "darwin",
		Arch:         "arm64",
		Version:      "0.11.0",
		Capabilities: append([]string(nil), protocol.DefaultRunnerCapabilities...),
	})
	hb, _ := json.Marshal(hello)
	if err := rws.Write(ctx, websocket.MessageText, hb); err != nil {
		t.Fatal(err)
	}
	if _, _, err := rws.Read(ctx); err != nil { // runner.welcome
		t.Fatal(err)
	}

	gotAgentID := make(chan string, 1)
	go func() {
		for {
			_, data, err := rws.Read(ctx)
			if err != nil {
				return
			}
			var req protocol.Envelope
			if json.Unmarshal(data, &req) != nil {
				continue
			}
			if req.Type != protocol.TypeACPProbe {
				continue
			}
			var p struct {
				AgentID string `json:"agent_id"`
			}
			_ = json.Unmarshal(req.Payload, &p)
			select {
			case gotAgentID <- p.AgentID:
			default:
			}
			resp, _ := protocol.NewEnvelope(protocol.TypeACPProbe, acp.ProbeResult{
				Name: "Grok", Version: "1.2.3", ProtocolVersion: 1,
				AuthMethods: []string{"cli_login"},
				Resume:      true,
				Models:      []acp.Option{{Value: "grok-code", Name: "Grok Code"}},
				Efforts:     []acp.Option{{Value: "high", Name: "High"}},
			})
			resp.ReplyTo = req.ID
			rb, _ := json.Marshal(resp)
			_ = rws.Write(ctx, websocket.MessageText, rb)
		}
	}()

	// Client-supplied probe data must be ignored.
	body := strings.NewReader(`{"runner_id":"run_acp_probe","agent_id":"grok","probe":{"name":"spoofed","version":"9.9.9"}}`)
	resp, err := http.Post(ts.URL+"/api/v1/acp/probe", "application/json", body)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw := make([]byte, 512)
		n, _ := resp.Body.Read(raw)
		t.Fatalf("probe status %d: %s", resp.StatusCode, raw[:n])
	}
	var result acp.ProbeResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if result.Name != "Grok" || result.Version != "1.2.3" || !result.Resume || len(result.Models) != 1 {
		t.Fatalf("unexpected probe result: %+v", result)
	}
	select {
	case id := <-gotAgentID:
		if id != "grok" {
			t.Fatalf("runner received agent_id %q", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("runner never received acp.probe")
	}

	// Result is persisted onto the matching entry only.
	stored := srv.acpConfigs(ctx, "run_acp_probe")
	if len(stored) != 1 || stored[0].Probe == nil {
		t.Fatalf("probe result not persisted: %+v", stored)
	}
	if stored[0].Probe.Name != "Grok" || stored[0].Probe.ProtocolVersion != 1 {
		t.Fatalf("unexpected stored probe: %+v", stored[0].Probe)
	}
	if !stored[0].Enabled || len(stored[0].Tools) != 1 {
		t.Fatalf("probe must not alter authorization: %+v", stored[0])
	}

	// Probing an agent that is not configured for this Runner must not implicitly add it.
	respUnconf, err := http.Post(ts.URL+"/api/v1/acp/probe", "application/json", strings.NewReader(`{"runner_id":"run_acp_probe","agent_id":"agy"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = respUnconf.Body.Close()
	if respUnconf.StatusCode != http.StatusOK {
		t.Fatalf("probe unconfigured status %d", respUnconf.StatusCode)
	}
	if after := srv.acpConfigs(ctx, "run_acp_probe"); len(after) != 1 || after[0].AgentID != "grok" {
		t.Fatalf("probe must not implicitly add an unconfigured agent, got %+v", after)
	}
}

func TestACPProbeRejectsBadRequests(t *testing.T) {
	ctx := context.Background()
	_, ts, st := newTestServer(t, http.DefaultClient)
	if err := st.UpsertRunner(ctx, store.RunnerRecord{ID: "run_acp_off", Status: "offline"}); err != nil {
		t.Fatal(err)
	}

	if code, _ := postACPStatus(t, ts.URL+"/api/v1/acp/probe", `{"runner_id":"run_acp_off","agent_id":"BAD:ID"}`); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid agent id, got %d", code)
	}
	if code, _ := postACPStatus(t, ts.URL+"/api/v1/acp/probe", `{"agent_id":"grok"}`); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing runner_id, got %d", code)
	}
	if code, _ := postACPStatus(t, ts.URL+"/api/v1/acp/probe", `{"runner_id":"run_unknown","agent_id":"grok"}`); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown runner, got %d", code)
	}
	// Offline runner must not report a successful probe.
	if code, _ := postACPStatus(t, ts.URL+"/api/v1/acp/probe", `{"runner_id":"run_acp_off","agent_id":"grok"}`); code != http.StatusBadGateway {
		t.Fatalf("expected 502 for offline runner, got %d", code)
	}

	// GET on the probe route is not allowed.
	resp, err := http.Get(ts.URL + "/api/v1/acp/probe")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET probe, got %d", resp.StatusCode)
	}
}

func TestACPOldRunnerReturnsUpgradeError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, ts, st := newTestServer(t, http.DefaultClient)
	if err := st.UpsertRunner(ctx, store.RunnerRecord{ID: "run_old", Name: "legacy", Status: "offline"}); err != nil {
		t.Fatal(err)
	}
	wsBase := "ws" + strings.TrimPrefix(ts.URL, "http")
	rws, _, err := websocket.Dial(ctx, wsBase+"/ws/runner", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rws.Close(websocket.StatusNormalClosure, "")

	hello, _ := protocol.NewEnvelope(protocol.TypeRunnerHello, protocol.RunnerHelloPayload{
		RunnerID:     "run_old",
		Name:         "legacy",
		OS:           "linux",
		Arch:         "amd64",
		Version:      "0.9.5",
		Capabilities: []string{"self_update_v1", "ask_user_v2"},
	})
	hb, _ := json.Marshal(hello)
	if err := rws.Write(ctx, websocket.MessageText, hb); err != nil {
		t.Fatal(err)
	}
	if _, _, err := rws.Read(ctx); err != nil {
		t.Fatal(err)
	}

	resp, err := http.Post(ts.URL+"/api/v1/acp/probe", "application/json", strings.NewReader(`{"runner_id":"run_old","agent_id":"grok"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with upgrade error payload, got %d", resp.StatusCode)
	}
	var out acp.ProbeResult
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Error, "upgrade nex-runner") || !strings.Contains(out.Error, "0.9.5") {
		t.Fatalf("expected runner upgrade error with version, got %q", out.Error)
	}

	// Install on outdated runner also returns explicit upgrade error.
	respInst, err := http.Post(ts.URL+"/api/v1/acp/install", "application/json", strings.NewReader(`{"runner_id":"run_old","agent_id":"grok"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer respInst.Body.Close()
	var instOut acp.InstallResult
	if err := json.NewDecoder(respInst.Body).Decode(&instOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(instOut.Error, "upgrade nex-runner") {
		t.Fatalf("expected upgrade error on install, got %q", instOut.Error)
	}

	// Install rejects non-builtin agents with 400.
	if code, _ := postACPStatus(t, ts.URL+"/api/v1/acp/install", `{"runner_id":"run_old","agent_id":"custom-cli"}`); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for custom agent install, got %d", code)
	}
}

func TestACPUsageRPCAndPersist(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	_, ts, st := newTestServer(t, http.DefaultClient)
	if err := st.UpsertRunner(ctx, store.RunnerRecord{ID: "run_acp_usage", Name: "node", Status: "offline"}); err != nil {
		t.Fatal(err)
	}
	srv := newACPTestServer(t, st)
	if err := srv.saveACPConfigs(ctx, []acp.Config{
		{RunnerID: "run_acp_usage", AgentID: "agy", Command: "agy acp --process-per-session", UsageCommand: "agy usage --json", Enabled: true, Tools: []string{"sessions"}},
	}); err != nil {
		t.Fatal(err)
	}

	wsBase := "ws" + strings.TrimPrefix(ts.URL, "http")
	rws, _, err := websocket.Dial(ctx, wsBase+"/ws/runner", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rws.Close(websocket.StatusNormalClosure, "")

	hello, _ := protocol.NewEnvelope(protocol.TypeRunnerHello, protocol.RunnerHelloPayload{
		RunnerID:     "run_acp_usage",
		Name:         "node",
		OS:           "darwin",
		Arch:         "arm64",
		Version:      "0.11.0",
		Capabilities: append([]string(nil), protocol.DefaultRunnerCapabilities...),
	})
	hb, _ := json.Marshal(hello)
	if err := rws.Write(ctx, websocket.MessageText, hb); err != nil {
		t.Fatal(err)
	}
	if _, _, err := rws.Read(ctx); err != nil { // runner.welcome
		t.Fatal(err)
	}

	gotReq := make(chan struct {
		AgentID      string `json:"agent_id"`
		Command      string `json:"command"`
		AgentCommand string `json:"agent_command"`
	}, 1)
	go func() {
		for {
			_, data, err := rws.Read(ctx)
			if err != nil {
				return
			}
			var req protocol.Envelope
			if json.Unmarshal(data, &req) != nil || req.Type != protocol.TypeACPUsage {
				continue
			}
			var p struct {
				AgentID      string `json:"agent_id"`
				Command      string `json:"command"`
				AgentCommand string `json:"agent_command"`
			}
			_ = json.Unmarshal(req.Payload, &p)
			select {
			case gotReq <- struct {
				AgentID      string `json:"agent_id"`
				Command      string `json:"command"`
				AgentCommand string `json:"agent_command"`
			}{AgentID: p.AgentID, Command: p.Command, AgentCommand: p.AgentCommand}:
			default:
			}
			frac := 0.75
			minFrac := 0.4
			resp, _ := protocol.NewEnvelope(protocol.TypeACPUsage, acp.UsageResult{
				AgentID:   p.AgentID,
				Supported: true,
				OK:        true,
				Command:   p.Command,
				FetchedAt: time.Now().UTC().Format(time.RFC3339),
				Groups: []acp.UsageGroup{{
					Name: "Gemini Models",
					Buckets: []acp.UsageBucket{
						{ID: "weekly", Name: "Weekly Limit Remaining", Window: "weekly", RemainingFraction: frac, RemainingPercent: 75, ResetAt: "2026-12-22T03:04:12Z"},
						{ID: "5h", Name: "Five Hour Limit Remaining", Window: "5h", RemainingFraction: 0.4, RemainingPercent: 40, ResetAt: "2026-12-15T16:14:13Z"},
					},
				}},
				MinRemainingFraction: &minFrac,
				NextResetAt:          "2026-12-15T16:14:13Z",
			})
			resp.ReplyTo = req.ID
			rb, _ := json.Marshal(resp)
			_ = rws.Write(ctx, websocket.MessageText, rb)
		}
	}()

	resp, err := http.Post(ts.URL+"/api/v1/acp/usage", "application/json", strings.NewReader(`{"runner_id":"run_acp_usage","agent_id":"agy"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("usage status %d: %s", resp.StatusCode, raw)
	}
	var usage acp.UsageResult
	if err := json.NewDecoder(resp.Body).Decode(&usage); err != nil {
		t.Fatal(err)
	}
	if !usage.OK || !usage.Supported || len(usage.Groups) != 1 || len(usage.Groups[0].Buckets) != 2 {
		t.Fatalf("unexpected usage result: %+v", usage)
	}
	select {
	case got := <-gotReq:
		if got.AgentID != "agy" || got.Command != "agy usage --json" || got.AgentCommand != "agy acp --process-per-session" {
			t.Fatalf("runner received unexpected usage payload: %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("runner never received acp.usage")
	}

	// Usage is cached on the matching config entry and exposed in GET /api/v1/acp/agents.
	stored := srv.acpConfigs(ctx, "run_acp_usage")
	if len(stored) != 1 || stored[0].Usage == nil || !stored[0].Usage.OK {
		t.Fatalf("usage not persisted on config: %+v", stored)
	}
	agentsResp, err := http.Get(ts.URL + "/api/v1/acp/agents")
	if err != nil {
		t.Fatal(err)
	}
	var agents []acp.Config
	if err := json.NewDecoder(agentsResp.Body).Decode(&agents); err != nil {
		t.Fatal(err)
	}
	_ = agentsResp.Body.Close()
	if len(agents) != 1 || agents[0].Usage == nil || len(agents[0].Usage.Groups) != 1 {
		t.Fatalf("expected GET /api/v1/acp/agents to include cached usage, got %+v", agents)
	}

	// GET /api/v1/acp/usage also triggers a fresh fetch and returns normalized buckets.
	getResp, err := http.Get(ts.URL + "/api/v1/acp/usage?runner_id=run_acp_usage&agent_id=agy")
	if err != nil {
		t.Fatal(err)
	}
	_ = getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET usage status %d", getResp.StatusCode)
	}

	// Updating usage_command clears the cached usage result.
	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/acp/agents", strings.NewReader(`{"runner_id":"run_acp_usage","agent_id":"agy","enabled":true,"usage_command":"agy usage --text"}`))
	req.Header.Set("Content-Type", "application/json")
	putResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var saved acp.Config
	_ = json.NewDecoder(putResp.Body).Decode(&saved)
	_ = putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK || saved.UsageCommand != "agy usage --text" || saved.Usage != nil {
		t.Fatalf("expected usage_command update and cleared cache, got status=%d saved=%+v", putResp.StatusCode, saved)
	}

	// Bad requests.
	if code, _ := postACPStatus(t, ts.URL+"/api/v1/acp/usage", `{"runner_id":"run_acp_usage","agent_id":"BAD:ID"}`); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid agent id, got %d", code)
	}
	if code, _ := postACPStatus(t, ts.URL+"/api/v1/acp/usage", `{"runner_id":"missing","agent_id":"agy"}`); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown runner, got %d", code)
	}
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/acp/usage", nil)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = delResp.Body.Close()
	if delResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for DELETE on usage, got %d", delResp.StatusCode)
	}
}

func TestACPSessionModePatchValidation(t *testing.T) {
	ctx := context.Background()
	_, ts, st := newTestServer(t, http.DefaultClient)
	if err := st.UpsertRunner(ctx, store.RunnerRecord{ID: "run_acp_mode", Name: "node", Status: "online"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID: "s_acp_mode", RunnerID: "run_acp_mode", Title: "ACP", ProviderID: "acp:agy", ModelID: "m", PermissionMode: "interactive", Status: "idle",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID: "s_native_mode", RunnerID: "run_acp_mode", Title: "Native", ProviderID: "openai", ModelID: "gpt", PermissionMode: "interactive", Status: "idle",
	}); err != nil {
		t.Fatal(err)
	}

	patch := func(sessID, body string) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/sessions/"+sessID, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	if code := patch("s_acp_mode", `{"acp_mode":"accept-edits"}`); code != http.StatusOK {
		t.Fatalf("expected 200 patching acp_mode, got %d", code)
	}
	sess, err := st.GetSession(ctx, "s_acp_mode")
	if err != nil || sess == nil || sess.AcpMode != "accept-edits" {
		t.Fatalf("expected persisted acp_mode=accept-edits, got %+v err=%v", sess, err)
	}
	// Existing native permission_mode behavior is unchanged for ACP sessions.
	if code := patch("s_acp_mode", `{"permission_mode":"plan"}`); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unsupported ACP permission_mode, got %d", code)
	}
	// Invalid acp_mode token is rejected.
	if code := patch("s_acp_mode", `{"acp_mode":"bad mode!"}`); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid acp_mode token, got %d", code)
	}
	// Non-ACP sessions reject acp_mode.
	if code := patch("s_native_mode", `{"acp_mode":"plan"}`); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for acp_mode on native session, got %d", code)
	}
	// Empty acp_mode clears the value.
	if code := patch("s_acp_mode", `{"acp_mode":""}`); code != http.StatusOK {
		t.Fatalf("expected 200 clearing acp_mode, got %d", code)
	}
	sess, _ = st.GetSession(ctx, "s_acp_mode")
	if sess == nil || sess.AcpMode != "" {
		t.Fatalf("expected cleared acp_mode, got %+v", sess)
	}
}

func TestACPGlobalToolsAndCustomAgentCRUD(t *testing.T) {
	ctx := context.Background()
	_, ts, st := newTestServer(t, http.DefaultClient)
	if err := st.UpsertRunner(ctx, store.RunnerRecord{ID: "run_x", Name: "X", Status: "online"}); err != nil {
		t.Fatal(err)
	}

	// Custom agent requires a command.
	if code, _ := putACPStatus(t, ts.URL+"/api/v1/acp/agents", `{"runner_id":"run_x","agent_id":"my-agent","name":"My Agent","enabled":true}`); code != http.StatusBadRequest {
		t.Fatalf("expected 400 when custom agent lacks command, got %d", code)
	}

	// Create custom agent with startup command.
	if code, body := putACPStatus(t, ts.URL+"/api/v1/acp/agents", `{"runner_id":"run_x","agent_id":"my-agent","name":"My Agent","command":"my-cli acp","enabled":true}`); code != http.StatusOK {
		t.Fatalf("expected 200 creating custom agent, got %d: %s", code, body)
	}

	// Set global ACP tools and verify it propagates to all agents.
	if code, body := putACPStatus(t, ts.URL+"/api/v1/acp/tools", `{"tools":["sessions","runners","browser"]}`); code != http.StatusOK {
		t.Fatalf("expected 200 setting global tools, got %d: %s", code, body)
	}
	resp, err := http.Get(ts.URL + "/api/v1/acp/agents")
	if err != nil {
		t.Fatal(err)
	}
	var agents []acp.Config
	if err := json.NewDecoder(resp.Body).Decode(&agents); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(agents) != 1 || agents[0].AgentID != "my-agent" || agents[0].Command != "my-cli acp" || len(agents[0].Tools) != 3 {
		t.Fatalf("unexpected agents after global tools update: %+v", agents)
	}

	// Configured built-in agents can also be removed from a Runner's list.
	if code, body := putACPStatus(t, ts.URL+"/api/v1/acp/agents", `{"runner_id":"run_x","agent_id":"claude","enabled":true}`); code != http.StatusOK {
		t.Fatalf("expected 200 adding built-in claude, got %d: %s", code, body)
	}
	reqBuiltin, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/acp/agents?runner_id=run_x&agent_id=claude", nil)
	resBuiltin, err := http.DefaultClient.Do(reqBuiltin)
	if err != nil {
		t.Fatal(err)
	}
	resBuiltin.Body.Close()
	if resBuiltin.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 deleting configured built-in agent, got %d", resBuiltin.StatusCode)
	}

	reqDel, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/acp/agents?runner_id=run_x&agent_id=my-agent", nil)
	resDel, err := http.DefaultClient.Do(reqDel)
	if err != nil {
		t.Fatal(err)
	}
	resDel.Body.Close()
	if resDel.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 deleting custom agent, got %d", resDel.StatusCode)
	}
}

func putACPStatus(t *testing.T, url, body string) (int, []byte) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPut, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func postACPStatus(t *testing.T, url, body string) (int, []byte) {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}
