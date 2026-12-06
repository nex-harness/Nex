package computer

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/protocol"
)

type streamHandle struct {
	streamID  string
	sessionID string
	displayID string
	cancel    context.CancelFunc
}

// Manager owns the Computer Use lifecycle on a Runner: driver selection (Swift companion
// over Unix socket with OS fallback), coordinate scaling, live screencast streaming,
// remote input dispatch, and human handoff.
type Manager struct {
	mu              sync.Mutex
	runnerID        string
	cfg             Config
	bridge          *BridgeClient
	fallback        Driver
	overrideDriver  Driver
	handoff         *HandoffController
	onState         func(SessionStatePayload)
	sendBinaryFrame func([]byte) error

	lastCapture map[string]CaptureResult // sessionID -> latest capture metadata for coordinate scaling
	streams     map[string]*streamHandle // streamID -> active stream loop
	closed      bool
}

func NewManager(
	runnerID string,
	onState func(SessionStatePayload),
	onHandoff func(HandoffState),
	sendBinaryFrame func([]byte) error,
) *Manager {
	return &Manager{
		runnerID:        runnerID,
		cfg:             DefaultConfig(),
		bridge:          NewBridgeClient(""),
		fallback:        newFallbackDriver(),
		handoff:         NewHandoffController(onHandoff),
		onState:         onState,
		sendBinaryFrame: sendBinaryFrame,
		lastCapture:     make(map[string]CaptureResult),
		streams:         make(map[string]*streamHandle),
	}
}

// SetDriver overrides the driver (primarily for unit tests).
func (m *Manager) SetDriver(d Driver) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.overrideDriver = d
}

// SetBridgeSocket overrides the companion UDS path (primarily for unit tests).
func (m *Manager) SetBridgeSocket(socketPath string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.bridge = NewBridgeClient(socketPath)
}

func (m *Manager) Config() Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

func (m *Manager) Enabled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg.Enabled
}

func (m *Manager) UpdateConfig(cfg Config) {
	m.mu.Lock()
	m.cfg = cfg.Normalized()
	m.mu.Unlock()
}

func (m *Manager) SessionTool(sessionID, workDir string) tools.Tool {
	return &ComputerTool{
		mgr:       m,
		sessionID: sessionID,
		workDir:   workDir,
	}
}

func (m *Manager) streamIDForSession(sessionID string) string {
	if strings.TrimSpace(sessionID) == "" {
		return "cu_" + m.runnerID
	}
	return "cu_" + sessionID
}

func (m *Manager) activeDriver(ctx context.Context) (Driver, bool) {
	m.mu.Lock()
	override := m.overrideDriver
	bridge := m.bridge
	fallback := m.fallback
	m.mu.Unlock()

	if override != nil {
		return override, true
	}
	if bridge != nil {
		pCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
		ok, _ := bridge.Ping(pCtx)
		cancel()
		if ok {
			return bridge, true
		}
	}
	return fallback, false
}

func (m *Manager) recordCapture(sessionID string, cap CaptureResult) {
	m.mu.Lock()
	m.lastCapture[sessionID] = cap
	m.mu.Unlock()
}

func (m *Manager) scaleCoord(sessionID string, x, y float64) (int, int) {
	m.mu.Lock()
	cap, ok := m.lastCapture[sessionID]
	m.mu.Unlock()
	if !ok {
		return int(x), int(y)
	}
	return cap.ScaleToLogical(x, y)
}

func (m *Manager) emitSessionState(sessionID string, active bool, cap *CaptureResult, win *WindowInfo) {
	if m.onState == nil {
		return
	}
	streamID := m.streamIDForSession(sessionID)
	m.mu.Lock()
	cfg := m.cfg
	_, streaming := m.streams[streamID]
	lastCap, hasCap := m.lastCapture[sessionID]
	m.mu.Unlock()

	st := SessionStatePayload{
		SessionID: sessionID,
		StreamID:  streamID,
		Active:    active || streaming,
		Streaming: streaming,
		Mode:      cfg.Mode,
		Handoff:   m.handoff.Current(sessionID),
	}
	if cap != nil {
		st.DisplayID = cap.DisplayID
		st.Width = cap.Width
		st.Height = cap.Height
		st.LogicalWidth = cap.LogicalWidth
		st.LogicalHeight = cap.LogicalHeight
	} else if hasCap {
		st.DisplayID = lastCap.DisplayID
		st.Width = lastCap.Width
		st.Height = lastCap.Height
		st.LogicalWidth = lastCap.LogicalWidth
		st.LogicalHeight = lastCap.LogicalHeight
	}
	if win != nil {
		st.ActiveWindow = win
	}
	m.onState(st)
}

