package agent

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/store"
)

// Standard 6 Context Windows categories matching docs/06-storage-and-observability-spec.md.
const (
	CatMessages     = "messages"
	CatSystemTools  = "system_tools"
	CatSystemPrompt = "system_prompt"
	CatMCPTools     = "mcp_tools"
	CatSkills       = "skills"
	CatMetaContext  = "meta_context"
)

var orderedCategories = []string{
	CatMessages,
	CatSystemTools,
	CatSystemPrompt,
	CatMCPTools,
	CatSkills,
	CatMetaContext,
}

type rawTraceSnapshot struct {
	Model          string              `json:"model"`
	SystemPrompt   string              `json:"system_prompt,omitempty"`
	SystemSections []ai.SystemSection  `json:"system_sections,omitempty"`
	Tools          []ai.ToolDefinition `json:"tools,omitempty"`
	Messages       []ai.Message        `json:"messages"`
	Response       *ai.Message         `json:"response,omitempty"`
	Usage          ai.Usage            `json:"usage"`
}

// BuildTurnTelemetry computes the exact 6-category Context Windows breakdown,
// stores deduplicated prompt/trace blobs in st (when st != nil), and calculates cost & cache hit metrics.
func BuildTurnTelemetry(
	ctx context.Context,
	st *store.Store,
	meta TurnMeta,
	req *ai.StreamRequest,
	respMsg *ai.Message,
	usage ai.Usage,
	ttftMS, durationMS int64,
) store.TurnTelemetry {
	bytesByCat := make(map[string]int, 6)
	var contentByCat map[string]*strings.Builder
	if st != nil {
		contentByCat = map[string]*strings.Builder{
			CatSystemTools:  {},
			CatSystemPrompt: {},
			CatMCPTools:     {},
			CatSkills:       {},
			CatMetaContext:  {},
		}
	}

	if req.SystemPrompt != "" {
		bytesByCat[CatSystemPrompt] += len(req.SystemPrompt)
		if contentByCat != nil {
			contentByCat[CatSystemPrompt].WriteString(req.SystemPrompt)
		}
	}
	for _, sec := range req.SystemSections {
		cat := sec.Category
		switch cat {
		case CatSystemPrompt, CatSkills, CatMCPTools, CatMetaContext:
		default:
			cat = CatMetaContext
		}
		bytesByCat[cat] += len(sec.Content)
		if contentByCat != nil {
			if b := contentByCat[cat]; b != nil {
				if b.Len() > 0 {
					b.WriteString("\n\n")
				}
				b.WriteString(sec.Content)
			}
		}
	}

	for _, td := range req.Tools {
		cat := CatSystemTools
		if td.Category == "mcp" || td.Name == "codemode" {
			cat = CatMCPTools
		}
		if contentByCat != nil {
			raw, _ := json.Marshal(td)
			bytesByCat[cat] += len(raw)
			if b := contentByCat[cat]; b != nil {
				b.Write(raw)
				b.WriteByte('\n')
			}
		} else {
			// Compute serialized JSON byte weight directly without allocating per-tool JSON buffers.
			// {"name":"...","description":"...","category":"...","input_schema":...}
			size := len(td.Name) + len(td.Description) + len(td.InputSchema) + 46
			if td.Category != "" {
				size += len(td.Category) + 14
			}
			bytesByCat[cat] += size
		}
	}

	bytesByCat[CatMessages] = estimateMessageTokenBytes(req.Messages)

	totalBytes := 0
	for _, cat := range orderedCategories {
		totalBytes += bytesByCat[cat]
	}

	totalPromptTokens := usage.TotalInputTokens()
	if totalPromptTokens <= 0 && totalBytes > 0 {
		// Fallback char/4 heuristic if upstream provider omitted token count
		totalPromptTokens = (totalBytes + 3) / 4
	}

	var sysPromptHash, rawTraceHash string
	blobByCat := make(map[string]string)

	if st != nil {
		// Sanitize messages for telemetry traces by stripping raw base64 image payloads
		// (the original images remain intact in session_events; telemetry UI only renders metadata).
		// We store a single rawTraceSnapshot blob and do not duplicate req.Messages into a second
		// standalone CatMessages blob — ContextPopover falls back to extracting `.messages` from
		// RawTraceBlobHash.
		sanitizedMsgs := sanitizeMessagesForTrace(req.Messages)
		sanitizedResp := sanitizeMessagePtrForTrace(respMsg)
		for _, cat := range []string{CatSystemPrompt, CatSystemTools, CatMCPTools, CatSkills, CatMetaContext} {
			txt := contentByCat[cat].String()
			if txt != "" {
				if h, _, err := st.PutBlob(ctx, []byte(txt), "text/plain; charset=utf-8", 0); err == nil {
					blobByCat[cat] = h
					if cat == CatSystemPrompt {
						sysPromptHash = h
					}
				}
			}
		}
		traceObj := rawTraceSnapshot{
			Model:          req.Model,
			SystemPrompt:   req.SystemPrompt,
			SystemSections: req.SystemSections,
			Tools:          req.Tools,
			Messages:       sanitizedMsgs,
			Response:       sanitizedResp,
			Usage:          usage,
		}
		if traceBytes, err := json.Marshal(traceObj); err == nil {
			if h, _, err := st.PutBlob(ctx, traceBytes, "application/json", 0); err == nil {
				rawTraceHash = h
			}
		}
	}

	breakdown := make([]store.ContextCategoryItem, 0, len(orderedCategories))
	allocatedTokens := 0
	for i, cat := range orderedCategories {
		bLen := bytesByCat[cat]
		var pct float64
		var tok int
		if totalBytes > 0 {
			pct = math.Round((float64(bLen)*1000.0/float64(totalBytes))) / 10.0
			if i == len(orderedCategories)-1 {
				tok = totalPromptTokens - allocatedTokens
				if tok < 0 {
					tok = 0
				}
			} else {
				tok = int(math.Round(float64(totalPromptTokens) * float64(bLen) / float64(totalBytes)))
				allocatedTokens += tok
			}
		}
		breakdown = append(breakdown, store.ContextCategoryItem{
			Category: cat,
			Bytes:    bLen,
			Tokens:   tok,
			Pct:      pct,
			BlobHash: blobByCat[cat],
		})
	}

	ctxWindow := meta.ContextWindow
	if ctxWindow <= 0 {
		ctxWindow = 200000
	}
	winPct := math.Round(float64(totalPromptTokens)*1000.0/float64(ctxWindow)) / 10.0
	costEst := ai.CalculateCost(usage, meta.Pricing)

	return store.TurnTelemetry{
		SessionID:            meta.SessionID,
		TurnIdx:              meta.TurnIdx,
		RunnerID:             meta.RunnerID,
		ProviderID:           meta.ProviderID,
		ModelID:              req.Model,
		TriggerSource:        meta.TriggerSource,
		ContextWindow:        ctxWindow,
		TotalContextTokens:   totalPromptTokens,
		WindowUtilizationPct: winPct,
		InputTokens:          usage.InputTokens,
		OutputTokens:         usage.OutputTokens,
		ReasoningTokens:      usage.ReasoningTokens,
		CacheReadTokens:      usage.CacheReadTokens,
		CacheWriteTokens:     usage.CacheWriteTokens,
		CacheHitRatePct:      math.Round(usage.CacheHitRatePct()*10.0) / 10.0,
		EstimatedCostUSD:     costEst.EstimatedCostUSD,
		CacheSavedUSD:        costEst.CacheSavedUSD,
		Breakdown:            breakdown,
		SystemPromptBlobHash: sysPromptHash,
		RawTraceBlobHash:     rawTraceHash,
		TTFTMS:               ttftMS,
		DurationMS:           durationMS,
		RecordedAt:           time.Now().Unix(),
	}
}

