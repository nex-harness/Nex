package runner

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/store"
)

// Verify that a direct-exposure MCP server's tools are mounted by PrepareSession
// as native top-level tools next to codemode, and that codemode remains mounted.
func TestPrepareSessionMountsDirectMCPTools(t *testing.T) {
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
			"input_schema": json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`)},
		{"name": "tag_image", "description": "Tag an image", "read_only": false},
	})
	w.mcpPool.SyncServers([]store.MCPServerRecord{
		{Name: "vision", Enabled: true, Exposure: "direct", HostMode: "server_hosted", CatalogCache: cat},
		{Name: "lazy", Enabled: true, Exposure: "codemode", HostMode: "server_hosted", CatalogCache: cat},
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
	if !names["codemode"] {
		t.Fatal("codemode tool missing")
	}
	if !names["vision__analyze_image"] {
		t.Fatalf("direct tool vision__analyze_image not mounted; got %v", names)
	}
	if !names["vision__tag_image"] {
		t.Fatalf("direct tool vision__tag_image not mounted; got %v", names)
	}
	if names["lazy__analyze_image"] {
		t.Fatal("codemode-exposure tool must NOT be mounted top-level")
	}

	for _, tool := range extra {
		if tool.Name() == "vision__tag_image" {
			if tool.IsReadOnly(nil) {
				t.Fatal("tag_image must not be read-only (write approval path)")
			}
		}
		if tool.Name() == "vision__analyze_image" {
			if !tool.IsReadOnly(nil) {
				t.Fatal("analyze_image must be read-only")
			}
			if !strings.Contains(tool.Definition().Description, "[MCP vision]") {
				t.Fatalf("description missing namespace prefix: %q", tool.Definition().Description)
			}
		}
	}

	var summary string
	for _, sec := range sections {
		if sec.Category == agent.CatMCPTools {
			summary = sec.Content
		}
	}
	if !strings.Contains(summary, "top-level tools") {
		t.Fatalf("MCP summary should note direct top-level mounting: %q", summary)
	}
	if !strings.Contains(summary, "vision") {
		t.Fatalf("MCP summary missing vision namespace: %q", summary)
	}
}
