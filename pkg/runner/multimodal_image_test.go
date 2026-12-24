package runner

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/nex-harness/nex/pkg/acp"
	"github.com/nex-harness/nex/pkg/store"
)

func newTestImageNode(t *testing.T) *Node {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "runner.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &Node{
		cfg:   Config{RunnerID: "run_local"},
		store: st,
	}
}

func TestResolveImageProviderMultiModelAndACP(t *testing.T) {
	ctx := context.Background()
	node := newTestImageNode(t)

	prefs := store.DefaultUserPreferences()
	prefs.ImageProviders = []store.MultimodalProviderProfile{
		{
			ID:      "or-1",
			Name:    "OpenRouter",
			Driver:  "openrouter_images",
			BaseURL: "https://openrouter.ai/api/v1",
			APIKey:  "sk-or",
			Models:  []string{"google/gemini-2.5-flash-image", "shared-model"},
		},
		{
			ID:      "oa-1",
			Name:    "OpenAI",
			Driver:  "openai_images",
			BaseURL: "https://api.openai.com/v1",
			APIKey:  "sk-oa",
			Models:  []string{"gpt-image-1", "shared-model"},
		},
	}
	prefs.ActiveImageProviderID = "or-1"
	prefs.ActiveImageModelID = "google/gemini-2.5-flash-image"
	if err := node.store.SaveUserPreferences(ctx, prefs); err != nil {
		t.Fatalf("SaveUserPreferences: %v", err)
	}
	node.syncACPAgents(ctx, []acp.Config{
		{RunnerID: "run_local", AgentID: "agy", Enabled: true},
		{RunnerID: "run_local", AgentID: "claude", Enabled: true},
	})
	node.acpAvailability = map[string][]string{
		"run_local":  {"agy", "claude"},
		"run_remote": {"grok"},
	}

	// 1. Catalog lists all API models (disambiguating duplicates) + built-in image ACP agents (agy, grok),
	//    while excluding claude (not built-in image-capable by default).
	models := node.listAvailableImageModels(ctx)
	byID := make(map[string]bool)
	defaultID := ""
	for _, m := range models {
		byID[m.ID] = true
		if m.Default {
			defaultID = m.ID
		}
	}
	for _, want := range []string{"google/gemini-2.5-flash-image", "gpt-image-1", "or-1::shared-model", "oa-1::shared-model", "acp:agy", "acp:grok"} {
		if !byID[want] {
			t.Fatalf("expected %q in catalog, got %+v", want, models)
		}
	}
	if byID["acp:claude"] {
		t.Fatalf("did not expect acp:claude in default image catalog, got %+v", models)
	}
	if defaultID != "google/gemini-2.5-flash-image" {
		t.Fatalf("expected default google/gemini-2.5-flash-image, got %q", defaultID)
	}

	// 2. Default resolves to ActiveImageProviderID + ActiveImageModelID.
	_, defModel, err := node.resolveImageProvider(ctx, "")
	if err != nil || defModel != "google/gemini-2.5-flash-image" {
		t.Fatalf("default resolve = (%q, %v), want google/gemini-2.5-flash-image", defModel, err)
	}

	// 3. Explicit model from a non-active API provider resolves to THAT provider.
	provOA, modOA, err := node.resolveImageProvider(ctx, "gpt-image-1")
	if err != nil || modOA != "gpt-image-1" {
		t.Fatalf("non-active API resolve = (%q, %v)", modOA, err)
	}
	if _, ok := provOA.(*acpImageProvider); ok {
		t.Fatalf("expected HTTP image provider for gpt-image-1")
	}

	// 4. Disambiguated provider::model resolves cleanly.
	_, modDup, err := node.resolveImageProvider(ctx, "oa-1::shared-model")
	if err != nil || modDup != "shared-model" {
		t.Fatalf("provider::model resolve = (%q, %v)", modDup, err)
	}

	// 5. Explicit ACP virtual models resolve to acpImageProvider.
	provAgy, modAgy, err := node.resolveImageProvider(ctx, "acp:agy")
	if err != nil || modAgy != "acp:agy" {
		t.Fatalf("acp:agy resolve = (%q, %v)", modAgy, err)
	}
	if ap, ok := provAgy.(*acpImageProvider); !ok || ap.agentID != "agy" {
		t.Fatalf("expected acpImageProvider(agy), got %T (%+v)", provAgy, provAgy)
	}

	// 6. Explicitly disabling agy removes it from catalog and resolution, while enabling custom/claude adds it.
	prefs.ImageACPAgents = map[string]bool{"agy": false, "claude": true}
	prefs.ActiveImageProviderID = "acp:grok"
	prefs.ActiveImageModelID = "acp:grok"
	if err := node.store.SaveUserPreferences(ctx, prefs); err != nil {
		t.Fatalf("SaveUserPreferences: %v", err)
	}
	if _, _, err := node.resolveImageProvider(ctx, "acp:agy"); err == nil {
		t.Fatalf("expected disabled acp:agy to fail resolution")
	}
	provDef, modDef, err := node.resolveImageProvider(ctx, "")
	if err != nil || modDef != "acp:grok" {
		t.Fatalf("expected default to switch to acp:grok, got (%q, %v)", modDef, err)
	}
	if ap, ok := provDef.(*acpImageProvider); !ok || ap.agentID != "grok" {
		t.Fatalf("expected acpImageProvider(grok), got %T", provDef)
	}
	if _, modClaude, err := node.resolveImageProvider(ctx, "acp:claude"); err != nil || modClaude != "acp:claude" {
		t.Fatalf("expected opted-in acp:claude to resolve, got (%q, %v)", modClaude, err)
	}
}

func TestResolveImageProviderFallsBackToACPWhenNoAPIProvider(t *testing.T) {
	ctx := context.Background()
	node := newTestImageNode(t)
	node.syncACPAgents(ctx, []acp.Config{
		{RunnerID: "run_local", AgentID: "grok", Enabled: true},
		{RunnerID: "run_local", AgentID: "agy", Enabled: true},
	})
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("XAI_API_KEY", "")
	t.Setenv("MINIMAX_API_KEY", "")

	prov, model, err := node.resolveImageProvider(ctx, "")
	if err != nil {
		t.Fatalf("expected ACP fallback, got err: %v", err)
	}
	// BuiltinImageAgentOrder prioritizes agy before grok.
	if model != "acp:agy" {
		t.Fatalf("expected acp:agy fallback, got %q", model)
	}
	if _, ok := prov.(*acpImageProvider); !ok {
		t.Fatalf("expected acpImageProvider, got %T", prov)
	}
}
