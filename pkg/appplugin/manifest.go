package appplugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/nex-harness/nex/pkg/ai"
)

const (
	RuntimeDeclarative = "declarative"
	RuntimeJS          = "js"
	RuntimeBuiltin     = "builtin"
	RuntimeSidecar     = "sidecar"
	RuntimeWasm        = "wasm"
)

const (
	TargetServer = "server"
	TargetRunner = "runner"
	TargetUI     = "ui"
)

var validPluginIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
var validServerToolNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)

// CanonicalServerToolName builds the deterministic globally-unique LLM tool name for a Server-hosted plugin tool.
func CanonicalServerToolName(pluginID, toolName string) string {
	norm := func(s string) string {
		s = strings.ToLower(strings.TrimSpace(s))
		s = strings.ReplaceAll(s, "-", "_")
		return s
	}
	return "plugin__" + norm(pluginID) + "__" + norm(toolName)
}

// EventTriggerManifest declares Go-hosted inbound event transports for `provides: ["trigger.event"]`.
type EventTriggerManifest struct {
	Transports      []string `json:"transports,omitempty"`        // "websocket" | "sse" | "http_poll" | "webhook"
	DefaultMode     string   `json:"default_mode,omitempty"`      // preferred transport mode
	MaxDebounceKeys int      `json:"max_debounce_keys,omitempty"` // default 256, max 2048
}

// SupportsTransport reports whether the event trigger manifest declares the given transport.
func (e *EventTriggerManifest) SupportsTransport(t string) bool {
	if e == nil {
		return false
	}
	want := strings.ToLower(strings.TrimSpace(t))
	for _, item := range e.Transports {
		if strings.ToLower(strings.TrimSpace(item)) == want {
			return true
		}
	}
	return false
}

// ServerToolManifest declares a Server-executed tool exposed across all connected Runners.
type ServerToolManifest struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
	ReadOnly    bool            `json:"read_only,omitempty"`
	TimeoutMS   int             `json:"timeout_ms,omitempty"` // default 30000, max 120000
	Keywords    string          `json:"keywords,omitempty"`
}

// CronTriggerManifest declares a lightweight Server-side cron callback (`onCron`) for `provides: ["trigger.cron"]`.
type CronTriggerManifest struct {
	Key         string `json:"key"`
	CronExpr    string `json:"cron_expr"`
	Timezone    string `json:"timezone,omitempty"`
	Description string `json:"description,omitempty"`
	Enabled     *bool  `json:"enabled,omitempty"`
}

// OAuthManifest describes OAuth2 / Device Flow configuration for an ai.provider plugin.
type OAuthManifest struct {
	Flow          string   `json:"flow,omitempty"` // "authorization_code" | "device_code"
	AuthURL       string   `json:"auth_url,omitempty"`
	TokenURL      string   `json:"token_url,omitempty"`
	DeviceAuthURL string   `json:"device_auth_url,omitempty"`
	ClientID      string   `json:"client_id,omitempty"`
	Scopes        []string `json:"scopes,omitempty"`
	RedirectPath  string   `json:"redirect_path,omitempty"`
}

// ProviderManifest declares model provider presets for `provides: ["ai.provider"]`.
type ProviderManifest struct {
	Driver         ai.Driver         `json:"driver,omitempty"`
	BaseURL        string            `json:"base_url,omitempty"`
	DefaultHeaders map[string]string `json:"default_headers,omitempty"`
	ProxyURL       string            `json:"proxy_url,omitempty"`
	ProxyMode      string            `json:"proxy_mode,omitempty"` // "direct" (default) | "server_proxy"
	AuthMode       string            `json:"auth_mode,omitempty"`  // "api_key" | "oauth" | "custom" | "none"
	OAuth          *OAuthManifest    `json:"oauth,omitempty"`
	Models         []ai.ModelMeta    `json:"models,omitempty"`
}

// WorkflowManifest declares a workflow bundled inside a plugin package.
type WorkflowManifest struct {
	Name           string `json:"name"`
	Title          string `json:"title,omitempty"`
	Description    string `json:"description,omitempty"`
	Kind           string `json:"kind,omitempty"` // "prompt" (default) | "code"
	Entry          string `json:"entry,omitempty"`
	Body           string `json:"body,omitempty"`
	ThinkingEffort string `json:"thinking_effort,omitempty"`
	PermissionMode string `json:"permission_mode,omitempty"`
}

// SkillManifest declares a markdown skill bundled inside a plugin package.
type SkillManifest struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Entry       string `json:"entry"`
}

