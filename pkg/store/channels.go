package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// ChannelInstancePolicy configures security guardrails and defaults for a channel bot instance.
type ChannelInstancePolicy struct {
	AllowedRunners        []string `json:"allowed_runners,omitempty"`         // empty or ["*"] = all runners
	AllowedWorkspaces     []string `json:"allowed_workspaces,omitempty"`      // empty or ["*"] = all workspaces
	AllowedCommands       []string `json:"allowed_commands,omitempty"`        // empty = all standard commands
	MaxPermissionMode     string   `json:"max_permission_mode,omitempty"`     // "read_only" | "plan" | "interactive" | "full_access" (default "interactive")
	DefaultRunnerID       string   `json:"default_runner_id,omitempty"`
	DefaultWorkspacePath  string   `json:"default_workspace_path,omitempty"`
	DefaultProviderID     string   `json:"default_provider_id,omitempty"`
	DefaultModelID        string   `json:"default_model_id,omitempty"`
	DefaultPermissionMode string   `json:"default_permission_mode,omitempty"` // default "interactive"
	DefaultThinkingEffort string   `json:"default_thinking_effort,omitempty"` // default "off"
	ReplyMode             string   `json:"reply_mode,omitempty"`              // "summary" | "standard" | "verbose" | "streaming"
	AllowGroupThreads     bool     `json:"allow_group_threads,omitempty"`
}

// DefaultChannelInstancePolicy returns safe defaults for a newly created channel bot instance.
func DefaultChannelInstancePolicy() ChannelInstancePolicy {
	return ChannelInstancePolicy{
		AllowedRunners:        []string{"*"},
		AllowedWorkspaces:     []string{"*"},
		MaxPermissionMode:     "interactive",
		DefaultPermissionMode: "interactive",
		DefaultThinkingEffort: "off",
		ReplyMode:             "standard",
		AllowGroupThreads:     false,
	}
}

// NormalizeChannelInstancePolicy fills missing fields with safe defaults.
func NormalizeChannelInstancePolicy(p ChannelInstancePolicy) ChannelInstancePolicy {
	if len(p.AllowedRunners) == 0 {
		p.AllowedRunners = []string{"*"}
	}
	if len(p.AllowedWorkspaces) == 0 {
		p.AllowedWorkspaces = []string{"*"}
	}
	p.MaxPermissionMode = normalizeChannelPermMode(p.MaxPermissionMode, "interactive")
	p.DefaultPermissionMode = normalizeChannelPermMode(p.DefaultPermissionMode, "interactive")
	if channelPermRank(p.DefaultPermissionMode) > channelPermRank(p.MaxPermissionMode) {
		p.DefaultPermissionMode = p.MaxPermissionMode
	}
	if strings.TrimSpace(p.DefaultThinkingEffort) == "" {
		p.DefaultThinkingEffort = "off"
	}
	switch strings.ToLower(strings.TrimSpace(p.ReplyMode)) {
	case "summary", "standard", "verbose", "streaming":
		p.ReplyMode = strings.ToLower(strings.TrimSpace(p.ReplyMode))
	default:
		p.ReplyMode = "standard"
	}
	return p
}

func normalizeChannelPermMode(mode, fallback string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "read_only", "plan", "interactive", "full_access":
		return strings.ToLower(strings.TrimSpace(mode))
	default:
		return fallback
	}
}

func channelPermRank(mode string) int {
	switch mode {
	case "read_only":
		return 1
	case "plan":
		return 2
	case "interactive":
		return 3
	case "full_access":
		return 4
	default:
		return 3
	}
}

// ChannelInstanceRecord stores a configured bot instance backed by an im.channel plugin driver.
type ChannelInstanceRecord struct {
	ID             string                `json:"id"`
	PluginID       string                `json:"plugin_id"`
	Name           string                `json:"name"`
	Enabled        bool                  `json:"enabled"`
	Config         map[string]any        `json:"config"`
	HasSecrets     map[string]bool       `json:"has_secrets"`
	Policy         ChannelInstancePolicy `json:"policy"`
	TransportState map[string]any        `json:"transport_state,omitempty"`
	LastStatus     string                `json:"last_status,omitempty"` // "disabled" | "idle" | "polling" | "connected" | "webhook" | "error"
	LastError      string                `json:"last_error,omitempty"`
	LastEventAt    int64                 `json:"last_event_at"`
	CreatedAt      int64                 `json:"created_at"`
	UpdatedAt      int64                 `json:"updated_at"`
}

