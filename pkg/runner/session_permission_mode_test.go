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

func TestSessionConfigFrameUpdatesLiveLoopAndRecord(t *testing.T) {
	ctx := context.Background()
	node, err := NewNode(Config{RunnerID: "run_perm", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()

	if _, err := node.Store().CreateOrUpdateSession(ctx, store.SessionRecord{
		ID: "sess_perm_1", RunnerID: "run_perm", PermissionMode: string(agent.PermissionInteractive), Title: "perm",
	}); err != nil {
		t.Fatal(err)
	}
	loop := &stubSessionControl{mode: agent.PermissionInteractive}
	node.mu.Lock()
	node.activeSessions["sess_perm_1"] = &activeSession{loop: loop, cancel: func() {}}
	node.mu.Unlock()

	env, err := protocol.NewEnvelope(protocol.TypeSessionConfig, protocol.SessionConfigPayload{
		SessionID:      "sess_perm_1",
		PermissionMode: string(agent.PermissionFullAccess),
	})
	if err != nil {
		t.Fatal(err)
	}
	env.SessionID = "sess_perm_1"
	node.handleServerFrame(ctx, env)

	if got := loop.PermissionMode(); got != agent.PermissionFullAccess {
		t.Fatalf("live loop mode = %q, want full_access", got)
	}
	rec, err := node.Store().GetSession(ctx, "sess_perm_1")
	if err != nil {
		t.Fatal(err)
	}
	if rec.PermissionMode != string(agent.PermissionFullAccess) {
		t.Fatalf("stored session mode = %q, want full_access", rec.PermissionMode)
	}
}

func TestApplySessionPermissionModeIgnoresEmptyMode(t *testing.T) {
	ctx := context.Background()
	node, err := NewNode(Config{RunnerID: "run_perm2", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()

	if _, err := node.Store().CreateOrUpdateSession(ctx, store.SessionRecord{
		ID: "sess_perm_2", RunnerID: "run_perm2", PermissionMode: string(agent.PermissionFullAccess), Title: "perm",
	}); err != nil {
		t.Fatal(err)
	}
	loop := &stubSessionControl{mode: agent.PermissionFullAccess}
	node.mu.Lock()
	node.activeSessions["sess_perm_2"] = &activeSession{loop: loop, cancel: func() {}}
	node.mu.Unlock()

	node.applySessionPermissionMode("sess_perm_2", "  ")

	if got := loop.PermissionMode(); got != agent.PermissionFullAccess {
		t.Fatalf("empty mode must be ignored, loop mode = %q", got)
	}
}
