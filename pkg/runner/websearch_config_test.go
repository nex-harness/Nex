package runner

import (
	"context"
	"net/http"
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

	// ApplyConfigSnapshot persists WebSearchSettings to KV so an offline restart recovers them.
	customTR := &http.Transport{}
	n.hc = &http.Client{Transport: customTR}
	n.ApplyConfigSnapshot(ctx, &protocol.ConfigSnapshot{
		WebSearchSettings: &protocol.WebSearchConfigSync{
			Backend:            "deepseek",
			DeepSeekProviderID: "ds_proxy",
			DeepSeekSearchPath: "tools/search",
		},
	})
	restarted := &Node{
		store: st,
		cfg:   Config{ServerWSURL: "wss://nex.example.com/ws/runner"},
		hc:    &http.Client{Transport: customTR},
	}
	cfg = restarted.webSearchToolConfig(ctx)
	if cfg.Backend != "deepseek" || cfg.DeepSeekURL != "https://nex.example.com/llm-proxy/ds_proxy/tools/search" {
		t.Fatalf("expected offline restart to recover persisted websearch config, got %+v", cfg)
	}
	if cfg.DeepSeekHTTPClient == nil || cfg.DeepSeekHTTPClient.Transport != customTR {
		t.Fatalf("expected server_proxy websearch client to inherit Runner HTTP transport")
	}

	// Direct provider forwards ExtraHeaders and ProxyURL; keyless direct provider degrades safely.
	if err := st.UpsertProvider(ctx, store.ProviderRecord{
		ID:           "ds_hdr",
		Name:         "DeepSeek Custom",
		Driver:       ai.DriverOpenAIChat,
		BaseURL:      "https://api.deepseek.com/v1",
		APIKey:       "sk-hdr",
		ProxyMode:    "direct",
		ProxyURL:     "http://127.0.0.1:8888",
		ExtraHeaders: map[string]string{"X-Org": "acme"},
		Enabled:      true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertProvider(ctx, store.ProviderRecord{
		ID:        "ds_nokey",
		Name:      "DeepSeek Keyless",
		Driver:    ai.DriverOpenAIChat,
		BaseURL:   "https://api.deepseek.com/v1",
		ProxyMode: "direct",
		Enabled:   true,
	}); err != nil {
		t.Fatal(err)
	}
	restarted.webSearchCfg = protocol.WebSearchConfigSync{
		Backend:            "deepseek",
		DeepSeekProviderID: "ds_hdr",
		DeepSeekSearchPath: "tools/search",
	}
	cfg = restarted.webSearchToolConfig(ctx)
	if cfg.DeepSeekExtraHeaders["X-Org"] != "acme" || cfg.DeepSeekHTTPClient == nil {
		t.Fatalf("expected direct provider ExtraHeaders and proxied HTTPClient, got %+v", cfg)
	}
	restarted.webSearchCfg = protocol.WebSearchConfigSync{
		Backend:            "deepseek",
		DeepSeekProviderID: "ds_nokey",
		DeepSeekSearchPath: "tools/search",
	}
	if cfg = restarted.webSearchToolConfig(ctx); cfg.Backend != "" || cfg.DeepSeekURL != "" {
		t.Fatalf("expected keyless direct provider to degrade to default backend, got %+v", cfg)
	}
}
