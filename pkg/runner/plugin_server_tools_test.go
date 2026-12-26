package runner

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

func TestServerPluginToolsEagerVsDeferredAndProfileFiltering(t *testing.T) {
	node, err := NewNode(Config{
		RunnerID: "run_tools_test",
		DataDir:  t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewNode: %v", err)
	}
	defer node.Close()
	st := node.Store()

	// Seed a restricted AgentProfile that allows only read + plugin__desk_ops__*
	ctx := context.Background()
	if err := st.UpsertAgentProfile(ctx, store.AgentProfile{
		Slug:        "desk-safe",
		DisplayName: "Desk Safe",
		ToolsAllow:  []string{"read", "ask_user_question", "plugin__desk_ops__*"},
	}); err != nil {
		t.Fatalf("UpsertAgentProfile: %v", err)
	}

	node.ApplyConfigSnapshot(ctx, &protocol.ConfigSnapshot{
		PluginBundlesSynced: true,
		PluginBundles: []protocol.PluginBundleSync{
			{
				ID:      "desk-ops",
				Name:    "Desk Ops",
				Version: "1.0.0",
				Runtime: "js",
				Enabled: true,
				ServerTools: []protocol.PluginServerToolSync{
					{
						CanonicalName: "plugin__desk_ops__get_history",
						PluginID:      "desk-ops",
						ToolName:      "get_history",
						Description:   "Read recent conversation history",
						ReadOnly:      true,
						Keywords:      "chat history messages",
					},
					{
						CanonicalName: "plugin__desk_ops__send_message",
						PluginID:      "desk-ops",
						ToolName:      "send_message",
						Description:   "Send an outbound message",
						ReadOnly:      false,
						Keywords:      "chat send reply",
					},
				},
			},
		},
	})

	// 1. Plugin-owned session -> server_tools are mounted EAGERLY
	pluginSess := &store.SessionRecord{
		ID:             "sess_owned",
		SourcePluginID: "desk-ops",
		ExternalKey:    "room_1",
	}
	ownedTools := node.buildServerPluginTools(ctx, pluginSess, "/work")
	if len(ownedTools) != 2 {
		t.Fatalf("expected 2 server tools, got %d", len(ownedTools))
	}
	eager, search := partitionSessionTools(pluginSess.ID, ownedTools, false, "", false, newDeferredToolStore())
	if len(eager) != 2 || search != nil {
		t.Fatalf("expected both plugin server tools eager on plugin-owned session, got eager=%d search=%v", len(eager), search != nil)
	}

	// 2. Normal coding session -> server_tools are DEFERRED behind tool_search (and searchable by keywords)
	normalSess := &store.SessionRecord{ID: "sess_normal"}
	normalTools := node.buildServerPluginTools(ctx, normalSess, "/work")
	eagerNormal, searchNormal := partitionSessionTools(normalSess.ID, normalTools, false, "", false, newDeferredToolStore())
	if searchNormal == nil {
		t.Fatalf("expected deferred tool_search on normal session")
	}
	for _, tl := range eagerNormal {
		if tl.Category() == "plugin_server" {
			t.Fatalf("normal session should not eagerly mount server plugin tool %q", tl.Name())
		}
	}
	res, err := searchNormal.Execute(ctx, "/work", json.RawMessage(`{"queries":["history"]}`), nil)
	if err != nil || res.IsError || !searchNormal.retrieved.Has(normalSess.ID, "plugin__desk_ops__get_history") {
		t.Fatalf("expected tool_search keyword query to promote plugin__desk_ops__get_history, got res=%+v err=%v", res, err)
	}

	// 3. Read-only explore subagent -> omits mutating send_message, keeps read-only get_history deferred
	_, searchExplore := partitionSessionTools("sess_sub", normalTools, true, "explore", false, newDeferredToolStore())
	if searchExplore == nil || !searchExplore.HasDeferred("plugin__desk_ops__get_history") || searchExplore.HasDeferred("plugin__desk_ops__send_message") {
		t.Fatalf("explore subagent should only expose read-only server tool deferred")
	}

	// 4. Restricted AgentProfile.ToolsAllow strips bash/write while eagerly allowing plugin__desk_ops__*
	safeSess := &store.SessionRecord{
		ID:               "sess_safe",
		AgentProfileSlug: "desk-safe",
	}
	allCandidates := append(tools.DefaultCodingTools(), node.buildServerPluginTools(ctx, safeSess, "/work")...)
	filtered := node.filterToolsByAgentProfile(ctx, safeSess, allCandidates)
	names := map[string]bool{}
	for _, tl := range filtered {
		names[tl.Name()] = true
	}
	if names["bash"] || names["write"] || names["edit"] {
		t.Fatalf("expected restricted AgentProfile to strip bash/write/edit, got %+v", names)
	}
	if !names["read"] || !names["plugin__desk_ops__get_history"] || !names["plugin__desk_ops__send_message"] {
		t.Fatalf("expected allowlisted read + plugin tools preserved, got %+v", names)
	}
}
