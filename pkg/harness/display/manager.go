package display

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"image/png"
	"math"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/nex-harness/nex/pkg/protocol"
)

type streamSession struct {
	streamID   string
	sessionID  string
	targetKind TargetKind
	displayID  string
	width      int
	height     int
	fps        int
	codec      string
	transport  TransportMode
	webrtc     *WebRTCSession
	mjpegStop  context.CancelFunc
}

type handoffWaiter struct {
	state HandoffState
	ch    chan bool
}

// Manager coordinates nex-display IPC (protocol/nex_display_ipc.h), WebRTC video streaming
// (pion/webrtc), MJPEG fallback (0x11), input injection, and human handoff across
// Computer Use and Browser Use.
type Manager struct {
	mu              sync.Mutex
	runnerID        string
	cfg             Config
	ipc             *IPCClient
	onState         func(SessionStatePayload)
	onHandoff       func(HandoffState)
	onICE           func(WebRTCICEPayload)
	sendBinaryFrame func([]byte) error

	streams      map[string]*streamSession
	handoffs     map[string]*handoffWaiter
	lastSnapshot map[string]SnapshotResult
	lastCursor   CursorInfo
	closed       bool
}

func NewManager(
	runnerID string,
	onState func(SessionStatePayload),
	onHandoff func(HandoffState),
	onICE func(WebRTCICEPayload),
	sendBinaryFrame func([]byte) error,
) *Manager {
	m := &Manager{
		runnerID:        runnerID,
		cfg:             DefaultConfig(),
		ipc:             NewIPCClient(""),
		onState:         onState,
		onHandoff:       onHandoff,
		onICE:           onICE,
		sendBinaryFrame: sendBinaryFrame,
		streams:         make(map[string]*streamSession),
		handoffs:        make(map[string]*handoffWaiter),
		lastSnapshot:    make(map[string]SnapshotResult),
	}
	m.ipc.SetCallbacks(
		m.handleVideoPacket,
		m.handleCursorShape,
		m.handleClipboardChanged,
		nil,
		nil,
		nil,
	)
	return m
}

func (m *Manager) SetSocketPath(path string) {
	m.mu.Lock()
	old := m.ipc
	m.ipc = NewIPCClient(path)
	m.ipc.SetCallbacks(
		m.handleVideoPacket,
		m.handleCursorShape,
		m.handleClipboardChanged,
		nil,
		nil,
		nil,
	)
	m.mu.Unlock()
	if old != nil {
		old.Close()
	}
}

func (m *Manager) Config() Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

func (m *Manager) UpdateConfig(cfg Config) {
	m.mu.Lock()
	m.cfg = cfg.Normalized()
	m.mu.Unlock()
}

func (m *Manager) Enabled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg.ComputerEnabled
}

// Available reports whether the NexDisplay backend can actually be reached right now:
// either the companion app's IPC socket exists or a nex-display binary is installed.
// Enabled() only reflects the settings flag; gating tool registration on Available()
// avoids handing the model a `computer` tool that is guaranteed to fail.
func (m *Manager) Available() bool {
	if m == nil || m.ipc == nil {
		return false
	}
	if socketExists(m.ipc.SocketPath()) {
		return true
	}
	return ResolveBinaryPath() != ""
}

func (m *Manager) StreamIDForSession(sessionID string) string {
	if strings.TrimSpace(sessionID) == "" {
		return "disp_" + m.runnerID
	}
	return "disp_" + sessionID
}

func (m *Manager) defaultInitParams(displayID, codec string) InitParams {
	return m.buildInitParams(displayID, codec, 0, 0, 0)
}

func (m *Manager) buildInitParams(displayID, codec string, width, height, fps int) InitParams {
	cfg := m.Config()
	if codec == "" || codec == "auto" {
		codec = "h264"
	}
	if fps <= 0 {
		fps = cfg.MaxFPS
	}
	if fps > 60 {
		fps = 60
	}
	return InitParams{
		TargetKind: "desktop",
		DisplayID:  displayID,
		Width:      width,
		Height:     height,
		Codec:      codec,
		CodecTier:  "auto",
		MaxFPS:     fps,
		BitrateBps: uint32(cfg.MaxBitrateKbps) * 1000,
		EnableGPU:  true,
	}
}