func (m *Manager) StartStream(ctx context.Context, sessionID, streamID, displayID string, fps, quality int) SessionStatePayload {
	if streamID == "" {
		streamID = m.streamIDForSession(sessionID)
	}
	cfg := m.Config()
	if fps <= 0 {
		fps = cfg.StreamFPS
	}
	if fps > 15 {
		fps = 15
	}
	if quality <= 0 || quality > 100 {
		quality = cfg.StreamQuality
	}

	m.mu.Lock()
	if prev, ok := m.streams[streamID]; ok {
		prev.cancel()
		delete(m.streams, streamID)
	}
	sCtx, cancel := context.WithCancel(context.Background())
	m.streams[streamID] = &streamHandle{
		streamID:  streamID,
		sessionID: sessionID,
		displayID: displayID,
		cancel:    cancel,
	}
	m.mu.Unlock()

	go m.runStreamLoop(sCtx, sessionID, streamID, displayID, cfg.MaxLongEdge, fps, quality)

	var capPtr *CaptureResult
	if cap, err := m.Capture(ctx, sessionID, displayID); err == nil {
		capPtr = &cap
	}
	var winPtr *WindowInfo
	if drv, _ := m.activeDriver(ctx); drv != nil {
		if w, err := drv.ActiveWindow(ctx); err == nil && w.AppName != "" {
			winPtr = &w
		}
	}
	m.emitSessionState(sessionID, true, capPtr, winPtr)

	m.mu.Lock()
	lastCap := m.lastCapture[sessionID]
	m.mu.Unlock()
	return SessionStatePayload{
		SessionID:     sessionID,
		StreamID:      streamID,
		Active:        true,
		Streaming:     true,
		Mode:          cfg.Mode,
		DisplayID:     lastCap.DisplayID,
		Width:         lastCap.Width,
		Height:        lastCap.Height,
		LogicalWidth:  lastCap.LogicalWidth,
		LogicalHeight: lastCap.LogicalHeight,
		ActiveWindow:  winPtr,
		Handoff:       m.handoff.Current(sessionID),
	}
}

func (m *Manager) runStreamLoop(ctx context.Context, sessionID, streamID, displayID string, maxLongEdge, fps, quality int) {
	interval := time.Second / time.Duration(fps)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			drv, _ := m.activeDriver(cCtx)
			if drv != nil {
				cap, err := drv.Capture(cCtx, displayID, maxLongEdge, quality)
				if err == nil && len(cap.JPEG) > 0 {
					m.recordCapture(sessionID, cap)
					if m.sendBinaryFrame != nil {
						_ = m.sendBinaryFrame(protocol.EncodeComputerBinaryFrame(streamID, cap.JPEG))
					}
				}
			}
			cancel()
		}
	}
}

func (m *Manager) StopStream(sessionID, streamID string) {
	if streamID == "" {
		streamID = m.streamIDForSession(sessionID)
	}
	m.mu.Lock()
	if h, ok := m.streams[streamID]; ok {
		h.cancel()
		delete(m.streams, streamID)
		if sessionID == "" {
			sessionID = h.sessionID
		}
	}
	m.mu.Unlock()
	if sessionID != "" {
		m.emitSessionState(sessionID, false, nil, nil)
	}
}

func (m *Manager) Capture(ctx context.Context, sessionID, displayID string) (CaptureResult, error) {
	cfg := m.Config()
	drv, _ := m.activeDriver(ctx)
	if drv == nil {
		return CaptureResult{}, newError(ErrBridgeOffline, "no computer driver available")
	}
	cap, err := drv.Capture(ctx, displayID, cfg.MaxLongEdge, cfg.StreamQuality)
	if err != nil {
		return cap, err
	}
	m.recordCapture(sessionID, cap)
	return cap, nil
}

