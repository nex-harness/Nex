package computer

import "context"

// Driver abstracts OS-level screen capture and input injection.
type Driver interface {
	Permissions(ctx context.Context) (PermissionsStatus, error)
	Displays(ctx context.Context) ([]DisplayInfo, error)
	ActiveWindow(ctx context.Context) (WindowInfo, error)
	Capture(ctx context.Context, displayID string, maxLongEdge, quality int) (CaptureResult, error)
	MouseMove(ctx context.Context, x, y int) error
	MouseClick(ctx context.Context, x, y int, button string, clicks int) error
	MouseDrag(ctx context.Context, fromX, fromY, toX, toY int) error
	Scroll(ctx context.Context, x, y, dx, dy int) error
	KeyPress(ctx context.Context, combo string) error
	TypeText(ctx context.Context, text string) error
	SetHUD(ctx context.Context, active bool) error
}
