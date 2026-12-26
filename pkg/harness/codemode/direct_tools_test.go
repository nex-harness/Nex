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

func directPool(t *testing.T) *Pool {
	t.Helper()
	pool := NewPool(&stubRemoteCaller{})
	t.Cleanup(func() { pool.Close() })
	pool.SyncServers([]store.MCPServerRecord{
		{Name: "vision", Enabled: true, Exposure: "deferred", CatalogCache: directTestCatalog(t)},
		{Name: "other", Enabled: true, Exposure: "codemode", CatalogCache: directTestCatalog(t)},
		{Name: "secret", Enabled: true, Exposure: "hidden", CatalogCache: directTestCatalog(t)},
		{Name: "off", Enabled: false, Exposure: "deferred", CatalogCache: directTestCatalog(t)},
	})
	return pool
}

func TestDeferredToolEntriesFiltering(t *testing.T) {
	entries := directPool(t).DeferredToolEntries("")
	if len(entries) != 3 {
		t.Fatalf("want 3 deferred entries (vision.*), got %d: %+v", len(entries), entries)
	}
	if entries[0].FullName != "vision.analyze_image" || entries[2].FullName != "vision.vision_status" {
		t.Fatalf("unexpected entries: %+v", entries)
	}
}

func TestSanitizeMCPToolName(t *testing.T) {
	if got := SanitizeMCPToolName("vision", "analyze_image"); got != "mcp__vision__analyze_image" {
		t.Fatalf("got %q", got)
	}
	if got := SanitizeMCPToolName("my.mcp server", "weird tool.name!"); got != "mcp__my_mcp_server__weird_tool_name" {
		t.Fatalf("got %q", got)
	}
	for _, ch := range SanitizeMCPToolName("my.mcp server", "weird tool.name!") {
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-') {
			t.Fatalf("illegal char %q", ch)
		}
	}
	if got := SanitizeMCPToolName("a", strings.Repeat("x", 100)); len(got) > 64 {
		t.Fatalf("too long: %q", got)
	}
}

func newTestSearchTool(t *testing.T, guard MCPToolGuard) (*ToolSearchTool, *RetrievedTools) {
	t.Helper()
	pool := directPool(t)
	retrieved := NewRetrievedTools()
	return NewToolSearchTool(pool, "", "sess_test", guard, retrieved), retrieved
}

