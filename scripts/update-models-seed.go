//go:build ignore

// update-models-seed fetches models.dev (or reads a local JSON file) and regenerates
// pkg/ai/models_seed.json with the past 1 year of models from major global and Chinese
// providers, while preserving evergreen baseline entries for offline compatibility.
//
// Usage:
//
//	go run scripts/update-models-seed.go
//	go run scripts/update-models-seed.go -input /path/to/api.json -since 2025-12-01
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/nex-harness/nex/pkg/ai"
)

var targetProviders = map[string]bool{
	"openai":                 true,
	"anthropic":              true,
	"google":                 true,
	"deepseek":               true,
	"zai":                    true,
	"zai-coding-plan":        true,
	"zhipuai":                true,
	"zhipuai-coding-plan":    true,
	"xai":                    true,
	"mistral":                true,
	"alibaba":                true,
	"alibaba-cn":             true,
	"alibaba-coding-plan":    true,
	"alibaba-coding-plan-cn": true,
	"moonshotai":             true,
	"moonshotai-cn":          true,
	"kimi-code-plan-cn":      true,
	"minimax":                true,
	"minimax-cn":             true,
	"minimax-cn-coding-plan": true,
	"volcengine":             true,
	"volcengine-coding-plan": true,
	"byteplus":               true,
	"xiaomi":                 true,
	"stepfun":                true,
	"tencent-tokenhub":       true,
	"tencent-coding-plan":    true,
	"siliconflow":            true,
	"siliconflow-cn":         true,
	"cohere":                 true,
	"meta":                   true,
	"nvidia":                 true,
	"perplexity":             true,
}

// baselineModels guarantees widely-used legacy / test fixture models remain available
// offline even after upstream removes older snapshots.
var baselineModels = []ai.ModelMeta{
	{
		ID:                "claude-sonnet-4-5",
		ProviderID:        "anthropic",
		DisplayName:       "Claude Sonnet 4.5",
		Source:            "models.dev",
		ContextWindow:     200000,
		MaxOutputTokens:   64000,
		SupportsVision:    true,
		SupportsPDF:       true,
		SupportsTools:     true,
		SupportsReasoning: true,
		SupportsCaching:   true,
		Pricing:           ai.ModelPricing{InputPer1M: 3.0, OutputPer1M: 15.0, CacheReadPer1M: 0.3, CacheWritePer1M: 3.75},
	},
	{
		ID:                "gpt-5-codex",
		ProviderID:        "openai",
		DisplayName:       "GPT-5 Codex",
		Source:            "models.dev",
		ContextWindow:     400000,
		MaxOutputTokens:   128000,
		SupportsVision:    true,
		SupportsPDF:       true,
		SupportsTools:     true,
		SupportsReasoning: true,
		SupportsCaching:   true,
		Pricing:           ai.ModelPricing{InputPer1M: 1.25, OutputPer1M: 10.0, CacheReadPer1M: 0.125},
	},
	{
		ID:                "gpt-5",
		ProviderID:        "openai",
		DisplayName:       "GPT-5",
		Source:            "models.dev",
		ContextWindow:     400000,
		MaxOutputTokens:   128000,
		SupportsVision:    true,
		SupportsPDF:       true,
		SupportsTools:     true,
		SupportsReasoning: true,
		SupportsCaching:   true,
		Pricing:           ai.ModelPricing{InputPer1M: 1.25, OutputPer1M: 10.0, CacheReadPer1M: 0.125},
	},
	{
		ID:                "gpt-5-mini",
		ProviderID:        "openai",
		DisplayName:       "GPT-5 Mini",
		Source:            "models.dev",
		ContextWindow:     400000,
		MaxOutputTokens:   128000,
		SupportsVision:    true,
		SupportsTools:     true,
		SupportsReasoning: true,
		SupportsCaching:   true,
		Pricing:           ai.ModelPricing{InputPer1M: 0.25, OutputPer1M: 2.0, CacheReadPer1M: 0.025},
	},
}

