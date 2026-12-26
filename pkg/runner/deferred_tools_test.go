package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/appplugin"
	"github.com/nex-harness/nex/pkg/harness/browser"
	"github.com/nex-harness/nex/pkg/harness/computer"
	"github.com/nex-harness/nex/pkg/harness/prompts"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

type scriptedReqProvider struct {
	mu    sync.Mutex
	reqs  []*ai.StreamRequest
	turns []func(turn int, req *ai.StreamRequest) (*ai.Message, ai.StopReason)
}

func (p *scriptedReqProvider) Driver() ai.Driver { return ai.DriverAnthropic }

func (p *scriptedReqProvider) Stream(_ context.Context, req *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
	p.mu.Lock()
	idx := len(p.reqs)
	cp := *req
	cp.SystemSections = append([]ai.SystemSection(nil), req.SystemSections...)
	cp.Tools = append([]ai.ToolDefinition(nil), req.Tools...)
	cp.Messages = append([]ai.Message(nil), req.Messages...)
	p.reqs = append(p.reqs, &cp)
	var fn func(int, *ai.StreamRequest) (*ai.Message, ai.StopReason)
	if idx < len(p.turns) {
		fn = p.turns[idx]
	}
	p.mu.Unlock()

	msg := &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("ok")}}
	stop := ai.StopReasonEndTurn
	if fn != nil {
		msg, stop = fn(idx, &cp)
	}
	ch := make(chan ai.StreamEvent, 2)
	ch <- ai.StreamEvent{Type: ai.StreamEventDone, Message: msg, StopReason: stop}
	close(ch)
	return ch, nil
}

func (p *scriptedReqProvider) snapshotReqs() []*ai.StreamRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]*ai.StreamRequest, len(p.reqs))
	copy(out, p.reqs)
	return out
}

func toolNameSet(req *ai.StreamRequest) map[string]bool {
	set := make(map[string]bool, len(req.Tools))
	for _, td := range req.Tools {
		set[td.Name] = true
	}
	return set
}

func sectionByName(req *ai.StreamRequest, name string) (ai.SystemSection, bool) {
	for _, sec := range req.SystemSections {
		if sec.Name == name {
			return sec, true
		}
	}
	return ai.SystemSection{}, false
}

