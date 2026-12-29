package agent

import (
	"context"
	"encoding/json"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/store"
)

// EventType enumerates fine-grained lifecycle events emitted by the Agent Loop.
type EventType string

const (
	EventAgentStart          EventType = "agent_start"
	EventAgentEnd            EventType = "agent_end"
	EventTurnStart           EventType = "turn_start"
	EventTurnEnd             EventType = "turn_end"
	EventMessageStart        EventType = "message_start"
	EventMessageUpdate       EventType = "message_update"
	EventMessageEnd          EventType = "message_end"
	EventToolExecutionStart  EventType = "tool_execution_start"
	EventToolExecutionUpdate EventType = "tool_execution_update"
	EventToolExecutionEnd    EventType = "tool_execution_end"
	EventApprovalRequested   EventType = "approval_requested"
	EventApprovalResolved    EventType = "approval_resolved"
	EventPermissionModeChanged EventType = "permission_mode_changed"
	EventUIPromptRequested   EventType = "ui_prompt_requested"
	EventUIPromptResolved    EventType = "ui_prompt_resolved"
	EventUIStatusUpdated        EventType = "ui_status_updated"
	EventSubagentProgress       EventType = "subagent_progress"
	EventBackgroundTasksUpdated EventType = "background_tasks_updated"
	EventCompaction             EventType = "compaction"
	EventGoalLifecycle          EventType = "goal_lifecycle"
	EventWorkflowStep           EventType = "workflow_step"
)

// WorkflowStepInfo carries structured progress for dynamic code workflows.
type WorkflowStepInfo struct {
	WorkflowName string `json:"workflow_name"`
	StepID       string `json:"step_id"`
	StepName     string `json:"step_name"`
	Status       string `json:"status"` // "running" | "completed" | "failed"
	DurationMS   int64  `json:"duration_ms,omitempty"`
	Output       string `json:"output,omitempty"`
	Error        string `json:"error,omitempty"`
}

// GoalLifecycleInfo carries structured lifecycle and verification metadata for EventGoalLifecycle.
type GoalLifecycleInfo struct {
	GoalID       string   `json:"goal_id"`
	Phase        string   `json:"phase"` // "started" | "round_start" | "verifying" | "round_verified" | "completed" | "failed" | "aborted" | "max_rounds" | "blocked"
	Objective    string   `json:"objective,omitempty"`
	Round        int      `json:"round,omitempty"`
	MaxRounds    int      `json:"max_rounds,omitempty"`
	Achieved     *bool    `json:"achieved,omitempty"`
	Verdict      string   `json:"verdict,omitempty"`
	MissingItems []string `json:"missing_items,omitempty"`
	NextStep     string   `json:"next_step,omitempty"`
	Error        string   `json:"error,omitempty"`
}

// CompactionInfo carries structured lifecycle and token-delta metadata for EventCompaction.
type CompactionInfo struct {
	Status         string `json:"status"` // "compacting" | "completed" | "skipped" | "failed"
	Reason         string `json:"reason,omitempty"`
	BeforeMessages int    `json:"before_messages,omitempty"`
	AfterMessages  int    `json:"after_messages,omitempty"`
	BeforeTokens   int    `json:"before_tokens,omitempty"`
	AfterTokens    int    `json:"after_tokens,omitempty"`
	Summary        string `json:"summary,omitempty"`
	Error          string `json:"error,omitempty"`
}

