package store

import (
	"context"
	"strings"
	"time"
)

// WorkflowRecord represents a server-managed workflow persisted in workflows_registry
// and synced to connected Runners via ConfigSnapshot.
type WorkflowRecord struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Title          string `json:"title,omitempty"`
	Description    string `json:"description"`
	Kind           string `json:"kind"` // "prompt" | "code"
	Body           string `json:"body"`
	ThinkingEffort string `json:"thinking_effort,omitempty"`
	PermissionMode string `json:"permission_mode,omitempty"`
	Enabled        bool   `json:"enabled"`
	UpdatedAt      int64  `json:"updated_at"`
}

func (s *Store) UpsertWorkflow(ctx context.Context, r WorkflowRecord) (WorkflowRecord, error) {
	if r.ID == "" {
		r.ID = newID("wf")
	}
	r.Name = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(r.Name), "/"))
	r.Name = strings.ReplaceAll(r.Name, " ", "-")
	if r.Kind != "code" {
		r.Kind = "prompt"
	}
	r.UpdatedAt = time.Now().UnixMilli()
	enabledInt := 0
	if r.Enabled {
		enabledInt = 1
	}
	_, err := s.mainDB.ExecContext(ctx, `
		INSERT INTO workflows_registry (id, name, title, description, kind, body, thinking_effort, permission_mode, enabled, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET
			title=excluded.title,
			description=excluded.description,
			kind=excluded.kind,
			body=excluded.body,
			thinking_effort=excluded.thinking_effort,
			permission_mode=excluded.permission_mode,
			enabled=excluded.enabled,
			updated_at=excluded.updated_at
	`, r.ID, r.Name, r.Title, r.Description, r.Kind, r.Body, r.ThinkingEffort, r.PermissionMode, enabledInt, r.UpdatedAt)
	if err != nil {
		return WorkflowRecord{}, err
	}
	return r, nil
}

func (s *Store) ListWorkflows(ctx context.Context) ([]WorkflowRecord, error) {
	rows, err := s.mainDB.QueryContext(ctx, `
		SELECT id, name, title, description, kind, body, thinking_effort, permission_mode, enabled, updated_at
		FROM workflows_registry ORDER BY name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]WorkflowRecord, 0)
	for rows.Next() {
		var r WorkflowRecord
		var enabled int
		if err := rows.Scan(&r.ID, &r.Name, &r.Title, &r.Description, &r.Kind, &r.Body, &r.ThinkingEffort, &r.PermissionMode, &enabled, &r.UpdatedAt); err != nil {
			return nil, err
		}
		r.Enabled = enabled == 1
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) DeleteWorkflow(ctx context.Context, idOrName string) error {
	key := strings.TrimSpace(idOrName)
	_, err := s.mainDB.ExecContext(ctx, `DELETE FROM workflows_registry WHERE id = ? OR name = ?`, key, key)
	return err
}