func TestDeferredToolSearchEndToEndAndCrossPromptPersistence(t *testing.T) {
	ctx := context.Background()
	ws := t.TempDir()

	prov := &scriptedReqProvider{
		turns: []func(int, *ai.StreamRequest) (*ai.Message, ai.StopReason){
			// Prompt 1 Turn 1: call tool_search for browser + memory_read
			func(_ int, _ *ai.StreamRequest) (*ai.Message, ai.StopReason) {
				return &ai.Message{
					Role: ai.RoleAssistant,
					Content: []ai.ContentBlock{
						ai.ToolCallBlock("tc_search", "tool_search", json.RawMessage(`{"queries":["browser","memory_read"]}`)),
					},
				}, ai.StopReasonToolUse
			},
			// Prompt 1 Turn 2: finish
			func(_ int, _ *ai.StreamRequest) (*ai.Message, ai.StopReason) {
				return &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("loaded")}}, ai.StopReasonEndTurn
			},
			// Prompt 2 Turn 1: should retain promoted tools across prompts
			func(_ int, _ *ai.StreamRequest) (*ai.Message, ai.StopReason) {
				return &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("still loaded")}}, ai.StopReasonEndTurn
			},
		},
	}

	bMgr := browser.NewManager(t.TempDir(), "run_def", nil, nil, nil, nil)
	bCfg := browser.DefaultConfig()
	bCfg.Enabled = true
	bMgr.UpdateConfig(bCfg)
	defer bMgr.Close()

	cMgr := computer.NewManager("run_def", nil, nil, nil)
	cCfg := computer.DefaultConfig()
	cCfg.Enabled = true
	cMgr.UpdateConfig(cCfg)
	defer cMgr.Close()

	node, err := NewNode(Config{
		RunnerID:         "run_def",
		DataDir:          t.TempDir(),
		WorkspaceDefault: ws,
		ProviderOverride: prov,
		Browser:          bMgr,
		Computer:         cMgr,
	})
	if err != nil {
		t.Fatal(err)
	}
	w := AttachDefaultSubsystems(node)
	defer func() {
		w.Close()
		_ = node.Close()
	}()

	// Disable computer-use via plugin bundle gate; keep browser-use enabled.
	node.ApplyConfigSnapshot(ctx, &protocol.ConfigSnapshot{
		PluginBundlesSynced: true,
		PluginBundles: []protocol.PluginBundleSync{
			{ID: appplugin.BuiltinBrowserUseID, Runtime: appplugin.RuntimeBuiltin, Builtin: true, Enabled: true},
			{ID: appplugin.BuiltinComputerUseID, Runtime: appplugin.RuntimeBuiltin, Builtin: true, Enabled: false},
		},
	})

	if _, err := node.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID: "sess_def_1",
		Text:      "hello",
	}, "chat", false); err != nil {
		t.Fatalf("Prompt 1: %v", err)
	}
	if _, err := node.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID: "sess_def_1",
		Text:      "follow up",
	}, "chat", false); err != nil {
		t.Fatalf("Prompt 2: %v", err)
	}

	reqs := prov.snapshotReqs()
	if len(reqs) != 3 {
		t.Fatalf("expected 3 requests, got %d", len(reqs))
	}

	// Turn 1: core tools + enter_plan_mode + tool_search; heavy/low-frequency tools deferred.
	t1 := toolNameSet(reqs[0])
	for _, want := range []string{"read", "write", "edit", "bash", "grep", "glob", "todo_write", "ask_user_question", "enter_plan_mode", "subagent", "tool_search"} {
		if !t1[want] {
			t.Fatalf("turn 1 missing eager tool %q", want)
		}
	}
	for _, deferred := range []string{"browser", "computer", "memory_read", "memory_save", "schedule_task", "websearch", "webfetch", "exit_plan_mode"} {
		if t1[deferred] {
			t.Fatalf("turn 1 should defer %q upfront", deferred)
		}
	}
	defSec, ok := sectionByName(reqs[0], "deferred_tools")
	if !ok || !strings.Contains(defSec.Content, "`browser`") || strings.Contains(defSec.Content, "`computer`") {
		t.Fatalf("unexpected deferred_tools section: ok=%v content=%q", ok, defSec.Content)
	}

	// Turn 2: browser & memory_read promoted into first-class req.Tools.
	t2 := toolNameSet(reqs[1])
	if !t2["browser"] || !t2["memory_read"] {
		t.Fatalf("turn 2 missing promoted tools; browser=%v memory_read=%v", t2["browser"], t2["memory_read"])
	}
	if t2["computer"] {
		t.Fatalf("disabled computer tool must never be promoted")
	}

	// Prompt 2 Turn 1: cross-prompt persistence keeps browser & memory_read active.
	t3 := toolNameSet(reqs[2])
	if !t3["browser"] || !t3["memory_read"] {
		t.Fatalf("prompt 2 lost promoted tools; browser=%v memory_read=%v", t3["browser"], t3["memory_read"])
	}
}

