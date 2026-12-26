package appplugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"
	"github.com/evanw/esbuild/pkg/api"
	"github.com/nex-harness/nex/pkg/store"
)

// NotifyMessage describes an event delivered to enabled "notify.channel" plugins.
type NotifyMessage struct {
	Kind         string `json:"kind"`
	Title        string `json:"title"`
	Body         string `json:"body"`
	SessionID    string `json:"session_id,omitempty"`
	SessionTitle string `json:"session_title,omitempty"`
	RunnerName   string `json:"runner_name,omitempty"`
}

// CapabilityProviderInfo summarizes an installed enabled plugin providing a capability.
type CapabilityProviderInfo struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Version     string         `json:"version"`
	Description string         `json:"description,omitempty"`
	Config      map[string]any `json:"config,omitempty"`
	Actions     []PluginAction `json:"actions,omitempty"`
}

func compilePluginScript(absPath string) (string, error) {
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return "", fmt.Errorf("appplugin: read backend script: %w", err)
	}
	src := string(raw)
	loader := api.LoaderJS
	if strings.HasSuffix(strings.ToLower(absPath), ".ts") {
		loader = api.LoaderTS
	}
	res := api.Transform(src, api.TransformOptions{
		Loader: loader,
		Format: api.FormatCommonJS,
		Target: api.ES2020,
	})
	if len(res.Errors) > 0 {
		return "", fmt.Errorf("appplugin: script transform error: %s", res.Errors[0].Text)
	}
	return string(res.Code), nil
}

func toMap(val any) map[string]any {
	if val == nil {
		return map[string]any{}
	}
	raw, err := json.Marshal(val)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil || out == nil {
		return map[string]any{}
	}
	return out
}

func toStringMap(val any) map[string]string {
	m := toMap(val)
	out := make(map[string]string, len(m))
	for k, v := range m {
		if v != nil {
			out[k] = fmt.Sprint(v)
		}
	}
	return out
}

func (h *Host) execBackendFn(ctx context.Context, pluginID, fnName string, args ...any) (any, error) {
	return h.execBackendFnWithTimeout(ctx, pluginID, 30*time.Second, fnName, args...)
}

func (h *Host) execBackendFnWithTimeout(ctx context.Context, pluginID string, timeout time.Duration, fnName string, args ...any) (any, error) {
	found, res, err := h.execBackendFnOptionalWithTimeout(ctx, pluginID, timeout, fnName, args...)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("appplugin %q does not export function %q", pluginID, fnName)
	}
	return res, nil
}

func (h *Host) execBackendFnOptional(ctx context.Context, pluginID, fnName string, args ...any) (bool, any, error) {
	return h.execBackendFnOptionalWithTimeout(ctx, pluginID, 30*time.Second, fnName, args...)
}

