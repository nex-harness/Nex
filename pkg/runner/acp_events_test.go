package runner

import (
	"encoding/json"
	"testing"

	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
)

func collectACPEvents() (*acpEvents, *[]agent.Event) {
	var evs []agent.Event
	a := newACPEvents(func(ev agent.Event) { evs = append(evs, ev) })
	return a, &evs
}

func updateParams(t *testing.T, v map[string]any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	return raw
}

func chunkUpdate(t *testing.T, kind, text, messageID string) json.RawMessage {
	t.Helper()
	u := map[string]any{
		"sessionId": "sess-1",
		"update": map[string]any{
			"sessionUpdate": kind,
			"content":       map[string]any{"type": "text", "text": text},
		},
	}
	if messageID != "" {
		u["update"].(map[string]any)["messageId"] = messageID
	}
	return updateParams(t, u)
}

func TestACPEventsTextChunks(t *testing.T) {
	a, evs := collectACPEvents()
	a.update(chunkUpdate(t, "agent_message_chunk", "po", "m1"))
	a.update(chunkUpdate(t, "agent_message_chunk", "ng", "m1"))
	msg := a.finish()

	if len(*evs) != 4 {
		t.Fatalf("expected 4 events, got %d: %+v", len(*evs), *evs)
	}
	if (*evs)[0].Type != agent.EventMessageStart {
		t.Fatalf("event[0] = %v, want message_start", (*evs)[0].Type)
	}
	for i, want := range []string{"po", "ng"} {
		ev := (*evs)[i+1]
		if ev.Type != agent.EventMessageUpdate || ev.DeltaKind != "text" || ev.Delta != want {
			t.Fatalf("event[%d] = %+v, want text update %q", i+1, ev, want)
		}
	}
	end := (*evs)[3]
	if end.Type != agent.EventMessageEnd || end.Message == nil {
		t.Fatalf("event[3] = %+v, want message_end with message", end)
	}
	if end.Message.Role != ai.RoleAssistant {
		t.Fatalf("role = %v, want assistant", end.Message.Role)
	}
	if got := end.Message.PlainText(); got != "pong" {
		t.Fatalf("message text = %q, want pong", got)
	}
	if msg == nil || msg.PlainText() != "pong" || msg.Role != ai.RoleAssistant {
		t.Fatalf("finish() = %+v, want assistant pong", msg)
	}
}

func TestACPEventsThoughtAndMessageIDSplit(t *testing.T) {
	a, evs := collectACPEvents()
	a.update(chunkUpdate(t, "agent_thought_chunk", "think", "m1"))
	a.update(chunkUpdate(t, "agent_message_chunk", "answer", "m1"))
	a.update(chunkUpdate(t, "agent_message_chunk", "next", "m2"))
	a.finish()

	var ends []*ai.Message
	for _, ev := range *evs {
		if ev.Type == agent.EventMessageEnd {
			ends = append(ends, ev.Message)
		}
	}
	if len(ends) != 2 {
		t.Fatalf("expected 2 message_end events, got %d", len(ends))
	}
	if len(ends[0].Content) != 2 {
		t.Fatalf("segment 1 blocks = %+v, want thinking+text", ends[0].Content)
	}
	if ends[0].Content[0].Type != ai.BlockThinking || ends[0].Content[0].Thinking != "think" {
		t.Fatalf("segment 1 block0 = %+v, want thinking block", ends[0].Content[0])
	}
	if ends[0].Content[1].Type != ai.BlockText || ends[0].Content[1].Text != "answer" {
		t.Fatalf("segment 1 block1 = %+v, want text block", ends[0].Content[1])
	}
	if len(ends[1].Content) != 1 || ends[1].Content[0].Text != "next" {
		t.Fatalf("segment 2 = %+v, want text 'next'", ends[1].Content)
	}
	// Thought chunk must use DeltaKind "thinking".
	var sawThinking bool
	for _, ev := range *evs {
		if ev.Type == agent.EventMessageUpdate && ev.DeltaKind == "thinking" && ev.Delta == "think" {
			sawThinking = true
		}
	}
	if !sawThinking {
		t.Fatal("missing thinking delta update")
	}
}

