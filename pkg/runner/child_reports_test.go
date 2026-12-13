package runner

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/protocol"
)

func TestParentJoinsBackgroundReportsBeforeFinalAnswer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	provisional := make(chan struct{}, 1)
	release := make(chan struct{})
	p := &bgLifecycleMockProvider{}
	p.handler = func(_ int, c context.Context, r *ai.StreamRequest, ch chan<- ai.StreamEvent) {
		text := r.Messages[0].PlainText()
		answer := func(s string) {
			ch <- ai.StreamEvent{Type: ai.StreamEventTextDelta, TextDelta: s}
			ch <- ai.StreamEvent{Type: ai.StreamEventDone, Message: &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock(s)}}, StopReason: ai.StopReasonEndTurn}
		}
		if strings.HasPrefix(text, "child-") {
			select {
			case <-release:
				answer("report-" + text)
			case <-c.Done():
			case <-ctx.Done():
			}
			return
		}
		if len(r.Messages) == 1 {
			msg := &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.ToolCallBlock("a", "subagent", json.RawMessage(`{"prompt":"child-a","run_in_background":true}`)), ai.ToolCallBlock("b", "subagent", json.RawMessage(`{"prompt":"child-b","run_in_background":true}`))}}
			ch <- ai.StreamEvent{Type: ai.StreamEventDone, Message: msg, StopReason: ai.StopReasonToolUse}
			return
		}
		var all string
		for _, msg := range r.Messages {
			all += msg.PlainText()
		}
		if strings.Contains(all, "report-child-a") && strings.Contains(all, "report-child-b") {
			answer("combined")
			return
		}
		answer("premature")
		select {
		case provisional <- struct{}{}:
		default:
		}
	}
	n, err := NewNode(Config{RunnerID: "join", DataDir: t.TempDir(), WorkspaceDefault: t.TempDir(), ProviderOverride: p})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	w := AttachDefaultSubsystems(n)
	defer w.Close()
	const sid = "parent"
	done := make(chan string, 1)
	go func() {
		msg, err := n.ExecutePrompt(ctx, protocol.PromptPayload{SessionID: sid, Text: "start"}, "chat", false)
		if err != nil {
			done <- err.Error()
			return
		}
		done <- msg.PlainText()
	}()
	select {
	case <-provisional:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case s := <-done:
		t.Fatalf("ended before reports: %s", s)
	case <-time.After(60 * time.Millisecond):
	}
	close(release)
	select {
	case s := <-done:
		if s != "combined" {
			t.Fatalf("unexpected reply: %s", s)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	events, err := n.store.ListSessionEventsAfter(ctx, sid, 0)
	if err != nil {
		t.Fatal(err)
	}
	var starts, ends, answers, reports int
	for _, e := range events {
		switch e.EventType {
		case string(agent.EventAgentStart):
			starts++
		case string(agent.EventAgentEnd):
			ends++
		case string(agent.EventMessageEnd):
			var ev agent.Event
			if err := json.Unmarshal(e.Payload, &ev); err != nil {
				t.Fatal(err)
			}
			if ev.Message != nil {
				txt := ev.Message.PlainText()
				if strings.Contains(txt, "premature") {
					t.Error("provisional message persisted")
				}
				if txt == "combined" {
					answers++
				}
				if strings.HasPrefix(txt, "[Background subagent ") {
					reports++
				}
			}
		}
	}
	if starts != 1 || ends != 1 || answers != 1 || reports != 2 {
		t.Fatalf("starts=%d ends=%d answers=%d reports=%d", starts, ends, answers, reports)
	}
	calls := len(p.capturedRequests())
	w.NotifyParentBackgroundDone(sid, "late", "not another prompt")
	select {
	case <-provisional:
		t.Fatal("late report restarted the parent")
	case <-time.After(60 * time.Millisecond):
	}
	if len(p.capturedRequests()) != calls {
		t.Fatal("late completion caused another provider request")
	}
}
