package agent

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
)

func TestSetPermissionModeTakesEffectMidRun(t *testing.T) {
	approver := &mockApprover{approve: true}
	var executed atomic.Bool
	tool := &funcTool{
		name:     "write",
		readOnly: false,
		fn: func(_ context.Context, _ json.RawMessage) (tools.Result, error) {
			executed.Store(true)
			return tools.Result{Output: "ok"}, nil
		},
	}
	loop := NewLoop(LoopConfig{
		SessionID:      "sess_live_mode",
		PermissionMode: PermissionInteractive,
		Tools:          []tools.Tool{tool},
		Approver:       approver,
	}, nil)

	// The user clicks "allow and switch to full access" while the run is in flight.
	loop.SetPermissionMode(PermissionFullAccess)

	call := ai.ToolCallBlock("tc_live", "write", json.RawMessage(`{"file_path":"a.ts","content":"x"}`))
	res, err := loop.ExecuteTool(context.Background(), 1, call)
	if err != nil {
		t.Fatalf("ExecuteTool: %v", err)
	}
	if res.IsError {
		t.Fatalf("expected the tool to run, got error result %+v", res)
	}
	if got := atomic.LoadInt32(&approver.calls); got != 0 {
		t.Fatalf("switching to full access mid-run must stop prompting, got %d prompts", got)
	}
	if !executed.Load() {
		t.Fatal("expected the tool to execute")
	}
	if got := loop.PermissionMode(); got != PermissionFullAccess {
		t.Fatalf("PermissionMode() = %q, want full_access", got)
	}
}

func TestUnknownPermissionModeFailsClosed(t *testing.T) {
	var executed atomic.Bool
	tool := &funcTool{
		name:     "write",
		readOnly: false,
		fn: func(_ context.Context, _ json.RawMessage) (tools.Result, error) {
			executed.Store(true)
			return tools.Result{Output: "ok"}, nil
		},
	}
	loop := NewLoop(LoopConfig{
		SessionID:      "sess_unknown_mode",
		PermissionMode: PermissionMode("root_override"),
		Tools:          []tools.Tool{tool},
		Approver:       &mockApprover{approve: true},
	}, nil)

	call := ai.ToolCallBlock("tc_unknown", "write", json.RawMessage(`{"file_path":"a.ts","content":"x"}`))
	res, err := loop.ExecuteTool(context.Background(), 1, call)
	if err != nil {
		t.Fatalf("ExecuteTool: %v", err)
	}
	if !res.IsError {
		t.Fatalf("unknown permission mode must deny, got %+v", res)
	}
	if executed.Load() {
		t.Fatal("unknown permission mode must never execute the tool")
	}
}

func TestNewLoopDefaultsToInteractive(t *testing.T) {
	loop := NewLoop(LoopConfig{}, nil)
	if got := loop.PermissionMode(); got != PermissionInteractive {
		t.Fatalf("default PermissionMode = %q, want interactive", got)
	}
}
