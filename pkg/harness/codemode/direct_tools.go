package codemode

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/store"
)

// Direct exposure mounts every catalog tool of an MCP server as a native top-level
// tool, so small models can use them without writing codemode JavaScript.

// directToolNameMaxLen matches the strictest provider tool-name limit (OpenAI: ^[a-zA-Z0-9_-]{1,64}).
const directToolNameMaxLen = 64

var directNameSanitizer = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// SanitizeDirectToolName maps "<namespace>.<tool>" to a provider-safe top-level
// tool name: "vision.analyze_image" -> "vision__analyze_image".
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
	full := ns + "__" + name
	if len(full) > directToolNameMaxLen {
		full = full[:directToolNameMaxLen]
	}
	return full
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

// DirectToolGuard runs before every direct tool invocation: workspace visibility
// and plugin hooks. Interactive approval is NOT handled here — the agent loop
// already prompts for non-read-only top-level tools.
type DirectToolGuard func(ctx context.Context, fullName string, args json.RawMessage) error

// DirectMCPTool adapts one MCP catalog ToolEntry into a native top-level tools.Tool.
type DirectMCPTool struct {
	pool      *Pool
	entry     ToolEntry
	toolName  string
	workspace string
	guard     DirectToolGuard
}

// NewDirectTools builds the top-level tool adapters for all direct-exposure MCP
// tools visible in workspacePath. Duplicated sanitized names are skipped.
func NewDirectTools(pool *Pool, workspacePath string, guard DirectToolGuard) []tools.Tool {
	entries := pool.DirectToolEntries(workspacePath)
	seen := make(map[string]bool, len(entries))
	var out []tools.Tool
	for _, e := range entries {
		name := SanitizeDirectToolName(e.Namespace, e.Name)
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, &DirectMCPTool{
			pool:      pool,
			entry:     e,
			toolName:  name,
			workspace: workspacePath,
			guard:     guard,
		})
	}
	return out
}

func (t *DirectMCPTool) Name() string     { return t.toolName }
func (t *DirectMCPTool) Category() string { return "mcp" }

func (t *DirectMCPTool) IsReadOnly(_ json.RawMessage) bool { return t.entry.ReadOnly }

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
