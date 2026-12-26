package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

// serverToolMeta is implemented by Runner-side proxy tools for Server-executed plugin tools.
type serverToolMeta interface {
	PluginID() string
	Keywords() string
	ShouldMountEager() bool
}

type serverPluginTool struct {
	node          *Node
	spec          protocol.PluginServerToolSync
	sessionID     string
	externalKey   string
	workspacePath string
	eager         bool
}

var (
	_ tools.Tool     = (*serverPluginTool)(nil)
	_ serverToolMeta = (*serverPluginTool)(nil)
)

func (t *serverPluginTool) Name() string     { return t.spec.CanonicalName }
func (t *serverPluginTool) Category() string { return "plugin_server" }
func (t *serverPluginTool) IsReadOnly(_ json.RawMessage) bool {
	return t.spec.ReadOnly
}
func (t *serverPluginTool) PluginID() string       { return t.spec.PluginID }
func (t *serverPluginTool) Keywords() string       { return t.spec.Keywords }
func (t *serverPluginTool) ShouldMountEager() bool { return t.eager }

func (t *serverPluginTool) Definition() ai.ToolDefinition {
	schema := t.spec.InputSchema
	if len(schema) == 0 {
		schema = json.RawMessage(`{"type":"object","properties":{}}`)
	}
	return ai.ToolDefinition{
		Name:        t.spec.CanonicalName,
		Category:    t.Category(),
		Description: t.spec.Description,
		InputSchema: schema,
	}
}

func (t *serverPluginTool) Execute(ctx context.Context, workDir string, rawArgs json.RawMessage, _ tools.UpdateFunc) (tools.Result, error) {
	if t.node == nil || !t.node.IsOnline() {
		return tools.Result{
			Output:  fmt.Sprintf("server plugin tool %q is unavailable because runner is offline", t.spec.CanonicalName),
			IsError: true,
		}, nil
	}
	timeout := time.Duration(t.spec.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if timeout > 120*time.Second {
		timeout = 120 * time.Second
	}
	ws := strings.TrimSpace(workDir)
	if ws == "" {
		ws = t.workspacePath
	}
	if len(rawArgs) == 0 {
		rawArgs = json.RawMessage(`{}`)
	}

	env, err := protocol.NewEnvelope(protocol.TypePluginToolExec, protocol.PluginToolExecPayload{
		PluginID:      t.spec.PluginID,
		ToolName:      t.spec.ToolName,
		CanonicalName: t.spec.CanonicalName,
		SessionID:     t.sessionID,
		ExternalKey:   t.externalKey,
		RunnerID:      t.node.cfg.RunnerID,
		WorkspacePath: ws,
		Arguments:     rawArgs,
		TimeoutMS:     int(timeout.Milliseconds()),
	})
	if err != nil {
		return tools.Result{Output: err.Error(), IsError: true}, nil
	}
	env.SessionID = t.sessionID
	env.RunnerID = t.node.cfg.RunnerID

	// Add small transport buffer over server-side tool execution timeout.
	replyEnv, err := t.node.CallServerRPC(ctx, env, timeout+5*time.Second)
	if err != nil {
		return tools.Result{
			Output:  fmt.Sprintf("server plugin tool %q failed: %v", t.spec.CanonicalName, err),
			IsError: true,
		}, nil
	}
	if replyEnv.Type == protocol.TypeError {
		return tools.Result{Output: string(replyEnv.Payload), IsError: true}, nil
	}
	var res protocol.PluginToolResultPayload
	if err := json.Unmarshal(replyEnv.Payload, &res); err != nil {
		return tools.Result{Output: "invalid server plugin tool reply: " + err.Error(), IsError: true}, nil
	}
	return tools.Result{Output: res.Output, IsError: res.IsError}, nil
}

func (n *Node) resolveSessionAgentProfile(ctx context.Context, slug string) *store.AgentProfile {
	trimmed := strings.TrimSpace(slug)
	if trimmed == "" || strings.EqualFold(trimmed, "main") || n.store == nil {
		return nil
	}
	profiles, err := n.store.ListAgentProfiles(ctx)
	if err != nil {
		return nil
	}
	for i := range profiles {
		if strings.EqualFold(strings.TrimSpace(profiles[i].Slug), trimmed) {
			return &profiles[i]
		}
	}
	return nil
}

func matchesToolAllowPattern(pattern, toolName string) bool {
	p := strings.ToLower(strings.TrimSpace(pattern))
	t := strings.ToLower(strings.TrimSpace(toolName))
	if p == "" || t == "" {
		return false
	}
	if p == "*" || p == t {
		return true
	}
	if strings.HasSuffix(p, "*") {
		return strings.HasPrefix(t, strings.TrimSuffix(p, "*"))
	}
	return false
}

func profileAllowsToolName(prof *store.AgentProfile, toolName string) bool {
	if prof == nil || len(prof.ToolsAllow) == 0 {
		return false
	}
	for _, pat := range prof.ToolsAllow {
		if matchesToolAllowPattern(pat, toolName) {
			return true
		}
	}
	return false
}

// buildServerPluginTools constructs Runner-side proxy tools for all enabled plugins declaring server_tools.
func (n *Node) buildServerPluginTools(ctx context.Context, sessRec *store.SessionRecord, workDir string) []tools.Tool {
	if n == nil {
		return nil
	}
	bundles := n.ListPluginBundles()
	if len(bundles) == 0 {
		return nil
	}
	var sessID, sourcePlugin, extKey string
	var prof *store.AgentProfile
	if sessRec != nil {
		sessID = sessRec.ID
		sourcePlugin = strings.TrimSpace(sessRec.SourcePluginID)
		extKey = strings.TrimSpace(sessRec.ExternalKey)
		prof = n.resolveSessionAgentProfile(ctx, sessRec.AgentProfileSlug)
	}

	var out []tools.Tool
	seen := make(map[string]bool)
	for _, b := range bundles {
		if !b.Enabled || len(b.ServerTools) == 0 {
			continue
		}
		for _, spec := range b.ServerTools {
			if spec.CanonicalName == "" || seen[spec.CanonicalName] {
				continue
			}
			seen[spec.CanonicalName] = true
			eager := (sourcePlugin != "" && sourcePlugin == spec.PluginID) ||
				profileAllowsToolName(prof, spec.CanonicalName)
			out = append(out, &serverPluginTool{
				node:          n,
				spec:          spec,
				sessionID:     sessID,
				externalKey:   extKey,
				workspacePath: workDir,
				eager:         eager,
			})
		}
	}
	return out
}

// filterToolsByAgentProfile restricts candidate tools when the session's custom AgentProfile
// explicitly declares a non-empty ToolsAllow allowlist.
func (n *Node) filterToolsByAgentProfile(ctx context.Context, sessRec *store.SessionRecord, candidates []tools.Tool) []tools.Tool {
	if sessRec == nil {
		return candidates
	}
	prof := n.resolveSessionAgentProfile(ctx, sessRec.AgentProfileSlug)
	if prof == nil || len(prof.ToolsAllow) == 0 {
		return candidates
	}
	filtered := make([]tools.Tool, 0, len(candidates))
	for _, tl := range candidates {
		if tl == nil {
			continue
		}
		name := tl.Name()
		if profileAllowsToolName(prof, name) {
			filtered = append(filtered, tl)
		}
	}
	return filtered
}
