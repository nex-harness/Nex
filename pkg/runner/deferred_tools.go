package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/codemode"
	"github.com/nex-harness/nex/pkg/harness/prompts"
	"github.com/nex-harness/nex/pkg/harness/tools"
)

// deferredToolStore tracks deferred built-in tools promoted via tool_search
// (or contextual auto-promotion), keyed by session ID across prompts.
type deferredToolStore struct {
	mu        sync.Mutex
	bySession map[string]map[string]bool
}

func newDeferredToolStore() *deferredToolStore {
	return &deferredToolStore{bySession: make(map[string]map[string]bool)}
}

func (s *deferredToolStore) Add(sessionID, name string) bool {
	if s == nil || sessionID == "" || name == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	set := s.bySession[sessionID]
	if set == nil {
		set = make(map[string]bool)
		s.bySession[sessionID] = set
	}
	if set[name] {
		return false
	}
	set[name] = true
	return true
}

func (s *deferredToolStore) Has(sessionID, name string) bool {
	if s == nil || sessionID == "" || name == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bySession[sessionID][name]
}

func (s *deferredToolStore) Clear(sessionID string) {
	if s == nil || sessionID == "" {
		return
	}
	s.mu.Lock()
	delete(s.bySession, sessionID)
	s.mu.Unlock()
}

type toolMountMode int

const (
	toolMountEager toolMountMode = iota
	toolMountDeferred
	toolMountOmit
)

type deferredCatalogGroup struct {
	names   []string
	summary string
}

// deferredCatalogGroups defines deterministic grouping and ultra-compact one-line
// summaries for deferred built-in tools in the system prompt.
var deferredCatalogGroups = []deferredCatalogGroup{
	{names: []string{"browser"}, summary: "control managed Chromium browser (navigate, snapshot, click, fill, screenshot)"},
	{names: []string{"computer"}, summary: "control local desktop via screenshots, mouse, and keyboard"},
	{names: []string{"codemode"}, summary: "run JS sandbox to batch browser or model calls"},
	{names: []string{"websearch", "webfetch"}, summary: "search the web or fetch public URLs"},
	{names: []string{"exit_plan_mode"}, summary: "submit a completed plan for approval in Plan Mode (auto-loaded upon entering Plan Mode)"},
	{names: []string{"todo_read"}, summary: "re-read current session task list"},
	{names: []string{"memory_read", "memory_save", "memory_list", "memory_delete"}, summary: "read, save, list, or delete long-term memories"},
	{names: []string{"list_sessions", "search_sessions", "read_session_context"}, summary: "list, search, or read past Nex sessions"},
	{names: []string{"generate_image"}, summary: "generate or edit images"},
	{names: []string{"schedule_task"}, summary: "create or manage scheduled cron jobs"},
	{names: []string{"team_task_board", "team_mailbox", "publish_artifact"}, summary: "cross-runner teamwork board, mailbox, and workspace artifact uploads"},
}

var deferredToolKeywords = map[string]string{
	"browser":              "web page chrome chromium tab snapshot click fill screenshot ui localhost dom",
	"computer":             "desktop screen gui mouse keyboard click hotkey display screenshot",
	"codemode":             "sandbox javascript script batch mcp browser models",
	"websearch":            "internet web search docs documentation google tavily",
	"webfetch":             "http https url fetch webpage download html",
	"exit_plan_mode":       "plan mode submit finish approve exit",
	"todo_read":            "todo task list progress plan",
	"memory_read":          "memory memories recall remember preference fact",
	"memory_save":          "memory memories remember save store preference convention",
	"memory_list":          "memory memories list index",
	"memory_delete":        "memory memories remove forget delete",
	"list_sessions":        "session sessions history conversation past",
	"search_sessions":      "session sessions history search find conversation",
	"read_session_context": "session sessions history read transcript reference",
	"generate_image":       "image picture draw render edit illustration png",
	"schedule_task":        "cron schedule recurring timer automation periodic",
	"team_task_board":      "team teamwork board task claim coordinate",
	"team_mailbox":         "team teamwork mail message peer inbox",
	"publish_artifact":     "artifact upload build binary screenshot report preview",
}

