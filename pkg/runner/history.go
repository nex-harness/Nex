package runner

import (
	"context"
	"encoding/json"

	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/store"
)

type promptHistory struct {
	messages []ai.Message
	tokens   int
	todos    []tools.TodoItem
}

func (n *Node) restorePrompt(ctx context.Context, id string) (promptHistory, error) {
	var h promptHistory
	events, err := n.store.PromptHistory(ctx, id)
	if err != nil {
		return h, err
	}
	for _, ev := range events {
		switch agent.EventType(ev.EventType) {
		case agent.EventCompaction:
			var cp struct {
				Messages []ai.Message         `json:"compacted_messages"`
				Pruned   map[string]string    `json:"pruned_tool_results"`
				Info     agent.CompactionInfo `json:"compaction"`
			}
			if err := json.Unmarshal(ev.Payload, &cp); err != nil {
				return h, err
			}
			if len(cp.Messages) > 0 {
				h.messages = cp.Messages
				h.tokens = 0
			} else if len(cp.Pruned) > 0 {
				agent.ApplyPrunedToolResults(h.messages, cp.Pruned)
				h.tokens = max(0, cp.Info.AfterTokens)
			}
		case agent.EventTurnEnd:
			var turn struct {
				Telemetry *store.TurnTelemetry `json:"telemetry"`
			}
			if json.Unmarshal(ev.Payload, &turn) == nil && turn.Telemetry != nil {
				tel := turn.Telemetry
				if total := tel.InputTokens + tel.CacheReadTokens + tel.CacheWriteTokens; total > 0 {
					h.tokens = total
				}
			}
		case agent.EventMessageEnd:
			var msg struct {
				Message *ai.Message `json:"message"`
			}
			if json.Unmarshal(ev.Payload, &msg) == nil && msg.Message != nil {
				h.messages = append(h.messages, *msg.Message)
			}
		case agent.EventToolExecutionEnd:
			var result struct {
				ID   string `json:"tool_call_id"`
				Name string `json:"tool_name"`
				Tool *struct {
					Output   string            `json:"output"`
					IsError  bool              `json:"is_error"`
					Extra    []ai.ContentBlock `json:"extra_blocks"`
					Metadata struct {
						Todos []tools.TodoItem `json:"todos"`
					} `json:"metadata"`
				} `json:"tool_result"`
			}
			if json.Unmarshal(ev.Payload, &result) != nil || result.Tool == nil || result.ID == "" {
				continue
			}
			tool := result.Tool
			if result.Name == "todo_write" && !tool.IsError && tool.Metadata.Todos != nil {
				h.todos = tool.Metadata.Todos
			}
			h.messages = append(h.messages, ai.NewToolResultMessage(result.ID, result.Name, tool.Output, tool.IsError, tool.Extra...))
		}
	}
	h.messages = repairToolPairs(h.messages)
	return h, nil
}

// Old interrupted runs can end mid-batch. Supply missing terminal results
// only in the provider request, without inventing successful event records.
func repairToolPairs(msgs []ai.Message) []ai.Message {
	var repaired []ai.Message
	start := 0
	for i := 0; i < len(msgs); i++ {
		if msgs[i].Role != ai.RoleAssistant {
			continue
		}
		end := i + 1
		for end < len(msgs) && msgs[end].Role == ai.RoleToolResult {
			end++
		}
		for _, b := range msgs[i].Content {
			if b.Type != ai.BlockToolCall || b.ToolCallID == "" {
				continue
			}
			found := false
			for _, r := range msgs[i+1 : end] {
				if r.ToolCallID == b.ToolCallID {
					found = true
					break
				}
			}
			if !found {
				repaired = append(repaired, msgs[start:end]...)
				start = end
				repaired = append(repaired, ai.NewToolResultMessage(b.ToolCallID, b.ToolName, "[Interrupted: no tool result recorded. Check current state before retrying.]", true))
			}
		}
		i = end - 1
	}
	if repaired == nil {
		return msgs
	}
	return append(repaired, msgs[start:]...)
}
