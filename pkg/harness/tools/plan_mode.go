package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nex-harness/nex/pkg/ai"
)

type exitPlanModeTool struct{}

// NewExitPlanModeTool creates the `exit_plan_mode` tool used in Plan Mode to submit a structured
// implementation plan for user review and approval before executing any workspace edits.
func NewExitPlanModeTool() Tool { return &exitPlanModeTool{} }

func (t *exitPlanModeTool) Name() string                    { return "exit_plan_mode" }
func (t *exitPlanModeTool) Category() string                { return "system" }
func (t *exitPlanModeTool) ParallelSafe() bool              { return false }
func (t *exitPlanModeTool) IsReadOnly(json.RawMessage) bool { return true }

func (t *exitPlanModeTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{
		Name:     "exit_plan_mode",
		Category: "system",
		Description: "Present your completed implementation plan for user review and approval while in Plan Mode. " +
			"Only available while the session is in plan mode. " +
			"Call this once you have finished read-only exploration and written a clear, actionable plan citing exact " +
			"file_path:line_number references, design choices, trade-offs, and verification steps. " +
			"If key requirements or architectural choices are still ambiguous, call ask_user_question to clarify " +
			"before finalizing the plan. After calling it, present a concise summary and wait for user approval before editing files.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"title": {
					"type": "string",
					"description": "Concise title summarizing the proposed plan."
				},
				"plan_markdown": {
					"type": "string",
					"description": "Full Markdown implementation plan including target files (with file_path:line_number references), key changes, trade-offs, risks, and test/verification steps."
				}
			},
			"required": ["plan_markdown"]
		}`),
	}
}

func (t *exitPlanModeTool) Execute(_ context.Context, _ string, rawArgs json.RawMessage, _ UpdateFunc) (Result, error) {
	var args struct {
		Title        string `json:"title"`
		PlanMarkdown string `json:"plan_markdown"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return Result{Output: "invalid exit_plan_mode arguments: " + err.Error(), IsError: true}, nil
	}
	plan := strings.TrimSpace(args.PlanMarkdown)
	if plan == "" {
		return Result{Output: "plan_markdown is required", IsError: true}, nil
	}
	title := strings.TrimSpace(args.Title)
	if title == "" {
		title = "Implementation Plan"
	}
	return Result{
		Output: fmt.Sprintf("Plan submitted for user approval: %s\n\nPresent a concise summary to the user and wait for approval before making edits.", title),
		Metadata: map[string]any{
			"kind":          "plan_proposal",
			"title":         title,
			"plan_markdown": plan,
		},
	}, nil
}

type enterPlanModeTool struct{}

// NewEnterPlanModeTool creates the `enter_plan_mode` tool. It lets the model switch the
// session into read-only Plan Mode on its own — a tightening only, never a way to grant
// itself write access. Use it when the user asks to plan first, or when the model judges
// that a task needs an approved plan before any edit.
func NewEnterPlanModeTool() Tool { return &enterPlanModeTool{} }

func (t *enterPlanModeTool) Name() string                    { return "enter_plan_mode" }
func (t *enterPlanModeTool) Category() string                { return "system" }
func (t *enterPlanModeTool) ParallelSafe() bool              { return false }
func (t *enterPlanModeTool) IsReadOnly(json.RawMessage) bool { return true }

func (t *enterPlanModeTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{
		Name:     "enter_plan_mode",
		Category: "system",
		Description: "Switch this session into read-only Plan Mode to explore, align on design, and get user approval before modifying files. " +
			"Use proactively before editing whenever a task is non-trivial: new features, multi-file or architectural changes, " +
			"tasks with multiple valid approaches or trade-offs, unclear requirements, or when the user asks for a plan first. " +
			"Skip it for small, localized, unambiguous edits (e.g., typo or single-function fixes), pure read-only questions, or autonomous runs (such as /goal or scheduled tasks). " +
			"In Plan Mode mutating tools are blocked: inspect the codebase with read-only tools, clarify key ambiguities or trade-offs " +
			"with ask_user_question, then call exit_plan_mode with a concrete plan and wait for user approval before editing. " +
			"Only tightens permissions — never grants write access.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"reason": {
					"type": "string",
					"description": "Short reason for entering plan mode (optional)."
				}
			}
		}`),
	}
}

func (t *enterPlanModeTool) Execute(_ context.Context, _ string, rawArgs json.RawMessage, _ UpdateFunc) (Result, error) {
	var args struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(rawArgs, &args)
	out := "Plan mode enabled: mutating tools are now blocked. Explore with read-only tools, clarify ambiguous requirements with ask_user_question, then call exit_plan_mode with a structured plan and wait for user approval."
	if reason := strings.TrimSpace(args.Reason); reason != "" {
		out = "Plan mode enabled (" + reason + "): mutating tools are now blocked. Explore with read-only tools, clarify ambiguous requirements with ask_user_question, then call exit_plan_mode with a structured plan and wait for user approval."
	}
	return Result{
		Output: out,
		Metadata: map[string]any{
			"kind":   "enter_plan_mode",
			"reason": strings.TrimSpace(args.Reason),
		},
	}, nil
}
