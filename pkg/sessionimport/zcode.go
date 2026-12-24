package sessionimport

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/store"
	_ "modernc.org/sqlite"
)

type zcodeMessageData struct {
	Role           string `json:"role"`
	Synthetic      bool   `json:"synthetic"`
	Visibility     string `json:"visibility"`
	ModelID        string `json:"modelId"`
	Model          *struct {
		ProviderID string `json:"providerID"`
		ModelID    string `json:"modelID"`
	} `json:"model"`
	ModelSelection *struct {
		ProviderID string `json:"providerId"`
		ModelID    string `json:"modelId"`
	} `json:"modelSelection"`
	Semantics *struct {
		Origin               string `json:"origin"`
		Kind                 string `json:"kind"`
		UIVisibility         string `json:"uiVisibility"`
		TranscriptVisibility string `json:"transcriptVisibility"`
	} `json:"semantics"`
	Time *struct {
		Created   any `json:"created"`
		Completed any `json:"completed"`
	} `json:"time"`
}

type zcodePartData struct {
	Type      string `json:"type"`
	Text      string `json:"text"`
	Synthetic bool   `json:"synthetic"`
	Ignored   bool   `json:"ignored"`
	CallID    string `json:"callID"`
	Tool      string `json:"tool"`
	Mime      string `json:"mime"`
	URL       string `json:"url"`
	Data      string `json:"data"`
	State     *struct {
		Status      string          `json:"status"`
		Input       json.RawMessage `json:"input"`
		Output      string          `json:"output"`
		Error       string          `json:"error"`
		Attachments []struct {
			Type string `json:"type"`
			Mime string `json:"mime"`
			URL  string `json:"url"`
			Data string `json:"data"`
		} `json:"attachments"`
		Time *struct {
			Start any `json:"start"`
			End   any `json:"end"`
		} `json:"time"`
	} `json:"state"`
	Time *struct {
		Start any `json:"start"`
		End   any `json:"end"`
	} `json:"time"`
}

type zcodeExportJSON struct {
	Info struct {
		ID               string `json:"id"`
		Title            string `json:"title"`
		Directory        string `json:"directory"`
		Path             string `json:"path"`
		OwnerProjectPath string `json:"owner_project_path"`
		Time             *struct {
			Created any `json:"created"`
			Updated any `json:"updated"`
		} `json:"time"`
	} `json:"info"`
	Messages []struct {
		Info  zcodeMessageData `json:"info"`
		Parts []zcodePartData  `json:"parts"`
	} `json:"messages"`
}

func isZCodeSyntheticOrHiddenMessage(md zcodeMessageData) bool {
	if md.Synthetic {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(md.Visibility), "model-only") {
		return true
	}
	if md.Semantics != nil {
		if strings.EqualFold(md.Semantics.UIVisibility, "hidden") ||
			strings.EqualFold(md.Semantics.TranscriptVisibility, "hidden") {
			return true
		}
		if strings.EqualFold(md.Role, "user") && strings.EqualFold(md.Semantics.Origin, "agent_runtime") {
			return true
		}
	}
	return false
}

func zcodeMessageModel(md zcodeMessageData) string {
	if m := strings.TrimSpace(md.ModelID); m != "" {
		return m
	}
	if md.Model != nil && strings.TrimSpace(md.Model.ModelID) != "" {
		return strings.TrimSpace(md.Model.ModelID)
	}
	if md.ModelSelection != nil && strings.TrimSpace(md.ModelSelection.ModelID) != "" {
		return strings.TrimSpace(md.ModelSelection.ModelID)
	}
	return ""
}

func zcodeImageBlock(mimeType, urlStr, b64 string) (ai.ContentBlock, bool) {
	mt := strings.TrimSpace(mimeType)
	if mt != "" && !strings.HasPrefix(strings.ToLower(mt), "image/") {
		return ai.ContentBlock{}, false
	}
	if strings.TrimSpace(b64) != "" {
		if mt == "" {
			mt = "image/png"
		}
		return ai.ImageBase64Block(mt, strings.TrimSpace(b64)), true
	}
	if strings.TrimSpace(urlStr) != "" {
		return parseDataOrURLImage(urlStr)
	}
	return ai.ContentBlock{}, false
}

