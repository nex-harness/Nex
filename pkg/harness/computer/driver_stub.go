//go:build !darwin

package computer

import "context"

type stubDriver struct{}

func newFallbackDriver() Driver {
	return &stubDriver{}
}

func (d *stubDriver) Permissions(ctx context.Context) (PermissionsStatus, error) {
	return PermissionsStatus{}, nil
}

func (d *stubDriver) Displays(ctx context.Context) ([]DisplayInfo, error) {
	return nil, newError(ErrBridgeOffline, "computer use companion not connected")
}

func (d *stubDriver) ActiveWindow(ctx context.Context) (WindowInfo, error) {
	return WindowInfo{}, nil
}

func (d *stubDriver) Capture(ctx context.Context, displayID string, maxLongEdge, quality int) (CaptureResult, error) {
	return CaptureResult{}, newError(ErrBridgeOffline, "computer use companion not connected")
}

func (d *stubDriver) MouseMove(ctx context.Context, x, y int) error {
	return newError(ErrBridgeOffline, "computer use companion not connected")
}

func (d *stubDriver) MouseClick(ctx context.Context, x, y int, button string, clicks int) error {
	return newError(ErrBridgeOffline, "computer use companion not connected")
}

func (d *stubDriver) MouseDrag(ctx context.Context, fromX, fromY, toX, toY int) error {
	return newError(ErrBridgeOffline, "computer use companion not connected")
}

func (d *stubDriver) Scroll(ctx context.Context, x, y, dx, dy int) error {
	return newError(ErrBridgeOffline, "computer use companion not connected")
}

func (d *stubDriver) KeyPress(ctx context.Context, combo string) error {
	return newError(ErrBridgeOffline, "computer use companion not connected")
}

func (d *stubDriver) TypeText(ctx context.Context, text string) error {
	return newError(ErrBridgeOffline, "computer use companion not connected")
}

func (d *stubDriver) SetHUD(ctx context.Context, active bool) error {
	return nil
}
