package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type ArchivedSessionRecord struct {
	SessionRecord
	ArchivedAt int64 `json:"archived_at"`
}

func escapeSQLString(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}

func inPlaceholders(ids []string) (string, []any) {
	if len(ids) == 1 {
		return "= ?", []any{ids[0]}
	}
	args := make([]any, len(ids))
	var sb strings.Builder
	sb.WriteString("IN (")
	for i, id := range ids {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteByte('?')
		args[i] = id
	}
	sb.WriteByte(')')
	return sb.String(), args
}

func collectSessionTreeIDs(ctx context.Context, db *sql.DB, cteSQL, rootID string) ([]string, error) {
	rows, err := db.QueryContext(ctx, cteSQL+` SELECT id FROM _tree`, rootID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if id != "" {
			ids = append(ids, id)
		}
	}
	return ids, rows.Err()
}

const mainSessionTreeCTE = `WITH RECURSIVE _tree(id) AS (
	SELECT id FROM main.sessions WHERE id = ?
	UNION ALL
	SELECT s.id FROM main.sessions s JOIN _tree t ON s.parent_session_id = t.id
)`

const coldSessionTreeCTE = `WITH RECURSIVE _tree(id) AS (
	SELECT id FROM cold_archive.sessions WHERE id = ?
	UNION ALL
	SELECT s.id FROM cold_archive.sessions s JOIN _tree t ON s.parent_session_id = t.id
)`

// ArchiveSession atomically migrates sessionID (and all descendant subagent sessions) from main.db into archive.db,
// removing them from main.db while leaving usage_rollups_hourly untouched.
func (s *Store) ArchiveSession(ctx context.Context, sessionID string) error {
	_, err := s.ArchiveSessionWithRecord(ctx, sessionID)
	return err
}