// Event represents a structured event emitted during an agent run.
type Event struct {
	Type              EventType            `json:"type"`
	TurnIdx           int                  `json:"turn_idx,omitempty"`
	DeltaKind         string               `json:"delta_kind,omitempty"` // "text" | "thinking" | "toolcall"
	Delta             string               `json:"delta,omitempty"`
	Message           *ai.Message          `json:"message,omitempty"`
	ToolCallID        string               `json:"tool_call_id,omitempty"`
	ToolName          string               `json:"tool_name,omitempty"`
	ToolArgs          json.RawMessage      `json:"tool_args,omitempty"`
	ToolResult        *tools.Result        `json:"tool_result,omitempty"`
	ApprovalID        string               `json:"approval_id,omitempty"`
	Approved          *bool                `json:"approved,omitempty"`
	Reason            string               `json:"reason,omitempty"`
	ApprovalDirectory     string `json:"approval_directory,omitempty"`
	ApprovalScopeKind     string `json:"approval_scope_kind,omitempty"`
	ApprovalScopeLabel    string `json:"approval_scope_label,omitempty"`
	ApprovalWarning       string `json:"approval_warning,omitempty"`
	CanSwitchToFullAccess bool   `json:"can_switch_to_full_access,omitempty"`
	// PermissionMode reflects a confirmed change in the running session.
	PermissionMode string `json:"permission_mode,omitempty"`
	Compaction            *CompactionInfo      `json:"compaction,omitempty"`
	CompactedMessages     []ai.Message         `json:"compacted_messages,omitempty"`
	PrunedToolResults     map[string]string    `json:"pruned_tool_results,omitempty"` // tool_call_id -> compact placeholder (for lightweight microcompact persistence)
	Goal                  *GoalLifecycleInfo   `json:"goal,omitempty"`
	WorkflowStep          *WorkflowStepInfo    `json:"workflow_step,omitempty"`
	Telemetry         *store.TurnTelemetry `json:"telemetry,omitempty"`
	UIStatusKey   string               `json:"ui_status_key,omitempty"`
	UIStatusBadge string               `json:"ui_status_badge,omitempty"`
	Error         string               `json:"error,omitempty"`
}

// EventSink consumes ordered Agent Loop events (for persistence, Outbox queueing, and live UI streaming).
type EventSink func(ev Event)

// PermissionMode defines how non-read-only tool calls are authorized.
type PermissionMode string

const (
	PermissionFullAccess  PermissionMode = "full_access"
	PermissionInteractive PermissionMode = "interactive"
	PermissionAutonomous  PermissionMode = "autonomous"
	PermissionReadOnly    PermissionMode = "read_only"
	PermissionPlan        PermissionMode = "plan"
)

// ClientSelectable excludes autonomous mode, reserved for scheduled jobs.
func (m PermissionMode) ClientSelectable() bool {
	switch m {
	case PermissionInteractive, PermissionFullAccess, PermissionReadOnly, PermissionPlan:
		return true
	}
	return false
}

// AllowsUnattendedWrites is shared by native tools and nested MCP calls.
func (m PermissionMode) AllowsUnattendedWrites() bool {
	return m == PermissionFullAccess || m == PermissionAutonomous
}

// ApprovalRequest describes a sensitive tool execution awaiting authorization.
type ApprovalRequest struct {
	ApprovalID         string          `json:"approval_id"`
	SessionID          string          `json:"session_id"`
	ToolCallID         string          `json:"tool_call_id"`
	ToolName           string          `json:"tool_name"`
	Arguments          json.RawMessage `json:"arguments"`
	ApprovalDirectory  string          `json:"approval_directory,omitempty"`
	ApprovalScopeKind  string          `json:"approval_scope_kind,omitempty"`
	ApprovalScopeValue string          `json:"-"`
	ApprovalScopeLabel string          `json:"approval_scope_label,omitempty"`
	ApprovalWarning    string          `json:"approval_warning,omitempty"`
}

// ApprovalDecision keeps a one-time approval distinct from session-scoped grants.
type ApprovalDecision struct {
	Approved         bool
	Reason           string
	ApproveDirectory bool
	ApproveScope     bool
}

// ApprovalScope describes an optional Runner-computed session grant scope (e.g.
// workspace edits, bash command prefix, or tool scope) and optional high-risk warning.
type ApprovalScope struct {
	Kind    string // "workspace_edits" | "command_prefix" | "tool" | "acp_always"
	Value   string // Runner-internal canonical grant key; never accepted from clients
	Label   string // Human-readable scope displayed in the approval UI
	Warning string // Optional high-risk warning shown in the approval UI
}

