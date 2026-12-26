package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nex-harness/nex/pkg/acp"
	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/browser"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/store"
)

// acpBridgeDescriptor mirrors the ACP `mcpServers` entry produced by serveACPMCP.
type acpBridgeDescriptor struct {
	Type    string `json:"type"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	Headers []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"headers"`
}

// newACPBridgeNode builds a local-only Runner (no Server connection) for ACP bridge tests.
func newACPBridgeNode(t *testing.T) *Node {
	t.Helper()
	n, err := NewNode(Config{
		RunnerID:         "test",
		DataDir:          t.TempDir(),
		WorkspaceDefault: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewNode: %v", err)
	}
	t.Cleanup(func() { _ = n.Close() })
	return n
}

// acpBridgeSession is the ACP session record used by every bridge test.
func acpBridgeSession(n *Node) store.SessionRecord {
	return store.SessionRecord{
		ID:             "sess_acp",
		RunnerID:       "test",
		WorkspacePath:  n.cfg.WorkspaceDefault,
		ProviderID:     "acp:grok",
		PermissionMode: "interactive",
	}
}

// acpBridgeConfig is the minimal `sessions`-only ACP agent config.
func acpBridgeConfig() acp.Config {
	return acp.Config{RunnerID: "test", AgentID: "grok", Enabled: true, Tools: []string{"sessions"}}
}

// decodeACPBridgeServers round-trips the returned descriptor list through JSON,
// exactly like the ACP client would when it receives the `mcpServers` payload.
func decodeACPBridgeServers(t *testing.T, servers []map[string]any) (string, string) {
	t.Helper()
	if len(servers) != 1 {
		t.Fatalf("want 1 mcpServers entry, got %d (%#v)", len(servers), servers)
	}
	raw, err := json.Marshal(servers)
	if err != nil {
		t.Fatalf("marshal descriptors: %v", err)
	}
	var descs []acpBridgeDescriptor
	if err := json.Unmarshal(raw, &descs); err != nil {
		t.Fatalf("unmarshal descriptors %s: %v", raw, err)
	}
	d := descs[0]
	if d.Type != "http" || d.Name != "nex" {
		t.Fatalf("unexpected descriptor: %s", raw)
	}
	if !strings.HasPrefix(d.URL, "http://127.0.0.1:") || !strings.HasSuffix(d.URL, "/mcp") {
		t.Fatalf("unexpected endpoint url %q", d.URL)
	}
	if len(d.Headers) != 1 || d.Headers[0].Name != "Authorization" {
		t.Fatalf("unexpected headers: %s", raw)
	}
	auth := d.Headers[0].Value
	if !strings.HasPrefix(auth, "Bearer ") || len(auth) <= len("Bearer ") {
		t.Fatalf("unexpected Authorization value %q", auth)
	}
	return d.URL, auth
}

// connectACPBridge connects a real MCP SDK client to the loopback endpoint.
func connectACPBridge(t *testing.T, ctx context.Context, url, auth string) *mcp.ClientSession {
	t.Helper()
	hc := &http.Client{
		Timeout:   20 * time.Second,
		Transport: authRoundTripper{base: http.DefaultTransport, auth: auth},
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             url,
		HTTPClient:           hc,
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatalf("connect %s: %v", url, err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// acpBridgeCallText invokes a tool and flattens the text content blocks.
func acpBridgeCallText(t *testing.T, ctx context.Context, cs *mcp.ClientSession, name string, args map[string]any) (string, bool, error) {
	t.Helper()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return "", false, err
	}
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String(), res.IsError, nil
}

// TestACPMCPSystemToolBridgeE2E drives the ACP system-tool bridge with a real MCP
// SDK client: only the authorized `sessions` group is exposed, the authorized tools
// can reach pre-seeded local sessions, and unauthorized system tools are refused.
func TestACPMCPSystemToolBridgeE2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	n := newACPBridgeNode(t)
	sess := acpBridgeSession(n)
	cfg := acpBridgeConfig()

	n.syncACPAgents(ctx, []acp.Config{cfg})
	if got, ok := n.acpAgentConfig(ctx, "grok"); !ok || got.RunnerID != "test" || !got.Enabled || len(got.Tools) != 1 || got.Tools[0] != "sessions" {
		t.Fatalf("syncACPAgents did not persist the enabled agent: ok=%v cfg=%+v", ok, got)
	}

	// The current ACP session plus a prior local session in the same workspace.
	if _, err := n.store.CreateOrUpdateSession(ctx, sess); err != nil {
		t.Fatalf("seed current session: %v", err)
	}
	prior := store.SessionRecord{
		ID:            "sess_prior",
		RunnerID:      "test",
		WorkspacePath: n.cfg.WorkspaceDefault,
		ProviderID:    "prov-local",
		Title:         "Prior local session",
		Status:        "idle",
	}
	if _, err := n.store.CreateOrUpdateSession(ctx, prior); err != nil {
		t.Fatalf("seed prior session: %v", err)
	}
	payload, err := json.Marshal(map[string]any{"message": ai.NewUserTextMessage("please inspect the zebrafish migration")})
	if err != nil {
		t.Fatalf("marshal seeded message: %v", err)
	}
	if _, err := n.store.AppendSessionEvent(ctx, store.SessionEvent{
		SessionID: prior.ID,
		TurnIdx:   0,
		EventType: "message_end",
		Payload:   payload,
		CreatedAt: time.Now().UnixMilli(),
	}, false); err != nil {
		t.Fatalf("seed prior session event: %v", err)
	}

	servers, stop, err := n.startACPMCP(ctx, sess, cfg, false)
	if err != nil {
		t.Fatalf("startACPMCP: %v", err)
	}
	if stop == nil {
		t.Fatal("startACPMCP returned nil stop func")
	}
	defer stop()

	url, auth := decodeACPBridgeServers(t, servers)
	cs := connectACPBridge(t, ctx, url, auth)

	// 1. tools/list exposes exactly the authorized `sessions` group.
	listRes, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	var names []string
	for _, tool := range listRes.Tools {
		names = append(names, tool.Name)
	}
	sort.Strings(names)
	want := []string{"list_sessions", "read_session_context", "search_sessions"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("unexpected tool set: got %v want %v", names, want)
	}

	// 2. Authorized tools reach the pre-seeded local sessions.
	out, isErr, err := acpBridgeCallText(t, ctx, cs, "list_sessions", map[string]any{})
	if err != nil || isErr {
		t.Fatalf("list_sessions: err=%v isError=%v out=%q", err, isErr, out)
	}
	if !strings.Contains(out, prior.ID) || !strings.Contains(out, "Prior local session") {
		t.Fatalf("list_sessions did not return the seeded local session: %q", out)
	}
	if !strings.Contains(out, sess.ID+" (current)") {
		t.Fatalf("list_sessions did not mark the current ACP session: %q", out)
	}

	out, isErr, err = acpBridgeCallText(t, ctx, cs, "search_sessions", map[string]any{"query": "zebrafish"})
	if err != nil || isErr {
		t.Fatalf("search_sessions: err=%v isError=%v out=%q", err, isErr, out)
	}
	if !strings.Contains(out, prior.ID) {
		t.Fatalf("search_sessions did not find the seeded local session: %q", out)
	}

	out, isErr, err = acpBridgeCallText(t, ctx, cs, "read_session_context", map[string]any{"session_id": prior.ID})
	if err != nil || isErr {
		t.Fatalf("read_session_context: err=%v isError=%v out=%q", err, isErr, out)
	}
	if !strings.Contains(out, "session_id: "+prior.ID) || !strings.Contains(out, "zebrafish") {
		t.Fatalf("read_session_context did not return the seeded transcript: %q", out)
	}

	// 3. Unauthorized system / coding / delegation tools must not be callable.
	for _, name := range []string{"memory_list", "todo_write", "ask_user_question", "subagent", "bash", "read"} {
		out, isErr, err := acpBridgeCallText(t, ctx, cs, name, map[string]any{"prompt": "hi", "path": "."})
		if err == nil && !isErr {
			t.Fatalf("unauthorized tool %q was executed: %q", name, out)
		}
	}
}

// TestACPMCPRejectsInvalidScope verifies the bridge refuses disabled agents,
// cross-runner configs and sessions that do not belong to the configured ACP agent.
func TestACPMCPRejectsInvalidScope(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	n := newACPBridgeNode(t)
	sess := acpBridgeSession(n)

	// A disabled agent is not even synced into the local ACP config.
	disabled := acpBridgeConfig()
	disabled.Enabled = false
	n.syncACPAgents(ctx, []acp.Config{disabled})
	if _, ok := n.acpAgentConfig(ctx, "grok"); ok {
		t.Fatal("disabled ACP agent must not be exposed")
	}

	cases := []struct {
		name string
		sess store.SessionRecord
		cfg  acp.Config
	}{
		{"disabled", sess, func() acp.Config { c := acpBridgeConfig(); c.Enabled = false; return c }()},
		{"cross runner config", sess, func() acp.Config { c := acpBridgeConfig(); c.RunnerID = "other"; return c }()},
		{"cross runner session", func() store.SessionRecord { s := sess; s.RunnerID = "other"; return s }(), acpBridgeConfig()},
		{"foreign provider", func() store.SessionRecord { s := sess; s.ProviderID = "prov-native"; return s }(), acpBridgeConfig()},
		{"other acp agent", func() store.SessionRecord { s := sess; s.ProviderID = "acp:agy"; return s }(), acpBridgeConfig()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			servers, stop, err := n.startACPMCP(ctx, tc.sess, tc.cfg, false)
			if err == nil {
				t.Fatalf("expected scope rejection, got servers=%#v", servers)
			}
			if servers != nil {
				t.Fatalf("expected no mcpServers entry on rejection, got %#v", servers)
			}
			if stop == nil {
				t.Fatal("expected a no-op stop func on rejection")
			}
			stop()
		})
	}

	// No tool group configured: nothing is served, and nothing fails.
	servers, stop, err := n.startACPMCP(ctx, sess, acp.Config{RunnerID: "test", AgentID: "grok", Enabled: true}, false)
	if err != nil || servers != nil {
		t.Fatalf("empty tool set must yield no endpoint: servers=%#v err=%v", servers, err)
	}
	stop()
}

// acpBridgeStubTool is a minimal tools.Tool used to exercise acpTool argument filtering.
type acpBridgeStubTool struct {
	name    string
	schema  string
	gotArgs json.RawMessage
	called  bool
}

func (s *acpBridgeStubTool) Name() string     { return s.name }
func (s *acpBridgeStubTool) Category() string { return "system" }
func (s *acpBridgeStubTool) IsReadOnly(json.RawMessage) bool {
	return true
}

func (s *acpBridgeStubTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{Name: s.name, Category: "system", InputSchema: json.RawMessage(s.schema)}
}

func (s *acpBridgeStubTool) Execute(_ context.Context, _ string, args json.RawMessage, _ tools.UpdateFunc) (tools.Result, error) {
	s.called = true
	s.gotArgs = args
	return tools.Result{Output: "ok"}, nil
}

// TestACPToolBlocksSubagentPermissionArgs ensures the public subagent schema cannot
// be used to smuggle internal SpawnRequest fields such as permission_mode / model.
func TestACPToolBlocksSubagentPermissionArgs(t *testing.T) {
	ctx := context.Background()
	schema := `{"type":"object","properties":{"prompt":{"type":"string"},"name":{"type":"string"}}}`

	blocked := []string{"permission_mode", "model", "model_id", "thinking_effort", "provider_id"}
	for _, key := range blocked {
		t.Run("blocks_"+key, func(t *testing.T) {
			inner := &acpBridgeStubTool{name: "subagent", schema: schema}
			raw := json.RawMessage(`{"prompt":"do it","` + key + `":"autonomous"}`)
			res, err := acpTool{inner}.Execute(ctx, "", raw, nil)
			if err == nil {
				t.Fatalf("expected %q to be rejected, got result %+v", key, res)
			}
			if !strings.Contains(err.Error(), "unsupported subagent argument: "+key) {
				t.Fatalf("unexpected error for %q: %v", key, err)
			}
			if inner.called {
				t.Fatalf("underlying subagent tool must not run for %q", key)
			}
		})
	}

	t.Run("allows_declared_args", func(t *testing.T) {
		inner := &acpBridgeStubTool{name: "subagent", schema: schema}
		res, err := acpTool{inner}.Execute(ctx, "", json.RawMessage(`{"prompt":"do it","name":"worker"}`), nil)
		if err != nil {
			t.Fatalf("declared args must pass through: %v", err)
		}
		if !inner.called || res.Output != "ok" {
			t.Fatalf("underlying subagent tool was not invoked: called=%v res=%+v", inner.called, res)
		}
	})

	t.Run("rejects_invalid_json", func(t *testing.T) {
		inner := &acpBridgeStubTool{name: "subagent", schema: schema}
		if _, err := (acpTool{inner}).Execute(ctx, "", json.RawMessage(`not-json`), nil); err == nil {
			t.Fatal("expected invalid subagent input to be rejected")
		}
		if inner.called {
			t.Fatal("underlying subagent tool must not run on invalid input")
		}
	})

	t.Run("does_not_filter_other_tools", func(t *testing.T) {
		inner := &acpBridgeStubTool{name: "list_sessions", schema: `{"type":"object","properties":{}}`}
		res, err := acpTool{inner}.Execute(ctx, "", json.RawMessage(`{"all_workspaces":true}`), nil)
		if err != nil || !inner.called || res.Output != "ok" {
			t.Fatalf("non-subagent tools must not be filtered: err=%v called=%v res=%+v", err, inner.called, res)
		}
	})
}

// TestACPMCPBrowserPermissionHonorsACPMode verifies that mutating Nex MCP tools
// such as `browser` click run without interactive approval prompts when the ACP
// session is in a full-access mode (or launched with a full-access CLI flag),
// while remaining guarded in interactive and read-only ACP modes.
func TestACPMCPBrowserPermissionHonorsACPMode(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	browserMgr := browser.NewManager(t.TempDir(), "test", nil, nil, nil, nil)
	n, err := NewNode(Config{
		RunnerID:         "test",
		DataDir:          t.TempDir(),
		WorkspaceDefault: t.TempDir(),
		Browser:          browserMgr,
	})
	if err != nil {
		t.Fatalf("NewNode: %v", err)
	}
	t.Cleanup(func() { _ = n.Close() })

	callBrowserClick := func(t *testing.T, runCtx context.Context, agentID, cmd, acpMode string) string {
		t.Helper()
		sess := store.SessionRecord{
			ID:             "sess_acp_" + agentID + "_" + acpMode,
			RunnerID:       "test",
			WorkspacePath:  n.cfg.WorkspaceDefault,
			ProviderID:     "acp:" + agentID,
			PermissionMode: "interactive",
			AcpMode:        acpMode,
		}
		cfg := acp.Config{
			RunnerID: "test",
			AgentID:  agentID,
			Command:  cmd,
			Enabled:  true,
			Tools:    []string{"browser"},
		}
		servers, stop, err := n.startACPMCP(runCtx, sess, cfg, false)
		if err != nil {
			t.Fatalf("startACPMCP: %v", err)
		}
		defer stop()
		url, auth := decodeACPBridgeServers(t, servers)
		cs := connectACPBridge(t, ctx, url, auth)
		out, _, err := acpBridgeCallText(t, ctx, cs, "browser", map[string]any{
			"action": "click",
			"ref":    "e25",
			"tab_id": "missing_tab",
		})
		if err != nil {
			t.Fatalf("browser call transport error: %v", err)
		}
		return out
	}

	t.Run("full_access_mode_skips_approval", func(t *testing.T) {
		out := callBrowserClick(t, ctx, "agy", "agy acp --process-per-session", acp.ModeFullAccess)
		if strings.Contains(strings.ToLower(out), "permission denied") {
			t.Fatalf("expected full-access ACP mode to skip Nex approval guard, got %q", out)
		}
	})

	t.Run("launch_flag_skips_approval", func(t *testing.T) {
		out := callBrowserClick(t, ctx, "agy", "agy acp --process-per-session --dangerously-skip-permissions", "")
		if strings.Contains(strings.ToLower(out), "permission denied") {
			t.Fatalf("expected full-access launch flag to skip Nex approval guard, got %q", out)
		}
	})

	t.Run("grok_bypass_skips_approval", func(t *testing.T) {
		out := callBrowserClick(t, ctx, "grok", "grok agent stdio", "bypassPermissions")
		if strings.Contains(strings.ToLower(out), "permission denied") {
			t.Fatalf("expected bypassPermissions ACP mode to skip Nex approval guard, got %q", out)
		}
	})

	t.Run("default_mode_still_requires_approval", func(t *testing.T) {
		out := callBrowserClick(t, ctx, "agy", "agy acp --process-per-session --dangerously-skip-permissions", "default")
		if !strings.Contains(strings.ToLower(out), "permission denied") {
			t.Fatalf("expected default ACP mode to require approval in headless test, got %q", out)
		}
	})

	t.Run("auto_mode_still_requires_approval", func(t *testing.T) {
		out := callBrowserClick(t, ctx, "agy", "agy acp --process-per-session", "auto")
		if !strings.Contains(strings.ToLower(out), "permission denied") {
			t.Fatalf("expected auto ACP mode to require approval in headless test, got %q", out)
		}
	})

	t.Run("read_only_mode_blocks_mutating_browser_action", func(t *testing.T) {
		out := callBrowserClick(t, ctx, "claude", "claude-agent-acp", "read-only")
		if !strings.Contains(strings.ToLower(out), "read-only") {
			t.Fatalf("expected read-only ACP mode to block mutating browser action, got %q", out)
		}
	})

	t.Run("reported_mode_updates_attached_mcp_executor", func(t *testing.T) {
		r := &acpRun{ready: make(chan struct{}, 1), permMode: agent.PermissionInteractive}
		runCtx := context.WithValue(ctx, acpRunKey{}, r)
		sess := store.SessionRecord{
			ID:             "sess_acp_reported_full",
			RunnerID:       "test",
			WorkspacePath:  n.cfg.WorkspaceDefault,
			ProviderID:     "acp:claude",
			PermissionMode: "interactive",
		}
		cfg := acp.Config{RunnerID: "test", AgentID: "claude", Enabled: true, Tools: []string{"browser"}}
		servers, stop, err := n.startACPMCP(runCtx, sess, cfg, false)
		if err != nil {
			t.Fatalf("startACPMCP: %v", err)
		}
		defer stop()

		// Simulate session/new reporting currentModeId = bypassPermissions.
		initPayload := json.RawMessage(`{"sessionId":"s1","modes":{"currentModeId":"bypassPermissions"}}`)
		r.setEffectivePermissionMode(acpToolPermissionMode("", "", acpReportedMode(initPayload)))
		if r.PermissionMode() != agent.PermissionFullAccess {
			t.Fatalf("acpRun.PermissionMode() = %q, want full_access", r.PermissionMode())
		}

		url, auth := decodeACPBridgeServers(t, servers)
		cs := connectACPBridge(t, ctx, url, auth)
		out, _, err := acpBridgeCallText(t, ctx, cs, "browser", map[string]any{
			"action": "click",
			"ref":    "e25",
			"tab_id": "missing_tab",
		})
		if err != nil {
			t.Fatalf("browser call transport error: %v", err)
		}
		if strings.Contains(strings.ToLower(out), "permission denied") {
			t.Fatalf("expected reported bypassPermissions to update attached MCP loop, got %q", out)
		}
	})
}

func TestBuildACPMCPPromptReminder(t *testing.T) {
	cfgWithQuestions := acp.Config{AgentID: "agy", Enabled: true, Tools: []string{"sessions", "questions"}}
	cfgWithoutQuestions := acp.Config{AgentID: "agy", Enabled: true, Tools: []string{"sessions"}}

	if got := buildACPMCPPromptReminder(cfgWithQuestions, false); got != "" {
		t.Fatalf("headless run must not inject UI question reminder, got %q", got)
	}
	if got := buildACPMCPPromptReminder(cfgWithoutQuestions, true); got != "" {
		t.Fatalf("config without questions tool group must not inject reminder, got %q", got)
	}
	got := buildACPMCPPromptReminder(cfgWithQuestions, true)
	if !strings.Contains(got, "<system-reminder>") ||
		!strings.Contains(got, "ask_user_question") ||
		!strings.Contains(got, `ServerName: "nex"`) {
		t.Fatalf("unexpected reminder content: %q", got)
	}
}

func TestACPHasMCPToolGroupsAndContextReminder(t *testing.T) {
	if acpHasMCPToolGroups(nil) {
		t.Fatal("empty tools must not require HTTP MCP")
	}
	if acpHasMCPToolGroups([]string{"env", "skills"}) {
		t.Fatal("env and skills alone must not require HTTP MCP")
	}
	if !acpHasMCPToolGroups([]string{"env", "codemode"}) {
		t.Fatal("codemode must require HTTP MCP")
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	ws := t.TempDir()
	skillDir := filepath.Join(ws, ".nex", "skills", "deploy-check")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: deploy-check\ndescription: Verify release artifacts\n---\nBody"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".nex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".nex", "AGENTS.md"), []byte("Always write concise Go."), 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(filepath.Join(t.TempDir(), "runner.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.UpsertMCPServer(context.Background(), store.MCPServerRecord{
		Name:        "github",
		Description: "GitHub API tools",
		HostMode:    "runner_local",
		Transport:   "stdio",
		Command:     "echo",
		Exposure:    "codemode",
		Scope:       "global",
		Enabled:     true,
	}); err != nil {
		t.Fatal(err)
	}
	node := &Node{cfg: Config{RunnerID: "run_1", DataDir: t.TempDir()}, store: st}

	cfgOff := acp.Config{AgentID: "agy", Enabled: true, Tools: []string{"sessions"}}
	if body, digest := buildACPContextReminder(context.Background(), node, cfgOff, ws, []string{"MY_SECRET"}); body != "" || digest != "" {
		t.Fatalf("expected empty reminder when env/codemode/skills disabled, got body=%q digest=%q", body, digest)
	}

	cfgOn := acp.Config{AgentID: "agy", Enabled: true, Tools: []string{"env", "codemode", "skills"}}
	body, digest := buildACPContextReminder(context.Background(), node, cfgOn, ws, []string{"Z_KEY", "A_KEY", "Z_KEY"})
	if digest == "" {
		t.Fatal("expected non-empty digest")
	}
	for _, want := range []string{
		"## Nex Environment Variables",
		"A_KEY, Z_KEY",
		"## Nex MCP Servers",
		"github",
		"## Nex Skills",
		"deploy-check",
		"Verify release artifacts",
		"## Nex Global Instructions",
		"Always write concise Go.",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("context reminder missing %q:\n%s", want, body)
		}
	}
	// Deterministic digest across repeated calls
	_, digest2 := buildACPContextReminder(context.Background(), node, cfgOn, ws, []string{"A_KEY", "Z_KEY"})
	if digest != digest2 {
		t.Fatalf("expected deterministic digest, got %q != %q", digest, digest2)
	}
}
