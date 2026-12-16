package agent

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
)

// toolTurns builds provider turns that each request the given tool calls.
func toolTurns(calls ...[]ai.ContentBlock) []func(*ai.StreamRequest) []ai.StreamEvent {
	turns := make([]func(*ai.StreamRequest) []ai.StreamEvent, 0, len(calls))
	for _, c := range calls {
		c := c
		turns = append(turns, func(_ *ai.StreamRequest) []ai.StreamEvent {
			return []ai.StreamEvent{{Type: ai.StreamEventDone, Message: &ai.Message{Role: ai.RoleAssistant, Content: c}, StopReason: ai.StopReasonToolUse}}
		})
	}
	return turns
}

// endTurn is a provider turn that answers with plain text so the loop finishes normally.
func endTurn() func(*ai.StreamRequest) []ai.StreamEvent {
	return func(_ *ai.StreamRequest) []ai.StreamEvent {
		return []ai.StreamEvent{{Type: ai.StreamEventDone, Message: &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("done")}}, StopReason: ai.StopReasonEndTurn}}
	}
}

func TestLoopBreakerAbortsIdenticalFailingTool(t *testing.T) {
	same := func() []ai.ContentBlock {
		return []ai.ContentBlock{ai.ToolCallBlock("computer", "computer", json.RawMessage(`{"action":"screenshot"}`))}
	}
	// Plenty of turns: without the breaker the model would loop forever.
	p := &scriptedProvider{turns: toolTurns(same(), same(), same(), same(), same(), same())}
	executions := 0
	tool := &funcTool{name: "computer", readOnly: true, fn: func(_ context.Context, _ json.RawMessage) (tools.Result, error) {
		executions++
		return tools.Result{Output: "NexDisplay.app is not running", IsError: true}, nil
	}}
	l := NewLoop(LoopConfig{Provider: p, PermissionMode: PermissionFullAccess, Tools: []tools.Tool{tool}}, nil)

	msg := ai.NewUserTextMessage("take a screenshot")
	_, err := l.Run(context.Background(), &msg)

	var brk *RepeatToolFailureError
	if !errors.As(err, &brk) {
		t.Fatalf("expected RepeatToolFailureError, got %v", err)
	}
	if brk.ToolName != "computer" || brk.Count != RepeatToolFailureLimit {
		t.Fatalf("breaker details wrong: %+v", brk)
	}
	if executions != RepeatToolFailureLimit {
		t.Fatalf("tool executed %d times, want exactly %d", executions, RepeatToolFailureLimit)
	}
}

func TestLoopBreakerResetsOnDifferentArgs(t *testing.T) {
	a := []ai.ContentBlock{ai.ToolCallBlock("a", "bash", json.RawMessage(`{"command":"ls"}`))}
	b := []ai.ContentBlock{ai.ToolCallBlock("b", "bash", json.RawMessage(`{"command":"ls -la"}`))}
	// a, a (2 in a row), b resets, a, a (2 in a row) → never reaches the limit.
	p := &scriptedProvider{turns: append(toolTurns(a, a, b, a, a), endTurn())}
	executions := 0
	tool := &funcTool{name: "bash", readOnly: true, fn: func(_ context.Context, _ json.RawMessage) (tools.Result, error) {
		executions++
		return tools.Result{Output: "boom", IsError: true}, nil
	}}
	l := NewLoop(LoopConfig{Provider: p, PermissionMode: PermissionFullAccess, Tools: []tools.Tool{tool}}, nil)

	msg := ai.NewUserTextMessage("go")
	_, err := l.Run(context.Background(), &msg)

	var brk *RepeatToolFailureError
	if errors.As(err, &brk) {
		t.Fatalf("breaker must not trip when arguments change: %v", err)
	}
	if executions != 5 {
		t.Fatalf("tool executed %d times, want 5", executions)
	}
}

func TestLoopBreakerResetsOnSuccess(t *testing.T) {
	same := func() []ai.ContentBlock {
		return []ai.ContentBlock{ai.ToolCallBlock("c", "bash", json.RawMessage(`{"command":"ls"}`))}
	}
	// fail, fail, success, fail, fail → the success in the middle resets the streak.
	p := &scriptedProvider{turns: append(toolTurns(same(), same(), same(), same(), same()), endTurn())}
	executions := 0
	tool := &funcTool{name: "bash", readOnly: true, fn: func(_ context.Context, _ json.RawMessage) (tools.Result, error) {
		executions++
		if executions == 3 {
			return tools.Result{Output: "ok"}, nil
		}
		return tools.Result{Output: "boom", IsError: true}, nil
	}}
	l := NewLoop(LoopConfig{Provider: p, PermissionMode: PermissionFullAccess, Tools: []tools.Tool{tool}}, nil)

	msg := ai.NewUserTextMessage("go")
	_, err := l.Run(context.Background(), &msg)

	var brk *RepeatToolFailureError
	if errors.As(err, &brk) {
		t.Fatalf("breaker must not trip across a success: %v", err)
	}
	if executions != 5 {
		t.Fatalf("tool executed %d times, want 5", executions)
	}
}

