package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nex-harness/nex/pkg/server"
	"github.com/nex-harness/nex/pkg/store"
)

// TestCrossRunnerMCPRelayE2E verifies runner A (MCP not installed) can call an MCP tool installed on
// runner B through the Server relay, and that A never receives B's MCP connection details.
func TestCrossRunnerMCPRelayE2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Streamable HTTP MCP that only runner B is configured to reach
	type echoArgs struct {
		Text string `json:"text"`
	}
	mcpSrv := mcp.NewServer(&mcp.Implementation{Name: "ida-mock", Version: "1.0.0"}, nil)
	mcp.AddTool(mcpSrv, &mcp.Tool{Name: "echo", Description: "Echo text"}, func(_ context.Context, _ *mcp.CallToolRequest, in echoArgs) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: `{"echo":"` + in.Text + `"}`}}}, nil, nil
	})
	mcpHTTP := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpSrv }, nil))
	defer mcpHTTP.Close()

	srvStore, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer srvStore.Close()
	if err := srvStore.UpsertMCPServer(ctx, store.MCPServerRecord{
		Name:          "ida",
		HostMode:      "runner_local",
		Transport:     "http",
		URL:           mcpHTTP.URL,
		Headers:       map[string]string{"Authorization": "Bearer secret-b"},
		TargetRunners: []string{"run_b"},
		ShareRemote:   true,
		Enabled:       true,
	}); err != nil {
		t.Fatal(err)
	}

	cpServer, err := server.New(server.Config{Store: srvStore})
	if err != nil {
		t.Fatal(err)
	}
	httpSrv := httptest.NewServer(cpServer.Handler())
	defer httpSrv.Close()
	wsURL := "ws" + strings.TrimPrefix(httpSrv.URL, "http") + "/ws/runner"

	startRunner := func(runCtx context.Context, id string) (*Node, *DefaultRuntimeWiring) {
		n, err := NewNode(Config{
			RunnerID:         id,
			Name:             id,
			ServerWSURL:      wsURL,
			DataDir:          t.TempDir(),
			WorkspaceDefault: t.TempDir(),
			ProviderOverride: &mockE2EProvider{},
		})
		if err != nil {
			t.Fatal(err)
		}
		w := AttachDefaultSubsystems(n)
		go n.StartConnectLoop(runCtx)
		return n, w
	}
	nodeA, wiringA := startRunner(ctx, "run_a")
	defer nodeA.Close()
	defer wiringA.Close()
	ctxB, cancelB := context.WithCancel(ctx)
	defer cancelB()
	nodeB, wiringB := startRunner(ctxB, "run_b")
	defer nodeB.Close()
	defer wiringB.Close()

	waitFor := func(desc string, cond func() bool) {
		t.Helper()
		for i := 0; i < 200; i++ {
			if cond() {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", desc)
	}
	waitFor("runners online", func() bool { return nodeA.IsOnline() && nodeB.IsOnline() })
	waitFor("runner A relay entry", func() bool { return wiringA.mcpPool.IsNamespaceVisibleInWorkspace("ida", "") })
	waitFor("runner B local entry", func() bool { return wiringB.mcpPool.IsLocallyInstalled("ida") })

	// Runner A sees a credential-free relay entry, not B's URL/headers
	recA, err := nodeA.store.GetMCPServer(ctx, "ida")
	if err != nil {
		t.Fatal(err)
	}
	if recA.HostMode != store.MCPHostModeRunnerRelay || recA.URL != "" || len(recA.Headers) != 0 {
		t.Fatalf("runner A must get a stripped relay entry, got %+v", recA)
	}
	if wiringA.mcpPool.IsLocallyInstalled("ida") {
		t.Fatalf("relay entry must not count as locally installed on runner A")
	}

	// A -> Server -> B -> MCP -> back to A
	res, err := wiringA.mcpPool.Call(ctx, "ida", "echo", json.RawMessage(`{"text":"hi-from-a"}`))
	if err != nil {
		t.Fatalf("relayed MCP call failed: %v", err)
	}
	b, _ := json.Marshal(res)
	if !strings.Contains(string(b), "hi-from-a") {
		t.Fatalf("unexpected relayed result: %s", string(b))
	}

	// Install runner offline -> structured unavailable error instead of a hang
	cancelB()
	waitFor("runner B offline on server", func() bool {
		_, err := wiringA.mcpPool.Call(ctx, "ida", "echo", json.RawMessage(`{"text":"x"}`))
		return err != nil && strings.Contains(err.Error(), "no online runner")
	})

	// Not shared -> runner A no longer receives the entry at all
	rec, _ := srvStore.GetMCPServer(ctx, "ida")
	rec.ShareRemote = false
	_ = srvStore.UpsertMCPServer(ctx, *rec)
	cpServer.BroadcastConfigSync(ctx)
	waitFor("relay entry removed from runner A", func() bool {
		_, err := nodeA.store.GetMCPServer(ctx, "ida")
		return err != nil && !wiringA.mcpPool.IsNamespaceVisibleInWorkspace("ida", "")
	})
}
