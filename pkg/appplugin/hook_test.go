package appplugin

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/nex-harness/nex/pkg/store"
)

func TestHookScriptInstallReadBundleAndLegacyMigration(t *testing.T) {
	t.Parallel()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	host := NewHost(st, nil)
	ctx := context.Background()

	// Invalid TS should fail compilation without creating record
	if _, err := host.InstallHookScript(ctx, HookScriptInput{
		ID:       "bad-hook",
		Name:     "bad-hook",
		SourceTS: "export default function ( { broken syntax",
	}); err == nil {
		t.Fatal("expected syntax error for invalid TS hook script")
	}
	if rec, _ := st.GetAppPlugin(ctx, "bad-hook"); rec != nil {
		t.Fatalf("expected failed compile not to persist record, got %+v", rec)
	}

	// Valid TS compiles, persists, builds runner bundle, and reads source back
	src := `export default function (nex: any) {
  nex.on("tool_call", (ev: any) => {
    if (ev.toolName === "bash") return { block: true, reason: "nope" };
  });
}`
	rec, err := host.InstallHookScript(ctx, HookScriptInput{
		ID:          "safety-guard",
		Name:        "Safety Guard",
		Description: "Blocks dangerous commands",
		SourceTS:    src,
	})
	if err != nil {
		t.Fatalf("InstallHookScript: %v", err)
	}
	if rec.SourceKind != "hook" || !rec.Enabled || len(rec.Provides) != 1 || rec.Provides[0] != "agent.hook" {
		t.Fatalf("unexpected hook plugin record: %+v", rec)
	}

	gotSrc, err := host.ReadHookSource(ctx, "safety-guard")
	if err != nil {
		t.Fatalf("ReadHookSource: %v", err)
	}
	if strings.TrimSpace(gotSrc) != strings.TrimSpace(src) {
		t.Fatalf("ReadHookSource mismatch:\ngot:\n%s\nwant:\n%s", gotSrc, src)
	}

	bundle, err := host.BuildRunnerBundle(ctx, "safety-guard")
	if err != nil {
		t.Fatalf("BuildRunnerBundle: %v", err)
	}
	if !bundle.Enabled || bundle.RunnerJS == "" || !strings.Contains(bundle.RunnerJS, "tool_call") {
		t.Fatalf("expected compiled RunnerJS in bundle, got %+v", bundle)
	}

	// Uninstall cleans up disk directory for source_kind == "hook"
	installDir := rec.InstallDir
	if err := host.Uninstall(ctx, "safety-guard"); err != nil {
		t.Fatalf("Uninstall hook: %v", err)
	}
	if _, statErr := os.Stat(installDir); !os.IsNotExist(statErr) {
		t.Fatalf("expected hook install dir %q removed on uninstall", installDir)
	}

	// Legacy migration converts plugins_registry rows into app_plugins agent.hook and cleans legacy table
	if err := st.UpsertPlugin(ctx, store.PluginRecord{
		Name:          "auto-continue",
		SourceTS:      `export default function (nex: any) { nex.on("turn_end", () => {}); }`,
		Scope:         "runners",
		TargetRunners: []string{"r-mac"},
		Enabled:       true,
	}); err != nil {
		t.Fatalf("UpsertPlugin legacy: %v", err)
	}

	migrated, err := host.MigrateLegacyPlugins(ctx)
	if err != nil {
		t.Fatalf("MigrateLegacyPlugins: %v", err)
	}
	if migrated != 1 {
		t.Fatalf("expected 1 migrated legacy plugin, got %d", migrated)
	}

	migRec, err := st.GetAppPlugin(ctx, "auto-continue")
	if err != nil || migRec == nil {
		t.Fatalf("expected migrated app_plugin auto-continue, got %+v err=%v", migRec, err)
	}
	if migRec.SourceKind != "hook" || migRec.Scope != "runners" || len(migRec.AllowedRunnerIDs) != 1 || migRec.AllowedRunnerIDs[0] != "r-mac" {
		t.Fatalf("unexpected migrated record fields: %+v", migRec)
	}
	legacyLeft, _ := st.ListPlugins(ctx)
	if len(legacyLeft) != 0 {
		t.Fatalf("expected legacy plugins_registry cleaned after migration, got %+v", legacyLeft)
	}

	// Re-running migration is a safe no-op
	again, err := host.MigrateLegacyPlugins(ctx)
	if err != nil || again != 0 {
		t.Fatalf("expected second MigrateLegacyPlugins = 0, got %d err=%v", again, err)
	}
}
