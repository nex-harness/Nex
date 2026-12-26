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

func TestEnterPlanModeTightensAndGatesExit(t *testing.T) {
	approver := &mockApprover{approve: true}
	var events []Event
	writeTool := &funcTool{
		name:     "write",
		readOnly: false,
		fn: func(_ context.Context, _ json.RawMessage) (tools.Result, error) {
			return tools.Result{Output: "written"}, nil
		},
	}
	loop := NewLoop(LoopConfig{
		SessionID:      "sess_plan_flow",
		PermissionMode: PermissionInteractive,
		Tools:          []tools.Tool{tools.NewEnterPlanModeTool(), tools.NewExitPlanModeTool(), writeTool},
		Approver:       approver,
		OnEvent:        func(ev Event) { events = append(events, ev) },
	}, nil)

	// exit_plan_mode is rejected outside plan mode.
	res, err := loop.ExecuteTool(context.Background(), 1, ai.ToolCallBlock("tc_exit_early", "exit_plan_mode", json.RawMessage(`{"plan_markdown":"# plan"}`)))
	if err != nil {
		t.Fatalf("ExecuteTool: %v", err)
	}
	if !res.IsError {
		t.Fatalf("exit_plan_mode outside plan mode must fail, got %+v", res)
	}

	// enter_plan_mode tightens the loop to plan and announces the switch.
	res, err = loop.ExecuteTool(context.Background(), 1, ai.ToolCallBlock("tc_enter", "enter_plan_mode", json.RawMessage(`{"reason":"user asked for a plan first"}`)))
	if err != nil {
		t.Fatalf("ExecuteTool: %v", err)
	}
	if res.IsError {
		t.Fatalf("enter_plan_mode failed: %+v", res)
	}
	if got := loop.PermissionMode(); got != PermissionPlan {
		t.Fatalf("mode = %q, want plan after enter_plan_mode", got)
	}
	var sawModeEvent bool
	for _, ev := range events {
		if ev.Type == EventPermissionModeChanged && ev.PermissionMode == string(PermissionPlan) {
			sawModeEvent = true
		}
	}
	if !sawModeEvent {
		t.Fatal("expected a permission_mode_changed event carrying plan")
	}

	// Mutating tools are blocked in plan mode without prompting.
	promptsBefore := atomic.LoadInt32(&approver.calls)
	res, err = loop.ExecuteTool(context.Background(), 1, ai.ToolCallBlock("tc_write", "write", json.RawMessage(`{"file_path":"a.ts","content":"x"}`)))
	if err != nil {
		t.Fatalf("ExecuteTool: %v", err)
	}
	if !res.IsError {
		t.Fatalf("write must be blocked in plan mode, got %+v", res)
	}
	if got := atomic.LoadInt32(&approver.calls); got != promptsBefore {
		t.Fatalf("plan mode must deny without prompting, got %d new prompts", got-promptsBefore)
	}

	// exit_plan_mode is now allowed, and submitting the plan does not leave plan mode by itself.
	res, err = loop.ExecuteTool(context.Background(), 1, ai.ToolCallBlock("tc_exit", "exit_plan_mode", json.RawMessage(`{"plan_markdown":"# Plan\n1. do it"}`)))
	if err != nil {
		t.Fatalf("ExecuteTool: %v", err)
	}
	if res.IsError {
		t.Fatalf("exit_plan_mode in plan mode must succeed, got %+v", res)
	}
	if got := loop.PermissionMode(); got != PermissionPlan {
		t.Fatalf("exit_plan_mode must not change the mode by itself, got %q", got)
	}
}

func TestPlanModeToolsRunInBatchOrder(t *testing.T) {
	var completed []string
	loop := NewLoop(LoopConfig{
		Tools: []tools.Tool{tools.NewEnterPlanModeTool(), tools.NewExitPlanModeTool()},
		OnEvent: func(e Event) {
			if e.Type == EventToolExecutionEnd && !e.ToolResult.IsError {
				completed = append(completed, e.ToolName)
			}
		},
	}, nil)
	calls := []ai.ContentBlock{
		ai.ToolCallBlock("enter", "enter_plan_mode", json.RawMessage(`{}`)),
		ai.ToolCallBlock("exit", "exit_plan_mode", json.RawMessage(`{"plan_markdown":"# Plan"}`)),
	}
	if loop.parallelSafe(calls[0]) || loop.parallelSafe(calls[1]) {
		t.Fatal("stateful plan mode tools must be serialized")
	}
	_, err := loop.executeToolBatch(context.Background(), 1, calls)
	if err != nil || len(completed) != 2 || completed[0] != "enter_plan_mode" || completed[1] != "exit_plan_mode" {
		t.Fatalf("completed=%v, err=%v", completed, err)
	}
}

type deferredExitPlanProvider struct {
	exitTool tools.Tool
	promoted bool
}

func (p *deferredExitPlanProvider) Name() string                    { return "tool_search" }
func (p *deferredExitPlanProvider) Category() string                { return "system" }
func (p *deferredExitPlanProvider) IsReadOnly(json.RawMessage) bool { return true }
func (p *deferredExitPlanProvider) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{Name: "tool_search", Category: "system", InputSchema: json.RawMessage(`{"type":"object"}`)}
}
func (p *deferredExitPlanProvider) Execute(context.Context, string, json.RawMessage, tools.UpdateFunc) (tools.Result, error) {
	return tools.Result{Output: "ok"}, nil
}
func (p *deferredExitPlanProvider) DynamicTools() []tools.Tool {
	if !p.promoted {
		return nil
	}
	return []tools.Tool{p.exitTool}
}
func (p *deferredExitPlanProvider) ResolveDeferredTool(name string) (tools.Tool, bool) {
	if name == p.exitTool.Name() {
		p.promoted = true
		return p.exitTool, true
	}
	return nil, false
}

func TestEnterPlanModePromotesDeferredExitPlanMode(t *testing.T) {
	provider := &deferredExitPlanProvider{exitTool: tools.NewExitPlanModeTool()}
	loop := NewLoop(LoopConfig{
		SessionID:      "sess_plan_promote",
		PermissionMode: PermissionInteractive,
		Tools:          []tools.Tool{tools.NewEnterPlanModeTool(), provider},
	}, nil)

	hasExit := func() bool {
		for _, td := range loop.currentToolDefs() {
			if td.Name == "exit_plan_mode" {
				return true
			}
		}
		return false
	}

	if hasExit() {
		t.Fatal("exit_plan_mode should stay deferred before entering plan mode")
	}

	res, err := loop.ExecuteTool(context.Background(), 1, ai.ToolCallBlock("tc_enter", "enter_plan_mode", json.RawMessage(`{"reason":"design first"}`)))
	if err != nil || res.IsError {
		t.Fatalf("enter_plan_mode failed: res=%+v err=%v", res, err)
	}
	if !hasExit() {
		t.Fatal("exit_plan_mode must be promoted into currentToolDefs() immediately after enter_plan_mode")
	}
}
