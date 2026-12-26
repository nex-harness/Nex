package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nex-harness/nex/pkg/sessionimport"
	"github.com/nex-harness/nex/pkg/skills"
	"github.com/nex-harness/nex/pkg/store"
)

func TestSessionImportRawAndExternalEndpoints(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	// Seed a Pi session under $HOME/.pi/agent/sessions
	piDir := filepath.Join(home, ".pi", "agent", "sessions", "--tmp-demo--")
	if err := os.MkdirAll(piDir, 0o755); err != nil {
		t.Fatal(err)
	}
	piFile := filepath.Join(piDir, "2026-09-25_demo.jsonl")
	piTranscript := strings.Join([]string{
		`{"type":"session","version":3,"id":"pi_ext_1","timestamp":"2026-09-25T10:00:00Z","cwd":"/tmp/demo"}`,
		`{"type":"session_info","id":"si1","parentId":null,"timestamp":"2026-09-25T10:00:01Z","name":"Pi Imported Chat"}`,
		`{"type":"message","id":"u1","parentId":"si1","timestamp":"2026-09-25T10:00:02Z","message":{"role":"user","content":[{"type":"text","text":"Explain Go interfaces"}]}}`,
		`{"type":"message","id":"a1","parentId":"u1","timestamp":"2026-09-25T10:00:03Z","message":{"role":"assistant","content":[{"type":"text","text":"Interfaces define method sets."}]}}`,
	}, "\n")
	if err := os.WriteFile(piFile, []byte(piTranscript), 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	srv, err := New(Config{Store: st})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	// 1. Discover external sessions via HTTP API
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/sessions/external/discover", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("discover expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var discResp struct {
		Sessions []sessionimport.DiscoveredSession `json:"sessions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &discResp); err != nil {
		t.Fatalf("decode discover: %v", err)
	}
	if len(discResp.Sessions) != 1 || discResp.Sessions[0].Title != "Pi Imported Chat" {
		t.Fatalf("unexpected discovered sessions: %+v", discResp.Sessions)
	}

	// 2. Import discovered external session via POST /api/v1/sessions/import-external
	impBody, _ := json.Marshal(map[string]any{
		"items": []map[string]string{
			{"source": "pi", "file_path": piFile},
		},
	})
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/api/v1/sessions/import-external", bytes.NewReader(impBody)))
	if rec2.Code != http.StatusOK {
		t.Fatalf("import-external expected 200, got %d: %s", rec2.Code, rec2.Body.String())
	}
	var impResp struct {
		OK            bool                  `json:"ok"`
		ImportedCount int                   `json:"imported_count"`
		Sessions      []store.SessionRecord `json:"sessions"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &impResp); err != nil {
		t.Fatalf("decode import-external: %v", err)
	}
	if !impResp.OK || impResp.ImportedCount != 1 || len(impResp.Sessions) != 1 {
		t.Fatalf("unexpected import-external response: %+v", impResp)
	}
	evs, err := st.ListSessionEventsAfter(t.Context(), impResp.Sessions[0].ID, 0)
	if err != nil || len(evs) < 3 {
		t.Fatalf("expected persisted session events, got %d (err=%v)", len(evs), err)
	}

	// 3. Raw Claude JSONL upload via POST /api/v1/sessions/import
	claudeRaw := `{"type":"user","sessionId":"c1","cwd":"/repo/x","timestamp":"2026-09-25T10:00:00Z","message":{"role":"user","content":"Hello from file"}}` + "\n" +
		`{"type":"assistant","sessionId":"c1","timestamp":"2026-09-25T10:00:01Z","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"Hi there!"}]}}` + "\n"
	rawBody, _ := json.Marshal(map[string]any{
		"format":      "auto",
		"raw_content": claudeRaw,
		"filename":    "claude-session.jsonl",
	})
	rec3 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec3, httptest.NewRequest(http.MethodPost, "/api/v1/sessions/import", bytes.NewReader(rawBody)))
	if rec3.Code != http.StatusOK {
		t.Fatalf("raw import expected 200, got %d: %s", rec3.Code, rec3.Body.String())
	}
	var rawResp struct {
		OK          bool                `json:"ok"`
		Source      string              `json:"source"`
		Session     store.SessionRecord `json:"session"`
		EventsCount int                 `json:"events_count"`
	}
	if err := json.Unmarshal(rec3.Body.Bytes(), &rawResp); err != nil {
		t.Fatalf("decode raw import: %v", err)
	}
	if !rawResp.OK || rawResp.Source != "claude" || rawResp.Session.Title != "Hello from file" || rawResp.EventsCount == 0 {
		t.Fatalf("unexpected raw import response: %+v", rawResp)
	}
}