// StreamManifest declares a live media stream & handoff slot for `provides: ["ui.stream"]`.
type StreamManifest struct {
	Kind            string `json:"kind,omitempty"` // "screencast" | "webrtc" | "iframe"
	SupportsHandoff bool   `json:"supports_handoff,omitempty"`
	ToolPrefix      string `json:"tool_prefix,omitempty"`
}

// SidecarManifest declares an external process sidecar configuration (reserved).
type SidecarManifest struct {
	Command   string   `json:"command,omitempty"`
	Args      []string `json:"args,omitempty"`
	Transport string   `json:"transport,omitempty"` // "stdio" | "unix" | "mcp"
}

// ChannelCapabilities describes optional native platform features supported by an im.channel plugin.
type ChannelCapabilities struct {
	EditMessage          bool `json:"edit_message,omitempty"`
	DeleteMessage        bool `json:"delete_message,omitempty"`
	InlineButtons        bool `json:"inline_buttons,omitempty"`
	SelectMenu           bool `json:"select_menu,omitempty"`
	Threads              bool `json:"threads,omitempty"`
	Typing               bool `json:"typing,omitempty"`
	Attachments          bool `json:"attachments,omitempty"`
	MaxTextLen           int  `json:"max_text_len,omitempty"`
	CallbackDataMaxBytes int  `json:"callback_data_max_bytes,omitempty"`
}

// ChannelManifest declares transport modes and capabilities for `provides: ["im.channel"]`.
type ChannelManifest struct {
	Transports    []string            `json:"transports,omitempty"` // "http_poll" | "websocket" | "webhook"
	MultiInstance *bool               `json:"multi_instance,omitempty"`
	Capabilities  ChannelCapabilities `json:"capabilities,omitempty"`
}

// SupportsTransport reports whether the channel manifest declares the given transport.
func (c *ChannelManifest) SupportsTransport(t string) bool {
	if c == nil {
		return false
	}
	want := strings.ToLower(strings.TrimSpace(t))
	for _, item := range c.Transports {
		if strings.ToLower(strings.TrimSpace(item)) == want {
			return true
		}
	}
	return false
}

// UIManifest declares optional iframe micro-app slots for a plugin.
type UIManifest struct {
	Entry       string   `json:"entry"`
	Slots       []string `json:"slots,omitempty"` // "rail" | "workbench_tab"
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
}

// SettingOption defines an option for select / multiselect settings fields.
type SettingOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// SettingField declares a declarative settings form field rendered by Nex Settings UI.
type SettingField struct {
	Key         string          `json:"key"`
	Label       string          `json:"label"`
	Type        string          `json:"type"` // "text" | "password" | "number" | "boolean" | "select" | "multiselect"
	Required    bool            `json:"required,omitempty"`
	Placeholder string          `json:"placeholder,omitempty"`
	Default     any             `json:"default,omitempty"`
	Description string          `json:"description,omitempty"`
	Options     []SettingOption `json:"options,omitempty"`
}

// PluginAction declares a user-invocable or cross-plugin action on the plugin backend.
type PluginAction struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// Manifest defines the metadata, runtime, permissions, settings schema, and UI slots of a .nexapp plugin.
type Manifest struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Version        string            `json:"version"`
	Description    string            `json:"description,omitempty"`
	Icon           string            `json:"icon,omitempty"`
	Runtime        string            `json:"runtime,omitempty"`      // "declarative" | "js" (default) | "builtin" | "sidecar" | "wasm"
	Targets        []string          `json:"targets,omitempty"`      // "server" | "runner" | "ui"
	Backend        string            `json:"backend,omitempty"`      // Server-side JS entry
	RunnerEntry    string            `json:"runner_entry,omitempty"` // Runner-side JS/TS entry
	UI             *UIManifest       `json:"ui,omitempty"`
	Provides       []string          `json:"provides,omitempty"`    // e.g. "ai.provider", "workflow", "notify.channel", "sync.provider"
	Permissions    []string          `json:"permissions,omitempty"` // e.g. "http:*", "fs:scope:notes", "secrets", "kv", "scheduler"
	SettingsSchema []SettingField    `json:"settings_schema,omitempty"`
	Actions        []PluginAction    `json:"actions,omitempty"`
	Provider       *ProviderManifest `json:"provider,omitempty"`
	Workflows      []WorkflowManifest `json:"workflows,omitempty"`
	Skills         []SkillManifest   `json:"skills,omitempty"`
	Stream         *StreamManifest       `json:"stream,omitempty"`
	Sidecar        *SidecarManifest      `json:"sidecar,omitempty"`
	Channel        *ChannelManifest      `json:"channel,omitempty"`
	EventTrigger   *EventTriggerManifest `json:"event_trigger,omitempty"`
	ServerTools    []ServerToolManifest  `json:"server_tools,omitempty"`
	CronTriggers   []CronTriggerManifest `json:"cron_triggers,omitempty"`
}

