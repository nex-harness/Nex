package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// AppPluginRecord stores an installed external Nex App Plugin (.nexapp or mounted dir).
type AppPluginRecord struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Version      string          `json:"version"`
	Description  string          `json:"description"`
	Icon         string          `json:"icon,omitempty"`
	Runtime      string          `json:"runtime"`
	SourceKind   string          `json:"source_kind"` // "dir" | "archive"
	SourcePath   string          `json:"source_path,omitempty"`
	InstallDir   string          `json:"install_dir"`
	ManifestJSON json.RawMessage `json:"manifest"`
	Enabled      bool            `json:"enabled"`
	Config       map[string]any  `json:"config"`
	HasSecrets   map[string]bool `json:"has_secrets"`
	LastStatus   string          `json:"last_status,omitempty"`
	LastError    string          `json:"last_error,omitempty"`
	LastRunAt    int64           `json:"last_run_at"`
	CreatedAt    int64           `json:"created_at"`
	UpdatedAt    int64           `json:"updated_at"`
}

func (s *Store) decodeAppPluginSecrets(enc string) (map[string]string, error) {
	if strings.TrimSpace(enc) == "" {
		return map[string]string{}, nil
	}
	plain, err := s.DecryptSecret(enc)
	if err != nil {
		return nil, err
	}
	var out map[string]string
	if err := json.Unmarshal([]byte(plain), &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]string{}
	}
	return out, nil
}

func scanAppPluginRow(
	s *Store,
	id, name, version, description, icon, runtime, sourceKind, sourcePath, installDir, manifestJSON string,
	enabledInt int,
	configJSON, secretsEnc, lastStatus, lastError string,
	lastRunAt, createdAt, updatedAt int64,
) AppPluginRecord {
	if strings.TrimSpace(manifestJSON) == "" {
		manifestJSON = "{}"
	}
	rec := AppPluginRecord{
		ID:           id,
		Name:         name,
		Version:      version,
		Description:  description,
		Icon:         icon,
		Runtime:      runtime,
		SourceKind:   sourceKind,
		SourcePath:   sourcePath,
		InstallDir:   installDir,
		ManifestJSON: json.RawMessage(manifestJSON),
		Enabled:      enabledInt != 0,
		Config:       map[string]any{},
		HasSecrets:   map[string]bool{},
		LastStatus:   lastStatus,
		LastError:    lastError,
		LastRunAt:    lastRunAt,
		CreatedAt:    createdAt,
		UpdatedAt:    updatedAt,
	}
	if strings.TrimSpace(configJSON) != "" {
		_ = json.Unmarshal([]byte(configJSON), &rec.Config)
		if rec.Config == nil {
			rec.Config = map[string]any{}
		}
	}
	if secMap, err := s.decodeAppPluginSecrets(secretsEnc); err == nil {
		for k, v := range secMap {
			if strings.TrimSpace(v) != "" {
				rec.HasSecrets[k] = true
			}
		}
	}
	return rec
}

