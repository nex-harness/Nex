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

type piEntry struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	ParentID  string          `json:"parentId"`
	Version   int             `json:"version"`
	Timestamp any             `json:"timestamp"`
	CWD       string          `json:"cwd"`
	Name      string          `json:"name"`
	Provider  string          `json:"provider"`
	ModelID   string          `json:"modelId"`
	Summary   string          `json:"summary"`
	Message   json.RawMessage `json:"message"`
}

type piMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCallID string          `json:"toolCallId"`
	ToolName   string          `json:"toolName"`
	IsError    bool            `json:"isError"`
	Model      string          `json:"model"`
	Timestamp  any             `json:"timestamp"`
	Command    string          `json:"command"`
	Output     string          `json:"output"`
	ExitCode   *int            `json:"exitCode"`
}

type piContentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
	Data      string          `json:"data"`
	MimeType  string          `json:"mimeType"`
}

// ParsePi converts a Pi coding agent JSONL transcript (resolving its active tree branch) into a Nex ConvertedSession.
func ParsePi(data []byte, fallbackTitle string) (*ConvertedSession, error) {
	var (
		allEntries    []piEntry
		sessionID     string
		workspacePath string
		headerTS      int64
	)

	reader := bufio.NewReaderSize(bytes.NewReader(data), 64*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var e piEntry
				if json.Unmarshal(trimmed, &e) == nil {
					if e.Type == "session" {
						if sessionID == "" {
							sessionID = strings.TrimSpace(e.ID)
						}
						if workspacePath == "" {
							workspacePath = strings.TrimSpace(e.CWD)
						}
						headerTS = parseTimestampMS(e.Timestamp)
					} else {
						allEntries = append(allEntries, e)
					}
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, fmt.Errorf("read pi transcript: %w", err)
		}
	}

	chain := resolvePiActiveBranch(allEntries)

	b := newEventBuilder()
	if headerTS > 0 {
		b.recordTS(headerTS)
	}
	var (
		sessionName   string
		model         string
		firstUserText string
	)

	for _, e := range chain {
		ts := parseTimestampMS(e.Timestamp)
		switch e.Type {
		case "session_info":
			if n := strings.TrimSpace(e.Name); n != "" {
				sessionName = n
			}
		case "model_change":
			if m := strings.TrimSpace(e.ModelID); m != "" {
				model = m
			}
		case "message":
			if len(e.Message) == 0 {
				continue
			}
			var msg piMessage
			if json.Unmarshal(e.Message, &msg) != nil {
				continue
			}
			if mts := parseTimestampMS(msg.Timestamp); mts > 0 {
				ts = mts
			}
			if strings.TrimSpace(msg.Model) != "" {
				model = strings.TrimSpace(msg.Model)
			}
			switch msg.Role {
			case "user":
				blocks := parsePiUserBlocks(msg.Content)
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
				blocks := parsePiAssistantBlocks(msg.Content)
				if len(blocks) > 0 {
					b.addAssistantMessage(blocks, ts)
				}
			case "toolResult":
				if strings.TrimSpace(msg.ToolCallID) == "" {
					continue
				}
				out, extra := extractPiToolResultContent(msg.Content)
				b.addToolResult(msg.ToolCallID, msg.ToolName, out, msg.IsError, extra, ts)
			case "bashExecution":
				cmd := strings.TrimSpace(msg.Command)
				if cmd == "" {
					continue
				}
				callID := fmt.Sprintf("pi_bash_%d", b.seq+1)
				args, _ := json.Marshal(map[string]string{"command": cmd})
				b.addAssistantMessage([]ai.ContentBlock{ai.ToolCallBlock(callID, "bash", args)}, ts)
				isErr := msg.ExitCode != nil && *msg.ExitCode != 0
				b.addToolResult(callID, "bash", msg.Output, isErr, nil, ts)
			}
		}
	}

	events := b.finish()
	if len(events) == 0 {
		return nil, fmt.Errorf("no conversation messages found in Pi transcript")
	}

	title := sessionName
	if title == "" {
		title = firstUserText
	}
	title = cleanTitle(title, fallbackTitle)
	if title == "Imported session" {
		title = formatSessionFallbackTitle(SourcePi, sessionID)
	}

	sess := store.SessionRecord{
		Title:         title,
		WorkspacePath: workspacePath,
		Status:        "idle",
		CreatedAt:     b.firstTS,
		LastActiveAt:  b.lastTS,
	}
	return &ConvertedSession{
		Source:  SourcePi,
		Session: sess,
		Events:  events,
		Model:   model,
	}, nil
}

// resolvePiActiveBranch walks parentId links from the latest tree node back to root
// so abandoned branches in Pi's DAG session format are not duplicated.
func resolvePiActiveBranch(entries []piEntry) []piEntry {
	if len(entries) == 0 {
		return nil
	}
	byID := make(map[string]int, len(entries))
	leafIdx := -1
	for i, e := range entries {
		if e.ID != "" {
			byID[e.ID] = i
			leafIdx = i
		}
	}
	if leafIdx < 0 {
		return entries
	}
	visited := make(map[string]bool, len(entries))
	var rev []piEntry
	cur := leafIdx
	for cur >= 0 {
		e := entries[cur]
		if e.ID != "" {
			if visited[e.ID] {
				break
			}
			visited[e.ID] = true
		}
		rev = append(rev, e)
		if e.ParentID == "" {
			break
		}
		parentIdx, ok := byID[e.ParentID]
		if !ok {
			break
		}
		cur = parentIdx
	}
	// Reverse to chronological order.
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

func parsePiUserBlocks(raw json.RawMessage) []ai.ContentBlock {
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
	var blocks []piContentBlock
	if json.Unmarshal(trimmed, &blocks) != nil {
		return nil
	}
	var out []ai.ContentBlock
	for _, blk := range blocks {
		switch blk.Type {
		case "text":
			if strings.TrimSpace(blk.Text) != "" {
				out = append(out, ai.TextBlock(blk.Text))
			}
		case "image":
			if blk.Data != "" {
				mt := blk.MimeType
				if mt == "" {
					mt = "image/png"
				}
				out = append(out, ai.ImageBase64Block(mt, blk.Data))
			}
		}
	}
	return out
}

func parsePiAssistantBlocks(raw json.RawMessage) []ai.ContentBlock {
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
	var blocks []piContentBlock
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
		case "toolCall", "tool_use":
			callID := strings.TrimSpace(blk.ID)
			if callID == "" {
				callID = "call_" + blk.Name
			}
			out = append(out, ai.ToolCallBlock(callID, blk.Name, normalizeToolArgs(blk.Arguments)))
		}
	}
	return out
}

func extractPiToolResultContent(raw json.RawMessage) (string, []ai.ContentBlock) {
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
	var blocks []piContentBlock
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
				if blk.Data != "" {
					mt := blk.MimeType
					if mt == "" {
						mt = "image/png"
					}
					extra = append(extra, ai.ImageBase64Block(mt, blk.Data))
				}
			}
		}
		return strings.Join(texts, "\n"), extra
	}
	return string(trimmed), nil
}
