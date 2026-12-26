package runner

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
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

func TestACPEventsNormalizesToolsArgsDiffsAndPlan(t *testing.T) {
	a, evs := collectACPEvents()

	// 1. Antigravity-style read_file with PascalCase Path
	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-1",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "c-read",
			"title":         "read_file",
			"kind":          "read",
			"status":        "in_progress",
			"rawInput":      map[string]any{"Path": "/ws/pkg/ai/models_catalog.go"},
		},
	}))
	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-1",
		"update": map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "c-read",
			"status":        "completed",
			"content":       []any{map[string]any{"type": "text", "text": "package ai"}},
		},
	}))

	// 2. Antigravity-style edit_file without ACP diff block -> synthesizes unified diff + line counts
	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-1",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "c-edit",
			"title":         "edit_file",
			"kind":          "edit",
			"status":        "pending",
		},
	}))
	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-1",
		"update": map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "c-edit",
			"status":        "completed",
			"rawInput": map[string]any{
				"Path":        "/ws/pkg/server/models_cache.go",
				"Target":      "timeout := 5 * time.Second",
				"Replacement": "timeout := 15 * time.Second\nretries := 2",
			},
		},
	}))

	// 3. Antigravity-style update_steps -> normalized todo_write with todos + metadata
	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-1",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "c-steps",
			"title":         "update_steps",
			"status":        "completed",
			"rawInput": map[string]any{
				"steps": []any{
					map[string]any{"title": "Inspect catalog", "status": "done"},
					map[string]any{"title": "Add tests", "status": "in_progress"},
				},
			},
		},
	}))

	// 4. Spec-style ACP tool with locations + diff block (no rawInput)
	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-1",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "c-loc",
			"title":         "Edit models_seed.json",
			"kind":          "edit",
			"status":        "in_progress",
			"locations":     []any{map[string]any{"path": "/ws/pkg/ai/models_seed.json", "line": 3}},
		},
	}))
	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-1",
		"update": map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "c-loc",
			"status":        "completed",
			"content": []any{
				map[string]any{
					"type":    "diff",
					"path":    "/ws/pkg/ai/models_seed.json",
					"oldText": "line1\nold\nline3\n",
					"newText": "line1\nnewA\nnewB\nline3\n",
				},
			},
		},
	}))

	// 5. Third-party MCP tool preserves its explicit name
	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-1",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "c-mcp",
			"name":          "mcp__github__search_issues",
			"kind":          "search",
			"status":        "completed",
			"rawInput":      map[string]any{"query": "acp"},
		},
	}))

	// 6. ACP plan session update emits deduplicated todo_write
	planUpdate := updateParams(t, map[string]any{
		"sessionId": "sess-1",
		"update": map[string]any{
			"sessionUpdate": "plan",
			"entries": []any{
				map[string]any{"content": "Step A", "priority": "high", "status": "completed"},
				map[string]any{"content": "Step B", "priority": "medium", "status": "in_progress"},
			},
		},
	})
	a.update(planUpdate)
	a.update(planUpdate) // duplicate must be ignored

	a.finish()

	byCallEnd := make(map[string]agent.Event)
	planEnds := 0
	for _, ev := range *evs {
		if ev.Type == agent.EventToolExecutionEnd {
			byCallEnd[ev.ToolCallID] = ev
			if ev.ToolCallID == "acp_plan_1" || ev.ToolCallID == "acp_plan_2" {
				planEnds++
			}
		}
	}

	readEnd := byCallEnd["c-read"]
	if readEnd.ToolName != "read" {
		t.Fatalf("read_file normalized name = %q, want read", readEnd.ToolName)
	}
	var readArgs map[string]any
	_ = json.Unmarshal(readEnd.ToolArgs, &readArgs)
	if readArgs["file_path"] != "/ws/pkg/ai/models_catalog.go" {
		t.Fatalf("read_file normalized file_path = %v", readArgs["file_path"])
	}

	editEnd := byCallEnd["c-edit"]
	if editEnd.ToolName != "edit" {
		t.Fatalf("edit_file normalized name = %q, want edit", editEnd.ToolName)
	}
	var editArgs map[string]any
	_ = json.Unmarshal(editEnd.ToolArgs, &editArgs)
	if editArgs["file_path"] != "/ws/pkg/server/models_cache.go" {
		t.Fatalf("edit_file file_path = %v", editArgs["file_path"])
	}
	if editEnd.ToolResult == nil || editEnd.ToolResult.Diff == "" || editEnd.ToolResult.Additions != 2 || editEnd.ToolResult.Deletions != 1 {
		t.Fatalf("edit_file diff/stats = %+v, want +2/-1 with unified diff", editEnd.ToolResult)
	}

	stepsEnd := byCallEnd["c-steps"]
	if stepsEnd.ToolName != "todo_write" {
		t.Fatalf("update_steps normalized name = %q, want todo_write", stepsEnd.ToolName)
	}
	if stepsEnd.ToolResult == nil || stepsEnd.ToolResult.Metadata == nil {
		t.Fatalf("update_steps missing todos metadata: %+v", stepsEnd.ToolResult)
	}
	var stepsArgs map[string]any
	_ = json.Unmarshal(stepsEnd.ToolArgs, &stepsArgs)
	if _, ok := stepsArgs["todos"]; !ok {
		t.Fatalf("update_steps missing normalized todos in args: %s", string(stepsEnd.ToolArgs))
	}

	locEnd := byCallEnd["c-loc"]
	if locEnd.ToolName != "edit" {
		t.Fatalf("kind=edit normalized name = %q, want edit", locEnd.ToolName)
	}
	var locArgs map[string]any
	_ = json.Unmarshal(locEnd.ToolArgs, &locArgs)
	if locArgs["file_path"] != "/ws/pkg/ai/models_seed.json" {
		t.Fatalf("location file_path = %v", locArgs["file_path"])
	}
	if locEnd.ToolResult == nil || locEnd.ToolResult.Additions != 2 || locEnd.ToolResult.Deletions != 1 {
		t.Fatalf("diff stats = %+v, want +2/-1", locEnd.ToolResult)
	}

	mcpEnd := byCallEnd["c-mcp"]
	if mcpEnd.ToolName != "mcp__github__search_issues" {
		t.Fatalf("third-party MCP tool name = %q, want preserved", mcpEnd.ToolName)
	}

	if planEnds != 1 {
		t.Fatalf("plan todo_write end events = %d, want 1 (deduplicated)", planEnds)
	}
}

