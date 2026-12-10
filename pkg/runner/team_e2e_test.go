package runner

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/subagent"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/server"
	"github.com/nex-harness/nex/pkg/store"
)

type teamBehaviorProvider struct {
	mu      sync.Mutex
	handler func(ctx context.Context, req *ai.StreamRequest) (string, []ai.ContentBlock, error)
}

func (p *teamBehaviorProvider) Driver() ai.Driver { return ai.DriverAnthropic }

func (p *teamBehaviorProvider) Stream(ctx context.Context, req *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
	ch := make(chan ai.StreamEvent, 8)
	go func() {
		defer close(ch)
		p.mu.Lock()
		h := p.handler
		p.mu.Unlock()
		text, blocks, err := h(ctx, req)
		if err != nil {
			ch <- ai.StreamEvent{Type: ai.StreamEventError, Err: err}
			return
		}
		if len(blocks) == 0 {
			blocks = []ai.ContentBlock{ai.TextBlock(text)}
			ch <- ai.StreamEvent{Type: ai.StreamEventTextDelta, TextDelta: text}
			ch <- ai.StreamEvent{
				Type:       ai.StreamEventDone,
				Message:    &ai.Message{Role: ai.RoleAssistant, Content: blocks},
				StopReason: ai.StopReasonEndTurn,
				Usage:      ai.Usage{InputTokens: 100, OutputTokens: 20},
			}
			return
		}
		ch <- ai.StreamEvent{
			Type:       ai.StreamEventDone,
			Message:    &ai.Message{Role: ai.RoleAssistant, Content: blocks},
			StopReason: ai.StopReasonToolUse,
			Usage:      ai.Usage{InputTokens: 100, OutputTokens: 20},
		}
	}()
	return ch, nil
}