// ArchiveSessionWithRecord atomically migrates sessionID (and all descendant subagent sessions)
// from main.db into archive.db and returns the archived root session record.
func (s *Store) ArchiveSessionWithRecord(ctx context.Context, sessionID string) (*ArchivedSessionRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	treeIDs, err := collectSessionTreeIDs(ctx, s.mainDB, activeSessionTreeCTE, sessionID)
	if err != nil {
		return nil, err
	}
	if len(treeIDs) == 0 {
		return nil, fmt.Errorf("store: session %s not found in main.db", sessionID)
	}

	rootSess, err := scanSessionRow(s.mainDB.QueryRowContext(ctx, `
		SELECT id, runner_id, parent_session_id, parent_tool_call_id, depth, title, workspace_path, worktree_id, project_path,
		       agent_profile_slug, model_id, provider_id, thinking_effort, permission_mode, acp_mode,
		       source_plugin_id, external_key, sidebar_visibility, status,
		       latest_context_tokens, context_window_limit, created_at, updated_at, last_active_at
		FROM sessions WHERE id = ?
	`, sessionID))
	if err != nil {
		return nil, fmt.Errorf("store: session %s not found in main.db", sessionID)
	}

	attachStmt := fmt.Sprintf("ATTACH DATABASE '%s' AS cold_archive", escapeSQLString(s.archivePath))
	if _, err := s.mainDB.ExecContext(ctx, attachStmt); err != nil {
		return nil, fmt.Errorf("store: attach archive.db: %w", err)
	}
	defer func() {
		_, _ = s.mainDB.ExecContext(context.Background(), "DETACH DATABASE cold_archive")
	}()

	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().UnixMilli()
	useDirect := len(treeIDs) <= 500
	var whereClause string
	var whereArgs []any
	if useDirect {
		whereClause, whereArgs = inPlaceholders(treeIDs)
	}

	if useDirect {
		sessArgs := make([]any, 0, 1+len(whereArgs))
		sessArgs = append(sessArgs, now)
		sessArgs = append(sessArgs, whereArgs...)
		res, err := tx.ExecContext(ctx, `
			INSERT OR REPLACE INTO cold_archive.sessions (
				id, runner_id, parent_session_id, parent_tool_call_id, depth, title, workspace_path, worktree_id, project_path,
				agent_profile_slug, model_id, provider_id, thinking_effort, permission_mode, acp_mode,
				source_plugin_id, external_key, sidebar_visibility, status,
				latest_context_tokens, context_window_limit, created_at, updated_at, last_active_at, archived_at
			)
			SELECT id, runner_id, parent_session_id, parent_tool_call_id, depth, title, workspace_path, worktree_id, project_path,
			       agent_profile_slug, model_id, provider_id, thinking_effort, permission_mode, acp_mode,
			       source_plugin_id, external_key, sidebar_visibility, 'archived',
			       latest_context_tokens, context_window_limit, created_at, updated_at, last_active_at, ?
			FROM main.sessions
			WHERE id `+whereClause, sessArgs...)
		if err != nil {
			return nil, fmt.Errorf("store: copy sessions to archive: %w", err)
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return nil, fmt.Errorf("store: session %s not found in main.db", sessionID)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT OR REPLACE INTO cold_archive.session_events
			SELECT * FROM main.session_events
			WHERE session_id `+whereClause, whereArgs...); err != nil {
			return nil, fmt.Errorf("store: copy events to archive: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT OR REPLACE INTO cold_archive.turn_telemetry
			SELECT * FROM main.turn_telemetry
			WHERE session_id `+whereClause, whereArgs...); err != nil {
			return nil, fmt.Errorf("store: copy telemetry to archive: %w", err)
		}
		// Remove from hot main.db (usage_rollups_hourly remains intact!)
		if _, err := tx.ExecContext(ctx, `DELETE FROM main.turn_telemetry WHERE session_id `+whereClause, whereArgs...); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM main.session_events WHERE session_id `+whereClause, whereArgs...); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM main.sessions WHERE id `+whereClause, whereArgs...); err != nil {
			return nil, err
		}
	} else {
		res, err := tx.ExecContext(ctx, mainSessionTreeCTE+`
			INSERT OR REPLACE INTO cold_archive.sessions (
				id, runner_id, parent_session_id, parent_tool_call_id, depth, title, workspace_path, worktree_id, project_path,
				agent_profile_slug, model_id, provider_id, thinking_effort, permission_mode, acp_mode,
				source_plugin_id, external_key, sidebar_visibility, status,
				latest_context_tokens, context_window_limit, created_at, updated_at, last_active_at, archived_at
			)
			SELECT id, runner_id, parent_session_id, parent_tool_call_id, depth, title, workspace_path, worktree_id, project_path,
			       agent_profile_slug, model_id, provider_id, thinking_effort, permission_mode, acp_mode,
			       source_plugin_id, external_key, sidebar_visibility, 'archived',
			       latest_context_tokens, context_window_limit, created_at, updated_at, last_active_at, ?
			FROM main.sessions
			WHERE id IN (SELECT id FROM _tree)
		`, sessionID, now)
		if err != nil {
			return nil, fmt.Errorf("store: copy sessions to archive: %w", err)
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return nil, fmt.Errorf("store: session %s not found in main.db", sessionID)
		}
		if _, err := tx.ExecContext(ctx, mainSessionTreeCTE+`
			INSERT OR REPLACE INTO cold_archive.session_events
			SELECT * FROM main.session_events
			WHERE session_id IN (SELECT id FROM _tree)
		`, sessionID); err != nil {
			return nil, fmt.Errorf("store: copy events to archive: %w", err)
		}
		if _, err := tx.ExecContext(ctx, mainSessionTreeCTE+`
			INSERT OR REPLACE INTO cold_archive.turn_telemetry
			SELECT * FROM main.turn_telemetry
			WHERE session_id IN (SELECT id FROM _tree)
		`, sessionID); err != nil {
			return nil, fmt.Errorf("store: copy telemetry to archive: %w", err)
		}
		if _, err := tx.ExecContext(ctx, mainSessionTreeCTE+`DELETE FROM main.turn_telemetry WHERE session_id IN (SELECT id FROM _tree)`, sessionID); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, mainSessionTreeCTE+`DELETE FROM main.session_events WHERE session_id IN (SELECT id FROM _tree)`, sessionID); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, mainSessionTreeCTE+`DELETE FROM main.sessions WHERE id IN (SELECT id FROM _tree)`, sessionID); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	for _, id := range treeIDs {
		delete(s.sessionMaxSeq, id)
	}
	s.scheduleIncrementalVacuum(true, false)

	rec := &ArchivedSessionRecord{
		SessionRecord: *rootSess,
		ArchivedAt:    now,
	}
	rec.Status = "archived"
	return rec, nil
}

