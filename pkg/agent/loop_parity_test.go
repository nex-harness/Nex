package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
)

type retryScriptedProvider struct {
	mu    sync.Mutex
	calls int
	fn    func(callIdx int, req *ai.StreamRequest) (<-chan ai.StreamEvent, error)
}

func (p *retryScriptedProvider) Driver() ai.Driver { return ai.DriverAnthropic }

func (p *retryScriptedProvider) Stream(_ context.Context, req *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
	p.mu.Lock()
	idx := p.calls
	p.calls++
	p.mu.Unlock()
	return p.fn(idx, req)
}

func makeDoneStream(msg *ai.Message) <-chan ai.StreamEvent {
	ch := make(chan ai.StreamEvent, 2)
	if txt := msg.PlainText(); txt != "" {
		ch <- ai.StreamEvent{Type: ai.StreamEventTextDelta, TextDelta: txt}
	}
	ch <- ai.StreamEvent{Type: ai.StreamEventDone, Message: msg, StopReason: ai.StopReasonEndTurn}
	close(ch)
	return ch
}

func TestLoopRetryBackoffAndNonRetryableAuth(t *testing.T) {
	// 1. Transient 429 + 503 should retry and succeed on attempt 3
	prov := &retryScriptedProvider{
		fn: func(callIdx int, _ *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
			switch callIdx {
			case 0:
				return nil, errors.New("ai: anthropic HTTP 429 rate_limit_error")
			case 1:
				return nil, errors.New("ai: openai HTTP 503 service unavailable")
			default:
				return makeDoneStream(&ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("recovered!")}}), nil
			}
		},
	}

	loop := NewLoop(LoopConfig{
		Model:          "claude-sonnet-4-5",
		Provider:       prov,
		MaxRetries:     3,
		RetryBaseDelay: 5 * time.Millisecond,
	}, nil)

	prompt := ai.NewUserTextMessage("hello")
	msg, err := loop.Run(context.Background(), &prompt)
	if err != nil {
		t.Fatalf("expected retry recovery, got err: %v", err)
	}
	if msg == nil || msg.PlainText() != "recovered!" {
		t.Fatalf("unexpected message: %+v", msg)
	}
	if prov.calls != 3 {
		t.Fatalf("expected 3 provider calls, got %d", prov.calls)
	}

	// 2. HTTP 401 should NOT retry
	authProv := &retryScriptedProvider{
		fn: func(_ int, _ *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
			return nil, errors.New("ai: anthropic HTTP 401 invalid x-api-key")
		},
	}
	loop2 := NewLoop(LoopConfig{
		Model:          "claude-sonnet-4-5",
		Provider:       authProv,
		MaxRetries:     3,
		RetryBaseDelay: 5 * time.Millisecond,
	}, nil)
	_, err = loop2.Run(context.Background(), &prompt)
	if err == nil {
		t.Fatalf("expected 401 error")
	}
	if authProv.calls != 1 {
		t.Fatalf("401 should fail immediately without retry, got %d calls", authProv.calls)
	}
}

func TestLoopOverflowAutoCompactRecovery(t *testing.T) {
	// Build a multi-turn history large enough to split safely (>6 messages)
	var history []ai.Message
	for i := 0; i < 8; i++ {
		history = append(history,
			ai.NewUserTextMessage("User turn "+strings.Repeat("alpha ", 80)),
			ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("Assistant reply " + strings.Repeat("beta ", 80))}},
		)
	}

	var sawCompactionEvent bool
	var compactedPayloadLen int
	prov := &retryScriptedProvider{
		fn: func(callIdx int, req *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
			// Compaction summary call uses compactionSystemPrompt
			if strings.Contains(req.SystemPrompt, "conversation compactor") {
				return makeDoneStream(&ai.Message{
					Role:    ai.RoleAssistant,
					Content: []ai.ContentBlock{ai.TextBlock("## Goal & Constraints\n- Keep coding.")},
				}), nil
			}
			if callIdx == 0 {
				return nil, errors.New("ai: anthropic HTTP 400 prompt is too long: 215000 tokens > 200000 maximum")
			}
			// Retried turn after overflow compaction should have far fewer messages and start with compaction summary!
			if len(req.Messages) >= len(history) {
				t.Errorf("expected compacted message count < %d, got %d", len(history), len(req.Messages))
			}
			if !strings.Contains(req.Messages[0].PlainText(), "<context-compaction-summary") {
				t.Errorf("expected first message to be compaction summary, got %q", req.Messages[0].PlainText())
			}
			return makeDoneStream(&ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("continued cleanly")}}), nil
		},
	}

	loop := NewLoop(LoopConfig{
		Model:          "claude-sonnet-4-5",
		Provider:       prov,
		MaxRetries:     1,
		RetryBaseDelay: 5 * time.Millisecond,
		OnEvent: func(ev Event) {
			if ev.Type == EventCompaction {
				sawCompactionEvent = true
				compactedPayloadLen = len(ev.CompactedMessages)
			}
		},
	}, history)

	prompt := ai.NewUserTextMessage("continue")
	msg, err := loop.Run(context.Background(), &prompt)
	if err != nil {
		t.Fatalf("expected overflow recovery, got err: %v", err)
	}
	if msg == nil || msg.PlainText() != "continued cleanly" {
		t.Fatalf("unexpected msg: %+v", msg)
	}
	if !sawCompactionEvent || compactedPayloadLen == 0 {
		t.Fatalf("expected EventCompaction with compacted snapshot, got saw=%v len=%d", sawCompactionEvent, compactedPayloadLen)
	}
}

