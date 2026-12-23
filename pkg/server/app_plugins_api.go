package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/appplugin"
	"github.com/nex-harness/nex/pkg/store"
)

const defaultPluginCatalogURL = "https://api.nex.xnure.com/v1/plugins"

type pluginCatalogItem struct {
	ID               string           `json:"id"`
	Name             string           `json:"name"`
	Version          string           `json:"version"`
	Description      string           `json:"description"`
	Icon             string           `json:"icon,omitempty"`
	Runtime          string           `json:"runtime"`
	Targets          []string         `json:"targets,omitempty"`
	Provides         []string         `json:"provides,omitempty"`
	Permissions      []string         `json:"permissions,omitempty"`
	Provider         any              `json:"provider,omitempty"`
	Workflows        []any            `json:"workflows,omitempty"`
	Skills           []any            `json:"skills,omitempty"`
	UI               any              `json:"ui,omitempty"`
	Filename         string           `json:"filename,omitempty"`
	DownloadURL      string           `json:"download_url"`
	SHA256           string           `json:"sha256,omitempty"`
	Official         bool             `json:"official"`
	Author           string           `json:"author,omitempty"`
	Installed        bool             `json:"installed"`
	InstalledVersion string           `json:"installed_version,omitempty"`
	UpdateAvailable  bool             `json:"update_available"`
}

type pluginCatalogResponse struct {
	Official  []pluginCatalogItem `json:"official"`
	Community []pluginCatalogItem `json:"community"`
	UpdatedAt int64               `json:"updated_at"`
	SourceURL string              `json:"source_url"`
	Error     string              `json:"error,omitempty"`
}

func annotateCatalogItems(items []pluginCatalogItem, installedByID map[string]store.AppPluginRecord, officialDefault bool) []pluginCatalogItem {
	out := make([]pluginCatalogItem, 0, len(items))
	for _, it := range items {
		if strings.TrimSpace(it.ID) == "" {
			continue
		}
		if it.Name == "" {
			it.Name = it.ID
		}
		if it.Runtime == "" {
			it.Runtime = "js"
		}
		if !it.Official && officialDefault {
			it.Official = true
		}
		if rec, ok := installedByID[it.ID]; ok {
			it.Installed = true
			it.InstalledVersion = rec.Version
			if it.Version != "" && rec.Version != "" && it.Version != rec.Version {
				it.UpdateAvailable = true
			}
		}
		out = append(out, it)
	}
	return out
}

