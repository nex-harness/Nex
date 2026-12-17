package runner

import (
	"context"
	"testing"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

func TestWebSearchToolConfig(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	for _, pr := range []store.ProviderRecord{
		{ID: "ds_direct", Name: "DeepSeek", Driver: ai.DriverOpenAIChat, BaseURL: "https://api.deepseek.com", APIKey: "sk-direct", ProxyMode: "direct", Enabled: true},
		{ID: "ds_proxy", Name: "DeepSeek Proxy", Driver: ai.DriverOpenAIChat, BaseURL: "https://api.deepseek.com/v1", APIKey: "runner-proxy-token", ProxyMode: "server_proxy", Enabled: true},
	} {
		if err := st.UpsertProvider(ctx, pr); err != nil {
			t.Fatalf("upsert provider %s: %v", pr.ID, err)
		}
	}

	n := &Node{store: st, cfg: Config{ServerWSURL: "wss://nex.example.com/ws/runner"}}
	n.webSearchCfg = protocol.WebSearchConfigSync{
		Backend:            "deepseek",
		DeepSeekProviderID: "ds_direct",
		DeepSeekSearchPath: "v1/tools/search",
	}
	cfg := n.webSearchToolConfig(ctx)
	if cfg.Backend != "deepseek" || cfg.DeepSeekURL != "https://api.deepseek.com/v1/tools/search" || cfg.DeepSeekAPIKey != "sk-direct" {
		t.Fatalf("unexpected direct config %+v", cfg)
	}

	// server_proxy providers route through the Runner-local /llm-proxy tunnel and keep the placeholder key.
	n.webSearchCfg = protocol.WebSearchConfigSync{
		Backend:            "deepseek",
		DeepSeekProviderID: "ds_proxy",
		DeepSeekSearchPath: "tools/search",
	}
	cfg = n.webSearchToolConfig(ctx)
	if cfg.DeepSeekURL != "https://nex.example.com/llm-proxy/ds_proxy/tools/search" || cfg.DeepSeekAPIKey != "runner-proxy-token" {
		t.Fatalf("unexpected server_proxy config %+v", cfg)
	}

	// Missing bound provider degrades to the default backend.
	n.webSearchCfg = protocol.WebSearchConfigSync{Backend: "deepseek", DeepSeekProviderID: "gone"}
	if cfg = n.webSearchToolConfig(ctx); cfg.Backend != "" || cfg.DeepSeekURL != "" {
		t.Fatalf("expected fallback for missing provider, got %+v", cfg)
	}

	// Non-deepseek backends pass through untouched.
	n.webSearchCfg = protocol.WebSearchConfigSync{Backend: "searxng", SearxURL: "http://searx.local/search"}
	if cfg = n.webSearchToolConfig(ctx); cfg.Backend != "searxng" || cfg.SearxURL != "http://searx.local/search" || cfg.DeepSeekURL != "" {
		t.Fatalf("unexpected searxng config %+v", cfg)
	}
}
