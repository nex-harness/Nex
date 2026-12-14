package agent

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
)

type testTurnEndHooks struct {
	mu          sync.Mutex
	turnEvents  []TurnEndEvent
	agentEvents []AgentEndEvent
	onTurnEnd   func(ev TurnEndEvent) (TurnEndDecision, error)
}

func (h *testTurnEndHooks) OnContextBuild(_ context.Context, msgs []ai.Message) ([]ai.Message, error) {
	return msgs, nil
}

func (h *testTurnEndHooks) OnToolCall(_ context.Context, _ string, args json.RawMessage) (ToolCallDecision, error) {
	return ToolCallDecision{UpdatedArgs: args}, nil
}

func (h *testTurnEndHooks) OnToolResult(_ context.Context, _ string, _ json.RawMessage, _ tools.Result) (ToolResultMutation, error) {
	return ToolResultMutation{}, nil
}

func (h *testTurnEndHooks) OnTurnEnd(_ context.Context, ev TurnEndEvent) (TurnEndDecision, error) {
	h.mu.Lock()
	h.turnEvents = append(h.turnEvents, ev)
	fn := h.onTurnEnd
	h.mu.Unlock()
	if fn != nil {
		return fn(ev)
	}
	return TurnEndDecision{}, nil
}

func (h *testTurnEndHooks) OnAgentEnd(_ context.Context, ev AgentEndEvent) error {
	h.mu.Lock()
	h.agentEvents = append(h.agentEvents, ev)
	h.mu.Unlock()
	return nil
}

func TestTurnEndHookAutoContinueOnIdleTimeoutNoData(t *testing.T) {
	prov := &streamTimeoutMockProvider{
		handler: func(callIdx int, ctx context.Context, ch chan<- ai.StreamEvent) {
			if callIdx == 0 {
				<-ctx.Done()
				ch <- ai.StreamEvent{Type: ai.StreamEventError, Err: ctx.Err()}
				return
			}
			msg := &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("recovered after timeout")}}
			ch <- ai.StreamEvent{Type: ai.StreamEventTextDelta, TextDelta: "recovered after timeout"}
			ch <- ai.StreamEvent{Type: ai.StreamEventDone, Message: msg, StopReason: ai.StopReasonEndTurn}
		},
	}

	hooks := &testTurnEndHooks{
		onTurnEnd: func(ev TurnEndEvent) (TurnEndDecision, error) {
			if ev.IsIdleTimeout && ev.WillStop && ev.AutoContinueCount == 0 {
				return TurnEndDecision{Continue: true, DelayMs: 5}, nil
			}
			return TurnEndDecision{}, nil
		},
	}

	loop := NewLoop(LoopConfig{
		SessionID:         "sess_hook_idle",
		Model:             "claude-sonnet-4-5",
		Provider:          prov,
		MaxRetries:        -1, // disable built-in retries so TurnEndHook handles recovery
		StreamIdleTimeout: 30 * time.Millisecond,
		Hooks:             hooks,
	}, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	msg, err := loop.Run(ctx, userMsgPtr("hello"))
	if err != nil {
		t.Fatalf("expected hook auto-continue to recover, got err=%v", err)
	}
	if prov.CallCount() != 2 {
		t.Fatalf("expected 2 provider calls, got %d", prov.CallCount())
	}
	if msg == nil || msg.PlainText() != "recovered after timeout" {
		t.Fatalf("unexpected final message: %+v", msg)
	}
	if len(hooks.turnEvents) != 2 || !hooks.turnEvents[0].IsIdleTimeout || hooks.turnEvents[1].AutoContinueCount != 1 {
		t.Fatalf("unexpected turn events: %+v", hooks.turnEvents)
	}
	if len(hooks.agentEvents) != 1 || hooks.agentEvents[0].AutoContinueCount != 1 || hooks.agentEvents[0].Error != "" {
		t.Fatalf("unexpected agent events: %+v", hooks.agentEvents)
	}
}

