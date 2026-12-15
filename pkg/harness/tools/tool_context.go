package tools

import "context"

type toolCallIDContextKey struct{}

// WithToolCallID records the active model tool_call_id on ctx so tools can
// correlate side effects (e.g. spawned subagent child sessions) with the parent tool call.
func WithToolCallID(ctx context.Context, id string) context.Context {
	if id == "" || ctx == nil {
		return ctx
	}
	return context.WithValue(ctx, toolCallIDContextKey{}, id)
}

// ToolCallIDFromContext returns the model tool_call_id attached to ctx, or "" when absent.
func ToolCallIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(toolCallIDContextKey{}).(string)
	return id
}
