package codemode

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/store"
)

// Direct exposure follows the Anthropic Tool Search pattern: no MCP tool
// schemas are mounted upfront. The model sees a single `tool_search` tool,
// searches on demand, and matched tools are dynamically exposed as first-class
// tools for the rest of the session (named mcp__<namespace>__<tool>, matching
// the Claude Code / Codex / DSH convention).

// directToolNameMaxLen matches the strictest provider tool-name limit (OpenAI: ^[a-zA-Z0-9_-]{1,64}).
const directToolNameMaxLen = 64

var directNameSanitizer = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// SanitizeDirectToolName maps "<namespace>.<tool>" to a provider-safe top-level
// tool name: "vision.analyze_image" -> "mcp__vision__analyze_image".
func SanitizeDirectToolName(namespace, toolName string) string {
	sanitize := func(s string) string {
		s = directNameSanitizer.ReplaceAllString(strings.TrimSpace(s), "_")
		return strings.Trim(s, "_")
	}
	ns, name := sanitize(namespace), sanitize(toolName)
	if ns == "" {
		ns = "mcp"
	}
	if name == "" {
		name = "tool"
	}
	full := "mcp__" + ns + "__" + name
	if len(full) > directToolNameMaxLen {
		// Keep the truncated name unique by appending a short hash of the original
		// name; otherwise two long tool names sharing a 64-char prefix would collide
		// and silently shadow each other in the tool registry.
		suffix := "_" + shortToolNameHash(full)
		keep := directToolNameMaxLen - len(suffix)
		if keep < 0 {
			keep = 0
		}
		full = strings.TrimRight(full[:keep], "_") + suffix
		if len(full) > directToolNameMaxLen {
			full = full[:directToolNameMaxLen]
		}
	}
	return full
}

// shortToolNameHash returns a stable 8-hex-char FNV-1a hash of a full tool name.
func shortToolNameHash(s string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(s))
	return fmt.Sprintf("%08x", h.Sum32())
}

// DirectToolEntries returns the catalog entries of every MCP server that is
// enabled, visible in workspacePath, and configured with exposure "direct".
func (p *Pool) DirectToolEntries(workspacePath string) []ToolEntry {
	p = p.scoped(workspacePath)
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []ToolEntry
	for _, t := range p.catalog {
		srv, ok := p.servers[t.Namespace]
		if !ok {
			continue
		}
		if store.NormalizeMCPExposure(srv.Exposure) != "direct" {
			continue
		}
		if !p.isNamespaceVisibleLocked(t.Namespace, workspacePath) {
			continue
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FullName < out[j].FullName })
	return out
}

// HasDirectExposureServers reports whether any enabled, workspace-visible MCP
// server is configured with direct exposure. Unlike DirectToolEntries it also
// considers configured local servers whose catalog has not been hydrated yet, so
// the runner still mounts `tool_search` for them.
func (p *Pool) HasDirectExposureServers(workspacePath string) bool {
	if len(p.DirectToolEntries(workspacePath)) > 0 {
		return true
	}
	sp := p.scoped(workspacePath)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	for name, rec := range sp.servers {
		if !rec.Enabled {
			continue
		}
		if store.NormalizeMCPExposure(rec.Exposure) != "direct" {
			continue
		}
		if !sp.isNamespaceVisibleLocked(name, workspacePath) {
			continue
		}
		return true
	}
	return false
}

// hydrateDirectLocal lazily hydrates uncached runner-local MCP servers that are
// configured with direct exposure, so tool_search can discover their tools.
func (p *Pool) hydrateDirectLocal(ctx context.Context, workspacePath string) {
	p = p.scoped(workspacePath)
	p.mu.Lock()
	var names []string
	for name, rec := range p.servers {
		if !rec.Enabled || (rec.HostMode != "" && rec.HostMode != "runner_local") {
			continue
		}
		if store.NormalizeMCPExposure(rec.Exposure) != "direct" {
			continue
		}
		if _, inProc := p.customLocal[name]; inProc {
			continue
		}
		names = append(names, name)
	}
	p.mu.Unlock()
	if len(names) == 0 {
		return
	}
	sort.Strings(names)
	for _, name := range names {
		if workspacePath != "" && !p.IsNamespaceVisibleInWorkspace(name, workspacePath) {
			continue
		}
		_ = p.EnsureNamespaceHydrated(ctx, name)
	}
}

// DirectToolGuard runs before every direct tool invocation: workspace visibility
// and plugin hooks. Interactive approval is NOT handled here — the agent loop
// already prompts for non-read-only tools.
type DirectToolGuard func(ctx context.Context, fullName string, args json.RawMessage) error