// ChannelBindingRecord links an external chat/thread to Nex session & draft configuration.
type ChannelBindingRecord struct {
	ID              string         `json:"id"`
	InstanceID      string         `json:"instance_id"`
	ChatKey         string         `json:"chat_key"`
	ChatType        string         `json:"chat_type"` // "private" | "group" | "thread"
	ChatID          string         `json:"chat_id"`
	ThreadID        string         `json:"thread_id,omitempty"`
	ProviderUserID  string         `json:"provider_user_id"`
	DisplayName     string         `json:"display_name,omitempty"`
	ActiveSessionID string         `json:"active_session_id,omitempty"`
	RunnerID        string         `json:"runner_id,omitempty"`
	WorkspacePath   string         `json:"workspace_path,omitempty"`
	ProviderID      string         `json:"provider_id,omitempty"`
	ModelID         string         `json:"model_id,omitempty"`
	PermissionMode  string         `json:"permission_mode,omitempty"`
	ThinkingEffort  string         `json:"thinking_effort,omitempty"`
	ReplyMode       string         `json:"reply_mode,omitempty"`
	State           map[string]any `json:"state,omitempty"`
	CreatedAt       int64          `json:"created_at"`
	UpdatedAt       int64          `json:"updated_at"`
}

func (s *Store) scanChannelInstance(
	id, pluginID, name string,
	enabledInt int,
	cfgJSON, secEnc, policyJSON, transportJSON, lastStatus, lastError string,
	lastEventAt, createdAt, updatedAt int64,
) ChannelInstanceRecord {
	rec := ChannelInstanceRecord{
		ID:             id,
		PluginID:       pluginID,
		Name:           name,
		Enabled:        enabledInt != 0,
		Config:         map[string]any{},
		HasSecrets:     map[string]bool{},
		Policy:         DefaultChannelInstancePolicy(),
		TransportState: map[string]any{},
		LastStatus:     lastStatus,
		LastError:      lastError,
		LastEventAt:    lastEventAt,
		CreatedAt:      createdAt,
		UpdatedAt:      updatedAt,
	}
	if strings.TrimSpace(cfgJSON) != "" {
		_ = json.Unmarshal([]byte(cfgJSON), &rec.Config)
		if rec.Config == nil {
			rec.Config = map[string]any{}
		}
	}
	if strings.TrimSpace(policyJSON) != "" {
		var p ChannelInstancePolicy
		if json.Unmarshal([]byte(policyJSON), &p) == nil {
			rec.Policy = NormalizeChannelInstancePolicy(p)
		}
	}
	if strings.TrimSpace(transportJSON) != "" {
		_ = json.Unmarshal([]byte(transportJSON), &rec.TransportState)
		if rec.TransportState == nil {
			rec.TransportState = map[string]any{}
		}
	}
	if secMap, err := s.decodeAppPluginSecrets(secEnc); err == nil {
		for k, v := range secMap {
			if strings.TrimSpace(v) != "" {
				rec.HasSecrets[k] = true
			}
		}
	}
	return rec
}

