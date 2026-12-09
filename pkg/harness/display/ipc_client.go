package display

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// InitParams matches nex-display/docs/02-ipc-protocol.md §4.1 INIT (0x01).
type InitParams struct {
	TargetKind        string  `json:"target_kind"`
	DisplayID         string  `json:"display_id,omitempty"`
	WindowID          uint64  `json:"window_id,omitempty"`
	Width             int     `json:"width,omitempty"`
	Height            int     `json:"height,omitempty"`
	DPR               float64 `json:"dpr,omitempty"`
	Codec             string  `json:"codec,omitempty"`
	CodecTier         string  `json:"codec_tier,omitempty"` // "auto" | "hardware" | "software"
	MaxFPS            int     `json:"max_fps,omitempty"`
	BitrateBps        uint32  `json:"bitrate_bps,omitempty"`
	WaylandSocketName string  `json:"wayland_socket_name,omitempty"`
	EnableGPU         bool    `json:"enable_gpu"`
}

// ProbeJSON matches nex-display/docs/02-ipc-protocol.md §4.6 `--probe` stdout JSON.
type ProbeJSON struct {
	Version       string `json:"version"`
	Platform      string `json:"platform"`
	Arch          string `json:"arch"`
	Backend       string `json:"backend"`
	HasGPU        bool   `json:"has_gpu"`
	GPURenderNode string `json:"gpu_render_node,omitempty"`
	Codecs        []struct {
		Codec    string `json:"codec"`
		Hardware bool   `json:"hardware"`
		Software bool   `json:"software"`
		HWDriver string `json:"hw_driver,omitempty"`
	} `json:"codecs"`
	Displays    []DisplayInfo `json:"displays"`
	Permissions struct {
		ScreenCapture   bool `json:"screen_capture"`
		InputInjection  bool `json:"input_injection"`
		ScreenRecording bool `json:"screen_recording"`
		Accessibility   bool `json:"accessibility"`
	} `json:"permissions"`
}

// IPCClient connects to either:
//  1. A running standalone NexDisplay.app listening on ~/.nex/display.sock (macOS), OR
//  2. A spawned nex-display child process via `nex-display --ipc-socket <path>` (Linux/macOS CLI/Windows).
// All traffic uses the canonical 8-byte LE binary protocol from nex_display_ipc.h.
type IPCClient struct {
	socketPath string
	binPath    string

	mu            sync.Mutex
	conn          net.Conn
	childCmd      *exec.Cmd
	listener      net.Listener
	writeMu       sync.Mutex
	ready         *ReadyPayload
	readyCh       chan ReadyPayload
	pendingSnaps  map[uint32]chan SnapshotResult
	reqSeq        atomic.Uint32
	onVideo       func(VideoPacket)
	onCursor      func(CursorInfo)
	onClipboard   func(string)
	onGeometry    func(w, h int, scale float64)
	onError       func(code, msg string, fatal bool)
	onDisconnect  func()
}

func DefaultSocketPath() string {
	if p := strings.TrimSpace(os.Getenv("NEX_DISPLAY_SOCKET")); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "/tmp/nex-display.sock"
	}
	return filepath.Join(home, ".nex", "display.sock")
}

