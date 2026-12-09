package display

import (
	"github.com/nex-harness/nex/pkg/protocol"
)

// TargetKind selects whether a display session captures the host desktop or a headed browser window.
type TargetKind string

const (
	TargetDesktop TargetKind = "desktop"
	TargetBrowser TargetKind = "browser"
)

// TransportMode indicates whether media flows over WebRTC or falls back to WS MJPEG.
type TransportMode string

const (
	TransportWebRTC        TransportMode = "webrtc"
	TransportMJPEGFallback TransportMode = "mjpeg_fallback"
)

// CodecCapability describes one video codec supported by nex-display.
type CodecCapability struct {
	Codec    string `json:"codec"`    // "h264" | "h265" | "av1"
	Accel    string `json:"accel"`    // "hardware" | "software"
	Encoder  string `json:"encoder"`  // e.g. "videotoolbox", "vaapi", "nvenc", "openh264"
	Priority int    `json:"priority"` // higher = preferred
}

// DisplayInfo describes a physical or virtual monitor exposed by nex-display.
type DisplayInfo struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	X              int     `json:"x"`
	Y              int     `json:"y"`
	Width          int     `json:"width"`                     // logical points
	Height         int     `json:"height"`                    // logical points
	PhysicalWidth  int     `json:"physical_width,omitempty"`  // native backing pixels (e.g. 3840 on 4K HiDPI)
	PhysicalHeight int     `json:"physical_height,omitempty"` // native backing pixels (e.g. 2160 on 4K HiDPI)
	ScaleFactor    float64 `json:"scale_factor"`              // e.g. 2.0 on Retina
	Primary        bool    `json:"primary"`
}

// WindowInfo describes the currently focused application window.
type WindowInfo struct {
	AppName  string `json:"app_name"`
	BundleID string `json:"bundle_id,omitempty"`
	Title    string `json:"title,omitempty"`
	PID      int    `json:"pid,omitempty"`
}

// CursorInfo reports the logical mouse cursor position and system cursor shape.
type CursorInfo struct {
	X     int    `json:"x"`
	Y     int    `json:"y"`
	Shape string `json:"shape,omitempty"` // "default" | "pointer" | "text" | "grab" | "crosshair"
}

// PermissionsStatus reports OS-level display capture & input permissions.
type PermissionsStatus struct {
	ScreenRecording bool `json:"screen_recording"`
	Accessibility   bool `json:"accessibility"`
}

// ReadyPayload is emitted by nex-display right after accepting an IPC connection.
type ReadyPayload struct {
	Version     string            `json:"version"`
	Backend     string            `json:"backend"` // "macos_sck" | "linux_wayland" | "windows_wgc" | "fallback"
	HasGPU      bool              `json:"has_gpu"`
	Codecs      []CodecCapability `json:"codecs"`
	Displays    []DisplayInfo     `json:"displays"`
	Permissions PermissionsStatus `json:"permissions"`
}

// SnapshotResult holds a lossless PNG (for Agent tool calls) or JPEG (for MJPEG fallback) frame.
type SnapshotResult struct {
	Format        string  `json:"format"` // "png" | "jpeg"
	Data          []byte  `json:"-"`
	Width         int     `json:"width"`          // image pixel width
	Height        int     `json:"height"`         // image pixel height
	LogicalWidth  int     `json:"logical_width"`  // logical screen width (HiDPI normalized)
	LogicalHeight int     `json:"logical_height"` // logical screen height
	ScaleFactor   float64 `json:"scale_factor"`
	DisplayID     string  `json:"display_id,omitempty"`
}

// Config controls DisplayManager + WebRTCEngine runtime settings on a Runner.
type Config struct {
	ComputerEnabled      bool                       `json:"computer_enabled"`
	BrowserWebRTCEnabled bool                       `json:"browser_webrtc_enabled"`
	CodecPreference      string                     `json:"codec_preference"` // "auto" | "h264" | "h265" | "av1"
	MaxFPS               int                        `json:"max_fps"`          // 30 | 60
	MaxBitrateKbps       int                        `json:"max_bitrate_kbps"` // e.g. 6000
	AutoScreenshot       bool                       `json:"auto_screenshot"`
	FallbackMaxLongEdge  int                        `json:"fallback_max_long_edge"`
	FallbackStreamFPS    int                        `json:"fallback_stream_fps"`
	FallbackQuality      int                        `json:"fallback_quality"`
	ICEServers           []protocol.ICEServerConfig `json:"ice_servers,omitempty"`
	DownloadMirror       string                     `json:"download_mirror,omitempty"`
}

