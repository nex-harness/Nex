package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/nex-harness/nex/pkg/ai"
)

func makeBenchMessages(turns int) []ai.Message {
	msgs := make([]ai.Message, 0, turns*3)
	bigOut := strings.Repeat("line of tool output for compaction benchmark\n", 80)
	for i := 0; i < turns; i++ {
		msgs = append(msgs,
			ai.Message{Role: ai.RoleUser, Content: []ai.ContentBlock{ai.TextBlock(fmt.Sprintf("user prompt %d", i))}},
			ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{
				{Type: ai.BlockToolCall, ToolCallID: fmt.Sprintf("call_%d", i), ToolName: "read_file", Arguments: json.RawMessage(`{"path":"foo.go"}`)},
			}},
			ai.Message{Role: ai.RoleToolResult, ToolCallID: fmt.Sprintf("call_%d", i), ToolName: "read_file", Content: []ai.ContentBlock{ai.TextBlock(bigOut)}},
		)
	}
	return msgs
}

func makeBenchTools(n int) []ai.ToolDefinition {
	tools := make([]ai.ToolDefinition, n)
	for i := 0; i < n; i++ {
		tools[i] = ai.ToolDefinition{
			Name:        fmt.Sprintf("tool_%d", i),
			Description: "A benchmark tool definition with moderate description text",
			Category:    "system",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"limit":{"type":"integer"}}}`),
		}
	}
	return tools
}

func BenchmarkEstimateContextTokens(b *testing.B) {
	msgs := makeBenchMessages(40)
	tools := makeBenchTools(30)
	secs := []ai.SystemSection{{Category: "system_prompt", Content: strings.Repeat("sys ", 500)}}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = EstimateContextTokens(secs, "system prompt", tools, msgs)
	}
}

func BenchmarkMicrocompactMessagesDetailed(b *testing.B) {
	msgs := makeBenchMessages(40)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = MicrocompactMessagesDetailed(msgs, 6)
	}
}

func BenchmarkBuildTurnTelemetry_NoStore(b *testing.B) {
	msgs := makeBenchMessages(30)
	tools := makeBenchTools(50)
	req := &ai.StreamRequest{
		Model:          "claude-sonnet-4-6",
		SystemPrompt:   strings.Repeat("prompt ", 400),
		SystemSections: []ai.SystemSection{{Category: "skills", Content: strings.Repeat("skill ", 200)}},
		Tools:          tools,
		Messages:       msgs,
	}
	resp := &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("ok")}}
	meta := TurnMeta{SessionID: "s1", RunnerID: "r1", ProviderID: "p1", ContextWindow: 200000}
	usage := ai.Usage{InputTokens: 10000, OutputTokens: 500}
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = BuildTurnTelemetry(ctx, nil, meta, req, resp, usage, 120, 450)
	}
}
