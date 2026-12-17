package runner

import (
	"context"
	"strings"

	"github.com/nex-harness/nex/pkg/harness/tools"
)

// webSearchToolConfig resolves the Server-synced web search preferences into the config
// consumed by the websearch tool. The DeepSeek backend URL is derived from the bound
// provider so server_proxy providers automatically route through /llm-proxy/{id}.
func (n *Node) webSearchToolConfig(ctx context.Context) tools.WebSearchConfig {
	n.mu.Lock()
	syncCfg := n.webSearchCfg
	n.mu.Unlock()

	cfg := tools.WebSearchConfig{
		Backend:  syncCfg.Backend,
		SearxURL: syncCfg.SearxURL,
	}
	if !strings.EqualFold(syncCfg.Backend, "deepseek") || syncCfg.DeepSeekProviderID == "" {
		return cfg
	}
	prov, err := n.store.GetProvider(ctx, syncCfg.DeepSeekProviderID)
	if err != nil || prov == nil || !prov.Enabled {
		// Bound provider is gone: fall back to the default backend instead of failing every search.
		cfg.Backend = ""
		return cfg
	}
	path := strings.TrimLeft(strings.TrimSpace(syncCfg.DeepSeekSearchPath), "/")
	if path == "" {
		path = "v1/tools/search"
	}
	base := resolveProviderBaseURL(*prov, n.cfg.ServerWSURL)
	cfg.DeepSeekURL = strings.TrimRight(base, "/") + "/" + path
	cfg.DeepSeekAPIKey = prov.APIKey
	return cfg
}