func (h *Host) execBackendFnOptionalWithTimeout(ctx context.Context, pluginID string, timeout time.Duration, fnName string, args ...any) (bool, any, error) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	lk := h.getPluginMutex(pluginID)
	lk.Lock()
	defer lk.Unlock()

	rec, m, err := h.LoadPluginAndManifest(ctx, pluginID)
	if err != nil {
		return false, nil, err
	}
	if !rec.Enabled {
		return false, nil, fmt.Errorf("appplugin: plugin %q is disabled", pluginID)
	}
	if m.Runtime == "wasm" {
		return false, nil, errors.New("appplugin: runtime \"wasm\" is reserved for future wazero integration; use \"js\"")
	}
	if m.Backend == "" {
		return false, nil, fmt.Errorf("appplugin: plugin %q has no backend entry", pluginID)
	}

	compiledJS, err := h.compileScriptCached(filepath.Join(rec.InstallDir, filepath.FromSlash(m.Backend)))
	if err != nil {
		return false, nil, err
	}

	secrets := map[string]string{}
	if m.HasPermission("secrets") {
		secrets, _ = h.store.DecryptAppPluginSecrets(ctx, pluginID)
	}

	cfg := ApplyConfigDefaults(m, rec.Config)

	vm := goja.New()
	vm.SetFieldNameMapper(goja.TagFieldNameMapper("json", true))

	timer := time.AfterFunc(timeout, func() {
		vm.Interrupt("appplugin execution timeout")
	})
	defer timer.Stop()

	throwJS := func(err error) {
		panic(vm.ToValue(err.Error()))
	}

	nexObj := vm.NewObject()
	_ = nexObj.Set("pluginId", rec.ID)
	_ = nexObj.Set("config", cfg)
	_ = nexObj.Set("log", func(call goja.FunctionCall) goja.Value {
		return goja.Undefined()
	})

	secretsObj := vm.NewObject()
	_ = secretsObj.Set("get", func(key string) string {
		if !m.HasPermission("secrets") {
			throwJS(fmt.Errorf("plugin %q lacks permission secrets", m.ID))
		}
		return secrets[key]
	})
	_ = secretsObj.Set("set", func(key, val string) {
		if !m.HasPermission("secrets") {
			throwJS(fmt.Errorf("plugin %q lacks permission secrets", m.ID))
		}
		k := strings.TrimSpace(key)
		if k == "" {
			throwJS(errors.New("secret key is required"))
		}
		if sErr := h.store.UpsertAppPlugin(ctx, *rec, map[string]string{k: val}); sErr != nil {
			throwJS(sErr)
		}
		secrets[k] = strings.TrimSpace(val)
	})
	_ = secretsObj.Set("has", func(key string) bool {
		if !m.HasPermission("secrets") {
			return false
		}
		return strings.TrimSpace(secrets[key]) != ""
	})
	_ = nexObj.Set("secrets", secretsObj)

	kvObj := vm.NewObject()
	_ = kvObj.Set("get", func(key string) any {
		v, ok, kErr := h.kvGet(ctx, m, key)
		if kErr != nil {
			throwJS(kErr)
		}
		if !ok {
			return nil
		}
		return v
	})
	_ = kvObj.Set("set", func(key string, val any) {
		if kErr := h.kvSet(ctx, m, key, val); kErr != nil {
			throwJS(kErr)
		}
	})
	_ = kvObj.Set("delete", func(key string) {
		if kErr := h.kvDelete(ctx, m, key); kErr != nil {
			throwJS(kErr)
		}
	})
	_ = kvObj.Set("list", func() map[string]any {
		out, kErr := h.kvList(ctx, m)
		if kErr != nil {
			throwJS(kErr)
		}
		return out
	})
	_ = nexObj.Set("kv", kvObj)

	fsObj := vm.NewObject()
	_ = fsObj.Set("listTree", func(scope string) []FSTreeEntry {
		res, fErr := h.FSListTree(m, scope)
		if fErr != nil {
			throwJS(fErr)
		}
		return res
	})
	_ = fsObj.Set("scanFiles", func(scope string) []FSScanEntry {
		res, fErr := h.FSScanFiles(m, scope)
		if fErr != nil {
			throwJS(fErr)
		}
		return res
	})
	_ = fsObj.Set("readFile", func(scope, relPath string) *FSFileContent {
		res, fErr := h.FSReadFile(m, scope, relPath)
		if fErr != nil {
			throwJS(fErr)
		}
		return res
	})
	_ = fsObj.Set("writeFile", func(scope, relPath, content string) *FSScanEntry {
		res, fErr := h.FSWriteBytes(m, scope, relPath, []byte(content))
		if fErr != nil {
			throwJS(fErr)
		}
		return res
	})
	_ = fsObj.Set("createFolder", func(scope, relPath string) {
		if fErr := h.FSCreateFolder(m, scope, relPath); fErr != nil {
			throwJS(fErr)
		}
	})
	_ = fsObj.Set("deletePath", func(scope, relPath string) {
		if fErr := h.FSDeletePath(m, scope, relPath); fErr != nil {
			throwJS(fErr)
		}
	})
	_ = fsObj.Set("renamePath", func(scope, oldRel, newRel string) string {
		res, fErr := h.FSRenamePath(m, scope, oldRel, newRel)
		if fErr != nil {
			throwJS(fErr)
		}
		return res
	})
	_ = fsObj.Set("search", func(scope, query string) []FSSearchHit {
		res, fErr := h.FSSearch(m, scope, query)
		if fErr != nil {
			throwJS(fErr)
		}
		return res
	})
	_ = nexObj.Set("fs", fsObj)

	httpObj := vm.NewObject()
	parseHTTPReq := func(rawReq any) HTTPRequest {
		reqMap := toMap(rawReq)
		return HTTPRequest{
			Method:   fmt.Sprint(reqMap["method"]),
			URL:      fmt.Sprint(reqMap["url"]),
			Headers:  toStringMap(reqMap["headers"]),
			Body:     stringOrEmpty(reqMap["body"]),
			Username: stringOrEmpty(reqMap["username"]),
			Password: stringOrEmpty(reqMap["password"]),
		}
	}
	_ = httpObj.Set("fetch", func(rawReq any) *HTTPResponse {
		res, hErr := h.HTTPFetch(ctx, m, parseHTTPReq(rawReq))
		if hErr != nil {
			throwJS(hErr)
		}
		return res
	})
	_ = httpObj.Set("downloadToFS", func(scope, relPath string, rawReq any) map[string]any {
		res, hErr := h.HTTPDownloadToFS(ctx, m, scope, relPath, parseHTTPReq(rawReq))
		if hErr != nil {
			throwJS(hErr)
		}
		return res
	})
	_ = httpObj.Set("uploadFromFS", func(scope, relPath string, rawReq any) *HTTPResponse {
		res, hErr := h.HTTPUploadFromFS(ctx, m, scope, relPath, parseHTTPReq(rawReq))
		if hErr != nil {
			throwJS(hErr)
		}
		return res
	})
	_ = nexObj.Set("http", httpObj)

	// Media download primitive (streams binary straight to disk without copying into JS heap).
	mediaObj := vm.NewObject()
	_ = mediaObj.Set("downloadToTemp", func(rawReq any, fallbackName, fallbackMime string) *ChannelMediaInfo {
		res, mErr := h.DownloadChannelMedia(ctx, m, parseHTTPReq(rawReq), fallbackName, fallbackMime)
		if mErr != nil {
			throwJS(mErr)
		}
		return res
	})
	_ = nexObj.Set("media", mediaObj)

	// Go-hosted debounce timers (nex.timers.debounce / cancel).
	timersObj := vm.NewObject()
	_ = timersObj.Set("debounce", func(key string, delayMS int, payload any) {
		if tErr := h.DebounceTimer(m, key, delayMS, payload); tErr != nil {
			throwJS(tErr)
		}
	})
	_ = timersObj.Set("cancel", func(key string) bool {
		return h.CancelTimer(m.ID, key)
	})
	_ = nexObj.Set("timers", timersObj)

	// Notification dispatch primitive (gated by notify:dispatch).
	_ = nexObj.Set("notify", func(rawMsg any) {
		if !m.HasPermission("notify:dispatch") {
			throwJS(fmt.Errorf("plugin %q lacks permission notify:dispatch", m.ID))
		}
		var nMsg NotifyMessage
		if b, mErr := json.Marshal(rawMsg); mErr == nil {
			_ = json.Unmarshal(b, &nMsg)
		}
		if strings.TrimSpace(nMsg.Kind) == "" {
			nMsg.Kind = "plugin:" + m.ID
		}
		h.DispatchNotificationAsync(nMsg)
	})

	// Session orchestration primitives (gated by sessions:drive).
	sessionsObj := vm.NewObject()
	requireSessionBridge := func() HostBridge {
		if !m.HasPermission("sessions:drive") {
			throwJS(fmt.Errorf("plugin %q lacks permission sessions:drive", m.ID))
		}
		b := h.getBridge()
		if b == nil {
			throwJS(errors.New("appplugin: session orchestration bridge is unavailable"))
		}
		return b
	}
	_ = sessionsObj.Set("findOrCreate", func(rawReq any) map[string]any {
		b := requireSessionBridge()
		var req PluginSessionCreateReq
		if jb, mErr := json.Marshal(rawReq); mErr == nil {
			_ = json.Unmarshal(jb, &req)
		}
		res, sErr := b.FindOrCreatePluginSession(ctx, m.ID, req)
		if sErr != nil {
			throwJS(sErr)
		}
		return res
	})
	_ = sessionsObj.Set("get", func(sessionID string) map[string]any {
		b := requireSessionBridge()
		res, sErr := b.GetPluginSession(ctx, m.ID, sessionID)
		if sErr != nil {
			throwJS(sErr)
		}
		return res
	})
	_ = sessionsObj.Set("list", func(rawFilter any) []map[string]any {
		b := requireSessionBridge()
		fm := toMap(rawFilter)
		limit := 0
		if lv, ok := fm["limit"]; ok {
			switch n := lv.(type) {
			case float64:
				limit = int(n)
			case int64:
				limit = int(n)
			case int:
				limit = n
			}
		}
		res, sErr := b.ListPluginSessions(ctx, m.ID, stringOrEmpty(fm["externalKeyPrefix"]), stringOrEmpty(fm["status"]), limit)
		if sErr != nil {
			throwJS(sErr)
		}
		return res
	})
	_ = sessionsObj.Set("update", func(sessionID string, rawPatch any) map[string]any {
		b := requireSessionBridge()
		var patch PluginSessionUpdateReq
		if jb, mErr := json.Marshal(rawPatch); mErr == nil {
			_ = json.Unmarshal(jb, &patch)
		}
		res, sErr := b.UpdatePluginSession(ctx, m.ID, sessionID, patch)
		if sErr != nil {
			throwJS(sErr)
		}
		return res
	})
	_ = sessionsObj.Set("sendPrompt", func(sessionID string, rawReq any) map[string]any {
		b := requireSessionBridge()
		var req PluginSendPromptReq
		if jb, mErr := json.Marshal(rawReq); mErr == nil {
			_ = json.Unmarshal(jb, &req)
		}
		res, sErr := b.SendPluginPrompt(ctx, m.ID, sessionID, req)
		if sErr != nil {
			throwJS(sErr)
		}
		return res
	})
	_ = sessionsObj.Set("appendContext", func(sessionID string, rawReq any) map[string]any {
		b := requireSessionBridge()
		var req PluginAppendContextReq
		if jb, mErr := json.Marshal(rawReq); mErr == nil {
			_ = json.Unmarshal(jb, &req)
		}
		res, sErr := b.AppendPluginContext(ctx, m.ID, sessionID, req)
		if sErr != nil {
			throwJS(sErr)
		}
		return res
	})
	_ = sessionsObj.Set("abort", func(sessionID string, clearQueue bool) bool {
		b := requireSessionBridge()
		ok, sErr := b.AbortPluginSession(ctx, m.ID, sessionID, clearQueue)
		if sErr != nil {
			throwJS(sErr)
		}
		return ok
	})
	_ = nexObj.Set("sessions", sessionsObj)

	// Cron primitives: native Cron management + lightweight Server-side onCron triggers (gated by cron:manage).
	cronObj := vm.NewObject()
	requireCronBridge := func() HostBridge {
		if !m.HasPermission("cron:manage") {
			throwJS(fmt.Errorf("plugin %q lacks permission cron:manage", m.ID))
		}
		b := h.getBridge()
		if b == nil {
			throwJS(errors.New("appplugin: cron management bridge is unavailable"))
		}
		return b
	}
	_ = cronObj.Set("list", func() []store.CronJobRecord {
		b := requireCronBridge()
		res, cErr := b.ListPluginCronJobs(ctx, m.ID)
		if cErr != nil {
			throwJS(cErr)
		}
		return res
	})
	_ = cronObj.Set("upsert", func(rawJob any) store.CronJobRecord {
		b := requireCronBridge()
		var job store.CronJobRecord
		if jb, mErr := json.Marshal(rawJob); mErr == nil {
			_ = json.Unmarshal(jb, &job)
		}
		res, cErr := b.UpsertPluginCronJob(ctx, m.ID, job)
		if cErr != nil {
			throwJS(cErr)
		}
		return res
	})
	_ = cronObj.Set("delete", func(jobID string) bool {
		b := requireCronBridge()
		if cErr := b.DeletePluginCronJob(ctx, m.ID, jobID); cErr != nil {
			throwJS(cErr)
		}
		return true
	})
	_ = cronObj.Set("runNow", func(jobID string) bool {
		b := requireCronBridge()
		if cErr := b.RunPluginCronJobNow(ctx, m.ID, jobID); cErr != nil {
			throwJS(cErr)
		}
		return true
	})
	_ = cronObj.Set("listLocal", func() []LocalCronSpec {
		res, cErr := h.loadLocalCrons(ctx, m)
		if cErr != nil {
			throwJS(cErr)
		}
		return res
	})
	_ = cronObj.Set("upsertLocal", func(rawSpec any) LocalCronSpec {
		var spec LocalCronSpec
		spec.Enabled = true
		if jb, mErr := json.Marshal(rawSpec); mErr == nil {
			_ = json.Unmarshal(jb, &spec)
		}
		res, cErr := h.UpsertLocalCron(ctx, m, spec)
		if cErr != nil {
			throwJS(cErr)
		}
		return res
	})
	_ = cronObj.Set("deleteLocal", func(key string) bool {
		if cErr := h.DeleteLocalCron(ctx, m, key); cErr != nil {
			throwJS(cErr)
		}
		return true
	})
	_ = nexObj.Set("cron", cronObj)

	// Read-only Host metadata primitives (gated by host:metadata).
	hostObj := vm.NewObject()
	requireHostBridge := func() HostBridge {
		if !m.HasPermission("host:metadata") {
			throwJS(fmt.Errorf("plugin %q lacks permission host:metadata", m.ID))
		}
		b := h.getBridge()
		if b == nil {
			throwJS(errors.New("appplugin: host metadata bridge is unavailable"))
		}
		return b
	}
	_ = hostObj.Set("listRunners", func() []map[string]any {
		b := requireHostBridge()
		res, hErr := b.ListHostRunners(ctx)
		if hErr != nil {
			throwJS(hErr)
		}
		return res
	})
	_ = hostObj.Set("listModels", func() map[string]any {
		b := requireHostBridge()
		res, hErr := b.ListHostModels(ctx)
		if hErr != nil {
			throwJS(hErr)
		}
		return res
	})
	_ = hostObj.Set("listProfiles", func() []map[string]any {
		b := requireHostBridge()
		res, hErr := b.ListHostProfiles(ctx)
		if hErr != nil {
			throwJS(hErr)
		}
		return res
	})
	_ = hostObj.Set("browseDirs", func(runnerID, dirPath string, includeHidden bool) map[string]any {
		b := requireHostBridge()
		res, hErr := b.BrowseHostDirs(ctx, runnerID, dirPath, includeHidden)
		if hErr != nil {
			throwJS(hErr)
		}
		return res
	})
	_ = nexObj.Set("host", hostObj)

	_ = vm.Set("nex", nexObj)

	modObj := vm.NewObject()
	exportsObj := vm.NewObject()
	_ = modObj.Set("exports", exportsObj)
	_ = vm.Set("module", modObj)
	_ = vm.Set("exports", exportsObj)

	if _, runErr := vm.RunString(compiledJS); runErr != nil {
		return false, nil, fmt.Errorf("appplugin %q load error: %w", pluginID, runErr)
	}

	exported := modObj.Get("exports")
	expObj := exported.ToObject(vm)
	fnVal := expObj.Get(fnName)
	fn, ok := goja.AssertFunction(fnVal)
	if !ok {
		return false, nil, nil
	}

	jsArgs := make([]goja.Value, len(args))
	for i, a := range args {
		jsArgs[i] = vm.ToValue(a)
	}
	ret, callErr := fn(expObj, jsArgs...)
	if callErr != nil {
		return true, nil, fmt.Errorf("appplugin %q %s failed: %w", pluginID, fnName, callErr)
	}
	if ret == nil || goja.IsUndefined(ret) || goja.IsNull(ret) {
		return true, map[string]any{"ok": true}, nil
	}
	return true, ret.Export(), nil
}

