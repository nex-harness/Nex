package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/store"
)

// MemoryStore abstracts persistent global/project memory storage for memory_* tools.
type MemoryStore interface {
	ListMemories(ctx context.Context, workspacePath string) ([]store.MemoryRecord, error)
	GetMemory(ctx context.Context, id string) (*store.MemoryRecord, error)
	SearchMemories(ctx context.Context, workspacePath, query string, limit int) ([]store.MemoryRecord, error)
	UpsertMemory(ctx context.Context, rec store.MemoryRecord) (store.MemoryRecord, error)
	DeleteMemory(ctx context.Context, id string) error
}

// memoryLifecycleStore is an optional extension implemented by *store.Store and runnerMemoryStore
// supporting supersede chains, explicit hit/reheat feedback, and soft-archival deletion.
type memoryLifecycleStore interface {
	UpsertMemoryAndSupersede(ctx context.Context, rec store.MemoryRecord, supersededID, reason string) (store.MemoryRecord, *store.MemoryRecord, error)
	RecordMemoryHit(ctx context.Context, id string, now int64) (*store.MemoryRecord, bool, error)
	SoftDeleteMemory(ctx context.Context, id string, hardTombstone bool) (bool, error)
}

var secretTokenPatterns = []*regexp.Regexp{
	regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
	regexp.MustCompile(`\bsk-(?:proj-|ant-)?[A-Za-z0-9_-]{20,}\b`),
	regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{24,}\b`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{24,}\b`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{16,}\b`),
}

// ContainsSecretLikeMaterial detects API keys, tokens, or private keys that must never be persisted to memory.
func ContainsSecretLikeMaterial(text string) bool {
	for _, re := range secretTokenPatterns {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

// memoryVisibleInWorkspace checks whether a memory record belongs to global scope or the active project.
func memoryVisibleInWorkspace(m *store.MemoryRecord, workspacePath string) bool {
	if m == nil {
		return false
	}
	ws := strings.TrimSpace(workspacePath)
	if ws == "" || m.Scope == "global" {
		return true
	}
	pk := store.ResolveProjectKey(ws)
	normPath := store.NormalizePathProjectKey(ws)
	if m.ProjectKey != "" && (m.ProjectKey == pk || m.ProjectKey == normPath) {
		return true
	}
	return m.WorkspacePath != "" && m.WorkspacePath == ws
}

func truncatePreviewRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes]) + "…"
}

type memorySaveTool struct {
	st            MemoryStore
	workspacePath string
}

// NewMemorySaveTool creates the `memory_save` tool for persisting durable user preferences or project facts.
func NewMemorySaveTool(st MemoryStore, workspacePath string) Tool {
	return &memorySaveTool{st: st, workspacePath: workspacePath}
}

func (t *memorySaveTool) Name() string                  { return "memory_save" }
func (t *memorySaveTool) Category() string              { return "system" }
func (t *memorySaveTool) IsReadOnly(json.RawMessage) bool { return true }

// Writes the memory store; keep saves serialized so same-title upserts stay deterministic.
func (t *memorySaveTool) ParallelSafe() bool { return false }

func (t *memorySaveTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{
		Name:     "memory_save",
		Category: "system",
		Description: "Save or update a high-signal, durable long-term memory that will be automatically recalled in future sessions. " +
			"ONLY save: explicit user preferences/corrections, stable cross-session conventions, external deployment/workflow constraints not obvious from code, or time-bounded rules (with `ttl_days`). " +
			"NEVER save: ephemeral machine/env-var/config snapshots (e.g. missing env vars, local config JSON state, or currently selected UI provider/model settings), " +
			"generated internal resource/provider IDs, one-off debugging or grep/bundle investigation notes, code details trivially verifiable from the repo, or secrets/API keys/passwords. " +
			"Supports optional `anchors` (relative file paths for staleness detection), `ttl_days`, `pinned` (exempt from decay), and `supersede_id` (replaces an obsolete memory).",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"id": {
					"type": "string",
					"description": "Optional existing memory ID to update."
				},
				"scope": {
					"type": "string",
					"enum": ["global", "project"],
					"description": "Use 'global' for cross-project user preferences, or 'project' for repository-specific facts."
				},
				"category": {
					"type": "string",
					"enum": ["preference", "architecture", "convention", "fact"],
					"description": "Memory category."
				},
				"title": {
					"type": "string",
					"description": "Short descriptive title."
				},
				"content": {
					"type": "string",
					"description": "Concise, self-contained memory content."
				},
				"pinned": {
					"type": "boolean",
					"description": "Optional: pin critical preferences/rules so they never decay."
				},
				"anchors": {
					"type": "array",
					"items": { "type": "string" },
					"description": "Optional relative file/config paths (e.g. [\"Makefile\", \"pkg/store/schema.go\"]) used to detect when this fact becomes stale."
				},
				"ttl_days": {
					"type": "integer",
					"minimum": 1,
					"description": "Optional expiration in days for time-bounded facts (e.g. a temporary release freeze)."
				},
				"supersede_id": {
					"type": "string",
					"description": "Optional older memory ID that this new memory replaces/contradicts."
				}
			},
			"required": ["title", "content"]
		}`),
	}
}

