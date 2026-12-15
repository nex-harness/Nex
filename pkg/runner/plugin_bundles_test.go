package runner

import (
	"context"
	"testing"

	"github.com/nex-harness/nex/pkg/protocol"
)

func TestPluginBundlesSyncPruneAndPersist(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	ctx := context.Background()

	node, err := NewNode(Config{
		RunnerID: "run_bundles",
		DataDir:  dataDir,
	})
	if err != nil {
		t.Fatalf("new node: %v", err)
	}

	// Fallback applies before any bundle is synced.
	if !node.IsBuiltinPluginEnabled("browser-use", true) {
		t.Fatalf("expected fallback true when bundle absent")
	}

	node.ApplyConfigSnapshot(ctx, &protocol.ConfigSnapshot{
		PluginBundlesSynced: true,
		PluginBundles: []protocol.PluginBundleSync{
			{
				ID:       "browser-use",
				Name:     "Browser Use",
				Version:  "1.0.0",
				Runtime:  "builtin",
				Builtin:  true,
				Provides: []string{"agent.tool", "ui.stream"},
				Enabled:  false,
				Config:   map[string]any{"headless": true},
			},
			{
				ID:       "review-wf",
				Name:     "Review Workflow",
				Version:  "0.1.0",
				Runtime:  "declarative",
				Provides: []string{"workflow"},
				Enabled:  true,
			},
		},
	})

	if node.IsBuiltinPluginEnabled("browser-use", true) {
		t.Fatalf("expected synced Enabled=false to override fallback=true")
	}
	if len(node.ListPluginBundles()) != 2 {
		t.Fatalf("expected 2 synced bundles, got %+v", node.ListPluginBundles())
	}

	// Reopen Node from same DataDir to verify disk persistence across restarts.
	_ = node.Close()
	node2, err := NewNode(Config{
		RunnerID: "run_bundles",
		DataDir:  dataDir,
	})
	if err != nil {
		t.Fatalf("reopen node: %v", err)
	}
	defer node2.Close()

	if node2.IsBuiltinPluginEnabled("browser-use", true) {
		t.Fatalf("expected persisted Enabled=false across restart")
	}
	if b, ok := node2.PluginBundle("review-wf"); !ok || !b.Enabled {
		t.Fatalf("expected persisted review-wf bundle across restart, got ok=%v bundle=%+v", ok, b)
	}

	// Subsequent empty snapshot with PluginBundlesSynced=true prunes removed bundles.
	node2.ApplyConfigSnapshot(ctx, &protocol.ConfigSnapshot{
		PluginBundlesSynced: true,
		PluginBundles:       []protocol.PluginBundleSync{},
	})
	if len(node2.ListPluginBundles()) != 0 {
		t.Fatalf("expected bundles pruned after empty sync, got %+v", node2.ListPluginBundles())
	}
	if !node2.IsBuiltinPluginEnabled("browser-use", true) {
		t.Fatalf("expected fallback restored after bundle pruned")
	}
}
