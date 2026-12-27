package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/nex-harness/nex/pkg/store"
)

const (
	clientMaxToolOutputBytes     = 16 * 1024
	clientMaxSubagentOutputBytes = 32 * 1024
	clientMaxEditOutputBytes     = 2 * 1024
	clientMaxToolDiffBytes       = 24 * 1024
	clientMaxToolArgFieldBytes   = 16 * 1024
	clientMaxPlanMarkdownBytes   = 128 * 1024
	clientLargeEditArgThreshold  = 4 * 1024
)

type slimToolMeta struct {
	canonicalName string
	hasFilePath   bool
	hasResultDiff bool
	msgArgsComp   string
}

// stripClientUnusedEventPayloads trims Runner-only and UI-oversized fields before
// sending session event history to Web/Desktop/Mobile clients (HTTP /events and
// WS catch-up replay). Stored SQLite rows remain untouched.
func stripClientUnusedEventPayloads(evs []store.SessionEvent) {
	if len(evs) == 0 {
		return
	}

	// Pass 1: collect per-tool metadata so pass 2 knows whether a tool is a
	// file-bearing read, whether an edit/write already has a diff result, and
	// whether start/end repeat identical tool_args.
	toolsByID := make(map[string]*slimToolMeta)
	ensureMeta := func(id string) *slimToolMeta {
		if id == "" {
			return nil
		}
		m := toolsByID[id]
		if m == nil {
			m = &slimToolMeta{}
			toolsByID[id] = m
		}
		return m
	}

	for i := range evs {
		ev := &evs[i]
		if len(ev.Payload) == 0 {
			continue
		}
		switch ev.EventType {
		case "message_end":
			if !bytes.Contains(ev.Payload, []byte(`"tool_call"`)) {
				continue
			}
			var p struct {
				Message struct {
					Content []struct {
						Type       string          `json:"type"`
						ToolCallID string          `json:"tool_call_id"`
						ToolName   string          `json:"tool_name"`
						Arguments  json.RawMessage `json:"arguments"`
					} `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal(ev.Payload, &p) != nil {
				continue
			}
			for _, b := range p.Message.Content {
				if b.Type != "tool_call" || b.ToolCallID == "" {
					continue
				}
				m := ensureMeta(b.ToolCallID)
				if name := slimCanonicalToolName(b.ToolName); name != "" {
					m.canonicalName = name
				}
				if rawArgs := decodeRawArgsObject(b.Arguments); len(rawArgs) > 0 {
					m.msgArgsComp = compactJSONString(rawArgs)
					if argsHasFilePath(rawArgs) {
						m.hasFilePath = true
					}
				}
			}

		case "tool_execution_start", "tool_execution_end":
			var p struct {
				ToolCallID string          `json:"tool_call_id"`
				ToolName   string          `json:"tool_name"`
				ToolArgs   json.RawMessage `json:"tool_args"`
				Arguments  json.RawMessage `json:"arguments"`
				ToolResult *struct {
					Diff      string `json:"diff"`
					Additions int    `json:"additions"`
					Deletions int    `json:"deletions"`
				} `json:"tool_result"`
			}
			if json.Unmarshal(ev.Payload, &p) != nil || p.ToolCallID == "" {
				continue
			}
			m := ensureMeta(p.ToolCallID)
			if name := slimCanonicalToolName(p.ToolName); name != "" && (m.canonicalName == "" || m.canonicalName == "tool") {
				m.canonicalName = name
			}
			if rawArgs := decodeRawArgsObject(firstNonEmptyRaw(p.ToolArgs, p.Arguments)); len(rawArgs) > 0 {
				if argsHasFilePath(rawArgs) {
					m.hasFilePath = true
				}
			}
			if p.ToolResult != nil && (p.ToolResult.Diff != "" || p.ToolResult.Additions > 0 || p.ToolResult.Deletions > 0) {
				m.hasResultDiff = true
			}
		}
	}

	// Pass 2: slim oversized / redundant payloads in-place.
	for i := range evs {
		ev := &evs[i]
		if len(ev.Payload) == 0 {
			continue
		}
		switch ev.EventType {
		case "compaction":
			slimCompactionEvent(ev)
		case "message_end":
			if len(ev.Payload) > clientLargeEditArgThreshold && bytes.Contains(ev.Payload, []byte(`"tool_call"`)) {
				slimMessageEndToolArgs(ev, toolsByID)
			}
		case "tool_execution_start":
			if bytes.Contains(ev.Payload, []byte(`"tool_args"`)) || bytes.Contains(ev.Payload, []byte(`"arguments"`)) {
				slimToolStartEvent(ev, toolsByID)
			}
		case "tool_execution_end":
			slimToolEndEvent(ev, toolsByID)
		}
	}
}

func slimCompactionEvent(ev *store.SessionEvent) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(ev.Payload, &obj); err != nil {
		return
	}
	_, hasMsgs := obj["compacted_messages"]
	_, hasPruned := obj["pruned_tool_results"]
	if !hasMsgs && !hasPruned {
		return
	}
	delete(obj, "compacted_messages")
	delete(obj, "pruned_tool_results")
	if slim, err := json.Marshal(obj); err == nil {
		ev.Payload = slim
	}
}

func slimMessageEndToolArgs(ev *store.SessionEvent, toolsByID map[string]*slimToolMeta) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(ev.Payload, &root); err != nil {
		return
	}
	msgRaw, ok := root["message"]
	if !ok {
		return
	}
	var msg map[string]json.RawMessage
	if err := json.Unmarshal(msgRaw, &msg); err != nil {
		return
	}
	contentRaw, ok := msg["content"]
	if !ok {
		return
	}
	var blocks []map[string]json.RawMessage
	if err := json.Unmarshal(contentRaw, &blocks); err != nil {
		return
	}

	mutated := false
	for idx := range blocks {
		b := blocks[idx]
		var typ string
		if json.Unmarshal(b["type"], &typ) != nil || typ != "tool_call" {
			continue
		}
		var callID, toolName string
		_ = json.Unmarshal(b["tool_call_id"], &callID)
		_ = json.Unmarshal(b["tool_name"], &toolName)
		argsRaw := b["arguments"]
		if len(argsRaw) <= clientLargeEditArgThreshold {
			continue
		}
		meta := toolsByID[callID]
		canonical := slimCanonicalToolName(toolName)
		if canonical == "" && meta != nil {
			canonical = meta.canonicalName
		}
		hasDiff := meta != nil && meta.hasResultDiff
		if slimArgs, changed := slimToolArgsValue(argsRaw, canonical, hasDiff); changed {
			b["arguments"] = slimArgs
			blocks[idx] = b
			mutated = true
		}
	}
	if !mutated {
		return
	}
	if nextContent, err := json.Marshal(blocks); err == nil {
		msg["content"] = nextContent
		if nextMsg, err := json.Marshal(msg); err == nil {
			root["message"] = nextMsg
			if nextPayload, err := json.Marshal(root); err == nil {
				ev.Payload = nextPayload
			}
		}
	}
}

func slimToolStartEvent(ev *store.SessionEvent, toolsByID map[string]*slimToolMeta) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(ev.Payload, &obj); err != nil {
		return
	}
	var callID, toolName string
	_ = json.Unmarshal(obj["tool_call_id"], &callID)
	_ = json.Unmarshal(obj["tool_name"], &toolName)
	meta := toolsByID[callID]
	canonical := slimCanonicalToolName(toolName)
	if canonical == "" && meta != nil {
		canonical = meta.canonicalName
	}

	mutated := false
	for _, key := range []string{"tool_args", "arguments"} {
		raw, exists := obj[key]
		if !exists || len(raw) == 0 {
			continue
		}
		decoded := decodeRawArgsObject(raw)
		if meta != nil && meta.msgArgsComp != "" && compactJSONString(decoded) == meta.msgArgsComp {
			delete(obj, key)
			mutated = true
			continue
		}
		if len(raw) > clientLargeEditArgThreshold {
			if slimArgs, changed := slimToolArgsValue(raw, canonical, meta != nil && meta.hasResultDiff); changed {
				obj[key] = slimArgs
				mutated = true
			}
		}
	}
	if !mutated {
		return
	}
	if next, err := json.Marshal(obj); err == nil {
		ev.Payload = next
	}
}

func slimToolEndEvent(ev *store.SessionEvent, toolsByID map[string]*slimToolMeta) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(ev.Payload, &obj); err != nil {
		return
	}
	var callID, toolName string
	_ = json.Unmarshal(obj["tool_call_id"], &callID)
	_ = json.Unmarshal(obj["tool_name"], &toolName)
	meta := toolsByID[callID]
	canonical := slimCanonicalToolName(toolName)
	if canonical == "" && meta != nil {
		canonical = meta.canonicalName
	}

	mutated := false

	// 1. Slim tool_result (output + diff).
	hasResultDiff := meta != nil && meta.hasResultDiff
	hasMetadataTodos := false
	if trRaw, ok := obj["tool_result"]; ok && len(trRaw) > 0 && string(trRaw) != "null" {
		var tr map[string]json.RawMessage
		if json.Unmarshal(trRaw, &tr) == nil && tr != nil {
			trMutated := false
			var isErr bool
			_ = json.Unmarshal(tr["is_error"], &isErr)
			var output, diff string
			_ = json.Unmarshal(tr["output"], &output)
			_ = json.Unmarshal(tr["diff"], &diff)
			var adds, dels int
			_ = json.Unmarshal(tr["additions"], &adds)
			_ = json.Unmarshal(tr["deletions"], &dels)
			if metaRaw, ok := tr["metadata"]; ok && bytes.Contains(metaRaw, []byte(`"todos"`)) {
				hasMetadataTodos = true
			}
			if diff != "" || adds > 0 || dels > 0 {
				hasResultDiff = true
			}

			// Successful `read` with known path never displays file body in the chat timeline.
			if !isErr && canonical == "read" && meta != nil && meta.hasFilePath && output != "" {
				tr["output"] = json.RawMessage(`""`)
				trMutated = true
			} else if !isErr && (canonical == "edit" || canonical == "write") && diff != "" && len(output) > clientMaxEditOutputBytes {
				if enc, err := json.Marshal(truncateUTF8HeadTail(output, clientMaxEditOutputBytes)); err == nil {
					tr["output"] = enc
					trMutated = true
				}
			} else if canonical != "publish_artifact" {
				limit := clientMaxToolOutputBytes
				if canonical == "subagent" {
					limit = clientMaxSubagentOutputBytes
				}
				if len(output) > limit {
					if enc, err := json.Marshal(truncateUTF8HeadTail(output, limit)); err == nil {
						tr["output"] = enc
						trMutated = true
					}
				}
			}

			// Cap giant diffs while preserving exact additions/deletions counters.
			if len(diff) > clientMaxToolDiffBytes {
				if adds == 0 && dels == 0 {
					adds, dels = countUnifiedDiffLines(diff)
					if adds > 0 {
						tr["additions"] = json.RawMessage(fmt.Sprintf("%d", adds))
					}
					if dels > 0 {
						tr["deletions"] = json.RawMessage(fmt.Sprintf("%d", dels))
					}
				}
				if enc, err := json.Marshal(truncateUTF8Diff(diff, clientMaxToolDiffBytes)); err == nil {
					tr["diff"] = enc
					trMutated = true
				}
			}

			if trMutated {
				if nextTR, err := json.Marshal(tr); err == nil {
					obj["tool_result"] = nextTR
					mutated = true
				}
			}
		}
	}

	// 2. Deduplicate / slim tool_args on tool_execution_end.
	for _, key := range []string{"tool_args", "arguments"} {
		raw, exists := obj[key]
		if !exists || len(raw) == 0 {
			continue
		}
		decoded := decodeRawArgsObject(raw)
		sameAsMsg := meta != nil && meta.msgArgsComp != "" && compactJSONString(decoded) == meta.msgArgsComp
		if sameAsMsg && (canonical != "todo_write" || hasMetadataTodos) {
			delete(obj, key)
			mutated = true
			continue
		}
		if len(raw) > clientLargeEditArgThreshold {
			if slimArgs, changed := slimToolArgsValue(raw, canonical, hasResultDiff); changed {
				obj[key] = slimArgs
				mutated = true
			}
		}
	}

	if !mutated {
		return
	}
	if next, err := json.Marshal(obj); err == nil {
		ev.Payload = next
	}
}

func slimToolArgsValue(raw json.RawMessage, canonical string, hasResultDiff bool) (json.RawMessage, bool) {
	wasString := len(raw) > 0 && raw[0] == '"'
	objBytes := decodeRawArgsObject(raw)
	if len(objBytes) == 0 {
		return raw, false
	}
	var m map[string]any
	if err := json.Unmarshal(objBytes, &m); err != nil || m == nil {
		return raw, false
	}

	changed := false
	// When edit/write already has diff stats on tool_result, drop huge file bodies from args.
	if hasResultDiff && (canonical == "edit" || canonical == "write") {
		for _, bodyKey := range []string{
			"content", "Content", "CodeContent",
			"Target", "Replacement", "Edits", "edits",
			"old_string", "new_string", "old_text", "new_text",
			"oldText", "newText", "TargetContent", "ReplacementContent", "ReplacementChunks",
		} {
			if _, ok := m[bodyKey]; ok {
				delete(m, bodyKey)
				changed = true
			}
		}
	} else {
		// Cap individual huge string fields (e.g. massive raw args) so a single call can't blow up JSON size.
		// Keep a much larger allowance for exit_plan_mode.plan_markdown so full implementation plans survive reload.
		for k, v := range m {
			limit := clientMaxToolArgFieldBytes
			if canonical == "exit_plan_mode" && k == "plan_markdown" {
				limit = clientMaxPlanMarkdownBytes
			}
			if s, ok := v.(string); ok && len(s) > limit {
				m[k] = truncateUTF8HeadTail(s, limit)
				changed = true
			}
		}
	}

	if !changed {
		return raw, false
	}
	encoded, err := json.Marshal(m)
	if err != nil {
		return raw, false
	}
	if wasString {
		asStr, err := json.Marshal(string(encoded))
		if err != nil {
			return raw, false
		}
		return asStr, true
	}
	return encoded, true
}

func slimCanonicalToolName(raw string) string {
	s := strings.TrimSpace(raw)
	for _, prefix := range []string{"default_api:", "mcp__nex__", "nex__", "functions."} {
		if len(s) > len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
			s = strings.TrimSpace(s[len(prefix):])
			break
		}
	}
	lower := strings.ToLower(s)
	compact := strings.NewReplacer("_", "", "-", "").Replace(lower)
	switch compact {
	case "read", "readfile", "viewfile", "viewfileoutline", "viewcodeitem", "cat", "openfile", "fileread", "readnotebook":
		return "read"
	case "write", "writefile", "writetofile", "createfile", "savefile", "filewrite":
		return "write"
	case "edit", "editfile", "multiedit", "replacefilecontent", "multireplacefilecontent", "applypatch", "patchfile", "strreplace", "strreplaceeditor", "updatefile", "fileedit", "notebookedit":
		return "edit"
	case "todowrite", "updatesteps", "updateplan", "writetodos", "setplan":
		return "todo_write"
	case "subagent", "invokesubagent", "task", "agent", "spawnagent", "launchsubagent":
		return "subagent"
	case "publishartifact":
		return "publish_artifact"
	default:
		return lower
	}
}

func decodeRawArgsObject(raw json.RawMessage) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			inner := bytes.TrimSpace([]byte(s))
			if len(inner) > 0 && inner[0] == '{' {
				return inner
			}
		}
		return nil
	}
	if trimmed[0] == '{' {
		return trimmed
	}
	return nil
}

func argsHasFilePath(objBytes []byte) bool {
	var m map[string]any
	if json.Unmarshal(objBytes, &m) != nil || m == nil {
		return false
	}
	for _, k := range []string{
		"file_path", "path", "Path", "FilePath", "TargetFile",
		"AbsolutePath", "AbsoluteFilePath", "file", "filename", "uri",
	} {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return true
		}
	}
	if locs, ok := m["locations"].([]any); ok && len(locs) > 0 {
		if first, ok := locs[0].(map[string]any); ok {
			if p, ok := first["path"].(string); ok && strings.TrimSpace(p) != "" {
				return true
			}
		}
	}
	return false
}

func firstNonEmptyRaw(vals ...json.RawMessage) json.RawMessage {
	for _, v := range vals {
		t := bytes.TrimSpace(v)
		if len(t) > 0 && !bytes.Equal(t, []byte("null")) {
			return t
		}
	}
	return nil
}

func compactJSONString(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var buf bytes.Buffer
	if json.Compact(&buf, raw) == nil {
		return buf.String()
	}
	return string(bytes.TrimSpace(raw))
}

func countUnifiedDiffLines(diff string) (additions, deletions int) {
	for _, line := range strings.Split(diff, "\n") {
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
			additions++
		} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
			deletions++
		}
	}
	return additions, deletions
}

func truncateUTF8Prefix(s string, maxBytes int) string {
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

func truncateUTF8Suffix(s string, maxBytes int) string {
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

func truncateUTF8HeadTail(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	headLen := maxBytes / 2
	tailLen := maxBytes - headLen
	head := truncateUTF8Prefix(s, headLen)
	tail := truncateUTF8Suffix(s, tailLen)
	omitted := len(s) - len(head) - len(tail)
	if omitted <= 0 {
		return s
	}
	return fmt.Sprintf("%s\n\n... [truncated %d bytes for display] ...\n\n%s", head, omitted, tail)
}

func truncateUTF8Diff(diff string, maxBytes int) string {
	if len(diff) <= maxBytes {
		return diff
	}
	head := truncateUTF8Prefix(diff, maxBytes)
	if nl := strings.LastIndexByte(head, '\n'); nl > maxBytes/2 {
		head = head[:nl]
	}
	omitted := len(diff) - len(head)
	return fmt.Sprintf("%s\n... [diff truncated: %d bytes omitted]", head, omitted)
}
