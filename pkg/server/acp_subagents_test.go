package server

import (
	"context"
	"testing"

	"github.com/nex-harness/nex/pkg/acp"
	"github.com/nex-harness/nex/pkg/store"
)

func TestSyncACPSubagentProfiles(t *testing.T) {
	_, _, st := newTestServer(t, nil)
	srv := &Server{store: st}
	ctx := context.Background()

	// 1. Enabling an ACP agent materializes one derived profile addressed via the synthetic
	// `acp:<agent>` provider.
	cfgs := []acp.Config{
		{RunnerID: "run_a", AgentID: "grok", Name: "Grok Build", Enabled: true},
		{RunnerID: "run_a", AgentID: "agy", Enabled: false},
	}
	srv.syncACPSubagentProfiles(ctx, cfgs)

	profiles, err := st.ListAgentProfiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(profiles) != 1 {
		t.Fatalf("expected 1 derived profile, got %+v", profiles)
	}
	grok := profiles[0]
	if grok.Slug != "acp-grok" || grok.ModelRef != "acp:grok::default" ||
		grok.DisplayName != "Grok Build (ACP)" || grok.MaxTurns != 40 || grok.IsolationMode != "shared" {
		t.Fatalf("unexpected derived profile: %+v", grok)
	}

	// 2. Re-running the sync (e.g. another runner enables the same agent) is idempotent and
	// keeps user edits.
	grok.MaxTurns = 7
	grok.ThinkingEffort = "high"
	if err := st.UpsertAgentProfile(ctx, grok); err != nil {
		t.Fatal(err)
	}
	cfgs = append(cfgs, acp.Config{RunnerID: "run_b", AgentID: "grok", Enabled: true})
	srv.syncACPSubagentProfiles(ctx, cfgs)
	profiles, _ = st.ListAgentProfiles(ctx)
	if len(profiles) != 1 || profiles[0].MaxTurns != 7 || profiles[0].ThinkingEffort != "high" {
		t.Fatalf("expected user edits to survive re-sync, got %+v", profiles)
	}

	// 3. Enabling another ACP agent adds a parallel profile (no per-agent special casing).
	cfgs = append(cfgs, acp.Config{RunnerID: "run_a", AgentID: "agy", Name: "Antigravity", Enabled: true})
	srv.syncACPSubagentProfiles(ctx, cfgs)
	profiles, _ = st.ListAgentProfiles(ctx)
	if len(profiles) != 2 {
		t.Fatalf("expected 2 derived profiles, got %+v", profiles)
	}
	var agy *store.AgentProfile
	for i := range profiles {
		if profiles[i].Slug == "acp-agy" {
			agy = &profiles[i]
		}
	}
	if agy == nil || agy.ModelRef != "acp:agy::default" || agy.DisplayName != "Antigravity (ACP)" {
		t.Fatalf("expected acp-agy profile, got %+v", profiles)
	}

	// 4. Disabling an agent removes only its derived profile.
	srv.syncACPSubagentProfiles(ctx, []acp.Config{
		{RunnerID: "run_a", AgentID: "grok", Name: "Grok Build", Enabled: true},
		{RunnerID: "run_a", AgentID: "agy", Name: "Antigravity", Enabled: false},
	})
	profiles, _ = st.ListAgentProfiles(ctx)
	if len(profiles) != 1 || profiles[0].Slug != "acp-grok" {
		t.Fatalf("expected acp-agy to be removed, got %+v", profiles)
	}

	// 5. A user-owned profile that happens to use the slug is never overwritten.
	if err := st.UpsertAgentProfile(ctx, store.AgentProfile{
		Slug: "acp-codex", DisplayName: "My Codex profile", ModelRef: "openai::gpt-5",
	}); err != nil {
		t.Fatal(err)
	}
	srv.syncACPSubagentProfiles(ctx, []acp.Config{
		{RunnerID: "run_a", AgentID: "grok", Name: "Grok Build", Enabled: true},
		{RunnerID: "run_a", AgentID: "codex", Name: "Codex", Enabled: true},
	})
	profiles, _ = st.ListAgentProfiles(ctx)
	for _, p := range profiles {
		if p.Slug == "acp-codex" && (p.ModelRef != "openai::gpt-5" || p.DisplayName != "My Codex profile") {
			t.Fatalf("user-owned profile was overwritten: %+v", p)
		}
	}

	// 6. Native profiles are never touched by the sync.
	if err := st.UpsertAgentProfile(ctx, store.AgentProfile{Slug: "reviewer", DisplayName: "Reviewer"}); err != nil {
		t.Fatal(err)
	}
	srv.syncACPSubagentProfiles(ctx, nil)
	profiles, _ = st.ListAgentProfiles(ctx)
	kept := false
	for _, p := range profiles {
		if p.Slug == "reviewer" {
			kept = true
		}
	}
	if !kept {
		t.Fatalf("native profile removed by ACP sync: %+v", profiles)
	}

	// 7. User-owned custom or built-in profiles referencing an ACP model must never be
	// deleted when that ACP agent is disabled, and must not block creating `acp-<agent>`.
	if err := st.UpsertAgentProfile(ctx, store.AgentProfile{
		Slug: "worker", DisplayName: "Worker", ModelRef: "acp:grok::default", MaxTurns: 25,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertAgentProfile(ctx, store.AgentProfile{
		Slug: "my-grok", DisplayName: "My Grok", ModelRef: "acp:grok::default",
	}); err != nil {
		t.Fatal(err)
	}
	srv.syncACPSubagentProfiles(ctx, []acp.Config{
		{RunnerID: "run_a", AgentID: "grok", Name: "Grok Build", Enabled: true},
	})
	profiles, _ = st.ListAgentProfiles(ctx)
	slugs := map[string]bool{}
	for _, p := range profiles {
		slugs[p.Slug] = true
	}
	if !slugs["acp-grok"] || !slugs["worker"] || !slugs["my-grok"] {
		t.Fatalf("expected derived acp-grok alongside user ACP profiles, got %+v", profiles)
	}
	// Disabling grok deletes only derived `acp-grok`, preserving `worker` and `my-grok`.
	srv.syncACPSubagentProfiles(ctx, []acp.Config{
		{RunnerID: "run_a", AgentID: "grok", Name: "Grok Build", Enabled: false},
	})
	profiles, _ = st.ListAgentProfiles(ctx)
	slugs = map[string]bool{}
	for _, p := range profiles {
		slugs[p.Slug] = true
	}
	if slugs["acp-grok"] {
		t.Fatalf("expected derived acp-grok to be removed, got %+v", profiles)
	}
	if !slugs["worker"] || !slugs["my-grok"] {
		t.Fatalf("user-owned ACP-backed profiles were deleted on disable: %+v", profiles)
	}
}

func TestACPAvailabilitySnapshot(t *testing.T) {
	srv, _, st := newTestServer(t, nil)
	ctx := context.Background()

	if err := srv.saveACPConfigs(ctx, []acp.Config{
		{RunnerID: "run_b", AgentID: "grok", Enabled: true},
		{RunnerID: "run_a", AgentID: "grok", Enabled: true},
		{RunnerID: "run_a", AgentID: "agy", Enabled: false},
		{RunnerID: "run_a", AgentID: "codex", Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	avail := srv.acpAvailability(ctx)
	if len(avail) != 2 || len(avail["run_a"]) != 2 || avail["run_a"][0] != "codex" || avail["run_a"][1] != "grok" {
		t.Fatalf("unexpected availability: %+v", avail)
	}
	if len(avail["run_b"]) != 1 || avail["run_b"][0] != "grok" {
		t.Fatalf("unexpected run_b availability: %+v", avail)
	}

	snap, err := srv.buildConfigSnapshot(ctx, "run_a")
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.ACPAvailability) != 2 {
		t.Fatalf("expected availability in snapshot so subagents can be delegated cross-runner: %+v", snap.ACPAvailability)
	}
	// The per-runner config list stays scoped to the requesting runner.
	for _, c := range snap.ACPAgents {
		if c.RunnerID != "run_a" {
			t.Fatalf("expected only run_a ACP configs, got %+v", snap.ACPAgents)
		}
	}

	// No enabled agents -> nil (field omitted on the wire).
	if err := srv.saveACPConfigs(ctx, []acp.Config{{RunnerID: "run_a", AgentID: "grok", Enabled: false}}); err != nil {
		t.Fatal(err)
	}
	if got := srv.acpAvailability(ctx); got != nil {
		t.Fatalf("expected nil availability, got %+v", got)
	}
	_ = st
}
