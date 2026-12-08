package computer

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// BridgeClient talks to the local macOS Nex.app Swift companion over a Unix Domain Socket
// using newline-delimited JSON-RPC.
type BridgeClient struct {
	socketPath string
	reqSeq     atomic.Uint64
}

func DefaultSocketPath() string {
	if p := strings.TrimSpace(os.Getenv("NEX_COMPANION_SOCKET")); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "/tmp/nex-companion.sock"
	}
	return filepath.Join(home, ".nex", "companion.sock")
}

func NewBridgeClient(socketPath string) *BridgeClient {
	if strings.TrimSpace(socketPath) == "" {
		socketPath = DefaultSocketPath()
	}
	return &BridgeClient{socketPath: socketPath}
}

func (c *BridgeClient) SocketPath() string {
	return c.socketPath
}

type rpcRequest struct {
	ID     string         `json:"id"`
	Method string         `json:"method"`
	Params map[string]any `json:"params,omitempty"`
}

type rpcResponse struct {
	ID     string          `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

func (c *BridgeClient) call(ctx context.Context, method string, params map[string]any, out any) error {
	var d net.Dialer
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	conn, err := d.DialContext(ctx, "unix", c.socketPath)
	if err != nil {
		return newError(ErrBridgeOffline, fmt.Sprintf("companion socket unavailable (%s): %v", c.socketPath, err))
	}
	defer conn.Close()

	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}

	id := fmt.Sprintf("req_%d", c.reqSeq.Add(1))
	reqBytes, err := json.Marshal(rpcRequest{ID: id, Method: method, Params: params})
	if err != nil {
		return err
	}
	reqBytes = append(reqBytes, '\n')
	if _, err := conn.Write(reqBytes); err != nil {
		return newError(ErrBridgeOffline, "write companion request failed: "+err.Error())
	}

	reader := bufio.NewReaderSize(conn, 4*1024*1024)
	line, err := reader.ReadBytes('\n')
	if err != nil {
		return newError(ErrBridgeOffline, "read companion response failed: "+err.Error())
	}

	var resp rpcResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		return newError(ErrExecutionError, "invalid companion response JSON: "+err.Error())
	}
	if resp.Error != "" {
		if strings.Contains(strings.ToLower(resp.Error), "permission") {
			return newError(ErrPermissionDenied, resp.Error)
		}
		return newError(ErrExecutionError, resp.Error)
	}
	if out != nil && len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, out); err != nil {
			return newError(ErrExecutionError, "decode companion result: "+err.Error())
		}
	}
	return nil
}

func (c *BridgeClient) Ping(ctx context.Context) (bool, error) {
	var res map[string]any
	if err := c.call(ctx, "ping", nil, &res); err != nil {
		return false, err
	}
	return true, nil
}

func (c *BridgeClient) Permissions(ctx context.Context) (PermissionsStatus, error) {
	var st PermissionsStatus
	if err := c.call(ctx, "permissions", nil, &st); err != nil {
		return st, err
	}
	return st, nil
}

func (c *BridgeClient) Displays(ctx context.Context) ([]DisplayInfo, error) {
	var res struct {
		Displays []DisplayInfo `json:"displays"`
	}
	if err := c.call(ctx, "displays", nil, &res); err != nil {
		return nil, err
	}
	return res.Displays, nil
}

func (c *BridgeClient) ActiveWindow(ctx context.Context) (WindowInfo, error) {
	var info WindowInfo
	if err := c.call(ctx, "active_window", nil, &info); err != nil {
		return info, err
	}
	return info, nil
}

func (c *BridgeClient) Capture(ctx context.Context, displayID string, maxLongEdge, quality int) (CaptureResult, error) {
	params := map[string]any{
		"max_long_edge": maxLongEdge,
		"quality":       quality,
	}
	if displayID != "" {
		params["display_id"] = displayID
	}
	var res CaptureResult
	if err := c.call(ctx, "capture", params, &res); err != nil {
		return res, err
	}
	if res.JPEGBase64 != "" {
		raw, err := base64.StdEncoding.DecodeString(res.JPEGBase64)
		if err != nil {
			return res, newError(ErrExecutionError, "decode capture jpeg: "+err.Error())
		}
		res.JPEG = raw
	}
	return res, nil
}

func (c *BridgeClient) MouseMove(ctx context.Context, x, y int) error {
	return c.call(ctx, "mouse_move", map[string]any{"x": x, "y": y}, nil)
}

func (c *BridgeClient) MouseClick(ctx context.Context, x, y int, button string, clicks int) error {
	if button == "" {
		button = "left"
	}
	if clicks <= 0 {
		clicks = 1
	}
	return c.call(ctx, "mouse_click", map[string]any{
		"x":      x,
		"y":      y,
		"button": button,
		"clicks": clicks,
	}, nil)
}

func (c *BridgeClient) MouseDrag(ctx context.Context, fromX, fromY, toX, toY int) error {
	return c.call(ctx, "mouse_drag", map[string]any{
		"from_x": fromX,
		"from_y": fromY,
		"to_x":   toX,
		"to_y":   toY,
	}, nil)
}

func (c *BridgeClient) Scroll(ctx context.Context, x, y, dx, dy int) error {
	return c.call(ctx, "scroll", map[string]any{
		"x":  x,
		"y":  y,
		"dx": dx,
		"dy": dy,
	}, nil)
}

func (c *BridgeClient) KeyPress(ctx context.Context, combo string) error {
	return c.call(ctx, "key_press", map[string]any{"key": combo}, nil)
}

func (c *BridgeClient) TypeText(ctx context.Context, text string) error {
	return c.call(ctx, "type_text", map[string]any{"text": text}, nil)
}

func (c *BridgeClient) SetHUD(ctx context.Context, active bool) error {
	return c.call(ctx, "set_hud", map[string]any{"active": active}, nil)
}