func (t *memorySaveTool) Execute(ctx context.Context, _ string, rawArgs json.RawMessage, _ UpdateFunc) (Result, error) {
	if t.st == nil {
		return Result{Output: "memory store unavailable", IsError: true}, nil
	}
	var args struct {
		ID          string   `json:"id"`
		Scope       string   `json:"scope"`
		Category    string   `json:"category"`
		Title       string   `json:"title"`
		Content     string   `json:"content"`
		Pinned      bool     `json:"pinned"`
		Anchors     []string `json:"anchors"`
		TTLDays     int      `json:"ttl_days"`
		SupersedeID string   `json:"supersede_id"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return Result{Output: "invalid memory_save arguments: " + err.Error(), IsError: true}, nil
	}
	title := strings.TrimSpace(args.Title)
	content := strings.TrimSpace(args.Content)
	if title == "" || content == "" {
		return Result{Output: "title and content are required", IsError: true}, nil
	}
	if ContainsSecretLikeMaterial(title) || ContainsSecretLikeMaterial(content) {
		return Result{
			Output:  "refused to save memory: content appears to contain a secret, API key, or private key",
			IsError: true,
		}, nil
	}
	scope := strings.TrimSpace(args.Scope)
	if scope != "global" && scope != "project" {
		scope = "project"
	}
	ws := ""
	pk := ""
	if scope == "project" {
		ws = t.workspacePath
		pk = store.ResolveProjectKey(ws)
	}
	cat := strings.TrimSpace(args.Category)
	if cat == "" {
		cat = "fact"
	}
	nowMs := time.Now().UnixMilli()
	var ttlExpires int64
	if args.TTLDays > 0 {
		ttlExpires = nowMs + int64(args.TTLDays)*int64(24*time.Hour/time.Millisecond)
	}

	rec := store.MemoryRecord{
		ID:               strings.TrimSpace(args.ID),
		Scope:            scope,
		WorkspacePath:    ws,
		ProjectKey:       pk,
		Category:         cat,
		Title:            title,
		Content:          content,
		Status:           store.MemoryStatusActive,
		Pinned:           args.Pinned,
		Source:           "agent",
		Anchors:          args.Anchors,
		TTLExpiresAt:     ttlExpires,
		LastReinforcedAt: nowMs,
		LastVerifiedAt:   nowMs,
	}

	var (
		saved store.MemoryRecord
		err   error
	)
	supID := strings.TrimSpace(args.SupersedeID)
	if supID != "" {
		if lc, ok := t.st.(memoryLifecycleStore); ok {
			saved, _, err = lc.UpsertMemoryAndSupersede(ctx, rec, supID, "contradicted")
		} else {
			saved, err = t.st.UpsertMemory(ctx, rec)
		}
	} else {
		saved, err = t.st.UpsertMemory(ctx, rec)
	}
	if err != nil {
		return Result{Output: "failed to save memory: " + err.Error(), IsError: true}, nil
	}
	msg := fmt.Sprintf("Saved %s memory [%s] (%s): %s", saved.Scope, saved.ID, saved.Category, saved.Title)
	if supID != "" {
		msg += fmt.Sprintf(" (superseded [%s])", supID)
	}
	return Result{
		Output:   msg,
		Metadata: map[string]any{"memory_id": saved.ID, "scope": saved.Scope},
	}, nil
}

type memoryListTool struct {
	st            MemoryStore
	workspacePath string
}

// NewMemoryListTool creates the `memory_list` tool returning a bounded compact index of memories.
func NewMemoryListTool(st MemoryStore, workspacePath string) Tool {
	return &memoryListTool{st: st, workspacePath: workspacePath}
}

func (t *memoryListTool) Name() string                  { return "memory_list" }
func (t *memoryListTool) Category() string              { return "system" }
func (t *memoryListTool) IsReadOnly(json.RawMessage) bool { return true }

func (t *memoryListTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{
		Name:        "memory_list",
		Category:    "system",
		Description: "List saved long-term memories (bounded compact index of IDs, scopes, categories, titles, and short previews). Pass optional query to search via FTS5 (includes dormant entries).",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"query": {
					"type": "string",
					"description": "Optional multi-term keyword filter."
				},
				"limit": {
					"type": "integer",
					"minimum": 1,
					"maximum": 50,
					"description": "Max items to return (default 30)."
				}
			}
		}`),
	}
}

