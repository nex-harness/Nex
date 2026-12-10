package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// TeamTaskRecord represents a shared task item coordinated across a root Teamwork session and its workers.
type TeamTaskRecord struct {
	ID                string   `json:"id"`
	RootSessionID     string   `json:"root_session_id"`
	Title             string   `json:"title"`
	Description       string   `json:"description,omitempty"`
	Status            string   `json:"status"` // "pending" | "in_progress" | "completed" | "failed" | "blocked"
	AssigneeRunnerID  string   `json:"assignee_runner_id,omitempty"`
	AssigneeSessionID string   `json:"assignee_session_id,omitempty"`
	DependsOn         []string `json:"depends_on,omitempty"`
	ResultSummary     string   `json:"result_summary,omitempty"`
	CreatedAt         int64    `json:"created_at"`
	UpdatedAt         int64    `json:"updated_at"`
}

// TeamMailRecord represents a peer message posted in the shared Teamwork mailbox.
type TeamMailRecord struct {
	ID            string `json:"id"`
	RootSessionID string `json:"root_session_id"`
	FromSessionID string `json:"from_session_id"`
	FromRunnerID  string `json:"from_runner_id,omitempty"`
	ToSessionID   string `json:"to_session_id,omitempty"`
	ToRole        string `json:"to_role,omitempty"`
	Subject       string `json:"subject,omitempty"`
	Body          string `json:"body"`
	ReadAt        int64  `json:"read_at,omitempty"`
	CreatedAt     int64  `json:"created_at"`
}

func normalizeTeamTaskStatus(s string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(s))
	if v == "" {
		return "pending", nil
	}
	switch v {
	case "pending", "in_progress", "completed", "failed", "blocked":
		return v, nil
	default:
		return "", fmt.Errorf("invalid team task status %q", s)
	}
}

