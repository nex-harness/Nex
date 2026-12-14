package runner

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
)

// acpEvents converts ACP `session/update` notifications into Nex Agent Loop events.
//
// ACP streams incremental updates (text/thinking chunks plus tool call lifecycle), while the
// Nex event stream expects authoritative `EventMessageEnd` messages. This translator therefore
// segments the stream: text/thinking runs become an assistant message that is flushed with an
// authoritative `EventMessageEnd` whenever the message id changes, a tool call starts, or
// `finish()` is called.
type acpEvents struct {
	emit func(agent.Event)

	sessionID string

	// Current open segment (text/thinking run).
	open      bool
	messageID string
	lastKind  string
	blocks    []ai.ContentBlock

	// All blocks emitted so far, used to build the authoritative final message.
	all []ai.ContentBlock

	tools map[string]*acpToolState
	order []string
}

// acpToolState tracks a single ACP tool call so terminal updates are emitted exactly once.
type acpToolState struct {
	id      string
	name    string
	args    json.RawMessage
	result  tools.Result
	started bool
	done    bool
}

// acpUpdateParams mirrors the subset of `session/update` params consumed by the translator.
type acpUpdateParams struct {
	SessionID string `json:"sessionId"`
	MessageID string `json:"messageId"`
	Update    struct {
		SessionUpdate string          `json:"sessionUpdate"`
		MessageID     string          `json:"messageId"`
		Content       json.RawMessage `json:"content"`
		ToolCallID    string          `json:"toolCallId"`
		Title         string          `json:"title"`
		Name          string          `json:"name"`
		Kind          string          `json:"kind"`
		Status        string          `json:"status"`
		RawInput      json.RawMessage `json:"rawInput"`
		RawOutput     json.RawMessage `json:"rawOutput"`
	} `json:"update"`
}

// acpContentBlock covers both chunk blocks and tool-call content items.
type acpContentBlock struct {
	Type     string          `json:"type"`
	Text     string          `json:"text"`
	Data     string          `json:"data"`
	MimeType string          `json:"mimeType"`
	Content  json.RawMessage `json:"content"`
	Path     string          `json:"path"`
	OldText  string          `json:"oldText"`
	NewText  string          `json:"newText"`
}

// newACPEvents creates a translator emitting into the provided sink.
func newACPEvents(emit func(agent.Event)) *acpEvents {
	return &acpEvents{
		emit:  emit,
		tools: make(map[string]*acpToolState),
	}
}

// update consumes one raw `session/update` params payload. Unknown or malformed payloads are ignored.
func (a *acpEvents) update(params json.RawMessage) {
	if a == nil || len(params) == 0 {
		return
	}
	var p acpUpdateParams
	if err := json.Unmarshal(params, &p); err != nil {
		return
	}
	if p.SessionID != "" {
		a.sessionID = p.SessionID
	}
	u := p.Update
	switch u.SessionUpdate {
	case "agent_message_chunk":
		a.handleChunk(acpMessageID(p.MessageID, u.MessageID), "text", u.Content)
	case "agent_thought_chunk":
		a.handleChunk(acpMessageID(p.MessageID, u.MessageID), "thinking", u.Content)
	case "tool_call", "tool_call_update":
		a.handleTool(&p)
	default:
		// user_message_chunk and all other session updates carry no assistant output.
	}
}

// finish closes dangling tool calls, flushes the open segment and returns the authoritative
// assistant message assembled from every emitted block (nil when nothing was produced).
func (a *acpEvents) finish() *ai.Message {
	return a.finishWithError(false)
}

func (a *acpEvents) finishWithError(aborted bool) *ai.Message {
	if a == nil {
		return nil
	}
	for _, id := range a.order {
		st := a.tools[id]
		if st == nil || st.done || !st.started {
			continue
		}
		st.done = true
		res := st.result
		if aborted {
			res.IsError = true
		}
		a.emitEvent(agent.Event{
			Type:       agent.EventToolExecutionEnd,
			ToolCallID: st.id,
			ToolName:   st.name,
			ToolArgs:   st.args,
			ToolResult: &res,
		})
	}
	a.flushSegment()
	if len(a.all) == 0 {
		return nil
	}
	msg := a.buildMessage(a.all)
	return &msg
}

func (a *acpEvents) emitEvent(ev agent.Event) {
	if a.emit == nil {
		return
	}
	a.emit(ev)
}

