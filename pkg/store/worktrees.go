package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// WorktreeRecord represents a first-class Git worktree managed on a Runner.
type WorktreeRecord struct {
	ID                 string `json:"id"`
	RunnerID           string `json:"runner_id"`
	ProjectKey         string `json:"project_key,omitempty"`
	RepoRootPath       string `json:"repo_root_path"`
	WorktreePath       string `json:"worktree_path"`
	Name               string `json:"name"`
	BranchMode         string `json:"branch_mode"` // "branch" | "detached"
	BranchName         string `json:"branch_name,omitempty"`
	BaseRef            string `json:"base_ref,omitempty"`
	BaseCommit         string `json:"base_commit,omitempty"`
	Origin             string `json:"origin"`      // "user" | "agent" | "subagent" | "external"
	Status             string `json:"status"`      // "creating" | "ready" | "setup_failed" | "merged" | "pr_open" | "removing" | "removed" | "orphaned"
	KeepPolicy         string `json:"keep_policy"` // "auto" | "pinned"
	SetupStatus        string `json:"setup_status"` // "none" | "running" | "ok" | "failed"
	SetupLog           string `json:"setup_log,omitempty"`
	ChangedFiles       int    `json:"changed_files"`
	Additions          int    `json:"additions"`
	Deletions          int    `json:"deletions"`
	AheadCount         int    `json:"ahead_count"`
	BehindCount        int    `json:"behind_count"`
	PRURL              string `json:"pr_url,omitempty"`
	PRNumber           int    `json:"pr_number,omitempty"`
	PRState            string `json:"pr_state,omitempty"`  // "" | "draft" | "open" | "merged" | "closed"
	CIStatus           string `json:"ci_status,omitempty"` // "" | "pending" | "success" | "failure"
	CreatedBySessionID string `json:"created_by_session_id,omitempty"`
	SessionCount       int    `json:"session_count,omitempty"`
	CreatedAt          int64  `json:"created_at"`
	UpdatedAt          int64  `json:"updated_at"`
	LastUsedAt         int64  `json:"last_used_at"`
	ArchivedAt         int64  `json:"archived_at,omitempty"`
}

// WorktreeFilter filters ListWorktrees queries.
type WorktreeFilter struct {
	RunnerID       string
	ProjectKey     string
	RepoRootPath   string
	IncludeRemoved bool
}

