// Package acp connects Nex to installed Agent Client Protocol v1 programs.
package acp

import (
	"context"
	"encoding/json"
	"strings"
)

type Config struct {
	RunnerID     string       `json:"runner_id"`
	AgentID      string       `json:"agent_id"`
	Name         string       `json:"name,omitempty"`
	Command      string       `json:"command,omitempty"`
	UsageCommand string       `json:"usage_command,omitempty"`
	Enabled      bool         `json:"enabled"`
	Tools        []string     `json:"tools"`
	Probe        *ProbeResult `json:"probe,omitempty"`
	Usage        *UsageResult `json:"usage,omitempty"`
}

type UsageBucket struct {
	ID                string  `json:"id,omitempty"`
	Name              string  `json:"name"`
	Window            string  `json:"window,omitempty"`
	RemainingFraction float64 `json:"remaining_fraction"`
	RemainingPercent  float64 `json:"remaining_percent,omitempty"`
	ResetAt           string  `json:"reset_at,omitempty"`
	ResetAfterSeconds int64   `json:"reset_after_seconds,omitempty"`
}

type UsageGroup struct {
	Name        string        `json:"name"`
	Description string        `json:"description,omitempty"`
	Buckets     []UsageBucket `json:"buckets"`
}

type UsageResult struct {
	AgentID              string          `json:"agent_id,omitempty"`
	Supported            bool            `json:"supported"`
	OK                   bool            `json:"ok"`
	Command              string          `json:"command,omitempty"`
	FetchedAt            string          `json:"fetched_at"`
	Account              string          `json:"account,omitempty"`
	Plan                 string          `json:"plan,omitempty"`
	RawText              string          `json:"raw_text,omitempty"`
	RawJSON              json.RawMessage `json:"raw_json,omitempty"`
	Groups               []UsageGroup    `json:"groups,omitempty"`
	MinRemainingFraction *float64        `json:"min_remaining_fraction,omitempty"`
	NextResetAt          string          `json:"next_reset_at,omitempty"`
	Error                string          `json:"error,omitempty"`
}

type Option struct {
	Value string `json:"value"`
	Name  string `json:"name"`
}

type ModeOption struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type ProbeResult struct {
	Name            string   `json:"name"`
	Version         string   `json:"version"`
	ProtocolVersion int      `json:"protocol_version"`
	AuthMethods     []string `json:"auth_methods"`
	Installed       bool     `json:"installed"`
	Authenticated   bool     `json:"authenticated"`
	Account         string   `json:"account,omitempty"`
	Plan            string   `json:"plan,omitempty"`
	LoginCommand    string   `json:"login_command,omitempty"`
	InstallCommand  string   `json:"install_command,omitempty"`
	Image           bool     `json:"image"`
	Audio           bool     `json:"audio"`
	HTTP            bool     `json:"http"`
	Resume          bool     `json:"resume"`
	Load            bool     `json:"load"`
	Fork            bool     `json:"fork,omitempty"`
	Models          []Option     `json:"models"`
	Efforts         []Option     `json:"efforts"`
	Modes           []ModeOption `json:"modes"`
	CurrentMode     string       `json:"current_mode,omitempty"`
	Error           string       `json:"error,omitempty"`
}

type InstallResult struct {
	Installed bool   `json:"installed"`
	Command   string `json:"command,omitempty"`
	Output    string `json:"output,omitempty"`
	Error     string `json:"error,omitempty"`
}

type LoginResult struct {
	Started   bool   `json:"started"`
	URL       string `json:"url,omitempty"`
	Code      string `json:"code,omitempty"`
	Command   string `json:"command,omitempty"`
	Message   string `json:"message,omitempty"`
	Error     string `json:"error,omitempty"`
}

type Handler func(context.Context, string, json.RawMessage) (any, error)

// BuiltinAgentIDs lists the built-in ACP agent presets supported out of the box.
var BuiltinAgentIDs = []string{"grok", "agy", "claude", "codex"}

func IsBuiltinAgent(id string) bool {
	switch id {
	case "grok", "agy", "claude", "codex":
		return true
	default:
		return false
	}
}

// ValidAgent reports whether id is a valid built-in or custom ACP agent identifier.
// Custom IDs must be lowercase ASCII alphanumerics with optional '-' or '_' (2-48 chars)
// and must not contain ':'.
func ValidAgent(id string) bool {
	if IsBuiltinAgent(id) {
		return true
	}
	id = strings.TrimSpace(id)
	if len(id) < 2 || len(id) > 48 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLower && !isDigit {
			return false
		}
		if !isLower && !isDigit && c != '-' && c != '_' {
			return false
		}
	}
	return true
}
