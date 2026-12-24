package sessionimport

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/store"
)

type codexLine struct {
	Timestamp any             `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

type codexSessionMeta struct {
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
	CWD       string `json:"cwd"`
	Timestamp any    `json:"timestamp"`
}

type codexTurnContext struct {
	CWD   string `json:"cwd"`
	Model string `json:"model"`
}

type codexResponseItem struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Role      string          `json:"role"`
	Name      string          `json:"name"`
	CallID    string          `json:"call_id"`
	Arguments string          `json:"arguments"`
	Input     json.RawMessage `json:"input"`
	Output    json.RawMessage `json:"output"`
	Content   json.RawMessage `json:"content"`
	Summary   json.RawMessage `json:"summary"`
	Status    string          `json:"status"`
}

type codexContentPart struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	ImageURL string `json:"image_url"`
}

type codexEventMsg struct {
	Type           string `json:"type"`
	Message        string `json:"message"`
	Text           string `json:"text"`
	ThreadSettings *struct {
		Model string `json:"model"`
	} `json:"thread_settings"`
}

// ParseCodex converts an OpenAI Codex JSONL rollout transcript into a Nex ConvertedSession.
func ParseCodex(data []byte, fallbackTitle string) (*ConvertedSession, error) {
	b := newEventBuilder()
	var (
		sessionID     string
		workspacePath string
		model         string
		firstUserText string
		pendingThink  []string

		// Keep fallback events from event_msg in case an older Codex rollout lacks response_item messages.
		fallbackEvents []codexFallbackTurn
	)

	flushPendingThink := func() []ai.ContentBlock {
		if len(pendingThink) == 0 {
			return nil
		}
		joined := strings.TrimSpace(strings.Join(pendingThink, "\n\n"))
		pendingThink = nil
		if joined == "" {
			return nil
		}
		return []ai.ContentBlock{ai.ThinkingBlock(joined, "")}
	}

	reader := bufio.NewReaderSize(bytes.NewReader(data), 64*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var entry codexLine
				if json.Unmarshal(trimmed, &entry) == nil {
					ts := parseTimestampMS(entry.Timestamp)
					switch entry.Type {
					case "session_meta":
						var meta codexSessionMeta
						if json.Unmarshal(entry.Payload, &meta) == nil {
							if sessionID == "" {
								sessionID = strings.TrimSpace(meta.ID)
								if sessionID == "" {
									sessionID = strings.TrimSpace(meta.SessionID)
								}
							}
							if workspacePath == "" && strings.TrimSpace(meta.CWD) != "" {
								workspacePath = strings.TrimSpace(meta.CWD)
							}
							if mts := parseTimestampMS(meta.Timestamp); mts > 0 {
								b.recordTS(mts)
							}
						}
					case "turn_context":
						var tc codexTurnContext
						if json.Unmarshal(entry.Payload, &tc) == nil {
							if workspacePath == "" && strings.TrimSpace(tc.CWD) != "" {
								workspacePath = strings.TrimSpace(tc.CWD)
							}
							if strings.TrimSpace(tc.Model) != "" {
								model = strings.TrimSpace(tc.Model)
							}
						}
					case "event_msg":
						var ev codexEventMsg
						if json.Unmarshal(entry.Payload, &ev) == nil {
							if ev.ThreadSettings != nil && strings.TrimSpace(ev.ThreadSettings.Model) != "" {
								model = strings.TrimSpace(ev.ThreadSettings.Model)
							}
							switch ev.Type {
							case "user_message":
								txt := strings.TrimSpace(ev.Message)
								if txt == "" {
									txt = strings.TrimSpace(ev.Text)
								}
								if txt != "" && !isCodexInjectedUserText(txt) {
									fallbackEvents = append(fallbackEvents, codexFallbackTurn{role: "user", text: txt, ts: ts})
								}
							case "agent_message":
								txt := strings.TrimSpace(ev.Message)
								if txt == "" {
									txt = strings.TrimSpace(ev.Text)
								}
								if txt != "" {
									fallbackEvents = append(fallbackEvents, codexFallbackTurn{role: "assistant", text: txt, ts: ts})
								}
							}
						}
					case "response_item":
						var item codexResponseItem
						if json.Unmarshal(entry.Payload, &item) != nil {
							break
						}
						switch item.Type {
						case "message":
							switch strings.ToLower(strings.TrimSpace(item.Role)) {
							case "user":
								pendingThink = nil
								blocks := parseCodexUserParts(item.Content)
								if len(blocks) > 0 {
									if firstUserText == "" {
										for _, blk := range blocks {
											if blk.Type == ai.BlockText && strings.TrimSpace(blk.Text) != "" {
												firstUserText = blk.Text
												break
											}
										}
									}
									b.addUserMessage(blocks, ts)
								}
							case "assistant":
								blocks := flushPendingThink()
								blocks = append(blocks, parseCodexAssistantParts(item.Content)...)
								if len(blocks) > 0 {
									b.addAssistantMessage(blocks, ts)
								}
							}
						case "reasoning":
							if summary := extractCodexReasoningSummary(item.Summary, item.Content); summary != "" {
								pendingThink = append(pendingThink, summary)
							}
						case "function_call":
							callID := strings.TrimSpace(item.CallID)
							if callID == "" {
								callID = strings.TrimSpace(item.ID)
							}
							if callID == "" {
								callID = fmt.Sprintf("call_%d", b.seq+1)
							}
							blocks := flushPendingThink()
							blocks = append(blocks, ai.ToolCallBlock(callID, item.Name, normalizeToolArgsFromString(item.Arguments)))
							b.addAssistantMessage(blocks, ts)
						case "custom_tool_call":
							callID := strings.TrimSpace(item.CallID)
							if callID == "" {
								callID = strings.TrimSpace(item.ID)
							}
							if callID == "" {
								callID = fmt.Sprintf("call_%d", b.seq+1)
							}
							blocks := flushPendingThink()
							blocks = append(blocks, ai.ToolCallBlock(callID, item.Name, normalizeToolArgs(item.Input)))
							b.addAssistantMessage(blocks, ts)
						case "function_call_output", "custom_tool_call_output":
							callID := strings.TrimSpace(item.CallID)
							if callID == "" {
								break
							}
							out, extra := extractCodexToolOutput(item.Output)
							b.addToolResult(callID, "", out, false, extra, ts)
						}
					}
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, fmt.Errorf("read codex transcript: %w", err)
		}
	}

	if leftover := flushPendingThink(); len(leftover) > 0 {
		b.addAssistantMessage(leftover, b.lastTS)
	}

	// Fallback for legacy Codex rollouts that only logged event_msg turns.
	if b.messageCount == 0 && len(fallbackEvents) > 0 {
		for _, ft := range fallbackEvents {
			if ft.role == "user" {
				if firstUserText == "" {
					firstUserText = ft.text
				}
				b.addUserMessage([]ai.ContentBlock{ai.TextBlock(ft.text)}, ft.ts)
			} else {
				b.addAssistantMessage([]ai.ContentBlock{ai.TextBlock(ft.text)}, ft.ts)
			}
		}
	}

	events := b.finish()
	if len(events) == 0 {
		return nil, fmt.Errorf("no conversation messages found in Codex transcript")
	}

	title := cleanTitle(fallbackTitle, firstUserText)
	if strings.TrimSpace(fallbackTitle) == "" {
		title = cleanTitle(firstUserText, "")
	}
	if title == "Imported session" {
		title = formatSessionFallbackTitle(SourceCodex, sessionID)
	}

	sess := store.SessionRecord{
		Title:         title,
		WorkspacePath: workspacePath,
		Status:        "idle",
		CreatedAt:     b.firstTS,
		LastActiveAt:  b.lastTS,
	}
	return &ConvertedSession{
		Source:  SourceCodex,
		Session: sess,
		Events:  events,
		Model:   model,
	}, nil
}

type codexFallbackTurn struct {
	role string
	text string
	ts   int64
}

func isCodexInjectedUserText(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" {
		return true
	}
	injectedPrefixes := []string{
		"<environment_context>",
		"<recommended_plugins>",
		"<permissions instructions>",
		"<INSTRUCTIONS>",
		"<app-context>",
		"<skills_instructions>",
		"<collaboration_mode>",
		"<user_instructions>",
		"<turn_aborted>",
		"<multi_agent_role>",
		"<multi_agent_mode>",
		"# AGENTS.md instructions",
	}
	for _, p := range injectedPrefixes {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

func parseCodexUserParts(raw json.RawMessage) []ai.ContentBlock {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil && !isCodexInjectedUserText(s) {
			return []ai.ContentBlock{ai.TextBlock(s)}
		}
		return nil
	}
	var parts []codexContentPart
	if json.Unmarshal(trimmed, &parts) != nil {
		return nil
	}
	var out []ai.ContentBlock
	for _, p := range parts {
		switch p.Type {
		case "input_text", "text", "output_text":
			if !isCodexInjectedUserText(p.Text) {
				out = append(out, ai.TextBlock(p.Text))
			}
		case "input_image":
			if img, ok := parseDataOrURLImage(p.ImageURL); ok {
				out = append(out, img)
			}
		}
	}
	return out
}

func parseCodexAssistantParts(raw json.RawMessage) []ai.ContentBlock {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil && strings.TrimSpace(s) != "" {
			return []ai.ContentBlock{ai.TextBlock(s)}
		}
		return nil
	}
	var parts []codexContentPart
	if json.Unmarshal(trimmed, &parts) != nil {
		return nil
	}
	var out []ai.ContentBlock
	for _, p := range parts {
		switch p.Type {
		case "output_text", "text":
			if strings.TrimSpace(p.Text) != "" {
				out = append(out, ai.TextBlock(p.Text))
			}
		}
	}
	return out
}

func extractCodexReasoningSummary(summaryRaw, contentRaw json.RawMessage) string {
	extract := func(raw json.RawMessage) string {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || string(trimmed) == "null" || string(trimmed) == "[]" {
			return ""
		}
		var parts []struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(trimmed, &parts) == nil {
			var lines []string
			for _, p := range parts {
				if t := strings.TrimSpace(p.Text); t != "" {
					lines = append(lines, t)
				}
			}
			if len(lines) > 0 {
				return strings.Join(lines, "\n")
			}
		}
		var strs []string
		if json.Unmarshal(trimmed, &strs) == nil {
			var lines []string
			for _, s := range strs {
				if t := strings.TrimSpace(s); t != "" {
					lines = append(lines, t)
				}
			}
			return strings.Join(lines, "\n")
		}
		return ""
	}
	if s := extract(summaryRaw); s != "" {
		return s
	}
	return extract(contentRaw)
}

func extractCodexToolOutput(raw json.RawMessage) (string, []ai.ContentBlock) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return "", nil
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return s, nil
		}
	}
	var parts []codexContentPart
	if json.Unmarshal(trimmed, &parts) == nil {
		var texts []string
		var extra []ai.ContentBlock
		for _, p := range parts {
			switch p.Type {
			case "input_text", "output_text", "text":
				if p.Text != "" {
					texts = append(texts, p.Text)
				}
			case "input_image":
				if img, ok := parseDataOrURLImage(p.ImageURL); ok {
					extra = append(extra, img)
				}
			}
		}
		return strings.Join(texts, ""), extra
	}
	return string(trimmed), nil
}

func parseDataOrURLImage(raw string) (ai.ContentBlock, bool) {
	u := strings.TrimSpace(raw)
	if u == "" {
		return ai.ContentBlock{}, false
	}
	if strings.HasPrefix(u, "data:") {
		if comma := strings.IndexByte(u, ','); comma > 5 {
			header := u[5:comma]
			data := u[comma+1:]
			mt := "image/png"
			if semi := strings.IndexByte(header, ';'); semi > 0 {
				mt = header[:semi]
			}
			if strings.Contains(header, ";base64") && data != "" {
				return ai.ImageBase64Block(mt, data), true
			}
		}
	}
	return ai.ContentBlock{Type: ai.BlockImage, ImageURL: u}, true
}
