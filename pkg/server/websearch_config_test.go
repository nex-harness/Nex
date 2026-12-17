package server

import (
	"testing"

	"github.com/nex-harness/nex/pkg/store"
)

func TestIsDeepSeekOfficialBaseURL(t *testing.T) {
	cases := map[string]bool{
		"https://api.deepseek.com":              true,
		"https://api.deepseek.com/v1":           true,
		"https://api.deepseek.com/v1/":          true,
		"https://API.DeepSeek.com/v1":           true,
		"https://openrouter.ai/api/v1":          false,
		"https://api.openai.com/v1":             false,
		"https://deepseek-proxy.example.com/v1": false,
		"":                                      false,
		"not a url":                             false,
	}
	for in, want := range cases {
		if got := IsDeepSeekOfficialBaseURL(in); got != want {
			t.Fatalf("IsDeepSeekOfficialBaseURL(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestDeepSeekSearchPath(t *testing.T) {
	cases := map[string]string{
		"https://api.deepseek.com":     "v1/tools/search",
		"https://api.deepseek.com/":    "v1/tools/search",
		"https://api.deepseek.com/v1":  "tools/search",
		"https://api.deepseek.com/v1/": "tools/search",
	}
	for in, want := range cases {
		if got := DeepSeekSearchPath(in); got != want {
			t.Fatalf("DeepSeekSearchPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildWebSearchConfigSync(t *testing.T) {
	official := store.ProviderRecord{ID: "ds", BaseURL: "https://api.deepseek.com/v1", Enabled: true}
	thirdParty := store.ProviderRecord{ID: "or", BaseURL: "https://openrouter.ai/api/v1", Enabled: true}
	disabled := store.ProviderRecord{ID: "ds-off", BaseURL: "https://api.deepseek.com", Enabled: false}
	providers := []store.ProviderRecord{official, thirdParty, disabled}

	// Default / unknown backends normalize to "auto".
	if got := buildWebSearchConfigSync(store.UserPreferences{}, providers); got.Backend != WebSearchBackendAuto {
		t.Fatalf("expected auto default, got %+v", got)
	}
	if got := buildWebSearchConfigSync(store.UserPreferences{WebSearchBackend: "bogus"}, providers); got.Backend != WebSearchBackendAuto {
		t.Fatalf("expected unknown backend to normalize, got %+v", got)
	}

	// DeepSeek resolves the bound provider into the relative search path.
	got := buildWebSearchConfigSync(store.UserPreferences{
		WebSearchBackend:    WebSearchBackendDeepSeek,
		WebSearchProviderID: "ds",
	}, providers)
	if got.Backend != WebSearchBackendDeepSeek || got.DeepSeekProviderID != "ds" || got.DeepSeekSearchPath != "tools/search" {
		t.Fatalf("unexpected deepseek config %+v", got)
	}

	// A third-party provider serving DeepSeek models has no Search API: fall back.
	got = buildWebSearchConfigSync(store.UserPreferences{
		WebSearchBackend:    WebSearchBackendDeepSeek,
		WebSearchProviderID: "or",
	}, providers)
	if got.Backend != WebSearchBackendAuto || got.DeepSeekProviderID != "" {
		t.Fatalf("expected fallback for non-official provider, got %+v", got)
	}

	// Disabled or missing providers also fall back.
	for _, id := range []string{"ds-off", "missing", ""} {
		got = buildWebSearchConfigSync(store.UserPreferences{
			WebSearchBackend:    WebSearchBackendDeepSeek,
			WebSearchProviderID: id,
		}, providers)
		if got.Backend != WebSearchBackendAuto || got.DeepSeekProviderID != "" {
			t.Fatalf("expected fallback for provider %q, got %+v", id, got)
		}
	}

	// SearXNG carries its endpoint through untouched.
	got = buildWebSearchConfigSync(store.UserPreferences{
		WebSearchBackend:  WebSearchBackendSearxNG,
		WebSearchSearxURL: " http://searx.local/search ",
	}, providers)
	if got.Backend != WebSearchBackendSearxNG || got.SearxURL != "http://searx.local/search" {
		t.Fatalf("unexpected searxng config %+v", got)
	}
}