func TestTurnEndHookAutoContinueMidStreamPreservesPartialText(t *testing.T) {
	prov := &streamTimeoutMockProvider{
		handler: func(callIdx int, _ context.Context, ch chan<- ai.StreamEvent) {
			if callIdx == 0 {
				ch <- ai.StreamEvent{Type: ai.StreamEventTextDelta, TextDelta: "Part 1 "}
				ch <- ai.StreamEvent{Type: ai.StreamEventError, Err: errors.New("unexpected eof")}
				return
			}
			msg := &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("Part 2")}}
			ch <- ai.StreamEvent{Type: ai.StreamEventTextDelta, TextDelta: "Part 2"}
			ch <- ai.StreamEvent{Type: ai.StreamEventDone, Message: msg, StopReason: ai.StopReasonEndTurn}
		},
	}

	hooks := &testTurnEndHooks{
		onTurnEnd: func(ev TurnEndEvent) (TurnEndDecision, error) {
			if ev.StopReason == ai.StopReasonError && ev.IncompleteStream && ev.AutoContinueCount == 0 {
				return TurnEndDecision{Continue: true, Message: "Continue from Part 1"}, nil
			}
			return TurnEndDecision{}, nil
		},
	}

	loop := NewLoop(LoopConfig{
		SessionID:  "sess_hook_midstream",
		Model:      "claude-sonnet-4-5",
		Provider:   prov,
		MaxRetries: 3, // emittedAnyDelta=true skips built-in retry
		Hooks:      hooks,
	}, nil)

	msg, err := loop.Run(context.Background(), userMsgPtr("write story"))
	if err != nil {
		t.Fatalf("expected recovery, got err=%v", err)
	}
	if msg == nil || msg.PlainText() != "Part 2" {
		t.Fatalf("unexpected final message: %+v", msg)
	}
	history := loop.Messages()
	// Expected: user ("write story"), assistant ("Part 1"), user ("Continue from Part 1"), assistant ("Part 2")
	if len(history) != 4 || history[1].PlainText() != "Part 1" || history[2].PlainText() != "Continue from Part 1" {
		t.Fatalf("unexpected message history: %+v", history)
	}
}

func TestTurnEndHookAutoContinueOnEmptyResponse(t *testing.T) {
	prov := &streamTimeoutMockProvider{
		handler: func(callIdx int, _ context.Context, ch chan<- ai.StreamEvent) {
			if callIdx == 0 {
				msg := &ai.Message{Role: ai.RoleAssistant}
				ch <- ai.StreamEvent{Type: ai.StreamEventDone, Message: msg, StopReason: ai.StopReasonEndTurn}
				return
			}
			msg := &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("actual answer")}}
			ch <- ai.StreamEvent{Type: ai.StreamEventDone, Message: msg, StopReason: ai.StopReasonEndTurn}
		},
	}

	hooks := &testTurnEndHooks{
		onTurnEnd: func(ev TurnEndEvent) (TurnEndDecision, error) {
			if ev.IsEmpty && ev.WillStop && ev.AutoContinueCount == 0 {
				return TurnEndDecision{Continue: true, Message: "Please answer."}, nil
			}
			return TurnEndDecision{}, nil
		},
	}

	loop := NewLoop(LoopConfig{
		SessionID: "sess_hook_empty",
		Model:     "claude-sonnet-4-5",
		Provider:  prov,
		Hooks:     hooks,
	}, nil)

	msg, err := loop.Run(context.Background(), userMsgPtr("hi"))
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if msg == nil || msg.PlainText() != "actual answer" {
		t.Fatalf("unexpected msg: %+v", msg)
	}
	if len(hooks.turnEvents) != 2 || !hooks.turnEvents[0].IsEmpty {
		t.Fatalf("expected first turn IsEmpty=true, got %+v", hooks.turnEvents)
	}
}

