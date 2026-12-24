package sessionimport

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/store"
)

// eventBuilder constructs a valid, replayable Nex SessionEvent timeline from normalized turns.
type eventBuilder struct {
	events       []store.SessionEvent
	turnIdx      int
	turnOpen     bool
	seq          uint64
	firstTS      int64
	lastTS       int64
	messageCount int

	// Track tool calls seen in assistant messages so tool_result events carry tool_name / tool_args.
	toolMeta map[string]toolCallMeta
}

type toolCallMeta struct {
	name string
	args json.RawMessage
}

func newEventBuilder() *eventBuilder {
	return &eventBuilder{
		toolMeta: make(map[string]toolCallMeta),
	}
}

func (b *eventBuilder) recordTS(ts int64) int64 {
	if ts <= 0 {
		if b.lastTS > 0 {
			ts = b.lastTS
		} else {
			ts = time.Now().UnixMilli()
		}
	}
	if b.firstTS == 0 || ts < b.firstTS {
		b.firstTS = ts
	}
	if ts > b.lastTS {
		b.lastTS = ts
	}
	return ts
}

func (b *eventBuilder) emit(ev agent.Event, ts int64) {
	ts = b.recordTS(ts)
	b.seq++
	ev.TurnIdx = b.turnIdx
	raw, _ := json.Marshal(ev)
	b.events = append(b.events, store.SessionEvent{
		Seq:       b.seq,
		TurnIdx:   b.turnIdx,
		EventType: string(ev.Type),
		Payload:   raw,
		CreatedAt: ts,
	})
}

func (b *eventBuilder) closeTurn(ts int64) {
	if !b.turnOpen {
		return
	}
	b.emit(agent.Event{Type: agent.EventAgentEnd}, ts)
	b.turnOpen = false
}

func (b *eventBuilder) ensureTurnOpen(ts int64) {
	if b.turnOpen {
		return
	}
	b.turnIdx++
	b.turnOpen = true
	b.emit(agent.Event{Type: agent.EventAgentStart}, ts)
}

func (b *eventBuilder) addUserMessage(blocks []ai.ContentBlock, ts int64) {
	if len(blocks) == 0 {
		return
	}
	ts = b.recordTS(ts)
	b.closeTurn(ts)
	b.turnIdx++
	b.turnOpen = true
	b.emit(agent.Event{Type: agent.EventAgentStart}, ts)
	msg := ai.Message{
		Role:      ai.RoleUser,
		Content:   blocks,
		Timestamp: ts,
	}
	b.emit(agent.Event{
		Type:    agent.EventMessageEnd,
		Message: &msg,
	}, ts)
	b.messageCount++
}

func (b *eventBuilder) addAssistantMessage(blocks []ai.ContentBlock, ts int64) {
	if len(blocks) == 0 {
		return
	}
	ts = b.recordTS(ts)
	b.ensureTurnOpen(ts)
	for _, blk := range blocks {
		if blk.Type == ai.BlockToolCall && blk.ToolCallID != "" {
			args := blk.Arguments
			if len(args) == 0 {
				args = json.RawMessage(`{}`)
			}
			b.toolMeta[blk.ToolCallID] = toolCallMeta{
				name: blk.ToolName,
				args: args,
			}
		}
	}
	msg := ai.Message{
		Role:      ai.RoleAssistant,
		Content:   blocks,
		Timestamp: ts,
	}
	b.emit(agent.Event{
		Type:    agent.EventMessageEnd,
		Message: &msg,
	}, ts)
	b.messageCount++
}

func (b *eventBuilder) addToolResult(callID, toolName, output string, isError bool, extra []ai.ContentBlock, ts int64) {
	callID = strings.TrimSpace(callID)
	if callID == "" {
		return
	}
	ts = b.recordTS(ts)
	b.ensureTurnOpen(ts)
	meta, ok := b.toolMeta[callID]
	if toolName == "" && ok {
		toolName = meta.name
	}
	if toolName == "" {
		toolName = "tool"
	}
	args := meta.args
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	b.emit(agent.Event{
		Type:       agent.EventToolExecutionStart,
		ToolCallID: callID,
		ToolName:   toolName,
		ToolArgs:   args,
	}, ts)
	res := &tools.Result{
		Output:      output,
		IsError:     isError,
		ExtraBlocks: extra,
	}
	b.emit(agent.Event{
		Type:       agent.EventToolExecutionEnd,
		ToolCallID: callID,
		ToolName:   toolName,
		ToolArgs:   args,
		ToolResult: res,
	}, ts)
}

func (b *eventBuilder) finish() []store.SessionEvent {
	b.closeTurn(b.lastTS)
	return b.events
}

func parseTimestampMS(raw any) int64 {
	switch v := raw.(type) {
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return 0
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.999Z", "2006-01-02 15:04:05"} {
			if t, err := time.Parse(layout, s); err == nil {
				return t.UnixMilli()
			}
		}
	case float64:
		if v <= 0 {
			return 0
		}
		if v < 1e11 {
			return int64(v * 1000)
		}
		return int64(v)
	case int64:
		if v <= 0 {
			return 0
		}
		if v < 1e11 {
			return v * 1000
		}
		return v
	case json.Number:
		if f, err := v.Float64(); err == nil {
			return parseTimestampMS(f)
		}
	}
	return 0
}

func cleanTitle(raw string, fallback string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		s = strings.TrimSpace(fallback)
	}
	if s == "" {
		return "Imported session"
	}
	// Collapse whitespace/newlines into single spaces.
	fields := strings.Fields(s)
	s = strings.Join(fields, " ")
	const maxRunes = 80
	if utf8.RuneCountInString(s) > maxRunes {
		r := []rune(s)
		return strings.TrimSpace(string(r[:maxRunes-1])) + "…"
	}
	return s
}

func normalizeToolArgs(raw json.RawMessage) json.RawMessage {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return json.RawMessage(`{}`)
	}
	// If it's a JSON string containing a JSON object, unwrap it.
	if strings.HasPrefix(trimmed, `"`) {
		var str string
		if err := json.Unmarshal(raw, &str); err == nil {
			inner := strings.TrimSpace(str)
			if strings.HasPrefix(inner, "{") || strings.HasPrefix(inner, "[") {
				if json.Valid([]byte(inner)) {
					return json.RawMessage(inner)
				}
			}
			wrapped, _ := json.Marshal(map[string]string{"input": str})
			return wrapped
		}
	}
	if json.Valid([]byte(trimmed)) {
		return json.RawMessage(trimmed)
	}
	wrapped, _ := json.Marshal(map[string]string{"input": trimmed})
	return wrapped
}

func normalizeToolArgsFromString(s string) json.RawMessage {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return json.RawMessage(`{}`)
	}
	if (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) && json.Valid([]byte(trimmed)) {
		return json.RawMessage(trimmed)
	}
	wrapped, _ := json.Marshal(map[string]string{"input": s})
	return wrapped
}

func formatSessionFallbackTitle(source Source, id string) string {
	label := strings.ToUpper(string(source[:1])) + string(source[1:])
	if id != "" {
		short := id
		if len(short) > 12 {
			short = short[:12]
		}
		return fmt.Sprintf("%s session %s", label, short)
	}
	return fmt.Sprintf("Imported %s session", label)
}
