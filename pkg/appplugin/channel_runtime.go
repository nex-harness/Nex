package appplugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/dop251/goja"
	"github.com/google/uuid"
)

const maxChannelMediaBytes = 15 << 20 // 15 MB per inbound channel attachment

func (h *Host) compileScriptCached(absPath string) (string, error) {
	info, err := os.Stat(absPath)
	if err != nil {
		return "", fmt.Errorf("appplugin: stat backend script: %w", err)
	}
	modNano := info.ModTime().UnixNano()
	sz := info.Size()

	h.compiledMu.RLock()
	if entry, ok := h.compiledCache[absPath]; ok && entry.modTimeUnixNano == modNano && entry.size == sz {
		h.compiledMu.RUnlock()
		return entry.code, nil
	}
	h.compiledMu.RUnlock()

	code, err := compilePluginScript(absPath)
	if err != nil {
		return "", err
	}

	h.compiledMu.Lock()
	if h.compiledCache == nil {
		h.compiledCache = make(map[string]compiledScriptEntry)
	}
	h.compiledCache[absPath] = compiledScriptEntry{
		modTimeUnixNano: modNano,
		size:            sz,
		code:            code,
	}
	h.compiledMu.Unlock()
	return code, nil
}

func (h *Host) channelMediaRoot() string {
	return filepath.Join(h.store.DataDir(), "channel_media")
}

// DownloadChannelMedia streams an authorized HTTP download to $DATA_DIR/channel_media/<media_id>
// without copying binary payload bytes into the JS VM.
func (h *Host) DownloadChannelMedia(ctx context.Context, m *Manifest, req HTTPRequest, fallbackName, fallbackMime string) (*ChannelMediaInfo, error) {
	if req.Method == "" {
		req.Method = http.MethodGet
	}
	if req.TimeoutMS <= 0 {
		req.TimeoutMS = 45_000
	}
	if req.TimeoutMS > 90_000 {
		req.TimeoutMS = 90_000
	}
	dlCtx, cancel := context.WithTimeout(ctx, time.Duration(req.TimeoutMS)*time.Millisecond)
	defer cancel()

	httpReq, err := buildHTTPRequest(dlCtx, m, req)
	if err != nil {
		return nil, err
	}
	resp, err := h.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("appplugin: channel media download returned HTTP %d", resp.StatusCode)
	}

	limited := io.LimitReader(resp.Body, maxChannelMediaBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxChannelMediaBytes {
		return nil, fmt.Errorf("appplugin: channel media exceeds %d byte limit", maxChannelMediaBytes)
	}

	root := h.channelMediaRoot()
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}

	mediaID := "med_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	filename := strings.TrimSpace(fallbackName)
	if filename == "" {
		if cd := resp.Header.Get("Content-Disposition"); cd != "" {
			if _, params, pErr := mime.ParseMediaType(cd); pErr == nil && params["filename"] != "" {
				filename = filepath.Base(params["filename"])
			}
		}
	}
	if filename == "" {
		filename = path.Base(httpReq.URL.Path)
	}
	filename = filepath.Base(strings.TrimSpace(filename))
	if filename == "" || filename == "." || filename == "/" {
		filename = mediaID
	}

	mimeType := strings.TrimSpace(fallbackMime)
	if ct := strings.TrimSpace(resp.Header.Get("Content-Type")); ct != "" {
		if parsedCT, _, pErr := mime.ParseMediaType(ct); pErr == nil && parsedCT != "" && parsedCT != "application/octet-stream" {
			mimeType = parsedCT
		}
	}
	if mimeType == "" {
		mimeType = http.DetectContentType(data)
	}

	dataPath := filepath.Join(root, mediaID+".bin")
	metaPath := filepath.Join(root, mediaID+".json")
	if err := os.WriteFile(dataPath, data, 0o600); err != nil {
		return nil, err
	}
	info := &ChannelMediaInfo{
		MediaID:   mediaID,
		Filename:  filename,
		MimeType:  mimeType,
		SizeBytes: int64(len(data)),
	}
	if metaBytes, mErr := json.Marshal(info); mErr == nil {
		_ = os.WriteFile(metaPath, metaBytes, 0o600)
	}
	return info, nil
}

// ReadChannelMedia loads previously downloaded channel media bytes and metadata by mediaID.
func (h *Host) ReadChannelMedia(mediaID string) ([]byte, *ChannelMediaInfo, error) {
	id := strings.TrimSpace(mediaID)
	if id == "" || strings.ContainsAny(id, `/\..`) {
		return nil, nil, errors.New("appplugin: invalid media_id")
	}
	root := h.channelMediaRoot()
	dataPath := filepath.Join(root, id+".bin")
	data, err := os.ReadFile(dataPath)
	if err != nil {
		return nil, nil, err
	}
	info := &ChannelMediaInfo{
		MediaID:   id,
		Filename:  id,
		MimeType:  http.DetectContentType(data),
		SizeBytes: int64(len(data)),
	}
	if rawMeta, mErr := os.ReadFile(filepath.Join(root, id+".json")); mErr == nil {
		_ = json.Unmarshal(rawMeta, info)
	}
	return data, info, nil
}