func TestTurnEndHookAutoContinueOnMaxTokens(t *testing.T) {
	prov := &streamTimeoutMockProvider{
		handler: func(callIdx int, _ context.Context, ch chan<- ai.StreamEvent) {
			if callIdx == 0 {
				msg := &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("halfway")}}
				ch <- ai.StreamEvent{Type: ai.StreamEventDone, Message: msg, StopReason: ai.StopReasonMaxTokens}
				return
			}
			msg := &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("done")}}
			ch <- ai.StreamEvent{Type: ai.StreamEventDone, Message: msg, StopReason: ai.StopReasonEndTurn}
		},
	}

	hooks := &testTurnEndHooks{
		onTurnEnd: func(ev TurnEndEvent) (TurnEndDecision, error) {
			if ev.StopReason == ai.StopReasonMaxTokens && ev.WillStop {
				return TurnEndDecision{Continue: true}, nil
			}
			return TurnEndDecision{}, nil
		},
	}

	loop := NewLoop(LoopConfig{
		SessionID: "sess_hook_max_tokens",
		Model:     "claude-sonnet-4-5",
		Provider:  prov,
		Hooks:     hooks,
	}, nil)

	msg, err := loop.Run(context.Background(), userMsgPtr("generate"))
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if msg == nil || msg.PlainText() != "done" || prov.CallCount() != 2 {
		t.Fatalf("unexpected result msg=%+v calls=%d", msg, prov.CallCount())
	}
}

func TestTurnEndHookNeverAutoContinuesWhenAborted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())

	prov := &streamTimeoutMockProvider{
		handler: func(_ int, _ context.Context, ch chan<- ai.StreamEvent) {
			cancel()
			ch <- ai.StreamEvent{Type: ai.StreamEventError, Err: context.Canceled}
		},
	}

	hooks := &testTurnEndHooks{
		onTurnEnd: func(_ TurnEndEvent) (TurnEndDecision, error) {
			return TurnEndDecision{Continue: true, Message: "should not run"}, nil
		},
	}

	loop := NewLoop(LoopConfig{
		SessionID:  "sess_hook_aborted",
		Model:      "claude-sonnet-4-5",
		Provider:   prov,
		MaxRetries: -1,
		Hooks:      hooks,
	}, nil)

	_, err := loop.Run(ctx, userMsgPtr("abort me"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if prov.CallCount() != 1 {
		t.Fatalf("expected only 1 provider call on abort, got %d", prov.CallCount())
	}
	if len(hooks.agentEvents) != 1 || !hooks.agentEvents[0].Aborted {
		t.Fatalf("expected agent_end Aborted=true, got %+v", hooks.agentEvents)
	}
}

func TestTurnEndHookRespectsAutoContinueSafetyCap(t *testing.T) {
	prov := &streamTimeoutMockProvider{
		handler: func(_ int, _ context.Context, ch chan<- ai.StreamEvent) {
			msg := &ai.Message{Role: ai.RoleAssistant}
			ch <- ai.StreamEvent{Type: ai.StreamEventDone, Message: msg, StopReason: ai.StopReasonEndTurn}
		},
	}

	hooks := &testTurnEndHooks{
		onTurnEnd: func(_ TurnEndEvent) (TurnEndDecision, error) {
			return TurnEndDecision{Continue: true, Message: "keep going"}, nil
		},
	}

	loop := NewLoop(LoopConfig{
		SessionID: "sess_hook_cap",
		Model:     "claude-sonnet-4-5",
		Provider:  prov,
		Hooks:     hooks,
	}, nil)

	_, err := loop.Run(context.Background(), userMsgPtr("loop"))
	if err != nil {
		t.Fatalf("expected clean exit at cap, got err=%v", err)
	}
	wantCalls := maxHookAutoContinues + 1
	if prov.CallCount() != wantCalls {
		t.Fatalf("expected %d provider calls (1 + %d safety cap), got %d", wantCalls, maxHookAutoContinues, prov.CallCount())
	}
	if len(hooks.agentEvents) != 1 || hooks.agentEvents[0].AutoContinueCount != maxHookAutoContinues {
		t.Fatalf("unexpected agentEvents: %+v", hooks.agentEvents)
	}
	if hooks.agentEvents[0].StopReason != ai.StopReasonEndTurn {
		t.Fatalf("expected StopReasonEndTurn, got %q", hooks.agentEvents[0].StopReason)
	}
}

func TestTurnEndHookEmitsUIStatusUpdatedOnContinue(t *testing.T) {
	var calls int
	prov := &streamTimeoutMockProvider{
		handler: func(_ int, _ context.Context, ch chan<- ai.StreamEvent) {
			calls++
			if calls == 1 {
				ch <- ai.StreamEvent{Type: ai.StreamEventDone, Message: &ai.Message{Role: ai.RoleAssistant}, StopReason: ai.StopReasonEndTurn}
				return
			}
			ch <- ai.StreamEvent{Type: ai.StreamEventTextDelta, TextDelta: "done"}
			ch <- ai.StreamEvent{
				Type:       ai.StreamEventDone,
				Message:    &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("done")}},
				StopReason: ai.StopReasonEndTurn,
			}
		},
	}

	hooks := &testTurnEndHooks{
		onTurnEnd: func(ev TurnEndEvent) (TurnEndDecision, error) {
			if ev.AutoContinueCount == 0 && ev.IsEmpty {
				return TurnEndDecision{Continue: true, Message: "continue"}, nil
			}
			return TurnEndDecision{}, nil
		},
	}

	var statusBadges []Event
	loop := NewLoop(LoopConfig{
		SessionID: "sess_hook_badge",
		Model:     "claude-sonnet-4-5",
		Provider:  prov,
		Hooks:     hooks,
		OnEvent: func(ev Event) {
			if ev.Type == EventUIStatusUpdated {
				statusBadges = append(statusBadges, ev)
			}
		},
	}, nil)

	if _, err := loop.Run(context.Background(), userMsgPtr("go")); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if len(statusBadges) < 2 ||
		statusBadges[0].UIStatusKey != "hook_continue" || statusBadges[0].UIStatusBadge != "" ||
		statusBadges[1].UIStatusKey != "hook_continue" || statusBadges[1].UIStatusBadge != "#1" {
		t.Fatalf("expected initial hook_continue reset followed by #1 UI status event, got %+v", statusBadges)
	}
}

