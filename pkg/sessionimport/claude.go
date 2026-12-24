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

type claudeLine struct {
	Type        string          `json:"type"`
	Subtype     string          `json:"subtype"`
	UUID        string          `json:"uuid"`
	ParentUUID  string          `json:"parentUuid"`
	SessionID   string          `json:"sessionId"`
	CWD         string          `json:"cwd"`
	Timestamp   any             `json:"timestamp"`
	IsSidechain bool            `json:"isSidechain"`
	IsMeta      bool            `json:"isMeta"`
	Summary     string          `json:"summary"`
	CustomTitle string          `json:"customTitle"`
	Message     json.RawMessage `json:"message"`
}

type claudeMessage struct {
	ID      string          `json:"id"`
	Role    string          `json:"role"`
	Model   string          `json:"model"`
	Content json.RawMessage `json:"content"`
}

type claudeBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
	Content   json.RawMessage `json:"content"`
	Source    *struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
		Data      string `json:"data"`
		URL       string `json:"url"`
	} `json:"source"`
}

// ParseClaude converts a Claude Code JSONL transcript into a Nex ConvertedSession.
func ParseClaude(data []byte, fallbackTitle string) (*ConvertedSession, error) {
	b := newEventBuilder()
	var (
		sessionID     string
		workspacePath string
		model         string
		customTitle   string
		summaryTitle  string
		firstUserText string
	)

	// Buffer consecutive assistant entries that share the same message.id.
	var (
		pendingAsstID     string
		pendingAsstTS     int64
		pendingAsstBlocks []ai.ContentBlock
	)
	flushAssistant := func() {
		if len(pendingAsstBlocks) > 0 {
			b.addAssistantMessage(pendingAsstBlocks, pendingAsstTS)
		}
		pendingAsstID = ""
		pendingAsstTS = 0
		pendingAsstBlocks = nil
	}

	reader := bufio.NewReaderSize(bytes.NewReader(data), 64*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var entry claudeLine
				if json.Unmarshal(trimmed, &entry) == nil {
					if sessionID == "" && entry.SessionID != "" {
						sessionID = entry.SessionID
					}
					if workspacePath == "" && strings.TrimSpace(entry.CWD) != "" {
						workspacePath = strings.TrimSpace(entry.CWD)
					}
					ts := parseTimestampMS(entry.Timestamp)

					switch entry.Type {
					case "custom-title":
						if t := strings.TrimSpace(entry.CustomTitle); t != "" {
							customTitle = t
						}
					case "summary":
						if t := strings.TrimSpace(entry.Summary); t != "" {
							summaryTitle = t
						}
					case "user":
						if entry.IsSidechain || entry.IsMeta || len(entry.Message) == 0 {
							break
						}
						var msg claudeMessage
						if json.Unmarshal(entry.Message, &msg) != nil {
							break
						}
						flushAssistant()
						userBlocks, toolResults := parseClaudeUserContent(msg.Content)
						for _, tr := range toolResults {
							b.addToolResult(tr.callID, "", tr.output, tr.isError, tr.extra, ts)
						}
						if len(userBlocks) > 0 {
							if firstUserText == "" {
								for _, blk := range userBlocks {
									if blk.Type == ai.BlockText && strings.TrimSpace(blk.Text) != "" {
										firstUserText = blk.Text
										break
									}
								}
							}
							b.addUserMessage(userBlocks, ts)
						}
					case "assistant":
						if entry.IsSidechain || len(entry.Message) == 0 {
							break
						}
						var msg claudeMessage
						if json.Unmarshal(entry.Message, &msg) != nil {
							break
						}
						if strings.TrimSpace(msg.Model) != "" {
							model = strings.TrimSpace(msg.Model)
						}
						blocks := parseClaudeAssistantContent(msg.Content)
						if len(blocks) == 0 {
							break
						}
						if pendingAsstID != "" && msg.ID != "" && pendingAsstID == msg.ID {
							pendingAsstBlocks = append(pendingAsstBlocks, blocks...)
							if ts > pendingAsstTS {
								pendingAsstTS = ts
							}
						} else {
							flushAssistant()
							pendingAsstID = msg.ID
							pendingAsstTS = ts
							pendingAsstBlocks = append(pendingAsstBlocks, blocks...)
							if pendingAsstID == "" {
								flushAssistant()
							}
						}
					}
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, fmt.Errorf("read claude transcript: %w", err)
		}
	}
	flushAssistant()

	events := b.finish()
	if len(events) == 0 {
		return nil, fmt.Errorf("no conversation messages found in Claude transcript")
	}

	title := customTitle
	if title == "" {
		title = summaryTitle
	}
	if title == "" {
		title = firstUserText
	}
	title = cleanTitle(title, fallbackTitle)
	if title == "Imported session" {
		title = formatSessionFallbackTitle(SourceClaude, sessionID)
	}

	sess := store.SessionRecord{
		Title:         title,
		WorkspacePath: workspacePath,
		Status:        "idle",
		CreatedAt:     b.firstTS,
		LastActiveAt:  b.lastTS,
	}
	return &ConvertedSession{
		Source:  SourceClaude,
		Session: sess,
		Events:  events,
		Model:   model,
	}, nil
}