// RemoveChannelMedia deletes temporary media files for mediaID.
func (h *Host) RemoveChannelMedia(mediaID string) {
	id := strings.TrimSpace(mediaID)
	if id == "" || strings.ContainsAny(id, `/\..`) {
		return
	}
	root := h.channelMediaRoot()
	_ = os.Remove(filepath.Join(root, id+".bin"))
	_ = os.Remove(filepath.Join(root, id+".json"))
}

// ChannelMediaPath returns the local file path for a downloaded channel media item.
func (h *Host) ChannelMediaPath(mediaID string) string {
	id := strings.TrimSpace(mediaID)
	if id == "" || strings.ContainsAny(id, `/\..`) {
		return ""
	}
	return filepath.Join(h.channelMediaRoot(), id+".bin")
}

// ExecChannelFn executes a required exported function on an im.channel plugin for a specific bot instance.
func (h *Host) ExecChannelFn(
	ctx context.Context,
	pluginID, instanceID string,
	instanceCfg map[string]any,
	instanceSecrets map[string]string,
	fnName string,
	args ...any,
) (any, error) {
	found, res, err := h.ExecChannelFnOptional(ctx, pluginID, instanceID, instanceCfg, instanceSecrets, fnName, args...)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("appplugin: channel plugin %q does not export function %q", pluginID, fnName)
	}
	return res, nil
}

