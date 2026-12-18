package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
)

func longGoalHistory() []ai.Message {
	var history []ai.Message
	for i := 0; i < 10; i++ {
		history = append(history, ai.NewUserTextMessage("retain-early-context "+strings.Repeat("x", 1000)), ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("noted")}})
	}
	return history
}

func TestLoopReliabilityPartialCompaction(t *testing.T) {
	p := &scriptedProvider{turns: []func(*ai.StreamRequest) []ai.StreamEvent{func(_ *ai.StreamRequest) []ai.StreamEvent {
		return []ai.StreamEvent{{Type: ai.StreamEventTextDelta, TextDelta: "incomplete-fragment"}, {Type: ai.StreamEventError, Err: errors.New("interrupted mock stream")}}
	}}}
	history := longGoalHistory()
	out, summary, err := CompactMessages(context.Background(), p, "mock", history, "", "sess_compact_test")
	if err == nil && summary == "incomplete-fragment" && len(out) < len(history) {
		t.Fatalf("partial output accepted as summary %q, history %d -> %d", summary, len(history), len(out))
	}
}

func TestLoopReliabilityGoalEvidenceAfterCompaction(t *testing.T) {
	history := longGoalHistory()
	var evidence string
	var compacted, executed bool
	p := &retryScriptedProvider{fn: func(_ int, r *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
		answer := func(s string) <-chan ai.StreamEvent {
			return makeDoneStream(&ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock(s)}})
		}
		if isGoalVerifierCall(r) {
			evidence = r.Messages[0].PlainText()
			return answer(`{"achieved":true,"confidence":"high","summary":"mock"}`), nil
		}
		if strings.Contains(r.SystemPrompt, "conversation compactor") {
			compacted = true
			return answer("short summary"), nil
		}
		if !executed {
			return makeDoneStream(&ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.ToolCallBlock("r1", "probe", json.RawMessage(`{}`))}}), nil
		}
		return answer("final-marker"), nil
	}}
	tool := &funcTool{name: "probe", readOnly: true, fn: func(context.Context, json.RawMessage) (tools.Result, error) {
		executed = true
		return tools.Result{Output: "proof-marker"}, nil
	}}
	loop := NewLoop(LoopConfig{Provider: p, Model: "mock", ContextWindow: 3000, Tools: []tools.Tool{tool}}, history)
	reply, err := RunGoal(context.Background(), loop, "check", ai.NewUserTextMessage("check"), GoalConfig{MaxRounds: 1})
	if err != nil || !compacted || !executed || evidence == "" || reply == nil || reply.PlainText() != "final-marker" {
		t.Fatalf("fixture failed: err=%v compacted=%v executed=%v reply=%v", err, compacted, executed, reply)
	}
	if !strings.Contains(evidence, "proof-marker") || !strings.Contains(evidence, "final-marker") {
		t.Fatalf("history lengths %d -> %d; verifier received %q", len(history), len(loop.Messages()), evidence)
	}
}

func TestLoopReliabilityAbortLeavesPairedResults(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := []ai.ContentBlock{ai.ToolCallBlock("one", "serial", json.RawMessage(`{}`)), ai.ToolCallBlock("two", "serial", json.RawMessage(`{}`))}
	p := &scriptedProvider{turns: []func(*ai.StreamRequest) []ai.StreamEvent{func(_ *ai.StreamRequest) []ai.StreamEvent {
		return []ai.StreamEvent{{Type: ai.StreamEventDone, Message: &ai.Message{Role: ai.RoleAssistant, Content: calls}, StopReason: ai.StopReasonToolUse}}
	}}}
	tool := &funcTool{name: "serial", fn: func(c context.Context, _ json.RawMessage) (tools.Result, error) {
		cancel()
		return tools.Result{}, c.Err()
	}}
	results := map[string]int{}
	l := NewLoop(LoopConfig{Provider: p, PermissionMode: PermissionFullAccess, Tools: []tools.Tool{tool}, OnEvent: func(ev Event) {
		if ev.Type == EventToolExecutionEnd {
			results[ev.ToolCallID]++
		}
	}}, nil)
	msg := ai.NewUserTextMessage("start")
	_, err := l.Run(ctx, &msg)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("fixture cancellation error=%v", err)
	}
	if results["one"] != 1 || results["two"] != 1 {
		t.Fatalf("2 calls, terminal events by ID: %v", results)
	}
}

func TestSummaryRejectsIncompleteStreams(t *testing.T) {
	for _, ev := range []ai.StreamEvent{{Type: ai.StreamEventDone, Incomplete: true}, {Type: ai.StreamEventDone, StopReason: ai.StopReasonMaxTokens}, {Type: ai.StreamEventPing}} {
		ch := make(chan ai.StreamEvent, 2)
		ch <- ai.StreamEvent{Type: ai.StreamEventTextDelta, TextDelta: "partial"}
		ch <- ev
		close(ch)
		if text, err := collectCompleteText(context.Background(), ch); err == nil || text != "" {
			t.Fatalf("accepted %q from %+v", text, ev)
		}
	}
}

func TestGoalEvidenceIncludesLastVerification(t *testing.T) {
	var round []ai.Message
	for i := 0; i < 30; i++ {
		id := string(rune('A' + i))
		round = append(round, ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.ToolCallBlock(id, "scan", json.RawMessage(`{}`))}}, ai.NewToolResultMessage(id, "scan", strings.Repeat("x", 1600), false))
	}
	round[len(round)-1] = ai.NewToolResultMessage(round[len(round)-1].ToolCallID, "scan", strings.Repeat("y", 2048)+"tests passed", false)
	got := formatRoundToolEvidence(round, 24*1024)
	if len(got) > 24*1024 || !strings.Contains(got, "tests passed") || !strings.HasPrefix(got, "1. scan") {
		t.Fatalf("lost earliest or latest evidence, size=%d", len(got))
	}
}

func TestLoopRefusesToolsOnSummaryTurn(t *testing.T) {
	tool := &funcTool{name: "probe", fn: func(context.Context, json.RawMessage) (tools.Result, error) {
		t.Fatal("unexpected execution")
		return tools.Result{}, nil
	}}
	p := &retryScriptedProvider{fn: func(idx int, r *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
		if idx != 0 || len(r.Tools) > 0 {
			t.Fatal("unexpected retry or tools")
		}
		return makeDoneStream(&ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.ToolCallBlock("1", "probe", nil)}}), nil
	}}
	l := NewLoop(LoopConfig{Provider: p, Tools: []tools.Tool{tool}, MaxTurns: 1}, nil)
	if _, err := l.Run(context.Background(), nil); err == nil {
		t.Fatal("missing turn limit error")
	}
	if got := l.Messages(); len(got) != 2 || !got[1].IsError || got[1].ToolCallID != "1" {
		t.Fatalf("unpaired request: %+v", got)
	}
}