func TestLoopParallelReadOnlyToolsAndDeterministicOrder(t *testing.T) {
	// Two consecutive read-only tools synchronize through a rendezvous channel:
	// if they ran serially, this test would deadlock/timeout!
	started := make(chan string, 2)
	release := make(chan struct{})
	var bothRunning atomic.Bool

	mkReadTool := func(name string) *funcTool {
		return &funcTool{
			name:     name,
			readOnly: true,
			fn: func(ctx context.Context, _ json.RawMessage) (tools.Result, error) {
				started <- name
				select {
				case <-release:
					return tools.Result{Output: "ok:" + name}, nil
				case <-ctx.Done():
					return tools.Result{}, ctx.Err()
				}
			},
		}
	}

	go func() {
		<-started
		<-started
		bothRunning.Store(true)
		close(release)
	}()

	prov := &scriptedProvider{
		turns: []func(req *ai.StreamRequest) []ai.StreamEvent{
			func(_ *ai.StreamRequest) []ai.StreamEvent {
				msg := &ai.Message{
					Role: ai.RoleAssistant,
					Content: []ai.ContentBlock{
						ai.ToolCallBlock("tc_a", "read_a", json.RawMessage(`{}`)),
						ai.ToolCallBlock("tc_b", "read_b", json.RawMessage(`{}`)),
					},
				}
				return []ai.StreamEvent{{Type: ai.StreamEventDone, Message: msg, StopReason: ai.StopReasonToolUse}}
			},
			func(req *ai.StreamRequest) []ai.StreamEvent {
				// Verify results are appended in deterministic original call order: tc_a then tc_b
				var order []string
				for _, m := range req.Messages {
					if m.Role == ai.RoleToolResult {
						order = append(order, m.ToolCallID+":"+m.PlainText())
					}
				}
				if len(order) != 2 || order[0] != "tc_a:ok:read_a" || order[1] != "tc_b:ok:read_b" {
					t.Errorf("unexpected tool result order: %v", order)
				}
				return []ai.StreamEvent{{
					Type:       ai.StreamEventDone,
					Message:    &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("done")}},
					StopReason: ai.StopReasonEndTurn,
				}}
			},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	loop := NewLoop(LoopConfig{
		Model:    "claude-sonnet-4-5",
		Provider: prov,
		Tools:    []tools.Tool{mkReadTool("read_a"), mkReadTool("read_b")},
	}, nil)

	prompt := ai.NewUserTextMessage("read both")
	if _, err := loop.Run(ctx, &prompt); err != nil {
		t.Fatalf("parallel read-only batch failed: %v", err)
	}
	if !bothRunning.Load() {
		t.Fatalf("expected both read-only tools to execute concurrently")
	}
}

// serialReadTool is read-only but opts out of parallel batching (e.g. ask_user_question,
// browser, memory_save), mirroring tools that share UI slots or mutable state.
type serialReadTool struct {
	*funcTool
}

func (t *serialReadTool) ParallelSafe() bool { return false }

