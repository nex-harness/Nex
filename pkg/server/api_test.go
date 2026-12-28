package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/workspace"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

func newTestServer(t *testing.T, client *http.Client) (*Server, *httptest.Server, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	srv, err := New(Config{
		Store:         st,
		PublicBaseURL: "http://localhost:8080",
		HTTPClient:    client,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return srv, ts, st
}

func TestModelEndpointsFetchLookupTestAndDelete(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			if r.Header.Get("Authorization") != "Bearer sk-test-123" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"data": []map[string]string{
					{"id": "gpt-5.2"},
					{"id": "org/sub/claude-sonnet-4-5"},
					{"id": ""},
				},
			})
		case "/v1/messages":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
			fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"OK\"}}\n\n")
			fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
		case "/bad/v1/models":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	_, ts, _ := newTestServer(t, upstream.Client())

	// 1. POST /api/v1/models/fetch-remote (success + trailing /v1 normalization)
	raw := postJSON(t, ts.URL+"/api/v1/models/fetch-remote", map[string]string{
		"base_url": upstream.URL,
		"api_key":  "sk-test-123",
	})
	var fetched struct {
		Models []string `json:"models"`
	}
	if err := json.Unmarshal(raw, &fetched); err != nil {
		t.Fatalf("unmarshal fetch-remote: %v", err)
	}
	if len(fetched.Models) != 2 || fetched.Models[0] != "gpt-5.2" {
		t.Fatalf("unexpected fetched models: %+v", fetched.Models)
	}

	// Empty base_url -> 400
	badResp, err := http.Post(ts.URL+"/api/v1/models/fetch-remote", "application/json", strings.NewReader(`{"base_url":""}`))
	if err != nil || badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty base_url, got %v %v", badResp, err)
	}
	_ = badResp.Body.Close()

	// Upstream 500 -> 502
	errResp, err := http.Post(ts.URL+"/api/v1/models/fetch-remote", "application/json", strings.NewReader(fmt.Sprintf(`{"base_url":"%s/bad"}`, upstream.URL)))
	if err != nil || errResp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 for upstream error, got %v %v", errResp, err)
	}
	_ = errResp.Body.Close()

	// 2. POST /api/v1/models/lookup (exact + progressive slash-prefix backoff using embedded seed fallback)
	// Use a client whose transport fails external requests immediately so lookup falls back to embedded seed deterministically.
	offlineClient := &http.Client{Transport: roundTripErr{}}
	_, tsOffline, _ := newTestServer(t, offlineClient)
	seed, err := ai.EmbeddedModelsCatalog()
	if err != nil || len(seed) == 0 {
		t.Fatalf("embedded seed empty: %v", err)
	}
	sampleID := seed[0].ID

	lookupRaw := postJSON(t, tsOffline.URL+"/api/v1/models/lookup", map[string]string{
		"model_id": "custom-org/nested/prefix/" + strings.ToUpper(sampleID),
	})
	var lookupOut struct {
		Found bool          `json:"found"`
		Meta  *ai.ModelMeta `json:"meta"`
	}
	if err := json.Unmarshal(lookupRaw, &lookupOut); err != nil || !lookupOut.Found || lookupOut.Meta == nil {
		t.Fatalf("expected backoff lookup hit for %q, got %s err=%v", sampleID, string(lookupRaw), err)
	}
	if len(lookupOut.Meta.ReasoningLevels) == 0 {
		t.Fatalf("expected reasoning_levels populated on lookup meta: %+v", lookupOut.Meta)
	}

	missRaw := postJSON(t, tsOffline.URL+"/api/v1/models/lookup", map[string]string{"model_id": "nonexistent-xyz-999"})
	if !strings.Contains(string(missRaw), `"found":false`) {
		t.Fatalf("expected found=false, got %s", string(missRaw))
	}

	// 3. POST /api/v1/models/test (mocked Anthropic SSE probe)
	testRaw := postJSON(t, ts.URL+"/api/v1/models/test", map[string]string{
		"driver":   string(ai.DriverAnthropic),
		"base_url": upstream.URL + "/v1",
		"api_key":  "sk-ant-test",
		"model_id": "claude-sonnet-4-5",
	})
	var testOut struct {
		OK    bool   `json:"ok"`
		Reply string `json:"reply"`
	}
	if err := json.Unmarshal(testRaw, &testOut); err != nil || !testOut.OK || testOut.Reply != "OK" {
		t.Fatalf("expected model test OK, got %s err=%v", string(testRaw), err)
	}

	// Invalid driver -> 400
	badDriverResp, _ := http.Post(ts.URL+"/api/v1/models/test", "application/json", strings.NewReader(`{"driver":"invalid","model_id":"x"}`))
	if badDriverResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid driver, got %d", badDriverResp.StatusCode)
	}
	_ = badDriverResp.Body.Close()

	// 4. Create provider + model, list models, then DELETE /api/v1/models/{id}?provider_id=...
	_ = postJSON(t, ts.URL+"/api/v1/providers", store.ProviderRecord{
		ID: "p1", Name: "P1", Driver: ai.DriverOpenAIResponses, BaseURL: upstream.URL + "/v1", Enabled: true,
	})
	_ = postJSON(t, ts.URL+"/api/v1/models", ai.ModelMeta{
		ID: "gpt-5.2", ProviderID: "p1", DisplayName: "GPT 5.2", ContextWindow: 200000, SupportsReasoning: true,
	})
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/models/gpt-5.2?provider_id=p1", nil)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil || delResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE model failed: %v %v", delResp, err)
	}
	_ = delResp.Body.Close()

	listResp, _ := http.Get(ts.URL + "/api/v1/models?provider_id=p1")
	listRaw, _ := io.ReadAll(listResp.Body)
	_ = listResp.Body.Close()
	if strings.Contains(string(listRaw), "gpt-5.2") {
		t.Fatalf("expected gpt-5.2 deleted, still present: %s", string(listRaw))
	}
}

func TestPreferencesGoalSettingsClampingAndSnapshot(t *testing.T) {
	srv, ts, _ := newTestServer(t, http.DefaultClient)

	putBody := `{
		"goal_max_rounds": 99,
		"goal_max_turns_per_round": 5,
		"goal_max_consecutive_no_progress": 9,
		"goal_verifier_provider_id": " anthropic ",
		"goal_verifier_model_id": " claude-sonnet-4-5 "
	}`
	req, err := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/preferences", strings.NewReader(putBody))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/v1/preferences status=%d", resp.StatusCode)
	}
	var saved store.UserPreferences
	if err := json.NewDecoder(resp.Body).Decode(&saved); err != nil {
		t.Fatal(err)
	}
	if saved.GoalMaxRounds != 30 || saved.GoalMaxTurnsPerRound != 10 || saved.GoalMaxConsecutiveNoProgress != 5 ||
		saved.GoalVerifierProviderID != "anthropic" || saved.GoalVerifierModelID != "claude-sonnet-4-5" {
		t.Fatalf("unexpected clamped goal prefs: %+v", saved)
	}

	snap, err := srv.buildConfigSnapshot(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if snap.GoalSettings == nil || snap.GoalSettings.MaxRounds != 30 || snap.GoalSettings.MaxTurnsPerRound != 10 ||
		snap.GoalSettings.MaxConsecutiveNoProgress != 5 || snap.GoalSettings.VerifierProviderID != "anthropic" ||
		snap.GoalSettings.VerifierModelID != "claude-sonnet-4-5" {
		t.Fatalf("unexpected ConfigSnapshot.GoalSettings: %+v", snap.GoalSettings)
	}
}

func TestConfigSnapshotSyncsProviderAndModelOrder(t *testing.T) {
	srv, ts, _ := newTestServer(t, http.DefaultClient)

	req, err := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/preferences", strings.NewReader(`{"provider_order":["anthropic","openai"],"model_order":{"anthropic":["claude-opus-4-5","claude-sonnet-4-5"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/v1/preferences status=%d", resp.StatusCode)
	}

	snap, err := srv.buildConfigSnapshot(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if !snap.ModelOrderSynced || len(snap.ProviderOrder) != 2 || snap.ProviderOrder[0] != "anthropic" || snap.ProviderOrder[1] != "openai" {
		t.Fatalf("unexpected ConfigSnapshot ProviderOrder: synced=%v order=%v", snap.ModelOrderSynced, snap.ProviderOrder)
	}
	if got := snap.ModelOrder["anthropic"]; len(got) != 2 || got[0] != "claude-opus-4-5" || got[1] != "claude-sonnet-4-5" {
		t.Fatalf("unexpected ConfigSnapshot ModelOrder: %+v", snap.ModelOrder)
	}
}

