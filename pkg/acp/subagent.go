package acp

import "strings"

// ACP agents can be delegated to like a built-in subagent role: every enabled agent
// gets a derived agent profile whose slug is `acp-<agent_id>` and whose model ref
// addresses the synthetic `acp:<agent_id>` provider. The Runner routes such sessions
// to the ACP runtime instead of a native provider.
const SubagentSlugPrefix = "acp-"

// SubagentSlug returns the agent_type slug used to delegate to an ACP agent.
func SubagentSlug(agentID string) string {
	return SubagentSlugPrefix + strings.TrimSpace(agentID)
}

// SubagentModelRef returns the model reference resolving to an ACP agent.
func SubagentModelRef(agentID string) string {
	return "acp:" + strings.TrimSpace(agentID) + "::default"
}

// AgentFromModelRef extracts the agent id from an `acp:<agent>::<model>` reference.
// It reports false for native model refs so derived profiles stay recognizable.
func AgentFromModelRef(ref string) (string, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(ref), "acp:")
	if !ok {
		return "", false
	}
	if idx := strings.Index(rest, "::"); idx >= 0 {
		rest = rest[:idx]
	}
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return "", false
	}
	return rest, true
}

// AgentFromSubagentSlug maps an `acp-<agent>` agent_type slug back to the ACP agent id.
// It reports false for every other subagent role slug.
func AgentFromSubagentSlug(slug string) (string, bool) {
	rest, ok := strings.CutPrefix(strings.ToLower(strings.TrimSpace(slug)), SubagentSlugPrefix)
	if !ok || rest == "" {
		return "", false
	}
	return rest, true
}