func (m *Manager) handleVideoPacket(pkt VideoPacket) {
	m.mu.Lock()
	sessions := make([]*WebRTCSession, 0, len(m.streams))
	for _, st := range m.streams {
		if st.webrtc != nil {
			sessions = append(sessions, st.webrtc)
		}
	}
	m.mu.Unlock()

	for _, ws := range sessions {
		_ = ws.WriteVideoPacket(pkt)
	}
}

func (m *Manager) handleCursorShape(cur CursorInfo) {
	m.mu.Lock()
	m.lastCursor = cur
	sessions := make([]*WebRTCSession, 0, len(m.streams))
	for _, st := range m.streams {
		if st.webrtc != nil {
			sessions = append(sessions, st.webrtc)
		}
	}
	m.mu.Unlock()

	msg := map[string]any{
		"kind":  "cursor_shape",
		"x":     cur.X,
		"y":     cur.Y,
		"shape": cur.Shape,
	}
	for _, ws := range sessions {
		_ = ws.SendControl(msg)
	}
}

func (m *Manager) handleClipboardChanged(text string) {
	m.mu.Lock()
	sessions := make([]*WebRTCSession, 0, len(m.streams))
	for _, st := range m.streams {
		if st.webrtc != nil {
			sessions = append(sessions, st.webrtc)
		}
	}
	m.mu.Unlock()

	msg := map[string]any{"kind": "clipboard_changed", "text": text}
	for _, ws := range sessions {
		_ = ws.SendControl(msg)
	}
}

func (m *Manager) Probe(ctx context.Context) ProbeResult {
	res := ProbeResult{
		Platform:      runtime.GOOS,
		Arch:          runtime.GOARCH,
		SocketPath:    m.ipc.SocketPath(),
		InstallHint:   platformInstallHint(),
		LatestVersion: m.FetchLatestVersion(ctx, ""),
	}
	pj, live, err := m.ipc.ProbeOneShot(ctx)
	if err != nil {
		res.Message = err.Error()
		return res
	}
	if pj.Platform != "" {
		res.Platform = pj.Platform
	}
	if pj.Arch != "" {
		res.Arch = pj.Arch
	}
	res.Installed = true
	res.Available = true
	res.CompanionReady = live
	res.Version = pj.Version
	res.Backend = pj.Backend
	res.HasGPU = pj.HasGPU
	res.Displays = pj.Displays
	res.Permissions = PermissionsStatus{
		ScreenRecording: pj.Permissions.ScreenCapture || pj.Permissions.ScreenRecording,
		Accessibility:   pj.Permissions.InputInjection || pj.Permissions.Accessibility,
	}
	for _, c := range pj.Codecs {
		accel := "software"
		if c.Hardware {
			accel = "hardware"
		}
		res.Codecs = append(res.Codecs, CodecCapability{
			Codec:   c.Codec,
			Accel:   accel,
			Encoder: c.HWDriver,
		})
	}
	if res.Platform == "darwin" && (!res.Permissions.ScreenRecording || !res.Permissions.Accessibility) {
		res.Message = "macOS Screen Recording or Accessibility permission not granted"
	} else {
		res.Message = "ready"
	}
	return res
}

func (m *Manager) StartSession(ctx context.Context, req SessionStartRequest) SessionStatePayload {
	cfg := m.Config()
	streamID := strings.TrimSpace(req.StreamID)
	if streamID == "" {
		streamID = m.StreamIDForSession(req.SessionID)
	}
	targetKind := req.TargetKind
	if targetKind == "" {
		targetKind = TargetDesktop
	}

	fps := req.MaxFPS
	if fps <= 0 {
		fps = cfg.MaxFPS
	}
	ready, err := m.ipc.EnsureConnected(ctx, m.buildInitParams(req.DisplayID, req.Codec, req.Width, req.Height, fps))
	transport := TransportMJPEGFallback
	selectedCodec := ""
	if err == nil && len(ready.Codecs) > 0 {
		transport = TransportWebRTC
		codecPref := req.Codec
		if codecPref == "" {
			codecPref = cfg.CodecPreference
		}
		selectedCodec = SelectCodec(ready.Codecs, codecPref, "")
	}

	m.mu.Lock()
	prev, hadPrev := m.streams[streamID]
	ss := &streamSession{
		streamID:   streamID,
		sessionID:  req.SessionID,
		targetKind: targetKind,
		displayID:  req.DisplayID,
		width:      req.Width,
		height:     req.Height,
		fps:        fps,
		codec:      selectedCodec,
		transport:  transport,
	}
	m.streams[streamID] = ss
	m.mu.Unlock()

	if hadPrev && prev != nil {
		if prev.mjpegStop != nil {
			prev.mjpegStop()
		}
		if prev.webrtc != nil {
			prev.webrtc.Close()
		}
	}

	if transport == TransportMJPEGFallback {
		m.startMJPEGLoop(ss)
	}

	st := m.buildState(ss)
	if m.onState != nil {
		m.onState(st)
	}
	return st
}

