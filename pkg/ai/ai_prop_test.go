package ai

import (
	"context"
	"fmt"
	"io"
	"math/rand"
	"strings"
	"testing"
)

// Property (4d65ea4): normalizeV1BaseURL appends "/v1" iff the input has scheme://host with no path,
// trims trailing slashes, and is idempotent: f(f(x)) == f(x).
func TestProperty_NormalizeV1BaseURL(t *testing.T) {
	origins := []string{
		"https://api.openai.com",
		"https://ai.tylinux.cn/",
		"http://localhost:11434///",
		"https://generativelanguage.googleapis.com/v1beta",
		"https://example.com/api/v1/",
		"https://example.com/systemone",
		"",
		"   ",
	}
	for _, raw := range origins {
		once := normalizeV1BaseURL(raw)
		twice := normalizeV1BaseURL(once)
		if once != twice {
			t.Fatalf("not idempotent for %q: %q != %q", raw, once, twice)
		}
		if strings.TrimSpace(raw) != "" && strings.HasSuffix(once, "/") {
			t.Fatalf("trailing slash survived for %q -> %q", raw, once)
		}
		if strings.Contains(raw, "://") {
			schemeIdx := strings.Index(once, "://")
			rest := once[schemeIdx+3:]
			if !strings.Contains(rest, "/") {
				t.Fatalf("bare origin %q missing path after normalize: %q", raw, once)
			}
		}
	}
}

// Property (3f122b7, 9e707a1): ResolveWireEffort never returns an unsupported wire value when
// supported slice is provided without explicit ReasoningMap or declared ReasoningLevels override,
// and DeepSeek's ["low","high","max"] preserves "max" verbatim.
func TestProperty_EffortNormalization(t *testing.T) {
	efforts := []ThinkingEffort{
		ThinkingOff, ThinkingMinimal, ThinkingLow, ThinkingMedium, ThinkingHigh, ThinkingXHigh, ThinkingMax,
	}
	supportedSets := [][]string{
		{"low", "medium", "high"},
		{"minimal", "low", "medium", "high", "xhigh"},
		{"low", "high", "max"},
	}
	for _, eff := range efforts {
		for _, sup := range supportedSets {
			val, active := ResolveWireEffort(&StreamRequest{ThinkingEffort: eff}, sup)
			if eff == ThinkingOff {
				if active {
					t.Fatalf("ThinkingOff should be inactive without ReasoningMap, got active=true val=%q", val)
				}
				continue
			}
			if !active {
				t.Fatalf("expected active=true for eff=%q", eff)
			}
			found := false
			for _, s := range sup {
				if s == val {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("eff=%q resolved to %q which is not in supported %v", eff, val, sup)
			}
		}
	}
}

// Invariant I7: SSEScanner produces the exact sequence of frames regardless of how the underlying
// io.Reader chunks bytes (1 byte at a time, random chunk sizes, or single buffer), including
// standalone ":" keepalive comments and arbitrarily long (>64KB) data lines.
func TestInvariant_I7_SSEScannerChunkInvariance(t *testing.T) {
	rng := rand.New(rand.NewSource(66))
	var expected []SSEFrame
	var raw strings.Builder
	for i := 0; i < 40; i++ {
		if rng.Intn(4) == 0 {
			raw.WriteString(": keepalive\n")
			expected = append(expected, SSEFrame{Comment: true})
			continue
		}
		evName := ""
		if rng.Intn(2) == 0 {
			evName = fmt.Sprintf("ev_%d", i)
			raw.WriteString("event: " + evName + "\n")
		}
		payloadLen := 20 + rng.Intn(200)
		if i == 17 {
			payloadLen = 70 * 1024 // > 64KB bufio.Scanner limit!
		}
		data := strings.Repeat("d", payloadLen)
		raw.WriteString("data: " + data + "\n\n")
		expected = append(expected, SSEFrame{Event: evName, Data: data})
	}

	full := raw.String()
	for _, maxChunk := range []int{1, 3, 17, 1024, len(full)} {
		r := &chunkedReader{data: full, maxChunk: maxChunk, rng: rng}
		sc := NewSSEScanner(r)
		var got []SSEFrame
		for {
			f, err := sc.Next(context.Background())
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("chunk=%d: %v", maxChunk, err)
			}
			got = append(got, f)
		}
		if len(got) != len(expected) {
			t.Fatalf("chunk=%d: frame count %d != %d", maxChunk, len(got), len(expected))
		}
		for i := range expected {
			if got[i] != expected[i] {
				t.Fatalf("chunk=%d: frame %d mismatch: got=(%q,%d,%v) want=(%q,%d,%v)",
					maxChunk, i, got[i].Event, len(got[i].Data), got[i].Comment,
					expected[i].Event, len(expected[i].Data), expected[i].Comment)
			}
		}
	}
}

type chunkedReader struct {
	data     string
	pos      int
	maxChunk int
	rng      *rand.Rand
}

func (c *chunkedReader) Read(p []byte) (int, error) {
	if c.pos >= len(c.data) {
		return 0, io.EOF
	}
	n := len(p)
	if n > c.maxChunk {
		n = 1 + c.rng.Intn(c.maxChunk)
	}
	if c.pos+n > len(c.data) {
		n = len(c.data) - c.pos
	}
	copy(p, c.data[c.pos:c.pos+n])
	c.pos += n
	return n, nil
}
