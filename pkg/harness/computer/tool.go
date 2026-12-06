package computer

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
)

// ComputerTool exposes desktop Computer Use operations to the LLM agent loop.
type ComputerTool struct {
	mgr       *Manager
	sessionID string
	workDir   string
}

func (t *ComputerTool) Name() string     { return "computer" }
func (t *ComputerTool) Category() string { return "system" }

type computerArgs struct {
	Action     string   `json:"action"`
	X          *float64 `json:"x,omitempty"`
	Y          *float64 `json:"y,omitempty"`
	FromX      *float64 `json:"from_x,omitempty"`
	FromY      *float64 `json:"from_y,omitempty"`
	ToX        *float64 `json:"to_x,omitempty"`
	ToY        *float64 `json:"to_y,omitempty"`
	Ref        string   `json:"ref,omitempty"` // reserved for V2 Set-of-Mark (#N)
	Text       string   `json:"text,omitempty"`
	Key        string   `json:"key,omitempty"`
	Direction  string   `json:"direction,omitempty"`
	Amount     int      `json:"amount,omitempty"`
	DisplayID  string   `json:"display_id,omitempty"`
	DurationMS int      `json:"duration_ms,omitempty"`
	Reason     string   `json:"reason,omitempty"`
	Message    string   `json:"message,omitempty"`
}

func (t *ComputerTool) IsReadOnly(rawArgs json.RawMessage) bool {
	var args computerArgs
	if json.Unmarshal(rawArgs, &args) != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(args.Action)) {
	case "screenshot", "list_displays", "active_window", "wait", "request_handoff":
		return true
	default:
		return false
	}
}