func TestPreferencesTerminalThemeRoundTrip(t *testing.T) {
	_, ts, _ := newTestServer(t, http.DefaultClient)

	req, err := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/preferences", strings.NewReader(`{"terminal_theme":" tokyo-night "}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/v1/preferences status=%d", resp.StatusCode)
	}
	var saved store.UserPreferences
	if err := json.NewDecoder(resp.Body).Decode(&saved); err != nil {
		t.Fatal(err)
	}
	if saved.TerminalTheme != "tokyo-night" {
		t.Fatalf("expected trimmed terminal_theme=tokyo-night, got %q", saved.TerminalTheme)
	}

	getResp, err := http.Get(ts.URL + "/api/v1/preferences")
	if err != nil {
		t.Fatal(err)
	}
	defer getResp.Body.Close()
	var loaded store.UserPreferences
	if err := json.NewDecoder(getResp.Body).Decode(&loaded); err != nil {
		t.Fatal(err)
	}
	if loaded.TerminalTheme != "tokyo-night" {
		t.Fatalf("expected persisted terminal_theme=tokyo-night on GET, got %q", loaded.TerminalTheme)
	}
}

func TestPreferencesTerminalThemeInterfaceRoundTrip(t *testing.T) {
	_, ts, _ := newTestServer(t, http.DefaultClient)

	req, err := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/preferences", strings.NewReader(`{"terminal_theme":"interface"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/v1/preferences status=%d", resp.StatusCode)
	}
	var saved store.UserPreferences
	if err := json.NewDecoder(resp.Body).Decode(&saved); err != nil {
		t.Fatal(err)
	}
	if saved.TerminalTheme != "interface" {
		t.Fatalf("expected saved terminal_theme=interface, got %q", saved.TerminalTheme)
	}

	getResp, err := http.Get(ts.URL + "/api/v1/preferences")
	if err != nil {
		t.Fatal(err)
	}
	defer getResp.Body.Close()
	var loaded store.UserPreferences
	if err := json.NewDecoder(getResp.Body).Decode(&loaded); err != nil {
		t.Fatal(err)
	}
	if loaded.TerminalTheme != "interface" {
		t.Fatalf("expected persisted terminal_theme=interface on GET, got %q", loaded.TerminalTheme)
	}
}

func TestPreferencesTerminalOptionsRoundTrip(t *testing.T) {
	_, ts, _ := newTestServer(t, http.DefaultClient)

	putPrefs := func(body string) store.UserPreferences {
		t.Helper()
		req, err := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/preferences", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT /api/v1/preferences status=%d", resp.StatusCode)
		}
		var saved store.UserPreferences
		if err := json.NewDecoder(resp.Body).Decode(&saved); err != nil {
			t.Fatal(err)
		}
		return saved
	}

	saved := putPrefs(`{"terminal_font_size":18,"terminal_cursor_style":" UNDERLINE ","terminal_cursor_blink":false,"terminal_scrollback":50000,"terminal_smooth_scroll":false,"terminal_shell":" ZSH "}`)
	if saved.TerminalFontSize != 18 || saved.TerminalCursorStyle != "underline" || saved.TerminalCursorBlink || saved.TerminalScrollback != 50000 || saved.TerminalSmoothScroll || saved.TerminalShell != "zsh" {
		t.Fatalf("unexpected normalized terminal prefs: %+v", saved)
	}

	getResp, err := http.Get(ts.URL + "/api/v1/preferences")
	if err != nil {
		t.Fatal(err)
	}
	defer getResp.Body.Close()
	var loaded store.UserPreferences
	if err := json.NewDecoder(getResp.Body).Decode(&loaded); err != nil {
		t.Fatal(err)
	}
	if loaded.TerminalFontSize != 18 || loaded.TerminalCursorStyle != "underline" || loaded.TerminalCursorBlink || loaded.TerminalScrollback != 50000 || loaded.TerminalSmoothScroll || loaded.TerminalShell != "zsh" {
		t.Fatalf("expected persisted terminal prefs, got %+v", loaded)
	}

	clamped := putPrefs(`{"terminal_font_size":99,"terminal_cursor_style":"bogus","terminal_scrollback":10,"terminal_shell":"/bin/sh"}`)
	if clamped.TerminalFontSize != 24 || clamped.TerminalCursorStyle != "block" || clamped.TerminalScrollback != 1000 || clamped.TerminalShell != "auto" {
		t.Fatalf("expected clamped terminal prefs, got %+v", clamped)
	}

	accented := putPrefs(`{"accent_color":" EMERALD ","pinned_projects":["run_m4::/Users/dev/Nex-v3"]}`)
	if accented.AccentColor != "emerald" || len(accented.PinnedProjects) != 1 || accented.PinnedProjects[0] != "run_m4::/Users/dev/Nex-v3" {
		t.Fatalf("unexpected accent/pinned_projects prefs: %+v", accented)
	}

	fallback := putPrefs(`{"accent_color":"neon-invalid"}`)
	if fallback.AccentColor != "cobalt" {
		t.Fatalf("expected invalid accent_color to normalize to cobalt, got %q", fallback.AccentColor)
	}
}