// ParseManifest parses and validates manifest.json bytes.
func ParseManifest(raw []byte) (*Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("appplugin: invalid manifest json: %w", err)
	}
	m.ID = strings.TrimSpace(m.ID)
	m.Name = strings.TrimSpace(m.Name)
	m.Version = strings.TrimSpace(m.Version)
	m.Runtime = strings.ToLower(strings.TrimSpace(m.Runtime))
	if m.Runtime == "" {
		m.Runtime = RuntimeJS
	}
	if !validPluginIDRe.MatchString(m.ID) {
		return nil, fmt.Errorf("appplugin: invalid plugin id %q", m.ID)
	}
	if m.Name == "" {
		m.Name = m.ID
	}
	if m.Version == "" {
		m.Version = "0.1.0"
	}
	switch m.Runtime {
	case RuntimeJS, RuntimeDeclarative, RuntimeBuiltin, RuntimeSidecar, RuntimeWasm:
	default:
		return nil, fmt.Errorf("appplugin: unsupported runtime %q", m.Runtime)
	}
	if m.Backend != "" {
		clean, err := cleanSafeAssetPath(m.Backend)
		if err != nil {
			return nil, fmt.Errorf("appplugin: invalid backend path: %w", err)
		}
		m.Backend = clean
	}
	if m.RunnerEntry != "" {
		clean, err := cleanSafeAssetPath(m.RunnerEntry)
		if err != nil {
			return nil, fmt.Errorf("appplugin: invalid runner_entry path: %w", err)
		}
		m.RunnerEntry = clean
	}
	if m.UI != nil {
		if strings.TrimSpace(m.UI.Entry) == "" {
			return nil, errors.New("appplugin: ui.entry is required when ui is declared")
		}
		clean, err := cleanSafeAssetPath(m.UI.Entry)
		if err != nil {
			return nil, fmt.Errorf("appplugin: invalid ui.entry path: %w", err)
		}
		m.UI.Entry = clean
	}
	if m.Provider != nil {
		if m.Provider.Driver != "" {
			switch m.Provider.Driver {
			case ai.DriverOpenAIChat, ai.DriverOpenAIResponses, ai.DriverAnthropic:
			default:
				return nil, fmt.Errorf("appplugin: unsupported provider driver %q", m.Provider.Driver)
			}
		}
		pm := strings.ToLower(strings.TrimSpace(m.Provider.ProxyMode))
		if pm == "" {
			pm = "direct"
		}
		if pm != "direct" && pm != "server_proxy" {
			return nil, fmt.Errorf("appplugin: unsupported provider proxy_mode %q", m.Provider.ProxyMode)
		}
		m.Provider.ProxyMode = pm
	}
	for i := range m.Workflows {
		wf := &m.Workflows[i]
		wf.Name = strings.TrimPrefix(strings.TrimSpace(wf.Name), "/")
		if wf.Name == "" {
			return nil, fmt.Errorf("appplugin: workflows[%d].name is required", i)
		}
		wf.Kind = strings.ToLower(strings.TrimSpace(wf.Kind))
		if wf.Kind == "" {
			wf.Kind = "prompt"
		}
		if wf.Kind != "prompt" && wf.Kind != "code" {
			return nil, fmt.Errorf("appplugin: workflows[%d].kind %q must be prompt or code", i, wf.Kind)
		}
		if strings.TrimSpace(wf.Entry) != "" {
			clean, err := cleanSafeAssetPath(wf.Entry)
			if err != nil {
				return nil, fmt.Errorf("appplugin: invalid workflows[%d].entry path: %w", i, err)
			}
			wf.Entry = clean
		}
	}
	for i := range m.Skills {
		sk := &m.Skills[i]
		sk.Name = strings.TrimSpace(sk.Name)
		if sk.Name == "" {
			return nil, fmt.Errorf("appplugin: skills[%d].name is required", i)
		}
		if strings.TrimSpace(sk.Entry) == "" {
			return nil, fmt.Errorf("appplugin: skills[%d].entry is required", i)
		}
		clean, err := cleanSafeAssetPath(sk.Entry)
		if err != nil {
			return nil, fmt.Errorf("appplugin: invalid skills[%d].entry path: %w", i, err)
		}
		sk.Entry = clean
	}

	if m.Channel != nil {
		seenTr := make(map[string]bool, len(m.Channel.Transports))
		normTr := make([]string, 0, len(m.Channel.Transports))
		for _, t := range m.Channel.Transports {
			norm := strings.ToLower(strings.TrimSpace(t))
			if norm == "" {
				continue
			}
			switch norm {
			case "http_poll", "websocket", "webhook":
			default:
				return nil, fmt.Errorf("appplugin: unsupported channel transport %q", t)
			}
			if !seenTr[norm] {
				seenTr[norm] = true
				normTr = append(normTr, norm)
			}
		}
		m.Channel.Transports = normTr
		if m.Channel.Capabilities.MaxTextLen <= 0 {
			m.Channel.Capabilities.MaxTextLen = 3800
		}
		if m.Channel.Capabilities.CallbackDataMaxBytes <= 0 {
			m.Channel.Capabilities.CallbackDataMaxBytes = 64
		}
	}

	if m.EventTrigger != nil {
		seenET := make(map[string]bool, len(m.EventTrigger.Transports))
		normET := make([]string, 0, len(m.EventTrigger.Transports))
		for _, t := range m.EventTrigger.Transports {
			norm := strings.ToLower(strings.TrimSpace(t))
			if norm == "" {
				continue
			}
			switch norm {
			case "websocket", "sse", "http_poll", "webhook":
			default:
				return nil, fmt.Errorf("appplugin: unsupported event_trigger transport %q", t)
			}
			if !seenET[norm] {
				seenET[norm] = true
				normET = append(normET, norm)
			}
		}
		m.EventTrigger.Transports = normET
		m.EventTrigger.DefaultMode = strings.ToLower(strings.TrimSpace(m.EventTrigger.DefaultMode))
		if m.EventTrigger.DefaultMode != "" && len(normET) > 0 && !seenET[m.EventTrigger.DefaultMode] {
			return nil, fmt.Errorf("appplugin: event_trigger default_mode %q is not in transports", m.EventTrigger.DefaultMode)
		}
		if m.EventTrigger.MaxDebounceKeys <= 0 {
			m.EventTrigger.MaxDebounceKeys = 256
		}
		if m.EventTrigger.MaxDebounceKeys > 2048 {
			m.EventTrigger.MaxDebounceKeys = 2048
		}
	}

	if len(m.ServerTools) > 0 {
		seenTools := make(map[string]bool, len(m.ServerTools))
		for i := range m.ServerTools {
			st := &m.ServerTools[i]
			st.Name = strings.ToLower(strings.TrimSpace(st.Name))
			if !validServerToolNameRe.MatchString(st.Name) {
				return nil, fmt.Errorf("appplugin: server_tools[%d].name %q is invalid", i, st.Name)
			}
			canonical := CanonicalServerToolName(m.ID, st.Name)
			if len(canonical) > 64 {
				return nil, fmt.Errorf("appplugin: server_tools[%d] canonical name %q exceeds 64 chars", i, canonical)
			}
			if seenTools[st.Name] {
				return nil, fmt.Errorf("appplugin: duplicate server_tools name %q", st.Name)
			}
			seenTools[st.Name] = true
			if len(bytes.TrimSpace(st.InputSchema)) == 0 {
				st.InputSchema = json.RawMessage(`{"type":"object","properties":{}}`)
			} else if !json.Valid(st.InputSchema) {
				return nil, fmt.Errorf("appplugin: server_tools[%d].input_schema is invalid json", i)
			}
			if st.TimeoutMS <= 0 {
				st.TimeoutMS = 30000
			}
			if st.TimeoutMS > 120000 {
				st.TimeoutMS = 120000
			}
		}
	}

	if len(m.CronTriggers) > 0 {
		seenCron := make(map[string]bool, len(m.CronTriggers))
		for i := range m.CronTriggers {
			ct := &m.CronTriggers[i]
			ct.Key = strings.TrimSpace(ct.Key)
			ct.CronExpr = strings.TrimSpace(ct.CronExpr)
			ct.Timezone = strings.TrimSpace(ct.Timezone)
			if ct.Key == "" || ct.CronExpr == "" {
				return nil, fmt.Errorf("appplugin: cron_triggers[%d] requires key and cron_expr", i)
			}
			if seenCron[ct.Key] {
				return nil, fmt.Errorf("appplugin: duplicate cron_triggers key %q", ct.Key)
			}
			seenCron[ct.Key] = true
		}
	}

	targets, err := normalizeAndInferTargets(&m)
	if err != nil {
		return nil, err
	}
	m.Targets = targets
	return &m, nil
}