// classifySessionTool decides whether tool t should be mounted eagerly, deferred
// behind tool_search, or physically omitted for the active session role.
func classifySessionTool(t tools.Tool, isSubagent bool, role string, hasCodemodeMCP bool) toolMountMode {
	if t == nil {
		return toolMountOmit
	}
	name := t.Name()
	cat := t.Category()

	// Server-executed plugin tools: eager for plugin-owned sessions or explicitly
	// allowlisted AgentProfiles; deferred via tool_search for normal main sessions;
	// mutating server tools are omitted for read-only subagents.
	if cat == "plugin_server" {
		if isSubagent && isReadOnlySubagentRole(role) && !t.IsReadOnly(nil) {
			return toolMountOmit
		}
		if meta, ok := t.(serverToolMeta); ok && meta.ShouldMountEager() {
			return toolMountEager
		}
		if isSubagent && !t.IsReadOnly(nil) {
			return toolMountOmit
		}
		return toolMountDeferred
	}

	// Plugin-registered custom tools and direct MCP tools stay eager (filtered to
	// read-only for explore/reviewer/researcher subagents).
	if cat == "plugin" || strings.HasPrefix(name, "mcp__") {
		if isSubagent && isReadOnlySubagentRole(role) && !t.IsReadOnly(nil) {
			return toolMountOmit
		}
		return toolMountEager
	}

	if !isSubagent {
		switch name {
		case "read", "write", "edit", "bash", "grep", "glob",
			"task_output", "task_stop", "todo_write", "ask_user_question",
			"enter_plan_mode", "subagent", "send_message", "list_runners":
			return toolMountEager
		case "codemode":
			if hasCodemodeMCP {
				return toolMountEager
			}
			return toolMountDeferred
		case "browser", "computer", "websearch", "webfetch",
			"exit_plan_mode", "todo_read",
			"memory_read", "memory_save", "memory_list", "memory_delete",
			"list_sessions", "search_sessions", "read_session_context",
			"generate_image", "schedule_task",
			"team_task_board", "team_mailbox", "publish_artifact":
			return toolMountDeferred
		default:
			return toolMountEager
		}
	}

	// Subagent role-based tool scoping: strip irrelevant tools completely so fast
	// subagents (especially read-only explore) do not pay thousands of schema tokens.
	switch strings.ToLower(strings.TrimSpace(role)) {
	case prompts.SubagentExplore, "reviewer", "researcher":
		switch name {
		case "read", "grep", "glob", "bash", "task_output", "task_stop":
			return toolMountEager
		case "codemode":
			if hasCodemodeMCP {
				return toolMountEager
			}
			return toolMountOmit
		case "webfetch", "websearch", "read_session_context", "list_sessions", "search_sessions",
			"memory_read", "team_task_board", "team_mailbox":
			return toolMountDeferred
		default:
			return toolMountOmit
		}

	case prompts.SubagentBrowser:
		switch name {
		case "browser", "read", "write", "bash", "webfetch", "codemode", "task_output", "task_stop":
			return toolMountEager
		case "publish_artifact", "team_task_board", "team_mailbox", "websearch", "read_session_context", "memory_read":
			return toolMountDeferred
		default:
			return toolMountOmit
		}

	case prompts.SubagentComputer:
		switch name {
		case "computer", "read", "bash", "task_output", "task_stop":
			return toolMountEager
		case "publish_artifact", "team_task_board", "team_mailbox", "memory_read":
			return toolMountDeferred
		default:
			return toolMountOmit
		}

	default: // worker and custom subagents
		switch name {
		case "read", "write", "edit", "bash", "grep", "glob", "task_output", "task_stop":
			return toolMountEager
		case "codemode":
			if hasCodemodeMCP {
				return toolMountEager
			}
			return toolMountDeferred
		case "browser", "computer", "webfetch", "websearch",
			"publish_artifact", "team_task_board", "team_mailbox",
			"read_session_context", "list_sessions", "search_sessions",
			"memory_read", "generate_image":
			return toolMountDeferred
		default:
			return toolMountOmit
		}
	}
}

func isReadOnlySubagentRole(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case prompts.SubagentExplore, "reviewer", "researcher":
		return true
	default:
		return false
	}
}

// unifiedToolSearch implements on-demand schema loading for both deferred
// built-in tools and deferred-exposure MCP servers via a single `tool_search`
// tool, avoiding duplicate search tools while keeping the initial tool list lean.
type unifiedToolSearch struct {
	sessionID string
	builtins  map[string]tools.Tool
	order     []string
	retrieved *deferredToolStore
	mcpSearch *codemode.ToolSearchTool
}

var (
	_ tools.Tool                 = (*unifiedToolSearch)(nil)
	_ agent.ToolProvider         = (*unifiedToolSearch)(nil)
	_ agent.DeferredToolResolver = (*unifiedToolSearch)(nil)
)

