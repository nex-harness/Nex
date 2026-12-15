package runner

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/appplugin"
	"github.com/nex-harness/nex/pkg/harness/browser"
	"github.com/nex-harness/nex/pkg/harness/computer"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

func TestPluginBundlesSyncPruneAndPersist(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	ctx := context.Background()

	node, err := NewNode(Config{
		RunnerID: "run_bundles",
		DataDir:  dataDir,
	})
	if err != nil {
		t.Fatalf("new node: %v", err)
	}

	// Fallback applies before any bundle is synced.
	if !node.IsBuiltinPluginEnabled("browser-use", true) {
		t.Fatalf("expected fallback true when bundle absent before sync")
	}

	node.ApplyConfigSnapshot(ctx, &protocol.ConfigSnapshot{
		PluginBundlesSynced: true,
		PluginBundles: []protocol.PluginBundleSync{
			{
				ID:       "browser-use",
				Name:     "Browser Use",
				Version:  "1.0.0",
				Runtime:  "builtin",
				Builtin:  true,
				Provides: []string{"agent.tool", "ui.stream"},
				Enabled:  false,
				Config:   map[string]any{"headless": true},
			},
			{
				ID:       "review-wf",
				Name:     "Review Workflow",
				Version:  "0.1.0",
				Runtime:  "declarative",
				Provides: []string{"workflow"},
				Enabled:  true,
			},
		},
	})

	if node.IsBuiltinPluginEnabled("browser-use", true) {
		t.Fatalf("expected synced Enabled=false to override fallback=true")
	}
	if len(node.ListPluginBundles()) != 2 {
		t.Fatalf("expected 2 synced bundles, got %+v", node.ListPluginBundles())
	}

	// Reopen Node from same DataDir to verify disk persistence across restarts.
	_ = node.Close()
	node2, err := NewNode(Config{
		RunnerID: "run_bundles",
		DataDir:  dataDir,
	})
	if err != nil {
		t.Fatalf("reopen node: %v", err)
	}
	defer node2.Close()

	if node2.IsBuiltinPluginEnabled("browser-use", true) {
		t.Fatalf("expected persisted Enabled=false across restart")
	}
	if b, ok := node2.PluginBundle("review-wf"); !ok || !b.Enabled {
		t.Fatalf("expected persisted review-wf bundle across restart, got ok=%v bundle=%+v", ok, b)
	}

	// Subsequent empty snapshot with PluginBundlesSynced=true prunes removed bundles
	// and treats omitted builtins as disabled (excluded by runner scope).
	node2.ApplyConfigSnapshot(ctx, &protocol.ConfigSnapshot{
		PluginBundlesSynced: true,
		PluginBundles:       []protocol.PluginBundleSync{},
	})
	if len(node2.ListPluginBundles()) != 0 {
		t.Fatalf("expected bundles pruned after empty sync, got %+v", node2.ListPluginBundles())
	}
	if node2.IsBuiltinPluginEnabled("browser-use", true) {
		t.Fatalf("expected excluded builtin disabled once PluginBundlesSynced=true")
	}
}

type dummyStubTool struct {
	name string
}

func (d dummyStubTool) Name() string     { return d.name }
func (d dummyStubTool) Category() string { return "system" }
func (d dummyStubTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{Name: d.name, Description: d.name, InputSchema: json.RawMessage(`{"type":"object"}`)}
}
func (d dummyStubTool) IsReadOnly(json.RawMessage) bool { return true }
func (d dummyStubTool) Execute(context.Context, string, json.RawMessage, tools.UpdateFunc) (tools.Result, error) {
	return tools.Result{Output: "ok"}, nil
}

type stubBrowserHandler struct{}

func (stubBrowserHandler) Enabled() bool                         { return true }
func (stubBrowserHandler) UpdateConfig(browser.Config)           {}
func (stubBrowserHandler) SessionTool(string, string) tools.Tool { return dummyStubTool{name: "browser"} }
func (stubBrowserHandler) HandleControl(context.Context, browser.ControlRequest) (browser.SessionStatePayload, error) {
	return browser.SessionStatePayload{}, nil
}
func (stubBrowserHandler) HandleInput(context.Context, browser.InputEvent) error { return nil }
func (stubBrowserHandler) HandleHandoffResolution(string, bool) bool             { return false }
func (stubBrowserHandler) Probe(context.Context) browser.ProbeResult             { return browser.ProbeResult{} }
func (stubBrowserHandler) Install(context.Context, string) (browser.ProbeResult, error) {
	return browser.ProbeResult{}, nil
}
func (stubBrowserHandler) ClearData(string) error { return nil }
func (stubBrowserHandler) Close()                 {}

type stubComputerHandler struct{}

func (stubComputerHandler) Enabled() bool                         { return true }
func (stubComputerHandler) UpdateConfig(computer.Config)          {}
func (stubComputerHandler) SessionTool(string, string) tools.Tool { return dummyStubTool{name: "computer"} }
func (stubComputerHandler) HandleControl(context.Context, json.RawMessage) (computer.SessionStatePayload, error) {
	return computer.SessionStatePayload{}, nil
}
func (stubComputerHandler) HandleInput(context.Context, json.RawMessage) error { return nil }
func (stubComputerHandler) HandleHandoffResolution(string, bool) bool          { return false }
func (stubComputerHandler) Probe(context.Context) computer.ProbeResult         { return computer.ProbeResult{} }
func (stubComputerHandler) Close()                                             {}