// UnarchiveSession atomically restores sessionID (and all descendant subagent sessions) from archive.db back into main.db.
func (s *Store) UnarchiveSession(ctx context.Context, sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	treeIDs, err := collectSessionTreeIDs(ctx, s.archiveDB, activeSessionTreeCTE, sessionID)
	if err != nil {
		return err
	}
	if len(treeIDs) == 0 {
		return fmt.Errorf("store: archived session %s not found", sessionID)
	}

	attachStmt := fmt.Sprintf("ATTACH DATABASE '%s' AS cold_archive", escapeSQLString(s.archivePath))
	if _, err := s.mainDB.ExecContext(ctx, attachStmt); err != nil {
		return fmt.Errorf("store: attach archive.db: %w", err)
	}
	defer func() {
		_, _ = s.mainDB.ExecContext(context.Background(), "DETACH DATABASE cold_archive")
	}()

	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().UnixMilli()
	if len(treeIDs) <= 500 {
		whereClause, whereArgs := inPlaceholders(treeIDs)
		sessArgs := make([]any, 0, 2+len(whereArgs))
		sessArgs = append(sessArgs, now, now)
		sessArgs = append(sessArgs, whereArgs...)
		res, err := tx.ExecContext(ctx, `
			INSERT OR REPLACE INTO main.sessions (
				id, runner_id, parent_session_id, parent_tool_call_id, depth, title, workspace_path, worktree_id, project_path,
				agent_profile_slug, model_id, provider_id, thinking_effort, permission_mode, acp_mode,
				source_plugin_id, external_key, sidebar_visibility, status,
				latest_context_tokens, context_window_limit, created_at, updated_at, last_active_at
			)
			SELECT id, runner_id, parent_session_id, parent_tool_call_id, depth, title, workspace_path, worktree_id, project_path,
			       agent_profile_slug, model_id, provider_id, thinking_effort, permission_mode, acp_mode,
			       source_plugin_id, external_key, sidebar_visibility, 'idle',
			       latest_context_tokens, context_window_limit, created_at, ?, ?
			FROM cold_archive.sessions
			WHERE id `+whereClause, sessArgs...)
		if err != nil {
			return fmt.Errorf("store: restore sessions from archive: %w", err)
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return fmt.Errorf("store: archived session %s not found", sessionID)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT OR REPLACE INTO main.session_events
			SELECT * FROM cold_archive.session_events
			WHERE session_id `+whereClause, whereArgs...); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT OR REPLACE INTO main.turn_telemetry
			SELECT * FROM cold_archive.turn_telemetry
			WHERE session_id `+whereClause, whereArgs...); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM cold_archive.turn_telemetry WHERE session_id `+whereClause, whereArgs...); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM cold_archive.session_events WHERE session_id `+whereClause, whereArgs...); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM cold_archive.sessions WHERE id `+whereClause, whereArgs...); err != nil {
			return err
		}
	} else {
		res, err := tx.ExecContext(ctx, coldSessionTreeCTE+`
			INSERT OR REPLACE INTO main.sessions (
				id, runner_id, parent_session_id, parent_tool_call_id, depth, title, workspace_path, worktree_id, project_path,
				agent_profile_slug, model_id, provider_id, thinking_effort, permission_mode, acp_mode,
				source_plugin_id, external_key, sidebar_visibility, status,
				latest_context_tokens, context_window_limit, created_at, updated_at, last_active_at
			)
			SELECT id, runner_id, parent_session_id, parent_tool_call_id, depth, title, workspace_path, worktree_id, project_path,
			       agent_profile_slug, model_id, provider_id, thinking_effort, permission_mode, acp_mode,
			       source_plugin_id, external_key, sidebar_visibility, 'idle',
			       latest_context_tokens, context_window_limit, created_at, ?, ?
			FROM cold_archive.sessions
			WHERE id IN (SELECT id FROM _tree)
		`, sessionID, now, now)
		if err != nil {
			return fmt.Errorf("store: restore sessions from archive: %w", err)
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return fmt.Errorf("store: archived session %s not found", sessionID)
		}
		if _, err := tx.ExecContext(ctx, coldSessionTreeCTE+`
			INSERT OR REPLACE INTO main.session_events
			SELECT * FROM cold_archive.session_events
			WHERE session_id IN (SELECT id FROM _tree)
		`, sessionID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, coldSessionTreeCTE+`
			INSERT OR REPLACE INTO main.turn_telemetry
			SELECT * FROM cold_archive.turn_telemetry
			WHERE session_id IN (SELECT id FROM _tree)
		`, sessionID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, coldSessionTreeCTE+`DELETE FROM cold_archive.turn_telemetry WHERE session_id IN (SELECT id FROM _tree)`, sessionID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, coldSessionTreeCTE+`DELETE FROM cold_archive.session_events WHERE session_id IN (SELECT id FROM _tree)`, sessionID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, coldSessionTreeCTE+`DELETE FROM cold_archive.sessions WHERE id IN (SELECT id FROM _tree)`, sessionID); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	s.scheduleIncrementalVacuum(false, true)
	return nil
}

// ListArchivedSessions lists root sessions stored in cold archive.db.
func (s *Store) ListArchivedSessions(ctx context.Context, limit, offset int) ([]ArchivedSessionRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.archiveDB.QueryContext(ctx, `
		SELECT id, runner_id, parent_session_id, parent_tool_call_id, depth, title, workspace_path, worktree_id, project_path,
		       agent_profile_slug, model_id, provider_id, thinking_effort, permission_mode, acp_mode,
		       source_plugin_id, external_key, sidebar_visibility, status,
		       latest_context_tokens, context_window_limit, created_at, updated_at, last_active_at, archived_at
		FROM sessions WHERE parent_session_id = '' ORDER BY archived_at DESC LIMIT ? OFFSET ?
	`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ArchivedSessionRecord
	for rows.Next() {
		var r ArchivedSessionRecord
		if err := rows.Scan(&r.ID, &r.RunnerID, &r.ParentSessionID, &r.ParentToolCallID, &r.Depth, &r.Title, &r.WorkspacePath, &r.WorktreeID, &r.ProjectPath,
			&r.AgentProfileSlug, &r.ModelID, &r.ProviderID, &r.ThinkingEffort, &r.PermissionMode, &r.AcpMode,
			&r.SourcePluginID, &r.ExternalKey, &r.SidebarVisibility, &r.Status,
			&r.LatestContextTokens, &r.ContextWindowLimit, &r.CreatedAt, &r.UpdatedAt, &r.LastActiveAt, &r.ArchivedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetArchivedSessionEvents reads events of an archived session for read-only inspection.
func (s *Store) GetArchivedSessionEvents(ctx context.Context, sessionID string) ([]SessionEvent, error) {
	return queryEventsFromDB(ctx, s.archiveDB, sessionID, 0)
}

// DeleteArchivedSessionPermanently deletes an archived session (and child sessions) from archive.db
// and decrements CAS blob reference counts so unreferenced .zst files are reclaimed.
func (s *Store) DeleteArchivedSessionPermanently(ctx context.Context, sessionID string) error {
	treeIDs, err := collectSessionTreeIDs(ctx, s.archiveDB, activeSessionTreeCTE, sessionID)
	if err != nil {
		return err
	}
	if len(treeIDs) == 0 {
		return nil
	}
	whereClause, whereArgs := inPlaceholders(treeIDs)

	var allBlobHashes []string

	// Collect event blob references
	evRows, err := s.archiveDB.QueryContext(ctx, `
		SELECT blob_hashes_json FROM session_events
		WHERE session_id `+whereClause+` AND blob_hashes_json != '' AND blob_hashes_json != '[]' AND blob_hashes_json != 'null'
	`, whereArgs...)
	if err != nil {
		return err
	}
	for evRows.Next() {
		var raw string
		if err := evRows.Scan(&raw); err == nil {
			var hs []string
			_ = json.Unmarshal([]byte(raw), &hs)
			allBlobHashes = append(allBlobHashes, hs...)
		}
	}
	evRows.Close()

	// Collect telemetry blob references
	telRows, err := s.archiveDB.QueryContext(ctx, `
		SELECT breakdown_json, system_prompt_blob_hash, raw_trace_blob_hash FROM turn_telemetry
		WHERE session_id `+whereClause, whereArgs...)
	if err != nil {
		return err
	}
	for telRows.Next() {
		var bdStr, sysH, rawH string
		if err := telRows.Scan(&bdStr, &sysH, &rawH); err == nil {
			if sysH != "" {
				allBlobHashes = append(allBlobHashes, sysH)
			}
			if rawH != "" {
				allBlobHashes = append(allBlobHashes, rawH)
			}
			var items []ContextCategoryItem
			_ = json.Unmarshal([]byte(bdStr), &items)
			for _, it := range items {
				if it.BlobHash != "" {
					allBlobHashes = append(allBlobHashes, it.BlobHash)
				}
			}
		}
	}
	telRows.Close()

	var checkpointHashes []string
	if cpRows, cErr := s.readDB().QueryContext(ctx, `
		SELECT blob_hash FROM file_checkpoints WHERE blob_hash != '' AND session_id `+whereClause, whereArgs...); cErr == nil {
		for cpRows.Next() {
			var h string
			if cpRows.Scan(&h) == nil && h != "" {
				checkpointHashes = append(checkpointHashes, h)
			}
		}
		cpRows.Close()
	}

	tx, err := s.archiveDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM turn_telemetry WHERE session_id `+whereClause, whereArgs...); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM session_events WHERE session_id `+whereClause, whereArgs...); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE id `+whereClause, whereArgs...); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, _ = s.mainDB.ExecContext(ctx, `DELETE FROM file_checkpoints WHERE session_id `+whereClause, whereArgs...)
	s.scheduleIncrementalVacuum(false, true)

	allBlobHashes = append(allBlobHashes, checkpointHashes...)
	if len(allBlobHashes) > 0 {
		return s.DecrefBlobs(ctx, allBlobHashes)
	}
	return nil
}