// ApprovalScopeGrants is an optional extension to ApprovalGrants that provides
// richer session-scoped grants (workspace edits, bash command prefixes, tools)
// and high-risk warnings without breaking simpler ApprovalGrants implementations.
type ApprovalScopeGrants interface {
	ApprovalScope(req ApprovalRequest) ApprovalScope
	RecordScopeApproval(req ApprovalRequest)
}

// Approver resolves interactive tool approval prompts (e.g., via Server -> Web/Mobile UI).
type Approver interface {
	RequestApproval(ctx context.Context, req ApprovalRequest) (approved bool, reason string, err error)
}

// ApprovalGrants remembers directory-level approvals so interactive mode stops
// re-prompting for every new file or subdirectory inside a folder the user already
// allowed. Implementations must be safe for concurrent use; a nil value disables
// the behaviour entirely.
type ApprovalGrants interface {
	// AutoApproved reports whether req is covered by a directory the user already
	// approved earlier in the same session, in which case no prompt is shown.
	AutoApproved(req ApprovalRequest) bool
	// ApprovalDirectory returns the eligible directory to show before approval.
	ApprovalDirectory(req ApprovalRequest) string
	// RecordApproval remembers an explicitly approved directory.
	RecordApproval(req ApprovalRequest)
}

// ToolCallDecision allows plugins/hooks to mutate arguments or block a tool invocation before execution.
type ToolCallDecision struct {
	Block       bool
	Reason      string
	UpdatedArgs json.RawMessage
}

// ToolResultMutation allows plugins/hooks to append diagnostics (e.g., auto-gofmt errors) after tool execution.
type ToolResultMutation struct {
	ReplaceOutput *string
	AppendText    string
}

// Hooks provides lifecycle interception points for the dual-layer Extension/Plugin engine (pkg/extension).
type Hooks interface {
	OnContextBuild(ctx context.Context, messages []ai.Message) ([]ai.Message, error)
	OnToolCall(ctx context.Context, toolName string, args json.RawMessage) (ToolCallDecision, error)
	OnToolResult(ctx context.Context, toolName string, args json.RawMessage, res tools.Result) (ToolResultMutation, error)
}

// SystemPromptHook is an optional extension hook interface allowing plugins to inspect or
// append dynamic sections to SystemSections before each LLM call (aligned with pi-agent).
type SystemPromptHook interface {
	OnSystemPrompt(ctx context.Context, sections []ai.SystemSection) ([]ai.SystemSection, error)
}

// TurnEndEvent carries structured outcome details at the end of an LLM turn.
type TurnEndEvent struct {
	TurnIdx           int
	StopReason        ai.StopReason
	Error             string
	IsIdleTimeout     bool
	IsRetryable       bool
	Aborted           bool
	IncompleteStream  bool
	Text              string
	Thinking          string
	ToolCallCount     int
	IsEmpty           bool
	Usage             ai.Usage
	WillStop          bool
	AutoContinueCount int
}

// TurnEndDecision allows a turn_end hook to request an automatic continuation.
type TurnEndDecision struct {
	Continue bool
	Message  string
	DelayMs  int
}

// TurnEndHook is an optional extension hook interface invoked at the end of each turn
// (including stream errors and normal completions) so plugins can observe or auto-continue.
type TurnEndHook interface {
	OnTurnEnd(ctx context.Context, ev TurnEndEvent) (TurnEndDecision, error)
}

// AgentStartEvent carries context at the beginning of a user-initiated agent run.
type AgentStartEvent struct {
	SessionID string
}

// AgentStartHook is an optional extension hook interface invoked once when Loop.Run begins,
// allowing stateful plugins (such as auto-continue counters) to reset per-run state when
// the user manually starts or resumes a conversation.
type AgentStartHook interface {
	OnAgentStart(ctx context.Context, ev AgentStartEvent) error
}

// AgentEndEvent summarizes the completed agent run for observation hooks.
type AgentEndEvent struct {
	Error             string
	Aborted           bool
	StopReason        ai.StopReason
	Text              string
	TurnCount         int
	AutoContinueCount int
}

// AgentEndHook is an optional extension hook interface invoked once when Loop.Run finishes.
type AgentEndHook interface {
	OnAgentEnd(ctx context.Context, ev AgentEndEvent) error
}