func (m *Manager) startMJPEGLoop(ss *streamSession) {
	cfg := m.Config()
	sCtx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	ss.mjpegStop = cancel
	m.mu.Unlock()

	go func() {
		interval := time.Second / time.Duration(cfg.FallbackStreamFPS)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-sCtx.Done():
				return
			case <-ticker.C:
				cCtx, cCancel := context.WithTimeout(sCtx, 3*time.Second)
				snap, err := m.Snapshot(cCtx, ss.sessionID, ss.displayID, "jpeg")
				cCancel()
				if err == nil && len(snap.Data) > 0 && m.sendBinaryFrame != nil {
					_ = m.sendBinaryFrame(protocol.EncodeComputerBinaryFrame(ss.streamID, snap.Data))
				}
			}
		}
	}()
}

func (m *Manager) HandleWebRTCOffer(ctx context.Context, offer WebRTCOfferPayload) (WebRTCAnswerPayload, error) {
	cfg := m.Config()
	ready, err := m.ipc.EnsureConnected(ctx, m.defaultInitParams("", cfg.CodecPreference))
	if err != nil {
		return WebRTCAnswerPayload{}, err
	}
	codec := SelectCodec(ready.Codecs, cfg.CodecPreference, offer.SDP)
	iceServers := offer.ICEServers
	if len(iceServers) == 0 {
		iceServers = cfg.ICEServers
	}

	ws, err := NewWebRTCSession(
		offer.SessionID,
		offer.StreamID,
		codec,
		iceServers,
		func(ev InputEvent) {
			_ = m.HandleInput(context.Background(), ev)
		},
		func(cand WebRTCICEPayload) {
			if m.onICE != nil {
				m.onICE(cand)
			}
		},
		func() {
			_ = m.ipc.SendForceIDR()
		},
		func() {
			m.mu.Lock()
			st := m.streams[offer.StreamID]
			if st != nil && st.webrtc != nil {
				st.webrtc = nil
			}
			anyActive := false
			for _, other := range m.streams {
				if other.webrtc != nil {
					anyActive = true
					break
				}
			}
			m.mu.Unlock()
			if !anyActive {
				go func() { _ = m.ipc.SendPauseStream(true) }()
			}
		},
	)
	if err != nil {
		return WebRTCAnswerPayload{}, err
	}

	answer, err := ws.HandleOffer(offer.SDP)
	if err != nil {
		ws.Close()
		return WebRTCAnswerPayload{}, err
	}

	var prevWebRTC *WebRTCSession
	m.mu.Lock()
	ss := m.streams[offer.StreamID]
	if ss == nil {
		ss = &streamSession{
			streamID:   offer.StreamID,
			sessionID:  offer.SessionID,
			targetKind: TargetDesktop,
		}
		m.streams[offer.StreamID] = ss
	}
	if ss.mjpegStop != nil {
		ss.mjpegStop()
		ss.mjpegStop = nil
	}
	if ss.webrtc != nil {
		prevWebRTC = ss.webrtc
	}
	ss.webrtc = ws
	ss.codec = codec
	ss.transport = TransportWebRTC
	displayID := ss.displayID
	width := ss.width
	height := ss.height
	fps := ss.fps
	m.mu.Unlock()

	if prevWebRTC != nil {
		prevWebRTC.Close()
	}

	// Re-init encoder with negotiated codec, target display, resolution & FPS, then unpause + instant IDR.
	_ = m.ipc.SendInit(m.buildInitParams(displayID, codec, width, height, fps))
	_ = m.ipc.SendPauseStream(false)
	_ = m.ipc.SendForceIDR()

	return answer, nil
}

