package sessionimport

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/store"
)

const maxExternalSessionBytes = 64 << 20 // 64 MiB safety cap

// DetectSource inspects raw transcript bytes and identifies whether it is a Nex bundle,
// Claude Code JSONL, Codex JSONL, or Pi JSONL.
func DetectSource(data []byte) Source {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return ""
	}
	// Check single-JSON Nex session bundle or ZCode export JSON first.
	var nexProbe struct {
		Format   string          `json:"format"`
		Session  json.RawMessage `json:"session"`
		Events   json.RawMessage `json:"events"`
		Info     json.RawMessage `json:"info"`
		Messages json.RawMessage `json:"messages"`
	}
	if json.Unmarshal(trimmed, &nexProbe) == nil {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(nexProbe.Format)), "nex.") ||
			(len(bytes.TrimSpace(nexProbe.Session)) > 0 && len(bytes.TrimSpace(nexProbe.Events)) > 0) {
			return SourceNex
		}
		if len(bytes.TrimSpace(nexProbe.Info)) > 0 && len(bytes.TrimSpace(nexProbe.Messages)) > 0 {
			return SourceZCode
		}
	}

	// Scan first 30 non-empty JSONL lines for format markers.
	reader := bufio.NewReaderSize(bytes.NewReader(trimmed), 64*1024)
	linesChecked := 0
	for linesChecked < 30 {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			lt := bytes.TrimSpace(line)
			if len(lt) > 0 {
				linesChecked++
				var probe map[string]json.RawMessage
				if json.Unmarshal(lt, &probe) == nil {
					var typ string
					_ = json.Unmarshal(probe["type"], &typ)
					switch typ {
					case "session_meta", "response_item", "turn_context", "event_msg", "token_usage_record", "world_state":
						return SourceCodex
					case "session":
						if _, hasVer := probe["version"]; hasVer {
							return SourcePi
						}
					case "model_change", "thinking_level_change", "session_info", "context_edit":
						return SourcePi
					case "message":
						if _, hasParent := probe["parentId"]; hasParent {
							return SourcePi
						}
						if _, hasMsg := probe["message"]; hasMsg {
							return SourcePi
						}
					case "queue-operation", "last-prompt", "file-history-snapshot", "custom-title", "summary":
						return SourceClaude
					case "user", "assistant":
						if _, hasSID := probe["sessionId"]; hasSID {
							return SourceClaude
						}
						if _, hasPU := probe["parentUuid"]; hasPU {
							return SourceClaude
						}
						if _, hasMsg := probe["message"]; hasMsg {
							return SourceClaude
						}
					}
				}
			}
		}
		if err != nil {
			break
		}
	}
	return ""
}

// Parse converts raw bytes from the specified (or auto-detected) source into a Nex ConvertedSession.
func Parse(source Source, data []byte, fallbackTitle string) (*ConvertedSession, error) {
	src := Source(strings.ToLower(strings.TrimSpace(string(source))))
	if src == "" || src == SourceAuto {
		src = DetectSource(data)
	}
	switch src {
	case SourceNex:
		return parseNexBundle(data, fallbackTitle)
	case SourceClaude:
		return ParseClaude(data, fallbackTitle)
	case SourceCodex:
		return ParseCodex(data, fallbackTitle)
	case SourcePi:
		return ParsePi(data, fallbackTitle)
	case SourceZCode:
		return ParseZCodeJSON(data, fallbackTitle)
	default:
		return nil, fmt.Errorf("unrecognized conversation format (supported: nex, claude, codex, pi, zcode)")
	}
}

func parseNexBundle(data []byte, fallbackTitle string) (*ConvertedSession, error) {
	var bundle struct {
		Format  string               `json:"format"`
		Session store.SessionRecord  `json:"session"`
		Events  []store.SessionEvent `json:"events"`
	}
	if err := json.Unmarshal(data, &bundle); err != nil {
		return nil, fmt.Errorf("invalid Nex session bundle: %w", err)
	}
	if strings.TrimSpace(bundle.Session.Title) == "" {
		bundle.Session.Title = cleanTitle(fallbackTitle, "Imported session")
	}
	return &ConvertedSession{
		Source:  SourceNex,
		Session: bundle.Session,
		Events:  bundle.Events,
	}, nil
}

