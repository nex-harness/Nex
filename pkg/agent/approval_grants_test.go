package agent

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
)

// fakeGrants stands in for the runner's directory grant set: it auto-approves any
// call whose arguments mention allowedSnippet and counts recorded approvals.
type fakeGrants struct {
	allowedSnippet string
	recorded       int32
}

func (g *fakeGrants) AutoApproved(req ApprovalRequest) bool {
	return g.allowedSnippet != "" && strings.Contains(string(req.Arguments), g.allowedSnippet)
}

func (*fakeGrants) ApprovalDirectory(ApprovalRequest) string { return "src" }

type directoryApprover struct{ mockApprover }

func (a *directoryApprover) RequestApprovalWhenReady(ctx context.Context, req ApprovalRequest, publish func(bool)) (ApprovalDecision, error) {
	publish(true)
	ok, reason, err := a.RequestApproval(ctx, req)
	return ApprovalDecision{Approved: ok, Reason: reason, ApproveDirectory: true}, err
}

func (g *fakeGrants) RecordApproval(_ ApprovalRequest) { atomic.AddInt32(&g.recorded, 1) }

func TestInteractiveApprovalGrantsSkipRepeatPrompts(t *testing.T) {
	approver := &directoryApprover{mockApprover{approve: true}}
	grants := &fakeGrants{allowedSnippet: `"file_path":"src/new/dir/child.ts"`}
	tool := &funcTool{
		name:     "write",
		readOnly: false,
		fn: func(_ context.Context, _ json.RawMessage) (tools.Result, error) {
			return tools.Result{Output: "ok"}, nil
		},
	}
	loop := NewLoop(LoopConfig{
		SessionID:      "sess_grants",
		PermissionMode: PermissionInteractive,
		Tools:          []tools.Tool{tool},
		Approver:       approver,
		ApprovalGrants: grants,
	}, nil)

	// First call is not covered by any grant: it must prompt and then record one.
	first := ai.ToolCallBlock("tc_1", "write", json.RawMessage(`{"file_path":"src/a.ts","content":"x"}`))
	if _, err := loop.ExecuteTool(context.Background(), 1, first); err != nil {
		t.Fatalf("first ExecuteTool: %v", err)
	}
	if got := atomic.LoadInt32(&approver.calls); got != 1 {
		t.Fatalf("expected 1 approval prompt for the first call, got %d", got)
	}
	if got := atomic.LoadInt32(&grants.recorded); got != 1 {
		t.Fatalf("expected the approved directory to be recorded once, got %d", got)
	}

	// Second call targets an already-approved directory: no prompt, no new grant.
	second := ai.ToolCallBlock("tc_2", "write", json.RawMessage(`{"file_path":"src/new/dir/child.ts","content":"y"}`))
	if _, err := loop.ExecuteTool(context.Background(), 1, second); err != nil {
		t.Fatalf("second ExecuteTool: %v", err)
	}
	if got := atomic.LoadInt32(&approver.calls); got != 1 {
		t.Fatalf("expected the covered call to skip the prompt, got %d prompts", got)
	}
	if got := atomic.LoadInt32(&grants.recorded); got != 1 {
		t.Fatalf("expected no extra grant record for a covered call, got %d", got)
	}
}

func TestInteractiveApprovalGrantsSkipRecordOnDeny(t *testing.T) {
	approver := &mockApprover{approve: false, reason: "nope"}
	grants := &fakeGrants{}
	tool := &funcTool{
		name:     "write",
		readOnly: false,
		fn: func(_ context.Context, _ json.RawMessage) (tools.Result, error) {
			return tools.Result{Output: "should not run"}, nil
		},
	}
	loop := NewLoop(LoopConfig{
		SessionID:      "sess_grants_deny",
		PermissionMode: PermissionInteractive,
		Tools:          []tools.Tool{tool},
		Approver:       approver,
		ApprovalGrants: grants,
	}, nil)

	call := ai.ToolCallBlock("tc_deny", "write", json.RawMessage(`{"file_path":"src/a.ts","content":"x"}`))
	res, err := loop.ExecuteTool(context.Background(), 1, call)
	if err != nil {
		t.Fatalf("ExecuteTool: %v", err)
	}
	if !res.IsError {
		t.Fatalf("expected a denied result, got %+v", res)
	}
	if got := atomic.LoadInt32(&grants.recorded); got != 0 {
		t.Fatalf("denied calls must not grant a directory, got %d", got)
	}
}

func TestOneTimeApprovalDoesNotGrantDirectory(t *testing.T) {
	grants := &fakeGrants{}
	approver := &mockApprover{approve: true}
	loop := NewLoop(LoopConfig{Tools: []tools.Tool{tools.NewWriteTool()}, WorkDir: t.TempDir(), Approver: approver, ApprovalGrants: grants}, nil)
	res, err := loop.ExecuteTool(context.Background(), 1, ai.ToolCallBlock("tc", "write", json.RawMessage(`{"file_path":"src/a.txt","content":"a"}`)))
	if err != nil || res.IsError || grants.recorded != 0 || approver.calls != 1 {
		t.Fatalf("one-time approval: result=%+v error=%v grants=%d calls=%d", res, err, grants.recorded, approver.calls)
	}
}