func TestSkillsExternalDiscoverAndImportAPI(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ws := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}

	piSkillDir := filepath.Join(home, ".pi", "agent", "skills", "deploy-helper")
	if err := os.MkdirAll(piSkillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(piSkillDir, "SKILL.md"), []byte("---\nname: deploy-helper\ndescription: Deploy safely\n---\nSteps..."), 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	srv, err := New(Config{Store: st})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	// 1. Discover external skills
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/skills/external?workspace_path="+ws, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("skills/external expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var extResp struct {
		Skills []skills.ExternalSkill `json:"skills"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &extResp); err != nil {
		t.Fatalf("decode skills/external: %v", err)
	}
	if len(extResp.Skills) != 1 || extResp.Skills[0].Agent != "pi" || extResp.Skills[0].Name != "deploy-helper" {
		t.Fatalf("unexpected external skills: %+v", extResp.Skills)
	}

	// 2. Import into project (<ws>/.nex/skills)
	body, _ := json.Marshal(map[string]any{
		"target_scope":   "workspace",
		"workspace_path": ws,
		"items": []map[string]string{
			{"source_path": piSkillDir, "target_name": "deploy-helper"},
		},
	})
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/api/v1/skills/import", bytes.NewReader(body)))
	if rec2.Code != http.StatusOK {
		t.Fatalf("skills/import expected 200, got %d: %s", rec2.Code, rec2.Body.String())
	}
	var impResp struct {
		OK     bool                      `json:"ok"`
		Result skills.ImportSkillsResult `json:"result"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &impResp); err != nil {
		t.Fatalf("decode skills/import: %v", err)
	}
	if !impResp.OK || impResp.Result.ImportedCount != 1 {
		t.Fatalf("unexpected skills/import response: %+v", impResp)
	}

	// 3. Verify copied skill now appears in Nex /api/v1/skills/discover
	rec3 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/api/v1/skills/discover?workspace_path="+ws, nil))
	if rec3.Code != http.StatusOK {
		t.Fatalf("skills/discover expected 200, got %d", rec3.Code)
	}
	var discResp struct {
		Skills []skills.DiscoveredSkill `json:"skills"`
	}
	if err := json.Unmarshal(rec3.Body.Bytes(), &discResp); err != nil {
		t.Fatalf("decode skills/discover: %v", err)
	}
	foundCopied := false
	for _, sk := range discResp.Skills {
		if sk.Name == "deploy-helper" && sk.Scope == "workspace" && sk.SourceKind == ".nex/skills" {
			foundCopied = true
		}
	}
	if !foundCopied {
		t.Fatalf("expected copied deploy-helper in workspace .nex/skills, got %+v", discResp.Skills)
	}
}

func TestExplicitRunnerImportNeverFallsBackToLocal(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := New(Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ path, body string }{
		{"skills/external?runner_id=missing", ""},
		{"sessions/external/discover?runner_id=missing", ""},
		{"skills/import", `{"runner_id":"missing","items":[{}]}`},
		{"sessions/import-external", `{"runner_id":"missing","items":[{}]}`},
		{"sessions/import-external", `{"target_runner_id":"missing","items":[{}]}`},
	} {
		method := http.MethodGet
		if tc.body != "" {
			method = http.MethodPost
		}
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(method, "/api/v1/"+tc.path, strings.NewReader(tc.body)))
		if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "missing") {
			t.Errorf("%s: %d %s", tc.path, rec.Code, rec.Body.String())
		}
	}
}