func appendZCodeMessage(b *eventBuilder, md zcodeMessageData, parts []zcodePartData, fallbackTS int64, firstUserText *string, model *string) {
	if isZCodeSyntheticOrHiddenMessage(md) {
		return
	}
	if m := zcodeMessageModel(md); m != "" {
		*model = m
	}
	ts := fallbackTS
	if md.Time != nil {
		if t := parseTimestampMS(md.Time.Created); t > 0 {
			ts = t
		}
	}

	switch strings.ToLower(strings.TrimSpace(md.Role)) {
	case "user":
		var blocks []ai.ContentBlock
		for _, p := range parts {
			if p.Synthetic || p.Ignored {
				continue
			}
			switch p.Type {
			case "text":
				if strings.TrimSpace(p.Text) != "" {
					blocks = append(blocks, ai.TextBlock(p.Text))
					if *firstUserText == "" {
						*firstUserText = p.Text
					}
				}
			case "file", "image":
				if img, ok := zcodeImageBlock(p.Mime, p.URL, p.Data); ok {
					blocks = append(blocks, img)
				}
			}
		}
		if len(blocks) > 0 {
			b.addUserMessage(blocks, ts)
		}

	case "assistant":
		var blocks []ai.ContentBlock
		type pendingResult struct {
			callID  string
			tool    string
			output  string
			isError bool
			extra   []ai.ContentBlock
			ts      int64
		}
		var results []pendingResult

		for idx, p := range parts {
			if p.Synthetic || p.Ignored {
				continue
			}
			switch p.Type {
			case "reasoning":
				if strings.TrimSpace(p.Text) != "" {
					blocks = append(blocks, ai.ThinkingBlock(p.Text, ""))
				}
			case "text":
				if strings.TrimSpace(p.Text) != "" {
					blocks = append(blocks, ai.TextBlock(p.Text))
				}
			case "tool":
				callID := strings.TrimSpace(p.CallID)
				toolName := strings.TrimSpace(p.Tool)
				if toolName == "" {
					toolName = "tool"
				}
				if callID == "" {
					callID = fmt.Sprintf("zcode_call_%d_%d", b.seq+1, idx)
				}
				var args json.RawMessage
				if p.State != nil {
					args = normalizeToolArgs(p.State.Input)
				} else {
					args = json.RawMessage(`{}`)
				}
				blocks = append(blocks, ai.ToolCallBlock(callID, toolName, args))

				if p.State != nil {
					status := strings.ToLower(strings.TrimSpace(p.State.Status))
					isErr := status == "error" || status == "failed" || strings.TrimSpace(p.State.Error) != ""
					out := p.State.Output
					if isErr && strings.TrimSpace(p.State.Error) != "" {
						if out != "" {
							out = out + "\n" + p.State.Error
						} else {
							out = p.State.Error
						}
					}
					var extra []ai.ContentBlock
					for _, att := range p.State.Attachments {
						if img, ok := zcodeImageBlock(att.Mime, att.URL, att.Data); ok {
							extra = append(extra, img)
						}
					}
					if status == "completed" || status == "error" || status == "failed" || out != "" || len(extra) > 0 {
						rts := ts
						if p.State.Time != nil {
							if endTS := parseTimestampMS(p.State.Time.End); endTS > 0 {
								rts = endTS
							}
						}
						results = append(results, pendingResult{
							callID:  callID,
							tool:    toolName,
							output:  out,
							isError: isErr,
							extra:   extra,
							ts:      rts,
						})
					}
				}
			}
		}

		if len(blocks) > 0 {
			b.addAssistantMessage(blocks, ts)
		}
		for _, res := range results {
			b.addToolResult(res.callID, res.tool, res.output, res.isError, res.extra, res.ts)
		}
	}
}

// ParseZCodeJSON converts an exported ZCode JSON session file (`{ info, messages: [{ info, parts }] }`)
// into a Nex ConvertedSession.
func ParseZCodeJSON(data []byte, fallbackTitle string) (*ConvertedSession, error) {
	var exp zcodeExportJSON
	if err := json.Unmarshal(data, &exp); err != nil {
		return nil, fmt.Errorf("invalid ZCode JSON export: %w", err)
	}
	if len(exp.Messages) == 0 {
		return nil, errors.New("no messages found in ZCode JSON export")
	}

	b := newEventBuilder()
	var (
		firstUserText string
		model         string
	)
	if exp.Info.Time != nil {
		if cts := parseTimestampMS(exp.Info.Time.Created); cts > 0 {
			b.recordTS(cts)
		}
	}

	for _, m := range exp.Messages {
		appendZCodeMessage(b, m.Info, m.Parts, 0, &firstUserText, &model)
	}

	events := b.finish()
	if len(events) == 0 {
		return nil, errors.New("no conversation messages found in ZCode JSON export")
	}

	ws := strings.TrimSpace(exp.Info.OwnerProjectPath)
	if ws == "" {
		ws = strings.TrimSpace(exp.Info.Directory)
	}
	if ws == "" {
		ws = strings.TrimSpace(exp.Info.Path)
	}
	title := strings.TrimSpace(exp.Info.Title)
	if title == "" {
		title = firstUserText
	}
	title = cleanTitle(title, fallbackTitle)
	if title == "Imported session" {
		title = formatSessionFallbackTitle(SourceZCode, exp.Info.ID)
	}

	sess := store.SessionRecord{
		Title:         title,
		WorkspacePath: ws,
		Status:        "idle",
		CreatedAt:     b.firstTS,
		LastActiveAt:  b.lastTS,
	}
	return &ConvertedSession{
		Source:  SourceZCode,
		Session: sess,
		Events:  events,
		Model:   model,
	}, nil
}

