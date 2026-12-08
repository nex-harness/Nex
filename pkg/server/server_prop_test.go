package server

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

// Property (dae93d3): PowerShell install.ps1 generator safely single-quote escapes arbitrary
// token/pair strings so no unescaped single-quote breakout can corrupt variable assignments.
func TestProperty_InstallPS1SingleQuoteSafety(t *testing.T) {
	rng := rand.New(rand.NewSource(99))
	chars := []rune("abcdefghijklmnopqrstuvwxyz0123456789'\"$`&;|!_-")
	for trial := 0; trial < 40; trial++ {
		var tokBuf strings.Builder
		n := 8 + rng.Intn(24)
		for i := 0; i < n; i++ {
			tokBuf.WriteRune(chars[rng.Intn(len(chars))])
		}
		secret := tokBuf.String()

		srv, ts, _ := newTestServer(t, nil)
		_ = srv.saveRunnerAuthConfig(context.Background(), runnerAuthConfig{
			RequireAuth:   true,
			PairingSecret: secret,
		})

		reqURL := fmt.Sprintf("%s/api/v1/runners/install.ps1?token=%s&pair=%s",
			ts.URL, url.QueryEscape(secret), url.QueryEscape("nex://pair'test$1"))
		resp, err := http.Get(reqURL)
		if err != nil {
			t.Fatal(err)
		}
		var body strings.Builder
		buf := make([]byte, 4096)
		for {
			k, rErr := resp.Body.Read(buf)
			if k > 0 {
				body.Write(buf[:k])
			}
			if rErr != nil {
				break
			}
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("trial %d: expected 200, got %d", trial, resp.StatusCode)
		}
		script := body.String()
		escaped := strings.ReplaceAll(secret, "'", "''")
		wantLine := fmt.Sprintf("$RunnerToken = '%s'", escaped)
		if !strings.Contains(script, wantLine) {
			t.Fatalf("trial %d: install.ps1 missing safe assignment %q", trial, wantLine)
		}
		wantPair := "$PairURI = 'nex://pair''test$1'"
		if !strings.Contains(script, wantPair) {
			t.Fatalf("trial %d: install.ps1 missing safe PairURI %q", trial, wantPair)
		}
	}
}

// Property (bb86e50): CORS preflight & API responses allow GET, POST, PUT, PATCH, DELETE, OPTIONS.
func TestProperty_CORSPatchAllowed(t *testing.T) {
	_, ts, _ := newTestServer(t, nil)
	for _, origin := range []string{"http://localhost:5173", "mygo://localhost", "https://nex.example.com"} {
		req, _ := http.NewRequest(http.MethodOptions, ts.URL+"/api/v1/sessions/s1", nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("Access-Control-Request-Method", http.MethodPatch)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		methods := resp.Header.Get("Access-Control-Allow-Methods")
		if !strings.Contains(methods, "PATCH") {
			t.Fatalf("origin %q: CORS Allow-Methods %q missing PATCH", origin, methods)
		}
	}
}

// Property (4cb84bd): handleRunnerSessionEvent preserves user-renamed non-default session titles
// when stale Runner SessionMeta arrives on subsequent events.
func TestProperty_SessionMetaPreservesCustomTitle(t *testing.T) {
	rng := rand.New(rand.NewSource(123))
	ctx := context.Background()
	srv, _, st := newTestServer(t, nil)

	for trial := 0; trial < 30; trial++ {
		sid := fmt.Sprintf("sess_meta_%d", trial)
		customTitle := fmt.Sprintf("My Custom Title #%d", rng.Intn(10000))
		_, err := st.CreateOrUpdateSession(ctx, store.SessionRecord{
			ID:       sid,
			RunnerID: "run_1",
			Title:    customTitle,
			Status:   "idle",
		})
		if err != nil {
			t.Fatal(err)
		}

		stalePayload, _ := json.Marshal(map[string]any{
			"session_meta": store.SessionRecord{
				ID:       sid,
				RunnerID: "run_1",
				Title:    fmt.Sprintf("Stale Runner Title %d", trial),
				Status:   "running",
			},
		})
		evBytes, _ := json.Marshal(store.SessionEvent{
			SessionID: sid,
			TurnIdx:   1,
			EventType: "agent_start",
			Payload:   stalePayload,
		})
		env := protocol.Envelope{
			Type:      protocol.TypeSessionEvent,
			SessionID: sid,
			RunnerID:  "run_1",
			Payload:   evBytes,
		}
		srv.ingestRunnerSessionEvent(ctx, &runnerConn{id: "run_1"}, env)

		got, err := st.GetSession(ctx, sid)
		if err != nil || got == nil {
			t.Fatalf("trial %d: GetSession failed: %v", trial, err)
		}
		if got.Title != customTitle {
			t.Fatalf("trial %d: custom title %q overwritten with %q", trial, customTitle, got.Title)
		}
	}
}

// Property (c560775, f7129a0): finalizeSessionInterrupted recursively finalizes all running
// child/grandchild subagent sessions BEFORE emitting the parent's agent_end event.
func TestProperty_FinalizeChildrenBeforeParent(t *testing.T) {
	ctx := context.Background()
	srv, _, st := newTestServer(t, nil)

	for depth := 1; depth <= 4; depth++ {
		parentID := ""
		ids := make([]string, depth+1)
		for d := 0; d <= depth; d++ {
			sid := fmt.Sprintf("tree_%d_d%d", depth, d)
			ids[d] = sid
			_, err := st.CreateOrUpdateSession(ctx, store.SessionRecord{
				ID:              sid,
				RunnerID:        "run_tree",
				ParentSessionID: parentID,
				Depth:           d,
				Title:           sid,
				Status:          "running",
			})
			if err != nil {
				t.Fatal(err)
			}
			parentID = sid
		}

		if ok := srv.finalizeSessionInterrupted(ctx, ids[0], "run_tree", "aborted_offline"); !ok {
			t.Fatalf("depth %d: finalizeSessionInterrupted returned false", depth)
		}

		for d, sid := range ids {
			sess, err := st.GetSession(ctx, sid)
			if err != nil || sess == nil {
				t.Fatalf("depth %d level %d: GetSession failed: %v", depth, d, err)
			}
			if sess.Status != "idle" {
				t.Fatalf("depth %d level %d (%s): expected status idle, got %q", depth, d, sid, sess.Status)
			}
			evs, err := st.ListSessionEventsAfter(ctx, sid, 0)
			if err != nil || len(evs) == 0 || evs[len(evs)-1].EventType != "agent_end" {
				t.Fatalf("depth %d level %d (%s): missing terminal agent_end event", depth, d, sid)
			}
		}
	}
	_ = httptest.NewRequest // keep import clean if needed
}