func (t *memoryListTool) Execute(ctx context.Context, _ string, rawArgs json.RawMessage, _ UpdateFunc) (Result, error) {
	if t.st == nil {
		return Result{Output: "memory store unavailable", IsError: true}, nil
	}
	var args struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	_ = json.Unmarshal(rawArgs, &args)
	limit := args.Limit
	if limit <= 0 || limit > 50 {
		limit = 30
	}

	var (
		list []store.MemoryRecord
		err  error
	)
	if strings.TrimSpace(args.Query) != "" {
		list, err = t.st.SearchMemories(ctx, t.workspacePath, args.Query, limit)
	} else {
		list, err = t.st.ListMemories(ctx, t.workspacePath)
	}
	if err != nil {
		return Result{Output: "failed to list memories: " + err.Error(), IsError: true}, nil
	}
	if len(list) == 0 {
		return Result{Output: "No persistent memories saved yet."}, nil
	}
	total := len(list)
	if len(list) > limit {
		list = list[:limit]
	}
	var b strings.Builder
	for _, m := range list {
		tags := ""
		if m.Pinned {
			tags += " [pinned]"
		}
		if m.Status == store.MemoryStatusDormant {
			tags += " [dormant]"
		}
		if m.StaleReason != "" {
			tags += " [verify:" + m.StaleReason + "]"
		}
		preview := truncatePreviewRunes(m.Content, 120)
		fmt.Fprintf(&b, "- [%s] (%s/%s)%s %s: %s\n", m.ID, m.Scope, m.Category, tags, m.Title, preview)
	}
	if total > len(list) {
		fmt.Fprintf(&b, "... (%d more memories omitted; use memory_read with a query to narrow results)\n", total-len(list))
	}
	return Result{Output: strings.TrimSpace(b.String())}, nil
}

type memoryReadTool struct {
	st            MemoryStore
	workspacePath string
}

// NewMemoryReadTool creates the `memory_read` tool for progressive-disclosure on-demand recall.
func NewMemoryReadTool(st MemoryStore, workspacePath string) Tool {
	return &memoryReadTool{st: st, workspacePath: workspacePath}
}

func (t *memoryReadTool) Name() string                  { return "memory_read" }
func (t *memoryReadTool) Category() string              { return "system" }
func (t *memoryReadTool) IsReadOnly(json.RawMessage) bool { return true }

func (t *memoryReadTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{
		Name:        "memory_read",
		Category:    "system",
		Description: "Read full details of one or more long-term memories by ID (from `# Long-term memories`) or search across active and dormant memories via multi-term keyword query.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"ids": {
					"type": "array",
					"items": { "type": "string" },
					"description": "Specific memory IDs to load (e.g. [\"mem_a1b2c3d4\"])."
				},
				"query": {
					"type": "string",
					"description": "Multi-term keyword search across titles, categories, and contents (also searches dormant memories)."
				}
			}
		}`),
	}
}

func (t *memoryReadTool) Execute(ctx context.Context, _ string, rawArgs json.RawMessage, _ UpdateFunc) (Result, error) {
	if t.st == nil {
		return Result{Output: "memory store unavailable", IsError: true}, nil
	}
	var args struct {
		IDs   []string `json:"ids"`
		Query string   `json:"query"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return Result{Output: "invalid memory_read arguments: " + err.Error(), IsError: true}, nil
	}

	seen := make(map[string]bool)
	var records []store.MemoryRecord
	for _, id := range args.IDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		if m, err := t.st.GetMemory(ctx, id); err == nil && m != nil {
			if !memoryVisibleInWorkspace(m, t.workspacePath) {
				continue
			}
			seen[m.ID] = true
			records = append(records, *m)
		}
	}
	if q := strings.TrimSpace(args.Query); q != "" {
		found, err := t.st.SearchMemories(ctx, t.workspacePath, q, 20)
		if err == nil {
			for _, m := range found {
				if !seen[m.ID] {
					seen[m.ID] = true
					records = append(records, m)
				}
			}
		}
	}
	if len(records) == 0 {
		return Result{Output: "No matching memories found."}, nil
	}

	// Record genuine recall hits (and automatically reheat dormant memories).
	lc, hasLC := t.st.(memoryLifecycleStore)
	nowMs := time.Now().UnixMilli()
	var b strings.Builder
	for i := range records {
		m := records[i]
		if hasLC {
			if updated, _, hErr := lc.RecordMemoryHit(ctx, m.ID, nowMs); hErr == nil && updated != nil {
				m = *updated
			}
		}
		header := fmt.Sprintf("### [%s] %s (%s/%s)", m.ID, m.Title, m.Scope, m.Category)
		if m.StaleReason != "" {
			header += " [verify:" + m.StaleReason + "]"
		}
		fmt.Fprintf(&b, "%s\n%s\n", header, m.Content)
		if len(m.Anchors) > 0 {
			fmt.Fprintf(&b, "_Anchors: %s_\n", strings.Join(m.Anchors, ", "))
		}
		b.WriteByte('\n')
	}
	return Result{Output: strings.TrimSpace(b.String())}, nil
}