// ListAppPlugins lists all installed app plugins ordered by created_at ascending.
func (s *Store) ListAppPlugins(ctx context.Context) ([]AppPluginRecord, error) {
	rows, err := s.mainDB.QueryContext(ctx, `
		SELECT id, name, version, description, icon, runtime, source_kind, source_path, install_dir,
		       manifest_json, enabled, config_json, secrets_enc_json, last_status, last_error,
		       last_run_at, created_at, updated_at
		FROM app_plugins
		ORDER BY created_at ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]AppPluginRecord, 0)
	for rows.Next() {
		var id, name, version, desc, icon, rt, srcKind, srcPath, instDir, manJSON, cfgJSON, secEnc, lastStatus, lastErr string
		var enabledInt int
		var lastRunAt, createdAt, updatedAt int64
		if err := rows.Scan(
			&id, &name, &version, &desc, &icon, &rt, &srcKind, &srcPath, &instDir,
			&manJSON, &enabledInt, &cfgJSON, &secEnc, &lastStatus, &lastErr,
			&lastRunAt, &createdAt, &updatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, scanAppPluginRow(s, id, name, version, desc, icon, rt, srcKind, srcPath, instDir, manJSON, enabledInt, cfgJSON, secEnc, lastStatus, lastErr, lastRunAt, createdAt, updatedAt))
	}
	return out, rows.Err()
}

// GetAppPlugin fetches a single installed app plugin by ID without plaintext secrets.
func (s *Store) GetAppPlugin(ctx context.Context, id string) (*AppPluginRecord, error) {
	var name, version, desc, icon, rt, srcKind, srcPath, instDir, manJSON, cfgJSON, secEnc, lastStatus, lastErr string
	var enabledInt int
	var lastRunAt, createdAt, updatedAt int64
	err := s.mainDB.QueryRowContext(ctx, `
		SELECT name, version, description, icon, runtime, source_kind, source_path, install_dir,
		       manifest_json, enabled, config_json, secrets_enc_json, last_status, last_error,
		       last_run_at, created_at, updated_at
		FROM app_plugins WHERE id = ?`, id).Scan(
		&name, &version, &desc, &icon, &rt, &srcKind, &srcPath, &instDir,
		&manJSON, &enabledInt, &cfgJSON, &secEnc, &lastStatus, &lastErr,
		&lastRunAt, &createdAt, &updatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec := scanAppPluginRow(s, id, name, version, desc, icon, rt, srcKind, srcPath, instDir, manJSON, enabledInt, cfgJSON, secEnc, lastStatus, lastErr, lastRunAt, createdAt, updatedAt)
	return &rec, nil
}

// DecryptAppPluginSecrets decrypts stored secrets for internal plugin execution.
func (s *Store) DecryptAppPluginSecrets(ctx context.Context, id string) (map[string]string, error) {
	var secEnc string
	err := s.mainDB.QueryRowContext(ctx, `SELECT secrets_enc_json FROM app_plugins WHERE id = ?`, id).Scan(&secEnc)
	if errors.Is(err, sql.ErrNoRows) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	return s.decodeAppPluginSecrets(secEnc)
}

// UpsertAppPlugin creates or updates an app plugin record, preserving existing secrets unless overridden with non-empty values.
func (s *Store) UpsertAppPlugin(ctx context.Context, rec AppPluginRecord, newSecrets map[string]string) error {
	now := time.Now().UnixMilli()
	if rec.Runtime == "" {
		rec.Runtime = "js"
	}
	if rec.SourceKind == "" {
		rec.SourceKind = "dir"
	}
	if len(rec.ManifestJSON) == 0 {
		rec.ManifestJSON = json.RawMessage("{}")
	}
	if rec.Config == nil {
		rec.Config = map[string]any{}
	}
	if rec.CreatedAt == 0 {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now

	var existingSecEnc string
	var existingCreatedAt int64
	err := s.mainDB.QueryRowContext(ctx, `SELECT secrets_enc_json, created_at FROM app_plugins WHERE id = ?`, rec.ID).Scan(&existingSecEnc, &existingCreatedAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if existingCreatedAt > 0 {
		rec.CreatedAt = existingCreatedAt
	}

	mergedSecrets, err := s.decodeAppPluginSecrets(existingSecEnc)
	if err != nil {
		mergedSecrets = map[string]string{}
	}
	for k, v := range newSecrets {
		trimmed := strings.TrimSpace(v)
		if trimmed != "" {
			mergedSecrets[k] = trimmed
		}
	}

	var secretsEnc string
	if len(mergedSecrets) > 0 {
		secRaw, mErr := json.Marshal(mergedSecrets)
		if mErr != nil {
			return mErr
		}
		secretsEnc, mErr = s.EncryptSecret(string(secRaw))
		if mErr != nil {
			return mErr
		}
	}

	cfgBytes, err := json.Marshal(rec.Config)
	if err != nil {
		return err
	}
	enabledInt := 0
	if rec.Enabled {
		enabledInt = 1
	}

	_, err = s.mainDB.ExecContext(ctx, `
		INSERT INTO app_plugins (
			id, name, version, description, icon, runtime, source_kind, source_path, install_dir,
			manifest_json, enabled, config_json, secrets_enc_json, last_status, last_error,
			last_run_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			version = excluded.version,
			description = excluded.description,
			icon = excluded.icon,
			runtime = excluded.runtime,
			source_kind = excluded.source_kind,
			source_path = excluded.source_path,
			install_dir = excluded.install_dir,
			manifest_json = excluded.manifest_json,
			enabled = excluded.enabled,
			config_json = excluded.config_json,
			secrets_enc_json = excluded.secrets_enc_json,
			updated_at = excluded.updated_at`,
		rec.ID, rec.Name, rec.Version, rec.Description, rec.Icon, rec.Runtime, rec.SourceKind, rec.SourcePath, rec.InstallDir,
		string(rec.ManifestJSON), enabledInt, string(cfgBytes), secretsEnc, rec.LastStatus, rec.LastError,
		rec.LastRunAt, rec.CreatedAt, rec.UpdatedAt,
	)
	return err
}

// UpdateAppPluginStatus records runtime execution status for an app plugin.
func (s *Store) UpdateAppPluginStatus(ctx context.Context, id, status, lastErr string, lastRunAt int64) error {
	_, err := s.mainDB.ExecContext(ctx, `
		UPDATE app_plugins
		SET last_status = ?,
		    last_error = ?,
		    last_run_at = CASE WHEN ? > 0 THEN ? ELSE last_run_at END,
		    updated_at = ?
		WHERE id = ?`,
		status, lastErr, lastRunAt, lastRunAt, time.Now().UnixMilli(), id,
	)
	return err
}

// DeleteAppPlugin removes an installed app plugin and all its KV entries.
func (s *Store) DeleteAppPlugin(ctx context.Context, id string) error {
	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM app_plugin_kv WHERE plugin_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM app_plugins WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// GetAppPluginKV fetches one JSON value from plugin-isolated KV storage.
func (s *Store) GetAppPluginKV(ctx context.Context, pluginID, key string) (json.RawMessage, bool, error) {
	var val string
	err := s.mainDB.QueryRowContext(ctx, `SELECT value_json FROM app_plugin_kv WHERE plugin_id = ? AND key = ?`, pluginID, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return json.RawMessage(val), true, nil
}

// SetAppPluginKV stores a JSON value in plugin-isolated KV storage.
func (s *Store) SetAppPluginKV(ctx context.Context, pluginID, key string, val json.RawMessage) error {
	if len(val) == 0 {
		val = json.RawMessage("null")
	}
	_, err := s.mainDB.ExecContext(ctx, `
		INSERT INTO app_plugin_kv (plugin_id, key, value_json, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(plugin_id, key) DO UPDATE SET
			value_json = excluded.value_json,
			updated_at = excluded.updated_at`,
		pluginID, key, string(val), time.Now().UnixMilli(),
	)
	return err
}

// DeleteAppPluginKV removes a key from plugin-isolated KV storage.
func (s *Store) DeleteAppPluginKV(ctx context.Context, pluginID, key string) error {
	_, err := s.mainDB.ExecContext(ctx, `DELETE FROM app_plugin_kv WHERE plugin_id = ? AND key = ?`, pluginID, key)
	return err
}

// ListAppPluginKV returns all key-value JSON entries for a plugin.
func (s *Store) ListAppPluginKV(ctx context.Context, pluginID string) (map[string]json.RawMessage, error) {
	rows, err := s.mainDB.QueryContext(ctx, `SELECT key, value_json FROM app_plugin_kv WHERE plugin_id = ?`, pluginID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]json.RawMessage)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = json.RawMessage(v)
	}
	return out, rows.Err()
}
