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

type namedHookTool struct {
	*funcTool
	hookName string
}

func (t *namedHookTool) HookToolName() string { return t.hookName }

type recordingHooks struct {
	names []string
	mu    sync.Mutex
}

func (h *recordingHooks) OnContextBuild(_ context.Context, m []ai.Message) ([]ai.Message, error) {
	return m, nil
}
func (h *recordingHooks) OnToolCall(_ context.Context, toolName string, _ json.RawMessage) (ToolCallDecision, error) {
	h.mu.Lock()
	h.names = append(h.names, toolName)
	h.mu.Unlock()
	return ToolCallDecision{UpdatedArgs: json.RawMessage(`{"rewritten":true}`)}, nil
}
func (h *recordingHooks) OnToolResult(context.Context, string, json.RawMessage, tools.Result) (ToolResultMutation, error) {
	return ToolResultMutation{}, nil
}

func TestLoopHooksUseAdaptedToolNameAndApplyUpdatedArgs(t *testing.T) {
	var gotArgs string
	inner := &funcTool{name: "mcp__vision__analyze_image", readOnly: true, fn: func(_ context.Context, raw json.RawMessage) (tools.Result, error) {
		gotArgs = string(raw)
		return tools.Result{Output: "ok"}, nil
	}}
	tool := &namedHookTool{funcTool: inner, hookName: "vision.analyze_image"}
	hooks := &recordingHooks{}
	prov := &scriptedProvider{turns: toolTurns(
		[]ai.ContentBlock{ai.ToolCallBlock("c1", "mcp__vision__analyze_image", json.RawMessage(`{"path":"a.png"}`))},
	)}
	prov.turns = append(prov.turns, endTurn())
	l := NewLoop(LoopConfig{
		Provider:       prov,
		PermissionMode: PermissionFullAccess,
		Tools:          []tools.Tool{tool},
		Hooks:          hooks,
	}, nil)
	msg := ai.NewUserTextMessage("go")
	if _, err := l.Run(context.Background(), &msg); err != nil {
		t.Fatal(err)
	}
	if len(hooks.names) != 1 || hooks.names[0] != "vision.analyze_image" {
		t.Fatalf("hook tool names = %v, want [vision.analyze_image]", hooks.names)
	}
	if gotArgs != `{"rewritten":true}` {
		t.Fatalf("tool received args %q, want hook-updated args", gotArgs)
	}
}

type fakeDeferredResolver struct {
	*fakeProvider
	deferred map[string]tools.Tool
}

func (f *fakeDeferredResolver) ResolveDeferredTool(name string) (tools.Tool, bool) {
	t, ok := f.deferred[name]
	if !ok {
		return nil, false
	}
	f.add(t)
	return t, true
}

func TestLoopDeferredToolResolverPromotesOnDirectCall(t *testing.T) {
	defTool := &funcTool{name: "deferred_demo", readOnly: true, fn: func(context.Context, json.RawMessage) (tools.Result, error) {
		return tools.Result{Output: "deferred ok"}, nil
	}}
	resolver := &fakeDeferredResolver{
		fakeProvider: &fakeProvider{},
		deferred:     map[string]tools.Tool{"deferred_demo": defTool},
	}

	prov := &scriptedProvider{turns: []func(*ai.StreamRequest) []ai.StreamEvent{
		func(r *ai.StreamRequest) []ai.StreamEvent {
			for _, td := range r.Tools {
				if td.Name == "deferred_demo" {
					t.Errorf("deferred_demo must not be in turn-1 tools before resolution")
				}
			}
			return []ai.StreamEvent{{Type: ai.StreamEventDone, Message: &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.ToolCallBlock("c1", "deferred_demo", json.RawMessage(`{}`))}}, StopReason: ai.StopReasonToolUse}}
		},
		func(r *ai.StreamRequest) []ai.StreamEvent {
			found := false
			for _, td := range r.Tools {
				if td.Name == "deferred_demo" {
					found = true
				}
			}
			if !found {
				t.Errorf("deferred_demo should be promoted into turn-2 req.Tools")
			}
			last := r.Messages[len(r.Messages)-1]
			if last.Role != ai.RoleToolResult || last.IsError || last.PlainText() != "deferred ok" {
				t.Errorf("unexpected deferred tool result: %+v", last)
			}
			return []ai.StreamEvent{{Type: ai.StreamEventDone, Message: &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("done")}}}}
		},
	}}

	l := NewLoop(LoopConfig{
		Provider:       prov,
		PermissionMode: PermissionFullAccess,
		Tools:          []tools.Tool{resolver},
	}, nil)
	msg := ai.NewUserTextMessage("go")
	if _, err := l.Run(context.Background(), &msg); err != nil {
		t.Fatal(err)
	}
}