type memoryDeleteTool struct {
	st            MemoryStore
	workspacePath string
}

// NewMemoryDeleteTool creates the `memory_delete` tool to archive or remove obsolete or incorrect memories.
func NewMemoryDeleteTool(st MemoryStore) Tool {
	return &memoryDeleteTool{st: st}
}

// NewMemoryDeleteToolScoped creates a workspace-scoped `memory_delete` tool that prevents deleting unrelated project memories.
func NewMemoryDeleteToolScoped(st MemoryStore, workspacePath string) Tool {
	return &memoryDeleteTool{st: st, workspacePath: workspacePath}
}

func (t *memoryDeleteTool) Name() string                  { return "memory_delete" }
func (t *memoryDeleteTool) Category() string              { return "system" }
func (t *memoryDeleteTool) IsReadOnly(json.RawMessage) bool { return true }

// Mutates the memory store; keep deletes serialized with other memory writes.
func (t *memoryDeleteTool) ParallelSafe() bool { return false }

func (t *memoryDeleteTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{
		Name:        "memory_delete",
		Category:    "system",
		Description: "Archive (soft-delete) or permanently remove an obsolete, duplicate, or incorrect long-term memory by its ID.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"id": {
					"type": "string",
					"description": "Memory ID to remove (e.g. mem_a1b2c3d4)."
				},
				"hard": {
					"type": "boolean",
					"description": "Optional: permanently delete instead of archiving (default false)."
				}
			},
			"required": ["id"]
		}`),
	}
}

func (t *memoryDeleteTool) Execute(ctx context.Context, _ string, rawArgs json.RawMessage, _ UpdateFunc) (Result, error) {
	if t.st == nil {
		return Result{Output: "memory store unavailable", IsError: true}, nil
	}
	var args struct {
		ID   string `json:"id"`
		Hard bool   `json:"hard"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return Result{Output: "invalid memory_delete arguments: " + err.Error(), IsError: true}, nil
	}
	id := strings.TrimSpace(args.ID)
	if id == "" {
		return Result{Output: "id is required", IsError: true}, nil
	}
	if t.workspacePath != "" {
		m, gErr := t.st.GetMemory(ctx, id)
		if gErr != nil || m == nil {
			return Result{Output: fmt.Sprintf("memory [%s] not found", id), IsError: true}, nil
		}
		if !memoryVisibleInWorkspace(m, t.workspacePath) {
			return Result{Output: fmt.Sprintf("refused: memory [%s] belongs to another project", id), IsError: true}, nil
		}
	}
	if lc, ok := t.st.(memoryLifecycleStore); ok {
		existed, err := lc.SoftDeleteMemory(ctx, id, args.Hard)
		if err != nil {
			return Result{Output: "failed to delete memory: " + err.Error(), IsError: true}, nil
		}
		if !existed {
			return Result{Output: fmt.Sprintf("memory [%s] not found", id), IsError: true}, nil
		}
		if args.Hard {
			return Result{Output: fmt.Sprintf("Deleted memory [%s].", id)}, nil
		}
		return Result{Output: fmt.Sprintf("Archived memory [%s].", id)}, nil
	}
	if err := t.st.DeleteMemory(ctx, id); err != nil {
		return Result{Output: "failed to delete memory: " + err.Error(), IsError: true}, nil
	}
	return Result{Output: fmt.Sprintf("Deleted memory [%s].", id)}, nil
}