func TestContextualAutoPromotionAndUserTurnReferencedSessions(t *testing.T) {
	ctx := context.Background()
	ws := t.TempDir()
	prov := &scriptedReqProvider{}

	node, err := NewNode(Config{
		RunnerID:         "run_ctx",
		DataDir:          t.TempDir(),
		WorkspaceDefault: ws,
		ProviderOverride: prov,
	})
	if err != nil {
		t.Fatal(err)
	}
	w := AttachDefaultSubsystems(node)
	defer func() {
		w.Close()
		_ = node.Close()
	}()

	_, _ = node.store.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID:            "sess_prior_ref",
		RunnerID:      "run_ctx",
		Title:         "Prior Design",
		WorkspacePath: ws,
	})

	// 1. Prompt referencing #sess_prior_ref: reminder must land in user message,
	// NOT in SystemSections, and read_session_context must be auto-promoted.
	if _, err := node.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID: "sess_ref_main",
		Text:      "Review #sess_prior_ref please",
	}, "chat", false); err != nil {
		t.Fatalf("ExecutePrompt ref: %v", err)
	}
	// 2. Plan mode auto-promotes exit_plan_mode.
	if _, err := node.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID:      "sess_plan_main",
		Text:           "Design the refactor",
		PermissionMode: string(agent.PermissionPlan),
	}, "chat", false); err != nil {
		t.Fatalf("ExecutePrompt plan: %v", err)
	}
	// 3. /schedule auto-promotes schedule_task.
	if _, err := node.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID: "sess_sched_main",
		Text:      "/schedule check disk every morning",
	}, "chat", false); err != nil {
		t.Fatalf("ExecutePrompt schedule: %v", err)
	}

	reqs := prov.snapshotReqs()
	if len(reqs) != 3 {
		t.Fatalf("expected 3 requests, got %d", len(reqs))
	}

	if _, hasRefSec := sectionByName(reqs[0], "referenced_sessions"); hasRefSec {
		t.Fatalf("referenced_sessions must not mutate SystemSections")
	}
	lastUser := reqs[0].Messages[len(reqs[0].Messages)-1]
	if !strings.Contains(lastUser.PlainText(), "<referenced_sessions>") || !strings.Contains(lastUser.PlainText(), "sess_prior_ref (Prior Design)") {
		t.Fatalf("expected <referenced_sessions> attached to user message, got %q", lastUser.PlainText())
	}
	if lastUser.DisplayText != "Review #sess_prior_ref please" {
		t.Fatalf("expected clean DisplayText for user bubble, got %q", lastUser.DisplayText)
	}
	if !toolNameSet(reqs[0])["read_session_context"] {
		t.Fatalf("expected read_session_context auto-promoted for #sess_... prompt")
	}
	if !toolNameSet(reqs[1])["exit_plan_mode"] {
		t.Fatalf("expected exit_plan_mode auto-promoted in plan mode")
	}
	if !toolNameSet(reqs[2])["schedule_task"] {
		t.Fatalf("expected schedule_task auto-promoted for /schedule prompt")
	}
}