func stringOrEmpty(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

// InvokeAction executes an exported onAction(actionId, payload) handler on a plugin backend.
func (h *Host) InvokeAction(ctx context.Context, pluginID, actionID string, payload map[string]any) (any, error) {
	if payload == nil {
		payload = map[string]any{}
	}
	res, err := h.execBackendFn(ctx, pluginID, "onAction", actionID, payload)
	now := time.Now().UnixMilli()
	if err != nil {
		_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "error", err.Error(), now)
		return nil, err
	}
	_ = h.store.UpdateAppPluginStatus(ctx, pluginID, "ok", "", now)
	return res, nil
}

// DispatchNotificationAsync dispatches a notification event to all enabled "notify.channel" plugins asynchronously.
func (h *Host) DispatchNotificationAsync(msg NotifyMessage) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		h.DispatchNotification(ctx, msg)
	}()
}

// DispatchNotification dispatches msg synchronously to all enabled "notify.channel" plugins.
func (h *Host) DispatchNotification(ctx context.Context, msg NotifyMessage) {
	if h == nil || h.store == nil {
		return
	}
	list, err := h.store.ListAppPlugins(ctx)
	if err != nil {
		return
	}
	var wg sync.WaitGroup
	for _, rec := range list {
		if !rec.Enabled {
			continue
		}
		_, m, mErr := h.LoadPluginAndManifest(ctx, rec.ID)
		if mErr != nil || !m.ProvidesCapability("notify.channel") {
			continue
		}
		wg.Add(1)
		go func(pid string) {
			defer wg.Done()
			now := time.Now().UnixMilli()
			if _, runErr := h.execBackendFn(ctx, pid, "onNotify", msg); runErr != nil {
				_ = h.store.UpdateAppPluginStatus(ctx, pid, "error", runErr.Error(), now)
				return
			}
			_ = h.store.UpdateAppPluginStatus(ctx, pid, "ok", "", now)
		}(rec.ID)
	}
	wg.Wait()
}