// DeleteAllArchivedSessionsPermanently removes every archived session tree from archive.db
// and decrements associated CAS blob reference counts.
func (s *Store) DeleteAllArchivedSessionsPermanently(ctx context.Context) (int, error) {
	rows, err := s.archiveDB.QueryContext(ctx, `SELECT id FROM sessions WHERE parent_session_id = ''`)
	if err != nil {
		return 0, err
	}
	var rootIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil && id != "" {
			rootIDs = append(rootIDs, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	deleted := 0
	for _, id := range rootIDs {
		if err := s.DeleteArchivedSessionPermanently(ctx, id); err != nil {
			return deleted, err
		}
		deleted++
	}

	// Also clean up any remaining orphaned child rows in archive.db if present.
	if tx, err := s.archiveDB.BeginTx(ctx, nil); err == nil {
		_, _ = tx.ExecContext(ctx, `DELETE FROM turn_telemetry`)
		_, _ = tx.ExecContext(ctx, `DELETE FROM session_events`)
		_, _ = tx.ExecContext(ctx, `DELETE FROM sessions`)
		_ = tx.Commit()
	}
	s.scheduleIncrementalVacuum(false, true)
	return deleted, nil
}

// ArchiveIdleSessions automatically archives idle root sessions older than idleThreshold relative to now.
func (s *Store) ArchiveIdleSessions(ctx context.Context, idleThreshold time.Duration, now time.Time) (int, error) {
	if idleThreshold <= 0 {
		return 0, nil
	}
	cutoffMS := now.Add(-idleThreshold).UnixMilli()
	rows, err := s.mainDB.QueryContext(ctx, `
		SELECT id FROM sessions
		WHERE parent_session_id = '' AND status != 'running' AND last_active_at < ?
	`, cutoffMS)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()

	archived := 0
	for _, id := range ids {
		if err := s.ArchiveSession(ctx, id); err == nil {
			archived++
		}
	}
	return archived, nil
}

// ArchiveIdleCronSessions archives idle scheduled automation sessions (`sess_cron_%`)
// older than idleThreshold so frequent cron runs don't bloat the active session list.
func (s *Store) ArchiveIdleCronSessions(ctx context.Context, idleThreshold time.Duration, now time.Time) (int, error) {
	if idleThreshold <= 0 {
		return 0, nil
	}
	cutoffMS := now.Add(-idleThreshold).UnixMilli()
	rows, err := s.mainDB.QueryContext(ctx, `
		SELECT id FROM sessions
		WHERE parent_session_id = '' AND id LIKE 'sess_cron_%' AND status != 'running' AND last_active_at < ?
	`, cutoffMS)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()

	archived := 0
	for _, id := range ids {
		if err := s.ArchiveSession(ctx, id); err == nil {
			archived++
		}
	}
	return archived, nil
}