// UpsertWorktree inserts or updates a WorktreeRecord.
func (s *Store) UpsertWorktree(ctx context.Context, wt WorktreeRecord) (WorktreeRecord, error) {
	now := time.Now().UnixMilli()
	if strings.TrimSpace(wt.ID) == "" {
		wt.ID = newID("wt")
	}
	if wt.BranchMode == "" {
		wt.BranchMode = "branch"
	}
	if wt.Origin == "" {
		wt.Origin = "user"
	}
	if wt.Status == "" {
		wt.Status = "ready"
	}
	if wt.KeepPolicy == "" {
		wt.KeepPolicy = "auto"
	}
	if wt.SetupStatus == "" {
		wt.SetupStatus = "none"
	}
	if wt.CreatedAt == 0 {
		wt.CreatedAt = now
	}
	wt.UpdatedAt = now
	if wt.LastUsedAt == 0 {
		wt.LastUsedAt = now
	}

	_, err := s.mainDB.ExecContext(ctx, `
		INSERT INTO worktrees (
			id, runner_id, project_key, repo_root_path, worktree_path, name,
			branch_mode, branch_name, base_ref, base_commit, origin, status,
			keep_policy, setup_status, setup_log,
			changed_files, additions, deletions, ahead_count, behind_count,
			pr_url, pr_number, pr_state, ci_status,
			created_by_session_id, created_at, updated_at, last_used_at, archived_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			project_key = CASE WHEN excluded.project_key != '' THEN excluded.project_key ELSE worktrees.project_key END,
			repo_root_path = CASE WHEN excluded.repo_root_path != '' THEN excluded.repo_root_path ELSE worktrees.repo_root_path END,
			worktree_path = CASE WHEN excluded.worktree_path != '' THEN excluded.worktree_path ELSE worktrees.worktree_path END,
			name = CASE WHEN excluded.name != '' THEN excluded.name ELSE worktrees.name END,
			branch_mode = excluded.branch_mode,
			branch_name = excluded.branch_name,
			base_ref = CASE WHEN excluded.base_ref != '' THEN excluded.base_ref ELSE worktrees.base_ref END,
			base_commit = CASE WHEN excluded.base_commit != '' THEN excluded.base_commit ELSE worktrees.base_commit END,
			origin = CASE WHEN excluded.origin != '' THEN excluded.origin ELSE worktrees.origin END,
			status = excluded.status,
			keep_policy = CASE WHEN excluded.keep_policy != '' THEN excluded.keep_policy ELSE worktrees.keep_policy END,
			setup_status = CASE WHEN excluded.setup_status != '' THEN excluded.setup_status ELSE worktrees.setup_status END,
			setup_log = CASE WHEN excluded.setup_log != '' THEN excluded.setup_log ELSE worktrees.setup_log END,
			changed_files = excluded.changed_files,
			additions = excluded.additions,
			deletions = excluded.deletions,
			ahead_count = excluded.ahead_count,
			behind_count = excluded.behind_count,
			pr_url = CASE WHEN excluded.pr_url != '' THEN excluded.pr_url ELSE worktrees.pr_url END,
			pr_number = CASE WHEN excluded.pr_number > 0 THEN excluded.pr_number ELSE worktrees.pr_number END,
			pr_state = CASE WHEN excluded.pr_state != '' THEN excluded.pr_state ELSE worktrees.pr_state END,
			ci_status = CASE WHEN excluded.ci_status != '' THEN excluded.ci_status ELSE worktrees.ci_status END,
			updated_at = excluded.updated_at,
			last_used_at = CASE WHEN excluded.last_used_at > worktrees.last_used_at THEN excluded.last_used_at ELSE worktrees.last_used_at END,
			archived_at = CASE WHEN excluded.archived_at > 0 THEN excluded.archived_at ELSE worktrees.archived_at END
	`, wt.ID, wt.RunnerID, wt.ProjectKey, wt.RepoRootPath, wt.WorktreePath, wt.Name,
		wt.BranchMode, wt.BranchName, wt.BaseRef, wt.BaseCommit, wt.Origin, wt.Status,
		wt.KeepPolicy, wt.SetupStatus, wt.SetupLog,
		wt.ChangedFiles, wt.Additions, wt.Deletions, wt.AheadCount, wt.BehindCount,
		wt.PRURL, wt.PRNumber, wt.PRState, wt.CIStatus,
		wt.CreatedBySessionID, wt.CreatedAt, wt.UpdatedAt, wt.LastUsedAt, wt.ArchivedAt)
	if err != nil {
		return wt, err
	}
	loaded, err := s.GetWorktree(ctx, wt.ID)
	if err != nil {
		return wt, nil
	}
	return *loaded, nil
}

const worktreeSelectCols = `
	w.id, w.runner_id, w.project_key, w.repo_root_path, w.worktree_path, w.name,
	w.branch_mode, w.branch_name, w.base_ref, w.base_commit, w.origin, w.status,
	w.keep_policy, w.setup_status, w.setup_log,
	w.changed_files, w.additions, w.deletions, w.ahead_count, w.behind_count,
	w.pr_url, w.pr_number, w.pr_state, w.ci_status,
	w.created_by_session_id,
	(SELECT COUNT(1) FROM sessions s WHERE s.worktree_id = w.id) AS session_count,
	w.created_at, w.updated_at, w.last_used_at, w.archived_at
`

