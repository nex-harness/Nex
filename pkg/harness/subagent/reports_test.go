package subagent

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

type reportRemote struct {
	inline bool
	done   func(string, error)
}

func (*reportRemote) LocalRunnerID() string                               { return "here" }
func (*reportRemote) ListRunners(context.Context, string) (string, error) { return "", nil }
func (r *reportRemote) SpawnRemote(_ context.Context, _ SpawnRequest, _ func(string), done func(string, error)) (string, func(string) error, func(), error) {
	r.done = done
	if r.inline {
		done("first", nil)
		done("duplicate", nil)
	}
	return "remote-session", nil, func() {}, nil
}

func TestReportsRemoteCompletionAndCancellation(t *testing.T) {
	for _, inline := range []bool{true, false} {
		exec := &stubSubExecutor{bgCompleted: make(chan string, 2)}
		m := NewManager(exec, 1, 1)
		remote := &reportRemote{inline: inline}
		m.SetRemoteExecutor(remote)
		tool := m.ToolsForDepth("p", 0, nil)[0].(*subagentTool)
		result, err := tool.Execute(context.Background(), "", json.RawMessage(`{"prompt":"delegate","target_runner_id":"there"}`), nil)
		if err != nil || result.IsError {
			t.Fatalf("spawn: %+v %v", result, err)
		}
		if !inline {
			reports, wait := tool.TakeReports()
			if len(reports) != 0 || wait == nil {
				t.Fatal("missing barrier")
			}
			if _, ok := m.CancelByID("remote-session", "user"); !ok {
				t.Fatal("failed to cancel")
			}
			select {
			case <-wait:
			case <-time.After(time.Second):
				t.Fatal("cancel failed to wake parent")
			}
			remote.done("late", nil)
		}
		reports, wait := tool.TakeReports()
		if len(reports) != 1 || wait != nil || len(exec.bgCompleted) > 0 {
			t.Fatalf("inline=%t reports=%v wait=%v", inline, reports, wait)
		}
		if more, wait := tool.TakeReports(); len(more) != 0 || wait != nil {
			t.Fatal("report delivered twice")
		}
	}
}