func newUnifiedToolSearch(sessionID string, deferred []tools.Tool, retrieved *deferredToolStore, mcpSearch *codemode.ToolSearchTool) *unifiedToolSearch {
	byName := make(map[string]tools.Tool, len(deferred))
	order := make([]string, 0, len(deferred))
	for _, tl := range deferred {
		if tl == nil || tl.Name() == "" {
			continue
		}
		if _, exists := byName[tl.Name()]; exists {
			continue
		}
		byName[tl.Name()] = tl
		order = append(order, tl.Name())
	}
	sort.Strings(order)
	return &unifiedToolSearch{
		sessionID: sessionID,
		builtins:  byName,
		order:     order,
		retrieved: retrieved,
		mcpSearch: mcpSearch,
	}
}

func (u *unifiedToolSearch) Name() string { return "tool_search" }

func (u *unifiedToolSearch) Category() string {
	if len(u.builtins) == 0 && u.mcpSearch != nil {
		return "mcp"
	}
	return "system"
}

func (u *unifiedToolSearch) IsReadOnly(_ json.RawMessage) bool { return true }

func (u *unifiedToolSearch) Definition() ai.ToolDefinition {
	desc := "Load full schemas for additional built-in or MCP tools on demand and make them directly callable for the rest of this session.\n\n- Pass short queries (exact tool names or keywords like `browser`, `memory`, `schedule`, `plan`, `session`, `team`).\n- Already-loaded tools stay available; no need to search again."
	return ai.ToolDefinition{
		Name:        u.Name(),
		Category:    u.Category(),
		Description: desc,
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"queries": {"type": "array", "items": {"type": "string"}, "minItems": 1, "description": "Tool names or capability keywords"},
				"limit": {"type": "integer", "minimum": 1, "maximum": 32, "default": 8}
			},
			"required": ["queries"]
		}`),
	}
}

// Promote marks named deferred built-in tools as already active for this session
// (used for contextual auto-promotion like `#sess_...` -> `read_session_context`).
func (u *unifiedToolSearch) Promote(names ...string) {
	if u == nil {
		return
	}
	for _, name := range names {
		if _, ok := u.builtins[name]; ok {
			u.retrieved.Add(u.sessionID, name)
		}
	}
}

// HasDeferred reports whether name exists in this session's deferred built-in pool.
func (u *unifiedToolSearch) HasDeferred(name string) bool {
	if u == nil {
		return false
	}
	_, ok := u.builtins[name]
	return ok
}

// ResolveDeferredTool resolves a session-authorized deferred built-in tool by
// exact name and promotes it so subsequent turns carry its full schema.
func (u *unifiedToolSearch) ResolveDeferredTool(name string) (tools.Tool, bool) {
	if u == nil {
		return nil, false
	}
	tl, ok := u.builtins[name]
	if !ok {
		return nil, false
	}
	u.retrieved.Add(u.sessionID, name)
	return tl, true
}

// DynamicTools returns all promoted deferred built-in tools plus any promoted
// deferred MCP tools.
func (u *unifiedToolSearch) DynamicTools() []tools.Tool {
	if u == nil {
		return nil
	}
	var out []tools.Tool
	for _, name := range u.order {
		if u.retrieved.Has(u.sessionID, name) {
			out = append(out, u.builtins[name])
		}
	}
	if u.mcpSearch != nil {
		out = append(out, u.mcpSearch.DynamicTools()...)
	}
	return out
}

// CatalogPrompt renders a deterministic, session-stable compact index of all
// deferred built-in tools available in this session.
func (u *unifiedToolSearch) CatalogPrompt() string {
	if u == nil || len(u.builtins) == 0 {
		return ""
	}
	listed := make(map[string]bool, len(u.builtins))
	var lines []string
	for _, grp := range deferredCatalogGroups {
		var present []string
		for _, name := range grp.names {
			if _, ok := u.builtins[name]; ok {
				present = append(present, "`"+name+"`")
				listed[name] = true
			}
		}
		if len(present) > 0 {
			lines = append(lines, fmt.Sprintf("- %s: %s", strings.Join(present, ", "), grp.summary))
		}
	}
	for _, name := range u.order {
		if listed[name] {
			continue
		}
		desc := strings.TrimSpace(u.builtins[name].Definition().Description)
		if nl := strings.IndexByte(desc, '\n'); nl >= 0 {
			desc = strings.TrimSpace(desc[:nl])
		}
		if len(desc) > 100 {
			desc = desc[:97] + "..."
		}
		lines = append(lines, fmt.Sprintf("- `%s`: %s", name, desc))
	}
	if len(lines) == 0 {
		return ""
	}
	return "# Additional tools (load on demand via `tool_search`)\nCall `tool_search(queries=[...])` before using any tool below:\n" + strings.Join(lines, "\n")
}