// AllowedSessionRoots returns the canonical directory roots permitted for reading external agent sessions.
func AllowedSessionRoots(homeDir string) map[Source][]string {
	home := strings.TrimSpace(homeDir)
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return nil
	}
	return map[Source][]string{
		SourceClaude: {filepath.Join(home, ".claude", "projects")},
		SourceCodex: {
			filepath.Join(home, ".codex", "sessions"),
			filepath.Join(home, ".codex", "archived_sessions"),
		},
		SourcePi:    {filepath.Join(home, ".pi", "agent", "sessions")},
		SourceZCode: {filepath.Join(home, ".zcode", "cli", "db")},
	}
}

// ValidateExternalFilePath ensures filePath lies strictly inside an allowed agent session directory.
func ValidateExternalFilePath(homeDir string, source Source, filePath string) (Source, string, error) {
	rawPath := strings.TrimSpace(filePath)
	fragment := ""
	if idx := strings.IndexByte(rawPath, '#'); idx >= 0 {
		fragment = strings.TrimSpace(rawPath[idx+1:])
		rawPath = strings.TrimSpace(rawPath[:idx])
	}
	cleanPath := filepath.Clean(rawPath)
	if cleanPath == "" || !filepath.IsAbs(cleanPath) {
		return "", "", errors.New("external session file_path must be an absolute path")
	}
	resolved, err := filepath.EvalSymlinks(cleanPath)
	if err != nil {
		return "", "", fmt.Errorf("external session file not accessible: %w", err)
	}
	st, err := os.Stat(resolved)
	if err != nil || st.IsDir() {
		return "", "", errors.New("external session file_path must point to a regular file")
	}
	rootsMap := AllowedSessionRoots(homeDir)
	checkSources := []Source{SourceClaude, SourceCodex, SourcePi, SourceZCode}
	if source != "" && source != SourceAuto {
		checkSources = []Source{source}
	}
	for _, src := range checkSources {
		for _, root := range rootsMap[src] {
			resolvedRoot, rErr := filepath.EvalSymlinks(root)
			if rErr != nil {
				resolvedRoot = filepath.Clean(root)
			}
			rel, relErr := filepath.Rel(resolvedRoot, resolved)
			if relErr == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				if src == SourceZCode {
					if fragment == "" {
						return "", "", errors.New("ZCode session locator requires #<session_id>")
					}
					return src, resolved + "#" + fragment, nil
				}
				return src, resolved, nil
			}
		}
	}
	return "", "", errors.New("file_path is outside allowed Claude, Codex, Pi, or ZCode session directories")
}

// ReadExternalSession validates, reads, and converts a single external session file on disk.
func ReadExternalSession(homeDir string, source Source, filePath string) (*ConvertedSession, error) {
	matchedSource, resolved, err := ValidateExternalFilePath(homeDir, source, filePath)
	if err != nil {
		return nil, err
	}
	if matchedSource == SourceZCode {
		dbPath, sessionID, ok := strings.Cut(resolved, "#")
		if !ok || strings.TrimSpace(sessionID) == "" {
			return nil, errors.New("invalid ZCode session locator")
		}
		return readZCodeSessionFromSQLite(dbPath, sessionID)
	}
	st, err := os.Stat(resolved)
	if err != nil {
		return nil, err
	}
	if st.Size() > maxExternalSessionBytes {
		return nil, fmt.Errorf("session file exceeds maximum supported size (%d MB)", maxExternalSessionBytes/(1<<20))
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return nil, err
	}

	home := strings.TrimSpace(homeDir)
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	fallbackTitle := ""
	if matchedSource == SourceCodex {
		idx := loadCodexSessionIndex(home)
		// Look up by filename/session id if available in index
		if metaID := peekCodexSessionID(data); metaID != "" && idx[metaID] != "" {
			fallbackTitle = idx[metaID]
		}
	}
	if matchedSource == SourceClaude {
		hist := loadClaudeHistoryTitles(home)
		stem := strings.TrimSuffix(filepath.Base(resolved), filepath.Ext(resolved))
		if hist[stem] != "" {
			fallbackTitle = hist[stem]
		}
	}
	if fallbackTitle == "" {
		fallbackTitle = strings.TrimSuffix(filepath.Base(resolved), filepath.Ext(resolved))
	}
	return Parse(matchedSource, data, fallbackTitle)
}

