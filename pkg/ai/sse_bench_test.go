package ai

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
)

func BenchmarkSSEScanner_2000Frames(b *testing.B) {
	var sb strings.Builder
	for i := 0; i < 2000; i++ {
		fmt.Fprintf(&sb, "event: content_block_delta\ndata: {\"index\":0,\"delta\":{\"text\":\"chunk_%d\"}}\n\n", i)
	}
	payload := sb.String()
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sc := NewSSEScanner(strings.NewReader(payload))
		for {
			_, err := sc.Next(ctx)
			if err == io.EOF {
				break
			}
			if err != nil {
				b.Fatal(err)
			}
		}
	}
}