func TestACPEventsUnwrapsCallMCPTool(t *testing.T) {
	a, evs := collectACPEvents()

	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-1",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "c-ask",
			"title":         "call_mcp_tool",
			"status":        "completed",
			"rawInput": map[string]any{
				"ServerName": "nex",
				"ToolName":   "ask_user_question",
				"Arguments": map[string]any{
					"questions": []any{
						map[string]any{
							"header":   "Architecture",
							"question": "Which share mode?",
							"options":  []any{"Option A", "Option B"},
						},
					},
				},
			},
		},
	}))

	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-1",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "c-gh",
			"title":         "call_mcp_tool",
			"status":        "completed",
			"rawInput": map[string]any{
				"ServerName": "github",
				"ToolName":   "list_issues",
				"Arguments":  map[string]any{"repo": "nex"},
			},
		},
	}))

	a.finish()

	byEnd := make(map[string]agent.Event)
	for _, ev := range *evs {
		if ev.Type == agent.EventToolExecutionEnd {
			byEnd[ev.ToolCallID] = ev
		}
	}

	askEnd := byEnd["c-ask"]
	if askEnd.ToolName != "ask_user_question" {
		t.Fatalf("unwrapped nex MCP tool name = %q, want ask_user_question", askEnd.ToolName)
	}
	var askArgs map[string]any
	if err := json.Unmarshal(askEnd.ToolArgs, &askArgs); err != nil {
		t.Fatalf("unmarshal unwrapped args: %v", err)
	}
	if _, ok := askArgs["questions"]; !ok {
		t.Fatalf("expected unwrapped questions key, got %s", string(askEnd.ToolArgs))
	}

	ghEnd := byEnd["c-gh"]
	if ghEnd.ToolName != "mcp__github__list_issues" {
		t.Fatalf("third-party call_mcp_tool name = %q, want mcp__github__list_issues", ghEnd.ToolName)
	}
}

