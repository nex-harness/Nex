package tools

import (
	"encoding/json"
	"testing"
)

// Read-only tools that mutate shared state (UI prompt slot, memory store) must opt out of
// parallel batching, while pure read-only tools stay parallel-safe.
func TestStatefulReadOnlyToolsOptOutOfParallelBatching(t *testing.T) {
	serial := []Tool{
		NewAskUserQuestionTool(nil),
		NewMemorySaveTool(nil, ""),
		NewMemoryDeleteTool(nil),
	}
	for _, tl := range serial {
		p, ok := tl.(interface{ ParallelSafe() bool })
		if !ok || p.ParallelSafe() {
			t.Fatalf("%s must declare ParallelSafe() == false", tl.Name())
		}
		if !tl.IsReadOnly(json.RawMessage(`{}`)) {
			t.Fatalf("%s is expected to stay read-only for permission purposes", tl.Name())
		}
	}

	parallel := []Tool{
		NewReadTool(),
		NewGlobTool(),
		NewGrepTool(),
		NewMemoryListTool(nil, ""),
		NewMemoryReadTool(nil, ""),
	}
	for _, tl := range parallel {
		if p, ok := tl.(interface{ ParallelSafe() bool }); ok && !p.ParallelSafe() {
			t.Fatalf("%s should stay parallel-safe", tl.Name())
		}
		if !tl.IsReadOnly(json.RawMessage(`{}`)) {
			t.Fatalf("%s is expected to be read-only", tl.Name())
		}
	}
}
