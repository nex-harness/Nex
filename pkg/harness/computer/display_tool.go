package computer

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/display"
	"github.com/nex-harness/nex/pkg/harness/tools"
)

// DisplayTool exposes Spec 19 desktop Computer Use actions backed by DisplayManager
// (lossless PNG snapshots + unified logical pixel coordinates + NexDisplay.app binary IPC).
type DisplayTool struct {
	mgr       *display.Manager
	sessionID string
	workDir   string
}

func NewDisplayTool(mgr *display.Manager, sessionID, workDir string) tools.Tool {
	return &DisplayTool{
		mgr:       mgr,
		sessionID: sessionID,
		workDir:   workDir,
	}
}

func (t *DisplayTool) Name() string     { return "computer" }
func (t *DisplayTool) Category() string { return "system" }

type displayToolArgs struct {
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
	Hotkey     string   `json:"hotkey,omitempty"`
	Direction  string   `json:"direction,omitempty"`
	Amount     int      `json:"amount,omitempty"`
	DisplayID  string   `json:"display_id,omitempty"`
	DurationMS int      `json:"duration_ms,omitempty"`
	Reason     string   `json:"reason,omitempty"`
	Message    string   `json:"message,omitempty"`
}

func (t *DisplayTool) IsReadOnly(rawArgs json.RawMessage) bool {
	var args displayToolArgs
	if json.Unmarshal(rawArgs, &args) != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(args.Action)) {
	case "screenshot", "list_displays", "active_window", "get_cursor", "wait", "request_handoff":
		return true
	default:
		return false
	}
}

