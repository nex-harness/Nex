package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// --- Runners & Agent Profiles & Resource Registries ---

type RunnerRecord struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Hostname         string   `json:"hostname"`
	OS               string   `json:"os"`
	Arch             string   `json:"arch"`
	Shell            string   `json:"shell"`
	Version          string   `json:"version"`
	Tags             []string `json:"tags"`
	Status           string   `json:"status"` // "online" | "offline"
	LastSeenAt       int64    `json:"last_seen_at"`
	SyncedConfigRev  int64    `json:"synced_config_rev"`
	AuthToken        string   `json:"auth_token,omitempty"`
	WorkspaceDefault string   `json:"workspace_default"`
	AutoUpdate       bool     `json:"auto_update"`
	UpdateMode       string   `json:"update_mode,omitempty"` // "self_update" | "scp"
	Color            string   `json:"color,omitempty"`       // optional preset key: sky|emerald|violet|amber|rose|cyan|indigo|orange|teal|slate
	Description      string   `json:"description,omitempty"`
	DelegationPolicy string   `json:"delegation_policy,omitempty"` // "allow" | "read_only" | "deny"
	CreatedAt        int64    `json:"created_at"`

	// Live runtime / update metadata (enriched in-memory by Server from runner.hello & manifest)
	BuildSHA        string   `json:"build_sha,omitempty"`
	BinarySHA256    string   `json:"binary_sha256,omitempty"`
	ProtocolVersion int      `json:"protocol_version,omitempty"`
	Capabilities    []string `json:"capabilities,omitempty"`
	IsDev           bool     `json:"is_dev,omitempty"`
	Elevated        bool     `json:"elevated,omitempty"`
	FullDiskAccess  *bool    `json:"full_disk_access,omitempty"`
	AppPath         string   `json:"app_path,omitempty"`
	UpdateStatus    string   `json:"update_status,omitempty"` // "up_to_date" | "update_available" | "update_required"
	UpdateReason    string   `json:"update_reason,omitempty"`
	TargetVersion   string   `json:"target_version,omitempty"`
	TargetBuildSHA  string   `json:"target_build_sha,omitempty"`
	UpdatePhase     string   `json:"update_phase,omitempty"`
	UpdateProgress  int      `json:"update_progress,omitempty"`
	UpdateMessage   string   `json:"update_message,omitempty"`
	UpdateError     string          `json:"update_error,omitempty"`
	Incompatible    bool            `json:"incompatible,omitempty"`
	LatencyMS       *int64          `json:"latency_ms,omitempty"`
	LatencyUpdated  int64           `json:"latency_updated_at,omitempty"`
	Environment     json.RawMessage `json:"environment,omitempty"`
}

func NormalizeDelegationPolicy(policy string) (string, error) {
	p := strings.ToLower(strings.TrimSpace(policy))
	if p == "" {
		return "allow", nil
	}
	switch p {
	case "allow", "read_only", "deny":
		return p, nil
	default:
		return "", fmt.Errorf("invalid delegation_policy %q (expected allow, read_only, or deny)", policy)
	}
}

func (s *Store) UpsertRunner(ctx context.Context, r RunnerRecord) error {
	now := time.Now().UnixMilli()
	if r.CreatedAt == 0 {
		r.CreatedAt = now
	}
	if r.Status == "" {
		r.Status = "offline"
	}
	pol, err := NormalizeDelegationPolicy(r.DelegationPolicy)
	if err != nil {
		pol = "allow"
	}
	tagsJSON, _ := json.Marshal(r.Tags)
	if len(tagsJSON) == 0 || string(tagsJSON) == "null" {
		tagsJSON = []byte("[]")
	}
	_, err = s.mainDB.ExecContext(ctx, `
		INSERT INTO runners (id, name, hostname, os, arch, shell, version, tags_json, status, last_seen_at, synced_config_rev, auth_token, workspace_default, description, delegation_policy, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=CASE WHEN runners.name_customized = 1 AND runners.name != '' THEN runners.name ELSE excluded.name END,
			hostname=excluded.hostname, os=excluded.os, arch=excluded.arch,
			shell=excluded.shell, version=excluded.version,
			tags_json=CASE WHEN runners.tags_json IN ('', '[]', 'null') THEN excluded.tags_json ELSE runners.tags_json END,
			status=excluded.status, last_seen_at=excluded.last_seen_at,
			synced_config_rev=excluded.synced_config_rev,
			auth_token=CASE WHEN excluded.auth_token != '' THEN excluded.auth_token ELSE runners.auth_token END,
			workspace_default=CASE WHEN excluded.workspace_default != '' THEN excluded.workspace_default ELSE runners.workspace_default END
	`, r.ID, r.Name, r.Hostname, r.OS, r.Arch, r.Shell, r.Version, string(tagsJSON), r.Status, r.LastSeenAt, r.SyncedConfigRev, r.AuthToken, r.WorkspaceDefault, strings.TrimSpace(r.Description), pol, r.CreatedAt)
	return err
}

// RenameRunner sets a user-customized display name for an existing runner and marks it sticky across reconnects.
func (s *Store) RenameRunner(ctx context.Context, id, name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return fmt.Errorf("runner name cannot be empty")
	}
	res, err := s.mainDB.ExecContext(ctx, `UPDATE runners SET name = ?, name_customized = 1 WHERE id = ?`, trimmed, id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err == nil && affected == 0 {
		return sql.ErrNoRows
	}
	return err
}

