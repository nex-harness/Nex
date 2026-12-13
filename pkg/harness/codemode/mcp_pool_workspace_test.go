package codemode

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nex-harness/nex/pkg/store"
)

// newFixtureSession wires an in-memory MCP server exposing a single `ping` tool
// that echoes label, and returns the connected client session.
func newFixtureSession(serverCtx, clientCtx context.Context, label string) (*mcp.ClientSession, error) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "ping"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: label}}}, nil, nil
	})
	srvTr, cliTr := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(serverCtx, srvTr, nil); err != nil {
		return nil, err
	}
	cli := mcp.NewClient(&mcp.Implementation{Name: "fixture-client", Version: "1"}, nil)
	return cli.Connect(clientCtx, cliTr, nil)
}

func writeWorkspaceMCPJSON(t *testing.T, ws, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(ws, ".mcp.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestPoolKeepsSameNamespacePerWorkspace guards against two workspaces that declare the
// same namespace name overwriting each other's record / process.
func TestPoolKeepsSameNamespacePerWorkspace(t *testing.T) {
	home := t.TempDir()
	wsA, wsB, wsC := t.TempDir(), t.TempDir(), t.TempDir()
	writeWorkspaceMCPJSON(t, wsA, `{"mcpServers":{"example":{"command":"cmd-a"}}}`)
	writeWorkspaceMCPJSON(t, wsB, `{"mcpServers":{"example":{"command":"cmd-b"}}}`)

	root := NewPool(nil)
	defer root.Close()
	root.SyncServers(nil)

	poolA, relA := root.BindWorkspace(wsA, DiscoverLocalMCPServers(wsA, home), nil)
	defer relA()
	poolB, relB := root.BindWorkspace(wsB, DiscoverLocalMCPServers(wsB, home), nil)
	defer relB()

	if poolA == poolB {
		t.Fatal("two workspaces share a single pool view")
	}
	if !root.IsNamespaceVisibleInWorkspace("example", wsA) {
		t.Fatalf("workspace A lost its namespace after workspace B was bound")
	}
	if !root.IsNamespaceVisibleInWorkspace("example", wsB) {
		t.Fatalf("workspace B namespace not visible")
	}
	if got := poolA.servers["example"].Command; got != "cmd-a" {
		t.Fatalf("workspace A record was overwritten: command=%q", got)
	}
	if got := poolB.servers["example"].Command; got != "cmd-b" {
		t.Fatalf("workspace B record mismatch: command=%q", got)
	}

	// A workspace-scoped entry must never leak into a workspace without .mcp.json.
	poolC, relC := root.BindWorkspace(wsC, DiscoverLocalMCPServers(wsC, home), nil)
	defer relC()
	if poolC.IsNamespaceVisibleInWorkspace("example", wsC) {
		t.Fatal("workspace-scoped namespace leaked into an unrelated workspace")
	}
}

// TestPoolSingleConnectionForConcurrentColdStart verifies a hydration probe racing with
// direct tool calls only spawns one child process.
func TestPoolSingleConnectionForConcurrentColdStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	p := NewPool(nil)
	defer p.Close()
	p.SyncServers([]store.MCPServerRecord{{Name: "example", HostMode: "runner_local", Enabled: true, Command: "unused"}})

	var created atomic.Int32
	gate := make(chan struct{})
	var once sync.Once
	p.connectFn = func(cctx context.Context, _ store.MCPServerRecord) (*mcp.ClientSession, *bytes.Buffer, error) {
		created.Add(1)
		once.Do(func() { close(gate) })
		select {
		case <-gate:
		case <-time.After(200 * time.Millisecond):
		}
		sess, err := newFixtureSession(ctx, cctx, "ok")
		return sess, nil, err
	}

	errs := make(chan error, 3)
	go func() { errs <- p.EnsureNamespaceHydrated(ctx, "example") }()
	for i := 0; i < 2; i++ {
		go func() {
			_, err := p.Call(ctx, "example", "ping", json.RawMessage(`{}`))
			errs <- err
		}()
	}
	for i := 0; i < 3; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if n := created.Load(); n != 1 {
		t.Fatalf("cold start spawned %d connections, want 1", n)
	}
	p.mu.Lock()
	tracked := len(p.liveConns)
	p.mu.Unlock()
	if tracked != 1 {
		t.Fatalf("pool tracks %d live connections, want 1", tracked)
	}
}

// TestPoolRespawnsAfterEnvAndHeaderUpdate verifies a rotated credential / endpoint header
// never keeps serving from the previously spawned session.
func TestPoolRespawnsAfterEnvAndHeaderUpdate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	p := NewPool(nil)
	defer p.Close()
	var connects atomic.Int32
	p.connectFn = func(cctx context.Context, rec store.MCPServerRecord) (*mcp.ClientSession, *bytes.Buffer, error) {
		connects.Add(1)
		sess, err := newFixtureSession(ctx, cctx, fmt.Sprintf("%s/%s", rec.Env["LABEL"], rec.Headers["X-Token"]))
		return sess, nil, err
	}

	steps := []struct {
		env     string
		headers map[string]string
	}{
		{env: "old"},
		{env: "new"},
		{env: "new", headers: map[string]string{"X-Token": "h1"}},
		{env: "new", headers: map[string]string{"X-Token": "h2"}},
	}
	for i, step := range steps {
		rec := store.MCPServerRecord{
			Name: "fixture", HostMode: "runner_local", Enabled: true, Command: "unused",
			Env:     map[string]string{"LABEL": step.env},
			Headers: step.headers,
		}
		p.SyncServers([]store.MCPServerRecord{rec})
		got, err := p.Call(ctx, "fixture", "ping", json.RawMessage(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		want := step.env + "/"
		if step.headers != nil {
			want = step.env + "/" + step.headers["X-Token"]
		}
		if got != want {
			t.Fatalf("step %d: stale connection served %v, want %v", i, got, want)
		}
	}
	if n := connects.Load(); n != int32(len(steps)) {
		t.Fatalf("spawned %d connections, want %d (one per config change)", n, len(steps))
	}
}

// TestPoolIdleReapKeepsInUseConnection verifies idle reaping never closes a session that
// still has an in-flight tool call.
func TestPoolIdleReapKeepsInUseConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	p := NewPool(nil)
	defer p.Close()
	release := make(chan struct{})
	p.connectFn = func(cctx context.Context, _ store.MCPServerRecord) (*mcp.ClientSession, *bytes.Buffer, error) {
		srv := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
		mcp.AddTool(srv, &mcp.Tool{Name: "block"}, func(callCtx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			select {
			case <-release:
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "done"}}}, nil, nil
			case <-callCtx.Done():
				return nil, nil, callCtx.Err()
			}
		})
		srvTr, cliTr := mcp.NewInMemoryTransports()
		if _, err := srv.Connect(ctx, srvTr, nil); err != nil {
			return nil, nil, err
		}
		cli := mcp.NewClient(&mcp.Implementation{Name: "fixture-client", Version: "1"}, nil)
		cs, err := cli.Connect(cctx, cliTr, nil)
		return cs, nil, err
	}
	p.SyncServers([]store.MCPServerRecord{{Name: "fixture", HostMode: "runner_local", Enabled: true, Command: "unused", IdleTTLSec: 1}})

	done := make(chan error, 1)
	go func() {
		_, err := p.Call(ctx, "fixture", "block", json.RawMessage(`{}`))
		done <- err
	}()

	deadline := time.Now().Add(3 * time.Second)
	for {
		p.mu.Lock()
		conn := p.liveConns["fixture"]
		inUse := conn != nil && conn.inUse > 0
		p.mu.Unlock()
		if inUse {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("call never pinned a live connection")
		}
		time.Sleep(5 * time.Millisecond)
	}

	if n := p.ReapIdle(time.Now().Add(time.Hour)); n != 0 {
		t.Fatalf("reaped %d in-use connection(s)", n)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("in-flight call was broken by reaping: %v", err)
	}
	if n := p.ReapIdle(time.Now().Add(time.Hour)); n != 1 {
		t.Fatalf("idle connection after the call was not reaped (reaped=%d)", n)
	}
}