func (a *acpEvents) handleChunk(messageID, kind string, content json.RawMessage) {
	text := acpBlockText(content)
	images := acpBlockImages(content)
	if text == "" && len(images) == 0 {
		return
	}
	if a.open && a.messageID != "" && messageID != "" && messageID != a.messageID {
		a.flushSegment()
	}
	if messageID != "" {
		a.messageID = messageID
	}
	a.ensureOpen()
	if text != "" {
		a.appendBlock(kind, text)
		a.emitEvent(agent.Event{
			Type:      agent.EventMessageUpdate,
			DeltaKind: kind,
			Delta:     text,
		})
	}
	for _, img := range images {
		a.blocks = append(a.blocks, img)
		a.lastKind = "image"
	}
}

func (a *acpEvents) ensureOpen() {
	if a.open {
		return
	}
	a.open = true
	a.lastKind = ""
	a.blocks = nil
	a.emitEvent(agent.Event{Type: agent.EventMessageStart})
}

func (a *acpEvents) appendBlock(kind, text string) {
	if n := len(a.blocks); n > 0 && a.lastKind == kind {
		last := &a.blocks[n-1]
		if kind == "thinking" && last.Type == ai.BlockThinking {
			last.Thinking += text
			return
		}
		if kind == "text" && last.Type == ai.BlockText {
			last.Text += text
			return
		}
	}
	if kind == "thinking" {
		a.blocks = append(a.blocks, ai.ThinkingBlock(text, ""))
	} else {
		a.blocks = append(a.blocks, ai.TextBlock(text))
	}
	a.lastKind = kind
}

// flushSegment emits an authoritative EventMessageEnd for the open text/thinking segment.
func (a *acpEvents) flushSegment() {
	if !a.open {
		return
	}
	a.open = false
	a.messageID = ""
	a.lastKind = ""
	blocks := a.blocks
	a.blocks = nil
	if len(blocks) == 0 {
		return
	}
	msg := a.buildMessage(blocks)
	a.all = append(a.all, blocks...)
	a.emitEvent(agent.Event{Type: agent.EventMessageEnd, Message: &msg})
}

func (a *acpEvents) buildMessage(blocks []ai.ContentBlock) ai.Message {
	content := make([]ai.ContentBlock, len(blocks))
	copy(content, blocks)
	return ai.Message{
		Role:      ai.RoleAssistant,
		Content:   content,
		Timestamp: time.Now().UnixMilli(),
	}
}

func (a *acpEvents) handleTool(p *acpUpdateParams) {
	u := p.Update
	id := u.ToolCallID
	if id == "" {
		return
	}
	st, ok := a.tools[id]
	if ok && st.done {
		// Terminal tool calls are emitted exactly once.
		return
	}
	if !ok {
		// A tool call always starts a new segment: flush pending text first.
		a.flushSegment()
		st = &acpToolState{
			id:   id,
			name: acpToolName(u.Name, u.Title, u.Kind),
			args: acpToolArgs(u.RawInput),
		}
		a.tools[id] = st
		a.order = append(a.order, id)

		block := ai.ToolCallBlock(st.id, st.name, st.args)
		msg := a.buildMessage([]ai.ContentBlock{block})
		a.all = append(a.all, block)
		a.emitEvent(agent.Event{Type: agent.EventMessageStart})
		a.emitEvent(agent.Event{Type: agent.EventMessageEnd, Message: &msg})

		st.started = true
		a.emitEvent(agent.Event{
			Type:       agent.EventToolExecutionStart,
			ToolCallID: st.id,
			ToolName:   st.name,
			ToolArgs:   st.args,
		})
	} else {
		if st.name == "" || st.name == "tool" {
			if name := acpToolName(u.Name, u.Title, u.Kind); name != "tool" {
				st.name = name
			}
		}
		if len(u.RawInput) > 0 && string(u.RawInput) != "null" {
			st.args = acpToolArgs(u.RawInput)
		}
	}

	terminal := u.Status == "completed" || u.Status == "failed"
	if output, diff, has := acpToolResult(u.Content, u.RawOutput); has {
		// ACP tool content replaces the previous content wholesale.
		st.result.Output = output
		st.result.Diff = diff
		if !terminal {
			res := st.result
			a.emitEvent(agent.Event{
				Type:       agent.EventToolExecutionUpdate,
				ToolCallID: st.id,
				ToolName:   st.name,
				ToolArgs:   st.args,
				ToolResult: &res,
			})
		}
	}

	if terminal {
		st.result.IsError = u.Status == "failed"
		st.done = true
		res := st.result
		a.emitEvent(agent.Event{
			Type:       agent.EventToolExecutionEnd,
			ToolCallID: st.id,
			ToolName:   st.name,
			ToolArgs:   st.args,
			ToolResult: &res,
		})
	}
}