// ResolveBinaryPath locates a local nex-display executable (or macOS NexDisplay.app binary).
func ResolveBinaryPath() string {
	if p := strings.TrimSpace(os.Getenv("NEX_DISPLAY_BIN")); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	candidates := []string{}
	if runtime.GOOS == "darwin" {
		candidates = append(candidates,
			"/Applications/NexDisplay.app/Contents/MacOS/NexDisplay",
		)
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			candidates = append(candidates,
				filepath.Join(home, "Applications", "NexDisplay.app", "Contents", "MacOS", "NexDisplay"),
				filepath.Join(home, ".nex-runner", "display", "NexDisplay.app", "Contents", "MacOS", "NexDisplay"),
			)
		}
	}
	if runtime.GOOS == "windows" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			candidates = append(candidates,
				filepath.Join(home, ".nex-runner", "display", "nex-display.exe"),
			)
		}
	} else if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".nex-runner", "display", "nex-display"),
		)
	}
	if p, err := exec.LookPath("nex-display"); err == nil {
		candidates = append(candidates, p)
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

func NewIPCClient(socketPath string) *IPCClient {
	if strings.TrimSpace(socketPath) == "" {
		socketPath = DefaultSocketPath()
	}
	return &IPCClient{
		socketPath:   socketPath,
		binPath:      ResolveBinaryPath(),
		pendingSnaps: make(map[uint32]chan SnapshotResult),
	}
}

func (c *IPCClient) SocketPath() string {
	return c.socketPath
}

func (c *IPCClient) SetCallbacks(
	onVideo func(VideoPacket),
	onCursor func(CursorInfo),
	onClipboard func(string),
	onGeometry func(w, h int, scale float64),
	onError func(code, msg string, fatal bool),
	onDisconnect func(),
) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.onVideo = onVideo
	c.onCursor = onCursor
	c.onClipboard = onClipboard
	c.onGeometry = onGeometry
	c.onError = onError
	c.onDisconnect = onDisconnect
}

func (c *IPCClient) ReadyInfo() *ReadyPayload {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ready == nil {
		return nil
	}
	cp := *c.ready
	return &cp
}

func (c *IPCClient) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn != nil
}

// ProbeOneShot probes either a live NexDisplay.app socket (macOS) or invokes `nex-display --probe`.
func (c *IPCClient) ProbeOneShot(ctx context.Context) (*ProbeJSON, bool, error) {
	// 1. On macOS (or when a display socket already exists), try connecting to the listening socket first.
	if runtime.GOOS == "darwin" || socketExists(c.socketPath) {
		if ready, err := c.EnsureConnected(ctx, InitParams{
			TargetKind: "desktop",
			Codec:      "h264",
			CodecTier:  "auto",
			MaxFPS:     30,
			BitrateBps: 3_000_000,
			EnableGPU:  true,
		}); err == nil && ready != nil {
			pj := &ProbeJSON{
				Version:  ready.Version,
				Platform: runtime.GOOS,
				Arch:     runtime.GOARCH,
				Backend:  ready.Backend,
				HasGPU:   ready.HasGPU,
				Displays: ready.Displays,
			}
			pj.Permissions.ScreenCapture = ready.Permissions.ScreenRecording
			pj.Permissions.ScreenRecording = ready.Permissions.ScreenRecording
			pj.Permissions.InputInjection = ready.Permissions.Accessibility
			pj.Permissions.Accessibility = ready.Permissions.Accessibility
			for _, cc := range ready.Codecs {
				pj.Codecs = append(pj.Codecs, struct {
					Codec    string `json:"codec"`
					Hardware bool   `json:"hardware"`
					Software bool   `json:"software"`
					HWDriver string `json:"hw_driver,omitempty"`
				}{
					Codec:    cc.Codec,
					Hardware: strings.EqualFold(cc.Accel, "hardware"),
					Software: strings.EqualFold(cc.Accel, "software"),
					HWDriver: cc.Encoder,
				})
			}
			return pj, true, nil
		}
	}

	// 2. Fallback to one-shot `nex-display --probe` CLI binary if installed.
	bin := ResolveBinaryPath()
	if bin == "" {
		return nil, false, errors.New(platformNotInstalledMessage(c.socketPath))
	}
	pCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	out, err := exec.CommandContext(pCtx, bin, "--probe").Output()
	if err != nil {
		return nil, false, fmt.Errorf("nex-display --probe failed: %w", err)
	}
	var pj ProbeJSON
	if err := json.Unmarshal(bytes.TrimSpace(out), &pj); err != nil {
		return nil, false, fmt.Errorf("parse nex-display --probe JSON: %w", err)
	}
	return &pj, false, nil
}

func socketExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}

func platformNotInstalledMessage(socketPath string) string {
	switch runtime.GOOS {
	case "darwin":
		return fmt.Sprintf("NexDisplay.app is not running (%s) and nex-display binary not found", socketPath)
	case "windows":
		return "nex-display.exe is not installed (%USERPROFILE%\\.nex-runner\\display\\nex-display.exe)"
	default:
		return "nex-display binary is not installed on Linux (~/.nex-runner/display/nex-display)"
	}
}

func platformInstallHint() string {
	switch runtime.GOOS {
	case "darwin":
		return "Click Install to download signed NexDisplay.app from GitHub Releases (or open /Applications/NexDisplay.app)"
	case "windows":
		return "Copy nex-display-windows-amd64.exe to %USERPROFILE%\\.nex-runner\\display\\nex-display.exe (or click Install)"
	default:
		return "Copy nex-display-linux-<arch> to ~/.nex-runner/display/nex-display (or click Install)"
	}
}

// EnsureConnected dials an already-running NexDisplay.app socket (Unix), or spawns `nex-display`
// passing `--ipc-tcp 127.0.0.1:<port>` on Windows or `--ipc-socket <ephemeral>` on Unix.
// Once connected, sends INIT (0x01) and waits for READY (0x81).
func (c *IPCClient) EnsureConnected(ctx context.Context, initParams InitParams) (*ReadyPayload, error) {
	c.mu.Lock()
	if c.conn != nil && c.ready != nil {
		cp := *c.ready
		c.mu.Unlock()
		return &cp, nil
	}
	c.mu.Unlock()

	var conn net.Conn
	var childCmd *exec.Cmd
	var ln net.Listener
	var ephemeralSock string

	// Attempt 1: on non-Windows, dial an already-running standalone daemon/app socket if present.
	if runtime.GOOS != "windows" && c.socketPath != "" {
		var d net.Dialer
		dialCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
		dialConn, dialErr := d.DialContext(dialCtx, "unix", c.socketPath)
		cancel()
		if dialErr == nil {
			conn = dialConn
		}
	}

	if conn == nil {
		// Attempt 2: spawn nex-display sidecar child.
		bin := ResolveBinaryPath()
		if bin == "" {
			return nil, errors.New(platformNotInstalledMessage(c.socketPath))
		}
		var err error
		var cmd *exec.Cmd
		if runtime.GOOS == "windows" {
			ln, err = net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				return nil, fmt.Errorf("listen loopback display ipc: %w", err)
			}
			cmd = exec.Command(bin, "--ipc-tcp", ln.Addr().String())
		} else {
			ephemeralSock = filepath.Join(os.TempDir(), fmt.Sprintf("nex-disp-%d-%d.sock", os.Getpid(), time.Now().UnixNano()))
			_ = os.Remove(ephemeralSock)
			ln, err = net.Listen("unix", ephemeralSock)
			if err != nil {
				return nil, fmt.Errorf("listen ephemeral display socket: %w", err)
			}
			_ = os.Chmod(ephemeralSock, 0o600)
			cmd = exec.Command(bin, "--ipc-socket", ephemeralSock)
		}

		if err := cmd.Start(); err != nil {
			_ = ln.Close()
			if ephemeralSock != "" {
				_ = os.Remove(ephemeralSock)
			}
			return nil, fmt.Errorf("spawn nex-display: %w", err)
		}
		childCmd = cmd

		acceptCh := make(chan net.Conn, 1)
		errCh := make(chan error, 1)
		go func() {
			ac, aerr := ln.Accept()
			if aerr != nil {
				errCh <- aerr
				return
			}
			acceptCh <- ac
		}()
		select {
		case ac := <-acceptCh:
			conn = ac
		case aerr := <-errCh:
			_ = cmd.Process.Kill()
			_ = ln.Close()
			if ephemeralSock != "" {
				_ = os.Remove(ephemeralSock)
			}
			return nil, fmt.Errorf("accept nex-display: %w", aerr)
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
			_ = ln.Close()
			if ephemeralSock != "" {
				_ = os.Remove(ephemeralSock)
			}
			return nil, errors.New("timed out waiting for nex-display to connect")
		case <-ctx.Done():
			_ = cmd.Process.Kill()
			_ = ln.Close()
			if ephemeralSock != "" {
				_ = os.Remove(ephemeralSock)
			}
			return nil, ctx.Err()
		}
	}

	readyCh := make(chan ReadyPayload, 1)
	c.mu.Lock()
	if c.conn != nil {
		_ = c.conn.Close()
	}
	c.conn = conn
	c.childCmd = childCmd
	c.listener = ln
	c.ready = nil
	c.readyCh = readyCh
	c.mu.Unlock()

	go c.readLoop(conn)

	// Send INIT (0x01) per nex-display/docs/02-ipc-protocol.md
	if err := c.SendInit(initParams); err != nil {
		c.Close()
		return nil, fmt.Errorf("send INIT: %w", err)
	}

	select {
	case ready := <-readyCh:
		cp := ready
		return &cp, nil
	case <-time.After(3 * time.Second):
		c.Close()
		return nil, errors.New("timed out waiting for nex-display READY frame")
	case <-ctx.Done():
		c.Close()
		return nil, ctx.Err()
	}
}

