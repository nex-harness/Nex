package runner

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// newTestACPServer builds a minimal MCP server with a single echo tool.
func newTestACPServer(t *testing.T) *mcp.Server {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "nex-test", Version: "0.0.1"}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        "echo",
		Description: "echo back",
		InputSchema: map[string]any{"type": "object"},
	}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: "ok"}},
		}, nil
	})
	return srv
}

// startACPMCP starts the endpoint and returns the descriptor, cleanup and the
// base URL.
func startACPMCP(t *testing.T, ctx context.Context) (map[string]any, func(), string, string) {
	t.Helper()
	servers, cleanup, err := serveACPMCP(ctx, newTestACPServer(t))
	if err != nil {
		t.Fatalf("serveACPMCP: %v", err)
	}
	if cleanup == nil {
		t.Fatal("serveACPMCP returned nil cleanup")
	}
	if len(servers) != 1 {
		t.Fatalf("want 1 server descriptor, got %d", len(servers))
	}
	d := servers[0]
	if d["type"] != "http" || d["name"] != "nex" {
		t.Fatalf("unexpected descriptor: %#v", d)
	}
	url, _ := d["url"].(string)
	if !strings.HasPrefix(url, "http://127.0.0.1:") || !strings.HasSuffix(url, "/mcp") {
		t.Fatalf("unexpected url %q", url)
	}
	headers, ok := d["headers"].([]map[string]string)
	if !ok || len(headers) != 1 || headers[0]["name"] != "Authorization" {
		t.Fatalf("unexpected headers: %#v", d["headers"])
	}
	auth := headers[0]["value"]
	if !strings.HasPrefix(auth, "Bearer ") || len(auth) <= len("Bearer ") {
		t.Fatalf("unexpected auth header %q", auth)
	}
	return d, cleanup, url, auth
}

func TestServeACPMCPRejectsUnauthorized(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, cleanup, url, auth := startACPMCP(t, ctx)
	defer cleanup()

	cases := []struct {
		name  string
		setup func(*http.Request)
	}{
		{"no header", func(*http.Request) {}},
		{"wrong token", func(r *http.Request) { r.Header.Set("Authorization", "Bearer nope") }},
		{"wrong scheme", func(r *http.Request) { r.Header.Set("Authorization", strings.TrimPrefix(auth, "Bearer ")) }},
		{"origin", func(r *http.Request) {
			r.Header.Set("Authorization", auth)
			r.Header.Set("Origin", "http://evil.example")
		}},
		{"bad host", func(r *http.Request) {
			r.Header.Set("Authorization", auth)
			r.Host = "evil.example"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			tc.setup(req)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("do: %v", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
				t.Fatalf("want 401/403, got %d", resp.StatusCode)
			}
		})
	}
}

func TestServeACPMCPListToolsWithSDKClient(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, cleanup, url, auth := startACPMCP(t, ctx)
	defer cleanup()

	hc := &http.Client{Timeout: 10 * time.Second, Transport: authRoundTripper{
		base: http.DefaultTransport,
		auth: auth,
	}}
	client := mcp.NewClient(&mcp.Implementation{Name: "acp-test-client", Version: "0.0.1"}, nil)
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             url,
		HTTPClient:           hc,
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer cs.Close()

	res, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("listTools: %v", err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
	}
	if len(names) != 1 || names[0] != "echo" {
		t.Fatalf("unexpected tools: %v", names)
	}
}

func TestServeACPMCPCleanupClosesListener(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, cleanup, url, _ := startACPMCP(t, ctx)

	cleanup()
	cleanup() // idempotent

	if _, err := http.Get(url); err == nil {
		t.Fatal("expected connection failure after cleanup")
	}
}

func TestServeACPMCPContextCancelClosesListener(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	_, cleanup, url, _ := startACPMCP(t, ctx)
	defer cleanup()

	cancel()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := http.Get(url); err != nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("server still reachable after ctx cancel")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestServeACPMCPNilServer(t *testing.T) {
	servers, cleanup, err := serveACPMCP(context.Background(), nil)
	if err == nil {
		t.Fatal("expected error for nil server")
	}
	if servers != nil || cleanup != nil {
		t.Fatal("expected nil results for nil server")
	}
}

// authRoundTripper injects the bearer token on every request.
type authRoundTripper struct {
	base http.RoundTripper
	auth string
}

func (a authRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	clone.Header.Set("Authorization", a.auth)
	return a.base.RoundTrip(clone)
}
