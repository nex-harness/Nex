package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
)

// acpCaller is the minimal JSON-RPC surface configureACPSession needs from an
// ACP client (satisfied by *acp.Client).
type acpCaller interface {
	Call(ctx context.Context, method string, params, result any) error
}

// acpConfigOptionValue is one selectable value of an ACP config option.
type acpConfigOptionValue struct {
	Value string `json:"value"`
	ID    string `json:"id"`
	Name  string `json:"name"`
}

func (v acpConfigOptionValue) resolvedValue() string {
	if v.Value != "" {
		return v.Value
	}
	return v.ID
}

// acpConfigOption mirrors a single entry of the ACP `configOptions` array.
type acpConfigOption struct {
	ID           string                 `json:"id"`
	Category     string                 `json:"category"`
	CurrentValue string                 `json:"currentValue"`
	Type         string                 `json:"type"`
	Options      []acpConfigOptionValue `json:"options"`
}

// acpConfigState is the subset of a session/new | session/resume | session/load
// (or session/set_config_option) result that drives model / effort / mode selection.
type acpConfigState struct {
	ConfigOptions []acpConfigOption `json:"configOptions"`
	Models        *struct {
		AvailableModels []struct {
			ModelID string `json:"modelId"`
			ID      string `json:"id"`
			Name    string `json:"name"`
			Meta    struct {
				TotalContextTokens int   `json:"totalContextTokens"`
				ContextWindow      int   `json:"contextWindow"`
				ContextWindowSnake int   `json:"context_window"`
				ContextWindows     []int `json:"contextWindows"`
			} `json:"_meta"`
		} `json:"availableModels"`
		CurrentModelID string `json:"currentModelId"`
	} `json:"models"`
	Modes *struct {
		CurrentModeID  string `json:"currentModeId"`
		AvailableModes []struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"availableModes"`
	} `json:"modes"`
}

// acpReportedContextWindow extracts the active model's advertised context window
// from a session/new | session/resume | session/load result (e.g. Grok's
// `models.availableModels[]._meta.totalContextTokens`). Returns 0 when absent.
func acpReportedContextWindow(raw json.RawMessage, wantedModel string) int {
	state, err := parseACPConfig(raw)
	if err != nil || state.Models == nil || len(state.Models.AvailableModels) == 0 {
		return 0
	}
	target := strings.TrimSpace(wantedModel)
	if target == "" || strings.EqualFold(target, "default") {
		target = strings.TrimSpace(state.Models.CurrentModelID)
	}
	modelWindow := func(idx int) int {
		m := state.Models.AvailableModels[idx].Meta
		if w := firstPositiveInt(m.TotalContextTokens, m.ContextWindow, m.ContextWindowSnake); w > 0 {
			return w
		}
		if len(m.ContextWindows) > 0 && m.ContextWindows[0] > 0 {
			return m.ContextWindows[0]
		}
		return 0
	}
	if target != "" {
		for i, m := range state.Models.AvailableModels {
			if strings.EqualFold(m.ModelID, target) || strings.EqualFold(m.ID, target) || strings.EqualFold(m.Name, target) {
				if w := modelWindow(i); w > 0 {
					return w
				}
			}
		}
	}
	for i := range state.Models.AvailableModels {
		if w := modelWindow(i); w > 0 {
			return w
		}
	}
	return 0
}

// acpEffortAliases maps a Nex thinking effort onto the closest ACP values when
// the agent does not expose the requested level verbatim. Grok exposes
// reasoning_effort as low/medium/high/xhigh.
var acpEffortAliases = map[string][]string{
	"none":    {"low"},
	"off":     {"low"},
	"minimal": {"low"},
	"max":     {"xhigh", "high"},
	"xhigh":   {"xhigh", "high"},
	"x-high":  {"xhigh", "high"},
}

// parseACPConfig decodes a session result. Empty / null payloads decode into a
// zero state so resume and load results without config options are tolerated.
func parseACPConfig(raw json.RawMessage) (acpConfigState, error) {
	var state acpConfigState
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return state, nil
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		return acpConfigState{}, fmt.Errorf("ACP: invalid session config: %w", err)
	}
	return state, nil
}

// acpSelectable reports whether an option can be driven via set_config_option.
func acpSelectable(opt acpConfigOption) bool {
	return opt.ID != "" && len(opt.Options) > 0 && (opt.Type == "" || opt.Type == "select")
}

// acpFindOption returns the first selectable option matching any of the given
// categories / ids (case-insensitive).
func acpFindOption(opts []acpConfigOption, categories, ids []string) (acpConfigOption, bool) {
	for _, opt := range opts {
		if !acpSelectable(opt) {
			continue
		}
		for _, want := range categories {
			if strings.EqualFold(opt.Category, want) {
				return opt, true
			}
		}
		for _, want := range ids {
			if strings.EqualFold(opt.ID, want) {
				return opt, true
			}
		}
	}
	return acpConfigOption{}, false
}

// acpMatchValue resolves a wanted value against the option's advertised values.
// Exact value wins, then case-insensitive value, then display name. Aliases are
// only consulted when the wanted value itself is unavailable.
func acpMatchValue(opt acpConfigOption, want string, aliases ...string) (string, bool) {
	for _, cand := range append([]string{want}, aliases...) {
		if cand == "" {
			continue
		}
		for _, o := range opt.Options {
			if val := o.resolvedValue(); val == cand {
				return val, true
			}
		}
		for _, o := range opt.Options {
			if val := o.resolvedValue(); val != "" && strings.EqualFold(val, cand) {
				return val, true
			}
		}
		for _, o := range opt.Options {
			if val := o.resolvedValue(); val != "" && o.Name != "" && strings.EqualFold(o.Name, cand) {
				return val, true
			}
		}
	}
	return "", false
}

// acpSetConfigOption applies one option using its original id and returns the
// freshest config state reported by the agent (empty when it reports none).
func acpSetConfigOption(ctx context.Context, c acpCaller, id string, opt acpConfigOption, value string) (acpConfigState, error) {
	params := map[string]any{"sessionId": id, "configId": opt.ID, "value": value}
	var raw json.RawMessage
	if err := c.Call(ctx, "session/set_config_option", params, &raw); err != nil {
		return acpConfigState{}, fmt.Errorf("ACP session/set_config_option %q: %w", opt.ID, err)
	}
	next, err := parseACPConfig(raw)
	if err != nil {
		// A non-conforming echo must not lose the options we already know.
		return acpConfigState{ConfigOptions: []acpConfigOption{opt}}, nil
	}
	return next, nil
}

// configureACPSession applies the requested model, thinking effort and ACP
// permission mode to a freshly created / resumed ACP session. Empty or "default"
// model and empty effort keep the agent's own defaults. Newer agents expose
// `configOptions` (category model / thought_level / mode); older ones only
// expose `models.availableModels` plus session/set_model, and `modes` plus
// session/set_mode for permission modes.
func configureACPSession(ctx context.Context, c acpCaller, id string, init json.RawMessage, model, effort, mode string) error {
	state, err := parseACPConfig(init)
	if err != nil {
		return err
	}
	if c == nil || id == "" {
		return nil
	}

	wantModel := strings.TrimSpace(model)
	if strings.EqualFold(wantModel, "default") {
		wantModel = ""
	}
	if wantModel != "" {
		if opt, ok := acpFindOption(state.ConfigOptions, []string{"model"}, []string{"model"}); ok {
			if value, ok := acpMatchValue(opt, wantModel); ok && value != opt.CurrentValue {
				next, err := acpSetConfigOption(ctx, c, id, opt, value)
				if err != nil {
					return err
				}
				if len(next.ConfigOptions) > 0 {
					state.ConfigOptions = next.ConfigOptions
				}
			}
		} else if state.Models != nil && len(state.Models.AvailableModels) > 0 {
			if modelID, ok := acpMatchLegacyModel(state, wantModel); ok && modelID != state.Models.CurrentModelID {
				params := map[string]any{"sessionId": id, "modelId": modelID}
				var raw json.RawMessage
				if err := c.Call(ctx, "session/set_model", params, &raw); err != nil {
					return fmt.Errorf("ACP session/set_model: %w", err)
				}
			}
		}
	}

	wantEffort := strings.TrimSpace(effort)
	if wantEffort != "" && !strings.EqualFold(wantEffort, "default") {
		// The effort option may only appear after the model switch, so always read
		// the latest configOptions reported by the agent.
		if opt, ok := acpFindOption(state.ConfigOptions, []string{"thought_level"}, []string{"reasoning_effort", "thought_level"}); ok {
			if value, ok := acpMatchValue(opt, wantEffort, acpEffortAliases[strings.ToLower(wantEffort)]...); ok && value != opt.CurrentValue {
				next, err := acpSetConfigOption(ctx, c, id, opt, value)
				if err != nil {
					return err
				}
				if len(next.ConfigOptions) > 0 {
					state.ConfigOptions = next.ConfigOptions
				}
			}
		}
	}

	return applyACPMode(ctx, c, id, state, mode)
}

// acpReportedMode extracts the current ACP permission mode reported by the agent
// in a session/new | session/resume | session/load response.
func acpReportedMode(init json.RawMessage) string {
	state, err := parseACPConfig(init)
	if err != nil {
		return ""
	}
	if opt, ok := acpFindOption(state.ConfigOptions, []string{"mode"}, []string{"mode", "permission_mode"}); ok {
		if v := strings.TrimSpace(opt.CurrentValue); v != "" {
			return v
		}
	}
	if state.Modes != nil {
		if v := strings.TrimSpace(state.Modes.CurrentModeID); v != "" {
			return v
		}
	}
	return ""
}

// applyACPMode selects the requested ACP permission mode. It prefers the newer
// Session Config Options `mode` option (session/set_config_option) and falls
// back to legacy `modes` + session/set_mode. Failing closed is intentional: a
// requested mode that the agent does not advertise must not silently downgrade
// to a more permissive default.
func applyACPMode(ctx context.Context, c acpCaller, id string, state acpConfigState, mode string) error {
	want := strings.TrimSpace(mode)
	if want == "" || c == nil || id == "" {
		return nil
	}
	if opt, ok := acpFindOption(state.ConfigOptions, []string{"mode"}, []string{"mode", "permission_mode"}); ok {
		value, ok := acpMatchValue(opt, want)
		if !ok {
			return fmt.Errorf("ACP: agent does not offer mode %q", want)
		}
		if value == opt.CurrentValue {
			return nil
		}
		_, err := acpSetConfigOption(ctx, c, id, opt, value)
		return err
	}
	if state.Modes != nil && len(state.Modes.AvailableModes) > 0 {
		matched := ""
		for _, m := range state.Modes.AvailableModes {
			if m.ID == want {
				matched = m.ID
				break
			}
		}
		if matched == "" {
			for _, m := range state.Modes.AvailableModes {
				if strings.EqualFold(m.ID, want) || (m.Name != "" && strings.EqualFold(m.Name, want)) {
					matched = m.ID
					break
				}
			}
		}
		if matched == "" {
			return fmt.Errorf("ACP: agent does not offer mode %q", want)
		}
		if matched == state.Modes.CurrentModeID {
			return nil
		}
		var raw json.RawMessage
		if err := c.Call(ctx, "session/set_mode", map[string]any{"sessionId": id, "modeId": matched}, &raw); err != nil {
			return fmt.Errorf("ACP session/set_mode %q: %w", matched, err)
		}
		return nil
	}
	return errors.New("ACP: this agent does not expose selectable permission modes via ACP")
}

// acpMatchLegacyModel resolves a model against the pre-configOptions
// `models.availableModels` shape.
func acpMatchLegacyModel(state acpConfigState, want string) (string, bool) {
	if state.Models == nil {
		return "", false
	}
	for _, m := range state.Models.AvailableModels {
		if m.ModelID == want || m.ID == want {
			return firstNonEmpty(m.ModelID, m.ID), true
		}
	}
	for _, m := range state.Models.AvailableModels {
		if strings.EqualFold(m.ModelID, want) || strings.EqualFold(m.ID, want) || (m.Name != "" && strings.EqualFold(m.Name, want)) {
			return firstNonEmpty(m.ModelID, m.ID, m.Name), true
		}
	}
	return "", false
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// acpContent converts a Nex message into ACP prompt content blocks. Only text
// and inline base64 images are representable; anything else is an explicit
// error rather than a silently dropped block.
func acpContent(msg ai.Message, allowImage bool) ([]map[string]any, error) {
	if len(msg.Content) == 0 {
		return nil, fmt.Errorf("ACP: message has no content")
	}
	blocks := make([]map[string]any, 0, len(msg.Content))
	for _, b := range msg.Content {
		switch b.Type {
		case ai.BlockText:
			blocks = append(blocks, map[string]any{"type": "text", "text": b.Text})
		case ai.BlockImage:
			if !allowImage {
				return nil, fmt.Errorf("ACP: agent does not accept image content")
			}
			if b.DataB64 == "" {
				return nil, fmt.Errorf("ACP: image block has no inline data")
			}
			if b.MimeType == "" {
				return nil, fmt.Errorf("ACP: image block has no mime type")
			}
			blocks = append(blocks, map[string]any{"type": "image", "data": b.DataB64, "mimeType": b.MimeType})
		default:
			return nil, fmt.Errorf("ACP: unsupported content block type %q", string(b.Type))
		}
	}
	return blocks, nil
}

// acpApprovalOptions captures the selectable option IDs extracted from an ACP
// session/request_permission payload. AllowOnce and AllowAlways are kept strictly
// separate so a one-shot allow never silently upgrades into a permanent grant.
type acpApprovalOptions struct {
	AllowOnce        string
	AllowAlways      string
	AllowAlwaysLabel string
	DenyOnce         string
}

// acpApproval decodes a session/request_permission request. One-shot allow_once
// is required to surface a permission prompt; when allow_always is also advertised,
// it is exposed as an explicit opt-in approval scope ("acp_always").
func acpApproval(params json.RawMessage) (req agent.ApprovalRequest, opts acpApprovalOptions, err error) {
	var payload struct {
		SessionID string `json:"sessionId"`
		ToolCall  struct {
			ToolCallID string          `json:"toolCallId"`
			Title      string          `json:"title"`
			RawInput   json.RawMessage `json:"rawInput"`
		} `json:"toolCall"`
		Options []struct {
			OptionID string `json:"optionId"`
			Name     string `json:"name"`
			Kind     string `json:"kind"`
		} `json:"options"`
	}
	if err = json.Unmarshal(params, &payload); err != nil {
		return agent.ApprovalRequest{}, acpApprovalOptions{}, fmt.Errorf("ACP: invalid permission request: %w", err)
	}
	for _, opt := range payload.Options {
		if opt.OptionID == "" {
			continue
		}
		switch opt.Kind {
		case "allow_once":
			if opts.AllowOnce == "" {
				opts.AllowOnce = opt.OptionID
			}
		case "allow_always":
			if opts.AllowAlways == "" {
				opts.AllowAlways = opt.OptionID
				opts.AllowAlwaysLabel = strings.TrimSpace(opt.Name)
			}
		case "reject_once":
			if opts.DenyOnce == "" {
				opts.DenyOnce = opt.OptionID
			}
		}
	}
	args := payload.ToolCall.RawInput
	if len(strings.TrimSpace(string(args))) == 0 {
		args = json.RawMessage(`{}`)
	}
	req = agent.ApprovalRequest{
		ApprovalID: uuid.NewString(),
		SessionID:  payload.SessionID,
		ToolCallID: payload.ToolCall.ToolCallID,
		ToolName:   firstNonEmpty(payload.ToolCall.Title, payload.ToolCall.ToolCallID, "acp_tool"),
		Arguments:  args,
	}
	if opts.AllowOnce != "" && opts.AllowAlways != "" {
		req.ApprovalScopeKind = "acp_always"
		req.ApprovalScopeValue = opts.AllowAlways
		req.ApprovalScopeLabel = firstNonEmpty(opts.AllowAlwaysLabel, "Always allow")
	}
	return req, opts, nil
}

// acpDecision builds the session/request_permission response payload.
func acpDecision(id string) any {
	if id == "" {
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}
	}
	return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": id}}
}
