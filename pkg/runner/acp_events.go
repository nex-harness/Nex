package runner

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/store"
)

const (
	maxACPToolOutputBytes     = 24 * 1024
	maxACPReadOutputBytes     = 4 * 1024
	maxACPToolDiffBytes       = 32 * 1024
	maxACPToolArgFieldBytes   = 16 * 1024
	acpLargeEditArgThreshold  = 4 * 1024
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

	tools        map[string]*acpToolState
	order        []string
	planSeq      int
	lastPlanJSON string

	redactor      *tools.SecretRedactor
	textFilter    *tools.StreamFilter
	thoughtFilter *tools.StreamFilter

	firstDeltaAt     time.Time
	hasUsageUpdate   bool
	usageUsed        int
	usageSize        int
	hasCost          bool
	costAmount       float64
	costCurrency     string
	updateTokenUsage *acpTokenUsage
}

type acpCost struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency,omitempty"`
}

// acpTokenUsage accepts standard ACP v1 camelCase fields as well as common
// snake_case aliases and provider `_meta.usage` extensions (such as Grok's
// `cacheCreationTokens` and `costUsdTicks`).
type acpTokenUsage struct {
	TotalTokens         int   `json:"totalTokens,omitempty"`
	InputTokens         int   `json:"inputTokens,omitempty"`
	OutputTokens        int   `json:"outputTokens,omitempty"`
	ThoughtTokens       int   `json:"thoughtTokens,omitempty"`
	ReasoningTokens     int   `json:"reasoningTokens,omitempty"`
	CachedReadTokens    int   `json:"cachedReadTokens,omitempty"`
	CachedWriteTokens   int   `json:"cachedWriteTokens,omitempty"`
	CacheCreationTokens int   `json:"cacheCreationTokens,omitempty"`
	CostUsdTicks        int64 `json:"costUsdTicks,omitempty"`
	TotalTokensSnake    int   `json:"total_tokens,omitempty"`
	InputTokensSnake    int   `json:"input_tokens,omitempty"`
	OutputTokensSnake   int   `json:"output_tokens,omitempty"`
	ThoughtTokensSnake  int   `json:"thought_tokens,omitempty"`
	ReasonTokensSnake   int   `json:"reasoning_tokens,omitempty"`
	CacheReadSnake      int   `json:"cache_read_tokens,omitempty"`
	CachedReadSnake     int   `json:"cached_read_tokens,omitempty"`
	CacheWriteSnake     int   `json:"cache_write_tokens,omitempty"`
	CachedWriteSnake    int   `json:"cached_write_tokens,omitempty"`
	CacheCreateSnake    int   `json:"cache_creation_input_tokens,omitempty"`
	CostInUsdTicksSnake int64 `json:"cost_in_usd_ticks,omitempty"`
}

func (u *acpTokenUsage) hasAny() bool {
	if u == nil {
		return false
	}
	return firstPositiveInt(
		u.TotalTokens, u.TotalTokensSnake,
		u.InputTokens, u.InputTokensSnake,
		u.OutputTokens, u.OutputTokensSnake,
		u.ThoughtTokens, u.ReasoningTokens, u.ThoughtTokensSnake, u.ReasonTokensSnake,
		u.CachedReadTokens, u.CachedReadSnake, u.CacheReadSnake,
		u.CachedWriteTokens, u.CacheCreationTokens, u.CachedWriteSnake, u.CacheWriteSnake, u.CacheCreateSnake,
	) > 0 || u.CostUsdTicks > 0 || u.CostInUsdTicksSnake > 0
}

func (u *acpTokenUsage) ticksCostUSD() (float64, bool) {
	if u == nil {
		return 0, false
	}
	ticks := u.CostUsdTicks
	if ticks <= 0 {
		ticks = u.CostInUsdTicksSnake
	}
	if ticks <= 0 {
		return 0, false
	}
	// xAI / Grok ticks: 1 USD = 10,000,000,000 (1e10) ticks.
	return float64(ticks) / 1e10, true
}

// acpPromptMeta captures provider-specific usage extensions returned under
// `session/prompt`'s `_meta` object (e.g. Grok Build `_meta.usage`).
type acpPromptMeta struct {
	Usage *acpTokenUsage `json:"usage,omitempty"`
	Cost  *acpCost       `json:"cost,omitempty"`
	acpTokenUsage
}

func (m *acpPromptMeta) resolveUsage() *acpTokenUsage {
	if m == nil {
		return nil
	}
	if m.Usage != nil && m.Usage.hasAny() {
		return m.Usage
	}
	if m.acpTokenUsage.hasAny() {
		cp := m.acpTokenUsage
		return &cp
	}
	return nil
}

type acpUsageSnapshot struct {
	hasUsageUpdate   bool
	used             int
	size             int
	hasCost          bool
	costAmount       float64
	costCurrency     string
	updateTokenUsage *acpTokenUsage
	firstDeltaAt     time.Time
}

// acpToolLocation mirrors ACP v1 tool call location items.
type acpToolLocation struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
}

// acpPlanEntry mirrors ACP v1 `sessionUpdate: "plan"` entries.
type acpPlanEntry struct {
	Content  string `json:"content"`
	Priority string `json:"priority,omitempty"`
	Status   string `json:"status,omitempty"`
}

// acpToolState tracks a single ACP tool call so terminal updates are emitted exactly once.
type acpToolState struct {
	id        string
	name      string
	rawName   string
	title     string
	kind      string
	locations []acpToolLocation
	rawInput  json.RawMessage
	diffPath  string
	args      json.RawMessage
	result    tools.Result
	started   bool
	done      bool
}