// Discover scans local Claude, Codex, and Pi session directories and returns lightweight metadata sorted newest-first.
func Discover(opts DiscoverOptions) []DiscoveredSession {
	home := strings.TrimSpace(opts.HomeDir)
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return []DiscoveredSession{}
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 200
	}
	srcFilter := Source(strings.ToLower(strings.TrimSpace(string(opts.Source))))
	wantAll := srcFilter == "" || srcFilter == SourceAuto || srcFilter == "all"

	var out []DiscoveredSession
	if wantAll || srcFilter == SourceClaude {
		out = append(out, discoverClaudeSessions(home)...)
	}
	if wantAll || srcFilter == SourceCodex {
		out = append(out, discoverCodexSessions(home)...)
	}
	if wantAll || srcFilter == SourcePi {
		out = append(out, discoverPiSessions(home)...)
	}
	if wantAll || srcFilter == SourceZCode {
		out = append(out, discoverZCodeSessions(home)...)
	}

	wsFilter := store.NormalizeWorkspaceKey(opts.WorkspacePath)
	if wsFilter != "" {
		filtered := out[:0]
		for _, item := range out {
			if store.NormalizeWorkspaceKey(item.WorkspacePath) == wsFilter {
				filtered = append(filtered, item)
			}
		}
		out = filtered
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		return out[i].FilePath < out[j].FilePath
	})

	if len(out) > limit {
		out = out[:limit]
	}
	if out == nil {
		return []DiscoveredSession{}
	}
	return out
}

func discoverClaudeSessions(home string) []DiscoveredSession {
	root := filepath.Join(home, ".claude", "projects")
	projDirs, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	histTitles := loadClaudeHistoryTitles(home)
	var out []DiscoveredSession
	for _, pd := range projDirs {
		if !pd.IsDir() || strings.HasPrefix(pd.Name(), ".") {
			continue
		}
		projPath := filepath.Join(root, pd.Name())
		entries, err := os.ReadDir(projPath)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".jsonl") {
				continue
			}
			fullPath := filepath.Join(projPath, e.Name())
			info, err := e.Info()
			if err != nil || info.Size() == 0 {
				continue
			}
			if item, ok := scanClaudeSummary(fullPath, info, histTitles); ok {
				out = append(out, item)
			}
		}
	}
	return out
}