// UpdateSession switches the active monitor, output resolution, or FPS without tearing down WebRTC.
func (m *Manager) UpdateSession(ctx context.Context, req SessionUpdateRequest) (SessionStatePayload, error) {
	streamID := strings.TrimSpace(req.StreamID)
	if streamID == "" {
		streamID = m.StreamIDForSession(req.SessionID)
	}
	m.mu.Lock()
	ss := m.streams[streamID]
	if ss == nil {
		ss = &streamSession{
			streamID:   streamID,
			sessionID:  req.SessionID,
			targetKind: TargetDesktop,
			fps:        m.cfg.MaxFPS,
			transport:  TransportWebRTC,
		}
		m.streams[streamID] = ss
	}
	if req.DisplayID != "" {
		ss.displayID = req.DisplayID
	}
	if req.Width >= 0 {
		ss.width = req.Width
	}
	if req.Height >= 0 {
		ss.height = req.Height
	}
	if req.MaxFPS > 0 {
		if req.MaxFPS > 60 {
			req.MaxFPS = 60
		}
		ss.fps = req.MaxFPS
	}
	displayID := ss.displayID
	codec := ss.codec
	width := ss.width
	height := ss.height
	fps := ss.fps
	hasWebRTC := ss.webrtc != nil
	var prevWebRTC *WebRTCSession
	needMJPEG := false
	if req.Transport == TransportMJPEGFallback {
		prevWebRTC = ss.webrtc
		ss.webrtc = nil
		ss.transport = TransportMJPEGFallback
		needMJPEG = ss.mjpegStop == nil
	}
	m.mu.Unlock()

	if prevWebRTC != nil {
		prevWebRTC.Close()
	}
	if req.Transport == TransportMJPEGFallback {
		if _, err := m.ipc.EnsureConnected(ctx, m.buildInitParams(displayID, codec, width, height, fps)); err != nil {
			return SessionStatePayload{}, err
		}
		if needMJPEG {
			m.startMJPEGLoop(ss)
		}
		st := m.buildState(ss)
		if m.onState != nil {
			m.onState(st)
		}
		return st, nil
	}

	if _, err := m.ipc.EnsureConnected(ctx, m.buildInitParams(displayID, codec, width, height, fps)); err != nil {
		return SessionStatePayload{}, err
	}
	if err := m.ipc.SendInit(m.buildInitParams(displayID, codec, width, height, fps)); err != nil {
		return SessionStatePayload{}, err
	}
	if hasWebRTC {
		_ = m.ipc.SendPauseStream(false)
		_ = m.ipc.SendForceIDR()
	}

	st := m.buildState(ss)
	if m.onState != nil {
		m.onState(st)
	}
	return st, nil
}

func (m *Manager) HandleWebRTCICE(payload WebRTCICEPayload) error {
	m.mu.Lock()
	ss := m.streams[payload.StreamID]
	var ws *WebRTCSession
	if ss != nil {
		ws = ss.webrtc
	}
	m.mu.Unlock()
	if ws == nil {
		return nil
	}
	return ws.AddICECandidate(payload)
}

func (m *Manager) StopSession(_ context.Context, req SessionStopRequest) {
	streamID := strings.TrimSpace(req.StreamID)
	if streamID == "" {
		streamID = m.StreamIDForSession(req.SessionID)
	}
	m.mu.Lock()
	ss := m.streams[streamID]
	delete(m.streams, streamID)
	anyVideo := false
	for _, other := range m.streams {
		if other.webrtc != nil {
			anyVideo = true
			break
		}
	}
	m.mu.Unlock()

	if ss != nil {
		if ss.mjpegStop != nil {
			ss.mjpegStop()
		}
		if ss.webrtc != nil {
			ss.webrtc.Close()
		}
		if m.onState != nil {
			m.onState(SessionStatePayload{
				SessionID:  ss.sessionID,
				StreamID:   ss.streamID,
				TargetKind: ss.targetKind,
				Transport:  ss.transport,
				Active:     false,
				Streaming:  false,
			})
		}
	}
	if !anyVideo {
		_ = m.ipc.SendPauseStream(true)
	}
}

func (m *Manager) EmergencyStop(ctx context.Context, sessionID, streamID string) {
	// Cancel any pending human handoff without tearing down the user's live viewing stream.
	_ = ctx
	_ = streamID
	m.ResolveHandoff(sessionID, false)
}