func TestSubagentRoleScopedToolsAndSkills(t *testing.T) {
	ctx := context.Background()
	ws := t.TempDir()
	prov := &scriptedReqProvider{}

	bMgr := browser.NewManager(t.TempDir(), "run_sub", nil, nil, nil, nil)
	bCfg := browser.DefaultConfig()
	bCfg.Enabled = true
	bMgr.UpdateConfig(bCfg)
	defer bMgr.Close()

	cMgr := computer.NewManager("run_sub", nil, nil, nil)
	cCfg := computer.DefaultConfig()
	cCfg.Enabled = true
	cMgr.UpdateConfig(cCfg)
	defer cMgr.Close()

	node, err := NewNode(Config{
		RunnerID:         "run_sub",
		DataDir:          t.TempDir(),
		WorkspaceDefault: ws,
		ProviderOverride: prov,
		Browser:          bMgr,
		Computer:         cMgr,
	})
	if err != nil {
		t.Fatal(err)
	}
	w := AttachDefaultSubsystems(node)
	defer func() {
		w.Close()
		_ = node.Close()
	}()

	// Seed a registry skill (non-workspace scope) + a workspace skill.
	_ = node.store.UpsertSkill(ctx, store.SkillRecord{
		ID:          "sk_reg",
		Name:        "global-registry-skill",
		Description: "Registry skill not specific to this repo",
		ContentMD:   "body",
		Enabled:     true,
	})
	wsSkillDir := filepath.Join(ws, ".nex", "skills", "repo-local-skill")
	if err := os.MkdirAll(wsSkillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(wsSkillDir, "SKILL.md"), []byte("---\nname: repo-local-skill\ndescription: Local workspace skill\n---\nbody\n"), 0o644)

	runSub := func(sessID, role string) *ai.StreamRequest {
		_, _ = node.store.CreateOrUpdateSession(ctx, store.SessionRecord{
			ID:               sessID,
			RunnerID:         "run_sub",
			ParentSessionID:  "sess_parent",
			Depth:            1,
			WorkspacePath:    ws,
			AgentProfileSlug: role,
			PermissionMode:   string(agent.PermissionFullAccess),
		})
		if _, err := node.ExecutePrompt(ctx, protocol.PromptPayload{
			SessionID:        sessID,
			WorkspacePath:    ws,
			AgentProfileSlug: role,
			Text:             "do task",
		}, "subagent", false); err != nil {
			t.Fatalf("ExecutePrompt role=%s: %v", role, err)
		}
		reqs := prov.snapshotReqs()
		return reqs[len(reqs)-1]
	}

	// 1. Explore subagent: read-only eager tools only; write/edit/browser/computer/ask_user stripped; workspace skills only.
	expReq := runSub("sess_sub_exp", prompts.SubagentExplore)
	expTools := toolNameSet(expReq)
	for _, want := range []string{"read", "grep", "glob", "bash", "task_output", "task_stop", "tool_search"} {
		if !expTools[want] {
			t.Fatalf("explore missing eager tool %q", want)
		}
	}
	expDef, _ := sectionByName(expReq, "deferred_tools")
	for _, forbidden := range []string{"write", "edit", "browser", "computer", "ask_user_question", "memory_save", "schedule_task", "subagent", "enter_plan_mode"} {
		if expTools[forbidden] || strings.Contains(expDef.Content, "`"+forbidden+"`") {
			t.Fatalf("explore subagent must omit %q (eager=%v, deferred=%q)", forbidden, expTools[forbidden], expDef.Content)
		}
	}
	if skSec, ok := sectionByName(expReq, "available_skills"); !ok || !strings.Contains(skSec.Content, "repo-local-skill") || strings.Contains(skSec.Content, "global-registry-skill") {
		t.Fatalf("explore subagent should only include workspace skills, got ok=%v content=%q", ok, skSec.Content)
	}

	// 2. Browser subagent: browser + codemode eager; computer/edit/grep/glob stripped.
	brwReq := runSub("sess_sub_brw", prompts.SubagentBrowser)
	brwTools := toolNameSet(brwReq)
	if !brwTools["browser"] || !brwTools["codemode"] {
		t.Fatalf("browser subagent should eagerly mount browser and codemode; got %v", brwTools)
	}
	brwDef, _ := sectionByName(brwReq, "deferred_tools")
	for _, forbidden := range []string{"computer", "edit", "grep", "glob", "ask_user_question", "schedule_task"} {
		if brwTools[forbidden] || strings.Contains(brwDef.Content, "`"+forbidden+"`") {
			t.Fatalf("browser subagent must omit %q", forbidden)
		}
	}

	// 3. Computer subagent: computer eager; browser/edit/codemode stripped.
	cmpReq := runSub("sess_sub_cmp", prompts.SubagentComputer)
	cmpTools := toolNameSet(cmpReq)
	if !cmpTools["computer"] {
		t.Fatalf("computer subagent should eagerly mount computer; got %v", cmpTools)
	}
	cmpDef, _ := sectionByName(cmpReq, "deferred_tools")
	for _, forbidden := range []string{"browser", "write", "edit", "codemode", "ask_user_question"} {
		if cmpTools[forbidden] || strings.Contains(cmpDef.Content, "`"+forbidden+"`") {
			t.Fatalf("computer subagent must omit %q", forbidden)
		}
	}
}

