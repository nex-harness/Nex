package store

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"math"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
)

// Memory lifecycle statuses.
const (
	MemoryStatusActive     = "active"
	MemoryStatusDormant    = "dormant"
	MemoryStatusArchived   = "archived"
	MemoryStatusSuperseded = "superseded"
	MemoryStatusDeleted    = "deleted" // Tombstone for incremental multi-runner sync
)

// MemoryRecord represents a persistent long-term user preference or project fact recalled across sessions.
type MemoryRecord struct {
	ID               string   `json:"id"`
	Scope            string   `json:"scope"` // "global" | "project"
	WorkspacePath    string   `json:"workspace_path,omitempty"`
	ProjectKey       string   `json:"project_key,omitempty"`
	Category         string   `json:"category"` // "preference" | "architecture" | "convention" | "fact"
	Title            string   `json:"title"`
	Content          string   `json:"content"`
	Status           string   `json:"status"`                       // "active" | "dormant" | "archived" | "superseded" | "deleted"
	Pinned           bool     `json:"pinned,omitempty"`             // Exempt from automatic decay/archival
	Source           string   `json:"source,omitempty"`             // "user" | "agent" | "auto" | "dream"
	SourceSessionID  string   `json:"source_session_id,omitempty"`  // Originating session ID when known
	Anchors          []string `json:"anchors,omitempty"`            // Optional relative file/config paths anchored to this memory
	TTLExpiresAt     int64    `json:"ttl_expires_at,omitempty"`     // Unix ms; 0 = no fixed expiration
	ExposureCount    int      `json:"exposure_count,omitempty"`     // Number of sessions where shown in prompt index
	HitCount         int      `json:"hit_count,omitempty"`          // Number of explicit memory_read / recall hits
	ReinforceCount   int      `json:"reinforce_count,omitempty"`    // Number of explicit confirmations / reinforcements
	LastHitAt        int64    `json:"last_hit_at,omitempty"`        // Unix ms
	LastReinforcedAt int64    `json:"last_reinforced_at,omitempty"` // Unix ms
	LastVerifiedAt   int64    `json:"last_verified_at,omitempty"`   // Unix ms
	SupersededBy     string   `json:"superseded_by,omitempty"`      // Newer memory ID that replaced this one
	StaleReason      string   `json:"stale_reason,omitempty"`       // "anchor_missing" | "anchor_changed" | "low_utility" | "expired" | "contradicted"
	Revision         int64    `json:"revision"`                     // Monotonic store revision for optimistic concurrency & delta sync
	DeletedAt        int64    `json:"deleted_at,omitempty"`         // Tombstone timestamp (Unix ms)
	CreatedAt        int64    `json:"created_at"`
	UpdatedAt        int64    `json:"updated_at"`
}

// MemoryListFilter controls filtered queries against the memories table.
type MemoryListFilter struct {
	WorkspacePath   string
	ProjectKey      string
	Scope           string   // "" | "global" | "project"
	Statuses        []string // Empty defaults to active only when IncludeAllStatuses is false
	IncludeAll      bool     // Include active, dormant, archived, superseded (still excludes deleted tombstones)
	IncludeDeleted  bool     // Include deleted tombstones
	Limit           int
}

// MemoryFTSHit pairs a MemoryRecord with its normalized lexical relevance score from SQLite FTS5.
type MemoryFTSHit struct {
	Record       MemoryRecord
	LexicalScore float64
}

// MemoryConsolidationLog records an automated or manual Dream consolidation batch for audit and one-click undo.
type MemoryConsolidationLog struct {
	ID             string `json:"id"`
	ScopeKey       string `json:"scope_key"`
	TriggerSource  string `json:"trigger_source"` // "auto" | "manual"
	Summary        string `json:"summary"`
	OpsJSON        string `json:"ops_json"`
	SnapshotBefore string `json:"snapshot_before"`
	RevertedAt     int64  `json:"reverted_at,omitempty"`
	CreatedAt      int64  `json:"created_at"`
}

// MemorySyncOutboxItem queues an offline Runner memory mutation until reconnection.
type MemorySyncOutboxItem struct {
	ID        int64  `json:"id"`
	MemoryID  string `json:"memory_id"`
	Action    string `json:"action"` // "upsert" | "delete" | "feedback"
	Payload   string `json:"payload"`
	CreatedAt int64  `json:"created_at"`
}

// MemoryEmbeddingRecord stores an optional vector embedding for future HybridRetriever plug-ins.
type MemoryEmbeddingRecord struct {
	MemoryID   string
	ModelKey   string
	Dims       int
	Vector     []float32
	ContentSHA string
	UpdatedAt  int64
}

const memoryColumnsSQL = `id, scope, workspace_path, project_key, category, title, content,
	status, pinned, source, source_session_id, anchors_json, ttl_expires_at,
	exposure_count, hit_count, reinforce_count, last_hit_at, last_reinforced_at, last_verified_at,
	superseded_by, stale_reason, revision, deleted_at, created_at, updated_at`

func scanMemoryRow(scanner interface{ Scan(dest ...any) error }) (MemoryRecord, error) {
	var (
		m           MemoryRecord
		pinnedInt   int
		anchorsJSON string
	)
	err := scanner.Scan(
		&m.ID, &m.Scope, &m.WorkspacePath, &m.ProjectKey, &m.Category, &m.Title, &m.Content,
		&m.Status, &pinnedInt, &m.Source, &m.SourceSessionID, &anchorsJSON, &m.TTLExpiresAt,
		&m.ExposureCount, &m.HitCount, &m.ReinforceCount, &m.LastHitAt, &m.LastReinforcedAt, &m.LastVerifiedAt,
		&m.SupersededBy, &m.StaleReason, &m.Revision, &m.DeletedAt, &m.CreatedAt, &m.UpdatedAt,
	)
	if err != nil {
		return m, err
	}
	m.Pinned = pinnedInt != 0
	if m.Status == "" {
		m.Status = MemoryStatusActive
	}
	if strings.TrimSpace(anchorsJSON) != "" && anchorsJSON != "[]" {
		var anchors []string
		if json.Unmarshal([]byte(anchorsJSON), &anchors) == nil && len(anchors) > 0 {
			m.Anchors = cleanAnchors(anchors)
		}
	}
	return m, nil
}

