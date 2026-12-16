package runner

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/store"
)

// Verify the Anthropic-style Tool Search wiring: direct-exposure MCP servers
// mount a single `tool_search` tool (no upfront schemas), codemode stays
// mounted, and codemode-exposure servers do not trigger tool_search.
func TestPrepareSessionMountsToolSearch(t *testing.T) {
	n := newSessionTestRunner(t, nil)
	ctx := context.Background()
	s, err := n.store.CreateOrUpdateSession(ctx, store.SessionRecord{ID: "s_search", RunnerID: "review", WorkspacePath: n.cfg.WorkspaceDefault, PermissionMode: string(agent.PermissionFullAccess)})
	if err != nil {
		t.Fatal(err)
	}
	w := AttachDefaultSubsystems(n)
	defer w.Close()

	cat, _ := json.Marshal([]map[string]any{
		{"name": "analyze_image", "description": "Analyze an image", "read_only": true,
			"input_schema": json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`)},
	})
	w.mcpPool.SyncServers([]store.MCPServerRecord{
		{Name: "vision", Enabled: true, Exposure: "deferred", HostMode: "server_hosted", CatalogCache: cat},
		{Name: "lazy", Enabled: true, Exposure: "codemode", HostMode: "server_hosted", CatalogCache: cat},
	})

	extra, sections, _, cleanup, err := w.PrepareSession(ctx, s, n, true)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	var toolSearch agent.ToolProvider
	names := make(map[string]bool)
	for _, tool := range extra {
		names[tool.Name()] = true
		if tool.Name() == "tool_search" {
			if p, ok := tool.(agent.ToolProvider); ok {
				toolSearch = p
			}
		}
	}
	if !names["codemode"] {
		t.Fatal("codemode tool missing")
	}
	if !names["tool_search"] {
		t.Fatalf("tool_search not mounted; got %v", names)
	}
	if toolSearch == nil {
		t.Fatal("tool_search does not implement agent.ToolProvider")
	}
	// No upfront schemas: dynamic set must be empty before any search.
	if dyn := toolSearch.DynamicTools(); len(dyn) != 0 {
		t.Fatalf("dynamic tools before search = %d", len(dyn))
	}

	var summary string
	for _, sec := range sections {
		if sec.Category == agent.CatMCPTools {
			summary = sec.Content
		}
	}
	if !strings.Contains(summary, "tool_search") {
		t.Fatalf("MCP summary should point deferred namespaces at tool_search: %q", summary)
	}

	// Simulate the model running tool_search: dynamic tools appear as first-class.
	for _, tool := range extra {
		if tool.Name() != "tool_search" {
			continue
		}
		res, err := tool.Execute(ctx, s.WorkspacePath, json.RawMessage(`{"queries":["image"]}`), nil)
		if err != nil {
			t.Fatal(err)
		}
		if res.IsError {
			t.Fatalf("tool_search failed: %s", res.Output)
		}
		if !strings.Contains(res.Output, "mcp__vision__analyze_image") {
			t.Fatalf("search output missing tool: %s", res.Output)
		}
		dyn := toolSearch.DynamicTools()
		if len(dyn) != 1 || dyn[0].Name() != "mcp__vision__analyze_image" {
			t.Fatalf("dynamic tools after search: %+v", dyn)
		}
	}

	// Cross-prompt persistence: a fresh PrepareSession must re-expose the
	// retrieved tool through the new run's tool_search provider.
	extra2, _, _, cleanup2, err := w.PrepareSession(ctx, s, n, true)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup2()
	for _, tool := range extra2 {
		if p, ok := tool.(agent.ToolProvider); ok {
			dyn := p.DynamicTools()
			if len(dyn) != 1 || dyn[0].Name() != "mcp__vision__analyze_image" {
				t.Fatalf("cross-prompt dynamic tools: %+v", dyn)
			}
		}
	}
}

// No deferred servers => no tool_search mounted at all.
func TestPrepareSessionNoToolSearchWithoutDirectServers(t *testing.T) {
	n := newSessionTestRunner(t, nil)
	ctx := context.Background()
	s, err := n.store.CreateOrUpdateSession(ctx, store.SessionRecord{ID: "s_nosearch", RunnerID: "review", WorkspacePath: n.cfg.WorkspaceDefault, PermissionMode: string(agent.PermissionFullAccess)})
	if err != nil {
		t.Fatal(err)
	}
	w := AttachDefaultSubsystems(n)
	defer w.Close()

	cat, _ := json.Marshal([]map[string]any{{"name": "x", "description": "x", "read_only": true}})
	w.mcpPool.SyncServers([]store.MCPServerRecord{
		{Name: "lazy", Enabled: true, Exposure: "codemode", HostMode: "server_hosted", CatalogCache: cat},
	})
	extra, _, _, cleanup, err := w.PrepareSession(ctx, s, n, true)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	for _, tool := range extra {
		if tool.Name() == "tool_search" {
			t.Fatal("tool_search must not mount without deferred-exposure servers")
		}
	}
}

// Direct-exposure servers mount every tool upfront as a top-level tool and do
// not need tool_search; the MCP summary should say they are mounted directly.
func TestPrepareSessionMountsDirectExposureTools(t *testing.T) {
	n := newSessionTestRunner(t, nil)
	ctx := context.Background()
	s, err := n.store.CreateOrUpdateSession(ctx, store.SessionRecord{ID: "s_direct", RunnerID: "review", WorkspacePath: n.cfg.WorkspaceDefault, PermissionMode: string(agent.PermissionFullAccess)})
	if err != nil {
		t.Fatal(err)
	}
	w := AttachDefaultSubsystems(n)
	defer w.Close()

	cat, _ := json.Marshal([]map[string]any{
		{"name": "analyze_image", "description": "Analyze an image", "read_only": true,
			"input_schema": json.RawMessage(`{"type":"object","properties":{}}`)},
	})
	w.mcpPool.SyncServers([]store.MCPServerRecord{
		{Name: "vision", Enabled: true, Exposure: "direct", HostMode: "server_hosted", CatalogCache: cat},
	})
	extra, sections, _, cleanup, err := w.PrepareSession(ctx, s, n, true)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	names := make(map[string]bool)
	for _, tool := range extra {
		names[tool.Name()] = true
	}
	if !names["mcp__vision__analyze_image"] {
		t.Fatalf("direct-exposure tool not mounted upfront; got %v", names)
	}
	if names["tool_search"] {
		t.Fatal("tool_search must not mount for direct-exposure servers")
	}
	var summary string
	for _, sec := range sections {
		if sec.Category == agent.CatMCPTools {
			summary = sec.Content
		}
	}
	if !strings.Contains(summary, "mounted directly") {
		t.Fatalf("MCP summary should describe direct exposure: %q", summary)
	}
}