func TestACPEventsToolCallLifecycle(t *testing.T) {
	a, evs := collectACPEvents()
	a.update(chunkUpdate(t, "agent_message_chunk", "before", "m1"))
	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-1",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "call-1",
			"name":          "read",
			"kind":          "read",
			"status":        "pending",
			"rawInput":      json.RawMessage(`{"file_path":"a.go"}`),
		},
	}))
	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-1",
		"update": map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "call-1",
			"status":        "in_progress",
			"content": []any{
				map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "partial"}},
			},
		},
	}))
	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-1",
		"update": map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "call-1",
			"status":        "completed",
			"content": []any{
				map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "final output"}},
				map[string]any{"type": "diff", "path": "a.go", "oldText": "old", "newText": "new"},
			},
		},
	}))
	// Duplicate terminal update must be ignored.
	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-1",
		"update": map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "call-1",
			"status":        "completed",
			"content": []any{
				map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "final output"}},
				map[string]any{"type": "diff", "path": "a.go", "oldText": "old", "newText": "new"},
			},
		},
	}))
	a.update(chunkUpdate(t, "agent_message_chunk", "after", "m2"))
	msg := a.finish()

	var seq []agent.EventType
	for _, ev := range *evs {
		seq = append(seq, ev.Type)
	}
	want := []agent.EventType{
		agent.EventMessageStart,
		agent.EventMessageUpdate,
		agent.EventMessageEnd, // flush of "before" segment
		agent.EventMessageStart,
		agent.EventMessageEnd, // tool call block
		agent.EventToolExecutionStart,
		agent.EventToolExecutionUpdate,
		agent.EventToolExecutionEnd,
		agent.EventMessageStart,
		agent.EventMessageUpdate,
		agent.EventMessageEnd,
	}
	if len(seq) != len(want) {
		t.Fatalf("event sequence = %v, want %v", seq, want)
	}
	for i := range want {
		if seq[i] != want[i] {
			t.Fatalf("event[%d] = %v, want %v (seq=%v)", i, seq[i], want[i], seq)
		}
	}

	// Tool call message_end must carry a tool_call block.
	toolMsg := (*evs)[4].Message
	if toolMsg == nil || len(toolMsg.Content) != 1 || toolMsg.Content[0].Type != ai.BlockToolCall {
		t.Fatalf("tool message_end = %+v, want single tool_call block", toolMsg)
	}
	block := toolMsg.Content[0]
	if block.ToolCallID != "call-1" || block.ToolName != "read" {
		t.Fatalf("tool block = %+v, want call-1/read", block)
	}
	if string(block.Arguments) != `{"file_path":"a.go"}` {
		t.Fatalf("tool args = %s", block.Arguments)
	}

	start := (*evs)[5]
	if start.ToolCallID != "call-1" || start.ToolName != "read" || string(start.ToolArgs) != `{"file_path":"a.go"}` {
		t.Fatalf("tool start = %+v", start)
	}

	upd := (*evs)[6]
	if upd.ToolResult == nil || upd.ToolResult.Output != "partial" {
		t.Fatalf("tool update result = %+v, want partial output", upd.ToolResult)
	}

	end := (*evs)[7]
	if end.ToolResult == nil {
		t.Fatal("tool end missing result")
	}
	// Content array fully replaces previous output.
	if end.ToolResult.Output != "final output" {
		t.Fatalf("tool end output = %q, want 'final output'", end.ToolResult.Output)
	}
	if end.ToolResult.IsError {
		t.Fatal("completed tool must not be an error")
	}
	if end.ToolResult.Diff == "" {
		t.Fatal("expected diff on tool result")
	}

	if msg == nil {
		t.Fatal("finish() returned nil")
	}
	var toolBlocks int
	for _, b := range msg.Content {
		if b.Type == ai.BlockToolCall {
			toolBlocks++
		}
	}
	if toolBlocks != 1 {
		t.Fatalf("final message tool blocks = %d, want 1", toolBlocks)
	}
	if msg.PlainText() != "beforeafter" {
		t.Fatalf("final message text = %q, want beforeafter", msg.PlainText())
	}
}

func TestACPEventsToolFailed(t *testing.T) {
	a, evs := collectACPEvents()
	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-1",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "call-2",
			"title":         "bash",
			"status":        "pending",
		},
	}))
	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-1",
		"update": map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "call-2",
			"status":        "failed",
			"content": []any{
				map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "boom"}},
			},
		},
	}))
	a.finish()

	var end *agent.Event
	for i := range *evs {
		if (*evs)[i].Type == agent.EventToolExecutionEnd {
			end = &(*evs)[i]
		}
	}
	if end == nil || end.ToolResult == nil {
		t.Fatal("missing tool_execution_end")
	}
	if !end.ToolResult.IsError || end.ToolResult.Output != "boom" {
		t.Fatalf("failed tool result = %+v, want IsError with 'boom'", end.ToolResult)
	}
	if end.ToolName != "bash" {
		t.Fatalf("tool name = %q, want bash (from title)", end.ToolName)
	}
}

func TestACPEventsFinishClosesDanglingTool(t *testing.T) {
	a, evs := collectACPEvents()
	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-1",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "call-3",
			"name":          "grep",
			"status":        "in_progress",
		},
	}))
	a.finish()

	var ends int
	for _, ev := range *evs {
		if ev.Type == agent.EventToolExecutionEnd {
			ends++
		}
	}
	if ends != 1 {
		t.Fatalf("tool_execution_end count = %d, want 1", ends)
	}
}

func TestACPEventsIgnoresUserAndUnknownUpdates(t *testing.T) {
	a, evs := collectACPEvents()
	a.update(chunkUpdate(t, "user_message_chunk", "hello", "u1"))
	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-1",
		"update":    map[string]any{"sessionUpdate": "available_commands_update"},
	}))
	a.update(json.RawMessage(`{"sessionId":`))
	if msg := a.finish(); msg != nil {
		t.Fatalf("finish() = %+v, want nil", msg)
	}
	if len(*evs) != 0 {
		t.Fatalf("expected no events, got %+v", *evs)
	}
}