// TestCodeModeAbandonedAsyncTasksDoNotLeak verifies async result re-entry stops when the
// sandbox context is already cancelled instead of blocking forever on the VM task queue.
func TestCodeModeAbandonedAsyncTasksDoNotLeak(t *testing.T) {
	pool := NewPool(nil)
	defer pool.Close()
	pool.RegisterInProcessNamespace("slow", []ToolEntry{{Name: "wait", ReadOnly: true}}, func(callCtx context.Context, _ string, _ json.RawMessage) (any, error) {
		select {
		case <-time.After(300 * time.Millisecond):
			return "late", nil
		case <-callCtx.Done():
			return nil, callCtx.Err()
		}
	})

	tool := NewTool(pool, NewSessionKV(), nil)
	script := "// @options: {\"timeout_ms\": 100}\n" +
		"const pending = [];\n" +
		"for (let i = 0; i < 200; i++) pending.push(tools.slow.wait({}));\n" +
		"await Promise.all(pending);\n" +
		"return \"unreachable\";"
	args, _ := json.Marshal(map[string]string{"code": script})

	before := runtime.NumGoroutine()
	res, err := tool.Execute(context.Background(), "", args, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Output, "timed out") {
		t.Fatalf("expected sandbox timeout, got %+v", res)
	}

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= before+16 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("abandoned async tasks leaked goroutines: before=%d now=%d", before, runtime.NumGoroutine())
}