func openZCodeSQLiteReadOnly(dbPath string) (*sql.DB, error) {
	dsn := fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(3000)&_pragma=query_only(ON)", filepath.ToSlash(dbPath))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func zcodeDBPath(home string) string {
	return filepath.Join(home, ".zcode", "cli", "db", "db.sqlite")
}

// discoverZCodeSessions reads root sessions from ~/.zcode/cli/db/db.sqlite.
func discoverZCodeSessions(home string) []DiscoveredSession {
	dbPath := zcodeDBPath(home)
	info, err := os.Stat(dbPath)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return nil
	}
	db, err := openZCodeSQLiteReadOnly(dbPath)
	if err != nil {
		return nil
	}
	defer db.Close()

	// Verify expected tables exist.
	var tbl string
	if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='session'`).Scan(&tbl); err != nil {
		return nil
	}

	// Query root sessions (skip deleted sessions and subagent child sessions).
	rows, err := db.Query(`
		SELECT
			s.id,
			COALESCE(s.title, ''),
			COALESCE(NULLIF(s.owner_project_path, ''), NULLIF(s.directory, ''), COALESCE(s.path, '')),
			COALESCE(s.time_created, 0),
			COALESCE(s.time_updated, 0),
			CASE WHEN s.time_archived IS NOT NULL THEN 1 ELSE 0 END
		FROM session s
		WHERE s.time_deleted IS NULL
		  AND (s.parent_id IS NULL OR s.parent_id = '')
		ORDER BY COALESCE(s.time_updated, s.time_created, 0) DESC
	`)
	if err != nil {
		return nil
	}
	defer rows.Close()

	type zcodeRow struct {
		id        string
		title     string
		workspace string
		createdAt int64
		updatedAt int64
		archived  bool
	}
	var sessions []zcodeRow
	for rows.Next() {
		var r zcodeRow
		var arch int
		if err := rows.Scan(&r.id, &r.title, &r.workspace, &r.createdAt, &r.updatedAt, &arch); err != nil {
			continue
		}
		r.archived = arch != 0
		sessions = append(sessions, r)
	}

	var out []DiscoveredSession
	for _, s := range sessions {
		msgCount, model, firstUser := summarizeZCodeSession(db, s.id)
		if msgCount == 0 {
			continue
		}
		title := strings.TrimSpace(s.title)
		if title == "" {
			title = firstUser
		}
		title = cleanTitle(title, formatSessionFallbackTitle(SourceZCode, s.id))
		created := normalizeEpochMS(s.createdAt)
		updated := normalizeEpochMS(s.updatedAt)
		if created == 0 {
			created = info.ModTime().UnixMilli()
		}
		if updated == 0 {
			updated = created
		}
		out = append(out, DiscoveredSession{
			ID:            s.id,
			Source:        SourceZCode,
			FilePath:      dbPath + "#" + s.id,
			Title:         title,
			WorkspacePath: s.workspace,
			Model:         model,
			MessageCount:  msgCount,
			CreatedAt:     created,
			UpdatedAt:     updated,
			FileSize:      info.Size(),
			Archived:      s.archived,
		})
	}
	return out
}

func normalizeEpochMS(v int64) int64 {
	if v <= 0 {
		return 0
	}
	if v < 1e11 {
		return v * 1000
	}
	return v
}

func summarizeZCodeSession(db *sql.DB, sessionID string) (msgCount int, model string, firstUser string) {
	rows, err := db.Query(`
		SELECT id, data
		FROM message
		WHERE session_id = ?
		ORDER BY COALESCE(sequence, 0) ASC, time_created ASC, id ASC
	`, sessionID)
	if err != nil {
		return 0, "", ""
	}
	defer rows.Close()

	var firstUserMsgID string
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			continue
		}
		var md zcodeMessageData
		if json.Unmarshal([]byte(raw), &md) != nil {
			continue
		}
		if isZCodeSyntheticOrHiddenMessage(md) {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(md.Role))
		if role == "user" || role == "assistant" {
			msgCount++
		}
		if m := zcodeMessageModel(md); m != "" {
			model = m
		}
		if role == "user" && firstUserMsgID == "" {
			firstUserMsgID = id
		}
	}

	if firstUserMsgID != "" {
		partRows, pErr := db.Query(`
			SELECT data
			FROM part
			WHERE message_id = ?
			ORDER BY COALESCE(sequence, 0) ASC, time_created ASC, id ASC
		`, firstUserMsgID)
		if pErr == nil {
			defer partRows.Close()
			for partRows.Next() {
				var raw string
				if partRows.Scan(&raw) != nil {
					continue
				}
				var p zcodePartData
				if json.Unmarshal([]byte(raw), &p) == nil && !p.Synthetic && !p.Ignored && p.Type == "text" && strings.TrimSpace(p.Text) != "" {
					firstUser = p.Text
					break
				}
			}
		}
	}
	return msgCount, model, firstUser
}

// readZCodeSessionFromSQLite reads a single ZCode session from db.sqlite and converts it into a Nex ConvertedSession.
func readZCodeSessionFromSQLite(dbPath, sessionID string) (*ConvertedSession, error) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, errors.New("missing ZCode session ID")
	}
	db, err := openZCodeSQLiteReadOnly(dbPath)
	if err != nil {
		return nil, fmt.Errorf("open ZCode database: %w", err)
	}
	defer db.Close()

	var (
		title     string
		workspace string
		createdAt int64
		updatedAt int64
	)
	err = db.QueryRow(`
		SELECT
			COALESCE(title, ''),
			COALESCE(NULLIF(owner_project_path, ''), NULLIF(directory, ''), COALESCE(path, '')),
			COALESCE(time_created, 0),
			COALESCE(time_updated, 0)
		FROM session
		WHERE id = ?
	`, sessionID).Scan(&title, &workspace, &createdAt, &updatedAt)
	if err != nil {
		return nil, fmt.Errorf("ZCode session %q not found: %w", sessionID, err)
	}

	// Load all parts for this session grouped by message_id in sequence order.
	partsByMsg := map[string][]zcodePartData{}
	partRows, err := db.Query(`
		SELECT message_id, data
		FROM part
		WHERE session_id = ?
		ORDER BY COALESCE(sequence, 0) ASC, time_created ASC, id ASC
	`, sessionID)
	if err == nil {
		defer partRows.Close()
		for partRows.Next() {
			var msgID, raw string
			if partRows.Scan(&msgID, &raw) != nil {
				continue
			}
			var p zcodePartData
			if json.Unmarshal([]byte(raw), &p) == nil {
				partsByMsg[msgID] = append(partsByMsg[msgID], p)
			}
		}
	}

	msgRows, err := db.Query(`
		SELECT id, COALESCE(time_created, 0), data
		FROM message
		WHERE session_id = ?
		ORDER BY COALESCE(sequence, 0) ASC, time_created ASC, id ASC
	`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("query ZCode messages: %w", err)
	}
	defer msgRows.Close()

	b := newEventBuilder()
	if c := normalizeEpochMS(createdAt); c > 0 {
		b.recordTS(c)
	}
	var (
		firstUserText string
		model         string
	)
	for msgRows.Next() {
		var msgID, raw string
		var msgCreated int64
		if msgRows.Scan(&msgID, &msgCreated, &raw) != nil {
			continue
		}
		var md zcodeMessageData
		if json.Unmarshal([]byte(raw), &md) != nil {
			continue
		}
		appendZCodeMessage(b, md, partsByMsg[msgID], normalizeEpochMS(msgCreated), &firstUserText, &model)
	}

	events := b.finish()
	if len(events) == 0 {
		return nil, errors.New("no conversation messages found in ZCode session")
	}

	finalTitle := strings.TrimSpace(title)
	if finalTitle == "" {
		finalTitle = firstUserText
	}
	finalTitle = cleanTitle(finalTitle, formatSessionFallbackTitle(SourceZCode, sessionID))

	firstTS := b.firstTS
	if c := normalizeEpochMS(createdAt); c > 0 && (firstTS == 0 || c < firstTS) {
		firstTS = c
	}
	lastTS := b.lastTS
	if u := normalizeEpochMS(updatedAt); u > lastTS {
		lastTS = u
	}

	sess := store.SessionRecord{
		Title:         finalTitle,
		WorkspacePath: strings.TrimSpace(workspace),
		Status:        "idle",
		CreatedAt:     firstTS,
		LastActiveAt:  lastTS,
	}
	return &ConvertedSession{
		Source:  SourceZCode,
		Session: sess,
		Events:  events,
		Model:   model,
	}, nil
}
