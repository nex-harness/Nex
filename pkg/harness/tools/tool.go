package tools

import (
	"context"
	"encoding/json"
	"path/filepath"

	"github.com/nex-harness/nex/pkg/ai"
)

// UpdateFunc streams live execution output (e.g. bash stdout chunks) to the Agent Loop.
type UpdateFunc func(delta string)

// Result captures the structured output of a tool invocation.
type Result struct {
	Output      string            `json:"output"`
	ExtraBlocks []ai.ContentBlock `json:"extra_blocks,omitempty"`
	IsError     bool              `json:"is_error,omitempty"`
	Diff        string            `json:"diff,omitempty"`
	Additions   int               `json:"additions,omitempty"`
	Deletions   int               `json:"deletions,omitempty"`
	Metadata    map[string]any    `json:"metadata,omitempty"`
}

// Tool defines the unified interface for built-in, plugin, and MCP-backed tools.
type Tool interface {
	Name() string
	Category() string // "system" | "mcp" | "plugin"
	Definition() ai.ToolDefinition
	IsReadOnly(rawArgs json.RawMessage) bool
	Execute(ctx context.Context, workDir string, rawArgs json.RawMessage, onUpdate UpdateFunc) (Result, error)
}

// ArgSanitizer may be implemented by tools that accept sensitive values (e.g. passwords)
// so persisted assistant messages, approval prompts, and tool_execution_start events
// redact secret fields while tool execution still receives the original arguments.
type ArgSanitizer interface {
	SanitizeArgs(rawArgs json.RawMessage) json.RawMessage
}

// ResolvePath resolves targetPath relative to workDir when not already absolute.
func ResolvePath(workDir, targetPath string) string {
	if filepath.IsAbs(targetPath) {
		return filepath.Clean(targetPath)
	}
	if workDir == "" {
		return filepath.Clean(targetPath)
	}
	return filepath.Clean(filepath.Join(workDir, targetPath))
}

// DefaultCodingTools returns the core orthogonal coding tools inspired by pi-agent
// (including per-session FileStateTracker, BackgroundTaskManager, TodoStore, and WebFetch).
func DefaultCodingTools() []Tool {
	list, _ := DefaultCodingToolsWithCleanup()
	return list
}

// DefaultCodingToolsWithCleanup returns the per-session coding tools and a cleanup function
// that stops any lingering background shell tasks when the session run exits.
func DefaultCodingToolsWithCleanup() ([]Tool, func()) {
	bgMgr := NewBackgroundTaskManager()
	return DefaultCodingToolsWithBackground(bgMgr, nil), bgMgr.StopAll
}

// DefaultCodingToolsWithBackground builds coding tools wired to an existing session-scoped BackgroundTaskManager
// and optional fallback stopper (for background subagents).
func DefaultCodingToolsWithBackground(bgMgr *BackgroundTaskManager, extraStop func(taskID string) (bool, error)) []Tool {
	return DefaultCodingToolsWithSessionState(bgMgr, nil, extraStop)
}

// DefaultCodingToolsWithSessionState builds coding tools wired to session-scoped BackgroundTaskManager
// and FileStateTracker so read/edit state persists across turns within the same session.
func DefaultCodingToolsWithSessionState(bgMgr *BackgroundTaskManager, tracker *FileStateTracker, extraStop func(taskID string) (bool, error)) []Tool {
	todoStore := NewTodoStore()
	if tracker == nil {
		tracker = NewFileStateTracker()
	}
	if bgMgr == nil {
		bgMgr = NewBackgroundTaskManager()
	}
	return []Tool{
		NewReadToolWithTracker(tracker),
		NewWriteToolWithTracker(tracker),
		NewEditToolWithTracker(tracker),
		NewBashToolWithBackground(bgMgr),
		NewGrepTool(),
		NewGlobTool(),
		NewTodoWriteTool(todoStore),
		NewTodoReadTool(todoStore),
		NewWebFetchTool(),
		NewWebSearchTool(),
		NewEnterPlanModeTool(),
		NewExitPlanModeTool(),
		NewTaskOutputTool(bgMgr),
		NewTaskStopToolWithFallback(bgMgr, extraStop),
	}
}
