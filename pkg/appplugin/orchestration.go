package appplugin

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	"github.com/coder/websocket"
	"github.com/nex-harness/nex/pkg/store"
	"github.com/robfig/cron/v3"
)

const (
	maxServerToolOutputBytes = 256 * 1024
	maxDebouncePayloadBytes  = 64 * 1024
	minDebounceDelayMS       = 200
	maxDebounceDelayMS       = 300_000
	localCronKVKey           = "_nex_local_crons"
)

// PluginSessionCreateReq describes options for nex.sessions.findOrCreate.
type PluginSessionCreateReq struct {
	ExternalKey       string `json:"external_key"`
	Title             string `json:"title,omitempty"`
	RunnerID          string `json:"runner_id"`
	WorkspacePath     string `json:"workspace_path,omitempty"`
	ProviderID        string `json:"provider_id,omitempty"`
	ModelID           string `json:"model_id,omitempty"`
	ThinkingEffort    string `json:"thinking_effort,omitempty"`
	PermissionMode    string `json:"permission_mode,omitempty"`
	AgentProfile      string `json:"agent_profile,omitempty"`
	SidebarVisibility string `json:"sidebar_visibility,omitempty"`
}

// PluginSessionUpdateReq describes mutable fields for nex.sessions.update.
type PluginSessionUpdateReq struct {
	Title             *string `json:"title,omitempty"`
	RunnerID          *string `json:"runner_id,omitempty"`
	WorkspacePath     *string `json:"workspace_path,omitempty"`
	ProviderID        *string `json:"provider_id,omitempty"`
	ModelID           *string `json:"model_id,omitempty"`
	ThinkingEffort    *string `json:"thinking_effort,omitempty"`
	PermissionMode    *string `json:"permission_mode,omitempty"`
	AgentProfile      *string `json:"agent_profile,omitempty"`
	SidebarVisibility *string `json:"sidebar_visibility,omitempty"`
}

// PluginSendPromptReq describes parameters for nex.sessions.sendPrompt.
type PluginSendPromptReq struct {
	Text           string   `json:"text"`
	MediaIDs       []string `json:"media_ids,omitempty"`
	BusyPolicy     string   `json:"busy_policy,omitempty"` // "queue" (default) | "steer" | "skip"
	RunnerID       string   `json:"runner_id,omitempty"`
	WorkspacePath  string   `json:"workspace_path,omitempty"`
	ProviderID     string   `json:"provider_id,omitempty"`
	ModelID        string   `json:"model_id,omitempty"`
	ThinkingEffort string   `json:"thinking_effort,omitempty"`
	PermissionMode string   `json:"permission_mode,omitempty"`
	AgentProfile   string   `json:"agent_profile,omitempty"`
}

// PluginAppendContextReq describes parameters for nex.sessions.appendContext.
type PluginAppendContextReq struct {
	Sender    string `json:"sender,omitempty"`
	Text      string `json:"text"`
	Timestamp int64  `json:"timestamp,omitempty"`
}

// ServerToolCallContext is trusted execution metadata injected by nex-server for onToolCall.
type ServerToolCallContext struct {
	SessionID      string `json:"session_id"`
	SourcePluginID string `json:"source_plugin_id,omitempty"`
	ExternalKey    string `json:"external_key,omitempty"`
	RunnerID       string `json:"runner_id"`
	WorkspacePath  string `json:"workspace_path,omitempty"`
}

// PluginWebhookRequest carries an inbound HTTP webhook request to a trigger.event plugin.
type PluginWebhookRequest struct {
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Query   map[string]string `json:"query,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body"`
}

