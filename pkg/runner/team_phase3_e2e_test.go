package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/subagent"
	"github.com/nex-harness/nex/pkg/harness/workflow"
	"github.com/nex-harness/nex/pkg/server"
	"github.com/nex-harness/nex/pkg/store"
)

func TestCrossRunnerPhase3WorkflowBoardMailboxAndDetachE2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 1. Built-in /teamwork workflow exists
	var foundTeamwork bool
	for _, wf := range workflow.Builtins() {
		if wf.Name == "teamwork" && wf.Featured {
			foundTeamwork = true
			break
		}
	}
	if !foundTeamwork {
		t.Fatal("expected featured built-in /teamwork workflow")
	}

	srvStore, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer srvStore.Close()
	_ = srvStore.UpsertRunner(ctx, store.RunnerRecord{ID: "run_coord", Name: "MacCoord", AuthToken: "tok-p3"})
	_ = srvStore.UpsertRunner(ctx, store.RunnerRecord{ID: "run_peer", Name: "LinuxQA", AuthToken: "tok-p3"})

	cpServer, err := server.New(server.Config{Store: srvStore})
	if err != nil {
		t.Fatal(err)
	}
	defer cpServer.Close()
	httpSrv := httptest.NewServer(cpServer.Handler())
	defer httpSrv.Close()
	wsURL := "ws" + strings.TrimPrefix(httpSrv.URL, "http") + "/ws/runner"

	rootSessID := "sess_p3_root"
	taskID := "tt_phase3_1"

	var mu sync.Mutex
	stepB := 0
	provB := &teamBehaviorProvider{
		handler: func(_ context.Context, _ *ai.StreamRequest) (string, []ai.ContentBlock, error) {
			mu.Lock()
			s := stepB
			stepB++
			mu.Unlock()
			switch s {
			case 0:
				return "", []ai.ContentBlock{
					ai.ToolCallBlock("tb_claim", "team_task_board", json.RawMessage(`{"action":"claim","task_id":"`+taskID+`"}`)),
					ai.ToolCallBlock("tb_done", "team_task_board", json.RawMessage(`{"action":"update","task_id":"`+taskID+`","status":"completed","result_summary":"Linux QA green"}`)),
					ai.ToolCallBlock("tm_send", "team_mailbox", json.RawMessage(`{"action":"send","to_role":"coordinator","subject":"QA report","body":"All Linux tests passed"}`)),
				}, nil
			default:
				return "peer completed task & sent mailbox note", nil, nil
			}
		},
	}
	provA := &teamBehaviorProvider{
		handler: func(_ context.Context, _ *ai.StreamRequest) (string, []ai.ContentBlock, error) {
			return "ok", nil, nil
		},
	}

	startRunner := func(id string, prov ai.Provider) (*Node, *DefaultRuntimeWiring) {
		n, err := NewNode(Config{
			RunnerID:         id,
			Name:             id,
			AuthToken:        "tok-p3",
			ServerWSURL:      wsURL,
			DataDir:          t.TempDir(),
			WorkspaceDefault: t.TempDir(),
			ProviderOverride: prov,
		})
		if err != nil {
			t.Fatal(err)
		}
		w := AttachDefaultSubsystems(n)
		go n.StartConnectLoop(ctx)
		return n, w
	}

	nodeA, wiringA := startRunner("run_coord", provA)
	defer nodeA.Close()
	defer wiringA.Close()
	nodeB, wiringB := startRunner("run_peer", provB)
	defer nodeB.Close()
	defer wiringB.Close()

	for i := 0; i < 200 && (!nodeA.IsOnline() || !nodeB.IsOnline()); i++ {
		time.Sleep(25 * time.Millisecond)
	}
	if !nodeA.IsOnline() || !nodeB.IsOnline() {
		t.Fatal("runners failed to connect")
	}

	_, _ = srvStore.CreateOrUpdateSession(ctx, store.SessionRecord{ID: rootSessID, RunnerID: "run_coord", Title: "Team Root"})
	_, _ = nodeA.store.CreateOrUpdateSession(ctx, store.SessionRecord{ID: rootSessID, RunnerID: "run_coord", PermissionMode: "full_access", Title: "Team Root"})

	// Coordinator creates shared board task before spawning remote worker
	_, err = srvStore.CreateTeamTask(ctx, store.TeamTaskRecord{
		ID:            taskID,
		RootSessionID: rootSessID,
		Title:         "Run Linux QA",
	})
	if err != nil {
		t.Fatal(err)
	}

	out, err := wiringA.subMgr.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: rootSessID,
		TargetRunnerID:  "run_peer",
		AgentType:       "worker",
		SyncMode:        "none",
		Prompt:          "Claim task tt_phase3_1, finish it, and message coordinator.",
		RunInBackground: false,
	})
	if err != nil || !strings.Contains(out, "peer completed task") {
		t.Fatalf("remote spawn failed: out=%q err=%v", out, err)
	}

	// Verify GET /api/v1/sessions/{root}/teamwork returns child session, completed task, and mailbox message
	resp, err := http.Get(httpSrv.URL + "/api/v1/sessions/" + rootSessID + "/teamwork")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET teamwork failed: err=%v status=%v", err, resp.StatusCode)
	}
	var twPayload struct {
		Children []store.SessionRecord  `json:"children"`
		Tasks    []store.TeamTaskRecord `json:"tasks"`
		Messages []store.TeamMailRecord `json:"messages"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&twPayload); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	if len(twPayload.Children) != 1 {
		t.Fatalf("expected 1 child session, got %+v", twPayload.Children)
	}
	childID := twPayload.Children[0].ID
	if len(twPayload.Tasks) != 1 || twPayload.Tasks[0].Status != "completed" || twPayload.Tasks[0].AssigneeRunnerID != "run_peer" {
		t.Fatalf("unexpected teamwork tasks state: %+v", twPayload.Tasks)
	}
	if len(twPayload.Messages) != 1 || twPayload.Messages[0].FromRunnerID != "run_peer" || !strings.Contains(twPayload.Messages[0].Body, "All Linux tests passed") {
		t.Fatalf("unexpected teamwork mailbox state: %+v", twPayload.Messages)
	}

	// Verify POST /api/v1/sessions/{child}/detach detaches child into standalone session
	dResp, err := http.Post(httpSrv.URL+"/api/v1/sessions/"+childID+"/detach", "application/json", nil)
	if err != nil || dResp.StatusCode != http.StatusOK {
		t.Fatalf("detach POST failed: err=%v status=%v", err, dResp.StatusCode)
	}
	var detachOut struct {
		OK      bool                `json:"ok"`
		Session store.SessionRecord `json:"session"`
	}
	_ = json.NewDecoder(dResp.Body).Decode(&detachOut)
	dResp.Body.Close()
	if !detachOut.OK || detachOut.Session.ParentSessionID != "" || detachOut.Session.Depth != 0 {
		t.Fatalf("unexpected detach response: %+v", detachOut)
	}
}