// UpdateRunnerPolicy updates per-runner auto_update and update_mode settings.
func (s *Store) UpdateRunnerPolicy(ctx context.Context, id string, autoUpdate *bool, updateMode *string) error {
	var sets []string
	var args []any
	if autoUpdate != nil {
		val := 0
		if *autoUpdate {
			val = 1
		}
		sets = append(sets, "auto_update = ?")
		args = append(args, val)
	}
	if updateMode != nil {
		mode := strings.ToLower(strings.TrimSpace(*updateMode))
		if mode != "self_update" && mode != "scp" {
			return fmt.Errorf("invalid update_mode %q (expected self_update or scp)", *updateMode)
		}
		sets = append(sets, "update_mode = ?")
		args = append(args, mode)
	}
	if len(sets) == 0 {
		return nil
	}
	args = append(args, id)
	res, err := s.mainDB.ExecContext(ctx, `UPDATE runners SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err == nil && affected == 0 {
		return sql.ErrNoRows
	}
	return err
}

// UpdateRunnerColor updates a runner's optional rail/badge color preset (empty string resets to auto).
func (s *Store) UpdateRunnerColor(ctx context.Context, id, color string) error {
	res, err := s.mainDB.ExecContext(ctx, `UPDATE runners SET color = ? WHERE id = ?`, color, id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err == nil && affected == 0 {
		return sql.ErrNoRows
	}
	return err
}

// UpdateRunnerDelegation updates a runner's description, tags, and/or delegation policy.
func (s *Store) UpdateRunnerDelegation(ctx context.Context, id string, description *string, tags *[]string, delegationPolicy *string) error {
	var sets []string
	var args []any
	if description != nil {
		sets = append(sets, "description = ?")
		args = append(args, strings.TrimSpace(*description))
	}
	if tags != nil {
		cleaned := make([]string, 0, len(*tags))
		seen := make(map[string]bool, len(*tags))
		for _, t := range *tags {
			trimmed := strings.TrimSpace(t)
			if trimmed == "" || seen[trimmed] {
				continue
			}
			seen[trimmed] = true
			cleaned = append(cleaned, trimmed)
		}
		tagsJSON, _ := json.Marshal(cleaned)
		if len(tagsJSON) == 0 || string(tagsJSON) == "null" {
			tagsJSON = []byte("[]")
		}
		sets = append(sets, "tags_json = ?")
		args = append(args, string(tagsJSON))
	}
	if delegationPolicy != nil {
		pol, err := NormalizeDelegationPolicy(*delegationPolicy)
		if err != nil {
			return err
		}
		sets = append(sets, "delegation_policy = ?")
		args = append(args, pol)
	}
	if len(sets) == 0 {
		return nil
	}
	args = append(args, id)
	res, err := s.mainDB.ExecContext(ctx, `UPDATE runners SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err == nil && affected == 0 {
		return sql.ErrNoRows
	}
	return err
}

func (s *Store) GetRunner(ctx context.Context, id string) (*RunnerRecord, error) {
	var r RunnerRecord
	var tagsStr string
	var autoUpdateInt int
	err := s.mainDB.QueryRowContext(ctx, `
		SELECT id, name, hostname, os, arch, shell, version, tags_json, status, last_seen_at, synced_config_rev, auth_token, workspace_default, auto_update, update_mode, color, description, delegation_policy, created_at
		FROM runners WHERE id = ?
	`, id).Scan(&r.ID, &r.Name, &r.Hostname, &r.OS, &r.Arch, &r.Shell, &r.Version, &tagsStr, &r.Status, &r.LastSeenAt, &r.SyncedConfigRev, &r.AuthToken, &r.WorkspaceDefault, &autoUpdateInt, &r.UpdateMode, &r.Color, &r.Description, &r.DelegationPolicy, &r.CreatedAt)
	if err != nil {
		return nil, err
	}
	r.AutoUpdate = autoUpdateInt != 0
	if strings.TrimSpace(r.UpdateMode) == "" {
		r.UpdateMode = "self_update"
	}
	if pol, err := NormalizeDelegationPolicy(r.DelegationPolicy); err == nil {
		r.DelegationPolicy = pol
	} else {
		r.DelegationPolicy = "allow"
	}
	_ = json.Unmarshal([]byte(tagsStr), &r.Tags)
	return &r, nil
}

func (s *Store) ListRunners(ctx context.Context) ([]RunnerRecord, error) {
	rows, err := s.mainDB.QueryContext(ctx, `
		SELECT id, name, hostname, os, arch, shell, version, tags_json, status, last_seen_at, synced_config_rev, auth_token, workspace_default, auto_update, update_mode, color, description, delegation_policy, created_at
		FROM runners ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunnerRecord
	for rows.Next() {
		var r RunnerRecord
		var tagsStr string
		var autoUpdateInt int
		if err := rows.Scan(&r.ID, &r.Name, &r.Hostname, &r.OS, &r.Arch, &r.Shell, &r.Version, &tagsStr, &r.Status, &r.LastSeenAt, &r.SyncedConfigRev, &r.AuthToken, &r.WorkspaceDefault, &autoUpdateInt, &r.UpdateMode, &r.Color, &r.Description, &r.DelegationPolicy, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.AutoUpdate = autoUpdateInt != 0
		if strings.TrimSpace(r.UpdateMode) == "" {
			r.UpdateMode = "self_update"
		}
		if pol, err := NormalizeDelegationPolicy(r.DelegationPolicy); err == nil {
			r.DelegationPolicy = pol
		} else {
			r.DelegationPolicy = "allow"
		}
		_ = json.Unmarshal([]byte(tagsStr), &r.Tags)
		out = append(out, r)
	}
	return out, rows.Err()
}

// MarkAllRunnersOffline resets any stale 'online' rows left in SQLite from a previous server process.
func (s *Store) MarkAllRunnersOffline(ctx context.Context) error {
	_, err := s.mainDB.ExecContext(ctx, `UPDATE runners SET status = 'offline' WHERE status != 'offline'`)
	return err
}

type AgentProfile struct {
	ID             string   `json:"id"`
	Slug           string   `json:"slug"`
	DisplayName    string   `json:"display_name"`
	Description    string   `json:"description"`
	SystemPrompt   string   `json:"system_prompt"`
	ModelRef       string   `json:"model_ref"`
	ThinkingEffort string   `json:"thinking_effort"`
	ToolsAllow     []string `json:"tools_allow"`
	MaxTurns       int      `json:"max_turns"`
	IsolationMode  string   `json:"isolation_mode"`
	UpdatedAt      int64    `json:"updated_at"`
}

func (s *Store) UpsertAgentProfile(ctx context.Context, p AgentProfile) error {
	if p.ID == "" {
		p.ID = newID("agp")
	}
	if p.MaxTurns <= 0 {
		p.MaxTurns = 40
	}
	if p.IsolationMode == "" {
		p.IsolationMode = "shared"
	}
	p.UpdatedAt = time.Now().UnixMilli()
	toolsJSON, _ := json.Marshal(p.ToolsAllow)
	if len(toolsJSON) == 0 || string(toolsJSON) == "null" {
		toolsJSON = []byte("[]")
	}
	_, err := s.mainDB.ExecContext(ctx, `
		INSERT INTO agent_profiles (id, slug, display_name, description, system_prompt, model_ref, thinking_effort, tools_allow_json, max_turns, isolation_mode, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(slug) DO UPDATE SET
			display_name=excluded.display_name, description=excluded.description,
			system_prompt=excluded.system_prompt, model_ref=excluded.model_ref,
			thinking_effort=excluded.thinking_effort, tools_allow_json=excluded.tools_allow_json,
			max_turns=excluded.max_turns, isolation_mode=excluded.isolation_mode, updated_at=excluded.updated_at
	`, p.ID, p.Slug, p.DisplayName, p.Description, p.SystemPrompt, p.ModelRef, p.ThinkingEffort, string(toolsJSON), p.MaxTurns, p.IsolationMode, p.UpdatedAt)
	if err == nil {
		_, _ = s.BumpConfigRev(ctx)
	}
	return err
}

func (s *Store) ListAgentProfiles(ctx context.Context) ([]AgentProfile, error) {
	rows, err := s.mainDB.QueryContext(ctx, `SELECT id, slug, display_name, description, system_prompt, model_ref, thinking_effort, tools_allow_json, max_turns, isolation_mode, updated_at FROM agent_profiles ORDER BY slug`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgentProfile
	for rows.Next() {
		var p AgentProfile
		var toolsStr string
		if err := rows.Scan(&p.ID, &p.Slug, &p.DisplayName, &p.Description, &p.SystemPrompt, &p.ModelRef, &p.ThinkingEffort, &toolsStr, &p.MaxTurns, &p.IsolationMode, &p.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(toolsStr), &p.ToolsAllow)
		out = append(out, p)
	}
	return out, rows.Err()
}

// --- Sessions, Session Events, Outbox & Turn Telemetry ---

type SessionRecord struct {
	ID                  string `json:"id"`
	RunnerID            string `json:"runner_id"`
	ParentSessionID     string `json:"parent_session_id,omitempty"`
	ParentToolCallID    string `json:"parent_tool_call_id,omitempty"`
	Depth               int    `json:"depth"`
	Title               string `json:"title"`
	WorkspacePath       string `json:"workspace_path"`
	WorktreeID          string `json:"worktree_id,omitempty"`
	ProjectPath         string `json:"project_path,omitempty"`
	AgentProfileSlug    string `json:"agent_profile_slug"`
	ModelID             string `json:"model_id"`
	ProviderID          string `json:"provider_id"`
	ThinkingEffort      string `json:"thinking_effort,omitempty"`
	PermissionMode      string `json:"permission_mode"`
	AcpMode             string `json:"acp_mode,omitempty"`
	SourcePluginID      string `json:"source_plugin_id,omitempty"`
	ExternalKey         string `json:"external_key,omitempty"`
	SidebarVisibility   string `json:"sidebar_visibility,omitempty"`
	Status              string `json:"status"`
	LatestContextTokens int    `json:"latest_context_tokens"`
	ContextWindowLimit  int    `json:"context_window_limit"`
	HasTeamwork         bool   `json:"has_teamwork,omitempty"`
	CreatedAt           int64  `json:"created_at"`
	UpdatedAt           int64  `json:"updated_at"`
	LastActiveAt        int64  `json:"last_active_at"`
}

// PendingContextEntry represents an external context message queued for silent delivery
// on the next prompt turn (for cross-Runner and ACP session continuity).
type PendingContextEntry struct {
	ID             int64  `json:"id"`
	SessionID      string `json:"session_id"`
	SourcePluginID string `json:"source_plugin_id,omitempty"`
	Sender         string `json:"sender,omitempty"`
	Content        string `json:"content"`
	CreatedAt      int64  `json:"created_at"`
	ConsumedAt     int64  `json:"consumed_at,omitempty"`
}

func NormalizeSidebarVisibility(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "attention_only":
		return "attention_only"
	case "hidden":
		return "hidden"
	default:
		return "default"
	}
}

func (s *Store) CreateOrUpdateSession(ctx context.Context, sess SessionRecord) (SessionRecord, error) {
	now := time.Now().UnixMilli()
	if sess.ID == "" {
		sess.ID = newID("sess")
	}
	if sess.AgentProfileSlug == "" {
		sess.AgentProfileSlug = "main"
	}
	if sess.PermissionMode == "" {
		sess.PermissionMode = "interactive"
	}
	if sess.Status == "" {
		sess.Status = "idle"
	}
	if sess.SidebarVisibility == "" {
		sess.SidebarVisibility = "default"
	} else {
		sess.SidebarVisibility = NormalizeSidebarVisibility(sess.SidebarVisibility)
	}
	if sess.ContextWindowLimit <= 0 {
		sess.ContextWindowLimit = 200000
	}
	if sess.CreatedAt == 0 {
		sess.CreatedAt = now
	}
	if sess.UpdatedAt == 0 {
		sess.UpdatedAt = now
	}
	if sess.LastActiveAt == 0 {
		sess.LastActiveAt = now
	}

	_, err := s.mainDB.ExecContext(ctx, `
		INSERT INTO sessions (
			id, runner_id, parent_session_id, parent_tool_call_id, depth, title, workspace_path, worktree_id, project_path,
			agent_profile_slug, model_id, provider_id, thinking_effort, permission_mode, acp_mode,
			source_plugin_id, external_key, sidebar_visibility, status,
			latest_context_tokens, context_window_limit, created_at, updated_at, last_active_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			parent_session_id=CASE WHEN sessions.parent_session_id = '' AND excluded.parent_session_id != '' THEN excluded.parent_session_id ELSE sessions.parent_session_id END,
			parent_tool_call_id=CASE WHEN sessions.parent_tool_call_id = '' AND excluded.parent_tool_call_id != '' THEN excluded.parent_tool_call_id ELSE sessions.parent_tool_call_id END,
			depth=CASE WHEN sessions.depth = 0 AND excluded.depth > 0 THEN excluded.depth ELSE sessions.depth END,
			workspace_path=CASE WHEN sessions.workspace_path = '' AND excluded.workspace_path != '' THEN excluded.workspace_path ELSE sessions.workspace_path END,
			worktree_id=CASE WHEN sessions.worktree_id = '' AND excluded.worktree_id != '' THEN excluded.worktree_id ELSE sessions.worktree_id END,
			project_path=CASE WHEN sessions.project_path = '' AND excluded.project_path != '' THEN excluded.project_path ELSE sessions.project_path END,
			agent_profile_slug=CASE WHEN (sessions.agent_profile_slug = '' OR sessions.agent_profile_slug = 'main') AND excluded.agent_profile_slug != '' AND excluded.agent_profile_slug != 'main' THEN excluded.agent_profile_slug ELSE sessions.agent_profile_slug END,
			title=excluded.title, status=excluded.status,
			model_id=CASE WHEN excluded.model_id != '' THEN excluded.model_id ELSE sessions.model_id END,
			provider_id=CASE WHEN excluded.provider_id != '' THEN excluded.provider_id ELSE sessions.provider_id END,
			thinking_effort=CASE WHEN excluded.thinking_effort != '' THEN excluded.thinking_effort ELSE sessions.thinking_effort END,
			permission_mode=excluded.permission_mode,
			acp_mode=excluded.acp_mode,
			source_plugin_id=CASE WHEN sessions.source_plugin_id = '' AND excluded.source_plugin_id != '' THEN excluded.source_plugin_id ELSE sessions.source_plugin_id END,
			external_key=CASE WHEN sessions.external_key = '' AND excluded.external_key != '' THEN excluded.external_key ELSE sessions.external_key END,
			sidebar_visibility=CASE WHEN excluded.sidebar_visibility != '' AND excluded.sidebar_visibility != 'default' THEN excluded.sidebar_visibility ELSE sessions.sidebar_visibility END,
			latest_context_tokens=CASE WHEN excluded.latest_context_tokens > 0 THEN excluded.latest_context_tokens ELSE sessions.latest_context_tokens END,
			context_window_limit=CASE WHEN excluded.context_window_limit > 0 THEN excluded.context_window_limit ELSE sessions.context_window_limit END,
			updated_at=excluded.updated_at, last_active_at=excluded.last_active_at
	`, sess.ID, sess.RunnerID, sess.ParentSessionID, sess.ParentToolCallID, sess.Depth, sess.Title, sess.WorkspacePath, sess.WorktreeID, sess.ProjectPath,
		sess.AgentProfileSlug, sess.ModelID, sess.ProviderID, sess.ThinkingEffort, sess.PermissionMode, sess.AcpMode,
		sess.SourcePluginID, sess.ExternalKey, sess.SidebarVisibility, sess.Status,
		sess.LatestContextTokens, sess.ContextWindowLimit, sess.CreatedAt, sess.UpdatedAt, sess.LastActiveAt)
	return sess, err
}

func (s *Store) GetSession(ctx context.Context, id string) (*SessionRecord, error) {
	return scanSessionRow(s.readDB().QueryRowContext(ctx, `
		SELECT id, runner_id, parent_session_id, parent_tool_call_id, depth, title, workspace_path, worktree_id, project_path,
		       agent_profile_slug, model_id, provider_id, thinking_effort, permission_mode, acp_mode,
		       source_plugin_id, external_key, sidebar_visibility, status,
		       latest_context_tokens, context_window_limit, created_at, updated_at, last_active_at
		FROM sessions WHERE id = ?
	`, id))
}

// FindSessionByExternalKey looks up an active session bound to (sourcePluginID, externalKey).
func (s *Store) FindSessionByExternalKey(ctx context.Context, sourcePluginID, externalKey string) (*SessionRecord, error) {
	pid := strings.TrimSpace(sourcePluginID)
	ext := strings.TrimSpace(externalKey)
	if pid == "" || ext == "" {
		return nil, sql.ErrNoRows
	}
	return scanSessionRow(s.mainDB.QueryRowContext(ctx, `
		SELECT id, runner_id, parent_session_id, parent_tool_call_id, depth, title, workspace_path, worktree_id, project_path,
		       agent_profile_slug, model_id, provider_id, thinking_effort, permission_mode, acp_mode,
		       source_plugin_id, external_key, sidebar_visibility, status,
		       latest_context_tokens, context_window_limit, created_at, updated_at, last_active_at
		FROM sessions WHERE source_plugin_id = ? AND external_key = ?
	`, pid, ext))
}

// FindOrCreatePluginSession atomically resolves or creates a 1:1 session bound to (source_plugin_id, external_key).
func (s *Store) FindOrCreatePluginSession(ctx context.Context, sess SessionRecord) (SessionRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	pid := strings.TrimSpace(sess.SourcePluginID)
	ext := strings.TrimSpace(sess.ExternalKey)
	if pid == "" || ext == "" {
		return SessionRecord{}, false, errors.New("store: source_plugin_id and external_key are required")
	}
	if existing, err := s.FindSessionByExternalKey(ctx, pid, ext); err == nil && existing != nil {
		return *existing, false, nil
	}
	sess.SourcePluginID = pid
	sess.ExternalKey = ext
	if strings.TrimSpace(sess.SidebarVisibility) == "" {
		sess.SidebarVisibility = "attention_only"
	} else {
		sess.SidebarVisibility = NormalizeSidebarVisibility(sess.SidebarVisibility)
	}
	created, err := s.CreateOrUpdateSession(ctx, sess)
	if err != nil {
		// Race fallback against unique index
		if existing, fErr := s.FindSessionByExternalKey(ctx, pid, ext); fErr == nil && existing != nil {
			return *existing, false, nil
		}
		return SessionRecord{}, false, err
	}
	return created, true, nil
}

// UpdatePluginSession explicitly updates mutable execution & presentation fields on a session.
func (s *Store) UpdatePluginSession(ctx context.Context, sess SessionRecord) (*SessionRecord, error) {
	now := time.Now().UnixMilli()
	vis := NormalizeSidebarVisibility(sess.SidebarVisibility)
	_, err := s.mainDB.ExecContext(ctx, `
		UPDATE sessions
		SET runner_id = ?, workspace_path = ?, title = ?, agent_profile_slug = ?,
		    provider_id = ?, model_id = ?, thinking_effort = ?, permission_mode = ?,
		    sidebar_visibility = ?, updated_at = ?
		WHERE id = ?
	`, sess.RunnerID, sess.WorkspacePath, sess.Title, sess.AgentProfileSlug,
		sess.ProviderID, sess.ModelID, sess.ThinkingEffort, sess.PermissionMode,
		vis, now, sess.ID)
	if err != nil {
		return nil, err
	}
	return s.GetSession(ctx, sess.ID)
}

// ListSessionsByPlugin returns active sessions owned by sourcePluginID with optional prefix/status filters.
func (s *Store) ListSessionsByPlugin(ctx context.Context, sourcePluginID, externalKeyPrefix, status string, limit int) ([]SessionRecord, error) {
	pid := strings.TrimSpace(sourcePluginID)
	if pid == "" {
		return nil, nil
	}
	q := `SELECT id, runner_id, parent_session_id, parent_tool_call_id, depth, title, workspace_path, worktree_id, project_path,
	             agent_profile_slug, model_id, provider_id, thinking_effort, permission_mode, acp_mode,
	             source_plugin_id, external_key, sidebar_visibility, status,
	             latest_context_tokens, context_window_limit, created_at, updated_at, last_active_at
	      FROM sessions WHERE source_plugin_id = ?`
	args := []any{pid}
	if pref := strings.TrimSpace(externalKeyPrefix); pref != "" {
		q += ` AND external_key LIKE ?`
		args = append(args, pref+"%")
	}
	if st := strings.TrimSpace(status); st != "" {
		q += ` AND status = ?`
		args = append(args, st)
	}
	q += ` ORDER BY last_active_at DESC`
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.mainDB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionRecord
	for rows.Next() {
		r, err := scanSessionRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AppendPendingContext queues an external context entry to be injected into the next prompt turn.
func (s *Store) AppendPendingContext(ctx context.Context, entry PendingContextEntry) (PendingContextEntry, error) {
	if entry.CreatedAt == 0 {
		entry.CreatedAt = time.Now().UnixMilli()
	}
	res, err := s.mainDB.ExecContext(ctx, `
		INSERT INTO session_pending_context (session_id, source_plugin_id, sender, content, created_at, consumed_at)
		VALUES (?, ?, ?, ?, ?, 0)
	`, entry.SessionID, entry.SourcePluginID, entry.Sender, entry.Content, entry.CreatedAt)
	if err != nil {
		return entry, err
	}
	if id, err := res.LastInsertId(); err == nil {
		entry.ID = id
	}
	return entry, nil
}

// ListPendingContext returns all unconsumed external context entries for sessionID in chronological order.
func (s *Store) ListPendingContext(ctx context.Context, sessionID string) ([]PendingContextEntry, error) {
	rows, err := s.mainDB.QueryContext(ctx, `
		SELECT id, session_id, source_plugin_id, sender, content, created_at, consumed_at
		FROM session_pending_context
		WHERE session_id = ? AND consumed_at = 0
		ORDER BY id ASC
	`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PendingContextEntry
	for rows.Next() {
		var e PendingContextEntry
		if err := rows.Scan(&e.ID, &e.SessionID, &e.SourcePluginID, &e.Sender, &e.Content, &e.CreatedAt, &e.ConsumedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// MarkPendingContextConsumed marks pending context entries up to maxID as consumed.
func (s *Store) MarkPendingContextConsumed(ctx context.Context, sessionID string, maxID int64) error {
	if maxID <= 0 {
		return nil
	}
	_, err := s.mainDB.ExecContext(ctx, `
		UPDATE session_pending_context
		SET consumed_at = ?
		WHERE session_id = ? AND id <= ? AND consumed_at = 0
	`, time.Now().UnixMilli(), sessionID, maxID)
	return err
}

// BindSessionWorktree explicitly updates a session's active workspace_path, worktree_id, and project_path
// (used by enter_worktree, exit_worktree, and handoff).
func (s *Store) BindSessionWorktree(ctx context.Context, sessionID, worktreeID, workspacePath, projectPath string) (*SessionRecord, error) {
	now := time.Now().UnixMilli()
	_, err := s.mainDB.ExecContext(ctx, `
		UPDATE sessions
		SET worktree_id = ?, workspace_path = ?, project_path = CASE WHEN ? != '' THEN ? ELSE project_path END, updated_at = ?
		WHERE id = ?
	`, strings.TrimSpace(worktreeID), strings.TrimSpace(workspacePath), strings.TrimSpace(projectPath), strings.TrimSpace(projectPath), now, sessionID)
	if err != nil {
		return nil, err
	}
	return s.GetSession(ctx, sessionID)
}

const activeSessionTreeCTE = `WITH RECURSIVE _tree(id) AS (
	SELECT id FROM sessions WHERE id = ?
	UNION ALL
	SELECT s.id FROM sessions s JOIN _tree t ON s.parent_session_id = t.id
)`

// DeleteActiveSession deletes a session (and all descendant subagent sessions recursively)
// from main.db and decrements CAS blob reference counts.
func (s *Store) DeleteActiveSession(ctx context.Context, sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	treeIDs, err := collectSessionTreeIDs(ctx, s.mainDB, activeSessionTreeCTE, sessionID)
	if err != nil {
		return err
	}
	if len(treeIDs) == 0 {
		return nil
	}
	whereClause, whereArgs := inPlaceholders(treeIDs)

	var hashes []string
	rows, err := s.mainDB.QueryContext(ctx, `
		SELECT blob_hashes_json FROM session_events
		WHERE session_id `+whereClause+` AND blob_hashes_json != '' AND blob_hashes_json != '[]' AND blob_hashes_json != 'null'
	`, whereArgs...)
	if err == nil {
		for rows.Next() {
			var raw string
			if rows.Scan(&raw) == nil && raw != "" && raw != "[]" {
				var hs []string
				_ = json.Unmarshal([]byte(raw), &hs)
				hashes = append(hashes, hs...)
			}
		}
		rows.Close()
	}

	cpRows, err := s.mainDB.QueryContext(ctx, `
		SELECT blob_hash FROM file_checkpoints
		WHERE session_id `+whereClause+` AND blob_hash != ''
	`, whereArgs...)
	if err == nil {
		for cpRows.Next() {
			var h string
			if cpRows.Scan(&h) == nil && h != "" {
				hashes = append(hashes, h)
			}
		}
		cpRows.Close()
	}

	telRows, err := s.mainDB.QueryContext(ctx, `
		SELECT breakdown_json, system_prompt_blob_hash, raw_trace_blob_hash FROM turn_telemetry
		WHERE session_id `+whereClause, whereArgs...)
	if err == nil {
		for telRows.Next() {
			var bdStr, sysH, rawH string
			if telRows.Scan(&bdStr, &sysH, &rawH) == nil {
				if sysH != "" {
					hashes = append(hashes, sysH)
				}
				if rawH != "" {
					hashes = append(hashes, rawH)
				}
				if bdStr != "" && bdStr != "[]" {
					var items []ContextCategoryItem
					_ = json.Unmarshal([]byte(bdStr), &items)
					for _, it := range items {
						if it.BlobHash != "" {
							hashes = append(hashes, it.BlobHash)
						}
					}
				}
			}
		}
		telRows.Close()
	}

	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM outbox_events WHERE session_id `+whereClause, whereArgs...); err != nil {
		return err
	}
	_, _ = tx.ExecContext(ctx, `DELETE FROM session_pending_context WHERE session_id `+whereClause, whereArgs...)
	_, _ = tx.ExecContext(ctx, `DELETE FROM file_checkpoints WHERE session_id `+whereClause, whereArgs...)
	_, _ = tx.ExecContext(ctx, `DELETE FROM turn_telemetry WHERE session_id `+whereClause, whereArgs...)
	_, _ = tx.ExecContext(ctx, `DELETE FROM session_events WHERE session_id `+whereClause, whereArgs...)
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE id `+whereClause, whereArgs...); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, id := range treeIDs {
		delete(s.sessionMaxSeq, id)
	}
	if len(hashes) > 0 {
		_ = s.DecrefBlobs(ctx, hashes)
	}
	s.scheduleIncrementalVacuum(true, false)
	return nil
}

// DeleteResourceByName deletes an entry from a named registry table by id or name and bumps config_rev.
func (s *Store) DeleteResourceByName(ctx context.Context, table, keyCol, val string) error {
	allowed := map[string]string{
		"runners":          "id",
		"providers":        "id",
		"agent_profiles":   "slug",
		"skills_registry":  "name",
		"plugins_registry": "name",
		"mcp_servers":      "name",
	}
	col, ok := allowed[table]
	if !ok || (keyCol != "" && keyCol != col) {
		return fmt.Errorf("unsupported registry delete target %s", table)
	}
	_, err := s.mainDB.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE %s = ?`, table, col), val)
	if err == nil {
		_, _ = s.BumpConfigRev(ctx)
	}
	return err
}

func (s *Store) ListSessions(ctx context.Context, runnerID string, includeChildren bool) ([]SessionRecord, error) {
	q := `SELECT id, runner_id, parent_session_id, parent_tool_call_id, depth, title, workspace_path, worktree_id, project_path,
	             agent_profile_slug, model_id, provider_id, thinking_effort, permission_mode, acp_mode,
	             source_plugin_id, external_key, sidebar_visibility, status,
	             latest_context_tokens, context_window_limit, created_at, updated_at, last_active_at
	      FROM sessions WHERE 1=1`
	var args []any
	if !includeChildren {
		q += ` AND parent_session_id = '' AND depth = 0 AND id NOT LIKE 'sess_sub_%'`
	}
	if runnerID != "" {
		q += ` AND runner_id = ?`
		args = append(args, runnerID)
	}
	q += ` ORDER BY last_active_at DESC`
	rdb := s.readDB()
	rows, err := rdb.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionRecord
	for rows.Next() {
		r, err := scanSessionRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) > 0 {
		if twRows, twErr := rdb.QueryContext(ctx, `
			SELECT DISTINCT root_session_id FROM team_tasks
			UNION
			SELECT DISTINCT root_session_id FROM team_mailbox
		`); twErr == nil {
			defer twRows.Close()
			teamRoots := make(map[string]struct{})
			for twRows.Next() {
				var rootID string
				if err := twRows.Scan(&rootID); err == nil && rootID != "" {
					teamRoots[rootID] = struct{}{}
				}
			}
			for i := range out {
				if _, ok := teamRoots[out[i].ID]; ok {
					out[i].HasTeamwork = true
				}
			}
		}
	}
	return out, nil
}

// ListChildSessions returns all direct child sessions belonging to parentSessionID.
func (s *Store) ListChildSessions(ctx context.Context, parentSessionID string) ([]SessionRecord, error) {
	rows, err := s.readDB().QueryContext(ctx, `
		SELECT id, runner_id, parent_session_id, parent_tool_call_id, depth, title, workspace_path, worktree_id, project_path,
		       agent_profile_slug, model_id, provider_id, thinking_effort, permission_mode, acp_mode,
		       source_plugin_id, external_key, sidebar_visibility, status,
		       latest_context_tokens, context_window_limit, created_at, updated_at, last_active_at
		FROM sessions WHERE parent_session_id = ? ORDER BY created_at ASC
	`, parentSessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionRecord
	for rows.Next() {
		r, err := scanSessionRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListSessionsByWorktree returns all active sessions currently bound to worktreeID.
func (s *Store) ListSessionsByWorktree(ctx context.Context, worktreeID string) ([]SessionRecord, error) {
	rows, err := s.mainDB.QueryContext(ctx, `
		SELECT id, runner_id, parent_session_id, parent_tool_call_id, depth, title, workspace_path, worktree_id, project_path,
		       agent_profile_slug, model_id, provider_id, thinking_effort, permission_mode, acp_mode,
		       source_plugin_id, external_key, sidebar_visibility, status,
		       latest_context_tokens, context_window_limit, created_at, updated_at, last_active_at
		FROM sessions WHERE worktree_id = ? ORDER BY last_active_at DESC
	`, worktreeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionRecord
	for rows.Next() {
		r, err := scanSessionRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func scanSessionRows(rows *sql.Rows) (SessionRecord, error) {
	var r SessionRecord
	err := rows.Scan(&r.ID, &r.RunnerID, &r.ParentSessionID, &r.ParentToolCallID, &r.Depth, &r.Title, &r.WorkspacePath, &r.WorktreeID, &r.ProjectPath,
		&r.AgentProfileSlug, &r.ModelID, &r.ProviderID, &r.ThinkingEffort, &r.PermissionMode, &r.AcpMode,
		&r.SourcePluginID, &r.ExternalKey, &r.SidebarVisibility, &r.Status,
		&r.LatestContextTokens, &r.ContextWindowLimit, &r.CreatedAt, &r.UpdatedAt, &r.LastActiveAt)
	return r, err
}

func scanSessionRow(row *sql.Row) (*SessionRecord, error) {
	var r SessionRecord
	err := row.Scan(&r.ID, &r.RunnerID, &r.ParentSessionID, &r.ParentToolCallID, &r.Depth, &r.Title, &r.WorkspacePath, &r.WorktreeID, &r.ProjectPath,
		&r.AgentProfileSlug, &r.ModelID, &r.ProviderID, &r.ThinkingEffort, &r.PermissionMode, &r.AcpMode,
		&r.SourcePluginID, &r.ExternalKey, &r.SidebarVisibility, &r.Status,
		&r.LatestContextTokens, &r.ContextWindowLimit, &r.CreatedAt, &r.UpdatedAt, &r.LastActiveAt)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

type SessionEvent struct {
	OutboxID   int64           `json:"-"` // local delivery handle, only sent in the envelope
	SessionID  string          `json:"session_id"`
	Seq        uint64          `json:"seq"`
	TurnIdx    int             `json:"turn_idx"`
	EventType  string          `json:"event_type"`
	Payload    json.RawMessage `json:"payload"`
	BlobHashes []string        `json:"blob_hashes,omitempty"`
	CreatedAt  int64           `json:"created_at"`
}

type OutboxEntry struct {
	ID        int64           `json:"id"`
	SessionID string          `json:"session_id"`
	Seq       uint64          `json:"seq"`
	FrameType string          `json:"frame_type"`
	FrameJSON json.RawMessage `json:"frame_json"`
	CreatedAt int64           `json:"created_at"`
}

// sessionMaxSeqLocked returns the current max seq for sessionID (caller must hold s.mu).
func (s *Store) sessionMaxSeqLocked(ctx context.Context, tx *sql.Tx, sessionID string) (uint64, error) {
	if s.sessionMaxSeq != nil {
		if maxSeq, ok := s.sessionMaxSeq[sessionID]; ok {
			return maxSeq, nil
		}
	}
	var maxSeq sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT MAX(seq) FROM session_events WHERE session_id = ?`, sessionID).Scan(&maxSeq); err != nil {
		return 0, err
	}
	val := uint64(maxSeq.Int64)
	if s.sessionMaxSeq != nil {
		s.sessionMaxSeq[sessionID] = val
	}
	return val, nil
}

// AppendSessionEvent atomically assigns the next monotonic seq (if ev.Seq == 0), persists the event,
// increments referenced blob ref_counts, and optionally enqueues an Outbox entry for offline sync.
func (s *Store) AppendSessionEvent(ctx context.Context, ev SessionEvent, enqueueOutbox bool) (SessionEvent, error) {
	return s.appendSessionEvent(ctx, ev, enqueueOutbox, "", 0)
}

// AppendRunnerEvent returns seq zero for an already committed delivery. The
// Server owns per-session ordering: Runner-local sequence numbers are ignored so
// a Runner snapshot re-import or truncation can never leave gaps in the Server log.
func (s *Store) AppendRunnerEvent(ctx context.Context, ev SessionEvent, runnerID string, outboxID int64) (SessionEvent, error) {
	ev.Seq = 0
	return s.appendSessionEvent(ctx, ev, false, runnerID, outboxID)
}

func (s *Store) appendSessionEvent(ctx context.Context, ev SessionEvent, enqueueOutbox bool, runnerID string, outboxID int64) (SessionEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return ev, err
	}
	defer func() { _ = tx.Rollback() }()

	if outboxID > 0 && runnerID != "" {
		res, err := tx.ExecContext(ctx, `INSERT INTO runner_event_receipts(session_id,runner_id,outbox_id,created_at)
			VALUES(?,?,?,?) ON CONFLICT DO NOTHING`, ev.SessionID, runnerID, outboxID, ev.CreatedAt)
		if err != nil {
			return ev, err
		}
		if count, err := res.RowsAffected(); err != nil || count == 0 {
			return SessionEvent{}, err
		}
	}

	maxSeq, err := s.sessionMaxSeqLocked(ctx, tx, ev.SessionID)
	if err != nil {
		return ev, err
	}
	// Guarantee strictly monotonic sequence numbers even if Runner's local seq counter started lower than Server's history!
	if ev.Seq == 0 || ev.Seq <= maxSeq {
		ev.Seq = maxSeq + 1
	}
	if ev.CreatedAt == 0 {
		ev.CreatedAt = time.Now().UnixMilli()
	}
	if len(ev.Payload) == 0 {
		ev.Payload = json.RawMessage(`{}`)
	}
	hashesStr := "[]"
	if len(ev.BlobHashes) > 0 {
		if hashesJSON, err := json.Marshal(ev.BlobHashes); err == nil && len(hashesJSON) > 0 && string(hashesJSON) != "null" {
			hashesStr = string(hashesJSON)
		}
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO session_events (session_id, seq, turn_idx, event_type, payload_json, blob_hashes_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, seq) DO NOTHING
	`, ev.SessionID, ev.Seq, ev.TurnIdx, ev.EventType, string(ev.Payload), hashesStr, ev.CreatedAt)
	if err != nil {
		return ev, err
	}

	if len(ev.BlobHashes) > 0 {
		if err := IncrefBlobs(ctx, tx, ev.BlobHashes); err != nil {
			return ev, err
		}
	}

	_, _ = tx.ExecContext(ctx, `UPDATE sessions SET updated_at = ?, last_active_at = ? WHERE id = ?`, ev.CreatedAt, ev.CreatedAt, ev.SessionID)

	if enqueueOutbox {
		frameBytes, err := json.Marshal(ev)
		if err != nil {
			return ev, err
		}
		res, err := tx.ExecContext(ctx, `
			INSERT INTO outbox_events (session_id, seq, frame_type, frame_json, acked, created_at)
			VALUES (?, ?, 'session.event', ?, 0, ?)
		`, ev.SessionID, ev.Seq, string(frameBytes), ev.CreatedAt)
		if err != nil {
			return ev, err
		}
		ev.OutboxID, err = res.LastInsertId()
		if err != nil {
			return ev, err
		}
	}

	if err := tx.Commit(); err != nil {
		return ev, err
	}
	if s.sessionMaxSeq != nil && ev.Seq > maxSeq {
		s.sessionMaxSeq[ev.SessionID] = ev.Seq
	}
	return ev, nil
}

// EnqueueOutboxEvent queues an already-persisted SessionEvent into outbox_events
// for later Server replay without inserting a duplicate session_events row.
func (s *Store) EnqueueOutboxEvent(ctx context.Context, ev SessionEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if ev.CreatedAt == 0 {
		ev.CreatedAt = time.Now().UnixMilli()
	}
	frameBytes, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	_, err = s.mainDB.ExecContext(ctx, `
		INSERT INTO outbox_events (session_id, seq, frame_type, frame_json, acked, created_at)
		VALUES (?, ?, 'session.event', ?, 0, ?)
	`, ev.SessionID, ev.Seq, string(frameBytes), ev.CreatedAt)
	return err
}

// AppendSessionEventsBatch atomically persists a slice of session events in a single SQLite
// transaction with prepared statements, assigning strictly monotonic sequence numbers per session.
func (s *Store) AppendSessionEventsBatch(ctx context.Context, events []SessionEvent, enqueueOutbox bool) ([]SessionEvent, error) {
	if len(events) == 0 {
		return nil, nil
	}
	if len(events) == 1 {
		saved, err := s.AppendSessionEvent(ctx, events[0], enqueueOutbox)
		if err != nil {
			return nil, err
		}
		return []SessionEvent{saved}, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	insertEvStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO session_events (session_id, seq, turn_idx, event_type, payload_json, blob_hashes_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, seq) DO NOTHING
	`)
	if err != nil {
		return nil, err
	}
	defer insertEvStmt.Close()

	var insertOutboxStmt *sql.Stmt
	if enqueueOutbox {
		insertOutboxStmt, err = tx.PrepareContext(ctx, `
			INSERT INTO outbox_events (session_id, seq, frame_type, frame_json, acked, created_at)
			VALUES (?, ?, 'session.event', ?, 0, ?)
		`)
		if err != nil {
			return nil, err
		}
		defer insertOutboxStmt.Close()
	}

	nowMs := time.Now().UnixMilli()
	localMax := make(map[string]uint64, 4)
	latestTs := make(map[string]int64, 4)
	var allHashes []string
	out := make([]SessionEvent, len(events))

	for i, ev := range events {
		maxSeq, ok := localMax[ev.SessionID]
		if !ok {
			var qErr error
			maxSeq, qErr = s.sessionMaxSeqLocked(ctx, tx, ev.SessionID)
			if qErr != nil {
				return nil, qErr
			}
		}
		if ev.Seq == 0 || ev.Seq <= maxSeq {
			ev.Seq = maxSeq + 1
		}
		localMax[ev.SessionID] = ev.Seq
		if ev.CreatedAt == 0 {
			ev.CreatedAt = nowMs
		}
		if ev.CreatedAt > latestTs[ev.SessionID] {
			latestTs[ev.SessionID] = ev.CreatedAt
		}
		if len(ev.Payload) == 0 {
			ev.Payload = json.RawMessage(`{}`)
		}
		hashesStr := "[]"
		if len(ev.BlobHashes) > 0 {
			if hashesJSON, mErr := json.Marshal(ev.BlobHashes); mErr == nil && len(hashesJSON) > 0 && string(hashesJSON) != "null" {
				hashesStr = string(hashesJSON)
			}
			allHashes = append(allHashes, ev.BlobHashes...)
		}

		if _, err := insertEvStmt.ExecContext(ctx, ev.SessionID, ev.Seq, ev.TurnIdx, ev.EventType, string(ev.Payload), hashesStr, ev.CreatedAt); err != nil {
			return nil, err
		}
		if enqueueOutbox {
			frameBytes, _ := json.Marshal(ev)
			if _, err := insertOutboxStmt.ExecContext(ctx, ev.SessionID, ev.Seq, string(frameBytes), ev.CreatedAt); err != nil {
				return nil, err
			}
		}
		out[i] = ev
	}

	if len(allHashes) > 0 {
		if err := IncrefBlobs(ctx, tx, allHashes); err != nil {
			return nil, err
		}
	}
	for sid, ts := range latestTs {
		_, _ = tx.ExecContext(ctx, `UPDATE sessions SET updated_at = ?, last_active_at = ? WHERE id = ?`, ts, ts, sid)
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if s.sessionMaxSeq != nil {
		for sid, seq := range localMax {
			s.sessionMaxSeq[sid] = seq
		}
	}
	return out, nil
}

// ListSessionEventsAfter returns all events for sessionID with seq > afterSeq ordered by seq ASC.
func (s *Store) ListSessionEventsAfter(ctx context.Context, sessionID string, afterSeq uint64) ([]SessionEvent, error) {
	return queryEventsFromDB(ctx, s.readDB(), sessionID, afterSeq)
}

// ListSessionEventsPage returns up to limit events for sessionID ordered by seq ASC.
// If beforeSeq > 0, it returns the latest `limit` events with seq < beforeSeq.
// Otherwise it returns the latest `limit` events in the session.
// The returned boolean `hasMore` is true when older events exist before the first returned event.
func (s *Store) ListSessionEventsPage(ctx context.Context, sessionID string, beforeSeq uint64, limit int) ([]SessionEvent, bool, error) {
	if limit <= 0 {
		evs, err := s.ListSessionEventsAfter(ctx, sessionID, 0)
		return evs, false, err
	}
	fetchLimit := limit + 1
	var rows *sql.Rows
	var err error
	rdb := s.readDB()
	if beforeSeq > 0 {
		rows, err = rdb.QueryContext(ctx, `
			SELECT session_id, seq, turn_idx, event_type, payload_json, blob_hashes_json, created_at
			FROM session_events WHERE session_id = ? AND seq < ? ORDER BY seq DESC LIMIT ?
		`, sessionID, beforeSeq, fetchLimit)
	} else {
		rows, err = rdb.QueryContext(ctx, `
			SELECT session_id, seq, turn_idx, event_type, payload_json, blob_hashes_json, created_at
			FROM session_events WHERE session_id = ? ORDER BY seq DESC LIMIT ?
		`, sessionID, fetchLimit)
	}
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	desc := make([]SessionEvent, 0, fetchLimit)
	for rows.Next() {
		var ev SessionEvent
		var payloadStr, hashesStr string
		if err := rows.Scan(&ev.SessionID, &ev.Seq, &ev.TurnIdx, &ev.EventType, &payloadStr, &hashesStr, &ev.CreatedAt); err != nil {
			return nil, false, err
		}
		ev.Payload = json.RawMessage(payloadStr)
		if hashesStr != "" && hashesStr != "[]" && hashesStr != "null" {
			_ = json.Unmarshal([]byte(hashesStr), &ev.BlobHashes)
		}
		desc = append(desc, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	hasMore := false
	if len(desc) > limit {
		hasMore = true
		desc = desc[:limit]
	}
	// Reverse to seq ASC order
	for i, j := 0, len(desc)-1; i < j; i, j = i+1, j-1 {
		desc[i], desc[j] = desc[j], desc[i]
	}
	return desc, hasMore, nil
}

// TruncateSessionEventsFrom atomically deletes all session_events with seq >= fromSeq
// (alongside corresponding turn_telemetry, file_checkpoints, and exclusive CAS blobs) and refreshes
// latest_context_tokens / updated_at so editing a message rolls back the timeline cleanly.
func (s *Store) TruncateSessionEventsFrom(ctx context.Context, sessionID string, fromSeq uint64) (int64, error) {
	if fromSeq == 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var cutoffMs, minTruncTurn, maxTruncTurn int64
	_ = tx.QueryRowContext(
		ctx,
		`SELECT COALESCE(MIN(created_at), 0), COALESCE(MIN(turn_idx), 0), COALESCE(MAX(turn_idx), 0)
		 FROM session_events WHERE session_id = ? AND seq >= ?`,
		sessionID, fromSeq,
	).Scan(&cutoffMs, &minTruncTurn, &maxTruncTurn)

	var remainingCount, maxRemainingTurn int64
	_ = tx.QueryRowContext(
		ctx,
		`SELECT COUNT(*), COALESCE(MAX(turn_idx), -1) FROM session_events WHERE session_id = ? AND seq < ?`,
		sessionID, fromSeq,
	).Scan(&remainingCount, &maxRemainingTurn)

	var hashes []string
	evRows, qErr := tx.QueryContext(ctx, `SELECT blob_hashes_json FROM session_events WHERE session_id = ? AND seq >= ?`, sessionID, fromSeq)
	if qErr == nil {
		for evRows.Next() {
			var raw string
			if evRows.Scan(&raw) == nil && raw != "" && raw != "[]" {
				var hs []string
				_ = json.Unmarshal([]byte(raw), &hs)
				hashes = append(hashes, hs...)
			}
		}
		evRows.Close()
	}
	cpRows, cpErr := tx.QueryContext(ctx, `SELECT blob_hash FROM file_checkpoints WHERE session_id = ? AND event_seq >= ? AND blob_hash != ''`, sessionID, int64(fromSeq))
	if cpErr == nil {
		for cpRows.Next() {
			var h string
			if cpRows.Scan(&h) == nil && h != "" {
				hashes = append(hashes, h)
			}
		}
		cpRows.Close()
	}

	_, _ = tx.ExecContext(ctx, `DELETE FROM file_checkpoints WHERE session_id = ? AND event_seq >= ?`, sessionID, int64(fromSeq))

	if _, err := tx.ExecContext(ctx, `DELETE FROM outbox_events WHERE session_id = ? AND seq >= ?`, sessionID, fromSeq); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM session_events WHERE session_id = ? AND seq >= ?`, sessionID, fromSeq)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()

	if n > 0 {
		var telWhere string
		var telArgs []any
		switch {
		case remainingCount == 0:
			telWhere = `session_id = ?`
			telArgs = []any{sessionID}
		case maxTruncTurn > 0 && minTruncTurn > maxRemainingTurn:
			telWhere = `session_id = ? AND turn_idx >= ?`
			telArgs = []any{sessionID, minTruncTurn}
		case cutoffMs > 0:
			telWhere = `session_id = ? AND recorded_at >= ?`
			telArgs = []any{sessionID, cutoffMs / 1000}
		}
		if telWhere != "" {
			telRows, tErr := tx.QueryContext(ctx, `SELECT breakdown_json, system_prompt_blob_hash, raw_trace_blob_hash FROM turn_telemetry WHERE `+telWhere, telArgs...)
			if tErr == nil {
				for telRows.Next() {
					var bdStr, sysH, rawH string
					if telRows.Scan(&bdStr, &sysH, &rawH) == nil {
						if sysH != "" {
							hashes = append(hashes, sysH)
						}
						if rawH != "" {
							hashes = append(hashes, rawH)
						}
						if bdStr != "" && bdStr != "[]" {
							var items []ContextCategoryItem
							_ = json.Unmarshal([]byte(bdStr), &items)
							for _, it := range items {
								if it.BlobHash != "" {
									hashes = append(hashes, it.BlobHash)
								}
							}
						}
					}
				}
				telRows.Close()
			}
			_, _ = tx.ExecContext(ctx, `DELETE FROM turn_telemetry WHERE `+telWhere, telArgs...)
		}
	}

	var latestTokens int
	_ = tx.QueryRowContext(
		ctx,
		`SELECT COALESCE((SELECT total_context_tokens FROM turn_telemetry WHERE session_id = ? ORDER BY recorded_at DESC, rowid DESC LIMIT 1), 0)`,
		sessionID,
	).Scan(&latestTokens)
	_, _ = tx.ExecContext(
		ctx,
		`UPDATE sessions SET latest_context_tokens = ?, updated_at = ? WHERE id = ?`,
		latestTokens, time.Now().UnixMilli(), sessionID,
	)

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	delete(s.sessionMaxSeq, sessionID)
	if len(hashes) > 0 {
		_ = s.DecrefBlobs(ctx, hashes)
	}
	return n, nil
}

// ForkSessionResult summarizes a forked session without forcing callers to hydrate
// potentially megabytes of event payloads into Go memory.
type ForkSessionResult struct {
	Session      SessionRecord
	CopiedEvents int
	IsAtTip      bool
}

// ForkSessionMeta creates a new session copying events from sourceSessionID up to upToSeq
// purely inside SQLite (never loading payload_json into Go memory).
// If upToSeq == 0, copies all events; if excludeAll is true, copies 0 events.
func (s *Store) ForkSessionMeta(ctx context.Context, sourceSessionID string, upToSeq uint64, excludeAll bool, newTitle string) (ForkSessionResult, error) {
	src, err := s.GetSession(ctx, sourceSessionID)
	if err != nil {
		return ForkSessionResult{}, err
	}
	title := newTitle
	if title == "" {
		base := src.Title
		if base == "" {
			base = "Session"
		}
		title = "branch of " + base
	}

	now := time.Now().UnixMilli()
	agentSlug := src.AgentProfileSlug
	if agentSlug == "" {
		agentSlug = "main"
	}
	permMode := src.PermissionMode
	if permMode == "" {
		permMode = "interactive"
	}
	ctxLimit := src.ContextWindowLimit
	if ctxLimit <= 0 {
		ctxLimit = 200000
	}
	forked := SessionRecord{
		ID:                 newID("sess"),
		RunnerID:           src.RunnerID,
		Title:              title,
		WorkspacePath:      src.WorkspacePath,
		WorktreeID:         src.WorktreeID,
		ProjectPath:        src.ProjectPath,
		AgentProfileSlug:   agentSlug,
		ModelID:            src.ModelID,
		ProviderID:         src.ProviderID,
		ThinkingEffort:     src.ThinkingEffort,
		PermissionMode:     permMode,
		AcpMode:            src.AcpMode,
		SidebarVisibility:  "default",
		Status:             "idle",
		ContextWindowLimit: ctxLimit,
		CreatedAt:          now,
		UpdatedAt:          now,
		LastActiveAt:       now,
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return ForkSessionResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sessions (
			id, runner_id, parent_session_id, parent_tool_call_id, depth, title, workspace_path, worktree_id, project_path,
			agent_profile_slug, model_id, provider_id, thinking_effort, permission_mode, acp_mode,
			source_plugin_id, external_key, sidebar_visibility, status,
			latest_context_tokens, context_window_limit, created_at, updated_at, last_active_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, forked.ID, forked.RunnerID, forked.ParentSessionID, forked.ParentToolCallID, forked.Depth, forked.Title, forked.WorkspacePath, forked.WorktreeID, forked.ProjectPath,
		forked.AgentProfileSlug, forked.ModelID, forked.ProviderID, forked.ThinkingEffort, forked.PermissionMode, forked.AcpMode,
		forked.SourcePluginID, forked.ExternalKey, forked.SidebarVisibility, forked.Status,
		forked.LatestContextTokens, forked.ContextWindowLimit, forked.CreatedAt, forked.UpdatedAt, forked.LastActiveAt); err != nil {
		return ForkSessionResult{}, err
	}

	if excludeAll {
		var anySeq uint64
		hasEvents := tx.QueryRowContext(ctx, `SELECT seq FROM session_events WHERE session_id = ? LIMIT 1`, sourceSessionID).Scan(&anySeq) == nil
		if err := tx.Commit(); err != nil {
			return ForkSessionResult{}, err
		}
		return ForkSessionResult{
			Session:      forked,
			CopiedEvents: 0,
			IsAtTip:      !hasEvents,
		}, nil
	}

	type eventMeta struct {
		seq       uint64
		turnIdx   int
		eventType string
	}

	var metaRows []eventMeta
	if upToSeq > 0 {
		rows, qErr := tx.QueryContext(ctx, `
			SELECT seq, turn_idx, event_type
			FROM session_events
			WHERE session_id = ? AND seq <= ?
			ORDER BY seq ASC
		`, sourceSessionID, upToSeq)
		if qErr != nil {
			return ForkSessionResult{}, qErr
		}
		for rows.Next() {
			var m eventMeta
			if err := rows.Scan(&m.seq, &m.turnIdx, &m.eventType); err != nil {
				rows.Close()
				return ForkSessionResult{}, err
			}
			metaRows = append(metaRows, m)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return ForkSessionResult{}, err
		}
		rows.Close()
	} else {
		rows, qErr := tx.QueryContext(ctx, `
			SELECT seq, turn_idx, event_type
			FROM session_events
			WHERE session_id = ?
			ORDER BY seq ASC
		`, sourceSessionID)
		if qErr != nil {
			return ForkSessionResult{}, qErr
		}
		for rows.Next() {
			var m eventMeta
			if err := rows.Scan(&m.seq, &m.turnIdx, &m.eventType); err != nil {
				rows.Close()
				return ForkSessionResult{}, err
			}
			metaRows = append(metaRows, m)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return ForkSessionResult{}, err
		}
		rows.Close()
	}

	var trailingRows []eventMeta
	if upToSeq > 0 {
		tRows, tErr := tx.QueryContext(ctx, `
			SELECT seq, turn_idx, event_type
			FROM session_events
			WHERE session_id = ? AND seq > ?
			ORDER BY seq ASC
			LIMIT 3
		`, sourceSessionID, upToSeq)
		if tErr != nil {
			return ForkSessionResult{}, tErr
		}
		for tRows.Next() {
			var m eventMeta
			if err := tRows.Scan(&m.seq, &m.turnIdx, &m.eventType); err != nil {
				tRows.Close()
				return ForkSessionResult{}, err
			}
			trailingRows = append(trailingRows, m)
		}
		if err := tRows.Err(); err != nil {
			tRows.Close()
			return ForkSessionResult{}, err
		}
		tRows.Close()
	}

	openAgentRun := false
	lastTurnIdx := 0
	copiedCount := 0
	var copyMaxSeq uint64

	for _, ev := range metaRows {
		copiedCount++
		copyMaxSeq = ev.seq
		if ev.turnIdx > 0 {
			lastTurnIdx = ev.turnIdx
		}
		switch ev.eventType {
		case "agent_start":
			openAgentRun = true
		case "agent_end":
			openAgentRun = false
		}
	}

	trailingConsumed := 0
	for _, ev := range trailingRows {
		// Include immediately trailing turn_end / agent_end events that close the forked turn.
		if ev.eventType == "turn_end" && (ev.turnIdx == lastTurnIdx || lastTurnIdx == 0) {
			// allow copying closing turn_end
		} else if ev.eventType == "agent_end" && openAgentRun {
			// allow copying closing agent_end, then stop
		} else {
			break
		}
		copiedCount++
		trailingConsumed++
		copyMaxSeq = ev.seq
		if ev.turnIdx > 0 {
			lastTurnIdx = ev.turnIdx
		}
		switch ev.eventType {
		case "agent_start":
			openAgentRun = true
		case "agent_end":
			openAgentRun = false
		}
		if !openAgentRun {
			break
		}
	}

	isAtTip := upToSeq == 0 || trailingConsumed == len(trailingRows)

	if copiedCount > 0 {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO session_events (session_id, seq, turn_idx, event_type, payload_json, blob_hashes_json, created_at)
			SELECT ?, ROW_NUMBER() OVER (ORDER BY seq ASC), turn_idx, event_type, payload_json, blob_hashes_json, created_at
			FROM session_events
			WHERE session_id = ? AND seq <= ?
			ORDER BY seq ASC
		`, forked.ID, sourceSessionID, copyMaxSeq); err != nil {
			return ForkSessionResult{}, err
		}

		// Only scan rows that actually reference CAS blobs.
		var allHashes []string
		bRows, bErr := tx.QueryContext(ctx, `
			SELECT blob_hashes_json
			FROM session_events
			WHERE session_id = ? AND seq <= ?
			  AND blob_hashes_json != '' AND blob_hashes_json != '[]' AND blob_hashes_json != 'null'
		`, sourceSessionID, copyMaxSeq)
		if bErr == nil {
			for bRows.Next() {
				var raw string
				if bRows.Scan(&raw) == nil && raw != "" && raw != "[]" {
					var hs []string
					if json.Unmarshal([]byte(raw), &hs) == nil {
						allHashes = append(allHashes, hs...)
					}
				}
			}
			bRows.Close()
		}
		if len(allHashes) > 0 {
			if err := IncrefBlobs(ctx, tx, allHashes); err != nil {
				return ForkSessionResult{}, err
			}
		}
	}

	// Guarantee a forked session NEVER remains stuck in running/streaming state!
	if openAgentRun {
		copiedCount++
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO session_events (session_id, seq, turn_idx, event_type, payload_json, blob_hashes_json, created_at)
			VALUES (?, ?, ?, 'agent_end', '{"type":"agent_end"}', '[]', ?)
		`, forked.ID, copiedCount, lastTurnIdx, now); err != nil {
			return ForkSessionResult{}, err
		}
	}

	if err := tx.Commit(); err != nil {
		return ForkSessionResult{}, err
	}
	if s.sessionMaxSeq != nil && copiedCount > 0 {
		s.sessionMaxSeq[forked.ID] = uint64(copiedCount)
	}
	return ForkSessionResult{
		Session:      forked,
		CopiedEvents: copiedCount,
		IsAtTip:      isAtTip,
	}, nil
}

// ForkSession creates a new session copying events from sourceSessionID up to upToSeq
// (if upToSeq == 0, copies all events; if excludeAll is true, copies 0 events).
func (s *Store) ForkSession(ctx context.Context, sourceSessionID string, upToSeq uint64, excludeAll bool, newTitle string) (SessionRecord, []SessionEvent, error) {
	res, err := s.ForkSessionMeta(ctx, sourceSessionID, upToSeq, excludeAll, newTitle)
	if err != nil {
		return SessionRecord{}, nil, err
	}
	if res.CopiedEvents == 0 {
		return res.Session, nil, nil
	}
	copied, err := s.ListSessionEventsAfter(ctx, res.Session.ID, 0)
	if err != nil {
		return res.Session, nil, err
	}
	return res.Session, copied, nil
}

// ImportSessionSnapshot replaces a session's local event log with the authoritative
// Server snapshot (used by Runner sync for fork/truncate/history recovery). Events are
// replaced rather than appended so repeated syncs never duplicate history or leave the
// Runner's local sequence counter ahead of the Server.
func (s *Store) ImportSessionSnapshot(ctx context.Context, sess SessionRecord, events []SessionEvent) error {
	if _, err := s.CreateOrUpdateSession(ctx, sess); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var oldHashes []string
	if hashRows, hErr := tx.QueryContext(ctx, `SELECT blob_hashes_json FROM session_events WHERE session_id = ?`, sess.ID); hErr == nil {
		for hashRows.Next() {
			var raw string
			if hashRows.Scan(&raw) == nil && raw != "" && raw != "[]" {
				var hs []string
				if json.Unmarshal([]byte(raw), &hs) == nil {
					oldHashes = append(oldHashes, hs...)
				}
			}
		}
		hashRows.Close()
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM session_events WHERE session_id = ?`, sess.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM outbox_events WHERE session_id = ?`, sess.ID); err != nil {
		return err
	}

	var newHashes []string
	var lastSeq uint64
	var latestTs int64
	if len(events) > 0 {
		insertStmt, err := tx.PrepareContext(ctx, `
			INSERT INTO session_events (session_id, seq, turn_idx, event_type, payload_json, blob_hashes_json, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(session_id, seq) DO NOTHING
		`)
		if err != nil {
			return err
		}
		defer insertStmt.Close()
		nowMs := time.Now().UnixMilli()
		for _, ev := range events {
			seq := ev.Seq
			if seq == 0 || seq <= lastSeq {
				seq = lastSeq + 1
			}
			lastSeq = seq
			if ev.CreatedAt == 0 {
				ev.CreatedAt = nowMs
			}
			if ev.CreatedAt > latestTs {
				latestTs = ev.CreatedAt
			}
			if len(ev.Payload) == 0 {
				ev.Payload = json.RawMessage(`{}`)
			}
			hashesStr := "[]"
			if len(ev.BlobHashes) > 0 {
				if hashesJSON, mErr := json.Marshal(ev.BlobHashes); mErr == nil && len(hashesJSON) > 0 && string(hashesJSON) != "null" {
					hashesStr = string(hashesJSON)
				}
				newHashes = append(newHashes, ev.BlobHashes...)
			}
			if _, err := insertStmt.ExecContext(ctx, sess.ID, seq, ev.TurnIdx, ev.EventType, string(ev.Payload), hashesStr, ev.CreatedAt); err != nil {
				return err
			}
		}
	}
	if len(newHashes) > 0 {
		if err := IncrefBlobs(ctx, tx, newHashes); err != nil {
			return err
		}
	}
	if latestTs > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET updated_at = ?, last_active_at = ? WHERE id = ?`, latestTs, latestTs, sess.ID); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if s.sessionMaxSeq != nil {
		if lastSeq > 0 {
			s.sessionMaxSeq[sess.ID] = lastSeq
		} else {
			delete(s.sessionMaxSeq, sess.ID)
		}
	}
	if len(oldHashes) > 0 {
		_ = s.DecrefBlobs(ctx, oldHashes)
	}
	return nil
}

// AppendImportedSessionSnapshotChunk appends a follow-up chunk of a multi-frame
// Server snapshot without deleting previously imported events or enqueueing outbox rows.
func (s *Store) AppendImportedSessionSnapshotChunk(ctx context.Context, sessID string, events []SessionEvent) error {
	if len(events) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	lastSeq, err := s.sessionMaxSeqLocked(ctx, tx, sessID)
	if err != nil {
		return err
	}
	insertStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO session_events (session_id, seq, turn_idx, event_type, payload_json, blob_hashes_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, seq) DO NOTHING
	`)
	if err != nil {
		return err
	}
	defer insertStmt.Close()

	var newHashes []string
	var latestTs int64
	nowMs := time.Now().UnixMilli()
	for _, ev := range events {
		seq := ev.Seq
		if seq == 0 || seq <= lastSeq {
			seq = lastSeq + 1
		}
		lastSeq = seq
		if ev.CreatedAt == 0 {
			ev.CreatedAt = nowMs
		}
		if ev.CreatedAt > latestTs {
			latestTs = ev.CreatedAt
		}
		if len(ev.Payload) == 0 {
			ev.Payload = json.RawMessage(`{}`)
		}
		hashesStr := "[]"
		if len(ev.BlobHashes) > 0 {
			if hashesJSON, mErr := json.Marshal(ev.BlobHashes); mErr == nil && len(hashesJSON) > 0 && string(hashesJSON) != "null" {
				hashesStr = string(hashesJSON)
			}
			newHashes = append(newHashes, ev.BlobHashes...)
		}
		if _, err := insertStmt.ExecContext(ctx, sessID, seq, ev.TurnIdx, ev.EventType, string(ev.Payload), hashesStr, ev.CreatedAt); err != nil {
			return err
		}
	}
	if len(newHashes) > 0 {
		if err := IncrefBlobs(ctx, tx, newHashes); err != nil {
			return err
		}
	}
	if latestTs > 0 {
		_, _ = tx.ExecContext(ctx, `UPDATE sessions SET updated_at = CASE WHEN ? > updated_at THEN ? ELSE updated_at END, last_active_at = CASE WHEN ? > last_active_at THEN ? ELSE last_active_at END WHERE id = ?`, latestTs, latestTs, latestTs, latestTs, sessID)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if s.sessionMaxSeq != nil && lastSeq > 0 {
		s.sessionMaxSeq[sessID] = lastSeq
	}
	return nil
}

func queryEventsFromDB(ctx context.Context, db *sql.DB, sessionID string, afterSeq uint64) ([]SessionEvent, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT session_id, seq, turn_idx, event_type, payload_json, blob_hashes_json, created_at
		FROM session_events WHERE session_id = ? AND seq > ? ORDER BY seq ASC
	`, sessionID, afterSeq)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionEvent
	for rows.Next() {
		var ev SessionEvent
		var payloadStr, hashesStr string
		if err := rows.Scan(&ev.SessionID, &ev.Seq, &ev.TurnIdx, &ev.EventType, &payloadStr, &hashesStr, &ev.CreatedAt); err != nil {
			return nil, err
		}
		ev.Payload = json.RawMessage(payloadStr)
		if hashesStr != "" && hashesStr != "[]" && hashesStr != "null" {
			_ = json.Unmarshal([]byte(hashesStr), &ev.BlobHashes)
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (s *Store) ListUnackedOutbox(ctx context.Context, limit int) ([]OutboxEntry, error) {
	return s.ListUnackedOutboxAfter(ctx, 0, limit)
}

func (s *Store) ListUnackedOutboxAfter(ctx context.Context, after int64, limit int) ([]OutboxEntry, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.mainDB.QueryContext(ctx, `
		SELECT id, session_id, seq, frame_type, frame_json, created_at
		FROM outbox_events WHERE acked = 0 AND id > ? ORDER BY id ASC LIMIT ?
	`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutboxEntry
	for rows.Next() {
		var e OutboxEntry
		var fStr string
		if err := rows.Scan(&e.ID, &e.SessionID, &e.Seq, &e.FrameType, &fStr, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.FrameJSON = json.RawMessage(fStr)
		out = append(out, e)
	}
	return out, rows.Err()
}

// AckOutboxEvent removes exactly the acknowledged delivery. The sequence-only
// branch is for older servers that do not echo outbox_id.
func (s *Store) AckOutboxEvent(ctx context.Context, id int64, sessionID string, seq uint64) error {
	if id > 0 {
		_, err := s.mainDB.ExecContext(ctx, `DELETE FROM outbox_events WHERE id=? AND session_id=? AND seq=?`, id, sessionID, seq)
		return err
	}
	_, err := s.mainDB.ExecContext(ctx, `DELETE FROM outbox_events WHERE session_id=? AND seq=?`, sessionID, seq)
	return err
}

func (s *Store) AckOutboxUpTo(ctx context.Context, maxID int64) error {
	_, err := s.mainDB.ExecContext(ctx, `DELETE FROM outbox_events WHERE id <= ?`, maxID)
	return err
}

// ContextCategoryItem represents one of the 6 Context Windows categories in UI & Trace.
type ContextCategoryItem struct {
	Category string `json:"category"` // "messages"|"system_tools"|"system_prompt"|"mcp_tools"|"skills"|"meta_context"
	Bytes    int    `json:"bytes"`
	Tokens   int    `json:"tokens"`
	Pct      float64 `json:"pct"`
	BlobHash string `json:"blob_hash,omitempty"`
}

type TurnTelemetry struct {
	ID                   string                `json:"id"`
	SessionID            string                `json:"session_id"`
	TurnIdx              int                   `json:"turn_idx"`
	RunnerID             string                `json:"runner_id"`
	ProviderID           string                `json:"provider_id"`
	ModelID              string                `json:"model_id"`
	TriggerSource        string                `json:"trigger_source"` // "chat" | "subagent" | "cron"
	ContextWindow        int                   `json:"context_window"`
	TotalContextTokens   int                   `json:"total_context_tokens"`
	WindowUtilizationPct float64               `json:"window_utilization_pct"`
	InputTokens          int                   `json:"input_tokens"`
	OutputTokens         int                   `json:"output_tokens"`
	ReasoningTokens      int                   `json:"reasoning_tokens"`
	CacheReadTokens      int                   `json:"cache_read_tokens"`
	CacheWriteTokens     int                   `json:"cache_write_tokens"`
	CacheHitRatePct      float64               `json:"cache_hit_rate_pct"`
	EstimatedCostUSD     float64               `json:"estimated_cost_usd"`
	CacheSavedUSD        float64               `json:"cache_saved_usd"`
	Breakdown            []ContextCategoryItem `json:"breakdown"`
	SystemPromptBlobHash string                `json:"system_prompt_blob_hash,omitempty"`
	RawTraceBlobHash     string                `json:"raw_trace_blob_hash,omitempty"`
	TTFTMS               int64                 `json:"ttft_ms"`
	DurationMS           int64                 `json:"duration_ms"`
	RecordedAt           int64                 `json:"recorded_at"` // Unix seconds
}

// RecordTurnTelemetry atomically writes turn_telemetry, increments referenced CAS blob ref_counts,
// updates session context utilization, and UPSERTs usage_rollups_hourly!
func (s *Store) RecordTurnTelemetry(ctx context.Context, t TurnTelemetry) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if t.ID == "" {
		t.ID = newID("tel")
	}
	if t.TriggerSource == "" {
		t.TriggerSource = "chat"
	}
	if t.RecordedAt == 0 {
		t.RecordedAt = time.Now().Unix()
	}

	bdBytes, err := json.Marshal(t.Breakdown)
	if err != nil {
		return fmt.Errorf("store: marshal breakdown: %w", err)
	}

	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `
		INSERT INTO turn_telemetry (
			id, session_id, turn_idx, runner_id, provider_id, model_id, trigger_source,
			context_window, total_context_tokens, window_utilization_pct,
			input_tokens, output_tokens, reasoning_tokens, cache_read_tokens, cache_write_tokens, cache_hit_rate_pct,
			estimated_cost_usd, cache_saved_usd, breakdown_json, system_prompt_blob_hash, raw_trace_blob_hash,
			ttft_ms, duration_ms, recorded_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO NOTHING
	`, t.ID, t.SessionID, t.TurnIdx, t.RunnerID, t.ProviderID, t.ModelID, t.TriggerSource,
		t.ContextWindow, t.TotalContextTokens, t.WindowUtilizationPct,
		t.InputTokens, t.OutputTokens, t.ReasoningTokens, t.CacheReadTokens, t.CacheWriteTokens, t.CacheHitRatePct,
		t.EstimatedCostUSD, t.CacheSavedUSD, string(bdBytes), t.SystemPromptBlobHash, t.RawTraceBlobHash,
		t.TTFTMS, t.DurationMS, t.RecordedAt)
	if err != nil {
		return err
	}

	inserted, _ := res.RowsAffected()
	if inserted > 0 {
		var refHashes []string
		if t.SystemPromptBlobHash != "" {
			refHashes = append(refHashes, t.SystemPromptBlobHash)
		}
		if t.RawTraceBlobHash != "" {
			refHashes = append(refHashes, t.RawTraceBlobHash)
		}
		for _, item := range t.Breakdown {
			if item.BlobHash != "" {
				refHashes = append(refHashes, item.BlobHash)
			}
		}
		if err := IncrefBlobs(ctx, tx, refHashes); err != nil {
			return err
		}

		_, _ = tx.ExecContext(ctx, `
			UPDATE sessions SET latest_context_tokens = ?, context_window_limit = CASE WHEN ? > 0 THEN ? ELSE context_window_limit END
			WHERE id = ?
		`, t.TotalContextTokens, t.ContextWindow, t.ContextWindow, t.SessionID)

		hourBucket := t.RecordedAt - (t.RecordedAt % 3600)
		_, err = tx.ExecContext(ctx, `
			INSERT INTO usage_rollups_hourly (
				hour_bucket, runner_id, provider_id, model_id, trigger_source,
				turn_count, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
				estimated_cost_usd, cache_saved_usd
			) VALUES (?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(hour_bucket, runner_id, provider_id, model_id, trigger_source) DO UPDATE SET
				turn_count         = usage_rollups_hourly.turn_count + 1,
				input_tokens       = usage_rollups_hourly.input_tokens + excluded.input_tokens,
				output_tokens      = usage_rollups_hourly.output_tokens + excluded.output_tokens,
				cache_read_tokens  = usage_rollups_hourly.cache_read_tokens + excluded.cache_read_tokens,
				cache_write_tokens = usage_rollups_hourly.cache_write_tokens + excluded.cache_write_tokens,
				estimated_cost_usd = usage_rollups_hourly.estimated_cost_usd + excluded.estimated_cost_usd,
				cache_saved_usd    = usage_rollups_hourly.cache_saved_usd + excluded.cache_saved_usd
		`, hourBucket, t.RunnerID, t.ProviderID, t.ModelID, t.TriggerSource,
			t.InputTokens, t.OutputTokens, t.CacheReadTokens, t.CacheWriteTokens,
			t.EstimatedCostUSD, t.CacheSavedUSD)
		if err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (s *Store) ListSessionTelemetry(ctx context.Context, sessionID string) ([]TurnTelemetry, error) {
	rows, err := s.readDB().QueryContext(ctx, `
		SELECT id, session_id, turn_idx, runner_id, provider_id, model_id, trigger_source,
		       context_window, total_context_tokens, window_utilization_pct,
		       input_tokens, output_tokens, reasoning_tokens, cache_read_tokens, cache_write_tokens, cache_hit_rate_pct,
		       estimated_cost_usd, cache_saved_usd, breakdown_json, system_prompt_blob_hash, raw_trace_blob_hash,
		       ttft_ms, duration_ms, recorded_at
		FROM turn_telemetry WHERE session_id = ? ORDER BY recorded_at ASC, rowid ASC
	`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TurnTelemetry
	for rows.Next() {
		var t TurnTelemetry
		var bdStr string
		if err := rows.Scan(&t.ID, &t.SessionID, &t.TurnIdx, &t.RunnerID, &t.ProviderID, &t.ModelID, &t.TriggerSource,
			&t.ContextWindow, &t.TotalContextTokens, &t.WindowUtilizationPct,
			&t.InputTokens, &t.OutputTokens, &t.ReasoningTokens, &t.CacheReadTokens, &t.CacheWriteTokens, &t.CacheHitRatePct,
			&t.EstimatedCostUSD, &t.CacheSavedUSD, &bdStr, &t.SystemPromptBlobHash, &t.RawTraceBlobHash,
			&t.TTFTMS, &t.DurationMS, &t.RecordedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(bdStr), &t.Breakdown)
		out = append(out, t)
	}
	return out, rows.Err()
}
