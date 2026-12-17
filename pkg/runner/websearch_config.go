package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/protocol"
)

const (
	localWebSearchKey      = "runner.websearch.config"
	webSearchClientTimeout = 15 * time.Second
)

// webSearchToolConfig resolves the Server-synced web search preferences into the config
// consumed by the websearch tool. The DeepSeek backend URL is derived from the bound
// provider so server_proxy providers automatically route through /llm-proxy/{id}.
func (n *Node) webSearchToolConfig(ctx context.Context) tools.WebSearchConfig {
	n.mu.Lock()
	syncCfg := n.webSearchCfg
	n.mu.Unlock()

	// Offline restart fallback: recover the last Server-synced settings from local SQLite KV.
	if syncCfg == (protocol.WebSearchConfigSync{}) && n.store != nil {
		if raw, err := n.store.GetKVSetting(ctx, localWebSearchKey); err == nil && strings.TrimSpace(raw) != "" {
			var persisted protocol.WebSearchConfigSync
			if json.Unmarshal([]byte(raw), &persisted) == nil {
				syncCfg = persisted
			}
		}
	}

	cfg := tools.WebSearchConfig{
		Backend:  syncCfg.Backend,
		SearxURL: syncCfg.SearxURL,
	}
	if !strings.EqualFold(syncCfg.Backend, "deepseek") || syncCfg.DeepSeekProviderID == "" || n.store == nil {
		return cfg
	}
	prov, err := n.store.GetProvider(ctx, syncCfg.DeepSeekProviderID)
	if err != nil || prov == nil || !prov.Enabled {
		// Bound provider is gone: fall back to the default backend instead of failing every search.
		cfg.Backend = ""
		return cfg
	}
	if prov.ProxyMode != "server_proxy" && strings.TrimSpace(prov.APIKey) == "" {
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

	if prov.ProxyMode == "server_proxy" {
		// Preserve reverse-dial / custom TLS transports configured on n.hc while keeping
		// a bounded per-search timeout.
		if n.hc != nil {
			cfg.DeepSeekHTTPClient = &http.Client{
				Transport:     n.hc.Transport,
				CheckRedirect: n.hc.CheckRedirect,
				Jar:           n.hc.Jar,
				Timeout:       webSearchClientTimeout,
			}
		}
	} else {
		if len(prov.ExtraHeaders) > 0 {
			cfg.DeepSeekExtraHeaders = make(map[string]string, len(prov.ExtraHeaders))
			for k, v := range prov.ExtraHeaders {
				cfg.DeepSeekExtraHeaders[k] = v
			}
		}
		if strings.TrimSpace(prov.ProxyURL) != "" {
			if proxied, pErr := ai.HTTPClientWithProxy(&http.Client{Timeout: webSearchClientTimeout}, prov.ProxyURL); pErr == nil {
				cfg.DeepSeekHTTPClient = proxied
			}
		}
	}
	return cfg
}
