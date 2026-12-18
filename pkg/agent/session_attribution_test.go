package agent

import (
	"context"
	"sync"
	"testing"

	"github.com/nex-harness/nex/pkg/ai"
)

func TestSessionIDPropagationAcrossAgentCallers(t *testing.T) {
	t.Parallel()

	const wantSID = "sess_01d7c1e8-8a77-40b3-bbe5-05bf1473def7"

	// 1. Loop.Run propagates LoopConfig.SessionID into StreamRequest.SessionID
	var mu sync.Mutex
	var loopSessionIDs []string
	loopProv := &retryScriptedProvider{fn: func(_ int, r *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
		mu.Lock()
		loopSessionIDs = append(loopSessionIDs, r.SessionID)
		mu.Unlock()
		return makeDoneStream(&ai.Message{
			Role:    ai.RoleAssistant,
			Content: []ai.ContentBlock{ai.TextBlock("done")},
		}), nil
	}}

	loop := NewLoop(LoopConfig{
		SessionID: wantSID,
		Model:     "mock-model",
		Provider:  loopProv,
	}, nil)
	userMsg := ai.NewUserTextMessage("hello")
	if _, err := loop.Run(context.Background(), &userMsg); err != nil {
		t.Fatalf("Loop.Run: %v", err)
	}
	mu.Lock()
	if len(loopSessionIDs) != 1 || loopSessionIDs[0] != wantSID {
		mu.Unlock()
		t.Fatalf("Loop.Run SessionIDs = %v, want [%q]", loopSessionIDs, wantSID)
	}
	mu.Unlock()

	// 2. CompactMessages propagates sessionID
	var compactSID string
	compactProv := &retryScriptedProvider{fn: func(_ int, r *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
		compactSID = r.SessionID
		return makeDoneStream(&ai.Message{
			Role:    ai.RoleAssistant,
			Content: []ai.ContentBlock{ai.TextBlock("compact summary")},
		}), nil
	}}
	if _, _, err := CompactMessages(context.Background(), compactProv, "mock-model", longGoalHistory(), "", wantSID); err != nil {
		t.Fatalf("CompactMessages: %v", err)
	}
	if compactSID != wantSID {
		t.Fatalf("CompactMessages SessionID = %q, want %q", compactSID, wantSID)
	}

	// 3. VerifyGoalRound propagates sessionID
	var verifySID string
	verifyProv := &retryScriptedProvider{fn: func(_ int, r *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
		verifySID = r.SessionID
		return makeDoneStream(&ai.Message{
			Role:    ai.RoleAssistant,
			Content: []ai.ContentBlock{ai.TextBlock(`{"achieved":true,"confidence":"high","summary":"ok"}`)},
		}), nil
	}}
	msgs := []ai.Message{
		ai.NewUserTextMessage("finish task"),
		{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("completed")}},
	}
	if _, ok, err := VerifyGoalRound(context.Background(), verifyProv, "mock-model", "finish task", 1, 3, msgs, 0, wantSID); err != nil || !ok {
		t.Fatalf("VerifyGoalRound: ok=%v err=%v", ok, err)
	}
	if verifySID != wantSID {
		t.Fatalf("VerifyGoalRound SessionID = %q, want %q", verifySID, wantSID)
	}
}