func TestLoopSerializesReadOnlyToolOptingOutOfParallel(t *testing.T) {
	var inFlight, maxInFlight atomic.Int32
	mk := func(name string) tools.Tool {
		return &serialReadTool{funcTool: &funcTool{
			name:     name,
			readOnly: true,
			fn: func(_ context.Context, _ json.RawMessage) (tools.Result, error) {
				n := inFlight.Add(1)
				for {
					prev := maxInFlight.Load()
					if n <= prev || maxInFlight.CompareAndSwap(prev, n) {
						break
					}
				}
				time.Sleep(20 * time.Millisecond)
				inFlight.Add(-1)
				return tools.Result{Output: "ok:" + name}, nil
			},
		}}
	}

	prov := &scriptedProvider{
		turns: []func(req *ai.StreamRequest) []ai.StreamEvent{
			func(_ *ai.StreamRequest) []ai.StreamEvent {
				msg := &ai.Message{
					Role: ai.RoleAssistant,
					Content: []ai.ContentBlock{
						ai.ToolCallBlock("tc_a", "serial_a", json.RawMessage(`{}`)),
						ai.ToolCallBlock("tc_b", "serial_b", json.RawMessage(`{}`)),
					},
				}
				return []ai.StreamEvent{{Type: ai.StreamEventDone, Message: msg, StopReason: ai.StopReasonToolUse}}
			},
			func(req *ai.StreamRequest) []ai.StreamEvent {
				var order []string
				for _, m := range req.Messages {
					if m.Role == ai.RoleToolResult {
						order = append(order, m.ToolCallID+":"+m.PlainText())
					}
				}
				if len(order) != 2 || order[0] != "tc_a:ok:serial_a" || order[1] != "tc_b:ok:serial_b" {
					t.Errorf("unexpected tool result order: %v", order)
				}
				return []ai.StreamEvent{{
					Type:       ai.StreamEventDone,
					Message:    &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("done")}},
					StopReason: ai.StopReasonEndTurn,
				}}
			},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	loop := NewLoop(LoopConfig{
		Model:    "deepseek-flash",
		Provider: prov,
		Tools:    []tools.Tool{mk("serial_a"), mk("serial_b")},
	}, nil)
	prompt := ai.NewUserTextMessage("ask both")
	if _, err := loop.Run(ctx, &prompt); err != nil {
		t.Fatalf("serial batch failed: %v", err)
	}
	if got := maxInFlight.Load(); got != 1 {
		t.Fatalf("expected serialized execution, max in-flight = %d", got)
	}
}

type schemaTool struct {
	name     string
	schema   json.RawMessage
	executed atomic.Bool
}

func (t *schemaTool) Name() string                      { return t.name }
func (t *schemaTool) Category() string                  { return "system" }
func (t *schemaTool) IsReadOnly(_ json.RawMessage) bool { return false }
func (t *schemaTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{Name: t.name, Category: "system", InputSchema: t.schema}
}
func (t *schemaTool) Execute(_ context.Context, _ string, _ json.RawMessage, _ tools.UpdateFunc) (tools.Result, error) {
	t.executed.Store(true)
	return tools.Result{Output: strings.Repeat("Z", DefaultMaxToolOutputBytes+4096)}, nil
}

type sysPromptHookMock struct{}

func (h *sysPromptHookMock) OnContextBuild(_ context.Context, msgs []ai.Message) ([]ai.Message, error) {
	return msgs, nil
}
func (h *sysPromptHookMock) OnToolCall(_ context.Context, _ string, _ json.RawMessage) (ToolCallDecision, error) {
	return ToolCallDecision{}, nil
}
func (h *sysPromptHookMock) OnToolResult(_ context.Context, _ string, _ json.RawMessage, _ tools.Result) (ToolResultMutation, error) {
	return ToolResultMutation{}, nil
}
func (h *sysPromptHookMock) OnSystemPrompt(_ context.Context, secs []ai.SystemSection) ([]ai.SystemSection, error) {
	out := append([]ai.SystemSection(nil), secs...)
	out = append(out, ai.SystemSection{Category: CatMetaContext, Name: "ext_hook", Content: "Injected by OnSystemPrompt"})
	return out, nil
}

