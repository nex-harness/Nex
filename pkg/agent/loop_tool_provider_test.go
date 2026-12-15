package agent

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
)

// fakeProvider is a ToolProvider whose dynamic set can be mutated mid-run.
type fakeProvider struct {
	mu    sync.Mutex
	extra []tools.Tool
}

func (f *fakeProvider) add(t tools.Tool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.extra = append(f.extra, t)
}

func (f *fakeProvider) DynamicTools() []tools.Tool {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]tools.Tool, len(f.extra))
	copy(out, f.extra)
	return out
}

func (f *fakeProvider) Name() string     { return "fake_provider" }
func (f *fakeProvider) Category() string { return "mcp" }
func (f *fakeProvider) IsReadOnly(json.RawMessage) bool {
	return true
}
func (f *fakeProvider) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{Name: "fake_provider", Description: "test provider"}
}
func (f *fakeProvider) Execute(context.Context, string, json.RawMessage, tools.UpdateFunc) (tools.Result, error) {
	return tools.Result{Output: "unused"}, nil
}

// The loop must merge ToolProvider dynamic tools into every request and resolve
// calls to them, even when they are registered mid-run:
//
//	turn 1: model calls static tool "base"
//	mid-run: provider registers mcp__dyn__late_tool
//	turn 2: request includes the dynamic tool; model calls it
//	turn 3: dynamic tool result present and correct
func TestLoopToolProviderDynamicTools(t *testing.T) {
	provider := &fakeProvider{}
	base := &funcTool{name: "base", fn: func(context.Context, json.RawMessage) (tools.Result, error) {
		return tools.Result{Output: "base ok"}, nil
	}}
	dyn := &funcTool{name: "mcp__dyn__late_tool", fn: func(context.Context, json.RawMessage) (tools.Result, error) {
		return tools.Result{Output: "dynamic ok"}, nil
	}}

	prov := &scriptedProvider{turns: []func(*ai.StreamRequest) []ai.StreamEvent{
		func(r *ai.StreamRequest) []ai.StreamEvent {
			// Register the dynamic tool mid-run (before turn-2's request is built).
			provider.add(dyn)
			return []ai.StreamEvent{{Type: ai.StreamEventDone, Message: &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.ToolCallBlock("c1", "base", json.RawMessage(`{}`))}}, StopReason: ai.StopReasonToolUse}}
		},
		func(r *ai.StreamRequest) []ai.StreamEvent {
			found := false
			for _, td := range r.Tools {
				if td.Name == "mcp__dyn__late_tool" {
					found = true
				}
			}
			if !found {
				t.Errorf("turn-2 request missing dynamic tool; tools=%d", len(r.Tools))
			}
			return []ai.StreamEvent{{Type: ai.StreamEventDone, Message: &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.ToolCallBlock("c2", "mcp__dyn__late_tool", json.RawMessage(`{}`))}}, StopReason: ai.StopReasonToolUse}}
		},
		func(r *ai.StreamRequest) []ai.StreamEvent {
			last := r.Messages[len(r.Messages)-1]
			if last.Role != ai.RoleToolResult || last.IsError || last.PlainText() != "dynamic ok" {
				t.Errorf("dynamic tool result wrong: %+v", last)
			}
			return []ai.StreamEvent{{Type: ai.StreamEventDone, Message: &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("done")}}}}
		},
	}}

	l := NewLoop(LoopConfig{
		Provider:       prov,
		PermissionMode: PermissionFullAccess,
		Tools:          []tools.Tool{base, provider},
	}, nil)
	msg := ai.NewUserTextMessage("start")
	if _, err := l.Run(context.Background(), &msg); err != nil {
		t.Fatal(err)
	}
}