// PluginWebhookResponse is returned by a trigger.event plugin's onWebhook handler.
type PluginWebhookResponse struct {
	Status  int               `json:"status,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
}

// LocalCronSpec stores a dynamic Server-side lightweight cron trigger in plugin KV.
type LocalCronSpec struct {
	Key         string `json:"key"`
	CronExpr    string `json:"cron_expr"`
	Timezone    string `json:"timezone,omitempty"`
	Description string `json:"description,omitempty"`
	Payload     any    `json:"payload,omitempty"`
	Enabled     bool   `json:"enabled"`
}

// HostBridge decouples pkg/appplugin from pkg/server so plugins can orchestrate sessions,
// native Cron jobs, and read-only host metadata without circular package imports.
type HostBridge interface {
	FindOrCreatePluginSession(ctx context.Context, pluginID string, req PluginSessionCreateReq) (map[string]any, error)
	GetPluginSession(ctx context.Context, pluginID, sessionID string) (map[string]any, error)
	ListPluginSessions(ctx context.Context, pluginID, extKeyPrefix, status string, limit int) ([]map[string]any, error)
	UpdatePluginSession(ctx context.Context, pluginID, sessionID string, patch PluginSessionUpdateReq) (map[string]any, error)
	SendPluginPrompt(ctx context.Context, pluginID, sessionID string, req PluginSendPromptReq) (map[string]any, error)
	AppendPluginContext(ctx context.Context, pluginID, sessionID string, req PluginAppendContextReq) (map[string]any, error)
	AbortPluginSession(ctx context.Context, pluginID, sessionID string, clearQueue bool) (bool, error)

	ListPluginCronJobs(ctx context.Context, pluginID string) ([]store.CronJobRecord, error)
	UpsertPluginCronJob(ctx context.Context, pluginID string, job store.CronJobRecord) (store.CronJobRecord, error)
	DeletePluginCronJob(ctx context.Context, pluginID, jobID string) error
	RunPluginCronJobNow(ctx context.Context, pluginID, jobID string) error

	ListHostRunners(ctx context.Context) ([]map[string]any, error)
	ListHostModels(ctx context.Context) (map[string]any, error)
	ListHostProfiles(ctx context.Context) ([]map[string]any, error)
	BrowseHostDirs(ctx context.Context, runnerID, path string, includeHidden bool) (map[string]any, error)
}

// SetBridge attaches the Server orchestration bridge to the plugin host.
func (h *Host) SetBridge(b HostBridge) {
	if h == nil {
		return
	}
	h.bridgeMu.Lock()
	h.bridge = b
	h.bridgeMu.Unlock()
}

func (h *Host) getBridge() HostBridge {
	if h == nil {
		return nil
	}
	h.bridgeMu.RLock()
	defer h.bridgeMu.RUnlock()
	return h.bridge
}

// Close stops all Host-managed plugin event transports, debounce timers, and local cron schedules.
func (h *Host) Close() {
	if h == nil {
		return
	}
	h.StopAllEventTriggers()
	h.StopCronTriggers()
	h.ClearAllTimers()
}

// --- Server-Executed Plugin Tools ---

// InvokeServerTool executes a declared server_tools handler (`onToolCall`) on nex-server.
func (h *Host) InvokeServerTool(
	ctx context.Context,
	pluginID, toolName string,
	rawArgs json.RawMessage,
	callCtx ServerToolCallContext,
) (string, bool, error) {
	rec, m, err := h.LoadPluginAndManifest(ctx, pluginID)
	if err != nil {
		return "", true, err
	}
	if !rec.Enabled {
		return "", true, fmt.Errorf("appplugin: plugin %q is disabled", pluginID)
	}
	var spec *ServerToolManifest
	want := strings.ToLower(strings.TrimSpace(toolName))
	for i := range m.ServerTools {
		if m.ServerTools[i].Name == want {
			spec = &m.ServerTools[i]
			break
		}
	}
	if spec == nil {
		return "", true, fmt.Errorf("appplugin: plugin %q does not declare server tool %q", pluginID, toolName)
	}

	timeout := time.Duration(spec.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if timeout > 120*time.Second {
		timeout = 120 * time.Second
	}

	var argObj any = map[string]any{}
	if len(bytes.TrimSpace(rawArgs)) > 0 {
		if uErr := json.Unmarshal(rawArgs, &argObj); uErr != nil {
			return "invalid tool arguments JSON: " + uErr.Error(), true, nil
		}
	}

	res, callErr := h.execBackendFnWithTimeout(ctx, pluginID, timeout, "onToolCall", spec.Name, argObj, callCtx)
	if callErr != nil {
		return callErr.Error(), true, nil
	}

	var output string
	isErr := false
	switch v := res.(type) {
	case string:
		output = v
	case map[string]any:
		if outVal, hasOut := v["output"]; hasOut {
			if s, ok := outVal.(string); ok {
				output = s
			} else if b, mErr := json.Marshal(outVal); mErr == nil {
				output = string(b)
			}
			if eVal, hasErr := v["is_error"]; hasErr {
				if eb, ok := eVal.(bool); ok {
					isErr = eb
				}
			}
		} else if b, mErr := json.Marshal(v); mErr == nil {
			output = string(b)
		}
	default:
		if b, mErr := json.Marshal(v); mErr == nil {
			output = string(b)
		}
	}

	if len(output) > maxServerToolOutputBytes {
		output = output[:maxServerToolOutputBytes] + "\n... [output truncated at 256 KB; narrow your query or use pagination]"
	}
	return output, isErr, nil
}

// DispatchSessionEventAsync notifies an enabled plugin's optional onSessionEvent hook asynchronously.
func (h *Host) DispatchSessionEventAsync(pluginID string, ev map[string]any) {
	pid := strings.TrimSpace(pluginID)
	if h == nil || pid == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		rec, m, err := h.LoadPluginAndManifest(ctx, pid)
		if err != nil || rec == nil || !rec.Enabled || m == nil || m.Backend == "" || !m.HasPermission("sessions:drive") {
			return
		}
		_, _, _ = h.execBackendFnOptional(ctx, pid, "onSessionEvent", ev)
	}()
}

// HandleWebhook routes an inbound HTTP webhook request to an enabled trigger.event plugin's onWebhook handler.
func (h *Host) HandleWebhook(ctx context.Context, pluginID string, req PluginWebhookRequest) (*PluginWebhookResponse, error) {
	rec, m, err := h.LoadPluginAndManifest(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	if !rec.Enabled {
		return nil, fmt.Errorf("appplugin: plugin %q is disabled", pluginID)
	}
	if !m.ProvidesCapability("trigger.event") || (m.EventTrigger != nil && len(m.EventTrigger.Transports) > 0 && !m.EventTrigger.SupportsTransport("webhook")) {
		return nil, fmt.Errorf("appplugin: plugin %q does not support webhook trigger", pluginID)
	}
	raw, err := h.execBackendFn(ctx, pluginID, "onWebhook", req)
	if err != nil {
		return nil, err
	}
	resp := &PluginWebhookResponse{Status: http.StatusOK}
	if b, mErr := json.Marshal(raw); mErr == nil {
		_ = json.Unmarshal(b, resp)
	}
	if resp.Status <= 0 {
		resp.Status = http.StatusOK
	}
	return resp, nil
}

// --- Go-Hosted Debounce Timers (nex.timers) ---

type debounceTimerEntry struct {
	timer *time.Timer
	seq   uint64
}

// DebounceTimer schedules or resets a Go-hosted debounce timer for (pluginID, key).
// When delayMS elapses without another call for the same key, onTimer(key, payload) is invoked.
func (h *Host) DebounceTimer(m *Manifest, key string, delayMS int, payload any) error {
	if m == nil {
		return errors.New("appplugin: manifest required")
	}
	k := strings.TrimSpace(key)
	if k == "" {
		return errors.New("appplugin: timer key is required")
	}
	if delayMS < minDebounceDelayMS {
		delayMS = minDebounceDelayMS
	}
	if delayMS > maxDebounceDelayMS {
		delayMS = maxDebounceDelayMS
	}
	var payloadCopy any
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("appplugin: timer payload must be JSON-serializable: %w", err)
		}
		if len(b) > maxDebouncePayloadBytes {
			return fmt.Errorf("appplugin: timer payload exceeds %d byte limit", maxDebouncePayloadBytes)
		}
		_ = json.Unmarshal(b, &payloadCopy)
	}

	maxKeys := 256
	if m.EventTrigger != nil && m.EventTrigger.MaxDebounceKeys > 0 {
		maxKeys = m.EventTrigger.MaxDebounceKeys
	}

	h.timerMu.Lock()
	if h.timers == nil {
		h.timers = make(map[string]map[string]*debounceTimerEntry)
	}
	pm := h.timers[m.ID]
	if pm == nil {
		pm = make(map[string]*debounceTimerEntry)
		h.timers[m.ID] = pm
	}
	existing, exists := pm[k]
	if !exists && len(pm) >= maxKeys {
		h.timerMu.Unlock()
		return fmt.Errorf("appplugin: plugin %q reached max debounce timer limit (%d)", m.ID, maxKeys)
	}
	if existing != nil && existing.timer != nil {
		existing.timer.Stop()
	}
	h.timerSeq++
	seq := h.timerSeq
	pluginID := m.ID
	entry := &debounceTimerEntry{seq: seq}
	entry.timer = time.AfterFunc(time.Duration(delayMS)*time.Millisecond, func() {
		h.timerMu.Lock()
		cur := h.timers[pluginID][k]
		if cur == nil || cur.seq != seq {
			h.timerMu.Unlock()
			return
		}
		delete(h.timers[pluginID], k)
		h.timerMu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := h.execBackendFn(ctx, pluginID, "onTimer", k, payloadCopy); err != nil {
			_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "error", "onTimer: "+err.Error(), time.Now().UnixMilli())
		}
	})
	pm[k] = entry
	h.timerMu.Unlock()
	return nil
}

// CancelTimer cancels a pending debounce timer for (pluginID, key).
func (h *Host) CancelTimer(pluginID, key string) bool {
	h.timerMu.Lock()
	defer h.timerMu.Unlock()
	pm := h.timers[pluginID]
	if pm == nil {
		return false
	}
	entry, ok := pm[strings.TrimSpace(key)]
	if !ok {
		return false
	}
	if entry.timer != nil {
		entry.timer.Stop()
	}
	delete(pm, strings.TrimSpace(key))
	return true
}

// ClearPluginTimers stops and removes all pending debounce timers owned by pluginID.
func (h *Host) ClearPluginTimers(pluginID string) {
	h.timerMu.Lock()
	defer h.timerMu.Unlock()
	pm := h.timers[pluginID]
	for _, entry := range pm {
		if entry != nil && entry.timer != nil {
			entry.timer.Stop()
		}
	}
	delete(h.timers, pluginID)
}

// ClearAllTimers stops and removes all pending debounce timers across all plugins.
func (h *Host) ClearAllTimers() {
	h.timerMu.Lock()
	defer h.timerMu.Unlock()
	for _, pm := range h.timers {
		for _, entry := range pm {
			if entry != nil && entry.timer != nil {
				entry.timer.Stop()
			}
		}
	}
	h.timers = make(map[string]map[string]*debounceTimerEntry)
}

// --- Go-Hosted Generic Event Trigger Hub (websocket / sse / http_poll) ---

type runningEventTrigger struct {
	fingerprint string
	cancel      context.CancelFunc
	done        chan struct{}
}

// SyncEventTriggers reconciles Go-hosted background event loops (websocket / sse / http_poll)
// for all enabled `trigger.event` plugins using connection-fingerprint hot reload.
func (h *Host) SyncEventTriggers(ctx context.Context) {
	if h == nil || h.store == nil {
		return
	}
	h.triggerSyncMu.Lock()
	defer h.triggerSyncMu.Unlock()

	list, err := h.store.ListAppPlugins(ctx)
	if err != nil {
		return
	}

	desired := make(map[string]struct {
		rec         store.AppPluginRecord
		manifest    *Manifest
		mode        string
		fingerprint string
	})

	for _, rec := range list {
		if !rec.Enabled {
			continue
		}
		_, m, mErr := h.LoadPluginAndManifest(ctx, rec.ID)
		if mErr != nil || m == nil || m.Backend == "" || !m.ProvidesCapability("trigger.event") || m.EventTrigger == nil {
			continue
		}
		mode := resolveEventTriggerMode(m, rec.Config)
		if mode == "" || mode == "webhook" {
			continue
		}
		fp := computeEventTriggerFingerprint(rec, m, mode)
		desired[rec.ID] = struct {
			rec         store.AppPluginRecord
			manifest    *Manifest
			mode        string
			fingerprint string
		}{rec: rec, manifest: m, mode: mode, fingerprint: fp}
	}

	h.triggerMu.Lock()
	if h.eventTriggers == nil {
		h.eventTriggers = make(map[string]*runningEventTrigger)
	}
	var toStop []*runningEventTrigger
	for pid, cur := range h.eventTriggers {
		want, ok := desired[pid]
		if !ok || cur.fingerprint != want.fingerprint {
			cur.cancel()
			toStop = append(toStop, cur)
			delete(h.eventTriggers, pid)
			h.ClearPluginTimers(pid)
		}
	}
	h.triggerMu.Unlock()

	for _, cur := range toStop {
		select {
		case <-cur.done:
		case <-time.After(5 * time.Second):
		}
	}

	for pid, want := range desired {
		h.triggerMu.Lock()
		if _, running := h.eventTriggers[pid]; running {
			h.triggerMu.Unlock()
			continue
		}
		runCtx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		h.eventTriggers[pid] = &runningEventTrigger{
			fingerprint: want.fingerprint,
			cancel:      cancel,
			done:        done,
		}
		h.triggerMu.Unlock()

		go func(pluginID string, m *Manifest, mode string) {
			defer close(done)
			switch mode {
			case "websocket":
				h.runPluginWSLoop(runCtx, pluginID, m)
			case "sse":
				h.runPluginSSELoop(runCtx, pluginID, m)
			case "http_poll":
				h.runPluginPollLoop(runCtx, pluginID, m)
			}
		}(pid, want.manifest, want.mode)
	}
}

// StopAllEventTriggers cancels and waits for all background event trigger loops.
func (h *Host) StopAllEventTriggers() {
	if h == nil {
		return
	}
	h.triggerMu.Lock()
	var running []*runningEventTrigger
	for pid, cur := range h.eventTriggers {
		cur.cancel()
		running = append(running, cur)
		delete(h.eventTriggers, pid)
	}
	h.triggerMu.Unlock()
	for _, cur := range running {
		select {
		case <-cur.done:
		case <-time.After(3 * time.Second):
		}
	}
}

func resolveEventTriggerMode(m *Manifest, cfg map[string]any) string {
	if m == nil || m.EventTrigger == nil {
		return ""
	}
	applied := ApplyConfigDefaults(m, cfg)
	for _, k := range []string{"transport_mode", "transport"} {
		if raw, ok := applied[k]; ok {
			cand := strings.ToLower(strings.TrimSpace(fmt.Sprint(raw)))
			if cand != "" && cand != "<nil>" && m.EventTrigger.SupportsTransport(cand) {
				return cand
			}
		}
	}
	if m.EventTrigger.DefaultMode != "" {
		return m.EventTrigger.DefaultMode
	}
	for _, t := range m.EventTrigger.Transports {
		if t != "webhook" {
			return t
		}
	}
	return ""
}

func computeEventTriggerFingerprint(rec store.AppPluginRecord, m *Manifest, mode string) string {
	hasher := sha256.New()
	_, _ = hasher.Write([]byte(rec.ID + "|" + mode + "|" + rec.Version + "|" + strconv.FormatInt(rec.UpdatedAt, 10) + "|"))
	if cfgBytes, err := json.Marshal(rec.Config); err == nil {
		_, _ = hasher.Write(cfgBytes)
	}
	if rec.InstallDir != "" && m.Backend != "" {
		if st, err := os.Stat(filepath.Join(rec.InstallDir, filepath.FromSlash(m.Backend))); err == nil {
			_, _ = hasher.Write([]byte("|" + strconv.FormatInt(st.ModTime().UnixNano(), 10) + ":" + strconv.FormatInt(st.Size(), 10)))
		}
	}
	return hex.EncodeToString(hasher.Sum(nil))
}

func sleepOrDone(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

type triggerWSConfig struct {
	URL                 string            `json:"url"`
	Headers             map[string]string `json:"headers,omitempty"`
	HeartbeatIntervalMS int               `json:"heartbeat_interval_ms,omitempty"`
}

type triggerWSHookResult struct {
	SendFrames          []any          `json:"send_frames,omitempty"`
	StatePatch          map[string]any `json:"state_patch,omitempty"`
	HeartbeatIntervalMS int            `json:"heartbeat_interval_ms,omitempty"`
	Reconnect           bool           `json:"reconnect,omitempty"`
	Error               string         `json:"error,omitempty"`
}

func (h *Host) runPluginWSLoop(ctx context.Context, pluginID string, m *Manifest) {
	state := map[string]any{}
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		rawCfg, err := h.execBackendFn(ctx, pluginID, "getWSConfig", state)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "error", "getWSConfig: "+err.Error(), time.Now().UnixMilli())
			if !sleepOrDone(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		var cfg triggerWSConfig
		if b, mErr := json.Marshal(rawCfg); mErr == nil {
			_ = json.Unmarshal(b, &cfg)
		}
		if strings.TrimSpace(cfg.URL) == "" {
			_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "error", "getWSConfig returned empty url", time.Now().UnixMilli())
			if !sleepOrDone(ctx, 5*time.Second) {
				return
			}
			continue
		}
		if pErr := CheckWSPermission(m, cfg.URL); pErr != nil {
			_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "error", pErr.Error(), time.Now().UnixMilli())
			if !sleepOrDone(ctx, 10*time.Second) {
				return
			}
			continue
		}

		dialCtx, dialCancel := context.WithTimeout(ctx, 20*time.Second)
		hdr := http.Header{}
		for k, v := range cfg.Headers {
			hdr.Set(k, v)
		}
		conn, _, dialErr := websocket.Dial(dialCtx, cfg.URL, &websocket.DialOptions{
			HTTPHeader: hdr,
			HTTPClient: h.HTTPClient(),
		})
		dialCancel()
		if dialErr != nil {
			if ctx.Err() != nil {
				return
			}
			_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "error", "ws dial: "+dialErr.Error(), time.Now().UnixMilli())
			if !sleepOrDone(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		conn.SetReadLimit(4 << 20)
		backoff = 2 * time.Second
		_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "connected", "", time.Now().UnixMilli())

		connErr := h.servePluginWSConn(ctx, conn, pluginID, state, cfg.HeartbeatIntervalMS)
		_ = conn.Close(websocket.StatusNormalClosure, "reconnect")
		if ctx.Err() != nil {
			return
		}
		if connErr != nil {
			_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "error", connErr.Error(), time.Now().UnixMilli())
		}
		if !sleepOrDone(ctx, backoff) {
			return
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (h *Host) servePluginWSConn(ctx context.Context, conn *websocket.Conn, pluginID string, state map[string]any, initialHBMS int) error {
	var writeMu sync.Mutex
	sendFrames := func(frames []any) error {
		for _, f := range frames {
			var data []byte
			switch v := f.(type) {
			case string:
				data = []byte(v)
			default:
				b, err := json.Marshal(v)
				if err != nil {
					continue
				}
				data = b
			}
			writeMu.Lock()
			wCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := conn.Write(wCtx, websocket.MessageText, data)
			cancel()
			writeMu.Unlock()
			if err != nil {
				return err
			}
		}
		return nil
	}

	hbMS := initialHBMS
	applyRes := func(raw any) (bool, error) {
		var res triggerWSHookResult
		if b, mErr := json.Marshal(raw); mErr == nil {
			_ = json.Unmarshal(b, &res)
		}
		for k, v := range res.StatePatch {
			state[k] = v
		}
		if res.HeartbeatIntervalMS > 0 {
			hbMS = res.HeartbeatIntervalMS
		}
		if len(res.SendFrames) > 0 {
			if err := sendFrames(res.SendFrames); err != nil {
				return false, err
			}
		}
		if res.Error != "" {
			return res.Reconnect, errors.New(res.Error)
		}
		return res.Reconnect, nil
	}

	if found, rawOpen, openErr := h.execBackendFnOptional(ctx, pluginID, "onWSOpen", state); openErr != nil {
		return openErr
	} else if found {
		if reconn, err := applyRes(rawOpen); err != nil || reconn {
			return err
		}
	}

	connCtx, connCancel := context.WithCancel(ctx)
	defer connCancel()

	if hbMS > 0 {
		go func(interval time.Duration) {
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-connCtx.Done():
					return
				case <-ticker.C:
					found, rawHB, err := h.execBackendFnOptional(connCtx, pluginID, "onWSHeartbeat", state)
					if err != nil || !found {
						continue
					}
					if reconn, aErr := applyRes(rawHB); aErr != nil || reconn {
						connCancel()
						return
					}
				}
			}
		}(time.Duration(hbMS) * time.Millisecond)
	}

	for connCtx.Err() == nil {
		_, data, err := conn.Read(connCtx)
		if err != nil {
			return err
		}
		rawMsg, mErr := h.execBackendFn(connCtx, pluginID, "onWSMessage", string(data), state)
		if mErr != nil {
			_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "error", "onWSMessage: "+mErr.Error(), time.Now().UnixMilli())
			continue
		}
		reconn, aErr := applyRes(rawMsg)
		if aErr != nil {
			return aErr
		}
		if reconn {
			return nil
		}
	}
	return connCtx.Err()
}

type triggerSSEConfig struct {
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
}

type triggerSSEHookResult struct {
	StatePatch map[string]any `json:"state_patch,omitempty"`
	Reconnect  bool           `json:"reconnect,omitempty"`
	Error      string         `json:"error,omitempty"`
}

func (h *Host) runPluginSSELoop(ctx context.Context, pluginID string, m *Manifest) {
	state := map[string]any{}
	backoff := 2 * time.Second
	streamClient := &http.Client{Transport: h.HTTPClient().Transport}

	for ctx.Err() == nil {
		rawCfg, err := h.execBackendFn(ctx, pluginID, "getSSEConfig", state)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "error", "getSSEConfig: "+err.Error(), time.Now().UnixMilli())
			if !sleepOrDone(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		var cfg triggerSSEConfig
		if b, mErr := json.Marshal(rawCfg); mErr == nil {
			_ = json.Unmarshal(b, &cfg)
		}
		if strings.TrimSpace(cfg.URL) == "" {
			_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "error", "getSSEConfig returned empty url", time.Now().UnixMilli())
			if !sleepOrDone(ctx, 5*time.Second) {
				return
			}
			continue
		}
		if pErr := CheckHTTPPermission(m, cfg.URL); pErr != nil {
			_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "error", pErr.Error(), time.Now().UnixMilli())
			if !sleepOrDone(ctx, 10*time.Second) {
				return
			}
			continue
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.URL, nil)
		if err != nil {
			if !sleepOrDone(ctx, backoff) {
				return
			}
			continue
		}
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Cache-Control", "no-cache")
		for k, v := range cfg.Headers {
			req.Header.Set(k, v)
		}
		if lastID, ok := state["last_event_id"].(string); ok && lastID != "" && req.Header.Get("Last-Event-ID") == "" {
			req.Header.Set("Last-Event-ID", lastID)
		}

		resp, doErr := streamClient.Do(req)
		if doErr != nil {
			if ctx.Err() != nil {
				return
			}
			_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "error", "sse connect: "+doErr.Error(), time.Now().UnixMilli())
			if !sleepOrDone(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		if resp.StatusCode >= 400 {
			_ = resp.Body.Close()
			_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "error", fmt.Sprintf("sse HTTP %d", resp.StatusCode), time.Now().UnixMilli())
			if !sleepOrDone(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}

		backoff = 2 * time.Second
		_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "connected", "", time.Now().UnixMilli())
		_, _, _ = h.execBackendFnOptional(ctx, pluginID, "onSSEOpen", state)

		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		var evID, evType string
		var dataLines []string
		flushEvent := func() bool {
			if len(dataLines) == 0 && evType == "" {
				return false
			}
			evObj := map[string]any{
				"id":    evID,
				"event": evType,
				"data":  strings.Join(dataLines, "\n"),
			}
			if evID != "" {
				state["last_event_id"] = evID
			}
			evType = ""
			dataLines = dataLines[:0]
			rawRes, cErr := h.execBackendFn(ctx, pluginID, "onSSEEvent", evObj, state)
			if cErr != nil {
				_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "error", "onSSEEvent: "+cErr.Error(), time.Now().UnixMilli())
				return false
			}
			var res triggerSSEHookResult
			if b, mErr := json.Marshal(rawRes); mErr == nil {
				_ = json.Unmarshal(b, &res)
			}
			for k, v := range res.StatePatch {
				state[k] = v
			}
			return res.Reconnect
		}

		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				if flushEvent() {
					break
				}
				continue
			}
			if strings.HasPrefix(line, ":") {
				continue
			}
			field, val, _ := strings.Cut(line, ":")
			val = strings.TrimPrefix(val, " ")
			switch field {
			case "id":
				evID = val
			case "event":
				evType = val
			case "data":
				dataLines = append(dataLines, val)
			}
		}
		_ = resp.Body.Close()
		if ctx.Err() != nil {
			return
		}
		if !sleepOrDone(ctx, backoff) {
			return
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

type triggerPollSpec struct {
	URL       string            `json:"url"`
	Method    string            `json:"method,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	Body      string            `json:"body,omitempty"`
	TimeoutMS int               `json:"timeout_ms,omitempty"`
	DelayMS   int               `json:"delay_ms,omitempty"`
}

