package appplugin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/store"
)

// ProviderIDForPlugin returns the stable namespaced ProviderRecord.ID owned by pluginID.
// The `acp:` prefix is reserved exclusively for external ACP agents; plugins always use `plugin:`.
func ProviderIDForPlugin(pluginID string) string {
	return "plugin:" + strings.TrimSpace(pluginID)
}

// ResolvedProviderRequest represents dynamic per-request overrides produced by an ai.provider plugin.
type ResolvedProviderRequest struct {
	Driver  ai.Driver         `json:"driver,omitempty"`
	BaseURL string            `json:"base_url,omitempty"`
	APIKey  string            `json:"api_key,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	ProxyURL string           `json:"proxy_url,omitempty"`
	ModelID string            `json:"model_id,omitempty"`
}

func validateProviderDriver(drv ai.Driver) error {
	switch drv {
	case ai.DriverOpenAIChat, ai.DriverOpenAIResponses, ai.DriverAnthropic:
		return nil
	default:
		return fmt.Errorf("appplugin: unsupported provider driver %q", drv)
	}
}

func normalizePluginModels(pluginID string, in []ai.ModelMeta) []ai.ModelMeta {
	provID := ProviderIDForPlugin(pluginID)
	out := make([]ai.ModelMeta, 0, len(in))
	for _, m := range in {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		m.ID = id
		m.ProviderID = provID
		m.Source = "plugin:" + pluginID
		if m.DisplayName == "" {
			m.DisplayName = id
		}
		if m.ContextWindow <= 0 {
			m.ContextWindow = 200000
		}
		if m.MaxOutputTokens <= 0 {
			m.MaxOutputTokens = 16384
		}
		if len(m.ReasoningLevels) == 0 {
			m.ReasoningLevels = ai.DefaultReasoningLevels(m)
		}
		out = append(out, m)
	}
	return out
}

// MaterializeProvider resolves a plugin with `provides: ["ai.provider"]` into a store.ProviderRecord
// and normalized []ai.ModelMeta ready for persistence and ConfigSnapshot delivery.
func (h *Host) MaterializeProvider(ctx context.Context, pluginID string) (*store.ProviderRecord, []ai.ModelMeta, error) {
	rec, m, err := h.LoadPluginAndManifest(ctx, pluginID)
	if err != nil {
		return nil, nil, err
	}
	if !m.ProvidesCapability("ai.provider") {
		return nil, nil, fmt.Errorf("appplugin: plugin %q does not provide ai.provider", pluginID)
	}
	if !m.HasPermission("ai:provider") && len(m.Permissions) > 0 {
		// Allow declarative presets with empty permissions, enforce ai:provider when permissions are declared.
		return nil, nil, fmt.Errorf("appplugin: plugin %q lacks permission ai:provider", pluginID)
	}

	var driver ai.Driver
	var baseURL, proxyURL, proxyMode string
	headers := make(map[string]string)
	var staticModels []ai.ModelMeta

	if m.Provider != nil {
		driver = m.Provider.Driver
		baseURL = strings.TrimSpace(m.Provider.BaseURL)
		proxyURL = strings.TrimSpace(m.Provider.ProxyURL)
		proxyMode = strings.TrimSpace(m.Provider.ProxyMode)
		for k, v := range m.Provider.DefaultHeaders {
			if strings.TrimSpace(k) != "" {
				headers[k] = v
			}
		}
		staticModels = m.Provider.Models
	}

	cfg := ApplyConfigDefaults(m, rec.Config)
	if v, ok := cfgString(cfg, "driver"); ok && strings.TrimSpace(v) != "" {
		driver = ai.Driver(strings.TrimSpace(v))
	}
	if v, ok := cfgString(cfg, "base_url"); ok && strings.TrimSpace(v) != "" {
		baseURL = strings.TrimSpace(v)
	}
	if v, ok := cfgString(cfg, "proxy_url"); ok {
		proxyURL = strings.TrimSpace(v)
	}
	if v, ok := cfgString(cfg, "proxy_mode"); ok && strings.TrimSpace(v) != "" {
		proxyMode = strings.TrimSpace(v)
	}
	if rawHdrs, ok := cfg["extra_headers"]; ok && rawHdrs != nil {
		for k, v := range toStringMap(rawHdrs) {
			if strings.TrimSpace(k) != "" {
				headers[k] = v
			}
		}
	}

	var secrets map[string]string
	if m.HasPermission("secrets") || len(m.Permissions) == 0 {
		secrets, _ = h.store.DecryptAppPluginSecrets(ctx, pluginID)
	}
	apiKey := strings.TrimSpace(secrets["api_key"])
	if apiKey == "" {
		apiKey = strings.TrimSpace(secrets["access_token"])
	}

	if rec.Enabled && m.Runtime == RuntimeJS && m.Backend != "" {
		if resolved, rErr := h.ResolveProviderRequest(ctx, pluginID, ""); rErr == nil && resolved != nil {
			if resolved.Driver != "" {
				driver = resolved.Driver
			}
			if strings.TrimSpace(resolved.BaseURL) != "" {
				baseURL = strings.TrimSpace(resolved.BaseURL)
			}
			if strings.TrimSpace(resolved.APIKey) != "" {
				apiKey = strings.TrimSpace(resolved.APIKey)
			}
			if strings.TrimSpace(resolved.ProxyURL) != "" {
				proxyURL = strings.TrimSpace(resolved.ProxyURL)
			}
			for k, v := range resolved.Headers {
				if strings.TrimSpace(k) != "" {
					headers[k] = v
				}
			}
		} else if rErr != nil {
			return nil, nil, rErr
		}
	}

	if driver == "" {
		driver = ai.DriverOpenAIChat
	}
	if err := validateProviderDriver(driver); err != nil {
		return nil, nil, err
	}
	if proxyMode == "" {
		proxyMode = "direct"
	}

	enabled := rec.Enabled
	var allowedRunners []string
	if rec.Scope == "runners" {
		allowedRunners = append([]string(nil), rec.AllowedRunnerIDs...)
		if len(allowedRunners) == 0 {
			enabled = false
		}
	}
	if len(headers) == 0 {
		headers = nil
	}

	provRec := &store.ProviderRecord{
		ID:               ProviderIDForPlugin(pluginID),
		Name:             rec.Name,
		Driver:           driver,
		BaseURL:          baseURL,
		APIKey:           apiKey,
		ProxyMode:        proxyMode,
		AllowedRunnerIDs: allowedRunners,
		ExtraHeaders:     headers,
		ProxyURL:         proxyURL,
		PluginID:         pluginID,
		Enabled:          enabled,
	}
	return provRec, normalizePluginModels(pluginID, staticModels), nil
}

// ResolveProviderRequest invokes an optional JS `resolveRequest` hook for dynamic headers/tokens/routing.
func (h *Host) ResolveProviderRequest(ctx context.Context, pluginID, modelID string) (*ResolvedProviderRequest, error) {
	rec, m, err := h.LoadPluginAndManifest(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	if !rec.Enabled || m.Runtime != RuntimeJS || m.Backend == "" {
		return nil, nil
	}
	if !m.ProvidesCapability("ai.provider") {
		return nil, nil
	}
	found, raw, err := h.execBackendFnOptional(ctx, pluginID, "resolveRequest", map[string]any{
		"model": modelID,
	})
	if err != nil {
		return nil, err
	}
	if !found || raw == nil {
		return nil, nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var out ResolvedProviderRequest
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("appplugin: invalid resolveRequest result: %w", err)
	}
	if out.Driver != "" {
		if err := validateProviderDriver(out.Driver); err != nil {
			return nil, err
		}
	}
	return &out, nil
}

// SyncProviderModels refreshes and persists the model catalog contributed by an ai.provider plugin.
func (h *Host) SyncProviderModels(ctx context.Context, pluginID string) ([]ai.ModelMeta, error) {
	rec, m, err := h.LoadPluginAndManifest(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	if !m.ProvidesCapability("ai.provider") {
		return nil, fmt.Errorf("appplugin: plugin %q does not provide ai.provider", pluginID)
	}

	var models []ai.ModelMeta
	if m.Provider != nil {
		models = append(models, m.Provider.Models...)
	}

	if rec.Enabled && m.Runtime == RuntimeJS && m.Backend != "" {
		found, raw, callErr := h.execBackendFnOptional(ctx, pluginID, "listModels", map[string]any{})
		if callErr != nil {
			return nil, callErr
		}
		if found && raw != nil {
			b, mErr := json.Marshal(raw)
			if mErr != nil {
				return nil, mErr
			}
			var dynamic []ai.ModelMeta
			if uErr := json.Unmarshal(b, &dynamic); uErr != nil {
				return nil, fmt.Errorf("appplugin: invalid listModels result: %w", uErr)
			}
			models = dynamic
		}
	}

	normalized := normalizePluginModels(pluginID, models)
	if len(normalized) > 0 {
		if err := h.store.UpsertModelsBatch(ctx, normalized, true); err != nil {
			return nil, err
		}
	}
	return normalized, nil
}

// OAuthStart initiates an OAuth2 or Device Code flow via the plugin's JS `oauthStart` hook
// or declarative `provider.oauth` manifest block.
func (h *Host) OAuthStart(ctx context.Context, pluginID string) (map[string]any, error) {
	rec, m, err := h.LoadPluginAndManifest(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	if !rec.Enabled {
		return nil, fmt.Errorf("appplugin: plugin %q is disabled", pluginID)
	}
	if !m.ProvidesCapability("ai.provider") {
		return nil, fmt.Errorf("appplugin: plugin %q does not provide ai.provider", pluginID)
	}

	if m.Runtime == RuntimeJS && m.Backend != "" {
		found, raw, callErr := h.execBackendFnOptional(ctx, pluginID, "oauthStart", map[string]any{})
		if callErr != nil {
			return nil, callErr
		}
		if found {
			return toMap(raw), nil
		}
	}

	if m.Provider == nil || m.Provider.OAuth == nil || strings.TrimSpace(m.Provider.OAuth.AuthURL) == "" {
		return nil, fmt.Errorf("appplugin: plugin %q does not configure OAuth", pluginID)
	}

	stateBytes := make([]byte, 16)
	_, _ = rand.Read(stateBytes)
	state := hex.EncodeToString(stateBytes)
	if m.HasPermission("kv") {
		_ = h.kvSet(ctx, m, "oauth_state", state)
	}

	parsed, err := url.Parse(strings.TrimSpace(m.Provider.OAuth.AuthURL))
	if err != nil {
		return nil, fmt.Errorf("appplugin: invalid oauth auth_url: %w", err)
	}
	q := parsed.Query()
	if m.Provider.OAuth.ClientID != "" {
		q.Set("client_id", m.Provider.OAuth.ClientID)
	}
	if len(m.Provider.OAuth.Scopes) > 0 {
		q.Set("scope", strings.Join(m.Provider.OAuth.Scopes, " "))
	}
	q.Set("response_type", "code")
	q.Set("state", state)
	parsed.RawQuery = q.Encode()

	return map[string]any{
		"auth_url": parsed.String(),
		"state":    state,
	}, nil
}

// OAuthCallback completes an OAuth2 callback via JS `oauthCallback` and persists returned tokens if any.
func (h *Host) OAuthCallback(ctx context.Context, pluginID string, params map[string]string) (map[string]any, error) {
	rec, m, err := h.LoadPluginAndManifest(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	if !rec.Enabled {
		return nil, fmt.Errorf("appplugin: plugin %q is disabled", pluginID)
	}
	if !m.ProvidesCapability("ai.provider") {
		return nil, fmt.Errorf("appplugin: plugin %q does not provide ai.provider", pluginID)
	}
	if m.Runtime != RuntimeJS || m.Backend == "" {
		return nil, errors.New("appplugin: oauthCallback requires a JS backend")
	}

	found, raw, callErr := h.execBackendFnOptional(ctx, pluginID, "oauthCallback", params)
	if callErr != nil {
		return nil, callErr
	}
	if !found {
		return nil, fmt.Errorf("appplugin %q does not export function \"oauthCallback\"", pluginID)
	}
	res := toMap(raw)
	secretsUpdate := make(map[string]string)
	if tok, ok := res["refresh_token"].(string); ok && strings.TrimSpace(tok) != "" {
		secretsUpdate["refresh_token"] = strings.TrimSpace(tok)
	}
	if tok, ok := res["access_token"].(string); ok && strings.TrimSpace(tok) != "" {
		secretsUpdate["access_token"] = strings.TrimSpace(tok)
	}
	if len(secretsUpdate) > 0 {
		latest, _ := h.store.GetAppPlugin(ctx, pluginID)
		if latest != nil {
			_ = h.store.UpsertAppPlugin(ctx, *latest, secretsUpdate)
		}
	}
	return res, nil
}