func (m *Manager) Snapshot(ctx context.Context, sessionID, displayID, format string) (SnapshotResult, error) {
	cfg := m.Config()
	maxW, maxH := 0, 0
	if format == "jpeg" {
		maxW = cfg.FallbackMaxLongEdge
		maxH = cfg.FallbackMaxLongEdge
	}
	snap, err := m.ipc.Snapshot(ctx, maxW, maxH)
	if err != nil {
		return SnapshotResult{}, err
	}
	snap.DisplayID = displayID
	if format == "jpeg" && len(snap.Data) > 0 {
		// Transcode PNG -> JPEG purely in Go for bandwidth-friendly 0x11 MJPEG fallback.
		if img, decErr := png.Decode(bytes.NewReader(snap.Data)); decErr == nil {
			var out bytes.Buffer
			if encErr := jpeg.Encode(&out, img, &jpeg.Options{Quality: cfg.FallbackQuality}); encErr == nil {
				snap.Format = "jpeg"
				snap.Data = out.Bytes()
			}
		}
	}
	if sessionID != "" {
		m.mu.Lock()
		m.lastSnapshot[sessionID] = snap
		m.mu.Unlock()
	}
	return snap, nil
}

func (m *Manager) logicalDimensions(sessionID string) (float64, float64) {
	m.mu.Lock()
	if snap, ok := m.lastSnapshot[sessionID]; ok && snap.LogicalWidth > 0 && snap.LogicalHeight > 0 {
		m.mu.Unlock()
		return float64(snap.LogicalWidth), float64(snap.LogicalHeight)
	}
	m.mu.Unlock()

	if ready := m.ipc.ReadyInfo(); ready != nil && len(ready.Displays) > 0 {
		for _, d := range ready.Displays {
			if d.Primary && d.Width > 0 && d.Height > 0 {
				return float64(d.Width), float64(d.Height)
			}
		}
		if ready.Displays[0].Width > 0 && ready.Displays[0].Height > 0 {
			return float64(ready.Displays[0].Width), float64(ready.Displays[0].Height)
		}
	}
	return 1440, 900
}