func TestCanonicalSectionOrderAndSessionMemorySnapshot(t *testing.T) {
	ctx := context.Background()
	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, "AGENTS.md"), []byte("Use pure Go."), 0o644)

	prov := &scriptedReqProvider{}
	node, err := NewNode(Config{
		RunnerID:         "run_order",
		DataDir:          t.TempDir(),
		WorkspaceDefault: ws,
		ProviderOverride: prov,
	})
	if err != nil {
		t.Fatal(err)
	}
	w := AttachDefaultSubsystems(node)
	defer func() {
		w.Close()
		_ = node.Close()
	}()

	// Add a codemode MCP server + initial memory + workspace skill so all 7 sections populate.
	cat, _ := json.Marshal([]map[string]any{{"name": "ping", "description": "ping", "read_only": true}})
	w.mcpPool.SyncServers([]store.MCPServerRecord{
		{Name: "ops", Enabled: true, Exposure: "codemode", HostMode: "server_hosted", CatalogCache: cat},
	})
	_, _ = node.store.UpsertMemory(ctx, store.MemoryRecord{
		ID:            "mem_init",
		Scope:         "project",
		WorkspacePath: ws,
		Category:      "convention",
		Title:         "Initial Rule",
		Content:       "Run go test",
	})
	wsSkillDir := filepath.Join(ws, ".nex", "skills", "demo-skill")
	_ = os.MkdirAll(wsSkillDir, 0o755)
	_ = os.WriteFile(filepath.Join(wsSkillDir, "SKILL.md"), []byte("---\nname: demo-skill\ndescription: Demo\n---\nbody\n"), 0o644)

	// Turn 1 of session
	if _, err := node.ExecutePrompt(ctx, protocol.PromptPayload{SessionID: "sess_ord", Text: "first"}, "chat", false); err != nil {
		t.Fatal(err)
	}

	// Simulate background auto-memory extraction adding a new memory after Turn 1.
	_, _ = node.store.UpsertMemory(ctx, store.MemoryRecord{
		ID:            "mem_mid_session",
		Scope:         "project",
		WorkspacePath: ws,
		Category:      "fact",
		Title:         "Late Memory",
		Content:       "Should not bust active session cache",
	})

	// Turn 2 of SAME session must reuse memory snapshot (cache-stable!).
	if _, err := node.ExecutePrompt(ctx, protocol.PromptPayload{SessionID: "sess_ord", Text: "second"}, "chat", false); err != nil {
		t.Fatal(err)
	}

	// Brand-new session must pick up the new memory.
	if _, err := node.ExecutePrompt(ctx, protocol.PromptPayload{SessionID: "sess_fresh", Text: "fresh"}, "chat", false); err != nil {
		t.Fatal(err)
	}

	reqs := prov.snapshotReqs()
	if len(reqs) != 3 {
		t.Fatalf("expected 3 requests, got %d", len(reqs))
	}

	// Verify canonical stability order on Turn 1:
	// core -> instructions -> available_skills -> mcp_namespaces -> deferred_tools -> subagent_roles -> environment -> memories
	gotOrder := make([]string, 0, len(reqs[0].SystemSections))
	for _, s := range reqs[0].SystemSections {
		gotOrder = append(gotOrder, s.Name)
	}
	wantOrder := []string{"core", "instructions", "available_skills", "mcp_namespaces", "deferred_tools", "subagent_roles", "environment", "memories"}
	if strings.Join(gotOrder, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("unexpected section order: got %v, want %v", gotOrder, wantOrder)
	}

	// Active session Turn 2 must keep byte-identical memories section (no cache bust).
	m1, _ := sectionByName(reqs[0], "memories")
	m2, _ := sectionByName(reqs[1], "memories")
	if m1.Content != m2.Content {
		t.Fatalf("memories mutated mid-session (cache busted):\n--- t1 ---\n%s\n--- t2 ---\n%s", m1.Content, m2.Content)
	}
	if strings.Contains(m2.Content, "Late Memory") {
		t.Fatalf("mid-session memory should not mutate active session prompt")
	}

	// New session sees the new memory.
	m3, _ := sectionByName(reqs[2], "memories")
	if !strings.Contains(m3.Content, "Late Memory") {
		t.Fatalf("fresh session should include newly saved memory, got:\n%s", m3.Content)
	}
}

