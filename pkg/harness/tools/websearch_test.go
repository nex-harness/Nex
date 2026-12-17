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

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWebSearchDeepSeekCacheURLOverfetchHeadersAndCustomClient(t *testing.T) {
	var counts []int
	var customHeader string
	var usedCustomTransport bool

	makeSrv := func(tag string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			customHeader = r.Header.Get("X-Custom-Header")
			var payload struct {
				Count int `json:"count"`
			}
			_ = json.NewDecoder(r.Body).Decode(&payload)
			counts = append(counts, payload.Count)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[
				{"title":"` + tag + ` go","url":"https://pkg.go.dev/net/http","snippet":"std"},
				{"title":"` + tag + ` other","url":"https://example.org/other","snippet":"other"}
			]}`))
		}))
	}
	srvA := makeSrv("A")
	defer srvA.Close()
	srvB := makeSrv("B")
	defer srvB.Close()

	baseRT := http.DefaultTransport
	customHC := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			usedCustomTransport = true
			return baseRT.RoundTrip(r)
		}),
	}

	ws := NewWebSearchTool()
	ws.Configure(WebSearchConfig{
		Backend:              "deepseek",
		DeepSeekURL:          srvA.URL + "/v1/tools/search",
		DeepSeekAPIKey:       "sk-a",
		DeepSeekHTTPClient:   customHC,
		DeepSeekExtraHeaders: map[string]string{"X-Custom-Header": "hdr-ok"},
	})

	// Domain filter should over-fetch (3x max_results) and use custom HTTPClient + ExtraHeaders.
	resA, err := ws.Execute(context.Background(), "", json.RawMessage(`{"query":"golang","max_results":4,"allowed_domains":["pkg.go.dev"]}`), nil)
	if err != nil || resA.IsError {
		t.Fatalf("search A failed: %+v err=%v", resA, err)
	}
	if !usedCustomTransport || customHeader != "hdr-ok" {
		t.Fatalf("expected custom transport=%v and header=%q", usedCustomTransport, customHeader)
	}
	if len(counts) != 1 || counts[0] != 12 {
		t.Fatalf("expected over-fetch count=12 when domain filters set, got %v", counts)
	}
	if !strings.Contains(resA.Output, "A go") || strings.Contains(resA.Output, "example.org") {
		t.Fatalf("unexpected filtered output A:\n%s", resA.Output)
	}

	// Switching endpoint URL on the same tool instance must NOT return stale cached results from srvA.
	ws.Configure(WebSearchConfig{
		Backend:        "deepseek",
		DeepSeekURL:    srvB.URL + "/v1/tools/search",
		DeepSeekAPIKey: "sk-b",
	})
	resB, err := ws.Execute(context.Background(), "", json.RawMessage(`{"query":"golang","max_results":4,"allowed_domains":["pkg.go.dev"]}`), nil)
	if err != nil || resB.IsError {
		t.Fatalf("search B failed: %+v err=%v", resB, err)
	}
	if resB.Metadata["cached"] != false || !strings.Contains(resB.Output, "B go") {
		t.Fatalf("expected uncached result from srvB after URL change, got meta=%+v output=%s", resB.Metadata, resB.Output)
	}
}