func TestToolSearchDiscoversAndRegisters(t *testing.T) {
	st, retrieved := newTestSearchTool(t, nil)

	// Before search: no dynamic tools.
	if dyn := st.DynamicTools(); len(dyn) != 0 {
		t.Fatalf("pre-search dynamic tools = %d", len(dyn))
	}

	res, err := st.Execute(context.Background(), "", json.RawMessage(`{"queries":["image"]}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("search failed: %s", res.Output)
	}
	// "image" matches analyze_image + tag_image (descriptions contain "image"),
	// NOT vision_status.
	if !strings.Contains(res.Output, "mcp__vision__analyze_image") || !strings.Contains(res.Output, "mcp__vision__tag_image") {
		t.Fatalf("output missing tools: %s", res.Output)
	}
	if strings.Contains(res.Output, "mcp__vision__vision_status") {
		t.Fatalf("vision_status should not match 'image': %s", res.Output)
	}
	if !strings.Contains(res.Output, "They are now available as first-class tools") {
		t.Fatalf("missing availability note: %s", res.Output)
	}

	// Retrieved set + DynamicTools now expose both tools as first-class adapters.
	if !retrieved.Has("sess_test", "vision.analyze_image") {
		t.Fatal("retrieved set missing vision.analyze_image")
	}
	dyn := st.DynamicTools()
	if len(dyn) != 2 {
		t.Fatalf("dynamic tools = %d, want 2", len(dyn))
	}
	if dyn[0].Name() != "mcp__vision__analyze_image" || dyn[0].Category() != "mcp" {
		t.Fatalf("unexpected tool: %+v", dyn[0].Definition())
	}
	if !dyn[0].IsReadOnly(nil) || dyn[1].IsReadOnly(nil) {
		t.Fatalf("read-only flags wrong: analyze_image=%v tag_image=%v", dyn[0].IsReadOnly(nil), dyn[1].IsReadOnly(nil))
	}
	def := dyn[0].Definition()
	if !strings.Contains(def.Description, "[MCP vision]") {
		t.Fatalf("description: %q", def.Description)
	}
	var schema map[string]any
	if err := json.Unmarshal(def.InputSchema, &schema); err != nil {
		t.Fatalf("schema invalid: %v", err)
	}
}

func TestToolSearchNoMatchAndValidation(t *testing.T) {
	st, _ := newTestSearchTool(t, nil)

	res, _ := st.Execute(context.Background(), "", json.RawMessage(`{"queries":["kubernetes"]}`), nil)
	if res.IsError || !strings.Contains(res.Output, "No MCP tools matched") {
		t.Fatalf("no-match result: %+v", res)
	}

	res, _ = st.Execute(context.Background(), "", json.RawMessage(`{}`), nil)
	if !res.IsError || !strings.Contains(res.Output, "queries") {
		t.Fatalf("validation result: %+v", res)
	}
}

func TestRetrievedToolsCrossRunPersistence(t *testing.T) {
	// Simulate two prompt runs sharing one RetrievedTools store: run 1 searches,
	// run 2's fresh ToolSearchTool must expose the tool without a new search.
	st1, retrieved := newTestSearchTool(t, nil)
	if _, err := st1.Execute(context.Background(), "", json.RawMessage(`{"queries":["analyze"]}`), nil); err != nil {
		t.Fatal(err)
	}

	pool := directPool(t)
	st2 := NewToolSearchTool(pool, "", "sess_test", nil, retrieved)
	dyn := st2.DynamicTools()
	if len(dyn) != 1 || dyn[0].Name() != "mcp__vision__analyze_image" {
		t.Fatalf("cross-run dynamic tools: %+v", dyn)
	}
}

func TestDynamicToolGuardBlocks(t *testing.T) {
	st, _ := newTestSearchTool(t, func(_ context.Context, fullName string, _ json.RawMessage) error {
		return errors.New("blocked by test guard: " + fullName)
	})
	if _, err := st.Execute(context.Background(), "", json.RawMessage(`{"queries":["analyze"]}`), nil); err != nil {
		t.Fatal(err)
	}
	dyn := st.DynamicTools()
	if len(dyn) != 1 {
		t.Fatalf("dynamic tools: %d", len(dyn))
	}
	res, err := dyn[0].Execute(context.Background(), "", json.RawMessage(`{}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Output, "blocked by test guard: vision.analyze_image") {
		t.Fatalf("guard result: %+v", res)
	}
}

func TestSanitizeMCPToolNameTruncationIsUnique(t *testing.T) {
	longA := strings.Repeat("create_user_profile_with_permissions_", 2) + "v1"
	longB := strings.Repeat("create_user_profile_with_permissions_", 2) + "v2"
	a := SanitizeMCPToolName("very_long_server_namespace", longA)
	b := SanitizeMCPToolName("very_long_server_namespace", longB)
	if a == b {
		t.Fatalf("truncated names collide: %q", a)
	}
	for _, name := range []string{a, b} {
		if len(name) > 64 {
			t.Fatalf("name too long (%d): %q", len(name), name)
		}
		if strings.HasPrefix(name, "_") || strings.HasSuffix(name, "_") {
			t.Fatalf("name has leading/trailing underscore: %q", name)
		}
	}
}

func TestDirectToolIsReadOnlyUsesFreshCatalog(t *testing.T) {
	pool := directPool(t)
	// Adapter was built from a stale entry claiming read-only, but the live catalog
	// now marks the tool as a write tool: IsReadOnly must follow the fresh catalog.
	stale := ToolEntry{Namespace: "vision", Name: "tag_image", FullName: "vision.tag_image", ReadOnly: true}
	adapter := NewMCPToolAdapter(pool, stale, "", nil)
	if adapter.IsReadOnly(nil) {
		t.Fatalf("IsReadOnly = true, want false from fresh catalog entry")
	}
}

func TestHasDeferredExposureServersIncludesUnhydratedLocal(t *testing.T) {
	pool := NewPool(&stubRemoteCaller{})
	t.Cleanup(func() { pool.Close() })
	pool.SyncServers([]store.MCPServerRecord{
		{Name: "local_deferred", Enabled: true, Exposure: "deferred", HostMode: "runner_local"},
	})
	if len(pool.DeferredToolEntries("")) != 0 {
		t.Fatal("expected no cached deferred entries before hydration")
	}
	if !pool.HasDeferredExposureServers("") {
		t.Fatal("HasDeferredExposureServers = false, want true for uncached local deferred server")
	}

	poolOff := NewPool(&stubRemoteCaller{})
	t.Cleanup(func() { poolOff.Close() })
	poolOff.SyncServers([]store.MCPServerRecord{
		{Name: "local_codemode", Enabled: true, Exposure: "codemode", HostMode: "runner_local"},
	})
	if poolOff.HasDeferredExposureServers("") {
		t.Fatal("HasDeferredExposureServers = true for codemode-exposure server")
	}
}

func TestDynamicToolsRefreshesCachedAdapter(t *testing.T) {
	st, _ := newTestSearchTool(t, nil)
	if _, err := st.Execute(context.Background(), "", json.RawMessage(`{"queries":["analyze"]}`), nil); err != nil {
		t.Fatal(err)
	}
	dyn := st.DynamicTools()
	if len(dyn) != 1 || !dyn[0].IsReadOnly(nil) {
		t.Fatalf("initial dynamic tools wrong: %+v", dyn)
	}
	updatedCat, err := json.Marshal([]ToolEntry{
		{Name: "analyze_image", Description: "Analyze an image (refreshed)", ReadOnly: false},
	})
	if err != nil {
		t.Fatal(err)
	}
	st.pool.SyncServers([]store.MCPServerRecord{
		{Name: "vision", Enabled: true, Exposure: "deferred", CatalogCache: updatedCat},
	})
	dyn = st.DynamicTools()
	if len(dyn) != 1 {
		t.Fatalf("dynamic tools after refresh = %d", len(dyn))
	}
	if dyn[0].IsReadOnly(nil) {
		t.Fatal("refreshed adapter still read-only; cache was not updated")
	}
	if !strings.Contains(dyn[0].Definition().Description, "refreshed") {
		t.Fatalf("refreshed adapter kept stale definition: %q", dyn[0].Definition().Description)
	}
}

func TestDirectExposureEntriesAreSeparateFromDeferred(t *testing.T) {
	pool := NewPool(&stubRemoteCaller{})
	t.Cleanup(func() { pool.Close() })
	pool.SyncServers([]store.MCPServerRecord{
		{Name: "eager", Enabled: true, Exposure: "direct", CatalogCache: directTestCatalog(t)},
	})
	if got := len(pool.DirectToolEntries("")); got != 3 {
		t.Fatalf("direct entries = %d, want 3", got)
	}
	if got := len(pool.DeferredToolEntries("")); got != 0 {
		t.Fatalf("deferred entries = %d, want 0", got)
	}
	if !pool.HasDirectExposureServers("") || pool.HasDeferredExposureServers("") {
		t.Fatal("exposure detection mixed up direct with deferred")
	}
}

func TestCodemodeSandboxOnlySeesCodemodeExposure(t *testing.T) {
	pool := directPool(t) // vision=deferred, other=codemode, secret=hidden, off=disabled
	if pool.IsCodemodeExposure("vision") {
		t.Fatal("deferred namespace reported as codemode-accessible")
	}
	if !pool.IsCodemodeExposure("other") {
		t.Fatal("codemode namespace not reported as codemode-accessible")
	}
	hits := pool.SearchTools("image", "", 20)
	if len(hits) == 0 {
		t.Fatal("expected codemode hits")
	}
	for _, h := range hits {
		if h["namespace"] != "other" {
			t.Fatalf("search leaked non-codemode namespace: %v", h)
		}
	}
	if _, err := pool.DescribeToolCtx(context.Background(), "vision.analyze_image"); err == nil {
		t.Fatal("describeToolCtx should reject deferred-exposure namespace")
	}
}

func TestWorkspaceOverrideEnableWorksWhenGloballyDisabled(t *testing.T) {
	wsAllowed := "/tmp/ws-hardware"
	wsOther := "/tmp/ws-other"

	pool := NewPool(nil)
	t.Cleanup(func() { pool.Close() })
	pool.SyncServers([]store.MCPServerRecord{
		{
			Name:               "eda_cm",
			Enabled:            false,
			Exposure:           "codemode",
			HostMode:           "runner_local",
			WorkspaceOverrides: map[string]bool{wsAllowed: true},
		},
		{
			Name:               "eda_dir",
			Enabled:            false,
			Exposure:           "direct",
			HostMode:           "runner_local",
			WorkspaceOverrides: map[string]bool{wsAllowed: true},
		},
		{
			Name:               "eda_def",
			Enabled:            false,
			Exposure:           "deferred",
			HostMode:           "runner_local",
			WorkspaceOverrides: map[string]bool{wsAllowed: true},
		},
	})

	if !pool.HasExposureServers(wsAllowed, "codemode") || !pool.HasDirectExposureServers(wsAllowed) || !pool.HasDeferredExposureServers(wsAllowed) {
		t.Fatal("expected globally disabled servers with workspace override=true to be detected in allowed workspace")
	}
	if pool.HasExposureServers(wsOther, "codemode") || pool.HasDirectExposureServers(wsOther) || pool.HasDeferredExposureServers(wsOther) {
		t.Fatal("expected globally disabled servers without override to remain hidden in other workspaces")
	}
	if pool.HasExposureServers("", "codemode") || pool.HasDirectExposureServers("") || pool.HasDeferredExposureServers("") {
		t.Fatal("expected globally disabled servers to remain hidden with empty workspace")
	}
}