func TestUnifiedToolSearchMergesBuiltinsAndDeferredMCP(t *testing.T) {
	ctx := context.Background()
	ws := t.TempDir()

	prov := &scriptedReqProvider{
		turns: []func(int, *ai.StreamRequest) (*ai.Message, ai.StopReason){
			func(_ int, _ *ai.StreamRequest) (*ai.Message, ai.StopReason) {
				return &ai.Message{
					Role: ai.RoleAssistant,
					Content: []ai.ContentBlock{
						ai.ToolCallBlock("tc_u1", "tool_search", json.RawMessage(`{"queries":["analyze","schedule"]}`)),
					},
				}, ai.StopReasonToolUse
			},
			func(_ int, _ *ai.StreamRequest) (*ai.Message, ai.StopReason) {
				return &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("done")}}, ai.StopReasonEndTurn
			},
		},
	}

	node, err := NewNode(Config{
		RunnerID:         "run_uni",
		DataDir:          t.TempDir(),
		WorkspaceDefault: ws,
		ProviderOverride: prov,
	})
	if err != nil {
		t.Fatal(err)
	}
	w := AttachDefaultSubsystems(node)
	defer func() {
		w.Close()
		_ = node.Close()
	}()

	cat, _ := json.Marshal([]map[string]any{
		{"name": "analyze_image", "description": "Analyze an image", "read_only": true,
			"input_schema": json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`)},
	})
	w.mcpPool.SyncServers([]store.MCPServerRecord{
		{Name: "vision", Enabled: true, Exposure: "deferred", HostMode: "server_hosted", CatalogCache: cat},
	})

	if _, err := node.ExecutePrompt(ctx, protocol.PromptPayload{SessionID: "sess_uni", Text: "check"}, "chat", false); err != nil {
		t.Fatal(err)
	}

	reqs := prov.snapshotReqs()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 turns, got %d", len(reqs))
	}

	// Exactly ONE tool_search tool in req.Tools (no duplicate MCP + built-in search tools).
	searchCount := 0
	for _, td := range reqs[0].Tools {
		if td.Name == "tool_search" {
			searchCount++
		}
	}
	if searchCount != 1 {
		t.Fatalf("expected exactly 1 unified tool_search tool, got %d", searchCount)
	}

	// Turn 2 must have BOTH the deferred built-in (schedule_task) and deferred MCP (mcp__vision__analyze_image).
	t2 := toolNameSet(reqs[1])
	if !t2["schedule_task"] || !t2["mcp__vision__analyze_image"] {
		t.Fatalf("unified tool_search failed to promote both built-in and MCP tools: schedule=%v mcp=%v", t2["schedule_task"], t2["mcp__vision__analyze_image"])
	}
}

func TestPromptFootprintRegressionBudget(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx := context.Background()
	ws := t.TempDir()
	prov := &scriptedReqProvider{}

	bMgr := browser.NewManager(t.TempDir(), "run_budget", nil, nil, nil, nil)
	bCfg := browser.DefaultConfig()
	bCfg.Enabled = true
	bMgr.UpdateConfig(bCfg)
	defer bMgr.Close()

	cMgr := computer.NewManager("run_budget", nil, nil, nil)
	cCfg := computer.DefaultConfig()
	cCfg.Enabled = true
	cMgr.UpdateConfig(cCfg)
	defer cMgr.Close()

	node, err := NewNode(Config{
		RunnerID:         "run_budget",
		DataDir:          t.TempDir(),
		WorkspaceDefault: ws,
		ProviderOverride: prov,
		Browser:          bMgr,
		Computer:         cMgr,
	})
	if err != nil {
		t.Fatal(err)
	}
	w := AttachDefaultSubsystems(node)
	defer func() {
		w.Close()
		_ = node.Close()
	}()

	if _, err := node.ExecutePrompt(ctx, protocol.PromptPayload{SessionID: "sess_budget_main", Text: "hello"}, "chat", false); err != nil {
		t.Fatal(err)
	}
	_, _ = node.store.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID:               "sess_budget_exp",
		RunnerID:         "run_budget",
		ParentSessionID:  "sess_budget_main",
		Depth:            1,
		WorkspacePath:    ws,
		AgentProfileSlug: prompts.SubagentExplore,
		PermissionMode:   string(agent.PermissionReadOnly),
	})
	if _, err := node.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID:        "sess_budget_exp",
		WorkspacePath:    ws,
		AgentProfileSlug: prompts.SubagentExplore,
		Text:             "find foo",
	}, "subagent", false); err != nil {
		t.Fatal(err)
	}

	reqs := prov.snapshotReqs()
	measure := func(label string, req *ai.StreamRequest) (toolBytes, secBytes int) {
		tb, _ := json.Marshal(req.Tools)
		toolBytes = len(tb)
		for _, s := range req.SystemSections {
			secBytes += len(s.Content)
		}
		t.Logf("%s: tools=%d (%d B, ~%d tok), sections=%d (%d B, ~%d tok), total=%d B (~%d tok)",
			label, len(req.Tools), toolBytes, toolBytes/4, len(req.SystemSections), secBytes, secBytes/4,
			toolBytes+secBytes, (toolBytes+secBytes)/4)
		return toolBytes, secBytes
	}

	mainToolsB, _ := measure("main(hello)", reqs[0])
	expToolsB, _ := measure("explore(subagent)", reqs[1])

	if mainToolsB > 15_000 {
		t.Fatalf("main eager tool schema footprint regressed: %d B > 15000 B", mainToolsB)
	}
	if expToolsB > 7_500 {
		t.Fatalf("explore eager tool schema footprint regressed: %d B > 7500 B", expToolsB)
	}
}

func TestEnterPlanModeAutoPromotesExitPlanModeMidRun(t *testing.T) {
	ctx := context.Background()
	ws := t.TempDir()

	prov := &scriptedReqProvider{
		turns: []func(int, *ai.StreamRequest) (*ai.Message, ai.StopReason){
			// Turn 1 (interactive): call enter_plan_mode directly without tool_search.
			func(_ int, _ *ai.StreamRequest) (*ai.Message, ai.StopReason) {
				return &ai.Message{
					Role: ai.RoleAssistant,
					Content: []ai.ContentBlock{
						ai.ToolCallBlock("tc_enter", "enter_plan_mode", json.RawMessage(`{"reason":"multi-file refactor"}`)),
					},
				}, ai.StopReasonToolUse
			},
			// Turn 2 (now in plan mode): exit_plan_mode must already be promoted into req.Tools.
			func(_ int, _ *ai.StreamRequest) (*ai.Message, ai.StopReason) {
				return &ai.Message{
					Role: ai.RoleAssistant,
					Content: []ai.ContentBlock{
						ai.ToolCallBlock("tc_exit", "exit_plan_mode", json.RawMessage(`{"title":"Refactor Plan","plan_markdown":"1. Inspect\n2. Refactor"}`)),
					},
				}, ai.StopReasonToolUse
			},
			// Turn 3: present summary and finish.
			func(_ int, _ *ai.StreamRequest) (*ai.Message, ai.StopReason) {
				return &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("Plan ready for review.")}}, ai.StopReasonEndTurn
			},
		},
	}

	node, err := NewNode(Config{
		RunnerID:         "run_plan_mid",
		DataDir:          t.TempDir(),
		WorkspaceDefault: ws,
		ProviderOverride: prov,
	})
	if err != nil {
		t.Fatal(err)
	}
	w := AttachDefaultSubsystems(node)
	defer func() {
		w.Close()
		_ = node.Close()
	}()

	if _, err := node.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID:      "sess_plan_mid",
		Text:           "Refactor the authentication layer across server and runner",
		PermissionMode: string(agent.PermissionInteractive),
	}, "chat", false); err != nil {
		t.Fatalf("ExecutePrompt: %v", err)
	}

	reqs := prov.snapshotReqs()
	if len(reqs) != 3 {
		t.Fatalf("expected 3 turns, got %d", len(reqs))
	}

	t1 := toolNameSet(reqs[0])
	if !t1["enter_plan_mode"] {
		t.Fatalf("turn 1 must eagerly expose enter_plan_mode")
	}
	if t1["exit_plan_mode"] {
		t.Fatalf("turn 1 should keep exit_plan_mode deferred before entering plan mode")
	}

	t2 := toolNameSet(reqs[1])
	if !t2["exit_plan_mode"] {
		t.Fatalf("turn 2 must auto-promote exit_plan_mode immediately after enter_plan_mode")
	}
}