func TestRunnerBrowseDirsEndpointAndCRUDRoutes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, ts, st := newTestServer(t, http.DefaultClient)

	// Offline runner returns 502
	offResp, err := http.Get(ts.URL + "/api/v1/runners/offline-r/dirs")
	if err != nil || offResp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 for offline runner, got %v %v", offResp, err)
	}
	_ = offResp.Body.Close()

	// Connect a mock runner over /ws/runner that answers workspace.req using workspace.Service
	browseRoot := t.TempDir()
	_ = os.MkdirAll(filepath.Join(browseRoot, "project-a"), 0o755)
	_ = os.MkdirAll(filepath.Join(browseRoot, "project-b"), 0o755)
	wsSvc := workspace.NewService()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/runner"
	rws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial runner ws: %v", err)
	}
	defer rws.Close(websocket.StatusNormalClosure, "")

	hello, _ := protocol.NewEnvelope(protocol.TypeRunnerHello, protocol.RunnerHelloPayload{
		RunnerID:         "run_browse_1",
		Name:             "Local Dev",
		OS:               "darwin",
		Arch:             "arm64",
		WorkspaceDefault: browseRoot,
	})
	hb, _ := json.Marshal(hello)
	if err := rws.Write(ctx, websocket.MessageText, hb); err != nil {
		t.Fatal(err)
	}
	// Read runner.welcome
	if _, _, err := rws.Read(ctx); err != nil {
		t.Fatal(err)
	}

	// Runner RPC responder loop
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
			if req.Type == protocol.TypeWorkspaceReq {
				out, err := wsSvc.HandleRequest(ctx, browseRoot, req.Payload)
				var resp protocol.Envelope
				if err != nil {
					resp, _ = protocol.NewEnvelope(protocol.TypeError, map[string]string{"error": err.Error()})
				} else {
					resp = protocol.Envelope{Type: protocol.TypeWorkspaceResp, Payload: out}
				}
				resp.ReplyTo = req.ID
				rb, _ := json.Marshal(resp)
				_ = rws.Write(ctx, websocket.MessageText, rb)
			}
		}
	}()

	// Call GET /api/v1/runners/run_browse_1/dirs
	dirResp, err := http.Get(ts.URL + "/api/v1/runners/run_browse_1/dirs?path=" + browseRoot)
	if err != nil || dirResp.StatusCode != http.StatusOK {
		t.Fatalf("GET runner dirs failed: %v %v", dirResp, err)
	}
	dirRaw, _ := io.ReadAll(dirResp.Body)
	_ = dirResp.Body.Close()
	if !strings.Contains(string(dirRaw), "project-a") || !strings.Contains(string(dirRaw), "project-b") {
		t.Fatalf("expected project-a and project-b in browse response: %s", string(dirRaw))
	}

	// Cover Runners list + rename + sticky name across UpsertRunner, Session PATCH/GET/DELETE, Stats, Providers/Agents/Skills/Plugins/MCP CRUD + DELETE
	runResp, _ := http.Get(ts.URL + "/api/v1/runners")
	_ = runResp.Body.Close()

	renameReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/runners/run_browse_1", bytes.NewReader([]byte(`{"name":"Custom Studio Box"}`)))
	renameResp, err := http.DefaultClient.Do(renameReq)
	if err != nil || renameResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH runner rename failed: %v %v", renameResp, err)
	}
	var renamedRunner store.RunnerRecord
	_ = json.NewDecoder(renameResp.Body).Decode(&renamedRunner)
	_ = renameResp.Body.Close()
	if renamedRunner.Name != "Custom Studio Box" {
		t.Fatalf("expected renamed runner name 'Custom Studio Box', got %q", renamedRunner.Name)
	}
	// Simulate runner reconnect reporting original hostname/name; custom name must stay sticky
	if err := st.UpsertRunner(ctx, store.RunnerRecord{
		ID: "run_browse_1", Name: "OrigBoxName", Status: "online", LastSeenAt: time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	reloadedRunner, err := st.GetRunner(ctx, "run_browse_1")
	if err != nil || reloadedRunner.Name != "Custom Studio Box" {
		t.Fatalf("expected sticky runner name 'Custom Studio Box' after upsert, got %+v err=%v", reloadedRunner, err)
	}

	_ = postJSON(t, ts.URL+"/api/v1/sessions", store.SessionRecord{ID: "s_crud", RunnerID: "run_browse_1", Title: "Init"})
	patchReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/sessions/s_crud", bytes.NewReader([]byte(`{"title":"Renamed","permission_mode":"read_only"}`)))
	patchResp, err := http.DefaultClient.Do(patchReq)
	if err != nil || patchResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH session failed: %v %v", patchResp, err)
	}
	_ = patchResp.Body.Close()

	badPermReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/sessions/s_crud", bytes.NewReader([]byte(`{"permission_mode":"root_override"}`)))
	badPermResp, err := http.DefaultClient.Do(badPermReq)
	if err != nil || badPermResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for unsupported permission_mode, got %v %v", badPermResp, err)
	}
	_ = badPermResp.Body.Close()

	for _, ep := range []string{
		"/api/v1/sessions/s_crud",
		"/api/v1/sessions/s_crud/events",
		"/api/v1/sessions/s_crud/telemetry",
		"/api/v1/stats?window=7d&tz=Asia/Shanghai",
		"/api/v1/preferences",
		"/api/v1/providers",
		"/api/v1/agents",
		"/api/v1/skills",
		"/api/v1/plugins",
		"/api/v1/mcp",
		"/api/v1/cron",
	} {
		r, err := http.Get(ts.URL + ep)
		if err != nil || r.StatusCode != http.StatusOK {
			t.Fatalf("GET %s failed: %v %v", ep, r, err)
		}
		_ = r.Body.Close()
	}

	delSess, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/sessions/s_crud", nil)
	delSessResp, err := http.DefaultClient.Do(delSess)
	if err != nil || delSessResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE session failed: %v %v", delSessResp, err)
	}
	_ = delSessResp.Body.Close()
}

func TestSessionForkEndpointCopiesEventsUpToSeq(t *testing.T) {
	ctx := context.Background()
	_, ts, st := newTestServer(t, http.DefaultClient)

	_, err := st.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID: "sess_src", RunnerID: "run_offline", Title: "Original", WorkspacePath: "/tmp",
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		_, err := st.AppendSessionEvent(ctx, store.SessionEvent{
			SessionID: "sess_src",
			TurnIdx:   i,
			EventType: "message_end",
			Payload:   json.RawMessage(fmt.Sprintf(`{"message":{"role":"user","content":[{"type":"text","text":"msg %d"}]}}`, i)),
		}, false)
		if err != nil {
			t.Fatal(err)
		}
	}

	// Fork before seq 3 -> should copy only seq 1 & 2!
	rawResp := postJSON(t, ts.URL+"/api/v1/sessions/sess_src/fork", map[string]any{
		"before_seq": 3,
		"title":      "Edited Branch",
	})
	var parsed struct {
		Session      store.SessionRecord `json:"session"`
		CopiedEvents int                 `json:"copied_events"`
	}
	if err := json.Unmarshal(rawResp, &parsed); err != nil {
		t.Fatalf("unmarshal fork response: %v: %s", err, string(rawResp))
	}
	if parsed.CopiedEvents != 2 {
		t.Fatalf("expected 2 copied_events, got %+v", parsed)
	}
	if parsed.Session.Title != "Edited Branch" {
		t.Fatalf("unexpected forked title: %+v", parsed.Session)
	}
	evs, err := st.ListSessionEventsAfter(ctx, parsed.Session.ID, 0)
	if err != nil || len(evs) != 2 {
		t.Fatalf("expected 2 events in forked session, got len=%d err=%v", len(evs), err)
	}

	// Forking mid-run (after agent_start + message_end, before agent_end) MUST seal with agent_end!
	_, _ = st.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID: "sess_seal", RunnerID: "run_offline", Title: "SealTest", WorkspacePath: "/tmp",
	})
	_, _ = st.AppendSessionEvent(ctx, store.SessionEvent{SessionID: "sess_seal", TurnIdx: 1, EventType: "agent_start", Payload: json.RawMessage(`{"type":"agent_start"}`)}, false)
	_, _ = st.AppendSessionEvent(ctx, store.SessionEvent{SessionID: "sess_seal", TurnIdx: 1, EventType: "message_end", Payload: json.RawMessage(`{"message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}`)}, false)
	_, _ = st.AppendSessionEvent(ctx, store.SessionEvent{SessionID: "sess_seal", TurnIdx: 1, EventType: "turn_end", Payload: json.RawMessage(`{"type":"turn_end"}`)}, false)
	_, _ = st.AppendSessionEvent(ctx, store.SessionEvent{SessionID: "sess_seal", TurnIdx: 1, EventType: "agent_end", Payload: json.RawMessage(`{"type":"agent_end"}`)}, false)

	sealRaw := postJSON(t, ts.URL+"/api/v1/sessions/sess_seal/fork", map[string]any{"up_to_seq": 2})
	var sealParsed struct {
		Session store.SessionRecord `json:"session"`
	}
	if err := json.Unmarshal(sealRaw, &sealParsed); err != nil {
		t.Fatal(err)
	}
	sealEvs, _ := st.ListSessionEventsAfter(ctx, sealParsed.Session.ID, 0)
	if len(sealEvs) == 0 || sealEvs[len(sealEvs)-1].EventType != "agent_end" {
		t.Fatalf("expected forked session to end cleanly with agent_end, got %+v", sealEvs)
	}
}

type roundTripErr struct{}

func (roundTripErr) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, fmt.Errorf("offline test transport")
}

type rewriteModelsDevTransport struct {
	modelsDevURL string
	base         http.RoundTripper
}

func (rt rewriteModelsDevTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.String() == ai.DefaultModelsDevURL {
		cloned := req.Clone(req.Context())
		rewritten, err := http.NewRequestWithContext(req.Context(), req.Method, rt.modelsDevURL, req.Body)
		if err != nil {
			return nil, err
		}
		rewritten.Header = cloned.Header
		return rt.base.RoundTrip(rewritten)
	}
	return rt.base.RoundTrip(req)
}