type parsedToolResult struct {
	callID  string
	output  string
	isError bool
	extra   []ai.ContentBlock
}

func isClaudeNoiseUserText(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" {
		return true
	}
	noisePrefixes := []string{
		"<local-command-stdout>",
		"<local-command-stderr>",
		"<local-command-caveat>",
		"<command-name>",
		"<system-reminder>",
	}
	for _, p := range noisePrefixes {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

func parseClaudeUserContent(raw json.RawMessage) ([]ai.ContentBlock, []parsedToolResult) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, nil
	}
	if trimmed[0] == '"' {
		var text string
		if json.Unmarshal(trimmed, &text) == nil && !isClaudeNoiseUserText(text) {
			return []ai.ContentBlock{ai.TextBlock(text)}, nil
		}
		return nil, nil
	}
	var blocks []claudeBlock
	if json.Unmarshal(trimmed, &blocks) != nil {
		return nil, nil
	}
	var userBlocks []ai.ContentBlock
	var results []parsedToolResult
	for _, blk := range blocks {
		switch blk.Type {
		case "text":
			if !isClaudeNoiseUserText(blk.Text) {
				userBlocks = append(userBlocks, ai.TextBlock(blk.Text))
			}
		case "image":
			if img, ok := claudeImageBlock(blk); ok {
				userBlocks = append(userBlocks, img)
			}
		case "tool_result":
			if strings.TrimSpace(blk.ToolUseID) == "" {
				continue
			}
			out, extra := extractClaudeToolResultContent(blk.Content)
			results = append(results, parsedToolResult{
				callID:  blk.ToolUseID,
				output:  out,
				isError: blk.IsError,
				extra:   extra,
			})
		}
	}
	return userBlocks, results
}

func parseClaudeAssistantContent(raw json.RawMessage) []ai.ContentBlock {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	if trimmed[0] == '"' {
		var text string
		if json.Unmarshal(trimmed, &text) == nil && strings.TrimSpace(text) != "" {
			return []ai.ContentBlock{ai.TextBlock(text)}
		}
		return nil
	}
	var blocks []claudeBlock
	if json.Unmarshal(trimmed, &blocks) != nil {
		return nil
	}
	var out []ai.ContentBlock
	for _, blk := range blocks {
		switch blk.Type {
		case "thinking":
			if strings.TrimSpace(blk.Thinking) != "" {
				out = append(out, ai.ThinkingBlock(blk.Thinking, ""))
			}
		case "text":
			if strings.TrimSpace(blk.Text) != "" {
				out = append(out, ai.TextBlock(blk.Text))
			}
		case "tool_use":
			if strings.TrimSpace(blk.ID) == "" && strings.TrimSpace(blk.Name) == "" {
				continue
			}
			callID := strings.TrimSpace(blk.ID)
			if callID == "" {
				callID = "call_" + blk.Name
			}
			out = append(out, ai.ToolCallBlock(callID, blk.Name, normalizeToolArgs(blk.Input)))
		}
	}
	return out
}

func claudeImageBlock(blk claudeBlock) (ai.ContentBlock, bool) {
	if blk.Source == nil {
		return ai.ContentBlock{}, false
	}
	if blk.Source.Type == "base64" && blk.Source.Data != "" {
		mt := blk.Source.MediaType
		if mt == "" {
			mt = "image/png"
		}
		return ai.ImageBase64Block(mt, blk.Source.Data), true
	}
	if blk.Source.URL != "" {
		return ai.ContentBlock{Type: ai.BlockImage, ImageURL: blk.Source.URL}, true
	}
	return ai.ContentBlock{}, false
}

func extractClaudeToolResultContent(raw json.RawMessage) (string, []ai.ContentBlock) {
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
	var blocks []claudeBlock
	if json.Unmarshal(trimmed, &blocks) == nil {
		var texts []string
		var extra []ai.ContentBlock
		for _, blk := range blocks {
			switch blk.Type {
			case "text":
				if blk.Text != "" {
					texts = append(texts, blk.Text)
				}
			case "image":
				if img, ok := claudeImageBlock(blk); ok {
					extra = append(extra, img)
				}
			}
		}
		return strings.Join(texts, "\n"), extra
	}
	return string(trimmed), nil
}