func TestAgentStartHookResetsAutoContinueBudgetAcrossManualRuns(t *testing.T) {
	calls := 0
	prov := &streamTimeoutMockProvider{
		handler: func(_ int, _ context.Context, ch chan<- ai.StreamEvent) {
			calls++
			// Fail on first turn of each run, succeed on the retry turn.
			if calls%2 == 1 {
				ch <- ai.StreamEvent{Type: ai.StreamEventDone, Message: &ai.Message{Role: ai.RoleAssistant}, StopReason: ai.StopReasonEndTurn}
				return
			}
			ch <- ai.StreamEvent{Type: ai.StreamEventTextDelta, TextDelta: "recovered"}
			ch <- ai.StreamEvent{
				Type:       ai.StreamEventDone,
				Message:    &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("recovered")}},
				StopReason: ai.StopReasonEndTurn,
			}
		},
	}

	startHookCount := 0
	perRunCount := 0
	type startAndTurnHooks struct {
		*testTurnEndHooks
		onStart func(ev AgentStartEvent) error
	}
	// Inline adapter implementing both TurnEndHook and AgentStartHook.
	hooks := &testAgentStartAndTurnHooks{
		testTurnEndHooks: &testTurnEndHooks{
			onTurnEnd: func(ev TurnEndEvent) (TurnEndDecision, error) {
				if ev.IsEmpty && ev.WillStop && perRunCount < 1 {
					perRunCount++
					return TurnEndDecision{Continue: true, Message: "retry once"}, nil
				}
				return TurnEndDecision{}, nil
			},
		},
		onStart: func(_ AgentStartEvent) error {
			startHookCount++
			perRunCount = 0
			return nil
		},
	}
	_ = startAndTurnHooks{}

	loop := NewLoop(LoopConfig{
		SessionID: "sess_hook_reset",
		Model:     "claude-sonnet-4-5",
		Provider:  prov,
		Hooks:     hooks,
	}, nil)

	for run := 1; run <= 2; run++ {
		msg, err := loop.Run(context.Background(), userMsgPtr("continue"))
		if err != nil {
			t.Fatalf("run %d failed: %v", run, err)
		}
		if msg == nil || msg.PlainText() != "recovered" {
			t.Fatalf("run %d expected recovered reply, got %+v", run, msg)
		}
	}
	if startHookCount != 2 {
		t.Fatalf("expected OnAgentStart called twice across 2 manual runs, got %d", startHookCount)
	}
}

type testAgentStartAndTurnHooks struct {
	*testTurnEndHooks
	onStart func(ev AgentStartEvent) error
}

func (h *testAgentStartAndTurnHooks) OnAgentStart(_ context.Context, ev AgentStartEvent) error {
	if h.onStart != nil {
		return h.onStart(ev)
	}
	return nil
}