func TestModelsDevCatalogCacheSharedAcrossLookupAndFetchRemote(t *testing.T) {
	var modelsDevHits int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models-dev.json":
			modelsDevHits++
			_, _ = w.Write([]byte(`{
				"google": {
					"id": "google",
					"models": {
						"gemini-4-carbon": {
							"id": "gemini-4-carbon",
							"name": "Gemini 4 Carbon",
							"reasoning": true,
							"reasoning_options": [{"type": "effort", "values": ["low", "medium", "high"]}],
							"limit": {"context": 1048576, "output": 943718}
						}
					}
				}
			}`))
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"google/gemini-4-carbon"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	client := &http.Client{
		Transport: rewriteModelsDevTransport{
			modelsDevURL: upstream.URL + "/models-dev.json",
			base:         upstream.Client().Transport,
		},
	}

	_, ts, st := newTestServer(t, client)

	// 1. First lookup fetches from models.dev and caches in memory + disk
	r1 := postJSON(t, ts.URL+"/api/v1/models/lookup", map[string]string{"model_id": "gemini-4-carbon"})
	if !strings.Contains(string(r1), `"low","medium","high"`) {
		t.Fatalf("expected gemini-4-carbon reasoning_levels from models.dev, got %s", string(r1))
	}
	if modelsDevHits != 1 {
		t.Fatalf("expected 1 models.dev fetch, got %d", modelsDevHits)
	}

	// 2. Subsequent lookup + batch lookup + /v1/models fetch-remote all reuse the cache (0 new hits!)
	_ = postJSON(t, ts.URL+"/api/v1/models/lookup", map[string]any{"model_ids": []string{"google/gemini-4-carbon"}})
	frRaw := postJSON(t, ts.URL+"/api/v1/models/fetch-remote", map[string]string{"base_url": upstream.URL + "/v1"})
	if !strings.Contains(string(frRaw), `"matched_meta"`) || !strings.Contains(string(frRaw), `"gemini-4-carbon"`) {
		t.Fatalf("expected fetch-remote to include matched_meta from cache, got %s", string(frRaw))
	}
	if modelsDevHits != 1 {
		t.Fatalf("expected cache reuse (still 1 hit), got %d", modelsDevHits)
	}

	// 3. Verify disk cache file was persisted and works on a brand-new Server instance offline
	if _, err := os.Stat(filepath.Join(st.DataDir(), modelsDevCacheFileName)); err != nil {
		t.Fatalf("expected disk cache file persisted: %v", err)
	}
	srvReloaded, err := New(Config{
		Store:      st,
		HTTPClient: &http.Client{Transport: roundTripErr{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	tsReloaded := httptest.NewServer(srvReloaded.Handler())
	defer tsReloaded.Close()

	rReload := postJSON(t, tsReloaded.URL+"/api/v1/models/lookup", map[string]string{"model_id": "gemini-4-carbon"})
	if !strings.Contains(string(rReload), `"Gemini 4 Carbon"`) {
		t.Fatalf("expected reloaded server to serve disk cache offline, got %s", string(rReload))
	}
}

func TestModelsDevURLChangeInvalidatesCacheAndCooldown(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fail.json":
			w.WriteHeader(http.StatusBadGateway)
		case "/mirror-a.json":
			_, _ = w.Write([]byte(`{
				"openai": {
					"id": "openai",
					"models": {
						"mirror-a-model": {
							"id": "mirror-a-model",
							"name": "Mirror A Model",
							"limit": {"context": 256000, "output": 32768}
						}
					}
				}
			}`))
		case "/mirror-b.json":
			_, _ = w.Write([]byte(`{
				"openai": {
					"id": "openai",
					"models": {
						"mirror-b-model": {
							"id": "mirror-b-model",
							"name": "Mirror B Model",
							"limit": {"context": 512000, "output": 65536}
						}
					}
				}
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	client := &http.Client{
		Transport: rewriteModelsDevTransport{
			modelsDevURL: upstream.URL + "/fail.json",
			base:         upstream.Client().Transport,
		},
	}
	_, ts, st := newTestServer(t, client)

	// 1. Default endpoint fails -> triggers failure cooldown and falls back to embedded seed
	rFail := postJSON(t, ts.URL+"/api/v1/models/lookup", map[string]string{"model_id": "mirror-a-model"})
	if !strings.Contains(string(rFail), `"found":false`) {
		t.Fatalf("expected miss while default URL failing, got %s", string(rFail))
	}

	// 2. Switching models_dev_url via /api/v1/preferences must immediately clear failure cooldown
	reqA, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/preferences", strings.NewReader(
		fmt.Sprintf(`{"models_dev_url":%q}`, upstream.URL+"/mirror-a.json"),
	))
	reqA.Header.Set("Content-Type", "application/json")
	respA, err := http.DefaultClient.Do(reqA)
	if err != nil || respA.StatusCode != http.StatusOK {
		t.Fatalf("PUT preferences mirror-a failed: err=%v resp=%v", err, respA)
	}
	_ = respA.Body.Close()

	rA := postJSON(t, ts.URL+"/api/v1/models/lookup", map[string]string{"model_id": "mirror-a-model"})
	if !strings.Contains(string(rA), `"Mirror A Model"`) {
		t.Fatalf("expected immediate fetch from mirror-a after preference change, got %s", string(rA))
	}
	if _, err := os.Stat(filepath.Join(st.DataDir(), modelsDevCacheFileName)); err != nil {
		t.Fatalf("expected mirror-a disk cache written: %v", err)
	}

	// 3. Switching to mirror-b must invalidate both memory and disk cache immediately
	reqB, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/preferences", strings.NewReader(
		fmt.Sprintf(`{"models_dev_url":%q}`, upstream.URL+"/mirror-b.json"),
	))
	reqB.Header.Set("Content-Type", "application/json")
	respB, err := http.DefaultClient.Do(reqB)
	if err != nil || respB.StatusCode != http.StatusOK {
		t.Fatalf("PUT preferences mirror-b failed: err=%v resp=%v", err, respB)
	}
	_ = respB.Body.Close()

	rB := postJSON(t, ts.URL+"/api/v1/models/lookup", map[string]string{"model_id": "mirror-b-model"})
	if !strings.Contains(string(rB), `"Mirror B Model"`) {
		t.Fatalf("expected immediate fetch from mirror-b after cache invalidation, got %s", string(rB))
	}
}

func TestGzipCompressionAndStaticAssetCacheHeaders(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	mockFS := fstest.MapFS{
		"index.html":          {Data: []byte("<!doctype html><html><body>Nex</body></html>")},
		"assets/app-1234.js":  {Data: []byte(strings.Repeat("console.log('nex');\n", 200))},
		"assets/app-1234.css": {Data: []byte(strings.Repeat(".nex{color:#fff;}\n", 200))},
	}
	srv, err := New(Config{
		Store:    st,
		StaticFS: mockFS,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	rawClient := &http.Client{
		Transport: &http.Transport{DisableCompression: true},
	}

	// 1. Hashed asset gets gzip encoding + immutable Cache-Control
	reqAsset, _ := http.NewRequest(http.MethodGet, ts.URL+"/assets/app-1234.js", nil)
	reqAsset.Header.Set("Accept-Encoding", "gzip")
	respAsset, err := rawClient.Do(reqAsset)
	if err != nil {
		t.Fatal(err)
	}
	defer respAsset.Body.Close()
	if respAsset.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip Content-Encoding on JS asset, got %q", respAsset.Header.Get("Content-Encoding"))
	}
	if !strings.Contains(respAsset.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("expected immutable Cache-Control on hashed asset, got %q", respAsset.Header.Get("Cache-Control"))
	}
	gr, err := gzip.NewReader(respAsset.Body)
	if err != nil {
		t.Fatalf("gzip reader failed: %v", err)
	}
	unzipped, err := io.ReadAll(gr)
	_ = gr.Close()
	if err != nil || !strings.Contains(string(unzipped), "console.log('nex')") {
		t.Fatalf("unexpected unzipped JS content: err=%v len=%d", err, len(unzipped))
	}

	// 2. JSON API endpoint gets gzip encoding when requested
	reqAPI, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/health", nil)
	reqAPI.Header.Set("Accept-Encoding", "gzip")
	respAPI, err := rawClient.Do(reqAPI)
	if err != nil {
		t.Fatal(err)
	}
	defer respAPI.Body.Close()
	if respAPI.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip Content-Encoding on JSON API, got %q", respAPI.Header.Get("Content-Encoding"))
	}

	// 3. SPA index.html uses no-cache so deployments take effect immediately
	reqIdx, _ := http.NewRequest(http.MethodGet, ts.URL+"/", nil)
	respIdx, err := rawClient.Do(reqIdx)
	if err != nil {
		t.Fatal(err)
	}
	defer respIdx.Body.Close()
	if respIdx.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("expected no-cache on index.html, got %q", respIdx.Header.Get("Cache-Control"))
	}
}

func TestSessionRenamePreservedAcrossRunnerSessionMetaReplay(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := New(Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}

	// 1. User has a session that was renamed on Server
	_, err = st.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID:       "sess_rename_keep",
		RunnerID: "run_1",
		Title:    "My Custom Renamed Title",
		Status:   "idle",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 2. Runner sends agent_start with stale local SessionMeta carrying the old title
	stalePayload, _ := json.Marshal(map[string]any{
		"type": "agent_start",
		"session_meta": store.SessionRecord{
			ID:       "sess_rename_keep",
			RunnerID: "run_1",
			Title:    "Old Stale Runner Title",
			Status:   "running",
		},
	})
	rc := &runnerConn{id: "run_1"}
	env, err := protocol.NewEnvelope(protocol.TypeSessionEvent, store.SessionEvent{
		SessionID: "sess_rename_keep",
		Seq:       1,
		EventType: "agent_start",
		Payload:   stalePayload,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.ingestRunnerSessionEvent(ctx, rc, env)

	// 3. Server must preserve the renamed title while still updating status
	got, err := st.GetSession(ctx, "sess_rename_keep")
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "My Custom Renamed Title" {
		t.Fatalf("expected renamed title to be preserved, got %q", got.Title)
	}
	if got.Status != "running" {
		t.Fatalf("expected status to update to running, got %q", got.Status)
	}
}

func TestProviderAllowedRunnersFiltersConfigSnapshot(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	_ = st.UpsertProvider(ctx, store.ProviderRecord{
		ID:      "global-prov",
		Name:    "Global",
		Driver:  ai.DriverOpenAIChat,
		BaseURL: "https://api.example.com/v1",
		APIKey:  "sk-global",
		Enabled: true,
	})
	_ = st.UpsertProvider(ctx, store.ProviderRecord{
		ID:               "lan-ollama",
		Name:             "LAN Ollama",
		Driver:           ai.DriverOpenAIChat,
		BaseURL:          "http://127.0.0.1:11434/v1",
		APIKey:           "sk-lan-secret",
		AllowedRunnerIDs: []string{"run_gpu"},
		Enabled:          true,
	})
	_ = st.UpsertModelsBatch(ctx, []ai.ModelMeta{
		{ID: "gpt-4o", ProviderID: "global-prov", DisplayName: "GPT-4o", Source: "custom"},
		{ID: "qwen3-coder", ProviderID: "lan-ollama", DisplayName: "Qwen3 Coder", Source: "custom"},
	}, true)

	srv, err := New(Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}

	snapGPU, err := srv.buildConfigSnapshot(ctx, "run_gpu")
	if err != nil {
		t.Fatal(err)
	}
	if len(snapGPU.Providers) != 2 || len(snapGPU.Models) != 2 {
		t.Fatalf("expected run_gpu to see 2 providers & 2 models, got %d providers, %d models", len(snapGPU.Providers), len(snapGPU.Models))
	}

	snapOther, err := srv.buildConfigSnapshot(ctx, "run_laptop")
	if err != nil {
		t.Fatal(err)
	}
	if len(snapOther.Providers) != 1 || snapOther.Providers[0].ID != "global-prov" {
		t.Fatalf("expected run_laptop to only see global-prov, got %+v", snapOther.Providers)
	}
	if len(snapOther.Models) != 1 || snapOther.Models[0].ProviderID != "global-prov" {
		t.Fatalf("expected run_laptop to only see global-prov models, got %+v", snapOther.Models)
	}
}

func TestMCPTargetRunnersAndShareRemoteSnapshot(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	_ = st.UpsertMCPServer(ctx, store.MCPServerRecord{Name: "everywhere", Command: "npx", Enabled: true})
	_ = st.UpsertMCPServer(ctx, store.MCPServerRecord{
		Name: "ida", Command: "uvx", Env: map[string]string{"TOKEN": "secret"},
		TargetRunners: []string{"run_mac"}, ShareRemote: true, Enabled: true,
	})
	_ = st.UpsertMCPServer(ctx, store.MCPServerRecord{
		Name: "private", Command: "local-only", TargetRunners: []string{"run_mac"}, Enabled: true,
	})

	srv, err := New(Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	byName := func(runnerID string) map[string]store.MCPServerRecord {
		snap, err := srv.buildConfigSnapshot(ctx, runnerID)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]store.MCPServerRecord{}
		for _, m := range snap.MCPServers {
			out[m.Name] = m
		}
		return out
	}

	mac := byName("run_mac")
	if len(mac) != 3 || mac["ida"].HostMode != "runner_local" || mac["ida"].Command != "uvx" || mac["ida"].Env["TOKEN"] != "secret" {
		t.Fatalf("install runner must receive full local config for all 3 MCPs, got %+v", mac)
	}
	if !mac["ida"].ShareRemote {
		t.Fatalf("share_remote must round-trip through store, got %+v", mac["ida"])
	}

	linux := byName("run_linux")
	if _, ok := linux["private"]; ok {
		t.Fatalf("unshared MCP must not reach non-install runners")
	}
	if linux["everywhere"].HostMode != "runner_local" {
		t.Fatalf("MCP without target runners is installed everywhere, got %+v", linux["everywhere"])
	}
	relay, ok := linux["ida"]
	if !ok || relay.HostMode != store.MCPHostModeRunnerRelay {
		t.Fatalf("shared MCP must reach other runners as relay entry, got %+v", linux)
	}
	if relay.Command != "" || len(relay.Env) != 0 || relay.URL != "" || len(relay.Headers) != 0 {
		t.Fatalf("relay entry must not leak install runner command/env/url/headers: %+v", relay)
	}
}

func TestModelsAutoCompactThresholdClampingAndSnapshot(t *testing.T) {
	srv, ts, _ := newTestServer(t, http.DefaultClient)

	_ = postJSON(t, ts.URL+"/api/v1/providers", store.ProviderRecord{
		ID: "p_compact", Name: "P Compact", Driver: ai.DriverOpenAIResponses, BaseURL: "https://example.com/v1", Enabled: true,
	})

	cases := []struct {
		id   string
		in   int
		want int
	}{
		{id: "m_low", in: 5, want: 10},
		{id: "m_tiered", in: 24, want: 24},
		{id: "m_high", in: 99, want: 95},
		{id: "m_neg", in: -5, want: 0},
		{id: "m_custom", in: 55, want: 55},
	}

	for _, tc := range cases {
		tiers := []ai.PricingTier(nil)
		if tc.id == "m_tiered" {
			tiers = []ai.PricingTier{{ContextOverTokens: 272000, InputPer1M: 5, OutputPer1M: 22.5, CacheReadPer1M: 0.5}}
		}
		raw := postJSON(t, ts.URL+"/api/v1/models", ai.ModelMeta{
			ID:                      tc.id,
			ProviderID:              "p_compact",
			DisplayName:             tc.id,
			ContextWindow:           1050000,
			AutoCompactThresholdPct: tc.in,
			Pricing:                 ai.ModelPricing{InputPer1M: 2.5, OutputPer1M: 15, CacheReadPer1M: 0.25, Tiers: tiers},
		})
		var saved ai.ModelMeta
		if err := json.Unmarshal(raw, &saved); err != nil {
			t.Fatalf("unmarshal saved model %s: %v", tc.id, err)
		}
		if saved.AutoCompactThresholdPct != tc.want {
			t.Fatalf("model %s: expected response AutoCompactThresholdPct=%d, got %d", tc.id, tc.want, saved.AutoCompactThresholdPct)
		}
	}

	snap, err := srv.buildConfigSnapshot(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	gotByID := map[string]ai.ModelMeta{}
	for _, m := range snap.Models {
		if m.ProviderID == "p_compact" {
			gotByID[m.ID] = m
		}
	}
	for _, tc := range cases {
		if gotByID[tc.id].AutoCompactThresholdPct != tc.want {
			t.Fatalf("snapshot model %s: expected AutoCompactThresholdPct=%d, got %d", tc.id, tc.want, gotByID[tc.id].AutoCompactThresholdPct)
		}
	}
	if len(gotByID["m_tiered"].Pricing.Tiers) != 1 || gotByID["m_tiered"].Pricing.Tiers[0].ContextOverTokens != 272000 {
		t.Fatalf("expected snapshot model m_tiered pricing tiers preserved, got %+v", gotByID["m_tiered"].Pricing)
	}
}

func TestBackfillExistingModelsPricingAndCompact(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	// Pre-populate legacy DB rows BEFORE constructing Server (simulating upgrade from an older version).
	if err := st.UpsertProvider(ctx, store.ProviderRecord{
		ID: "my-proxy", Name: "My Proxy", Driver: ai.DriverOpenAIResponses, BaseURL: "https://proxy.example.com/v1", APIKey: "sk", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertModelsBatch(ctx, []ai.ModelMeta{
		// 1. Existing default-threshold model under custom provider ID -> must backfill tiers & 24%
		{
			ID: "openai/gpt-5.4", ProviderID: "my-proxy", DisplayName: "GPT-5.4", Source: "models.dev",
			ContextWindow: 1050000, MaxOutputTokens: 128000, AutoCompactThresholdPct: 0,
			Pricing: ai.ModelPricing{InputPer1M: 2.5, OutputPer1M: 15, CacheReadPer1M: 0.25},
		},
		// 2. Existing custom-threshold model (60%) -> keep 60%, backfill tiers
		{
			ID: "gpt-5.5", ProviderID: "my-proxy", DisplayName: "GPT-5.5", Source: "custom",
			ContextWindow: 1050000, MaxOutputTokens: 128000, AutoCompactThresholdPct: 60,
			Pricing: ai.ModelPricing{InputPer1M: 5, OutputPer1M: 30, CacheReadPer1M: 0.5},
		},
		// 3. Existing model explicitly reset to 80% -> must stay 80% across startup & sync
		{
			ID: "gpt-5.6", ProviderID: "my-proxy", DisplayName: "GPT-5.6", Source: "custom",
			ContextWindow: 1050000, MaxOutputTokens: 128000, AutoCompactThresholdPct: 80,
			Pricing: ai.ModelPricing{InputPer1M: 5, OutputPer1M: 30, CacheReadPer1M: 0.5},
		},
		// 4. Existing model with manually narrowed 200k window -> keep 0 (default 80%), do NOT drop to 24%
		{
			ID: "gpt-6-sol", ProviderID: "my-proxy", DisplayName: "GPT-6 Sol (200k)", Source: "custom",
			ContextWindow: 200000, MaxOutputTokens: 64000, AutoCompactThresholdPct: 0,
			Pricing: ai.ModelPricing{InputPer1M: 2, OutputPer1M: 10, CacheReadPer1M: 0.2},
		},
		// 5. Existing model not present in embedded seed -> will be backfilled on live /api/v1/models/sync
		{
			ID: "custom-future-1m", ProviderID: "my-proxy", DisplayName: "Future 1M", Source: "models.dev",
			ContextWindow: 1000000, MaxOutputTokens: 65536, AutoCompactThresholdPct: 0,
			Pricing: ai.ModelPricing{},
		},
	}, true); err != nil {
		t.Fatal(err)
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
			"openai": {
				"id": "openai",
				"models": {
					"custom-future-1m": {
						"id": "custom-future-1m",
						"name": "Future 1M",
						"limit": {"context": 1000000, "output": 65536},
						"cost": {
							"input": 2, "output": 10, "cache_read": 0.2,
							"tiers": [{"input": 4, "output": 15, "cache_read": 0.4, "tier": {"type": "context", "size": 250000}}]
						}
					}
				}
			}
		}`))
	}))
	defer upstream.Close()

	// Starting Server runs startup backfill using the embedded seed (no network calls).
	srv, err := New(Config{Store: st, HTTPClient: upstream.Client()})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	m54, err := st.GetModel(ctx, "my-proxy", "openai/gpt-5.4")
	if err != nil || m54.AutoCompactThresholdPct != 24 || len(m54.Pricing.Tiers) == 0 {
		t.Fatalf("expected openai/gpt-5.4 backfilled to 24%% with tiers, got %+v err=%v", m54, err)
	}
	m55, err := st.GetModel(ctx, "my-proxy", "gpt-5.5")
	if err != nil || m55.AutoCompactThresholdPct != 60 || len(m55.Pricing.Tiers) == 0 {
		t.Fatalf("expected gpt-5.5 to keep custom 60%% and backfill tiers, got %+v err=%v", m55, err)
	}
	m56, err := st.GetModel(ctx, "my-proxy", "gpt-5.6")
	if err != nil || m56.AutoCompactThresholdPct != 80 {
		t.Fatalf("expected gpt-5.6 explicit 80%% preserved, got %+v err=%v", m56, err)
	}
	m6, err := st.GetModel(ctx, "my-proxy", "gpt-6-sol")
	if err != nil || m6.AutoCompactThresholdPct != 0 {
		t.Fatalf("expected 200k-capped gpt-6-sol to stay default 0, got %+v err=%v", m6, err)
	}

	// Live /api/v1/models/sync backfills models not in embedded seed too (including zero-pricing models).
	_ = postJSON(t, ts.URL+"/api/v1/models/sync", map[string]string{"url": upstream.URL + "/api.json"})
	mf, err := st.GetModel(ctx, "my-proxy", "custom-future-1m")
	if err != nil || mf.AutoCompactThresholdPct != 23 || len(mf.Pricing.Tiers) != 1 || mf.Pricing.InputPer1M != 2 {
		t.Fatalf("expected custom-future-1m backfilled via sync to 23%% with pricing+tiers, got %+v err=%v", mf, err)
	}
	// Explicit 80% still untouched after sync.
	m56After, _ := st.GetModel(ctx, "my-proxy", "gpt-5.6")
	if m56After.AutoCompactThresholdPct != 80 {
		t.Fatalf("expected gpt-5.6 explicit 80%% preserved after sync, got %+v", m56After)
	}
}

func TestWebSearchPreferencesRoundTripAndSnapshot(t *testing.T) {
	srv, ts, _ := newTestServer(t, http.DefaultClient)

	_ = postJSON(t, ts.URL+"/api/v1/providers", store.ProviderRecord{
		ID: "ds", Name: "DeepSeek", Driver: ai.DriverOpenAIChat, BaseURL: "https://api.deepseek.com/v1", APIKey: "sk-ds", Enabled: true,
	})
	_ = postJSON(t, ts.URL+"/api/v1/providers", store.ProviderRecord{
		ID: "or", Name: "OpenRouter", Driver: ai.DriverOpenAIChat, BaseURL: "https://openrouter.ai/api/v1", APIKey: "sk-or", Enabled: true,
	})

	// 1. Default preferences (auto) reuse the configured DeepSeek official credentials.
	snap, err := srv.buildConfigSnapshot(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if snap.WebSearchSettings == nil || snap.WebSearchSettings.Backend != "deepseek" ||
		snap.WebSearchSettings.DeepSeekProviderID != "ds" || snap.WebSearchSettings.DeepSeekSearchPath != "tools/search" {
		t.Fatalf("expected automatic DeepSeek reuse in snapshot, got %+v", snap.WebSearchSettings)
	}

	statusResp, err := http.Get(ts.URL + "/api/v1/websearch/status")
	if err != nil {
		t.Fatal(err)
	}
	defer statusResp.Body.Close()
	var status struct {
		ConfiguredBackend string `json:"configured_backend"`
		Backend           string `json:"backend"`
		ProviderID        string `json:"provider_id"`
		ProviderName      string `json:"provider_name"`
	}
	if err := json.NewDecoder(statusResp.Body).Decode(&status); err != nil {
		t.Fatal(err)
	}
	if status.ConfiguredBackend != "auto" || status.Backend != "deepseek" || status.ProviderID != "ds" || status.ProviderName != "DeepSeek" {
		t.Fatalf("unexpected websearch status: %+v", status)
	}

	// 2. The backend is normalized and the bound provider survives.
	putPrefs := func(body string) store.UserPreferences {
		t.Helper()
		req, err := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/preferences", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT /api/v1/preferences status=%d", resp.StatusCode)
		}
		var saved store.UserPreferences
		if err := json.NewDecoder(resp.Body).Decode(&saved); err != nil {
			t.Fatal(err)
		}
		return saved
	}
	saved := putPrefs(`{"web_search_backend":" DeepSeek ","web_search_provider_id":" ds ","web_search_searx_url":" http://searx.local/search "}`)
	if saved.WebSearchBackend != "deepseek" || saved.WebSearchProviderID != "ds" || saved.WebSearchSearxURL != "http://searx.local/search" {
		t.Fatalf("unexpected web search prefs: %+v", saved)
	}
	snap, err = srv.buildConfigSnapshot(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if snap.WebSearchSettings == nil || snap.WebSearchSettings.Backend != "deepseek" ||
		snap.WebSearchSettings.DeepSeekProviderID != "ds" || snap.WebSearchSettings.DeepSeekSearchPath != "tools/search" {
		t.Fatalf("unexpected ConfigSnapshot.WebSearchSettings: %+v", snap.WebSearchSettings)
	}

	// 3. A stale binding (third-party provider) falls back to auto-discovery, not to DuckDuckGo.
	_ = putPrefs(`{"web_search_backend":"deepseek","web_search_provider_id":"or","web_search_searx_url":""}`)
	snap, err = srv.buildConfigSnapshot(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if snap.WebSearchSettings == nil || snap.WebSearchSettings.Backend != "deepseek" || snap.WebSearchSettings.DeepSeekProviderID != "ds" {
		t.Fatalf("expected auto-discovery fallback for non-official binding: %+v", snap.WebSearchSettings)
	}

	// 4. An explicit DuckDuckGo choice is respected even with DeepSeek configured.
	_ = putPrefs(`{"web_search_backend":"duckduckgo"}`)
	snap, err = srv.buildConfigSnapshot(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if snap.WebSearchSettings == nil || snap.WebSearchSettings.Backend != "duckduckgo" || snap.WebSearchSettings.DeepSeekProviderID != "" {
		t.Fatalf("expected duckduckgo snapshot, got %+v", snap.WebSearchSettings)
	}

	// 5. An unknown backend normalizes to auto on save.
	saved = putPrefs(`{"web_search_backend":"bogus"}`)
	if saved.WebSearchBackend != "auto" {
		t.Fatalf("expected unknown backend to normalize to auto, got %q", saved.WebSearchBackend)
	}

	// 6. Disabling the official provider drops back to the default backend.
	_ = postJSON(t, ts.URL+"/api/v1/providers", store.ProviderRecord{
		ID: "ds", Name: "DeepSeek", Driver: ai.DriverOpenAIChat, BaseURL: "https://api.deepseek.com/v1", Enabled: false,
	})
	snap, err = srv.buildConfigSnapshot(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if snap.WebSearchSettings == nil || snap.WebSearchSettings.Backend != "auto" || snap.WebSearchSettings.DeepSeekProviderID != "" {
		t.Fatalf("expected default backend once DeepSeek is disabled: %+v", snap.WebSearchSettings)
	}
}

func TestMagpieDetectSetupAndClearProviderModels(t *testing.T) {
	probeHits := 0
	magpieSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		probeHits++
		writeJSON(w, http.StatusOK, map[string]any{
			"data": []map[string]string{
				{"id": "auto/claude-sonnet-4-5"},
				{"id": "gpt-5.2"},
				{"id": "gpt-5.2"}, // duplicate should be deduped
				{"id": "local-custom-router-v1"},
			},
		})
	}))
	defer magpieSrv.Close()

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := New(Config{
		Store:         st,
		PublicBaseURL: "http://localhost:8080",
		HTTPClient:    magpieSrv.Client(),
		MagpieBaseURL: magpieSrv.URL + "/v1",
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. With no providers configured, detect finds local Magpie and returns deduped models.
	resp, err := http.Get(ts.URL + "/api/v1/providers/magpie/detect")
	if err != nil {
		t.Fatal(err)
	}
	var detectRes struct {
		Available    bool     `json:"available"`
		HasProviders bool     `json:"has_providers"`
		BaseURL      string   `json:"base_url"`
		Name         string   `json:"name"`
		Driver       string   `json:"driver"`
		Models       []string `json:"models"`
		ModelCount   int      `json:"model_count"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&detectRes); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("detect status=%d", resp.StatusCode)
	}
	if !detectRes.Available || detectRes.HasProviders || detectRes.Name != "Magpie" || detectRes.Driver != string(ai.DriverOpenAIResponses) || detectRes.ModelCount != 3 {
		t.Fatalf("unexpected detect result: %+v", detectRes)
	}

	// 2. Setup creates provider "Magpie" and imports all models with auto-completed metadata.
	raw := postJSON(t, ts.URL+"/api/v1/providers/magpie/setup", map[string]any{})
	var setupRes struct {
		Provider     store.ProviderRecord `json:"provider"`
		Models       []ai.ModelMeta       `json:"models"`
		AddedCount   int                  `json:"added_count"`
		MatchedCount int                  `json:"matched_count"`
	}
	if err := json.Unmarshal(raw, &setupRes); err != nil {
		t.Fatal(err)
	}
	if setupRes.Provider.ID != "magpie" || setupRes.Provider.Name != "Magpie" || setupRes.Provider.Driver != ai.DriverOpenAIResponses || setupRes.Provider.BaseURL != magpieSrv.URL+"/v1" {
		t.Fatalf("unexpected magpie provider: %+v", setupRes.Provider)
	}
	if setupRes.AddedCount != 3 || setupRes.MatchedCount < 1 {
		t.Fatalf("expected 3 added models and >=1 catalog match, got added=%d matched=%d", setupRes.AddedCount, setupRes.MatchedCount)
	}
	storedModels, err := st.ListModels(context.Background(), "magpie")
	if err != nil {
		t.Fatal(err)
	}
	if len(storedModels) != 3 {
		t.Fatalf("expected 3 stored models for magpie, got %d", len(storedModels))
	}
	byID := map[string]ai.ModelMeta{}
	for _, m := range storedModels {
		byID[m.ID] = m
	}
	if byID["local-custom-router-v1"].ContextWindow != 128000 || !byID["local-custom-router-v1"].SupportsTools {
		t.Fatalf("unexpected fallback metadata for custom model: %+v", byID["local-custom-router-v1"])
	}

	// 3. Once a provider exists, detect short-circuits without probing Magpie.
	hitsBefore := probeHits
	resp2, err := http.Get(ts.URL + "/api/v1/providers/magpie/detect")
	if err != nil {
		t.Fatal(err)
	}
	var detectAfter struct {
		Available    bool `json:"available"`
		HasProviders bool `json:"has_providers"`
	}
	if err := json.NewDecoder(resp2.Body).Decode(&detectAfter); err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if detectAfter.Available || !detectAfter.HasProviders || probeHits != hitsBefore {
		t.Fatalf("expected detect to skip probing when providers exist: %+v (hits %d -> %d)", detectAfter, hitsBefore, probeHits)
	}

	// 4. Add a second provider with its own model, then DELETE /api/v1/models?provider_id=magpie.
	_ = postJSON(t, ts.URL+"/api/v1/providers", store.ProviderRecord{
		ID: "other", Name: "Other", Driver: ai.DriverOpenAIChat, BaseURL: "https://example.com/v1", Enabled: true,
	})
	_ = postJSON(t, ts.URL+"/api/v1/models", ai.ModelMeta{
		ID: "other-model", ProviderID: "other", DisplayName: "Other Model", ContextWindow: 64000, MaxOutputTokens: 4096,
	})

	// Missing provider_id returns 400.
	badReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/models", nil)
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 when provider_id missing, got %d", badResp.StatusCode)
	}

	// Clearing magpie models removes only magpie models and leaves other provider untouched.
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/models?provider_id=magpie", nil)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	var delRes struct {
		Deleted    int64  `json:"deleted"`
		ProviderID string `json:"provider_id"`
	}
	if err := json.NewDecoder(delResp.Body).Decode(&delRes); err != nil {
		t.Fatal(err)
	}
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK || delRes.Deleted != 3 || delRes.ProviderID != "magpie" {
		t.Fatalf("unexpected bulk delete response: status=%d body=%+v", delResp.StatusCode, delRes)
	}
	remainingMagpie, _ := st.ListModels(context.Background(), "magpie")
	remainingOther, _ := st.ListModels(context.Background(), "other")
	if len(remainingMagpie) != 0 || len(remainingOther) != 1 {
		t.Fatalf("expected 0 magpie models and 1 other model, got %d and %d", len(remainingMagpie), len(remainingOther))
	}
}

func TestDeleteAllArchivedSessionsEndpoint(t *testing.T) {
	_, ts, st := newTestServer(t, nil)
	ctx := context.Background()

	now := time.Now().UnixMilli()
	for i, sid := range []string{"sess_arch_1", "sess_arch_2"} {
		if _, err := st.CreateOrUpdateSession(ctx, store.SessionRecord{
			ID:           sid,
			RunnerID:     "run_local",
			Title:        fmt.Sprintf("Archived %d", i+1),
			Status:       "idle",
			CreatedAt:    now - 10_000,
			UpdatedAt:    now - 5_000,
			LastActiveAt: now - 5_000,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.AppendSessionEvent(ctx, store.SessionEvent{
			SessionID: sid,
			EventType: "message_end",
			Payload:   json.RawMessage(`{"message":{"role":"user","content":[{"type":"text","text":"hello archive"}]}}`),
		}, false); err != nil {
			t.Fatal(err)
		}
		if err := st.ArchiveSession(ctx, sid); err != nil {
			t.Fatal(err)
		}
	}

	// Verify GET /api/v1/archives returns archived_at and last_active_at.
	listResp, err := http.Get(ts.URL + "/api/v1/archives")
	if err != nil {
		t.Fatal(err)
	}
	var archived []store.ArchivedSessionRecord
	if err := json.NewDecoder(listResp.Body).Decode(&archived); err != nil {
		t.Fatal(err)
	}
	listResp.Body.Close()
	if len(archived) != 2 {
		t.Fatalf("expected 2 archived sessions, got %d", len(archived))
	}
	if archived[0].ArchivedAt <= 0 || archived[0].LastActiveAt <= 0 {
		t.Fatalf("expected positive archived_at and last_active_at, got %+v", archived[0])
	}

	// Verify GET /api/v1/archives/{id}/events returns stored preview events.
	evResp, err := http.Get(ts.URL + "/api/v1/archives/sess_arch_1/events")
	if err != nil {
		t.Fatal(err)
	}
	var evs []store.SessionEvent
	if err := json.NewDecoder(evResp.Body).Decode(&evs); err != nil {
		t.Fatal(err)
	}
	evResp.Body.Close()
	if len(evs) != 1 || evs[0].EventType != "message_end" {
		t.Fatalf("expected 1 message_end event for preview, got %+v", evs)
	}

	// Verify DELETE /api/v1/archives permanently deletes all archived sessions.
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/archives", nil)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	var delRes struct {
		Deleted int `json:"deleted"`
	}
	if err := json.NewDecoder(delResp.Body).Decode(&delRes); err != nil {
		t.Fatal(err)
	}
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK || delRes.Deleted != 2 {
		t.Fatalf("expected 200 with deleted=2, got status=%d body=%+v", delResp.StatusCode, delRes)
	}

	remaining, err := st.ListArchivedSessions(ctx, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 0 {
		t.Fatalf("expected 0 archived sessions after delete all, got %d", len(remaining))
	}
}

func TestCustomThemePreferences(t *testing.T) {
	_, ts, st := newTestServer(t, http.DefaultClient)
	const colors = `{"background":"#ffffff","sidebar":"#f4f5f7","surface":"#ffffff","foreground":"#18181b","secondary":"#454c59","accent":"#2256b5","selection":"#dee8fc","border":"#d7dbe3"}`
	theme := `{"id":"custom-a","name":"Nex copy","light":` + colors + `,"dark":` + colors + `}`
	put := func(data string, want int) {
		t.Helper()
		resp, err := http.Post(ts.URL+"/api/v1/preferences", "application/json", strings.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("got %s, want %d", resp.Status, want)
		}
	}
	put(`{"interface_theme":"custom-a","custom_themes":[`+theme+`]}`, http.StatusOK)
	put(`{"theme":"dark"}`, http.StatusOK)
	for _, bad := range []string{
		strings.Replace(theme, "custom-a", "classic", 1), theme + "," + theme,
		strings.Replace(theme, "#ffffff", "url(test)", 1), strings.Replace(theme, colors, `{}`, 1),
	} {
		put(`{"custom_themes":[`+bad+`]}`, http.StatusBadRequest)
	}
	prefs, err := st.GetUserPreferences(context.Background())
	if err != nil || len(prefs.CustomThemes) != 1 || prefs.CustomThemes[0].ID != prefs.InterfaceTheme || prefs.CustomThemes[0].Light["background"] != "#ffffff" {
		t.Fatalf("custom theme not preserved: %v", err)
	}
	put(`{"custom_themes":[],"interface_theme":"classic"}`, http.StatusOK)
	prefs, err = st.GetUserPreferences(context.Background())
	if err != nil || len(prefs.CustomThemes) != 0 {
		t.Fatalf("theme not removed: %v", err)
	}
}

func TestInterfaceThemePreference(t *testing.T) {
	_, ts, _ := newTestServer(t, http.DefaultClient)
	req, err := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/preferences", strings.NewReader(`{"interface_theme":"paper","theme":"system","accent_color":"theme"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatal(resp.Status)
	}
	resp, err = http.Get(ts.URL + "/api/v1/preferences")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var prefs store.UserPreferences
	if err := json.NewDecoder(resp.Body).Decode(&prefs); err != nil {
		t.Fatal(err)
	}
	if prefs.InterfaceTheme != "paper" || prefs.AccentColor != "theme" || prefs.Theme != "system" {
		t.Fatal("theme preference not persisted")
	}
}

func TestForkAsyncMetadataChunkingAndArchiveResponseRecord(t *testing.T) {
	ctx := context.Background()
	srv, ts, st := newTestServer(t, http.DefaultClient)

	_, err := st.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID:             "sess_acp_api",
		RunnerID:       "run_offline_fork",
		Title:          "ACP API Source",
		WorkspacePath:  "/repo/wt",
		WorktreeID:     "wt_42",
		ProjectPath:    "/repo",
		ProviderID:     "acp:claude",
		ModelID:        "default",
		ThinkingEffort: "medium",
		AcpMode:        "bypassPermissions",
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		_, _ = st.AppendSessionEvent(ctx, store.SessionEvent{
			SessionID: "sess_acp_api",
			TurnIdx:   i,
			EventType: "message_end",
			Payload:   json.RawMessage(fmt.Sprintf(`{"message":{"role":"user","content":[{"type":"text","text":"msg %d"}]}}`, i)),
		}, false)
	}

	rawFork := postJSON(t, ts.URL+"/api/v1/sessions/sess_acp_api/fork", map[string]any{})
	var forkResp struct {
		Session      store.SessionRecord `json:"session"`
		CopiedEvents int                 `json:"copied_events"`
	}
	if err := json.Unmarshal(rawFork, &forkResp); err != nil {
		t.Fatalf("unmarshal fork response: %v", err)
	}
	if forkResp.CopiedEvents != 2 {
		t.Fatalf("expected 2 copied_events, got %d", forkResp.CopiedEvents)
	}
	if forkResp.Session.AcpMode != "bypassPermissions" || forkResp.Session.WorktreeID != "wt_42" ||
		forkResp.Session.ProjectPath != "/repo" || forkResp.Session.ThinkingEffort != "medium" {
		t.Fatalf("expected fork endpoint to preserve session metadata, got %+v", forkResp.Session)
	}
	meta, hasMeta := srv.loadSessionForkMeta(ctx, forkResp.Session.ID)
	if !hasMeta || meta.SourceSessionID != "sess_acp_api" || !meta.ForkAtTip {
		t.Fatalf("expected persisted fork meta (source=sess_acp_api, at_tip=true), got meta=%+v has=%v", meta, hasMeta)
	}

	// Verify chunkSessionEvents splits oversized event histories cleanly into bounded chunks.
	bigPayload := json.RawMessage(`{"data":"` + strings.Repeat("a", 600) + `"}`)
	bigEvs := []store.SessionEvent{
		{SessionID: "s", Seq: 1, EventType: "message_end", Payload: bigPayload},
		{SessionID: "s", Seq: 2, EventType: "message_end", Payload: bigPayload},
		{SessionID: "s", Seq: 3, EventType: "message_end", Payload: bigPayload},
	}
	chunks := chunkSessionEvents(bigEvs, 1000)
	if len(chunks) != 3 {
		t.Fatalf("expected 3 chunks for 1000-byte budget, got %d", len(chunks))
	}

	// Verify POST /api/v1/sessions/{id}/archive returns the archived session record directly.
	rawArch := postJSON(t, ts.URL+"/api/v1/sessions/"+forkResp.Session.ID+"/archive", nil)
	var archResp struct {
		Archived  bool                        `json:"archived"`
		SessionID string                      `json:"session_id"`
		Session   store.ArchivedSessionRecord `json:"session"`
	}
	if err := json.Unmarshal(rawArch, &archResp); err != nil {
		t.Fatalf("unmarshal archive response: %v: %s", err, string(rawArch))
	}
	if !archResp.Archived || archResp.SessionID != forkResp.Session.ID ||
		archResp.Session.ID != forkResp.Session.ID || archResp.Session.Status != "archived" || archResp.Session.ArchivedAt <= 0 {
		t.Fatalf("unexpected archive response: %+v", archResp)
	}
}
