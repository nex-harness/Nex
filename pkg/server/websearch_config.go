package server

import (
	"net/url"
	"strings"

	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

// WebSearchBackends lists the supported websearch tool backends.
const (
	WebSearchBackendAuto       = "auto"
	WebSearchBackendDuckDuckGo = "duckduckgo"
	WebSearchBackendSearxNG    = "searxng"
	WebSearchBackendDeepSeek   = "deepseek"
)

// IsDeepSeekOfficialBaseURL reports whether baseURL points at DeepSeek's own API host.
// DeepSeek's web search capabilities (the server-side web tools and the Search/Fetch
// raw APIs) only exist on the official endpoint — third-party OpenAI-compatible relays
// that serve DeepSeek models do not implement them.
func IsDeepSeekOfficialBaseURL(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "api.deepseek.com" || strings.HasSuffix(host, ".deepseek.com")
}

// DeepSeekSearchPath returns the path, relative to the provider base URL, that reaches
// DeepSeek's Search API endpoint. It tolerates both bare-origin ("https://api.deepseek.com")
// and versioned ("https://api.deepseek.com/v1") base URLs.
func DeepSeekSearchPath(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(strings.ToLower(base), "/v1") {
		return "tools/search"
	}
	return "v1/tools/search"
}

// buildWebSearchConfigSync resolves the web search preferences into the Runner-facing
// config. DeepSeek is only enabled when the bound provider is enabled and points at
// DeepSeek's official API; otherwise the snapshot falls back to the default backend so
// search keeps working instead of silently failing on every call.
func buildWebSearchConfigSync(prefs store.UserPreferences, providers []store.ProviderRecord) *protocol.WebSearchConfigSync {
	backend := strings.ToLower(strings.TrimSpace(prefs.WebSearchBackend))
	switch backend {
	case WebSearchBackendDuckDuckGo, WebSearchBackendSearxNG, WebSearchBackendDeepSeek:
	default:
		backend = WebSearchBackendAuto
	}
	cfg := &protocol.WebSearchConfigSync{
		Backend:  backend,
		SearxURL: strings.TrimSpace(prefs.WebSearchSearxURL),
	}
	if backend != WebSearchBackendDeepSeek {
		return cfg
	}
	provID := strings.TrimSpace(prefs.WebSearchProviderID)
	for _, p := range providers {
		if p.ID != provID || !p.Enabled || !IsDeepSeekOfficialBaseURL(p.BaseURL) {
			continue
		}
		cfg.DeepSeekProviderID = p.ID
		cfg.DeepSeekSearchPath = DeepSeekSearchPath(p.BaseURL)
		return cfg
	}
	cfg.Backend = WebSearchBackendAuto
	return cfg
}
