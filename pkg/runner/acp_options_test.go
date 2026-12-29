package runner

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/nex-harness/nex/pkg/ai"
)

type acpCall struct {
	method string
	params map[string]any
}

type fakeACPCaller struct {
	calls    []acpCall
	results  []string
	failOn   string
	failWith error
}

func (f *fakeACPCaller) Call(_ context.Context, method string, params, result any) error {
	p, _ := params.(map[string]any)
	f.calls = append(f.calls, acpCall{method: method, params: p})
	if f.failOn != "" && method == f.failOn {
		return f.failWith
	}
	idx := len(f.calls) - 1
	if idx < len(f.results) && f.results[idx] != "" {
		if raw, ok := result.(*json.RawMessage); ok {
			*raw = json.RawMessage(f.results[idx])
		}
	}
	return nil
}

func TestConfigureACPSessionConfigOptions(t *testing.T) {
	c := &fakeACPCaller{results: []string{
		// result of the model switch: the agent now advertises the effort option.
		`{"configOptions":[{"id":"reasoning_effort","category":"thought_level","type":"select","currentValue":"medium","options":[{"value":"low","name":"Low"},{"value":"medium","name":"Medium"},{"value":"high","name":"High"},{"value":"xhigh","name":"Extra high"}]}]}`,
	}}
	init := `{"sessionId":"s1","configOptions":[
		{"id":"model","category":"model","type":"select","currentValue":"sonnet","options":[{"value":"sonnet","name":"Sonnet"},{"value":"opus","name":"Opus"}]},
		{"id":"reasoning_effort","category":"thought_level","type":"select","currentValue":"low","options":[{"value":"low","name":"Low"},{"value":"high","name":"High"}]}
	]}`
	if err := configureACPSession(context.Background(), c, "s1", json.RawMessage(init), "opus", "xhigh", ""); err != nil {
		t.Fatalf("configureACPSession: %v", err)
	}
	if len(c.calls) != 2 {
		t.Fatalf("expected 2 calls, got %d (%+v)", len(c.calls), c.calls)
	}
	if c.calls[0].method != "session/set_config_option" {
		t.Fatalf("unexpected first method %q", c.calls[0].method)
	}
	want0 := map[string]any{"sessionId": "s1", "configId": "model", "value": "opus"}
	if !reflect.DeepEqual(c.calls[0].params, want0) {
		t.Fatalf("model params = %+v, want %+v", c.calls[0].params, want0)
	}
	// Effort must be resolved against the refreshed options, not the initial set
	// (which does not offer xhigh).
	want1 := map[string]any{"sessionId": "s1", "configId": "reasoning_effort", "value": "xhigh"}
	if c.calls[1].method != "session/set_config_option" || !reflect.DeepEqual(c.calls[1].params, want1) {
		t.Fatalf("effort call = %+v %+v, want %+v", c.calls[1].method, c.calls[1].params, want1)
	}
}

func TestConfigureACPSessionGrokEffortAlias(t *testing.T) {
	c := &fakeACPCaller{}
	init := `{"configOptions":[{"id":"reasoning_effort","category":"thought_level","type":"select","currentValue":"medium","options":[{"value":"low","name":"Low"},{"value":"medium","name":"Medium"},{"value":"high","name":"High"},{"value":"xhigh","name":"Extra"}]}]}`
	if err := configureACPSession(context.Background(), c, "s1", json.RawMessage(init), "", "max", ""); err != nil {
		t.Fatalf("configureACPSession: %v", err)
	}
	if len(c.calls) != 1 || c.calls[0].params["configId"] != "reasoning_effort" || c.calls[0].params["value"] != "xhigh" {
		t.Fatalf("unexpected calls %+v", c.calls)
	}
}

