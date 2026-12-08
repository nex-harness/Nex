package computer

import (
	"fmt"
	"math"
	"strings"
)

// Mode controls how the Computer Use harness executes desktop operations.
type Mode string

const (
	ModeCompanion Mode = "companion"
	ModeHost      Mode = "host"
	ModeSandbox   Mode = "sandbox"
)

// Config controls Computer Use behavior on a Runner.
type Config struct {
	Enabled        bool `json:"enabled"`
	Mode           Mode `json:"mode"`
	MaxLongEdge    int  `json:"max_long_edge"`
	AutoScreenshot bool `json:"auto_screenshot"`
	StreamFPS      int  `json:"stream_fps"`
	StreamQuality  int  `json:"stream_quality"`
}

func DefaultConfig() Config {
	return Config{
		Enabled:        false,
		Mode:           ModeCompanion,
		MaxLongEdge:    1280,
		AutoScreenshot: true,
		StreamFPS:      4,
		StreamQuality:  65,
	}
}

func (c Config) Normalized() Config {
	out := c
	if out.Mode == "" {
		out.Mode = ModeCompanion
	}
	if out.MaxLongEdge <= 0 {
		out.MaxLongEdge = 1280
	}
	if out.MaxLongEdge < 320 {
		out.MaxLongEdge = 320
	}
	if out.MaxLongEdge > 3840 {
		out.MaxLongEdge = 3840
	}
	if out.StreamFPS <= 0 {
		out.StreamFPS = 4
	}
	if out.StreamFPS > 15 {
		out.StreamFPS = 15
	}
	if out.StreamQuality <= 0 {
		out.StreamQuality = 65
	}
	if out.StreamQuality > 100 {
		out.StreamQuality = 100
	}
	return out
}

// DisplayInfo describes a physical/logical monitor.
type DisplayInfo struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	X       int     `json:"x"`
	Y       int     `json:"y"`
	Width   int     `json:"width"`
	Height  int     `json:"height"`
	Scale   float64 `json:"scale"`
	Primary bool    `json:"primary"`
}

// WindowInfo describes the currently focused application window.
type WindowInfo struct {
	AppName  string `json:"app_name"`
	BundleID string `json:"bundle_id,omitempty"`
	Title    string `json:"title,omitempty"`
	PID      int    `json:"pid,omitempty"`
}

// PermissionsStatus reports OS-level Computer Use permissions.
type PermissionsStatus struct {
	ScreenRecording bool `json:"screen_recording"`
	Accessibility   bool `json:"accessibility"`
}

// CaptureResult holds a captured and scaled JPEG frame along with coordinate mapping metadata.
type CaptureResult struct {
	JPEG          []byte  `json:"-"`
	JPEGBase64    string  `json:"jpeg_base64,omitempty"`
	Width         int     `json:"width"`
	Height        int     `json:"height"`
	LogicalWidth  int     `json:"logical_width"`
	LogicalHeight int     `json:"logical_height"`
	Scale         float64 `json:"scale"`
	DisplayID     string  `json:"display_id,omitempty"`
}

// ScaleToLogical maps a coordinate from the scaled screenshot space back to the logical screen space.
func (c CaptureResult) ScaleToLogical(x, y float64) (int, int) {
	if c.Width <= 0 || c.Height <= 0 || c.LogicalWidth <= 0 || c.LogicalHeight <= 0 {
		return int(math.Round(x)), int(math.Round(y))
	}
	lx := x * float64(c.LogicalWidth) / float64(c.Width)
	ly := y * float64(c.LogicalHeight) / float64(c.Height)
	return int(math.Round(lx)), int(math.Round(ly))
}

// HandoffState mirrors browser.HandoffState for human-in-the-loop pauses.
type HandoffState struct {
	SessionID string `json:"session_id"`
	StreamID  string `json:"stream_id,omitempty"`
	State     string `json:"state"` // "awaiting_human" | "resumed" | "cancelled"
	Reason    string `json:"reason,omitempty"`
	Message   string `json:"message,omitempty"`
}

// SessionStatePayload is emitted via computer.state to keep Web UI in sync.
type SessionStatePayload struct {
	SessionID     string        `json:"session_id"`
	StreamID      string        `json:"stream_id"`
	Active        bool          `json:"active"`
	Streaming     bool          `json:"streaming"`
	Mode          Mode          `json:"mode"`
	DisplayID     string        `json:"display_id,omitempty"`
	Width         int           `json:"width,omitempty"`
	Height        int           `json:"height,omitempty"`
	LogicalWidth  int           `json:"logical_width,omitempty"`
	LogicalHeight int           `json:"logical_height,omitempty"`
	ActiveWindow  *WindowInfo   `json:"active_window,omitempty"`
	Handoff       *HandoffState `json:"handoff,omitempty"`
}

// ProbeResult is returned by computer.probe to report Runner readiness.
type ProbeResult struct {
	Available       bool              `json:"available"`
	Mode            Mode              `json:"mode"`
	CompanionReady  bool              `json:"companion_ready"`
	SocketPath      string            `json:"socket_path,omitempty"`
	Permissions     PermissionsStatus `json:"permissions"`
	Displays        []DisplayInfo     `json:"displays,omitempty"`
	Message         string            `json:"message,omitempty"`
}

// InputEvent is sent from Web UI to inject remote mouse/wheel/keyboard events.
type InputEvent struct {
	SessionID  string  `json:"session_id,omitempty"`
	StreamID   string  `json:"stream_id,omitempty"`
	Kind       string  `json:"kind"` // "mouse" | "wheel" | "key"
	Type       string  `json:"type,omitempty"`
	X          float64 `json:"x,omitempty"`
	Y          float64 `json:"y,omitempty"`
	Button     string  `json:"button,omitempty"`
	ClickCount int     `json:"click_count,omitempty"`
	DeltaX     float64 `json:"delta_x,omitempty"`
	DeltaY     float64 `json:"delta_y,omitempty"`
	Key        string  `json:"key,omitempty"`
	Text       string  `json:"text,omitempty"`
	Modifiers  int     `json:"modifiers,omitempty"`
}

// ControlRequest is sent from Web UI via computer.control.
type ControlRequest struct {
	SessionID string `json:"session_id,omitempty"`
	StreamID  string `json:"stream_id,omitempty"`
	Action    string `json:"action"` // "stream_start" | "stream_stop" | "emergency_stop" | "get_state"
	DisplayID string `json:"display_id,omitempty"`
	FPS       int    `json:"fps,omitempty"`
	Quality   int    `json:"quality,omitempty"`
}

// Error codes.
const (
	ErrDisabled         = "computer_disabled"
	ErrPermissionDenied = "permission_denied"
	ErrBridgeOffline    = "companion_offline"
	ErrInvalidArgs      = "invalid_arguments"
	ErrExecutionError   = "execution_error"
	ErrHandoffCancelled = "handoff_cancelled"
)

type ComputerError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *ComputerError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func newError(code, msg string) *ComputerError {
	return &ComputerError{Code: code, Message: strings.TrimSpace(msg)}
}