func (u *unifiedToolSearch) Execute(ctx context.Context, workDir string, rawArgs json.RawMessage, onUpdate tools.UpdateFunc) (tools.Result, error) {
	var args struct {
		Queries []string `json:"queries"`
		Limit   int      `json:"limit"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil || len(args.Queries) == 0 {
		return tools.Result{Output: "tool_search requires a non-empty \"queries\" array", IsError: true}, nil
	}
	limit := args.Limit
	if limit <= 0 {
		limit = 8
	}
	if limit > 32 {
		limit = 32
	}

	matched := u.matchBuiltins(args.Queries, limit)
	var sb strings.Builder
	if len(matched) > 0 {
		fmt.Fprintf(&sb, "Found %d built-in tool(s). They are now available as first-class tools for the rest of this session — call them directly by name:\n\n", len(matched))
		for _, tl := range matched {
			u.retrieved.Add(u.sessionID, tl.Name())
			def := tl.Definition()
			schema := strings.TrimSpace(string(def.InputSchema))
			if len(schema) > 0 {
				var compact any
				if json.Unmarshal(def.InputSchema, &compact) == nil {
					if b, err := json.Marshal(compact); err == nil {
						schema = string(b)
					}
				}
			}
			fmt.Fprintf(&sb, "## %s\n%s\n\nInput schema: %s\n\n", def.Name, strings.TrimSpace(def.Description), schema)
		}
	}

	remaining := limit - len(matched)
	if u.mcpSearch != nil && remaining > 0 {
		subArgs, _ := json.Marshal(map[string]any{
			"queries": args.Queries,
			"limit":   remaining,
		})
		mcpRes, err := u.mcpSearch.Execute(ctx, workDir, subArgs, onUpdate)
		if err == nil && !mcpRes.IsError && !strings.HasPrefix(strings.TrimSpace(mcpRes.Output), "No MCP tools matched") {
			if sb.Len() > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString(strings.TrimSpace(mcpRes.Output))
		}
	}

	if sb.Len() == 0 {
		return tools.Result{Output: "No tools matched. Try exact tool names or broader keywords."}, nil
	}
	return tools.Result{Output: strings.TrimRight(sb.String(), "\n")}, nil
}

func (u *unifiedToolSearch) matchBuiltins(queries []string, limit int) []tools.Tool {
	seen := make(map[string]bool)
	var out []tools.Tool

	// Pass 1: exact tool name matches first so queries like ["browser"] hit immediately.
	for _, q := range queries {
		norm := strings.ToLower(strings.TrimSpace(q))
		if norm == "" {
			continue
		}
		if tl, ok := u.builtins[norm]; ok && !seen[norm] {
			seen[norm] = true
			out = append(out, tl)
			if len(out) >= limit {
				return out
			}
		}
	}

	// Pass 2: keyword/substring matching across name, keywords, and description.
	for _, q := range queries {
		terms := strings.Fields(strings.ToLower(strings.TrimSpace(q)))
		if len(terms) == 0 {
			continue
		}
		for _, name := range u.order {
			if seen[name] {
				continue
			}
			tl := u.builtins[name]
			extraKW := deferredToolKeywords[name]
			if meta, ok := tl.(serverToolMeta); ok {
				extraKW = extraKW + " " + meta.PluginID() + " " + meta.Keywords()
			}
			hay := strings.ToLower(name + " " + extraKW + " " + tl.Definition().Description)
			ok := true
			for _, term := range terms {
				if !strings.Contains(hay, term) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
			seen[name] = true
			out = append(out, tl)
			if len(out) >= limit {
				return out
			}
		}
	}
	return out
}

// partitionSessionTools filters candidates by subagent role and splits them into
// eager tools + an optional unified tool_search provider covering deferred
// built-ins and any deferred MCP ToolSearchTool from PrepareSession.
func partitionSessionTools(
	sessionID string,
	candidates []tools.Tool,
	isSubagent bool,
	subagentRole string,
	hasCodemodeMCP bool,
	retrieved *deferredToolStore,
) (eager []tools.Tool, search *unifiedToolSearch) {
	var deferred []tools.Tool
	var mcpSearch *codemode.ToolSearchTool

	for _, tl := range candidates {
		if tl == nil {
			continue
		}
		if ts, ok := tl.(*codemode.ToolSearchTool); ok {
			mcpSearch = ts
			continue
		}
		switch classifySessionTool(tl, isSubagent, subagentRole, hasCodemodeMCP) {
		case toolMountEager:
			eager = append(eager, tl)
		case toolMountDeferred:
			deferred = append(deferred, tl)
		case toolMountOmit:
			// physically stripped for this role
		}
	}

	if len(deferred) > 0 || mcpSearch != nil {
		search = newUnifiedToolSearch(sessionID, deferred, retrieved, mcpSearch)
		eager = append(eager, search)
	}
	return eager, search
}
