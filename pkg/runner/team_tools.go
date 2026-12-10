package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/protocol"
)

type teamTaskBoardTool struct {
	wiring        *DefaultRuntimeWiring
	rootSessionID string
	sessionID     string
}

func (t *teamTaskBoardTool) Name() string                      { return "team_task_board" }
func (t *teamTaskBoardTool) Category() string                  { return "system" }
func (t *teamTaskBoardTool) IsReadOnly(args json.RawMessage) bool {
	var a struct {
		Action string `json:"action"`
	}
	_ = json.Unmarshal(args, &a)
	return strings.EqualFold(strings.TrimSpace(a.Action), "list")
}

func (t *teamTaskBoardTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{
		Name:        "team_task_board",
		Category:    "system",
		Description: "Create, list, claim, or update shared tasks on the Teamwork Task Board so the coordinator and subagents across runners share an auditable plan.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"action": {"type": "string", "enum": ["create", "list", "claim", "update"], "description": "Board operation to execute"},
				"task_id": {"type": "string", "description": "Target task ID (required for claim / update)"},
				"title": {"type": "string", "description": "Short task title (required for create)"},
				"description": {"type": "string", "description": "Detailed task requirements"},
				"status": {"type": "string", "enum": ["pending", "in_progress", "completed", "failed", "blocked"], "description": "Task status for update"},
				"depends_on": {"type": "array", "items": {"type": "string"}, "description": "Prerequisite task IDs"},
				"result_summary": {"type": "string", "description": "Concise completion or blocker summary"}
			},
			"required": ["action"]
		}`),
	}
}

func (t *teamTaskBoardTool) Execute(ctx context.Context, _ string, rawArgs json.RawMessage, _ tools.UpdateFunc) (tools.Result, error) {
	if t.wiring == nil || t.wiring.node == nil || !t.wiring.node.IsOnline() {
		return tools.Result{Output: "team_task_board requires an online Server connection", IsError: true}, nil
	}
	var args struct {
		Action        string   `json:"action"`
		TaskID        string   `json:"task_id"`
		Title         string   `json:"title"`
		Description   string   `json:"description"`
		Status        string   `json:"status"`
		DependsOn     []string `json:"depends_on"`
		ResultSummary string   `json:"result_summary"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return tools.Result{Output: "invalid arguments: " + err.Error(), IsError: true}, nil
	}

	reqPayload := protocol.TeamBoardOpPayload{
		Action:        strings.ToLower(strings.TrimSpace(args.Action)),
		RootSessionID: t.rootSessionID,
		TaskID:        args.TaskID,
		Title:         args.Title,
		Description:   args.Description,
		Status:        args.Status,
		DependsOn:     args.DependsOn,
		ResultSummary: args.ResultSummary,
	}
	if reqPayload.Action == "claim" || reqPayload.Action == "update" {
		reqPayload.AssigneeRunnerID = t.wiring.node.cfg.RunnerID
		reqPayload.AssigneeSessionID = t.sessionID
	}

	env, err := protocol.NewEnvelope(protocol.TypeTeamBoardOp, reqPayload)
	if err != nil {
		return tools.Result{Output: err.Error(), IsError: true}, nil
	}
	resp, err := t.wiring.node.CallServerRPC(ctx, env, 10*time.Second)
	if err != nil {
		return tools.Result{Output: err.Error(), IsError: true}, nil
	}
	var out protocol.TeamBoardResultPayload
	if err := json.Unmarshal(resp.Payload, &out); err != nil {
		return tools.Result{Output: err.Error(), IsError: true}, nil
	}
	if out.Error != "" || !out.OK {
		return tools.Result{Output: fmt.Sprintf("team_task_board failed: %s", out.Error), IsError: true}, nil
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	return tools.Result{Output: string(b)}, nil
}

type teamMailboxTool struct {
	wiring        *DefaultRuntimeWiring
	rootSessionID string
	sessionID     string
}

func (t *teamMailboxTool) Name() string                      { return "team_mailbox" }
func (t *teamMailboxTool) Category() string                  { return "system" }
func (t *teamMailboxTool) IsReadOnly(args json.RawMessage) bool {
	var a struct {
		Action string `json:"action"`
	}
	_ = json.Unmarshal(args, &a)
	act := strings.ToLower(strings.TrimSpace(a.Action))
	return act == "list" || act == "inbox"
}

func (t *teamMailboxTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{
		Name:        "team_mailbox",
		Category:    "system",
		Description: "Send or read peer messages in the Teamwork shared mailbox across sessions and runners (hand off findings, bug reports, or status notes).",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"action": {"type": "string", "enum": ["send", "list", "inbox", "mark_read"], "description": "Mailbox action ('inbox'/'list' reads messages; 'send' posts a message; 'mark_read' marks one read)"},
				"to_session_id": {"type": "string", "description": "Optional recipient session ID (omit to broadcast)"},
				"to_role": {"type": "string", "description": "Optional recipient role (e.g. 'worker', 'coordinator')"},
				"subject": {"type": "string", "description": "Short message subject"},
				"body": {"type": "string", "description": "Message body (required for send)"},
				"mail_id": {"type": "string", "description": "Mail ID (required for mark_read)"},
				"unread_only": {"type": "boolean", "description": "When true, filter inbox to unread messages only"}
			},
			"required": ["action"]
		}`),
	}
}

func (t *teamMailboxTool) Execute(ctx context.Context, _ string, rawArgs json.RawMessage, _ tools.UpdateFunc) (tools.Result, error) {
	if t.wiring == nil || t.wiring.node == nil || !t.wiring.node.IsOnline() {
		return tools.Result{Output: "team_mailbox requires an online Server connection", IsError: true}, nil
	}
	var args struct {
		Action      string `json:"action"`
		ToSessionID string `json:"to_session_id"`
		ToRole      string `json:"to_role"`
		Subject     string `json:"subject"`
		Body        string `json:"body"`
		MailID      string `json:"mail_id"`
		UnreadOnly  bool   `json:"unread_only"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return tools.Result{Output: "invalid arguments: " + err.Error(), IsError: true}, nil
	}
	act := strings.ToLower(strings.TrimSpace(args.Action))
	if act == "inbox" {
		act = "list"
	}

	env, err := protocol.NewEnvelope(protocol.TypeTeamMailboxOp, protocol.TeamMailboxOpPayload{
		Action:        act,
		RootSessionID: t.rootSessionID,
		MailID:        args.MailID,
		FromSessionID: t.sessionID,
		FromRunnerID:  t.wiring.node.cfg.RunnerID,
		ToSessionID:   args.ToSessionID,
		ToRole:        args.ToRole,
		Subject:       args.Subject,
		Body:          args.Body,
		UnreadOnly:    args.UnreadOnly,
	})
	if err != nil {
		return tools.Result{Output: err.Error(), IsError: true}, nil
	}
	resp, err := t.wiring.node.CallServerRPC(ctx, env, 10*time.Second)
	if err != nil {
		return tools.Result{Output: err.Error(), IsError: true}, nil
	}
	var out protocol.TeamMailboxResultPayload
	if err := json.Unmarshal(resp.Payload, &out); err != nil {
		return tools.Result{Output: err.Error(), IsError: true}, nil
	}
	if out.Error != "" || !out.OK {
		return tools.Result{Output: fmt.Sprintf("team_mailbox failed: %s", out.Error), IsError: true}, nil
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	return tools.Result{Output: string(b)}, nil
}
