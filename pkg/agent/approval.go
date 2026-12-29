package agent

import "context"

// RequestToolApproval shares one approval lifecycle across native tools and
// nested calls. A remote approver must register its reply channel before the
// request becomes visible, including to clients that resolve immediately.
func RequestToolApproval(ctx context.Context, a Approver, req ApprovalRequest, turn int, emit EventSink) (bool, string, error) {
	decision, err := RequestToolApprovalDecision(ctx, a, req, turn, emit)
	return decision.Approved, decision.Reason, err
}

// RequestToolApprovalDecision runs the approval lifecycle and returns the full
// ApprovalDecision (including ApproveDirectory / ApproveScope).
func RequestToolApprovalDecision(ctx context.Context, a Approver, req ApprovalRequest, turn int, emit EventSink) (ApprovalDecision, error) {
	return requestToolApproval(ctx, a, req, turn, emit)
}

func requestToolApproval(ctx context.Context, a Approver, req ApprovalRequest, turn int, emit EventSink) (ApprovalDecision, error) {
	requested := func(canSwitch bool) {
		emit(Event{
			Type:                  EventApprovalRequested,
			TurnIdx:               turn,
			ApprovalID:            req.ApprovalID,
			ToolCallID:            req.ToolCallID,
			ToolName:              req.ToolName,
			ToolArgs:              req.Arguments,
			ApprovalDirectory:     req.ApprovalDirectory,
			ApprovalScopeKind:     req.ApprovalScopeKind,
			ApprovalScopeLabel:    req.ApprovalScopeLabel,
			ApprovalWarning:       req.ApprovalWarning,
			CanSwitchToFullAccess: canSwitch,
		})
	}
	var decision ApprovalDecision
	var err error
	if remote, ok := a.(interface {
		RequestApprovalWhenReady(context.Context, ApprovalRequest, func(bool)) (ApprovalDecision, error)
	}); ok {
		decision, err = remote.RequestApprovalWhenReady(ctx, req, requested)
	} else if remote, ok := a.(interface {
		RequestApprovalWhenReady(context.Context, ApprovalRequest, func()) (bool, string, error)
	}); ok {
		decision.Approved, decision.Reason, err = remote.RequestApprovalWhenReady(ctx, req, func() { requested(false) })
	} else {
		requested(false)
		decision.Approved, decision.Reason, err = a.RequestApproval(ctx, req)
	}
	emit(Event{Type: EventApprovalResolved, TurnIdx: turn, ApprovalID: req.ApprovalID, ToolCallID: req.ToolCallID, ToolName: req.ToolName, Approved: &decision.Approved, Reason: decision.Reason})
	return decision, err
}