func (t *ComputerTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{
		Name:     "computer",
		Category: "system",
		Description: "Control the local desktop via screenshots, mouse, and keyboard (powered by Nex.app companion).\n\n" +
			"- Observation: `screenshot` (returns scaled JPEG + logical screen mapping), `list_displays`, `active_window`.\n" +
			"- Mouse: `click`, `double_click`, `right_click`, `move`, `drag` (`from_x/from_y/to_x/to_y`), `scroll` (`direction`: up/down/left/right, `amount`).\n" +
			"- Keyboard: `type` (Unicode text), `key` (shortcut combos like `cmd+c`, `cmd+space`, `return`, `escape`).\n" +
			"- Control: `wait` (`duration_ms`), `request_handoff` (pause for human login/2FA/CAPTCHA/payment).\n" +
			"- Coordinates `(x, y)` are in the pixel space of the most recent `screenshot`; Nex automatically maps them to physical/logical screen coordinates.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"action": {
					"type": "string",
					"enum": ["screenshot","list_displays","active_window","click","double_click","right_click","move","drag","scroll","type","key","wait","request_handoff"]
				},
				"x": {"type": "number", "description": "X coordinate in the latest screenshot pixel space"},
				"y": {"type": "number", "description": "Y coordinate in the latest screenshot pixel space"},
				"from_x": {"type": "number"},
				"from_y": {"type": "number"},
				"to_x": {"type": "number"},
				"to_y": {"type": "number"},
				"ref": {"type": "string", "description": "Optional element marker ref (reserved for SoM mode)"},
				"text": {"type": "string", "description": "Text to type"},
				"key": {"type": "string", "description": "Key or combo such as cmd+c, return, escape"},
				"direction": {"type": "string", "enum": ["up","down","left","right"]},
				"amount": {"type": "integer", "description": "Scroll amount in notches/lines (default 3)"},
				"display_id": {"type": "string"},
				"duration_ms": {"type": "integer"},
				"reason": {"type": "string"},
				"message": {"type": "string"}
			},
			"required": ["action"]
		}`),
	}
}

func errResult(err error) tools.Result {
	msg := err.Error()
	return tools.Result{
		Output: msg,
		IsError: true,
	}
}

func (t *ComputerTool) Execute(ctx context.Context, _ string, rawArgs json.RawMessage, _ tools.UpdateFunc) (tools.Result, error) {
	if t.mgr == nil || !t.mgr.Enabled() {
		return errResult(newError(ErrDisabled, "computer use is disabled in settings")), nil
	}
	var args computerArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return errResult(newError(ErrInvalidArgs, "invalid computer arguments: "+err.Error())), nil
	}

	action := strings.ToLower(strings.TrimSpace(args.Action))
	drv, _ := t.mgr.activeDriver(ctx)
	if drv == nil {
		return errResult(newError(ErrBridgeOffline, "no computer driver available")), nil
	}

	switch action {
	case "list_displays":
		displays, err := drv.Displays(ctx)
		if err != nil {
			return errResult(err), nil
		}
		b, _ := json.MarshalIndent(map[string]any{"displays": displays}, "", "  ")
		return tools.Result{Output: string(b)}, nil

	case "active_window":
		win, err := drv.ActiveWindow(ctx)
		if err != nil {
			return errResult(err), nil
		}
		b, _ := json.MarshalIndent(win, "", "  ")
		return tools.Result{Output: string(b)}, nil

	case "screenshot":
		return t.captureResult(ctx, args.DisplayID, "screenshot")

	case "wait":
		ms := args.DurationMS
		if ms <= 0 {
			ms = 1000
		}
		if ms > 15000 {
			ms = 15000
		}
		select {
		case <-time.After(time.Duration(ms) * time.Millisecond):
		case <-ctx.Done():
			return errResult(ctx.Err()), nil
		}
		if t.mgr.Config().AutoScreenshot {
			return t.captureResult(ctx, args.DisplayID, fmt.Sprintf("waited %dms", ms))
		}
		return tools.Result{Output: fmt.Sprintf("waited %dms", ms)}, nil

	case "request_handoff":
		streamID := t.mgr.streamIDForSession(t.sessionID)
		resumed, err := t.mgr.handoff.RequestHandoff(ctx, t.sessionID, streamID, args.Reason, args.Message)
		if err != nil {
			return errResult(err), nil
		}
		if !resumed {
			return errResult(newError(ErrHandoffCancelled, "human handoff cancelled")), nil
		}
		if t.mgr.Config().AutoScreenshot {
			return t.captureResult(ctx, args.DisplayID, "human handoff completed and control returned")
		}
		return tools.Result{Output: "human handoff completed and control returned"}, nil
	}

	// Mutating actions: activate HUD while executing
	_ = drv.SetHUD(ctx, true)
	defer func() {
		hCtx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
		defer cancel()
		_ = drv.SetHUD(hCtx, false)
	}()

	var actErr error
	var summary string

	switch action {
	case "click", "double_click", "right_click", "move":
		if args.X == nil || args.Y == nil {
			return errResult(newError(ErrInvalidArgs, action+" requires x and y coordinates")), nil
		}
		lx, ly := t.mgr.scaleCoord(t.sessionID, *args.X, *args.Y)
		switch action {
		case "move":
			actErr = drv.MouseMove(ctx, lx, ly)
		case "click":
			actErr = drv.MouseClick(ctx, lx, ly, "left", 1)
		case "double_click":
			actErr = drv.MouseClick(ctx, lx, ly, "left", 2)
		case "right_click":
			actErr = drv.MouseClick(ctx, lx, ly, "right", 1)
		}
		summary = fmt.Sprintf("%s at (%.0f, %.0f) -> logical (%d, %d)", action, *args.X, *args.Y, lx, ly)

	case "drag":
		if args.FromX == nil || args.FromY == nil || args.ToX == nil || args.ToY == nil {
			return errResult(newError(ErrInvalidArgs, "drag requires from_x, from_y, to_x, to_y")), nil
		}
		fx, fy := t.mgr.scaleCoord(t.sessionID, *args.FromX, *args.FromY)
		tx, ty := t.mgr.scaleCoord(t.sessionID, *args.ToX, *args.ToY)
		actErr = drv.MouseDrag(ctx, fx, fy, tx, ty)
		summary = fmt.Sprintf("dragged (%d,%d) -> (%d,%d)", fx, fy, tx, ty)

	case "scroll":
		amt := args.Amount
		if amt <= 0 {
			amt = 3
		}
		dx, dy := 0, 0
		switch strings.ToLower(strings.TrimSpace(args.Direction)) {
		case "up":
			dy = amt
		case "down", "":
			dy = -amt
		case "left":
			dx = amt
		case "right":
			dx = -amt
		}
		lx, ly := 0, 0
		if args.X != nil && args.Y != nil {
			lx, ly = t.mgr.scaleCoord(t.sessionID, *args.X, *args.Y)
		}
		actErr = drv.Scroll(ctx, lx, ly, dx, dy)
		summary = fmt.Sprintf("scrolled %s (%d)", args.Direction, amt)

	case "type":
		if args.Text == "" {
			return errResult(newError(ErrInvalidArgs, "type requires non-empty text")), nil
		}
		actErr = drv.TypeText(ctx, args.Text)
		summary = fmt.Sprintf("typed %d chars", len([]rune(args.Text)))

	case "key":
		if strings.TrimSpace(args.Key) == "" {
			return errResult(newError(ErrInvalidArgs, "key requires non-empty key combo")), nil
		}
		actErr = drv.KeyPress(ctx, args.Key)
		summary = fmt.Sprintf("pressed key %q", args.Key)

	default:
		return errResult(newError(ErrInvalidArgs, "unknown computer action: "+action)), nil
	}

	if actErr != nil {
		return errResult(actErr), nil
	}

	if t.mgr.Config().AutoScreenshot {
		// Brief settle delay so UI animations/focus changes appear in the follow-up screenshot.
		select {
		case <-time.After(350 * time.Millisecond):
		case <-ctx.Done():
			return tools.Result{Output: summary}, nil
		}
		return t.captureResult(ctx, args.DisplayID, summary)
	}
	return tools.Result{Output: summary}, nil
}

func (t *ComputerTool) captureResult(ctx context.Context, displayID, note string) (tools.Result, error) {
	cap, err := t.mgr.Capture(ctx, t.sessionID, displayID)
	if err != nil {
		return errResult(err), nil
	}
	drv, _ := t.mgr.activeDriver(ctx)
	var win *WindowInfo
	if drv != nil {
		if w, err := drv.ActiveWindow(ctx); err == nil && w.AppName != "" {
			win = &w
		}
	}
	t.mgr.emitSessionState(t.sessionID, true, &cap, win)

	meta := map[string]any{
		"note":           note,
		"width":          cap.Width,
		"height":         cap.Height,
		"logical_width":  cap.LogicalWidth,
		"logical_height": cap.LogicalHeight,
		"display_id":     cap.DisplayID,
	}
	if win != nil {
		meta["active_window"] = win
	}
	metaJSON, _ := json.Marshal(meta)

	b64 := cap.JPEGBase64
	if b64 == "" && len(cap.JPEG) > 0 {
		b64 = base64.StdEncoding.EncodeToString(cap.JPEG)
	}
	var extra []ai.ContentBlock
	if b64 != "" {
		extra = []ai.ContentBlock{ai.ImageBase64Block("image/jpeg", b64)}
	}
	return tools.Result{
		Output:     string(metaJSON),
		ExtraBlocks: extra,
	}, nil
}