func normalizeAndInferTargets(m *Manifest) ([]string, error) {
	if len(m.Targets) > 0 {
		seen := make(map[string]bool, len(m.Targets))
		out := make([]string, 0, len(m.Targets))
		for _, t := range m.Targets {
			norm := strings.ToLower(strings.TrimSpace(t))
			if norm == "" {
				continue
			}
			switch norm {
			case TargetServer, TargetRunner, TargetUI:
			default:
				return nil, fmt.Errorf("appplugin: unsupported target %q", t)
			}
			if !seen[norm] {
				seen[norm] = true
				out = append(out, norm)
			}
		}
		if len(out) > 0 {
			return out, nil
		}
	}

	var inferred []string
	addTarget := func(t string) {
		for _, existing := range inferred {
			if existing == t {
				return
			}
		}
		inferred = append(inferred, t)
	}

	if m.Backend != "" || m.Provider != nil || m.EventTrigger != nil || len(m.ServerTools) > 0 || len(m.CronTriggers) > 0 ||
		m.ProvidesAny("notify.channel", "sync.provider", "ai.provider", "im.channel", "trigger", "trigger.event", "trigger.cron", "telemetry.exporter") {
		addTarget(TargetServer)
	}
	if m.RunnerEntry != "" || len(m.Workflows) > 0 || len(m.Skills) > 0 || len(m.ServerTools) > 0 ||
		m.ProvidesAny("agent.tool", "agent.hook", "agent.skill", "agent.command", "agent.acp", "workflow") {
		addTarget(TargetRunner)
	}
	if m.UI != nil || len(m.SettingsSchema) > 0 || m.Stream != nil ||
		m.ProvidesAny("ui.slot", "ui.renderer", "ui.stream") {
		addTarget(TargetUI)
	}
	if len(inferred) == 0 {
		inferred = []string{TargetServer}
	}
	return inferred, nil
}