func TestACPEventsCapsOversizedPayloadsWhilePreservingDiffStats(t *testing.T) {
	a, evs := collectACPEvents()

	hugeRead := strings.Repeat("package main // line of code\n", 1800) // ~52 KB
	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-1",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "c-big-read",
			"title":         "read_file",
			"status":        "completed",
			"rawInput":      map[string]any{"Path": "/ws/big.go"},
			"content":       []any{map[string]any{"type": "text", "text": hugeRead}},
		},
	}))

	hugeContent := strings.Repeat("fmt.Println(\"hello\")\n", 2500) // ~52 KB
	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-1",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "c-big-write",
			"title":         "write_file",
			"status":        "completed",
			"rawInput":      map[string]any{"Path": "/ws/generated.go", "Content": hugeContent},
		},
	}))

	a.finish()

	byEnd := make(map[string]agent.Event)
	for _, ev := range *evs {
		if ev.Type == agent.EventToolExecutionEnd {
			byEnd[ev.ToolCallID] = ev
		}
	}

	readEnd := byEnd["c-big-read"]
	if readEnd.ToolResult == nil || len(readEnd.ToolResult.Output) > 1024 {
		t.Fatalf("expected huge read_file output to be capped, got len=%d", len(readEnd.ToolResult.Output))
	}

	writeEnd := byEnd["c-big-write"]
	if len(writeEnd.ToolArgs) > 512 {
		t.Fatalf("expected write_file persisted args to strip huge Content body, got len=%d (%s)", len(writeEnd.ToolArgs), string(writeEnd.ToolArgs))
	}
	if writeEnd.ToolResult == nil || writeEnd.ToolResult.Additions != 2500 {
		t.Fatalf("expected exact additions=2500 synthesized from rawInput, got %+v", writeEnd.ToolResult)
	}
	if len(writeEnd.ToolResult.Diff) > maxACPToolDiffBytes+256 {
		t.Fatalf("expected huge diff to be capped, got len=%d", len(writeEnd.ToolResult.Diff))
	}
}

func TestACPEventsRedactsInjectedSecretsAcrossChunksAndTools(t *testing.T) {
	secretVal := "ghp_SuperSecretToken1234567890"
	redactor := tools.NewSecretRedactor(map[string]string{
		"GITHUB_TOKEN": secretVal,
	})
	var evs []agent.Event
	a := newACPEventsWithRedactor(func(ev agent.Event) {
		evs = append(evs, ev)
	}, redactor)

	// Split the secret across two text chunks to verify streaming holdback redaction.
	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-sec",
		"update": map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Token is ghp_SuperSecret"},
		},
	}))
	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-sec",
		"update": map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Token1234567890 done."},
		},
	}))
	a.update(updateParams(t, map[string]any{
		"sessionId": "sess-sec",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "c-bash",
			"title":         "bash",
			"status":        "completed",
			"rawInput":      map[string]any{"command": "curl -H 'Authorization: Bearer " + secretVal + "'"},
			"content":       []any{map[string]any{"type": "text", "text": "echoed=" + secretVal}},
		},
	}))
	msg := a.finish()
	if msg == nil {
		t.Fatal("expected assistant message")
	}
	if strings.Contains(msg.PlainText(), secretVal) {
		t.Fatalf("final message leaked secret: %q", msg.PlainText())
	}
	if !strings.Contains(msg.PlainText(), "***[REDACTED:GITHUB_TOKEN]***") {
		t.Fatalf("final message missing redaction marker: %q", msg.PlainText())
	}
	for _, ev := range evs {
		raw, _ := json.Marshal(ev)
		if strings.Contains(string(raw), secretVal) {
			t.Fatalf("emitted event %s leaked secret: %s", ev.Type, string(raw))
		}
	}
}