func (c *IPCClient) readLoop(conn net.Conn) {
	defer func() {
		_ = conn.Close()
		c.mu.Lock()
		if c.conn == conn {
			c.conn = nil
			c.ready = nil
		}
		for id, ch := range c.pendingSnaps {
			close(ch)
			delete(c.pendingSnaps, id)
		}
		onDisc := c.onDisconnect
		c.mu.Unlock()
		if onDisc != nil {
			onDisc()
		}
	}()

	for {
		frame, err := ReadIPCFrame(conn)
		if err != nil {
			return
		}
		switch frame.Type {
		case MsgReady:
			ready := parseReadyJSON(frame.Payload)
			c.mu.Lock()
			c.ready = &ready
			rch := c.readyCh
			c.readyCh = nil
			c.mu.Unlock()
			if rch != nil {
				select {
				case rch <- ready:
				default:
				}
			}

		case MsgVideoAU:
			pkt, err := DecodeVideoAU(frame.Flags, frame.Payload)
			if err == nil {
				c.mu.Lock()
				cb := c.onVideo
				c.mu.Unlock()
				if cb != nil {
					cb(pkt)
				}
			}

		case MsgSnapshotResp:
			reqID, snap, err := DecodeSnapshotResp(frame.Payload)
			if err == nil {
				c.mu.Lock()
				ch := c.pendingSnaps[reqID]
				if ch != nil {
					delete(c.pendingSnaps, reqID)
				}
				c.mu.Unlock()
				if ch != nil {
					ch <- snap
				}
			}

		case MsgCursorShape:
			var cur CursorInfo
			if json.Unmarshal(frame.Payload, &cur) == nil {
				c.mu.Lock()
				cb := c.onCursor
				c.mu.Unlock()
				if cb != nil {
					cb(cur)
				}
			}

		case MsgClipboardChanged:
			c.mu.Lock()
			cb := c.onClipboard
			c.mu.Unlock()
			if cb != nil {
				cb(string(frame.Payload))
			}

		case MsgGeometryChanged:
			var g struct {
				LogicalWidth  int     `json:"logical_width"`
				LogicalHeight int     `json:"logical_height"`
				ScaleFactor   float64 `json:"scale_factor"`
			}
			if json.Unmarshal(frame.Payload, &g) == nil {
				c.mu.Lock()
				if c.ready != nil && len(c.ready.Displays) > 0 {
					c.ready.Displays[0].Width = g.LogicalWidth
					c.ready.Displays[0].Height = g.LogicalHeight
					if g.ScaleFactor > 0 {
						c.ready.Displays[0].ScaleFactor = g.ScaleFactor
					}
				}
				cb := c.onGeometry
				c.mu.Unlock()
				if cb != nil {
					cb(g.LogicalWidth, g.LogicalHeight, g.ScaleFactor)
				}
			}

		case MsgError:
			var errObj struct {
				Code    string `json:"code"`
				Message string `json:"message"`
				Fatal   bool   `json:"fatal"`
			}
			if json.Unmarshal(frame.Payload, &errObj) == nil {
				c.mu.Lock()
				cb := c.onError
				c.mu.Unlock()
				if cb != nil {
					cb(errObj.Code, errObj.Message, errObj.Fatal)
				}
			}
		}
	}
}