func cleanAnchors(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, a := range in {
		a = strings.TrimSpace(a)
		if a == "" || seen[a] {
			continue
		}
		seen[a] = true
		out = append(out, a)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func encodeAnchorsJSON(anchors []string) string {
	cleaned := cleanAnchors(anchors)
	if len(cleaned) == 0 {
		return "[]"
	}
	b, err := json.Marshal(cleaned)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func normalizeMemoryStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case MemoryStatusActive, MemoryStatusDormant, MemoryStatusArchived, MemoryStatusSuperseded, MemoryStatusDeleted:
		return strings.ToLower(strings.TrimSpace(status))
	default:
		return MemoryStatusActive
	}
}

func normalizeMemoryRecord(rec MemoryRecord, now int64) MemoryRecord {
	rec.ID = strings.TrimSpace(rec.ID)
	if rec.ID == "" {
		rec.ID = "mem_" + uuid.NewString()[:8]
	}
	rec.Scope = strings.TrimSpace(rec.Scope)
	if rec.Scope != "global" && rec.Scope != "project" {
		rec.Scope = "project"
	}
	rec.WorkspacePath = strings.TrimSpace(rec.WorkspacePath)
	rec.ProjectKey = strings.TrimSpace(rec.ProjectKey)
	if rec.Scope == "global" {
		rec.WorkspacePath = ""
		rec.ProjectKey = ""
	} else {
		if rec.ProjectKey == "" && rec.WorkspacePath != "" {
			rec.ProjectKey = ResolveProjectKey(rec.WorkspacePath)
		}
	}
	rec.Category = strings.TrimSpace(rec.Category)
	if rec.Category == "" {
		rec.Category = "fact"
	}
	rec.Title = strings.TrimSpace(rec.Title)
	rec.Content = strings.TrimSpace(rec.Content)
	rec.Status = normalizeMemoryStatus(rec.Status)
	rec.Source = strings.TrimSpace(rec.Source)
	if rec.Source == "" {
		rec.Source = "user"
	}
	rec.SourceSessionID = strings.TrimSpace(rec.SourceSessionID)
	rec.Anchors = cleanAnchors(rec.Anchors)
	rec.SupersededBy = strings.TrimSpace(rec.SupersededBy)
	rec.StaleReason = strings.TrimSpace(rec.StaleReason)
	if rec.CreatedAt == 0 {
		rec.CreatedAt = now
	}
	if rec.UpdatedAt == 0 {
		rec.UpdatedAt = now
	}
	return rec
}

func nextMemoryRevisionTx(ctx context.Context, tx *sql.Tx) (int64, error) {
	var maxRev int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision), 0) FROM memories`).Scan(&maxRev); err != nil {
		return 0, err
	}
	var seqVal int64
	var raw string
	if err := tx.QueryRowContext(ctx, `SELECT value FROM kv_settings WHERE key = 'memory_revision_seq'`).Scan(&raw); err == nil {
		_ = json.Unmarshal([]byte(raw), &seqVal)
	}
	next := maxRev + 1
	if seqVal >= next {
		next = seqVal + 1
	}
	if b, err := json.Marshal(next); err == nil {
		_, _ = tx.ExecContext(ctx, `INSERT INTO kv_settings(key, value) VALUES ('memory_revision_seq', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, string(b))
	}
	return next, nil
}

// BuildMemorySearchTokens produces an FTS5-friendly token string combining original words
// with CJK character unigrams and bigrams so multi-term Chinese and English queries match reliably.
func BuildMemorySearchTokens(title, content, category string) string {
	combined := strings.TrimSpace(title + " " + category + " " + content)
	if combined == "" {
		return ""
	}
	var b strings.Builder
	var cjkRun []rune
	flushCJK := func() {
		if len(cjkRun) == 0 {
			return
		}
		for i := 0; i < len(cjkRun); i++ {
			b.WriteRune(' ')
			b.WriteRune(cjkRun[i])
			if i+1 < len(cjkRun) {
				b.WriteRune(' ')
				b.WriteRune(cjkRun[i])
				b.WriteRune(cjkRun[i+1])
			}
		}
		cjkRun = cjkRun[:0]
	}
	for _, r := range combined {
		if isCJKRune(r) {
			cjkRun = append(cjkRun, r)
		} else {
			flushCJK()
			if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' {
				b.WriteRune(unicode.ToLower(r))
			} else {
				b.WriteRune(' ')
			}
		}
	}
	flushCJK()
	return strings.TrimSpace(b.String())
}

func isCJKRune(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r)
}

// buildFTSQueryTokens converts a user search query into safe, quoted FTS5 terms.
func buildFTSQueryTokens(query string) []string {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil
	}
	seen := make(map[string]bool)
	var terms []string
	addTerm := func(t string) {
		t = strings.TrimSpace(strings.ToLower(t))
		if t == "" || seen[t] {
			return
		}
		seen[t] = true
		terms = append(terms, t)
	}
	var latinBuf []rune
	var cjkRun []rune
	flushLatin := func() {
		if len(latinBuf) > 0 {
			addTerm(string(latinBuf))
			latinBuf = latinBuf[:0]
		}
	}
	flushCJK := func() {
		if len(cjkRun) == 0 {
			return
		}
		if len(cjkRun) == 1 {
			addTerm(string(cjkRun))
		} else {
			for i := 0; i+1 < len(cjkRun); i++ {
				addTerm(string(cjkRun[i : i+2]))
			}
		}
		cjkRun = cjkRun[:0]
	}
	for _, r := range q {
		if isCJKRune(r) {
			flushLatin()
			cjkRun = append(cjkRun, r)
		} else if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			flushCJK()
			latinBuf = append(latinBuf, unicode.ToLower(r))
		} else {
			flushLatin()
			flushCJK()
		}
	}
	flushLatin()
	flushCJK()
	return terms
}

