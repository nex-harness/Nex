package runner

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

func TestConcurrentPromptsSeeCompletedHistory(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	entered := make(chan int, 2)
	release := make(chan struct{})
	done := make(chan error, 2)
	p := &parityScriptProvider{handler: func(idx int, r *ai.StreamRequest) *ai.Message {
		entered <- idx
		if idx == 0 {
			select {
			case <-release:
			case <-ctx.Done():
			}
			return sessionTestReply("first answer")
		}
		if len(r.Messages) != 3 || r.Messages[1].PlainText() != "first answer" {
			t.Error("second prompt did not load the first answer")
		}
		return sessionTestReply("second answer")
	}}
	n := newSessionTestRunner(t, p)
	run := func(s string) {
		_, err := n.ExecutePrompt(ctx, protocol.PromptPayload{SessionID: "same", Text: s}, "chat", false)
		done <- err
	}
	go run("first")
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	go run("second")
	for {
		n.mu.Lock()
		queued := len(n.promptQueues["same"])
		n.mu.Unlock()
		if queued == 2 {
			break
		}
		select {
		case <-entered:
			t.Fatal("overlapping prompts")
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	if len(n.ActiveSessionIDs()) != 1 || len(entered) != 0 {
		t.Fatal("session was not serialized")
	}
	close(release)
	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if n.ActiveWorkCount() != 0 || len(n.promptQueues) != 0 {
		t.Fatal("queue not released")
	}
}

func TestPromptQueueCancelAndReuse(t *testing.T) {
	n := newSessionTestRunner(t, nil)
	ctx := context.Background()
	active, release, err := n.acquirePrompt(ctx, "x")
	if err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := n.acquirePrompt(canceled, "x"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	n.AbortSession(ctx, "x")
	if active.Err() == nil {
		t.Error("abort ignored during startup")
	}
	release()
	_, release, err = n.acquirePrompt(ctx, "x")
	if err != nil {
		t.Fatal(err)
	}
	release()
	if n.ActiveWorkCount() != 0 {
		t.Fatal("slot left behind")
	}
}

func TestPromptCheckpointKeepsTodoAndRepairsInterruptedCall(t *testing.T) {
	n := newSessionTestRunner(t, nil)
	ctx := context.Background()
	const id = "restore"
	if _, err := n.store.CreateOrUpdateSession(ctx, store.SessionRecord{ID: id, RunnerID: "here"}); err != nil {
		t.Fatal(err)
	}
	events := []agent.Event{
		{Type: agent.EventToolExecutionEnd, ToolCallID: "t", ToolName: "todo_write", ToolResult: &tools.Result{Metadata: map[string]any{"todos": []tools.TodoItem{{Content: "prior"}}}}},
		{Type: agent.EventCompaction, CompactedMessages: []ai.Message{ai.NewUserTextMessage("summary")}},
		{Type: agent.EventTurnEnd, Telemetry: &store.TurnTelemetry{InputTokens: 200}},
		{Type: agent.EventCompaction, PrunedToolResults: map[string]string{"old": "short"}, Compaction: &agent.CompactionInfo{AfterTokens: 100}},
		{Type: agent.EventMessageEnd, Message: &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.ToolCallBlock("a", "first", nil), ai.ToolCallBlock("b", "second", nil)}}},
		{Type: agent.EventToolExecutionEnd, ToolCallID: "b", ToolName: "second", ToolResult: &tools.Result{Output: "ok"}},
	}
	for _, ev := range events {
		raw, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := n.store.AppendSessionEvent(ctx, store.SessionEvent{SessionID: id, EventType: string(ev.Type), Payload: raw}, false); err != nil {
			t.Fatal(err)
		}
	}
	h, err := n.restorePrompt(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.todos) != 1 || h.todos[0].Content != "prior" || h.tokens != 100 || len(h.messages) != 4 || !h.messages[3].IsError || h.messages[3].ToolCallID != "a" {
		t.Fatalf("wrong checkpoint: %+v", h)
	}
}

// Compatibility helpers keep the pre-optimization replay benchmarks comparable.
func (n *Node) latestRealContextTokens(ctx context.Context, sessionID string) int {
	h, _ := n.restorePrompt(ctx, sessionID)
	return h.tokens
}

func (n *Node) loadSessionMessages(ctx context.Context, sessionID string) []ai.Message {
	h, _ := n.restorePrompt(ctx, sessionID)
	return h.messages
}
