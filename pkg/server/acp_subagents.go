package server

import (
	"context"
	"strings"

	"github.com/nex-harness/nex/pkg/acp"
	"github.com/nex-harness/nex/pkg/store"
)

// ACP agent subagent profiles are derived from the persisted ACP configs, so any enabled
// ACP agent (grok, agy, claude, codex, or a custom agent id) can be delegated to with the
// same `subagent` tool call as the built-in roles. The slug comes from acp.SubagentSlug
// (`acp-<agent_id>`) and its model_ref addresses the synthetic `acp:<agent_id>` provider,
// which the Runner routes to the ACP runtime instead of a native provider.

func acpSubagentDisplayName(cfg acp.Config) string {
	if name := strings.TrimSpace(cfg.Name); name != "" {
		return name
	}
	if cfg.Probe != nil {
		if name := strings.TrimSpace(cfg.Probe.Name); name != "" {
			return name
		}
	}
	return cfg.AgentID
}

// syncACPSubagentProfiles keeps exactly one derived agent profile per enabled ACP agent and
// removes derived profiles whose ACP agent is no longer enabled on any Runner. Profiles that
// already exist are left untouched, so user edits (display name, prompt, max turns) survive.
func (s *Server) syncACPSubagentProfiles(ctx context.Context, configs []acp.Config) {
	enabled := make(map[string]acp.Config, len(configs))
	for _, c := range configs {
		if !c.Enabled || !acp.ValidAgent(c.AgentID) {
			continue
		}
		if _, ok := enabled[c.AgentID]; !ok {
			enabled[c.AgentID] = c
		}
	}

	existing, err := s.store.ListAgentProfiles(ctx)
	if err != nil {
		return
	}
	managed := make(map[string]bool, len(existing))
	existingSlugs := make(map[string]bool, len(existing))
	for _, p := range existing {
		slug := strings.TrimSpace(p.Slug)
		existingSlugs[slug] = true
		agentID, ok := acp.AgentFromModelRef(p.ModelRef)
		if !ok {
			continue
		}
		// Only manage derived `acp-<agent>` profiles; leave user-owned custom or
		// built-in profiles (e.g. `worker` or `my-analyst` bound to an ACP model) untouched.
		if !strings.EqualFold(slug, acp.SubagentSlug(agentID)) {
			continue
		}
		if _, stillEnabled := enabled[agentID]; !stillEnabled {
			_ = s.store.DeleteResourceByName(ctx, "agent_profiles", "slug", p.Slug)
			continue
		}
		managed[agentID] = true
	}

	for agentID, cfg := range enabled {
		if managed[agentID] {
			continue
		}
		slug := acp.SubagentSlug(agentID)
		if existingSlugs[slug] {
			// A user already owns this slug with a native model ref; never overwrite it.
			continue
		}
		display := acpSubagentDisplayName(cfg)
		_ = s.store.UpsertAgentProfile(ctx, store.AgentProfile{
			Slug:        slug,
			DisplayName: display + " (ACP)",
			Description: "Delegates the task to the " + display + " ACP agent, which runs it with its own tools and model.",
			ModelRef:    acp.SubagentModelRef(agentID),
		})
	}
}