// RunScheduledPlugins runs enabled plugins with "scheduler" permission whose interval has elapsed.
func (h *Host) RunScheduledPlugins(ctx context.Context) {
	if h == nil || h.store == nil {
		return
	}
	list, err := h.store.ListAppPlugins(ctx)
	if err != nil {
		return
	}
	nowMs := time.Now().UnixMilli()
	for _, rec := range list {
		if !rec.Enabled {
			continue
		}
		_, m, mErr := h.LoadPluginAndManifest(ctx, rec.ID)
		if mErr != nil || !m.HasPermission("scheduler") || m.Backend == "" {
			continue
		}
		intervalSec := extractIntervalSec(ApplyConfigDefaults(m, rec.Config))
		if intervalSec <= 0 {
			continue
		}
		if nowMs-rec.LastRunAt < intervalSec*1000 {
			continue
		}
		_, runErr := h.execBackendFn(ctx, rec.ID, "onSchedule")
		if runErr != nil {
			_ = h.store.UpdateAppPluginStatus(ctx, rec.ID, "error", runErr.Error(), time.Now().UnixMilli())
		} else {
			_ = h.store.UpdateAppPluginStatus(ctx, rec.ID, "ok", "", time.Now().UnixMilli())
		}
	}
}

func extractIntervalSec(cfg map[string]any) int64 {
	for _, key := range []string{"sync_interval_sec", "interval_sec"} {
		if raw, ok := cfg[key]; ok {
			switch v := raw.(type) {
			case float64:
				return int64(v)
			case int64:
				return v
			case int:
				return int64(v)
			}
		}
	}
	return 0
}

