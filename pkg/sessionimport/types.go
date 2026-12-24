package sessionimport

import (
	"github.com/nex-harness/nex/pkg/store"
)

// Source identifies the originating coding agent format for an imported conversation.
type Source string

const (
	SourceAuto   Source = "auto"
	SourceNex    Source = "nex"
	SourceClaude Source = "claude"
	SourceCodex  Source = "codex"
	SourcePi     Source = "pi"
	SourceZCode  Source = "zcode"
)

// DiscoveredSession is a lightweight summary of an external agent session found on disk.
type DiscoveredSession struct {
	ID            string `json:"id"`
	Source        Source `json:"source"` // "claude" | "codex" | "pi" | "zcode"
	FilePath      string `json:"file_path"`
	Title         string `json:"title"`
	WorkspacePath string `json:"workspace_path,omitempty"`
	Model         string `json:"model,omitempty"`
	MessageCount  int    `json:"message_count"`
	CreatedAt     int64  `json:"created_at"` // Unix ms
	UpdatedAt     int64  `json:"updated_at"` // Unix ms
	FileSize      int64  `json:"file_size"`
	Archived      bool   `json:"archived,omitempty"`
}

// DiscoverOptions controls external session scanning.
type DiscoverOptions struct {
	HomeDir       string
	Source        Source // "", "auto", "all" => scan all supported agents
	WorkspacePath string // optional substring/exact workspace filter
	Limit         int    // max sessions to return (default 200)
}

// ConvertedSession holds a normalized Nex session record and event stream produced from an external transcript.
type ConvertedSession struct {
	Source  Source               `json:"source"`
	Session store.SessionRecord  `json:"session"`
	Events  []store.SessionEvent `json:"events"`
	Model   string               `json:"model,omitempty"`
}