func scanClaudeSummary(filePath string, info fs.FileInfo, histTitles map[string]string) (DiscoveredSession, bool) {
	f, err := os.Open(filePath)
	if err != nil {
		return DiscoveredSession{}, false
	}
	defer f.Close()

	stem := strings.TrimSuffix(filepath.Base(filePath), filepath.Ext(filePath))
	var (
		sessionID     = stem
		workspacePath string
		model         string
		customTitle   string
		summaryTitle  string
		firstUserText string
		msgCount      int
		firstTS       int64
		lastTS        int64
		seenAsstIDs   = map[string]bool{}
	)

	reader := bufio.NewReaderSize(f, 32*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var entry claudeLine
				if json.Unmarshal(trimmed, &entry) == nil {
					if entry.SessionID != "" {
						sessionID = entry.SessionID
					}
					if workspacePath == "" && strings.TrimSpace(entry.CWD) != "" {
						workspacePath = strings.TrimSpace(entry.CWD)
					}
					if ts := parseTimestampMS(entry.Timestamp); ts > 0 {
						if firstTS == 0 || ts < firstTS {
							firstTS = ts
						}
						if ts > lastTS {
							lastTS = ts
						}
					}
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
						if json.Unmarshal(entry.Message, &msg) == nil {
							userBlocks, _ := parseClaudeUserContent(msg.Content)
							if len(userBlocks) > 0 {
								msgCount++
								if firstUserText == "" {
									for _, blk := range userBlocks {
										if blk.Type == ai.BlockText && strings.TrimSpace(blk.Text) != "" {
											firstUserText = blk.Text
											break
										}
									}
								}
							}
						}
					case "assistant":
						if entry.IsSidechain || len(entry.Message) == 0 {
							break
						}
						var msg claudeMessage
						if json.Unmarshal(entry.Message, &msg) == nil {
							if strings.TrimSpace(msg.Model) != "" {
								model = strings.TrimSpace(msg.Model)
							}
							if msg.ID == "" || !seenAsstIDs[msg.ID] {
								if msg.ID != "" {
									seenAsstIDs[msg.ID] = true
								}
								msgCount++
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
			break
		}
	}

	if msgCount == 0 {
		return DiscoveredSession{}, false
	}

	title := customTitle
	if title == "" {
		title = summaryTitle
	}
	if title == "" {
		title = histTitles[sessionID]
	}
	if title == "" {
		title = firstUserText
	}
	title = cleanTitle(title, formatSessionFallbackTitle(SourceClaude, sessionID))
	modMS := info.ModTime().UnixMilli()
	if firstTS == 0 {
		firstTS = modMS
	}
	if lastTS == 0 {
		lastTS = modMS
	}

	return DiscoveredSession{
		ID:            sessionID,
		Source:        SourceClaude,
		FilePath:      filePath,
		Title:         title,
		WorkspacePath: workspacePath,
		Model:         model,
		MessageCount:  msgCount,
		CreatedAt:     firstTS,
		UpdatedAt:     lastTS,
		FileSize:      info.Size(),
	}, true
}

func loadClaudeHistoryTitles(home string) map[string]string {
	out := map[string]string{}
	f, err := os.Open(filepath.Join(home, ".claude", "history.jsonl"))
	if err != nil {
		return out
	}
	defer f.Close()
	reader := bufio.NewReaderSize(f, 32*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			var rec struct {
				SessionID string `json:"sessionId"`
				Display   string `json:"display"`
			}
			if json.Unmarshal(bytes.TrimSpace(line), &rec) == nil {
				sid := strings.TrimSpace(rec.SessionID)
				disp := strings.TrimSpace(rec.Display)
				if sid != "" && disp != "" && !strings.HasPrefix(disp, "/") {
					if _, exists := out[sid]; !exists {
						out[sid] = disp
					}
				}
			}
		}
		if err != nil {
			break
		}
	}
	return out
}

func discoverCodexSessions(home string) []DiscoveredSession {
	indexTitles := loadCodexSessionIndex(home)
	var out []DiscoveredSession
	scanRoot := func(dir string, archived bool) {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if !strings.HasSuffix(strings.ToLower(d.Name()), ".jsonl") {
				return nil
			}
			info, iErr := d.Info()
			if iErr != nil || info.Size() == 0 {
				return nil
			}
			if item, ok := scanCodexSummary(p, info, archived, indexTitles); ok {
				out = append(out, item)
			}
			return nil
		})
	}
	scanRoot(filepath.Join(home, ".codex", "sessions"), false)
	scanRoot(filepath.Join(home, ".codex", "archived_sessions"), true)
	return out
}

