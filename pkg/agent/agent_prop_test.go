package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nex-harness/nex/pkg/ai"
)

// Property (4642153): For ALL int percentages (negative, 0, in-range, >100),
// EffectiveAutoCompactThresholdPct ∈ [10, 95] and
// EffectiveMicrocompactThresholdPct is strictly < EffectiveAutoCompactThresholdPct and monotonic.
func TestProperty_CompactThresholdClamping(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	inputs := []int{-1000, -1, 0, 1, 9, 10, 18, 19, 20, 24, 29, 30, 31, 50, 75, 80, 95, 96, 100, 99999}
	for i := 0; i < 200; i++ {
		inputs = append(inputs, rng.Intn(400)-150)
	}
	for _, pct := range inputs {
		auto := EffectiveAutoCompactThresholdPct(pct)
		micro := EffectiveMicrocompactThresholdPct(pct)
		if auto < MinAutoCompactThresholdPct || auto > MaxAutoCompactThresholdPct {
			t.Fatalf("pct=%d: auto=%d out of [%d,%d]", pct, auto, MinAutoCompactThresholdPct, MaxAutoCompactThresholdPct)
		}
		expectedMicro := auto - 15
		if prop := (auto * 7) / 10; prop > expectedMicro {
			expectedMicro = prop
		}
		if expectedMicro < 5 {
			expectedMicro = 5
		}
		if expectedMicro >= auto {
			expectedMicro = auto - 1
		}
		if micro != expectedMicro {
			t.Fatalf("pct=%d: micro=%d != expected %d (auto=%d)", pct, micro, expectedMicro, auto)
		}
		if micro >= auto {
			t.Fatalf("pct=%d: micro=%d must be strictly < auto=%d", pct, micro, auto)
		}
		if pct <= 0 && auto != DefaultAutoCompactThresholdPct {
			t.Fatalf("pct=%d: expected default %d, got %d", pct, DefaultAutoCompactThresholdPct, auto)
		}
		// Monotonicity: ShouldAutoCompact => ShouldMicrocompact for any positive contextWindow.
		for _, cw := range []int{1000, 128000, 200000, 1050000} {
			for _, est := range []int{0, cw / 10, cw / 5, cw / 4, cw / 2, (cw * 8) / 10, cw, cw * 2} {
				if ShouldAutoCompact(est, cw, pct) && !ShouldMicrocompact(est, cw, pct) {
					t.Fatalf("pct=%d cw=%d est=%d: ShouldAutoCompact true while ShouldMicrocompact false", pct, cw, est)
				}
			}
		}
	}
	// Verify EffectiveMicrocompactThresholdPct is monotonically non-decreasing across [10, 95].
	prevMicro := 0
	for p := MinAutoCompactThresholdPct; p <= MaxAutoCompactThresholdPct; p++ {
		m := EffectiveMicrocompactThresholdPct(p)
		if m < prevMicro {
			t.Fatalf("microcompact threshold decreased at pct=%d: %d < %d", p, m, prevMicro)
		}
		prevMicro = m
	}
}

// Property (e6bb112): Base64 image payloads of ANY size (1KB..5MB) never inflate
// EstimateContextTokens or estimateMessageTokenBytes beyond the fixed 4000-byte visual estimate per image.
func TestProperty_ImageBase64ExcludedFromTokenEstimates(t *testing.T) {
	rng := rand.New(rand.NewSource(22))
	for trial := 0; trial < 50; trial++ {
		b64Len := 1024 + rng.Intn(500_000)
		hugeB64 := strings.Repeat("A", b64Len)
		smallB64 := "AAAA"
		msgHuge := []ai.Message{{
			Role:    ai.RoleUser,
			Content: []ai.ContentBlock{{Type: ai.BlockImage, MimeType: "image/png", DataB64: hugeB64}},
		}}
		msgSmall := []ai.Message{{
			Role:    ai.RoleUser,
			Content: []ai.ContentBlock{{Type: ai.BlockImage, MimeType: "image/png", DataB64: smallB64}},
		}}
		if EstimateContextTokens(nil, "", nil, msgHuge) != EstimateContextTokens(nil, "", nil, msgSmall) {
			t.Fatalf("EstimateContextTokens inflated with base64 size=%d", b64Len)
		}
		if estimateMessageTokenBytes(msgHuge) != estimateMessageTokenBytes(msgSmall) {
			t.Fatalf("estimateMessageTokenBytes inflated with base64 size=%d", b64Len)
		}
	}
}