func TestLoopValidationOutputGuardAndSystemPromptHook(t *testing.T) {
	st := &schemaTool{
		name: "strict_tool",
		schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": {"type": "string"},
				"mode": {"type": "string", "enum": ["fast", "deep"]}
			},
			"required": ["path"]
		}`),
	}

	var sawHookSection bool
	var sawValidationErr bool
	var sawTruncatedOutput bool

	prov := &scriptedProvider{
		turns: []func(req *ai.StreamRequest) []ai.StreamEvent{
			// Turn 1: send invalid args (missing required "path")
			func(req *ai.StreamRequest) []ai.StreamEvent {
				if strings.Contains(req.FullSystemPrompt(), "Injected by OnSystemPrompt") {
					sawHookSection = true
				}
				return []ai.StreamEvent{{
					Type: ai.StreamEventDone,
					Message: &ai.Message{
						Role: ai.RoleAssistant,
						Content: []ai.ContentBlock{
							ai.ToolCallBlock("tc_bad", "strict_tool", json.RawMessage(`{"mode":"fast"}`)),
						},
					},
					StopReason: ai.StopReasonToolUse,
				}}
			},
			// Turn 2: see validation error, then send valid args -> output exceeds 64KB and gets truncated!
			func(req *ai.StreamRequest) []ai.StreamEvent {
				for _, m := range req.Messages {
					if m.Role == ai.RoleToolResult && m.ToolCallID == "tc_bad" && m.IsError && strings.Contains(m.PlainText(), "missing required parameter") {
						sawValidationErr = true
					}
				}
				return []ai.StreamEvent{{
					Type: ai.StreamEventDone,
					Message: &ai.Message{
						Role: ai.RoleAssistant,
						Content: []ai.ContentBlock{
							ai.ToolCallBlock("tc_good", "strict_tool", json.RawMessage(`{"path":"a.go","mode":"deep"}`)),
						},
					},
					StopReason: ai.StopReasonToolUse,
				}}
			},
			// Turn 3: check truncated output
			func(req *ai.StreamRequest) []ai.StreamEvent {
				for _, m := range req.Messages {
					if m.Role == ai.RoleToolResult && m.ToolCallID == "tc_good" && strings.Contains(m.PlainText(), "truncated") && len(m.PlainText()) <= DefaultMaxToolOutputBytes+256 {
						sawTruncatedOutput = true
					}
				}
				return []ai.StreamEvent{{
					Type:       ai.StreamEventDone,
					Message:    &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("all checked")}},
					StopReason: ai.StopReasonEndTurn,
				}}
			},
		},
	}

	approver := &mockApprover{approve: true}
	loop := NewLoop(LoopConfig{
		Model:          "claude-sonnet-4-5",
		Provider:       prov,
		PermissionMode: PermissionInteractive,
		Approver:       approver,
		Hooks:          &sysPromptHookMock{},
		Tools:          []tools.Tool{st},
		SystemSections: []ai.SystemSection{{Category: CatSystemPrompt, Content: "Base"}},
	}, nil)

	prompt := ai.NewUserTextMessage("run strict")
	if _, err := loop.Run(context.Background(), &prompt); err != nil {
		t.Fatalf("run failed: %v", err)
	}
	if !sawHookSection {
		t.Fatalf("expected SystemPromptHook section to be injected")
	}
	if !sawValidationErr {
		t.Fatalf("expected missing required argument validation error")
	}
	// Approver should have been called ONLY ONCE (for the valid call, NOT for the invalid call!)
	if atomic.LoadInt32(&approver.calls) != 1 {
		t.Fatalf("expected approver called once (skipped on invalid args), got %d", approver.calls)
	}
	if !sawTruncatedOutput {
		t.Fatalf("expected oversized tool output to be truncated by GuardToolOutput")
	}
}

func TestMicrocompactAndGuardUTF8(t *testing.T) {
	// UTF-8 safety on CJK strings
	cjk := strings.Repeat("你好世界", 500)
	guarded := GuardToolOutput(cjk, 300)
	if !strings.Contains(guarded, "truncated") {
		t.Fatalf("expected truncation marker")
	}

	// Microcompact trims old large tool outputs while keeping recent ones and errors intact
	msgs := []ai.Message{
		ai.NewUserTextMessage("turn 1"),
		ai.NewToolResultMessage("c1", "read", strings.Repeat("x", 3000), false),
		ai.NewToolResultMessage("c2", "bash", strings.Repeat("e", 3000), true), // error kept!
		ai.NewUserTextMessage("turn 2"),
		ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("ok")}},
		ai.NewToolResultMessage("c3", "read", strings.Repeat("y", 3000), false), // recent kept!
	}
	pruned, count := MicrocompactMessages(msgs, 3)
	if count != 1 {
		t.Fatalf("expected 1 pruned tool output, got %d", count)
	}
	if !strings.Contains(pruned[1].PlainText(), "[Compacted tool output") {
		t.Fatalf("expected c1 to be microcompacted: %q", pruned[1].PlainText())
	}
	if strings.Contains(pruned[2].PlainText(), "[Compacted") {
		t.Fatalf("error tool_result c2 should NOT be microcompacted")
	}
	if strings.Contains(pruned[5].PlainText(), "[Compacted") {
		t.Fatalf("recent tool_result c3 should NOT be microcompacted")
	}

	// ParseCompactCommand
	if focus, ok := ParseCompactCommand("/compact focus on auth bugs"); !ok || focus != "focus on auth bugs" {
		t.Fatalf("unexpected ParseCompactCommand result: ok=%v focus=%q", ok, focus)
	}
	if _, ok := ParseCompactCommand("/compaction"); ok {
		t.Fatalf("/compaction should not match /compact")
	}
}

func TestShouldCompactLargeWindowCapsAndMicrocompactPersists(t *testing.T) {
	// Default ZCode-aligned threshold is 80% of context window (microcompact at 65%), with no 320k hard cap.
	if ShouldMicrocompact(600_000, 1_000_000) {
		t.Fatalf("600k (60%%) on 1M window should not trigger microcompact")
	}
	if !ShouldMicrocompact(660_000, 1_000_000) {
		t.Fatalf("660k (66%%) on 1M window should trigger microcompact")
	}
	if ShouldAutoCompact(750_000, 1_000_000) {
		t.Fatalf("750k (75%%) on 1M window should not trigger full auto-compact")
	}
	if !ShouldAutoCompact(800_000, 1_000_000) {
		t.Fatalf("800k (80%%) on 1M window should trigger full auto-compact")
	}
	// Per-model override: 50% auto-compact => 35% microcompact.
	if !ShouldMicrocompact(360_000, 1_000_000, 50) {
		t.Fatalf("360k on 1M window with 50%% override should trigger microcompact at 35%%")
	}
	if ShouldAutoCompact(490_000, 1_000_000, 50) {
		t.Fatalf("490k on 1M window with 50%% override should not trigger auto-compact")
	}
	if !ShouldAutoCompact(500_000, 1_000_000, 50) {
		t.Fatalf("500k on 1M window with 50%% override should trigger auto-compact")
	}

	// Simulate history above microcompact threshold (~65% of 280k = 182k) with bulky tool results so
	// maybePreFlightCompact runs MicrocompactMessages and emits a persistent EventCompaction.
	bigBlock := strings.Repeat("bash output line\n", 14000) // ~238KB (~68k tokens each)
	history := []ai.Message{
		ai.NewUserTextMessage("step 1"),
		ai.NewToolResultMessage("c1", "bash", bigBlock, false),
		ai.NewToolResultMessage("c2", "grep", bigBlock, false),
		ai.NewToolResultMessage("c3", "bash", bigBlock, false),
		ai.NewUserTextMessage("recent turn"),
		{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("ack")}},
		ai.NewToolResultMessage("c4", "read", "small recent", false),
		ai.NewUserTextMessage("next"),
		{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("ok")}},
		ai.NewToolResultMessage("c5", "bash", "ok", false),
	}

	var mu sync.Mutex
	var events []Event
	loop := NewLoop(LoopConfig{
		SessionID:               "sess_micro_persist",
		Model:                   "auto/gemini-4-neon",
		ContextWindow:           280_000,
		AutoCompactThresholdPct: 80,
		OnEvent: func(ev Event) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	}, history)

	loop.maybePreFlightCompact(context.Background(), 1, nil)

	mu.Lock()
	defer mu.Unlock()
	var sawMicro bool
	for _, ev := range events {
		if ev.Type == EventCompaction && ev.Reason == "microcompact" {
			sawMicro = true
			if len(ev.CompactedMessages) != 0 {
				t.Fatalf("expected microcompact EventCompaction NOT to duplicate full CompactedMessages, got %d", len(ev.CompactedMessages))
			}
			if len(ev.PrunedToolResults) == 0 {
				t.Fatalf("expected microcompact EventCompaction to carry lightweight PrunedToolResults delta for persistence")
			}
			if ev.Compaction == nil || ev.Compaction.Status != "completed" || ev.Compaction.AfterTokens >= ev.Compaction.BeforeTokens {
				t.Fatalf("expected shrinking microcompact CompactionInfo, got %+v", ev.Compaction)
			}
		}
	}
	if !sawMicro {
		t.Fatalf("expected persistent microcompact EventCompaction on 1M window >180k tokens, got events=%+v", events)
	}
}

func TestAutoCompactUsesObservedProviderTokens(t *testing.T) {
	// Small byte-size messages whose local EstimateContextTokens is tiny (~500 tokens),
	// but the provider previously reported 850k real input tokens on a 1M window (>80%).
	var history []ai.Message
	for i := 0; i < 8; i++ {
		history = append(history,
			ai.NewUserTextMessage("short question"),
			ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("short reply")}},
		)
	}

	var sawAutoCompact bool
	var beforeTokens int
	prov := &retryScriptedProvider{
		fn: func(_ int, req *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
			if strings.Contains(req.SystemPrompt, "conversation compactor") {
				return makeDoneStream(&ai.Message{
					Role:    ai.RoleAssistant,
					Content: []ai.ContentBlock{ai.TextBlock("## Summary\n- Compacted based on observed usage.")},
				}), nil
			}
			return makeDoneStream(&ai.Message{
				Role:    ai.RoleAssistant,
				Content: []ai.ContentBlock{ai.TextBlock("done")},
			}), nil
		},
	}

	loop := NewLoop(LoopConfig{
		SessionID:                  "sess_obs_compact",
		Model:                      "auto/gemini-4-neon",
		Provider:                   prov,
		ContextWindow:              1_000_000,
		AutoCompactThresholdPct:    80,
		InitialObservedInputTokens: 850_000,
		OnEvent: func(ev Event) {
			if ev.Type == EventCompaction && ev.Reason == "auto_compact" && ev.Compaction != nil && ev.Compaction.Status == "completed" {
				sawAutoCompact = true
				beforeTokens = ev.Compaction.BeforeTokens
			}
		},
	}, history)

	prompt := ai.NewUserTextMessage("next step")
	if _, err := loop.Run(context.Background(), &prompt); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if !sawAutoCompact {
		t.Fatalf("expected auto_compact to trigger when InitialObservedInputTokens (850k) >= 80%% of 1M")
	}
	if beforeTokens < 850_000 {
		t.Fatalf("expected compaction before_tokens to reflect observed provider tokens >= 850000, got %d", beforeTokens)
	}
}

func TestAutoCompactTriggersAfterMicrocompactWithObservedTokens(t *testing.T) {
	// History has a bulky old tool_result (>= 1200 bytes) that triggers Tier 1 microcompact,
	// but the saved heuristic tokens (~450) are tiny compared to InitialObservedInputTokens (600k).
	// With AutoCompactThresholdPct=50 on a 1M window (threshold 500k), Tier 2 auto_compact MUST still trigger!
	history := []ai.Message{
		ai.NewUserTextMessage("inspect file"),
		{Role: ai.RoleAssistant, Content: []ai.ContentBlock{{Type: ai.BlockToolCall, ToolCallID: "c1", ToolName: "read", Arguments: json.RawMessage(`{}`)}}},
		ai.NewToolResultMessage("c1", "read", strings.Repeat("a", 1800), false),
		ai.NewUserTextMessage("follow up 1"),
		{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("reply 1")}},
		ai.NewUserTextMessage("follow up 2"),
		{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("reply 2")}},
		ai.NewUserTextMessage("follow up 3"),
		{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("reply 3")}},
		ai.NewUserTextMessage("follow up 4"),
		{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("reply 4")}},
	}

	var sawMicro, sawAuto bool
	var microAfter, autoBefore int
	prov := &retryScriptedProvider{
		fn: func(_ int, req *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
			if strings.Contains(req.SystemPrompt, "conversation compactor") {
				return makeDoneStream(&ai.Message{
					Role:    ai.RoleAssistant,
					Content: []ai.ContentBlock{ai.TextBlock("## Summary\n- Compacted after microcompact.")},
				}), nil
			}
			return makeDoneStream(&ai.Message{
				Role:    ai.RoleAssistant,
				Content: []ai.ContentBlock{ai.TextBlock("done")},
			}), nil
		},
	}

	loop := NewLoop(LoopConfig{
		SessionID:                  "sess_micro_then_auto",
		Model:                      "auto/gemini-4-neon",
		Provider:                   prov,
		ContextWindow:              1_000_000,
		AutoCompactThresholdPct:    50,
		InitialObservedInputTokens: 600_000,
		OnEvent: func(ev Event) {
			if ev.Type == EventCompaction && ev.Compaction != nil && ev.Compaction.Status == "completed" {
				if ev.Reason == "microcompact" {
					sawMicro = true
					microAfter = ev.Compaction.AfterTokens
				}
				if ev.Reason == "auto_compact" {
					sawAuto = true
					autoBefore = ev.Compaction.BeforeTokens
				}
			}
		},
	}, history)

	prompt := ai.NewUserTextMessage("continue")
	if _, err := loop.Run(context.Background(), &prompt); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if !sawMicro {
		t.Fatalf("expected Tier 1 microcompact to trigger")
	}
	if microAfter < 595_000 || microAfter >= 600_000 {
		t.Fatalf("expected microcompact AfterTokens to deduct saved tokens from observed 600k, got %d", microAfter)
	}
	if !sawAuto {
		t.Fatalf("expected Tier 2 auto_compact to trigger after microcompact when adjusted tokens (%d) >= 500k", microAfter)
	}
	if autoBefore != microAfter {
		t.Fatalf("expected auto_compact BeforeTokens (%d) to match microcompact AfterTokens (%d)", autoBefore, microAfter)
	}
}

func TestAutoCompactSkippedWhenMicrocompactDropsBelowThreshold(t *testing.T) {
	// Observed tokens = 510k on 1M window (50% threshold = 500k).
	// Old bulky tool output (~105KB => ~30k tokens) drops adjusted tokens below 500k, so auto_compact must NOT fire.
	history := []ai.Message{
		ai.NewUserTextMessage("read huge log"),
		{Role: ai.RoleAssistant, Content: []ai.ContentBlock{{Type: ai.BlockToolCall, ToolCallID: "c1", ToolName: "read", Arguments: json.RawMessage(`{}`)}}},
		ai.NewToolResultMessage("c1", "read", strings.Repeat("x", 105_000), false),
		ai.NewUserTextMessage("recent 1"),
		{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("ok 1")}},
		ai.NewUserTextMessage("recent 2"),
		{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("ok 2")}},
		ai.NewUserTextMessage("recent 3"),
		{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("ok 3")}},
		ai.NewUserTextMessage("recent 4"),
		{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("ok 4")}},
	}

	var sawMicro, sawAuto bool
	prov := &retryScriptedProvider{
		fn: func(_ int, req *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
			if strings.Contains(req.SystemPrompt, "conversation compactor") {
				t.Fatalf("did not expect LLM compactor call when microcompact drops below threshold")
			}
			return makeDoneStream(&ai.Message{
				Role:    ai.RoleAssistant,
				Content: []ai.ContentBlock{ai.TextBlock("done")},
			}), nil
		},
	}

	loop := NewLoop(LoopConfig{
		SessionID:                  "sess_micro_enough",
		Model:                      "auto/gemini-4-neon",
		Provider:                   prov,
		ContextWindow:              1_000_000,
		AutoCompactThresholdPct:    50,
		InitialObservedInputTokens: 510_000,
		OnEvent: func(ev Event) {
			if ev.Type == EventCompaction && ev.Compaction != nil && ev.Compaction.Status == "completed" {
				if ev.Reason == "microcompact" {
					sawMicro = true
				}
				if ev.Reason == "auto_compact" {
					sawAuto = true
				}
			}
		},
	}, history)

	prompt := ai.NewUserTextMessage("next")
	if _, err := loop.Run(context.Background(), &prompt); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if !sawMicro {
		t.Fatalf("expected microcompact to trigger")
	}
	if sawAuto {
		t.Fatalf("expected auto_compact NOT to trigger after microcompact dropped adjusted tokens below 500k")
	}
}

func TestCompactMessagesCompactsShortHistoryOverThreshold(t *testing.T) {
	msgs := []ai.Message{
		ai.NewUserTextMessage("msg 1 " + strings.Repeat("alpha ", 200)),
		{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("reply 1 " + strings.Repeat("beta ", 200))}},
		ai.NewUserTextMessage("msg 2"),
		{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("reply 2")}},
	}
	compacted, summary, err := CompactMessages(context.Background(), nil, "", msgs, "", "")
	if err != nil {
		t.Fatalf("CompactMessages failed: %v", err)
	}
	if summary == "" || len(compacted) >= len(msgs) {
		t.Fatalf("expected short 4-message history to compact via keepRecent=2 fallback, got len=%d summary=%q", len(compacted), summary)
	}
	if !strings.Contains(compacted[0].PlainText(), "<context-compaction-summary") {
		t.Fatalf("expected summary message first, got %+v", compacted[0])
	}
}

type injectingContextHooks struct{}

func (h *injectingContextHooks) OnContextBuild(_ context.Context, msgs []ai.Message) ([]ai.Message, error) {
	out := make([]ai.Message, 0, len(msgs)+1)
	out = append(out, msgs...)
	out = append(out, ai.NewUserTextMessage("ephemeral injected reminder"))
	return out, nil
}
func (h *injectingContextHooks) OnToolCall(_ context.Context, _ string, args json.RawMessage) (ToolCallDecision, error) {
	return ToolCallDecision{UpdatedArgs: args}, nil
}
func (h *injectingContextHooks) OnToolResult(_ context.Context, _ string, _ json.RawMessage, _ tools.Result) (ToolResultMutation, error) {
	return ToolResultMutation{}, nil
}

func TestObservedMsgCountIgnoresOnContextBuildInjection(t *testing.T) {
	history := []ai.Message{
		ai.NewUserTextMessage("first"),
		{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("first reply")}},
	}

	var sawAutoCompact bool
	prov := &retryScriptedProvider{
		fn: func(_ int, req *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
			if strings.Contains(req.SystemPrompt, "conversation compactor") {
				return makeDoneStream(&ai.Message{
					Role:    ai.RoleAssistant,
					Content: []ai.ContentBlock{ai.TextBlock("## Summary\n- Compacted.")},
				}), nil
			}
			msg := &ai.Message{
				Role:    ai.RoleAssistant,
				Content: []ai.ContentBlock{ai.TextBlock("ok")},
			}
			ch := make(chan ai.StreamEvent, 2)
			ch <- ai.StreamEvent{Type: ai.StreamEventTextDelta, TextDelta: "ok"}
			ch <- ai.StreamEvent{
				Type:       ai.StreamEventDone,
				Message:    msg,
				StopReason: ai.StopReasonEndTurn,
				Usage:      ai.Usage{InputTokens: 600_000, OutputTokens: 20},
			}
			close(ch)
			return ch, nil
		},
	}

	loop := NewLoop(LoopConfig{
		SessionID:               "sess_hook_msgcount",
		Model:                   "auto/gemini-4-neon",
		Provider:                prov,
		ContextWindow:           1_000_000,
		AutoCompactThresholdPct: 50,
		Hooks:                   &injectingContextHooks{},
		OnEvent: func(ev Event) {
			if ev.Type == EventCompaction && ev.Reason == "auto_compact" && ev.Compaction != nil && ev.Compaction.Status == "completed" {
				sawAutoCompact = true
			}
		},
	}, history)

	p1 := ai.NewUserTextMessage("turn 1")
	if _, err := loop.Run(context.Background(), &p1); err != nil {
		t.Fatalf("Run 1 failed: %v", err)
	}
	// Turn 2 should retain the 600k observed baseline even though OnContextBuild injected +1 ephemeral message on turn 1.
	p2 := ai.NewUserTextMessage("turn 2")
	if _, err := loop.Run(context.Background(), &p2); err != nil {
		t.Fatalf("Run 2 failed: %v", err)
	}
	if !sawAutoCompact {
		t.Fatalf("expected auto_compact on turn 2 using 600k observed tokens without OnContextBuild msg count drift")
	}
}

func TestLoopPersistsSteerAndFollowUpOnProviderNetworkError(t *testing.T) {
	// 1. Steer arriving during retry backoff must wake backoff immediately and be emitted via EventMessageEnd.
	// 2. Any Steer/FollowUp remaining when all retries fail must still be drained and emitted via EventMessageEnd
	//    before EventAgentEnd fires.
	var loopRef *Loop
	var steerInBackoffSent atomic.Bool
	var sawSteerInReq2 atomic.Bool

	prov := &retryScriptedProvider{
		fn: func(callIdx int, req *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
			if callIdx == 0 {
				return nil, errors.New("Post \"https://api.example.com\": dial tcp 127.0.0.1:443: i/o timeout")
			}
			if callIdx == 1 {
				for _, m := range req.Messages {
					if m.Role == ai.RoleUser && strings.Contains(m.PlainText(), "steer during backoff") {
						sawSteerInReq2.Store(true)
					}
				}
				// Queue a FollowUp right before failing non-retryably so it remains in queue at exit.
				loopRef.FollowUp(ai.NewUserTextMessage("queued follow-up during error"))
				return nil, errors.New("ai: network unreachable (permanent)")
			}
			return nil, errors.New("unexpected call")
		},
	}

	var mu sync.Mutex
	var events []Event
	loopRef = NewLoop(LoopConfig{
		Model:          "claude-sonnet-4-5",
		Provider:       prov,
		MaxRetries:     2,
		RetryBaseDelay: 2 * time.Second, // long enough that waking on Steer is observable
		OnEvent: func(ev Event) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
			if ev.Type == EventMessageEnd && ev.Message != nil && ev.Message.Role == ai.RoleUser &&
				strings.Contains(ev.Message.PlainText(), "initial prompt") && steerInBackoffSent.CompareAndSwap(false, true) {
				go func() {
					time.Sleep(30 * time.Millisecond)
					loopRef.Steer(ai.NewUserTextMessage("steer during backoff"))
				}()
			}
		},
	}, nil)

	start := time.Now()
	p := ai.NewUserTextMessage("initial prompt")
	_, err := loopRef.Run(context.Background(), &p)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected error after permanent failure, got nil")
	}
	if elapsed > 1200*time.Millisecond {
		t.Fatalf("expected Steer to wake retry backoff immediately instead of sleeping 2s, took %v", elapsed)
	}
	if !sawSteerInReq2.Load() {
		t.Fatalf("expected steer message to be included in retry/pivoted request")
	}

	mu.Lock()
	defer mu.Unlock()
	var userTexts []string
	agentEndIdx := -1
	lastUserIdx := -1
	for idx, ev := range events {
		if ev.Type == EventMessageEnd && ev.Message != nil && ev.Message.Role == ai.RoleUser {
			userTexts = append(userTexts, ev.Message.PlainText())
			lastUserIdx = idx
			if ev.Message.Timestamp == 0 {
				t.Fatalf("expected non-zero Timestamp on emitted user EventMessageEnd for %q", ev.Message.PlainText())
			}
		}
		if ev.Type == EventAgentEnd {
			agentEndIdx = idx
		}
	}
	joined := strings.Join(userTexts, "\n")
	for _, want := range []string{"initial prompt", "steer during backoff", "queued follow-up during error"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected user message %q emitted via EventMessageEnd, got %v", want, userTexts)
		}
	}
	if agentEndIdx < 0 || lastUserIdx > agentEndIdx {
		t.Fatalf("expected all user EventMessageEnd events before EventAgentEnd (lastUserIdx=%d agentEndIdx=%d)", lastUserIdx, agentEndIdx)
	}
}
