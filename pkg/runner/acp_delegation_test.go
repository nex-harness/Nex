package runner

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/server"
	"github.com/nex-harness/nex/pkg/store"
)

// acpSchedStubProvider is a no-op provider: this test never triggers an actual
// cron run, so the provider only needs to satisfy the ai.Provider interface.
type acpSchedStubProvider struct{}

func (p *acpSchedStubProvider) Driver() ai.Driver { return ai.DriverAnthropic }

func (p *acpSchedStubProvider) Stream(_ context.Context, _ *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
	ch := make(chan ai.StreamEvent, 1)
	ch <- ai.StreamEvent{
		Type: ai.StreamEventDone,
		Message: &ai.Message{
			Role:    ai.RoleAssistant,
			Content: []ai.ContentBlock{ai.TextBlock("scheduled-stub")},
		},
		StopReason: ai.StopReasonEndTurn,
	}
	close(ch)
	return ch, nil
}

// TestScheduleTaskCrossRunnerDelegation exercises schedule_task with an explicit
// target_runner_id against a real Server (httptest) and two live Runners.
//
// Covered: delegation policy deny / read_only, unknown target runner, successful
// remote create (target workspace + allowed Native provider), unavailable provider
// on the target, and cross-runner job_id escalation attempts.
func TestScheduleTaskCrossRunnerDelegation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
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

	wsA := t.TempDir()
	wsB := t.TempDir()

	startRunner := func(id, wsDir string) *Node {
		n, err := NewNode(Config{
			RunnerID:         id,
			Name:             strings.ToUpper(id),
			ServerWSURL:      wsBase + "/ws/runner",
			DataDir:          t.TempDir(),
			WorkspaceDefault: wsDir,
			ProviderOverride: &acpSchedStubProvider{},
		})
		if err != nil {
			t.Fatal(err)
		}
		w := AttachDefaultSubsystems(n)
		go n.StartConnectLoop(ctx)
		t.Cleanup(func() {
			w.Close()
			_ = n.Close()
		})
		return n
	}

	nodeA := startRunner("run_sched_a", wsA)
	nodeB := startRunner("run_sched_b", wsB)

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

	// Native providers visible on the Server: one restricted to B, one restricted to A only.
	if err := srvStore.UpsertProvider(ctx, store.ProviderRecord{
		ID:               "prov-sched-b",
		Name:             "B Native",
		Driver:           ai.DriverAnthropic,
		AllowedRunnerIDs: []string{"run_sched_b"},
		Enabled:          true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := srvStore.UpsertProvider(ctx, store.ProviderRecord{
		ID:               "prov-sched-a-only",
		Name:             "A Only",
		Driver:           ai.DriverAnthropic,
		AllowedRunnerIDs: []string{"run_sched_a"},
		Enabled:          true,
	}); err != nil {
		t.Fatal(err)
	}

	recB, err := srvStore.GetRunner(ctx, "run_sched_b")
	if err != nil || recB == nil {
		t.Fatalf("expected runner record for run_sched_b, got rec=%+v err=%v", recB, err)
	}

	// Future-only schedule: 03:00 on January 1st, so nothing ever fires during the test.
	const futureCron = "0 3 1 1 *"

	newTool := func(providerID string) *scheduleTaskTool {
		return &scheduleTaskTool{
			node:           nodeA,
			workspacePath:  wsA,
			providerID:     providerID,
			modelID:        "model-sched",
			thinkingEffort: "medium",
		}
	}
	exec := func(providerID string, args map[string]any) tools.Result {
		t.Helper()
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		res, err := newTool(providerID).Execute(ctx, "call_sched", raw, nil)
		if err != nil {
			t.Fatalf("schedule_task Execute returned error: %v", err)
		}
		return res
	}
	jobsOn := func(runnerID string) []store.CronJobRecord {
		t.Helper()
		jobs, err := srvStore.ListCronJobs(ctx, runnerID)
		if err != nil {
			t.Fatal(err)
		}
		return jobs
	}

	createArgs := func(target string) map[string]any {
		return map[string]any{
			"action":           "create",
			"target_runner_id": target,
			"title":            "Remote nightly report",
			"cron_expr":        futureCron,
			"timezone":         "UTC",
			"prompt":           "Summarize yesterday's commits (dry run, no side effects).",
		}
	}

	// 1. Unknown target runner is rejected.
	res := exec("prov-sched-b", createArgs("run_sched_ghost"))
	if !res.IsError || !strings.Contains(res.Output, "does not accept remote scheduling") {
		t.Fatalf("expected unknown-target rejection, got isError=%v output=%q", res.IsError, res.Output)
	}

	// 2. delegation_policy = "deny" blocks remote scheduling.
	polDeny := "deny"
	if err := srvStore.UpdateRunnerDelegation(ctx, "run_sched_b", nil, nil, &polDeny); err != nil {
		t.Fatal(err)
	}
	res = exec("prov-sched-b", createArgs("run_sched_b"))
	if !res.IsError || !strings.Contains(res.Output, "does not accept remote scheduling") {
		t.Fatalf("expected deny rejection, got isError=%v output=%q", res.IsError, res.Output)
	}

	// 3. delegation_policy = "read_only" also blocks remote scheduling (scheduling is a write).
	polRO := "read_only"
	if err := srvStore.UpdateRunnerDelegation(ctx, "run_sched_b", nil, nil, &polRO); err != nil {
		t.Fatal(err)
	}
	res = exec("prov-sched-b", createArgs("run_sched_b"))
	if !res.IsError || !strings.Contains(res.Output, "does not accept remote scheduling") {
		t.Fatalf("expected read_only rejection, got isError=%v output=%q", res.IsError, res.Output)
	}

	if jobs := jobsOn("run_sched_b"); len(jobs) != 0 {
		t.Fatalf("expected no jobs on run_sched_b after denied attempts, got %+v", jobs)
	}

	// 4. Allow policy: remote create succeeds and uses the TARGET workspace.
	polAllow := "allow"
	if err := srvStore.UpdateRunnerDelegation(ctx, "run_sched_b", nil, nil, &polAllow); err != nil {
		t.Fatal(err)
	}
	res = exec("prov-sched-b", createArgs("run_sched_b"))
	if res.IsError {
		t.Fatalf("expected remote create to succeed, got error output=%q", res.Output)
	}
	var created struct {
		OK  bool                `json:"ok"`
		Job store.CronJobRecord `json:"job"`
	}
	if err := json.Unmarshal([]byte(res.Output), &created); err != nil {
		t.Fatalf("decode create reply %q: %v", res.Output, err)
	}
	if !created.OK || created.Job.ID == "" {
		t.Fatalf("expected ok reply with job id, got %+v", created)
	}
	if created.Job.RunnerID != "run_sched_b" {
		t.Fatalf("expected job runner_id=run_sched_b, got %q", created.Job.RunnerID)
	}
	if created.Job.WorkspacePath == wsA {
		t.Fatalf("remote job must not inherit source workspace %q", wsA)
	}
	if created.Job.WorkspacePath != recB.WorkspaceDefault {
		t.Fatalf("expected target default workspace %q, got %q", recB.WorkspaceDefault, created.Job.WorkspacePath)
	}
	if created.Job.CronExpr != futureCron || !created.Job.Enabled || !created.Job.Recurring {
		t.Fatalf("unexpected persisted schedule fields: %+v", created.Job)
	}
	if jobs := jobsOn("run_sched_b"); len(jobs) != 1 || jobs[0].ID != created.Job.ID {
		t.Fatalf("expected exactly one job on run_sched_b, got %+v", jobs)
	}
	if jobs := jobsOn("run_sched_a"); len(jobs) != 0 {
		t.Fatalf("expected no jobs on run_sched_a, got %+v", jobs)
	}

	// 5. Provider that the target runner cannot see is rejected.
	res = exec("prov-sched-a-only", createArgs("run_sched_b"))
	if !res.IsError || !strings.Contains(res.Output, "unavailable on runner") {
		t.Fatalf("expected provider-unavailable rejection, got isError=%v output=%q", res.IsError, res.Output)
	}
	if jobs := jobsOn("run_sched_b"); len(jobs) != 1 {
		t.Fatalf("expected provider rejection to create no job, got %+v", jobs)
	}

	// 6. Escalation: a job owned by run_sched_a cannot be updated/deleted via target run_sched_b.
	_, err = srvStore.UpsertCronJob(ctx, store.CronJobRecord{
		ID:             "cron_a_private",
		RunnerID:       "run_sched_a",
		Title:          "A private automation",
		CronExpr:       futureCron,
		Timezone:       "UTC",
		Prompt:         "Local-only prompt",
		WorkspacePath:  wsA,
		ProviderID:     "prov-sched-a-only",
		PermissionMode: "autonomous",
		Recurring:      true,
		Enabled:        true,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"update", "delete", "run_now"} {
		res = exec("prov-sched-b", map[string]any{
			"action":           action,
			"target_runner_id": "run_sched_b",
			"job_id":           "cron_a_private",
			"title":            "hijacked",
			"cron_expr":        futureCron,
			"prompt":           "hijacked prompt",
		})
		if !res.IsError || !strings.Contains(res.Output, "not found on runner") {
			t.Fatalf("expected cross-runner job_id rejection for action=%s, got isError=%v output=%q", action, res.IsError, res.Output)
		}
	}
	jobsA := jobsOn("run_sched_a")
	if len(jobsA) != 1 || jobsA[0].Title != "A private automation" || jobsA[0].Prompt != "Local-only prompt" {
		t.Fatalf("expected run_sched_a job to be untouched, got %+v", jobsA)
	}
}