// TurnMeta carries session & model metadata needed for telemetry accounting.
type TurnMeta struct {
	SessionID     string
	TurnIdx       int
	RunnerID      string
	ProviderID    string
	TriggerSource string // "chat" | "subagent" | "cron"
	ContextWindow int
	Pricing       ai.ModelPricing
}

// sanitizeMessagesForTrace returns a shallow-cloned copy of msgs with inline base64
// image payloads stripped so per-turn trace blobs don't duplicate megabytes of image
// bytes on every turn (the full images are already persisted in session_events).
func sanitizeMessagesForTrace(msgs []ai.Message) []ai.Message {
	if len(msgs) == 0 {
		return nil
	}
	out := make([]ai.Message, len(msgs))
	for i, m := range msgs {
		out[i] = sanitizeMessageForTrace(m)
	}
	return out
}

func sanitizeMessagePtrForTrace(m *ai.Message) *ai.Message {
	if m == nil {
		return nil
	}
	cp := sanitizeMessageForTrace(*m)
	return &cp
}

func sanitizeMessageForTrace(m ai.Message) ai.Message {
	hasB64 := false
	for _, b := range m.Content {
		if b.DataB64 != "" {
			hasB64 = true
			break
		}
	}
	if !hasB64 {
		return m
	}
	cp := m
	cp.Content = make([]ai.ContentBlock, len(m.Content))
	for i, b := range m.Content {
		if b.DataB64 != "" {
			b.DataB64 = ""
		}
		cp.Content[i] = b
	}
	return cp
}

// estimateMessageTokenBytes approximates the byte weight of conversation messages
// for token estimation and context breakdown proportions without letting raw base64
// image payloads distort token counts or category percentages.
func estimateMessageTokenBytes(msgs []ai.Message) int {
	total := 0
	for _, m := range msgs {
		total += 16 + len(m.ToolName)
		for _, b := range m.Content {
			if b.Type == ai.BlockImage || (b.DataB64 != "" && b.Text == "" && b.Thinking == "" && len(b.Arguments) == 0) {
				total += 4000 // ~1,000 visual tokens per image
				continue
			}
			total += len(b.Text) + len(b.Thinking) + len(b.Arguments) + len(b.ToolName)
		}
	}
	return total
}
