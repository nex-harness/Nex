package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nex-harness/nex/pkg/store"
)

func TestStripClientUnusedEventPayloadsSlimsHistoricalACPBloat(t *testing.T) {
	hugeFile := strings.Repeat("const line = 'example payload content for testing';\n", 1200) // ~62 KB
	hugeDiff := "--- a/ConversationPane.tsx\n+++ b/ConversationPane.tsx\n@@\n" +
		strings.Repeat("-old line\n", 3000) +
		strings.Repeat("+new line\n", 3005)
	hugeOutput := strings.Repeat("stdout log line 1234567890\n", 2000) // ~54 KB

	mustJSON := func(v any) json.RawMessage {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		return b
	}

	readArgs := mustJSON(map[string]any{"Path": "/ws/ConversationPane.tsx"})
	editArgs := mustJSON(map[string]any{
		"Path":        "/ws/ConversationPane.tsx",
		"Target":      hugeFile,
		"Replacement": hugeFile + "\n// edited",
	})
	bashArgs := mustJSON(map[string]any{"CommandLine": "go test ./..."})

	evs := []store.SessionEvent{
		// 1. Legacy ACP read_file with 62 KB output
		{
			Seq:       1,
			EventType: "message_end",
			Payload: mustJSON(map[string]any{
				"type": "message_end",
				"message": map[string]any{
					"role": "assistant",
					"content": []any{
						map[string]any{
							"type":         "tool_call",
							"tool_call_id": "call_read",
							"tool_name":    "read_file",
							"arguments":    string(readArgs),
						},
					},
				},
			}),
		},
		{
			Seq:       2,
			EventType: "tool_execution_start",
			Payload: mustJSON(map[string]any{
				"type":         "tool_execution_start",
				"tool_call_id": "call_read",
				"tool_name":    "read_file",
				"tool_args":    json.RawMessage(readArgs),
			}),
		},
		{
			Seq:       3,
			EventType: "tool_execution_end",
			Payload: mustJSON(map[string]any{
				"type":         "tool_execution_end",
				"tool_call_id": "call_read",
				"tool_name":    "read_file",
				"tool_args":    json.RawMessage(readArgs),
				"tool_result": map[string]any{
					"output":   hugeFile,
					"is_error": false,
				},
			}),
		},
		// 2. Legacy ACP edit_file with 120 KB args + 60 KB diff (missing additions/deletions counters)
		{
			Seq:       4,
			EventType: "message_end",
			Payload: mustJSON(map[string]any{
				"type": "message_end",
				"message": map[string]any{
					"role": "assistant",
					"content": []any{
						map[string]any{
							"type":         "tool_call",
							"tool_call_id": "call_edit",
							"tool_name":    "edit_file",
							"arguments":    string(editArgs),
						},
					},
				},
			}),
		},
		{
			Seq:       5,
			EventType: "tool_execution_start",
			Payload: mustJSON(map[string]any{
				"type":         "tool_execution_start",
				"tool_call_id": "call_edit",
				"tool_name":    "edit_file",
				"tool_args":    json.RawMessage(editArgs),
			}),
		},
		{
			Seq:       6,
			EventType: "tool_execution_end",
			Payload: mustJSON(map[string]any{
				"type":         "tool_execution_end",
				"tool_call_id": "call_edit",
				"tool_name":    "edit_file",
				"tool_args":    json.RawMessage(editArgs),
				"tool_result": map[string]any{
					"output":   "Edited ConversationPane.tsx",
					"diff":     hugeDiff,
					"is_error": false,
				},
			}),
		},
		// 3. Oversized bash output
		{
			Seq:       7,
			EventType: "tool_execution_end",
			Payload: mustJSON(map[string]any{
				"type":         "tool_execution_end",
				"tool_call_id": "call_bash",
				"tool_name":    "run_command",
				"tool_args":    json.RawMessage(bashArgs),
				"tool_result": map[string]any{
					"output":   hugeOutput,
					"is_error": false,
				},
			}),
		},
		// 4. Compaction event still stripped
		{
			Seq:       8,
			EventType: "compaction",
			Payload: mustJSON(map[string]any{
				"type":                "compaction",
				"compacted_messages":  []any{map[string]any{"role": "user", "text": hugeFile}},
				"pruned_tool_results": map[string]string{"x": hugeFile},
				"compaction":          map[string]any{"status": "completed", "after_tokens": 1200},
			}),
		},
	}

	beforeSize := 0
	for _, ev := range evs {
		beforeSize += len(ev.Payload)
	}

	stripClientUnusedEventPayloads(evs)

	afterSize := 0
	for _, ev := range evs {
		afterSize += len(ev.Payload)
	}

	if afterSize >= beforeSize/5 {
		t.Fatalf("expected dramatic slimming: before=%d bytes, after=%d bytes", beforeSize, afterSize)
	}

	// Successful read_file output cleared, duplicate tool_args removed
	var readEnd map[string]any
	if err := json.Unmarshal(evs[2].Payload, &readEnd); err != nil {
		t.Fatalf("unmarshal readEnd: %v", err)
	}
	if _, hasArgs := readEnd["tool_args"]; hasArgs {
		t.Fatalf("expected duplicate tool_args to be removed from readEnd")
	}
	readRes := readEnd["tool_result"].(map[string]any)
	if readRes["output"] != "" {
		t.Fatalf("expected successful read_file output to be cleared, got len=%d", len(readRes["output"].(string)))
	}

	// edit_file preserves exact additions/deletions counters while capping diff and stripping huge body args
	var editEnd map[string]any
	if err := json.Unmarshal(evs[5].Payload, &editEnd); err != nil {
		t.Fatalf("unmarshal editEnd: %v", err)
	}
	editRes := editEnd["tool_result"].(map[string]any)
	if int(editRes["additions"].(float64)) != 3005 || int(editRes["deletions"].(float64)) != 3000 {
		t.Fatalf("expected exact preserved diff stats +3005/-3000, got +%v/-%v", editRes["additions"], editRes["deletions"])
	}
	slimDiff := editRes["diff"].(string)
	if len(slimDiff) > clientMaxToolDiffBytes+256 || !strings.Contains(slimDiff, "diff truncated") {
		t.Fatalf("expected capped diff with notice, got len=%d", len(slimDiff))
	}
	// edit_file message_end keeps Path but drops huge Target/Replacement
	if !strings.Contains(string(evs[3].Payload), "/ws/ConversationPane.tsx") {
		t.Fatalf("expected file path preserved on edit message_end")
	}
	if len(evs[3].Payload) > 1024 {
		t.Fatalf("expected edit message_end body args stripped, got len=%d", len(evs[3].Payload))
	}

	// bash output truncated cleanly
	var bashEnd map[string]any
	_ = json.Unmarshal(evs[6].Payload, &bashEnd)
	bashOut := bashEnd["tool_result"].(map[string]any)["output"].(string)
	if len(bashOut) > clientMaxToolOutputBytes+256 || !strings.Contains(bashOut, "truncated") {
		t.Fatalf("expected capped bash output, got len=%d", len(bashOut))
	}

	// compaction snapshot fields stripped
	if strings.Contains(string(evs[7].Payload), "compacted_messages") || strings.Contains(string(evs[7].Payload), "pruned_tool_results") {
		t.Fatalf("expected compaction snapshot fields stripped")
	}
}