func parseReadyJSON(raw []byte) ReadyPayload {
	var wire struct {
		Version        string            `json:"version"`
		Backend        string            `json:"backend"`
		HasGPU         bool              `json:"has_gpu"`
		Codec          string            `json:"codec"`
		CodecTier      string            `json:"codec_tier"`
		EncoderName    string            `json:"encoder_name"`
		LogicalWidth   int               `json:"logical_width"`
		LogicalHeight  int               `json:"logical_height"`
		PhysicalWidth  int               `json:"physical_width"`
		PhysicalHeight int               `json:"physical_height"`
		ScaleFactor    float64           `json:"scale_factor"`
		Codecs         []CodecCapability `json:"codecs"`
		Displays       []DisplayInfo     `json:"displays"`
		Permissions    struct {
			ScreenCapture   bool `json:"screen_capture"`
			InputInjection  bool `json:"input_injection"`
			ScreenRecording bool `json:"screen_recording"`
			Accessibility   bool `json:"accessibility"`
		} `json:"permissions"`
	}
	_ = json.Unmarshal(raw, &wire)
	out := ReadyPayload{
		Version:  wire.Version,
		Backend:  wire.Backend,
		HasGPU:   wire.HasGPU || strings.EqualFold(wire.CodecTier, "hardware"),
		Codecs:   wire.Codecs,
		Displays: wire.Displays,
		Permissions: PermissionsStatus{
			ScreenRecording: wire.Permissions.ScreenCapture || wire.Permissions.ScreenRecording,
			Accessibility:   wire.Permissions.InputInjection || wire.Permissions.Accessibility,
		},
	}
	if len(out.Codecs) == 0 && wire.Codec != "" {
		accel := wire.CodecTier
		if accel == "" {
			accel = "hardware"
		}
		out.Codecs = []CodecCapability{{
			Codec:   wire.Codec,
			Accel:   accel,
			Encoder: wire.EncoderName,
		}}
	}
	if len(out.Displays) == 0 && wire.LogicalWidth > 0 && wire.LogicalHeight > 0 {
		scale := wire.ScaleFactor
		if scale <= 0 {
			scale = 1.0
		}
		out.Displays = []DisplayInfo{{
			ID:             "main",
			Name:           "Main Display",
			Width:          wire.LogicalWidth,
			Height:         wire.LogicalHeight,
			PhysicalWidth:  wire.PhysicalWidth,
			PhysicalHeight: wire.PhysicalHeight,
			ScaleFactor:    scale,
			Primary:        true,
		}}
	}
	return out
}

func (c *IPCClient) sendFrame(msgType byte, flags uint16, payload []byte) error {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if conn == nil {
		return errors.New("nex-display not connected")
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return WriteIPCFrame(conn, msgType, flags, payload)
}

func (c *IPCClient) SendInit(params InitParams) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.sendFrame(MsgInit, 0, raw)
}

func (c *IPCClient) SendStop() error {
	if !c.Connected() {
		return nil
	}
	return c.sendFrame(MsgStop, 0, nil)
}

func (c *IPCClient) SendPauseStream(paused bool) error {
	if !c.Connected() {
		return nil
	}
	var b byte
	if paused {
		b = 1
	}
	return c.sendFrame(MsgPauseStream, 0, []byte{b})
}