func syncMemoryFTSTx(ctx context.Context, tx *sql.Tx, rec MemoryRecord) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM memories_fts WHERE memory_id = ?`, rec.ID); err != nil {
		return err
	}
	if rec.Status == MemoryStatusDeleted {
		return nil
	}
	tokens := BuildMemorySearchTokens(rec.Title, rec.Content, rec.Category)
	_, err := tx.ExecContext(ctx, `
		INSERT INTO memories_fts (memory_id, title, content, category, search_tokens)
		VALUES (?, ?, ?, ?, ?)
	`, rec.ID, rec.Title, rec.Content, rec.Category, tokens)
	return err
}

func backfillLegacyMemories(mainDB *sql.DB) {
	// 1. Backfill project_key for legacy project memories missing one.
	rows, err := mainDB.Query(`SELECT id, scope, workspace_path, project_key FROM memories WHERE scope = 'project' AND project_key = '' AND workspace_path != ''`)
	if err == nil {
		type fixItem struct {
			id  string
			key string
		}
		var fixes []fixItem
		for rows.Next() {
			var id, scope, ws, pk string
			if rows.Scan(&id, &scope, &ws, &pk) == nil && ws != "" && pk == "" {
				fixes = append(fixes, fixItem{id: id, key: NormalizePathProjectKey(ws)})
			}
		}
		_ = rows.Close()
		for _, f := range fixes {
			_, _ = mainDB.Exec(`UPDATE memories SET project_key = ? WHERE id = ?`, f.key, f.id)
		}
	}

	// 2. Backfill FTS5 index if memories exist but memories_fts is empty.
	var memCount, ftsCount int
	_ = mainDB.QueryRow(`SELECT COUNT(*) FROM memories WHERE status != 'deleted'`).Scan(&memCount)
	_ = mainDB.QueryRow(`SELECT COUNT(*) FROM memories_fts`).Scan(&ftsCount)
	if memCount > 0 && ftsCount == 0 {
		mRows, rErr := mainDB.Query(`SELECT id, title, content, category FROM memories WHERE status != 'deleted'`)
		if rErr == nil {
			type ftsRow struct{ id, title, content, cat string }
			var list []ftsRow
			for mRows.Next() {
				var item ftsRow
				if mRows.Scan(&item.id, &item.title, &item.content, &item.cat) == nil {
					list = append(list, item)
				}
			}
			_ = mRows.Close()
			for _, item := range list {
				tokens := BuildMemorySearchTokens(item.title, item.content, item.cat)
				_, _ = mainDB.Exec(`INSERT INTO memories_fts(memory_id, title, content, category, search_tokens) VALUES (?, ?, ?, ?, ?)`,
					item.id, item.title, item.content, item.cat, tokens)
			}
		}
	}
}

func upsertMemoryTx(ctx context.Context, tx *sql.Tx, rec MemoryRecord, now int64, preserveCounters bool) (MemoryRecord, error) {
	rec = normalizeMemoryRecord(rec, now)
	if preserveCounters {
		row := tx.QueryRowContext(ctx, `SELECT `+memoryColumnsSQL+` FROM memories WHERE id = ?`, rec.ID)
		if existing, err := scanMemoryRow(row); err == nil {
			if rec.CreatedAt == now && existing.CreatedAt > 0 {
				rec.CreatedAt = existing.CreatedAt
			}
			if rec.ExposureCount == 0 && existing.ExposureCount > 0 {
				rec.ExposureCount = existing.ExposureCount
			}
			if rec.HitCount == 0 && existing.HitCount > 0 {
				rec.HitCount = existing.HitCount
			}
			if rec.ReinforceCount == 0 && existing.ReinforceCount > 0 {
				rec.ReinforceCount = existing.ReinforceCount
			}
			if rec.LastHitAt == 0 && existing.LastHitAt > 0 {
				rec.LastHitAt = existing.LastHitAt
			}
			if rec.LastReinforcedAt == 0 && existing.LastReinforcedAt > 0 {
				rec.LastReinforcedAt = existing.LastReinforcedAt
			}
			if rec.LastVerifiedAt == 0 && existing.LastVerifiedAt > 0 {
				rec.LastVerifiedAt = existing.LastVerifiedAt
			}
			// Preserve existing project_key if caller edited a project memory without passing a new one.
			if rec.Scope == "project" && rec.ProjectKey == "" && existing.ProjectKey != "" {
				rec.ProjectKey = existing.ProjectKey
			}
			if rec.Scope == "project" && rec.WorkspacePath == "" && existing.WorkspacePath != "" {
				rec.WorkspacePath = existing.WorkspacePath
			}
			// Editing an active/dormant memory counts as reinforcement.
			if rec.Status == MemoryStatusActive {
				rec.LastReinforcedAt = now
			}
		}
	}
	rev, err := nextMemoryRevisionTx(ctx, tx)
	if err != nil {
		return rec, err
	}
	rec.Revision = rev
	rec.UpdatedAt = now
	if rec.Status == MemoryStatusDeleted && rec.DeletedAt == 0 {
		rec.DeletedAt = now
	}
	pinnedInt := 0
	if rec.Pinned {
		pinnedInt = 1
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO memories (
			id, scope, workspace_path, project_key, category, title, content,
			status, pinned, source, source_session_id, anchors_json, ttl_expires_at,
			exposure_count, hit_count, reinforce_count, last_hit_at, last_reinforced_at, last_verified_at,
			superseded_by, stale_reason, revision, deleted_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			scope = excluded.scope,
			workspace_path = excluded.workspace_path,
			project_key = excluded.project_key,
			category = excluded.category,
			title = excluded.title,
			content = excluded.content,
			status = excluded.status,
			pinned = excluded.pinned,
			source = excluded.source,
			source_session_id = excluded.source_session_id,
			anchors_json = excluded.anchors_json,
			ttl_expires_at = excluded.ttl_expires_at,
			exposure_count = excluded.exposure_count,
			hit_count = excluded.hit_count,
			reinforce_count = excluded.reinforce_count,
			last_hit_at = excluded.last_hit_at,
			last_reinforced_at = excluded.last_reinforced_at,
			last_verified_at = excluded.last_verified_at,
			superseded_by = excluded.superseded_by,
			stale_reason = excluded.stale_reason,
			revision = excluded.revision,
			deleted_at = excluded.deleted_at,
			updated_at = excluded.updated_at
	`,
		rec.ID, rec.Scope, rec.WorkspacePath, rec.ProjectKey, rec.Category, rec.Title, rec.Content,
		rec.Status, pinnedInt, rec.Source, rec.SourceSessionID, encodeAnchorsJSON(rec.Anchors), rec.TTLExpiresAt,
		rec.ExposureCount, rec.HitCount, rec.ReinforceCount, rec.LastHitAt, rec.LastReinforcedAt, rec.LastVerifiedAt,
		rec.SupersededBy, rec.StaleReason, rec.Revision, rec.DeletedAt, rec.CreatedAt, rec.UpdatedAt,
	)
	if err != nil {
		return rec, err
	}
	if err := syncMemoryFTSTx(ctx, tx, rec); err != nil {
		return rec, err
	}
	return rec, nil
}

// UpsertMemory inserts or updates a persistent memory record and updates its FTS5 index and revision.
func (s *Store) UpsertMemory(ctx context.Context, rec MemoryRecord) (MemoryRecord, error) {
	now := time.Now().UnixMilli()
	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return rec, err
	}
	defer func() { _ = tx.Rollback() }()
	saved, err := upsertMemoryTx(ctx, tx, rec, now, true)
	if err != nil {
		return saved, err
	}
	if err := tx.Commit(); err != nil {
		return saved, err
	}
	return saved, nil
}

// UpsertMemoryAndSupersede saves a new/updated memory and atomically marks supersededID as superseded.
func (s *Store) UpsertMemoryAndSupersede(ctx context.Context, rec MemoryRecord, supersededID, reason string) (MemoryRecord, *MemoryRecord, error) {
	now := time.Now().UnixMilli()
	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return rec, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	saved, err := upsertMemoryTx(ctx, tx, rec, now, true)
	if err != nil {
		return saved, nil, err
	}
	var oldUpdated *MemoryRecord
	supID := strings.TrimSpace(supersededID)
	if supID != "" && supID != saved.ID {
		row := tx.QueryRowContext(ctx, `SELECT `+memoryColumnsSQL+` FROM memories WHERE id = ?`, supID)
		if old, gErr := scanMemoryRow(row); gErr == nil && old.Status != MemoryStatusDeleted {
			old.Status = MemoryStatusSuperseded
			old.SupersededBy = saved.ID
			if strings.TrimSpace(reason) != "" {
				old.StaleReason = strings.TrimSpace(reason)
			} else if old.StaleReason == "" {
				old.StaleReason = "contradicted"
			}
			upd, uErr := upsertMemoryTx(ctx, tx, old, now, false)
			if uErr != nil {
				return saved, nil, uErr
			}
			oldUpdated = &upd
		}
	}
	if err := tx.Commit(); err != nil {
		return saved, nil, err
	}
	return saved, oldUpdated, nil
}