func (m *Manager) HandleControl(ctx context.Context, rawPayload json.RawMessage) (SessionStatePayload, error) {
	var req ControlRequest
	if err := json.Unmarshal(rawPayload, &req); err != nil {
		return SessionStatePayload{}, newError(ErrInvalidArgs, "invalid computer.control payload: "+err.Error())
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "stream_start":
		return m.StartStream(ctx, req.SessionID, req.StreamID, req.DisplayID, req.FPS, req.Quality), nil
	case "stream_stop":
		m.StopStream(req.SessionID, req.StreamID)
		return SessionStatePayload{
			SessionID: req.SessionID,
			StreamID:  req.StreamID,
			Active:    false,
			Streaming: false,
			Mode:      m.Config().Mode,
		}, nil
	case "emergency_stop":
		m.StopStream(req.SessionID, req.StreamID)
		m.handoff.Resolve(req.SessionID, false)
		if drv, _ := m.activeDriver(ctx); drv != nil {
			_ = drv.SetHUD(ctx, false)
		}
		return SessionStatePayload{
			SessionID: req.SessionID,
			StreamID:  req.StreamID,
			Active:    false,
			Streaming: false,
			Mode:      m.Config().Mode,
		}, nil
	case "get_state", "":
		streamID := req.StreamID
		if streamID == "" {
			streamID = m.streamIDForSession(req.SessionID)
		}
		m.mu.Lock()
		_, streaming := m.streams[streamID]
		lastCap := m.lastCapture[req.SessionID]
		cfg := m.cfg
		m.mu.Unlock()
		return SessionStatePayload{
			SessionID:     req.SessionID,
			StreamID:      streamID,
			Active:        streaming,
			Streaming:     streaming,
			Mode:          cfg.Mode,
			DisplayID:     lastCap.DisplayID,
			Width:         lastCap.Width,
			Height:        lastCap.Height,
			LogicalWidth:  lastCap.LogicalWidth,
			LogicalHeight: lastCap.LogicalHeight,
			Handoff:       m.handoff.Current(req.SessionID),
		}, nil
	default:
		return SessionStatePayload{}, newError(ErrInvalidArgs, fmt.Sprintf("unknown computer.control action: %s", req.Action))
	}
}

func (m *Manager) HandleInput(ctx context.Context, rawPayload json.RawMessage) error {
	var ev InputEvent
	if err := json.Unmarshal(rawPayload, &ev); err != nil {
		return newError(ErrInvalidArgs, "invalid computer.input payload: "+err.Error())
	}
	drv, _ := m.activeDriver(ctx)
	if drv == nil {
		return newError(ErrBridgeOffline, "no computer driver available")
	}
	lx, ly := m.scaleCoord(ev.SessionID, ev.X, ev.Y)
	switch strings.ToLower(strings.TrimSpace(ev.Kind)) {
	case "mouse":
		switch strings.ToLower(strings.TrimSpace(ev.Type)) {
		case "mousemoved", "move":
			return drv.MouseMove(ctx, lx, ly)
		case "mousepressed", "click", "":
			clicks := ev.ClickCount
			if clicks <= 0 {
				clicks = 1
			}
			btn := ev.Button
			if btn == "" {
				btn = "left"
			}
			return drv.MouseClick(ctx, lx, ly, btn, clicks)
		default:
			return nil
		}
	case "wheel":
		return drv.Scroll(ctx, lx, ly, int(ev.DeltaX), int(ev.DeltaY))
	case "key":
		if ev.Text != "" {
			return drv.TypeText(ctx, ev.Text)
		}
		if ev.Key != "" {
			return drv.KeyPress(ctx, ev.Key)
		}
		return nil
	default:
		return newError(ErrInvalidArgs, "unknown computer.input kind: "+ev.Kind)
	}
}

func (m *Manager) HandleHandoffResolution(sessionID string, resumed bool) bool {
	return m.handoff.Resolve(sessionID, resumed)
}

func (m *Manager) Probe(ctx context.Context) ProbeResult {
	cfg := m.Config()
	res := ProbeResult{
		Mode:       cfg.Mode,
		SocketPath: m.bridge.SocketPath(),
	}
	drv, companionReady := m.activeDriver(ctx)
	res.CompanionReady = companionReady
	if drv == nil {
		res.Message = "no computer driver available"
		return res
	}
	if perms, err := drv.Permissions(ctx); err == nil {
		res.Permissions = perms
	}
	if displays, err := drv.Displays(ctx); err == nil {
		res.Displays = displays
	}
	res.Available = companionReady || len(res.Displays) > 0
	if !companionReady {
		res.Message = "Nex.app companion is not connected; start Nex.app to enable full desktop control"
	} else if !res.Permissions.ScreenRecording || !res.Permissions.Accessibility {
		res.Message = "macOS Screen Recording or Accessibility permission not granted"
	} else {
		res.Message = "ready"
	}
	return res
}

func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	for id, h := range m.streams {
		h.cancel()
		delete(m.streams, id)
	}
	m.mu.Unlock()
}