func TestConfigureACPSessionLegacyModels(t *testing.T) {
	c := &fakeACPCaller{}
	init := `{"models":{"currentModelId":"a","availableModels":[{"modelId":"a","name":"A"},{"modelId":"b","name":"B"}]}}`
	if err := configureACPSession(context.Background(), c, "s9", json.RawMessage(init), "b", "", ""); err != nil {
		t.Fatalf("configureACPSession: %v", err)
	}
	if len(c.calls) != 1 || c.calls[0].method != "session/set_model" {
		t.Fatalf("unexpected calls %+v", c.calls)
	}
	want := map[string]any{"sessionId": "s9", "modelId": "b"}
	if !reflect.DeepEqual(c.calls[0].params, want) {
		t.Fatalf("params = %+v, want %+v", c.calls[0].params, want)
	}
}

func TestConfigureACPSessionDefaults(t *testing.T) {
	for _, tc := range []struct{ name, model, effort, wantConfigID string }{
		{"empty", "", "", ""},
		{"default-model", "default", "high", "reasoning_effort"},
		{"default-effort", "opus", "default", "model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &fakeACPCaller{}
			init := `{"configOptions":[{"id":"model","category":"model","type":"select","currentValue":"sonnet","options":[{"value":"sonnet","name":"Sonnet"},{"value":"opus","name":"Opus"}]},{"id":"reasoning_effort","category":"thought_level","type":"select","currentValue":"low","options":[{"value":"low","name":"Low"},{"value":"high","name":"High"}]}]}`
			if err := configureACPSession(context.Background(), c, "s1", json.RawMessage(init), tc.model, tc.effort, ""); err != nil {
				t.Fatalf("configureACPSession: %v", err)
			}
			// "default" model only sets effort; "default" effort only sets model.
			want := 1
			if tc.name == "empty" {
				want = 0
			}
			if len(c.calls) != want {
				t.Fatalf("expected %d calls, got %+v", want, c.calls)
			}
			if want == 1 && c.calls[0].params["configId"] != tc.wantConfigID {
				t.Fatalf("expected only %q to be set, got %+v", tc.wantConfigID, c.calls)
			}
		})
	}
}

func TestConfigureACPSessionNoConfigOptions(t *testing.T) {
	c := &fakeACPCaller{}
	for _, init := range []string{"", "null", `{"sessionId":"s1"}`} {
		if err := configureACPSession(context.Background(), c, "s1", json.RawMessage(init), "opus", "high", ""); err != nil {
			t.Fatalf("configureACPSession(%q): %v", init, err)
		}
	}
	if len(c.calls) != 0 {
		t.Fatalf("expected no calls, got %+v", c.calls)
	}
}

func TestConfigureACPSessionModeConfigOption(t *testing.T) {
	c := &fakeACPCaller{}
	init := `{"sessionId":"s1","configOptions":[
		{"id":"model","category":"model","type":"select","currentValue":"sonnet","options":[{"value":"sonnet","name":"Sonnet"},{"value":"opus","name":"Opus"}]},
		{"id":"mode","category":"mode","type":"select","currentValue":"default","options":[{"value":"default","name":"Default"},{"value":"accept-edits","name":"Accept edits"},{"value":"auto","name":"Auto"},{"value":"plan","name":"Plan"}]}
	]}`
	if err := configureACPSession(context.Background(), c, "s1", json.RawMessage(init), "", "", "auto"); err != nil {
		t.Fatalf("configureACPSession: %v", err)
	}
	if len(c.calls) != 1 || c.calls[0].method != "session/set_config_option" {
		t.Fatalf("unexpected calls %+v", c.calls)
	}
	want := map[string]any{"sessionId": "s1", "configId": "mode", "value": "auto"}
	if !reflect.DeepEqual(c.calls[0].params, want) {
		t.Fatalf("mode params = %+v, want %+v", c.calls[0].params, want)
	}

	// Selecting the already-active mode must not issue a redundant RPC.
	c2 := &fakeACPCaller{}
	if err := configureACPSession(context.Background(), c2, "s1", json.RawMessage(init), "", "", "default"); err != nil {
		t.Fatalf("configureACPSession default: %v", err)
	}
	if len(c2.calls) != 0 {
		t.Fatalf("expected no calls for current mode, got %+v", c2.calls)
	}
}

