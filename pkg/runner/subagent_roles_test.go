package runner

import (
	"context"
	"strings"
	"testing"

	"github.com/nex-harness/nex/pkg/acp"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

func TestSubagentRoleInfos(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	// Server-derived ACP profiles plus a user profile; `explore` is a built-in and must not
	// be listed twice even though it also exists as a profile row.
	for _, p := range []store.AgentProfile{
		{Slug: "acp-grok", DisplayName: "Grok Build (ACP)", ModelRef: "acp:grok::default"},
		{Slug: "acp-agy", DisplayName: "Antigravity (ACP)", ModelRef: "acp:agy::default"},
		{Slug: "explore", DisplayName: "Explore", ModelRef: "main::m"},
		{Slug: "reviewer", DisplayName: "Reviewer", Description: "strict read-only review", ModelRef: "main::m"},
	} {
		if err := st.UpsertAgentProfile(ctx, p); err != nil {
			t.Fatalf("upsert profile %s: %v", p.Slug, err)
		}
	}

	n := &Node{store: st}
	n.acpAvailability = map[string][]string{
		"run_b": {"grok"},
		"run_a": {"grok", "agy"},
	}

	roles := subagentRoleInfos(ctx, n)
	bySlug := map[string]int{}
	for i, r := range roles {
		if _, dup := bySlug[r.Slug]; dup {
			t.Fatalf("duplicate role %q in %+v", r.Slug, roles)
		}
		bySlug[r.Slug] = i
	}

	// Built-in roles are always listed.
	for _, slug := range []string{"explore", "worker", "browser", "computer"} {
		if _, ok := bySlug[slug]; !ok {
			t.Fatalf("missing built-in role %q in %+v", slug, roles)
		}
	}

	grok := roles[bySlug["acp-grok"]]
	if !strings.Contains(grok.Summary, "X/Twitter") {
		t.Fatalf("expected grok capability summary, got %q", grok.Summary)
	}
	if len(grok.Runners) != 2 || grok.Runners[0] != "run_a" || grok.Runners[1] != "run_b" {
		t.Fatalf("expected grok available on run_a and run_b, got %v", grok.Runners)
	}
	agy := roles[bySlug["acp-agy"]]
	if len(agy.Runners) != 1 || agy.Runners[0] != "run_a" {
		t.Fatalf("expected agy only on run_a, got %v", agy.Runners)
	}

	reviewer := roles[bySlug["reviewer"]]
	if reviewer.Summary != "strict read-only review" || len(reviewer.Runners) != 0 {
		t.Fatalf("unexpected custom role: %+v", reviewer)
	}
}

// An ACP agent is available where the Server says it is enabled; with no availability map
// (older Server) the local config is the fallback.
func TestACPRunnersFor(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	n := &Node{store: st, cfg: Config{RunnerID: "run_a"}}
	n.acpAvailability = map[string][]string{"run_c": {"grok"}, "run_b": {"grok"}}
	if got := n.acpRunnersFor(ctx, "grok"); len(got) != 2 || got[0] != "run_b" || got[1] != "run_c" {
		t.Fatalf("unexpected runners %v", got)
	}
	if got := n.acpRunnersFor(ctx, "codex"); len(got) != 0 {
		t.Fatalf("expected no runners for disabled agent, got %v", got)
	}

	// No availability map: fall back to the local ACP config synced into the store.
	n.acpAvailability = nil
	n.syncACPAgents(ctx, []acp.Config{{RunnerID: "run_a", AgentID: "grok", Enabled: true}})
	if got := n.acpRunnersFor(ctx, "grok"); len(got) != 1 || got[0] != "run_a" {
		t.Fatalf("expected local fallback run_a, got %v", got)
	}
}

func TestLocalFirstRunnerIDs(t *testing.T) {
	if got := localFirstRunnerIDs("run_b", []string{"run_a", "run_b", "run_c"}); len(got) != 3 || got[0] != "run_b" || got[1] != "run_a" || got[2] != "run_c" {
		t.Fatalf("expected local runner first, got %v", got)
	}
	// Not available locally: order untouched.
	if got := localFirstRunnerIDs("run_z", []string{"run_a", "run_b"}); got[0] != "run_a" || got[1] != "run_b" {
		t.Fatalf("expected untouched order, got %v", got)
	}
	if got := localFirstRunnerIDs("", []string{"run_a"}); len(got) != 1 || got[0] != "run_a" {
		t.Fatalf("unexpected result %v", got)
	}
}

// With multiple Runners hosting the same ACP agent the choice must be deterministic and
// respect delegation policy: local first (handled by acpRunnersFor), otherwise the first
// online Runner that allows delegation.
func TestPickSubagentRunner(t *testing.T) {
	candidates := []string{"run_a", "run_b", "run_c", "run_d"}
	infos := []protocol.TeamRunnerInfo{
		{RunnerID: "run_a", Status: "offline", DelegationPolicy: "allow"},
		{RunnerID: "run_b", Status: "online", DelegationPolicy: "read_only"},
		{RunnerID: "run_c", Status: "online", DelegationPolicy: "allow"},
		{RunnerID: "run_d", Status: "online", DelegationPolicy: "deny"},
	}
	if got := pickSubagentRunner(candidates, infos); got != "run_c" {
		t.Fatalf("expected first online allow runner (run_c), got %q", got)
	}
	// No usable candidate: empty so the caller stays local and surfaces the local error.
	if got := pickSubagentRunner([]string{"run_a", "run_d"}, infos); got != "" {
		t.Fatalf("expected no pick, got %q", got)
	}
	// Empty policy defaults to allow.
	if got := pickSubagentRunner([]string{"run_x"}, []protocol.TeamRunnerInfo{{RunnerID: "run_x", Status: "online"}}); got != "run_x" {
		t.Fatalf("expected default-allow pick, got %q", got)
	}
}

func TestAgentFromSubagentSlug(t *testing.T) {
	if id, ok := acp.AgentFromSubagentSlug("acp-grok"); !ok || id != "grok" {
		t.Fatalf("expected grok, got %q %v", id, ok)
	}
	if id, ok := acp.AgentFromSubagentSlug("ACP-Agy"); !ok || id != "agy" {
		t.Fatalf("expected agy, got %q %v", id, ok)
	}
	for _, slug := range []string{"explore", "worker", "acp-", "code-reviewer", ""} {
		if _, ok := acp.AgentFromSubagentSlug(slug); ok {
			t.Fatalf("expected %q not to be an ACP role", slug)
		}
	}
}