func (c *IPCClient) SendResize(width, height int, dpr float64) error {
	raw, _ := json.Marshal(map[string]any{"width": width, "height": height, "dpr": dpr})
	return c.sendFrame(MsgResize, 0, raw)
}

func (c *IPCClient) SendForceIDR() error {
	if !c.Connected() {
		return nil
	}
	return c.sendFrame(MsgForceIDR, 0, nil)
}

func (c *IPCClient) SendSetBitrate(bps uint32) error {
	if !c.Connected() {
		return nil
	}
	var buf [4]byte
	binary.LittleEndian.PutUint32(buf[:], bps)
	return c.sendFrame(MsgSetBitrate, 0, buf[:])
}

func (c *IPCClient) SendSetFPS(fps uint16) error {
	if !c.Connected() {
		return nil
	}
	var buf [2]byte
	binary.LittleEndian.PutUint16(buf[:], fps)
	return c.sendFrame(MsgSetFPS, 0, buf[:])
}

func (c *IPCClient) SendMouse(m MousePacket) error {
	return c.sendFrame(MsgInputMouse, 0, EncodeMousePacket(m))
}

func (c *IPCClient) SendKey(code, key string, modifiers uint16, down bool) error {
	raw, _ := json.Marshal(map[string]any{
		"code":      code,
		"key":       key,
		"modifiers": modifiers,
		"down":      down,
	})
	return c.sendFrame(MsgInputKey, 0, raw)
}

func (c *IPCClient) SendText(text string) error {
	return c.sendFrame(MsgInputText, 0, []byte(text))
}

func (c *IPCClient) SendClipboard(text string) error {
	return c.sendFrame(MsgClipboardSet, 0, []byte(text))
}

func (c *IPCClient) Snapshot(ctx context.Context, maxWidth, maxHeight int) (SnapshotResult, error) {
	if _, err := c.EnsureConnected(ctx, InitParams{
		TargetKind: "desktop",
		Codec:      "h264",
		CodecTier:  "auto",
		MaxFPS:     30,
		BitrateBps: 3_000_000,
		EnableGPU:  true,
	}); err != nil {
		return SnapshotResult{}, err
	}
	reqID := c.reqSeq.Add(1)
	ch := make(chan SnapshotResult, 1)
	c.mu.Lock()
	c.pendingSnaps[reqID] = ch
	c.mu.Unlock()

	params := map[string]any{"req_id": reqID}
	if maxWidth > 0 {
		params["max_width"] = maxWidth
	}
	if maxHeight > 0 {
		params["max_height"] = maxHeight
	}
	raw, _ := json.Marshal(params)
	if err := c.sendFrame(MsgSnapshotReq, 0, raw); err != nil {
		c.mu.Lock()
		delete(c.pendingSnaps, reqID)
		c.mu.Unlock()
		return SnapshotResult{}, err
	}

	select {
	case snap, ok := <-ch:
		if !ok {
			return SnapshotResult{}, errors.New("nex-display disconnected during snapshot")
		}
		return snap, nil
	case <-time.After(8 * time.Second):
		c.mu.Lock()
		delete(c.pendingSnaps, reqID)
		c.mu.Unlock()
		return SnapshotResult{}, errors.New("nex-display snapshot timed out")
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pendingSnaps, reqID)
		c.mu.Unlock()
		return SnapshotResult{}, ctx.Err()
	}
}

func (c *IPCClient) Close() {
	c.mu.Lock()
	conn := c.conn
	cmd := c.childCmd
	ln := c.listener
	c.conn = nil
	c.childCmd = nil
	c.listener = nil
	c.ready = nil
	c.mu.Unlock()

	if conn != nil {
		_ = WriteIPCFrame(conn, MsgStop, 0, nil)
		_ = conn.Close()
	}
	if ln != nil {
		_ = ln.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