func (t *DisplayTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{
		Name:     "computer",
		Category: "system",
		Description: "Control the local desktop via lossless PNG screenshots, mouse, and keyboard (powered by NexDisplay.app / nex-display).\n\n" +
			"- Observation: `screenshot` (lossless PNG + `logical_width`/`logical_height`/`scale_factor`), `list_displays`, `active_window`, `get_cursor`.\n" +
			"- Mouse: `click`, `dblclick` (alias `double_click`), `right_click`, `move`, `drag` (`from_x/from_y/to_x/to_y`), `scroll` (`direction`: up/down/left/right, `amount`).\n" +
			"- Keyboard: `type` (Unicode text), `key` / `hotkey` (shortcut combos like `cmd+c`, `cmd+space`, `return`, `escape`).\n" +
			"- Control: `wait` (`duration_ms`), `request_handoff` (pause for human login/2FA/CAPTCHA/payment).\n" +
			"- Coordinates `(x, y)` use unified logical screen points (`logical_width × logical_height`), automatically HiDPI-normalized by `nex-display`.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"action": {
					"type": "string",
					"enum": ["screenshot","list_displays","active_window","get_cursor","click","dblclick","double_click","right_click","move","drag","scroll","type","key","hotkey","wait","request_handoff"]
				},
				"x": {"type": "number", "description": "Logical screen X coordinate (0..logical_width)"},
				"y": {"type": "number", "description": "Logical screen Y coordinate (0..logical_height)"},
				"from_x": {"type": "number"},
				"from_y": {"type": "number"},
				"to_x": {"type": "number"},
				"to_y": {"type": "number"},
				"ref": {"type": "string", "description": "Optional element marker ref (reserved for SoM mode)"},
				"text": {"type": "string", "description": "Unicode text to type"},
				"key": {"type": "string", "description": "Key or shortcut combo such as cmd+c, return, escape"},
				"hotkey": {"type": "string", "description": "Alias for key shortcut combo"},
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

func (t *DisplayTool) Execute(ctx context.Context, _ string, rawArgs json.RawMessage, _ tools.UpdateFunc) (tools.Result, error) {
	if t.mgr == nil || !t.mgr.Enabled() {
		return errResult(newError(ErrDisabled, "computer use is disabled in settings")), nil
	}
	var args displayToolArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return errResult(newError(ErrInvalidArgs, "invalid computer arguments: "+err.Error())), nil
	}
	action := strings.ToLower(strings.TrimSpace(args.Action))

	switch action {
	case "list_displays":
		displays, err := t.mgr.Displays(ctx)
		if err != nil {
			return errResult(err), nil
		}
		b, _ := json.MarshalIndent(map[string]any{"displays": displays}, "", "  ")
		return tools.Result{Output: string(b)}, nil

	case "active_window":
		win, err := t.mgr.ActiveWindow(ctx)
		if err != nil {
			return errResult(err), nil
		}
		b, _ := json.MarshalIndent(win, "", "  ")
		return tools.Result{Output: string(b)}, nil

	case "get_cursor":
		cur, err := t.mgr.GetCursor(ctx)
		if err != nil {
			return errResult(err), nil
		}
		b, _ := json.MarshalIndent(cur, "", "  ")
		return tools.Result{Output: string(b)}, nil

	case "screenshot":
		return t.capturePNG(ctx, args.DisplayID, "screenshot")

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
			return t.capturePNG(ctx, args.DisplayID, fmt.Sprintf("waited %dms", ms))
		}
		return tools.Result{Output: fmt.Sprintf("waited %dms", ms)}, nil

	case "request_handoff":
		streamID := t.mgr.StreamIDForSession(t.sessionID)
		resumed, err := t.mgr.RequestHandoff(ctx, t.sessionID, streamID, display.TargetDesktop, args.Reason, args.Message)
		if err != nil {
			return errResult(err), nil
		}
		if !resumed {
			return errResult(newError(ErrHandoffCancelled, "human handoff cancelled")), nil
		}
		if t.mgr.Config().AutoScreenshot {
			return t.capturePNG(ctx, args.DisplayID, "human handoff completed and control returned")
		}
		return tools.Result{Output: "human handoff completed and control returned"}, nil
	}

	// Mutating desktop actions: illuminate NexDisplay.app HUD while acting.
	_ = t.mgr.SetHUD(ctx, true)
	defer func() {
		hCtx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
		defer cancel()
		_ = t.mgr.SetHUD(hCtx, false)
	}()

	var actErr error
	var summary string

	switch action {
	case "click", "dblclick", "double_click", "right_click", "move":
		if args.X == nil || args.Y == nil {
			return errResult(newError(ErrInvalidArgs, action+" requires logical x and y coordinates")), nil
		}
		lx, ly := int(math.Round(*args.X)), int(math.Round(*args.Y))
		switch action {
		case "move":
			actErr = t.mgr.CallAction(ctx, "mouse_move", map[string]any{"x": lx, "y": ly})
		case "click":
			actErr = t.mgr.CallAction(ctx, "mouse_click", map[string]any{"x": lx, "y": ly, "button": "left", "clicks": 1})
		case "dblclick", "double_click":
			actErr = t.mgr.CallAction(ctx, "mouse_click", map[string]any{"x": lx, "y": ly, "button": "left", "clicks": 2})
		case "right_click":
			actErr = t.mgr.CallAction(ctx, "mouse_click", map[string]any{"x": lx, "y": ly, "button": "right", "clicks": 1})
		}
		summary = fmt.Sprintf("%s at logical (%d, %d)", action, lx, ly)

	case "drag":
		if args.FromX == nil || args.FromY == nil || args.ToX == nil || args.ToY == nil {
			return errResult(newError(ErrInvalidArgs, "drag requires from_x, from_y, to_x, to_y")), nil
		}
		fx, fy := int(math.Round(*args.FromX)), int(math.Round(*args.FromY))
		tx, ty := int(math.Round(*args.ToX)), int(math.Round(*args.ToY))
		actErr = t.mgr.CallAction(ctx, "mouse_drag", map[string]any{"from_x": fx, "from_y": fy, "to_x": tx, "to_y": ty})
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
			lx, ly = int(math.Round(*args.X)), int(math.Round(*args.Y))
		}
		actErr = t.mgr.CallAction(ctx, "scroll", map[string]any{"x": lx, "y": ly, "dx": dx, "dy": dy})
		summary = fmt.Sprintf("scrolled %s (%d)", args.Direction, amt)

	case "type":
		if args.Text == "" {
			return errResult(newError(ErrInvalidArgs, "type requires non-empty text")), nil
		}
		actErr = t.mgr.CallAction(ctx, "type_text", map[string]any{"text": args.Text})
		summary = fmt.Sprintf("typed %d chars", len([]rune(args.Text)))

	case "key", "hotkey":
		combo := strings.TrimSpace(args.Key)
		if combo == "" {
			combo = strings.TrimSpace(args.Hotkey)
		}
		if combo == "" {
			return errResult(newError(ErrInvalidArgs, action+" requires non-empty key/hotkey combo")), nil
		}
		actErr = t.mgr.CallAction(ctx, "key_press", map[string]any{"key": combo})
		summary = fmt.Sprintf("pressed key %q", combo)

	default:
		return errResult(newError(ErrInvalidArgs, "unknown computer action: "+action)), nil
	}

	if actErr != nil {
		return errResult(actErr), nil
	}

	if t.mgr.Config().AutoScreenshot {
		select {
		case <-time.After(350 * time.Millisecond):
		case <-ctx.Done():
			return tools.Result{Output: summary}, nil
		}
		return t.capturePNG(ctx, args.DisplayID, summary)
	}
	return tools.Result{Output: summary}, nil
}

func (t *DisplayTool) capturePNG(ctx context.Context, displayID, note string) (tools.Result, error) {
	snap, err := t.mgr.Snapshot(ctx, t.sessionID, displayID, "png")
	if err != nil {
		return errResult(err), nil
	}
	var win *display.WindowInfo
	if w, err := t.mgr.ActiveWindow(ctx); err == nil && w.AppName != "" {
		win = &w
	}
	t.mgr.EmitActiveState(ctx, t.sessionID, &snap, win)

	meta := map[string]any{
		"note":           note,
		"format":         snap.Format,
		"width":          snap.Width,
		"height":         snap.Height,
		"logical_width":  snap.LogicalWidth,
		"logical_height": snap.LogicalHeight,
		"scale_factor":   snap.ScaleFactor,
		"display_id":     snap.DisplayID,
	}
	if win != nil {
		meta["active_window"] = win
	}
	metaJSON, _ := json.Marshal(meta)

	mime := "image/png"
	if snap.Format == "jpeg" {
		mime = "image/jpeg"
	}
	var extra []ai.ContentBlock
	if len(snap.Data) > 0 {
		extra = []ai.ContentBlock{ai.ImageBase64Block(mime, base64.StdEncoding.EncodeToString(snap.Data))}
	}
	return tools.Result{
		Output:      string(metaJSON),
		ExtraBlocks: extra,
	}, nil
}