// TestDescribeToolRespectsWorkspaceVisibility verifies describeTool/searchTools use the same
// per-workspace visibility rules as tools.* invocations.
func TestDescribeToolRespectsWorkspaceVisibility(t *testing.T) {
	wsDisabled, wsEnabled := t.TempDir(), t.TempDir()
	pool := NewPool(nil)
	defer pool.Close()

	catalog, _ := json.Marshal([]ToolEntry{{Name: "ping", Description: "fixture", InputSchema: json.RawMessage(`{"type":"object"}`)}})
	pool.SyncServers([]store.MCPServerRecord{{
		Name: "fixture", HostMode: "runner_local", Enabled: true, Command: "unused",
		CatalogCache:       catalog,
		WorkspaceOverrides: map[string]bool{wsDisabled: false},
	}})

	descScript, _ := json.Marshal(map[string]string{"code": `return await describeTool("fixture.ping");`})
	searchScript, _ := json.Marshal(map[string]string{"code": `return (await searchTools("ping")).length;`})

	blocked := NewTool(pool, NewSessionKV(), nil)
	blocked.SetWorkspacePath(wsDisabled)
	res, err := blocked.Execute(context.Background(), "", descScript, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Output, "unavailable") {
		t.Fatalf("describeTool leaked a namespace disabled for this workspace: %+v", res)
	}
	res, err = blocked.Execute(context.Background(), "", searchScript, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || !strings.Contains(res.Output, "0") {
		t.Fatalf("searchTools listed a namespace disabled for this workspace: %+v", res)
	}

	allowed := NewTool(pool, NewSessionKV(), nil)
	allowed.SetWorkspacePath(wsEnabled)
	res, err = allowed.Execute(context.Background(), "", descScript, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || !strings.Contains(res.Output, "fixture.ping") {
		t.Fatalf("describeTool failed in an enabled workspace: %+v", res)
	}
}

// TestBindWorkspaceDropsRemovedLocalMCPConfig verifies deleting <workspace>/.mcp.json
// invalidates the namespace and retires its live child process.
func TestBindWorkspaceDropsRemovedLocalMCPConfig(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	home := t.TempDir()
	ws := t.TempDir()
	writeWorkspaceMCPJSON(t, ws, `{"mcpServers":{"example":{"command":"cmd-a"}}}`)

	root := NewPool(nil)
	defer root.Close()
	root.SyncServers(nil)
	root.connectFn = func(cctx context.Context, _ store.MCPServerRecord) (*mcp.ClientSession, *bytes.Buffer, error) {
		sess, err := newFixtureSession(ctx, cctx, "ok")
		return sess, nil, err
	}

	pool, release := root.BindWorkspace(ws, DiscoverLocalMCPServers(ws, home), nil)
	if !pool.IsNamespaceVisibleInWorkspace("example", ws) {
		t.Fatal("namespace not visible right after discovery")
	}
	if _, err := pool.Call(ctx, "example", "ping", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	pool.mu.Lock()
	live := len(pool.liveConns)
	pool.mu.Unlock()
	if live != 1 {
		t.Fatalf("expected 1 live connection before removal, got %d", live)
	}
	release()

	if err := os.Remove(filepath.Join(ws, ".mcp.json")); err != nil {
		t.Fatal(err)
	}
	pool2, release2 := root.BindWorkspace(ws, DiscoverLocalMCPServers(ws, home), nil)
	defer release2()

	if pool2.IsNamespaceVisibleInWorkspace("example", ws) {
		t.Fatal("removed .mcp.json namespace is still visible")
	}
	if _, err := pool2.Call(ctx, "example", "ping", json.RawMessage(`{}`)); err == nil {
		t.Fatal("removed .mcp.json namespace is still callable")
	}
	pool2.mu.Lock()
	live = len(pool2.liveConns)
	pool2.mu.Unlock()
	if live != 0 {
		t.Fatalf("stale child process survived config removal: %d live connection(s)", live)
	}
}

// TestWorkspaceCredentialEnvIsolation verifies two workspaces never share injected Vault
// credentials, and that a rotation does not mutate the previously bound view.
func TestWorkspaceCredentialEnvIsolation(t *testing.T) {
	wsA, wsB := t.TempDir(), t.TempDir()
	root := NewPool(nil)
	defer root.Close()
	root.SyncServers(nil)

	poolA, relA := root.BindWorkspace(wsA, nil, map[string]string{"TOKEN": "a"})
	defer relA()
	poolB, relB := root.BindWorkspace(wsB, nil, map[string]string{"TOKEN": "b"})
	defer relB()

	if poolA == poolB {
		t.Fatal("workspaces with different credentials share a view")
	}
	if poolA.extraEnv["TOKEN"] != "a" || poolB.extraEnv["TOKEN"] != "b" {
		t.Fatalf("credentials crossed workspaces: A=%q B=%q", poolA.extraEnv["TOKEN"], poolB.extraEnv["TOKEN"])
	}

	root.SetExtraEnv(map[string]string{"TOKEN": "root"})
	if poolA.extraEnv["TOKEN"] != "a" || poolB.extraEnv["TOKEN"] != "b" {
		t.Fatal("global env update clobbered per-workspace credentials")
	}

	rotated, relRotated := root.BindWorkspace(wsA, nil, map[string]string{"TOKEN": "a2"})
	defer relRotated()
	if rotated == poolA {
		t.Fatal("credential rotation reused the previous workspace view")
	}
	if rotated.extraEnv["TOKEN"] != "a2" {
		t.Fatalf("rotated view has TOKEN=%q, want a2", rotated.extraEnv["TOKEN"])
	}
	if poolA.extraEnv["TOKEN"] != "a" {
		t.Fatalf("rotation mutated the previous view: TOKEN=%q", poolA.extraEnv["TOKEN"])
	}
}