func (m *Manager) toNormalized(sessionID string, x, y float64) (float32, float32) {
	lw, lh := m.logicalDimensions(sessionID)
	nx := clamp01(x / lw)
	ny := clamp01(y / lh)
	return float32(nx), float32(ny)
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func parseButton(btn string) byte {
	switch strings.ToLower(strings.TrimSpace(btn)) {
	case "right":
		return MouseBtnRight
	case "middle":
		return MouseBtnMiddle
	case "back":
		return MouseBtnBack
	case "forward":
		return MouseBtnForward
	case "none":
		return MouseBtnNone
	default:
		return MouseBtnLeft
	}
}

func (m *Manager) HandleInput(ctx context.Context, ev InputEvent) error {
	if _, err := m.ipc.EnsureConnected(ctx, m.defaultInitParams("", "")); err != nil {
		return err
	}
	nx, ny := float32(ev.NormX), float32(ev.NormY)
	if !ev.Normalized {
		nx, ny = m.toNormalized(ev.SessionID, ev.X, ev.Y)
	}
	mods := uint16(ev.Modifiers)

	switch strings.ToLower(strings.TrimSpace(ev.Kind)) {
	case "mouse":
		btn := parseButton(ev.Button)
		switch strings.ToLower(strings.TrimSpace(ev.Type)) {
		case "move", "mousemoved":
			return m.ipc.SendMouse(MousePacket{EventType: MouseMove, Button: MouseBtnNone, Modifiers: mods, XNorm: nx, YNorm: ny})
		case "down", "mousedown":
			return m.ipc.SendMouse(MousePacket{EventType: MouseDown, Button: btn, Modifiers: mods, XNorm: nx, YNorm: ny})
		case "up", "mouseup":
			return m.ipc.SendMouse(MousePacket{EventType: MouseUp, Button: btn, Modifiers: mods, XNorm: nx, YNorm: ny})
		case "click", "mousepressed", "":
			clicks := ev.ClickCount
			if clicks <= 0 {
				clicks = 1
			}
			for i := 0; i < clicks; i++ {
				if err := m.ipc.SendMouse(MousePacket{EventType: MouseDown, Button: btn, Modifiers: mods, XNorm: nx, YNorm: ny}); err != nil {
					return err
				}
				if err := m.ipc.SendMouse(MousePacket{EventType: MouseUp, Button: btn, Modifiers: mods, XNorm: nx, YNorm: ny}); err != nil {
					return err
				}
			}
			return nil
		}
	case "wheel":
		return m.ipc.SendMouse(MousePacket{
			EventType: MouseWheel,
			Modifiers: mods,
			XNorm:     nx,
			YNorm:     ny,
			DeltaX:    float32(ev.DeltaX),
			DeltaY:    float32(ev.DeltaY),
		})
	case "key":
		if ev.Text != "" {
			return m.ipc.SendText(ev.Text)
		}
		if ev.Key != "" || ev.Code != "" {
			isUp := strings.EqualFold(ev.Type, "keyup") || strings.EqualFold(ev.Type, "up")
			if strings.EqualFold(ev.Type, "keydown") || strings.EqualFold(ev.Type, "down") || isUp {
				return m.ipc.SendKey(ev.Code, ev.Key, mods, !isUp)
			}
			if err := m.ipc.SendKey(ev.Code, ev.Key, mods, true); err != nil {
				return err
			}
			return m.ipc.SendKey(ev.Code, ev.Key, mods, false)
		}
	case "text_commit":
		if ev.Text != "" {
			return m.ipc.SendText(ev.Text)
		}
	case "clipboard_set":
		return m.ipc.SendClipboard(ev.Text)
	case "viewport_resize":
		if ev.Width > 0 && ev.Height > 0 {
			dpr := ev.DPR
			if dpr <= 0 {
				dpr = 1.0
			}
			return m.ipc.SendResize(ev.Width, ev.Height, dpr)
		}
	}
	return nil
}

// High-level desktop actions invoked by ComputerTool (translated cleanly to nex_display_ipc.h frames).
func (m *Manager) Displays(ctx context.Context) ([]DisplayInfo, error) {
	ready, err := m.ipc.EnsureConnected(ctx, m.defaultInitParams("", ""))
	if err != nil {
		return nil, err
	}
	return ready.Displays, nil
}

func (m *Manager) ActiveWindow(_ context.Context) (WindowInfo, error) {
	return WindowInfo{}, nil
}

func (m *Manager) GetCursor(_ context.Context) (CursorInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastCursor, nil
}

func (m *Manager) SetHUD(_ context.Context, _ bool) error {
	return nil
}

func (m *Manager) CallAction(ctx context.Context, method string, params map[string]any) error {
	if _, err := m.ipc.EnsureConnected(ctx, m.defaultInitParams("", "")); err != nil {
		return err
	}
	toFloat := func(k string) float64 {
		switch v := params[k].(type) {
		case float64:
			return v
		case int:
			return float64(v)
		}
		return 0
	}
	toInt := func(k string) int {
		switch v := params[k].(type) {
		case int:
			return v
		case float64:
			return int(v)
		}
		return 0
	}
	toStr := func(k string) string {
		s, _ := params[k].(string)
		return s
	}

	switch method {
	case "mouse_move":
		nx, ny := m.toNormalized("", toFloat("x"), toFloat("y"))
		return m.ipc.SendMouse(MousePacket{EventType: MouseMove, XNorm: nx, YNorm: ny})
	case "mouse_click":
		nx, ny := m.toNormalized("", toFloat("x"), toFloat("y"))
		btn := parseButton(toStr("button"))
		clicks := toInt("clicks")
		if clicks <= 0 {
			clicks = 1
		}
		for i := 0; i < clicks; i++ {
			if err := m.ipc.SendMouse(MousePacket{EventType: MouseDown, Button: btn, XNorm: nx, YNorm: ny}); err != nil {
				return err
			}
			if err := m.ipc.SendMouse(MousePacket{EventType: MouseUp, Button: btn, XNorm: nx, YNorm: ny}); err != nil {
				return err
			}
		}
		return nil
	case "mouse_drag":
		fnx, fny := m.toNormalized("", toFloat("from_x"), toFloat("from_y"))
		tnx, tny := m.toNormalized("", toFloat("to_x"), toFloat("to_y"))
		if err := m.ipc.SendMouse(MousePacket{EventType: MouseDown, Button: MouseBtnLeft, XNorm: fnx, YNorm: fny}); err != nil {
			return err
		}
		if err := m.ipc.SendMouse(MousePacket{EventType: MouseMove, Button: MouseBtnLeft, XNorm: tnx, YNorm: tny}); err != nil {
			return err
		}
		return m.ipc.SendMouse(MousePacket{EventType: MouseUp, Button: MouseBtnLeft, XNorm: tnx, YNorm: tny})
	case "scroll":
		nx, ny := m.toNormalized("", toFloat("x"), toFloat("y"))
		return m.ipc.SendMouse(MousePacket{
			EventType: MouseWheel,
			XNorm:     nx,
			YNorm:     ny,
			DeltaX:    float32(toInt("dx")),
			DeltaY:    float32(toInt("dy")),
		})
	case "type_text":
		return m.ipc.SendText(toStr("text"))
	case "key_press":
		combo := toStr("key")
		key, mods := parseKeyCombo(combo)
		if err := m.ipc.SendKey("", key, mods, true); err != nil {
			return err
		}
		return m.ipc.SendKey("", key, mods, false)
	default:
		return fmt.Errorf("unknown display action: %s", method)
	}
}

func parseKeyCombo(combo string) (string, uint16) {
	parts := strings.Split(combo, "+")
	var mods uint16
	key := ""
	for _, p := range parts {
		tok := strings.ToLower(strings.TrimSpace(p))
		switch tok {
		case "cmd", "command", "meta", "super":
			mods |= ModMeta
		case "ctrl", "control":
			mods |= ModCtrl
		case "alt", "option":
			mods |= ModAlt
		case "shift":
			mods |= ModShift
		default:
			key = tok
		}
	}
	return key, mods
}

// Human Handoff coordination.
func (m *Manager) CurrentHandoff(sessionID string) *HandoffState {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.handoffs[sessionID]
	if w == nil {
		return nil
	}
	cp := w.state
	return &cp
}

func (m *Manager) RequestHandoff(ctx context.Context, sessionID, streamID string, kind TargetKind, reason, message string) (bool, error) {
	if streamID == "" {
		streamID = m.StreamIDForSession(sessionID)
	}
	if kind == "" {
		kind = TargetDesktop
	}
	st := HandoffState{
		SessionID:  sessionID,
		StreamID:   streamID,
		TargetKind: kind,
		State:      "awaiting_human",
		Reason:     reason,
		Message:    message,
	}
	ch := make(chan bool, 1)
	m.mu.Lock()
	if prev := m.handoffs[sessionID]; prev != nil {
		close(prev.ch)
	}
	m.handoffs[sessionID] = &handoffWaiter{state: st, ch: ch}
	m.mu.Unlock()

	if m.onHandoff != nil {
		m.onHandoff(st)
	}

	defer func() {
		m.mu.Lock()
		if cur := m.handoffs[sessionID]; cur != nil && cur.ch == ch {
			delete(m.handoffs, sessionID)
		}
		m.mu.Unlock()
	}()

	select {
	case resumed, ok := <-ch:
		if !ok || !resumed {
			return false, fmt.Errorf("handoff cancelled")
		}
		return true, nil
	case <-ctx.Done():
		st.State = "cancelled"
		if m.onHandoff != nil {
			m.onHandoff(st)
		}
		return false, ctx.Err()
	}
}

func (m *Manager) ResolveHandoff(sessionID string, resumed bool) bool {
	m.mu.Lock()
	w := m.handoffs[sessionID]
	if w == nil {
		m.mu.Unlock()
		return false
	}
	delete(m.handoffs, sessionID)
	st := w.state
	if resumed {
		st.State = "resumed"
	} else {
		st.State = "cancelled"
	}
	select {
	case w.ch <- resumed:
	default:
	}
	m.mu.Unlock()
	if m.onHandoff != nil {
		m.onHandoff(st)
	}
	return true
}

func (m *Manager) EmitActiveState(_ context.Context, sessionID string, snap *SnapshotResult, win *WindowInfo) {
	if m.onState == nil {
		return
	}
	streamID := m.StreamIDForSession(sessionID)
	m.mu.Lock()
	ss := m.streams[streamID]
	cfg := m.cfg
	m.mu.Unlock()

	transport := TransportMJPEGFallback
	codec := ""
	streaming := false
	if ss != nil {
		transport = ss.transport
		codec = ss.codec
		streaming = true
	} else if ready := m.ipc.ReadyInfo(); ready != nil && len(ready.Codecs) > 0 {
		transport = TransportWebRTC
		codec = SelectCodec(ready.Codecs, cfg.CodecPreference, "")
	}

	st := SessionStatePayload{
		SessionID:    sessionID,
		StreamID:     streamID,
		TargetKind:   TargetDesktop,
		Transport:    transport,
		Codec:        codec,
		Active:       true,
		Streaming:    streaming,
		ICEServers:   cfg.ICEServers,
		ActiveWindow: win,
		Handoff:      m.CurrentHandoff(sessionID),
	}
	if snap != nil {
		st.DisplayID = snap.DisplayID
		st.Width = snap.Width
		st.Height = snap.Height
		st.LogicalWidth = snap.LogicalWidth
		st.LogicalHeight = snap.LogicalHeight
		st.ScaleFactor = snap.ScaleFactor
	}
	m.onState(st)
}

func (m *Manager) buildState(ss *streamSession) SessionStatePayload {
	cfg := m.Config()
	fps := ss.fps
	if fps <= 0 {
		fps = cfg.MaxFPS
	}
	st := SessionStatePayload{
		SessionID:  ss.sessionID,
		StreamID:   ss.streamID,
		TargetKind: ss.targetKind,
		Transport:  ss.transport,
		Codec:      ss.codec,
		Active:     true,
		Streaming:  true,
		DisplayID:  ss.displayID,
		FPS:        fps,
		ICEServers: cfg.ICEServers,
		Handoff:    m.CurrentHandoff(ss.sessionID),
	}
	if ready := m.ipc.ReadyInfo(); ready != nil && len(ready.Displays) > 0 {
		st.Displays = ready.Displays
		d := ready.Displays[0]
		for _, cand := range ready.Displays {
			if (ss.displayID != "" && cand.ID == ss.displayID) || (ss.displayID == "" && cand.Primary) {
				d = cand
				break
			}
		}
		st.DisplayID = d.ID
		st.LogicalWidth = d.Width
		st.LogicalHeight = d.Height
		nativeW := d.PhysicalWidth
		nativeH := d.PhysicalHeight
		if nativeW <= 0 || nativeH <= 0 {
			if d.ScaleFactor > 1.0 && d.Width > 0 && d.Height > 0 {
				nativeW = int(math.Round(float64(d.Width) * d.ScaleFactor))
				nativeH = int(math.Round(float64(d.Height) * d.ScaleFactor))
			} else {
				nativeW = d.Width
				nativeH = d.Height
			}
		}
		if ss.width > 0 && ss.height > 0 {
			st.Width = ss.width
			st.Height = ss.height
		} else {
			st.Width = nativeW
			st.Height = nativeH
		}
		st.ScaleFactor = d.ScaleFactor
	}
	return st
}

func (m *Manager) HandleLegacyControl(ctx context.Context, raw json.RawMessage) (SessionStatePayload, error) {
	var req struct {
		SessionID string `json:"session_id"`
		StreamID  string `json:"stream_id"`
		Action    string `json:"action"`
		DisplayID string `json:"display_id"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return SessionStatePayload{}, err
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "stream_start":
		return m.StartSession(ctx, SessionStartRequest{
			SessionID:  req.SessionID,
			StreamID:   req.StreamID,
			TargetKind: TargetDesktop,
			DisplayID:  req.DisplayID,
		}), nil
	case "stream_stop":
		m.StopSession(ctx, SessionStopRequest{SessionID: req.SessionID, StreamID: req.StreamID})
		return SessionStatePayload{SessionID: req.SessionID, StreamID: req.StreamID, TargetKind: TargetDesktop, Active: false, Streaming: false}, nil
	case "emergency_stop":
		m.EmergencyStop(ctx, req.SessionID, req.StreamID)
		m.mu.Lock()
		ss := m.streams[req.StreamID]
		m.mu.Unlock()
		if ss != nil {
			return m.buildState(ss), nil
		}
		return SessionStatePayload{SessionID: req.SessionID, StreamID: req.StreamID, TargetKind: TargetDesktop, Active: false, Streaming: false}, nil
	default:
		return SessionStatePayload{SessionID: req.SessionID, StreamID: req.StreamID, TargetKind: TargetDesktop}, nil
	}
}

func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	toClose := make([]*streamSession, 0, len(m.streams))
	for id, ss := range m.streams {
		toClose = append(toClose, ss)
		delete(m.streams, id)
	}
	m.mu.Unlock()

	for _, ss := range toClose {
		if ss.mjpegStop != nil {
			ss.mjpegStop()
		}
		if ss.webrtc != nil {
			ss.webrtc.Close()
		}
	}
	m.ipc.Close()
}