// Property (a21514f) & Invariant I5:
// MicrocompactMessagesDetailed + ApplyPrunedToolResults:
//  1. Never alters the last keepRecent messages.
//  2. Never alters error tool results.
//  3. Is idempotent: applying MicrocompactMessagesDetailed twice yields nil pruned map on the second pass.
//  4. Replaying ApplyPrunedToolResults on a copy of the original messages equals MicrocompactMessagesDetailed output.
func TestProperty_MicrocompactInvariantsAndIdempotency(t *testing.T) {
	rng := rand.New(rand.NewSource(33))
	for trial := 0; trial < 100; trial++ {
		n := 2 + rng.Intn(40)
		keepRecent := 1 + rng.Intn(10)
		msgs := make([]ai.Message, n)
		for i := 0; i < n; i++ {
			switch rng.Intn(4) {
			case 0:
				msgs[i] = ai.Message{Role: ai.RoleUser, Content: []ai.ContentBlock{ai.TextBlock("hi")}}
			case 1:
				msgs[i] = ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{
					{Type: ai.BlockToolCall, ToolCallID: fmt.Sprintf("c_%d", i), ToolName: "bash", Arguments: json.RawMessage(`{}`)},
				}}
			default:
				size := 50 + rng.Intn(4000)
				isErr := rng.Intn(5) == 0
				msgs[i] = ai.Message{
					Role:       ai.RoleToolResult,
					ToolCallID: fmt.Sprintf("c_%d", i),
					ToolName:   "bash",
					IsError:    isErr,
					Content:    []ai.ContentBlock{ai.TextBlock(strings.Repeat("x", size))},
				}
			}
		}

		compacted, delta := MicrocompactMessagesDetailed(msgs, keepRecent)
		if len(compacted) != len(msgs) {
			t.Fatalf("length changed: %d -> %d", len(msgs), len(compacted))
		}
		cutoff := len(msgs) - keepRecent
		if cutoff < 0 {
			cutoff = 0
		}
		for i := cutoff; i < len(msgs); i++ {
			if compacted[i].PlainText() != msgs[i].PlainText() {
				t.Fatalf("recent message %d modified", i)
			}
		}
		for i := 0; i < cutoff; i++ {
			if msgs[i].IsError && compacted[i].PlainText() != msgs[i].PlainText() {
				t.Fatalf("error tool result %d modified", i)
			}
		}

		// Idempotency
		compacted2, delta2 := MicrocompactMessagesDetailed(compacted, keepRecent)
		if len(delta2) != 0 {
			t.Fatalf("expected second microcompact pass to prune 0 items, got %d", len(delta2))
		}
		for i := range compacted {
			if compacted2[i].PlainText() != compacted[i].PlainText() {
				t.Fatalf("non-idempotent at index %d", i)
			}
		}

		// Delta replay equivalence
		replayed := make([]ai.Message, len(msgs))
		copy(replayed, msgs)
		ApplyPrunedToolResults(replayed, delta)
		for i := range compacted {
			if replayed[i].PlainText() != compacted[i].PlainText() {
				t.Fatalf("ApplyPrunedToolResults mismatch at %d", i)
			}
		}
	}
}

