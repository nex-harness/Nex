package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// AppPluginRecord stores an installed or builtin Nex App Plugin.
type AppPluginRecord struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	Version          string          `json:"version"`
	Description      string          `json:"description"`
	Icon             string          `json:"icon,omitempty"`
	Runtime          string          `json:"runtime"`
	Builtin          bool            `json:"builtin"`
	Targets          []string        `json:"targets"`
	Provides         []string        `json:"provides"`
	Scope            string          `json:"scope"` // "global" | "runners"
	AllowedRunnerIDs []string        `json:"allowed_runner_ids,omitempty"`
	SourceKind       string          `json:"source_kind"` // "dir" | "archive" | "builtin"
	SourcePath       string          `json:"source_path,omitempty"`
	InstallDir       string          `json:"install_dir"`
	ManifestJSON     json.RawMessage `json:"manifest"`
	Enabled          bool            `json:"enabled"`
	Config           map[string]any  `json:"config"`
	HasSecrets       map[string]bool `json:"has_secrets"`
	LastStatus       string          `json:"last_status,omitempty"`
	LastError        string          `json:"last_error,omitempty"`
	LastRunAt        int64           `json:"last_run_at"`
	CreatedAt        int64           `json:"created_at"`
	UpdatedAt        int64           `json:"updated_at"`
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

func decodeStringSliceJSON(raw string) []string {
	var out []string
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	if out == nil {
		return []string{}
	}
	return out
}

