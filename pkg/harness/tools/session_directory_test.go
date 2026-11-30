package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nex-harness/nex/pkg/store"
)

type fakeSessionDirectory struct {
	sessions []store.SessionRecord
	hits     []store.SessionSearchHit
}

func (f *fakeSessionDirectory) ListSessions(_ context.Context, workspacePath string, limit int) ([]store.SessionRecord, error) {
	var out []store.SessionRecord
	for _, s := range f.sessions {
		if workspacePath != "" && s.WorkspacePath != workspacePath {
			continue
		}
		out = append(out, s)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (f *fakeSessionDirectory) SearchSessions(_ context.Context, query string, workspacePath string, limit int) ([]store.SessionSearchHit, error) {
	q := strings.ToLower(query)
	var out []store.SessionSearchHit
	for _, h := range f.hits {
		if workspacePath != "" && h.Session.WorkspacePath != workspacePath {
			continue
		}
		if strings.Contains(strings.ToLower(h.Session.Title+" "+h.Snippet), q) {
			out = append(out, h)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func TestListAndSearchSessionsTools(t *testing.T) {
	dir := &fakeSessionDirectory{
		sessions: []store.SessionRecord{
			{ID: "sess_cur", Title: "Current chat", WorkspacePath: "/repo/a", Status: "running"},
			{ID: "sess_prev", Title: "Fix auth CORS", WorkspacePath: "/repo/a", Status: "idle"},
			{ID: "sess_other", Title: "Other project", WorkspacePath: "/repo/b", Status: "idle"},
		},
		hits: []store.SessionSearchHit{
			{Session: store.SessionRecord{ID: "sess_prev", Title: "Fix auth CORS", WorkspacePath: "/repo/a"}, Snippet: "added PATCH to Access-Control-Allow-Methods"},
			{Session: store.SessionRecord{ID: "sess_other", Title: "CORS proxy", WorkspacePath: "/repo/b"}, Snippet: "other repo cors"},
		},
	}

	listTool := NewListSessionsTool(dir, "sess_cur", "/repo/a")
	if !listTool.IsReadOnly(nil) {
		t.Fatalf("list_sessions must be read-only")
	}
	res, err := listTool.Execute(context.Background(), "/repo/a", json.RawMessage(`{}`), nil)
	if err != nil || res.IsError {
		t.Fatalf("list_sessions failed: %v %s", err, res.Output)
	}
	if !strings.Contains(res.Output, "sess_cur (current)") || !strings.Contains(res.Output, "sess_prev") || strings.Contains(res.Output, "sess_other") {
		t.Fatalf("unexpected workspace-scoped list output:\n%s", res.Output)
	}

	resAll, err := listTool.Execute(context.Background(), "/repo/a", json.RawMessage(`{"all_workspaces":true}`), nil)
	if err != nil || resAll.IsError || !strings.Contains(resAll.Output, "sess_other") {
		t.Fatalf("expected all_workspaces to include sess_other, got:\n%s", resAll.Output)
	}

	searchTool := NewSearchSessionsTool(dir, "/repo/a")
	if !searchTool.IsReadOnly(nil) {
		t.Fatalf("search_sessions must be read-only")
	}
	sRes, err := searchTool.Execute(context.Background(), "/repo/a", json.RawMessage(`{"query":"CORS"}`), nil)
	if err != nil || sRes.IsError {
		t.Fatalf("search_sessions failed: %v %s", err, sRes.Output)
	}
	if !strings.Contains(sRes.Output, "sess_prev") || strings.Contains(sRes.Output, "sess_other") {
		t.Fatalf("unexpected workspace-scoped search output:\n%s", sRes.Output)
	}
}
