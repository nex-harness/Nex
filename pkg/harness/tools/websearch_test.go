package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// DeepSeek's hosted Search API is the only backend that speaks JSON over POST, so the
// backend selection and payload shape need explicit coverage.
func TestWebSearchDeepSeekBackend(t *testing.T) {
	var gotPath, gotAuth, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		raw, _ := json.Marshal(payload)
		gotBody = string(raw)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[
			{"title":"DeepSeek V4","url":"https://api-docs.deepseek.com/news","snippet":"V4 released","summary":"long summary"},
			{"title":"No snippet","url":"https://example.com/no-snippet","snippet":"","summary":"fallback summary"},
			{"title":"bad entry","url":"  "}
		]}`))
	}))
	defer srv.Close()

	ws := NewWebSearchTool()
	ws.Configure(WebSearchConfig{
		Backend:        "deepseek",
		DeepSeekURL:    srv.URL + "/v1/tools/search",
		DeepSeekAPIKey: "sk-test",
	})

	res, err := ws.Execute(context.Background(), "", json.RawMessage(`{"query":"deepseek v4","max_results":3}`), nil)
	if err != nil || res.IsError {
		t.Fatalf("deepseek websearch failed: %+v err=%v", res, err)
	}
	if gotPath != "/v1/tools/search" {
		t.Fatalf("unexpected request path %q", gotPath)
	}
	if gotAuth != "Bearer sk-test" {
		t.Fatalf("unexpected auth header %q", gotAuth)
	}
	if !strings.Contains(gotBody, `"query":"deepseek v4"`) || !strings.Contains(gotBody, `"count":3`) {
		t.Fatalf("unexpected request body %s", gotBody)
	}
	if !strings.Contains(res.Output, "DeepSeek V4") || !strings.Contains(res.Output, "V4 released") {
		t.Fatalf("expected search results in output:\n%s", res.Output)
	}
	if !strings.Contains(res.Output, "fallback summary") {
		t.Fatalf("expected summary fallback when snippet is empty:\n%s", res.Output)
	}
	if strings.Contains(res.Output, "bad entry") {
		t.Fatalf("expected entries without a URL to be dropped:\n%s", res.Output)
	}
	if res.Metadata["backend"] != "deepseek" {
		t.Fatalf("expected backend metadata, got %+v", res.Metadata)
	}
}

func TestWebSearchDeepSeekErrorSurfacesAPIMessage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"'count' must be between 1 and 50"}}`))
	}))
	defer srv.Close()

	ws := NewWebSearchTool()
	ws.Configure(WebSearchConfig{Backend: "deepseek", DeepSeekURL: srv.URL + "/v1/tools/search"})

	res, err := ws.Execute(context.Background(), "", json.RawMessage(`{"query":"x"}`), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError || !strings.Contains(res.Output, "count") {
		t.Fatalf("expected API error message to surface, got %+v", res)
	}
}

// A configured backend that lost its endpoint must degrade to the default instead of failing.
func TestWebSearchBackendFallsBackWhenEndpointMissing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"title":"Searx hit","url":"https://example.com/a","content":"snippet"}]}`))
	}))
	defer srv.Close()

	ws := NewWebSearchTool()
	ws.Configure(WebSearchConfig{Backend: "deepseek"})
	ws.customURL = srv.URL

	res, err := ws.Execute(context.Background(), "", json.RawMessage(`{"query":"x"}`), nil)
	if err != nil || res.IsError {
		t.Fatalf("expected fallback backend to succeed: %+v err=%v", res, err)
	}
	if res.Metadata["backend"] != "searx" || !strings.Contains(res.Output, "Searx hit") {
		t.Fatalf("expected searx fallback, got %+v output=%s", res.Metadata, res.Output)
	}

	// "duckduckgo" must ignore the env/custom override on purpose.
	ddg := NewWebSearchTool()
	ddg.Configure(WebSearchConfig{Backend: "duckduckgo"})
	ddg.customURL = srv.URL
	if got := ddg.resolveBackend().mode; got != "ddg" {
		t.Fatalf("expected explicit duckduckgo backend, got %q", got)
	}

	// "searxng" uses the configured URL, then the env override.
	searx := NewWebSearchTool()
	searx.Configure(WebSearchConfig{Backend: "searxng", SearxURL: "http://searx.local/search"})
	if got := searx.resolveBackend(); got.mode != "searx" || got.url != "http://searx.local/search" {
		t.Fatalf("unexpected searxng target %+v", got)
	}
}