func TestCrossRunnerTeamworkE2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	srvStore, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer srvStore.Close()

	cpServer, err := server.New(server.Config{Store: srvStore})
	if err != nil {
		t.Fatal(err)
	}
	httpSrv := httptest.NewServer(cpServer.Handler())
	defer httpSrv.Close()
	wsBase := "ws" + strings.TrimPrefix(httpSrv.URL, "http")

	// Prepare matching git repos under Runner A and Runner B workspaces so repo matching is exercised.
	wsA := t.TempDir()
	wsBRoot := t.TempDir()
	wsBRepo := filepath.Join(wsBRoot, "nex-demo")
	if _, err := exec.LookPath("git"); err == nil {
		_ = exec.Command("git", "init", wsA).Run()
		_ = exec.Command("git", "-C", wsA, "remote", "add", "origin", "https://github.com/nex-harness/demo.git").Run()
		_ = exec.Command("git", "init", wsBRepo).Run()
		_ = exec.Command("git", "-C", wsBRepo, "remote", "add", "origin", "git@github.com:nex-harness/demo.git").Run()
	}

	provA := &teamBehaviorProvider{
		handler: func(_ context.Context, _ *ai.StreamRequest) (string, []ai.ContentBlock, error) {
			return "runner-a ok", nil, nil
		},
	}

	var bModeMu sync.Mutex
	bMode := "echo"
	bStartedCh := make(chan string, 4)
	bAbortedCh := make(chan struct{}, 2)
	bWriteStep := 0
	bSteerGotCh := make(chan string, 2)

	provB := &teamBehaviorProvider{
		handler: func(runCtx context.Context, req *ai.StreamRequest) (string, []ai.ContentBlock, error) {
			bModeMu.Lock()
			mode := bMode
			step := bWriteStep
			if mode == "approval" {
				bWriteStep++
			}
			bModeMu.Unlock()

			switch mode {
			case "block_until_abort":
				select {
				case bStartedCh <- "started":
				default:
				}
				<-runCtx.Done()
				select {
				case bAbortedCh <- struct{}{}:
				default:
				}
				return "", nil, runCtx.Err()

			case "steer":
				if req != nil {
					for _, m := range req.Messages {
						if txt := m.PlainText(); strings.Contains(txt, "redirect to alpha") {
							select {
							case bSteerGotCh <- txt:
							default:
							}
							return "steered-to-alpha-done", nil, nil
						}
					}
				}
				time.Sleep(25 * time.Millisecond)
				return "", []ai.ContentBlock{
					ai.ToolCallBlock("call_steer_wait", "glob", json.RawMessage(`{"pattern":"*.go"}`)),
				}, nil

			case "approval":
				if step == 0 {
					return "", []ai.ContentBlock{
						ai.ToolCallBlock("call_remote_w1", "write", json.RawMessage(`{"file_path":"remote_approved.txt","content":"ok-from-b"}`)),
					}, nil
				}
				return "runner-b wrote after approval", nil, nil

			default:
				return "runner-b completed task", nil, nil
			}
		},
	}

	startRunner := func(id, wsDir string, prov ai.Provider) (*Node, *DefaultRuntimeWiring) {
		n, err := NewNode(Config{
			RunnerID:         id,
			Name:             strings.ToUpper(id),
			ServerWSURL:      wsBase + "/ws/runner",
			DataDir:          t.TempDir(),
			WorkspaceDefault: wsDir,
			ProviderOverride: prov,
		})
		if err != nil {
			t.Fatal(err)
		}
		w := AttachDefaultSubsystems(n)
		go n.StartConnectLoop(ctx)
		return n, w
	}

	nodeA, wiringA := startRunner("run_a", wsA, provA)
	defer nodeA.Close()
	defer wiringA.Close()
	nodeB, wiringB := startRunner("run_b", wsBRoot, provB)
	defer nodeB.Close()
	defer wiringB.Close()

	waitFor := func(desc string, cond func() bool) {
		t.Helper()
		for i := 0; i < 200; i++ {
			if cond() {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", desc)
	}
	waitFor("both runners online", func() bool { return nodeA.IsOnline() && nodeB.IsOnline() })

	// 1. Set description & verify list_runners + matched_repo_path
	descB := "Linux build worker"
	if err := srvStore.UpdateRunnerDelegation(ctx, "run_b", &descB, nil, nil); err != nil {
		t.Fatal(err)
	}
	listJSON, err := wiringA.ListRunners(ctx, wsA)
	if err != nil {
		t.Fatalf("ListRunners failed: %v", err)
	}
	var listRes struct {
		SelfRunnerID string                    `json:"self_runner_id"`
		Runners      []protocol.TeamRunnerInfo `json:"runners"`
	}
	if err := json.Unmarshal([]byte(listJSON), &listRes); err != nil {
		t.Fatal(err)
	}
	var foundB *protocol.TeamRunnerInfo
	for i := range listRes.Runners {
		if listRes.Runners[i].RunnerID == "run_b" {
			foundB = &listRes.Runners[i]
		}
	}
	if foundB == nil || foundB.Description != descB || foundB.Environment == nil {
		t.Fatalf("expected run_b with description and environment in list_runners, got %+v", foundB)
	}
	if _, err := exec.LookPath("git"); err == nil && foundB.MatchedRepoPath != wsBRepo {
		t.Fatalf("expected MatchedRepoPath=%q, got %q", wsBRepo, foundB.MatchedRepoPath)
	}

	// Ensure list_runners is present at depth=0 and stripped at depth=1
	if tools0 := wiringA.subMgr.ToolsForDepth("sess_p", 0, nil); len(tools0) != 3 {
		t.Fatalf("expected [subagent, send_message, list_runners] at depth=0, got %d tools", len(tools0))
	}
	if tools1 := wiringA.subMgr.ToolsForDepth("sess_c", 1, nil); len(tools1) != 0 {
		t.Fatalf("expected 0 subagent tools at depth=1, got %d", len(tools1))
	}

	// 2. Foreground cross-runner spawn on run_b
	_, _ = srvStore.CreateOrUpdateSession(ctx, store.SessionRecord{ID: "sess_parent_1", RunnerID: "run_a", Title: "Parent"})
	_, _ = nodeA.store.CreateOrUpdateSession(ctx, store.SessionRecord{ID: "sess_parent_1", RunnerID: "run_a", PermissionMode: "interactive", Title: "Parent"})

	fgOut, err := wiringA.subMgr.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: "sess_parent_1",
		ParentDepth:     0,
		TargetRunnerID:  "run_b",
		AgentType:       "worker",
		Prompt:          "Run remote echo",
		RunInBackground: false,
		WorkDir:         wsA,
	})
	if err != nil {
		t.Fatalf("foreground remote spawn failed: %v", err)
	}
	if !strings.Contains(fgOut, "runner-b completed task") {
		t.Fatalf("unexpected foreground output: %q", fgOut)
	}

	// 3. Enforce delegation_policy: "deny" and "read_only"
	polDeny := "deny"
	_ = srvStore.UpdateRunnerDelegation(ctx, "run_b", nil, nil, &polDeny)
	if _, err := wiringA.subMgr.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: "sess_parent_1",
		TargetRunnerID:  "run_b",
		AgentType:       "explore",
		Prompt:          "Should be denied",
	}); err == nil || !strings.Contains(err.Error(), "denies") {
		t.Fatalf("expected deny error, got %v", err)
	}

	polRO := "read_only"
	_ = srvStore.UpdateRunnerDelegation(ctx, "run_b", nil, nil, &polRO)
	if _, err := wiringA.subMgr.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: "sess_parent_1",
		TargetRunnerID:  "run_b",
		AgentType:       "worker",
		Prompt:          "Write should be blocked under read_only",
	}); err == nil || !strings.Contains(err.Error(), "read_only") {
		t.Fatalf("expected read_only rejection for worker, got %v", err)
	}
	roOut, err := wiringA.subMgr.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: "sess_parent_1",
		TargetRunnerID:  "run_b",
		AgentType:       "explore",
		Prompt:          "Explore should succeed under read_only",
	})
	if err != nil || !strings.Contains(roOut, "runner-b completed task") {
		t.Fatalf("expected explore to succeed under read_only, got out=%q err=%v", roOut, err)
	}

	// Reset policy to allow for remaining tests
	polAllow := "allow"
	_ = srvStore.UpdateRunnerDelegation(ctx, "run_b", nil, nil, &polAllow)

	// 4. Cascade session.abort: background spawn blocks on run_b, client aborts parent -> run_b child aborts!
	bModeMu.Lock()
	bMode = "block_until_abort"
	bModeMu.Unlock()

	bgResp, err := wiringA.subMgr.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: "sess_parent_1",
		TargetRunnerID:  "run_b",
		AgentType:       "worker",
		Prompt:          "Long running remote task",
		RunInBackground: true,
	})
	if err != nil {
		t.Fatalf("background spawn failed: %v", err)
	}
	var bgMeta struct {
		AgentID   string `json:"agent_id"`
		SessionID string `json:"session_id"`
	}
	_ = json.Unmarshal([]byte(bgResp), &bgMeta)

	select {
	case <-bStartedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for remote child on run_b to start")
	}
	waitFor("remote child session registered on server", func() bool {
		rec, err := srvStore.GetSession(ctx, bgMeta.SessionID)
		return err == nil && rec != nil && rec.ParentSessionID == "sess_parent_1" && rec.Status == "running"
	})

	// Send session.abort on parent from a WS client -> Server cascades abort to run_b!
	cliWS, _, err := websocket.Dial(ctx, wsBase+"/ws/client", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cliWS.Close(websocket.StatusNormalClosure, "")
	subEnv, _ := protocol.NewEnvelope(protocol.TypeClientSubscribe, protocol.ClientSubscribePayload{
		SessionID: "sess_parent_1",
	})
	subBytes, _ := json.Marshal(subEnv)
	_ = cliWS.Write(ctx, websocket.MessageText, subBytes)
	time.Sleep(30 * time.Millisecond)

	abEnv, _ := protocol.NewEnvelope(protocol.TypeSessionAbort, map[string]any{})
	abEnv.SessionID = "sess_parent_1"
	abBytes, _ := json.Marshal(abEnv)
	_ = cliWS.Write(ctx, websocket.MessageText, abBytes)

	select {
	case <-bAbortedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("expected cascade session.abort to cancel running child on run_b")
	}

	// 5. Cross-runner approval bubbling + approval.resolve routing back to run_b!
	bModeMu.Lock()
	bMode = "approval"
	bWriteStep = 0
	bModeMu.Unlock()

	type fgRes struct {
		out string
		err error
	}
	apDoneCh := make(chan fgRes, 1)
	go func() {
		out, err := wiringA.subMgr.Spawn(ctx, subagent.SpawnRequest{
			ParentSessionID: "sess_parent_1",
			TargetRunnerID:  "run_b",
			AgentType:       "worker",
			Prompt:          "Write remote_approved.txt",
			RunInBackground: false,
		})
		apDoneCh <- fgRes{out: out, err: err}
	}()

	// Wait on parent subscriber WS for bubbled approval_requested event with target_runner_id=run_b
	var approvalID string
	var childSessID string
	deadline := time.After(6 * time.Second)
	for approvalID == "" {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for bubbled approval_requested on parent subscriber")
		default:
			readCtx, rCancel := context.WithTimeout(ctx, 2*time.Second)
			_, rawMsg, rErr := cliWS.Read(readCtx)
			rCancel()
			if rErr != nil {
				continue
			}
			var env protocol.Envelope
			if json.Unmarshal(rawMsg, &env) != nil || env.Type != protocol.TypeSessionEvent {
				continue
			}
			var se store.SessionEvent
			if json.Unmarshal(env.Payload, &se) != nil || se.EventType != "approval_requested" {
				continue
			}
			var inner struct {
				ApprovalID     string `json:"approval_id"`
				ChildSessionID string `json:"child_session_id"`
				TargetRunnerID string `json:"target_runner_id"`
			}
			if json.Unmarshal(se.Payload, &inner) == nil && inner.ApprovalID != "" {
				if inner.TargetRunnerID != "run_b" || inner.ChildSessionID == "" {
					t.Fatalf("expected target_runner_id='run_b' and child_session_id in bubbled event, got %+v", inner)
				}
				approvalID = inner.ApprovalID
				childSessID = inner.ChildSessionID
			}
		}
	}

	// Client sends approval.resolve back to Server (even omitting child_session_id; Server routes via approvalRoutes)
	resEnv, _ := protocol.NewEnvelope(protocol.TypeApprovalResolve, protocol.ApprovalResolvePayload{
		ApprovalID:     approvalID,
		Approved:       true,
		ChildSessionID: childSessID,
		TargetRunnerID: "run_b",
	})
	resEnv.SessionID = "sess_parent_1"
	resBytes, _ := json.Marshal(resEnv)
	_ = cliWS.Write(ctx, websocket.MessageText, resBytes)

	select {
	case res := <-apDoneCh:
		if res.err != nil || !strings.Contains(res.out, "runner-b wrote after approval") {
			t.Fatalf("expected approved remote write to succeed, got out=%q err=%v", res.out, res.err)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("timed out waiting for remote child to finish after approval")
	}

	// 6. SendMessage -> team.steer to remote child on run_b (either while running or follow-up)
	bModeMu.Lock()
	bMode = "steer"
	bModeMu.Unlock()
	steerSpawnJSON, err := wiringA.subMgr.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: "sess_parent_1",
		TargetRunnerID:  "run_b",
		AgentType:       "explore",
		Prompt:          "Initial steer task",
		RunInBackground: true,
	})
	if err != nil {
		t.Fatalf("steer spawn failed: %v", err)
	}
	var steerMeta struct {
		AgentID string `json:"agent_id"`
	}
	_ = json.Unmarshal([]byte(steerSpawnJSON), &steerMeta)
	if msgOut, err := wiringA.subMgr.SendMessage(ctx, steerMeta.AgentID, "redirect to alpha"); err != nil || !strings.Contains(msgOut, "run_b") {
		t.Fatalf("SendMessage steer failed: out=%q err=%v", msgOut, err)
	}
	select {
	case got := <-bSteerGotCh:
		if !strings.Contains(got, "redirect to alpha") {
			t.Fatalf("unexpected steered message on run_b: %q", got)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("timed out waiting for team.steer delivery to run_b")
	}

	// 7. AllowedRunnerIDs model fallback on target Runner B
	_ = nodeB.store.UpsertProvider(ctx, store.ProviderRecord{
		ID:               "prov-only-a",
		Name:             "Only A",
		Driver:           ai.DriverAnthropic,
		AllowedRunnerIDs: []string{"run_a"},
		Enabled:          true,
	})
	_ = nodeB.store.UpsertProvider(ctx, store.ProviderRecord{
		ID:               "prov-b-ok",
		Name:             "B Local",
		Driver:           ai.DriverAnthropic,
		AllowedRunnerIDs: []string{"run_b"},
		Enabled:          true,
	})
	_ = nodeB.store.UpsertModelsBatch(ctx, []ai.ModelMeta{
		{ID: "model-a", ProviderID: "prov-only-a", DisplayName: "Model A"},
		{ID: "model-b", ProviderID: "prov-b-ok", DisplayName: "Model B"},
	}, true)
	pID, mID, _ := wiringB.resolveRemoteSubagentModel(ctx, "worker", "prov-only-a::model-a")
	if pID != "prov-b-ok" || mID != "model-b" {
		t.Fatalf("expected AllowedRunnerIDs fallback to prov-b-ok/model-b, got %s/%s", pID, mID)
	}
}