// ListChannelInstances returns all configured channel bot instances ordered by created_at asc.
func (s *Store) ListChannelInstances(ctx context.Context) ([]ChannelInstanceRecord, error) {
	rows, err := s.mainDB.QueryContext(ctx, `
		SELECT id, plugin_id, name, enabled, config_json, secrets_enc_json,
		       policy_json, transport_state_json, last_status, last_error,
		       last_event_at, created_at, updated_at
		FROM channel_instances
		ORDER BY created_at ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]ChannelInstanceRecord, 0)
	for rows.Next() {
		var id, pluginID, name, cfgJSON, secEnc, policyJSON, transportJSON, lastStatus, lastError string
		var enabledInt int
		var lastEventAt, createdAt, updatedAt int64
		if err := rows.Scan(
			&id, &pluginID, &name, &enabledInt, &cfgJSON, &secEnc,
			&policyJSON, &transportJSON, &lastStatus, &lastError,
			&lastEventAt, &createdAt, &updatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, s.scanChannelInstance(id, pluginID, name, enabledInt, cfgJSON, secEnc, policyJSON, transportJSON, lastStatus, lastError, lastEventAt, createdAt, updatedAt))
	}
	return out, rows.Err()
}

// GetChannelInstance fetches a single channel bot instance by ID without plaintext secrets.
func (s *Store) GetChannelInstance(ctx context.Context, id string) (*ChannelInstanceRecord, error) {
	var pluginID, name, cfgJSON, secEnc, policyJSON, transportJSON, lastStatus, lastError string
	var enabledInt int
	var lastEventAt, createdAt, updatedAt int64
	err := s.mainDB.QueryRowContext(ctx, `
		SELECT plugin_id, name, enabled, config_json, secrets_enc_json,
		       policy_json, transport_state_json, last_status, last_error,
		       last_event_at, created_at, updated_at
		FROM channel_instances WHERE id = ?`, id).Scan(
		&pluginID, &name, &enabledInt, &cfgJSON, &secEnc,
		&policyJSON, &transportJSON, &lastStatus, &lastError,
		&lastEventAt, &createdAt, &updatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec := s.scanChannelInstance(id, pluginID, name, enabledInt, cfgJSON, secEnc, policyJSON, transportJSON, lastStatus, lastError, lastEventAt, createdAt, updatedAt)
	return &rec, nil
}

// DecryptChannelInstanceSecrets returns decrypted secret key/values for internal channel execution.
func (s *Store) DecryptChannelInstanceSecrets(ctx context.Context, id string) (map[string]string, error) {
	var secEnc string
	err := s.mainDB.QueryRowContext(ctx, `SELECT secrets_enc_json FROM channel_instances WHERE id = ?`, id).Scan(&secEnc)
	if errors.Is(err, sql.ErrNoRows) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	return s.decodeAppPluginSecrets(secEnc)
}

// UpsertChannelInstance creates or updates a channel instance, merging non-empty newSecrets into existing encrypted secrets.
// Pass an explicit empty string value in newSecrets to clear a specific secret key.
func (s *Store) UpsertChannelInstance(ctx context.Context, rec ChannelInstanceRecord, newSecrets map[string]string) error {
	now := time.Now().UnixMilli()
	if rec.Config == nil {
		rec.Config = map[string]any{}
	}
	if rec.TransportState == nil {
		rec.TransportState = map[string]any{}
	}
	rec.Policy = NormalizeChannelInstancePolicy(rec.Policy)
	if rec.CreatedAt == 0 {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now

	var existingSecEnc, existingTransportJSON, existingStatus, existingErr string
	var existingCreatedAt, existingLastEventAt int64
	err := s.mainDB.QueryRowContext(ctx, `
		SELECT secrets_enc_json, transport_state_json, last_status, last_error, last_event_at, created_at
		FROM channel_instances WHERE id = ?`, rec.ID).Scan(
		&existingSecEnc, &existingTransportJSON, &existingStatus, &existingErr, &existingLastEventAt, &existingCreatedAt,
	)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if existingCreatedAt > 0 {
		rec.CreatedAt = existingCreatedAt
		if len(rec.TransportState) == 0 && strings.TrimSpace(existingTransportJSON) != "" {
			_ = json.Unmarshal([]byte(existingTransportJSON), &rec.TransportState)
		}
		if rec.LastStatus == "" {
			rec.LastStatus = existingStatus
		}
		if rec.LastError == "" && rec.LastStatus == existingStatus {
			rec.LastError = existingErr
		}
		if rec.LastEventAt == 0 {
			rec.LastEventAt = existingLastEventAt
		}
	}
	if rec.LastStatus == "" {
		if rec.Enabled {
			rec.LastStatus = "idle"
		} else {
			rec.LastStatus = "disabled"
		}
	}

	mergedSecrets, err := s.decodeAppPluginSecrets(existingSecEnc)
	if err != nil {
		mergedSecrets = map[string]string{}
	}
	for k, v := range newSecrets {
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		val := strings.TrimSpace(v)
		if val == "" {
			delete(mergedSecrets, key)
		} else {
			mergedSecrets[key] = val
		}
	}
	secEnc := ""
	if len(mergedSecrets) > 0 {
		rawSec, mErr := json.Marshal(mergedSecrets)
		if mErr != nil {
			return mErr
		}
		secEnc, err = s.EncryptSecret(string(rawSec))
		if err != nil {
			return err
		}
	}

	cfgBytes, err := json.Marshal(rec.Config)
	if err != nil {
		return err
	}
	policyBytes, err := json.Marshal(rec.Policy)
	if err != nil {
		return err
	}
	transportBytes, err := json.Marshal(rec.TransportState)
	if err != nil {
		return err
	}

	enabledInt := 0
	if rec.Enabled {
		enabledInt = 1
	}

	_, err = s.mainDB.ExecContext(ctx, `
		INSERT INTO channel_instances (
			id, plugin_id, name, enabled, config_json, secrets_enc_json,
			policy_json, transport_state_json, last_status, last_error,
			last_event_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			plugin_id = excluded.plugin_id,
			name = excluded.name,
			enabled = excluded.enabled,
			config_json = excluded.config_json,
			secrets_enc_json = excluded.secrets_enc_json,
			policy_json = excluded.policy_json,
			transport_state_json = excluded.transport_state_json,
			last_status = excluded.last_status,
			last_error = excluded.last_error,
			last_event_at = excluded.last_event_at,
			updated_at = excluded.updated_at`,
		rec.ID, rec.PluginID, rec.Name, enabledInt, string(cfgBytes), secEnc,
		string(policyBytes), string(transportBytes), rec.LastStatus, rec.LastError,
		rec.LastEventAt, rec.CreatedAt, rec.UpdatedAt,
	)
	return err
}

// UpdateChannelInstanceStatus updates live status telemetry for a channel instance.
func (s *Store) UpdateChannelInstanceStatus(ctx context.Context, id, status, lastErr string, lastEventAt int64) error {
	now := time.Now().UnixMilli()
	if lastEventAt > 0 {
		_, err := s.mainDB.ExecContext(ctx, `
			UPDATE channel_instances
			SET last_status = ?, last_error = ?, last_event_at = ?, updated_at = ?
			WHERE id = ?`, status, lastErr, lastEventAt, now, id)
		return err
	}
	_, err := s.mainDB.ExecContext(ctx, `
		UPDATE channel_instances
		SET last_status = ?, last_error = ?, updated_at = ?
		WHERE id = ?`, status, lastErr, now, id)
	return err
}

// UpdateChannelInstanceTransportState atomically updates transport state (e.g. poll cursor, WS session seq).
func (s *Store) UpdateChannelInstanceTransportState(ctx context.Context, id string, state map[string]any) error {
	if state == nil {
		state = map[string]any{}
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	_, err = s.mainDB.ExecContext(ctx, `
		UPDATE channel_instances
		SET transport_state_json = ?, updated_at = ?
		WHERE id = ?`, string(raw), time.Now().UnixMilli(), id)
	return err
}

// DeleteChannelInstance removes a channel instance and its associated bindings and namespaced KV entries.
func (s *Store) DeleteChannelInstance(ctx context.Context, id string) error {
	if _, err := s.mainDB.ExecContext(ctx, `DELETE FROM channel_bindings WHERE instance_id = ?`, id); err != nil {
		return err
	}
	if _, err := s.mainDB.ExecContext(ctx, `DELETE FROM app_plugin_kv WHERE plugin_id = ?`, "ch:"+id); err != nil {
		return err
	}
	_, err := s.mainDB.ExecContext(ctx, `DELETE FROM channel_instances WHERE id = ?`, id)
	return err
}

func scanChannelBinding(rows interface {
	Scan(dest ...any) error
}) (ChannelBindingRecord, error) {
	var b ChannelBindingRecord
	var stateJSON string
	err := rows.Scan(
		&b.ID, &b.InstanceID, &b.ChatKey, &b.ChatType, &b.ChatID, &b.ThreadID,
		&b.ProviderUserID, &b.DisplayName, &b.ActiveSessionID,
		&b.RunnerID, &b.WorkspacePath, &b.ProviderID, &b.ModelID,
		&b.PermissionMode, &b.ThinkingEffort, &b.ReplyMode,
		&stateJSON, &b.CreatedAt, &b.UpdatedAt,
	)
	if err != nil {
		return b, err
	}
	b.State = map[string]any{}
	if strings.TrimSpace(stateJSON) != "" {
		_ = json.Unmarshal([]byte(stateJSON), &b.State)
		if b.State == nil {
			b.State = map[string]any{}
		}
	}
	return b, nil
}

// ListChannelBindings lists bindings for an instance (or all bindings when instanceID is empty).
func (s *Store) ListChannelBindings(ctx context.Context, instanceID string) ([]ChannelBindingRecord, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if strings.TrimSpace(instanceID) == "" {
		rows, err = s.mainDB.QueryContext(ctx, `
			SELECT id, instance_id, chat_key, chat_type, chat_id, thread_id,
			       provider_user_id, display_name, active_session_id,
			       runner_id, workspace_path, provider_id, model_id,
			       permission_mode, thinking_effort, reply_mode,
			       state_json, created_at, updated_at
			FROM channel_bindings
			ORDER BY updated_at DESC`)
	} else {
		rows, err = s.mainDB.QueryContext(ctx, `
			SELECT id, instance_id, chat_key, chat_type, chat_id, thread_id,
			       provider_user_id, display_name, active_session_id,
			       runner_id, workspace_path, provider_id, model_id,
			       permission_mode, thinking_effort, reply_mode,
			       state_json, created_at, updated_at
			FROM channel_bindings
			WHERE instance_id = ?
			ORDER BY updated_at DESC`, instanceID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]ChannelBindingRecord, 0)
	for rows.Next() {
		b, sErr := scanChannelBinding(rows)
		if sErr != nil {
			return nil, sErr
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// GetChannelBindingByChatKey returns the binding matching (instanceID, chatKey), or nil if absent.
func (s *Store) GetChannelBindingByChatKey(ctx context.Context, instanceID, chatKey string) (*ChannelBindingRecord, error) {
	row := s.mainDB.QueryRowContext(ctx, `
		SELECT id, instance_id, chat_key, chat_type, chat_id, thread_id,
		       provider_user_id, display_name, active_session_id,
		       runner_id, workspace_path, provider_id, model_id,
		       permission_mode, thinking_effort, reply_mode,
		       state_json, created_at, updated_at
		FROM channel_bindings
		WHERE instance_id = ? AND chat_key = ?`, instanceID, chatKey)
	b, err := scanChannelBinding(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// ListChannelBindingsBySession returns all channel bindings currently tracking sessionID.
func (s *Store) ListChannelBindingsBySession(ctx context.Context, sessionID string) ([]ChannelBindingRecord, error) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, nil
	}
	rows, err := s.mainDB.QueryContext(ctx, `
		SELECT id, instance_id, chat_key, chat_type, chat_id, thread_id,
		       provider_user_id, display_name, active_session_id,
		       runner_id, workspace_path, provider_id, model_id,
		       permission_mode, thinking_effort, reply_mode,
		       state_json, created_at, updated_at
		FROM channel_bindings
		WHERE active_session_id = ?`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]ChannelBindingRecord, 0)
	for rows.Next() {
		b, sErr := scanChannelBinding(rows)
		if sErr != nil {
			return nil, sErr
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// UpsertChannelBinding inserts or updates a channel binding by (instance_id, chat_key).
func (s *Store) UpsertChannelBinding(ctx context.Context, b ChannelBindingRecord) error {
	now := time.Now().UnixMilli()
	if b.ChatType == "" {
		b.ChatType = "private"
	}
	if b.State == nil {
		b.State = map[string]any{}
	}
	if b.CreatedAt == 0 {
		b.CreatedAt = now
	}
	b.UpdatedAt = now
	stateBytes, err := json.Marshal(b.State)
	if err != nil {
		return err
	}
	_, err = s.mainDB.ExecContext(ctx, `
		INSERT INTO channel_bindings (
			id, instance_id, chat_key, chat_type, chat_id, thread_id,
			provider_user_id, display_name, active_session_id,
			runner_id, workspace_path, provider_id, model_id,
			permission_mode, thinking_effort, reply_mode,
			state_json, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(instance_id, chat_key) DO UPDATE SET
			chat_type = excluded.chat_type,
			chat_id = excluded.chat_id,
			thread_id = excluded.thread_id,
			provider_user_id = excluded.provider_user_id,
			display_name = excluded.display_name,
			active_session_id = excluded.active_session_id,
			runner_id = excluded.runner_id,
			workspace_path = excluded.workspace_path,
			provider_id = excluded.provider_id,
			model_id = excluded.model_id,
			permission_mode = excluded.permission_mode,
			thinking_effort = excluded.thinking_effort,
			reply_mode = excluded.reply_mode,
			state_json = excluded.state_json,
			updated_at = excluded.updated_at`,
		b.ID, b.InstanceID, b.ChatKey, b.ChatType, b.ChatID, b.ThreadID,
		b.ProviderUserID, b.DisplayName, b.ActiveSessionID,
		b.RunnerID, b.WorkspacePath, b.ProviderID, b.ModelID,
		b.PermissionMode, b.ThinkingEffort, b.ReplyMode,
		string(stateBytes), b.CreatedAt, b.UpdatedAt,
	)
	return err
}

// DeleteChannelBinding deletes a binding by its primary ID.
func (s *Store) DeleteChannelBinding(ctx context.Context, id string) error {
	_, err := s.mainDB.ExecContext(ctx, `DELETE FROM channel_bindings WHERE id = ?`, id)
	return err
}