func (s *Server) handleAppPluginCatalog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	installedList, _ := s.store.ListAppPlugins(ctx)
	installedByID := make(map[string]store.AppPluginRecord, len(installedList))
	for _, rec := range installedList {
		installedByID[rec.ID] = rec
	}

	catalogURL := strings.TrimSpace(s.cfg.PluginCatalogURL)
	if catalogURL == "" {
		catalogURL = defaultPluginCatalogURL
	}
	respPayload := pluginCatalogResponse{
		Official:  []pluginCatalogItem{},
		Community: []pluginCatalogItem{},
		SourceURL: catalogURL,
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, catalogURL, nil)
	if err != nil {
		respPayload.Error = err.Error()
		writeJSON(w, http.StatusOK, respPayload)
		return
	}
	req.Header.Set("Accept", "application/json")
	hc := s.client
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	upResp, err := hc.Do(req)
	if err != nil {
		respPayload.Error = err.Error()
		writeJSON(w, http.StatusOK, respPayload)
		return
	}
	defer upResp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(upResp.Body, 4<<20))
	if err != nil {
		respPayload.Error = err.Error()
		writeJSON(w, http.StatusOK, respPayload)
		return
	}
	if upResp.StatusCode < 200 || upResp.StatusCode >= 300 {
		respPayload.Error = fmt.Sprintf("catalog upstream returned HTTP %d", upResp.StatusCode)
		writeJSON(w, http.StatusOK, respPayload)
		return
	}

	var decoded struct {
		Official  []pluginCatalogItem `json:"official"`
		Community []pluginCatalogItem `json:"community"`
		Plugins   []pluginCatalogItem `json:"plugins"`
		UpdatedAt int64               `json:"updated_at"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		respPayload.Error = err.Error()
		writeJSON(w, http.StatusOK, respPayload)
		return
	}
	officialSrc := decoded.Official
	if len(officialSrc) == 0 && len(decoded.Plugins) > 0 {
		officialSrc = decoded.Plugins
	}
	respPayload.Official = annotateCatalogItems(officialSrc, installedByID, true)
	respPayload.Community = annotateCatalogItems(decoded.Community, installedByID, false)
	respPayload.UpdatedAt = decoded.UpdatedAt
	writeJSON(w, http.StatusOK, respPayload)
}

func (s *Server) handleAppPluginInstallURL(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		URL    string `json:"url"`
		SHA256 string `json:"sha256"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	rawURL := strings.TrimSpace(body.URL)
	if rawURL == "" {
		writeErr(w, http.StatusBadRequest, errors.New("url is required"))
		return
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		writeErr(w, http.StatusBadRequest, errors.New("invalid download url"))
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	hc := s.client
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	dlResp, err := hc.Do(req)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	defer dlResp.Body.Close()

	if dlResp.StatusCode < 200 || dlResp.StatusCode >= 300 {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("download returned HTTP %d", dlResp.StatusCode))
		return
	}
	archiveBytes, err := io.ReadAll(io.LimitReader(dlResp.Body, 64<<20))
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	if expected := strings.ToLower(strings.TrimSpace(body.SHA256)); expected != "" {
		sum := sha256.Sum256(archiveBytes)
		got := hex.EncodeToString(sum[:])
		if got != expected {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("sha256 mismatch: got %s, want %s", got, expected))
			return
		}
	}

	label := path.Base(parsed.Path)
	if label == "" || label == "/" || label == "." {
		label = "plugin.nexapp"
	}
	rec, err := s.appPluginHost.InstallFromArchive(r.Context(), archiveBytes, label)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.reconcileProviderPlugin(r.Context(), rec.ID)
	s.BroadcastConfigSync(r.Context())
	writeJSON(w, http.StatusCreated, rec)
}

func (s *Server) runAppPluginSchedulerLoop() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.appPluginSchedStop:
			return
		case <-ticker.C:
			if s.appPluginHost == nil {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			s.appPluginHost.RunScheduledPlugins(ctx)
			cancel()
		}
	}
}

func sliceContainsFold(items []string, needle string) bool {
	for _, item := range items {
		if strings.EqualFold(strings.TrimSpace(item), strings.TrimSpace(needle)) {
			return true
		}
	}
	return false
}

func (s *Server) handleAppPlugins(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	list, err := s.store.ListAppPlugins(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	provideFilter := strings.TrimSpace(r.URL.Query().Get("provide"))
	targetFilter := strings.TrimSpace(r.URL.Query().Get("target"))
	if provideFilter != "" || targetFilter != "" {
		filtered := make([]store.AppPluginRecord, 0, len(list))
		for _, rec := range list {
			if provideFilter != "" && !sliceContainsFold(rec.Provides, provideFilter) {
				continue
			}
			if targetFilter != "" && !sliceContainsFold(rec.Targets, targetFilter) {
				continue
			}
			filtered = append(filtered, rec)
		}
		list = filtered
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) reconcileProviderPlugin(ctx context.Context, pluginID string) {
	if s.appPluginHost == nil {
		return
	}
	rec, m, err := s.appPluginHost.LoadPluginAndManifest(ctx, pluginID)
	if err != nil || rec == nil || m == nil || !m.ProvidesCapability("ai.provider") {
		return
	}
	provRec, models, matErr := s.appPluginHost.MaterializeProvider(ctx, pluginID)
	if matErr != nil {
		_ = s.store.UpdateAppPluginStatus(ctx, pluginID, "error", matErr.Error(), time.Now().UnixMilli())
		return
	}
	if err := s.store.UpsertProvider(ctx, *provRec); err != nil {
		_ = s.store.UpdateAppPluginStatus(ctx, pluginID, "error", err.Error(), time.Now().UnixMilli())
		return
	}
	if len(models) > 0 {
		_ = s.store.UpsertModelsBatch(ctx, models, true)
	}
}

func (s *Server) handleAppPluginInstallDir(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(body.Path) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("path is required"))
		return
	}
	rec, err := s.appPluginHost.InstallFromDir(r.Context(), body.Path)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.reconcileProviderPlugin(r.Context(), rec.ID)
	s.BroadcastConfigSync(r.Context())
	writeJSON(w, http.StatusCreated, rec)
}

