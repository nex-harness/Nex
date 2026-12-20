package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
)

type secretStubTool struct {
	receivedArgs []string
}

func (s *secretStubTool) Name() string                      { return "browser" }
func (s *secretStubTool) Category() string                  { return "system" }
func (s *secretStubTool) IsReadOnly(_ json.RawMessage) bool { return false }
func (s *secretStubTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{
		Name:     "browser",
		Category: "system",
		InputSchema: json.RawMessage(`{
			"type":"object",
			"properties":{"action":{"type":"string"},"text":{"type":"string"},"sensitive":{"type":"boolean"}},
			"required":["action"]
		}`),
	}
}
func (s *secretStubTool) SanitizeArgs(raw json.RawMessage) json.RawMessage {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return raw
	}
	if sens, _ := m["sensitive"].(bool); sens {
		m["text"] = "[REDACTED]"
		out, _ := json.Marshal(m)
		return out
	}
	return raw
}
func (s *secretStubTool) Execute(_ context.Context, _ string, rawArgs json.RawMessage, _ tools.UpdateFunc) (tools.Result, error) {
	s.receivedArgs = append(s.receivedArgs, string(rawArgs))
	return tools.Result{Output: "filled sensitive value [REDACTED]"}, nil
}

type capturingApprover struct {
	reqs []ApprovalRequest
}

func (c *capturingApprover) RequestApproval(_ context.Context, req ApprovalRequest) (bool, string, error) {
	c.reqs = append(c.reqs, req)
	return true, "", nil
}

func TestLoopArgSanitizerRedactsPersistedAndEmittedArgs(t *testing.T) {
	stub := &secretStubTool{}
	approver := &capturingApprover{}
	prov := &scriptedProvider{
		turns: []func(req *ai.StreamRequest) []ai.StreamEvent{
			func(_ *ai.StreamRequest) []ai.StreamEvent {
				msg := &ai.Message{
					Role: ai.RoleAssistant,
					Content: []ai.ContentBlock{{
						Type:       ai.BlockToolCall,
						ToolCallID: "tc_sec_1",
						ToolName:   "browser",
						Arguments:  json.RawMessage(`{"action":"fill","text":"hunter2-secret","sensitive":true}`),
					}},
				}
				return []ai.StreamEvent{{Type: ai.StreamEventDone, Message: msg, StopReason: ai.StopReasonToolUse}}
			},
			func(_ *ai.StreamRequest) []ai.StreamEvent {
				msg := &ai.Message{
					Role:    ai.RoleAssistant,
					Content: []ai.ContentBlock{ai.TextBlock("Done.")},
				}
				return []ai.StreamEvent{{Type: ai.StreamEventDone, Message: msg, StopReason: ai.StopReasonEndTurn}}
			},
		},
	}

	var emittedEvents []Event
	loop := NewLoop(LoopConfig{
		SessionID:      "sess_sec",
		RunnerID:       "run_sec",
		ProviderID:     "anthropic",
		Model:          "mock-model",
		Provider:       prov,
		WorkDir:        t.TempDir(),
		Tools:          []tools.Tool{stub},
		PermissionMode: PermissionInteractive,
		Approver:       approver,
		OnEvent: func(ev Event) {
			emittedEvents = append(emittedEvents, ev)
		},
	}, nil)

	prompt := ai.NewUserTextMessage("Fill password")
	if _, err := loop.Run(context.Background(), &prompt); err != nil {
		t.Fatalf("Loop.Run failed: %v", err)
	}

	// Execution itself must receive the real secret.
	if len(stub.receivedArgs) != 1 || !strings.Contains(stub.receivedArgs[0], "hunter2-secret") {
		t.Fatalf("expected tool Execute to receive real secret, got: %v", stub.receivedArgs)
	}

	// Approval prompt must receive redacted arguments.
	if len(approver.reqs) != 1 || strings.Contains(string(approver.reqs[0].Arguments), "hunter2-secret") || !strings.Contains(string(approver.reqs[0].Arguments), "[REDACTED]") {
		t.Fatalf("expected approval request args to be redacted, got: %+v", approver.reqs)
	}

	// Persisted assistant message in loop history must be redacted.
	for _, m := range loop.Messages() {
		raw, _ := json.Marshal(m)
		if strings.Contains(string(raw), "hunter2-secret") {
			t.Fatalf("secret leaked into persisted message history: %s", string(raw))
		}
	}

	// Emitted events (EventMessageEnd, EventToolExecutionStart) must be redacted.
	sawStart := false
	for _, ev := range emittedEvents {
		raw, _ := json.Marshal(ev)
		if strings.Contains(string(raw), "hunter2-secret") {
			t.Fatalf("secret leaked into emitted event %s: %s", ev.Type, string(raw))
		}
		if ev.Type == EventToolExecutionStart {
			sawStart = true
			if !strings.Contains(string(ev.ToolArgs), "[REDACTED]") {
				t.Fatalf("expected [REDACTED] in EventToolExecutionStart ToolArgs, got: %s", string(ev.ToolArgs))
			}
		}
	}
	if !sawStart {
		t.Fatalf("expected EventToolExecutionStart to be emitted")
	}
}