// DirectMCPTool adapts one MCP catalog ToolEntry into a native top-level tools.Tool.
type DirectMCPTool struct {
	pool      *Pool
	entry     ToolEntry
	toolName  string
	workspace string
	guard     DirectToolGuard
}

// NewDirectMCPTool builds the top-level adapter for one direct-exposure catalog entry.
func NewDirectMCPTool(pool *Pool, entry ToolEntry, workspacePath string, guard DirectToolGuard) *DirectMCPTool {
	return &DirectMCPTool{
		pool:      pool,
		entry:     entry,
		toolName:  SanitizeDirectToolName(entry.Namespace, entry.Name),
		workspace: workspacePath,
		guard:     guard,
	}
}

func (t *DirectMCPTool) Name() string     { return t.toolName }
func (t *DirectMCPTool) Category() string { return "mcp" }

// HookToolName returns the catalog full name ("<namespace>.<tool>") used when
// matching plugin OnToolCall policies, keeping hook keys stable across the
// codemode and direct-exposure paths.
func (t *DirectMCPTool) HookToolName() string { return t.entry.FullName }

func (t *DirectMCPTool) IsReadOnly(_ json.RawMessage) bool {
	// Prefer the freshest catalog entry so an annotation change (e.g. a write
	// tool reclassified as read-only or vice versa) is honored without respawning.
	if e, ok := t.pool.LookupEntry(t.entry.Namespace, t.entry.Name); ok {
		return e.ReadOnly
	}
	return t.entry.ReadOnly
}

func (t *DirectMCPTool) Definition() ai.ToolDefinition {
	desc := strings.TrimSpace(t.entry.Description)
	if desc == "" {
		desc = "MCP tool " + t.entry.FullName
	}
	schema := t.entry.InputSchema
	if len(schema) == 0 {
		schema = json.RawMessage(`{"type":"object","properties":{}}`)
	}
	return ai.ToolDefinition{
		Name:        t.toolName,
		Category:    "mcp",
		Description: fmt.Sprintf("[MCP %s] %s", t.entry.Namespace, desc),
		InputSchema: schema,
	}
}

func (t *DirectMCPTool) Execute(ctx context.Context, _ string, rawArgs json.RawMessage, _ tools.UpdateFunc) (tools.Result, error) {
	if t.guard != nil {
		if err := t.guard(ctx, t.entry.FullName, rawArgs); err != nil {
			return tools.Result{Output: err.Error(), IsError: true}, nil
		}
	}
	res, err := t.pool.Call(ctx, t.entry.Namespace, t.entry.Name, rawArgs)
	if err != nil {
		return tools.Result{Output: fmt.Sprintf("MCP %s failed: %v", t.entry.FullName, err), IsError: true}, nil
	}
	output, ok := res.(string)
	if !ok {
		b, mErr := json.MarshalIndent(res, "", "  ")
		if mErr != nil {
			return tools.Result{Output: fmt.Sprintf("%v", res)}, nil
		}
		output = string(b)
	}
	return tools.Result{Output: output}, nil
}

// RetrievedTools tracks MCP tools retrieved via tool_search, keyed by session.
// It outlives a single prompt run, so retrieved tools stay available for the
// rest of the conversation (Anthropic Tool Search semantics).
type RetrievedTools struct {
	mu        sync.Mutex
	bySession map[string]map[string]bool
}

// NewRetrievedTools builds the shared, runner-lifetime retrieval store.
func NewRetrievedTools() *RetrievedTools {
	return &RetrievedTools{bySession: make(map[string]map[string]bool)}
}

// Add records a retrieved catalog tool (full name "<namespace>.<tool>"). It
// reports whether the entry is new.
func (r *RetrievedTools) Add(sessionID, fullName string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	set := r.bySession[sessionID]
	if set == nil {
		set = make(map[string]bool)
		r.bySession[sessionID] = set
	}
	if set[fullName] {
		return false
	}
	set[fullName] = true
	return true
}

// Has reports whether a catalog tool was already retrieved for the session.
func (r *RetrievedTools) Has(sessionID, fullName string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.bySession[sessionID][fullName]
}

// ToolSearchTool implements the Anthropic-style Tool Search tool for
// direct-exposure MCP servers. It is itself a tools.Tool and an agent.ToolProvider:
// retrieved tools are exposed to the loop dynamically, as first-class tools.
type ToolSearchTool struct {
	pool      *Pool
	workspace string
	sessionID string
	guard     DirectToolGuard
	retrieved *RetrievedTools

	mu    sync.Mutex
	cache map[string]tools.Tool // sanitized name -> adapter, rebuilt per pool binding
}