func (s *Server) handleAppPluginInstallArchive(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var raw []byte
	var label string
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(64 << 20); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		f, hdr, err := r.FormFile("file")
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		defer f.Close()
		label = hdr.Filename
		raw, err = io.ReadAll(io.LimitReader(f, 64<<20))
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	} else {
		var err error
		raw, err = io.ReadAll(io.LimitReader(r.Body, 64<<20))
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		label = r.URL.Query().Get("filename")
	}
	rec, err := s.appPluginHost.InstallFromArchive(r.Context(), raw, label)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.reconcileProviderPlugin(r.Context(), rec.ID)
	s.BroadcastConfigSync(r.Context())
	writeJSON(w, http.StatusCreated, rec)
}

func (s *Server) handleAppPluginInstallHook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var body appplugin.HookScriptInput
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	rec, err := s.appPluginHost.InstallHookScript(r.Context(), body)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.BroadcastConfigSync(r.Context())
	writeJSON(w, http.StatusCreated, rec)
}

func (s *Server) handleAppPluginSubroutes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/app-plugins/")
	rest = strings.TrimLeft(rest, "/")
	if rest == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	parts := strings.SplitN(rest, "/", 2)
	pluginID := parts[0]
	sub := ""
	if len(parts) == 2 {
		sub = parts[1]
	}

	ctx := r.Context()
	if sub == "" {
		switch r.Method {
		case http.MethodGet:
			rec, err := s.store.GetAppPlugin(ctx, pluginID)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			if rec == nil {
				writeErr(w, http.StatusNotFound, errors.New("app plugin not found"))
				return
			}
			writeJSON(w, http.StatusOK, rec)

		case http.MethodPut:
			existing, err := s.store.GetAppPlugin(ctx, pluginID)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			if existing == nil {
				writeErr(w, http.StatusNotFound, errors.New("app plugin not found"))
				return
			}
			var body struct {
				Enabled          *bool             `json:"enabled"`
				Config           map[string]any    `json:"config"`
				Secrets          map[string]string `json:"secrets"`
				Scope            *string           `json:"scope"`
				AllowedRunnerIDs *[]string         `json:"allowed_runner_ids"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			if body.Enabled != nil {
				existing.Enabled = *body.Enabled
			}
			if body.Config != nil {
				existing.Config = body.Config
			}
			if body.Scope != nil {
				sc := strings.ToLower(strings.TrimSpace(*body.Scope))
				if sc == "" {
					sc = "global"
				}
				if sc != "global" && sc != "runners" {
					writeErr(w, http.StatusBadRequest, errors.New("invalid plugin scope"))
					return
				}
				existing.Scope = sc
			}
			if body.AllowedRunnerIDs != nil {
				existing.AllowedRunnerIDs = *body.AllowedRunnerIDs
			}
			if err := s.store.UpsertAppPlugin(ctx, *existing, body.Secrets); err != nil {
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			if existing.Builtin {
				prefs, pErr := s.store.GetUserPreferences(ctx)
				if pErr != nil {
					prefs = store.DefaultUserPreferences()
				}
				if appplugin.ApplyBuiltinPluginToPrefs(existing.ID, existing.Enabled, existing.Config, &prefs) {
					_ = s.store.SaveUserPreferences(ctx, prefs)
				}
			}
			s.reconcileProviderPlugin(ctx, pluginID)
			if s.channelHub != nil {
				s.channelHub.ReconcileByPlugin(ctx, pluginID)
			}
			s.BroadcastConfigSync(ctx)
			saved, _ := s.store.GetAppPlugin(ctx, pluginID)
			writeJSON(w, http.StatusOK, saved)

		case http.MethodDelete:
			if err := s.appPluginHost.Uninstall(ctx, pluginID); err != nil {
				status := http.StatusInternalServerError
				if errors.Is(err, appplugin.ErrBuiltinUninstall) {
					status = http.StatusBadRequest
				}
				writeErr(w, status, err)
				return
			}
			_ = s.store.DeleteProvider(ctx, appplugin.ProviderIDForPlugin(pluginID))
			if s.channelHub != nil {
				s.channelHub.ReconcileByPlugin(ctx, pluginID)
			}
			s.BroadcastConfigSync(ctx)
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})

		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}

	if sub == "source" {
		switch r.Method {
		case http.MethodGet:
			src, err := s.appPluginHost.ReadHookSource(ctx, pluginID)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]string{"source_ts": src})
		case http.MethodPut:
			var body struct {
				SourceTS    string `json:"source_ts"`
				Name        string `json:"name"`
				Description string `json:"description"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			rec, err := s.appPluginHost.InstallHookScript(ctx, appplugin.HookScriptInput{
				ID:          pluginID,
				Name:        body.Name,
				Description: body.Description,
				SourceTS:    body.SourceTS,
			})
			if err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			s.BroadcastConfigSync(ctx)
			writeJSON(w, http.StatusOK, rec)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}

	if sub == "sync-models" {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		s.reconcileProviderPlugin(ctx, pluginID)
		models, err := s.appPluginHost.SyncProviderModels(ctx, pluginID)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		s.BroadcastConfigSync(ctx)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "models": models})
		return
	}

	if sub == "oauth/start" {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		data, err := s.appPluginHost.OAuthStart(ctx, pluginID)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "data": data})
		return
	}

	if sub == "oauth/callback" {
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		params := make(map[string]string)
		for k, vals := range r.URL.Query() {
			if len(vals) > 0 {
				params[k] = vals[0]
			}
		}
		data, err := s.appPluginHost.OAuthCallback(ctx, pluginID, params)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		s.reconcileProviderPlugin(ctx, pluginID)
		s.BroadcastConfigSync(ctx)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "data": data})
		return
	}

	if sub == "invoke" {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Action  string         `json:"action"`
			Payload map[string]any `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		res, err := s.appPluginHost.InvokeAction(ctx, pluginID, body.Action, body.Payload)
		if err != nil {
			saved, _ := s.store.GetAppPlugin(ctx, pluginID)
			writeJSON(w, http.StatusBadGateway, map[string]any{
				"ok":      false,
				"error":   err.Error(),
				"plugin":  saved,
			})
			return
		}
		saved, _ := s.store.GetAppPlugin(ctx, pluginID)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"result": res,
			"plugin": saved,
		})
		return
	}

	if sub == "rpc" {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		res, err := s.appPluginHost.HandleUIRPC(ctx, pluginID, body.Method, body.Params)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "data": res})
		return
	}

	if strings.HasPrefix(sub, "assets/") {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		relAsset := strings.TrimPrefix(sub, "assets/")
		absAsset, err := s.appPluginHost.ResolveAssetPath(ctx, pluginID, relAsset)
		if err != nil {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		f, oErr := os.Open(absAsset)
		if oErr != nil {
			writeErr(w, http.StatusNotFound, oErr)
			return
		}
		defer f.Close()
		info, sErr := f.Stat()
		if sErr != nil {
			writeErr(w, http.StatusNotFound, sErr)
			return
		}
		http.ServeContent(w, r, filepath.Base(absAsset), info.ModTime(), f)
		return
	}

	w.WriteHeader(http.StatusNotFound)
}
