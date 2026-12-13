package agent

import "context"

// RequestToolApproval shares one approval lifecycle across native tools and
// nested calls. A remote approver must register its reply channel before the
// request becomes visible, including to clients that resolve immediately.
func RequestToolApproval(ctx context.Context, a Approver, req ApprovalRequest, turn int, emit EventSink) (bool, string, error) {
	requested := func() {
		emit(Event{Type: EventApprovalRequested, TurnIdx: turn, ApprovalID: req.ApprovalID, ToolCallID: req.ToolCallID, ToolName: req.ToolName, ToolArgs: req.Arguments})
	}
	var approved bool
	var reason string
	var err error
	if remote, ok := a.(interface {
		RequestApprovalWhenReady(context.Context, ApprovalRequest, func()) (bool, string, error)
	}); ok {
		approved, reason, err = remote.RequestApprovalWhenReady(ctx, req, requested)
	} else {
		requested()
		approved, reason, err = a.RequestApproval(ctx, req)
	}
	emit(Event{Type: EventApprovalResolved, TurnIdx: turn, ApprovalID: req.ApprovalID, ToolCallID: req.ToolCallID, ToolName: req.ToolName, Approved: &approved, Reason: reason})
	return approved, reason, err
}