func encodeStringSliceJSON(items []string) string {
	if len(items) == 0 {
		return "[]"
	}
	clean := make([]string, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		t := strings.TrimSpace(item)
		if t != "" && !seen[t] {
			seen[t] = true
			clean = append(clean, t)
		}
	}
	if len(clean) == 0 {
		return "[]"
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func scanAppPluginRow(
	s *Store,
	id, name, version, description, icon, runtime string,
	builtinInt int,
	targetsJSON, providesJSON, scope, allowedRunnersJSON string,
	sourceKind, sourcePath, installDir, manifestJSON string,
	enabledInt int,
	configJSON, secretsEnc, lastStatus, lastError string,
	lastRunAt, createdAt, updatedAt int64,
) AppPluginRecord {
	if strings.TrimSpace(manifestJSON) == "" {
		manifestJSON = "{}"
	}
	if strings.TrimSpace(scope) == "" {
		scope = "global"
	}
	rec := AppPluginRecord{
		ID:               id,
		Name:             name,
		Version:          version,
		Description:      description,
		Icon:             icon,
		Runtime:          runtime,
		Builtin:          builtinInt != 0,
		Targets:          decodeStringSliceJSON(targetsJSON),
		Provides:         decodeStringSliceJSON(providesJSON),
		Scope:            scope,
		AllowedRunnerIDs: decodeStringSliceJSON(allowedRunnersJSON),
		SourceKind:       sourceKind,
		SourcePath:       sourcePath,
		InstallDir:       installDir,
		ManifestJSON:     json.RawMessage(manifestJSON),
		Enabled:          enabledInt != 0,
		Config:           map[string]any{},
		HasSecrets:       map[string]bool{},
		LastStatus:       lastStatus,
		LastError:        lastError,
		LastRunAt:        lastRunAt,
		CreatedAt:        createdAt,
		UpdatedAt:        updatedAt,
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

// ListAppPlugins lists all installed and builtin app plugins ordered by builtin desc, created_at asc.
func (s *Store) ListAppPlugins(ctx context.Context) ([]AppPluginRecord, error) {
	rows, err := s.mainDB.QueryContext(ctx, `
		SELECT id, name, version, description, icon, runtime,
		       builtin, targets_json, provides_json, scope, allowed_runners_json,
		       source_kind, source_path, install_dir,
		       manifest_json, enabled, config_json, secrets_enc_json, last_status, last_error,
		       last_run_at, created_at, updated_at
		FROM app_plugins
		ORDER BY builtin DESC, created_at ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]AppPluginRecord, 0)
	for rows.Next() {
		var id, name, version, desc, icon, rt, targetsJSON, providesJSON, scope, allowedJSON, srcKind, srcPath, instDir, manJSON, cfgJSON, secEnc, lastStatus, lastErr string
		var builtinInt, enabledInt int
		var lastRunAt, createdAt, updatedAt int64
		if err := rows.Scan(
			&id, &name, &version, &desc, &icon, &rt,
			&builtinInt, &targetsJSON, &providesJSON, &scope, &allowedJSON,
			&srcKind, &srcPath, &instDir,
			&manJSON, &enabledInt, &cfgJSON, &secEnc, &lastStatus, &lastErr,
			&lastRunAt, &createdAt, &updatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, scanAppPluginRow(s, id, name, version, desc, icon, rt, builtinInt, targetsJSON, providesJSON, scope, allowedJSON, srcKind, srcPath, instDir, manJSON, enabledInt, cfgJSON, secEnc, lastStatus, lastErr, lastRunAt, createdAt, updatedAt))
	}
	return out, rows.Err()
}

// GetAppPlugin fetches a single installed or builtin app plugin by ID without plaintext secrets.
func (s *Store) GetAppPlugin(ctx context.Context, id string) (*AppPluginRecord, error) {
	var name, version, desc, icon, rt, targetsJSON, providesJSON, scope, allowedJSON, srcKind, srcPath, instDir, manJSON, cfgJSON, secEnc, lastStatus, lastErr string
	var builtinInt, enabledInt int
	var lastRunAt, createdAt, updatedAt int64
	err := s.mainDB.QueryRowContext(ctx, `
		SELECT name, version, description, icon, runtime,
		       builtin, targets_json, provides_json, scope, allowed_runners_json,
		       source_kind, source_path, install_dir,
		       manifest_json, enabled, config_json, secrets_enc_json, last_status, last_error,
		       last_run_at, created_at, updated_at
		FROM app_plugins WHERE id = ?`, id).Scan(
		&name, &version, &desc, &icon, &rt,
		&builtinInt, &targetsJSON, &providesJSON, &scope, &allowedJSON,
		&srcKind, &srcPath, &instDir,
		&manJSON, &enabledInt, &cfgJSON, &secEnc, &lastStatus, &lastErr,
		&lastRunAt, &createdAt, &updatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec := scanAppPluginRow(s, id, name, version, desc, icon, rt, builtinInt, targetsJSON, providesJSON, scope, allowedJSON, srcKind, srcPath, instDir, manJSON, enabledInt, cfgJSON, secEnc, lastStatus, lastErr, lastRunAt, createdAt, updatedAt)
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
	if rec.Scope == "" {
		rec.Scope = "global"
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
	builtinInt := 0
	if rec.Builtin {
		builtinInt = 1
	}
	enabledInt := 0
	if rec.Enabled {
		enabledInt = 1
	}
	targetsJSON := encodeStringSliceJSON(rec.Targets)
	providesJSON := encodeStringSliceJSON(rec.Provides)
	allowedJSON := encodeStringSliceJSON(rec.AllowedRunnerIDs)

	_, err = s.mainDB.ExecContext(ctx, `
		INSERT INTO app_plugins (
			id, name, version, description, icon, runtime,
			builtin, targets_json, provides_json, scope, allowed_runners_json,
			source_kind, source_path, install_dir,
			manifest_json, enabled, config_json, secrets_enc_json, last_status, last_error,
			last_run_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			version = excluded.version,
			description = excluded.description,
			icon = excluded.icon,
			runtime = excluded.runtime,
			builtin = excluded.builtin,
			targets_json = excluded.targets_json,
			provides_json = excluded.provides_json,
			scope = excluded.scope,
			allowed_runners_json = excluded.allowed_runners_json,
			source_kind = excluded.source_kind,
			source_path = excluded.source_path,
			install_dir = excluded.install_dir,
			manifest_json = excluded.manifest_json,
			enabled = excluded.enabled,
			config_json = excluded.config_json,
			secrets_enc_json = excluded.secrets_enc_json,
			updated_at = excluded.updated_at`,
		rec.ID, rec.Name, rec.Version, rec.Description, rec.Icon, rec.Runtime,
		builtinInt, targetsJSON, providesJSON, rec.Scope, allowedJSON,
		rec.SourceKind, rec.SourcePath, rec.InstallDir,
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

const pluginCatalogSourcesKVKey = "plugin_catalog_sources"

// PluginCatalogSource configures a remote plugin marketplace catalog URL.
type PluginCatalogSource struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	URL       string `json:"url"`
	Enabled   bool   `json:"enabled"`
	Builtin   bool   `json:"builtin,omitempty"`
	CreatedAt int64  `json:"created_at,omitempty"`
}

// GetPluginCatalogSources loads configured plugin catalog sources from kv_settings.
// exists is false when the user has not persisted any custom source list yet.
func (s *Store) GetPluginCatalogSources(ctx context.Context) (sources []PluginCatalogSource, exists bool, err error) {
	var raw string
	err = s.mainDB.QueryRowContext(ctx, `SELECT value_json FROM kv_settings WHERE key = ?`, pluginCatalogSourcesKVKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var out []PluginCatalogSource
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, true, err
	}
	if out == nil {
		out = []PluginCatalogSource{}
	}
	return out, true, nil
}

// SavePluginCatalogSources persists the configured plugin catalog sources list into kv_settings.
func (s *Store) SavePluginCatalogSources(ctx context.Context, sources []PluginCatalogSource) error {
	if sources == nil {
		sources = []PluginCatalogSource{}
	}
	b, err := json.Marshal(sources)
	if err != nil {
		return err
	}
	_, err = s.mainDB.ExecContext(ctx, `
		INSERT INTO kv_settings (key, value_json, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json, updated_at = excluded.updated_at`,
		pluginCatalogSourcesKVKey, string(b), time.Now().UnixMilli(),
	)
	return err
}
