package runner

import (
	"context"
	"sync"
	"testing"

	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

type stubSessionControl struct {
	mu   sync.Mutex
	mode agent.PermissionMode
}

func (s *stubSessionControl) Steer(ai.Message)                                 {}
func (s *stubSessionControl) FollowUp(ai.Message)                              {}
func (s *stubSessionControl) EnqueueBackgroundNotification(string, ai.Message) {}
func (s *stubSessionControl) CancelBackgroundNotification(string) bool         { return false }
func (s *stubSessionControl) PermissionMode() agent.PermissionMode {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mode
}
func (s *stubSessionControl) SetPermissionMode(mode agent.PermissionMode) {
	s.mu.Lock()
	s.mode = mode
	s.mu.Unlock()
}

func newPermTestNode(t *testing.T, sessionID string, mode agent.PermissionMode) (*Node, *stubSessionControl) {
	t.Helper()
	ctx := context.Background()
	node, err := NewNode(Config{RunnerID: "run_perm", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = node.Close() })
	if _, err := node.Store().CreateOrUpdateSession(ctx, store.SessionRecord{
		ID: sessionID, RunnerID: "run_perm", PermissionMode: string(mode), Title: "perm",
	}); err != nil {
		t.Fatal(err)
	}
	loop := &stubSessionControl{mode: mode}
	node.mu.Lock()
	node.activeSessions[sessionID] = &activeSession{loop: loop, cancel: func() {}}
	node.mu.Unlock()
	return node, loop
}

func storedMode(t *testing.T, node *Node, sessionID string) string {
	t.Helper()
	rec, err := node.Store().GetSession(context.Background(), sessionID)
	if err != nil {
		t.Fatal(err)
	}
	return rec.PermissionMode
}

// A composer switch (session.config) is a NEXT-turn setting: the stored record changes,
// but the in-flight loop keeps the mode it started with.
func TestSessionConfigFrameUpdatesStoredModeOnly(t *testing.T) {
	node, loop := newPermTestNode(t, "sess_perm_cfg", agent.PermissionInteractive)

	env, err := protocol.NewEnvelope(protocol.TypeSessionConfig, protocol.SessionConfigPayload{
		SessionID:      "sess_perm_cfg",
		PermissionMode: string(agent.PermissionFullAccess),
	})
	if err != nil {
		t.Fatal(err)
	}
	env.SessionID = "sess_perm_cfg"
	node.handleServerFrame(context.Background(), env)

	if got := loop.PermissionMode(); got != agent.PermissionInteractive {
		t.Fatalf("composer switch must not touch the in-flight loop, got %q", got)
	}
	if got := storedMode(t, node, "sess_perm_cfg"); got != string(agent.PermissionFullAccess) {
		t.Fatalf("stored session mode = %q, want full_access for the next turn", got)
	}
}

// "Allow and switch to full access" from the approval dialog is an in-band decision and
// takes effect immediately for the rest of the run.
func TestApprovalResolveSwitchToFullAccessUpdatesLiveLoop(t *testing.T) {
	node, loop := newPermTestNode(t, "sess_perm_apr", agent.PermissionInteractive)

	ch := make(chan protocol.ApprovalResolvePayload, 1)
	node.mu.Lock()
	node.pendingApproval["apr_1"] = ch
	node.mu.Unlock()

	env, err := protocol.NewEnvelope(protocol.TypeApprovalResolve, protocol.ApprovalResolvePayload{
		ApprovalID:         "apr_1",
		Approved:           true,
		SwitchToFullAccess: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	env.SessionID = "sess_perm_apr"
	node.handleServerFrame(context.Background(), env)

	select {
	case res := <-ch:
		if !res.Approved || !res.SwitchToFullAccess {
			t.Fatalf("unexpected resolve payload: %+v", res)
		}
	default:
		t.Fatal("approval.resolve was not delivered to the pending channel")
	}
	if got := loop.PermissionMode(); got != agent.PermissionFullAccess {
		t.Fatalf("live loop mode = %q, want full_access", got)
	}
	if got := storedMode(t, node, "sess_perm_apr"); got != string(agent.PermissionFullAccess) {
		t.Fatalf("stored session mode = %q, want full_access", got)
	}
}

// Plain "approve" (without the switch flag) must leave the mode untouched.
func TestApprovalResolveWithoutSwitchKeepsMode(t *testing.T) {
	node, loop := newPermTestNode(t, "sess_perm_apr2", agent.PermissionInteractive)
	ch := make(chan protocol.ApprovalResolvePayload, 1)
	node.mu.Lock()
	node.pendingApproval["apr_2"] = ch
	node.mu.Unlock()

	env, err := protocol.NewEnvelope(protocol.TypeApprovalResolve, protocol.ApprovalResolvePayload{
		ApprovalID: "apr_2",
		Approved:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	env.SessionID = "sess_perm_apr2"
	node.handleServerFrame(context.Background(), env)

	if got := loop.PermissionMode(); got != agent.PermissionInteractive {
		t.Fatalf("plain approve must not change the mode, got %q", got)
	}
}

// A steer message carrying a permission mode applies it to the running loop.
func TestSessionSteerAppliesPermissionMode(t *testing.T) {
	node, loop := newPermTestNode(t, "sess_perm_steer", agent.PermissionInteractive)

	env, err := protocol.NewEnvelope(protocol.TypeSessionSteer, map[string]any{
		"text":            "stop and only read",
		"permission_mode": string(agent.PermissionReadOnly),
	})
	if err != nil {
		t.Fatal(err)
	}
	env.SessionID = "sess_perm_steer"
	node.handleServerFrame(context.Background(), env)

	if got := loop.PermissionMode(); got != agent.PermissionReadOnly {
		t.Fatalf("steer mode = %q, want read_only", got)
	}
}

func TestApplySessionPermissionModeIgnoresEmptyMode(t *testing.T) {
	node, loop := newPermTestNode(t, "sess_perm_2", agent.PermissionFullAccess)

	node.applySessionPermissionMode("sess_perm_2", "  ")

	if got := loop.PermissionMode(); got != agent.PermissionFullAccess {
		t.Fatalf("empty mode must be ignored, loop mode = %q", got)
	}
}
