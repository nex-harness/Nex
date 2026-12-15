package tools

import (
	"context"
	"testing"
)

func TestToolCallIDContextHelpers(t *testing.T) {
	if got := ToolCallIDFromContext(context.Background()); got != "" {
		t.Fatalf("expected empty tool call id for background ctx, got %q", got)
	}
	ctx := WithToolCallID(context.Background(), "tc_42")
	if got := ToolCallIDFromContext(ctx); got != "tc_42" {
		t.Fatalf("expected tc_42, got %q", got)
	}
	// Empty id must not overwrite an existing value.
	if got := ToolCallIDFromContext(WithToolCallID(ctx, "")); got != "tc_42" {
		t.Fatalf("expected existing tc_42 to survive empty overwrite, got %q", got)
	}
}