func scanCodexSummary(filePath string, info fs.FileInfo, archived bool, indexTitles map[string]string) (DiscoveredSession, bool) {
	f, err := os.Open(filePath)
	if err != nil {
		return DiscoveredSession{}, false
	}
	defer f.Close()

	var (
		sessionID     string
		workspacePath string
		model         string
		firstUserText string
		msgCount      int
		fallbackCount int
		fallbackFirst string
		firstTS       int64
		lastTS        int64
	)

	reader := bufio.NewReaderSize(f, 32*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var entry codexLine
				if json.Unmarshal(trimmed, &entry) == nil {
					if ts := parseTimestampMS(entry.Timestamp); ts > 0 {
						if firstTS == 0 || ts < firstTS {
							firstTS = ts
						}
						if ts > lastTS {
							lastTS = ts
						}
					}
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
							if ev.Type == "user_message" {
								txt := strings.TrimSpace(ev.Message)
								if txt == "" {
									txt = strings.TrimSpace(ev.Text)
								}
								if txt != "" && !isCodexInjectedUserText(txt) {
									fallbackCount++
									if fallbackFirst == "" {
										fallbackFirst = txt
									}
								}
							} else if ev.Type == "agent_message" {
								fallbackCount++
							}
						}
					case "response_item":
						var item codexResponseItem
						if json.Unmarshal(entry.Payload, &item) == nil && item.Type == "message" {
							switch strings.ToLower(strings.TrimSpace(item.Role)) {
							case "user":
								blocks := parseCodexUserParts(item.Content)
								if len(blocks) > 0 {
									msgCount++
									if firstUserText == "" {
										for _, blk := range blocks {
											if blk.Type == ai.BlockText && strings.TrimSpace(blk.Text) != "" {
												firstUserText = blk.Text
												break
											}
										}
									}
								}
							case "assistant":
								if len(parseCodexAssistantParts(item.Content)) > 0 {
									msgCount++
								}
							}
						}
					}
				}
			}
		}
		if err != nil {
			break
		}
	}

	if msgCount == 0 {
		msgCount = fallbackCount
		if firstUserText == "" {
			firstUserText = fallbackFirst
		}
	}
	if msgCount == 0 {
		return DiscoveredSession{}, false
	}

	if sessionID == "" {
		sessionID = strings.TrimSuffix(filepath.Base(filePath), filepath.Ext(filePath))
	}
	title := indexTitles[sessionID]
	if title == "" {
		title = firstUserText
	}
	title = cleanTitle(title, formatSessionFallbackTitle(SourceCodex, sessionID))
	modMS := info.ModTime().UnixMilli()
	if firstTS == 0 {
		firstTS = modMS
	}
	if lastTS == 0 {
		lastTS = modMS
	}

	return DiscoveredSession{
		ID:            sessionID,
		Source:        SourceCodex,
		FilePath:      filePath,
		Title:         title,
		WorkspacePath: workspacePath,
		Model:         model,
		MessageCount:  msgCount,
		CreatedAt:     firstTS,
		UpdatedAt:     lastTS,
		FileSize:      info.Size(),
		Archived:      archived,
	}, true
}

func loadCodexSessionIndex(home string) map[string]string {
	out := map[string]string{}
	f, err := os.Open(filepath.Join(home, ".codex", "session_index.jsonl"))
	if err != nil {
		return out
	}
	defer f.Close()
	reader := bufio.NewReaderSize(f, 32*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			var rec struct {
				ID         string `json:"id"`
				ThreadName string `json:"thread_name"`
			}
			if json.Unmarshal(bytes.TrimSpace(line), &rec) == nil {
				if strings.TrimSpace(rec.ID) != "" && strings.TrimSpace(rec.ThreadName) != "" {
					out[strings.TrimSpace(rec.ID)] = strings.TrimSpace(rec.ThreadName)
				}
			}
		}
		if err != nil {
			break
		}
	}
	return out
}

