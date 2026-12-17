package server

import (
	"net/url"
	"strings"

	"github.com/nex-harness/nex/pkg/ai"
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

// IsDeepSeekOfficialBaseURL reports whether baseURL points at DeepSeek's official OpenAI-
// compatible API endpoint (https://api.deepseek.com or https://api.deepseek.com/v1).
// DeepSeek's Search API only exists there — third-party relays, non-API hosts (e.g.
// chat.deepseek.com), and sub-paths such as the Anthropic shim (/anthropic) do not serve it.
func IsDeepSeekOfficialBaseURL(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Host == "" {
		return false
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	if strings.ToLower(u.Hostname()) != "api.deepseek.com" {
		return false
	}
	path := strings.TrimRight(strings.ToLower(u.Path), "/")
	return path == "" || path == "/v1"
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

// normalizeWebSearchBackend maps unknown or empty values onto "auto".
func normalizeWebSearchBackend(raw string) string {
	switch b := strings.ToLower(strings.TrimSpace(raw)); b {
	case WebSearchBackendDuckDuckGo, WebSearchBackendSearxNG, WebSearchBackendDeepSeek:
		return b
	default:
		return WebSearchBackendAuto
	}
}

// webSearchProviderUsable reports whether a Runner can actually authenticate against this
// provider for web search: server_proxy providers get their key injected by /llm-proxy,
// direct ones need the key to be present in the snapshot record (plugin-provided providers
// are materialized into regular records, so they carry their key the same way).
func webSearchProviderUsable(p store.ProviderRecord) bool {
	if !p.Enabled {
		return false
	}
	// Anthropic-driver providers inject x-api-key on /llm-proxy and target the Anthropic
	// shim rather than DeepSeek's Bearer-authenticated OpenAI/Search API.
	if p.Driver == ai.DriverAnthropic {
		return false
	}
	if p.ProxyMode == "server_proxy" {
		return true
	}
	return strings.TrimSpace(p.APIKey) != ""
}

// pickDeepSeekProvider returns the provider that should serve DeepSeek web search.
// The explicitly bound provider wins; otherwise the first usable official provider is
// reused automatically, preferring user-configured providers over plugin-provided ones.
func pickDeepSeekProvider(providers []store.ProviderRecord, boundID string) (store.ProviderRecord, bool) {
	if bound := strings.TrimSpace(boundID); bound != "" {
		for _, p := range providers {
			if p.ID == bound && webSearchProviderUsable(p) && IsDeepSeekOfficialBaseURL(p.BaseURL) {
				return p, true
			}
		}
	}
	var pluginPick *store.ProviderRecord
	for i := range providers {
		p := providers[i]
		if !webSearchProviderUsable(p) || !IsDeepSeekOfficialBaseURL(p.BaseURL) {
			continue
		}
		if p.PluginID == "" {
			return p, true
		}
		if pluginPick == nil {
			cp := p
			pluginPick = &cp
		}
	}
	if pluginPick != nil {
		return *pluginPick, true
	}
	return store.ProviderRecord{}, false
}

func deepSeekWebSearchConfig(p store.ProviderRecord) *protocol.WebSearchConfigSync {
	return &protocol.WebSearchConfigSync{
		Backend:            WebSearchBackendDeepSeek,
		DeepSeekProviderID: p.ID,
		DeepSeekSearchPath: DeepSeekSearchPath(p.BaseURL),
	}
}

// buildWebSearchConfigSync resolves the web search preferences into the Runner-facing
// config. DeepSeek credentials are reused automatically when an official provider is
// configured, so users do not have to bind it by hand; explicit choices still win, and
// anything that cannot be served falls back to the next option instead of failing.
func buildWebSearchConfigSync(prefs store.UserPreferences, providers []store.ProviderRecord) *protocol.WebSearchConfigSync {
	backend := normalizeWebSearchBackend(prefs.WebSearchBackend)
	searxURL := strings.TrimSpace(prefs.WebSearchSearxURL)
	if backend == WebSearchBackendSearxNG && searxURL == "" {
		backend = WebSearchBackendAuto // nothing to point it at
	}

	if backend == WebSearchBackendDuckDuckGo {
		return &protocol.WebSearchConfigSync{Backend: WebSearchBackendDuckDuckGo}
	}
	if backend == WebSearchBackendSearxNG {
		return &protocol.WebSearchConfigSync{Backend: WebSearchBackendSearxNG, SearxURL: searxURL}
	}
	// DeepSeek (explicit or auto): reuse official credentials when they exist.
	if p, ok := pickDeepSeekProvider(providers, prefs.WebSearchProviderID); ok {
		return deepSeekWebSearchConfig(p)
	}
	if searxURL != "" {
		return &protocol.WebSearchConfigSync{Backend: WebSearchBackendSearxNG, SearxURL: searxURL}
	}
	return &protocol.WebSearchConfigSync{Backend: WebSearchBackendAuto}
}