var pinnedIDs = map[string]bool{
	"claude-sonnet-4-5": true,
	"claude-opus-4-5":   true,
	"claude-haiku-4-5":  true,
	"gpt-4o":            true,
	"gpt-4o-mini":       true,
	"gpt-4.1":           true,
	"gpt-4.1-mini":      true,
	"gemini-2.5-pro":    true,
	"gemini-2.5-flash":  true,
	"deepseek-chat":     true,
	"deepseek-reasoner": true,
}

func main() {
	defaultSince := time.Now().AddDate(-1, 0, 0).Format("2006-01-02")
	urlFlag := flag.String("url", ai.DefaultModelsDevURL, "models.dev JSON URL to fetch")
	inputFlag := flag.String("input", "", "optional local models.dev JSON file instead of fetching")
	outputFlag := flag.String("output", "pkg/ai/models_seed.json", "output seed file path")
	sinceFlag := flag.String("since", defaultSince, "include models released or updated on/after YYYY-MM-DD")
	flag.Parse()

	var raw []byte
	var err error
	if *inputFlag != "" {
		raw, err = os.ReadFile(*inputFlag)
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		raw, err = ai.FetchModelsDevRaw(ctx, nil, *urlFlag)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "fetch/read error: %v\n", err)
		os.Exit(1)
	}

	parsed, err := ai.ParseModelsDevJSON(raw)
	if err != nil {
		fmt.Fprintf(os.Stderr, "parse error: %v\n", err)
		os.Exit(1)
	}

	var provDates map[string]struct {
		ID     string `json:"id"`
		Models map[string]struct {
			ID          string `json:"id"`
			ReleaseDate string `json:"release_date"`
			LastUpdated string `json:"last_updated"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &provDates); err != nil {
		fmt.Fprintf(os.Stderr, "date scan error: %v\n", err)
		os.Exit(1)
	}

	dates := make(map[string]string, len(parsed))
	for pk, pv := range provDates {
		pid := pv.ID
		if pid == "" {
			pid = pk
		}
		for mk, mv := range pv.Models {
			mid := mv.ID
			if mid == "" {
				mid = mk
			}
			d := mv.ReleaseDate
			if d == "" {
				d = mv.LastUpdated
			}
			dates[pid+"\x00"+mid] = d
		}
	}

	seen := make(map[string]bool)
	var out []ai.ModelMeta
	for _, m := range parsed {
		if !targetProviders[m.ProviderID] {
			continue
		}
		key := m.ProviderID + "\x00" + m.ID
		d := dates[key]
		if d >= *sinceFlag || pinnedIDs[m.ID] {
			out = append(out, m)
			seen[key] = true
		}
	}

	for _, b := range baselineModels {
		key := b.ProviderID + "\x00" + b.ID
		if !seen[key] {
			if len(b.ReasoningLevels) == 0 {
				b.ReasoningLevels = ai.DefaultReasoningLevels(b)
			}
			out = append(out, b)
			seen[key] = true
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		iFirst := out[i].ProviderID == "anthropic" && out[i].ID == "claude-sonnet-4-5"
		jFirst := out[j].ProviderID == "anthropic" && out[j].ID == "claude-sonnet-4-5"
		if iFirst != jFirst {
			return iFirst
		}
		if out[i].ProviderID != out[j].ProviderID {
			return out[i].ProviderID < out[j].ProviderID
		}
		return out[i].ID < out[j].ID
	})

	encoded, err := json.Marshal(out)
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshal error: %v\n", err)
		os.Exit(1)
	}
	encoded = append(encoded, '\n')
	if err := os.WriteFile(*outputFlag, encoded, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write error: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Wrote %d models (%d KB) to %s (since %s)\n", len(out), len(encoded)/1024, *outputFlag, *sinceFlag)
}