// ExecChannelFnOptional executes an optional exported function on an im.channel plugin using instance-isolated config, secrets, and KV.
func (h *Host) ExecChannelFnOptional(
	ctx context.Context,
	pluginID, instanceID string,
	instanceCfg map[string]any,
	instanceSecrets map[string]string,
	fnName string,
	args ...any,
) (bool, any, error) {
	lk := h.getPluginMutex("ch:" + instanceID)
	lk.Lock()
	defer lk.Unlock()

	rec, m, err := h.LoadPluginAndManifest(ctx, pluginID)
	if err != nil {
		return false, nil, err
	}
	if !rec.Enabled {
		return false, nil, fmt.Errorf("appplugin: channel driver %q is disabled", pluginID)
	}
	if !m.ProvidesCapability("im.channel") {
		return false, nil, fmt.Errorf("appplugin: plugin %q does not provide im.channel", pluginID)
	}
	if !m.HasPermission("im:channel") {
		return false, nil, fmt.Errorf("appplugin: plugin %q lacks permission im:channel", pluginID)
	}
	if m.Backend == "" {
		return false, nil, fmt.Errorf("appplugin: channel plugin %q has no backend entry", pluginID)
	}

	compiledJS, err := h.compileScriptCached(filepath.Join(rec.InstallDir, filepath.FromSlash(m.Backend)))
	if err != nil {
		return false, nil, err
	}

	secrets := make(map[string]string, len(instanceSecrets))
	if m.HasPermission("secrets") {
		for k, v := range instanceSecrets {
			secrets[k] = v
		}
	}
	cfg := ApplyConfigDefaults(m, instanceCfg)

	vm := goja.New()
	vm.SetFieldNameMapper(goja.TagFieldNameMapper("json", true))

	execTimeout := 25 * time.Second
	if deadline, hasDeadline := ctx.Deadline(); hasDeadline {
		if rem := time.Until(deadline); rem > 0 && rem < execTimeout {
			execTimeout = rem
		}
	}
	timer := time.AfterFunc(execTimeout, func() {
		vm.Interrupt("appplugin channel execution timeout")
	})
	defer timer.Stop()

	cancelDone := make(chan struct{})
	defer close(cancelDone)
	go func() {
		select {
		case <-ctx.Done():
			vm.Interrupt("appplugin channel execution canceled")
		case <-cancelDone:
		}
	}()

	throwJS := func(err error) {
		panic(vm.ToValue(err.Error()))
	}

	kvScopeID := "ch:" + instanceID

	nexObj := vm.NewObject()
	_ = nexObj.Set("pluginId", rec.ID)
	_ = nexObj.Set("instanceId", instanceID)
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
	_ = secretsObj.Set("has", func(key string) bool {
		if !m.HasPermission("secrets") {
			return false
		}
		return strings.TrimSpace(secrets[key]) != ""
	})
	_ = secretsObj.Set("set", func(key, val string) {
		if !m.HasPermission("secrets") {
			throwJS(fmt.Errorf("plugin %q lacks permission secrets", m.ID))
		}
		k := strings.TrimSpace(key)
		if k == "" {
			throwJS(errors.New("secret key is required"))
		}
		if inst, gErr := h.store.GetChannelInstance(ctx, instanceID); gErr == nil && inst != nil {
			if uErr := h.store.UpsertChannelInstance(ctx, *inst, map[string]string{k: val}); uErr != nil {
				throwJS(uErr)
			}
		}
		secrets[k] = strings.TrimSpace(val)
	})
	_ = nexObj.Set("secrets", secretsObj)

	kvObj := vm.NewObject()
	_ = kvObj.Set("get", func(key string) any {
		if !m.HasPermission("kv") {
			throwJS(fmt.Errorf("appplugin: plugin %q lacks permission kv", m.ID))
		}
		raw, ok, kErr := h.store.GetAppPluginKV(ctx, kvScopeID, key)
		if kErr != nil {
			throwJS(kErr)
		}
		if !ok {
			return nil
		}
		var decoded any
		if uErr := json.Unmarshal(raw, &decoded); uErr != nil {
			return string(raw)
		}
		return decoded
	})
	_ = kvObj.Set("set", func(key string, val any) {
		if !m.HasPermission("kv") {
			throwJS(fmt.Errorf("appplugin: plugin %q lacks permission kv", m.ID))
		}
		raw, mErr := json.Marshal(val)
		if mErr != nil {
			throwJS(mErr)
		}
		if kErr := h.store.SetAppPluginKV(ctx, kvScopeID, key, raw); kErr != nil {
			throwJS(kErr)
		}
	})
	_ = kvObj.Set("delete", func(key string) {
		if !m.HasPermission("kv") {
			throwJS(fmt.Errorf("appplugin: plugin %q lacks permission kv", m.ID))
		}
		if kErr := h.store.DeleteAppPluginKV(ctx, kvScopeID, key); kErr != nil {
			throwJS(kErr)
		}
	})
	_ = kvObj.Set("list", func() map[string]any {
		if !m.HasPermission("kv") {
			throwJS(fmt.Errorf("appplugin: plugin %q lacks permission kv", m.ID))
		}
		rawMap, kErr := h.store.ListAppPluginKV(ctx, kvScopeID)
		if kErr != nil {
			throwJS(kErr)
		}
		out := make(map[string]any, len(rawMap))
		for k, raw := range rawMap {
			var decoded any
			if uErr := json.Unmarshal(raw, &decoded); uErr == nil {
				out[k] = decoded
			} else {
				out[k] = string(raw)
			}
		}
		return out
	})
	_ = nexObj.Set("kv", kvObj)

	httpObj := vm.NewObject()
	parseHTTPReq := func(rawReq any) HTTPRequest {
		reqMap := toMap(rawReq)
		timeoutMS := 0
		if tv, ok := reqMap["timeout_ms"].(float64); ok && tv > 0 {
			timeoutMS = int(tv)
		}
		return HTTPRequest{
			Method:    fmt.Sprint(reqMap["method"]),
			URL:       fmt.Sprint(reqMap["url"]),
			Headers:   toStringMap(reqMap["headers"]),
			Body:      stringOrEmpty(reqMap["body"]),
			Username:  stringOrEmpty(reqMap["username"]),
			Password:  stringOrEmpty(reqMap["password"]),
			TimeoutMS: timeoutMS,
		}
	}
	_ = httpObj.Set("fetch", func(rawReq any) *HTTPResponse {
		res, hErr := h.HTTPFetch(ctx, m, parseHTTPReq(rawReq))
		if hErr != nil {
			throwJS(hErr)
		}
		return res
	})
	_ = nexObj.Set("http", httpObj)

	mediaObj := vm.NewObject()
	_ = mediaObj.Set("downloadToTemp", func(rawReq any, opts any) *ChannelMediaInfo {
		optMap := toMap(opts)
		res, dErr := h.DownloadChannelMedia(ctx, m, parseHTTPReq(rawReq), stringOrEmpty(optMap["filename"]), stringOrEmpty(optMap["mime_type"]))
		if dErr != nil {
			throwJS(dErr)
		}
		return res
	})
	_ = nexObj.Set("media", mediaObj)

	_ = vm.Set("nex", nexObj)

	modObj := vm.NewObject()
	exportsObj := vm.NewObject()
	_ = modObj.Set("exports", exportsObj)
	_ = vm.Set("module", modObj)
	_ = vm.Set("exports", exportsObj)

	if _, runErr := vm.RunString(compiledJS); runErr != nil {
		return false, nil, fmt.Errorf("appplugin channel %q load error: %w", pluginID, runErr)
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
		return true, nil, fmt.Errorf("appplugin channel %q %s failed: %w", pluginID, fnName, callErr)
	}
	if ret == nil || goja.IsUndefined(ret) || goja.IsNull(ret) {
		return true, nil, nil
	}
	return true, ret.Export(), nil
}