func DefaultConfig() Config {
	return Config{
		ComputerEnabled:      true,
		BrowserWebRTCEnabled: true,
		CodecPreference:      "auto",
		MaxFPS:               30,
		MaxBitrateKbps:       6000,
		AutoScreenshot:       true,
		FallbackMaxLongEdge:  1280,
		FallbackStreamFPS:    4,
		FallbackQuality:      65,
		ICEServers:           []protocol.ICEServerConfig{{URLs: []string{"stun:stun.l.google.com:19302"}}},
	}
}

func (c Config) Normalized() Config {
	out := c
	if out.CodecPreference == "" {
		out.CodecPreference = "auto"
	}
	if out.MaxFPS <= 0 {
		out.MaxFPS = 30
	}
	if out.MaxFPS > 60 {
		out.MaxFPS = 60
	}
	if out.MaxBitrateKbps <= 0 {
		out.MaxBitrateKbps = 6000
	}
	if out.FallbackMaxLongEdge <= 0 {
		out.FallbackMaxLongEdge = 1280
	}
	if out.FallbackStreamFPS <= 0 {
		out.FallbackStreamFPS = 4
	}
	if out.FallbackQuality <= 0 || out.FallbackQuality > 100 {
		out.FallbackQuality = 65
	}
	return out
}

// ProbeResult is returned by display.probe (and computer.probe alias).
type ProbeResult struct {
	Platform       string            `json:"platform,omitempty"` // "darwin" | "linux" | "windows"
	Arch           string            `json:"arch,omitempty"`     // "arm64" | "amd64"
	Installed      bool              `json:"installed"`
	Available      bool              `json:"available"`
	CompanionReady bool              `json:"companion_ready"`
	Version        string            `json:"version,omitempty"`
	LatestVersion  string            `json:"latest_version,omitempty"`
	Backend        string            `json:"backend,omitempty"`
	SocketPath     string            `json:"socket_path,omitempty"`
	InstallHint    string            `json:"install_hint,omitempty"`
	HasGPU         bool              `json:"has_gpu"`
	Codecs         []CodecCapability `json:"codecs,omitempty"`
	Displays       []DisplayInfo     `json:"displays,omitempty"`
	Permissions    PermissionsStatus `json:"permissions"`
	Message        string            `json:"message,omitempty"`
}

// SessionStartRequest is sent by clients via display.session.start.
type SessionStartRequest struct {
	SessionID  string     `json:"session_id,omitempty"`
	StreamID   string     `json:"stream_id,omitempty"`
	TargetKind TargetKind `json:"target_kind,omitempty"` // "desktop" | "browser"
	DisplayID  string     `json:"display_id,omitempty"`
	TabID      string     `json:"tab_id,omitempty"`
	Codec      string     `json:"codec,omitempty"` // "auto" | "h264" | "h265" | "av1"
	MaxFPS     int        `json:"max_fps,omitempty"`
	Width      int        `json:"width,omitempty"`
	Height     int        `json:"height,omitempty"`
}

// SessionUpdateRequest adjusts an active display stream's target monitor, resolution, or FPS on the fly.
type SessionUpdateRequest struct {
	SessionID string        `json:"session_id,omitempty"`
	StreamID  string        `json:"stream_id,omitempty"`
	DisplayID string        `json:"display_id,omitempty"`
	Width     int           `json:"width,omitempty"`  // 0 = native display width
	Height    int           `json:"height,omitempty"` // 0 = native display height
	MaxFPS    int           `json:"max_fps,omitempty"`
	Transport TransportMode `json:"transport,omitempty"`
}

// SessionStopRequest is sent by clients via display.session.stop.
type SessionStopRequest struct {
	SessionID string `json:"session_id,omitempty"`
	StreamID  string `json:"stream_id,omitempty"`
}

