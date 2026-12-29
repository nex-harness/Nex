package runner

import (
	"context"
	"sync"
	"testing"
	"time"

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

func TestApprovalSwitchRequiresMatchingLiveRequest(t *testing.T) {
	for _, tc := range []struct {
		name                                            string
		approved, full, directory, scope, canceled, acp bool
	}{
		{name: "switch", approved: true, full: true},
		{name: "once", approved: true},
		{name: "directory", approved: true, directory: true},
		{name: "scope", approved: true, scope: true},
		{name: "denied", full: true},
		{name: "canceled", approved: true, full: true, canceled: true},
		{name: "acp", approved: true, full: true, acp: true},
		{name: "acp_scope", approved: true, scope: true, acp: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const sid = "approval_session"
			n, _ := newPermTestNode(t, sid, agent.PermissionInteractive)
			attachLocalSessionSocket(t, n)
			if tc.acp {
				n.activeSessions[sid].loop = &acpRun{}
			}
			loop := n.activeSessions[sid].loop
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			resolve := func(session, id string, approved, full bool) {
				env, _ := protocol.NewEnvelope(protocol.TypeApprovalResolve, protocol.ApprovalResolvePayload{
					ApprovalID:         id,
					Approved:           approved,
					SwitchToFullAccess: full,
					ApproveDirectory:   tc.directory,
					ApproveScope:       tc.scope,
				})
				env.SessionID = session
				n.handleServerFrame(ctx, env)
			}
			resolve(sid, "expired", true, true)
			ra := runnerApprover{node: n, sessionID: sid, hasUI: true}
			decision, err := ra.RequestApprovalWhenReady(ctx, agent.ApprovalRequest{SessionID: sid, ApprovalID: "req"}, func(canSwitch bool) {
				if canSwitch == tc.acp {
					t.Fatalf("canSwitch=%v", canSwitch)
				}
				resolve("wrong", "req", false, false)
				if tc.canceled {
					cancel()
				}
				resolve(sid, "req", tc.approved, tc.full)
				resolve(sid, "req", true, true)
			})
			if (err != nil) != tc.canceled || decision.Approved != (tc.approved && !tc.canceled) || decision.ApproveDirectory != tc.directory || decision.ApproveScope != tc.scope {
				t.Fatalf("decision=%+v err=%v", decision, err)
			}
			want := agent.PermissionInteractive
			if tc.name == "switch" {
				want = agent.PermissionFullAccess
			}
			if loop.PermissionMode() != want || storedMode(t, n, sid) != string(want) {
				t.Fatalf("live=%q stored=%q want=%q", loop.PermissionMode(), storedMode(t, n, sid), want)
			}
			evs, err := n.store.ListSessionEventsAfter(context.Background(), sid, 0)
			if err != nil || (want == agent.PermissionFullAccess && (len(evs) != 1 || evs[0].EventType != "permission_mode_changed")) || (want != agent.PermissionFullAccess && len(evs) != 0) {
				t.Fatalf("unexpected change events: %+v err=%v", evs, err)
			}
		})
	}
}

func TestChildPermissionModeUsesCurrentTurn(t *testing.T) {
	n, loop := newPermTestNode(t, "parent", agent.PermissionPlan)
	w := &DefaultRuntimeWiring{node: n}
	n.setStoredSessionPermissionMode("parent", "full_access")
	if mode := w.ParentPermissionMode(context.Background(), "parent"); mode != "plan" {
		t.Fatalf("child inherited next-turn mode %q", mode)
	}
	loop.SetPermissionMode(agent.PermissionReadOnly)
	if mode := w.ParentPermissionMode(context.Background(), "parent"); mode != "read_only" {
		t.Fatalf("live mode ignored: %q", mode)
	}
	if mode := w.ParentPermissionMode(context.Background(), "missing"); mode != "interactive" {
		t.Fatalf("unknown parent mode = %q", mode)
	}
}

func TestSessionPermissionFramesRejectUnsupportedModes(t *testing.T) {
	n, loop := newPermTestNode(t, "s", agent.PermissionPlan)
	for _, kind := range []string{protocol.TypeSessionSteer, protocol.TypeSessionConfig} {
		for _, mode := range []string{"autonomous", "invalid"} {
			env, _ := protocol.NewEnvelope(kind, map[string]string{"text": "test", "permission_mode": mode})
			env.SessionID = "s"
			n.handleServerFrame(context.Background(), env)
			if loop.PermissionMode() != agent.PermissionPlan || storedMode(t, n, "s") != "plan" {
				t.Fatalf("%s accepted %q", kind, mode)
			}
		}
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