// NewToolSearchTool builds the tool_search tool for one session prompt run.
// retrieved must be shared across the session's runs for cross-prompt persistence.
func NewToolSearchTool(pool *Pool, workspacePath, sessionID string, guard DirectToolGuard, retrieved *RetrievedTools) *ToolSearchTool {
	return &ToolSearchTool{
		pool:      pool,
		workspace: workspacePath,
		sessionID: sessionID,
		guard:     guard,
		retrieved: retrieved,
		cache:     make(map[string]tools.Tool),
	}
}

func (t *ToolSearchTool) Name() string     { return "tool_search" }
func (t *ToolSearchTool) Category() string { return "mcp" }

func (t *ToolSearchTool) IsReadOnly(_ json.RawMessage) bool { return true }

func (t *ToolSearchTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{
		Name:     "tool_search",
		Category: "mcp",
		Description: "Search the MCP tool catalog and make matched tools available as first-class tools for the rest of this session.\n\n" +
			"- Pass one or more short queries (tool names, capabilities, keywords).\n" +
			"- Matched tools are returned with their full definitions and become directly callable (named mcp__<server>__<tool>).\n" +
			"- Already-retrieved tools stay available; no need to search for them again.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"queries": {"type": "array", "items": {"type": "string"}, "minItems": 1, "description": "One or more search queries"},
				"limit": {"type": "integer", "minimum": 1, "maximum": 32, "default": 8, "description": "Maximum number of tools to return"}
			},
			"required": ["queries"]
		}`),
	}
}

// DynamicTools exposes previously retrieved tools to the agent loop. It
// implements agent.ToolProvider; the loop merges these into every request.
func (t *ToolSearchTool) DynamicTools() []tools.Tool {
	entries := t.pool.DirectToolEntries(t.workspace)
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []tools.Tool
	for _, e := range entries {
		if !t.retrieved.Has(t.sessionID, e.FullName) {
			continue
		}
		adapter := NewDirectMCPTool(t.pool, e, t.workspace, t.guard)
		t.cache[adapter.Name()] = adapter
		out = append(out, adapter)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out
}

type toolSearchArgs struct {
	Queries []string `json:"queries"`
	Limit   int      `json:"limit"`
}

func (t *ToolSearchTool) Execute(ctx context.Context, _ string, rawArgs json.RawMessage, _ tools.UpdateFunc) (tools.Result, error) {
	var args toolSearchArgs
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

	// Discovery: hydrate workspace-local direct MCP servers that have no catalog yet
	// so their tools are searchable on the first tool_search call.
	t.pool.hydrateDirectLocal(ctx, t.workspace)
	entries := t.pool.DirectToolEntries(t.workspace)
	matched := searchDirectEntries(entries, args.Queries, limit)

	var sb strings.Builder
	if len(matched) == 0 {
		sb.WriteString("No MCP tools matched. Try different or broader queries.")
		return tools.Result{Output: sb.String()}, nil
	}

	fmt.Fprintf(&sb, "Found %d tool(s). They are now available as first-class tools for the rest of this session — call them directly by name:\n\n", len(matched))
	for _, e := range matched {
		t.retrieved.Add(t.sessionID, e.FullName)
		adapter := NewDirectMCPTool(t.pool, e, t.workspace, t.guard)
		t.mu.Lock()
		t.cache[adapter.Name()] = adapter
		t.mu.Unlock()
		def := adapter.Definition()
		schema := strings.TrimSpace(string(def.InputSchema))
		fmt.Fprintf(&sb, "## %s\n%s\n\nInput schema: %s\n\n", def.Name, strings.TrimSpace(def.Description), schema)
	}
	return tools.Result{Output: strings.TrimRight(sb.String(), "\n")}, nil
}

// searchDirectEntries returns catalog entries whose full name or description
// contains all terms of at least one query (substring match, case-insensitive),
// capped at limit.
func searchDirectEntries(entries []ToolEntry, queries []string, limit int) []ToolEntry {
	type scored struct {
		entry ToolEntry
		order int
	}
	seen := make(map[string]bool)
	var out []ToolEntry
	for _, q := range queries {
		terms := strings.Fields(strings.ToLower(strings.TrimSpace(q)))
		if len(terms) == 0 {
			continue
		}
		for _, e := range entries {
			if seen[e.FullName] {
				continue
			}
			hay := strings.ToLower(e.FullName + " " + e.Description)
			matched := true
			for _, term := range terms {
				if !strings.Contains(hay, term) {
					matched = false
					break
				}
			}
			if !matched {
				continue
			}
			seen[e.FullName] = true
			out = append(out, e)
			if len(out) >= limit {
				return out
			}
		}
	}
	return out
}