func cleanSafeAssetPath(rel string) (string, error) {
	if strings.ContainsRune(rel, 0) {
		return "", errors.New("null byte in path")
	}
	s := strings.ReplaceAll(strings.TrimSpace(rel), `\`, "/")
	s = strings.TrimLeft(s, "/")
	if s == "" {
		return "", errors.New("empty path")
	}
	cleaned := path.Clean(s)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || path.IsAbs(cleaned) {
		return "", fmt.Errorf("unsafe relative path %q", rel)
	}
	return cleaned, nil
}

func (m *Manifest) HasPermission(perm string) bool {
	if m == nil {
		return false
	}
	target := strings.TrimSpace(perm)
	for _, p := range m.Permissions {
		cand := strings.TrimSpace(p)
		if cand == target {
			return true
		}
		if strings.HasSuffix(cand, ":*") {
			prefix := strings.TrimSuffix(cand, "*")
			if strings.HasPrefix(target, prefix) {
				return true
			}
		}
	}
	return false
}

func (m *Manifest) ProvidesCapability(capName string) bool {
	if m == nil {
		return false
	}
	for _, p := range m.Provides {
		if strings.EqualFold(strings.TrimSpace(p), strings.TrimSpace(capName)) {
			return true
		}
	}
	return false
}

// ProvidesAny reports whether the manifest declares at least one of the given capabilities.
func (m *Manifest) ProvidesAny(caps ...string) bool {
	for _, c := range caps {
		if m.ProvidesCapability(c) {
			return true
		}
	}
	return false
}

// HasTarget reports whether the manifest targets the given runtime domain ("server" | "runner" | "ui").
func (m *Manifest) HasTarget(target string) bool {
	if m == nil {
		return false
	}
	for _, t := range m.Targets {
		if strings.EqualFold(strings.TrimSpace(t), strings.TrimSpace(target)) {
			return true
		}
	}
	return false
}

// ApplyConfigDefaults populates missing config keys using defaults declared in SettingsSchema.
func ApplyConfigDefaults(m *Manifest, cfg map[string]any) map[string]any {
	out := make(map[string]any, len(cfg))
	for k, v := range cfg {
		out[k] = v
	}
	if m == nil {
		return out
	}
	for _, f := range m.SettingsSchema {
		if f.Type == "password" {
			continue
		}
		if _, exists := out[f.Key]; !exists && f.Default != nil {
			out[f.Key] = f.Default
		}
	}
	return out
}