func peekCodexSessionID(data []byte) string {
	reader := bufio.NewReaderSize(bytes.NewReader(data), 16*1024)
	for i := 0; i < 10; i++ {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			var entry codexLine
			if json.Unmarshal(bytes.TrimSpace(line), &entry) == nil && entry.Type == "session_meta" {
				var meta codexSessionMeta
				if json.Unmarshal(entry.Payload, &meta) == nil {
					if strings.TrimSpace(meta.ID) != "" {
						return strings.TrimSpace(meta.ID)
					}
					if strings.TrimSpace(meta.SessionID) != "" {
						return strings.TrimSpace(meta.SessionID)
					}
				}
			}
		}
		if err != nil {
			break
		}
	}
	return ""
}

func discoverPiSessions(home string) []DiscoveredSession {
	root := filepath.Join(home, ".pi", "agent", "sessions")
	var out []DiscoveredSession
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".jsonl") {
			return nil
		}
		info, iErr := d.Info()
		if iErr != nil || info.Size() == 0 {
			return nil
		}
		if item, ok := scanPiSummary(p, info); ok {
			out = append(out, item)
		}
		return nil
	})
	return out
}

func scanPiSummary(filePath string, info fs.FileInfo) (DiscoveredSession, bool) {
	f, err := os.Open(filePath)
	if err != nil {
		return DiscoveredSession{}, false
	}
	defer f.Close()

	var (
		sessionID     string
		workspacePath string
		sessionName   string
		model         string
		firstUserText string
		msgCount      int
		firstTS       int64
		lastTS        int64
	)

	reader := bufio.NewReaderSize(f, 32*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var e piEntry
				if json.Unmarshal(trimmed, &e) == nil {
					if ts := parseTimestampMS(e.Timestamp); ts > 0 {
						if firstTS == 0 || ts < firstTS {
							firstTS = ts
						}
						if ts > lastTS {
							lastTS = ts
						}
					}
					switch e.Type {
					case "session":
						if sessionID == "" {
							sessionID = strings.TrimSpace(e.ID)
						}
						if workspacePath == "" {
							workspacePath = strings.TrimSpace(e.CWD)
						}
					case "session_info":
						if n := strings.TrimSpace(e.Name); n != "" {
							sessionName = n
						}
					case "model_change":
						if m := strings.TrimSpace(e.ModelID); m != "" {
							model = m
						}
					case "message":
						var msg piMessage
						if json.Unmarshal(e.Message, &msg) == nil {
							if strings.TrimSpace(msg.Model) != "" {
								model = strings.TrimSpace(msg.Model)
							}
							if msg.Role == "user" {
								blocks := parsePiUserBlocks(msg.Content)
								if len(blocks) > 0 {
									msgCount++
									if firstUserText == "" {
										for _, blk := range blocks {
											if blk.Type == ai.BlockText && strings.TrimSpace(blk.Text) != "" {
												firstUserText = blk.Text
												break
											}
										}
									}
								}
							} else if msg.Role == "assistant" {
								if len(parsePiAssistantBlocks(msg.Content)) > 0 {
									msgCount++
								}
							}
						}
					}
				}
			}
		}
		if err != nil {
			break
		}
	}

	if msgCount == 0 {
		return DiscoveredSession{}, false
	}
	if sessionID == "" {
		sessionID = strings.TrimSuffix(filepath.Base(filePath), filepath.Ext(filePath))
	}
	title := sessionName
	if title == "" {
		title = firstUserText
	}
	title = cleanTitle(title, formatSessionFallbackTitle(SourcePi, sessionID))
	modMS := info.ModTime().UnixMilli()
	if firstTS == 0 {
		firstTS = modMS
	}
	if lastTS == 0 {
		lastTS = modMS
	}

	return DiscoveredSession{
		ID:            sessionID,
		Source:        SourcePi,
		FilePath:      filePath,
		Title:         title,
		WorkspacePath: workspacePath,
		Model:         model,
		MessageCount:  msgCount,
		CreatedAt:     firstTS,
		UpdatedAt:     lastTS,
		FileSize:      info.Size(),
	}, true
}