func TestConfigureACPSessionModeLegacySetMode(t *testing.T) {
	c := &fakeACPCaller{}
	init := `{"sessionId":"s1","modes":{"currentModeId":"default","availableModes":[{"id":"default","name":"Default"},{"id":"plan","name":"Plan"}]}}`
	if err := configureACPSession(context.Background(), c, "s1", json.RawMessage(init), "", "", "plan"); err != nil {
		t.Fatalf("configureACPSession: %v", err)
	}
	if len(c.calls) != 1 || c.calls[0].method != "session/set_mode" {
		t.Fatalf("unexpected calls %+v", c.calls)
	}
	want := map[string]any{"sessionId": "s1", "modeId": "plan"}
	if !reflect.DeepEqual(c.calls[0].params, want) {
		t.Fatalf("set_mode params = %+v, want %+v", c.calls[0].params, want)
	}
}

func TestConfigureACPSessionModeFailsClosed(t *testing.T) {
	c := &fakeACPCaller{}
	init := `{"sessionId":"s1","modes":{"currentModeId":"default","availableModes":[{"id":"default","name":"Default"},{"id":"plan","name":"Plan"}]}}`
	err := configureACPSession(context.Background(), c, "s1", json.RawMessage(init), "", "", "bogus")
	if err == nil || !strings.Contains(err.Error(), "does not offer mode") {
		t.Fatalf("expected unsupported mode error, got %v", err)
	}
	if len(c.calls) != 0 {
		t.Fatalf("expected no RPC calls for unsupported mode, got %+v", c.calls)
	}

	err = configureACPSession(context.Background(), c, "s1", json.RawMessage(`{"sessionId":"s1"}`), "", "", "plan")
	if err == nil || !strings.Contains(err.Error(), "does not expose selectable permission modes") {
		t.Fatalf("expected no-modes error, got %v", err)
	}
}

func TestConfigureACPSessionErrors(t *testing.T) {
	c := &fakeACPCaller{failOn: "session/set_config_option", failWith: errors.New("boom")}
	init := `{"configOptions":[{"id":"model","category":"model","type":"select","currentValue":"sonnet","options":[{"value":"sonnet"},{"value":"opus"}]}]}`
	err := configureACPSession(context.Background(), c, "s1", json.RawMessage(init), "opus", "", "")
	if err == nil || !strings.Contains(err.Error(), "model") {
		t.Fatalf("expected set_config_option error, got %v", err)
	}
	if err := configureACPSession(context.Background(), c, "s1", json.RawMessage(`{"configOptions":`), "opus", "", ""); err == nil {
		t.Fatal("expected decode error")
	}
}

func TestACPContent(t *testing.T) {
	msg := ai.Message{Role: ai.RoleUser, Content: []ai.ContentBlock{
		ai.TextBlock("hello"),
		ai.ImageBase64Block("image/png", "QUJD"),
	}}
	blocks, err := acpContent(msg, true)
	if err != nil {
		t.Fatalf("acpContent: %v", err)
	}
	want := []map[string]any{
		{"type": "text", "text": "hello"},
		{"type": "image", "data": "QUJD", "mimeType": "image/png"},
	}
	if !reflect.DeepEqual(blocks, want) {
		t.Fatalf("blocks = %+v, want %+v", blocks, want)
	}

	if _, err := acpContent(msg, false); err == nil || !strings.Contains(err.Error(), "image") {
		t.Fatalf("expected image rejection, got %v", err)
	}

	thinking := ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.ThinkingBlock("hmm", "sig")}}
	if _, err := acpContent(thinking, true); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("expected unsupported block error, got %v", err)
	}
	if _, err := acpContent(ai.Message{Role: ai.RoleUser}, true); err == nil {
		t.Fatal("expected error for empty content")
	}
	if _, err := acpContent(ai.Message{Content: []ai.ContentBlock{{Type: ai.BlockImage, DataB64: "x"}}}, true); err == nil {
		t.Fatal("expected error for missing mime type")
	}
}

