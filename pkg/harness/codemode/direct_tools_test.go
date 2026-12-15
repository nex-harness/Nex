package codemode

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/nex-harness/nex/pkg/store"
)

func directTestCatalog(t *testing.T) json.RawMessage {
	t.Helper()
	b, err := json.Marshal([]ToolEntry{
		{Name: "analyze_image", Description: "Analyze an image with a local vision model", ReadOnly: true, InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"question":{"type":"string"}},"required":["path"]}`)},
		{Name: "vision_status", Description: "Check vision service status", ReadOnly: true},
		{Name: "tag_image", Description: "Write image tags", ReadOnly: false},
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type directStubCaller struct{ online bool }

func (s *directStubCaller) IsOnline() bool { return s.online }

func (s *directStubCaller) CallRemoteMCP(_ context.Context, ns, tool string, args json.RawMessage) (json.RawMessage, error) {
	if ns == "vision" && tool == "analyze_image" {
		return json.RawMessage(`"image analyzed: ` + strings.Trim(string(args), "\n") + `"`), nil
	}
	if ns == "vision" && tool == "vision_status" {
		return json.RawMessage(`{"ok":true}`), nil
	}
	return nil, errors.New("unknown remote tool")
}

func TestDirectToolEntriesFiltering(t *testing.T) {
	pool := NewPool(&stubRemoteCaller{})
	defer pool.Close()
	pool.SyncServers([]store.MCPServerRecord{
		{Name: "vision", Enabled: true, Exposure: "direct", CatalogCache: directTestCatalog(t)},
		{Name: "other", Enabled: true, Exposure: "codemode", CatalogCache: directTestCatalog(t)},
		{Name: "secret", Enabled: true, Exposure: "hidden", CatalogCache: directTestCatalog(t)},
		{Name: "off", Enabled: false, Exposure: "direct", CatalogCache: directTestCatalog(t)},
	})

	entries := pool.DirectToolEntries("")
	if len(entries) != 3 {
		t.Fatalf("want 3 direct entries (vision.*), got %d: %+v", len(entries), entries)
	}
	if entries[0].FullName != "vision.analyze_image" || entries[2].FullName != "vision.vision_status" {
		t.Fatalf("unexpected entries: %+v", entries)
	}
}

func TestDirectToolsMountedAndExecuted(t *testing.T) {
	pool := NewPool(&directStubCaller{online: true})
	defer pool.Close()
	pool.SyncServers([]store.MCPServerRecord{
		{Name: "vision", Enabled: true, Exposure: "direct", HostMode: "server_hosted", CatalogCache: directTestCatalog(t)},
		{Name: "other", Enabled: true, Exposure: "codemode", HostMode: "server_hosted", CatalogCache: directTestCatalog(t)},
	})

	var guardSeen []string
	mounted := NewDirectTools(pool, "", func(_ context.Context, fullName string, _ json.RawMessage) error {
		guardSeen = append(guardSeen, fullName)
		return nil
	})
	if len(mounted) != 3 {
		t.Fatalf("want 3 mounted direct tools, got %d", len(mounted))
	}
	if mounted[0].Name() != "vision__analyze_image" {
		t.Fatalf("sanitized name = %q", mounted[0].Name())
	}
	if mounted[0].Category() != "mcp" {
		t.Fatalf("category = %q", mounted[0].Category())
	}

	def := mounted[0].Definition()
	if def.Name != "vision__analyze_image" || !strings.Contains(def.Description, "[MCP vision]") {
		t.Fatalf("definition = %+v", def)
	}
	var schema map[string]any
	if err := json.Unmarshal(def.InputSchema, &schema); err != nil {
		t.Fatalf("input schema invalid: %v", err)
	}

	if !mounted[0].IsReadOnly(json.RawMessage(`{}`)) {
		t.Fatal("analyze_image should be read-only")
	}
	if mounted[1].Name() != "vision__tag_image" || mounted[1].IsReadOnly(nil) {
		t.Fatalf("unexpected second tool: %s", mounted[1].Name())
	}
	if mounted[2].Name() != "vision__vision_status" {
		t.Fatalf("unexpected third tool: %s", mounted[2].Name())
	}

	// Execute routes through Pool.Call (server_hosted -> stub caller) for both
	// string results and structured JSON results.
	res, err := mounted[0].Execute(context.Background(), "", json.RawMessage(`{"path":"/tmp/a.png"}`), nil)
	if err != nil {
		t.Fatalf("execute error: %v", err)
	}
	if res.IsError || !strings.Contains(res.Output, "image analyzed") {
		t.Fatalf("execute result = %+v", res)
	}
	res2, err := mounted[2].Execute(context.Background(), "", json.RawMessage(`{}`), nil)
	if err != nil {
		t.Fatalf("execute error: %v", err)
	}
	if res2.IsError || !strings.Contains(res2.Output, `"ok": true`) {
		t.Fatalf("structured result = %+v", res2)
	}
	if len(guardSeen) != 2 || guardSeen[0] != "vision.analyze_image" || guardSeen[1] != "vision.vision_status" {
		t.Fatalf("guard calls = %v", guardSeen)
	}
}

func TestDirectToolGuardBlocksAndNameSanitization(t *testing.T) {
	pool := NewPool(&stubRemoteCaller{})
	defer pool.Close()
	// Weird namespace/tool names must sanitize to provider-safe identifiers.
	cat, _ := json.Marshal([]ToolEntry{
		{Name: "weird tool.name!", Description: "x", ReadOnly: true},
	})
	pool.SyncServers([]store.MCPServerRecord{
		{Name: "my.mcp server", Enabled: true, Exposure: "direct", CatalogCache: cat},
	})
	ts := NewDirectTools(pool, "", func(_ context.Context, fullName string, _ json.RawMessage) error {
		if fullName == "my.mcp server.weird tool.name!" {
			return errors.New("blocked by test guard")
		}
		return nil
	})
	if len(ts) != 1 {
		t.Fatalf("want 1 tool, got %d", len(ts))
	}
	if ts[0].Name() != "my_mcp_server__weird_tool_name" {
		t.Fatalf("sanitized = %q", ts[0].Name())
	}
	for _, ch := range ts[0].Name() {
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-') {
			t.Fatalf("illegal char %q in %q", ch, ts[0].Name())
		}
	}
	if len(ts[0].Name()) > 64 {
		t.Fatalf("name too long: %q", ts[0].Name())
	}

	res, err := ts[0].Execute(context.Background(), "", json.RawMessage(`{}`), nil)
	if err != nil {
		t.Fatalf("execute error: %v", err)
	}
	if !res.IsError || !strings.Contains(res.Output, "blocked by test guard") {
		t.Fatalf("guard did not block: %+v", res)
	}
}