func TestStripClientUnusedEventPayloads_PreservesLargePlanMarkdown(t *testing.T) {
	longPlan := "## Plan\n" + strings.Repeat("- Step details with file_path:123 references\n", 600) // ~27 KB > 16 KB default
	planArgs, err := json.Marshal(map[string]any{
		"title":         "Large Architecture Plan",
		"plan_markdown": longPlan,
	})
	if err != nil {
		t.Fatalf("marshal planArgs: %v", err)
	}
	payload, err := json.Marshal(map[string]any{
		"tool_call_id": "tc_plan_big",
		"tool_name":    "exit_plan_mode",
		"tool_args":    json.RawMessage(planArgs),
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	evs := []store.SessionEvent{
		{
			Seq:       1,
			EventType: "tool_execution_start",
			Payload:   payload,
		},
	}

	stripClientUnusedEventPayloads(evs)

	var start map[string]any
	if err := json.Unmarshal(evs[0].Payload, &start); err != nil {
		t.Fatalf("unmarshal start: %v", err)
	}
	argsMap := start["tool_args"].(map[string]any)
	gotPlan, _ := argsMap["plan_markdown"].(string)
	if gotPlan != longPlan {
		t.Fatalf("expected full %d-byte plan_markdown preserved, got len=%d", len(longPlan), len(gotPlan))
	}
}