type triggerPollResult struct {
	NextCursor   any    `json:"next_cursor,omitempty"`
	RetryAfterMS int    `json:"retry_after_ms,omitempty"`
	Error        string `json:"error,omitempty"`
}

func (h *Host) runPluginPollLoop(ctx context.Context, pluginID string, m *Manifest) {
	var cursor any
	backoff := 2 * time.Second
	_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "polling", "", time.Now().UnixMilli())

	for ctx.Err() == nil {
		rawSpec, err := h.execBackendFn(ctx, pluginID, "buildPollRequest", cursor)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "error", "buildPollRequest: "+err.Error(), time.Now().UnixMilli())
			if !sleepOrDone(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		var spec triggerPollSpec
		if b, mErr := json.Marshal(rawSpec); mErr == nil {
			_ = json.Unmarshal(b, &spec)
		}
		if spec.DelayMS > 0 {
			if !sleepOrDone(ctx, time.Duration(spec.DelayMS)*time.Millisecond) {
				return
			}
		}
		if strings.TrimSpace(spec.URL) == "" {
			if !sleepOrDone(ctx, 5*time.Second) {
				return
			}
			continue
		}
		if pErr := CheckHTTPPermission(m, spec.URL); pErr != nil {
			_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "error", pErr.Error(), time.Now().UnixMilli())
			if !sleepOrDone(ctx, 10*time.Second) {
				return
			}
			continue
		}

		timeout := time.Duration(spec.TimeoutMS) * time.Millisecond
		if timeout <= 0 {
			timeout = 30 * time.Second
		}
		if timeout > 90*time.Second {
			timeout = 90 * time.Second
		}
		reqCtx, cancel := context.WithTimeout(ctx, timeout)
		method := strings.ToUpper(strings.TrimSpace(spec.Method))
		if method == "" {
			method = http.MethodGet
		}
		var bodyReader io.Reader
		if spec.Body != "" {
			bodyReader = strings.NewReader(spec.Body)
		}
		httpReq, rErr := http.NewRequestWithContext(reqCtx, method, spec.URL, bodyReader)
		if rErr != nil {
			cancel()
			if !sleepOrDone(ctx, backoff) {
				return
			}
			continue
		}
		for k, v := range spec.Headers {
			httpReq.Header.Set(k, v)
		}
		resp, doErr := h.HTTPClient().Do(httpReq)
		if doErr != nil {
			cancel()
			if ctx.Err() != nil {
				return
			}
			_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "error", "poll http: "+doErr.Error(), time.Now().UnixMilli())
			if !sleepOrDone(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		cancel()

		hdrs := make(map[string]string, len(resp.Header))
		for k, vals := range resp.Header {
			if len(vals) > 0 {
				hdrs[strings.ToLower(k)] = vals[0]
			}
		}
		respObj := map[string]any{
			"status":  resp.StatusCode,
			"ok":      resp.StatusCode >= 200 && resp.StatusCode < 300,
			"headers": hdrs,
			"body":    string(bodyBytes),
		}
		rawParsed, pErr := h.execBackendFn(ctx, pluginID, "parsePollResponse", respObj, cursor)
		if pErr != nil {
			_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "error", "parsePollResponse: "+pErr.Error(), time.Now().UnixMilli())
			if !sleepOrDone(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		backoff = 2 * time.Second
		var parsed triggerPollResult
		if b, mErr := json.Marshal(rawParsed); mErr == nil {
			_ = json.Unmarshal(b, &parsed)
		}
		if parsedMap := toMap(rawParsed); parsedMap != nil {
			if nc, hasNC := parsedMap["next_cursor"]; hasNC && nc != nil {
				cursor = nc
			}
		}
		if parsed.Error != "" {
			_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "error", parsed.Error, time.Now().UnixMilli())
		} else {
			_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "polling", "", time.Now().UnixMilli())
		}
		if parsed.RetryAfterMS > 0 {
			if !sleepOrDone(ctx, time.Duration(parsed.RetryAfterMS)*time.Millisecond) {
				return
			}
		}
	}
}