// ListMemories returns all active memories (when workspacePath == "") or global + project-matching active memories.
// Project matching resolves portable Git/path project keys while preserving backward-compatible path matching.
func (s *Store) ListMemories(ctx context.Context, workspacePath string) ([]MemoryRecord, error) {
	ws := strings.TrimSpace(workspacePath)
	filter := MemoryListFilter{
		WorkspacePath: ws,
		Statuses:      []string{MemoryStatusActive},
	}
	if ws != "" {
		filter.ProjectKey = ResolveProjectKey(ws)
	}
	return s.ListMemoriesFiltered(ctx, filter)
}

// ListMemoriesFiltered queries memories with status, scope, and project-key filtering.
func (s *Store) ListMemoriesFiltered(ctx context.Context, f MemoryListFilter) ([]MemoryRecord, error) {
	var (
		clauses []string
		args    []any
	)

	// Status filter
	if !f.IncludeDeleted {
		clauses = append(clauses, `status != 'deleted'`)
	}
	if !f.IncludeAll && len(f.Statuses) > 0 {
		ph := make([]string, 0, len(f.Statuses))
		for _, st := range f.Statuses {
			ph = append(ph, "?")
			args = append(args, normalizeMemoryStatus(st))
		}
		clauses = append(clauses, `status IN (`+strings.Join(ph, ",")+`)`)
	}

	// Scope & Project filter
	ws := strings.TrimSpace(f.WorkspacePath)
	pk := strings.TrimSpace(f.ProjectKey)
	if pk == "" && ws != "" {
		pk = ResolveProjectKey(ws)
	}
	normPathKey := ""
	if ws != "" {
		normPathKey = NormalizePathProjectKey(ws)
	}

	switch strings.TrimSpace(f.Scope) {
	case "global":
		clauses = append(clauses, `scope = 'global'`)
	case "project":
		clauses = append(clauses, `scope = 'project'`)
		if pk != "" || ws != "" {
			var sub []string
			if pk != "" {
				sub = append(sub, `project_key = ?`)
				args = append(args, pk)
			}
			if normPathKey != "" && normPathKey != pk {
				sub = append(sub, `project_key = ?`)
				args = append(args, normPathKey)
			}
			if ws != "" {
				sub = append(sub, `workspace_path = ?`)
				args = append(args, ws)
			}
			clauses = append(clauses, `(`+strings.Join(sub, " OR ")+`)`)
		}
	default:
		if pk != "" || ws != "" {
			var projMatch []string
			if pk != "" {
				projMatch = append(projMatch, `project_key = ?`)
				args = append(args, pk)
			}
			if normPathKey != "" && normPathKey != pk {
				projMatch = append(projMatch, `project_key = ?`)
				args = append(args, normPathKey)
			}
			if ws != "" {
				projMatch = append(projMatch, `workspace_path = ?`)
				args = append(args, ws)
			}
			clauses = append(clauses, `(scope = 'global' OR (scope = 'project' AND (`+strings.Join(projMatch, " OR ")+`)))`)
		}
	}

	query := `SELECT ` + memoryColumnsSQL + ` FROM memories`
	if len(clauses) > 0 {
		query += ` WHERE ` + strings.Join(clauses, " AND ")
	}
	if pk != "" || ws != "" {
		query += ` ORDER BY pinned DESC, scope ASC, updated_at DESC`
	} else {
		query += ` ORDER BY pinned DESC, updated_at DESC`
	}
	if f.Limit > 0 {
		query += ` LIMIT ?`
		args = append(args, f.Limit)
	}

	rows, err := s.mainDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]MemoryRecord, 0)
	for rows.Next() {
		m, err := scanMemoryRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// DeleteMemory marks a persistent memory as deleted (tombstone) and removes it from FTS5.
func (s *Store) DeleteMemory(ctx context.Context, id string) error {
	_, err := s.SoftDeleteMemory(ctx, id, true)
	return err
}

// SoftDeleteMemory transitions a memory to archived (default) or deleted tombstone, returning whether the ID existed.
func (s *Store) SoftDeleteMemory(ctx context.Context, id string, hardTombstone bool) (bool, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return false, nil
	}
	now := time.Now().UnixMilli()
	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	row := tx.QueryRowContext(ctx, `SELECT `+memoryColumnsSQL+` FROM memories WHERE id = ?`, id)
	existing, err := scanMemoryRow(row)
	if err != nil {
		if err == sql.ErrNoRows {
			return false, nil
		}
		return false, err
	}
	if existing.Status == MemoryStatusDeleted {
		return false, nil
	}
	if hardTombstone {
		existing.Status = MemoryStatusDeleted
		existing.DeletedAt = now
	} else {
		existing.Status = MemoryStatusArchived
		if existing.StaleReason == "" {
			existing.StaleReason = "deleted_by_user"
		}
	}
	if _, err := upsertMemoryTx(ctx, tx, existing, now, false); err != nil {
		return false, err
	}
	if hardTombstone {
		_, _ = tx.ExecContext(ctx, `DELETE FROM memory_embeddings WHERE memory_id = ?`, id)
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// GetMemory fetches a single persistent memory by ID (excluding deleted tombstones).
func (s *Store) GetMemory(ctx context.Context, id string) (*MemoryRecord, error) {
	row := s.mainDB.QueryRowContext(ctx, `
		SELECT `+memoryColumnsSQL+`
		FROM memories WHERE id = ? AND status != 'deleted'
	`, strings.TrimSpace(id))
	m, err := scanMemoryRow(row)
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// GetMemoryRaw fetches a single memory by ID including deleted tombstones (used for sync/undo).
func (s *Store) GetMemoryRaw(ctx context.Context, id string) (*MemoryRecord, error) {
	row := s.mainDB.QueryRowContext(ctx, `
		SELECT `+memoryColumnsSQL+`
		FROM memories WHERE id = ?
	`, strings.TrimSpace(id))
	m, err := scanMemoryRow(row)
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// SearchMemoriesFTS queries memories using SQLite FTS5 with multi-term tokenization and BM25 ranking.
func (s *Store) SearchMemoriesFTS(ctx context.Context, workspacePath, projectKey, query string, statuses []string, limit int) ([]MemoryFTSHit, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	if len(statuses) == 0 {
		statuses = []string{MemoryStatusActive, MemoryStatusDormant}
	}
	terms := buildFTSQueryTokens(query)
	if len(terms) == 0 {
		list, err := s.ListMemoriesFiltered(ctx, MemoryListFilter{
			WorkspacePath: workspacePath,
			ProjectKey:    projectKey,
			Statuses:      statuses,
			Limit:         limit,
		})
		if err != nil {
			return nil, err
		}
		hits := make([]MemoryFTSHit, 0, len(list))
		for _, m := range list {
			hits = append(hits, MemoryFTSHit{Record: m, LexicalScore: 0.5})
		}
		return hits, nil
	}

	// Build OR query across tokenized terms so multi-word queries like "go cgo" match flexibly;
	// BM25 naturally ranks documents matching more terms higher.
	quoted := make([]string, 0, len(terms))
	for _, t := range terms {
		escaped := strings.ReplaceAll(t, `"`, `""`)
		quoted = append(quoted, `"`+escaped+`"`)
	}
	ftsExpr := strings.Join(quoted, " OR ")

	var (
		clauses []string
		args    []any
	)
	args = append(args, ftsExpr)
	clauses = append(clauses, `m.status != 'deleted'`)

	ph := make([]string, 0, len(statuses))
	for _, st := range statuses {
		ph = append(ph, "?")
		args = append(args, normalizeMemoryStatus(st))
	}
	clauses = append(clauses, `m.status IN (`+strings.Join(ph, ",")+`)`)

	ws := strings.TrimSpace(workspacePath)
	pk := strings.TrimSpace(projectKey)
	if pk == "" && ws != "" {
		pk = ResolveProjectKey(ws)
	}
	normPathKey := ""
	if ws != "" {
		normPathKey = NormalizePathProjectKey(ws)
	}
	if pk != "" || ws != "" {
		var projMatch []string
		if pk != "" {
			projMatch = append(projMatch, `m.project_key = ?`)
			args = append(args, pk)
		}
		if normPathKey != "" && normPathKey != pk {
			projMatch = append(projMatch, `m.project_key = ?`)
			args = append(args, normPathKey)
		}
		if ws != "" {
			projMatch = append(projMatch, `m.workspace_path = ?`)
			args = append(args, ws)
		}
		clauses = append(clauses, `(m.scope = 'global' OR (m.scope = 'project' AND (`+strings.Join(projMatch, " OR ")+`)))`)
	}

	args = append(args, limit)
	sqlStr := `
		SELECT m.id, m.scope, m.workspace_path, m.project_key, m.category, m.title, m.content,
			m.status, m.pinned, m.source, m.source_session_id, m.anchors_json, m.ttl_expires_at,
			m.exposure_count, m.hit_count, m.reinforce_count, m.last_hit_at, m.last_reinforced_at, m.last_verified_at,
			m.superseded_by, m.stale_reason, m.revision, m.deleted_at, m.created_at, m.updated_at,
			bm25(memories_fts, 3.0, 1.0, 1.5, 2.0) AS rank
		FROM memories_fts
		JOIN memories m ON m.id = memories_fts.memory_id
		WHERE memories_fts MATCH ? AND ` + strings.Join(clauses, " AND ") + `
		ORDER BY rank ASC, m.pinned DESC, m.updated_at DESC
		LIMIT ?
	`
	rows, err := s.mainDB.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	hits := make([]MemoryFTSHit, 0)
	for rows.Next() {
		var (
			m           MemoryRecord
			pinnedInt   int
			anchorsJSON string
			rank        float64
		)
		if err := rows.Scan(
			&m.ID, &m.Scope, &m.WorkspacePath, &m.ProjectKey, &m.Category, &m.Title, &m.Content,
			&m.Status, &pinnedInt, &m.Source, &m.SourceSessionID, &anchorsJSON, &m.TTLExpiresAt,
			&m.ExposureCount, &m.HitCount, &m.ReinforceCount, &m.LastHitAt, &m.LastReinforcedAt, &m.LastVerifiedAt,
			&m.SupersededBy, &m.StaleReason, &m.Revision, &m.DeletedAt, &m.CreatedAt, &m.UpdatedAt,
			&rank,
		); err != nil {
			return nil, err
		}
		m.Pinned = pinnedInt != 0
		if strings.TrimSpace(anchorsJSON) != "" && anchorsJSON != "[]" {
			var anchors []string
			if json.Unmarshal([]byte(anchorsJSON), &anchors) == nil {
				m.Anchors = cleanAnchors(anchors)
			}
		}
		// FTS5 bm25() returns negative numbers where more negative = better match.
		// Convert to (0, 1] smoothly via 1 - exp(-abs(rank)/2), blended with term coverage.
		absRank := math.Abs(rank)
		norm := 1.0 - math.Exp(-absRank/2.0)
		if norm < 0.1 {
			norm = 0.1
		}
		// Boost coverage when multiple query terms match.
		haystack := strings.ToLower(m.Title + " " + m.Category + " " + m.Content)
		matched := 0
		for _, t := range terms {
			if strings.Contains(haystack, t) {
				matched++
			}
		}
		coverage := float64(matched) / float64(len(terms))
		lexical := 0.55*norm + 0.45*coverage
		hits = append(hits, MemoryFTSHit{Record: m, LexicalScore: lexical})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Fallback: allow exact ID prefix lookup if user/agent queried by memory ID (e.g. "mem_a1b2").
	qTrim := strings.TrimSpace(query)
	if len(hits) == 0 && strings.HasPrefix(strings.ToLower(qTrim), "mem_") {
		if m, gErr := s.GetMemory(ctx, qTrim); gErr == nil && m != nil {
			hits = append(hits, MemoryFTSHit{Record: *m, LexicalScore: 1.0})
		}
	}
	return hits, nil
}

// SearchMemories returns global + project-matching memories via FTS5 (active + dormant).
func (s *Store) SearchMemories(ctx context.Context, workspacePath, query string, limit int) ([]MemoryRecord, error) {
	hits, err := s.SearchMemoriesFTS(ctx, workspacePath, "", query, []string{MemoryStatusActive, MemoryStatusDormant}, limit)
	if err != nil {
		return nil, err
	}
	out := make([]MemoryRecord, 0, len(hits))
	for _, h := range hits {
		out = append(out, h.Record)
	}
	return out, nil
}

// RecordMemoryExposures increments exposure_count for memories shown in a session's prompt index.
// Intentionally does NOT refresh last_hit_at or last_reinforced_at so unused memories can still decay.
func (s *Store) RecordMemoryExposures(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		_, _ = tx.ExecContext(ctx, `UPDATE memories SET exposure_count = exposure_count + 1 WHERE id = ? AND status = 'active'`, id)
	}
	return tx.Commit()
}

// RecordMemoryHit records an explicit recall/read hit. If the memory was dormant, it automatically
// reheats back to active and bumps revision so the reheat syncs across runners.
func (s *Store) RecordMemoryHit(ctx context.Context, id string, now int64) (*MemoryRecord, bool, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, false, nil
	}
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()
	row := tx.QueryRowContext(ctx, `SELECT `+memoryColumnsSQL+` FROM memories WHERE id = ? AND status != 'deleted'`, id)
	m, err := scanMemoryRow(row)
	if err != nil {
		return nil, false, err
	}
	reheated := false
	m.HitCount++
	m.LastHitAt = now
	if m.Status == MemoryStatusDormant {
		m.Status = MemoryStatusActive
		m.StaleReason = ""
		reheated = true
	}
	if reheated {
		rev, rErr := nextMemoryRevisionTx(ctx, tx)
		if rErr != nil {
			return nil, false, rErr
		}
		m.Revision = rev
		m.UpdatedAt = now
		_, err = tx.ExecContext(ctx, `
			UPDATE memories SET status = ?, stale_reason = ?, hit_count = ?, last_hit_at = ?, revision = ?, updated_at = ?
			WHERE id = ?
		`, m.Status, m.StaleReason, m.HitCount, m.LastHitAt, m.Revision, m.UpdatedAt, m.ID)
	} else {
		_, err = tx.ExecContext(ctx, `
			UPDATE memories SET hit_count = ?, last_hit_at = ? WHERE id = ?
		`, m.HitCount, m.LastHitAt, m.ID)
	}
	if err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return &m, reheated, nil
}

// ReinforceMemory increments reinforce_count and refreshes last_reinforced_at (and reheats dormant entries).
func (s *Store) ReinforceMemory(ctx context.Context, id string, now int64) (*MemoryRecord, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, sql.ErrNoRows
	}
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	row := tx.QueryRowContext(ctx, `SELECT `+memoryColumnsSQL+` FROM memories WHERE id = ? AND status != 'deleted'`, id)
	m, err := scanMemoryRow(row)
	if err != nil {
		return nil, err
	}
	m.ReinforceCount++
	m.LastReinforcedAt = now
	m.LastVerifiedAt = now
	if m.Status == MemoryStatusDormant {
		m.Status = MemoryStatusActive
		m.StaleReason = ""
	}
	saved, err := upsertMemoryTx(ctx, tx, m, now, false)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &saved, nil
}

// SetMemoryPinned toggles the pinned flag on a memory.
func (s *Store) SetMemoryPinned(ctx context.Context, id string, pinned bool) (*MemoryRecord, error) {
	now := time.Now().UnixMilli()
	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	row := tx.QueryRowContext(ctx, `SELECT `+memoryColumnsSQL+` FROM memories WHERE id = ? AND status != 'deleted'`, strings.TrimSpace(id))
	m, err := scanMemoryRow(row)
	if err != nil {
		return nil, err
	}
	m.Pinned = pinned
	if pinned && m.Status == MemoryStatusDormant {
		m.Status = MemoryStatusActive
		m.StaleReason = ""
	}
	saved, err := upsertMemoryTx(ctx, tx, m, now, false)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &saved, nil
}

// RestoreMemory restores a dormant, archived, or superseded memory back to active status.
func (s *Store) RestoreMemory(ctx context.Context, id string) (*MemoryRecord, error) {
	now := time.Now().UnixMilli()
	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	row := tx.QueryRowContext(ctx, `SELECT `+memoryColumnsSQL+` FROM memories WHERE id = ? AND status != 'deleted'`, strings.TrimSpace(id))
	m, err := scanMemoryRow(row)
	if err != nil {
		return nil, err
	}
	m.Status = MemoryStatusActive
	m.StaleReason = ""
	m.SupersededBy = ""
	m.LastReinforcedAt = now
	m.LastVerifiedAt = now
	m.ReinforceCount++
	saved, err := upsertMemoryTx(ctx, tx, m, now, false)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &saved, nil
}

// MarkMemoryStale updates a memory's stale_reason (e.g. anchor_missing / anchor_changed) and bumps revision.
func (s *Store) MarkMemoryStale(ctx context.Context, id, staleReason string) (*MemoryRecord, error) {
	now := time.Now().UnixMilli()
	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	row := tx.QueryRowContext(ctx, `SELECT `+memoryColumnsSQL+` FROM memories WHERE id = ? AND status != 'deleted'`, strings.TrimSpace(id))
	m, err := scanMemoryRow(row)
	if err != nil {
		return nil, err
	}
	if m.StaleReason == staleReason {
		return &m, nil
	}
	m.StaleReason = strings.TrimSpace(staleReason)
	saved, err := upsertMemoryTx(ctx, tx, m, now, false)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &saved, nil
}

// UpdateMemoryLifecycleStatus transitions a memory's status (used by the rule-based sweep) while preserving original updated_at/timestamps unless changed.
func (s *Store) UpdateMemoryLifecycleStatus(ctx context.Context, id, newStatus, staleReason string, expectedRev int64, now int64) (*MemoryRecord, bool, error) {
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()
	row := tx.QueryRowContext(ctx, `SELECT `+memoryColumnsSQL+` FROM memories WHERE id = ?`, strings.TrimSpace(id))
	m, err := scanMemoryRow(row)
	if err != nil {
		return nil, false, err
	}
	if expectedRev > 0 && m.Revision != expectedRev {
		return nil, false, nil
	}
	m.Status = normalizeMemoryStatus(newStatus)
	if staleReason != "" {
		m.StaleReason = staleReason
	}
	if m.Status == MemoryStatusDeleted && m.DeletedAt == 0 {
		m.DeletedAt = now
	}
	saved, err := upsertMemoryTx(ctx, tx, m, now, false)
	if err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return &saved, true, nil
}

// PurgeExpiredTombstones physically deletes deleted tombstones older than cutoffMs.
func (s *Store) PurgeExpiredTombstones(ctx context.Context, cutoffMs int64) (int64, error) {
	res, err := s.mainDB.ExecContext(ctx, `DELETE FROM memories WHERE status = 'deleted' AND deleted_at > 0 AND deleted_at < ?`, cutoffMs)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// GetMaxMemoryRevision returns the highest revision currently stored locally.
func (s *Store) GetMaxMemoryRevision(ctx context.Context) (int64, error) {
	var maxRev int64
	err := s.mainDB.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision), 0) FROM memories`).Scan(&maxRev)
	return maxRev, err
}

// ListMemoriesSinceRevision returns all memory records (including deleted tombstones) with revision > sinceRev.
func (s *Store) ListMemoriesSinceRevision(ctx context.Context, sinceRev int64) ([]MemoryRecord, error) {
	rows, err := s.mainDB.QueryContext(ctx, `
		SELECT `+memoryColumnsSQL+`
		FROM memories WHERE revision > ? ORDER BY revision ASC
	`, sinceRev)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]MemoryRecord, 0)
	for rows.Next() {
		m, err := scanMemoryRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ApplyMemoryDelta merges incremental memory records (including tombstones) from Server into Runner local store.
// Only records newer than local revision (or missing locally) overwrite local state.
func (s *Store) ApplyMemoryDelta(ctx context.Context, records []MemoryRecord) (int, error) {
	if len(records) == 0 {
		return 0, nil
	}
	now := time.Now().UnixMilli()
	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	applied := 0
	var maxSeenRev int64
	for _, rec := range records {
		if strings.TrimSpace(rec.ID) == "" {
			continue
		}
		rec = normalizeMemoryRecord(rec, now)
		if rec.Revision > maxSeenRev {
			maxSeenRev = rec.Revision
		}
		var localRev int64
		err := tx.QueryRowContext(ctx, `SELECT revision FROM memories WHERE id = ?`, rec.ID).Scan(&localRev)
		if err == nil && rec.Revision > 0 && localRev >= rec.Revision {
			continue
		}
		pinnedInt := 0
		if rec.Pinned {
			pinnedInt = 1
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO memories (
				id, scope, workspace_path, project_key, category, title, content,
				status, pinned, source, source_session_id, anchors_json, ttl_expires_at,
				exposure_count, hit_count, reinforce_count, last_hit_at, last_reinforced_at, last_verified_at,
				superseded_by, stale_reason, revision, deleted_at, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				scope = excluded.scope,
				workspace_path = excluded.workspace_path,
				project_key = excluded.project_key,
				category = excluded.category,
				title = excluded.title,
				content = excluded.content,
				status = excluded.status,
				pinned = excluded.pinned,
				source = excluded.source,
				source_session_id = excluded.source_session_id,
				anchors_json = excluded.anchors_json,
				ttl_expires_at = excluded.ttl_expires_at,
				exposure_count = excluded.exposure_count,
				hit_count = excluded.hit_count,
				reinforce_count = excluded.reinforce_count,
				last_hit_at = excluded.last_hit_at,
				last_reinforced_at = excluded.last_reinforced_at,
				last_verified_at = excluded.last_verified_at,
				superseded_by = excluded.superseded_by,
				stale_reason = excluded.stale_reason,
				revision = excluded.revision,
				deleted_at = excluded.deleted_at,
				updated_at = excluded.updated_at
		`,
			rec.ID, rec.Scope, rec.WorkspacePath, rec.ProjectKey, rec.Category, rec.Title, rec.Content,
			rec.Status, pinnedInt, rec.Source, rec.SourceSessionID, encodeAnchorsJSON(rec.Anchors), rec.TTLExpiresAt,
			rec.ExposureCount, rec.HitCount, rec.ReinforceCount, rec.LastHitAt, rec.LastReinforcedAt, rec.LastVerifiedAt,
			rec.SupersededBy, rec.StaleReason, rec.Revision, rec.DeletedAt, rec.CreatedAt, rec.UpdatedAt,
		)
		if err != nil {
			return applied, err
		}
		if err := syncMemoryFTSTx(ctx, tx, rec); err != nil {
			return applied, err
		}
		applied++
	}
	if maxSeenRev > 0 {
		var curSeq int64
		var raw string
		if err := tx.QueryRowContext(ctx, `SELECT value FROM kv_settings WHERE key = 'memory_revision_seq'`).Scan(&raw); err == nil {
			_ = json.Unmarshal([]byte(raw), &curSeq)
		}
		if maxSeenRev > curSeq {
			if b, err := json.Marshal(maxSeenRev); err == nil {
				_, _ = tx.ExecContext(ctx, `INSERT INTO kv_settings(key, value) VALUES ('memory_revision_seq', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, string(b))
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return applied, err
	}
	return applied, nil
}

// ReplaceAllMemories atomically replaces the memories table and rebuilds memories_fts.
// Retained for initial ConfigSnapshot bootstrapping and backward compatibility.
func (s *Store) ReplaceAllMemories(ctx context.Context, records []MemoryRecord) ([]MemoryRecord, error) {
	now := time.Now().UnixMilli()
	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM memories`); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM memories_fts`); err != nil {
		return nil, err
	}

	saved := make([]MemoryRecord, 0, len(records))
	seen := make(map[string]bool, len(records))
	for _, rec := range records {
		rec.Title = strings.TrimSpace(rec.Title)
		rec.Content = strings.TrimSpace(rec.Content)
		if rec.Status != MemoryStatusDeleted && (rec.Title == "" || rec.Content == "") {
			continue
		}
		if strings.TrimSpace(rec.ID) == "" || seen[rec.ID] {
			rec.ID = "mem_" + uuid.NewString()[:8]
		}
		seen[rec.ID] = true
		rec = normalizeMemoryRecord(rec, now)
		if rec.Revision <= 0 {
			rev, rErr := nextMemoryRevisionTx(ctx, tx)
			if rErr != nil {
				return nil, rErr
			}
			rec.Revision = rev
		}
		pinnedInt := 0
		if rec.Pinned {
			pinnedInt = 1
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO memories (
				id, scope, workspace_path, project_key, category, title, content,
				status, pinned, source, source_session_id, anchors_json, ttl_expires_at,
				exposure_count, hit_count, reinforce_count, last_hit_at, last_reinforced_at, last_verified_at,
				superseded_by, stale_reason, revision, deleted_at, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`,
			rec.ID, rec.Scope, rec.WorkspacePath, rec.ProjectKey, rec.Category, rec.Title, rec.Content,
			rec.Status, pinnedInt, rec.Source, rec.SourceSessionID, encodeAnchorsJSON(rec.Anchors), rec.TTLExpiresAt,
			rec.ExposureCount, rec.HitCount, rec.ReinforceCount, rec.LastHitAt, rec.LastReinforcedAt, rec.LastVerifiedAt,
			rec.SupersededBy, rec.StaleReason, rec.Revision, rec.DeletedAt, rec.CreatedAt, rec.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if err := syncMemoryFTSTx(ctx, tx, rec); err != nil {
			return nil, err
		}
		saved = append(saved, rec)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return saved, nil
}

// --- Consolidation Audit Logs (Undo support) ---

func (s *Store) InsertConsolidationLog(ctx context.Context, logRec MemoryConsolidationLog) (MemoryConsolidationLog, error) {
	if strings.TrimSpace(logRec.ID) == "" {
		logRec.ID = "mclog_" + uuid.NewString()[:8]
	}
	if logRec.CreatedAt == 0 {
		logRec.CreatedAt = time.Now().UnixMilli()
	}
	if logRec.OpsJSON == "" {
		logRec.OpsJSON = "[]"
	}
	if logRec.SnapshotBefore == "" {
		logRec.SnapshotBefore = "[]"
	}
	_, err := s.mainDB.ExecContext(ctx, `
		INSERT INTO memory_consolidation_logs (id, scope_key, trigger_source, summary, ops_json, snapshot_before, reverted_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, logRec.ID, logRec.ScopeKey, logRec.TriggerSource, logRec.Summary, logRec.OpsJSON, logRec.SnapshotBefore, logRec.RevertedAt, logRec.CreatedAt)
	return logRec, err
}

func (s *Store) ListConsolidationLogs(ctx context.Context, limit int) ([]MemoryConsolidationLog, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.mainDB.QueryContext(ctx, `
		SELECT id, scope_key, trigger_source, summary, ops_json, snapshot_before, reverted_at, created_at
		FROM memory_consolidation_logs
		ORDER BY created_at DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]MemoryConsolidationLog, 0)
	for rows.Next() {
		var l MemoryConsolidationLog
		if err := rows.Scan(&l.ID, &l.ScopeKey, &l.TriggerSource, &l.Summary, &l.OpsJSON, &l.SnapshotBefore, &l.RevertedAt, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Store) GetConsolidationLog(ctx context.Context, id string) (*MemoryConsolidationLog, error) {
	var l MemoryConsolidationLog
	err := s.mainDB.QueryRowContext(ctx, `
		SELECT id, scope_key, trigger_source, summary, ops_json, snapshot_before, reverted_at, created_at
		FROM memory_consolidation_logs WHERE id = ?
	`, strings.TrimSpace(id)).Scan(&l.ID, &l.ScopeKey, &l.TriggerSource, &l.Summary, &l.OpsJSON, &l.SnapshotBefore, &l.RevertedAt, &l.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &l, nil
}

func (s *Store) MarkConsolidationLogReverted(ctx context.Context, id string, revertedAt int64) error {
	if revertedAt == 0 {
		revertedAt = time.Now().UnixMilli()
	}
	_, err := s.mainDB.ExecContext(ctx, `UPDATE memory_consolidation_logs SET reverted_at = ? WHERE id = ?`, revertedAt, strings.TrimSpace(id))
	return err
}

// RestoreMemorySnapshots restores a set of MemoryRecords (with fresh revisions) and optionally marks newly created IDs as deleted.
// Used for one-click Undo of a Dream consolidation log.
func (s *Store) RestoreMemorySnapshots(ctx context.Context, beforeRecords []MemoryRecord, createdIDs []string) ([]MemoryRecord, error) {
	now := time.Now().UnixMilli()
	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	changed := make([]MemoryRecord, 0, len(beforeRecords)+len(createdIDs))
	restoredSet := make(map[string]bool, len(beforeRecords))
	for _, rec := range beforeRecords {
		saved, err := upsertMemoryTx(ctx, tx, rec, now, false)
		if err != nil {
			return nil, err
		}
		restoredSet[saved.ID] = true
		changed = append(changed, saved)
	}
	for _, id := range createdIDs {
		id = strings.TrimSpace(id)
		if id == "" || restoredSet[id] {
			continue
		}
		row := tx.QueryRowContext(ctx, `SELECT `+memoryColumnsSQL+` FROM memories WHERE id = ?`, id)
		if cur, err := scanMemoryRow(row); err == nil && cur.Status != MemoryStatusDeleted {
			cur.Status = MemoryStatusDeleted
			cur.DeletedAt = now
			saved, uErr := upsertMemoryTx(ctx, tx, cur, now, false)
			if uErr != nil {
				return nil, uErr
			}
			changed = append(changed, saved)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return changed, nil
}

// --- Runner Offline Sync Outbox ---

func (s *Store) EnqueueMemoryOutbox(ctx context.Context, memoryID, action, payload string) (int64, error) {
	res, err := s.mainDB.ExecContext(ctx, `
		INSERT INTO memory_sync_outbox (memory_id, action, payload, created_at)
		VALUES (?, ?, ?, ?)
	`, strings.TrimSpace(memoryID), strings.TrimSpace(action), payload, time.Now().UnixMilli())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) ListMemoryOutbox(ctx context.Context, limit int) ([]MemorySyncOutboxItem, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := s.mainDB.QueryContext(ctx, `
		SELECT id, memory_id, action, payload, created_at
		FROM memory_sync_outbox
		ORDER BY id ASC LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]MemorySyncOutboxItem, 0)
	for rows.Next() {
		var it MemorySyncOutboxItem
		if err := rows.Scan(&it.ID, &it.MemoryID, &it.Action, &it.Payload, &it.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Store) DeleteMemoryOutboxByID(ctx context.Context, id int64) error {
	_, err := s.mainDB.ExecContext(ctx, `DELETE FROM memory_sync_outbox WHERE id = ?`, id)
	return err
}

// --- Optional Embedding Storage (Reserved for HybridRetriever) ---

func encodeFloat32Slice(v []float32) []byte {
	buf := make([]byte, len(v)*4)
	for i, f := range v {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(f))
	}
	return buf
}

func decodeFloat32Slice(b []byte) []float32 {
	if len(b)%4 != 0 || len(b) == 0 {
		return nil
	}
	out := make([]float32, len(b)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return out
}

func (s *Store) UpsertMemoryEmbedding(ctx context.Context, rec MemoryEmbeddingRecord) error {
	now := rec.UpdatedAt
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	_, err := s.mainDB.ExecContext(ctx, `
		INSERT INTO memory_embeddings (memory_id, model_key, dims, vector_blob, content_sha, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(memory_id, model_key) DO UPDATE SET
			dims = excluded.dims,
			vector_blob = excluded.vector_blob,
			content_sha = excluded.content_sha,
			updated_at = excluded.updated_at
	`, rec.MemoryID, rec.ModelKey, len(rec.Vector), encodeFloat32Slice(rec.Vector), rec.ContentSHA, now)
	return err
}

func (s *Store) DeleteMemoryEmbedding(ctx context.Context, memoryID string) error {
	_, err := s.mainDB.ExecContext(ctx, `DELETE FROM memory_embeddings WHERE memory_id = ?`, strings.TrimSpace(memoryID))
	return err
}

func (s *Store) ListMemoryEmbeddingsByModel(ctx context.Context, modelKey string, candidateIDs []string) ([]MemoryEmbeddingRecord, error) {
	var (
		query string
		args  []any
	)
	args = append(args, modelKey)
	if len(candidateIDs) > 0 {
		ph := make([]string, len(candidateIDs))
		for i, id := range candidateIDs {
			ph[i] = "?"
			args = append(args, id)
		}
		query = `SELECT memory_id, model_key, dims, vector_blob, content_sha, updated_at FROM memory_embeddings WHERE model_key = ? AND memory_id IN (` + strings.Join(ph, ",") + `)`
	} else {
		query = `SELECT memory_id, model_key, dims, vector_blob, content_sha, updated_at FROM memory_embeddings WHERE model_key = ?`
	}
	rows, err := s.mainDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]MemoryEmbeddingRecord, 0)
	for rows.Next() {
		var (
			r    MemoryEmbeddingRecord
			blob []byte
		)
		if err := rows.Scan(&r.MemoryID, &r.ModelKey, &r.Dims, &blob, &r.ContentSHA, &r.UpdatedAt); err != nil {
			return nil, err
		}
		r.Vector = decodeFloat32Slice(blob)
		out = append(out, r)
	}
	return out, rows.Err()
}