// ListCapabilityProviders returns all enabled plugins providing the requested capability.
func (h *Host) ListCapabilityProviders(ctx context.Context, capability string) ([]CapabilityProviderInfo, error) {
	list, err := h.store.ListAppPlugins(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]CapabilityProviderInfo, 0)
	for _, rec := range list {
		if !rec.Enabled {
			continue
		}
		_, m, mErr := h.LoadPluginAndManifest(ctx, rec.ID)
		if mErr != nil || !m.ProvidesCapability(capability) {
			continue
		}
		out = append(out, CapabilityProviderInfo{
			ID:          rec.ID,
			Name:        m.Name,
			Version:     m.Version,
			Description: m.Description,
			Config:      rec.Config,
			Actions:     m.Actions,
		})
	}
	return out, nil
}

// HandleUIRPC executes an authorized RPC call originating from a sandboxed plugin UI iframe.
func (h *Host) HandleUIRPC(ctx context.Context, pluginID, method string, params map[string]any) (any, error) {
	rec, m, err := h.LoadPluginAndManifest(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	if !rec.Enabled {
		return nil, fmt.Errorf("appplugin: plugin %q is disabled", pluginID)
	}
	if params == nil {
		params = map[string]any{}
	}

	switch method {
	case "plugin.info":
		return map[string]any{
			"id":          rec.ID,
			"name":        m.Name,
			"version":     m.Version,
			"enabled":     rec.Enabled,
			"config":      ApplyConfigDefaults(m, rec.Config),
			"has_secrets": rec.HasSecrets,
			"last_status": rec.LastStatus,
			"last_error":  rec.LastError,
			"last_run_at": rec.LastRunAt,
			"manifest":    m,
		}, nil

	case "plugin.invoke":
		action := stringOrEmpty(params["action"])
		payload := toMap(params["payload"])
		return h.InvokeAction(ctx, pluginID, action, payload)

	case "fs.listTree":
		return h.FSListTree(m, stringOrEmpty(params["scope"]))
	case "fs.scanFiles":
		return h.FSScanFiles(m, stringOrEmpty(params["scope"]))
	case "fs.readFile":
		return h.FSReadFile(m, stringOrEmpty(params["scope"]), stringOrEmpty(params["path"]))
	case "fs.writeFile":
		return h.FSWriteBytes(m, stringOrEmpty(params["scope"]), stringOrEmpty(params["path"]), []byte(stringOrEmpty(params["content"])))
	case "fs.createFolder":
		if err := h.FSCreateFolder(m, stringOrEmpty(params["scope"]), stringOrEmpty(params["path"])); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil
	case "fs.deletePath":
		if err := h.FSDeletePath(m, stringOrEmpty(params["scope"]), stringOrEmpty(params["path"])); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil
	case "fs.renamePath":
		newPath, err := h.FSRenamePath(m, stringOrEmpty(params["scope"]), stringOrEmpty(params["old_path"]), stringOrEmpty(params["new_path"]))
		if err != nil {
			return nil, err
		}
		return map[string]string{"path": newPath}, nil
	case "fs.search":
		return h.FSSearch(m, stringOrEmpty(params["scope"]), stringOrEmpty(params["query"]))

	case "kv.get":
		val, ok, err := h.kvGet(ctx, m, stringOrEmpty(params["key"]))
		if err != nil {
			return nil, err
		}
		return map[string]any{"found": ok, "value": val}, nil
	case "kv.set":
		if err := h.kvSet(ctx, m, stringOrEmpty(params["key"]), params["value"]); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil
	case "kv.delete":
		if err := h.kvDelete(ctx, m, stringOrEmpty(params["key"])); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil
	case "kv.list":
		return h.kvList(ctx, m)

	case "capabilities.list":
		capName := stringOrEmpty(params["capability"])
		if !m.HasPermission("capabilities:"+capName) && !m.HasPermission("capabilities:*") {
			return nil, fmt.Errorf("appplugin: plugin %q lacks permission capabilities:%s", m.ID, capName)
		}
		return h.ListCapabilityProviders(ctx, capName)

	case "capabilities.invoke":
		targetID := stringOrEmpty(params["plugin_id"])
		action := stringOrEmpty(params["action"])
		payload := toMap(params["payload"])
		targetRec, targetMan, tErr := h.LoadPluginAndManifest(ctx, targetID)
		if tErr != nil || targetRec == nil || !targetRec.Enabled {
			return nil, fmt.Errorf("appplugin: capability provider %q unavailable", targetID)
		}
		authorized := m.HasPermission("capabilities:*")
		if !authorized {
			for _, capProvided := range targetMan.Provides {
				if m.HasPermission("capabilities:" + capProvided) {
					authorized = true
					break
				}
			}
		}
		if !authorized {
			return nil, fmt.Errorf("appplugin: plugin %q lacks capability permission to invoke %q", m.ID, targetID)
		}
		return h.InvokeAction(ctx, targetID, action, payload)

	case "host.listRunners":
		if !m.HasPermission("host:metadata") {
			return nil, fmt.Errorf("appplugin: plugin %q lacks permission host:metadata", m.ID)
		}
		b := h.getBridge()
		if b == nil {
			return nil, errors.New("appplugin: host metadata bridge is unavailable")
		}
		return b.ListHostRunners(ctx)

	case "host.listModels":
		if !m.HasPermission("host:metadata") {
			return nil, fmt.Errorf("appplugin: plugin %q lacks permission host:metadata", m.ID)
		}
		b := h.getBridge()
		if b == nil {
			return nil, errors.New("appplugin: host metadata bridge is unavailable")
		}
		return b.ListHostModels(ctx)

	case "host.listProfiles":
		if !m.HasPermission("host:metadata") {
			return nil, fmt.Errorf("appplugin: plugin %q lacks permission host:metadata", m.ID)
		}
		b := h.getBridge()
		if b == nil {
			return nil, errors.New("appplugin: host metadata bridge is unavailable")
		}
		return b.ListHostProfiles(ctx)

	case "host.browseDirs":
		if !m.HasPermission("host:metadata") {
			return nil, fmt.Errorf("appplugin: plugin %q lacks permission host:metadata", m.ID)
		}
		b := h.getBridge()
		if b == nil {
			return nil, errors.New("appplugin: host metadata bridge is unavailable")
		}
		incHidden, _ := params["include_hidden"].(bool)
		return b.BrowseHostDirs(ctx, stringOrEmpty(params["runner_id"]), stringOrEmpty(params["path"]), incHidden)

	case "sessions.list":
		if !m.HasPermission("sessions:drive") {
			return nil, fmt.Errorf("appplugin: plugin %q lacks permission sessions:drive", m.ID)
		}
		b := h.getBridge()
		if b == nil {
			return nil, errors.New("appplugin: session orchestration bridge is unavailable")
		}
		limit := 0
		if lv, ok := params["limit"].(float64); ok {
			limit = int(lv)
		}
		return b.ListPluginSessions(ctx, m.ID, stringOrEmpty(params["external_key_prefix"]), stringOrEmpty(params["status"]), limit)

	case "sessions.get":
		if !m.HasPermission("sessions:drive") {
			return nil, fmt.Errorf("appplugin: plugin %q lacks permission sessions:drive", m.ID)
		}
		b := h.getBridge()
		if b == nil {
			return nil, errors.New("appplugin: session orchestration bridge is unavailable")
		}
		return b.GetPluginSession(ctx, m.ID, stringOrEmpty(params["session_id"]))

	case "cron.list":
		if !m.HasPermission("cron:manage") {
			return nil, fmt.Errorf("appplugin: plugin %q lacks permission cron:manage", m.ID)
		}
		b := h.getBridge()
		if b == nil {
			return nil, errors.New("appplugin: cron management bridge is unavailable")
		}
		return b.ListPluginCronJobs(ctx, m.ID)

	default:
		return nil, fmt.Errorf("appplugin: unknown rpc method %q", method)
	}
}
