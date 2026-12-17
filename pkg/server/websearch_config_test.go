package server

import (
	"testing"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/store"
)

func TestIsDeepSeekOfficialBaseURL(t *testing.T) {
	cases := map[string]bool{
		"https://api.deepseek.com":              true,
		"https://api.deepseek.com/":             true,
		"https://api.deepseek.com/v1":           true,
		"https://api.deepseek.com/v1/":          true,
		"https://API.DeepSeek.com/v1":           true,
		"http://api.deepseek.com/v1":            false,
		"https://chat.deepseek.com":             false,
		"https://api.deepseek.com/anthropic":    false,
		"https://api.deepseek.com/anthropic/v1": false,
		"https://api.deepseek.com/beta":         false,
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
	official := store.ProviderRecord{ID: "ds", Name: "DeepSeek", BaseURL: "https://api.deepseek.com/v1", APIKey: "sk-ds", Enabled: true}
	officialOrigin := store.ProviderRecord{ID: "ds_origin", Name: "DeepSeek Origin", BaseURL: "https://api.deepseek.com", APIKey: "sk-ds2", Enabled: true}
	officialNoKey := store.ProviderRecord{ID: "ds_nokey", Name: "DeepSeek Keyless", BaseURL: "https://api.deepseek.com/v1", Enabled: true}
	officialProxied := store.ProviderRecord{ID: "ds_proxy", Name: "DeepSeek Proxied", BaseURL: "https://api.deepseek.com/v1", ProxyMode: "server_proxy", Enabled: true}
	officialPlugin := store.ProviderRecord{ID: "plugin:ds", Name: "DeepSeek Plugin", BaseURL: "https://api.deepseek.com/v1", APIKey: "sk-plugin", PluginID: "ds", Enabled: true}
	officialOff := store.ProviderRecord{ID: "ds_off", Name: "DeepSeek Off", BaseURL: "https://api.deepseek.com", APIKey: "sk-off", Enabled: false}
	thirdParty := store.ProviderRecord{ID: "or", Name: "OpenRouter", BaseURL: "https://openrouter.ai/api/v1", APIKey: "sk-or", Enabled: true}

	deepseekOnly := []store.ProviderRecord{official, officialOrigin, thirdParty, officialNoKey, officialProxied, officialPlugin, officialOff}
	noOfficial := []store.ProviderRecord{thirdParty, officialNoKey, officialOff}

	// auto + any usable official provider -> DeepSeek credentials are reused automatically.
	got := buildWebSearchConfigSync(store.UserPreferences{}, deepseekOnly)
	if got.Backend != WebSearchBackendDeepSeek || got.DeepSeekProviderID != "ds" || got.DeepSeekSearchPath != "tools/search" {
		t.Fatalf("expected automatic DeepSeek reuse, got %+v", got)
	}
	// A configured SearXNG endpoint does not override an available DeepSeek provider.
	got = buildWebSearchConfigSync(store.UserPreferences{WebSearchSearxURL: "http://searx.local/search"}, deepseekOnly)
	if got.Backend != WebSearchBackendDeepSeek {
		t.Fatalf("expected DeepSeek to win over SearXNG in auto mode, got %+v", got)
	}
	// Bare-origin base URLs resolve to the /v1 path variant.
	got = buildWebSearchConfigSync(store.UserPreferences{}, []store.ProviderRecord{officialOrigin})
	if got.DeepSeekProviderID != "ds_origin" || got.DeepSeekSearchPath != "v1/tools/search" {
		t.Fatalf("unexpected bare-origin resolution %+v", got)
	}

	// server_proxy providers and plugin providers are usable without an inline key.
	for _, p := range []store.ProviderRecord{officialProxied, officialPlugin} {
		got = buildWebSearchConfigSync(store.UserPreferences{}, []store.ProviderRecord{p})
		if got.Backend != WebSearchBackendDeepSeek || got.DeepSeekProviderID != p.ID {
			t.Fatalf("expected provider %s to be reused, got %+v", p.ID, got)
		}
	}

	// A user-configured provider beats a plugin-provided one.
	got = buildWebSearchConfigSync(store.UserPreferences{}, []store.ProviderRecord{officialPlugin, official})
	if got.DeepSeekProviderID != "ds" {
		t.Fatalf("expected static provider to win over plugin provider, got %+v", got)
	}

	// An explicit binding always wins over auto-discovery.
	got = buildWebSearchConfigSync(store.UserPreferences{
		WebSearchBackend:    WebSearchBackendDeepSeek,
		WebSearchProviderID: "ds_origin",
	}, deepseekOnly)
	if got.DeepSeekProviderID != "ds_origin" {
		t.Fatalf("expected bound provider to win, got %+v", got)
	}

	// A stale binding (deleted / non-official / disabled) still falls back to auto-discovery.
	for _, bound := range []string{"or", "ds_off", "missing"} {
		got = buildWebSearchConfigSync(store.UserPreferences{
			WebSearchBackend:    WebSearchBackendDeepSeek,
			WebSearchProviderID: bound,
		}, deepseekOnly)
		if got.DeepSeekProviderID != "ds" {
			t.Fatalf("binding %q should fall back to auto-discovery, got %+v", bound, got)
		}
	}

	// No usable official provider: auto falls back to SearXNG, then to the default backend.
	got = buildWebSearchConfigSync(store.UserPreferences{WebSearchSearxURL: " http://searx.local/search "}, noOfficial)
	if got.Backend != WebSearchBackendSearxNG || got.SearxURL != "http://searx.local/search" {
		t.Fatalf("expected searxng fallback, got %+v", got)
	}
	got = buildWebSearchConfigSync(store.UserPreferences{}, noOfficial)
	if got.Backend != WebSearchBackendAuto || got.DeepSeekProviderID != "" {
		t.Fatalf("expected default auto backend, got %+v", got)
	}

	// Explicit duckduckgo / searxng choices are never overridden.
	got = buildWebSearchConfigSync(store.UserPreferences{WebSearchBackend: WebSearchBackendDuckDuckGo}, deepseekOnly)
	if got.Backend != WebSearchBackendDuckDuckGo || got.DeepSeekProviderID != "" {
		t.Fatalf("expected duckduckgo to be respected, got %+v", got)
	}
	got = buildWebSearchConfigSync(store.UserPreferences{
		WebSearchBackend:  WebSearchBackendSearxNG,
		WebSearchSearxURL: "http://searx.local/search",
	}, deepseekOnly)
	if got.Backend != WebSearchBackendSearxNG || got.SearxURL != "http://searx.local/search" {
		t.Fatalf("expected searxng to be respected, got %+v", got)
	}

	// searxng without an endpoint degrades to the same path as auto.
	got = buildWebSearchConfigSync(store.UserPreferences{WebSearchBackend: WebSearchBackendSearxNG}, deepseekOnly)
	if got.Backend != WebSearchBackendDeepSeek {
		t.Fatalf("expected endpoint-less searxng to degrade to auto, got %+v", got)
	}

	// Unknown backends normalize to auto.
	got = buildWebSearchConfigSync(store.UserPreferences{WebSearchBackend: "bogus"}, noOfficial)
	if got.Backend != WebSearchBackendAuto {
		t.Fatalf("expected unknown backend to normalize, got %+v", got)
	}

	// Anthropic-driver or /anthropic endpoint providers on api.deepseek.com are never picked
	// (Anthropic proxy injects x-api-key instead of Bearer and /anthropic has no tools/search).
	anthropicDriver := store.ProviderRecord{
		ID:        "ds_anthropic_drv",
		Name:      "DeepSeek Anthropic Driver",
		Driver:    ai.DriverAnthropic,
		BaseURL:   "https://api.deepseek.com/v1",
		APIKey:    "sk-ds",
		ProxyMode: "server_proxy",
		Enabled:   true,
	}
	anthropicURL := store.ProviderRecord{
		ID:      "ds_anthropic_url",
		Name:    "DeepSeek Anthropic URL",
		Driver:  ai.DriverAnthropic,
		BaseURL: "https://api.deepseek.com/anthropic",
		APIKey:  "sk-ds",
		Enabled: true,
	}
	got = buildWebSearchConfigSync(store.UserPreferences{}, []store.ProviderRecord{anthropicDriver, anthropicURL})
	if got.Backend != WebSearchBackendAuto || got.DeepSeekProviderID != "" {
		t.Fatalf("expected Anthropic DeepSeek providers to be ignored, got %+v", got)
	}
}