type recordingProvider struct {
	mu   sync.Mutex
	reqs []*ai.StreamRequest
}

func (p *recordingProvider) Driver() ai.Driver { return ai.DriverAnthropic }
func (p *recordingProvider) Stream(_ context.Context, req *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
	p.mu.Lock()
	p.reqs = append(p.reqs, req)
	p.mu.Unlock()
	ch := make(chan ai.StreamEvent, 2)
	msg := &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("ok")}}
	ch <- ai.StreamEvent{Type: ai.StreamEventDone, Message: msg, StopReason: ai.StopReasonEndTurn}
	close(ch)
	return ch, nil
}
func (p *recordingProvider) lastReq() *ai.StreamRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.reqs) == 0 {
		return nil
	}
	return p.reqs[len(p.reqs)-1]
}

func TestBuiltinPluginsGateToolsAndGuidanceInExecutePrompt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	prov := &recordingProvider{}

	node, err := NewNode(Config{
		RunnerID:         "run_gate",
		DataDir:          t.TempDir(),
		WorkspaceDefault: t.TempDir(),
		ProviderOverride: prov,
		Browser:          stubBrowserHandler{},
		Computer:         stubComputerHandler{},
	})
	if err != nil {
		t.Fatalf("new node: %v", err)
	}
	defer node.Close()

	_ = node.Store().UpsertProvider(ctx, store.ProviderRecord{
		ID:      "p1",
		Name:    "Mock",
		Driver:  ai.DriverAnthropic,
		APIKey:  "k",
		Enabled: true,
	})

	hasTool := func(req *ai.StreamRequest, name string) bool {
		for _, td := range req.Tools {
			if td.Name == name {
				return true
			}
		}
		return false
	}
	hasSection := func(req *ai.StreamRequest, name string) bool {
		for _, sec := range req.SystemSections {
			if sec.Name == name {
				return true
			}
		}
		return false
	}

	// 1. browser-use disabled, computer-use enabled
	node.ApplyConfigSnapshot(ctx, &protocol.ConfigSnapshot{
		PluginBundlesSynced: true,
		PluginBundles: []protocol.PluginBundleSync{
			{ID: appplugin.BuiltinBrowserUseID, Runtime: appplugin.RuntimeBuiltin, Builtin: true, Enabled: false},
			{ID: appplugin.BuiltinComputerUseID, Runtime: appplugin.RuntimeBuiltin, Builtin: true, Enabled: true},
		},
	})
	if _, err := node.ExecutePrompt(ctx, protocol.PromptPayload{SessionID: "sess_gate_1", Text: "hi"}, "chat", false); err != nil {
		t.Fatalf("ExecutePrompt 1: %v", err)
	}
	req1 := prov.lastReq()
	if hasTool(req1, "browser") || hasSection(req1, "control_browser") {
		t.Fatalf("expected browser tool and guidance omitted when browser-use disabled")
	}
	if !hasTool(req1, "computer") || !hasSection(req1, "control_computer") {
		t.Fatalf("expected computer tool and guidance present when computer-use enabled")
	}

	// 2. Both disabled/excluded via empty synced bundles
	node.ApplyConfigSnapshot(ctx, &protocol.ConfigSnapshot{
		PluginBundlesSynced: true,
		PluginBundles:       []protocol.PluginBundleSync{},
	})
	if _, err := node.ExecutePrompt(ctx, protocol.PromptPayload{SessionID: "sess_gate_2", Text: "hi"}, "chat", false); err != nil {
		t.Fatalf("ExecutePrompt 2: %v", err)
	}
	req2 := prov.lastReq()
	if hasTool(req2, "browser") || hasSection(req2, "control_browser") || hasTool(req2, "computer") || hasSection(req2, "control_computer") {
		t.Fatalf("expected neither browser nor computer tools/guidance when both excluded")
	}

	// 3. Both enabled
	node.ApplyConfigSnapshot(ctx, &protocol.ConfigSnapshot{
		PluginBundlesSynced: true,
		PluginBundles: []protocol.PluginBundleSync{
			{ID: appplugin.BuiltinBrowserUseID, Runtime: appplugin.RuntimeBuiltin, Builtin: true, Enabled: true},
			{ID: appplugin.BuiltinComputerUseID, Runtime: appplugin.RuntimeBuiltin, Builtin: true, Enabled: true},
		},
	})
	if _, err := node.ExecutePrompt(ctx, protocol.PromptPayload{SessionID: "sess_gate_3", Text: "hi"}, "chat", false); err != nil {
		t.Fatalf("ExecutePrompt 3: %v", err)
	}
	req3 := prov.lastReq()
	if !hasTool(req3, "browser") || !hasSection(req3, "control_browser") || !hasTool(req3, "computer") || !hasSection(req3, "control_computer") {
		t.Fatalf("expected both browser and computer tools/guidance when both enabled")
	}
}
