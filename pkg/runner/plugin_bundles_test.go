package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
		if req == nil {
			return false
		}
		for _, td := range req.Tools {
			if td.Name == name {
				return true
			}
		}
		return false
	}
	sectionContent := func(req *ai.StreamRequest, name string) string {
		if req == nil {
			return ""
		}
		for _, sec := range req.SystemSections {
			if sec.Name == name {
				return sec.Content
			}
		}
		return ""
	}
	hasSection := func(req *ai.StreamRequest, name string) bool {
		return sectionContent(req, name) != ""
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
	deferred1 := sectionContent(req1, "deferred_tools")
	if hasTool(req1, "browser") || strings.Contains(deferred1, "`browser`") || hasSection(req1, "control_browser") {
		t.Fatalf("expected browser tool omitted when browser-use disabled; deferred=%q", deferred1)
	}
	if hasTool(req1, "computer") || hasSection(req1, "control_computer") {
		t.Fatalf("expected computer to be deferred without duplicate control_computer section")
	}
	if !strings.Contains(deferred1, "`computer`") || !hasTool(req1, "tool_search") {
		t.Fatalf("expected computer advertised in deferred_tools with tool_search when computer-use enabled; deferred=%q", deferred1)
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
	deferred2 := sectionContent(req2, "deferred_tools")
	if hasTool(req2, "browser") || strings.Contains(deferred2, "`browser`") || hasSection(req2, "control_browser") ||
		hasTool(req2, "computer") || strings.Contains(deferred2, "`computer`") || hasSection(req2, "control_computer") {
		t.Fatalf("expected neither browser nor computer available when both excluded; deferred=%q", deferred2)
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
	deferred3 := sectionContent(req3, "deferred_tools")
	if !strings.Contains(deferred3, "`browser`") || !strings.Contains(deferred3, "`computer`") || !hasTool(req3, "tool_search") {
		t.Fatalf("expected both browser and computer advertised in deferred_tools when both enabled; deferred=%q", deferred3)
	}
	if hasSection(req3, "control_browser") || hasSection(req3, "control_computer") {
		t.Fatalf("expected redundant control_browser/control_computer guidance sections omitted")
	}
}

func TestWorkflowBundlePluginExecutionAndRunnerEntry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	prov := &recordingProvider{}

	node, err := NewNode(Config{
		RunnerID:         "run_wf_bundle",
		DataDir:          t.TempDir(),
		WorkspaceDefault: t.TempDir(),
		ProviderOverride: prov,
	})
	if err != nil {
		t.Fatalf("new node: %v", err)
	}
	wiring := AttachDefaultSubsystems(node)
	defer func() {
		wiring.Close()
		_ = node.Close()
	}()
	node.cfg.Extensions = wiring

	_ = node.Store().UpsertProvider(ctx, store.ProviderRecord{
		ID:      "p1",
		Name:    "Mock",
		Driver:  ai.DriverAnthropic,
		APIKey:  "k",
		Enabled: true,
	})

	runnerJS := `module.exports = function(nex) {
		nex.registerTool("bundle_check_tool", {
			description: "Check bundle tool",
			inputSchema: { type: "object", properties: {} },
			execute: function() { return "checked"; }
		});
	};`

	node.ApplyConfigSnapshot(ctx, &protocol.ConfigSnapshot{
		PluginBundlesSynced: true,
		PluginBundles: []protocol.PluginBundleSync{
			{
				ID:       "qa-bundle",
				Name:     "QA Bundle",
				Version:  "1.0.0",
				Runtime:  appplugin.RuntimeJS,
				Provides: []string{"workflow", "agent.skill", "agent.tool"},
				Enabled:  true,
				RunnerJS: runnerJS,
				Workflows: []protocol.PluginWorkflowSync{
					{
						Name:        "qa-pass",
						Title:       "QA Pass",
						Description: "Run QA checklist",
						Kind:        "prompt",
						Body:        "Execute QA steps for: {{args}}",
					},
				},
				Skills: []protocol.PluginSkillSync{
					{
						Name:        "qa-rules",
						Description: "QA guidelines",
						ContentMD:   "Always verify regression tests.",
					},
				},
			},
		},
	})

	if _, err := node.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID: "sess_wf_bundle_1",
		Text:      "/qa-pass checkout-flow",
	}, "chat", false); err != nil {
		t.Fatalf("ExecutePrompt workflow bundle: %v", err)
	}

	req := prov.lastReq()
	if req == nil || len(req.Messages) == 0 {
		t.Fatalf("expected recorded StreamRequest")
	}
	var userText string
	for _, b := range req.Messages[len(req.Messages)-1].Content {
		userText += b.Text
	}
	if userText != "Execute QA steps for: checkout-flow" {
		t.Fatalf("expected expanded workflow prompt, got %q", userText)
	}

	var foundTool, foundSkill bool
	for _, td := range req.Tools {
		if td.Name == "bundle_check_tool" {
			foundTool = true
			break
		}
	}
	for _, sec := range req.SystemSections {
		if sec.Name == "plugin_skills:qa-bundle" {
			t.Fatalf("plugin bundle skills must use progressive disclosure, not raw inline section %q", sec.Name)
		}
		if sec.Name == "available_skills" && strings.Contains(sec.Content, "- qa-rules: QA guidelines") && !strings.Contains(sec.Content, "Always verify regression tests.") {
			foundSkill = true
		}
	}
	if !foundTool || !foundSkill {
		t.Fatalf("expected bundled tool (%v) and progressive-disclosure skill index (%v) mounted", foundTool, foundSkill)
	}
	materializedPath := filepath.Join(node.DataDir(), "plugin-skills", "qa-bundle", "qa-rules", "SKILL.md")
	if rawSkill, err := os.ReadFile(materializedPath); err != nil || !strings.Contains(string(rawSkill), "Always verify regression tests.") {
		t.Fatalf("expected materialized plugin SKILL.md at %s, err=%v content=%q", materializedPath, err, string(rawSkill))
	}

	// Pruning the bundle removes the custom tool, skill catalog entry, materialized file, and workflow expansion.
	node.ApplyConfigSnapshot(ctx, &protocol.ConfigSnapshot{
		PluginBundlesSynced: true,
		PluginBundles:       []protocol.PluginBundleSync{},
	})
	if _, err := node.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID: "sess_wf_bundle_2",
		Text:      "/qa-pass checkout-flow",
	}, "chat", false); err != nil {
		t.Fatalf("ExecutePrompt after prune: %v", err)
	}
	req2 := prov.lastReq()
	var userText2 string
	for _, b := range req2.Messages[len(req2.Messages)-1].Content {
		userText2 += b.Text
	}
	if userText2 != "/qa-pass checkout-flow" {
		t.Fatalf("expected unexpanded slash text after prune, got %q", userText2)
	}
	for _, td := range req2.Tools {
		if td.Name == "bundle_check_tool" {
			t.Fatalf("expected bundled tool removed after prune")
		}
	}
	for _, sec := range req2.SystemSections {
		if sec.Name == "available_skills" && strings.Contains(sec.Content, "qa-rules") {
			t.Fatalf("expected bundled skill removed from available_skills after prune:\n%s", sec.Content)
		}
	}
	if _, err := os.Stat(materializedPath); !os.IsNotExist(err) {
		t.Fatalf("expected materialized plugin SKILL.md pruned from disk, stat err=%v", err)
	}
}