func TestACPApproval(t *testing.T) {
	params := json.RawMessage(`{"sessionId":"remote-1","toolCall":{"toolCallId":"tc1","title":"rm -rf","rawInput":{"cmd":"rm -rf /"}},"options":[{"optionId":"o-allow","name":"Allow","kind":"allow_once"},{"optionId":"o-always","name":"Always allow go test","kind":"allow_always"},{"optionId":"o-deny","name":"Reject","kind":"reject_once"},{"optionId":"o-never","name":"Never","kind":"reject_always"}]}`)
	req, opts, err := acpApproval(params)
	if err != nil {
		t.Fatalf("acpApproval: %v", err)
	}
	if opts.AllowOnce != "o-allow" || opts.AllowAlways != "o-always" || opts.DenyOnce != "o-deny" {
		t.Fatalf("opts=%+v, want o-allow/o-always/o-deny", opts)
	}
	if req.ApprovalScopeKind != "acp_always" || req.ApprovalScopeValue != "o-always" || req.ApprovalScopeLabel != "Always allow go test" {
		t.Fatalf("expected acp_always scope metadata, got %+v", req)
	}
	if req.ApprovalID == "" || len(req.ApprovalID) < 32 {
		t.Fatalf("expected uuid approval id, got %q", req.ApprovalID)
	}
	if req.SessionID != "remote-1" || req.ToolCallID != "tc1" || req.ToolName != "rm -rf" {
		t.Fatalf("unexpected request %+v", req)
	}
	var args map[string]string
	if err := json.Unmarshal(req.Arguments, &args); err != nil || args["cmd"] != "rm -rf /" {
		t.Fatalf("arguments = %s (%v)", req.Arguments, err)
	}

	req2, _, err := acpApproval(params)
	if err != nil || req2.ApprovalID == req.ApprovalID {
		t.Fatalf("approval ids must be unique per request: %q vs %q (%v)", req.ApprovalID, req2.ApprovalID, err)
	}

	// Permanent-only options (without allow_once) must never produce an allow_once id or scope.
	reqPermOnly, optsPermOnly, err := acpApproval(json.RawMessage(`{"sessionId":"s","toolCall":{"toolCallId":"t"},"options":[{"optionId":"a","kind":"allow_always"},{"optionId":"b","kind":"reject_always"}]}`))
	if err != nil || optsPermOnly.AllowOnce != "" || optsPermOnly.DenyOnce != "" || reqPermOnly.ApprovalScopeKind != "" {
		t.Fatalf("permanent-only options leaked: req=%+v opts=%+v err=%v", reqPermOnly, optsPermOnly, err)
	}
	if _, _, err := acpApproval(json.RawMessage(`{`)); err == nil {
		t.Fatal("expected decode error")
	}
	// Missing rawInput falls back to an empty JSON object.
	req3, _, err := acpApproval(json.RawMessage(`{"sessionId":"s","toolCall":{"toolCallId":"t"}}`))
	if err != nil || string(req3.Arguments) != "{}" || req3.ToolName != "t" {
		t.Fatalf("fallback = %+v (%v)", req3, err)
	}
}

func TestACPDecision(t *testing.T) {
	sel := acpDecision("opt-1")
	inner, ok := sel.(map[string]any)["outcome"].(map[string]any)
	if !ok || inner["outcome"] != "selected" || inner["optionId"] != "opt-1" {
		t.Fatalf("selected = %#v", sel)
	}
	cancel := acpDecision("")
	cinner, ok := cancel.(map[string]any)["outcome"].(map[string]any)
	if !ok || cinner["outcome"] != "cancelled" {
		t.Fatalf("cancelled = %#v", cancel)
	}
	if _, hasID := cinner["optionId"]; hasID {
		t.Fatalf("cancelled outcome must not carry optionId: %#v", cancel)
	}
}