// HandoffState tracks a human-in-the-loop pause across desktop or browser sessions.
type HandoffState struct {
	SessionID  string     `json:"session_id"`
	StreamID   string     `json:"stream_id,omitempty"`
	TargetKind TargetKind `json:"target_kind,omitempty"`
	State      string     `json:"state"` // "awaiting_human" | "resumed" | "cancelled"
	Reason     string     `json:"reason,omitempty"`
	Message    string     `json:"message,omitempty"`
}

// SessionStatePayload is emitted via display.state (and mirrored to computer.state).
type SessionStatePayload struct {
	SessionID     string                     `json:"session_id"`
	StreamID      string                     `json:"stream_id"`
	TargetKind    TargetKind                 `json:"target_kind"`
	Transport     TransportMode              `json:"transport"` // "webrtc" | "mjpeg_fallback"
	Codec         string                     `json:"codec,omitempty"`
	Active        bool                       `json:"active"`
	Streaming     bool                       `json:"streaming"`
	DisplayID     string                     `json:"display_id,omitempty"`
	Displays      []DisplayInfo              `json:"displays,omitempty"`
	Width         int                        `json:"width,omitempty"`
	Height        int                        `json:"height,omitempty"`
	LogicalWidth  int                        `json:"logical_width,omitempty"`
	LogicalHeight int                        `json:"logical_height,omitempty"`
	ScaleFactor   float64                    `json:"scale_factor,omitempty"`
	FPS           int                        `json:"fps,omitempty"`
	ICEServers    []protocol.ICEServerConfig `json:"ice_servers,omitempty"`
	ActiveWindow  *WindowInfo                `json:"active_window,omitempty"`
	Handoff       *HandoffState              `json:"handoff,omitempty"`
}

// WebRTCOfferPayload carries an SDP offer for a display stream.
type WebRTCOfferPayload struct {
	SessionID  string                     `json:"session_id,omitempty"`
	StreamID   string                     `json:"stream_id"`
	SDP        string                     `json:"sdp"`
	Type       string                     `json:"type,omitempty"` // "offer"
	ICEServers []protocol.ICEServerConfig `json:"ice_servers,omitempty"`
}

// WebRTCAnswerPayload carries an SDP answer for a display stream.
type WebRTCAnswerPayload struct {
	SessionID string `json:"session_id,omitempty"`
	StreamID  string `json:"stream_id"`
	SDP       string `json:"sdp"`
	Type      string `json:"type,omitempty"` // "answer"
	Codec     string `json:"codec,omitempty"`
}

// WebRTCICEPayload exchanges trickle ICE candidates for a display stream.
type WebRTCICEPayload struct {
	SessionID string `json:"session_id,omitempty"`
	StreamID  string `json:"stream_id"`
	Candidate string `json:"candidate"`
	SDPMid    string `json:"sdp_mid,omitempty"`
	MLineIdx  *uint16 `json:"sdp_mline_index,omitempty"`
}

// InputEvent is sent over RTCDataChannel ("nex-input") or WS fallback display.input.
type InputEvent struct {
	SessionID  string  `json:"session_id,omitempty"`
	StreamID   string  `json:"stream_id,omitempty"`
	Kind       string  `json:"kind"` // "mouse" | "wheel" | "key" | "text_commit" | "clipboard_set" | "viewport_resize"
	Type       string  `json:"type,omitempty"`
	X          float64 `json:"x,omitempty"`          // logical X (or normalized if Normalized=true)
	Y          float64 `json:"y,omitempty"`          // logical Y
	NormX      float64 `json:"norm_x,omitempty"`     // optional 0.0-1.0 normalized X
	NormY      float64 `json:"norm_y,omitempty"`     // optional 0.0-1.0 normalized Y
	Normalized bool    `json:"normalized,omitempty"` // if true, map NormX/NormY using logical display size
	Button     string  `json:"button,omitempty"`
	ClickCount int     `json:"click_count,omitempty"`
	DeltaX     float64 `json:"delta_x,omitempty"`
	DeltaY     float64 `json:"delta_y,omitempty"`
	Key        string  `json:"key,omitempty"`
	Code       string  `json:"code,omitempty"`
	Text       string  `json:"text,omitempty"`
	Modifiers  int     `json:"modifiers,omitempty"`
	Width      int     `json:"width,omitempty"`
	Height     int     `json:"height,omitempty"`
	DPR        float64 `json:"dpr,omitempty"`
}
