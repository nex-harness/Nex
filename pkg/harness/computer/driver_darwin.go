//go:build darwin

package computer

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// darwinFallbackDriver provides basic macOS screen capture and AppleScript input
// when the Nex.app Swift companion socket is not running.
type darwinFallbackDriver struct{}

func newFallbackDriver() Driver {
	return &darwinFallbackDriver{}
}

func (d *darwinFallbackDriver) Permissions(ctx context.Context) (PermissionsStatus, error) {
	return PermissionsStatus{}, nil
}

func (d *darwinFallbackDriver) Displays(ctx context.Context) ([]DisplayInfo, error) {
	return []DisplayInfo{{
		ID:      "main",
		Name:    "Main Display",
		Width:   1440,
		Height:  900,
		Scale:   2,
		Primary: true,
	}}, nil
}

func (d *darwinFallbackDriver) ActiveWindow(ctx context.Context) (WindowInfo, error) {
	script := `tell application "System Events" to get name of first application process whose frontmost is true`
	out, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script).Output()
	if err != nil {
		return WindowInfo{}, nil
	}
	return WindowInfo{AppName: strings.TrimSpace(string(out))}, nil
}

func (d *darwinFallbackDriver) Capture(ctx context.Context, _ string, maxLongEdge, quality int) (CaptureResult, error) {
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("nex-cu-%d.jpg", os.Getpid()))
	defer os.Remove(tmp)

	cmd := exec.CommandContext(ctx, "/usr/sbin/screencapture", "-x", "-t", "jpg", tmp)
	if out, err := cmd.CombinedOutput(); err != nil {
		return CaptureResult{}, newError(ErrExecutionError, fmt.Sprintf("screencapture failed: %v (%s)", err, strings.TrimSpace(string(out))))
	}
	raw, err := os.ReadFile(tmp)
	if err != nil {
		return CaptureResult{}, newError(ErrExecutionError, "read screenshot: "+err.Error())
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	w, h := 1280, 720
	if err == nil && cfg.Width > 0 && cfg.Height > 0 {
		w, h = cfg.Width, cfg.Height
	}
	if quality <= 0 || quality > 100 {
		quality = 65
	}
	_ = jpeg.DefaultQuality
	return CaptureResult{
		JPEG:          raw,
		JPEGBase64:    base64.StdEncoding.EncodeToString(raw),
		Width:         w,
		Height:        h,
		LogicalWidth:  w,
		LogicalHeight: h,
		Scale:         1,
		DisplayID:     "main",
	}, nil
}

func (d *darwinFallbackDriver) MouseMove(ctx context.Context, x, y int) error {
	return newError(ErrBridgeOffline, "mouse_move requires Nex.app companion to be running")
}

func (d *darwinFallbackDriver) MouseClick(ctx context.Context, x, y int, button string, clicks int) error {
	return newError(ErrBridgeOffline, "mouse_click requires Nex.app companion to be running")
}

func (d *darwinFallbackDriver) MouseDrag(ctx context.Context, fromX, fromY, toX, toY int) error {
	return newError(ErrBridgeOffline, "mouse_drag requires Nex.app companion to be running")
}

func (d *darwinFallbackDriver) Scroll(ctx context.Context, x, y, dx, dy int) error {
	return newError(ErrBridgeOffline, "scroll requires Nex.app companion to be running")
}

func (d *darwinFallbackDriver) KeyPress(ctx context.Context, combo string) error {
	return newError(ErrBridgeOffline, "key_press requires Nex.app companion to be running")
}

func (d *darwinFallbackDriver) TypeText(ctx context.Context, text string) error {
	escaped := strings.ReplaceAll(text, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	script := fmt.Sprintf(`tell application "System Events" to keystroke "%s"`, escaped)
	if out, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script).CombinedOutput(); err != nil {
		return newError(ErrExecutionError, fmt.Sprintf("osascript keystroke failed: %v (%s)", err, strings.TrimSpace(string(out))))
	}
	return nil
}

func (d *darwinFallbackDriver) SetHUD(ctx context.Context, active bool) error {
	return nil
}