func TestLoopBreakerCanonicalizesArgs(t *testing.T) {
	// Same call semantics with different key order / whitespace must still trip.
	a := []ai.ContentBlock{ai.ToolCallBlock("a1", "bash", json.RawMessage(`{"command":"ls","timeout":5}`))}
	b := []ai.ContentBlock{ai.ToolCallBlock("a2", "bash", json.RawMessage(`{ "timeout" : 5, "command" : "ls" }`))}
	c := []ai.ContentBlock{ai.ToolCallBlock("a3", "bash", json.RawMessage(`{"command":"ls","timeout":5}`))}
	p := &scriptedProvider{turns: toolTurns(a, b, c, a, a)}
	executions := 0
	tool := &funcTool{name: "bash", readOnly: true, fn: func(context.Context, json.RawMessage) (tools.Result, error) {
		executions++
		return tools.Result{Output: "boom", IsError: true}, nil
	}}
	l := NewLoop(LoopConfig{Provider: p, PermissionMode: PermissionFullAccess, Tools: []tools.Tool{tool}}, nil)

	msg := ai.NewUserTextMessage("go")
	_, err := l.Run(context.Background(), &msg)
	var brk *RepeatToolFailureError
	if !errors.As(err, &brk) {
		t.Fatalf("expected RepeatToolFailureError for canonicalized args, got %v", err)
	}
	if executions != RepeatToolFailureLimit {
		t.Fatalf("executed %d times, want %d", executions, RepeatToolFailureLimit)
	}
}

func TestLoopBreakerCountsParallelBatchOnce(t *testing.T) {
	// Three identical failing calls issued in parallel in a single turn count as one
	// failed attempt, so the breaker trips on the third turn (9 executions), not the first.
	sameBatch := func() []ai.ContentBlock {
		return []ai.ContentBlock{
			ai.ToolCallBlock("p1", "computer", json.RawMessage(`{"action":"screenshot"}`)),
			ai.ToolCallBlock("p2", "computer", json.RawMessage(`{"action":"screenshot"}`)),
			ai.ToolCallBlock("p3", "computer", json.RawMessage(`{"action":"screenshot"}`)),
		}
	}
	p := &scriptedProvider{turns: toolTurns(sameBatch(), sameBatch(), sameBatch(), sameBatch())}
	var executions atomic.Int32
	tool := &funcTool{name: "computer", readOnly: true, fn: func(context.Context, json.RawMessage) (tools.Result, error) {
		executions.Add(1)
		return tools.Result{Output: "NexDisplay.app is not running", IsError: true}, nil
	}}
	l := NewLoop(LoopConfig{Provider: p, PermissionMode: PermissionFullAccess, Tools: []tools.Tool{tool}}, nil)

	msg := ai.NewUserTextMessage("go")
	_, err := l.Run(context.Background(), &msg)
	var brk *RepeatToolFailureError
	if !errors.As(err, &brk) {
		t.Fatalf("expected RepeatToolFailureError, got %v", err)
	}
	if got := int(executions.Load()); got != RepeatToolFailureLimit*3 {
		t.Fatalf("executed %d times, want %d (3 calls over %d turns)", got, RepeatToolFailureLimit*3, RepeatToolFailureLimit)
	}
}

func TestLoopBreakerEmitsTurnEndError(t *testing.T) {
	same := func() []ai.ContentBlock {
		return []ai.ContentBlock{ai.ToolCallBlock("c", "computer", json.RawMessage(`{"action":"screenshot"}`))}
	}
	p := &scriptedProvider{turns: toolTurns(same(), same(), same(), same())}
	tool := &funcTool{name: "computer", readOnly: true, fn: func(context.Context, json.RawMessage) (tools.Result, error) {
		return tools.Result{Output: "NexDisplay.app is not running", IsError: true}, nil
	}}
	var turnEnds []Event
	l := NewLoop(LoopConfig{
		Provider:       p,
		PermissionMode: PermissionFullAccess,
		Tools:          []tools.Tool{tool},
		OnEvent: func(ev Event) {
			if ev.Type == EventTurnEnd {
				turnEnds = append(turnEnds, ev)
			}
		},
	}, nil)

	msg := ai.NewUserTextMessage("go")
	_, err := l.Run(context.Background(), &msg)
	if err == nil {
		t.Fatal("expected error")
	}
	if len(turnEnds) == 0 {
		t.Fatal("no EventTurnEnd emitted")
	}
	last := turnEnds[len(turnEnds)-1]
	if last.Error == "" {
		t.Fatalf("EventTurnEnd missing Error on breaker abort: %+v", last)
	}
}