func acpMessageID(paramsID, updateID string) string {
	if updateID != "" {
		return updateID
	}
	return paramsID
}

func acpToolName(name, title, kind string) string {
	for _, candidate := range []string{name, title, kind} {
		if strings.TrimSpace(candidate) != "" {
			return candidate
		}
	}
	return "tool"
}

func acpToolArgs(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return json.RawMessage(`{}`)
	}
	return raw
}

// acpBlockText extracts text from a chunk content block (object or array form).
func acpBlockText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var one acpContentBlock
	if err := json.Unmarshal(raw, &one); err == nil {
		if one.Text != "" {
			return one.Text
		}
		if len(one.Content) > 0 {
			return acpBlockText(one.Content)
		}
		return ""
	}
	var many []acpContentBlock
	if err := json.Unmarshal(raw, &many); err != nil {
		return ""
	}
	var b strings.Builder
	for _, item := range many {
		b.WriteString(acpBlockText(mustMarshal(item)))
	}
	return b.String()
}

func acpBlockImages(raw json.RawMessage) []ai.ContentBlock {
	if len(raw) == 0 {
		return nil
	}
	var one acpContentBlock
	if err := json.Unmarshal(raw, &one); err == nil {
		if one.Type == "image" && one.Data != "" {
			mime := one.MimeType
			if mime == "" {
				mime = "image/png"
			}
			return []ai.ContentBlock{{Type: ai.BlockImage, MimeType: mime, DataB64: one.Data}}
		}
		if len(one.Content) > 0 {
			return acpBlockImages(one.Content)
		}
		return nil
	}
	var many []acpContentBlock
	if err := json.Unmarshal(raw, &many); err != nil {
		return nil
	}
	var out []ai.ContentBlock
	for _, item := range many {
		out = append(out, acpBlockImages(mustMarshal(item))...)
	}
	return out
}

func mustMarshal(v any) json.RawMessage {
	out, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return out
}

// acpToolResult renders ACP tool content items into a tools.Result payload.
// The content array fully replaces any previously accumulated result.
func acpToolResult(content, rawOutput json.RawMessage) (output, diff string, ok bool) {
	if len(content) > 0 && string(content) != "null" {
		var items []acpContentBlock
		if err := json.Unmarshal(content, &items); err != nil {
			var one acpContentBlock
			if err2 := json.Unmarshal(content, &one); err2 != nil {
				return "", "", false
			}
			items = []acpContentBlock{one}
		}
		var outs, diffs []string
		for _, item := range items {
			switch item.Type {
			case "diff":
				diffs = append(diffs, acpFormatDiff(item.Path, item.OldText, item.NewText))
			case "content":
				if len(item.Content) > 0 {
					if text := acpBlockText(item.Content); text != "" {
						outs = append(outs, text)
					}
				} else if item.Text != "" {
					outs = append(outs, item.Text)
				}
			case "text":
				if item.Text != "" {
					outs = append(outs, item.Text)
				}
			}
		}
		return strings.Join(outs, "\n"), strings.Join(diffs, "\n"), true
	}
	if len(rawOutput) > 0 && string(rawOutput) != "null" {
		var s string
		if err := json.Unmarshal(rawOutput, &s); err == nil {
			return s, "", true
		}
		return string(rawOutput), "", true
	}
	return "", "", false
}

func acpFormatDiff(path, oldText, newText string) string {
	var b strings.Builder
	if path != "" {
		b.WriteString("--- a/" + path + "\n")
		b.WriteString("+++ b/" + path + "\n")
	}
	b.WriteString("@@\n")
	for _, line := range acpSplitLines(oldText) {
		b.WriteString("-" + line + "\n")
	}
	for _, line := range acpSplitLines(newText) {
		b.WriteString("+" + line + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func acpSplitLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.Split(s, "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	return lines
}