func (s *Store) CreateTeamTask(ctx context.Context, t TeamTaskRecord) (*TeamTaskRecord, error) {
	if strings.TrimSpace(t.RootSessionID) == "" || strings.TrimSpace(t.Title) == "" {
		return nil, errors.New("root_session_id and title are required")
	}
	status, err := normalizeTeamTaskStatus(t.Status)
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	if strings.TrimSpace(t.ID) == "" {
		t.ID = "tt_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	}
	t.Status = status
	t.CreatedAt = now
	t.UpdatedAt = now
	depsBytes, _ := json.Marshal(t.DependsOn)
	if len(depsBytes) == 0 || string(depsBytes) == "null" {
		depsBytes = []byte("[]")
	}

	_, err = s.mainDB.ExecContext(ctx, `
		INSERT INTO team_tasks (
			id, root_session_id, title, description, status,
			assignee_runner_id, assignee_session_id, depends_on_json, result_summary,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, t.ID, t.RootSessionID, strings.TrimSpace(t.Title), strings.TrimSpace(t.Description), t.Status,
		t.AssigneeRunnerID, t.AssigneeSessionID, string(depsBytes), strings.TrimSpace(t.ResultSummary),
		t.CreatedAt, t.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *Store) UpdateTeamTask(ctx context.Context, id string, status, assigneeRunner, assigneeSession, resultSummary *string) (*TeamTaskRecord, error) {
	if strings.TrimSpace(id) == "" {
		return nil, errors.New("task_id is required")
	}
	var sets []string
	var args []any
	if status != nil {
		st, err := normalizeTeamTaskStatus(*status)
		if err != nil {
			return nil, err
		}
		sets = append(sets, "status = ?")
		args = append(args, st)
	}
	if assigneeRunner != nil {
		sets = append(sets, "assignee_runner_id = ?")
		args = append(args, *assigneeRunner)
	}
	if assigneeSession != nil {
		sets = append(sets, "assignee_session_id = ?")
		args = append(args, *assigneeSession)
	}
	if resultSummary != nil {
		sets = append(sets, "result_summary = ?")
		args = append(args, strings.TrimSpace(*resultSummary))
	}
	now := time.Now().UnixMilli()
	sets = append(sets, "updated_at = ?")
	args = append(args, now, id)

	res, err := s.mainDB.ExecContext(ctx, `UPDATE team_tasks SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return nil, sql.ErrNoRows
	}
	return s.GetTeamTask(ctx, id)
}

func (s *Store) GetTeamTask(ctx context.Context, id string) (*TeamTaskRecord, error) {
	var t TeamTaskRecord
	var depsStr string
	err := s.mainDB.QueryRowContext(ctx, `
		SELECT id, root_session_id, title, description, status,
		       assignee_runner_id, assignee_session_id, depends_on_json, result_summary,
		       created_at, updated_at
		FROM team_tasks WHERE id = ?
	`, id).Scan(&t.ID, &t.RootSessionID, &t.Title, &t.Description, &t.Status,
		&t.AssigneeRunnerID, &t.AssigneeSessionID, &depsStr, &t.ResultSummary,
		&t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(depsStr), &t.DependsOn)
	return &t, nil
}

func (s *Store) ListTeamTasks(ctx context.Context, rootSessionID string) ([]TeamTaskRecord, error) {
	rows, err := s.mainDB.QueryContext(ctx, `
		SELECT id, root_session_id, title, description, status,
		       assignee_runner_id, assignee_session_id, depends_on_json, result_summary,
		       created_at, updated_at
		FROM team_tasks WHERE root_session_id = ? ORDER BY created_at ASC
	`, rootSessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TeamTaskRecord{}
	for rows.Next() {
		var t TeamTaskRecord
		var depsStr string
		if err := rows.Scan(&t.ID, &t.RootSessionID, &t.Title, &t.Description, &t.Status,
			&t.AssigneeRunnerID, &t.AssigneeSessionID, &depsStr, &t.ResultSummary,
			&t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(depsStr), &t.DependsOn)
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) SendTeamMail(ctx context.Context, m TeamMailRecord) (*TeamMailRecord, error) {
	if strings.TrimSpace(m.RootSessionID) == "" || strings.TrimSpace(m.Body) == "" {
		return nil, errors.New("root_session_id and body are required")
	}
	if strings.TrimSpace(m.ID) == "" {
		m.ID = "tm_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	}
	m.CreatedAt = time.Now().UnixMilli()
	_, err := s.mainDB.ExecContext(ctx, `
		INSERT INTO team_mailbox (
			id, root_session_id, from_session_id, from_runner_id,
			to_session_id, to_role, subject, body, read_at, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, m.ID, m.RootSessionID, m.FromSessionID, m.FromRunnerID,
		m.ToSessionID, m.ToRole, strings.TrimSpace(m.Subject), m.Body, m.ReadAt, m.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func (s *Store) ListTeamMail(ctx context.Context, rootSessionID, toSessionID, toRole string, unreadOnly bool) ([]TeamMailRecord, error) {
	q := `SELECT id, root_session_id, from_session_id, from_runner_id,
	             to_session_id, to_role, subject, body, read_at, created_at
	      FROM team_mailbox WHERE root_session_id = ?`
	args := []any{rootSessionID}
	if toSessionID != "" || toRole != "" {
		var ors []string
		if toSessionID != "" {
			ors = append(ors, "to_session_id = ?")
			args = append(args, toSessionID)
		}
		if toRole != "" {
			ors = append(ors, "to_role = ?")
			args = append(args, toRole)
		}
		ors = append(ors, "(to_session_id = '' AND to_role = '')")
		q += " AND (" + strings.Join(ors, " OR ") + ")"
	}
	if unreadOnly {
		q += " AND read_at = 0"
	}
	q += " ORDER BY created_at ASC"

	rows, err := s.mainDB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TeamMailRecord{}
	for rows.Next() {
		var m TeamMailRecord
		if err := rows.Scan(&m.ID, &m.RootSessionID, &m.FromSessionID, &m.FromRunnerID,
			&m.ToSessionID, &m.ToRole, &m.Subject, &m.Body, &m.ReadAt, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) MarkTeamMailRead(ctx context.Context, mailID string) error {
	if strings.TrimSpace(mailID) == "" {
		return errors.New("mail_id is required")
	}
	res, err := s.mainDB.ExecContext(ctx, `UPDATE team_mailbox SET read_at = ? WHERE id = ?`, time.Now().UnixMilli(), mailID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DetachSession promotes a child subagent session into a top-level standalone conversation.
func (s *Store) DetachSession(ctx context.Context, sessionID string) (*SessionRecord, error) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, errors.New("session_id is required")
	}
	now := time.Now().UnixMilli()
	res, err := s.mainDB.ExecContext(ctx, `
		UPDATE sessions
		SET parent_session_id = '', parent_tool_call_id = '', depth = 0, updated_at = ?
		WHERE id = ?
	`, now, sessionID)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return nil, sql.ErrNoRows
	}
	return s.GetSession(ctx, sessionID)
}