// acpUpdateParams mirrors the subset of `session/update` params consumed by the translator.
type acpUpdateParams struct {
	SessionID string `json:"sessionId"`
	MessageID string `json:"messageId"`
	Update    struct {
		SessionUpdate string            `json:"sessionUpdate"`
		Type          string            `json:"type"`
		MessageID     string            `json:"messageId"`
		Content       json.RawMessage   `json:"content"`
		ToolCallID    string            `json:"toolCallId"`
		Title         string            `json:"title"`
		Name          string            `json:"name"`
		Kind          string            `json:"kind"`
		Status        string            `json:"status"`
		Locations     []acpToolLocation `json:"locations"`
		Entries       []acpPlanEntry    `json:"entries"`
		RawInput      json.RawMessage   `json:"rawInput"`
		RawOutput     json.RawMessage   `json:"rawOutput"`
		Used          int               `json:"used"`
		Size          int               `json:"size"`
		Cost          *acpCost          `json:"cost,omitempty"`
		Usage         *acpTokenUsage    `json:"usage,omitempty"`
		Meta          *struct {
			Antigravity *struct {
				TurnUsage *acpTokenUsage `json:"turnUsage,omitempty"`
			} `json:"antigravity,omitempty"`
			Usage *acpTokenUsage `json:"usage,omitempty"`
		} `json:"_meta,omitempty"`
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
	return newACPEventsWithRedactor(emit, nil)
}

// newACPEventsWithRedactor creates a translator that scrubs injected secrets from
// emitted chunks, final messages, tool arguments, tool outputs, and diffs.
func newACPEventsWithRedactor(emit func(agent.Event), redactor *tools.SecretRedactor) *acpEvents {
	a := &acpEvents{
		emit:     emit,
		tools:    make(map[string]*acpToolState),
		redactor: redactor,
	}
	if redactor != nil {
		a.textFilter = tools.NewStreamFilter(redactor)
		a.thoughtFilter = tools.NewStreamFilter(redactor)
	}
	return a
}

func (a *acpEvents) redactText(s string) string {
	if a == nil || a.redactor == nil || s == "" {
		return s
	}
	return a.redactor.Redact(s)
}

func (a *acpEvents) redactJSON(raw json.RawMessage) json.RawMessage {
	if a == nil || a.redactor == nil || len(raw) == 0 {
		return raw
	}
	return json.RawMessage(a.redactor.Redact(string(raw)))
}

func (a *acpEvents) redactToolResult(res tools.Result) tools.Result {
	if a == nil || a.redactor == nil {
		return res
	}
	res.Output = a.redactor.Redact(res.Output)
	res.Diff = a.redactor.Redact(res.Diff)
	return res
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
	kind := u.SessionUpdate
	if kind == "" {
		kind = u.Type
	}
	switch kind {
	case "agent_message_chunk":
		a.handleChunk(acpMessageID(p.MessageID, u.MessageID), "text", u.Content)
	case "agent_thought_chunk":
		a.handleChunk(acpMessageID(p.MessageID, u.MessageID), "thinking", u.Content)
	case "tool_call", "tool_call_update":
		a.handleTool(&p)
	case "plan":
		a.handlePlan(u.Entries)
	case "usage_update":
		usageObj := u.Usage
		if usageObj == nil && u.Meta != nil {
			if u.Meta.Antigravity != nil && u.Meta.Antigravity.TurnUsage != nil {
				usageObj = u.Meta.Antigravity.TurnUsage
			} else if u.Meta.Usage != nil {
				usageObj = u.Meta.Usage
			}
		}
		a.handleUsageUpdate(u.Used, u.Size, u.Cost, usageObj)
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
		res := a.redactToolResult(st.result)
		if aborted {
			res.IsError = true
		}
		a.emitEvent(agent.Event{
			Type:       agent.EventToolExecutionEnd,
			ToolCallID: st.id,
			ToolName:   st.name,
			ToolArgs:   a.redactJSON(st.args),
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
		if a.firstDeltaAt.IsZero() {
			a.firstDeltaAt = time.Now()
		}
		a.appendBlock(kind, text)
		emitDelta := text
		if a.redactor != nil {
			if kind == "thinking" {
				emitDelta = a.thoughtFilter.Push(text)
			} else {
				emitDelta = a.textFilter.Push(text)
			}
		}
		if emitDelta != "" {
			a.emitEvent(agent.Event{
				Type:      agent.EventMessageUpdate,
				DeltaKind: kind,
				Delta:     emitDelta,
			})
		}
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
	if a.redactor != nil {
		if tail := a.thoughtFilter.Flush(); tail != "" {
			a.emitEvent(agent.Event{
				Type:      agent.EventMessageUpdate,
				DeltaKind: "thinking",
				Delta:     tail,
			})
		}
		if tail := a.textFilter.Flush(); tail != "" {
			a.emitEvent(agent.Event{
				Type:      agent.EventMessageUpdate,
				DeltaKind: "text",
				Delta:     tail,
			})
		}
	}
	a.open = false
	a.messageID = ""
	a.lastKind = ""
	blocks := a.blocks
	a.blocks = nil
	if len(blocks) == 0 {
		return
	}
	if a.redactor != nil {
		for i := range blocks {
			blocks[i].Text = a.redactText(blocks[i].Text)
			blocks[i].Thinking = a.redactText(blocks[i].Thinking)
		}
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

func (a *acpEvents) handlePlan(entries []acpPlanEntry) {
	if len(entries) == 0 {
		return
	}
	todos := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		content := strings.TrimSpace(a.redactText(entry.Content))
		if content == "" {
			continue
		}
		item := map[string]any{
			"content": content,
			"status":  acpNormalizeTodoStatus(entry.Status),
		}
		if p := acpNormalizeTodoPriority(entry.Priority); p != "" {
			item["priority"] = p
		}
		todos = append(todos, item)
	}
	if len(todos) == 0 {
		return
	}
	argsRaw, err := json.Marshal(map[string]any{"todos": todos})
	if err != nil {
		return
	}
	if string(argsRaw) == a.lastPlanJSON {
		return
	}
	a.lastPlanJSON = string(argsRaw)
	a.planSeq++
	id := "acp_plan_" + strconv.Itoa(a.planSeq)

	a.flushSegment()
	block := ai.ToolCallBlock(id, "todo_write", argsRaw)
	msg := a.buildMessage([]ai.ContentBlock{block})
	a.all = append(a.all, block)
	a.emitEvent(agent.Event{Type: agent.EventMessageStart})
	a.emitEvent(agent.Event{Type: agent.EventMessageEnd, Message: &msg})
	a.emitEvent(agent.Event{
		Type:       agent.EventToolExecutionStart,
		ToolCallID: id,
		ToolName:   "todo_write",
		ToolArgs:   argsRaw,
	})
	res := tools.Result{
		Metadata: map[string]any{"todos": todos},
	}
	a.emitEvent(agent.Event{
		Type:       agent.EventToolExecutionEnd,
		ToolCallID: id,
		ToolName:   "todo_write",
		ToolArgs:   argsRaw,
		ToolResult: &res,
	})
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
	metaChanged := false
	if !ok {
		// A tool call always starts a new segment: flush pending text first.
		a.flushSegment()
		st = &acpToolState{
			id:        id,
			rawName:   strings.TrimSpace(u.Name),
			title:     strings.TrimSpace(u.Title),
			kind:      strings.TrimSpace(u.Kind),
			locations: u.Locations,
			rawInput:  acpCleanRawJSON(u.RawInput),
		}
		st.name, st.args = acpResolveToolCall(st.rawName, st.title, st.kind, st.rawInput, st.locations, "")
		st.args = a.redactJSON(st.args)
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
		prevName := st.name
		prevArgs := string(st.args)
		if name := strings.TrimSpace(u.Name); name != "" {
			st.rawName = name
		}
		if title := strings.TrimSpace(u.Title); title != "" {
			st.title = title
		}
		if kind := strings.TrimSpace(u.Kind); kind != "" {
			st.kind = kind
		}
		if len(u.Locations) > 0 {
			st.locations = u.Locations
		}
		if rawIn := acpCleanRawJSON(u.RawInput); len(rawIn) > 0 {
			st.rawInput = rawIn
		}
		st.name, st.args = acpResolveToolCall(st.rawName, st.title, st.kind, st.rawInput, st.locations, st.diffPath)
		st.args = a.redactJSON(st.args)
		metaChanged = st.name != prevName || string(st.args) != prevArgs
	}

	terminal := u.Status == "completed" || u.Status == "failed"
	parsedRes, hasRes := acpToolResult(u.Content, u.RawOutput)
	if hasRes {
		// ACP tool content replaces the previous content wholesale.
		st.result.Output = a.redactText(parsedRes.output)
		st.result.Diff = a.redactText(parsedRes.diff)
		st.result.Additions = parsedRes.additions
		st.result.Deletions = parsedRes.deletions
		st.result.ExtraBlocks = parsedRes.images
		if parsedRes.diffPath != "" {
			st.diffPath = parsedRes.diffPath
			st.name, st.args = acpResolveToolCall(st.rawName, st.title, st.kind, st.rawInput, st.locations, st.diffPath)
			st.args = a.redactJSON(st.args)
		}
	}

	if !terminal && (hasRes || metaChanged) {
		res := a.redactToolResult(st.result)
		a.emitEvent(agent.Event{
			Type:       agent.EventToolExecutionUpdate,
			ToolCallID: st.id,
			ToolName:   st.name,
			ToolArgs:   st.args,
			ToolResult: &res,
		})
	}

	if terminal {
		st.result.IsError = u.Status == "failed"
		if !st.result.IsError && st.result.Diff == "" && (st.name == "edit" || st.name == "write") {
			if diff, adds, dels := acpSynthesizeDiffFromArgs(st.name, st.rawInput, st.args); diff != "" {
				st.result.Diff = a.redactText(diff)
				st.result.Additions = adds
				st.result.Deletions = dels
			}
		}
		acpCapToolResult(st.name, st.args, &st.result)
		st.result = a.redactToolResult(st.result)
		if st.name == "todo_write" {
			if todos := acpExtractNormalizedTodos(st.args); len(todos) > 0 {
				if st.result.Metadata == nil {
					st.result.Metadata = make(map[string]any)
				}
				st.result.Metadata["todos"] = todos
			}
		}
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

func acpCleanRawJSON(raw json.RawMessage) json.RawMessage {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	return json.RawMessage(trimmed)
}

func acpStripToolNamespace(raw string) string {
	s := strings.TrimSpace(raw)
	for _, prefix := range []string{"default_api:", "mcp__nex__", "nex__", "functions."} {
		if len(s) > len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
			return strings.TrimSpace(s[len(prefix):])
		}
	}
	return s
}

func acpMatchCanonicalToolAlias(raw string) string {
	cleaned := acpStripToolNamespace(raw)
	if cleaned == "" || strings.ContainsAny(cleaned, " \t\n") {
		return ""
	}
	key := strings.ToLower(cleaned)
	compact := strings.NewReplacer("_", "", "-", "").Replace(key)

	switch key {
	case "read", "read_file", "view_file", "view_file_outline", "view_code_item", "cat", "open_file", "file_read", "read_notebook":
		return "read"
	case "write", "write_file", "write_to_file", "create_file", "save_file", "file_write":
		return "write"
	case "edit", "edit_file", "multi_edit", "replace_file_content", "multi_replace_file_content", "apply_patch", "patch_file", "str_replace", "str_replace_editor", "update_file", "file_edit", "notebook_edit":
		return "edit"
	case "bash", "run_command", "exec_command", "shell", "shell_command", "execute_command", "run_shell_command", "terminal", "command_execution", "local_shell_call":
		return "bash"
	case "grep", "grep_search", "ripgrep", "rg", "search_code", "search_files", "text_search", "content_search", "code_search":
		return "grep"
	case "glob", "find_by_name", "find_files", "list_dir", "list_directory", "list_files", "ls", "directory_tree":
		return "glob"
	case "websearch", "web_search", "search_web", "internet_search", "google_search":
		return "websearch"
	case "webfetch", "web_fetch", "fetch_url", "read_url_content", "http_fetch", "curl_url":
		return "webfetch"
	case "todo_write", "update_steps", "update_plan", "write_todos", "set_plan":
		return "todo_write"
	case "todo_read", "read_todos":
		return "todo_read"
	case "subagent", "invoke_subagent", "task", "agent", "spawn_agent", "launch_subagent":
		return "subagent"
	case "ask_user_question", "ask_question", "ask_user":
		return "ask_user_question"
	case "browser", "browser_action", "computer_browser":
		return "browser"
	case "task_output", "command_status":
		return "task_output"
	case "task_stop":
		return "task_stop"
	case "codemode":
		return "codemode"
	case "publish_artifact":
		return "publish_artifact"
	}

	switch compact {
	case "readfile", "viewfile", "openfile", "fileread":
		return "read"
	case "writefile", "writetofile", "createfile", "savefile", "filewrite":
		return "write"
	case "editfile", "multiedit", "replacefilecontent", "multireplacefilecontent", "applypatch", "patchfile", "strreplace", "strreplaceeditor", "updatefile", "fileedit", "notebookedit":
		return "edit"
	case "runcommand", "execcommand", "shellcommand", "executecommand", "runshellcommand", "commandexecution":
		return "bash"
	case "grepsearch", "searchcode", "searchfiles", "textsearch", "contentsearch", "codesearch":
		return "grep"
	case "findbyname", "findfiles", "listdir", "listdirectory", "listfiles", "directorytree":
		return "glob"
	case "websearch", "searchweb", "internetsearch", "googlesearch":
		return "websearch"
	case "webfetch", "fetchurl", "readurlcontent", "httpfetch":
		return "webfetch"
	case "todowrite", "updatesteps", "updateplan", "writetodos", "setplan":
		return "todo_write"
	case "todoread", "readtodos":
		return "todo_read"
	case "invokesubagent", "spawnagent", "launchsubagent":
		return "subagent"
	case "askuserquestion", "askquestion", "askuser":
		return "ask_user_question"
	}

	return ""
}

func acpToolNameFromKind(kind, title string) string {
	lowerTitle := strings.ToLower(strings.TrimSpace(title))
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "read":
		return "read"
	case "edit":
		if strings.HasPrefix(lowerTitle, "write ") || strings.HasPrefix(lowerTitle, "create ") {
			return "write"
		}
		return "edit"
	case "execute":
		return "bash"
	case "search":
		if strings.Contains(lowerTitle, "web") {
			return "websearch"
		}
		if strings.HasPrefix(lowerTitle, "glob") || strings.HasPrefix(lowerTitle, "find file") || strings.HasPrefix(lowerTitle, "list ") {
			return "glob"
		}
		return "grep"
	case "fetch":
		return "webfetch"
	default:
		return ""
	}
}

// acpResolveToolCall resolves canonical Nex tool name and arguments, also unwrapping
// generic MCP wrapper calls like `call_mcp_tool(ServerName="nex", ToolName="ask_user_question", Arguments=...)`
// so bridged Nex MCP tools render with their native Nex UI rows.
func acpResolveToolCall(rawName, title, kind string, rawInput json.RawMessage, locations []acpToolLocation, diffPath string) (string, json.RawMessage) {
	effName, effTitle, effInput := acpUnwrapMCPCallTool(rawName, title, rawInput)
	canonical := acpToolName(effName, effTitle, kind)
	args := acpNormalizeToolArgs(canonical, effTitle, effInput, locations, diffPath)
	return canonical, args
}

func acpUnwrapMCPCallTool(rawName, title string, rawInput json.RawMessage) (string, string, json.RawMessage) {
	cleanedName := strings.ToLower(acpStripToolNamespace(rawName))
	cleanedTitle := strings.ToLower(acpStripToolNamespace(title))
	if cleanedName != "call_mcp_tool" && cleanedTitle != "call_mcp_tool" {
		return rawName, title, rawInput
	}
	if len(rawInput) == 0 {
		return rawName, title, rawInput
	}
	var obj map[string]any
	if err := json.Unmarshal(rawInput, &obj); err != nil || obj == nil {
		return rawName, title, rawInput
	}
	server := acpFirstString(obj, "ServerName", "server_name", "server")
	tool := acpFirstString(obj, "ToolName", "tool_name", "tool")
	if tool == "" {
		return rawName, title, rawInput
	}
	nextName := tool
	if server != "" && !strings.EqualFold(server, acpMCPName) {
		nextName = "mcp__" + server + "__" + tool
	}
	nextInput := rawInput
	for _, argKey := range []string{"Arguments", "arguments", "args"} {
		if inner, ok := obj[argKey]; ok && inner != nil {
			if encoded, err := json.Marshal(inner); err == nil {
				nextInput = encoded
			}
			break
		}
	}
	return nextName, tool, nextInput
}

func acpToolName(name, title, kind string) string {
	trimmedName := strings.TrimSpace(name)
	trimmedTitle := strings.TrimSpace(title)
	trimmedKind := strings.TrimSpace(kind)

	if canonical := acpMatchCanonicalToolAlias(trimmedName); canonical != "" {
		return canonical
	}
	if canonical := acpMatchCanonicalToolAlias(trimmedTitle); canonical != "" {
		return canonical
	}

	// Preserve explicit third-party MCP tool names (e.g. mcp__github__create_issue)
	// rather than collapsing them to generic ACP kinds.
	isExplicitMCP := strings.HasPrefix(strings.ToLower(trimmedName), "mcp__") &&
		!strings.HasPrefix(strings.ToLower(trimmedName), "mcp__nex__")
	if !isExplicitMCP && (trimmedName == "" || strings.EqualFold(trimmedName, "tool") || strings.Contains(trimmedName, " ")) {
		if fromKind := acpToolNameFromKind(trimmedKind, trimmedTitle); fromKind != "" {
			return fromKind
		}
	}

	for _, candidate := range []string{acpStripToolNamespace(trimmedName), trimmedTitle, trimmedKind} {
		if strings.TrimSpace(candidate) != "" {
			return strings.TrimSpace(candidate)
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

func acpNormalizeFileURI(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "file://") {
		rest := trimmed[7:]
		if strings.HasPrefix(strings.ToLower(rest), "localhost/") {
			rest = rest[len("localhost"):]
		}
		if idx := strings.IndexAny(rest, "?#"); idx >= 0 {
			rest = rest[:idx]
		}
		if decoded, err := url.PathUnescape(rest); err == nil {
			rest = decoded
		}
		if len(rest) >= 3 && rest[0] == '/' && ((rest[1] >= 'A' && rest[1] <= 'Z') || (rest[1] >= 'a' && rest[1] <= 'z')) && rest[2] == ':' {
			rest = rest[1:]
		}
		return strings.TrimSpace(rest)
	}
	return trimmed
}

func acpFirstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func acpExtractPathFromTitle(title string) string {
	t := strings.TrimSpace(title)
	if t == "" {
		return ""
	}
	// Match patterns like "Read pkg/ai/models.go", "Edit /abs/path/a.go", "Write `foo.ts`"
	parts := strings.Fields(t)
	if len(parts) < 2 {
		return ""
	}
	for i := len(parts) - 1; i >= 1; i-- {
		cand := strings.Trim(parts[i], "`\"'()[].,;:")
		cand = acpNormalizeFileURI(cand)
		if cand == "" || strings.HasPrefix(cand, "-") {
			continue
		}
		if strings.Contains(cand, "/") || strings.Contains(cand, "\\") || strings.Contains(cand, ".") {
			return cand
		}
	}
	return ""
}

func acpExtractCommandFromTitle(title string) string {
	t := strings.TrimSpace(title)
	if t == "" {
		return ""
	}
	if acpMatchCanonicalToolAlias(t) != "" {
		return ""
	}
	for _, prefix := range []string{"Run ", "Execute ", "Shell ", "Bash ", "$ "} {
		if strings.HasPrefix(t, prefix) && len(t) > len(prefix) {
			return strings.Trim(strings.TrimSpace(t[len(prefix):]), "`")
		}
	}
	return strings.Trim(t, "`")
}

func acpNormalizeTodoStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "completed", "done", "finished", "success":
		return "completed"
	case "in_progress", "in-progress", "running", "active":
		return "in_progress"
	default:
		return "pending"
	}
}

func acpNormalizeTodoPriority(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "high", "medium", "low":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}

func acpExtractNormalizedTodos(raw json.RawMessage) []map[string]any {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil
	}
	var list []any
	for _, key := range []string{"todos", "steps", "plan", "entries"} {
		if arr, ok := obj[key].([]any); ok && len(arr) > 0 {
			list = arr
			break
		}
	}
	if len(list) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		rec, ok := item.(map[string]any)
		if !ok {
			continue
		}
		content := acpFirstString(rec, "content", "title", "step", "description", "text", "name")
		if content == "" {
			continue
		}
		entry := map[string]any{
			"content": content,
			"status":  acpNormalizeTodoStatus(acpFirstString(rec, "status", "state")),
		}
		if p := acpNormalizeTodoPriority(acpFirstString(rec, "priority")); p != "" {
			entry["priority"] = p
		}
		out = append(out, entry)
	}
	return out
}

func acpNormalizeToolArgs(canonicalName, title string, rawInput json.RawMessage, locations []acpToolLocation, diffPath string) json.RawMessage {
	base := acpToolArgs(rawInput)
	var obj map[string]any
	if err := json.Unmarshal(base, &obj); err != nil || obj == nil {
		if len(locations) == 0 && diffPath == "" && strings.TrimSpace(title) == "" {
			return base
		}
		obj = make(map[string]any)
	}

	mutated := false
	setIfMissing := func(key, val string) {
		val = strings.TrimSpace(val)
		if val == "" {
			return
		}
		if existing, ok := obj[key].(string); ok && strings.TrimSpace(existing) != "" {
			return
		}
		obj[key] = val
		mutated = true
	}

	switch canonicalName {
	case "read", "edit", "write":
		fp := acpNormalizeFileURI(acpFirstString(obj,
			"file_path", "path", "Path", "FilePath", "TargetFile",
			"AbsolutePath", "AbsoluteFilePath", "file", "filename", "uri",
		))
		if fp == "" && len(locations) > 0 {
			fp = acpNormalizeFileURI(locations[0].Path)
		}
		if fp == "" && diffPath != "" {
			fp = acpNormalizeFileURI(diffPath)
		}
		if fp == "" {
			fp = acpExtractPathFromTitle(title)
		}
		setIfMissing("file_path", fp)

	case "bash":
		cmd := acpFirstString(obj, "command", "Command", "CommandLine", "command_line", "cmd", "Cmd", "script")
		if cmd == "" {
			cmd = acpExtractCommandFromTitle(title)
		}
		setIfMissing("command", cmd)

	case "grep", "glob":
		pat := acpFirstString(obj, "pattern", "Pattern", "query", "Query", "regex", "search", "SearchQuery", "GlobPattern")
		if pat == "" && canonicalName == "glob" {
			pat = acpFirstString(obj, "path", "Path", "SearchDirectory", "DirectoryPath")
		}
		setIfMissing("pattern", pat)

	case "websearch":
		q := acpFirstString(obj, "query", "Query", "q", "search_query", "pattern")
		setIfMissing("query", q)

	case "webfetch":
		u := acpFirstString(obj, "url", "Url", "URL", "uri")
		setIfMissing("url", u)

	case "todo_write":
		if _, hasTodos := obj["todos"]; !hasTodos {
			if todos := acpExtractNormalizedTodos(base); len(todos) > 0 {
				obj["todos"] = todos
				mutated = true
			}
		}

	case "subagent":
		setIfMissing("prompt", acpFirstString(obj, "prompt", "Prompt", "description", "task", "instructions"))
		setIfMissing("agent_type", acpFirstString(obj, "agent_type", "Role", "role", "TypeName", "subagent_type", "agent", "name"))
		setIfMissing("model", acpFirstString(obj, "model", "Model"))

	case "ask_user_question":
		if q := acpFirstString(obj, "question", "Question"); q != "" {
			setIfMissing("question", q)
		}

	default:
		if fp := acpNormalizeFileURI(acpFirstString(obj, "file_path", "path", "Path", "FilePath", "TargetFile")); fp != "" {
			setIfMissing("file_path", fp)
		} else if len(locations) > 0 {
			setIfMissing("file_path", acpNormalizeFileURI(locations[0].Path))
		}
		if cmd := acpFirstString(obj, "command", "Command", "CommandLine", "command_line", "cmd"); cmd != "" {
			setIfMissing("command", cmd)
		}
		if title != "" && !strings.EqualFold(title, canonicalName) {
			setIfMissing("_title", title)
		}
	}

	// Prevent massive write/edit file bodies or giant raw arg strings from bloating
	// persisted SQLite events (rawInput stays in memory for diff synthesis on end).
	if len(base) > acpLargeEditArgThreshold {
		if canonicalName == "edit" || canonicalName == "write" {
			for _, bodyKey := range []string{
				"content", "Content", "CodeContent",
				"Target", "Replacement", "Edits", "edits",
				"old_string", "new_string", "old_text", "new_text",
				"oldText", "newText", "TargetContent", "ReplacementContent", "ReplacementChunks",
			} {
				if _, ok := obj[bodyKey]; ok {
					delete(obj, bodyKey)
					mutated = true
				}
			}
		} else {
			for k, v := range obj {
				if s, ok := v.(string); ok && len(s) > maxACPToolArgFieldBytes {
					obj[k] = acpTruncateUTF8HeadTail(s, maxACPToolArgFieldBytes)
					mutated = true
				}
			}
		}
	}

	if !mutated {
		return base
	}
	encoded, err := json.Marshal(obj)
	if err != nil {
		return base
	}
	return encoded
}

func acpNormalizeLF(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

func acpCapToolResult(canonicalName string, argsRaw json.RawMessage, res *tools.Result) {
	if res == nil {
		return
	}
	if len(res.Diff) > maxACPToolDiffBytes {
		res.Diff = acpTruncateUTF8Diff(res.Diff, maxACPToolDiffBytes)
	}
	if canonicalName == "publish_artifact" || res.Output == "" {
		return
	}
	if !res.IsError && canonicalName == "read" && len(res.Output) > maxACPReadOutputBytes {
		// ACP CLI already holds the file content in its own context; avoid persisting
		// tens of kilobytes of file source per read_file call into SQLite.
		var obj map[string]any
		if json.Unmarshal(argsRaw, &obj) == nil && acpFirstString(obj, "file_path", "path", "Path") != "" {
			res.Output = acpTruncateUTF8HeadTail(res.Output, 512)
			return
		}
	}
	if len(res.Output) > maxACPToolOutputBytes {
		res.Output = acpTruncateUTF8HeadTail(res.Output, maxACPToolOutputBytes)
	}
}

func acpTruncateUTF8Prefix(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 0 {
		return ""
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func acpTruncateUTF8Suffix(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 0 {
		return ""
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

func acpTruncateUTF8HeadTail(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	headLen := maxBytes / 2
	tailLen := maxBytes - headLen
	head := acpTruncateUTF8Prefix(s, headLen)
	tail := acpTruncateUTF8Suffix(s, tailLen)
	omitted := len(s) - len(head) - len(tail)
	if omitted <= 0 {
		return s
	}
	return fmt.Sprintf("%s\n\n... [truncated %d bytes] ...\n\n%s", head, omitted, tail)
}

func acpTruncateUTF8Diff(diff string, maxBytes int) string {
	if len(diff) <= maxBytes {
		return diff
	}
	head := acpTruncateUTF8Prefix(diff, maxBytes)
	if nl := strings.LastIndexByte(head, '\n'); nl > maxBytes/2 {
		head = head[:nl]
	}
	omitted := len(diff) - len(head)
	return fmt.Sprintf("%s\n... [diff truncated: %d bytes omitted]", head, omitted)
}

func acpSynthesizeDiffFromArgs(canonicalName string, rawInput, normalizedArgs json.RawMessage) (string, int, int) {
	src := rawInput
	if len(src) == 0 || string(src) == "null" {
		src = normalizedArgs
	}
	var obj map[string]any
	if err := json.Unmarshal(src, &obj); err != nil || obj == nil {
		return "", 0, 0
	}
	filePath := acpFirstString(obj, "file_path", "path", "Path", "FilePath", "TargetFile")
	if filePath == "" && len(normalizedArgs) > 0 {
		var normObj map[string]any
		if json.Unmarshal(normalizedArgs, &normObj) == nil && normObj != nil {
			filePath = acpFirstString(normObj, "file_path", "path", "Path")
		}
	}
	if filePath == "" {
		filePath = "file"
	}

	if canonicalName == "write" {
		content := acpFirstString(obj, "content", "Content", "CodeContent", "text")
		if content == "" {
			return "", 0, 0
		}
		return tools.GenerateUnifiedDiff(filePath, "", acpNormalizeLF(content))
	}

	// Single replacement pair: edit_file(Target/Replacement) or Edit(old_string/new_string)
	oldText, hasOld := acpRawString(obj, "Target", "old_string", "old_text", "oldText", "TargetContent")
	newText, hasNew := acpRawString(obj, "Replacement", "new_string", "new_text", "newText", "ReplacementContent")
	if hasOld && hasNew && oldText != newText {
		return tools.GenerateUnifiedDiff(filePath, acpNormalizeLF(oldText), acpNormalizeLF(newText))
	}

	// Multi-edit list: Edits / edits / ReplacementChunks
	for _, listKey := range []string{"Edits", "edits", "ReplacementChunks"} {
		arr, ok := obj[listKey].([]any)
		if !ok || len(arr) == 0 {
			continue
		}
		var diffs []string
		totalAdds, totalDels := 0, 0
		for _, item := range arr {
			rec, ok := item.(map[string]any)
			if !ok {
				continue
			}
			o, ho := acpRawString(rec, "Target", "old_string", "old_text", "oldText", "TargetContent")
			n, hn := acpRawString(rec, "Replacement", "new_string", "new_text", "newText", "ReplacementContent")
			if !ho || !hn || o == n {
				continue
			}
			d, adds, dels := tools.GenerateUnifiedDiff(filePath, acpNormalizeLF(o), acpNormalizeLF(n))
			if d != "" {
				diffs = append(diffs, d)
				totalAdds += adds
				totalDels += dels
			}
		}
		if len(diffs) > 0 {
			return strings.Join(diffs, "\n"), totalAdds, totalDels
		}
	}
	return "", 0, 0
}

func acpRawString(m map[string]any, keys ...string) (string, bool) {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok {
				return s, true
			}
		}
	}
	return "", false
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

type acpParsedToolResult struct {
	output    string
	diff      string
	additions int
	deletions int
	diffPath  string
	images    []ai.ContentBlock
}

// acpToolResult renders ACP tool content items into a structured tool result payload.
// The content array fully replaces any previously accumulated result.
func acpToolResult(content, rawOutput json.RawMessage) (acpParsedToolResult, bool) {
	if len(content) > 0 && string(content) != "null" {
		var items []acpContentBlock
		if err := json.Unmarshal(content, &items); err != nil {
			var one acpContentBlock
			if err2 := json.Unmarshal(content, &one); err2 != nil {
				return acpParsedToolResult{}, false
			}
			items = []acpContentBlock{one}
		}
		var res acpParsedToolResult
		var outs, diffs []string
		for _, item := range items {
			switch item.Type {
			case "diff":
				diffPath := acpNormalizeFileURI(item.Path)
				if res.diffPath == "" && diffPath != "" {
					res.diffPath = diffPath
				}
				d, adds, dels := tools.GenerateUnifiedDiff(diffPath, acpNormalizeLF(item.OldText), acpNormalizeLF(item.NewText))
				if d != "" {
					diffs = append(diffs, d)
					res.additions += adds
					res.deletions += dels
				}
			case "content":
				if len(item.Content) > 0 {
					if text := acpBlockText(item.Content); text != "" {
						outs = append(outs, text)
					}
					if imgs := acpBlockImages(item.Content); len(imgs) > 0 {
						res.images = append(res.images, imgs...)
					}
				} else if item.Text != "" {
					outs = append(outs, item.Text)
				}
			case "text":
				if item.Text != "" {
					outs = append(outs, item.Text)
				}
			case "image":
				if item.Data != "" {
					mime := item.MimeType
					if mime == "" {
						mime = "image/png"
					}
					res.images = append(res.images, ai.ContentBlock{
						Type:     ai.BlockImage,
						MimeType: mime,
						DataB64:  item.Data,
					})
				}
			}
		}
		res.output = strings.Join(outs, "\n")
		res.diff = strings.Join(diffs, "\n")
		return res, true
	}
	if len(rawOutput) > 0 && string(rawOutput) != "null" {
		var s string
		if err := json.Unmarshal(rawOutput, &s); err == nil {
			return acpParsedToolResult{output: s}, true
		}
		var obj map[string]any
		if err := json.Unmarshal(rawOutput, &obj); err == nil && obj != nil {
			if out := acpFormatRawOutputObject(obj); out != "" {
				return acpParsedToolResult{output: out}, true
			}
		}
		return acpParsedToolResult{output: string(rawOutput)}, true
	}
	return acpParsedToolResult{}, false
}

func acpFormatRawOutputObject(obj map[string]any) string {
	stdout := acpFirstString(obj, "stdout")
	stderr := acpFirstString(obj, "stderr")
	if stdout != "" || stderr != "" {
		if stdout != "" && stderr != "" {
			return stdout + "\n" + stderr
		}
		if stdout != "" {
			return stdout
		}
		return stderr
	}
	return acpFirstString(obj, "output", "content", "text", "result", "message")
}

func (a *acpEvents) handleUsageUpdate(used, size int, cost *acpCost, usage *acpTokenUsage) {
	if used < 0 {
		used = 0
	}
	if size < 0 {
		size = 0
	}
	if used == 0 && size == 0 && cost == nil && usage == nil {
		return
	}
	a.hasUsageUpdate = true
	if used > 0 || a.usageUsed == 0 {
		a.usageUsed = used
	}
	if size > 0 {
		a.usageSize = size
	}
	if cost != nil {
		a.hasCost = true
		a.costAmount = cost.Amount
		a.costCurrency = strings.TrimSpace(cost.Currency)
	}
	if usage != nil {
		copied := *usage
		a.updateTokenUsage = &copied
	}
}

func (a *acpEvents) usageSnapshot() acpUsageSnapshot {
	if a == nil {
		return acpUsageSnapshot{}
	}
	return acpUsageSnapshot{
		hasUsageUpdate:   a.hasUsageUpdate,
		used:             a.usageUsed,
		size:             a.usageSize,
		hasCost:          a.hasCost,
		costAmount:       a.costAmount,
		costCurrency:     a.costCurrency,
		updateTokenUsage: a.updateTokenUsage,
		firstDeltaAt:     a.firstDeltaAt,
	}
}

func firstPositiveInt(vals ...int) int {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

func normalizeACPUsage(u *acpTokenUsage) (ai.Usage, int) {
	if u == nil {
		return ai.Usage{}, 0
	}
	total := firstPositiveInt(u.TotalTokens, u.TotalTokensSnake)
	input := firstPositiveInt(u.InputTokens, u.InputTokensSnake)
	output := firstPositiveInt(u.OutputTokens, u.OutputTokensSnake)
	thought := firstPositiveInt(u.ThoughtTokens, u.ReasoningTokens, u.ThoughtTokensSnake, u.ReasonTokensSnake)
	cacheRead := firstPositiveInt(u.CachedReadTokens, u.CachedReadSnake, u.CacheReadSnake)
	cacheWrite := firstPositiveInt(u.CachedWriteTokens, u.CacheCreationTokens, u.CachedWriteSnake, u.CacheWriteSnake, u.CacheCreateSnake)

	// Normalize between ACP/OpenAI inclusive inputTokens (where inputTokens already includes
	// cachedReadTokens/cachedWriteTokens) and Anthropic exclusive input_tokens.
	uncachedInput := input
	if cacheRead+cacheWrite > 0 && input >= cacheRead+cacheWrite {
		if total > 0 && input+output == total {
			uncachedInput = input - cacheRead - cacheWrite
		} else if total > 0 && input+output+thought == total {
			uncachedInput = input - cacheRead - cacheWrite
		}
	}
	return ai.Usage{
		InputTokens:      uncachedInput,
		OutputTokens:     output,
		ReasoningTokens:  thought,
		CacheReadTokens:  cacheRead,
		CacheWriteTokens: cacheWrite,
	}, total
}

func isUSDOrEmpty(currency string) bool {
	c := strings.ToUpper(strings.TrimSpace(currency))
	return c == "" || c == "USD"
}

// buildACPTurnTelemetry converts ACP usage_update and PromptResponse.usage into a standard
// Nex TurnTelemetry record. Returns nil when the agent reported no usage/window/cost metrics
// so non-reporting agents never display fabricated numbers.
func buildACPTurnTelemetry(
	sess store.SessionRecord,
	turnIdx int,
	triggerSource string,
	snap acpUsageSnapshot,
	respUsage *acpTokenUsage,
	respCost *acpCost,
	prevWindow int,
	prevCumulativeCostUSD float64,
	turnStart time.Time,
) (*store.TurnTelemetry, int, float64) {
	chosenUsage := respUsage
	if chosenUsage == nil {
		chosenUsage = snap.updateTokenUsage
	}
	normUsage, rawTotal := normalizeACPUsage(chosenUsage)
	totalInput := normUsage.TotalInputTokens()
	hasTokenData := totalInput > 0 || normUsage.OutputTokens > 0 || normUsage.ReasoningTokens > 0 || rawTotal > 0

	nextWindow := prevWindow
	if snap.size > 0 {
		nextWindow = snap.size
	}

	used := snap.used
	if used <= 0 {
		if totalInput > 0 {
			used = totalInput
		} else if rawTotal > 0 {
			used = rawTotal
		}
	}

	nextCumulativeCost := prevCumulativeCostUSD
	var turnCostUSD float64
	hasReportedCost := false
	if snap.hasCost && isUSDOrEmpty(snap.costCurrency) && snap.costAmount >= 0 {
		hasReportedCost = true
		if snap.costAmount >= prevCumulativeCostUSD {
			turnCostUSD = snap.costAmount - prevCumulativeCostUSD
		} else {
			// Counter reset (e.g. fresh process or new agent session)
			turnCostUSD = snap.costAmount
		}
		nextCumulativeCost = snap.costAmount
	} else if respCost != nil && isUSDOrEmpty(respCost.Currency) && respCost.Amount >= 0 {
		hasReportedCost = true
		turnCostUSD = respCost.Amount
		nextCumulativeCost = prevCumulativeCostUSD + respCost.Amount
	} else if tickCost, ok := chosenUsage.ticksCostUSD(); ok {
		hasReportedCost = true
		turnCostUSD = tickCost
		nextCumulativeCost = prevCumulativeCostUSD + tickCost
	}

	if !snap.hasUsageUpdate && !hasTokenData && !hasReportedCost {
		return nil, nextWindow, nextCumulativeCost
	}

	winPct := 0.0
	if nextWindow > 0 && used > 0 {
		winPct = math.Round(float64(used)*1000.0/float64(nextWindow)) / 10.0
	}
	cacheHitPct := math.Round(normUsage.CacheHitRatePct()*10.0) / 10.0
	if cacheHitPct > 100 {
		cacheHitPct = 100
	}
	if cacheHitPct < 0 {
		cacheHitPct = 0
	}

	var ttftMS int64
	if !snap.firstDeltaAt.IsZero() && !turnStart.IsZero() && snap.firstDeltaAt.After(turnStart) {
		ttftMS = snap.firstDeltaAt.Sub(turnStart).Milliseconds()
	}
	var durationMS int64
	if !turnStart.IsZero() {
		durationMS = time.Since(turnStart).Milliseconds()
		if durationMS < 0 {
			durationMS = 0
		}
	}

	if triggerSource == "" {
		triggerSource = "chat"
	}

	tel := &store.TurnTelemetry{
		SessionID:            sess.ID,
		TurnIdx:              turnIdx,
		RunnerID:             sess.RunnerID,
		ProviderID:           sess.ProviderID,
		ModelID:              sess.ModelID,
		TriggerSource:        triggerSource,
		ContextWindow:        nextWindow,
		TotalContextTokens:   used,
		WindowUtilizationPct: winPct,
		InputTokens:          normUsage.InputTokens,
		OutputTokens:         normUsage.OutputTokens,
		ReasoningTokens:      normUsage.ReasoningTokens,
		CacheReadTokens:      normUsage.CacheReadTokens,
		CacheWriteTokens:     normUsage.CacheWriteTokens,
		CacheHitRatePct:      cacheHitPct,
		EstimatedCostUSD:     turnCostUSD,
		Breakdown:            []store.ContextCategoryItem{},
		TTFTMS:               ttftMS,
		DurationMS:           durationMS,
		RecordedAt:           time.Now().Unix(),
	}
	return tel, nextWindow, nextCumulativeCost
}