func scanWorktree(scan func(dest ...any) error) (WorktreeRecord, error) {
	var r WorktreeRecord
	err := scan(
		&r.ID, &r.RunnerID, &r.ProjectKey, &r.RepoRootPath, &r.WorktreePath, &r.Name,
		&r.BranchMode, &r.BranchName, &r.BaseRef, &r.BaseCommit, &r.Origin, &r.Status,
		&r.KeepPolicy, &r.SetupStatus, &r.SetupLog,
		&r.ChangedFiles, &r.Additions, &r.Deletions, &r.AheadCount, &r.BehindCount,
		&r.PRURL, &r.PRNumber, &r.PRState, &r.CIStatus,
		&r.CreatedBySessionID,
		&r.SessionCount,
		&r.CreatedAt, &r.UpdatedAt, &r.LastUsedAt, &r.ArchivedAt,
	)
	return r, err
}

func (s *Store) GetWorktree(ctx context.Context, id string) (*WorktreeRecord, error) {
	row := s.mainDB.QueryRowContext(ctx, `SELECT `+worktreeSelectCols+` FROM worktrees w WHERE w.id = ?`, id)
	rec, err := scanWorktree(row.Scan)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

func (s *Store) GetWorktreeByPath(ctx context.Context, runnerID, worktreePath string) (*WorktreeRecord, error) {
	row := s.mainDB.QueryRowContext(ctx, `
		SELECT `+worktreeSelectCols+` FROM worktrees w
		WHERE w.runner_id = ? AND w.worktree_path = ? AND w.status != 'removed'
		LIMIT 1
	`, runnerID, worktreePath)
	rec, err := scanWorktree(row.Scan)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

func (s *Store) ListWorktrees(ctx context.Context, filter WorktreeFilter) ([]WorktreeRecord, error) {
	q := `SELECT ` + worktreeSelectCols + ` FROM worktrees w WHERE 1=1`
	var args []any
	if !filter.IncludeRemoved {
		q += ` AND w.status != 'removed'`
	}
	if strings.TrimSpace(filter.RunnerID) != "" {
		q += ` AND w.runner_id = ?`
		args = append(args, strings.TrimSpace(filter.RunnerID))
	}
	if strings.TrimSpace(filter.ProjectKey) != "" {
		q += ` AND w.project_key = ?`
		args = append(args, strings.TrimSpace(filter.ProjectKey))
	}
	if strings.TrimSpace(filter.RepoRootPath) != "" {
		q += ` AND w.repo_root_path = ?`
		args = append(args, strings.TrimSpace(filter.RepoRootPath))
	}
	q += ` ORDER BY CASE WHEN w.keep_policy = 'pinned' THEN 0 ELSE 1 END, w.last_used_at DESC`

	rows, err := s.mainDB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]WorktreeRecord, 0)
	for rows.Next() {
		rec, err := scanWorktree(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *Store) UpdateWorktreeMeta(ctx context.Context, id string, name *string, keepPolicy *string) (*WorktreeRecord, error) {
	rec, err := s.GetWorktree(ctx, id)
	if err != nil {
		return nil, err
	}
	if name != nil {
		rec.Name = strings.TrimSpace(*name)
	}
	if keepPolicy != nil {
		kp := strings.ToLower(strings.TrimSpace(*keepPolicy))
		if kp == "pinned" || kp == "auto" {
			rec.KeepPolicy = kp
		}
	}
	now := time.Now().UnixMilli()
	if _, err := s.mainDB.ExecContext(ctx, `UPDATE worktrees SET name = ?, keep_policy = ?, updated_at = ? WHERE id = ?`,
		rec.Name, rec.KeepPolicy, now, id); err != nil {
		return nil, err
	}
	return s.GetWorktree(ctx, id)
}

func (s *Store) UpdateWorktreeSetup(ctx context.Context, id, setupStatus, setupLog, status string) error {
	now := time.Now().UnixMilli()
	_, err := s.mainDB.ExecContext(ctx, `
		UPDATE worktrees
		SET setup_status = ?,
		    setup_log = ?,
		    status = CASE WHEN ? != '' THEN ? ELSE status END,
		    updated_at = ?
		WHERE id = ?
	`, setupStatus, setupLog, status, status, now, id)
	return err
}

func (s *Store) UpdateWorktreeBranch(ctx context.Context, id, branchMode, branchName string) (*WorktreeRecord, error) {
	now := time.Now().UnixMilli()
	_, err := s.mainDB.ExecContext(ctx, `
		UPDATE worktrees SET branch_mode = ?, branch_name = ?, updated_at = ? WHERE id = ?
	`, branchMode, branchName, now, id)
	if err != nil {
		return nil, err
	}
	return s.GetWorktree(ctx, id)
}

func (s *Store) UpdateWorktreePR(ctx context.Context, id, prURL string, prNumber int, prState, ciStatus, status string) (*WorktreeRecord, error) {
	now := time.Now().UnixMilli()
	_, err := s.mainDB.ExecContext(ctx, `
		UPDATE worktrees
		SET pr_url = CASE WHEN ? != '' THEN ? ELSE pr_url END,
		    pr_number = CASE WHEN ? > 0 THEN ? ELSE pr_number END,
		    pr_state = CASE WHEN ? != '' THEN ? ELSE pr_state END,
		    ci_status = CASE WHEN ? != '' THEN ? ELSE ci_status END,
		    status = CASE WHEN ? != '' THEN ? ELSE status END,
		    updated_at = ?
		WHERE id = ?
	`, prURL, prURL, prNumber, prNumber, prState, prState, ciStatus, ciStatus, status, status, now, id)
	if err != nil {
		return nil, err
	}
	return s.GetWorktree(ctx, id)
}

func (s *Store) MarkWorktreeStatus(ctx context.Context, id, status string) error {
	now := time.Now().UnixMilli()
	archivedAt := int64(0)
	if status == "removed" {
		archivedAt = now
	}
	_, err := s.mainDB.ExecContext(ctx, `
		UPDATE worktrees
		SET status = ?, updated_at = ?, archived_at = CASE WHEN ? > 0 THEN ? ELSE archived_at END
		WHERE id = ?
	`, status, now, archivedAt, archivedAt, id)
	return err
}

func (s *Store) TouchWorktreeUsed(ctx context.Context, id string) {
	if strings.TrimSpace(id) == "" {
		return
	}
	now := time.Now().UnixMilli()
	_, _ = s.mainDB.ExecContext(ctx, `UPDATE worktrees SET last_used_at = ?, updated_at = ? WHERE id = ?`, now, now, id)
}

// UnbindWorktreeSessions detaches any sessions pointing at worktreeID back to repoRootPath.
func (s *Store) UnbindWorktreeSessions(ctx context.Context, worktreeID, repoRootPath string) ([]SessionRecord, error) {
	sessions, err := s.ListSessionsByWorktree(ctx, worktreeID)
	if err != nil {
		return nil, err
	}
	if len(sessions) == 0 {
		return nil, nil
	}
	now := time.Now().UnixMilli()
	_, err = s.mainDB.ExecContext(ctx, `
		UPDATE sessions
		SET worktree_id = '',
		    workspace_path = CASE WHEN project_path != '' THEN project_path ELSE ? END,
		    updated_at = ?
		WHERE worktree_id = ?
	`, repoRootPath, now, worktreeID)
	if err != nil {
		return nil, err
	}
	out := make([]SessionRecord, 0, len(sessions))
	for _, sess := range sessions {
		if updated, gErr := s.GetSession(ctx, sess.ID); gErr == nil && updated != nil {
			out = append(out, *updated)
		}
	}
	return out, nil
}

// IsWorktreeNotFound reports whether err is sql.ErrNoRows.
func IsWorktreeNotFound(err error) bool {
	return err == sql.ErrNoRows
}
