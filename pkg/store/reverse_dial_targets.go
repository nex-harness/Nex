package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ReverseDialTargetRecord represents a Server -> Runner active dial target (created either by SSH deploy
// with connection_mode="server_to_runner" or manually via Settings -> Runners).
type ReverseDialTargetRecord struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	RunnerID        string `json:"runner_id,omitempty"`
	SSHTargetID     string `json:"ssh_target_id,omitempty"`
	DialAddr        string `json:"dial_addr"`
	ExpectedFP      string `json:"expected_fp,omitempty"`
	Enabled         bool   `json:"enabled"`
	LastStatus      string `json:"last_status"` // "idle" | "connecting" | "connected" | "error"
	LastError       string `json:"last_error,omitempty"`
	LastConnectedAt int64  `json:"last_connected_at,omitempty"`
	CreatedAt       int64  `json:"created_at"`
	UpdatedAt       int64  `json:"updated_at"`
}

func (s *Store) UpsertReverseDialTarget(ctx context.Context, rec ReverseDialTargetRecord) (ReverseDialTargetRecord, error) {
	now := time.Now().UnixMilli()
	rec.ID = strings.TrimSpace(rec.ID)
	rec.DialAddr = strings.TrimSpace(rec.DialAddr)
	if rec.DialAddr == "" {
		return ReverseDialTargetRecord{}, errors.New("store: dial_addr is required")
	}
	if rec.ID == "" {
		rec.ID = "rdt_" + uuid.NewString()[:8]
	}
	rec.Name = strings.TrimSpace(rec.Name)
	if rec.Name == "" {
		rec.Name = rec.DialAddr
	}
	rec.RunnerID = strings.TrimSpace(rec.RunnerID)
	rec.SSHTargetID = strings.TrimSpace(rec.SSHTargetID)
	rec.ExpectedFP = strings.ToLower(strings.TrimSpace(rec.ExpectedFP))
	if strings.TrimSpace(rec.LastStatus) == "" {
		rec.LastStatus = "idle"
	}

	if prev, err := s.GetReverseDialTarget(ctx, rec.ID); err == nil && prev != nil {
		if rec.CreatedAt == 0 {
			rec.CreatedAt = prev.CreatedAt
		}
		if rec.LastConnectedAt == 0 {
			rec.LastConnectedAt = prev.LastConnectedAt
		}
		if rec.ExpectedFP == "" && prev.ExpectedFP != "" && prev.DialAddr == rec.DialAddr {
			rec.ExpectedFP = prev.ExpectedFP
		}
	}
	if rec.CreatedAt == 0 {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now

	enabledInt := 0
	if rec.Enabled {
		enabledInt = 1
	}

	_, err := s.mainDB.ExecContext(ctx, `
		INSERT INTO reverse_dial_targets (
			id, name, runner_id, ssh_target_id, dial_addr, expected_fp,
			enabled, last_status, last_error, last_connected_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			runner_id = excluded.runner_id,
			ssh_target_id = excluded.ssh_target_id,
			dial_addr = excluded.dial_addr,
			expected_fp = excluded.expected_fp,
			enabled = excluded.enabled,
			last_status = excluded.last_status,
			last_error = excluded.last_error,
			last_connected_at = excluded.last_connected_at,
			updated_at = excluded.updated_at
	`,
		rec.ID, rec.Name, rec.RunnerID, rec.SSHTargetID, rec.DialAddr, rec.ExpectedFP,
		enabledInt, rec.LastStatus, rec.LastError, rec.LastConnectedAt, rec.CreatedAt, rec.UpdatedAt,
	)
	return rec, err
}

func (s *Store) GetReverseDialTarget(ctx context.Context, id string) (*ReverseDialTargetRecord, error) {
	var r ReverseDialTargetRecord
	var enabledInt int
	err := s.mainDB.QueryRowContext(ctx, `
		SELECT id, name, runner_id, ssh_target_id, dial_addr, expected_fp,
		       enabled, last_status, last_error, last_connected_at, created_at, updated_at
		FROM reverse_dial_targets WHERE id = ?
	`, strings.TrimSpace(id)).Scan(
		&r.ID, &r.Name, &r.RunnerID, &r.SSHTargetID, &r.DialAddr, &r.ExpectedFP,
		&enabledInt, &r.LastStatus, &r.LastError, &r.LastConnectedAt, &r.CreatedAt, &r.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	r.Enabled = enabledInt != 0
	return &r, nil
}

func (s *Store) GetReverseDialTargetBySSHTarget(ctx context.Context, sshTargetID string) (*ReverseDialTargetRecord, error) {
	var r ReverseDialTargetRecord
	var enabledInt int
	err := s.mainDB.QueryRowContext(ctx, `
		SELECT id, name, runner_id, ssh_target_id, dial_addr, expected_fp,
		       enabled, last_status, last_error, last_connected_at, created_at, updated_at
		FROM reverse_dial_targets WHERE ssh_target_id = ? LIMIT 1
	`, strings.TrimSpace(sshTargetID)).Scan(
		&r.ID, &r.Name, &r.RunnerID, &r.SSHTargetID, &r.DialAddr, &r.ExpectedFP,
		&enabledInt, &r.LastStatus, &r.LastError, &r.LastConnectedAt, &r.CreatedAt, &r.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.Enabled = enabledInt != 0
	return &r, nil
}

// GetReverseDialTargetByRunner finds the reverse-dial target linked to runnerID.
func (s *Store) GetReverseDialTargetByRunner(ctx context.Context, runnerID string) (*ReverseDialTargetRecord, error) {
	runnerID = strings.TrimSpace(runnerID)
	if runnerID == "" {
		return nil, nil
	}
	var r ReverseDialTargetRecord
	var enabledInt int
	err := s.mainDB.QueryRowContext(ctx, `
		SELECT id, name, runner_id, ssh_target_id, dial_addr, expected_fp,
		       enabled, last_status, last_error, last_connected_at, created_at, updated_at
		FROM reverse_dial_targets WHERE runner_id = ? ORDER BY updated_at DESC LIMIT 1
	`, runnerID).Scan(
		&r.ID, &r.Name, &r.RunnerID, &r.SSHTargetID, &r.DialAddr, &r.ExpectedFP,
		&enabledInt, &r.LastStatus, &r.LastError, &r.LastConnectedAt, &r.CreatedAt, &r.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.Enabled = enabledInt != 0
	return &r, nil
}

func (s *Store) ListReverseDialTargets(ctx context.Context) ([]ReverseDialTargetRecord, error) {
	rows, err := s.mainDB.QueryContext(ctx, `
		SELECT id, name, runner_id, ssh_target_id, dial_addr, expected_fp,
		       enabled, last_status, last_error, last_connected_at, created_at, updated_at
		FROM reverse_dial_targets ORDER BY updated_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]ReverseDialTargetRecord, 0)
	for rows.Next() {
		var r ReverseDialTargetRecord
		var enabledInt int
		if err := rows.Scan(
			&r.ID, &r.Name, &r.RunnerID, &r.SSHTargetID, &r.DialAddr, &r.ExpectedFP,
			&enabledInt, &r.LastStatus, &r.LastError, &r.LastConnectedAt, &r.CreatedAt, &r.UpdatedAt,
		); err != nil {
			return nil, err
		}
		r.Enabled = enabledInt != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) UpdateReverseDialTargetStatus(ctx context.Context, id, status, lastErr string, connectedAt int64) error {
	now := time.Now().UnixMilli()
	if connectedAt > 0 {
		_, err := s.mainDB.ExecContext(ctx, `
			UPDATE reverse_dial_targets
			SET last_status = ?, last_error = ?, last_connected_at = ?, updated_at = ?
			WHERE id = ?
		`, status, lastErr, connectedAt, now, strings.TrimSpace(id))
		return err
	}
	_, err := s.mainDB.ExecContext(ctx, `
		UPDATE reverse_dial_targets
		SET last_status = ?, last_error = ?, updated_at = ?
		WHERE id = ?
	`, status, lastErr, now, strings.TrimSpace(id))
	return err
}

func (s *Store) PinReverseDialTargetIdentity(ctx context.Context, id, runnerID, expectedFP string) error {
	now := time.Now().UnixMilli()
	expectedFP = strings.ToLower(strings.TrimSpace(expectedFP))
	runnerID = strings.TrimSpace(runnerID)
	_, err := s.mainDB.ExecContext(ctx, `
		UPDATE reverse_dial_targets
		SET runner_id = CASE WHEN ? != '' THEN ? ELSE runner_id END,
		    expected_fp = CASE WHEN expected_fp = '' AND ? != '' THEN ? ELSE expected_fp END,
		    updated_at = ?
		WHERE id = ?
	`, runnerID, runnerID, expectedFP, expectedFP, now, strings.TrimSpace(id))
	return err
}

func (s *Store) DeleteReverseDialTarget(ctx context.Context, id string) error {
	_, err := s.mainDB.ExecContext(ctx, `DELETE FROM reverse_dial_targets WHERE id = ?`, strings.TrimSpace(id))
	return err
}

func (s *Store) DeleteReverseDialTargetsBySSHTarget(ctx context.Context, sshTargetID string) error {
	_, err := s.mainDB.ExecContext(ctx, `DELETE FROM reverse_dial_targets WHERE ssh_target_id = ?`, strings.TrimSpace(sshTargetID))
	return err
}