// Invariant I4: findCompactionSplitIndex(msgs, keepRecent) NEVER produces a split where
// msgs[splitIdx] is a RoleToolResult (orphan tool result without its assistant tool_call),
// and when splitIdx > 0, msgs[:splitIdx] is non-empty and msgs[splitIdx:] is non-empty.
func TestInvariant_I4_CompactionSplitNeverOrphansToolResult(t *testing.T) {
	rng := rand.New(rand.NewSource(44))
	for trial := 0; trial < 300; trial++ {
		n := 1 + rng.Intn(40)
		keep := 1 + rng.Intn(12)
		msgs := make([]ai.Message, 0, n)
		for len(msgs) < n {
			msgs = append(msgs, ai.Message{Role: ai.RoleUser, Content: []ai.ContentBlock{ai.TextBlock("u")}})
			if len(msgs) >= n {
				break
			}
			k := 1 + rng.Intn(4)
			msgs = append(msgs, ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{
				{Type: ai.BlockToolCall, ToolCallID: "c1", ToolName: "read"},
			}})
			for j := 0; j < k && len(msgs) < n; j++ {
				msgs = append(msgs, ai.Message{Role: ai.RoleToolResult, ToolCallID: "c1", ToolName: "read"})
			}
		}

		split := findCompactionSplitIndex(msgs, keep)
		if split < 0 || split >= len(msgs) {
			t.Fatalf("split=%d out of bounds for len=%d", split, len(msgs))
		}
		if split > 0 && msgs[split].Role == ai.RoleToolResult {
			t.Fatalf("COUNTEREXAMPLE I4: split=%d landed on RoleToolResult (len=%d, keep=%d)", split, len(msgs), keep)
		}
	}
}

// Property & Invariant I6: GuardToolOutput always returns valid UTF-8 on any valid UTF-8 input
// (including arbitrary multi-byte CJK/emoji sequences) and never exceeds maxBytes + marker overhead.
func TestProperty_GuardToolOutputUTF8ValidAndBounded(t *testing.T) {
	rng := rand.New(rand.NewSource(55))
	alphabet := []rune("abc123\n\t中文测试🚀🔥👨‍👩‍👧‍👦éüñ")
	for trial := 0; trial < 200; trial++ {
		length := 1 + rng.Intn(2000)
		var sb strings.Builder
		for i := 0; i < length; i++ {
			sb.WriteRune(alphabet[rng.Intn(len(alphabet))])
		}
		in := sb.String()
		maxB := 200 + rng.Intn(2000)
		out := GuardToolOutput(in, maxB)
		if !utf8.ValidString(out) {
			t.Fatalf("trial %d: GuardToolOutput emitted invalid UTF-8 (maxB=%d, inLen=%d)", trial, maxB, len(in))
		}
		if len(in) <= maxB && out != in {
			t.Fatalf("trial %d: modified input below maxBytes (%d <= %d)", trial, len(in), maxB)
		}
		if len(in) > maxB && len(out) > maxB+128 {
			t.Fatalf("trial %d: truncated output too large: %d > %d+128", trial, len(out), maxB)
		}
	}
}

// Property (720c5a7): Stream ending empty without Done/error yields ErrStreamEndedEmpty (retryable).
func TestProperty_EmptyStreamAlwaysErrorsAndIsRetryable(t *testing.T) {
	for trial := 0; trial < 10; trial++ {
		prov := &pingOnlyProvider{pings: trial}
		loop := NewLoop(LoopConfig{
			SessionID:         fmt.Sprintf("sess_ping_%d", trial),
			Model:             "claude-sonnet-4-5",
			Provider:          prov,
			MaxRetries:        1,
			RetryBaseDelay:    1 * time.Millisecond,
			StreamIdleTimeout: 200 * time.Millisecond,
		}, nil)
		_, err := loop.Run(context.Background(), userMsgPtr("hi"))
		if !errors.Is(err, ai.ErrStreamEndedEmpty) {
			t.Fatalf("trial %d: expected ErrStreamEndedEmpty, got %v", trial, err)
		}
		if prov.calls != 2 {
			t.Fatalf("trial %d: expected ErrStreamEndedEmpty to be retried once (2 calls), got %d", trial, prov.calls)
		}
	}
}

type pingOnlyProvider struct {
	pings int
	calls int
}

func (p *pingOnlyProvider) Driver() ai.Driver { return ai.DriverAnthropic }
func (p *pingOnlyProvider) Stream(_ context.Context, _ *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
	p.calls++
	ch := make(chan ai.StreamEvent, p.pings)
	for i := 0; i < p.pings; i++ {
		ch <- ai.StreamEvent{Type: ai.StreamEventPing}
	}
	close(ch)
	return ch, nil
}