// --- Server-Side Lightweight Cron Triggers (onCron) ---

func (h *Host) loadLocalCrons(ctx context.Context, m *Manifest) ([]LocalCronSpec, error) {
	if !m.HasPermission("cron:manage") {
		return nil, fmt.Errorf("appplugin: plugin %q lacks permission cron:manage", m.ID)
	}
	raw, ok, err := h.store.GetAppPluginKV(ctx, m.ID, localCronKVKey)
	if err != nil || !ok || len(raw) == 0 {
		return []LocalCronSpec{}, err
	}
	var out []LocalCronSpec
	if err := json.Unmarshal(raw, &out); err != nil {
		return []LocalCronSpec{}, nil
	}
	return out, nil
}

func (h *Host) saveLocalCrons(ctx context.Context, m *Manifest, items []LocalCronSpec) error {
	b, err := json.Marshal(items)
	if err != nil {
		return err
	}
	if err := h.store.SetAppPluginKV(ctx, m.ID, localCronKVKey, b); err != nil {
		return err
	}
	go h.SyncCronTriggers(context.Background())
	return nil
}

// UpsertLocalCron registers or updates a dynamic Server-side lightweight cron trigger (`onCron`).
func (h *Host) UpsertLocalCron(ctx context.Context, m *Manifest, spec LocalCronSpec) (LocalCronSpec, error) {
	spec.Key = strings.TrimSpace(spec.Key)
	spec.CronExpr = strings.TrimSpace(spec.CronExpr)
	spec.Timezone = strings.TrimSpace(spec.Timezone)
	if spec.Key == "" || spec.CronExpr == "" {
		return spec, errors.New("appplugin: local cron requires key and cron_expr")
	}
	parser := cron.NewParser(cron.SecondOptional | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
	if _, err := parser.Parse(spec.CronExpr); err != nil {
		return spec, fmt.Errorf("appplugin: invalid cron_expr %q: %w", spec.CronExpr, err)
	}
	items, err := h.loadLocalCrons(ctx, m)
	if err != nil {
		return spec, err
	}
	replaced := false
	for i := range items {
		if items[i].Key == spec.Key {
			items[i] = spec
			replaced = true
			break
		}
	}
	if !replaced {
		items = append(items, spec)
	}
	if err := h.saveLocalCrons(ctx, m, items); err != nil {
		return spec, err
	}
	return spec, nil
}

// DeleteLocalCron removes a dynamic Server-side lightweight cron trigger.
func (h *Host) DeleteLocalCron(ctx context.Context, m *Manifest, key string) error {
	items, err := h.loadLocalCrons(ctx, m)
	if err != nil {
		return err
	}
	target := strings.TrimSpace(key)
	next := make([]LocalCronSpec, 0, len(items))
	for _, it := range items {
		if it.Key != target {
			next = append(next, it)
		}
	}
	return h.saveLocalCrons(ctx, m, next)
}

// SyncCronTriggers rebuilds the Server-side lightweight cron scheduler for all enabled plugins.
func (h *Host) SyncCronTriggers(ctx context.Context) {
	if h == nil || h.store == nil {
		return
	}
	list, err := h.store.ListAppPlugins(ctx)
	if err != nil {
		return
	}

	parser := cron.NewParser(cron.SecondOptional | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
	nextCron := cron.New(cron.WithParser(parser))
	count := 0

	for _, rec := range list {
		if !rec.Enabled {
			continue
		}
		_, m, mErr := h.LoadPluginAndManifest(ctx, rec.ID)
		if mErr != nil || m == nil || m.Backend == "" || !m.HasPermission("cron:manage") {
			continue
		}

		// Merge static manifest CronTriggers + dynamic local crons (dynamic overrides by key).
		merged := make(map[string]LocalCronSpec)
		for _, ct := range m.CronTriggers {
			en := true
			if ct.Enabled != nil {
				en = *ct.Enabled
			}
			merged[ct.Key] = LocalCronSpec{
				Key:         ct.Key,
				CronExpr:    ct.CronExpr,
				Timezone:    ct.Timezone,
				Description: ct.Description,
				Enabled:     en,
			}
		}
		if dyn, dErr := h.loadLocalCrons(ctx, m); dErr == nil {
			for _, dt := range dyn {
				merged[dt.Key] = dt
			}
		}

		for _, item := range merged {
			if !item.Enabled || item.CronExpr == "" {
				continue
			}
			pid := rec.ID
			jobKey := item.Key
			payload := item.Payload
			spec := item.CronExpr
			if item.Timezone != "" && item.Timezone != "Local" {
				spec = fmt.Sprintf("CRON_TZ=%s %s", item.Timezone, item.CronExpr)
			}
			_, addErr := nextCron.AddFunc(spec, func() {
				go func() {
					runCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					if _, err := h.execBackendFn(runCtx, pid, "onCron", jobKey, payload); err != nil {
						_ = h.store.UpdateAppPluginStatus(runCtx, pid, "error", "onCron("+jobKey+"): "+err.Error(), time.Now().UnixMilli())
					} else {
						_ = h.store.UpdateAppPluginStatus(runCtx, pid, "ok", "", time.Now().UnixMilli())
					}
				}()
			})
			if addErr != nil && item.Timezone != "" {
				_, addErr = nextCron.AddFunc(item.CronExpr, func() {
					go func() {
						runCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
						defer cancel()
						if _, err := h.execBackendFn(runCtx, pid, "onCron", jobKey, payload); err != nil {
							_ = h.store.UpdateAppPluginStatus(runCtx, pid, "error", "onCron("+jobKey+"): "+err.Error(), time.Now().UnixMilli())
						} else {
							_ = h.store.UpdateAppPluginStatus(runCtx, pid, "ok", "", time.Now().UnixMilli())
						}
					}()
				})
			}
			if addErr == nil {
				count++
			}
		}
	}

	h.cronMu.Lock()
	old := h.cronSched
	if count > 0 {
		nextCron.Start()
		h.cronSched = nextCron
	} else {
		h.cronSched = nil
	}
	h.cronMu.Unlock()

	if old != nil {
		old.Stop()
	}
}

// StopCronTriggers stops the Server-side lightweight cron scheduler.
func (h *Host) StopCronTriggers() {
	if h == nil {
		return
	}
	h.cronMu.Lock()
	old := h.cronSched
	h.cronSched = nil
	h.cronMu.Unlock()
	if old != nil {
		old.Stop()
	}
}
